// Package jobs 实现任务状态机与持久化：SQLite 存任务，文件系统存回放与成片。
package jobs

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	_ "modernc.org/sqlite"

	"github.com/j9kkk/dotamoment/internal/analyzer"
)

// 任务状态机：analyzing → ready_to_render → rendering → done，任一阶段可 → failed。
const (
	StatusAnalyzing     = "analyzing"
	StatusReadyToRender = "ready_to_render"
	StatusRendering     = "rendering"
	StatusDone          = "done"
	StatusFailed        = "failed"
)

// 画质档位与自定义选项约束。
const (
	QualitySocial = "social"
	QualityHigh   = "high"

	maxCustomTagRunes   = 32
	maxCustomClips      = 6
	maxCustomClipDurSec = 120.0
)

var bgmIDRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

// ErrNotFound 表示任务不存在。
var ErrNotFound = errors.New("job not found")

// ErrNotRendering 表示任务已处于终态（done/failed），
// 迟到的 worker 心跳/结果不允许把终态覆盖回 rendering 或改写已有成片。
var ErrNotRendering = errors.New("job is not rendering")

// ErrJobActive 表示任务仍在 analyzing/rendering 中，不允许删除。
var ErrJobActive = errors.New("job is in flight")

// CustomClipReq 是用户手动指定的回放时间段（游戏内秒数）。
type CustomClipReq struct {
	StartSec float64 `json:"start_sec"`
	EndSec   float64 `json:"end_sec"`
	Label    string  `json:"label,omitempty"`
}

// RenderOptions 是任务级渲染选项，持久化到 jobs.options_json。
type RenderOptions struct {
	Quality     string          `json:"quality,omitempty"`
	BGM         string          `json:"bgm,omitempty"`
	Watermark   *bool           `json:"watermark,omitempty"`
	CustomTag   string          `json:"custom_tag,omitempty"`
	CustomClips []CustomClipReq `json:"custom_clips,omitempty"`
}

// WorkerRenderOptions 是 POST /api/worker/claim 透传给渲染 worker 的精简选项视图。
type WorkerRenderOptions struct {
	Quality   string `json:"quality"`
	BGM       string `json:"bgm"`
	Watermark *bool  `json:"watermark"`
	CustomTag string `json:"custom_tag"`
}

// Normalize 返回规范化后的副本（绝不返回 nil；quality 默认落到 "social"）。
func (o *RenderOptions) Normalize() *RenderOptions {
	out := &RenderOptions{
		Quality: QualitySocial,
	}
	if o == nil {
		return out
	}
	if q := strings.TrimSpace(o.Quality); q != "" {
		out.Quality = q
	}
	out.BGM = strings.TrimSpace(o.BGM)
	if o.Watermark != nil {
		v := *o.Watermark
		out.Watermark = &v
	}
	out.CustomTag = strings.TrimSpace(o.CustomTag)
	if len(o.CustomClips) > 0 {
		out.CustomClips = make([]CustomClipReq, len(o.CustomClips))
		for i, c := range o.CustomClips {
			out.CustomClips[i] = CustomClipReq{
				StartSec: c.StartSec,
				EndSec:   c.EndSec,
				Label:    strings.TrimSpace(c.Label),
			}
		}
	}
	return out
}

// Validate 校验渲染选项是否合法；建议先调用 Normalize。
func (o *RenderOptions) Validate() error {
	n := o.Normalize()
	if n.Quality != QualitySocial && n.Quality != QualityHigh {
		return fmt.Errorf("quality 仅支持 %q 或 %q", QualitySocial, QualityHigh)
	}
	if n.BGM != "" && !bgmIDRe.MatchString(n.BGM) {
		return errors.New("bgm 仅允许字母、数字、下划线或短横线")
	}
	if utf8.RuneCountInString(n.CustomTag) > maxCustomTagRunes {
		return fmt.Errorf("custom_tag 不能超过 %d 个字符", maxCustomTagRunes)
	}
	if len(n.CustomClips) > maxCustomClips {
		return fmt.Errorf("custom_clips 最多支持 %d 段", maxCustomClips)
	}
	for i, c := range n.CustomClips {
		if math.IsNaN(c.StartSec) || math.IsInf(c.StartSec, 0) || math.IsNaN(c.EndSec) || math.IsInf(c.EndSec, 0) {
			return fmt.Errorf("custom_clips[%d] 时间必须为有限数字", i)
		}
		if c.StartSec < 0 || c.StartSec >= c.EndSec {
			return fmt.Errorf("custom_clips[%d] 需满足 0 <= start_sec < end_sec", i)
		}
		if c.EndSec-c.StartSec > maxCustomClipDurSec {
			return fmt.Errorf("custom_clips[%d] 单段时长不能超过 %.0f 秒", i, maxCustomClipDurSec)
		}
	}
	return nil
}

// Equal 按规范化语义比较两份渲染选项是否等价（用于任务去重）。
func (o *RenderOptions) Equal(other *RenderOptions) bool {
	a := o.Normalize()
	b := other.Normalize()
	if a.Quality != b.Quality || a.BGM != b.BGM || a.CustomTag != b.CustomTag {
		return false
	}
	if (a.Watermark == nil) != (b.Watermark == nil) {
		return false
	}
	if a.Watermark != nil && *a.Watermark != *b.Watermark {
		return false
	}
	if len(a.CustomClips) != len(b.CustomClips) {
		return false
	}
	for i := range a.CustomClips {
		if a.CustomClips[i] != b.CustomClips[i] {
			return false
		}
	}
	return true
}

// WorkerOptions 返回透传给渲染 worker 的选项子集（quality/bgm/watermark/custom_tag）。
func (o *RenderOptions) WorkerOptions() WorkerRenderOptions {
	n := o.Normalize()
	return WorkerRenderOptions{
		Quality:   n.Quality,
		BGM:       n.BGM,
		Watermark: n.Watermark,
		CustomTag: n.CustomTag,
	}
}

// Job 是一条任务记录的完整视图。
type Job struct {
	ID            string               `json:"job_id"`
	MatchID       int64                `json:"match_id"`
	Steam32ID     int64                `json:"steam32_id"`
	TemplateID    string               `json:"template_id"`
	Priority      int                  `json:"priority"`
	RenderOptions *RenderOptions       `json:"render_options,omitempty"`
	QueuePosition int                  `json:"queue_position"`
	Status        string               `json:"status"`
	Stage         string               `json:"stage"`
	Progress      int                  `json:"progress"`
	Error         string               `json:"error,omitempty"`
	Highlights    *analyzer.Highlights `json:"highlights,omitempty"`
	VideoURL      string               `json:"video_url,omitempty"`
	ReplayPath    string               `json:"-"`
	CreatedAt     time.Time            `json:"created_at"`
	UpdatedAt     time.Time            `json:"updated_at"`
}

// WorkerRenderOptions 返回任务对应的 worker 渲染选项。
func (j *Job) WorkerRenderOptions() WorkerRenderOptions {
	if j == nil {
		return (&RenderOptions{}).WorkerOptions()
	}
	return j.RenderOptions.WorkerOptions()
}

// ActiveResources 描述当前在途任务（analyzing/ready_to_render/rendering）引用的磁盘资源集合。
type ActiveResources struct {
	JobIDs     map[string]struct{}
	MatchIDs   map[int64]struct{}
	ReplayBase map[string]struct{}
	ClipDirs   map[string]struct{}
}

// Store 是 SQLite 支撑的任务仓库，同时管理 data 目录下的产物摆放。
type Store struct {
	db      *sql.DB
	dataDir string
}

// Open 打开（必要时创建）jobs.db 并完成目录准备。
func Open(dataDir string) (*Store, error) {
	for _, d := range []string{dataDir, filepath.Join(dataDir, "replays"), filepath.Join(dataDir, "outputs")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, fmt.Errorf("创建数据目录失败: %w", err)
		}
	}
	dbPath := filepath.Join(dataDir, "jobs.db")
	db, err := sql.Open("sqlite", dbPath+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		return nil, fmt.Errorf("打开 SQLite 失败: %w", err)
	}
	// modernc/sqlite 单连接串行化即可满足本卡并发量，避免 SQLITE_BUSY。
	db.SetMaxOpenConns(1)
	s := &Store{db: db, dataDir: dataDir}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// Close 关闭数据库。
func (s *Store) Close() error { return s.db.Close() }

// DataDir 返回数据根目录。
func (s *Store) DataDir() string { return s.dataDir }

// ReplayDir 返回回放目录。
func (s *Store) ReplayDir() string { return filepath.Join(s.dataDir, "replays") }

// ClipsDir 返回母带目录。
func (s *Store) ClipsDir() string { return filepath.Join(s.dataDir, "clips") }

// OutputDir 返回成片目录。
func (s *Store) OutputDir() string { return filepath.Join(s.dataDir, "outputs") }

// DemPath 返回某场比赛解压后的回放路径。
func (s *Store) DemPath(matchID int64) string {
	return filepath.Join(s.ReplayDir(), fmt.Sprintf("%d.dem", matchID))
}

// VideoPath 返回某任务的成片路径。
func (s *Store) VideoPath(jobID string) string {
	return filepath.Join(s.OutputDir(), jobID+".mp4")
}

func (s *Store) migrate() error {
	const schema = `
CREATE TABLE IF NOT EXISTS jobs (
	id TEXT PRIMARY KEY,
	match_id INTEGER NOT NULL,
	steam32_id INTEGER NOT NULL,
	template_id TEXT NOT NULL DEFAULT 'esports-clean-16x9',
	priority INTEGER NOT NULL DEFAULT 0,
	options_json TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL,
	stage TEXT NOT NULL DEFAULT '',
	progress INTEGER NOT NULL DEFAULT 0,
	error TEXT NOT NULL DEFAULT '',
	highlights TEXT NOT NULL DEFAULT '',
	replay_path TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_jobs_status ON jobs(status);
CREATE INDEX IF NOT EXISTS idx_jobs_created ON jobs(created_at DESC);
`
	if _, err := s.db.Exec(schema); err != nil {
		return fmt.Errorf("初始化数据库失败: %w", err)
	}

	// 旧库兼容：幂等补缺列，绝不破坏已有 jobs.db。
	migrations := []struct {
		column string
		ddl    string
	}{
		{"template_id", `ALTER TABLE jobs ADD COLUMN template_id TEXT NOT NULL DEFAULT 'esports-clean-16x9'`},
		{"priority", `ALTER TABLE jobs ADD COLUMN priority INTEGER NOT NULL DEFAULT 0`},
		{"options_json", `ALTER TABLE jobs ADD COLUMN options_json TEXT NOT NULL DEFAULT ''`},
	}
	for _, m := range migrations {
		has, err := s.hasColumn("jobs", m.column)
		if err != nil {
			return fmt.Errorf("检查 jobs.%s 表结构失败: %w", m.column, err)
		}
		if !has {
			if _, err := s.db.Exec(m.ddl); err != nil {
				return fmt.Errorf("迁移 jobs.%s 失败: %w", m.column, err)
			}
		}
	}

	if _, err := s.db.Exec(`CREATE INDEX IF NOT EXISTS idx_jobs_queue ON jobs(status, priority DESC, created_at ASC)`); err != nil {
		return fmt.Errorf("创建队列索引失败: %w", err)
	}
	return nil
}

func (s *Store) hasColumn(table, column string) (bool, error) {
	rows, err := s.db.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			cid       int
			name      string
			ctype     string
			notNull   int
			dfltValue sql.NullString
			pk        int
		)
		if err := rows.Scan(&cid, &name, &ctype, &notNull, &dfltValue, &pk); err != nil {
			return false, err
		}
		if name == column {
			return true, nil
		}
	}
	return false, rows.Err()
}

// Create 新建一条 analyzing 任务（默认优先级 0、默认渲染选项）；templateID 为空时落到默认模板。
func (s *Store) Create(id string, matchID, steam32ID int64, templateID string) (*Job, error) {
	return s.CreateWithOptions(id, matchID, steam32ID, templateID, 0, nil)
}

// CreateWithOptions 新建一条带优先级和渲染选项的 analyzing 任务。
func (s *Store) CreateWithOptions(id string, matchID, steam32ID int64, templateID string, priority int, opts *RenderOptions) (*Job, error) {
	if templateID == "" {
		templateID = DefaultTemplateID
	}
	norm := opts.Normalize()
	optRaw, err := json.Marshal(norm)
	if err != nil {
		return nil, fmt.Errorf("序列化渲染选项失败: %w", err)
	}
	now := time.Now().Unix()
	if _, err := s.db.Exec(
		`INSERT INTO jobs (id, match_id, steam32_id, template_id, priority, options_json, status, stage, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, matchID, steam32ID, templateID, priority, string(optRaw), StatusAnalyzing, "queued", now, now,
	); err != nil {
		return nil, err
	}
	return s.Get(id)
}

// SetPriority 更新指定任务的队列优先级。
func (s *Store) SetPriority(id string, priority int) error {
	res, err := s.db.Exec(`UPDATE jobs SET priority = ?, updated_at = ? WHERE id = ?`, priority, time.Now().Unix(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

const jobColumns = `id, match_id, steam32_id, template_id, priority, options_json, status, stage, progress, error, highlights, replay_path, created_at, updated_at`

func scanJob(sc interface{ Scan(...any) error }) (*Job, error) {
	var (
		j           Job
		optionsJSON string
		highlights  string
		created     int64
		updated     int64
	)
	if err := sc.Scan(&j.ID, &j.MatchID, &j.Steam32ID, &j.TemplateID, &j.Priority, &optionsJSON,
		&j.Status, &j.Stage, &j.Progress, &j.Error, &highlights, &j.ReplayPath, &created, &updated); err != nil {
		return nil, err
	}
	j.CreatedAt = time.Unix(created, 0)
	j.UpdatedAt = time.Unix(updated, 0)
	if optionsJSON != "" {
		var opt RenderOptions
		if err := json.Unmarshal([]byte(optionsJSON), &opt); err == nil {
			j.RenderOptions = opt.Normalize()
		}
	}
	if j.RenderOptions == nil {
		j.RenderOptions = (&RenderOptions{}).Normalize()
	}
	if highlights != "" {
		var h analyzer.Highlights
		if err := json.Unmarshal([]byte(highlights), &h); err == nil {
			j.Highlights = &h
		}
	}
	if j.Status == StatusDone {
		j.VideoURL = fmt.Sprintf("/api/jobs/%s/video", j.ID)
	}
	return &j, nil
}

func isQueuedStatus(status string) bool {
	return status == StatusAnalyzing || status == StatusReadyToRender
}

// populateQueuePositions 为处于 analyzing/ready_to_render 的任务填充前方排队任务数。
// 排序规则与 ClaimNext 严格一致：priority DESC, created_at ASC, rowid ASC。
// 注意：调用前必须确保没有未关闭的 sql.Rows（modernc/sqlite MaxOpenConns=1）。
func (s *Store) populateQueuePositions(list []*Job) error {
	need := false
	for _, j := range list {
		if j != nil && isQueuedStatus(j.Status) {
			need = true
			break
		}
	}
	if !need {
		return nil
	}
	rows, err := s.db.Query(
		`SELECT id FROM jobs WHERE status IN (?, ?) ORDER BY priority DESC, created_at ASC, rowid ASC`,
		StatusAnalyzing, StatusReadyToRender,
	)
	if err != nil {
		return err
	}
	posByID := make(map[string]int)
	idx := 0
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		posByID[id] = idx
		idx++
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	for _, j := range list {
		if j != nil && isQueuedStatus(j.Status) {
			if pos, ok := posByID[j.ID]; ok {
				j.QueuePosition = pos
			}
		}
	}
	return nil
}

// Get 读取单条任务。
func (s *Store) Get(id string) (*Job, error) {
	row := s.db.QueryRow(`SELECT `+jobColumns+` FROM jobs WHERE id = ?`, id)
	j, err := scanJob(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := s.populateQueuePositions([]*Job{j}); err != nil {
		return nil, err
	}
	return j, nil
}

// FindReusable 返回同 (match_id, steam32_id, template_id) 默认渲染选项且状态不是 failed 的最新任务。
// 没有可复用的任务时返回 (nil, nil)。
func (s *Store) FindReusable(matchID, steam32ID int64, templateID string) (*Job, error) {
	return s.FindReusableWithOptions(matchID, steam32ID, templateID, nil)
}

// FindReusableWithOptions 返回同 (match_id, steam32_id, template_id, render_options)
// 且状态不是 failed 的最新任务；没有可复用任务时返回 (nil, nil)。
func (s *Store) FindReusableWithOptions(matchID, steam32ID int64, templateID string, opts *RenderOptions) (*Job, error) {
	if templateID == "" {
		templateID = DefaultTemplateID
	}
	rows, err := s.db.Query(`SELECT `+jobColumns+` FROM jobs
		WHERE match_id = ? AND steam32_id = ? AND template_id = ? AND status != ?
		ORDER BY created_at DESC, rowid DESC`, matchID, steam32ID, templateID, StatusFailed)
	if err != nil {
		return nil, err
	}
	var matched *Job
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		if j.RenderOptions.Equal(opts) {
			matched = j
			break
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	if matched != nil {
		if err := s.populateQueuePositions([]*Job{matched}); err != nil {
			return nil, err
		}
	}
	return matched, nil
}

// ActiveResources 返回所有在途任务（analyzing/ready_to_render/rendering）引用的资源集合，
// 供磁盘清理器做保护校验。
func (s *Store) ActiveResources() (*ActiveResources, error) {
	res := &ActiveResources{
		JobIDs:     make(map[string]struct{}),
		MatchIDs:   make(map[int64]struct{}),
		ReplayBase: make(map[string]struct{}),
		ClipDirs:   make(map[string]struct{}),
	}
	rows, err := s.db.Query(
		`SELECT id, match_id, steam32_id, replay_path FROM jobs WHERE status IN (?, ?, ?)`,
		StatusAnalyzing, StatusReadyToRender, StatusRendering,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			id         string
			matchID    int64
			steam32ID  int64
			replayPath string
		)
		if err := rows.Scan(&id, &matchID, &steam32ID, &replayPath); err != nil {
			return nil, err
		}
		res.JobIDs[id] = struct{}{}
		res.MatchIDs[matchID] = struct{}{}
		res.ClipDirs[fmt.Sprintf("%d_%d", matchID, steam32ID)] = struct{}{}
		if replayPath != "" {
			res.ReplayBase[filepath.Base(replayPath)] = struct{}{}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return res, nil
}

// Delete 删除一条任务记录并清理对应成片文件。
// 任务不存在返回 ErrNotFound；仍处于 analyzing/rendering 时返回 ErrJobActive。
func (s *Store) Delete(id string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var status string
	err = tx.QueryRow(`SELECT status FROM jobs WHERE id = ?`, id).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if status == StatusAnalyzing || status == StatusRendering {
		return ErrJobActive
	}
	res, err := tx.Exec(`DELETE FROM jobs WHERE id = ? AND status NOT IN (?, ?)`,
		id, StatusAnalyzing, StatusRendering)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrJobActive
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if err := os.Remove(s.VideoPath(id)); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("清理成片失败: %w", err)
	}
	return nil
}

// RecoverInFlight 在控制面启动时收口上次进程遗留的在途任务：
//   - rendering：重置为 ready_to_render（stage=requeued_after_restart, progress=0），Worker 可自动续跑；
//   - analyzing：标记 failed（分析过程无法续跑，只能由用户重试）。
func (s *Store) RecoverInFlight() (requeued int, failed int, err error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback()
	now := time.Now().Unix()

	res, err := tx.Exec(`UPDATE jobs SET status = ?, stage = ?, progress = 0, updated_at = ? WHERE status = ?`,
		StatusReadyToRender, "requeued_after_restart", now, StatusRendering)
	if err != nil {
		return 0, 0, err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		requeued = int(n)
	}

	res, err = tx.Exec(`UPDATE jobs SET status = ?, error = ?, updated_at = ? WHERE status = ?`,
		StatusFailed, "控制面重启，分析中断，请重试", now, StatusAnalyzing)
	if err != nil {
		return 0, 0, err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		failed = int(n)
	}

	if err := tx.Commit(); err != nil {
		return 0, 0, err
	}
	return requeued, failed, nil
}

// List 返回最近 limit 条任务，按创建时间倒序。
func (s *Store) List(limit int) ([]*Job, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.Query(`SELECT `+jobColumns+` FROM jobs ORDER BY created_at DESC, rowid DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	out := make([]*Job, 0, limit)
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, j)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	if err := s.populateQueuePositions(out); err != nil {
		return nil, err
	}
	return out, nil
}

// SetStage 更新阶段/进度（不改变状态）。
func (s *Store) SetStage(id, stage string, progress int) error {
	_, err := s.db.Exec(`UPDATE jobs SET stage = ?, progress = ?, updated_at = ? WHERE id = ?`,
		stage, clampPct(progress), time.Now().Unix(), id)
	return err
}

// SetError 把任务置为 failed 并记录原因。
func (s *Store) SetError(id, reason string) error {
	_, err := s.db.Exec(`UPDATE jobs SET status = ?, error = ?, updated_at = ? WHERE id = ?`,
		StatusFailed, reason, time.Now().Unix(), id)
	return err
}

// SetReadyToRender 保存高光并把任务置为 ready_to_render。
func (s *Store) SetReadyToRender(id string, h *analyzer.Highlights, replayPath string) error {
	raw, err := json.Marshal(h)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`UPDATE jobs SET status = ?, stage = ?, progress = 100, highlights = ?, replay_path = ?, updated_at = ? WHERE id = ?`,
		StatusReadyToRender, "highlights_ready", string(raw), replayPath, time.Now().Unix(), id)
	return err
}

// UpdateWorker 记录渲染进度。
//
// 只接受 rendering 状态：任务不存在返回 ErrNotFound（心跳打错 job_id 不能被静默当成成功），
// 任务未领取或已终态返回 ErrNotRendering（迟到的心跳不能把 done/failed 覆写回 rendering）。
func (s *Store) UpdateWorker(id, stage string, progress int) error {
	res, err := s.db.Exec(`UPDATE jobs SET stage = ?, progress = ?, updated_at = ?
		WHERE id = ? AND status = ?`,
		stage, clampPct(progress), time.Now().Unix(), id, StatusRendering)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 1 {
		return nil
	}
	return s.requireLive(id)
}

// requireLive 在 UPDATE 未命中时区分「任务不存在」与「任务不是 rendering」。
func (s *Store) requireLive(id string) error {
	if _, err := s.Get(id); err != nil {
		if errors.Is(err, ErrNotFound) {
			return ErrNotFound
		}
		return err
	}
	return ErrNotRendering
}

// Finish 把 rendering 任务置为 done 或 failed；done 时同时写入成片路径。
// 只接受 rendering 状态，避免重复上报或迟到上报覆盖已经落定的结果。
func (s *Store) Finish(id, status, reason, videoPath string) error {
	var res sql.Result
	var err error
	now := time.Now().Unix()
	if status == StatusDone {
		res, err = s.db.Exec(`UPDATE jobs SET status = ?, stage = ?, progress = 100, error = '', updated_at = ?
			WHERE id = ? AND status = ?`,
			StatusDone, "rendered", now, id, StatusRendering)
	} else {
		res, err = s.db.Exec(`UPDATE jobs SET status = ?, error = ?, updated_at = ? WHERE id = ? AND status = ?`,
			StatusFailed, reason, now, id, StatusRendering)
	}
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 1 {
		return nil
	}
	return s.requireLive(id)
}

// ClaimNext 原子领取一个 ready_to_render 任务并置为 rendering。
// 按 priority DESC, created_at ASC, rowid ASC 排序；无任务时返回 (nil, nil)。
func (s *Store) ClaimNext() (*Job, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	row := tx.QueryRow(`SELECT `+jobColumns+` FROM jobs WHERE status = ? ORDER BY priority DESC, created_at ASC, rowid ASC LIMIT 1`, StatusReadyToRender)
	j, err := scanJob(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	res, err := tx.Exec(`UPDATE jobs SET status = ?, stage = ?, progress = ?, updated_at = ? WHERE id = ? AND status = ?`,
		StatusRendering, "claimed", 0, time.Now().Unix(), j.ID, StatusReadyToRender)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return nil, nil // 被其他 worker 抢走
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	j.Status = StatusRendering
	j.Stage = "claimed"
	j.Progress = 0
	j.QueuePosition = 0
	return j, nil
}

func clampPct(p int) int {
	if p < 0 {
		return 0
	}
	if p > 100 {
		return 100
	}
	return p
}

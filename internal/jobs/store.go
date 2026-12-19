// Package jobs 实现任务状态机与持久化：SQLite 存任务，文件系统存回放与成片。
package jobs

import (
	"context"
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

// ErrNotAnalyzing 表示任务已离开 analyzing 状态（例如已被 Reaper 判超时），不允许回写分析结果。
var ErrNotAnalyzing = errors.New("job is not analyzing")

// ErrWorkerMismatch 表示任务租约归属其他 Worker，拒绝跨 Worker 心跳或结果上报。
var ErrWorkerMismatch = errors.New("job owned by another worker")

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
	PosterURL     string               `json:"poster_url,omitempty"`
	RetryCount    int                  `json:"retry_count,omitempty"`
	WorkerID      string               `json:"worker_id,omitempty"`
	ClientIP      string               `json:"-"`
	VideoKey      string               `json:"-"`
	PosterKey     string               `json:"-"`
	ReplayPath    string               `json:"-"`
	CreatedAt     time.Time            `json:"created_at"`
	UpdatedAt     time.Time            `json:"updated_at"`
}

// ReapReport 记录一次超时租约扫描的回收结果。
type ReapReport struct {
	RenderRequeued int
	RenderFailed   int
	AnalyzeFailed  int
	FailedJobIDs   []string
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

// Ping 探测 SQLite 数据库连通性，供 /healthz 与 /readyz 使用。
func (s *Store) Ping(ctx context.Context) error {
	if s == nil || s.db == nil {
		return errors.New("store not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return s.db.PingContext(ctx)
}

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

// PosterPath 返回某任务的成片封面帧路径。
func (s *Store) PosterPath(jobID string) string {
	return filepath.Join(s.OutputDir(), jobID+".jpg")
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
		{"retry_count", `ALTER TABLE jobs ADD COLUMN retry_count INTEGER NOT NULL DEFAULT 0`},
		{"worker_id", `ALTER TABLE jobs ADD COLUMN worker_id TEXT NOT NULL DEFAULT ''`},
		{"client_ip", `ALTER TABLE jobs ADD COLUMN client_ip TEXT NOT NULL DEFAULT ''`},
		{"video_key", `ALTER TABLE jobs ADD COLUMN video_key TEXT NOT NULL DEFAULT ''`},
		{"poster_key", `ALTER TABLE jobs ADD COLUMN poster_key TEXT NOT NULL DEFAULT ''`},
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
	if _, err := s.db.Exec(`CREATE INDEX IF NOT EXISTS idx_jobs_client_ip ON jobs(client_ip, status)`); err != nil {
		return fmt.Errorf("创建 IP 在途索引失败: %w", err)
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
	return s.CreateWithOptionsAndIP(id, matchID, steam32ID, templateID, priority, opts, "")
}

// CreateWithOptionsAndIP 新建一条带优先级、渲染选项与来源客户端 IP 的 analyzing 任务。
func (s *Store) CreateWithOptionsAndIP(id string, matchID, steam32ID int64, templateID string, priority int, opts *RenderOptions, clientIP string) (*Job, error) {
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
		`INSERT INTO jobs (id, match_id, steam32_id, template_id, priority, options_json, status, stage, client_ip, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, matchID, steam32ID, templateID, priority, string(optRaw), StatusAnalyzing, "queued", strings.TrimSpace(clientIP), now, now,
	); err != nil {
		return nil, err
	}
	return s.Get(id)
}

// CountInFlightByIP 统计指定客户端 IP 当前在途（analyzing/ready_to_render/rendering）任务数。
func (s *Store) CountInFlightByIP(clientIP string) (int, error) {
	ip := strings.TrimSpace(clientIP)
	if ip == "" {
		return 0, nil
	}
	var count int
	err := s.db.QueryRow(
		`SELECT COUNT(*) FROM jobs WHERE client_ip = ? AND status IN (?, ?, ?)`,
		ip, StatusAnalyzing, StatusReadyToRender, StatusRendering,
	).Scan(&count)
	return count, err
}

// QueueStats 返回当前队列排队深度（analyzing/ready_to_render）与全部在途任务数（含 rendering）。
func (s *Store) QueueStats() (queueDepth int, inflightJobs int, err error) {
	err = s.db.QueryRow(
		`SELECT
			COALESCE(SUM(CASE WHEN status IN (?, ?) THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN status IN (?, ?, ?) THEN 1 ELSE 0 END), 0)
		FROM jobs WHERE status IN (?, ?, ?)`,
		StatusAnalyzing, StatusReadyToRender,
		StatusAnalyzing, StatusReadyToRender, StatusRendering,
		StatusAnalyzing, StatusReadyToRender, StatusRendering,
	).Scan(&queueDepth, &inflightJobs)
	return queueDepth, inflightJobs, err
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

const jobColumns = `id, match_id, steam32_id, template_id, priority, options_json, status, stage, progress, error, highlights, replay_path, retry_count, worker_id, client_ip, video_key, poster_key, created_at, updated_at`

func scanJob(sc interface{ Scan(...any) error }) (*Job, error) {
	var (
		j           Job
		optionsJSON string
		highlights  string
		created     int64
		updated     int64
	)
	if err := sc.Scan(&j.ID, &j.MatchID, &j.Steam32ID, &j.TemplateID, &j.Priority, &optionsJSON,
		&j.Status, &j.Stage, &j.Progress, &j.Error, &highlights, &j.ReplayPath,
		&j.RetryCount, &j.WorkerID, &j.ClientIP, &j.VideoKey, &j.PosterKey,
		&created, &updated); err != nil {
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
		if j.PosterKey != "" {
			j.PosterURL = fmt.Sprintf("/api/jobs/%s/poster", j.ID)
		}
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

// Delete 删除一条任务记录并清理对应本地成片与封面文件。
// 任务不存在返回 ErrNotFound；仍处于 analyzing/rendering 时返回 ErrJobActive。
func (s *Store) Delete(id string) error {
	_, _, err := s.DeleteReturningMedia(id)
	return err
}

// DeleteReturningMedia 删除任务记录、清理本地成片与封面文件，并返回已持久化的对象存储键（video_key/poster_key）。
func (s *Store) DeleteReturningMedia(id string) (videoKey, posterKey string, err error) {
	tx, err := s.db.Begin()
	if err != nil {
		return "", "", err
	}
	defer tx.Rollback()

	var status string
	err = tx.QueryRow(`SELECT status, video_key, poster_key FROM jobs WHERE id = ?`, id).Scan(&status, &videoKey, &posterKey)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", ErrNotFound
	}
	if err != nil {
		return "", "", err
	}
	if status == StatusAnalyzing || status == StatusRendering {
		return "", "", ErrJobActive
	}
	res, err := tx.Exec(`DELETE FROM jobs WHERE id = ? AND status NOT IN (?, ?)`,
		id, StatusAnalyzing, StatusRendering)
	if err != nil {
		return "", "", err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return "", "", ErrJobActive
	}
	if err := tx.Commit(); err != nil {
		return "", "", err
	}
	if err := os.Remove(s.VideoPath(id)); err != nil && !os.IsNotExist(err) {
		return videoKey, posterKey, fmt.Errorf("清理成片失败: %w", err)
	}
	if err := os.Remove(s.PosterPath(id)); err != nil && !os.IsNotExist(err) {
		return videoKey, posterKey, fmt.Errorf("清理封面失败: %w", err)
	}
	return videoKey, posterKey, nil
}

// RecoverInFlight 在控制面启动时收口上次进程遗留的在途任务：
//   - rendering：重置为 ready_to_render（stage=requeued_after_restart, progress=0, worker_id=”），Worker 可自动续跑；
//   - analyzing：标记 failed（分析过程无法续跑，只能由用户重试）。
func (s *Store) RecoverInFlight() (requeued int, failed int, err error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback()
	now := time.Now().Unix()

	res, err := tx.Exec(`UPDATE jobs SET status = ?, stage = ?, progress = 0, worker_id = '', updated_at = ? WHERE status = ?`,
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

// SetStage 更新分析阶段/进度（仅在 status = 'analyzing' 时生效，避免覆盖已超时任务）。
func (s *Store) SetStage(id, stage string, progress int) error {
	res, err := s.db.Exec(`UPDATE jobs SET stage = ?, progress = ?, updated_at = ? WHERE id = ? AND status = ?`,
		stage, clampPct(progress), time.Now().Unix(), id, StatusAnalyzing)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 1 {
		return nil
	}
	return s.requireAnalyzing(id)
}

// SetError 把 analyzing 任务置为 failed 并记录原因（不覆盖已超时/已流转任务）。
func (s *Store) SetError(id, reason string) error {
	res, err := s.db.Exec(`UPDATE jobs SET status = ?, error = ?, updated_at = ? WHERE id = ? AND status = ?`,
		StatusFailed, reason, time.Now().Unix(), id, StatusAnalyzing)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 1 {
		return nil
	}
	return s.requireAnalyzing(id)
}

// SetReadyToRender 保存高光并把 analyzing 任务置为 ready_to_render（不覆盖已超时任务）。
func (s *Store) SetReadyToRender(id string, h *analyzer.Highlights, replayPath string) error {
	raw, err := json.Marshal(h)
	if err != nil {
		return err
	}
	res, err := s.db.Exec(`UPDATE jobs SET status = ?, stage = ?, progress = 100, highlights = ?, replay_path = ?, updated_at = ? WHERE id = ? AND status = ?`,
		StatusReadyToRender, "highlights_ready", string(raw), replayPath, time.Now().Unix(), id, StatusAnalyzing)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 1 {
		return nil
	}
	return s.requireAnalyzing(id)
}

func (s *Store) requireAnalyzing(id string) error {
	var status string
	err := s.db.QueryRow(`SELECT status FROM jobs WHERE id = ?`, id).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	return ErrNotAnalyzing
}

// UpdateWorker 记录渲染进度（兼容无 WorkerID 场景，委托给 UpdateWorkerWithID）。
//
// 只接受 rendering 状态：任务不存在返回 ErrNotFound，任务未领取或已终态返回 ErrNotRendering，
// 若任务已绑定具名 worker_id 则返回 ErrWorkerMismatch。
func (s *Store) UpdateWorker(id, stage string, progress int) error {
	return s.UpdateWorkerWithID(id, "", stage, progress)
}

// UpdateWorkerWithID 带严格 Worker 租约归属校验地更新渲染阶段与心跳时间戳。
// 仅当任务处于 rendering 且（cur.WorkerID == "" 或 cur.WorkerID == workerID）时允许更新。
func (s *Store) UpdateWorkerWithID(id, workerID, stage string, progress int) error {
	res, err := s.db.Exec(`UPDATE jobs SET stage = ?, progress = ?, updated_at = ?
		WHERE id = ? AND status = ? AND (worker_id = '' OR worker_id = ?)`,
		stage, clampPct(progress), time.Now().Unix(), id, StatusRendering, workerID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 1 {
		return nil
	}
	return s.requireRenderingOwner(id, workerID)
}

// requireRenderingOwner 在 UPDATE 未命中时精确区分 ErrNotFound / ErrNotRendering / ErrWorkerMismatch。
func (s *Store) requireRenderingOwner(id, workerID string) error {
	var status, owner string
	err := s.db.QueryRow(`SELECT status, worker_id FROM jobs WHERE id = ?`, id).Scan(&status, &owner)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if status != StatusRendering {
		return ErrNotRendering
	}
	if owner != "" && owner != workerID {
		return ErrWorkerMismatch
	}
	return ErrNotRendering
}

// Finish 把 rendering 任务置为 done 或 failed（兼容无 WorkerID/无 poster 场景，委托给 FinishWithMedia）。
func (s *Store) Finish(id, status, reason, videoPath string) error {
	var videoKey string
	if status == StatusDone && videoPath != "" {
		videoKey = fmt.Sprintf("outputs/%s.mp4", id)
	}
	return s.FinishWithMedia(id, "", status, reason, videoKey, "")
}

// FinishWithMedia 带严格 Worker 归属校验地终结 rendering 任务，并持久化 video_key / poster_key。
func (s *Store) FinishWithMedia(id, workerID, status, reason, videoKey, posterKey string) error {
	var res sql.Result
	var err error
	now := time.Now().Unix()
	if status == StatusDone {
		res, err = s.db.Exec(`UPDATE jobs SET status = ?, stage = ?, progress = 100, error = '', video_key = ?, poster_key = ?, updated_at = ?
			WHERE id = ? AND status = ? AND (worker_id = '' OR worker_id = ?)`,
			StatusDone, "rendered", videoKey, posterKey, now, id, StatusRendering, workerID)
	} else {
		res, err = s.db.Exec(`UPDATE jobs SET status = ?, error = ?, updated_at = ?
			WHERE id = ? AND status = ? AND (worker_id = '' OR worker_id = ?)`,
			StatusFailed, reason, now, id, StatusRendering, workerID)
	}
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 1 {
		return nil
	}
	return s.requireRenderingOwner(id, workerID)
}

// ClaimNext 原子领取一个 ready_to_render 任务并置为 rendering（worker_id 为空串，兼容既有单测）。
// 按 priority DESC, created_at ASC, rowid ASC 排序；无任务时返回 (nil, nil)。
func (s *Store) ClaimNext() (*Job, error) {
	return s.ClaimNextWithWorkerID("")
}

// ClaimNextByWorker 是 ClaimNextWithWorkerID 的规范别名。
func (s *Store) ClaimNextByWorker(workerID string) (*Job, error) {
	return s.ClaimNextWithWorkerID(workerID)
}

// ClaimNextWithWorkerID 原子领取一个 ready_to_render 任务并绑定 workerID 租约归属。
func (s *Store) ClaimNextWithWorkerID(workerID string) (*Job, error) {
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
	now := time.Now().Unix()
	res, err := tx.Exec(`UPDATE jobs SET status = ?, stage = ?, progress = ?, worker_id = ?, updated_at = ? WHERE id = ? AND status = ?`,
		StatusRendering, "claimed", 0, workerID, now, j.ID, StatusReadyToRender)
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
	j.WorkerID = workerID
	j.QueuePosition = 0
	j.UpdatedAt = time.Unix(now, 0)
	return j, nil
}

// ReapStale 在单个 SQLite 事务内回收超时失联的 rendering 与卡死的 analyzing 任务：
//   - rendering 超过 renderTimeout 未心跳：retry_count < maxRetries 则重排为 ready_to_render（retry_count+1, worker_id=”），否则置为 failed；
//   - analyzing 超过 analyzeTimeout 未更新：直接置为 failed。
func (s *Store) ReapStale(now time.Time, renderTimeout, analyzeTimeout time.Duration, maxRetries int) (ReapReport, error) {
	var rep ReapReport
	if now.IsZero() {
		now = time.Now()
	}
	if maxRetries < 0 {
		maxRetries = 0
	}

	tx, err := s.db.Begin()
	if err != nil {
		return rep, err
	}
	defer tx.Rollback()

	nowSec := now.Unix()

	if renderTimeout > 0 {
		cutoff := now.Add(-renderTimeout).Unix()
		type staleRender struct {
			id         string
			retryCount int
		}
		rows, err := tx.Query(`SELECT id, retry_count FROM jobs WHERE status = ? AND updated_at <= ?`, StatusRendering, cutoff)
		if err != nil {
			return rep, err
		}
		var stale []staleRender
		for rows.Next() {
			var item staleRender
			if err := rows.Scan(&item.id, &item.retryCount); err != nil {
				rows.Close()
				return rep, err
			}
			stale = append(stale, item)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return rep, err
		}
		rows.Close()

		for _, item := range stale {
			if item.retryCount < maxRetries {
				res, err := tx.Exec(
					`UPDATE jobs SET status = ?, stage = ?, progress = 0, retry_count = retry_count + 1, worker_id = '', updated_at = ?
					 WHERE id = ? AND status = ?`,
					StatusReadyToRender, "requeued_lease_timeout", nowSec, item.id, StatusRendering,
				)
				if err != nil {
					return rep, err
				}
				if n, _ := res.RowsAffected(); n == 1 {
					rep.RenderRequeued++
				}
			} else {
				res, err := tx.Exec(
					`UPDATE jobs SET status = ?, error = ?, worker_id = '', updated_at = ?
					 WHERE id = ? AND status = ?`,
					StatusFailed, "渲染超时（worker 心跳失联，已达最大重试次数）", nowSec, item.id, StatusRendering,
				)
				if err != nil {
					return rep, err
				}
				if n, _ := res.RowsAffected(); n == 1 {
					rep.RenderFailed++
					rep.FailedJobIDs = append(rep.FailedJobIDs, item.id)
				}
			}
		}
	}

	if analyzeTimeout > 0 {
		cutoff := now.Add(-analyzeTimeout).Unix()
		rows, err := tx.Query(`SELECT id FROM jobs WHERE status = ? AND updated_at <= ?`, StatusAnalyzing, cutoff)
		if err != nil {
			return rep, err
		}
		var staleIDs []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return rep, err
			}
			staleIDs = append(staleIDs, id)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return rep, err
		}
		rows.Close()

		for _, id := range staleIDs {
			res, err := tx.Exec(
				`UPDATE jobs SET status = ?, error = ?, updated_at = ?
				 WHERE id = ? AND status = ?`,
				StatusFailed, "回放拉取或解析超时，请重试", nowSec, id, StatusAnalyzing,
			)
			if err != nil {
				return rep, err
			}
			if n, _ := res.RowsAffected(); n == 1 {
				rep.AnalyzeFailed++
				rep.FailedJobIDs = append(rep.FailedJobIDs, id)
			}
		}
	}

	if err := tx.Commit(); err != nil {
		return rep, err
	}
	return rep, nil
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

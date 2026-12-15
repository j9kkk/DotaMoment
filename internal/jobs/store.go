// Package jobs 实现任务状态机与持久化：SQLite 存任务，文件系统存回放与成片。
package jobs

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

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

// ErrNotFound 表示任务不存在。
var ErrNotFound = errors.New("job not found")

// ErrNotRendering 表示任务已处于终态（done/failed），
// 迟到的 worker 心跳/结果不允许把终态覆盖回 rendering 或改写已有成片。
var ErrNotRendering = errors.New("job is not rendering")

// ErrJobActive 表示任务仍在 analyzing/rendering 中，不允许删除。
var ErrJobActive = errors.New("job is in flight")

// Job 是一条任务记录的完整视图。
type Job struct {
	ID         string               `json:"job_id"`
	MatchID    int64                `json:"match_id"`
	Steam32ID  int64                `json:"steam32_id"`
	TemplateID string               `json:"template_id"`
	Status     string               `json:"status"`
	Stage      string               `json:"stage"`
	Progress   int                  `json:"progress"`
	Error      string               `json:"error,omitempty"`
	Highlights *analyzer.Highlights `json:"highlights,omitempty"`
	VideoURL   string               `json:"video_url,omitempty"`
	ReplayPath string               `json:"-"`
	CreatedAt  time.Time            `json:"created_at"`
	UpdatedAt  time.Time            `json:"updated_at"`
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
	// 旧库兼容：幂等补 template_id 列。
	hasTemplateID, err := s.hasColumn("jobs", "template_id")
	if err != nil {
		return fmt.Errorf("检查 jobs 表结构失败: %w", err)
	}
	if !hasTemplateID {
		if _, err := s.db.Exec(`ALTER TABLE jobs ADD COLUMN template_id TEXT NOT NULL DEFAULT 'esports-clean-16x9'`); err != nil {
			return fmt.Errorf("迁移 jobs.template_id 失败: %w", err)
		}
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

// Create 新建一条 analyzing 任务；templateID 为空时落到默认模板。
func (s *Store) Create(id string, matchID, steam32ID int64, templateID string) (*Job, error) {
	if templateID == "" {
		templateID = DefaultTemplateID
	}
	now := time.Now().Unix()
	if _, err := s.db.Exec(
		`INSERT INTO jobs (id, match_id, steam32_id, template_id, status, stage, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		id, matchID, steam32ID, templateID, StatusAnalyzing, "queued", now, now,
	); err != nil {
		return nil, err
	}
	return s.Get(id)
}

const jobColumns = `id, match_id, steam32_id, template_id, status, stage, progress, error, highlights, replay_path, created_at, updated_at`

func scanJob(sc interface{ Scan(...any) error }) (*Job, error) {
	var (
		j          Job
		highlights string
		created    int64
		updated    int64
	)
	if err := sc.Scan(&j.ID, &j.MatchID, &j.Steam32ID, &j.TemplateID, &j.Status, &j.Stage, &j.Progress,
		&j.Error, &highlights, &j.ReplayPath, &created, &updated); err != nil {
		return nil, err
	}
	j.CreatedAt = time.Unix(created, 0)
	j.UpdatedAt = time.Unix(updated, 0)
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

// Get 读取单条任务。
func (s *Store) Get(id string) (*Job, error) {
	row := s.db.QueryRow(`SELECT `+jobColumns+` FROM jobs WHERE id = ?`, id)
	j, err := scanJob(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return j, err
}

// FindReusable 返回同 (match_id, steam32_id, template_id) 且状态不是 failed 的最新任务。
// 没有可复用的任务时返回 (nil, nil)。
func (s *Store) FindReusable(matchID, steam32ID int64, templateID string) (*Job, error) {
	if templateID == "" {
		templateID = DefaultTemplateID
	}
	row := s.db.QueryRow(`SELECT `+jobColumns+` FROM jobs
		WHERE match_id = ? AND steam32_id = ? AND template_id = ? AND status != ?
		ORDER BY created_at DESC, rowid DESC LIMIT 1`, matchID, steam32ID, templateID, StatusFailed)
	j, err := scanJob(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return j, nil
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
	defer rows.Close()
	out := make([]*Job, 0, limit)
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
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
// 无任务时返回 (nil, nil)。
func (s *Store) ClaimNext() (*Job, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	row := tx.QueryRow(`SELECT ` + jobColumns + ` FROM jobs WHERE status = '` + StatusReadyToRender + `' ORDER BY created_at ASC, rowid ASC LIMIT 1`)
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

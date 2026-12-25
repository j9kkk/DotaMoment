// Package jobs 实现任务状态机与持久化：SQLite 存任务，文件系统存回放与成片。
package jobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	_ "modernc.org/sqlite"

	"github.com/j9kkk/dotamoment/internal/analyzer"
	"github.com/j9kkk/dotamoment/internal/billing"
)

// 任务状态机：analyzing → ready_to_render → rendering → done，任一阶段可 → failed 或用户主动 → cancelled。
const (
	StatusAnalyzing     = "analyzing"
	StatusReadyToRender = "ready_to_render"
	StatusRendering     = "rendering"
	StatusDone          = "done"
	StatusFailed        = "failed"
	StatusCancelled     = "cancelled"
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

// ErrJobNotCancellable 表示任务已处于终态（done/failed/cancelled），不能再主动终止。
var ErrJobNotCancellable = errors.New("job cannot be cancelled")

// ErrJobNotDone 表示任务尚未完成，不能投稿或设为公开广场精选。
var ErrJobNotDone = errors.New("job is not done")

// CustomClipReq 是用户手动指定的回放时间段（游戏内秒数）。
type CustomClipReq struct {
	StartSec float64              `json:"start_sec"`
	EndSec   float64              `json:"end_sec"`
	Label    string               `json:"label,omitempty"`
	Type     string               `json:"type,omitempty"`
	Tags     []string             `json:"tags,omitempty"`
	Camera   *analyzer.CameraPlan `json:"camera,omitempty"`
	Summary  string               `json:"summary,omitempty"`
}

// RenderOptions 是任务级渲染选项，持久化到 jobs.options_json。
type RenderOptions struct {
	Quality     string          `json:"quality,omitempty"`
	BGM         string          `json:"bgm,omitempty"`
	Watermark   *bool           `json:"watermark,omitempty"`
	ShowCallout *bool           `json:"show_callout,omitempty"`
	CustomTag   string          `json:"custom_tag,omitempty"`
	CustomClips []CustomClipReq `json:"custom_clips,omitempty"`
	ClipSource  string          `json:"clip_source,omitempty"`
}

// WorkerRenderOptions 是 POST /api/worker/claim 透传给渲染 worker 的精简选项视图。
type WorkerRenderOptions struct {
	Quality     string `json:"quality"`
	BGM         string `json:"bgm"`
	Watermark   *bool  `json:"watermark"`
	ShowCallout *bool  `json:"show_callout,omitempty"`
	CustomTag   string `json:"custom_tag"`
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
	if o.ShowCallout != nil {
		v := *o.ShowCallout
		out.ShowCallout = &v
	}
	out.CustomTag = strings.TrimSpace(o.CustomTag)
	if len(o.CustomClips) > 0 {
		out.CustomClips = make([]CustomClipReq, len(o.CustomClips))
		for i, c := range o.CustomClips {
			var tags []string
			if len(c.Tags) > 0 {
				for _, t := range c.Tags {
					if trimmed := strings.TrimSpace(t); trimmed != "" {
						tags = append(tags, trimmed)
					}
				}
			}
			cam := analyzer.NormalizeCameraPlan(c.Camera)
			summary := strings.TrimSpace(c.Summary)
			if cam == nil || cam.Mode != analyzer.ViewModePlayerView {
				summary = stripPlayerViewSummaryTag(summary)
			}
			out.CustomClips[i] = CustomClipReq{
				StartSec: c.StartSec,
				EndSec:   c.EndSec,
				Label:    strings.TrimSpace(c.Label),
				Type:     strings.TrimSpace(c.Type),
				Tags:     tags,
				Camera:   cam,
				Summary:  summary,
			}
		}
		out.ClipSource = strings.TrimSpace(o.ClipSource)
	}
	return out
}

// Validate 校验渲染选项是否合法；建议先调用 Normalize。
func (o *RenderOptions) Validate() error {
	if o != nil {
		if rawCS := strings.TrimSpace(o.ClipSource); rawCS != "" && rawCS != "custom" && rawCS != "preview" {
			return fmt.Errorf("clip_source 仅支持 %q 或 %q", "custom", "preview")
		}
	}
	n := o.Normalize()
	if n.ClipSource != "" && n.ClipSource != "custom" && n.ClipSource != "preview" {
		return fmt.Errorf("clip_source 仅支持 %q 或 %q", "custom", "preview")
	}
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
	if (a.ShowCallout == nil) != (b.ShowCallout == nil) {
		return false
	}
	if a.ShowCallout != nil && *a.ShowCallout != *b.ShowCallout {
		return false
	}
	if len(a.CustomClips) != len(b.CustomClips) {
		return false
	}
	for i := range a.CustomClips {
		if !customClipReqEqual(a.CustomClips[i], b.CustomClips[i]) {
			return false
		}
	}
	return true
}

func stripPlayerViewSummaryTag(summary string) string {
	const tag = "（第一视角）"
	if !strings.Contains(summary, tag) {
		return summary
	}
	return strings.TrimSpace(strings.ReplaceAll(summary, tag, ""))
}

func normalizeHighlightsCopy(h *analyzer.Highlights) *analyzer.Highlights {
	if h == nil {
		return nil
	}
	cp := *h
	if len(h.Clips) > 0 {
		cp.Clips = make([]analyzer.Clip, len(h.Clips))
		copy(cp.Clips, h.Clips)
	}
	analyzer.NormalizeHighlightsCameras(&cp)
	return &cp
}

func customClipReqEqual(a, b CustomClipReq) bool {
	if a.StartSec != b.StartSec || a.EndSec != b.EndSec ||
		a.Label != b.Label || a.Type != b.Type || a.Summary != b.Summary {
		return false
	}
	if len(a.Tags) != len(b.Tags) {
		return false
	}
	for i := range a.Tags {
		if a.Tags[i] != b.Tags[i] {
			return false
		}
	}
	return cameraPlanEqual(a.Camera, b.Camera)
}

func cameraPlanEqual(a, b *analyzer.CameraPlan) bool {
	if a == nil || b == nil {
		return a == b
	}
	if a.Mode != b.Mode || a.Reason != b.Reason || len(a.Cues) != len(b.Cues) {
		return false
	}
	for i := range a.Cues {
		ca, cb := a.Cues[i], b.Cues[i]
		if ca.AtSec != cb.AtSec || ca.Mode != cb.Mode || ca.ShoulderView != cb.ShoulderView {
			return false
		}
		if (ca.SubjectSlot == nil) != (cb.SubjectSlot == nil) {
			return false
		}
		if ca.SubjectSlot != nil && *ca.SubjectSlot != *cb.SubjectSlot {
			return false
		}
	}
	return true
}

// WorkerOptions 返回透传给渲染 worker 的选项子集（quality/bgm/watermark/show_callout/custom_tag）。
func (o *RenderOptions) WorkerOptions() WorkerRenderOptions {
	n := o.Normalize()
	return WorkerRenderOptions{
		Quality:     n.Quality,
		BGM:         n.BGM,
		Watermark:   n.Watermark,
		ShowCallout: n.ShowCallout,
		CustomTag:   n.CustomTag,
	}
}

// 任务计费状态机（AUTH_ENABLED=0 时恒为 none）。
const (
	BillingStateNone       = "none"
	BillingStateGuestQuota = "guest_quota"
	BillingStateSubQuota   = "sub_quota"
	BillingStateFrozen     = "frozen"
	BillingStateSettled    = "settled"
	BillingStateRefunded   = "refunded"
)

// beijingLoc 统一用于管理后台“今日”统计与访客配额日期（UTC+8）。
var beijingLoc = time.FixedZone("CST", 8*3600)

// JobBillingInfo 在单事务内向 billing/auth 钩子传递最小计费上下文。
type JobBillingInfo struct {
	JobID        string
	UserID       string // "u_..." 或 "guest:<gid>"
	ClientIP     string
	BillingState string // "none" | "guest_quota" | "sub_quota" | "frozen" | "settled" | "refunded"
	CostCredits  int
	CreatedAt    time.Time
}

// LifecycleHooks 注入任务终结/删除时的单事务计费结算与退款钩子（AUTH_ENABLED=0 时为 nil）。
type LifecycleHooks struct {
	// OnJobDoneTx 与 jobs 置 done 在同一 *sql.Tx 内执行；返回新的 billing_state（如 "settled"）。
	OnJobDoneTx func(tx *sql.Tx, info JobBillingInfo) (newBillingState string, err error)
	// OnJobFailedTx 与 jobs 置 failed 或 DELETE ready_to_render 在同一 *sql.Tx 内执行；返回新的 billing_state（如 "refunded"）。
	OnJobFailedTx func(tx *sql.Tx, info JobBillingInfo) (newBillingState string, err error)
}

// CreateParams 描述单事务创建任务所需的完整参数（含 Phase 2/4 归属、批次、计费与分享令牌）。
type CreateParams struct {
	ID           string
	BatchID      string
	MatchID      int64
	Steam32ID    int64
	TemplateID   string
	Priority     int
	Options      *RenderOptions
	ClientIP     string
	UserID       string
	CostCredits  int
	BillingState string
	ShareToken   string
}

// BatchCreateItem 描述批量单事务建单中的单个子任务及前置扣费/扣配额回调。
type BatchCreateItem struct {
	Params       CreateParams
	BeforeInsert func(tx *sql.Tx) error
}

// MatchPreview 表示缓存于 SQLite match_previews 表的对局高光预览结果。
type MatchPreview struct {
	MatchID    int64
	Steam32ID  int64
	Highlights *analyzer.Highlights
	ReplayPath string
	CreatedAt  time.Time
	ExpiresAt  time.Time
}

const maxMatchPreviews = 500

// Job 是一条任务记录的完整视图。
type Job struct {
	ID            string               `json:"job_id"`
	BatchID       string               `json:"batch_id,omitempty"`
	MatchID       int64                `json:"match_id"`
	Steam32ID     int64                `json:"steam32_id"`
	TemplateID    string               `json:"template_id"`
	Priority      int                  `json:"priority"`
	RenderOptions *RenderOptions       `json:"render_options,omitempty"`
	QueuePosition int                  `json:"queue_position"`
	Status          string               `json:"status"`
	Stage           string               `json:"stage"`
	StageDetail     string               `json:"stage_detail,omitempty"`
	Progress        int                  `json:"progress"`
	QueueInfo       *QueueInfo           `json:"queue_info,omitempty"`
	Error           string               `json:"error,omitempty"`
	Highlights      *analyzer.Highlights `json:"highlights,omitempty"`
	VideoURL        string               `json:"video_url,omitempty"`
	PosterURL       string               `json:"poster_url,omitempty"`
	CoverURL        string               `json:"cover_url,omitempty"`
	RetryCount      int                  `json:"retry_count,omitempty"`
	WorkerID        string               `json:"worker_id,omitempty"`
	UserID          string               `json:"user_id,omitempty"`
	CostCredits     int                  `json:"cost_credits,omitempty"`
	BillingState    string               `json:"billing_state,omitempty"`
	ShareToken      string               `json:"share_token,omitempty"`
	MediaExpired    bool                 `json:"media_expired,omitempty"`
	MediaExpiredAt  string               `json:"media_expired_at,omitempty"`
	MediaExpiresAt  string               `json:"media_expires_at,omitempty"`
	MasterReused    bool                 `json:"master_reused,omitempty"`
	IsPublic        bool                 `json:"is_public"`
	IsFeatured      bool                 `json:"is_featured"`
	ViewCount       int                  `json:"view_count"`
	LikeCount       int                  `json:"like_count"`
	LikedByMe       bool                 `json:"liked_by_me"`
	NeedsRecord     bool                 `json:"-"`
	ReadyAt         *time.Time           `json:"ready_at,omitempty"`
	RenderStartedAt *time.Time           `json:"render_started_at,omitempty"`
	FinishedAt      *time.Time           `json:"finished_at,omitempty"`
	ClientIP        string               `json:"-"`
	VideoKey        string               `json:"-"`
	PosterKey       string               `json:"-"`
	CoverKey        string               `json:"-"`
	ReplayPath      string               `json:"-"`
	CreatedAt       time.Time            `json:"created_at"`
	UpdatedAt       time.Time            `json:"updated_at"`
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
	db       *sql.DB
	dataDir  string
	hooks    *LifecycleHooks
	onCancel func(jobID string) error
}

// DB 返回底层共享 SQLite 连接（WAL + MaxOpenConns(1)），供 auth/billing/payment 共享单库原子事务。
func (s *Store) DB() *sql.DB { return s.db }

// SetLifecycleHooks 注入任务终结/删除时的单事务计费钩子（nil 表示关闭）。
func (s *Store) SetLifecycleHooks(hooks *LifecycleHooks) { s.hooks = hooks }

// SetOnJobCancelled 注入任务主动终止（Cancel）成功提交后的可选清理钩子（例如清理未发送订阅），保持模块解耦。
func (s *Store) SetOnJobCancelled(fn func(jobID string) error) { s.onCancel = fn }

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

// CoverPath 返回某任务的自动电竞封面图路径。
func (s *Store) CoverPath(jobID string) string {
	return filepath.Join(s.OutputDir(), jobID+"-cover.jpg")
}

// HasMasterTape 检查 data/clips/{match_id}_{steam32_id} 是否已存在干净母带（timeline.json 或非空 .mp4）。
func (s *Store) HasMasterTape(matchID, steam32ID int64) bool {
	if s == nil || matchID <= 0 || steam32ID <= 0 {
		return false
	}
	dir := filepath.Join(s.ClipsDir(), fmt.Sprintf("%d_%d", matchID, steam32ID))
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if name == "timeline.json" || strings.HasSuffix(name, ".mp4") {
			if info, serr := e.Info(); serr == nil && info.Size() > 0 {
				return true
			}
		}
	}
	return false
}

func (s *Store) migrate() error {
	const schema = `
CREATE TABLE IF NOT EXISTS jobs (
	id TEXT PRIMARY KEY,
	match_id INTEGER NOT NULL,
	steam32_id INTEGER NOT NULL,
	template_id TEXT NOT NULL DEFAULT 'cinema-combat-16x9',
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
		{"template_id", `ALTER TABLE jobs ADD COLUMN template_id TEXT NOT NULL DEFAULT 'cinema-combat-16x9'`},
		{"priority", `ALTER TABLE jobs ADD COLUMN priority INTEGER NOT NULL DEFAULT 0`},
		{"options_json", `ALTER TABLE jobs ADD COLUMN options_json TEXT NOT NULL DEFAULT ''`},
		{"retry_count", `ALTER TABLE jobs ADD COLUMN retry_count INTEGER NOT NULL DEFAULT 0`},
		{"worker_id", `ALTER TABLE jobs ADD COLUMN worker_id TEXT NOT NULL DEFAULT ''`},
		{"client_ip", `ALTER TABLE jobs ADD COLUMN client_ip TEXT NOT NULL DEFAULT ''`},
		{"video_key", `ALTER TABLE jobs ADD COLUMN video_key TEXT NOT NULL DEFAULT ''`},
		{"poster_key", `ALTER TABLE jobs ADD COLUMN poster_key TEXT NOT NULL DEFAULT ''`},
		{"user_id", `ALTER TABLE jobs ADD COLUMN user_id TEXT NOT NULL DEFAULT ''`},
		{"cost_credits", `ALTER TABLE jobs ADD COLUMN cost_credits INTEGER NOT NULL DEFAULT 0`},
		{"billing_state", `ALTER TABLE jobs ADD COLUMN billing_state TEXT NOT NULL DEFAULT 'none'`},
		{"share_token", `ALTER TABLE jobs ADD COLUMN share_token TEXT NOT NULL DEFAULT ''`},
		{"batch_id", `ALTER TABLE jobs ADD COLUMN batch_id TEXT NOT NULL DEFAULT ''`},
		{"cover_key", `ALTER TABLE jobs ADD COLUMN cover_key TEXT NOT NULL DEFAULT ''`},
		{"media_expired_at", `ALTER TABLE jobs ADD COLUMN media_expired_at TEXT NOT NULL DEFAULT ''`},
		{"stage_detail", `ALTER TABLE jobs ADD COLUMN stage_detail TEXT NOT NULL DEFAULT ''`},
		{"ready_at", `ALTER TABLE jobs ADD COLUMN ready_at INTEGER NOT NULL DEFAULT 0`},
		{"render_started_at", `ALTER TABLE jobs ADD COLUMN render_started_at INTEGER NOT NULL DEFAULT 0`},
		{"finished_at", `ALTER TABLE jobs ADD COLUMN finished_at INTEGER NOT NULL DEFAULT 0`},
		{"master_reused", `ALTER TABLE jobs ADD COLUMN master_reused INTEGER NOT NULL DEFAULT 0`},
		{"needs_record", `ALTER TABLE jobs ADD COLUMN needs_record INTEGER NOT NULL DEFAULT 0`},
		{"is_public", `ALTER TABLE jobs ADD COLUMN is_public INTEGER NOT NULL DEFAULT 0`},
		{"is_featured", `ALTER TABLE jobs ADD COLUMN is_featured INTEGER NOT NULL DEFAULT 0`},
		{"view_count", `ALTER TABLE jobs ADD COLUMN view_count INTEGER NOT NULL DEFAULT 0`},
		{"like_count", `ALTER TABLE jobs ADD COLUMN like_count INTEGER NOT NULL DEFAULT 0`},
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
	if _, err := s.db.Exec(`CREATE INDEX IF NOT EXISTS idx_jobs_user_created ON jobs(user_id, created_at DESC)`); err != nil {
		return fmt.Errorf("创建用户任务索引失败: %w", err)
	}
	if _, err := s.db.Exec(`CREATE INDEX IF NOT EXISTS idx_jobs_billing_frozen ON jobs(billing_state) WHERE billing_state = 'frozen'`); err != nil {
		return fmt.Errorf("创建冻结计费索引失败: %w", err)
	}
	if _, err := s.db.Exec(`CREATE INDEX IF NOT EXISTS idx_jobs_share_token ON jobs(share_token) WHERE share_token != ''`); err != nil {
		return fmt.Errorf("创建分享令牌索引失败: %w", err)
	}
	if _, err := s.db.Exec(`CREATE INDEX IF NOT EXISTS idx_jobs_batch_id ON jobs(batch_id) WHERE batch_id != ''`); err != nil {
		return fmt.Errorf("创建批次索引失败: %w", err)
	}
	const previewSchema = `
CREATE TABLE IF NOT EXISTS match_previews (
	match_id INTEGER NOT NULL,
	steam32_id INTEGER NOT NULL,
	highlights_json TEXT NOT NULL,
	replay_path TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	expires_at INTEGER NOT NULL,
	PRIMARY KEY (match_id, steam32_id)
);
CREATE INDEX IF NOT EXISTS idx_match_previews_exp ON match_previews(expires_at);
`
	if _, err := s.db.Exec(previewSchema); err != nil {
		return fmt.Errorf("初始化 match_previews 表失败: %w", err)
	}
	const masterTapeSchema = `
CREATE TABLE IF NOT EXISTS master_tapes (
	tape_key TEXT PRIMARY KEY,
	match_id INTEGER NOT NULL,
	steam32_id INTEGER NOT NULL,
	hud_mode TEXT NOT NULL,
	size TEXT NOT NULL,
	fps INTEGER NOT NULL,
	clips_hash TEXT NOT NULL,
	storage_prefix TEXT NOT NULL,
	manifest_json TEXT NOT NULL,
	total_bytes INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL,
	expires_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_master_tapes_exp ON master_tapes(expires_at);
`
	if _, err := s.db.Exec(masterTapeSchema); err != nil {
		return fmt.Errorf("初始化 master_tapes 表失败: %w", err)
	}
	const showcaseSchema = `
CREATE INDEX IF NOT EXISTS idx_jobs_public_showcase ON jobs(is_public, is_featured DESC, created_at DESC);

CREATE TABLE IF NOT EXISTS job_likes (
	job_id TEXT NOT NULL,
	actor_key TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	PRIMARY KEY (job_id, actor_key)
);
CREATE INDEX IF NOT EXISTS idx_job_likes_actor ON job_likes(actor_key);

CREATE TABLE IF NOT EXISTS job_views (
	job_id TEXT NOT NULL,
	actor_key TEXT NOT NULL,
	bucket_hour INTEGER NOT NULL,
	created_at INTEGER NOT NULL,
	PRIMARY KEY (job_id, actor_key, bucket_hour)
);
CREATE INDEX IF NOT EXISTS idx_job_views_job ON job_views(job_id);
`
	if _, err := s.db.Exec(showcaseSchema); err != nil {
		return fmt.Errorf("初始化 showcase 互动表失败: %w", err)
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
	return s.CreateWithBillingTx(CreateParams{
		ID:           id,
		MatchID:      matchID,
		Steam32ID:    steam32ID,
		TemplateID:   templateID,
		Priority:     priority,
		Options:      opts,
		ClientIP:     clientIP,
		BillingState: BillingStateNone,
	}, nil)
}

// CreateInTx 在调用方已开启的 SQLite 事务内插入一条 analyzing 任务记录。
func (s *Store) CreateInTx(tx *sql.Tx, p CreateParams) error {
	if tx == nil {
		return errors.New("jobs: tx is nil")
	}
	templateID := p.TemplateID
	if templateID == "" {
		templateID = DefaultTemplateID
	}
	norm := p.Options.Normalize()
	optRaw, err := json.Marshal(norm)
	if err != nil {
		return fmt.Errorf("序列化渲染选项失败: %w", err)
	}
	billingState := strings.TrimSpace(p.BillingState)
	if billingState == "" {
		billingState = BillingStateNone
	}
	now := time.Now().Unix()
	_, err = tx.Exec(
		`INSERT INTO jobs (id, batch_id, match_id, steam32_id, template_id, priority, options_json, status, stage, client_ip, user_id, cost_credits, billing_state, share_token, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.ID, strings.TrimSpace(p.BatchID), p.MatchID, p.Steam32ID, templateID, p.Priority, string(optRaw),
		StatusAnalyzing, "queued", strings.TrimSpace(p.ClientIP),
		strings.TrimSpace(p.UserID), p.CostCredits, billingState, strings.TrimSpace(p.ShareToken),
		now, now,
	)
	return err
}

// CreateWithBillingTx 在单个 SQLite 事务内先执行计费/配额扣减回调再插入任务，保证原子一致。
func (s *Store) CreateWithBillingTx(p CreateParams, beforeInsert func(tx *sql.Tx) error) (*Job, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	if beforeInsert != nil {
		if err := beforeInsert(tx); err != nil {
			return nil, err
		}
	}
	if err := s.CreateInTx(tx, p); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.Get(p.ID)
}

// CreateBatchWithBillingTx 在单个 SQLite 事务内顺序执行所有子项的计费回调并插入任务，
// 任意子项失败时整体回滚，绝不产生半截批次或部分冻结积分。
func (s *Store) CreateBatchWithBillingTx(items []BatchCreateItem) ([]*Job, error) {
	if len(items) == 0 {
		return []*Job{}, nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	for _, item := range items {
		if item.BeforeInsert != nil {
			if err := item.BeforeInsert(tx); err != nil {
				return nil, err
			}
		}
		if err := s.CreateInTx(tx, item.Params); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}

	out := make([]*Job, 0, len(items))
	for _, item := range items {
		j, gerr := s.Get(item.Params.ID)
		if gerr != nil {
			return nil, gerr
		}
		out = append(out, j)
	}
	return out, nil
}

// GetValidPreview 查询未过期的对局高光预览缓存；不存在或已过期时返回 (nil, nil)。
func (s *Store) GetValidPreview(matchID, steam32ID int64, now time.Time) (*MatchPreview, error) {
	if s == nil || matchID <= 0 || steam32ID <= 0 {
		return nil, nil
	}
	if now.IsZero() {
		now = time.Now()
	}
	var (
		raw        string
		replayPath string
		createdAt  int64
		expiresAt  int64
	)
	err := s.db.QueryRow(
		`SELECT highlights_json, replay_path, created_at, expires_at FROM match_previews WHERE match_id = ? AND steam32_id = ? AND expires_at > ?`,
		matchID, steam32ID, now.Unix(),
	).Scan(&raw, &replayPath, &createdAt, &expiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var h analyzer.Highlights
	if err := json.Unmarshal([]byte(raw), &h); err != nil {
		return nil, fmt.Errorf("解析 match_previews.highlights_json 失败: %w", err)
	}
	analyzer.NormalizeHighlightsCameras(&h)
	return &MatchPreview{
		MatchID:    matchID,
		Steam32ID:  steam32ID,
		Highlights: &h,
		ReplayPath: replayPath,
		CreatedAt:  time.Unix(createdAt, 0).UTC(),
		ExpiresAt:  time.Unix(expiresAt, 0).UTC(),
	}, nil
}

// GetMatchPreview 是 GetValidPreview 的规范别名。
func (s *Store) GetMatchPreview(matchID, steam32ID int64, now time.Time) (*MatchPreview, error) {
	return s.GetValidPreview(matchID, steam32ID, now)
}

// HasValidPreview 检查 (match_id, steam32_id) 当前是否命中未过期的预览缓存，
// 供 billing/jobs 服务端防伪造 clip_source="preview" 校验使用。
func (s *Store) HasValidPreview(matchID, steam32ID int64) bool {
	if s == nil || matchID <= 0 || steam32ID <= 0 {
		return false
	}
	var exists int
	err := s.db.QueryRow(
		`SELECT 1 FROM match_previews WHERE match_id = ? AND steam32_id = ? AND expires_at > ? LIMIT 1`,
		matchID, steam32ID, time.Now().Unix(),
	).Scan(&exists)
	return err == nil && exists == 1
}

// LookupPreviewMeta 查询 (match_id, steam32_id) 当前有效预览缓存的元数据（含对局时长），
// 供 /api/billing/estimate 与 POST /api/jobs 共享同一套 clip_source="preview" 边界校验内核。
func (s *Store) LookupPreviewMeta(matchID, steam32ID int64) (billing.MatchPreviewMeta, bool) {
	if s == nil || matchID <= 0 || steam32ID <= 0 {
		return billing.MatchPreviewMeta{}, false
	}
	prev, err := s.GetValidPreview(matchID, steam32ID, time.Now())
	if err != nil || prev == nil || prev.Highlights == nil {
		return billing.MatchPreviewMeta{}, false
	}
	return billing.MatchPreviewMeta{
		Valid:            true,
		MatchDurationSec: prev.Highlights.MatchDurationSec,
	}, true
}

// MarkMediaExpired 幂等标记指定任务的本地成片已过期被清理（写入 RFC3339 时间戳）。
// 任务不存在或已删除时静默返回 nil，避免孤儿文件清理报错。
func (s *Store) MarkMediaExpired(jobID string, at time.Time) error {
	if s == nil {
		return nil
	}
	id := strings.TrimSpace(jobID)
	if id == "" {
		return nil
	}
	if at.IsZero() {
		at = time.Now()
	}
	ts := at.UTC().Format(time.RFC3339)
	_, err := s.db.Exec(
		`UPDATE jobs SET media_expired_at = ? WHERE id = ? AND media_expired_at = ''`,
		ts, id,
	)
	return err
}

// UpsertPreview 写入或刷新对局预览缓存：先清理过期记录，再按 500 条上限淘汰最旧记录。
func (s *Store) UpsertPreview(matchID, steam32ID int64, h *analyzer.Highlights, replayPath string, now, expiresAt time.Time) error {
	if s == nil || matchID <= 0 || steam32ID <= 0 || h == nil {
		return errors.New("jobs: invalid match preview arguments")
	}
	if now.IsZero() {
		now = time.Now()
	}
	if !expiresAt.After(now) {
		expiresAt = now.Add(24 * time.Hour)
	}
	norm := normalizeHighlightsCopy(h)
	raw, err := json.Marshal(norm)
	if err != nil {
		return fmt.Errorf("序列化预览高光失败: %w", err)
	}

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	nowUnix := now.Unix()
	expUnix := expiresAt.Unix()

	if _, err := tx.Exec(`DELETE FROM match_previews WHERE expires_at <= ?`, nowUnix); err != nil {
		return err
	}
	if _, err := tx.Exec(`
		INSERT INTO match_previews (match_id, steam32_id, highlights_json, replay_path, created_at, expires_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(match_id, steam32_id) DO UPDATE SET
			highlights_json = excluded.highlights_json,
			replay_path = excluded.replay_path,
			created_at = excluded.created_at,
			expires_at = excluded.expires_at
	`, matchID, steam32ID, string(raw), strings.TrimSpace(replayPath), nowUnix, expUnix); err != nil {
		return err
	}

	var count int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM match_previews`).Scan(&count); err != nil {
		return err
	}
	if count > maxMatchPreviews {
		excess := count - maxMatchPreviews
		if _, err := tx.Exec(`
			DELETE FROM match_previews
			WHERE rowid IN (
				SELECT rowid FROM match_previews
				WHERE NOT (match_id = ? AND steam32_id = ?)
				ORDER BY created_at ASC, rowid ASC
				LIMIT ?
			)
		`, matchID, steam32ID, excess); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SaveMatchPreview 是 UpsertPreview 的规范别名。
func (s *Store) SaveMatchPreview(matchID, steam32ID int64, h *analyzer.Highlights, replayPath string, now, expiresAt time.Time) error {
	return s.UpsertPreview(matchID, steam32ID, h, replayPath, now, expiresAt)
}

// PrunePreviews 清理全部已过期的 match_previews 缓存条目。
func (s *Store) PrunePreviews(now time.Time) (int64, error) {
	if s == nil {
		return 0, nil
	}
	if now.IsZero() {
		now = time.Now()
	}
	res, err := s.db.Exec(`DELETE FROM match_previews WHERE expires_at <= ?`, now.Unix())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// PruneExpiredPreviews 是 PrunePreviews 的规范别名。
func (s *Store) PruneExpiredPreviews(now time.Time) (int64, error) {
	return s.PrunePreviews(now)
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

const jobColumns = `id, batch_id, match_id, steam32_id, template_id, priority, options_json, status, stage, stage_detail, progress, error, highlights, replay_path, retry_count, worker_id, client_ip, video_key, poster_key, cover_key, user_id, cost_credits, billing_state, share_token, media_expired_at, master_reused, needs_record, is_public, is_featured, view_count, like_count, ready_at, render_started_at, finished_at, created_at, updated_at`

func scanJob(sc interface{ Scan(...any) error }) (*Job, error) {
	var (
		j               Job
		optionsJSON     string
		highlights      string
		masterReusedInt int
		needsRecordInt  int
		isPublicInt     int
		isFeaturedInt   int
		readyUnix       int64
		renderStartUnix int64
		finishedUnix    int64
		created         int64
		updated         int64
	)
	if err := sc.Scan(&j.ID, &j.BatchID, &j.MatchID, &j.Steam32ID, &j.TemplateID, &j.Priority, &optionsJSON,
		&j.Status, &j.Stage, &j.StageDetail, &j.Progress, &j.Error, &highlights, &j.ReplayPath,
		&j.RetryCount, &j.WorkerID, &j.ClientIP, &j.VideoKey, &j.PosterKey, &j.CoverKey,
		&j.UserID, &j.CostCredits, &j.BillingState, &j.ShareToken, &j.MediaExpiredAt,
		&masterReusedInt, &needsRecordInt, &isPublicInt, &isFeaturedInt, &j.ViewCount, &j.LikeCount,
		&readyUnix, &renderStartUnix, &finishedUnix,
		&created, &updated); err != nil {
		return nil, err
	}
	j.MasterReused = masterReusedInt != 0
	j.NeedsRecord = needsRecordInt != 0
	j.IsPublic = isPublicInt != 0
	j.IsFeatured = isFeaturedInt != 0
	if readyUnix > 0 {
		t := time.Unix(readyUnix, 0)
		j.ReadyAt = &t
	}
	if renderStartUnix > 0 {
		t := time.Unix(renderStartUnix, 0)
		j.RenderStartedAt = &t
	}
	if finishedUnix > 0 {
		t := time.Unix(finishedUnix, 0)
		j.FinishedAt = &t
	}
	j.MediaExpiredAt = strings.TrimSpace(j.MediaExpiredAt)
	if j.MediaExpiredAt != "" {
		j.MediaExpired = true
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
		if j.CoverKey != "" {
			j.CoverURL = fmt.Sprintf("/api/jobs/%s/cover", j.ID)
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
		WHERE match_id = ? AND steam32_id = ? AND template_id = ? AND status NOT IN (?, ?) AND media_expired_at = ''
		ORDER BY created_at DESC, rowid DESC`, matchID, steam32ID, templateID, StatusFailed, StatusCancelled)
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

// FindReusableWithOptionsByUser 按归属键 ownerKey 返回同 (user_id, match_id, steam32_id, template_id, render_options)
// 且状态不是 failed 的最新任务；用于 AUTH_ENABLED=1 下的多租户隔离去重。
func (s *Store) FindReusableWithOptionsByUser(ownerKey string, matchID, steam32ID int64, templateID string, opts *RenderOptions) (*Job, error) {
	if templateID == "" {
		templateID = DefaultTemplateID
	}
	rows, err := s.db.Query(`SELECT `+jobColumns+` FROM jobs
		WHERE user_id = ? AND match_id = ? AND steam32_id = ? AND template_id = ? AND status NOT IN (?, ?) AND media_expired_at = ''
		ORDER BY created_at DESC, rowid DESC`, strings.TrimSpace(ownerKey), matchID, steam32ID, templateID, StatusFailed, StatusCancelled)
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

// ListByUser 返回归属指定 ownerKey 的最近 limit 条任务，按创建时间倒序。
func (s *Store) ListByUser(ownerKey string, limit int) ([]*Job, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.Query(
		`SELECT `+jobColumns+` FROM jobs WHERE user_id = ? ORDER BY created_at DESC, rowid DESC LIMIT ?`,
		strings.TrimSpace(ownerKey), limit,
	)
	if err != nil {
		return nil, err
	}
	out := make([]*Job, 0)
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

// MigrateGuestJobs 在浏览器访客登录后，将该访客此前生成的任务平滑归集至登录账号名下。
func (s *Store) MigrateGuestJobs(ctx context.Context, guestOwnerKey, userID string) (int64, error) {
	guestOwnerKey = strings.TrimSpace(guestOwnerKey)
	userID = strings.TrimSpace(userID)
	if !strings.HasPrefix(guestOwnerKey, "guest:") || userID == "" || guestOwnerKey == userID {
		return 0, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	res, err := s.db.ExecContext(
		ctx,
		`UPDATE jobs SET user_id = ?, updated_at = ? WHERE user_id = ?`,
		userID, time.Now().Unix(), guestOwnerKey,
	)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// AdminListJobs 供管理后台按状态/用户分页查询全站任务（严格先关闭 rows 无嵌套 SQL）。
func (s *Store) AdminListJobs(status, userID string, limit, offset int) ([]*Job, int, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	if offset < 0 {
		offset = 0
	}
	var (
		conds []string
		args  []any
	)
	if st := strings.TrimSpace(status); st != "" {
		conds = append(conds, "status = ?")
		args = append(args, st)
	}
	if uid := strings.TrimSpace(userID); uid != "" {
		conds = append(conds, "user_id = ?")
		args = append(args, uid)
	}
	where := ""
	if len(conds) > 0 {
		where = " WHERE " + strings.Join(conds, " AND ")
	}

	var total int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM jobs`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	listArgs := append(append([]any{}, args...), limit, offset)
	rows, err := s.db.Query(
		`SELECT `+jobColumns+` FROM jobs`+where+` ORDER BY created_at DESC, rowid DESC LIMIT ? OFFSET ?`,
		listArgs...,
	)
	if err != nil {
		return nil, 0, err
	}
	out := make([]*Job, 0)
	for rows.Next() {
		j, serr := scanJob(rows)
		if serr != nil {
			rows.Close()
			return nil, 0, serr
		}
		out = append(out, j)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, 0, err
	}
	rows.Close()
	return out, total, nil
}

// AdminJobStats 统计全站任务总数、今日（UTC+8）新建数与各状态分布。
func (s *Store) AdminJobStats(now time.Time) (total int, today int, byStatus map[string]int, err error) {
	if now.IsZero() {
		now = time.Now()
	}
	bj := now.In(beijingLoc)
	todayStart := time.Date(bj.Year(), bj.Month(), bj.Day(), 0, 0, 0, 0, beijingLoc).UTC().Unix()

	byStatus = make(map[string]int)
	if err = s.db.QueryRow(
		`SELECT COUNT(*), COALESCE(SUM(CASE WHEN created_at >= ? THEN 1 ELSE 0 END), 0) FROM jobs`,
		todayStart,
	).Scan(&total, &today); err != nil {
		return 0, 0, nil, err
	}

	rows, err := s.db.Query(`SELECT status, COUNT(*) FROM jobs GROUP BY status`)
	if err != nil {
		return 0, 0, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var st string
		var cnt int
		if serr := rows.Scan(&st, &cnt); serr != nil {
			return 0, 0, nil, serr
		}
		byStatus[st] = cnt
	}
	if err := rows.Err(); err != nil {
		return 0, 0, nil, err
	}
	return total, today, byStatus, nil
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
// 当任务处于 ready_to_render 且注入了 LifecycleHooks 时，在同一 SQLite 事务内先触发退款钩子再删除记录，杜绝 ClaimNext 抢单窗口。
func (s *Store) DeleteReturningMedia(id string) (videoKey, posterKey string, err error) {
	videoKey, posterKey, _, err = s.DeleteReturningAllMedia(id)
	return videoKey, posterKey, err
}

// DeleteReturningAllMedia 删除任务记录、清理本地成片/poster/cover 文件，并返回全部持久化对象键。
func (s *Store) DeleteReturningAllMedia(id string) (videoKey, posterKey, coverKey string, err error) {
	tx, err := s.db.Begin()
	if err != nil {
		return "", "", "", err
	}
	defer tx.Rollback()

	var (
		status       string
		userID       string
		clientIP     string
		billingState string
		costCredits  int
		createdUnix  int64
	)
	err = tx.QueryRow(
		`SELECT status, video_key, poster_key, cover_key, user_id, client_ip, billing_state, cost_credits, created_at FROM jobs WHERE id = ?`,
		id,
	).Scan(&status, &videoKey, &posterKey, &coverKey, &userID, &clientIP, &billingState, &costCredits, &createdUnix)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", "", ErrNotFound
	}
	if err != nil {
		return "", "", "", err
	}
	if status == StatusAnalyzing || status == StatusRendering {
		return "", "", "", ErrJobActive
	}
	if status == StatusReadyToRender && s.hooks != nil && s.hooks.OnJobFailedTx != nil {
		info := JobBillingInfo{
			JobID:        id,
			UserID:       userID,
			ClientIP:     clientIP,
			BillingState: billingState,
			CostCredits:  costCredits,
			CreatedAt:    time.Unix(createdUnix, 0).UTC(),
		}
		if _, herr := s.hooks.OnJobFailedTx(tx, info); herr != nil {
			return "", "", "", herr
		}
	}
	res, err := tx.Exec(`DELETE FROM jobs WHERE id = ? AND status NOT IN (?, ?)`,
		id, StatusAnalyzing, StatusRendering)
	if err != nil {
		return "", "", "", err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return "", "", "", ErrJobActive
	}
	// 同步清理关联订阅与互动记录（若通知表已初始化，忽略表不存在错误）
	_, _ = tx.Exec(`DELETE FROM job_subscriptions WHERE job_id = ?`, id)
	_, _ = tx.Exec(`DELETE FROM job_likes WHERE job_id = ?`, id)
	_, _ = tx.Exec(`DELETE FROM job_views WHERE job_id = ?`, id)
	if err := tx.Commit(); err != nil {
		return "", "", "", err
	}
	if err := os.Remove(s.VideoPath(id)); err != nil && !os.IsNotExist(err) {
		return videoKey, posterKey, coverKey, fmt.Errorf("清理成片失败: %w", err)
	}
	if err := os.Remove(s.PosterPath(id)); err != nil && !os.IsNotExist(err) {
		return videoKey, posterKey, coverKey, fmt.Errorf("清理封面帧失败: %w", err)
	}
	if err := os.Remove(s.CoverPath(id)); err != nil && !os.IsNotExist(err) {
		return videoKey, posterKey, coverKey, fmt.Errorf("清理电竞封面失败: %w", err)
	}
	// 彻底清理 outputs 目录下可能残留的该任务附属文件（如临时文件、派生片段等）
	if matches, gerr := filepath.Glob(filepath.Join(s.OutputDir(), id+".*")); gerr == nil {
		for _, p := range matches {
			_ = os.Remove(p)
		}
	}
	if matches, gerr := filepath.Glob(filepath.Join(s.OutputDir(), id+"_*")); gerr == nil {
		for _, p := range matches {
			_ = os.Remove(p)
		}
	}
	return videoKey, posterKey, coverKey, nil
}

// Cancel 原子终止进行中的任务（analyzing / ready_to_render / rendering），
// 在同一事务内触发全额退款钩子并将 cost_credits 归零，确保主动终止不计入任何积分或配额消耗。
func (s *Store) Cancel(id string) (*Job, error) {
	return s.CancelWithMessage(id, "已由用户主动终止（未扣费）")
}

// CancelWithMessage 原子终止进行中的任务并写入自定义终止说明（供用户取消或管理员强制终止复用）。
func (s *Store) CancelWithMessage(id, errMsg string) (*Job, error) {
	msg := strings.TrimSpace(errMsg)
	if msg == "" {
		msg = "已由用户主动终止（未扣费）"
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var (
		status      string
		info        JobBillingInfo
		createdUnix int64
	)
	err = tx.QueryRow(
		`SELECT status, user_id, client_ip, billing_state, cost_credits, created_at FROM jobs WHERE id = ?`,
		id,
	).Scan(&status, &info.UserID, &info.ClientIP, &info.BillingState, &info.CostCredits, &createdUnix)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if status != StatusAnalyzing && status != StatusReadyToRender && status != StatusRendering {
		return nil, ErrJobNotCancellable
	}
	info.JobID = id
	info.CreatedAt = time.Unix(createdUnix, 0).UTC()

	now := time.Now().Unix()
	res, err := tx.Exec(
		`UPDATE jobs SET status = ?, stage = ?, error = ?, worker_id = '', updated_at = ?
		 WHERE id = ? AND status IN (?, ?, ?)`,
		StatusCancelled, StatusCancelled, msg, now,
		id, StatusAnalyzing, StatusReadyToRender, StatusRendering,
	)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return nil, ErrJobNotCancellable
	}

	newState := info.BillingState
	if s.hooks != nil && s.hooks.OnJobFailedTx != nil {
		var herr error
		newState, herr = s.hooks.OnJobFailedTx(tx, info)
		if herr != nil {
			return nil, herr
		}
	}
	if _, uerr := tx.Exec(
		`UPDATE jobs SET billing_state = ?, cost_credits = 0 WHERE id = ?`,
		newState, id,
	); uerr != nil {
		return nil, uerr
	}

	row := tx.QueryRow(`SELECT `+jobColumns+` FROM jobs WHERE id = ?`, id)
	job, err := scanJob(row)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	if s.onCancel != nil {
		if cerr := s.onCancel(job.ID); cerr != nil {
			slog.Warn("onJobCancelled hook failed", "job_id", job.ID, "error", cerr)
		}
	}
	return job, nil
}

// RecoverInFlight 在控制面启动时收口上次进程遗留的在途任务（无宽限期，供测试与全量冷启动使用）。
func (s *Store) RecoverInFlight() (requeued int, failed int, err error) {
	return s.RecoverInFlightWithGrace(0)
}

// RecoverInFlightWithGrace 在控制面启动时收口在途任务：
//   - analyzing：标记 failed（分析在控制面进程内执行，重启后无法续跑），并在同一事务内触发退款钩子；
//   - rendering：当 renderGrace <= 0 时全部重置为 ready_to_render；
//     当 renderGrace > 0 时仅重置已超过宽限期或无 worker_id 的失联任务，
//     保留独立渲染容器仍在活跃执行中的任务，避免控制面热重启打断正常渲染。
func (s *Store) RecoverInFlightWithGrace(renderGrace time.Duration) (requeued int, failed int, err error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback()
	now := time.Now().Unix()

	var res sql.Result
	if renderGrace <= 0 {
		res, err = tx.Exec(`UPDATE jobs SET status = ?, stage = ?, stage_detail = '', progress = 0, worker_id = '', render_started_at = 0, updated_at = ? WHERE status = ?`,
			StatusReadyToRender, "requeued_after_restart", now, StatusRendering)
	} else {
		cutoff := now - int64(renderGrace.Seconds())
		res, err = tx.Exec(
			`UPDATE jobs SET status = ?, stage = ?, stage_detail = '', progress = 0, worker_id = '', render_started_at = 0, updated_at = ?
			 WHERE status = ? AND (COALESCE(worker_id, '') = '' OR updated_at < ?)`,
			StatusReadyToRender, "requeued_after_restart", now, StatusRendering, cutoff)
	}
	if err != nil {
		return 0, 0, err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		requeued = int(n)
	}

	rows, err := tx.Query(
		`SELECT id, user_id, client_ip, billing_state, cost_credits, created_at FROM jobs WHERE status = ?`,
		StatusAnalyzing,
	)
	if err != nil {
		return 0, 0, err
	}
	var analyzingJobs []JobBillingInfo
	for rows.Next() {
		var (
			info        JobBillingInfo
			createdUnix int64
		)
		if serr := rows.Scan(&info.JobID, &info.UserID, &info.ClientIP, &info.BillingState, &info.CostCredits, &createdUnix); serr != nil {
			rows.Close()
			return 0, 0, serr
		}
		info.CreatedAt = time.Unix(createdUnix, 0).UTC()
		analyzingJobs = append(analyzingJobs, info)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, 0, err
	}
	rows.Close()

	for _, info := range analyzingJobs {
		res, err = tx.Exec(`UPDATE jobs SET status = ?, error = ?, updated_at = ? WHERE id = ? AND status = ?`,
			StatusFailed, "控制面重启，分析中断，请重试", now, info.JobID, StatusAnalyzing)
		if err != nil {
			return 0, 0, err
		}
		if n, _ := res.RowsAffected(); n == 1 {
			failed++
			if s.hooks != nil && s.hooks.OnJobFailedTx != nil {
				newState, herr := s.hooks.OnJobFailedTx(tx, info)
				if herr != nil {
					return 0, 0, herr
				}
				if newState != "" && newState != info.BillingState {
					if _, uerr := tx.Exec(`UPDATE jobs SET billing_state = ? WHERE id = ?`, newState, info.JobID); uerr != nil {
						return 0, 0, uerr
					}
				}
			}
		}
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
	return s.SetStageWithDetail(id, stage, progress, "")
}

// SetStageWithDetail 更新分析阶段、进度与人类可读阶段明细（仅在 status = 'analyzing' 时生效）。
func (s *Store) SetStageWithDetail(id, stage string, progress int, detail string) error {
	res, err := s.db.Exec(`UPDATE jobs SET stage = ?, stage_detail = ?, progress = ?, updated_at = ? WHERE id = ? AND status = ?`,
		stage, strings.TrimSpace(detail), clampPct(progress), time.Now().Unix(), id, StatusAnalyzing)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 1 {
		return nil
	}
	return s.requireAnalyzing(id)
}

// SetError 在单个 SQLite 事务内把 analyzing 任务置为 failed 并触发退款钩子（不覆盖已超时/已流转任务）。
func (s *Store) SetError(id, reason string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var (
		curStatus   string
		info        JobBillingInfo
		createdUnix int64
	)
	err = tx.QueryRow(
		`SELECT status, user_id, client_ip, billing_state, cost_credits, created_at FROM jobs WHERE id = ?`,
		id,
	).Scan(&curStatus, &info.UserID, &info.ClientIP, &info.BillingState, &info.CostCredits, &createdUnix)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if curStatus != StatusAnalyzing {
		return ErrNotAnalyzing
	}
	info.JobID = id
	info.CreatedAt = time.Unix(createdUnix, 0).UTC()

	res, err := tx.Exec(`UPDATE jobs SET status = ?, error = ?, updated_at = ? WHERE id = ? AND status = ?`,
		StatusFailed, reason, time.Now().Unix(), id, StatusAnalyzing)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrNotAnalyzing
	}
	if s.hooks != nil && s.hooks.OnJobFailedTx != nil {
		newState, herr := s.hooks.OnJobFailedTx(tx, info)
		if herr != nil {
			return herr
		}
		if newState != "" && newState != info.BillingState {
			if _, uerr := tx.Exec(`UPDATE jobs SET billing_state = ? WHERE id = ?`, newState, id); uerr != nil {
				return uerr
			}
		}
	}
	return tx.Commit()
}

// SetReadyToRender 保存高光并把 analyzing 任务置为 ready_to_render（不覆盖已超时任务）。
func (s *Store) SetReadyToRender(id string, h *analyzer.Highlights, replayPath string) error {
	norm := normalizeHighlightsCopy(h)
	raw, err := json.Marshal(norm)
	if err != nil {
		return err
	}
	now := time.Now().Unix()
	res, err := s.db.Exec(`UPDATE jobs SET status = ?, stage = ?, stage_detail = '', progress = 100, highlights = ?, replay_path = ?, ready_at = ?, updated_at = ? WHERE id = ? AND status = ?`,
		StatusReadyToRender, "highlights_ready", string(raw), replayPath, now, now, id, StatusAnalyzing)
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
	return s.UpdateWorkerWithMeta(id, workerID, stage, progress, "", nil)
}

// UpdateWorkerWithMeta 带严格 Worker 租约归属校验地更新渲染阶段、进度、阶段明细与母带复用标记。
func (s *Store) UpdateWorkerWithMeta(id, workerID, stage string, progress int, detail string, masterReused *bool) error {
	var (
		res sql.Result
		err error
	)
	now := time.Now().Unix()
	cleanDetail := strings.TrimSpace(detail)
	if masterReused != nil {
		reusedInt := 0
		if *masterReused {
			reusedInt = 1
		}
		res, err = s.db.Exec(`UPDATE jobs SET stage = ?, stage_detail = ?, progress = ?, master_reused = ?, updated_at = ?
			WHERE id = ? AND status = ? AND (worker_id = '' OR worker_id = ?)`,
			stage, cleanDetail, clampPct(progress), reusedInt, now, id, StatusRendering, workerID)
	} else if cleanDetail != "" {
		res, err = s.db.Exec(`UPDATE jobs SET stage = ?, stage_detail = ?, progress = ?, updated_at = ?
			WHERE id = ? AND status = ? AND (worker_id = '' OR worker_id = ?)`,
			stage, cleanDetail, clampPct(progress), now, id, StatusRendering, workerID)
	} else {
		res, err = s.db.Exec(`UPDATE jobs SET stage = ?, progress = ?, updated_at = ?
			WHERE id = ? AND status = ? AND (worker_id = '' OR worker_id = ?)`,
			stage, clampPct(progress), now, id, StatusRendering, workerID)
	}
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

// FinishWithMedia 在单个 SQLite 事务内带严格 Worker 归属校验地终结 rendering 任务，
// 持久化 video_key / poster_key，并原子执行核销/邀请返点或失败退款钩子（向后兼容入口）。
func (s *Store) FinishWithMedia(id, workerID, status, reason, videoKey, posterKey string) error {
	return s.FinishWithAllMedia(id, workerID, status, reason, videoKey, posterKey, "")
}

// FinishWithAllMedia 在单个 SQLite 事务内带严格 Worker 归属校验地终结 rendering 任务，
// 持久化 video_key / poster_key / cover_key，并原子执行核销/邀请返点或失败退款钩子。
func (s *Store) FinishWithAllMedia(id, workerID, status, reason, videoKey, posterKey, coverKey string) error {
	return s.FinishWithResultMeta(id, workerID, status, reason, videoKey, posterKey, coverKey, nil)
}

// FinishWithResultMeta 在 FinishWithAllMedia 基础上记录 finished_at 与可选的 master_reused 标记。
func (s *Store) FinishWithResultMeta(id, workerID, status, reason, videoKey, posterKey, coverKey string, masterReused *bool) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var (
		curStatus   string
		curWorkerID string
		info        JobBillingInfo
		createdUnix int64
	)
	err = tx.QueryRow(
		`SELECT status, worker_id, user_id, client_ip, billing_state, cost_credits, created_at FROM jobs WHERE id = ?`,
		id,
	).Scan(&curStatus, &curWorkerID, &info.UserID, &info.ClientIP, &info.BillingState, &info.CostCredits, &createdUnix)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if curStatus != StatusRendering {
		return ErrNotRendering
	}
	if curWorkerID != "" && curWorkerID != workerID {
		return ErrWorkerMismatch
	}
	info.JobID = id
	info.CreatedAt = time.Unix(createdUnix, 0).UTC()

	var res sql.Result
	now := time.Now().Unix()
	if status == StatusDone {
		if masterReused != nil {
			reusedInt := 0
			if *masterReused {
				reusedInt = 1
			}
			res, err = tx.Exec(`UPDATE jobs SET status = ?, stage = ?, stage_detail = '', progress = 100, error = '', video_key = ?, poster_key = ?, cover_key = ?, master_reused = ?, finished_at = ?, updated_at = ?
				WHERE id = ? AND status = ? AND (worker_id = '' OR worker_id = ?)`,
				StatusDone, "rendered", videoKey, posterKey, coverKey, reusedInt, now, now, id, StatusRendering, workerID)
		} else {
			res, err = tx.Exec(`UPDATE jobs SET status = ?, stage = ?, stage_detail = '', progress = 100, error = '', video_key = ?, poster_key = ?, cover_key = ?, finished_at = ?, updated_at = ?
				WHERE id = ? AND status = ? AND (worker_id = '' OR worker_id = ?)`,
				StatusDone, "rendered", videoKey, posterKey, coverKey, now, now, id, StatusRendering, workerID)
		}
	} else {
		res, err = tx.Exec(`UPDATE jobs SET status = ?, error = ?, finished_at = ?, updated_at = ?
			WHERE id = ? AND status = ? AND (worker_id = '' OR worker_id = ?)`,
			StatusFailed, reason, now, now, id, StatusRendering, workerID)
	}
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrNotRendering
	}

	if s.hooks != nil {
		var (
			newState string
			herr     error
		)
		if status == StatusDone && s.hooks.OnJobDoneTx != nil {
			newState, herr = s.hooks.OnJobDoneTx(tx, info)
		} else if status != StatusDone && s.hooks.OnJobFailedTx != nil {
			newState, herr = s.hooks.OnJobFailedTx(tx, info)
		}
		if herr != nil {
			return herr
		}
		if newState != "" && newState != info.BillingState {
			if _, uerr := tx.Exec(`UPDATE jobs SET billing_state = ? WHERE id = ?`, newState, id); uerr != nil {
				return uerr
			}
		}
	}
	return tx.Commit()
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
	return s.ClaimNextWithCapability(workerID, WorkerCapFull, true, false, false, nil)
}

// ClaimNextWithCapability 按 Worker 能力角色原子领取最合适的 ready_to_render 任务：
//   - compose_only: 仅领取 matcher(j, remoteHashes)==true（命中本地或远端母带且非 needs_record）的任务；
//   - gpu_record: 优先领取冷录任务；若 acceptReuseOnGPU 为真且无冷录任务，可兜底领取复用任务；
//   - full: 若 preferColdOnFull 为真（例如已有在线 compose_only 节点），优先冷录任务，否则按队首优先级直接领取。
//
// 严守 SetMaxOpenConns(1) 纪律：事务内先读完所有候选与远端母带哈希并关闭 rows，matcher 绝不发起任何 DB 查询。
func (s *Store) ClaimNextWithCapability(
	workerID, capability string,
	acceptReuseOnGPU bool,
	preferColdOnFull bool,
	checkRemoteMaster bool,
	matcher func(j *Job, remoteHashes map[string]string) bool,
) (*Job, error) {
	capNorm := NormalizeWorkerCapability(capability)
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	// 兼容默认快路径：full 且无需按母带分流时只取队首 1 条。
	if capNorm == WorkerCapFull && (!preferColdOnFull || matcher == nil) {
		row := tx.QueryRow(`SELECT `+jobColumns+` FROM jobs WHERE status = ? ORDER BY priority DESC, created_at ASC, rowid ASC LIMIT 1`, StatusReadyToRender)
		j, err := scanJob(row)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		analyzer.NormalizeHighlightsCameras(j.Highlights)
		return s.commitClaimTx(tx, j, workerID)
	}

	// 扫描最多前 50 条待渲染候选（先全部读入内存再关闭 rows，严守无嵌套 SQL 纪律）。
	rows, err := tx.Query(`SELECT `+jobColumns+` FROM jobs WHERE status = ? ORDER BY priority DESC, created_at ASC, rowid ASC LIMIT 50`, StatusReadyToRender)
	if err != nil {
		return nil, err
	}
	var candidates []*Job
	for rows.Next() {
		j, serr := scanJob(rows)
		if serr != nil {
			rows.Close()
			return nil, serr
		}
		analyzer.NormalizeHighlightsCameras(j.Highlights)
		candidates = append(candidates, j)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	if len(candidates) == 0 {
		return nil, nil
	}

	var remoteHashes map[string]string
	if checkRemoteMaster {
		mrows, merr := tx.Query(`SELECT tape_key, clips_hash FROM master_tapes WHERE expires_at > ?`, time.Now().Unix())
		if merr == nil {
			remoteHashes = make(map[string]string)
			for mrows.Next() {
				var k, h string
				if serr := mrows.Scan(&k, &h); serr == nil {
					remoteHashes[k] = h
				}
			}
			mrows.Close()
		}
	}

	isReuse := func(j *Job) bool {
		if j == nil || j.NeedsRecord || matcher == nil {
			return false
		}
		return matcher(j, remoteHashes)
	}

	var chosen *Job
	switch capNorm {
	case WorkerCapComposeOnly:
		for _, c := range candidates {
			if isReuse(c) {
				chosen = c
				break
			}
		}
	case WorkerCapGPURecord:
		var firstReuse *Job
		for _, c := range candidates {
			if !isReuse(c) {
				chosen = c
				break
			}
			if firstReuse == nil {
				firstReuse = c
			}
		}
		if chosen == nil && acceptReuseOnGPU {
			chosen = firstReuse
		}
	default: // full with preferColdOnFull
		var firstReuse *Job
		for _, c := range candidates {
			if !isReuse(c) {
				chosen = c
				break
			}
			if firstReuse == nil {
				firstReuse = c
			}
		}
		if chosen == nil {
			chosen = firstReuse
		}
	}

	if chosen == nil {
		return nil, nil
	}
	return s.commitClaimTx(tx, chosen, workerID)
}

func (s *Store) commitClaimTx(tx *sql.Tx, j *Job, workerID string) (*Job, error) {
	now := time.Now().Unix()
	var (
		res sql.Result
		err error
	)
	if j.Highlights != nil {
		analyzer.NormalizeHighlightsCameras(j.Highlights)
		raw, merr := json.Marshal(j.Highlights)
		if merr != nil {
			return nil, merr
		}
		res, err = tx.Exec(`UPDATE jobs SET status = ?, stage = ?, stage_detail = '', progress = ?, worker_id = ?, highlights = ?, render_started_at = ?, updated_at = ? WHERE id = ? AND status = ?`,
			StatusRendering, "claimed", 0, workerID, string(raw), now, now, j.ID, StatusReadyToRender)
	} else {
		res, err = tx.Exec(`UPDATE jobs SET status = ?, stage = ?, stage_detail = '', progress = ?, worker_id = ?, render_started_at = ?, updated_at = ? WHERE id = ? AND status = ?`,
			StatusRendering, "claimed", 0, workerID, now, now, j.ID, StatusReadyToRender)
	}
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return nil, nil // 被其他 worker 抢走
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	started := time.Unix(now, 0)
	j.Status = StatusRendering
	j.Stage = "claimed"
	j.StageDetail = ""
	j.Progress = 0
	j.WorkerID = workerID
	j.QueuePosition = 0
	j.RenderStartedAt = &started
	j.UpdatedAt = started
	return j, nil
}

// ReleaseClaimedJob 将当前 Worker 持有的 rendering 任务无损退回 ready_to_render：
// 不递增 retry_count、不触发计费回滚，并按需置 needs_record=1 防止 compose_only 重复领取。
func (s *Store) ReleaseClaimedJob(id, workerID string, needsRecord bool) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var curStatus, curWorker string
	if err := tx.QueryRow(`SELECT status, worker_id FROM jobs WHERE id = ?`, id).Scan(&curStatus, &curWorker); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if curStatus != StatusRendering {
		return ErrNotRendering
	}
	if workerID != "" && curWorker != "" && curWorker != workerID {
		return ErrWorkerMismatch
	}
	nr := 0
	if needsRecord {
		nr = 1
	}
	now := time.Now().Unix()
	res, err := tx.Exec(`UPDATE jobs SET status = ?, stage = 'requeued_needs_record', stage_detail = '', progress = 0, worker_id = '', render_started_at = 0, needs_record = CASE WHEN ? = 1 THEN 1 ELSE needs_record END, updated_at = ? WHERE id = ? AND status = ?`,
		StatusReadyToRender, nr, now, id, StatusRendering)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrNotRendering
	}
	return tx.Commit()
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
			info       JobBillingInfo
			retryCount int
		}
		rows, err := tx.Query(
			`SELECT id, retry_count, user_id, client_ip, billing_state, cost_credits, created_at FROM jobs WHERE status = ? AND updated_at <= ?`,
			StatusRendering, cutoff,
		)
		if err != nil {
			return rep, err
		}
		var stale []staleRender
		for rows.Next() {
			var (
				item        staleRender
				createdUnix int64
			)
			if err := rows.Scan(
				&item.info.JobID, &item.retryCount,
				&item.info.UserID, &item.info.ClientIP, &item.info.BillingState, &item.info.CostCredits, &createdUnix,
			); err != nil {
				rows.Close()
				return rep, err
			}
			item.info.CreatedAt = time.Unix(createdUnix, 0).UTC()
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
					`UPDATE jobs SET status = ?, stage = ?, stage_detail = '', progress = 0, retry_count = retry_count + 1, worker_id = '', render_started_at = 0, updated_at = ?
					 WHERE id = ? AND status = ?`,
					StatusReadyToRender, "requeued_lease_timeout", nowSec, item.info.JobID, StatusRendering,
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
					StatusFailed, "渲染超时（worker 心跳失联，已达最大重试次数）", nowSec, item.info.JobID, StatusRendering,
				)
				if err != nil {
					return rep, err
				}
				if n, _ := res.RowsAffected(); n == 1 {
					rep.RenderFailed++
					rep.FailedJobIDs = append(rep.FailedJobIDs, item.info.JobID)
					if s.hooks != nil && s.hooks.OnJobFailedTx != nil {
						newState, herr := s.hooks.OnJobFailedTx(tx, item.info)
						if herr != nil {
							return rep, herr
						}
						if newState != "" && newState != item.info.BillingState {
							if _, uerr := tx.Exec(`UPDATE jobs SET billing_state = ? WHERE id = ?`, newState, item.info.JobID); uerr != nil {
								return rep, uerr
							}
						}
					}
				}
			}
		}
	}

	if analyzeTimeout > 0 {
		cutoff := now.Add(-analyzeTimeout).Unix()
		rows, err := tx.Query(
			`SELECT id, user_id, client_ip, billing_state, cost_credits, created_at FROM jobs WHERE status = ? AND updated_at <= ?`,
			StatusAnalyzing, cutoff,
		)
		if err != nil {
			return rep, err
		}
		var staleAnalyze []JobBillingInfo
		for rows.Next() {
			var (
				info        JobBillingInfo
				createdUnix int64
			)
			if err := rows.Scan(&info.JobID, &info.UserID, &info.ClientIP, &info.BillingState, &info.CostCredits, &createdUnix); err != nil {
				rows.Close()
				return rep, err
			}
			info.CreatedAt = time.Unix(createdUnix, 0).UTC()
			staleAnalyze = append(staleAnalyze, info)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return rep, err
		}
		rows.Close()

		for _, info := range staleAnalyze {
			res, err := tx.Exec(
				`UPDATE jobs SET status = ?, error = ?, updated_at = ?
				 WHERE id = ? AND status = ?`,
				StatusFailed, "回放拉取或解析超时，请重试", nowSec, info.JobID, StatusAnalyzing,
			)
			if err != nil {
				return rep, err
			}
			if n, _ := res.RowsAffected(); n == 1 {
				rep.AnalyzeFailed++
				rep.FailedJobIDs = append(rep.FailedJobIDs, info.JobID)
				if s.hooks != nil && s.hooks.OnJobFailedTx != nil {
					newState, herr := s.hooks.OnJobFailedTx(tx, info)
					if herr != nil {
						return rep, herr
					}
					if newState != "" && newState != info.BillingState {
						if _, uerr := tx.Exec(`UPDATE jobs SET billing_state = ? WHERE id = ?`, newState, info.JobID); uerr != nil {
							return rep, uerr
						}
					}
				}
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

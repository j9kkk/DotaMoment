package jobs

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/j9kkk/dotamoment/internal/obs"
)

const (
	defaultRenderLeaseTimeoutSec = 180
	defaultAnalyzeTimeoutSec     = 900
	defaultJobMaxRetries         = 1
	defaultReaperIntervalSec     = 30
)

// ReaperConfig 控制后台租约超时回收与 Worker 离线巡检策略。
type ReaperConfig struct {
	// RenderLeaseTimeout 是 rendering 任务无心跳的最大宽限时长（默认 180 秒）。
	RenderLeaseTimeout time.Duration
	// AnalyzeTimeout 是 analyzing 任务卡死兜底超时时长（默认 900 秒）。
	AnalyzeTimeout time.Duration
	// MaxRetries 是 rendering 超时后的最大自动重排次数（默认 1）。
	MaxRetries int
	// Interval 是后台扫描周期（默认 30 秒）。
	Interval time.Duration
	// WorkerOfflineAfter 是 Worker 离线告警判定窗口（默认 120 秒）。
	WorkerOfflineAfter time.Duration
}

// DefaultReaperConfig 返回默认回收器配置。
func DefaultReaperConfig() ReaperConfig {
	return ReaperConfig{
		RenderLeaseTimeout: time.Duration(defaultRenderLeaseTimeoutSec) * time.Second,
		AnalyzeTimeout:     time.Duration(defaultAnalyzeTimeoutSec) * time.Second,
		MaxRetries:         defaultJobMaxRetries,
		Interval:           time.Duration(defaultReaperIntervalSec) * time.Second,
		WorkerOfflineAfter: time.Duration(defaultWorkerOfflineSec) * time.Second,
	}
}

// ReaperConfigFromEnv 从环境变量加载回收器配置：
//   - RENDER_LEASE_TIMEOUT_SEC=180
//   - ANALYZE_TIMEOUT_SEC=900
//   - JOB_MAX_RETRIES=1
//   - REAPER_INTERVAL_SEC=30
//   - WORKER_OFFLINE_SEC=120
func ReaperConfigFromEnv() ReaperConfig {
	return ReaperConfig{
		RenderLeaseTimeout: time.Duration(reaperEnvInt("RENDER_LEASE_TIMEOUT_SEC", defaultRenderLeaseTimeoutSec, false)) * time.Second,
		AnalyzeTimeout:     time.Duration(reaperEnvInt("ANALYZE_TIMEOUT_SEC", defaultAnalyzeTimeoutSec, false)) * time.Second,
		MaxRetries:         reaperEnvInt("JOB_MAX_RETRIES", defaultJobMaxRetries, true),
		Interval:           time.Duration(reaperEnvInt("REAPER_INTERVAL_SEC", defaultReaperIntervalSec, false)) * time.Second,
		WorkerOfflineAfter: WorkerOfflineWindowFromEnv(),
	}
}

func reaperEnvInt(key string, def int, allowZero bool) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return def
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v < 0 || (!allowZero && v == 0) {
		slog.Warn("reaper config invalid, falling back to default", "key", key, "value", raw, "default", def)
		return def
	}
	return v
}

// Reaper 定期回收超时未心跳的 rendering 任务与卡死的 analyzing 任务，
// 并结合 WorkerRegistry 监测渲染节点离线/恢复状态以触发 Webhook 告警。
type Reaper struct {
	store       *Store
	cfg         ReaperConfig
	finishMu    *sync.Mutex
	workers     *WorkerRegistry
	alerter     *obs.Alerter
	logger      *slog.Logger
	nowFunc     func() time.Time
	onJobFailed func(jobID string)
}

// NewReaper 构造后台租约回收器。
func NewReaper(store *Store, cfg ReaperConfig) *Reaper {
	if cfg.Interval <= 0 {
		cfg.Interval = time.Duration(defaultReaperIntervalSec) * time.Second
	}
	if cfg.WorkerOfflineAfter <= 0 {
		cfg.WorkerOfflineAfter = time.Duration(defaultWorkerOfflineSec) * time.Second
	}
	if cfg.MaxRetries < 0 {
		cfg.MaxRetries = 0
	}
	return &Reaper{
		store: store,
		cfg:   cfg,
	}
}

// SetFinishMutex 注入与 Server.handleResult 共享的收尾互斥锁，仅包裹短暂 SQLite 事务。
func (r *Reaper) SetFinishMutex(mu *sync.Mutex) { r.finishMu = mu }

// SetWorkerRegistry 注入 Worker 存活注册表用于离线/恢复告警巡检。
func (r *Reaper) SetWorkerRegistry(reg *WorkerRegistry) { r.workers = reg }

// SetAlerter 注入 Webhook 告警器。
func (r *Reaper) SetAlerter(alerter *obs.Alerter) { r.alerter = alerter }

// SetLogger 注入结构化日志器。
func (r *Reaper) SetLogger(logger *slog.Logger) { r.logger = logger }

// SetOnJobFailed 注入任务超时进入终态 failed 后的回调（严格在 finishMu.Unlock() 之后触发，仅针对终态失败任务，不触发重排任务）。
func (r *Reaper) SetOnJobFailed(fn func(jobID string)) { r.onJobFailed = fn }

func (r *Reaper) log() *slog.Logger {
	if r.logger != nil {
		return r.logger
	}
	return slog.Default()
}

func (r *Reaper) now() time.Time {
	if r.nowFunc != nil {
		return r.nowFunc()
	}
	return time.Now()
}

// Run 启动后台巡检循环，收到 ctx.Done() 优雅退出。
func (r *Reaper) Run(ctx context.Context) {
	r.runLogged(ctx)
	interval := r.cfg.Interval
	if interval <= 0 {
		interval = time.Duration(defaultReaperIntervalSec) * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.runLogged(ctx)
		}
	}
}

func (r *Reaper) runLogged(ctx context.Context) {
	rep, err := r.RunOnce(ctx)
	if err != nil {
		if ctx.Err() == nil {
			r.log().Warn("reaper scan failed", "error", err)
		}
		return
	}
	if rep.RenderRequeued > 0 || rep.RenderFailed > 0 || rep.AnalyzeFailed > 0 {
		r.log().Warn("reaper reclaimed stale jobs",
			"render_requeued", rep.RenderRequeued,
			"render_failed", rep.RenderFailed,
			"analyze_failed", rep.AnalyzeFailed,
			"failed_job_ids", rep.FailedJobIDs,
		)
	}
}

// RunOnce 执行一次租约超时回收与 Worker 离线/恢复状态检查。
func (r *Reaper) RunOnce(ctx context.Context) (ReapReport, error) {
	var rep ReapReport
	if err := ctx.Err(); err != nil {
		return rep, err
	}
	now := r.now()

	if r.finishMu != nil {
		r.finishMu.Lock()
	}
	rep, err := r.store.ReapStale(now, r.cfg.RenderLeaseTimeout, r.cfg.AnalyzeTimeout, r.cfg.MaxRetries)
	if r.finishMu != nil {
		r.finishMu.Unlock()
	}
	if err != nil {
		return rep, err
	}
	if r.onJobFailed != nil {
		for _, jobID := range rep.FailedJobIDs {
			r.onJobFailed(jobID)
		}
	}

	if r.workers != nil {
		event, snap := r.workers.CheckAlertTransition(now, r.cfg.WorkerOfflineAfter)
		switch event {
		case "worker_offline":
			r.alerter.Notify(
				ctx,
				"worker_offline",
				"error",
				"渲染 Worker 离线告警",
				fmt.Sprintf("所有渲染 Worker 已超过 %ds 未上报心跳", snap.LastSeenSec),
				map[string]any{
					"last_worker_seen_sec": snap.LastSeenSec,
					"total_workers":        snap.TotalWorkers,
					"offline_window_sec":   int(r.cfg.WorkerOfflineAfter.Seconds()),
				},
			)
		case "worker_recovered":
			r.alerter.ResetCooldown("worker_offline")
			r.alerter.Notify(
				ctx,
				"worker_recovered",
				"info",
				"渲染 Worker 已恢复上线",
				fmt.Sprintf("当前活跃 Worker 数量: %d", snap.ActiveWorkers),
				map[string]any{
					"active_workers": snap.ActiveWorkers,
					"total_workers":  snap.TotalWorkers,
				},
			)
		}
	}

	return rep, nil
}

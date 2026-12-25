package jobs

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"math"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/j9kkk/dotamoment/internal/analytics"
	"github.com/j9kkk/dotamoment/internal/analyzer"
	"github.com/j9kkk/dotamoment/internal/auth"
	"github.com/j9kkk/dotamoment/internal/billing"
	"github.com/j9kkk/dotamoment/internal/catalog"
	"github.com/j9kkk/dotamoment/internal/creator"
	"github.com/j9kkk/dotamoment/internal/notify"
	"github.com/j9kkk/dotamoment/internal/obs"
	"github.com/j9kkk/dotamoment/internal/payment"
	"github.com/j9kkk/dotamoment/internal/replay"
	"github.com/j9kkk/dotamoment/internal/storage"
	"github.com/j9kkk/dotamoment/internal/templatespec"
	"github.com/j9kkk/dotamoment/internal/watcher"
)

// maxVideoUpload 限制成片上传大小（256 MiB），避免单请求把磁盘打满。
const maxVideoUpload = 256 << 20

// maxPosterUpload 限制成片封面帧上传大小（4 MiB）。
const maxPosterUpload = 4 << 20

// maxCoverUpload 限制自动电竞封面图上传大小（4 MiB）。
const maxCoverUpload = 4 << 20

// Server 是 Control Plane 的 HTTP 服务。
type Server struct {
	Store    *Store
	OpenDota *replay.Client
	// Web 返回单页 HTML（由 cmd/server 注入 embed 内容）。
	Web func() []byte
	// TemplatesDir 是声明式模板清单目录，每次请求实时扫描。
	TemplatesDir string
	// WorkerToken 控制 /api/worker/* Bearer 鉴权（为空时保持开放模式）。
	WorkerToken string
	// RateLimiter 控制公网 API 分层限流（为 nil 或未启用时不拦截）。
	RateLimiter *RateLimiter
	// MaxInFlightPerIP 限制单个客户端 IP 的在途任务上限（0 表示不限制）。
	MaxInFlightPerIP int
	// TrustProxyHeaders 控制是否信任反代头 X-Forwarded-For / X-Real-IP / X-Forwarded-Proto。
	TrustProxyHeaders bool
	// Workers 追踪渲染 Worker 的最近活跃状态（供 /readyz 与离线告警使用）。
	Workers *WorkerRegistry
	// WorkerOfflineAfter 控制 Worker 离线判定窗口（默认 120s）。
	WorkerOfflineAfter time.Duration
	// ReadyRequireWorker 控制 /readyz 在无活跃 Worker 时是否返回 503。
	ReadyRequireWorker bool
	// Storage 是可选媒体对象存储后端（为 nil 或 local 时使用本地文件直出）。
	Storage storage.Provider
	// StorageConfig 保存存储装配参数（如 KeepLocalCopy / PresignTTL / CDN 域名）。
	StorageConfig storage.Config
	// OutputsTTLDays 控制 local 模式下为已完成且未过期的任务填充 media_expires_at 的天数（0 表示不计算）。
	OutputsTTLDays int
	// PublicBaseURL 是分享页 OG meta 使用的站点基址（为空时按请求 Host 推断）。
	PublicBaseURL string
	// Alerter 是可选的 Webhook 告警器。
	Alerter *obs.Alerter
	// Logger 是结构化日志实例（为空时回退 slog.Default()）。
	Logger *slog.Logger
	// WebFS 是可选的 React SPA 构建产物文件系统（web.DistFS()）；为 nil 时保持经典单页模式。
	WebFS fs.FS
	// AuthEnabled 控制是否启用 Phase 2 账号、多租户隔离、权益裁决与积分计费闭环（默认 false）。
	AuthEnabled bool
	// AuthMiddleware 负责解析 Bearer / dm_session / dm_guest 身份上下文。
	AuthMiddleware *auth.Middleware
	// AuthStore 供访客每日配额查询与单事务扣减使用。
	AuthStore *auth.Store
	// AuthHandlers 注册 /api/auth/* 与 /api/me/* 路由。
	AuthHandlers *auth.Handlers
	// BillingStore 供积分账户、订阅查询与单事务冻结/扣配额使用。
	BillingStore *billing.Store
	// PolicyEngine 负责服务端权威权益裁决（EvaluatePolicy）。
	PolicyEngine *billing.PolicyEngine
	// BillingHandlers 注册 /api/billing/{plans,balance,ledger,estimate} 路由。
	BillingHandlers *billing.Handlers
	// PaymentHandlers 注册 /api/billing/orders*、沙箱支付与微信支付回调路由。
	PaymentHandlers *payment.Handlers
	// AdminHandlers 注册 /api/admin/* 管理后台路由。
	AdminHandlers *payment.AdminHandlers
	// Moderator 是可选的 custom_tag 内容安全审核器（在获取 createMu 与开启计费事务之前执行）。
	Moderator *notify.Moderator
	// NotifyHandlers 注册 POST /api/jobs/{id}/subscribe 路由。
	NotifyHandlers *notify.Handlers
	// NotifyDispatcher 负责在任务终态事务提交并释放 finishMu 后异步派发微信订阅消息。
	NotifyDispatcher *notify.Dispatcher
	// AnalyticsStore 负责服务端权威埋点写入（job_submit / job_done）与渠道来源继承查询。
	AnalyticsStore *analytics.Store
	// AnalyticsHandlers 注册 POST /api/analytics/events 与 GET /api/admin/funnel 路由。
	AnalyticsHandlers *analytics.Handlers
	// CreatorHandlers 注册 /api/me/presets*、/api/jobs/{id}/publish-kit 与 /api/jobs/{id}/jianying-draft 路由。
	CreatorHandlers *creator.Handlers
	// WatcherHandlers 注册 /api/me/watch* 赛后自动监测路由。
	WatcherHandlers *watcher.Handlers
	// WatcherStore 用于在任务建单成功后将同 match_id 的未读提醒自动标记为 rendered。
	WatcherStore *watcher.Store
	// PreviewCacheTTL 控制 match_previews SQLite 缓存有效期（默认 24 小时）。
	PreviewCacheTTL time.Duration
	// PreviewTimeout 控制单次 POST /api/matches/{match_id}/preview 等待槽位及解析超时（默认 120 秒）。
	PreviewTimeout time.Duration
	// ETA 负责实时排队位置与等待时间预估。
	ETA *ETACalculator
	// Metrics 收集 Prometheus 指标与内存统计快照（零值安全，nil 时按需初始化）。
	Metrics *obs.Metrics
	// MetricsToken 可选保护 GET /metrics 的 Bearer Token。
	MetricsToken string
	// Backuper 负责 SQLite 在线热备（供定时任务与 Admin 手动触发使用）。
	Backuper *DBBackuper
	// AdminDevOpen 允许在本地开发模式放开管理员接口。
	AdminDevOpen bool
	// MasterSyncEnabled 控制是否开启跨节点 S3 母带预签名同步（需 STORAGE_BACKEND=s3）。
	MasterSyncEnabled bool
	// LocalNodeID 标识控制面共享卷对应的本地节点 ID（用于 local 母带亲和匹配，默认 "local"）。
	LocalNodeID string
	// ClipsTTLDays 控制远端母带索引 master_tapes 的过期天数（默认 7）。
	ClipsTTLDays int
	// ShowcaseRequireApproval 控制投稿作品是否需管理员设为精选后才在公开广场展示（默认 false）。
	ShowcaseRequireApproval bool
	// previewMu 与 previewFlights 实现 per-(match_id, steam32_id) singleflight 并发合并。
	previewMu      sync.Mutex
	previewFlights map[[2]int64]*previewCall
	// templatesMu 保护按逐文件指纹缓存的 templatespec.Registry。
	templatesMu     sync.Mutex
	templatesReg    *templatespec.Registry
	templatesRegDir string
	// downloadMu / downloadFlights / downloadSlots 实现回放拉取并发控制（与内存密集型解析槽解耦）与同局下载去重。
	downloadMu      sync.Mutex
	downloadFlights map[int64]*downloadCall
	downloadSlots   chan struct{}
	// analyzeSlots 限制同时进行的回放解析数（每个解析约占数百 MB 内存）。
	analyzeSlots chan struct{}
	// finishMu 串行化「状态复核 → 本地 rename → Finish」临界区（与 Reaper 共享，绝不跨 S3 上传持锁）：
	// 并发/迟到的 result 上报既不能覆盖已完成任务的成片，也不能在收尾失败时删掉它。
	finishMu sync.Mutex
	// createMu 串行化「去重查询 → 单 IP 在途检查 → 建库」临界区，避免并发提交穿透去重或并发上限。
	createMu sync.Mutex
	// renderFailMu 保护连续渲染失败计数。
	renderFailMu              sync.Mutex
	consecutiveRenderFailures int
	// parseFile 覆盖回放解析入口（单测注入用；为空时默认 analyzer.ParseFile）。
	parseFile func(path string, opts analyzer.Options) (*analyzer.Highlights, error)
}

// NewServer 构造 HTTP 服务（零副作用：不读取鉴权/限流/存储/告警环境变量，保证既有单测零改动通过）。
func NewServer(store *Store, web func() []byte) *Server {
	return &Server{
		Store:              store,
		OpenDota:           replay.NewClient(),
		Web:                web,
		TemplatesDir:       TemplatesDirFromEnv(),
		Workers:            NewWorkerRegistry(),
		WorkerOfflineAfter: time.Duration(defaultWorkerOfflineSec) * time.Second,
		ETA:                NewETACalculator(store),
		previewFlights:     make(map[[2]int64]*previewCall),
		downloadFlights:    make(map[int64]*downloadCall),
		downloadSlots:      make(chan struct{}, 3),
		analyzeSlots:       make(chan struct{}, 1),
	}
}

type downloadCall struct {
	done      chan struct{}
	mu        sync.Mutex
	listeners []replay.FetchProgressFunc
	replayURL string
	demPath   string
	size      int64
	err       error
}

func (c *downloadCall) addListener(fn replay.FetchProgressFunc) {
	if fn == nil {
		return
	}
	c.mu.Lock()
	c.listeners = append(c.listeners, fn)
	c.mu.Unlock()
}

func (c *downloadCall) notify(stage string, pct int, detail string) {
	c.mu.Lock()
	ls := append([]replay.FetchProgressFunc(nil), c.listeners...)
	c.mu.Unlock()
	for _, fn := range ls {
		fn(stage, pct, detail)
	}
}

// fetchReplayDedup 在 downloadSlots（默认 3 并发）保护下按 matchID 合并并发回放下载与解压，
// 绝不占用内存密集型的 analyzeSlots。
func (s *Server) fetchReplayDedup(matchID int64, onProgress replay.FetchProgressFunc) (string, string, int64, error) {
	// 本地已有完整 .dem 时直接零阻塞返回
	demPath := s.Store.DemPath(matchID)
	if ok, sz := replay.IsCompleteDem(demPath); ok {
		if onProgress != nil {
			onProgress(replay.StageDownloading, 100, fmt.Sprintf("命中本地回放缓存（%s），跳过下载", replay.HumanSize(sz)))
		}
		return replay.FetchReplayWithProgress(s.OpenDota, matchID, s.Store.ReplayDir(), nil)
	}

	s.downloadMu.Lock()
	if s.downloadFlights == nil {
		s.downloadFlights = make(map[int64]*downloadCall)
	}
	if s.downloadSlots == nil {
		s.downloadSlots = make(chan struct{}, 3)
	}
	call, ok := s.downloadFlights[matchID]
	if !ok {
		call = &downloadCall{done: make(chan struct{})}
		call.addListener(onProgress)
		s.downloadFlights[matchID] = call
		go func() {
			defer func() {
				s.downloadMu.Lock()
				if s.downloadFlights[matchID] == call {
					delete(s.downloadFlights, matchID)
				}
				s.downloadMu.Unlock()
				close(call.done)
			}()
			s.downloadSlots <- struct{}{}
			defer func() { <-s.downloadSlots }()
			call.replayURL, call.demPath, call.size, call.err = replay.FetchReplayWithProgress(
				s.OpenDota, matchID, s.Store.ReplayDir(), call.notify,
			)
		}()
	} else {
		call.addListener(onProgress)
	}
	s.downloadMu.Unlock()

	<-call.done
	return call.replayURL, call.demPath, call.size, call.err
}

func (s *Server) etaCalc() *ETACalculator {
	if s == nil {
		return nil
	}
	if s.ETA == nil && s.Store != nil {
		s.ETA = NewETACalculator(s.Store)
	}
	if s.ETA != nil {
		dir := s.TemplatesDir
		if dir == "" {
			dir = TemplatesDirFromEnv()
		}
		s.ETA.SetTemplatesDir(dir)
		s.ETA.SetMasterTapeProbe(s.HasMasterTape)
	}
	return s.ETA
}

func (s *Server) populateQueueInfo(list ...*Job) {
	if calc := s.etaCalc(); calc != nil {
		calc.PopulateJobs(list, s.Workers, s.workerOfflineWindow(), s.ReadyRequireWorker)
	}
}

// EstimateQueueForBilling 供 billing.Handlers 在 /api/billing/estimate 中附带实时排队与等待时间预估。
func (s *Server) EstimateQueueForBilling(priority int, matchID, steam32ID int64, templateID string, hasMasterTape bool) *billing.QueueEstimate {
	calc := s.etaCalc()
	if calc == nil {
		return nil
	}
	tpls := []string{templateID}
	if strings.TrimSpace(templateID) == "" {
		tpls = []string{DefaultTemplateID}
	}
	return calc.EstimateBeforeSubmit(priority, matchID, steam32ID, tpls, hasMasterTape, s.Workers, s.workerOfflineWindow(), s.ReadyRequireWorker)
}

// FinishMutex 返回与后台 Reaper 共享的收尾互斥锁。
func (s *Server) FinishMutex() *sync.Mutex {
	return &s.finishMu
}

func (s *Server) logger() *slog.Logger {
	if s.Logger != nil {
		return s.Logger
	}
	return slog.Default()
}

func (s *Server) workerOfflineWindow() time.Duration {
	if s.WorkerOfflineAfter > 0 {
		return s.WorkerOfflineAfter
	}
	return time.Duration(defaultWorkerOfflineSec) * time.Second
}

func (s *Server) touchWorker(workerID string) {
	if s.Workers != nil {
		s.Workers.Touch(workerID, time.Now())
	}
}

func (s *Server) touchWorkerWithCapability(workerID, capability string) {
	if s.Workers != nil {
		s.Workers.TouchWithCapability(workerID, capability, time.Now())
	}
}

func (s *Server) recordWorkerClaim(workerID string) {
	if s.Workers != nil {
		s.Workers.RecordClaim(workerID, time.Now())
	}
}

func (s *Server) recordWorkerClaimWithCapability(workerID, capability string) {
	if s.Workers != nil {
		s.Workers.RecordClaimWithCapability(workerID, capability, time.Now())
	}
}

func (s *Server) isS3Mode() bool {
	return s.Storage != nil && s.Storage.Name() == storage.BackendS3
}

func (s *Server) hasStaticCDN() bool {
	if s.StorageConfig.HasStaticPublicURL() {
		return true
	}
	if s3p, ok := s.Storage.(*storage.S3Provider); ok {
		return s3p.HasPublicBaseURL()
	}
	return false
}

func (s *Server) storagePresignTTL() time.Duration {
	if s.StorageConfig.PresignTTL > 0 {
		return s.StorageConfig.PresignTTL
	}
	if s.StorageConfig.S3.PresignTTL > 0 {
		return s.StorageConfig.S3.PresignTTL
	}
	return storage.DefaultPresignTTL
}

// NewBillingLifecycleHooks 构造 Phase 2 单事务计费结算与退款钩子，
// 供 cmd/server 与端到端测试统一复用（在 AUTH_ENABLED=1 时注入 Store.SetLifecycleHooks）。
func NewBillingLifecycleHooks(authStore *auth.Store, billingStore *billing.Store) *LifecycleHooks {
	return &LifecycleHooks{
		OnJobDoneTx: func(tx *sql.Tx, info JobBillingInfo) (string, error) {
			newState := info.BillingState
			if billingStore != nil && info.BillingState == BillingStateFrozen && info.CostCredits > 0 && info.UserID != "" {
				if err := billingStore.SettleTx(tx, info.UserID, info.CostCredits, info.JobID); err != nil {
					return "", err
				}
				newState = BillingStateSettled
			}
			if billingStore != nil && info.UserID != "" && !strings.HasPrefix(info.UserID, "guest:") {
				if _, err := billingStore.TriggerReferralRewardTx(tx, info.UserID, info.JobID); err != nil {
					return "", err
				}
			}
			return newState, nil
		},
		OnJobFailedTx: func(tx *sql.Tx, info JobBillingInfo) (string, error) {
			switch info.BillingState {
			case BillingStateFrozen:
				if billingStore != nil && info.CostCredits > 0 && info.UserID != "" {
					if err := billingStore.RefundTx(tx, info.UserID, info.CostCredits, info.JobID); err != nil {
						return "", err
					}
				}
				return BillingStateRefunded, nil
			case BillingStateSubQuota:
				if billingStore != nil && info.UserID != "" {
					if err := billingStore.RefundSubQuotaTx(tx, info.UserID); err != nil {
						return "", err
					}
				}
				return BillingStateRefunded, nil
			case BillingStateGuestQuota:
				if authStore != nil {
					day := ""
					if !info.CreatedAt.IsZero() {
						day = auth.BeijingDay(info.CreatedAt)
					}
					// 防止访客登录后 jobs.user_id 已归集为 u_... 时写出脏 gid:u_... 键：
					// 仅当 user_id 仍以 guest: 开头时回退 gid，同时若 client_ip 非空则回退 ip 维度。
					guestID := ""
					if strings.HasPrefix(info.UserID, "guest:") {
						guestID = info.UserID
					}
					if guestID != "" || strings.TrimSpace(info.ClientIP) != "" {
						if err := authStore.RefundGuestQuotaTx(tx, guestID, info.ClientIP, day); err != nil {
							return "", err
						}
					}
				}
				return BillingStateRefunded, nil
			default:
				// settled / refunded / none -> 幂等 no-op
				return info.BillingState, nil
			}
		},
	}
}

// decorateJobMediaURLs 为已完成任务填充对外展示的 video_url / poster_url / cover_url 以及本地过期态元数据：
// local 模式与预签名 S3 模式输出控制面端点（302 跳转避免过期）；配置固定 CDN 域名时直接输出 CDN URL。
// 当 shareToken 非空时，仅对控制面相对路径（/api/jobs/...）自动附加 ?share_token=<token>，绝不污染外链 CDN URL。
func (s *Server) decorateJobMediaURLs(job *Job, shareToken string) {
	if job == nil || job.Status != StatusDone {
		return
	}
	if strings.TrimSpace(job.MediaExpiredAt) != "" {
		job.MediaExpired = true
	}
	if !s.isS3Mode() && s.OutputsTTLDays > 0 && !job.MediaExpired && strings.TrimSpace(job.MediaExpiredAt) == "" {
		baseTime := job.UpdatedAt
		if baseTime.IsZero() {
			baseTime = job.CreatedAt
		}
		if !baseTime.IsZero() {
			job.MediaExpiresAt = baseTime.UTC().Add(time.Duration(s.OutputsTTLDays) * 24 * time.Hour).Format(time.RFC3339)
		}
	}
	job.VideoURL = fmt.Sprintf("/api/jobs/%s/video", job.ID)
	if job.PosterKey != "" {
		job.PosterURL = fmt.Sprintf("/api/jobs/%s/poster", job.ID)
	}
	if job.CoverKey != "" {
		job.CoverURL = fmt.Sprintf("/api/jobs/%s/cover", job.ID)
	}
	if s.isS3Mode() && s.hasStaticCDN() {
		if job.VideoKey != "" {
			if u, err := s.Storage.PublicURL(job.VideoKey, s.storagePresignTTL()); err == nil && u != "" {
				job.VideoURL = u
			}
		}
		if job.PosterKey != "" {
			if u, err := s.Storage.PublicURL(job.PosterKey, s.storagePresignTTL()); err == nil && u != "" {
				job.PosterURL = u
			}
		}
		if job.CoverKey != "" {
			if u, err := s.Storage.PublicURL(job.CoverKey, s.storagePresignTTL()); err == nil && u != "" {
				job.CoverURL = u
			}
		}
	}
	if tok := strings.TrimSpace(shareToken); tok != "" {
		q := "?share_token=" + url.QueryEscape(tok)
		if strings.HasPrefix(job.VideoURL, "/api/jobs/") {
			job.VideoURL += q
		}
		if strings.HasPrefix(job.PosterURL, "/api/jobs/") {
			job.PosterURL += q
		}
		if strings.HasPrefix(job.CoverURL, "/api/jobs/") {
			job.CoverURL += q
		}
	}
}

func (s *Server) recordRenderSuccess() {
	s.renderFailMu.Lock()
	s.consecutiveRenderFailures = 0
	s.renderFailMu.Unlock()
}

func (s *Server) recordRenderFailure(ctx context.Context, jobID, reason string) {
	s.renderFailMu.Lock()
	s.consecutiveRenderFailures++
	count := s.consecutiveRenderFailures
	s.renderFailMu.Unlock()

	if s.Alerter == nil {
		return
	}
	threshold := s.Alerter.Config().ConsecutiveFailures
	if threshold <= 0 {
		threshold = 3
	}
	if count >= threshold {
		s.Alerter.Notify(
			ctx,
			"consecutive_render_failures",
			"error",
			"渲染任务连续失败告警",
			fmt.Sprintf("渲染任务已连续失败 %d 次（最新任务 %s: %s）", count, jobID, reason),
			map[string]any{
				"consecutive_failures": count,
				"threshold":            threshold,
				"job_id":               jobID,
				"reason":               reason,
			},
		)
	}
}

// Handler 返回带路由与中间件链的 http.Handler。
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	workerAuth := WorkerAuthMiddleware(s.WorkerToken)

	mux.HandleFunc("GET /{$}", s.handleIndex)
	mux.HandleFunc("GET /share/{id}", s.handleShare)
	mux.HandleFunc("GET /healthz", s.handleHealthz)
	mux.HandleFunc("GET /readyz", s.handleReadyz)
	mux.HandleFunc("GET /metrics", s.handleMetrics)
	mux.HandleFunc("GET /api/admin/metrics/summary", s.handleAdminMetricsSummary)
	mux.HandleFunc("POST /api/admin/backup", s.handleAdminBackupNow)
	mux.HandleFunc("GET /api/queue/status", s.handleQueueStatus)
	mux.HandleFunc("GET /api/catalog", s.handleCatalog)
	mux.HandleFunc("GET /api/templates", s.handleListTemplates)
	mux.HandleFunc("GET /api/templates/{id}/sample", s.handleTemplateSample)
	mux.HandleFunc("GET /api/templates/{id}/poster", s.handleTemplatePoster)
	mux.HandleFunc("GET /api/assets/heroes/{slug}", s.handleHeroPortrait)
	mux.HandleFunc("GET /api/assets/bgm", s.handleListBGM)
	mux.HandleFunc("GET /api/assets/bgm/{name}", s.handleBgmPreview)
	mux.HandleFunc("GET /api/players/{steam32_id}/recent-matches", s.handleRecentMatches)
	mux.HandleFunc("POST /api/players/{steam32_id}/refresh", s.handleRefreshPlayer)
	mux.HandleFunc("POST /api/matches/{match_id}/preview", s.handleMatchPreview)
	mux.HandleFunc("GET /api/matches/{match_id}/preview/status", s.handleMatchPreviewStatus)
	mux.HandleFunc("POST /api/jobs/batch/estimate", s.handleEstimateBatch)
	mux.HandleFunc("POST /api/jobs/batch", s.handleCreateBatch)
	mux.HandleFunc("POST /api/jobs", s.handleCreateJob)
	mux.HandleFunc("GET /api/jobs", s.handleListJobs)
	mux.HandleFunc("GET /api/jobs/{id}", s.handleGetJob)
	mux.HandleFunc("PATCH /api/jobs/{id}/publish", s.handlePublishJob)
	mux.HandleFunc("POST /api/jobs/{id}/cancel", s.handleCancelJob)
	mux.HandleFunc("DELETE /api/jobs/{id}", s.handleDeleteJob)
	mux.HandleFunc("GET /api/jobs/{id}/video", s.handleVideo)
	mux.HandleFunc("GET /api/jobs/{id}/poster", s.handlePoster)
	mux.HandleFunc("GET /api/jobs/{id}/cover", s.handleCover)
	mux.HandleFunc("GET /api/showcase", s.handleListShowcase)
	mux.HandleFunc("POST /api/showcase/{id}/like", s.handleToggleShowcaseLike)
	mux.HandleFunc("POST /api/showcase/{id}/view", s.handleRecordShowcaseView)
	mux.HandleFunc("GET /api/me/recap", s.handleGetCreatorRecap)

	mux.Handle("POST /api/worker/claim", workerAuth(http.HandlerFunc(s.handleClaim)))
	mux.Handle("GET /api/worker/jobs/{id}/replay", workerAuth(http.HandlerFunc(s.handleWorkerReplay)))
	mux.Handle("POST /api/worker/jobs/{id}/heartbeat", workerAuth(http.HandlerFunc(s.handleHeartbeat)))
	mux.Handle("POST /api/worker/jobs/{id}/result", workerAuth(http.HandlerFunc(s.handleResult)))
	mux.Handle("POST /api/worker/jobs/{id}/release", workerAuth(http.HandlerFunc(s.handleReleaseJob)))
	mux.Handle("POST /api/worker/masters/presign-upload", workerAuth(http.HandlerFunc(s.handleMasterPresignUpload)))
	mux.Handle("POST /api/worker/masters/commit", workerAuth(http.HandlerFunc(s.handleMasterCommit)))
	mux.Handle("GET /api/worker/masters/{match_id}/{steam32_id}/presign-download", workerAuth(http.HandlerFunc(s.handleMasterPresignDownload)))
	mux.Handle("GET /api/worker/assets/sha256/{hash}", workerAuth(http.HandlerFunc(s.handleWorkerAssetBySHA256)))

	if s.AuthHandlers != nil {
		s.AuthHandlers.Register(mux)
	}
	if s.BillingHandlers != nil {
		s.BillingHandlers.Register(mux)
	}
	if s.PaymentHandlers != nil {
		s.PaymentHandlers.Register(mux)
	}
	if s.AdminHandlers != nil {
		s.AdminHandlers.Register(mux)
	}
	if s.NotifyHandlers != nil {
		s.NotifyHandlers.Register(mux)
	}
	if s.AnalyticsHandlers != nil {
		s.AnalyticsHandlers.Register(mux)
	}
	if s.CreatorHandlers != nil {
		s.CreatorHandlers.Register(mux)
	}
	if s.WatcherHandlers != nil {
		s.WatcherHandlers.Register(mux)
	}

	if s.WebFS != nil {
		mux.HandleFunc("GET /assets/{path...}", s.handleAsset)
		// SPA 通配兜底：使用无方法通配 "/" 避免与无方法 "/api/" 及具体 "GET /{$}"、"GET /share/{id}" 产生 Go 1.22 ServeMux 优先级冲突，
		// 在 handler 内将非 /api/、非 /assets/ 的 GET/HEAD 路径统一返回 index.html，使 React <Route path="*"> 可达。
		mux.HandleFunc("/", s.handleSPAFallback)
	}

	// 任意 HTTP Method 的未知 /api/* 路由一律返回 404 JSON，绝不回落 SPA HTML。
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, http.StatusNotFound, "接口不存在")
	})

	var h http.Handler = mux
	// 先套 RateLimiter，再套 AuthMiddleware：确保请求进入限流器时已完成身份解析，管理员自动豁免限流。
	if s.RateLimiter != nil {
		h = s.RateLimiter.Middleware(h)
	}
	if s.AuthMiddleware != nil {
		inner := h
		authed := s.AuthMiddleware.Wrap(inner)
		h = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p := r.URL.Path
			if p == "/healthz" || p == "/readyz" || p == "/metrics" ||
				strings.HasPrefix(p, "/assets/") ||
				strings.HasPrefix(p, "/api/worker/") ||
				p == "/api/billing/webhooks/wechat" {
				inner.ServeHTTP(w, r)
				return
			}
			authed.ServeHTTP(w, r)
		})
	}
	return RequestLogAndMetricsMiddleware(s.Logger, s.Metrics)(h)
}

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), time.Second)
	defer cancel()
	if err := s.Store.Ping(ctx); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"ok":    false,
			"db":    "error",
			"error": err.Error(),
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true,
		"db": "ok",
	})
}

func (s *Server) handleReadyz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), time.Second)
	defer cancel()

	dbErr := s.Store.Ping(ctx)
	var queueDepth, inflightJobs int
	if dbErr == nil {
		var qErr error
		queueDepth, inflightJobs, qErr = s.Store.QueueStats()
		if qErr != nil {
			dbErr = qErr
		}
	}

	snap := WorkerStatusSnapshot{LastSeenSec: -1}
	if s.Workers != nil {
		snap = s.Workers.Snapshot(time.Now(), s.workerOfflineWindow())
	}

	dbOK := dbErr == nil
	dbState := "ok"
	if !dbOK {
		dbState = "error"
	}
	ready := dbOK && (!s.ReadyRequireWorker || snap.Online)

	resp := map[string]any{
		"ok":                   ready,
		"db":                   dbState,
		"worker_online":        snap.Online,
		"active_workers":       snap.ActiveWorkers,
		"last_worker_seen_sec": snap.LastSeenSec,
		"queue_depth":          queueDepth,
		"inflight_jobs":        inflightJobs,
	}
	if !dbOK {
		resp["error"] = dbErr.Error()
	}
	code := http.StatusOK
	if !ready {
		code = http.StatusServiceUnavailable
	}
	writeJSON(w, code, resp)
}

func (s *Server) handleQueueStatus(w http.ResponseWriter, r *http.Request) {
	priority := 0
	if s.AuthEnabled {
		id := auth.IdentityFromContext(r.Context())
		if id.IsAdmin() {
			priority = billing.PriorityAdmin
		} else if id.Authenticated && id.User != nil {
			priority = billing.PriorityCredits
			if s.BillingStore != nil {
				if sub, err := s.BillingStore.GetActiveSubscription(id.User.ID); err == nil && sub != nil && sub.IsActive(time.Now()) {
					priority = billing.PriorityCreatorSub
				}
			}
		}
	}
	templateID := strings.TrimSpace(r.URL.Query().Get("template_id"))
	est := s.EstimateQueueForBilling(priority, 0, 0, templateID, false)
	if est == nil {
		writeJSON(w, http.StatusOK, &billing.QueueEstimate{
			LoadLevel:    "idle",
			WorkerOnline: true,
		})
		return
	}
	writeJSON(w, http.StatusOK, est)
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if s.WebFS != nil {
		w.Header().Set("Cache-Control", "no-cache")
	}
	_, _ = w.Write(s.Web())
}

func (s *Server) handleSPAIndex(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(s.Web())
}

func (s *Server) handleSPAFallback(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	if p == "/api" || strings.HasPrefix(p, "/api/") {
		writeErr(w, http.StatusNotFound, "接口不存在")
		return
	}
	if p == "/assets" || strings.HasPrefix(p, "/assets/") {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.NotFound(w, r)
		return
	}
	s.handleSPAIndex(w, r)
}

func (s *Server) handleAsset(w http.ResponseWriter, r *http.Request) {
	if s.WebFS == nil {
		http.NotFound(w, r)
		return
	}
	rawSub := r.PathValue("path")
	if rawSub == "" ||
		strings.Contains(rawSub, "..") ||
		strings.Contains(rawSub, "\\") ||
		strings.Contains(r.URL.Path, "..") ||
		strings.Contains(r.URL.RawPath, "..") {
		http.NotFound(w, r)
		return
	}
	clean := strings.TrimPrefix(path.Clean("/assets/"+rawSub), "/")
	if clean == "" || clean == "assets" || !strings.HasPrefix(clean, "assets/") || strings.Contains(clean, "..") {
		http.NotFound(w, r)
		return
	}
	info, err := fs.Stat(s.WebFS, clean)
	if err != nil || info.IsDir() {
		http.NotFound(w, r)
		return
	}
	f, err := s.WebFS.Open(clean)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()

	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	if rs, ok := f.(io.ReadSeeker); ok {
		http.ServeContent(w, r, info.Name(), info.ModTime(), rs)
		return
	}
	data, err := io.ReadAll(f)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	http.ServeContent(w, r, info.Name(), info.ModTime(), bytes.NewReader(data))
}

func (s *Server) handleShare(w http.ResponseWriter, r *http.Request) {
	htmlBytes := s.Web()
	if id := strings.TrimSpace(r.PathValue("id")); id != "" && s.Store != nil {
		if job, err := s.Store.Get(id); err == nil && job != nil {
			allowed, _, shareTok := s.authorizeJobRead(r, job)
			if !s.AuthEnabled || job.ShareToken == "" || allowed {
				s.decorateJobMediaURLs(job, shareTok)
				publicBase := ResolvePublicBaseURL(r, s.PublicBaseURL, s.TrustProxyHeaders)
				shareImg := job.CoverURL
				if shareImg == "" {
					shareImg = job.PosterURL
				}
				htmlBytes = InjectShareMeta(htmlBytes, job, publicBase, shareImg)
			}
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if s.WebFS != nil {
		w.Header().Set("Cache-Control", "no-cache")
	}
	_, _ = w.Write(htmlBytes)
}

func (s *Server) handleRecentMatches(w http.ResponseWriter, r *http.Request) {
	rawID := strings.TrimSpace(r.PathValue("steam32_id"))
	steam32ID, err := strconv.ParseInt(rawID, 10, 64)
	if err != nil || steam32ID <= 0 || steam32ID > math.MaxUint32 {
		writeErr(w, http.StatusBadRequest, "steam32_id 必须为有效的正整数（Dota 2 好友代码）")
		return
	}
	matches, stale, err := s.OpenDota.RecentMatchesWithMeta(r.Context(), steam32ID)
	if err != nil {
		if errors.Is(err, replay.ErrRateLimited) {
			writeErr(w, http.StatusTooManyRequests, err.Error())
			return
		}
		writeErr(w, http.StatusBadGateway, "查询 OpenDota 近期战绩失败: "+err.Error())
		return
	}
	if stale {
		w.Header().Set("X-Cache-Stale", "true")
	}
	if s.Store != nil {
		for i := range matches {
			if !matches[i].ReplayExpired {
				continue
			}
			mid := matches[i].MatchID
			if ok, _ := replay.IsCompleteDem(s.Store.DemPath(mid)); ok ||
				s.Store.HasValidPreview(mid, steam32ID) ||
				s.HasMasterTape(mid, steam32ID) {
				matches[i].ReplayExpired = false
			}
		}
	}
	// 当对局为空时顺带探测玩家公开档案，帮助前端明确提示“未开启公开比赛数据 / 需刷新同步”。
	if len(matches) == 0 {
		if prof, pErr := s.OpenDota.PlayerProfileContext(r.Context(), steam32ID); pErr == nil && prof != nil {
			if name := strings.TrimSpace(prof.PersonaName); name != "" {
				w.Header().Set("X-Player-Name", url.QueryEscape(name))
			}
			if prof.HistoryUnavailable {
				w.Header().Set("X-Player-History-Unavailable", "true")
			}
		}
	}
	writeJSON(w, http.StatusOK, matches)
}

func (s *Server) handleRefreshPlayer(w http.ResponseWriter, r *http.Request) {
	rawID := strings.TrimSpace(r.PathValue("steam32_id"))
	steam32ID, err := strconv.ParseInt(rawID, 10, 64)
	if err != nil || steam32ID <= 0 || steam32ID > math.MaxUint32 {
		writeErr(w, http.StatusBadRequest, "steam32_id 必须为有效的正整数（Dota 2 好友代码）")
		return
	}
	if err := s.OpenDota.RefreshPlayerContext(r.Context(), steam32ID); err != nil {
		if errors.Is(err, replay.ErrRateLimited) {
			writeErr(w, http.StatusTooManyRequests, err.Error())
			return
		}
		writeErr(w, http.StatusBadGateway, "触发 OpenDota 战绩同步失败: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "steam32_id": steam32ID})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func (s *Server) handleCatalog(w http.ResponseWriter, r *http.Request) {
	cat := catalog.Default()
	etag := `"` + cat.ContentHash() + `"`
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "public, max-age=300")
	if inm := strings.TrimSpace(r.Header.Get("If-None-Match")); inm != "" {
		for _, part := range strings.Split(inm, ",") {
			if strings.TrimSpace(part) == etag || strings.TrimSpace(part) == "W/"+etag {
				w.WriteHeader(http.StatusNotModified)
				return
			}
		}
	}
	raw, err := cat.MarshalExportJSON()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "导出语义目录失败")
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

func (s *Server) handleListBGM(w http.ResponseWriter, r *http.Request) {
	snap, err := s.templateSnapshot()
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"items": []templatespec.BGMEntry{},
		})
		return
	}
	items := snap.BGMCatalog
	if items == nil {
		items = []templatespec.BGMEntry{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items": items,
	})
}

func (s *Server) handleWorkerAssetBySHA256(w http.ResponseWriter, r *http.Request) {
	hash := r.PathValue("hash")
	if len(hash) != 64 {
		writeErr(w, http.StatusBadRequest, "非法的素材 SHA-256 哈希")
		return
	}
	for i := 0; i < len(hash); i++ {
		c := hash[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			writeErr(w, http.StatusBadRequest, "非法的素材 SHA-256 哈希")
			return
		}
	}
	snap, err := s.templateSnapshot()
	if err != nil || snap.Assets == nil {
		writeErr(w, http.StatusNotFound, "素材目录不可用")
		return
	}
	entry, ok := snap.Assets.LookupByHash(hash)
	if !ok {
		writeErr(w, http.StatusNotFound, "素材哈希不在白名单内")
		return
	}
	if entry.SizeBytes <= 0 || entry.SizeBytes > templatespec.MaxAssetBytes {
		writeErr(w, http.StatusRequestEntityTooLarge, "素材超出单文件大小上限")
		return
	}
	w.Header().Set("Content-Type", entry.ContentType)
	w.Header().Set("X-Content-SHA256", entry.SHA256)
	w.Header().Set("X-Asset-Rel-Path", entry.RelPath)
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	http.ServeFile(w, r, entry.AbsPath)
}

func (s *Server) handleListTemplates(w http.ResponseWriter, r *http.Request) {
	templates, defaultID, _ := s.templates()
	writeJSON(w, http.StatusOK, map[string]any{
		"default_template_id": defaultID,
		"templates":           templates,
	})
}

func (s *Server) handleTemplateSample(w http.ResponseWriter, r *http.Request) {
	s.serveTemplateSampleAsset(w, r, ".mp4", "video/mp4")
}

func (s *Server) handleTemplatePoster(w http.ResponseWriter, r *http.Request) {
	s.serveTemplateSampleAsset(w, r, ".jpg", "image/jpeg")
}

func (s *Server) serveTemplateSampleAsset(w http.ResponseWriter, r *http.Request, ext, contentType string) {
	id := strings.TrimSpace(r.PathValue("id"))
	if !templateIDRe.MatchString(id) {
		writeErr(w, http.StatusBadRequest, "非法的模板 ID")
		return
	}
	path := filepath.Join(s.Store.DataDir(), "samples", id+ext)
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() == 0 {
		writeErr(w, http.StatusNotFound, "该模板暂无样片")
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "public, max-age=300")
	http.ServeFile(w, r, path)
}

func isValidHeroSlug(s string) bool {
	if len(s) == 0 || len(s) > 48 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_') {
			return false
		}
	}
	return true
}

func (s *Server) handleHeroPortrait(w http.ResponseWriter, r *http.Request) {
	raw := strings.TrimSpace(r.PathValue("slug"))
	slug := strings.TrimSuffix(strings.ToLower(raw), ".png")
	if !isValidHeroSlug(slug) {
		writeErr(w, http.StatusBadRequest, "非法的英雄标识")
		return
	}
	dir := s.TemplatesDir
	if dir == "" {
		dir = TemplatesDirFromEnv()
	}
	assetPath := filepath.Join(dir, "_assets", "heroes", slug+".png")
	info, err := os.Stat(assetPath)
	if err != nil || info.IsDir() || info.Size() == 0 {
		writeErr(w, http.StatusNotFound, "英雄肖像不存在")
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	http.ServeFile(w, r, assetPath)
}

func (s *Server) handleBgmPreview(w http.ResponseWriter, r *http.Request) {
	raw := strings.TrimSpace(r.PathValue("name"))
	name := strings.TrimSuffix(strings.ToLower(raw), ".mp3")
	if !isValidHeroSlug(name) && !templateIDRe.MatchString(name) {
		writeErr(w, http.StatusBadRequest, "非法的 BGM 标识")
		return
	}
	dir := s.TemplatesDir
	if dir == "" {
		dir = TemplatesDirFromEnv()
	}
	assetPath := filepath.Join(dir, "_assets", "bgm", name+".mp3")
	info, err := os.Stat(assetPath)
	if err != nil || info.IsDir() || info.Size() == 0 {
		writeErr(w, http.StatusNotFound, "BGM 试听素材不存在")
		return
	}
	w.Header().Set("Content-Type", "audio/mpeg")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	http.ServeFile(w, r, assetPath)
}

type createJobReq struct {
	MatchID     int64           `json:"match_id"`
	Steam32ID   int64           `json:"steam32_id"`
	TemplateID  string          `json:"template_id"`
	Force       bool            `json:"force"`
	Quality     string          `json:"quality"`
	BGM         string          `json:"bgm"`
	Watermark   *bool           `json:"watermark"`
	ShowCallout *bool           `json:"show_callout"`
	CustomTag   string          `json:"custom_tag"`
	CustomClips []CustomClipReq `json:"custom_clips"`
	ClipSource  string          `json:"clip_source"`
}

func (s *Server) handleCreateJob(w http.ResponseWriter, r *http.Request) {
	if auth.AuthErrorFromContext(r.Context()) == auth.AuthErrorUserBanned {
		writeJSON(w, http.StatusForbidden, map[string]string{
			"code":  auth.AuthErrorUserBanned,
			"error": "账号已被封禁，无法继续操作",
		})
		return
	}
	var req createJobReq
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	if req.MatchID <= 0 || req.Steam32ID <= 0 {
		writeErr(w, http.StatusBadRequest, "match_id 与 steam32_id 都必须为正整数")
		return
	}

	rawOpts := &RenderOptions{
		Quality:     req.Quality,
		BGM:         req.BGM,
		Watermark:   req.Watermark,
		ShowCallout: req.ShowCallout,
		CustomTag:   req.CustomTag,
		CustomClips: req.CustomClips,
		ClipSource:  req.ClipSource,
	}
	if err := rawOpts.Validate(); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	opts := rawOpts.Normalize()

	templates, defaultID, loaded := s.templates()
	templateID := strings.TrimSpace(req.TemplateID)
	if templateID == "" {
		templateID = defaultID
	}
	if exists, regLoaded := s.hasRenderableTemplate(templateID); regLoaded && !exists {
		writeErr(w, http.StatusBadRequest, "不存在的模板: "+templateID)
		return
	} else if !regLoaded && loaded && !hasTemplate(templates, templateID) {
		writeErr(w, http.StatusBadRequest, "不存在的模板: "+templateID)
		return
	}

	// 内容安全审核严格位于获取 createMu 与开启任何计费/SQLite 写事务之前，
	// 拦截违规 custom_tag 返回 400 CONTENT_UNSAFE（0 扣点、不建任务、不持锁发起外网请求）。
	if s.Moderator != nil && strings.TrimSpace(opts.CustomTag) != "" {
		var callerMPOpenID string
		if id := auth.IdentityFromContext(r.Context()); id.Authenticated && id.User != nil {
			callerMPOpenID = strings.TrimSpace(id.User.WeChatMPOpenID)
		}
		modRes := s.Moderator.CheckText(r.Context(), opts.CustomTag, callerMPOpenID)
		if !modRes.Allowed {
			msg := strings.TrimSpace(modRes.Message)
			if msg == "" {
				msg = "自定义角标包含违规内容，请修改后重试"
			}
			writeJSON(w, http.StatusBadRequest, map[string]string{
				"error": msg,
				"code":  notify.CodeContentUnsafe,
			})
			return
		}
	}

	clientIP := ClientIP(r, s.TrustProxyHeaders)

	if s.AuthEnabled {
		s.handleCreateJobAuthed(w, r, req, opts, templateID, clientIP)
		return
	}

	s.createMu.Lock()
	if !req.Force {
		existing, err := s.Store.FindReusableWithOptions(req.MatchID, req.Steam32ID, templateID, opts)
		if err != nil {
			s.createMu.Unlock()
			writeErr(w, http.StatusInternalServerError, "查询已有任务失败: "+err.Error())
			return
		}
		if existing != nil {
			s.createMu.Unlock()
			writeJSON(w, http.StatusOK, map[string]any{
				"job_id":         existing.ID,
				"status":         existing.Status,
				"template_id":    existing.TemplateID,
				"render_options": existing.RenderOptions,
				"reused":         true,
			})
			return
		}
	}

	if s.MaxInFlightPerIP > 0 && clientIP != "" {
		inFlight, err := s.Store.CountInFlightByIP(clientIP)
		if err != nil {
			s.createMu.Unlock()
			writeErr(w, http.StatusInternalServerError, "查询在途任务数失败: "+err.Error())
			return
		}
		if inFlight >= s.MaxInFlightPerIP {
			s.createMu.Unlock()
			writeErr(w, http.StatusTooManyRequests, "当前排队任务数已达上限，请等待已有任务完成后再提交")
			return
		}
	}

	// 持有 createMu 完成原子校验与建库：并发提交既不会穿透去重检查，也不会穿透单 IP 在途上限。
	job, code, msg := s.createJob(req.MatchID, req.Steam32ID, templateID, opts, clientIP)
	s.createMu.Unlock()
	if code != 0 {
		writeErr(w, code, msg)
		return
	}
	s.recordJobSubmitEvent(r, job)
	s.markWatchRendered(r, job.MatchID)
	go s.analyzeWithForce(job.ID, job.MatchID, job.Steam32ID, job.RenderOptions, req.Force)
	writeJSON(w, http.StatusOK, map[string]any{
		"job_id":         job.ID,
		"status":         job.Status,
		"template_id":    job.TemplateID,
		"render_options": job.RenderOptions,
	})
}

func (s *Server) createJob(matchID, steam32ID int64, templateID string, opts *RenderOptions, clientIP string) (*Job, int, string) {
	id, err := newJobID()
	if err != nil {
		return nil, http.StatusInternalServerError, "生成任务 ID 失败"
	}
	job, err := s.Store.CreateWithBillingTx(CreateParams{
		ID:           id,
		MatchID:      matchID,
		Steam32ID:    steam32ID,
		TemplateID:   templateID,
		TemplateHash: s.templateHashFor(templateID),
		Priority:     0,
		Options:      opts,
		ClientIP:     clientIP,
		BillingState: BillingStateNone,
		ReuseQuoted:  s.HasMasterTape(matchID, steam32ID),
	}, nil)
	if err != nil {
		return nil, http.StatusInternalServerError, "创建任务失败: " + err.Error()
	}
	return job, 0, ""
}

func (s *Server) templateHashFor(templateID string) string {
	snap, err := s.templateSnapshot()
	if err == nil && snap != nil {
		if sp, ok := snap.Get(templateID); ok {
			return sp.TemplateHash
		}
	}
	return ""
}

func (s *Server) evaluateCreatePolicy(
	id auth.Identity,
	matchID, steam32ID int64,
	templateID string,
	opts *RenderOptions,
	clientIP string,
) (billing.PolicyDecision, *billing.Subscription, error) {
	engine := s.PolicyEngine
	if engine == nil {
		engine = billing.NewPolicyEngine(billing.DefaultPricingConfig())
		s.WirePolicyTemplates(engine)
	}
	effectiveClipSource := s.resolveEffectiveClipSource(matchID, steam32ID, opts)
	in := billing.PolicyInput{
		AuthEnabled:   true,
		Identity:      id,
		TemplateID:    templateID,
		Quality:       opts.Quality,
		BGM:           opts.BGM,
		Watermark:     opts.Watermark,
		CustomTag:     opts.CustomTag,
		CustomClips:   len(opts.CustomClips),
		ClipSource:    effectiveClipSource,
		HasMasterTape: s.HasMasterTape(matchID, steam32ID),
	}
	var activeSub *billing.Subscription
	if id.Authenticated && id.User != nil {
		if s.BillingStore != nil {
			acc, err := s.BillingStore.GetAccount(id.User.ID)
			if err != nil {
				return billing.PolicyDecision{}, nil, err
			}
			in.Balance = acc.Balance
			sub, err := s.BillingStore.GetActiveSubscription(id.User.ID)
			if err != nil {
				return billing.PolicyDecision{}, nil, err
			}
			in.Subscription = sub
			activeSub = sub
		}
	} else if s.AuthStore != nil {
		q, err := s.AuthStore.GetGuestQuota(id.GuestID, clientIP, time.Now())
		if err != nil {
			return billing.PolicyDecision{}, nil, err
		}
		in.GuestQuota = q
	}
	return engine.EvaluatePolicy(in), activeSub, nil
}

func (s *Server) handleCreateJobAuthed(
	w http.ResponseWriter,
	r *http.Request,
	req createJobReq,
	opts *RenderOptions,
	templateID string,
	clientIP string,
) {
	id := auth.IdentityFromContext(r.Context())
	ownerKey := id.OwnerKey()

	// 1. 先执行服务端权威策略裁决：访客越权请求（403）直接拒绝，同时构造规范化 effectiveOpts 用于去重。
	decision, _, err := s.evaluateCreatePolicy(id, req.MatchID, req.Steam32ID, templateID, opts, clientIP)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "评估任务权益失败: "+err.Error())
		return
	}
	if !decision.Allowed && decision.HTTPStatus == http.StatusForbidden {
		writeJSON(w, http.StatusForbidden, billing.APIError{
			Error:            decision.DenialMessage,
			Code:             decision.DenialCode,
			RequiredCredits:  decision.CostCredits,
			AvailableCredits: decision.AvailableCredits,
			Decision:         &decision,
		})
		return
	}

	effectiveOpts := opts.Normalize()
	effectiveOpts.Quality = decision.EffectiveQuality
	wm := decision.EffectiveWatermark
	effectiveOpts.Watermark = &wm

	// 2. 持 createMu：先按规范化 effectiveOpts 执行同用户去重（命中直接 200 reused:true，0 扣点/0 配额）。
	s.createMu.Lock()
	if !req.Force {
		existing, err := s.Store.FindReusableWithOptionsByUser(ownerKey, req.MatchID, req.Steam32ID, templateID, effectiveOpts)
		if err != nil {
			s.createMu.Unlock()
			writeErr(w, http.StatusInternalServerError, "查询已有任务失败: "+err.Error())
			return
		}
		if existing != nil {
			s.createMu.Unlock()
			writeJSON(w, http.StatusOK, map[string]any{
				"job_id":         existing.ID,
				"status":         existing.Status,
				"template_id":    existing.TemplateID,
				"render_options": existing.RenderOptions,
				"reused":         true,
				"priority":       existing.Priority,
				"cost_credits":   0,
				"billing_state":  existing.BillingState,
				"share_token":    existing.ShareToken,
			})
			return
		}
	}

	// 3. 校验单 IP 在途任务上限（429，管理员豁免），随后在锁内刷新余额/月卡/访客配额做最终准入校验（402/403）。
	if !id.IsAdmin() && s.MaxInFlightPerIP > 0 && clientIP != "" {
		inFlight, err := s.Store.CountInFlightByIP(clientIP)
		if err != nil {
			s.createMu.Unlock()
			writeErr(w, http.StatusInternalServerError, "查询在途任务数失败: "+err.Error())
			return
		}
		if inFlight >= s.MaxInFlightPerIP {
			s.createMu.Unlock()
			writeErr(w, http.StatusTooManyRequests, "当前排队任务数已达上限，请等待已有任务完成后再提交")
			return
		}
	}

	decision, activeSub, err := s.evaluateCreatePolicy(id, req.MatchID, req.Steam32ID, templateID, opts, clientIP)
	if err != nil {
		s.createMu.Unlock()
		writeErr(w, http.StatusInternalServerError, "校验任务余额与配额失败: "+err.Error())
		return
	}
	if !decision.Allowed {
		s.createMu.Unlock()
		statusCode := decision.HTTPStatus
		if statusCode == 0 {
			statusCode = http.StatusPaymentRequired
		}
		writeJSON(w, statusCode, billing.APIError{
			Error:            decision.DenialMessage,
			Code:             decision.DenialCode,
			RequiredCredits:  decision.CostCredits,
			AvailableCredits: decision.AvailableCredits,
			Decision:         &decision,
		})
		return
	}

	effectiveOpts.Quality = decision.EffectiveQuality
	wm = decision.EffectiveWatermark
	effectiveOpts.Watermark = &wm
	if len(effectiveOpts.CustomClips) > 0 {
		effectiveOpts.ClipSource = s.resolveEffectiveClipSource(req.MatchID, req.Steam32ID, opts)
	}

	// 4. 在单个 SQLite 事务内原子冻结积分/扣减月卡配额/扣减访客配额 + INSERT jobs。
	jobID, err := newJobID()
	if err != nil {
		s.createMu.Unlock()
		writeErr(w, http.StatusInternalServerError, "生成任务 ID 失败")
		return
	}
	shareToken, err := newShareToken()
	if err != nil {
		s.createMu.Unlock()
		writeErr(w, http.StatusInternalServerError, "生成分享令牌失败")
		return
	}

	billingState := BillingStateNone
	switch decision.BillingMode {
	case billing.BillingModeCredits:
		if decision.CostCredits > 0 {
			billingState = BillingStateFrozen
		}
	case billing.BillingModeSubQuota:
		billingState = BillingStateSubQuota
	case billing.BillingModeGuestQuota:
		billingState = BillingStateGuestQuota
	}

	job, err := s.Store.CreateWithBillingTx(CreateParams{
		ID:           jobID,
		MatchID:      req.MatchID,
		Steam32ID:    req.Steam32ID,
		TemplateID:   templateID,
		TemplateHash: s.templateHashFor(templateID),
		Priority:     decision.Priority,
		Options:      effectiveOpts,
		ClientIP:     clientIP,
		UserID:       ownerKey,
		CostCredits:  decision.CostCredits,
		BillingState: billingState,
		ReuseQuoted:  decision.HasMasterTape,
		ShareToken:   shareToken,
	}, func(tx *sql.Tx) error {
		switch decision.BillingMode {
		case billing.BillingModeCredits:
			if decision.CostCredits > 0 && s.BillingStore != nil && id.User != nil {
				return s.BillingStore.FreezeTx(tx, id.User.ID, decision.CostCredits, jobID)
			}
		case billing.BillingModeSubQuota:
			if s.BillingStore != nil && activeSub != nil {
				return s.BillingStore.ConsumeSubQuotaTx(tx, activeSub.ID)
			}
		case billing.BillingModeGuestQuota:
			if s.AuthStore != nil {
				return s.AuthStore.ConsumeGuestQuotaTx(tx, id.GuestID, clientIP, time.Now())
			}
		}
		return nil
	})
	s.createMu.Unlock()
	if err != nil {
		switch {
		case errors.Is(err, billing.ErrInsufficientCredits):
			writeJSON(w, http.StatusPaymentRequired, billing.APIError{
				Error:            "积分不足，请先充值后再提交任务",
				Code:             billing.DenialInsufficientCredits,
				RequiredCredits:  decision.CostCredits,
				AvailableCredits: decision.AvailableCredits,
				Decision:         &decision,
			})
		case errors.Is(err, auth.ErrGuestQuotaExceeded):
			writeJSON(w, http.StatusPaymentRequired, billing.APIError{
				Error:    "今日免费体验配额已用完，登录后即可获得新手积分继续生成",
				Code:     billing.DenialGuestQuotaExceeded,
				Decision: &decision,
			})
		case errors.Is(err, billing.ErrSubQuotaExceeded):
			writeJSON(w, http.StatusPaymentRequired, billing.APIError{
				Error:    "当月订阅配额已用完，请刷新重试",
				Code:     billing.DenialInsufficientCredits,
				Decision: &decision,
			})
		default:
			writeErr(w, http.StatusInternalServerError, "创建任务失败: "+err.Error())
		}
		return
	}

	s.recordJobSubmitEvent(r, job)
	s.markWatchRendered(r, job.MatchID)
	go s.analyzeWithForce(job.ID, job.MatchID, job.Steam32ID, job.RenderOptions, req.Force)
	writeJSON(w, http.StatusOK, map[string]any{
		"job_id":         job.ID,
		"status":         job.Status,
		"template_id":    job.TemplateID,
		"render_options": job.RenderOptions,
		"priority":       job.Priority,
		"cost_credits":   job.CostCredits,
		"billing_state":  job.BillingState,
		"share_token":    job.ShareToken,
	})
}

func extractShareToken(r *http.Request) string {
	if r == nil {
		return ""
	}
	if tok := strings.TrimSpace(r.URL.Query().Get("share_token")); tok != "" {
		return tok
	}
	return strings.TrimSpace(r.URL.Query().Get("t"))
}

// authorizeJobRead 校验当前请求是否可读取任务及其媒体资源。
// 返回 (allowed, isShareVisitor, matchedShareToken)。
func (s *Server) authorizeJobRead(r *http.Request, job *Job) (bool, bool, string) {
	if !s.AuthEnabled {
		return true, false, ""
	}
	if job == nil {
		return false, false, ""
	}
	// 历史无归属任务兼容公开只读
	if job.UserID == "" {
		return true, false, ""
	}
	id := auth.IdentityFromContext(r.Context())
	if id.IsAdmin() {
		return true, false, ""
	}
	if owner := id.OwnerKey(); owner != "" && owner == job.UserID {
		return true, false, ""
	}
	tok := extractShareToken(r)
	if tok != "" && job.ShareToken != "" && subtle.ConstantTimeCompare([]byte(tok), []byte(job.ShareToken)) == 1 {
		return true, true, tok
	}
	if s.isJobPublicShowcase(job) {
		return true, true, ""
	}
	return false, false, ""
}

// authorizeJobWrite 校验当前请求是否可删除任务（仅归属者/管理员/历史无归属任务允许；share_token 不可删除）。
func (s *Server) authorizeJobWrite(r *http.Request, job *Job) bool {
	if !s.AuthEnabled {
		return true
	}
	if job == nil {
		return false
	}
	if job.UserID == "" {
		return true
	}
	id := auth.IdentityFromContext(r.Context())
	if id.IsAdmin() {
		return true
	}
	owner := id.OwnerKey()
	return owner != "" && owner == job.UserID
}

func (s *Server) handleListJobs(w http.ResponseWriter, r *http.Request) {
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			limit = n
		}
	}
	var (
		list []*Job
		err  error
	)
	if s.AuthEnabled {
		ownerKey := auth.IdentityFromContext(r.Context()).OwnerKey()
		if ownerKey == "" {
			list = make([]*Job, 0)
		} else {
			list, err = s.Store.ListByUser(ownerKey, limit)
		}
	} else {
		list, err = s.Store.List(limit)
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "读取任务列表失败: "+err.Error())
		return
	}
	for _, job := range list {
		s.decorateJobMediaURLs(job, "")
	}
	s.populateQueueInfo(list...)
	s.populateLikedByMe(r, list...)
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleGetJob(w http.ResponseWriter, r *http.Request) {
	job, err := s.Store.Get(r.PathValue("id"))
	if err == ErrNotFound {
		writeErr(w, http.StatusNotFound, "任务不存在")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "读取任务失败: "+err.Error())
		return
	}
	allowed, isShareVisitor, shareTok := s.authorizeJobRead(r, job)
	if !allowed {
		writeJSON(w, http.StatusForbidden, billing.APIError{
			Error: "无权访问该任务",
			Code:  "FORBIDDEN",
		})
		return
	}
	s.decorateJobMediaURLs(job, shareTok)
	s.populateQueueInfo(job)
	s.populateLikedByMe(r, job)
	if isShareVisitor {
		job.CostCredits = 0
		job.BillingState = ""
		job.WorkerID = ""
		job.UserID = ""
		job.ShareToken = ""
	}
	writeJSON(w, http.StatusOK, job)
}

func (s *Server) handleDeleteJob(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if s.AuthEnabled {
		job, err := s.Store.Get(id)
		if errors.Is(err, ErrNotFound) {
			writeErr(w, http.StatusNotFound, "任务不存在")
			return
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "读取任务失败: "+err.Error())
			return
		}
		if !s.authorizeJobWrite(r, job) {
			writeJSON(w, http.StatusForbidden, billing.APIError{
				Error: "无权删除该任务",
				Code:  "FORBIDDEN",
			})
			return
		}
	}
	videoKey, posterKey, coverKey, err := s.Store.DeleteReturningAllMedia(id)
	if err != nil {
		switch {
		case errors.Is(err, ErrNotFound):
			writeErr(w, http.StatusNotFound, "任务不存在")
		case errors.Is(err, ErrJobActive):
			writeErr(w, http.StatusConflict, "任务正在分析或渲染中，暂不能删除")
		default:
			writeErr(w, http.StatusInternalServerError, "删除任务失败: "+err.Error())
		}
		return
	}
	if s.isS3Mode() {
		s.deleteS3BestEffort(videoKey, posterKey, coverKey)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "job_id": id})
}

func (s *Server) handleCancelJob(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if s.AuthEnabled {
		job, err := s.Store.Get(id)
		if errors.Is(err, ErrNotFound) {
			writeErr(w, http.StatusNotFound, "任务不存在")
			return
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "读取任务失败: "+err.Error())
			return
		}
		if !s.authorizeJobWrite(r, job) {
			writeJSON(w, http.StatusForbidden, billing.APIError{
				Error: "无权终止该任务",
				Code:  "FORBIDDEN",
			})
			return
		}
	}

	s.finishMu.Lock()
	cancelledJob, err := s.Store.Cancel(id)
	s.finishMu.Unlock()

	if err != nil {
		switch {
		case errors.Is(err, ErrNotFound):
			writeErr(w, http.StatusNotFound, "任务不存在")
		case errors.Is(err, ErrJobNotCancellable):
			writeErr(w, http.StatusConflict, "任务已结束，无需终止")
		default:
			writeErr(w, http.StatusInternalServerError, "终止任务失败: "+err.Error())
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		"job_id":        cancelledJob.ID,
		"status":        cancelledJob.Status,
		"billing_state": cancelledJob.BillingState,
		"refunded":      cancelledJob.BillingState == BillingStateRefunded,
		"job":           cancelledJob,
	})
}

func (s *Server) handleVideo(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	job, err := s.Store.Get(id)
	if err == ErrNotFound {
		writeErr(w, http.StatusNotFound, "任务不存在")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "读取任务失败: "+err.Error())
		return
	}
	if allowed, _, _ := s.authorizeJobRead(r, job); !allowed {
		writeJSON(w, http.StatusForbidden, billing.APIError{
			Error: "无权访问该成片",
			Code:  "FORBIDDEN",
		})
		return
	}
	if job.Status != StatusDone {
		writeErr(w, http.StatusNotFound, "成片尚未生成")
		return
	}
	if job.MediaExpired || strings.TrimSpace(job.MediaExpiredAt) != "" {
		writeJSON(w, http.StatusGone, map[string]string{
			"code":  "MEDIA_EXPIRED",
			"error": "成片文件已超过本地保留期限，可点击重新渲染",
		})
		return
	}
	path := s.Store.VideoPath(id)
	if s.isS3Mode() && job.VideoKey != "" {
		_, statErr := os.Stat(path)
		if s.hasStaticCDN() || statErr != nil {
			u, uerr := s.Storage.PublicURL(job.VideoKey, s.storagePresignTTL())
			if uerr != nil {
				writeErr(w, http.StatusInternalServerError, "生成成片访问链接失败: "+uerr.Error())
				return
			}
			w.Header().Set("Cache-Control", "private, max-age=300")
			http.Redirect(w, r, u, http.StatusFound)
			return
		}
	}
	if _, err := os.Stat(path); err != nil {
		writeErr(w, http.StatusNotFound, "成片文件不存在")
		return
	}
	// ServeFile 支持 Range，浏览器 <video> 可拖动播放。
	w.Header().Set("Content-Type", "video/mp4")
	http.ServeFile(w, r, path)
}

func (s *Server) handlePoster(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	job, err := s.Store.Get(id)
	if err == ErrNotFound {
		writeErr(w, http.StatusNotFound, "任务不存在")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "读取任务失败: "+err.Error())
		return
	}
	if allowed, _, _ := s.authorizeJobRead(r, job); !allowed {
		writeJSON(w, http.StatusForbidden, billing.APIError{
			Error: "无权访问该封面",
			Code:  "FORBIDDEN",
		})
		return
	}
	if job.Status != StatusDone {
		writeErr(w, http.StatusNotFound, "封面尚未生成")
		return
	}
	if s.isS3Mode() && job.PosterKey != "" {
		u, uerr := s.Storage.PublicURL(job.PosterKey, s.storagePresignTTL())
		if uerr != nil {
			writeErr(w, http.StatusInternalServerError, "生成封面访问链接失败: "+uerr.Error())
			return
		}
		w.Header().Set("Cache-Control", "private, max-age=300")
		http.Redirect(w, r, u, http.StatusFound)
		return
	}
	path := s.Store.PosterPath(id)
	if _, err := os.Stat(path); err != nil {
		writeErr(w, http.StatusNotFound, "封面文件不存在")
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	http.ServeFile(w, r, path)
}

func (s *Server) handleCover(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	job, err := s.Store.Get(id)
	if err == ErrNotFound {
		writeErr(w, http.StatusNotFound, "任务不存在")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "读取任务失败: "+err.Error())
		return
	}
	if allowed, _, _ := s.authorizeJobRead(r, job); !allowed {
		writeJSON(w, http.StatusForbidden, billing.APIError{
			Error: "无权访问该封面",
			Code:  "FORBIDDEN",
		})
		return
	}
	if job.Status != StatusDone {
		writeErr(w, http.StatusNotFound, "封面尚未生成")
		return
	}

	// 优先分发自动电竞封面图（S3 302 或本地 CoverPath）
	if job.CoverKey != "" {
		if s.isS3Mode() {
			u, uerr := s.Storage.PublicURL(job.CoverKey, s.storagePresignTTL())
			if uerr != nil {
				writeErr(w, http.StatusInternalServerError, "生成封面访问链接失败: "+uerr.Error())
				return
			}
			w.Header().Set("Cache-Control", "private, max-age=300")
			http.Redirect(w, r, u, http.StatusFound)
			return
		}
		coverPath := s.Store.CoverPath(id)
		if _, err := os.Stat(coverPath); err == nil {
			w.Header().Set("Content-Type", "image/jpeg")
			http.ServeFile(w, r, coverPath)
			return
		}
	}

	// 优雅回退至 poster（兼容旧任务或封面生成降级场景）
	if s.isS3Mode() && job.PosterKey != "" {
		u, uerr := s.Storage.PublicURL(job.PosterKey, s.storagePresignTTL())
		if uerr != nil {
			writeErr(w, http.StatusInternalServerError, "生成封面访问链接失败: "+uerr.Error())
			return
		}
		w.Header().Set("Cache-Control", "private, max-age=300")
		http.Redirect(w, r, u, http.StatusFound)
		return
	}
	posterPath := s.Store.PosterPath(id)
	if _, err := os.Stat(posterPath); err == nil {
		w.Header().Set("Content-Type", "image/jpeg")
		http.ServeFile(w, r, posterPath)
		return
	}
	writeErr(w, http.StatusNotFound, "封面文件不存在")
}

// ClaimPayloadV2 strictly conforms to docs/schemas/claim_payload.v2.schema.json (Draft 2020-12).
type ClaimPayloadV2 struct {
	ProtocolVersion   int                   `json:"protocol_version"`
	JobID             string                `json:"job_id"`
	LeaseToken        string                `json:"lease_token"`
	LeaseExpiresAt    int64                 `json:"lease_expires_at"`
	MatchID           int64                 `json:"match_id"`
	Steam32ID         int64                 `json:"steam32_id"`
	AnalysisID        string                `json:"analysis_id"`
	ReplayLocalPath   string                `json:"replay_local_path,omitempty"`
	ReplayDownloadURL string                `json:"replay_download_url,omitempty"`
	Highlights        analyzer.HighlightsV2 `json:"highlights"`
	TemplateSnapshot  templatespec.Spec     `json:"template_snapshot"`
	Master            MasterDirective       `json:"master"`
	RenderOptions     WorkerRenderOptions   `json:"render_options"`
}

type claimRequestBody struct {
	WorkerID        string   `json:"worker_id"`
	NodeID          string   `json:"node_id"`
	ProtocolVersion int      `json:"protocol_version"`
	Capability      string   `json:"capability"`
	Capabilities    []string `json:"capabilities"`
	Features        []string `json:"features"`
}

func defaultLegacyWorkerFeatures() []string {
	return []string{"segmenter.standard", "segmenter.montage"}
}

func deriveCapabilityFromList(caps []string, fallback string) string {
	if len(caps) == 0 {
		return NormalizeWorkerCapability(fallback)
	}
	var hasRecord, hasCompose bool
	for _, c := range caps {
		switch strings.ToLower(strings.TrimSpace(c)) {
		case "record", "gpu", WorkerCapGPURecord:
			hasRecord = true
		case "compose", "cpu", WorkerCapComposeOnly:
			hasCompose = true
		case "full":
			hasRecord = true
			hasCompose = true
		}
	}
	switch {
	case hasRecord && hasCompose:
		return WorkerCapFull
	case hasCompose:
		return WorkerCapComposeOnly
	case hasRecord:
		return WorkerCapGPURecord
	default:
		return NormalizeWorkerCapability(fallback)
	}
}

func (s *Server) resolveClaimTemplateSpec(templateID string) templatespec.Spec {
	snap, err := s.templateSnapshot()
	if err == nil && snap != nil {
		if sp, ok := snap.Get(templateID); ok {
			return sp
		}
	}
	return templatespec.FallbackSpec(templateID)
}

func (s *Server) handleClaim(w http.ResponseWriter, r *http.Request) {
	var body claimRequestBody
	var featuresExplicit bool
	var protoExplicit bool
	if r.Body != nil {
		raw, rerr := io.ReadAll(io.LimitReader(r.Body, 16<<10))
		if rerr == nil && len(bytes.TrimSpace(raw)) > 0 {
			if err := json.Unmarshal(raw, &body); err != nil {
				writeErr(w, http.StatusBadRequest, "claim 请求体不是合法 JSON")
				return
			}
			var rawMap map[string]json.RawMessage
			if json.Unmarshal(raw, &rawMap) == nil {
				_, featuresExplicit = rawMap["features"]
				_, protoExplicit = rawMap["protocol_version"]
			}
		}
	}

	// 1. 协议版本握手（docs/contracts.md §2）：请求体或请求头任意一侧显式上报非 2 版本时返回 426 Upgrade Required。
	if hdr := strings.TrimSpace(r.Header.Get("X-Worker-Protocol-Version")); hdr != "" {
		if parsed, err := strconv.Atoi(hdr); err != nil || parsed != 2 {
			writeJSON(w, http.StatusUpgradeRequired, map[string]any{
				"error":                     "unsupported worker protocol_version; expected 2",
				"code":                      "UPGRADE_REQUIRED",
				"required_protocol_version": 2,
			})
			return
		}
	}
	if protoExplicit && body.ProtocolVersion != 2 {
		writeJSON(w, http.StatusUpgradeRequired, map[string]any{
			"error":                     "unsupported worker protocol_version; expected 2",
			"code":                      "UPGRADE_REQUIRED",
			"required_protocol_version": 2,
		})
		return
	}
	protoVer := 2

	workerID := ValidWorkerID(body.WorkerID)
	if workerID == "" {
		workerID = WorkerIDFromRequest(r)
	}
	nodeID := strings.TrimSpace(body.NodeID)
	if nodeID == "" {
		nodeID = strings.TrimSpace(r.Header.Get("X-Worker-Node-ID"))
	}
	if nodeID == "" {
		nodeID = strings.TrimSpace(s.LocalNodeID)
	}
	if nodeID == "" {
		nodeID = DefaultLocalNodeID
	}

	capFallback := strings.TrimSpace(body.Capability)
	if capFallback == "" {
		capFallback = WorkerCapabilityFromRequest(r)
	}
	capability := deriveCapabilityFromList(body.Capabilities, capFallback)
	acceptReuse := WorkerAcceptReuseFromRequest(r)

	workerFeatures := body.Features
	if !featuresExplicit {
		workerFeatures = defaultLegacyWorkerFeatures()
	}

	if s.Workers != nil {
		s.Workers.TouchWithProfile(workerID, capability, nodeID, protoVer, workerFeatures, time.Now())
	}

	hasComposeWorkers := false
	if s.Workers != nil {
		byCap := s.countOnlineWorkersByCapability()
		hasComposeWorkers = byCap[WorkerCapComposeOnly] > 0
	}

	// 预先读取模板快照（只读内存缓存，绝不在 SQLite 事务内触发慢 IO）。
	tplSnap, _ := s.templateSnapshot()
	canClaim := func(j *Job) bool {
		if j == nil {
			return false
		}
		var spec templatespec.Spec
		if tplSnap != nil {
			if sp, ok := tplSnap.Get(j.TemplateID); ok {
				spec = sp
			} else {
				spec = templatespec.FallbackSpec(j.TemplateID)
			}
		} else {
			spec = templatespec.FallbackSpec(j.TemplateID)
		}
		return WorkerHasAllFeatures(workerFeatures, spec.RequiredFeatures)
	}

	localNode := strings.TrimSpace(s.LocalNodeID)
	if localNode == "" {
		localNode = DefaultLocalNodeID
	}
	defaultProf := DefaultRecorderProfile()
	defaultProfHash := defaultProf.Hash()
	checkRemote := s.masterPresigner() != nil
	mts := s.MasterTapes()
	matcher := func(j *Job, remoteSet map[string]struct{}) bool {
		if j == nil || j.NeedsRecord || j.Highlights == nil {
			return false
		}
		analyzer.NormalizeHighlightsCameras(j.Highlights)
		// 本地磁盘亲和匹配：仅当 worker node_id 匹配控制面本地卷时命中本地母带。
		if nodeID == localNode {
			dir := filepath.Join(s.Store.ClipsDir(), masterTapeKey(j.MatchID, j.Steam32ID))
			if mts.verifyLocalMasterDir(dir, j.Highlights, defaultProf) {
				return true
			}
		}
		if checkRemote && len(remoteSet) > 0 {
			if sig := ComputeClipsSignature(j.Highlights, defaultProf); sig != "" {
				if _, ok := remoteSet[RemoteMasterIndexKey(masterTapeKey(j.MatchID, j.Steam32ID), sig, defaultProfHash)]; ok {
					return true
				}
			}
		}
		return false
	}

	job, err := s.Store.ClaimNextWithFilter(workerID, capability, acceptReuse, hasComposeWorkers, checkRemote, canClaim, matcher)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "领取任务失败: "+err.Error())
		return
	}
	if job == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	analyzer.NormalizeHighlightsCameras(job.Highlights)
	if job.Highlights != nil {
		if job.Highlights.MatchID == 0 {
			job.Highlights.MatchID = job.MatchID
		}
		if job.Highlights.Steam32ID == 0 {
			job.Highlights.Steam32ID = job.Steam32ID
		}
	}

	directive := mts.Resolve(job, nodeID, defaultProf)

	// 决策 D-06：若建单时已按复用报价（reuse_quoted=true），但 claim 时实际未命中母带（被清理或签名变化），
	// 平台承担差价，记录指标与结构化日志，照常下发 record，绝不向用户补扣。
	if job.ReuseQuoted && directive.Action == MasterActionRecord {
		if s.Metrics != nil {
			s.Metrics.IncMasterTapeEvent("quoted_reuse_missed")
		}
		s.logger().Warn("master reuse quoted at creation but missed at claim; platform absorbs cost delta (D-06)",
			"master_outcome", "quoted_reuse_missed",
			"job_id", job.ID,
			"match_id", job.MatchID,
			"steam32_id", job.Steam32ID,
			"worker_id", workerID,
			"node_id", nodeID,
			"cost_credits", job.CostCredits,
		)
	}

	if s.Workers != nil {
		s.Workers.RecordClaimWithProfile(workerID, capability, nodeID, protoVer, workerFeatures, time.Now())
	}

	analysisID := strings.TrimSpace(job.AnalysisID)
	if analysisID == "" {
		analysisID = "an_" + job.ID
	}
	leaseToken := strings.TrimSpace(job.LeaseToken)
	if leaseToken == "" {
		leaseToken = newLeaseToken()
	}
	leaseExpiresAt := time.Now().Add(defaultClaimLeaseDuration).UTC().Unix()
	if job.LeaseExpiresAt != nil && !job.LeaseExpiresAt.IsZero() {
		leaseExpiresAt = job.LeaseExpiresAt.UTC().Unix()
	}

	spec := s.resolveClaimTemplateSpec(job.TemplateID)
	hlV2 := job.Highlights.ToContractV2()
	if hlV2.MatchID == 0 {
		hlV2.MatchID = job.MatchID
	}
	if hlV2.Steam32ID == 0 {
		hlV2.Steam32ID = job.Steam32ID
	}

	payload := ClaimPayloadV2{
		ProtocolVersion:   2,
		JobID:             job.ID,
		LeaseToken:        leaseToken,
		LeaseExpiresAt:    leaseExpiresAt,
		MatchID:           job.MatchID,
		Steam32ID:         job.Steam32ID,
		AnalysisID:        analysisID,
		ReplayLocalPath:   s.Store.DemPath(job.MatchID),
		ReplayDownloadURL: fmt.Sprintf("/api/worker/jobs/%s/replay", job.ID),
		Highlights:        hlV2,
		TemplateSnapshot:  spec,
		Master:            directive,
		RenderOptions:     job.WorkerRenderOptions(),
	}
	writeJSON(w, http.StatusOK, payload)
}

func (s *Server) handleWorkerReplay(w http.ResponseWriter, r *http.Request) {
	s.touchWorker(WorkerIDFromRequest(r))

	id := r.PathValue("id")
	job, err := s.Store.Get(id)
	if err == ErrNotFound {
		writeErr(w, http.StatusNotFound, "任务不存在")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "读取任务失败: "+err.Error())
		return
	}
	path := s.Store.DemPath(job.MatchID)
	f, err := os.Open(path)
	if err != nil {
		writeErr(w, http.StatusNotFound, "回放文件不存在")
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "读取回放文件失败")
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%d.dem"`, job.MatchID))
	http.ServeContent(w, r, fmt.Sprintf("%d.dem", job.MatchID), st.ModTime(), f)
}

func (s *Server) handleHeartbeat(w http.ResponseWriter, r *http.Request) {
	workerID := WorkerIDFromRequest(r)
	s.touchWorker(workerID)

	var req struct {
		Stage        string `json:"stage"`
		Progress     int    `json:"progress"`
		Message      string `json:"message"`
		MasterReused *bool  `json:"master_reused,omitempty"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	id := r.PathValue("id")
	if err := s.Store.UpdateWorkerWithMeta(id, workerID, req.Stage, req.Progress, req.Message, req.MasterReused); err != nil {
		switch {
		case errors.Is(err, ErrNotFound):
			writeErr(w, http.StatusNotFound, "任务不存在")
		case errors.Is(err, ErrWorkerMismatch):
			writeErr(w, http.StatusConflict, "任务已被其他 worker 接管，拒绝更新心跳")
		case errors.Is(err, ErrNotRendering):
			writeErr(w, http.StatusConflict, "任务已结束（done/failed），不再接受心跳")
		default:
			writeErr(w, http.StatusInternalServerError, "更新进度失败: "+err.Error())
		}
		return
	}
	if req.Message != "" {
		s.logger().Info("worker heartbeat", "job_id", id, "worker_id", workerID, "stage", req.Stage, "progress", req.Progress, "message", req.Message)
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// formFieldSlack 是 multipart 里普通字段（status/reason）预留的字节数。
const formFieldSlack = 64 << 10

// maxFormField 单个普通表单字段的长度上限。
const maxFormField = 4 << 10

// readField 读取一个普通表单字段（超长截断后 TrimSpace）。
func readField(r io.Reader) string {
	b, _ := io.ReadAll(io.LimitReader(r, maxFormField))
	return strings.TrimSpace(string(b))
}

// writeUploadLimit 把上传流写到 out，返回实际字节数（最多读到 maxBytes+1）。
func writeUploadLimit(r io.Reader, out *os.File, maxBytes int64) (int64, error) {
	n, err := io.Copy(out, io.LimitReader(r, maxBytes+1))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return n, err
}

func isBodyTooLargeErr(err error) bool {
	if err == nil {
		return false
	}
	var maxErr *http.MaxBytesError
	return errors.As(err, &maxErr) || strings.Contains(err.Error(), "request body too large")
}

// writeFinishErr 把状态机错误映射成 HTTP 状态码。
func writeFinishErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrNotFound):
		writeErr(w, http.StatusNotFound, "任务不存在")
	case errors.Is(err, ErrWorkerMismatch):
		writeErr(w, http.StatusConflict, "任务已被其他 worker 接管，拒绝改写结果")
	case errors.Is(err, ErrNotRendering):
		writeErr(w, http.StatusConflict, "任务不在 rendering 状态，拒绝改写结果")
	default:
		writeErr(w, http.StatusInternalServerError, "更新任务失败: "+err.Error())
	}
}

func (s *Server) putFileToStorage(ctx context.Context, key, filePath string, size int64, contentType string) error {
	f, err := os.Open(filePath)
	if err != nil {
		return err
	}
	defer f.Close()
	if size <= 0 {
		if st, serr := f.Stat(); serr == nil {
			size = st.Size()
		}
	}
	return s.Storage.Put(ctx, key, f, size, contentType)
}

func (s *Server) deleteS3BestEffort(keys ...string) {
	if !s.isS3Mode() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, key := range keys {
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		if err := s.Storage.Delete(ctx, key); err != nil {
			s.logger().Warn("failed to delete s3 object", "key", key, "error", err)
		}
	}
}

// handleResult 接收 worker 的成片/封面/失败上报。
//
// 用 MultipartReader 流式解析：成片与封面边收边写临时文件，不经过 os.TempDir()。
// 运行镜像 FROM scratch 没有 /tmp，ParseMultipartForm 会把超过 32 MiB 的上传直接判 400。
// 失败上报（无成片附件）同时兼容 application/x-www-form-urlencoded，避免缺少 video 时被 400 卡死任务。
func (s *Server) handleResult(w http.ResponseWriter, r *http.Request) {
	workerID := WorkerIDFromRequest(r)
	s.touchWorker(workerID)

	id := r.PathValue("id")
	job, err := s.Store.Get(id)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			writeErr(w, http.StatusNotFound, "任务不存在")
			return
		}
		writeErr(w, http.StatusInternalServerError, "读取任务失败: "+err.Error())
		return
	}

	maxResultBody := int64(maxVideoUpload + maxPosterUpload + maxCoverUpload + formFieldSlack)
	// 入口先挡一次：已终态/未领取或归属不匹配的任务一律 409，且完全不碰磁盘。
	// 必须先把（有上限的）请求体读完再回 409：否则 worker 还在上传 30+ MiB 成片时
	// 服务端就关闭连接，TCP 以 RST 结束，worker 侧看到的是连接重置而不是明确的状态码。
	if job.Status != StatusRendering {
		r.Body = http.MaxBytesReader(w, r.Body, maxResultBody)
		_, _ = io.Copy(io.Discard, r.Body)
		writeErr(w, http.StatusConflict, "任务不在 rendering 状态，拒绝改写结果")
		return
	}
	if job.WorkerID != "" && job.WorkerID != workerID {
		r.Body = http.MaxBytesReader(w, r.Body, maxResultBody)
		_, _ = io.Copy(io.Discard, r.Body)
		writeErr(w, http.StatusConflict, "任务已被其他 worker 接管，拒绝改写结果")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxResultBody)

	mediaType, _, mtErr := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mtErr != nil {
		mediaType = ""
	}
	if mediaType == "application/x-www-form-urlencoded" {
		s.handleResultForm(w, r, id, workerID)
		return
	}
	if mediaType != "multipart/form-data" {
		_, _ = io.Copy(io.Discard, r.Body)
		writeErr(w, http.StatusBadRequest, "Content-Type 必须是 multipart/form-data 或 application/x-www-form-urlencoded")
		return
	}

	mr, err := r.MultipartReader()
	if err != nil {
		writeErr(w, http.StatusBadRequest, "解析 multipart 失败: "+err.Error())
		return
	}

	dest := s.Store.VideoPath(id)
	// 用独立临时文件：并发上报不会互相覆盖，也不会波及已完成任务的 dest。
	tmpFile, err := os.CreateTemp(s.Store.OutputDir(), id+".*.part")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "创建临时文件失败: "+err.Error())
		return
	}
	tmp := tmpFile.Name()
	defer func() {
		_ = tmpFile.Close() // 已被 writeUploadLimit 关闭时为 no-op
		_ = os.Remove(tmp)  // 已 rename 时是 no-op；提前失败/409/S3 无本地副本时清掉本次临时文件
	}()

	var (
		posterTmpFile *os.File
		posterTmpPath string
		coverTmpFile  *os.File
		coverTmpPath  string
	)
	defer func() {
		if posterTmpFile != nil {
			_ = posterTmpFile.Close()
		}
		if posterTmpPath != "" {
			_ = os.Remove(posterTmpPath)
		}
		if coverTmpFile != nil {
			_ = coverTmpFile.Close()
		}
		if coverTmpPath != "" {
			_ = os.Remove(coverTmpPath)
		}
	}()

	var (
		status, reason string
		masterReused   *bool
		written        int64
		posterWritten  int64
		coverWritten   int64
		hasVideo       bool
		hasPoster      bool
		hasCover       bool
	)
	for {
		part, perr := mr.NextPart()
		if perr == io.EOF {
			break
		}
		if perr != nil {
			if isBodyTooLargeErr(perr) {
				writeErr(w, http.StatusRequestEntityTooLarge, "上传内容超过大小上限")
				return
			}
			writeErr(w, http.StatusBadRequest, "解析 multipart 失败: "+perr.Error())
			return
		}
		switch part.FormName() {
		case "status":
			status = readField(part)
		case "reason":
			reason = readField(part)
		case "master_reused":
			rawMR := strings.ToLower(readField(part))
			if rawMR == "1" || rawMR == "true" {
				v := true
				masterReused = &v
			} else if rawMR == "0" || rawMR == "false" {
				v := false
				masterReused = &v
			}
		case "video":
			if hasVideo {
				part.Close()
				writeErr(w, http.StatusBadRequest, "只能上传一个 video 文件")
				return
			}
			hasVideo = true
			n, werr := writeUploadLimit(part, tmpFile, maxVideoUpload)
			if werr != nil {
				part.Close()
				if isBodyTooLargeErr(werr) {
					writeErr(w, http.StatusRequestEntityTooLarge, "成片超过 256 MiB 上限")
					return
				}
				writeErr(w, http.StatusInternalServerError, "写入成片失败: "+werr.Error())
				return
			}
			if n > maxVideoUpload {
				part.Close()
				writeErr(w, http.StatusRequestEntityTooLarge, "成片超过 256 MiB 上限")
				return
			}
			written = n
		case "poster":
			if hasPoster {
				part.Close()
				writeErr(w, http.StatusBadRequest, "只能上传一个 poster 文件")
				return
			}
			hasPoster = true
			var perr2 error
			posterTmpFile, perr2 = os.CreateTemp(s.Store.OutputDir(), id+".*.poster.part")
			if perr2 != nil {
				part.Close()
				writeErr(w, http.StatusInternalServerError, "创建封面临时文件失败: "+perr2.Error())
				return
			}
			posterTmpPath = posterTmpFile.Name()
			n, werr := writeUploadLimit(part, posterTmpFile, maxPosterUpload)
			if werr != nil {
				part.Close()
				if isBodyTooLargeErr(werr) {
					writeErr(w, http.StatusRequestEntityTooLarge, "封面图超过 4 MiB 上限")
					return
				}
				writeErr(w, http.StatusInternalServerError, "写入封面失败: "+werr.Error())
				return
			}
			if n > maxPosterUpload {
				part.Close()
				writeErr(w, http.StatusRequestEntityTooLarge, "封面图超过 4 MiB 上限")
				return
			}
			posterWritten = n
		case "cover":
			if hasCover {
				part.Close()
				writeErr(w, http.StatusBadRequest, "只能上传一个 cover 文件")
				return
			}
			hasCover = true
			var cerr2 error
			coverTmpFile, cerr2 = os.CreateTemp(s.Store.OutputDir(), id+".*.cover.part")
			if cerr2 != nil {
				part.Close()
				writeErr(w, http.StatusInternalServerError, "创建电竞封面临时文件失败: "+cerr2.Error())
				return
			}
			coverTmpPath = coverTmpFile.Name()
			n, werr := writeUploadLimit(part, coverTmpFile, maxCoverUpload)
			if werr != nil {
				part.Close()
				if isBodyTooLargeErr(werr) {
					writeErr(w, http.StatusRequestEntityTooLarge, "电竞封面图超过 4 MiB 上限")
					return
				}
				writeErr(w, http.StatusInternalServerError, "写入电竞封面失败: "+werr.Error())
				return
			}
			if n > maxCoverUpload {
				part.Close()
				writeErr(w, http.StatusRequestEntityTooLarge, "电竞封面图超过 4 MiB 上限")
				return
			}
			coverWritten = n
		default:
			_, _ = io.Copy(io.Discard, io.LimitReader(part, maxFormField))
		}
		part.Close()
	}

	switch status {
	case StatusFailed:
		if reason == "" {
			reason = "渲染失败（worker 未提供原因）"
		}
		s.finishMu.Lock()
		err := s.Store.FinishWithMedia(id, workerID, StatusFailed, reason, "", "")
		s.finishMu.Unlock()
		if err != nil {
			writeFinishErr(w, err)
			return
		}
		s.recordRenderFailure(r.Context(), id, reason)
		s.emitJobTerminal(id, StatusFailed, reason)
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	case StatusDone:
		if written == 0 {
			writeErr(w, http.StatusBadRequest, "缺少 video 文件或成片为空")
			return
		}

		if s.isS3Mode() {
			// 禁止跨 S3 网络上传持有 finishMu：先刷新租约并校验归属，防止上传大文件期间被 Reaper 误判超时。
			if uerr := s.Store.UpdateWorkerWithID(id, workerID, "storing", 98); uerr != nil {
				writeFinishErr(w, uerr)
				return
			}
			cur, gerr := s.Store.Get(id)
			if gerr != nil {
				writeFinishErr(w, gerr)
				return
			}
			if cur.Status != StatusRendering {
				writeErr(w, http.StatusConflict, "任务不在 rendering 状态，拒绝改写结果")
				return
			}
			if cur.WorkerID != "" && cur.WorkerID != workerID {
				writeErr(w, http.StatusConflict, "任务已被其他 worker 接管，拒绝改写结果")
				return
			}

			// 按重试轮次隔离 S3 对象键，迟到的旧尝试绝不会覆写新重试生成的对象。
			videoKey := fmt.Sprintf("outputs/%s-r%d.mp4", id, cur.RetryCount)
			var posterKey string
			if posterWritten > 0 {
				posterKey = fmt.Sprintf("outputs/%s-r%d.jpg", id, cur.RetryCount)
			}
			var coverKey string
			if coverWritten > 0 {
				coverKey = fmt.Sprintf("outputs/%s-r%d-cover.jpg", id, cur.RetryCount)
			}

			if uerr := s.putFileToStorage(r.Context(), videoKey, tmp, written, "video/mp4"); uerr != nil {
				writeErr(w, http.StatusInternalServerError, "上传成片到对象存储失败: "+uerr.Error())
				return
			}
			if posterKey != "" {
				if uerr := s.putFileToStorage(r.Context(), posterKey, posterTmpPath, posterWritten, "image/jpeg"); uerr != nil {
					s.deleteS3BestEffort(videoKey)
					writeErr(w, http.StatusInternalServerError, "上传封面到对象存储失败: "+uerr.Error())
					return
				}
			}
			if coverKey != "" {
				if uerr := s.putFileToStorage(r.Context(), coverKey, coverTmpPath, coverWritten, "image/jpeg"); uerr != nil {
					s.deleteS3BestEffort(videoKey, posterKey)
					writeErr(w, http.StatusInternalServerError, "上传电竞封面到对象存储失败: "+uerr.Error())
					return
				}
			}

			var keptVideo, keptPoster, keptCover bool
			posterDest := s.Store.PosterPath(id)
			coverDest := s.Store.CoverPath(id)
			s.finishMu.Lock()
			cur2, gerr2 := s.Store.Get(id)
			switch {
			case gerr2 != nil:
				s.finishMu.Unlock()
				s.deleteS3BestEffort(videoKey, posterKey, coverKey)
				writeFinishErr(w, gerr2)
				return
			case cur2.Status != StatusRendering:
				s.finishMu.Unlock()
				s.deleteS3BestEffort(videoKey, posterKey, coverKey)
				writeErr(w, http.StatusConflict, "任务不在 rendering 状态，拒绝改写结果")
				return
			case cur2.WorkerID != "" && cur2.WorkerID != workerID:
				s.finishMu.Unlock()
				s.deleteS3BestEffort(videoKey, posterKey, coverKey)
				writeErr(w, http.StatusConflict, "任务已被其他 worker 接管，拒绝改写结果")
				return
			case cur2.RetryCount != cur.RetryCount:
				s.finishMu.Unlock()
				s.deleteS3BestEffort(videoKey, posterKey, coverKey)
				writeErr(w, http.StatusConflict, "任务已进入新一轮重试，拒绝旧尝试结果")
				return
			}
			if s.StorageConfig.KeepLocalCopy {
				if rerr := os.Rename(tmp, dest); rerr != nil {
					s.finishMu.Unlock()
					s.deleteS3BestEffort(videoKey, posterKey, coverKey)
					writeErr(w, http.StatusInternalServerError, "保存本地成片副本失败: "+rerr.Error())
					return
				}
				keptVideo = true
				if posterWritten > 0 {
					if rerr := os.Rename(posterTmpPath, posterDest); rerr != nil {
						_ = os.Remove(dest)
						s.finishMu.Unlock()
						s.deleteS3BestEffort(videoKey, posterKey, coverKey)
						writeErr(w, http.StatusInternalServerError, "保存本地封面副本失败: "+rerr.Error())
						return
					}
					keptPoster = true
				}
				if coverWritten > 0 {
					if rerr := os.Rename(coverTmpPath, coverDest); rerr != nil {
						_ = os.Remove(dest)
						if keptPoster {
							_ = os.Remove(posterDest)
						}
						s.finishMu.Unlock()
						s.deleteS3BestEffort(videoKey, posterKey, coverKey)
						writeErr(w, http.StatusInternalServerError, "保存本地电竞封面副本失败: "+rerr.Error())
						return
					}
					keptCover = true
				}
			}
			ferr := s.Store.FinishWithResultMeta(id, workerID, StatusDone, "", videoKey, posterKey, coverKey, masterReused)
			s.finishMu.Unlock()
			if ferr != nil {
				if keptVideo {
					_ = os.Remove(dest)
				}
				if keptPoster {
					_ = os.Remove(posterDest)
				}
				if keptCover {
					_ = os.Remove(coverDest)
				}
				s.deleteS3BestEffort(videoKey, posterKey, coverKey)
				writeFinishErr(w, ferr)
				return
			}

			s.etaCalc().Invalidate()
			s.recordRenderSuccess()
			s.emitJobTerminal(id, StatusDone, "")
			doneJob := &Job{ID: id, Status: StatusDone, VideoKey: videoKey, PosterKey: posterKey, CoverKey: coverKey}
			s.decorateJobMediaURLs(doneJob, "")
			resp := map[string]any{
				"ok":        true,
				"video_url": doneJob.VideoURL,
			}
			if doneJob.PosterURL != "" {
				resp["poster_url"] = doneJob.PosterURL
			}
			if doneJob.CoverURL != "" {
				resp["cover_url"] = doneJob.CoverURL
			}
			writeJSON(w, http.StatusOK, resp)
			return
		}

		// local 模式：复核状态与归属 → 本地 rename → 落库，全程持 finishMu。
		// 迟到的 done 上报在这里被 409 拒绝，既不会覆盖已有成片/封面，也不会删除它。
		videoKey := fmt.Sprintf("outputs/%s.mp4", id)
		var posterKey string
		if posterWritten > 0 {
			posterKey = fmt.Sprintf("outputs/%s.jpg", id)
		}
		var coverKey string
		if coverWritten > 0 {
			coverKey = fmt.Sprintf("outputs/%s-cover.jpg", id)
		}
		posterDest := s.Store.PosterPath(id)
		coverDest := s.Store.CoverPath(id)

		s.finishMu.Lock()
		cur, gerr := s.Store.Get(id)
		switch {
		case gerr != nil:
			s.finishMu.Unlock()
			writeFinishErr(w, gerr)
			return
		case cur.Status != StatusRendering:
			s.finishMu.Unlock()
			writeErr(w, http.StatusConflict, "任务不在 rendering 状态，拒绝改写结果")
			return
		case cur.WorkerID != "" && cur.WorkerID != workerID:
			s.finishMu.Unlock()
			writeErr(w, http.StatusConflict, "任务已被其他 worker 接管，拒绝改写结果")
			return
		}
		if rerr := os.Rename(tmp, dest); rerr != nil {
			s.finishMu.Unlock()
			writeErr(w, http.StatusInternalServerError, "保存成片失败: "+rerr.Error())
			return
		}
		if posterWritten > 0 {
			if rerr := os.Rename(posterTmpPath, posterDest); rerr != nil {
				_ = os.Remove(dest)
				s.finishMu.Unlock()
				writeErr(w, http.StatusInternalServerError, "保存封面失败: "+rerr.Error())
				return
			}
		}
		if coverWritten > 0 {
			if rerr := os.Rename(coverTmpPath, coverDest); rerr != nil {
				_ = os.Remove(dest)
				if posterWritten > 0 {
					_ = os.Remove(posterDest)
				}
				s.finishMu.Unlock()
				writeErr(w, http.StatusInternalServerError, "保存电竞封面失败: "+rerr.Error())
				return
			}
		}
		ferr := s.Store.FinishWithResultMeta(id, workerID, StatusDone, "", videoKey, posterKey, coverKey, masterReused)
		s.finishMu.Unlock()
		if ferr != nil {
			// 持锁期间已完成状态复核，dest/posterDest/coverDest 一定是本次 rename 出来的，删掉不涉及已发布产物。
			_ = os.Remove(dest)
			if posterWritten > 0 {
				_ = os.Remove(posterDest)
			}
			if coverWritten > 0 {
				_ = os.Remove(coverDest)
			}
			writeFinishErr(w, ferr)
			return
		}
		s.etaCalc().Invalidate()
		s.recordRenderSuccess()
		s.emitJobTerminal(id, StatusDone, "")
		resp := map[string]any{
			"ok":        true,
			"video_url": fmt.Sprintf("/api/jobs/%s/video", id),
		}
		if posterKey != "" {
			resp["poster_url"] = fmt.Sprintf("/api/jobs/%s/poster", id)
		}
		if coverKey != "" {
			resp["cover_url"] = fmt.Sprintf("/api/jobs/%s/cover", id)
		}
		writeJSON(w, http.StatusOK, resp)
	default:
		writeErr(w, http.StatusBadRequest, `status 必须是 "done" 或 "failed"`)
	}
}

// handleResultForm 处理 application/x-www-form-urlencoded 上报：
// 只承载无视频附件的失败上报（status=failed + reason），done 仍强制走 multipart 携带 video。
func (s *Server) handleResultForm(w http.ResponseWriter, r *http.Request, id, workerID string) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, formFieldSlack))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "读取请求体失败: "+err.Error())
		return
	}
	vals, err := url.ParseQuery(string(raw))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "解析表单失败: "+err.Error())
		return
	}
	status := strings.TrimSpace(vals.Get("status"))
	reason := strings.TrimSpace(vals.Get("reason"))
	switch status {
	case StatusFailed:
		if reason == "" {
			reason = "渲染失败（worker 未提供原因）"
		}
		s.finishMu.Lock()
		err := s.Store.FinishWithMedia(id, workerID, StatusFailed, reason, "", "")
		s.finishMu.Unlock()
		if err != nil {
			writeFinishErr(w, err)
			return
		}
		s.recordRenderFailure(r.Context(), id, reason)
		s.emitJobTerminal(id, StatusFailed, reason)
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	case StatusDone:
		writeErr(w, http.StatusBadRequest, "status=done 必须使用 multipart/form-data 并携带 video 文件")
	default:
		writeErr(w, http.StatusBadRequest, `status 必须是 "done" 或 "failed"`)
	}
}

// analyze 是后台任务：拉回放 → 解析高光 → 落库。串行执行，避免并发解析打满内存。
func (s *Server) analyze(jobID string, matchID, steam32ID int64, opts *RenderOptions) {
	s.analyzeWithForce(jobID, matchID, steam32ID, opts, false)
}

func mapFetchProgressToAnalyzePct(stage string, subPct int) int {
	p := clampPct(subPct)
	switch stage {
	case replay.StageSyncingMeta:
		return 3 + p*7/100 // 3..10
	case replay.StageDownloading:
		return 10 + p*25/100 // 10..35
	case replay.StageDecompressing:
		return 35 + p*8/100 // 35..43
	default:
		return 5 + p*35/100
	}
}

func (s *Server) analyzeWithForce(jobID string, matchID, steam32ID int64, opts *RenderOptions, force bool) {
	fail := func(msg string) {
		s.logger().Warn("job analyze failed", "job_id", jobID, "reason", msg)
		if err := s.Store.SetError(jobID, msg); err != nil {
			if !errors.Is(err, ErrNotAnalyzing) {
				s.logger().Warn("job set error failed", "job_id", jobID, "error", err)
			}
			return
		}
		s.emitJobTerminal(jobID, StatusFailed, msg)
	}

	var (
		h                *analyzer.Highlights
		demPath          string
		analysisID       string
		analyzerVersion  string
		usedPreviewCache bool
	)

	// 1. 快照直通加速（D-05）：无需竞争 downloadSlots / analyzeSlots，毫秒级直达 ready_to_render。
	//    优先级：活跃母带快照（隔离引擎升级，且即使 .dem 已过期仍可换模板零重录） > 有效预览缓存 > 最新分析记录。
	if !force && (opts == nil || len(opts.CustomClips) == 0) {
		if mh, mAnalysisID, mVer, ok := s.MasterTapes().FindReusableSnapshot(matchID, steam32ID); ok && mh != nil {
			h = mh
			demPath = s.Store.DemPath(matchID)
			analysisID = mAnalysisID
			analyzerVersion = mVer
			if analysisID == "" {
				if an, aerr := s.Store.EnsureAnalysisForSnapshot(matchID, steam32ID, mh, AnalysisSourceMaster, mVer, demPath, time.Now()); aerr == nil && an != nil {
					analysisID = an.ID
					if analyzerVersion == "" {
						analyzerVersion = an.AnalyzerVersion
					}
					_ = s.Store.BackfillMasterTapeAnalysisID(matchID, steam32ID, an.ClipsSignature, an.ID)
				}
			}
			usedPreviewCache = true
		} else if prev, perr := s.Store.GetValidPreview(matchID, steam32ID, time.Now()); perr == nil && prev != nil && prev.Highlights != nil {
			candDem := prev.ReplayPath
			if candDem == "" {
				candDem = s.Store.DemPath(matchID)
			}
			if ok, _ := replay.IsCompleteDem(candDem); ok || s.HasMasterTape(matchID, steam32ID) {
				h = prev.Highlights
				demPath = candDem
				analysisID = prev.AnalysisID
				analyzerVersion = prev.AnalyzerVersion
				usedPreviewCache = true
			}
		} else if latest, lerr := s.Store.LatestAnalysis(matchID, steam32ID, time.Now()); lerr == nil && latest != nil && latest.Highlights != nil {
			candDem := latest.ReplayPath
			if candDem == "" {
				candDem = s.Store.DemPath(matchID)
			}
			if ok, _ := replay.IsCompleteDem(candDem); ok || s.HasMasterTape(matchID, steam32ID) {
				h = latest.Highlights
				demPath = candDem
				analysisID = latest.ID
				analyzerVersion = latest.AnalyzerVersion
				usedPreviewCache = true
			}
		}
	}

	var customClips []analyzer.CustomClipInput
	if opts != nil && len(opts.CustomClips) > 0 {
		customClips = toAnalyzerCustomClips(opts.CustomClips)
	}

	if !usedPreviewCache {
		if err := s.Store.SetStageWithDetail(jobID, "fetching_replay", 3, "准备拉取官方回放"); errors.Is(err, ErrNotAnalyzing) {
			s.logger().Warn("job left analyzing state before fetch", "job_id", jobID)
			return
		}
		// 2. 下载与解压走独立 downloadSlots（3 并发 + 同局去重），不阻塞内存密集型的回放解析槽。
		replayURL, fetchedPath, size, err := s.fetchReplayDedup(matchID, func(stage string, subPct int, detail string) {
			_ = s.Store.SetStageWithDetail(jobID, stage, mapFetchProgressToAnalyzePct(stage, subPct), detail)
		})
		if err != nil {
			fail("拉取回放失败: " + err.Error())
			return
		}
		demPath = fetchedPath
		s.logger().Info("job replay ready", "job_id", jobID, "dem_path", demPath, "size", replay.HumanSize(size))

		// 3. 若解析槽正忙，先显式更新为 analyze_queued 让前端准确告知用户正在排队解析。
		if len(s.analyzeSlots) >= cap(s.analyzeSlots) {
			_ = s.Store.SetStageWithDetail(jobID, "analyze_queued", 43, "回放已下载就绪，排队等待解析战斗日志")
		}
		s.analyzeSlots <- struct{}{}
		parsed, parseErr := func() (*analyzer.Highlights, error) {
			defer func() { <-s.analyzeSlots }()
			if err := s.Store.SetStageWithDetail(jobID, analyzer.StageParsing, 45, "正在解析整场战斗日志"); errors.Is(err, ErrNotAnalyzing) {
				s.logger().Warn("job left analyzing state before parse", "job_id", jobID)
				return nil, ErrNotAnalyzing
			}
			parseFn := s.parseFile
			if parseFn == nil {
				parseFn = analyzer.ParseFile
			}
			return parseFn(demPath, analyzer.Options{
				MatchID:     matchID,
				Steam32ID:   steam32ID,
				ReplayURL:   replayURL,
				CustomClips: customClips,
				Progress: func(stage string, pct int) {
					detail := ""
					switch stage {
					case analyzer.StageOpening:
						detail = "正在打开回放文件"
					case analyzer.StageParsing:
						detail = fmt.Sprintf("正在逐帧解析战斗日志（%d%%）", pct)
					case analyzer.StageDetecting:
						detail = "正在筛选高光时刻并生成镜头计划"
					}
					_ = s.Store.SetStageWithDetail(jobID, stage, 45+pct*50/100, detail)
				},
			})
		}()
		if errors.Is(parseErr, ErrNotAnalyzing) {
			return
		}
		if parseErr != nil {
			fail("解析回放失败: " + parseErr.Error())
			return
		}
		h = parsed
	}

	if h == nil {
		fail("解析回放失败: 解析结果为空")
		return
	}
	analyzer.NormalizeHighlightsCameras(h)
	// 无论是否命中预览缓存，均必须强制校验 len(h.Clips) == 0，绝不把 0 片段推进 ready_to_render。
	if len(h.Clips) == 0 {
		if len(customClips) > 0 {
			fail(fmt.Sprintf("比赛 %d 的自定义片段均无效，未生成可渲染片段", matchID))
		} else {
			fail(fmt.Sprintf("玩家 %d 在比赛 %d 中没有识别到三杀/四杀/暴走/抢盾高光", steam32ID, matchID))
		}
		return
	}
	if analysisID == "" {
		src := AnalysisSourceJob
		if len(customClips) > 0 {
			src = AnalysisSourceCustom
		}
		if an, aerr := s.Store.CreateAnalysis(Analysis{
			MatchID:          matchID,
			Steam32ID:        steam32ID,
			Source:           src,
			AnalyzerVersion:  analyzerVersion,
			Highlights:       h,
			MatchDurationSec: h.MatchDurationSec,
			ReplayPath:       demPath,
		}); aerr == nil && an != nil {
			analysisID = an.ID
			analyzerVersion = an.AnalyzerVersion
		}
	}
	if err := s.Store.SetReadyToRenderWithAnalysis(jobID, h, demPath, analysisID, analyzerVersion); err != nil {
		if errors.Is(err, ErrNotAnalyzing) {
			s.logger().Warn("job left analyzing state before SetReadyToRender, skipping overwrite", "job_id", jobID)
			return
		}
		fail("保存高光失败: " + err.Error())
		return
	}
	s.logger().Info("job ready_to_render", "job_id", jobID, "clips", len(h.Clips), "hero", h.HeroName, "slot", h.PlayerSlot)
}

// OnJobTerminalFailed 供后台 Reaper 在释放 finishMu 后回调超时终态失败任务。
func (s *Server) OnJobTerminalFailed(jobID string) {
	if s == nil || strings.TrimSpace(jobID) == "" {
		return
	}
	var reason string
	if s.Store != nil {
		if job, err := s.Store.Get(jobID); err == nil && job != nil {
			reason = job.Error
		}
	}
	s.emitJobTerminal(jobID, StatusFailed, reason)
}

// emitJobTerminal 严格在 SQLite 事务提交且 finishMu 解锁后触发：
// 1. 非阻塞派发微信订阅消息推送（done / failed）；
// 2. 在 status == done 时写入服务端权威 job_done 漏斗事件（继承 job_submit 来源）。
func (s *Server) emitJobTerminal(jobID, status, errMsg string) {
	if s == nil || (s.NotifyDispatcher == nil && s.AnalyticsStore == nil && s.Metrics == nil) {
		return
	}
	var job *Job
	if s.Store != nil {
		if j, err := s.Store.Get(jobID); err == nil {
			job = j
		} else {
			s.logger().Warn("emitJobTerminal load job failed", "job_id", jobID, "status", status, "error", err)
		}
	}

	if s.Metrics != nil {
		tplID := ""
		reused := false
		reason := strings.TrimSpace(errMsg)
		if job != nil {
			tplID = job.TemplateID
			reused = job.MasterReused
			if reason == "" {
				reason = strings.TrimSpace(job.Error)
			}
			if status == StatusDone {
				if job.ReadyAt != nil && !job.CreatedAt.IsZero() && job.ReadyAt.After(job.CreatedAt) {
					s.Metrics.ObserveStageDuration("analyze", job.ReadyAt.Sub(job.CreatedAt).Seconds())
				}
				if job.RenderStartedAt != nil && job.ReadyAt != nil && job.RenderStartedAt.After(*job.ReadyAt) {
					s.Metrics.ObserveStageDuration("queue_wait", job.RenderStartedAt.Sub(*job.ReadyAt).Seconds())
				}
				if job.FinishedAt != nil && job.RenderStartedAt != nil && job.FinishedAt.After(*job.RenderStartedAt) {
					stage := "render_cold"
					if reused {
						stage = "render_reuse"
					}
					s.Metrics.ObserveStageDuration(stage, job.FinishedAt.Sub(*job.RenderStartedAt).Seconds())
				}
				if reused {
					s.Metrics.IncMasterTapeEvent("hit")
				} else {
					s.Metrics.IncMasterTapeEvent("miss")
				}
			}
		}
		s.Metrics.IncJobFinished(status, tplID, reused)
		if status == StatusFailed {
			s.Metrics.IncJobFailure(reason)
		}
	}

	if s.NotifyDispatcher != nil {
		reason := strings.TrimSpace(errMsg)
		if reason == "" && job != nil {
			reason = strings.TrimSpace(job.Error)
		}
		ev := notify.JobTerminalEvent{
			JobID:       jobID,
			Status:      status,
			Reason:      reason,
			CompletedAt: time.Now().UTC(),
		}
		if job != nil {
			ev.MatchID = job.MatchID
			ev.TemplateID = job.TemplateID
			ev.ShareToken = job.ShareToken
			ev.HeroCN, ev.KDA = extractJobNotifySummary(job)
		}
		s.NotifyDispatcher.DispatchJobTerminal(ev)
	}

	if s.AnalyticsStore != nil && status == StatusDone {
		src, serr := s.AnalyticsStore.JobSubmitSource(jobID)
		if serr != nil || strings.TrimSpace(src) == "" {
			src = analytics.SourceWeb
		}
		var userID, sessionKey, templateID string
		if job != nil {
			userID, sessionKey = splitAnalyticsActor(job.UserID)
			templateID = job.TemplateID
		}
		if err := s.AnalyticsStore.RecordServerEvent(analytics.Event{
			EventName:  analytics.EventJobDone,
			UserID:     userID,
			SessionKey: sessionKey,
			Source:     src,
			TemplateID: templateID,
			JobID:      jobID,
		}); err != nil {
			s.logger().Warn("record job_done analytics event failed", "job_id", jobID, "error", err)
		}
	}
}

func (s *Server) recordJobSubmitEvent(r *http.Request, job *Job) {
	if s == nil || s.AnalyticsStore == nil || job == nil {
		return
	}
	userID, sessionKey := splitAnalyticsActor(job.UserID)
	if userID == "" && sessionKey == "" && r != nil {
		id := auth.IdentityFromContext(r.Context())
		if id.Authenticated && id.User != nil && strings.TrimSpace(id.User.ID) != "" {
			userID = strings.TrimSpace(id.User.ID)
		} else if gid := strings.TrimSpace(id.GuestID); gid != "" {
			sessionKey = "guest:" + gid
		}
	}
	meta := map[string]any{
		"match_id":     job.MatchID,
		"cost_credits": job.CostCredits,
	}
	if job.BatchID != "" {
		meta["batch_id"] = job.BatchID
	}
	if err := s.AnalyticsStore.RecordServerEvent(analytics.Event{
		EventName:  analytics.EventJobSubmit,
		UserID:     userID,
		SessionKey: sessionKey,
		Source:     resolveAnalyticsSource(r),
		TemplateID: job.TemplateID,
		JobID:      job.ID,
		Meta:       meta,
	}); err != nil {
		s.logger().Warn("record job_submit analytics event failed", "job_id", job.ID, "error", err)
	}
}

// markWatchRendered 在任务建单成功后将同 match_id 的未读赛后监测提醒自动标记为 rendered。
// AUTH_ENABLED=0 且未登录时回落 watcher.DefaultLocalOwnerID。
func (s *Server) markWatchRendered(r *http.Request, matchID int64) {
	if s == nil || s.WatcherStore == nil || matchID <= 0 {
		return
	}
	ownerID := ""
	if r != nil {
		id := auth.IdentityFromContext(r.Context())
		if id.Authenticated && id.User != nil && strings.TrimSpace(id.User.ID) != "" {
			ownerID = strings.TrimSpace(id.User.ID)
		}
	}
	if ownerID == "" && !s.AuthEnabled {
		ownerID = watcher.DefaultLocalOwnerID
	}
	if ownerID == "" {
		return
	}
	if err := s.WatcherStore.MarkRenderedByMatch(ownerID, matchID); err != nil {
		s.logger().Warn("mark watch alert rendered failed", "owner_id", ownerID, "match_id", matchID, "error", err)
	}
}

type serverCreatorJobLookup struct {
	srv *Server
}

// NewCreatorJobLookup 返回与 Server 鉴权/媒体 URL/模板参数一致的 creator.JobLookup 适配器，
// 供 cmd/server 与端到端集成测试共享。
func (s *Server) NewCreatorJobLookup() creator.JobLookup {
	return serverCreatorJobLookup{srv: s}
}

func (a serverCreatorJobLookup) GetJobForRead(r *http.Request, jobID string) (*creator.JobSnapshot, error) {
	if a.srv == nil || a.srv.Store == nil {
		return nil, creator.ErrJobNotFound
	}
	job, err := a.srv.Store.Get(jobID)
	if errors.Is(err, ErrNotFound) {
		return nil, creator.ErrJobNotFound
	}
	if err != nil {
		return nil, err
	}
	allowed, isShareVisitor, shareTok := a.srv.authorizeJobRead(r, job)
	if !allowed {
		return nil, creator.ErrJobForbidden
	}
	return a.srv.buildCreatorJobSnapshot(r, job, isShareVisitor, shareTok), nil
}

func (a serverCreatorJobLookup) GetJobForOwner(r *http.Request, jobID string) (*creator.JobSnapshot, error) {
	if a.srv == nil || a.srv.Store == nil {
		return nil, creator.ErrJobNotFound
	}
	job, err := a.srv.Store.Get(jobID)
	if errors.Is(err, ErrNotFound) {
		return nil, creator.ErrJobNotFound
	}
	if err != nil {
		return nil, err
	}
	if !a.srv.authorizeJobWrite(r, job) {
		return nil, creator.ErrJobForbidden
	}
	return a.srv.buildCreatorJobSnapshot(r, job, false, ""), nil
}

func (s *Server) buildCreatorJobSnapshot(r *http.Request, job *Job, isShareVisitor bool, shareTok string) *creator.JobSnapshot {
	s.decorateJobMediaURLs(job, shareTok)

	aspect, width, height, fps := "16:9", 1920, 1080, 60
	if strings.Contains(job.TemplateID, "9x16") {
		aspect, width, height = "9:16", 1080, 1920
	}
	templates, _, _ := s.templates()
	for _, tpl := range templates {
		if tpl.ID == job.TemplateID {
			if tpl.Aspect != "" {
				aspect = tpl.Aspect
			}
			if tpl.Width > 0 {
				width = tpl.Width
			}
			if tpl.Height > 0 {
				height = tpl.Height
			}
			if tpl.FPS > 0 {
				fps = tpl.FPS
			}
			break
		}
	}

	publicBase := ResolvePublicBaseURL(r, s.PublicBaseURL, s.TrustProxyHeaders)
	shareURL := buildShareURL(job, publicBase)
	tok := shareTok
	if !isShareVisitor && tok == "" {
		tok = strings.TrimSpace(job.ShareToken)
	}
	refCode := s.resolveJobAuthorReferralCode(r, job)
	if shareURL != "" {
		var queryParts []string
		if tok != "" {
			queryParts = append(queryParts, "t="+url.QueryEscape(tok))
		}
		if refCode != "" {
			queryParts = append(queryParts, "ref="+url.QueryEscape(refCode))
		}
		if len(queryParts) > 0 {
			shareURL += "?" + strings.Join(queryParts, "&")
		}
	}

	snap := &creator.JobSnapshot{
		JobID:          job.ID,
		UserID:         job.UserID,
		IsShareVisitor: isShareVisitor,
		MatchID:        job.MatchID,
		Steam32ID:      job.Steam32ID,
		TemplateID:     job.TemplateID,
		Aspect:         aspect,
		Width:          width,
		Height:         height,
		FPS:            fps,
		Status:         job.Status,
		CoverURL:       job.CoverURL,
		PosterURL:      job.PosterURL,
		ShareURL:       shareURL,
		ClipsDir:       filepath.Join(s.Store.ClipsDir(), fmt.Sprintf("%d_%d", job.MatchID, job.Steam32ID)),
	}
	if job.RenderOptions != nil {
		snap.CustomTag = strings.TrimSpace(job.RenderOptions.CustomTag)
	}
	if h := job.Highlights; h != nil {
		snap.HeroName = h.HeroName
		snap.HeroCN = h.HeroCN
		snap.Kills = h.Kills
		snap.Deaths = h.Deaths
		snap.Assists = h.Assists
		snap.Win = h.Win
		if len(h.Clips) > 0 {
			snap.Clips = make([]creator.ClipSnapshot, 0, len(h.Clips))
			for _, c := range h.Clips {
				var kes []creator.KeyEventSnapshot
				if len(c.KeyEvents) > 0 {
					kes = make([]creator.KeyEventSnapshot, 0, len(c.KeyEvents))
					for _, ke := range c.KeyEvents {
						kes = append(kes, creator.KeyEventSnapshot{
							Sec:    ke.Sec,
							Type:   ke.Type,
							Target: ke.Target,
							Role:   ke.Role,
							Detail: ke.Detail,
							Desc:   ke.Desc,
						})
					}
				}
				snap.Clips = append(snap.Clips, creator.ClipSnapshot{
					ID:        c.ID,
					Type:      c.Type,
					Label:     c.Label,
					LabelCN:   c.LabelCN,
					Summary:   c.Summary,
					StartSec:  c.StartSec,
					EndSec:    c.EndSec,
					Score:     c.Score,
					KeyEvents: kes,
				})
			}
		}
	}
	return snap
}

func (s *Server) resolveJobAuthorReferralCode(r *http.Request, job *Job) string {
	if s == nil || job == nil {
		return ""
	}
	ownerUID := strings.TrimSpace(job.UserID)
	if ownerUID == "" || strings.HasPrefix(ownerUID, "guest:") {
		return ""
	}
	if r != nil {
		if id := auth.IdentityFromContext(r.Context()); id.Authenticated && id.User != nil && id.User.ID == ownerUID {
			if code := strings.TrimSpace(id.User.ReferralCode); code != "" {
				return code
			}
		}
	}
	if s.AuthStore != nil {
		if u, err := s.AuthStore.GetUserByID(ownerUID); err == nil && u != nil {
			return strings.TrimSpace(u.ReferralCode)
		}
	}
	return ""
}

func resolveAnalyticsSource(r *http.Request) string {
	if r == nil {
		return analytics.SourceWeb
	}
	src := strings.ToLower(strings.TrimSpace(r.Header.Get("X-DM-Source")))
	if analytics.IsValidSource(src) {
		return src
	}
	return analytics.SourceWeb
}

func splitAnalyticsActor(ownerKey string) (userID, sessionKey string) {
	owner := strings.TrimSpace(ownerKey)
	if owner == "" {
		return "", ""
	}
	if strings.HasPrefix(owner, "guest:") {
		return "", owner
	}
	return owner, ""
}

func extractJobNotifySummary(job *Job) (heroCN, kda string) {
	if job == nil || job.Highlights == nil {
		return "", ""
	}
	h := job.Highlights
	heroCN = strings.TrimSpace(h.HeroCN)
	if heroCN == "" {
		heroCN = strings.TrimSpace(h.HeroName)
	}
	if h.Kills > 0 || h.Deaths > 0 || h.Assists > 0 {
		kda = fmt.Sprintf("%d/%d/%d", h.Kills, h.Deaths, h.Assists)
	}
	return heroCN, kda
}

// toAnalyzerCustomClips 将任务选项中的自定义时间段映射为 analyzer.CustomClipInput，
// 由 analyzer.ParseFile 直接基于回放真实 gameStartTick 精确换算 StartTick/EndTick。
func toAnalyzerCustomClips(customClips []CustomClipReq) []analyzer.CustomClipInput {
	if len(customClips) == 0 {
		return nil
	}
	out := make([]analyzer.CustomClipInput, len(customClips))
	for i, cc := range customClips {
		cam := analyzer.NormalizeCameraPlan(cc.Camera)
		summary := strings.TrimSpace(cc.Summary)
		if cam == nil || cam.Mode != analyzer.ViewModePlayerView {
			summary = stripPlayerViewSummaryTag(summary)
		}
		out[i] = analyzer.CustomClipInput{
			StartSec: cc.StartSec,
			EndSec:   cc.EndSec,
			Label:    cc.Label,
			Type:     cc.Type,
			Tags:     cc.Tags,
			Camera:   cam,
			Summary:  summary,
		}
	}
	return out
}

// EnqueueCreatorAutoRender 供赛后自动监测在命中高光局且用户开启 auto_render 时自动入队。
// 安全护栏（AUTH_ENABLED=1）：严格仅消耗有效创作者月卡/体验卡的剩余配额（quota_remaining > 0），
// 绝不扣减任何付费积分；无有效订阅或配额用尽时安静跳过返回 ("", nil)。
func (s *Server) EnqueueCreatorAutoRender(ctx context.Context, userID string, matchID, steam32ID int64) (string, error) {
	if s == nil || s.Store == nil || matchID <= 0 || steam32ID <= 0 {
		return "", nil
	}
	uid := strings.TrimSpace(userID)
	_, defaultID, _ := s.templates()
	templateID := defaultID
	if templateID == "" {
		templateID = DefaultTemplateID
	}
	wmFalse := false
	opts := (&RenderOptions{
		Quality:   QualitySocial,
		Watermark: &wmFalse,
	}).Normalize()

	s.createMu.Lock()
	if s.AuthEnabled {
		if uid == "" || strings.HasPrefix(uid, "guest:") || s.BillingStore == nil {
			s.createMu.Unlock()
			return "", nil
		}
		if existing, err := s.Store.FindReusableWithOptionsByUser(uid, matchID, steam32ID, templateID, opts); err == nil && existing != nil {
			s.createMu.Unlock()
			return existing.ID, nil
		}
		sub, err := s.BillingStore.GetActiveSubscription(uid)
		if err != nil {
			s.createMu.Unlock()
			return "", err
		}
		if sub == nil || !sub.IsActive(time.Now()) || sub.QuotaRemaining <= 0 {
			s.createMu.Unlock()
			return "", nil
		}
		jobID, err := newJobID()
		if err != nil {
			s.createMu.Unlock()
			return "", err
		}
		shareToken, err := newShareToken()
		if err != nil {
			s.createMu.Unlock()
			return "", err
		}
		job, err := s.Store.CreateWithBillingTx(CreateParams{
			ID:           jobID,
			MatchID:      matchID,
			Steam32ID:    steam32ID,
			TemplateID:   templateID,
			TemplateHash: s.templateHashFor(templateID),
			Priority:     billing.PriorityCreatorSub,
			Options:      opts,
			UserID:       uid,
			CostCredits:  0,
			BillingState: BillingStateSubQuota,
			ReuseQuoted:  s.HasMasterTape(matchID, steam32ID),
			ShareToken:   shareToken,
		}, func(tx *sql.Tx) error {
			return s.BillingStore.ConsumeSubQuotaTx(tx, sub.ID)
		})
		s.createMu.Unlock()
		if err != nil {
			if errors.Is(err, billing.ErrSubQuotaExceeded) || errors.Is(err, billing.ErrSubscriptionNotFound) {
				return "", nil
			}
			return "", err
		}
		s.recordJobSubmitEvent(nil, job)
		go s.analyzeWithForce(job.ID, job.MatchID, job.Steam32ID, job.RenderOptions, false)
		return job.ID, nil
	}

	if existing, err := s.Store.FindReusableWithOptions(matchID, steam32ID, templateID, opts); err == nil && existing != nil {
		s.createMu.Unlock()
		return existing.ID, nil
	}
	job, code, msg := s.createJob(matchID, steam32ID, templateID, opts, "")
	s.createMu.Unlock()
	if code != 0 {
		return "", errors.New(msg)
	}
	s.recordJobSubmitEvent(nil, job)
	go s.analyzeWithForce(job.ID, job.MatchID, job.Steam32ID, job.RenderOptions, false)
	return job.ID, nil
}

func newJobID() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func newShareToken() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

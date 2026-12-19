package jobs

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/j9kkk/dotamoment/internal/analyzer"
	"github.com/j9kkk/dotamoment/internal/obs"
	"github.com/j9kkk/dotamoment/internal/replay"
	"github.com/j9kkk/dotamoment/internal/storage"
)

// maxVideoUpload 限制成片上传大小（256 MiB），避免单请求把磁盘打满。
const maxVideoUpload = 256 << 20

// maxPosterUpload 限制成片封面帧上传大小（4 MiB）。
const maxPosterUpload = 4 << 20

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
	// PublicBaseURL 是分享页 OG meta 使用的站点基址（为空时按请求 Host 推断）。
	PublicBaseURL string
	// Alerter 是可选的 Webhook 告警器。
	Alerter *obs.Alerter
	// Logger 是结构化日志实例（为空时回退 slog.Default()）。
	Logger *slog.Logger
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
		analyzeSlots:       make(chan struct{}, 1),
	}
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

// decorateJobMediaURLs 为已完成任务填充对外展示的 video_url / poster_url：
// local 模式与预签名 S3 模式输出控制面端点（302 跳转避免过期）；配置固定 CDN 域名时直接输出 CDN URL。
func (s *Server) decorateJobMediaURLs(job *Job) {
	if job == nil || job.Status != StatusDone {
		return
	}
	job.VideoURL = fmt.Sprintf("/api/jobs/%s/video", job.ID)
	if job.PosterKey != "" {
		job.PosterURL = fmt.Sprintf("/api/jobs/%s/poster", job.ID)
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

	mux.HandleFunc("GET /", s.handleIndex)
	mux.HandleFunc("GET /share/{id}", s.handleShare)
	mux.HandleFunc("GET /healthz", s.handleHealthz)
	mux.HandleFunc("GET /readyz", s.handleReadyz)
	mux.HandleFunc("GET /api/templates", s.handleListTemplates)
	mux.HandleFunc("GET /api/templates/{id}/sample", s.handleTemplateSample)
	mux.HandleFunc("GET /api/templates/{id}/poster", s.handleTemplatePoster)
	mux.HandleFunc("GET /api/players/{steam32_id}/recent-matches", s.handleRecentMatches)
	mux.HandleFunc("POST /api/players/{steam32_id}/refresh", s.handleRefreshPlayer)
	mux.HandleFunc("POST /api/jobs", s.handleCreateJob)
	mux.HandleFunc("GET /api/jobs", s.handleListJobs)
	mux.HandleFunc("GET /api/jobs/{id}", s.handleGetJob)
	mux.HandleFunc("DELETE /api/jobs/{id}", s.handleDeleteJob)
	mux.HandleFunc("GET /api/jobs/{id}/video", s.handleVideo)
	mux.HandleFunc("GET /api/jobs/{id}/poster", s.handlePoster)

	mux.Handle("POST /api/worker/claim", workerAuth(http.HandlerFunc(s.handleClaim)))
	mux.Handle("GET /api/worker/jobs/{id}/replay", workerAuth(http.HandlerFunc(s.handleWorkerReplay)))
	mux.Handle("POST /api/worker/jobs/{id}/heartbeat", workerAuth(http.HandlerFunc(s.handleHeartbeat)))
	mux.Handle("POST /api/worker/jobs/{id}/result", workerAuth(http.HandlerFunc(s.handleResult)))

	var h http.Handler = mux
	if s.RateLimiter != nil {
		h = s.RateLimiter.Middleware(h)
	}
	return RequestLogMiddleware(s.Logger)(h)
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

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(s.Web())
}

func (s *Server) handleShare(w http.ResponseWriter, r *http.Request) {
	htmlBytes := s.Web()
	if id := strings.TrimSpace(r.PathValue("id")); id != "" && s.Store != nil {
		if job, err := s.Store.Get(id); err == nil && job != nil {
			s.decorateJobMediaURLs(job)
			publicBase := ResolvePublicBaseURL(r, s.PublicBaseURL, s.TrustProxyHeaders)
			htmlBytes = InjectShareMeta(htmlBytes, job, publicBase, job.PosterURL)
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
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

type createJobReq struct {
	MatchID     int64           `json:"match_id"`
	Steam32ID   int64           `json:"steam32_id"`
	TemplateID  string          `json:"template_id"`
	Force       bool            `json:"force"`
	Quality     string          `json:"quality"`
	BGM         string          `json:"bgm"`
	Watermark   *bool           `json:"watermark"`
	CustomTag   string          `json:"custom_tag"`
	CustomClips []CustomClipReq `json:"custom_clips"`
}

func (s *Server) handleCreateJob(w http.ResponseWriter, r *http.Request) {
	var req createJobReq
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	if req.MatchID <= 0 || req.Steam32ID <= 0 {
		writeErr(w, http.StatusBadRequest, "match_id 与 steam32_id 都必须为正整数")
		return
	}

	opts := (&RenderOptions{
		Quality:     req.Quality,
		BGM:         req.BGM,
		Watermark:   req.Watermark,
		CustomTag:   req.CustomTag,
		CustomClips: req.CustomClips,
	}).Normalize()
	if err := opts.Validate(); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}

	templates, defaultID, loaded := s.templates()
	templateID := strings.TrimSpace(req.TemplateID)
	if templateID == "" {
		templateID = defaultID
	}
	if loaded && !hasTemplate(templates, templateID) {
		writeErr(w, http.StatusBadRequest, "不存在的模板: "+templateID)
		return
	}

	clientIP := ClientIP(r, s.TrustProxyHeaders)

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
	go s.analyze(job.ID, job.MatchID, job.Steam32ID, job.RenderOptions)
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
	job, err := s.Store.CreateWithOptionsAndIP(id, matchID, steam32ID, templateID, 0, opts, clientIP)
	if err != nil {
		return nil, http.StatusInternalServerError, "创建任务失败: " + err.Error()
	}
	return job, 0, ""
}

func (s *Server) handleListJobs(w http.ResponseWriter, r *http.Request) {
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			limit = n
		}
	}
	list, err := s.Store.List(limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "读取任务列表失败: "+err.Error())
		return
	}
	for _, job := range list {
		s.decorateJobMediaURLs(job)
	}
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
	s.decorateJobMediaURLs(job)
	writeJSON(w, http.StatusOK, job)
}

func (s *Server) handleDeleteJob(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	videoKey, posterKey, err := s.Store.DeleteReturningMedia(id)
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
		s.deleteS3BestEffort(videoKey, posterKey)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "job_id": id})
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
	if job.Status != StatusDone {
		writeErr(w, http.StatusNotFound, "成片尚未生成")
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

func (s *Server) handleClaim(w http.ResponseWriter, r *http.Request) {
	workerID := WorkerIDFromRequest(r)
	s.touchWorker(workerID)

	job, err := s.Store.ClaimNextWithWorkerID(workerID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "领取任务失败: "+err.Error())
		return
	}
	if job == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"job_id":              job.ID,
		"match_id":            job.MatchID,
		"steam32_id":          job.Steam32ID,
		"template_id":         job.TemplateID,
		"highlights":          job.Highlights,
		"replay_download_url": fmt.Sprintf("/api/worker/jobs/%s/replay", job.ID),
		"replay_local_path":   s.Store.DemPath(job.MatchID),
		"render_options":      job.WorkerRenderOptions(),
	})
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
		Stage    string `json:"stage"`
		Progress int    `json:"progress"`
		Message  string `json:"message"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	id := r.PathValue("id")
	if err := s.Store.UpdateWorkerWithID(id, workerID, req.Stage, req.Progress); err != nil {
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

	maxResultBody := int64(maxVideoUpload + maxPosterUpload + formFieldSlack)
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
	)
	defer func() {
		if posterTmpFile != nil {
			_ = posterTmpFile.Close()
		}
		if posterTmpPath != "" {
			_ = os.Remove(posterTmpPath)
		}
	}()

	var (
		status, reason string
		written        int64
		posterWritten  int64
		hasVideo       bool
		hasPoster      bool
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

			var keptVideo, keptPoster bool
			posterDest := s.Store.PosterPath(id)
			s.finishMu.Lock()
			cur2, gerr2 := s.Store.Get(id)
			switch {
			case gerr2 != nil:
				s.finishMu.Unlock()
				s.deleteS3BestEffort(videoKey, posterKey)
				writeFinishErr(w, gerr2)
				return
			case cur2.Status != StatusRendering:
				s.finishMu.Unlock()
				s.deleteS3BestEffort(videoKey, posterKey)
				writeErr(w, http.StatusConflict, "任务不在 rendering 状态，拒绝改写结果")
				return
			case cur2.WorkerID != "" && cur2.WorkerID != workerID:
				s.finishMu.Unlock()
				s.deleteS3BestEffort(videoKey, posterKey)
				writeErr(w, http.StatusConflict, "任务已被其他 worker 接管，拒绝改写结果")
				return
			case cur2.RetryCount != cur.RetryCount:
				s.finishMu.Unlock()
				s.deleteS3BestEffort(videoKey, posterKey)
				writeErr(w, http.StatusConflict, "任务已进入新一轮重试，拒绝旧尝试结果")
				return
			}
			if s.StorageConfig.KeepLocalCopy {
				if rerr := os.Rename(tmp, dest); rerr != nil {
					s.finishMu.Unlock()
					s.deleteS3BestEffort(videoKey, posterKey)
					writeErr(w, http.StatusInternalServerError, "保存本地成片副本失败: "+rerr.Error())
					return
				}
				keptVideo = true
				if posterWritten > 0 {
					if rerr := os.Rename(posterTmpPath, posterDest); rerr != nil {
						_ = os.Remove(dest)
						s.finishMu.Unlock()
						s.deleteS3BestEffort(videoKey, posterKey)
						writeErr(w, http.StatusInternalServerError, "保存本地封面副本失败: "+rerr.Error())
						return
					}
					keptPoster = true
				}
			}
			ferr := s.Store.FinishWithMedia(id, workerID, StatusDone, "", videoKey, posterKey)
			s.finishMu.Unlock()
			if ferr != nil {
				if keptVideo {
					_ = os.Remove(dest)
				}
				if keptPoster {
					_ = os.Remove(posterDest)
				}
				s.deleteS3BestEffort(videoKey, posterKey)
				writeFinishErr(w, ferr)
				return
			}

			s.recordRenderSuccess()
			doneJob := &Job{ID: id, Status: StatusDone, VideoKey: videoKey, PosterKey: posterKey}
			s.decorateJobMediaURLs(doneJob)
			resp := map[string]any{
				"ok":        true,
				"video_url": doneJob.VideoURL,
			}
			if doneJob.PosterURL != "" {
				resp["poster_url"] = doneJob.PosterURL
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
		posterDest := s.Store.PosterPath(id)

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
		ferr := s.Store.FinishWithMedia(id, workerID, StatusDone, "", videoKey, posterKey)
		s.finishMu.Unlock()
		if ferr != nil {
			// 持锁期间已完成状态复核，dest/posterDest 一定是本次 rename 出来的，删掉不涉及已发布产物。
			_ = os.Remove(dest)
			if posterWritten > 0 {
				_ = os.Remove(posterDest)
			}
			writeFinishErr(w, ferr)
			return
		}
		s.recordRenderSuccess()
		resp := map[string]any{
			"ok":        true,
			"video_url": fmt.Sprintf("/api/jobs/%s/video", id),
		}
		if posterKey != "" {
			resp["poster_url"] = fmt.Sprintf("/api/jobs/%s/poster", id)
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
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	case StatusDone:
		writeErr(w, http.StatusBadRequest, "status=done 必须使用 multipart/form-data 并携带 video 文件")
	default:
		writeErr(w, http.StatusBadRequest, `status 必须是 "done" 或 "failed"`)
	}
}

// analyze 是后台任务：拉回放 → 解析高光 → 落库。串行执行，避免并发解析打满内存。
func (s *Server) analyze(jobID string, matchID, steam32ID int64, opts *RenderOptions) {
	s.analyzeSlots <- struct{}{}
	defer func() { <-s.analyzeSlots }()

	fail := func(msg string) {
		s.logger().Warn("job analyze failed", "job_id", jobID, "reason", msg)
		if err := s.Store.SetError(jobID, msg); err != nil && !errors.Is(err, ErrNotAnalyzing) {
			s.logger().Warn("job set error failed", "job_id", jobID, "error", err)
		}
	}

	if err := s.Store.SetStage(jobID, "fetching_replay", 5); errors.Is(err, ErrNotAnalyzing) {
		s.logger().Warn("job left analyzing state before fetch", "job_id", jobID)
		return
	}
	replayURL, demPath, size, err := replay.FetchReplay(s.OpenDota, matchID, s.Store.ReplayDir())
	if err != nil {
		fail("拉取回放失败: " + err.Error())
		return
	}
	s.logger().Info("job replay ready", "job_id", jobID, "dem_path", demPath, "size", replay.HumanSize(size))

	if err := s.Store.SetStage(jobID, analyzer.StageParsing, 40); errors.Is(err, ErrNotAnalyzing) {
		s.logger().Warn("job left analyzing state before parse", "job_id", jobID)
		return
	}
	parseFn := s.parseFile
	if parseFn == nil {
		parseFn = analyzer.ParseFile
	}
	var customClips []analyzer.CustomClipInput
	if opts != nil && len(opts.CustomClips) > 0 {
		customClips = toAnalyzerCustomClips(opts.CustomClips)
	}
	h, err := parseFn(demPath, analyzer.Options{
		MatchID:     matchID,
		Steam32ID:   steam32ID,
		ReplayURL:   replayURL,
		CustomClips: customClips,
		Progress: func(stage string, pct int) {
			_ = s.Store.SetStage(jobID, stage, 40+pct*55/100)
		},
	})
	if err != nil {
		fail("解析回放失败: " + err.Error())
		return
	}
	if h == nil {
		fail("解析回放失败: 解析结果为空")
		return
	}
	if len(h.Clips) == 0 {
		if len(customClips) > 0 {
			fail(fmt.Sprintf("比赛 %d 的自定义片段均无效，未生成可渲染片段", matchID))
		} else {
			fail(fmt.Sprintf("玩家 %d 在比赛 %d 中没有识别到三杀/四杀/暴走/抢盾高光", steam32ID, matchID))
		}
		return
	}
	if err := s.Store.SetReadyToRender(jobID, h, demPath); err != nil {
		if errors.Is(err, ErrNotAnalyzing) {
			s.logger().Warn("job left analyzing state before SetReadyToRender, skipping overwrite", "job_id", jobID)
			return
		}
		fail("保存高光失败: " + err.Error())
		return
	}
	s.logger().Info("job ready_to_render", "job_id", jobID, "clips", len(h.Clips), "hero", h.HeroName, "slot", h.PlayerSlot)
}

// toAnalyzerCustomClips 将任务选项中的自定义时间段映射为 analyzer.CustomClipInput，
// 由 analyzer.ParseFile 直接基于回放真实 gameStartTick 精确换算 StartTick/EndTick。
func toAnalyzerCustomClips(customClips []CustomClipReq) []analyzer.CustomClipInput {
	if len(customClips) == 0 {
		return nil
	}
	out := make([]analyzer.CustomClipInput, len(customClips))
	for i, cc := range customClips {
		out[i] = analyzer.CustomClipInput{
			StartSec: cc.StartSec,
			EndSec:   cc.EndSec,
			Label:    cc.Label,
		}
	}
	return out
}

func newJobID() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

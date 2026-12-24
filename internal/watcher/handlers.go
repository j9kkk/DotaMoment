package watcher

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const maxWatchBodyBytes = 16 << 10 // 16 KiB

type apiError struct {
	Error string `json:"error"`
	Code  string `json:"code,omitempty"`
}

// HandlerDeps 汇聚赛后自动监测 5 个 REST 端点所需的依赖。
type HandlerDeps struct {
	Store       *Store
	Watcher     *Watcher
	Identity    IdentityProvider
	Entitlement EntitlementChecker
	Config      Config
}

// Handlers 提供 GET/PUT /api/me/watch、GET /api/me/watch/alerts、
// POST /api/me/watch/alerts/{id}/dismiss 与 POST /api/me/watch/check-now 处理器。
type Handlers struct {
	store       *Store
	watcher     *Watcher
	identity    IdentityProvider
	entitlement EntitlementChecker
	cfg         Config

	cooldownMu      sync.Mutex
	lastManualCheck map[string]time.Time
}

// NewHandlers 构造赛后自动监测 HTTP 处理器。
func NewHandlers(deps HandlerDeps) *Handlers {
	return &Handlers{
		store:           deps.Store,
		watcher:         deps.Watcher,
		identity:        deps.Identity,
		entitlement:     deps.Entitlement,
		cfg:             normalizeConfig(deps.Config),
		lastManualCheck: make(map[string]time.Time),
	}
}

// Register 将全部 /api/me/watch*（及 /api/creator/watch 别名）路由注册到共享 ServeMux。
func (h *Handlers) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/me/watch", h.handleGetWatch)
	mux.HandleFunc("PUT /api/me/watch", h.handlePutWatch)
	mux.HandleFunc("GET /api/creator/watch", h.handleGetWatch)
	mux.HandleFunc("PUT /api/creator/watch", h.handlePutWatch)
	mux.HandleFunc("GET /api/me/watch/alerts", h.handleListAlerts)
	mux.HandleFunc("POST /api/me/watch/alerts/{id}/dismiss", h.handleDismissAlert)
	mux.HandleFunc("POST /api/me/watch/check-now", h.handleCheckNow)
}

func (h *Handlers) caller(r *http.Request) CallerInfo {
	if h.identity == nil {
		return CallerInfo{}
	}
	return h.identity.Caller(r)
}

func (h *Handlers) now() time.Time {
	if h.cfg.NowFunc != nil {
		return h.cfg.NowFunc()
	}
	return time.Now()
}

// resolveOwner 统一解析 5 个端点的归属者与权限：
//   - AUTH_ENABLED=1：必须已登录，取 caller.UserID；
//   - AUTH_ENABLED=0：已登录取 caller.UserID，否则回落 DefaultLocalOwnerID = "local_default"。
func (h *Handlers) resolveOwner(r *http.Request) (ownerID string, caller CallerInfo, ok bool) {
	caller = h.caller(r)
	uid := strings.TrimSpace(caller.UserID)
	if h.cfg.AuthEnabled {
		if !caller.Authenticated || uid == "" {
			return "", caller, false
		}
		return uid, caller, true
	}
	if caller.Authenticated && uid != "" {
		return uid, caller, true
	}
	return DefaultLocalOwnerID, caller, true
}

func (h *Handlers) isEligible(ownerID string, caller CallerInfo) (bool, error) {
	if !h.cfg.AuthEnabled {
		return true, nil
	}
	if caller.Authenticated && caller.Role == "admin" {
		return true, nil
	}
	if h.entitlement == nil {
		return false, nil
	}
	return h.entitlement.HasCreatorSubscription(ownerID)
}

func (h *Handlers) handleGetWatch(w http.ResponseWriter, r *http.Request) {
	if h.store == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "自动监测存储未就绪", "SERVICE_UNAVAILABLE")
		return
	}
	ownerID, caller, ok := h.resolveOwner(r)
	if !ok {
		writeAPIError(w, http.StatusUnauthorized, "请先登录后查看赛后自动监测配置", "UNAUTHORIZED")
		return
	}
	watch, err := h.store.GetWatch(ownerID)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "查询自动监测配置失败", "INTERNAL_ERROR")
		return
	}
	eligible, err := h.isEligible(ownerID, caller)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "校验监测权益失败", "INTERNAL_ERROR")
		return
	}
	unread, err := h.store.CountUnread(ownerID)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "统计未读高光提醒失败", "INTERNAL_ERROR")
		return
	}
	autoRenderedToday, err := h.store.CountAutoRenderedToday(ownerID, h.now())
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "统计今日自动渲染次数失败", "INTERNAL_ERROR")
		return
	}

	var lastCheckedAt *time.Time
	if watch != nil {
		watch.AutoRenderedToday = autoRenderedToday
		lastCheckedAt = watch.LastCheckedAt
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"watch":               watch,
		"eligible":            eligible,
		"unread_count":        unread,
		"watcher_enabled":     h.cfg.Enabled,
		"last_checked_at":     lastCheckedAt,
		"bound_steam32_id":    caller.Steam32ID,
		"auto_rendered_today": autoRenderedToday,
	})
}

func (h *Handlers) handlePutWatch(w http.ResponseWriter, r *http.Request) {
	if h.store == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "自动监测存储未就绪", "SERVICE_UNAVAILABLE")
		return
	}
	ownerID, caller, ok := h.resolveOwner(r)
	if !ok {
		writeAPIError(w, http.StatusUnauthorized, "请先登录后配置赛后自动监测", "UNAUTHORIZED")
		return
	}

	var req struct {
		Steam32ID            int64 `json:"steam32_id"`
		Enabled              bool  `json:"enabled"`
		MinKills             int   `json:"min_kills"`
		NotifyWeChat         bool  `json:"notify_wechat"`
		AutoRender           *bool `json:"auto_render"`
		AutoRenderDailyLimit *int  `json:"auto_render_daily_limit"`
		EmailNotify          *bool `json:"email_notify"`
	}
	if err := decodeStrictJSONBody(r, maxWatchBodyBytes, &req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "请求体 JSON 格式错误或超过 16 KiB 上限", "BAD_REQUEST")
		return
	}
	if req.Enabled && !h.cfg.Enabled {
		writeAPIError(w, http.StatusServiceUnavailable, "当前服务未开启赛后自动监测，请联系管理员开启", CodeWatcherDisabled)
		return
	}
	steam32ID := req.Steam32ID
	if h.cfg.AuthEnabled {
		if req.Enabled && caller.Steam32ID <= 0 {
			writeAPIError(w, http.StatusBadRequest, "开启赛后高光自动监测前，请先绑定 Dota 2 好友代码（Steam32 ID）", CodeSteamBindRequired)
			return
		}
		if caller.Steam32ID > 0 {
			steam32ID = caller.Steam32ID
		} else if !req.Enabled && steam32ID <= 0 {
			if existing, _ := h.store.GetWatch(ownerID); existing != nil && existing.Steam32ID > 0 {
				steam32ID = existing.Steam32ID
			}
		}
	}
	if steam32ID <= 0 || steam32ID > math.MaxUint32 {
		writeAPIError(w, http.StatusBadRequest, "steam32_id 必须为合法正整数（1–4294967295）", "BAD_REQUEST")
		return
	}
	minKills := req.MinKills
	if minKills == 0 {
		minKills = DefaultMinKills
	}
	if minKills < MinAllowedKills || minKills > MaxAllowedKills {
		writeAPIError(w, http.StatusBadRequest, fmt.Sprintf("min_kills 必须在 %d 到 %d 之间", MinAllowedKills, MaxAllowedKills), "BAD_REQUEST")
		return
	}

	eligible, err := h.isEligible(ownerID, caller)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "校验监测权益失败", "INTERNAL_ERROR")
		return
	}
	// AUTH_ENABLED=1 启用自动监测需创作者月卡/季卡或管理员权限；但允许到期用户提交 enabled:false 关闭监测。
	if h.cfg.AuthEnabled && req.Enabled && !eligible {
		writeAPIError(w, http.StatusForbidden, "赛后高光自动监测为创作者月卡/季卡专属权益，请先开通会员", CodeSubscriptionRequired)
		return
	}

	watch, err := h.store.UpsertWatchWithOptions(
		ownerID, steam32ID, req.Enabled, minKills, req.NotifyWeChat,
		req.AutoRender, req.AutoRenderDailyLimit, req.EmailNotify,
	)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "保存自动监测配置失败", "INTERNAL_ERROR")
		return
	}
	autoRenderedToday, _ := h.store.CountAutoRenderedToday(ownerID, h.now())
	watch.AutoRenderedToday = autoRenderedToday
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                  true,
		"watch":               watch,
		"eligible":            eligible,
		"auto_rendered_today": autoRenderedToday,
	})
}

func (h *Handlers) handleListAlerts(w http.ResponseWriter, r *http.Request) {
	if h.store == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "自动监测存储未就绪", "SERVICE_UNAVAILABLE")
		return
	}
	ownerID, _, ok := h.resolveOwner(r)
	if !ok {
		writeAPIError(w, http.StatusUnauthorized, "请先登录后查看高光提醒", "UNAUTHORIZED")
		return
	}

	status := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("status")))
	if status == "" {
		status = StatusUnread
	}
	if status != StatusUnread && status != "all" {
		writeAPIError(w, http.StatusBadRequest, "status 参数仅支持 unread 或 all", "BAD_REQUEST")
		return
	}

	limit := 20
	if rawLimit := strings.TrimSpace(r.URL.Query().Get("limit")); rawLimit != "" {
		if v, err := strconv.Atoi(rawLimit); err == nil {
			limit = v
		}
	}
	if limit < 1 {
		limit = 1
	}
	if limit > 50 {
		limit = 50
	}

	items, err := h.store.ListAlerts(ownerID, status, limit)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "查询高光提醒列表失败", "INTERNAL_ERROR")
		return
	}
	unread, err := h.store.CountUnread(ownerID)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "统计未读高光提醒失败", "INTERNAL_ERROR")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":        items,
		"unread_count": unread,
	})
}

func (h *Handlers) handleDismissAlert(w http.ResponseWriter, r *http.Request) {
	if h.store == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "自动监测存储未就绪", "SERVICE_UNAVAILABLE")
		return
	}
	ownerID, caller, ok := h.resolveOwner(r)
	if !ok {
		writeAPIError(w, http.StatusUnauthorized, "请先登录后操作高光提醒", "UNAUTHORIZED")
		return
	}

	alertID, err := strconv.ParseInt(strings.TrimSpace(r.PathValue("id")), 10, 64)
	if err != nil || alertID <= 0 {
		writeAPIError(w, http.StatusBadRequest, "提醒 ID 非法", "BAD_REQUEST")
		return
	}
	isAdmin := caller.Authenticated && caller.Role == "admin"
	if err := h.store.DismissAlert(alertID, ownerID, isAdmin); err != nil {
		switch {
		case errors.Is(err, ErrAlertNotFound):
			writeAPIError(w, http.StatusNotFound, "高光提醒不存在", "NOT_FOUND")
		case errors.Is(err, ErrAlertForbidden):
			writeAPIError(w, http.StatusForbidden, "无权操作他人高光提醒", "FORBIDDEN")
		default:
			writeAPIError(w, http.StatusInternalServerError, "忽略高光提醒失败", "INTERNAL_ERROR")
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"alert_id": alertID,
	})
}

func (h *Handlers) handleCheckNow(w http.ResponseWriter, r *http.Request) {
	if h.store == nil || h.watcher == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "自动监测服务未就绪", "SERVICE_UNAVAILABLE")
		return
	}
	ownerID, caller, ok := h.resolveOwner(r)
	if !ok {
		writeAPIError(w, http.StatusUnauthorized, "请先登录后触发赛后高光检测", "UNAUTHORIZED")
		return
	}

	eligible, err := h.isEligible(ownerID, caller)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "校验监测权益失败", "INTERNAL_ERROR")
		return
	}
	if h.cfg.AuthEnabled && !eligible {
		writeAPIError(w, http.StatusForbidden, "立即检测高光对局为创作者月卡/季卡专属权益，请先开通会员", CodeSubscriptionRequired)
		return
	}
	if h.cfg.AuthEnabled && caller.Steam32ID <= 0 {
		writeAPIError(w, http.StatusBadRequest, "请先绑定 Dota 2 好友代码（Steam32 ID）后再执行高光检测", CodeSteamBindRequired)
		return
	}

	watch, err := h.store.GetWatch(ownerID)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "查询自动监测配置失败", "INTERNAL_ERROR")
		return
	}
	if watch == nil {
		writeAPIError(w, http.StatusBadRequest, "尚未配置自动监测 Steam ID，请先保存监测设置", CodeWatchNotConfigured)
		return
	}

	// per-user 冷却保护（默认 60s；管理员豁免以便随时测试生产监测链路）
	if caller.Role != "admin" {
		if retryAfterSec := h.acquireManualCooldown(ownerID); retryAfterSec > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(retryAfterSec))
			writeAPIError(w, http.StatusTooManyRequests, fmt.Sprintf("检测过于频繁，请在 %d 秒后重试", retryAfterSec), CodeRateLimited)
			return
		}
	}

	res, err := h.watcher.CheckUser(r.Context(), ownerID)
	if err != nil {
		if errors.Is(err, ErrRateLimited) {
			w.Header().Set("Retry-After", "60")
			writeAPIError(w, http.StatusTooManyRequests, "上游战绩接口触发限流，请稍后重试", CodeRateLimited)
			return
		}
		writeAPIError(w, http.StatusBadGateway, "拉取最新战绩失败，请稍后重试", "BAD_GATEWAY")
		return
	}

	unread, err := h.store.CountUnread(ownerID)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "统计未读高光提醒失败", "INTERNAL_ERROR")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"checked_matches": res.CheckedMatches,
		"new_alerts":      res.NewAlerts,
		"unread_count":    unread,
	})
}

func (h *Handlers) acquireManualCooldown(ownerID string) int {
	cd := h.cfg.ManualCheckCooldown
	if cd <= 0 {
		return 0
	}
	now := h.now()
	h.cooldownMu.Lock()
	defer h.cooldownMu.Unlock()

	if prev, ok := h.lastManualCheck[ownerID]; ok {
		elapsed := now.Sub(prev)
		if elapsed < cd {
			rem := cd - elapsed
			sec := int(math.Ceil(rem.Seconds()))
			if sec < 1 {
				sec = 1
			}
			return sec
		}
	}
	h.lastManualCheck[ownerID] = now
	return 0
}

func decodeStrictJSONBody(r *http.Request, limit int64, dst any) error {
	if r.Body == nil {
		return errors.New("empty body")
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		return err
	}
	if int64(len(raw)) > limit {
		return errors.New("request body too large")
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return errors.New("empty body")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return errors.New("unexpected trailing JSON data")
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeAPIError(w http.ResponseWriter, status int, message, code string) {
	writeJSON(w, status, apiError{
		Error: message,
		Code:  code,
	})
}

package payment

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
)

// AdminJobFilter 描述 GET /api/admin/jobs 的查询过滤条件。
type AdminJobFilter struct {
	Status string
	UserID string
	Limit  int
	Offset int
}

// AdminWorkerItem 是 GET /api/admin/overview 中单个渲染 Worker 节点的明细视图。
type AdminWorkerItem struct {
	WorkerID    string    `json:"worker_id"`
	Capability  string    `json:"capability,omitempty"`
	Online      bool      `json:"online"`
	FirstSeenAt time.Time `json:"first_seen_at,omitempty"`
	LastSeenAt  time.Time `json:"last_seen_at"`
	LastSeenSec int64     `json:"last_seen_sec"`
	UptimeSec   int64     `json:"uptime_sec"`
	JobsClaimed int64     `json:"jobs_claimed"`
}

// AdminOverview 是 GET /api/admin/overview 的响应结构（对齐 docs/phase2-spec.md §2.5 及 Phase 3 扩展）。
type AdminOverview struct {
	UsersTotal      int               `json:"users_total"`
	ActiveSubs      int               `json:"active_subs"`
	JobsTotal       int               `json:"jobs_total"`
	JobsToday       int               `json:"jobs_today"`
	JobsByStatus    map[string]int    `json:"jobs_by_status"`
	QueueDepth      int               `json:"queue_depth"`
	InFlightJobs    int               `json:"inflight_jobs"`
	RevenueFenTotal int64             `json:"revenue_fen_total"`
	RevenueFenToday int64             `json:"revenue_fen_today"`
	PaidOrdersTotal int               `json:"paid_orders_total"`
	WorkerOnline    bool              `json:"worker_online"`
	ActiveWorkers   int               `json:"active_workers"`
	WorkerCount     int               `json:"worker_count"`
	Workers         []AdminWorkerItem `json:"workers"`
}

// AdminJobItem 是 GET /api/admin/jobs 的单条任务视图（对齐 docs/phase2-spec.md §2.5）。
type AdminJobItem struct {
	JobID        string    `json:"job_id"`
	UserID       string    `json:"user_id"`
	MatchID      int64     `json:"match_id"`
	Steam32ID    int64     `json:"steam32_id"`
	TemplateID   string    `json:"template_id"`
	Status       string    `json:"status"`
	Stage        string    `json:"stage"`
	Progress     int       `json:"progress"`
	Priority     int       `json:"priority"`
	CostCredits  int       `json:"cost_credits"`
	BillingState string    `json:"billing_state"`
	RetryCount   int       `json:"retry_count"`
	WorkerID     string    `json:"worker_id"`
	Error        string    `json:"error"`
	IsPublic     bool      `json:"is_public"`
	IsFeatured   bool      `json:"is_featured"`
	ViewCount    int       `json:"view_count"`
	LikeCount    int       `json:"like_count"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// AdminUserItem 是 GET /api/admin/users 的单条用户视图（对齐 docs/phase2-spec.md §2.5）。
type AdminUserItem struct {
	UserID       string     `json:"user_id"`
	Email        string     `json:"email,omitempty"`
	Phone        string     `json:"phone,omitempty"`
	WeChatBound  bool       `json:"wechat_bound"`
	Role         string     `json:"role"`
	Nickname     string     `json:"nickname"`
	Steam32ID    int64      `json:"steam32_id"`
	ReferralCode string     `json:"referral_code"`
	Status       string     `json:"status"`
	Balance      int        `json:"balance"`
	Frozen       int        `json:"frozen"`
	ActivePlan   string     `json:"active_plan,omitempty"`
	SubExpiresAt *time.Time `json:"sub_expires_at,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
}

// AdminCreditAdjustResult 是 POST /api/admin/users/{id}/credits 的响应结构（对齐 docs/phase2-spec.md §2.5）。
type AdminCreditAdjustResult struct {
	OK       bool   `json:"ok"`
	UserID   string `json:"user_id"`
	Balance  int    `json:"balance"`
	Frozen   int    `json:"frozen"`
	LedgerID int64  `json:"ledger_id"`
}

// AdminBackend 提供管理后台所需的用户/任务/调账读写能力（Wave 2 注入组合适配器）。
type AdminBackend interface {
	Overview(ctx context.Context) (*AdminOverview, error)
	ListJobs(ctx context.Context, filter AdminJobFilter) ([]AdminJobItem, int, error)
	ListUsers(ctx context.Context, q string, limit, offset int) ([]AdminUserItem, int, error)
	AdjustUserCredits(ctx context.Context, userID string, delta int, reason, idempotencyKey, operatorID string) (*AdminCreditAdjustResult, error)
}

// AdminUserControlBackend 为可选扩展接口，供管理员执行账号封禁/解封与角色提权/降权。
type AdminUserControlBackend interface {
	UpdateUserStatus(ctx context.Context, userID, status, operatorID, reason string) (newStatus string, revokedSessions int64, err error)
	UpdateUserRole(ctx context.Context, userID, role, operatorID, reason string) (newRole string, err error)
}

// AdminJobCancelResult 是 POST /api/admin/jobs/{id}/cancel 的响应结构。
type AdminJobCancelResult struct {
	OK           bool   `json:"ok"`
	JobID        string `json:"job_id"`
	UserID       string `json:"user_id,omitempty"`
	Status       string `json:"status"`
	BillingState string `json:"billing_state"`
	Refunded     bool   `json:"refunded"`
	Reason       string `json:"reason,omitempty"`
}

// AdminJobControlBackend 为可选扩展接口，供管理员强制终止任意活跃任务并写审计日志。
type AdminJobControlBackend interface {
	CancelJob(ctx context.Context, jobID, operatorID, reason string) (*AdminJobCancelResult, error)
}

// AdminOrderRefundBackend 为可选扩展接口，供未注入 Service 时自定义订单退款后端。
type AdminOrderRefundBackend interface {
	RefundOrder(ctx context.Context, orderNo, operatorID, reason string) (*AdminRefundResult, error)
}

// AdminPromoItem 是管理后台福利码列表与详情的视图结构。
type AdminPromoItem struct {
	ID            string     `json:"id"`
	Code          string     `json:"code"`
	RewardKind    string     `json:"reward_kind"`
	CreditsAmount int        `json:"credits_amount"`
	TrialDays     int        `json:"trial_days"`
	TrialQuota    int        `json:"trial_quota"`
	MaxUses       int        `json:"max_uses"`
	UsedCount     int        `json:"used_count"`
	PerUserLimit  int        `json:"per_user_limit"`
	Campaign      string     `json:"campaign,omitempty"`
	Status        string     `json:"status"`
	ExpiresAt     *time.Time `json:"expires_at,omitempty"`
	Note          string     `json:"note,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

// AdminCreatePromoRequest 描述 POST /api/admin/promos 的创建参数。
type AdminCreatePromoRequest struct {
	Code          string
	Prefix        string
	Count         int
	RewardKind    string
	CreditsAmount int
	TrialDays     int
	TrialQuota    int
	MaxUses       int
	PerUserLimit  int
	Campaign      string
	ExpiresAt     *time.Time
	Note          string
}

// AdminPromoBackend 为可选扩展接口，供管理后台管理活动福利码并写入审计日志。
type AdminPromoBackend interface {
	ListPromos(ctx context.Context, limit, offset int) ([]AdminPromoItem, int, error)
	CreatePromos(ctx context.Context, req AdminCreatePromoRequest, operatorID string) ([]AdminPromoItem, error)
	UpdatePromo(ctx context.Context, id, status string, note *string, operatorID string) (*AdminPromoItem, error)
}

// AdminJobFeatureResult 是 PATCH /api/admin/jobs/{id}/feature 的响应结构。
type AdminJobFeatureResult struct {
	OK         bool   `json:"ok"`
	JobID      string `json:"job_id"`
	IsPublic   bool   `json:"is_public"`
	IsFeatured bool   `json:"is_featured"`
}

// AdminJobFeatureBackend 为可选扩展接口，供管理员设置作品广场精选/公开状态并写入审计日志。
type AdminJobFeatureBackend interface {
	FeatureJob(ctx context.Context, jobID string, isFeatured, isPublic *bool, operatorID, reason string) (*AdminJobFeatureResult, error)
}

// AdminHandlers 提供 /api/admin/* 轻量管理后台接口。
type AdminHandlers struct {
	backend     AdminBackend
	orderStore  *Store
	paySvc      *Service
	idProvider  IdentityProvider
	authEnabled bool
	devOpen     bool
	nowFunc     func() time.Time
}

// SetPaymentService 注入支付编排服务，用于 POST /api/admin/orders/{order_no}/refund 单事务逆向退款。
func (h *AdminHandlers) SetPaymentService(svc *Service) {
	h.paySvc = svc
}

// NewAdminHandlers 构造管理后台处理器。
// 安全护栏：当 authEnabled == true 时强制忽略 devOpen，绝不允许商业公网模式下绕过管理员鉴权。
func NewAdminHandlers(backend AdminBackend, orderStore *Store, idProvider IdentityProvider, authEnabled, devOpen bool) *AdminHandlers {
	return &AdminHandlers{
		backend:     backend,
		orderStore:  orderStore,
		idProvider:  idProvider,
		authEnabled: authEnabled,
		devOpen:     !authEnabled && devOpen,
		nowFunc:     time.Now,
	}
}

// Register 将管理后台端点注册到共享 ServeMux。
func (h *AdminHandlers) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/admin/overview", h.handleOverview)
	mux.HandleFunc("GET /api/admin/jobs", h.handleListJobs)
	mux.HandleFunc("POST /api/admin/jobs/{id}/cancel", h.handleCancelJob)
	mux.HandleFunc("PATCH /api/admin/jobs/{id}/feature", h.handleFeatureJob)
	mux.HandleFunc("GET /api/admin/promos", h.handleListPromos)
	mux.HandleFunc("POST /api/admin/promos", h.handleCreatePromos)
	mux.HandleFunc("PATCH /api/admin/promos/{id}", h.handleUpdatePromo)
	mux.HandleFunc("GET /api/admin/orders", h.handleListOrders)
	mux.HandleFunc("POST /api/admin/orders/{order_no}/refund", h.handleRefundOrder)
	mux.HandleFunc("GET /api/admin/users", h.handleListUsers)
	mux.HandleFunc("POST /api/admin/users/{id}/credits", h.handleAdjustCredits)
	mux.HandleFunc("PATCH /api/admin/users/{id}/status", h.handleUpdateUserStatus)
	mux.HandleFunc("PATCH /api/admin/users/{id}/role", h.handleUpdateUserRole)
}

func (h *AdminHandlers) authorize(w http.ResponseWriter, r *http.Request) (CallerInfo, bool) {
	var caller CallerInfo
	if h.idProvider != nil {
		caller = h.idProvider.Caller(r)
	}
	if !h.authEnabled && h.devOpen {
		if caller.Authenticated && strings.TrimSpace(caller.UserID) != "" {
			return caller, true
		}
		return CallerInfo{UserID: "dev_admin", Role: RoleAdmin, Authenticated: false}, true
	}
	if !caller.Authenticated || strings.TrimSpace(caller.UserID) == "" {
		writeAPIError(w, http.StatusUnauthorized, "请先登录管理员账号", "UNAUTHORIZED")
		return CallerInfo{}, false
	}
	if caller.Role != RoleAdmin {
		writeAPIError(w, http.StatusForbidden, "需要管理员权限", "FORBIDDEN")
		return CallerInfo{}, false
	}
	return caller, true
}

func (h *AdminHandlers) now() time.Time {
	if h.nowFunc != nil {
		return h.nowFunc()
	}
	return time.Now()
}

func (h *AdminHandlers) handleOverview(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.authorize(w, r); !ok {
		return
	}

	var ov *AdminOverview
	if h.backend != nil {
		var err error
		ov, err = h.backend.Overview(r.Context())
		if err != nil {
			writeAPIError(w, http.StatusInternalServerError, "查询运营概览失败", "INTERNAL_ERROR")
			return
		}
	}
	if ov == nil {
		ov = &AdminOverview{}
	}
	if ov.JobsByStatus == nil {
		ov.JobsByStatus = map[string]int{}
	}
	if ov.Workers == nil {
		ov.Workers = make([]AdminWorkerItem, 0)
	}
	if ov.WorkerCount == 0 && ov.ActiveWorkers > 0 {
		ov.WorkerCount = ov.ActiveWorkers
	}

	// 若 backend 未填充订单营收字段且配置了 orderStore，则自动从 orders 表补全真实营收统计。
	if h.orderStore != nil && ov.PaidOrdersTotal == 0 && ov.RevenueFenTotal == 0 && ov.RevenueFenToday == 0 {
		totalFen, todayFen, paidCount, err := h.orderStore.RevenueStats(h.now())
		if err != nil {
			writeAPIError(w, http.StatusInternalServerError, "查询营收统计失败", "INTERNAL_ERROR")
			return
		}
		ov.RevenueFenTotal = totalFen
		ov.RevenueFenToday = todayFen
		ov.PaidOrdersTotal = paidCount
	}

	writeJSON(w, http.StatusOK, ov)
}

func (h *AdminHandlers) handleListJobs(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.authorize(w, r); !ok {
		return
	}
	if h.backend == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "管理后端未配置", "SERVICE_UNAVAILABLE")
		return
	}
	filter := AdminJobFilter{
		Status: strings.TrimSpace(r.URL.Query().Get("status")),
		UserID: strings.TrimSpace(r.URL.Query().Get("user_id")),
		Limit:  parseQueryInt(r, "limit", 50, 1, 200),
		Offset: parseQueryInt(r, "offset", 0, 0, 1_000_000),
	}
	items, total, err := h.backend.ListJobs(r.Context(), filter)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "查询全站任务失败", "INTERNAL_ERROR")
		return
	}
	if items == nil {
		items = make([]AdminJobItem, 0)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items": items,
		"total": total,
	})
}

func (h *AdminHandlers) handleListOrders(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.authorize(w, r); !ok {
		return
	}
	if h.orderStore == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "订单仓库未配置", "SERVICE_UNAVAILABLE")
		return
	}
	filter := OrderFilter{
		Status: strings.TrimSpace(r.URL.Query().Get("status")),
		UserID: strings.TrimSpace(r.URL.Query().Get("user_id")),
		Limit:  parseQueryInt(r, "limit", 50, 1, 200),
		Offset: parseQueryInt(r, "offset", 0, 0, 1_000_000),
	}
	items, total, err := h.orderStore.List(filter)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "查询订单列表失败", "INTERNAL_ERROR")
		return
	}
	if items == nil {
		items = make([]*Order, 0)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items": items,
		"total": total,
	})
}

func (h *AdminHandlers) handleListUsers(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.authorize(w, r); !ok {
		return
	}
	if h.backend == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "管理后端未配置", "SERVICE_UNAVAILABLE")
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	limit := parseQueryInt(r, "limit", 50, 1, 200)
	offset := parseQueryInt(r, "offset", 0, 0, 1_000_000)

	items, total, err := h.backend.ListUsers(r.Context(), q, limit, offset)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "查询用户列表失败", "INTERNAL_ERROR")
		return
	}
	if items == nil {
		items = make([]AdminUserItem, 0)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items": items,
		"total": total,
	})
}

func (h *AdminHandlers) handleAdjustCredits(w http.ResponseWriter, r *http.Request) {
	caller, ok := h.authorize(w, r)
	if !ok {
		return
	}
	if h.backend == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "管理后端未配置", "SERVICE_UNAVAILABLE")
		return
	}
	userID := strings.TrimSpace(r.PathValue("id"))
	if userID == "" {
		writeAPIError(w, http.StatusBadRequest, "缺少用户 ID", "BAD_REQUEST")
		return
	}

	var req struct {
		Delta          int    `json:"delta"`
		Reason         string `json:"reason"`
		IdempotencyKey string `json:"idempotency_key"`
	}
	if err := decodeJSONBody(r, maxPaymentJSONBody, &req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "请求体 JSON 格式错误", "BAD_REQUEST")
		return
	}
	if req.Delta == 0 {
		writeAPIError(w, http.StatusBadRequest, "调账积分 delta 不能为 0", "BAD_REQUEST")
		return
	}

	idemKey := strings.TrimSpace(req.IdempotencyKey)
	if idemKey == "" {
		var err error
		idemKey, err = randomHex(16)
		if err != nil {
			writeAPIError(w, http.StatusInternalServerError, "生成幂等键失败", "INTERNAL_ERROR")
			return
		}
	}

	operatorID := strings.TrimSpace(caller.UserID)
	if operatorID == "" {
		operatorID = "dev_admin"
	}

	res, err := h.backend.AdjustUserCredits(r.Context(), userID, req.Delta, strings.TrimSpace(req.Reason), idemKey, operatorID)
	if err != nil {
		writeAdminAdjustError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *AdminHandlers) handleUpdateUserStatus(w http.ResponseWriter, r *http.Request) {
	caller, ok := h.authorize(w, r)
	if !ok {
		return
	}
	ctrl, ok := h.backend.(AdminUserControlBackend)
	if !ok || ctrl == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "账号状态管控未启用", "SERVICE_UNAVAILABLE")
		return
	}
	userID := strings.TrimSpace(r.PathValue("id"))
	if userID == "" {
		writeAPIError(w, http.StatusBadRequest, "缺少用户 ID", "BAD_REQUEST")
		return
	}
	var req struct {
		Status string `json:"status"`
		Reason string `json:"reason"`
	}
	if err := decodeJSONBody(r, maxPaymentJSONBody, &req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "请求体 JSON 格式错误", "BAD_REQUEST")
		return
	}
	status := strings.TrimSpace(req.Status)
	if status != "active" && status != "banned" {
		writeAPIError(w, http.StatusBadRequest, `status 仅支持 "active" 或 "banned"`, "BAD_REQUEST")
		return
	}
	if status == "banned" && caller.UserID == userID {
		writeAPIError(w, http.StatusConflict, "不能封禁当前登录的管理员账号自身", "CONFLICT")
		return
	}
	operatorID := strings.TrimSpace(caller.UserID)
	if operatorID == "" {
		operatorID = "dev_admin"
	}
	newStatus, revoked, err := ctrl.UpdateUserStatus(r.Context(), userID, status, operatorID, strings.TrimSpace(req.Reason))
	if err != nil {
		if errors.Is(err, ErrUserNotFound) {
			writeAPIError(w, http.StatusNotFound, "用户不存在", "NOT_FOUND")
			return
		}
		writeAPIError(w, http.StatusInternalServerError, "更新用户状态失败: "+err.Error(), "INTERNAL_ERROR")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"user_id":          userID,
		"status":           newStatus,
		"revoked_sessions": revoked,
	})
}

func (h *AdminHandlers) handleUpdateUserRole(w http.ResponseWriter, r *http.Request) {
	caller, ok := h.authorize(w, r)
	if !ok {
		return
	}
	ctrl, ok := h.backend.(AdminUserControlBackend)
	if !ok || ctrl == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "角色管控未启用", "SERVICE_UNAVAILABLE")
		return
	}
	userID := strings.TrimSpace(r.PathValue("id"))
	if userID == "" {
		writeAPIError(w, http.StatusBadRequest, "缺少用户 ID", "BAD_REQUEST")
		return
	}
	var req struct {
		Role   string `json:"role"`
		Reason string `json:"reason"`
	}
	if err := decodeJSONBody(r, maxPaymentJSONBody, &req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "请求体 JSON 格式错误", "BAD_REQUEST")
		return
	}
	role := strings.TrimSpace(req.Role)
	if role != "user" && role != RoleAdmin {
		writeAPIError(w, http.StatusBadRequest, `role 仅支持 "user" 或 "admin"`, "BAD_REQUEST")
		return
	}
	if role != RoleAdmin && caller.UserID == userID {
		writeAPIError(w, http.StatusConflict, "不能撤销当前登录管理员自身的权限", "CONFLICT")
		return
	}
	operatorID := strings.TrimSpace(caller.UserID)
	if operatorID == "" {
		operatorID = "dev_admin"
	}
	newRole, err := ctrl.UpdateUserRole(r.Context(), userID, role, operatorID, strings.TrimSpace(req.Reason))
	if err != nil {
		if errors.Is(err, ErrUserNotFound) {
			writeAPIError(w, http.StatusNotFound, "用户不存在", "NOT_FOUND")
			return
		}
		if strings.Contains(err.Error(), "锁定") {
			writeAPIError(w, http.StatusConflict, err.Error(), "CONFLICT")
			return
		}
		writeAPIError(w, http.StatusInternalServerError, "更新用户角色失败: "+err.Error(), "INTERNAL_ERROR")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"user_id": userID,
		"role":    newRole,
	})
}

func (h *AdminHandlers) handleRefundOrder(w http.ResponseWriter, r *http.Request) {
	caller, ok := h.authorize(w, r)
	if !ok {
		return
	}
	orderNo := strings.TrimSpace(r.PathValue("order_no"))
	if orderNo == "" {
		writeAPIError(w, http.StatusBadRequest, "缺少订单号", "BAD_REQUEST")
		return
	}
	var req struct {
		Reason string `json:"reason"`
	}
	if err := decodeOptionalJSONBody(r, maxPaymentJSONBody, &req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "请求体 JSON 格式错误", "BAD_REQUEST")
		return
	}
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		writeAPIError(w, http.StatusBadRequest, "退款原因不能为空", "INVALID_REASON")
		return
	}
	operatorID := strings.TrimSpace(caller.UserID)
	if operatorID == "" {
		operatorID = "dev_admin"
	}

	var (
		res *AdminRefundResult
		err error
	)
	switch {
	case h.paySvc != nil:
		res, err = h.paySvc.RefundOrder(r.Context(), orderNo, operatorID, reason)
	default:
		if rb, ok := h.backend.(AdminOrderRefundBackend); ok && rb != nil {
			res, err = rb.RefundOrder(r.Context(), orderNo, operatorID, reason)
		} else {
			writeAPIError(w, http.StatusServiceUnavailable, "订单退款服务未配置", "SERVICE_UNAVAILABLE")
			return
		}
	}
	if err != nil {
		writePaymentServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *AdminHandlers) handleCancelJob(w http.ResponseWriter, r *http.Request) {
	caller, ok := h.authorize(w, r)
	if !ok {
		return
	}
	ctrl, ok := h.backend.(AdminJobControlBackend)
	if !ok || ctrl == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "任务强停服务未启用", "SERVICE_UNAVAILABLE")
		return
	}
	jobID := strings.TrimSpace(r.PathValue("id"))
	if jobID == "" {
		writeAPIError(w, http.StatusBadRequest, "缺少任务 ID", "BAD_REQUEST")
		return
	}
	var req struct {
		Reason string `json:"reason"`
	}
	if err := decodeOptionalJSONBody(r, maxPaymentJSONBody, &req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "请求体 JSON 格式错误", "BAD_REQUEST")
		return
	}
	operatorID := strings.TrimSpace(caller.UserID)
	if operatorID == "" {
		operatorID = "dev_admin"
	}
	res, err := ctrl.CancelJob(r.Context(), jobID, operatorID, strings.TrimSpace(req.Reason))
	if err != nil {
		switch {
		case errors.Is(err, ErrJobNotFound):
			writeAPIError(w, http.StatusNotFound, "任务不存在", "NOT_FOUND")
		case errors.Is(err, ErrJobNotCancellable):
			writeAPIError(w, http.StatusConflict, "任务已结束，无需终止", "JOB_NOT_CANCELLABLE")
		default:
			writeAPIError(w, http.StatusInternalServerError, "强制终止任务失败: "+err.Error(), "INTERNAL_ERROR")
		}
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *AdminHandlers) handleFeatureJob(w http.ResponseWriter, r *http.Request) {
	caller, ok := h.authorize(w, r)
	if !ok {
		return
	}
	ctrl, ok := h.backend.(AdminJobFeatureBackend)
	if !ok || ctrl == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "广场精选管理未启用", "SERVICE_UNAVAILABLE")
		return
	}
	jobID := strings.TrimSpace(r.PathValue("id"))
	if jobID == "" {
		writeAPIError(w, http.StatusBadRequest, "缺少任务 ID", "BAD_REQUEST")
		return
	}
	var req struct {
		IsFeatured *bool  `json:"is_featured"`
		IsPublic   *bool  `json:"is_public"`
		Reason     string `json:"reason"`
	}
	if err := decodeJSONBody(r, maxPaymentJSONBody, &req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "请求体 JSON 格式错误", "BAD_REQUEST")
		return
	}
	if req.IsFeatured == nil && req.IsPublic == nil {
		writeAPIError(w, http.StatusBadRequest, "至少提供 is_featured 或 is_public 之一", "BAD_REQUEST")
		return
	}
	operatorID := strings.TrimSpace(caller.UserID)
	if operatorID == "" {
		operatorID = "dev_admin"
	}
	res, err := ctrl.FeatureJob(r.Context(), jobID, req.IsFeatured, req.IsPublic, operatorID, strings.TrimSpace(req.Reason))
	if err != nil {
		switch {
		case errors.Is(err, ErrJobNotFound):
			writeAPIError(w, http.StatusNotFound, "任务不存在", "NOT_FOUND")
		case errors.Is(err, ErrJobNotDone):
			writeAPIError(w, http.StatusConflict, "仅已完成的成片可加入公开广场或设为精选", "JOB_NOT_DONE")
		default:
			writeAPIError(w, http.StatusInternalServerError, "更新广场精选状态失败: "+err.Error(), "INTERNAL_ERROR")
		}
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *AdminHandlers) handleListPromos(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.authorize(w, r); !ok {
		return
	}
	ctrl, ok := h.backend.(AdminPromoBackend)
	if !ok || ctrl == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "福利码管理未启用", "SERVICE_UNAVAILABLE")
		return
	}
	limit := parseQueryInt(r, "limit", 50, 1, 200)
	offset := parseQueryInt(r, "offset", 0, 0, 1_000_000)
	items, total, err := ctrl.ListPromos(r.Context(), limit, offset)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "查询福利码列表失败", "INTERNAL_ERROR")
		return
	}
	if items == nil {
		items = make([]AdminPromoItem, 0)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items": items,
		"total": total,
	})
}

func (h *AdminHandlers) handleCreatePromos(w http.ResponseWriter, r *http.Request) {
	caller, ok := h.authorize(w, r)
	if !ok {
		return
	}
	ctrl, ok := h.backend.(AdminPromoBackend)
	if !ok || ctrl == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "福利码管理未启用", "SERVICE_UNAVAILABLE")
		return
	}
	var req struct {
		Code          string          `json:"code"`
		Prefix        string          `json:"prefix"`
		Count         int             `json:"count"`
		RewardKind    string          `json:"reward_kind"`
		CreditsAmount int             `json:"credits_amount"`
		TrialDays     int             `json:"trial_days"`
		TrialQuota    int             `json:"trial_quota"`
		MaxUses       int             `json:"max_uses"`
		PerUserLimit  int             `json:"per_user_limit"`
		Campaign      string          `json:"campaign"`
		ExpiresAt     json.RawMessage `json:"expires_at"`
		Note          string          `json:"note"`
	}
	if err := decodeJSONBody(r, maxPaymentJSONBody, &req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "请求体 JSON 格式错误", "BAD_REQUEST")
		return
	}
	expiresAt, err := parseFlexibleTime(req.ExpiresAt)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "expires_at 时间格式非法", "BAD_REQUEST")
		return
	}
	operatorID := strings.TrimSpace(caller.UserID)
	if operatorID == "" {
		operatorID = "dev_admin"
	}
	items, err := ctrl.CreatePromos(r.Context(), AdminCreatePromoRequest{
		Code:          req.Code,
		Prefix:        req.Prefix,
		Count:         req.Count,
		RewardKind:    req.RewardKind,
		CreditsAmount: req.CreditsAmount,
		TrialDays:     req.TrialDays,
		TrialQuota:    req.TrialQuota,
		MaxUses:       req.MaxUses,
		PerUserLimit:  req.PerUserLimit,
		Campaign:      req.Campaign,
		ExpiresAt:     expiresAt,
		Note:          req.Note,
	}, operatorID)
	if err != nil {
		switch {
		case errors.Is(err, ErrPromoCodeConflict):
			writeAPIError(w, http.StatusConflict, "福利码已存在", "PROMO_CODE_CONFLICT")
		case errors.Is(err, ErrInvalidArgument):
			writeAPIError(w, http.StatusBadRequest, err.Error(), "BAD_REQUEST")
		default:
			writeAPIError(w, http.StatusInternalServerError, "创建福利码失败: "+err.Error(), "INTERNAL_ERROR")
		}
		return
	}
	if items == nil {
		items = make([]AdminPromoItem, 0)
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"items": items,
	})
}

func (h *AdminHandlers) handleUpdatePromo(w http.ResponseWriter, r *http.Request) {
	caller, ok := h.authorize(w, r)
	if !ok {
		return
	}
	ctrl, ok := h.backend.(AdminPromoBackend)
	if !ok || ctrl == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "福利码管理未启用", "SERVICE_UNAVAILABLE")
		return
	}
	promoID := strings.TrimSpace(r.PathValue("id"))
	if promoID == "" {
		writeAPIError(w, http.StatusBadRequest, "缺少福利码 ID", "BAD_REQUEST")
		return
	}
	var req struct {
		Status string  `json:"status"`
		Note   *string `json:"note"`
	}
	if err := decodeJSONBody(r, maxPaymentJSONBody, &req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "请求体 JSON 格式错误", "BAD_REQUEST")
		return
	}
	status := strings.ToLower(strings.TrimSpace(req.Status))
	if status != "active" && status != "disabled" {
		writeAPIError(w, http.StatusBadRequest, `status 仅支持 "active" 或 "disabled"`, "BAD_REQUEST")
		return
	}
	operatorID := strings.TrimSpace(caller.UserID)
	if operatorID == "" {
		operatorID = "dev_admin"
	}
	promo, err := ctrl.UpdatePromo(r.Context(), promoID, status, req.Note, operatorID)
	if err != nil {
		switch {
		case errors.Is(err, ErrPromoNotFound):
			writeAPIError(w, http.StatusNotFound, "福利码不存在", "PROMO_NOT_FOUND")
		case errors.Is(err, ErrInvalidArgument):
			writeAPIError(w, http.StatusBadRequest, err.Error(), "BAD_REQUEST")
		default:
			writeAPIError(w, http.StatusInternalServerError, "更新福利码失败: "+err.Error(), "INTERNAL_ERROR")
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":    true,
		"promo": promo,
	})
}

func parseFlexibleTime(raw json.RawMessage) (*time.Time, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || bytes.Equal(trimmed, []byte(`""`)) {
		return nil, nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return nil, err
		}
		s = strings.TrimSpace(s)
		if s == "" {
			return nil, nil
		}
		layouts := []string{
			time.RFC3339Nano,
			time.RFC3339,
			"2006-01-02T15:04:05",
			"2006-01-02T15:04",
			"2006-01-02 15:04:05",
			"2006-01-02",
		}
		for _, layout := range layouts {
			if t, err := time.Parse(layout, s); err == nil {
				if layout == "2006-01-02" {
					t = time.Date(t.Year(), t.Month(), t.Day(), 23, 59, 59, 0, beijingLoc).UTC()
				} else {
					t = t.UTC()
				}
				return &t, nil
			}
		}
		return nil, errors.New("unsupported time string")
	}
	var unix int64
	if err := json.Unmarshal(trimmed, &unix); err != nil {
		return nil, err
	}
	if unix <= 0 {
		return nil, nil
	}
	t := time.Unix(unix, 0).UTC()
	return &t, nil
}

func decodeOptionalJSONBody(r *http.Request, limit int64, dst any) error {
	if r.Body == nil {
		return nil
	}
	defer r.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		return err
	}
	if int64(len(raw)) > limit {
		return errors.New("request body too large")
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, dst)
}

func writeAdminAdjustError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrNegativeBalance), errors.Is(err, ErrInvalidArgument):
		writeAPIError(w, http.StatusBadRequest, err.Error(), "BAD_REQUEST")
	case errors.Is(err, ErrUserNotFound):
		writeAPIError(w, http.StatusNotFound, "用户不存在", "NOT_FOUND")
	default:
		lower := strings.ToLower(err.Error())
		if strings.Contains(lower, "negative") || strings.Contains(lower, "insufficient") || strings.Contains(lower, "check constraint") {
			writeAPIError(w, http.StatusBadRequest, err.Error(), "BAD_REQUEST")
			return
		}
		if strings.Contains(lower, "not found") {
			writeAPIError(w, http.StatusNotFound, err.Error(), "NOT_FOUND")
			return
		}
		writeAPIError(w, http.StatusInternalServerError, "积分调账失败", "INTERNAL_ERROR")
	}
}

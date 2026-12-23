package payment

import (
	"context"
	"errors"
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

// AdminOverview 是 GET /api/admin/overview 的响应结构（对齐 docs/phase2-spec.md §2.5）。
type AdminOverview struct {
	UsersTotal      int            `json:"users_total"`
	ActiveSubs      int            `json:"active_subs"`
	JobsTotal       int            `json:"jobs_total"`
	JobsToday       int            `json:"jobs_today"`
	JobsByStatus    map[string]int `json:"jobs_by_status"`
	QueueDepth      int            `json:"queue_depth"`
	InFlightJobs    int            `json:"inflight_jobs"`
	RevenueFenTotal int64          `json:"revenue_fen_total"`
	RevenueFenToday int64          `json:"revenue_fen_today"`
	PaidOrdersTotal int            `json:"paid_orders_total"`
	WorkerOnline    bool           `json:"worker_online"`
	ActiveWorkers   int            `json:"active_workers"`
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
	WorkerID     string    `json:"worker_id,omitempty"`
	Error        string    `json:"error,omitempty"`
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
	UpdateUserStatus(ctx context.Context, userID, status string) (newStatus string, revokedSessions int64, err error)
	UpdateUserRole(ctx context.Context, userID, role string) (newRole string, err error)
}

// AdminHandlers 提供 /api/admin/* 轻量管理后台接口。
type AdminHandlers struct {
	backend     AdminBackend
	orderStore  *Store
	idProvider  IdentityProvider
	authEnabled bool
	devOpen     bool
	nowFunc     func() time.Time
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
	mux.HandleFunc("GET /api/admin/orders", h.handleListOrders)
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
	newStatus, revoked, err := ctrl.UpdateUserStatus(r.Context(), userID, status)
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
		Role string `json:"role"`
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
	newRole, err := ctrl.UpdateUserRole(r.Context(), userID, role)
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

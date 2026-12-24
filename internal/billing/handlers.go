package billing

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/j9kkk/dotamoment/internal/auth"
)

const maxBillingBodyBytes = 64 << 10 // 64 KiB

// HandlerDeps 注入计费接口所需的外部上下文依赖（由 Wave 2 装配）。
type HandlerDeps struct {
	AuthEnabled     bool
	IdentityFromReq func(r *http.Request) auth.Identity
	HasMasterTape   func(matchID, steam32ID int64) bool
	HasMatchPreview func(matchID, steam32ID int64) bool
	GetMatchPreview func(matchID, steam32ID int64) (MatchPreviewMeta, bool)
	GetGuestQuota   func(r *http.Request, id auth.Identity) (auth.GuestQuotaStatus, error)
	EstimateQueue   func(priority int, matchID, steam32ID int64, templateID string, hasMasterTape bool) *QueueEstimate
	OnPromoRedeemed func(r *http.Request, userID string, res *PromoRedeemResult)
}

// Handlers 提供 /api/billing/plans、/balance、/ledger、/estimate HTTP 接口。
type Handlers struct {
	store  *Store
	policy *PolicyEngine
	deps   HandlerDeps
}

// NewHandlers 构造计费与账本 HTTP 处理器。
func NewHandlers(store *Store, policy *PolicyEngine, deps HandlerDeps) *Handlers {
	return &Handlers{
		store:  store,
		policy: policy,
		deps:   deps,
	}
}

// Register 在 ServeMux 上注册计费与账本路由。
func (h *Handlers) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/billing/plans", h.handlePlans)
	mux.HandleFunc("GET /api/billing/balance", h.handleBalance)
	mux.HandleFunc("GET /api/billing/ledger", h.handleLedger)
	mux.HandleFunc("POST /api/billing/estimate", h.handleEstimate)
	mux.HandleFunc("POST /api/promo/redeem", h.handleRedeemPromo)
}

func (h *Handlers) identity(r *http.Request) auth.Identity {
	if h.deps.IdentityFromReq != nil {
		return h.deps.IdentityFromReq(r)
	}
	return auth.IdentityFromContext(r.Context())
}

func (h *Handlers) handlePlans(w http.ResponseWriter, r *http.Request) {
	writeBillingJSON(w, http.StatusOK, map[string]any{
		"plans":   h.policy.Catalog(),
		"pricing": h.policy.Pricing().Summary(),
	})
}

func (h *Handlers) handleBalance(w http.ResponseWriter, r *http.Request) {
	id := h.identity(r)
	if !id.Authenticated || id.User == nil {
		writeBillingErr(w, http.StatusUnauthorized, "请先登录", "UNAUTHORIZED")
		return
	}
	acc, err := h.store.GetAccount(id.User.ID)
	if err != nil {
		writeBillingErr(w, http.StatusInternalServerError, "查询积分余额失败", "INTERNAL_ERROR")
		return
	}
	sub, err := h.store.GetActiveSubscription(id.User.ID)
	if err != nil {
		writeBillingErr(w, http.StatusInternalServerError, "查询订阅状态失败", "INTERNAL_ERROR")
		return
	}
	writeBillingJSON(w, http.StatusOK, map[string]any{
		"user_id":           acc.UserID,
		"balance":           acc.Balance,
		"frozen":            acc.Frozen,
		"unlimited_credits": id.IsAdmin(),
		"total_earned":      acc.TotalEarned,
		"total_spent":       acc.TotalSpent,
		"subscription":      sub,
	})
}

func (h *Handlers) handleLedger(w http.ResponseWriter, r *http.Request) {
	id := h.identity(r)
	if !id.Authenticated || id.User == nil {
		writeBillingErr(w, http.StatusUnauthorized, "请先登录", "UNAUTHORIZED")
		return
	}
	limit := parseQueryInt(r, "limit", 30)
	if limit <= 0 {
		limit = 30
	}
	if limit > 100 {
		limit = 100
	}
	offset := parseQueryInt(r, "offset", 0)
	if offset < 0 {
		offset = 0
	}
	items, total, err := h.store.ListLedger(id.User.ID, limit, offset)
	if err != nil {
		writeBillingErr(w, http.StatusInternalServerError, "查询积分流水失败", "INTERNAL_ERROR")
		return
	}
	writeBillingJSON(w, http.StatusOK, map[string]any{
		"items":  items,
		"total":  total,
		"limit":  limit,
		"offset": offset,
	})
}

type estimateReq struct {
	MatchID     int64           `json:"match_id"`
	Steam32ID   int64           `json:"steam32_id"`
	TemplateID  string          `json:"template_id"`
	Quality     string          `json:"quality"`
	BGM         string          `json:"bgm"`
	Watermark   *bool           `json:"watermark"`
	CustomTag   string          `json:"custom_tag"`
	CustomClips []ClipTimeRange `json:"custom_clips"`
	ClipSource  string          `json:"clip_source"`
}

func (h *Handlers) handleEstimate(w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()
	var req estimateReq
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBillingBodyBytes)).Decode(&req); err != nil {
		writeBillingErr(w, http.StatusBadRequest, "请求 JSON 格式错误", "BAD_REQUEST")
		return
	}

	clipSource := ResolveEffectiveClipSource(
		req.MatchID,
		req.Steam32ID,
		req.ClipSource,
		req.CustomClips,
		h.deps.GetMatchPreview,
		h.deps.HasMatchPreview,
	)

	id := h.identity(r)
	in := PolicyInput{
		AuthEnabled: h.deps.AuthEnabled,
		Identity:    id,
		TemplateID:  req.TemplateID,
		Quality:     req.Quality,
		BGM:         req.BGM,
		Watermark:   req.Watermark,
		CustomTag:   req.CustomTag,
		CustomClips: len(req.CustomClips),
		ClipSource:  clipSource,
	}
	if h.deps.HasMasterTape != nil && req.MatchID > 0 && req.Steam32ID > 0 {
		in.HasMasterTape = h.deps.HasMasterTape(req.MatchID, req.Steam32ID)
	}

	if h.deps.AuthEnabled {
		if id.Authenticated && id.User != nil && h.store != nil {
			if acc, err := h.store.GetAccount(id.User.ID); err == nil && acc != nil {
				in.Balance = acc.Balance
			}
			if sub, err := h.store.GetActiveSubscription(id.User.ID); err == nil {
				in.Subscription = sub
			}
		} else if !id.Authenticated && h.deps.GetGuestQuota != nil {
			if q, err := h.deps.GetGuestQuota(r, id); err == nil {
				in.GuestQuota = q
			}
		}
	}

	decision := h.policy.EvaluatePolicy(in)
	if h.deps.EstimateQueue != nil {
		decision.QueueEstimate = h.deps.EstimateQueue(
			decision.Priority,
			req.MatchID,
			req.Steam32ID,
			req.TemplateID,
			decision.HasMasterTape,
		)
	}
	writeBillingJSON(w, http.StatusOK, decision)
}

func (h *Handlers) handleRedeemPromo(w http.ResponseWriter, r *http.Request) {
	id := h.identity(r)
	if !id.Authenticated || id.User == nil {
		writeBillingErr(w, http.StatusUnauthorized, "请先登录后兑换福利码", "UNAUTHORIZED")
		return
	}
	if h.store == nil {
		writeBillingErr(w, http.StatusServiceUnavailable, "计费服务未就绪", "SERVICE_UNAVAILABLE")
		return
	}
	defer r.Body.Close()
	var req struct {
		Code string `json:"code"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBillingBodyBytes)).Decode(&req); err != nil {
		writeBillingErr(w, http.StatusBadRequest, "请求 JSON 格式错误", "BAD_REQUEST")
		return
	}
	if NormalizePromoCode(req.Code) == "" {
		writeBillingErr(w, http.StatusBadRequest, "福利码不能为空", "BAD_REQUEST")
		return
	}

	res, err := h.store.RedeemPromo(id.User.ID, req.Code)
	if err != nil {
		switch {
		case errors.Is(err, ErrPromoNotFound):
			writeBillingErr(w, http.StatusNotFound, "福利码不存在", "PROMO_NOT_FOUND")
		case errors.Is(err, ErrPromoDisabled):
			writeBillingErr(w, http.StatusBadRequest, "该福利码已停用", "PROMO_DISABLED")
		case errors.Is(err, ErrPromoExpired):
			writeBillingErr(w, http.StatusBadRequest, "该福利码已过期", "PROMO_EXPIRED")
		case errors.Is(err, ErrPromoExhausted):
			writeBillingErr(w, http.StatusConflict, "该福利码已被领完", "PROMO_EXHAUSTED")
		case errors.Is(err, ErrPromoAlreadyRedeemed):
			writeBillingErr(w, http.StatusConflict, "您已兑换过该福利码", "PROMO_ALREADY_REDEEMED")
		case errors.Is(err, ErrPromoInvalid):
			writeBillingErr(w, http.StatusBadRequest, "福利码参数无效", "BAD_REQUEST")
		default:
			writeBillingErr(w, http.StatusInternalServerError, "兑换福利码失败", "INTERNAL_ERROR")
		}
		return
	}
	if h.deps.OnPromoRedeemed != nil {
		h.deps.OnPromoRedeemed(r, id.User.ID, res)
	}
	writeBillingJSON(w, http.StatusOK, res)
}

func parseQueryInt(r *http.Request, key string, def int) int {
	raw := r.URL.Query().Get(key)
	if raw == "" {
		return def
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return def
	}
	return v
}

func writeBillingJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeBillingErr(w http.ResponseWriter, status int, msg, code string) {
	writeBillingJSON(w, status, APIError{
		Error: msg,
		Code:  code,
	})
}

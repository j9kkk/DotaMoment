package auth

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"
)

const (
	maxAuthBodyBytes     = 64 << 10 // 64 KiB
	defaultRewardInviter = 20
	defaultRewardInvitee = 10
	oauthStateExpireSec  = 600
)

// BillingSummary 由 Wave 2 注入，供 GET /api/auth/me 返回余额、冻结与订阅状态。
type BillingSummary struct {
	Balance      int
	Frozen       int
	Subscription any
}

// ReferralStats 表示用户邀请统计数据（供 GET /api/me/referral 返回）。
type ReferralStats struct {
	InvitedCount       int `json:"invited_count"`
	RewardedCount      int `json:"rewarded_count"`
	TotalEarnedCredits int `json:"total_earned_credits"`
}

// HandlerDeps 注入跨包可选回调，保持 internal/auth 与 internal/billing 解耦。
type HandlerDeps struct {
	PaymentProvider     string // "sandbox" | "wechat_v3"，默认 "sandbox"
	NotifyProvider      string // "sandbox" | "wechat" | "noop"（Phase 3 可选）
	SubscribeTemplateID string // 默认微信订阅消息模板 ID（Phase 3 可选）
	RewardInviter       int    // 默认 20
	RewardInvitee       int    // 默认 10
	WeChat              *WeChatClient
	GetBillingSummary   func(userID string) (*BillingSummary, error)
	OnUserLogin         func(ctx context.Context, guestOwnerKey, userID string) error
	OnNewUser           func(ctx context.Context, userID string) error
	OnUserRegistered    func(ctx context.Context, userID, clientType string)
	GrantDevCredits     func(ctx context.Context, userID string, credits int, idemKey string) error
	ReferralStats       func(userID string) (*ReferralStats, error)
	BindReferral        func(inviterID, inviteeID string) error
}

// Handlers 提供 /api/auth/* 与 /api/me/* HTTP 接口。
type Handlers struct {
	store  *Store
	cfg    Config
	deps   HandlerDeps
	wechat *WeChatClient
	secret []byte
	now    func() time.Time
}

// NewHandlers 构造账号与个人中心 HTTP 处理器。
func NewHandlers(store *Store, cfg Config, deps HandlerDeps) *Handlers {
	secret := strings.TrimSpace(cfg.SessionSecret)
	if secret == "" && store != nil {
		secret = store.SessionSecret()
	}
	if secret == "" {
		secret = GenerateEphemeralSecret()
	}
	wc := deps.WeChat
	if wc == nil {
		wc = NewWeChatClient(cfg)
	}
	return &Handlers{
		store:  store,
		cfg:    cfg,
		deps:   deps,
		wechat: wc,
		secret: []byte(secret),
		now:    time.Now,
	}
}

// SetClock 覆盖当前时间源（单测用）。
func (h *Handlers) SetClock(fn func() time.Time) {
	if fn == nil {
		h.now = time.Now
		return
	}
	h.now = fn
}

// Register 在 ServeMux 上注册 /api/auth/* 与 /api/me/* 路由。
func (h *Handlers) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/auth/me", h.handleMe)
	mux.HandleFunc("POST /api/auth/dev-login", h.handleDevLogin)
	mux.HandleFunc("GET /api/auth/wechat/qr", h.handleWeChatQR)
	mux.HandleFunc("GET /api/auth/wechat/callback", h.handleWeChatCallback)
	mux.HandleFunc("POST /api/auth/wechat/miniprogram", h.handleWeChatMiniprogram)
	mux.HandleFunc("POST /api/auth/logout", h.handleLogout)
	mux.HandleFunc("PATCH /api/me/steam32", h.handleUpdateSteam32)
	mux.HandleFunc("GET /api/me/referral", h.handleGetReferral)
	mux.HandleFunc("POST /api/me/referral/bind", h.handleBindReferral)
}

type authFeaturesResp struct {
	DevLoginEnabled     bool   `json:"dev_login_enabled"`
	WeChatWebEnabled    bool   `json:"wechat_web_enabled"`
	WeChatMPEnabled     bool   `json:"wechat_mp_enabled"`
	PaymentProvider     string `json:"payment_provider"`
	NotifyProvider      string `json:"notify_provider,omitempty"`
	SubscribeTemplateID string `json:"subscribe_template_id,omitempty"`
}

type authMeResp struct {
	AuthEnabled   bool             `json:"auth_enabled"`
	Authenticated bool             `json:"authenticated"`
	IsGuest       bool             `json:"is_guest"`
	GuestID       string           `json:"guest_id"`
	User          *User            `json:"user"`
	Balance       int              `json:"balance"`
	Frozen        int              `json:"frozen"`
	Subscription  any              `json:"subscription"`
	GuestQuota    GuestQuotaStatus `json:"guest_quota"`
	Features      authFeaturesResp `json:"features"`
}

func (h *Handlers) handleMe(w http.ResponseWriter, r *http.Request) {
	id := IdentityFromContext(r.Context())
	if !id.Authenticated && !id.IsGuest {
		id.IsGuest = true
	}

	provider := strings.TrimSpace(h.deps.PaymentProvider)
	if provider == "" {
		provider = "sandbox"
	}

	resp := authMeResp{
		AuthEnabled:   h.cfg.Enabled,
		Authenticated: id.Authenticated,
		IsGuest:       id.IsGuest,
		GuestID:       id.GuestID,
		User:          id.User,
		Features: authFeaturesResp{
			DevLoginEnabled:     h.cfg.DevLoginEnabled,
			WeChatWebEnabled:    h.wechat.WebEnabled(),
			WeChatMPEnabled:     h.wechat.MPEnabled(),
			PaymentProvider:     provider,
			NotifyProvider:      strings.TrimSpace(h.deps.NotifyProvider),
			SubscribeTemplateID: strings.TrimSpace(h.deps.SubscribeTemplateID),
		},
	}

	if id.Authenticated && id.User != nil && h.deps.GetBillingSummary != nil {
		if sum, err := h.deps.GetBillingSummary(id.User.ID); err == nil && sum != nil {
			resp.Balance = sum.Balance
			resp.Frozen = sum.Frozen
			resp.Subscription = sum.Subscription
		}
	}

	if h.store != nil {
		clientIP := extractClientIP(r, h.cfg.TrustProxyHeaders)
		if q, err := h.store.GetGuestQuota(id.GuestID, clientIP, h.now()); err == nil {
			resp.GuestQuota = q
		}
	}

	writeAuthJSON(w, http.StatusOK, resp)
}

type devLoginReq struct {
	Username       string `json:"username"`
	Nickname       string `json:"nickname"`
	Role           string `json:"role"`
	Steam32ID      int64  `json:"steam32_id"`
	InitialCredits int    `json:"initial_credits"`
}

func (h *Handlers) handleDevLogin(w http.ResponseWriter, r *http.Request) {
	if !h.cfg.DevLoginEnabled {
		writeAuthError(w, http.StatusForbidden, "开发快捷登录未启用", "FORBIDDEN")
		return
	}
	var req devLoginReq
	if err := decodeJSONBody(r, &req); err != nil {
		writeAuthError(w, http.StatusBadRequest, "请求 JSON 格式错误", "BAD_REQUEST")
		return
	}
	username := strings.TrimSpace(req.Username)
	if username == "" {
		username = strings.TrimSpace(req.Nickname)
	}
	if username == "" {
		writeAuthError(w, http.StatusBadRequest, "username 不能为空", "BAD_REQUEST")
		return
	}
	if req.InitialCredits < 0 {
		writeAuthError(w, http.StatusBadRequest, "initial_credits 不能为负数", "BAD_REQUEST")
		return
	}
	if req.Role != "" && req.Role != RoleUser && req.Role != RoleAdmin {
		writeAuthError(w, http.StatusBadRequest, `role 仅支持 "user" 或 "admin"`, "BAD_REQUEST")
		return
	}
	if req.Steam32ID < 0 || req.Steam32ID > maxSteam32ID {
		writeAuthError(w, http.StatusBadRequest, "steam32_id 必须在 0..4294967295 范围内", "BAD_REQUEST")
		return
	}

	user, created, err := h.store.UpsertDevUser(username, req.Nickname, req.Role, req.Steam32ID)
	if err != nil {
		writeAuthError(w, http.StatusInternalServerError, "创建开发用户失败", "INTERNAL_ERROR")
		return
	}

	if created {
		if h.deps.OnNewUser != nil {
			if err := h.deps.OnNewUser(r.Context(), user.ID); err != nil {
				slog.Warn("auth dev-login OnNewUser failed", "user_id", user.ID, "error", err)
			}
		}
		if h.deps.OnUserRegistered != nil {
			h.deps.OnUserRegistered(r.Context(), user.ID, ClientTypeDev)
		}
		if req.InitialCredits > 0 && h.deps.GrantDevCredits != nil {
			if err := h.deps.GrantDevCredits(r.Context(), user.ID, req.InitialCredits, "dev_init:"+user.ID); err != nil {
				slog.Warn("auth dev-login GrantDevCredits failed", "user_id", user.ID, "error", err)
			}
		}
	}

	h.migrateGuestOnLogin(r, user.ID)

	rawToken, _, expiresAt, err := h.store.CreateSession(
		user.ID,
		ClientTypeDev,
		r.UserAgent(),
		extractClientIP(r, h.cfg.TrustProxyHeaders),
	)
	if err != nil {
		writeAuthError(w, http.StatusInternalServerError, "创建会话失败", "INTERNAL_ERROR")
		return
	}
	h.setSessionCookie(w, rawToken, expiresAt)

	writeAuthJSON(w, http.StatusOK, map[string]any{
		"token":      rawToken,
		"expires_at": expiresAt.UTC().Format(time.RFC3339),
		"user":       user,
	})
}

func (h *Handlers) handleWeChatQR(w http.ResponseWriter, r *http.Request) {
	if !h.wechat.WebEnabled() {
		writeAuthError(w, http.StatusServiceUnavailable, "尚未配置微信开放平台网页应用（WECHAT_WEB_APP_ID）", "")
		return
	}
	returnTo := SanitizeReturnTo(r.URL.Query().Get("return_to"))
	state, err := SignOAuthState(returnTo, h.secret, h.now(), oauthStateExpireSec*time.Second)
	if err != nil {
		writeAuthError(w, http.StatusInternalServerError, "签发登录 state 失败", "")
		return
	}
	authorizeURL, err := h.wechat.AuthorizeURL(state)
	if err != nil {
		writeAuthError(w, http.StatusServiceUnavailable, "尚未配置微信开放平台网页应用（WECHAT_WEB_APP_ID）", "")
		return
	}
	writeAuthJSON(w, http.StatusOK, map[string]any{
		"authorize_url": authorizeURL,
		"state":         state,
		"expires_in":    oauthStateExpireSec,
	})
}

func (h *Handlers) handleWeChatCallback(w http.ResponseWriter, r *http.Request) {
	state := strings.TrimSpace(r.URL.Query().Get("state"))
	returnTo, err := VerifyOAuthState(state, h.secret, h.now())
	if err != nil {
		writeAuthError(w, http.StatusBadRequest, "无效或已过期的微信登录 state", "INVALID_STATE")
		return
	}
	code := strings.TrimSpace(r.URL.Query().Get("code"))
	if code == "" {
		writeAuthError(w, http.StatusBadRequest, "缺少微信授权 code", "BAD_REQUEST")
		return
	}
	if !h.wechat.WebEnabled() {
		writeAuthError(w, http.StatusServiceUnavailable, "尚未配置微信开放平台网页应用（WECHAT_WEB_APP_ID）", "")
		return
	}

	info, err := h.wechat.ExchangeWebCode(r.Context(), code)
	if err != nil {
		writeAuthError(w, http.StatusBadGateway, "微信授权登录失败: "+err.Error(), "WECHAT_ERROR")
		return
	}

	user, created, err := h.store.UpsertWeChatWebUser(info.UnionID, info.OpenID, info.Nickname, info.AvatarURL)
	if err != nil {
		writeAuthError(w, http.StatusInternalServerError, "保存微信用户失败", "INTERNAL_ERROR")
		return
	}
	if user.Status != StatusActive {
		writeAuthError(w, http.StatusForbidden, "账号已被停用", "FORBIDDEN")
		return
	}

	if created {
		if h.deps.OnNewUser != nil {
			if err := h.deps.OnNewUser(r.Context(), user.ID); err != nil {
				slog.Warn("auth wechat callback OnNewUser failed", "user_id", user.ID, "error", err)
			}
		}
		if h.deps.OnUserRegistered != nil {
			h.deps.OnUserRegistered(r.Context(), user.ID, ClientTypeWeb)
		}
	}
	h.migrateGuestOnLogin(r, user.ID)

	rawToken, _, expiresAt, err := h.store.CreateSession(
		user.ID,
		ClientTypeWeb,
		r.UserAgent(),
		extractClientIP(r, h.cfg.TrustProxyHeaders),
	)
	if err != nil {
		writeAuthError(w, http.StatusInternalServerError, "创建会话失败", "INTERNAL_ERROR")
		return
	}
	h.setSessionCookie(w, rawToken, expiresAt)
	http.Redirect(w, r, SanitizeReturnTo(returnTo), http.StatusFound)
}

type wechatMPReq struct {
	Code         string `json:"code"`
	Nickname     string `json:"nickname"`
	AvatarURL    string `json:"avatar_url"`
	ReferralCode string `json:"referral_code"`
}

func (h *Handlers) handleWeChatMiniprogram(w http.ResponseWriter, r *http.Request) {
	if !h.wechat.MPEnabled() {
		writeAuthError(w, http.StatusServiceUnavailable, "尚未配置微信小程序（WECHAT_MP_APP_ID）", "")
		return
	}
	var req wechatMPReq
	if err := decodeJSONBody(r, &req); err != nil {
		writeAuthError(w, http.StatusBadRequest, "请求 JSON 格式错误", "BAD_REQUEST")
		return
	}
	code := strings.TrimSpace(req.Code)
	if code == "" {
		writeAuthError(w, http.StatusBadRequest, "code 不能为空", "BAD_REQUEST")
		return
	}

	sess, err := h.wechat.Code2Session(r.Context(), code)
	if err != nil {
		writeAuthError(w, http.StatusBadGateway, "微信小程序登录失败: "+err.Error(), "WECHAT_ERROR")
		return
	}

	user, created, err := h.store.UpsertWeChatMPUser(sess.UnionID, sess.OpenID, req.Nickname, req.AvatarURL)
	if err != nil {
		writeAuthError(w, http.StatusInternalServerError, "保存小程序用户失败", "INTERNAL_ERROR")
		return
	}
	if user.Status != StatusActive {
		writeAuthError(w, http.StatusForbidden, "账号已被停用", "FORBIDDEN")
		return
	}

	if created {
		if h.deps.OnNewUser != nil {
			if err := h.deps.OnNewUser(r.Context(), user.ID); err != nil {
				slog.Warn("auth wechat mp OnNewUser failed", "user_id", user.ID, "error", err)
			}
		}
		if h.deps.OnUserRegistered != nil {
			h.deps.OnUserRegistered(r.Context(), user.ID, ClientTypeMiniprogram)
		}
	}
	if refCode := strings.TrimSpace(req.ReferralCode); refCode != "" && user.ReferredBy == "" {
		if inviter, berr := h.store.BindReferrer(user.ID, refCode); berr == nil && inviter != nil {
			user.ReferredBy = inviter.ID
			if h.deps.BindReferral != nil {
				_ = h.deps.BindReferral(inviter.ID, user.ID)
			}
		}
	}

	rawToken, _, expiresAt, err := h.store.CreateSession(
		user.ID,
		ClientTypeMiniprogram,
		r.UserAgent(),
		extractClientIP(r, h.cfg.TrustProxyHeaders),
	)
	if err != nil {
		writeAuthError(w, http.StatusInternalServerError, "创建会话失败", "INTERNAL_ERROR")
		return
	}
	writeAuthJSON(w, http.StatusOK, map[string]any{
		"token":       rawToken,
		"expires_at":  expiresAt.UTC().Format(time.RFC3339),
		"user":        user,
		"is_new_user": created,
	})
}

func (h *Handlers) handleLogout(w http.ResponseWriter, r *http.Request) {
	if h.store != nil {
		id := IdentityFromContext(r.Context())
		if id.TokenHash != "" {
			_ = h.store.DeleteSessionByHash(id.TokenHash)
		}
		if bearer := extractBearerToken(r); bearer != "" {
			_ = h.store.DeleteSessionByToken(bearer)
		}
		if c, err := r.Cookie(SessionCookieName); err == nil && strings.TrimSpace(c.Value) != "" {
			_ = h.store.DeleteSessionByToken(c.Value)
		}
	}
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		Expires:  time.Unix(0, 0).UTC(),
		HttpOnly: true,
		Secure:   h.cfg.CookieSecure,
		SameSite: http.SameSiteLaxMode,
	})
	writeAuthJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (h *Handlers) handleUpdateSteam32(w http.ResponseWriter, r *http.Request) {
	id := IdentityFromContext(r.Context())
	if !id.Authenticated || id.User == nil {
		writeAuthError(w, http.StatusUnauthorized, "请先登录", "UNAUTHORIZED")
		return
	}
	var req struct {
		Steam32ID int64 `json:"steam32_id"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeAuthError(w, http.StatusBadRequest, "请求 JSON 格式错误", "BAD_REQUEST")
		return
	}
	if req.Steam32ID < 0 || req.Steam32ID > maxSteam32ID {
		writeAuthError(w, http.StatusBadRequest, "steam32_id 必须在 0..4294967295 范围内", "BAD_REQUEST")
		return
	}
	if err := h.store.UpdateSteam32(id.User.ID, req.Steam32ID); err != nil {
		if errors.Is(err, ErrInvalidSteam32ID) {
			writeAuthError(w, http.StatusBadRequest, "steam32_id 非法", "BAD_REQUEST")
			return
		}
		writeAuthError(w, http.StatusInternalServerError, "更新 Steam32 ID 失败", "INTERNAL_ERROR")
		return
	}
	writeAuthJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"steam32_id": req.Steam32ID,
	})
}

func (h *Handlers) handleGetReferral(w http.ResponseWriter, r *http.Request) {
	id := IdentityFromContext(r.Context())
	if !id.Authenticated || id.User == nil {
		writeAuthError(w, http.StatusUnauthorized, "请先登录", "UNAUTHORIZED")
		return
	}
	u, err := h.store.GetUserByID(id.User.ID)
	if err != nil {
		writeAuthError(w, http.StatusInternalServerError, "查询用户信息失败", "INTERNAL_ERROR")
		return
	}
	shareURL := "/?ref=" + u.ReferralCode
	if h.cfg.PublicBaseURL != "" {
		shareURL = strings.TrimRight(h.cfg.PublicBaseURL, "/") + "/?ref=" + u.ReferralCode
	}
	stats := ReferralStats{}
	if h.deps.ReferralStats != nil {
		if st, serr := h.deps.ReferralStats(u.ID); serr == nil && st != nil {
			stats = *st
		}
	}
	rewardInviter := h.deps.RewardInviter
	if rewardInviter <= 0 {
		rewardInviter = defaultRewardInviter
	}
	rewardInvitee := h.deps.RewardInvitee
	if rewardInvitee <= 0 {
		rewardInvitee = defaultRewardInvitee
	}
	writeAuthJSON(w, http.StatusOK, map[string]any{
		"referral_code":  u.ReferralCode,
		"share_url":      shareURL,
		"referred_by":    u.ReferredBy,
		"reward_inviter": rewardInviter,
		"reward_invitee": rewardInvitee,
		"stats":          stats,
	})
}

func (h *Handlers) handleBindReferral(w http.ResponseWriter, r *http.Request) {
	id := IdentityFromContext(r.Context())
	if !id.Authenticated || id.User == nil {
		writeAuthError(w, http.StatusUnauthorized, "请先登录", "UNAUTHORIZED")
		return
	}
	var req struct {
		ReferralCode string `json:"referral_code"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeAuthError(w, http.StatusBadRequest, "请求 JSON 格式错误", "BAD_REQUEST")
		return
	}
	code := strings.TrimSpace(req.ReferralCode)
	if code == "" {
		writeAuthError(w, http.StatusBadRequest, "邀请码不能为空", "BAD_REQUEST")
		return
	}

	inviter, err := h.store.BindReferrer(id.User.ID, code)
	if err != nil {
		switch {
		case errors.Is(err, ErrReferralNotFound):
			writeAuthError(w, http.StatusNotFound, "邀请码不存在", "REFERRAL_NOT_FOUND")
		case errors.Is(err, ErrSelfReferral):
			writeAuthError(w, http.StatusConflict, "不能绑定自己的邀请码", "SELF_REFERRAL")
		case errors.Is(err, ErrAlreadyReferred):
			writeAuthError(w, http.StatusConflict, "您已绑定过邀请人，无法重复绑定", "ALREADY_REFERRED")
		default:
			writeAuthError(w, http.StatusInternalServerError, "绑定邀请码失败", "INTERNAL_ERROR")
		}
		return
	}

	if h.deps.BindReferral != nil {
		if err := h.deps.BindReferral(inviter.ID, id.User.ID); err != nil {
			slog.Warn("auth BindReferral callback failed", "inviter", inviter.ID, "invitee", id.User.ID, "error", err)
		}
	}

	writeAuthJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"inviter_user_id":  inviter.ID,
		"inviter_nickname": inviter.Nickname,
	})
}

func (h *Handlers) setSessionCookie(w http.ResponseWriter, rawToken string, expiresAt time.Time) {
	maxAge := int(time.Until(expiresAt).Seconds())
	if maxAge <= 0 {
		maxAge = h.cfg.SessionTTLDays * 24 * 60 * 60
	}
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    rawToken,
		Path:     "/",
		Expires:  expiresAt.UTC(),
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   h.cfg.CookieSecure,
		SameSite: http.SameSiteLaxMode,
	})
}

func (h *Handlers) migrateGuestOnLogin(r *http.Request, userID string) {
	if h.deps.OnUserLogin == nil {
		return
	}
	c, err := r.Cookie(GuestCookieName)
	if err != nil {
		return
	}
	gid, ok := VerifyGuestCookie(c.Value, h.secret)
	if !ok || gid == "" {
		return
	}
	if err := h.deps.OnUserLogin(r.Context(), "guest:"+gid, userID); err != nil {
		slog.Warn("auth OnUserLogin guest migration failed", "guest_id", gid, "user_id", userID, "error", err)
	}
}

func decodeJSONBody(r *http.Request, dst any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(io.LimitReader(r.Body, maxAuthBodyBytes))
	if err := dec.Decode(dst); err != nil {
		return err
	}
	return nil
}

func extractClientIP(r *http.Request, trustProxy bool) string {
	if r == nil {
		return ""
	}
	if trustProxy {
		if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
			for _, part := range strings.Split(xff, ",") {
				if ip := parseIP(part); ip != "" {
					return ip
				}
			}
		}
		if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" {
			if ip := parseIP(xri); ip != "" {
				return ip
			}
		}
	}
	raw := strings.TrimSpace(r.RemoteAddr)
	if ip := parseIP(raw); ip != "" {
		return ip
	}
	if host, _, err := net.SplitHostPort(raw); err == nil {
		return strings.TrimSpace(host)
	}
	return raw
}

func parseIP(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if host, _, err := net.SplitHostPort(s); err == nil {
		s = host
	}
	s = strings.TrimPrefix(strings.TrimSuffix(s, "]"), "[")
	addr, err := netip.ParseAddr(s)
	if err != nil {
		return ""
	}
	return addr.Unmap().String()
}

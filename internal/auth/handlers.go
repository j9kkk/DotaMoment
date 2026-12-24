package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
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

// ReferralMilestone 描述单档邀请阶梯里程碑的解锁进度（供 GET /api/me/referral 返回）。
type ReferralMilestone struct {
	Key         string     `json:"key"`
	TargetCount int        `json:"target_count"`
	RewardKind  string     `json:"reward_kind"`
	RewardValue int        `json:"reward_value"`
	RewardLabel string     `json:"reward_label"`
	Unlocked    bool       `json:"unlocked"`
	UnlockedAt  *time.Time `json:"unlocked_at,omitempty"`
}

// NextReferralMilestone 描述距离下一档里程碑的剩余目标。
type NextReferralMilestone struct {
	Key         string `json:"key"`
	TargetCount int    `json:"target_count"`
	Remaining   int    `json:"remaining"`
	RewardLabel string `json:"reward_label"`
}

// ReferralStats 表示用户邀请统计数据（供 GET /api/me/referral 返回）。
type ReferralStats struct {
	InvitedCount       int                    `json:"invited_count"`
	RewardedCount      int                    `json:"rewarded_count"`
	TotalEarnedCredits int                    `json:"total_earned_credits"`
	Milestones         []ReferralMilestone    `json:"-"`
	NextMilestone      *NextReferralMilestone `json:"-"`
}

// HandlerDeps 注入跨包可选回调，保持 internal/auth 与 internal/billing 解耦。
type HandlerDeps struct {
	PaymentProvider     string // "sandbox" | "wechat_v3"，默认 "sandbox"
	NotifyProvider      string // "sandbox" | "wechat" | "noop"（Phase 3 可选）
	SubscribeTemplateID string // 默认微信订阅消息模板 ID（Phase 3 可选）
	AdminDevOpen        bool   // ADMIN_DEV_OPEN（开放模式是否暴露管理后台）
	WatcherEnabled      bool   // WATCHER_ENABLED（赛后高光自动监测是否启用）
	StorageBackend      string // 存储后端："local" | "s3"，默认 "local"
	OutputsTTLDays      int    // 本地成片保留天数（0 表示关闭按天过期）
	ClipsTTLDays        int    // 本地母带保留天数（0 表示关闭按天过期）
	RewardInviter       int    // 默认 20
	RewardInvitee       int    // 默认 10
	WeChat            *WeChatClient
	Mailer            EmailSender
	Audit             func(actorID, targetUserID, action, result, clientIP, userAgent, detail string)
	ExtraRegister     func(mux *http.ServeMux)
	GetBillingSummary func(userID string) (*BillingSummary, error)
	OnUserLogin         func(ctx context.Context, guestOwnerKey, userID string) error
	OnNewUser           func(ctx context.Context, userID string) error
	OnUserRegistered    func(ctx context.Context, userID, clientType string)
	GrantDevCredits     func(ctx context.Context, userID string, credits int, idemKey string) error
	ReferralStats       func(userID string) (*ReferralStats, error)
	BindReferral        func(inviterID, inviteeID string) error
}

// Handlers 提供 /api/auth/* 与 /api/me/* HTTP 接口。
type Handlers struct {
	store   *Store
	cfg     Config
	deps    HandlerDeps
	wechat  *WeChatClient
	mailer  EmailSender
	lockout *LoginLockout
	secret  []byte
	now     func() time.Time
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
	mailer := deps.Mailer
	if mailer == nil {
		mailer = NewEmailSender(cfg)
	}
	return &Handlers{
		store:   store,
		cfg:     cfg,
		deps:    deps,
		wechat:  wc,
		mailer:  mailer,
		lockout: NewLoginLockout(),
		secret:  []byte(secret),
		now:     time.Now,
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

// SetRuntimeFeatures 注入运行时能力开关（供 GET /api/auth/me 同步至前端）。
func (h *Handlers) SetRuntimeFeatures(adminDevOpen, watcherEnabled bool) {
	h.deps.AdminDevOpen = adminDevOpen
	h.deps.WatcherEnabled = watcherEnabled
}

// SetStorageFeatures 注入存储后端与本地清理保留天数配置（供 GET /api/auth/me 同步至前端）。
func (h *Handlers) SetStorageFeatures(storageBackend string, outputsTTLDays, clipsTTLDays int) {
	h.deps.StorageBackend = strings.TrimSpace(storageBackend)
	if outputsTTLDays < 0 {
		outputsTTLDays = 0
	}
	if clipsTTLDays < 0 {
		clipsTTLDays = 0
	}
	h.deps.OutputsTTLDays = outputsTTLDays
	h.deps.ClipsTTLDays = clipsTTLDays
}

// Register 在 ServeMux 上注册 /api/auth/* 与 /api/me/* 路由。
func (h *Handlers) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/auth/me", h.handleMe)
	mux.HandleFunc("POST /api/auth/email/send-code", h.handleSendEmailCode)
	mux.HandleFunc("POST /api/auth/reset-password", h.handleResetPassword)
	mux.HandleFunc("POST /api/auth/register", h.handleEmailRegister)
	mux.HandleFunc("POST /api/auth/login", h.handleEmailLogin)
	mux.HandleFunc("POST /api/auth/dev-login", h.handleDevLogin)
	mux.HandleFunc("GET /api/auth/wechat/qr", h.handleWeChatQR)
	mux.HandleFunc("GET /api/auth/wechat/callback", h.handleWeChatCallback)
	mux.HandleFunc("POST /api/auth/wechat/miniprogram", h.handleWeChatMiniprogram)
	mux.HandleFunc("POST /api/auth/logout", h.handleLogout)
	mux.HandleFunc("PATCH /api/me/email", h.handleUpdateEmail)
	mux.HandleFunc("POST /api/me/password", h.handleUpdatePassword)
	mux.HandleFunc("PATCH /api/me/phone", h.handleUpdatePhone)
	mux.HandleFunc("GET /api/me/wechat/bind-qr", h.handleWeChatBindQR)
	mux.HandleFunc("POST /api/me/wechat/bind-miniprogram", h.handleWeChatBindMiniprogram)
	mux.HandleFunc("DELETE /api/me/wechat", h.handleUnbindWeChat)
	mux.HandleFunc("PATCH /api/me/steam32", h.handleUpdateSteam32)
	mux.HandleFunc("GET /api/me/referral", h.handleGetReferral)
	mux.HandleFunc("POST /api/me/referral/bind", h.handleBindReferral)
	if h.deps.ExtraRegister != nil {
		h.deps.ExtraRegister(mux)
	}
}

type authFeaturesResp struct {
	EmailAuthEnabled    bool   `json:"email_auth_enabled"`
	EmailVerifyRequired bool   `json:"email_verify_required"`
	EmailProvider       string `json:"email_provider"`
	DevLoginEnabled     bool   `json:"dev_login_enabled"`
	WeChatWebEnabled    bool   `json:"wechat_web_enabled"`
	WeChatMPEnabled     bool   `json:"wechat_mp_enabled"`
	PaymentProvider     string `json:"payment_provider"`
	NotifyProvider      string `json:"notify_provider,omitempty"`
	SubscribeTemplateID string `json:"subscribe_template_id,omitempty"`
	AdminDevOpen        bool   `json:"admin_dev_open"`
	WatcherEnabled      bool   `json:"watcher_enabled"`
	StorageBackend      string `json:"storage_backend"`
	OutputsTTLDays      int    `json:"outputs_ttl_days"`
	ClipsTTLDays        int    `json:"clips_ttl_days"`
}

type authMeResp struct {
	AuthEnabled      bool             `json:"auth_enabled"`
	Authenticated    bool             `json:"authenticated"`
	IsGuest          bool             `json:"is_guest"`
	AuthError        string           `json:"auth_error,omitempty"`
	GuestID          string           `json:"guest_id"`
	User             *User            `json:"user"`
	Balance          int              `json:"balance"`
	Frozen           int              `json:"frozen"`
	UnlimitedCredits bool             `json:"unlimited_credits"`
	Subscription     any              `json:"subscription"`
	GuestQuota       GuestQuotaStatus `json:"guest_quota"`
	Features         authFeaturesResp `json:"features"`
}

func (h *Handlers) handleMe(w http.ResponseWriter, r *http.Request) {
	id := IdentityFromContext(r.Context())
	authErr := AuthErrorFromContext(r.Context())
	if !id.Authenticated && !id.IsGuest && authErr != AuthErrorUserBanned {
		id.IsGuest = true
	}

	provider := strings.TrimSpace(h.deps.PaymentProvider)
	if provider == "" {
		provider = "sandbox"
	}
	emailProvider := EmailProviderSandbox
	if h.mailer != nil && strings.TrimSpace(h.mailer.Provider()) != "" {
		emailProvider = strings.TrimSpace(h.mailer.Provider())
	}
	storageBackend := strings.TrimSpace(h.deps.StorageBackend)
	if storageBackend == "" {
		storageBackend = "local"
	}
	outputsTTLDays := h.deps.OutputsTTLDays
	if outputsTTLDays < 0 {
		outputsTTLDays = 0
	}
	clipsTTLDays := h.deps.ClipsTTLDays
	if clipsTTLDays < 0 {
		clipsTTLDays = 0
	}

	resp := authMeResp{
		AuthEnabled:      h.cfg.Enabled,
		Authenticated:    id.Authenticated,
		IsGuest:          id.IsGuest,
		AuthError:        authErr,
		GuestID:          id.GuestID,
		User:             id.User,
		UnlimitedCredits: id.IsAdmin(),
		Features: authFeaturesResp{
			EmailAuthEnabled:    h.cfg.EmailAuthEnabled(),
			EmailVerifyRequired: h.cfg.EmailVerifyRequired,
			EmailProvider:       emailProvider,
			DevLoginEnabled:     h.cfg.DevLoginEnabled,
			WeChatWebEnabled:    h.wechat.WebEnabled(),
			WeChatMPEnabled:     h.wechat.MPEnabled(),
			PaymentProvider:     provider,
			NotifyProvider:      strings.TrimSpace(h.deps.NotifyProvider),
			SubscribeTemplateID: strings.TrimSpace(h.deps.SubscribeTemplateID),
			AdminDevOpen:        h.deps.AdminDevOpen,
			WatcherEnabled:      h.deps.WatcherEnabled,
			StorageBackend:      storageBackend,
			OutputsTTLDays:      outputsTTLDays,
			ClipsTTLDays:        clipsTTLDays,
		},
	}

	if id.Authenticated && id.User != nil && h.deps.GetBillingSummary != nil {
		if sum, err := h.deps.GetBillingSummary(id.User.ID); err == nil && sum != nil {
			resp.Balance = sum.Balance
			resp.Frozen = sum.Frozen
			resp.Subscription = sum.Subscription
		}
	}

	if h.store != nil && authErr != AuthErrorUserBanned {
		clientIP := extractClientIP(r, h.cfg.TrustProxyHeaders)
		if q, err := h.store.GetGuestQuota(id.GuestID, clientIP, h.now()); err == nil {
			resp.GuestQuota = q
		}
	}

	writeAuthJSON(w, http.StatusOK, resp)
}

type sendEmailCodeReq struct {
	Email   string `json:"email"`
	Purpose string `json:"purpose"`
}

func (h *Handlers) handleSendEmailCode(w http.ResponseWriter, r *http.Request) {
	if !h.cfg.EmailAuthEnabled() {
		writeAuthError(w, http.StatusForbidden, "邮箱服务未启用", "FORBIDDEN")
		return
	}
	var req sendEmailCodeReq
	if err := decodeJSONBody(r, &req); err != nil {
		writeAuthError(w, http.StatusBadRequest, "请求 JSON 格式错误", "BAD_REQUEST")
		return
	}
	email, err := NormalizeEmail(req.Email)
	if err != nil {
		writeAuthError(w, http.StatusBadRequest, "请输入有效的邮箱地址", "INVALID_EMAIL")
		return
	}
	purpose := strings.TrimSpace(req.Purpose)
	if !isValidVerifyPurpose(purpose) {
		writeAuthError(w, http.StatusBadRequest, "purpose 仅支持 register / reset_password / bind_email", "BAD_REQUEST")
		return
	}

	switch purpose {
	case VerifyPurposeRegister:
		exists, err := h.store.EmailExists(email)
		if err != nil {
			writeAuthError(w, http.StatusInternalServerError, "校验邮箱状态失败", "INTERNAL_ERROR")
			return
		}
		if exists {
			writeAuthError(w, http.StatusConflict, "该邮箱已被注册，请直接登录", "EMAIL_ALREADY_EXISTS")
			return
		}
	case VerifyPurposeResetPassword:
		exists, err := h.store.EmailExists(email)
		if err != nil {
			writeAuthError(w, http.StatusInternalServerError, "校验邮箱状态失败", "INTERNAL_ERROR")
			return
		}
		if !exists {
			// 防止通过找回密码接口枚举已注册邮箱：未注册时仍返回 200 且不发信。
			writeAuthJSON(w, http.StatusOK, map[string]any{
				"ok":           true,
				"expires_in":   int(verifyCodeTTL.Seconds()),
				"cooldown_sec": verifyCodeCooldownSec,
			})
			return
		}
	case VerifyPurposeBindEmail:
		id := IdentityFromContext(r.Context())
		if !id.Authenticated || id.User == nil {
			writeAuthError(w, http.StatusUnauthorized, "请先登录", "UNAUTHORIZED")
			return
		}
		existing, err := h.store.GetUserByEmail(email)
		if err == nil && existing != nil && existing.ID != id.User.ID {
			writeAuthError(w, http.StatusConflict, "该邮箱已绑定其他账号", "EMAIL_ALREADY_EXISTS")
			return
		}
		if err != nil && !errors.Is(err, ErrUserNotFound) {
			writeAuthError(w, http.StatusInternalServerError, "校验邮箱状态失败", "INTERNAL_ERROR")
			return
		}
	}

	clientIP := extractClientIP(r, h.cfg.TrustProxyHeaders)
	code, retryAfter, err := h.store.CreateVerificationCode(email, purpose, clientIP)
	if err != nil {
		switch {
		case errors.Is(err, ErrInvalidEmail):
			writeAuthError(w, http.StatusBadRequest, "请输入有效的邮箱地址", "INVALID_EMAIL")
		case errors.Is(err, ErrInvalidVerifyPurpose):
			writeAuthError(w, http.StatusBadRequest, "验证码用途非法", "BAD_REQUEST")
		case errors.Is(err, ErrCodeCooldown):
			w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
			writeAuthJSON(w, http.StatusTooManyRequests, map[string]any{
				"error":           "发送过于频繁，请稍后再试",
				"code":            "CODE_COOLDOWN",
				"retry_after_sec": retryAfter,
			})
		case errors.Is(err, ErrCodeRateLimited):
			writeAuthError(w, http.StatusTooManyRequests, "今日验证码发送次数已达上限，请明日再试", "CODE_RATE_LIMITED")
		default:
			writeAuthError(w, http.StatusInternalServerError, "生成验证码失败", "INTERNAL_ERROR")
		}
		return
	}

	if err := h.mailer.SendVerificationCode(r.Context(), email, purpose, code, verifyCodeTTL); err != nil {
		slog.Warn("auth send email verification code failed", "email", email, "purpose", purpose, "provider", h.mailer.Provider(), "error", err)
		writeAuthError(w, http.StatusBadGateway, "验证码邮件发送失败，请稍后重试", "EMAIL_SEND_FAILED")
		return
	}

	resp := map[string]any{
		"ok":           true,
		"expires_in":   int(verifyCodeTTL.Seconds()),
		"cooldown_sec": verifyCodeCooldownSec,
	}
	if h.mailer.Provider() == EmailProviderSandbox && (h.cfg.DevLoginEnabled || !h.cfg.Enabled) {
		resp["sandbox_code"] = code
	}
	writeAuthJSON(w, http.StatusOK, resp)
}

type resetPasswordReq struct {
	Email       string `json:"email"`
	Code        string `json:"code"`
	NewPassword string `json:"new_password"`
}

func (h *Handlers) handleResetPassword(w http.ResponseWriter, r *http.Request) {
	if !h.cfg.EmailAuthEnabled() {
		writeAuthError(w, http.StatusForbidden, "邮箱登录未启用", "FORBIDDEN")
		return
	}
	var req resetPasswordReq
	if err := decodeJSONBody(r, &req); err != nil {
		writeAuthError(w, http.StatusBadRequest, "请求 JSON 格式错误", "BAD_REQUEST")
		return
	}
	email, err := NormalizeEmail(req.Email)
	if err != nil {
		writeAuthError(w, http.StatusBadRequest, "请输入有效的邮箱地址", "INVALID_EMAIL")
		return
	}
	if err := ValidatePassword(req.NewPassword); err != nil {
		writeAuthError(w, http.StatusBadRequest, "密码长度须为 8~128 位且不能为空白", "INVALID_PASSWORD")
		return
	}
	if err := h.store.VerifyAndConsumeCode(email, VerifyPurposeResetPassword, req.Code); err != nil {
		h.emitAudit(r, "", "", "reset_password", "fail", "email="+email+" reason="+err.Error())
		writeVerifyCodeError(w, err)
		return
	}

	userID, revoked, err := h.store.ResetPasswordByEmail(email, req.NewPassword)
	if err != nil {
		h.emitAudit(r, "", "", "reset_password", "fail", "email="+email+" reason="+err.Error())
		switch {
		case errors.Is(err, ErrInvalidEmail):
			writeAuthError(w, http.StatusBadRequest, "请输入有效的邮箱地址", "INVALID_EMAIL")
		case errors.Is(err, ErrInvalidPassword):
			writeAuthError(w, http.StatusBadRequest, "密码长度须为 8~128 位且不能为空白", "INVALID_PASSWORD")
		case errors.Is(err, ErrUserNotFound):
			writeAuthError(w, http.StatusNotFound, "用户不存在", "NOT_FOUND")
		case errors.Is(err, ErrUserBanned):
			writeAuthError(w, http.StatusForbidden, "账号已被停用", "FORBIDDEN")
		default:
			writeAuthError(w, http.StatusInternalServerError, "重置密码失败", "INTERNAL_ERROR")
		}
		return
	}

	h.lockout.RecordSuccess(email)
	h.emitAudit(r, userID, userID, "reset_password", "success", fmt.Sprintf("email=%s revoked_sessions=%d", email, revoked))

	writeAuthJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"revoked_sessions": revoked,
	})
}

type emailRegisterReq struct {
	Email        string `json:"email"`
	Password     string `json:"password"`
	Nickname     string `json:"nickname"`
	Steam32ID    int64  `json:"steam32_id"`
	ReferralCode string `json:"referral_code"`
	Code         string `json:"code"`
}

func (h *Handlers) handleEmailRegister(w http.ResponseWriter, r *http.Request) {
	if !h.cfg.EmailAuthEnabled() {
		writeAuthError(w, http.StatusForbidden, "邮箱自主注册未启用", "FORBIDDEN")
		return
	}
	var req emailRegisterReq
	if err := decodeJSONBody(r, &req); err != nil {
		writeAuthError(w, http.StatusBadRequest, "请求 JSON 格式错误", "BAD_REQUEST")
		return
	}

	email, err := NormalizeEmail(req.Email)
	if err != nil {
		writeAuthError(w, http.StatusBadRequest, "请输入有效的邮箱地址", "INVALID_EMAIL")
		return
	}
	if err := ValidatePassword(req.Password); err != nil {
		writeAuthError(w, http.StatusBadRequest, "密码长度须为 8~128 位且不能为空白", "INVALID_PASSWORD")
		return
	}
	if req.Steam32ID < 0 || req.Steam32ID > maxSteam32ID {
		writeAuthError(w, http.StatusBadRequest, "steam32_id 必须在 0..4294967295 范围内", "BAD_REQUEST")
		return
	}
	exists, err := h.store.EmailExists(email)
	if err != nil {
		writeAuthError(w, http.StatusInternalServerError, "校验邮箱状态失败", "INTERNAL_ERROR")
		return
	}
	if exists {
		h.emitAudit(r, "", "", "register", "fail", "email="+email+" reason=email_already_exists")
		writeAuthError(w, http.StatusConflict, "该邮箱已被注册，请直接登录", "EMAIL_ALREADY_EXISTS")
		return
	}

	code := strings.TrimSpace(req.Code)
	emailVerified := false
	if h.cfg.EmailVerifyRequired || code != "" {
		if err := h.store.VerifyAndConsumeCode(email, VerifyPurposeRegister, code); err != nil {
			h.emitAudit(r, "", "", "register", "fail", "email="+email+" reason="+err.Error())
			writeVerifyCodeError(w, err)
			return
		}
		emailVerified = true
	}

	user, err := h.store.RegisterEmailUserVerified(email, req.Password, req.Nickname, req.Steam32ID, emailVerified)
	if err != nil {
		h.emitAudit(r, "", "", "register", "fail", "email="+email+" reason="+err.Error())
		switch {
		case errors.Is(err, ErrInvalidEmail):
			writeAuthError(w, http.StatusBadRequest, "请输入有效的邮箱地址", "INVALID_EMAIL")
		case errors.Is(err, ErrInvalidPassword):
			writeAuthError(w, http.StatusBadRequest, "密码长度须为 8~128 位且不能为空白", "INVALID_PASSWORD")
		case errors.Is(err, ErrInvalidSteam32ID):
			writeAuthError(w, http.StatusBadRequest, "steam32_id 必须在 0..4294967295 范围内", "BAD_REQUEST")
		case errors.Is(err, ErrEmailAlreadyExists):
			writeAuthError(w, http.StatusConflict, "该邮箱已被注册，请直接登录", "EMAIL_ALREADY_EXISTS")
		default:
			writeAuthError(w, http.StatusInternalServerError, "邮箱注册失败", "INTERNAL_ERROR")
		}
		return
	}

	if h.deps.OnNewUser != nil {
		if err := h.deps.OnNewUser(r.Context(), user.ID); err != nil {
			slog.Warn("auth email register OnNewUser failed", "user_id", user.ID, "error", err)
		}
	}
	if h.deps.OnUserRegistered != nil {
		h.deps.OnUserRegistered(r.Context(), user.ID, ClientTypeWeb)
	}
	if refCode := strings.TrimSpace(req.ReferralCode); refCode != "" && user.ReferredBy == "" {
		if inviter, berr := h.store.BindReferrer(user.ID, refCode); berr == nil && inviter != nil {
			user.ReferredBy = inviter.ID
			if h.deps.BindReferral != nil {
				_ = h.deps.BindReferral(inviter.ID, user.ID)
			}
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
	h.emitAudit(r, user.ID, user.ID, "register", "success", fmt.Sprintf("email=%s verified=%t", user.Email, user.EmailVerified))

	writeAuthJSON(w, http.StatusCreated, map[string]any{
		"token":       rawToken,
		"expires_at":  expiresAt.UTC().Format(time.RFC3339),
		"user":        user,
		"is_new_user": true,
	})
}

type emailLoginReq struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

func (h *Handlers) handleEmailLogin(w http.ResponseWriter, r *http.Request) {
	if !h.cfg.EmailAuthEnabled() {
		writeAuthError(w, http.StatusForbidden, "邮箱登录未启用", "FORBIDDEN")
		return
	}
	var req emailLoginReq
	if err := decodeJSONBody(r, &req); err != nil {
		writeAuthError(w, http.StatusBadRequest, "请求 JSON 格式错误", "BAD_REQUEST")
		return
	}

	clientIP := extractClientIP(r, h.cfg.TrustProxyHeaders)
	lockEmail := strings.ToLower(strings.TrimSpace(req.Email))
	now := h.now()
	if locked, retryAfter := h.lockout.Check(lockEmail, clientIP, now); locked {
		h.emitAudit(r, "", "", "login", "locked", fmt.Sprintf("email=%s retry_after_sec=%d", lockEmail, retryAfter))
		w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
		writeAuthJSON(w, http.StatusTooManyRequests, map[string]any{
			"error":           "登录失败次数过多，请稍后再试",
			"code":            "LOGIN_LOCKED",
			"retry_after_sec": retryAfter,
		})
		return
	}

	user, err := h.store.AuthenticateEmailUser(req.Email, req.Password)
	if err != nil {
		switch {
		case errors.Is(err, ErrInvalidCredentials):
			h.lockout.RecordFailure(lockEmail, clientIP, now)
			h.emitAudit(r, "", "", "login", "fail", "email="+lockEmail+" reason=invalid_credentials")
			writeAuthError(w, http.StatusUnauthorized, "邮箱或密码错误", "INVALID_CREDENTIALS")
		case errors.Is(err, ErrUserBanned):
			h.emitAudit(r, "", "", "login", "fail", "email="+lockEmail+" reason=banned")
			writeAuthError(w, http.StatusForbidden, "账号已被停用", "FORBIDDEN")
		default:
			writeAuthError(w, http.StatusInternalServerError, "登录失败", "INTERNAL_ERROR")
		}
		return
	}

	h.lockout.RecordSuccess(user.Email)
	h.migrateGuestOnLogin(r, user.ID)

	rawToken, _, expiresAt, err := h.store.CreateSession(
		user.ID,
		ClientTypeWeb,
		r.UserAgent(),
		clientIP,
	)
	if err != nil {
		writeAuthError(w, http.StatusInternalServerError, "创建会话失败", "INTERNAL_ERROR")
		return
	}
	h.setSessionCookie(w, rawToken, expiresAt)
	h.emitAudit(r, user.ID, user.ID, "login", "success", "email="+user.Email)

	writeAuthJSON(w, http.StatusOK, map[string]any{
		"token":      rawToken,
		"expires_at": expiresAt.UTC().Format(time.RFC3339),
		"user":       user,
	})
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
	if user.Status != StatusActive {
		writeAuthError(w, http.StatusForbidden, "账号已被停用", "FORBIDDEN")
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
	stateData, err := VerifyOAuthStateFull(state, h.secret, h.now())
	if err != nil {
		redirectWeChatCallbackError(w, r, "/", "INVALID_STATE", "无效或已过期的微信登录 state")
		return
	}
	returnTo := SanitizeReturnTo(stateData.ReturnTo)

	code := strings.TrimSpace(r.URL.Query().Get("code"))
	if code == "" {
		redirectWeChatCallbackError(w, r, returnTo, "BAD_REQUEST", "缺少微信授权 code")
		return
	}
	if !h.wechat.WebEnabled() {
		redirectWeChatCallbackError(w, r, returnTo, "WECHAT_NOT_CONFIGURED", "尚未配置微信开放平台网页应用（WECHAT_WEB_APP_ID）")
		return
	}

	// 已登录用户发起的微信绑定流程：先校验当前会话归属与 state 一致，防止跨账号绑定 CSRF。
	if stateData.Action == "bind" {
		id := IdentityFromContext(r.Context())
		if !id.Authenticated || id.User == nil || id.User.ID != stateData.BindUserID {
			redirectWeChatCallbackError(w, r, returnTo, "UNAUTHORIZED", "登录状态已失效，请重新登录后再绑定微信")
			return
		}
		info, err := h.wechat.ExchangeWebCode(r.Context(), code)
		if err != nil {
			redirectWeChatCallbackError(w, r, returnTo, "WECHAT_ERROR", "微信授权绑定失败: "+err.Error())
			return
		}
		if _, err := h.store.BindWeChatWeb(stateData.BindUserID, info.UnionID, info.OpenID, info.Nickname, info.AvatarURL); err != nil {
			h.emitAudit(r, stateData.BindUserID, stateData.BindUserID, "bind_wechat", "fail", "channel=web reason="+err.Error())
			switch {
			case errors.Is(err, ErrWeChatAlreadyBound):
				redirectWeChatCallbackError(w, r, returnTo, "WECHAT_ALREADY_BOUND", "该微信已绑定其他账号")
			case errors.Is(err, ErrUserNotFound):
				redirectWeChatCallbackError(w, r, returnTo, "NOT_FOUND", "用户不存在")
			default:
				redirectWeChatCallbackError(w, r, returnTo, "INTERNAL_ERROR", "绑定微信失败")
			}
			return
		}
		h.emitAudit(r, stateData.BindUserID, stateData.BindUserID, "bind_wechat", "success", "channel=web")
		redirectWeChatCallbackOK(w, r, returnTo, "wechat_bind")
		return
	}

	info, err := h.wechat.ExchangeWebCode(r.Context(), code)
	if err != nil {
		redirectWeChatCallbackError(w, r, returnTo, "WECHAT_ERROR", "微信授权登录失败: "+err.Error())
		return
	}

	user, created, err := h.store.UpsertWeChatWebUser(info.UnionID, info.OpenID, info.Nickname, info.AvatarURL)
	if err != nil {
		redirectWeChatCallbackError(w, r, returnTo, "INTERNAL_ERROR", "保存微信用户失败")
		return
	}
	if user.Status != StatusActive {
		redirectWeChatCallbackError(w, r, returnTo, AuthErrorUserBanned, "账号已被封禁，无法登录")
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
		redirectWeChatCallbackError(w, r, returnTo, "INTERNAL_ERROR", "创建会话失败")
		return
	}
	h.setSessionCookie(w, rawToken, expiresAt)
	redirectWeChatCallbackOK(w, r, returnTo, "wechat_login")
}

func buildCallbackRedirectURL(returnTo string, extra map[string]string) string {
	safe := SanitizeReturnTo(returnTo)
	u, err := url.Parse(safe)
	if err != nil || u.Scheme != "" || u.Host != "" || !strings.HasPrefix(u.Path, "/") || strings.HasPrefix(u.Path, "//") {
		u = &url.URL{Path: "/"}
	}
	q := u.Query()
	for k, v := range extra {
		if strings.TrimSpace(v) != "" {
			q.Set(k, v)
		}
	}
	u.RawQuery = q.Encode()
	return u.String()
}

func redirectWeChatCallbackError(w http.ResponseWriter, r *http.Request, returnTo, code, msg string) {
	if strings.TrimSpace(code) == "" {
		code = "WECHAT_ERROR"
	}
	target := buildCallbackRedirectURL(returnTo, map[string]string{
		"auth_error": code,
		"auth_msg":   msg,
	})
	http.Redirect(w, r, target, http.StatusFound)
}

func redirectWeChatCallbackOK(w http.ResponseWriter, r *http.Request, returnTo, okType string) {
	target := buildCallbackRedirectURL(returnTo, map[string]string{
		"auth_ok": okType,
	})
	http.Redirect(w, r, target, http.StatusFound)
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

func (h *Handlers) handleUpdateEmail(w http.ResponseWriter, r *http.Request) {
	id := IdentityFromContext(r.Context())
	if !id.Authenticated || id.User == nil {
		writeAuthError(w, http.StatusUnauthorized, "请先登录", "UNAUTHORIZED")
		return
	}
	var req struct {
		Email           string `json:"email"`
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
		Code            string `json:"code"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeAuthError(w, http.StatusBadRequest, "请求 JSON 格式错误", "BAD_REQUEST")
		return
	}
	email, err := NormalizeEmail(req.Email)
	if err != nil {
		writeAuthError(w, http.StatusBadRequest, "请输入有效的邮箱地址", "INVALID_EMAIL")
		return
	}
	if strings.TrimSpace(req.NewPassword) != "" {
		if err := ValidatePassword(req.NewPassword); err != nil {
			writeAuthError(w, http.StatusBadRequest, "密码长度须为 8~128 位且不能为空白", "INVALID_PASSWORD")
			return
		}
	}
	if id.User.Email != "" && id.User.PasswordHash != "" && !VerifyPassword(req.CurrentPassword, id.User.PasswordHash) {
		h.emitAudit(r, id.User.ID, id.User.ID, "update_email", "fail", "reason=invalid_credentials")
		writeAuthError(w, http.StatusUnauthorized, "当前密码错误", "INVALID_CREDENTIALS")
		return
	}

	code := strings.TrimSpace(req.Code)
	emailVerified := false
	if h.cfg.EmailVerifyRequired || code != "" {
		if err := h.store.VerifyAndConsumeCode(email, VerifyPurposeBindEmail, code); err != nil {
			h.emitAudit(r, id.User.ID, id.User.ID, "update_email", "fail", "email="+email+" reason="+err.Error())
			writeVerifyCodeError(w, err)
			return
		}
		emailVerified = true
	}

	u, err := h.store.UpdateEmailVerified(id.User.ID, email, req.CurrentPassword, req.NewPassword, emailVerified)
	if err != nil {
		h.emitAudit(r, id.User.ID, id.User.ID, "update_email", "fail", "email="+email+" reason="+err.Error())
		switch {
		case errors.Is(err, ErrInvalidEmail):
			writeAuthError(w, http.StatusBadRequest, "请输入有效的邮箱地址", "INVALID_EMAIL")
		case errors.Is(err, ErrInvalidPassword):
			writeAuthError(w, http.StatusBadRequest, "密码长度须为 8~128 位且不能为空白", "INVALID_PASSWORD")
		case errors.Is(err, ErrInvalidCredentials):
			writeAuthError(w, http.StatusUnauthorized, "当前密码错误", "INVALID_CREDENTIALS")
		case errors.Is(err, ErrEmailAlreadyExists):
			writeAuthError(w, http.StatusConflict, "该邮箱已绑定其他账号", "EMAIL_ALREADY_EXISTS")
		case errors.Is(err, ErrUserNotFound):
			writeAuthError(w, http.StatusNotFound, "用户不存在", "NOT_FOUND")
		default:
			writeAuthError(w, http.StatusInternalServerError, "更新邮箱失败", "INTERNAL_ERROR")
		}
		return
	}
	h.emitAudit(r, id.User.ID, id.User.ID, "update_email", "success", fmt.Sprintf("email=%s verified=%t", u.Email, u.EmailVerified))
	writeAuthJSON(w, http.StatusOK, map[string]any{
		"ok":    true,
		"email": u.Email,
		"user":  u,
	})
}

func (h *Handlers) handleUpdatePassword(w http.ResponseWriter, r *http.Request) {
	id := IdentityFromContext(r.Context())
	if !id.Authenticated || id.User == nil {
		writeAuthError(w, http.StatusUnauthorized, "请先登录", "UNAUTHORIZED")
		return
	}
	var req struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeAuthError(w, http.StatusBadRequest, "请求 JSON 格式错误", "BAD_REQUEST")
		return
	}
	revoked, err := h.store.UpdatePasswordAndRevokeOthers(id.User.ID, req.CurrentPassword, req.NewPassword, id.TokenHash)
	if err != nil {
		h.emitAudit(r, id.User.ID, id.User.ID, "update_password", "fail", "reason="+err.Error())
		switch {
		case errors.Is(err, ErrInvalidPassword):
			writeAuthError(w, http.StatusBadRequest, "密码长度须为 8~128 位且不能为空白", "INVALID_PASSWORD")
		case errors.Is(err, ErrInvalidCredentials):
			writeAuthError(w, http.StatusUnauthorized, "当前密码错误", "INVALID_CREDENTIALS")
		case errors.Is(err, ErrUserNotFound):
			writeAuthError(w, http.StatusNotFound, "用户不存在", "NOT_FOUND")
		default:
			writeAuthError(w, http.StatusInternalServerError, "更新密码失败", "INTERNAL_ERROR")
		}
		return
	}
	h.emitAudit(r, id.User.ID, id.User.ID, "update_password", "success", fmt.Sprintf("revoked_sessions=%d", revoked))
	writeAuthJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"revoked_sessions": revoked,
	})
}

func (h *Handlers) handleUpdatePhone(w http.ResponseWriter, r *http.Request) {
	id := IdentityFromContext(r.Context())
	if !id.Authenticated || id.User == nil {
		writeAuthError(w, http.StatusUnauthorized, "请先登录", "UNAUTHORIZED")
		return
	}
	var req struct {
		Phone string `json:"phone"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeAuthError(w, http.StatusBadRequest, "请求 JSON 格式错误", "BAD_REQUEST")
		return
	}
	phone, err := h.store.UpdatePhone(id.User.ID, req.Phone)
	if err != nil {
		h.emitAudit(r, id.User.ID, id.User.ID, "update_phone", "fail", "reason="+err.Error())
		switch {
		case errors.Is(err, ErrInvalidPhone):
			writeAuthError(w, http.StatusBadRequest, "请输入有效的手机号（中国大陆 11 位或 E.164 国际格式），留空表示解绑", "INVALID_PHONE")
		case errors.Is(err, ErrPhoneAlreadyBound):
			writeAuthError(w, http.StatusConflict, "该手机号已绑定其他账号", "PHONE_ALREADY_BOUND")
		case errors.Is(err, ErrUserNotFound):
			writeAuthError(w, http.StatusNotFound, "用户不存在", "NOT_FOUND")
		default:
			writeAuthError(w, http.StatusInternalServerError, "更新手机号失败", "INTERNAL_ERROR")
		}
		return
	}
	h.emitAudit(r, id.User.ID, id.User.ID, "update_phone", "success", fmt.Sprintf("bound=%t", phone != ""))
	writeAuthJSON(w, http.StatusOK, map[string]any{
		"ok":    true,
		"phone": phone,
	})
}

func (h *Handlers) handleWeChatBindQR(w http.ResponseWriter, r *http.Request) {
	id := IdentityFromContext(r.Context())
	if !id.Authenticated || id.User == nil {
		writeAuthError(w, http.StatusUnauthorized, "请先登录", "UNAUTHORIZED")
		return
	}
	if !h.wechat.WebEnabled() {
		writeAuthError(w, http.StatusServiceUnavailable, "尚未配置微信开放平台网页应用（WECHAT_WEB_APP_ID）", "")
		return
	}
	returnTo := SanitizeReturnTo(r.URL.Query().Get("return_to"))
	state, err := SignOAuthBindState(id.User.ID, returnTo, h.secret, h.now(), oauthStateExpireSec*time.Second)
	if err != nil {
		writeAuthError(w, http.StatusInternalServerError, "签发微信绑定 state 失败", "")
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

func (h *Handlers) handleWeChatBindMiniprogram(w http.ResponseWriter, r *http.Request) {
	if AuthErrorFromContext(r.Context()) == AuthErrorUserBanned {
		writeAuthError(w, http.StatusForbidden, "账号已被封禁，无法继续操作", AuthErrorUserBanned)
		return
	}
	id := IdentityFromContext(r.Context())
	if !id.Authenticated || id.User == nil {
		writeAuthError(w, http.StatusUnauthorized, "请先登录", "UNAUTHORIZED")
		return
	}
	if !h.wechat.MPEnabled() {
		writeAuthError(w, http.StatusServiceUnavailable, "尚未配置微信小程序（WECHAT_MP_APP_ID）", "WECHAT_NOT_CONFIGURED")
		return
	}
	var req struct {
		Code      string `json:"code"`
		Nickname  string `json:"nickname"`
		AvatarURL string `json:"avatar_url"`
	}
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
		writeAuthError(w, http.StatusBadGateway, "微信小程序授权绑定失败: "+err.Error(), "WECHAT_ERROR")
		return
	}
	user, err := h.store.BindWeChatMP(id.User.ID, sess.UnionID, sess.OpenID, req.Nickname, req.AvatarURL)
	if err != nil {
		h.emitAudit(r, id.User.ID, id.User.ID, "bind_wechat", "fail", "channel=miniprogram reason="+err.Error())
		switch {
		case errors.Is(err, ErrWeChatAlreadyBound):
			writeAuthError(w, http.StatusConflict, "该微信已绑定其他账号，请先在原账号解绑或直接用邮箱登录", "WECHAT_ALREADY_BOUND")
		case errors.Is(err, ErrAccountWeChatBound):
			writeAuthError(w, http.StatusConflict, "当前账号已绑定其他微信，请先解绑后再试", "WECHAT_ALREADY_BOUND")
		case errors.Is(err, ErrUserNotFound):
			writeAuthError(w, http.StatusNotFound, "用户不存在", "NOT_FOUND")
		default:
			writeAuthError(w, http.StatusInternalServerError, "绑定微信失败", "INTERNAL_ERROR")
		}
		return
	}
	h.emitAudit(r, id.User.ID, id.User.ID, "bind_wechat", "success", "channel=miniprogram")
	writeAuthJSON(w, http.StatusOK, map[string]any{
		"ok":   true,
		"user": user,
	})
}

func (h *Handlers) handleUnbindWeChat(w http.ResponseWriter, r *http.Request) {
	id := IdentityFromContext(r.Context())
	if !id.Authenticated || id.User == nil {
		writeAuthError(w, http.StatusUnauthorized, "请先登录", "UNAUTHORIZED")
		return
	}
	user, err := h.store.UnbindWeChat(id.User.ID)
	if err != nil {
		h.emitAudit(r, id.User.ID, id.User.ID, "unbind_wechat", "fail", "reason="+err.Error())
		switch {
		case errors.Is(err, ErrCannotUnbindLastLogin):
			writeAuthError(w, http.StatusConflict, "请先绑定邮箱并设置登录密码后再解绑微信", "CANNOT_UNBIND_LAST_LOGIN")
		case errors.Is(err, ErrUserNotFound):
			writeAuthError(w, http.StatusNotFound, "用户不存在", "NOT_FOUND")
		default:
			writeAuthError(w, http.StatusInternalServerError, "解绑微信失败", "INTERNAL_ERROR")
		}
		return
	}
	h.emitAudit(r, id.User.ID, id.User.ID, "unbind_wechat", "success", "")
	writeAuthJSON(w, http.StatusOK, map[string]any{
		"ok":   true,
		"user": user,
	})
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
	resp := map[string]any{
		"referral_code":  u.ReferralCode,
		"share_url":      shareURL,
		"referred_by":    u.ReferredBy,
		"reward_inviter": rewardInviter,
		"reward_invitee": rewardInvitee,
		"stats":          stats,
	}
	if len(stats.Milestones) > 0 {
		resp["milestones"] = stats.Milestones
	}
	if stats.NextMilestone != nil {
		resp["next_milestone"] = stats.NextMilestone
	}
	writeAuthJSON(w, http.StatusOK, resp)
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

func (h *Handlers) emitAudit(r *http.Request, actorID, targetUserID, action, result, detail string) {
	if h.deps.Audit == nil {
		return
	}
	clientIP := extractClientIP(r, h.cfg.TrustProxyHeaders)
	ua := ""
	if r != nil {
		ua = strings.TrimSpace(r.UserAgent())
		if len(ua) > 256 {
			ua = ua[:256]
		}
	}
	h.deps.Audit(actorID, targetUserID, action, result, clientIP, ua, detail)
}

func writeVerifyCodeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrCodeRequired):
		writeAuthError(w, http.StatusBadRequest, "请输入邮箱验证码", "CODE_REQUIRED")
	case errors.Is(err, ErrCodeInvalid):
		writeAuthError(w, http.StatusBadRequest, "验证码错误或已失效", "CODE_INVALID")
	case errors.Is(err, ErrCodeExpired):
		writeAuthError(w, http.StatusBadRequest, "验证码已过期，请重新获取", "CODE_EXPIRED")
	case errors.Is(err, ErrCodeTooManyAttempts):
		writeAuthError(w, http.StatusTooManyRequests, "验证码错误次数过多，请重新获取", "CODE_TOO_MANY_ATTEMPTS")
	case errors.Is(err, ErrInvalidEmail):
		writeAuthError(w, http.StatusBadRequest, "请输入有效的邮箱地址", "INVALID_EMAIL")
	case errors.Is(err, ErrInvalidVerifyPurpose):
		writeAuthError(w, http.StatusBadRequest, "验证码用途非法", "BAD_REQUEST")
	default:
		writeAuthError(w, http.StatusInternalServerError, "校验验证码失败", "INTERNAL_ERROR")
	}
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

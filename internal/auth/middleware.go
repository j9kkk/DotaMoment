package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
)

const (
	guestCookieMaxAge = 365 * 24 * 60 * 60

	// AuthErrorUserBanned 表示凭证对应账号已被封禁。
	AuthErrorUserBanned = "USER_BANNED"
	// AuthErrorSessionExpired 表示凭证已过期或已失效。
	AuthErrorSessionExpired = "SESSION_EXPIRED"
)

type identityCtxKey struct{}
type authErrorCtxKey struct{}

// IdentityFromContext 从请求上下文读取当前调用方身份；未设置时返回零值 Identity。
func IdentityFromContext(ctx context.Context) Identity {
	if ctx == nil {
		return Identity{}
	}
	if id, ok := ctx.Value(identityCtxKey{}).(Identity); ok {
		return id
	}
	return Identity{}
}

// WithIdentity 将调用方身份写入上下文（供中间件及单测使用）。
func WithIdentity(ctx context.Context, id Identity) context.Context {
	return context.WithValue(ctx, identityCtxKey{}, id)
}

// AuthErrorFromContext 从请求上下文读取认证失败错误码（"USER_BANNED" / "SESSION_EXPIRED" / ""）。
func AuthErrorFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if code, ok := ctx.Value(authErrorCtxKey{}).(string); ok && code != "" {
		return code
	}
	return IdentityFromContext(ctx).AuthError
}

// WithAuthError 将认证失败错误码写入上下文（供中间件及单测使用）。
func WithAuthError(ctx context.Context, code string) context.Context {
	return context.WithValue(ctx, authErrorCtxKey{}, strings.TrimSpace(code))
}

// Middleware 解析 Bearer Token、dm_session 会话 Cookie 与 dm_guest 签名访客 Cookie。
type Middleware struct {
	store  *Store
	cfg    Config
	secret []byte
	now    func() time.Time
}

// NewMiddleware 构造认证中间件。
func NewMiddleware(store *Store, cfg Config) *Middleware {
	secret := strings.TrimSpace(cfg.SessionSecret)
	if secret == "" && store != nil {
		secret = store.SessionSecret()
	}
	if secret == "" {
		secret = GenerateEphemeralSecret()
	}
	return &Middleware{
		store:  store,
		cfg:    cfg,
		secret: []byte(secret),
		now:    time.Now,
	}
}

// SetClock 覆盖时间源（单测用）。
func (m *Middleware) SetClock(fn func() time.Time) {
	if fn == nil {
		m.now = time.Now
		return
	}
	m.now = fn
}

func (m *Middleware) clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		Expires:  time.Unix(0, 0).UTC(),
		HttpOnly: true,
		Secure:   m.cfg.CookieSecure,
		SameSite: http.SameSiteLaxMode,
	})
}

// Wrap 解析请求身份并写入上下文；/api/worker/* 由 WorkerAuthMiddleware 独立处理，此处直接透传。
func (m *Middleware) Wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/worker/") {
			next.ServeHTTP(w, r)
			return
		}

		now := m.now()
		var (
			id      Identity
			authErr string
		)

		// 1. 优先解析 Authorization: Bearer <token>（小程序与 API 客户端）
		if bearer := extractBearerToken(r); bearer != "" && m.store != nil {
			u, tokenHash, err := m.store.GetSessionUser(bearer, now)
			if err == nil && u != nil {
				id = Identity{
					Authenticated: true,
					User:          u,
					TokenHash:     tokenHash,
				}
			} else if errors.Is(err, ErrUserBanned) {
				authErr = AuthErrorUserBanned
			} else {
				authErr = AuthErrorSessionExpired
			}
		}

		// 2. 其次解析 HttpOnly Cookie dm_session（Web 端）
		if !id.Authenticated && authErr != AuthErrorUserBanned && m.store != nil {
			if c, err := r.Cookie(SessionCookieName); err == nil && strings.TrimSpace(c.Value) != "" {
				u, tokenHash, err := m.store.GetSessionUser(c.Value, now)
				if err == nil && u != nil {
					id = Identity{
						Authenticated: true,
						User:          u,
						TokenHash:     tokenHash,
					}
					authErr = ""
				} else {
					m.clearSessionCookie(w)
					if errors.Is(err, ErrUserBanned) {
						authErr = AuthErrorUserBanned
					} else {
						authErr = AuthErrorSessionExpired
					}
				}
			}
		}

		// 3. 未登录：被封禁时禁止回落访客且不签发 dm_guest；其他情况校验或签发签名访客 Cookie dm_guest。
		if !id.Authenticated {
			if authErr == AuthErrorUserBanned {
				id = Identity{
					Authenticated: false,
					IsGuest:       false,
					AuthError:     AuthErrorUserBanned,
				}
			} else {
				gid := ""
				if c, err := r.Cookie(GuestCookieName); err == nil {
					if verified, ok := VerifyGuestCookie(c.Value, m.secret); ok {
						gid = verified
					}
				}
				if gid == "" {
					if fresh, err := NewGuestID(); err == nil {
						gid = fresh
						http.SetCookie(w, &http.Cookie{
							Name:     GuestCookieName,
							Value:    SignGuestCookie(gid, m.secret),
							Path:     "/",
							MaxAge:   guestCookieMaxAge,
							HttpOnly: true,
							Secure:   m.cfg.CookieSecure,
							SameSite: http.SameSiteLaxMode,
						})
					}
				}
				id = Identity{
					IsGuest:   true,
					GuestID:   gid,
					AuthError: authErr,
				}
			}
		}

		ctx := WithIdentity(r.Context(), id)
		if authErr != "" {
			ctx = WithAuthError(ctx, authErr)
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// RequireAuth 要求已登录用户；账号被封禁返回 403 USER_BANNED，否则未登录返回 401 JSON。
func (m *Middleware) RequireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if AuthErrorFromContext(r.Context()) == AuthErrorUserBanned {
			writeAuthError(w, http.StatusForbidden, "账号已被封禁，无法继续操作", AuthErrorUserBanned)
			return
		}
		id := IdentityFromContext(r.Context())
		if !id.Authenticated || id.User == nil {
			writeAuthError(w, http.StatusUnauthorized, "请先登录", "UNAUTHORIZED")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// RequireAdmin 要求已登录管理员，被封禁返回 403 USER_BANNED，未登录返回 401，非管理员返回 403。
func (m *Middleware) RequireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if AuthErrorFromContext(r.Context()) == AuthErrorUserBanned {
			writeAuthError(w, http.StatusForbidden, "账号已被封禁，无法继续操作", AuthErrorUserBanned)
			return
		}
		id := IdentityFromContext(r.Context())
		if !id.Authenticated || id.User == nil {
			writeAuthError(w, http.StatusUnauthorized, "请先登录", "UNAUTHORIZED")
			return
		}
		if !id.IsAdmin() {
			writeAuthError(w, http.StatusForbidden, "需要管理员权限", "FORBIDDEN")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func extractBearerToken(r *http.Request) string {
	if r == nil {
		return ""
	}
	raw := strings.TrimSpace(r.Header.Get("Authorization"))
	const prefix = "Bearer "
	if len(raw) <= len(prefix) || !strings.EqualFold(raw[:len(prefix)], prefix) {
		return ""
	}
	return strings.TrimSpace(raw[len(prefix):])
}

func writeAuthJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeAuthError(w http.ResponseWriter, status int, msg, code string) {
	resp := map[string]string{"error": msg}
	if code != "" {
		resp["code"] = code
	}
	writeAuthJSON(w, status, resp)
}

package auth

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// StatusDeleted 表示用户已通过自助注销匿名化（保留 users.id 以维持财务账本/订单审计完整性）。
	StatusDeleted = "deleted"

	defaultGuestUsageKeepDays = 7
	defaultAuditRetentionDays = 180
	sessionIDPrefixLen        = 16
	maxAvatarURLLen           = 512
	maxAuditUserAgentLen      = 512
	maxAuditDetailLen         = 1024
	deletedUserNickname       = "已注销用户"
)

var (
	ErrDeleteRequiresConfirm = errors.New("account deletion requires confirm=DELETE")
	ErrCannotDeleteAdmin     = errors.New("admin account cannot be self-deleted")
	ErrHasInFlightJobs       = errors.New("user has in-flight jobs")
	ErrInvalidProfile        = errors.New("invalid profile fields")
	ErrSessionIDInvalid      = errors.New("invalid session id")
)

// SessionInfo 描述面向用户展示的脱敏活跃会话信息（仅暴露 token_hash 前 16 位十六进制前缀，绝不暴露完整哈希或明文令牌）。
type SessionInfo struct {
	SessionID  string    `json:"session_id"`
	ClientType string    `json:"client_type"`
	UserAgent  string    `json:"user_agent"`
	ClientIP   string    `json:"client_ip"`
	IsCurrent  bool      `json:"is_current"`
	CreatedAt  time.Time `json:"created_at"`
	LastSeenAt time.Time `json:"last_seen_at"`
	ExpiresAt  time.Time `json:"expires_at"`
}

// AuditLogEntry 表示一条账号与管理员安全审计日志记录。
type AuditLogEntry struct {
	ID           int64     `json:"id"`
	ActorID      string    `json:"actor_id"`
	TargetUserID string    `json:"target_user_id"`
	Action       string    `json:"action"`
	Result       string    `json:"result"`
	ClientIP     string    `json:"client_ip"`
	UserAgent    string    `json:"user_agent"`
	Detail       string    `json:"detail"`
	CreatedAt    time.Time `json:"created_at"`
}

// MigrateLifecycle 幂等创建 auth_audit_logs 审计日志表及索引。
func (s *Store) MigrateLifecycle() error {
	if s == nil || s.db == nil {
		return errors.New("auth: store db is nil")
	}
	const ddl = `
CREATE TABLE IF NOT EXISTS auth_audit_logs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	actor_id TEXT NOT NULL DEFAULT '',
	target_user_id TEXT NOT NULL DEFAULT '',
	action TEXT NOT NULL,
	result TEXT NOT NULL DEFAULT '',
	client_ip TEXT NOT NULL DEFAULT '',
	user_agent TEXT NOT NULL DEFAULT '',
	detail TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_auth_audit_created
	ON auth_audit_logs(created_at DESC);
CREATE INDEX IF NOT EXISTS idx_auth_audit_target
	ON auth_audit_logs(target_user_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_auth_audit_action
	ON auth_audit_logs(action, created_at DESC);
`
	if _, err := s.db.Exec(ddl); err != nil {
		return fmt.Errorf("auth migrate lifecycle: %w", err)
	}
	return nil
}

// PruneGuestDailyUsage 清理早于 keepDays 个北京日（UTC+8，默认 7 天）的访客配额历史记录。
func (s *Store) PruneGuestDailyUsage(now time.Time, keepDays int) (int64, error) {
	if now.IsZero() {
		now = s.now()
	}
	if keepDays <= 0 {
		keepDays = defaultGuestUsageKeepDays
	}
	cutoffDay := BeijingDay(now.In(BeijingLocation).AddDate(0, 0, -keepDays))
	res, err := s.db.Exec(`DELETE FROM guest_daily_usage WHERE day < ?`, cutoffDay)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// PruneAuditLogs 清理早于 retentionDays 天（默认 180 天）的安全审计日志。
func (s *Store) PruneAuditLogs(now time.Time, retentionDays int) (int64, error) {
	if now.IsZero() {
		now = s.now()
	}
	if retentionDays <= 0 {
		retentionDays = defaultAuditRetentionDays
	}
	cutoffUnix := now.UTC().AddDate(0, 0, -retentionDays).Unix()
	res, err := s.db.Exec(`DELETE FROM auth_audit_logs WHERE created_at < ?`, cutoffUnix)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ListUserSessions 返回指定用户全部未过期会话（按 last_seen_at 倒序），仅返回脱敏的 16 位 session_id 前缀。
func (s *Store) ListUserSessions(userID, currentTokenHash string) ([]SessionInfo, error) {
	uid := strings.TrimSpace(userID)
	if uid == "" {
		return []SessionInfo{}, nil
	}
	nowUnix := s.now().UTC().Unix()
	rows, err := s.db.Query(`
SELECT token_hash, client_type, user_agent, client_ip, created_at, last_seen_at, expires_at
FROM sessions
WHERE user_id = ? AND expires_at > ?
ORDER BY last_seen_at DESC, created_at DESC`,
		uid, nowUnix,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]SessionInfo, 0)
	curHashBytes := []byte(strings.TrimSpace(currentTokenHash))
	for rows.Next() {
		var (
			tokenHash   string
			clientType  string
			userAgent   string
			clientIP    string
			createdUnix int64
			lastSeen    int64
			expiresUnix int64
		)
		if err := rows.Scan(&tokenHash, &clientType, &userAgent, &clientIP, &createdUnix, &lastSeen, &expiresUnix); err != nil {
			return nil, err
		}
		sid := tokenHash
		if len(sid) > sessionIDPrefixLen {
			sid = sid[:sessionIDPrefixLen]
		}
		isCurrent := len(curHashBytes) > 0 && subtle.ConstantTimeCompare([]byte(tokenHash), curHashBytes) == 1
		out = append(out, SessionInfo{
			SessionID:  sid,
			ClientType: clientType,
			UserAgent:  userAgent,
			ClientIP:   clientIP,
			IsCurrent:  isCurrent,
			CreatedAt:  time.Unix(createdUnix, 0).UTC(),
			LastSeenAt: time.Unix(lastSeen, 0).UTC(),
			ExpiresAt:  time.Unix(expiresUnix, 0).UTC(),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// RevokeSessionByID 校验 16 位十六进制会话前缀并删除归属于 userID 的对应会话。
func (s *Store) RevokeSessionByID(userID, sessionIDPrefix string) (bool, error) {
	uid := strings.TrimSpace(userID)
	prefix := strings.ToLower(strings.TrimSpace(sessionIDPrefix))
	if !isLifecycleHex16(prefix) {
		return false, ErrSessionIDInvalid
	}
	if uid == "" {
		return false, nil
	}
	res, err := s.db.Exec(
		`DELETE FROM sessions WHERE user_id = ? AND substr(token_hash, 1, 16) = ?`,
		uid, prefix,
	)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// RevokeOtherSessions 吊销指定用户除 keepTokenHash 之外的全部活跃会话。
func (s *Store) RevokeOtherSessions(userID, keepTokenHash string) (int64, error) {
	uid := strings.TrimSpace(userID)
	if uid == "" {
		return 0, nil
	}
	keep := strings.TrimSpace(keepTokenHash)
	var (
		res sql.Result
		err error
	)
	if keep == "" {
		res, err = s.db.Exec(`DELETE FROM sessions WHERE user_id = ?`, uid)
	} else {
		res, err = s.db.Exec(`DELETE FROM sessions WHERE user_id = ? AND token_hash != ?`, uid, keep)
	}
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// UpdateProfile 更新用户昵称（去首尾空白并截断至 40 runes）与头像 URL（空串或 http/https 且最长 512 字节）。
func (s *Store) UpdateProfile(userID, nickname, avatarURL string) (*User, error) {
	uid := strings.TrimSpace(userID)
	if uid == "" {
		return nil, ErrUserNotFound
	}
	nick := strings.TrimSpace(nickname)
	if runes := []rune(nick); len(runes) > maxNicknameLen {
		nick = string(runes[:maxNicknameLen])
	}
	avatar, err := validateLifecycleAvatarURL(avatarURL)
	if err != nil {
		return nil, err
	}

	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	u, err := scanUser(tx.QueryRow(`SELECT `+userSelectCols+` FROM users WHERE id = ?`, uid))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrUserNotFound
	}
	if err != nil {
		return nil, err
	}
	if u.Status != StatusActive {
		return nil, ErrUserBanned
	}

	if nick != "" {
		u.Nickname = nick
	}
	u.AvatarURL = avatar
	nowUnix := s.now().UTC().Unix()
	if _, err := tx.Exec(
		`UPDATE users SET nickname = ?, avatar_url = ?, updated_at = ? WHERE id = ?`,
		u.Nickname, u.AvatarURL, nowUnix, uid,
	); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	u.UpdatedAt = time.Unix(nowUnix, 0).UTC()
	s.hydrateUser(u)
	return u, nil
}

// DeleteAccount 执行自助账号注销：校验 confirm="DELETE"、禁止管理员自删、校验密码，
// 并在单事务内匿名化 users 个人敏感信息（保留 users.id 以维持账本/订单审计）同时吊销全部会话。
func (s *Store) DeleteAccount(userID, password, confirm string) (int64, error) {
	if strings.ToUpper(strings.TrimSpace(confirm)) != "DELETE" {
		return 0, ErrDeleteRequiresConfirm
	}
	uid := strings.TrimSpace(userID)
	if uid == "" {
		return 0, ErrUserNotFound
	}

	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	u, err := scanUser(tx.QueryRow(`SELECT `+userSelectCols+` FROM users WHERE id = ?`, uid))
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrUserNotFound
	}
	if err != nil {
		return 0, err
	}
	// 先应用环境变量管理员锁定规则，防止 ADMIN_USER_IDS / ADMIN_EMAILS 管理员绕过数据库角色字段自删。
	s.hydrateUser(u)
	if u.Status == StatusDeleted {
		return 0, ErrUserNotFound
	}
	if u.Role == RoleAdmin {
		return 0, ErrCannotDeleteAdmin
	}
	if u.PasswordHash != "" && !VerifyPassword(password, u.PasswordHash) {
		return 0, ErrInvalidCredentials
	}

	nowUnix := s.now().UTC().Unix()
	if _, err := tx.Exec(`
UPDATE users
SET email = '',
	email_verified = 0,
	password_hash = '',
	phone = '',
	wechat_unionid = '',
	wechat_web_openid = '',
	wechat_mp_openid = '',
	nickname = ?,
	avatar_url = '',
	steam32_id = 0,
	status = ?,
	updated_at = ?
WHERE id = ?`,
		deletedUserNickname, StatusDeleted, nowUnix, uid,
	); err != nil {
		return 0, err
	}

	res, err := tx.Exec(`DELETE FROM sessions WHERE user_id = ?`, uid)
	if err != nil {
		return 0, err
	}
	revoked, _ := res.RowsAffected()

	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return revoked, nil
}

// RecordAudit 写入一条安全审计日志。
func (s *Store) RecordAudit(actorID, targetUserID, action, result, clientIP, userAgent, detail string) error {
	if s == nil || s.db == nil {
		return errors.New("auth: store db is nil")
	}
	return s.recordAuditExec(s.db, actorID, targetUserID, action, result, clientIP, userAgent, detail)
}

// RecordAuditTx 在给定事务内原子写入一条安全审计日志。
func (s *Store) RecordAuditTx(tx *sql.Tx, actorID, targetUserID, action, result, clientIP, userAgent, detail string) error {
	if s == nil {
		return errors.New("auth: store is nil")
	}
	if tx == nil {
		return errors.New("auth: tx is nil")
	}
	return s.recordAuditExec(tx, actorID, targetUserID, action, result, clientIP, userAgent, detail)
}

type auditExecer interface {
	Exec(query string, args ...any) (sql.Result, error)
}

func (s *Store) recordAuditExec(ex auditExecer, actorID, targetUserID, action, result, clientIP, userAgent, detail string) error {
	act := strings.TrimSpace(action)
	if act == "" {
		return errors.New("auth: audit action is empty")
	}
	resVal := strings.TrimSpace(result)
	if resVal == "" {
		resVal = "ok"
	}
	ua := truncateLifecycleRunes(strings.TrimSpace(userAgent), maxAuditUserAgentLen)
	det := truncateLifecycleRunes(strings.TrimSpace(detail), maxAuditDetailLen)
	nowUnix := s.now().UTC().Unix()

	_, err := ex.Exec(`
INSERT INTO auth_audit_logs (
	actor_id, target_user_id, action, result, client_ip, user_agent, detail, created_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		strings.TrimSpace(actorID),
		strings.TrimSpace(targetUserID),
		act,
		resVal,
		strings.TrimSpace(clientIP),
		ua,
		det,
		nowUnix,
	)
	return err
}

// ListAuditLogs 分页查询安全审计日志（支持按 action 与 user_id 过滤，严格先关闭 rows 无嵌套查询）。
func (s *Store) ListAuditLogs(action, userID string, limit, offset int) ([]AuditLogEntry, int, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	if offset < 0 {
		offset = 0
	}
	action = strings.TrimSpace(action)
	userID = strings.TrimSpace(userID)

	var (
		clauses []string
		args    []any
	)
	if action != "" {
		clauses = append(clauses, `action = ?`)
		args = append(args, action)
	}
	if userID != "" {
		clauses = append(clauses, `(target_user_id = ? OR actor_id = ?)`)
		args = append(args, userID, userID)
	}
	whereSQL := ""
	if len(clauses) > 0 {
		whereSQL = " WHERE " + strings.Join(clauses, " AND ")
	}

	var total int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM auth_audit_logs`+whereSQL, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	queryArgs := make([]any, 0, len(args)+2)
	queryArgs = append(queryArgs, args...)
	queryArgs = append(queryArgs, limit, offset)

	rows, err := s.db.Query(`
SELECT id, actor_id, target_user_id, action, result, client_ip, user_agent, detail, created_at
FROM auth_audit_logs`+whereSQL+`
ORDER BY created_at DESC, id DESC
LIMIT ? OFFSET ?`,
		queryArgs...,
	)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	out := make([]AuditLogEntry, 0)
	for rows.Next() {
		var (
			item        AuditLogEntry
			createdUnix int64
		)
		if err := rows.Scan(
			&item.ID,
			&item.ActorID,
			&item.TargetUserID,
			&item.Action,
			&item.Result,
			&item.ClientIP,
			&item.UserAgent,
			&item.Detail,
			&createdUnix,
		); err != nil {
			return nil, 0, err
		}
		item.CreatedAt = time.Unix(createdUnix, 0).UTC()
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	return out, total, nil
}

// LifecycleDeps 注入用户生命周期治理端点所需的跨包可选能力。
type LifecycleDeps struct {
	AuthEnabled     bool
	AdminDevOpen    bool
	ModerateText    func(ctx context.Context, text, mpOpenID string) (bool, string)
	HasInFlightJobs func(userID string) (bool, error)
	CleanupUserData func(ctx context.Context, userID string) error
}

// LifecycleHandlers 提供个人资料编辑、活跃会话管理、自助注销与管理员审计日志查询接口。
type LifecycleHandlers struct {
	store        *Store
	cfg          Config
	deps         LifecycleDeps
	authEnabled  bool
	adminDevOpen bool
	now          func() time.Time
}

// NewLifecycleHandlers 构造生命周期治理 HTTP 处理器。
// 安全护栏：当 authEnabled == true 时强制忽略 AdminDevOpen，防止公网模式下绕过管理员鉴权。
func NewLifecycleHandlers(store *Store, cfg Config, deps LifecycleDeps) *LifecycleHandlers {
	authEnabled := deps.AuthEnabled || cfg.Enabled
	return &LifecycleHandlers{
		store:        store,
		cfg:          cfg,
		deps:         deps,
		authEnabled:  authEnabled,
		adminDevOpen: !authEnabled && deps.AdminDevOpen,
		now:          time.Now,
	}
}

// SetClock 覆盖当前时间源（单测用）。
func (h *LifecycleHandlers) SetClock(fn func() time.Time) {
	if fn == nil {
		h.now = time.Now
		return
	}
	h.now = fn
}

// Register 将生命周期治理与审计日志路由注册到共享 ServeMux。
func (h *LifecycleHandlers) Register(mux *http.ServeMux) {
	mux.HandleFunc("PATCH /api/me/profile", h.handleUpdateProfile)
	mux.HandleFunc("GET /api/me/sessions", h.handleListSessions)
	mux.HandleFunc("DELETE /api/me/sessions/{id}", h.handleRevokeSession)
	mux.HandleFunc("POST /api/me/sessions/revoke-others", h.handleRevokeOtherSessions)
	mux.HandleFunc("DELETE /api/me", h.handleDeleteAccount)
	mux.HandleFunc("GET /api/admin/audit-logs", h.handleAdminAuditLogs)
}

func (h *LifecycleHandlers) handleUpdateProfile(w http.ResponseWriter, r *http.Request) {
	id := IdentityFromContext(r.Context())
	if !id.Authenticated || id.User == nil {
		writeAuthError(w, http.StatusUnauthorized, "请先登录", "UNAUTHORIZED")
		return
	}
	var req struct {
		Nickname  *string `json:"nickname"`
		AvatarURL *string `json:"avatar_url"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeAuthError(w, http.StatusBadRequest, "请求 JSON 格式错误", "BAD_REQUEST")
		return
	}
	if req.Nickname == nil && req.AvatarURL == nil {
		writeAuthError(w, http.StatusBadRequest, "请提供需要更新的昵称或头像地址", "BAD_REQUEST")
		return
	}

	cur, err := h.store.GetUserByID(id.User.ID)
	if err != nil {
		if errors.Is(err, ErrUserNotFound) {
			writeAuthError(w, http.StatusNotFound, "用户不存在", "NOT_FOUND")
			return
		}
		writeAuthError(w, http.StatusInternalServerError, "查询用户信息失败", "INTERNAL_ERROR")
		return
	}

	nextNick := cur.Nickname
	if req.Nickname != nil {
		nextNick = strings.TrimSpace(*req.Nickname)
		if nextNick == "" {
			writeAuthError(w, http.StatusBadRequest, "昵称不能为空", "INVALID_PROFILE")
			return
		}
		if utf8.RuneCountInString(nextNick) > maxNicknameLen {
			nextNick = truncateLifecycleRunes(nextNick, maxNicknameLen)
		}
	}
	nextAvatar := cur.AvatarURL
	if req.AvatarURL != nil {
		nextAvatar = strings.TrimSpace(*req.AvatarURL)
	}

	// 前置内容安全审核：严格在任何 SQLite 写事务之前执行，绝不持锁发外网请求。
	if req.Nickname != nil && h.deps.ModerateText != nil {
		allowed, msg := h.deps.ModerateText(r.Context(), nextNick, strings.TrimSpace(cur.WeChatMPOpenID))
		if !allowed {
			if strings.TrimSpace(msg) == "" {
				msg = "昵称包含不合规内容，请修改后重试"
			}
			h.recordAudit(id.User.ID, id.User.ID, "update_profile", "rejected", r, "moderation_rejected")
			writeAuthError(w, http.StatusBadRequest, msg, "CONTENT_UNSAFE")
			return
		}
	}

	updated, err := h.store.UpdateProfile(id.User.ID, nextNick, nextAvatar)
	if err != nil {
		switch {
		case errors.Is(err, ErrInvalidProfile):
			writeAuthError(w, http.StatusBadRequest, "资料格式非法：头像地址需为空或 http/https 链接（最长 512 字符）", "INVALID_PROFILE")
		case errors.Is(err, ErrUserNotFound):
			writeAuthError(w, http.StatusNotFound, "用户不存在", "NOT_FOUND")
		case errors.Is(err, ErrUserBanned):
			writeAuthError(w, http.StatusForbidden, "账号已被停用", "FORBIDDEN")
		default:
			writeAuthError(w, http.StatusInternalServerError, "更新个人资料失败", "INTERNAL_ERROR")
		}
		return
	}

	h.recordAudit(id.User.ID, id.User.ID, "update_profile", "ok", r, "")
	writeAuthJSON(w, http.StatusOK, map[string]any{
		"ok":   true,
		"user": updated,
	})
}

func (h *LifecycleHandlers) handleListSessions(w http.ResponseWriter, r *http.Request) {
	id := IdentityFromContext(r.Context())
	if !id.Authenticated || id.User == nil {
		writeAuthError(w, http.StatusUnauthorized, "请先登录", "UNAUTHORIZED")
		return
	}
	items, err := h.store.ListUserSessions(id.User.ID, id.TokenHash)
	if err != nil {
		writeAuthError(w, http.StatusInternalServerError, "查询活跃会话失败", "INTERNAL_ERROR")
		return
	}
	writeAuthJSON(w, http.StatusOK, map[string]any{
		"items": items,
	})
}

func (h *LifecycleHandlers) handleRevokeSession(w http.ResponseWriter, r *http.Request) {
	id := IdentityFromContext(r.Context())
	if !id.Authenticated || id.User == nil {
		writeAuthError(w, http.StatusUnauthorized, "请先登录", "UNAUTHORIZED")
		return
	}
	sessionID := strings.TrimSpace(r.PathValue("id"))
	deleted, err := h.store.RevokeSessionByID(id.User.ID, sessionID)
	if err != nil {
		if errors.Is(err, ErrSessionIDInvalid) {
			writeAuthError(w, http.StatusBadRequest, "无效的会话标识", "INVALID_SESSION_ID")
			return
		}
		writeAuthError(w, http.StatusInternalServerError, "下线设备失败", "INTERNAL_ERROR")
		return
	}
	if !deleted {
		writeAuthError(w, http.StatusNotFound, "会话不存在或已下线", "SESSION_NOT_FOUND")
		return
	}
	if id.TokenHash != "" && strings.HasPrefix(strings.ToLower(id.TokenHash), strings.ToLower(sessionID)) {
		h.clearSessionCookie(w)
	}
	h.recordAudit(id.User.ID, id.User.ID, "revoke_session", "ok", r, "session_id="+strings.ToLower(sessionID))
	writeAuthJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *LifecycleHandlers) handleRevokeOtherSessions(w http.ResponseWriter, r *http.Request) {
	id := IdentityFromContext(r.Context())
	if !id.Authenticated || id.User == nil {
		writeAuthError(w, http.StatusUnauthorized, "请先登录", "UNAUTHORIZED")
		return
	}
	revoked, err := h.store.RevokeOtherSessions(id.User.ID, id.TokenHash)
	if err != nil {
		writeAuthError(w, http.StatusInternalServerError, "下线其他设备失败", "INTERNAL_ERROR")
		return
	}
	h.recordAudit(id.User.ID, id.User.ID, "revoke_other_sessions", "ok", r, fmt.Sprintf("revoked=%d", revoked))
	writeAuthJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"revoked": revoked,
	})
}

func (h *LifecycleHandlers) handleDeleteAccount(w http.ResponseWriter, r *http.Request) {
	id := IdentityFromContext(r.Context())
	if !id.Authenticated || id.User == nil {
		writeAuthError(w, http.StatusUnauthorized, "请先登录", "UNAUTHORIZED")
		return
	}
	var req struct {
		Password string `json:"password"`
		Confirm  string `json:"confirm"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeAuthError(w, http.StatusBadRequest, "请求 JSON 格式错误", "BAD_REQUEST")
		return
	}
	if strings.ToUpper(strings.TrimSpace(req.Confirm)) != "DELETE" {
		writeAuthError(w, http.StatusBadRequest, "请输入 DELETE 确认注销账号", "DELETE_REQUIRES_CONFIRM")
		return
	}
	if id.IsAdmin() {
		h.recordAudit(id.User.ID, id.User.ID, "delete_account", "blocked", r, "cannot_delete_admin")
		writeAuthError(w, http.StatusForbidden, "管理员账号不允许自助注销", "CANNOT_DELETE_ADMIN")
		return
	}
	if h.deps.HasInFlightJobs != nil {
		hasInFlight, err := h.deps.HasInFlightJobs(id.User.ID)
		if err != nil {
			writeAuthError(w, http.StatusInternalServerError, "检查在途任务状态失败", "INTERNAL_ERROR")
			return
		}
		if hasInFlight {
			h.recordAudit(id.User.ID, id.User.ID, "delete_account", "blocked", r, "has_inflight_jobs")
			writeAuthError(w, http.StatusConflict, "当前存在进行中的剪辑任务，请等待任务完成后再注销账号", "HAS_INFLIGHT_JOBS")
			return
		}
	}

	revoked, err := h.store.DeleteAccount(id.User.ID, req.Password, req.Confirm)
	if err != nil {
		switch {
		case errors.Is(err, ErrDeleteRequiresConfirm):
			writeAuthError(w, http.StatusBadRequest, "请输入 DELETE 确认注销账号", "DELETE_REQUIRES_CONFIRM")
		case errors.Is(err, ErrCannotDeleteAdmin):
			h.recordAudit(id.User.ID, id.User.ID, "delete_account", "blocked", r, "cannot_delete_admin")
			writeAuthError(w, http.StatusForbidden, "管理员账号不允许自助注销", "CANNOT_DELETE_ADMIN")
		case errors.Is(err, ErrInvalidCredentials):
			h.recordAudit(id.User.ID, id.User.ID, "delete_account", "failed", r, "invalid_password")
			writeAuthError(w, http.StatusUnauthorized, "登录密码错误", "INVALID_CREDENTIALS")
		case errors.Is(err, ErrUserNotFound):
			writeAuthError(w, http.StatusNotFound, "用户不存在", "NOT_FOUND")
		default:
			writeAuthError(w, http.StatusInternalServerError, "注销账号失败", "INTERNAL_ERROR")
		}
		return
	}

	if h.deps.CleanupUserData != nil {
		if cerr := h.deps.CleanupUserData(r.Context(), id.User.ID); cerr != nil {
			slog.Warn("auth delete account CleanupUserData failed", "user_id", id.User.ID, "error", cerr)
		}
	}
	h.recordAudit(id.User.ID, id.User.ID, "delete_account", "ok", r, fmt.Sprintf("revoked_sessions=%d", revoked))
	h.clearSessionCookie(w)
	writeAuthJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *LifecycleHandlers) handleAdminAuditLogs(w http.ResponseWriter, r *http.Request) {
	if !h.authorizeAdmin(w, r) {
		return
	}
	q := r.URL.Query()
	action := strings.TrimSpace(q.Get("action"))
	userID := strings.TrimSpace(q.Get("user_id"))
	limit := parseLifecycleQueryInt(q.Get("limit"), 50)
	offset := parseLifecycleQueryInt(q.Get("offset"), 0)

	items, total, err := h.store.ListAuditLogs(action, userID, limit, offset)
	if err != nil {
		writeAuthError(w, http.StatusInternalServerError, "查询安全审计日志失败", "INTERNAL_ERROR")
		return
	}
	writeAuthJSON(w, http.StatusOK, map[string]any{
		"items": items,
		"total": total,
	})
}

func (h *LifecycleHandlers) authorizeAdmin(w http.ResponseWriter, r *http.Request) bool {
	if !h.authEnabled && h.adminDevOpen {
		return true
	}
	id := IdentityFromContext(r.Context())
	if !id.Authenticated || id.User == nil {
		writeAuthError(w, http.StatusUnauthorized, "请先登录管理员账号", "UNAUTHORIZED")
		return false
	}
	if !id.IsAdmin() {
		writeAuthError(w, http.StatusForbidden, "需要管理员权限", "FORBIDDEN")
		return false
	}
	return true
}

func (h *LifecycleHandlers) clearSessionCookie(w http.ResponseWriter) {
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
}

func (h *LifecycleHandlers) recordAudit(actorID, targetUserID, action, result string, r *http.Request, detail string) {
	if h.store == nil {
		return
	}
	clientIP := extractClientIP(r, h.cfg.TrustProxyHeaders)
	userAgent := ""
	if r != nil {
		userAgent = r.UserAgent()
	}
	if err := h.store.RecordAudit(actorID, targetUserID, action, result, clientIP, userAgent, detail); err != nil {
		slog.Warn("auth lifecycle RecordAudit failed", "action", action, "target_user_id", targetUserID, "error", err)
	}
}

func isLifecycleHex16(s string) bool {
	if len(s) != sessionIDPrefixLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func validateLifecycleAvatarURL(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil
	}
	if len(s) > maxAvatarURLLen {
		return "", ErrInvalidProfile
	}
	for i := 0; i < len(s); i++ {
		if s[i] <= 0x20 || s[i] == 0x7f {
			return "", ErrInvalidProfile
		}
	}
	u, err := url.Parse(s)
	if err != nil || u == nil {
		return "", ErrInvalidProfile
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || strings.TrimSpace(u.Host) == "" {
		return "", ErrInvalidProfile
	}
	return s, nil
}

func truncateLifecycleRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	return string(runes[:maxRunes])
}

func parseLifecycleQueryInt(raw string, def int) int {
	s := strings.TrimSpace(raw)
	if s == "" {
		return def
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		return def
	}
	return v
}

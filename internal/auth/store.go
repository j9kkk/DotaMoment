// Package auth 实现账号体系、双通道会话（Cookie + Bearer）、访客签名配额、微信登录与邀请关系绑定。
package auth

import (
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	RoleUser  = "user"
	RoleAdmin = "admin"

	StatusActive = "active"
	StatusBanned = "banned"

	ClientTypeWeb         = "web"
	ClientTypeMiniprogram = "miniprogram"
	ClientTypeDev         = "dev"

	SessionCookieName = "dm_session"
	GuestCookieName   = "dm_guest"

	defaultSessionTTLDays   = 30
	defaultGuestDailyLimit  = 2
	maxSteam32ID            = int64(4294967295)
	sessionTouchMinInterval = 5 * time.Minute
)

var (
	ErrUserNotFound       = errors.New("user not found")
	ErrSessionNotFound    = errors.New("session not found")
	ErrSessionExpired     = errors.New("session expired")
	ErrUserBanned         = errors.New("user is banned")
	ErrGuestQuotaExceeded = errors.New("guest daily quota exceeded")
	ErrReferralNotFound   = errors.New("referral code not found")
	ErrSelfReferral       = errors.New("cannot refer yourself")
	ErrAlreadyReferred    = errors.New("user already bound a referrer")
	ErrInvalidSteam32ID   = errors.New("invalid steam32_id")
)

// BeijingLocation 统一用于访客每日配额日期（UTC+8）。
var BeijingLocation = time.FixedZone("CST", 8*3600)

// BeijingDay 返回指定时间在北京时间（UTC+8）下的 YYYY-MM-DD 日期字符串。
func BeijingDay(t time.Time) string {
	return t.In(BeijingLocation).Format("2006-01-02")
}

// User 表示持久化注册用户（邮箱作为主账号标识，支持后期可选绑定微信/手机/Steam32）。
type User struct {
	ID              string    `json:"user_id"`
	Email           string    `json:"email,omitempty"`
	EmailVerified   bool      `json:"email_verified"`
	Phone           string    `json:"phone,omitempty"`
	HasPassword     bool      `json:"has_password"`
	WeChatBound     bool      `json:"wechat_bound"`
	Role            string    `json:"role"`
	Nickname        string    `json:"nickname"`
	AvatarURL       string    `json:"avatar_url,omitempty"`
	WeChatUnionID   string    `json:"-"`
	WeChatWebOpenID string    `json:"-"`
	WeChatMPOpenID  string    `json:"-"`
	PasswordHash    string    `json:"-"`
	Steam32ID       int64     `json:"steam32_id"`
	ReferralCode    string    `json:"referral_code"`
	ReferredBy      string    `json:"referred_by,omitempty"`
	Status          string    `json:"status"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// Identity 表示当前 HTTP 请求解析出的调用方身份（已登录用户或访客）。
type Identity struct {
	Authenticated bool
	IsGuest       bool
	GuestID       string // 访客标识（无前导 "guest:"）
	User          *User  // Authenticated=true 时非 nil
	TokenHash     string // 当前会话哈希（供 logout 销毁）
	AuthError     string // 会话校验失败原因（如 "USER_BANNED" / "SESSION_EXPIRED"）
}

// OwnerKey 返回用于 jobs.user_id 多租户隔离的稳定归属键：
// 登录用户为 user.ID（"u_..."），访客为 "guest:<guest_id>"。
func (id Identity) OwnerKey() string {
	if id.Authenticated && id.User != nil {
		return id.User.ID
	}
	if id.GuestID != "" {
		return "guest:" + id.GuestID
	}
	return ""
}

// IsAdmin 返回当前身份是否为已登录管理员。
func (id Identity) IsAdmin() bool {
	return id.Authenticated && id.User != nil && id.User.Role == RoleAdmin
}

// GuestQuotaStatus 表示访客当日免费配额使用情况。
type GuestQuotaStatus struct {
	Day       string `json:"day"`
	Used      int    `json:"used"`
	Limit     int    `json:"limit"`
	Remaining int    `json:"remaining"`
}

// Config 控制鉴权、会话、访客配额、邮箱自主注册与微信登录参数。
type Config struct {
	Enabled            bool     // AUTH_ENABLED（默认 false）
	DisableEmailAuth   bool     // AUTH_EMAIL_ENABLED=0 时关闭邮箱注册/登录（默认开启）
	SessionSecret      string   // AUTH_SESSION_SECRET（为空时在 AUTH_ENABLED=1 时自动生成进程临时密钥并打 WARN）
	SessionTTLDays     int      // AUTH_SESSION_TTL_DAYS（默认 30）
	CookieSecure       bool     // AUTH_COOKIE_SECURE（默认 false，生产 HTTPS 设 1）
	DevLoginEnabled    bool     // AUTH_DEV_LOGIN（默认 false，生产严禁开启）
	GuestDailyLimit    int      // GUEST_DAILY_LIMIT（默认 2）
	GuestDailyIPLimit  int      // GUEST_DAILY_IP_LIMIT（默认 GuestDailyLimit*2 = 4）
	AdminUserIDs       []string // ADMIN_USER_IDS（逗号分隔 user_id）
	AdminEmails        []string // ADMIN_EMAILS（逗号分隔邮箱，自动提升为 admin）
	PublicBaseURL      string   // PUBLIC_BASE_URL（拼装微信回调 URL 与邀请链接）
	WeChatWebAppID     string   // WECHAT_WEB_APP_ID
	WeChatWebAppSecret string   // WECHAT_WEB_APP_SECRET
	WeChatWebRedirect  string   // WECHAT_WEB_REDIRECT_URI（默认 {PUBLIC_BASE_URL}/api/auth/wechat/callback）
	WeChatMPAppID       string   // WECHAT_MP_APP_ID
	WeChatMPAppSecret   string   // WECHAT_MP_APP_SECRET
	TrustProxyHeaders   bool     // TRUST_PROXY_HEADERS
	EmailVerifyRequired bool     // AUTH_EMAIL_VERIFY_REQUIRED（默认 false）
	EmailProvider       string   // EMAIL_PROVIDER（"sandbox" | "smtp"，默认 "sandbox"）
	SMTPHost            string   // SMTP_HOST
	SMTPPort            int      // SMTP_PORT（默认 465）
	SMTPUsername        string   // SMTP_USERNAME
	SMTPPassword        string   // SMTP_PASSWORD
	SMTPFrom            string   // SMTP_FROM
}

// EmailAuthEnabled 返回邮箱注册与密码登录是否开启（默认开启）。
func (c Config) EmailAuthEnabled() bool {
	return !c.DisableEmailAuth
}

// ValidateRuntimeConfig 校验运行期鉴权配置是否存在生产自锁风险：
// 当 AUTH_ENABLED=1 且强制邮箱验证（AUTH_EMAIL_VERIFY_REQUIRED=1）且关闭开发登录（AUTH_DEV_LOGIN=0）时，
// 必须配置真实可用的 SMTP 邮件服务，否则拒绝启动。
func ValidateRuntimeConfig(cfg Config) error {
	if !cfg.Enabled || !cfg.EmailVerifyRequired || cfg.DevLoginEnabled {
		return nil
	}
	provider := strings.ToLower(strings.TrimSpace(cfg.EmailProvider))
	host := strings.TrimSpace(cfg.SMTPHost)
	from := strings.TrimSpace(cfg.SMTPFrom)
	if from == "" {
		from = strings.TrimSpace(cfg.SMTPUsername)
	}
	if provider == EmailProviderSandbox || (provider != EmailProviderSMTP && host == "") {
		return errors.New("auth config invalid: AUTH_EMAIL_VERIFY_REQUIRED=1 with AUTH_ENABLED=1 and AUTH_DEV_LOGIN=0 requires a real SMTP email provider (configure EMAIL_PROVIDER=smtp, SMTP_HOST, and SMTP_FROM/SMTP_USERNAME)")
	}
	if provider != "" && provider != EmailProviderSMTP {
		return fmt.Errorf("auth config invalid: unsupported EMAIL_PROVIDER %q when AUTH_EMAIL_VERIFY_REQUIRED=1 (expected %q)", provider, EmailProviderSMTP)
	}
	if host == "" {
		return errors.New("auth config invalid: EMAIL_PROVIDER=smtp requires non-empty SMTP_HOST when AUTH_EMAIL_VERIFY_REQUIRED=1")
	}
	if from == "" {
		return errors.New("auth config invalid: EMAIL_PROVIDER=smtp requires non-empty SMTP_FROM or SMTP_USERNAME when AUTH_EMAIL_VERIFY_REQUIRED=1")
	}
	return nil
}

// ConfigFromEnv 从环境变量加载鉴权配置（全部具备安全默认值）。
func ConfigFromEnv() Config {
	enabled := envBool("AUTH_ENABLED", false)
	emailEnabled := envBool("AUTH_EMAIL_ENABLED", true)
	secret := strings.TrimSpace(os.Getenv("AUTH_SESSION_SECRET"))
	if secret == "" && enabled {
		secret = GenerateEphemeralSecret()
		slog.Warn("AUTH_SESSION_SECRET is not set while AUTH_ENABLED=1; using ephemeral process secret (sessions/guest cookies will reset on restart)")
	}
	guestLimit := envInt("GUEST_DAILY_LIMIT", defaultGuestDailyLimit)
	if guestLimit <= 0 {
		guestLimit = defaultGuestDailyLimit
	}
	guestIPLimit := envInt("GUEST_DAILY_IP_LIMIT", guestLimit*2)
	if guestIPLimit <= 0 {
		guestIPLimit = guestLimit * 2
	}
	ttlDays := envInt("AUTH_SESSION_TTL_DAYS", defaultSessionTTLDays)
	if ttlDays <= 0 {
		ttlDays = defaultSessionTTLDays
	}
	pubBase := strings.TrimRight(strings.TrimSpace(os.Getenv("PUBLIC_BASE_URL")), "/")
	redirectURI := strings.TrimSpace(os.Getenv("WECHAT_WEB_REDIRECT_URI"))
	if redirectURI == "" && pubBase != "" {
		redirectURI = pubBase + "/api/auth/wechat/callback"
	}
	smtpHost := strings.TrimSpace(os.Getenv("SMTP_HOST"))
	emailProvider := strings.ToLower(strings.TrimSpace(os.Getenv("EMAIL_PROVIDER")))
	if emailProvider == "" {
		if smtpHost != "" {
			emailProvider = EmailProviderSMTP
		} else {
			emailProvider = EmailProviderSandbox
		}
	}
	smtpPort := envInt("SMTP_PORT", defaultSMTPPort)
	if smtpPort <= 0 {
		smtpPort = defaultSMTPPort
	}
	return Config{
		Enabled:             enabled,
		DisableEmailAuth:    !emailEnabled,
		SessionSecret:       secret,
		SessionTTLDays:      ttlDays,
		CookieSecure:        envBool("AUTH_COOKIE_SECURE", false),
		DevLoginEnabled:     envBool("AUTH_DEV_LOGIN", false),
		GuestDailyLimit:     guestLimit,
		GuestDailyIPLimit:   guestIPLimit,
		AdminUserIDs:        splitCSV(os.Getenv("ADMIN_USER_IDS")),
		AdminEmails:         splitCSV(os.Getenv("ADMIN_EMAILS")),
		PublicBaseURL:       pubBase,
		WeChatWebAppID:      strings.TrimSpace(os.Getenv("WECHAT_WEB_APP_ID")),
		WeChatWebAppSecret:  strings.TrimSpace(os.Getenv("WECHAT_WEB_APP_SECRET")),
		WeChatWebRedirect:   redirectURI,
		WeChatMPAppID:       strings.TrimSpace(os.Getenv("WECHAT_MP_APP_ID")),
		WeChatMPAppSecret:   strings.TrimSpace(os.Getenv("WECHAT_MP_APP_SECRET")),
		TrustProxyHeaders:   envBool("TRUST_PROXY_HEADERS", false),
		EmailVerifyRequired: envBool("AUTH_EMAIL_VERIFY_REQUIRED", false),
		EmailProvider:       emailProvider,
		SMTPHost:            smtpHost,
		SMTPPort:            smtpPort,
		SMTPUsername:        strings.TrimSpace(os.Getenv("SMTP_USERNAME")),
		SMTPPassword:        strings.TrimSpace(os.Getenv("SMTP_PASSWORD")),
		SMTPFrom:            strings.TrimSpace(os.Getenv("SMTP_FROM")),
	}
}

func normalizeConfig(cfg Config) Config {
	if cfg.SessionTTLDays <= 0 {
		cfg.SessionTTLDays = defaultSessionTTLDays
	}
	if cfg.GuestDailyLimit <= 0 {
		cfg.GuestDailyLimit = defaultGuestDailyLimit
	}
	if cfg.GuestDailyIPLimit <= 0 {
		cfg.GuestDailyIPLimit = cfg.GuestDailyLimit * 2
	}
	cfg.PublicBaseURL = strings.TrimRight(strings.TrimSpace(cfg.PublicBaseURL), "/")
	if strings.TrimSpace(cfg.WeChatWebRedirect) == "" && cfg.PublicBaseURL != "" {
		cfg.WeChatWebRedirect = cfg.PublicBaseURL + "/api/auth/wechat/callback"
	}
	if strings.TrimSpace(cfg.SessionSecret) == "" {
		cfg.SessionSecret = GenerateEphemeralSecret()
		if cfg.Enabled {
			slog.Warn("AUTH_SESSION_SECRET is empty; generated ephemeral signing secret")
		}
	}
	cfg.EmailProvider = strings.ToLower(strings.TrimSpace(cfg.EmailProvider))
	cfg.SMTPHost = strings.TrimSpace(cfg.SMTPHost)
	if cfg.SMTPPort <= 0 {
		cfg.SMTPPort = defaultSMTPPort
	}
	cfg.SMTPUsername = strings.TrimSpace(cfg.SMTPUsername)
	cfg.SMTPFrom = strings.TrimSpace(cfg.SMTPFrom)
	return cfg
}

// Store 持久化用户、会话与访客每日配额，共享 jobs.Store 的同一个 *sql.DB。
type Store struct {
	db          *sql.DB
	cfg         Config
	adminIDs    map[string]struct{}
	adminEmails map[string]struct{}
	now         func() time.Time
}

// NewStore 在共享 SQLite *sql.DB 上初始化 auth 表结构并返回 Store。
func NewStore(db *sql.DB, cfg Config) (*Store, error) {
	if db == nil {
		return nil, errors.New("auth: db is nil")
	}
	norm := normalizeConfig(cfg)
	admins := make(map[string]struct{}, len(norm.AdminUserIDs))
	for _, id := range norm.AdminUserIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			admins[trimmed] = struct{}{}
		}
	}
	adminEmails := make(map[string]struct{}, len(norm.AdminEmails))
	for _, rawEmail := range norm.AdminEmails {
		if trimmed := strings.ToLower(strings.TrimSpace(rawEmail)); trimmed != "" {
			adminEmails[trimmed] = struct{}{}
		}
	}
	s := &Store{
		db:          db,
		cfg:         norm,
		adminIDs:    admins,
		adminEmails: adminEmails,
		now:         time.Now,
	}
	if err := s.Migrate(); err != nil {
		return nil, err
	}
	return s, nil
}

// SessionSecret 返回 Store 规范化后的 HMAC 签名密钥（供 Middleware 与 Handlers 共享）。
func (s *Store) SessionSecret() string {
	return s.cfg.SessionSecret
}

// Config 返回规范化后的配置副本。
func (s *Store) Config() Config {
	return s.cfg
}

// SetClock 覆盖当前时间源（单测用）。
func (s *Store) SetClock(fn func() time.Time) {
	if fn == nil {
		s.now = time.Now
		return
	}
	s.now = fn
}

// Migrate 执行 users / sessions / guest_daily_usage 幂等建表、增量加列与建索引。
func (s *Store) Migrate() error {
	const ddl = `
CREATE TABLE IF NOT EXISTS users (
	id TEXT PRIMARY KEY,
	email TEXT NOT NULL DEFAULT '',
	email_verified INTEGER NOT NULL DEFAULT 0,
	password_hash TEXT NOT NULL DEFAULT '',
	phone TEXT NOT NULL DEFAULT '',
	role TEXT NOT NULL DEFAULT 'user',
	nickname TEXT NOT NULL DEFAULT '',
	avatar_url TEXT NOT NULL DEFAULT '',
	wechat_unionid TEXT NOT NULL DEFAULT '',
	wechat_web_openid TEXT NOT NULL DEFAULT '',
	wechat_mp_openid TEXT NOT NULL DEFAULT '',
	steam32_id INTEGER NOT NULL DEFAULT 0,
	referral_code TEXT NOT NULL UNIQUE,
	referred_by TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'active',
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_users_unionid
	ON users(wechat_unionid) WHERE wechat_unionid != '';
CREATE UNIQUE INDEX IF NOT EXISTS idx_users_web_openid
	ON users(wechat_web_openid) WHERE wechat_web_openid != '';
CREATE UNIQUE INDEX IF NOT EXISTS idx_users_mp_openid
	ON users(wechat_mp_openid) WHERE wechat_mp_openid != '';
CREATE INDEX IF NOT EXISTS idx_users_steam32
	ON users(steam32_id) WHERE steam32_id > 0;

CREATE TABLE IF NOT EXISTS sessions (
	token_hash TEXT PRIMARY KEY,
	user_id TEXT NOT NULL,
	client_type TEXT NOT NULL DEFAULT 'web',
	user_agent TEXT NOT NULL DEFAULT '',
	client_ip TEXT NOT NULL DEFAULT '',
	expires_at INTEGER NOT NULL,
	created_at INTEGER NOT NULL,
	last_seen_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_sessions_user ON sessions(user_id);
CREATE INDEX IF NOT EXISTS idx_sessions_exp ON sessions(expires_at);

CREATE TABLE IF NOT EXISTS guest_daily_usage (
	guest_key TEXT NOT NULL,
	day TEXT NOT NULL,
	used_count INTEGER NOT NULL DEFAULT 0,
	updated_at INTEGER NOT NULL,
	PRIMARY KEY (guest_key, day)
);
CREATE INDEX IF NOT EXISTS idx_guest_daily_day ON guest_daily_usage(day);
`
	if _, err := s.db.Exec(ddl); err != nil {
		return fmt.Errorf("auth migrate: %w", err)
	}

	// 兼容旧版 jobs.db：幂等补齐邮箱、密码哈希、手机号列。
	addCols := []struct {
		name string
		spec string
	}{
		{name: "email", spec: "TEXT NOT NULL DEFAULT ''"},
		{name: "email_verified", spec: "INTEGER NOT NULL DEFAULT 0"},
		{name: "password_hash", spec: "TEXT NOT NULL DEFAULT ''"},
		{name: "phone", spec: "TEXT NOT NULL DEFAULT ''"},
	}
	for _, col := range addCols {
		exists, err := s.hasColumn("users", col.name)
		if err != nil {
			return fmt.Errorf("auth migrate check column %s: %w", col.name, err)
		}
		if !exists {
			if _, err := s.db.Exec(`ALTER TABLE users ADD COLUMN ` + col.name + ` ` + col.spec); err != nil {
				return fmt.Errorf("auth migrate add column %s: %w", col.name, err)
			}
		}
	}

	const idxDDL = `
CREATE UNIQUE INDEX IF NOT EXISTS idx_users_email
	ON users(email) WHERE email != '';
CREATE UNIQUE INDEX IF NOT EXISTS idx_users_phone
	ON users(phone) WHERE phone != '';
`
	if _, err := s.db.Exec(idxDDL); err != nil {
		return fmt.Errorf("auth migrate email/phone indexes: %w", err)
	}
	if err := s.migrateVerifyTables(); err != nil {
		return err
	}
	return nil
}

func (s *Store) hasColumn(table, column string) (bool, error) {
	rows, err := s.db.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			cid       int
			name      string
			ctype     string
			notNull   int
			dfltValue sql.NullString
			pk        int
		)
		if err := rows.Scan(&cid, &name, &ctype, &notNull, &dfltValue, &pk); err != nil {
			return false, err
		}
		if name == column {
			return true, nil
		}
	}
	return false, rows.Err()
}

func (s *Store) hydrateUser(u *User) {
	if u == nil {
		return
	}
	u.HasPassword = u.PasswordHash != ""
	u.WeChatBound = u.WeChatUnionID != "" || u.WeChatWebOpenID != "" || u.WeChatMPOpenID != ""
	if _, ok := s.adminIDs[u.ID]; ok {
		u.Role = RoleAdmin
	}
	if u.Email != "" {
		if _, ok := s.adminEmails[strings.ToLower(u.Email)]; ok {
			u.Role = RoleAdmin
		}
	}
}

const userSelectCols = `id, email, email_verified, password_hash, phone, role, nickname, avatar_url, wechat_unionid, wechat_web_openid, wechat_mp_openid, steam32_id, referral_code, referred_by, status, created_at, updated_at`

func scanUser(scanner interface{ Scan(dest ...any) error }) (*User, error) {
	var u User
	var emailVerifiedInt int
	var createdUnix, updatedUnix int64
	if err := scanner.Scan(
		&u.ID,
		&u.Email,
		&emailVerifiedInt,
		&u.PasswordHash,
		&u.Phone,
		&u.Role,
		&u.Nickname,
		&u.AvatarURL,
		&u.WeChatUnionID,
		&u.WeChatWebOpenID,
		&u.WeChatMPOpenID,
		&u.Steam32ID,
		&u.ReferralCode,
		&u.ReferredBy,
		&u.Status,
		&createdUnix,
		&updatedUnix,
	); err != nil {
		return nil, err
	}
	u.EmailVerified = emailVerifiedInt != 0
	u.HasPassword = u.PasswordHash != ""
	u.WeChatBound = u.WeChatUnionID != "" || u.WeChatWebOpenID != "" || u.WeChatMPOpenID != ""
	u.CreatedAt = time.Unix(createdUnix, 0).UTC()
	u.UpdatedAt = time.Unix(updatedUnix, 0).UTC()
	return &u, nil
}

// GetUserByID 按 user_id 查询用户。
func (s *Store) GetUserByID(id string) (*User, error) {
	row := s.db.QueryRow(`SELECT `+userSelectCols+` FROM users WHERE id = ?`, id)
	u, err := scanUser(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrUserNotFound
	}
	if err != nil {
		return nil, err
	}
	s.hydrateUser(u)
	return u, nil
}

// GetUserByEmail 按规范化邮箱查询用户。
func (s *Store) GetUserByEmail(rawEmail string) (*User, error) {
	email, err := NormalizeEmail(rawEmail)
	if err != nil {
		return nil, ErrUserNotFound
	}
	row := s.db.QueryRow(`SELECT `+userSelectCols+` FROM users WHERE email = ?`, email)
	u, err := scanUser(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrUserNotFound
	}
	if err != nil {
		return nil, err
	}
	s.hydrateUser(u)
	return u, nil
}

// GetUserByReferralCode 按邀请码查询用户（不区分大小写）。
func (s *Store) GetUserByReferralCode(code string) (*User, error) {
	norm := strings.ToUpper(strings.TrimSpace(code))
	if norm == "" {
		return nil, ErrReferralNotFound
	}
	row := s.db.QueryRow(`SELECT `+userSelectCols+` FROM users WHERE referral_code = ?`, norm)
	u, err := scanUser(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrReferralNotFound
	}
	if err != nil {
		return nil, err
	}
	s.hydrateUser(u)
	return u, nil
}

func (s *Store) insertUserTx(tx *sql.Tx, u *User) error {
	nowUnix := s.now().UTC().Unix()
	u.CreatedAt = time.Unix(nowUnix, 0).UTC()
	u.UpdatedAt = u.CreatedAt
	if u.Role == "" {
		u.Role = RoleUser
	}
	if u.Status == "" {
		u.Status = StatusActive
	}
	emailVerifiedInt := 0
	if u.EmailVerified {
		emailVerifiedInt = 1
	}
	for attempt := 0; attempt < 8; attempt++ {
		code, err := NewReferralCode()
		if err != nil {
			return err
		}
		u.ReferralCode = code
		_, err = tx.Exec(`
INSERT INTO users (
	id, email, email_verified, password_hash, phone,
	role, nickname, avatar_url, wechat_unionid, wechat_web_openid, wechat_mp_openid,
	steam32_id, referral_code, referred_by, status, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			u.ID, u.Email, emailVerifiedInt, u.PasswordHash, u.Phone,
			u.Role, u.Nickname, u.AvatarURL, u.WeChatUnionID, u.WeChatWebOpenID, u.WeChatMPOpenID,
			u.Steam32ID, u.ReferralCode, u.ReferredBy, u.Status, nowUnix, nowUnix,
		)
		if err == nil {
			s.hydrateUser(u)
			return nil
		}
		if strings.Contains(err.Error(), "referral_code") {
			continue
		}
		if strings.Contains(err.Error(), "users.email") || strings.Contains(err.Error(), "idx_users_email") {
			return ErrEmailAlreadyExists
		}
		if strings.Contains(err.Error(), "users.phone") || strings.Contains(err.Error(), "idx_users_phone") {
			return ErrPhoneAlreadyBound
		}
		return err
	}
	return errors.New("auth: failed to allocate unique referral_code")
}

// UpsertDevUser 为 dev-login 确定性创建或复用开发用户（相同 username 映射到同一 u_dev_<hash>）。
func (s *Store) UpsertDevUser(username, nickname, role string, steam32ID int64) (*User, bool, error) {
	uname := strings.TrimSpace(username)
	if uname == "" {
		return nil, false, errors.New("username 不能为空")
	}
	if steam32ID < 0 || steam32ID > maxSteam32ID {
		return nil, false, ErrInvalidSteam32ID
	}
	role = strings.TrimSpace(role)
	if role != "" && role != RoleUser && role != RoleAdmin {
		return nil, false, fmt.Errorf("无效 role %q", role)
	}
	nick := strings.TrimSpace(nickname)
	userID := DevUserID(uname)

	tx, err := s.db.Begin()
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()

	row := tx.QueryRow(`SELECT `+userSelectCols+` FROM users WHERE id = ?`, userID)
	existing, err := scanUser(row)
	if err == nil {
		nowUnix := s.now().UTC().Unix()
		if nick != "" {
			existing.Nickname = nick
		}
		if role != "" {
			existing.Role = role
		}
		if steam32ID > 0 {
			existing.Steam32ID = steam32ID
		}
		existing.UpdatedAt = time.Unix(nowUnix, 0).UTC()
		if _, err := tx.Exec(
			`UPDATE users SET nickname = ?, role = ?, steam32_id = ?, updated_at = ? WHERE id = ?`,
			existing.Nickname, existing.Role, existing.Steam32ID, nowUnix, existing.ID,
		); err != nil {
			return nil, false, err
		}
		if err := tx.Commit(); err != nil {
			return nil, false, err
		}
		s.hydrateUser(existing)
		return existing, false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, false, err
	}

	if nick == "" {
		nick = uname
	}
	if role == "" {
		role = RoleUser
	}
	u := &User{
		ID:        userID,
		Role:      role,
		Nickname:  nick,
		Steam32ID: steam32ID,
		Status:    StatusActive,
	}
	if err := s.insertUserTx(tx, u); err != nil {
		return nil, false, err
	}
	if err := tx.Commit(); err != nil {
		return nil, false, err
	}
	return u, true, nil
}

// UpsertWeChatWebUser 按 unionid（优先）或 web openid 创建/复用微信网页登录用户。
func (s *Store) UpsertWeChatWebUser(unionID, webOpenID, nickname, avatarURL string) (*User, bool, error) {
	unionID = strings.TrimSpace(unionID)
	webOpenID = strings.TrimSpace(webOpenID)
	nickname = strings.TrimSpace(nickname)
	avatarURL = strings.TrimSpace(avatarURL)
	if unionID == "" && webOpenID == "" {
		return nil, false, errors.New("wechat unionid and openid are both empty")
	}

	tx, err := s.db.Begin()
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()

	var existing *User
	if unionID != "" {
		u, qerr := scanUser(tx.QueryRow(`SELECT `+userSelectCols+` FROM users WHERE wechat_unionid = ?`, unionID))
		if qerr == nil {
			existing = u
		} else if !errors.Is(qerr, sql.ErrNoRows) {
			return nil, false, qerr
		}
	}
	if existing == nil && webOpenID != "" {
		u, qerr := scanUser(tx.QueryRow(`SELECT `+userSelectCols+` FROM users WHERE wechat_web_openid = ?`, webOpenID))
		if qerr == nil {
			existing = u
		} else if !errors.Is(qerr, sql.ErrNoRows) {
			return nil, false, qerr
		}
	}

	if existing != nil {
		nowUnix := s.now().UTC().Unix()
		if unionID != "" && existing.WeChatUnionID == "" {
			existing.WeChatUnionID = unionID
		}
		if webOpenID != "" && existing.WeChatWebOpenID == "" {
			existing.WeChatWebOpenID = webOpenID
		}
		if nickname != "" {
			existing.Nickname = nickname
		}
		if avatarURL != "" {
			existing.AvatarURL = avatarURL
		}
		existing.UpdatedAt = time.Unix(nowUnix, 0).UTC()
		if _, err := tx.Exec(
			`UPDATE users SET wechat_unionid = ?, wechat_web_openid = ?, nickname = ?, avatar_url = ?, updated_at = ? WHERE id = ?`,
			existing.WeChatUnionID, existing.WeChatWebOpenID, existing.Nickname, existing.AvatarURL, nowUnix, existing.ID,
		); err != nil {
			return nil, false, err
		}
		if err := tx.Commit(); err != nil {
			return nil, false, err
		}
		s.hydrateUser(existing)
		return existing, false, nil
	}

	uid, err := NewUserID()
	if err != nil {
		return nil, false, err
	}
	if nickname == "" {
		nickname = "刀友_" + uid[2:8]
	}
	u := &User{
		ID:              uid,
		Role:            RoleUser,
		Nickname:        nickname,
		AvatarURL:       avatarURL,
		WeChatUnionID:   unionID,
		WeChatWebOpenID: webOpenID,
		Status:          StatusActive,
	}
	if err := s.insertUserTx(tx, u); err != nil {
		return nil, false, err
	}
	if err := tx.Commit(); err != nil {
		return nil, false, err
	}
	return u, true, nil
}

// UpsertWeChatMPUser 按 unionid（优先）或 mp openid 创建/复用微信小程序登录用户。
func (s *Store) UpsertWeChatMPUser(unionID, mpOpenID, nickname, avatarURL string) (*User, bool, error) {
	unionID = strings.TrimSpace(unionID)
	mpOpenID = strings.TrimSpace(mpOpenID)
	nickname = strings.TrimSpace(nickname)
	avatarURL = strings.TrimSpace(avatarURL)
	if unionID == "" && mpOpenID == "" {
		return nil, false, errors.New("wechat mp unionid and openid are both empty")
	}

	tx, err := s.db.Begin()
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()

	var existing *User
	if unionID != "" {
		u, qerr := scanUser(tx.QueryRow(`SELECT `+userSelectCols+` FROM users WHERE wechat_unionid = ?`, unionID))
		if qerr == nil {
			existing = u
		} else if !errors.Is(qerr, sql.ErrNoRows) {
			return nil, false, qerr
		}
	}
	if existing == nil && mpOpenID != "" {
		u, qerr := scanUser(tx.QueryRow(`SELECT `+userSelectCols+` FROM users WHERE wechat_mp_openid = ?`, mpOpenID))
		if qerr == nil {
			existing = u
		} else if !errors.Is(qerr, sql.ErrNoRows) {
			return nil, false, qerr
		}
	}

	if existing != nil {
		nowUnix := s.now().UTC().Unix()
		if unionID != "" && existing.WeChatUnionID == "" {
			existing.WeChatUnionID = unionID
		}
		if mpOpenID != "" && existing.WeChatMPOpenID == "" {
			existing.WeChatMPOpenID = mpOpenID
		}
		if nickname != "" {
			existing.Nickname = nickname
		}
		if avatarURL != "" {
			existing.AvatarURL = avatarURL
		}
		existing.UpdatedAt = time.Unix(nowUnix, 0).UTC()
		if _, err := tx.Exec(
			`UPDATE users SET wechat_unionid = ?, wechat_mp_openid = ?, nickname = ?, avatar_url = ?, updated_at = ? WHERE id = ?`,
			existing.WeChatUnionID, existing.WeChatMPOpenID, existing.Nickname, existing.AvatarURL, nowUnix, existing.ID,
		); err != nil {
			return nil, false, err
		}
		if err := tx.Commit(); err != nil {
			return nil, false, err
		}
		s.hydrateUser(existing)
		return existing, false, nil
	}

	uid, err := NewUserID()
	if err != nil {
		return nil, false, err
	}
	if nickname == "" {
		nickname = "刀友_" + uid[2:8]
	}
	u := &User{
		ID:             uid,
		Role:           RoleUser,
		Nickname:       nickname,
		AvatarURL:      avatarURL,
		WeChatUnionID:  unionID,
		WeChatMPOpenID: mpOpenID,
		Status:         StatusActive,
	}
	if err := s.insertUserTx(tx, u); err != nil {
		return nil, false, err
	}
	if err := tx.Commit(); err != nil {
		return nil, false, err
	}
	return u, true, nil
}

// RegisterEmailUser 使用邮箱作为账号主标识自主注册新用户。
func (s *Store) RegisterEmailUser(rawEmail, password, nickname string, steam32ID int64) (*User, error) {
	return s.RegisterEmailUserVerified(rawEmail, password, nickname, steam32ID, false)
}

// AuthenticateEmailUser 校验邮箱与密码，通过后返回活跃用户。
func (s *Store) AuthenticateEmailUser(rawEmail, password string) (*User, error) {
	email, err := NormalizeEmail(rawEmail)
	if err != nil || strings.TrimSpace(password) == "" {
		dummyPasswordVerify(password)
		return nil, ErrInvalidCredentials
	}
	u, err := scanUser(s.db.QueryRow(`SELECT `+userSelectCols+` FROM users WHERE email = ?`, email))
	if errors.Is(err, sql.ErrNoRows) {
		dummyPasswordVerify(password)
		return nil, ErrInvalidCredentials
	}
	if err != nil {
		return nil, err
	}
	if u.PasswordHash == "" || !VerifyPassword(password, u.PasswordHash) {
		return nil, ErrInvalidCredentials
	}
	if u.Status != StatusActive {
		return nil, ErrUserBanned
	}
	s.hydrateUser(u)
	return u, nil
}

// UpdateEmail 为已登录用户绑定主邮箱或修改邮箱（若已有密码则需校验 currentPassword；若无密码可同时设置初始 newPassword）。
func (s *Store) UpdateEmail(userID, rawEmail, currentPassword, newPassword string) (*User, error) {
	return s.UpdateEmailVerified(userID, rawEmail, currentPassword, newPassword, false)
}

// UpdatePassword 为已登录用户设置或修改登录密码。
func (s *Store) UpdatePassword(userID, currentPassword, newPassword string) error {
	if err := ValidatePassword(newPassword); err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	u, err := scanUser(tx.QueryRow(`SELECT `+userSelectCols+` FROM users WHERE id = ?`, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return ErrUserNotFound
	}
	if err != nil {
		return err
	}
	if u.PasswordHash != "" && !VerifyPassword(currentPassword, u.PasswordHash) {
		return ErrInvalidCredentials
	}
	pwHash, err := HashPassword(newPassword)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(
		`UPDATE users SET password_hash = ?, updated_at = ? WHERE id = ?`,
		pwHash, s.now().UTC().Unix(), userID,
	); err != nil {
		return err
	}
	return tx.Commit()
}

// UpdatePhone 绑定、修改或解绑（空串）用户的可选手机号。
func (s *Store) UpdatePhone(userID, rawPhone string) (string, error) {
	phone, err := NormalizePhone(rawPhone)
	if err != nil {
		return "", err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()

	var exists int
	if err := tx.QueryRow(`SELECT 1 FROM users WHERE id = ?`, userID).Scan(&exists); errors.Is(err, sql.ErrNoRows) {
		return "", ErrUserNotFound
	} else if err != nil {
		return "", err
	}

	if phone != "" {
		var holderID string
		err := tx.QueryRow(`SELECT id FROM users WHERE phone = ? AND id != ? LIMIT 1`, phone, userID).Scan(&holderID)
		if err == nil {
			return "", ErrPhoneAlreadyBound
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return "", err
		}
	}

	if _, err := tx.Exec(
		`UPDATE users SET phone = ?, updated_at = ? WHERE id = ?`,
		phone, s.now().UTC().Unix(), userID,
	); err != nil {
		if strings.Contains(err.Error(), "users.phone") || strings.Contains(err.Error(), "idx_users_phone") {
			return "", ErrPhoneAlreadyBound
		}
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return phone, nil
}

// BindWeChatWeb 将微信开放平台身份绑定到已有注册账号（已被其他账号绑定则返回 ErrWeChatAlreadyBound）。
func (s *Store) BindWeChatWeb(userID, unionID, webOpenID, nickname, avatarURL string) (*User, error) {
	unionID = strings.TrimSpace(unionID)
	webOpenID = strings.TrimSpace(webOpenID)
	nickname = strings.TrimSpace(nickname)
	avatarURL = strings.TrimSpace(avatarURL)
	if unionID == "" && webOpenID == "" {
		return nil, errors.New("wechat unionid and openid are both empty")
	}

	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	u, err := scanUser(tx.QueryRow(`SELECT `+userSelectCols+` FROM users WHERE id = ?`, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrUserNotFound
	}
	if err != nil {
		return nil, err
	}
	if unionID != "" {
		var holderID string
		qerr := tx.QueryRow(`SELECT id FROM users WHERE wechat_unionid = ? AND id != ? LIMIT 1`, unionID, userID).Scan(&holderID)
		if qerr == nil {
			return nil, ErrWeChatAlreadyBound
		}
		if !errors.Is(qerr, sql.ErrNoRows) {
			return nil, qerr
		}
	}
	if webOpenID != "" {
		var holderID string
		qerr := tx.QueryRow(`SELECT id FROM users WHERE wechat_web_openid = ? AND id != ? LIMIT 1`, webOpenID, userID).Scan(&holderID)
		if qerr == nil {
			return nil, ErrWeChatAlreadyBound
		}
		if !errors.Is(qerr, sql.ErrNoRows) {
			return nil, qerr
		}
	}

	if unionID != "" {
		u.WeChatUnionID = unionID
	}
	if webOpenID != "" {
		u.WeChatWebOpenID = webOpenID
	}
	if u.Nickname == "" && nickname != "" {
		u.Nickname = nickname
	}
	if u.AvatarURL == "" && avatarURL != "" {
		u.AvatarURL = avatarURL
	}
	nowUnix := s.now().UTC().Unix()
	if _, err := tx.Exec(
		`UPDATE users SET wechat_unionid = ?, wechat_web_openid = ?, nickname = ?, avatar_url = ?, updated_at = ? WHERE id = ?`,
		u.WeChatUnionID, u.WeChatWebOpenID, u.Nickname, u.AvatarURL, nowUnix, userID,
	); err != nil {
		if strings.Contains(err.Error(), "wechat_unionid") || strings.Contains(err.Error(), "wechat_web_openid") {
			return nil, ErrWeChatAlreadyBound
		}
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	u.UpdatedAt = time.Unix(nowUnix, 0).UTC()
	s.hydrateUser(u)
	return u, nil
}

// BindWeChatMP 将微信小程序身份绑定到已有注册账号（已被其他账号绑定则返回 ErrWeChatAlreadyBound）。
func (s *Store) BindWeChatMP(userID, unionID, mpOpenID, nickname, avatarURL string) (*User, error) {
	unionID = strings.TrimSpace(unionID)
	mpOpenID = strings.TrimSpace(mpOpenID)
	nickname = strings.TrimSpace(nickname)
	avatarURL = strings.TrimSpace(avatarURL)
	if unionID == "" && mpOpenID == "" {
		return nil, errors.New("wechat mp unionid and openid are both empty")
	}

	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	u, err := scanUser(tx.QueryRow(`SELECT `+userSelectCols+` FROM users WHERE id = ?`, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrUserNotFound
	}
	if err != nil {
		return nil, err
	}
	if unionID != "" {
		var holderID string
		qerr := tx.QueryRow(`SELECT id FROM users WHERE wechat_unionid = ? AND id != ? LIMIT 1`, unionID, userID).Scan(&holderID)
		if qerr == nil {
			return nil, ErrWeChatAlreadyBound
		}
		if !errors.Is(qerr, sql.ErrNoRows) {
			return nil, qerr
		}
	}
	if mpOpenID != "" {
		var holderID string
		qerr := tx.QueryRow(`SELECT id FROM users WHERE wechat_mp_openid = ? AND id != ? LIMIT 1`, mpOpenID, userID).Scan(&holderID)
		if qerr == nil {
			return nil, ErrWeChatAlreadyBound
		}
		if !errors.Is(qerr, sql.ErrNoRows) {
			return nil, qerr
		}
	}
	if (u.WeChatMPOpenID != "" && mpOpenID != "" && u.WeChatMPOpenID != mpOpenID) ||
		(u.WeChatUnionID != "" && unionID != "" && u.WeChatUnionID != unionID) {
		return nil, ErrAccountWeChatBound
	}

	if unionID != "" {
		u.WeChatUnionID = unionID
	}
	if mpOpenID != "" {
		u.WeChatMPOpenID = mpOpenID
	}
	if u.Nickname == "" && nickname != "" {
		u.Nickname = nickname
	}
	if u.AvatarURL == "" && avatarURL != "" {
		u.AvatarURL = avatarURL
	}
	nowUnix := s.now().UTC().Unix()
	if _, err := tx.Exec(
		`UPDATE users SET wechat_unionid = ?, wechat_mp_openid = ?, nickname = ?, avatar_url = ?, updated_at = ? WHERE id = ?`,
		u.WeChatUnionID, u.WeChatMPOpenID, u.Nickname, u.AvatarURL, nowUnix, userID,
	); err != nil {
		if strings.Contains(err.Error(), "wechat_unionid") || strings.Contains(err.Error(), "wechat_mp_openid") {
			return nil, ErrWeChatAlreadyBound
		}
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	u.UpdatedAt = time.Unix(nowUnix, 0).UTC()
	s.hydrateUser(u)
	return u, nil
}

// UnbindWeChat 解绑账号的微信关联；仅当账号已配置邮箱与密码时允许解绑，防止失去唯一登录方式。
func (s *Store) UnbindWeChat(userID string) (*User, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	u, err := scanUser(tx.QueryRow(`SELECT `+userSelectCols+` FROM users WHERE id = ?`, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrUserNotFound
	}
	if err != nil {
		return nil, err
	}
	if u.Email == "" || u.PasswordHash == "" {
		return nil, ErrCannotUnbindLastLogin
	}
	nowUnix := s.now().UTC().Unix()
	if _, err := tx.Exec(
		`UPDATE users SET wechat_unionid = '', wechat_web_openid = '', wechat_mp_openid = '', updated_at = ? WHERE id = ?`,
		nowUnix, userID,
	); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	u.WeChatUnionID = ""
	u.WeChatWebOpenID = ""
	u.WeChatMPOpenID = ""
	u.UpdatedAt = time.Unix(nowUnix, 0).UTC()
	s.hydrateUser(u)
	return u, nil
}

// UpdateSteam32 绑定或解绑（0）用户的 Steam32 ID。
func (s *Store) UpdateSteam32(userID string, steam32ID int64) error {
	if steam32ID < 0 || steam32ID > maxSteam32ID {
		return ErrInvalidSteam32ID
	}
	res, err := s.db.Exec(
		`UPDATE users SET steam32_id = ?, updated_at = ? WHERE id = ?`,
		steam32ID, s.now().UTC().Unix(), userID,
	)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrUserNotFound
	}
	return nil
}

// BindReferrer 为被邀请用户终身绑定一次邀请人（禁止自邀与重复绑定）。
func (s *Store) BindReferrer(inviteeUserID, referralCode string) (*User, error) {
	code := strings.ToUpper(strings.TrimSpace(referralCode))
	if code == "" {
		return nil, ErrReferralNotFound
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	inviter, err := scanUser(tx.QueryRow(`SELECT `+userSelectCols+` FROM users WHERE referral_code = ?`, code))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrReferralNotFound
	}
	if err != nil {
		return nil, err
	}
	if inviter.ID == inviteeUserID {
		return nil, ErrSelfReferral
	}

	invitee, err := scanUser(tx.QueryRow(`SELECT `+userSelectCols+` FROM users WHERE id = ?`, inviteeUserID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrUserNotFound
	}
	if err != nil {
		return nil, err
	}
	if invitee.ReferredBy != "" {
		return nil, ErrAlreadyReferred
	}

	res, err := tx.Exec(
		`UPDATE users SET referred_by = ?, updated_at = ? WHERE id = ? AND referred_by = ''`,
		inviter.ID, s.now().UTC().Unix(), inviteeUserID,
	)
	if err != nil {
		return nil, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, ErrAlreadyReferred
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.hydrateUser(inviter)
	return inviter, nil
}

// CreateSession 生成随机 32 字节会话令牌并将 SHA-256 哈希写入 sessions 表。
func (s *Store) CreateSession(userID, clientType, userAgent, clientIP string) (rawToken, tokenHash string, expiresAt time.Time, err error) {
	rawToken, tokenHash, err = GenerateSessionToken()
	if err != nil {
		return "", "", time.Time{}, err
	}
	if clientType == "" {
		clientType = ClientTypeWeb
	}
	now := s.now().UTC()
	expiresAt = now.Add(time.Duration(s.cfg.SessionTTLDays) * 24 * time.Hour)
	_, err = s.db.Exec(`
INSERT INTO sessions (token_hash, user_id, client_type, user_agent, client_ip, expires_at, created_at, last_seen_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		tokenHash, userID, clientType, userAgent, clientIP, expiresAt.Unix(), now.Unix(), now.Unix(),
	)
	if err != nil {
		return "", "", time.Time{}, err
	}
	return rawToken, tokenHash, expiresAt, nil
}

// GetSessionUser 校验会话令牌并返回对应活跃用户与 token_hash；超过 5 分钟惰性刷新 last_seen_at。
func (s *Store) GetSessionUser(rawToken string, now time.Time) (*User, string, error) {
	rawToken = strings.TrimSpace(rawToken)
	if rawToken == "" {
		return nil, "", ErrSessionNotFound
	}
	tokenHash := HashToken(rawToken)
	if now.IsZero() {
		now = s.now()
	}
	nowUTC := now.UTC()

	var (
		u                User
		emailVerifiedInt int
		createdUnix      int64
		updatedUnix      int64
		expiresUnix      int64
		lastSeen         int64
	)
	err := s.db.QueryRow(`
SELECT
	u.id, u.email, u.email_verified, u.password_hash, u.phone,
	u.role, u.nickname, u.avatar_url, u.wechat_unionid, u.wechat_web_openid, u.wechat_mp_openid,
	u.steam32_id, u.referral_code, u.referred_by, u.status, u.created_at, u.updated_at,
	s.expires_at, s.last_seen_at
FROM sessions s
JOIN users u ON u.id = s.user_id
WHERE s.token_hash = ?`, tokenHash).Scan(
		&u.ID, &u.Email, &emailVerifiedInt, &u.PasswordHash, &u.Phone,
		&u.Role, &u.Nickname, &u.AvatarURL, &u.WeChatUnionID, &u.WeChatWebOpenID, &u.WeChatMPOpenID,
		&u.Steam32ID, &u.ReferralCode, &u.ReferredBy, &u.Status, &createdUnix, &updatedUnix,
		&expiresUnix, &lastSeen,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", ErrSessionNotFound
	}
	if err != nil {
		return nil, "", err
	}
	if nowUTC.Unix() >= expiresUnix {
		_, _ = s.db.Exec(`DELETE FROM sessions WHERE token_hash = ?`, tokenHash)
		return nil, "", ErrSessionExpired
	}
	if u.Status != StatusActive {
		return nil, "", ErrUserBanned
	}
	u.EmailVerified = emailVerifiedInt != 0
	u.CreatedAt = time.Unix(createdUnix, 0).UTC()
	u.UpdatedAt = time.Unix(updatedUnix, 0).UTC()
	s.hydrateUser(&u)

	if nowUTC.Sub(time.Unix(lastSeen, 0).UTC()) >= sessionTouchMinInterval {
		_, _ = s.db.Exec(`UPDATE sessions SET last_seen_at = ? WHERE token_hash = ?`, nowUTC.Unix(), tokenHash)
	}
	return &u, tokenHash, nil
}

// DeleteSessionByHash 按哈希销毁会话。
func (s *Store) DeleteSessionByHash(tokenHash string) error {
	if tokenHash == "" {
		return nil
	}
	_, err := s.db.Exec(`DELETE FROM sessions WHERE token_hash = ?`, tokenHash)
	return err
}

// DeleteSessionByToken 按明文令牌销毁会话。
func (s *Store) DeleteSessionByToken(rawToken string) error {
	rawToken = strings.TrimSpace(rawToken)
	if rawToken == "" {
		return nil
	}
	return s.DeleteSessionByHash(HashToken(rawToken))
}

// PruneExpiredSessions 清理已过期会话。
func (s *Store) PruneExpiredSessions(now time.Time) (int64, error) {
	if now.IsZero() {
		now = s.now()
	}
	res, err := s.db.Exec(`DELETE FROM sessions WHERE expires_at <= ?`, now.UTC().Unix())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// GetGuestQuota 查询访客当日免费配额（综合 gid 与 ip 两个维度的剩余额度）。
func (s *Store) GetGuestQuota(guestID, clientIP string, now time.Time) (GuestQuotaStatus, error) {
	if now.IsZero() {
		now = s.now()
	}
	day := BeijingDay(now)
	limit := s.cfg.GuestDailyLimit
	ipLimit := s.cfg.GuestDailyIPLimit

	gid := normalizeGuestKeySuffix(guestID)
	gidUsed := 0
	if gid != "" {
		var err error
		gidUsed, err = s.queryGuestUsage(s.db, "gid:"+gid, day)
		if err != nil {
			return GuestQuotaStatus{}, err
		}
	}
	gidRem := limit - gidUsed
	if gidRem < 0 {
		gidRem = 0
	}

	remaining := gidRem
	clientIP = strings.TrimSpace(clientIP)
	if clientIP != "" {
		ipUsed, err := s.queryGuestUsage(s.db, "ip:"+clientIP, day)
		if err != nil {
			return GuestQuotaStatus{}, err
		}
		ipRem := ipLimit - ipUsed
		if ipRem < 0 {
			ipRem = 0
		}
		if ipRem < remaining {
			remaining = ipRem
		}
	}

	used := gidUsed
	if limit-remaining > used {
		used = limit - remaining
	}
	if used > limit {
		used = limit
	}
	return GuestQuotaStatus{
		Day:       day,
		Used:      used,
		Limit:     limit,
		Remaining: remaining,
	}, nil
}

// ConsumeGuestQuotaTx 在同一事务内原子校验并递增访客 gid 与 ip 双维度当日配额。
func (s *Store) ConsumeGuestQuotaTx(tx *sql.Tx, guestID, clientIP string, now time.Time) error {
	if tx == nil {
		return errors.New("auth: tx is nil")
	}
	if now.IsZero() {
		now = s.now()
	}
	day := BeijingDay(now)
	nowUnix := now.UTC().Unix()

	gid := normalizeGuestKeySuffix(guestID)
	clientIP = strings.TrimSpace(clientIP)
	if gid == "" && clientIP == "" {
		return ErrGuestQuotaExceeded
	}

	if gid != "" {
		gidUsed, err := s.queryGuestUsage(tx, "gid:"+gid, day)
		if err != nil {
			return err
		}
		if gidUsed >= s.cfg.GuestDailyLimit {
			return ErrGuestQuotaExceeded
		}
	}
	if clientIP != "" {
		ipUsed, err := s.queryGuestUsage(tx, "ip:"+clientIP, day)
		if err != nil {
			return err
		}
		if ipUsed >= s.cfg.GuestDailyIPLimit {
			return ErrGuestQuotaExceeded
		}
	}

	if gid != "" {
		if err := s.incGuestUsageTx(tx, "gid:"+gid, day, nowUnix); err != nil {
			return err
		}
	}
	if clientIP != "" {
		if err := s.incGuestUsageTx(tx, "ip:"+clientIP, day, nowUnix); err != nil {
			return err
		}
	}
	return nil
}

// RefundGuestQuotaTx 在同一事务内原子回退访客当日配额（MAX(0, used_count - 1)）。
// 若 guestID 已迁移为注册用户 ID（如 "u_..."）则安全跳过 gid 回退，防止写入脏 gid:u_... 键。
func (s *Store) RefundGuestQuotaTx(tx *sql.Tx, guestID, clientIP, day string) error {
	if tx == nil {
		return errors.New("auth: tx is nil")
	}
	day = strings.TrimSpace(day)
	if day == "" {
		day = BeijingDay(s.now())
	}
	nowUnix := s.now().UTC().Unix()

	gid := normalizeGuestKeySuffix(guestID)
	if gid != "" {
		if _, err := tx.Exec(
			`UPDATE guest_daily_usage SET used_count = MAX(0, used_count - 1), updated_at = ? WHERE guest_key = ? AND day = ?`,
			nowUnix, "gid:"+gid, day,
		); err != nil {
			return err
		}
	}
	clientIP = strings.TrimSpace(clientIP)
	if clientIP != "" {
		if _, err := tx.Exec(
			`UPDATE guest_daily_usage SET used_count = MAX(0, used_count - 1), updated_at = ? WHERE guest_key = ? AND day = ?`,
			nowUnix, "ip:"+clientIP, day,
		); err != nil {
			return err
		}
	}
	return nil
}

// normalizeGuestKeySuffix 将 "guest:<gid>" 或 "<gid>" 统一提取为干净的 guest_id；
// 若传入已迁移的注册用户 ID（"u_..."）则返回空串以避免生成脏键。
func normalizeGuestKeySuffix(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(s, "guest:") {
		s = strings.TrimPrefix(s, "guest:")
	}
	if strings.HasPrefix(s, "u_") {
		return ""
	}
	return s
}

type rowQuerier interface {
	QueryRow(query string, args ...any) *sql.Row
}

func (s *Store) queryGuestUsage(q rowQuerier, guestKey, day string) (int, error) {
	var used int
	err := q.QueryRow(`SELECT used_count FROM guest_daily_usage WHERE guest_key = ? AND day = ?`, guestKey, day).Scan(&used)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return used, err
}

func (s *Store) incGuestUsageTx(tx *sql.Tx, guestKey, day string, nowUnix int64) error {
	_, err := tx.Exec(`
INSERT INTO guest_daily_usage (guest_key, day, used_count, updated_at)
VALUES (?, ?, 1, ?)
ON CONFLICT(guest_key, day) DO UPDATE SET used_count = used_count + 1, updated_at = excluded.updated_at`,
		guestKey, day, nowUnix,
	)
	return err
}

// ListUsers 按关键字分页查询用户列表（供管理后台使用；严格先关闭 rows 再无嵌套查询）。
func (s *Store) ListUsers(q string, limit, offset int) ([]User, int, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	if offset < 0 {
		offset = 0
	}
	q = strings.TrimSpace(q)

	var (
		total int
		err   error
	)
	if q == "" {
		err = s.db.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&total)
	} else {
		like := "%" + q + "%"
		err = s.db.QueryRow(
			`SELECT COUNT(*) FROM users WHERE id LIKE ? OR email LIKE ? OR phone LIKE ? OR nickname LIKE ? OR referral_code LIKE ? OR CAST(steam32_id AS TEXT) = ?`,
			like, like, like, like, like, q,
		).Scan(&total)
	}
	if err != nil {
		return nil, 0, err
	}

	var rows *sql.Rows
	if q == "" {
		rows, err = s.db.Query(
			`SELECT `+userSelectCols+` FROM users ORDER BY created_at DESC LIMIT ? OFFSET ?`,
			limit, offset,
		)
	} else {
		like := "%" + q + "%"
		rows, err = s.db.Query(
			`SELECT `+userSelectCols+` FROM users WHERE id LIKE ? OR email LIKE ? OR phone LIKE ? OR nickname LIKE ? OR referral_code LIKE ? OR CAST(steam32_id AS TEXT) = ? ORDER BY created_at DESC LIMIT ? OFFSET ?`,
			like, like, like, like, like, q, limit, offset,
		)
	}
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	out := make([]User, 0)
	for rows.Next() {
		u, serr := scanUser(rows)
		if serr != nil {
			return nil, 0, serr
		}
		s.hydrateUser(u)
		out = append(out, *u)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	return out, total, nil
}

// UpdateUserStatus 更新用户账号状态（active / banned）；封禁时同事务吊销该用户全部活跃会话立即踢下线。
func (s *Store) UpdateUserStatus(userID, status string) (*User, int64, error) {
	status = strings.TrimSpace(status)
	if status != StatusActive && status != StatusBanned {
		return nil, 0, fmt.Errorf("auth: invalid status %q", status)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, 0, err
	}
	defer tx.Rollback()

	u, err := scanUser(tx.QueryRow(`SELECT `+userSelectCols+` FROM users WHERE id = ?`, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, 0, ErrUserNotFound
	}
	if err != nil {
		return nil, 0, err
	}

	nowUnix := s.now().UTC().Unix()
	if _, err := tx.Exec(`UPDATE users SET status = ?, updated_at = ? WHERE id = ?`, status, nowUnix, userID); err != nil {
		return nil, 0, err
	}
	var revoked int64
	if status == StatusBanned {
		res, derr := tx.Exec(`DELETE FROM sessions WHERE user_id = ?`, userID)
		if derr != nil {
			return nil, 0, derr
		}
		revoked, _ = res.RowsAffected()
	}
	if err := tx.Commit(); err != nil {
		return nil, 0, err
	}
	u.Status = status
	u.UpdatedAt = time.Unix(nowUnix, 0).UTC()
	s.hydrateUser(u)
	return u, revoked, nil
}

// UpdateUserRole 更新用户角色（user / admin）；受 ADMIN_USER_IDS / ADMIN_EMAILS 环境变量锁定的超管不可降权。
func (s *Store) UpdateUserRole(userID, role string) (*User, error) {
	role = strings.TrimSpace(role)
	if role != RoleUser && role != RoleAdmin {
		return nil, fmt.Errorf("auth: invalid role %q", role)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	u, err := scanUser(tx.QueryRow(`SELECT `+userSelectCols+` FROM users WHERE id = ?`, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrUserNotFound
	}
	if err != nil {
		return nil, err
	}
	if role != RoleAdmin {
		if _, pinnedID := s.adminIDs[u.ID]; pinnedID {
			return nil, errors.New("该超管由环境变量 ADMIN_USER_IDS 锁定，无法降权")
		}
		if u.Email != "" {
			if _, pinnedEmail := s.adminEmails[strings.ToLower(u.Email)]; pinnedEmail {
				return nil, errors.New("该超管由环境变量 ADMIN_EMAILS 锁定，无法降权")
			}
		}
	}

	nowUnix := s.now().UTC().Unix()
	if _, err := tx.Exec(`UPDATE users SET role = ?, updated_at = ? WHERE id = ?`, role, nowUnix, userID); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	u.Role = role
	u.UpdatedAt = time.Unix(nowUnix, 0).UTC()
	s.hydrateUser(u)
	return u, nil
}

// CountUsers 返回注册用户总数。
func (s *Store) CountUsers() (int, error) {
	var total int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&total)
	return total, err
}

func envBool(key string, def bool) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(key))) {
	case "":
		return def
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return def
	}
}

func envInt(key string, def int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return def
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return def
	}
	return v
}

func splitCSV(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if s := strings.TrimSpace(part); s != "" {
			out = append(out, s)
		}
	}
	return out
}

package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"
)

const (
	VerifyPurposeRegister      = "register"
	VerifyPurposeResetPassword = "reset_password"
	VerifyPurposeBindEmail     = "bind_email"

	verifyCodeLength      = 6
	verifyCodeTTL         = 10 * time.Minute
	verifyCodeCooldownSec = 60
	verifyCodeMaxAttempts = 5
	verifyCodeDailyEmail  = 10
	verifyCodeDailyIP     = 30
)

var (
	ErrInvalidVerifyPurpose = errors.New("invalid verification purpose")
	ErrCodeRequired         = errors.New("verification code is required")
	ErrCodeInvalid          = errors.New("invalid verification code")
	ErrCodeExpired          = errors.New("verification code expired")
	ErrCodeTooManyAttempts  = errors.New("verification code invalidated after too many attempts")
	ErrCodeCooldown         = errors.New("verification code sent too recently")
	ErrCodeRateLimited      = errors.New("verification code daily limit exceeded")
)

func isValidVerifyPurpose(purpose string) bool {
	switch purpose {
	case VerifyPurposeRegister, VerifyPurposeResetPassword, VerifyPurposeBindEmail:
		return true
	default:
		return false
	}
}

func (s *Store) migrateVerifyTables() error {
	const ddl = `
CREATE TABLE IF NOT EXISTS email_verification_codes (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	email TEXT NOT NULL,
	purpose TEXT NOT NULL,
	code_hash TEXT NOT NULL,
	expires_at INTEGER NOT NULL,
	attempts INTEGER NOT NULL DEFAULT 0,
	used_at INTEGER NOT NULL DEFAULT 0,
	client_ip TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_evc_email_purpose_created
	ON email_verification_codes(email, purpose, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_evc_ip_created
	ON email_verification_codes(client_ip, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_evc_expires
	ON email_verification_codes(expires_at);
`
	if _, err := s.db.Exec(ddl); err != nil {
		return fmt.Errorf("auth migrate verify tables: %w", err)
	}
	return nil
}

func generateSixDigitCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", fmt.Errorf("auth: generate verification code: %w", err)
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

func hashVerificationCode(secret []byte, email, purpose, code string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("auth: generate verification code salt: %w", err)
	}
	saltHex := hex.EncodeToString(salt)
	macHex := computeVerificationCodeMAC(secret, email, purpose, saltHex, code)
	return saltHex + ":" + macHex, nil
}

func verifyVerificationCodeHash(secret []byte, email, purpose, code, storedHash string) bool {
	sep := strings.IndexByte(storedHash, ':')
	if sep <= 0 || sep >= len(storedHash)-1 {
		return false
	}
	saltHex := storedHash[:sep]
	wantHex := storedHash[sep+1:]
	wantBytes, err := hex.DecodeString(wantHex)
	if err != nil || len(wantBytes) != sha256.Size {
		return false
	}
	gotHex := computeVerificationCodeMAC(secret, email, purpose, saltHex, code)
	gotBytes, err := hex.DecodeString(gotHex)
	if err != nil || len(gotBytes) != sha256.Size {
		return false
	}
	return hmac.Equal(gotBytes, wantBytes)
}

func computeVerificationCodeMAC(secret []byte, email, purpose, saltHex, code string) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte("dm_evc:"))
	mac.Write([]byte(purpose))
	mac.Write([]byte(":"))
	mac.Write([]byte(email))
	mac.Write([]byte(":"))
	mac.Write([]byte(saltHex))
	mac.Write([]byte(":"))
	mac.Write([]byte(code))
	return hex.EncodeToString(mac.Sum(nil))
}

func beijingDayBounds(t time.Time) (startUnix, endUnix int64) {
	loc := t.In(BeijingLocation)
	dayStart := time.Date(loc.Year(), loc.Month(), loc.Day(), 0, 0, 0, 0, BeijingLocation)
	dayEnd := dayStart.Add(24 * time.Hour)
	return dayStart.Unix(), dayEnd.Unix()
}

// EmailExists 返回指定邮箱是否已注册为活跃或历史用户。
func (s *Store) EmailExists(rawEmail string) (bool, error) {
	email, err := NormalizeEmail(rawEmail)
	if err != nil {
		return false, err
	}
	var one int
	err = s.db.QueryRow(`SELECT 1 FROM users WHERE email = ? LIMIT 1`, email).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// CreateVerificationCode 生成 6 位随机数字验证码并以加盐 HMAC-SHA256 落库（绝不存明文），
// 同时实施 60s 冷却、单邮箱每日 10 次与单 IP 每日 30 次（UTC+8 自然日）限频保护。
func (s *Store) CreateVerificationCode(rawEmail, purpose, clientIP string) (code string, retryAfterSec int, err error) {
	email, err := NormalizeEmail(rawEmail)
	if err != nil {
		return "", 0, err
	}
	purpose = strings.TrimSpace(purpose)
	if !isValidVerifyPurpose(purpose) {
		return "", 0, ErrInvalidVerifyPurpose
	}
	clientIP = strings.TrimSpace(clientIP)

	now := s.now().UTC()
	nowUnix := now.Unix()
	dayStart, dayEnd := beijingDayBounds(now)

	tx, err := s.db.Begin()
	if err != nil {
		return "", 0, err
	}
	defer tx.Rollback()

	var emailDayCount int
	if err := tx.QueryRow(
		`SELECT COUNT(*) FROM email_verification_codes WHERE email = ? AND created_at >= ? AND created_at < ?`,
		email, dayStart, dayEnd,
	).Scan(&emailDayCount); err != nil {
		return "", 0, err
	}
	if emailDayCount >= verifyCodeDailyEmail {
		return "", 0, ErrCodeRateLimited
	}

	if clientIP != "" {
		var ipDayCount int
		if err := tx.QueryRow(
			`SELECT COUNT(*) FROM email_verification_codes WHERE client_ip = ? AND created_at >= ? AND created_at < ?`,
			clientIP, dayStart, dayEnd,
		).Scan(&ipDayCount); err != nil {
			return "", 0, err
		}
		if ipDayCount >= verifyCodeDailyIP {
			return "", 0, ErrCodeRateLimited
		}
	}

	var lastCreated int64
	qerr := tx.QueryRow(
		`SELECT created_at FROM email_verification_codes WHERE email = ? AND purpose = ? ORDER BY created_at DESC, id DESC LIMIT 1`,
		email, purpose,
	).Scan(&lastCreated)
	if qerr == nil {
		elapsed := nowUnix - lastCreated
		if elapsed < verifyCodeCooldownSec {
			wait := int(verifyCodeCooldownSec - elapsed)
			if wait < 1 {
				wait = 1
			}
			return "", wait, ErrCodeCooldown
		}
	} else if !errors.Is(qerr, sql.ErrNoRows) {
		return "", 0, qerr
	}

	code, err = generateSixDigitCode()
	if err != nil {
		return "", 0, err
	}
	codeHash, err := hashVerificationCode([]byte(s.SessionSecret()), email, purpose, code)
	if err != nil {
		return "", 0, err
	}

	// 使同 (email, purpose) 之前的未消费旧码立即失效，仅保留最新验证码有效。
	if _, err := tx.Exec(
		`UPDATE email_verification_codes SET used_at = ? WHERE email = ? AND purpose = ? AND used_at = 0`,
		nowUnix, email, purpose,
	); err != nil {
		return "", 0, err
	}

	expiresAt := now.Add(verifyCodeTTL).Unix()
	if _, err := tx.Exec(
		`INSERT INTO email_verification_codes (email, purpose, code_hash, expires_at, attempts, used_at, client_ip, created_at) VALUES (?, ?, ?, ?, 0, 0, ?, ?)`,
		email, purpose, codeHash, expiresAt, clientIP, nowUnix,
	); err != nil {
		return "", 0, err
	}

	if err := tx.Commit(); err != nil {
		return "", 0, err
	}
	return code, 0, nil
}

// VerifyAndConsumeCode 原子校验并一次性核销邮箱验证码：
// - 空码返回 ErrCodeRequired
// - 连续错误达 5 次立即作废并返回 ErrCodeTooManyAttempts
// - 超时返回 ErrCodeExpired
// - 校验成功立即写入 used_at 防止重放
func (s *Store) VerifyAndConsumeCode(rawEmail, purpose, code string) error {
	code = strings.TrimSpace(code)
	if code == "" {
		return ErrCodeRequired
	}
	email, err := NormalizeEmail(rawEmail)
	if err != nil {
		return ErrInvalidEmail
	}
	purpose = strings.TrimSpace(purpose)
	if !isValidVerifyPurpose(purpose) {
		return ErrInvalidVerifyPurpose
	}

	nowUnix := s.now().UTC().Unix()

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var (
		id        int64
		codeHash  string
		expiresAt int64
		attempts  int
		usedAt    int64
	)
	err = tx.QueryRow(
		`SELECT id, code_hash, expires_at, attempts, used_at FROM email_verification_codes WHERE email = ? AND purpose = ? ORDER BY created_at DESC, id DESC LIMIT 1`,
		email, purpose,
	).Scan(&id, &codeHash, &expiresAt, &attempts, &usedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrCodeInvalid
	}
	if err != nil {
		return err
	}

	if attempts >= verifyCodeMaxAttempts {
		return ErrCodeTooManyAttempts
	}
	if usedAt > 0 {
		return ErrCodeInvalid
	}
	if nowUnix > expiresAt {
		return ErrCodeExpired
	}

	if !verifyVerificationCodeHash([]byte(s.SessionSecret()), email, purpose, code, codeHash) {
		newAttempts := attempts + 1
		if newAttempts >= verifyCodeMaxAttempts {
			if _, uerr := tx.Exec(
				`UPDATE email_verification_codes SET attempts = ?, used_at = ? WHERE id = ?`,
				newAttempts, nowUnix, id,
			); uerr != nil {
				return uerr
			}
			if cerr := tx.Commit(); cerr != nil {
				return cerr
			}
			return ErrCodeTooManyAttempts
		}
		if _, uerr := tx.Exec(
			`UPDATE email_verification_codes SET attempts = ? WHERE id = ?`,
			newAttempts, id,
		); uerr != nil {
			return uerr
		}
		if cerr := tx.Commit(); cerr != nil {
			return cerr
		}
		return ErrCodeInvalid
	}

	res, err := tx.Exec(
		`UPDATE email_verification_codes SET used_at = ? WHERE id = ? AND used_at = 0`,
		nowUnix, id,
	)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrCodeInvalid
	}
	return tx.Commit()
}

// PruneVerificationCodes 清理昨日及更早的已过期或已核销验证码记录（保留当日记录以确保每日限频计数不被定时清理重置）。
func (s *Store) PruneVerificationCodes(now time.Time) (int64, error) {
	if now.IsZero() {
		now = s.now()
	}
	nowUTC := now.UTC()
	dayStart, _ := beijingDayBounds(nowUTC)
	res, err := s.db.Exec(
		`DELETE FROM email_verification_codes WHERE created_at < ? AND (expires_at <= ? OR used_at > 0)`,
		dayStart, nowUTC.Unix(),
	)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// RegisterEmailUserVerified 使用邮箱自主注册新用户，并显式写入 email_verified 标记。
func (s *Store) RegisterEmailUserVerified(rawEmail, password, nickname string, steam32ID int64, verified bool) (*User, error) {
	email, err := NormalizeEmail(rawEmail)
	if err != nil {
		return nil, err
	}
	if err := ValidatePassword(password); err != nil {
		return nil, err
	}
	if steam32ID < 0 || steam32ID > maxSteam32ID {
		return nil, ErrInvalidSteam32ID
	}
	nick := strings.TrimSpace(nickname)
	if nick == "" {
		nick = DefaultNicknameFromEmail(email)
	}
	if runes := []rune(nick); len(runes) > maxNicknameLen {
		nick = string(runes[:maxNicknameLen])
	}

	pwHash, err := HashPassword(password)
	if err != nil {
		return nil, err
	}
	uid, err := NewUserID()
	if err != nil {
		return nil, err
	}

	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var one int
	err = tx.QueryRow(`SELECT 1 FROM users WHERE email = ? LIMIT 1`, email).Scan(&one)
	if err == nil {
		return nil, ErrEmailAlreadyExists
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}

	u := &User{
		ID:            uid,
		Email:         email,
		EmailVerified: verified,
		PasswordHash:  pwHash,
		Role:          RoleUser,
		Nickname:      nick,
		Steam32ID:     steam32ID,
		Status:        StatusActive,
	}
	if err := s.insertUserTx(tx, u); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return u, nil
}

// UpdateEmailVerified 为已登录用户绑定主邮箱或修改邮箱，并按 verified 标记同步更新 email_verified。
func (s *Store) UpdateEmailVerified(userID, rawEmail, currentPassword, newPassword string, verified bool) (*User, error) {
	email, err := NormalizeEmail(rawEmail)
	if err != nil {
		return nil, err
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

	// 已设密码的用户修改邮箱时，需要校验当前密码防止会话劫持篡改主邮箱。
	if u.Email != "" && u.PasswordHash != "" {
		if !VerifyPassword(currentPassword, u.PasswordHash) {
			return nil, ErrInvalidCredentials
		}
	}

	var holderID string
	err = tx.QueryRow(`SELECT id FROM users WHERE email = ? AND id != ? LIMIT 1`, email, userID).Scan(&holderID)
	if err == nil {
		return nil, ErrEmailAlreadyExists
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}

	pwHash := u.PasswordHash
	if strings.TrimSpace(newPassword) != "" {
		if u.PasswordHash != "" && !VerifyPassword(currentPassword, u.PasswordHash) {
			return nil, ErrInvalidCredentials
		}
		h, herr := HashPassword(newPassword)
		if herr != nil {
			return nil, herr
		}
		pwHash = h
	}

	nowUnix := s.now().UTC().Unix()
	emailVerifiedInt := 0
	if verified || (u.Email == email && u.EmailVerified) {
		emailVerifiedInt = 1
	}
	if _, err := tx.Exec(
		`UPDATE users SET email = ?, email_verified = ?, password_hash = ?, updated_at = ? WHERE id = ?`,
		email, emailVerifiedInt, pwHash, nowUnix, userID,
	); err != nil {
		if strings.Contains(err.Error(), "users.email") || strings.Contains(err.Error(), "idx_users_email") {
			return nil, ErrEmailAlreadyExists
		}
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	u.Email = email
	u.EmailVerified = emailVerifiedInt != 0
	u.PasswordHash = pwHash
	u.UpdatedAt = time.Unix(nowUnix, 0).UTC()
	s.hydrateUser(u)
	return u, nil
}

// ResetPasswordByEmail 通过已校验邮箱重置登录密码，同事务标记 email_verified=1 并吊销该用户全部活跃会话。
func (s *Store) ResetPasswordByEmail(rawEmail, newPassword string) (userID string, revokedSessions int64, err error) {
	email, err := NormalizeEmail(rawEmail)
	if err != nil {
		return "", 0, err
	}
	if err := ValidatePassword(newPassword); err != nil {
		return "", 0, err
	}
	pwHash, err := HashPassword(newPassword)
	if err != nil {
		return "", 0, err
	}

	tx, err := s.db.Begin()
	if err != nil {
		return "", 0, err
	}
	defer tx.Rollback()

	u, err := scanUser(tx.QueryRow(`SELECT `+userSelectCols+` FROM users WHERE email = ?`, email))
	if errors.Is(err, sql.ErrNoRows) {
		return "", 0, ErrUserNotFound
	}
	if err != nil {
		return "", 0, err
	}
	if u.Status != StatusActive {
		return "", 0, ErrUserBanned
	}

	nowUnix := s.now().UTC().Unix()
	if _, err := tx.Exec(
		`UPDATE users SET password_hash = ?, email_verified = 1, updated_at = ? WHERE id = ?`,
		pwHash, nowUnix, u.ID,
	); err != nil {
		return "", 0, err
	}
	res, err := tx.Exec(`DELETE FROM sessions WHERE user_id = ?`, u.ID)
	if err != nil {
		return "", 0, err
	}
	revokedSessions, _ = res.RowsAffected()

	if err := tx.Commit(); err != nil {
		return "", 0, err
	}
	return u.ID, revokedSessions, nil
}

// UpdatePasswordAndRevokeOthers 修改密码并在同事务内吊销除 keepTokenHash 外的全部其他会话。
func (s *Store) UpdatePasswordAndRevokeOthers(userID, currentPassword, newPassword, keepTokenHash string) (int64, error) {
	if err := ValidatePassword(newPassword); err != nil {
		return 0, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	u, err := scanUser(tx.QueryRow(`SELECT `+userSelectCols+` FROM users WHERE id = ?`, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrUserNotFound
	}
	if err != nil {
		return 0, err
	}
	if u.PasswordHash != "" && !VerifyPassword(currentPassword, u.PasswordHash) {
		return 0, ErrInvalidCredentials
	}
	pwHash, err := HashPassword(newPassword)
	if err != nil {
		return 0, err
	}
	if _, err := tx.Exec(
		`UPDATE users SET password_hash = ?, updated_at = ? WHERE id = ?`,
		pwHash, s.now().UTC().Unix(), userID,
	); err != nil {
		return 0, err
	}

	var (
		res sql.Result
	)
	keepTokenHash = strings.TrimSpace(keepTokenHash)
	if keepTokenHash != "" {
		res, err = tx.Exec(`DELETE FROM sessions WHERE user_id = ? AND token_hash != ?`, userID, keepTokenHash)
	} else {
		res, err = tx.Exec(`DELETE FROM sessions WHERE user_id = ?`, userID)
	}
	if err != nil {
		return 0, err
	}
	revoked, _ := res.RowsAffected()

	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return revoked, nil
}

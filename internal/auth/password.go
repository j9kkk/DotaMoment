package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"net/mail"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	passwordHashPrefix = "pbkdf2_sha256"
	// defaultPBKDF2Iterations 在安全性与单机注册/登录延迟（~20-40ms）间取得平衡；
	// 迭代次数写入哈希串本身，后续可平滑升级而无需重置旧密码。
	defaultPBKDF2Iterations = 120000
	passwordSaltBytes       = 16
	passwordKeyBytes        = 32

	minPasswordLen = 8
	maxPasswordLen = 128
	maxEmailLen    = 254
	maxNicknameLen = 40
)

var (
	ErrInvalidEmail          = errors.New("invalid email address")
	ErrInvalidPassword       = errors.New("password must be 8-128 characters")
	ErrInvalidPhone          = errors.New("invalid phone number")
	ErrEmailAlreadyExists    = errors.New("email already registered")
	ErrPhoneAlreadyBound     = errors.New("phone already bound to another user")
	ErrWeChatAlreadyBound    = errors.New("wechat account already bound to another user")
	ErrAccountWeChatBound    = errors.New("current user already bound to another wechat account")
	ErrInvalidCredentials    = errors.New("invalid email or password")
	ErrCannotUnbindLastLogin = errors.New("cannot unbind last login method")
)

// NormalizeEmail 规范化并严格校验邮箱地址（小写、去空白、禁止显示名格式、必须包含有效域名）。
func NormalizeEmail(raw string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" || len(s) > maxEmailLen {
		return "", ErrInvalidEmail
	}
	if strings.ContainsAny(s, " \t\r\n<>\"',;") {
		return "", ErrInvalidEmail
	}
	addr, err := mail.ParseAddress(s)
	if err != nil || addr == nil || addr.Address != s {
		return "", ErrInvalidEmail
	}
	at := strings.LastIndexByte(s, '@')
	if at <= 0 || at >= len(s)-1 {
		return "", ErrInvalidEmail
	}
	local := s[:at]
	domain := s[at+1:]
	if len(local) > 64 || strings.HasPrefix(local, ".") || strings.HasSuffix(local, ".") || strings.Contains(local, "..") {
		return "", ErrInvalidEmail
	}
	if len(domain) < 3 || !strings.Contains(domain, ".") || strings.HasPrefix(domain, ".") || strings.HasSuffix(domain, ".") || strings.Contains(domain, "..") {
		return "", ErrInvalidEmail
	}
	labels := strings.Split(domain, ".")
	tld := labels[len(labels)-1]
	if len(tld) < 2 {
		return "", ErrInvalidEmail
	}
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return "", ErrInvalidEmail
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			ok := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-'
			if !ok {
				return "", ErrInvalidEmail
			}
		}
	}
	return s, nil
}

// ValidatePassword 校验明文密码长度（8..128 字符，不可全为空白）。
func ValidatePassword(password string) error {
	n := utf8.RuneCountInString(password)
	if n < minPasswordLen || n > maxPasswordLen || strings.TrimSpace(password) == "" {
		return ErrInvalidPassword
	}
	return nil
}

// DefaultNicknameFromEmail 从规范化后的邮箱提取默认昵称（@ 前缀，最长 32 字符）。
func DefaultNicknameFromEmail(email string) string {
	local := email
	if at := strings.IndexByte(email, '@'); at > 0 {
		local = email[:at]
	}
	runes := []rune(strings.TrimSpace(local))
	if len(runes) == 0 {
		return "刀友"
	}
	if len(runes) > 32 {
		return string(runes[:32])
	}
	return string(runes)
}

// NormalizePhone 规范化并校验可选手机号（空串表示解绑；支持中国大陆 11 位号或 E.164 国际号）。
func NormalizePhone(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == ' ' || c == '-' || c == '(' || c == ')' {
			continue
		}
		b.WriteByte(c)
	}
	clean := b.String()
	// 兼容 +86 / 86 前缀的中国大陆手机号，统一归一化为 11 位数字
	if strings.HasPrefix(clean, "+86") && len(clean) == 14 {
		clean = clean[3:]
	} else if strings.HasPrefix(clean, "86") && len(clean) == 13 {
		clean = clean[2:]
	}

	if len(clean) == 11 && clean[0] == '1' && clean[1] >= '3' && clean[1] <= '9' && isAllDigits(clean) {
		return clean, nil
	}
	if strings.HasPrefix(clean, "+") && len(clean) >= 8 && len(clean) <= 16 && clean[1] >= '1' && clean[1] <= '9' && isAllDigits(clean[1:]) {
		return clean, nil
	}
	return "", ErrInvalidPhone
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// HashPassword 使用 PBKDF2-HMAC-SHA256 与 16 字节随机盐派生密码哈希。
// 格式：pbkdf2_sha256$<iterations>$<base64url(salt)>$<base64url(dk)>
func HashPassword(password string) (string, error) {
	if err := ValidatePassword(password); err != nil {
		return "", err
	}
	salt := make([]byte, passwordSaltBytes)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("auth: generate password salt: %w", err)
	}
	dk := pbkdf2HMACSHA256([]byte(password), salt, defaultPBKDF2Iterations, passwordKeyBytes)
	return fmt.Sprintf(
		"%s$%d$%s$%s",
		passwordHashPrefix,
		defaultPBKDF2Iterations,
		base64.RawURLEncoding.EncodeToString(salt),
		base64.RawURLEncoding.EncodeToString(dk),
	), nil
}

// VerifyPassword 使用常量时间比较校验明文密码与持久化哈希是否匹配。
func VerifyPassword(password, encodedHash string) bool {
	parts := strings.Split(encodedHash, "$")
	if len(parts) != 4 || parts[0] != passwordHashPrefix {
		return false
	}
	iters, err := strconv.Atoi(parts[1])
	if err != nil || iters < 1000 || iters > 5_000_000 {
		return false
	}
	salt, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(salt) < 8 {
		return false
	}
	expectedDK, err := base64.RawURLEncoding.DecodeString(parts[3])
	if err != nil || len(expectedDK) < 16 {
		return false
	}
	actualDK := pbkdf2HMACSHA256([]byte(password), salt, iters, len(expectedDK))
	return subtle.ConstantTimeCompare(actualDK, expectedDK) == 1
}

// dummyPasswordVerify 在用户不存在时执行一次同成本 PBKDF2 计算，降低邮箱枚举时序差异。
func dummyPasswordVerify(password string) {
	_ = pbkdf2HMACSHA256([]byte(password), []byte("dotamoment-dummy-salt"), defaultPBKDF2Iterations, passwordKeyBytes)
}

// pbkdf2HMACSHA256 纯标准库实现 RFC 2898 PBKDF2-HMAC-SHA256。
func pbkdf2HMACSHA256(password, salt []byte, iter, keyLen int) []byte {
	const hashLen = sha256.Size
	numBlocks := (keyLen + hashLen - 1) / hashLen
	dk := make([]byte, 0, numBlocks*hashLen)

	var blockBuf [4]byte
	u := make([]byte, hashLen)
	t := make([]byte, hashLen)

	for block := 1; block <= numBlocks; block++ {
		blockBuf[0] = byte(block >> 24)
		blockBuf[1] = byte(block >> 16)
		blockBuf[2] = byte(block >> 8)
		blockBuf[3] = byte(block)

		mac := hmac.New(sha256.New, password)
		mac.Write(salt)
		mac.Write(blockBuf[:])
		u = mac.Sum(u[:0])
		copy(t, u)

		for i := 1; i < iter; i++ {
			mac.Reset()
			mac.Write(u)
			u = mac.Sum(u[:0])
			for j := 0; j < hashLen; j++ {
				t[j] ^= u[j]
			}
		}
		dk = append(dk, t...)
	}
	return dk[:keyLen]
}

package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	defaultOAuthStateTTL = 10 * time.Minute
	referralAlphabet     = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789" // 32 chars, excludes 0/O/1/I
	referralCodeLen      = 8
)

// ErrInvalidToken 表示会话或访客令牌非法。
var ErrInvalidToken = errors.New("invalid token")

// ErrInvalidState 表示 OAuth state 缺失、签名非法或已过期。
var ErrInvalidState = errors.New("invalid or expired oauth state")

// GenerateSessionToken 生成 32 字节随机明文令牌及其 SHA-256 哈希（库内仅存哈希）。
func GenerateSessionToken() (raw string, hash string, err error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", "", fmt.Errorf("generate session token: %w", err)
	}
	raw = hex.EncodeToString(b)
	return raw, HashToken(raw), nil
}

// HashToken 返回明文令牌的 SHA-256 十六进制哈希。
func HashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// NewGuestID 生成 16 位小写十六进制随机访客标识（无前导 "guest:"）。
func NewGuestID() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate guest id: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// NewUserID 生成 "u_" + 16 位小写十六进制随机用户 ID。
func NewUserID() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate user id: %w", err)
	}
	return "u_" + hex.EncodeToString(b), nil
}

// DevUserID 将开发登录 username 确定性映射到 "u_dev_<sha256前12位>"。
func DevUserID(username string) string {
	norm := strings.ToLower(strings.TrimSpace(username))
	sum := sha256.Sum256([]byte(norm))
	return "u_dev_" + hex.EncodeToString(sum[:])[:12]
}

// NewReferralCode 生成 8 位大写字母数字邀请码（剔除易混淆字符 0/O/1/I）。
func NewReferralCode() (string, error) {
	b := make([]byte, referralCodeLen)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate referral code: %w", err)
	}
	out := make([]byte, referralCodeLen)
	for i := 0; i < referralCodeLen; i++ {
		out[i] = referralAlphabet[int(b[i])&31]
	}
	return string(out), nil
}

// GenerateEphemeralSecret 生成 32 字节随机进程级临时签名密钥。
func GenerateEphemeralSecret() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		// 极端兜底：crypto/rand 正常情况下不会失败。
		sum := sha256.Sum256([]byte(fmt.Sprintf("dotamoment-fallback-%d", time.Now().UnixNano())))
		return hex.EncodeToString(sum[:])
	}
	return hex.EncodeToString(b)
}

// SignGuestCookie 签发 HMAC-SHA256 保护的访客 Cookie 值：<guest_id>.<base64url(hmac)>。
func SignGuestCookie(guestID string, secret []byte) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte("dm_guest:"))
	mac.Write([]byte(guestID))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return guestID + "." + sig
}

// VerifyGuestCookie 校验访客 Cookie 签名并返回无前导的 guest_id。
func VerifyGuestCookie(raw string, secret []byte) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(secret) == 0 {
		return "", false
	}
	dot := strings.IndexByte(raw, '.')
	if dot <= 0 || dot >= len(raw)-1 || strings.IndexByte(raw[dot+1:], '.') >= 0 {
		return "", false
	}
	guestID := raw[:dot]
	sigPart := raw[dot+1:]
	if !isValidGuestID(guestID) {
		return "", false
	}
	gotSig, err := base64.RawURLEncoding.DecodeString(sigPart)
	if err != nil {
		return "", false
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte("dm_guest:"))
	mac.Write([]byte(guestID))
	expected := mac.Sum(nil)
	if !hmac.Equal(gotSig, expected) {
		return "", false
	}
	return guestID, true
}

func isValidGuestID(id string) bool {
	if len(id) < 8 || len(id) > 64 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')
		if !isHex {
			return false
		}
	}
	return true
}

type oauthStatePayload struct {
	Nonce      string `json:"n"`
	Exp        int64  `json:"e"`
	ReturnTo   string `json:"r,omitempty"`
	Action     string `json:"a,omitempty"` // "" / "login" | "bind"
	BindUserID string `json:"u,omitempty"` // Action == "bind" 时为目标登录用户 ID
}

// OAuthStateData 描述验签通过后的 OAuth state 载荷。
type OAuthStateData struct {
	ReturnTo   string
	Action     string
	BindUserID string
}

// SignOAuthState 签发带有效期的 CSRF OAuth state 令牌（默认 10 分钟有效，用于登录）。
func SignOAuthState(returnTo string, secret []byte, now time.Time, ttl time.Duration) (string, error) {
	return signOAuthStateWithAction(returnTo, "", "", secret, now, ttl)
}

// SignOAuthBindState 签发用于已登录用户绑定微信账号的 CSRF OAuth state 令牌。
func SignOAuthBindState(userID, returnTo string, secret []byte, now time.Time, ttl time.Duration) (string, error) {
	uid := strings.TrimSpace(userID)
	if uid == "" {
		return "", ErrInvalidState
	}
	return signOAuthStateWithAction(returnTo, "bind", uid, secret, now, ttl)
}

func signOAuthStateWithAction(returnTo, action, bindUserID string, secret []byte, now time.Time, ttl time.Duration) (string, error) {
	if len(secret) == 0 {
		return "", ErrInvalidState
	}
	if ttl <= 0 {
		ttl = defaultOAuthStateTTL
	}
	nonceBytes := make([]byte, 8)
	if _, err := rand.Read(nonceBytes); err != nil {
		return "", fmt.Errorf("generate oauth state nonce: %w", err)
	}
	payload := oauthStatePayload{
		Nonce:      hex.EncodeToString(nonceBytes),
		Exp:        now.UTC().Add(ttl).Unix(),
		ReturnTo:   SanitizeReturnTo(returnTo),
		Action:     action,
		BindUserID: bindUserID,
	}
	rawJSON, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	encoded := base64.RawURLEncoding.EncodeToString(rawJSON)
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte("dm_oauth_state:"))
	mac.Write([]byte(encoded))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return encoded + "." + sig, nil
}

// VerifyOAuthState 验签 OAuth state 并检查是否过期，返回安全净化后的 return_to 路径。
func VerifyOAuthState(state string, secret []byte, now time.Time) (string, error) {
	data, err := VerifyOAuthStateFull(state, secret, now)
	if err != nil {
		return "", err
	}
	return data.ReturnTo, nil
}

// VerifyOAuthStateFull 验签 OAuth state 并返回完整的 action / bind_user_id / return_to。
func VerifyOAuthStateFull(state string, secret []byte, now time.Time) (*OAuthStateData, error) {
	state = strings.TrimSpace(state)
	if state == "" || len(secret) == 0 {
		return nil, ErrInvalidState
	}
	dot := strings.IndexByte(state, '.')
	if dot <= 0 || dot >= len(state)-1 || strings.IndexByte(state[dot+1:], '.') >= 0 {
		return nil, ErrInvalidState
	}
	encoded := state[:dot]
	sigPart := state[dot+1:]
	gotSig, err := base64.RawURLEncoding.DecodeString(sigPart)
	if err != nil {
		return nil, ErrInvalidState
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte("dm_oauth_state:"))
	mac.Write([]byte(encoded))
	if !hmac.Equal(gotSig, mac.Sum(nil)) {
		return nil, ErrInvalidState
	}
	rawJSON, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return nil, ErrInvalidState
	}
	var payload oauthStatePayload
	if err := json.Unmarshal(rawJSON, &payload); err != nil {
		return nil, ErrInvalidState
	}
	if payload.Nonce == "" || payload.Exp <= 0 || now.UTC().Unix() > payload.Exp {
		return nil, ErrInvalidState
	}
	if payload.Action == "bind" && strings.TrimSpace(payload.BindUserID) == "" {
		return nil, ErrInvalidState
	}
	return &OAuthStateData{
		ReturnTo:   SanitizeReturnTo(payload.ReturnTo),
		Action:     payload.Action,
		BindUserID: strings.TrimSpace(payload.BindUserID),
	}, nil
}

// SanitizeReturnTo 仅允许以 "/" 开头且非 "//" 的站内相对路径，防止开放重定向。
func SanitizeReturnTo(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || !strings.HasPrefix(s, "/") || strings.HasPrefix(s, "//") {
		return "/"
	}
	if strings.ContainsAny(s, "\\\r\n\t") {
		return "/"
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return "/"
		}
	}
	return s
}

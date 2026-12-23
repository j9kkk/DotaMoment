package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type capturedAudit struct {
	ActorID      string
	TargetUserID string
	Action       string
	Result       string
	ClientIP     string
	UserAgent    string
	Detail       string
}

func TestEmailSenderSelectionAndSandbox(t *testing.T) {
	// Default empty config -> sandbox
	s1 := NewEmailSender(Config{})
	if s1.Provider() != EmailProviderSandbox {
		t.Fatalf("expected sandbox provider by default, got %q", s1.Provider())
	}

	// Explicit sandbox overrides configured SMTP_HOST
	s2 := NewEmailSender(Config{
		EmailProvider: EmailProviderSandbox,
		SMTPHost:      "smtp.example.com",
		SMTPPort:      465,
	})
	if s2.Provider() != EmailProviderSandbox {
		t.Fatalf("expected sandbox provider when EMAIL_PROVIDER=sandbox, got %q", s2.Provider())
	}

	// SMTP host configured with empty provider -> smtp
	s3 := NewEmailSender(Config{
		SMTPHost: "smtp.example.com",
		SMTPPort: 587,
	})
	if s3.Provider() != EmailProviderSMTP {
		t.Fatalf("expected smtp provider when SMTPHost set and provider unset, got %q", s3.Provider())
	}

	// Explicit smtp provider -> smtp
	s4 := NewEmailSender(Config{
		EmailProvider: EmailProviderSMTP,
	})
	if s4.Provider() != EmailProviderSMTP {
		t.Fatalf("expected smtp provider when EMAIL_PROVIDER=smtp, got %q", s4.Provider())
	}

	// SandboxSender stores last code & tracks count
	sb := NewSandboxSender()
	if err := sb.SendVerificationCode(context.Background(), "Player@Example.com", VerifyPurposeRegister, "123456", 10*time.Minute); err != nil {
		t.Fatalf("SendVerificationCode: %v", err)
	}
	code, ok := sb.LastCode("player@example.com", VerifyPurposeRegister)
	if !ok || code != "123456" {
		t.Fatalf("LastCode mismatch: ok=%v code=%q", ok, code)
	}
	if sb.SentCount() != 1 {
		t.Fatalf("expected SentCount=1, got %d", sb.SentCount())
	}

	// RFC 5322 message format sanity check
	subj, body := buildVerificationEmailContent(VerifyPurposeResetPassword, "654321", 10*time.Minute)
	if !strings.Contains(subj, "重置密码") || !strings.Contains(body, "654321") {
		t.Fatalf("unexpected email content: subj=%q body=%q", subj, body)
	}
	raw := buildRFC5322Message("Dota Moment <noreply@example.com>", "player@example.com", subj, body, time.Date(2026, 12, 23, 3, 0, 0, 0, time.UTC))
	if !strings.Contains(raw, "Content-Type: text/plain; charset=UTF-8") || !strings.Contains(raw, "Subject: =?utf-8?b?") {
		t.Fatalf("unexpected RFC 5322 headers: %s", raw)
	}
}

func TestVerificationCodeLifecycleAndSecurity(t *testing.T) {
	db := openTestDB(t)
	store, err := NewStore(db, Config{
		Enabled:       true,
		SessionSecret: "verify-code-unit-secret",
	})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	now := time.Date(2026, 12, 23, 2, 0, 0, 0, time.UTC) // 10:00 CST
	store.SetClock(func() time.Time { return now })

	// 1. Create 6-digit code & confirm stored hash is NEVER plaintext
	code, retryAfter, err := store.CreateVerificationCode("Alice@Example.com", VerifyPurposeRegister, "10.0.0.1")
	if err != nil || retryAfter != 0 {
		t.Fatalf("CreateVerificationCode: code=%q retry=%d err=%v", code, retryAfter, err)
	}
	if len(code) != 6 || !isAllDigits(code) {
		t.Fatalf("expected 6-digit numeric code, got %q", code)
	}

	var storedHash string
	if err := db.QueryRow(`SELECT code_hash FROM email_verification_codes WHERE email = ?`, "alice@example.com").Scan(&storedHash); err != nil {
		t.Fatalf("query code_hash: %v", err)
	}
	if storedHash == "" || strings.Contains(storedHash, code) {
		t.Fatalf("code_hash must be salted HMAC and never contain plaintext code: %q", storedHash)
	}

	// 2. Cooldown within 60s on same (email, purpose)
	now = now.Add(20 * time.Second)
	_, retryAfter, err = store.CreateVerificationCode("alice@example.com", VerifyPurposeRegister, "10.0.0.1")
	if !errors.Is(err, ErrCodeCooldown) || retryAfter != 40 {
		t.Fatalf("expected ErrCodeCooldown retry=40, got retry=%d err=%v", retryAfter, err)
	}

	// Different purpose is independent of cooldown
	resetCode, _, err := store.CreateVerificationCode("alice@example.com", VerifyPurposeResetPassword, "10.0.0.1")
	if err != nil || len(resetCode) != 6 {
		t.Fatalf("expected reset_password code unaffected by register cooldown, got code=%q err=%v", resetCode, err)
	}

	// 3. Empty code -> ErrCodeRequired
	if err := store.VerifyAndConsumeCode("alice@example.com", VerifyPurposeRegister, "   "); !errors.Is(err, ErrCodeRequired) {
		t.Fatalf("expected ErrCodeRequired, got %v", err)
	}

	// 4. Single-use verification
	if err := store.VerifyAndConsumeCode("alice@example.com", VerifyPurposeRegister, code); err != nil {
		t.Fatalf("VerifyAndConsumeCode first attempt: %v", err)
	}
	if err := store.VerifyAndConsumeCode("alice@example.com", VerifyPurposeRegister, code); !errors.Is(err, ErrCodeInvalid) {
		t.Fatalf("expected ErrCodeInvalid on replay, got %v", err)
	}

	// 5. 5 wrong attempts invalidate code even if 6th uses right code
	for i := 1; i <= 4; i++ {
		if err := store.VerifyAndConsumeCode("alice@example.com", VerifyPurposeResetPassword, "000000"); !errors.Is(err, ErrCodeInvalid) {
			t.Fatalf("wrong attempt %d: expected ErrCodeInvalid, got %v", i, err)
		}
	}
	if err := store.VerifyAndConsumeCode("alice@example.com", VerifyPurposeResetPassword, "000000"); !errors.Is(err, ErrCodeTooManyAttempts) {
		t.Fatalf("5th wrong attempt: expected ErrCodeTooManyAttempts, got %v", err)
	}
	if err := store.VerifyAndConsumeCode("alice@example.com", VerifyPurposeResetPassword, resetCode); !errors.Is(err, ErrCodeTooManyAttempts) {
		t.Fatalf("6th attempt with correct code after lock: expected ErrCodeTooManyAttempts, got %v", err)
	}

	// 6. TTL expiry (10 min)
	now = now.Add(61 * time.Second)
	expCode, _, err := store.CreateVerificationCode("alice@example.com", VerifyPurposeBindEmail, "10.0.0.1")
	if err != nil {
		t.Fatalf("CreateVerificationCode for expiry: %v", err)
	}
	now = now.Add(10*time.Minute + time.Second)
	if err := store.VerifyAndConsumeCode("alice@example.com", VerifyPurposeBindEmail, expCode); !errors.Is(err, ErrCodeExpired) {
		t.Fatalf("expected ErrCodeExpired after 10m1s, got %v", err)
	}

	// 7. Daily email cap (10 per Beijing day) — alice already created 3 codes today; create 7 more -> 11th rejected
	for i := 0; i < 7; i++ {
		now = now.Add(65 * time.Second)
		if _, _, err := store.CreateVerificationCode("alice@example.com", VerifyPurposeRegister, "10.0.0.1"); err != nil {
			t.Fatalf("daily code %d failed: %v", i+4, err)
		}
	}
	now = now.Add(65 * time.Second)
	if _, _, err := store.CreateVerificationCode("alice@example.com", VerifyPurposeRegister, "10.0.0.1"); !errors.Is(err, ErrCodeRateLimited) {
		t.Fatalf("expected ErrCodeRateLimited on 11th daily code, got %v", err)
	}

	// Pruning same day preserves today's records so daily cap cannot be bypassed
	prunedSameDay, err := store.PruneVerificationCodes(now)
	if err != nil {
		t.Fatalf("PruneVerificationCodes same day: %v", err)
	}
	if prunedSameDay != 0 {
		t.Fatalf("expected 0 pruned on same Beijing day, got %d", prunedSameDay)
	}

	// Next Beijing day: cap resets & PruneVerificationCodes cleans up yesterday's expired/used rows
	now = now.Add(24 * time.Hour)
	prunedNextDay, err := store.PruneVerificationCodes(now)
	if err != nil {
		t.Fatalf("PruneVerificationCodes next day: %v", err)
	}
	if prunedNextDay != 10 {
		t.Fatalf("expected 10 pruned on next day, got %d", prunedNextDay)
	}
	if _, _, err := store.CreateVerificationCode("alice@example.com", VerifyPurposeRegister, "10.0.0.1"); err != nil {
		t.Fatalf("expected daily cap reset on next Beijing day, got %v", err)
	}
}

func TestEmailVerificationRegisterResetAndLockoutHTTP(t *testing.T) {
	db := openTestDB(t)
	cfg := Config{
		Enabled:             true,
		SessionSecret:       "verify-http-secret",
		EmailVerifyRequired: true,
		EmailProvider:       EmailProviderSandbox,
		DevLoginEnabled:     false,
	}
	store, err := NewStore(db, cfg)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	now := time.Date(2026, 12, 23, 4, 0, 0, 0, time.UTC)
	store.SetClock(func() time.Time { return now })

	sandbox := NewSandboxSender()
	var audits []capturedAudit
	signupBonusCount := 0

	mw := NewMiddleware(store, cfg)
	mw.SetClock(func() time.Time { return now })
	h := NewHandlers(store, cfg, HandlerDeps{
		Mailer: sandbox,
		OnNewUser: func(ctx context.Context, userID string) error {
			signupBonusCount++
			return nil
		},
		Audit: func(actorID, targetUserID, action, result, clientIP, userAgent, detail string) {
			audits = append(audits, capturedAudit{
				ActorID:      actorID,
				TargetUserID: targetUserID,
				Action:       action,
				Result:       result,
				ClientIP:     clientIP,
				UserAgent:    userAgent,
				Detail:       detail,
			})
		},
	})
	h.SetClock(func() time.Time { return now })

	mux := http.NewServeMux()
	h.Register(mux)
	root := mw.Wrap(mux)

	// 1. /api/auth/me exposes email_verify_required=true and email_provider="sandbox"
	meReq := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	meRec := httptest.NewRecorder()
	root.ServeHTTP(meRec, meReq)
	if meRec.Code != http.StatusOK {
		t.Fatalf("GET /api/auth/me: %d %s", meRec.Code, meRec.Body.String())
	}
	var meResp struct {
		Features struct {
			EmailVerifyRequired bool   `json:"email_verify_required"`
			EmailProvider       string `json:"email_provider"`
		} `json:"features"`
	}
	if err := json.Unmarshal(meRec.Body.Bytes(), &meResp); err != nil {
		t.Fatalf("decode meResp: %v", err)
	}
	if !meResp.Features.EmailVerifyRequired || meResp.Features.EmailProvider != EmailProviderSandbox {
		t.Fatalf("unexpected features: %+v", meResp.Features)
	}

	// 2. Register without code when EmailVerifyRequired=true -> 400 CODE_REQUIRED, no signup bonus!
	noCodeReq := httptest.NewRequest(http.MethodPost, "/api/auth/register", strings.NewReader(`{
		"email": "bob@example.com",
		"password": "StrongPassword1!"
	}`))
	noCodeRec := httptest.NewRecorder()
	root.ServeHTTP(noCodeRec, noCodeReq)
	if noCodeRec.Code != http.StatusBadRequest || !strings.Contains(noCodeRec.Body.String(), "CODE_REQUIRED") {
		t.Fatalf("expected 400 CODE_REQUIRED, got %d %s", noCodeRec.Code, noCodeRec.Body.String())
	}
	if signupBonusCount != 0 {
		t.Fatalf("signup bonus must NOT be granted before verification, got %d", signupBonusCount)
	}

	// 3. Send verification code (DevLoginEnabled=false & Enabled=true => sandbox_code must NOT be leaked in HTTP response)
	sendReq := httptest.NewRequest(http.MethodPost, "/api/auth/email/send-code", strings.NewReader(`{
		"email": "bob@example.com",
		"purpose": "register"
	}`))
	sendReq.RemoteAddr = "203.0.113.10:12345"
	sendRec := httptest.NewRecorder()
	root.ServeHTTP(sendRec, sendReq)
	if sendRec.Code != http.StatusOK {
		t.Fatalf("send-code register: %d %s", sendRec.Code, sendRec.Body.String())
	}
	if strings.Contains(sendRec.Body.String(), "sandbox_code") {
		t.Fatalf("sandbox_code must NOT be exposed when Enabled=true && DevLoginEnabled=false: %s", sendRec.Body.String())
	}
	regCode, ok := sandbox.LastCode("bob@example.com", VerifyPurposeRegister)
	if !ok || len(regCode) != 6 {
		t.Fatalf("expected sandbox code stored, got ok=%v code=%q", ok, regCode)
	}

	// 4. Register with valid code -> 201, email_verified=true, signup bonus granted once
	regReq := httptest.NewRequest(http.MethodPost, "/api/auth/register", strings.NewReader(`{
		"email": "bob@example.com",
		"password": "StrongPassword1!",
		"code": "`+regCode+`"
	}`))
	regReq.RemoteAddr = "203.0.113.10:12346"
	regRec := httptest.NewRecorder()
	root.ServeHTTP(regRec, regReq)
	if regRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 register with code, got %d %s", regRec.Code, regRec.Body.String())
	}
	var regResp struct {
		Token string `json:"token"`
		User  User   `json:"user"`
	}
	_ = json.Unmarshal(regRec.Body.Bytes(), &regResp)
	if !regResp.User.EmailVerified || signupBonusCount != 1 {
		t.Fatalf("expected email_verified=true and signupBonusCount=1, got user=%+v bonus=%d", regResp.User, signupBonusCount)
	}

	// Sending register code for already registered email -> 409 EMAIL_ALREADY_EXISTS
	dupSendReq := httptest.NewRequest(http.MethodPost, "/api/auth/email/send-code", strings.NewReader(`{
		"email": "bob@example.com",
		"purpose": "register"
	}`))
	dupSendRec := httptest.NewRecorder()
	root.ServeHTTP(dupSendRec, dupSendReq)
	if dupSendRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 on send-code register for existing email, got %d %s", dupSendRec.Code, dupSendRec.Body.String())
	}

	// 5. Create a second session for Bob, then test POST /api/me/password revokes other sessions while keeping current
	otherTok, _, _, err := store.CreateSession(regResp.User.ID, ClientTypeMiniprogram, "mp", "198.51.100.2")
	if err != nil {
		t.Fatalf("CreateSession second: %v", err)
	}
	pwReq := httptest.NewRequest(http.MethodPost, "/api/me/password", strings.NewReader(`{
		"current_password": "StrongPassword1!",
		"new_password": "UpdatedPassword2!"
	}`))
	pwReq.Header.Set("Authorization", "Bearer "+regResp.Token)
	pwRec := httptest.NewRecorder()
	root.ServeHTTP(pwRec, pwReq)
	if pwRec.Code != http.StatusOK {
		t.Fatalf("POST /api/me/password: %d %s", pwRec.Code, pwRec.Body.String())
	}
	if _, _, err := store.GetSessionUser(otherTok, now); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("expected other session revoked on password change, got %v", err)
	}
	if _, _, err := store.GetSessionUser(regResp.Token, now); err != nil {
		t.Fatalf("expected current session kept on password change, got %v", err)
	}

	// 6. Reset password: non-existent email returns 200 without sending email
	sentBefore := sandbox.SentCount()
	ghostReq := httptest.NewRequest(http.MethodPost, "/api/auth/email/send-code", strings.NewReader(`{
		"email": "nobody@example.com",
		"purpose": "reset_password"
	}`))
	ghostRec := httptest.NewRecorder()
	root.ServeHTTP(ghostRec, ghostReq)
	if ghostRec.Code != http.StatusOK || sandbox.SentCount() != sentBefore {
		t.Fatalf("reset_password for unknown email should return 200 without sending mail: code=%d sent=%d->%d", ghostRec.Code, sentBefore, sandbox.SentCount())
	}

	// Reset password for Bob revokes ALL sessions (including current + new session)
	extraTok, _, _, _ := store.CreateSession(regResp.User.ID, ClientTypeWeb, "browser2", "198.51.100.3")
	resetSendReq := httptest.NewRequest(http.MethodPost, "/api/auth/email/send-code", strings.NewReader(`{
		"email": "bob@example.com",
		"purpose": "reset_password"
	}`))
	resetSendRec := httptest.NewRecorder()
	root.ServeHTTP(resetSendRec, resetSendReq)
	if resetSendRec.Code != http.StatusOK {
		t.Fatalf("send-code reset_password: %d %s", resetSendRec.Code, resetSendRec.Body.String())
	}
	resetCode, ok := sandbox.LastCode("bob@example.com", VerifyPurposeResetPassword)
	if !ok {
		t.Fatal("expected reset_password code in sandbox")
	}

	resetReq := httptest.NewRequest(http.MethodPost, "/api/auth/reset-password", strings.NewReader(`{
		"email": "bob@example.com",
		"code": "`+resetCode+`",
		"new_password": "BrandNewPassword3!"
	}`))
	resetRec := httptest.NewRecorder()
	root.ServeHTTP(resetRec, resetReq)
	if resetRec.Code != http.StatusOK {
		t.Fatalf("reset-password: %d %s", resetRec.Code, resetRec.Body.String())
	}
	var resetResp struct {
		OK              bool  `json:"ok"`
		RevokedSessions int64 `json:"revoked_sessions"`
	}
	_ = json.Unmarshal(resetRec.Body.Bytes(), &resetResp)
	if !resetResp.OK || resetResp.RevokedSessions != 2 {
		t.Fatalf("expected ok=true revoked_sessions=2, got %+v", resetResp)
	}
	if _, _, err := store.GetSessionUser(regResp.Token, now); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("expected session1 revoked after reset-password, got %v", err)
	}
	if _, _, err := store.GetSessionUser(extraTok, now); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("expected session2 revoked after reset-password, got %v", err)
	}

	// 7. Login brute-force lockout: 5 failed logins -> 6th returns 429 LOGIN_LOCKED with Retry-After
	for i := 1; i <= 5; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/auth/login", strings.NewReader(`{
			"email": "bob@example.com",
			"password": "WrongPassword!"
		}`))
		req.RemoteAddr = "198.51.100.50:5555"
		rec := httptest.NewRecorder()
		root.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("fail login %d: expected 401, got %d %s", i, rec.Code, rec.Body.String())
		}
	}
	// 6th attempt even with CORRECT password -> 429 LOGIN_LOCKED
	lockedReq := httptest.NewRequest(http.MethodPost, "/api/auth/login", strings.NewReader(`{
		"email": "bob@example.com",
		"password": "BrandNewPassword3!"
	}`))
	lockedReq.RemoteAddr = "198.51.100.50:5556"
	lockedRec := httptest.NewRecorder()
	root.ServeHTTP(lockedRec, lockedReq)
	if lockedRec.Code != http.StatusTooManyRequests || !strings.Contains(lockedRec.Body.String(), "LOGIN_LOCKED") {
		t.Fatalf("expected 429 LOGIN_LOCKED, got %d %s", lockedRec.Code, lockedRec.Body.String())
	}
	if lockedRec.Header().Get("Retry-After") == "" {
		t.Fatal("expected Retry-After header on 429 LOGIN_LOCKED")
	}

	// Different email from same locked IP is also blocked
	ipLockedReq := httptest.NewRequest(http.MethodPost, "/api/auth/login", strings.NewReader(`{
		"email": "other@example.com",
		"password": "BrandNewPassword3!"
	}`))
	ipLockedReq.RemoteAddr = "198.51.100.50:5557"
	ipLockedRec := httptest.NewRecorder()
	root.ServeHTTP(ipLockedRec, ipLockedReq)
	if ipLockedRec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected IP lockout 429 for other email on same IP, got %d", ipLockedRec.Code)
	}

	// Advance clock past 15 min lock -> login with new password succeeds!
	now = now.Add(15*time.Minute + time.Second)
	okReq := httptest.NewRequest(http.MethodPost, "/api/auth/login", strings.NewReader(`{
		"email": "bob@example.com",
		"password": "BrandNewPassword3!"
	}`))
	okReq.RemoteAddr = "198.51.100.50:5558"
	okRec := httptest.NewRecorder()
	root.ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusOK {
		t.Fatalf("expected 200 login after lockout expiry, got %d %s", okRec.Code, okRec.Body.String())
	}

	// 8. Verified email change via PATCH /api/me/email requires bind_email code when EmailVerifyRequired=true
	var loginResp struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(okRec.Body.Bytes(), &loginResp)
	badEmailReq := httptest.NewRequest(http.MethodPatch, "/api/me/email", strings.NewReader(`{
		"email": "bob2@example.com",
		"current_password": "BrandNewPassword3!"
	}`))
	badEmailReq.Header.Set("Authorization", "Bearer "+loginResp.Token)
	badEmailRec := httptest.NewRecorder()
	root.ServeHTTP(badEmailRec, badEmailReq)
	if badEmailRec.Code != http.StatusBadRequest || !strings.Contains(badEmailRec.Body.String(), "CODE_REQUIRED") {
		t.Fatalf("expected 400 CODE_REQUIRED on PATCH /api/me/email without code, got %d %s", badEmailRec.Code, badEmailRec.Body.String())
	}

	bindCodeReq := httptest.NewRequest(http.MethodPost, "/api/auth/email/send-code", strings.NewReader(`{
		"email": "bob2@example.com",
		"purpose": "bind_email"
	}`))
	bindCodeReq.Header.Set("Authorization", "Bearer "+loginResp.Token)
	bindCodeRec := httptest.NewRecorder()
	root.ServeHTTP(bindCodeRec, bindCodeReq)
	if bindCodeRec.Code != http.StatusOK {
		t.Fatalf("send-code bind_email: %d %s", bindCodeRec.Code, bindCodeRec.Body.String())
	}
	bindCode, ok := sandbox.LastCode("bob2@example.com", VerifyPurposeBindEmail)
	if !ok {
		t.Fatal("expected bind_email code in sandbox")
	}

	okEmailReq := httptest.NewRequest(http.MethodPatch, "/api/me/email", strings.NewReader(`{
		"email": "bob2@example.com",
		"current_password": "BrandNewPassword3!",
		"code": "`+bindCode+`"
	}`))
	okEmailReq.Header.Set("Authorization", "Bearer "+loginResp.Token)
	okEmailRec := httptest.NewRecorder()
	root.ServeHTTP(okEmailRec, okEmailReq)
	if okEmailRec.Code != http.StatusOK {
		t.Fatalf("PATCH /api/me/email with valid code: %d %s", okEmailRec.Code, okEmailRec.Body.String())
	}
	var updEmailResp struct {
		OK   bool `json:"ok"`
		User User `json:"user"`
	}
	_ = json.Unmarshal(okEmailRec.Body.Bytes(), &updEmailResp)
	if !updEmailResp.OK || updEmailResp.User.Email != "bob2@example.com" || !updEmailResp.User.EmailVerified {
		t.Fatalf("expected updated verified email bob2@example.com, got %+v", updEmailResp)
	}

	// 9. Audit hook received expected events
	hasAudit := func(action, result string) bool {
		for _, a := range audits {
			if a.Action == action && a.Result == result {
				return true
			}
		}
		return false
	}
	for _, want := range [][2]string{
		{"register", "fail"},
		{"register", "success"},
		{"update_password", "success"},
		{"reset_password", "success"},
		{"login", "fail"},
		{"login", "locked"},
		{"login", "success"},
		{"update_email", "fail"},
		{"update_email", "success"},
	} {
		if !hasAudit(want[0], want[1]) {
			t.Fatalf("missing audit event (%s, %s) in %+v", want[0], want[1], audits)
		}
	}
}

func TestSendEmailCodeSandboxExposureInDevMode(t *testing.T) {
	db := openTestDB(t)
	cfg := Config{
		Enabled:         true,
		SessionSecret:   "sandbox-dev-secret",
		DevLoginEnabled: true,
		EmailProvider:   EmailProviderSandbox,
	}
	store, err := NewStore(db, cfg)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	h := NewHandlers(store, cfg, HandlerDeps{})
	mux := http.NewServeMux()
	h.Register(mux)

	req := httptest.NewRequest(http.MethodPost, "/api/auth/email/send-code", strings.NewReader(`{
		"email": "devuser@example.com",
		"purpose": "register"
	}`))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 in dev sandbox mode, got %d %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		OK          bool   `json:"ok"`
		ExpiresIn   int    `json:"expires_in"`
		CooldownSec int    `json:"cooldown_sec"`
		SandboxCode string `json:"sandbox_code"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode resp: %v", err)
	}
	if !resp.OK || resp.ExpiresIn != 600 || resp.CooldownSec != 60 || len(resp.SandboxCode) != 6 {
		t.Fatalf("unexpected dev sandbox send-code response: %+v", resp)
	}
}

func TestLoginLockoutResetOnSuccess(t *testing.T) {
	lockout := NewLoginLockout()
	now := time.Date(2026, 12, 23, 5, 0, 0, 0, time.UTC)

	for i := 0; i < 3; i++ {
		if locked, _ := lockout.RecordFailure("user@example.com", "10.1.1.1", now); locked {
			t.Fatalf("should not lock on failure %d", i+1)
		}
	}
	// Successful login clears email bucket
	lockout.RecordSuccess("user@example.com")

	// 4 more failures from different IP should NOT lock email bucket yet (only 4 < 5)
	for i := 0; i < 4; i++ {
		if locked, _ := lockout.RecordFailure("user@example.com", "10.1.1.2", now); locked {
			t.Fatalf("should not lock email after reset on failure %d", i+1)
		}
	}
	// 5th failure locks email
	locked, retryAfter := lockout.RecordFailure("user@example.com", "10.1.1.2", now)
	if !locked || retryAfter <= 0 {
		t.Fatalf("expected email lock on 5th failure, got locked=%v retry=%d", locked, retryAfter)
	}
}

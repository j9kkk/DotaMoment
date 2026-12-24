package auth

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func openTestDB(t *testing.T) *sql.DB {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "auth_test.db")
	db, err := sql.Open("sqlite", dbPath+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestGuestCookieSigningAndTamperRejection(t *testing.T) {
	secret := []byte("unit-test-secret-32-bytes-minimum!!")
	gid, err := NewGuestID()
	if err != nil {
		t.Fatalf("NewGuestID: %v", err)
	}
	if len(gid) != 16 {
		t.Fatalf("expected 16 hex chars, got %q", gid)
	}
	signed := SignGuestCookie(gid, secret)
	got, ok := VerifyGuestCookie(signed, secret)
	if !ok || got != gid {
		t.Fatalf("VerifyGuestCookie failed: ok=%v got=%q want=%q", ok, got, gid)
	}

	// Tampered guest id
	parts := strings.Split(signed, ".")
	if _, ok := VerifyGuestCookie("deadbeefdeadbeef."+parts[1], secret); ok {
		t.Fatal("expected tampered guest id to be rejected")
	}
	// Tampered signature
	if _, ok := VerifyGuestCookie(gid+".tamperedSignature", secret); ok {
		t.Fatal("expected tampered signature to be rejected")
	}
	// Wrong secret
	if _, ok := VerifyGuestCookie(signed, []byte("other-secret")); ok {
		t.Fatal("expected wrong secret to be rejected")
	}
	// Invalid format
	if _, ok := VerifyGuestCookie("no-dot-cookie", secret); ok {
		t.Fatal("expected malformed cookie to be rejected")
	}
}

func TestGuestDailyQuotaDualDimensionAndRefundGuard(t *testing.T) {
	db := openTestDB(t)
	store, err := NewStore(db, Config{
		Enabled:           true,
		SessionSecret:     "test-secret",
		GuestDailyLimit:   2,
		GuestDailyIPLimit: 3,
	})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	now := time.Date(2026, 12, 19, 15, 0, 0, 0, time.UTC) // 23:00 CST (2026-12-19)
	day := BeijingDay(now)
	if day != "2026-12-19" {
		t.Fatalf("unexpected BeijingDay: %s", day)
	}

	consume := func(gid, ip string, ts time.Time) error {
		tx, err := db.Begin()
		if err != nil {
			t.Fatalf("begin tx: %v", err)
		}
		defer tx.Rollback()
		if err := store.ConsumeGuestQuotaTx(tx, gid, ip, ts); err != nil {
			return err
		}
		return tx.Commit()
	}

	// Guest 1 consumes 2 on IP1 -> succeeds, 3rd hits gid limit
	if err := consume("aaaaaaaaaaaaaaaa", "1.2.3.4", now); err != nil {
		t.Fatalf("consume 1: %v", err)
	}
	if err := consume("aaaaaaaaaaaaaaaa", "1.2.3.4", now); err != nil {
		t.Fatalf("consume 2: %v", err)
	}
	if err := consume("aaaaaaaaaaaaaaaa", "1.2.3.4", now); !errors.Is(err, ErrGuestQuotaExceeded) {
		t.Fatalf("expected ErrGuestQuotaExceeded on gid limit, got %v", err)
	}

	q, err := store.GetGuestQuota("aaaaaaaaaaaaaaaa", "1.2.3.4", now)
	if err != nil {
		t.Fatalf("GetGuestQuota: %v", err)
	}
	if q.Used != 2 || q.Limit != 2 || q.Remaining != 0 || q.Day != "2026-12-19" {
		t.Fatalf("unexpected quota status: %+v", q)
	}

	// Guest 2 clears cookie (new gid) on same IP1: 1st succeeds (IP total=3), 2nd hits IP limit=3!
	if err := consume("bbbbbbbbbbbbbbbb", "1.2.3.4", now); err != nil {
		t.Fatalf("guest2 consume 1: %v", err)
	}
	if err := consume("bbbbbbbbbbbbbbbb", "1.2.3.4", now); !errors.Is(err, ErrGuestQuotaExceeded) {
		t.Fatalf("expected ErrGuestQuotaExceeded on ip limit, got %v", err)
	}

	// Guest 3 on same IP1 reports remaining=0 due to IP cap
	q3, err := store.GetGuestQuota("cccccccccccccccc", "1.2.3.4", now)
	if err != nil {
		t.Fatalf("GetGuestQuota guest3: %v", err)
	}
	if q3.Remaining != 0 {
		t.Fatalf("expected remaining=0 when IP limit reached, got %+v", q3)
	}

	// Refund 1 for Guest 1 -> both gid and ip decrement
	tx, err := db.Begin()
	if err != nil {
		t.Fatalf("begin refund tx: %v", err)
	}
	if err := store.RefundGuestQuotaTx(tx, "guest:aaaaaaaaaaaaaaaa", "1.2.3.4", day); err != nil {
		t.Fatalf("RefundGuestQuotaTx: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit refund tx: %v", err)
	}

	qAfter, err := store.GetGuestQuota("aaaaaaaaaaaaaaaa", "1.2.3.4", now)
	if err != nil {
		t.Fatalf("GetGuestQuota after refund: %v", err)
	}
	if qAfter.Used != 1 || qAfter.Remaining != 1 {
		t.Fatalf("expected used=1 remaining=1 after refund, got %+v", qAfter)
	}

	// Guard: migrated user_id ("u_...") passed to RefundGuestQuotaTx must NOT create/touch gid:u_... row,
	// while still refunding ip:<client_ip>.
	tx2, err := db.Begin()
	if err != nil {
		t.Fatalf("begin refund tx2: %v", err)
	}
	if err := store.RefundGuestQuotaTx(tx2, "u_dev_1234567890ab", "1.2.3.4", day); err != nil {
		t.Fatalf("RefundGuestQuotaTx migrated user: %v", err)
	}
	if err := tx2.Commit(); err != nil {
		t.Fatalf("commit refund tx2: %v", err)
	}

	var dirtyCount int
	if err := db.QueryRow(`SELECT COUNT(*) FROM guest_daily_usage WHERE guest_key LIKE 'gid:u_%'`).Scan(&dirtyCount); err != nil {
		t.Fatalf("query dirty keys: %v", err)
	}
	if dirtyCount != 0 {
		t.Fatalf("expected 0 dirty gid:u_* rows, got %d", dirtyCount)
	}

	// Next Beijing day (2026-12-20 00:05 CST = 2026-12-19 16:05 UTC) resets quota
	nextDay := time.Date(2026, 12, 19, 16, 5, 0, 0, time.UTC)
	if BeijingDay(nextDay) != "2026-12-20" {
		t.Fatalf("expected 2026-12-20, got %s", BeijingDay(nextDay))
	}
	if err := consume("aaaaaaaaaaaaaaaa", "1.2.3.4", nextDay); err != nil {
		t.Fatalf("expected fresh quota on next Beijing day, got %v", err)
	}
}

func TestDevLoginDisabledAndIdempotentReuse(t *testing.T) {
	db := openTestDB(t)

	// 1. Disabled -> 403
	disabledCfg := Config{Enabled: true, SessionSecret: "sec", DevLoginEnabled: false}
	storeDis, err := NewStore(db, disabledCfg)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	muxDis := http.NewServeMux()
	NewHandlers(storeDis, disabledCfg, HandlerDeps{}).Register(muxDis)
	req := httptest.NewRequest(http.MethodPost, "/api/auth/dev-login", strings.NewReader(`{"username":"alice"}`))
	rec := httptest.NewRecorder()
	muxDis.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when AUTH_DEV_LOGIN=0, got %d body=%s", rec.Code, rec.Body.String())
	}

	// 2. Enabled -> creates deterministic user, grants initial_credits & OnNewUser ONCE, migrates guest
	enabledCfg := Config{Enabled: true, SessionSecret: "sec-123", DevLoginEnabled: true}
	store, err := NewStore(db, enabledCfg)
	if err != nil {
		t.Fatalf("NewStore enabled: %v", err)
	}
	newUserCalls := 0
	devCreditCalls := 0
	var gotIdemKey string
	var migratedFrom, migratedTo string
	mw := NewMiddleware(store, enabledCfg)
	h := NewHandlers(store, enabledCfg, HandlerDeps{
		OnNewUser: func(ctx context.Context, userID string) error {
			newUserCalls++
			return nil
		},
		GrantDevCredits: func(ctx context.Context, userID string, credits int, idemKey string) error {
			devCreditCalls++
			gotIdemKey = idemKey
			return nil
		},
		OnUserLogin: func(ctx context.Context, guestOwnerKey, userID string) error {
			migratedFrom = guestOwnerKey
			migratedTo = userID
			return nil
		},
	})
	mux := http.NewServeMux()
	h.Register(mux)
	handler := mw.Wrap(mux)

	guestCookieVal := SignGuestCookie("1122334455667788", []byte("sec-123"))

	// First login
	body1 := `{"username":"alice","nickname":"刀塔老哥","role":"user","steam32_id":170896543,"initial_credits":50}`
	req1 := httptest.NewRequest(http.MethodPost, "/api/auth/dev-login", strings.NewReader(body1))
	req1.AddCookie(&http.Cookie{Name: GuestCookieName, Value: guestCookieVal})
	rec1 := httptest.NewRecorder()
	handler.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("first dev-login failed: %d %s", rec1.Code, rec1.Body.String())
	}
	var resp1 struct {
		Token     string `json:"token"`
		ExpiresAt string `json:"expires_at"`
		User      User   `json:"user"`
	}
	if err := json.Unmarshal(rec1.Body.Bytes(), &resp1); err != nil {
		t.Fatalf("decode resp1: %v", err)
	}
	if resp1.User.ID != DevUserID("alice") {
		t.Fatalf("unexpected user_id: got %q want %q", resp1.User.ID, DevUserID("alice"))
	}
	if newUserCalls != 1 || devCreditCalls != 1 {
		t.Fatalf("expected newUser=1 devCredit=1, got %d / %d", newUserCalls, devCreditCalls)
	}
	if gotIdemKey != "dev_init:"+resp1.User.ID {
		t.Fatalf("unexpected dev credit idemKey: %q", gotIdemKey)
	}
	if migratedFrom != "guest:1122334455667788" || migratedTo != resp1.User.ID {
		t.Fatalf("unexpected guest migration: %q -> %q", migratedFrom, migratedTo)
	}
	// Must set dm_session HttpOnly cookie
	var sessionCookie *http.Cookie
	for _, c := range rec1.Result().Cookies() {
		if c.Name == SessionCookieName {
			sessionCookie = c
		}
	}
	if sessionCookie == nil || !sessionCookie.HttpOnly || sessionCookie.Value != resp1.Token {
		t.Fatalf("missing/invalid dm_session cookie: %+v", sessionCookie)
	}

	// Second login with same username -> reuses user_id, updates role/nickname, does NOT grant initial_credits again!
	body2 := `{"username":"alice","nickname":"新昵称","role":"admin","initial_credits":999}`
	req2 := httptest.NewRequest(http.MethodPost, "/api/auth/dev-login", strings.NewReader(body2))
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("second dev-login failed: %d %s", rec2.Code, rec2.Body.String())
	}
	var resp2 struct {
		User User `json:"user"`
	}
	if err := json.Unmarshal(rec2.Body.Bytes(), &resp2); err != nil {
		t.Fatalf("decode resp2: %v", err)
	}
	if resp2.User.ID != resp1.User.ID {
		t.Fatalf("expected reused user_id %q, got %q", resp1.User.ID, resp2.User.ID)
	}
	if resp2.User.Nickname != "新昵称" || resp2.User.Role != RoleAdmin || resp2.User.Steam32ID != 170896543 {
		t.Fatalf("expected updated profile preserving steam32, got %+v", resp2.User)
	}
	if newUserCalls != 1 || devCreditCalls != 1 {
		t.Fatalf("expected OnNewUser and GrantDevCredits NOT called again, got %d / %d", newUserCalls, devCreditCalls)
	}
}

func TestDualChannelAuthCookieBearerAndLogout(t *testing.T) {
	db := openTestDB(t)
	cfg := Config{
		Enabled:         true,
		SessionSecret:   "dual-channel-secret",
		DevLoginEnabled: true,
	}
	store, err := NewStore(db, cfg)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	mw := NewMiddleware(store, cfg)
	h := NewHandlers(store, cfg, HandlerDeps{
		GetBillingSummary: func(userID string) (*BillingSummary, error) {
			return &BillingSummary{Balance: 42, Frozen: 10}, nil
		},
	})
	mux := http.NewServeMux()
	h.Register(mux)
	mux.Handle("GET /api/test/protected", mw.RequireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := IdentityFromContext(r.Context())
		writeAuthJSON(w, http.StatusOK, map[string]string{"owner": id.OwnerKey()})
	})))
	mux.Handle("GET /api/test/admin", mw.RequireAdmin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeAuthJSON(w, http.StatusOK, map[string]bool{"admin": true})
	})))
	mux.HandleFunc("GET /api/worker/ping", func(w http.ResponseWriter, r *http.Request) {
		// Must bypass auth middleware (no guest cookie set, zero identity)
		id := IdentityFromContext(r.Context())
		writeAuthJSON(w, http.StatusOK, map[string]bool{"is_guest": id.IsGuest, "auth": id.Authenticated})
	})
	root := mw.Wrap(mux)

	// Worker endpoint bypasses auth middleware
	wReq := httptest.NewRequest(http.MethodGet, "/api/worker/ping", nil)
	wRec := httptest.NewRecorder()
	root.ServeHTTP(wRec, wReq)
	if len(wRec.Result().Cookies()) != 0 {
		t.Fatalf("worker route should not receive guest cookies")
	}

	// Guest hits protected -> 401 and gets dm_guest cookie
	gReq := httptest.NewRequest(http.MethodGet, "/api/test/protected", nil)
	gRec := httptest.NewRecorder()
	root.ServeHTTP(gRec, gReq)
	if gRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for guest on protected, got %d", gRec.Code)
	}
	hasGuestCookie := false
	for _, c := range gRec.Result().Cookies() {
		if c.Name == GuestCookieName {
			hasGuestCookie = true
		}
	}
	if !hasGuestCookie {
		t.Fatal("expected dm_guest cookie issued for unauthenticated request")
	}

	// Dev login as normal user
	loginReq := httptest.NewRequest(http.MethodPost, "/api/auth/dev-login", strings.NewReader(`{"username":"bob","role":"user"}`))
	loginRec := httptest.NewRecorder()
	root.ServeHTTP(loginRec, loginReq)
	var loginResp struct {
		Token string `json:"token"`
		User  User   `json:"user"`
	}
	_ = json.Unmarshal(loginRec.Body.Bytes(), &loginResp)

	// Cookie auth works on /api/auth/me and /api/test/protected
	meReq := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	meReq.AddCookie(&http.Cookie{Name: SessionCookieName, Value: loginResp.Token})
	meRec := httptest.NewRecorder()
	root.ServeHTTP(meRec, meReq)
	if meRec.Code != http.StatusOK {
		t.Fatalf("/api/auth/me cookie failed: %d", meRec.Code)
	}
	var meResp struct {
		AuthEnabled   bool  `json:"auth_enabled"`
		Authenticated bool  `json:"authenticated"`
		Balance       int   `json:"balance"`
		Frozen        int   `json:"frozen"`
		User          *User `json:"user"`
	}
	_ = json.Unmarshal(meRec.Body.Bytes(), &meResp)
	if !meResp.AuthEnabled || !meResp.Authenticated || meResp.Balance != 42 || meResp.Frozen != 10 || meResp.User.ID != loginResp.User.ID {
		t.Fatalf("unexpected /api/auth/me response: %+v", meResp)
	}

	// Bearer auth works on /api/test/protected
	bReq := httptest.NewRequest(http.MethodGet, "/api/test/protected", nil)
	bReq.Header.Set("Authorization", "Bearer "+loginResp.Token)
	bRec := httptest.NewRecorder()
	root.ServeHTTP(bRec, bReq)
	if bRec.Code != http.StatusOK {
		t.Fatalf("expected 200 via Bearer token, got %d", bRec.Code)
	}

	// Normal user hitting RequireAdmin -> 403
	aReq := httptest.NewRequest(http.MethodGet, "/api/test/admin", nil)
	aReq.Header.Set("Authorization", "Bearer "+loginResp.Token)
	aRec := httptest.NewRecorder()
	root.ServeHTTP(aRec, aReq)
	if aRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin on RequireAdmin, got %d", aRec.Code)
	}

	// Logout immediately invalidates token for both Cookie and Bearer
	loReq := httptest.NewRequest(http.MethodPost, "/api/auth/logout", nil)
	loReq.Header.Set("Authorization", "Bearer "+loginResp.Token)
	loRec := httptest.NewRecorder()
	root.ServeHTTP(loRec, loReq)
	if loRec.Code != http.StatusOK {
		t.Fatalf("logout failed: %d", loRec.Code)
	}

	afterReq := httptest.NewRequest(http.MethodGet, "/api/test/protected", nil)
	afterReq.Header.Set("Authorization", "Bearer "+loginResp.Token)
	afterRec := httptest.NewRecorder()
	root.ServeHTTP(afterRec, afterReq)
	if afterRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 immediately after logout, got %d", afterRec.Code)
	}
}

func TestWeChatWebOAuthAndMiniprogramMock(t *testing.T) {
	db := openTestDB(t)

	// Unconfigured WeChat returns 503
	unconfCfg := Config{Enabled: true, SessionSecret: "sec-wc"}
	unconfStore, _ := NewStore(db, unconfCfg)
	unconfMux := http.NewServeMux()
	NewHandlers(unconfStore, unconfCfg, HandlerDeps{}).Register(unconfMux)
	qrRec0 := httptest.NewRecorder()
	unconfMux.ServeHTTP(qrRec0, httptest.NewRequest(http.MethodGet, "/api/auth/wechat/qr", nil))
	if qrRec0.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 for unconfigured wechat web, got %d", qrRec0.Code)
	}
	mpRec0 := httptest.NewRecorder()
	unconfMux.ServeHTTP(mpRec0, httptest.NewRequest(http.MethodPost, "/api/auth/wechat/miniprogram", strings.NewReader(`{"code":"abc"}`)))
	if mpRec0.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 for unconfigured wechat mp, got %d", mpRec0.Code)
	}

	// Mock WeChat API server
	mockWX := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/sns/oauth2/access_token":
			if r.URL.Query().Get("code") != "valid_web_code" {
				writeAuthJSON(w, http.StatusOK, map[string]any{"errcode": 40029, "errmsg": "invalid code"})
				return
			}
			writeAuthJSON(w, http.StatusOK, map[string]any{
				"access_token": "wx_at_123",
				"openid":       "web_openid_001",
				"unionid":      "union_shared_999",
			})
		case "/sns/userinfo":
			writeAuthJSON(w, http.StatusOK, map[string]any{
				"openid":     "web_openid_001",
				"unionid":    "union_shared_999",
				"nickname":   "微信刀友",
				"headimgurl": "https://wx.example/avatar.png",
			})
		case "/sns/jscode2session":
			if r.URL.Query().Get("js_code") != "valid_mp_code" {
				writeAuthJSON(w, http.StatusOK, map[string]any{"errcode": 40029, "errmsg": "bad mp code"})
				return
			}
			writeAuthJSON(w, http.StatusOK, map[string]any{
				"openid":      "mp_openid_001",
				"unionid":     "union_shared_999",
				"session_key": "sess_key_xyz",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockWX.Close()

	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	cfg := Config{
		Enabled:            true,
		SessionSecret:      "wx-test-secret",
		PublicBaseURL:      "https://dotamoment.cn",
		WeChatWebAppID:     "wx_web_app",
		WeChatWebAppSecret: "wx_web_sec",
		WeChatWebRedirect:  "https://dotamoment.cn/api/auth/wechat/callback",
		WeChatMPAppID:      "wx_mp_app",
		WeChatMPAppSecret:  "wx_mp_sec",
	}
	store, err := NewStore(db, cfg)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	wc := NewWeChatClient(cfg)
	wc.APIBaseURL = mockWX.URL
	wc.HTTPClient = mockWX.Client()

	h := NewHandlers(store, cfg, HandlerDeps{WeChat: wc})
	h.SetClock(func() time.Time { return now })
	mux := http.NewServeMux()
	h.Register(mux)

	// 1. Open redirect attempt on /api/auth/wechat/qr is neutralized to "/"
	qrReq := httptest.NewRequest(http.MethodGet, "/api/auth/wechat/qr?return_to=//evil.com/phish", nil)
	qrRec := httptest.NewRecorder()
	mux.ServeHTTP(qrRec, qrReq)
	if qrRec.Code != http.StatusOK {
		t.Fatalf("wechat qr failed: %d %s", qrRec.Code, qrRec.Body.String())
	}
	var qrResp struct {
		AuthorizeURL string `json:"authorize_url"`
		State        string `json:"state"`
		ExpiresIn    int    `json:"expires_in"`
	}
	_ = json.Unmarshal(qrRec.Body.Bytes(), &qrResp)
	if !strings.Contains(qrResp.AuthorizeURL, "appid=wx_web_app") || qrResp.ExpiresIn != 600 {
		t.Fatalf("unexpected qr response: %+v", qrResp)
	}

	// Tampered state rejected -> 302 redirect to /?auth_error=INVALID_STATE&auth_msg=...
	badCbRec := httptest.NewRecorder()
	mux.ServeHTTP(badCbRec, httptest.NewRequest(http.MethodGet, "/api/auth/wechat/callback?code=valid_web_code&state="+url.QueryEscape(qrResp.State+"tamper"), nil))
	if badCbRec.Code != http.StatusFound {
		t.Fatalf("expected 302 for tampered state, got %d body=%s", badCbRec.Code, badCbRec.Body.String())
	}
	badLoc, err := url.Parse(badCbRec.Header().Get("Location"))
	if err != nil || badLoc.Path != "/" || badLoc.Query().Get("auth_error") != "INVALID_STATE" || badLoc.Query().Get("auth_msg") == "" {
		t.Fatalf("expected 302 /?auth_error=INVALID_STATE&auth_msg=..., got %q", badCbRec.Header().Get("Location"))
	}

	// Expired state (>10 min) rejected -> 302 redirect to /?auth_error=INVALID_STATE&auth_msg=...
	h.SetClock(func() time.Time { return now.Add(11 * time.Minute) })
	expCbRec := httptest.NewRecorder()
	mux.ServeHTTP(expCbRec, httptest.NewRequest(http.MethodGet, "/api/auth/wechat/callback?code=valid_web_code&state="+url.QueryEscape(qrResp.State), nil))
	if expCbRec.Code != http.StatusFound {
		t.Fatalf("expected 302 for expired state, got %d body=%s", expCbRec.Code, expCbRec.Body.String())
	}
	expLoc, err := url.Parse(expCbRec.Header().Get("Location"))
	if err != nil || expLoc.Path != "/" || expLoc.Query().Get("auth_error") != "INVALID_STATE" || expLoc.Query().Get("auth_msg") == "" {
		t.Fatalf("expected 302 /?auth_error=INVALID_STATE&auth_msg=..., got %q", expCbRec.Header().Get("Location"))
	}

	// Valid callback within TTL -> 302 to sanitized "/?auth_ok=wechat_login" (not //evil.com!) + sets dm_session
	h.SetClock(func() time.Time { return now.Add(2 * time.Minute) })
	okCbRec := httptest.NewRecorder()
	mux.ServeHTTP(okCbRec, httptest.NewRequest(http.MethodGet, "/api/auth/wechat/callback?code=valid_web_code&state="+url.QueryEscape(qrResp.State), nil))
	if okCbRec.Code != http.StatusFound {
		t.Fatalf("expected 302 on callback, got %d body=%s", okCbRec.Code, okCbRec.Body.String())
	}
	if loc := okCbRec.Header().Get("Location"); loc != "/?auth_ok=wechat_login" {
		t.Fatalf("expected open-redirect neutralized to '/?auth_ok=wechat_login', got %q", loc)
	}

	// Valid return_to (/studio) preserved + auth_ok=wechat_login
	qrReq2 := httptest.NewRequest(http.MethodGet, "/api/auth/wechat/qr?return_to=/studio", nil)
	qrRec2 := httptest.NewRecorder()
	mux.ServeHTTP(qrRec2, qrReq2)
	var qrResp2 struct {
		State string `json:"state"`
	}
	_ = json.Unmarshal(qrRec2.Body.Bytes(), &qrResp2)
	cbRec2 := httptest.NewRecorder()
	mux.ServeHTTP(cbRec2, httptest.NewRequest(http.MethodGet, "/api/auth/wechat/callback?code=valid_web_code&state="+url.QueryEscape(qrResp2.State), nil))
	if cbRec2.Code != http.StatusFound || cbRec2.Header().Get("Location") != "/studio?auth_ok=wechat_login" {
		t.Fatalf("expected 302 to /studio?auth_ok=wechat_login, got %d loc=%q", cbRec2.Code, cbRec2.Header().Get("Location"))
	}

	// 2. Miniprogram login with same unionid merges into the SAME user account and sets wechat_mp_openid!
	mpReq := httptest.NewRequest(http.MethodPost, "/api/auth/wechat/miniprogram", strings.NewReader(`{"code":"valid_mp_code","nickname":"微信刀友MP"}`))
	mpRec := httptest.NewRecorder()
	mux.ServeHTTP(mpRec, mpReq)
	if mpRec.Code != http.StatusOK {
		t.Fatalf("mp login failed: %d %s", mpRec.Code, mpRec.Body.String())
	}
	var mpResp struct {
		Token     string `json:"token"`
		User      User   `json:"user"`
		IsNewUser bool   `json:"is_new_user"`
	}
	_ = json.Unmarshal(mpRec.Body.Bytes(), &mpResp)
	if mpResp.IsNewUser {
		t.Fatal("expected mp login with shared unionid to reuse existing web user (is_new_user=false)")
	}
	if mpResp.Token == "" {
		t.Fatal("expected non-empty mp bearer token")
	}
	stored, err := store.GetUserByID(mpResp.User.ID)
	if err != nil {
		t.Fatalf("GetUserByID: %v", err)
	}
	if stored.WeChatMPOpenID != "mp_openid_001" || stored.WeChatWebOpenID != "web_openid_001" || stored.WeChatUnionID != "union_shared_999" {
		t.Fatalf("expected both web & mp openids merged via unionid, got %+v", stored)
	}
}

func TestSteam32AndReferralBinding(t *testing.T) {
	db := openTestDB(t)
	cfg := Config{
		Enabled:         true,
		SessionSecret:   "ref-secret",
		DevLoginEnabled: true,
		PublicBaseURL:   "https://dotamoment.cn",
	}
	store, err := NewStore(db, cfg)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	mw := NewMiddleware(store, cfg)
	var boundPairs [][2]string
	h := NewHandlers(store, cfg, HandlerDeps{
		BindReferral: func(inviterID, inviteeID string) error {
			boundPairs = append(boundPairs, [2]string{inviterID, inviteeID})
			return nil
		},
		ReferralStats: func(userID string) (*ReferralStats, error) {
			return &ReferralStats{InvitedCount: 1, RewardedCount: 1, TotalEarnedCredits: 20}, nil
		},
	})
	mux := http.NewServeMux()
	h.Register(mux)
	root := mw.Wrap(mux)

	login := func(username string) (string, User) {
		rec := httptest.NewRecorder()
		root.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/auth/dev-login", bytes.NewBufferString(`{"username":"`+username+`"}`)))
		var resp struct {
			Token string `json:"token"`
			User  User   `json:"user"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		return resp.Token, resp.User
	}

	tokA, userA := login("inviter_a")
	tokB, userB := login("invitee_b")

	// PATCH /api/me/steam32: unauthenticated -> 401
	sRec0 := httptest.NewRecorder()
	root.ServeHTTP(sRec0, httptest.NewRequest(http.MethodPatch, "/api/me/steam32", strings.NewReader(`{"steam32_id":170896543}`)))
	if sRec0.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 unauth steam32, got %d", sRec0.Code)
	}

	// Invalid steam32 -> 400
	sReqBad := httptest.NewRequest(http.MethodPatch, "/api/me/steam32", strings.NewReader(`{"steam32_id":-1}`))
	sReqBad.Header.Set("Authorization", "Bearer "+tokA)
	sRecBad := httptest.NewRecorder()
	root.ServeHTTP(sRecBad, sReqBad)
	if sRecBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 invalid steam32, got %d", sRecBad.Code)
	}

	// Bind steam32 -> 200
	sReqOk := httptest.NewRequest(http.MethodPatch, "/api/me/steam32", strings.NewReader(`{"steam32_id":170896543}`))
	sReqOk.Header.Set("Authorization", "Bearer "+tokA)
	sRecOk := httptest.NewRecorder()
	root.ServeHTTP(sRecOk, sReqOk)
	if sRecOk.Code != http.StatusOK {
		t.Fatalf("expected 200 bind steam32, got %d", sRecOk.Code)
	}
	uA, _ := store.GetUserByID(userA.ID)
	if uA.Steam32ID != 170896543 {
		t.Fatalf("expected steam32=170896543, got %d", uA.Steam32ID)
	}

	// Unbind steam32 (0) -> 200
	sReqUnbind := httptest.NewRequest(http.MethodPatch, "/api/me/steam32", strings.NewReader(`{"steam32_id":0}`))
	sReqUnbind.Header.Set("Authorization", "Bearer "+tokA)
	sRecUnbind := httptest.NewRecorder()
	root.ServeHTTP(sRecUnbind, sReqUnbind)
	if sRecUnbind.Code != http.StatusOK {
		t.Fatalf("expected 200 unbind steam32, got %d", sRecUnbind.Code)
	}
	uA, _ = store.GetUserByID(userA.ID)
	if uA.Steam32ID != 0 {
		t.Fatalf("expected steam32=0 after unbind, got %d", uA.Steam32ID)
	}

	// Referral bind: non-existent -> 404
	rReq404 := httptest.NewRequest(http.MethodPost, "/api/me/referral/bind", strings.NewReader(`{"referral_code":"NOPE9999"}`))
	rReq404.Header.Set("Authorization", "Bearer "+tokB)
	rRec404 := httptest.NewRecorder()
	root.ServeHTTP(rRec404, rReq404)
	if rRec404.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown referral code, got %d", rRec404.Code)
	}

	// Self referral -> 409
	rReqSelf := httptest.NewRequest(http.MethodPost, "/api/me/referral/bind", strings.NewReader(`{"referral_code":"`+userA.ReferralCode+`"}`))
	rReqSelf.Header.Set("Authorization", "Bearer "+tokA)
	rRecSelf := httptest.NewRecorder()
	root.ServeHTTP(rRecSelf, rReqSelf)
	if rRecSelf.Code != http.StatusConflict {
		t.Fatalf("expected 409 for self referral, got %d", rRecSelf.Code)
	}

	// Valid bind B -> A -> 200
	rReqOk := httptest.NewRequest(http.MethodPost, "/api/me/referral/bind", strings.NewReader(`{"referral_code":"`+strings.ToLower(userA.ReferralCode)+`"}`))
	rReqOk.Header.Set("Authorization", "Bearer "+tokB)
	rRecOk := httptest.NewRecorder()
	root.ServeHTTP(rRecOk, rReqOk)
	if rRecOk.Code != http.StatusOK {
		t.Fatalf("expected 200 valid referral bind, got %d body=%s", rRecOk.Code, rRecOk.Body.String())
	}
	if len(boundPairs) != 1 || boundPairs[0][0] != userA.ID || boundPairs[0][1] != userB.ID {
		t.Fatalf("expected BindReferral callback (%s -> %s), got %+v", userA.ID, userB.ID, boundPairs)
	}

	// Duplicate bind B -> 409
	rReqDup := httptest.NewRequest(http.MethodPost, "/api/me/referral/bind", strings.NewReader(`{"referral_code":"`+userA.ReferralCode+`"}`))
	rReqDup.Header.Set("Authorization", "Bearer "+tokB)
	rRecDup := httptest.NewRecorder()
	root.ServeHTTP(rRecDup, rReqDup)
	if rRecDup.Code != http.StatusConflict {
		t.Fatalf("expected 409 duplicate referral bind, got %d", rRecDup.Code)
	}

	// GET /api/me/referral for userA
	getRefReq := httptest.NewRequest(http.MethodGet, "/api/me/referral", nil)
	getRefReq.Header.Set("Authorization", "Bearer "+tokA)
	getRefRec := httptest.NewRecorder()
	root.ServeHTTP(getRefRec, getRefReq)
	if getRefRec.Code != http.StatusOK {
		t.Fatalf("GET /api/me/referral failed: %d", getRefRec.Code)
	}
	var refResp struct {
		ReferralCode  string        `json:"referral_code"`
		ShareURL      string        `json:"share_url"`
		RewardInviter int           `json:"reward_inviter"`
		RewardInvitee int           `json:"reward_invitee"`
		Stats         ReferralStats `json:"stats"`
	}
	_ = json.Unmarshal(getRefRec.Body.Bytes(), &refResp)
	if refResp.ReferralCode != userA.ReferralCode || refResp.ShareURL != "https://dotamoment.cn/?ref="+userA.ReferralCode || refResp.Stats.TotalEarnedCredits != 20 {
		t.Fatalf("unexpected /api/me/referral resp: %+v", refResp)
	}
}

func TestPasswordHashVerifyAndInputValidation(t *testing.T) {
	// Email validation & normalization
	got, err := NormalizeEmail("  Alice.Dota+1@Example.COM ")
	if err != nil || got != "alice.dota+1@example.com" {
		t.Fatalf("NormalizeEmail failed: got=%q err=%v", got, err)
	}
	for _, bad := range []string{"", "not-an-email", "a@b", "a@b.", "Name <a@b.com>", "a b@c.com", ".a@b.com"} {
		if _, err := NormalizeEmail(bad); !errors.Is(err, ErrInvalidEmail) {
			t.Fatalf("expected ErrInvalidEmail for %q, got %v", bad, err)
		}
	}

	// Phone validation & normalization
	if p, err := NormalizePhone("+86 138-0013-8000"); err != nil || p != "13800138000" {
		t.Fatalf("NormalizePhone CN failed: got=%q err=%v", p, err)
	}
	if p, err := NormalizePhone("+1 415 555 2671"); err != nil || p != "+14155552671" {
		t.Fatalf("NormalizePhone E.164 failed: got=%q err=%v", p, err)
	}
	if p, err := NormalizePhone("   "); err != nil || p != "" {
		t.Fatalf("NormalizePhone empty unbind failed: got=%q err=%v", p, err)
	}
	if _, err := NormalizePhone("12345"); !errors.Is(err, ErrInvalidPhone) {
		t.Fatalf("expected ErrInvalidPhone for 12345, got %v", err)
	}

	// PBKDF2 password hashing & verification
	if _, err := HashPassword("short7"); !errors.Is(err, ErrInvalidPassword) {
		t.Fatalf("expected ErrInvalidPassword for short password, got %v", err)
	}
	h1, err := HashPassword("SecretPass123!")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	h2, err := HashPassword("SecretPass123!")
	if err != nil {
		t.Fatalf("HashPassword second: %v", err)
	}
	if h1 == h2 {
		t.Fatal("expected distinct salts for identical passwords")
	}
	if !VerifyPassword("SecretPass123!", h1) {
		t.Fatal("expected VerifyPassword to succeed")
	}
	if VerifyPassword("WrongPass123!", h1) {
		t.Fatal("expected VerifyPassword to reject wrong password")
	}
}

func TestLegacyUsersTableMigration(t *testing.T) {
	db := openTestDB(t)
	// Simulate pre-email users table schema
	_, err := db.Exec(`
CREATE TABLE users (
	id TEXT PRIMARY KEY,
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
INSERT INTO users (id, role, nickname, referral_code, created_at, updated_at)
VALUES ('u_legacy0001', 'user', '老用户', 'LEGACY01', 1700000000, 1700000000);
`)
	if err != nil {
		t.Fatalf("seed legacy table: %v", err)
	}

	store, err := NewStore(db, Config{Enabled: true, SessionSecret: "legacy-sec"})
	if err != nil {
		t.Fatalf("NewStore migrate legacy DB: %v", err)
	}
	u, err := store.GetUserByID("u_legacy0001")
	if err != nil {
		t.Fatalf("GetUserByID legacy: %v", err)
	}
	if u.Email != "" || u.Phone != "" || u.HasPassword || u.WeChatBound {
		t.Fatalf("unexpected migrated legacy user flags: %+v", u)
	}

	// Legacy user can now bind primary email + password
	updated, err := store.UpdateEmail("u_legacy0001", "Legacy@Example.com", "", "NewPass123!")
	if err != nil {
		t.Fatalf("UpdateEmail on legacy user: %v", err)
	}
	if updated.Email != "legacy@example.com" || !updated.HasPassword {
		t.Fatalf("unexpected updated legacy user: %+v", updated)
	}
}

func TestEmailRegisterLoginAndOptionalBindingsLifecycle(t *testing.T) {
	db := openTestDB(t)

	// Mock WeChat Open Platform server for bind-qr callback test
	wxSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/sns/oauth2/access_token":
			code := r.URL.Query().Get("code")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "at_" + code,
				"openid":       "web_openid_" + code,
				"unionid":      "union_" + code,
			})
		case "/sns/userinfo":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"openid":     "web_openid_ok",
				"unionid":    "union_ok",
				"nickname":   "微信昵称",
				"headimgurl": "https://img.example.com/wx.png",
			})
		case "/sns/jscode2session":
			code := r.URL.Query().Get("js_code")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"openid":      "mp_openid_" + code,
				"unionid":     "union_mp_" + code,
				"session_key": "sk",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer wxSrv.Close()

	cfg := Config{
		Enabled:            true,
		SessionSecret:      "email-lifecycle-secret",
		AdminEmails:        []string{"Boss@Example.com"},
		PublicBaseURL:      "https://dotamoment.cn",
		WeChatWebAppID:     "wx_web_app",
		WeChatWebAppSecret: "wx_web_sec",
		WeChatMPAppID:      "wx_mp_app",
		WeChatMPAppSecret:  "wx_mp_sec",
	}
	store, err := NewStore(db, cfg)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	wxClient := NewWeChatClient(cfg)
	wxClient.OpenBaseURL = wxSrv.URL
	wxClient.APIBaseURL = wxSrv.URL

	newUserCount := 0
	regEvents := 0
	var migratedFrom, migratedTo string
	var boundReferrals [][2]string

	mw := NewMiddleware(store, cfg)
	h := NewHandlers(store, cfg, HandlerDeps{
		WeChat: wxClient,
		OnNewUser: func(ctx context.Context, userID string) error {
			newUserCount++
			return nil
		},
		OnUserRegistered: func(ctx context.Context, userID, clientType string) {
			regEvents++
		},
		OnUserLogin: func(ctx context.Context, guestOwnerKey, userID string) error {
			migratedFrom = guestOwnerKey
			migratedTo = userID
			return nil
		},
		BindReferral: func(inviterID, inviteeID string) error {
			boundReferrals = append(boundReferrals, [2]string{inviterID, inviteeID})
			return nil
		},
	})
	mux := http.NewServeMux()
	h.Register(mux)
	root := mw.Wrap(mux)

	// 1. Register admin-by-email user (also tests guest migration & OnNewUser)
	guestCookieVal := SignGuestCookie("aabbccddeeff0011", []byte(cfg.SessionSecret))
	regReq1 := httptest.NewRequest(http.MethodPost, "/api/auth/register", strings.NewReader(`{
		"email": "Boss@Example.com",
		"password": "StrongPassword1!",
		"nickname": "站长"
	}`))
	regReq1.AddCookie(&http.Cookie{Name: GuestCookieName, Value: guestCookieVal})
	regRec1 := httptest.NewRecorder()
	root.ServeHTTP(regRec1, regReq1)
	if regRec1.Code != http.StatusCreated {
		t.Fatalf("expected 201 register, got %d body=%s", regRec1.Code, regRec1.Body.String())
	}
	var regResp1 struct {
		Token     string `json:"token"`
		User      User   `json:"user"`
		IsNewUser bool   `json:"is_new_user"`
	}
	if err := json.Unmarshal(regRec1.Body.Bytes(), &regResp1); err != nil {
		t.Fatalf("decode regResp1: %v", err)
	}
	if regResp1.User.Email != "boss@example.com" || regResp1.User.Role != RoleAdmin || !regResp1.User.HasPassword || regResp1.User.WeChatBound || !regResp1.IsNewUser {
		t.Fatalf("unexpected registered user1: %+v", regResp1)
	}
	if newUserCount != 1 || regEvents != 1 || migratedFrom != "guest:aabbccddeeff0011" || migratedTo != regResp1.User.ID {
		t.Fatalf("lifecycle callbacks mismatch: new=%d reg=%d migrated=%s->%s", newUserCount, regEvents, migratedFrom, migratedTo)
	}

	// 2. Duplicate email (different casing) -> 409
	dupReq := httptest.NewRequest(http.MethodPost, "/api/auth/register", strings.NewReader(`{
		"email": "boss@EXAMPLE.com",
		"password": "AnotherPassword1!"
	}`))
	dupRec := httptest.NewRecorder()
	root.ServeHTTP(dupRec, dupReq)
	if dupRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 duplicate email, got %d body=%s", dupRec.Code, dupRec.Body.String())
	}

	// 3. Register second user with referral_code -> auto binds referrer
	regReq2 := httptest.NewRequest(http.MethodPost, "/api/auth/register", strings.NewReader(`{
		"email": "player2@example.com",
		"password": "Player2Password!",
		"referral_code": "`+regResp1.User.ReferralCode+`"
	}`))
	regRec2 := httptest.NewRecorder()
	root.ServeHTTP(regRec2, regReq2)
	if regRec2.Code != http.StatusCreated {
		t.Fatalf("expected 201 register user2, got %d body=%s", regRec2.Code, regRec2.Body.String())
	}
	var regResp2 struct {
		Token string `json:"token"`
		User  User   `json:"user"`
	}
	_ = json.Unmarshal(regRec2.Body.Bytes(), &regResp2)
	if regResp2.User.Nickname != "player2" || regResp2.User.ReferredBy != regResp1.User.ID || len(boundReferrals) != 1 {
		t.Fatalf("unexpected user2 register/referral: user=%+v bound=%+v", regResp2.User, boundReferrals)
	}

	// 4. Login wrong password -> 401; correct password -> 200
	badLogin := httptest.NewRequest(http.MethodPost, "/api/auth/login", strings.NewReader(`{
		"email": "player2@example.com",
		"password": "WrongPassword!"
	}`))
	badLoginRec := httptest.NewRecorder()
	root.ServeHTTP(badLoginRec, badLogin)
	if badLoginRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 wrong password, got %d", badLoginRec.Code)
	}

	okLogin := httptest.NewRequest(http.MethodPost, "/api/auth/login", strings.NewReader(`{
		"email": "PLAYER2@example.com",
		"password": "Player2Password!"
	}`))
	okLoginRec := httptest.NewRecorder()
	root.ServeHTTP(okLoginRec, okLogin)
	if okLoginRec.Code != http.StatusOK {
		t.Fatalf("expected 200 email login, got %d body=%s", okLoginRec.Code, okLoginRec.Body.String())
	}

	// 5. Optional binding: phone + uniqueness + unbind
	phoneReq := httptest.NewRequest(http.MethodPatch, "/api/me/phone", strings.NewReader(`{"phone":"+86 139 1234 5678"}`))
	phoneReq.Header.Set("Authorization", "Bearer "+regResp1.Token)
	phoneRec := httptest.NewRecorder()
	root.ServeHTTP(phoneRec, phoneReq)
	if phoneRec.Code != http.StatusOK {
		t.Fatalf("expected 200 bind phone, got %d body=%s", phoneRec.Code, phoneRec.Body.String())
	}

	// Same phone on user2 -> 409
	phoneDupReq := httptest.NewRequest(http.MethodPatch, "/api/me/phone", strings.NewReader(`{"phone":"13912345678"}`))
	phoneDupReq.Header.Set("Authorization", "Bearer "+regResp2.Token)
	phoneDupRec := httptest.NewRecorder()
	root.ServeHTTP(phoneDupRec, phoneDupReq)
	if phoneDupRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 duplicate phone, got %d body=%s", phoneDupRec.Code, phoneDupRec.Body.String())
	}

	// 6. Optional binding: WeChat Web bind-qr -> callback -> bound; duplicate on user2 -> 409; unbind succeeds for email user
	bindQRReq := httptest.NewRequest(http.MethodGet, "/api/me/wechat/bind-qr?return_to=/studio", nil)
	bindQRReq.Header.Set("Authorization", "Bearer "+regResp1.Token)
	bindQRRec := httptest.NewRecorder()
	root.ServeHTTP(bindQRRec, bindQRReq)
	if bindQRRec.Code != http.StatusOK {
		t.Fatalf("expected 200 bind-qr, got %d body=%s", bindQRRec.Code, bindQRRec.Body.String())
	}
	var qrResp struct {
		State string `json:"state"`
	}
	_ = json.Unmarshal(bindQRRec.Body.Bytes(), &qrResp)

	// Callback without matching session -> 302 to /studio?auth_error=UNAUTHORIZED&auth_msg=...
	cbNoAuth := httptest.NewRequest(http.MethodGet, "/api/auth/wechat/callback?code=ok&state="+url.QueryEscape(qrResp.State), nil)
	cbNoAuthRec := httptest.NewRecorder()
	root.ServeHTTP(cbNoAuthRec, cbNoAuth)
	if cbNoAuthRec.Code != http.StatusFound {
		t.Fatalf("expected 302 bind callback without session, got %d", cbNoAuthRec.Code)
	}
	noAuthLoc, err := url.Parse(cbNoAuthRec.Header().Get("Location"))
	if err != nil || noAuthLoc.Path != "/studio" || noAuthLoc.Query().Get("auth_error") != "UNAUTHORIZED" || noAuthLoc.Query().Get("auth_msg") == "" {
		t.Fatalf("expected 302 /studio?auth_error=UNAUTHORIZED&auth_msg=..., got %q", cbNoAuthRec.Header().Get("Location"))
	}

	// Callback with matching session -> 302 redirect & user1 now has wechat_bound=true
	cbAuth := httptest.NewRequest(http.MethodGet, "/api/auth/wechat/callback?code=ok&state="+url.QueryEscape(qrResp.State), nil)
	cbAuth.Header.Set("Authorization", "Bearer "+regResp1.Token)
	cbAuthRec := httptest.NewRecorder()
	root.ServeHTTP(cbAuthRec, cbAuth)
	if cbAuthRec.Code != http.StatusFound || cbAuthRec.Header().Get("Location") != "/studio?auth_ok=wechat_bind" {
		t.Fatalf("expected 302 /studio?auth_ok=wechat_bind on bind callback, got %d loc=%q body=%s", cbAuthRec.Code, cbAuthRec.Header().Get("Location"), cbAuthRec.Body.String())
	}
	u1, _ := store.GetUserByID(regResp1.User.ID)
	if !u1.WeChatBound || u1.WeChatUnionID != "union_ok" {
		t.Fatalf("expected user1 wechat bound, got %+v", u1)
	}

	// User2 tries to bind same WeChat -> 302 with auth_error=WECHAT_ALREADY_BOUND
	bindQR2 := httptest.NewRequest(http.MethodGet, "/api/me/wechat/bind-qr", nil)
	bindQR2.Header.Set("Authorization", "Bearer "+regResp2.Token)
	bindQR2Rec := httptest.NewRecorder()
	root.ServeHTTP(bindQR2Rec, bindQR2)
	var qrResp2 struct {
		State string `json:"state"`
	}
	_ = json.Unmarshal(bindQR2Rec.Body.Bytes(), &qrResp2)
	cbDup := httptest.NewRequest(http.MethodGet, "/api/auth/wechat/callback?code=ok&state="+url.QueryEscape(qrResp2.State), nil)
	cbDup.Header.Set("Authorization", "Bearer "+regResp2.Token)
	cbDupRec := httptest.NewRecorder()
	root.ServeHTTP(cbDupRec, cbDup)
	if cbDupRec.Code != http.StatusFound {
		t.Fatalf("expected 302 duplicate wechat bind, got %d body=%s", cbDupRec.Code, cbDupRec.Body.String())
	}
	dupLoc, err := url.Parse(cbDupRec.Header().Get("Location"))
	if err != nil || dupLoc.Path != "/" || dupLoc.Query().Get("auth_error") != "WECHAT_ALREADY_BOUND" || dupLoc.Query().Get("auth_msg") == "" {
		t.Fatalf("expected 302 /?auth_error=WECHAT_ALREADY_BOUND&auth_msg=..., got %q", cbDupRec.Header().Get("Location"))
	}

	// User1 unbinds WeChat (allowed because email+password are set) -> 200
	unbindReq := httptest.NewRequest(http.MethodDelete, "/api/me/wechat", nil)
	unbindReq.Header.Set("Authorization", "Bearer "+regResp1.Token)
	unbindRec := httptest.NewRecorder()
	root.ServeHTTP(unbindRec, unbindReq)
	if unbindRec.Code != http.StatusOK {
		t.Fatalf("expected 200 unbind wechat, got %d body=%s", unbindRec.Code, unbindRec.Body.String())
	}
	u1, _ = store.GetUserByID(regResp1.User.ID)
	if u1.WeChatBound {
		t.Fatalf("expected user1 wechat unbound, got %+v", u1)
	}

	// 7. WeChat-only user cannot unbind WeChat until binding email+password
	wxOnly, _, err := store.UpsertWeChatMPUser("union_only", "mp_only", "微信纯用户", "")
	if err != nil {
		t.Fatalf("UpsertWeChatMPUser: %v", err)
	}
	wxOnlyTok, _, _, _ := store.CreateSession(wxOnly.ID, ClientTypeMiniprogram, "", "")
	unbindFailReq := httptest.NewRequest(http.MethodDelete, "/api/me/wechat", nil)
	unbindFailReq.Header.Set("Authorization", "Bearer "+wxOnlyTok)
	unbindFailRec := httptest.NewRecorder()
	root.ServeHTTP(unbindFailRec, unbindFailReq)
	if unbindFailRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 unbind last login method, got %d body=%s", unbindFailRec.Code, unbindFailRec.Body.String())
	}

	// Search by email & phone in ListUsers
	foundByEmail, totalEmail, err := store.ListUsers("boss@example.com", 20, 0)
	if err != nil || totalEmail != 1 || len(foundByEmail) != 1 || foundByEmail[0].ID != regResp1.User.ID {
		t.Fatalf("ListUsers by email failed: total=%d found=%+v err=%v", totalEmail, foundByEmail, err)
	}
	foundByPhone, totalPhone, err := store.ListUsers("13912345678", 20, 0)
	if err != nil || totalPhone != 1 || len(foundByPhone) != 1 || foundByPhone[0].ID != regResp1.User.ID {
		t.Fatalf("ListUsers by phone failed: total=%d found=%+v err=%v", totalPhone, foundByPhone, err)
	}

	// 8. Change password & verify new password works
	pwReq := httptest.NewRequest(http.MethodPost, "/api/me/password", strings.NewReader(`{
		"current_password": "Player2Password!",
		"new_password": "Player2NewPass99!"
	}`))
	pwReq.Header.Set("Authorization", "Bearer "+regResp2.Token)
	pwRec := httptest.NewRecorder()
	root.ServeHTTP(pwRec, pwReq)
	if pwRec.Code != http.StatusOK {
		t.Fatalf("expected 200 update password, got %d body=%s", pwRec.Code, pwRec.Body.String())
	}
	loginNewPW := httptest.NewRequest(http.MethodPost, "/api/auth/login", strings.NewReader(`{
		"email": "player2@example.com",
		"password": "Player2NewPass99!"
	}`))
	loginNewPWRec := httptest.NewRecorder()
	root.ServeHTTP(loginNewPWRec, loginNewPW)
	if loginNewPWRec.Code != http.StatusOK {
		t.Fatalf("expected 200 login with updated password, got %d body=%s", loginNewPWRec.Code, loginNewPWRec.Body.String())
	}

	// 9. AdminUpdateUserStatus bans user & revokes all sessions; AdminUpdateUserRole promotes/demotes & guards env-pinned superadmin
	u2Updated, revoked, err := store.UpdateUserStatus(regResp2.User.ID, StatusBanned)
	if err != nil || u2Updated.Status != StatusBanned || revoked < 1 {
		t.Fatalf("UpdateUserStatus ban failed: user=%+v revoked=%d err=%v", u2Updated, revoked, err)
	}
	if _, _, err := store.GetSessionUser(regResp2.Token, time.Now()); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("expected revoked session ErrSessionNotFound after ban, got %v", err)
	}
	bannedLogin := httptest.NewRequest(http.MethodPost, "/api/auth/login", strings.NewReader(`{
		"email": "player2@example.com",
		"password": "Player2NewPass99!"
	}`))
	bannedLoginRec := httptest.NewRecorder()
	root.ServeHTTP(bannedLoginRec, bannedLogin)
	if bannedLoginRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for banned email user, got %d body=%s", bannedLoginRec.Code, bannedLoginRec.Body.String())
	}

	// Unban user2 & promote to admin
	if _, _, err := store.UpdateUserStatus(regResp2.User.ID, StatusActive); err != nil {
		t.Fatalf("UpdateUserStatus unban failed: %v", err)
	}
	if promoted, err := store.UpdateUserRole(regResp2.User.ID, RoleAdmin); err != nil || promoted.Role != RoleAdmin {
		t.Fatalf("UpdateUserRole promote failed: user=%+v err=%v", promoted, err)
	}
	// Env-pinned superadmin (boss@example.com) cannot be demoted
	if _, err := store.UpdateUserRole(regResp1.User.ID, RoleUser); err == nil {
		t.Fatal("expected error when demoting env-pinned ADMIN_EMAILS superadmin")
	}

	// /api/auth/me reports unlimited_credits=true for admin
	meAdminReq := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	meAdminReq.Header.Set("Authorization", "Bearer "+regResp1.Token)
	meAdminRec := httptest.NewRecorder()
	root.ServeHTTP(meAdminRec, meAdminReq)
	var meAdminResp struct {
		UnlimitedCredits bool `json:"unlimited_credits"`
	}
	_ = json.Unmarshal(meAdminRec.Body.Bytes(), &meAdminResp)
	if !meAdminResp.UnlimitedCredits {
		t.Fatalf("expected unlimited_credits=true for admin in /api/auth/me, body=%s", meAdminRec.Body.String())
	}
}

func TestAuthMeRuntimeFeaturesInjection(t *testing.T) {
	db := openTestDB(t)
	cfg := Config{Enabled: false, SessionSecret: "feat-secret"}
	store, err := NewStore(db, cfg)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	h := NewHandlers(store, cfg, HandlerDeps{
		AdminDevOpen:   true,
		WatcherEnabled: true,
	})
	mux := http.NewServeMux()
	h.Register(mux)
	root := NewMiddleware(store, cfg).Wrap(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	rec := httptest.NewRecorder()
	root.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/auth/me failed: %d %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Features struct {
			AdminDevOpen   bool `json:"admin_dev_open"`
			WatcherEnabled bool `json:"watcher_enabled"`
		} `json:"features"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal me: %v", err)
	}
	if !resp.Features.AdminDevOpen || !resp.Features.WatcherEnabled {
		t.Fatalf("expected admin_dev_open=true and watcher_enabled=true, got %+v", resp.Features)
	}

	// SetRuntimeFeatures updates runtime flags dynamically
	h.SetRuntimeFeatures(false, true)
	rec2 := httptest.NewRecorder()
	root.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/api/auth/me", nil))
	_ = json.Unmarshal(rec2.Body.Bytes(), &resp)
	if resp.Features.AdminDevOpen || !resp.Features.WatcherEnabled {
		t.Fatalf("expected admin_dev_open=false and watcher_enabled=true after SetRuntimeFeatures, got %+v", resp.Features)
	}
}

func TestStorageFeaturesExposedInMe(t *testing.T) {
	db := openTestDB(t)
	cfg := Config{Enabled: true, SessionSecret: "storage-features-sec"}
	store, err := NewStore(db, cfg)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	h := NewHandlers(store, cfg, HandlerDeps{})
	mux := http.NewServeMux()
	h.Register(mux)
	root := NewMiddleware(store, cfg).Wrap(mux)

	getFeatures := func() map[string]any {
		t.Helper()
		rec := httptest.NewRecorder()
		root.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/auth/me", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/auth/me failed: %d %s", rec.Code, rec.Body.String())
		}
		var raw struct {
			Features map[string]any `json:"features"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		return raw.Features
	}

	// 默认值：storage_backend="local", outputs_ttl_days=0, clips_ttl_days=0
	f0 := getFeatures()
	if f0["storage_backend"] != "local" || f0["outputs_ttl_days"] != float64(0) || f0["clips_ttl_days"] != float64(0) {
		t.Fatalf("unexpected default storage features: %+v", f0)
	}

	// 通过 SetStorageFeatures 动态注入 local + TTL
	h.SetStorageFeatures("local", 14, 7)
	f1 := getFeatures()
	if f1["storage_backend"] != "local" || f1["outputs_ttl_days"] != float64(14) || f1["clips_ttl_days"] != float64(7) {
		t.Fatalf("unexpected local storage features: %+v", f1)
	}

	// 切换 s3 并校验负数兜底为 0
	h.SetStorageFeatures("s3", -3, -1)
	f2 := getFeatures()
	if f2["storage_backend"] != "s3" || f2["outputs_ttl_days"] != float64(0) || f2["clips_ttl_days"] != float64(0) {
		t.Fatalf("unexpected s3/clamped storage features: %+v", f2)
	}
}

func TestEmailLoginThenBindMiniprogramWithBearerToken(t *testing.T) {
	db := openTestDB(t)
	mockWX := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/sns/jscode2session" {
			http.NotFound(w, r)
			return
		}
		switch r.URL.Query().Get("js_code") {
		case "code_mp_alice":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"openid":      "mp_openid_alice",
				"unionid":     "union_alice",
				"session_key": "sk_alice",
			})
		case "code_mp_other":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"openid":      "mp_openid_other",
				"unionid":     "union_other",
				"session_key": "sk_other",
			})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"errcode": 40029,
				"errmsg":  "invalid code",
			})
		}
	}))
	defer mockWX.Close()

	cfg := Config{
		Enabled:           true,
		SessionSecret:     "mp-bind-e2e-secret",
		WeChatMPAppID:     "wx_mp_appid",
		WeChatMPAppSecret: "wx_mp_secret",
	}
	store, err := NewStore(db, cfg)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	wc := NewWeChatClient(cfg)
	wc.APIBaseURL = mockWX.URL
	wc.HTTPClient = mockWX.Client()

	mw := NewMiddleware(store, cfg)
	h := NewHandlers(store, cfg, HandlerDeps{WeChat: wc})
	mux := http.NewServeMux()
	h.Register(mux)
	root := mw.Wrap(mux)

	// 1. 邮箱注册 + 邮箱登录获取 Bearer Token（模拟小程序内关联已有 Web 邮箱号）
	regReq := httptest.NewRequest(http.MethodPost, "/api/auth/register", strings.NewReader(`{"email":"alice@example.com","password":"Password123!","nickname":"Alice"}`))
	regRec := httptest.NewRecorder()
	root.ServeHTTP(regRec, regReq)
	if regRec.Code != http.StatusCreated {
		t.Fatalf("register failed: %d %s", regRec.Code, regRec.Body.String())
	}

	loginReq := httptest.NewRequest(http.MethodPost, "/api/auth/login", strings.NewReader(`{"email":"alice@example.com","password":"Password123!"}`))
	loginRec := httptest.NewRecorder()
	root.ServeHTTP(loginRec, loginReq)
	if loginRec.Code != http.StatusOK {
		t.Fatalf("login failed: %d %s", loginRec.Code, loginRec.Body.String())
	}
	var loginResp struct {
		Token string `json:"token"`
		User  User   `json:"user"`
	}
	if err := json.Unmarshal(loginRec.Body.Bytes(), &loginResp); err != nil {
		t.Fatalf("decode loginResp: %v", err)
	}
	if loginResp.Token == "" || loginResp.User.WeChatBound {
		t.Fatalf("expected valid token and wechat_bound=false initially: %+v", loginResp)
	}

	// 2. 未登录调 bind-miniprogram -> 401 UNAUTHORIZED
	unauthRec := httptest.NewRecorder()
	root.ServeHTTP(unauthRec, httptest.NewRequest(http.MethodPost, "/api/me/wechat/bind-miniprogram", strings.NewReader(`{"code":"code_mp_alice"}`)))
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated bind-miniprogram, got %d %s", unauthRec.Code, unauthRec.Body.String())
	}

	// 3. 持 Bearer Token 调 POST /api/me/wechat/bind-miniprogram -> 200 ok:true, user.wechat_bound=true
	bindReq := httptest.NewRequest(http.MethodPost, "/api/me/wechat/bind-miniprogram", strings.NewReader(`{"code":"code_mp_alice","nickname":"WXAlice"}`))
	bindReq.Header.Set("Authorization", "Bearer "+loginResp.Token)
	bindRec := httptest.NewRecorder()
	root.ServeHTTP(bindRec, bindReq)
	if bindRec.Code != http.StatusOK {
		t.Fatalf("bind-miniprogram failed: %d %s", bindRec.Code, bindRec.Body.String())
	}
	var bindResp struct {
		OK   bool `json:"ok"`
		User User `json:"user"`
	}
	if err := json.Unmarshal(bindRec.Body.Bytes(), &bindResp); err != nil {
		t.Fatalf("decode bindResp: %v", err)
	}
	if !bindResp.OK || !bindResp.User.WeChatBound || bindResp.User.ID != loginResp.User.ID || bindResp.User.Email != "alice@example.com" {
		t.Fatalf("unexpected bindResp: %+v", bindResp)
	}

	// 4. GET /api/auth/me 持 Bearer Token 确认 wechat_bound=true
	meReq := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	meReq.Header.Set("Authorization", "Bearer "+loginResp.Token)
	meRec := httptest.NewRecorder()
	root.ServeHTTP(meRec, meReq)
	var meResp struct {
		Authenticated bool  `json:"authenticated"`
		User          *User `json:"user"`
	}
	_ = json.Unmarshal(meRec.Body.Bytes(), &meResp)
	if !meResp.Authenticated || meResp.User == nil || !meResp.User.WeChatBound {
		t.Fatalf("expected /api/auth/me user.wechat_bound=true, got %+v", meResp)
	}

	// 5. 绑定后直接通过小程序 wx.login 登录应无缝命中同一个邮箱账号（跨端合流）
	mpLoginRec := httptest.NewRecorder()
	root.ServeHTTP(mpLoginRec, httptest.NewRequest(http.MethodPost, "/api/auth/wechat/miniprogram", strings.NewReader(`{"code":"code_mp_alice"}`)))
	if mpLoginRec.Code != http.StatusOK {
		t.Fatalf("mp login after bind failed: %d %s", mpLoginRec.Code, mpLoginRec.Body.String())
	}
	var mpLoginResp struct {
		IsNewUser bool `json:"is_new_user"`
		User      User `json:"user"`
	}
	_ = json.Unmarshal(mpLoginRec.Body.Bytes(), &mpLoginResp)
	if mpLoginResp.IsNewUser || mpLoginResp.User.ID != loginResp.User.ID || mpLoginResp.User.Email != "alice@example.com" {
		t.Fatalf("expected mp login to resolve same email user %s, got %+v", loginResp.User.ID, mpLoginResp)
	}

	// 6. 同一用户幂等重复绑定同一微信 -> 200 ok:true
	rebindReq := httptest.NewRequest(http.MethodPost, "/api/me/wechat/bind-miniprogram", strings.NewReader(`{"code":"code_mp_alice"}`))
	rebindReq.Header.Set("Authorization", "Bearer "+loginResp.Token)
	rebindRec := httptest.NewRecorder()
	root.ServeHTTP(rebindRec, rebindReq)
	if rebindRec.Code != http.StatusOK {
		t.Fatalf("idempotent re-bind should return 200, got %d %s", rebindRec.Code, rebindRec.Body.String())
	}

	// 7. 同一用户尝试改绑其他微信（未先解绑）-> 409 WECHAT_ALREADY_BOUND
	swapReq := httptest.NewRequest(http.MethodPost, "/api/me/wechat/bind-miniprogram", strings.NewReader(`{"code":"code_mp_other"}`))
	swapReq.Header.Set("Authorization", "Bearer "+loginResp.Token)
	swapRec := httptest.NewRecorder()
	root.ServeHTTP(swapRec, swapReq)
	if swapRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 when binding different wechat to already-bound account, got %d %s", swapRec.Code, swapRec.Body.String())
	}
	var swapErr map[string]string
	_ = json.Unmarshal(swapRec.Body.Bytes(), &swapErr)
	if swapErr["code"] != "WECHAT_ALREADY_BOUND" || swapErr["error"] == "" {
		t.Fatalf("expected WECHAT_ALREADY_BOUND with message, got %+v", swapErr)
	}

	// 8. 另一个邮箱账号尝试绑定已被 Alice 占用的微信 OpenID -> 409 WECHAT_ALREADY_BOUND
	bobRegRec := httptest.NewRecorder()
	root.ServeHTTP(bobRegRec, httptest.NewRequest(http.MethodPost, "/api/auth/register", strings.NewReader(`{"email":"bob@example.com","password":"Password123!","nickname":"Bob"}`)))
	var bobReg struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(bobRegRec.Body.Bytes(), &bobReg)
	dupReq := httptest.NewRequest(http.MethodPost, "/api/me/wechat/bind-miniprogram", strings.NewReader(`{"code":"code_mp_alice"}`))
	dupReq.Header.Set("Authorization", "Bearer "+bobReg.Token)
	dupRec := httptest.NewRecorder()
	root.ServeHTTP(dupRec, dupReq)
	if dupRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 when binding already-bound wechat to bob, got %d %s", dupRec.Code, dupRec.Body.String())
	}
	var dupErr map[string]string
	_ = json.Unmarshal(dupRec.Body.Bytes(), &dupErr)
	if dupErr["code"] != "WECHAT_ALREADY_BOUND" || !strings.Contains(dupErr["error"], "已绑定其他账号") {
		t.Fatalf("expected WECHAT_ALREADY_BOUND with clear message, got %+v", dupErr)
	}

	// 9. 被封禁用户持未失效的 Bearer Token -> 403 USER_BANNED
	if _, err := db.Exec(`UPDATE users SET status = ? WHERE id = ?`, StatusBanned, loginResp.User.ID); err != nil {
		t.Fatalf("ban alice in db: %v", err)
	}
	banReq := httptest.NewRequest(http.MethodPost, "/api/me/wechat/bind-miniprogram", strings.NewReader(`{"code":"code_mp_alice"}`))
	banReq.Header.Set("Authorization", "Bearer "+loginResp.Token)
	banRec := httptest.NewRecorder()
	root.ServeHTTP(banRec, banReq)
	if banRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for banned user, got %d %s", banRec.Code, banRec.Body.String())
	}
	var banErr map[string]string
	_ = json.Unmarshal(banRec.Body.Bytes(), &banErr)
	if banErr["code"] != AuthErrorUserBanned {
		t.Fatalf("expected USER_BANNED code, got %+v", banErr)
	}
}

func TestMiddlewareBannedAndExpiredSessions(t *testing.T) {
	db := openTestDB(t)
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	cfg := Config{
		Enabled:        true,
		SessionSecret:  "mw-ban-secret",
		SessionTTLDays: 1,
	}
	store, err := NewStore(db, cfg)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	store.SetClock(func() time.Time { return now })

	u, err := store.RegisterEmailUserVerified("victim@example.com", "StrongPass123!", "Victim", 0, true)
	if err != nil {
		t.Fatalf("RegisterEmailUserVerified: %v", err)
	}
	tok, _, _, err := store.CreateSession(u.ID, ClientTypeWeb, "UA", "127.0.0.1")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	mw := NewMiddleware(store, cfg)
	mw.SetClock(func() time.Time { return now })
	h := NewHandlers(store, cfg, HandlerDeps{})
	h.SetClock(func() time.Time { return now })

	mux := http.NewServeMux()
	h.Register(mux)
	mux.Handle("GET /api/protected", mw.RequireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeAuthJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})))
	root := mw.Wrap(mux)

	// 1. Normal guest without credentials: no auth_error, is_guest=true, dm_guest issued
	guestRec := httptest.NewRecorder()
	root.ServeHTTP(guestRec, httptest.NewRequest(http.MethodGet, "/api/auth/me", nil))
	var guestMe map[string]any
	_ = json.Unmarshal(guestRec.Body.Bytes(), &guestMe)
	if guestMe["authenticated"] != false || guestMe["is_guest"] != true {
		t.Fatalf("normal guest mismatch: %v", guestMe)
	}
	if _, hasErr := guestMe["auth_error"]; hasErr {
		t.Fatalf("normal guest should not have auth_error: %v", guestMe)
	}

	// 2. Mark user banned directly in DB while session row still exists -> GetSessionUser returns ErrUserBanned
	if _, err := db.Exec(`UPDATE users SET status = ? WHERE id = ?`, StatusBanned, u.ID); err != nil {
		t.Fatalf("ban user in db: %v", err)
	}

	// 2a. Banned user via dm_session cookie -> clears dm_session, NO dm_guest, /api/auth/me returns is_guest=false + USER_BANNED
	banCookieReq := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	banCookieReq.AddCookie(&http.Cookie{Name: SessionCookieName, Value: tok})
	banCookieRec := httptest.NewRecorder()
	root.ServeHTTP(banCookieRec, banCookieReq)
	if banCookieRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /api/auth/me for banned user, got %d", banCookieRec.Code)
	}
	var banMe map[string]any
	_ = json.Unmarshal(banCookieRec.Body.Bytes(), &banMe)
	if banMe["authenticated"] != false || banMe["is_guest"] != false || banMe["auth_error"] != AuthErrorUserBanned {
		t.Fatalf("expected authenticated=false, is_guest=false, auth_error=USER_BANNED, got %v", banMe)
	}
	clearedSession := false
	issuedGuest := false
	for _, c := range banCookieRec.Result().Cookies() {
		if c.Name == SessionCookieName && c.MaxAge < 0 {
			clearedSession = true
		}
		if c.Name == GuestCookieName {
			issuedGuest = true
		}
	}
	if !clearedSession {
		t.Fatalf("expected dm_session cookie to be cleared on banned user request")
	}
	if issuedGuest {
		t.Fatalf("banned user must NOT be issued dm_guest cookie")
	}

	// 2b. Banned user via Authorization: Bearer hitting RequireAuth -> 403 USER_BANNED, no cookies set
	banProtReq := httptest.NewRequest(http.MethodGet, "/api/protected", nil)
	banProtReq.Header.Set("Authorization", "Bearer "+tok)
	banProtRec := httptest.NewRecorder()
	root.ServeHTTP(banProtRec, banProtReq)
	if banProtRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on RequireAuth for banned user, got %d body=%s", banProtRec.Code, banProtRec.Body.String())
	}
	var banErr map[string]string
	_ = json.Unmarshal(banProtRec.Body.Bytes(), &banErr)
	if banErr["code"] != AuthErrorUserBanned || banErr["error"] != "账号已被封禁，无法继续操作" {
		t.Fatalf("unexpected banned error body: %v", banErr)
	}
	if len(banProtRec.Result().Cookies()) != 0 {
		t.Fatalf("banned bearer request should not set any cookies, got %v", banProtRec.Result().Cookies())
	}

	// 3. Unban user & advance clock past TTL -> ErrSessionExpired -> clears cookie + SESSION_EXPIRED
	if _, err := db.Exec(`UPDATE users SET status = ? WHERE id = ?`, StatusActive, u.ID); err != nil {
		t.Fatalf("unban user: %v", err)
	}
	mw.SetClock(func() time.Time { return now.Add(48 * time.Hour) })
	expReq := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	expReq.AddCookie(&http.Cookie{Name: SessionCookieName, Value: tok})
	expRec := httptest.NewRecorder()
	root.ServeHTTP(expRec, expReq)
	var expMe map[string]any
	_ = json.Unmarshal(expRec.Body.Bytes(), &expMe)
	if expMe["authenticated"] != false || expMe["auth_error"] != AuthErrorSessionExpired {
		t.Fatalf("expected SESSION_EXPIRED on expired session cookie, got %v", expMe)
	}
	clearedExpired := false
	for _, c := range expRec.Result().Cookies() {
		if c.Name == SessionCookieName && c.MaxAge < 0 {
			clearedExpired = true
		}
	}
	if !clearedExpired {
		t.Fatalf("expected expired dm_session cookie to be cleared")
	}

	// 4. Invalid Bearer token -> SESSION_EXPIRED without clearing dm_session cookie
	invBearerReq := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	invBearerReq.Header.Set("Authorization", "Bearer completely-bogus-token")
	invBearerRec := httptest.NewRecorder()
	root.ServeHTTP(invBearerRec, invBearerReq)
	var invMe map[string]any
	_ = json.Unmarshal(invBearerRec.Body.Bytes(), &invMe)
	if invMe["authenticated"] != false || invMe["auth_error"] != AuthErrorSessionExpired {
		t.Fatalf("expected SESSION_EXPIRED on invalid bearer token, got %v", invMe)
	}
}

func TestValidateRuntimeConfig(t *testing.T) {
	cases := []struct {
		name    string
		cfg     Config
		wantErr bool
	}{
		{
			name:    "auth disabled",
			cfg:     Config{Enabled: false, EmailVerifyRequired: true, EmailProvider: EmailProviderSandbox},
			wantErr: false,
		},
		{
			name:    "email verify not required",
			cfg:     Config{Enabled: true, EmailVerifyRequired: false, EmailProvider: EmailProviderSandbox},
			wantErr: false,
		},
		{
			name:    "dev login enabled with sandbox",
			cfg:     Config{Enabled: true, EmailVerifyRequired: true, DevLoginEnabled: true, EmailProvider: EmailProviderSandbox},
			wantErr: false,
		},
		{
			name:    "prod verify required with sandbox -> fail-fast",
			cfg:     Config{Enabled: true, EmailVerifyRequired: true, DevLoginEnabled: false, EmailProvider: EmailProviderSandbox},
			wantErr: true,
		},
		{
			name:    "prod verify required with empty provider and no smtp host -> fail-fast",
			cfg:     Config{Enabled: true, EmailVerifyRequired: true, DevLoginEnabled: false},
			wantErr: true,
		},
		{
			name:    "prod verify required with smtp but missing host -> fail-fast",
			cfg:     Config{Enabled: true, EmailVerifyRequired: true, DevLoginEnabled: false, EmailProvider: EmailProviderSMTP, SMTPFrom: "noreply@example.com"},
			wantErr: true,
		},
		{
			name:    "prod verify required with smtp but missing from and username -> fail-fast",
			cfg:     Config{Enabled: true, EmailVerifyRequired: true, DevLoginEnabled: false, EmailProvider: EmailProviderSMTP, SMTPHost: "smtp.example.com"},
			wantErr: true,
		},
		{
			name:    "prod verify required with complete smtp config",
			cfg:     Config{Enabled: true, EmailVerifyRequired: true, DevLoginEnabled: false, EmailProvider: EmailProviderSMTP, SMTPHost: "smtp.example.com", SMTPFrom: "noreply@example.com"},
			wantErr: false,
		},
		{
			name:    "prod verify required with inferred smtp via host and username",
			cfg:     Config{Enabled: true, EmailVerifyRequired: true, DevLoginEnabled: false, SMTPHost: "smtp.example.com", SMTPUsername: "bot@example.com"},
			wantErr: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateRuntimeConfig(tc.cfg)
			if tc.wantErr && err == nil {
				t.Fatalf("expected error for %+v, got nil", tc.cfg)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected error for %+v: %v", tc.cfg, err)
			}
		})
	}
}

func TestWeChatCallbackPreservesQueryAndRedirectsAllErrors(t *testing.T) {
	db := openTestDB(t)
	mockWX := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/sns/oauth2/access_token":
			if r.URL.Query().Get("code") == "banned_code" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"access_token": "tok_ban",
					"openid":       "web_open_ban",
					"unionid":      "union_ban",
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "tok_ok",
				"openid":       "web_open_q",
				"unionid":      "union_q",
			})
		case "/sns/userinfo":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"openid":   r.URL.Query().Get("openid"),
				"unionid":  "union_q",
				"nickname": "QueryUser",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockWX.Close()

	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	cfg := Config{
		Enabled:            true,
		SessionSecret:      "wx-q-secret",
		PublicBaseURL:      "https://dotamoment.cn",
		WeChatWebAppID:     "wx_web_app",
		WeChatWebAppSecret: "wx_web_sec",
		WeChatWebRedirect:  "https://dotamoment.cn/api/auth/wechat/callback",
	}
	store, err := NewStore(db, cfg)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	wc := NewWeChatClient(cfg)
	wc.APIBaseURL = mockWX.URL
	wc.HTTPClient = mockWX.Client()

	h := NewHandlers(store, cfg, HandlerDeps{WeChat: wc})
	h.SetClock(func() time.Time { return now })
	mux := http.NewServeMux()
	h.Register(mux)

	state, err := SignOAuthState("/studio?tab=highlights&from=nav", []byte(cfg.SessionSecret), now, 10*time.Minute)
	if err != nil {
		t.Fatalf("SignOAuthState: %v", err)
	}

	// 1. Missing code -> 302 back to /studio keeping existing query + auth_error=BAD_REQUEST
	noCodeRec := httptest.NewRecorder()
	mux.ServeHTTP(noCodeRec, httptest.NewRequest(http.MethodGet, "/api/auth/wechat/callback?state="+url.QueryEscape(state), nil))
	if noCodeRec.Code != http.StatusFound {
		t.Fatalf("expected 302 for missing code, got %d", noCodeRec.Code)
	}
	noCodeLoc, err := url.Parse(noCodeRec.Header().Get("Location"))
	if err != nil || noCodeLoc.Path != "/studio" ||
		noCodeLoc.Query().Get("tab") != "highlights" ||
		noCodeLoc.Query().Get("from") != "nav" ||
		noCodeLoc.Query().Get("auth_error") != "BAD_REQUEST" ||
		noCodeLoc.Query().Get("auth_msg") == "" {
		t.Fatalf("unexpected redirect location on missing code: %q", noCodeRec.Header().Get("Location"))
	}

	// 2. Successful login -> 302 back to /studio keeping existing query + auth_ok=wechat_login
	okRec := httptest.NewRecorder()
	mux.ServeHTTP(okRec, httptest.NewRequest(http.MethodGet, "/api/auth/wechat/callback?code=ok_code&state="+url.QueryEscape(state), nil))
	if okRec.Code != http.StatusFound {
		t.Fatalf("expected 302 for ok login, got %d", okRec.Code)
	}
	okLoc, err := url.Parse(okRec.Header().Get("Location"))
	if err != nil || okLoc.Path != "/studio" ||
		okLoc.Query().Get("tab") != "highlights" ||
		okLoc.Query().Get("from") != "nav" ||
		okLoc.Query().Get("auth_ok") != "wechat_login" {
		t.Fatalf("unexpected redirect location on ok login: %q", okRec.Header().Get("Location"))
	}

	// 3. Ban the created user -> subsequent WeChat callback redirects with auth_error=USER_BANNED and no session cookie
	bannedUser, _, err := store.UpsertWeChatWebUser("union_q", "web_open_q", "QueryUser", "")
	if err != nil {
		t.Fatalf("UpsertWeChatWebUser: %v", err)
	}
	if _, _, err := store.UpdateUserStatus(bannedUser.ID, StatusBanned); err != nil {
		t.Fatalf("ban user: %v", err)
	}
	banRec := httptest.NewRecorder()
	mux.ServeHTTP(banRec, httptest.NewRequest(http.MethodGet, "/api/auth/wechat/callback?code=ok_code&state="+url.QueryEscape(state), nil))
	if banRec.Code != http.StatusFound {
		t.Fatalf("expected 302 for banned wechat callback, got %d", banRec.Code)
	}
	banLoc, err := url.Parse(banRec.Header().Get("Location"))
	if err != nil || banLoc.Path != "/studio" || banLoc.Query().Get("auth_error") != AuthErrorUserBanned || banLoc.Query().Get("auth_msg") == "" {
		t.Fatalf("unexpected redirect location on banned user callback: %q", banRec.Header().Get("Location"))
	}
	for _, c := range banRec.Result().Cookies() {
		if c.Name == SessionCookieName && c.Value != "" {
			t.Fatalf("banned user callback must not issue dm_session cookie")
		}
	}
}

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

	// Tampered state rejected -> 400
	badCbRec := httptest.NewRecorder()
	mux.ServeHTTP(badCbRec, httptest.NewRequest(http.MethodGet, "/api/auth/wechat/callback?code=valid_web_code&state="+url.QueryEscape(qrResp.State+"tamper"), nil))
	if badCbRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for tampered state, got %d", badCbRec.Code)
	}

	// Expired state (>10 min) rejected -> 400
	h.SetClock(func() time.Time { return now.Add(11 * time.Minute) })
	expCbRec := httptest.NewRecorder()
	mux.ServeHTTP(expCbRec, httptest.NewRequest(http.MethodGet, "/api/auth/wechat/callback?code=valid_web_code&state="+url.QueryEscape(qrResp.State), nil))
	if expCbRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for expired state, got %d", expCbRec.Code)
	}

	// Valid callback within TTL -> 302 to sanitized "/" (not //evil.com!) + sets dm_session
	h.SetClock(func() time.Time { return now.Add(2 * time.Minute) })
	okCbRec := httptest.NewRecorder()
	mux.ServeHTTP(okCbRec, httptest.NewRequest(http.MethodGet, "/api/auth/wechat/callback?code=valid_web_code&state="+url.QueryEscape(qrResp.State), nil))
	if okCbRec.Code != http.StatusFound {
		t.Fatalf("expected 302 on callback, got %d body=%s", okCbRec.Code, okCbRec.Body.String())
	}
	if loc := okCbRec.Header().Get("Location"); loc != "/" {
		t.Fatalf("expected open-redirect neutralized to '/', got %q", loc)
	}

	// Valid return_to (/studio) preserved
	qrReq2 := httptest.NewRequest(http.MethodGet, "/api/auth/wechat/qr?return_to=/studio", nil)
	qrRec2 := httptest.NewRecorder()
	mux.ServeHTTP(qrRec2, qrReq2)
	var qrResp2 struct {
		State string `json:"state"`
	}
	_ = json.Unmarshal(qrRec2.Body.Bytes(), &qrResp2)
	cbRec2 := httptest.NewRecorder()
	mux.ServeHTTP(cbRec2, httptest.NewRequest(http.MethodGet, "/api/auth/wechat/callback?code=valid_web_code&state="+url.QueryEscape(qrResp2.State), nil))
	if cbRec2.Code != http.StatusFound || cbRec2.Header().Get("Location") != "/studio" {
		t.Fatalf("expected 302 to /studio, got %d loc=%q", cbRec2.Code, cbRec2.Header().Get("Location"))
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

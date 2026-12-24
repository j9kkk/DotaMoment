package watcher

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func openWatcherTestDB(t *testing.T) *sql.DB {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "watcher_test.db")
	db, err := sql.Open("sqlite", dbPath+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

type stubFetcher struct {
	mu      sync.Mutex
	bySteam map[int64][]RecentMatch
	errBy   map[int64]error
	calls   []int64
}

func (s *stubFetcher) RecentMatches(_ context.Context, steam32ID int64) ([]RecentMatch, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, steam32ID)
	if err, ok := s.errBy[steam32ID]; ok {
		return nil, err
	}
	src := s.bySteam[steam32ID]
	out := make([]RecentMatch, len(src))
	copy(out, src)
	return out, nil
}

func (s *stubFetcher) callList() []int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]int64, len(s.calls))
	copy(out, s.calls)
	return out
}

type stubEntitlement struct {
	mu   sync.Mutex
	subs map[string]bool
}

func (s *stubEntitlement) HasCreatorSubscription(userID string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.subs[userID], nil
}

type identityFunc func(*http.Request) CallerInfo

func (f identityFunc) Caller(r *http.Request) CallerInfo { return f(r) }

func TestEvaluateMatchAlert(t *testing.T) {
	tests := []struct {
		name     string
		match    RecentMatch
		minKills int
		wantOK   bool
		wantSub  string
	}{
		{
			name:     "replay expired strictly skipped even with 25 kills",
			match:    RecentMatch{MatchID: 1, Kills: 25, Deaths: 1, Assists: 15, Win: true, ReplayExpired: true},
			minKills: 10,
			wantOK:   false,
		},
		{
			name:     "high kills triggers alert",
			match:    RecentMatch{MatchID: 2, Kills: 12, Deaths: 5, Assists: 4, Win: false},
			minKills: 10,
			wantOK:   true,
			wantSub:  "单场 12 杀",
		},
		{
			name:     "high KDA win triggers alert when kills >= max(minKills-2, 8)",
			match:    RecentMatch{MatchID: 3, Kills: 8, Deaths: 1, Assists: 10, Win: true},
			minKills: 10,
			wantOK:   true,
			wantSub:  "超高 KDA 胜局 (8/1/10)",
		},
		{
			name:     "zero deaths uses denominator 1",
			match:    RecentMatch{MatchID: 4, Kills: 8, Deaths: 0, Assists: 4, Win: true},
			minKills: 10,
			wantOK:   true,
			wantSub:  "超高 KDA 胜局 (8/0/4)",
		},
		{
			name:     "high KDA loss does not trigger KDA rule",
			match:    RecentMatch{MatchID: 5, Kills: 8, Deaths: 1, Assists: 15, Win: false},
			minKills: 10,
			wantOK:   false,
		},
		{
			name:     "minKills clamps low value to 5",
			match:    RecentMatch{MatchID: 6, Kills: 5, Deaths: 4, Assists: 1, Win: false},
			minKills: 2,
			wantOK:   true,
			wantSub:  "单场 5 杀",
		},
		{
			name:     "minKills clamps high value to 30",
			match:    RecentMatch{MatchID: 7, Kills: 30, Deaths: 5, Assists: 2, Win: false},
			minKills: 50,
			wantOK:   true,
			wantSub:  "单场 30 杀",
		},
		{
			name:     "minKills 0 defaults to 10",
			match:    RecentMatch{MatchID: 8, Kills: 9, Deaths: 5, Assists: 2, Win: true},
			minKills: 0,
			wantOK:   false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ok, reason := EvaluateMatchAlert(tc.match, tc.minKills)
			if ok != tc.wantOK {
				t.Fatalf("EvaluateMatchAlert got ok=%v reason=%q, want ok=%v", ok, reason, tc.wantOK)
			}
			if tc.wantSub != "" && !strings.Contains(reason, tc.wantSub) {
				t.Fatalf("reason %q does not contain %q", reason, tc.wantSub)
			}
		})
	}
}

func TestFirstScanWatermarkProtectionAndIdempotency(t *testing.T) {
	db := openWatcherTestDB(t)
	store, err := NewStore(db)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	store.SetClock(func() time.Time { return now })

	if _, err := store.UpsertWatch("u_wm", 123456, true, 10, false); err != nil {
		t.Fatalf("UpsertWatch: %v", err)
	}

	// Build 20 historical high-kill matches; newest is 1 hour ago, older 19 should NOT flood alerts!
	matches := make([]RecentMatch, 0, 20)
	for i := 1; i <= 20; i++ {
		matches = append(matches, RecentMatch{
			MatchID:   int64(8000 + i),
			HeroCN:    "影魔",
			Win:       true,
			Kills:     18,
			Deaths:    2,
			Assists:   10,
			StartTime: now.Add(-time.Duration(21-i) * time.Hour).Unix(),
		})
	}

	fetcher := &stubFetcher{bySteam: map[int64][]RecentMatch{123456: matches}}
	w := New(store, fetcher, nil, Config{
		AuthEnabled: false,
		NowFunc:     func() time.Time { return now },
	})

	res1, err := w.CheckUser(context.Background(), "u_wm")
	if err != nil {
		t.Fatalf("CheckUser first scan: %v", err)
	}
	if res1.CheckedMatches != 20 || len(res1.NewAlerts) != 1 || res1.NewAlerts[0].MatchID != 8020 {
		t.Fatalf("expected first scan to alert only newest match 8020, got %+v", res1)
	}

	// Watermark advanced to 8020
	cfgAfter, err := store.GetWatch("u_wm")
	if err != nil || cfgAfter.LastSeenMatchID != 8020 {
		t.Fatalf("expected last_seen_match_id=8020, got %+v err=%v", cfgAfter, err)
	}

	// Idempotent duplicate InsertAlert does not error or duplicate
	dup, created, err := store.InsertAlert(WatchAlert{
		UserID:    "u_wm",
		MatchID:   8020,
		Steam32ID: 123456,
		HeroCN:    "影魔",
		Kills:     18,
		Reason:    "duplicate",
	})
	if err != nil || created || dup != nil {
		t.Fatalf("expected idempotent ignore on duplicate match_id, got dup=%+v created=%v err=%v", dup, created, err)
	}

	// Second scan with 2 newer matches (1 expired, 1 valid) -> only valid 8022 alerts
	fetcher.bySteam[123456] = append(matches,
		RecentMatch{MatchID: 8021, HeroCN: "斧王", Kills: 20, Deaths: 1, Assists: 5, Win: true, ReplayExpired: true, StartTime: now.Unix()},
		RecentMatch{MatchID: 8022, HeroCN: "祈求者", Kills: 15, Deaths: 3, Assists: 11, Win: true, StartTime: now.Unix()},
	)
	res2, err := w.CheckUser(context.Background(), "u_wm")
	if err != nil {
		t.Fatalf("CheckUser second scan: %v", err)
	}
	if len(res2.NewAlerts) != 1 || res2.NewAlerts[0].MatchID != 8022 {
		t.Fatalf("expected second scan to alert only match 8022, got %+v", res2)
	}

	// MarkRenderedByMatch transitions 8022 from unread -> rendered
	if err := store.MarkRenderedByMatch("u_wm", 8022); err != nil {
		t.Fatalf("MarkRenderedByMatch: %v", err)
	}
	unreadCnt, _ := store.CountUnread("u_wm")
	if unreadCnt != 1 {
		t.Fatalf("expected 1 unread alert remaining (8020), got %d", unreadCnt)
	}
	allAlerts, _ := store.ListAlerts("u_wm", "all", 10)
	foundRendered := false
	for _, a := range allAlerts {
		if a.MatchID == 8022 && a.Status == StatusRendered {
			foundRendered = true
		}
	}
	if !foundRendered {
		t.Fatalf("expected alert 8022 status=rendered, got %+v", allAlerts)
	}
}

func TestFirstScanSkipsMatchOlderThan24Hours(t *testing.T) {
	db := openWatcherTestDB(t)
	store, err := NewStore(db)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	_, _ = store.UpsertWatch("u_old", 654321, true, 10, false)

	fetcher := &stubFetcher{
		bySteam: map[int64][]RecentMatch{
			654321: {
				{MatchID: 9001, HeroCN: "影魔", Kills: 22, Deaths: 1, Assists: 8, Win: true, StartTime: now.Add(-30 * time.Hour).Unix()},
			},
		},
	}
	w := New(store, fetcher, nil, Config{NowFunc: func() time.Time { return now }})
	res, err := w.CheckUser(context.Background(), "u_old")
	if err != nil {
		t.Fatalf("CheckUser: %v", err)
	}
	if len(res.NewAlerts) != 0 {
		t.Fatalf("expected 0 alerts when newest match is >24h old on first scan, got %+v", res.NewAlerts)
	}
	cfg, _ := store.GetWatch("u_old")
	if cfg.LastSeenMatchID != 9001 {
		t.Fatalf("expected watermark advanced to 9001 even without alert, got %d", cfg.LastSeenMatchID)
	}
}

func TestWatchHandlersAuthSubscriptionCooldownAndLocalDefault(t *testing.T) {
	db := openWatcherTestDB(t)
	store, err := NewStore(db)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	store.SetClock(func() time.Time { return now })

	fetcher := &stubFetcher{
		bySteam: map[int64][]RecentMatch{
			111222: {
				{MatchID: 7001, HeroCN: "幻影刺客", Kills: 16, Deaths: 2, Assists: 7, Win: true, StartTime: now.Add(-15 * time.Minute).Unix()},
			},
		},
	}
	ent := &stubEntitlement{subs: map[string]bool{}}
	curCaller := CallerInfo{}
	cfg := Config{
		Enabled:             true,
		AuthEnabled:         true,
		ManualCheckCooldown: 60 * time.Second,
		NowFunc:             func() time.Time { return now },
	}
	w := New(store, fetcher, ent, cfg)
	h := NewHandlers(HandlerDeps{
		Store:       store,
		Watcher:     w,
		Identity:    identityFunc(func(*http.Request) CallerInfo { return curCaller }),
		Entitlement: ent,
		Config:      cfg,
	})
	mux := http.NewServeMux()
	h.Register(mux)

	// 1. Unauthenticated -> 401
	rec401 := httptest.NewRecorder()
	mux.ServeHTTP(rec401, httptest.NewRequest(http.MethodGet, "/api/me/watch", nil))
	if rec401.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 unauth GET /api/me/watch, got %d", rec401.Code)
	}

	// 2. Non-subscribed logged-in user (bound steam32): GET returns 200 eligible=false
	curCaller = CallerInfo{UserID: "u_free", Role: "user", Steam32ID: 111222, Authenticated: true}
	recGetFree := httptest.NewRecorder()
	mux.ServeHTTP(recGetFree, httptest.NewRequest(http.MethodGet, "/api/me/watch", nil))
	if recGetFree.Code != http.StatusOK {
		t.Fatalf("expected 200 GET /api/me/watch for free user, got %d", recGetFree.Code)
	}
	var getResp struct {
		Watch          *WatchConfig `json:"watch"`
		Eligible       bool         `json:"eligible"`
		UnreadCount    int          `json:"unread_count"`
		WatcherEnabled bool         `json:"watcher_enabled"`
	}
	_ = json.Unmarshal(recGetFree.Body.Bytes(), &getResp)
	if getResp.Eligible || getResp.Watch != nil || !getResp.WatcherEnabled {
		t.Fatalf("unexpected GET /api/me/watch for free user: %+v", getResp)
	}

	// 3. Non-subscribed user enabling watch -> 403 SUBSCRIPTION_REQUIRED
	recPut403 := httptest.NewRecorder()
	mux.ServeHTTP(recPut403, httptest.NewRequest(
		http.MethodPut,
		"/api/me/watch",
		strings.NewReader(`{"steam32_id":111222,"enabled":true,"min_kills":10}`),
	))
	if recPut403.Code != http.StatusForbidden {
		t.Fatalf("expected 403 SUBSCRIPTION_REQUIRED enabling watch, got %d body=%s", recPut403.Code, recPut403.Body.String())
	}
	var errResp apiError
	_ = json.Unmarshal(recPut403.Body.Bytes(), &errResp)
	if errResp.Code != CodeSubscriptionRequired {
		t.Fatalf("expected code=%s, got %q", CodeSubscriptionRequired, errResp.Code)
	}

	// 4. Non-subscribed user disabling watch -> 200 OK allowed
	recPutDisable := httptest.NewRecorder()
	mux.ServeHTTP(recPutDisable, httptest.NewRequest(
		http.MethodPut,
		"/api/me/watch",
		strings.NewReader(`{"steam32_id":111222,"enabled":false,"min_kills":12}`),
	))
	if recPutDisable.Code != http.StatusOK {
		t.Fatalf("expected 200 disabling watch without sub, got %d body=%s", recPutDisable.Code, recPutDisable.Body.String())
	}

	// 4.5. Subscribed user WITHOUT bound steam32_id enabling watch -> 400 STEAM_BIND_REQUIRED
	curCaller = CallerInfo{UserID: "u_pro", Role: "user", Steam32ID: 0, Authenticated: true}
	ent.subs["u_pro"] = true
	recNoSteam := httptest.NewRecorder()
	mux.ServeHTTP(recNoSteam, httptest.NewRequest(
		http.MethodPut,
		"/api/me/watch",
		strings.NewReader(`{"steam32_id":111222,"enabled":true,"min_kills":10}`),
	))
	if recNoSteam.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 STEAM_BIND_REQUIRED when steam32 unbound, got %d body=%s", recNoSteam.Code, recNoSteam.Body.String())
	}
	errResp = apiError{}
	_ = json.Unmarshal(recNoSteam.Body.Bytes(), &errResp)
	if errResp.Code != CodeSteamBindRequired {
		t.Fatalf("expected code=%s, got %q", CodeSteamBindRequired, errResp.Code)
	}

	// 5. Subscribed user (bound steam32) check-now before configuring watch -> 400 WATCH_NOT_CONFIGURED
	curCaller = CallerInfo{UserID: "u_pro", Role: "user", Steam32ID: 111222, Authenticated: true}
	recNoCfg := httptest.NewRecorder()
	mux.ServeHTTP(recNoCfg, httptest.NewRequest(http.MethodPost, "/api/me/watch/check-now", nil))
	if recNoCfg.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 WATCH_NOT_CONFIGURED, got %d body=%s", recNoCfg.Code, recNoCfg.Body.String())
	}
	errResp = apiError{}
	_ = json.Unmarshal(recNoCfg.Body.Bytes(), &errResp)
	if errResp.Code != CodeWatchNotConfigured {
		t.Fatalf("expected code=%s, got %q", CodeWatchNotConfigured, errResp.Code)
	}

	// 6. Subscribed user enables watch -> 200 OK
	recPutPro := httptest.NewRecorder()
	mux.ServeHTTP(recPutPro, httptest.NewRequest(
		http.MethodPut,
		"/api/me/watch",
		strings.NewReader(`{"steam32_id":111222,"enabled":true,"min_kills":10,"notify_wechat":true}`),
	))
	if recPutPro.Code != http.StatusOK {
		t.Fatalf("expected 200 enabling watch for sub, got %d body=%s", recPutPro.Code, recPutPro.Body.String())
	}

	// 7. First check-now -> 200 OK with 1 new alert
	recCheck1 := httptest.NewRecorder()
	mux.ServeHTTP(recCheck1, httptest.NewRequest(http.MethodPost, "/api/me/watch/check-now", nil))
	if recCheck1.Code != http.StatusOK {
		t.Fatalf("expected 200 check-now, got %d body=%s", recCheck1.Code, recCheck1.Body.String())
	}
	var checkResp struct {
		OK             bool         `json:"ok"`
		CheckedMatches int          `json:"checked_matches"`
		NewAlerts      []WatchAlert `json:"new_alerts"`
		UnreadCount    int          `json:"unread_count"`
	}
	_ = json.Unmarshal(recCheck1.Body.Bytes(), &checkResp)
	if !checkResp.OK || checkResp.CheckedMatches != 1 || len(checkResp.NewAlerts) != 1 || checkResp.UnreadCount != 1 {
		t.Fatalf("unexpected check-now resp: %+v", checkResp)
	}
	alertID := checkResp.NewAlerts[0].ID

	// 8. Immediate second check-now -> 429 RATE_LIMITED + Retry-After header
	now = now.Add(15 * time.Second)
	recCheck429 := httptest.NewRecorder()
	mux.ServeHTTP(recCheck429, httptest.NewRequest(http.MethodPost, "/api/me/watch/check-now", nil))
	if recCheck429.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 RATE_LIMITED within cooldown, got %d body=%s", recCheck429.Code, recCheck429.Body.String())
	}
	errResp = apiError{}
	_ = json.Unmarshal(recCheck429.Body.Bytes(), &errResp)
	retryAfter, _ := strconv.Atoi(recCheck429.Header().Get("Retry-After"))
	if errResp.Code != CodeRateLimited || retryAfter < 44 || retryAfter > 45 {
		t.Fatalf("expected RATE_LIMITED with Retry-After~45s, got code=%q retryAfter=%d", errResp.Code, retryAfter)
	}

	// 9. Cross-user dismiss -> 403 FORBIDDEN; owner dismiss -> 200 OK
	curCaller = CallerInfo{UserID: "u_free", Role: "user", Steam32ID: 111222, Authenticated: true}
	recDis403 := httptest.NewRecorder()
	mux.ServeHTTP(recDis403, httptest.NewRequest(http.MethodPost, "/api/me/watch/alerts/"+strconv.FormatInt(alertID, 10)+"/dismiss", nil))
	if recDis403.Code != http.StatusForbidden {
		t.Fatalf("expected 403 cross-user dismiss, got %d", recDis403.Code)
	}

	curCaller = CallerInfo{UserID: "u_pro", Role: "user", Steam32ID: 111222, Authenticated: true}
	recDis200 := httptest.NewRecorder()
	mux.ServeHTTP(recDis200, httptest.NewRequest(http.MethodPost, "/api/me/watch/alerts/"+strconv.FormatInt(alertID, 10)+"/dismiss", nil))
	if recDis200.Code != http.StatusOK {
		t.Fatalf("expected 200 owner dismiss, got %d body=%s", recDis200.Code, recDis200.Body.String())
	}

	recAlerts := httptest.NewRecorder()
	mux.ServeHTTP(recAlerts, httptest.NewRequest(http.MethodGet, "/api/me/watch/alerts?status=unread&limit=20", nil))
	var alertsResp struct {
		Items       []WatchAlert `json:"items"`
		UnreadCount int          `json:"unread_count"`
	}
	_ = json.Unmarshal(recAlerts.Body.Bytes(), &alertsResp)
	if len(alertsResp.Items) != 0 || alertsResp.UnreadCount != 0 {
		t.Fatalf("expected 0 unread alerts after dismiss, got %+v", alertsResp)
	}

	// 10. AUTH_ENABLED=0 falls back to DefaultLocalOwnerID = "local_default" with eligible=true
	hOpen := NewHandlers(HandlerDeps{
		Store:   store,
		Watcher: w,
		Config:  Config{AuthEnabled: false, Enabled: true, ManualCheckCooldown: 0},
	})
	muxOpen := http.NewServeMux()
	hOpen.Register(muxOpen)
	recOpenPut := httptest.NewRecorder()
	muxOpen.ServeHTTP(recOpenPut, httptest.NewRequest(
		http.MethodPut,
		"/api/me/watch",
		strings.NewReader(`{"steam32_id":111222,"enabled":true,"min_kills":10}`),
	))
	if recOpenPut.Code != http.StatusOK {
		t.Fatalf("expected 200 PUT /api/me/watch under AUTH_ENABLED=0, got %d body=%s", recOpenPut.Code, recOpenPut.Body.String())
	}
	var openPutResp struct {
		Watch    WatchConfig `json:"watch"`
		Eligible bool        `json:"eligible"`
	}
	_ = json.Unmarshal(recOpenPut.Body.Bytes(), &openPutResp)
	if openPutResp.Watch.UserID != DefaultLocalOwnerID || !openPutResp.Eligible {
		t.Fatalf("expected local_default & eligible=true under AUTH_ENABLED=0, got %+v", openPutResp)
	}
}

func TestWatcherRunTickStaggerRateLimitCircuitBreakerExpiredSkipAndGracefulExit(t *testing.T) {
	db := openWatcherTestDB(t) // MaxOpenConns(1) strictly enforced!
	store, err := NewStore(db)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	store.SetClock(func() time.Time { return now })

	// Create 4 enabled watches:
	// u_1 (active sub) -> ok, inserts alert (proves ListDueWatches closed sql.Rows before CheckUser writes!)
	// u_2 (expired sub) -> skipped without deleting config
	// u_3 (active sub) -> hits ErrRateLimited -> aborts tick before u_4
	// u_4 (active sub) -> MUST NOT be called in this tick!
	_, _ = store.UpsertWatch("u_1", 1001, true, 10, false)
	_, _ = store.UpsertWatch("u_2", 1002, true, 10, false)
	_, _ = store.UpsertWatch("u_3", 1003, true, 10, false)
	_, _ = store.UpsertWatch("u_4", 1004, true, 10, false)

	fetcher := &stubFetcher{
		bySteam: map[int64][]RecentMatch{
			1001: {{MatchID: 5001, HeroCN: "影魔", Kills: 15, Deaths: 2, Assists: 9, Win: true, StartTime: now.Add(-10 * time.Minute).Unix()}},
			1004: {{MatchID: 5004, HeroCN: "斧王", Kills: 15, Deaths: 2, Assists: 9, Win: true, StartTime: now.Add(-10 * time.Minute).Unix()}},
		},
		errBy: map[int64]error{
			1003: ErrRateLimited,
		},
	}
	ent := &stubEntitlement{
		subs: map[string]bool{
			"u_1": true,
			"u_2": false, // expired!
			"u_3": true,
			"u_4": true,
		},
	}

	w := New(store, fetcher, ent, Config{
		Enabled:     true,
		AuthEnabled: true,
		Interval:    20 * time.Millisecond,
		Stagger:     5 * time.Millisecond,
		MaxPerTick:  20,
		NowFunc:     func() time.Time { return now },
	})

	w.RunTick(context.Background())

	calls := fetcher.callList()
	if len(calls) != 2 || calls[0] != 1001 || calls[1] != 1003 {
		t.Fatalf("expected calls [1001, 1003] (skip expired u_2, abort after 429 on u_3 before u_4), got %v", calls)
	}
	// u_1 alert persisted cleanly under MaxOpenConns(1)
	cnt1, _ := store.CountUnread("u_1")
	if cnt1 != 1 {
		t.Fatalf("expected 1 unread alert for u_1, got %d", cnt1)
	}
	// u_2 config preserved (not deleted)
	cfg2, _ := store.GetWatch("u_2")
	if cfg2 == nil || !cfg2.Enabled {
		t.Fatalf("expired user watch config must be preserved, got %+v", cfg2)
	}

	// Test Run(ctx) exits immediately when Enabled == false
	wDisabled := New(store, fetcher, ent, Config{Enabled: false})
	doneDisabled := make(chan struct{})
	go func() {
		wDisabled.Run(context.Background())
		close(doneDisabled)
	}()
	select {
	case <-doneDisabled:
	case <-time.After(time.Second):
		t.Fatal("disabled Watcher.Run did not return immediately")
	}

	// Test Run(ctx) exits promptly when ctx is cancelled
	ctx, cancel := context.WithCancel(context.Background())
	doneRun := make(chan struct{})
	go func() {
		w.Run(ctx)
		close(doneRun)
	}()
	time.Sleep(35 * time.Millisecond)
	cancel()
	select {
	case <-doneRun:
	case <-time.After(time.Second):
		t.Fatal("Watcher.Run did not exit promptly after context cancellation")
	}
}

func TestWatcherDisabledGuardAndStatusFields(t *testing.T) {
	db := openWatcherTestDB(t)
	store, err := NewStore(db)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	store.SetClock(func() time.Time { return now })

	fetcher := &stubFetcher{
		bySteam: map[int64][]RecentMatch{
			222333: {
				{MatchID: 8801, HeroCN: "影魔", Kills: 15, Deaths: 2, Assists: 8, Win: true, StartTime: now.Add(-10 * time.Minute).Unix()},
			},
		},
	}
	ent := &stubEntitlement{subs: map[string]bool{"u_pro": true}}
	caller := CallerInfo{UserID: "u_pro", Role: "user", Steam32ID: 222333, Authenticated: true}

	// 1. WATCHER_ENABLED=0 时：PUT enabled=true -> 503 WATCHER_DISABLED；PUT enabled=false -> 200 OK
	cfgOff := Config{Enabled: false, AuthEnabled: true, NowFunc: func() time.Time { return now }}
	wOff := New(store, fetcher, ent, cfgOff)
	hOff := NewHandlers(HandlerDeps{
		Store:       store,
		Watcher:     wOff,
		Identity:    identityFunc(func(*http.Request) CallerInfo { return caller }),
		Entitlement: ent,
		Config:      cfgOff,
	})
	muxOff := http.NewServeMux()
	hOff.Register(muxOff)

	recEnable := httptest.NewRecorder()
	muxOff.ServeHTTP(recEnable, httptest.NewRequest(
		http.MethodPut,
		"/api/me/watch",
		strings.NewReader(`{"steam32_id":222333,"enabled":true,"min_kills":10}`),
	))
	if recEnable.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 WATCHER_DISABLED when enabling under WATCHER_ENABLED=0, got %d body=%s", recEnable.Code, recEnable.Body.String())
	}
	var errResp apiError
	_ = json.Unmarshal(recEnable.Body.Bytes(), &errResp)
	if errResp.Code != CodeWatcherDisabled || errResp.Error != "当前服务未开启赛后自动监测，请联系管理员开启" {
		t.Fatalf("unexpected 503 body: %+v", errResp)
	}

	// 允许关闭（enabled: false）
	recDisable := httptest.NewRecorder()
	muxOff.ServeHTTP(recDisable, httptest.NewRequest(
		http.MethodPut,
		"/api/me/watch",
		strings.NewReader(`{"steam32_id":222333,"enabled":false,"min_kills":10}`),
	))
	if recDisable.Code != http.StatusOK {
		t.Fatalf("expected 200 disabling watch under WATCHER_ENABLED=0, got %d body=%s", recDisable.Code, recDisable.Body.String())
	}

	// GET /api/me/watch 暴露 watcher_enabled / last_checked_at / bound_steam32_id
	recGetOff := httptest.NewRecorder()
	muxOff.ServeHTTP(recGetOff, httptest.NewRequest(http.MethodGet, "/api/me/watch", nil))
	if recGetOff.Code != http.StatusOK {
		t.Fatalf("GET /api/me/watch status=%d", recGetOff.Code)
	}
	var rawOff map[string]any
	_ = json.Unmarshal(recGetOff.Body.Bytes(), &rawOff)
	if rawOff["watcher_enabled"] != false {
		t.Fatalf("expected watcher_enabled=false, got %v", rawOff["watcher_enabled"])
	}
	if _, hasLastChecked := rawOff["last_checked_at"]; !hasLastChecked {
		t.Fatalf("expected last_checked_at field in GET /api/me/watch: %+v", rawOff)
	}
	if int64(rawOff["bound_steam32_id"].(float64)) != 222333 {
		t.Fatalf("expected bound_steam32_id=222333, got %v", rawOff["bound_steam32_id"])
	}

	// 2. WATCHER_ENABLED=1 且完成一次检测后，GET /api/me/watch 返回非空 last_checked_at
	cfgOn := Config{Enabled: true, AuthEnabled: true, ManualCheckCooldown: 0, NowFunc: func() time.Time { return now }}
	wOn := New(store, fetcher, ent, cfgOn)
	hOn := NewHandlers(HandlerDeps{
		Store:       store,
		Watcher:     wOn,
		Identity:    identityFunc(func(*http.Request) CallerInfo { return caller }),
		Entitlement: ent,
		Config:      cfgOn,
	})
	muxOn := http.NewServeMux()
	hOn.Register(muxOn)

	recEnableOn := httptest.NewRecorder()
	muxOn.ServeHTTP(recEnableOn, httptest.NewRequest(
		http.MethodPut,
		"/api/me/watch",
		strings.NewReader(`{"steam32_id":222333,"enabled":true,"min_kills":10}`),
	))
	if recEnableOn.Code != http.StatusOK {
		t.Fatalf("expected 200 enabling watch under WATCHER_ENABLED=1, got %d body=%s", recEnableOn.Code, recEnableOn.Body.String())
	}
	recCheck := httptest.NewRecorder()
	muxOn.ServeHTTP(recCheck, httptest.NewRequest(http.MethodPost, "/api/me/watch/check-now", nil))
	if recCheck.Code != http.StatusOK {
		t.Fatalf("check-now failed: %d body=%s", recCheck.Code, recCheck.Body.String())
	}

	recGetOn := httptest.NewRecorder()
	muxOn.ServeHTTP(recGetOn, httptest.NewRequest(http.MethodGet, "/api/me/watch", nil))
	var getOn struct {
		WatcherEnabled bool       `json:"watcher_enabled"`
		LastCheckedAt  *time.Time `json:"last_checked_at"`
		BoundSteam32ID int64      `json:"bound_steam32_id"`
	}
	_ = json.Unmarshal(recGetOn.Body.Bytes(), &getOn)
	if !getOn.WatcherEnabled || getOn.LastCheckedAt == nil || getOn.BoundSteam32ID != 222333 {
		t.Fatalf("unexpected GET /api/me/watch after check: %+v", getOn)
	}
}

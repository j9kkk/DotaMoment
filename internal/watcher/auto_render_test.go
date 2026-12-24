package watcher

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

type stubAutoRenderer struct {
	calls []AutoRenderRequest
}

func (s *stubAutoRenderer) EnqueueAutoRender(ctx context.Context, req AutoRenderRequest) (string, error) {
	s.calls = append(s.calls, req)
	return fmt.Sprintf("auto_job_%d", req.MatchID), nil
}

type stubAlertNotifier struct {
	events []AlertNotifyEvent
}

func (s *stubAlertNotifier) NotifyAlert(ctx context.Context, ev AlertNotifyEvent) error {
	s.events = append(s.events, ev)
	return nil
}

func TestWatcherAutoRenderAndDailyLimitAndAliasRoutes(t *testing.T) {
	db := openWatcherTestDB(t)
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	store, err := NewStore(db)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	store.SetClock(func() time.Time { return now })

	fetcher := &stubFetcher{
		bySteam: map[int64][]RecentMatch{
			123456: {
				{MatchID: 100, HeroCN: "影魔", Kills: 12, Deaths: 2, Assists: 8, Win: true, StartTime: now.Add(-2 * time.Hour).Unix()},
			},
		},
	}
	ent := &stubEntitlement{subs: map[string]bool{"u_sub": true}}
	cfg := Config{
		Enabled:             true,
		AuthEnabled:         true,
		ManualCheckCooldown: 0,
		NowFunc:             func() time.Time { return now },
	}
	w := New(store, fetcher, ent, cfg)
	autoRenderer := &stubAutoRenderer{}
	alertNotifier := &stubAlertNotifier{}
	w.SetAutoRenderer(autoRenderer)
	w.SetAlertNotifier(alertNotifier)

	idProv := identityFunc(func(*http.Request) CallerInfo {
		return CallerInfo{UserID: "u_sub", Role: "user", Steam32ID: 123456, Authenticated: true}
	})
	h := NewHandlers(HandlerDeps{
		Store:       store,
		Watcher:     w,
		Identity:    idProv,
		Entitlement: ent,
		Config:      cfg,
	})
	mux := http.NewServeMux()
	h.Register(mux)

	// 1. PUT /api/creator/watch alias with auto_render, clamped limit (99 -> 5), email_notify
	putBody := `{"enabled":true,"min_kills":10,"notify_wechat":true,"auto_render":true,"auto_render_daily_limit":99,"email_notify":true}`
	recPut := httptest.NewRecorder()
	mux.ServeHTTP(recPut, httptest.NewRequest(http.MethodPut, "/api/creator/watch", bytes.NewBufferString(putBody)))
	if recPut.Code != http.StatusOK {
		t.Fatalf("PUT /api/creator/watch failed: %d %s", recPut.Code, recPut.Body.String())
	}
	var putResp struct {
		OK                bool        `json:"ok"`
		Watch             WatchConfig `json:"watch"`
		AutoRenderedToday int         `json:"auto_rendered_today"`
	}
	_ = json.Unmarshal(recPut.Body.Bytes(), &putResp)
	if !putResp.Watch.AutoRender || putResp.Watch.AutoRenderDailyLimit != 5 || !putResp.Watch.EmailNotify {
		t.Fatalf("unexpected watch config after PUT: %+v", putResp.Watch)
	}

	// Lower daily limit to 1 via canonical /api/me/watch
	putBody2 := `{"enabled":true,"min_kills":10,"notify_wechat":true,"auto_render":true,"auto_render_daily_limit":1,"email_notify":true}`
	recPut2 := httptest.NewRecorder()
	mux.ServeHTTP(recPut2, httptest.NewRequest(http.MethodPut, "/api/me/watch", bytes.NewBufferString(putBody2)))
	if recPut2.Code != http.StatusOK {
		t.Fatalf("PUT /api/me/watch failed: %d", recPut2.Code)
	}

	// 2. First check -> match 100 triggers alert + auto-render (1/1) + notifier
	res1, err := w.CheckUser(context.Background(), "u_sub")
	if err != nil {
		t.Fatalf("CheckUser 1: %v", err)
	}
	if len(res1.NewAlerts) != 1 || res1.NewAlerts[0].AutoJobID != "auto_job_100" || res1.NewAlerts[0].Status != StatusRendered {
		t.Fatalf("expected auto_job_100 rendered alert, got %+v", res1.NewAlerts)
	}
	if len(autoRenderer.calls) != 1 || len(alertNotifier.events) != 1 || alertNotifier.events[0].AutoJobID != "auto_job_100" {
		t.Fatalf("unexpected hook invocations: auto=%d notify=%+v", len(autoRenderer.calls), alertNotifier.events)
	}

	// 3. Second check with new high-kill match 101 -> daily limit (1) reached, alert created as unread WITHOUT auto-render!
	fetcher.bySteam[123456] = append(fetcher.bySteam[123456], RecentMatch{
		MatchID: 101, HeroCN: "蓝猫", Kills: 15, Deaths: 1, Assists: 10, Win: true, StartTime: now.Add(-30 * time.Minute).Unix(),
	})
	res2, err := w.CheckUser(context.Background(), "u_sub")
	if err != nil {
		t.Fatalf("CheckUser 2: %v", err)
	}
	if len(res2.NewAlerts) != 1 || res2.NewAlerts[0].AutoJobID != "" || res2.NewAlerts[0].Status != StatusUnread {
		t.Fatalf("expected match 101 to skip auto-render due to daily limit, got %+v", res2.NewAlerts)
	}
	if len(autoRenderer.calls) != 1 {
		t.Fatalf("expected autoRenderer still called once, got %d", len(autoRenderer.calls))
	}

	// 4. GET /api/me/watch returns auto_rendered_today == 1
	recGet := httptest.NewRecorder()
	mux.ServeHTTP(recGet, httptest.NewRequest(http.MethodGet, "/api/me/watch", nil))
	if recGet.Code != http.StatusOK {
		t.Fatalf("GET /api/me/watch failed: %d", recGet.Code)
	}
	var getResp struct {
		Watch             *WatchConfig `json:"watch"`
		AutoRenderedToday int          `json:"auto_rendered_today"`
	}
	_ = json.Unmarshal(recGet.Body.Bytes(), &getResp)
	if getResp.AutoRenderedToday != 1 || getResp.Watch == nil || getResp.Watch.AutoRenderedToday != 1 {
		t.Fatalf("expected auto_rendered_today=1, got %+v", getResp)
	}
}

package analytics

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestStageAGrowthEventsIngestAndFunnel(t *testing.T) {
	db := openTestDB(t)
	now := time.Date(2026, 12, 24, 14, 0, 0, 0, time.UTC)
	store, err := NewStore(db, Config{
		RetentionDays: 90,
		NowFunc:       func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	idProv := mockIdentityProvider{
		caller: CallerInfo{UserID: "u_admin", Role: "admin", Authenticated: true},
	}
	h := NewHandlers(store, idProv, true, false)
	h.nowFunc = func() time.Time { return now }
	mux := http.NewServeMux()
	h.Register(mux)

	payload := `{"events":[
		{"event_name":"showcase_open","source":"web"},
		{"event_name":"showcase_clone_click","source":"web","template_id":"cinema-combat-16x9"},
		{"event_name":"promo_redeem","source":"miniprogram"},
		{"event_name":"poster_download","source":"share"}
	]}`
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/analytics/events", bytes.NewBufferString(payload)))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("expected 202 for growth events, got %d %s", rec.Code, rec.Body.String())
	}

	recFunnel := httptest.NewRecorder()
	mux.ServeHTTP(recFunnel, httptest.NewRequest(http.MethodGet, "/api/admin/funnel?days=7", nil))
	if recFunnel.Code != http.StatusOK {
		t.Fatalf("expected 200 funnel, got %d %s", recFunnel.Code, recFunnel.Body.String())
	}
	var report FunnelReport
	if err := json.Unmarshal(recFunnel.Body.Bytes(), &report); err != nil {
		t.Fatalf("decode funnel: %v", err)
	}
	if report.Growth == nil ||
		report.Growth.ShowcaseOpens != 1 ||
		report.Growth.ShowcaseCloneClicks != 1 ||
		report.Growth.PromoRedeems != 1 ||
		report.Growth.PosterDownloads != 1 {
		t.Fatalf("unexpected growth summary: %+v", report.Growth)
	}
}

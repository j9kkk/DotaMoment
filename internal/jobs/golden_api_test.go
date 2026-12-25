package jobs

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/j9kkk/dotamoment/internal/auth"
	"github.com/j9kkk/dotamoment/internal/billing"
)

type apiGoldenSnapshot struct {
	Templates map[string]any            `json:"templates"`
	Plans     map[string]any            `json:"plans"`
	Estimates map[string]map[string]any `json:"estimates"`
}

func TestAPITemplatesAndBillingQuotesGolden(t *testing.T) {
	store := newTestStore(t)

	pricingCfg := billing.DefaultPricingConfig()
	bStore, err := billing.NewStore(store.DB(), pricingCfg)
	if err != nil {
		t.Fatalf("billing.NewStore: %v", err)
	}
	fixedNow := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	bStore.SetClock(func() time.Time { return fixedNow })
	policy := billing.NewPolicyEngine(pricingCfg)

	// Seed two deterministic users: one credits-only user and one active subscriber.
	if err := bStore.Grant("user_credits", 100, billing.LedgerKindTopup, billing.RefTypeOrder, "seed", "seed:credits", "seed"); err != nil {
		t.Fatalf("Grant credits: %v", err)
	}
	tx, err := store.DB().Begin()
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	if _, err := bStore.ActivateSubscriptionTx(tx, "user_sub", billing.PlanCodeCreatorMonthly, 30, 15, 0, "order_seed_sub"); err != nil {
		_ = tx.Rollback()
		t.Fatalf("ActivateSubscriptionTx: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit tx: %v", err)
	}

	templatesDir := filepath.Join("..", "..", "templates")
	srv := NewServer(store, nil)
	srv.TemplatesDir = templatesDir
	srv.PolicyEngine = policy
	srv.WirePolicyTemplates(policy)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/templates", srv.handleListTemplates)

	// Master-tape simulation: match 900001 has a master tape, 900002 does not.
	bHandlers := billing.NewHandlers(bStore, policy, billing.HandlerDeps{
		AuthEnabled: true,
		IdentityFromReq: func(r *http.Request) auth.Identity {
			switch r.Header.Get("X-Test-Actor") {
			case "credits":
				return auth.Identity{Authenticated: true, User: &auth.User{ID: "user_credits", Role: auth.RoleUser}}
			case "sub":
				return auth.Identity{Authenticated: true, User: &auth.User{ID: "user_sub", Role: auth.RoleUser}}
			default:
				return auth.Identity{Authenticated: false, GuestID: "guest_fixed"}
			}
		},
		HasMasterTape: func(matchID, steam32ID int64) bool {
			return matchID == 900001 && steam32ID == 1001
		},
		GetGuestQuota: func(r *http.Request, id auth.Identity) (auth.GuestQuotaStatus, error) {
			return auth.GuestQuotaStatus{Day: "2026-12-25", Used: 0, Limit: 1, Remaining: 1}, nil
		},
	})
	bHandlers.Register(mux)

	getJSON := func(path string) map[string]any {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status=%d body=%s", path, rec.Code, rec.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode %s: %v", path, err)
		}
		return out
	}

	postEstimate := func(actor string, body map[string]any) map[string]any {
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, "/api/billing/estimate", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		if actor != "" {
			req.Header.Set("X-Test-Actor", actor)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST /api/billing/estimate actor=%s body=%s status=%d resp=%s", actor, string(raw), rec.Code, rec.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode estimate: %v", err)
		}
		return out
	}

	tplsResp := getJSON("/api/templates")
	plansResp := getJSON("/api/billing/plans")

	templateIDs := []string{
		"cinema-combat-16x9",
		"combat-rush-9x16",
		"phonk-montage-9x16",
		"pro-cast-16x9",
		"vertical-hype-9x16",
	}
	estimates := make(map[string]map[string]any)
	for _, tid := range templateIDs {
		estimates["guest_cold_"+tid] = postEstimate("guest", map[string]any{
			"match_id": 900002, "steam32_id": 1001, "template_id": tid, "quality": "social",
		})
		estimates["credits_cold_"+tid] = postEstimate("credits", map[string]any{
			"match_id": 900002, "steam32_id": 1001, "template_id": tid, "quality": "social",
		})
		estimates["credits_reuse_"+tid] = postEstimate("credits", map[string]any{
			"match_id": 900001, "steam32_id": 1001, "template_id": tid, "quality": "social",
		})
		estimates["credits_high_nowm_"+tid] = postEstimate("credits", map[string]any{
			"match_id": 900002, "steam32_id": 1001, "template_id": tid, "quality": "high",
			"watermark": false, "custom_tag": "@Pro",
		})
		estimates["sub_cold_"+tid] = postEstimate("sub", map[string]any{
			"match_id": 900002, "steam32_id": 1001, "template_id": tid, "quality": "high",
			"watermark": false,
		})
	}

	snap := apiGoldenSnapshot{
		Templates: tplsResp,
		Plans:     plansResp,
		Estimates: estimates,
	}
	gotBytes, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	gotBytes = append(gotBytes, '\n')

	goldenPath := filepath.Join("..", "..", "testdata", "golden", "api_billing", "api_baseline.json")
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		if err := os.MkdirAll(filepath.Dir(goldenPath), 0o755); err != nil {
			t.Fatalf("mkdir golden: %v", err)
		}
		if err := os.WriteFile(goldenPath, gotBytes, 0o644); err != nil {
			t.Fatalf("write golden: %v", err)
		}
		return
	}

	wantBytes, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatalf("read golden %s (run UPDATE_GOLDEN=1 to generate): %v", goldenPath, err)
	}
	if string(gotBytes) != string(wantBytes) {
		t.Fatalf("API/billing golden mismatch (%s)\n--- want ---\n%s\n--- got ---\n%s",
			goldenPath, string(wantBytes), string(gotBytes))
	}
}

package payment

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

type growthStaticCallerProvider struct {
	caller CallerInfo
}

func (p *growthStaticCallerProvider) Caller(*http.Request) CallerInfo {
	return p.caller
}

type fakeAdminGrowthBackend struct {
	mockAdminBackend
	promos     []AdminPromoItem
	featureRes *AdminJobFeatureResult
	featureErr error
}

func (f *fakeAdminGrowthBackend) ListPromos(ctx context.Context, limit, offset int) ([]AdminPromoItem, int, error) {
	return f.promos, len(f.promos), nil
}

func (f *fakeAdminGrowthBackend) CreatePromos(ctx context.Context, req AdminCreatePromoRequest, operatorID string) ([]AdminPromoItem, error) {
	if req.Code == "DUP" {
		return nil, ErrPromoCodeConflict
	}
	cnt := req.Count
	if cnt <= 0 {
		cnt = 1
	}
	out := make([]AdminPromoItem, 0, cnt)
	for i := 0; i < cnt; i++ {
		code := req.Code
		if code == "" {
			code = "AUTO1234"
		}
		item := AdminPromoItem{
			ID:            "prm_1",
			Code:          code,
			RewardKind:    req.RewardKind,
			CreditsAmount: req.CreditsAmount,
			TrialDays:     req.TrialDays,
			TrialQuota:    req.TrialQuota,
			MaxUses:       req.MaxUses,
			PerUserLimit:  1,
			Status:        "active",
			ExpiresAt:     req.ExpiresAt,
			CreatedAt:     time.Now().UTC(),
			UpdatedAt:     time.Now().UTC(),
		}
		out = append(out, item)
		f.promos = append(f.promos, item)
	}
	return out, nil
}

func (f *fakeAdminGrowthBackend) UpdatePromo(ctx context.Context, id, status string, note *string, operatorID string) (*AdminPromoItem, error) {
	if id == "missing" {
		return nil, ErrPromoNotFound
	}
	item := &AdminPromoItem{ID: id, Code: "TEST", Status: status}
	if note != nil {
		item.Note = *note
	}
	return item, nil
}

func (f *fakeAdminGrowthBackend) FeatureJob(ctx context.Context, jobID string, isFeatured, isPublic *bool, operatorID, reason string) (*AdminJobFeatureResult, error) {
	if f.featureErr != nil {
		return nil, f.featureErr
	}
	pub := true
	feat := false
	if isPublic != nil {
		pub = *isPublic
	}
	if isFeatured != nil {
		feat = *isFeatured
	}
	return &AdminJobFeatureResult{OK: true, JobID: jobID, IsPublic: pub, IsFeatured: feat}, nil
}

func TestAdminPromosAndFeatureEndpoints(t *testing.T) {
	backend := &fakeAdminGrowthBackend{}
	idProv := &growthStaticCallerProvider{caller: CallerInfo{UserID: "u_admin", Role: RoleAdmin, Authenticated: true}}
	ah := NewAdminHandlers(backend, nil, idProv, true, false)
	mux := http.NewServeMux()
	ah.Register(mux)

	// Non-admin blocked
	idProv.caller = CallerInfo{UserID: "u_user", Role: RoleUser, Authenticated: true}
	rec403 := httptest.NewRecorder()
	mux.ServeHTTP(rec403, httptest.NewRequest(http.MethodGet, "/api/admin/promos", nil))
	if rec403.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin, got %d", rec403.Code)
	}

	// Switch to admin
	idProv.caller = CallerInfo{UserID: "u_admin", Role: RoleAdmin, Authenticated: true}

	// POST /api/admin/promos with YYYY-MM-DD expires_at -> 201
	body := `{"code":"SPRING26","reward_kind":"credits","credits_amount":50,"max_uses":10,"expires_at":"2026-12-31"}`
	recCreate := httptest.NewRecorder()
	mux.ServeHTTP(recCreate, httptest.NewRequest(http.MethodPost, "/api/admin/promos", bytes.NewBufferString(body)))
	if recCreate.Code != http.StatusCreated {
		t.Fatalf("expected 201 create promo, got %d %s", recCreate.Code, recCreate.Body.String())
	}
	var createResp struct {
		Items []AdminPromoItem `json:"items"`
	}
	_ = json.Unmarshal(recCreate.Body.Bytes(), &createResp)
	if len(createResp.Items) != 1 || createResp.Items[0].ExpiresAt == nil {
		t.Fatalf("unexpected create promo resp: %+v", createResp)
	}

	// GET /api/admin/promos -> 200
	recList := httptest.NewRecorder()
	mux.ServeHTTP(recList, httptest.NewRequest(http.MethodGet, "/api/admin/promos?limit=20&offset=0", nil))
	if recList.Code != http.StatusOK {
		t.Fatalf("expected 200 list promos, got %d", recList.Code)
	}

	// PATCH /api/admin/promos/{id} -> 200
	recPatch := httptest.NewRecorder()
	mux.ServeHTTP(recPatch, httptest.NewRequest(http.MethodPatch, "/api/admin/promos/prm_1", bytes.NewBufferString(`{"status":"disabled","note":"ended"}`)))
	if recPatch.Code != http.StatusOK {
		t.Fatalf("expected 200 patch promo, got %d %s", recPatch.Code, recPatch.Body.String())
	}

	// PATCH /api/admin/jobs/{id}/feature -> 400 when empty payload
	recBad := httptest.NewRecorder()
	mux.ServeHTTP(recBad, httptest.NewRequest(http.MethodPatch, "/api/admin/jobs/job1/feature", bytes.NewBufferString(`{}`)))
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 empty feature payload, got %d", recBad.Code)
	}

	// PATCH /api/admin/jobs/{id}/feature -> 200
	recFeat := httptest.NewRecorder()
	mux.ServeHTTP(recFeat, httptest.NewRequest(http.MethodPatch, "/api/admin/jobs/job1/feature", bytes.NewBufferString(`{"is_featured":true,"reason":"great rampage"}`)))
	if recFeat.Code != http.StatusOK {
		t.Fatalf("expected 200 feature job, got %d %s", recFeat.Code, recFeat.Body.String())
	}
	var featResp AdminJobFeatureResult
	_ = json.Unmarshal(recFeat.Body.Bytes(), &featResp)
	if !featResp.OK || !featResp.IsFeatured || !featResp.IsPublic {
		t.Fatalf("unexpected feature resp: %+v", featResp)
	}

	// Non-done job -> 409 JOB_NOT_DONE
	backend.featureErr = ErrJobNotDone
	recNotDone := httptest.NewRecorder()
	mux.ServeHTTP(recNotDone, httptest.NewRequest(http.MethodPatch, "/api/admin/jobs/job2/feature", bytes.NewBufferString(`{"is_featured":true}`)))
	if recNotDone.Code != http.StatusConflict {
		t.Fatalf("expected 409 JOB_NOT_DONE, got %d", recNotDone.Code)
	}
}

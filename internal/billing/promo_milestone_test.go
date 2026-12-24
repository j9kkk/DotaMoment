package billing

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/j9kkk/dotamoment/internal/auth"
)

func TestPromoLifecycleAndRedeemHTTP(t *testing.T) {
	db := openBillingTestDB(t)
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	store, err := NewStore(db, DefaultPricingConfig())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	store.SetClock(func() time.Time { return now })
	engine := NewPolicyEngine(DefaultPricingConfig())

	var analyticsRecorded int
	h := NewHandlers(store, engine, HandlerDeps{
		AuthEnabled: true,
		OnPromoRedeemed: func(r *http.Request, userID string, res *PromoRedeemResult) {
			analyticsRecorded++
		},
	})
	mux := http.NewServeMux()
	h.Register(mux)

	// 1. Batch create with prefix
	batch, err := store.CreatePromoCodes(CreatePromoInput{
		Prefix:        "dota",
		Count:         3,
		RewardKind:    PromoRewardCredits,
		CreditsAmount: 25,
		MaxUses:       2,
		PerUserLimit:  1,
		Campaign:      "launch",
	})
	if err != nil {
		t.Fatalf("CreatePromoCodes batch: %v", err)
	}
	if len(batch) != 3 {
		t.Fatalf("expected 3 promo codes, got %d", len(batch))
	}

	// 2. Explicit code credits promo + duplicate conflict
	expFuture := now.Add(24 * time.Hour)
	created, err := store.CreatePromoCodes(CreatePromoInput{
		Code:          "welcome50",
		RewardKind:    PromoRewardCredits,
		CreditsAmount: 50,
		MaxUses:       2,
		PerUserLimit:  1,
		ExpiresAt:     &expFuture,
		Note:          "welcome gift",
	})
	if err != nil || len(created) != 1 || created[0].Code != "WELCOME50" {
		t.Fatalf("CreatePromoCodes explicit failed: %+v err=%v", created, err)
	}
	if _, err := store.CreatePromoCodes(CreatePromoInput{
		Code:          "WELCOME50",
		RewardKind:    PromoRewardCredits,
		CreditsAmount: 10,
		MaxUses:       1,
	}); !errors.Is(err, ErrPromoCodeConflict) {
		t.Fatalf("expected ErrPromoCodeConflict, got %v", err)
	}

	// 3. Expired & disabled promos
	expPast := now.Add(-1 * time.Hour)
	_, err = store.CreatePromoCodes(CreatePromoInput{
		Code:          "OLD2025",
		RewardKind:    PromoRewardCredits,
		CreditsAmount: 10,
		MaxUses:       5,
		ExpiresAt:     &expPast,
	})
	if err != nil {
		t.Fatalf("create expired promo: %v", err)
	}
	disabledList, err := store.CreatePromoCodes(CreatePromoInput{
		Code:          "OFF2026",
		RewardKind:    PromoRewardCredits,
		CreditsAmount: 10,
		MaxUses:       5,
	})
	if err != nil {
		t.Fatalf("create disabled promo: %v", err)
	}
	noteOff := "paused"
	updated, err := store.UpdatePromoCode(disabledList[0].ID, PromoStatusDisabled, &noteOff)
	if err != nil || updated.Status != PromoStatusDisabled || updated.Note != "paused" {
		t.Fatalf("UpdatePromoCode failed: %+v err=%v", updated, err)
	}

	// 4. Trial sub promo
	_, err = store.CreatePromoCodes(CreatePromoInput{
		Code:       "TRIAL7D",
		RewardKind: PromoRewardTrialSub,
		TrialDays:  7,
		TrialQuota: 10,
		MaxUses:    5,
	})
	if err != nil {
		t.Fatalf("create trial promo: %v", err)
	}

	// Helper for HTTP redeem
	doRedeem := func(uid, code string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]string{"code": code})
		req := httptest.NewRequest(http.MethodPost, "/api/promo/redeem", bytes.NewReader(body))
		if uid != "" {
			req = req.WithContext(auth.WithIdentity(req.Context(), auth.Identity{
				Authenticated: true,
				User:          &auth.User{ID: uid, Role: auth.RoleUser},
			}))
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	// Unauthenticated -> 401
	if rec := doRedeem("", "WELCOME50"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", rec.Code)
	}
	// Not found -> 404 PROMO_NOT_FOUND
	if rec := doRedeem("u_1", "NOPE999"); rec.Code != http.StatusNotFound || !bytes.Contains(rec.Body.Bytes(), []byte("PROMO_NOT_FOUND")) {
		t.Fatalf("expected 404 PROMO_NOT_FOUND, got %d %s", rec.Code, rec.Body.String())
	}
	// Disabled -> 400 PROMO_DISABLED
	if rec := doRedeem("u_1", "OFF2026"); rec.Code != http.StatusBadRequest || !bytes.Contains(rec.Body.Bytes(), []byte("PROMO_DISABLED")) {
		t.Fatalf("expected 400 PROMO_DISABLED, got %d %s", rec.Code, rec.Body.String())
	}
	// Expired -> 400 PROMO_EXPIRED
	if rec := doRedeem("u_1", "OLD2025"); rec.Code != http.StatusBadRequest || !bytes.Contains(rec.Body.Bytes(), []byte("PROMO_EXPIRED")) {
		t.Fatalf("expected 400 PROMO_EXPIRED, got %d %s", rec.Code, rec.Body.String())
	}

	// Redeem credits (lowercase normalized) -> 200
	rec := doRedeem("u_1", "  welcome50 ")
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 redeem credits, got %d %s", rec.Code, rec.Body.String())
	}
	var res PromoRedeemResult
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode redeem resp: %v", err)
	}
	if !res.OK || res.Code != "WELCOME50" || res.RewardKind != PromoRewardCredits || res.CreditsGranted != 50 || res.Balance != 50 {
		t.Fatalf("unexpected redeem resp: %+v", res)
	}
	if analyticsRecorded != 1 {
		t.Fatalf("expected analyticsRecorded=1, got %d", analyticsRecorded)
	}

	// Same user repeats -> 409 PROMO_ALREADY_REDEEMED
	if rec := doRedeem("u_1", "WELCOME50"); rec.Code != http.StatusConflict || !bytes.Contains(rec.Body.Bytes(), []byte("PROMO_ALREADY_REDEEMED")) {
		t.Fatalf("expected 409 PROMO_ALREADY_REDEEMED, got %d %s", rec.Code, rec.Body.String())
	}

	// Second user redeems -> 200 (uses=2/2)
	if rec := doRedeem("u_2", "WELCOME50"); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for u_2, got %d %s", rec.Code, rec.Body.String())
	}
	// Third user -> 409 PROMO_EXHAUSTED
	if rec := doRedeem("u_3", "WELCOME50"); rec.Code != http.StatusConflict || !bytes.Contains(rec.Body.Bytes(), []byte("PROMO_EXHAUSTED")) {
		t.Fatalf("expected 409 PROMO_EXHAUSTED, got %d %s", rec.Code, rec.Body.String())
	}

	// Trial sub redeem for new user -> creates creator_trial
	recTrial := doRedeem("u_1", "trial7d")
	if recTrial.Code != http.StatusOK {
		t.Fatalf("expected 200 trial redeem, got %d %s", recTrial.Code, recTrial.Body.String())
	}
	var resTrial PromoRedeemResult
	_ = json.Unmarshal(recTrial.Body.Bytes(), &resTrial)
	if resTrial.RewardKind != PromoRewardTrialSub || resTrial.TrialDays != 7 || resTrial.TrialQuota != 10 || resTrial.Subscription == nil {
		t.Fatalf("unexpected trial resp: %+v", resTrial)
	}
	if resTrial.Subscription.PlanCode != PlanCodeCreatorTrial || resTrial.Subscription.QuotaRemaining != 10 {
		t.Fatalf("unexpected trial sub: %+v", resTrial.Subscription)
	}

	// Trial sub redeem for existing creator_monthly user -> extends expiry & adds quota without downgrading plan_code
	tx, err := db.Begin()
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	_, err = store.ActivateSubscriptionTx(tx, "u_paid", PlanCodeCreatorMonthly, 30, 60, 0, "ord_1")
	if err != nil {
		t.Fatalf("ActivateSubscriptionTx: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}
	recExt := doRedeem("u_paid", "TRIAL7D")
	if recExt.Code != http.StatusOK {
		t.Fatalf("expected 200 trial extend, got %d %s", recExt.Code, recExt.Body.String())
	}
	var resExt PromoRedeemResult
	_ = json.Unmarshal(recExt.Body.Bytes(), &resExt)
	if resExt.Subscription == nil || resExt.Subscription.PlanCode != PlanCodeCreatorMonthly || resExt.Subscription.MonthlyQuota != 70 {
		t.Fatalf("expected extended creator_monthly with 70 quota, got %+v", resExt.Subscription)
	}
	wantExp := now.Add(37 * 24 * time.Hour)
	if !resExt.Subscription.ExpiresAt.Equal(wantExp) {
		t.Fatalf("expected expires_at=%v, got %v", wantExp, resExt.Subscription.ExpiresAt)
	}

	// Concurrent race safety on single-use code
	_, err = store.CreatePromoCodes(CreatePromoInput{
		Code:          "ONEONLY",
		RewardKind:    PromoRewardCredits,
		CreditsAmount: 100,
		MaxUses:       1,
	})
	if err != nil {
		t.Fatalf("create ONEONLY: %v", err)
	}
	var wg sync.WaitGroup
	var okCount int
	var mu sync.Mutex
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			if _, rerr := store.RedeemPromo(fmt.Sprintf("u_race_%d", idx), "ONEONLY"); rerr == nil {
				mu.Lock()
				okCount++
				mu.Unlock()
			}
		}(i)
	}
	wg.Wait()
	if okCount != 1 {
		t.Fatalf("expected exactly 1 winner in concurrent redeem, got %d", okCount)
	}

	list, total, err := store.ListPromoCodes(20, 0)
	if err != nil || total < 7 || len(list) != total {
		t.Fatalf("ListPromoCodes unexpected: len=%d total=%d err=%v", len(list), total, err)
	}
}

func TestReferralMilestonesIdempotentGrant(t *testing.T) {
	db := openBillingTestDB(t)
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	store, err := NewStore(db, DefaultPricingConfig())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	store.SetClock(func() time.Time { return now })

	inviter := "u_inviter"

	// Before any referrals
	st0, err := store.GetReferralStats(inviter)
	if err != nil {
		t.Fatalf("GetReferralStats(0): %v", err)
	}
	if len(st0.Milestones) != 2 || st0.NextMilestone == nil || st0.NextMilestone.Key != ReferralMilestoneKey3 || st0.NextMilestone.Remaining != 3 {
		t.Fatalf("unexpected initial milestone stats: %+v", st0)
	}

	triggerInvitee := func(idx int) {
		invitee := fmt.Sprintf("u_invitee_%d", idx)
		if err := store.BindReferral(inviter, invitee); err != nil {
			t.Fatalf("BindReferral %d: %v", idx, err)
		}
		tx, err := db.Begin()
		if err != nil {
			t.Fatalf("begin tx: %v", err)
		}
		rewarded, err := store.TriggerReferralRewardTx(tx, invitee, fmt.Sprintf("job_%d", idx))
		if err != nil || !rewarded {
			t.Fatalf("TriggerReferralRewardTx %d: rewarded=%v err=%v", idx, rewarded, err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatalf("commit %d: %v", idx, err)
		}
	}

	// Trigger 3 referrals -> crosses milestone 3 (+30 bonus credits)
	for i := 1; i <= 3; i++ {
		triggerInvitee(i)
	}
	acc3, err := store.GetAccount(inviter)
	if err != nil {
		t.Fatalf("GetAccount(3): %v", err)
	}
	// 3 * 20 inviter credits + 30 milestone_3 credits = 90
	if acc3.Balance != 90 {
		t.Fatalf("expected inviter balance=90 at 3 referrals, got %d", acc3.Balance)
	}
	st3, err := store.GetReferralStats(inviter)
	if err != nil {
		t.Fatalf("GetReferralStats(3): %v", err)
	}
	if st3.RewardedCount != 3 || st3.TotalEarnedCredits != 90 || !st3.Milestones[0].Unlocked || st3.Milestones[1].Unlocked {
		t.Fatalf("unexpected milestone stats at 3: %+v", st3)
	}
	if st3.NextMilestone == nil || st3.NextMilestone.Key != ReferralMilestoneKey10 || st3.NextMilestone.Remaining != 7 {
		t.Fatalf("unexpected next milestone at 3: %+v", st3.NextMilestone)
	}

	// Trigger 4..10 -> crosses milestone 10 (7d trial sub + 10 quota)
	for i := 4; i <= 10; i++ {
		triggerInvitee(i)
	}
	acc10, err := store.GetAccount(inviter)
	if err != nil {
		t.Fatalf("GetAccount(10): %v", err)
	}
	// 10 * 20 + 30 = 230
	if acc10.Balance != 230 {
		t.Fatalf("expected inviter balance=230 at 10 referrals, got %d", acc10.Balance)
	}
	sub, err := store.GetActiveSubscription(inviter)
	if err != nil || sub == nil {
		t.Fatalf("expected active trial subscription at 10 referrals, got sub=%+v err=%v", sub, err)
	}
	if sub.PlanCode != PlanCodeCreatorTrial || sub.QuotaRemaining != 10 {
		t.Fatalf("unexpected milestone 10 sub: %+v", sub)
	}
	st10, err := store.GetReferralStats(inviter)
	if err != nil {
		t.Fatalf("GetReferralStats(10): %v", err)
	}
	if !st10.Milestones[0].Unlocked || !st10.Milestones[1].Unlocked || st10.NextMilestone != nil {
		t.Fatalf("expected all milestones unlocked and nil next_milestone: %+v", st10)
	}

	// 11th referral must NOT re-grant milestone 3 or 10
	triggerInvitee(11)
	acc11, _ := store.GetAccount(inviter)
	if acc11.Balance != 250 {
		t.Fatalf("expected balance=250 at 11 referrals (no double milestone), got %d", acc11.Balance)
	}
	sub11, _ := store.GetActiveSubscription(inviter)
	if sub11.MonthlyQuota != 10 {
		t.Fatalf("expected milestone 10 sub quota untouched (10), got %d", sub11.MonthlyQuota)
	}
}

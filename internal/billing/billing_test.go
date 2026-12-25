package billing

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/j9kkk/dotamoment/internal/auth"
)

func openBillingTestDB(t *testing.T) *sql.DB {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "billing_test.db")
	db, err := sql.Open("sqlite", dbPath+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func boolPtr(v bool) *bool { return &v }

func TestEvaluatePolicyMatrix(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	engine := NewPolicyEngine(DefaultPricingConfig())
	engine.SetTemplatePricingLookup(
		func(id string) (TemplatePricing, bool) {
			if id == "combat-rush-9x16" || id == "phonk-montage-9x16" {
				return TemplatePricing{IsPremium: true, ExtraCredits: 2}, true
			}
			return TemplatePricing{IsPremium: false, ExtraCredits: 0}, true
		},
		func() []string { return []string{"combat-rush-9x16", "phonk-montage-9x16"} },
	)
	engine.SetClock(func() time.Time { return now })

	guestID := auth.Identity{IsGuest: true, GuestID: "1122334455667788"}
	userID := auth.Identity{Authenticated: true, User: &auth.User{ID: "u_user1", Role: auth.RoleUser}}
	adminID := auth.Identity{Authenticated: true, User: &auth.User{ID: "u_admin1", Role: auth.RoleAdmin}}

	activeSub := &Subscription{
		ID:           "sub_1",
		UserID:       "u_user1",
		PlanCode:     PlanCodeCreatorMonthly,
		Status:       SubStatusActive,
		StartedAt:    now.Add(-5 * 24 * time.Hour),
		ExpiresAt:    now.Add(25 * 24 * time.Hour),
		MonthlyQuota: 60,
		UsedQuota:    10,
		QuotaResetAt: now.Add(25 * 24 * time.Hour),
	}
	exhaustedSub := &Subscription{
		ID:           "sub_2",
		UserID:       "u_user1",
		PlanCode:     PlanCodeCreatorMonthly,
		Status:       SubStatusActive,
		StartedAt:    now.Add(-5 * 24 * time.Hour),
		ExpiresAt:    now.Add(25 * 24 * time.Hour),
		MonthlyQuota: 60,
		UsedQuota:    60,
		QuotaResetAt: now.Add(25 * 24 * time.Hour),
	}
	quarterlyResetSub := &Subscription{
		ID:           "sub_q",
		UserID:       "u_user1",
		PlanCode:     PlanCodeCreatorQuarterly,
		Status:       SubStatusActive,
		StartedAt:    now.Add(-35 * 24 * time.Hour),
		ExpiresAt:    now.Add(55 * 24 * time.Hour),
		MonthlyQuota: 60,
		UsedQuota:    60,
		QuotaResetAt: now.Add(-5 * 24 * time.Hour), // past reset -> rolls over to 0 used!
	}

	tests := []struct {
		name            string
		in              PolicyInput
		wantAllowed     bool
		wantStatus      int
		wantDenial      string
		wantPlan        string
		wantMode        string
		wantPriority    int
		wantCost        int
		wantEffQuality  string
		wantEffWM       bool
		wantSubQuotaRem int
	}{
		{
			name: "open mode allows everything at zero cost",
			in: PolicyInput{
				AuthEnabled: false,
				Identity:    guestID,
				TemplateID:  "combat-rush-9x16",
				Quality:     "high",
				Watermark:   boolPtr(false),
				CustomTag:   "Pro",
				CustomClips: 2,
			},
			wantAllowed:    true,
			wantPlan:       PlanOpen,
			wantMode:       BillingModeNone,
			wantPriority:   0,
			wantCost:       0,
			wantEffQuality: "high",
			wantEffWM:      false,
		},
		{
			name: "guest standard allowed with normalized watermark true",
			in: PolicyInput{
				AuthEnabled: true,
				Identity:    guestID,
				GuestQuota:  auth.GuestQuotaStatus{Limit: 2, Remaining: 2},
				TemplateID:  "classic-16x9",
				Quality:     "",
				Watermark:   nil,
			},
			wantAllowed:    true,
			wantPlan:       PlanGuest,
			wantMode:       BillingModeGuestQuota,
			wantPriority:   0,
			wantCost:       0,
			wantEffQuality: "social",
			wantEffWM:      true,
		},
		{
			name: "guest forbidden high quality returns 403",
			in: PolicyInput{
				AuthEnabled: true,
				Identity:    guestID,
				GuestQuota:  auth.GuestQuotaStatus{Limit: 2, Remaining: 2},
				Quality:     "high",
			},
			wantAllowed:    false,
			wantStatus:     http.StatusForbidden,
			wantDenial:     DenialFeatureRequiresLogin,
			wantPlan:       PlanGuest,
			wantMode:       BillingModeGuestQuota,
			wantPriority:   0,
			wantCost:       0,
			wantEffQuality: "social",
			wantEffWM:      true,
		},
		{
			name: "guest forbidden no watermark returns 403",
			in: PolicyInput{
				AuthEnabled: true,
				Identity:    guestID,
				GuestQuota:  auth.GuestQuotaStatus{Limit: 2, Remaining: 2},
				Watermark:   boolPtr(false),
			},
			wantAllowed:    false,
			wantStatus:     http.StatusForbidden,
			wantDenial:     DenialFeatureRequiresLogin,
			wantPlan:       PlanGuest,
			wantMode:       BillingModeGuestQuota,
			wantPriority:   0,
			wantEffQuality: "social",
			wantEffWM:      true,
		},
		{
			name: "guest forbidden premium template returns 403",
			in: PolicyInput{
				AuthEnabled: true,
				Identity:    guestID,
				GuestQuota:  auth.GuestQuotaStatus{Limit: 2, Remaining: 2},
				TemplateID:  "combat-rush-9x16",
			},
			wantAllowed:    false,
			wantStatus:     http.StatusForbidden,
			wantDenial:     DenialFeatureRequiresLogin,
			wantPlan:       PlanGuest,
			wantMode:       BillingModeGuestQuota,
			wantEffQuality: "social",
			wantEffWM:      true,
		},
		{
			name: "guest forbidden custom tag and clips returns 403",
			in: PolicyInput{
				AuthEnabled: true,
				Identity:    guestID,
				GuestQuota:  auth.GuestQuotaStatus{Limit: 2, Remaining: 2},
				CustomTag:   "VIP",
				CustomClips: 1,
			},
			wantAllowed:    false,
			wantStatus:     http.StatusForbidden,
			wantDenial:     DenialFeatureRequiresLogin,
			wantPlan:       PlanGuest,
			wantMode:       BillingModeGuestQuota,
			wantEffQuality: "social",
			wantEffWM:      true,
		},
		{
			name: "guest quota exceeded returns 402 with normalized fields",
			in: PolicyInput{
				AuthEnabled: true,
				Identity:    guestID,
				GuestQuota:  auth.GuestQuotaStatus{Limit: 2, Used: 2, Remaining: 0},
				TemplateID:  "classic-16x9",
				Watermark:   nil,
			},
			wantAllowed:    false,
			wantStatus:     http.StatusPaymentRequired,
			wantDenial:     DenialGuestQuotaExceeded,
			wantPlan:       PlanGuest,
			wantMode:       BillingModeGuestQuota,
			wantPriority:   0,
			wantEffQuality: "social",
			wantEffWM:      true,
		},
		{
			name: "credits user base render default watermark true costs 10",
			in: PolicyInput{
				AuthEnabled: true,
				Identity:    userID,
				Balance:     20,
				TemplateID:  "classic-16x9",
				Quality:     "social",
				Watermark:   nil,
			},
			wantAllowed:    true,
			wantPlan:       PlanCredits,
			wantMode:       BillingModeCredits,
			wantPriority:   5,
			wantCost:       10,
			wantEffQuality: "social",
			wantEffWM:      true,
		},
		{
			name: "credits user master reuse + all addons costs 3+2+5+3+3+5=21",
			in: PolicyInput{
				AuthEnabled:   true,
				Identity:      userID,
				Balance:       30,
				TemplateID:    "combat-rush-9x16",
				Quality:       "high",
				Watermark:     boolPtr(false),
				CustomTag:     "主播",
				CustomClips:   2,
				HasMasterTape: true,
			},
			wantAllowed:    true,
			wantPlan:       PlanCredits,
			wantMode:       BillingModeCredits,
			wantPriority:   5,
			wantCost:       21,
			wantEffQuality: "high",
			wantEffWM:      false,
		},
		{
			name: "credits user insufficient balance returns 402 with normalized fields",
			in: PolicyInput{
				AuthEnabled: true,
				Identity:    userID,
				Balance:     5,
				TemplateID:  "classic-16x9",
				Watermark:   nil,
			},
			wantAllowed:    false,
			wantStatus:     http.StatusPaymentRequired,
			wantDenial:     DenialInsufficientCredits,
			wantPlan:       PlanCredits,
			wantMode:       BillingModeCredits,
			wantPriority:   5,
			wantCost:       10,
			wantEffQuality: "social",
			wantEffWM:      true,
		},
		{
			name: "active sub within quota costs 0 with priority 10 and default no watermark",
			in: PolicyInput{
				AuthEnabled:  true,
				Identity:     userID,
				Subscription: activeSub,
				Balance:      0,
				TemplateID:   "phonk-montage-9x16",
				Quality:      "high",
				Watermark:    nil,
				CustomTag:    "VIP",
				CustomClips:  3,
			},
			wantAllowed:     true,
			wantPlan:        PlanCreatorSub,
			wantMode:        BillingModeSubQuota,
			wantPriority:    10,
			wantCost:        0,
			wantEffQuality:  "high",
			wantEffWM:       false,
			wantSubQuotaRem: 50,
		},
		{
			name: "exhausted sub gets 50% ceil discount (base 10 + high 5 + noWM 3 = 18 -> 9)",
			in: PolicyInput{
				AuthEnabled:  true,
				Identity:     userID,
				Subscription: exhaustedSub,
				Balance:      10,
				Quality:      "high",
				Watermark:    nil, // subscriber default false -> +3
			},
			wantAllowed:     true,
			wantPlan:        PlanCreatorSub,
			wantMode:        BillingModeCredits,
			wantPriority:    10,
			wantCost:        9,
			wantEffQuality:  "high",
			wantEffWM:       false,
			wantSubQuotaRem: 0,
		},
		{
			name: "exhausted sub odd total rounds up (master 3 -> ceil(1.5)=2)",
			in: PolicyInput{
				AuthEnabled:   true,
				Identity:      userID,
				Subscription:  exhaustedSub,
				Balance:       1, // insufficient for 2
				Quality:       "social",
				Watermark:     boolPtr(true),
				HasMasterTape: true,
			},
			wantAllowed:     false,
			wantStatus:      http.StatusPaymentRequired,
			wantDenial:      DenialInsufficientCredits,
			wantPlan:        PlanCreatorSub,
			wantMode:        BillingModeCredits,
			wantPriority:    10,
			wantCost:        2,
			wantEffQuality:  "social",
			wantEffWM:       true,
			wantSubQuotaRem: 0,
		},
		{
			name: "quarterly sub past quota_reset_at rolls over to full 60 quota",
			in: PolicyInput{
				AuthEnabled:  true,
				Identity:     userID,
				Subscription: quarterlyResetSub,
				Balance:      0,
				Quality:      "high",
			},
			wantAllowed:     true,
			wantPlan:        PlanCreatorSub,
			wantMode:        BillingModeSubQuota,
			wantPriority:    10,
			wantCost:        0,
			wantEffQuality:  "high",
			wantEffWM:       false,
			wantSubQuotaRem: 60,
		},
		{
			name: "admin bypasses billing with priority 10 and default watermark false",
			in: PolicyInput{
				AuthEnabled: true,
				Identity:    adminID,
				Balance:     0,
				TemplateID:  "combat-rush-9x16",
				Quality:     "high",
				Watermark:   nil,
			},
			wantAllowed:    true,
			wantPlan:       PlanAdmin,
			wantMode:       BillingModeNone,
			wantPriority:   10,
			wantCost:       0,
			wantEffQuality: "high",
			wantEffWM:      false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := engine.EvaluatePolicy(tc.in)
			if got.Allowed != tc.wantAllowed ||
				got.HTTPStatus != tc.wantStatus ||
				got.DenialCode != tc.wantDenial ||
				got.PlanUsed != tc.wantPlan ||
				got.BillingMode != tc.wantMode ||
				got.Priority != tc.wantPriority ||
				got.CostCredits != tc.wantCost ||
				got.EffectiveQuality != tc.wantEffQuality ||
				got.EffectiveWatermark != tc.wantEffWM ||
				got.SubQuotaRemaining != tc.wantSubQuotaRem {
				t.Fatalf("EvaluatePolicy mismatch:\ngot  = %+v\nwant = allowed=%v status=%d denial=%q plan=%q mode=%q prio=%d cost=%d q=%q wm=%v subRem=%d",
					got, tc.wantAllowed, tc.wantStatus, tc.wantDenial, tc.wantPlan, tc.wantMode, tc.wantPriority, tc.wantCost, tc.wantEffQuality, tc.wantEffWM, tc.wantSubQuotaRem)
			}
			if tc.wantPlan == PlanAdmin && !got.UnlimitedCredits {
				t.Fatalf("expected UnlimitedCredits=true for PlanAdmin, got %+v", got)
			}
			if tc.wantPlan != PlanAdmin && got.UnlimitedCredits {
				t.Fatalf("expected UnlimitedCredits=false for non-admin plan %q, got %+v", tc.wantPlan, got)
			}
		})
	}
}

func TestLedgerConcurrentFreezeRace(t *testing.T) {
	db := openBillingTestDB(t)
	store, err := NewStore(db, DefaultPricingConfig())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	// User has exactly enough balance for 1 job (10 credits)
	if err := store.Grant("u_race", 10, LedgerKindTopup, RefTypeOrder, "ord_1", "order:topup:ord_1", "init"); err != nil {
		t.Fatalf("Grant: %v", err)
	}

	const goroutines = 10
	var succeeded atomic.Int32
	var insufficient atomic.Int32
	var otherErr atomic.Int32
	start := make(chan struct{})
	var wg sync.WaitGroup

	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			err := store.Freeze("u_race", 10, fmt.Sprintf("job_race_%d", idx))
			switch {
			case err == nil:
				succeeded.Add(1)
			case errors.Is(err, ErrInsufficientCredits):
				insufficient.Add(1)
			default:
				otherErr.Add(1)
				t.Errorf("unexpected error on goroutine %d: %v", idx, err)
			}
		}(i)
	}
	close(start)
	wg.Wait()

	if succeeded.Load() != 1 || insufficient.Load() != goroutines-1 || otherErr.Load() != 0 {
		t.Fatalf("expected 1 success & 9 insufficient, got ok=%d insuff=%d other=%d",
			succeeded.Load(), insufficient.Load(), otherErr.Load())
	}

	acc, err := store.GetAccount("u_race")
	if err != nil {
		t.Fatalf("GetAccount: %v", err)
	}
	if acc.Balance != 0 || acc.Frozen != 10 {
		t.Fatalf("expected balance=0 frozen=10, got %+v", acc)
	}
}

func TestLedgerFreezeSettleRefundDoubleGuards(t *testing.T) {
	db := openBillingTestDB(t)
	store, err := NewStore(db, DefaultPricingConfig())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	if err := store.GrantSignupBonus("u_ledger"); err != nil {
		t.Fatalf("GrantSignupBonus: %v", err)
	}
	// Idempotent signup bonus
	if err := store.GrantSignupBonus("u_ledger"); err != nil {
		t.Fatalf("GrantSignupBonus replay: %v", err)
	}
	acc, _ := store.GetAccount("u_ledger")
	if acc.Balance != 20 {
		t.Fatalf("expected 20 after idempotent signup bonus, got %d", acc.Balance)
	}

	// Settle / Refund without freeze -> ErrFreezeNotFound
	if err := store.Settle("u_ledger", 10, "job_missing"); !errors.Is(err, ErrFreezeNotFound) {
		t.Fatalf("expected ErrFreezeNotFound on Settle, got %v", err)
	}
	if err := store.Refund("u_ledger", 10, "job_missing"); !errors.Is(err, ErrFreezeNotFound) {
		t.Fatalf("expected ErrFreezeNotFound on Refund, got %v", err)
	}

	// Path 1: Freeze -> Settle -> Settle (idempotent) -> Refund (ErrAlreadySettled)
	if err := store.Freeze("u_ledger", 10, "job_1"); err != nil {
		t.Fatalf("Freeze job_1: %v", err)
	}
	// Duplicate freeze is idempotent
	if err := store.Freeze("u_ledger", 10, "job_1"); err != nil {
		t.Fatalf("Freeze job_1 replay: %v", err)
	}
	if err := store.Settle("u_ledger", 10, "job_1"); err != nil {
		t.Fatalf("Settle job_1: %v", err)
	}
	if err := store.Settle("u_ledger", 10, "job_1"); err != nil {
		t.Fatalf("Settle job_1 replay must be idempotent, got %v", err)
	}
	if err := store.Refund("u_ledger", 10, "job_1"); !errors.Is(err, ErrAlreadySettled) {
		t.Fatalf("expected ErrAlreadySettled on Refund after Settle, got %v", err)
	}

	acc, _ = store.GetAccount("u_ledger")
	if acc.Balance != 10 || acc.Frozen != 0 || acc.TotalSpent != 10 {
		t.Fatalf("unexpected account after settle: %+v", acc)
	}

	// Path 2: Freeze -> Refund -> Refund (idempotent) -> Settle (ErrAlreadyRefunded)
	if err := store.Freeze("u_ledger", 10, "job_2"); err != nil {
		t.Fatalf("Freeze job_2: %v", err)
	}
	if err := store.Refund("u_ledger", 10, "job_2"); err != nil {
		t.Fatalf("Refund job_2: %v", err)
	}
	if err := store.Refund("u_ledger", 10, "job_2"); err != nil {
		t.Fatalf("Refund job_2 replay must be idempotent, got %v", err)
	}
	if err := store.Settle("u_ledger", 10, "job_2"); !errors.Is(err, ErrAlreadyRefunded) {
		t.Fatalf("expected ErrAlreadyRefunded on Settle after Refund, got %v", err)
	}

	acc, _ = store.GetAccount("u_ledger")
	if acc.Balance != 10 || acc.Frozen != 0 || acc.TotalSpent != 10 {
		t.Fatalf("unexpected account after refund: %+v", acc)
	}
}

func TestSubscriptionActivationRenewalBonusAndRollingReset(t *testing.T) {
	db := openBillingTestDB(t)
	store, err := NewStore(db, DefaultPricingConfig())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	store.SetClock(func() time.Time { return t0 })

	// 1. Purchase monthly (30d, 60 quota, 0 bonus)
	tx1, _ := db.Begin()
	sub1, err := store.ActivateSubscriptionTx(tx1, "u_sub", PlanCodeCreatorMonthly, 30, 60, 0, "DM_ORD_1")
	if err != nil {
		t.Fatalf("Activate monthly: %v", err)
	}
	_ = tx1.Commit()
	if !sub1.ExpiresAt.Equal(t0.Add(30*24*time.Hour)) || sub1.QuotaRemaining != 60 {
		t.Fatalf("unexpected sub1: %+v", sub1)
	}

	// 2. Renew with quarterly (90d stacked -> 120d total, +100 bonus credits)
	tx2, _ := db.Begin()
	sub2, err := store.ActivateSubscriptionTx(tx2, "u_sub", PlanCodeCreatorQuarterly, 90, 60, 100, "DM_ORD_2")
	if err != nil {
		t.Fatalf("Activate quarterly renewal: %v", err)
	}
	_ = tx2.Commit()
	wantExp := t0.Add(120 * 24 * time.Hour)
	if !sub2.ExpiresAt.Equal(wantExp) || sub2.ID != sub1.ID {
		t.Fatalf("expected stacked expiry %v on same sub id, got %+v", wantExp, sub2)
	}
	acc, _ := store.GetAccount("u_sub")
	if acc.Balance != 100 {
		t.Fatalf("expected 100 bonus credits, got %d", acc.Balance)
	}

	// Replay same quarterly order -> idempotent (no extra days, no double bonus!)
	tx2Dup, _ := db.Begin()
	sub2Dup, err := store.ActivateSubscriptionTx(tx2Dup, "u_sub", PlanCodeCreatorQuarterly, 90, 60, 100, "DM_ORD_2")
	if err != nil {
		t.Fatalf("Activate replay: %v", err)
	}
	_ = tx2Dup.Commit()
	if !sub2Dup.ExpiresAt.Equal(wantExp) {
		t.Fatalf("replay should not extend expiry: got %v want %v", sub2Dup.ExpiresAt, wantExp)
	}
	acc, _ = store.GetAccount("u_sub")
	if acc.Balance != 100 {
		t.Fatalf("replay should not double grant bonus credits, got %d", acc.Balance)
	}

	// 3. Consume 2 quotas, refund 1 -> used=1
	for i := 0; i < 2; i++ {
		txc, _ := db.Begin()
		if err := store.ConsumeSubQuotaTx(txc, sub2.ID); err != nil {
			t.Fatalf("ConsumeSubQuotaTx %d: %v", i, err)
		}
		_ = txc.Commit()
	}
	txr, _ := db.Begin()
	if err := store.RefundSubQuotaTx(txr, "u_sub"); err != nil {
		t.Fatalf("RefundSubQuotaTx: %v", err)
	}
	_ = txr.Commit()

	gotSub, _ := store.GetActiveSubscription("u_sub")
	if gotSub.UsedQuota != 1 || gotSub.QuotaRemaining != 59 {
		t.Fatalf("expected used=1 rem=59, got %+v", gotSub)
	}

	// 4. Advance clock by 31 days (past quota_reset_at at t0+30d)
	t31 := t0.Add(31 * 24 * time.Hour)
	store.SetClock(func() time.Time { return t31 })

	// Read view derives reset quota (used=0, rem=60, next reset=t0+60d)
	view31, err := store.GetActiveSubscription("u_sub")
	if err != nil {
		t.Fatalf("GetActiveSubscription t31: %v", err)
	}
	if view31.UsedQuota != 0 || view31.QuotaRemaining != 60 || !view31.QuotaResetAt.Equal(t0.Add(60*24*time.Hour)) {
		t.Fatalf("expected rolling reset view at t31, got %+v", view31)
	}

	// Write tx persists reset + consumes 1 -> used=1, next reset=t0+60d
	txc31, _ := db.Begin()
	if err := store.ConsumeSubQuotaTx(txc31, sub2.ID); err != nil {
		t.Fatalf("ConsumeSubQuotaTx t31: %v", err)
	}
	_ = txc31.Commit()

	after31, _ := store.GetActiveSubscription("u_sub")
	if after31.UsedQuota != 1 || after31.QuotaRemaining != 59 || !after31.QuotaResetAt.Equal(t0.Add(60*24*time.Hour)) {
		t.Fatalf("expected persisted rolling reset used=1 nextReset=t0+60d, got %+v", after31)
	}
}

func TestReferralRewardOnceOnFirstJob(t *testing.T) {
	db := openBillingTestDB(t)
	store, err := NewStore(db, DefaultPricingConfig())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	if err := store.BindReferral("u_inviter", "u_invitee"); err != nil {
		t.Fatalf("BindReferral: %v", err)
	}

	// First job done triggers inviter +20, invitee +10
	tx1, _ := db.Begin()
	rewarded1, err := store.TriggerReferralRewardTx(tx1, "u_invitee", "job_first")
	if err != nil {
		t.Fatalf("TriggerReferralRewardTx 1: %v", err)
	}
	_ = tx1.Commit()
	if !rewarded1 {
		t.Fatal("expected rewarded=true on first job")
	}

	inviterAcc, _ := store.GetAccount("u_inviter")
	inviteeAcc, _ := store.GetAccount("u_invitee")
	if inviterAcc.Balance != 20 || inviteeAcc.Balance != 10 {
		t.Fatalf("expected inviter=20 invitee=10, got %d / %d", inviterAcc.Balance, inviteeAcc.Balance)
	}

	// Second job done does NOT reward again
	tx2, _ := db.Begin()
	rewarded2, err := store.TriggerReferralRewardTx(tx2, "u_invitee", "job_second")
	if err != nil {
		t.Fatalf("TriggerReferralRewardTx 2: %v", err)
	}
	_ = tx2.Commit()
	if rewarded2 {
		t.Fatal("expected rewarded=false on second job")
	}
	inviterAcc, _ = store.GetAccount("u_inviter")
	inviteeAcc, _ = store.GetAccount("u_invitee")
	if inviterAcc.Balance != 20 || inviteeAcc.Balance != 10 {
		t.Fatalf("expected unchanged balances 20/10, got %d / %d", inviterAcc.Balance, inviteeAcc.Balance)
	}

	stats, err := store.GetReferralStats("u_inviter")
	if err != nil {
		t.Fatalf("GetReferralStats: %v", err)
	}
	if stats.InvitedCount != 1 || stats.RewardedCount != 1 || stats.TotalEarnedCredits != 20 {
		t.Fatalf("unexpected referral stats: %+v", stats)
	}
}

func TestAdminAdjustIdempotencyAndNegativeGuard(t *testing.T) {
	db := openBillingTestDB(t)
	store, err := NewStore(db, DefaultPricingConfig())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	// Positive adjust with explicit idempotency key
	res1, err := store.AdminAdjust("u_adj", 50, "补偿", "k-001", "u_admin")
	if err != nil {
		t.Fatalf("AdminAdjust +50: %v", err)
	}
	if res1.Balance != 50 || res1.LedgerID <= 0 {
		t.Fatalf("unexpected res1: %+v", res1)
	}

	// Replay with same key returns same result without double-crediting
	resReplay, err := store.AdminAdjust("u_adj", 50, "补偿", "k-001", "u_admin")
	if err != nil {
		t.Fatalf("AdminAdjust replay: %v", err)
	}
	if resReplay.Balance != 50 || resReplay.LedgerID != res1.LedgerID {
		t.Fatalf("expected idempotent replay ledger_id=%d bal=50, got %+v", res1.LedgerID, resReplay)
	}

	// Deduct 30 -> 20
	res2, err := store.AdminAdjust("u_adj", -30, "冲正", "k-002", "u_admin")
	if err != nil {
		t.Fatalf("AdminAdjust -30: %v", err)
	}
	if res2.Balance != 20 {
		t.Fatalf("expected balance=20, got %d", res2.Balance)
	}

	// Deduct 25 -> negative balance rejected
	if _, err := store.AdminAdjust("u_adj", -25, "超扣", "k-003", "u_admin"); !errors.Is(err, ErrNegativeBalance) {
		t.Fatalf("expected ErrNegativeBalance, got %v", err)
	}
}

func TestBillingHandlers(t *testing.T) {
	db := openBillingTestDB(t)
	pricing := DefaultPricingConfig()
	store, err := NewStore(db, pricing)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	engine := NewPolicyEngine(pricing)
	_ = store.GrantSignupBonus("u_http")

	user := &auth.User{ID: "u_http", Role: auth.RoleUser}
	h := NewHandlers(store, engine, HandlerDeps{
		AuthEnabled: true,
		HasMasterTape: func(matchID, steam32ID int64) bool {
			return matchID == 8888
		},
		GetGuestQuota: func(r *http.Request, id auth.Identity) (auth.GuestQuotaStatus, error) {
			return auth.GuestQuotaStatus{Day: "2026-12-19", Used: 0, Limit: 2, Remaining: 2}, nil
		},
	})
	mux := http.NewServeMux()
	h.Register(mux)

	// 1. GET /api/billing/plans (public)
	recPlans := httptest.NewRecorder()
	mux.ServeHTTP(recPlans, httptest.NewRequest(http.MethodGet, "/api/billing/plans", nil))
	if recPlans.Code != http.StatusOK {
		t.Fatalf("plans failed: %d", recPlans.Code)
	}
	var plansResp struct {
		Plans   []SKU          `json:"plans"`
		Pricing PricingSummary `json:"pricing"`
	}
	_ = json.Unmarshal(recPlans.Body.Bytes(), &plansResp)
	if len(plansResp.Plans) != 5 || plansResp.Pricing.BaseRenderCredits != 10 {
		t.Fatalf("unexpected plans response: count=%d pricing=%+v", len(plansResp.Plans), plansResp.Pricing)
	}

	// 2. GET /api/billing/balance unauth -> 401
	recBal0 := httptest.NewRecorder()
	mux.ServeHTTP(recBal0, httptest.NewRequest(http.MethodGet, "/api/billing/balance", nil))
	if recBal0.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 unauth balance, got %d", recBal0.Code)
	}

	// 3. GET /api/billing/balance auth -> 200
	reqBal := httptest.NewRequest(http.MethodGet, "/api/billing/balance", nil)
	reqBal = reqBal.WithContext(auth.WithIdentity(reqBal.Context(), auth.Identity{Authenticated: true, User: user}))
	recBal := httptest.NewRecorder()
	mux.ServeHTTP(recBal, reqBal)
	if recBal.Code != http.StatusOK {
		t.Fatalf("balance auth failed: %d", recBal.Code)
	}
	var balResp struct {
		UserID  string `json:"user_id"`
		Balance int    `json:"balance"`
	}
	_ = json.Unmarshal(recBal.Body.Bytes(), &balResp)
	if balResp.UserID != "u_http" || balResp.Balance != 20 {
		t.Fatalf("unexpected balance resp: %+v", balResp)
	}

	// 4. GET /api/billing/ledger auth -> 200 with signup_bonus entry
	reqLed := httptest.NewRequest(http.MethodGet, "/api/billing/ledger?limit=10&offset=0", nil)
	reqLed = reqLed.WithContext(auth.WithIdentity(reqLed.Context(), auth.Identity{Authenticated: true, User: user}))
	recLed := httptest.NewRecorder()
	mux.ServeHTTP(recLed, reqLed)
	if recLed.Code != http.StatusOK {
		t.Fatalf("ledger auth failed: %d", recLed.Code)
	}
	var ledResp struct {
		Items []LedgerEntry `json:"items"`
		Total int           `json:"total"`
	}
	_ = json.Unmarshal(recLed.Body.Bytes(), &ledResp)
	if ledResp.Total != 1 || len(ledResp.Items) != 1 || ledResp.Items[0].Kind != LedgerKindSignupBonus {
		t.Fatalf("unexpected ledger resp: %+v", ledResp)
	}

	// 5. POST /api/billing/estimate with master tape reuse
	reqEst := httptest.NewRequest(http.MethodPost, "/api/billing/estimate", strings.NewReader(`{"match_id":8888,"steam32_id":12345,"quality":"high","watermark":false}`))
	reqEst = reqEst.WithContext(auth.WithIdentity(reqEst.Context(), auth.Identity{Authenticated: true, User: user}))
	recEst := httptest.NewRecorder()
	mux.ServeHTTP(recEst, reqEst)
	if recEst.Code != http.StatusOK {
		t.Fatalf("estimate failed: %d %s", recEst.Code, recEst.Body.String())
	}
	var estResp PolicyDecision
	_ = json.Unmarshal(recEst.Body.Bytes(), &estResp)
	// master_reuse(3) + quality_high(5) + no_watermark(3) = 11 <= balance 20
	if !estResp.Allowed || !estResp.HasMasterTape || estResp.CostCredits != 11 || estResp.Priority != 5 {
		t.Fatalf("unexpected estimate resp: %+v", estResp)
	}
}

func TestEvaluatePolicyPreviewClipSource(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	engine := NewPolicyEngine(DefaultPricingConfig())
	engine.SetTemplatePricingLookup(
		func(id string) (TemplatePricing, bool) {
			if id == "combat-rush-9x16" || id == "phonk-montage-9x16" {
				return TemplatePricing{IsPremium: true, ExtraCredits: 2}, true
			}
			return TemplatePricing{IsPremium: false, ExtraCredits: 0}, true
		},
		func() []string { return []string{"combat-rush-9x16", "phonk-montage-9x16"} },
	)
	engine.SetClock(func() time.Time { return now })

	guestID := auth.Identity{IsGuest: true, GuestID: "guest_preview_01"}
	userID := auth.Identity{Authenticated: true, User: &auth.User{ID: "u_preview", Role: auth.RoleUser}}
	exhaustedSub := &Subscription{
		ID:           "sub_exh",
		UserID:       "u_preview",
		PlanCode:     PlanCodeCreatorMonthly,
		Status:       SubStatusActive,
		StartedAt:    now.Add(-5 * 24 * time.Hour),
		ExpiresAt:    now.Add(25 * 24 * time.Hour),
		MonthlyQuota: 60,
		UsedQuota:    60,
		QuotaResetAt: now.Add(25 * 24 * time.Hour),
	}

	// 1. Guest with preview clips -> allowed without FEATURE_REQUIRES_LOGIN
	decGuestPreview := engine.EvaluatePolicy(PolicyInput{
		AuthEnabled: true,
		Identity:    guestID,
		GuestQuota:  auth.GuestQuotaStatus{Limit: 2, Remaining: 1},
		TemplateID:  "classic-16x9",
		CustomClips: 3,
		ClipSource:  ClipSourcePreview,
	})
	if !decGuestPreview.Allowed || decGuestPreview.PlanUsed != PlanGuest || decGuestPreview.BillingMode != BillingModeGuestQuota {
		t.Fatalf("expected guest preview clips allowed, got %+v", decGuestPreview)
	}

	// 2. Guest with preview clips + high quality -> still denied 403 FEATURE_REQUIRES_LOGIN
	decGuestPreviewHigh := engine.EvaluatePolicy(PolicyInput{
		AuthEnabled: true,
		Identity:    guestID,
		GuestQuota:  auth.GuestQuotaStatus{Limit: 2, Remaining: 1},
		TemplateID:  "classic-16x9",
		Quality:     "high",
		CustomClips: 2,
		ClipSource:  ClipSourcePreview,
	})
	if decGuestPreviewHigh.Allowed || decGuestPreviewHigh.HTTPStatus != http.StatusForbidden || decGuestPreviewHigh.DenialCode != DenialFeatureRequiresLogin {
		t.Fatalf("expected guest preview+high denied 403, got %+v", decGuestPreviewHigh)
	}

	// 3. Guest with empty or "custom" ClipSource -> still denied 403 FEATURE_REQUIRES_LOGIN (Phase 2 regression guard)
	for _, src := range []string{"", ClipSourceCustom} {
		dec := engine.EvaluatePolicy(PolicyInput{
			AuthEnabled: true,
			Identity:    guestID,
			GuestQuota:  auth.GuestQuotaStatus{Limit: 2, Remaining: 2},
			TemplateID:  "classic-16x9",
			CustomClips: 2,
			ClipSource:  src,
		})
		if dec.Allowed || dec.HTTPStatus != http.StatusForbidden || dec.DenialCode != DenialFeatureRequiresLogin {
			t.Fatalf("src=%q: expected guest denied 403 FEATURE_REQUIRES_LOGIN, got %+v", src, dec)
		}
	}

	// 4. Credits user with preview clips -> waives +5 custom_clips surcharge (base 10 only)
	decUserPreview := engine.EvaluatePolicy(PolicyInput{
		AuthEnabled: true,
		Identity:    userID,
		Balance:     20,
		TemplateID:  "classic-16x9",
		CustomClips: 4,
		ClipSource:  ClipSourcePreview,
	})
	if !decUserPreview.Allowed || decUserPreview.CostCredits != 10 {
		t.Fatalf("expected credits user preview cost=10, got %+v", decUserPreview)
	}
	for _, item := range decUserPreview.Breakdown {
		if item.Code == "custom_clips" {
			t.Fatalf("preview clips must not add custom_clips breakdown item: %+v", decUserPreview.Breakdown)
		}
	}

	// 5. Credits user with "" or "custom" -> charges +5 custom_clips surcharge (base 10 + 5 = 15)
	for _, src := range []string{"", ClipSourceCustom} {
		dec := engine.EvaluatePolicy(PolicyInput{
			AuthEnabled: true,
			Identity:    userID,
			Balance:     20,
			TemplateID:  "classic-16x9",
			CustomClips: 4,
			ClipSource:  src,
		})
		if !dec.Allowed || dec.CostCredits != 15 {
			t.Fatalf("src=%q: expected credits user custom clips cost=15, got %+v", src, dec)
		}
	}

	// 6. Exhausted sub with preview clips -> waives +5 surcharge before 50% ceil discount (base 10 + noWM 3 = 13 -> ceil(6.5) = 7)
	decSubPreview := engine.EvaluatePolicy(PolicyInput{
		AuthEnabled:  true,
		Identity:     userID,
		Subscription: exhaustedSub,
		Balance:      20,
		TemplateID:   "classic-16x9",
		CustomClips:  3,
		ClipSource:   ClipSourcePreview,
	})
	if !decSubPreview.Allowed || decSubPreview.CostCredits != 7 {
		t.Fatalf("expected exhausted sub preview cost=7, got %+v", decSubPreview)
	}
}

func TestHandleEstimatePreviewAntiSpoof(t *testing.T) {
	db := openBillingTestDB(t)
	pricing := DefaultPricingConfig()
	store, err := NewStore(db, pricing)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	engine := NewPolicyEngine(pricing)
	_ = store.GrantSignupBonus("u_est_prev")
	user := &auth.User{ID: "u_est_prev", Role: auth.RoleUser}
	guest := auth.Identity{IsGuest: true, GuestID: "guest_est_01"}

	h := NewHandlers(store, engine, HandlerDeps{
		AuthEnabled: true,
		HasMatchPreview: func(matchID, steam32ID int64) bool {
			return matchID == 9001 && steam32ID == 12345
		},
		GetGuestQuota: func(r *http.Request, id auth.Identity) (auth.GuestQuotaStatus, error) {
			return auth.GuestQuotaStatus{Day: "2026-12-20", Used: 0, Limit: 2, Remaining: 2}, nil
		},
	})
	mux := http.NewServeMux()
	h.Register(mux)

	postEstimate := func(id auth.Identity, body string) PolicyDecision {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/billing/estimate", strings.NewReader(body))
		req = req.WithContext(auth.WithIdentity(req.Context(), id))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("estimate status=%d body=%s", rec.Code, rec.Body.String())
		}
		var dec PolicyDecision
		if err := json.Unmarshal(rec.Body.Bytes(), &dec); err != nil {
			t.Fatalf("unmarshal decision: %v", err)
		}
		return dec
	}

	// Cached preview match for logged-in user -> waives custom_clips (+0 -> cost 10)
	decCachedUser := postEstimate(
		auth.Identity{Authenticated: true, User: user},
		`{"match_id":9001,"steam32_id":12345,"template_id":"classic-16x9","custom_clips":[{"start_sec":10,"end_sec":20}],"clip_source":"preview"}`,
	)
	if !decCachedUser.Allowed || decCachedUser.CostCredits != 10 {
		t.Fatalf("expected cached preview cost=10, got %+v", decCachedUser)
	}

	// Uncached match spoofing clip_source:"preview" -> downgraded to custom (+5 -> cost 15)
	decUncachedUser := postEstimate(
		auth.Identity{Authenticated: true, User: user},
		`{"match_id":9999,"steam32_id":12345,"template_id":"classic-16x9","custom_clips":[{"start_sec":10,"end_sec":20}],"clip_source":"preview"}`,
	)
	if !decUncachedUser.Allowed || decUncachedUser.CostCredits != 15 {
		t.Fatalf("expected uncached spoofed preview downgraded to cost=15, got %+v", decUncachedUser)
	}

	// Missing match_id/steam32_id spoofing clip_source:"preview" for guest -> downgraded to custom -> denied FEATURE_REQUIRES_LOGIN
	decSpoofGuest := postEstimate(
		guest,
		`{"match_id":0,"steam32_id":12345,"template_id":"classic-16x9","custom_clips":[{"start_sec":10,"end_sec":20}],"clip_source":"preview"}`,
	)
	if decSpoofGuest.Allowed || decSpoofGuest.DenialCode != DenialFeatureRequiresLogin {
		t.Fatalf("expected spoofed preview guest denied FEATURE_REQUIRES_LOGIN, got %+v", decSpoofGuest)
	}

	// Cached preview match for guest -> allowed
	decCachedGuest := postEstimate(
		guest,
		`{"match_id":9001,"steam32_id":12345,"template_id":"classic-16x9","custom_clips":[{"start_sec":10,"end_sec":20}],"clip_source":"preview"}`,
	)
	if !decCachedGuest.Allowed || decCachedGuest.PlanUsed != PlanGuest {
		t.Fatalf("expected cached preview guest allowed, got %+v", decCachedGuest)
	}

	// Nil HasMatchPreview keeps standalone unit-test compatibility (passes preview through)
	hNil := NewHandlers(store, engine, HandlerDeps{AuthEnabled: true})
	muxNil := http.NewServeMux()
	hNil.Register(muxNil)
	reqNil := httptest.NewRequest(
		http.MethodPost,
		"/api/billing/estimate",
		strings.NewReader(`{"match_id":9999,"steam32_id":12345,"template_id":"classic-16x9","custom_clips":[{"start_sec":10,"end_sec":20}],"clip_source":"preview"}`),
	)
	reqNil = reqNil.WithContext(auth.WithIdentity(reqNil.Context(), auth.Identity{Authenticated: true, User: user}))
	recNil := httptest.NewRecorder()
	muxNil.ServeHTTP(recNil, reqNil)
	var decNil PolicyDecision
	_ = json.Unmarshal(recNil.Body.Bytes(), &decNil)
	if !decNil.Allowed || decNil.CostCredits != 10 {
		t.Fatalf("expected nil HasMatchPreview to honor preview cost=10, got %+v", decNil)
	}
}

func TestHandleEstimatePreviewDurationBoundaryConsistency(t *testing.T) {
	db := openBillingTestDB(t)
	pricing := DefaultPricingConfig()
	store, err := NewStore(db, pricing)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	engine := NewPolicyEngine(pricing)
	_ = store.GrantSignupBonus("u_est_dur")
	user := &auth.User{ID: "u_est_dur", Role: auth.RoleUser}
	guest := auth.Identity{IsGuest: true, GuestID: "guest_dur_01"}

	h := NewHandlers(store, engine, HandlerDeps{
		AuthEnabled: true,
		GetMatchPreview: func(matchID, steam32ID int64) (MatchPreviewMeta, bool) {
			if matchID == 9100 && steam32ID == 12345 {
				return MatchPreviewMeta{Valid: true, MatchDurationSec: 1500.0}, true
			}
			return MatchPreviewMeta{}, false
		},
		GetGuestQuota: func(r *http.Request, id auth.Identity) (auth.GuestQuotaStatus, error) {
			return auth.GuestQuotaStatus{Day: "2026-12-24", Used: 0, Limit: 2, Remaining: 2}, nil
		},
	})
	mux := http.NewServeMux()
	h.Register(mux)

	postEstimate := func(id auth.Identity, body string) PolicyDecision {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/billing/estimate", strings.NewReader(body))
		req = req.WithContext(auth.WithIdentity(req.Context(), id))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("estimate status=%d body=%s", rec.Code, rec.Body.String())
		}
		var dec PolicyDecision
		if err := json.Unmarshal(rec.Body.Bytes(), &dec); err != nil {
			t.Fatalf("unmarshal decision: %v", err)
		}
		return dec
	}

	// 1. EndSec == MatchDurationSec + 30.0 (1530.0) -> 仍在合法窗口内，保持 preview 豁免 +5
	decEdgeOK := postEstimate(
		auth.Identity{Authenticated: true, User: user},
		`{"match_id":9100,"steam32_id":12345,"template_id":"classic-16x9","custom_clips":[{"start_sec":1500,"end_sec":1530}],"clip_source":"preview"}`,
	)
	if !decEdgeOK.Allowed || decEdgeOK.CostCredits != 10 {
		t.Fatalf("expected boundary end_sec=1530 to stay preview cost=10, got %+v", decEdgeOK)
	}

	// 2. EndSec == 1530.1 (> MatchDurationSec + 30.0) -> 强制降级 custom (+5 -> cost 15)
	decExceedUser := postEstimate(
		auth.Identity{Authenticated: true, User: user},
		`{"match_id":9100,"steam32_id":12345,"template_id":"classic-16x9","custom_clips":[{"start_sec":1500,"end_sec":1530.1}],"clip_source":"preview"}`,
	)
	if !decExceedUser.Allowed || decExceedUser.CostCredits != 15 {
		t.Fatalf("expected end_sec=1530.1 (> duration+30) to downgrade to custom cost=15, got %+v", decExceedUser)
	}

	// 3. 访客伪造越界 end_sec -> 降级 custom -> 403 FEATURE_REQUIRES_LOGIN
	decExceedGuest := postEstimate(
		guest,
		`{"match_id":9100,"steam32_id":12345,"template_id":"classic-16x9","custom_clips":[{"start_sec":1500,"end_sec":1600}],"clip_source":"preview"}`,
	)
	if decExceedGuest.Allowed || decExceedGuest.DenialCode != DenialFeatureRequiresLogin {
		t.Fatalf("expected guest out-of-range preview denied FEATURE_REQUIRES_LOGIN, got %+v", decExceedGuest)
	}

	// 4. 非法时间段（start_sec >= end_sec）-> 降级 custom (+5 -> cost 15)
	decInvalidRange := postEstimate(
		auth.Identity{Authenticated: true, User: user},
		`{"match_id":9100,"steam32_id":12345,"template_id":"classic-16x9","custom_clips":[{"start_sec":100,"end_sec":100}],"clip_source":"preview"}`,
	)
	if !decInvalidRange.Allowed || decInvalidRange.CostCredits != 15 {
		t.Fatalf("expected invalid clip range to downgrade to custom cost=15, got %+v", decInvalidRange)
	}
}

func TestClawbackCreditsAndRevokeSubscriptionOnRefund(t *testing.T) {
	db := openBillingTestDB(t)
	store, err := NewStore(db, DefaultPricingConfig())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	t0 := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	store.SetClock(func() time.Time { return t0 })

	// 1. 满额扣回：余额 80，扣回 50 -> 剩余 30，写入 admin_refund 负向流水
	if err := store.Grant("u_ref", 80, LedgerKindTopup, RefTypeOrder, "ORD_1", "topup:ORD_1", "充值"); err != nil {
		t.Fatalf("Grant: %v", err)
	}
	tx1, _ := db.Begin()
	clawed1, err := store.ClawbackCreditsTx(tx1, "u_ref", 50, "ORD_1", "u_admin", "用户申诉退款")
	if err != nil {
		t.Fatalf("ClawbackCreditsTx full: %v", err)
	}
	if err := tx1.Commit(); err != nil {
		t.Fatalf("commit tx1: %v", err)
	}
	if clawed1 != 50 {
		t.Fatalf("clawed1=%d, want 50", clawed1)
	}
	acc, _ := store.GetAccount("u_ref")
	if acc.Balance != 30 {
		t.Fatalf("balance=%d, want 30", acc.Balance)
	}

	// 同单号重放幂等：不重复扣回
	tx1Dup, _ := db.Begin()
	clawedDup, err := store.ClawbackCreditsTx(tx1Dup, "u_ref", 50, "ORD_1", "u_admin", "重复退款")
	if err != nil {
		t.Fatalf("ClawbackCreditsTx replay: %v", err)
	}
	_ = tx1Dup.Commit()
	if clawedDup != 50 {
		t.Fatalf("clawedDup=%d, want 50", clawedDup)
	}
	acc, _ = store.GetAccount("u_ref")
	if acc.Balance != 30 {
		t.Fatalf("balance after replay=%d, want 30", acc.Balance)
	}

	// 2. 部分扣回（防负余额）：余额 30，申请扣回 150 -> 仅扣回 30，余额清零不为负
	tx2, _ := db.Begin()
	clawed2, err := store.ClawbackCreditsTx(tx2, "u_ref", 150, "ORD_2", "u_admin", "超额退款保护")
	if err != nil {
		t.Fatalf("ClawbackCreditsTx partial: %v", err)
	}
	if err := tx2.Commit(); err != nil {
		t.Fatalf("commit tx2: %v", err)
	}
	if clawed2 != 30 {
		t.Fatalf("clawed2=%d, want 30", clawed2)
	}
	acc, _ = store.GetAccount("u_ref")
	if acc.Balance != 0 {
		t.Fatalf("balance after partial clawback=%d, want 0", acc.Balance)
	}

	// 核对 credit_ledger 中记录了 kind="admin_refund" 的负向变动
	items, _, err := store.ListLedger("u_ref", 10, 0)
	if err != nil {
		t.Fatalf("ListLedger: %v", err)
	}
	refundEntries := 0
	for _, it := range items {
		if it.Kind == LedgerKindAdminRefund {
			refundEntries++
			if it.DeltaBalance >= 0 {
				t.Fatalf("expected negative delta_balance for admin_refund, got %+v", it)
			}
		}
	}
	if refundEntries != 2 {
		t.Fatalf("expected 2 admin_refund ledger entries, got %d (%+v)", refundEntries, items)
	}

	// 3. 订阅退款：叠加 60 天后退 30 天 -> 缩减至 30 天；再退 30 天 -> 置为 cancelled
	txSub1, _ := db.Begin()
	if _, err := store.ActivateSubscriptionTx(txSub1, "u_sub_ref", PlanCodeCreatorMonthly, 30, 60, 0, "ORD_SUB_1"); err != nil {
		t.Fatalf("Activate 1: %v", err)
	}
	if _, err := store.ActivateSubscriptionTx(txSub1, "u_sub_ref", PlanCodeCreatorMonthly, 30, 60, 0, "ORD_SUB_2"); err != nil {
		t.Fatalf("Activate 2: %v", err)
	}
	_ = txSub1.Commit()

	txRev1, _ := db.Begin()
	rev1, err := store.RevokeSubscriptionForOrderTx(txRev1, "u_sub_ref", 30, "ORD_SUB_2")
	if err != nil || !rev1 {
		t.Fatalf("Revoke stacked sub 30d: rev=%v err=%v", rev1, err)
	}
	_ = txRev1.Commit()

	subMid, err := store.GetActiveSubscription("u_sub_ref")
	if err != nil || subMid == nil || !subMid.ExpiresAt.Equal(t0.Add(30*24*time.Hour)) {
		t.Fatalf("expected remaining 30d active sub, got %+v err=%v", subMid, err)
	}

	txRev2, _ := db.Begin()
	rev2, err := store.RevokeSubscriptionForOrderTx(txRev2, "u_sub_ref", 30, "ORD_SUB_1")
	if err != nil || !rev2 {
		t.Fatalf("Revoke final sub 30d: rev=%v err=%v", rev2, err)
	}
	_ = txRev2.Commit()

	subAfter, err := store.GetActiveSubscription("u_sub_ref")
	if err != nil || subAfter != nil {
		t.Fatalf("expected nil active sub after cancellation, got %+v err=%v", subAfter, err)
	}
	var dbStatus string
	if err := db.QueryRow(`SELECT status FROM subscriptions WHERE user_id = ?`, "u_sub_ref").Scan(&dbStatus); err != nil {
		t.Fatalf("query sub status: %v", err)
	}
	if dbStatus != SubStatusCancelled {
		t.Fatalf("subscription db status=%q, want %q", dbStatus, SubStatusCancelled)
	}
}

func TestFreeAllTemplatesEmergencySwitchAndCatalogLookup(t *testing.T) {
	// 1. Catalog-driven template pricing overrides extra_credits per template.
	cfg := DefaultPricingConfig()
	eng := NewPolicyEngine(cfg)
	eng.SetTemplatePricingLookup(
		func(id string) (TemplatePricing, bool) {
			switch id {
			case "pro-vip-9x16":
				return TemplatePricing{IsPremium: true, ExtraCredits: 4}, true
			default:
				return TemplatePricing{IsPremium: false, ExtraCredits: 0}, true
			}
		},
		func() []string { return []string{"pro-vip-9x16"} },
	)
	if tp := eng.ResolveTemplatePricing("pro-vip-9x16"); !tp.IsPremium || tp.ExtraCredits != 4 {
		t.Fatalf("expected catalog premium extra=4, got %+v", tp)
	}
	if sum := eng.PricingSummary(); len(sum.PremiumTemplateIDs) != 1 || sum.PremiumTemplateIDs[0] != "pro-vip-9x16" {
		t.Fatalf("unexpected PricingSummary.PremiumTemplateIDs: %v", sum.PremiumTemplateIDs)
	}

	// 2. FREE_ALL_TEMPLATES=1 emergency switch makes every template free & clears premium list.
	t.Setenv("FREE_ALL_TEMPLATES", "1")
	freeCfg := PricingConfigFromEnv()
	if !freeCfg.FreeAllTemplates {
		t.Fatal("expected FreeAllTemplates=true when FREE_ALL_TEMPLATES=1")
	}
	freeEng := NewPolicyEngine(freeCfg)
	freeEng.SetTemplatePricingLookup(
		func(id string) (TemplatePricing, bool) {
			return TemplatePricing{IsPremium: true, ExtraCredits: 5}, true
		},
		func() []string { return []string{"pro-vip-9x16"} },
	)
	if tp := freeEng.ResolveTemplatePricing("pro-vip-9x16"); tp.IsPremium || tp.ExtraCredits != 0 {
		t.Fatalf("FREE_ALL_TEMPLATES=1 must force all templates to free, got %+v", tp)
	}
	if sum := freeEng.PricingSummary(); len(sum.PremiumTemplateIDs) != 0 {
		t.Fatalf("FREE_ALL_TEMPLATES=1 must clear PremiumTemplateIDs, got %v", sum.PremiumTemplateIDs)
	}
}

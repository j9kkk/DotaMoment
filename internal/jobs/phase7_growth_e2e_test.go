package jobs

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/j9kkk/dotamoment/internal/analytics"
	"github.com/j9kkk/dotamoment/internal/analyzer"
	"github.com/j9kkk/dotamoment/internal/auth"
	"github.com/j9kkk/dotamoment/internal/billing"
	"github.com/j9kkk/dotamoment/web"
)

func setupPhase7GrowthServer(t *testing.T) (*Server, *auth.Store, *billing.Store, *analytics.Store, http.Handler) {
	t.Helper()
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	authCfg := auth.Config{
		Enabled:       true,
		SessionSecret: "0123456789abcdef0123456789abcdef",
	}
	authStore, err := auth.NewStore(store.DB(), authCfg)
	if err != nil {
		t.Fatalf("auth.NewStore: %v", err)
	}
	billingStore, err := billing.NewStore(store.DB(), billing.DefaultPricingConfig())
	if err != nil {
		t.Fatalf("billing.NewStore: %v", err)
	}
	policyEngine := billing.NewPolicyEngine(billing.DefaultPricingConfig())
	analyticsStore, err := analytics.NewStore(store.DB(), analytics.Config{RetentionDays: 90})
	if err != nil {
		t.Fatalf("analytics.NewStore: %v", err)
	}

	store.SetLifecycleHooks(NewBillingLifecycleHooks(authStore, billingStore))

	srv := NewServer(store, web.SPAIndexHTML)
	srv.AuthEnabled = true
	srv.AuthStore = authStore
	srv.AuthMiddleware = auth.NewMiddleware(authStore, authCfg)
	srv.BillingStore = billingStore
	srv.PolicyEngine = policyEngine
	srv.AnalyticsStore = analyticsStore
	srv.AuthHandlers = auth.NewHandlers(authStore, authCfg, auth.HandlerDeps{
		ReferralStats: func(userID string) (*auth.ReferralStats, error) {
			st, err := billingStore.GetReferralStats(userID)
			if err != nil {
				return nil, err
			}
			ms := make([]auth.ReferralMilestone, 0, len(st.Milestones))
			for _, m := range st.Milestones {
				ms = append(ms, auth.ReferralMilestone{
					Key:         m.Key,
					TargetCount: m.TargetCount,
					RewardKind:  m.RewardKind,
					RewardValue: m.RewardValue,
					RewardLabel: m.RewardLabel,
					Unlocked:    m.Unlocked,
					UnlockedAt:  m.UnlockedAt,
				})
			}
			var next *auth.NextReferralMilestone
			if st.NextMilestone != nil {
				next = &auth.NextReferralMilestone{
					Key:         st.NextMilestone.Key,
					TargetCount: st.NextMilestone.TargetCount,
					Remaining:   st.NextMilestone.Remaining,
					RewardLabel: st.NextMilestone.RewardLabel,
				}
			}
			return &auth.ReferralStats{
				InvitedCount:       st.InvitedCount,
				RewardedCount:      st.RewardedCount,
				TotalEarnedCredits: st.TotalEarnedCredits,
				Milestones:         ms,
				NextMilestone:      next,
			}, nil
		},
	})
	srv.BillingHandlers = billing.NewHandlers(billingStore, policyEngine, billing.HandlerDeps{
		AuthEnabled: true,
		OnPromoRedeemed: func(r *http.Request, userID string, res *billing.PromoRedeemResult) {
			_ = analyticsStore.RecordServerEvent(analytics.Event{
				EventName: analytics.EventPromoRedeem,
				UserID:    userID,
				Source:    analytics.SourceWeb,
			})
		},
	})
	return srv, authStore, billingStore, analyticsStore, srv.Handler()
}

func seedTestUserWithSession(t *testing.T, authStore *auth.Store, email, nickname string) (*auth.User, string) {
	t.Helper()
	u, err := authStore.RegisterEmailUser(email, "pass123456", nickname, 0)
	if err != nil {
		t.Fatalf("RegisterEmailUser(%s): %v", email, err)
	}
	rawTok, _, _, err := authStore.CreateSession(u.ID, auth.ClientTypeWeb, "", "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	return u, rawTok
}

func seedDoneJobWithMedia(t *testing.T, store *Store, id, userID, tplID string, matchID int64, heroName, heroCN string, kills int, win bool, score int) *Job {
	t.Helper()
	wTrue := true
	if _, err := store.CreateWithBillingTx(CreateParams{
		ID:         id,
		MatchID:    matchID,
		Steam32ID:  10001,
		TemplateID: tplID,
		Options:    &RenderOptions{Quality: QualitySocial, BGM: "phonk_1", ShowCallout: &wTrue},
		UserID:     userID,
		ShareToken: "tok_" + id,
	}, nil); err != nil {
		t.Fatalf("create job %s: %v", id, err)
	}
	winVal := win
	h := &analyzer.Highlights{
		MatchID:   matchID,
		Steam32ID: 10001,
		HeroName:  heroName,
		HeroCN:    heroCN,
		Kills:     kills,
		Deaths:    2,
		Assists:   9,
		Win:       &winVal,
		Clips: []analyzer.Clip{
			{ID: "clip-1", Type: "rampage", Label: "RAMPAGE", LabelCN: "暴走", Summary: "五杀清场", Score: score, StartSec: 100, EndSec: 120},
		},
	}
	if err := store.SetReadyToRender(id, h, "/tmp/fake.dem"); err != nil {
		t.Fatalf("SetReadyToRender: %v", err)
	}
	if _, err := store.ClaimNext(); err != nil {
		t.Fatalf("ClaimNext: %v", err)
	}
	if err := os.WriteFile(store.VideoPath(id), []byte("fake-mp4-bytes"), 0o644); err != nil {
		t.Fatalf("write video: %v", err)
	}
	if err := os.WriteFile(store.PosterPath(id), []byte("fake-jpg-bytes"), 0o644); err != nil {
		t.Fatalf("write poster: %v", err)
	}
	if err := store.FinishWithResultMeta(id, "", StatusDone, "", "outputs/"+id+".mp4", "outputs/"+id+".jpg", "", nil); err != nil {
		t.Fatalf("FinishWithResultMeta: %v", err)
	}
	j, err := store.Get(id)
	if err != nil {
		t.Fatalf("Get(%s): %v", id, err)
	}
	return j
}

func TestPhase7ShowcaseRecapAutoRenderE2E(t *testing.T) {
	srv, authStore, billingStore, _, handler := setupPhase7GrowthServer(t)

	u1, tok1 := seedTestUserWithSession(t, authStore, "alice@example.com", "影魔大师")
	u2, tok2 := seedTestUserWithSession(t, authStore, "bob@example.com", "路人王")

	// Seed 2 done jobs for u1 (one 16:9, one 9:16) and 1 analyzing job
	j1 := seedDoneJobWithMedia(t, srv.Store, "job_sf_1", u1.ID, "cinema-combat-16x9", 8001, "npc_dota_hero_nevermore", "影魔", 18, true, 98)
	j2 := seedDoneJobWithMedia(t, srv.Store, "job_pa_2", u1.ID, "combat-rush-9x16", 8002, "npc_dota_hero_phantom_assassin", "幻影刺客", 14, false, 85)
	if _, err := srv.Store.CreateWithBillingTx(CreateParams{
		ID: "job_wip", MatchID: 8003, Steam32ID: 10001, TemplateID: "cinema-combat-16x9", UserID: u1.ID,
	}, nil); err != nil {
		t.Fatalf("create wip job: %v", err)
	}

	// 1. Non-done job cannot be published (409)
	reqWip := httptest.NewRequest(http.MethodPatch, "/api/jobs/job_wip/publish", bytes.NewBufferString(`{"is_public":true}`))
	reqWip.Header.Set("Authorization", "Bearer "+tok1)
	recWip := httptest.NewRecorder()
	handler.ServeHTTP(recWip, reqWip)
	if recWip.Code != http.StatusConflict {
		t.Fatalf("expected 409 publishing non-done job, got %d %s", recWip.Code, recWip.Body.String())
	}

	// 2. Other user cannot publish u1's job (403)
	reqOther := httptest.NewRequest(http.MethodPatch, "/api/jobs/"+j1.ID+"/publish", bytes.NewBufferString(`{"is_public":true}`))
	reqOther.Header.Set("Authorization", "Bearer "+tok2)
	recOther := httptest.NewRecorder()
	handler.ServeHTTP(recOther, reqOther)
	if recOther.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-owner publish, got %d", recOther.Code)
	}

	// 3. Before publish, unauthenticated /api/jobs/{id}/video is 403
	recPrivVid := httptest.NewRecorder()
	handler.ServeHTTP(recPrivVid, httptest.NewRequest(http.MethodGet, "/api/jobs/"+j1.ID+"/video", nil))
	if recPrivVid.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for private video without auth, got %d", recPrivVid.Code)
	}

	// 4. Owner publishes j1 & j2 -> 200
	for _, jid := range []string{j1.ID, j2.ID} {
		reqPub := httptest.NewRequest(http.MethodPatch, "/api/jobs/"+jid+"/publish", bytes.NewBufferString(`{"is_public":true}`))
		reqPub.Header.Set("Authorization", "Bearer "+tok1)
		recPub := httptest.NewRecorder()
		handler.ServeHTTP(recPub, reqPub)
		if recPub.Code != http.StatusOK {
			t.Fatalf("publish %s failed: %d %s", jid, recPub.Code, recPub.Body.String())
		}
	}

	// 5. After publish, public client can stream video & poster seamlessly!
	recPubVid := httptest.NewRecorder()
	handler.ServeHTTP(recPubVid, httptest.NewRequest(http.MethodGet, "/api/jobs/"+j1.ID+"/video", nil))
	if recPubVid.Code != http.StatusOK || recPubVid.Body.String() != "fake-mp4-bytes" {
		t.Fatalf("expected 200 public video stream, got %d %q", recPubVid.Code, recPubVid.Body.String())
	}
	recPubPoster := httptest.NewRecorder()
	handler.ServeHTTP(recPubPoster, httptest.NewRequest(http.MethodGet, "/api/jobs/"+j1.ID+"/poster", nil))
	if recPubPoster.Code != http.StatusOK {
		t.Fatalf("expected 200 public poster stream, got %d", recPubPoster.Code)
	}

	// 6. Like toggle & View hourly dedup
	reqLike := httptest.NewRequest(http.MethodPost, "/api/showcase/"+j1.ID+"/like", bytes.NewBufferString(`{}`))
	reqLike.Header.Set("Authorization", "Bearer "+tok2)
	recLike := httptest.NewRecorder()
	handler.ServeHTTP(recLike, reqLike)
	if recLike.Code != http.StatusOK {
		t.Fatalf("like failed: %d %s", recLike.Code, recLike.Body.String())
	}
	var likeResp struct {
		OK        bool `json:"ok"`
		Liked     bool `json:"liked"`
		LikeCount int  `json:"like_count"`
	}
	_ = json.Unmarshal(recLike.Body.Bytes(), &likeResp)
	if !likeResp.OK || !likeResp.Liked || likeResp.LikeCount != 1 {
		t.Fatalf("unexpected like resp: %+v", likeResp)
	}

	for i := 0; i < 2; i++ {
		reqView := httptest.NewRequest(http.MethodPost, "/api/showcase/"+j1.ID+"/view", bytes.NewBufferString(`{}`))
		reqView.Header.Set("Authorization", "Bearer "+tok2)
		recView := httptest.NewRecorder()
		handler.ServeHTTP(recView, reqView)
		if recView.Code != http.StatusOK {
			t.Fatalf("view %d failed: %d", i, recView.Code)
		}
		var viewResp struct {
			ViewCount int `json:"view_count"`
		}
		_ = json.Unmarshal(recView.Body.Bytes(), &viewResp)
		if viewResp.ViewCount != 1 {
			t.Fatalf("expected hourly deduped view_count=1, got %d", viewResp.ViewCount)
		}
	}

	// 7. GET /api/showcase with sort, aspect, hero filters & liked_by_me
	reqShow := httptest.NewRequest(http.MethodGet, "/api/showcase?sort=hot&aspect=16:9&hero=影魔", nil)
	reqShow.Header.Set("Authorization", "Bearer "+tok2)
	recShow := httptest.NewRecorder()
	handler.ServeHTTP(recShow, reqShow)
	if recShow.Code != http.StatusOK {
		t.Fatalf("GET /api/showcase failed: %d %s", recShow.Code, recShow.Body.String())
	}
	var showResp struct {
		Items           []ShowcaseItem `json:"items"`
		Total           int            `json:"total"`
		RequireApproval bool           `json:"require_approval"`
	}
	_ = json.Unmarshal(recShow.Body.Bytes(), &showResp)
	if showResp.Total != 1 || len(showResp.Items) != 1 {
		t.Fatalf("expected 1 filtered showcase item, got %+v", showResp)
	}
	item := showResp.Items[0]
	if item.JobID != j1.ID || item.AuthorNickname != "影魔大师" || item.Aspect != "16:9" ||
		item.TopLabelCN != "暴走" || !item.LikedByMe || item.LikeCount != 1 || item.ViewCount != 1 ||
		item.RenderOptions == nil || item.RenderOptions.BGM != "phonk_1" {
		t.Fatalf("unexpected showcase item: %+v", item)
	}

	// 8. SHOWCASE_REQUIRE_APPROVAL=1 hides unfeatured jobs until featured
	srv.ShowcaseRequireApproval = true
	recNeedApp := httptest.NewRecorder()
	handler.ServeHTTP(recNeedApp, httptest.NewRequest(http.MethodGet, "/api/showcase", nil))
	var appResp struct {
		Total           int  `json:"total"`
		RequireApproval bool `json:"require_approval"`
	}
	_ = json.Unmarshal(recNeedApp.Body.Bytes(), &appResp)
	if !appResp.RequireApproval || appResp.Total != 0 {
		t.Fatalf("expected 0 items when require_approval=true and none featured, got %+v", appResp)
	}
	tVal := true
	if _, err := srv.Store.AdminSetJobShowcase(j1.ID, &tVal, nil); err != nil {
		t.Fatalf("AdminSetJobShowcase: %v", err)
	}
	recApproved := httptest.NewRecorder()
	handler.ServeHTTP(recApproved, httptest.NewRequest(http.MethodGet, "/api/showcase", nil))
	_ = json.Unmarshal(recApproved.Body.Bytes(), &appResp)
	if appResp.Total != 1 {
		t.Fatalf("expected 1 featured item after approval, got %d", appResp.Total)
	}
	srv.ShowcaseRequireApproval = false

	// 9. WS5 Creator Recap
	recUnauth := httptest.NewRecorder()
	handler.ServeHTTP(recUnauth, httptest.NewRequest(http.MethodGet, "/api/me/recap?days=30", nil))
	if recUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 unauth recap, got %d", recUnauth.Code)
	}

	reqRecap := httptest.NewRequest(http.MethodGet, "/api/me/recap?days=30", nil)
	reqRecap.Header.Set("Authorization", "Bearer "+tok1)
	recRecap := httptest.NewRecorder()
	handler.ServeHTTP(recRecap, reqRecap)
	if recRecap.Code != http.StatusOK {
		t.Fatalf("GET /api/me/recap failed: %d %s", recRecap.Code, recRecap.Body.String())
	}
	var recap CreatorRecap
	if err := json.Unmarshal(recRecap.Body.Bytes(), &recap); err != nil {
		t.Fatalf("decode recap: %v", err)
	}
	if recap.Days != 30 || recap.TotalJobs != 3 || recap.DoneJobs != 2 || recap.TotalClips != 2 ||
		recap.TotalViews != 1 || recap.TotalLikes != 1 ||
		len(recap.TopHeroes) != 2 || len(recap.TopClips) != 2 ||
		recap.TopClips[0].JobID != j1.ID || recap.FavoriteTemplate == nil ||
		recap.FavoriteTemplate.TemplateID != "cinema-combat-16x9" || len(recap.WeeklyTrend) == 0 {
		t.Fatalf("unexpected creator recap: %+v", recap)
	}

	// 10. WS4 EnqueueCreatorAutoRender NEVER deducts paid credits; ONLY consumes active creator_sub quota!
	if err := billingStore.Grant(u2.ID, 100, billing.LedgerKindTopup, billing.RefTypeOrder, "ord_u2", "topup:u2", "topup"); err != nil {
		t.Fatalf("Grant u2: %v", err)
	}
	autoIDNoSub, err := srv.EnqueueCreatorAutoRender(context.Background(), u2.ID, 9901, 10002)
	if err != nil {
		t.Fatalf("EnqueueCreatorAutoRender without sub: %v", err)
	}
	if autoIDNoSub != "" {
		t.Fatalf("expected empty jobID when user has only credits (no creator_sub), got %q", autoIDNoSub)
	}
	accU2, _ := billingStore.GetAccount(u2.ID)
	if accU2.Balance != 100 {
		t.Fatalf("paid credits MUST NOT be touched by auto-render, got balance=%d", accU2.Balance)
	}

	// Give u2 a 7-day trial sub with 1 quota -> first auto-render succeeds, second skips!
	tx, _ := srv.Store.DB().Begin()
	_, err = billingStore.GrantTrialSubscriptionTx(tx, u2.ID, 7, 1, "test_trial")
	if err != nil {
		t.Fatalf("GrantTrialSubscriptionTx: %v", err)
	}
	_ = tx.Commit()

	// Override parseFile so background analyze goroutine doesn't try to call OpenDota
	srv.parseFile = func(path string, opts analyzer.Options) (*analyzer.Highlights, error) {
		return nil, context.Canceled
	}
	autoID1, err := srv.EnqueueCreatorAutoRender(context.Background(), u2.ID, 9901, 10002)
	if err != nil || autoID1 == "" {
		t.Fatalf("expected auto-render job with active sub quota, got id=%q err=%v", autoID1, err)
	}
	subAfter, _ := billingStore.GetActiveSubscription(u2.ID)
	if subAfter == nil || subAfter.QuotaRemaining != 0 {
		t.Fatalf("expected sub quota consumed to 0, got %+v", subAfter)
	}
	autoID2, err := srv.EnqueueCreatorAutoRender(context.Background(), u2.ID, 9902, 10002)
	if err != nil || autoID2 != "" {
		t.Fatalf("expected second auto-render skipped when sub quota=0, got id=%q err=%v", autoID2, err)
	}
	accU2After, _ := billingStore.GetAccount(u2.ID)
	if accU2After.Balance != 100 {
		t.Fatalf("paid credits MUST remain 100 after auto-render, got %d", accU2After.Balance)
	}
	// Let background goroutine fail cleanly before temp dir cleanup
	time.Sleep(50 * time.Millisecond)

	// 11. WS3 GET /api/me/referral includes milestones & next_milestone
	reqRef := httptest.NewRequest(http.MethodGet, "/api/me/referral", nil)
	reqRef.Header.Set("Authorization", "Bearer "+tok1)
	recRef := httptest.NewRecorder()
	handler.ServeHTTP(recRef, reqRef)
	if recRef.Code != http.StatusOK {
		t.Fatalf("GET /api/me/referral failed: %d %s", recRef.Code, recRef.Body.String())
	}
	var refResp struct {
		Milestones    []auth.ReferralMilestone    `json:"milestones"`
		NextMilestone *auth.NextReferralMilestone `json:"next_milestone"`
	}
	_ = json.Unmarshal(recRef.Body.Bytes(), &refResp)
	if len(refResp.Milestones) != 2 || refResp.NextMilestone == nil || refResp.NextMilestone.TargetCount != 3 {
		t.Fatalf("unexpected /api/me/referral milestones: %+v", refResp)
	}
}

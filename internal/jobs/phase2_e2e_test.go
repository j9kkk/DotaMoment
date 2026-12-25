package jobs

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/j9kkk/dotamoment/internal/analyzer"
	"github.com/j9kkk/dotamoment/internal/auth"
	"github.com/j9kkk/dotamoment/internal/billing"
	"github.com/j9kkk/dotamoment/internal/payment"
	"github.com/j9kkk/dotamoment/internal/replay"
	"github.com/j9kkk/dotamoment/internal/storage"
	"github.com/j9kkk/dotamoment/web"
)

type phase2TestEnv struct {
	srv          *Server
	ts           *httptest.Server
	store        *Store
	authStore    *auth.Store
	billingStore *billing.Store
	policy       *billing.PolicyEngine
	payStore     *payment.Store
	paySvc       *payment.Service
}

type testCatalogAdapter struct {
	engine *billing.PolicyEngine
}

func (a testCatalogAdapter) GetSKU(code string) (payment.SKUInfo, bool) {
	sku, ok := a.engine.GetSKU(code)
	if !ok {
		return payment.SKUInfo{}, false
	}
	return payment.SKUInfo{
		Code:         sku.Code,
		Kind:         sku.Kind,
		Name:         sku.Name,
		Description:  sku.Description,
		AmountFen:    sku.AmountFen,
		Currency:     sku.Currency,
		Credits:      sku.Credits,
		PlanCode:     sku.PlanCode,
		DurationDays: sku.DurationDays,
		MonthlyQuota: sku.MonthlyQuota,
	}, true
}

type testFulfillerAdapter struct {
	billingStore *billing.Store
}

func (a testFulfillerAdapter) FulfillOrderTx(tx *sql.Tx, order *payment.Order, sku payment.SKUInfo) error {
	switch sku.Kind {
	case billing.SKUKindCredits:
		return a.billingStore.GrantTx(tx, order.UserID, sku.Credits, billing.LedgerKindTopup, billing.RefTypeOrder, order.OrderNo, "order:topup:"+order.OrderNo, "购买"+sku.Name)
	case billing.SKUKindSubscription:
		_, err := a.billingStore.ActivateSubscriptionTx(tx, order.UserID, sku.PlanCode, sku.DurationDays, sku.MonthlyQuota, sku.Credits, order.OrderNo)
		return err
	default:
		return fmt.Errorf("unsupported sku kind: %s", sku.Kind)
	}
}

type testIdentityAdapter struct{}

func (testIdentityAdapter) Caller(r *http.Request) payment.CallerInfo {
	id := auth.IdentityFromContext(r.Context())
	if !id.Authenticated || id.User == nil {
		return payment.CallerInfo{}
	}
	return payment.CallerInfo{
		UserID:        id.User.ID,
		Role:          id.User.Role,
		MPOpenID:      id.User.WeChatMPOpenID,
		Authenticated: true,
	}
}

type testAdminBackend struct {
	jobStore     *Store
	authStore    *auth.Store
	billingStore *billing.Store
	workers      *WorkerRegistry
}

func (a *testAdminBackend) Overview(ctx context.Context) (*payment.AdminOverview, error) {
	now := time.Now()
	usersTotal, err := a.authStore.CountUsers()
	if err != nil {
		return nil, err
	}
	activeSubs, err := a.billingStore.CountActiveSubscriptions(now)
	if err != nil {
		return nil, err
	}
	jobsTotal, jobsToday, byStatus, err := a.jobStore.AdminJobStats(now)
	if err != nil {
		return nil, err
	}
	qd, inf, err := a.jobStore.QueueStats()
	if err != nil {
		return nil, err
	}
	snap := a.workers.Snapshot(now, 120*time.Second)
	return &payment.AdminOverview{
		UsersTotal:    usersTotal,
		ActiveSubs:    activeSubs,
		JobsTotal:     jobsTotal,
		JobsToday:     jobsToday,
		JobsByStatus:  byStatus,
		QueueDepth:    qd,
		InFlightJobs:  inf,
		WorkerOnline:  snap.Online,
		ActiveWorkers: snap.ActiveWorkers,
	}, nil
}

func (a *testAdminBackend) ListJobs(ctx context.Context, filter payment.AdminJobFilter) ([]payment.AdminJobItem, int, error) {
	list, total, err := a.jobStore.AdminListJobs(filter.Status, filter.UserID, filter.Limit, filter.Offset)
	if err != nil {
		return nil, 0, err
	}
	items := make([]payment.AdminJobItem, 0, len(list))
	for _, j := range list {
		items = append(items, payment.AdminJobItem{
			JobID: j.ID, UserID: j.UserID, MatchID: j.MatchID, Steam32ID: j.Steam32ID,
			TemplateID: j.TemplateID, Status: j.Status, Stage: j.Stage, Progress: j.Progress,
			Priority: j.Priority, CostCredits: j.CostCredits, BillingState: j.BillingState,
			RetryCount: j.RetryCount, WorkerID: j.WorkerID, Error: j.Error,
			CreatedAt: j.CreatedAt.UTC(), UpdatedAt: j.UpdatedAt.UTC(),
		})
	}
	return items, total, nil
}

func (a *testAdminBackend) ListUsers(ctx context.Context, q string, limit, offset int) ([]payment.AdminUserItem, int, error) {
	users, total, err := a.authStore.ListUsers(q, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	items := make([]payment.AdminUserItem, 0, len(users))
	for _, u := range users {
		item := payment.AdminUserItem{
			UserID: u.ID, Role: u.Role, Nickname: u.Nickname, Steam32ID: u.Steam32ID,
			ReferralCode: u.ReferralCode, Status: u.Status, CreatedAt: u.CreatedAt.UTC(),
		}
		if acc, aerr := a.billingStore.GetAccount(u.ID); aerr == nil {
			item.Balance = acc.Balance
			item.Frozen = acc.Frozen
		}
		if sub, serr := a.billingStore.GetActiveSubscription(u.ID); serr == nil && sub != nil {
			item.ActivePlan = sub.PlanCode
			exp := sub.ExpiresAt.UTC()
			item.SubExpiresAt = &exp
		}
		items = append(items, item)
	}
	return items, total, nil
}

func (a *testAdminBackend) AdjustUserCredits(ctx context.Context, userID string, delta int, reason, idemKey, operatorID string) (*payment.AdminCreditAdjustResult, error) {
	if _, err := a.authStore.GetUserByID(userID); err != nil {
		if errors.Is(err, auth.ErrUserNotFound) {
			return nil, payment.ErrUserNotFound
		}
		return nil, err
	}
	res, err := a.billingStore.AdminAdjust(userID, delta, reason, idemKey, operatorID)
	if err != nil {
		if errors.Is(err, billing.ErrNegativeBalance) {
			return nil, payment.ErrNegativeBalance
		}
		return nil, err
	}
	return &payment.AdminCreditAdjustResult{
		OK: true, UserID: res.UserID, Balance: res.Balance, Frozen: res.Frozen, LedgerID: res.LedgerID,
	}, nil
}

// newPhase2TestEnv 构造完整装配的 Phase 2（AUTH_ENABLED=1 + Sandbox 支付 + React SPA 嵌入）测试环境。
func newPhase2TestEnv(t *testing.T, parseFn func(string, analyzer.Options) (*analyzer.Highlights, error)) *phase2TestEnv {
	t.Helper()
	store := newTestStore(t)

	authCfg := auth.Config{
		Enabled:           true,
		SessionSecret:     "phase2-e2e-test-secret-32-bytes-long",
		SessionTTLDays:    30,
		DevLoginEnabled:   true,
		GuestDailyLimit:   2,
		GuestDailyIPLimit: 4,
		PublicBaseURL:     "https://dotamoment.test",
	}
	pricingCfg := billing.DefaultPricingConfig()
	payCfg := payment.Config{
		Provider:      payment.ProviderSandbox,
		PublicBaseURL: "https://dotamoment.test",
	}

	authStore, err := auth.NewStore(store.DB(), authCfg)
	if err != nil {
		t.Fatal(err)
	}
	billingStore, err := billing.NewStore(store.DB(), pricingCfg)
	if err != nil {
		t.Fatal(err)
	}
	policy := billing.NewPolicyEngine(pricingCfg)
	payStore, err := payment.NewStore(store.DB())
	if err != nil {
		t.Fatal(err)
	}
	gw, err := payment.NewGateway(payCfg)
	if err != nil {
		t.Fatal(err)
	}

	store.SetLifecycleHooks(NewBillingLifecycleHooks(authStore, billingStore))

	spaHTML := web.SPAIndexHTML
	distFS, ok := web.DistFS()
	if !ok {
		// D-13: web/dist/* 构建产物不入 git，测试环境无构建时使用内存 SPA 夹具完整验证路由与资源缓存。
		mockIndex := []byte(`<!doctype html><html><head><title>DotaMoment</title></head><body><div id="root"></div></body></html>`)
		distFS = fstest.MapFS{
			"index.html":            &fstest.MapFile{Data: mockIndex},
			"assets/index-test.js":  &fstest.MapFile{Data: []byte("console.log('ok');")},
			"assets/index-test.css": &fstest.MapFile{Data: []byte("body{margin:0}")},
		}
		spaHTML = func() []byte { return mockIndex }
	}
	srv := NewServer(store, spaHTML)
	srv.WebFS = distFS
	srv.OpenDota = &replay.Client{BaseURL: "http://127.0.0.1:1/api"}
	srv.TemplatesDir = filepath.Join("..", "..", "templates")
	srv.WirePolicyTemplates(policy)
	srv.PublicBaseURL = "https://dotamoment.test"

	if parseFn != nil {
		srv.parseFile = parseFn
	} else {
		srv.parseFile = func(p string, opts analyzer.Options) (*analyzer.Highlights, error) {
			return &analyzer.Highlights{
				MatchID: opts.MatchID, Steam32ID: opts.Steam32ID, PlayerSlot: 0,
				HeroName: "npc_dota_hero_monkey_king", HeroCN: "齐天大圣",
				Kills: 18, Deaths: 2, Assists: 9, TickRate: 30,
				Clips: []analyzer.Clip{{
					ID: "clip-1", Type: analyzer.TypeRampage, Label: analyzer.LabelRampage,
					StartTick: 300, EndTick: 900, StartSec: 10, EndSec: 30, Score: 100,
				}},
			}, nil
		}
	}

	authMW := auth.NewMiddleware(authStore, authCfg)
	authHandlers := auth.NewHandlers(authStore, authCfg, auth.HandlerDeps{
		PaymentProvider: gw.Name(),
		RewardInviter:   pricingCfg.ReferralInviterCredits,
		RewardInvitee:   pricingCfg.ReferralInviteeCredits,
		GetBillingSummary: func(userID string) (*auth.BillingSummary, error) {
			acc, err := billingStore.GetAccount(userID)
			if err != nil {
				return nil, err
			}
			sub, err := billingStore.GetActiveSubscription(userID)
			if err != nil {
				return nil, err
			}
			return &auth.BillingSummary{Balance: acc.Balance, Frozen: acc.Frozen, Subscription: sub}, nil
		},
		OnNewUser: func(ctx context.Context, userID string) error {
			return billingStore.GrantSignupBonus(userID)
		},
		GrantDevCredits: func(ctx context.Context, userID string, credits int, idemKey string) error {
			return billingStore.Grant(userID, credits, billing.LedgerKindAdminAdjust, billing.RefTypeSignup, userID, idemKey, "dev init")
		},
		OnUserLogin: func(ctx context.Context, guestOwnerKey, userID string) error {
			_, err := store.MigrateGuestJobs(ctx, guestOwnerKey, userID)
			return err
		},
		ReferralStats: func(userID string) (*auth.ReferralStats, error) {
			st, err := billingStore.GetReferralStats(userID)
			if err != nil {
				return nil, err
			}
			return &auth.ReferralStats{
				InvitedCount: st.InvitedCount, RewardedCount: st.RewardedCount, TotalEarnedCredits: st.TotalEarnedCredits,
			}, nil
		},
		BindReferral: func(inviterID, inviteeID string) error {
			return billingStore.BindReferral(inviterID, inviteeID)
		},
	})
	billingHandlers := billing.NewHandlers(billingStore, policy, billing.HandlerDeps{
		AuthEnabled:   true,
		HasMasterTape: store.HasMasterTape,
		GetGuestQuota: func(r *http.Request, id auth.Identity) (auth.GuestQuotaStatus, error) {
			return authStore.GetGuestQuota(id.GuestID, ClientIP(r, false), time.Now())
		},
	})
	idAdapter := testIdentityAdapter{}
	paySvc := payment.NewService(payStore, gw, testCatalogAdapter{engine: policy}, testFulfillerAdapter{billingStore: billingStore}, payCfg)
	payHandlers := payment.NewHandlers(paySvc, idAdapter)
	adminHandlers := payment.NewAdminHandlers(
		&testAdminBackend{jobStore: store, authStore: authStore, billingStore: billingStore, workers: srv.Workers},
		payStore,
		idAdapter,
		true,
		true, // 显式传 devOpen=true，顺带验证 AUTH_ENABLED=1 下强制忽略 ADMIN_DEV_OPEN
	)

	srv.AuthEnabled = true
	srv.AuthMiddleware = authMW
	srv.AuthStore = authStore
	srv.AuthHandlers = authHandlers
	srv.BillingStore = billingStore
	srv.PolicyEngine = policy
	srv.BillingHandlers = billingHandlers
	srv.PaymentHandlers = payHandlers
	srv.AdminHandlers = adminHandlers

	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	return &phase2TestEnv{
		srv:          srv,
		ts:           ts,
		store:        store,
		authStore:    authStore,
		billingStore: billingStore,
		policy:       policy,
		payStore:     payStore,
		paySvc:       paySvc,
	}
}

func newJarClient(t *testing.T) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Client{Jar: jar}
}

func seedFakeDem(t *testing.T, store *Store, matchID int64) {
	t.Helper()
	demPath := store.DemPath(matchID)
	demData := append([]byte(replay.DemMagic), bytes.Repeat([]byte{0x22}, 128)...)
	if err := os.WriteFile(demPath, demData, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(demPath+".url", []byte(fmt.Sprintf("http://replay.test/%d.dem.bz2", matchID)), 0o644); err != nil {
		t.Fatal(err)
	}
}

func waitForJobStatus(t *testing.T, store *Store, jobID string, want string) *Job {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		j, err := store.Get(jobID)
		if err == nil && j.Status == want {
			return j
		}
		time.Sleep(15 * time.Millisecond)
	}
	j, _ := store.Get(jobID)
	t.Fatalf("等待任务 %s 进入状态 %s 超时，当前: %+v", jobID, want, j)
	return nil
}

func doClientJSON(t *testing.T, client *http.Client, baseURL, method, reqPath string, payload any) (*http.Response, map[string]any) {
	t.Helper()
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, baseURL+reqPath, body)
	if err != nil {
		t.Fatal(err)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	rawResp, _ := io.ReadAll(resp.Body)
	var out map[string]any
	_ = json.Unmarshal(rawResp, &out)
	return resp, out
}

func devLogin(t *testing.T, client *http.Client, baseURL, username, role string, initialCredits int) string {
	t.Helper()
	resp, body := doClientJSON(t, client, baseURL, http.MethodPost, "/api/auth/dev-login", map[string]any{
		"username":        username,
		"nickname":        username,
		"role":            role,
		"initial_credits": initialCredits,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("dev-login %s 失败: status=%d body=%v", username, resp.StatusCode, body)
	}
	u, _ := body["user"].(map[string]any)
	uid, _ := u["user_id"].(string)
	if uid == "" {
		t.Fatalf("dev-login 未返回 user_id: %v", body)
	}
	return uid
}

func uploadWorkerDone(t *testing.T, baseURL, jobID, workerID string, videoBytes, posterBytes []byte) *http.Response {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("status", StatusDone)
	vf, _ := mw.CreateFormFile("video", "out.mp4")
	_, _ = vf.Write(videoBytes)
	if len(posterBytes) > 0 {
		pf, _ := mw.CreateFormFile("poster", "poster.jpg")
		_, _ = pf.Write(posterBytes)
	}
	_ = mw.Close()

	req, err := http.NewRequest(http.MethodPost, baseURL+"/api/worker/jobs/"+jobID+"/result", &buf)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if workerID != "" {
		req.Header.Set("X-Worker-ID", workerID)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

// 场景 1：访客配额（2/日，第 3 单 402）+ 访客越权 403 + watermark=nil 规范化去重（配额已满仍命中 reused:true 且 0 扣额）
func TestPhase2E2E_GuestQuotaAndDedupe(t *testing.T) {
	env := newPhase2TestEnv(t, nil)
	seedFakeDem(t, env.store, 1001)
	seedFakeDem(t, env.store, 1002)
	seedFakeDem(t, env.store, 1003)

	guest := newJarClient(t)

	// 先探测 /api/auth/me 获取签名 dm_guest Cookie
	resp, me := doClientJSON(t, guest, env.ts.URL, http.MethodGet, "/api/auth/me", nil)
	if resp.StatusCode != http.StatusOK || me["auth_enabled"] != true || me["is_guest"] != true {
		t.Fatalf("访客 /api/auth/me 返回不符: status=%d body=%v", resp.StatusCode, me)
	}

	// 访客伪造高级选项一律 403 FEATURE_REQUIRES_LOGIN
	for _, tc := range []struct {
		name string
		req  map[string]any
	}{
		{"high quality", map[string]any{"match_id": 1001, "steam32_id": 10, "quality": "high"}},
		{"no watermark", map[string]any{"match_id": 1001, "steam32_id": 10, "watermark": false}},
		{"custom tag", map[string]any{"match_id": 1001, "steam32_id": 10, "custom_tag": "主播"}},
		{"custom clips", map[string]any{"match_id": 1001, "steam32_id": 10, "custom_clips": []map[string]any{{"start_sec": 10, "end_sec": 20}}}},
		{"premium template", map[string]any{"match_id": 1001, "steam32_id": 10, "template_id": "combat-rush-9x16"}},
	} {
		r, body := doClientJSON(t, guest, env.ts.URL, http.MethodPost, "/api/jobs", tc.req)
		if r.StatusCode != http.StatusForbidden || body["code"] != billing.DenialFeatureRequiresLogin {
			t.Fatalf("访客伪造 %s 应返回 403 FEATURE_REQUIRES_LOGIN，实际 status=%d body=%v", tc.name, r.StatusCode, body)
		}
	}

	// 访客连续提交 2 单成功（均未传 watermark，服务端强制规范化为 watermark=true, quality=social, priority=0）
	r1, b1 := doClientJSON(t, guest, env.ts.URL, http.MethodPost, "/api/jobs", map[string]any{"match_id": 1001, "steam32_id": 10})
	if r1.StatusCode != http.StatusOK || b1["billing_state"] != BillingStateGuestQuota || b1["priority"] != float64(0) {
		t.Fatalf("访客第 1 单失败: status=%d body=%v", r1.StatusCode, b1)
	}
	job1ID, _ := b1["job_id"].(string)
	waitForJobStatus(t, env.store, job1ID, StatusReadyToRender)

	r2, b2 := doClientJSON(t, guest, env.ts.URL, http.MethodPost, "/api/jobs", map[string]any{"match_id": 1002, "steam32_id": 10})
	if r2.StatusCode != http.StatusOK || b2["billing_state"] != BillingStateGuestQuota {
		t.Fatalf("访客第 2 单失败: status=%d body=%v", r2.StatusCode, b2)
	}
	waitForJobStatus(t, env.store, b2["job_id"].(string), StatusReadyToRender)

	// 第 3 单不同对局 -> 402 GUEST_QUOTA_EXCEEDED
	r3, b3 := doClientJSON(t, guest, env.ts.URL, http.MethodPost, "/api/jobs", map[string]any{"match_id": 1003, "steam32_id": 10})
	if r3.StatusCode != http.StatusPaymentRequired || b3["code"] != billing.DenialGuestQuotaExceeded {
		t.Fatalf("访客第 3 单应返回 402 GUEST_QUOTA_EXCEEDED，实际 status=%d body=%v", r3.StatusCode, b3)
	}

	// 即使配额已耗尽，重复提交第 1 单（watermark: nil）仍命中规范化去重，返回 200 reused:true 且 0 扣配额
	rDup, bDup := doClientJSON(t, guest, env.ts.URL, http.MethodPost, "/api/jobs", map[string]any{"match_id": 1001, "steam32_id": 10})
	if rDup.StatusCode != http.StatusOK || bDup["reused"] != true || bDup["job_id"] != job1ID || bDup["cost_credits"] != float64(0) {
		t.Fatalf("配额耗尽后同参数提交应命中 reused:true，实际 status=%d body=%v", rDup.StatusCode, bDup)
	}
}

// 场景 2：注册赠礼 20 积分 -> 冻结 10 积分 -> watermark:nil 二次提交命中去重 0 扣点 -> Worker done 同事务核销 + 邀请首单双返（二单不重复）
func TestPhase2E2E_SignupBonusFreezeDedupeSettleReferral(t *testing.T) {
	env := newPhase2TestEnv(t, nil)
	seedFakeDem(t, env.store, 2001)
	seedFakeDem(t, env.store, 2002)

	inviterClient := newJarClient(t)
	inviteeClient := newJarClient(t)

	inviterID := devLogin(t, inviterClient, env.ts.URL, "inviter_alice", "user", 0)
	inviteeID := devLogin(t, inviteeClient, env.ts.URL, "invitee_bob", "user", 0)

	// 新注册各获 20 积分赠礼
	if acc, _ := env.billingStore.GetAccount(inviterID); acc.Balance != 20 {
		t.Fatalf("邀请人注册赠礼应为 20，实际 %d", acc.Balance)
	}
	if acc, _ := env.billingStore.GetAccount(inviteeID); acc.Balance != 20 {
		t.Fatalf("被邀请人注册赠礼应为 20，实际 %d", acc.Balance)
	}

	// 查询邀请码并绑定
	refResp, refBody := doClientJSON(t, inviterClient, env.ts.URL, http.MethodGet, "/api/me/referral", nil)
	if refResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/me/referral 失败: %d %v", refResp.StatusCode, refBody)
	}
	refCode, _ := refBody["referral_code"].(string)
	bindResp, bindBody := doClientJSON(t, inviteeClient, env.ts.URL, http.MethodPost, "/api/me/referral/bind", map[string]any{
		"referral_code": refCode,
	})
	if bindResp.StatusCode != http.StatusOK || bindBody["ok"] != true {
		t.Fatalf("绑定邀请码失败: %d %v", bindResp.StatusCode, bindBody)
	}

	// 被邀请人提交任务（不传 watermark -> 服务端规范化为 &true），冻结 10 积分，priority=5
	cResp, cBody := doClientJSON(t, inviteeClient, env.ts.URL, http.MethodPost, "/api/jobs", map[string]any{
		"match_id": 2001, "steam32_id": 200,
	})
	if cResp.StatusCode != http.StatusOK || cBody["cost_credits"] != float64(10) || cBody["billing_state"] != BillingStateFrozen || cBody["priority"] != float64(5) {
		t.Fatalf("创建计费任务失败: status=%d body=%v", cResp.StatusCode, cBody)
	}
	job1ID, _ := cBody["job_id"].(string)

	// 二次相同提交（watermark: nil）命中去重，0 扣点
	dupResp, dupBody := doClientJSON(t, inviteeClient, env.ts.URL, http.MethodPost, "/api/jobs", map[string]any{
		"match_id": 2001, "steam32_id": 200,
	})
	if dupResp.StatusCode != http.StatusOK || dupBody["reused"] != true || dupBody["cost_credits"] != float64(0) || dupBody["job_id"] != job1ID {
		t.Fatalf("二次提交应命中去重且 0 扣点: status=%d body=%v", dupResp.StatusCode, dupBody)
	}
	if acc, _ := env.billingStore.GetAccount(inviteeID); acc.Balance != 10 || acc.Frozen != 10 {
		t.Fatalf("冻结后余额应为 (10, 10)，实际 (%d, %d)", acc.Balance, acc.Frozen)
	}

	// Worker 领取并上报 done -> 同事务核销 10 积分 + 双方触发首单返点（邀请人 +20 -> 40，被邀请人 +10 -> 20）
	waitForJobStatus(t, env.store, job1ID, StatusReadyToRender)
	claimResp, claimBody := doClientJSON(t, http.DefaultClient, env.ts.URL, http.MethodPost, "/api/worker/claim", nil)
	if claimResp.StatusCode != http.StatusOK || claimBody["job_id"] != job1ID {
		t.Fatalf("Worker 领取失败: status=%d body=%v", claimResp.StatusCode, claimBody)
	}
	upResp := uploadWorkerDone(t, env.ts.URL, job1ID, "", []byte("fake-mp4-video"), []byte("fake-jpg"))
	upResp.Body.Close()
	if upResp.StatusCode != http.StatusOK {
		t.Fatalf("Worker 上报 done 失败: status=%d", upResp.StatusCode)
	}

	j1Done, _ := env.store.Get(job1ID)
	if j1Done.Status != StatusDone || j1Done.BillingState != BillingStateSettled {
		t.Fatalf("成片后任务应为 done+settled: %+v", j1Done)
	}
	if acc, _ := env.billingStore.GetAccount(inviterID); acc.Balance != 40 || acc.Frozen != 0 {
		t.Fatalf("首单后邀请人余额应为 (40, 0)，实际 (%d, %d)", acc.Balance, acc.Frozen)
	}
	if acc, _ := env.billingStore.GetAccount(inviteeID); acc.Balance != 20 || acc.Frozen != 0 {
		t.Fatalf("首单后被邀请人余额应为 (20, 0)，实际 (%d, %d)", acc.Balance, acc.Frozen)
	}

	// 二单成功不再重复触发邀请返点（邀请人维持 40，被邀请人 20 - 10 = 10）
	c2Resp, c2Body := doClientJSON(t, inviteeClient, env.ts.URL, http.MethodPost, "/api/jobs", map[string]any{
		"match_id": 2002, "steam32_id": 200,
	})
	if c2Resp.StatusCode != http.StatusOK {
		t.Fatalf("第 2 单创建失败: %d %v", c2Resp.StatusCode, c2Body)
	}
	job2ID := c2Body["job_id"].(string)
	waitForJobStatus(t, env.store, job2ID, StatusReadyToRender)
	_, _ = doClientJSON(t, http.DefaultClient, env.ts.URL, http.MethodPost, "/api/worker/claim", nil)
	up2 := uploadWorkerDone(t, env.ts.URL, job2ID, "", []byte("mp4-2"), nil)
	up2.Body.Close()
	if up2.StatusCode != http.StatusOK {
		t.Fatalf("第 2 单上传失败: %d", up2.StatusCode)
	}
	if acc, _ := env.billingStore.GetAccount(inviterID); acc.Balance != 40 {
		t.Fatalf("二单不得重复返点，邀请人应仍为 40，实际 %d", acc.Balance)
	}
	if acc, _ := env.billingStore.GetAccount(inviteeID); acc.Balance != 10 || acc.Frozen != 0 {
		t.Fatalf("二单后被邀请人应为 (10, 0)，实际 (%d, %d)", acc.Balance, acc.Frozen)
	}
}

// 场景 3：5 条失败/取消单事务退款路径 + 访客登录后任务失败防脏 gid:u_... 键守卫
func TestPhase2E2E_AllFiveRefundPathsAndPostLoginGuestGuard(t *testing.T) {
	failAnalyze := false
	env := newPhase2TestEnv(t, func(p string, opts analyzer.Options) (*analyzer.Highlights, error) {
		if failAnalyze {
			return nil, errors.New("mock parse failure")
		}
		return &analyzer.Highlights{
			MatchID: opts.MatchID, Steam32ID: opts.Steam32ID, HeroName: "npc_dota_hero_axe",
			Clips: []analyzer.Clip{{ID: "c1", Label: "三杀", StartTick: 1, EndTick: 2}},
		}, nil
	})
	for m := int64(3001); m <= 3006; m++ {
		seedFakeDem(t, env.store, m)
	}

	userClient := newJarClient(t)
	uid := devLogin(t, userClient, env.ts.URL, "refund_tester", "user", 100)
	// 初始余额 = 20 (signup) + 100 (dev_init) = 120
	checkBal := func(label string, wantBal, wantFrozen int) {
		t.Helper()
		acc, err := env.billingStore.GetAccount(uid)
		if err != nil {
			t.Fatal(err)
		}
		if acc.Balance != wantBal || acc.Frozen != wantFrozen {
			t.Fatalf("[%s] 余额应为 (%d, %d)，实际 (%d, %d)", label, wantBal, wantFrozen, acc.Balance, acc.Frozen)
		}
	}
	checkBal("init", 120, 0)

	// 路径 B: analyze() 失败 -> SetError 同事务自动退款
	failAnalyze = true
	_, b1 := doClientJSON(t, userClient, env.ts.URL, http.MethodPost, "/api/jobs", map[string]any{"match_id": 3001, "steam32_id": 300})
	j1ID := b1["job_id"].(string)
	j1 := waitForJobStatus(t, env.store, j1ID, StatusFailed)
	if j1.BillingState != BillingStateRefunded {
		t.Fatalf("analyze 失败后应为 refunded，实际 %s", j1.BillingState)
	}
	checkBal("after analyze fail", 120, 0)

	// 路径 C: Worker 上报 result=failed -> FinishWithMedia 同事务自动退款
	failAnalyze = false
	_, b2 := doClientJSON(t, userClient, env.ts.URL, http.MethodPost, "/api/jobs", map[string]any{"match_id": 3002, "steam32_id": 300})
	j2ID := b2["job_id"].(string)
	waitForJobStatus(t, env.store, j2ID, StatusReadyToRender)
	_, _ = doClientJSON(t, http.DefaultClient, env.ts.URL, http.MethodPost, "/api/worker/claim", nil)
	formReq, _ := http.NewRequest(http.MethodPost, env.ts.URL+"/api/worker/jobs/"+j2ID+"/result", strings.NewReader("status=failed&reason=gpu_oom"))
	formReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	formResp, err := http.DefaultClient.Do(formReq)
	if err != nil {
		t.Fatal(err)
	}
	formResp.Body.Close()
	if formResp.StatusCode != http.StatusOK {
		t.Fatalf("worker failed 上报失败: %d", formResp.StatusCode)
	}
	if j2, _ := env.store.Get(j2ID); j2.BillingState != BillingStateRefunded {
		t.Fatalf("worker failed 后应为 refunded，实际 %s", j2.BillingState)
	}
	checkBal("after worker failed", 120, 0)

	// 路径 D1: Reaper 超时失败 -> ReapStale 同事务自动退款
	_, b3 := doClientJSON(t, userClient, env.ts.URL, http.MethodPost, "/api/jobs", map[string]any{"match_id": 3003, "steam32_id": 300})
	j3ID := b3["job_id"].(string)
	waitForJobStatus(t, env.store, j3ID, StatusReadyToRender)
	_, _ = doClientJSON(t, http.DefaultClient, env.ts.URL, http.MethodPost, "/api/worker/claim", nil)
	_, _ = env.store.DB().Exec(`UPDATE jobs SET updated_at = ? WHERE id = ?`, time.Now().Add(-10*time.Minute).Unix(), j3ID)
	reaper := NewReaper(env.store, ReaperConfig{RenderLeaseTimeout: time.Minute, AnalyzeTimeout: time.Minute, MaxRetries: 0})
	if _, err := reaper.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if j3, _ := env.store.Get(j3ID); j3.Status != StatusFailed || j3.BillingState != BillingStateRefunded {
		t.Fatalf("Reaper 超时后应为 failed+refunded: %+v", j3)
	}
	checkBal("after reaper timeout", 120, 0)

	// 路径 D2: 启动 RecoverInFlight -> analyzing->failed 同事务自动退款
	if _, err := env.store.CreateWithBillingTx(CreateParams{
		ID: "rec_job", MatchID: 3004, Steam32ID: 300, UserID: uid, CostCredits: 10, BillingState: BillingStateFrozen,
	}, func(tx *sql.Tx) error {
		return env.billingStore.FreezeTx(tx, uid, 10, "rec_job")
	}); err != nil {
		t.Fatal(err)
	}
	checkBal("before recover", 110, 10)
	if _, failed, err := env.store.RecoverInFlight(); err != nil || failed != 1 {
		t.Fatalf("RecoverInFlight 失败: failed=%d err=%v", failed, err)
	}
	if jr, _ := env.store.Get("rec_job"); jr.Status != StatusFailed || jr.BillingState != BillingStateRefunded {
		t.Fatalf("RecoverInFlight 后应为 failed+refunded: %+v", jr)
	}
	checkBal("after recover", 120, 0)

	// 路径 E: DELETE /api/jobs/{id} 删除 ready_to_render 任务 -> 同事务自动退款
	_, b5 := doClientJSON(t, userClient, env.ts.URL, http.MethodPost, "/api/jobs", map[string]any{"match_id": 3005, "steam32_id": 300})
	j5ID := b5["job_id"].(string)
	waitForJobStatus(t, env.store, j5ID, StatusReadyToRender)
	checkBal("before delete ready_to_render", 110, 10)
	delResp, _ := doClientJSON(t, userClient, env.ts.URL, http.MethodDelete, "/api/jobs/"+j5ID, nil)
	if delResp.StatusCode != http.StatusOK {
		t.Fatalf("删除 ready_to_render 失败: %d", delResp.StatusCode)
	}
	checkBal("after delete ready_to_render", 120, 0)

	// 访客登录后任务失败守卫：jobs.user_id 已归集为 u_...，失败回退绝不产生脏 gid:u_... 键
	guestClient := newJarClient(t)
	_, gBody := doClientJSON(t, guestClient, env.ts.URL, http.MethodPost, "/api/jobs", map[string]any{"match_id": 3006, "steam32_id": 300})
	gJobID := gBody["job_id"].(string)
	waitForJobStatus(t, env.store, gJobID, StatusReadyToRender)

	migratedUID := devLogin(t, guestClient, env.ts.URL, "guest_turned_user", "user", 0)
	gj, _ := env.store.Get(gJobID)
	if gj.UserID != migratedUID || gj.BillingState != BillingStateGuestQuota {
		t.Fatalf("访客登录后任务应归集到 %s 且保持 guest_quota: %+v", migratedUID, gj)
	}
	// 领取后让 worker 报 failed，触发 OnJobFailedTx 回退
	_, _ = doClientJSON(t, http.DefaultClient, env.ts.URL, http.MethodPost, "/api/worker/claim", nil)
	if err := env.store.FinishWithMedia(gJobID, "", StatusFailed, "render err", "", ""); err != nil {
		t.Fatal(err)
	}
	var dirtyCount int
	if err := env.store.DB().QueryRow(`SELECT COUNT(*) FROM guest_daily_usage WHERE guest_key LIKE 'gid:u_%'`).Scan(&dirtyCount); err != nil {
		t.Fatal(err)
	}
	if dirtyCount != 0 {
		t.Fatalf("访客登录后退款产生了脏 gid:u_... 键，count=%d", dirtyCount)
	}
}

type mockStaticCDNStorage struct {
	cdnBase string
}

func (m mockStaticCDNStorage) Name() string { return storage.BackendS3 }
func (m mockStaticCDNStorage) Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) error {
	return nil
}
func (m mockStaticCDNStorage) PublicURL(key string, ttl time.Duration) (string, error) {
	return strings.TrimRight(m.cdnBase, "/") + "/" + strings.TrimLeft(key, "/"), nil
}
func (m mockStaticCDNStorage) Delete(ctx context.Context, key string) error { return nil }

// 场景 4：多租户隔离 + share_token 只读与敏感字段隐藏 + CDN 外链不被追加 share_token + OG Meta 保护
func TestPhase2E2E_MultiTenantIsolationShareTokenAndCDNSafety(t *testing.T) {
	env := newPhase2TestEnv(t, nil)
	seedFakeDem(t, env.store, 4001)

	clientA := newJarClient(t)
	clientB := newJarClient(t)
	visitor := newJarClient(t)

	devLogin(t, clientA, env.ts.URL, "tenant_a", "user", 0)
	devLogin(t, clientB, env.ts.URL, "tenant_b", "user", 0)

	cResp, cBody := doClientJSON(t, clientA, env.ts.URL, http.MethodPost, "/api/jobs", map[string]any{"match_id": 4001, "steam32_id": 400})
	if cResp.StatusCode != http.StatusOK {
		t.Fatalf("User A 下单失败: %d %v", cResp.StatusCode, cBody)
	}
	jobID := cBody["job_id"].(string)
	shareTok := cBody["share_token"].(string)
	if shareTok == "" {
		t.Fatal("创建任务响应缺少 share_token")
	}

	waitForJobStatus(t, env.store, jobID, StatusReadyToRender)
	claimReq, _ := http.NewRequest(http.MethodPost, env.ts.URL+"/api/worker/claim", nil)
	claimReq.Header.Set("X-Worker-ID", "gpu-alpha")
	cr, _ := http.DefaultClient.Do(claimReq)
	cr.Body.Close()
	upResp := uploadWorkerDone(t, env.ts.URL, jobID, "gpu-alpha", []byte("mp4-bytes-for-share"), []byte("jpg-bytes-for-share"))
	upResp.Body.Close()
	if upResp.StatusCode != http.StatusOK {
		t.Fatalf("上传成片失败: %d", upResp.StatusCode)
	}

	// 1. User B 列表不可见，GET/video/poster/DELETE 均返回 403
	listResp, _ := clientB.Get(env.ts.URL + "/api/jobs")
	listRaw, _ := io.ReadAll(listResp.Body)
	listResp.Body.Close()
	var listB []map[string]any
	_ = json.Unmarshal(listRaw, &listB)
	if len(listB) != 0 {
		t.Fatalf("User B 不应看到 User A 的任务: %v", listB)
	}
	for _, tc := range []struct{ method, p string }{
		{http.MethodGet, "/api/jobs/" + jobID},
		{http.MethodGet, "/api/jobs/" + jobID + "/video"},
		{http.MethodGet, "/api/jobs/" + jobID + "/poster"},
		{http.MethodDelete, "/api/jobs/" + jobID},
	} {
		r, _ := doClientJSON(t, clientB, env.ts.URL, tc.method, tc.p, nil)
		if r.StatusCode != http.StatusForbidden {
			t.Fatalf("User B 越权 %s %s 应返回 403，实际 %d", tc.method, tc.p, r.StatusCode)
		}
	}

	// 2. 分享访客携带 ?t=<share_token> 可只读访问详情与媒体，隐藏敏感计费/worker 字段，但 DELETE 仍返回 403
	vResp, vBody := doClientJSON(t, visitor, env.ts.URL, http.MethodGet, "/api/jobs/"+jobID+"?t="+url.QueryEscape(shareTok), nil)
	if vResp.StatusCode != http.StatusOK {
		t.Fatalf("分享访客读取任务失败: %d %v", vResp.StatusCode, vBody)
	}
	for _, hidden := range []string{"cost_credits", "billing_state", "worker_id", "user_id", "share_token"} {
		if _, exists := vBody[hidden]; exists {
			t.Fatalf("分享访客视图不得暴露敏感字段 %q: %v", hidden, vBody)
		}
	}
	wantVideo := "/api/jobs/" + jobID + "/video?share_token=" + shareTok
	wantPoster := "/api/jobs/" + jobID + "/poster?share_token=" + shareTok
	if vBody["video_url"] != wantVideo || vBody["poster_url"] != wantPoster {
		t.Fatalf("相对媒体路径应附加 ?share_token=，got video=%v poster=%v", vBody["video_url"], vBody["poster_url"])
	}
	vr, _ := visitor.Get(env.ts.URL + wantVideo)
	vr.Body.Close()
	if vr.StatusCode != http.StatusOK {
		t.Fatalf("分享访客拉流 /video 应 200，实际 %d", vr.StatusCode)
	}
	pr, _ := visitor.Get(env.ts.URL + wantPoster)
	pr.Body.Close()
	if pr.StatusCode != http.StatusOK {
		t.Fatalf("分享访客拉封面 /poster 应 200，实际 %d", pr.StatusCode)
	}
	delShareResp, _ := doClientJSON(t, visitor, env.ts.URL, http.MethodDelete, "/api/jobs/"+jobID+"?share_token="+url.QueryEscape(shareTok), nil)
	if delShareResp.StatusCode != http.StatusForbidden {
		t.Fatalf("携带 share_token 也不得删除任务（应 403），实际 %d", delShareResp.StatusCode)
	}

	// 3. /share/{id} OG Meta 保护：无 token 不泄露英雄/KDA，带合法 token 注入完整 OG Meta
	unauthShare, _ := visitor.Get(env.ts.URL + "/share/" + jobID)
	unauthHTML, _ := io.ReadAll(unauthShare.Body)
	unauthShare.Body.Close()
	if strings.Contains(string(unauthHTML), "齐天大圣") {
		t.Fatal("未携带 share_token 访问 /share/{id} 不得泄露任务英雄/KDA OG Meta")
	}
	authShare, _ := visitor.Get(env.ts.URL + "/share/" + jobID + "?t=" + url.QueryEscape(shareTok))
	authHTML, _ := io.ReadAll(authShare.Body)
	authShare.Body.Close()
	if !strings.Contains(string(authHTML), "齐天大圣 18/2/9") || !strings.Contains(string(authHTML), "og:title") {
		t.Fatalf("携带合法 ?t= 访问 /share/{id} 应注入英雄 KDA OG Meta，实际: %s", string(authHTML))
	}

	// 4. 外链静态 CDN URL 安全：绝不追加 ?share_token=
	env.srv.Storage = mockStaticCDNStorage{cdnBase: "https://cdn.dotamoment.example"}
	env.srv.StorageConfig = storage.Config{
		Backend: storage.BackendS3,
		S3:      storage.S3Config{PublicBaseURL: "https://cdn.dotamoment.example"},
	}
	cdnResp, cdnBody := doClientJSON(t, visitor, env.ts.URL, http.MethodGet, "/api/jobs/"+jobID+"?t="+url.QueryEscape(shareTok), nil)
	if cdnResp.StatusCode != http.StatusOK {
		t.Fatalf("CDN 模式分享读取失败: %d %v", cdnResp.StatusCode, cdnBody)
	}
	vURL, _ := cdnBody["video_url"].(string)
	pURL, _ := cdnBody["poster_url"].(string)
	if !strings.HasPrefix(vURL, "https://cdn.dotamoment.example/") || strings.Contains(vURL, "share_token") {
		t.Fatalf("静态 CDN video_url 不得附加 share_token: %q", vURL)
	}
	if !strings.HasPrefix(pURL, "https://cdn.dotamoment.example/") || strings.Contains(pURL, "share_token") {
		t.Fatalf("静态 CDN poster_url 不得附加 share_token: %q", pURL)
	}
}

// 场景 5：沙箱购买创作者月卡 -> 全特效 0 扣点 + priority=10 优先于普通任务被 Worker 领取 + Admin 鉴权与调账
func TestPhase2E2E_SandboxMonthlyPassPriorityAndAdmin(t *testing.T) {
	env := newPhase2TestEnv(t, nil)
	seedFakeDem(t, env.store, 5001)
	seedFakeDem(t, env.store, 5002)

	regularClient := newJarClient(t)
	vipClient := newJarClient(t)
	adminClient := newJarClient(t)
	guestClient := newJarClient(t)

	regUID := devLogin(t, regularClient, env.ts.URL, "regular_user", "user", 0)
	vipUID := devLogin(t, vipClient, env.ts.URL, "vip_creator", "user", 0)
	devLogin(t, adminClient, env.ts.URL, "ops_admin", "admin", 0)

	// 1. VIP 用户通过沙箱购买创作者月卡
	ordResp, ordBody := doClientJSON(t, vipClient, env.ts.URL, http.MethodPost, "/api/billing/orders", map[string]any{
		"sku": "sub_creator_monthly", "channel": "sandbox",
	})
	if ordResp.StatusCode != http.StatusOK {
		t.Fatalf("创建月卡订单失败: %d %v", ordResp.StatusCode, ordBody)
	}
	ordObj := ordBody["order"].(map[string]any)
	orderNo := ordObj["order_no"].(string)

	payResp, payBody := doClientJSON(t, vipClient, env.ts.URL, http.MethodPost, "/api/billing/sandbox/pay/"+orderNo, nil)
	if payResp.StatusCode != http.StatusOK || payBody["ok"] != true {
		t.Fatalf("沙箱模拟支付失败: %d %v", payResp.StatusCode, payBody)
	}

	// 2. 普通用户先提交任务（priority=5, cost_credits=10）
	rReg, bReg := doClientJSON(t, regularClient, env.ts.URL, http.MethodPost, "/api/jobs", map[string]any{
		"match_id": 5001, "steam32_id": 501,
	})
	if rReg.StatusCode != http.StatusOK || bReg["priority"] != float64(5) || bReg["cost_credits"] != float64(10) {
		t.Fatalf("普通用户任务不符: %d %v", rReg.StatusCode, bReg)
	}
	regJobID := bReg["job_id"].(string)
	waitForJobStatus(t, env.store, regJobID, StatusReadyToRender)

	// 3. 月卡用户后提交 1080p60 + 去水印 + 自定义角标任务 -> cost_credits=0, billing_state=sub_quota, priority=10
	rVIP, bVIP := doClientJSON(t, vipClient, env.ts.URL, http.MethodPost, "/api/jobs", map[string]any{
		"match_id": 5002, "steam32_id": 502, "quality": "high", "watermark": false, "custom_tag": "月卡主播",
	})
	if rVIP.StatusCode != http.StatusOK || bVIP["cost_credits"] != float64(0) || bVIP["billing_state"] != BillingStateSubQuota || bVIP["priority"] != float64(10) {
		t.Fatalf("月卡全特效任务应 0 扣点且 priority=10: status=%d body=%v", rVIP.StatusCode, bVIP)
	}
	vipJobID := bVIP["job_id"].(string)
	waitForJobStatus(t, env.store, vipJobID, StatusReadyToRender)

	// 4. Worker 领取：尽管月卡任务后提交，priority=10 必须优先于 priority=5 被领取！
	claim1Resp, claim1Body := doClientJSON(t, http.DefaultClient, env.ts.URL, http.MethodPost, "/api/worker/claim", nil)
	if claim1Resp.StatusCode != http.StatusOK || claim1Body["job_id"] != vipJobID {
		t.Fatalf("Worker 应优先领取月卡 VIP 任务 %s，实际领取 %v", vipJobID, claim1Body)
	}
	claim2Resp, claim2Body := doClientJSON(t, http.DefaultClient, env.ts.URL, http.MethodPost, "/api/worker/claim", nil)
	if claim2Resp.StatusCode != http.StatusOK || claim2Body["job_id"] != regJobID {
		t.Fatalf("Worker 第 2 次应领取普通任务 %s，实际 %v", regJobID, claim2Body)
	}

	// 5. Admin 鉴权与闭环验证（未登录 401、普通用户 403、管理员 200，验证 AUTH_ENABLED=1 下忽略 devOpen）
	if r, _ := doClientJSON(t, guestClient, env.ts.URL, http.MethodGet, "/api/admin/overview", nil); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("未登录访问 /api/admin/overview 应 401，实际 %d", r.StatusCode)
	}
	if r, _ := doClientJSON(t, regularClient, env.ts.URL, http.MethodGet, "/api/admin/overview", nil); r.StatusCode != http.StatusForbidden {
		t.Fatalf("普通用户访问 /api/admin/overview 应 403，实际 %d", r.StatusCode)
	}
	ovResp, ovBody := doClientJSON(t, adminClient, env.ts.URL, http.MethodGet, "/api/admin/overview", nil)
	if ovResp.StatusCode != http.StatusOK || ovBody["active_subs"] != float64(1) || ovBody["paid_orders_total"] != float64(1) || ovBody["revenue_fen_total"] != float64(3990) {
		t.Fatalf("管理员概览统计不符: status=%d body=%v", ovResp.StatusCode, ovBody)
	}
	// 管理员调账 + 幂等重放 + 负余额拦截
	adj1, adj1Body := doClientJSON(t, adminClient, env.ts.URL, http.MethodPost, "/api/admin/users/"+regUID+"/credits", map[string]any{
		"delta": 50, "reason": "运营补偿", "idempotency_key": "e2e_adj_1",
	})
	if adj1.StatusCode != http.StatusOK || adj1Body["balance"] != float64(60) {
		t.Fatalf("管理员调账 +50 后余额应为 60 (20-10+50)，实际 status=%d body=%v", adj1.StatusCode, adj1Body)
	}
	adjReplay, adjReplayBody := doClientJSON(t, adminClient, env.ts.URL, http.MethodPost, "/api/admin/users/"+regUID+"/credits", map[string]any{
		"delta": 50, "reason": "运营补偿", "idempotency_key": "e2e_adj_1",
	})
	if adjReplay.StatusCode != http.StatusOK || adjReplayBody["balance"] != float64(60) {
		t.Fatalf("同幂等键重放不得重复加分: status=%d body=%v", adjReplay.StatusCode, adjReplayBody)
	}
	adjNeg, _ := doClientJSON(t, adminClient, env.ts.URL, http.MethodPost, "/api/admin/users/"+vipUID+"/credits", map[string]any{
		"delta": -9999, "reason": "非法超扣",
	})
	if adjNeg.StatusCode != http.StatusBadRequest {
		t.Fatalf("扣为负值应返回 400，实际 %d", adjNeg.StatusCode)
	}
}

// 场景 6：SPA 嵌入路由 + /assets/* 强缓存与目录/穿越拦截 + /share/{id} OG Meta + 未知 /api/* 404 JSON
func TestPhase2E2E_SPAAndAssetsAnd404JSON(t *testing.T) {
	env := newPhase2TestEnv(t, nil)
	if env.srv.WebFS == nil {
		t.Fatal("web.DistFS() 应已构建并嵌入")
	}

	// 1. SPA 页面路由（含尾斜杠与任意未知前端路由）均返回 200 HTML + Cache-Control: no-cache，
	//    同时验证 Go 1.22 ServeMux 通配兜底不与 /{$}、/api/、/assets/、/share/{id} 冲突 panic。
	for _, route := range []string{
		"/", "/studio", "/studio/", "/jobs", "/jobs/",
		"/billing", "/billing/", "/settings", "/settings/", "/admin", "/admin/",
		"/unknown-spa-page", "/nested/unknown/route/", "/share/extra/segment",
	} {
		resp, err := http.Get(env.ts.URL + route)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s 应返回 200，实际 %d", route, resp.StatusCode)
		}
		if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") {
			t.Fatalf("GET %s 应返回 text/html，实际 %q", route, resp.Header.Get("Content-Type"))
		}
		if cc := resp.Header.Get("Cache-Control"); cc != "no-cache" {
			t.Fatalf("GET %s Cache-Control 应为 no-cache，实际 %q", route, cc)
		}
		if !strings.Contains(string(raw), `id="root"`) {
			t.Fatalf("GET %s 应返回 React SPA 入口 HTML", route)
		}
	}

	// 1b. /healthz 与 /readyz 仍优先命中健康检查 JSON，不被 SPA 兜底吞掉；非 GET 未知路径返回 404
	for _, hp := range []string{"/healthz", "/readyz"} {
		r, err := http.Get(env.ts.URL + hp)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode != http.StatusOK || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			t.Fatalf("GET %s 应返回 200 JSON，实际 status=%d ct=%q", hp, r.StatusCode, r.Header.Get("Content-Type"))
		}
	}
	postUnknown, err := http.Post(env.ts.URL+"/unknown-spa-page", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	postUnknown.Body.Close()
	if postUnknown.StatusCode != http.StatusNotFound {
		t.Fatalf("POST /unknown-spa-page 应返回 404，实际 %d", postUnknown.StatusCode)
	}

	// 2. 探测 web.DistFS() 中的真实构建资源文件，验证 200 + immutable 强缓存头（且不含 Set-Cookie）
	entries, err := fs.ReadDir(env.srv.WebFS, "assets")
	if err != nil || len(entries) == 0 {
		t.Fatalf("web/dist/assets 应包含构建产物: err=%v len=%d", err, len(entries))
	}
	assetName := ""
	for _, e := range entries {
		if !e.IsDir() {
			assetName = e.Name()
			break
		}
	}
	if assetName == "" {
		t.Fatal("未找到 assets 下的常规文件")
	}
	assetResp, err := http.Get(env.ts.URL + "/assets/" + path.Base(assetName))
	if err != nil {
		t.Fatal(err)
	}
	assetBody, _ := io.ReadAll(assetResp.Body)
	assetResp.Body.Close()
	if assetResp.StatusCode != http.StatusOK || len(assetBody) == 0 {
		t.Fatalf("GET /assets/%s 应返回 200 非空文件，实际 %d len=%d", assetName, assetResp.StatusCode, len(assetBody))
	}
	if cc := assetResp.Header.Get("Cache-Control"); !strings.Contains(cc, "immutable") {
		t.Fatalf("GET /assets/%s 应带 immutable 缓存头，实际 %q", assetName, cc)
	}
	if sc := assetResp.Header.Get("Set-Cookie"); sc != "" {
		t.Fatalf("静态资源响应不应携带 Set-Cookie，实际 %q", sc)
	}

	// 3. /assets/ 目录浏览、不存在文件、路径穿越一律 404 且绝不设 immutable 头
	for _, badAsset := range []string{"/assets/", "/assets/nonexistent-hash.js", "/assets/..%2Findex.html"} {
		r, err := http.Get(env.ts.URL + badAsset)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode != http.StatusNotFound {
			t.Fatalf("GET %s 应返回 404，实际 %d", badAsset, r.StatusCode)
		}
		if cc := r.Header.Get("Cache-Control"); strings.Contains(cc, "immutable") {
			t.Fatalf("404 静态资源不得设置 immutable 缓存头: %q", cc)
		}
	}

	// 4. 任意 HTTP Method 的未知 /api/* 路径返回 404 JSON
	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		req, _ := http.NewRequest(method, env.ts.URL+"/api/nonexistent/path", nil)
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(r.Body)
		r.Body.Close()
		if r.StatusCode != http.StatusNotFound || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			t.Fatalf("%s /api/nonexistent/path 应返回 404 JSON，实际 status=%d ct=%q body=%s",
				method, r.StatusCode, r.Header.Get("Content-Type"), string(raw))
		}
	}
}

package jobs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/j9kkk/dotamoment/internal/analytics"
	"github.com/j9kkk/dotamoment/internal/analyzer"
	"github.com/j9kkk/dotamoment/internal/auth"
	"github.com/j9kkk/dotamoment/internal/billing"
	"github.com/j9kkk/dotamoment/internal/notify"
	"github.com/j9kkk/dotamoment/internal/payment"
	"github.com/j9kkk/dotamoment/internal/replay"
	"github.com/j9kkk/dotamoment/web"
)

type testNotifyIdentityAdapter struct{}

func (testNotifyIdentityAdapter) Caller(r *http.Request) notify.CallerInfo {
	id := auth.IdentityFromContext(r.Context())
	if !id.Authenticated || id.User == nil {
		return notify.CallerInfo{}
	}
	return notify.CallerInfo{
		UserID:        id.User.ID,
		Role:          id.User.Role,
		MPOpenID:      id.User.WeChatMPOpenID,
		Authenticated: true,
	}
}

type testNotifyJobLookupAdapter struct {
	store *Store
}

func (a testNotifyJobLookupAdapter) GetJobSummary(jobID string) (*notify.JobSummary, error) {
	job, err := a.store.Get(jobID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, notify.ErrJobNotFound
		}
		return nil, err
	}
	return &notify.JobSummary{
		JobID:      job.ID,
		UserID:     job.UserID,
		Status:     job.Status,
		ShareToken: job.ShareToken,
	}, nil
}

type testAnalyticsIdentityAdapter struct{}

func (testAnalyticsIdentityAdapter) Caller(r *http.Request) analytics.CallerInfo {
	id := auth.IdentityFromContext(r.Context())
	info := analytics.CallerInfo{
		GuestID:       id.GuestID,
		Authenticated: id.Authenticated && id.User != nil,
	}
	if id.Authenticated && id.User != nil {
		info.UserID = id.User.ID
		info.Role = id.User.Role
	}
	return info
}

type phase3TestEnv struct {
	srv            *Server
	ts             *httptest.Server
	store          *Store
	authStore      *auth.Store
	billingStore   *billing.Store
	payStore       *payment.Store
	paySvc         *payment.Service
	notifyStore    *notify.Store
	sandboxSender  *notify.SandboxSender
	dispatcher     *notify.Dispatcher
	analyticsStore *analytics.Store
	reaper         *Reaper
}

func newPhase3TestEnv(
	t *testing.T,
	parseFn func(string, analyzer.Options) (*analyzer.Highlights, error),
	rateCfg *RateLimitConfig,
) *phase3TestEnv {
	t.Helper()
	store := newTestStore(t)

	authCfg := auth.Config{
		Enabled:           true,
		SessionSecret:     "phase3-e2e-test-secret-32-bytes-long",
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
	notifyCfg := notify.Config{
		Provider:             notify.ProviderSandbox,
		MiniProgramState:     notify.DefaultMiniProgramState,
		SendTimeout:          5 * time.Second,
		MaxConcurrency:       4,
		ModerationEnabled:    true,
		ModerationExtraWords: []string{"自定义禁词"},
		WeChatMsgSecCheck:    false,
		ModerationFailOpen:   true,
	}
	analyticsCfg := analytics.Config{
		RetentionDays: 90,
		PruneInterval: time.Hour,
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
	notifyStore, err := notify.NewStore(store.DB())
	if err != nil {
		t.Fatal(err)
	}
	sandboxSender := notify.NewSandboxSender(slog.Default())
	dispatcher := notify.NewDispatcher(notifyStore, sandboxSender, notifyCfg, slog.Default())
	moderator := notify.NewModerator(notifyCfg, nil, slog.Default())

	analyticsStore, err := analytics.NewStore(store.DB(), analyticsCfg)
	if err != nil {
		t.Fatal(err)
	}

	store.SetLifecycleHooks(NewBillingLifecycleHooks(authStore, billingStore))

	srv := NewServer(store, web.SPAIndexHTML)
	if distFS, ok := web.DistFS(); ok {
		srv.WebFS = distFS
	}
	srv.OpenDota = &replay.Client{BaseURL: "http://127.0.0.1:1/api"}
	srv.TemplatesDir = ""
	srv.PublicBaseURL = "https://dotamoment.test"
	if rateCfg != nil {
		srv.RateLimiter = NewRateLimiter(*rateCfg)
	}

	if parseFn != nil {
		srv.parseFile = parseFn
	} else {
		srv.parseFile = func(p string, opts analyzer.Options) (*analyzer.Highlights, error) {
			return &analyzer.Highlights{
				MatchID: opts.MatchID, Steam32ID: opts.Steam32ID, PlayerSlot: 0,
				HeroName: "npc_dota_hero_nevermore", HeroCN: "影魔",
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
		PaymentProvider:     gw.Name(),
		NotifyProvider:      dispatcher.Provider(),
		SubscribeTemplateID: dispatcher.DefaultTemplateID(),
		RewardInviter:       pricingCfg.ReferralInviterCredits,
		RewardInvitee:       pricingCfg.ReferralInviteeCredits,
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
		OnUserRegistered: func(ctx context.Context, userID, clientType string) {
			src := analytics.SourceWeb
			if clientType == auth.ClientTypeMiniprogram {
				src = analytics.SourceMiniprogram
			}
			_ = analyticsStore.RecordServerEvent(analytics.Event{
				EventName: analytics.EventRegister,
				UserID:    userID,
				Source:    src,
				Meta:      map[string]any{"client_type": clientType},
			})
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
	paySvc.SetOnOrderPaid(func(order *payment.Order) {
		if order == nil {
			return
		}
		src := analytics.SourceWeb
		if strings.EqualFold(strings.TrimSpace(order.Channel), payment.ChannelJSAPI) {
			src = analytics.SourceMiniprogram
		}
		tplID, _ := analyticsStore.LastSubmitTemplateForUser(order.UserID)
		_ = analyticsStore.RecordServerEvent(analytics.Event{
			EventName:  analytics.EventOrderPaid,
			UserID:     order.UserID,
			Source:     src,
			TemplateID: tplID,
			Meta: map[string]any{
				"order_no":   order.OrderNo,
				"sku":        order.SKU,
				"amount_fen": order.AmountFen,
				"channel":    order.Channel,
			},
		})
	})
	payHandlers := payment.NewHandlers(paySvc, idAdapter)
	adminHandlers := payment.NewAdminHandlers(
		&testAdminBackend{jobStore: store, authStore: authStore, billingStore: billingStore, workers: srv.Workers},
		payStore,
		idAdapter,
		true,
		true,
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
	srv.Moderator = moderator
	srv.NotifyHandlers = notify.NewHandlers(notifyStore, testNotifyJobLookupAdapter{store: store}, testNotifyIdentityAdapter{}, notifyCfg)
	srv.NotifyDispatcher = dispatcher
	srv.AnalyticsStore = analyticsStore
	srv.AnalyticsHandlers = analytics.NewHandlers(analyticsStore, testAnalyticsIdentityAdapter{}, true, true)

	reaperCfg := DefaultReaperConfig()
	reaperCfg.RenderLeaseTimeout = 180 * time.Second
	reaperCfg.AnalyzeTimeout = 900 * time.Second
	reaperCfg.MaxRetries = 1
	reaper := NewReaper(store, reaperCfg)
	reaper.SetFinishMutex(srv.FinishMutex())
	reaper.SetOnJobFailed(srv.OnJobTerminalFailed)

	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() {
		ts.Close()
		dispatcher.Close()
	})

	return &phase3TestEnv{
		srv:            srv,
		ts:             ts,
		store:          store,
		authStore:      authStore,
		billingStore:   billingStore,
		payStore:       payStore,
		paySvc:         paySvc,
		notifyStore:    notifyStore,
		sandboxSender:  sandboxSender,
		dispatcher:     dispatcher,
		analyticsStore: analyticsStore,
		reaper:         reaper,
	}
}

func doClientJSONWithHeaders(
	t *testing.T,
	client *http.Client,
	baseURL, method, reqPath string,
	payload any,
	headers map[string]string,
) (*http.Response, map[string]any) {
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
	for k, v := range headers {
		req.Header.Set(k, v)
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

func TestPhase3E2E_SubscribePushOnDone(t *testing.T) {
	env := newPhase3TestEnv(t, nil, nil)
	client := newJarClient(t)

	// 1. 验证 GET /api/auth/me 向后兼容暴露 notify_provider 与 subscribe_template_id
	meResp, meBody := doClientJSON(t, client, env.ts.URL, http.MethodGet, "/api/auth/me", nil)
	if meResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/auth/me expected 200, got %d", meResp.StatusCode)
	}
	features, _ := meBody["features"].(map[string]any)
	if features["notify_provider"] != notify.ProviderSandbox {
		t.Fatalf("expected notify_provider=sandbox, got %v", features["notify_provider"])
	}
	if features["subscribe_template_id"] != notify.DefaultSandboxTemplateID {
		t.Fatalf("expected subscribe_template_id=%s, got %v", notify.DefaultSandboxTemplateID, features["subscribe_template_id"])
	}

	// 2. 登录并创建任务
	devLogin(t, client, env.ts.URL, "alice_sub", "user", 50)
	seedFakeDem(t, env.store, 900101)

	createResp, createBody := doClientJSON(t, client, env.ts.URL, http.MethodPost, "/api/jobs", map[string]any{
		"match_id":    900101,
		"steam32_id":  123456,
		"template_id": "esports-clean-16x9",
	})
	if createResp.StatusCode != http.StatusOK {
		t.Fatalf("create job failed: status=%d body=%v", createResp.StatusCode, createBody)
	}
	jobID, _ := createBody["job_id"].(string)
	shareToken, _ := createBody["share_token"].(string)
	waitForJobStatus(t, env.store, jobID, StatusReadyToRender)

	// 3. 订阅该任务终态通知
	subResp, subBody := doClientJSON(t, client, env.ts.URL, http.MethodPost, "/api/jobs/"+jobID+"/subscribe", map[string]any{
		"mock_openid": "openid_alice_mp",
	})
	if subResp.StatusCode != http.StatusOK {
		t.Fatalf("subscribe job failed: status=%d body=%v", subResp.StatusCode, subBody)
	}
	expectedPagePath := "pages/share/index?id=" + jobID + "&t=" + shareToken
	if subBody["status"] != notify.SubStatusPending || subBody["page_path"] != expectedPagePath {
		t.Fatalf("unexpected subscribe response: %v", subBody)
	}

	// 4. Worker 领取并上报 done
	claimReq, _ := http.NewRequest(http.MethodPost, env.ts.URL+"/api/worker/claim", nil)
	claimReq.Header.Set("X-Worker-ID", "gpu-phase3-1")
	claimResp, err := http.DefaultClient.Do(claimReq)
	if err != nil || claimResp.StatusCode != http.StatusOK {
		t.Fatalf("worker claim failed: err=%v resp=%v", err, claimResp)
	}
	claimResp.Body.Close()

	doneResp := uploadWorkerDone(t, env.ts.URL, jobID, "gpu-phase3-1", []byte("fake-mp4-data"), []byte("fake-jpg"))
	doneResp.Body.Close()
	if doneResp.StatusCode != http.StatusOK {
		t.Fatalf("worker done upload failed: status=%d", doneResp.StatusCode)
	}

	// 5. 等待异步派发完成并校验 SandboxSender 与数据库状态
	env.dispatcher.Wait()
	records := env.sandboxSender.Records()
	if len(records) != 1 {
		t.Fatalf("expected 1 sandbox notification, got %d", len(records))
	}
	msg := records[0]
	if msg.ToUser != "openid_alice_mp" {
		t.Fatalf("expected touser=openid_alice_mp, got %q", msg.ToUser)
	}
	if msg.Page != expectedPagePath {
		t.Fatalf("expected page=%q, got %q", expectedPagePath, msg.Page)
	}
	if !strings.Contains(msg.Data["thing1"].Value, "影魔") {
		t.Fatalf("expected thing1 to contain hero 影魔, got %q", msg.Data["thing1"].Value)
	}
	if msg.Data["phrase2"].Value != "已生成" {
		t.Fatalf("expected phrase2=已生成, got %q", msg.Data["phrase2"].Value)
	}
	if !strings.Contains(msg.Data["thing3"].Value, "18/2/9") {
		t.Fatalf("expected thing3 to contain KDA 18/2/9, got %q", msg.Data["thing3"].Value)
	}

	var dbStatus string
	if err := env.store.DB().QueryRow(`SELECT status FROM job_subscriptions WHERE job_id = ?`, jobID).Scan(&dbStatus); err != nil {
		t.Fatalf("query job_subscriptions failed: %v", err)
	}
	if dbStatus != notify.SubStatusSent {
		t.Fatalf("expected job_subscriptions.status == sent, got %q", dbStatus)
	}

	// 6. 已完成任务再次订阅返回 409 JOB_ALREADY_TERMINAL
	againResp, againBody := doClientJSON(t, client, env.ts.URL, http.MethodPost, "/api/jobs/"+jobID+"/subscribe", map[string]any{})
	if againResp.StatusCode != http.StatusConflict || againBody["code"] != "JOB_ALREADY_TERMINAL" {
		t.Fatalf("expected 409 JOB_ALREADY_TERMINAL for done job, got %d %v", againResp.StatusCode, againBody)
	}
}

func TestPhase3E2E_FailurePushAllThreePaths(t *testing.T) {
	// Path 1: analyze SetError failure
	t.Run("analyze_set_error", func(t *testing.T) {
		gate := make(chan struct{})
		parseStarted := make(chan struct{}, 1)
		env := newPhase3TestEnv(t, func(p string, opts analyzer.Options) (*analyzer.Highlights, error) {
			select {
			case parseStarted <- struct{}{}:
			default:
			}
			<-gate
			return nil, errors.New("corrupt demo header")
		}, nil)
		client := newJarClient(t)
		devLogin(t, client, env.ts.URL, "bob_analyze_fail", "user", 50)
		seedFakeDem(t, env.store, 900201)

		createResp, createBody := doClientJSON(t, client, env.ts.URL, http.MethodPost, "/api/jobs", map[string]any{
			"match_id":    900201,
			"steam32_id":  123456,
			"template_id": "esports-clean-16x9",
		})
		if createResp.StatusCode != http.StatusOK {
			t.Fatalf("create job failed: %d %v", createResp.StatusCode, createBody)
		}
		jobID, _ := createBody["job_id"].(string)

		<-parseStarted
		subResp, subBody := doClientJSON(t, client, env.ts.URL, http.MethodPost, "/api/jobs/"+jobID+"/subscribe", map[string]any{})
		if subResp.StatusCode != http.StatusOK {
			t.Fatalf("subscribe during analyzing failed: %d %v", subResp.StatusCode, subBody)
		}

		// 放行 analyze 使其进入 SetError 失败分支
		close(gate)
		waitForJobStatus(t, env.store, jobID, StatusFailed)
		env.dispatcher.Wait()

		records := env.sandboxSender.Records()
		if len(records) != 1 {
			t.Fatalf("expected 1 analyze failure push, got %d", len(records))
		}
		if records[0].Data["phrase2"].Value != "生成失败" {
			t.Fatalf("expected phrase2=生成失败, got %q", records[0].Data["phrase2"].Value)
		}
		var dbStatus string
		if err := env.store.DB().QueryRow(`SELECT status FROM job_subscriptions WHERE job_id = ?`, jobID).Scan(&dbStatus); err != nil {
			t.Fatal(err)
		}
		if dbStatus != notify.SubStatusSent {
			t.Fatalf("expected sent status after analyze failure push, got %q", dbStatus)
		}
	})

	// Path 2: worker result=failed (application/x-www-form-urlencoded)
	t.Run("worker_result_failed", func(t *testing.T) {
		env := newPhase3TestEnv(t, nil, nil)
		client := newJarClient(t)
		devLogin(t, client, env.ts.URL, "bob_worker_fail", "user", 50)
		seedFakeDem(t, env.store, 900202)

		createResp, createBody := doClientJSON(t, client, env.ts.URL, http.MethodPost, "/api/jobs", map[string]any{
			"match_id":    900202,
			"steam32_id":  123456,
			"template_id": "esports-clean-16x9",
		})
		if createResp.StatusCode != http.StatusOK {
			t.Fatalf("create job failed: %d %v", createResp.StatusCode, createBody)
		}
		jobID, _ := createBody["job_id"].(string)
		waitForJobStatus(t, env.store, jobID, StatusReadyToRender)

		subResp, _ := doClientJSON(t, client, env.ts.URL, http.MethodPost, "/api/jobs/"+jobID+"/subscribe", map[string]any{})
		if subResp.StatusCode != http.StatusOK {
			t.Fatalf("subscribe failed: %d", subResp.StatusCode)
		}

		claimReq, _ := http.NewRequest(http.MethodPost, env.ts.URL+"/api/worker/claim", nil)
		claimReq.Header.Set("X-Worker-ID", "gpu-fail-1")
		claimResp, err := http.DefaultClient.Do(claimReq)
		if err != nil || claimResp.StatusCode != http.StatusOK {
			t.Fatalf("claim failed: %v %v", err, claimResp)
		}
		claimResp.Body.Close()

		form := url.Values{}
		form.Set("status", StatusFailed)
		form.Set("reason", "GPU 渲染超时")
		failReq, _ := http.NewRequest(http.MethodPost, env.ts.URL+"/api/worker/jobs/"+jobID+"/result", strings.NewReader(form.Encode()))
		failReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		failReq.Header.Set("X-Worker-ID", "gpu-fail-1")
		failResp, err := http.DefaultClient.Do(failReq)
		if err != nil || failResp.StatusCode != http.StatusOK {
			t.Fatalf("worker failed result upload error: %v %v", err, failResp)
		}
		failResp.Body.Close()

		env.dispatcher.Wait()
		records := env.sandboxSender.Records()
		if len(records) != 1 {
			t.Fatalf("expected 1 worker failure push, got %d", len(records))
		}
		if records[0].Data["phrase2"].Value != "生成失败" || !strings.Contains(records[0].Data["thing3"].Value, "GPU 渲染超时") {
			t.Fatalf("unexpected worker failure notification: %+v", records[0].Data)
		}
		var dbStatus string
		if err := env.store.DB().QueryRow(`SELECT status FROM job_subscriptions WHERE job_id = ?`, jobID).Scan(&dbStatus); err != nil {
			t.Fatal(err)
		}
		if dbStatus != notify.SubStatusSent {
			t.Fatalf("expected sent status after worker failure push, got %q", dbStatus)
		}
	})

	// Path 3: Reaper terminal timeout (first scan requeues with 0 pushes; second scan terminally fails and fires push)
	t.Run("reaper_terminal_timeout", func(t *testing.T) {
		env := newPhase3TestEnv(t, nil, nil)
		client := newJarClient(t)
		devLogin(t, client, env.ts.URL, "bob_reaper_fail", "user", 50)
		seedFakeDem(t, env.store, 900203)

		createResp, createBody := doClientJSON(t, client, env.ts.URL, http.MethodPost, "/api/jobs", map[string]any{
			"match_id":    900203,
			"steam32_id":  123456,
			"template_id": "esports-clean-16x9",
		})
		if createResp.StatusCode != http.StatusOK {
			t.Fatalf("create job failed: %d %v", createResp.StatusCode, createBody)
		}
		jobID, _ := createBody["job_id"].(string)
		waitForJobStatus(t, env.store, jobID, StatusReadyToRender)

		subResp, _ := doClientJSON(t, client, env.ts.URL, http.MethodPost, "/api/jobs/"+jobID+"/subscribe", map[string]any{})
		if subResp.StatusCode != http.StatusOK {
			t.Fatalf("subscribe failed: %d", subResp.StatusCode)
		}

		// 第一次领取并超时 -> 重排，不应发送失败推送
		if _, err := env.store.ClaimNextWithWorkerID("gpu-dead-1"); err != nil {
			t.Fatal(err)
		}
		now := time.Now()
		env.reaper.nowFunc = func() time.Time { return now }
		if _, err := env.store.DB().Exec(`UPDATE jobs SET updated_at = ? WHERE id = ?`, now.Add(-200*time.Second).Unix(), jobID); err != nil {
			t.Fatal(err)
		}
		rep1, err := env.reaper.RunOnce(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if rep1.RenderRequeued != 1 || rep1.RenderFailed != 0 {
			t.Fatalf("expected requeue on first timeout, got %+v", rep1)
		}
		env.dispatcher.Wait()
		if got := len(env.sandboxSender.Records()); got != 0 {
			t.Fatalf("requeue must NOT send failure push, got %d", got)
		}

		// 第二次领取并超时 -> 超过 MaxRetries=1 进入终态失败并触发推送
		if _, err := env.store.ClaimNextWithWorkerID("gpu-dead-2"); err != nil {
			t.Fatal(err)
		}
		if _, err := env.store.DB().Exec(`UPDATE jobs SET updated_at = ? WHERE id = ?`, now.Add(-200*time.Second).Unix(), jobID); err != nil {
			t.Fatal(err)
		}
		rep2, err := env.reaper.RunOnce(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if rep2.RenderFailed != 1 {
			t.Fatalf("expected terminal render failure on second timeout, got %+v", rep2)
		}
		env.dispatcher.Wait()

		records := env.sandboxSender.Records()
		if len(records) != 1 {
			t.Fatalf("expected 1 reaper failure push, got %d", len(records))
		}
		if records[0].Data["phrase2"].Value != "生成失败" {
			t.Fatalf("expected phrase2=生成失败, got %q", records[0].Data["phrase2"].Value)
		}
		var dbStatus string
		if err := env.store.DB().QueryRow(`SELECT status FROM job_subscriptions WHERE job_id = ?`, jobID).Scan(&dbStatus); err != nil {
			t.Fatal(err)
		}
		if dbStatus != notify.SubStatusSent {
			t.Fatalf("expected sent status after reaper failure push, got %q", dbStatus)
		}
	})
}

func TestPhase3E2E_ContentModerationCustomTag(t *testing.T) {
	env := newPhase3TestEnv(t, nil, nil)
	client := newJarClient(t)

	// 注册后新手 20 + dev 初始 30 = 50 积分
	uid := devLogin(t, client, env.ts.URL, "charlie_mod", "user", 30)
	accBefore, err := env.billingStore.GetAccount(uid)
	if err != nil {
		t.Fatal(err)
	}
	if accBefore.Balance != 50 || accBefore.Frozen != 0 {
		t.Fatalf("expected initial balance=50 frozen=0, got %+v", accBefore)
	}
	seedFakeDem(t, env.store, 900301)

	// 1. 提交违规角标（插符绕过、英文大小写、扩展敏感词）均返回 400 CONTENT_UNSAFE 且 0 扣点、不建任务
	for _, badTag := range []string{"赌*博 平台", "VIP CaSiNo", "测试自定义禁词"} {
		resp, body := doClientJSON(t, client, env.ts.URL, http.MethodPost, "/api/jobs", map[string]any{
			"match_id":    900301,
			"steam32_id":  123456,
			"template_id": "esports-clean-16x9",
			"custom_tag":  badTag,
		})
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("bad tag %q expected 400, got %d body=%v", badTag, resp.StatusCode, body)
		}
		if body["code"] != notify.CodeContentUnsafe {
			t.Fatalf("bad tag %q expected code=%s, got %v", badTag, notify.CodeContentUnsafe, body["code"])
		}
	}

	accAfterBad, _ := env.billingStore.GetAccount(uid)
	if accAfterBad.Balance != 50 || accAfterBad.Frozen != 0 {
		t.Fatalf("unsafe custom_tag must charge 0 credits, got %+v", accAfterBad)
	}
	jobsList, err := env.store.ListByUser(uid, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobsList) != 0 {
		t.Fatalf("unsafe custom_tag must create 0 jobs, got %d", len(jobsList))
	}

	// 2. 正常中英文电竞角标放行建单并正确冻结积分
	okResp, okBody := doClientJSON(t, client, env.ts.URL, http.MethodPost, "/api/jobs", map[string]any{
		"match_id":    900301,
		"steam32_id":  123456,
		"template_id": "esports-clean-16x9",
		"custom_tag":  "天梯9000分 SF教学",
	})
	if okResp.StatusCode != http.StatusOK {
		t.Fatalf("safe custom_tag expected 200, got %d body=%v", okResp.StatusCode, okBody)
	}
	jobID, _ := okBody["job_id"].(string)
	waitForJobStatus(t, env.store, jobID, StatusReadyToRender)

	accAfterOK, _ := env.billingStore.GetAccount(uid)
	if accAfterOK.Frozen <= 0 {
		t.Fatalf("safe custom_tag job should freeze credits, got %+v", accAfterOK)
	}
}

func TestPhase3E2E_FullSevenStepFunnelAndAttribution(t *testing.T) {
	env := newPhase3TestEnv(t, nil, nil)
	adminClient := newJarClient(t)
	userClient := newJarClient(t)

	// 1. 登录管理员与普通用户（触发服务端权威 register 事件）
	devLogin(t, adminClient, env.ts.URL, "funnel_admin", "admin", 0)
	devLogin(t, userClient, env.ts.URL, "funnel_player", "user", 50)
	// 重复登录同一账号不应重复产生 register 事件
	devLogin(t, userClient, env.ts.URL, "funnel_player", "user", 0)

	// 2. 上报客户端白名单事件：page_view + recent_lookup
	ingestResp, ingestBody := doClientJSON(t, userClient, env.ts.URL, http.MethodPost, "/api/analytics/events", map[string]any{
		"events": []map[string]any{
			{
				"event_name":  analytics.EventPageView,
				"session_key": "sess_funnel_1",
				"source":      analytics.SourceWeb,
			},
			{
				"event_name":  analytics.EventRecentLookup,
				"session_key": "sess_funnel_1",
				"source":      analytics.SourceWeb,
				"meta":        map[string]any{"match_count": 20},
			},
		},
	})
	if ingestResp.StatusCode != http.StatusAccepted || ingestBody["accepted"] != float64(2) {
		t.Fatalf("analytics ingest failed: status=%d body=%v", ingestResp.StatusCode, ingestBody)
	}

	// 验证客户端严禁伪造服务端保留事件
	for _, forged := range []string{analytics.EventJobSubmit, analytics.EventOrderPaid} {
		fResp, fBody := doClientJSON(t, userClient, env.ts.URL, http.MethodPost, "/api/analytics/events", map[string]any{
			"event_name": forged,
			"source":     analytics.SourceWeb,
		})
		if fResp.StatusCode != http.StatusBadRequest || fBody["code"] != analytics.CodeInvalidEvent {
			t.Fatalf("forged event %s expected 400 INVALID_EVENT, got %d %v", forged, fResp.StatusCode, fBody)
		}
	}

	// 3. 以 X-DM-Source: miniprogram 创建任务并完成渲染（服务端自动写入 job_submit + 继承来源的 job_done）
	seedFakeDem(t, env.store, 900401)
	createResp, createBody := doClientJSONWithHeaders(
		t,
		userClient,
		env.ts.URL,
		http.MethodPost,
		"/api/jobs",
		map[string]any{
			"match_id":    900401,
			"steam32_id":  123456,
			"template_id": "douyin-headline-9x16",
		},
		map[string]string{"X-DM-Source": analytics.SourceMiniprogram},
	)
	if createResp.StatusCode != http.StatusOK {
		t.Fatalf("create job failed: %d %v", createResp.StatusCode, createBody)
	}
	jobID, _ := createBody["job_id"].(string)
	waitForJobStatus(t, env.store, jobID, StatusReadyToRender)

	claimReq, _ := http.NewRequest(http.MethodPost, env.ts.URL+"/api/worker/claim", nil)
	claimReq.Header.Set("X-Worker-ID", "gpu-funnel-1")
	claimResp, err := http.DefaultClient.Do(claimReq)
	if err != nil || claimResp.StatusCode != http.StatusOK {
		t.Fatalf("claim failed: %v %v", err, claimResp)
	}
	claimResp.Body.Close()

	doneResp := uploadWorkerDone(t, env.ts.URL, jobID, "gpu-funnel-1", []byte("mp4-bytes"), []byte("jpg-bytes"))
	doneResp.Body.Close()
	if doneResp.StatusCode != http.StatusOK {
		t.Fatalf("worker done failed: %d", doneResp.StatusCode)
	}

	// 4. 匿名访客通过分享卡片打开成片（share_open, source="share"）
	anonClient := newJarClient(t)
	shareResp, _ := doClientJSON(t, anonClient, env.ts.URL, http.MethodPost, "/api/analytics/events", map[string]any{
		"event_name":  analytics.EventShareOpen,
		"session_key": "sess_share_visitor_1",
		"source":      analytics.SourceShare,
		"template_id": "douyin-headline-9x16",
		"job_id":      jobID,
	})
	if shareResp.StatusCode != http.StatusAccepted {
		t.Fatalf("share_open ingest failed: %d", shareResp.StatusCode)
	}

	// 5. 普通用户沙箱下单并支付（触发服务端权威 order_paid 并归因最近一次 job_submit 模板 douyin-headline-9x16）
	ordResp, ordBody := doClientJSON(t, userClient, env.ts.URL, http.MethodPost, "/api/billing/orders", map[string]any{
		"sku":     "credits_50",
		"channel": payment.ChannelSandbox,
	})
	if ordResp.StatusCode != http.StatusOK {
		t.Fatalf("create order failed: %d %v", ordResp.StatusCode, ordBody)
	}
	ordObj, _ := ordBody["order"].(map[string]any)
	orderNo, _ := ordObj["order_no"].(string)
	if orderNo == "" {
		t.Fatalf("missing order.order_no in response: %v", ordBody)
	}

	payResp, payBody := doClientJSON(t, userClient, env.ts.URL, http.MethodPost, "/api/billing/sandbox/pay/"+orderNo, map[string]any{})
	if payResp.StatusCode != http.StatusOK {
		t.Fatalf("sandbox pay failed: %d %v", payResp.StatusCode, payBody)
	}
	// 幂等重放一次 sandbox pay：绝不能产生重复 order_paid 埋点！
	payReplayResp, _ := doClientJSON(t, userClient, env.ts.URL, http.MethodPost, "/api/billing/sandbox/pay/"+orderNo, map[string]any{})
	if payReplayResp.StatusCode != http.StatusOK {
		t.Fatalf("sandbox pay replay failed: %d", payReplayResp.StatusCode)
	}

	// 6. 非管理员访问 GET /api/admin/funnel 返回 403
	forbResp, _ := doClientJSON(t, userClient, env.ts.URL, http.MethodGet, "/api/admin/funnel?days=7", nil)
	if forbResp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-admin funnel expected 403, got %d", forbResp.StatusCode)
	}

	// 7. 管理员查询 GET /api/admin/funnel?days=7 校验全部 7 步漏斗、模板归因与渠道分布
	req, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/api/admin/funnel?days=7", nil)
	resp, err := adminClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		bodyBytes, _ := io.ReadAll(resp.Body)
		t.Fatalf("admin funnel expected 200, got %d: %s", resp.StatusCode, string(bodyBytes))
	}

	var report analytics.FunnelReport
	if err := json.NewDecoder(resp.Body).Decode(&report); err != nil {
		t.Fatalf("decode funnel report failed: %v", err)
	}
	if report.Days != 7 || len(report.Steps) != 7 || len(report.Daily) != 7 {
		t.Fatalf("unexpected report shape: days=%d steps=%d daily=%d", report.Days, len(report.Steps), len(report.Daily))
	}

	stepByKey := make(map[string]analytics.FunnelStep, len(report.Steps))
	for _, st := range report.Steps {
		stepByKey[st.Key] = st
	}
	expectedMin := map[string]int{
		analytics.EventPageView:     1,
		analytics.EventRecentLookup: 1,
		analytics.EventJobSubmit:    1,
		analytics.EventJobDone:      1,
		analytics.EventShareOpen:    1,
		analytics.EventRegister:     2, // funnel_admin + funnel_player (重登不重复记)
		analytics.EventOrderPaid:    1, // 重放 sandbox pay 不重复记
	}
	for k, wantCount := range expectedMin {
		st, ok := stepByKey[k]
		if !ok {
			t.Fatalf("missing funnel step %q", k)
		}
		if st.Count != wantCount || st.DistinctActors < 1 {
			t.Fatalf("funnel step %q mismatch: got count=%d actors=%d, want count=%d", k, st.Count, st.DistinctActors, wantCount)
		}
	}

	// 校验模板归因表现
	var foundTpl *analytics.TemplatePerfItem
	for i := range report.Templates {
		if report.Templates[i].TemplateID == "douyin-headline-9x16" {
			foundTpl = &report.Templates[i]
			break
		}
	}
	if foundTpl == nil {
		t.Fatalf("expected douyin-headline-9x16 in templates breakdown, got %+v", report.Templates)
	}
	if foundTpl.Submits != 1 || foundTpl.Done != 1 || foundTpl.ShareOpens != 1 || foundTpl.PaidOrders != 1 {
		t.Fatalf("unexpected template perf for douyin-headline-9x16: %+v", *foundTpl)
	}

	// 校验渠道来源分布（miniprogram 含 job_submit + 继承的 job_done；share 含 share_open；web 含 page_view/recent_lookup/register/order_paid）
	srcByName := make(map[string]analytics.SourceBreakdownItem, len(report.Sources))
	for _, s := range report.Sources {
		srcByName[s.Source] = s
	}
	if srcByName[analytics.SourceMiniprogram].JobSubmits != 1 || srcByName[analytics.SourceMiniprogram].Events != 2 {
		t.Fatalf("unexpected miniprogram source breakdown (job_submit + inherited job_done): %+v", srcByName[analytics.SourceMiniprogram])
	}
	if srcByName[analytics.SourceShare].ShareOpens != 1 {
		t.Fatalf("unexpected share source breakdown: %+v", srcByName[analytics.SourceShare])
	}
	if srcByName[analytics.SourceWeb].PaidOrders != 1 {
		t.Fatalf("unexpected web source breakdown: %+v", srcByName[analytics.SourceWeb])
	}
}

func TestPhase3E2E_AnalyticsEventsUsesReadRateLimitTier(t *testing.T) {
	rateCfg := RateLimitConfig{
		Enabled:    true,
		ReadRPM:    120,
		ReadBurst:  5,
		WriteRPM:   12,
		WriteBurst: 1,
	}
	env := newPhase3TestEnv(t, nil, &rateCfg)
	client := newJarClient(t)

	// 连续发送 4 次 POST /api/analytics/events 应全部走 tierRead 返回 202（若误归 tierWrite=1 第 2 次就会 429）。
	for i := 0; i < 4; i++ {
		resp, body := doClientJSON(t, client, env.ts.URL, http.MethodPost, "/api/analytics/events", map[string]any{
			"event_name":  analytics.EventPageView,
			"session_key": "sess_rl_1",
			"source":      analytics.SourceWeb,
		})
		if resp.StatusCode != http.StatusAccepted {
			t.Fatalf("beacon #%d expected 202 via tierRead, got %d body=%v", i+1, resp.StatusCode, body)
		}
	}

	// 写桶仍保持满额度（WriteBurst=1），第 1 次写请求放行（无论业务返回 400/401/200，只要非 429），第 2 次触发 429。
	w1, _ := doClientJSON(t, client, env.ts.URL, http.MethodPost, "/api/jobs", map[string]any{})
	if w1.StatusCode == http.StatusTooManyRequests {
		t.Fatalf("first write should not be rate-limited by analytics beacons, got 429")
	}
	w2, _ := doClientJSON(t, client, env.ts.URL, http.MethodPost, "/api/jobs", map[string]any{})
	if w2.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("second write expected 429, got %d", w2.StatusCode)
	}

	// 写桶耗尽后，读桶还剩 1 次额度，第 5 次 POST /api/analytics/events 仍返回 202。
	resp5, _ := doClientJSON(t, client, env.ts.URL, http.MethodPost, "/api/analytics/events", map[string]any{
		"event_name":  analytics.EventPageView,
		"session_key": "sess_rl_1",
		"source":      analytics.SourceWeb,
	})
	if resp5.StatusCode != http.StatusAccepted {
		t.Fatalf("beacon #5 expected 202 (remaining ReadBurst), got %d", resp5.StatusCode)
	}
}

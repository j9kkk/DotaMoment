package jobs

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/j9kkk/dotamoment/internal/analytics"
	"github.com/j9kkk/dotamoment/internal/analyzer"
	"github.com/j9kkk/dotamoment/internal/auth"
	"github.com/j9kkk/dotamoment/internal/billing"
	"github.com/j9kkk/dotamoment/internal/creator"
	"github.com/j9kkk/dotamoment/internal/notify"
	"github.com/j9kkk/dotamoment/internal/payment"
	"github.com/j9kkk/dotamoment/internal/replay"
	"github.com/j9kkk/dotamoment/internal/storage"
	"github.com/j9kkk/dotamoment/internal/watcher"
	"github.com/j9kkk/dotamoment/web"
)

type testCreatorIdentityAdapter struct{}

func (testCreatorIdentityAdapter) Caller(r *http.Request) creator.CallerInfo {
	id := auth.IdentityFromContext(r.Context())
	if !id.Authenticated || id.User == nil {
		return creator.CallerInfo{}
	}
	return creator.CallerInfo{
		UserID:        id.User.ID,
		Role:          id.User.Role,
		MPOpenID:      id.User.WeChatMPOpenID,
		Authenticated: true,
	}
}

type testWatcherIdentityAdapter struct{}

func (testWatcherIdentityAdapter) Caller(r *http.Request) watcher.CallerInfo {
	id := auth.IdentityFromContext(r.Context())
	if !id.Authenticated || id.User == nil {
		return watcher.CallerInfo{}
	}
	return watcher.CallerInfo{
		UserID:        id.User.ID,
		Role:          id.User.Role,
		Steam32ID:     id.User.Steam32ID,
		Authenticated: true,
	}
}

type testCreatorEntitlementAdapter struct {
	authStore    *auth.Store
	billingStore *billing.Store
}

func (a testCreatorEntitlementAdapter) HasCreatorSubscription(userID string) (bool, error) {
	if a.authStore != nil {
		if u, err := a.authStore.GetUserByID(userID); err == nil && u != nil && u.Role == auth.RoleAdmin {
			return true, nil
		}
	}
	if a.billingStore == nil {
		return false, nil
	}
	sub, err := a.billingStore.GetActiveSubscription(userID)
	if err != nil {
		return false, err
	}
	return sub != nil && sub.IsActive(time.Now()), nil
}

type testCreatorModeratorAdapter struct {
	moderator *notify.Moderator
}

func (a testCreatorModeratorAdapter) CheckText(ctx context.Context, text, mpOpenID string) (bool, string) {
	if a.moderator == nil {
		return true, ""
	}
	res := a.moderator.CheckText(ctx, text, mpOpenID)
	return res.Allowed, res.Message
}

type testStaticMatchFetcher struct {
	mu      sync.Mutex
	matches []watcher.RecentMatch
	err     error
}

func (f *testStaticMatchFetcher) SetMatches(m []watcher.RecentMatch) {
	f.mu.Lock()
	f.matches = m
	f.mu.Unlock()
}

func (f *testStaticMatchFetcher) RecentMatches(ctx context.Context, steam32ID int64) ([]watcher.RecentMatch, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	out := make([]watcher.RecentMatch, len(f.matches))
	copy(out, f.matches)
	return out, nil
}

type recordingS3Storage struct {
	mu      sync.Mutex
	objects map[string][]byte
	deleted []string
}

func newRecordingS3Storage() *recordingS3Storage {
	return &recordingS3Storage{objects: make(map[string][]byte)}
}

func (m *recordingS3Storage) Name() string { return storage.BackendS3 }

func (m *recordingS3Storage) Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) error {
	raw, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.objects[key] = raw
	m.mu.Unlock()
	return nil
}

func (m *recordingS3Storage) PublicURL(key string, ttl time.Duration) (string, error) {
	return "https://s3.test.local/" + strings.TrimLeft(key, "/"), nil
}

func (m *recordingS3Storage) Delete(ctx context.Context, key string) error {
	m.mu.Lock()
	delete(m.objects, key)
	m.deleted = append(m.deleted, key)
	m.mu.Unlock()
	return nil
}

func (m *recordingS3Storage) Has(key string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.objects[key]
	return ok
}

func (m *recordingS3Storage) DeletedKeys() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, len(m.deleted))
	copy(out, m.deleted)
	return out
}

type phase4TestEnv struct {
	srv          *Server
	ts           *httptest.Server
	store        *Store
	authStore    *auth.Store
	billingStore *billing.Store
	payStore     *payment.Store
	paySvc       *payment.Service
	presetStore  *creator.PresetStore
	watcherStore *watcher.Store
	fetcher      *testStaticMatchFetcher
}

func newPhase4TestEnv(
	t *testing.T,
	authEnabled bool,
	parseFn func(string, analyzer.Options) (*analyzer.Highlights, error),
	rateCfg *RateLimitConfig,
	s3 storage.Provider,
) *phase4TestEnv {
	t.Helper()
	store := newTestStore(t)

	// 创建临时模板目录（含 16:9 与 9:16 模板）以便 validateBatchTemplates / CreatorJobLookup 校验真实模板列表。
	tplDir := filepath.Join(t.TempDir(), "templates")
	for _, tpl := range []struct {
		id     string
		aspect string
		w, h   int
		def    bool
	}{
		{"esports-clean-16x9", "16:9", 1920, 1080, true},
		{"douyin-headline-9x16", "9:16", 1080, 1920, false},
		{"bilibili-epic-16x9", "16:9", 1920, 1080, false},
	} {
		dir := filepath.Join(tplDir, tpl.id)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		yamlDoc := "id: " + tpl.id + "\nname: " + tpl.id + "\naspect: " + tpl.aspect + "\nwidth: " +
			jsonInt(tpl.w) + "\nheight: " + jsonInt(tpl.h) + "\nfps: 60\nis_default: " + jsonBool(tpl.def) + "\n"
		if err := os.WriteFile(filepath.Join(dir, "template.yaml"), []byte(yamlDoc), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	authCfg := auth.Config{
		Enabled:           authEnabled,
		SessionSecret:     "phase4-e2e-test-secret-32-bytes-long",
		SessionTTLDays:    30,
		DevLoginEnabled:   true,
		GuestDailyLimit:   2,
		GuestDailyIPLimit: 4,
		PublicBaseURL:     "https://dotamoment.test",
	}
	pricingCfg := billing.DefaultPricingConfig()
	pricingCfg.PremiumTemplateIDs = []string{"douyin-headline-9x16"}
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
	moderator := notify.NewModerator(notifyCfg, nil, slog.Default())
	analyticsStore, err := analytics.NewStore(store.DB(), analyticsCfg)
	if err != nil {
		t.Fatal(err)
	}
	presetStore, err := creator.NewPresetStore(store.DB())
	if err != nil {
		t.Fatal(err)
	}
	watcherStore, err := watcher.NewStore(store.DB())
	if err != nil {
		t.Fatal(err)
	}

	if authEnabled {
		store.SetLifecycleHooks(NewBillingLifecycleHooks(authStore, billingStore))
	}

	srv := NewServer(store, web.IndexHTML)
	srv.TemplatesDir = tplDir
	srv.PublicBaseURL = "https://dotamoment.test"
	srv.OpenDota = &replay.Client{BaseURL: "http://127.0.0.1:1"}
	srv.AuthEnabled = authEnabled
	srv.AuthMiddleware = auth.NewMiddleware(authStore, authCfg)
	srv.AuthStore = authStore
	srv.BillingStore = billingStore
	srv.PolicyEngine = policy
	srv.Moderator = moderator
	srv.AnalyticsStore = analyticsStore
	srv.WatcherStore = watcherStore
	if s3 != nil {
		srv.Storage = s3
	}
	if rateCfg != nil {
		srv.RateLimiter = NewRateLimiter(*rateCfg)
		srv.MaxInFlightPerIP = rateCfg.MaxInFlightPerIP
		srv.TrustProxyHeaders = rateCfg.TrustProxyHeaders
	}

	if parseFn == nil {
		win := true
		parseFn = func(_ string, opts analyzer.Options) (*analyzer.Highlights, error) {
			clips := []analyzer.Clip{
				{
					ID:        "clip-1",
					Type:      analyzer.TypeBuybackTurnaround,
					Label:     analyzer.LabelBuybackTurnaround,
					StartTick: 30000,
					EndTick:   31000,
					StartSec:  1000,
					EndSec:    1033,
					Score:     65,
				},
				{
					ID:        "clip-2",
					Type:      analyzer.TypeRoshanWipe,
					Label:     analyzer.LabelRoshanWipe,
					StartTick: 45000,
					EndTick:   46200,
					StartSec:  1500,
					EndSec:    1540,
					Score:     70,
				},
			}
			if len(opts.CustomClips) > 0 {
				clips = make([]analyzer.Clip, len(opts.CustomClips))
				for i, cc := range opts.CustomClips {
					lbl := cc.Label
					if lbl == "" {
						lbl = "CUSTOM CLIP"
					}
					clips[i] = analyzer.Clip{
						ID:       "clip-" + jsonInt(i+1),
						Type:     "custom",
						Label:    lbl,
						StartSec: cc.StartSec,
						EndSec:   cc.EndSec,
						Score:    50,
					}
				}
			}
			return &analyzer.Highlights{
				MatchID:          opts.MatchID,
				Steam32ID:        opts.Steam32ID,
				PlayerSlot:       0,
				HeroName:         "npc_dota_hero_nevermore",
				HeroCN:           "影魔",
				Kills:            18,
				Deaths:           2,
				Assists:          9,
				Win:              &win,
				MatchDurationSec: 2400,
				TickRate:         30,
				Clips:            clips,
			}, nil
		}
	}
	srv.parseFile = parseFn

	authHandlers := auth.NewHandlers(authStore, authCfg, auth.HandlerDeps{
		PaymentProvider: gw.Name(),
		OnNewUser: func(ctx context.Context, userID string) error {
			return billingStore.GrantSignupBonus(userID)
		},
		GrantDevCredits: func(ctx context.Context, userID string, credits int, idemKey string) error {
			return billingStore.Grant(userID, credits, billing.LedgerKindAdminAdjust, billing.RefTypeSignup, userID, idemKey, "dev")
		},
		OnUserLogin: func(ctx context.Context, guestOwnerKey, userID string) error {
			_, err := store.MigrateGuestJobs(ctx, guestOwnerKey, userID)
			return err
		},
	})
	billingHandlers := billing.NewHandlers(billingStore, policy, billing.HandlerDeps{
		AuthEnabled:     authEnabled,
		HasMasterTape:   store.HasMasterTape,
		HasMatchPreview: store.HasValidPreview,
		GetMatchPreview: store.LookupPreviewMeta,
		GetGuestQuota: func(r *http.Request, id auth.Identity) (auth.GuestQuotaStatus, error) {
			return authStore.GetGuestQuota(id.GuestID, ClientIP(r, srv.TrustProxyHeaders), time.Now())
		},
	})
	paySvc := payment.NewService(
		payStore,
		gw,
		testCatalogAdapter{engine: policy},
		testFulfillerAdapter{billingStore: billingStore},
		payCfg,
	)
	payHandlers := payment.NewHandlers(paySvc, testIdentityAdapter{})
	entAdapter := testCreatorEntitlementAdapter{authStore: authStore, billingStore: billingStore}
	creatorHandlers := creator.NewHandlers(creator.HandlerDeps{
		Presets:     presetStore,
		Jobs:        srv.NewCreatorJobLookup(),
		Identity:    testCreatorIdentityAdapter{},
		Entitlement: entAdapter,
		Moderator:   testCreatorModeratorAdapter{moderator: moderator},
		Config:      creator.Config{AuthEnabled: authEnabled, MaxBundleBytes: creator.DefaultMaxBundleBytes},
	})
	fetcher := &testStaticMatchFetcher{}
	watcherCfg := watcher.Config{
		Enabled:             true,
		AuthEnabled:         authEnabled,
		ManualCheckCooldown: 0,
	}
	w := watcher.New(watcherStore, fetcher, entAdapter, watcherCfg)
	watcherHandlers := watcher.NewHandlers(watcher.HandlerDeps{
		Store:       watcherStore,
		Watcher:     w,
		Identity:    testWatcherIdentityAdapter{},
		Entitlement: entAdapter,
		Config:      watcherCfg,
	})

	srv.AuthHandlers = authHandlers
	srv.BillingHandlers = billingHandlers
	srv.PaymentHandlers = payHandlers
	srv.CreatorHandlers = creatorHandlers
	srv.WatcherHandlers = watcherHandlers

	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	return &phase4TestEnv{
		srv:          srv,
		ts:           ts,
		store:        store,
		authStore:    authStore,
		billingStore: billingStore,
		payStore:     payStore,
		paySvc:       paySvc,
		presetStore:  presetStore,
		watcherStore: watcherStore,
		fetcher:      fetcher,
	}
}

func jsonInt(v int) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func jsonBool(v bool) string {
	if v {
		return "true"
	}
	return "false"
}

func uploadWorkerDoneWithCover(t *testing.T, baseURL, jobID, workerID string, video, poster, cover []byte) *http.Response {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("status", StatusDone)
	if len(video) > 0 {
		fw, _ := mw.CreateFormFile("video", jobID+".mp4")
		_, _ = fw.Write(video)
	}
	if len(poster) > 0 {
		fw, _ := mw.CreateFormFile("poster", jobID+".jpg")
		_, _ = fw.Write(poster)
	}
	if len(cover) > 0 {
		fw, _ := mw.CreateFormFile("cover", jobID+"-cover.jpg")
		_, _ = fw.Write(cover)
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

// 场景 1：交互式预览 singleflight（5 并发仅 1 次解析）+ SQLite 缓存命中 + 0 扣点 + 空高光安全校验 + 预览选片防伪造 + 504 超时 + 限流桶校验
func TestPhase4E2E_PreviewSingleflightCacheAndAntiSpoof(t *testing.T) {
	var parseCount atomic.Int32
	gate := make(chan struct{})
	win := true
	env := newPhase4TestEnv(t, true, func(_ string, opts analyzer.Options) (*analyzer.Highlights, error) {
		parseCount.Add(1)
		if opts.MatchID == 7001 {
			<-gate
		}
		if opts.MatchID == 7002 {
			// 空高光局
			return &analyzer.Highlights{
				MatchID:          opts.MatchID,
				Steam32ID:        opts.Steam32ID,
				HeroName:         "npc_dota_hero_axe",
				HeroCN:           "斧王",
				MatchDurationSec: 1800,
				Clips:            nil,
			}, nil
		}
		if opts.MatchID == 7003 {
			time.Sleep(120 * time.Millisecond)
		}
		clips := []analyzer.Clip{
			{
				ID:        "clip-1",
				Type:      analyzer.TypeBuybackTurnaround,
				Label:     analyzer.LabelBuybackTurnaround,
				StartTick: 30000,
				EndTick:   31000,
				StartSec:  1000,
				EndSec:    1033,
				Score:     65,
			},
			{
				ID:        "clip-2",
				Type:      analyzer.TypeClutchKill,
				Label:     analyzer.LabelClutchKill,
				StartTick: 40000,
				EndTick:   40500,
				StartSec:  1333,
				EndSec:    1350,
				Score:     55,
			},
		}
		if len(opts.CustomClips) > 0 {
			clips = []analyzer.Clip{{
				ID:       "clip-custom",
				Type:     "custom",
				Label:    opts.CustomClips[0].Label,
				StartSec: opts.CustomClips[0].StartSec,
				EndSec:   opts.CustomClips[0].EndSec,
				Score:    50,
			}}
		}
		return &analyzer.Highlights{
			MatchID:          opts.MatchID,
			Steam32ID:        opts.Steam32ID,
			HeroName:         "npc_dota_hero_nevermore",
			HeroCN:           "影魔",
			Kills:            18,
			Deaths:           2,
			Assists:          9,
			Win:              &win,
			MatchDurationSec: 2400,
			TickRate:         30,
			Clips:            clips,
		}, nil
	}, nil, nil)

	seedFakeDem(t, env.store, 7001)
	seedFakeDem(t, env.store, 7002)
	seedFakeDem(t, env.store, 7003)
	seedFakeDem(t, env.store, 7099)

	userClient := newJarClient(t)
	uid := devLogin(t, userClient, env.ts.URL, "preview_user", "user", 0) // 20 signup bonus credits
	guestClient := newJarClient(t)

	// 1. 5 个并发预览请求 -> singleflight 合并为 1 次解析，0 扣点，0 建单
	const workers = 5
	var wg sync.WaitGroup
	results := make([]PreviewResponse, workers)
	statuses := make([]int, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			payload, _ := json.Marshal(map[string]any{"steam32_id": 123456})
			resp, err := userClient.Post(env.ts.URL+"/api/matches/7001/preview", "application/json", bytes.NewReader(payload))
			if err != nil {
				t.Errorf("preview req %d failed: %v", idx, err)
				return
			}
			defer resp.Body.Close()
			statuses[idx] = resp.StatusCode
			_ = json.NewDecoder(resp.Body).Decode(&results[idx])
		}(i)
	}
	time.Sleep(40 * time.Millisecond)
	close(gate)
	wg.Wait()

	for i := 0; i < workers; i++ {
		if statuses[i] != http.StatusOK {
			t.Fatalf("preview[%d] status = %d, want 200", i, statuses[i])
		}
		if len(results[i].Clips) != 2 || results[i].Clips[0].LabelCN != "买活反杀" || results[i].Clips[1].LabelCN != "残血反杀" {
			t.Fatalf("preview[%d] clips mismatch: %+v", i, results[i].Clips)
		}
		if results[i].Cached {
			t.Fatalf("initial concurrent preview[%d] should have cached=false", i)
		}
	}
	if got := parseCount.Load(); got != 1 {
		t.Fatalf("singleflight expected 1 parse, got %d", got)
	}
	// 0 积分扣除、0 任务创建
	acc, err := env.billingStore.GetAccount(uid)
	if err != nil || acc.Balance != 20 || acc.Frozen != 0 {
		t.Fatalf("preview must deduct 0 credits: acc=%+v err=%v", acc, err)
	}
	if jobsList, _ := env.store.List(10); len(jobsList) != 0 {
		t.Fatalf("preview must create 0 jobs, got %d", len(jobsList))
	}

	// 2. 再次请求命中 SQLite match_previews 缓存（cached:true，解析次数仍为 1）
	resp2, body2 := doClientJSON(t, userClient, env.ts.URL, http.MethodPost, "/api/matches/7001/preview", map[string]any{"steam32_id": 123456})
	if resp2.StatusCode != http.StatusOK || body2["cached"] != true {
		t.Fatalf("expected cached=true preview, status=%d body=%v", resp2.StatusCode, body2)
	}
	if got := parseCount.Load(); got != 1 {
		t.Fatalf("cached preview must not re-parse, got %d", got)
	}

	// 3. 空高光预览返回 200 且 clips 为 JSON []（非 null），且后续自动建单走缓存直通时仍必须 failed 而非 ready_to_render
	emptyResp, err := userClient.Post(env.ts.URL+"/api/matches/7002/preview", "application/json", strings.NewReader(`{"steam32_id":123456}`))
	if err != nil {
		t.Fatal(err)
	}
	emptyRaw, _ := io.ReadAll(emptyResp.Body)
	emptyResp.Body.Close()
	if emptyResp.StatusCode != http.StatusOK || !strings.Contains(string(emptyRaw), `"clips":[]`) {
		t.Fatalf("empty preview should return 200 with clips:[], status=%d body=%s", emptyResp.StatusCode, string(emptyRaw))
	}
	emptyJobResp, emptyJobBody := doClientJSON(t, userClient, env.ts.URL, http.MethodPost, "/api/jobs", map[string]any{
		"match_id":   7002,
		"steam32_id": 123456,
	})
	if emptyJobResp.StatusCode != http.StatusOK {
		t.Fatalf("create job for empty preview match failed: %d %v", emptyJobResp.StatusCode, emptyJobBody)
	}
	waitForJobStatus(t, env.store, emptyJobBody["job_id"].(string), StatusFailed)
	// 失败后冻结积分全额退还回 20
	acc, _ = env.billingStore.GetAccount(uid)
	if acc.Balance != 20 || acc.Frozen != 0 {
		t.Fatalf("failed empty-clip job should refund credits: %+v", acc)
	}

	// 4. 合法 clip_source:"preview" 免收 custom_clips 附加费（10 积分而非 15）且访客不触发 403
	estOKResp, estOKBody := doClientJSON(t, userClient, env.ts.URL, http.MethodPost, "/api/billing/estimate", map[string]any{
		"match_id":     7001,
		"steam32_id":   123456,
		"template_id":  "esports-clean-16x9",
		"custom_clips": []map[string]any{{"start_sec": 1000, "end_sec": 1033, "label": "买活反杀"}},
		"clip_source":  "preview",
	})
	if estOKResp.StatusCode != http.StatusOK || int(estOKBody["cost_credits"].(float64)) != 10 {
		t.Fatalf("cached preview estimate should cost 10 credits, got %d %v", estOKResp.StatusCode, estOKBody)
	}
	guestPreviewResp, guestPreviewBody := doClientJSON(t, guestClient, env.ts.URL, http.MethodPost, "/api/jobs", map[string]any{
		"match_id":     7001,
		"steam32_id":   123456,
		"template_id":  "esports-clean-16x9",
		"custom_clips": []map[string]any{{"start_sec": 1000, "end_sec": 1033, "label": "买活反杀"}},
		"clip_source":  "preview",
	})
	if guestPreviewResp.StatusCode != http.StatusOK {
		t.Fatalf("guest with valid cached preview clip_source should succeed, got %d %v", guestPreviewResp.StatusCode, guestPreviewBody)
	}
	waitForJobStatus(t, env.store, guestPreviewBody["job_id"].(string), StatusReadyToRender)

	// 5. 防伪造：未预览的 match 7099 伪造 clip_source:"preview" -> estimate 降级收 15，访客 403，登录用户收 15
	estSpoofResp, estSpoofBody := doClientJSON(t, userClient, env.ts.URL, http.MethodPost, "/api/billing/estimate", map[string]any{
		"match_id":     7099,
		"steam32_id":   123456,
		"template_id":  "esports-clean-16x9",
		"custom_clips": []map[string]any{{"start_sec": 100, "end_sec": 130}},
		"clip_source":  "preview",
	})
	if estSpoofResp.StatusCode != http.StatusOK || int(estSpoofBody["cost_credits"].(float64)) != 15 {
		t.Fatalf("spoofed preview estimate should downgrade to custom (15 credits), got %d %v", estSpoofResp.StatusCode, estSpoofBody)
	}
	guestSpoofResp, guestSpoofBody := doClientJSON(t, guestClient, env.ts.URL, http.MethodPost, "/api/jobs", map[string]any{
		"match_id":     7099,
		"steam32_id":   123456,
		"template_id":  "esports-clean-16x9",
		"custom_clips": []map[string]any{{"start_sec": 100, "end_sec": 130}},
		"clip_source":  "preview",
	})
	if guestSpoofResp.StatusCode != http.StatusForbidden || guestSpoofBody["code"] != billing.DenialFeatureRequiresLogin {
		t.Fatalf("guest spoofed clip_source:preview must get 403 FEATURE_REQUIRES_LOGIN, got %d %v", guestSpoofResp.StatusCode, guestSpoofBody)
	}
	userSpoofResp, userSpoofBody := doClientJSON(t, userClient, env.ts.URL, http.MethodPost, "/api/jobs", map[string]any{
		"match_id":     7099,
		"steam32_id":   123456,
		"template_id":  "esports-clean-16x9",
		"custom_clips": []map[string]any{{"start_sec": 100, "end_sec": 130}},
		"clip_source":  "preview",
	})
	if userSpoofResp.StatusCode != http.StatusOK || int(userSpoofBody["cost_credits"].(float64)) != 15 {
		t.Fatalf("user spoofed clip_source:preview must charge 15 credits, got %d %v", userSpoofResp.StatusCode, userSpoofBody)
	}
	waitForJobStatus(t, env.store, userSpoofBody["job_id"].(string), StatusReadyToRender)

	// 6. 预览超时返回 504 GATEWAY_TIMEOUT
	env.srv.PreviewTimeout = 30 * time.Millisecond
	toResp, _ := doClientJSON(t, userClient, env.ts.URL, http.MethodPost, "/api/matches/7003/preview", map[string]any{"steam32_id": 123456})
	if toResp.StatusCode != http.StatusGatewayTimeout {
		t.Fatalf("expected 504 on slow preview, got %d", toResp.StatusCode)
	}
	// 等待后台 leader 清理完成，确保 analyzeSlots 未泄漏
	time.Sleep(150 * time.Millisecond)

	// 7. 限流分层校验（覆盖全部 Phase 4 新增路由）
	writeRoutes := [][2]string{
		{http.MethodPost, "/api/matches/7001/preview"},
		{http.MethodPost, "/api/jobs/batch"},
		{http.MethodPost, "/api/me/presets"},
		{http.MethodDelete, "/api/me/presets/pr_1"},
		{http.MethodPut, "/api/me/watch"},
		{http.MethodPost, "/api/me/watch/alerts/1/dismiss"},
		{http.MethodPost, "/api/me/watch/check-now"},
	}
	for _, tc := range writeRoutes {
		if got := classifyRateLimitTier(tc[0], tc[1]); got != tierWrite {
			t.Fatalf("classifyRateLimitTier(%s, %s) = %v, want tierWrite", tc[0], tc[1], got)
		}
	}
	readRoutes := [][2]string{
		{http.MethodPost, "/api/jobs/batch/estimate"},
		{http.MethodGet, "/api/me/presets"},
		{http.MethodGet, "/api/jobs/abc/cover"},
		{http.MethodGet, "/api/jobs/abc/publish-kit"},
		{http.MethodGet, "/api/jobs/abc/jianying-draft"},
		{http.MethodGet, "/api/me/watch"},
		{http.MethodGet, "/api/me/watch/alerts"},
	}
	for _, tc := range readRoutes {
		if got := classifyRateLimitTier(tc[0], tc[1]); got != tierRead {
			t.Fatalf("classifyRateLimitTier(%s, %s) = %v, want tierRead", tc[0], tc[1], got)
		}
	}
}

// 场景 2：一键横竖屏双出批量建单（母带复用计价、差 1 积分全批 402 回滚、访客配额回滚、IP 上限 429、审核拦截 400、共享单次 .dem 解析、全复用/部分复用与兄弟容错）
func TestPhase4E2E_DualExportBatchAtomicBillingDedupeAndSharedAnalyze(t *testing.T) {
	var parseCount atomic.Int32
	win := true
	rateCfg := RateLimitConfig{
		Enabled:          false,
		MaxInFlightPerIP: 3,
	}
	env := newPhase4TestEnv(t, true, func(_ string, opts analyzer.Options) (*analyzer.Highlights, error) {
		parseCount.Add(1)
		return &analyzer.Highlights{
			MatchID:          opts.MatchID,
			Steam32ID:        opts.Steam32ID,
			HeroName:         "npc_dota_hero_juggernaut",
			HeroCN:           "主宰",
			Kills:            15,
			Deaths:           1,
			Assists:          8,
			Win:              &win,
			MatchDurationSec: 2100,
			TickRate:         30,
			Clips: []analyzer.Clip{{
				ID:       "clip-1",
				Type:     analyzer.TypeRoshanWipe,
				Label:    analyzer.LabelRoshanWipe,
				StartSec: 900,
				EndSec:   930,
				Score:    70,
			}},
		}, nil
	}, &rateCfg, nil)

	seedFakeDem(t, env.store, 8001)
	seedFakeDem(t, env.store, 8002)

	// 1. 审核拦截在锁前返回 400 CONTENT_UNSAFE（0 建单、0 冻结）
	userPoor := newJarClient(t)
	poorUID := devLogin(t, userPoor, env.ts.URL, "batch_poor", "user", 0) // 20 credits
	// 扣减 6 积分使余额 = 14（比双出 10+5=15 差 1 积分）
	if _, err := env.billingStore.AdminAdjust(poorUID, -6, "test-balance-14", "adj-14", "admin"); err != nil {
		t.Fatal(err)
	}
	unsafeResp, unsafeBody := doClientJSON(t, userPoor, env.ts.URL, http.MethodPost, "/api/jobs/batch", map[string]any{
		"match_id":     8001,
		"steam32_id":   10001,
		"template_ids": []string{"esports-clean-16x9", "douyin-headline-9x16"},
		"custom_tag":   "包含自定义禁词",
	})
	if unsafeResp.StatusCode != http.StatusBadRequest || unsafeBody["code"] != notify.CodeContentUnsafe {
		t.Fatalf("unsafe custom_tag must fail with 400 CONTENT_UNSAFE, got %d %v", unsafeResp.StatusCode, unsafeBody)
	}

	// 2. 余额差 1 积分（14 vs 15）：/batch/estimate 报告 allowed=false, total=15；/batch 全批 402 0 建单 0 冻结
	estPoorResp, estPoorBody := doClientJSON(t, userPoor, env.ts.URL, http.MethodPost, "/api/jobs/batch/estimate", map[string]any{
		"match_id":     8001,
		"steam32_id":   10001,
		"template_ids": []string{"esports-clean-16x9", "douyin-headline-9x16"},
	})
	if estPoorResp.StatusCode != http.StatusOK || estPoorBody["allowed"] != false || int(estPoorBody["total_cost_credits"].(float64)) != 15 {
		t.Fatalf("poor batch estimate mismatch: %d %v", estPoorResp.StatusCode, estPoorBody)
	}
	failBatchResp, failBatchBody := doClientJSON(t, userPoor, env.ts.URL, http.MethodPost, "/api/jobs/batch", map[string]any{
		"match_id":     8001,
		"steam32_id":   10001,
		"template_ids": []string{"esports-clean-16x9", "douyin-headline-9x16"},
	})
	if failBatchResp.StatusCode != http.StatusPaymentRequired ||
		failBatchBody["code"] != billing.DenialInsufficientCredits ||
		int(failBatchBody["required_credits"].(float64)) != 15 ||
		int(failBatchBody["available_credits"].(float64)) != 14 {
		t.Fatalf("expected atomic 402 with required=15 available=14, got %d %v", failBatchResp.StatusCode, failBatchBody)
	}
	if acc, _ := env.billingStore.GetAccount(poorUID); acc.Balance != 14 || acc.Frozen != 0 {
		t.Fatalf("failed batch must not freeze any credits: %+v", acc)
	}
	if list, _ := env.store.ListByUser(poorUID, 10); len(list) != 0 {
		t.Fatalf("failed batch must create 0 jobs, got %d", len(list))
	}

	// 3. 访客配额不足全批回滚（先消耗 1 次配额剩 1 次，再提交 2 模板双出 -> 402 GUEST_QUOTA_EXCEEDED，0 建单）
	guest := newJarClient(t)
	gSingleResp, gSingleBody := doClientJSON(t, guest, env.ts.URL, http.MethodPost, "/api/jobs", map[string]any{
		"match_id":    8002,
		"steam32_id":  10002,
		"template_id": "esports-clean-16x9",
	})
	if gSingleResp.StatusCode != http.StatusOK {
		t.Fatalf("guest single job failed: %d %v", gSingleResp.StatusCode, gSingleBody)
	}
	waitForJobStatus(t, env.store, gSingleBody["job_id"].(string), StatusReadyToRender)
	// 删除或标记 done 以便不占 IP 在途上限
	if _, err := env.store.ClaimNextWithWorkerID("w1"); err != nil {
		t.Fatal(err)
	}
	if err := env.store.FinishWithMedia(gSingleBody["job_id"].(string), "w1", StatusDone, "", "outputs/g.mp4", ""); err != nil {
		t.Fatal(err)
	}
	guestBatchResp, guestBatchBody := doClientJSON(t, guest, env.ts.URL, http.MethodPost, "/api/jobs/batch", map[string]any{
		"match_id":     8001,
		"steam32_id":   10002,
		"template_ids": []string{"esports-clean-16x9", "bilibili-epic-16x9"},
	})
	if guestBatchResp.StatusCode != http.StatusPaymentRequired || guestBatchBody["code"] != billing.DenialGuestQuotaExceeded {
		t.Fatalf("guest quota insufficient batch must return 402 GUEST_QUOTA_EXCEEDED, got %d %v", guestBatchResp.StatusCode, guestBatchBody)
	}

	// 4. 正常登录用户（20 积分）双出：#1=10 + #2=5(母带复用3+高级模板2) = 15 积分，共享 1 次 .dem 解析
	parseCount.Store(0)
	userRich := newJarClient(t)
	richUID := devLogin(t, userRich, env.ts.URL, "batch_rich", "user", 0) // 20 credits
	okBatchResp, okBatchBody := doClientJSON(t, userRich, env.ts.URL, http.MethodPost, "/api/jobs/batch", map[string]any{
		"match_id":     8001,
		"steam32_id":   10003,
		"template_ids": []string{"esports-clean-16x9", "douyin-headline-9x16"},
	})
	if okBatchResp.StatusCode != http.StatusOK {
		t.Fatalf("dual-export batch failed: %d %v", okBatchResp.StatusCode, okBatchBody)
	}
	batchID := okBatchBody["batch_id"].(string)
	if !strings.HasPrefix(batchID, "b_") || int(okBatchBody["total_cost_credits"].(float64)) != 15 {
		t.Fatalf("unexpected batch meta: %v", okBatchBody)
	}
	jobItems := okBatchBody["jobs"].([]any)
	if len(jobItems) != 2 {
		t.Fatalf("expected 2 jobs in batch, got %d", len(jobItems))
	}
	j1ID := jobItems[0].(map[string]any)["job_id"].(string)
	j2ID := jobItems[1].(map[string]any)["job_id"].(string)
	waitForJobStatus(t, env.store, j1ID, StatusReadyToRender)
	waitForJobStatus(t, env.store, j2ID, StatusReadyToRender)
	if got := parseCount.Load(); got != 1 {
		t.Fatalf("shared analyzeBatch must parse .dem exactly once, got %d", got)
	}
	if acc, _ := env.billingStore.GetAccount(richUID); acc.Balance != 5 || acc.Frozen != 15 {
		t.Fatalf("expected balance=5 frozen=15 after dual-export, got %+v", acc)
	}

	// 5. IP 在途上限校验：当前已有 2 个在途任务，MaxInFlightPerIP=3，再提交 2 个新模板（2+2>3）必须 429 0 建单
	if _, err := env.billingStore.AdminAdjust(richUID, 50, "topup-for-ip-test", "adj-ip", "admin"); err != nil {
		t.Fatal(err)
	}
	ipLimitResp, _ := doClientJSON(t, userRich, env.ts.URL, http.MethodPost, "/api/jobs/batch", map[string]any{
		"match_id":     8002,
		"steam32_id":   10003,
		"template_ids": []string{"esports-clean-16x9", "douyin-headline-9x16"},
	})
	if ipLimitResp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected 429 when inFlight+newCount > MaxInFlightPerIP, got %d", ipLimitResp.StatusCode)
	}

	// 6. 全复用（newCount==0）：即使 inFlight 已接近上限也跳过 MaxInFlightPerIP、跳过写事务、跳过 analyzeBatch，返回 batch_id:"" & total_cost_credits:0
	env.srv.MaxInFlightPerIP = 2 // 当前已占满 2/2
	reuseResp, reuseBody := doClientJSON(t, userRich, env.ts.URL, http.MethodPost, "/api/jobs/batch", map[string]any{
		"match_id":     8001,
		"steam32_id":   10003,
		"template_ids": []string{"esports-clean-16x9", "douyin-headline-9x16"},
	})
	if reuseResp.StatusCode != http.StatusOK ||
		reuseBody["batch_id"] != "" ||
		int(reuseBody["total_cost_credits"].(float64)) != 0 {
		t.Fatalf("all-reused batch mismatch: %d %v", reuseResp.StatusCode, reuseBody)
	}
	if got := parseCount.Load(); got != 1 {
		t.Fatalf("all-reused batch must not re-parse, got %d", got)
	}

	// 7. 兄弟容错：手动建 2 个 analyzing 任务，提前把兄弟 A 置 failed（模拟 Reaper 超时），analyzeBatch 仍把兄弟 B 推入 ready_to_render
	env.srv.MaxInFlightPerIP = 0
	sibA, _ := env.store.Create("sib-a", 8002, 10004, "esports-clean-16x9")
	sibB, _ := env.store.Create("sib-b", 8002, 10004, "douyin-headline-9x16")
	if err := env.store.SetError(sibA.ID, "reaped-early"); err != nil {
		t.Fatal(err)
	}
	env.srv.analyzeBatch([]string{sibA.ID, sibB.ID}, 8002, 10004, (&RenderOptions{}).Normalize(), false)
	gotA, _ := env.store.Get(sibA.ID)
	gotB, _ := env.store.Get(sibB.ID)
	if gotA.Status != StatusFailed || gotB.Status != StatusReadyToRender {
		t.Fatalf("sibling tolerance failed: A=%s B=%s", gotA.Status, gotB.Status)
	}
}

// 场景 3：Worker 上传 video+poster+cover（Local 与 mock S3）、GET /cover 多租户/share_token/无封面回退 poster、DELETE & Cleaner 同步清理 -cover.jpg
func TestPhase4E2E_CoverUploadServeFallbackCleanupLocalAndS3(t *testing.T) {
	// --- Part A: Local 模式 ---
	envLocal := newPhase4TestEnv(t, true, nil, nil, nil)
	seedFakeDem(t, envLocal.store, 9001)
	seedFakeDem(t, envLocal.store, 9002)

	owner := newJarClient(t)
	other := newJarClient(t)
	visitor := newJarClient(t)
	devLogin(t, owner, envLocal.ts.URL, "cover_owner", "user", 0)
	devLogin(t, other, envLocal.ts.URL, "cover_other", "user", 0)

	// Job 1：含 video + poster + cover
	r1, b1 := doClientJSON(t, owner, envLocal.ts.URL, http.MethodPost, "/api/jobs", map[string]any{"match_id": 9001, "steam32_id": 20001})
	if r1.StatusCode != http.StatusOK {
		t.Fatalf("create job1 failed: %d %v", r1.StatusCode, b1)
	}
	j1 := b1["job_id"].(string)
	shareTok1 := b1["share_token"].(string)
	waitForJobStatus(t, envLocal.store, j1, StatusReadyToRender)

	if _, err := envLocal.store.ClaimNextWithWorkerID("gpu-1"); err != nil {
		t.Fatal(err)
	}
	coverBytes := []byte("FAKE-ESPORTS-COVER-JPEG")
	posterBytes := []byte("FAKE-POSTER-JPEG")
	up1 := uploadWorkerDoneWithCover(t, envLocal.ts.URL, j1, "gpu-1", []byte("FAKE-MP4"), posterBytes, coverBytes)
	var up1Body map[string]any
	_ = json.NewDecoder(up1.Body).Decode(&up1Body)
	up1.Body.Close()
	if up1.StatusCode != http.StatusOK || up1Body["cover_url"] != "/api/jobs/"+j1+"/cover" {
		t.Fatalf("local upload with cover failed: status=%d body=%v", up1.StatusCode, up1Body)
	}

	// Owner 读取 cover 返回 coverBytes；Other 返回 403；Share visitor 凭 share_token 返回 200
	covOwnerResp, err := owner.Get(envLocal.ts.URL + "/api/jobs/" + j1 + "/cover")
	if err != nil {
		t.Fatal(err)
	}
	covOwnerData, _ := io.ReadAll(covOwnerResp.Body)
	covOwnerResp.Body.Close()
	if covOwnerResp.StatusCode != http.StatusOK || !bytes.Equal(covOwnerData, coverBytes) {
		t.Fatalf("owner cover mismatch: status=%d got=%q", covOwnerResp.StatusCode, string(covOwnerData))
	}

	covOtherResp, _ := other.Get(envLocal.ts.URL + "/api/jobs/" + j1 + "/cover")
	covOtherResp.Body.Close()
	if covOtherResp.StatusCode != http.StatusForbidden {
		t.Fatalf("other user cover should be 403, got %d", covOtherResp.StatusCode)
	}

	covShareResp, _ := visitor.Get(envLocal.ts.URL + "/api/jobs/" + j1 + "/cover?share_token=" + shareTok1)
	covShareData, _ := io.ReadAll(covShareResp.Body)
	covShareResp.Body.Close()
	if covShareResp.StatusCode != http.StatusOK || !bytes.Equal(covShareData, coverBytes) {
		t.Fatalf("share visitor cover mismatch: status=%d", covShareResp.StatusCode)
	}

	// Share 页面 OG image 优先使用 cover_url
	sharePageResp, _ := visitor.Get(envLocal.ts.URL + "/share/" + j1 + "?t=" + shareTok1)
	shareHTML, _ := io.ReadAll(sharePageResp.Body)
	sharePageResp.Body.Close()
	if !strings.Contains(string(shareHTML), "/api/jobs/"+j1+"/cover") {
		t.Fatalf("share page og:image should prefer cover_url")
	}

	// Job 2：仅上传 video + poster（无 cover），GET /cover 优雅回退返回 posterBytes
	r2, b2 := doClientJSON(t, owner, envLocal.ts.URL, http.MethodPost, "/api/jobs", map[string]any{"match_id": 9002, "steam32_id": 20001})
	if r2.StatusCode != http.StatusOK {
		t.Fatalf("create job2 failed: %d %v", r2.StatusCode, b2)
	}
	j2 := b2["job_id"].(string)
	waitForJobStatus(t, envLocal.store, j2, StatusReadyToRender)
	if _, err := envLocal.store.ClaimNextWithWorkerID("gpu-1"); err != nil {
		t.Fatal(err)
	}
	up2 := uploadWorkerDoneWithCover(t, envLocal.ts.URL, j2, "gpu-1", []byte("FAKE-MP4-2"), posterBytes, nil)
	up2.Body.Close()
	if up2.StatusCode != http.StatusOK {
		t.Fatalf("job2 upload failed: %d", up2.StatusCode)
	}
	fbResp, _ := owner.Get(envLocal.ts.URL + "/api/jobs/" + j2 + "/cover")
	fbData, _ := io.ReadAll(fbResp.Body)
	fbResp.Body.Close()
	if fbResp.StatusCode != http.StatusOK || !bytes.Equal(fbData, posterBytes) {
		t.Fatalf("missing cover should fallback to poster: status=%d got=%q", fbResp.StatusCode, string(fbData))
	}

	// Cleaner 校验：在途任务保护 -cover.jpg；过期任务 .mp4 + .jpg + -cover.jpg 一并清理
	activeJob, _ := envLocal.store.Create("active-cov", 9003, 20001, "esports-clean-16x9")
	activeCover := envLocal.store.CoverPath(activeJob.ID)
	_ = os.WriteFile(activeCover, []byte("keep-me"), 0o644)
	oldTime := time.Now().Add(-30 * 24 * time.Hour)
	_ = os.Chtimes(activeCover, oldTime, oldTime)
	_ = os.Chtimes(envLocal.store.VideoPath(j1), oldTime, oldTime)
	_ = os.Chtimes(envLocal.store.PosterPath(j1), oldTime, oldTime)
	_ = os.Chtimes(envLocal.store.CoverPath(j1), oldTime, oldTime)

	cleaner := NewCleaner(envLocal.store, CleanupConfig{
		OutputsTTL: 14 * 24 * time.Hour,
		MinFreeGiB: 0,
	})
	if _, err := cleaner.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(activeCover); err != nil {
		t.Fatalf("active job -cover.jpg must be protected: %v", err)
	}
	if _, err := os.Stat(envLocal.store.CoverPath(j1)); !os.IsNotExist(err) {
		t.Fatalf("expired job -cover.jpg should be removed with .mp4, err=%v", err)
	}

	// --- Part B: Mock S3 模式 ---
	mockS3 := newRecordingS3Storage()
	envS3 := newPhase4TestEnv(t, true, nil, nil, mockS3)
	seedFakeDem(t, envS3.store, 9101)
	s3User := newJarClient(t)
	s3User.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	}
	devLogin(t, s3User, envS3.ts.URL, "s3_owner", "user", 0)

	rs3, bs3 := doClientJSON(t, s3User, envS3.ts.URL, http.MethodPost, "/api/jobs", map[string]any{"match_id": 9101, "steam32_id": 20002})
	if rs3.StatusCode != http.StatusOK {
		t.Fatalf("create s3 job failed: %d %v", rs3.StatusCode, bs3)
	}
	js3 := bs3["job_id"].(string)
	waitForJobStatus(t, envS3.store, js3, StatusReadyToRender)
	if _, err := envS3.store.ClaimNextWithWorkerID("gpu-s3"); err != nil {
		t.Fatal(err)
	}
	ups3 := uploadWorkerDoneWithCover(t, envS3.ts.URL, js3, "gpu-s3", []byte("S3-MP4"), []byte("S3-POSTER"), []byte("S3-COVER"))
	ups3.Body.Close()
	if ups3.StatusCode != http.StatusOK {
		t.Fatalf("s3 upload failed: %d", ups3.StatusCode)
	}
	videoKey := "outputs/" + js3 + "-r0.mp4"
	posterKey := "outputs/" + js3 + "-r0.jpg"
	coverKey := "outputs/" + js3 + "-r0-cover.jpg"
	if !mockS3.Has(videoKey) || !mockS3.Has(posterKey) || !mockS3.Has(coverKey) {
		t.Fatalf("s3 objects missing: v=%v p=%v c=%v", mockS3.Has(videoKey), mockS3.Has(posterKey), mockS3.Has(coverKey))
	}

	// GET /cover 302 跳转至 S3 cover URL
	redirResp, err := s3User.Get(envS3.ts.URL + "/api/jobs/" + js3 + "/cover")
	if err != nil {
		t.Fatal(err)
	}
	redirResp.Body.Close()
	if redirResp.StatusCode != http.StatusFound || !strings.HasSuffix(redirResp.Header.Get("Location"), coverKey) {
		t.Fatalf("s3 cover redirect mismatch: status=%d loc=%q", redirResp.StatusCode, redirResp.Header.Get("Location"))
	}

	// DELETE /api/jobs/{id} 同步清理 S3 三个对象键（含 coverKey）
	delReq, _ := http.NewRequest(http.MethodDelete, envS3.ts.URL+"/api/jobs/"+js3, nil)
	delResp, err := s3User.Do(delReq)
	if err != nil {
		t.Fatal(err)
	}
	delResp.Body.Close()
	if delResp.StatusCode != http.StatusOK {
		t.Fatalf("s3 delete job failed: %d", delResp.StatusCode)
	}
	if mockS3.Has(videoKey) || mockS3.Has(posterKey) || mockS3.Has(coverKey) {
		t.Fatalf("s3 delete should remove all 3 objects: deleted=%v", mockS3.DeletedKeys())
	}
}

// 场景 4：全链路 publish-kit + jianying-draft（普通用户 403 → 买月卡后 200 合法 .zip + 分享访客 jianying_eligible=false）+ presets + watch 提醒 → 建单自动置 rendered
func TestPhase4E2E_CreatorKitVIPGateAndWatchAutoRendered(t *testing.T) {
	env := newPhase4TestEnv(t, true, nil, nil, nil)
	seedFakeDem(t, env.store, 9501)
	seedFakeDem(t, env.store, 9502)

	owner := newJarClient(t)
	vipVisitor := newJarClient(t)
	devLogin(t, owner, env.ts.URL, "creator_user", "user", 0)
	bindSteamResp, bindSteamBody := doClientJSON(t, owner, env.ts.URL, http.MethodPatch, "/api/me/steam32", map[string]any{
		"steam32_id": 30001,
	})
	if bindSteamResp.StatusCode != http.StatusOK {
		t.Fatalf("bind owner steam32_id failed: %d %v", bindSteamResp.StatusCode, bindSteamBody)
	}
	devLogin(t, vipVisitor, env.ts.URL, "vip_visitor", "user", 0)
	// 给 vipVisitor 通过沙箱购买月卡以验证 share_token 访客即使持月卡也 jianying_eligible=false
	visOrdResp, visOrdBody := doClientJSON(t, vipVisitor, env.ts.URL, http.MethodPost, "/api/billing/orders", map[string]any{
		"sku":     "sub_creator_monthly",
		"channel": "sandbox",
	})
	if visOrdResp.StatusCode != http.StatusOK {
		t.Fatalf("create vipVisitor sub order failed: %d %v", visOrdResp.StatusCode, visOrdBody)
	}
	visOrderNo := visOrdBody["order"].(map[string]any)["order_no"].(string)
	visPayResp, visPayBody := doClientJSON(t, vipVisitor, env.ts.URL, http.MethodPost, "/api/billing/sandbox/pay/"+visOrderNo, map[string]any{})
	if visPayResp.StatusCode != http.StatusOK {
		t.Fatalf("vipVisitor sandbox pay failed: %d %v", visPayResp.StatusCode, visPayBody)
	}

	// 1. 预设 CRUD + 违规 custom_tag 拦截
	prBadResp, prBadBody := doClientJSON(t, owner, env.ts.URL, http.MethodPost, "/api/me/presets", map[string]any{
		"name":         "违规预设",
		"template_ids": []string{"esports-clean-16x9"},
		"custom_tag":   "包含自定义禁词",
	})
	if prBadResp.StatusCode != http.StatusBadRequest || prBadBody["code"] != creator.CodeContentUnsafe {
		t.Fatalf("preset unsafe tag must return 400 CONTENT_UNSAFE, got %d %v", prBadResp.StatusCode, prBadBody)
	}
	prOKResp, prOKBody := doClientJSON(t, owner, env.ts.URL, http.MethodPost, "/api/me/presets", map[string]any{
		"name":         "双出主力",
		"template_ids": []string{"esports-clean-16x9", "douyin-headline-9x16"},
		"quality":      "high",
		"is_default":   true,
	})
	if prOKResp.StatusCode != http.StatusCreated || prOKBody["preset_id"] == "" {
		t.Fatalf("create preset failed: %d %v", prOKResp.StatusCode, prOKBody)
	}

	// 2. 创建并完成一个任务（含本地母带 clip-01.mp4）
	cjResp, cjBody := doClientJSON(t, owner, env.ts.URL, http.MethodPost, "/api/jobs", map[string]any{
		"match_id":    9501,
		"steam32_id":  30001,
		"template_id": "esports-clean-16x9",
	})
	if cjResp.StatusCode != http.StatusOK {
		t.Fatalf("create job failed: %d %v", cjResp.StatusCode, cjBody)
	}
	jobID := cjBody["job_id"].(string)
	shareTok := cjBody["share_token"].(string)
	waitForJobStatus(t, env.store, jobID, StatusReadyToRender)
	if _, err := env.store.ClaimNextWithWorkerID("gpu-creator"); err != nil {
		t.Fatal(err)
	}
	upResp := uploadWorkerDoneWithCover(t, env.ts.URL, jobID, "gpu-creator", []byte("MP4"), []byte("POSTER"), []byte("COVER"))
	upResp.Body.Close()
	if upResp.StatusCode != http.StatusOK {
		t.Fatalf("upload failed: %d", upResp.StatusCode)
	}

	// 放置本地干净母带 clip-01.mp4
	clipsDir := filepath.Join(env.store.ClipsDir(), "9501_30001")
	if err := os.MkdirAll(clipsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	clipPayload := []byte("CLEAN-MASTER-CLIP-01-MP4")
	if err := os.WriteFile(filepath.Join(clipsDir, "clip-01.mp4"), clipPayload, 0o644); err != nil {
		t.Fatal(err)
	}

	// 3. 普通用户查 publish-kit -> jianying_eligible=false，查 jianying-draft -> 403 SUBSCRIPTION_REQUIRED
	kitResp, kitBody := doClientJSON(t, owner, env.ts.URL, http.MethodGet, "/api/jobs/"+jobID+"/publish-kit", nil)
	if kitResp.StatusCode != http.StatusOK || kitBody["jianying_eligible"] != false {
		t.Fatalf("normal user publish-kit mismatch: %d %v", kitResp.StatusCode, kitBody)
	}
	if kitBody["top_highlight_cn"] != "肉山团灭" {
		t.Fatalf("expected top_highlight_cn=肉山团灭, got %v", kitBody["top_highlight_cn"])
	}
	draft403Resp, draft403Body := doClientJSON(t, owner, env.ts.URL, http.MethodGet, "/api/jobs/"+jobID+"/jianying-draft", nil)
	if draft403Resp.StatusCode != http.StatusForbidden || draft403Body["code"] != creator.CodeSubscriptionRequired {
		t.Fatalf("non-sub user jianying-draft must be 403 SUBSCRIPTION_REQUIRED, got %d %v", draft403Resp.StatusCode, draft403Body)
	}

	// 持月卡的外部访客通过 share_token 查他人 publish-kit -> jianying_eligible 仍必为 false
	visKitResp, visKitBody := doClientJSON(t, vipVisitor, env.ts.URL, http.MethodGet, "/api/jobs/"+jobID+"/publish-kit?t="+shareTok, nil)
	if visKitResp.StatusCode != http.StatusOK || visKitBody["jianying_eligible"] != false {
		t.Fatalf("share visitor (even with sub) must have jianying_eligible=false: %d %v", visKitResp.StatusCode, visKitBody)
	}

	// 4. 沙箱下单购买创作者月卡 -> publish-kit jianying_eligible=true -> 导出完整 .zip 验证内容与 zip.Store
	ordResp, ordBody := doClientJSON(t, owner, env.ts.URL, http.MethodPost, "/api/billing/orders", map[string]any{
		"sku":     "sub_creator_monthly",
		"channel": "sandbox",
	})
	if ordResp.StatusCode != http.StatusOK {
		t.Fatalf("create sub order failed: %d %v", ordResp.StatusCode, ordBody)
	}
	orderNo := ordBody["order"].(map[string]any)["order_no"].(string)
	payResp, payBody := doClientJSON(t, owner, env.ts.URL, http.MethodPost, "/api/billing/sandbox/pay/"+orderNo, map[string]any{})
	if payResp.StatusCode != http.StatusOK {
		t.Fatalf("sandbox pay failed: %d %v", payResp.StatusCode, payBody)
	}

	kitVIPResp, kitVIPBody := doClientJSON(t, owner, env.ts.URL, http.MethodGet, "/api/jobs/"+jobID+"/publish-kit", nil)
	if kitVIPResp.StatusCode != http.StatusOK || kitVIPBody["jianying_eligible"] != true {
		t.Fatalf("subscribed owner should have jianying_eligible=true: %d %v", kitVIPResp.StatusCode, kitVIPBody)
	}

	zipResp, err := owner.Get(env.ts.URL + "/api/jobs/" + jobID + "/jianying-draft?mode=full")
	if err != nil {
		t.Fatal(err)
	}
	zipBytes, _ := io.ReadAll(zipResp.Body)
	zipResp.Body.Close()
	if zipResp.StatusCode != http.StatusOK ||
		zipResp.Header.Get("Content-Type") != "application/zip" ||
		zipResp.Header.Get("X-Draft-Media-Included") != "true" {
		t.Fatalf("jianying draft zip headers mismatch: status=%d ct=%q media=%q",
			zipResp.StatusCode, zipResp.Header.Get("Content-Type"), zipResp.Header.Get("X-Draft-Media-Included"))
	}
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		t.Fatalf("invalid jianying draft zip: %v", err)
	}
	foundFiles := make(map[string]*zip.File)
	for _, f := range zr.File {
		foundFiles[filepath.Base(f.Name)] = f
	}
	for _, want := range []string{"draft_content.json", "draft_meta_info.json", "README.txt", "clip-01.mp4"} {
		if _, ok := foundFiles[want]; !ok {
			t.Fatalf("jianying draft zip missing %s", want)
		}
	}
	if foundFiles["clip-01.mp4"].Method != zip.Store {
		t.Fatalf("clip-01.mp4 should use zip.Store, got %d", foundFiles["clip-01.mp4"].Method)
	}

	// 5. 赛后自动监测：开启监测 -> check-now 发现高杀局 9502 -> 建单后自动置 rendered
	env.fetcher.SetMatches([]watcher.RecentMatch{
		{
			MatchID:   9502,
			HeroID:    11,
			HeroCN:    "影魔",
			Win:       true,
			Kills:     22,
			Deaths:    2,
			Assists:   10,
			Duration:  2100,
			StartTime: time.Now().Add(-30 * time.Minute).Unix(),
		},
	})
	putWatchResp, putWatchBody := doClientJSON(t, owner, env.ts.URL, http.MethodPut, "/api/me/watch", map[string]any{
		"steam32_id": 30001,
		"enabled":    true,
		"min_kills":  12,
	})
	if putWatchResp.StatusCode != http.StatusOK || putWatchBody["eligible"] != true {
		t.Fatalf("put watch failed: %d %v", putWatchResp.StatusCode, putWatchBody)
	}
	chkResp, chkBody := doClientJSON(t, owner, env.ts.URL, http.MethodPost, "/api/me/watch/check-now", nil)
	if chkResp.StatusCode != http.StatusOK || int(chkBody["unread_count"].(float64)) != 1 {
		t.Fatalf("check-now expected 1 unread alert: %d %v", chkResp.StatusCode, chkBody)
	}
	alerts := chkBody["new_alerts"].([]any)
	if _, hasAlertID := alerts[0].(map[string]any)["alert_id"]; !hasAlertID {
		t.Fatalf("watch alert JSON must carry alert_id: %v", alerts[0])
	}

	// 为 match 9502 建单 -> 提醒自动变为 rendered（unread_count 归零）
	renderWatchResp, renderWatchBody := doClientJSON(t, owner, env.ts.URL, http.MethodPost, "/api/jobs", map[string]any{
		"match_id":    9502,
		"steam32_id":  30001,
		"template_id": "esports-clean-16x9",
	})
	if renderWatchResp.StatusCode != http.StatusOK {
		t.Fatalf("create job for watched match failed: %d %v", renderWatchResp.StatusCode, renderWatchBody)
	}
	waitForJobStatus(t, env.store, renderWatchBody["job_id"].(string), StatusReadyToRender)

	alAfterResp, alAfterBody := doClientJSON(t, owner, env.ts.URL, http.MethodGet, "/api/me/watch/alerts?status=all", nil)
	if alAfterResp.StatusCode != http.StatusOK || int(alAfterBody["unread_count"].(float64)) != 0 {
		t.Fatalf("watched match alert should become rendered (unread=0): %d %v", alAfterResp.StatusCode, alAfterBody)
	}
	allItems := alAfterBody["items"].([]any)
	if len(allItems) != 1 || allItems[0].(map[string]any)["status"] != watcher.StatusRendered {
		t.Fatalf("expected alert status=rendered, got %v", allItems)
	}
}

// 场景 5：AUTH_ENABLED=0 零配置全功能回归（预览、双出保留 Watermark:nil 去重一致、local_default 预设/监测/自动 rendered、封面、发布套件、剪映草稿）
func TestPhase4E2E_AuthDisabledZeroConfigRegression(t *testing.T) {
	env := newPhase4TestEnv(t, false, nil, nil, nil)
	seedFakeDem(t, env.store, 9901)

	client := newJarClient(t)

	// 1. 预览
	prevResp, prevBody := doClientJSON(t, client, env.ts.URL, http.MethodPost, "/api/matches/9901/preview", map[string]any{"steam32_id": 40001})
	if prevResp.StatusCode != http.StatusOK || len(prevBody["clips"].([]any)) != 2 {
		t.Fatalf("open-mode preview failed: %d %v", prevResp.StatusCode, prevBody)
	}

	// 2. 预设归属 local_default
	prResp, prBody := doClientJSON(t, client, env.ts.URL, http.MethodPost, "/api/me/presets", map[string]any{
		"name":         "本地默认预设",
		"template_ids": []string{"esports-clean-16x9", "douyin-headline-9x16"},
	})
	if prResp.StatusCode != http.StatusCreated || prBody["user_id"] != creator.DefaultLocalOwnerID {
		t.Fatalf("open-mode preset should belong to local_default: %d %v", prResp.StatusCode, prBody)
	}

	// 3. 自动监测归属 local_default 并生成未读提醒
	env.fetcher.SetMatches([]watcher.RecentMatch{
		{
			MatchID:   9901,
			HeroID:    11,
			HeroCN:    "影魔",
			Win:       true,
			Kills:     19,
			Deaths:    1,
			Assists:   7,
			Duration:  2000,
			StartTime: time.Now().Add(-15 * time.Minute).Unix(),
		},
	})
	wPutResp, wPutBody := doClientJSON(t, client, env.ts.URL, http.MethodPut, "/api/me/watch", map[string]any{
		"steam32_id": 40001,
		"enabled":    true,
		"min_kills":  10,
	})
	if wPutResp.StatusCode != http.StatusOK || wPutBody["eligible"] != true {
		t.Fatalf("open-mode watch put failed: %d %v", wPutResp.StatusCode, wPutBody)
	}
	wChkResp, wChkBody := doClientJSON(t, client, env.ts.URL, http.MethodPost, "/api/me/watch/check-now", nil)
	if wChkResp.StatusCode != http.StatusOK || int(wChkBody["unread_count"].(float64)) != 1 {
		t.Fatalf("open-mode check-now failed: %d %v", wChkResp.StatusCode, wChkBody)
	}

	// 4. 双出批量提交（watermark 省略为 nil）-> 保留 Watermark==nil，触发 local_default 自动 rendered，且与单任务 POST /api/jobs 去重一致
	bResp, bBody := doClientJSON(t, client, env.ts.URL, http.MethodPost, "/api/jobs/batch", map[string]any{
		"match_id":     9901,
		"steam32_id":   40001,
		"template_ids": []string{"esports-clean-16x9", "douyin-headline-9x16"},
	})
	if bResp.StatusCode != http.StatusOK || bBody["batch_id"] == "" {
		t.Fatalf("open-mode batch failed: %d %v", bResp.StatusCode, bBody)
	}
	batchJobs := bBody["jobs"].([]any)
	job1ID := batchJobs[0].(map[string]any)["job_id"].(string)
	job2ID := batchJobs[1].(map[string]any)["job_id"].(string)

	// 验证 AUTH_ENABLED=0 下 Watermark 仍为 nil（未被覆写为 &true）
	storedJ1, err := env.store.Get(job1ID)
	if err != nil {
		t.Fatal(err)
	}
	if storedJ1.RenderOptions == nil || storedJ1.RenderOptions.Watermark != nil {
		t.Fatalf("AUTH_ENABLED=0 batch must preserve Watermark=nil, got %+v", storedJ1.RenderOptions)
	}
	// 单任务同参数提交必须命中复用
	singleDedupeResp, singleDedupeBody := doClientJSON(t, client, env.ts.URL, http.MethodPost, "/api/jobs", map[string]any{
		"match_id":    9901,
		"steam32_id":  40001,
		"template_id": "esports-clean-16x9",
	})
	if singleDedupeResp.StatusCode != http.StatusOK || singleDedupeBody["reused"] != true || singleDedupeBody["job_id"] != job1ID {
		t.Fatalf("AUTH_ENABLED=0 single job should dedupe against batch job (Watermark=nil): %d %v", singleDedupeResp.StatusCode, singleDedupeBody)
	}

	// 验证 local_default 提醒自动置 rendered
	wStatusResp, wStatusBody := doClientJSON(t, client, env.ts.URL, http.MethodGet, "/api/me/watch", nil)
	if wStatusResp.StatusCode != http.StatusOK || int(wStatusBody["unread_count"].(float64)) != 0 {
		t.Fatalf("open-mode batch should auto-mark local_default alert rendered: %d %v", wStatusResp.StatusCode, wStatusBody)
	}

	waitForJobStatus(t, env.store, job1ID, StatusReadyToRender)
	waitForJobStatus(t, env.store, job2ID, StatusReadyToRender)

	// 5. 渲染上传 cover -> GET /cover + /publish-kit + /jianying-draft 全部免登录放行
	if _, err := env.store.ClaimNextWithWorkerID("local-gpu"); err != nil {
		t.Fatal(err)
	}
	upResp := uploadWorkerDoneWithCover(t, env.ts.URL, job1ID, "local-gpu", []byte("LOCAL-MP4"), []byte("LOCAL-POSTER"), []byte("LOCAL-COVER"))
	upResp.Body.Close()
	if upResp.StatusCode != http.StatusOK {
		t.Fatalf("open-mode upload failed: %d", upResp.StatusCode)
	}

	covResp, _ := client.Get(env.ts.URL + "/api/jobs/" + job1ID + "/cover")
	covResp.Body.Close()
	if covResp.StatusCode != http.StatusOK {
		t.Fatalf("open-mode cover failed: %d", covResp.StatusCode)
	}
	kitResp, kitBody := doClientJSON(t, client, env.ts.URL, http.MethodGet, "/api/jobs/"+job1ID+"/publish-kit", nil)
	if kitResp.StatusCode != http.StatusOK || kitBody["jianying_eligible"] != true {
		t.Fatalf("open-mode publish-kit mismatch: %d %v", kitResp.StatusCode, kitBody)
	}
	jyResp, err := client.Get(env.ts.URL + "/api/jobs/" + job1ID + "/jianying-draft?mode=meta")
	if err != nil {
		t.Fatal(err)
	}
	jyBytes, _ := io.ReadAll(jyResp.Body)
	jyResp.Body.Close()
	if jyResp.StatusCode != http.StatusOK || jyResp.Header.Get("X-Draft-Media-Included") != "false" {
		t.Fatalf("open-mode jianying-draft failed: status=%d", jyResp.StatusCode)
	}
	if _, err := zip.NewReader(bytes.NewReader(jyBytes), int64(len(jyBytes))); err != nil {
		t.Fatalf("open-mode jianying-draft invalid zip: %v", err)
	}
}

// 场景 7：统一估价与下单的 clip_source="preview" 边界校验一致性（EndSec <= MatchDurationSec + 30.0）
func TestPhase2UnifiedPreviewClipSourceConsistency(t *testing.T) {
	env := newPhase4TestEnv(t, true, nil, nil, nil)
	blockAnalysis(t, env.srv)

	// 写入有效预览缓存（MatchDurationSec = 1800）
	const matchID, steam32 = int64(99008877), int64(200300400)
	win := true
	now := time.Now()
	if err := env.store.UpsertPreview(matchID, steam32, &analyzer.Highlights{
		MatchID:          matchID,
		Steam32ID:        steam32,
		HeroName:         "npc_dota_hero_invoker",
		HeroCN:           "祈求者",
		Win:              &win,
		MatchDurationSec: 1800,
		Clips: []analyzer.Clip{
			{ID: "c1", Type: analyzer.TypeTripleKill, Label: analyzer.LabelTripleKill, StartSec: 600, EndSec: 620, Score: 80},
		},
	}, env.store.DemPath(matchID), now, now.Add(time.Hour)); err != nil {
		t.Fatalf("UpsertPreview: %v", err)
	}

	userClient := newJarClient(t)
	devLogin(t, userClient, env.ts.URL, "preview_sync_user", "user", 50)

	// Case A: 在边界内（end_sec = 1830 <= 1800 + 30）-> /api/billing/estimate 与 POST /api/jobs 均按 preview 计 10 积分
	inBoundPayload := map[string]any{
		"match_id":    matchID,
		"steam32_id":  steam32,
		"template_id": "esports-clean-16x9",
		"clip_source": "preview",
		"custom_clips": []map[string]any{
			{"start_sec": 1800, "end_sec": 1830, "label": "TRIPLE KILL"},
		},
	}
	estInResp, estInBody := doClientJSON(t, userClient, env.ts.URL, http.MethodPost, "/api/billing/estimate", inBoundPayload)
	if estInResp.StatusCode != http.StatusOK || estInBody["cost_credits"] != float64(10) {
		t.Fatalf("in-bounds estimate should cost 10, got %d %v", estInResp.StatusCode, estInBody)
	}
	jobInResp, jobInBody := doClientJSON(t, userClient, env.ts.URL, http.MethodPost, "/api/jobs", inBoundPayload)
	if jobInResp.StatusCode != http.StatusOK || jobInBody["cost_credits"] != float64(10) {
		t.Fatalf("in-bounds create job should cost 10, got %d %v", jobInResp.StatusCode, jobInBody)
	}

	// Case B: 超出边界（end_sec = 1831 > 1800 + 30）-> /api/billing/estimate、/api/jobs/batch/estimate、POST /api/jobs 均降级为 custom (+5 -> 15 积分)
	outBoundPayload := map[string]any{
		"match_id":    matchID,
		"steam32_id":  steam32,
		"template_id": "esports-clean-16x9",
		"clip_source": "preview",
		"custom_clips": []map[string]any{
			{"start_sec": 1800, "end_sec": 1831, "label": "OUT OF RANGE"},
		},
	}
	estOutResp, estOutBody := doClientJSON(t, userClient, env.ts.URL, http.MethodPost, "/api/billing/estimate", outBoundPayload)
	if estOutResp.StatusCode != http.StatusOK || estOutBody["cost_credits"] != float64(15) {
		t.Fatalf("out-of-bounds estimate should downgrade to custom cost=15, got %d %v", estOutResp.StatusCode, estOutBody)
	}
	jobOutResp, jobOutBody := doClientJSON(t, userClient, env.ts.URL, http.MethodPost, "/api/jobs", outBoundPayload)
	if jobOutResp.StatusCode != http.StatusOK || jobOutBody["cost_credits"] != float64(15) {
		t.Fatalf("out-of-bounds create job should downgrade to custom cost=15, got %d %v", jobOutResp.StatusCode, jobOutBody)
	}
	optsMap, _ := jobOutBody["render_options"].(map[string]any)
	if optsMap["clip_source"] != "custom" {
		t.Fatalf("out-of-bounds job should persist downgraded clip_source=custom, got %v", optsMap)
	}

	// 批量估价首项亦应为 15（base 10 + custom_clips 5）
	batchEstResp, batchEstBody := doClientJSON(t, userClient, env.ts.URL, http.MethodPost, "/api/jobs/batch/estimate", map[string]any{
		"match_id":     matchID,
		"steam32_id":   steam32,
		"template_ids": []string{"esports-clean-16x9", "douyin-headline-9x16"},
		"clip_source":  "preview",
		"custom_clips": []map[string]any{
			{"start_sec": 1800, "end_sec": 1831, "label": "OUT OF RANGE"},
		},
	})
	if batchEstResp.StatusCode != http.StatusOK {
		t.Fatalf("batch estimate status=%d body=%v", batchEstResp.StatusCode, batchEstBody)
	}
	items, _ := batchEstBody["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("expected 2 batch estimate items, got %v", batchEstBody)
	}
	firstDec, _ := items[0].(map[string]any)["decision"].(map[string]any)
	if firstDec["cost_credits"] != float64(15) {
		t.Fatalf("batch estimate first item should match single estimate cost=15, got %v", firstDec)
	}
}

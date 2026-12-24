package notify

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func openTestDB(t *testing.T) *sql.DB {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "notify_test.db")
	db, err := sql.Open("sqlite", dbPath+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

type mockIdentityProvider struct {
	caller CallerInfo
}

func (m mockIdentityProvider) Caller(_ *http.Request) CallerInfo {
	return m.caller
}

type mockJobLookup struct {
	jobs map[string]*JobSummary
}

func (m mockJobLookup) GetJobSummary(jobID string) (*JobSummary, error) {
	j, ok := m.jobs[jobID]
	if !ok {
		return nil, ErrJobNotFound
	}
	return j, nil
}

func TestConfigFromEnvDefaultsAndOverrides(t *testing.T) {
	t.Setenv("WECHAT_NOTIFY_PROVIDER", "")
	t.Setenv("WECHAT_SUBSCRIBE_MP_STATE", "")
	t.Setenv("WECHAT_NOTIFY_TIMEOUT_MS", "")
	t.Setenv("MODERATION_ENABLED", "")
	t.Setenv("MODERATION_EXTRA_WORDS", "")
	t.Setenv("WECHAT_MSG_SEC_CHECK", "")
	t.Setenv("MODERATION_TIMEOUT_MS", "")
	t.Setenv("MODERATION_FAIL_OPEN", "")

	cfg := ConfigFromEnv()
	if cfg.Provider != ProviderSandbox {
		t.Fatalf("expected default provider sandbox, got %q", cfg.Provider)
	}
	if cfg.EffectiveTemplateID() != DefaultSandboxTemplateID {
		t.Fatalf("expected default sandbox template id, got %q", cfg.EffectiveTemplateID())
	}
	if cfg.MiniProgramState != "formal" || cfg.SendTimeout != 10*time.Second {
		t.Fatalf("unexpected defaults: state=%q timeout=%v", cfg.MiniProgramState, cfg.SendTimeout)
	}
	if !cfg.ModerationEnabled || cfg.WeChatMsgSecCheck || !cfg.ModerationFailOpen {
		t.Fatalf("unexpected moderation defaults: %+v", cfg)
	}

	t.Setenv("WECHAT_NOTIFY_PROVIDER", "wechat")
	t.Setenv("WECHAT_SUBSCRIBE_TEMPLATE_ID", "tpl_live_123")
	t.Setenv("WECHAT_SUBSCRIBE_MP_STATE", "trial")
	t.Setenv("WECHAT_NOTIFY_TIMEOUT_MS", "4500")
	t.Setenv("MODERATION_ENABLED", "0")
	t.Setenv("MODERATION_EXTRA_WORDS", "违规词A, 违规词B，违规词C")
	t.Setenv("WECHAT_MSG_SEC_CHECK", "1")
	t.Setenv("MODERATION_TIMEOUT_MS", "1500")
	t.Setenv("MODERATION_FAIL_OPEN", "0")

	cfg2 := ConfigFromEnv()
	if cfg2.Provider != ProviderWeChat || cfg2.EffectiveTemplateID() != "tpl_live_123" || cfg2.MiniProgramState != "trial" {
		t.Fatalf("unexpected override cfg: %+v", cfg2)
	}
	if cfg2.SendTimeout != 4500*time.Millisecond || cfg2.ModerationTimeout != 1500*time.Millisecond {
		t.Fatalf("unexpected timeouts: send=%v mod=%v", cfg2.SendTimeout, cfg2.ModerationTimeout)
	}
	if cfg2.ModerationEnabled || !cfg2.WeChatMsgSecCheck || cfg2.ModerationFailOpen {
		t.Fatalf("unexpected moderation overrides: %+v", cfg2)
	}
	if len(cfg2.ModerationExtraWords) != 3 {
		t.Fatalf("expected 3 extra words, got %v", cfg2.ModerationExtraWords)
	}
}

func TestTokenManagerLifecycleAndConcurrency(t *testing.T) {
	var fetchCount atomic.Int32
	var expiresIn atomic.Int32
	expiresIn.Store(7200)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/cgi-bin/token" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("grant_type") != "client_credential" ||
			r.URL.Query().Get("appid") != "wx_app_1" ||
			r.URL.Query().Get("secret") != "top_secret_xyz" {
			t.Errorf("unexpected token query: %s", r.URL.RawQuery)
		}
		n := fetchCount.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "tok_" + string(rune('0'+n)),
			"expires_in":   expiresIn.Load(),
		})
	}))
	defer srv.Close()

	var mu sync.Mutex
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	nowFn := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
	}

	tm := NewTokenManager("wx_app_1", "top_secret_xyz",
		WithBaseURL(srv.URL),
		WithHTTPClient(srv.Client()),
		WithNowFunc(nowFn),
	)
	if !tm.Configured() {
		t.Fatal("expected TokenManager.Configured() == true")
	}

	// 1. 首次拉取
	tok1, err := tm.GetToken(context.Background())
	if err != nil {
		t.Fatalf("GetToken first: %v", err)
	}
	if tok1 != "tok_1" || fetchCount.Load() != 1 {
		t.Fatalf("got tok=%q fetches=%d", tok1, fetchCount.Load())
	}

	// 2. 缓存命中（推进 6899 秒，仍在 300s 安全余量之前）
	advance(6899 * time.Second)
	tokCached, err := tm.GetToken(context.Background())
	if err != nil || tokCached != "tok_1" || fetchCount.Load() != 1 {
		t.Fatalf("expected cache hit, got tok=%q err=%v fetches=%d", tokCached, err, fetchCount.Load())
	}

	// 3. 进入安全余量窗口自动续期
	advance(2 * time.Second)
	tok2, err := tm.GetToken(context.Background())
	if err != nil || tok2 != "tok_2" || fetchCount.Load() != 2 {
		t.Fatalf("expected auto refresh, got tok=%q err=%v fetches=%d", tok2, err, fetchCount.Load())
	}

	// 4. 短有效期（expires_in=100 <= 600）：提前量取 expires_in/2 = 50s
	expiresIn.Store(100)
	tm.Invalidate()
	tok3, err := tm.GetToken(context.Background())
	if err != nil || tok3 != "tok_3" || fetchCount.Load() != 3 {
		t.Fatalf("expected invalidate refresh, got tok=%q err=%v fetches=%d", tok3, err, fetchCount.Load())
	}
	advance(49 * time.Second)
	if tok, err := tm.GetToken(context.Background()); err != nil || tok != "tok_3" || fetchCount.Load() != 3 {
		t.Fatalf("expected short-ttl cache hit at 49s, got tok=%q err=%v fetches=%d", tok, err, fetchCount.Load())
	}
	advance(2 * time.Second)
	if tok, err := tm.GetToken(context.Background()); err != nil || tok != "tok_4" || fetchCount.Load() != 4 {
		t.Fatalf("expected short-ttl refresh at 51s, got tok=%q err=%v fetches=%d", tok, err, fetchCount.Load())
	}

	// 5. 并发 16 协程 -race 测试
	tm.Invalidate()
	beforeConc := fetchCount.Load()
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, gerr := tm.GetToken(context.Background()); gerr != nil {
				errs <- gerr
			}
		}()
	}
	wg.Wait()
	close(errs)
	for gerr := range errs {
		t.Fatalf("concurrent GetToken error: %v", gerr)
	}
	if fetchCount.Load() != beforeConc+1 {
		t.Fatalf("expected single-flight 1 fetch for 16 goroutines, got %d", fetchCount.Load()-beforeConc)
	}

	// 6. 验证错误中绝不泄露 appSecret
	deadTM := NewTokenManager("wx_app_1", "super_secret_should_not_leak",
		WithBaseURL("http://127.0.0.1:1"),
		WithHTTPClient(&http.Client{Timeout: 200 * time.Millisecond}),
	)
	_, err = deadTM.GetToken(context.Background())
	if err == nil {
		t.Fatal("expected error for unreachable endpoint")
	}
	if strings.Contains(err.Error(), "super_secret_should_not_leak") {
		t.Fatalf("error message leaked appSecret: %v", err)
	}
}

func TestStoreUpsertIdempotencyAndSentProtection(t *testing.T) {
	db := openTestDB(t)
	store, err := NewStore(db)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	sub1, err := store.UpsertPending(JobSubscription{
		JobID:      "job_1",
		UserID:     "u_1",
		MPOpenID:   "oid_1",
		TemplateID: "tpl_1",
		PagePath:   "pages/share/index?id=job_1",
	})
	if err != nil {
		t.Fatalf("UpsertPending first: %v", err)
	}
	if sub1.Status != SubStatusPending || sub1.ID <= 0 {
		t.Fatalf("unexpected sub1: %+v", sub1)
	}

	// 幂等更新 pending 的 page_path
	sub2, err := store.UpsertPending(JobSubscription{
		JobID:      "job_1",
		UserID:     "u_1",
		MPOpenID:   "oid_1",
		TemplateID: "tpl_1",
		PagePath:   "pages/share/index?id=job_1&t=tok123",
	})
	if err != nil {
		t.Fatalf("UpsertPending update: %v", err)
	}
	if sub2.ID != sub1.ID || sub2.PagePath != "pages/share/index?id=job_1&t=tok123" || sub2.Status != SubStatusPending {
		t.Fatalf("expected idempotent update on same row, got %+v", sub2)
	}

	// 标记为 sent 后，重复 UpsertPending 不得覆盖为 pending
	sentTime := time.Date(2026, 12, 19, 13, 0, 0, 0, time.UTC)
	if err := store.MarkSent(sub1.ID, sentTime); err != nil {
		t.Fatalf("MarkSent: %v", err)
	}
	sub3, err := store.UpsertPending(JobSubscription{
		JobID:      "job_1",
		UserID:     "u_1",
		MPOpenID:   "oid_other",
		TemplateID: "tpl_1",
		PagePath:   "pages/share/index?id=overwrite",
	})
	if err != nil {
		t.Fatalf("UpsertPending after sent: %v", err)
	}
	if sub3.Status != SubStatusSent || sub3.PagePath != "pages/share/index?id=job_1&t=tok123" || sub3.MPOpenID != "oid_1" {
		t.Fatalf("sent subscription was overwritten: %+v", sub3)
	}

	pending, err := store.ListPendingByJob("job_1")
	if err != nil || len(pending) != 0 {
		t.Fatalf("expected 0 pending after sent, got %d err=%v", len(pending), err)
	}

	// MarkFailed 截断超长错误信息（<= 256 runes）
	subFail, err := store.UpsertPending(JobSubscription{
		JobID:      "job_2",
		UserID:     "u_2",
		MPOpenID:   "oid_2",
		TemplateID: "tpl_1",
		PagePath:   "pages/share/index?id=job_2",
	})
	if err != nil {
		t.Fatalf("UpsertPending job_2: %v", err)
	}
	longErr := strings.Repeat("错", 300)
	if err := store.MarkFailed(subFail.ID, longErr); err != nil {
		t.Fatalf("MarkFailed: %v", err)
	}
	gotFail, err := store.GetByKey("job_2", "u_2", "tpl_1")
	if err != nil {
		t.Fatalf("GetByKey: %v", err)
	}
	if gotFail.Status != SubStatusFailed || len([]rune(gotFail.Error)) != 256 {
		t.Fatalf("expected failed with 256-rune error, got status=%q len=%d", gotFail.Status, len([]rune(gotFail.Error)))
	}
}

func TestSenderWeChatRetry40001AndFail43101AndNoopDegrade(t *testing.T) {
	// 1. 缺失凭证时 wechat 优雅降级为 *NoopSender
	noopCfg := Config{Provider: ProviderWeChat}
	noopSender := NewSender(noopCfg, NewTokenManager("", ""), discardLogger())
	if _, ok := noopSender.(*NoopSender); !ok {
		t.Fatalf("expected *NoopSender on missing credentials, got %T", noopSender)
	}
	if err := noopSender.Send(context.Background(), SubscribeMessage{ToUser: "oid", TemplateID: "tpl"}); err != nil {
		t.Fatalf("NoopSender.Send should return nil, got %v", err)
	}

	// 2. WeChatSender mock：测试成功下发、40001 自动刷新重试成功、43101 失败不重试风暴
	var tokenFetches atomic.Int32
	var sendCalls atomic.Int32
	var mode atomic.Int32 // 0=ok, 1=40001_then_ok, 2=43101

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cgi-bin/token":
			n := tokenFetches.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "wx_tok_" + string(rune('0'+n)),
				"expires_in":   7200,
			})
		case "/cgi-bin/message/subscribe/send":
			call := sendCalls.Add(1)
			var body SubscribeMessage
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode send body: %v", err)
			}
			switch mode.Load() {
			case 0:
				_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0, "errmsg": "ok"})
			case 1:
				if r.URL.Query().Get("access_token") == "wx_tok_1" {
					_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 40001, "errmsg": "invalid credential"})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0, "errmsg": "ok"})
			case 2:
				_ = call
				_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 43101, "errmsg": "user refuse to accept the msg"})
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	tm := NewTokenManager("app1", "sec1", WithBaseURL(srv.URL), WithHTTPClient(srv.Client()))
	sender := NewWeChatSender(tm, srv.URL, srv.Client(), discardLogger())

	msg := SubscribeMessage{
		ToUser:     "mp_openid_1",
		TemplateID: "tpl_real",
		Page:       "pages/share/index?id=j1",
		Data:       map[string]SubscribeField{"thing1": {Value: "影魔 高光集锦"}},
	}

	// 成功下发
	mode.Store(0)
	if err := sender.Send(context.Background(), msg); err != nil {
		t.Fatalf("WeChatSender ok: %v", err)
	}

	// 40001 自动刷 token 重试成功
	mode.Store(1)
	sendCalls.Store(0)
	if err := sender.Send(context.Background(), msg); err != nil {
		t.Fatalf("WeChatSender 40001 retry expected success, got %v", err)
	}
	if sendCalls.Load() != 2 || tokenFetches.Load() != 2 {
		t.Fatalf("expected 2 send calls & 2 token fetches on 40001 retry, got sends=%d tokens=%d",
			sendCalls.Load(), tokenFetches.Load())
	}

	// 43101 用户拒收：直接失败，绝不重试
	mode.Store(2)
	sendCalls.Store(0)
	err := sender.Send(context.Background(), msg)
	if err == nil || !strings.Contains(err.Error(), "43101") {
		t.Fatalf("expected 43101 error, got %v", err)
	}
	if sendCalls.Load() != 1 {
		t.Fatalf("expected no retry on 43101, got %d calls", sendCalls.Load())
	}
}

func TestDispatcherAsyncSandboxWeChatAndCloseRace(t *testing.T) {
	db := openTestDB(t)
	store, err := NewStore(db)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	// 创建 done 与 failed 两条待推送订阅
	if _, err := store.UpsertPending(JobSubscription{
		JobID:      "job_done_1",
		UserID:     "u_1",
		MPOpenID:   "oid_1",
		TemplateID: DefaultSandboxTemplateID,
		PagePath:   "pages/share/index?id=job_done_1&t=st1",
	}); err != nil {
		t.Fatalf("upsert done sub: %v", err)
	}
	if _, err := store.UpsertPending(JobSubscription{
		JobID:      "job_fail_1",
		UserID:     "u_2",
		MPOpenID:   "oid_2",
		TemplateID: DefaultSandboxTemplateID,
		PagePath:   "pages/share/index?id=job_fail_1",
	}); err != nil {
		t.Fatalf("upsert fail sub: %v", err)
	}

	sandbox := NewSandboxSender(discardLogger())
	cfg := Config{Provider: ProviderSandbox, MaxConcurrency: 2, SendTimeout: 5 * time.Second}
	disp := NewDispatcher(store, sandbox, cfg, discardLogger())

	completedAt := time.Date(2026, 12, 19, 13, 30, 0, 0, time.UTC) // UTC+8 => 2026-12-19 21:30
	disp.DispatchJobTerminal(JobTerminalEvent{
		JobID:       "job_done_1",
		MatchID:     8123456789,
		Status:      "done",
		HeroCN:      "影魔",
		KDA:         "18/2/9",
		ShareToken:  "st1",
		CompletedAt: completedAt,
	})
	disp.DispatchJobTerminal(JobTerminalEvent{
		JobID:       "job_fail_1",
		MatchID:     8123456790,
		Status:      "failed",
		HeroCN:      "祈求者卡尔超长英雄名称测试截断逻辑验证专用字段",
		Reason:      "回放文件解析超时超过系统上限需要截断处理展示测试",
		CompletedAt: completedAt,
	})
	disp.Wait()

	records := sandbox.Records()
	if len(records) != 2 {
		t.Fatalf("expected 2 sandbox records, got %d", len(records))
	}

	var doneMsg, failMsg *SubscribeMessage
	for i := range records {
		if records[i].ToUser == "oid_1" {
			doneMsg = &records[i]
		}
		if records[i].ToUser == "oid_2" {
			failMsg = &records[i]
		}
	}
	if doneMsg == nil || failMsg == nil {
		t.Fatalf("missing expected messages: %+v", records)
	}
	if doneMsg.Data["thing1"].Value != "影魔 高光集锦" ||
		doneMsg.Data["phrase2"].Value != "已生成" ||
		doneMsg.Data["thing3"].Value != "KDA 18/2/9 · 点击观看" ||
		doneMsg.Data["time4"].Value != "2026-12-19 21:30" {
		t.Fatalf("unexpected done message fields: %+v", doneMsg.Data)
	}
	if failMsg.Data["phrase2"].Value != "生成失败" ||
		len([]rune(failMsg.Data["thing1"].Value)) > 20 ||
		len([]rune(failMsg.Data["thing3"].Value)) > 20 {
		t.Fatalf("unexpected fail message truncation: %+v", failMsg.Data)
	}

	subDone, _ := store.GetByKey("job_done_1", "u_1", DefaultSandboxTemplateID)
	subFail, _ := store.GetByKey("job_fail_1", "u_2", DefaultSandboxTemplateID)
	if subDone.Status != SubStatusSent || subFail.Status != SubStatusSent {
		t.Fatalf("expected both subscriptions marked sent, got done=%q fail=%q", subDone.Status, subFail.Status)
	}

	// Close 幂等与并发停机安全：Close 后继续 Dispatch 不 panic、不触发发送
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			disp.DispatchJobTerminal(JobTerminalEvent{JobID: "job_done_1", Status: "done"})
		}()
	}
	disp.Close()
	disp.Close() // 幂等
	wg.Wait()

	if _, err := store.UpsertPending(JobSubscription{
		JobID:      "job_after_close",
		UserID:     "u_3",
		MPOpenID:   "oid_3",
		TemplateID: DefaultSandboxTemplateID,
	}); err != nil {
		t.Fatalf("upsert after close: %v", err)
	}
	disp.DispatchJobTerminal(JobTerminalEvent{JobID: "job_after_close", Status: "done"})
	disp.Wait()
	if len(sandbox.Records()) != 2 {
		t.Fatalf("expected no dispatch after Close, got %d records", len(sandbox.Records()))
	}
}

func TestHandlersSubscribeAuthOwnershipValidationAndAntiSpoof(t *testing.T) {
	db := openTestDB(t)
	store, err := NewStore(db)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	lookup := mockJobLookup{
		jobs: map[string]*JobSummary{
			"job_queued": {JobID: "job_queued", UserID: "u_owner", Status: "queued", ShareToken: "sh_abc"},
			"job_done":   {JobID: "job_done", UserID: "u_owner", Status: "done", ShareToken: "sh_done"},
			"job_failed": {JobID: "job_failed", UserID: "u_owner", Status: "failed"},
		},
	}

	doReq := func(cfg Config, caller CallerInfo, jobID, body string) *httptest.ResponseRecorder {
		h := NewHandlers(store, lookup, mockIdentityProvider{caller: caller}, cfg)
		mux := http.NewServeMux()
		h.Register(mux)
		req := httptest.NewRequest(http.MethodPost, "/api/jobs/"+jobID+"/subscribe", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	sandboxCfg := Config{Provider: ProviderSandbox}
	ownerCaller := CallerInfo{UserID: "u_owner", Role: "user", Authenticated: true}

	// 401 未登录
	rec := doReq(sandboxCfg, CallerInfo{}, "job_queued", `{}`)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d: %s", rec.Code, rec.Body.String())
	}

	// 404 任务不存在
	rec = doReq(sandboxCfg, ownerCaller, "job_missing", `{}`)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d: %s", rec.Code, rec.Body.String())
	}

	// 403 非归属普通用户
	otherCaller := CallerInfo{UserID: "u_other", Role: "user", Authenticated: true}
	rec = doReq(sandboxCfg, otherCaller, "job_queued", `{}`)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d: %s", rec.Code, rec.Body.String())
	}

	// 409 终态任务（done & failed）
	for _, jid := range []string{"job_done", "job_failed"} {
		rec = doReq(sandboxCfg, ownerCaller, jid, `{}`)
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "JOB_ALREADY_TERMINAL") {
			t.Fatalf("expected 409 JOB_ALREADY_TERMINAL for %s, got %d: %s", jid, rec.Code, rec.Body.String())
		}
	}

	// 400 page_path 安全防护（路径穿越 / 外链 / CRLF / 非 pages/ 开头）
	badPaths := []string{
		`{"page_path":"pages/../secret"}`,
		`{"page_path":"https://evil.example/x"}`,
		`{"page_path":"pages/share/index\r\nX-Inject: 1"}`,
		`{"page_path":"other/index"}`,
	}
	for _, bp := range badPaths {
		rec = doReq(sandboxCfg, ownerCaller, "job_queued", bp)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for bad page_path %s, got %d: %s", bp, rec.Code, rec.Body.String())
		}
	}

	// 400 请求体超过 16 KiB
	hugeBody := `{"page_path":"pages/` + strings.Repeat("a", 17*1024) + `"}`
	rec = doReq(sandboxCfg, ownerCaller, "job_queued", hugeBody)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for >16KiB body, got %d", rec.Code)
	}

	// wechat 模式防伪造：忽略客户端 mock_openid，缺服务端 MPOpenID 返回 400 MISSING_MP_OPENID
	wechatCfg := Config{Provider: ProviderWeChat, SubscribeTemplateID: "tpl_wx_1"}
	rec = doReq(wechatCfg, ownerCaller, "job_queued", `{"mock_openid":"forged_openid_999"}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "MISSING_MP_OPENID") {
		t.Fatalf("expected 400 MISSING_MP_OPENID in wechat mode, got %d: %s", rec.Code, rec.Body.String())
	}

	// wechat 模式缺少 template_id 返回 400 MISSING_TEMPLATE_ID
	wxCaller := CallerInfo{UserID: "u_owner", Role: "user", MPOpenID: "real_server_openid", Authenticated: true}
	rec = doReq(Config{Provider: ProviderWeChat}, wxCaller, "job_queued", `{}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "MISSING_TEMPLATE_ID") {
		t.Fatalf("expected 400 MISSING_TEMPLATE_ID, got %d: %s", rec.Code, rec.Body.String())
	}

	// wechat 模式正常成功且落库的是服务端真实 MPOpenID（彻底忽略 mock_openid）
	rec = doReq(wechatCfg, wxCaller, "job_queued", `{"mock_openid":"forged_openid_999"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 in wechat mode, got %d: %s", rec.Code, rec.Body.String())
	}
	stored, err := store.GetByKey("job_queued", "u_owner", "tpl_wx_1")
	if err != nil {
		t.Fatalf("GetByKey: %v", err)
	}
	if stored.MPOpenID != "real_server_openid" {
		t.Fatalf("expected server MPOpenID, got %q", stored.MPOpenID)
	}
	if stored.PagePath != "pages/share/index?id=job_queued&t=sh_abc" {
		t.Fatalf("unexpected auto page_path: %q", stored.PagePath)
	}

	// sandbox 模式默认成功（自动补全模板与 page_path）
	rec = doReq(sandboxCfg, ownerCaller, "job_queued", `{}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 in sandbox mode, got %d: %s", rec.Code, rec.Body.String())
	}
	var okResp struct {
		OK             bool   `json:"ok"`
		SubscriptionID int64  `json:"subscription_id"`
		TemplateID     string `json:"template_id"`
		Status         string `json:"status"`
		Provider       string `json:"provider"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &okResp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !okResp.OK || okResp.SubscriptionID <= 0 || okResp.TemplateID != DefaultSandboxTemplateID || okResp.Provider != ProviderSandbox {
		t.Fatalf("unexpected sandbox subscribe resp: %+v", okResp)
	}
}

func TestModeratorLocalFilterAndWeChatMsgSecCheck(t *testing.T) {
	// 1. 本地规范化敏感词过滤（含大小写、空格/星号/全角/零宽插符与 MODERATION_EXTRA_WORDS）
	localMod := NewModerator(Config{
		ModerationEnabled:    true,
		ModerationExtraWords: []string{"定制违禁词"},
	}, nil, discardLogger())

	blockedCases := []string{
		"澳门赌场首充",
		"赌 * 博 稳赢",
		"色\u200b情主播",
		"ＣＡＳＩＮＯ VIP",
		"CaSiNo_Club",
		"定·制—违*禁词",
	}
	for _, text := range blockedCases {
		res := localMod.CheckText(context.Background(), text, "")
		if res.Allowed || res.Source != "local" || res.Message == "" {
			t.Fatalf("expected local block for %q, got %+v", text, res)
		}
	}

	allowedCases := []string{
		"",
		"影魔绝活哥",
		"超神暴走 2026",
		"TI 冠军中单 · 肉山翻盘",
		"RAMPAGE MVP",
	}
	for _, text := range allowedCases {
		res := localMod.CheckText(context.Background(), text, "")
		if !res.Allowed {
			t.Fatalf("expected normal esports tag %q to pass, got %+v", text, res)
		}
	}

	// 2. 微信 wxa/msg_sec_check v2 适配
	var scenario atomic.Int32 // 0=pass, 1=risky, 2=87014, 3=timeout, 4=40001_then_pass
	var lastPayload bytes.Buffer
	var payloadMu sync.Mutex

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cgi-bin/token":
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "sec_tok", "expires_in": 7200})
		case "/wxa/msg_sec_check":
			body, _ := io.ReadAll(r.Body)
			payloadMu.Lock()
			lastPayload.Reset()
			lastPayload.Write(body)
			payloadMu.Unlock()

			switch scenario.Load() {
			case 0:
				_ = json.NewEncoder(w).Encode(map[string]any{
					"errcode": 0,
					"errmsg":  "ok",
					"result":  map[string]any{"suggest": "pass", "label": 100},
				})
			case 1:
				_ = json.NewEncoder(w).Encode(map[string]any{
					"errcode": 0,
					"errmsg":  "ok",
					"result":  map[string]any{"suggest": "risky", "label": 20001},
				})
			case 2:
				_ = json.NewEncoder(w).Encode(map[string]any{
					"errcode": 87014,
					"errmsg":  "risky content",
				})
			case 3:
				time.Sleep(250 * time.Millisecond)
				_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0})
			case 4:
				scenario.Store(0)
				_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 40001, "errmsg": "expired"})
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	tm := NewTokenManager("app_sec", "sec_key", WithBaseURL(srv.URL), WithHTTPClient(srv.Client()))

	// pass + 验证 v2 openid 载荷
	scenario.Store(0)
	wxModOpen := NewModerator(Config{
		ModerationEnabled:  true,
		WeChatMsgSecCheck:  true,
		WeChatAPIBaseURL:   srv.URL,
		ModerationTimeout:  80 * time.Millisecond,
		ModerationFailOpen: true,
	}, tm, discardLogger())

	res := wxModOpen.CheckText(context.Background(), "高光影魔", "mp_openid_v2")
	if !res.Allowed || res.Degraded {
		t.Fatalf("expected wechat pass, got %+v", res)
	}
	payloadMu.Lock()
	raw := lastPayload.String()
	payloadMu.Unlock()
	if !strings.Contains(raw, `"version":2`) || !strings.Contains(raw, `"openid":"mp_openid_v2"`) {
		t.Fatalf("expected v2 payload with openid, got %s", raw)
	}

	// risky 拦截
	scenario.Store(1)
	res = wxModOpen.CheckText(context.Background(), "高光影魔", "mp_openid_v2")
	if res.Allowed || res.Source != "wechat" {
		t.Fatalf("expected wechat risky block, got %+v", res)
	}

	// 87014 拦截（无 openid 时走 v1 载荷）
	scenario.Store(2)
	res = wxModOpen.CheckText(context.Background(), "高光影魔", "")
	if res.Allowed || res.Source != "wechat" {
		t.Fatalf("expected wechat 87014 block, got %+v", res)
	}
	payloadMu.Lock()
	rawV1 := lastPayload.String()
	payloadMu.Unlock()
	if strings.Contains(rawV1, `"version":2`) {
		t.Fatalf("expected v1 payload without openid, got %s", rawV1)
	}

	// 40001 自动刷新重试后放行
	scenario.Store(4)
	res = wxModOpen.CheckText(context.Background(), "高光影魔", "mp_openid_v2")
	if !res.Allowed {
		t.Fatalf("expected pass after 40001 retry, got %+v", res)
	}

	// 超时在 fail_open=true 下放行并标记 Degraded=true
	scenario.Store(3)
	res = wxModOpen.CheckText(context.Background(), "高光影魔", "mp_openid_v2")
	if !res.Allowed || !res.Degraded {
		t.Fatalf("expected fail-open degraded allow on timeout, got %+v", res)
	}

	// 超时在 fail_open=false 下拦截
	wxModClosed := NewModerator(Config{
		ModerationEnabled:  true,
		WeChatMsgSecCheck:  true,
		WeChatAPIBaseURL:   srv.URL,
		ModerationTimeout:  80 * time.Millisecond,
		ModerationFailOpen: false,
	}, tm, discardLogger())
	res = wxModClosed.CheckText(context.Background(), "高光影魔", "mp_openid_v2")
	if res.Allowed || res.Source != "wechat" {
		t.Fatalf("expected fail-closed reject on timeout, got %+v", res)
	}
}

func TestSubscribeRejectsCancelledJobAndDeletePendingByJob(t *testing.T) {
	db := openTestDB(t)
	store, err := NewStore(db)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	lookup := mockJobLookup{
		jobs: map[string]*JobSummary{
			"job_cancelled": {
				JobID:  "job_cancelled",
				UserID: "u_1",
				Status: "cancelled",
			},
			"job_active": {
				JobID:  "job_active",
				UserID: "u_1",
				Status: "rendering",
			},
		},
	}
	idProv := mockIdentityProvider{
		caller: CallerInfo{
			UserID:        "u_1",
			Role:          "user",
			MPOpenID:      "mp_open_1",
			Authenticated: true,
		},
	}
	cfg := Config{Provider: ProviderSandbox}
	h := NewHandlers(store, lookup, idProv, cfg)
	mux := http.NewServeMux()
	h.Register(mux)

	// 1. Subscribing to a cancelled job -> 409 JOB_ALREADY_TERMINAL
	req := httptest.NewRequest(http.MethodPost, "/api/jobs/job_cancelled/subscribe", strings.NewReader(`{}`))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 for cancelled job subscribe, got %d body=%s", rec.Code, rec.Body.String())
	}
	var errResp apiError
	if err := json.Unmarshal(rec.Body.Bytes(), &errResp); err != nil {
		t.Fatalf("unmarshal error: %v", err)
	}
	if errResp.Code != "JOB_ALREADY_TERMINAL" {
		t.Fatalf("expected JOB_ALREADY_TERMINAL, got %+v", errResp)
	}

	// 2. DeletePendingByJob removes only pending subscriptions of target job, keeping sent & other jobs intact
	subPending, err := store.UpsertPending(JobSubscription{
		JobID:      "job_active",
		UserID:     "u_1",
		MPOpenID:   "mp_open_1",
		TemplateID: "tpl_pending",
	})
	if err != nil || subPending == nil {
		t.Fatalf("UpsertPending pending: %v", err)
	}
	subSent, err := store.UpsertPending(JobSubscription{
		JobID:      "job_active",
		UserID:     "u_1",
		MPOpenID:   "mp_open_1",
		TemplateID: "tpl_sent",
	})
	if err != nil || subSent == nil {
		t.Fatalf("UpsertPending sent: %v", err)
	}
	if err := store.MarkSent(subSent.ID, time.Now().UTC()); err != nil {
		t.Fatalf("MarkSent: %v", err)
	}
	if _, err := store.UpsertPending(JobSubscription{
		JobID:      "job_other",
		UserID:     "u_1",
		MPOpenID:   "mp_open_1",
		TemplateID: "tpl_pending",
	}); err != nil {
		t.Fatalf("UpsertPending other: %v", err)
	}

	deleted, err := store.DeletePendingByJob("job_active")
	if err != nil {
		t.Fatalf("DeletePendingByJob: %v", err)
	}
	if deleted != 1 {
		t.Fatalf("expected 1 pending subscription deleted, got %d", deleted)
	}
	remPending, err := store.ListPendingByJob("job_active")
	if err != nil || len(remPending) != 0 {
		t.Fatalf("expected 0 pending subscriptions left for job_active, got %v err=%v", remPending, err)
	}
	remAll, err := store.ListByJob("job_active")
	if err != nil || len(remAll) != 1 || remAll[0].Status != SubStatusSent {
		t.Fatalf("expected sent subscription preserved, got %+v err=%v", remAll, err)
	}
	otherPending, err := store.ListPendingByJob("job_other")
	if err != nil || len(otherPending) != 1 {
		t.Fatalf("expected job_other pending subscription untouched, got %+v err=%v", otherPending, err)
	}
}

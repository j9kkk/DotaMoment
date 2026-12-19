package jobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/j9kkk/dotamoment/internal/analyzer"
	"github.com/j9kkk/dotamoment/internal/auth"
	"github.com/j9kkk/dotamoment/internal/billing"
	"github.com/j9kkk/dotamoment/internal/obs"
)

func TestReaperConfigFromEnv(t *testing.T) {
	t.Setenv("RENDER_LEASE_TIMEOUT_SEC", "")
	t.Setenv("ANALYZE_TIMEOUT_SEC", "")
	t.Setenv("JOB_MAX_RETRIES", "")
	t.Setenv("REAPER_INTERVAL_SEC", "")
	t.Setenv("WORKER_OFFLINE_SEC", "")

	def := ReaperConfigFromEnv()
	if def.RenderLeaseTimeout != 180*time.Second || def.AnalyzeTimeout != 900*time.Second ||
		def.MaxRetries != 1 || def.Interval != 30*time.Second || def.WorkerOfflineAfter != 120*time.Second {
		t.Fatalf("默认 Reaper 配置不符: %+v", def)
	}

	t.Setenv("RENDER_LEASE_TIMEOUT_SEC", "240")
	t.Setenv("ANALYZE_TIMEOUT_SEC", "600")
	t.Setenv("JOB_MAX_RETRIES", "0")
	t.Setenv("REAPER_INTERVAL_SEC", "15")
	t.Setenv("WORKER_OFFLINE_SEC", "90")

	custom := ReaperConfigFromEnv()
	if custom.RenderLeaseTimeout != 240*time.Second || custom.AnalyzeTimeout != 600*time.Second ||
		custom.MaxRetries != 0 || custom.Interval != 15*time.Second || custom.WorkerOfflineAfter != 90*time.Second {
		t.Fatalf("自定义 Reaper 配置不符: %+v", custom)
	}

	// 非法值回退默认值
	t.Setenv("RENDER_LEASE_TIMEOUT_SEC", "0")
	t.Setenv("JOB_MAX_RETRIES", "-2")
	t.Setenv("REAPER_INTERVAL_SEC", "abc")
	bad := ReaperConfigFromEnv()
	if bad.RenderLeaseTimeout != 180*time.Second || bad.MaxRetries != 1 || bad.Interval != 30*time.Second {
		t.Fatalf("非法 Reaper 配置未回退默认值: %+v", bad)
	}
}

func TestReaperRenderingRequeueThenFailAndAnalyzeTimeout(t *testing.T) {
	s := newTestStore(t)
	now := time.Now()

	// 1) 创建 rendering 任务并由 gpu-1 领取
	if _, err := s.Create("rd1", 1001, 2001, ""); err != nil {
		t.Fatal(err)
	}
	h := &analyzer.Highlights{MatchID: 1001, Steam32ID: 2001, Clips: []analyzer.Clip{{ID: "clip-1"}}}
	if err := s.SetReadyToRender("rd1", h, s.DemPath(1001)); err != nil {
		t.Fatal(err)
	}
	claimed, err := s.ClaimNextWithWorkerID("gpu-1")
	if err != nil || claimed == nil || claimed.WorkerID != "gpu-1" {
		t.Fatalf("ClaimNextWithWorkerID 失败: %+v err=%v", claimed, err)
	}

	// 2) 创建 analyzing 任务
	if _, err := s.Create("an1", 1002, 2002, ""); err != nil {
		t.Fatal(err)
	}

	// 将 updated_at 回拨模拟超时
	if _, err := s.db.Exec(`UPDATE jobs SET updated_at = ? WHERE id = ?`, now.Add(-200*time.Second).Unix(), "rd1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE jobs SET updated_at = ? WHERE id = ?`, now.Add(-1000*time.Second).Unix(), "an1"); err != nil {
		t.Fatal(err)
	}

	var finishMu sync.Mutex
	cfg := DefaultReaperConfig()
	cfg.RenderLeaseTimeout = 180 * time.Second
	cfg.AnalyzeTimeout = 900 * time.Second
	cfg.MaxRetries = 1
	reaper := NewReaper(s, cfg)
	reaper.SetFinishMutex(&finishMu)
	reaper.nowFunc = func() time.Time { return now }

	// 第 1 次扫描：rd1 重排（retry_count=1, worker_id=''），an1 置为 failed。
	rep1, err := reaper.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("第 1 次 RunOnce 失败: %v", err)
	}
	if rep1.RenderRequeued != 1 || rep1.RenderFailed != 0 || rep1.AnalyzeFailed != 1 {
		t.Fatalf("第 1 次扫描计数不符: %+v", rep1)
	}
	if len(rep1.FailedJobIDs) != 1 || rep1.FailedJobIDs[0] != "an1" {
		t.Fatalf("FailedJobIDs 不符: %+v", rep1.FailedJobIDs)
	}

	rd1, _ := s.Get("rd1")
	if rd1.Status != StatusReadyToRender || rd1.Stage != "requeued_lease_timeout" || rd1.Progress != 0 || rd1.RetryCount != 1 || rd1.WorkerID != "" {
		t.Fatalf("首次超时重排后 rd1 状态不符: %+v", rd1)
	}

	// 旧 worker-1 此时心跳或上报结果必须被拒绝
	if err := s.UpdateWorkerWithID("rd1", "gpu-1", "encoding", 50); !errors.Is(err, ErrNotRendering) {
		t.Fatalf("重排后旧 worker 心跳应返回 ErrNotRendering，实际 %v", err)
	}

	// an1 超时失败后，迟到的 SetReadyToRender 必须返回 ErrNotAnalyzing 且不覆盖 failed 状态
	an1, _ := s.Get("an1")
	if an1.Status != StatusFailed || an1.Error == "" {
		t.Fatalf("an1 应被标记超时失败: %+v", an1)
	}
	if err := s.SetReadyToRender("an1", h, s.DemPath(1002)); !errors.Is(err, ErrNotAnalyzing) {
		t.Fatalf("已超时的 analyzing 任务 SetReadyToRender 应返回 ErrNotAnalyzing，实际 %v", err)
	}
	an1After, _ := s.Get("an1")
	if an1After.Status != StatusFailed || an1After.Error != an1.Error {
		t.Fatalf("an1 失败状态被迟到写入覆盖: %+v", an1After)
	}

	// 3) gpu-2 重新领取 rd1 后再次失联，第 2 次扫描超过 MaxRetries=1 应直接置为 failed
	claimed2, err := s.ClaimNextWithWorkerID("gpu-2")
	if err != nil || claimed2 == nil || claimed2.ID != "rd1" || claimed2.WorkerID != "gpu-2" || claimed2.RetryCount != 1 {
		t.Fatalf("二次领取结果不符: %+v err=%v", claimed2, err)
	}
	if _, err := s.db.Exec(`UPDATE jobs SET updated_at = ? WHERE id = ?`, now.Add(-200*time.Second).Unix(), "rd1"); err != nil {
		t.Fatal(err)
	}

	rep2, err := reaper.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("第 2 次 RunOnce 失败: %v", err)
	}
	if rep2.RenderRequeued != 0 || rep2.RenderFailed != 1 || rep2.AnalyzeFailed != 0 {
		t.Fatalf("第 2 次扫描计数不符: %+v", rep2)
	}
	if len(rep2.FailedJobIDs) != 1 || rep2.FailedJobIDs[0] != "rd1" {
		t.Fatalf("第 2 次 FailedJobIDs 不符: %+v", rep2.FailedJobIDs)
	}
	rd1Final, _ := s.Get("rd1")
	if rd1Final.Status != StatusFailed || rd1Final.WorkerID != "" || rd1Final.Error == "" {
		t.Fatalf("二次超时后 rd1 应置为 failed: %+v", rd1Final)
	}
}

func TestReaperWorkerOfflineAndRecoveryAlerts(t *testing.T) {
	s := newTestStore(t)

	var (
		mu     sync.Mutex
		events []string
	)
	webhook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err == nil {
			if ev, ok := body["event"].(string); ok {
				mu.Lock()
				events = append(events, ev)
				mu.Unlock()
			}
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(webhook.Close)

	alerter := obs.NewAlerter(obs.AlertConfig{
		WebhookURL: webhook.URL,
		Format:     obs.AlertFormatGeneric,
		Cooldown:   10 * time.Minute,
		Timeout:    2 * time.Second,
	})
	reg := NewWorkerRegistry()

	base := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	curNow := base

	cfg := DefaultReaperConfig()
	cfg.WorkerOfflineAfter = 120 * time.Second
	reaper := NewReaper(s, cfg)
	reaper.SetWorkerRegistry(reg)
	reaper.SetAlerter(alerter)
	reaper.nowFunc = func() time.Time { return curNow }

	// 1) 从未见过 Worker：绝不触发离线告警。
	if _, err := reaper.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	alerter.Wait()
	mu.Lock()
	if len(events) != 0 {
		mu.Unlock()
		t.Fatalf("未见过 Worker 不应告警，实际收到: %v", events)
	}
	mu.Unlock()

	// 2) Worker 上线后超过 120s 无心跳 -> 触发 worker_offline。
	reg.Touch("gpu-host-1", base)
	curNow = base.Add(150 * time.Second)
	if _, err := reaper.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	alerter.Wait()

	mu.Lock()
	if len(events) != 1 || events[0] != "worker_offline" {
		mu.Unlock()
		t.Fatalf("应收到 worker_offline 告警，实际: %v", events)
	}
	mu.Unlock()

	// 3) 恢复上线 -> 重置冷却并触发 worker_recovered。
	curNow = base.Add(160 * time.Second)
	reg.Touch("gpu-host-1", curNow)
	if _, err := reaper.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	alerter.Wait()

	mu.Lock()
	if len(events) != 2 || events[1] != "worker_recovered" {
		mu.Unlock()
		t.Fatalf("恢复上线后应收到 worker_recovered，实际: %v", events)
	}
	mu.Unlock()
}

func TestReaperRunStopsOnContextCancel(t *testing.T) {
	s := newTestStore(t)
	cfg := DefaultReaperConfig()
	cfg.Interval = time.Hour
	reaper := NewReaper(s, cfg)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		reaper.Run(ctx)
	}()

	time.Sleep(25 * time.Millisecond)
	cancel()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Reaper.Run 未在 context 取消后及时退出")
	}
}

func TestReaperSingleTxRefundOnTimeoutNotOnRequeue(t *testing.T) {
	s := newTestStore(t)
	authStore, err := auth.NewStore(s.DB(), auth.Config{Enabled: true, SessionSecret: "test-secret"})
	if err != nil {
		t.Fatal(err)
	}
	billingStore, err := billing.NewStore(s.DB(), billing.DefaultPricingConfig())
	if err != nil {
		t.Fatal(err)
	}
	s.SetLifecycleHooks(NewBillingLifecycleHooks(authStore, billingStore))

	userID := "u_reaper_test"
	if err := billingStore.Grant(userID, 30, billing.LedgerKindTopup, billing.RefTypeOrder, "ord1", "ord1", "test"); err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	// 1. 创建一个冻结 10 积分的 rendering 任务 + 一个冻结 10 积分的 analyzing 任务
	if _, err := s.CreateWithBillingTx(CreateParams{
		ID: "rd_bill", MatchID: 5001, Steam32ID: 100, UserID: userID, CostCredits: 10, BillingState: BillingStateFrozen,
	}, func(tx *sql.Tx) error {
		return billingStore.FreezeTx(tx, userID, 10, "rd_bill")
	}); err != nil {
		t.Fatal(err)
	}
	h := &analyzer.Highlights{MatchID: 5001, Steam32ID: 100, Clips: []analyzer.Clip{{ID: "c1"}}}
	if err := s.SetReadyToRender("rd_bill", h, s.DemPath(5001)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClaimNextWithWorkerID("gpu-1"); err != nil {
		t.Fatal(err)
	}

	if _, err := s.CreateWithBillingTx(CreateParams{
		ID: "an_bill", MatchID: 5002, Steam32ID: 100, UserID: userID, CostCredits: 10, BillingState: BillingStateFrozen,
	}, func(tx *sql.Tx) error {
		return billingStore.FreezeTx(tx, userID, 10, "an_bill")
	}); err != nil {
		t.Fatal(err)
	}

	// 初始余额：30 - 20 = 10，冻结 20
	acc, _ := billingStore.GetAccount(userID)
	if acc.Balance != 10 || acc.Frozen != 20 {
		t.Fatalf("初始余额应为 (10, 20)，实际 (%d, %d)", acc.Balance, acc.Frozen)
	}

	// 回拨时间戳触发超时
	_, _ = s.db.Exec(`UPDATE jobs SET updated_at = ? WHERE id = ?`, now.Add(-200*time.Second).Unix(), "rd_bill")
	_, _ = s.db.Exec(`UPDATE jobs SET updated_at = ? WHERE id = ?`, now.Add(-1000*time.Second).Unix(), "an_bill")

	cfg := DefaultReaperConfig()
	cfg.RenderLeaseTimeout = 180 * time.Second
	cfg.AnalyzeTimeout = 900 * time.Second
	cfg.MaxRetries = 1
	reaper := NewReaper(s, cfg)
	reaper.nowFunc = func() time.Time { return now }

	// 第 1 次扫描：an_bill 失败并同事务退款 (+10)；rd_bill 重排（不退款！）
	if _, err := reaper.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	acc, _ = billingStore.GetAccount(userID)
	if acc.Balance != 20 || acc.Frozen != 10 {
		t.Fatalf("第 1 次扫描后余额应为 (20, 10)，实际 (%d, %d)", acc.Balance, acc.Frozen)
	}
	if anJob, _ := s.Get("an_bill"); anJob.BillingState != BillingStateRefunded {
		t.Fatalf("an_bill billing_state 应为 refunded，实际 %s", anJob.BillingState)
	}
	if rdJob, _ := s.Get("rd_bill"); rdJob.BillingState != BillingStateFrozen || rdJob.Status != StatusReadyToRender {
		t.Fatalf("rd_bill 重排后应保持 frozen+ready_to_render: %+v", rdJob)
	}

	// 第 2 次扫描：rd_bill 再次超时超过 MaxRetries -> failed 并同事务退款 (+10)
	if _, err := s.ClaimNextWithWorkerID("gpu-2"); err != nil {
		t.Fatal(err)
	}
	_, _ = s.db.Exec(`UPDATE jobs SET updated_at = ? WHERE id = ?`, now.Add(-200*time.Second).Unix(), "rd_bill")
	if _, err := reaper.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	acc, _ = billingStore.GetAccount(userID)
	if acc.Balance != 30 || acc.Frozen != 0 {
		t.Fatalf("第 2 次扫描后余额应全额退还为 (30, 0)，实际 (%d, %d)", acc.Balance, acc.Frozen)
	}
	if rdJob, _ := s.Get("rd_bill"); rdJob.Status != StatusFailed || rdJob.BillingState != BillingStateRefunded {
		t.Fatalf("rd_bill 最终应为 failed+refunded: %+v", rdJob)
	}
}

func TestReaperOnJobFailedAfterUnlockAndOnlyTerminal(t *testing.T) {
	s := newTestStore(t)
	now := time.Now()

	// 1) 创建 rendering 任务 rd_cb（首次超时应重排，不触发 onJobFailed）与 analyzing 任务 an_cb（直接终态失败）
	if _, err := s.Create("rd_cb", 6001, 1001, ""); err != nil {
		t.Fatal(err)
	}
	h := &analyzer.Highlights{MatchID: 6001, Steam32ID: 1001, Clips: []analyzer.Clip{{ID: "c1"}}}
	if err := s.SetReadyToRender("rd_cb", h, s.DemPath(6001)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClaimNextWithWorkerID("gpu-cb-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create("an_cb", 6002, 1002, ""); err != nil {
		t.Fatal(err)
	}

	_, _ = s.db.Exec(`UPDATE jobs SET updated_at = ? WHERE id = ?`, now.Add(-200*time.Second).Unix(), "rd_cb")
	_, _ = s.db.Exec(`UPDATE jobs SET updated_at = ? WHERE id = ?`, now.Add(-1000*time.Second).Unix(), "an_cb")

	var finishMu sync.Mutex
	var failedIDs []string
	var unlockedDuringCallback bool

	cfg := DefaultReaperConfig()
	cfg.RenderLeaseTimeout = 180 * time.Second
	cfg.AnalyzeTimeout = 900 * time.Second
	cfg.MaxRetries = 1
	reaper := NewReaper(s, cfg)
	reaper.SetFinishMutex(&finishMu)
	reaper.nowFunc = func() time.Time { return now }
	reaper.SetOnJobFailed(func(jobID string) {
		// 严格验证 finishMu 在回调触发前已经 Unlock（TryLock 必须成功）。
		if !finishMu.TryLock() {
			t.Errorf("onJobFailed(%s) invoked while finishMu is still locked", jobID)
			return
		}
		unlockedDuringCallback = true
		finishMu.Unlock()
		failedIDs = append(failedIDs, jobID)
	})

	// 第 1 次扫描：an_cb 终态失败触发回调；rd_cb 仅重排绝不触发回调。
	if _, err := reaper.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !unlockedDuringCallback {
		t.Fatal("expected finishMu to be unlocked when onJobFailed fires")
	}
	if len(failedIDs) != 1 || failedIDs[0] != "an_cb" {
		t.Fatalf("第 1 次扫描回调不符: got %v, want [an_cb]", failedIDs)
	}

	// 第 2 次扫描：rd_cb 二次超时超过 MaxRetries -> 终态失败，触发回调。
	if _, err := s.ClaimNextWithWorkerID("gpu-cb-2"); err != nil {
		t.Fatal(err)
	}
	_, _ = s.db.Exec(`UPDATE jobs SET updated_at = ? WHERE id = ?`, now.Add(-200*time.Second).Unix(), "rd_cb")
	unlockedDuringCallback = false
	if _, err := reaper.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !unlockedDuringCallback {
		t.Fatal("expected finishMu to be unlocked on second onJobFailed")
	}
	if len(failedIDs) != 2 || failedIDs[1] != "rd_cb" {
		t.Fatalf("第 2 次扫描回调不符: got %v, want [an_cb rd_cb]", failedIDs)
	}
}

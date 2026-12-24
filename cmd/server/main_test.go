package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/j9kkk/dotamoment/internal/auth"
	"github.com/j9kkk/dotamoment/internal/billing"
	"github.com/j9kkk/dotamoment/internal/jobs"
	"github.com/j9kkk/dotamoment/internal/payment"
)

func TestPhase3ServerAdminRefundJobCancelAuditAndWorkersIntegration(t *testing.T) {
	store, err := jobs.Open(t.TempDir())
	if err != nil {
		t.Fatalf("jobs.Open: %v", err)
	}
	defer store.Close()

	authCfg := auth.Config{
		Enabled:         true,
		SessionSecret:   "phase3-server-integration-secret-32b",
		SessionTTLDays:  7,
		DevLoginEnabled: true,
	}
	authStore, err := auth.NewStore(store.DB(), authCfg)
	if err != nil {
		t.Fatalf("auth.NewStore: %v", err)
	}
	if err := authStore.MigrateLifecycle(); err != nil {
		t.Fatalf("MigrateLifecycle: %v", err)
	}

	pricingCfg := billing.DefaultPricingConfig()
	billingStore, err := billing.NewStore(store.DB(), pricingCfg)
	if err != nil {
		t.Fatalf("billing.NewStore: %v", err)
	}
	policyEngine := billing.NewPolicyEngine(pricingCfg)
	store.SetLifecycleHooks(jobs.NewBillingLifecycleHooks(authStore, billingStore))

	payStore, err := payment.NewStore(store.DB())
	if err != nil {
		t.Fatalf("payment.NewStore: %v", err)
	}
	payCfg := payment.Config{Provider: payment.ProviderSandbox}
	payGW, err := payment.NewGateway(payCfg)
	if err != nil {
		t.Fatalf("payment.NewGateway: %v", err)
	}
	paySvc := payment.NewService(
		payStore,
		payGW,
		paymentCatalogAdapter{engine: policyEngine},
		paymentFulfillerAdapter{billingStore: billingStore},
		payCfg,
	)
	paySvc.SetOnOrderRefundedTx(func(tx *sql.Tx, order *payment.Order, outcome payment.RefundOutcome, operatorID, reason string) error {
		detail := fmt.Sprintf(
			"order_no=%s user_id=%s amount_fen=%d clawed_back_credits=%d subscription_cancelled=%v reason=%s",
			order.OrderNo, order.UserID, order.AmountFen, outcome.ClawedBackCredits, outcome.SubscriptionCancelled, reason,
		)
		return authStore.RecordAuditTx(tx, operatorID, order.UserID, "order_refund", "ok", "", "", detail)
	})

	workers := jobs.NewWorkerRegistry()
	workers.RecordClaim("gpu-node-01", time.Now())

	var finishMu sync.Mutex
	adminBackend := &adminBackendAdapter{
		jobStore:           store,
		authStore:          authStore,
		billingStore:       billingStore,
		workers:            workers,
		workerOfflineAfter: 120 * time.Second,
		finishMu:           &finishMu,
	}

	adminUser, _, err := authStore.UpsertDevUser("admin_p3", "管理员", auth.RoleAdmin, 100001)
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	normalUser, _, err := authStore.UpsertDevUser("alice_p3", "Alice", auth.RoleUser, 100002)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}

	idProvider := staticAdminIdentity{caller: payment.CallerInfo{
		UserID:        adminUser.ID,
		Role:          auth.RoleAdmin,
		Authenticated: true,
	}}
	adminHandlers := payment.NewAdminHandlers(adminBackend, payStore, idProvider, true, false)
	adminHandlers.SetPaymentService(paySvc)

	mux := http.NewServeMux()
	adminHandlers.Register(mux)

	doAdmin := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	// 1. 购买 50 积分包并消耗 20 积分后退款 -> 安全扣回剩余 30（不负余额）+ 写 order_refund 审计日志
	aliceCaller := payment.CallerInfo{UserID: normalUser.ID, Role: auth.RoleUser, Authenticated: true}
	ordCredits, err := paySvc.CreateOrder(context.Background(), aliceCaller, "credits_50", payment.ChannelSandbox)
	if err != nil {
		t.Fatalf("CreateOrder credits: %v", err)
	}
	if _, err := paySvc.SandboxPay(context.Background(), aliceCaller, ordCredits.OrderNo); err != nil {
		t.Fatalf("SandboxPay credits: %v", err)
	}
	if _, err := billingStore.AdminAdjust(normalUser.ID, -20, "simulate usage", "use-20", adminUser.ID); err != nil {
		t.Fatalf("simulate spend: %v", err)
	}

	rec := doAdmin(http.MethodPost, "/api/admin/orders/"+ordCredits.OrderNo+"/refund", `{"reason":"重复下单申请退款"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("refund credits order status=%d body=%s", rec.Code, rec.Body.String())
	}
	var refResp payment.AdminRefundResult
	_ = json.Unmarshal(rec.Body.Bytes(), &refResp)
	if !refResp.OK || refResp.ClawedBackCredits != 30 || refResp.Order.Status != payment.StatusRefunded {
		t.Fatalf("unexpected credits refund resp: %+v", refResp)
	}
	acc, _ := billingStore.GetAccount(normalUser.ID)
	if acc.Balance != 0 {
		t.Fatalf("expected user balance=0 after partial clawback, got %d", acc.Balance)
	}

	logs, total, err := authStore.ListAuditLogs("order_refund", normalUser.ID, 10, 0)
	if err != nil || total != 1 || len(logs) != 1 {
		t.Fatalf("expected 1 order_refund audit log, got total=%d len=%d err=%v", total, len(logs), err)
	}
	for _, wantSub := range []string{"order_no=" + ordCredits.OrderNo, "user_id=" + normalUser.ID, "amount_fen=990", "clawed_back_credits=30", "reason=重复下单申请退款"} {
		if !strings.Contains(logs[0].Detail, wantSub) {
			t.Fatalf("audit detail %q missing %q", logs[0].Detail, wantSub)
		}
	}

	// 2. 购买月卡后退款 -> 订阅取消 + subscription_cancelled: true
	ordSub, err := paySvc.CreateOrder(context.Background(), aliceCaller, "sub_creator_monthly", payment.ChannelSandbox)
	if err != nil {
		t.Fatalf("CreateOrder sub: %v", err)
	}
	if _, err := paySvc.SandboxPay(context.Background(), aliceCaller, ordSub.OrderNo); err != nil {
		t.Fatalf("SandboxPay sub: %v", err)
	}
	rec = doAdmin(http.MethodPost, "/api/admin/orders/"+ordSub.OrderNo+"/refund", `{"reason":"月卡退款"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("refund sub order status=%d body=%s", rec.Code, rec.Body.String())
	}
	refResp = payment.AdminRefundResult{}
	_ = json.Unmarshal(rec.Body.Bytes(), &refResp)
	if !refResp.OK || !refResp.SubscriptionCancelled || refResp.Order.Status != payment.StatusRefunded {
		t.Fatalf("unexpected sub refund resp: %+v", refResp)
	}
	if sub, _ := billingStore.GetActiveSubscription(normalUser.ID); sub != nil {
		t.Fatalf("expected active subscription cancelled, still got %+v", sub)
	}

	// 3. 管理员强停活跃任务 -> 退还冻结积分 + 写 admin_job_cancel 审计日志
	if err := billingStore.Grant(normalUser.ID, 25, billing.LedgerKindTopup, billing.RefTypeOrder, "ORD_JOB", "topup:ORD_JOB", "测试余额"); err != nil {
		t.Fatalf("Grant: %v", err)
	}
	activeJob, err := store.CreateWithBillingTx(jobs.CreateParams{
		ID:           "job_admin_cancel_01",
		MatchID:      777001,
		Steam32ID:    123456,
		TemplateID:   "esports-clean-16x9",
		UserID:       normalUser.ID,
		CostCredits:  10,
		BillingState: jobs.BillingStateFrozen,
	}, func(tx *sql.Tx) error {
		return billingStore.FreezeTx(tx, normalUser.ID, 10, "job_admin_cancel_01")
	})
	if err != nil {
		t.Fatalf("store.CreateWithBillingTx: %v", err)
	}

	rec = doAdmin(http.MethodPost, "/api/admin/jobs/"+activeJob.ID+"/cancel", `{"reason":"测试强停卡住任务"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin cancel job status=%d body=%s", rec.Code, rec.Body.String())
	}
	var cancelRes payment.AdminJobCancelResult
	_ = json.Unmarshal(rec.Body.Bytes(), &cancelRes)
	if !cancelRes.OK || cancelRes.Status != jobs.StatusCancelled || !cancelRes.Refunded {
		t.Fatalf("unexpected admin cancel res: %+v", cancelRes)
	}
	acc, _ = billingStore.GetAccount(normalUser.ID)
	if acc.Balance != 25 || acc.Frozen != 0 {
		t.Fatalf("expected frozen 10 credits refunded back to 25/0, got %+v", acc)
	}
	cancelLogs, cancelTotal, err := authStore.ListAuditLogs("admin_job_cancel", normalUser.ID, 10, 0)
	if err != nil || cancelTotal != 1 || !strings.Contains(cancelLogs[0].Detail, "reason=测试强停卡住任务") {
		t.Fatalf("expected admin_job_cancel audit log with reason, got total=%d logs=%+v err=%v", cancelTotal, cancelLogs, err)
	}

	// 4. PATCH user status & role 写入 reason 审计
	rec = doAdmin(http.MethodPatch, "/api/admin/users/"+normalUser.ID+"/status", `{"status":"banned","reason":"违反社区规范"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch status code=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = doAdmin(http.MethodPatch, "/api/admin/users/"+normalUser.ID+"/role", `{"role":"admin","reason":"临时协助排障"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch role code=%d body=%s", rec.Code, rec.Body.String())
	}
	statusLogs, _, _ := authStore.ListAuditLogs("admin_update_status", normalUser.ID, 5, 0)
	roleLogs, _, _ := authStore.ListAuditLogs("admin_update_role", normalUser.ID, 5, 0)
	if len(statusLogs) != 1 || !strings.Contains(statusLogs[0].Detail, "reason=违反社区规范") {
		t.Fatalf("status audit missing reason: %+v", statusLogs)
	}
	if len(roleLogs) != 1 || !strings.Contains(roleLogs[0].Detail, "reason=临时协助排障") {
		t.Fatalf("role audit missing reason: %+v", roleLogs)
	}

	// 5. GET /api/admin/overview 挂载 workers 列表并保留 worker_online / worker_count
	rec = doAdmin(http.MethodGet, "/api/admin/overview", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("overview status=%d body=%s", rec.Code, rec.Body.String())
	}
	var ov payment.AdminOverview
	_ = json.Unmarshal(rec.Body.Bytes(), &ov)
	if !ov.WorkerOnline || ov.WorkerCount != 1 || len(ov.Workers) != 1 || ov.Workers[0].WorkerID != "gpu-node-01" || ov.Workers[0].JobsClaimed != 1 {
		t.Fatalf("unexpected overview workers: %+v", ov)
	}
}

type staticAdminIdentity struct {
	caller payment.CallerInfo
}

func (s staticAdminIdentity) Caller(_ *http.Request) payment.CallerInfo {
	return s.caller
}

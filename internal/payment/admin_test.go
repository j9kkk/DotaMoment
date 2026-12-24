package payment

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

type mockAdminBackend struct {
	mu              sync.Mutex
	overview        AdminOverview
	jobs            []AdminJobItem
	users           []AdminUserItem
	balances        map[string]int
	ledgerSeq       int64
	adjustByIdemKey map[string]*AdminCreditAdjustResult
	lastJobFilter   AdminJobFilter
	lastUserQuery   string
	lastOperatorID     string
	lastIdemKey        string
	lastStatusReason   string
	lastRoleReason     string
	lastCancelJobID    string
	lastCancelReason   string
	cancellableJobs    map[string]bool
}

func newMockAdminBackend() *mockAdminBackend {
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	return &mockAdminBackend{
		overview: AdminOverview{
			UsersTotal:    12,
			ActiveSubs:    3,
			JobsTotal:     42,
			JobsToday:     5,
			JobsByStatus:  map[string]int{"done": 38, "failed": 2, "ready_to_render": 2},
			QueueDepth:    2,
			InFlightJobs:  2,
			WorkerOnline:  true,
			ActiveWorkers: 1,
			WorkerCount:   1,
			Workers: []AdminWorkerItem{
				{
					WorkerID:    "gpu-worker-1",
					Online:      true,
					FirstSeenAt: now.Add(-10 * time.Minute),
					LastSeenAt:  now,
					LastSeenSec: 0,
					UptimeSec:   600,
					JobsClaimed: 7,
				},
			},
		},
		jobs: []AdminJobItem{
			{
				JobID:        "job_001",
				UserID:       "u_alice",
				MatchID:      800001,
				Steam32ID:    170896543,
				TemplateID:   "douyin-headline-9x16",
				Status:       "done",
				Stage:        "done",
				Progress:     100,
				Priority:     10,
				CostCredits:  15,
				BillingState: "settled",
				CreatedAt:    now,
				UpdatedAt:    now,
			},
		},
		users: []AdminUserItem{
			{
				UserID:       "u_alice",
				Role:         RoleUser,
				Nickname:     "刀塔老哥",
				Steam32ID:    170896543,
				ReferralCode: "ABCD2345",
				Status:       "active",
				Balance:      50,
				Frozen:       0,
				CreatedAt:    now,
			},
		},
		balances:        map[string]int{"u_alice": 50},
		adjustByIdemKey: make(map[string]*AdminCreditAdjustResult),
		cancellableJobs: map[string]bool{"job_active_1": true, "job_done_1": false},
	}
}

func (m *mockAdminBackend) UpdateUserStatus(_ context.Context, userID, status, operatorID, reason string) (string, int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lastOperatorID = operatorID
	m.lastStatusReason = reason
	if _, ok := m.balances[userID]; !ok {
		return "", 0, ErrUserNotFound
	}
	return status, 2, nil
}

func (m *mockAdminBackend) UpdateUserRole(_ context.Context, userID, role, operatorID, reason string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lastOperatorID = operatorID
	m.lastRoleReason = reason
	if _, ok := m.balances[userID]; !ok {
		return "", ErrUserNotFound
	}
	return role, nil
}

func (m *mockAdminBackend) CancelJob(_ context.Context, jobID, operatorID, reason string) (*AdminJobCancelResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lastOperatorID = operatorID
	m.lastCancelJobID = jobID
	m.lastCancelReason = reason
	active, exists := m.cancellableJobs[jobID]
	if !exists {
		return nil, ErrJobNotFound
	}
	if !active {
		return nil, ErrJobNotCancellable
	}
	m.cancellableJobs[jobID] = false
	return &AdminJobCancelResult{
		OK:           true,
		JobID:        jobID,
		UserID:       "u_alice",
		Status:       "cancelled",
		BillingState: "refunded",
		Refunded:     true,
		Reason:       reason,
	}, nil
}

func (m *mockAdminBackend) Overview(_ context.Context) (*AdminOverview, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := m.overview
	return &cp, nil
}

func (m *mockAdminBackend) ListJobs(_ context.Context, filter AdminJobFilter) ([]AdminJobItem, int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lastJobFilter = filter
	return m.jobs, len(m.jobs), nil
}

func (m *mockAdminBackend) ListUsers(_ context.Context, q string, limit, offset int) ([]AdminUserItem, int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lastUserQuery = q
	return m.users, len(m.users), nil
}

func (m *mockAdminBackend) AdjustUserCredits(_ context.Context, userID string, delta int, reason, idempotencyKey, operatorID string) (*AdminCreditAdjustResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lastOperatorID = operatorID
	m.lastIdemKey = idempotencyKey

	if prev, ok := m.adjustByIdemKey[idempotencyKey]; ok {
		cp := *prev
		return &cp, nil
	}
	bal, ok := m.balances[userID]
	if !ok {
		return nil, ErrUserNotFound
	}
	if bal+delta < 0 {
		return nil, ErrNegativeBalance
	}
	bal += delta
	m.balances[userID] = bal
	m.ledgerSeq++
	res := &AdminCreditAdjustResult{
		OK:       true,
		UserID:   userID,
		Balance:  bal,
		Frozen:   0,
		LedgerID: m.ledgerSeq,
	}
	cp := *res
	m.adjustByIdemKey[idempotencyKey] = &cp
	return res, nil
}

func TestAdminAuthGuardAndDevOpenMatrix(t *testing.T) {
	db := openTestSQLite(t)
	orderStore, err := NewStore(db)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	endpoints := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/api/admin/overview", ""},
		{http.MethodGet, "/api/admin/jobs", ""},
		{http.MethodGet, "/api/admin/orders", ""},
		{http.MethodGet, "/api/admin/users", ""},
		{http.MethodPost, "/api/admin/users/u_alice/credits", `{"delta":10,"reason":"test"}`},
	}

	type modeCase struct {
		name           string
		authEnabled    bool
		devOpen        bool
		wantUnauthCode int
		wantUserCode   int
		wantAdminCode  int
	}
	modes := []modeCase{
		{
			name:           "prod_auth_enabled_dev_open_false",
			authEnabled:    true,
			devOpen:        false,
			wantUnauthCode: http.StatusUnauthorized,
			wantUserCode:   http.StatusForbidden,
			wantAdminCode:  http.StatusOK,
		},
		{
			// 关键安全护栏：AUTH_ENABLED=1 时必须强制忽略 ADMIN_DEV_OPEN=1！
			name:           "prod_auth_enabled_ignores_dev_open_true",
			authEnabled:    true,
			devOpen:        true,
			wantUnauthCode: http.StatusUnauthorized,
			wantUserCode:   http.StatusForbidden,
			wantAdminCode:  http.StatusOK,
		},
		{
			name:           "local_auth_disabled_dev_open_false",
			authEnabled:    false,
			devOpen:        false,
			wantUnauthCode: http.StatusUnauthorized,
			wantUserCode:   http.StatusForbidden,
			wantAdminCode:  http.StatusOK,
		},
		{
			name:           "local_auth_disabled_dev_open_true",
			authEnabled:    false,
			devOpen:        true,
			wantUnauthCode: http.StatusOK,
			wantUserCode:   http.StatusOK,
			wantAdminCode:  http.StatusOK,
		},
	}

	for _, mc := range modes {
		t.Run(mc.name, func(t *testing.T) {
			backend := newMockAdminBackend()
			h := NewAdminHandlers(backend, orderStore, headerIdentityProvider{}, mc.authEnabled, mc.devOpen)
			mux := http.NewServeMux()
			h.Register(mux)

			for _, ep := range endpoints {
				// 1. 未登录
				req := httptest.NewRequest(ep.method, ep.path, bytes.NewBufferString(ep.body))
				rec := httptest.NewRecorder()
				mux.ServeHTTP(rec, req)
				if rec.Code != mc.wantUnauthCode {
					t.Errorf("%s %s unauth status=%d, want %d (body=%s)", ep.method, ep.path, rec.Code, mc.wantUnauthCode, rec.Body.String())
				}

				// 2. 普通用户
				req = httptest.NewRequest(ep.method, ep.path, bytes.NewBufferString(ep.body))
				req.Header.Set("X-Test-User", "u_alice")
				req.Header.Set("X-Test-Role", RoleUser)
				rec = httptest.NewRecorder()
				mux.ServeHTTP(rec, req)
				if rec.Code != mc.wantUserCode {
					t.Errorf("%s %s user status=%d, want %d (body=%s)", ep.method, ep.path, rec.Code, mc.wantUserCode, rec.Body.String())
				}

				// 3. 管理员
				req = httptest.NewRequest(ep.method, ep.path, bytes.NewBufferString(ep.body))
				req.Header.Set("X-Test-User", "u_admin")
				req.Header.Set("X-Test-Role", RoleAdmin)
				rec = httptest.NewRecorder()
				mux.ServeHTTP(rec, req)
				if rec.Code != mc.wantAdminCode {
					t.Errorf("%s %s admin status=%d, want %d (body=%s)", ep.method, ep.path, rec.Code, mc.wantAdminCode, rec.Body.String())
				}
			}
		})
	}
}

func TestAdminEndpointsAndCreditAdjustIdempotency(t *testing.T) {
	db := openTestSQLite(t)
	orderStore, err := NewStore(db)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	// 写入 3 笔订单：昨日已付 990 分、今日已付 3990 分、今日待付 2490 分。
	nowBJ := time.Date(2026, 12, 19, 15, 0, 0, 0, beijingLoc)
	yesterdayPaid := nowBJ.Add(-24 * time.Hour).UTC()
	todayPaid := nowBJ.Add(-1 * time.Hour).UTC()
	exp := nowBJ.Add(30 * time.Minute).UTC()

	for _, o := range []*Order{
		{
			OrderNo: "DM_YESTERDAY", UserID: "u_alice", SKU: "credits_50", Title: "50 积分",
			AmountFen: 990, Currency: CurrencyCNY, Channel: ChannelSandbox, Provider: ProviderSandbox,
			Status: StatusPaid, PaidAt: &yesterdayPaid, ExpiresAt: exp, CreatedAt: yesterdayPaid, UpdatedAt: yesterdayPaid,
		},
		{
			OrderNo: "DM_TODAY_PAID", UserID: "u_bob", SKU: "sub_creator_monthly", Title: "创作者月卡",
			AmountFen: 3990, Currency: CurrencyCNY, Channel: ChannelNative, Provider: ProviderWeChatV3,
			Status: StatusPaid, PaidAt: &todayPaid, ExpiresAt: exp, CreatedAt: todayPaid, UpdatedAt: todayPaid,
		},
		{
			OrderNo: "DM_TODAY_PENDING", UserID: "u_bob", SKU: "credits_150", Title: "150 积分",
			AmountFen: 2490, Currency: CurrencyCNY, Channel: ChannelNative, Provider: ProviderWeChatV3,
			Status: StatusPending, ExpiresAt: exp, CreatedAt: todayPaid, UpdatedAt: todayPaid,
		},
	} {
		if err := orderStore.Create(o); err != nil {
			t.Fatalf("seed order %s: %v", o.OrderNo, err)
		}
	}

	backend := newMockAdminBackend()
	h := NewAdminHandlers(backend, orderStore, headerIdentityProvider{}, true, false)
	h.nowFunc = func() time.Time { return nowBJ.UTC() }
	mux := http.NewServeMux()
	h.Register(mux)

	adminReq := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		req.Header.Set("X-Test-User", "u_admin")
		req.Header.Set("X-Test-Role", RoleAdmin)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	// 1. GET /api/admin/overview 自动聚合 orders 表营收。
	rec := adminReq(http.MethodGet, "/api/admin/overview", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("overview status=%d body=%s", rec.Code, rec.Body.String())
	}
	var ov AdminOverview
	if err := json.Unmarshal(rec.Body.Bytes(), &ov); err != nil {
		t.Fatalf("decode overview: %v", err)
	}
	if ov.RevenueFenTotal != 4980 || ov.RevenueFenToday != 3990 || ov.PaidOrdersTotal != 2 {
		t.Fatalf("overview revenue mismatch: total=%d today=%d paid=%d", ov.RevenueFenTotal, ov.RevenueFenToday, ov.PaidOrdersTotal)
	}
	if ov.UsersTotal != 12 || !ov.WorkerOnline {
		t.Fatalf("overview backend fields mismatch: %+v", ov)
	}

	// 2. GET /api/admin/jobs 透传过滤参数。
	rec = adminReq(http.MethodGet, "/api/admin/jobs?status=done&user_id=u_alice&limit=25&offset=5", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("admin jobs status=%d", rec.Code)
	}
	if backend.lastJobFilter != (AdminJobFilter{Status: "done", UserID: "u_alice", Limit: 25, Offset: 5}) {
		t.Fatalf("unexpected job filter: %+v", backend.lastJobFilter)
	}

	// 3. GET /api/admin/orders 按状态与用户过滤。
	rec = adminReq(http.MethodGet, "/api/admin/orders?status=paid&user_id=u_bob", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("admin orders status=%d", rec.Code)
	}
	var ordersResp struct {
		Items []Order `json:"items"`
		Total int     `json:"total"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &ordersResp)
	if ordersResp.Total != 1 || len(ordersResp.Items) != 1 || ordersResp.Items[0].OrderNo != "DM_TODAY_PAID" {
		t.Fatalf("unexpected admin orders resp: %+v", ordersResp)
	}

	// 4. GET /api/admin/users 透传搜索词。
	rec = adminReq(http.MethodGet, "/api/admin/users?q=alice&limit=20&offset=0", "")
	if rec.Code != http.StatusOK || backend.lastUserQuery != "alice" {
		t.Fatalf("admin users status=%d q=%q", rec.Code, backend.lastUserQuery)
	}

	// 5. POST /api/admin/users/{id}/credits 正向调账 + 同 idempotency_key 幂等重放。
	rec = adminReq(http.MethodPost, "/api/admin/users/u_alice/credits", `{"delta":100,"reason":"补偿渲染失败","idempotency_key":"ticket_2026_001"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("positive adjust status=%d body=%s", rec.Code, rec.Body.String())
	}
	var adj1 AdminCreditAdjustResult
	_ = json.Unmarshal(rec.Body.Bytes(), &adj1)
	if !adj1.OK || adj1.UserID != "u_alice" || adj1.Balance != 150 || adj1.LedgerID != 1 {
		t.Fatalf("unexpected adj1: %+v", adj1)
	}
	if backend.lastOperatorID != "u_admin" {
		t.Fatalf("operatorID=%q want u_admin", backend.lastOperatorID)
	}

	// 相同 idempotency_key 重放：幂等返回原结果，不重复加分。
	rec = adminReq(http.MethodPost, "/api/admin/users/u_alice/credits", `{"delta":100,"reason":"补偿渲染失败","idempotency_key":"ticket_2026_001"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("replay adjust status=%d", rec.Code)
	}
	var adjReplay AdminCreditAdjustResult
	_ = json.Unmarshal(rec.Body.Bytes(), &adjReplay)
	if adjReplay.Balance != 150 || adjReplay.LedgerID != adj1.LedgerID {
		t.Fatalf("idempotent replay mismatch: got %+v want %+v", adjReplay, adj1)
	}

	// 6. 负向调账（合法扣减）且省略 idempotency_key 时服务端自动生成 32 位 hex 键。
	rec = adminReq(http.MethodPost, "/api/admin/users/u_alice/credits", `{"delta":-50,"reason":"人工扣回"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("negative valid adjust status=%d", rec.Code)
	}
	var adjNeg AdminCreditAdjustResult
	_ = json.Unmarshal(rec.Body.Bytes(), &adjNeg)
	if adjNeg.Balance != 100 || len(backend.lastIdemKey) != 32 {
		t.Fatalf("negative adjust balance=%d auto idemKey len=%d", adjNeg.Balance, len(backend.lastIdemKey))
	}

	// 7. 扣成负数返回 400。
	rec = adminReq(http.MethodPost, "/api/admin/users/u_alice/credits", `{"delta":-500,"reason":"超扣"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("negative balance status=%d, want 400", rec.Code)
	}

	// 8. delta == 0 返回 400。
	rec = adminReq(http.MethodPost, "/api/admin/users/u_alice/credits", `{"delta":0,"reason":"noop"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("zero delta status=%d, want 400", rec.Code)
	}

	// 9. 用户不存在返回 404。
	rec = adminReq(http.MethodPost, "/api/admin/users/u_nobody/credits", `{"delta":10,"reason":"missing"}`)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown user status=%d, want 404", rec.Code)
	}
}

type mockRefunder struct {
	mu       sync.Mutex
	failNext error
	clawed   map[string]int
	subs     map[string]bool
	calls    int
}

func (r *mockRefunder) RefundOrderTx(_ *sql.Tx, order *Order, sku SKUInfo, _, _ string) (RefundOutcome, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.failNext != nil {
		err := r.failNext
		r.failNext = nil
		return RefundOutcome{}, err
	}
	r.calls++
	var out RefundOutcome
	if sku.Kind == "credits" {
		out.ClawedBackCredits = sku.Credits
		r.clawed[order.OrderNo] = sku.Credits
	} else if sku.Kind == "subscription" {
		out.SubscriptionCancelled = true
		r.subs[order.OrderNo] = true
	}
	return out, nil
}

func TestAdminOrderRefundJobCancelUserReasonAndWorkersOverview(t *testing.T) {
	db := openTestSQLite(t)
	orderStore, err := NewStore(db)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cfg := Config{Provider: ProviderSandbox}
	gw, err := NewGateway(cfg)
	if err != nil {
		t.Fatalf("NewGateway: %v", err)
	}
	fulfiller := newMockFulfiller(t, db)
	refunder := &mockRefunder{
		clawed: make(map[string]int),
		subs:   make(map[string]bool),
	}
	var auditEvents []string
	svc := NewService(storeOrFail(orderStore), gw, defaultMockCatalog(), fulfiller, cfg)
	svc.SetRefunder(refunder)
	svc.SetOnOrderRefundedTx(func(_ *sql.Tx, order *Order, outcome RefundOutcome, operatorID, reason string) error {
		auditEvents = append(auditEvents, operatorID+":"+order.OrderNo+":"+reason)
		return nil
	})

	alice := CallerInfo{UserID: "u_alice", Role: RoleUser, Authenticated: true}
	ordPending, _ := svc.CreateOrder(context.Background(), alice, "credits_50", ChannelSandbox)
	ordCredits, _ := svc.CreateOrder(context.Background(), alice, "credits_50", ChannelSandbox)
	_, _ = svc.SandboxPay(context.Background(), alice, ordCredits.OrderNo)
	ordSub, _ := svc.CreateOrder(context.Background(), alice, "sub_creator_monthly", ChannelSandbox)
	_, _ = svc.SandboxPay(context.Background(), alice, ordSub.OrderNo)

	backend := newMockAdminBackend()
	h := NewAdminHandlers(backend, orderStore, headerIdentityProvider{}, true, false)
	h.SetPaymentService(svc)
	mux := http.NewServeMux()
	h.Register(mux)

	adminReq := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		req.Header.Set("X-Test-User", "u_admin")
		req.Header.Set("X-Test-Role", RoleAdmin)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	// 1. Overview 返回 worker_online / worker_count / workers 明细
	rec := adminReq(http.MethodGet, "/api/admin/overview", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("overview status=%d body=%s", rec.Code, rec.Body.String())
	}
	var ov AdminOverview
	_ = json.Unmarshal(rec.Body.Bytes(), &ov)
	if !ov.WorkerOnline || ov.WorkerCount != 1 || len(ov.Workers) != 1 || ov.Workers[0].WorkerID != "gpu-worker-1" || ov.Workers[0].JobsClaimed != 7 {
		t.Fatalf("unexpected overview workers: %+v", ov)
	}

	// 2. GET /api/admin/jobs 包含 error / worker_id / retry_count / cost_credits / billing_state 字段键
	rec = adminReq(http.MethodGet, "/api/admin/jobs", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("admin jobs status=%d", rec.Code)
	}
	var rawJobs struct {
		Items []map[string]any `json:"items"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &rawJobs)
	for _, key := range []string{"error", "worker_id", "retry_count", "cost_credits", "billing_state"} {
		if _, ok := rawJobs.Items[0][key]; !ok {
			t.Fatalf("admin jobs item missing key %q: %+v", key, rawJobs.Items[0])
		}
	}

	// 3. 退款缺少 reason -> 400 INVALID_REASON
	rec = adminReq(http.MethodPost, "/api/admin/orders/"+ordCredits.OrderNo+"/refund", `{"reason":"   "}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("empty reason refund status=%d, want 400", rec.Code)
	}
	var apiErr APIError
	_ = json.Unmarshal(rec.Body.Bytes(), &apiErr)
	if apiErr.Code != "INVALID_REASON" {
		t.Fatalf("empty reason code=%q, want INVALID_REASON", apiErr.Code)
	}

	// 4. pending 订单退款 -> 409 ORDER_NOT_PAID
	rec = adminReq(http.MethodPost, "/api/admin/orders/"+ordPending.OrderNo+"/refund", `{"reason":"未支付误触"}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("pending refund status=%d, want 409", rec.Code)
	}
	apiErr = APIError{}
	_ = json.Unmarshal(rec.Body.Bytes(), &apiErr)
	if apiErr.Code != "ORDER_NOT_PAID" {
		t.Fatalf("pending refund code=%q, want ORDER_NOT_PAID", apiErr.Code)
	}

	// 5. 逆向履约失败时事务原子回滚，订单仍为 paid
	refunder.failNext = errors.New("simulated clawback error")
	rec = adminReq(http.MethodPost, "/api/admin/orders/"+ordCredits.OrderNo+"/refund", `{"reason":"回滚测试"}`)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("rollback refund status=%d, want 500", rec.Code)
	}
	gotCred, _ := orderStore.Get(ordCredits.OrderNo)
	if gotCred.Status != StatusPaid {
		t.Fatalf("order status after rollback=%s, want paid", gotCred.Status)
	}

	// 6. 积分包订单正常退款 -> 200 + refunded + clawed_back_credits=50 + 审计记录 1 次
	rec = adminReq(http.MethodPost, "/api/admin/orders/"+ordCredits.OrderNo+"/refund", `{"reason":"用户误购申请退款"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("credits refund status=%d body=%s", rec.Code, rec.Body.String())
	}
	var refRes AdminRefundResult
	_ = json.Unmarshal(rec.Body.Bytes(), &refRes)
	if !refRes.OK || refRes.Order.Status != StatusRefunded || refRes.ClawedBackCredits != 50 {
		t.Fatalf("unexpected credits refund res: %+v", refRes)
	}

	// 7. 重复退款幂等 -> 200，不重复扣回/不重复写审计
	rec = adminReq(http.MethodPost, "/api/admin/orders/"+ordCredits.OrderNo+"/refund", `{"reason":"重复点击"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("idempotent refund status=%d, want 200", rec.Code)
	}
	if refunder.calls != 1 || len(auditEvents) != 1 {
		t.Fatalf("idempotent refund re-executed: calls=%d audits=%d", refunder.calls, len(auditEvents))
	}

	// 8. 订阅订单退款 -> 200 + subscription_cancelled=true
	rec = adminReq(http.MethodPost, "/api/admin/orders/"+ordSub.OrderNo+"/refund", `{"reason":"退订月卡"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("sub refund status=%d body=%s", rec.Code, rec.Body.String())
	}
	refRes = AdminRefundResult{}
	_ = json.Unmarshal(rec.Body.Bytes(), &refRes)
	if !refRes.OK || !refRes.SubscriptionCancelled || refRes.Order.Status != StatusRefunded {
		t.Fatalf("unexpected sub refund res: %+v", refRes)
	}

	// 9. PATCH role / status 透传可选 reason
	rec = adminReq(http.MethodPatch, "/api/admin/users/u_alice/status", `{"status":"banned","reason":"恶意刷量"}`)
	if rec.Code != http.StatusOK || backend.lastStatusReason != "恶意刷量" {
		t.Fatalf("update status with reason failed: code=%d reason=%q", rec.Code, backend.lastStatusReason)
	}
	rec = adminReq(http.MethodPatch, "/api/admin/users/u_alice/role", `{"role":"admin","reason":"运营授权"}`)
	if rec.Code != http.StatusOK || backend.lastRoleReason != "运营授权" {
		t.Fatalf("update role with reason failed: code=%d reason=%q", rec.Code, backend.lastRoleReason)
	}

	// 10. POST /api/admin/jobs/{id}/cancel 强停活跃任务 + 非活跃任务 409 + 不存在 404
	rec = adminReq(http.MethodPost, "/api/admin/jobs/job_active_1/cancel", `{"reason":"渲染节点异常卡死"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin cancel job status=%d body=%s", rec.Code, rec.Body.String())
	}
	var cancelJobRes AdminJobCancelResult
	_ = json.Unmarshal(rec.Body.Bytes(), &cancelJobRes)
	if !cancelJobRes.OK || cancelJobRes.Status != "cancelled" || !cancelJobRes.Refunded || backend.lastCancelReason != "渲染节点异常卡死" {
		t.Fatalf("unexpected admin cancel job resp: %+v", cancelJobRes)
	}

	rec = adminReq(http.MethodPost, "/api/admin/jobs/job_done_1/cancel", "")
	if rec.Code != http.StatusConflict {
		t.Fatalf("cancel done job status=%d, want 409", rec.Code)
	}
	rec = adminReq(http.MethodPost, "/api/admin/jobs/job_missing/cancel", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("cancel missing job status=%d, want 404", rec.Code)
	}
}

func storeOrFail(s *Store) *Store { return s }

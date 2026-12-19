package payment

import (
	"bytes"
	"context"
	"encoding/json"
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
	lastOperatorID  string
	lastIdemKey     string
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
	}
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

package payment

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func openTestSQLite(t *testing.T) *sql.DB {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	db, err := sql.Open("sqlite", dbPath+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

type mockCatalog struct {
	skus map[string]SKUInfo
}

func defaultMockCatalog() *mockCatalog {
	return &mockCatalog{
		skus: map[string]SKUInfo{
			"credits_50": {
				Code:      "credits_50",
				Kind:      "credits",
				Name:      "体验积分包（50 积分）",
				AmountFen: 990,
				Currency:  CurrencyCNY,
				Credits:   50,
			},
			"sub_creator_monthly": {
				Code:         "sub_creator_monthly",
				Kind:         "subscription",
				Name:         "创作者月卡（30 天）",
				AmountFen:    3990,
				Currency:     CurrencyCNY,
				PlanCode:     "creator_monthly",
				DurationDays: 30,
				MonthlyQuota: 60,
			},
		},
	}
}

func (m *mockCatalog) GetSKU(code string) (SKUInfo, bool) {
	s, ok := m.skus[code]
	return s, ok
}

type headerIdentityProvider struct{}

func (headerIdentityProvider) Caller(r *http.Request) CallerInfo {
	uid := r.Header.Get("X-Test-User")
	if uid == "" {
		return CallerInfo{}
	}
	role := r.Header.Get("X-Test-Role")
	if role == "" {
		role = RoleUser
	}
	return CallerInfo{
		UserID:        uid,
		Role:          role,
		MPOpenID:      r.Header.Get("X-Test-MPOpenID"),
		Authenticated: true,
	}
}

type mockFulfiller struct {
	mu         sync.Mutex
	calls      int
	creditsByU map[string]int
	subsByU    map[string]string
	failNext   error
	writeToDB  bool
}

func newMockFulfiller(t *testing.T, db *sql.DB) *mockFulfiller {
	t.Helper()
	if db != nil {
		_, err := db.Exec(`CREATE TABLE IF NOT EXISTS test_fulfillments (
			order_no TEXT PRIMARY KEY,
			user_id TEXT NOT NULL,
			sku TEXT NOT NULL,
			credits INTEGER NOT NULL
		)`)
		if err != nil {
			t.Fatalf("create test_fulfillments: %v", err)
		}
	}
	return &mockFulfiller{
		creditsByU: make(map[string]int),
		subsByU:    make(map[string]string),
		writeToDB:  db != nil,
	}
}

func (f *mockFulfiller) FulfillOrderTx(tx *sql.Tx, order *Order, sku SKUInfo) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failNext != nil {
		err := f.failNext
		f.failNext = nil
		return err
	}
	if f.writeToDB {
		if _, err := tx.Exec(
			`INSERT INTO test_fulfillments (order_no, user_id, sku, credits) VALUES (?, ?, ?, ?)`,
			order.OrderNo, order.UserID, sku.Code, sku.Credits,
		); err != nil {
			return err
		}
	}
	f.calls++
	if sku.Kind == "credits" {
		f.creditsByU[order.UserID] += sku.Credits
	} else if sku.Kind == "subscription" {
		f.subsByU[order.UserID] = sku.PlanCode
	}
	return nil
}

func (f *mockFulfiller) Calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func TestSandboxOrderLifecycleAndIdempotency(t *testing.T) {
	db := openTestSQLite(t)
	store, err := NewStore(db)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cfg := Config{Provider: ProviderSandbox}
	gw, err := NewGateway(cfg)
	if err != nil {
		t.Fatalf("NewGateway sandbox: %v", err)
	}
	fulfiller := newMockFulfiller(t, db)
	svc := NewService(store, gw, defaultMockCatalog(), fulfiller, cfg)
	h := NewHandlers(svc, headerIdentityProvider{})
	mux := http.NewServeMux()
	h.Register(mux)

	// 1. 未登录下单返回 401。
	req := httptest.NewRequest(http.MethodPost, "/api/billing/orders", bytes.NewBufferString(`{"sku":"credits_50","channel":"sandbox"}`))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth create order status = %d, want 401", rec.Code)
	}

	// 2. 登录用户创建积分包订单。
	req = httptest.NewRequest(http.MethodPost, "/api/billing/orders", bytes.NewBufferString(`{"sku":"credits_50","channel":"native"}`))
	req.Header.Set("X-Test-User", "u_alice")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("create order status = %d, body=%s", rec.Code, rec.Body.String())
	}

	var createResp struct {
		Order        Order              `json:"order"`
		PayURL       string             `json:"pay_url"`
		PrepayParams *JSAPIPrepayParams `json:"prepay_params"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &createResp); err != nil {
		t.Fatalf("decode create order resp: %v", err)
	}
	if createResp.Order.OrderNo == "" || createResp.Order.Status != StatusPending {
		t.Fatalf("unexpected order: %+v", createResp.Order)
	}
	if createResp.Order.Provider != ProviderSandbox || createResp.Order.Channel != ChannelSandbox {
		t.Fatalf("provider/channel = %s/%s, want sandbox/sandbox", createResp.Order.Provider, createResp.Order.Channel)
	}
	if createResp.PayURL != "/billing?sandbox_order="+createResp.Order.OrderNo {
		t.Fatalf("pay_url = %q, want sandbox path", createResp.PayURL)
	}
	if createResp.PrepayParams != nil {
		t.Fatalf("expected nil prepay_params for sandbox")
	}
	// 验证 JSON 契约包含 prepay_params: null 与 RFC3339 时间戳。
	var rawMap map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &rawMap); err != nil {
		t.Fatalf("unmarshal raw map: %v", err)
	}
	if _, exists := rawMap["prepay_params"]; !exists {
		t.Fatalf("response JSON missing prepay_params key")
	}
	orderMap := rawMap["order"].(map[string]any)
	if _, err := time.Parse(time.RFC3339, orderMap["created_at"].(string)); err != nil {
		t.Fatalf("created_at not RFC3339: %v", err)
	}

	orderNo := createResp.Order.OrderNo

	// 3. 其他用户越权查看与沙箱支付均返回 403。
	req = httptest.NewRequest(http.MethodGet, "/api/billing/orders/"+orderNo, nil)
	req.Header.Set("X-Test-User", "u_bob")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("other user get order status = %d, want 403", rec.Code)
	}

	req = httptest.NewRequest(http.MethodPost, "/api/billing/sandbox/pay/"+orderNo, nil)
	req.Header.Set("X-Test-User", "u_bob")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("other user sandbox pay status = %d, want 403", rec.Code)
	}

	// 4. 沙箱模式下微信回调接口返回 403。
	req = httptest.NewRequest(http.MethodPost, "/api/billing/webhooks/wechat", bytes.NewBufferString(`{}`))
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("wechat webhook in sandbox mode status = %d, want 403", rec.Code)
	}

	// 5. 若履约事务内报错，订单状态与履约表原子回滚，保持 pending。
	fulfiller.failNext = errors.New("simulated ledger failure")
	req = httptest.NewRequest(http.MethodPost, "/api/billing/sandbox/pay/"+orderNo, nil)
	req.Header.Set("X-Test-User", "u_alice")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("sandbox pay on fulfill error status = %d, want 500", rec.Code)
	}
	gotOrder, err := store.Get(orderNo)
	if err != nil {
		t.Fatalf("store.Get after rollback: %v", err)
	}
	if gotOrder.Status != StatusPending {
		t.Fatalf("order status after fulfill rollback = %s, want pending", gotOrder.Status)
	}

	// 6. 正常模拟支付：订单变 paid 且积分原子到账。
	req = httptest.NewRequest(http.MethodPost, "/api/billing/sandbox/pay/"+orderNo, nil)
	req.Header.Set("X-Test-User", "u_alice")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("sandbox pay status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var payResp struct {
		OK    bool  `json:"ok"`
		Order Order `json:"order"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payResp); err != nil {
		t.Fatalf("decode sandbox pay resp: %v", err)
	}
	if !payResp.OK || payResp.Order.Status != StatusPaid || payResp.Order.PaidAt == nil {
		t.Fatalf("unexpected paid order: %+v", payResp)
	}
	if fulfiller.Calls() != 1 || fulfiller.creditsByU["u_alice"] != 50 {
		t.Fatalf("fulfiller calls=%d credits=%d, want 1/50", fulfiller.Calls(), fulfiller.creditsByU["u_alice"])
	}

	// 7. 重复模拟支付严格幂等：返回 200 且不双发积分。
	req = httptest.NewRequest(http.MethodPost, "/api/billing/sandbox/pay/"+orderNo, nil)
	req.Header.Set("X-Test-User", "u_alice")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("duplicate sandbox pay status = %d, want 200", rec.Code)
	}
	if fulfiller.Calls() != 1 || fulfiller.creditsByU["u_alice"] != 50 {
		t.Fatalf("duplicate pay caused double fulfillment: calls=%d credits=%d", fulfiller.Calls(), fulfiller.creditsByU["u_alice"])
	}

	// 8. 管理员可查看任意用户订单并代为触发月卡沙箱支付。
	req = httptest.NewRequest(http.MethodPost, "/api/billing/orders", bytes.NewBufferString(`{"sku":"sub_creator_monthly","channel":"sandbox"}`))
	req.Header.Set("X-Test-User", "u_alice")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("create sub order status = %d", rec.Code)
	}
	var subResp struct {
		Order Order `json:"order"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &subResp)

	req = httptest.NewRequest(http.MethodPost, "/api/billing/sandbox/pay/"+subResp.Order.OrderNo, nil)
	req.Header.Set("X-Test-User", "u_admin")
	req.Header.Set("X-Test-Role", RoleAdmin)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin sandbox pay status = %d, want 200", rec.Code)
	}
	if fulfiller.subsByU["u_alice"] != "creator_monthly" {
		t.Fatalf("subscription not fulfilled: %+v", fulfiller.subsByU)
	}

	// 9. 用户订单列表隔离。
	req = httptest.NewRequest(http.MethodGet, "/api/billing/orders?limit=10&offset=0", nil)
	req.Header.Set("X-Test-User", "u_alice")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("list alice orders status = %d", rec.Code)
	}
	var listResp struct {
		Items []Order `json:"items"`
		Total int     `json:"total"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &listResp)
	if listResp.Total != 2 || len(listResp.Items) != 2 {
		t.Fatalf("alice orders total=%d len=%d, want 2", listResp.Total, len(listResp.Items))
	}

	req = httptest.NewRequest(http.MethodGet, "/api/billing/orders", nil)
	req.Header.Set("X-Test-User", "u_bob")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	var bobList struct {
		Items []Order `json:"items"`
		Total int     `json:"total"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &bobList)
	if bobList.Total != 0 || len(bobList.Items) != 0 {
		t.Fatalf("bob should see 0 orders, got total=%d", bobList.Total)
	}
}

func TestSandboxReconcilerClosesExpiredAndExitsGracefully(t *testing.T) {
	db := openTestSQLite(t)
	store, err := NewStore(db)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	var nowUnix atomic.Int64
	baseNow := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	nowUnix.Store(baseNow.Unix())

	cfg := Config{
		Provider:          ProviderSandbox,
		OrderTTL:          5 * time.Minute,
		ReconcileInterval: 15 * time.Millisecond,
		NowFunc: func() time.Time {
			return time.Unix(nowUnix.Load(), 0).UTC()
		},
	}
	gw, err := NewGateway(cfg)
	if err != nil {
		t.Fatalf("NewGateway: %v", err)
	}
	svc := NewService(store, gw, defaultMockCatalog(), nil, cfg)

	ord, err := svc.CreateOrder(context.Background(), CallerInfo{
		UserID:        "u_alice",
		Role:          RoleUser,
		Authenticated: true,
	}, "credits_50", ChannelSandbox)
	if err != nil {
		t.Fatalf("CreateOrder: %v", err)
	}

	// 推进时钟越过 expires_at。
	nowUnix.Store(baseNow.Add(10 * time.Minute).Unix())

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		svc.StartReconciler(ctx)
	}()

	deadline := time.Now().Add(2 * time.Second)
	for {
		cur, gerr := store.Get(ord.OrderNo)
		if gerr == nil && cur.Status == StatusClosed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("order did not close via StartReconciler; last status=%v", cur)
		}
		time.Sleep(10 * time.Millisecond)
	}

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatalf("StartReconciler did not exit on ctx cancel")
	}
}

func TestConfigFromEnvDefaults(t *testing.T) {
	t.Setenv("PAYMENT_PROVIDER", "")
	t.Setenv("PUBLIC_BASE_URL", "https://dotamoment.example.com/")
	t.Setenv("WECHAT_PAY_NOTIFY_URL", "")
	t.Setenv("WECHAT_PAY_BASE_URL", "")

	cfg := ConfigFromEnv()
	if cfg.Provider != ProviderSandbox {
		t.Fatalf("default provider = %q, want sandbox", cfg.Provider)
	}
	if cfg.WeChatNotifyURL != "https://dotamoment.example.com/api/billing/webhooks/wechat" {
		t.Fatalf("default notify url = %q", cfg.WeChatNotifyURL)
	}
	if cfg.WeChatBaseURL != defaultWeChatBaseURL {
		t.Fatalf("default base url = %q", cfg.WeChatBaseURL)
	}
}

func TestCancelOrderStateMachineAndPermissions(t *testing.T) {
	db := openTestSQLite(t)
	store, err := NewStore(db)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cfg := Config{Provider: ProviderSandbox}
	gw, err := NewGateway(cfg)
	if err != nil {
		t.Fatalf("NewGateway: %v", err)
	}
	fulfiller := newMockFulfiller(t, db)
	svc := NewService(store, gw, defaultMockCatalog(), fulfiller, cfg)
	h := NewHandlers(svc, headerIdentityProvider{})
	mux := http.NewServeMux()
	h.Register(mux)

	alice := CallerInfo{UserID: "u_alice", Role: RoleUser, Authenticated: true}
	ordPending, err := svc.CreateOrder(context.Background(), alice, "credits_50", ChannelSandbox)
	if err != nil {
		t.Fatalf("CreateOrder pending: %v", err)
	}
	ordPaid, err := svc.CreateOrder(context.Background(), alice, "credits_50", ChannelSandbox)
	if err != nil {
		t.Fatalf("CreateOrder paid: %v", err)
	}
	if _, err := svc.SandboxPay(context.Background(), alice, ordPaid.OrderNo); err != nil {
		t.Fatalf("SandboxPay: %v", err)
	}
	ordRefunded, err := svc.CreateOrder(context.Background(), alice, "credits_50", ChannelSandbox)
	if err != nil {
		t.Fatalf("CreateOrder refunded: %v", err)
	}
	if _, err := svc.SandboxPay(context.Background(), alice, ordRefunded.OrderNo); err != nil {
		t.Fatalf("SandboxPay refunded: %v", err)
	}
	if _, err := svc.RefundOrder(context.Background(), ordRefunded.OrderNo, "u_admin", "测试退款"); err != nil {
		t.Fatalf("RefundOrder: %v", err)
	}
	ordAdminCancel, err := svc.CreateOrder(context.Background(), alice, "credits_50", ChannelSandbox)
	if err != nil {
		t.Fatalf("CreateOrder admin cancel: %v", err)
	}

	// 1. 未登录 -> 401
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/billing/orders/"+ordPending.OrderNo+"/cancel", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth cancel status=%d, want 401", rec.Code)
	}

	// 2. 非归属用户 -> 403
	req := httptest.NewRequest(http.MethodPost, "/api/billing/orders/"+ordPending.OrderNo+"/cancel", nil)
	req.Header.Set("X-Test-User", "u_bob")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("other user cancel status=%d, want 403", rec.Code)
	}

	// 3. 归属用户取消 pending -> 200 closed
	req = httptest.NewRequest(http.MethodPost, "/api/billing/orders/"+ordPending.OrderNo+"/cancel", nil)
	req.Header.Set("X-Test-User", "u_alice")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("owner cancel status=%d body=%s", rec.Code, rec.Body.String())
	}
	var cancelResp struct {
		OK    bool  `json:"ok"`
		Order Order `json:"order"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &cancelResp)
	if !cancelResp.OK || cancelResp.Order.Status != StatusClosed {
		t.Fatalf("unexpected cancel resp: %+v", cancelResp)
	}

	// 4. 对已 closed 订单再次取消 -> 200 幂等返回
	req = httptest.NewRequest(http.MethodPost, "/api/billing/orders/"+ordPending.OrderNo+"/cancel", nil)
	req.Header.Set("X-Test-User", "u_alice")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("idempotent closed cancel status=%d, want 200", rec.Code)
	}

	// 5. 管理员可代取消任意用户 pending 订单 -> 200 closed
	req = httptest.NewRequest(http.MethodPost, "/api/billing/orders/"+ordAdminCancel.OrderNo+"/cancel", nil)
	req.Header.Set("X-Test-User", "u_admin")
	req.Header.Set("X-Test-Role", RoleAdmin)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin cancel status=%d, want 200", rec.Code)
	}

	// 6. 已 paid 订单取消 -> 409 ORDER_ALREADY_PAID
	req = httptest.NewRequest(http.MethodPost, "/api/billing/orders/"+ordPaid.OrderNo+"/cancel", nil)
	req.Header.Set("X-Test-User", "u_alice")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("paid cancel status=%d, want 409", rec.Code)
	}
	var apiErr APIError
	_ = json.Unmarshal(rec.Body.Bytes(), &apiErr)
	if apiErr.Code != "ORDER_ALREADY_PAID" {
		t.Fatalf("paid cancel code=%q, want ORDER_ALREADY_PAID", apiErr.Code)
	}

	// 7. 已 refunded 订单取消 -> 409 ORDER_ALREADY_REFUNDED
	req = httptest.NewRequest(http.MethodPost, "/api/billing/orders/"+ordRefunded.OrderNo+"/cancel", nil)
	req.Header.Set("X-Test-User", "u_alice")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("refunded cancel status=%d, want 409", rec.Code)
	}
	apiErr = APIError{}
	_ = json.Unmarshal(rec.Body.Bytes(), &apiErr)
	if apiErr.Code != "ORDER_ALREADY_REFUNDED" {
		t.Fatalf("refunded cancel code=%q, want ORDER_ALREADY_REFUNDED", apiErr.Code)
	}
}

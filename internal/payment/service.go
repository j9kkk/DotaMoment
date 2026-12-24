package payment

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Service 编排支付下单、沙箱模拟支付、微信回调处理、主动查单与过期对账。
type Service struct {
	store             *Store
	gw                Gateway
	catalog           CatalogProvider
	fulfiller         Fulfiller
	cfg               Config
	orderTTL          time.Duration
	reconcileInterval time.Duration
	syncCooldown      time.Duration
	nowFunc           func() time.Time
	logger            *slog.Logger

	syncMu   sync.Mutex
	lastSync map[string]time.Time

	hookMu           sync.RWMutex
	onOrderPaid      func(order *Order)
	refunder         Refunder
	onOrderRefundTx  func(tx *sql.Tx, order *Order, outcome RefundOutcome, operatorID, reason string) error
}

// NewService 构造支付编排服务。
func NewService(store *Store, gw Gateway, catalog CatalogProvider, fulfiller Fulfiller, cfg Config) *Service {
	ttl := cfg.OrderTTL
	if ttl <= 0 {
		ttl = defaultOrderTTL
	}
	interval := cfg.ReconcileInterval
	if interval <= 0 {
		interval = defaultReconcileInterval
	}
	cooldown := cfg.SyncCooldown
	if cooldown <= 0 {
		cooldown = defaultSyncCooldown
	}
	nowFn := cfg.NowFunc
	if nowFn == nil {
		nowFn = time.Now
	}
	return &Service{
		store:             store,
		gw:                gw,
		catalog:           catalog,
		fulfiller:         fulfiller,
		cfg:               cfg,
		orderTTL:          ttl,
		reconcileInterval: interval,
		syncCooldown:      cooldown,
		nowFunc:           nowFn,
		logger:            slog.Default(),
		lastSync:          make(map[string]time.Time),
	}
}

// SetLogger 注入结构化日志实例。
func (s *Service) SetLogger(l *slog.Logger) {
	if l != nil {
		s.logger = l
	}
}

// SetOnOrderPaid 注入订单首次由 pending -> paid 且 SQLite 事务提交成功后的回调（绝不在事务内或重复回放时触发）。
func (s *Service) SetOnOrderPaid(fn func(order *Order)) {
	s.hookMu.Lock()
	s.onOrderPaid = fn
	s.hookMu.Unlock()
}

// SetRefunder 注入管理员订单退款时的逆向履约执行器（未显式设置时自动尝试从 fulfiller 断言 Refunder）。
func (s *Service) SetRefunder(r Refunder) {
	s.hookMu.Lock()
	s.refunder = r
	s.hookMu.Unlock()
}

// SetOnOrderRefundedTx 注入管理员退款事务内的审计日志回调（与订单状态更新和权益扣回同一事务提交/回滚）。
func (s *Service) SetOnOrderRefundedTx(fn func(tx *sql.Tx, order *Order, outcome RefundOutcome, operatorID, reason string) error) {
	s.hookMu.Lock()
	s.onOrderRefundTx = fn
	s.hookMu.Unlock()
}

func (s *Service) getRefunder() Refunder {
	s.hookMu.RLock()
	r := s.refunder
	s.hookMu.RUnlock()
	if r != nil {
		return r
	}
	if rf, ok := s.fulfiller.(Refunder); ok {
		return rf
	}
	return nil
}

func (s *Service) getOnOrderRefundedTx() func(tx *sql.Tx, order *Order, outcome RefundOutcome, operatorID, reason string) error {
	s.hookMu.RLock()
	fn := s.onOrderRefundTx
	s.hookMu.RUnlock()
	return fn
}

func (s *Service) getOnOrderPaid() func(order *Order) {
	s.hookMu.RLock()
	fn := s.onOrderPaid
	s.hookMu.RUnlock()
	return fn
}

// Provider 返回当前激活的支付网关名称（"sandbox" | "wechat_v3"）。
func (s *Service) Provider() string {
	if s.gw == nil {
		return ProviderSandbox
	}
	return s.gw.Name()
}

func (s *Service) now() time.Time {
	if s.nowFunc != nil {
		return s.nowFunc()
	}
	return time.Now()
}

// CreateOrder 为已登录用户创建支付订单并调用网关生成预支付凭证。
func (s *Service) CreateOrder(ctx context.Context, caller CallerInfo, skuCode, channel string) (*Order, error) {
	if !caller.Authenticated || strings.TrimSpace(caller.UserID) == "" {
		return nil, ErrUnauthorized
	}
	if s.catalog == nil {
		return nil, errors.New("payment catalog provider not configured")
	}
	sku, ok := s.catalog.GetSKU(strings.TrimSpace(skuCode))
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrSKUNotFound, skuCode)
	}
	if sku.AmountFen <= 0 {
		return nil, fmt.Errorf("%w: invalid sku amount %d", ErrInvalidArgument, sku.AmountFen)
	}

	ch := strings.ToLower(strings.TrimSpace(channel))
	provider := s.Provider()
	switch provider {
	case ProviderWeChatV3:
		if ch == ChannelSandbox {
			return nil, fmt.Errorf("%w: sandbox channel is not allowed in wechat_v3 mode", ErrInvalidChannel)
		}
		if ch == "" {
			ch = ChannelNative
		}
		if ch != ChannelNative && ch != ChannelJSAPI {
			return nil, fmt.Errorf("%w: unsupported channel %q", ErrInvalidChannel, channel)
		}
		if ch == ChannelJSAPI && strings.TrimSpace(caller.MPOpenID) == "" {
			return nil, ErrMissingMPOpenID
		}
	case ProviderSandbox:
		if ch == "" {
			ch = ChannelSandbox
		} else if ch != ChannelSandbox && ch != ChannelNative && ch != ChannelJSAPI {
			return nil, fmt.Errorf("%w: unsupported channel %q", ErrInvalidChannel, channel)
		}
	default:
		return nil, fmt.Errorf("unsupported provider %q", provider)
	}

	now := s.now().UTC()
	orderNo, err := generateOrderNo(now)
	if err != nil {
		return nil, fmt.Errorf("generate order_no: %w", err)
	}
	currency := sku.Currency
	if currency == "" {
		currency = CurrencyCNY
	}
	expiresAt := now.Add(s.orderTTL)

	prepayRes, err := s.gw.CreatePrepay(ctx, PrepayRequest{
		OrderNo:     orderNo,
		Title:       sku.Name,
		AmountFen:   sku.AmountFen,
		Currency:    currency,
		Channel:     ch,
		PayerOpenID: strings.TrimSpace(caller.MPOpenID),
		NotifyURL:   s.cfg.WeChatNotifyURL,
		ExpiresAt:   expiresAt,
	})
	if err != nil {
		return nil, err
	}

	effectiveChannel := prepayRes.Channel
	if effectiveChannel == "" {
		effectiveChannel = ch
	}

	order := &Order{
		OrderNo:      orderNo,
		UserID:       caller.UserID,
		SKU:          sku.Code,
		Title:        sku.Name,
		AmountFen:    sku.AmountFen,
		Currency:     currency,
		Channel:      effectiveChannel,
		Provider:     provider,
		Status:       StatusPending,
		PayURL:       prepayRes.PayURL,
		PrepayParams: prepayRes.PrepayParams,
		ExpiresAt:    expiresAt,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := s.store.Create(order); err != nil {
		return nil, err
	}
	return s.store.Get(orderNo)
}

// GetOrder 查询单笔订单（仅归属者或管理员可读）；当 syncRemote=true 且订单为 pending 时按 3s 冷却触发主动查单。
func (s *Service) GetOrder(ctx context.Context, caller CallerInfo, orderNo string, syncRemote bool) (*Order, error) {
	if !caller.Authenticated || strings.TrimSpace(caller.UserID) == "" {
		return nil, ErrUnauthorized
	}
	order, err := s.store.Get(strings.TrimSpace(orderNo))
	if err != nil {
		return nil, err
	}
	if order.UserID != caller.UserID && caller.Role != RoleAdmin {
		return nil, ErrForbidden
	}
	if syncRemote && order.Status == StatusPending && s.allowSync(order.OrderNo, s.now()) {
		updated, serr := s.SyncOrder(ctx, order.OrderNo)
		if serr != nil {
			s.logger.Warn("active order sync failed", "order_no", order.OrderNo, "error", serr)
			return order, nil
		}
		if updated != nil {
			return updated, nil
		}
	}
	return order, nil
}

// ListUserOrders 分页列出当前用户的历史订单。
func (s *Service) ListUserOrders(caller CallerInfo, limit, offset int) ([]*Order, int, error) {
	if !caller.Authenticated || strings.TrimSpace(caller.UserID) == "" {
		return nil, 0, ErrUnauthorized
	}
	return s.store.ListByUser(caller.UserID, limit, offset)
}

// CancelOrder 允许订单归属者或管理员取消待支付（pending）订单：
//   - pending -> 更新为 closed 并返回最新订单；
//   - closed -> 幂等返回最新订单；
//   - paid -> 返回 ErrOrderAlreadyPaid；
//   - refunded -> 返回 ErrOrderAlreadyRefunded。
func (s *Service) CancelOrder(_ context.Context, caller CallerInfo, orderNo string) (*Order, error) {
	if !caller.Authenticated || strings.TrimSpace(caller.UserID) == "" {
		return nil, ErrUnauthorized
	}
	no := strings.TrimSpace(orderNo)
	if no == "" {
		return nil, fmt.Errorf("%w: empty order_no", ErrInvalidArgument)
	}
	order, err := s.store.Get(no)
	if err != nil {
		return nil, err
	}
	if order.UserID != caller.UserID && caller.Role != RoleAdmin {
		return nil, ErrForbidden
	}

	switch order.Status {
	case StatusClosed:
		return order, nil
	case StatusPaid:
		return nil, ErrOrderAlreadyPaid
	case StatusRefunded:
		return nil, ErrOrderAlreadyRefunded
	case StatusPending:
		closed, err := s.store.CloseOrder(order.OrderNo, s.now().UTC())
		if err != nil {
			return nil, err
		}
		latest, err := s.store.Get(order.OrderNo)
		if err != nil {
			return nil, err
		}
		if closed || latest.Status == StatusClosed {
			return latest, nil
		}
		switch latest.Status {
		case StatusPaid:
			return nil, ErrOrderAlreadyPaid
		case StatusRefunded:
			return nil, ErrOrderAlreadyRefunded
		default:
			return nil, fmt.Errorf("%w: status=%s", ErrOrderNotPending, latest.Status)
		}
	default:
		return nil, fmt.Errorf("%w: status=%s", ErrOrderNotPending, order.Status)
	}
}

// AdminRefundResult 描述管理员对已支付订单执行退款的逆向状态机结果。
type AdminRefundResult struct {
	OK                    bool   `json:"ok"`
	Order                 *Order `json:"order"`
	ClawedBackCredits     int    `json:"clawed_back_credits"`
	SubscriptionCancelled bool   `json:"subscription_cancelled"`
	AlreadyRefunded       bool   `json:"already_refunded,omitempty"`
}

// RefundOrder 由管理员对已支付（paid）订单执行单事务逆向退款：
//   - reason 去空格为空返回 ErrInvalidReason；
//   - refunded 幂等返回 200（不重复扣回、不重复写审计）；
//   - pending/closed 返回 ErrOrderNotPaid；
//   - paid 在同一 SQLite 事务内更新订单为 refunded、扣回积分或缩减/取消订阅并写入审计日志。
func (s *Service) RefundOrder(ctx context.Context, orderNo, operatorID, reason string) (*AdminRefundResult, error) {
	trimmedReason := strings.TrimSpace(reason)
	if trimmedReason == "" {
		return nil, ErrInvalidReason
	}
	no := strings.TrimSpace(orderNo)
	if no == "" {
		return nil, fmt.Errorf("%w: empty order_no", ErrInvalidArgument)
	}
	op := strings.TrimSpace(operatorID)
	if op == "" {
		op = "dev_admin"
	}

	tx, err := s.store.BeginTx(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin refund order tx: %w", err)
	}
	defer tx.Rollback()

	order, err := s.store.GetTx(tx, no)
	if err != nil {
		return nil, err
	}
	if order.Status == StatusRefunded {
		return &AdminRefundResult{
			OK:              true,
			Order:           order,
			AlreadyRefunded: true,
		}, nil
	}
	if order.Status != StatusPaid {
		return nil, fmt.Errorf("%w: status=%s", ErrOrderNotPaid, order.Status)
	}

	var sku SKUInfo
	if s.catalog != nil {
		if info, ok := s.catalog.GetSKU(order.SKU); ok {
			sku = info
		}
	}

	now := s.now().UTC()
	updated, err := s.store.MarkRefundedTx(tx, order.OrderNo, now)
	if err != nil {
		return nil, err
	}
	if !updated {
		latest, gerr := s.store.GetTx(tx, order.OrderNo)
		if gerr != nil {
			return nil, gerr
		}
		if latest.Status == StatusRefunded {
			return &AdminRefundResult{
				OK:              true,
				Order:           latest,
				AlreadyRefunded: true,
			}, nil
		}
		return nil, fmt.Errorf("%w: status=%s", ErrOrderNotPaid, latest.Status)
	}

	order.Status = StatusRefunded
	order.UpdatedAt = now

	var outcome RefundOutcome
	if rf := s.getRefunder(); rf != nil {
		outcome, err = rf.RefundOrderTx(tx, order, sku, op, trimmedReason)
		if err != nil {
			return nil, fmt.Errorf("reverse fulfill order %s: %w", order.OrderNo, err)
		}
	}

	if auditFn := s.getOnOrderRefundedTx(); auditFn != nil {
		if err := auditFn(tx, order, outcome, op, trimmedReason); err != nil {
			return nil, fmt.Errorf("record order refund audit %s: %w", order.OrderNo, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit refund order tx: %w", err)
	}

	refundedOrder, err := s.store.Get(order.OrderNo)
	if err != nil {
		return nil, err
	}
	return &AdminRefundResult{
		OK:                    true,
		Order:                 refundedOrder,
		ClawedBackCredits:     outcome.ClawedBackCredits,
		SubscriptionCancelled: outcome.SubscriptionCancelled,
	}, nil
}

// SandboxPay 在 PAYMENT_PROVIDER=sandbox 模式下模拟完成支付并调用与微信回调完全一致的原子履约路径。
func (s *Service) SandboxPay(ctx context.Context, caller CallerInfo, orderNo string) (*Order, error) {
	if s.Provider() != ProviderSandbox {
		return nil, ErrSandboxDisabled
	}
	if !caller.Authenticated || strings.TrimSpace(caller.UserID) == "" {
		return nil, ErrUnauthorized
	}
	order, err := s.store.Get(strings.TrimSpace(orderNo))
	if err != nil {
		return nil, err
	}
	if order.UserID != caller.UserID && caller.Role != RoleAdmin {
		return nil, ErrForbidden
	}
	if order.Provider != ProviderSandbox {
		return nil, ErrSandboxDisabled
	}
	now := s.now().UTC()
	amount := order.AmountFen
	return s.CompleteOrderTx(
		ctx,
		order.OrderNo,
		"SANDBOX_"+order.OrderNo,
		`{"provider":"sandbox","trade_state":"SUCCESS"}`,
		now,
		&amount,
		order.Currency,
	)
}

// HandleWeChatNotify 处理微信支付 V3 异步回调（验签、解密、核对金额与币种、原子履约）。
func (s *Service) HandleWeChatNotify(ctx context.Context, r *http.Request, rawBody []byte) (*Order, error) {
	if s.Provider() != ProviderWeChatV3 {
		return nil, ErrWebhookDisabled
	}
	ev, err := s.gw.VerifyAndParseNotify(r, rawBody)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(ev.OrderNo) == "" {
		return nil, fmt.Errorf("%w: missing out_trade_no", ErrNotifyMismatch)
	}
	if ev.TradeState != "SUCCESS" {
		// 非支付成功事件（如关闭/撤单通知）不做履约，正常应答微信避免反复重试。
		return nil, nil
	}
	amount := ev.AmountFen
	paidAt := ev.PaidAt
	if paidAt.IsZero() {
		paidAt = s.now().UTC()
	}
	return s.CompleteOrderTx(ctx, ev.OrderNo, ev.ProviderTradeNo, ev.RawJSON, paidAt, &amount, ev.Currency)
}

// CompleteOrderTx 在单个 SQLite 事务内完成：核对金额与币种 → 幂等推进订单为 paid → 原子调用 Fulfiller 入账。
// SandboxPay、HandleWeChatNotify 与主动查单 SyncOrder 全部复用此唯一履约入口。
func (s *Service) CompleteOrderTx(
	ctx context.Context,
	orderNo, providerTradeNo, rawNotify string,
	paidAt time.Time,
	verifyAmount *int,
	verifyCurrency string,
) (*Order, error) {
	tx, err := s.store.BeginTx(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin complete order tx: %w", err)
	}
	defer tx.Rollback()

	order, err := s.store.GetTx(tx, orderNo)
	if err != nil {
		return nil, err
	}

	if verifyAmount != nil {
		if verifyCurrency == "" || verifyCurrency != order.Currency {
			return nil, fmt.Errorf("%w: currency got %q want %q", ErrAmountMismatch, verifyCurrency, order.Currency)
		}
		if *verifyAmount != order.AmountFen {
			return nil, fmt.Errorf("%w: amount got %d want %d", ErrAmountMismatch, *verifyAmount, order.AmountFen)
		}
	}

	if order.Status == StatusPaid {
		// 幂等放行：重复回调或重复模拟支付绝不双发积分/月卡。
		return order, nil
	}
	if order.Status != StatusPending {
		return nil, fmt.Errorf("%w: status=%s", ErrOrderNotPending, order.Status)
	}

	var sku SKUInfo
	if s.catalog != nil {
		var ok bool
		sku, ok = s.catalog.GetSKU(order.SKU)
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrSKUNotFound, order.SKU)
		}
	}

	now := s.now().UTC()
	if paidAt.IsZero() {
		paidAt = now
	} else {
		paidAt = paidAt.UTC()
	}

	updated, err := s.store.MarkPaidTx(tx, order.OrderNo, providerTradeNo, rawNotify, paidAt, now)
	if err != nil {
		return nil, err
	}
	if !updated {
		latest, gerr := s.store.GetTx(tx, order.OrderNo)
		if gerr != nil {
			return nil, gerr
		}
		if latest.Status == StatusPaid {
			return latest, nil
		}
		return nil, fmt.Errorf("%w: status=%s", ErrOrderNotPending, latest.Status)
	}

	paidCopy := paidAt
	order.Status = StatusPaid
	order.ProviderTradeNo = providerTradeNo
	order.PaidAt = &paidCopy
	order.UpdatedAt = now

	if s.fulfiller != nil {
		if err := s.fulfiller.FulfillOrderTx(tx, order, sku); err != nil {
			return nil, fmt.Errorf("fulfill order %s: %w", order.OrderNo, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit complete order tx: %w", err)
	}
	paidOrder, err := s.store.Get(order.OrderNo)
	if err != nil {
		return nil, err
	}
	if fn := s.getOnOrderPaid(); fn != nil && paidOrder != nil {
		cp := *paidOrder
		fn(&cp)
	}
	return paidOrder, nil
}

// SyncOrder 主动调用支付网关查单并在已支付时立即执行原子履约。
func (s *Service) SyncOrder(ctx context.Context, orderNo string) (*Order, error) {
	order, err := s.store.Get(strings.TrimSpace(orderNo))
	if err != nil {
		return nil, err
	}
	if order.Status != StatusPending {
		return order, nil
	}
	res, err := s.gw.QueryOrder(ctx, order.OrderNo)
	if err != nil {
		return nil, err
	}
	switch strings.ToUpper(strings.TrimSpace(res.TradeState)) {
	case "SUCCESS":
		amount := res.AmountFen
		return s.CompleteOrderTx(ctx, order.OrderNo, res.ProviderTradeNo, res.RawJSON, res.PaidAt, &amount, res.Currency)
	case "CLOSED", "REVOKED":
		if _, cerr := s.store.CloseOrder(order.OrderNo, s.now().UTC()); cerr != nil {
			return nil, cerr
		}
		return s.store.Get(order.OrderNo)
	default:
		return order, nil
	}
}

// ReconcileExpired 扫描已过期仍为 pending 的订单：先主动查单补漏，未支付则置为 closed。
func (s *Service) ReconcileExpired(ctx context.Context) (paidCount int, closedCount int, err error) {
	now := s.now().UTC()
	expired, err := s.store.ListExpiredPending(now, 100)
	if err != nil {
		return 0, 0, err
	}
	var firstErr error
	for _, ord := range expired {
		if ctx != nil && ctx.Err() != nil {
			return paidCount, closedCount, ctx.Err()
		}
		res, qerr := s.gw.QueryOrder(ctx, ord.OrderNo)
		if qerr != nil {
			s.logger.Warn("reconciler query order failed", "order_no", ord.OrderNo, "error", qerr)
			if firstErr == nil {
				firstErr = qerr
			}
			continue
		}
		if strings.EqualFold(strings.TrimSpace(res.TradeState), "SUCCESS") {
			amount := res.AmountFen
			if _, cerr := s.CompleteOrderTx(ctx, ord.OrderNo, res.ProviderTradeNo, res.RawJSON, res.PaidAt, &amount, res.Currency); cerr != nil {
				s.logger.Warn("reconciler complete order failed", "order_no", ord.OrderNo, "error", cerr)
				if firstErr == nil {
					firstErr = cerr
				}
				continue
			}
			paidCount++
			continue
		}
		closed, cerr := s.store.CloseOrder(ord.OrderNo, s.now().UTC())
		if cerr != nil {
			if firstErr == nil {
				firstErr = cerr
			}
			continue
		}
		if closed {
			closedCount++
		}
	}
	return paidCount, closedCount, firstErr
}

// StartReconciler 运行后台订单对账与过期关单循环，随 ctx 取消优雅退出。
func (s *Service) StartReconciler(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	ticker := time.NewTicker(s.reconcileInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			paid, closed, err := s.ReconcileExpired(ctx)
			if err != nil && !errors.Is(err, context.Canceled) {
				s.logger.Warn("order reconciler sweep finished with errors", "paid", paid, "closed", closed, "error", err)
			} else if paid > 0 || closed > 0 {
				s.logger.Info("order reconciler sweep completed", "paid", paid, "closed", closed)
			}
		}
	}
}

func (s *Service) allowSync(orderNo string, now time.Time) bool {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	if last, ok := s.lastSync[orderNo]; ok && now.Sub(last) < s.syncCooldown {
		return false
	}
	// 防止长生命周期进程中 map 无限增长。
	if len(s.lastSync) > 1000 {
		cutoff := now.Add(-10 * s.syncCooldown)
		for k, ts := range s.lastSync {
			if ts.Before(cutoff) {
				delete(s.lastSync, k)
			}
		}
	}
	s.lastSync[orderNo] = now
	return true
}

func generateOrderNo(now time.Time) (string, error) {
	suffix, err := randomHex(4)
	if err != nil {
		return "", err
	}
	return "DM" + now.UTC().Format("20060102150405") + suffix, nil
}

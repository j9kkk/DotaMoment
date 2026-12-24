// Package payment 实现可插拔支付通道（Sandbox 模拟支付与纯标准库微信支付 V3）、
// 订单状态机、原子履约与轻量管理后台接口。
package payment

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// 支付通道、订单状态与角色常量。
const (
	ProviderSandbox  = "sandbox"
	ProviderWeChatV3 = "wechat_v3"

	ChannelSandbox = "sandbox"
	ChannelNative  = "native"
	ChannelJSAPI   = "jsapi"

	StatusPending  = "pending"
	StatusPaid     = "paid"
	StatusClosed   = "closed"
	StatusRefunded = "refunded"

	CurrencyCNY = "CNY"

	RoleUser  = "user"
	RoleAdmin = "admin"
)

// 通用领域错误。
var (
	ErrOrderNotFound      = errors.New("order not found")
	ErrSKUNotFound        = errors.New("sku not found")
	ErrUnauthorized       = errors.New("unauthorized")
	ErrForbidden          = errors.New("forbidden")
	ErrInvalidChannel     = errors.New("invalid payment channel")
	ErrMissingMPOpenID    = errors.New("请先通过微信小程序登录后再发起 JSAPI 支付")
	ErrSandboxDisabled    = errors.New("sandbox payment is disabled")
	ErrWebhookDisabled    = errors.New("wechat webhook is disabled in sandbox mode")
	ErrOrderNotPending      = errors.New("order is not pending")
	ErrOrderAlreadyPaid     = errors.New("order is already paid")
	ErrOrderAlreadyRefunded = errors.New("order is already refunded")
	ErrOrderNotPaid         = errors.New("order is not paid")
	ErrInvalidReason        = errors.New("reason is required")
	ErrJobNotFound          = errors.New("job not found")
	ErrJobNotCancellable    = errors.New("job is not cancellable")
	ErrNotifyUnauthorized   = errors.New("wechat notify verification failed")
	ErrNotifyMismatch     = errors.New("wechat notify payload mismatch")
	ErrAmountMismatch     = errors.New("order amount or currency mismatch")
	ErrNegativeBalance    = errors.New("balance cannot be negative")
	ErrUserNotFound       = errors.New("user not found")
	ErrInvalidArgument    = errors.New("invalid argument")
	ErrPromoNotFound      = errors.New("promo not found")
	ErrPromoCodeConflict  = errors.New("promo code conflict")
	ErrJobNotDone         = errors.New("job is not done")
)

var beijingLoc = time.FixedZone("CST", 8*3600)

// JSAPIPrepayParams 是微信小程序 wx.requestPayment 所需的二次签名参数。
type JSAPIPrepayParams struct {
	TimeStamp string `json:"timeStamp"`
	NonceStr  string `json:"nonceStr"`
	Package   string `json:"package"`  // "prepay_id=..."
	SignType  string `json:"signType"` // "RSA"
	PaySign   string `json:"paySign"`
}

// Order 表示一条支付订单记录（与 docs/phase2-spec.md §2.5 冻结契约完全一致）。
type Order struct {
	OrderNo         string             `json:"order_no"`
	UserID          string             `json:"user_id"`
	SKU             string             `json:"sku"`
	Title           string             `json:"title"`
	AmountFen       int                `json:"amount_fen"`
	Currency        string             `json:"currency"`
	Channel         string             `json:"channel"`  // "sandbox" | "native" | "jsapi"
	Provider        string             `json:"provider"` // "sandbox" | "wechat_v3"
	Status          string             `json:"status"`   // "pending" | "paid" | "closed" | "refunded"
	PayURL          string             `json:"pay_url,omitempty"`
	PrepayParams    *JSAPIPrepayParams `json:"prepay_params,omitempty"`
	ProviderTradeNo string             `json:"provider_trade_no,omitempty"`
	PaidAt          *time.Time         `json:"paid_at,omitempty"`
	ExpiresAt       time.Time          `json:"expires_at"`
	CreatedAt       time.Time          `json:"created_at"`
	UpdatedAt       time.Time          `json:"updated_at"`
}

// OrderFilter 用于后台或用户查询订单列表的筛选条件。
type OrderFilter struct {
	Status string
	UserID string
	Limit  int
	Offset int
}

// Store 负责 orders 表的 SQLite 持久化（与 jobs/auth/billing 共享同一个 *sql.DB）。
type Store struct {
	db *sql.DB
}

// NewStore 在共享 SQLite 数据库上初始化 orders 表并返回 Store。
func NewStore(db *sql.DB) (*Store, error) {
	if db == nil {
		return nil, errors.New("payment store requires non-nil *sql.DB")
	}
	s := &Store{db: db}
	if err := s.Migrate(); err != nil {
		return nil, err
	}
	return s, nil
}

// DB 返回底层共享数据库连接，供事务编排使用。
func (s *Store) DB() *sql.DB { return s.db }

// Migrate 幂等创建 orders 表与索引。
func (s *Store) Migrate() error {
	const schema = `
CREATE TABLE IF NOT EXISTS orders (
	order_no TEXT PRIMARY KEY,
	user_id TEXT NOT NULL,
	sku TEXT NOT NULL,
	title TEXT NOT NULL,
	amount_fen INTEGER NOT NULL,
	currency TEXT NOT NULL DEFAULT 'CNY',
	channel TEXT NOT NULL DEFAULT 'native',
	provider TEXT NOT NULL,
	status TEXT NOT NULL DEFAULT 'pending',
	pay_url TEXT NOT NULL DEFAULT '',
	prepay_params_json TEXT NOT NULL DEFAULT '',
	provider_trade_no TEXT NOT NULL DEFAULT '',
	raw_notify TEXT NOT NULL DEFAULT '',
	paid_at INTEGER NOT NULL DEFAULT 0,
	expires_at INTEGER NOT NULL,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_orders_user_created ON orders(user_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_orders_status_exp ON orders(status, expires_at);
`
	if _, err := s.db.Exec(schema); err != nil {
		return fmt.Errorf("migrate orders table failed: %w", err)
	}
	return nil
}

// Create 插入一条新的支付订单记录。
func (s *Store) Create(order *Order) error {
	if order == nil {
		return errors.New("order is nil")
	}
	var prepayJSON string
	if order.PrepayParams != nil {
		b, err := json.Marshal(order.PrepayParams)
		if err != nil {
			return fmt.Errorf("marshal prepay params: %w", err)
		}
		prepayJSON = string(b)
	}
	var paidAtUnix int64
	if order.PaidAt != nil {
		paidAtUnix = order.PaidAt.UTC().Unix()
	}
	currency := order.Currency
	if currency == "" {
		currency = CurrencyCNY
	}
	status := order.Status
	if status == "" {
		status = StatusPending
	}
	_, err := s.db.Exec(
		`INSERT INTO orders (
			order_no, user_id, sku, title, amount_fen, currency, channel, provider, status,
			pay_url, prepay_params_json, provider_trade_no, raw_notify, paid_at, expires_at, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		order.OrderNo,
		order.UserID,
		order.SKU,
		order.Title,
		order.AmountFen,
		currency,
		order.Channel,
		order.Provider,
		status,
		order.PayURL,
		prepayJSON,
		order.ProviderTradeNo,
		"",
		paidAtUnix,
		order.ExpiresAt.UTC().Unix(),
		order.CreatedAt.UTC().Unix(),
		order.UpdatedAt.UTC().Unix(),
	)
	if err != nil {
		return fmt.Errorf("insert order %s: %w", order.OrderNo, err)
	}
	return nil
}

const orderSelectCols = `order_no, user_id, sku, title, amount_fen, currency, channel, provider, status,
	pay_url, prepay_params_json, provider_trade_no, paid_at, expires_at, created_at, updated_at`

type rowScanner interface {
	Scan(dest ...any) error
}

func scanOrder(sc rowScanner) (*Order, error) {
	var (
		o          Order
		prepayJSON string
		paidAtUnix int64
		expUnix    int64
		createdAt  int64
		updatedAt  int64
	)
	if err := sc.Scan(
		&o.OrderNo,
		&o.UserID,
		&o.SKU,
		&o.Title,
		&o.AmountFen,
		&o.Currency,
		&o.Channel,
		&o.Provider,
		&o.Status,
		&o.PayURL,
		&prepayJSON,
		&o.ProviderTradeNo,
		&paidAtUnix,
		&expUnix,
		&createdAt,
		&updatedAt,
	); err != nil {
		return nil, err
	}
	if prepayJSON != "" {
		var pp JSAPIPrepayParams
		if err := json.Unmarshal([]byte(prepayJSON), &pp); err == nil {
			o.PrepayParams = &pp
		}
	}
	if paidAtUnix > 0 {
		t := time.Unix(paidAtUnix, 0).UTC()
		o.PaidAt = &t
	}
	o.ExpiresAt = time.Unix(expUnix, 0).UTC()
	o.CreatedAt = time.Unix(createdAt, 0).UTC()
	o.UpdatedAt = time.Unix(updatedAt, 0).UTC()
	return &o, nil
}

// Get 按 order_no 查询单个订单。
func (s *Store) Get(orderNo string) (*Order, error) {
	row := s.db.QueryRow(`SELECT `+orderSelectCols+` FROM orders WHERE order_no = ?`, orderNo)
	o, err := scanOrder(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrOrderNotFound
	}
	if err != nil {
		return nil, err
	}
	return o, nil
}

// GetTx 在指定事务内按 order_no 查询订单。
func (s *Store) GetTx(tx *sql.Tx, orderNo string) (*Order, error) {
	row := tx.QueryRow(`SELECT `+orderSelectCols+` FROM orders WHERE order_no = ?`, orderNo)
	o, err := scanOrder(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrOrderNotFound
	}
	if err != nil {
		return nil, err
	}
	return o, nil
}

// MarkPaidTx 在同一事务内将 pending 订单原子推进为 paid，返回是否发生状态变更。
func (s *Store) MarkPaidTx(tx *sql.Tx, orderNo, providerTradeNo, rawNotify string, paidAt, now time.Time) (bool, error) {
	res, err := tx.Exec(
		`UPDATE orders
		 SET status = ?, provider_trade_no = ?, raw_notify = ?, paid_at = ?, updated_at = ?
		 WHERE order_no = ? AND status = ?`,
		StatusPaid,
		providerTradeNo,
		rawNotify,
		paidAt.UTC().Unix(),
		now.UTC().Unix(),
		orderNo,
		StatusPending,
	)
	if err != nil {
		return false, fmt.Errorf("mark order %s paid: %w", orderNo, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

// CloseOrder 将仍为 pending 的订单置为 closed，返回是否发生状态变更。
func (s *Store) CloseOrder(orderNo string, now time.Time) (bool, error) {
	res, err := s.db.Exec(
		`UPDATE orders SET status = ?, updated_at = ? WHERE order_no = ? AND status = ?`,
		StatusClosed,
		now.UTC().Unix(),
		orderNo,
		StatusPending,
	)
	if err != nil {
		return false, fmt.Errorf("close order %s: %w", orderNo, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

// MarkRefundedTx 在同一事务内将 paid 订单原子推进为 refunded，返回是否发生状态变更。
func (s *Store) MarkRefundedTx(tx *sql.Tx, orderNo string, now time.Time) (bool, error) {
	res, err := tx.Exec(
		`UPDATE orders SET status = ?, updated_at = ? WHERE order_no = ? AND status = ?`,
		StatusRefunded,
		now.UTC().Unix(),
		orderNo,
		StatusPaid,
	)
	if err != nil {
		return false, fmt.Errorf("mark order %s refunded: %w", orderNo, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

// ListByUser 分页查询指定用户的订单（按创建时间倒序）。
func (s *Store) ListByUser(userID string, limit, offset int) ([]*Order, int, error) {
	return s.List(OrderFilter{
		UserID: userID,
		Limit:  limit,
		Offset: offset,
	})
}

// List 按条件分页查询订单（遵循 MaxOpenConns(1) 约束，先 count 再读取 rows 并立即关闭）。
func (s *Store) List(filter OrderFilter) ([]*Order, int, error) {
	limit := filter.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 200 {
		limit = 200
	}
	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}

	var conds []string
	var args []any
	if uid := strings.TrimSpace(filter.UserID); uid != "" {
		conds = append(conds, "user_id = ?")
		args = append(args, uid)
	}
	if st := strings.TrimSpace(filter.Status); st != "" {
		conds = append(conds, "status = ?")
		args = append(args, st)
	}
	whereClause := ""
	if len(conds) > 0 {
		whereClause = " WHERE " + strings.Join(conds, " AND ")
	}

	var total int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM orders`+whereClause, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count orders: %w", err)
	}

	queryArgs := append(append([]any(nil), args...), limit, offset)
	rows, err := s.db.Query(
		`SELECT `+orderSelectCols+` FROM orders`+whereClause+` ORDER BY created_at DESC, order_no DESC LIMIT ? OFFSET ?`,
		queryArgs...,
	)
	if err != nil {
		return nil, 0, fmt.Errorf("list orders: %w", err)
	}
	defer rows.Close()

	items := make([]*Order, 0)
	for rows.Next() {
		o, err := scanOrder(rows)
		if err != nil {
			return nil, 0, err
		}
		items = append(items, o)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

// ListExpiredPending 返回所有已超过 expires_at 且仍为 pending 的订单。
// 遵循 MaxOpenConns(1) 约束：完整读出内存并关闭 rows 后返回。
func (s *Store) ListExpiredPending(now time.Time, limit int) ([]*Order, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.db.Query(
		`SELECT `+orderSelectCols+` FROM orders WHERE status = ? AND expires_at <= ? ORDER BY expires_at ASC LIMIT ?`,
		StatusPending,
		now.UTC().Unix(),
		limit,
	)
	if err != nil {
		return nil, fmt.Errorf("list expired pending orders: %w", err)
	}
	defer rows.Close()

	items := make([]*Order, 0)
	for rows.Next() {
		o, err := scanOrder(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, o)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return items, nil
}

// RevenueStats 统计历史与当日（UTC+8 北京时间）已支付营收（分）及已支付订单总数。
func (s *Store) RevenueStats(now time.Time) (totalFen int64, todayFen int64, paidOrders int, err error) {
	bj := now.In(beijingLoc)
	todayStart := time.Date(bj.Year(), bj.Month(), bj.Day(), 0, 0, 0, 0, beijingLoc).UTC().Unix()
	err = s.db.QueryRow(
		`SELECT
			COALESCE(SUM(amount_fen), 0),
			COALESCE(SUM(CASE WHEN paid_at >= ? THEN amount_fen ELSE 0 END), 0),
			COUNT(*)
		 FROM orders
		 WHERE status = ?`,
		todayStart,
		StatusPaid,
	).Scan(&totalFen, &todayFen, &paidOrders)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("query revenue stats: %w", err)
	}
	return totalFen, todayFen, paidOrders, nil
}

// BeginTx 开启数据库事务。
func (s *Store) BeginTx(ctx context.Context) (*sql.Tx, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	return s.db.BeginTx(ctx, nil)
}

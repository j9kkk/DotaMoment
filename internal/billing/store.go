package billing

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	LedgerKindSignupBonus    = "signup_bonus"
	LedgerKindFreeze         = "freeze"
	LedgerKindSettle         = "settle"
	LedgerKindRefund         = "refund"
	LedgerKindTopup          = "topup"
	LedgerKindSubGrant       = "sub_grant"
	LedgerKindReferralReward = "referral_reward"
	LedgerKindPromoRedeem    = "promo_redeem"
	LedgerKindAdminAdjust    = "admin_adjust"
	LedgerKindAdminRefund    = "admin_refund"

	RefTypeJob          = "job"
	RefTypeOrder        = "order"
	RefTypeReferral     = "referral"
	RefTypePromo        = "promo"
	RefTypeSubscription = "subscription"
	RefTypeAdmin        = "admin"
	RefTypeSignup       = "signup"

	ReferralStatusBound    = "bound"
	ReferralStatusRewarded = "rewarded"

	ReferralMilestoneKey3  = "invite_3"
	ReferralMilestoneKey10 = "invite_10"
)

var (
	ErrInsufficientCredits  = errors.New("insufficient credits")
	ErrAlreadyRefunded      = errors.New("job already refunded")
	ErrAlreadySettled       = errors.New("job already settled")
	ErrFreezeNotFound       = errors.New("job freeze record not found")
	ErrSubscriptionNotFound = errors.New("active subscription not found")
	ErrSubQuotaExceeded     = errors.New("subscription monthly quota exceeded")
	ErrNegativeBalance      = errors.New("balance cannot be negative")
	ErrInvalidAmount        = errors.New("invalid credit amount")
)

// CreditAccount 表示用户积分账户快照。
type CreditAccount struct {
	UserID      string    `json:"user_id"`
	Balance     int       `json:"balance"`
	Frozen      int       `json:"frozen"`
	TotalEarned int       `json:"total_earned"`
	TotalSpent  int       `json:"total_spent"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// LedgerEntry 表示积分流水明细（见 phase2-spec §2.5.5）。
type LedgerEntry struct {
	ID           int64     `json:"id"`
	UserID       string    `json:"user_id"`
	Kind         string    `json:"kind"`
	DeltaBalance int       `json:"delta_balance"`
	DeltaFrozen  int       `json:"delta_frozen"`
	BalanceAfter int       `json:"balance_after"`
	FrozenAfter  int       `json:"frozen_after"`
	RefType      string    `json:"ref_type,omitempty"`
	RefID        string    `json:"ref_id,omitempty"`
	Note         string    `json:"note,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
}

// AdminAdjustResult 表示管理员人工调账的结果。
type AdminAdjustResult struct {
	UserID   string `json:"user_id"`
	Balance  int    `json:"balance"`
	Frozen   int    `json:"frozen"`
	LedgerID int64  `json:"ledger_id"`
}

// ReferralMilestoneProgress 描述单档邀请阶梯里程碑的解锁进度。
type ReferralMilestoneProgress struct {
	Key         string     `json:"key"`
	TargetCount int        `json:"target_count"`
	RewardKind  string     `json:"reward_kind"` // "credits" | "trial_sub"
	RewardValue int        `json:"reward_value"`
	RewardLabel string     `json:"reward_label"`
	Unlocked    bool       `json:"unlocked"`
	UnlockedAt  *time.Time `json:"unlocked_at,omitempty"`
}

// NextReferralMilestone 描述距离下一档未解锁里程碑的剩余目标。
type NextReferralMilestone struct {
	Key         string `json:"key"`
	TargetCount int    `json:"target_count"`
	Remaining   int    `json:"remaining"`
	RewardLabel string `json:"reward_label"`
}

// ReferralStatsSummary 表示邀请统计结果及阶梯里程碑进度。
type ReferralStatsSummary struct {
	InvitedCount       int                         `json:"invited_count"`
	RewardedCount      int                         `json:"rewarded_count"`
	TotalEarnedCredits int                         `json:"total_earned_credits"`
	Milestones         []ReferralMilestoneProgress `json:"milestones,omitempty"`
	NextMilestone      *NextReferralMilestone      `json:"next_milestone,omitempty"`
}

// Store 持久化积分账户、双录账本、订阅月卡与邀请返点，共享 jobs.Store 的同一个 *sql.DB。
type Store struct {
	db      *sql.DB
	pricing PricingConfig
	now     func() time.Time
}

// NewStore 在共享 SQLite *sql.DB 上初始化计费表并返回 Store。
func NewStore(db *sql.DB, pricing PricingConfig) (*Store, error) {
	if db == nil {
		return nil, errors.New("billing: db is nil")
	}
	s := &Store{
		db:      db,
		pricing: pricing,
		now:     time.Now,
	}
	if err := s.Migrate(); err != nil {
		return nil, err
	}
	return s, nil
}

// SetClock 覆盖当前时间源（单测用）。
func (s *Store) SetClock(fn func() time.Time) {
	if fn == nil {
		s.now = time.Now
		return
	}
	s.now = fn
}

// Pricing 返回当前计费配置。
func (s *Store) Pricing() PricingConfig {
	return s.pricing
}

// Migrate 执行 credit_accounts / credit_ledger / subscriptions / referrals 幂等建表与建索引。
func (s *Store) Migrate() error {
	const ddl = `
CREATE TABLE IF NOT EXISTS credit_accounts (
	user_id TEXT PRIMARY KEY,
	balance INTEGER NOT NULL DEFAULT 0 CHECK (balance >= 0),
	frozen  INTEGER NOT NULL DEFAULT 0 CHECK (frozen >= 0),
	total_earned INTEGER NOT NULL DEFAULT 0,
	total_spent  INTEGER NOT NULL DEFAULT 0,
	updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS credit_ledger (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id TEXT NOT NULL,
	kind TEXT NOT NULL,
	delta_balance INTEGER NOT NULL,
	delta_frozen  INTEGER NOT NULL,
	balance_after INTEGER NOT NULL,
	frozen_after  INTEGER NOT NULL,
	ref_type TEXT NOT NULL DEFAULT '',
	ref_id   TEXT NOT NULL DEFAULT '',
	idempotency_key TEXT NOT NULL UNIQUE,
	note TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_ledger_user_created ON credit_ledger(user_id, created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_ledger_ref ON credit_ledger(ref_type, ref_id);

CREATE TABLE IF NOT EXISTS subscriptions (
	id TEXT PRIMARY KEY,
	user_id TEXT NOT NULL,
	plan_code TEXT NOT NULL,
	status TEXT NOT NULL DEFAULT 'active',
	started_at INTEGER NOT NULL,
	expires_at INTEGER NOT NULL,
	monthly_quota INTEGER NOT NULL DEFAULT 60,
	used_quota INTEGER NOT NULL DEFAULT 0,
	quota_reset_at INTEGER NOT NULL,
	source_order_no TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_subs_user_exp ON subscriptions(user_id, expires_at DESC);

CREATE TABLE IF NOT EXISTS referrals (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	inviter_user_id TEXT NOT NULL,
	invitee_user_id TEXT NOT NULL UNIQUE,
	status TEXT NOT NULL DEFAULT 'bound',
	inviter_credits INTEGER NOT NULL DEFAULT 0,
	invitee_credits INTEGER NOT NULL DEFAULT 0,
	trigger_job_id TEXT NOT NULL DEFAULT '',
	rewarded_at INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_referrals_inviter ON referrals(inviter_user_id);

CREATE TABLE IF NOT EXISTS referral_milestones (
	inviter_user_id TEXT NOT NULL,
	milestone_key TEXT NOT NULL,
	reward_kind TEXT NOT NULL,
	reward_value INTEGER NOT NULL DEFAULT 0,
	granted_at INTEGER NOT NULL,
	PRIMARY KEY (inviter_user_id, milestone_key)
);

CREATE TABLE IF NOT EXISTS promo_codes (
	id TEXT PRIMARY KEY,
	code TEXT NOT NULL UNIQUE,
	reward_kind TEXT NOT NULL,
	credits_amount INTEGER NOT NULL DEFAULT 0,
	trial_days INTEGER NOT NULL DEFAULT 0,
	trial_quota INTEGER NOT NULL DEFAULT 0,
	max_uses INTEGER NOT NULL DEFAULT 1,
	used_count INTEGER NOT NULL DEFAULT 0,
	per_user_limit INTEGER NOT NULL DEFAULT 1,
	campaign TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'active',
	expires_at INTEGER NOT NULL DEFAULT 0,
	note TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_promo_codes_created ON promo_codes(created_at DESC);

CREATE TABLE IF NOT EXISTS promo_redemptions (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	promo_id TEXT NOT NULL,
	code TEXT NOT NULL,
	user_id TEXT NOT NULL,
	reward_kind TEXT NOT NULL,
	credits_granted INTEGER NOT NULL DEFAULT 0,
	trial_days INTEGER NOT NULL DEFAULT 0,
	trial_quota INTEGER NOT NULL DEFAULT 0,
	redeemed_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_promo_redemptions_promo_user ON promo_redemptions(promo_id, user_id);
CREATE INDEX IF NOT EXISTS idx_promo_redemptions_user ON promo_redemptions(user_id, redeemed_at DESC);
`
	if _, err := s.db.Exec(ddl); err != nil {
		return fmt.Errorf("billing migrate: %w", err)
	}
	return nil
}

func (s *Store) ensureAccountTx(tx *sql.Tx, userID string, nowUnix int64) (balance, frozen, totalEarned, totalSpent int, err error) {
	if _, err = tx.Exec(
		`INSERT OR IGNORE INTO credit_accounts (user_id, balance, frozen, total_earned, total_spent, updated_at) VALUES (?, 0, 0, 0, 0, ?)`,
		userID, nowUnix,
	); err != nil {
		return 0, 0, 0, 0, err
	}
	err = tx.QueryRow(
		`SELECT balance, frozen, total_earned, total_spent FROM credit_accounts WHERE user_id = ?`,
		userID,
	).Scan(&balance, &frozen, &totalEarned, &totalSpent)
	return balance, frozen, totalEarned, totalSpent, err
}

func ledgerKeyExistsTx(tx *sql.Tx, idemKey string) (bool, error) {
	var one int
	err := tx.QueryRow(`SELECT 1 FROM credit_ledger WHERE idempotency_key = ? LIMIT 1`, idemKey).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// GetAccount 查询用户积分账户；新用户未初始化时返回零值账户。
func (s *Store) GetAccount(userID string) (*CreditAccount, error) {
	var acc CreditAccount
	var updatedUnix int64
	err := s.db.QueryRow(
		`SELECT user_id, balance, frozen, total_earned, total_spent, updated_at FROM credit_accounts WHERE user_id = ?`,
		userID,
	).Scan(&acc.UserID, &acc.Balance, &acc.Frozen, &acc.TotalEarned, &acc.TotalSpent, &updatedUnix)
	if errors.Is(err, sql.ErrNoRows) {
		return &CreditAccount{UserID: userID}, nil
	}
	if err != nil {
		return nil, err
	}
	acc.UpdatedAt = time.Unix(updatedUnix, 0).UTC()
	return &acc, nil
}

// ListLedger 分页查询用户积分流水（按时间与 ID 倒序；严格先关闭 rows 无嵌套 SQL）。
func (s *Store) ListLedger(userID string, limit, offset int) ([]LedgerEntry, int, error) {
	if limit <= 0 {
		limit = 30
	}
	if limit > 100 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}

	var total int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM credit_ledger WHERE user_id = ?`, userID).Scan(&total); err != nil {
		return nil, 0, err
	}

	rows, err := s.db.Query(`
SELECT id, user_id, kind, delta_balance, delta_frozen, balance_after, frozen_after, ref_type, ref_id, note, created_at
FROM credit_ledger
WHERE user_id = ?
ORDER BY created_at DESC, id DESC
LIMIT ? OFFSET ?`, userID, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	items := make([]LedgerEntry, 0)
	for rows.Next() {
		var e LedgerEntry
		var createdUnix int64
		if err := rows.Scan(
			&e.ID, &e.UserID, &e.Kind, &e.DeltaBalance, &e.DeltaFrozen,
			&e.BalanceAfter, &e.FrozenAfter, &e.RefType, &e.RefID, &e.Note, &createdUnix,
		); err != nil {
			return nil, 0, err
		}
		e.CreatedAt = time.Unix(createdUnix, 0).UTC()
		items = append(items, e)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

// GrantTx 在给定事务内幂等发放正向积分（注册赠礼、充值、订阅赠分、邀请返点等）。
func (s *Store) GrantTx(tx *sql.Tx, userID string, amount int, kind, refType, refID, idemKey, note string) error {
	if tx == nil {
		return errors.New("billing: tx is nil")
	}
	if userID == "" {
		return errors.New("billing: userID is empty")
	}
	if amount <= 0 {
		return ErrInvalidAmount
	}
	if idemKey == "" {
		return errors.New("billing: idempotency_key is empty")
	}

	exists, err := ledgerKeyExistsTx(tx, idemKey)
	if err != nil {
		return err
	}
	if exists {
		return nil
	}

	nowUnix := s.now().UTC().Unix()
	balance, frozen, totalEarned, _, err := s.ensureAccountTx(tx, userID, nowUnix)
	if err != nil {
		return err
	}
	newBalance := balance + amount
	newTotalEarned := totalEarned + amount

	if _, err := tx.Exec(
		`UPDATE credit_accounts SET balance = ?, total_earned = ?, updated_at = ? WHERE user_id = ?`,
		newBalance, newTotalEarned, nowUnix, userID,
	); err != nil {
		return err
	}
	_, err = tx.Exec(`
INSERT INTO credit_ledger (
	user_id, kind, delta_balance, delta_frozen, balance_after, frozen_after,
	ref_type, ref_id, idempotency_key, note, created_at
) VALUES (?, ?, ?, 0, ?, ?, ?, ?, ?, ?, ?)`,
		userID, kind, amount, newBalance, frozen, refType, refID, idemKey, note, nowUnix,
	)
	return err
}

// Grant 独立事务包装 GrantTx。
func (s *Store) Grant(userID string, amount int, kind, refType, refID, idemKey, note string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := s.GrantTx(tx, userID, amount, kind, refType, refID, idemKey, note); err != nil {
		return err
	}
	return tx.Commit()
}

// GrantSignupBonus 幂等发放新用户注册赠礼（idempotency_key="signup_bonus:<user_id>"）。
func (s *Store) GrantSignupBonus(userID string) error {
	if s.pricing.SignupBonusCredits <= 0 {
		return nil
	}
	return s.Grant(
		userID,
		s.pricing.SignupBonusCredits,
		LedgerKindSignupBonus,
		RefTypeSignup,
		userID,
		"signup_bonus:"+userID,
		"新用户注册赠礼",
	)
}

// FreezeTx 在给定事务内原子冻结任务所需积分（幂等键 freeze:job:<jobID>），余额不足返回 ErrInsufficientCredits。
func (s *Store) FreezeTx(tx *sql.Tx, userID string, amount int, jobID string) error {
	if tx == nil {
		return errors.New("billing: tx is nil")
	}
	if userID == "" || jobID == "" {
		return errors.New("billing: userID and jobID are required")
	}
	if amount < 0 {
		return ErrInvalidAmount
	}
	if amount == 0 {
		return nil
	}

	freezeKey := "freeze:job:" + jobID
	exists, err := ledgerKeyExistsTx(tx, freezeKey)
	if err != nil {
		return err
	}
	if exists {
		return nil
	}

	nowUnix := s.now().UTC().Unix()
	balance, frozen, _, _, err := s.ensureAccountTx(tx, userID, nowUnix)
	if err != nil {
		return err
	}
	if balance < amount {
		return ErrInsufficientCredits
	}

	newBalance := balance - amount
	newFrozen := frozen + amount
	res, err := tx.Exec(
		`UPDATE credit_accounts SET balance = balance - ?, frozen = frozen + ?, updated_at = ? WHERE user_id = ? AND balance >= ?`,
		amount, amount, nowUnix, userID, amount,
	)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrInsufficientCredits
	}

	_, err = tx.Exec(`
INSERT INTO credit_ledger (
	user_id, kind, delta_balance, delta_frozen, balance_after, frozen_after,
	ref_type, ref_id, idempotency_key, note, created_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		userID, LedgerKindFreeze, -amount, amount, newBalance, newFrozen,
		RefTypeJob, jobID, freezeKey, "任务下单冻结积分", nowUnix,
	)
	return err
}

// Freeze 独立事务包装 FreezeTx。
func (s *Store) Freeze(userID string, amount int, jobID string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := s.FreezeTx(tx, userID, amount, jobID); err != nil {
		return err
	}
	return tx.Commit()
}

// SettleTx 在同一事务内核销冻结积分（幂等键 settle:job:<jobID>），并严格强制防双核销/防已退核销/防无冻核销。
func (s *Store) SettleTx(tx *sql.Tx, userID string, amount int, jobID string) error {
	if tx == nil {
		return errors.New("billing: tx is nil")
	}
	if userID == "" || jobID == "" {
		return errors.New("billing: userID and jobID are required")
	}
	if amount < 0 {
		return ErrInvalidAmount
	}

	settleKey := "settle:job:" + jobID
	refundKey := "refund:job:" + jobID
	freezeKey := "freeze:job:" + jobID

	// 1. 已核销 -> 幂等返回 nil
	if settled, err := ledgerKeyExistsTx(tx, settleKey); err != nil {
		return err
	} else if settled {
		return nil
	}
	// 2. 已退款 -> 拒绝核销
	if refunded, err := ledgerKeyExistsTx(tx, refundKey); err != nil {
		return err
	} else if refunded {
		return ErrAlreadyRefunded
	}
	// 3. 未冻结 -> 拒绝核销
	var frozenAmt int
	err := tx.QueryRow(`SELECT delta_frozen FROM credit_ledger WHERE idempotency_key = ?`, freezeKey).Scan(&frozenAmt)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrFreezeNotFound
	}
	if err != nil {
		return err
	}
	if amount == 0 {
		amount = frozenAmt
	}
	if amount <= 0 {
		return ErrInvalidAmount
	}

	nowUnix := s.now().UTC().Unix()
	balance, frozen, _, totalSpent, err := s.ensureAccountTx(tx, userID, nowUnix)
	if err != nil {
		return err
	}
	if frozen < amount {
		return fmt.Errorf("billing: frozen balance %d < settle amount %d for job %s", frozen, amount, jobID)
	}
	newFrozen := frozen - amount
	newTotalSpent := totalSpent + amount

	res, err := tx.Exec(
		`UPDATE credit_accounts SET frozen = frozen - ?, total_spent = total_spent + ?, updated_at = ? WHERE user_id = ? AND frozen >= ?`,
		amount, amount, nowUnix, userID, amount,
	)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return fmt.Errorf("billing: concurrent frozen underflow on settle for job %s", jobID)
	}
	_ = newTotalSpent

	_, err = tx.Exec(`
INSERT INTO credit_ledger (
	user_id, kind, delta_balance, delta_frozen, balance_after, frozen_after,
	ref_type, ref_id, idempotency_key, note, created_at
) VALUES (?, ?, 0, ?, ?, ?, ?, ?, ?, ?, ?)`,
		userID, LedgerKindSettle, -amount, balance, newFrozen,
		RefTypeJob, jobID, settleKey, "任务完成核销积分", nowUnix,
	)
	return err
}

// Settle 独立事务包装 SettleTx。
func (s *Store) Settle(userID string, amount int, jobID string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := s.SettleTx(tx, userID, amount, jobID); err != nil {
		return err
	}
	return tx.Commit()
}

// RefundTx 在同一事务内退还冻结积分（幂等键 refund:job:<jobID>），并严格强制防双退/防已核销退还/防无冻退还。
func (s *Store) RefundTx(tx *sql.Tx, userID string, amount int, jobID string) error {
	if tx == nil {
		return errors.New("billing: tx is nil")
	}
	if userID == "" || jobID == "" {
		return errors.New("billing: userID and jobID are required")
	}
	if amount < 0 {
		return ErrInvalidAmount
	}

	refundKey := "refund:job:" + jobID
	settleKey := "settle:job:" + jobID
	freezeKey := "freeze:job:" + jobID

	// 1. 已退款 -> 幂等返回 nil
	if refunded, err := ledgerKeyExistsTx(tx, refundKey); err != nil {
		return err
	} else if refunded {
		return nil
	}
	// 2. 已核销 -> 拒绝退款
	if settled, err := ledgerKeyExistsTx(tx, settleKey); err != nil {
		return err
	} else if settled {
		return ErrAlreadySettled
	}
	// 3. 未冻结 -> 拒绝退款
	var frozenAmt int
	err := tx.QueryRow(`SELECT delta_frozen FROM credit_ledger WHERE idempotency_key = ?`, freezeKey).Scan(&frozenAmt)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrFreezeNotFound
	}
	if err != nil {
		return err
	}
	if amount == 0 {
		amount = frozenAmt
	}
	if amount <= 0 {
		return ErrInvalidAmount
	}

	nowUnix := s.now().UTC().Unix()
	balance, frozen, _, _, err := s.ensureAccountTx(tx, userID, nowUnix)
	if err != nil {
		return err
	}
	if frozen < amount {
		return fmt.Errorf("billing: frozen balance %d < refund amount %d for job %s", frozen, amount, jobID)
	}
	newBalance := balance + amount
	newFrozen := frozen - amount

	res, err := tx.Exec(
		`UPDATE credit_accounts SET balance = balance + ?, frozen = frozen - ?, updated_at = ? WHERE user_id = ? AND frozen >= ?`,
		amount, amount, nowUnix, userID, amount,
	)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return fmt.Errorf("billing: concurrent frozen underflow on refund for job %s", jobID)
	}

	_, err = tx.Exec(`
INSERT INTO credit_ledger (
	user_id, kind, delta_balance, delta_frozen, balance_after, frozen_after,
	ref_type, ref_id, idempotency_key, note, created_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		userID, LedgerKindRefund, amount, -amount, newBalance, newFrozen,
		RefTypeJob, jobID, refundKey, "任务失败/取消退还冻结积分", nowUnix,
	)
	return err
}

// Refund 独立事务包装 RefundTx。
func (s *Store) Refund(userID string, amount int, jobID string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := s.RefundTx(tx, userID, amount, jobID); err != nil {
		return err
	}
	return tx.Commit()
}

// GetActiveSubscription 查询用户当前有效订阅，并按当前时间推导 30 天滚动配额周期视图。
func (s *Store) GetActiveSubscription(userID string) (*Subscription, error) {
	now := s.now().UTC()
	var sub Subscription
	var startedUnix, expiresUnix, resetUnix int64
	err := s.db.QueryRow(`
SELECT id, user_id, plan_code, status, started_at, expires_at, monthly_quota, used_quota, quota_reset_at, source_order_no
FROM subscriptions
WHERE user_id = ? AND status = ? AND expires_at > ?
ORDER BY expires_at DESC
LIMIT 1`, userID, SubStatusActive, now.Unix()).Scan(
		&sub.ID, &sub.UserID, &sub.PlanCode, &sub.Status,
		&startedUnix, &expiresUnix, &sub.MonthlyQuota, &sub.UsedQuota, &resetUnix, &sub.SourceOrderNo,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	sub.StartedAt = time.Unix(startedUnix, 0).UTC()
	sub.ExpiresAt = time.Unix(expiresUnix, 0).UTC()
	sub.QuotaResetAt = time.Unix(resetUnix, 0).UTC()
	return sub.EffectiveAt(now), nil
}

// ConsumeSubQuotaTx 在同一事务内扣减 1 次订阅月度配额；若已跨过 quota_reset_at 则先原子重置周期并推进 30 天。
func (s *Store) ConsumeSubQuotaTx(tx *sql.Tx, subID string) error {
	if tx == nil {
		return errors.New("billing: tx is nil")
	}
	if subID == "" {
		return ErrSubscriptionNotFound
	}
	now := s.now().UTC()

	var (
		status       string
		expiresUnix  int64
		monthlyQuota int
		usedQuota    int
		resetUnix    int64
	)
	err := tx.QueryRow(`
SELECT status, expires_at, monthly_quota, used_quota, quota_reset_at
FROM subscriptions
WHERE id = ?`, subID).Scan(&status, &expiresUnix, &monthlyQuota, &usedQuota, &resetUnix)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrSubscriptionNotFound
	}
	if err != nil {
		return err
	}
	expiresAt := time.Unix(expiresUnix, 0).UTC()
	if status != SubStatusActive || !now.Before(expiresAt) {
		return ErrSubscriptionNotFound
	}

	resetAt := time.Unix(resetUnix, 0).UTC()
	if !now.Before(resetAt) {
		usedQuota = 0
		resetAt = advanceQuotaResetAt(resetAt, now, expiresAt)
	}
	if usedQuota >= monthlyQuota {
		return ErrSubQuotaExceeded
	}
	usedQuota++

	_, err = tx.Exec(
		`UPDATE subscriptions SET used_quota = ?, quota_reset_at = ?, updated_at = ? WHERE id = ?`,
		usedQuota, resetAt.Unix(), now.Unix(), subID,
	)
	return err
}

// RefundSubQuotaTx 在同一事务内回退用户当前有效订阅的 1 次已用配额（最低为 0）。
func (s *Store) RefundSubQuotaTx(tx *sql.Tx, userID string) error {
	if tx == nil {
		return errors.New("billing: tx is nil")
	}
	if userID == "" {
		return nil
	}
	nowUnix := s.now().UTC().Unix()
	var subID string
	err := tx.QueryRow(`
SELECT id FROM subscriptions
WHERE user_id = ? AND status = ? AND expires_at > ?
ORDER BY expires_at DESC
LIMIT 1`, userID, SubStatusActive, nowUnix).Scan(&subID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = tx.Exec(
		`UPDATE subscriptions SET used_quota = MAX(0, used_quota - 1), updated_at = ? WHERE id = ?`,
		nowUnix, subID,
	)
	return err
}

// ActivateSubscriptionTx 在同一事务内新购或续期订阅（时长叠加），并按 order:sub_bonus:<orderNo> 幂等发放附赠积分。
func (s *Store) ActivateSubscriptionTx(
	tx *sql.Tx,
	userID, planCode string,
	durationDays, monthlyQuota, bonusCredits int,
	orderNo string,
) (*Subscription, error) {
	if tx == nil {
		return nil, errors.New("billing: tx is nil")
	}
	if userID == "" || planCode == "" || durationDays <= 0 {
		return nil, errors.New("billing: invalid subscription activation arguments")
	}
	if monthlyQuota <= 0 {
		monthlyQuota = 60
	}
	now := s.now().UTC()
	nowUnix := now.Unix()
	addDur := time.Duration(durationDays) * 24 * time.Hour

	var (
		sub         Subscription
		startedUnix int64
		expiresUnix int64
		resetUnix   int64
	)
	err := tx.QueryRow(`
SELECT id, user_id, plan_code, status, started_at, expires_at, monthly_quota, used_quota, quota_reset_at, source_order_no
FROM subscriptions
WHERE user_id = ? AND status = ? AND expires_at > ?
ORDER BY expires_at DESC
LIMIT 1`, userID, SubStatusActive, nowUnix).Scan(
		&sub.ID, &sub.UserID, &sub.PlanCode, &sub.Status,
		&startedUnix, &expiresUnix, &sub.MonthlyQuota, &sub.UsedQuota, &resetUnix, &sub.SourceOrderNo,
	)

	if err == nil {
		sub.StartedAt = time.Unix(startedUnix, 0).UTC()
		sub.ExpiresAt = time.Unix(expiresUnix, 0).UTC()
		sub.QuotaResetAt = time.Unix(resetUnix, 0).UTC()

		// 同一订单重复激活幂等保护
		if orderNo != "" && sub.SourceOrderNo == orderNo {
			if bonusCredits > 0 {
				if gerr := s.GrantTx(tx, userID, bonusCredits, LedgerKindSubGrant, RefTypeOrder, orderNo, "order:sub_bonus:"+orderNo, "订阅附赠积分"); gerr != nil {
					return nil, gerr
				}
			}
			return sub.EffectiveAt(now), nil
		}

		// 续期：在当前到期时间基础上叠加时长
		newExpiresAt := sub.ExpiresAt.Add(addDur)
		usedQuota := sub.UsedQuota
		resetAt := sub.QuotaResetAt
		if !now.Before(resetAt) {
			usedQuota = 0
			resetAt = advanceQuotaResetAt(resetAt, now, newExpiresAt)
		}
		if monthlyQuota > sub.MonthlyQuota {
			sub.MonthlyQuota = monthlyQuota
		}
		sub.PlanCode = planCode
		sub.ExpiresAt = newExpiresAt
		sub.UsedQuota = usedQuota
		sub.QuotaResetAt = resetAt
		sub.SourceOrderNo = orderNo

		if _, err := tx.Exec(`
UPDATE subscriptions
SET plan_code = ?, expires_at = ?, monthly_quota = ?, used_quota = ?, quota_reset_at = ?, source_order_no = ?, updated_at = ?
WHERE id = ?`,
			sub.PlanCode, sub.ExpiresAt.Unix(), sub.MonthlyQuota, sub.UsedQuota, sub.QuotaResetAt.Unix(), sub.SourceOrderNo, nowUnix, sub.ID,
		); err != nil {
			return nil, err
		}
	} else if errors.Is(err, sql.ErrNoRows) {
		subID, idErr := newSubID()
		if idErr != nil {
			return nil, idErr
		}
		expiresAt := now.Add(addDur)
		resetAt := now.Add(subRollingCycle)
		if resetAt.After(expiresAt) {
			resetAt = expiresAt
		}
		sub = Subscription{
			ID:            subID,
			UserID:        userID,
			PlanCode:      planCode,
			Status:        SubStatusActive,
			StartedAt:     now,
			ExpiresAt:     expiresAt,
			MonthlyQuota:  monthlyQuota,
			UsedQuota:     0,
			QuotaResetAt:  resetAt,
			SourceOrderNo: orderNo,
		}
		if _, err := tx.Exec(`
INSERT INTO subscriptions (
	id, user_id, plan_code, status, started_at, expires_at,
	monthly_quota, used_quota, quota_reset_at, source_order_no, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?, ?)`,
			sub.ID, sub.UserID, sub.PlanCode, sub.Status, sub.StartedAt.Unix(), sub.ExpiresAt.Unix(),
			sub.MonthlyQuota, sub.QuotaResetAt.Unix(), sub.SourceOrderNo, nowUnix, nowUnix,
		); err != nil {
			return nil, err
		}
	} else {
		return nil, err
	}

	if bonusCredits > 0 {
		idemKey := "order:sub_bonus:" + orderNo
		refID := orderNo
		if orderNo == "" {
			idemKey = "sub_bonus:" + sub.ID
			refID = sub.ID
		}
		if err := s.GrantTx(tx, userID, bonusCredits, LedgerKindSubGrant, RefTypeOrder, refID, idemKey, "订阅附赠积分"); err != nil {
			return nil, err
		}
	}
	return sub.EffectiveAt(now), nil
}

// GrantTrialSubscriptionTx 在同一事务内发放或顺延创作者体验会员（用于福利码与邀请里程碑）。
// 若用户已持有有效订阅，则在其到期时间基础上叠加 trialDays 并将月度配额增加 trialQuota（不降级原有月卡/季卡 plan_code）。
func (s *Store) GrantTrialSubscriptionTx(tx *sql.Tx, userID string, trialDays, trialQuota int, sourceRef string) (*Subscription, error) {
	if tx == nil {
		return nil, errors.New("billing: tx is nil")
	}
	uid := strings.TrimSpace(userID)
	if uid == "" || trialDays <= 0 || trialQuota <= 0 {
		return nil, errors.New("billing: invalid trial subscription arguments")
	}
	now := s.now().UTC()
	nowUnix := now.Unix()
	addDur := time.Duration(trialDays) * 24 * time.Hour

	var (
		sub         Subscription
		startedUnix int64
		expiresUnix int64
		resetUnix   int64
	)
	err := tx.QueryRow(`
SELECT id, user_id, plan_code, status, started_at, expires_at, monthly_quota, used_quota, quota_reset_at, source_order_no
FROM subscriptions
WHERE user_id = ? AND status = ? AND expires_at > ?
ORDER BY expires_at DESC
LIMIT 1`, uid, SubStatusActive, nowUnix).Scan(
		&sub.ID, &sub.UserID, &sub.PlanCode, &sub.Status,
		&startedUnix, &expiresUnix, &sub.MonthlyQuota, &sub.UsedQuota, &resetUnix, &sub.SourceOrderNo,
	)

	if err == nil {
		sub.StartedAt = time.Unix(startedUnix, 0).UTC()
		sub.ExpiresAt = time.Unix(expiresUnix, 0).UTC()
		sub.QuotaResetAt = time.Unix(resetUnix, 0).UTC()

		newExpiresAt := sub.ExpiresAt.Add(addDur)
		usedQuota := sub.UsedQuota
		resetAt := sub.QuotaResetAt
		if !now.Before(resetAt) {
			usedQuota = 0
			resetAt = advanceQuotaResetAt(resetAt, now, newExpiresAt)
		}
		sub.ExpiresAt = newExpiresAt
		sub.MonthlyQuota += trialQuota
		sub.UsedQuota = usedQuota
		sub.QuotaResetAt = resetAt
		if strings.TrimSpace(sourceRef) != "" {
			sub.SourceOrderNo = strings.TrimSpace(sourceRef)
		}

		if _, err := tx.Exec(`
UPDATE subscriptions
SET expires_at = ?, monthly_quota = ?, used_quota = ?, quota_reset_at = ?, source_order_no = ?, updated_at = ?
WHERE id = ?`,
			sub.ExpiresAt.Unix(), sub.MonthlyQuota, sub.UsedQuota, sub.QuotaResetAt.Unix(), sub.SourceOrderNo, nowUnix, sub.ID,
		); err != nil {
			return nil, err
		}
		return sub.EffectiveAt(now), nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}

	subID, idErr := newSubID()
	if idErr != nil {
		return nil, idErr
	}
	expiresAt := now.Add(addDur)
	resetAt := now.Add(subRollingCycle)
	if resetAt.After(expiresAt) {
		resetAt = expiresAt
	}
	sub = Subscription{
		ID:            subID,
		UserID:        uid,
		PlanCode:      PlanCodeCreatorTrial,
		Status:        SubStatusActive,
		StartedAt:     now,
		ExpiresAt:     expiresAt,
		MonthlyQuota:  trialQuota,
		UsedQuota:     0,
		QuotaResetAt:  resetAt,
		SourceOrderNo: strings.TrimSpace(sourceRef),
	}
	if _, err := tx.Exec(`
INSERT INTO subscriptions (
	id, user_id, plan_code, status, started_at, expires_at,
	monthly_quota, used_quota, quota_reset_at, source_order_no, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?, ?)`,
		sub.ID, sub.UserID, sub.PlanCode, sub.Status, sub.StartedAt.Unix(), sub.ExpiresAt.Unix(),
		sub.MonthlyQuota, sub.QuotaResetAt.Unix(), sub.SourceOrderNo, nowUnix, nowUnix,
	); err != nil {
		return nil, err
	}
	return sub.EffectiveAt(now), nil
}

// BindReferralTx 在事务内记录邀请绑定关系（invitee_user_id 全局唯一，重复调用幂等忽略）。
func (s *Store) BindReferralTx(tx *sql.Tx, inviterUserID, inviteeUserID string) error {
	if tx == nil {
		return errors.New("billing: tx is nil")
	}
	if inviterUserID == "" || inviteeUserID == "" || inviterUserID == inviteeUserID {
		return errors.New("billing: invalid referral binding")
	}
	_, err := tx.Exec(`
INSERT OR IGNORE INTO referrals (
	inviter_user_id, invitee_user_id, status, inviter_credits, invitee_credits, trigger_job_id, rewarded_at, created_at
) VALUES (?, ?, ?, 0, 0, '', 0, ?)`,
		inviterUserID, inviteeUserID, ReferralStatusBound, s.now().UTC().Unix(),
	)
	return err
}

// BindReferral 独立事务包装 BindReferralTx。
func (s *Store) BindReferral(inviterUserID, inviteeUserID string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := s.BindReferralTx(tx, inviterUserID, inviteeUserID); err != nil {
		return err
	}
	return tx.Commit()
}

// TriggerReferralRewardTx 在被邀请人首个成功任务（done）结算的同一事务内向双方发放一次返点。
// 返回 rewarded=true 表示本次首次触发了返点，后续任务一律幂等返回 rewarded=false, nil。
func (s *Store) TriggerReferralRewardTx(tx *sql.Tx, inviteeUserID, jobID string) (bool, error) {
	if tx == nil {
		return false, errors.New("billing: tx is nil")
	}
	if inviteeUserID == "" || strings.HasPrefix(inviteeUserID, "guest:") {
		return false, nil
	}

	var (
		inviterUserID string
		status        string
	)
	err := tx.QueryRow(
		`SELECT inviter_user_id, status FROM referrals WHERE invitee_user_id = ?`,
		inviteeUserID,
	).Scan(&inviterUserID, &status)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if status == ReferralStatusRewarded {
		return false, nil
	}

	nowUnix := s.now().UTC().Unix()
	inviterCredits := s.pricing.ReferralInviterCredits
	inviteeCredits := s.pricing.ReferralInviteeCredits

	res, err := tx.Exec(`
UPDATE referrals
SET status = ?, inviter_credits = ?, invitee_credits = ?, trigger_job_id = ?, rewarded_at = ?
WHERE invitee_user_id = ? AND status = ?`,
		ReferralStatusRewarded, inviterCredits, inviteeCredits, jobID, nowUnix, inviteeUserID, ReferralStatusBound,
	)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if n == 0 {
		return false, nil
	}

	if inviterCredits > 0 {
		if err := s.GrantTx(
			tx,
			inviterUserID,
			inviterCredits,
			LedgerKindReferralReward,
			RefTypeReferral,
			inviteeUserID,
			"referral:inviter:"+inviteeUserID,
			"邀请好友首次成片奖励",
		); err != nil {
			return false, err
		}
	}
	if inviteeCredits > 0 {
		if err := s.GrantTx(
			tx,
			inviteeUserID,
			inviteeCredits,
			LedgerKindReferralReward,
			RefTypeReferral,
			inviteeUserID,
			"referral:invitee:"+inviteeUserID,
			"受邀首次成片奖励",
		); err != nil {
			return false, err
		}
	}

	var rewardedCount int
	if err := tx.QueryRow(
		`SELECT COUNT(*) FROM referrals WHERE inviter_user_id = ? AND status = ?`,
		inviterUserID, ReferralStatusRewarded,
	).Scan(&rewardedCount); err != nil {
		return false, err
	}
	if err := s.grantReferralMilestonesTx(tx, inviterUserID, rewardedCount, nowUnix); err != nil {
		return false, err
	}
	return true, nil
}

type referralMilestoneSpec struct {
	key         string
	targetCount int
	rewardKind  string
	rewardValue int
	trialQuota  int
	rewardLabel string
}

func (s *Store) referralMilestoneSpecs() []referralMilestoneSpec {
	m3Credits := s.pricing.ReferralMilestone3Credits
	if m3Credits <= 0 {
		m3Credits = defaultReferralMilestone3Credits
	}
	m10Days := s.pricing.ReferralMilestone10TrialDays
	if m10Days <= 0 {
		m10Days = defaultReferralMilestone10TrialDays
	}
	m10Quota := s.pricing.ReferralMilestone10TrialQuota
	if m10Quota <= 0 {
		m10Quota = defaultReferralMilestone10TrialQuota
	}
	return []referralMilestoneSpec{
		{
			key:         ReferralMilestoneKey3,
			targetCount: 3,
			rewardKind:  PromoRewardCredits,
			rewardValue: m3Credits,
			rewardLabel: fmt.Sprintf("+%d 积分", m3Credits),
		},
		{
			key:         ReferralMilestoneKey10,
			targetCount: 10,
			rewardKind:  PromoRewardTrialSub,
			rewardValue: m10Days,
			trialQuota:  m10Quota,
			rewardLabel: fmt.Sprintf("%d 天创作者体验卡（%d 次额度）", m10Days, m10Quota),
		},
	}
}

func (s *Store) grantReferralMilestonesTx(tx *sql.Tx, inviterUserID string, rewardedCount int, nowUnix int64) error {
	for _, spec := range s.referralMilestoneSpecs() {
		if rewardedCount < spec.targetCount {
			continue
		}
		res, err := tx.Exec(`
INSERT OR IGNORE INTO referral_milestones (
	inviter_user_id, milestone_key, reward_kind, reward_value, granted_at
) VALUES (?, ?, ?, ?, ?)`,
			inviterUserID, spec.key, spec.rewardKind, spec.rewardValue, nowUnix,
		)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			continue
		}

		idemKey := fmt.Sprintf("referral:milestone:%s:%s", spec.key, inviterUserID)
		switch spec.rewardKind {
		case PromoRewardCredits:
			if spec.rewardValue > 0 {
				if err := s.GrantTx(
					tx,
					inviterUserID,
					spec.rewardValue,
					LedgerKindReferralReward,
					RefTypeReferral,
					"milestone:"+spec.key,
					idemKey,
					fmt.Sprintf("邀请达 %d 人里程碑奖励", spec.targetCount),
				); err != nil {
					return err
				}
			}
		case PromoRewardTrialSub:
			if spec.rewardValue > 0 && spec.trialQuota > 0 {
				if _, err := s.GrantTrialSubscriptionTx(tx, inviterUserID, spec.rewardValue, spec.trialQuota, idemKey); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// GetReferralStats 查询邀请人的累计邀请人数、已成片发奖人数、累计获得积分及里程碑进度。
func (s *Store) GetReferralStats(inviterUserID string) (*ReferralStatsSummary, error) {
	var st ReferralStatsSummary
	err := s.db.QueryRow(`
SELECT
	COUNT(*),
	COALESCE(SUM(CASE WHEN status = 'rewarded' THEN 1 ELSE 0 END), 0),
	COALESCE(SUM(CASE WHEN status = 'rewarded' THEN inviter_credits ELSE 0 END), 0)
FROM referrals
WHERE inviter_user_id = ?`, inviterUserID).Scan(&st.InvitedCount, &st.RewardedCount, &st.TotalEarnedCredits)
	if err != nil {
		return nil, err
	}

	unlockedMap := make(map[string]time.Time)
	var milestoneCredits int
	rows, err := s.db.Query(`
SELECT milestone_key, reward_kind, reward_value, granted_at
FROM referral_milestones
WHERE inviter_user_id = ?`, inviterUserID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var (
			key       string
			kind      string
			val       int
			grantedAt int64
		)
		if serr := rows.Scan(&key, &kind, &val, &grantedAt); serr != nil {
			_ = rows.Close()
			return nil, serr
		}
		unlockedMap[key] = time.Unix(grantedAt, 0).UTC()
		if kind == PromoRewardCredits && val > 0 {
			milestoneCredits += val
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}

	st.TotalEarnedCredits += milestoneCredits

	specs := s.referralMilestoneSpecs()
	milestones := make([]ReferralMilestoneProgress, 0, len(specs))
	var next *NextReferralMilestone
	for _, spec := range specs {
		item := ReferralMilestoneProgress{
			Key:         spec.key,
			TargetCount: spec.targetCount,
			RewardKind:  spec.rewardKind,
			RewardValue: spec.rewardValue,
			RewardLabel: spec.rewardLabel,
		}
		if t, ok := unlockedMap[spec.key]; ok {
			item.Unlocked = true
			tCopy := t
			item.UnlockedAt = &tCopy
		} else if next == nil {
			rem := spec.targetCount - st.RewardedCount
			if rem < 0 {
				rem = 0
			}
			next = &NextReferralMilestone{
				Key:         spec.key,
				TargetCount: spec.targetCount,
				Remaining:   rem,
				RewardLabel: spec.rewardLabel,
			}
		}
		milestones = append(milestones, item)
	}
	st.Milestones = milestones
	st.NextMilestone = next
	return &st, nil
}

// AdminAdjust 管理员人工调账（支持正负积分与 idempotency_key 重放幂等；余额不可调为负数）。
func (s *Store) AdminAdjust(userID string, delta int, reason, idemKey, operatorID string) (*AdminAdjustResult, error) {
	if strings.TrimSpace(userID) == "" {
		return nil, errors.New("billing: userID is empty")
	}
	if delta == 0 {
		return nil, ErrInvalidAmount
	}

	rawKey := strings.TrimSpace(idemKey)
	if rawKey == "" {
		b := make([]byte, 16)
		if _, err := rand.Read(b); err != nil {
			return nil, err
		}
		rawKey = hex.EncodeToString(b)
	}
	fullKey := rawKey
	if !strings.HasPrefix(fullKey, "admin_adj:") {
		fullKey = "admin_adj:" + fullKey
	}

	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	// 同幂等键重放：直接返回原流水结果
	var existingLedgerID int64
	var existingBal, existingFrozen int
	err = tx.QueryRow(
		`SELECT id, balance_after, frozen_after FROM credit_ledger WHERE idempotency_key = ?`,
		fullKey,
	).Scan(&existingLedgerID, &existingBal, &existingFrozen)
	if err == nil {
		return &AdminAdjustResult{
			UserID:   userID,
			Balance:  existingBal,
			Frozen:   existingFrozen,
			LedgerID: existingLedgerID,
		}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}

	nowUnix := s.now().UTC().Unix()
	balance, frozen, totalEarned, _, err := s.ensureAccountTx(tx, userID, nowUnix)
	if err != nil {
		return nil, err
	}
	newBalance := balance + delta
	if newBalance < 0 {
		return nil, ErrNegativeBalance
	}
	if delta > 0 {
		totalEarned += delta
	}

	if _, err := tx.Exec(
		`UPDATE credit_accounts SET balance = ?, total_earned = ?, updated_at = ? WHERE user_id = ?`,
		newBalance, totalEarned, nowUnix, userID,
	); err != nil {
		return nil, err
	}

	note := strings.TrimSpace(reason)
	if op := strings.TrimSpace(operatorID); op != "" {
		if note != "" {
			note = note + " (by " + op + ")"
		} else {
			note = "admin adjust by " + op
		}
	}

	res, err := tx.Exec(`
INSERT INTO credit_ledger (
	user_id, kind, delta_balance, delta_frozen, balance_after, frozen_after,
	ref_type, ref_id, idempotency_key, note, created_at
) VALUES (?, ?, ?, 0, ?, ?, ?, ?, ?, ?, ?)`,
		userID, LedgerKindAdminAdjust, delta, newBalance, frozen,
		RefTypeAdmin, operatorID, fullKey, note, nowUnix,
	)
	if err != nil {
		return nil, err
	}
	ledgerID, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &AdminAdjustResult{
		UserID:   userID,
		Balance:  newBalance,
		Frozen:   frozen,
		LedgerID: ledgerID,
	}, nil
}

// CountActiveSubscriptions 返回当前处于有效期内的订阅总数（供管理后台概览使用）。
func (s *Store) CountActiveSubscriptions(now time.Time) (int, error) {
	if now.IsZero() {
		now = s.now()
	}
	var count int
	err := s.db.QueryRow(
		`SELECT COUNT(*) FROM subscriptions WHERE status = ? AND expires_at > ?`,
		SubStatusActive, now.UTC().Unix(),
	).Scan(&count)
	return count, err
}

// ClawbackCreditsTx 在管理员订单退款事务内安全扣回用户可用积分 min(balance, maxAmount)，
// 写入 kind="admin_refund" 负向流水（幂等键 order:admin_refund:<orderNo>），严禁产生负余额。
func (s *Store) ClawbackCreditsTx(tx *sql.Tx, userID string, maxAmount int, orderNo, operatorID, reason string) (int, error) {
	if tx == nil {
		return 0, errors.New("billing: tx is nil")
	}
	uid := strings.TrimSpace(userID)
	if uid == "" {
		return 0, errors.New("billing: userID is empty")
	}
	if maxAmount <= 0 {
		return 0, nil
	}
	ordNo := strings.TrimSpace(orderNo)
	if ordNo == "" {
		return 0, errors.New("billing: orderNo is empty")
	}

	idemKey := "order:admin_refund:" + ordNo
	var existingDelta int
	err := tx.QueryRow(`SELECT delta_balance FROM credit_ledger WHERE idempotency_key = ? LIMIT 1`, idemKey).Scan(&existingDelta)
	if err == nil {
		if existingDelta < 0 {
			return -existingDelta, nil
		}
		return 0, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}

	nowUnix := s.now().UTC().Unix()
	balance, frozen, _, _, err := s.ensureAccountTx(tx, uid, nowUnix)
	if err != nil {
		return 0, err
	}
	clawback := balance
	if maxAmount < clawback {
		clawback = maxAmount
	}
	if clawback <= 0 {
		return 0, nil
	}

	newBalance := balance - clawback
	res, err := tx.Exec(
		`UPDATE credit_accounts SET balance = balance - ?, updated_at = ? WHERE user_id = ? AND balance >= ?`,
		clawback, nowUnix, uid, clawback,
	)
	if err != nil {
		return 0, err
	}
	if n, err := res.RowsAffected(); err != nil {
		return 0, err
	} else if n == 0 {
		return 0, fmt.Errorf("billing: concurrent balance underflow on admin refund for order %s", ordNo)
	}

	note := "管理员订单退款扣回积分"
	if r := strings.TrimSpace(reason); r != "" {
		note += "：" + r
	}
	if op := strings.TrimSpace(operatorID); op != "" {
		note += " (by " + op + ")"
	}
	if _, err := tx.Exec(`
INSERT INTO credit_ledger (
	user_id, kind, delta_balance, delta_frozen, balance_after, frozen_after,
	ref_type, ref_id, idempotency_key, note, created_at
) VALUES (?, ?, ?, 0, ?, ?, ?, ?, ?, ?, ?)`,
		uid, LedgerKindAdminRefund, -clawback, newBalance, frozen,
		RefTypeOrder, ordNo, idemKey, note, nowUnix,
	); err != nil {
		return 0, err
	}
	return clawback, nil
}

// RevokeSubscriptionForOrderTx 在管理员订单退款事务内缩减用户当前有效订阅时长；
// 若缩减后已无剩余有效期（或 durationDays <= 0），则将当前有效订阅状态置为 cancelled。
// 返回 true 表示成功缩减或取消了有效订阅。
func (s *Store) RevokeSubscriptionForOrderTx(tx *sql.Tx, userID string, durationDays int, orderNo string) (bool, error) {
	if tx == nil {
		return false, errors.New("billing: tx is nil")
	}
	uid := strings.TrimSpace(userID)
	if uid == "" {
		return false, errors.New("billing: userID is empty")
	}

	now := s.now().UTC()
	nowUnix := now.Unix()

	var (
		subID       string
		expiresUnix int64
		resetUnix   int64
	)
	err := tx.QueryRow(`
SELECT id, expires_at, quota_reset_at
FROM subscriptions
WHERE user_id = ? AND status = ? AND expires_at > ?
ORDER BY expires_at DESC
LIMIT 1`, uid, SubStatusActive, nowUnix).Scan(&subID, &expiresUnix, &resetUnix)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}

	expiresAt := time.Unix(expiresUnix, 0).UTC()
	newExpiresAt := expiresAt
	if durationDays > 0 {
		newExpiresAt = expiresAt.Add(-time.Duration(durationDays) * 24 * time.Hour)
	}

	if durationDays <= 0 || !newExpiresAt.After(now) {
		if _, err := tx.Exec(`
UPDATE subscriptions
SET status = ?, expires_at = ?, updated_at = ?
WHERE id = ?`,
			SubStatusCancelled, nowUnix, nowUnix, subID,
		); err != nil {
			return false, err
		}
		return true, nil
	}

	newResetUnix := resetUnix
	if newResetUnix > newExpiresAt.Unix() {
		newResetUnix = newExpiresAt.Unix()
	}
	if _, err := tx.Exec(`
UPDATE subscriptions
SET expires_at = ?, quota_reset_at = ?, updated_at = ?
WHERE id = ?`,
		newExpiresAt.Unix(), newResetUnix, nowUnix, subID,
	); err != nil {
		return false, err
	}
	return true, nil
}

func newSubID() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate subscription id: %w", err)
	}
	return "sub_" + hex.EncodeToString(b), nil
}

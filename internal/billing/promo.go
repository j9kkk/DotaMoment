package billing

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"strings"
	"time"
)

const (
	PromoRewardCredits  = "credits"
	PromoRewardTrialSub = "trial_sub"

	PromoStatusActive   = "active"
	PromoStatusDisabled = "disabled"

	MaxPromoBatchCount = 50
)

var (
	ErrPromoNotFound        = errors.New("promo code not found")
	ErrPromoDisabled        = errors.New("promo code is disabled")
	ErrPromoExpired         = errors.New("promo code is expired")
	ErrPromoExhausted       = errors.New("promo code usage limit reached")
	ErrPromoAlreadyRedeemed = errors.New("promo code already redeemed by user")
	ErrPromoCodeConflict    = errors.New("promo code already exists")
	ErrPromoInvalid         = errors.New("invalid promo code parameters")
)

var promoCodeRe = regexp.MustCompile(`^[A-Z0-9][A-Z0-9_-]{2,31}$`)

const promoAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"

// PromoCode 表示一条福利兑换码配置记录。
type PromoCode struct {
	ID            string     `json:"id"`
	Code          string     `json:"code"`
	RewardKind    string     `json:"reward_kind"`
	CreditsAmount int        `json:"credits_amount"`
	TrialDays     int        `json:"trial_days"`
	TrialQuota    int        `json:"trial_quota"`
	MaxUses       int        `json:"max_uses"`
	UsedCount     int        `json:"used_count"`
	PerUserLimit  int        `json:"per_user_limit"`
	Campaign      string     `json:"campaign,omitempty"`
	Status        string     `json:"status"`
	ExpiresAt     *time.Time `json:"expires_at,omitempty"`
	Note          string     `json:"note,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

// CreatePromoInput 描述管理员单个或批量创建福利码的输入参数。
type CreatePromoInput struct {
	Code          string
	Prefix        string
	Count         int
	RewardKind    string
	CreditsAmount int
	TrialDays     int
	TrialQuota    int
	MaxUses       int
	PerUserLimit  int
	Campaign      string
	ExpiresAt     *time.Time
	Note          string
}

// PromoRedeemResult 表示 POST /api/promo/redeem 的成功响应体。
type PromoRedeemResult struct {
	OK             bool          `json:"ok"`
	Code           string        `json:"code"`
	RewardKind     string        `json:"reward_kind"`
	CreditsGranted int           `json:"credits_granted"`
	TrialDays      int           `json:"trial_days"`
	TrialQuota     int           `json:"trial_quota"`
	Balance        int           `json:"balance"`
	Subscription   *Subscription `json:"subscription,omitempty"`
	Message        string        `json:"message"`
}

// NormalizePromoCode 将福利码去除首尾空白并转为大写。
func NormalizePromoCode(raw string) string {
	return strings.ToUpper(strings.TrimSpace(raw))
}

// CreatePromoCodes 单个或批量（1..50）创建福利码。
func (s *Store) CreatePromoCodes(in CreatePromoInput) ([]PromoCode, error) {
	rewardKind := strings.ToLower(strings.TrimSpace(in.RewardKind))
	switch rewardKind {
	case PromoRewardCredits:
		if in.CreditsAmount <= 0 {
			return nil, fmt.Errorf("%w: credits_amount must be > 0", ErrPromoInvalid)
		}
		in.TrialDays = 0
		in.TrialQuota = 0
	case PromoRewardTrialSub:
		if in.TrialDays <= 0 || in.TrialQuota <= 0 {
			return nil, fmt.Errorf("%w: trial_days and trial_quota must be > 0", ErrPromoInvalid)
		}
		in.CreditsAmount = 0
	default:
		return nil, fmt.Errorf("%w: reward_kind must be credits or trial_sub", ErrPromoInvalid)
	}

	maxUses := in.MaxUses
	if maxUses <= 0 {
		return nil, fmt.Errorf("%w: max_uses must be >= 1", ErrPromoInvalid)
	}
	perUserLimit := in.PerUserLimit
	if perUserLimit <= 0 {
		perUserLimit = 1
	}

	customCode := NormalizePromoCode(in.Code)
	count := in.Count
	if count <= 0 {
		count = 1
	}
	if customCode != "" {
		if count > 1 {
			return nil, fmt.Errorf("%w: cannot specify both explicit code and count > 1", ErrPromoInvalid)
		}
		if !promoCodeRe.MatchString(customCode) {
			return nil, fmt.Errorf("%w: code must be 3-32 uppercase alphanumeric/_/- characters", ErrPromoInvalid)
		}
		count = 1
	}
	if count > MaxPromoBatchCount {
		return nil, fmt.Errorf("%w: count must be between 1 and %d", ErrPromoInvalid, MaxPromoBatchCount)
	}

	prefix := sanitizePromoPrefix(in.Prefix)
	var expiresUnix int64
	var expiresPtr *time.Time
	if in.ExpiresAt != nil && !in.ExpiresAt.IsZero() {
		t := in.ExpiresAt.UTC().Truncate(time.Second)
		expiresUnix = t.Unix()
		expiresPtr = &t
	}
	campaign := strings.TrimSpace(in.Campaign)
	note := strings.TrimSpace(in.Note)
	now := s.now().UTC().Truncate(time.Second)
	nowUnix := now.Unix()

	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	created := make([]PromoCode, 0, count)
	for i := 0; i < count; i++ {
		id, err := newPromoID()
		if err != nil {
			return nil, err
		}
		code := customCode
		if code == "" {
			code, err = generateUniquePromoCodeTx(tx, prefix)
			if err != nil {
				return nil, err
			}
		} else {
			var one int
			err := tx.QueryRow(`SELECT 1 FROM promo_codes WHERE code = ? LIMIT 1`, code).Scan(&one)
			if err == nil {
				return nil, ErrPromoCodeConflict
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
		}

		if _, err := tx.Exec(`
INSERT INTO promo_codes (
	id, code, reward_kind, credits_amount, trial_days, trial_quota,
	max_uses, used_count, per_user_limit, campaign, status, expires_at, note, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?, ?, ?, ?, ?)`,
			id, code, rewardKind, in.CreditsAmount, in.TrialDays, in.TrialQuota,
			maxUses, perUserLimit, campaign, PromoStatusActive, expiresUnix, note, nowUnix, nowUnix,
		); err != nil {
			if strings.Contains(strings.ToLower(err.Error()), "unique") {
				return nil, ErrPromoCodeConflict
			}
			return nil, err
		}

		var expCopy *time.Time
		if expiresPtr != nil {
			t := *expiresPtr
			expCopy = &t
		}
		created = append(created, PromoCode{
			ID:            id,
			Code:          code,
			RewardKind:    rewardKind,
			CreditsAmount: in.CreditsAmount,
			TrialDays:     in.TrialDays,
			TrialQuota:    in.TrialQuota,
			MaxUses:       maxUses,
			UsedCount:     0,
			PerUserLimit:  perUserLimit,
			Campaign:      campaign,
			Status:        PromoStatusActive,
			ExpiresAt:     expCopy,
			Note:          note,
			CreatedAt:     now,
			UpdatedAt:     now,
		})
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return created, nil
}

// ListPromoCodes 分页查询全部福利码（按创建时间倒序）。
func (s *Store) ListPromoCodes(limit, offset int) ([]PromoCode, int, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	if offset < 0 {
		offset = 0
	}

	var total int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM promo_codes`).Scan(&total); err != nil {
		return nil, 0, err
	}

	rows, err := s.db.Query(`
SELECT id, code, reward_kind, credits_amount, trial_days, trial_quota,
       max_uses, used_count, per_user_limit, campaign, status, expires_at, note, created_at, updated_at
FROM promo_codes
ORDER BY created_at DESC, rowid DESC
LIMIT ? OFFSET ?`, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	items := make([]PromoCode, 0)
	for rows.Next() {
		p, serr := scanPromoCode(rows)
		if serr != nil {
			_ = rows.Close()
			return nil, 0, serr
		}
		items = append(items, p)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, 0, err
	}
	if err := rows.Close(); err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

// UpdatePromoCode 更新福利码启停状态及可选备注。
func (s *Store) UpdatePromoCode(id, status string, note *string) (*PromoCode, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, ErrPromoNotFound
	}
	status = strings.ToLower(strings.TrimSpace(status))
	if status != PromoStatusActive && status != PromoStatusDisabled {
		return nil, fmt.Errorf("%w: status must be active or disabled", ErrPromoInvalid)
	}

	nowUnix := s.now().UTC().Unix()
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var curNote string
	err = tx.QueryRow(`SELECT note FROM promo_codes WHERE id = ?`, id).Scan(&curNote)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrPromoNotFound
	}
	if err != nil {
		return nil, err
	}

	newNote := curNote
	if note != nil {
		newNote = strings.TrimSpace(*note)
	}
	if _, err := tx.Exec(
		`UPDATE promo_codes SET status = ?, note = ?, updated_at = ? WHERE id = ?`,
		status, newNote, nowUnix, id,
	); err != nil {
		return nil, err
	}

	row := tx.QueryRow(`
SELECT id, code, reward_kind, credits_amount, trial_days, trial_quota,
       max_uses, used_count, per_user_limit, campaign, status, expires_at, note, created_at, updated_at
FROM promo_codes WHERE id = ?`, id)
	p, err := scanPromoCode(row)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &p, nil
}

// RedeemPromo 在单个 SQLite 事务内原子校验并兑换福利码（严格不跨事务调用 s.db）。
func (s *Store) RedeemPromo(userID, rawCode string) (*PromoRedeemResult, error) {
	uid := strings.TrimSpace(userID)
	if uid == "" {
		return nil, fmt.Errorf("%w: user_id is required", ErrPromoInvalid)
	}
	code := NormalizePromoCode(rawCode)
	if code == "" {
		return nil, fmt.Errorf("%w: code is required", ErrPromoInvalid)
	}

	now := s.now().UTC()
	nowUnix := now.Unix()

	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var (
		promo       PromoCode
		expiresUnix int64
		createdUnix int64
		updatedUnix int64
	)
	err = tx.QueryRow(`
SELECT id, code, reward_kind, credits_amount, trial_days, trial_quota,
       max_uses, used_count, per_user_limit, campaign, status, expires_at, note, created_at, updated_at
FROM promo_codes
WHERE code = ?`, code).Scan(
		&promo.ID, &promo.Code, &promo.RewardKind, &promo.CreditsAmount, &promo.TrialDays, &promo.TrialQuota,
		&promo.MaxUses, &promo.UsedCount, &promo.PerUserLimit, &promo.Campaign, &promo.Status,
		&expiresUnix, &promo.Note, &createdUnix, &updatedUnix,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrPromoNotFound
	}
	if err != nil {
		return nil, err
	}
	if promo.Status != PromoStatusActive {
		return nil, ErrPromoDisabled
	}
	if expiresUnix > 0 && nowUnix >= expiresUnix {
		return nil, ErrPromoExpired
	}
	if promo.UsedCount >= promo.MaxUses {
		return nil, ErrPromoExhausted
	}
	perUserLimit := promo.PerUserLimit
	if perUserLimit <= 0 {
		perUserLimit = 1
	}

	var userRedeemed int
	if err := tx.QueryRow(
		`SELECT COUNT(*) FROM promo_redemptions WHERE promo_id = ? AND user_id = ?`,
		promo.ID, uid,
	).Scan(&userRedeemed); err != nil {
		return nil, err
	}
	if userRedeemed >= perUserLimit {
		return nil, ErrPromoAlreadyRedeemed
	}

	updRes, err := tx.Exec(
		`UPDATE promo_codes SET used_count = used_count + 1, updated_at = ? WHERE id = ? AND used_count < max_uses`,
		nowUnix, promo.ID,
	)
	if err != nil {
		return nil, err
	}
	if n, err := updRes.RowsAffected(); err != nil {
		return nil, err
	} else if n == 0 {
		return nil, ErrPromoExhausted
	}

	insRes, err := tx.Exec(`
INSERT INTO promo_redemptions (
	promo_id, code, user_id, reward_kind, credits_granted, trial_days, trial_quota, redeemed_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		promo.ID, promo.Code, uid, promo.RewardKind, promo.CreditsAmount, promo.TrialDays, promo.TrialQuota, nowUnix,
	)
	if err != nil {
		return nil, err
	}
	redemptionID, err := insRes.LastInsertId()
	if err != nil {
		return nil, err
	}

	var (
		sub            *Subscription
		creditsGranted int
		trialDays      int
		trialQuota     int
		message        string
	)
	switch promo.RewardKind {
	case PromoRewardCredits:
		creditsGranted = promo.CreditsAmount
		idemKey := fmt.Sprintf("promo:%s:%d", promo.ID, redemptionID)
		note := "福利码兑换：" + promo.Code
		if err := s.GrantTx(tx, uid, creditsGranted, LedgerKindPromoRedeem, RefTypePromo, promo.ID, idemKey, note); err != nil {
			return nil, err
		}
		message = fmt.Sprintf("兑换成功，已到账 %d 积分", creditsGranted)
	case PromoRewardTrialSub:
		trialDays = promo.TrialDays
		trialQuota = promo.TrialQuota
		sub, err = s.GrantTrialSubscriptionTx(tx, uid, trialDays, trialQuota, "promo:"+promo.Code)
		if err != nil {
			return nil, err
		}
		message = fmt.Sprintf("兑换成功，已开通 %d 天创作者体验会员（含 %d 次额度）", trialDays, trialQuota)
	default:
		return nil, fmt.Errorf("%w: unsupported reward_kind %q", ErrPromoInvalid, promo.RewardKind)
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}

	acc, err := s.GetAccount(uid)
	if err != nil {
		return nil, err
	}
	if sub == nil {
		sub, err = s.GetActiveSubscription(uid)
		if err != nil {
			return nil, err
		}
	}

	return &PromoRedeemResult{
		OK:             true,
		Code:           promo.Code,
		RewardKind:     promo.RewardKind,
		CreditsGranted: creditsGranted,
		TrialDays:      trialDays,
		TrialQuota:     trialQuota,
		Balance:        acc.Balance,
		Subscription:   sub,
		Message:        message,
	}, nil
}

type promoScanner interface {
	Scan(dest ...any) error
}

func scanPromoCode(sc promoScanner) (PromoCode, error) {
	var (
		p           PromoCode
		expiresUnix int64
		createdUnix int64
		updatedUnix int64
	)
	if err := sc.Scan(
		&p.ID, &p.Code, &p.RewardKind, &p.CreditsAmount, &p.TrialDays, &p.TrialQuota,
		&p.MaxUses, &p.UsedCount, &p.PerUserLimit, &p.Campaign, &p.Status,
		&expiresUnix, &p.Note, &createdUnix, &updatedUnix,
	); err != nil {
		return PromoCode{}, err
	}
	if expiresUnix > 0 {
		t := time.Unix(expiresUnix, 0).UTC()
		p.ExpiresAt = &t
	}
	p.CreatedAt = time.Unix(createdUnix, 0).UTC()
	p.UpdatedAt = time.Unix(updatedUnix, 0).UTC()
	return p, nil
}

func sanitizePromoPrefix(raw string) string {
	s := strings.ToUpper(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	var b strings.Builder
	for i := 0; i < len(s) && b.Len() < 12; i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' {
			b.WriteByte(c)
		}
	}
	out := strings.Trim(b.String(), "-_")
	if out == "" {
		return ""
	}
	return out + "-"
}

func generateUniquePromoCodeTx(tx *sql.Tx, prefix string) (string, error) {
	for attempt := 0; attempt < 20; attempt++ {
		suffix, err := randomPromoChars(8)
		if err != nil {
			return "", err
		}
		cand := prefix + suffix
		var one int
		err = tx.QueryRow(`SELECT 1 FROM promo_codes WHERE code = ? LIMIT 1`, cand).Scan(&one)
		if errors.Is(err, sql.ErrNoRows) {
			return cand, nil
		}
		if err != nil {
			return "", err
		}
	}
	return "", errors.New("billing: failed to generate unique promo code")
}

func randomPromoChars(n int) (string, error) {
	max := big.NewInt(int64(len(promoAlphabet)))
	b := make([]byte, n)
	for i := 0; i < n; i++ {
		v, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", err
		}
		b[i] = promoAlphabet[v.Int64()]
	}
	return string(b), nil
}

func newPromoID() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate promo id: %w", err)
	}
	return "prm_" + hex.EncodeToString(b), nil
}

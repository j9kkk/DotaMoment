package watcher

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

var beijingLoc = time.FixedZone("CST", 8*3600)

// WatchConfig 表示单用户的赛后高光自动监测配置。
type WatchConfig struct {
	UserID               string     `json:"user_id"`
	Steam32ID            int64      `json:"steam32_id"`
	Enabled              bool       `json:"enabled"`
	MinKills             int        `json:"min_kills"`
	NotifyWeChat         bool       `json:"notify_wechat"`
	AutoRender           bool       `json:"auto_render"`
	AutoRenderDailyLimit int        `json:"auto_render_daily_limit"`
	EmailNotify          bool       `json:"email_notify"`
	AutoRenderedToday    int        `json:"auto_rendered_today"`
	LastSeenMatchID      int64      `json:"last_seen_match_id"`
	LastCheckedAt        *time.Time `json:"last_checked_at,omitempty"`
	CreatedAt            time.Time  `json:"created_at"`
	UpdatedAt            time.Time  `json:"updated_at"`
}

// WatchAlert 表示一条赛后监测发现的高光对局提醒。
type WatchAlert struct {
	ID        int64     `json:"alert_id"`
	UserID    string    `json:"user_id"`
	MatchID   int64     `json:"match_id"`
	Steam32ID int64     `json:"steam32_id"`
	HeroCN    string    `json:"hero_cn"`
	Kills     int       `json:"kills"`
	Deaths    int       `json:"deaths"`
	Assists   int       `json:"assists"`
	Win       bool      `json:"win"`
	Reason    string    `json:"reason"`
	Status    string    `json:"status"` // "unread" | "dismissed" | "rendered"
	AutoJobID string    `json:"auto_job_id,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// Store 负责 match_watches 与 watch_alerts 表的 SQLite 持久化（共享 data/jobs.db 连接）。
type Store struct {
	db      *sql.DB
	nowFunc func() time.Time
}

// NewStore 在共享 SQLite 数据库上初始化监测表与索引并返回 Store。
func NewStore(db *sql.DB) (*Store, error) {
	if db == nil {
		return nil, errors.New("watcher: store requires non-nil *sql.DB")
	}
	s := &Store{
		db:      db,
		nowFunc: time.Now,
	}
	if err := s.Migrate(); err != nil {
		return nil, err
	}
	return s, nil
}

// Migrate 幂等创建 match_watches 与 watch_alerts 表及索引（对齐 docs/phase4-spec.md §2.4.2）。
func (s *Store) Migrate() error {
	const schema = `
CREATE TABLE IF NOT EXISTS match_watches (
    user_id TEXT PRIMARY KEY,
    steam32_id INTEGER NOT NULL,
    enabled INTEGER NOT NULL DEFAULT 1,
    min_kills INTEGER NOT NULL DEFAULT 10,
    notify_wechat INTEGER NOT NULL DEFAULT 0,
    last_seen_match_id INTEGER NOT NULL DEFAULT 0,
    last_checked_at INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_match_watches_enabled
    ON match_watches(enabled, last_checked_at ASC);

CREATE TABLE IF NOT EXISTS watch_alerts (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id TEXT NOT NULL,
    match_id INTEGER NOT NULL,
    steam32_id INTEGER NOT NULL,
    hero_cn TEXT NOT NULL DEFAULT '',
    kills INTEGER NOT NULL DEFAULT 0,
    deaths INTEGER NOT NULL DEFAULT 0,
    assists INTEGER NOT NULL DEFAULT 0,
    win INTEGER NOT NULL DEFAULT 0,
    reason TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'unread',
    created_at INTEGER NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_watch_alerts_user_match
    ON watch_alerts(user_id, match_id);
CREATE INDEX IF NOT EXISTS idx_watch_alerts_user_status
    ON watch_alerts(user_id, status, created_at DESC);
`
	if _, err := s.db.Exec(schema); err != nil {
		return fmt.Errorf("watcher: migrate tables failed: %w", err)
	}
	colMigrations := []struct {
		table  string
		column string
		ddl    string
	}{
		{"match_watches", "auto_render", `ALTER TABLE match_watches ADD COLUMN auto_render INTEGER NOT NULL DEFAULT 0`},
		{"match_watches", "auto_render_daily_limit", `ALTER TABLE match_watches ADD COLUMN auto_render_daily_limit INTEGER NOT NULL DEFAULT 2`},
		{"match_watches", "email_notify", `ALTER TABLE match_watches ADD COLUMN email_notify INTEGER NOT NULL DEFAULT 0`},
		{"watch_alerts", "auto_job_id", `ALTER TABLE watch_alerts ADD COLUMN auto_job_id TEXT NOT NULL DEFAULT ''`},
	}
	for _, m := range colMigrations {
		has, err := s.hasColumn(m.table, m.column)
		if err != nil {
			return fmt.Errorf("watcher: check column %s.%s: %w", m.table, m.column, err)
		}
		if !has {
			if _, err := s.db.Exec(m.ddl); err != nil {
				return fmt.Errorf("watcher: migrate column %s.%s: %w", m.table, m.column, err)
			}
		}
	}
	return nil
}

func (s *Store) hasColumn(table, column string) (bool, error) {
	rows, err := s.db.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			cid       int
			name      string
			ctype     string
			notNull   int
			dfltValue sql.NullString
			pk        int
		)
		if err := rows.Scan(&cid, &name, &ctype, &notNull, &dfltValue, &pk); err != nil {
			return false, err
		}
		if name == column {
			return true, nil
		}
	}
	return false, rows.Err()
}

// SetClock 覆盖当前时间源（单测用）。
func (s *Store) SetClock(fn func() time.Time) {
	if fn == nil {
		s.nowFunc = time.Now
		return
	}
	s.nowFunc = fn
}

func (s *Store) now() time.Time {
	if s.nowFunc != nil {
		return s.nowFunc()
	}
	return time.Now()
}

// GetWatch 查询用户监测配置；未配置时返回 (nil, nil)。
func (s *Store) GetWatch(userID string) (*WatchConfig, error) {
	uid := strings.TrimSpace(userID)
	if uid == "" {
		return nil, nil
	}
	row := s.db.QueryRow(`
SELECT user_id, steam32_id, enabled, min_kills, notify_wechat, auto_render, auto_render_daily_limit, email_notify, last_seen_match_id, last_checked_at, created_at, updated_at
FROM match_watches
WHERE user_id = ?
`, uid)
	w, err := scanWatchRow(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("watcher: get watch: %w", err)
	}
	return &w, nil
}

// UpsertWatch 创建或更新用户的监测配置（保留既有的自动渲染与邮件选项）；若切换了 steam32_id 则重置水位线以触发首扫保护。
func (s *Store) UpsertWatch(userID string, steam32ID int64, enabled bool, minKills int, notifyWeChat bool) (*WatchConfig, error) {
	return s.UpsertWatchWithOptions(userID, steam32ID, enabled, minKills, notifyWeChat, nil, nil, nil)
}

// UpsertWatchWithOptions 创建或更新用户的监测配置（支持可选 auto_render / auto_render_daily_limit / email_notify）。
func (s *Store) UpsertWatchWithOptions(
	userID string,
	steam32ID int64,
	enabled bool,
	minKills int,
	notifyWeChat bool,
	autoRender *bool,
	autoRenderDailyLimit *int,
	emailNotify *bool,
) (*WatchConfig, error) {
	uid := strings.TrimSpace(userID)
	if uid == "" {
		return nil, errors.New("watcher: user_id is required")
	}
	if steam32ID <= 0 {
		return nil, errors.New("watcher: steam32_id must be positive")
	}
	if minKills == 0 {
		minKills = DefaultMinKills
	}
	if minKills < MinAllowedKills {
		minKills = MinAllowedKills
	}
	if minKills > MaxAllowedKills {
		minKills = MaxAllowedKills
	}

	nowTime := s.now().UTC().Truncate(time.Second)
	nowUnix := nowTime.Unix()
	enabledInt := boolToInt(enabled)
	notifyInt := boolToInt(notifyWeChat)

	tx, err := s.db.Begin()
	if err != nil {
		return nil, fmt.Errorf("watcher: begin upsert watch tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var (
		prevSteam32     int64
		lastSeen        int64
		lastChecked     int64
		createdUnix     int64
		curAutoRender   int
		curDailyLimit   int
		curEmailNotify  int
		exists          bool
	)
	err = tx.QueryRow(`
SELECT steam32_id, last_seen_match_id, last_checked_at, created_at, auto_render, auto_render_daily_limit, email_notify
FROM match_watches
WHERE user_id = ?
`, uid).Scan(&prevSteam32, &lastSeen, &lastChecked, &createdUnix, &curAutoRender, &curDailyLimit, &curEmailNotify)
	if err == nil {
		exists = true
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("watcher: lookup existing watch: %w", err)
	}

	effAutoRender := curAutoRender != 0
	if autoRender != nil {
		effAutoRender = *autoRender
	}
	effDailyLimit := curDailyLimit
	if !exists || effDailyLimit <= 0 {
		effDailyLimit = DefaultAutoRenderDailyLimit
	}
	if autoRenderDailyLimit != nil {
		effDailyLimit = clampAutoRenderLimit(*autoRenderDailyLimit)
	} else {
		effDailyLimit = clampAutoRenderLimit(effDailyLimit)
	}
	effEmailNotify := curEmailNotify != 0
	if emailNotify != nil {
		effEmailNotify = *emailNotify
	}

	if !exists {
		createdUnix = nowUnix
		if _, err := tx.Exec(`
INSERT INTO match_watches (
    user_id, steam32_id, enabled, min_kills, notify_wechat, auto_render, auto_render_daily_limit, email_notify, last_seen_match_id, last_checked_at, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, 0, 0, ?, ?)
`, uid, steam32ID, enabledInt, minKills, notifyInt, boolToInt(effAutoRender), effDailyLimit, boolToInt(effEmailNotify), createdUnix, nowUnix); err != nil {
			return nil, fmt.Errorf("watcher: insert watch: %w", err)
		}
	} else {
		if prevSteam32 != steam32ID {
			// 切换绑定的 Steam32 账号时重置水位线，防止跨账号跳过新对局或误报旧局
			lastSeen = 0
		}
		if _, err := tx.Exec(`
UPDATE match_watches
SET steam32_id = ?, enabled = ?, min_kills = ?, notify_wechat = ?, auto_render = ?, auto_render_daily_limit = ?, email_notify = ?, last_seen_match_id = ?, updated_at = ?
WHERE user_id = ?
`, steam32ID, enabledInt, minKills, notifyInt, boolToInt(effAutoRender), effDailyLimit, boolToInt(effEmailNotify), lastSeen, nowUnix, uid); err != nil {
			return nil, fmt.Errorf("watcher: update watch: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("watcher: commit watch: %w", err)
	}

	var lastCheckedPtr *time.Time
	if lastChecked > 0 {
		t := time.Unix(lastChecked, 0).UTC()
		lastCheckedPtr = &t
	}
	return &WatchConfig{
		UserID:               uid,
		Steam32ID:            steam32ID,
		Enabled:              enabled,
		MinKills:             minKills,
		NotifyWeChat:         notifyWeChat,
		AutoRender:           effAutoRender,
		AutoRenderDailyLimit: effDailyLimit,
		EmailNotify:          effEmailNotify,
		LastSeenMatchID:      lastSeen,
		LastCheckedAt:        lastCheckedPtr,
		CreatedAt:            time.Unix(createdUnix, 0).UTC(),
		UpdatedAt:            nowTime,
	}, nil
}

func clampAutoRenderLimit(v int) int {
	if v == 0 {
		return DefaultAutoRenderDailyLimit
	}
	if v < MinAutoRenderDailyLimit {
		return MinAutoRenderDailyLimit
	}
	if v > MaxAutoRenderDailyLimit {
		return MaxAutoRenderDailyLimit
	}
	return v
}

// ListDueWatches 按 last_checked_at ASC 列出待巡检的启用监测配置。
// 严格遵守单连接 SQLite 纪律：全量扫描至内存切片并显式 rows.Close() 后再返回，绝不持有打开的 *sql.Rows。
func (s *Store) ListDueWatches(limit int) ([]WatchConfig, error) {
	if limit <= 0 {
		limit = defaultMaxPerTick
	}
	rows, err := s.db.Query(`
SELECT user_id, steam32_id, enabled, min_kills, notify_wechat, auto_render, auto_render_daily_limit, email_notify, last_seen_match_id, last_checked_at, created_at, updated_at
FROM match_watches
WHERE enabled = 1
ORDER BY last_checked_at ASC, user_id ASC
LIMIT ?
`, limit)
	if err != nil {
		return nil, fmt.Errorf("watcher: list due watches: %w", err)
	}

	items := make([]WatchConfig, 0, limit)
	for rows.Next() {
		w, err := scanWatchRow(rows)
		if err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("watcher: scan due watch: %w", err)
		}
		items = append(items, w)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, fmt.Errorf("watcher: iterate due watches: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("watcher: close due watches rows: %w", err)
	}
	return items, nil
}

// UpdateWatchProgress 单调推进 last_seen_match_id 并刷新 last_checked_at。
func (s *Store) UpdateWatchProgress(userID string, lastSeenMatchID, lastCheckedAt int64) error {
	uid := strings.TrimSpace(userID)
	if uid == "" {
		return nil
	}
	nowUnix := s.now().UTC().Unix()
	_, err := s.db.Exec(`
UPDATE match_watches
SET last_seen_match_id = CASE WHEN ? > last_seen_match_id THEN ? ELSE last_seen_match_id END,
    last_checked_at = ?,
    updated_at = ?
WHERE user_id = ?
`, lastSeenMatchID, lastSeenMatchID, lastCheckedAt, nowUnix, uid)
	if err != nil {
		return fmt.Errorf("watcher: update watch progress: %w", err)
	}
	return nil
}

// TouchLastChecked 仅更新 last_checked_at（用于上游报错或过期会员跳过时防止热点死循环）。
func (s *Store) TouchLastChecked(userID string, lastCheckedAt int64) error {
	uid := strings.TrimSpace(userID)
	if uid == "" {
		return nil
	}
	_, err := s.db.Exec(`
UPDATE match_watches
SET last_checked_at = ?
WHERE user_id = ?
`, lastCheckedAt, uid)
	if err != nil {
		return fmt.Errorf("watcher: touch last_checked_at: %w", err)
	}
	return nil
}

// InsertAlert 幂等写入高光局提醒（基于 (user_id, match_id) 唯一索引去重）；
// 若已存在则返回 (nil, false, nil)。
func (s *Store) InsertAlert(alert WatchAlert) (*WatchAlert, bool, error) {
	uid := strings.TrimSpace(alert.UserID)
	if uid == "" || alert.MatchID <= 0 {
		return nil, false, errors.New("watcher: user_id and positive match_id are required")
	}
	status := strings.TrimSpace(alert.Status)
	if status == "" {
		status = StatusUnread
	}
	createdAt := alert.CreatedAt
	if createdAt.IsZero() {
		createdAt = s.now().UTC().Truncate(time.Second)
	} else {
		createdAt = createdAt.UTC().Truncate(time.Second)
	}

	res, err := s.db.Exec(`
INSERT OR IGNORE INTO watch_alerts (
    user_id, match_id, steam32_id, hero_cn, kills, deaths, assists, win, reason, status, auto_job_id, created_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
`, uid, alert.MatchID, alert.Steam32ID, strings.TrimSpace(alert.HeroCN),
		alert.Kills, alert.Deaths, alert.Assists, boolToInt(alert.Win),
		strings.TrimSpace(alert.Reason), status, strings.TrimSpace(alert.AutoJobID), createdAt.Unix())
	if err != nil {
		return nil, false, fmt.Errorf("watcher: insert alert: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return nil, false, fmt.Errorf("watcher: insert alert rows affected: %w", err)
	}
	if affected == 0 {
		return nil, false, nil
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, false, fmt.Errorf("watcher: insert alert last id: %w", err)
	}
	out := alert
	out.ID = id
	out.UserID = uid
	out.Status = status
	out.CreatedAt = createdAt
	return &out, true, nil
}

// ListAlerts 查询用户的高光提醒列表；status 为 "unread" 时仅返回未读，为 "all" 或 "" 时返回全部。
func (s *Store) ListAlerts(userID, status string, limit int) ([]WatchAlert, error) {
	uid := strings.TrimSpace(userID)
	if uid == "" {
		return []WatchAlert{}, nil
	}
	if limit < 1 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}

	var (
		rows *sql.Rows
		err  error
	)
	if strings.ToLower(strings.TrimSpace(status)) == StatusUnread {
		rows, err = s.db.Query(`
SELECT id, user_id, match_id, steam32_id, hero_cn, kills, deaths, assists, win, reason, status, auto_job_id, created_at
FROM watch_alerts
WHERE user_id = ? AND status = 'unread'
ORDER BY created_at DESC, id DESC
LIMIT ?
`, uid, limit)
	} else {
		rows, err = s.db.Query(`
SELECT id, user_id, match_id, steam32_id, hero_cn, kills, deaths, assists, win, reason, status, auto_job_id, created_at
FROM watch_alerts
WHERE user_id = ?
ORDER BY created_at DESC, id DESC
LIMIT ?
`, uid, limit)
	}
	if err != nil {
		return nil, fmt.Errorf("watcher: list alerts: %w", err)
	}

	items := make([]WatchAlert, 0)
	for rows.Next() {
		a, err := scanAlertRow(rows)
		if err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("watcher: scan alert: %w", err)
		}
		items = append(items, a)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, fmt.Errorf("watcher: iterate alerts: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("watcher: close alerts rows: %w", err)
	}
	return items, nil
}

// CountUnread 统计用户未读高光提醒数量。
func (s *Store) CountUnread(userID string) (int, error) {
	uid := strings.TrimSpace(userID)
	if uid == "" {
		return 0, nil
	}
	var cnt int
	if err := s.db.QueryRow(`SELECT COUNT(1) FROM watch_alerts WHERE user_id = ? AND status = 'unread'`, uid).Scan(&cnt); err != nil {
		return 0, fmt.Errorf("watcher: count unread alerts: %w", err)
	}
	return cnt, nil
}

// DismissAlert 校验提醒存在性与归属权，将其状态置为 dismissed。
func (s *Store) DismissAlert(alertID int64, requesterID string, isAdmin bool) error {
	if alertID <= 0 {
		return ErrAlertNotFound
	}
	reqUID := strings.TrimSpace(requesterID)

	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("watcher: begin dismiss tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var ownerID string
	if err := tx.QueryRow(`SELECT user_id FROM watch_alerts WHERE id = ?`, alertID).Scan(&ownerID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrAlertNotFound
		}
		return fmt.Errorf("watcher: lookup alert owner: %w", err)
	}
	if !isAdmin && ownerID != reqUID {
		return ErrAlertForbidden
	}
	if _, err := tx.Exec(`UPDATE watch_alerts SET status = ? WHERE id = ?`, StatusDismissed, alertID); err != nil {
		return fmt.Errorf("watcher: dismiss alert: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("watcher: commit dismiss alert: %w", err)
	}
	return nil
}

// MarkRenderedByMatch 在用户为某 match_id 成功创建渲染任务后，将对应未读提醒自动标记为 rendered。
func (s *Store) MarkRenderedByMatch(userID string, matchID int64) error {
	uid := strings.TrimSpace(userID)
	if uid == "" || matchID <= 0 {
		return nil
	}
	_, err := s.db.Exec(`
UPDATE watch_alerts
SET status = ?
WHERE user_id = ? AND match_id = ? AND status = ?
`, StatusRendered, uid, matchID, StatusUnread)
	if err != nil {
		return fmt.Errorf("watcher: mark rendered by match: %w", err)
	}
	return nil
}

// SetAlertAutoJobID 将自动入队的任务 ID 绑定至对应高光提醒，并标记为 rendered。
func (s *Store) SetAlertAutoJobID(alertID int64, jobID string) error {
	if alertID <= 0 || strings.TrimSpace(jobID) == "" {
		return nil
	}
	_, err := s.db.Exec(`
UPDATE watch_alerts
SET auto_job_id = ?, status = ?
WHERE id = ?
`, strings.TrimSpace(jobID), StatusRendered, alertID)
	if err != nil {
		return fmt.Errorf("watcher: set alert auto_job_id: %w", err)
	}
	return nil
}

// CountAutoRenderedToday 统计指定用户今日（UTC+8 自然日）已自动入队渲染的高光局数。
func (s *Store) CountAutoRenderedToday(userID string, now time.Time) (int, error) {
	uid := strings.TrimSpace(userID)
	if uid == "" {
		return 0, nil
	}
	if now.IsZero() {
		now = s.now()
	}
	bj := now.In(beijingLoc)
	todayStart := time.Date(bj.Year(), bj.Month(), bj.Day(), 0, 0, 0, 0, beijingLoc).UTC().Unix()
	var cnt int
	if err := s.db.QueryRow(
		`SELECT COUNT(1) FROM watch_alerts WHERE user_id = ? AND auto_job_id != '' AND created_at >= ?`,
		uid, todayStart,
	).Scan(&cnt); err != nil {
		return 0, fmt.Errorf("watcher: count auto rendered today: %w", err)
	}
	return cnt, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanWatchRow(sc rowScanner) (WatchConfig, error) {
	var (
		w              WatchConfig
		enabledInt     int
		notifyInt      int
		autoRenderInt  int
		emailNotifyInt int
		lastChecked    int64
		createdUnix    int64
		updatedUnix    int64
	)
	if err := sc.Scan(
		&w.UserID,
		&w.Steam32ID,
		&enabledInt,
		&w.MinKills,
		&notifyInt,
		&autoRenderInt,
		&w.AutoRenderDailyLimit,
		&emailNotifyInt,
		&w.LastSeenMatchID,
		&lastChecked,
		&createdUnix,
		&updatedUnix,
	); err != nil {
		return WatchConfig{}, err
	}
	w.Enabled = enabledInt != 0
	w.NotifyWeChat = notifyInt != 0
	w.AutoRender = autoRenderInt != 0
	w.AutoRenderDailyLimit = clampAutoRenderLimit(w.AutoRenderDailyLimit)
	w.EmailNotify = emailNotifyInt != 0
	if lastChecked > 0 {
		t := time.Unix(lastChecked, 0).UTC()
		w.LastCheckedAt = &t
	}
	w.CreatedAt = time.Unix(createdUnix, 0).UTC()
	w.UpdatedAt = time.Unix(updatedUnix, 0).UTC()
	return w, nil
}

func scanAlertRow(sc rowScanner) (WatchAlert, error) {
	var (
		a           WatchAlert
		winInt      int
		createdUnix int64
	)
	if err := sc.Scan(
		&a.ID,
		&a.UserID,
		&a.MatchID,
		&a.Steam32ID,
		&a.HeroCN,
		&a.Kills,
		&a.Deaths,
		&a.Assists,
		&winInt,
		&a.Reason,
		&a.Status,
		&a.AutoJobID,
		&createdUnix,
	); err != nil {
		return WatchAlert{}, err
	}
	a.Win = winInt != 0
	a.CreatedAt = time.Unix(createdUnix, 0).UTC()
	return a, nil
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

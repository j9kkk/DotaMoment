package analytics

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"time"
)

const (
	minFunnelDays = 1
	maxFunnelDays = 90
)

var beijingLoc = time.FixedZone("CST", 8*3600)

// Event 为入库与服务端权威埋点结构体（RecordServerEvent 直接消费，对齐 docs/phase3-spec.md §2.2.3）。
type Event struct {
	EventName  string
	UserID     string // 严格仅存注册用户 ID（u_...）；访客任务请写入 SessionKey 并置空 UserID
	SessionKey string // 匿名会话键或 "guest:<gid>"
	Source     string // "web" | "miniprogram" | "share"（空时默认 "web"）
	TemplateID string
	JobID      string
	Meta       map[string]any // 若 MetaJSON 为空且 Meta 非空，入库前自动序列化（<= 2048B）
	MetaJSON   string         // 已序列化的 JSON 对象字符串（优先于 Meta）
	CreatedAt  time.Time      // 零值时自动取当前 UTC 时间
}

// FunnelStep 表示 7 步转化漏斗中的单步指标。
type FunnelStep struct {
	Key                 string  `json:"key"`
	Label               string  `json:"label"`
	Count               int     `json:"count"`
	DistinctActors      int     `json:"distinct_actors"`
	StepConversionRate  float64 `json:"step_conversion_rate"`
	TotalConversionRate float64 `json:"total_conversion_rate"`
}

// TemplatePerfItem 表示单个模板在查询窗口内的转化表现。
type TemplatePerfItem struct {
	TemplateID string `json:"template_id"`
	Submits    int    `json:"submits"`
	Done       int    `json:"done"`
	ShareOpens int    `json:"share_opens"`
	PaidOrders int    `json:"paid_orders"`
}

// DailyBucket 表示 UTC+8 自然日的转化事件计数分桶。
type DailyBucket struct {
	Day          string `json:"day"` // "YYYY-MM-DD" (UTC+8)
	PageViews    int    `json:"page_views"`
	RecentLookup int    `json:"recent_lookups"`
	JobSubmits   int    `json:"job_submits"`
	JobDone      int    `json:"job_done"`
	ShareOpens   int    `json:"share_opens"`
	Registers    int    `json:"registers"`
	PaidOrders   int    `json:"paid_orders"`
}

// SourceBreakdownItem 表示单渠道来源（web / miniprogram / share）的事件与转化汇总。
type SourceBreakdownItem struct {
	Source         string `json:"source"` // "web" | "miniprogram" | "share"
	Events         int    `json:"events"`
	DistinctActors int    `json:"distinct_actors"`
	JobSubmits     int    `json:"job_submits"`
	ShareOpens     int    `json:"share_opens"`
	PaidOrders     int    `json:"paid_orders"`
}

// GrowthSummary 汇总 Stage A 增长关键事件计数。
type GrowthSummary struct {
	ShowcaseOpens       int `json:"showcase_opens"`
	ShowcaseCloneClicks int `json:"showcase_clone_clicks"`
	PromoRedeems        int `json:"promo_redeems"`
	PosterDownloads     int `json:"poster_downloads"`
}

// FunnelReport 为 GET /api/admin/funnel 的冻结响应结构。
type FunnelReport struct {
	Days        int                   `json:"days"`
	FromDay     string                `json:"from_day"`
	ToDay       string                `json:"to_day"`
	GeneratedAt time.Time             `json:"generated_at"`
	Steps       []FunnelStep          `json:"steps"`
	Templates   []TemplatePerfItem    `json:"templates"`
	Daily       []DailyBucket         `json:"daily"`
	Sources     []SourceBreakdownItem `json:"sources"`
	Growth      *GrowthSummary        `json:"growth,omitempty"`
}

type funnelStepMeta struct {
	key   string
	label string
}

var funnelStepsOrder = []funnelStepMeta{
	{key: EventPageView, label: "访问曝光"},
	{key: EventRecentLookup, label: "查询战绩"},
	{key: EventJobSubmit, label: "提交渲染"},
	{key: EventJobDone, label: "成片交付"},
	{key: EventShareOpen, label: "分享打开"},
	{key: EventRegister, label: "账号注册"},
	{key: EventOrderPaid, label: "订单成交"},
}

// Store 负责 analytics_events 表的持久化、漏斗聚合查询与过期数据清理。
type Store struct {
	db  *sql.DB
	cfg Config
}

// NewStore 在共享 SQLite 数据库上初始化 analytics_events 表并返回 Store。
func NewStore(db *sql.DB, cfg Config) (*Store, error) {
	if db == nil {
		return nil, errors.New("analytics: store requires non-nil *sql.DB")
	}
	if cfg.RetentionDays < 0 {
		cfg.RetentionDays = DefaultRetentionDays
	}
	if cfg.PruneInterval <= 0 {
		cfg.PruneInterval = DefaultPruneInterval
	}
	if cfg.NowFunc == nil {
		cfg.NowFunc = time.Now
	}
	s := &Store{
		db:  db,
		cfg: cfg,
	}
	if err := s.Migrate(); err != nil {
		return nil, err
	}
	return s, nil
}

// Migrate 幂等创建 analytics_events 表与索引（对齐 docs/phase3-spec.md §2.2.2）。
func (s *Store) Migrate() error {
	const schema = `
CREATE TABLE IF NOT EXISTS analytics_events (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    event_name TEXT NOT NULL,
    user_id TEXT NOT NULL DEFAULT '',
    session_key TEXT NOT NULL DEFAULT '',
    source TEXT NOT NULL DEFAULT 'web',
    template_id TEXT NOT NULL DEFAULT '',
    job_id TEXT NOT NULL DEFAULT '',
    meta_json TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_analytics_event_created
    ON analytics_events(event_name, created_at);
CREATE INDEX IF NOT EXISTS idx_analytics_tpl_created
    ON analytics_events(template_id, created_at);
CREATE INDEX IF NOT EXISTS idx_analytics_created
    ON analytics_events(created_at);
`
	if _, err := s.db.Exec(schema); err != nil {
		return fmt.Errorf("analytics: migrate analytics_events failed: %w", err)
	}
	return nil
}

func (s *Store) now() time.Time {
	if s != nil && s.cfg.NowFunc != nil {
		return s.cfg.NowFunc()
	}
	return time.Now()
}

type preparedEvent struct {
	eventName  string
	userID     string
	sessionKey string
	source     string
	templateID string
	jobID      string
	metaJSON   string
	createdAt  int64
}

func (s *Store) prepareEvent(ev Event) (preparedEvent, error) {
	name := strings.TrimSpace(ev.EventName)
	if name == "" {
		return preparedEvent{}, errors.New("analytics: event_name is required")
	}

	userID := strings.TrimSpace(ev.UserID)
	sessionKey := strings.TrimSpace(ev.SessionKey)
	// 防御性约束：user_id 严格仅存注册用户 ID，guest:* 标识一律归入 session_key。
	if strings.HasPrefix(userID, "guest:") {
		if sessionKey == "" {
			sessionKey = userID
		}
		userID = ""
	}

	source := strings.ToLower(strings.TrimSpace(ev.Source))
	if !IsValidSource(source) {
		source = SourceWeb
	}

	metaJSON := strings.TrimSpace(ev.MetaJSON)
	if metaJSON == "" && len(ev.Meta) > 0 {
		b, err := json.Marshal(ev.Meta)
		if err != nil {
			return preparedEvent{}, fmt.Errorf("analytics: marshal meta failed: %w", err)
		}
		metaJSON = string(b)
	}
	if len(metaJSON) > MaxMetaBytes {
		return preparedEvent{}, errors.New("analytics: meta exceeds 2048 bytes")
	}

	createdAt := ev.CreatedAt
	if createdAt.IsZero() {
		createdAt = s.now().UTC()
	}

	return preparedEvent{
		eventName:  name,
		userID:     userID,
		sessionKey: sessionKey,
		source:     source,
		templateID: strings.TrimSpace(ev.TemplateID),
		jobID:      strings.TrimSpace(ev.JobID),
		metaJSON:   metaJSON,
		createdAt:  createdAt.UTC().Unix(),
	}, nil
}

// InsertBatch 在单个 SQLite 事务内批量写入多条埋点事件。
func (s *Store) InsertBatch(events []Event) error {
	if len(events) == 0 {
		return nil
	}
	prepared := make([]preparedEvent, 0, len(events))
	for _, ev := range events {
		p, err := s.prepareEvent(ev)
		if err != nil {
			return err
		}
		prepared = append(prepared, p)
	}

	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("analytics: begin batch tx failed: %w", err)
	}
	defer func() {
		if tx != nil {
			_ = tx.Rollback()
		}
	}()

	stmt, err := tx.Prepare(`
INSERT INTO analytics_events (
	event_name, user_id, session_key, source, template_id, job_id, meta_json, created_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
`)
	if err != nil {
		return fmt.Errorf("analytics: prepare batch insert failed: %w", err)
	}
	defer stmt.Close()

	for _, p := range prepared {
		if _, err := stmt.Exec(
			p.eventName, p.userID, p.sessionKey, p.source,
			p.templateID, p.jobID, p.metaJSON, p.createdAt,
		); err != nil {
			return fmt.Errorf("analytics: insert event %s failed: %w", p.eventName, err)
		}
	}

	if err := stmt.Close(); err != nil {
		return fmt.Errorf("analytics: close batch stmt failed: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("analytics: commit batch tx failed: %w", err)
	}
	tx = nil
	return nil
}

// RecordServerEvent 写入一条服务端权威埋点事件（如 job_submit / job_done / register / order_paid）。
func (s *Store) RecordServerEvent(ev Event) error {
	p, err := s.prepareEvent(ev)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`
INSERT INTO analytics_events (
	event_name, user_id, session_key, source, template_id, job_id, meta_json, created_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
`, p.eventName, p.userID, p.sessionKey, p.source, p.templateID, p.jobID, p.metaJSON, p.createdAt)
	if err != nil {
		return fmt.Errorf("analytics: record server event %s failed: %w", p.eventName, err)
	}
	return nil
}

// LastSubmitTemplateForUser 查询注册用户最近一次 job_submit 使用的 template_id，供 order_paid 轻量模板归因。
func (s *Store) LastSubmitTemplateForUser(userID string) (string, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return "", nil
	}
	var tpl string
	err := s.db.QueryRow(`
SELECT template_id
FROM analytics_events
WHERE event_name = ? AND user_id = ? AND template_id != ''
ORDER BY created_at DESC, id DESC
LIMIT 1
`, EventJobSubmit, userID).Scan(&tpl)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("analytics: query last submit template failed: %w", err)
	}
	return tpl, nil
}

// JobSubmitSource 查询指定任务对应 job_submit 的渠道来源，供 job_done 继承（缺省回落 "web"）。
func (s *Store) JobSubmitSource(jobID string) (string, error) {
	jobID = strings.TrimSpace(jobID)
	if jobID == "" {
		return SourceWeb, nil
	}
	var src string
	err := s.db.QueryRow(`
SELECT source
FROM analytics_events
WHERE event_name = ? AND job_id = ?
ORDER BY created_at DESC, id DESC
LIMIT 1
`, EventJobSubmit, jobID).Scan(&src)
	if errors.Is(err, sql.ErrNoRows) {
		return SourceWeb, nil
	}
	if err != nil {
		return "", fmt.Errorf("analytics: query job submit source failed: %w", err)
	}
	if !IsValidSource(src) {
		return SourceWeb, nil
	}
	return src, nil
}

// QueryFunnel 按最近 days 天（夹紧至 [1, 90]，按 UTC+8 自然日对齐）聚合 7 步转化漏斗、分模板表现、每日趋势与渠道来源。
// 所有 SQL 查询严格串行且读完立即关闭 sql.Rows，确保共享单连接 MaxOpenConns(1) 零死锁。
func (s *Store) QueryFunnel(days int, now time.Time) (*FunnelReport, error) {
	days = clampFunnelDays(days)
	if now.IsZero() {
		now = s.now()
	}

	nowCST := now.In(beijingLoc)
	todayStartCST := time.Date(nowCST.Year(), nowCST.Month(), nowCST.Day(), 0, 0, 0, 0, beijingLoc)
	fromDayCST := todayStartCST.AddDate(0, 0, -(days - 1))
	toExclusiveCST := todayStartCST.AddDate(0, 0, 1)

	fromUnix := fromDayCST.UTC().Unix()
	toUnix := toExclusiveCST.UTC().Unix()

	steps, err := s.querySteps(fromUnix, toUnix)
	if err != nil {
		return nil, err
	}
	templates, err := s.queryTemplates(fromUnix, toUnix)
	if err != nil {
		return nil, err
	}
	daily, err := s.queryDaily(fromDayCST, days, fromUnix, toUnix)
	if err != nil {
		return nil, err
	}
	sources, err := s.querySources(fromUnix, toUnix)
	if err != nil {
		return nil, err
	}
	growth, err := s.queryGrowth(fromUnix, toUnix)
	if err != nil {
		return nil, err
	}

	return &FunnelReport{
		Days:        days,
		FromDay:     fromDayCST.Format("2006-01-02"),
		ToDay:       todayStartCST.Format("2006-01-02"),
		GeneratedAt: now.UTC().Truncate(time.Second),
		Steps:       steps,
		Templates:   templates,
		Daily:       daily,
		Sources:     sources,
		Growth:      growth,
	}, nil
}

func (s *Store) queryGrowth(fromUnix, toUnix int64) (*GrowthSummary, error) {
	var g GrowthSummary
	err := s.db.QueryRow(`
SELECT
	COALESCE(SUM(CASE WHEN event_name = ? THEN 1 ELSE 0 END), 0),
	COALESCE(SUM(CASE WHEN event_name = ? THEN 1 ELSE 0 END), 0),
	COALESCE(SUM(CASE WHEN event_name = ? THEN 1 ELSE 0 END), 0),
	COALESCE(SUM(CASE WHEN event_name = ? THEN 1 ELSE 0 END), 0)
FROM analytics_events
WHERE created_at >= ? AND created_at < ?
  AND event_name IN (?, ?, ?, ?)
`, EventShowcaseOpen, EventShowcaseCloneClick, EventPromoRedeem, EventPosterDownload,
		fromUnix, toUnix,
		EventShowcaseOpen, EventShowcaseCloneClick, EventPromoRedeem, EventPosterDownload,
	).Scan(&g.ShowcaseOpens, &g.ShowcaseCloneClicks, &g.PromoRedeems, &g.PosterDownloads)
	if err != nil {
		return nil, fmt.Errorf("analytics: query growth summary failed: %w", err)
	}
	return &g, nil
}

func (s *Store) querySteps(fromUnix, toUnix int64) ([]FunnelStep, error) {
	rows, err := s.db.Query(`
SELECT
    event_name,
    COUNT(*) AS cnt,
    COUNT(DISTINCT CASE
        WHEN user_id != '' THEN 'u:' || user_id
        WHEN session_key != '' THEN 's:' || session_key
        ELSE 'ev:' || CAST(id AS TEXT)
    END) AS distinct_actors
FROM analytics_events
WHERE created_at >= ? AND created_at < ?
  AND event_name IN (?, ?, ?, ?, ?, ?, ?)
GROUP BY event_name
`, fromUnix, toUnix,
		EventPageView, EventRecentLookup, EventJobSubmit, EventJobDone,
		EventShareOpen, EventRegister, EventOrderPaid,
	)
	if err != nil {
		return nil, fmt.Errorf("analytics: query funnel steps failed: %w", err)
	}
	defer rows.Close()

	type counts struct {
		count  int
		actors int
	}
	byEvent := make(map[string]counts, len(funnelStepsOrder))
	for rows.Next() {
		var (
			name   string
			cnt    int
			actors int
		)
		if err := rows.Scan(&name, &cnt, &actors); err != nil {
			return nil, fmt.Errorf("analytics: scan funnel step failed: %w", err)
		}
		byEvent[name] = counts{count: cnt, actors: actors}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("analytics: iterate funnel steps failed: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("analytics: close funnel steps rows failed: %w", err)
	}

	steps := make([]FunnelStep, len(funnelStepsOrder))
	for i, meta := range funnelStepsOrder {
		c := byEvent[meta.key]
		steps[i] = FunnelStep{
			Key:            meta.key,
			Label:          meta.label,
			Count:          c.count,
			DistinctActors: c.actors,
		}
	}

	firstActors := steps[0].DistinctActors
	for i := range steps {
		if i == 0 {
			if firstActors > 0 {
				steps[0].StepConversionRate = 1.0
				steps[0].TotalConversionRate = 1.0
			}
			continue
		}
		steps[i].StepConversionRate = roundRate(steps[i].DistinctActors, steps[i-1].DistinctActors)
		steps[i].TotalConversionRate = roundRate(steps[i].DistinctActors, firstActors)
	}
	return steps, nil
}

func (s *Store) queryTemplates(fromUnix, toUnix int64) ([]TemplatePerfItem, error) {
	rows, err := s.db.Query(`
SELECT
    template_id,
    SUM(CASE WHEN event_name = ? THEN 1 ELSE 0 END) AS submits,
    SUM(CASE WHEN event_name = ? THEN 1 ELSE 0 END) AS done,
    SUM(CASE WHEN event_name = ? THEN 1 ELSE 0 END) AS share_opens,
    SUM(CASE WHEN event_name = ? THEN 1 ELSE 0 END) AS paid_orders
FROM analytics_events
WHERE created_at >= ? AND created_at < ?
  AND template_id != ''
  AND event_name IN (?, ?, ?, ?)
GROUP BY template_id
ORDER BY submits DESC, done DESC, share_opens DESC, template_id ASC
`, EventJobSubmit, EventJobDone, EventShareOpen, EventOrderPaid,
		fromUnix, toUnix,
		EventJobSubmit, EventJobDone, EventShareOpen, EventOrderPaid,
	)
	if err != nil {
		return nil, fmt.Errorf("analytics: query template perf failed: %w", err)
	}
	defer rows.Close()

	items := make([]TemplatePerfItem, 0)
	for rows.Next() {
		var item TemplatePerfItem
		if err := rows.Scan(&item.TemplateID, &item.Submits, &item.Done, &item.ShareOpens, &item.PaidOrders); err != nil {
			return nil, fmt.Errorf("analytics: scan template perf failed: %w", err)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("analytics: iterate template perf failed: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("analytics: close template perf rows failed: %w", err)
	}
	return items, nil
}

func (s *Store) queryDaily(fromDayCST time.Time, days int, fromUnix, toUnix int64) ([]DailyBucket, error) {
	rows, err := s.db.Query(`
SELECT
    date(created_at + 28800, 'unixepoch') AS day_cst,
    SUM(CASE WHEN event_name = ? THEN 1 ELSE 0 END) AS page_views,
    SUM(CASE WHEN event_name = ? THEN 1 ELSE 0 END) AS recent_lookups,
    SUM(CASE WHEN event_name = ? THEN 1 ELSE 0 END) AS job_submits,
    SUM(CASE WHEN event_name = ? THEN 1 ELSE 0 END) AS job_done,
    SUM(CASE WHEN event_name = ? THEN 1 ELSE 0 END) AS share_opens,
    SUM(CASE WHEN event_name = ? THEN 1 ELSE 0 END) AS registers,
    SUM(CASE WHEN event_name = ? THEN 1 ELSE 0 END) AS paid_orders
FROM analytics_events
WHERE created_at >= ? AND created_at < ?
GROUP BY day_cst
ORDER BY day_cst ASC
`, EventPageView, EventRecentLookup, EventJobSubmit, EventJobDone,
		EventShareOpen, EventRegister, EventOrderPaid,
		fromUnix, toUnix,
	)
	if err != nil {
		return nil, fmt.Errorf("analytics: query daily buckets failed: %w", err)
	}
	defer rows.Close()

	byDay := make(map[string]DailyBucket, days)
	for rows.Next() {
		var b DailyBucket
		if err := rows.Scan(
			&b.Day,
			&b.PageViews,
			&b.RecentLookup,
			&b.JobSubmits,
			&b.JobDone,
			&b.ShareOpens,
			&b.Registers,
			&b.PaidOrders,
		); err != nil {
			return nil, fmt.Errorf("analytics: scan daily bucket failed: %w", err)
		}
		byDay[b.Day] = b
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("analytics: iterate daily buckets failed: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("analytics: close daily buckets rows failed: %w", err)
	}

	out := make([]DailyBucket, days)
	for i := 0; i < days; i++ {
		dayKey := fromDayCST.AddDate(0, 0, i).Format("2006-01-02")
		if existing, ok := byDay[dayKey]; ok {
			out[i] = existing
		} else {
			out[i] = DailyBucket{Day: dayKey}
		}
	}
	return out, nil
}

func (s *Store) querySources(fromUnix, toUnix int64) ([]SourceBreakdownItem, error) {
	rows, err := s.db.Query(`
SELECT
    source,
    COUNT(*) AS events,
    COUNT(DISTINCT CASE
        WHEN user_id != '' THEN 'u:' || user_id
        WHEN session_key != '' THEN 's:' || session_key
        ELSE 'ev:' || CAST(id AS TEXT)
    END) AS distinct_actors,
    SUM(CASE WHEN event_name = ? THEN 1 ELSE 0 END) AS job_submits,
    SUM(CASE WHEN event_name = ? THEN 1 ELSE 0 END) AS share_opens,
    SUM(CASE WHEN event_name = ? THEN 1 ELSE 0 END) AS paid_orders
FROM analytics_events
WHERE created_at >= ? AND created_at < ?
GROUP BY source
`, EventJobSubmit, EventShareOpen, EventOrderPaid, fromUnix, toUnix)
	if err != nil {
		return nil, fmt.Errorf("analytics: query source breakdown failed: %w", err)
	}
	defer rows.Close()

	bySource := make(map[string]SourceBreakdownItem, 3)
	for rows.Next() {
		var item SourceBreakdownItem
		if err := rows.Scan(
			&item.Source,
			&item.Events,
			&item.DistinctActors,
			&item.JobSubmits,
			&item.ShareOpens,
			&item.PaidOrders,
		); err != nil {
			return nil, fmt.Errorf("analytics: scan source breakdown failed: %w", err)
		}
		bySource[item.Source] = item
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("analytics: iterate source breakdown failed: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("analytics: close source breakdown rows failed: %w", err)
	}

	canonicalSources := []string{SourceWeb, SourceMiniprogram, SourceShare}
	out := make([]SourceBreakdownItem, 0, len(canonicalSources))
	for _, src := range canonicalSources {
		if item, ok := bySource[src]; ok {
			out = append(out, item)
		} else {
			out = append(out, SourceBreakdownItem{Source: src})
		}
	}
	return out, nil
}

// PruneOlderThan 删除早于 cutoff（created_at < cutoff.UTC().Unix()）的历史埋点记录并返回删除条数。
func (s *Store) PruneOlderThan(cutoff time.Time) (int64, error) {
	res, err := s.db.Exec(`DELETE FROM analytics_events WHERE created_at < ?`, cutoff.UTC().Unix())
	if err != nil {
		return 0, fmt.Errorf("analytics: prune older events failed: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("analytics: prune rows affected failed: %w", err)
	}
	return affected, nil
}

// StartPruner 运行后台过期埋点定时清理循环，随 ctx 取消优雅退出（与 payment.Service.StartReconciler 保持一致）。
// 当 RetentionDays <= 0 时不启用清理并立即返回。
func (s *Store) StartPruner(ctx context.Context, logger *slog.Logger) {
	if s == nil || s.cfg.RetentionDays <= 0 {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if logger == nil {
		logger = slog.Default()
	}

	runOnce := func() {
		cutoff := s.now().UTC().AddDate(0, 0, -s.cfg.RetentionDays)
		removed, err := s.PruneOlderThan(cutoff)
		if err != nil {
			logger.Warn("analytics prune failed", "error", err)
		} else if removed > 0 {
			logger.Info("analytics pruned expired events", "removed", removed, "retention_days", s.cfg.RetentionDays)
		}
	}

	runOnce()

	interval := s.cfg.PruneInterval
	if interval <= 0 {
		interval = DefaultPruneInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			runOnce()
		}
	}
}

func clampFunnelDays(days int) int {
	if days < minFunnelDays {
		return minFunnelDays
	}
	if days > maxFunnelDays {
		return maxFunnelDays
	}
	return days
}

func roundRate(num, den int) float64 {
	if den <= 0 || num <= 0 {
		return 0
	}
	return math.Round((float64(num)/float64(den))*10000) / 10000
}

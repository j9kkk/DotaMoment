package analytics

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func openTestDB(t *testing.T) *sql.DB {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "analytics_test.db")
	db, err := sql.Open("sqlite", dbPath+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

type mockIdentityProvider struct {
	caller CallerInfo
}

func (m mockIdentityProvider) Caller(_ *http.Request) CallerInfo {
	return m.caller
}

func TestConfigFromEnv(t *testing.T) {
	t.Setenv("ANALYTICS_RETENTION_DAYS", "")
	cfg := ConfigFromEnv()
	if cfg.RetentionDays != DefaultRetentionDays {
		t.Fatalf("expected default retention %d, got %d", DefaultRetentionDays, cfg.RetentionDays)
	}

	t.Setenv("ANALYTICS_RETENTION_DAYS", "0")
	cfg0 := ConfigFromEnv()
	if cfg0.RetentionDays != 0 {
		t.Fatalf("expected 0 retention to disable pruning, got %d", cfg0.RetentionDays)
	}

	t.Setenv("ANALYTICS_RETENTION_DAYS", "-5")
	cfgNeg := ConfigFromEnv()
	if cfgNeg.RetentionDays != DefaultRetentionDays {
		t.Fatalf("expected negative retention fallback to %d, got %d", DefaultRetentionDays, cfgNeg.RetentionDays)
	}
}

func TestIngestEventsValidationWhitelistAndIdentityProtection(t *testing.T) {
	db := openTestDB(t)
	store, err := NewStore(db, Config{RetentionDays: 90})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	doPost := func(caller CallerInfo, body string) *httptest.ResponseRecorder {
		h := NewHandlers(store, mockIdentityProvider{caller: caller}, true, false)
		mux := http.NewServeMux()
		h.Register(mux)
		req := httptest.NewRequest(http.MethodPost, "/api/analytics/events", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	// 1. 单对象上报返回 202，并自动使用 GuestID 兜底 session_key，且忽略客户端伪造 user_id
	rec := doPost(CallerInfo{GuestID: "gid_anon_1"}, `{"event_name":"page_view","user_id":"u_forged","source":"web"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("expected 202 for single event, got %d: %s", rec.Code, rec.Body.String())
	}
	var userID, sessKey string
	if err := db.QueryRow(`SELECT user_id, session_key FROM analytics_events ORDER BY id DESC LIMIT 1`).Scan(&userID, &sessKey); err != nil {
		t.Fatalf("query inserted event: %v", err)
	}
	if userID != "" || sessKey != "guest:gid_anon_1" {
		t.Fatalf("expected empty user_id and guest session fallback, got user_id=%q session_key=%q", userID, sessKey)
	}

	// 2. 已登录请求强制覆盖服务端 user_id，批量 20 条上限成功
	batch20 := make([]map[string]any, 0, 20)
	for i := 0; i < 20; i++ {
		batch20 = append(batch20, map[string]any{
			"event_name":  EventShareOpen,
			"user_id":     "u_spoofed",
			"session_key": "sess_1",
			"source":      SourceShare,
			"template_id": "douyin-headline-9x16",
			"job_id":      "job_123",
			"meta":        map[string]any{"idx": i},
		})
	}
	raw20, _ := json.Marshal(map[string]any{"events": batch20})
	rec = doPost(CallerInfo{UserID: "u_real_42", Role: "user", Authenticated: true}, string(raw20))
	if rec.Code != http.StatusAccepted || !strings.Contains(rec.Body.String(), `"accepted":20`) {
		t.Fatalf("expected 202 accepted=20, got %d: %s", rec.Code, rec.Body.String())
	}
	var realCount int
	if err := db.QueryRow(`SELECT COUNT(*) FROM analytics_events WHERE user_id = 'u_real_42'`).Scan(&realCount); err != nil {
		t.Fatalf("count real user events: %v", err)
	}
	if realCount != 20 {
		t.Fatalf("expected 20 rows attributed to u_real_42, got %d", realCount)
	}

	// 3. 批量 21 条拒绝 400
	batch21 := append(batch20, map[string]any{"event_name": EventPageView})
	raw21, _ := json.Marshal(map[string]any{"events": batch21})
	rec = doPost(CallerInfo{}, string(raw21))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for 21 events, got %d", rec.Code)
	}

	// 4. 非法事件名与伪造服务端保留事件一律返回 400 INVALID_EVENT
	for _, ev := range []string{"unknown_evt", EventJobSubmit, EventJobDone, EventRegister, EventOrderPaid} {
		rec = doPost(CallerInfo{}, `{"event_name":"`+ev+`"}`)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), CodeInvalidEvent) {
			t.Fatalf("expected 400 INVALID_EVENT for %q, got %d: %s", ev, rec.Code, rec.Body.String())
		}
	}

	// 5. meta > 2048 字节拒绝 400 META_TOO_LARGE
	bigMeta := `{"event_name":"page_view","meta":{"pad":"` + strings.Repeat("x", 2100) + `"}}`
	rec = doPost(CallerInfo{}, bigMeta)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), CodeMetaTooLarge) {
		t.Fatalf("expected 400 META_TOO_LARGE, got %d: %s", rec.Code, rec.Body.String())
	}

	// 6. 非法 source / 超长字段拒绝 400
	rec = doPost(CallerInfo{}, `{"event_name":"page_view","source":"tiktok"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid source, got %d", rec.Code)
	}
	rec = doPost(CallerInfo{}, `{"event_name":"page_view","session_key":"`+strings.Repeat("a", 65)+`"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for >64 session_key, got %d", rec.Code)
	}
}

func TestQueryFunnelDedupRatesTemplatesDailyCSTAndSources(t *testing.T) {
	db := openTestDB(t)
	store, err := NewStore(db, Config{RetentionDays: 90})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	// 基准时间：2026-12-19 14:00:00 UTC (= 2026-12-19 22:00:00 CST)
	now := time.Date(2026, 12, 19, 14, 0, 0, 0, time.UTC)

	// 空库查询：验证 0 分母无 NaN/Inf 且返回 7 步与 3 渠道
	emptyReport, err := store.QueryFunnel(7, now)
	if err != nil {
		t.Fatalf("empty QueryFunnel: %v", err)
	}
	if len(emptyReport.Steps) != 7 || len(emptyReport.Sources) != 3 || len(emptyReport.Daily) != 7 {
		t.Fatalf("unexpected empty report lengths: steps=%d sources=%d daily=%d",
			len(emptyReport.Steps), len(emptyReport.Sources), len(emptyReport.Daily))
	}
	for _, st := range emptyReport.Steps {
		if math.IsNaN(st.StepConversionRate) || math.IsInf(st.StepConversionRate, 0) ||
			math.IsNaN(st.TotalConversionRate) || math.IsInf(st.TotalConversionRate, 0) {
			t.Fatalf("NaN/Inf in empty funnel step: %+v", st)
		}
	}

	// 构造覆盖 UTC+8 跨日边界的数据：
	// - day1CST = 2026-12-18 23:30 CST = 2026-12-18 15:30 UTC
	// - day2CST = 2026-12-19 00:30 CST = 2026-12-18 16:30 UTC（验证按 UTC+8 归入 2026-12-19！）
	day18CST := time.Date(2026, 12, 18, 15, 30, 0, 0, time.UTC)
	day19CST := time.Date(2026, 12, 18, 16, 30, 0, 0, time.UTC)
	outOfWindow := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

	seed := []Event{
		// 窗口外事件（不应计入 7 天报表）
		{EventName: EventPageView, UserID: "u_old", Source: SourceWeb, CreatedAt: outOfWindow},

		// page_view：共 5 条，4 个独立 actor（u_1 重复 2 次折叠为 1；s_a 为 1；两条空 user_id+空 session_key 不折叠各算 1）
		{EventName: EventPageView, UserID: "u_1", SessionKey: "s_u1_a", Source: SourceWeb, CreatedAt: day18CST},
		{EventName: EventPageView, UserID: "u_1", SessionKey: "s_u1_b", Source: SourceWeb, CreatedAt: day19CST},
		{EventName: EventPageView, SessionKey: "s_a", Source: SourceMiniprogram, CreatedAt: day19CST},
		{EventName: EventPageView, Source: SourceWeb, CreatedAt: day19CST},
		{EventName: EventPageView, Source: SourceWeb, CreatedAt: day19CST},

		// recent_lookup：2 个独立 actor（u_1, s_a）
		{EventName: EventRecentLookup, UserID: "u_1", Source: SourceWeb, CreatedAt: day19CST},
		{EventName: EventRecentLookup, SessionKey: "s_a", Source: SourceMiniprogram, CreatedAt: day19CST},

		// job_submit：u_1 提交 2 次（tpl_a, tpl_b），guest:g_2 提交 1 次（tpl_a，验证 guest: 自动归入 session_key）
		{EventName: EventJobSubmit, UserID: "u_1", Source: SourceWeb, TemplateID: "tpl_a", JobID: "j1", CreatedAt: day18CST},
		{EventName: EventJobSubmit, UserID: "u_1", Source: SourceMiniprogram, TemplateID: "tpl_b", JobID: "j2", CreatedAt: day19CST},
		{EventName: EventJobSubmit, UserID: "guest:g_2", Source: SourceWeb, TemplateID: "tpl_a", JobID: "j3", CreatedAt: day19CST},

		// job_done：2 条（j1, j2）
		{EventName: EventJobDone, UserID: "u_1", Source: SourceWeb, TemplateID: "tpl_a", JobID: "j1", CreatedAt: day18CST},
		{EventName: EventJobDone, UserID: "u_1", Source: SourceMiniprogram, TemplateID: "tpl_b", JobID: "j2", CreatedAt: day19CST},

		// share_open：share 来源，1 个 actor
		{EventName: EventShareOpen, SessionKey: "s_share_1", Source: SourceShare, TemplateID: "tpl_a", JobID: "j1", CreatedAt: day19CST},

		// register：1 个 actor
		{EventName: EventRegister, UserID: "u_1", Source: SourceMiniprogram, CreatedAt: day19CST},

		// order_paid：u_1 成交 1 单归因 tpl_b
		{EventName: EventOrderPaid, UserID: "u_1", Source: SourceMiniprogram, TemplateID: "tpl_b", Meta: map[string]any{"order_no": "ord_1"}, CreatedAt: day19CST},
	}

	for _, ev := range seed {
		if err := store.RecordServerEvent(ev); err != nil {
			t.Fatalf("RecordServerEvent %s: %v", ev.EventName, err)
		}
	}

	// 验证 LastSubmitTemplateForUser & JobSubmitSource
	lastTpl, err := store.LastSubmitTemplateForUser("u_1")
	if err != nil || lastTpl != "tpl_b" {
		t.Fatalf("expected last submit template tpl_b, got %q err=%v", lastTpl, err)
	}
	j2Src, err := store.JobSubmitSource("j2")
	if err != nil || j2Src != SourceMiniprogram {
		t.Fatalf("expected j2 source miniprogram, got %q err=%v", j2Src, err)
	}
	missingSrc, err := store.JobSubmitSource("j_nonexistent")
	if err != nil || missingSrc != SourceWeb {
		t.Fatalf("expected fallback source web, got %q err=%v", missingSrc, err)
	}

	report, err := store.QueryFunnel(7, now)
	if err != nil {
		t.Fatalf("QueryFunnel: %v", err)
	}
	if report.Days != 7 || report.FromDay != "2026-12-13" || report.ToDay != "2026-12-19" {
		t.Fatalf("unexpected report window: days=%d from=%s to=%s", report.Days, report.FromDay, report.ToDay)
	}

	// 验证 7 步人数与转化率
	stepByKey := map[string]FunnelStep{}
	for _, st := range report.Steps {
		stepByKey[st.Key] = st
	}
	if pv := stepByKey[EventPageView]; pv.Count != 5 || pv.DistinctActors != 4 || pv.StepConversionRate != 1.0 || pv.TotalConversionRate != 1.0 {
		t.Fatalf("unexpected page_view step: %+v", pv)
	}
	if rl := stepByKey[EventRecentLookup]; rl.Count != 2 || rl.DistinctActors != 2 || rl.StepConversionRate != 0.5 || rl.TotalConversionRate != 0.5 {
		t.Fatalf("unexpected recent_lookup step: %+v", rl)
	}
	if js := stepByKey[EventJobSubmit]; js.Count != 3 || js.DistinctActors != 2 || js.StepConversionRate != 1.0 || js.TotalConversionRate != 0.5 {
		t.Fatalf("unexpected job_submit step: %+v", js)
	}
	if op := stepByKey[EventOrderPaid]; op.Count != 1 || op.DistinctActors != 1 || op.TotalConversionRate != 0.25 {
		t.Fatalf("unexpected order_paid step: %+v", op)
	}

	// 验证分模板表现（按 submits 降序：tpl_a=2, tpl_b=1）
	if len(report.Templates) != 2 || report.Templates[0].TemplateID != "tpl_a" ||
		report.Templates[0].Submits != 2 || report.Templates[0].Done != 1 || report.Templates[0].ShareOpens != 1 ||
		report.Templates[1].TemplateID != "tpl_b" || report.Templates[1].PaidOrders != 1 {
		t.Fatalf("unexpected templates breakdown: %+v", report.Templates)
	}

	// 验证 UTC+8 每日分桶：2026-12-18 有 1 个 page_view，2026-12-19 有 4 个 page_view
	dailyByDay := map[string]DailyBucket{}
	for _, d := range report.Daily {
		dailyByDay[d.Day] = d
	}
	if dailyByDay["2026-12-18"].PageViews != 1 || dailyByDay["2026-12-19"].PageViews != 4 {
		t.Fatalf("unexpected CST daily bucketing: 12-18=%+v 12-19=%+v", dailyByDay["2026-12-18"], dailyByDay["2026-12-19"])
	}

	// 验证渠道来源分布
	srcByName := map[string]SourceBreakdownItem{}
	for _, s := range report.Sources {
		srcByName[s.Source] = s
	}
	if srcByName[SourceWeb].JobSubmits != 2 || srcByName[SourceMiniprogram].PaidOrders != 1 || srcByName[SourceShare].ShareOpens != 1 {
		t.Fatalf("unexpected sources breakdown: %+v", report.Sources)
	}

	// 验证 days 夹紧（1..90）
	rMin, err := store.QueryFunnel(-10, now)
	if err != nil || rMin.Days != 1 || len(rMin.Daily) != 1 {
		t.Fatalf("expected days clamped to 1, got %+v err=%v", rMin, err)
	}
	rMax, err := store.QueryFunnel(365, now)
	if err != nil || rMax.Days != 90 || len(rMax.Daily) != 90 {
		t.Fatalf("expected days clamped to 90, got %+v err=%v", rMax, err)
	}
}

func TestPruneOlderThanAndStartPruner(t *testing.T) {
	db := openTestDB(t)
	baseNow := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	store, err := NewStore(db, Config{
		RetentionDays: 30,
		PruneInterval: 15 * time.Millisecond,
		NowFunc:       func() time.Time { return baseNow },
	})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	// 插入 2 条超期事件与 1 条窗口内事件
	for _, ts := range []time.Time{
		baseNow.AddDate(0, 0, -45),
		baseNow.AddDate(0, 0, -31),
		baseNow.AddDate(0, 0, -5),
	} {
		if err := store.RecordServerEvent(Event{EventName: EventPageView, CreatedAt: ts}); err != nil {
			t.Fatalf("seed prune event: %v", err)
		}
	}

	removed, err := store.PruneOlderThan(baseNow.AddDate(0, 0, -30))
	if err != nil || removed != 2 {
		t.Fatalf("expected 2 pruned rows, got removed=%d err=%v", removed, err)
	}
	var remaining int
	if err := db.QueryRow(`SELECT COUNT(*) FROM analytics_events`).Scan(&remaining); err != nil {
		t.Fatalf("count remaining: %v", err)
	}
	if remaining != 1 {
		t.Fatalf("expected 1 remaining event, got %d", remaining)
	}

	// 测试 StartPruner 后台循环自动清理并在 ctx 取消后优雅退出
	if err := store.RecordServerEvent(Event{EventName: EventPageView, CreatedAt: baseNow.AddDate(0, 0, -60)}); err != nil {
		t.Fatalf("seed expired for pruner: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		store.StartPruner(ctx, slog.New(slog.NewTextHandler(io.Discard, nil)))
		close(done)
	}()

	time.Sleep(40 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("StartPruner did not exit promptly after context cancel")
	}

	if err := db.QueryRow(`SELECT COUNT(*) FROM analytics_events`).Scan(&remaining); err != nil {
		t.Fatalf("count after StartPruner: %v", err)
	}
	if remaining != 1 {
		t.Fatalf("expected StartPruner to keep only 1 in-window row, got %d", remaining)
	}
}

func TestAdminFunnelAuthorizationGuardrails(t *testing.T) {
	db := openTestDB(t)
	store, err := NewStore(db, Config{RetentionDays: 90})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	callAdmin := func(authEnabled, adminDevOpen bool, caller CallerInfo, query string) *httptest.ResponseRecorder {
		h := NewHandlers(store, mockIdentityProvider{caller: caller}, authEnabled, adminDevOpen)
		mux := http.NewServeMux()
		h.Register(mux)
		req := httptest.NewRequest(http.MethodGet, "/api/admin/funnel"+query, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	// 未登录 -> 401
	rec := callAdmin(true, false, CallerInfo{}, "?days=7")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", rec.Code)
	}

	// AUTH_ENABLED=1 时强制忽略 ADMIN_DEV_OPEN=1 -> 401
	rec = callAdmin(true, true, CallerInfo{}, "?days=7")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 when authEnabled=true even with adminDevOpen=true, got %d", rec.Code)
	}

	// 普通登录用户 -> 403
	rec = callAdmin(true, false, CallerInfo{UserID: "u_1", Role: "user", Authenticated: true}, "?days=7")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin user, got %d", rec.Code)
	}

	// 管理员 -> 200，验证 days 夹紧与非法字符串回落 7
	adminCaller := CallerInfo{UserID: "u_admin", Role: "admin", Authenticated: true}
	rec = callAdmin(true, false, adminCaller, "?days=invalid")
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for admin, got %d: %s", rec.Code, rec.Body.String())
	}
	var report FunnelReport
	if err := json.Unmarshal(rec.Body.Bytes(), &report); err != nil {
		t.Fatalf("decode funnel report: %v", err)
	}
	if report.Days != 7 || len(report.Steps) != 7 {
		t.Fatalf("expected fallback days=7 with 7 steps, got days=%d steps=%d", report.Days, len(report.Steps))
	}

	rec = callAdmin(true, false, adminCaller, "?days=999")
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for clamped days, got %d", rec.Code)
	}
	var clamped FunnelReport
	_ = json.Unmarshal(rec.Body.Bytes(), &clamped)
	if clamped.Days != 90 {
		t.Fatalf("expected clamped days=90, got %d", clamped.Days)
	}

	// AUTH_ENABLED=0 && ADMIN_DEV_OPEN=1 -> 允许本地调试 200
	rec = callAdmin(false, true, CallerInfo{}, "?days=30")
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 when authEnabled=false && adminDevOpen=true, got %d", rec.Code)
	}
}

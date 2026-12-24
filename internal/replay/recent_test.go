package replay

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestHeroCNByID(t *testing.T) {
	cases := []struct {
		id   int
		want string
	}{
		{1, "敌法师"},
		{11, "影魔"},
		{76, "殁境神蚀者"},
		{114, "齐天大圣"},
		{131, "百戏大王"},
		{135, "破晓辰星"},
		{136, "玛西"},
		{137, "獸"},
		{138, "琼英碧灵"},
		{145, "凯"},
		{0, ""},
		{24, ""},
		{9999, ""},
	}
	for _, tc := range cases {
		if got := HeroCNByID(tc.id); got != tc.want {
			t.Errorf("HeroCNByID(%d) = %q, 期望 %q", tc.id, got, tc.want)
		}
	}
}

func TestRecentMatchesParsingAndExpiry(t *testing.T) {
	fixedNow := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	freshStart := fixedNow.Add(-3 * 24 * time.Hour).Unix()
	expiredStart := fixedNow.Add(-11 * 24 * time.Hour).Unix()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/players/170896543/matches" {
			t.Errorf("请求路径不符: %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("significant") != "0" || r.URL.Query().Get("limit") != "100" {
			t.Errorf("查询参数应包含 limit=100&significant=0（覆盖快速模式并预留过滤窗口），实际: %s", r.URL.RawQuery)
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{
				"match_id":    9001,
				"player_slot": 0, // Radiant
				"radiant_win": true,
				"hero_id":     114,
				"kills":       15,
				"deaths":      2,
				"assists":     10,
				"duration":    2400,
				"start_time":  freshStart,
				"game_mode":   22,
				"lobby_type":  7,
			},
			{
				"match_id":    9002,
				"player_slot": 128, // Dire
				"radiant_win": false,
				"hero_id":     145,
				"kills":       8,
				"deaths":      4,
				"assists":     12,
				"duration":    1900,
				"start_time":  expiredStart,
				"game_mode":   22,
				"lobby_type":  0,
			},
			{
				"match_id":    9003,
				"player_slot": 130, // Dire loss
				"radiant_win": true,
				"hero_id":     9999, // unknown hero
				"kills":       1,
				"deaths":      9,
				"assists":     3,
				"duration":    1500,
				"start_time":  freshStart,
				"game_mode":   23,
				"lobby_type":  0,
			},
		})
	}))
	defer srv.Close()

	c := &Client{
		BaseURL: srv.URL + "/api",
		HTTP:    srv.Client(),
		nowFunc: func() time.Time { return fixedNow },
	}
	got, err := c.RecentMatches(170896543)
	if err != nil {
		t.Fatalf("RecentMatches 失败: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("应返回 3 场，实际 %d", len(got))
	}

	if got[0].MatchID != 9001 || got[0].HeroCN != "齐天大圣" || !got[0].Win || got[0].ReplayExpired {
		t.Fatalf("第 1 场字段不符: %+v", got[0])
	}
	if got[0].Kills != 15 || got[0].Deaths != 2 || got[0].Assists != 10 || got[0].Duration != 2400 || got[0].GameMode != 22 || got[0].LobbyType != 7 {
		t.Fatalf("第 1 场 KDA/时长/模式不符: %+v", got[0])
	}

	if got[1].MatchID != 9002 || got[1].HeroCN != "凯" || !got[1].Win || !got[1].ReplayExpired || got[1].LobbyType != 0 {
		t.Fatalf("第 2 场（夜魇胜+超过10天过期）字段不符: %+v", got[1])
	}

	if got[2].MatchID != 9003 || got[2].HeroCN != "" || got[2].Win || got[2].ReplayExpired || got[2].GameMode != 23 || got[2].LobbyType != 0 {
		t.Fatalf("第 3 场（夜魇负+未知英雄）字段不符: %+v", got[2])
	}
}

func TestRecentMatchesFiltersModesAndCapsTo20(t *testing.T) {
	fixedNow := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	nowSec := fixedNow.Add(-time.Hour).Unix()

	// 构造混合对局：包含 25 场迷乱奇境活动局、自定义练习房、人机、单一征召、技能征召，
	// 以及 22 场允许展示的常规对战（天梯全选/随机征召/队长、普通全选/快速、勇士联赛、锦标赛）。
	var payload []map[string]any
	add := func(id int64, gm, lt int) {
		payload = append(payload, map[string]any{
			"match_id":    id,
			"player_slot": 0,
			"radiant_win": true,
			"hero_id":     35,
			"kills":       10,
			"deaths":      2,
			"assists":     8,
			"duration":    2000,
			"start_time":  nowSec,
			"game_mode":   gm,
			"lobby_type":  lt,
		})
	}
	// 25 场迷乱奇境（活动对战 game_mode=19, lobby_type=12）排在最前面
	for i := 0; i < 25; i++ {
		add(int64(99000-i), 19, 12)
	}
	// 其他应被过滤的模式 / 大厅
	add(98001, 22, 1)  // 自定义练习房
	add(98002, 22, 4)  // 人机合作
	add(98003, 22, 14) // 新手模式
	add(98004, 4, 0)   // 单一征召
	add(98005, 18, 0)  // 技能征召
	add(98006, 5, 0)   // 全随机
	add(98007, 15, 0)  // 自定义游廊
	add(98008, 0, 7)   // 未知模式

	// 22 场合法常规对战（期望仅返回前 20 场）
	validSpecs := [][2]int{
		{22, 7}, // 天梯全选
		{23, 0}, // 快速模式
		{3, 7},  // 天梯随机征召
		{2, 9},  // 勇士联赛队长模式
		{2, 2},  // 锦标赛队长模式
		{1, 0},  // 普通经典全选
		{22, 0}, // 普通全选
	}
	for i := 0; i < 22; i++ {
		spec := validSpecs[i%len(validSpecs)]
		add(int64(91000-i), spec[0], spec[1])
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(payload)
	}))
	defer srv.Close()

	c := &Client{
		BaseURL: srv.URL + "/api",
		HTTP:    srv.Client(),
		nowFunc: func() time.Time { return fixedNow },
	}
	got, err := c.RecentMatches(172287252)
	if err != nil {
		t.Fatalf("RecentMatches 失败: %v", err)
	}
	if len(got) != 20 {
		t.Fatalf("过滤后应截断返回 20 场，实际 %d 场", len(got))
	}
	if got[0].MatchID != 91000 || got[0].GameMode != 22 || got[0].LobbyType != 7 {
		t.Fatalf("首场应为 91000（天梯全选），实际 %+v", got[0])
	}
	if got[19].MatchID != 90981 {
		t.Fatalf("第 20 场应为 90981，实际 %+v", got[19])
	}
	for _, m := range got {
		if !IsSupportedRecentMatch(m.GameMode, m.LobbyType) {
			t.Fatalf("返回结果混入了不支持的模式: %+v", m)
		}
	}
}

func TestRecentMatchesEvictsLegacyUnsupportedSQLiteCache(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy_cache.db")
	cache, err := OpenCache(dbPath)
	if err != nil {
		t.Fatalf("OpenCache 失败: %v", err)
	}
	defer cache.Close()

	fixedNow := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	legacyPayload, _ := json.Marshal([]RecentMatch{
		{MatchID: 9163804669, HeroID: 35, HeroCN: "狙击手", GameMode: 19, LobbyType: 0, StartTime: fixedNow.Add(-time.Hour).Unix()},
	})
	if err := cache.Set(recentCacheKey(172287252), legacyPayload, fixedNow.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"match_id": 9135204570, "player_slot": 0, "radiant_win": true, "hero_id": 35, "game_mode": 23, "lobby_type": 0, "start_time": fixedNow.Add(-2 * time.Hour).Unix()},
		})
	}))
	defer srv.Close()

	c := &Client{BaseURL: srv.URL + "/api", HTTP: srv.Client(), nowFunc: func() time.Time { return fixedNow }}
	c.SetCache(cache)

	got, err := c.RecentMatches(172287252)
	if err != nil {
		t.Fatalf("RecentMatches 失败: %v", err)
	}
	if len(got) != 1 || got[0].MatchID != 9135204570 || got[0].GameMode != 23 {
		t.Fatalf("应忽略含活动局的旧缓存并重拉合法对局，实际 %+v", got)
	}
}

func TestRecentMatchesCacheAndExpiry(t *testing.T) {
	var (
		mu       sync.Mutex
		calls    int
		clockNow = time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		n := calls
		mu.Unlock()
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{
				"match_id":    int64(1000 + n),
				"player_slot": 1,
				"radiant_win": true,
				"hero_id":     11,
				"game_mode":   22,
				"lobby_type":  7,
				"start_time":  clockNow.Add(-time.Hour).Unix(),
			},
		})
	}))
	defer srv.Close()

	c := &Client{
		BaseURL: srv.URL + "/api",
		HTTP:    srv.Client(),
		nowFunc: func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			return clockNow
		},
	}

	first, err := c.RecentMatches(12345)
	if err != nil {
		t.Fatalf("首次查询失败: %v", err)
	}
	if len(first) != 1 || first[0].MatchID != 1001 {
		t.Fatalf("首次结果不符: %+v", first)
	}
	// 修改返回切片不能污染缓存。
	first[0].HeroCN = "污染"

	// 30 秒内命中缓存，不重复请求 OpenDota。
	mu.Lock()
	clockNow = clockNow.Add(30 * time.Second)
	mu.Unlock()

	second, err := c.RecentMatches(12345)
	if err != nil {
		t.Fatalf("二次查询失败: %v", err)
	}
	if len(second) != 1 || second[0].MatchID != 1001 || second[0].HeroCN != "影魔" {
		t.Fatalf("缓存结果被污染或未命中: %+v", second)
	}
	mu.Lock()
	gotCalls := calls
	mu.Unlock()
	if gotCalls != 1 {
		t.Fatalf("60 秒内应命中缓存仅请求 1 次，实际 %d 次", gotCalls)
	}

	// 超过 60 秒后缓存失效，重新请求上游。
	mu.Lock()
	clockNow = clockNow.Add(31 * time.Second)
	mu.Unlock()

	third, err := c.RecentMatches(12345)
	if err != nil {
		t.Fatalf("过期后查询失败: %v", err)
	}
	if len(third) != 1 || third[0].MatchID != 1002 {
		t.Fatalf("过期后应拿到新数据: %+v", third)
	}
	mu.Lock()
	gotCalls = calls
	mu.Unlock()
	if gotCalls != 2 {
		t.Fatalf("缓存过期后应请求 2 次，实际 %d 次", gotCalls)
	}
}

func TestRecentMatchesEmptyAndErrorsNotCached(t *testing.T) {
	var (
		mu    sync.Mutex
		calls int
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		n := calls
		mu.Unlock()
		if n == 1 {
			http.Error(w, "rate limited", http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte("[]"))
	}))
	defer srv.Close()

	c := &Client{BaseURL: srv.URL + "/api", HTTP: srv.Client()}

	if _, err := c.RecentMatches(0); err == nil {
		t.Fatal("steam32_id=0 应报错")
	}

	if _, err := c.RecentMatches(777); err == nil {
		t.Fatal("上游 429 应返回错误")
	}
	// 错误不应被缓存，下一次应重新请求并拿到空数组。
	got, err := c.RecentMatches(777)
	if err != nil {
		t.Fatalf("二次查询应成功，实际 %v", err)
	}
	if got == nil || len(got) != 0 {
		t.Fatalf("空结果应为非 nil 空切片，实际 %#v", got)
	}
	raw, err := json.Marshal(got)
	if err != nil || string(raw) != "[]" {
		t.Fatalf("空列表应序列化为 []，实际 %q err=%v", raw, err)
	}
}

func TestPlayerProfileAndRefreshInvalidatesCache(t *testing.T) {
	var (
		mu         sync.Mutex
		matchCalls int
		refreshed  bool
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/players/172287252/matches":
			if r.URL.Query().Get("significant") != "0" {
				t.Errorf("应携带 significant=0，实际 %q", r.URL.RawQuery)
			}
			mu.Lock()
			matchCalls++
			n := matchCalls
			mu.Unlock()
			if n == 1 {
				_, _ = w.Write([]byte("[]"))
				return
			}
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"match_id": 99001, "player_slot": 0, "radiant_win": true, "hero_id": 74, "game_mode": 23, "lobby_type": 0, "kills": 12, "deaths": 1, "assists": 9, "duration": 1200, "start_time": time.Now().Unix()},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/players/172287252":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"profile": map[string]any{
					"account_id":     172287252,
					"personaname":    "祈求者",
					"fh_unavailable": true,
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/players/172287252/refresh":
			mu.Lock()
			refreshed = true
			mu.Unlock()
			_, _ = w.Write([]byte("{}"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := &Client{BaseURL: srv.URL + "/api", HTTP: srv.Client()}

	got1, err := c.RecentMatches(172287252)
	if err != nil || len(got1) != 0 {
		t.Fatalf("首次应返回空列表: len=%d err=%v", len(got1), err)
	}
	prof, err := c.PlayerProfileContext(context.Background(), 172287252)
	if err != nil || prof == nil || prof.PersonaName != "祈求者" || !prof.HistoryUnavailable {
		t.Fatalf("玩家档案解析不符: prof=%+v err=%v", prof, err)
	}
	if err := c.RefreshPlayerContext(context.Background(), 172287252); err != nil {
		t.Fatalf("RefreshPlayerContext 失败: %v", err)
	}
	mu.Lock()
	wasRefreshed := refreshed
	mu.Unlock()
	if !wasRefreshed {
		t.Fatal("应触发 POST /players/172287252/refresh")
	}
	// Refresh 必须清掉空缓存，再次查询应立刻拿到新对局（含快速模式 game_mode=23）。
	got2, err := c.RecentMatches(172287252)
	if err != nil || len(got2) != 1 || got2[0].GameMode != 23 || got2[0].HeroCN != "祈求者" {
		t.Fatalf("刷新后重查不符: got=%+v err=%v", got2, err)
	}
}

func TestRecentMatchesSQLitePersistenceAndRefreshEviction(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "recent_cache.db")
	fixedNow := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)

	var (
		mu            sync.Mutex
		matchCalls    int
		refreshAPIKey string
		profileAPIKey string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/players/555/matches":
			mu.Lock()
			matchCalls++
			n := matchCalls
			mu.Unlock()
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"match_id":    int64(5000 + n),
					"player_slot": 0,
					"radiant_win": true,
					"hero_id":     11,
					"game_mode":   22,
					"lobby_type":  7,
					"start_time":  fixedNow.Add(-time.Hour).Unix(),
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/players/556/matches":
			_, _ = w.Write([]byte("[]"))
		case r.Method == http.MethodGet && r.URL.Path == "/api/players/555":
			mu.Lock()
			profileAPIKey = r.URL.Query().Get("api_key")
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"profile": map[string]any{"account_id": 555, "personaname": "SF"}})
		case r.Method == http.MethodPost && r.URL.Path == "/api/players/555/refresh":
			mu.Lock()
			refreshAPIKey = r.URL.Query().Get("api_key")
			mu.Unlock()
			_, _ = w.Write([]byte("{}"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cache1, err := OpenCache(dbPath)
	if err != nil {
		t.Fatalf("OpenCache 失败: %v", err)
	}
	c1 := &Client{
		BaseURL: srv.URL + "/api",
		HTTP:    srv.Client(),
		APIKey:  "my-recent-key",
		nowFunc: func() time.Time { return fixedNow },
	}
	c1.SetCache(cache1)

	got1, err := c1.RecentMatches(555)
	if err != nil || len(got1) != 1 || got1[0].MatchID != 5001 {
		t.Fatalf("首次查询不符: got=%+v err=%v", got1, err)
	}
	// 空结果绝不写入持久化缓存。
	empty, err := c1.RecentMatches(556)
	if err != nil || len(empty) != 0 {
		t.Fatalf("空结果查询不符: got=%+v err=%v", empty, err)
	}
	if _, ok, err := cache1.Get(recentCacheKey(556), fixedNow); err != nil || ok {
		t.Fatalf("空结果不应写入 SQLite 缓存: ok=%v err=%v", ok, err)
	}
	if err := cache1.Close(); err != nil {
		t.Fatal(err)
	}

	// 重启后用新 Client 打开同一个 SQLite 缓存：应直接命中缓存（不触发第 2 次 HTTP）。
	cache2, err := OpenCache(dbPath)
	if err != nil {
		t.Fatalf("重启 OpenCache 失败: %v", err)
	}
	defer cache2.Close()

	c2 := &Client{
		BaseURL: srv.URL + "/api",
		HTTP:    srv.Client(),
		APIKey:  "my-recent-key",
		nowFunc: func() time.Time { return fixedNow.Add(30 * time.Second) },
	}
	c2.SetCache(cache2)

	got2, err := c2.RecentMatches(555)
	if err != nil || len(got2) != 1 || got2[0].MatchID != 5001 {
		t.Fatalf("重启后应命中 SQLite 缓存: got=%+v err=%v", got2, err)
	}
	mu.Lock()
	callsBeforeRefresh := matchCalls
	mu.Unlock()
	if callsBeforeRefresh != 1 {
		t.Fatalf("重启命中缓存不应再请求上游，实际 %d 次", callsBeforeRefresh)
	}

	// 顺带验证 PlayerProfileContext 与 RefreshPlayerContext 都携带 APIKey，且 Refresh 同步清掉 SQLite 缓存。
	if _, err := c2.PlayerProfileContext(context.Background(), 555); err != nil {
		t.Fatalf("PlayerProfileContext 失败: %v", err)
	}
	if err := c2.RefreshPlayerContext(context.Background(), 555); err != nil {
		t.Fatalf("RefreshPlayerContext 失败: %v", err)
	}
	mu.Lock()
	gotProfKey, gotRefKey := profileAPIKey, refreshAPIKey
	mu.Unlock()
	if gotProfKey != "my-recent-key" || gotRefKey != "my-recent-key" {
		t.Fatalf("profile/refresh 应携带 api_key: profile=%q refresh=%q", gotProfKey, gotRefKey)
	}
	if _, _, ok, err := cache2.GetStale(recentCacheKey(555), fixedNow.Add(30*time.Second), 30*time.Minute); err != nil || ok {
		t.Fatalf("RefreshPlayerContext 后 SQLite 缓存应已删除: ok=%v err=%v", ok, err)
	}

	got3, err := c2.RecentMatches(555)
	if err != nil || len(got3) != 1 || got3[0].MatchID != 5002 {
		t.Fatalf("Refresh 后应重新拉取最新数据 5002: got=%+v err=%v", got3, err)
	}
}

func TestRecentMatches429StaleCacheGraceFallback(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "stale_cache.db")
	cache, err := OpenCache(dbPath)
	if err != nil {
		t.Fatalf("OpenCache 失败: %v", err)
	}
	defer cache.Close()

	var (
		mu       sync.Mutex
		mode     = "ok"
		clockNow = time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	)
	nowFn := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return clockNow
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		cur := mode
		mu.Unlock()
		switch cur {
		case "ok":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"match_id":    77001,
					"player_slot": 0,
					"radiant_win": true,
					"hero_id":     74,
					"game_mode":   22,
					"lobby_type":  7,
					"start_time":  clockNow.Add(-time.Hour).Unix(),
				},
			})
		case "429":
			http.Error(w, "rate limited", http.StatusTooManyRequests)
		case "500":
			http.Error(w, "upstream 500", http.StatusInternalServerError)
		}
	}))
	defer srv.Close()

	c := &Client{
		BaseURL: srv.URL + "/api",
		HTTP:    srv.Client(),
		nowFunc: nowFn,
	}
	c.SetCache(cache)

	// T=0: 首次拉取成功并写入内存与 SQLite（60s TTL）。
	m0, stale0, err := c.RecentMatchesWithMeta(context.Background(), 888)
	if err != nil || stale0 || len(m0) != 1 || m0[0].MatchID != 77001 {
		t.Fatalf("首次查询应命中上游且非陈旧: m=%+v stale=%v err=%v", m0, stale0, err)
	}

	// T=+90s（已过 60s TTL，但在 30 分钟宽限期内），上游 429：应降级返回陈旧缓存且 stale=true。
	mu.Lock()
	clockNow = clockNow.Add(90 * time.Second)
	mode = "429"
	mu.Unlock()

	m1, stale1, err := c.RecentMatchesWithMeta(context.Background(), 888)
	if err != nil || !stale1 || len(m1) != 1 || m1[0].MatchID != 77001 {
		t.Fatalf("429 且在宽限期内应降级返回陈旧缓存: m=%+v stale=%v err=%v", m1, stale1, err)
	}

	// 模拟进程重启（空内存缓存），但 SQLite 仍有宽限期内陈旧缓存 + 上游 429：同样应降级成功。
	cRestarted := &Client{
		BaseURL: srv.URL + "/api",
		HTTP:    srv.Client(),
		nowFunc: nowFn,
	}
	cRestarted.SetCache(cache)
	m2, stale2, err := cRestarted.RecentMatchesWithMeta(context.Background(), 888)
	if err != nil || !stale2 || len(m2) != 1 || m2[0].MatchID != 77001 {
		t.Fatalf("重启后 429 宽限期内应从 SQLite 降级返回: m=%+v stale=%v err=%v", m2, stale2, err)
	}

	// 非 429 的 500 错误不走 429 陈旧降级，应直接返回错误（且不匹配 ErrRateLimited）。
	mu.Lock()
	mode = "500"
	mu.Unlock()
	if _, _, err := c.RecentMatchesWithMeta(context.Background(), 888); err == nil || errors.Is(err, ErrRateLimited) {
		t.Fatalf("500 应直接返回非限流错误，实际 %v", err)
	}

	// 超过 30 分钟宽限期（过期后 +31m），上游 429 应返回 ErrRateLimited。
	mu.Lock()
	clockNow = time.Date(2026, 6, 15, 12, 32, 0, 0, time.UTC)
	mode = "429"
	mu.Unlock()
	if _, _, err := c.RecentMatchesWithMeta(context.Background(), 888); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("超出 30 分钟宽限期遇到 429 应返回 ErrRateLimited，实际 %v", err)
	}
}

func TestRecentMatchesFromEnvUses120sTTLAndAPIKey(t *testing.T) {
	t.Setenv("OPENDOTA_API_KEY", "env-key-123")
	t.Setenv("OPENDOTA_RECENT_CACHE_TTL_SEC", "")

	var (
		mu       sync.Mutex
		calls    int
		seenKey  string
		clockNow = time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		seenKey = r.URL.Query().Get("api_key")
		n := calls
		mu.Unlock()
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"match_id": int64(2000 + n), "player_slot": 0, "radiant_win": true, "hero_id": 1, "game_mode": 22, "lobby_type": 7, "start_time": clockNow.Add(-time.Hour).Unix()},
		})
	}))
	defer srv.Close()

	c := NewClientFromEnv()
	c.BaseURL = srv.URL + "/api"
	c.HTTP = srv.Client()
	c.nowFunc = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return clockNow
	}

	if _, err := c.RecentMatches(321); err != nil {
		t.Fatalf("首次查询失败: %v", err)
	}
	if seenKey != "env-key-123" {
		t.Fatalf("未附加 OPENDOTA_API_KEY: got %q", seenKey)
	}

	// +90s 仍在 NewClientFromEnv 默认 120s TTL 内，应命中缓存。
	mu.Lock()
	clockNow = clockNow.Add(90 * time.Second)
	mu.Unlock()
	if _, err := c.RecentMatches(321); err != nil {
		t.Fatalf("90s 查询失败: %v", err)
	}
	if calls != 1 {
		t.Fatalf("120s TTL 内应命中缓存仅请求 1 次，实际 %d", calls)
	}

	// +121s 超出 120s TTL，重新请求上游。
	mu.Lock()
	clockNow = clockNow.Add(31 * time.Second)
	mu.Unlock()
	if _, err := c.RecentMatches(321); err != nil {
		t.Fatalf("121s 查询失败: %v", err)
	}
	if calls != 2 {
		t.Fatalf("120s 过期后应请求 2 次，实际 %d", calls)
	}
}

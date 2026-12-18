package replay

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
		if r.URL.Query().Get("significant") != "0" || r.URL.Query().Get("limit") != "20" {
			t.Errorf("查询参数应包含 limit=20&significant=0（覆盖快速模式 Turbo），实际: %s", r.URL.RawQuery)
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
	if got[0].Kills != 15 || got[0].Deaths != 2 || got[0].Assists != 10 || got[0].Duration != 2400 || got[0].GameMode != 22 {
		t.Fatalf("第 1 场 KDA/时长不符: %+v", got[0])
	}

	if got[1].MatchID != 9002 || got[1].HeroCN != "凯" || !got[1].Win || !got[1].ReplayExpired {
		t.Fatalf("第 2 场（夜魇胜+超过10天过期）字段不符: %+v", got[1])
	}

	if got[2].MatchID != 9003 || got[2].HeroCN != "" || got[2].Win || got[2].ReplayExpired {
		t.Fatalf("第 3 场（夜魇负+未知英雄）字段不符: %+v", got[2])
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
		mu          sync.Mutex
		matchCalls  int
		refreshed   bool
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
				{"match_id": 99001, "player_slot": 0, "radiant_win": true, "hero_id": 74, "game_mode": 23, "kills": 12, "deaths": 1, "assists": 9, "duration": 1200, "start_time": time.Now().Unix()},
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

package analyzer

import (
	"encoding/json"
	"testing"
)

func TestHighlightsJSONBackwardCompatible(t *testing.T) {
	// 仅填旧字段时，新增字段必须因 omitempty 被省略。
	legacy := &Highlights{
		MatchID:    1001,
		Steam32ID:  2002,
		PlayerSlot: 0,
		HeroName:   "npc_dota_hero_antimage",
		TickRate:   30,
		ReplayURL:  "http://example.com/1001.dem.bz2",
		Clips:      []Clip{},
	}
	raw, err := legacy.JSON()
	if err != nil {
		t.Fatalf("JSON 序列化失败: %v", err)
	}
	var m map[string]interface{}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("反序列化失败: %v", err)
	}
	for _, omitted := range []string{"hero_cn", "kills", "deaths", "assists", "win", "match_duration_sec"} {
		if _, exists := m[omitted]; exists {
			t.Fatalf("零值字段 %q 不应出现在 JSON 中: %s", omitted, string(raw))
		}
	}

	// 填写新字段（含 win=false）时必须准确序列化。
	loss := false
	v2 := &Highlights{
		MatchID:          1001,
		Steam32ID:        2002,
		PlayerSlot:       128,
		HeroName:         "npc_dota_hero_ringmaster",
		HeroCN:           "百戏大王",
		Kills:            14,
		Deaths:           3,
		Assists:          19,
		Win:              &loss,
		MatchDurationSec: 2345.67,
		TickRate:         30,
		ReplayURL:        "http://example.com/1001.dem.bz2",
		Clips:            []Clip{},
	}
	raw2, err := v2.JSON()
	if err != nil {
		t.Fatalf("v2 JSON 序列化失败: %v", err)
	}
	var decoded Highlights
	if err := json.Unmarshal(raw2, &decoded); err != nil {
		t.Fatalf("v2 反序列化失败: %v", err)
	}
	if decoded.HeroCN != "百戏大王" || decoded.Kills != 14 || decoded.Deaths != 3 || decoded.Assists != 19 {
		t.Fatalf("战绩摘要字段不符: %+v", decoded)
	}
	if decoded.Win == nil || *decoded.Win != false {
		t.Fatalf("Win 应为 false，实际 %v", decoded.Win)
	}
	if !almost(decoded.MatchDurationSec, 2345.67) {
		t.Fatalf("MatchDurationSec = %v，期望 2345.67", decoded.MatchDurationSec)
	}
}

func TestTeamfightEvents(t *testing.T) {
	cases := []struct {
		name   string
		deaths []CombatDeath
		want   []Event
	}{
		{
			name: "18秒内3敌阵亡且参与2次触发团战",
			deaths: []CombatDeath{
				{Sec: 100, Victim: "a", TargetParticipated: true},
				{Sec: 106, Victim: "b", TargetParticipated: false},
				{Sec: 112, Victim: "c", TargetParticipated: true},
			},
			want: []Event{{Type: TypeTeamfight, StartSec: 100, EndSec: 112}},
		},
		{
			name: "仅参与1次不触发团战",
			deaths: []CombatDeath{
				{Sec: 100, Victim: "a", TargetParticipated: true},
				{Sec: 105, Victim: "b", TargetParticipated: false},
				{Sec: 110, Victim: "c", TargetParticipated: false},
			},
			want: nil,
		},
		{
			name: "仅2名敌方阵亡不触发团战",
			deaths: []CombatDeath{
				{Sec: 100, Victim: "a", TargetParticipated: true},
				{Sec: 105, Victim: "b", TargetParticipated: true},
			},
			want: nil,
		},
		{
			name: "刚好18秒跨度触发团战",
			deaths: []CombatDeath{
				{Sec: 200, Victim: "a", TargetParticipated: true},
				{Sec: 209, Victim: "b", TargetParticipated: true},
				{Sec: 218, Victim: "c", TargetParticipated: false},
			},
			want: []Event{{Type: TypeTeamfight, StartSec: 200, EndSec: 218}},
		},
		{
			name: "超过18秒跨度不触发",
			deaths: []CombatDeath{
				{Sec: 200, Victim: "a", TargetParticipated: true},
				{Sec: 212, Victim: "b", TargetParticipated: true},
				{Sec: 225, Victim: "c", TargetParticipated: true},
			},
			want: nil,
		},
		{
			name: "连续重叠达标窗口合并为单次团战",
			deaths: []CombatDeath{
				{Sec: 100, Victim: "a", TargetParticipated: true},
				{Sec: 105, Victim: "b", TargetParticipated: true},
				{Sec: 110, Victim: "c", TargetParticipated: false},
				{Sec: 120, Victim: "d", TargetParticipated: true},
			},
			want: []Event{{Type: TypeTeamfight, StartSec: 100, EndSec: 120}},
		},
		{
			name: "乱序输入与两波独立团战",
			deaths: []CombatDeath{
				{Sec: 510, Victim: "e", TargetParticipated: true},
				{Sec: 108, Victim: "c", TargetParticipated: true},
				{Sec: 500, Victim: "d", TargetParticipated: true},
				{Sec: 100, Victim: "a", TargetParticipated: true},
				{Sec: 505, Victim: "f", TargetParticipated: false},
				{Sec: 104, Victim: "b", TargetParticipated: false},
			},
			want: []Event{
				{Type: TypeTeamfight, StartSec: 100, EndSec: 108},
				{Type: TypeTeamfight, StartSec: 500, EndSec: 510},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := TeamfightEvents(tc.deaths)
			if len(got) != len(tc.want) {
				t.Fatalf("事件数 %d，期望 %d (%+v)", len(got), len(tc.want), got)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("事件 %d = %+v，期望 %+v", i, got[i], tc.want[i])
				}
			}
		})
	}
}

func TestGodlikeEvents(t *testing.T) {
	// 连续 10 杀未死：只在第 9 杀触发一次超神。
	kills10 := []float64{100, 150, 200, 250, 300, 350, 400, 450, 500, 550}
	got := GodlikeEvents(kills10, nil, nil, nil)
	if len(got) != 1 || got[0].Type != TypeGodlike || !almost(got[0].StartSec, 500) || !almost(got[0].EndSec, 500) {
		t.Fatalf("10 连杀应在 500s 触发一次超神，实际 %+v", got)
	}

	// 第 8 杀后阵亡，再拿 9 杀才触发超神。
	kills17 := []float64{
		10, 20, 30, 40, 50, 60, 70, 80, // 8 杀
		110, 120, 130, 140, 150, 160, 170, 180, 190, // 死后 9 杀
	}
	got = GodlikeEvents(kills17, []float64{95}, nil, nil)
	if len(got) != 1 || !almost(got[0].StartSec, 190) {
		t.Fatalf("死亡重置后应在 190s 触发超神，实际 %+v", got)
	}

	// 引擎 KILLSTREAK 与击杀日志 2 秒内去重；同时支持终结敌方 >=9 连杀。
	got = GodlikeEvents(
		kills10[:9],
		nil,
		[]KillstreakRecord{{Sec: 500.4, Streak: 9}},
		[]KillstreakRecord{{Sec: 800, Streak: 8}, {Sec: 900, Streak: 10}},
	)
	if len(got) != 2 || !almost(got[0].StartSec, 500) || !almost(got[1].StartSec, 900) {
		t.Fatalf("期望 [500, 900] 两次超神/终结事件，实际 %+v", got)
	}
}

func TestDoubleKillFallbackInBuildClips(t *testing.T) {
	t.Run("无高分事件时保留最多2段最优双杀", func(t *testing.T) {
		events := []Event{
			{Type: TypeDoubleKill, StartSec: 100, EndSec: 112}, // 间隔 12s
			{Type: TypeDoubleKill, StartSec: 300, EndSec: 303}, // 间隔 3s（最紧凑）
			{Type: TypeDoubleKill, StartSec: 600, EndSec: 606}, // 间隔 6s（次紧凑）
		}
		clips := BuildClips(events, 30, 0)
		if len(clips) != 2 {
			t.Fatalf("期望保留 2 段双杀，实际 %d: %+v", len(clips), clips)
		}
		if clips[0].Type != TypeDoubleKill || clips[0].Label != LabelDoubleKill || clips[0].Score != 25 {
			t.Fatalf("clip-1 字段不符: %+v", clips[0])
		}
		// 应保留 300..303（展开 290..308）与 600..606（展开 590..611），并按时间序排列。
		if !almost(clips[0].StartSec, 290) || !almost(clips[1].StartSec, 590) {
			t.Fatalf("应择优保留 300s 与 600s 双杀，实际 %+v", clips)
		}
		if clips[0].ID != "clip-1" || clips[1].ID != "clip-2" {
			t.Fatalf("编号不符: %+v", clips)
		}
	})

	t.Run("仅有1段高分事件时补足1段双杀", func(t *testing.T) {
		events := []Event{
			{Type: TypeTripleKill, StartSec: 200, EndSec: 215},
			{Type: TypeDoubleKill, StartSec: 500, EndSec: 510},
			{Type: TypeDoubleKill, StartSec: 800, EndSec: 802},
		}
		clips := BuildClips(events, 30, 0)
		if len(clips) != 2 {
			t.Fatalf("期望 1 三杀 + 1 双杀 = 2 段，实际 %d: %+v", len(clips), clips)
		}
		if clips[0].Type != TypeTripleKill || clips[1].Type != TypeDoubleKill {
			t.Fatalf("片段类型不符: %+v", clips)
		}
		if !almost(clips[1].StartSec, 790) {
			t.Fatalf("应选间隔更紧凑的 800s 双杀，实际 %+v", clips[1])
		}
	})

	t.Run("高分事件>=2段时不保留双杀", func(t *testing.T) {
		events := []Event{
			{Type: TypeTripleKill, StartSec: 100, EndSec: 115}, // score 50
			{Type: TypeTeamfight, StartSec: 300, EndSec: 312},  // score 45
			{Type: TypeDoubleKill, StartSec: 600, EndSec: 604}, // score 25
		}
		clips := BuildClips(events, 30, 0)
		if len(clips) != 2 {
			t.Fatalf("高分>=2段时不应保留双杀，实际 %d: %+v", len(clips), clips)
		}
		for _, c := range clips {
			if c.Type == TypeDoubleKill {
				t.Fatalf("不应包含双杀: %+v", clips)
			}
		}
	})

	t.Run("与主片段重叠的双杀不占用兜底名额", func(t *testing.T) {
		events := []Event{
			{Type: TypeTeamfight, StartSec: 100, EndSec: 112},  // 展开 [90,117]
			{Type: TypeDoubleKill, StartSec: 102, EndSec: 108}, // 与团战重叠
			{Type: TypeDoubleKill, StartSec: 500, EndSec: 504}, // 独立双杀
		}
		clips := BuildClips(events, 30, 0)
		if len(clips) != 2 {
			t.Fatalf("期望保留团战+独立双杀共 2 段，实际 %d: %+v", len(clips), clips)
		}
		if clips[0].Type != TypeTeamfight || clips[1].Type != TypeDoubleKill || !almost(clips[1].StartSec, 490) {
			t.Fatalf("结果不符: %+v", clips)
		}
	})
}

func TestBuildClipsMaxFiveCap(t *testing.T) {
	events := []Event{
		{Type: TypeGodlike, StartSec: 100, EndSec: 100},     // 40 (应被淘汰)
		{Type: TypeTripleKill, StartSec: 200, EndSec: 210},  // 50
		{Type: TypeTeamfight, StartSec: 300, EndSec: 310},   // 45 (应被淘汰)
		{Type: TypeAegisSnatch, StartSec: 400, EndSec: 400}, // 60
		{Type: TypeRampage, StartSec: 500, EndSec: 520},     // 100
		{Type: TypeTripleKill, StartSec: 600, EndSec: 610},  // 50
		{Type: TypeUltraKill, StartSec: 700, EndSec: 715},   // 80
	}
	clips := BuildClips(events, 30, 1000)
	if len(clips) != MaxClips {
		t.Fatalf("期望最多 %d 段，实际 %d", MaxClips, len(clips))
	}
	wantTypes := []string{TypeTripleKill, TypeAegisSnatch, TypeRampage, TypeTripleKill, TypeUltraKill}
	for i, want := range wantTypes {
		if clips[i].Type != want {
			t.Fatalf("clip[%d] 类型=%s，期望 %s (全部: %+v)", i, clips[i].Type, want, clips)
		}
		if clips[i].ID != clipID(i+1) {
			t.Fatalf("clip[%d] 编号=%s，期望 %s", i, clips[i].ID, clipID(i+1))
		}
		if i > 0 && clips[i].StartTick < clips[i-1].StartTick {
			t.Fatalf("clips 未按 StartTick 升序排列: %+v", clips)
		}
	}
}

func TestBuildCustomClips(t *testing.T) {
	inputs := []CustomClipInput{
		{StartSec: 1710, EndSec: 1735, Label: "极限反杀"},
		{StartSec: 600, EndSec: 625, Label: ""},
		{StartSec: 300, EndSec: 300, Label: "无效零长"},
		{StartSec: 400, EndSec: 390, Label: "无效倒挂"},
		{StartSec: -5, EndSec: 10, Label: "开局夹紧"},
	}
	clips := BuildCustomClips(inputs, 30, 1000)
	if len(clips) != 3 {
		t.Fatalf("期望 3 段有效自定义片段，实际 %d: %+v", len(clips), clips)
	}
	if clips[0].ID != "clip-1" || clips[0].Label != "开局夹紧" || clips[0].StartTick != 1000 || !almost(clips[0].StartSec, 0) {
		t.Fatalf("clip-1 不符: %+v", clips[0])
	}
	if clips[1].ID != "clip-2" || clips[1].Label != LabelCustom || clips[1].Type != TypeCustom {
		t.Fatalf("clip-2 不符: %+v", clips[1])
	}
	if clips[2].ID != "clip-3" || clips[2].Label != "极限反杀" || clips[2].StartTick != SecToTick(1710, 30, 1000) {
		t.Fatalf("clip-3 不符: %+v", clips[2])
	}
}

func TestBuildCustomHighlightsRejectsEmpty(t *testing.T) {
	if _, err := BuildCustomHighlights("/nonexistent.dem", Options{}, nil); err == nil {
		t.Fatal("空 customClips 应返回错误")
	}
}

func TestTargetDoubleKillEvents(t *testing.T) {
	// 引擎双杀取击杀链首杀，三杀不应出现在双杀列表中。
	multi := []multikill{
		mkMulti(110, 2), // 双杀 [100, 110]
		mkMulti(310, 2), // 三杀的一部分
		mkMulti(320, 3),
	}
	killSecs := []float64{100, 110, 300, 310, 320, 500, 508}
	got := targetDoubleKillEvents(multi, map[string]int{taNPC: 3}, 3, tickToSec, killSecs, nil)
	if len(got) != 2 {
		t.Fatalf("期望 2 次双杀，实际 %d: %+v", len(got), got)
	}
	if !almost(got[0].StartSec, 100) || !almost(got[0].EndSec, 110) {
		t.Fatalf("第 1 次双杀不符: %+v", got[0])
	}
	if !almost(got[1].StartSec, 500) || !almost(got[1].EndSec, 508) {
		t.Fatalf("第 2 次双杀（击杀日志兜底）不符: %+v", got[1])
	}
}

func TestAnalyzerStatHelpers(t *testing.T) {
	// resolveWin
	if w := resolveWin(TeamRadiant, TeamRadiant); w == nil || !*w {
		t.Fatalf("天辉胜天辉玩家应为 true，实际 %v", w)
	}
	if w := resolveWin(TeamDire, TeamRadiant); w == nil || *w {
		t.Fatalf("夜魇胜天辉玩家应为 false，实际 %v", w)
	}
	if w := resolveWin(0, TeamRadiant); w != nil {
		t.Fatalf("未知胜方应为 nil，实际 %v", *w)
	}

	// resolveMatchDurationSec
	if d := resolveMatchDurationSec(3000, 63000, true, 70000, 70000, 30); !almost(d, 2000) {
		t.Fatalf("应优先取 postGameTick 时长 2000s，实际 %v", d)
	}
	if d := resolveMatchDurationSec(3000, 0, false, 63000, 50000, 30); !almost(d, 2000) {
		t.Fatalf("无 postGame 时应退回 playbackTicks 2000s，实际 %v", d)
	}
	if d := resolveMatchDurationSec(3000, 0, false, 0, 33000, 30); !almost(d, 1000) {
		t.Fatalf("无 playbackTicks 时应退回 lastTick 1000s，实际 %v", d)
	}

	// resolvePlayerKDA
	prTarget := &playerInfo{hasPRStats: true, prKills: 12, prDeaths: 2, prAssists: 15}
	k, d, a := resolvePlayerKDA(prTarget, 10, 2, 8)
	if k != 12 || d != 2 || a != 15 {
		t.Fatalf("有 PlayerResource 时应取官方 KDA 12/2/15，实际 %d/%d/%d", k, d, a)
	}
	fallbackTarget := &playerInfo{hasPRStats: true}
	k, d, a = resolvePlayerKDA(fallbackTarget, 7, 4, 9)
	if k != 7 || d != 4 || a != 9 {
		t.Fatalf("PR 全零而战斗日志非零时应退回战斗日志 7/4/9，实际 %d/%d/%d", k, d, a)
	}
}

func TestExtractEnemyDeathsAndAssists(t *testing.T) {
	players := map[int]*playerInfo{
		0: {index: 0, team: TeamRadiant, heroNPC: "npc_dota_hero_antimage"},
		1: {index: 1, team: TeamRadiant, heroNPC: "npc_dota_hero_lion"},
		5: {index: 5, team: TeamDire, heroNPC: "npc_dota_hero_axe"},
		6: {index: 6, team: TeamDire, heroNPC: "npc_dota_hero_lina"},
		7: {index: 7, team: TeamDire, heroNPC: "npc_dota_hero_pudge"},
		8: {index: 8, team: TeamDire, heroNPC: "npc_dota_hero_sniper"},
	}
	playerOf := map[string]int{
		"npc_dota_hero_antimage": 0,
		"npc_dota_hero_lion":     1,
		"npc_dota_hero_axe":      5,
		"npc_dota_hero_lina":     6,
		"npc_dota_hero_pudge":    7,
		"npc_dota_hero_sniper":   8,
	}
	target := players[0]

	deaths := []heroDeath{
		// 目标直接击杀 axe
		{tick: 3000, victim: "npc_dota_hero_axe", attacker: "npc_dota_hero_antimage"},
		// lina 阵亡：assistPlayers 含 0
		{tick: 3150, victim: "npc_dota_hero_lina", attacker: "npc_dota_hero_lion", assistPlayers: []int{0}},
		// pudge 阵亡：10 秒内造成伤害
		{tick: 3300, victim: "npc_dota_hero_pudge", attacker: "npc_dota_hero_lion", damagedBy: map[string]uint32{"npc_dota_hero_antimage": 3000}},
		// sniper 阵亡：复生不计入
		{tick: 3330, victim: "npc_dota_hero_sniper", attacker: "npc_dota_hero_lion", willReincarnate: true},
		// 队友 lion 阵亡：不计入敌方阵亡
		{tick: 3360, victim: "npc_dota_hero_lion", attacker: "npc_dota_hero_sniper"},
		// sniper 阵亡：伤害已过期（20秒前）且无助攻记录 -> 未参与
		{tick: 6000, victim: "npc_dota_hero_sniper", attacker: "npc_dota_hero_lion", damagedBy: map[string]uint32{"npc_dota_hero_antimage": 5400}},
	}

	enemyDeaths, assists := extractEnemyDeathsAndAssists(deaths, players, playerOf, target, nil, tickToSec)
	if len(enemyDeaths) != 4 {
		t.Fatalf("应提取 4 条有效敌方死亡，实际 %d: %+v", len(enemyDeaths), enemyDeaths)
	}
	if assists != 2 {
		t.Fatalf("应统计 2 次助攻，实际 %d", assists)
	}
	if !enemyDeaths[0].TargetParticipated || !enemyDeaths[1].TargetParticipated || !enemyDeaths[2].TargetParticipated || enemyDeaths[3].TargetParticipated {
		t.Fatalf("参与标记不符: %+v", enemyDeaths)
	}
}

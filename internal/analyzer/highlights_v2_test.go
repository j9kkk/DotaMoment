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
			name: "18秒内3敌阵亡且参与2次触发团战（无击杀标记AssistOnly）",
			deaths: []CombatDeath{
				{Sec: 100, Victim: "a", TargetParticipated: true},
				{Sec: 106, Victim: "b", TargetParticipated: false},
				{Sec: 112, Victim: "c", TargetParticipated: true},
			},
			want: []Event{{Type: TypeTeamfight, StartSec: 100, EndSec: 112, AssistOnly: true}},
		},
		{
			name: "18秒内3敌阵亡且主角有击杀不标记AssistOnly",
			deaths: []CombatDeath{
				{Sec: 100, Victim: "a", TargetParticipated: true, TargetKilled: true},
				{Sec: 106, Victim: "b", TargetParticipated: false},
				{Sec: 112, Victim: "c", TargetParticipated: true},
			},
			want: []Event{{Type: TypeTeamfight, StartSec: 100, EndSec: 112, TargetKills: 1, AssistOnly: false}},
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
			want: []Event{{Type: TypeTeamfight, StartSec: 200, EndSec: 218, AssistOnly: true}},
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
				{Sec: 100, Victim: "a", TargetParticipated: true, TargetKilled: true},
				{Sec: 105, Victim: "b", TargetParticipated: true},
				{Sec: 110, Victim: "c", TargetParticipated: false},
				{Sec: 120, Victim: "d", TargetParticipated: true},
			},
			want: []Event{{Type: TypeTeamfight, StartSec: 100, EndSec: 120, TargetKills: 1, AssistOnly: false}},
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
				{Type: TypeTeamfight, StartSec: 100, EndSec: 108, AssistOnly: true},
				{Type: TypeTeamfight, StartSec: 500, EndSec: 510, AssistOnly: true},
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

func synthFromEvents(events []Event, tickRate float64, gameStartTick uint32) []Clip {
	moments := make([]Moment, 0, len(events))
	for _, ev := range events {
		moments = append(moments, Moment{
			Type:        ev.Type,
			StartSec:    ev.StartSec,
			EndSec:      ev.EndSec,
			TargetKills: ev.TargetKills,
			AssistOnly:  ev.AssistOnly,
		})
	}
	cfg := DefaultSynthesizerConfig()
	cfg.EnableDurationTrim = false
	cfg.SynergyBonusPerExtra = 0
	return NewClipSynthesizer(cfg, nil).Synthesize(moments, &MatchTimeline{
		TickRate:      tickRate,
		GameStartTick: gameStartTick,
		DurationSec:   3600,
	})
}

func TestHeroKillPriorityAndAssistFallbackInSynthesizer(t *testing.T) {
	t.Run("双杀作为主角高光直接保留且优先级高于团战", func(t *testing.T) {
		events := []Event{
			{Type: TypeTeamfight, StartSec: 100, EndSec: 112, AssistOnly: true}, // 纯助攻团战(30)，应被过滤
			{Type: TypeTeamfight, StartSec: 300, EndSec: 318, TargetKills: 2},   // 与双杀重叠
			{Type: TypeDoubleKill, StartSec: 304, EndSec: 306},                  // 双杀(48) 胜过团战
			{Type: TypeDoubleKill, StartSec: 600, EndSec: 605},                  // 独立双杀(48)
			{Type: TypeTeamfight, StartSec: 900, EndSec: 912, AssistOnly: true}, // 纯助攻团战(30)，应被过滤
		}
		clips := synthFromEvents(events, 30, 0)
		if len(clips) != 2 {
			t.Fatalf("主角已有2段双杀时不应混入纯助攻团战，实际 %d: %+v", len(clips), clips)
		}
		if clips[0].Type != TypeDoubleKill || clips[0].Label != LabelDoubleKill || clips[0].Score != 48 {
			t.Fatalf("与团战重叠的双杀应保留 DOUBLE KILL 标签与 48 分: %+v", clips[0])
		}
		// double_kill preExpand=10 -> 600-10=590
		if clips[1].Type != TypeDoubleKill || !almost(clips[1].StartSec, 590) {
			t.Fatalf("独立双杀应被保留: %+v", clips[1])
		}
	})

	t.Run("辅助位0击杀时纯助攻团战兜底补足2段", func(t *testing.T) {
		// 等跨度(12s)三波纯助攻团战：按 Synthesizer 兜底规则优先保留较晚的中后期两波(400s / 800s)。
		equalSpan := []Event{
			{Type: TypeTeamfight, StartSec: 100, EndSec: 112, AssistOnly: true},
			{Type: TypeTeamfight, StartSec: 400, EndSec: 412, AssistOnly: true},
			{Type: TypeTeamfight, StartSec: 800, EndSec: 812, AssistOnly: true},
		}
		clips := synthFromEvents(equalSpan, 30, 0)
		if len(clips) != 2 {
			t.Fatalf("无击杀时应由纯助攻团战兜底保留 2 段，实际 %d: %+v", len(clips), clips)
		}
		// teamfight preExpand=8 -> 392, 792
		if clips[0].Score != AssistTeamfightScore || clips[1].Score != AssistTeamfightScore || !almost(clips[0].StartSec, 392) || !almost(clips[1].StartSec, 792) {
			t.Fatalf("等跨度纯助攻团战应优先保留较晚的中后期 2 波 [392, 792]: %+v", clips)
		}

		// 不等跨度时：Synthesizer 优先保留更紧凑的 12s 团战(100s / 400s) 而淘汰 15s 团战(800s)。
		diffSpan := []Event{
			{Type: TypeTeamfight, StartSec: 100, EndSec: 112, AssistOnly: true},
			{Type: TypeTeamfight, StartSec: 400, EndSec: 412, AssistOnly: true},
			{Type: TypeTeamfight, StartSec: 800, EndSec: 815, AssistOnly: true},
		}
		clips2 := synthFromEvents(diffSpan, 30, 0)
		if len(clips2) != 2 || !almost(clips2[0].StartSec, 92) || !almost(clips2[1].StartSec, 392) {
			t.Fatalf("不等跨度纯助攻团战应优先保留更紧凑的两波 [92, 392]: %+v", clips2)
		}
	})

	t.Run("高分主角击杀片段超过5段时按分值与紧凑度淘汰", func(t *testing.T) {
		events := []Event{
			{Type: TypeDoubleKill, StartSec: 100, EndSec: 114}, // 14s 慢双杀，应被淘汰
			{Type: TypeDoubleKill, StartSec: 200, EndSec: 202}, // 2s 瞬双杀
			{Type: TypeTripleKill, StartSec: 300, EndSec: 310},
			{Type: TypeTripleKill, StartSec: 400, EndSec: 410},
			{Type: TypeUltraKill, StartSec: 500, EndSec: 515},
			{Type: TypeRampage, StartSec: 600, EndSec: 620},
		}
		clips := synthFromEvents(events, 30, 0)
		if len(clips) != MaxClips {
			t.Fatalf("期望保留 %d 段，实际 %d", MaxClips, len(clips))
		}
		// double_kill preExpand=10 -> 200-10=190
		if !almost(clips[0].StartSec, 190) {
			t.Fatalf("同分双杀应保留更紧凑的 200s 瞬双杀，实际首段 %+v", clips[0])
		}
	})

	t.Run("AttachKeyEvents 精确挂载片段内击杀并兜底助攻", func(t *testing.T) {
		clips := []Clip{
			{ID: "clip-1", StartSec: 739, EndSec: 767},
			{ID: "clip-2", StartSec: 1250, EndSec: 1280},
		}
		primary := []KeyEvent{
			{Sec: 750.3, Type: "kill", Target: "npc_dota_hero_lina"},
			{Sec: 749.1, Type: "kill", Target: "npc_dota_hero_axe"},
		}
		assists := []KeyEvent{
			{Sec: 1265.0, Type: "assist", Target: "npc_dota_hero_pudge"},
		}
		AttachKeyEvents(clips, primary, assists)
		if len(clips[0].KeyEvents) != 2 || !almost(clips[0].KeyEvents[0].Sec, 749.1) || !almost(clips[0].KeyEvents[1].Sec, 750.3) {
			t.Fatalf("clip-1 应按时间序挂载 2 次击杀: %+v", clips[0].KeyEvents)
		}
		if len(clips[1].KeyEvents) != 1 || clips[1].KeyEvents[0].Type != "assist" {
			t.Fatalf("clip-2 无击杀时应回退挂载助攻事件: %+v", clips[1].KeyEvents)
		}
	})
}

func TestSynthesizerMaxFiveCap(t *testing.T) {
	events := []Event{
		{Type: TypeGodlike, StartSec: 100, EndSec: 100},     // 42 (应被淘汰)
		{Type: TypeTripleKill, StartSec: 200, EndSec: 210},  // 50
		{Type: TypeTeamfight, StartSec: 300, EndSec: 310},   // 45 (应被淘汰)
		{Type: TypeAegisSnatch, StartSec: 400, EndSec: 400}, // 60
		{Type: TypeRampage, StartSec: 500, EndSec: 520},     // 100
		{Type: TypeTripleKill, StartSec: 600, EndSec: 610},  // 50
		{Type: TypeUltraKill, StartSec: 700, EndSec: 715},   // 80
	}
	clips := synthFromEvents(events, 30, 1000)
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

func TestDoubleKillDetector(t *testing.T) {
	// 引擎双杀取击杀链首杀，三杀不应出现在双杀列表中。
	tl := newTestTimelineWithKills(3, taNPC, []float64{100, 110, 300, 310, 320, 500, 508}, nil, []MultikillRecord{
		{Sec: 110, Attacker: taNPC, Count: 2}, // 双杀 [100, 110]
		{Sec: 310, Attacker: taNPC, Count: 2}, // 三杀的一部分
		{Sec: 320, Attacker: taNPC, Count: 3},
	})
	got := DoubleKillDetector{}.Detect(tl)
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

	enemyDeaths, assists := extractEnemyDeathsAndAssists(deaths, players, playerOf, target, nil, func(tick uint32) float64 { return float64(tick) / 30 })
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

func TestSoloKillEvents(t *testing.T) {
	if got := SoloKillEvents(nil, nil); len(got) != 0 {
		t.Fatalf("空输入应返回空，实际 %+v", got)
	}

	// 100(单杀), 300/310(双杀), 600/610/620(三杀), 900(单杀), 1200/1210(中间 1205 阵亡拆成两次单杀)
	kills := []float64{900, 100, 310, 300, 620, 600, 610, 1200, 1210}
	deaths := []float64{1205}
	got := SoloKillEvents(kills, deaths)
	want := []Event{
		{Type: TypeSoloKill, StartSec: 100, EndSec: 100, TargetKills: 1},
		{Type: TypeSoloKill, StartSec: 900, EndSec: 900, TargetKills: 1},
		{Type: TypeSoloKill, StartSec: 1200, EndSec: 1200, TargetKills: 1},
		{Type: TypeSoloKill, StartSec: 1210, EndSec: 1210, TargetKills: 1},
	}
	if len(got) != len(want) {
		t.Fatalf("单杀事件数 %d，期望 %d (%+v)", len(got), len(want), got)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("事件 %d = %+v，期望 %+v", i, got[i], want[i])
		}
	}
}

func TestSoloKillFallbackInSynthesizer(t *testing.T) {
	t.Run("纯零散单杀对局兜底产出中后期2段HERO KILL并精准挂载key_events", func(t *testing.T) {
		killSecs := []float64{220, 640, 1180, 1750}
		events := SoloKillEvents(killSecs, nil)
		clips := synthFromEvents(events, 30, 0)
		if len(clips) != 2 {
			t.Fatalf("期望兜底保留 2 段单杀，实际 %d: %+v", len(clips), clips)
		}
		// solo_kill: pre=8, post=4
		if clips[0].Type != TypeSoloKill || clips[0].Label != LabelSoloKill || clips[0].Score != SoloKillScore || !almost(clips[0].StartSec, 1172) || !almost(clips[0].EndSec, 1184) {
			t.Fatalf("clip-1 应为 1180s 单杀 [1172,1184]: %+v", clips[0])
		}
		if clips[1].Type != TypeSoloKill || clips[1].Label != LabelSoloKill || clips[1].Score != SoloKillScore || !almost(clips[1].StartSec, 1742) || !almost(clips[1].EndSec, 1754) {
			t.Fatalf("clip-2 应为 1750s 单杀 [1742,1754]: %+v", clips[1])
		}

		primaryKeys := []KeyEvent{
			{Sec: 220, Type: "kill", Target: "npc_dota_hero_lion"},
			{Sec: 640, Type: "kill", Target: "npc_dota_hero_axe"},
			{Sec: 1180, Type: "kill", Target: "npc_dota_hero_lina"},
			{Sec: 1750, Type: "kill", Target: "npc_dota_hero_pudge"},
		}
		AttachKeyEvents(clips, primaryKeys, nil)
		if len(clips[0].KeyEvents) != 1 || clips[0].KeyEvents[0].Target != "npc_dota_hero_lina" || !almost(clips[0].KeyEvents[0].Sec, 1180) {
			t.Fatalf("clip-1 key_events 不符: %+v", clips[0].KeyEvents)
		}
		if len(clips[1].KeyEvents) != 1 || clips[1].KeyEvents[0].Target != "npc_dota_hero_pudge" || !almost(clips[1].KeyEvents[0].Sec, 1750) {
			t.Fatalf("clip-2 key_events 不符: %+v", clips[1].KeyEvents)
		}
	})

	t.Run("单杀(35)严格优先于0击杀纯助攻团战(30)", func(t *testing.T) {
		events := []Event{
			{Type: TypeSoloKill, StartSec: 300, EndSec: 300, TargetKills: 1},
			{Type: TypeSoloKill, StartSec: 700, EndSec: 700, TargetKills: 1},
			{Type: TypeTeamfight, StartSec: 1500, EndSec: 1512, AssistOnly: true},
			{Type: TypeTeamfight, StartSec: 2100, EndSec: 2115, AssistOnly: true},
		}
		clips := synthFromEvents(events, 30, 0)
		if len(clips) != 2 {
			t.Fatalf("期望 2 段，实际 %d: %+v", len(clips), clips)
		}
		if clips[0].Type != TypeSoloKill || clips[1].Type != TypeSoloKill {
			t.Fatalf("单杀应优先于更晚发生的纯助攻团战: %+v", clips)
		}
	})

	t.Run("单杀不足2段时先补单杀再补不重叠纯助攻团战", func(t *testing.T) {
		events := []Event{
			{Type: TypeSoloKill, StartSec: 1200, EndSec: 1200, TargetKills: 1},
			{Type: TypeTeamfight, StartSec: 1205, EndSec: 1215, AssistOnly: true}, // 与单杀重叠，应跳过
			{Type: TypeTeamfight, StartSec: 400, EndSec: 412, AssistOnly: true},
			{Type: TypeTeamfight, StartSec: 900, EndSec: 912, AssistOnly: true},
		}
		clips := synthFromEvents(events, 30, 0)
		if len(clips) != 2 {
			t.Fatalf("期望 2 段，实际 %d: %+v", len(clips), clips)
		}
		if clips[0].Type != TypeTeamfight || clips[0].Score != AssistTeamfightScore || !almost(clips[0].StartSec, 892) {
			t.Fatalf("clip-1 应为不重叠的较晚纯助攻团战(900s): %+v", clips[0])
		}
		// 1200s 单杀(35)与 1205..1215 团战重叠，在合成器中合并为一段 35 分片段 [1192,1220]
		if clips[1].Score != SoloKillScore || !almost(clips[1].StartSec, 1192) {
			t.Fatalf("clip-2 应为 1200s 区间合并的 35 分兜底片段: %+v", clips[1])
		}
	})

	t.Run("已有1段高分高光时补1段不重叠单杀且跳过与高光重叠的单杀", func(t *testing.T) {
		events := []Event{
			{Type: TypeTeamfight, StartSec: 1000, EndSec: 1015, TargetKills: 1},  // 主高光(45)
			{Type: TypeSoloKill, StartSec: 1008, EndSec: 1008, TargetKills: 1},   // 落入团战内，必须跳过
			{Type: TypeSoloKill, StartSec: 400, EndSec: 400, TargetKills: 1},     // 较早单杀
			{Type: TypeSoloKill, StartSec: 1500, EndSec: 1500, TargetKills: 1},   // 较晚单杀，应入选
			{Type: TypeTeamfight, StartSec: 1900, EndSec: 1912, AssistOnly: true}, // 纯助攻团战，不应入选
		}
		clips := synthFromEvents(events, 30, 0)
		if len(clips) != 2 {
			t.Fatalf("期望 2 段，实际 %d: %+v", len(clips), clips)
		}
		if clips[0].Type != TypeTeamfight || clips[0].Score != 45 {
			t.Fatalf("clip-1 应保留主高光团战: %+v", clips[0])
		}
		if clips[1].Type != TypeSoloKill || clips[1].Score != SoloKillScore || !almost(clips[1].StartSec, 1492) {
			t.Fatalf("clip-2 应补足 1500s 单杀: %+v", clips[1])
		}
	})

	t.Run("高分片段已满2段时不改变既有成片(Invoker与Anti-Mage回归)", func(t *testing.T) {
		// Invoker 9118867283 形态：2 双杀 + 1 主角击杀团战 + 若干单杀/纯助攻团战
		invokerEvents := []Event{
			{Type: TypeDoubleKill, StartSec: 748.73, EndSec: 750.27},
			{Type: TypeDoubleKill, StartSec: 987.27, EndSec: 992.67},
			{Type: TypeTeamfight, StartSec: 1600.73, EndSec: 1633.0, TargetKills: 1},
			{Type: TypeSoloKill, StartSec: 300, EndSec: 300, TargetKills: 1},
			{Type: TypeSoloKill, StartSec: 1250, EndSec: 1250, TargetKills: 1},
			{Type: TypeTeamfight, StartSec: 1400, EndSec: 1412, AssistOnly: true},
		}
		invClips := synthFromEvents(invokerEvents, 30, 0)
		if len(invClips) != 3 || invClips[0].Type != TypeDoubleKill || invClips[1].Type != TypeDoubleKill || invClips[2].Type != TypeTeamfight {
			t.Fatalf("Invoker 高分对局不应被单杀兜底改动: %+v", invClips)
		}

		// Anti-Mage 9115058345 形态：四杀 + 三杀 + 若干单杀
		amEvents := []Event{
			{Type: TypeUltraKill, StartSec: 1724.8, EndSec: 1730.2},
			{Type: TypeTripleKill, StartSec: 3686.2, EndSec: 3698.53},
			{Type: TypeSoloKill, StartSec: 900, EndSec: 900, TargetKills: 1},
			{Type: TypeSoloKill, StartSec: 2500, EndSec: 2500, TargetKills: 1},
		}
		amClips := synthFromEvents(amEvents, 30, 0)
		if len(amClips) != 2 || amClips[0].Type != TypeUltraKill || amClips[1].Type != TypeTripleKill {
			t.Fatalf("Anti-Mage 高分对局不应被单杀兜底改动: %+v", amClips)
		}
	})
}

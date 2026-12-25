package analyzer

import "testing"

func TestBuybackTurnaroundEvents(t *testing.T) {
	cases := []struct {
		name        string
		buybacks    []float64
		targetDeath []float64
		enemyDeaths []CombatDeath
		want        []Event
	}{
		{
			name:        "买活15秒内单杀触发且锚点含买活时刻",
			buybacks:    []float64{1000},
			targetDeath: []float64{980}, // 买活前的阵亡不得干扰
			enemyDeaths: []CombatDeath{
				{Sec: 1012, Victim: "npc_dota_hero_lion", TargetParticipated: true, TargetKilled: true},
			},
			want: []Event{
				{Type: TypeBuybackTurnaround, StartSec: 1000, EndSec: 1012, TargetKills: 1},
			},
		},
		{
			name:     "买活超过15秒但在45秒内击杀时锚点取首行动时刻",
			buybacks: []float64{1000},
			enemyDeaths: []CombatDeath{
				{Sec: 1020, Victim: "npc_dota_hero_lion", TargetParticipated: true, TargetKilled: true},
				{Sec: 1032, Victim: "npc_dota_hero_axe", TargetParticipated: true, TargetKilled: false},
			},
			want: []Event{
				{Type: TypeBuybackTurnaround, StartSec: 1020, EndSec: 1032, TargetKills: 1},
			},
		},
		{
			name:     "买活45秒内0击杀但参与2次助攻触发",
			buybacks: []float64{1200},
			enemyDeaths: []CombatDeath{
				{Sec: 1210, Victim: "npc_dota_hero_lion", TargetParticipated: true},
				{Sec: 1218, Victim: "npc_dota_hero_lina", TargetParticipated: true},
			},
			want: []Event{
				{Type: TypeBuybackTurnaround, StartSec: 1200, EndSec: 1218, TargetKills: 0},
			},
		},
		{
			name:     "买活45秒内仅参与1次助攻不触发",
			buybacks: []float64{1200},
			enemyDeaths: []CombatDeath{
				{Sec: 1210, Victim: "npc_dota_hero_lion", TargetParticipated: true},
				{Sec: 1212, Victim: "npc_dota_hero_lina", TargetParticipated: false},
			},
			want: nil,
		},
		{
			name:     "刚好45秒边界触发",
			buybacks: []float64{1000},
			enemyDeaths: []CombatDeath{
				{Sec: 1045, Victim: "npc_dota_hero_axe", TargetParticipated: true, TargetKilled: true},
			},
			want: []Event{
				{Type: TypeBuybackTurnaround, StartSec: 1045, EndSec: 1045, TargetKills: 1},
			},
		},
		{
			name:     "超出45秒窗口不触发",
			buybacks: []float64{1000},
			enemyDeaths: []CombatDeath{
				{Sec: 1045.5, Victim: "npc_dota_hero_axe", TargetParticipated: true, TargetKilled: true},
			},
			want: nil,
		},
		{
			name:        "买活后先阵亡再出现击杀不触发",
			buybacks:    []float64{1000},
			targetDeath: []float64{985, 1008},
			enemyDeaths: []CombatDeath{
				{Sec: 1015, Victim: "npc_dota_hero_axe", TargetParticipated: true, TargetKilled: true},
			},
			want: nil,
		},
		{
			name:     "CombatLog与ChatEvent2秒内重复买活记录去重",
			buybacks: []float64{1501.2, 1500.0},
			enemyDeaths: []CombatDeath{
				{Sec: 1515.0, Victim: "npc_dota_hero_pudge", TargetParticipated: true, TargetKilled: true},
			},
			want: []Event{
				{Type: TypeBuybackTurnaround, StartSec: 1500.0, EndSec: 1515.0, TargetKills: 1},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := BuybackTurnaroundEvents(tc.buybacks, tc.targetDeath, tc.enemyDeaths)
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

func TestRoshanWipeEvents(t *testing.T) {
	cases := []struct {
		name        string
		roshans     []float64
		enemyDeaths []CombatDeath
		want        []Event
	}{
		{
			name:    "Roshan死亡正负30秒内3敌阵亡且目标参与1次触发",
			roshans: []float64{1800},
			enemyDeaths: []CombatDeath{
				{Sec: 1782, Victim: "npc_dota_hero_lion", TargetParticipated: false},
				{Sec: 1795, Victim: "npc_dota_hero_axe", TargetParticipated: true, TargetKilled: true},
				{Sec: 1812, Victim: "npc_dota_hero_lina", TargetParticipated: false},
			},
			want: []Event{
				{Type: TypeRoshanWipe, StartSec: 1782, EndSec: 1812, TargetKills: 1},
			},
		},
		{
			name:    "精确正负30秒边界触发且仅助攻参与有效",
			roshans: []float64{1800},
			enemyDeaths: []CombatDeath{
				{Sec: 1770, Victim: "npc_dota_hero_lion", TargetParticipated: false},
				{Sec: 1800, Victim: "npc_dota_hero_axe", TargetParticipated: true},
				{Sec: 1830, Victim: "npc_dota_hero_lina", TargetParticipated: false},
			},
			want: []Event{
				{Type: TypeRoshanWipe, StartSec: 1770, EndSec: 1830, TargetKills: 0},
			},
		},
		{
			name:    "3敌阵亡但目标玩家未参与不触发",
			roshans: []float64{1800},
			enemyDeaths: []CombatDeath{
				{Sec: 1790, Victim: "npc_dota_hero_lion", TargetParticipated: false},
				{Sec: 1795, Victim: "npc_dota_hero_axe", TargetParticipated: false},
				{Sec: 1805, Victim: "npc_dota_hero_lina", TargetParticipated: false},
			},
			want: nil,
		},
		{
			name:    "窗口内敌方阵亡不足3名不触发",
			roshans: []float64{1800},
			enemyDeaths: []CombatDeath{
				{Sec: 1769, Victim: "npc_dota_hero_lion", TargetParticipated: true, TargetKilled: true},
				{Sec: 1795, Victim: "npc_dota_hero_axe", TargetParticipated: true, TargetKilled: true},
				{Sec: 1810, Victim: "npc_dota_hero_lina", TargetParticipated: true, TargetKilled: true},
				{Sec: 1831, Victim: "npc_dota_hero_pudge", TargetParticipated: true, TargetKilled: true},
			},
			want: nil,
		},
		{
			name:    "ChatEvent与CombatLog5秒内重复Roshan死亡去重",
			roshans: []float64{2002.0, 2000.0},
			enemyDeaths: []CombatDeath{
				{Sec: 1995, Victim: "npc_dota_hero_lion", TargetParticipated: true, TargetKilled: true},
				{Sec: 2001, Victim: "npc_dota_hero_axe", TargetParticipated: true, TargetKilled: true},
				{Sec: 2008, Victim: "npc_dota_hero_lina", TargetParticipated: false},
			},
			want: []Event{
				{Type: TypeRoshanWipe, StartSec: 1995, EndSec: 2008, TargetKills: 2},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := RoshanWipeEvents(tc.roshans, tc.enemyDeaths)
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

func TestClutchKillDetector(t *testing.T) {
	cases := []struct {
		name   string
		lowHP  []float64
		kills  []float64
		deaths []float64
		want   []Event
	}{
		{
			name:  "残血后8秒内反杀触发",
			lowHP: []float64{500, 501.5},
			kills: []float64{504},
			want: []Event{
				{Type: TypeClutchKill, StartSec: 500, EndSec: 504, TargetKills: 1},
			},
		},
		{
			name:  "精确8秒边界触发",
			lowHP: []float64{600},
			kills: []float64{608},
			want: []Event{
				{Type: TypeClutchKill, StartSec: 600, EndSec: 608, TargetKills: 1},
			},
		},
		{
			name:  "超过8秒窗口不触发",
			lowHP: []float64{600},
			kills: []float64{608.5},
			want:  nil,
		},
		{
			name:   "残血与击杀之间玩家阵亡不触发",
			lowHP:  []float64{700},
			kills:  []float64{705},
			deaths: []float64{702},
			want:   nil,
		},
		{
			name:  "残血发生在击杀之后不触发",
			lowHP: []float64{710},
			kills: []float64{705},
			want:  nil,
		},
		{
			name:  "连续10秒内两次残血反杀合并去重，超过10秒独立成段",
			lowHP: []float64{100, 106, 130},
			kills: []float64{103, 109, 134},
			want: []Event{
				{Type: TypeClutchKill, StartSec: 100, EndSec: 109, TargetKills: 2},
				{Type: TypeClutchKill, StartSec: 130, EndSec: 134, TargetKills: 1},
			},
		},
		{
			name:  "0秒开局边界残血反杀正常识别",
			lowHP: []float64{0},
			kills: []float64{3},
			want: []Event{
				{Type: TypeClutchKill, StartSec: 0, EndSec: 3, TargetKills: 1},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tl := newTestTimelineWithKills(0, taNPC, tc.kills, tc.deaths, nil)
			for _, s := range tc.lowHP {
				tl.Damages = append(tl.Damages, DamageRecord{
					Sec:            s,
					Attacker:       "npc_dota_hero_axe",
					AttackerIsHero: true,
					Target:         taNPC,
					Value:          200,
					RemainingHP:    150,
					MaxHP:          1500,
					HPPct:          0.10,
				})
			}
			tl.Finalize()
			got := ClutchKillDetector{}.Detect(tl)
			if len(got) != len(tc.want) {
				t.Fatalf("事件数 %d，期望 %d (%+v)", len(got), len(tc.want), got)
			}
			for i := range got {
				if got[i].Type != tc.want[i].Type || !almost(got[i].StartSec, tc.want[i].StartSec) || !almost(got[i].EndSec, tc.want[i].EndSec) || got[i].TargetKills != tc.want[i].TargetKills {
					t.Fatalf("事件 %d = %+v，期望 %+v", i, got[i], tc.want[i])
				}
			}
		})
	}
}

func TestClipLabelCNAllTwelveTypes(t *testing.T) {
	cases := map[string]string{
		TypeRampage:            "五杀暴走",
		LabelRampage:           "五杀暴走",
		TypeUltraKill:          "四杀狂飙",
		LabelUltraKill:         "四杀狂飙",
		TypeTripleKill:         "三杀收割",
		LabelTripleKill:        "三杀收割",
		TypeDoubleKill:         "双杀斩获",
		LabelDoubleKill:        "双杀斩获",
		TypeAegisSnatch:        "极限抢盾",
		LabelAegisSnatch:       "极限抢盾",
		TypeGodlike:            "超越神杀",
		LabelGodlike:           "超越神杀",
		TypeTeamfight:          "高能团战",
		LabelTeamfight:         "高能团战",
		TypeSoloKill:           "精准单杀",
		LabelSoloKill:          "精准单杀",
		TypeBuybackTurnaround:  "买活反杀",
		LabelBuybackTurnaround: "买活反杀",
		TypeRoshanWipe:         "肉山团灭",
		LabelRoshanWipe:        "肉山团灭",
		TypeClutchKill:         "残血反杀",
		LabelClutchKill:        "残血反杀",
		TypeCustom:             "自定义高光",
		LabelCustom:            "自定义高光",
		"":                     "高光时刻",
		"   ":                  "高光时刻",
		"盲钩极限反杀":               "盲钩极限反杀",
	}
	for input, want := range cases {
		if got := ClipLabelCN(input); got != want {
			t.Fatalf("ClipLabelCN(%q) = %q，期望 %q", input, got, want)
		}
	}
}

func TestPhase4PriorityAndScoreOrdering(t *testing.T) {
	ordered := []struct {
		typ   string
		label string
		prio  int
		score int
	}{
		{TypeSoloKill, LabelSoloKill, 1, 35},
		{TypeTeamfight, LabelTeamfight, 2, 45},
		{TypeGodlike, LabelGodlike, 3, 42},
		{TypeDoubleKill, LabelDoubleKill, 4, 48},
		{TypeTripleKill, LabelTripleKill, 5, 50},
		{TypeClutchKill, LabelClutchKill, 6, 55},
		{TypeAegisSnatch, LabelAegisSnatch, 7, 60},
		{TypeBuybackTurnaround, LabelBuybackTurnaround, 8, 65},
		{TypeRoshanWipe, LabelRoshanWipe, 9, 70},
		{TypeUltraKill, LabelUltraKill, 10, 80},
		{TypeRampage, LabelRampage, 11, 100},
	}

	for i, item := range ordered {
		meta, ok := LookupScene(item.typ)
		if !ok {
			t.Fatalf("LookupScene(%s) 未命中", item.typ)
		}
		if meta.Priority != item.prio {
			t.Fatalf("Priority[%s] = %d，期望 %d", item.typ, meta.Priority, item.prio)
		}
		if meta.BaseScore != item.score {
			t.Fatalf("BaseScore[%s] = %d，期望 %d", item.typ, meta.BaseScore, item.score)
		}
		if meta.Label != item.label {
			t.Fatalf("Label[%s] = %q，期望 %q", item.typ, meta.Label, item.label)
		}
		if i > 0 {
			prevMeta, _ := LookupScene(ordered[i-1].typ)
			if meta.Priority <= prevMeta.Priority {
				t.Fatalf("优先级未严格递增: %s(%d) <= %s(%d)", item.typ, item.prio, ordered[i-1].typ, prevMeta.Priority)
			}
		}
	}

	// 验证重叠区间合并严格遵循新优先级顺序。
	t.Run("clutch_kill优先于triple_kill且低于aegis_snatch", func(t *testing.T) {
		clips := synthFromEvents([]Event{
			{Type: TypeTripleKill, StartSec: 300, EndSec: 308},
			{Type: TypeClutchKill, StartSec: 302, EndSec: 306},
		}, 30, 0)
		if len(clips) != 1 || clips[0].Type != TypeClutchKill || clips[0].Label != LabelClutchKill || clips[0].Score != 55 {
			t.Fatalf("期望 clutch_kill 胜过 triple_kill: %+v", clips)
		}

		clips = synthFromEvents([]Event{
			{Type: TypeClutchKill, StartSec: 400, EndSec: 404},
			{Type: TypeAegisSnatch, StartSec: 405, EndSec: 405},
		}, 30, 0)
		if len(clips) != 1 || clips[0].Type != TypeAegisSnatch || clips[0].Score != 60 {
			t.Fatalf("期望 aegis_snatch 胜过 clutch_kill: %+v", clips)
		}
	})

	t.Run("roshan_wipe优先于buyback_turnaround且低于ultra_kill", func(t *testing.T) {
		clips := synthFromEvents([]Event{
			{Type: TypeBuybackTurnaround, StartSec: 800, EndSec: 810},
			{Type: TypeRoshanWipe, StartSec: 805, EndSec: 815},
		}, 30, 0)
		if len(clips) != 1 || clips[0].Type != TypeRoshanWipe || clips[0].Label != LabelRoshanWipe || clips[0].Score != 70 {
			t.Fatalf("期望 roshan_wipe 胜过 buyback_turnaround: %+v", clips)
		}

		clips = synthFromEvents([]Event{
			{Type: TypeRoshanWipe, StartSec: 900, EndSec: 912},
			{Type: TypeUltraKill, StartSec: 902, EndSec: 914},
		}, 30, 0)
		if len(clips) != 1 || clips[0].Type != TypeUltraKill || clips[0].Score != 80 {
			t.Fatalf("期望 ultra_kill 胜过 roshan_wipe: %+v", clips)
		}
	})
}

func TestPhase4DemExtractionHelpers(t *testing.T) {
	// PlayerSlotToIndex 归一化（含夜魇 slot >= 128 与越界拒绝）。
	if idx, ok := normalizePlayerIndex(128); !ok || idx != 5 {
		t.Fatalf("slot 128 应归一化为索引 5，实际 (%d, %v)", idx, ok)
	}
	if idx, ok := normalizePlayerIndex(132); !ok || idx != 9 {
		t.Fatalf("slot 132 应归一化为索引 9，实际 (%d, %v)", idx, ok)
	}
	if _, ok := normalizePlayerIndex(-1); ok {
		t.Fatal("负索引应被拒绝")
	}
	if _, ok := normalizePlayerIndex(133); ok {
		t.Fatal("越界夜魇 slot 133 应被拒绝")
	}
}

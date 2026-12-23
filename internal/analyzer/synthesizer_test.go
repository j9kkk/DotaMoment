package analyzer

import (
	"testing"
)

func TestSynthesizerDynamicExpandAndClamp(t *testing.T) {
	syn := NewClipSynthesizer(DefaultSynthesizerConfig(), nil)
	tl := &MatchTimeline{TickRate: 30, GameStartTick: 1000, DurationSec: 120.0}

	moments := []Moment{
		// Moment 自定义 Pre/PostExpand 覆盖 SceneMeta，且起点夹紧到 0。
		{Type: TypeClutchKill, StartSec: 3, EndSec: 5, PreExpandSec: 6, PostExpandSec: 4},
		// 接近比赛末尾：终点夹紧至 DurationSec=120。
		{Type: TypeDoubleKill, StartSec: 115, EndSec: 118},
	}

	clips := syn.Synthesize(moments, tl)
	if len(clips) != 2 {
		t.Fatalf("期望 2 段，实际 %d: %+v", len(clips), clips)
	}
	if !almost(clips[0].StartSec, 0) || !almost(clips[0].EndSec, 9) {
		t.Fatalf("clip-1 应为 [0,9]，实际 [%.2f,%.2f]", clips[0].StartSec, clips[0].EndSec)
	}
	if !almost(clips[1].StartSec, 105) || !almost(clips[1].EndSec, 120) {
		t.Fatalf("clip-2 应夹紧到 [105,120]，实际 [%.2f,%.2f]", clips[1].StartSec, clips[1].EndSec)
	}
}

func TestSynthesizerCompoundMergeFixesGodlikeScoreDrop(t *testing.T) {
	syn := NewClipSynthesizer(DefaultSynthesizerConfig(), nil)
	tl := &MatchTimeline{TickRate: 30, GameStartTick: 0, DurationSec: 2000}

	// 旧架构 Bug：godlike(priority=3, score=42) 覆盖 teamfight(priority=2, score=45) 时分值跌到 42！
	// 新架构：主类型仍取高优先级 godlike，分值取 max(42,45) + synergy(5) = 50，且融合 Tags/KeyEvents。
	moments := []Moment{
		{
			Type:      TypeTeamfight,
			StartSec:  500,
			EndSec:    510,
			Score:     45,
			Priority:  2,
			Tags:      []string{"teamfight"},
			KeyEvents: []KeyEvent{{Sec: 505, Type: "kill", Target: "npc_dota_hero_axe", Role: KeyEventRoleClimax, Weight: 5}},
			Reasons:   []string{"teamfight"},
		},
		{
			Type:      TypeGodlike,
			StartSec:  505,
			EndSec:    505,
			Score:     42,
			Priority:  3,
			Tags:      []string{"godlike", "streak"},
			KeyEvents: []KeyEvent{{Sec: 505, Type: TypeGodlike, Role: KeyEventRoleClimax, Weight: 7}},
			Reasons:   []string{"godlike"},
		},
	}

	clips := syn.Synthesize(moments, tl)
	if len(clips) != 1 {
		t.Fatalf("重叠事件应合并为 1 段，实际 %d", len(clips))
	}
	c := clips[0]
	if c.Type != TypeGodlike || c.Label != LabelGodlike {
		t.Fatalf("高优先级 godlike 应胜出，实际 %s/%s", c.Type, c.Label)
	}
	if c.Score != 50 {
		t.Fatalf("合并分值应为 max(42,45)+5 = 50（不得跌破 45），实际 %d", c.Score)
	}
	if len(c.Tags) != 3 {
		t.Fatalf("应去重融合 3 个标签，实际 %v", c.Tags)
	}
	if len(c.KeyEvents) != 2 {
		t.Fatalf("应保留 kill 与 godlike 两条 KeyEvent，实际 %+v", c.KeyEvents)
	}

	// 同类型重叠不得获得协同加分；多种不同类型协同加分应受 MaxSynergyBonus(15) 封顶。
	sameType := syn.Synthesize([]Moment{
		{Type: TypeDoubleKill, StartSec: 100, EndSec: 104, Score: 48, Priority: 4},
		{Type: TypeDoubleKill, StartSec: 108, EndSec: 112, Score: 48, Priority: 4},
	}, tl)
	if len(sameType) != 1 || sameType[0].Score != 48 {
		t.Fatalf("同类型重叠不应叠加协同加分，期望 48，实际 %+v", sameType)
	}

	fiveTypes := syn.Synthesize([]Moment{
		{Type: TypeTeamfight, StartSec: 800, EndSec: 808, Score: 45, Priority: 2},
		{Type: TypeGodlike, StartSec: 804, EndSec: 804, Score: 42, Priority: 3},
		{Type: TypeDoubleKill, StartSec: 804, EndSec: 806, Score: 48, Priority: 4},
		{Type: TypeClutchKill, StartSec: 805, EndSec: 806, Score: 55, Priority: 6},
		{Type: TypeAegisSnatch, StartSec: 807, EndSec: 807, Score: 60, Priority: 7},
	}, tl)
	if len(fiveTypes) != 1 || fiveTypes[0].Score != 60+15 {
		t.Fatalf("5 种不同类型协同加分应封顶为 60+15=75，实际 %+v", fiveTypes)
	}
}

func TestSynthesizerSmartDurationCapTrim(t *testing.T) {
	syn := NewClipSynthesizer(DefaultSynthesizerConfig(), nil)
	tl := &MatchTimeline{TickRate: 30, GameStartTick: 0, DurationSec: 2000}

	// 模拟真实 9118867283 47s 臃肿团战：原始跨度 [1600, 1633]，扩展后 [1592, 1638] (46s > 28s 上限)。
	// 主角核心收割在 1628s 与 1633s，1600.7s 仅为早期一次低权重助攻。
	moments := []Moment{
		{
			Type:           TypeTeamfight,
			StartSec:       1600.73,
			EndSec:         1633.0,
			Score:          45,
			Priority:       2,
			PreExpandSec:   8.0,
			PostExpandSec:  5.0,
			MaxDurationSec: 28.0,
			TargetKills:    2,
			KeyEvents: []KeyEvent{
				{Sec: 1600.73, Type: "assist", Target: "npc_dota_hero_lion", Role: KeyEventRoleAftermath, Weight: 2.0},
				{Sec: 1628.0, Type: "kill", Target: "npc_dota_hero_lina", Role: KeyEventRoleClimax, Weight: 5.0},
				{Sec: 1633.0, Type: "kill", Target: "npc_dota_hero_abaddon", Role: KeyEventRoleClimax, Weight: 5.0},
			},
		},
	}

	clips := syn.Synthesize(moments, tl)
	if len(clips) != 1 {
		t.Fatalf("期望 1 段，实际 %d", len(clips))
	}
	c := clips[0]
	dur := c.EndSec - c.StartSec
	if dur > 28.05 {
		t.Fatalf("团战裁切后时长 %.2fs 超过上限 28s ([%.2f, %.2f])", dur, c.StartSec, c.EndSec)
	}
	if c.StartSec > 1628.0 || c.EndSec < 1633.0 {
		t.Fatalf("裁切窗口 [%.2f, %.2f] 必须完整保留 1628s 与 1633s 两次主角击杀", c.StartSec, c.EndSec)
	}
	if len(c.KeyEvents) != 2 {
		t.Fatalf("裁切后应保留 2 次高权重击杀事件，实际 %+v", c.KeyEvents)
	}
}

func TestSynthesizerGradedFallbackAndTopNCap(t *testing.T) {
	syn := NewClipSynthesizer(DefaultSynthesizerConfig(), nil)
	tl := &MatchTimeline{TickRate: 30, GameStartTick: 0, DurationSec: 2500}

	t.Run("兜底按 Score DESC -> 紧凑度 -> 较晚发生择优", func(t *testing.T) {
		moments := []Moment{
			// 3 个纯助攻团战（同分 30）：第 1 个跨度 18s，第 2 个跨度 6s（500s），第 3 个跨度 6s（1500s）
			{Type: TypeTeamfight, StartSec: 200, EndSec: 218, Score: 30, Category: CategoryFallback, AssistOnly: true},
			{Type: TypeTeamfight, StartSec: 500, EndSec: 506, Score: 30, Category: CategoryFallback, AssistOnly: true},
			{Type: TypeTeamfight, StartSec: 1500, EndSec: 1506, Score: 30, Category: CategoryFallback, AssistOnly: true},
			// 1 个单杀（分值 35 > 30）
			{Type: TypeSoloKill, StartSec: 900, EndSec: 900, Score: 35, Category: CategoryFallback, TargetKills: 1},
		}
		clips := syn.Synthesize(moments, tl)
		if len(clips) != 2 {
			t.Fatalf("期望兜底保留 2 段，实际 %d: %+v", len(clips), clips)
		}
		// 900s 单杀(35) + 1500s 紧凑且更晚的纯助攻团战(30) 胜出，按时间序输出。
		if clips[0].Type != TypeSoloKill || clips[1].Type != TypeTeamfight || clips[1].StartSec < 1480 {
			t.Fatalf("兜底择优结果不符: %+v", clips)
		}
	})

	t.Run("Top-N 封顶 5 段且按时间序重新编号", func(t *testing.T) {
		moments := []Moment{
			{Type: TypeGodlike, StartSec: 100, EndSec: 100, Score: 42, Priority: 3},
			{Type: TypeTeamfight, StartSec: 200, EndSec: 210, Score: 45, Priority: 2},
			{Type: TypeDoubleKill, StartSec: 300, EndSec: 305, Score: 48, Priority: 4},
			{Type: TypeTripleKill, StartSec: 400, EndSec: 408, Score: 50, Priority: 5},
			{Type: TypeClutchKill, StartSec: 500, EndSec: 503, Score: 55, Priority: 6},
			{Type: TypeAegisSnatch, StartSec: 600, EndSec: 600, Score: 60, Priority: 7},
			{Type: TypeRampage, StartSec: 700, EndSec: 715, Score: 100, Priority: 11},
		}
		clips := syn.Synthesize(moments, tl)
		if len(clips) != MaxClips {
			t.Fatalf("期望最多 %d 段，实际 %d", MaxClips, len(clips))
		}
		wantTypes := []string{TypeDoubleKill, TypeTripleKill, TypeClutchKill, TypeAegisSnatch, TypeRampage}
		for i, want := range wantTypes {
			if clips[i].Type != want || clips[i].ID != clipID(i+1) {
				t.Fatalf("clip[%d] = %+v，期望 type=%s id=%s", i, clips[i], want, clipID(i+1))
			}
		}
	})
}

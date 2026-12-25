package analyzer

import (
	"fmt"
	"testing"
)

const taNPC = "npc_dota_hero_templar_assassin"

func newTestTimelineWithKills(targetIdx int, heroNPC string, kills []float64, deaths []float64, multis []MultikillRecord) *MatchTimeline {
	enemyNPC := "npc_dota_hero_axe"
	if heroNPC == enemyNPC {
		enemyNPC = "npc_dota_hero_lina"
	}
	targetTeam := TeamOfIndex(targetIdx)
	enemyIdx := 5
	enemyTeam := TeamDire
	if targetTeam == TeamDire {
		enemyIdx = 0
		enemyTeam = TeamRadiant
	}
	tl := &MatchTimeline{
		MatchID:       1001,
		TickRate:      30,
		GameStartTick: 0,
		DurationSec:   3600,
		Target:        &Player{Index: targetIdx, Slot: playerSlot(targetIdx), Team: targetTeam, HeroNPC: heroNPC},
		Players: map[int]*Player{
			targetIdx: {Index: targetIdx, Slot: playerSlot(targetIdx), Team: targetTeam, HeroNPC: heroNPC},
			enemyIdx:  {Index: enemyIdx, Slot: playerSlot(enemyIdx), Team: enemyTeam, HeroNPC: enemyNPC},
		},
		Multikills: multis,
	}
	for _, s := range kills {
		tl.Kills = append(tl.Kills, KillRecord{Sec: s, Attacker: heroNPC, Target: enemyNPC})
	}
	for _, s := range deaths {
		tl.Deaths = append(tl.Deaths, DeathRecord{Sec: s, Victim: heroNPC, Attacker: enemyNPC})
	}
	tl.Finalize()
	return tl
}

func momentsSummary(ms []Moment) string {
	if len(ms) == 0 {
		return "<空>"
	}
	s := ""
	for i, m := range ms {
		if i > 0 {
			s += "; "
		}
		s += fmt.Sprintf("%s [%.2f,%.2f]", m.Type, m.StartSec, m.EndSec)
	}
	return s
}

// 引擎记录从第 2 杀才开始，高光起点必须取真实击杀链的首杀。
func TestMultikillDetectorUsesChainStart(t *testing.T) {
	tl := newTestTimelineWithKills(3, taNPC, []float64{100, 110, 120}, nil, []MultikillRecord{
		{Sec: 110, Attacker: taNPC, Count: 2},
		{Sec: 120, Attacker: taNPC, Count: 3},
	})
	got := MultikillDetector{}.Detect(tl)
	if len(got) != 1 {
		t.Fatalf("期望 1 个事件，实际 %d: %s", len(got), momentsSummary(got))
	}
	if got[0].Type != TypeTripleKill || !almost(got[0].StartSec, 100) || !almost(got[0].EndSec, 120) {
		t.Fatalf("三杀应覆盖 [100,120]，实际 %s", momentsSummary(got))
	}
}

// 击杀来自守卫/召唤物时击杀日志缺条目，引擎人数更高：类型按引擎、起点按击杀链。
func TestMultikillDetectorEngineCountWins(t *testing.T) {
	tl := newTestTimelineWithKills(3, taNPC, []float64{100, 110, 120}, nil, []MultikillRecord{
		{Sec: 110, Attacker: taNPC, Count: 2},
		{Sec: 120, Attacker: taNPC, Count: 3},
		{Sec: 130, Attacker: taNPC, Count: 4},
		{Sec: 140, Attacker: taNPC, Count: 5},
	})
	got := MultikillDetector{}.Detect(tl)
	if len(got) != 1 {
		t.Fatalf("期望 1 个事件，实际 %d: %s", len(got), momentsSummary(got))
	}
	if got[0].Type != TypeRampage || !almost(got[0].StartSec, 100) || !almost(got[0].EndSec, 140) {
		t.Fatalf("应以引擎人数判暴走并取击杀链起点 [100,140]，实际 %s", momentsSummary(got))
	}
}

// 完全没有击杀日志（例如全由召唤物补刀）时，按引擎记录的平均间隔反推首杀：
// 引擎首条记录是第 2 杀，3 连杀只有一个间隔，因此首杀 = 110 - (120-110)。
func TestMultikillDetectorFallbackStart(t *testing.T) {
	tl := newTestTimelineWithKills(3, taNPC, nil, nil, []MultikillRecord{
		{Sec: 110, Attacker: taNPC, Count: 2},
		{Sec: 120, Attacker: taNPC, Count: 3},
	})
	got := MultikillDetector{}.Detect(tl)
	if len(got) != 1 {
		t.Fatalf("期望 1 个事件，实际 %d: %s", len(got), momentsSummary(got))
	}
	if got[0].Type != TypeTripleKill || !almost(got[0].StartSec, 100) || !almost(got[0].EndSec, 120) {
		t.Fatalf("应回推到 [100,120]，实际 %s", momentsSummary(got))
	}
}

// 非目标英雄（即便在 0 号位）不能被误认；真正属于 0 号玩家的记录必须计入。
func TestMultikillDetectorUnknownAttacker(t *testing.T) {
	tl := newTestTimelineWithKills(0, taNPC, nil, nil, []MultikillRecord{
		{Sec: 110, Attacker: "npc_dota_hero_axe", Count: 4},
	})
	if got := (MultikillDetector{}).Detect(tl); len(got) != 0 {
		t.Fatalf("非目标英雄不应产出事件，实际 %s", momentsSummary(got))
	}

	tl2 := newTestTimelineWithKills(0, "npc_dota_hero_axe", []float64{100, 105, 110}, nil, []MultikillRecord{
		{Sec: 110, Attacker: "npc_dota_hero_axe", Count: 3},
	})
	got := MultikillDetector{}.Detect(tl2)
	if len(got) != 1 || got[0].Type != TypeTripleKill {
		t.Fatalf("0 号玩家的三杀应产出事件，实际 %s", momentsSummary(got))
	}
}

// 引擎没有任何连杀记录时退回真实击杀链聚合。
func TestMultikillDetectorKillLogFallback(t *testing.T) {
	tl := newTestTimelineWithKills(3, taNPC, []float64{100, 115, 130, 147}, nil, nil)
	got := MultikillDetector{}.Detect(tl)
	if len(got) != 1 || got[0].Type != TypeUltraKill || !almost(got[0].StartSec, 100) || !almost(got[0].EndSec, 147) {
		t.Fatalf("应按击杀链产出 ultra_kill [100,147]，实际 %s", momentsSummary(got))
	}
}

// 两条互不相干的引擎连杀链不能被合成一条。
func TestMultikillDetectorChainsSplit(t *testing.T) {
	tl := newTestTimelineWithKills(3, taNPC, nil, nil, []MultikillRecord{
		{Sec: 100, Attacker: taNPC, Count: 2},
		{Sec: 110, Attacker: taNPC, Count: 3},
		{Sec: 200, Attacker: taNPC, Count: 2},
		{Sec: 210, Attacker: taNPC, Count: 3},
	})
	chains := timelineEngineMultikillChains(tl.Multikills, taNPC)
	if len(chains) != 2 {
		t.Fatalf("应切成 2 条链，实际 %d: %+v", len(chains), chains)
	}
	if !almost(chains[0].FirstSec, 100) || !almost(chains[0].LastSec, 110) || chains[0].Count != 3 {
		t.Fatalf("第 1 条链不符: %+v", chains[0])
	}
	if !almost(chains[1].FirstSec, 200) || !almost(chains[1].LastSec, 210) || chains[1].Count != 3 {
		t.Fatalf("第 2 条链不符: %+v", chains[1])
	}
}

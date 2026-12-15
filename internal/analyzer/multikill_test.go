package analyzer

import (
	"fmt"
	"math"
	"testing"
)

// 测试内统一按 30 tick/秒换算，tick 0 即游戏时间 0。
func tickToSec(tick uint32) float64 { return float64(tick) / 30 }

const taNPC = "npc_dota_hero_templar_assassin"

func mkMulti(sec float64, count int) multikill {
	return multikill{tick: uint32(math.Round(sec * 30)), attacker: taNPC, count: count}
}

func eventsOf(t *testing.T, events []Event) string {
	t.Helper()
	if len(events) == 0 {
		return "<空>"
	}
	s := ""
	for i, e := range events {
		if i > 0 {
			s += "; "
		}
		s += fmt.Sprintf("%s [%.2f,%.2f]", e.Type, e.StartSec, e.EndSec)
	}
	return s
}

// 引擎记录从第 2 杀才开始，高光起点必须取真实击杀链的首杀。
func TestTargetMultikillEventsUsesChainStart(t *testing.T) {
	multi := []multikill{mkMulti(110, 2), mkMulti(120, 3)}
	got := targetMultikillEvents(multi, map[string]int{taNPC: 3}, 3, tickToSec, []float64{100, 110, 120}, nil)
	if len(got) != 1 {
		t.Fatalf("期望 1 个事件，实际 %d: %s", len(got), eventsOf(t, got))
	}
	if got[0].Type != TypeTripleKill || !almost(got[0].StartSec, 100) || !almost(got[0].EndSec, 120) {
		t.Fatalf("三杀应覆盖 [100,120]，实际 %s", eventsOf(t, got))
	}
}

// 击杀来自守卫/召唤物时击杀日志缺条目，引擎人数更高：类型按引擎、起点按击杀链。
func TestTargetMultikillEventsEngineCountWins(t *testing.T) {
	multi := []multikill{mkMulti(110, 2), mkMulti(120, 3), mkMulti(130, 4), mkMulti(140, 5)}
	got := targetMultikillEvents(multi, map[string]int{taNPC: 3}, 3, tickToSec, []float64{100, 110, 120}, nil)
	if len(got) != 1 {
		t.Fatalf("期望 1 个事件，实际 %d: %s", len(got), eventsOf(t, got))
	}
	if got[0].Type != TypeRampage || !almost(got[0].StartSec, 100) || !almost(got[0].EndSec, 140) {
		t.Fatalf("应以引擎人数判暴走并取击杀链起点 [100,140]，实际 %s", eventsOf(t, got))
	}
}

// 完全没有击杀日志（例如全由召唤物补刀）时，按引擎记录的平均间隔反推首杀：
// 引擎首条记录是第 2 杀，3 连杀只有一个间隔，因此首杀 = 110 - (120-110)。
func TestTargetMultikillEventsFallbackStart(t *testing.T) {
	multi := []multikill{mkMulti(110, 2), mkMulti(120, 3)}
	got := targetMultikillEvents(multi, map[string]int{taNPC: 3}, 3, tickToSec, nil, nil)
	if len(got) != 1 {
		t.Fatalf("期望 1 个事件，实际 %d: %s", len(got), eventsOf(t, got))
	}
	if got[0].Type != TypeTripleKill || !almost(got[0].StartSec, 100) || !almost(got[0].EndSec, 120) {
		t.Fatalf("应回推到 [100,120]，实际 %s", eventsOf(t, got))
	}
}

// 玩家索引 0 不能被「playerOf 缺失」的零值误认。
func TestTargetMultikillEventsUnknownAttacker(t *testing.T) {
	multi := []multikill{{tick: 3300, attacker: "npc_dota_hero_axe", count: 4}}
	got := targetMultikillEvents(multi, map[string]int{}, 0, tickToSec, nil, nil)
	if len(got) != 0 {
		t.Fatalf("未知击杀者不应产出事件，实际 %s", eventsOf(t, got))
	}
	// 反过来，真正属于 0 号玩家的记录必须计入。
	got = targetMultikillEvents([]multikill{{tick: 3300, attacker: "npc_dota_hero_axe", count: 3}},
		map[string]int{"npc_dota_hero_axe": 0}, 0, tickToSec, []float64{100, 105, 110}, nil)
	if len(got) != 1 || got[0].Type != TypeTripleKill {
		t.Fatalf("0 号玩家的三杀应产出事件，实际 %s", eventsOf(t, got))
	}
}

// 引擎没有任何连杀记录时退回真实击杀链聚合。
func TestTargetMultikillEventsKillLogFallback(t *testing.T) {
	got := targetMultikillEvents(nil, map[string]int{taNPC: 3}, 3, tickToSec, []float64{100, 115, 130, 147}, nil)
	if len(got) != 1 || got[0].Type != TypeUltraKill || !almost(got[0].StartSec, 100) || !almost(got[0].EndSec, 147) {
		t.Fatalf("应按击杀链产出 ultra_kill [100,147]，实际 %s", eventsOf(t, got))
	}
}

// 两条互不相干的引擎连杀链不能被合成一条。
func TestEngineMultikillChainsSplit(t *testing.T) {
	multi := []multikill{mkMulti(100, 2), mkMulti(110, 3), mkMulti(200, 2), mkMulti(210, 3)}
	chains := engineMultikillChains(multi, map[string]int{taNPC: 3}, 3, tickToSec)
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

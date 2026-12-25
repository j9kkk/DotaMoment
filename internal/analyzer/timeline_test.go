package analyzer

import (
	"math"
	"testing"

	"github.com/j9kkk/dotamoment/internal/catalog"
)

func TestMatchTimelineQueryHelpers(t *testing.T) {
	tl := &MatchTimeline{
		MatchID:       999,
		TickRate:      30,
		GameStartTick: 3000,
		DurationSec:   2000,
		Winner:        TeamRadiant,
		Target:        &Player{Index: 0, Slot: 0, Team: TeamRadiant, HeroNPC: "npc_dota_hero_invoker"},
		Players: map[int]*Player{
			0: {Index: 0, Slot: 0, Team: TeamRadiant, HeroNPC: "npc_dota_hero_invoker"},
			1: {Index: 1, Slot: 1, Team: TeamRadiant, HeroNPC: "npc_dota_hero_lion"},
			5: {Index: 5, Slot: 128, Team: TeamDire, HeroNPC: "npc_dota_hero_axe"},
			6: {Index: 6, Slot: 129, Team: TeamDire, HeroNPC: "npc_dota_hero_lina"},
		},
		Deaths: []DeathRecord{
			{Sec: 510, Victim: "npc_dota_hero_invoker", Attacker: "npc_dota_hero_axe"},
			{Sec: 205, Victim: "npc_dota_hero_axe", Attacker: "npc_dota_hero_invoker", TargetParticipated: true, TargetKilled: true},
		},
		Damages: []DamageRecord{
			{Sec: 203, Attacker: "npc_dota_hero_invoker", AttackerIsHero: true, Target: "npc_dota_hero_axe", Value: 450, RemainingHP: 120},
			{Sec: 198, Attacker: "npc_dota_hero_axe", AttackerIsHero: true, Target: "npc_dota_hero_invoker", Value: 300, RemainingHP: 500},
			{Sec: 201, Attacker: "npc_dota_hero_invoker", AttackerIsHero: true, Target: "npc_dota_hero_axe", Value: 250, RemainingHP: 570},
		},
		Casts: []CastRecord{
			{Sec: 200, Caster: "npc_dota_hero_invoker", Ability: "invoker_sun_strike"},
			{Sec: 196, Caster: "npc_dota_hero_invoker", Ability: "item_blink", IsItem: true, IsMobility: true},
		},
		HeroPositions: map[string][]HeroPosSample{
			"npc_dota_hero_invoker": {
				{Sec: 202, X: 1000, Y: 2000},
				{Sec: 200, X: 800, Y: 2000},
			},
			"npc_dota_hero_axe": {
				{Sec: 200, X: 800, Y: 5000},
				{Sec: 202, X: 1000, Y: 5000},
			},
		},
		HeroMaxHPs: map[string][]HeroMaxHPSample{
			"npc_dota_hero_invoker": {
				{Sec: 600, MaxHP: 1800},
				{Sec: 10, MaxHP: 700},
			},
		},
	}

	// 未调用 Finalize 前也应可正确查询。
	if got := tl.DamagesBy("npc_dota_hero_invoker", 200, 204); len(got) != 2 {
		t.Fatalf("Finalize 前 DamagesBy 期望 2 条，实际 %d", len(got))
	}

	tl.Finalize()

	// 自动推导 EnemyDeaths 与 PlayerOfNPC。
	if len(tl.EnemyDeaths) != 1 || tl.EnemyDeaths[0].Victim != "npc_dota_hero_axe" || !tl.EnemyDeaths[0].TargetKilled {
		t.Fatalf("Finalize 自动推导 EnemyDeaths 不符: %+v", tl.EnemyDeaths)
	}
	if !tl.IsEnemy("npc_dota_hero_axe") || tl.IsEnemy("npc_dota_hero_lion") || !tl.IsAlly("npc_dota_hero_lion") {
		t.Fatal("IsEnemy / IsAlly 判定异常")
	}
	if slot := tl.SlotOfNPC("npc_dota_hero_axe"); slot == nil || *slot != 128 {
		t.Fatalf("SlotOfNPC(axe) 期望 128，实际 %v", slot)
	}

	// SurvivedAfter
	if !tl.SurvivedAfter("npc_dota_hero_invoker", 500, 5) {
		t.Fatal("500..505 未阵亡应返回 true")
	}
	if tl.SurvivedAfter("npc_dota_hero_invoker", 505, 10) {
		t.Fatal("510s 阵亡应返回 false")
	}
	if tl.SurvivedAfter("npc_dota_hero_invoker", 510, 5) {
		t.Fatal("精确阵亡时刻 510s 应返回 false")
	}

	// DamagesTo / DamagesBy / CastsBy（二进制查找路径）
	if got := tl.DamagesBy("npc_dota_hero_invoker", 200, 204); len(got) != 2 || !almost(got[0].Sec, 201) || !almost(got[1].Sec, 203) {
		t.Fatalf("DamagesBy 结果不符: %+v", got)
	}
	if got := tl.DamagesTo("npc_dota_hero_invoker", 195, 200); len(got) != 1 || got[0].Value != 300 {
		t.Fatalf("DamagesTo 结果不符: %+v", got)
	}
	if got := tl.CastsBy("npc_dota_hero_invoker", 195, 201); len(got) != 2 || got[0].Ability != "item_blink" {
		t.Fatalf("CastsBy 结果不符: %+v", got)
	}

	// HeroPosAt 线性插值 + DistanceBetween
	x, y, ok := tl.HeroPosAt("npc_dota_hero_invoker", 201)
	if !ok || !almost(x, 900) || !almost(y, 2000) {
		t.Fatalf("HeroPosAt(201) 线性插值期望 (900,2000)，实际 (%.2f,%.2f,%v)", x, y, ok)
	}
	dist, ok := tl.DistanceBetween("npc_dota_hero_invoker", "npc_dota_hero_axe", 201)
	if !ok || math.Abs(dist-3000) > 1e-6 {
		t.Fatalf("DistanceBetween(201) 期望 3000，实际 %.2f (%v)", dist, ok)
	}
	if _, ok := tl.DistanceBetween("npc_dota_hero_invoker", "npc_dota_hero_missing", 201); ok {
		t.Fatal("缺失英雄 DistanceBetween 应返回 false")
	}

	// HeroMaxHPAt
	if mh, ok := tl.HeroMaxHPAt("npc_dota_hero_invoker", 300); !ok || mh != 700 {
		t.Fatalf("HeroMaxHPAt(300) 期望 700，实际 %d (%v)", mh, ok)
	}
	if mh, ok := tl.HeroMaxHPAt("npc_dota_hero_invoker", 700); !ok || mh != 1800 {
		t.Fatalf("HeroMaxHPAt(700) 期望 1800，实际 %d (%v)", mh, ok)
	}

	// CombatStartBefore 应回溯到 196s 跳刀切入时刻。
	if start := tl.CombatStartBefore("npc_dota_hero_invoker", 205, 12); !almost(start, 196) {
		t.Fatalf("CombatStartBefore 期望 196，实际 %.2f", start)
	}
	if !IsMobilityAbility("item_blink") || !IsMobilityAbility("antimage_blink") || IsMobilityAbility("invoker_sun_strike") {
		t.Fatal("IsMobilityAbility 判定不符")
	}
}

func TestCatalogSingleSourceAndExtensibleRegistration(t *testing.T) {
	all := catalog.Default().AllScenes()
	if len(all) < 20 {
		t.Fatalf("Catalog 内置场景至少应包含 20 个 GA 场景，实际 %d", len(all))
	}
	tf, ok := LookupScene(TypeTeamfight)
	if !ok || tf.MaxDurationSec != 28.0 || tf.LabelCN != "高能团战" {
		t.Fatalf("teamfight SceneMeta 不符: %+v (%v)", tf, ok)
	}

	// 通过局部 Registry 注入自定义检测器元信息（零全局可变状态）。
	customMeta := SceneMeta{
		Type:           "blind_snipe_test_only",
		Label:          "BLIND SNIPE TEST",
		LabelCN:        "盲狙击杀",
		Category:       CategoryPrimary,
		BaseScore:      62,
		Priority:       7,
		PreExpandSec:   7.0,
		PostExpandSec:  4.0,
		MaxDurationSec: 18.0,
	}
	scenes := map[string]SceneMeta{customMeta.Type: customMeta}
	if got := sceneLabelCNFor("blind_snipe_test_only", "", scenes); got != "盲狙击杀" {
		t.Fatalf("自定义场景 sceneLabelCNFor 期望 盲狙击杀，实际 %q", got)
	}
	if got := sceneLabelFor("blind_snipe_test_only", scenes); got != "BLIND SNIPE TEST" {
		t.Fatalf("自定义场景 sceneLabelFor 期望 BLIND SNIPE TEST，实际 %q", got)
	}
}

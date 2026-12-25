package analyzer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func boolPtr(v bool) *bool { return &v }

func hasTag(tags []string, want string) bool {
	for _, t := range tags {
		if t == want {
			return true
		}
	}
	return false
}

func TestFiveNewSceneLabelsAndCatalog(t *testing.T) {
	cases := map[string]string{
		TypeSkillshotKill:  "预判狙杀",
		LabelSkillshotKill: "预判狙杀",
		TypeBigUltimate:    "完美团控",
		LabelBigUltimate:   "完美团控",
		TypeClutchSave:     "极限救人",
		LabelClutchSave:    "极限救人",
		TypeSoloOutplay:    "以少打多",
		LabelSoloOutplay:   "以少打多",
		TypeBurstDelete:    "瞬间秒杀",
		LabelBurstDelete:   "瞬间秒杀",
	}
	for in, want := range cases {
		if got := ClipLabelCN(in); got != want {
			t.Fatalf("ClipLabelCN(%q) = %q，期望 %q", in, got, want)
		}
	}
	ag, ok := LookupScene(TypeAegisSnatch)
	if !ok || !almost(ag.PostExpandSec, 8.0) {
		t.Fatalf("aegis_snatch PostExpandSec 应为 8.0，实际 %+v", ag)
	}
}

// 经典高光场景：卡尔提前预判女王跳刀落点，盲视野天火远距离击杀 -> skillshot_kill + 默认 hero_chase（保留 rule:skillshot_long_range）！
func TestSkillshotBlinkReadInvokerSunStrikeVsQoP(t *testing.T) {
	tl := baseTestTimeline()
	tl.Players[5] = &Player{Index: 5, Slot: 128, Steam32: 2001, Team: TeamDire, HeroNPC: "npc_dota_hero_queenofpain"}
	tl.Casts = []CastRecord{
		{Sec: 500.0, Caster: "npc_dota_hero_invoker", Ability: "invoker_sun_strike"},
		{Sec: 500.5, Caster: "npc_dota_hero_queenofpain", Ability: "queenofpain_blink", IsMobility: true},
	}
	tl.HeroPositions = map[string][]HeroPosSample{
		"npc_dota_hero_invoker": {{Sec: 500.0, X: -500, Y: 1000}, {Sec: 501.7, X: -500, Y: 1000}},
		"npc_dota_hero_queenofpain": {
			{Sec: 500.3, X: 1000, Y: 1000},
			{Sec: 500.6, X: 2100, Y: 1000}, // 位移 1100 >= 350
			{Sec: 501.7, X: 2100, Y: 1000},
		},
	}
	tl.Damages = []DamageRecord{
		{
			Sec:                   501.7,
			Attacker:              "npc_dota_hero_invoker",
			AttackerIsHero:        true,
			Target:                "npc_dota_hero_queenofpain",
			Inflictor:             "invoker_sun_strike",
			Value:                 520,
			RemainingHP:           0,
			MaxHP:                 1400,
			VisibleToAttackerTeam: boolPtr(false), // 盲视野命中
		},
	}
	tl.Kills = []KillRecord{
		{
			Sec:                   501.7,
			Attacker:              "npc_dota_hero_invoker",
			Target:                "npc_dota_hero_queenofpain",
			Inflictor:             "invoker_sun_strike",
			LongRange:             true,
			VisibleToAttackerTeam: boolPtr(false),
			Distance:              2600,
		},
	}

	eng := DefaultEngine()
	clips := eng.Analyze(tl)
	if len(clips) != 1 {
		t.Fatalf("期望 1 段预判狙杀，实际 %d: %+v", len(clips), clips)
	}
	c := clips[0]
	if c.Type != TypeSkillshotKill || c.Label != LabelSkillshotKill {
		t.Fatalf("类型应为 skillshot_kill，实际 %s/%s", c.Type, c.Label)
	}
	// Base 62 + blink_read(12) + fog_blind(8) + long_range(6) = 88
	if c.Score != 88 {
		t.Fatalf("复合信号叠加分值应为 88，实际 %d", c.Score)
	}
	for _, tag := range []string{"blink_read", "fog_blind", "long_range"} {
		if !hasTag(c.Tags, tag) {
			t.Fatalf("缺少标签 %q: %v", tag, c.Tags)
		}
	}
	if c.Camera == nil || c.Camera.Mode != ViewModeHeroChase || c.Camera.Reason != "rule:skillshot_long_range" || len(c.Camera.Cues) != 0 {
		t.Fatalf("默认配置下预判狙杀应为 hero_chase (rule:skillshot_long_range) 且无 cue，实际 %+v", c.Camera)
	}
	if strings.Contains(c.Summary, "第一视角") {
		t.Fatalf("默认 hero_chase 不应附带（第一视角）后缀，实际 %q", c.Summary)
	}
	hasSetupCast, hasClimaxKill := false, false
	for _, ke := range c.KeyEvents {
		if ke.Type == "cast" && ke.Role == KeyEventRoleSetup && ke.Detail == "invoker_sun_strike" {
			hasSetupCast = true
		}
		if ke.Type == "kill" && ke.Role == KeyEventRoleClimax && ke.Target == "npc_dota_hero_queenofpain" {
			hasClimaxKill = true
		}
	}
	if !hasSetupCast || !hasClimaxKill {
		t.Fatalf("KeyEvents 应同时含 setup(cast) 与 climax(kill): %+v", c.KeyEvents)
	}

	// 负例：纯 Spirit Vessel / Cold Snap 逃跑跳死、队友 AA 冰魂大招斩杀记在主角头上、以及近身可见平 A 均不应误判为 skillshot_kill。
	tlNeg := baseTestTimeline()
	tlNeg.Casts = []CastRecord{
		{Sec: 448, Caster: tlNeg.Target.HeroNPC, Ability: "invoker_cold_snap"},
	}
	tlNeg.Kills = []KillRecord{
		{Sec: 300, Attacker: tlNeg.Target.HeroNPC, Target: "npc_dota_hero_axe", Inflictor: "item_spirit_vessel", LongRange: true, Distance: 2500},
		{Sec: 452, Attacker: tlNeg.Target.HeroNPC, Target: "npc_dota_hero_pudge", Inflictor: "invoker_cold_snap", LongRange: true, Distance: 2200},
		{Sec: 500, Attacker: tlNeg.Target.HeroNPC, Target: "npc_dota_hero_abaddon", Inflictor: "ancient_apparition_ice_blast", LongRange: true, Distance: 2600},
		{Sec: 600, Attacker: tlNeg.Target.HeroNPC, Target: "npc_dota_hero_lina", Inflictor: "", VisibleToAttackerTeam: boolPtr(true), Distance: 400},
	}
	tlNeg.Finalize()
	if got := (SkillshotKillDetector{}).Detect(tlNeg); len(got) != 0 {
		t.Fatalf("DoT 跳死、队友冰魂大招斩杀与近身击杀不应触发 skillshot_kill: %+v", got)
	}
}

func TestClutchKillUpgraded(t *testing.T) {
	det := ClutchKillDetector{}

	t.Run("按 MaxHP 比例判定(13%<=15%) + 存活满分 + 极残血<=8%加分", func(t *testing.T) {
		tl := baseTestTimeline()
		tl.Damages = []DamageRecord{
			// 3000 MaxHP 剩 400 HP (13.3% <= 15%，即便 >200 绝对血量也应命中)
			{Sec: 300, Attacker: "npc_dota_hero_axe", AttackerIsHero: true, Target: tl.Target.HeroNPC, Value: 600, RemainingHP: 400, MaxHP: 3000},
			// 极残血 200/3000 (6.7% <= 8%)
			{Sec: 700, Attacker: "npc_dota_hero_lina", AttackerIsHero: true, Target: tl.Target.HeroNPC, Value: 500, RemainingHP: 200, MaxHP: 3000},
		}
		tl.Kills = []KillRecord{
			{Sec: 304, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_axe"},
			{Sec: 703, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_lina"},
		}
		tl.Finalize()

		got := det.Detect(tl)
		if len(got) != 2 {
			t.Fatalf("期望 2 次残血反杀，实际 %d: %+v", len(got), got)
		}
		if got[0].Score != 55 || !hasTag(got[0].Tags, "clutch_survived") || got[0].KeyEvents[0].Detail != "hp_13%" {
			t.Fatalf("第 1 次残血反杀不符: %+v", got[0])
		}
		if got[1].Score != 60 || !hasTag(got[1].Tags, "clutch_survived") || got[1].KeyEvents[0].Detail != "hp_7%" {
			t.Fatalf("第 2 次极残血反杀应得 60 分与 hp_7%%: %+v", got[1])
		}
	})

	t.Run("反杀后 2.5s 内阵亡降权为 42 (clutch_trade)", func(t *testing.T) {
		tl := baseTestTimeline()
		tl.Damages = []DamageRecord{
			{Sec: 400, Attacker: "npc_dota_hero_axe", AttackerIsHero: true, Target: tl.Target.HeroNPC, Value: 500, RemainingHP: 100, MaxHP: 1200},
		}
		tl.Kills = []KillRecord{{Sec: 403, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_axe"}}
		tl.Deaths = []DeathRecord{{Sec: 404.5, Victim: tl.Target.HeroNPC, Attacker: "npc_dota_hero_lina"}}
		tl.Finalize()

		got := det.Detect(tl)
		if len(got) != 1 || got[0].Score != 42 || !hasTag(got[0].Tags, "clutch_trade") {
			t.Fatalf("1 换 1 残血反杀应降权 42 + clutch_trade: %+v", got)
		}
	})

	t.Run("仅防御塔/野怪打残无敌方英雄交战不触发", func(t *testing.T) {
		tl := baseTestTimeline()
		tl.Damages = []DamageRecord{
			{Sec: 200, Attacker: "npc_dota_badguys_tower1_mid", AttackerIsHero: false, Target: tl.Target.HeroNPC, Value: 300, RemainingHP: 90, MaxHP: 1000},
		}
		tl.Kills = []KillRecord{{Sec: 203, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_sniper", Inflictor: "invoker_sun_strike"}}
		tl.Finalize()

		if got := det.Detect(tl); len(got) != 0 {
			t.Fatalf("非敌方英雄交战打残不应误报 clutch_kill: %+v", got)
		}
	})
}

func TestBuybackTurnaroundActiveActionGuard(t *testing.T) {
	det := BuybackTurnaroundDetector{}

	// 仅死前残留 DoT 拿到击杀、买活后无任何伤害/施法 -> 过滤掉！
	tlLingering := baseTestTimeline()
	tlLingering.Buybacks = []BuybackEvent{{Sec: 1000, PlayerIdx: 0, HeroNPC: tlLingering.Target.HeroNPC}}
	tlLingering.Damages = []DamageRecord{
		{Sec: 980, Attacker: tlLingering.Target.HeroNPC, AttackerIsHero: true, Target: "npc_dota_hero_axe", Value: 200, RemainingHP: 100},
	}
	tlLingering.EnemyDeaths = []CombatDeath{
		{Sec: 1005, Victim: "npc_dota_hero_axe", TargetParticipated: true, TargetKilled: true},
	}
	tlLingering.Finalize()
	if got := det.Detect(tlLingering); len(got) != 0 {
		t.Fatalf("买活后无主动施法/伤害不应误报 buyback_turnaround: %+v", got)
	}

	// 买活后主动施法参战 -> 正常触发并含 buyback setup KeyEvent。
	tlLingering.Casts = []CastRecord{{Sec: 1002, Caster: tlLingering.Target.HeroNPC, Ability: "item_tpscroll", IsItem: true, IsMobility: true}}
	tlLingering.Finalize()
	got := det.Detect(tlLingering)
	if len(got) != 1 || len(got[0].KeyEvents) == 0 || got[0].KeyEvents[0].Type != "buyback" || got[0].KeyEvents[0].Role != KeyEventRoleSetup {
		t.Fatalf("买活主动参战应触发且含 buyback setup KeyEvent: %+v", got)
	}
}

func TestBurstDeleteDetector(t *testing.T) {
	det := BurstDeleteDetector{}
	tl := baseTestTimeline()
	tl.Damages = []DamageRecord{
		// 1.2s 内对 1600 MaxHP 敌方从 90% 血打满 85% 爆发秒杀
		{Sec: 500.0, Attacker: tl.Target.HeroNPC, AttackerIsHero: true, Target: "npc_dota_hero_lina", Value: 700, RemainingHP: 740, MaxHP: 1600},
		{Sec: 501.2, Attacker: tl.Target.HeroNPC, AttackerIsHero: true, Target: "npc_dota_hero_lina", Value: 740, RemainingHP: 0, MaxHP: 1600},
		// 致死暴击一刀 60% MaxHP
		{Sec: 900.0, Attacker: tl.Target.HeroNPC, AttackerIsHero: true, Target: "npc_dota_hero_sniper", Value: 1200, RemainingHP: 0, MaxHP: 2000, IsCrit: true},
		// 负例：残血收割（起手前仅 30% 血）
		{Sec: 1200.0, Attacker: tl.Target.HeroNPC, AttackerIsHero: true, Target: "npc_dota_hero_pudge", Value: 600, RemainingHP: 0, MaxHP: 2000},
	}
	tl.Kills = []KillRecord{
		{Sec: 501.2, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_lina"},
		{Sec: 900.0, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_sniper"},
		{Sec: 1200.0, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_pudge"},
	}
	tl.Finalize()

	got := det.Detect(tl)
	if len(got) != 2 {
		t.Fatalf("期望 2 次瞬间秒杀（排除残血收割），实际 %d: %+v", len(got), got)
	}
	if got[0].Type != TypeBurstDelete || !hasTag(got[1].Tags, "crit_delete") || got[1].Score != 58 {
		t.Fatalf("burst_delete 结果不符: %+v", got)
	}
}

func TestBigUltimateDetector(t *testing.T) {
	det := BigUltimateDetector{}
	tl := baseTestTimeline()
	// 模拟现代回放 MODIFIER_ADD 中 is_ultimate_ability 恒为 false，仅靠 stun/motion/modifier 名判定。
	tl.Modifiers = []ModifierRecord{
		{Sec: 800.0, Caster: tl.Target.HeroNPC, Target: "npc_dota_hero_axe", Modifier: "modifier_invoker_tornado", Duration: 2.0, IsMotionCtrl: true},
		{Sec: 800.1, Caster: tl.Target.HeroNPC, Target: "npc_dota_hero_lina", Modifier: "modifier_invoker_tornado", Duration: 2.0, IsMotionCtrl: true},
		{Sec: 800.3, Caster: tl.Target.HeroNPC, Target: "npc_dota_hero_pudge", Modifier: "modifier_invoker_tornado", Duration: 2.0, IsMotionCtrl: true},
		{Sec: 800.4, Caster: tl.Target.HeroNPC, Target: "npc_dota_hero_sniper", Modifier: "modifier_invoker_tornado", Duration: 2.0, IsMotionCtrl: true},
		// 负例：1400s 吹起 3 人但后续仅 1 杀
		{Sec: 1400.0, Caster: tl.Target.HeroNPC, Target: "npc_dota_hero_axe", Modifier: "modifier_invoker_tornado", Duration: 2.0, IsMotionCtrl: true},
		{Sec: 1400.1, Caster: tl.Target.HeroNPC, Target: "npc_dota_hero_lina", Modifier: "modifier_invoker_tornado", Duration: 2.0, IsMotionCtrl: true},
		{Sec: 1400.2, Caster: tl.Target.HeroNPC, Target: "npc_dota_hero_pudge", Modifier: "modifier_invoker_tornado", Duration: 2.0, IsMotionCtrl: true},
	}
	tl.EnemyDeaths = []CombatDeath{
		{Sec: 803.0, Victim: "npc_dota_hero_lina", TargetParticipated: true},
		{Sec: 805.0, Victim: "npc_dota_hero_sniper", TargetParticipated: true},
		{Sec: 1404.0, Victim: "npc_dota_hero_axe", TargetParticipated: true},
	}
	tl.Finalize()

	got := det.Detect(tl)
	if len(got) != 1 {
		t.Fatalf("期望 1 次完美团控，实际 %d: %+v", len(got), got)
	}
	// 4 人团控：58 + 4 = 62
	if got[0].Score != 62 || got[0].KeyEvents[0].Type != "ultimate" || got[0].KeyEvents[0].Role != KeyEventRoleClimax {
		t.Fatalf("4 人团控结果不符: %+v", got[0])
	}
}

func TestClutchSaveDetector(t *testing.T) {
	det := ClutchSaveDetector{}
	tl := baseTestTimeline()
	// 1) 战斗日志推导治疗救人：队友 Lion 被 Axe 打到 120/1200 (10%)，主角治疗 280，Lion 存活 5s+
	tl.Damages = []DamageRecord{
		{Sec: 300.0, Attacker: "npc_dota_hero_axe", AttackerIsHero: true, Target: "npc_dota_hero_lion", Value: 400, RemainingHP: 120, MaxHP: 1200},
		// 2) 救人技能（薄葬/微光）：600s Lion 被打残，600.8s 获救存活
		{Sec: 600.0, Attacker: "npc_dota_hero_lina", AttackerIsHero: true, Target: "npc_dota_hero_lion", Value: 500, RemainingHP: 80, MaxHP: 1400},
		// 3) 负例：900s 治疗但队友 2s 后仍阵亡
		{Sec: 900.0, Attacker: "npc_dota_hero_pudge", AttackerIsHero: true, Target: "npc_dota_hero_lion", Value: 500, RemainingHP: 80, MaxHP: 1400},
	}
	tl.Heals = []HealRecord{
		{Sec: 301.0, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_lion", Inflictor: "item_mekansm", Value: 280},
		{Sec: 900.5, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_lion", Inflictor: "item_mekansm", Value: 280},
	}
	tl.Modifiers = []ModifierRecord{
		{Sec: 600.8, Caster: tl.Target.HeroNPC, Target: "npc_dota_hero_lion", Modifier: "modifier_dazzle_shallow_grave", Ability: "dazzle_shallow_grave", Duration: 5.0},
	}
	tl.Deaths = []DeathRecord{
		{Sec: 902.5, Victim: "npc_dota_hero_lion", Attacker: "npc_dota_hero_pudge"},
	}
	tl.Finalize()

	got := det.Detect(tl)
	if len(got) != 2 {
		t.Fatalf("期望 2 次极限救人（治疗 + 薄葬），实际 %d: %+v", len(got), got)
	}
	if got[0].Type != TypeClutchSave || got[1].Type != TypeClutchSave {
		t.Fatalf("类型不符: %+v", got)
	}
	hasSaveClimax := false
	for _, ke := range got[0].KeyEvents {
		if ke.Type == "save" && ke.Role == KeyEventRoleClimax {
			hasSaveClimax = true
		}
	}
	if !hasSaveClimax {
		t.Fatalf("clutch_save 应含 save climax KeyEvent: %+v", got[0].KeyEvents)
	}
}

func TestSoloOutplayDetector(t *testing.T) {
	det := SoloOutplayDetector{}
	tl := baseTestTimeline()
	// 1) 1v2 以少打多单杀 @ 400s
	tl.Damages = []DamageRecord{
		{Sec: 396, Attacker: "npc_dota_hero_axe", AttackerIsHero: true, Target: tl.Target.HeroNPC, Value: 200, RemainingHP: 800, MaxHP: 1200},
		{Sec: 398, Attacker: "npc_dota_hero_lina", AttackerIsHero: true, Target: tl.Target.HeroNPC, Value: 250, RemainingHP: 550, MaxHP: 1200},
		// 负例 @ 1100s：队友 Lion 帮忙打过伤害（非独立单杀）
		{Sec: 1097, Attacker: "npc_dota_hero_lion", AttackerIsHero: true, Target: "npc_dota_hero_pudge", Value: 300, RemainingHP: 400, MaxHP: 1600},
	}
	tl.Kills = []KillRecord{
		{Sec: 400, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_axe", AttackerLevel: 10, TargetLevel: 10},
		// 2) 越级单杀 @ 800s (11 级杀 14 级)
		{Sec: 800, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_sniper", AttackerLevel: 11, TargetLevel: 14},
		// 3) 负例：有助攻者
		{Sec: 1100, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_pudge", AttackerLevel: 12, TargetLevel: 15},
	}
	tl.Finalize()

	got := det.Detect(tl)
	if len(got) != 2 {
		t.Fatalf("期望 2 次以少打多/越级单杀，实际 %d: %+v", len(got), got)
	}
	if !hasTag(got[0].Tags, "outnumbered") || !hasTag(got[1].Tags, "underleveled") {
		t.Fatalf("solo_outplay 标签不符: %+v / %+v", got[0].Tags, got[1].Tags)
	}
}

func TestComposableEnrichersAndCameraDirectorDistanceRule(t *testing.T) {
	// SkillshotEnricher + ClutchEnricher + BurstEnricher 协同增强 double_kill，并触发 player_view。
	tl := baseTestTimeline()
	tl.Damages = []DamageRecord{
		{Sec: 499, Attacker: "npc_dota_hero_axe", AttackerIsHero: true, Target: tl.Target.HeroNPC, Value: 900, RemainingHP: 120, MaxHP: 1200},
		{Sec: 500, Attacker: tl.Target.HeroNPC, AttackerIsHero: true, Target: "npc_dota_hero_axe", Value: 1300, RemainingHP: 0, MaxHP: 1500},
	}
	tl.Kills = []KillRecord{
		{Sec: 500, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_axe"},
		{Sec: 506, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_sniper", Inflictor: "invoker_sun_strike", LongRange: true, Distance: 2800},
	}
	tl.Finalize()

	m := Moment{Type: TypeDoubleKill, StartSec: 500, EndSec: 506, Score: 48, PreExpandSec: 10, PostExpandSec: 5}
	(SkillshotEnricher{}).Enrich(tl, &m)
	(ClutchEnricher{}).Enrich(tl, &m)
	(BurstEnricher{}).Enrich(tl, &m)

	if !hasTag(m.Tags, "long_range") || !hasTag(m.Tags, "clutch") || !hasTag(m.Tags, TypeBurstDelete) {
		t.Fatalf("Enrichers 应补充 long_range + clutch + burst_delete 标签: %v", m.Tags)
	}
	if m.Score <= 48 {
		t.Fatalf("Enrichers 应带来正向加分，实际 %d", m.Score)
	}

	// CombatBoundaryEnricher 收紧平静对线前摇但保留 >=3s 铺垫。
	mShort := Moment{Type: TypeSoloKill, StartSec: 1000, EndSec: 1000, PreExpandSec: 8.0, PostExpandSec: 4.0}
	(CombatBoundaryEnricher{}).Enrich(tl, &mShort)
	if mShort.PreExpandSec < 3.0 || mShort.PreExpandSec > 5.01 {
		t.Fatalf("CombatBoundaryEnricher 应将平静单杀前扩收紧到 [3,5]s，实际 %.2f", mShort.PreExpandSec)
	}

	// CameraDirector: 默认配置下 skillshot_kill 无标签但距离 >=1600 -> hero_chase + rule:skillshot_long_range（无 cue）；
	// 近距离 -> hero_chase + default；ALLOW_PLAYER_VIEW=1 时兼容切 player_view。
	dir := NewCameraDirector(DefaultDirectorConfig())
	tlDist := baseTestTimeline()
	tlDist.Kills = []KillRecord{
		{Sec: 200, Attacker: tlDist.Target.HeroNPC, Target: "npc_dota_hero_axe", Distance: 1750},
		{Sec: 400, Attacker: tlDist.Target.HeroNPC, Target: "npc_dota_hero_lina", Distance: 450},
	}
	tlDist.Finalize()
	if p := dir.Plan(Clip{Type: TypeSkillshotKill, StartSec: 195, EndSec: 204}, tlDist); p.Mode != ViewModeHeroChase || p.Reason != "rule:skillshot_long_range" || len(p.Cues) != 0 {
		t.Fatalf("默认配置下 distance>=1600 的 skillshot_kill 应为 hero_chase (rule:skillshot_long_range) 且无 cue，实际 %+v", p)
	}
	if p := dir.Plan(Clip{Type: TypeSkillshotKill, StartSec: 395, EndSec: 404}, tlDist); p.Mode != ViewModeHeroChase || p.Reason != "default" {
		t.Fatalf("近距离无远距标签的击杀应保持 hero_chase (default)，实际 %+v", p)
	}

	t.Setenv("ALLOW_PLAYER_VIEW", "1")
	dirPV := NewCameraDirector(DefaultDirectorConfig())
	if p := dirPV.Plan(Clip{Type: TypeSkillshotKill, StartSec: 195, EndSec: 204}, tlDist); p.Mode != ViewModePlayerView || p.Reason != "rule:skillshot_long_range" {
		t.Fatalf("ALLOW_PLAYER_VIEW=1 时 distance>=1600 的 skillshot_kill 应切 player_view，实际 %+v", p)
	}
}

func TestPhase2RealReplaysAuditReport(t *testing.T) {
	replays := []int64{9118867283, 9135204570, 9109212944}
	for _, matchID := range replays {
		demPath := filepath.Join("..", "..", "data", "replays",
			func(id int64) string {
				if id == 9118867283 {
					return "9118867283.dem"
				}
				if id == 9135204570 {
					return "9135204570.dem"
				}
				return "9109212944.dem"
			}(matchID))
		if _, err := os.Stat(demPath); err != nil {
			t.Skipf("回放 %s 不存在，跳过", demPath)
		}
		h, err := ParseFile(demPath, Options{MatchID: matchID, Steam32ID: 172287252})
		if err != nil {
			t.Fatalf("ParseFile(%d) 失败: %v", matchID, err)
		}
		t.Logf("=== MATCH %d (%s slot=%d KDA=%d/%d/%d dur=%.2fs clips=%d) ===",
			matchID, h.HeroName, h.PlayerSlot, h.Kills, h.Deaths, h.Assists, h.MatchDurationSec, len(h.Clips))
		for _, c := range h.Clips {
			camMode := ""
			camReason := ""
			if c.Camera != nil {
				camMode = string(c.Camera.Mode)
				camReason = c.Camera.Reason
			}
			t.Logf("  %s | %s (%s) | %.2f-%.2fs (%.2fs) | score=%d | cam=%s(%s) | tags=%v | ke=%+v",
				c.ID, c.Type, c.Label, c.StartSec, c.EndSec, c.EndSec-c.StartSec, c.Score, camMode, camReason, c.Tags, c.KeyEvents)
		}
	}
}

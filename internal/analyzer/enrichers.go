package analyzer

import (
	"fmt"
	"math"
	"strings"
)

// SkillshotEnricher 为其他场景（如 double_kill / teamfight）中夹带的预判狙杀/盲杀/远距击杀
// 补充对应标签、施法前摇 KeyEvent 与有界加分，同时驱动 CameraDirector 自动规划视角。
type SkillshotEnricher struct{}

func (SkillshotEnricher) ID() string { return "skillshot_enricher" }

func (SkillshotEnricher) Enrich(tl *MatchTimeline, m *Moment) {
	if tl == nil || tl.Target == nil || m == nil || m.Type == TypeSkillshotKill {
		return
	}
	lo, hi := momentBounds(m)
	targetNPC := tl.TargetNPC()

	bestBonus := 0
	for _, k := range tl.Kills {
		if k.Attacker != targetNPC || k.Sec < lo-0.05 || k.Sec > hi+0.05 {
			continue
		}
		ev := evaluateSkillshotKill(tl, k)
		if !ev.matched {
			continue
		}
		m.Tags = dedupStrings(append(m.Tags, ev.tags...))
		m.Reasons = dedupStrings(append(m.Reasons, ev.reasons...))
		if ev.bonus > bestBonus {
			bestBonus = ev.bonus
		}
		if ev.setupCastSec > 0 && k.Sec-ev.setupCastSec >= 0.15 {
			m.KeyEvents = mergeKeyEvents(m.KeyEvents, []KeyEvent{{
				Sec:    round2(ev.setupCastSec),
				Type:   "cast",
				Role:   KeyEventRoleSetup,
				Weight: 3.5,
				Detail: k.Inflictor,
			}})
		}
	}
	if bestBonus > 0 {
		add := bestBonus / 2
		if add > 8 {
			add = 8
		}
		if add < 2 {
			add = 2
		}
		m.Score += add
	}
}

// ClutchEnricher 为非 clutch_kill 场景标注残血存活体验（<=15% HP 受敌方英雄攻击且随后存活）：
// 补充 clutch 标签、+5 分与 low_hp 前摇 KeyEvent。
type ClutchEnricher struct{}

func (ClutchEnricher) ID() string { return "clutch_enricher" }

func (ClutchEnricher) Enrich(tl *MatchTimeline, m *Moment) {
	if tl == nil || tl.Target == nil || m == nil || m.Type == TypeClutchKill {
		return
	}
	lo, hi := momentBounds(m)
	targetNPC := tl.TargetNPC()

	if !tl.SurvivedAfter(targetNPC, hi, clutchSurviveWindow) {
		return
	}
	dmgs := tl.DamagesTo(targetNPC, math.Max(0, lo-2.0), hi)
	if len(dmgs) == 0 {
		return
	}

	found := false
	lowSec := 0.0
	minPct := 1.0
	hasPct := false
	minHP := math.MaxInt
	for _, d := range dmgs {
		if d.RemainingHP <= 0 {
			continue
		}
		maxHP := d.MaxHP
		if maxHP <= 0 {
			if mh, ok := tl.HeroMaxHPAt(targetNPC, d.Sec); ok {
				maxHP = mh
			}
		}
		hitLow := false
		if maxHP > 0 {
			pct := d.HPPct
			if pct <= 0 {
				pct = float64(d.RemainingHP) / float64(maxHP)
			}
			if pct <= 0.15 {
				hitLow = true
				hasPct = true
				if pct < minPct {
					minPct = pct
				}
			}
		} else if d.RemainingHP <= 150 {
			hitLow = true
		}
		if hitLow {
			if !found {
				lowSec = d.Sec
				found = true
			}
			if d.RemainingHP < minHP {
				minHP = d.RemainingHP
			}
		}
	}
	if !found {
		return
	}
	if !hasEnemyHeroDamageInRange(tl, targetNPC, math.Max(0, lowSec-8.0), hi) {
		return
	}

	detail := fmt.Sprintf("hp_%d", minHP)
	if hasPct {
		detail = fmt.Sprintf("hp_%d%%", int(math.Round(minPct*100)))
	}
	m.Tags = dedupStrings(append(m.Tags, "clutch"))
	m.Score += 5
	m.KeyEvents = mergeKeyEvents(m.KeyEvents, []KeyEvent{{
		Sec:    round2(lowSec),
		Type:   "low_hp",
		Role:   KeyEventRoleSetup,
		Weight: 3.0,
		Detail: detail,
	}})
	m.Reasons = dedupStrings(append(m.Reasons, fmt.Sprintf("clutch_enriched(%s)", detail)))
}

// BurstEnricher 为包含瞬秒击杀的复合片段（如连杀/团战）附加 burst_delete 标签与小幅加分。
type BurstEnricher struct{}

func (BurstEnricher) ID() string { return "burst_enricher" }

func (BurstEnricher) Enrich(tl *MatchTimeline, m *Moment) {
	if tl == nil || tl.Target == nil || m == nil || m.Type == TypeBurstDelete {
		return
	}
	lo, hi := momentBounds(m)
	targetNPC := tl.TargetNPC()

	for _, k := range tl.Kills {
		if k.Attacker != targetNPC || k.Sec < lo-0.05 || k.Sec > hi+0.05 {
			continue
		}
		ev := evaluateBurstDelete(tl, k)
		if !ev.matched {
			continue
		}
		m.Tags = dedupStrings(append(m.Tags, TypeBurstDelete))
		m.Score += 4
		m.Reasons = dedupStrings(append(m.Reasons, fmt.Sprintf("burst_enriched(%.0f%%)", ev.totalPct*100)))
		return
	}
}

// CombatBoundaryEnricher 利用 CombatStartBefore 收紧短片段/单点高光前的无聊对线/刷野前摇，
// 同时始终保留至少 3.0s 的铺垫镜头，避免画面突兀切入。
type CombatBoundaryEnricher struct{}

func (CombatBoundaryEnricher) ID() string { return "combat_boundary" }

func (CombatBoundaryEnricher) Enrich(tl *MatchTimeline, m *Moment) {
	const (
		minSetupLeadSec  = 3.0
		calmFallbackLead = 5.0
	)
	if tl == nil || tl.Target == nil || m == nil {
		return
	}
	// 抢盾与买活反杀需要完整的进场/买活上下文，不收紧前扩。
	if m.Type == TypeAegisSnatch || m.Type == TypeBuybackTurnaround {
		return
	}
	lo, hi := momentBounds(m)
	if hi-lo > 4.0 || m.PreExpandSec <= minSetupLeadSec {
		return
	}
	// 仅在时间线包含实际伤害/施法记录时执行收紧，避免干扰极简纯内存测试。
	if len(tl.Damages) == 0 && len(tl.Casts) == 0 {
		return
	}

	combatStart := tl.CombatStartBefore(tl.TargetNPC(), lo, m.PreExpandSec)
	var desiredPre float64
	if combatStart < lo-0.05 {
		desiredPre = (lo - combatStart) + minSetupLeadSec
	} else {
		desiredPre = math.Min(m.PreExpandSec, calmFallbackLead)
	}
	if desiredPre < minSetupLeadSec {
		desiredPre = minSetupLeadSec
	}
	if desiredPre < m.PreExpandSec {
		m.PreExpandSec = desiredPre
	}
}

func momentBounds(m *Moment) (float64, float64) {
	if m.StartSec <= m.EndSec {
		return m.StartSec, m.EndSec
	}
	return m.EndSec, m.StartSec
}

// highImpactCounterplayTokens 覆盖被莲花/林肯/敌法反制盾抵挡/弹反时极具观赏性的致死或强控技能关键字。
var highImpactCounterplayTokens = []string{
	"laguna_blade",
	"finger_of_death",
	"reapers_scythe",
	"doom",
	"duel",
	"fiends_grip",
	"flaming_lasso",
	"primal_roar",
	"dismember",
	"sunder",
	"mana_void",
	"culling_blade",
	"assassinate",
	"rupture",
	"demonic_purge",
	"soul_chain",
	"hex",
	"voodoo",
	"sheepstick",
	"abyssal_blade",
	"bloodthorn",
	"orchid",
	"nullifier",
	"dagon",
	"ethereal_blade",
	"shackles",
	"impale",
	"storm_bolt",
	"magic_missile",
	"hellfire_blast",
	"chaos_bolt",
	"telekinesis",
	"nether_swap",
	"glimpse",
	"x_marks_the_spot",
	"track",
	"amplify_damage",
	"shallow_grave",
	"eul",
	"cyclone",
	"wind_waker",
	"rod_of_atos",
	"frostbite",
	"cold_snap",
	"astral_imprisonment",
	"disruption",
	"fireblast",
	"adaptive_strike",
	"nether_strike",
}

func isHighImpactAbsorbedSpell(ability string) bool {
	ab := strings.ToLower(strings.TrimSpace(ability))
	if ab == "" {
		return false
	}
	if knownUltimateAbilities[ab] {
		return true
	}
	for _, tok := range highImpactCounterplayTokens {
		if strings.Contains(ab, tok) {
			return true
		}
	}
	return false
}

func isHighgroundBuilding(building string) bool {
	b := strings.ToLower(strings.TrimSpace(building))
	if b == "" {
		return false
	}
	for _, tok := range []string{"tower3", "tower4", "rax", "barracks", "fort", "throne", "ancient"} {
		if strings.Contains(b, tok) {
			return true
		}
	}
	return false
}

// CounterplayEnricher 消费 MatchTimeline.SpellAbsorbs（兼容 SpellDodges）与 BuildingKills：
//   - 莲花/林肯/敌法反制盾在片段区间内挡下/弹反敌方致死或强控技能 -> 附加 "spell_reflect" 标签、+8 分与 KeyEvent；
//   - 片段区间前后 15s 内伴随高地三塔/四塔/兵营/基地摧毁 -> 附加 "highground_fight" 标签与 +6 分。
type CounterplayEnricher struct{}

func (CounterplayEnricher) ID() string { return "counterplay_enricher" }

func (CounterplayEnricher) Enrich(tl *MatchTimeline, m *Moment) {
	if tl == nil || tl.Target == nil || m == nil {
		return
	}
	lo, hi := momentBounds(m)
	targetNPC := tl.TargetNPC()

	// 1. 技能弹反/吸收（优先消费 tl.SpellAbsorbs，兼顾仅填充 tl.SpellDodges 的调用方）。
	checkAbsorb := func(records []SpellDodgeRecord) *SpellDodgeRecord {
		for i := range records {
			sd := records[i]
			if sd.Evader != targetNPC || sd.Sec < lo-3.0 || sd.Sec > hi+1.0 {
				continue
			}
			if sd.Attacker == targetNPC {
				continue
			}
			if sd.Attacker != "" && len(tl.Players) > 0 && !tl.IsEnemy(sd.Attacker) {
				continue
			}
			if !isHighImpactAbsorbedSpell(sd.Ability) {
				continue
			}
			return &sd
		}
		return nil
	}

	hit := checkAbsorb(tl.SpellAbsorbs)
	if hit == nil {
		hit = checkAbsorb(tl.SpellDodges)
	}
	if hit != nil && !clipHasTag(m.Tags, "spell_reflect") {
		m.Tags = dedupStrings(append(m.Tags, "spell_reflect"))
		m.Score += 8
		m.KeyEvents = mergeKeyEvents(m.KeyEvents, []KeyEvent{{
			Sec:        round2(hit.Sec),
			Type:       "spell_reflect",
			Target:     hit.Attacker,
			Role:       KeyEventRoleSetup,
			Weight:     4.0,
			Detail:     hit.Ability,
			TargetSlot: tl.SlotOfNPC(hit.Attacker),
		}})
		m.Reasons = dedupStrings(append(m.Reasons, fmt.Sprintf("spell_reflect(%s)", hit.Ability)))
	}

	// 2. 高地决战加权（片段前后 15s 内有高地塔/兵营/遗迹摧毁）。
	if len(tl.BuildingKills) > 0 && !clipHasTag(m.Tags, "highground_fight") {
		for _, bk := range tl.BuildingKills {
			if bk.Sec < lo-15.0 || bk.Sec > hi+15.0 {
				continue
			}
			if !isHighgroundBuilding(bk.Building) {
				continue
			}
			m.Tags = dedupStrings(append(m.Tags, "highground_fight"))
			m.Score += 6
			m.Reasons = dedupStrings(append(m.Reasons, fmt.Sprintf("highground_fight(%s)", bk.Building)))
			break
		}
	}
}

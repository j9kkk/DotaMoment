package analyzer

import (
	"fmt"
	"strings"

	"github.com/j9kkk/dotamoment/internal/catalog"
)

// HeroDetector 是按英雄 O(1) 路由的专属名场面检测器接口（D-09）。
// 每个实例由 YAML 参数驱动的 3 个 Go 构造器之一生成，携带 experimental/beta/ga 门禁状态。
type HeroDetector interface {
	Detector
	HeroSlug() string
	Status() string
	VariantID() string
}

type baseHeroDetector struct {
	rule catalog.HeroRule
}

func (b baseHeroDetector) ID() string        { return b.rule.ID }
func (b baseHeroDetector) HeroSlug() string  { return b.rule.HeroSlug }
func (b baseHeroDetector) Status() string    { return b.rule.Status }
func (b baseHeroDetector) VariantID() string { return b.rule.VariantID }

func (b baseHeroDetector) Meta() SceneMeta {
	if m, ok := LookupScene(b.rule.ParentScene); ok {
		return m
	}
	return SceneMeta{
		Type: b.rule.ParentScene, Label: strings.ToUpper(b.rule.ParentScene),
		LabelCN: ClipLabelCN(b.rule.ParentScene), Category: CategoryPrimary,
		BaseScore: 60, Priority: 7, PreExpandSec: 6, PostExpandSec: 4.5, MaxDurationSec: 22,
	}
}

func abilitySet(names []string) map[string]bool {
	m := make(map[string]bool, len(names))
	for _, n := range names {
		if clean := strings.TrimSpace(n); clean != "" {
			m[clean] = true
		}
	}
	return m
}

func heroRuleStatusRank(status string) int {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "ga":
		return 3
	case "beta":
		return 2
	case "experimental":
		return 1
	default:
		return 0
	}
}

// ---- Constructor 1: ProjectileSnipeDetector ----

type projectileSnipeDetector struct {
	baseHeroDetector
	primary  map[string]bool
	followUp map[string]bool
}

// NewProjectileSnipeDetector 构造远程/盲视野技能狙杀类英雄检测器。
func NewProjectileSnipeDetector(rule catalog.HeroRule) HeroDetector {
	return &projectileSnipeDetector{
		baseHeroDetector: baseHeroDetector{rule: rule},
		primary:          abilitySet(rule.Params.Abilities),
		followUp:         abilitySet(rule.Params.FollowUpAbilities),
	}
}

func (d *projectileSnipeDetector) Detect(tl *MatchTimeline) []Moment {
	if tl == nil || tl.Target == nil {
		return nil
	}
	targetNPC := tl.Target.HeroNPC
	meta := d.Meta()
	p := d.rule.Params
	var moments []Moment
	lastSec := -999.0

	for _, k := range tl.Kills {
		if tl.CanonicalOwner(k.Attacker) != targetNPC || k.Target == targetNPC || !tl.IsEnemy(k.Target) || k.Sec-lastSec < 5.0 {
			continue
		}
		matchedAbility := d.primary[k.Inflictor]
		castSec := k.Sec
		if matchedAbility {
			// 找到对应主技能施放时刻以准确计算远距狙杀距离。
			for _, c := range tl.Casts {
				if c.Sec < k.Sec-p.WindowSec {
					continue
				}
				if c.Sec > k.Sec+0.2 {
					break
				}
				if tl.CanonicalOwner(c.Caster) == targetNPC && c.Ability == k.Inflictor {
					castSec = c.Sec
				}
			}
		} else {
			// 允许先手投射物真实命中受害者 + 窗口内收割（如 Pudge Hook -> Dismember / Mirana Arrow 晕住 -> 普攻收割）。
			// 严格校验主技能确实命中 k.Target（Damage 或 Modifier 归属到 k.Target），避免空放天火后被 EMP 击杀误判。
			hitVictim := false
			for _, dmg := range tl.Damages {
				if dmg.Sec < k.Sec-p.WindowSec {
					continue
				}
				if dmg.Sec > k.Sec+0.2 {
					break
				}
				if tl.CanonicalOwner(dmg.Attacker) == targetNPC && dmg.Target == k.Target && d.primary[dmg.Inflictor] {
					hitVictim = true
					castSec = dmg.Sec
					break
				}
			}
			if !hitVictim {
				for _, mod := range tl.Modifiers {
					if mod.Sec < k.Sec-p.WindowSec {
						continue
					}
					if mod.Sec > k.Sec+0.2 {
						break
					}
					if tl.CanonicalOwner(mod.Caster) == targetNPC && mod.Target == k.Target && d.primary[mod.Ability] {
						hitVictim = true
						castSec = mod.Sec
						break
					}
				}
			}
			if hitVictim {
				matchedAbility = true
				for _, c := range tl.Casts {
					if c.Sec < k.Sec-p.WindowSec {
						continue
					}
					if c.Sec > castSec+0.2 {
						break
					}
					if tl.CanonicalOwner(c.Caster) == targetNPC && d.primary[c.Ability] {
						castSec = c.Sec
					}
				}
			}
		}
		if !matchedAbility {
			continue
		}
		dist := k.Distance
		if dist <= 0 {
			if dd, ok := tl.DistanceBetween(targetNPC, k.Target, castSec); ok {
				dist = dd
			}
		}
		isFog := k.VisibleToAttackerTeam != nil && !*k.VisibleToAttackerTeam
		if p.RequireFog && !isFog {
			continue
		}
		if p.MinDistance > 0 && dist < p.MinDistance && !isFog {
			continue
		}
		lastSec = k.Sec
		tags := []string{"skillshot_kill", "hero_signature"}
		if isFog {
			tags = append(tags, "fog_blind")
		}
		if dist >= 1200 {
			tags = append(tags, "long_range")
		}
		score := meta.BaseScore + d.rule.ScoreBonus
		moments = append(moments, Moment{
			Type:           d.rule.ParentScene,
			Variant:        d.rule.VariantID,
			Category:       CategoryPrimary,
			StartSec:       castSec,
			EndSec:         k.Sec,
			Score:          score,
			Priority:       meta.Priority,
			PreExpandSec:   meta.PreExpandSec,
			PostExpandSec:  meta.PostExpandSec,
			MaxDurationSec: meta.MaxDurationSec,
			TargetKills:    1,
			Tags:           tags,
			KeyEvents: []KeyEvent{{
				Sec:        round2(k.Sec),
				Type:       "kill",
				Target:     k.Target,
				Detail:     k.Inflictor,
				Role:       KeyEventRoleClimax,
				Weight:     8.0,
				TargetSlot: tl.SlotOfNPC(k.Target),
			}},
			Reasons: []string{fmt.Sprintf("英雄名场面：%s 远距命中斩杀 %s", d.rule.VariantID, HeroCNName(k.Target))},
		})
	}
	return moments
}

// ---- Constructor 2: AoEImpactDetector ----

type aoeImpactDetector struct {
	baseHeroDetector
	primary  map[string]bool
	followUp map[string]bool
}

// NewAoEImpactDetector 构造多人 AoE 团控/爆发大招类英雄检测器。
func NewAoEImpactDetector(rule catalog.HeroRule) HeroDetector {
	return &aoeImpactDetector{
		baseHeroDetector: baseHeroDetector{rule: rule},
		primary:          abilitySet(rule.Params.Abilities),
		followUp:         abilitySet(rule.Params.FollowUpAbilities),
	}
}

func (d *aoeImpactDetector) Detect(tl *MatchTimeline) []Moment {
	if tl == nil || tl.Target == nil {
		return nil
	}
	targetNPC := tl.Target.HeroNPC
	meta := d.Meta()
	p := d.rule.Params
	var moments []Moment
	lastSec := -999.0

	for _, c := range tl.Casts {
		if tl.CanonicalOwner(c.Caster) != targetNPC || !d.primary[c.Ability] {
			continue
		}
		if c.Sec-lastSec < 8.0 {
			continue
		}
		// 统计主技能命中敌方英雄数（Modifier 或 Damage）。
		hitVictims := make(map[string]bool)
		for _, mod := range tl.Modifiers {
			if mod.Sec < c.Sec-0.2 {
				continue
			}
			if mod.Sec > c.Sec+p.WindowSec {
				break
			}
			if tl.CanonicalOwner(mod.Caster) == targetNPC && tl.IsEnemy(mod.Target) &&
				(d.primary[mod.Ability] || strings.Contains(mod.Modifier, strings.TrimPrefix(c.Ability, d.rule.HeroSlug+"_"))) {
				hitVictims[mod.Target] = true
			}
		}
		for _, dmg := range tl.Damages {
			if dmg.Sec < c.Sec-0.2 {
				continue
			}
			if dmg.Sec > c.Sec+p.WindowSec {
				break
			}
			if tl.CanonicalOwner(dmg.Attacker) == targetNPC && tl.IsEnemy(dmg.Target) && d.primary[dmg.Inflictor] {
				hitVictims[dmg.Target] = true
			}
		}
		if len(hitVictims) < p.MinTargets {
			continue
		}
		// 可选后续衔接技能检查（如 Magnus RP -> Skewer, Mars Arena -> Spear, Dark Seer Vacuum -> Wall）。
		if len(d.followUp) > 0 {
			hasFollowUp := false
			for _, fc := range tl.Casts {
				if fc.Sec < c.Sec-0.2 {
					continue
				}
				if fc.Sec > c.Sec+p.WindowSec {
					break
				}
				if tl.CanonicalOwner(fc.Caster) == targetNPC && d.followUp[fc.Ability] {
					hasFollowUp = true
					break
				}
			}
			if !hasFollowUp {
				continue
			}
		}
		// 统计团队跟进击杀。
		teamKills := 0
		targetKills := 0
		endSec := c.Sec + 2.5
		for _, ed := range tl.EnemyDeaths {
			if ed.Sec < c.Sec-0.2 {
				continue
			}
			if ed.Sec > c.Sec+p.WindowSec+2.5 {
				break
			}
			if ed.TargetParticipated {
				teamKills++
				if ed.TargetKilled {
					targetKills++
				}
				if ed.Sec > endSec {
					endSec = ed.Sec
				}
			}
		}
		if teamKills < p.RequireTeamKills {
			continue
		}
		lastSec = c.Sec
		score := meta.BaseScore + d.rule.ScoreBonus + (len(hitVictims)-p.MinTargets)*3
		if score > 92 {
			score = 92
		}
		moments = append(moments, Moment{
			Type:           d.rule.ParentScene,
			Variant:        d.rule.VariantID,
			Category:       CategoryPrimary,
			StartSec:       c.Sec,
			EndSec:         endSec,
			Score:          score,
			Priority:       meta.Priority,
			PreExpandSec:   meta.PreExpandSec,
			PostExpandSec:  meta.PostExpandSec,
			MaxDurationSec: meta.MaxDurationSec,
			TargetKills:    targetKills,
			AssistOnly:     targetKills == 0,
			Tags:           []string{"big_ultimate", "hero_signature"},
			KeyEvents: []KeyEvent{{
				Sec:    round2(c.Sec),
				Type:   "ultimate",
				Detail: c.Ability,
				Role:   KeyEventRoleClimax,
				Weight: 9.0,
			}},
			Reasons: []string{fmt.Sprintf("英雄名场面：%s 命中 %d 人，团队斩杀 %d 人", d.rule.VariantID, len(hitVictims), teamKills)},
		})
	}
	return moments
}

// ---- Constructor 3: ChainAbilityDetector ----

type chainAbilityDetector struct {
	baseHeroDetector
	primary  map[string]bool
	followUp map[string]bool
}

// NewChainAbilityDetector 构造连招/多段施法收割类英雄检测器（如斧王连环淘汰、拉比克偷大、火猫T+C等）。
func NewChainAbilityDetector(rule catalog.HeroRule) HeroDetector {
	return &chainAbilityDetector{
		baseHeroDetector: baseHeroDetector{rule: rule},
		primary:          abilitySet(rule.Params.Abilities),
		followUp:         abilitySet(rule.Params.FollowUpAbilities),
	}
}

func (d *chainAbilityDetector) Detect(tl *MatchTimeline) []Moment {
	if tl == nil || tl.Target == nil {
		return nil
	}
	targetNPC := tl.Target.HeroNPC
	meta := d.Meta()
	p := d.rule.Params
	cat := catalog.Default()

	var primaryCasts []CastRecord
	for _, c := range tl.Casts {
		if tl.CanonicalOwner(c.Caster) == targetNPC && d.primary[c.Ability] {
			primaryCasts = append(primaryCasts, c)
		}
	}
	if len(primaryCasts) == 0 {
		return nil
	}

	var moments []Moment
	lastEnd := -999.0

	for i, c := range primaryCasts {
		if c.Sec < lastEnd {
			continue
		}
		winHi := c.Sec + p.WindowSec
		castCount := 1
		endSec := c.Sec
		for j := i + 1; j < len(primaryCasts); j++ {
			if primaryCasts[j].Sec <= winHi {
				castCount++
				endSec = primaryCasts[j].Sec
			} else {
				break
			}
		}
		if castCount < p.MinCasts {
			continue
		}

		// 若配置了 follow_up_abilities，需在窗口内施放过全部或至少 1 个连招技能。
		if len(d.followUp) > 0 {
			matchedFollow := 0
			seenFollow := make(map[string]bool)
			for _, fc := range tl.Casts {
				if fc.Sec < c.Sec-0.2 {
					continue
				}
				if fc.Sec > winHi {
					break
				}
				if tl.CanonicalOwner(fc.Caster) == targetNPC && d.followUp[fc.Ability] && !seenFollow[fc.Ability] {
					seenFollow[fc.Ability] = true
					matchedFollow++
					if fc.Sec > endSec {
						endSec = fc.Sec
					}
				}
			}
			if matchedFollow == 0 {
				continue
			}
		}

		// 拉比克偷大专属门禁：施放偷取后窗口内施放过非本英雄的终极/团控技能。
		stolenUltAbility := ""
		if p.RequireStolenUlt {
			prefix := d.rule.HeroSlug + "_"
			for _, fc := range tl.Casts {
				if fc.Sec < c.Sec+0.05 {
					continue
				}
				if fc.Sec > winHi {
					break
				}
				if tl.CanonicalOwner(fc.Caster) != targetNPC || fc.IsItem || strings.HasPrefix(fc.Ability, prefix) {
					continue
				}
				if fc.IsUltimate || cat.IsKnownUltimate(fc.Ability) || cat.IsBigTeamfightModifier("", fc.Ability) {
					stolenUltAbility = fc.Ability
					if fc.Sec > endSec {
						endSec = fc.Sec
					}
					break
				}
			}
			if stolenUltAbility == "" {
				continue
			}
		}

		// 统计窗口内主角对敌方英雄的击杀（严格排除自杀与反补队友）及总伤害。
		kills := 0
		for _, k := range tl.Kills {
			if k.Sec < c.Sec-0.2 {
				continue
			}
			if k.Sec > winHi+1.5 {
				break
			}
			if tl.CanonicalOwner(k.Attacker) == targetNPC && k.Target != targetNPC && tl.IsEnemy(k.Target) {
				kills++
				if k.Sec > endSec {
					endSec = k.Sec
				}
			}
		}
		if kills < p.MinKills {
			continue
		}
		if p.MinDamage > 0 {
			dmgSum := 0
			for _, dmg := range tl.Damages {
				if dmg.Sec < c.Sec-0.2 {
					continue
				}
				if dmg.Sec > winHi+1.0 {
					break
				}
				if tl.CanonicalOwner(dmg.Attacker) == targetNPC && tl.IsEnemy(dmg.Target) {
					dmgSum += dmg.Value
				}
			}
			if dmgSum < p.MinDamage {
				continue
			}
		}

		lastEnd = endSec + 2.0
		score := meta.BaseScore + d.rule.ScoreBonus + (kills-p.MinKills)*3
		if score > 94 {
			score = 94
		}
		detail := c.Ability
		if stolenUltAbility != "" {
			detail = stolenUltAbility
		}
		moments = append(moments, Moment{
			Type:           d.rule.ParentScene,
			Variant:        d.rule.VariantID,
			Category:       CategoryPrimary,
			StartSec:       c.Sec,
			EndSec:         endSec,
			Score:          score,
			Priority:       meta.Priority,
			PreExpandSec:   meta.PreExpandSec,
			PostExpandSec:  meta.PostExpandSec,
			MaxDurationSec: meta.MaxDurationSec,
			TargetKills:    kills,
			AssistOnly:     kills == 0,
			Tags:           []string{"hero_signature"},
			KeyEvents: []KeyEvent{{
				Sec:    round2(c.Sec),
				Type:   "cast",
				Detail: detail,
				Role:   KeyEventRoleClimax,
				Weight: 8.0,
			}},
			Reasons: []string{fmt.Sprintf("英雄名场面：%s 连招斩杀 %d 人", d.rule.VariantID, kills)},
		})
	}
	return moments
}

// BuildHeroDetector 按 YAML 中声明的 constructor 类型构造对应的参数化 HeroDetector。
func BuildHeroDetector(rule catalog.HeroRule) (HeroDetector, error) {
	switch rule.Constructor {
	case "projectile_snipe":
		return NewProjectileSnipeDetector(rule), nil
	case "aoe_impact":
		return NewAoEImpactDetector(rule), nil
	case "chain_ability":
		return NewChainAbilityDetector(rule), nil
	default:
		return nil, fmt.Errorf("unknown hero detector constructor %q for rule %q", rule.Constructor, rule.ID)
	}
}

// RegisterCatalogHeroDetectors 将 internal/catalog 中全部已校验的英雄规则注册到 Registry 的 O(1) 路由表。
func RegisterCatalogHeroDetectors(reg *Registry) {
	if reg == nil {
		return
	}
	for _, rule := range catalog.Default().HeroRules() {
		if hd, err := BuildHeroDetector(rule); err == nil {
			reg.RegisterHeroDetector(hd)
		}
	}
}

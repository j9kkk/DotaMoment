package analyzer

import (
	"fmt"
	"math"
	"sort"
	"strings"
)

// skillshotAbilities 覆盖 Dota 2 延迟落点/非指向弹道/全图狙击类技能，用于预判狙杀与跳刀预判判定。
var skillshotAbilities = map[string]bool{
	"invoker_sun_strike":             true,
	"invoker_tornado":                true,
	"invoker_deafening_blast":        true,
	"kunkka_torrent":                 true,
	"kunkka_ghostship":               true,
	"mirana_arrow":                   true,
	"pudge_meat_hook":                true,
	"lina_light_strike_array":        true,
	"leshrac_split_earth":            true,
	"ancient_apparition_ice_blast":   true,
	"windrunner_powershot":           true,
	"rattletrap_rocket_flare":        true,
	"rattletrap_hookshot":            true,
	"hoodwink_sharpshooter":          true,
	"hoodwink_bushwhack":             true,
	"snapfire_mortimer_kisses":       true,
	"mars_spear":                     true,
	"nyx_assassin_impale":            true,
	"lion_impale":                    true,
	"elder_titan_earth_splitter":     true,
	"earth_spirit_boulder_smash":     true,
	"earth_spirit_rolling_boulder":   true,
	"techies_sticky_bomb":            true,
	"techies_land_mines":             true,
	"muerta_dead_shot":               true,
	"puck_illusory_orb":              true,
	"keeper_of_the_light_illuminate": true,
	"venomancer_venomous_gale":       true,
	"jakiro_ice_path":                true,
	"phoenix_sun_ray":                true,
	"earthshaker_fissure":            true,
	"magnataur_shockwave":            true,
	"skywrath_mage_mystic_flare":     true,
	"zuus_lightning_bolt":            true,
	"zuus_thundergods_wrath":         true,
	"sniper_assassinate":             true,
	"furion_wrath_of_nature":         true,
	"gyrocopter_homing_missile":      true,
	"gyrocopter_call_down":           true,
	"shredder_chakram":               true,
	"shredder_chakram_2":             true,
	"queenofpain_sonic_wave":         true,
	"meepo_earthbind":                true,
	"void_spirit_aether_remnant":     true,
	"grimstroke_dark_artistry":       true,
	"primal_beast_rock_throw":        true,
	"ringmaster_tame_the_beasts":     true,
	"enigma_black_hole":              true,
	"faceless_void_chronosphere":     true,
}

// globalTravelSkillshots 是弹道飞行时间可达 6–12s 的全图技能。
var globalTravelSkillshots = map[string]bool{
	"ancient_apparition_ice_blast": true,
	"rattletrap_rocket_flare":      true,
	"mirana_arrow":                 true,
	"gyrocopter_homing_missile":    true,
	"furion_wrath_of_nature":       true,
}

// dotOnlyInflictors 是持续掉血/被动反伤类来源，避免目标逃远后跳死被误判为远程狙杀。
var dotOnlyInflictors = map[string]bool{
	"item_urn_of_shadows":          true,
	"item_spirit_vessel":           true,
	"item_radiance":                true,
	"item_blade_mail":              true,
	"item_orb_of_venom":            true,
	"invoker_cold_snap":            true,
	"invoker_chaos_meteor":         true,
	"venomancer_poison_sting":      true,
	"venomancer_poison_nova":       true,
	"viper_poison_attack":          true,
	"viper_viper_strike":           true,
	"huskar_burning_spear":         true,
	"silencer_curse_of_the_silent": true,
	"doom_bringer_doom":            true,
	"warlock_fatal_bonds":          true,
	"queenofpain_shadow_strike":    true,
	"ogre_magi_ignite":             true,
	"axe_battle_hunger":            true,
	"bloodseeker_rupture":          true,
	"jakiro_dual_breath":           true,
	"jakiro_liquid_fire":           true,
	"ancient_apparition_cold_feet": true,
	"witch_doctor_maledict":        true,
	"dazzle_poison_touch":          true,
	"shadow_demon_shadow_poison":   true,
}

type skillshotEval struct {
	matched      bool
	blinkRead    bool
	fogBlind     bool
	longRange    bool
	bonus        int
	setupCastSec float64
	tags         []string
	reasons      []string
}

// evaluateSkillshotKill 综合三类已验证回放信号评估一次击杀是否构成预判狙杀/盲杀/远距狙击：
//  1. blink_read: 受害者在击杀前 2.2s 内交位移/跳刀（有坐标时位移 >=350），且主角在 blinkSec+0.35s 之前施放延迟技能完成致死。
//  2. fog_blind: 致死伤害条目的 VisibleToAttackerTeam == false（绝不依赖永远为 true 的 Death 可见性）且为技能击杀。
//  3. long_range: KillRecord.LongRange == true 或 Distance >= 1800（排除纯 DoT 逃跑跳死）。
func evaluateSkillshotKill(tl *MatchTimeline, k KillRecord) skillshotEval {
	var res skillshotEval
	if tl == nil || k.Attacker == "" || k.Target == "" {
		return res
	}

	// 查找与该击杀对应的主角施法记录（供 blink_read 校验、防队友技能斩杀如冰魂大招误归属、以及 setup 卡点锚定）。
	var matchedCast *CastRecord
	if k.Inflictor != "" {
		lookback := 5.5
		if globalTravelSkillshots[k.Inflictor] {
			lookback = 12.0
		}
		casts := tl.CastsBy(k.Attacker, k.Sec-lookback, k.Sec+0.05)
		for i := len(casts) - 1; i >= 0; i-- {
			if casts[i].Ability == k.Inflictor {
				c := casts[i]
				matchedCast = &c
				break
			}
		}
	}
	// 当时间线包含真实施法日志时，验证该技能确实由主角本人施放（过滤队友 AA 冰魂大招斩杀记在主角头上、或过久前的残留 DoT）。
	castVerified := len(tl.Casts) == 0 || k.Inflictor == "" || matchedCast != nil

	// Signal 1: Blink-Read
	if k.Inflictor != "" && skillshotAbilities[k.Inflictor] && matchedCast != nil {
		victimCasts := tl.CastsBy(k.Target, k.Sec-2.2, k.Sec+0.05)
		for i := len(victimCasts) - 1; i >= 0; i-- {
			vc := victimCasts[i]
			if !vc.IsMobility {
				continue
			}
			if matchedCast.Sec > vc.Sec+0.35 {
				continue
			}
			// 若有坐标采样，要求受害者实际位移 >= 350 单位。
			displacedOK := true
			x1, y1, ok1 := tl.HeroPosAt(k.Target, vc.Sec-0.2)
			x2, y2, ok2 := tl.HeroPosAt(k.Target, k.Sec)
			if ok1 && ok2 {
				if math.Hypot(x2-x1, y2-y1) < 350.0 {
					displacedOK = false
				}
			}
			if !displacedOK {
				continue
			}
			res.blinkRead = true
			res.bonus += 12
			res.setupCastSec = matchedCast.Sec
			res.tags = append(res.tags, "blink_read")
			res.reasons = append(res.reasons, fmt.Sprintf("blink_read(%s vs %s)", k.Inflictor, vc.Ability))
			break
		}
	}

	// Signal 2: Fog Blind Kill（严格依据 DAMAGE 条目可见性，不用 DEATH）
	if k.Inflictor != "" && !dotOnlyInflictors[k.Inflictor] && castVerified {
		blind := false
		if k.VisibleToAttackerTeam != nil && !*k.VisibleToAttackerTeam {
			blind = true
		} else {
			dmgs := tl.DamagesBy(k.Attacker, k.Sec-0.5, k.Sec+0.05)
			for i := len(dmgs) - 1; i >= 0; i-- {
				d := dmgs[i]
				if d.Target != k.Target {
					continue
				}
				if d.Inflictor != "" && d.Inflictor != k.Inflictor {
					continue
				}
				if d.VisibleToAttackerTeam != nil && !*d.VisibleToAttackerTeam {
					blind = true
				}
				break
			}
		}
		if blind {
			res.fogBlind = true
			res.bonus += 8
			if res.setupCastSec == 0 && matchedCast != nil {
				res.setupCastSec = matchedCast.Sec
			}
			res.tags = append(res.tags, "fog_blind")
			res.reasons = append(res.reasons, fmt.Sprintf("fog_blind(%s)", k.Inflictor))
		}
	}

	// Signal 3: Long-Range Snipe（限定已知狙击/弹道技能或狙击手超远平 A，并校验本人施法）
	dist := k.Distance
	if dist <= 0 {
		if d, ok := tl.DistanceBetween(k.Attacker, k.Target, k.Sec); ok {
			dist = d
		}
	}
	isLongRangeEligible := false
	if k.Inflictor != "" && skillshotAbilities[k.Inflictor] && !dotOnlyInflictors[k.Inflictor] && castVerified {
		if k.LongRange || dist >= 1800.0 {
			isLongRangeEligible = true
		}
	} else if k.Inflictor == "" && (k.LongRange || (k.Attacker == "npc_dota_hero_sniper" && dist >= 1800.0)) {
		isLongRangeEligible = true
	}
	if isLongRangeEligible {
		res.longRange = true
		if dist >= 3000.0 {
			res.bonus += 10
		} else {
			res.bonus += 6
		}
		if res.setupCastSec == 0 && matchedCast != nil {
			res.setupCastSec = matchedCast.Sec
		}
		res.tags = append(res.tags, "long_range")
		res.reasons = append(res.reasons, fmt.Sprintf("long_range(d=%.0f,%s)", dist, k.Inflictor))
	}

	res.matched = res.blinkRead || res.fogBlind || res.longRange
	return res
}

// SkillshotKillDetector 识别预判狙杀 / 盲视野狙杀 / 跳刀预判 / 超远距离狙击。
type SkillshotKillDetector struct{}

func (SkillshotKillDetector) ID() string { return TypeSkillshotKill }

func (SkillshotKillDetector) Meta() SceneMeta {
	m, _ := LookupScene(TypeSkillshotKill)
	return m
}

func (SkillshotKillDetector) Detect(tl *MatchTimeline) []Moment {
	if tl == nil || tl.Target == nil {
		return nil
	}
	meta := SkillshotKillDetector{}.Meta()
	targetNPC := tl.TargetNPC()

	var out []Moment
	for _, k := range tl.Kills {
		if k.Attacker != targetNPC {
			continue
		}
		ev := evaluateSkillshotKill(tl, k)
		if !ev.matched {
			continue
		}
		startSec := k.Sec
		if ev.setupCastSec > 0 && k.Sec-ev.setupCastSec <= 5.5 && ev.setupCastSec < startSec {
			startSec = ev.setupCastSec
		}

		slot := k.TargetSlot
		if slot == nil {
			slot = tl.SlotOfNPC(k.Target)
		}
		var kes []KeyEvent
		if ev.setupCastSec > 0 && k.Sec-ev.setupCastSec >= 0.15 {
			kes = append(kes, KeyEvent{
				Sec:    round2(ev.setupCastSec),
				Type:   "cast",
				Role:   KeyEventRoleSetup,
				Weight: 3.5,
				Detail: k.Inflictor,
			})
		}
		kes = append(kes, KeyEvent{
			Sec:        round2(k.Sec),
			Type:       "kill",
			Target:     k.Target,
			Role:       KeyEventRoleClimax,
			Weight:     7.0,
			Detail:     k.Inflictor,
			TargetSlot: slot,
		})

		tags := append([]string{"skillshot", TypeSkillshotKill}, ev.tags...)
		out = append(out, Moment{
			Type:           TypeSkillshotKill,
			StartSec:       startSec,
			EndSec:         k.Sec,
			Score:          meta.BaseScore + ev.bonus,
			Priority:       meta.Priority,
			Category:       meta.Category,
			PreExpandSec:   meta.PreExpandSec,
			PostExpandSec:  meta.PostExpandSec,
			MaxDurationSec: meta.MaxDurationSec,
			TargetKills:    1,
			Tags:           dedupStrings(tags),
			KeyEvents:      kes,
			Reasons:        ev.reasons,
		})
	}
	return out
}

type burstEval struct {
	matched    bool
	totalPct   float64
	isCritDel  bool
	burstStart float64
}

// evaluateBurstDelete 检查某次击杀前 <=2.0s 内主角是否独立打出 >=75% MaxHP 瞬秒爆发（且起手前目标血量 >=70%），
// 或致死暴击单发打出 >=55% MaxHP。
func evaluateBurstDelete(tl *MatchTimeline, k KillRecord) burstEval {
	var res burstEval
	if tl == nil || k.Attacker == "" || k.Target == "" {
		return res
	}
	dmgs := tl.DamagesBy(k.Attacker, k.Sec-2.0, k.Sec+0.05)
	var hits []DamageRecord
	maxHP := 0
	for _, d := range dmgs {
		if d.Target != k.Target || d.Value <= 0 {
			continue
		}
		hits = append(hits, d)
		if d.MaxHP > maxHP {
			maxHP = d.MaxHP
		}
	}
	if len(hits) == 0 {
		return res
	}
	if maxHP <= 0 {
		if mh, ok := tl.HeroMaxHPAt(k.Target, k.Sec); ok {
			maxHP = mh
		}
	}
	if maxHP < 600 {
		return res
	}

	totalDmg := 0
	for _, h := range hits {
		totalDmg += h.Value
		if h.IsCrit && k.Sec-h.Sec <= 0.6 && float64(h.Value) >= 0.55*float64(maxHP) {
			res.isCritDel = true
		}
	}
	totalPct := float64(totalDmg) / float64(maxHP)
	first := hits[0]
	hpBefore := first.RemainingHP + first.Value
	hpBeforePct := float64(hpBefore) / float64(maxHP)

	if (totalPct >= 0.75 && hpBeforePct >= 0.70) || res.isCritDel {
		res.matched = true
		res.totalPct = totalPct
		res.burstStart = first.Sec
	}
	return res
}

// BurstDeleteDetector 识别 2 秒内高占比独立瞬秒 / 超高暴击秒杀。
type BurstDeleteDetector struct{}

func (BurstDeleteDetector) ID() string { return TypeBurstDelete }

func (BurstDeleteDetector) Meta() SceneMeta {
	m, _ := LookupScene(TypeBurstDelete)
	return m
}

func (BurstDeleteDetector) Detect(tl *MatchTimeline) []Moment {
	if tl == nil || tl.Target == nil {
		return nil
	}
	meta := BurstDeleteDetector{}.Meta()
	targetNPC := tl.TargetNPC()

	var out []Moment
	for _, k := range tl.Kills {
		if k.Attacker != targetNPC {
			continue
		}
		ev := evaluateBurstDelete(tl, k)
		if !ev.matched {
			continue
		}
		score := meta.BaseScore
		tags := []string{TypeBurstDelete}
		if ev.isCritDel {
			score += 4
			tags = append(tags, "crit_delete")
		} else if ev.totalPct >= 0.90 {
			score += 4
		}

		slot := k.TargetSlot
		if slot == nil {
			slot = tl.SlotOfNPC(k.Target)
		}
		var kes []KeyEvent
		if k.Sec-ev.burstStart >= 0.2 {
			kes = append(kes, KeyEvent{
				Sec:        round2(ev.burstStart),
				Type:       "burst_start",
				Target:     k.Target,
				Role:       KeyEventRoleSetup,
				Weight:     3.0,
				TargetSlot: slot,
			})
		}
		kes = append(kes, KeyEvent{
			Sec:        round2(k.Sec),
			Type:       "kill",
			Target:     k.Target,
			Role:       KeyEventRoleClimax,
			Weight:     6.5,
			Detail:     k.Inflictor,
			TargetSlot: slot,
		})

		out = append(out, Moment{
			Type:           TypeBurstDelete,
			StartSec:       ev.burstStart,
			EndSec:         k.Sec,
			Score:          score,
			Priority:       meta.Priority,
			Category:       meta.Category,
			PreExpandSec:   meta.PreExpandSec,
			PostExpandSec:  meta.PostExpandSec,
			MaxDurationSec: meta.MaxDurationSec,
			TargetKills:    1,
			Tags:           tags,
			KeyEvents:      kes,
			Reasons:        []string{fmt.Sprintf("burst_delete (%.0f%% maxHP, crit=%v)", ev.totalPct*100, ev.isCritDel)},
		})
	}
	return out
}

// bigTeamfightModifierTokens 识别典型团控/大招状态名（弥补现代回放 MODIFIER_ADD 缺失 is_ultimate_ability）。
var bigTeamfightModifierTokens = []string{
	"black_hole",
	"reverse_polarity",
	"ravage",
	"chronosphere",
	"dream_coil",
	"overgrowth",
	"global_silence",
	"static_storm",
	"arena_of_blood",
	"winters_curse",
	"earth_splitter",
	"echo_slam",
	"epicenter",
	"freezing_field",
	"wukongs_command",
	"invoker_tornado",
	"invoker_deafening_blast",
	"ghostship",
	"kunkka_torrent",
	"ice_blast",
	"call_down",
	"macropyre",
	"wall_of_replica",
	"rain_of_chaos",
	"supernova",
	"song_of_the_siren",
	"stampede",
}

func isBigTeamfightModifier(modName, ability string) bool {
	combined := strings.ToLower(modName + " " + ability)
	for _, tok := range bigTeamfightModifierTokens {
		if strings.Contains(combined, tok) {
			return true
		}
	}
	return false
}

// BigUltimateDetector 识别完美团控/关键大招：
// 主角施放的眩晕/强制位移/缠绕/沉默/团控大招在 2.5s 内命中 >=3 名不同敌方英雄，
// 且随后 10s 内己方收获 >=2 名敌方击杀。
type BigUltimateDetector struct{}

func (BigUltimateDetector) ID() string { return TypeBigUltimate }

func (BigUltimateDetector) Meta() SceneMeta {
	m, _ := LookupScene(TypeBigUltimate)
	return m
}

func (BigUltimateDetector) Detect(tl *MatchTimeline) []Moment {
	const (
		hitWindowSec   = 2.5
		killFollowSec  = 10.0
		dedupWindowSec = 12.0
		minVictims     = 3
		minTeamKills   = 2
	)
	if tl == nil || tl.Target == nil {
		return nil
	}
	meta := BigUltimateDetector{}.Meta()
	targetNPC := tl.TargetNPC()

	// 按技能/状态名分组收集主角对敌方英雄施加的有效团控记录。
	bySpell := map[string][]ModifierRecord{}
	for _, mod := range tl.Modifiers {
		if mod.Caster != targetNPC || !tl.IsEnemy(mod.Target) {
			continue
		}
		isCC := mod.IsStun || mod.IsMotionCtrl || mod.IsRoot || mod.IsSilence
		isBig := mod.IsUltimate || isBigTeamfightModifier(mod.Modifier, mod.Ability)
		if !isCC && !isBig {
			continue
		}
		if !isBig && mod.Duration > 0 && mod.Duration < 0.4 {
			continue
		}
		key := mod.Ability
		if key == "" {
			key = mod.Modifier
		}
		if key == "" {
			continue
		}
		bySpell[key] = append(bySpell[key], mod)
	}
	if len(bySpell) == 0 {
		return nil
	}

	type ultHit struct {
		startSec    float64
		endSec      float64
		lastKillSec float64
		spell       string
		victims     int
		teamKills   int
	}
	var hits []ultHit

	// 按确定性顺序遍历技能键。
	spellKeys := make([]string, 0, len(bySpell))
	for k := range bySpell {
		spellKeys = append(spellKeys, k)
	}
	sort.Strings(spellKeys)

	for _, spell := range spellKeys {
		mods := bySpell[spell]
		sort.SliceStable(mods, func(i, j int) bool { return mods[i].Sec < mods[j].Sec })
		for i := 0; i < len(mods); i++ {
			distinct := map[string]struct{}{}
			lastSec := mods[i].Sec
			for j := i; j < len(mods) && mods[j].Sec-mods[i].Sec <= hitWindowSec; j++ {
				distinct[mods[j].Target] = struct{}{}
				lastSec = mods[j].Sec
			}
			if len(distinct) < minVictims {
				continue
			}

			// 校验 [startSec, lastSec + 10s] 内己方至少拿到 2 次敌方英雄击杀。
			kills := 0
			lastKillSec := lastSec
			for _, ed := range tl.EnemyDeaths {
				if ed.Sec >= mods[i].Sec-0.1 && ed.Sec <= lastSec+killFollowSec {
					kills++
					if ed.Sec > lastKillSec {
						lastKillSec = ed.Sec
					}
				}
			}
			if kills < minTeamKills {
				continue
			}

			hits = append(hits, ultHit{
				startSec:    mods[i].Sec,
				endSec:      lastSec,
				lastKillSec: lastKillSec,
				spell:       spell,
				victims:     len(distinct),
				teamKills:   kills,
			})
		}
	}

	if len(hits) == 0 {
		return nil
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].startSec != hits[j].startSec {
			return hits[i].startSec < hits[j].startSec
		}
		return hits[i].victims > hits[j].victims
	})

	// 12s 内同一波团战只保留命中人数最多的团控记录。
	var deduped []ultHit
	for _, h := range hits {
		if n := len(deduped); n > 0 && h.startSec-deduped[n-1].startSec <= dedupWindowSec {
			if h.victims > deduped[n-1].victims || (h.victims == deduped[n-1].victims && h.teamKills > deduped[n-1].teamKills) {
				deduped[n-1] = h
			}
			continue
		}
		deduped = append(deduped, h)
	}

	out := make([]Moment, 0, len(deduped))
	for _, h := range deduped {
		score := meta.BaseScore
		if h.victims >= 5 {
			score += 8
		} else if h.victims == 4 {
			score += 4
		}
		clipEnd := h.lastKillSec
		if clipEnd > h.endSec+8.0 {
			clipEnd = h.endSec + 8.0
		}
		out = append(out, Moment{
			Type:           TypeBigUltimate,
			StartSec:       h.startSec,
			EndSec:         clipEnd,
			Score:          score,
			Priority:       meta.Priority,
			Category:       meta.Category,
			PreExpandSec:   meta.PreExpandSec,
			PostExpandSec:  meta.PostExpandSec,
			MaxDurationSec: meta.MaxDurationSec,
			Tags:           []string{TypeBigUltimate, "teamfight_setup"},
			KeyEvents: []KeyEvent{
				{
					Sec:    round2(h.startSec),
					Type:   "ultimate",
					Role:   KeyEventRoleClimax,
					Weight: 8.0,
					Detail: h.spell,
				},
			},
			Reasons: []string{fmt.Sprintf("big_ultimate (%s hit %d enemies, %d kills followed)", h.spell, h.victims, h.teamKills)},
		})
	}
	return out
}

// SoloOutplayDetector 识别以少打多 / 越级单杀：
// 主角独立击杀（或至多 1 名队友助攻且主角打出 >=50% 总伤害或 >=45% 目标最大血量）并存活 >=2.5s，且满足：
//   - outnumbered: 击杀前 6s 内被 >=2 名不同敌方英雄攻击；
//   - underleveled: 受害者等级比主角高 >=2 级（使用实体 m_iCurrentLevel）。
type SoloOutplayDetector struct{}

func (SoloOutplayDetector) ID() string { return TypeSoloOutplay }

func (SoloOutplayDetector) Meta() SceneMeta {
	m, _ := LookupScene(TypeSoloOutplay)
	return m
}

func (SoloOutplayDetector) Detect(tl *MatchTimeline) []Moment {
	if tl == nil || tl.Target == nil {
		return nil
	}
	meta := SoloOutplayDetector{}.Meta()
	targetNPC := tl.TargetNPC()
	targetIdx := tl.TargetIdx()

	// isSoloOrPrimaryKill 允许 0 助攻独立击杀，或至多 1 名友方助攻且主角打出 >=50% 总伤害或 >=45% 目标 MaxHP。
	isSoloOrPrimaryKill := func(k KillRecord) bool {
		allies := map[string]struct{}{}
		// 1) 收集对应 DeathRecord 的友方 AssistPlayers。
		for _, d := range tl.Deaths {
			if d.WillReincarnate || d.Victim != k.Target || math.Abs(d.Sec-k.Sec) > 0.25 {
				continue
			}
			for _, ap := range d.AssistPlayers {
				if ap == targetIdx {
					continue
				}
				if pl := tl.Players[ap]; pl != nil && pl.HeroNPC != "" {
					allies[pl.HeroNPC] = struct{}{}
				} else {
					allies[fmt.Sprintf("idx:%d", ap)] = struct{}{}
				}
			}
			break
		}
		// 2) 收集击杀前 8s 内对受害者造成伤害的友方英雄及伤害占比。
		targetDmg := 0
		totalDmg := 0
		maxHP := 0
		for _, d := range tl.DamagesTo(k.Target, k.Sec-8.0, k.Sec+0.05) {
			if d.Value <= 0 {
				continue
			}
			if d.MaxHP > maxHP {
				maxHP = d.MaxHP
			}
			if d.Attacker == targetNPC {
				targetDmg += d.Value
				totalDmg += d.Value
			} else if d.AttackerIsHero && tl.IsAlly(d.Attacker) {
				allies[d.Attacker] = struct{}{}
				totalDmg += d.Value
			}
		}
		if len(allies) == 0 {
			return true
		}
		if len(allies) > 1 {
			return false
		}
		if targetDmg <= 0 {
			return false
		}
		if maxHP <= 0 {
			if mh, ok := tl.HeroMaxHPAt(k.Target, k.Sec); ok {
				maxHP = mh
			}
		}
		if totalDmg > 0 && float64(targetDmg) >= 0.50*float64(totalDmg) {
			return true
		}
		if maxHP > 0 && float64(targetDmg) >= 0.45*float64(maxHP) {
			return true
		}
		return false
	}

	var out []Moment
	for _, k := range tl.Kills {
		if k.Attacker != targetNPC {
			continue
		}
		if !tl.SurvivedAfter(targetNPC, k.Sec, clutchSurviveWindow) {
			continue
		}
		if !isSoloOrPrimaryKill(k) {
			continue
		}

		// Condition (a): outnumbered (>=2 distinct enemy heroes damaged protagonist in [k.Sec-6, k.Sec])
		attackers := map[string]struct{}{}
		for _, d := range tl.DamagesTo(targetNPC, k.Sec-6.0, k.Sec+0.05) {
			if d.AttackerIsHero && tl.IsEnemy(d.Attacker) {
				attackers[d.Attacker] = struct{}{}
			}
		}
		outnumbered := len(attackers) >= 2

		// Condition (b): underleveled (TargetLevel - AttackerLevel >= 2)
		lvlDiff := 0
		if k.TargetLevel > 0 && k.AttackerLevel > 0 {
			lvlDiff = k.TargetLevel - k.AttackerLevel
		}
		underleveled := lvlDiff >= 2

		if !outnumbered && !underleveled {
			continue
		}

		score := meta.BaseScore
		tags := []string{TypeSoloOutplay}
		var reasons []string
		if outnumbered {
			tags = append(tags, "outnumbered")
			if len(attackers) >= 3 {
				score += 8
			} else {
				score += 5
			}
			reasons = append(reasons, fmt.Sprintf("outnumbered(1v%d)", len(attackers)))
		}
		if underleveled {
			tags = append(tags, "underleveled")
			if lvlDiff >= 4 {
				score += 7
			} else {
				score += 4
			}
			reasons = append(reasons, fmt.Sprintf("underleveled(-%d lvl)", lvlDiff))
		}

		startSec := tl.CombatStartBefore(targetNPC, k.Sec, 6.0)
		if startSec < k.Sec-6.0 {
			startSec = k.Sec - 6.0
		}

		out = append(out, Moment{
			Type:           TypeSoloOutplay,
			StartSec:       startSec,
			EndSec:         k.Sec,
			Score:          score,
			Priority:       meta.Priority,
			Category:       meta.Category,
			PreExpandSec:   meta.PreExpandSec,
			PostExpandSec:  meta.PostExpandSec,
			MaxDurationSec: meta.MaxDurationSec,
			TargetKills:    1,
			Tags:           tags,
			Reasons:        reasons,
		})
	}
	return out
}

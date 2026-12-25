package analyzer

import (
	"fmt"
	"strings"

	"github.com/j9kkk/dotamoment/internal/catalog"
)

// FirstBloodDetector 识别主角斩获（或直接主攻助攻）一血的高光时刻。
type FirstBloodDetector struct{}

func (FirstBloodDetector) ID() string { return TypeFirstBlood }

func (FirstBloodDetector) Meta() SceneMeta {
	if m, ok := LookupScene(TypeFirstBlood); ok {
		return m
	}
	return SceneMeta{
		Type: TypeFirstBlood, Label: LabelFirstBlood, LabelCN: ClipLabelCN(TypeFirstBlood),
		Category: CategoryPrimary, BaseScore: 52, Priority: 5,
		PreExpandSec: 6, PostExpandSec: 4, MaxDurationSec: 20,
	}
}

func (d FirstBloodDetector) Detect(tl *MatchTimeline) []Moment {
	if tl == nil || tl.Target == nil || tl.FirstBlood == nil {
		return nil
	}
	fb := tl.FirstBlood
	targetNPC := tl.Target.HeroNPC
	if tl.CanonicalOwner(fb.Attacker) != targetNPC || fb.Target == targetNPC || !tl.IsEnemy(fb.Target) {
		return nil
	}
	meta := d.Meta()
	return []Moment{{
		Type:           TypeFirstBlood,
		Category:       CategoryPrimary,
		StartSec:       fb.Sec,
		EndSec:         fb.Sec,
		Score:          meta.BaseScore,
		Priority:       meta.Priority,
		PreExpandSec:   meta.PreExpandSec,
		PostExpandSec:  meta.PostExpandSec,
		MaxDurationSec: meta.MaxDurationSec,
		TargetKills:    1,
		Tags:           []string{"first_blood"},
		KeyEvents: []KeyEvent{{
			Sec:        round2(fb.Sec),
			Type:       "kill",
			Target:     fb.Target,
			Role:       KeyEventRoleClimax,
			Weight:     7.0,
			TargetSlot: tl.SlotOfNPC(fb.Target),
		}},
		Reasons: []string{fmt.Sprintf("一血斩杀 %s", HeroCNName(fb.Target))},
	}}
}

// ShutdownDetector 识别主角终结敌方高连杀（>=5 连杀）的关键反制击杀。
type ShutdownDetector struct{}

func (ShutdownDetector) ID() string { return TypeShutdown }

func (ShutdownDetector) Meta() SceneMeta {
	if m, ok := LookupScene(TypeShutdown); ok {
		return m
	}
	return SceneMeta{
		Type: TypeShutdown, Label: LabelShutdown, LabelCN: ClipLabelCN(TypeShutdown),
		Category: CategoryPrimary, BaseScore: 56, Priority: 6,
		PreExpandSec: 6, PostExpandSec: 4.5, MaxDurationSec: 22,
	}
}

func (d ShutdownDetector) Detect(tl *MatchTimeline) []Moment {
	if tl == nil || tl.Target == nil || len(tl.EndKillstreaks) == 0 {
		return nil
	}
	const minShutdownStreak = 5
	targetNPC := tl.Target.HeroNPC
	meta := d.Meta()
	var moments []Moment

	for _, ev := range tl.EndKillstreaks {
		if tl.CanonicalOwner(ev.Attacker) != targetNPC || ev.Streak < minShutdownStreak {
			continue
		}
		if ev.Target == targetNPC || (ev.Target != "" && !tl.IsEnemy(ev.Target)) {
			continue
		}
		bonus := (ev.Streak - minShutdownStreak) * 2
		if bonus > 12 {
			bonus = 12
		}
		moments = append(moments, Moment{
			Type:           TypeShutdown,
			Category:       CategoryPrimary,
			StartSec:       ev.Sec,
			EndSec:         ev.Sec,
			Score:          meta.BaseScore + bonus,
			Priority:       meta.Priority,
			PreExpandSec:   meta.PreExpandSec,
			PostExpandSec:  meta.PostExpandSec,
			MaxDurationSec: meta.MaxDurationSec,
			TargetKills:    1,
			Tags:           []string{"shutdown"},
			KeyEvents: []KeyEvent{{
				Sec:        round2(ev.Sec),
				Type:       "kill",
				Target:     ev.Target,
				Role:       KeyEventRoleClimax,
				Weight:     7.5,
				TargetSlot: tl.SlotOfNPC(ev.Target),
			}},
			Reasons: []string{fmt.Sprintf("终结 %s 的 %d 连杀", HeroCNName(ev.Target), ev.Streak)},
		})
	}
	return moments
}

// BlinkInitiationDetector 识别跳刀切入后迅速打出多人控制或高额团战收割的先手名场面。
type BlinkInitiationDetector struct{}

func (BlinkInitiationDetector) ID() string { return TypeBlinkInitiation }

func (BlinkInitiationDetector) Meta() SceneMeta {
	if m, ok := LookupScene(TypeBlinkInitiation); ok {
		return m
	}
	return SceneMeta{
		Type: TypeBlinkInitiation, Label: LabelBlinkInitiation, LabelCN: ClipLabelCN(TypeBlinkInitiation),
		Category: CategoryPrimary, BaseScore: 57, Priority: 6,
		PreExpandSec: 5, PostExpandSec: 5.5, MaxDurationSec: 22,
	}
}

func (d BlinkInitiationDetector) Detect(tl *MatchTimeline) []Moment {
	if tl == nil || tl.Target == nil || len(tl.Casts) == 0 {
		return nil
	}
	targetNPC := tl.Target.HeroNPC
	meta := d.Meta()
	cat := catalog.Default()
	var moments []Moment
	lastSec := -999.0

	for _, c := range tl.Casts {
		if tl.CanonicalOwner(c.Caster) != targetNPC || !IsBlinkAbility(c.Ability) {
			continue
		}
		if c.Sec-lastSec < 8.0 {
			continue
		}
		// 统计跳刀后 3.5s 内对敌方英雄施加的硬控人数（不含单体沉默等软控，避免紫怨误触发）。
		ccVictims := make(map[string]bool)
		firstCCSec := c.Sec
		ccAbility := ""
		ccIsUlt := false
		for _, mod := range tl.Modifiers {
			if mod.Sec < c.Sec-0.1 {
				continue
			}
			if mod.Sec > c.Sec+3.5 {
				break
			}
			if tl.CanonicalOwner(mod.Caster) != targetNPC || !tl.IsEnemy(mod.Target) {
				continue
			}
			isHardCC := mod.IsStun || mod.IsRoot || mod.IsMotionCtrl || cat.IsBigTeamfightModifier(mod.Modifier, mod.Ability)
			if isHardCC {
				if len(ccVictims) == 0 {
					firstCCSec = mod.Sec
					ccAbility = mod.Ability
					ccIsUlt = mod.IsUltimate || cat.IsKnownUltimate(mod.Ability) || cat.IsBigTeamfightModifier(mod.Modifier, mod.Ability)
				}
				ccVictims[mod.Target] = true
			}
		}

		// 检查是否接大团控技能。
		castBigTeamfight := false
		for _, fc := range tl.Casts {
			if fc.Sec < c.Sec-0.1 {
				continue
			}
			if fc.Sec > c.Sec+3.0 {
				break
			}
			if tl.CanonicalOwner(fc.Caster) == targetNPC && (cat.IsBigTeamfightModifier("", fc.Ability) || fc.IsUltimate) {
				castBigTeamfight = true
				if ccAbility == "" || !ccIsUlt {
					ccAbility = fc.Ability
					ccIsUlt = true
				}
				break
			}
		}

		// 统计跳刀后 7.0s 内的敌方阵亡与主角参与数。
		teamKills := 0
		targetKills := 0
		lastKillSec := firstCCSec
		for _, ed := range tl.EnemyDeaths {
			if ed.Sec < c.Sec-0.1 {
				continue
			}
			if ed.Sec > c.Sec+7.0 {
				break
			}
			if ed.TargetParticipated {
				teamKills++
				if ed.TargetKilled {
					targetKills++
				}
				if ed.Sec > lastKillSec {
					lastKillSec = ed.Sec
				}
			}
		}

		// 高精度门禁：
		// 1) 跳刀硬控 >=3 人且团队斩杀 >=1；
		// 2) 跳刀硬控 >=2 人且团队斩杀 >=2；
		// 3) 跳刀接大团控且硬控 >=2 人（或团队斩杀 >=2 且主角至少参与击杀）。
		qualified := (len(ccVictims) >= 3 && teamKills >= 1) ||
			(len(ccVictims) >= 2 && teamKills >= 2) ||
			(castBigTeamfight && len(ccVictims) >= 2 && teamKills >= 1)
		if !qualified {
			continue
		}
		lastSec = c.Sec
		score := meta.BaseScore + (len(ccVictims)-2)*3 + teamKills*2
		if score > 68 {
			score = 68
		}
		endSec := lastKillSec
		if endSec < c.Sec+2.0 {
			endSec = c.Sec + 2.0
		}
		followEventType := "cast"
		if ccIsUlt {
			followEventType = "ultimate"
		}
		keyEvents := []KeyEvent{
			{
				Sec:    round2(c.Sec),
				Type:   "blink_in",
				Detail: c.Ability,
				Role:   KeyEventRoleSetup,
				Weight: 5.0,
			},
		}
		if ccAbility != "" {
			keyEvents = append(keyEvents, KeyEvent{
				Sec:    round2(firstCCSec),
				Type:   followEventType,
				Detail: ccAbility,
				Role:   KeyEventRoleClimax,
				Weight: 7.5,
			})
		}
		moments = append(moments, Moment{
			Type:           TypeBlinkInitiation,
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
			Tags:           []string{"blink_initiation", "teamfight_setup"},
			KeyEvents:      keyEvents,
			Reasons:        []string{fmt.Sprintf("跳刀先手控住 %d 人，团队斩杀 %d 人", len(ccVictims), teamKills)},
		})
	}
	return moments
}

// GreatEscapeDetector 识别主角在多敌围剿下掉至丝血（<=12% HP）并使用位移/保命技能成功生还的极限逃生。
type GreatEscapeDetector struct{}

func (GreatEscapeDetector) ID() string { return TypeGreatEscape }

func (GreatEscapeDetector) Meta() SceneMeta {
	if m, ok := LookupScene(TypeGreatEscape); ok {
		return m
	}
	return SceneMeta{
		Type: TypeGreatEscape, Label: LabelGreatEscape, LabelCN: ClipLabelCN(TypeGreatEscape),
		Category: CategoryPrimary, BaseScore: 54, Priority: 6,
		PreExpandSec: 6, PostExpandSec: 4, MaxDurationSec: 22,
	}
}

func (d GreatEscapeDetector) Detect(tl *MatchTimeline) []Moment {
	if tl == nil || tl.Target == nil || len(tl.Damages) == 0 {
		return nil
	}
	targetNPC := tl.Target.HeroNPC
	meta := d.Meta()
	cat := catalog.Default()
	var moments []Moment
	lastEscapeSec := -999.0

	for _, dmg := range tl.Damages {
		if dmg.Target != targetNPC || dmg.Sec-lastEscapeSec < 15.0 {
			continue
		}
		hpPct := dmg.HPPct
		if hpPct <= 0 && dmg.MaxHP > 0 && dmg.RemainingHP > 0 {
			hpPct = float64(dmg.RemainingHP) / float64(dmg.MaxHP)
		}
		isCritical := (hpPct > 0 && hpPct <= 0.12) || (dmg.RemainingHP > 0 && dmg.RemainingHP <= 150)
		if !isCritical {
			continue
		}
		// 必须生还：丝血后 10s 内不能死亡。
		if !tl.SurvivedAfter(targetNPC, dmg.Sec, 10.0) {
			continue
		}
		// 必须处于多敌围剿（5s 内受到 >=2 名不同敌方英雄伤害）。
		attackers := make(map[string]bool)
		startSec := dmg.Sec
		for _, prev := range tl.Damages {
			if prev.Sec < dmg.Sec-5.0 {
				continue
			}
			if prev.Sec > dmg.Sec+1.0 {
				break
			}
			if prev.Target == targetNPC && prev.AttackerIsHero && tl.IsEnemy(prev.Attacker) {
				attackers[prev.Attacker] = true
				if prev.Sec < startSec {
					startSec = prev.Sec
				}
			}
		}
		if len(attackers) < 2 {
			continue
		}
		// 丝血前后 [-2s, +4s] 必须使用了位移、TP、跳刀或保命技能/物品。
		escapeAbility := ""
		escapeSec := dmg.Sec
		for _, c := range tl.Casts {
			if c.Sec < dmg.Sec-2.0 {
				continue
			}
			if c.Sec > dmg.Sec+4.0 {
				break
			}
			if tl.CanonicalOwner(c.Caster) != targetNPC {
				continue
			}
			if c.IsMobility || IsBlinkAbility(c.Ability) || cat.IsTeleportAbility(c.Ability) || cat.IsSaveAbilityOrModifier(c.Ability) ||
				c.Ability == "item_black_king_bar" || c.Ability == "item_cyclone" || c.Ability == "item_wind_waker" || c.Ability == "item_manta" {
				escapeAbility = c.Ability
				escapeSec = c.Sec
				break
			}
		}
		if escapeAbility == "" {
			continue
		}
		lastEscapeSec = dmg.Sec
		score := meta.BaseScore
		if len(attackers) >= 3 {
			score += 5
		}
		if hpPct > 0 && hpPct <= 0.06 {
			score += 4
		}
		moments = append(moments, Moment{
			Type:           TypeGreatEscape,
			Category:       CategoryPrimary,
			StartSec:       startSec,
			EndSec:         escapeSec + 2.0,
			Score:          score,
			Priority:       meta.Priority,
			PreExpandSec:   meta.PreExpandSec,
			PostExpandSec:  meta.PostExpandSec,
			MaxDurationSec: meta.MaxDurationSec,
			AssistOnly:     true,
			Tags:           []string{"great_escape", "clutch_survived"},
			KeyEvents: []KeyEvent{
				{
					Sec:    round2(dmg.Sec),
					Type:   "low_hp",
					Role:   KeyEventRoleSetup,
					Weight: 3.5,
				},
				{
					Sec:    round2(escapeSec),
					Type:   "escape",
					Detail: escapeAbility,
					Role:   KeyEventRoleClimax,
					Weight: 7.0,
				},
			},
			Reasons: []string{fmt.Sprintf("%d 名敌方围剿丝血生还", len(attackers))},
		})
	}
	return moments
}

// ReincarnationTurnDetector 识别主角触发不朽盾/冥魂大帝重生后反打斩杀的翻盘高光。
type ReincarnationTurnDetector struct{}

func (ReincarnationTurnDetector) ID() string { return TypeReincarnationTurn }

func (ReincarnationTurnDetector) Meta() SceneMeta {
	if m, ok := LookupScene(TypeReincarnationTurn); ok {
		return m
	}
	return SceneMeta{
		Type: TypeReincarnationTurn, Label: LabelReincarnationTurn, LabelCN: ClipLabelCN(TypeReincarnationTurn),
		Category: CategoryPrimary, BaseScore: 62, Priority: 7,
		PreExpandSec: 6, PostExpandSec: 5, MaxDurationSec: 28,
	}
}

func (d ReincarnationTurnDetector) Detect(tl *MatchTimeline) []Moment {
	if tl == nil || tl.Target == nil || len(tl.Deaths) == 0 {
		return nil
	}
	targetNPC := tl.Target.HeroNPC
	meta := d.Meta()
	var moments []Moment

	for _, death := range tl.Deaths {
		if death.Victim != targetNPC || !death.WillReincarnate {
			continue
		}
		// 复活耗时约 3-5s，在 [death.Sec+3.0, death.Sec+18.0] 窗口内检查反杀战果。
		winLo := death.Sec + 3.0
		winHi := death.Sec + 18.0
		kills := 0
		participations := 0
		lastAct := winLo
		var killEvents []KeyEvent
		for _, ed := range tl.EnemyDeaths {
			if ed.Sec < winLo {
				continue
			}
			if ed.Sec > winHi {
				break
			}
			if ed.TargetParticipated {
				participations++
				if ed.TargetKilled {
					kills++
					killEvents = append(killEvents, KeyEvent{
						Sec:        round2(ed.Sec),
						Type:       "kill",
						Target:     ed.Victim,
						Role:       KeyEventRoleClimax,
						Weight:     6.0,
						TargetSlot: tl.SlotOfNPC(ed.Victim),
					})
				}
				if ed.Sec > lastAct {
					lastAct = ed.Sec
				}
			}
		}
		if kills < 1 && participations < 2 {
			continue
		}
		score := meta.BaseScore + kills*4 + (participations-kills)*2
		if score > 82 {
			score = 82
		}
		keyEvents := append([]KeyEvent{{
			Sec:    round2(death.Sec),
			Type:   "reincarnation",
			Role:   KeyEventRoleSetup,
			Weight: 5.5,
		}}, killEvents...)
		moments = append(moments, Moment{
			Type:           TypeReincarnationTurn,
			Category:       CategoryPrimary,
			StartSec:       death.Sec,
			EndSec:         lastAct,
			Score:          score,
			Priority:       meta.Priority,
			PreExpandSec:   meta.PreExpandSec,
			PostExpandSec:  meta.PostExpandSec,
			MaxDurationSec: meta.MaxDurationSec,
			TargetKills:    kills,
			AssistOnly:     kills == 0,
			Tags:           []string{"reincarnation_turn"},
			KeyEvents:      keyEvents,
			Reasons:        []string{fmt.Sprintf("复活后反打参与击杀 %d 人", participations)},
		})
	}
	return moments
}

// SpellCounterDetector 识别主角使用莲花/林肯/分身斧/相位转移等躲避或反弹高威胁敌方技能并反打的场景。
type SpellCounterDetector struct{}

func (SpellCounterDetector) ID() string { return TypeSpellCounter }

func (SpellCounterDetector) Meta() SceneMeta {
	if m, ok := LookupScene(TypeSpellCounter); ok {
		return m
	}
	return SceneMeta{
		Type: TypeSpellCounter, Label: LabelSpellCounter, LabelCN: ClipLabelCN(TypeSpellCounter),
		Category: CategoryPrimary, BaseScore: 58, Priority: 6,
		PreExpandSec: 5, PostExpandSec: 4.5, MaxDurationSec: 20,
	}
}

func (d SpellCounterDetector) Detect(tl *MatchTimeline) []Moment {
	if tl == nil || tl.Target == nil {
		return nil
	}
	if len(tl.SpellDodges) == 0 && len(tl.SpellAbsorbs) == 0 {
		return nil
	}
	targetNPC := tl.Target.HeroNPC
	meta := d.Meta()
	cat := catalog.Default()

	all := make([]SpellDodgeRecord, 0, len(tl.SpellDodges)+len(tl.SpellAbsorbs))
	all = append(all, tl.SpellDodges...)
	all = append(all, tl.SpellAbsorbs...)

	var moments []Moment
	lastSec := -999.0
	for _, ev := range all {
		if ev.Evader != targetNPC || !tl.IsEnemy(ev.Attacker) {
			continue
		}
		if ev.Sec-lastSec < 6.0 {
			continue
		}
		// 仅高价值敌方技能（高威胁反制池或终极技能）才成片，过滤普通小技能躲避噪音。
		if !cat.IsHighImpactCounterplay(ev.Ability) && !cat.IsKnownUltimate(ev.Ability) {
			continue
		}
		// 躲避/反弹后 8s 内不能立刻死亡，且需有反打战果（参与击杀或反手造成高额伤害）。
		if !tl.SurvivedAfter(targetNPC, ev.Sec, 6.0) {
			continue
		}
		kills := 0
		participations := 0
		endSec := ev.Sec + 2.0
		for _, ed := range tl.EnemyDeaths {
			if ed.Sec < ev.Sec-0.1 {
				continue
			}
			if ed.Sec > ev.Sec+8.0 {
				break
			}
			if ed.TargetParticipated {
				participations++
				if ed.TargetKilled {
					kills++
				}
				if ed.Sec > endSec {
					endSec = ed.Sec
				}
			}
		}
		if participations < 1 {
			continue
		}
		lastSec = ev.Sec
		score := meta.BaseScore + kills*4
		if score > 74 {
			score = 74
		}
		moments = append(moments, Moment{
			Type:           TypeSpellCounter,
			Category:       CategoryPrimary,
			StartSec:       ev.Sec,
			EndSec:         endSec,
			Score:          score,
			Priority:       meta.Priority,
			PreExpandSec:   meta.PreExpandSec,
			PostExpandSec:  meta.PostExpandSec,
			MaxDurationSec: meta.MaxDurationSec,
			TargetKills:    kills,
			AssistOnly:     kills == 0,
			Tags:           []string{"spell_counter", "spell_reflect"},
			KeyEvents: []KeyEvent{{
				Sec:        round2(ev.Sec),
				Type:       "spell_reflect",
				Target:     ev.Attacker,
				Detail:     ev.Ability,
				Role:       KeyEventRoleClimax,
				Weight:     7.0,
				TargetSlot: tl.SlotOfNPC(ev.Attacker),
			}},
			Reasons: []string{fmt.Sprintf("完美反制 %s 并反打收割", AbilityCNName(ev.Ability))},
		})
	}
	return moments
}

// SmokeGankDetector 识别开雾奇袭后成功斩杀敌方核心/多名敌人的战术联动高光。
type SmokeGankDetector struct{}

func (SmokeGankDetector) ID() string { return TypeSmokeGank }

func (SmokeGankDetector) Meta() SceneMeta {
	if m, ok := LookupScene(TypeSmokeGank); ok {
		return m
	}
	return SceneMeta{
		Type: TypeSmokeGank, Label: LabelSmokeGank, LabelCN: ClipLabelCN(TypeSmokeGank),
		Category: CategoryPrimary, BaseScore: 55, Priority: 6,
		PreExpandSec: 7, PostExpandSec: 4.5, MaxDurationSec: 24,
	}
}

func (d SmokeGankDetector) Detect(tl *MatchTimeline) []Moment {
	if tl == nil || tl.Target == nil {
		return nil
	}
	targetNPC := tl.Target.HeroNPC
	meta := d.Meta()

	// 收集主角进入诡计之雾的时刻（自身或队友开雾获得 modifier_smoke_of_deceit，或主角施放 item_smoke_of_deceit）。
	var smokeStarts []float64
	for _, m := range tl.Modifiers {
		if m.Target == targetNPC && strings.Contains(m.Modifier, "smoke_of_deceit") {
			if len(smokeStarts) == 0 || m.Sec-smokeStarts[len(smokeStarts)-1] >= 12.0 {
				smokeStarts = append(smokeStarts, m.Sec)
			}
		}
	}
	for _, c := range tl.Casts {
		if tl.CanonicalOwner(c.Caster) == targetNPC && c.Ability == "item_smoke_of_deceit" {
			dup := false
			for _, st := range smokeStarts {
				if c.Sec-st >= -2.0 && c.Sec-st <= 12.0 {
					dup = true
					break
				}
			}
			if !dup {
				smokeStarts = append(smokeStarts, c.Sec)
			}
		}
	}
	if len(smokeStarts) == 0 {
		return nil
	}

	var moments []Moment
	for _, sSec := range smokeStarts {
		// 过滤战斗中途开雾躲弹道：开雾前 3.0s 内主角不应正与敌方英雄交战。
		inCombatBefore := false
		for _, dmg := range tl.Damages {
			if dmg.Sec < sSec-3.0 {
				continue
			}
			if dmg.Sec > sSec {
				break
			}
			if (dmg.Attacker == targetNPC && tl.IsEnemy(dmg.Target)) || (dmg.Target == targetNPC && dmg.AttackerIsHero && tl.IsEnemy(dmg.Attacker)) {
				inCombatBefore = true
				break
			}
		}
		if inCombatBefore {
			continue
		}

		// 开雾后 [3s, 30s] 内发生主角参与的击杀（要求真正的团战奇袭：>=2 人阵亡，或主角亲手斩杀且开雾后迅速接战）。
		kills := 0
		participations := 0
		firstKill := -1.0
		lastKill := -1.0
		for _, ed := range tl.EnemyDeaths {
			if ed.Sec < sSec+3.0 {
				continue
			}
			if ed.Sec > sSec+30.0 {
				break
			}
			if ed.TargetParticipated {
				participations++
				if ed.TargetKilled {
					kills++
				}
				if firstKill < 0 {
					firstKill = ed.Sec
				}
				lastKill = ed.Sec
			}
		}
		// 高精度门禁：至少斩杀 2 名敌方英雄（主角参与），或主角亲手完成击杀且参与 >=2 人。
		// 单人纯助攻的零星开雾不单独成片，防止低质量噪音挤占高光名额。
		if participations < 2 {
			continue
		}
		// 寻找破雾接战起点（开雾后首次对敌方造成伤害或施加控制），确保 smoke_break 位于高潮前。
		breakSec := firstKill - 3.0
		for _, dmg := range tl.Damages {
			if dmg.Sec < sSec+1.0 {
				continue
			}
			if dmg.Sec >= firstKill {
				break
			}
			if tl.CanonicalOwner(dmg.Attacker) == targetNPC && tl.IsEnemy(dmg.Target) {
				breakSec = dmg.Sec - 0.5
				break
			}
		}
		if breakSec < sSec {
			breakSec = sSec
		}
		clipStart := breakSec - 1.5
		if clipStart < sSec {
			clipStart = sSec
		}
		score := meta.BaseScore + (participations-2)*3 + kills*2
		if score > 60 {
			score = 60
		}
		moments = append(moments, Moment{
			Type:           TypeSmokeGank,
			Category:       CategoryPrimary,
			StartSec:       clipStart,
			EndSec:         lastKill,
			Score:          score,
			Priority:       meta.Priority,
			PreExpandSec:   meta.PreExpandSec,
			PostExpandSec:  meta.PostExpandSec,
			MaxDurationSec: meta.MaxDurationSec,
			TargetKills:    kills,
			AssistOnly:     kills == 0,
			Tags:           []string{"smoke_gank"},
			KeyEvents: []KeyEvent{{
				Sec:    round2(breakSec),
				Type:   "smoke_break",
				Detail: "item_smoke_of_deceit",
				Role:   KeyEventRoleSetup,
				Weight: 4.5,
			}},
			Reasons: []string{fmt.Sprintf("开雾奇袭斩杀 %d 名敌方英雄", participations)},
		})
	}
	return moments
}

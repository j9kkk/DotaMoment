package analyzer

import (
	"fmt"
	"math"
	"strings"

	"github.com/j9kkk/dotamoment/internal/catalog"
)

// AbilityCNName 将 Dota 2 技能、物品或状态名映射为可读中文名（唯一来源：internal/catalog）。
func AbilityCNName(raw string) string {
	return catalog.Default().AbilityCN(raw)
}

// FormatKeyEventDesc 将单条 KeyEvent 格式化为面向用户的简明中文事件描述。
func FormatKeyEventDesc(ev KeyEvent) string {
	targetCN := HeroCNName(ev.Target)
	abilityCN := AbilityCNName(ev.Detail)

	switch ev.Type {
	case "kill":
		switch {
		case abilityCN != "" && targetCN != "":
			return fmt.Sprintf("%s 击杀 %s", abilityCN, targetCN)
		case targetCN != "":
			return fmt.Sprintf("击杀 %s", targetCN)
		case abilityCN != "":
			return fmt.Sprintf("%s 击杀", abilityCN)
		default:
			return "完成击杀"
		}
	case "assist":
		if targetCN != "" {
			return fmt.Sprintf("助攻 %s", targetCN)
		}
		return "参与助攻"
	case "low_hp":
		return formatLowHPDetail(ev.Detail)
	case "ally_low_hp":
		if targetCN != "" {
			return fmt.Sprintf("队友 %s 濒危", targetCN)
		}
		return "队友残血"
	case "cast":
		if abilityCN != "" {
			return fmt.Sprintf("预判释放 %s", abilityCN)
		}
		return "预判施法"
	case "ultimate":
		if abilityCN != "" {
			return fmt.Sprintf("%s 团控", abilityCN)
		}
		return "完美团控"
	case "save":
		switch {
		case abilityCN != "" && targetCN != "":
			return fmt.Sprintf("%s 救下 %s", abilityCN, targetCN)
		case targetCN != "":
			return fmt.Sprintf("极限救下 %s", targetCN)
		case abilityCN != "":
			return fmt.Sprintf("%s 极限救人", abilityCN)
		default:
			return "极限救人"
		}
	case "buyback":
		return "买活重返战场"
	case TypeAegisSnatch:
		return "极限抢下不朽盾"
	case TypeGodlike:
		return "达成超越神杀"
	case "burst_start":
		if targetCN != "" {
			return fmt.Sprintf("爆发集火 %s", targetCN)
		}
		return "爆发起手"
	case "interrupt":
		switch {
		case targetCN != "" && abilityCN != "":
			return fmt.Sprintf("打断 %s %s", targetCN, abilityCN)
		case abilityCN != "":
			return fmt.Sprintf("极限打断 %s", abilityCN)
		case targetCN != "":
			return fmt.Sprintf("打断 %s 施法", targetCN)
		default:
			return "极限打断持续施法"
		}
	case "tp_arrival":
		return "传送支援落地"
	case "spell_reflect":
		if abilityCN != "" {
			return fmt.Sprintf("反制抵挡 %s", abilityCN)
		}
		return "关键技能弹反"
	case "blink_in":
		if abilityCN != "" {
			return fmt.Sprintf("%s切入先手", abilityCN)
		}
		return "跳刀切入先手"
	case "escape":
		if abilityCN != "" {
			return fmt.Sprintf("%s极限逃生", abilityCN)
		}
		return "丝血极限逃生"
	case "reincarnation":
		return "触发重生再战"
	case "smoke_break":
		return "开雾破雾奇袭"
	default:
		if targetCN != "" {
			return fmt.Sprintf("%s %s", ClipLabelCN(ev.Type), targetCN)
		}
		if abilityCN != "" {
			return abilityCN
		}
		return ClipLabelCN(ev.Type)
	}
}

func formatLowHPDetail(detail string) string {
	d := strings.TrimSpace(detail)
	if strings.HasPrefix(d, "hp_") {
		val := strings.TrimPrefix(d, "hp_")
		if strings.HasSuffix(val, "%") {
			return "残血 " + val
		}
		if val != "" {
			return "残血 " + val + " HP"
		}
	}
	return "极限残血"
}

// PopulateClipSummaries 批量为每个 Clip 填充可读中文 Summary 及每条 KeyEvent 的 Desc。
// 若 Clip 已有非空 Summary（如用户预览选中并回传的摘要），保持原样不覆盖。
func PopulateClipSummaries(clips []Clip, tl *MatchTimeline) {
	for i := range clips {
		for j := range clips[i].KeyEvents {
			if strings.TrimSpace(clips[i].KeyEvents[j].Desc) == "" {
				clips[i].KeyEvents[j].Desc = FormatKeyEventDesc(clips[i].KeyEvents[j])
			}
		}
		if strings.TrimSpace(clips[i].Summary) == "" {
			clips[i].Summary = BuildClipSummary(&clips[i], tl)
		}
	}
}

// BuildClipSummary 根据片段类型、标签、关键事件与时间线事实，生成一句清晰准确的中文高光说明。
func BuildClipSummary(clip *Clip, tl *MatchTimeline) string {
	if clip == nil {
		return ""
	}
	for i := range clip.KeyEvents {
		if strings.TrimSpace(clip.KeyEvents[i].Desc) == "" {
			clip.KeyEvents[i].Desc = FormatKeyEventDesc(clip.KeyEvents[i])
		}
	}

	kills := collectClipKills(clip, tl)
	victims := collectVictimCNs(kills, clip.KeyEvents)
	victimList := formatHeroList(victims, 3)

	var primaryAbility string
	var maxDist float64
	var maxDistVictim, maxDistAbility string
	var maxLvlDiff, attLvl, tgtLvl int
	var underleveledVictim string
	for _, k := range kills {
		if primaryAbility == "" && k.Inflictor != "" {
			primaryAbility = AbilityCNName(k.Inflictor)
		}
		d := k.Distance
		if d <= 0 && tl != nil {
			if dist, ok := tl.DistanceBetween(k.Attacker, k.Target, k.Sec); ok {
				d = dist
			}
		}
		if d > maxDist {
			maxDist = d
			maxDistVictim = HeroCNName(k.Target)
			maxDistAbility = AbilityCNName(k.Inflictor)
		}
		if k.TargetLevel > 0 && k.AttackerLevel > 0 && k.TargetLevel-k.AttackerLevel > maxLvlDiff {
			maxLvlDiff = k.TargetLevel - k.AttackerLevel
			attLvl = k.AttackerLevel
			tgtLvl = k.TargetLevel
			underleveledVictim = HeroCNName(k.Target)
		}
	}

	lowHPText := ""
	for _, ke := range clip.KeyEvents {
		if ke.Type == "low_hp" {
			lowHPText = formatLowHPDetail(ke.Detail)
			break
		}
	}

	firstBlood := clipHasTag(clip.Tags, "first_blood")
	if !firstBlood && tl != nil && tl.FirstBlood != nil && tl.Target != nil {
		for _, k := range kills {
			if isFirstBloodKill(tl, k, tl.TargetNPC()) {
				firstBlood = true
				break
			}
		}
	}

	var summary string
	switch clip.Type {
	case TypeSkillshotKill:
		var cues []string
		if clipHasTag(clip.Tags, "blink_read") {
			cues = append(cues, "预判位移")
		}
		if clipHasTag(clip.Tags, "fog_blind") {
			cues = append(cues, "迷雾盲狙")
		}
		if clipHasTag(clip.Tags, "long_range") && len(cues) == 0 {
			cues = append(cues, "超远狙杀")
		}
		prefix := strings.Join(cues, "+")
		if maxDist >= 1000 {
			distStr := fmt.Sprintf("%d码", int(math.Round(maxDist)))
			if prefix != "" {
				prefix += "，" + distStr
			} else {
				prefix = distStr
			}
		}
		snipeTarget := victimList
		snipeSkill := primaryAbility
		if len(kills) >= 2 && maxDistVictim != "" {
			snipeTarget = maxDistVictim
			if maxDistAbility != "" {
				snipeSkill = maxDistAbility
			}
		}
		action := buildKillAction(snipeSkill, snipeTarget, "狙杀")
		if prefix != "" {
			summary = prefix + action
		} else {
			summary = "精准预判" + action
		}
		if len(kills) >= 2 && maxDistVictim != "" {
			others := otherHeroes(victims, maxDistVictim)
			if len(others) > 0 {
				summary += "，同段击杀" + formatHeroList(others, 2)
			}
		}

	case TypeSoloOutplay:
		var parts []string
		if clipHasTag(clip.Tags, "underleveled") && maxLvlDiff >= 2 {
			v := underleveledVictim
			if v == "" {
				v = firstOrEmpty(victims)
			}
			parts = append(parts, fmt.Sprintf("%d级越级反杀%d级%s", attLvl, tgtLvl, v))
		} else if clipHasTag(clip.Tags, "outnumbered") {
			enemyCnt := countEnemyAttackers(clip, kills, tl)
			if enemyCnt >= 2 {
				parts = append(parts, fmt.Sprintf("1v%d以少打多反杀%s", enemyCnt, victimList))
			} else {
				parts = append(parts, "以少打多反杀"+victimList)
			}
		} else {
			parts = append(parts, "极限操作反杀"+victimList)
		}
		if len(kills) >= 2 && victimList != "" && !strings.Contains(parts[0], "、") {
			parts = append(parts, fmt.Sprintf("连续收割%s", victimList))
		} else if primaryAbility != "" {
			parts = append(parts, primaryAbility+"终结")
		}
		if lowHPText != "" {
			parts = append(parts, lowHPText+"存活")
		}
		summary = strings.Join(parts, "，")

	case TypeBurstDelete:
		verb := "瞬间秒杀"
		if clipHasTag(clip.Tags, "crit_delete") {
			verb = "暴击一击秒杀"
		}
		burstTarget := ""
		burstAbility := primaryAbility
		for _, ke := range clip.KeyEvents {
			if ke.Type == "burst_start" && ke.Target != "" {
				burstTarget = HeroCNName(ke.Target)
				break
			}
		}
		if burstTarget != "" {
			for _, k := range kills {
				if HeroCNName(k.Target) == burstTarget && k.Inflictor != "" {
					burstAbility = AbilityCNName(k.Inflictor)
					break
				}
			}
		}
		targetText := victimList
		if burstTarget != "" && len(kills) >= 2 {
			targetText = burstTarget
		}
		if burstAbility != "" && targetText != "" {
			summary = fmt.Sprintf("2秒内%s%s%s", burstAbility, verb, targetText)
		} else if targetText != "" {
			summary = fmt.Sprintf("2秒内高额爆发%s%s", verb, targetText)
		} else {
			summary = "瞬间爆发秒杀敌方英雄"
		}
		if burstTarget != "" && len(kills) >= 2 {
			if others := otherHeroes(victims, burstTarget); len(others) > 0 {
				summary += "，同段击杀" + formatHeroList(others, 2)
			}
		}
		if clipHasTag(clip.Tags, "godlike") {
			summary += "（达成超越神杀）"
		}

	case TypeClutchKill:
		hpPrefix := lowHPText
		if hpPrefix == "" {
			hpPrefix = "残血"
		}
		action := buildKillAction(primaryAbility, victimList, "反杀")
		if clipHasTag(clip.Tags, "clutch_trade") {
			summary = fmt.Sprintf("%s极限换掉%s", hpPrefix, fallbackHero(victimList))
		} else {
			summary = fmt.Sprintf("%s%s并成功存活", hpPrefix, action)
		}

	case TypeClutchSave:
		var saveAbility, saveAlly string
		for _, ke := range clip.KeyEvents {
			if ke.Type == "save" {
				saveAbility = AbilityCNName(ke.Detail)
				saveAlly = HeroCNName(ke.Target)
				break
			}
		}
		switch {
		case saveAbility != "" && saveAlly != "":
			summary = fmt.Sprintf("%s极限救下濒危队友%s", saveAbility, saveAlly)
		case saveAlly != "":
			summary = fmt.Sprintf("极限救下濒危队友%s", saveAlly)
		default:
			summary = "关键时刻极限救下队友"
		}

	case TypeClutchInterrupt:
		var intTarget, intAbility string
		for _, ke := range clip.KeyEvents {
			if ke.Type == "interrupt" {
				intTarget = HeroCNName(ke.Target)
				intAbility = AbilityCNName(ke.Detail)
				break
			}
		}
		if clipHasTag(clip.Tags, "tp_interrupt") {
			if intTarget != "" && victimList != "" {
				summary = fmt.Sprintf("极限打断%s回城，留人击杀%s", intTarget, victimList)
			} else if intTarget != "" {
				summary = fmt.Sprintf("极限打断%s回城并完成留人击杀", intTarget)
			} else {
				summary = "极限打断敌方回城并留人击杀"
			}
		} else {
			switch {
			case intTarget != "" && intAbility != "":
				summary = fmt.Sprintf("极限打断%s%s", intTarget, intAbility)
			case intAbility != "":
				summary = fmt.Sprintf("关键时刻极限打断%s", intAbility)
			case intTarget != "":
				summary = fmt.Sprintf("极限打断%s关键大招", intTarget)
			default:
				summary = "关键时刻极限打断敌方持续大招"
			}
			if victimList != "" {
				summary += "，反杀" + victimList
			}
		}

	case TypeTPCountergank:
		var saveAlly string
		for _, ke := range clip.KeyEvents {
			if ke.Type == "save" && ke.Target != "" {
				saveAlly = HeroCNName(ke.Target)
				break
			}
		}
		switch {
		case saveAlly != "" && victimList != "":
			summary = fmt.Sprintf("千里传送支援救下%s，反打击杀%s", saveAlly, victimList)
		case saveAlly != "":
			summary = fmt.Sprintf("千里传送支援救下%s，配合队友完成反杀", saveAlly)
		case victimList != "":
			summary = fmt.Sprintf("千里传送支援落地反打，击杀%s", victimList)
		default:
			summary = "千里传送支援落地扭转局部战局"
		}

	case TypeBigUltimate:
		var ultAbility string
		for _, ke := range clip.KeyEvents {
			if ke.Type == "ultimate" {
				ultAbility = AbilityCNName(ke.Detail)
				break
			}
		}
		if ultAbility == "" {
			ultAbility = "关键大招"
		}
		if victimList != "" {
			summary = fmt.Sprintf("%s完美团控开团，收割%s", ultAbility, victimList)
		} else {
			summary = fmt.Sprintf("%s完美团控多名敌人，助力团战获胜", ultAbility)
		}

	case TypeAegisSnatch:
		if victimList != "" {
			summary = fmt.Sprintf("肉山坑极限抢盾，并击杀%s", victimList)
		} else {
			summary = "敌方击杀肉山瞬间极限抢下不朽之守护"
		}

	case TypeRoshanWipe:
		if victimList != "" {
			summary = fmt.Sprintf("肉山团灭对手，击杀%s", victimList)
		} else {
			summary = "肉山团战配合队友团灭对手"
		}

	case TypeBuybackTurnaround:
		if victimList != "" {
			summary = fmt.Sprintf("买活重返战场完成翻盘反杀，击杀%s", victimList)
		} else {
			summary = "买活重返战场扭转团战局势"
		}

	case TypeRampage, TypeUltraKill, TypeTripleKill, TypeDoubleKill:
		title := ClipLabelCN(clip.Type)
		spanStr := formatKillSpan(kills)
		base := title
		if spanStr != "" {
			base = spanStr + title
		}
		if victimList != "" {
			base += " " + victimList
		}
		var extras []string
		if lowHPText != "" {
			extras = append(extras, lowHPText+"存活")
		}
		if clipHasTag(clip.Tags, "long_range") && maxDist >= 1800 {
			extras = append(extras, fmt.Sprintf("%d码远距狙杀", int(math.Round(maxDist))))
		}
		if len(extras) > 0 {
			summary = base + "（" + strings.Join(extras, "、") + "）"
		} else {
			summary = base
		}

	case TypeSkirmish:
		nKills := len(kills)
		if nKills < 2 {
			nKills = countKeyEventType(clip.KeyEvents, "kill")
		}
		spanStr := formatKillSpan(kills)
		var base string
		if spanStr != "" && nKills >= 2 {
			base = fmt.Sprintf("%s连续收割%d人", spanStr, nKills)
		} else if nKills >= 2 {
			base = fmt.Sprintf("连续收割%d人", nKills)
		} else {
			base = "连续收割敌方英雄"
		}
		if victimList != "" {
			base += "：击杀" + victimList
		}
		if primaryAbility != "" {
			base += "（" + primaryAbility + "）"
		}
		summary = base

	case TypeGodlike:
		if victimList != "" {
			summary = fmt.Sprintf("击杀%s达成超越神杀", victimList)
		} else {
			summary = "连杀势不可挡，达成超越神杀"
		}

	case TypeTeamfight:
		assistVictims := collectAssistCNs(clip.KeyEvents)
		if victimList != "" {
			if len(assistVictims) > 0 {
				summary = fmt.Sprintf("高能团战击杀%s，并参与%d次助攻", victimList, len(assistVictims))
			} else {
				summary = fmt.Sprintf("高能团战收割%s", victimList)
			}
		} else if len(assistVictims) > 0 {
			summary = fmt.Sprintf("关键团战协助击杀%s", formatHeroList(assistVictims, 3))
		} else {
			summary = "高能团战关键输出"
		}

	case TypeFirstBlood:
		action := buildKillAction(primaryAbility, victimList, "击杀")
		summary = "一血！" + action

	case TypeShutdown:
		if victimList != "" {
			summary = "终结敌方高连杀，击杀" + victimList
		} else {
			summary = "关键时刻终结敌方高连杀"
		}

	case TypeBlinkInitiation:
		var initAbility string
		for _, ke := range clip.KeyEvents {
			if (ke.Type == "ultimate" || ke.Type == "cast") && ke.Detail != "" {
				initAbility = AbilityCNName(ke.Detail)
				break
			}
		}
		switch {
		case initAbility != "" && victimList != "":
			summary = fmt.Sprintf("跳刀先手接%s开团，斩杀%s", initAbility, victimList)
		case victimList != "":
			summary = fmt.Sprintf("跳刀先手果断切入开团，斩杀%s", victimList)
		case initAbility != "":
			summary = fmt.Sprintf("跳刀先手接%s控住多名敌人，助力团战收割", initAbility)
		default:
			summary = "跳刀先手果断切入开团，助力团战获胜"
		}

	case TypeGreatEscape:
		var escAbility string
		for _, ke := range clip.KeyEvents {
			if ke.Type == "escape" && ke.Detail != "" {
				escAbility = AbilityCNName(ke.Detail)
				break
			}
		}
		if escAbility != "" {
			summary = fmt.Sprintf("多敌围剿下丝血使用%s极限逃生", escAbility)
		} else {
			summary = "多敌围剿下丝血极限逃生"
		}

	case TypeReincarnationTurn:
		if victimList != "" {
			summary = fmt.Sprintf("触发重生反打翻盘，收割%s", victimList)
		} else {
			summary = "触发重生反打翻盘，助力团战获胜"
		}

	case TypeSpellCounter:
		var reflected string
		for _, ke := range clip.KeyEvents {
			if ke.Type == "spell_reflect" && ke.Detail != "" {
				reflected = AbilityCNName(ke.Detail)
				break
			}
		}
		switch {
		case reflected != "" && victimList != "":
			summary = fmt.Sprintf("极限反制%s，反手击杀%s", reflected, victimList)
		case reflected != "":
			summary = fmt.Sprintf("极限反制%s并配合队友反打", reflected)
		case victimList != "":
			summary = fmt.Sprintf("关键技能反制并反杀%s", victimList)
		default:
			summary = "关键时刻极限反制敌方核心技能"
		}

	case TypeSmokeGank:
		assistVictims := collectAssistCNs(clip.KeyEvents)
		switch {
		case victimList != "":
			summary = fmt.Sprintf("开雾奇袭得手，斩杀%s", victimList)
		case len(assistVictims) > 0:
			summary = fmt.Sprintf("开雾奇袭配合队友击杀%s", formatHeroList(assistVictims, 3))
		default:
			summary = "开雾奇袭成功收割敌方英雄"
		}

	case TypeSoloKill:
		var prefix []string
		if firstBlood {
			prefix = append(prefix, "一血！")
		}
		var quals []string
		if maxLvlDiff >= 2 {
			quals = append(quals, fmt.Sprintf("%d级越级", attLvl))
		}
		if maxDist >= 1000 {
			quals = append(quals, fmt.Sprintf("%d码", int(math.Round(maxDist))))
		} else if clipHasTag(clip.Tags, "solo_damage") {
			quals = append(quals, "高额单杀")
		}
		action := buildKillAction(primaryAbility, victimList, "击杀")
		if len(quals) == 1 && quals[0] == "高额单杀" && primaryAbility == "" && victimList != "" {
			summary = strings.Join(prefix, "") + "高额输出单杀" + victimList
		} else {
			summary = strings.Join(prefix, "") + strings.Join(quals, "") + action
		}

	default:
		if victimList != "" {
			summary = buildKillAction(primaryAbility, victimList, "击杀")
		} else if assistVictims := collectAssistCNs(clip.KeyEvents); len(assistVictims) > 0 {
			summary = "团战助攻 " + formatHeroList(assistVictims, 3)
		} else {
			summary = ClipLabelCN(clip.Label)
		}
	}

	if firstBlood && clip.Type != TypeSoloKill && !strings.HasPrefix(summary, "一血") {
		summary = "一血！" + summary
	}
	if clipHasTag(clip.Tags, "spell_reflect") && !strings.Contains(summary, "反制") && !strings.Contains(summary, "弹反") {
		var reflectAbility string
		for _, ke := range clip.KeyEvents {
			if ke.Type == "spell_reflect" && ke.Detail != "" {
				reflectAbility = AbilityCNName(ke.Detail)
				break
			}
		}
		if reflectAbility != "" {
			summary += fmt.Sprintf("（反制%s）", reflectAbility)
		} else {
			summary += "（关键技能弹反）"
		}
	}
	if clipHasTag(clip.Tags, "highground_fight") && !strings.Contains(summary, "高地") {
		summary += "（高地决战）"
	}
	if clip.Camera != nil && clip.Camera.Mode == ViewModePlayerView && !strings.Contains(summary, "第一视角") {
		summary += "（第一视角）"
	}
	return summary
}

func collectClipKills(clip *Clip, tl *MatchTimeline) []KillRecord {
	if tl != nil && tl.Target != nil {
		targetNPC := tl.TargetNPC()
		var out []KillRecord
		for _, k := range tl.Kills {
			if k.Attacker == targetNPC && k.Sec >= clip.StartSec-0.05 && k.Sec <= clip.EndSec+0.05 {
				out = append(out, k)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	var out []KillRecord
	for _, ke := range clip.KeyEvents {
		if ke.Type == "kill" {
			out = append(out, KillRecord{
				Sec:       ke.Sec,
				Target:    ke.Target,
				Inflictor: ke.Detail,
			})
		}
	}
	return out
}

func collectVictimCNs(kills []KillRecord, events []KeyEvent) []string {
	var out []string
	for _, k := range kills {
		if cn := HeroCNName(k.Target); cn != "" {
			out = append(out, cn)
		}
	}
	if len(out) == 0 {
		for _, ke := range events {
			if ke.Type == "kill" {
				if cn := HeroCNName(ke.Target); cn != "" {
					out = append(out, cn)
				}
			}
		}
	}
	return out
}

func collectAssistCNs(events []KeyEvent) []string {
	var out []string
	for _, ke := range events {
		if ke.Type == "assist" {
			if cn := HeroCNName(ke.Target); cn != "" {
				out = append(out, cn)
			}
		}
	}
	return dedupStrings(out)
}

func formatHeroList(names []string, limit int) string {
	if len(names) == 0 {
		return ""
	}
	if limit <= 0 || len(names) <= limit {
		return strings.Join(names, "、")
	}
	return fmt.Sprintf("%s等%d人", strings.Join(names[:limit], "、"), len(names))
}

func firstOrEmpty(names []string) string {
	if len(names) == 0 {
		return ""
	}
	return names[0]
}

func otherHeroes(names []string, exclude string) []string {
	var out []string
	skipped := false
	for _, n := range names {
		if !skipped && n == exclude {
			skipped = true
			continue
		}
		out = append(out, n)
	}
	return out
}

func fallbackHero(name string) string {
	if name == "" {
		return "敌方英雄"
	}
	return name
}

func buildKillAction(abilityCN, victimList, verb string) string {
	switch {
	case abilityCN != "" && victimList != "":
		return fmt.Sprintf("%s%s%s", abilityCN, verb, victimList)
	case victimList != "":
		return fmt.Sprintf("%s%s", verb, victimList)
	case abilityCN != "":
		return fmt.Sprintf("%s%s敌方英雄", abilityCN, verb)
	default:
		return verb + "敌方英雄"
	}
}

func formatKillSpan(kills []KillRecord) string {
	if len(kills) < 2 {
		return ""
	}
	span := kills[len(kills)-1].Sec - kills[0].Sec
	if span < 0.2 {
		return "瞬间"
	}
	if span < 10.0 {
		return fmt.Sprintf("%.1f秒内", span)
	}
	return fmt.Sprintf("%d秒内", int(math.Round(span)))
}

func countKeyEventType(events []KeyEvent, typ string) int {
	n := 0
	for _, ke := range events {
		if ke.Type == typ {
			n++
		}
	}
	return n
}

func clipHasTag(tags []string, want string) bool {
	for _, t := range tags {
		if t == want {
			return true
		}
	}
	return false
}

func countEnemyAttackers(clip *Clip, kills []KillRecord, tl *MatchTimeline) int {
	if tl == nil || tl.Target == nil {
		return 0
	}
	targetNPC := tl.TargetNPC()
	hi := clip.EndSec
	if len(kills) > 0 {
		hi = kills[0].Sec
	}
	lo := hi - 6.0
	if lo < 0 {
		lo = 0
	}
	attackers := map[string]struct{}{}
	for _, d := range tl.DamagesTo(targetNPC, lo, hi+0.05) {
		if d.AttackerIsHero && tl.IsEnemy(d.Attacker) {
			attackers[d.Attacker] = struct{}{}
		}
	}
	return len(attackers)
}

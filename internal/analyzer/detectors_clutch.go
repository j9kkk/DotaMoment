package analyzer

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/j9kkk/dotamoment/internal/catalog"
)

const (
	// clutchTradeScore 是残血反杀后 2.5s 内被换掉时的降权分值。
	clutchTradeScore = 42
	// clutchSurviveWindow 是判定残血反杀是否存活（非 1 换 1）的赛后观察窗（秒）。
	clutchSurviveWindow = 2.5
	// clutchSaveSurviveWindow 是极限救人后要求队友存活的最短时长（秒）。
	clutchSaveSurviveWindow = 5.0
)

// isLowHPState 判断某次受伤后是否达到残血门槛：
// 有 MaxHP 时要求 HPPct <= 15% 或 (RemainingHP <= 200 && HPPct <= 25%)；
// 无 MaxHP 时退回 RemainingHP <= 200。
func isLowHPState(remainingHP, maxHP int, hpPct float64) (bool, float64, bool) {
	if remainingHP <= 0 {
		return false, 0, false
	}
	if maxHP > 0 {
		pct := hpPct
		if pct <= 0 {
			pct = float64(remainingHP) / float64(maxHP)
		}
		if pct <= 0.15 || (remainingHP <= ClutchMaxHealth && pct <= 0.25) {
			return true, pct, true
		}
		return false, pct, true
	}
	return remainingHP <= ClutchMaxHealth, 0, false
}

// hasEnemyHeroDamageInRange 检查在 [fromSec, toSec] 内是否有敌方英雄对 targetNPC 造成了伤害。
func hasEnemyHeroDamageInRange(tl *MatchTimeline, targetNPC string, fromSec, toSec float64) bool {
	for _, d := range tl.DamagesTo(targetNPC, fromSec, toSec) {
		if d.AttackerIsHero && d.Attacker != targetNPC && !tl.IsAlly(d.Attacker) {
			return true
		}
	}
	return false
}

// ClutchKillDetector 识别残血反杀：
//   - 结合实体 MaxHP 比例（HPPct <= 15% 或 HP<=200 && HPPct<=25%，无 MaxHP 时退回 HP<=200）；
//   - 要求 [lowHPSec-8s, killSec] 内存在敌方英雄交战伤害（过滤野怪/防御塔单独打残后远距离收人头）；
//   - 击杀后 2.5s 内存活给满分 55（极低血量 <=8% 额外 +5）并标 clutch_survived；换掉则降权 42 并标 clutch_trade。
type ClutchKillDetector struct{}

func (ClutchKillDetector) ID() string { return TypeClutchKill }

func (ClutchKillDetector) Meta() SceneMeta {
	m, _ := LookupScene(TypeClutchKill)
	return m
}

func (ClutchKillDetector) Detect(tl *MatchTimeline) []Moment {
	const clutchMergeGap = 10.0

	if tl == nil || tl.Target == nil {
		return nil
	}
	meta := ClutchKillDetector{}.Meta()
	targetNPC := tl.TargetNPC()

	type lowPoint struct {
		sec    float64
		hp     int
		hpPct  float64
		hasPct bool
	}
	var lows []lowPoint
	for _, d := range tl.Damages {
		if d.Target != targetNPC || d.RemainingHP <= 0 {
			continue
		}
		maxHP := d.MaxHP
		if maxHP <= 0 {
			if mh, ok := tl.HeroMaxHPAt(targetNPC, d.Sec); ok {
				maxHP = mh
			}
		}
		ok, pct, hasPct := isLowHPState(d.RemainingHP, maxHP, d.HPPct)
		if !ok {
			continue
		}
		lows = append(lows, lowPoint{sec: d.Sec, hp: d.RemainingHP, hpPct: pct, hasPct: hasPct})
	}
	if len(lows) == 0 {
		return nil
	}
	sort.SliceStable(lows, func(i, j int) bool { return lows[i].sec < lows[j].sec })

	deaths := tl.TargetDeathSecs()
	diedBetween := func(from, to float64) bool {
		i := sort.SearchFloat64s(deaths, from)
		return i < len(deaths) && deaths[i] <= to
	}

	var targetKills []KillRecord
	for _, k := range tl.Kills {
		if k.Attacker == targetNPC {
			targetKills = append(targetKills, k)
		}
	}
	if len(targetKills) == 0 {
		return nil
	}
	sort.SliceStable(targetKills, func(i, j int) bool { return targetKills[i].Sec < targetKills[j].Sec })

	type clutchCluster struct {
		startSec  float64
		endSec    float64
		kills     int
		survived  bool
		minHP     int
		minHPPct  float64
		hasPct    bool
		lowDetail string
	}
	var clusters []clutchCluster

	for _, k := range targetKills {
		lo := k.Sec - ClutchKillWindow
		startIdx := sort.Search(len(lows), func(i int) bool { return lows[i].sec >= lo })
		matched := false
		var firstLow lowPoint
		minHP := math.MaxInt
		minHPPct := 1.0
		hasPct := false

		for i := startIdx; i < len(lows) && lows[i].sec <= k.Sec; i++ {
			if diedBetween(lows[i].sec, k.Sec) {
				continue
			}
			if !matched {
				firstLow = lows[i]
				matched = true
			}
			if lows[i].hp < minHP {
				minHP = lows[i].hp
			}
			if lows[i].hasPct {
				hasPct = true
				if lows[i].hpPct < minHPPct {
					minHPPct = lows[i].hpPct
				}
			}
		}
		if !matched {
			continue
		}
		if !hasEnemyHeroDamageInRange(tl, targetNPC, firstLow.sec-8.0, k.Sec) {
			continue
		}

		survived := tl.SurvivedAfter(targetNPC, k.Sec, clutchSurviveWindow)
		detail := fmt.Sprintf("hp_%d", minHP)
		if hasPct {
			detail = fmt.Sprintf("hp_%d%%", int(math.Round(minHPPct*100)))
		}

		if n := len(clusters); n > 0 && firstLow.sec <= clusters[n-1].endSec+clutchMergeGap {
			prev := &clusters[n-1]
			if firstLow.sec < prev.startSec {
				prev.startSec = firstLow.sec
			}
			if k.Sec > prev.endSec {
				prev.endSec = k.Sec
			}
			prev.kills++
			prev.survived = prev.survived || survived
			if minHP < prev.minHP {
				prev.minHP = minHP
			}
			if hasPct && (!prev.hasPct || minHPPct < prev.minHPPct) {
				prev.hasPct = true
				prev.minHPPct = minHPPct
				prev.lowDetail = detail
			}
			continue
		}
		clusters = append(clusters, clutchCluster{
			startSec:  firstLow.sec,
			endSec:    k.Sec,
			kills:     1,
			survived:  survived,
			minHP:     minHP,
			minHPPct:  minHPPct,
			hasPct:    hasPct,
			lowDetail: detail,
		})
	}

	if len(clusters) == 0 {
		return nil
	}
	out := make([]Moment, 0, len(clusters))
	for _, c := range clusters {
		score := meta.BaseScore
		tags := []string{"clutch", TypeClutchKill}
		if c.survived {
			tags = append(tags, "clutch_survived")
			if c.hasPct && c.minHPPct <= 0.08 {
				score += 5
			}
		} else {
			score = clutchTradeScore
			tags = append(tags, "clutch_trade")
		}
		out = append(out, Moment{
			Type:           TypeClutchKill,
			StartSec:       c.startSec,
			EndSec:         c.endSec,
			Score:          score,
			Priority:       meta.Priority,
			Category:       meta.Category,
			PreExpandSec:   meta.PreExpandSec,
			PostExpandSec:  meta.PostExpandSec,
			MaxDurationSec: meta.MaxDurationSec,
			TargetKills:    c.kills,
			Tags:           tags,
			KeyEvents: []KeyEvent{
				{
					Sec:    round2(c.startSec),
					Type:   "low_hp",
					Role:   KeyEventRoleSetup,
					Weight: 3.0,
					Detail: c.lowDetail,
				},
			},
			Reasons: []string{fmt.Sprintf("clutch_kill (%s, survived=%v, kills=%d)", c.lowDetail, c.survived, c.kills)},
		})
	}
	return out
}

// BuybackTurnaroundDetector 识别买活反杀：
// 复用 BuybackTurnaroundEvents 窗口逻辑，并额外校验买活后主角有主动伤害或施法（防止死前残留 DoT/召唤物误判）。
type BuybackTurnaroundDetector struct{}

func (BuybackTurnaroundDetector) ID() string { return TypeBuybackTurnaround }

func (BuybackTurnaroundDetector) Meta() SceneMeta {
	m, _ := LookupScene(TypeBuybackTurnaround)
	return m
}

func (BuybackTurnaroundDetector) Detect(tl *MatchTimeline) []Moment {
	if tl == nil || tl.Target == nil {
		return nil
	}
	meta := BuybackTurnaroundDetector{}.Meta()
	targetIdx := tl.TargetIdx()
	targetNPC := tl.TargetNPC()

	var bbSecs []float64
	for _, bb := range tl.Buybacks {
		if bb.PlayerIdx == targetIdx || (bb.HeroNPC != "" && bb.HeroNPC == targetNPC) {
			bbSecs = append(bbSecs, bb.Sec)
		}
	}
	bbs := dedupSortedSecs(bbSecs, 2.0)
	events := BuybackTurnaroundEvents(bbs, tl.TargetRealDeathSecs(), tl.EnemyDeaths)
	if len(events) == 0 {
		return nil
	}

	hasCombatTelemetry := len(tl.Damages) > 0 || len(tl.Casts) > 0
	var out []Moment
	for _, ev := range events {
		// 找到触发该反杀的买活时刻。
		bbSec := ev.StartSec
		for i := len(bbs) - 1; i >= 0; i-- {
			if bbs[i] <= ev.StartSec+0.05 && ev.EndSec-bbs[i] <= BuybackTurnaroundWindow+0.05 {
				bbSec = bbs[i]
				break
			}
		}

		// 若时间线含伤害/施法日志，必须验证主角在买活之后有主动伤害或施法（排除死前残留 DoT/召唤物误判）。
		if hasCombatTelemetry {
			active := false
			for _, d := range tl.DamagesBy(targetNPC, bbSec+0.01, ev.EndSec+0.1) {
				if d.Target != targetNPC {
					active = true
					break
				}
			}
			if !active {
				if len(tl.CastsBy(targetNPC, bbSec+0.01, ev.EndSec+0.1)) > 0 {
					active = true
				}
			}
			if !active {
				continue
			}
		}

		var kes []KeyEvent
		if bbSec >= ev.StartSec-0.5 {
			kes = append(kes, KeyEvent{
				Sec:    round2(bbSec),
				Type:   "buyback",
				Role:   KeyEventRoleSetup,
				Weight: 3.0,
			})
		}
		out = append(out, Moment{
			Type:           TypeBuybackTurnaround,
			StartSec:       ev.StartSec,
			EndSec:         ev.EndSec,
			Score:          meta.BaseScore,
			Priority:       meta.Priority,
			Category:       meta.Category,
			PreExpandSec:   meta.PreExpandSec,
			PostExpandSec:  meta.PostExpandSec,
			MaxDurationSec: meta.MaxDurationSec,
			TargetKills:    ev.TargetKills,
			Tags:           []string{"clutch", TypeBuybackTurnaround},
			KeyEvents:      kes,
			Reasons:        []string{fmt.Sprintf("buyback_turnaround (kills=%d)", ev.TargetKills)},
		})
	}
	return out
}

// BuybackTurnaroundEvents 检测买活反杀。
func BuybackTurnaroundEvents(buybackSecs, targetDeathSecs []float64, enemyDeaths []CombatDeath) []Event {
	const buybackDedupTol = 2.0

	bbs := dedupSortedSecs(buybackSecs, buybackDedupTol)
	if len(bbs) == 0 || len(enemyDeaths) == 0 {
		return nil
	}

	tDeaths := make([]float64, len(targetDeathSecs))
	copy(tDeaths, targetDeathSecs)
	sort.Float64s(tDeaths)

	eDeaths := make([]CombatDeath, len(enemyDeaths))
	copy(eDeaths, enemyDeaths)
	sort.SliceStable(eDeaths, func(i, j int) bool { return eDeaths[i].Sec < eDeaths[j].Sec })

	var events []Event
	for _, bbSec := range bbs {
		windowEnd := bbSec + BuybackTurnaroundWindow
		hasNextDeath := false
		nextDeath := 0.0
		di := sort.Search(len(tDeaths), func(i int) bool { return tDeaths[i] > bbSec })
		if di < len(tDeaths) {
			hasNextDeath = true
			nextDeath = tDeaths[di]
		}

		kills := 0
		participations := 0
		firstAction := 0.0
		lastAction := 0.0
		for _, ed := range eDeaths {
			if ed.Sec < bbSec {
				continue
			}
			if ed.Sec > windowEnd {
				break
			}
			if hasNextDeath && ed.Sec >= nextDeath {
				break
			}
			if !ed.TargetParticipated && !ed.TargetKilled {
				continue
			}
			if participations == 0 {
				firstAction = ed.Sec
			}
			lastAction = ed.Sec
			participations++
			if ed.TargetKilled {
				kills++
			}
		}

		if kills < 1 && participations < 2 {
			continue
		}
		startSec := firstAction
		if firstAction-bbSec <= BuybackAnchorMaxGap {
			startSec = bbSec
		}
		events = append(events, Event{
			Type:        TypeBuybackTurnaround,
			StartSec:    startSec,
			EndSec:      lastAction,
			TargetKills: kills,
		})
	}
	sort.SliceStable(events, func(i, j int) bool { return events[i].StartSec < events[j].StartSec })
	return events
}

func isSaveAbilityOrModifier(name string) bool {
	return catalog.Default().IsSaveAbilityOrModifier(name)
}

// ClutchSaveDetector 识别极限救人：
// 融合引擎原生 HERO_SAVED / IsHealSave 与基于战斗日志推导的残血队友治疗/护盾/保护救人（队友随后存活 >=5s）。
type ClutchSaveDetector struct{}

func (ClutchSaveDetector) ID() string { return TypeClutchSave }

func (ClutchSaveDetector) Meta() SceneMeta {
	m, _ := LookupScene(TypeClutchSave)
	return m
}

func (ClutchSaveDetector) Detect(tl *MatchTimeline) []Moment {
	const saveDedupGap = 8.0

	if tl == nil || tl.Target == nil {
		return nil
	}
	meta := ClutchSaveDetector{}.Meta()
	targetNPC := tl.TargetNPC()

	type saveCand struct {
		lowSec  float64
		saveSec float64
		ally    string
		ability string
	}
	var cands []saveCand

	// 1. 引擎原生 HERO_SAVED。
	for _, hs := range tl.HeroSaves {
		if hs.Saver != targetNPC || hs.Target == "" || hs.Target == targetNPC || !tl.IsAlly(hs.Target) {
			continue
		}
		if !tl.SurvivedAfter(hs.Target, hs.Sec, clutchSaveSurviveWindow) {
			continue
		}
		cands = append(cands, saveCand{lowSec: hs.Sec, saveSec: hs.Sec, ally: hs.Target, ability: hs.Ability})
	}

	// 辅助：查找队友在 [saveSec-3.0, saveSec] 内是否因敌方英雄伤害进入残血状态。
	findCriticalAllyDamage := func(ally string, saveSec float64) (float64, bool) {
		dmgs := tl.DamagesTo(ally, saveSec-3.0, saveSec+0.05)
		if len(dmgs) == 0 {
			return 0, false
		}
		enemyHit := false
		lowFound := false
		lowSec := saveSec
		for _, d := range dmgs {
			if d.AttackerIsHero && d.Attacker != ally && tl.IsEnemy(d.Attacker) {
				enemyHit = true
			}
			maxHP := d.MaxHP
			if maxHP <= 0 {
				if mh, ok := tl.HeroMaxHPAt(ally, d.Sec); ok {
					maxHP = mh
				}
			}
			if ok, _, _ := isLowHPState(d.RemainingHP, maxHP, d.HPPct); ok {
				if !lowFound {
					lowSec = d.Sec
					lowFound = true
				}
			}
		}
		return lowSec, enemyHit && lowFound
	}

	// 2. 治疗救人（原生 IsHealSave 或残血受敌火 + 大额治疗 + 随后存活 >=5s）。
	for _, h := range tl.Heals {
		if h.Attacker != targetNPC || h.Target == "" || h.Target == targetNPC || !tl.IsAlly(h.Target) {
			continue
		}
		if !tl.SurvivedAfter(h.Target, h.Sec, clutchSaveSurviveWindow) {
			continue
		}
		if h.IsHealSave {
			lowSec, ok := findCriticalAllyDamage(h.Target, h.Sec)
			if !ok {
				lowSec = h.Sec
			}
			cands = append(cands, saveCand{lowSec: lowSec, saveSec: h.Sec, ally: h.Target, ability: h.Inflictor})
			continue
		}
		maxHP, _ := tl.HeroMaxHPAt(h.Target, h.Sec)
		bigHeal := h.Value >= 120 || (maxHP > 0 && float64(h.Value) >= 0.10*float64(maxHP))
		if !bigHeal {
			continue
		}
		if lowSec, ok := findCriticalAllyDamage(h.Target, h.Sec); ok {
			cands = append(cands, saveCand{lowSec: lowSec, saveSec: h.Sec, ally: h.Target, ability: h.Inflictor})
		}
	}

	// 3. 救人技能/物品/状态（Modifier 或定向 Cast）。
	for _, mod := range tl.Modifiers {
		if mod.Caster != targetNPC || mod.Target == "" || mod.Target == targetNPC || !tl.IsAlly(mod.Target) {
			continue
		}
		if !isSaveAbilityOrModifier(mod.Modifier) && !isSaveAbilityOrModifier(mod.Ability) {
			continue
		}
		if !tl.SurvivedAfter(mod.Target, mod.Sec, clutchSaveSurviveWindow) {
			continue
		}
		if lowSec, ok := findCriticalAllyDamage(mod.Target, mod.Sec); ok {
			ab := mod.Ability
			if ab == "" {
				ab = mod.Modifier
			}
			cands = append(cands, saveCand{lowSec: lowSec, saveSec: mod.Sec, ally: mod.Target, ability: ab})
		}
	}
	for _, c := range tl.Casts {
		if c.Caster != targetNPC || c.Target == "" || c.Target == targetNPC || !tl.IsAlly(c.Target) {
			continue
		}
		if !isSaveAbilityOrModifier(c.Ability) {
			continue
		}
		if !tl.SurvivedAfter(c.Target, c.Sec, clutchSaveSurviveWindow) {
			continue
		}
		if lowSec, ok := findCriticalAllyDamage(c.Target, c.Sec); ok {
			cands = append(cands, saveCand{lowSec: lowSec, saveSec: c.Sec, ally: c.Target, ability: c.Ability})
		}
	}

	if len(cands) == 0 {
		return nil
	}
	sort.SliceStable(cands, func(i, j int) bool { return cands[i].saveSec < cands[j].saveSec })

	var deduped []saveCand
	for _, c := range cands {
		dup := false
		for _, prev := range deduped {
			if prev.ally == c.ally && math.Abs(prev.saveSec-c.saveSec) <= saveDedupGap {
				dup = true
				break
			}
		}
		if !dup {
			deduped = append(deduped, c)
		}
	}

	out := make([]Moment, 0, len(deduped))
	for _, c := range deduped {
		startSec := c.lowSec
		if startSec > c.saveSec {
			startSec = c.saveSec
		}
		slot := tl.SlotOfNPC(c.ally)
		kes := []KeyEvent{
			{
				Sec:        round2(c.saveSec),
				Type:       "save",
				Target:     c.ally,
				Role:       KeyEventRoleClimax,
				Weight:     7.0,
				Detail:     c.ability,
				TargetSlot: slot,
			},
		}
		if c.saveSec-startSec >= 0.2 {
			kes = append([]KeyEvent{{
				Sec:        round2(startSec),
				Type:       "ally_low_hp",
				Target:     c.ally,
				Role:       KeyEventRoleSetup,
				Weight:     3.0,
				TargetSlot: slot,
			}}, kes...)
		}
		out = append(out, Moment{
			Type:           TypeClutchSave,
			StartSec:       startSec,
			EndSec:         c.saveSec,
			Score:          meta.BaseScore,
			Priority:       meta.Priority,
			Category:       meta.Category,
			PreExpandSec:   meta.PreExpandSec,
			PostExpandSec:  meta.PostExpandSec,
			MaxDurationSec: meta.MaxDurationSec,
			Tags:           []string{"clutch_save", "support_play"},
			KeyEvents:      kes,
			Reasons:        []string{fmt.Sprintf("clutch_save (%s -> %s)", c.ability, c.ally)},
		})
	}
	return out
}

func isChanneledUltimateAbility(name string) bool {
	return catalog.Default().IsChanneledUltimate(name)
}

func isTeleportAbility(name string) bool {
	return catalog.Default().IsTeleportAbility(name)
}

// ClutchInterruptDetector 识别极限断大与断 TP 击杀：
//   - 打断敌方持续施法大招（黑洞、极寒领域、死亡守卫、魔爪、地震、冲击波等）直接产出高光（BaseScore=58）；
//   - 打断敌方 TP（回城卷轴/飞鞋/先知/TK 传送）且在 6 秒内击杀该敌人同样产出高光。
type ClutchInterruptDetector struct{}

func (ClutchInterruptDetector) ID() string { return TypeClutchInterrupt }

func (ClutchInterruptDetector) Meta() SceneMeta {
	m, _ := LookupScene(TypeClutchInterrupt)
	return m
}

func (ClutchInterruptDetector) Detect(tl *MatchTimeline) []Moment {
	const (
		interruptDedupGap  = 6.0
		tpKillFollowWindow = 6.0
	)

	if tl == nil || tl.Target == nil || len(tl.Interrupts) == 0 {
		return nil
	}
	meta := ClutchInterruptDetector{}.Meta()
	targetNPC := tl.TargetNPC()

	type interruptCand struct {
		sec         float64
		endSec      float64
		enemy       string
		ability     string
		isTP        bool
		killed      bool
		targetKills int
		score       int
		tags        []string
	}
	var cands []interruptCand

	for _, ir := range tl.Interrupts {
		if ir.Interrupter != targetNPC || ir.Target == "" || ir.Target == targetNPC {
			continue
		}
		if len(tl.Players) > 0 && !tl.IsEnemy(ir.Target) {
			continue
		}

		// 解析被打断的技能名：优先取 InterruptRecord.Ability；若为空或非持续施法技能，则回查受害者前 5s 施法记录。
		ab := strings.TrimSpace(ir.Ability)
		isUlt := isChanneledUltimateAbility(ab)
		isTP := isTeleportAbility(ab)
		if !isUlt && !isTP {
			recent := tl.CastsBy(ir.Target, ir.Sec-5.0, ir.Sec+0.05)
			for i := len(recent) - 1; i >= 0; i-- {
				if isChanneledUltimateAbility(recent[i].Ability) {
					ab = recent[i].Ability
					isUlt = true
					break
				}
				if isTeleportAbility(recent[i].Ability) {
					ab = recent[i].Ability
					isTP = true
					break
				}
			}
		}
		if !isUlt && !isTP {
			continue
		}

		// 检查被打断的敌人在 6s 内是否阵亡（主角击杀或参与）。
		killSec := 0.0
		killed := false
		targetKills := 0
		for _, k := range tl.Kills {
			if k.Target != ir.Target || k.Sec < ir.Sec-0.05 || k.Sec > ir.Sec+tpKillFollowWindow {
				continue
			}
			killed = true
			killSec = k.Sec
			if k.Attacker == targetNPC {
				targetKills++
			}
			break
		}
		if !killed {
			for _, d := range tl.Deaths {
				if d.WillReincarnate || d.Victim != ir.Target || d.Sec < ir.Sec-0.05 || d.Sec > ir.Sec+tpKillFollowWindow {
					continue
				}
				killed = true
				killSec = d.Sec
				if d.TargetKilled || d.Attacker == targetNPC {
					targetKills++
				}
				break
			}
		}
		if !killed {
			for _, ed := range tl.EnemyDeaths {
				if ed.Victim != ir.Target || ed.Sec < ir.Sec-0.05 || ed.Sec > ir.Sec+tpKillFollowWindow {
					continue
				}
				killed = true
				killSec = ed.Sec
				if ed.TargetKilled {
					targetKills++
				}
				break
			}
		}

		if isTP && !killed {
			continue
		}

		endSec := ir.Sec
		if killed && killSec > endSec {
			endSec = killSec
		}
		score := meta.BaseScore
		tags := []string{TypeClutchInterrupt}
		if isUlt {
			tags = append(tags, "ult_interrupt")
			if killed {
				score += 4
			}
		} else {
			tags = append(tags, "tp_interrupt")
			if targetKills > 0 {
				score += 2
			}
		}

		cands = append(cands, interruptCand{
			sec:         ir.Sec,
			endSec:      endSec,
			enemy:       ir.Target,
			ability:     ab,
			isTP:        isTP && !isUlt,
			killed:      killed,
			targetKills: targetKills,
			score:       score,
			tags:        tags,
		})
	}

	if len(cands) == 0 {
		return nil
	}
	sort.SliceStable(cands, func(i, j int) bool { return cands[i].sec < cands[j].sec })

	var deduped []interruptCand
	for _, c := range cands {
		dup := false
		for _, prev := range deduped {
			if prev.enemy == c.enemy && math.Abs(prev.sec-c.sec) <= interruptDedupGap {
				dup = true
				break
			}
		}
		if !dup {
			deduped = append(deduped, c)
		}
	}

	out := make([]Moment, 0, len(deduped))
	for _, c := range deduped {
		slot := tl.SlotOfNPC(c.enemy)
		kes := []KeyEvent{
			{
				Sec:        round2(c.sec),
				Type:       "interrupt",
				Target:     c.enemy,
				Role:       KeyEventRoleClimax,
				Weight:     7.0,
				Detail:     c.ability,
				TargetSlot: slot,
			},
		}
		out = append(out, Moment{
			Type:           TypeClutchInterrupt,
			StartSec:       c.sec,
			EndSec:         c.endSec,
			Score:          c.score,
			Priority:       meta.Priority,
			Category:       meta.Category,
			PreExpandSec:   meta.PreExpandSec,
			PostExpandSec:  meta.PostExpandSec,
			MaxDurationSec: meta.MaxDurationSec,
			TargetKills:    c.targetKills,
			Tags:           c.tags,
			KeyEvents:      kes,
			Reasons:        []string{fmt.Sprintf("clutch_interrupt (%s -> %s, killed=%v)", c.ability, c.enemy, c.killed)},
		})
	}
	return out
}

// TPCountergankDetector 识别千里支援反打：
// 主角传送落地后 10 秒内完成 >=1 次直接击杀，或救下队友且同时伴随敌方阵亡。
type TPCountergankDetector struct{}

func (TPCountergankDetector) ID() string { return TypeTPCountergank }

func (TPCountergankDetector) Meta() SceneMeta {
	m, _ := LookupScene(TypeTPCountergank)
	return m
}

func (TPCountergankDetector) Detect(tl *MatchTimeline) []Moment {
	const (
		tpWindowSec = 10.0
		tpDedupGap  = 10.0
	)

	if tl == nil || tl.Target == nil || len(tl.Teleports) == 0 {
		return nil
	}
	meta := TPCountergankDetector{}.Meta()
	targetNPC := tl.TargetNPC()

	var out []Moment
	lastAcceptedTP := -1e9
	for _, tp := range tl.Teleports {
		if tp.Hero != targetNPC {
			continue
		}
		if tp.Sec-lastAcceptedTP <= tpDedupGap {
			continue
		}
		winEnd := tp.Sec + tpWindowSec

		// 1. 统计落地后 10s 内主角直接击杀。
		kills := 0
		latestAction := tp.Sec
		for _, k := range tl.Kills {
			if k.Attacker == targetNPC && k.Sec >= tp.Sec-0.05 && k.Sec <= winEnd {
				kills++
				if k.Sec > latestAction {
					latestAction = k.Sec
				}
			}
		}

		// 2. 检测落地后 10s 内是否救下队友（原生 HeroSaves / IsHealSave / 救人技能/Modifier）。
		savedAlly := ""
		saveSec := 0.0
		saveAbility := ""
		for _, hs := range tl.HeroSaves {
			if hs.Saver == targetNPC && hs.Target != "" && hs.Target != targetNPC && tl.IsAlly(hs.Target) &&
				hs.Sec >= tp.Sec-0.05 && hs.Sec <= winEnd && tl.SurvivedAfter(hs.Target, hs.Sec, clutchSaveSurviveWindow) {
				savedAlly = hs.Target
				saveSec = hs.Sec
				saveAbility = hs.Ability
				break
			}
		}
		if savedAlly == "" {
			for _, h := range tl.Heals {
				if h.Attacker == targetNPC && h.Target != "" && h.Target != targetNPC && tl.IsAlly(h.Target) &&
					h.IsHealSave && h.Sec >= tp.Sec-0.05 && h.Sec <= winEnd && tl.SurvivedAfter(h.Target, h.Sec, clutchSaveSurviveWindow) {
					savedAlly = h.Target
					saveSec = h.Sec
					saveAbility = h.Inflictor
					break
				}
			}
		}
		if savedAlly == "" {
			for _, c := range tl.CastsBy(targetNPC, tp.Sec-0.05, winEnd) {
				if c.Target != "" && c.Target != targetNPC && tl.IsAlly(c.Target) &&
					isSaveAbilityOrModifier(c.Ability) && tl.SurvivedAfter(c.Target, c.Sec, clutchSaveSurviveWindow) {
					savedAlly = c.Target
					saveSec = c.Sec
					saveAbility = c.Ability
					break
				}
			}
		}

		// 3. 检测落地后 10s 内是否有敌方阵亡（含队友反杀）。
		enemyDied := kills > 0
		if !enemyDied {
			for _, ed := range tl.EnemyDeaths {
				if ed.Sec >= tp.Sec-0.05 && ed.Sec <= winEnd {
					enemyDied = true
					if ed.Sec > latestAction {
						latestAction = ed.Sec
					}
				}
			}
		}
		if !enemyDied {
			for _, d := range tl.Deaths {
				if !d.WillReincarnate && tl.IsEnemy(d.Victim) && d.Sec >= tp.Sec-0.05 && d.Sec <= winEnd {
					enemyDied = true
					if d.Sec > latestAction {
						latestAction = d.Sec
					}
				}
			}
		}

		if kills == 0 && !(savedAlly != "" && enemyDied) {
			continue
		}
		if saveSec > latestAction {
			latestAction = saveSec
		}

		score := meta.BaseScore
		tags := []string{TypeTPCountergank}
		if kills >= 2 {
			score += 4
		}
		if savedAlly != "" {
			score += 3
			tags = append(tags, "tp_save")
		}

		kes := []KeyEvent{
			{
				Sec:    round2(tp.Sec),
				Type:   "tp_arrival",
				Role:   KeyEventRoleSetup,
				Weight: 4.0,
				Detail: "item_tpscroll",
			},
		}
		if savedAlly != "" {
			kes = append(kes, KeyEvent{
				Sec:        round2(saveSec),
				Type:       "save",
				Target:     savedAlly,
				Role:       KeyEventRoleClimax,
				Weight:     6.0,
				Detail:     saveAbility,
				TargetSlot: tl.SlotOfNPC(savedAlly),
			})
		}

		out = append(out, Moment{
			Type:           TypeTPCountergank,
			StartSec:       tp.Sec,
			EndSec:         latestAction,
			Score:          score,
			Priority:       meta.Priority,
			Category:       meta.Category,
			PreExpandSec:   meta.PreExpandSec,
			PostExpandSec:  meta.PostExpandSec,
			MaxDurationSec: meta.MaxDurationSec,
			TargetKills:    kills,
			Tags:           tags,
			KeyEvents:      kes,
			Reasons:        []string{fmt.Sprintf("tp_countergank (kills=%d, saved=%s)", kills, savedAlly)},
		})
		lastAcceptedTP = tp.Sec
	}
	return out
}

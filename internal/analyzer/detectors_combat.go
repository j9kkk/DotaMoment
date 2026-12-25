package analyzer

import (
	"fmt"
	"math"
	"sort"
)

// SkirmishWindow 连续收割判定窗口（秒）：覆盖略超出 Dota 原生 18s 连杀窗的高节奏连续击杀。
const SkirmishWindow = 26.0

// MultikillDetector 识别目标玩家的三杀/四杀/五杀暴走连杀链。
// 融合 Dota 引擎 MULTIKILL 记录与真实英雄击杀链，保留召唤物/守卫补刀计入与真实首杀起点。
type MultikillDetector struct{}

func (MultikillDetector) ID() string { return "multikill" }

func (MultikillDetector) Meta() SceneMeta {
	m, _ := LookupScene(TypeTripleKill)
	return m
}

func (MultikillDetector) Detect(tl *MatchTimeline) []Moment {
	if tl == nil || tl.Target == nil {
		return nil
	}
	chains := resolveTargetMultikillChains(tl)
	var out []Moment
	for _, c := range chains {
		typ := TypeForKillCount(c.count)
		if typ == "" {
			continue
		}
		meta, _ := LookupScene(typ)
		out = append(out, Moment{
			Type:           typ,
			StartSec:       c.startSec,
			EndSec:         c.endSec,
			Score:          meta.BaseScore,
			Priority:       meta.Priority,
			Category:       meta.Category,
			PreExpandSec:   meta.PreExpandSec,
			PostExpandSec:  meta.PostExpandSec,
			MaxDurationSec: meta.MaxDurationSec,
			TargetKills:    c.count,
			Tags:           []string{"multikill", typ},
			Reasons:        []string{fmt.Sprintf("%s (%d kills)", typ, c.count)},
		})
	}
	return out
}

// DoubleKillDetector 识别目标玩家的双杀连杀链（仅 Count == 2）。
type DoubleKillDetector struct{}

func (DoubleKillDetector) ID() string { return TypeDoubleKill }

func (DoubleKillDetector) Meta() SceneMeta {
	m, _ := LookupScene(TypeDoubleKill)
	return m
}

func (DoubleKillDetector) Detect(tl *MatchTimeline) []Moment {
	if tl == nil || tl.Target == nil {
		return nil
	}
	meta := DoubleKillDetector{}.Meta()
	chains := resolveTargetMultikillChains(tl)
	var out []Moment
	for _, c := range chains {
		if c.count != 2 {
			continue
		}
		out = append(out, Moment{
			Type:           TypeDoubleKill,
			StartSec:       c.startSec,
			EndSec:         c.endSec,
			Score:          meta.BaseScore,
			Priority:       meta.Priority,
			Category:       meta.Category,
			PreExpandSec:   meta.PreExpandSec,
			PostExpandSec:  meta.PostExpandSec,
			MaxDurationSec: meta.MaxDurationSec,
			TargetKills:    2,
			Tags:           []string{"multikill", TypeDoubleKill},
			Reasons:        []string{"double_kill"},
		})
	}
	return out
}

type resolvedKillChain struct {
	startSec float64
	endSec   float64
	count    int
}

// resolveTargetMultikillChains 融合引擎 Multikills 与真实英雄击杀链，返回所有 >=2 杀链的完整区间与人数。
func resolveTargetMultikillChains(tl *MatchTimeline) []resolvedKillChain {
	const chainTol = 1.0

	targetNPC := tl.TargetNPC()
	killSecs := tl.TargetKillSecs()
	deathSecs := tl.TargetDeathSecs()

	killChains := KillChains(killSecs, deathSecs)
	engineChains := timelineEngineMultikillChains(tl.Multikills, targetNPC)
	matched := make([]bool, len(killChains))

	out := make([]resolvedKillChain, 0, len(engineChains)+len(killChains))
	for _, ec := range engineChains {
		count := ec.Count
		start, end := ec.FirstSec, ec.LastSec

		best := -1
		for i, kc := range killChains {
			if matched[i] {
				continue
			}
			if kc.StartSec-chainTol > ec.FirstSec || kc.EndSec+chainTol < ec.FirstSec {
				continue
			}
			if best < 0 || kc.Count > killChains[best].Count {
				best = i
			}
		}
		if best >= 0 {
			matched[best] = true
			start = killChains[best].StartSec
			if killChains[best].EndSec > end {
				end = killChains[best].EndSec
			}
			if killChains[best].Count > count {
				count = killChains[best].Count
			}
		} else if count > 2 && end > start {
			start -= (end - start) / float64(count-2)
		}
		out = append(out, resolvedKillChain{startSec: start, endSec: end, count: count})
	}

	for i, kc := range killChains {
		if matched[i] || kc.Count < 2 {
			continue
		}
		out = append(out, resolvedKillChain{startSec: kc.StartSec, endSec: kc.EndSec, count: kc.Count})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].startSec < out[j].startSec })
	return out
}

func timelineEngineMultikillChains(records []MultikillRecord, targetNPC string) []multiChain {
	type rec struct {
		sec   float64
		count int
	}
	var recs []rec
	for _, mk := range records {
		if mk.Attacker != targetNPC {
			continue
		}
		recs = append(recs, rec{sec: mk.Sec, count: mk.Count})
	}
	sort.SliceStable(recs, func(i, j int) bool { return recs[i].sec < recs[j].sec })

	var out []multiChain
	var cur *multiChain
	prevSec, prevCount := 0.0, 0
	for _, r := range recs {
		if cur != nil && r.count == prevCount+1 && r.sec-prevSec <= KillWindow {
			cur.LastSec = r.sec
			cur.Count = r.count
		} else {
			if cur != nil {
				out = append(out, *cur)
			}
			cur = &multiChain{FirstSec: r.sec, LastSec: r.sec, Count: r.count}
		}
		prevSec, prevCount = r.sec, r.count
	}
	if cur != nil {
		out = append(out, *cur)
	}
	return out
}

// TeamfightDetector 识别高能团战（含主角击杀为主高光，纯助攻为兜底）。
type TeamfightDetector struct{}

func (TeamfightDetector) ID() string { return TypeTeamfight }

func (TeamfightDetector) Meta() SceneMeta {
	m, _ := LookupScene(TypeTeamfight)
	return m
}

func (TeamfightDetector) Detect(tl *MatchTimeline) []Moment {
	if tl == nil || tl.Target == nil {
		return nil
	}
	meta := TeamfightDetector{}.Meta()
	events := TeamfightEvents(tl.EnemyDeaths)
	if len(events) == 0 {
		return nil
	}
	out := make([]Moment, 0, len(events))
	for _, ev := range events {
		cat := CategoryPrimary
		score := meta.BaseScore
		tags := []string{"teamfight"}
		if ev.AssistOnly {
			cat = CategoryFallback
			score = AssistTeamfightScore
			tags = append(tags, "assist_only")
		}
		out = append(out, Moment{
			Type:           TypeTeamfight,
			StartSec:       ev.StartSec,
			EndSec:         ev.EndSec,
			Score:          score,
			Priority:       meta.Priority,
			Category:       cat,
			PreExpandSec:   meta.PreExpandSec,
			PostExpandSec:  meta.PostExpandSec,
			MaxDurationSec: meta.MaxDurationSec,
			TargetKills:    ev.TargetKills,
			AssistOnly:     ev.AssistOnly,
			Tags:           tags,
			Reasons:        []string{fmt.Sprintf("teamfight (target_kills=%d)", ev.TargetKills)},
		})
	}
	return out
}

// GodlikeDetector 识别主角 9 连杀超神或终结敌方 >=9 连杀。
type GodlikeDetector struct{}

func (GodlikeDetector) ID() string { return TypeGodlike }

func (GodlikeDetector) Meta() SceneMeta {
	m, _ := LookupScene(TypeGodlike)
	return m
}

func (GodlikeDetector) Detect(tl *MatchTimeline) []Moment {
	if tl == nil || tl.Target == nil {
		return nil
	}
	meta := GodlikeDetector{}.Meta()
	targetNPC := tl.TargetNPC()

	var engineStreaks, shutdowns []KillstreakRecord
	for _, rec := range tl.Killstreaks {
		if rec.Attacker == targetNPC {
			engineStreaks = append(engineStreaks, KillstreakRecord{Sec: rec.Sec, Streak: rec.Streak})
		}
	}
	for _, rec := range tl.EndKillstreaks {
		if rec.Attacker == targetNPC {
			shutdowns = append(shutdowns, KillstreakRecord{Sec: rec.Sec, Streak: rec.Streak})
		}
	}

	events := GodlikeEvents(tl.TargetKillSecs(), tl.TargetRealDeathSecs(), engineStreaks, shutdowns)
	if len(events) == 0 {
		return nil
	}
	out := make([]Moment, 0, len(events))
	for _, ev := range events {
		out = append(out, Moment{
			Type:           TypeGodlike,
			StartSec:       ev.StartSec,
			EndSec:         ev.EndSec,
			Score:          meta.BaseScore,
			Priority:       meta.Priority,
			Category:       meta.Category,
			PreExpandSec:   meta.PreExpandSec,
			PostExpandSec:  meta.PostExpandSec,
			MaxDurationSec: meta.MaxDurationSec,
			TargetKills:    1,
			Tags:           []string{"godlike", "streak"},
			KeyEvents: []KeyEvent{
				{
					Sec:    round2(ev.StartSec),
					Type:   TypeGodlike,
					Role:   KeyEventRoleClimax,
					Weight: 7.0,
				},
			},
			Reasons: []string{"godlike streak or shutdown"},
		})
	}
	return out
}

// SkirmishDetector 识别 26 秒内未阵亡的连续收割（>=2 杀，且包含超出 18s 原生连杀窗的连续击杀）。
// 已完全满足 18s 原生连杀的链路留给 DoubleKillDetector / MultikillDetector，避免重复叠加协同加分。
type SkirmishDetector struct{}

func (SkirmishDetector) ID() string { return TypeSkirmish }

func (SkirmishDetector) Meta() SceneMeta {
	m, _ := LookupScene(TypeSkirmish)
	return m
}

func (SkirmishDetector) Detect(tl *MatchTimeline) []Moment {
	if tl == nil || tl.Target == nil {
		return nil
	}
	meta := SkirmishDetector{}.Meta()
	targetNPC := tl.TargetNPC()

	var kills []KillRecord
	for _, k := range tl.Kills {
		if k.Attacker == targetNPC {
			kills = append(kills, k)
		}
	}
	if len(kills) < 2 {
		return nil
	}
	sort.SliceStable(kills, func(i, j int) bool { return kills[i].Sec < kills[j].Sec })

	deaths := tl.TargetDeathSecs()
	diedBetween := func(from, to float64) bool {
		i := sort.SearchFloat64s(deaths, from)
		return i < len(deaths) && deaths[i] <= to
	}

	var out []Moment
	groupStart := 0
	emitGroup := func(grp []KillRecord) {
		if len(grp) < 2 {
			return
		}
		hasExtendedGap := false
		for i := 1; i < len(grp); i++ {
			if grp[i].Sec-grp[i-1].Sec > KillWindow {
				hasExtendedGap = true
				break
			}
		}
		if !hasExtendedGap {
			return
		}

		score := meta.BaseScore
		if extra := len(grp) - 2; extra > 0 {
			if extra > 2 {
				extra = 2
			}
			score += extra * 4
		}

		kes := make([]KeyEvent, 0, len(grp))
		for _, k := range grp {
			slot := k.TargetSlot
			if slot == nil {
				slot = tl.SlotOfNPC(k.Target)
			}
			kes = append(kes, KeyEvent{
				Sec:        round2(k.Sec),
				Type:       "kill",
				Target:     k.Target,
				Role:       KeyEventRoleClimax,
				Weight:     5.5,
				Detail:     k.Inflictor,
				TargetSlot: slot,
			})
		}

		span := grp[len(grp)-1].Sec - grp[0].Sec
		out = append(out, Moment{
			Type:           TypeSkirmish,
			StartSec:       grp[0].Sec,
			EndSec:         grp[len(grp)-1].Sec,
			Score:          score,
			Priority:       meta.Priority,
			Category:       meta.Category,
			PreExpandSec:   meta.PreExpandSec,
			PostExpandSec:  meta.PostExpandSec,
			MaxDurationSec: meta.MaxDurationSec,
			TargetKills:    len(grp),
			Tags:           []string{TypeSkirmish},
			KeyEvents:      kes,
			Reasons:        []string{fmt.Sprintf("skirmish (%d kills in %.1fs)", len(grp), span)},
		})
	}

	for i := 1; i < len(kills); i++ {
		if kills[i].Sec-kills[i-1].Sec > SkirmishWindow || diedBetween(kills[i-1].Sec, kills[i].Sec) {
			emitGroup(kills[groupStart:i])
			groupStart = i
		}
	}
	emitGroup(kills[groupStart:])
	return out
}

// SoloKillDetector 识别主角零散单杀，按一血/高占比输出/技能斩杀/远距/越级维度动态评分；
// 一血或高分单杀(>=48)晋升为主高光，其余留在兜底池按丰富度排序。
type SoloKillDetector struct{}

func (SoloKillDetector) ID() string { return TypeSoloKill }

func (SoloKillDetector) Meta() SceneMeta {
	m, _ := LookupScene(TypeSoloKill)
	return m
}

func (SoloKillDetector) Detect(tl *MatchTimeline) []Moment {
	if tl == nil || tl.Target == nil {
		return nil
	}
	meta := SoloKillDetector{}.Meta()
	targetNPC := tl.TargetNPC()
	events := SoloKillEvents(tl.TargetKillSecs(), tl.TargetDeathSecs())
	if len(events) == 0 {
		return nil
	}

	var targetKills []KillRecord
	for _, k := range tl.Kills {
		if k.Attacker == targetNPC {
			targetKills = append(targetKills, k)
		}
	}

	findKill := func(sec float64) (KillRecord, bool) {
		bestIdx := -1
		bestDiff := 0.25
		for i, k := range targetKills {
			if diff := math.Abs(k.Sec - sec); diff <= bestDiff {
				bestDiff = diff
				bestIdx = i
			}
		}
		if bestIdx < 0 {
			return KillRecord{}, false
		}
		return targetKills[bestIdx], true
	}

	out := make([]Moment, 0, len(events))
	for _, ev := range events {
		score := meta.BaseScore
		tags := []string{"solo_kill"}
		reasons := []string{"solo_kill"}
		isFirstBlood := false

		if k, ok := findKill(ev.StartSec); ok {
			// 1. First Blood: +10 + first_blood tag (promotes to Primary!)
			if isFirstBloodKill(tl, k, targetNPC) {
				isFirstBlood = true
				score += 10
				tags = append(tags, "first_blood")
				reasons = append(reasons, "first_blood")
			}

			// 2. High protagonist damage share (>=50% of victim MaxHP in [kill-6s, kill]): +5 + solo_damage
			dmgSum := 0
			maxHP := 0
			for _, d := range tl.DamagesBy(targetNPC, k.Sec-6.0, k.Sec+0.05) {
				if d.Target != k.Target || d.Value <= 0 {
					continue
				}
				dmgSum += d.Value
				if d.MaxHP > maxHP {
					maxHP = d.MaxHP
				}
			}
			if maxHP <= 0 {
				if mh, ok := tl.HeroMaxHPAt(k.Target, k.Sec); ok {
					maxHP = mh
				}
			}
			if maxHP > 0 && float64(dmgSum) >= 0.50*float64(maxHP) {
				score += 5
				tags = append(tags, "solo_damage")
				reasons = append(reasons, fmt.Sprintf("solo_damage(%.0f%%)", float64(dmgSum)*100/float64(maxHP)))
			}

			// 3. Ability/skill finish: +3
			if k.Inflictor != "" {
				score += 3
				reasons = append(reasons, fmt.Sprintf("ability(%s)", k.Inflictor))
			}

			// 4. Mid-range kill (1000 <= dist < 1800): +4 + mid_range
			dist := k.Distance
			if dist <= 0 {
				if d, ok := tl.DistanceBetween(k.Attacker, k.Target, k.Sec); ok {
					dist = d
				}
			}
			if dist >= 1000.0 && dist < 1800.0 {
				score += 4
				tags = append(tags, "mid_range")
				reasons = append(reasons, fmt.Sprintf("mid_range(d=%.0f)", dist))
			}

			// 5. Underleveled kill (TargetLevel - AttackerLevel >= 2): +6 + underleveled
			if k.TargetLevel > 0 && k.AttackerLevel > 0 && k.TargetLevel-k.AttackerLevel >= 2 {
				score += 6
				tags = append(tags, "underleveled")
				reasons = append(reasons, fmt.Sprintf("underleveled(-%d lvl)", k.TargetLevel-k.AttackerLevel))
			}
		}

		cat := CategoryFallback
		if isFirstBlood || score >= 48 {
			cat = CategoryPrimary
		}

		out = append(out, Moment{
			Type:           TypeSoloKill,
			StartSec:       ev.StartSec,
			EndSec:         ev.EndSec,
			Score:          score,
			Priority:       meta.Priority,
			Category:       cat,
			PreExpandSec:   meta.PreExpandSec,
			PostExpandSec:  meta.PostExpandSec,
			MaxDurationSec: meta.MaxDurationSec,
			TargetKills:    1,
			Tags:           dedupStrings(tags),
			Reasons:        dedupStrings(reasons),
		})
	}
	return out
}

func isFirstBloodKill(tl *MatchTimeline, k KillRecord, targetNPC string) bool {
	if tl == nil || tl.FirstBlood == nil || k.Attacker != targetNPC {
		return false
	}
	if math.Abs(tl.FirstBlood.Sec-k.Sec) > 1.5 {
		return false
	}
	if tl.FirstBlood.Attacker != "" && tl.FirstBlood.Attacker != targetNPC {
		return false
	}
	if tl.FirstBlood.Target != "" && k.Target != "" && tl.FirstBlood.Target != k.Target {
		return false
	}
	return true
}

// multiChain 是引擎自己判定的一条连杀链：FirstSec 是第 2 杀时刻，LastSec 是末杀时刻。
type multiChain struct {
	FirstSec float64
	LastSec  float64
	Count    int
}

// KillChains 用 Dota 原生 18 秒连杀窗口把击杀时刻切成连杀链（死亡重置链）。
func KillChains(killSecs []float64, deathSecs []float64) []Chain {
	return KillChainsWithWindow(killSecs, deathSecs, KillWindow)
}

// KillChainsWithWindow 按自定义窗口 windowSec（秒）将击杀时刻切成连杀链，死亡重置链。
func KillChainsWithWindow(killSecs []float64, deathSecs []float64, windowSec float64) []Chain {
	if len(killSecs) == 0 {
		return nil
	}
	if windowSec <= 0 {
		windowSec = KillWindow
	}
	times := make([]float64, len(killSecs))
	copy(times, killSecs)
	sort.Float64s(times)

	ds := make([]float64, len(deathSecs))
	copy(ds, deathSecs)
	sort.Float64s(ds)

	diedBetween := func(from, to float64) bool {
		i := sort.SearchFloat64s(ds, from)
		return i < len(ds) && ds[i] <= to
	}

	chains := make([]Chain, 0, len(times))
	cur := Chain{StartSec: times[0], EndSec: times[0], Count: 1}
	for _, t := range times[1:] {
		if t-cur.EndSec > windowSec || diedBetween(cur.EndSec, t) {
			chains = append(chains, cur)
			cur = Chain{StartSec: t, EndSec: t, Count: 1}
			continue
		}
		cur.EndSec = t
		cur.Count++
	}
	return append(chains, cur)
}

// TypeForKillCount 返回连杀人数对应的高光类型；不足三杀返回空串。
func TypeForKillCount(count int) string {
	switch {
	case count >= 5:
		return TypeRampage
	case count == 4:
		return TypeUltraKill
	case count == 3:
		return TypeTripleKill
	}
	return ""
}

// SoloKillEvents 从连杀链中提取主角零散单杀候选事件（仅 Count == 1）。
func SoloKillEvents(killSecs []float64, deathSecs []float64) []Event {
	chains := KillChains(killSecs, deathSecs)
	var events []Event
	for _, c := range chains {
		if c.Count != 1 {
			continue
		}
		events = append(events, Event{
			Type:        TypeSoloKill,
			StartSec:    c.StartSec,
			EndSec:      c.EndSec,
			TargetKills: 1,
		})
	}
	return events
}

// TeamfightEvents 检测团战高光：任意 18 秒窗口内敌方至少阵亡 3 名英雄，且目标玩家参与其中至少 2 次。
func TeamfightEvents(enemyDeaths []CombatDeath) []Event {
	if len(enemyDeaths) < TeamfightMinEnemyDeaths {
		return nil
	}
	ds := make([]CombatDeath, len(enemyDeaths))
	copy(ds, enemyDeaths)
	sort.SliceStable(ds, func(i, j int) bool { return ds[i].Sec < ds[j].Sec })

	var events []Event
	j := 0
	part := 0
	for i := 0; i < len(ds); i++ {
		for j < len(ds) && ds[j].Sec-ds[i].Sec <= TeamfightWindow {
			if ds[j].TargetParticipated {
				part++
			}
			j++
		}
		if j-i >= TeamfightMinEnemyDeaths && part >= TeamfightMinParticipation {
			ev := Event{
				Type:     TypeTeamfight,
				StartSec: ds[i].Sec,
				EndSec:   ds[j-1].Sec,
			}
			if n := len(events); n > 0 && ev.StartSec <= events[n-1].EndSec {
				if ev.EndSec > events[n-1].EndSec {
					events[n-1].EndSec = ev.EndSec
				}
			} else {
				events = append(events, ev)
			}
		}
		if ds[i].TargetParticipated {
			part--
		}
	}

	for idx := range events {
		kills := 0
		for _, d := range ds {
			if d.Sec >= events[idx].StartSec && d.Sec <= events[idx].EndSec && d.TargetKilled {
				kills++
			}
		}
		events[idx].TargetKills = kills
		events[idx].AssistOnly = kills == 0
	}
	return events
}

// GodlikeEvents 检测目标玩家的超神时刻（9 连杀）及终结敌方 >=9 连杀。
func GodlikeEvents(killSecs, deathSecs []float64, engineStreaks, shutdowns []KillstreakRecord) []Event {
	const dedupTol = 2.0

	ks := make([]float64, len(killSecs))
	copy(ks, killSecs)
	sort.Float64s(ks)

	ds := make([]float64, len(deathSecs))
	copy(ds, deathSecs)
	sort.Float64s(ds)

	var events []Event
	addIfNew := func(sec float64) {
		for _, ev := range events {
			if math.Abs(ev.StartSec-sec) <= dedupTol {
				return
			}
		}
		events = append(events, Event{Type: TypeGodlike, StartSec: sec, EndSec: sec})
	}

	streak := 0
	di := 0
	for _, k := range ks {
		for di < len(ds) && ds[di] <= k {
			streak = 0
			di++
		}
		streak++
		if streak == GodlikeStreak {
			addIfNew(k)
		}
	}

	for _, rec := range engineStreaks {
		if rec.Streak == GodlikeStreak {
			addIfNew(rec.Sec)
		}
	}
	for _, rec := range shutdowns {
		if rec.Streak >= GodlikeStreak {
			addIfNew(rec.Sec)
		}
	}

	sort.SliceStable(events, func(i, j int) bool { return events[i].StartSec < events[j].StartSec })
	return events
}

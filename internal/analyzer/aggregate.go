package analyzer

import (
	"math"
	"sort"
	"strings"
)

// 高光识别的时间与聚合参数。Dota 原生连杀窗口为 18 秒（上一杀之后 18 秒内再杀算连杀）。
const (
	// KillWindow 连杀聚合窗口（秒）。
	KillWindow = 18.0
	// PreExpand 每段事件首点向前扩展（秒），夹紧至 0。
	PreExpand = 10.0
	// PostExpand 每段事件末点向后扩展（秒）。
	PostExpand = 5.0

	// TeamfightWindow 团战判定滑动窗口（秒）。
	TeamfightWindow = 18.0
	// TeamfightMinEnemyDeaths 团战窗口内敌方最少阵亡英雄数。
	TeamfightMinEnemyDeaths = 3
	// TeamfightMinParticipation 目标玩家在团战窗口内最少参与击杀/助攻次数。
	TeamfightMinParticipation = 2

	// GodlikeStreak 连续击杀未阵亡达到该次数判定为超神（GODLIKE）。
	GodlikeStreak = 9

	// HighScoreThreshold 判定“主角高光事件”的最低分值门槛；用于决定是否需要用单杀或纯助攻团战兜底。
	HighScoreThreshold = 45
	// FallbackMinHighScoreClips 高分片段少于该数量时，依次用主角单杀与纯助攻团战兜底补足。
	FallbackMinHighScoreClips = 2
	// MaxClips 单局成片聚合后的最大片段数上限。
	MaxClips = 5
	// SoloKillScore 主角零散单杀（1-kill 链）分值：高于纯助攻团战（30），低于主角击杀团战（45）。
	SoloKillScore = 35
	// AssistTeamfightScore 主角 0 击杀、仅参与助攻的团战分值（低于主角击杀类事件）。
	AssistTeamfightScore = 30

	// BuybackTurnaroundWindow 买活反杀判定窗口（秒）。
	BuybackTurnaroundWindow = 45.0
	// BuybackAnchorMaxGap 首次击杀/助攻距买活不超过该间隔（秒）时，片段锚点包含买活时刻。
	BuybackAnchorMaxGap = 15.0
	// RoshanWipeWindow 肉山团灭判定窗口（Roshan 死亡前后 ±秒）。
	RoshanWipeWindow = 30.0
	// RoshanWipeMinEnemyDeaths 肉山团灭窗口内敌方最少阵亡英雄数。
	RoshanWipeMinEnemyDeaths = 3
	// RoshanWipeMinParticipation 目标玩家在肉山团灭窗口内最少参与次数。
	RoshanWipeMinParticipation = 1
	// ClutchMaxHealth 残血反杀判定的受伤后剩余血量上限（0 < HP <= 200）。
	ClutchMaxHealth = 200
	// ClutchKillWindow 残血后完成直接击杀的最大窗口（秒）。
	ClutchKillWindow = 8.0
)

// 高光类型与标签。
const (
	TypeSoloKill          = "solo_kill"
	TypeDoubleKill        = "double_kill"
	TypeGodlike           = "godlike"
	TypeTeamfight         = "teamfight"
	TypeTripleKill        = "triple_kill"
	TypeClutchKill        = "clutch_kill"
	TypeAegisSnatch       = "aegis_snatch"
	TypeBuybackTurnaround = "buyback_turnaround"
	TypeRoshanWipe        = "roshan_wipe"
	TypeUltraKill         = "ultra_kill"
	TypeRampage           = "rampage"
	TypeCustom            = "custom"

	LabelSoloKill          = "HERO KILL"
	LabelDoubleKill        = "DOUBLE KILL"
	LabelGodlike           = "GODLIKE"
	LabelTeamfight         = "TEAMFIGHT"
	LabelTripleKill        = "TRIPLE KILL"
	LabelClutchKill        = "CLUTCH KILL"
	LabelAegisSnatch       = "AEGIS SNATCH"
	LabelBuybackTurnaround = "BUYBACK TURNAROUND"
	LabelRoshanWipe        = "ROSHAN WIPE"
	LabelUltraKill         = "ULTRA KILL"
	LabelRampage           = "RAMPAGE"
	LabelCustom            = "CUSTOM CLIP"
)

// 合并重叠区间时取的优先级（主角直接击杀优先于纯团战）：
// rampage > ultra_kill > roshan_wipe > buyback_turnaround > aegis_snatch > clutch_kill > triple_kill > double_kill > godlike > teamfight > solo_kill。
var typePriority = map[string]int{
	TypeSoloKill:          1,
	TypeTeamfight:         2,
	TypeGodlike:           3,
	TypeDoubleKill:        4,
	TypeTripleKill:        5,
	TypeClutchKill:        6,
	TypeAegisSnatch:       7,
	TypeBuybackTurnaround: 8,
	TypeRoshanWipe:        9,
	TypeUltraKill:         10,
	TypeRampage:           11,
}

var typeScore = map[string]int{
	TypeSoloKill:          SoloKillScore, // 主角零散单杀，高分片段不足时优先于纯助攻团战兜底
	TypeTeamfight:         45,            // 含主角击杀的团战；纯助攻团战通过 eventScore 降为 AssistTeamfightScore (30)
	TypeGodlike:           42,
	TypeDoubleKill:        48,
	TypeTripleKill:        50,
	TypeClutchKill:        55,
	TypeAegisSnatch:       60,
	TypeBuybackTurnaround: 65,
	TypeRoshanWipe:        70,
	TypeUltraKill:         80,
	TypeRampage:           100,
}

// Event 是一次被识别出的高光事件（尚未扩展、未合并）。
//
// StartSec/EndSec 是「高光本身覆盖的游戏时间区间」：
//   - 连杀类事件是整条连杀链的 [首杀, 末杀]，而不是第 3/4/5 杀那一刻，
//     否则前扩 10s 会切掉连杀链的起手击杀；
//   - 团战事件是窗口内 [首名敌方阵亡, 末名敌方阵亡]；
//   - 抢盾 / 超神事件是单点区间 [发生时刻, 发生时刻]。
type Event struct {
	Type        string
	StartSec    float64
	EndSec      float64
	TargetKills int  // 目标玩家在该事件中的直接击杀数（用于优先筛选主角收割片段）
	AssistOnly  bool // 团战中目标玩家 0 击杀、仅助攻时为 true，作为兜底片段
}

func eventScore(ev Event) int {
	if ev.Type == TypeTeamfight && ev.AssistOnly {
		return AssistTeamfightScore
	}
	return typeScore[ev.Type]
}

func (e Event) label() string {
	switch e.Type {
	case TypeSoloKill:
		return LabelSoloKill
	case TypeDoubleKill:
		return LabelDoubleKill
	case TypeGodlike:
		return LabelGodlike
	case TypeTeamfight:
		return LabelTeamfight
	case TypeTripleKill:
		return LabelTripleKill
	case TypeClutchKill:
		return LabelClutchKill
	case TypeAegisSnatch:
		return LabelAegisSnatch
	case TypeBuybackTurnaround:
		return LabelBuybackTurnaround
	case TypeRoshanWipe:
		return LabelRoshanWipe
	case TypeUltraKill:
		return LabelUltraKill
	case TypeRampage:
		return LabelRampage
	case TypeCustom:
		return LabelCustom
	}
	return e.Type
}

// start 返回事件区间的较早端点（容错乱序输入）。
func (e Event) start() float64 {
	if e.StartSec <= e.EndSec {
		return e.StartSec
	}
	return e.EndSec
}

// end 返回事件区间的较晚端点。
func (e Event) end() float64 { return math.Max(e.StartSec, e.EndSec) }

// Chain 是一条连杀链：首杀与末杀的游戏时间（秒）以及总击杀数。
type Chain struct {
	StartSec float64
	EndSec   float64
	Count    int
}

// KillChains 用 Dota 原生 18 秒连杀窗口把击杀时刻切成连杀链。
//
// killSecs 为同一玩家的真实英雄击杀时刻（游戏时间，秒），无需有序。
// deathSecs 为该玩家的死亡时刻：Dota 的连杀计数器在击杀者自己死亡时清零，
// 因此两次击杀之间若穿插了击杀者死亡，则重新起链（复生/买活同理）。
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

// TypeForKillCount 返回连杀人数对应的高光类型；不足三杀返回空串（双杀不出高光）。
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

// MultikillEvents 把连杀链转成高光事件：一条链只产出一个事件，
// 区间为 [首杀, 末杀]，类型取该链达到的最高连杀等级（三杀及以上）。
func MultikillEvents(killSecs []float64, deathSecs []float64) []Event {
	chains := KillChains(killSecs, deathSecs)
	events := make([]Event, 0, len(chains))
	for _, c := range chains {
		typ := TypeForKillCount(c.Count)
		if typ == "" {
			continue
		}
		events = append(events, Event{Type: typ, StartSec: c.StartSec, EndSec: c.EndSec})
	}
	return events
}

// DoubleKillEvents 从连杀链中提取双杀候选事件（仅 Count == 2），供 BuildClips 在高分片段不足时兜底。
func DoubleKillEvents(killSecs []float64, deathSecs []float64) []Event {
	chains := KillChains(killSecs, deathSecs)
	var events []Event
	for _, c := range chains {
		if c.Count != 2 {
			continue
		}
		events = append(events, Event{Type: TypeDoubleKill, StartSec: c.StartSec, EndSec: c.EndSec})
	}
	return events
}

// SoloKillEvents 从连杀链中提取主角零散单杀候选事件（仅 Count == 1），
// 供 BuildClips 在高分片段不足时优先于纯助攻团战兜底。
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

// CombatDeath 表示一次真实敌方英雄阵亡（非幻象、非复生）以及目标玩家是否参与（击杀或助攻）。
type CombatDeath struct {
	Sec                float64
	Victim             string
	TargetParticipated bool
	TargetKilled       bool
}

// TeamfightEvents 检测团战高光：任意 18 秒窗口内敌方至少阵亡 3 名英雄，
// 且目标玩家参与（击杀或助攻）其中至少 2 次；相邻重叠的达标窗口合并为一个团战事件。
// 同时统计目标玩家在团战区间内的直接击杀数，区分「主角收割团战」与「纯助攻团战」。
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

	// 统计每波合并团战内主角的真实击杀数，0 击杀标记为 AssistOnly（降权为兜底）。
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

// KillstreakRecord 是一条引擎连杀（KILLSTREAK）或终结连杀（END_KILLSTREAK）记录。
type KillstreakRecord struct {
	Sec    float64
	Streak int
}

// GodlikeEvents 检测目标玩家的超神时刻（连续击杀未阵亡达到 9 杀）及终结敌方超神以上高连杀。
// 结合击杀/死亡日志与引擎 KILLSTREAK/END_KILLSTREAK 记录，2 秒内同一时刻自动去重。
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

// dedupSortedSecs 将时间戳副本排序并按 tol（秒）去重。
func dedupSortedSecs(secs []float64, tol float64) []float64 {
	if len(secs) == 0 {
		return nil
	}
	cp := make([]float64, len(secs))
	copy(cp, secs)
	sort.Float64s(cp)
	out := make([]float64, 0, len(cp))
	for _, s := range cp {
		if len(out) == 0 || s-out[len(out)-1] > tol {
			out = append(out, s)
		}
	}
	return out
}

// BuybackTurnaroundEvents 检测买活反杀：
// 玩家买活时刻 bbSec 后 45.0s 内（且在玩家下一次真实阵亡前），目标玩家直接击杀敌方英雄 >= 1 次
// 或参与敌方阵亡（击杀+助攻）>= 2 次；若首次行动距 bbSec <= 15s 取 [bbSec, lastActionSec]，
// 否则取 [firstActionSec, lastActionSec]（避免前扩过多泉水跑图）。
// 同一买活在 2.0s 内的重复记录自动去重。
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
		// 查找买活之后目标玩家的下一次真实阵亡时刻（严格晚于 bbSec）。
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

// RoshanWipeEvents 检测肉山团灭：
// 任一 Roshan 死亡时刻 rSec 前后 ±30.0s 窗口内，敌方真实英雄阵亡 >= 3 名
// 且目标玩家参与（击杀或助攻）其中 >= 1 次；事件区间取 [firstEnemyDeathSec, lastEnemyDeathSec]。
// 同一 Roshan 死亡在 5.0s 内的重复记录自动去重。
func RoshanWipeEvents(roshanSecs []float64, enemyDeaths []CombatDeath) []Event {
	const roshanDedupTol = 5.0

	roshans := dedupSortedSecs(roshanSecs, roshanDedupTol)
	if len(roshans) == 0 || len(enemyDeaths) < RoshanWipeMinEnemyDeaths {
		return nil
	}

	eDeaths := make([]CombatDeath, len(enemyDeaths))
	copy(eDeaths, enemyDeaths)
	sort.SliceStable(eDeaths, func(i, j int) bool { return eDeaths[i].Sec < eDeaths[j].Sec })

	var events []Event
	for _, rSec := range roshans {
		lo := rSec - RoshanWipeWindow
		hi := rSec + RoshanWipeWindow
		count := 0
		participations := 0
		kills := 0
		firstDeath := 0.0
		lastDeath := 0.0
		for _, ed := range eDeaths {
			if ed.Sec < lo {
				continue
			}
			if ed.Sec > hi {
				break
			}
			if count == 0 {
				firstDeath = ed.Sec
			}
			lastDeath = ed.Sec
			count++
			if ed.TargetParticipated || ed.TargetKilled {
				participations++
			}
			if ed.TargetKilled {
				kills++
			}
		}
		if count < RoshanWipeMinEnemyDeaths || participations < RoshanWipeMinParticipation {
			continue
		}
		events = append(events, Event{
			Type:        TypeRoshanWipe,
			StartSec:    firstDeath,
			EndSec:      lastDeath,
			TargetKills: kills,
		})
	}
	sort.SliceStable(events, func(i, j int) bool { return events[i].StartSec < events[j].StartSec })
	return events
}

// ClutchKillEvents 检测残血反杀：
// 目标玩家受伤后剩余血量满足 0 < health <= 200（由调用方按 ClutchMaxHealth 过滤后传入 lowHPSecs），
// 且在随后 8.0s 内（ClutchKillWindow）未阵亡并完成敌方英雄直接击杀；
// 事件区间为 [lowHPSec, killSec]，连续 10s 内自动合并去重。
func ClutchKillEvents(lowHPSecs, killSecs, deathSecs []float64) []Event {
	const clutchMergeGap = 10.0

	if len(lowHPSecs) == 0 || len(killSecs) == 0 {
		return nil
	}

	lows := make([]float64, len(lowHPSecs))
	copy(lows, lowHPSecs)
	sort.Float64s(lows)

	ks := make([]float64, len(killSecs))
	copy(ks, killSecs)
	sort.Float64s(ks)

	ds := make([]float64, len(deathSecs))
	copy(ds, deathSecs)
	sort.Float64s(ds)

	diedBetween := func(from, to float64) bool {
		i := sort.SearchFloat64s(ds, from)
		return i < len(ds) && ds[i] <= to
	}

	var events []Event
	for _, k := range ks {
		lo := k - ClutchKillWindow
		startIdx := sort.SearchFloat64s(lows, lo)
		matched := false
		matchedLow := 0.0
		for i := startIdx; i < len(lows) && lows[i] <= k; i++ {
			if !diedBetween(lows[i], k) {
				matchedLow = lows[i]
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		if n := len(events); n > 0 && matchedLow <= events[n-1].EndSec+clutchMergeGap {
			if matchedLow < events[n-1].StartSec {
				events[n-1].StartSec = matchedLow
			}
			if k > events[n-1].EndSec {
				events[n-1].EndSec = k
			}
			events[n-1].TargetKills++
			continue
		}
		events = append(events, Event{
			Type:        TypeClutchKill,
			StartSec:    matchedLow,
			EndSec:      k,
			TargetKills: 1,
		})
	}
	return events
}

type interval struct {
	start float64
	end   float64
	event Event
}

func mergeIntervals(events []Event) []interval {
	if len(events) == 0 {
		return nil
	}
	sorted := make([]Event, len(events))
	copy(sorted, events)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].start() < sorted[j].start() })

	ivs := make([]interval, 0, len(sorted))
	for _, ev := range sorted {
		start := ev.start() - PreExpand
		if start < 0 {
			start = 0
		}
		end := ev.end() + PostExpand
		if n := len(ivs); n > 0 && start <= ivs[n-1].end {
			if end > ivs[n-1].end {
				ivs[n-1].end = end
			}
			if typePriority[ev.Type] > typePriority[ivs[n-1].event.Type] ||
				(ev.Type == ivs[n-1].event.Type && eventScore(ev) > eventScore(ivs[n-1].event)) {
				ivs[n-1].event = ev
			}
			continue
		}
		ivs = append(ivs, interval{start: start, end: end, event: ev})
	}
	return ivs
}

func overlapsAny(target interval, existing []interval) bool {
	for _, iv := range existing {
		if target.start <= iv.end && iv.start <= target.end {
			return true
		}
	}
	return false
}

// AegisPoint 是一次 Roshan 击杀或拾盾事件。
// P1 的语义由 ChatEvent 给出：ROSHAN_KILL 的 playerid_1 是击杀方阵营（2 天辉 / 3 夜魇），
// AEGIS 的 playerid_1 是拾盾者的 PlayerResource 索引（0..9）。
type AegisPoint struct {
	Sec float64
	P1  int
}

// TeamOfIndex 把 PlayerResource 索引（0..9）映射到阵营：0..4 天辉(2)、5..9 夜魇(3)。
// 越界返回 0（未知）。
func TeamOfIndex(idx int) int {
	switch {
	case idx >= 0 && idx < 5:
		return 2
	case idx >= 5 && idx < 10:
		return 3
	}
	return 0
}

// AegisSnatchEvents 判定「抢盾」：Roshan 被敌对阵营击杀后 window 秒内，
// 由目标玩家（targetIdx 为其 PlayerResource 索引）拾取不朽盾。
//
// 己方打 Roshan 自己拿盾不算抢盾；Roshan 击杀方阵营未知（P1 非 2/3）时按「不判定」处理，避免误报。
func AegisSnatchEvents(roshans, aegises []AegisPoint, targetIdx int, targetTeam int, window float64) []Event {
	var events []Event
	for _, rs := range roshans {
		if rs.P1 != 2 && rs.P1 != 3 {
			continue
		}
		if rs.P1 == targetTeam {
			continue
		}
		for _, ag := range aegises {
			if ag.P1 != targetIdx {
				continue
			}
			if ag.Sec < rs.Sec || ag.Sec > rs.Sec+window {
				continue
			}
			events = append(events, Event{Type: TypeAegisSnatch, StartSec: ag.Sec, EndSec: ag.Sec})
		}
	}
	return events
}

// BuildClips 把事件扩展为 [首点-PreExpand, 末点+PostExpand] 区间（起点夹紧至 0），
// 合并重叠区间，取合并段内最高优先级事件作为该 clip 的类型/标签/分值：
//   - 主角直接击杀类事件（暴走/四杀/抢盾/三杀/双杀/超神/主角击杀团战）均作为主高光优先保留；
//   - 当主角高分片段（Score >= 45）少于 2 段时，先用不重叠的主角零散单杀（SoloKill，Score 35，优先中后期）补足，
//     仍不足时再用主角 0 击杀的纯助攻团战（AssistOnly，Score 30）补足；
//   - 若聚合后超过 5 段，保留 Score 最高的 Top 5 段（同分优先更紧凑/击杀更多的片段）并重新按 StartTick 升序排列；
//   - 最终按时间顺序编号 clip-1..clip-N。
//
// tickRate 为 replay 实际 tick rate，gameStartTick 为「游戏时间 0」对应的 replay tick，
// 用于把游戏时间换算成与 demo_gototick 对齐的 replay tick。
func BuildClips(events []Event, tickRate float64, gameStartTick uint32) []Clip {
	if tickRate <= 0 {
		tickRate = 30
	}

	var primary, soloFallbacks, assistFallbacks []Event
	for _, ev := range events {
		switch {
		case ev.Type == TypeSoloKill:
			soloFallbacks = append(soloFallbacks, ev)
		case ev.Type == TypeTeamfight && ev.AssistOnly:
			assistFallbacks = append(assistFallbacks, ev)
		default:
			primary = append(primary, ev)
		}
	}

	ivs := mergeIntervals(primary)

	highScoreCount := 0
	for _, iv := range ivs {
		if eventScore(iv.event) >= HighScoreThreshold {
			highScoreCount++
		}
	}

	appendFallbacks := func(pool []Event, need int) int {
		if need <= 0 || len(pool) == 0 {
			return need
		}
		fbIvs := mergeIntervals(pool)
		candidates := make([]interval, 0, len(fbIvs))
		for _, fb := range fbIvs {
			if overlapsAny(fb, ivs) {
				continue
			}
			candidates = append(candidates, fb)
		}
		// 择优排序：分值高优先；同分则较晚发生（中后期关键击杀/团战）优先。
		sort.SliceStable(candidates, func(i, j int) bool {
			si, sj := eventScore(candidates[i].event), eventScore(candidates[j].event)
			if si != sj {
				return si > sj
			}
			return candidates[i].start > candidates[j].start
		})
		if len(candidates) > need {
			candidates = candidates[:need]
		}
		ivs = append(ivs, candidates...)
		return need - len(candidates)
	}

	if highScoreCount < FallbackMinHighScoreClips {
		need := FallbackMinHighScoreClips - highScoreCount
		need = appendFallbacks(soloFallbacks, need)
		_ = appendFallbacks(assistFallbacks, need)
		sort.SliceStable(ivs, func(i, j int) bool { return ivs[i].start < ivs[j].start })
	}

	type scoredClip struct {
		clip      Clip
		eventSpan float64
	}
	scored := make([]scoredClip, 0, len(ivs))
	for _, iv := range ivs {
		startTick := SecToTick(iv.start, tickRate, gameStartTick)
		endTick := SecToTick(iv.end, tickRate, gameStartTick)
		if endTick <= startTick {
			endTick = startTick + 1
		}
		scored = append(scored, scoredClip{
			clip: Clip{
				Type:      iv.event.Type,
				Label:     iv.event.label(),
				LabelCN:   sceneLabelCNFor(iv.event.Type, iv.event.label(), nil),
				StartTick: startTick,
				EndTick:   endTick,
				// 由 tick 反算秒，保证 start_tick/start_sec 精确对应。
				StartSec: TickToSec(startTick, tickRate, gameStartTick),
				EndSec:   TickToSec(endTick, tickRate, gameStartTick),
				Score:    eventScore(iv.event),
			},
			eventSpan: iv.event.end() - iv.event.start(),
		})
	}

	if len(scored) > MaxClips {
		sort.SliceStable(scored, func(i, j int) bool {
			if scored[i].clip.Score != scored[j].clip.Score {
				return scored[i].clip.Score > scored[j].clip.Score
			}
			// 同分优先节奏更紧凑的高光（如 1 秒瞬双杀优于 15 秒慢双杀）
			if scored[i].eventSpan != scored[j].eventSpan {
				return scored[i].eventSpan < scored[j].eventSpan
			}
			return scored[i].clip.StartTick < scored[j].clip.StartTick
		})
		scored = scored[:MaxClips]
		sort.SliceStable(scored, func(i, j int) bool { return scored[i].clip.StartTick < scored[j].clip.StartTick })
	}

	clips := make([]Clip, len(scored))
	for i := range scored {
		c := scored[i].clip
		c.ID = clipID(i + 1)
		clips[i] = c
	}
	return clips
}

// AttachKeyEvents 将落入每段 clip [StartSec, EndSec] 区间内的精确关键时刻写入 clip.KeyEvents。
// 优先挂载主角直接击杀/抢盾/超神时刻；若某段（如纯助攻团战）内无直接击杀，则退回挂载主角助攻时刻。
func AttachKeyEvents(clips []Clip, primaryEvents, assistEvents []KeyEvent) {
	if len(clips) == 0 {
		return
	}
	filterIn := func(pool []KeyEvent, lo, hi float64) []KeyEvent {
		var out []KeyEvent
		for _, ev := range pool {
			if ev.Sec >= lo-0.05 && ev.Sec <= hi+0.05 {
				out = append(out, ev)
			}
		}
		sort.SliceStable(out, func(i, j int) bool { return out[i].Sec < out[j].Sec })
		return out
	}
	for i := range clips {
		matched := filterIn(primaryEvents, clips[i].StartSec, clips[i].EndSec)
		if len(matched) == 0 && len(assistEvents) > 0 {
			matched = filterIn(assistEvents, clips[i].StartSec, clips[i].EndSec)
		}
		clips[i].KeyEvents = matched
	}
}

// BuildCustomClips 将用户自定义的时间段列表映射到精确的 replay tick，
// 过滤无效区间（EndSec <= StartSec 或 EndSec <= 0），按 StartTick 升序排列并编号 clip-1..clip-N。
// Label 为空时回退为 LabelCustom（"CUSTOM CLIP"）。
func BuildCustomClips(inputs []CustomClipInput, tickRate float64, gameStartTick uint32) []Clip {
	if tickRate <= 0 {
		tickRate = 30
	}
	clips := make([]Clip, 0, len(inputs))
	for _, in := range inputs {
		start := in.StartSec
		if start < 0 {
			start = 0
		}
		if in.EndSec <= start {
			continue
		}
		label := strings.TrimSpace(in.Label)
		if label == "" {
			label = LabelCustom
		}
		typ := strings.TrimSpace(in.Type)
		if typ == "" {
			typ = TypeCustom
		}
		var cam *CameraPlan
		if in.Camera != nil {
			cp := *in.Camera
			if len(in.Camera.Cues) > 0 {
				cp.Cues = append([]CameraCue(nil), in.Camera.Cues...)
			}
			cam = &cp
		}
		startTick := SecToTick(start, tickRate, gameStartTick)
		endTick := SecToTick(in.EndSec, tickRate, gameStartTick)
		if endTick <= startTick {
			endTick = startTick + 1
		}
		labelCN := strings.TrimSpace(in.LabelCN)
		if labelCN == "" {
			if typ != "" && typ != TypeCustom {
				cn := ClipLabelCN(typ)
				if cn != typ {
					labelCN = cn
				}
			}
			if labelCN == "" {
				labelCN = ClipLabelCN(label)
			}
		}
		clips = append(clips, Clip{
			Type:      typ,
			Label:     label,
			LabelCN:   labelCN,
			Summary:   strings.TrimSpace(in.Summary),
			StartTick: startTick,
			EndTick:   endTick,
			StartSec:  TickToSec(startTick, tickRate, gameStartTick),
			EndSec:    TickToSec(endTick, tickRate, gameStartTick),
			Score:     100,
			Tags:      dedupStrings(in.Tags),
			Camera:    cam,
		})
	}
	sort.SliceStable(clips, func(i, j int) bool { return clips[i].StartTick < clips[j].StartTick })
	for i := range clips {
		clips[i].ID = clipID(i + 1)
	}
	return clips
}

// SecToTick 把游戏时间（秒）换算成 replay tick（与游戏内 demo_gototick 对齐）。
func SecToTick(sec float64, tickRate float64, gameStartTick uint32) uint32 {
	if tickRate <= 0 {
		tickRate = 30
	}
	t := float64(gameStartTick) + sec*tickRate
	if t < 0 {
		return 0
	}
	return uint32(math.Round(t))
}

// TickToSec 把 replay tick 换算成游戏时间（秒）。
func TickToSec(tick uint32, tickRate float64, gameStartTick uint32) float64 {
	if tickRate <= 0 {
		tickRate = 30
	}
	return round2((float64(tick) - float64(gameStartTick)) / tickRate)
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }

func clipID(n int) string {
	const digits = "0123456789"
	if n <= 0 {
		return "clip-"
	}
	buf := make([]byte, 0, 8)
	for n > 0 {
		buf = append(buf, digits[n%10])
		n /= 10
	}
	out := make([]byte, 0, 5+len(buf))
	out = append(out, "clip-"[:5]...)
	for i := len(buf) - 1; i >= 0; i-- {
		out = append(out, buf[i])
	}
	return string(out)
}

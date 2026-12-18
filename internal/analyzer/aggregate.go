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

	// HighScoreThreshold 判定“高分事件”的最低分值门槛；用于决定是否启用双杀兜底。
	HighScoreThreshold = 45
	// FallbackMinHighScoreClips 高分片段少于该数量时，允许用双杀兜底补足。
	FallbackMinHighScoreClips = 2
	// MaxClips 单局成片聚合后的最大片段数上限。
	MaxClips = 5
)

// 高光类型与标签。
const (
	TypeDoubleKill  = "double_kill"
	TypeGodlike     = "godlike"
	TypeTeamfight   = "teamfight"
	TypeTripleKill  = "triple_kill"
	TypeUltraKill   = "ultra_kill"
	TypeRampage     = "rampage"
	TypeAegisSnatch = "aegis_snatch"
	TypeCustom      = "custom"

	LabelDoubleKill  = "DOUBLE KILL"
	LabelGodlike     = "GODLIKE"
	LabelTeamfight   = "TEAMFIGHT"
	LabelTripleKill  = "TRIPLE KILL"
	LabelUltraKill   = "ULTRA KILL"
	LabelRampage     = "RAMPAGE"
	LabelAegisSnatch = "AEGIS SNATCH"
	LabelCustom      = "CUSTOM CLIP"
)

// 合并重叠区间时取的优先级：rampage > ultra_kill > aegis_snatch > triple_kill > teamfight > godlike > double_kill。
var typePriority = map[string]int{
	TypeDoubleKill:  1,
	TypeGodlike:     2,
	TypeTeamfight:   3,
	TypeTripleKill:  4,
	TypeAegisSnatch: 5,
	TypeUltraKill:   6,
	TypeRampage:     7,
}

var typeScore = map[string]int{
	TypeDoubleKill:  25,
	TypeGodlike:     40,
	TypeTeamfight:   45,
	TypeTripleKill:  50,
	TypeAegisSnatch: 60,
	TypeUltraKill:   80,
	TypeRampage:     100,
}

// Event 是一次被识别出的高光事件（尚未扩展、未合并）。
//
// StartSec/EndSec 是「高光本身覆盖的游戏时间区间」：
//   - 连杀类事件是整条连杀链的 [首杀, 末杀]，而不是第 3/4/5 杀那一刻，
//     否则前扩 10s 会切掉连杀链的起手击杀；
//   - 团战事件是窗口内 [首名敌方阵亡, 末名敌方阵亡]；
//   - 抢盾 / 超神事件是单点区间 [发生时刻, 发生时刻]。
type Event struct {
	Type     string
	StartSec float64
	EndSec   float64
}

func (e Event) label() string {
	switch e.Type {
	case TypeDoubleKill:
		return LabelDoubleKill
	case TypeGodlike:
		return LabelGodlike
	case TypeTeamfight:
		return LabelTeamfight
	case TypeTripleKill:
		return LabelTripleKill
	case TypeUltraKill:
		return LabelUltraKill
	case TypeRampage:
		return LabelRampage
	case TypeAegisSnatch:
		return LabelAegisSnatch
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
	if len(killSecs) == 0 {
		return nil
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
		if t-cur.EndSec > KillWindow || diedBetween(cur.EndSec, t) {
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

// CombatDeath 表示一次真实敌方英雄阵亡（非幻象、非复生）以及目标玩家是否参与（击杀或助攻）。
type CombatDeath struct {
	Sec                float64
	Victim             string
	TargetParticipated bool
}

// TeamfightEvents 检测团战高光：任意 18 秒窗口内敌方至少阵亡 3 名英雄，
// 且目标玩家参与（击杀或助攻）其中至少 2 次；相邻重叠的达标窗口合并为一个团战事件。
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
			if typePriority[ev.Type] > typePriority[ivs[n-1].event.Type] {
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
//   - double_kill 作为兜底事件，仅当高分片段（Score >= 45）少于 2 段时保留最优的非重叠双杀补足；
//   - 若聚合后超过 5 段，保留 Score 最高的 Top 5 段并重新按 StartTick 升序排列；
//   - 最终按时间顺序编号 clip-1..clip-N。
//
// tickRate 为 replay 实际 tick rate，gameStartTick 为「游戏时间 0」对应的 replay tick，
// 用于把游戏时间换算成与 demo_gototick 对齐的 replay tick。
func BuildClips(events []Event, tickRate float64, gameStartTick uint32) []Clip {
	if tickRate <= 0 {
		tickRate = 30
	}

	var primary, doubles []Event
	for _, ev := range events {
		if ev.Type == TypeDoubleKill {
			doubles = append(doubles, ev)
		} else {
			primary = append(primary, ev)
		}
	}

	ivs := mergeIntervals(primary)

	highScoreCount := 0
	for _, iv := range ivs {
		if typeScore[iv.event.Type] >= HighScoreThreshold {
			highScoreCount++
		}
	}

	if highScoreCount < FallbackMinHighScoreClips && len(doubles) > 0 {
		dkIvs := mergeIntervals(doubles)
		candidates := make([]interval, 0, len(dkIvs))
		for _, dk := range dkIvs {
			if overlapsAny(dk, ivs) {
				continue
			}
			candidates = append(candidates, dk)
		}
		// 择优排序：分值高优先；同分则双杀间隔更紧凑优先；再按较晚发生优先。
		sort.SliceStable(candidates, func(i, j int) bool {
			si, sj := typeScore[candidates[i].event.Type], typeScore[candidates[j].event.Type]
			if si != sj {
				return si > sj
			}
			di := candidates[i].event.end() - candidates[i].event.start()
			dj := candidates[j].event.end() - candidates[j].event.start()
			if di != dj {
				return di < dj
			}
			return candidates[i].start > candidates[j].start
		})
		need := FallbackMinHighScoreClips - highScoreCount
		if need > len(candidates) {
			need = len(candidates)
		}
		ivs = append(ivs, candidates[:need]...)
		sort.SliceStable(ivs, func(i, j int) bool { return ivs[i].start < ivs[j].start })
	}

	clips := make([]Clip, 0, len(ivs))
	for _, iv := range ivs {
		startTick := SecToTick(iv.start, tickRate, gameStartTick)
		endTick := SecToTick(iv.end, tickRate, gameStartTick)
		if endTick <= startTick {
			endTick = startTick + 1
		}
		clips = append(clips, Clip{
			Type:      iv.event.Type,
			Label:     iv.event.label(),
			StartTick: startTick,
			EndTick:   endTick,
			// 由 tick 反算秒，保证 start_tick/start_sec 精确对应。
			StartSec: TickToSec(startTick, tickRate, gameStartTick),
			EndSec:   TickToSec(endTick, tickRate, gameStartTick),
			Score:    typeScore[iv.event.Type],
		})
	}

	if len(clips) > MaxClips {
		sort.SliceStable(clips, func(i, j int) bool {
			if clips[i].Score != clips[j].Score {
				return clips[i].Score > clips[j].Score
			}
			return clips[i].StartTick < clips[j].StartTick
		})
		clips = clips[:MaxClips]
		sort.SliceStable(clips, func(i, j int) bool { return clips[i].StartTick < clips[j].StartTick })
	}

	for i := range clips {
		clips[i].ID = clipID(i + 1)
	}
	return clips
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
		startTick := SecToTick(start, tickRate, gameStartTick)
		endTick := SecToTick(in.EndSec, tickRate, gameStartTick)
		if endTick <= startTick {
			endTick = startTick + 1
		}
		clips = append(clips, Clip{
			Type:      TypeCustom,
			Label:     label,
			StartTick: startTick,
			EndTick:   endTick,
			StartSec:  TickToSec(startTick, tickRate, gameStartTick),
			EndSec:    TickToSec(endTick, tickRate, gameStartTick),
			Score:     100,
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

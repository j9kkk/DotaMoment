package analyzer

import (
	"math"
	"sort"
)

// P0 高光识别的时间参数。Dota 原生连杀窗口为 18 秒（上一杀之后 18 秒内再杀算连杀）。
const (
	// KillWindow 连杀聚合窗口（秒）。
	KillWindow = 18.0
	// PreExpand 每段事件首点向前扩展（秒），夹紧至 0。
	PreExpand = 10.0
	// PostExpand 每段事件末点向后扩展（秒）。
	PostExpand = 5.0
)

// 高光类型与标签。
const (
	TypeTripleKill  = "triple_kill"
	TypeUltraKill   = "ultra_kill"
	TypeRampage     = "rampage"
	TypeAegisSnatch = "aegis_snatch"

	LabelTripleKill  = "TRIPLE KILL"
	LabelUltraKill   = "ULTRA KILL"
	LabelRampage     = "RAMPAGE"
	LabelAegisSnatch = "AEGIS SNATCH"
)

// 合并重叠区间时取的优先级：rampage > ultra_kill > aegis_snatch > triple_kill。
var typePriority = map[string]int{
	TypeTripleKill:  1,
	TypeAegisSnatch: 2,
	TypeUltraKill:   3,
	TypeRampage:     4,
}

var typeScore = map[string]int{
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
//   - 抢盾事件是 [拾盾时刻, 拾盾时刻]。
type Event struct {
	Type     string
	StartSec float64
	EndSec   float64
}

func (e Event) label() string {
	switch e.Type {
	case TypeTripleKill:
		return LabelTripleKill
	case TypeUltraKill:
		return LabelUltraKill
	case TypeRampage:
		return LabelRampage
	case TypeAegisSnatch:
		return LabelAegisSnatch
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
// 区间为 [首杀, 末杀]，类型取该链达到的最高连杀等级。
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

type interval struct {
	start float64
	end   float64
	event Event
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
// 合并重叠区间，取合并段内最高优先级事件作为该 clip 的类型/标签/分值，
// 并按时间顺序编号 clip-1、clip-2……
//
// tickRate 为 replay 实际 tick rate，gameStartTick 为「游戏时间 0」对应的 replay tick，
// 用于把游戏时间换算成与 demo_gototick 对齐的 replay tick。
func BuildClips(events []Event, tickRate float64, gameStartTick uint32) []Clip {
	if tickRate <= 0 {
		tickRate = 30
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

	clips := make([]Clip, 0, len(ivs))
	for i, iv := range ivs {
		startTick := SecToTick(iv.start, tickRate, gameStartTick)
		endTick := SecToTick(iv.end, tickRate, gameStartTick)
		if endTick <= startTick {
			endTick = startTick + 1
		}
		clips = append(clips, Clip{
			ID:        clipID(i + 1),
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

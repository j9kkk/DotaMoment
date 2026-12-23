package analyzer

import (
	"fmt"
	"math"
	"os"
	"sort"
	"strings"

	"github.com/dotabuff/manta"
)

// 解析阶段（供进度展示）。
const (
	StageOpening   = "opening_replay"
	StageParsing   = "parsing_replay"
	StageDetecting = "detecting_highlights"
)

// SteamIDBase 是 Steam64 与 Steam32 的固定差值（Steam32 = Steam64 - SteamIDBase）。
const SteamIDBase = 76561197960265728

// 阵营编号（Dota 的 team number）。
const (
	TeamRadiant = 2
	TeamDire    = 3
)

// roshanToAegisWindow 是「Roshan 死亡 → 拾盾」的最大允许间隔（秒）。
// Roshan 死后不朽盾落在尸体处，正常拾取在数秒内发生；超过该窗口视为不同事件。
const roshanToAegisWindow = 20.0

// damageAssistWindow 是战斗日志中「伤害 enemy 英雄 → 敌方死亡」判定参与团战/助攻的最大窗口（秒）。
const damageAssistWindow = 15.0

// prAssistSyncWindow 是 PlayerResource.m_iAssists 递增时刻与敌方英雄阵亡时刻的对齐容差（秒）。
const prAssistSyncWindow = 1.5

// Options 控制一次回放解析。
type Options struct {
	// MatchID 写入产物。
	MatchID int64
	// Steam32ID 是目标玩家账号 ID（Steam32），用于筛选该玩家的高光。
	Steam32ID int64
	// ReplayURL 写入产物，供渲染卡定位录像。
	ReplayURL string
	// Progress 可选进度回调（stage, 百分比）。
	Progress func(stage string, pct int)
	// CustomClips 可选自定义时间段列表；非空时跳过自动高光检测，直接按回放时钟映射 StartTick/EndTick。
	CustomClips []CustomClipInput
}

// playerInfo 是一名参赛玩家的回放内信息。
type playerInfo struct {
	index      int    // PlayerResource 索引 0..9（天辉 0-4、夜魇 5-9）
	steam32    int64  // Steam32 账号 ID
	team       int64  // TeamRadiant / TeamDire
	heroNPC    string // 所选英雄的 npc 名
	hasPRStats bool   // 是否从 PlayerResource 读取到记分板 KDA
	prKills    int
	prDeaths   int
	prAssists  int
}

// heroKill 是一条「英雄击杀英雄」的战斗日志事件。
type heroKill struct {
	tick     uint32
	attacker string // 击杀者 npc 名
	target   string // 被击杀者 npc 名
}

// heroDeath 是一条真实英雄死亡事件。
type heroDeath struct {
	tick            uint32
	victim          string            // 被击杀者 npc 名
	attacker        string            // 击杀者英雄 npc 名（非英雄击杀时为空）
	willReincarnate bool              // 是否会复生（不朽盾/骷髅王大招）
	assistPlayers   []int             // 战斗日志记录的助攻玩家索引（0..9）
	damagedBy       map[string]uint32 // 最近对该目标造成伤害的英雄 npc 名 -> 最近伤害 tick
}

// multikill 是战斗日志 Type=15（MULTIKILL）的一条引擎判定连杀。
type multikill struct {
	tick     uint32
	attacker string // 击杀者英雄 npc 名
	count    int    // 连杀人数（2=双杀、3=三杀、4=四杀、5=暴走）
}

// killstreakLog 是战斗日志 Type=16（KILLSTREAK）或 Type=37（END_KILLSTREAK）记录。
type killstreakLog struct {
	tick     uint32
	attacker string // 击杀者英雄 npc 名
	count    int    // 连杀数（如 9=Godlike）
}

// chatEvent 是一条 ChatEvent（抢盾相关）。
type chatEvent struct {
	p1  int     // playerid_1：AEGIS 为拾盾者索引，ROSHAN_KILL 为击杀方阵营
	sec float64 // 游戏时间（ChatEvent.Time 已经是游戏秒）
}

// buybackRecord 是一条玩家买活记录（来自 CombatLog BUYBACK 或 ChatEvent BUYBACK）。
type buybackRecord struct {
	playerIdx int
	tick      uint32
	chatSec   float64 // ChatEvent.Time > 0 时优先使用，否则回退 toSec(tick)
}

// heroLowHP 记录英雄受到有效伤害后剩余血量落入残血阈值的时刻。
type heroLowHP struct {
	tick   uint32
	target string
}

// BuildCustomHighlights 解析 .dem 回放基础信息（英雄、KDA、胜负、时长、游戏时钟零点），
// 并按 customClips 精确映射 StartTick/EndTick 生成 Highlights。
func BuildCustomHighlights(demPath string, opts Options, customClips []CustomClipInput) (*Highlights, error) {
	if len(customClips) == 0 {
		return nil, fmt.Errorf("customClips 不能为空")
	}
	opts.CustomClips = customClips
	return ParseFile(demPath, opts)
}

// ParseFile 解析 .dem 回放并产出目标玩家的 highlights。
func ParseFile(path string, opts Options) (*Highlights, error) {
	tl, err := ExtractTimeline(path, opts)
	if err != nil {
		return nil, err
	}

	if os.Getenv("DM_DEBUG_KILLS") != "" && tl.Target != nil {
		fmt.Fprintf(os.Stderr, "DEBUG gameStartTick=%d tickRate=%.6f target=%s(id=%d) kills=%v deaths=%v\n",
			tl.GameStartTick, tl.TickRate, tl.Target.HeroNPC, tl.Target.Index, tl.TargetKillSecs(), tl.TargetDeathSecs())
		for npc, i := range tl.PlayerOfNPC {
			n := 0
			for _, k := range tl.Kills {
				if k.Attacker == npc {
					n++
				}
			}
			fmt.Fprintf(os.Stderr, "DEBUG player %d %s kills=%d\n", i, npc, n)
		}
	}

	var clips []Clip
	if len(opts.CustomClips) > 0 {
		clips = BuildCustomClips(opts.CustomClips, tl.TickRate, tl.GameStartTick)
		var primaryKeyEvents, assistKeyEvents []KeyEvent
		targetNPC := tl.TargetNPC()
		for _, k := range tl.Kills {
			if k.Attacker == targetNPC {
				primaryKeyEvents = append(primaryKeyEvents, KeyEvent{
					Sec:        round2(k.Sec),
					Type:       "kill",
					Target:     k.Target,
					Role:       KeyEventRoleClimax,
					Weight:     5.0,
					Detail:     k.Inflictor,
					TargetSlot: k.TargetSlot,
				})
			}
		}
		for _, ed := range tl.EnemyDeaths {
			if ed.TargetParticipated && !ed.TargetKilled {
				assistKeyEvents = append(assistKeyEvents, KeyEvent{
					Sec:        round2(ed.Sec),
					Type:       "assist",
					Target:     ed.Victim,
					Role:       KeyEventRoleAftermath,
					Weight:     2.0,
					TargetSlot: tl.SlotOfNPC(ed.Victim),
				})
			}
		}
		AttachKeyEvents(clips, primaryKeyEvents, assistKeyEvents)
		PopulateClipSummaries(clips, tl)
	} else {
		clips = DefaultEngine().Analyze(tl)
	}

	if opts.Progress != nil {
		opts.Progress(StageDetecting, 100)
	}

	winPtr := resolveWin(tl.Winner, int64(tl.TargetTeam()))

	return &Highlights{
		MatchID:          opts.MatchID,
		Steam32ID:        opts.Steam32ID,
		PlayerSlot:       tl.Target.Slot,
		HeroName:         tl.Target.HeroNPC,
		HeroCN:           HeroCNName(tl.Target.HeroNPC),
		Kills:            tl.KillsCount,
		Deaths:           tl.DeathsCount,
		Assists:          tl.AssistsCount,
		Win:              winPtr,
		MatchDurationSec: tl.DurationSec,
		TickRate:         int(math.Round(tl.TickRate)),
		ReplayURL:        opts.ReplayURL,
		Clips:            clips,
	}, nil
}

func getOrCreatePlayer(players map[int]*playerInfo, idx int) *playerInfo {
	pl := players[idx]
	if pl == nil {
		pl = &playerInfo{index: idx}
		players[idx] = pl
	}
	return pl
}

func resolveWin(gameWinner int, targetTeam int64) *bool {
	if (gameWinner != TeamRadiant && gameWinner != TeamDire) || (targetTeam != TeamRadiant && targetTeam != TeamDire) {
		return nil
	}
	w := int64(gameWinner) == targetTeam
	return &w
}

func resolveMatchDurationSec(gameStartTick, postGameTick uint32, gotPostGame bool, playbackTicks, lastTick uint32, tickRate float64) float64 {
	if tickRate <= 0 {
		tickRate = 30
	}
	var endTick uint32
	switch {
	case gotPostGame && postGameTick >= gameStartTick:
		endTick = postGameTick
	case playbackTicks > gameStartTick:
		endTick = playbackTicks
	case lastTick > gameStartTick:
		endTick = lastTick
	default:
		return 0
	}
	return round2(float64(endTick-gameStartTick) / tickRate)
}

func resolvePlayerKDA(target *playerInfo, combatKills, combatDeaths, combatAssists int) (int, int, int) {
	if target == nil {
		return combatKills, combatDeaths, combatAssists
	}
	if !target.hasPRStats {
		return combatKills, combatDeaths, combatAssists
	}
	if target.prKills == 0 && target.prDeaths == 0 && target.prAssists == 0 &&
		(combatKills > 0 || combatDeaths > 0 || combatAssists > 0) {
		return combatKills, combatDeaths, combatAssists
	}
	return target.prKills, target.prDeaths, target.prAssists
}

func extractEnemyDeathsAndAssists(
	deaths []heroDeath,
	players map[int]*playerInfo,
	playerOf map[string]int,
	target *playerInfo,
	assistTicks []uint32,
	toSec func(uint32) float64,
) ([]CombatDeath, int) {
	assistSecs := make([]float64, 0, len(assistTicks))
	for _, t := range assistTicks {
		assistSecs = append(assistSecs, toSec(t))
	}
	sort.Float64s(assistSecs)

	usedAssist := make([]bool, len(assistSecs))
	consumeNearbyAssist := func(sec float64) bool {
		i := sort.SearchFloat64s(assistSecs, sec-prAssistSyncWindow)
		for i < len(assistSecs) && assistSecs[i] <= sec+prAssistSyncWindow {
			if !usedAssist[i] {
				usedAssist[i] = true
				return true
			}
			i++
		}
		return false
	}

	var enemyDeaths []CombatDeath
	combatAssists := 0
	for _, d := range deaths {
		if d.willReincarnate {
			continue
		}
		vIdx, ok := playerOf[d.victim]
		if !ok {
			continue
		}
		vPl := players[vIdx]
		if vPl == nil || vPl.team == 0 || vPl.team == target.team {
			continue
		}
		dSec := toSec(d.tick)

		isKill := false
		if aIdx, ok := playerOf[d.attacker]; ok && aIdx == target.index {
			isKill = true
		}

		isAssist := false
		if !isKill {
			for _, ap := range d.assistPlayers {
				if ap == target.index {
					isAssist = true
					break
				}
			}
			if isAssist {
				consumeNearbyAssist(dSec)
			} else if d.damagedBy != nil {
				if dt, ok := d.damagedBy[target.heroNPC]; ok {
					diff := dSec - toSec(dt)
					if diff >= 0 && diff <= damageAssistWindow {
						isAssist = true
						consumeNearbyAssist(dSec)
					}
				}
			}
			if !isAssist && consumeNearbyAssist(dSec) {
				isAssist = true
			}
			if isAssist {
				combatAssists++
			}
		}

		enemyDeaths = append(enemyDeaths, CombatDeath{
			Sec:                dSec,
			Victim:             d.victim,
			TargetParticipated: isKill || isAssist,
			TargetKilled:       isKill,
		})
	}
	return enemyDeaths, combatAssists
}

func targetKillstreakRecords(logs []killstreakLog, playerOf map[string]int, targetIdx int, toSec func(uint32) float64) []KillstreakRecord {
	var out []KillstreakRecord
	for _, rec := range logs {
		if idx, ok := playerOf[rec.attacker]; !ok || idx != targetIdx {
			continue
		}
		out = append(out, KillstreakRecord{Sec: toSec(rec.tick), Streak: rec.count})
	}
	return out
}

// heroNPCName 读取英雄实体的 npc 名（如 npc_dota_hero_monkey_king）。
// 实体刚创建时字段未填充，需在首次更新后再读。
// 注意：必须用 m_pEntity.m_nameStringTableIndex 查 EntityNames 表，
// m_iUnitNameStringTableIndex 指向的是地图实体名（radiant_base 之类）。
func heroNPCName(p *manta.Parser, e *manta.Entity) string {
	var idx int64
	if v, ok := e.GetUint32("m_pEntity.m_nameStringTableIndex"); ok {
		idx = int64(v)
	} else if v := e.Map()["m_pEntity.m_nameStringTableIndex"]; v != nil {
		if n, ok := asInt(v); ok {
			idx = n
		}
	}
	if idx <= 0 {
		return ""
	}
	if s, ok := p.LookupStringByIndex("EntityNames", int32(idx)); ok && strings.HasPrefix(s, "npc_dota_hero_") {
		return s
	}
	return ""
}

func asInt(v interface{}) (int64, bool) {
	switch x := v.(type) {
	case int8:
		return int64(x), true
	case uint8:
		return int64(x), true
	case int16:
		return int64(x), true
	case uint16:
		return int64(x), true
	case int32:
		return int64(x), true
	case uint32:
		return int64(x), true
	case int64:
		return x, true
	case uint64:
		return int64(x), true
	case float32:
		return int64(x), true
	case float64:
		return int64(x), true
	}
	return 0, false
}

func findPlayer(players map[int]*playerInfo, steam32 int64) *playerInfo {
	for _, pl := range players {
		if pl.steam32 == steam32 {
			return pl
		}
	}
	return nil
}

// playerSlot 把内部玩家索引（0..4 天辉、5..9 夜魇）换成 OpenDota 的 player_slot。
func playerSlot(idx int) int {
	if idx < 5 {
		return idx
	}
	return 128 + (idx - 5)
}

// PlayerSlotToIndex 是 playerSlot 的逆运算。
func PlayerSlotToIndex(slot int) int {
	if slot >= 128 {
		return 5 + (slot - 128)
	}
	return slot
}

func normalizePlayerIndex(raw int) (int, bool) {
	idx := raw
	if idx >= 128 {
		idx = PlayerSlotToIndex(idx)
	}
	if idx < 0 || idx >= 10 {
		return 0, false
	}
	return idx, true
}

func collectBuybackSecs(records []buybackRecord, targetIdx int, toSec func(uint32) float64) []float64 {
	var out []float64
	for _, bb := range records {
		if bb.playerIdx != targetIdx {
			continue
		}
		sec := bb.chatSec
		if sec <= 0 {
			sec = toSec(bb.tick)
		}
		out = append(out, sec)
	}
	return out
}

func collectRoshanSecs(chatRoshans []chatEvent, deathTicks []uint32, toSec func(uint32) float64) []float64 {
	out := make([]float64, 0, len(chatRoshans)+len(deathTicks))
	for _, rs := range chatRoshans {
		if rs.sec > 0 {
			out = append(out, rs.sec)
		}
	}
	for _, rt := range deathTicks {
		out = append(out, toSec(rt))
	}
	return out
}

func collectLowHPSecs(damages []heroLowHP, targetHeroNPC string, toSec func(uint32) float64) []float64 {
	if targetHeroNPC == "" {
		return nil
	}
	var out []float64
	for _, lh := range damages {
		if lh.target == targetHeroNPC {
			out = append(out, toSec(lh.tick))
		}
	}
	return out
}

// multiChain 是引擎自己判定的一条连杀链：
// FirstSec 是引擎给出的第一条连杀记录（即第 2 杀）时刻，LastSec 是末杀时刻。
type multiChain struct {
	FirstSec float64
	LastSec  float64
	Count    int
}

// targetMultikillEvents 产出目标玩家的连杀高光事件，区间覆盖整条连杀链。
//
// 两个数据源互补：
//   - 引擎战斗日志 Type=15 给出连杀人数（守卫/召唤物补刀的击杀也会计入，最权威）；
//   - 真实英雄击杀时刻给出连杀链起点（引擎记录从第 2 杀才开始，首杀时刻只能取自击杀日志）。
//
// 因此每条引擎连杀链按 [首杀, 末杀] 输出一个事件；引擎漏记的击杀链再用击杀日志兜底。
func targetMultikillEvents(multi []multikill, playerOf map[string]int, targetIdx int, toSec func(uint32) float64, killSecs, deathSecs []float64) []Event {
	// 两个来源记录同一次击杀时的时刻抖动容忍（秒）。
	const chainTol = 1.0

	killChains := KillChains(killSecs, deathSecs)
	engineChains := engineMultikillChains(multi, playerOf, targetIdx, toSec)
	matched := make([]bool, len(killChains))

	events := make([]Event, 0, len(engineChains)+len(killChains))
	for _, ec := range engineChains {
		count := ec.Count
		start, end := ec.FirstSec, ec.LastSec

		// 引擎只记录第 2 杀起的连杀人数，所以「真实首杀」取自包含该记录的击杀链：
		// 击杀链若把引擎链的首条记录包在区间内，就用它的起点，末点取两者更晚者。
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
			// 击杀日志里找不到这条链（例如击杀来自守卫/召唤物）：按引擎记录的平均间隔反推首杀时刻。
			start -= (end - start) / float64(count-2)
		}

		typ := TypeForKillCount(count)
		if typ == "" {
			continue // 双杀不产出高光
		}
		events = append(events, Event{Type: typ, StartSec: start, EndSec: end})
	}

	// 引擎没有连杀记录（或漏记）时，用真实英雄击杀链兜底。
	for i, kc := range killChains {
		if matched[i] {
			continue
		}
		if typ := TypeForKillCount(kc.Count); typ != "" {
			events = append(events, Event{Type: typ, StartSec: kc.StartSec, EndSec: kc.EndSec})
		}
	}
	return events
}

// targetDoubleKillEvents 产出目标玩家的双杀兜底候选事件（Count == 2），
// 综合引擎 MULTIKILL 记录与击杀日志，供 BuildClips 在高分片段不足时按需择优保留。
func targetDoubleKillEvents(multi []multikill, playerOf map[string]int, targetIdx int, toSec func(uint32) float64, killSecs, deathSecs []float64) []Event {
	const chainTol = 1.0

	killChains := KillChains(killSecs, deathSecs)
	engineChains := engineMultikillChains(multi, playerOf, targetIdx, toSec)
	matched := make([]bool, len(killChains))

	var events []Event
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
		}

		if count != 2 {
			continue
		}
		events = append(events, Event{Type: TypeDoubleKill, StartSec: start, EndSec: end})
	}

	for i, kc := range killChains {
		if matched[i] {
			continue
		}
		if kc.Count == 2 {
			events = append(events, Event{Type: TypeDoubleKill, StartSec: kc.StartSec, EndSec: kc.EndSec})
		}
	}
	return events
}

// engineMultikillChains 把引擎连杀记录按「连杀人数逐个 +1 且间隔不超过连杀窗口」切成链。
func engineMultikillChains(multi []multikill, playerOf map[string]int, targetIdx int, toSec func(uint32) float64) []multiChain {
	type rec struct {
		sec   float64
		count int
	}
	recs := make([]rec, 0, len(multi))
	for _, mk := range multi {
		// 必须用 comma-ok 判断：缺失时的零值 0 会被误当成天辉 1 号位玩家。
		if idx, ok := playerOf[mk.attacker]; !ok || idx != targetIdx {
			continue
		}
		recs = append(recs, rec{sec: toSec(mk.tick), count: mk.count})
	}
	sort.Slice(recs, func(i, j int) bool { return recs[i].sec < recs[j].sec })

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

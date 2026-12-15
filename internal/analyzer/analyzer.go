package analyzer

import (
	"fmt"
	"math"
	"os"
	"sort"
	"strings"

	"github.com/dotabuff/manta"
	dota "github.com/dotabuff/manta/dota"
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
}

// playerInfo 是一名参赛玩家的回放内信息。
type playerInfo struct {
	index   int    // PlayerResource 索引 0..9（天辉 0-4、夜魇 5-9）
	steam32 int64  // Steam32 账号 ID
	team    int64  // TeamRadiant / TeamDire
	heroNPC string // 所选英雄的 npc 名
}

// heroKill 是一条「英雄击杀英雄」的战斗日志事件。
type heroKill struct {
	tick     uint32
	attacker string // 击杀者 npc 名
	target   string // 被击杀者 npc 名
}

// heroDeath 是一条真实英雄死亡事件。
type heroDeath struct {
	tick   uint32
	victim string // 被击杀者 npc 名
}

// multikill 是战斗日志 Type=15（MULTIKILL）的一条引擎判定连杀。
type multikill struct {
	tick     uint32
	attacker string // 击杀者英雄 npc 名
	count    int    // 连杀人数（2=双杀、3=三杀、4=四杀、5=暴走）
}

// chatEvent 是一条 ChatEvent（抢盾相关）。
type chatEvent struct {
	p1  int     // playerid_1：AEGIS 为拾盾者索引，ROSHAN_KILL 为击杀方阵营
	sec float64 // 游戏时间（ChatEvent.Time 已经是游戏秒）
}

// ParseFile 解析 .dem 回放并产出目标玩家的 highlights。
func ParseFile(path string, opts Options) (*Highlights, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("打开回放失败: %w", err)
	}
	defer f.Close()

	if opts.Progress != nil {
		opts.Progress(StageOpening, 0)
	}

	p, err := manta.NewStreamParser(f)
	if err != nil {
		return nil, fmt.Errorf("初始化回放解析器失败: %w", err)
	}

	var (
		tickRate      = 30.0
		gameStartTick uint32
		gotGameStart  bool

		players          = map[int]*playerInfo{} // 索引 -> 账号（来自 PlayerResource）
		heroNameByPlayer = map[int]string{}      // 索引 -> 英雄 npc 名（来自英雄实体）
		teamByPlayer     = map[int]int64{}       // 索引 -> 阵营（来自英雄实体）
		seenHeroEnt      = map[int32]bool{}

		kills   []heroKill  // 真实英雄击杀（排除幻象/非英雄/复生目标，作为连杀窗口的兜底来源）
		deaths  []heroDeath // 真实英雄死亡（用于连杀链在被击杀者自身死亡后重置）
		multi   []multikill // 战斗日志 MULTIKILL（type 15）：Dota 引擎自己判定的连杀
		roshans []chatEvent
		aegises []chatEvent
	)

	p.Callbacks.OnCDemoFileInfo(func(m *dota.CDemoFileInfo) error {
		if t := float64(m.GetPlaybackTime()); t > 0 && m.GetPlaybackTicks() > 0 {
			tickRate = float64(m.GetPlaybackTicks()) / t
		}
		return nil
	})

	p.OnEntity(func(e *manta.Entity, op manta.EntityOp) error {
		switch cn := e.GetClassName(); {
		case cn == "CDOTA_PlayerResource":
			// 账号与英雄 ID 只在解析过程中可读：解析结束后实体字段会被清零。
			for i := 0; i < 10; i++ {
				base := fmt.Sprintf("m_vecPlayerData.%04d.", i)
				sid, ok := e.GetUint64(base + "m_iPlayerSteamID")
				if !ok || sid <= SteamIDBase {
					continue
				}
				pl := players[i]
				if pl == nil {
					pl = &playerInfo{index: i}
					players[i] = pl
				}
				pl.steam32 = int64(sid - SteamIDBase)
			}
		case strings.HasPrefix(cn, "CDOTA_Unit_Hero"):
			// 英雄 → 玩家只能通过 m_iPlayerID 反查（PlayerResource 的 m_hSelectedHero
			// 在本回放中不可读，且同一英雄会有多个实体：本体 + 幻象/分身）。
			idx := e.GetIndex()
			if seenHeroEnt[idx] {
				return nil
			}
			pid, ok := e.GetUint32("m_iPlayerID")
			if !ok {
				return nil
			}
			npc := heroNPCName(p, e)
			if npc == "" {
				return nil
			}
			seenHeroEnt[idx] = true

			pIdx := int(pid) / 2
			if pIdx < 0 || pIdx > 9 {
				return nil
			}
			if _, ok := heroNameByPlayer[pIdx]; !ok {
				heroNameByPlayer[pIdx] = npc
			}
			if team, ok := e.GetUint32("m_iTeamNum"); ok && int64(team) != 0 {
				teamByPlayer[pIdx] = int64(team)
			}
		}
		return nil
	})

	p.Callbacks.OnCMsgDOTACombatLogEntry(func(m *dota.CMsgDOTACombatLogEntry) error {
		switch m.GetType() {
		case dota.DOTA_COMBATLOG_TYPES_DOTA_COMBATLOG_GAME_STATE:
			if !gotGameStart && m.GetValue() == uint32(dota.DOTA_GameState_DOTA_GAMERULES_STATE_GAME_IN_PROGRESS) {
				gameStartTick = p.Tick
				gotGameStart = true
			}
		case dota.DOTA_COMBATLOG_TYPES_DOTA_COMBATLOG_DEATH:
			// 幻象与非英雄单位的死亡都不是真实击杀。
			if !m.GetIsTargetHero() || m.GetIsTargetIllusion() {
				return nil
			}
			tgt, _ := p.LookupStringByIndex("CombatLogNames", int32(m.GetTargetName()))
			if tgt == "" {
				return nil
			}
			deaths = append(deaths, heroDeath{tick: p.Tick, victim: tgt})
			if !m.GetIsAttackerHero() {
				return nil // 被小兵/塔/野怪补掉的死亡不计入击杀
			}
			if m.GetWillReincarnate() {
				return nil // 目标会复生（不朽盾/骷髅王大招）：不计为击杀
			}
			att, _ := p.LookupStringByIndex("CombatLogNames", int32(m.GetAttackerName()))
			if att == "" {
				return nil
			}
			kills = append(kills, heroKill{tick: p.Tick, attacker: att, target: tgt})
		case dota.DOTA_COMBATLOG_TYPES_DOTA_COMBATLOG_MULTIKILL:
			// Dota 引擎自己判定的连杀（Type=15，Value=连杀人数，AttackerName=击杀者英雄）。
			att, _ := p.LookupStringByIndex("CombatLogNames", int32(m.GetAttackerName()))
			if att == "" {
				return nil
			}
			multi = append(multi, multikill{tick: p.Tick, attacker: att, count: int(m.GetValue())})
		}
		return nil
	})

	p.Callbacks.OnCDOTAUserMsg_ChatEvent(func(m *dota.CDOTAUserMsg_ChatEvent) error {
		switch m.GetType() {
		case dota.DOTA_CHAT_MESSAGE_CHAT_MESSAGE_ROSHAN_KILL:
			roshans = append(roshans, chatEvent{p1: int(m.GetPlayerid_1()), sec: float64(m.GetTime())})
		case dota.DOTA_CHAT_MESSAGE_CHAT_MESSAGE_AEGIS:
			// 部分回放会把 AEGIS 的 playerid_1 记成 player_slot（>=128）。
			pick := int(m.GetPlayerid_1())
			if pick >= 128 {
				pick = PlayerSlotToIndex(pick)
			}
			aegises = append(aegises, chatEvent{p1: pick, sec: float64(m.GetTime())})
		}
		return nil
	})

	if opts.Progress != nil {
		opts.Progress(StageParsing, 5)
	}
	if err := p.Start(); err != nil {
		return nil, fmt.Errorf("解析回放失败: %w", err)
	}

	if !gotGameStart {
		return nil, fmt.Errorf("回放中没有找到 GAME_IN_PROGRESS 状态，无法确定游戏时间零点")
	}

	if opts.Progress != nil {
		opts.Progress(StageDetecting, 92)
	}

	// 合并两个来源：PlayerResource 给账号，英雄实体给英雄名与阵营。
	for i, npc := range heroNameByPlayer {
		pl := players[i]
		if pl == nil {
			pl = &playerInfo{index: i}
			players[i] = pl
		}
		pl.heroNPC = npc
	}
	for i, team := range teamByPlayer {
		if pl := players[i]; pl != nil {
			pl.team = team
		}
	}

	target := findPlayer(players, opts.Steam32ID)
	if target == nil {
		return nil, fmt.Errorf("比赛中找不到 steam32_id=%d 的玩家", opts.Steam32ID)
	}
	if target.heroNPC == "" {
		return nil, fmt.Errorf("无法确定玩家 steam32_id=%d 的英雄", opts.Steam32ID)
	}

	toSec := func(tick uint32) float64 {
		return (float64(tick) - float64(gameStartTick)) / tickRate
	}

	// 击杀者 npc 名 -> 玩家索引（供击杀归属与目标玩家死亡判定）
	playerOf := map[string]int{}
	for i, pl := range players {
		if pl.heroNPC != "" {
			playerOf[pl.heroNPC] = i
		}
	}

	var killSecs []float64
	for _, k := range kills {
		// comma-ok：playerOf 缺失时零值 0 会与「天辉 1 号位」撞车。
		if idx, ok := playerOf[k.attacker]; ok && idx == target.index {
			killSecs = append(killSecs, toSec(k.tick))
		}
	}
	sort.Float64s(killSecs)

	// 目标玩家自己的真实死亡（连杀链在他自己死亡后重置）。
	var deathSecs []float64
	for _, d := range deaths {
		if d.victim == target.heroNPC {
			deathSecs = append(deathSecs, toSec(d.tick))
		}
	}

	events := targetMultikillEvents(multi, playerOf, target.index, toSec, killSecs, deathSecs)

	if os.Getenv("DM_DEBUG_KILLS") != "" {
		fmt.Fprintf(os.Stderr, "DEBUG gameStartTick=%d tickRate=%.6f target=%s(id=%d) kills=%v deaths=%v\n",
			gameStartTick, tickRate, target.heroNPC, target.index, killSecs, deathSecs)
		for npc, i := range playerOf {
			n := 0
			for _, k := range kills {
				if k.attacker == npc {
					n++
				}
			}
			fmt.Fprintf(os.Stderr, "DEBUG player %d %s kills=%d\n", i, npc, n)
		}
	}

	// 抢盾：Roshan 被敌对阵营击杀后，由目标玩家拾取不朽盾。
	var roshanPts, aegisPts []AegisPoint
	for _, rs := range roshans {
		roshanPts = append(roshanPts, AegisPoint{Sec: rs.sec, P1: rs.p1})
	}
	for _, ag := range aegises {
		aegisPts = append(aegisPts, AegisPoint{Sec: ag.sec, P1: ag.p1})
	}
	events = append(events, AegisSnatchEvents(roshanPts, aegisPts, target.index, int(target.team), roshanToAegisWindow)...)

	clips := BuildClips(events, tickRate, gameStartTick)

	if opts.Progress != nil {
		opts.Progress(StageDetecting, 100)
	}

	return &Highlights{
		MatchID:    opts.MatchID,
		Steam32ID:  opts.Steam32ID,
		PlayerSlot: playerSlot(target.index),
		HeroName:   target.heroNPC,
		TickRate:   int(math.Round(tickRate)),
		ReplayURL:  opts.ReplayURL,
		Clips:      clips,
	}, nil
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

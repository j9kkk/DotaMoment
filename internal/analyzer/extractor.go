package analyzer

import (
	"fmt"
	"io"
	"math"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/dotabuff/manta"
	dota "github.com/dotabuff/manta/dota"
	"github.com/j9kkk/dotamoment/internal/catalog"
)

type parseProgressReader struct {
	r        io.Reader
	total    int64
	read     int64
	lastPct  int
	lastEmit time.Time
	cb       func(stage string, pct int)
}

func (p *parseProgressReader) Read(buf []byte) (int, error) {
	n, err := p.r.Read(buf)
	if n > 0 && p.total > 0 && p.cb != nil {
		p.read += int64(n)
		pct := 5 + int(p.read*85/p.total)
		if pct > 90 {
			pct = 90
		}
		now := time.Now()
		if pct >= p.lastPct+5 || (pct > p.lastPct && now.Sub(p.lastEmit) >= 700*time.Millisecond) {
			p.lastPct = pct
			p.lastEmit = now
			p.cb(StageParsing, pct)
		}
	}
	return n, err
}

const (
	// realHeroModelSentinel 是 Source 2 中真实英雄实体的 m_hReplicatingOtherHeroModel 哨兵值（0xFFFFFF）。
	// 非 0 且非 0xFFFFFF 的值代表幻象或猴子分身等复制体。
	realHeroModelSentinel = 16777215

	// heroPosSampleMinTicks 是普通移动时两次位置采样的最小 tick 间隔（0.5s @ 30Hz）。
	heroPosSampleMinTicks = 15
	// heroPosSampleMinDist 是常规采样需满足的最小位移距离（世界单位）。
	heroPosSampleMinDist = 64.0
	// heroPosSampleJumpDist 是瞬间大位移（跳刀/传送/飞雷神）立即记录采样的阈值。
	heroPosSampleJumpDist = 250.0
	// economySampleIntervalTicks 是经济/补刀/插眼稀疏采样的最小 tick 间隔（60s @ 30Hz）。
	economySampleIntervalTicks = 1800
	// economyFinalFlushMinTicks 是对局结束时追加末条经济快照所需的最小间隔（5s @ 30Hz）。
	economyFinalFlushMinTicks = 150
)

type rawEcoSample struct {
	tick          uint32
	netWorth      int
	lastHits      int
	observerWards int
	sentryWards   int
	supportGold   int
}

type rawPosSample struct {
	tick uint32
	x, y float64
}

type rawMaxHPSample struct {
	tick  uint32
	maxHP int
}

type rawKillEntry struct {
	tick                  uint32
	attacker              string
	target                string
	inflictor             string
	longRange             bool
	visibleToAttackerTeam *bool
	attackerLevel         int
	targetLevel           int
}

type rawDamageEntry struct {
	tick                  uint32
	attacker              string
	attackerIsHero        bool
	target                string
	inflictor             string
	value                 int
	remainingHP           int
	maxHP                 int
	visibleToAttackerTeam *bool
	isCrit                bool
}

type rawHealEntry struct {
	tick       uint32
	attacker   string
	target     string
	inflictor  string
	value      int
	isHealSave bool
}

type rawCastEntry struct {
	tick       uint32
	caster     string
	ability    string
	target     string
	isItem     bool
	isUltimate bool
	isMobility bool
}

type rawModifierEntry struct {
	tick         uint32
	caster       string
	target       string
	modifier     string
	ability      string
	duration     float64
	isStun       bool
	isRoot       bool
	isSilence    bool
	isMotionCtrl bool
	isUltimate   bool
}

type rawStreakEntry struct {
	tick     uint32
	attacker string
	target   string
	streak   int
}

type rawAegisTakenEntry struct {
	tick    uint32
	heroNPC string
}

type rawHeroSaveEntry struct {
	tick    uint32
	saver   string
	target  string
	ability string
}

type rawInterruptEntry struct {
	tick        uint32
	interrupter string
	target      string
	ability     string
}

type rawSpellDodgeEntry struct {
	tick     uint32
	evader   string
	attacker string
	ability  string
}

type rawTeleportEntry struct {
	tick uint32
	hero string
	x, y float64
}

type rawBuildingKillEntry struct {
	tick       uint32
	attacker   string
	building   string
	targetTeam int
}

type rawFirstBloodEntry struct {
	tick     uint32
	attacker string
	target   string
}

type rawHPSample struct {
	tick  uint32
	hp    int
	maxHP int
	hpPct float64
}

const heroHPSampleMinTicks uint32 = 15 // ~0.5s @ 30Hz 稀疏血量采样节流

type recentDmgVis struct {
	tick uint32
	vis  bool
}

// ExtractTimeline 单遍流式解析 .dem 回放并构建与 manta 完全解耦的 MatchTimeline 事实表。
func ExtractTimeline(path string, opts Options) (*MatchTimeline, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("打开回放失败: %w", err)
	}
	defer f.Close()

	if opts.Progress != nil {
		opts.Progress(StageOpening, 0)
	}

	var src io.Reader = f
	if opts.Progress != nil {
		if st, serr := f.Stat(); serr == nil && st.Size() > 0 {
			src = &parseProgressReader{
				r:        f,
				total:    st.Size(),
				lastPct:  5,
				lastEmit: time.Now(),
				cb:       opts.Progress,
			}
		}
	}

	p, err := manta.NewStreamParser(src)
	if err != nil {
		return nil, fmt.Errorf("初始化回放解析器失败: %w", err)
	}

	var (
		tickRate      = 30.0
		gameStartTick uint32
		gotGameStart  bool
		postGameTick  uint32
		gotPostGame   bool
		playbackTicks uint32
		lastTick      uint32
		gameWinner    int
		gameMode      int
		lobbyType     int

		players             = map[int]*playerInfo{}
		heroNameByPlayer    = map[int]string{}
		teamByPlayer        = map[int]int64{}
		teamByHeroNPC       = map[string]int{}
		assistTicksByPlayer = map[int][]uint32{}

		// 实体级缓存：区分本体与幻象，避免每 tick 反复查 StringTable。
		entHeroNPC = map[int32]string{}

		// 稀疏英雄状态追踪器（最大血量、实时等级、2D 世界坐标、60s 经济/辅助采样）。
		lastMaxHP         = map[string]int{}
		curHeroLevel      = map[string]int{}
		lastPos           = map[string]rawPosSample{}
		rawPositions      = map[string][]rawPosSample{}
		rawMaxHPs         = map[string][]rawMaxHPSample{}
		lastHPSample      = map[string]rawHPSample{}
		rawHPSamples      = map[string][]rawHPSample{}
		rawUnitOwners     = map[string]map[int]bool{}
		lastEcoSampleTick = map[int]uint32{}
		latestEco         = map[int]rawEcoSample{}
		rawEcoSamples     = map[int][]rawEcoSample{}

		// 战斗日志事实收集器。
		lastDmgTick      = map[[2]string]uint32{}
		lastDmgVis       = map[[2]string]recentDmgVis{}
		critTicks        = map[critKey]bool{}
		observedUlt      = map[string]bool{}
		rawKills         []rawKillEntry
		deaths           []heroDeath
		deathInflictors  []string
		rawDamages       []rawDamageEntry
		rawHeals         []rawHealEntry
		rawCasts         []rawCastEntry
		rawModifiers     []rawModifierEntry
		multi            []multikill
		rawKillstreaks   []rawStreakEntry
		rawEndStreaks    []rawStreakEntry
		roshans          []chatEvent
		roshanDeathTicks []uint32
		aegises          []chatEvent
		rawAegisTaken    []rawAegisTakenEntry
		buybacks         []buybackRecord
		rawHeroSaves     []rawHeroSaveEntry
		rawInterrupts    []rawInterruptEntry
		rawSpellDodges   []rawSpellDodgeEntry
		rawSpellAbsorbs  []rawSpellDodgeEntry
		rawTeleports     []rawTeleportEntry
		rawBuildingKills []rawBuildingKillEntry
		rawFirstBlood    *rawFirstBloodEntry
	)

	p.Callbacks.OnCDemoFileInfo(func(m *dota.CDemoFileInfo) error {
		if t := float64(m.GetPlaybackTime()); t > 0 && m.GetPlaybackTicks() > 0 {
			tickRate = float64(m.GetPlaybackTicks()) / t
		}
		if ticks := m.GetPlaybackTicks(); ticks > 0 {
			playbackTicks = uint32(ticks)
		}
		if w := int(m.GetGameInfo().GetDota().GetGameWinner()); w == TeamRadiant || w == TeamDire {
			gameWinner = w
		}
		if gm := int(m.GetGameInfo().GetDota().GetGameMode()); gm > 0 {
			gameMode = gm
		}
		return nil
	})

	p.OnEntity(func(e *manta.Entity, op manta.EntityOp) error {
		if p.Tick > lastTick {
			lastTick = p.Tick
		}
		switch cn := e.GetClassName(); {
		case cn == "CDOTA_PlayerResource":
			for i := 0; i < 10; i++ {
				base := fmt.Sprintf("m_vecPlayerData.%04d.", i)
				if sid, ok := e.GetUint64(base + "m_iPlayerSteamID"); ok && sid > SteamIDBase {
					pl := getOrCreatePlayer(players, i)
					pl.steam32 = int64(sid - SteamIDBase)
				}
				tBase := fmt.Sprintf("m_vecPlayerTeamData.%04d.", i)
				if k, ok := asInt(e.Get(tBase + "m_iKills")); ok && k >= 0 {
					pl := getOrCreatePlayer(players, i)
					pl.hasPRStats = true
					if int(k) > pl.prKills {
						pl.prKills = int(k)
					}
				}
				if d, ok := asInt(e.Get(tBase + "m_iDeaths")); ok && d >= 0 {
					pl := getOrCreatePlayer(players, i)
					pl.hasPRStats = true
					if int(d) > pl.prDeaths {
						pl.prDeaths = int(d)
					}
				}
				if a, ok := asInt(e.Get(tBase + "m_iAssists")); ok && a >= 0 {
					pl := getOrCreatePlayer(players, i)
					pl.hasPRStats = true
					if int(a) > pl.prAssists {
						for step := pl.prAssists; step < int(a); step++ {
							assistTicksByPlayer[i] = append(assistTicksByPlayer[i], p.Tick)
						}
						pl.prAssists = int(a)
					}
				}
			}
		case cn == "CDOTAGamerulesProxy":
			if w, ok := asInt(e.Get("dota_gamerules_data.m_nGameWinner")); ok && (w == TeamRadiant || w == TeamDire) {
				gameWinner = int(w)
			}
			if gm, ok := asInt(e.Get("dota_gamerules_data.m_iGameMode")); ok && gm > 0 {
				gameMode = int(gm)
			} else if gm, ok := asInt(e.Get("m_pGameRules.m_iGameMode")); ok && gm > 0 {
				gameMode = int(gm)
			}
			if lt, ok := asInt(e.Get("dota_gamerules_data.m_iLobbyType")); ok && lt > 0 {
				lobbyType = int(lt)
			}
		case cn == "CDOTA_DataRadiant", cn == "CDOTA_DataDire":
			if !gotGameStart {
				break
			}
			offset := 0
			if cn == "CDOTA_DataDire" {
				offset = 5
			}
			for localIdx := 0; localIdx < 5; localIdx++ {
				pIdx := offset + localIdx
				base := fmt.Sprintf("m_vecDataTeam.%04d.", localIdx)
				nw, okNW := asInt(e.Get(base + "m_iNetWorth"))
				lh, okLH := asInt(e.Get(base + "m_iLastHitCount"))
				if !okNW && !okLH {
					continue
				}
				obs, _ := asInt(e.Get(base + "m_iObserverWardsPlaced"))
				sen, _ := asInt(e.Get(base + "m_iSentryWardsPlaced"))
				supGold, _ := asInt(e.Get(base + "m_iGoldSpentOnSupport"))
				s := rawEcoSample{
					tick:          p.Tick,
					netWorth:      int(nw),
					lastHits:      int(lh),
					observerWards: int(obs),
					sentryWards:   int(sen),
					supportGold:   int(supGold),
				}
				latestEco[pIdx] = s
				lastT, hasLast := lastEcoSampleTick[pIdx]
				if !hasLast || (p.Tick >= lastT && p.Tick-lastT >= economySampleIntervalTicks) {
					lastEcoSampleTick[pIdx] = p.Tick
					rawEcoSamples[pIdx] = append(rawEcoSamples[pIdx], s)
				}
			}
		case strings.HasPrefix(cn, "CDOTA_Unit_Hero"):
			idx := e.GetIndex()
			if op.Flag(manta.EntityOpDeleted) {
				delete(entHeroNPC, idx)
				return nil
			}
			// 过滤幻象与分身：真实英雄的 m_hReplicatingOtherHeroModel 为 0 或 0xFFFFFF (16777215)。
			if isHeroIllusionEntity(e) {
				delete(entHeroNPC, idx)
				return nil
			}

			npc := entHeroNPC[idx]
			if npc == "" {
				pid, ok := e.GetUint32("m_iPlayerID")
				if !ok {
					return nil
				}
				npc = heroNPCName(p, e)
				if npc == "" {
					return nil
				}
				pIdx := int(pid) / 2
				if pIdx < 0 || pIdx > 9 {
					return nil
				}
				entHeroNPC[idx] = npc
				if _, ok := heroNameByPlayer[pIdx]; !ok {
					heroNameByPlayer[pIdx] = npc
				}
				if team, ok := e.GetUint32("m_iTeamNum"); ok && int64(team) != 0 {
					teamByPlayer[pIdx] = int64(team)
					teamByHeroNPC[npc] = int(team)
				}
			}

			// 追踪最大血量与低血量/大幅变动时的稀疏当前血量采样（供丝血逃生/极限救人查询）。
			if maxHP, ok := asInt(e.Get("m_iMaxHealth")); ok && maxHP > 0 {
				if int(maxHP) != lastMaxHP[npc] {
					lastMaxHP[npc] = int(maxHP)
					rawMaxHPs[npc] = append(rawMaxHPs[npc], rawMaxHPSample{tick: p.Tick, maxHP: int(maxHP)})
				}
				if hp, okHP := asInt(e.Get("m_iHealth")); okHP && hp >= 0 {
					pct := float64(hp) / float64(maxHP)
					prev, hasPrev := lastHPSample[npc]
					delta := math.Abs(pct - prev.hpPct)
					if !hasPrev || (p.Tick >= prev.tick+heroHPSampleMinTicks && (pct <= 0.25 || delta >= 0.15)) {
						s := rawHPSample{tick: p.Tick, hp: int(hp), maxHP: int(maxHP), hpPct: pct}
						lastHPSample[npc] = s
						rawHPSamples[npc] = append(rawHPSamples[npc], s)
					}
				}
			}

			// 追踪当前英雄等级（现代 Dota 2 回放 CombatLog 的 attacker/target_hero_level 常为 0）。
			if lvl, ok := asInt(e.Get("m_iCurrentLevel")); ok && lvl > 0 {
				curHeroLevel[npc] = int(lvl)
			}

			// 稀疏追踪 2D 世界坐标：pos = float64(cell)*128.0 + float64(vec)。
			if x, y, ok := readEntityPos2D(e); ok {
				prev, hasPrev := lastPos[npc]
				if !hasPrev {
					s := rawPosSample{tick: p.Tick, x: x, y: y}
					lastPos[npc] = s
					rawPositions[npc] = append(rawPositions[npc], s)
				} else {
					dist := math.Hypot(x-prev.x, y-prev.y)
					if dist >= heroPosSampleJumpDist || (p.Tick >= prev.tick+heroPosSampleMinTicks && dist >= heroPosSampleMinDist) {
						s := rawPosSample{tick: p.Tick, x: x, y: y}
						lastPos[npc] = s
						rawPositions[npc] = append(rawPositions[npc], s)
					}
				}
			}
		case strings.HasPrefix(cn, "CDOTA_") &&
			!strings.HasPrefix(cn, "CDOTA_Unit_Hero_") &&
			!strings.HasPrefix(cn, "CDOTA_Ability_") &&
			!strings.HasPrefix(cn, "CDOTA_Item_") &&
			!op.Flag(manta.EntityOpDeleted):
			// 记录非英雄召唤物/守卫/小熊/幻灵等的归属玩家索引（Source 2 EntityNames + m_nPlayerOwnerID / m_hOwnerNPC）。
			if idx, okIdx := e.GetInt32("m_pEntity.m_nameStringTableIndex"); okIdx && idx >= 0 {
				if unitName, okName := p.LookupStringByIndex("EntityNames", idx); okName && isTrackableOwnedUnit(unitName) {
					pIdx := -1
					if pid, okPID := asInt(e.Get("m_nPlayerOwnerID")); okPID && pid >= 0 && pid%2 == 0 {
						cand := int(pid) / 2
						if cand >= 0 && cand <= 9 {
							pIdx = cand
						}
					} else if pid2, okPID2 := asInt(e.Get("m_iPlayerOwnerID")); okPID2 && pid2 >= 0 && pid2%2 == 0 {
						cand := int(pid2) / 2
						if cand >= 0 && cand <= 9 {
							pIdx = cand
						}
					}
					if pIdx < 0 {
						if hOwner, okH := e.GetUint64("m_hOwnerNPC"); okH && hOwner != 0 && hOwner != 16777215 {
							if oe := p.FindEntityByHandle(hOwner); oe != nil {
								if pid, okPID := asInt(oe.Get("m_nPlayerOwnerID")); okPID && pid >= 0 && pid%2 == 0 {
									cand := int(pid) / 2
									if cand >= 0 && cand <= 9 {
										pIdx = cand
									}
								}
							}
						}
					}
					if pIdx >= 0 {
						if rawUnitOwners[unitName] == nil {
							rawUnitOwners[unitName] = map[int]bool{}
						}
						rawUnitOwners[unitName][pIdx] = true
					}
				}
			}
		}
		return nil
	})

	lookupName := func(idx uint32) string {
		if idx == 0 {
			return ""
		}
		s, _ := p.LookupStringByIndex("CombatLogNames", int32(idx))
		return s
	}

	resolveVisForAttacker := func(m *dota.CMsgDOTACombatLogEntry, attackerNPC string) *bool {
		attTeam := int(m.GetAttackerTeam())
		if attTeam != TeamRadiant && attTeam != TeamDire {
			attTeam = teamByHeroNPC[attackerNPC]
		}
		switch attTeam {
		case TeamRadiant:
			if m.IsVisibleRadiant != nil {
				v := m.GetIsVisibleRadiant()
				return &v
			}
		case TeamDire:
			if m.IsVisibleDire != nil {
				v := m.GetIsVisibleDire()
				return &v
			}
		}
		return nil
	}

	p.Callbacks.OnCMsgDOTACombatLogEntry(func(m *dota.CMsgDOTACombatLogEntry) error {
		if p.Tick > lastTick {
			lastTick = p.Tick
		}

		// 若任意战斗日志条目携带 spell_evaded=true，记录技能躲避。
		if m.GetSpellEvaded() && m.GetIsTargetHero() && !m.GetIsTargetIllusion() {
			rawSpellDodges = append(rawSpellDodges, rawSpellDodgeEntry{
				tick:     p.Tick,
				evader:   lookupName(m.GetTargetName()),
				attacker: lookupName(m.GetAttackerName()),
				ability:  lookupName(m.GetInflictorName()),
			})
		}

		switch m.GetType() {
		case dota.DOTA_COMBATLOG_TYPES_DOTA_COMBATLOG_GAME_STATE:
			if !gotGameStart && m.GetValue() == uint32(dota.DOTA_GameState_DOTA_GAMERULES_STATE_GAME_IN_PROGRESS) {
				gameStartTick = p.Tick
				gotGameStart = true
			}
			if !gotPostGame && m.GetValue() == uint32(dota.DOTA_GameState_DOTA_GAMERULES_STATE_POST_GAME) {
				postGameTick = p.Tick
				gotPostGame = true
			}

		case dota.DOTA_COMBATLOG_TYPES_DOTA_COMBATLOG_CRITICAL_DAMAGE:
			if m.GetIsTargetHero() && !m.GetIsTargetIllusion() {
				att := lookupName(m.GetAttackerName())
				tgt := lookupName(m.GetTargetName())
				if att != "" && tgt != "" {
					critTicks[critKey{tick: p.Tick, attacker: att, target: tgt}] = true
				}
			}

		case dota.DOTA_COMBATLOG_TYPES_DOTA_COMBATLOG_DAMAGE:
			if !m.GetIsTargetHero() || m.GetIsTargetIllusion() || m.GetValue() == 0 {
				return nil
			}
			tgt := lookupName(m.GetTargetName())
			if tgt == "" {
				return nil
			}
			att := lookupName(m.GetAttackerName())
			inflictor := lookupName(m.GetInflictorName())
			if m.GetIsUltimateAbility() && inflictor != "" {
				observedUlt[inflictor] = true
			}
			vis := resolveVisForAttacker(m, att)
			isCrit := critTicks[critKey{tick: p.Tick, attacker: att, target: tgt}]
			rawDamages = append(rawDamages, rawDamageEntry{
				tick:                  p.Tick,
				attacker:              att,
				attackerIsHero:        m.GetIsAttackerHero(),
				target:                tgt,
				inflictor:             inflictor,
				value:                 int(m.GetValue()),
				remainingHP:           int(m.GetHealth()),
				maxHP:                 lastMaxHP[tgt],
				visibleToAttackerTeam: vis,
				isCrit:                isCrit,
			})
			if m.GetIsAttackerHero() && att != "" && att != tgt {
				pair := [2]string{att, tgt}
				lastDmgTick[pair] = p.Tick
				if vis != nil {
					lastDmgVis[pair] = recentDmgVis{tick: p.Tick, vis: *vis}
				}
			}

		case dota.DOTA_COMBATLOG_TYPES_DOTA_COMBATLOG_HEAL:
			if !m.GetIsTargetHero() || m.GetIsTargetIllusion() || m.GetValue() == 0 || m.GetHealFromRegen() {
				return nil
			}
			tgt := lookupName(m.GetTargetName())
			if tgt == "" {
				return nil
			}
			inflictor := lookupName(m.GetInflictorName())
			if m.GetIsUltimateAbility() && inflictor != "" {
				observedUlt[inflictor] = true
			}
			rawHeals = append(rawHeals, rawHealEntry{
				tick:       p.Tick,
				attacker:   lookupName(m.GetAttackerName()),
				target:     tgt,
				inflictor:  inflictor,
				value:      int(m.GetValue()),
				isHealSave: m.GetIsHealSave(),
			})

		case dota.DOTA_COMBATLOG_TYPES_DOTA_COMBATLOG_ABILITY, dota.DOTA_COMBATLOG_TYPES_DOTA_COMBATLOG_ITEM:
			if !m.GetIsAttackerHero() || m.GetIsAttackerIllusion() {
				return nil
			}
			caster := lookupName(m.GetAttackerName())
			ability := lookupName(m.GetInflictorName())
			if caster == "" || ability == "" {
				return nil
			}
			isItem := m.GetType() == dota.DOTA_COMBATLOG_TYPES_DOTA_COMBATLOG_ITEM
			isUlt := m.GetIsUltimateAbility() || catalog.Default().IsKnownUltimate(ability)
			rawCasts = append(rawCasts, rawCastEntry{
				tick:       p.Tick,
				caster:     caster,
				ability:    ability,
				target:     lookupName(m.GetTargetName()),
				isItem:     isItem,
				isUltimate: isUlt,
				isMobility: IsMobilityAbility(ability),
			})

		case dota.DOTA_COMBATLOG_TYPES_DOTA_COMBATLOG_MODIFIER_ADD:
			if !m.GetIsTargetHero() || m.GetIsTargetIllusion() {
				return nil
			}
			isStun := m.GetStunDuration() > 0
			isRoot := m.GetRootModifier()
			isSilence := m.GetSilenceModifier()
			isMotion := m.GetMotionControllerModifier()
			isUlt := m.GetIsUltimateAbility()
			// 过滤非关键隐藏被动状态以控制内存；保留全部控制/位移/大招及英雄主动施加的可见状态。
			if !isStun && !isRoot && !isSilence && !isMotion && !isUlt {
				if m.GetHiddenModifier() || m.GetModifierHidden() || !m.GetIsAttackerHero() {
					return nil
				}
			}
			tgt := lookupName(m.GetTargetName())
			mod := lookupName(m.GetInflictorName())
			if tgt == "" || mod == "" {
				return nil
			}
			ability := lookupName(m.GetModifierAbility())
			if !isUlt && catalog.Default().IsKnownUltimate(ability) {
				isUlt = true
			}
			dur := float64(m.GetModifierDuration())
			if dur <= 0 && m.GetStunDuration() > 0 {
				dur = float64(m.GetStunDuration())
			}
			rawModifiers = append(rawModifiers, rawModifierEntry{
				tick:         p.Tick,
				caster:       lookupName(m.GetAttackerName()),
				target:       tgt,
				modifier:     mod,
				ability:      ability,
				duration:     dur,
				isStun:       isStun,
				isRoot:       isRoot,
				isSilence:    isSilence,
				isMotionCtrl: isMotion,
				isUltimate:   isUlt,
			})

		case dota.DOTA_COMBATLOG_TYPES_DOTA_COMBATLOG_DEATH:
			tgt := lookupName(m.GetTargetName())
			if tgt == "npc_dota_roshan" {
				roshanDeathTicks = append(roshanDeathTicks, p.Tick)
				return nil
			}
			if !m.GetIsTargetHero() || m.GetIsTargetIllusion() || tgt == "" {
				return nil
			}
			att := ""
			if m.GetIsAttackerHero() {
				att = lookupName(m.GetAttackerName())
			}
			inflictor := lookupName(m.GetInflictorName())
			if m.GetIsUltimateAbility() && inflictor != "" {
				observedUlt[inflictor] = true
			}
			var assistPlayers []int
			for _, ap := range m.GetAssistPlayers() {
				idx := int(ap)
				if idx >= 128 {
					idx = PlayerSlotToIndex(idx)
				}
				if idx >= 0 && idx < 10 {
					assistPlayers = append(assistPlayers, idx)
				}
			}
			var dmgBy map[string]uint32
			for pair, dt := range lastDmgTick {
				if pair[1] == tgt && dt <= p.Tick {
					if dmgBy == nil {
						dmgBy = make(map[string]uint32)
					}
					dmgBy[pair[0]] = dt
				}
			}
			if !m.GetWillReincarnate() {
				for pair := range lastDmgTick {
					if pair[1] == tgt {
						delete(lastDmgTick, pair)
					}
				}
			}

			deaths = append(deaths, heroDeath{
				tick:            p.Tick,
				victim:          tgt,
				attacker:        att,
				willReincarnate: m.GetWillReincarnate(),
				assistPlayers:   assistPlayers,
				damagedBy:       dmgBy,
			})
			deathInflictors = append(deathInflictors, inflictor)

			if !m.GetIsAttackerHero() || m.GetWillReincarnate() || att == "" {
				return nil
			}
			attLvl := int(m.GetAttackerHeroLevel())
			if attLvl == 0 {
				attLvl = curHeroLevel[att]
			}
			tgtLvl := int(m.GetTargetHeroLevel())
			if tgtLvl == 0 {
				tgtLvl = curHeroLevel[tgt]
			}
			// 现代 Dota 2 在 DEATH 条目上将双阵营可见性均设为 true；优先使用同击杀最后一击 DAMAGE 的真实可见性。
			var killVis *bool
			if rv, ok := lastDmgVis[[2]string{att, tgt}]; ok && p.Tick >= rv.tick && p.Tick-rv.tick <= 15 {
				v := rv.vis
				killVis = &v
			}
			rawKills = append(rawKills, rawKillEntry{
				tick:                  p.Tick,
				attacker:              att,
				target:                tgt,
				inflictor:             inflictor,
				longRange:             m.GetLongRangeKill(),
				visibleToAttackerTeam: killVis,
				attackerLevel:         attLvl,
				targetLevel:           tgtLvl,
			})

		case dota.DOTA_COMBATLOG_TYPES_DOTA_COMBATLOG_BUYBACK:
			if idx, ok := normalizePlayerIndex(int(m.GetValue())); ok {
				buybacks = append(buybacks, buybackRecord{playerIdx: idx, tick: p.Tick})
			}

		case dota.DOTA_COMBATLOG_TYPES_DOTA_COMBATLOG_MULTIKILL:
			att := lookupName(m.GetAttackerName())
			if att != "" {
				multi = append(multi, multikill{tick: p.Tick, attacker: att, count: int(m.GetValue())})
			}

		case dota.DOTA_COMBATLOG_TYPES_DOTA_COMBATLOG_KILLSTREAK:
			att := lookupName(m.GetAttackerName())
			if att != "" {
				rawKillstreaks = append(rawKillstreaks, rawStreakEntry{
					tick:     p.Tick,
					attacker: att,
					target:   lookupName(m.GetTargetName()),
					streak:   int(m.GetValue()),
				})
			}

		case dota.DOTA_COMBATLOG_TYPES_DOTA_COMBATLOG_END_KILLSTREAK:
			att := lookupName(m.GetAttackerName())
			if att != "" {
				rawEndStreaks = append(rawEndStreaks, rawStreakEntry{
					tick:     p.Tick,
					attacker: att,
					target:   lookupName(m.GetTargetName()),
					streak:   int(m.GetValue()),
				})
			}

		case dota.DOTA_COMBATLOG_TYPES_DOTA_COMBATLOG_AEGIS_TAKEN:
			hero := lookupName(m.GetAttackerName())
			if hero == "" {
				hero = lookupName(m.GetTargetName())
			}
			if hero != "" {
				rawAegisTaken = append(rawAegisTaken, rawAegisTakenEntry{tick: p.Tick, heroNPC: hero})
			}

		case dota.DOTA_COMBATLOG_TYPES_DOTA_COMBATLOG_HERO_SAVED:
			rawHeroSaves = append(rawHeroSaves, rawHeroSaveEntry{
				tick:    p.Tick,
				saver:   lookupName(m.GetAttackerName()),
				target:  lookupName(m.GetTargetName()),
				ability: lookupName(m.GetInflictorName()),
			})

		case dota.DOTA_COMBATLOG_TYPES_DOTA_COMBATLOG_INTERRUPT_CHANNEL:
			rawInterrupts = append(rawInterrupts, rawInterruptEntry{
				tick:        p.Tick,
				interrupter: lookupName(m.GetAttackerName()),
				target:      lookupName(m.GetTargetName()),
				ability:     lookupName(m.GetInflictorName()),
			})

		case dota.DOTA_COMBATLOG_TYPES_DOTA_COMBATLOG_SPELL_ABSORB:
			if m.GetIsTargetHero() && !m.GetIsTargetIllusion() {
				entry := rawSpellDodgeEntry{
					tick:     p.Tick,
					evader:   lookupName(m.GetTargetName()),
					attacker: lookupName(m.GetAttackerName()),
					ability:  lookupName(m.GetInflictorName()),
				}
				rawSpellDodges = append(rawSpellDodges, entry)
				rawSpellAbsorbs = append(rawSpellAbsorbs, entry)
			}

		case dota.DOTA_COMBATLOG_TYPES_DOTA_COMBATLOG_UNIT_TELEPORTED:
			if m.GetIsTargetHero() && !m.GetIsTargetIllusion() {
				hero := lookupName(m.GetTargetName())
				if hero == "" {
					hero = lookupName(m.GetAttackerName())
				}
				if hero != "" {
					rawTeleports = append(rawTeleports, rawTeleportEntry{
						tick: p.Tick,
						hero: hero,
						x:    float64(m.GetLocationX()),
						y:    float64(m.GetLocationY()),
					})
				}
			}

		case dota.DOTA_COMBATLOG_TYPES_DOTA_COMBATLOG_TEAM_BUILDING_KILL:
			rawBuildingKills = append(rawBuildingKills, rawBuildingKillEntry{
				tick:       p.Tick,
				attacker:   lookupName(m.GetAttackerName()),
				building:   lookupName(m.GetTargetName()),
				targetTeam: int(m.GetTargetTeam()),
			})

		case dota.DOTA_COMBATLOG_TYPES_DOTA_COMBATLOG_FIRST_BLOOD:
			if rawFirstBlood == nil {
				rawFirstBlood = &rawFirstBloodEntry{
					tick:     p.Tick,
					attacker: lookupName(m.GetAttackerName()),
					target:   lookupName(m.GetTargetName()),
				}
			}
		}
		return nil
	})

	p.Callbacks.OnCDOTAUserMsg_ChatEvent(func(m *dota.CDOTAUserMsg_ChatEvent) error {
		switch m.GetType() {
		case dota.DOTA_CHAT_MESSAGE_CHAT_MESSAGE_ROSHAN_KILL:
			roshans = append(roshans, chatEvent{p1: int(m.GetPlayerid_1()), sec: float64(m.GetTime())})
		case dota.DOTA_CHAT_MESSAGE_CHAT_MESSAGE_AEGIS:
			pick := int(m.GetPlayerid_1())
			if pick >= 128 {
				pick = PlayerSlotToIndex(pick)
			}
			aegises = append(aegises, chatEvent{p1: pick, sec: float64(m.GetTime())})
		case dota.DOTA_CHAT_MESSAGE_CHAT_MESSAGE_BUYBACK:
			if idx, ok := normalizePlayerIndex(int(m.GetPlayerid_1())); ok {
				buybacks = append(buybacks, buybackRecord{
					playerIdx: idx,
					tick:      p.Tick,
					chatSec:   float64(m.GetTime()),
				})
			}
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

	// 合并玩家账号、英雄名与阵营。
	for i, npc := range heroNameByPlayer {
		pl := getOrCreatePlayer(players, i)
		pl.heroNPC = npc
	}
	for i, team := range teamByPlayer {
		if pl := players[i]; pl != nil {
			pl.team = team
		}
	}
	for i, pl := range players {
		if pl.team == 0 {
			pl.team = int64(TeamOfIndex(i))
		}
	}

	targetInfo := findPlayer(players, opts.Steam32ID)
	if targetInfo == nil {
		return nil, fmt.Errorf("比赛中找不到 steam32_id=%d 的玩家", opts.Steam32ID)
	}
	if targetInfo.heroNPC == "" {
		return nil, fmt.Errorf("无法确定玩家 steam32_id=%d 的英雄", opts.Steam32ID)
	}

	toSec := func(tick uint32) float64 {
		return (float64(tick) - float64(gameStartTick)) / tickRate
	}

	playerOf := map[string]int{}
	tlPlayers := make(map[int]*Player, len(players))
	for i, pl := range players {
		if pl.heroNPC != "" {
			playerOf[pl.heroNPC] = i
		}
		tlPlayers[i] = &Player{
			Index:      pl.index,
			Slot:       playerSlot(pl.index),
			Steam32:    pl.steam32,
			Team:       int(pl.team),
			HeroNPC:    pl.heroNPC,
			HasPRStats: pl.hasPRStats,
			PRKills:    pl.prKills,
			PRDeaths:   pl.prDeaths,
			PRAssists:  pl.prAssists,
		}
	}

	durationSec := resolveMatchDurationSec(gameStartTick, postGameTick, gotPostGame, playbackTicks, lastTick, tickRate)
	enemyDeaths, combatAssists := extractEnemyDeathsAndAssists(
		deaths, players, playerOf, targetInfo, assistTicksByPlayer[targetInfo.index], toSec,
	)

	tl := &MatchTimeline{
		MatchID:         opts.MatchID,
		TickRate:        tickRate,
		GameStartTick:   gameStartTick,
		DurationSec:     durationSec,
		Winner:          gameWinner,
		GameMode:        gameMode,
		LobbyType:       lobbyType,
		Target:          tlPlayers[targetInfo.index],
		Players:         tlPlayers,
		PlayerOfNPC:     playerOf,
		EnemyDeaths:     enemyDeaths,
		HeroPositions:   make(map[string][]HeroPosSample, len(rawPositions)),
		HeroMaxHPs:      make(map[string][]HeroMaxHPSample, len(rawMaxHPs)),
		HeroHPSamples:   make(map[string][]HeroHPSample, len(rawHPSamples)),
		NetWorthSamples: make(map[int][]PlayerEconomySample, len(rawEcoSamples)),
		UnitOwners:      make(map[string]string, len(rawUnitOwners)),
	}
	// 仅对本局内归属唯一玩家的专属单位写入 UnitOwners，避免多玩家共享通用实体被误归属。
	for unitName, ownerSet := range rawUnitOwners {
		if len(ownerSet) != 1 {
			continue
		}
		for pIdx := range ownerSet {
			if pl := tlPlayers[pIdx]; pl != nil && pl.HeroNPC != "" {
				tl.UnitOwners[unitName] = pl.HeroNPC
			}
		}
	}
	for hero, samples := range rawHPSamples {
		out := make([]HeroHPSample, len(samples))
		for i, s := range samples {
			out[i] = HeroHPSample{Sec: toSec(s.tick), HP: s.hp, MaxHP: s.maxHP, HPPct: s.hpPct}
		}
		sort.SliceStable(out, func(i, j int) bool { return out[i].Sec < out[j].Sec })
		tl.HeroHPSamples[hero] = out
	}

	// 写入 60s 稀疏经济/辅助采样，并补齐对局结束时的最终经济快照。
	for pIdx, lastS := range latestEco {
		samples := rawEcoSamples[pIdx]
		if len(samples) == 0 || (lastS.tick > samples[len(samples)-1].tick && lastS.tick-samples[len(samples)-1].tick >= economyFinalFlushMinTicks) {
			samples = append(samples, lastS)
		}
		out := make([]PlayerEconomySample, len(samples))
		for i, s := range samples {
			out[i] = PlayerEconomySample{
				Sec:           toSec(s.tick),
				NetWorth:      s.netWorth,
				LastHits:      s.lastHits,
				ObserverWards: s.observerWards,
				SentryWards:   s.sentryWards,
				SupportGold:   s.supportGold,
			}
		}
		sort.SliceStable(out, func(i, j int) bool { return out[i].Sec < out[j].Sec })
		tl.NetWorthSamples[pIdx] = out
	}

	// 转换稀疏英雄位置与最大血量轨迹（供后续 DistanceBetween / HeroMaxHPAt 查询）。
	for hero, samples := range rawPositions {
		out := make([]HeroPosSample, len(samples))
		for i, s := range samples {
			out[i] = HeroPosSample{Sec: toSec(s.tick), X: s.x, Y: s.y}
		}
		sort.SliceStable(out, func(i, j int) bool { return out[i].Sec < out[j].Sec })
		tl.HeroPositions[hero] = out
	}
	for hero, samples := range rawMaxHPs {
		out := make([]HeroMaxHPSample, len(samples))
		for i, s := range samples {
			out[i] = HeroMaxHPSample{Sec: toSec(s.tick), MaxHP: s.maxHP}
		}
		sort.SliceStable(out, func(i, j int) bool { return out[i].Sec < out[j].Sec })
		tl.HeroMaxHPs[hero] = out
	}
	// 临时标记 positions/maxHP 已排序以便下方填充距离与血量占比时使用快速路径。
	tl.sorted = true

	// 填充 Kills（附带 TargetSlot 与实体追踪 2D 距离）。
	targetKillsCount := 0
	tl.Kills = make([]KillRecord, 0, len(rawKills))
	for _, k := range rawKills {
		sec := toSec(k.tick)
		if idx, ok := playerOf[k.attacker]; ok && idx == targetInfo.index {
			targetKillsCount++
		}
		dist := 0.0
		if d, ok := tl.DistanceBetween(k.attacker, k.target, sec); ok {
			dist = d
		}
		tl.Kills = append(tl.Kills, KillRecord{
			Sec:                   sec,
			Attacker:              k.attacker,
			Target:                k.target,
			TargetSlot:            tl.SlotOfNPC(k.target),
			Inflictor:             k.inflictor,
			LongRange:             k.longRange,
			VisibleToAttackerTeam: k.visibleToAttackerTeam,
			AttackerLevel:         k.attackerLevel,
			TargetLevel:           k.targetLevel,
			Distance:              dist,
		})
	}

	// 填充 Deaths 并关联 enemyDeaths 的参与标记。
	targetRealDeathsCount := 0
	enemyDeathIdx := 0
	tl.Deaths = make([]DeathRecord, 0, len(deaths))
	for i, d := range deaths {
		sec := toSec(d.tick)
		if d.victim == targetInfo.heroNPC && !d.willReincarnate {
			targetRealDeathsCount++
		}
		part := false
		killed := false
		if !d.willReincarnate && tl.IsEnemy(d.victim) && enemyDeathIdx < len(enemyDeaths) {
			part = enemyDeaths[enemyDeathIdx].TargetParticipated
			killed = enemyDeaths[enemyDeathIdx].TargetKilled
			enemyDeathIdx++
		}
		inflictor := ""
		if i < len(deathInflictors) {
			inflictor = deathInflictors[i]
		}
		tl.Deaths = append(tl.Deaths, DeathRecord{
			Sec:                sec,
			Victim:             d.victim,
			VictimSlot:         tl.SlotOfNPC(d.victim),
			Attacker:           d.attacker,
			Inflictor:          inflictor,
			WillReincarnate:    d.willReincarnate,
			AssistPlayers:      d.assistPlayers,
			TargetParticipated: part,
			TargetKilled:       killed,
		})
	}

	tl.KillsCount, tl.DeathsCount, tl.AssistsCount = resolvePlayerKDA(
		targetInfo, targetKillsCount, targetRealDeathsCount, combatAssists,
	)

	// 填充 Damages（补齐 MaxHP、HPPct 及同 tick 暴击回填）。
	tl.Damages = make([]DamageRecord, 0, len(rawDamages))
	for _, d := range rawDamages {
		sec := toSec(d.tick)
		maxHP := d.maxHP
		if maxHP <= 0 {
			if mh, ok := tl.HeroMaxHPAt(d.target, sec); ok {
				maxHP = mh
			}
		}
		hpPct := 0.0
		if maxHP > 0 && d.remainingHP >= 0 {
			hpPct = float64(d.remainingHP) / float64(maxHP)
			if hpPct > 1.0 {
				hpPct = 1.0
			}
		}
		isCrit := d.isCrit || critTicks[critKey{tick: d.tick, attacker: d.attacker, target: d.target}]
		tl.Damages = append(tl.Damages, DamageRecord{
			Sec:                   sec,
			Attacker:              d.attacker,
			AttackerIsHero:        d.attackerIsHero,
			Target:                d.target,
			Inflictor:             d.inflictor,
			Value:                 d.value,
			RemainingHP:           d.remainingHP,
			MaxHP:                 maxHP,
			HPPct:                 hpPct,
			VisibleToAttackerTeam: d.visibleToAttackerTeam,
			IsCrit:                isCrit,
		})
	}

	// 填充 Heals。
	tl.Heals = make([]HealRecord, 0, len(rawHeals))
	for _, h := range rawHeals {
		tl.Heals = append(tl.Heals, HealRecord{
			Sec:        toSec(h.tick),
			Attacker:   h.attacker,
			Target:     h.target,
			Inflictor:  h.inflictor,
			Value:      h.value,
			IsHealSave: h.isHealSave,
		})
	}

	// 填充 Casts（利用同局观测到的大招技能回填 IsUltimate）。
	tl.Casts = make([]CastRecord, 0, len(rawCasts))
	for _, c := range rawCasts {
		tl.Casts = append(tl.Casts, CastRecord{
			Sec:        toSec(c.tick),
			Caster:     c.caster,
			Ability:    c.ability,
			Target:     c.target,
			IsItem:     c.isItem,
			IsUltimate: c.isUltimate || observedUlt[c.ability],
			IsMobility: c.isMobility,
		})
	}

	// 填充 Modifiers（同样回填 IsUltimate）。
	tl.Modifiers = make([]ModifierRecord, 0, len(rawModifiers))
	for _, mod := range rawModifiers {
		tl.Modifiers = append(tl.Modifiers, ModifierRecord{
			Sec:          toSec(mod.tick),
			Caster:       mod.caster,
			Target:       mod.target,
			Modifier:     mod.modifier,
			Ability:      mod.ability,
			Duration:     mod.duration,
			IsStun:       mod.isStun,
			IsRoot:       mod.isRoot,
			IsSilence:    mod.isSilence,
			IsMotionCtrl: mod.isMotionCtrl,
			IsUltimate:   mod.isUltimate || observedUlt[mod.ability],
		})
	}

	// 填充 Multikills / Killstreaks / EndKillstreaks。
	tl.Multikills = make([]MultikillRecord, 0, len(multi))
	for _, mk := range multi {
		tl.Multikills = append(tl.Multikills, MultikillRecord{
			Sec:      toSec(mk.tick),
			Attacker: mk.attacker,
			Count:    mk.count,
		})
	}
	tl.Killstreaks = make([]StreakEvent, 0, len(rawKillstreaks))
	for _, ks := range rawKillstreaks {
		tl.Killstreaks = append(tl.Killstreaks, StreakEvent{
			Sec:      toSec(ks.tick),
			Attacker: ks.attacker,
			Target:   ks.target,
			Streak:   ks.streak,
		})
	}
	tl.EndKillstreaks = make([]StreakEvent, 0, len(rawEndStreaks))
	for _, es := range rawEndStreaks {
		tl.EndKillstreaks = append(tl.EndKillstreaks, StreakEvent{
			Sec:      toSec(es.tick),
			Attacker: es.attacker,
			Target:   es.target,
			Streak:   es.streak,
		})
	}

	// 融合 Roshan 击杀（ChatEvent 保留击杀阵营 + CombatLog Roshan 死亡兜底）。
	tl.Roshans = make([]RoshanRecord, 0, len(roshans)+len(roshanDeathTicks))
	for _, rs := range roshans {
		tl.Roshans = append(tl.Roshans, RoshanRecord{
			Sec:        rs.sec,
			KillerTeam: rs.p1,
			FromChat:   true,
		})
	}
	for _, rt := range roshanDeathTicks {
		tl.Roshans = append(tl.Roshans, RoshanRecord{
			Sec:        toSec(rt),
			KillerTeam: 0,
			FromChat:   false,
		})
	}

	// 融合不朽盾拾取（ChatEvent CHAT_MESSAGE_AEGIS 主源 + CombatLog DOTA_COMBATLOG_AEGIS_TAKEN）。
	tl.AegisPickups = make([]AegisPickupRecord, 0, len(aegises)+len(rawAegisTaken))
	for _, ag := range aegises {
		heroNPC := ""
		if pl := tlPlayers[ag.p1]; pl != nil {
			heroNPC = pl.HeroNPC
		}
		tl.AegisPickups = append(tl.AegisPickups, AegisPickupRecord{
			Sec:           ag.sec,
			PlayerIdx:     ag.p1,
			HeroNPC:       heroNPC,
			FromCombatLog: false,
		})
	}
	for _, at := range rawAegisTaken {
		idx := -1
		if mapped, ok := playerOf[at.heroNPC]; ok {
			idx = mapped
		}
		tl.AegisPickups = append(tl.AegisPickups, AegisPickupRecord{
			Sec:           toSec(at.tick),
			PlayerIdx:     idx,
			HeroNPC:       at.heroNPC,
			FromCombatLog: true,
		})
	}

	// 填充 Buybacks。
	tl.Buybacks = make([]BuybackEvent, 0, len(buybacks))
	for _, bb := range buybacks {
		sec := bb.chatSec
		if sec <= 0 {
			sec = toSec(bb.tick)
		}
		heroNPC := ""
		if pl := tlPlayers[bb.playerIdx]; pl != nil {
			heroNPC = pl.HeroNPC
		}
		tl.Buybacks = append(tl.Buybacks, BuybackEvent{
			Sec:       sec,
			PlayerIdx: bb.playerIdx,
			HeroNPC:   heroNPC,
		})
	}

	// 填充 HeroSaves / Interrupts / SpellDodges / Teleports / BuildingKills / FirstBlood。
	for _, hs := range rawHeroSaves {
		tl.HeroSaves = append(tl.HeroSaves, HeroSaveRecord{
			Sec:     toSec(hs.tick),
			Saver:   hs.saver,
			Target:  hs.target,
			Ability: hs.ability,
		})
	}
	for _, ir := range rawInterrupts {
		tl.Interrupts = append(tl.Interrupts, InterruptRecord{
			Sec:         toSec(ir.tick),
			Interrupter: ir.interrupter,
			Target:      ir.target,
			Ability:     ir.ability,
		})
	}
	for _, sd := range rawSpellDodges {
		tl.SpellDodges = append(tl.SpellDodges, SpellDodgeRecord{
			Sec:      toSec(sd.tick),
			Evader:   sd.evader,
			Attacker: sd.attacker,
			Ability:  sd.ability,
		})
	}
	for _, sa := range rawSpellAbsorbs {
		tl.SpellAbsorbs = append(tl.SpellAbsorbs, SpellDodgeRecord{
			Sec:      toSec(sa.tick),
			Evader:   sa.evader,
			Attacker: sa.attacker,
			Ability:  sa.ability,
		})
	}
	for _, tp := range rawTeleports {
		tl.Teleports = append(tl.Teleports, TeleportRecord{
			Sec:  toSec(tp.tick),
			Hero: tp.hero,
			X:    tp.x,
			Y:    tp.y,
		})
	}
	for _, bk := range rawBuildingKills {
		tl.BuildingKills = append(tl.BuildingKills, BuildingKillRecord{
			Sec:        toSec(bk.tick),
			Attacker:   bk.attacker,
			Building:   bk.building,
			TargetTeam: bk.targetTeam,
		})
	}
	if rawFirstBlood != nil {
		tl.FirstBlood = &FirstBloodRecord{
			Sec:      toSec(rawFirstBlood.tick),
			Attacker: rawFirstBlood.attacker,
			Target:   rawFirstBlood.target,
		}
	}

	tl.Finalize()
	return tl, nil
}

type critKey struct {
	tick     uint32
	attacker string
	target   string
}

func isTrackableOwnedUnit(unitName string) bool {
	if unitName == "" || !strings.HasPrefix(unitName, "npc_dota_") {
		return false
	}
	if strings.HasPrefix(unitName, "npc_dota_hero_") ||
		strings.HasPrefix(unitName, "npc_dota_creep_") ||
		strings.HasPrefix(unitName, "npc_dota_goodguys_") ||
		strings.HasPrefix(unitName, "npc_dota_badguys_") ||
		strings.HasPrefix(unitName, "npc_dota_neutral_") {
		return false
	}
	switch unitName {
	case "npc_dota_thinker", "npc_dota_courier", "npc_dota_poogie",
		"npc_dota_base_additive", "npc_dota_ward_base", "npc_dota_ward_base_truesight",
		"npc_dota_roshan", "npc_dota_miniboss", "npc_dota_tormentor":
		return false
	}
	return true
}

func isHeroIllusionEntity(e *manta.Entity) bool {
	if v, ok := asInt(e.Get("m_hReplicatingOtherHeroModel")); ok && v != 0 && v != realHeroModelSentinel {
		return true
	}
	return false
}

// readEntityPos2D 按 Source 2 坐标编码读取英雄 2D 世界位置：pos = float64(cell)*128.0 + float64(vec)。
func readEntityPos2D(e *manta.Entity) (float64, float64, bool) {
	cellX, okCX := asInt(e.Get("CBodyComponent.m_cellX"))
	cellY, okCY := asInt(e.Get("CBodyComponent.m_cellY"))
	vecX, okVX := asFloat64(e.Get("CBodyComponent.m_vecX"))
	vecY, okVY := asFloat64(e.Get("CBodyComponent.m_vecY"))
	if !okCX || !okCY || !okVX || !okVY {
		return 0, 0, false
	}
	return float64(cellX)*128.0 + vecX, float64(cellY)*128.0 + vecY, true
}

func asFloat64(v interface{}) (float64, bool) {
	switch x := v.(type) {
	case float32:
		return float64(x), true
	case float64:
		return x, true
	case int32:
		return float64(x), true
	case uint32:
		return float64(x), true
	case int64:
		return float64(x), true
	case uint64:
		return float64(x), true
	case int:
		return float64(x), true
	}
	return 0, false
}

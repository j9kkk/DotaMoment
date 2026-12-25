package analyzer

import (
	"math"
	"sort"
	"strings"

	"github.com/j9kkk/dotamoment/internal/catalog"
)

// Player 表示回放中一名参赛玩家的规范化信息（独立于 manta）。
type Player struct {
	Index      int    // PlayerResource 索引 0..9（天辉 0-4、夜魇 5-9）
	Slot       int    // OpenDota player_slot（天辉 0-4、夜魇 128-132）
	Steam32    int64  // Steam32 账号 ID
	Team       int    // TeamRadiant(2) / TeamDire(3)
	HeroNPC    string // 所选英雄内部 NPC 名
	HasPRStats bool   // 是否从 PlayerResource 读取到记分板 KDA
	PRKills    int
	PRDeaths   int
	PRAssists  int
}

// HeroPosSample 是某英雄在游戏时间 Sec 时的 2D 世界坐标稀疏采样。
type HeroPosSample struct {
	Sec float64
	X   float64
	Y   float64
}

// HeroMaxHPSample 是某英雄最大生命值变化时的稀疏采样。
type HeroMaxHPSample struct {
	Sec   float64
	MaxHP int
}

// HeroHPSample 是某英雄在战斗/低血量窗口的稀疏当前生命值采样（M4-B）。
type HeroHPSample struct {
	Sec   float64
	HP    int
	MaxHP int
	HPPct float64
}

// KillRecord 是一条真实英雄击杀事件（已排除幻象、非英雄、复生）。
type KillRecord struct {
	Sec                   float64
	Attacker              string
	Target                string
	TargetSlot            *int
	Inflictor             string
	LongRange             bool
	VisibleToAttackerTeam *bool
	AttackerLevel         int
	TargetLevel           int
	Distance              float64
}

// DeathRecord 是一条真实英雄死亡事件（已排除幻象与非英雄）。
type DeathRecord struct {
	Sec                float64
	Victim             string
	VictimSlot         *int
	Attacker           string
	Inflictor          string
	WillReincarnate    bool
	AssistPlayers      []int
	TargetParticipated bool
	TargetKilled       bool
}

// DamageRecord 是一条对非幻象英雄造成正伤害的战斗日志记录。
type DamageRecord struct {
	Sec                   float64
	Attacker              string
	AttackerIsHero        bool
	Target                string
	Inflictor             string
	Value                 int
	RemainingHP           int
	MaxHP                 int
	HPPct                 float64
	VisibleToAttackerTeam *bool
	IsCrit                bool
}

// HealRecord 是一条英雄治疗事件。
type HealRecord struct {
	Sec        float64
	Attacker   string
	Target     string
	Inflictor  string
	Value      int
	IsHealSave bool
}

// CastRecord 是一条技能或物品施放记录。
type CastRecord struct {
	Sec        float64
	Caster     string
	Ability    string
	Target     string
	IsItem     bool
	IsUltimate bool
	IsMobility bool
}

// ModifierRecord 是一条 Buff/Debuff 施加记录。
type ModifierRecord struct {
	Sec          float64
	Caster       string
	Target       string
	Modifier     string
	Ability      string
	Duration     float64
	IsStun       bool
	IsRoot       bool
	IsSilence    bool
	IsMotionCtrl bool
	IsUltimate   bool
}

// MultikillRecord 是 Dota 引擎判定的连杀记录（Type=15）。
type MultikillRecord struct {
	Sec      float64
	Attacker string
	Count    int
}

// StreakEvent 是引擎连杀（KILLSTREAK）或终结连杀（END_KILLSTREAK）事件。
type StreakEvent struct {
	Sec      float64
	Attacker string
	Target   string
	Streak   int
}

// RoshanRecord 是 Roshan 击杀事件（融合 ChatEvent 与 CombatLog 死亡）。
type RoshanRecord struct {
	Sec        float64
	KillerTeam int // TeamRadiant / TeamDire / 0(未知)
	FromChat   bool
}

// AegisPickupRecord 是不朽盾拾取事件（融合 ChatEvent AEGIS 与 CombatLog AEGIS_TAKEN）。
type AegisPickupRecord struct {
	Sec           float64
	PlayerIdx     int // 0..9, -1 表示未知
	HeroNPC       string
	FromCombatLog bool
}

// BuybackEvent 是玩家买活事件（融合 CombatLog BUYBACK 与 ChatEvent BUYBACK）。
type BuybackEvent struct {
	Sec       float64
	PlayerIdx int
	HeroNPC   string
}

// HeroSaveRecord 是引擎判定的救人事件（DOTA_COMBATLOG_HERO_SAVED）。
type HeroSaveRecord struct {
	Sec     float64
	Saver   string
	Target  string
	Ability string
}

// InterruptRecord 是打断持续施法事件（DOTA_COMBATLOG_INTERRUPT_CHANNEL）。
type InterruptRecord struct {
	Sec         float64
	Interrupter string
	Target      string
	Ability     string
}

// SpellDodgeRecord 是技能躲避事件（spell_evaded 或 SPELL_ABSORB）。
type SpellDodgeRecord struct {
	Sec      float64
	Evader   string
	Attacker string
	Ability  string
}

// TeleportRecord 是单位传送完成事件（DOTA_COMBATLOG_UNIT_TELEPORTED）。
type TeleportRecord struct {
	Sec  float64
	Hero string
	X    float64
	Y    float64
}

// BuildingKillRecord 是建筑摧毁事件（DOTA_COMBATLOG_TEAM_BUILDING_KILL）。
type BuildingKillRecord struct {
	Sec        float64
	Attacker   string
	Building   string
	TargetTeam int
}

// FirstBloodRecord 是第一滴血事件（DOTA_COMBATLOG_FIRST_BLOOD）。
type FirstBloodRecord struct {
	Sec      float64
	Attacker string
	Target   string
}

// PlayerEconomySample 记录单名玩家在游戏时间 Sec 时的稀疏经济与辅助贡献采样（每 60s 一次）。
type PlayerEconomySample struct {
	Sec           float64
	NetWorth      int
	LastHits      int
	ObserverWards int
	SentryWards   int
	SupportGold   int
}

// MatchTimeline 是一局比赛全部规范化、与 manta 解耦且按游戏时间排序的事实表。
// 所有 Detector / Enricher / Synthesizer / CameraDirector 仅依赖本结构，便于纯内存单元测试。
type MatchTimeline struct {
	MatchID       int64
	TickRate      float64
	GameStartTick uint32
	DurationSec   float64
	Winner        int // TeamRadiant / TeamDire / 0
	GameMode      int
	LobbyType     int

	Target      *Player
	Players     map[int]*Player
	PlayerOfNPC map[string]int

	KillsCount   int
	DeathsCount  int
	AssistsCount int
	EnemyDeaths  []CombatDeath

	Kills          []KillRecord
	Deaths         []DeathRecord
	Damages        []DamageRecord
	Heals          []HealRecord
	Casts          []CastRecord
	Modifiers      []ModifierRecord
	Multikills     []MultikillRecord
	Killstreaks    []StreakEvent
	EndKillstreaks []StreakEvent
	Roshans        []RoshanRecord
	AegisPickups   []AegisPickupRecord
	Buybacks       []BuybackEvent
	HeroSaves      []HeroSaveRecord
	Interrupts     []InterruptRecord
	SpellDodges    []SpellDodgeRecord
	SpellAbsorbs   []SpellDodgeRecord
	Teleports      []TeleportRecord
	BuildingKills  []BuildingKillRecord
	FirstBlood     *FirstBloodRecord

	HeroPositions    map[string][]HeroPosSample
	HeroMaxHPs       map[string][]HeroMaxHPSample
	HeroHPSamples    map[string][]HeroHPSample
	NetWorthSamples  map[int][]PlayerEconomySample
	UnitOwners       map[string]string
	UnknownAbilities map[string]int

	sorted            bool
	cachedRoleProfile *RoleProfile
}

// Finalize 对所有时序切片执行稳定升序排序，并补齐索引映射，使后续二进制查询安全高效。
func (tl *MatchTimeline) Finalize() {
	if tl == nil {
		return
	}
	tl.cachedRoleProfile = nil
	if tl.TickRate <= 0 {
		tl.TickRate = 30
	}
	if tl.PlayerOfNPC == nil && len(tl.Players) > 0 {
		tl.PlayerOfNPC = make(map[string]int, len(tl.Players))
		for idx, pl := range tl.Players {
			if pl != nil && pl.HeroNPC != "" {
				tl.PlayerOfNPC[pl.HeroNPC] = idx
			}
		}
	}

	sort.SliceStable(tl.EnemyDeaths, func(i, j int) bool { return tl.EnemyDeaths[i].Sec < tl.EnemyDeaths[j].Sec })
	sort.SliceStable(tl.Kills, func(i, j int) bool { return tl.Kills[i].Sec < tl.Kills[j].Sec })
	sort.SliceStable(tl.Deaths, func(i, j int) bool { return tl.Deaths[i].Sec < tl.Deaths[j].Sec })
	sort.SliceStable(tl.Damages, func(i, j int) bool { return tl.Damages[i].Sec < tl.Damages[j].Sec })
	sort.SliceStable(tl.Heals, func(i, j int) bool { return tl.Heals[i].Sec < tl.Heals[j].Sec })
	sort.SliceStable(tl.Casts, func(i, j int) bool { return tl.Casts[i].Sec < tl.Casts[j].Sec })
	sort.SliceStable(tl.Modifiers, func(i, j int) bool { return tl.Modifiers[i].Sec < tl.Modifiers[j].Sec })
	sort.SliceStable(tl.Multikills, func(i, j int) bool { return tl.Multikills[i].Sec < tl.Multikills[j].Sec })
	sort.SliceStable(tl.Killstreaks, func(i, j int) bool { return tl.Killstreaks[i].Sec < tl.Killstreaks[j].Sec })
	sort.SliceStable(tl.EndKillstreaks, func(i, j int) bool { return tl.EndKillstreaks[i].Sec < tl.EndKillstreaks[j].Sec })
	sort.SliceStable(tl.Roshans, func(i, j int) bool { return tl.Roshans[i].Sec < tl.Roshans[j].Sec })
	sort.SliceStable(tl.AegisPickups, func(i, j int) bool { return tl.AegisPickups[i].Sec < tl.AegisPickups[j].Sec })
	sort.SliceStable(tl.Buybacks, func(i, j int) bool { return tl.Buybacks[i].Sec < tl.Buybacks[j].Sec })
	sort.SliceStable(tl.HeroSaves, func(i, j int) bool { return tl.HeroSaves[i].Sec < tl.HeroSaves[j].Sec })
	sort.SliceStable(tl.Interrupts, func(i, j int) bool { return tl.Interrupts[i].Sec < tl.Interrupts[j].Sec })
	sort.SliceStable(tl.SpellDodges, func(i, j int) bool { return tl.SpellDodges[i].Sec < tl.SpellDodges[j].Sec })
	sort.SliceStable(tl.SpellAbsorbs, func(i, j int) bool { return tl.SpellAbsorbs[i].Sec < tl.SpellAbsorbs[j].Sec })
	sort.SliceStable(tl.Teleports, func(i, j int) bool { return tl.Teleports[i].Sec < tl.Teleports[j].Sec })
	sort.SliceStable(tl.BuildingKills, func(i, j int) bool { return tl.BuildingKills[i].Sec < tl.BuildingKills[j].Sec })

	for hero, samples := range tl.HeroPositions {
		sort.SliceStable(samples, func(i, j int) bool { return samples[i].Sec < samples[j].Sec })
		tl.HeroPositions[hero] = samples
	}
	for hero, samples := range tl.HeroMaxHPs {
		sort.SliceStable(samples, func(i, j int) bool { return samples[i].Sec < samples[j].Sec })
		tl.HeroMaxHPs[hero] = samples
	}
	for pIdx, samples := range tl.NetWorthSamples {
		sort.SliceStable(samples, func(i, j int) bool { return samples[i].Sec < samples[j].Sec })
		tl.NetWorthSamples[pIdx] = samples
	}
	for hero, samples := range tl.HeroHPSamples {
		sort.SliceStable(samples, func(i, j int) bool { return samples[i].Sec < samples[j].Sec })
		tl.HeroHPSamples[hero] = samples
	}
	if len(tl.HeroHPSamples) == 0 && len(tl.Damages) > 0 {
		tl.HeroHPSamples = make(map[string][]HeroHPSample)
		for _, d := range tl.Damages {
			if d.Target == "" || d.MaxHP <= 0 {
				continue
			}
			pct := d.HPPct
			if pct <= 0 && d.RemainingHP > 0 {
				pct = float64(d.RemainingHP) / float64(d.MaxHP)
			}
			tl.HeroHPSamples[d.Target] = append(tl.HeroHPSamples[d.Target], HeroHPSample{
				Sec:   d.Sec,
				HP:    d.RemainingHP,
				MaxHP: d.MaxHP,
				HPPct: pct,
			})
		}
	}

	// Unknown-ability telemetry: record non-empty cast/kill abilities missing from catalog SSOT.
	cat := catalog.Default()
	unknown := make(map[string]int)
	for _, c := range tl.Casts {
		ab := strings.TrimSpace(c.Ability)
		if ab == "" || ab == "dota_unknown" {
			continue
		}
		if _, ok := cat.Ability(ab); !ok {
			unknown[ab]++
		}
	}
	for _, k := range tl.Kills {
		ab := strings.TrimSpace(k.Inflictor)
		if ab == "" || ab == "dota_unknown" {
			continue
		}
		if _, ok := cat.Ability(ab); !ok {
			unknown[ab]++
		}
	}
	if len(unknown) > 0 {
		tl.UnknownAbilities = unknown
	}

	// 若尚未填充 EnemyDeaths 但存在 Deaths 与 Target，自动推导便于纯内存测试。
	if len(tl.EnemyDeaths) == 0 && len(tl.Deaths) > 0 && tl.Target != nil {
		for _, d := range tl.Deaths {
			if d.WillReincarnate || !tl.IsEnemy(d.Victim) {
				continue
			}
			isKill := d.TargetKilled || d.Attacker == tl.Target.HeroNPC
			part := d.TargetParticipated || isKill
			tl.EnemyDeaths = append(tl.EnemyDeaths, CombatDeath{
				Sec:                d.Sec,
				Victim:             d.Victim,
				TargetParticipated: part,
				TargetKilled:       isKill,
			})
		}
	}

	tl.sorted = true
}

// TargetNPC 返回目标玩家的英雄 NPC 名。
func (tl *MatchTimeline) TargetNPC() string {
	if tl == nil || tl.Target == nil {
		return ""
	}
	return tl.Target.HeroNPC
}

// TargetIdx 返回目标玩家的 PlayerResource 索引（0..9），不存在时返回 -1。
func (tl *MatchTimeline) TargetIdx() int {
	if tl == nil || tl.Target == nil {
		return -1
	}
	return tl.Target.Index
}

// CanonicalOwner 将召唤物/分身/守卫/小熊/地雷等非英雄单位 NPC 映射回其归属英雄 NPC。
// 优先查回放提取的 UnitOwners 表，其次动态按对局在场英雄前缀匹配（零英雄名硬编码）。
func (tl *MatchTimeline) CanonicalOwner(npc string) string {
	if tl == nil || npc == "" {
		return npc
	}
	if _, isHero := tl.PlayerOfNPC[npc]; isHero {
		return npc
	}
	if tl.UnitOwners != nil {
		if owner, ok := tl.UnitOwners[npc]; ok && owner != "" {
			return owner
		}
	}
	if strings.HasPrefix(npc, "npc_dota_") && !strings.HasPrefix(npc, "npc_dota_hero_") {
		rest := strings.TrimPrefix(npc, "npc_dota_")
		for heroNPC := range tl.PlayerOfNPC {
			slug := strings.TrimPrefix(heroNPC, "npc_dota_hero_")
			if slug != "" && strings.HasPrefix(rest, slug+"_") {
				return heroNPC
			}
		}
	}
	return npc
}

// HeroHPAt 返回某英雄在 sec 时刻最近一次（4 秒内）的稀疏生命值采样。
func (tl *MatchTimeline) HeroHPAt(npc string, sec float64) (HeroHPSample, bool) {
	if tl == nil || npc == "" || len(tl.HeroHPSamples) == 0 {
		return HeroHPSample{}, false
	}
	samples := tl.HeroHPSamples[npc]
	if len(samples) == 0 {
		return HeroHPSample{}, false
	}
	idx := sort.Search(len(samples), func(i int) bool { return samples[i].Sec > sec }) - 1
	if idx < 0 {
		return HeroHPSample{}, false
	}
	s := samples[idx]
	if sec-s.Sec > 4.0 {
		return HeroHPSample{}, false
	}
	return s, true
}

// IsBlinkAbility 判断技能或物品名是否为跳刀（含三把升级跳刀）。
func IsBlinkAbility(name string) bool {
	switch name {
	case "item_blink", "item_overwhelming_blink", "item_swift_blink", "item_arcane_blink":
		return true
	default:
		return false
	}
}

// HasItemCast 检查指定英雄在 [lo, hi] 窗口内是否施放过目标物品。
func (tl *MatchTimeline) HasItemCast(caster, itemName string, lo, hi float64) bool {
	if tl == nil || caster == "" || itemName == "" {
		return false
	}
	for _, c := range tl.Casts {
		if c.Sec < lo {
			continue
		}
		if c.Sec > hi {
			break
		}
		if tl.CanonicalOwner(c.Caster) == caster && c.Ability == itemName {
			return true
		}
	}
	return false
}

// HasModifierInWindow 检查指定目标在 [lo, hi] 窗口内是否获得过包含 substr 的 Modifier。
func (tl *MatchTimeline) HasModifierInWindow(target, substr string, lo, hi float64) bool {
	if tl == nil || target == "" || substr == "" {
		return false
	}
	for _, m := range tl.Modifiers {
		if m.Sec < lo {
			continue
		}
		if m.Sec > hi {
			break
		}
		if m.Target == target && strings.Contains(m.Modifier, substr) {
			return true
		}
	}
	return false
}

// TargetTeam 返回目标玩家所属阵营（TeamRadiant / TeamDire）。
func (tl *MatchTimeline) TargetTeam() int {
	if tl == nil || tl.Target == nil {
		return 0
	}
	return tl.Target.Team
}

// SlotOfNPC 返回某英雄 NPC 对应的 OpenDota player_slot 指针；未知返回 nil。
func (tl *MatchTimeline) SlotOfNPC(npc string) *int {
	if tl == nil || npc == "" {
		return nil
	}
	if idx, ok := tl.PlayerOfNPC[npc]; ok {
		slot := playerSlot(idx)
		return &slot
	}
	for idx, pl := range tl.Players {
		if pl != nil && pl.HeroNPC == npc {
			slot := playerSlot(idx)
			return &slot
		}
	}
	return nil
}

// IsEnemy 判断给定英雄 NPC 是否属于目标玩家的敌对阵营。
func (tl *MatchTimeline) IsEnemy(npc string) bool {
	if tl == nil || tl.Target == nil || tl.Target.Team == 0 || npc == "" {
		return false
	}
	if idx, ok := tl.PlayerOfNPC[npc]; ok {
		if pl := tl.Players[idx]; pl != nil && pl.Team != 0 {
			return pl.Team != tl.Target.Team
		}
	}
	return false
}

// IsAlly 判断给定英雄 NPC 是否属于目标玩家同阵营（含目标玩家自己）。
func (tl *MatchTimeline) IsAlly(npc string) bool {
	if tl == nil || tl.Target == nil || tl.Target.Team == 0 || npc == "" {
		return false
	}
	if npc == tl.Target.HeroNPC {
		return true
	}
	if idx, ok := tl.PlayerOfNPC[npc]; ok {
		if pl := tl.Players[idx]; pl != nil && pl.Team != 0 {
			return pl.Team == tl.Target.Team
		}
	}
	return false
}

// TargetKillSecs 返回目标玩家全部真实英雄击杀时刻（升序）。
func (tl *MatchTimeline) TargetKillSecs() []float64 {
	targetNPC := tl.TargetNPC()
	if targetNPC == "" {
		return nil
	}
	var out []float64
	for _, k := range tl.Kills {
		if k.Attacker == targetNPC && k.Target != targetNPC && (k.Target == "" || tl.IsEnemy(k.Target)) {
			out = append(out, k.Sec)
		}
	}
	sort.Float64s(out)
	return out
}

// TargetDeathSecs 返回目标玩家全部死亡时刻（含复生，用于连杀链与残血反杀重置）。
func (tl *MatchTimeline) TargetDeathSecs() []float64 {
	targetNPC := tl.TargetNPC()
	if targetNPC == "" {
		return nil
	}
	var out []float64
	for _, d := range tl.Deaths {
		if d.Victim == targetNPC {
			out = append(out, d.Sec)
		}
	}
	sort.Float64s(out)
	return out
}

// TargetRealDeathSecs 返回目标玩家排除复生后的真实死亡时刻。
func (tl *MatchTimeline) TargetRealDeathSecs() []float64 {
	targetNPC := tl.TargetNPC()
	if targetNPC == "" {
		return nil
	}
	var out []float64
	for _, d := range tl.Deaths {
		if d.Victim == targetNPC && !d.WillReincarnate {
			out = append(out, d.Sec)
		}
	}
	sort.Float64s(out)
	return out
}

// SurvivedAfter 判断 heroNPC 在 [sec, sec+windowSec] 内是否未阵亡。
func (tl *MatchTimeline) SurvivedAfter(heroNPC string, sec, windowSec float64) bool {
	if tl == nil || heroNPC == "" {
		return false
	}
	if windowSec < 0 {
		windowSec = 0
	}
	hi := sec + windowSec
	if tl.sorted {
		i := sort.Search(len(tl.Deaths), func(i int) bool { return tl.Deaths[i].Sec >= sec })
		for ; i < len(tl.Deaths) && tl.Deaths[i].Sec <= hi; i++ {
			if tl.Deaths[i].Victim == heroNPC {
				return false
			}
		}
		return true
	}
	for _, d := range tl.Deaths {
		if d.Victim == heroNPC && d.Sec >= sec && d.Sec <= hi {
			return false
		}
	}
	return true
}

// DamagesTo 返回 heroNPC 在 [fromSec, toSec] 内受到的全部英雄伤害记录。
func (tl *MatchTimeline) DamagesTo(heroNPC string, fromSec, toSec float64) []DamageRecord {
	if tl == nil || heroNPC == "" || toSec < fromSec {
		return nil
	}
	var out []DamageRecord
	if tl.sorted {
		i := sort.Search(len(tl.Damages), func(i int) bool { return tl.Damages[i].Sec >= fromSec })
		for ; i < len(tl.Damages) && tl.Damages[i].Sec <= toSec; i++ {
			if tl.Damages[i].Target == heroNPC {
				out = append(out, tl.Damages[i])
			}
		}
		return out
	}
	for _, d := range tl.Damages {
		if d.Target == heroNPC && d.Sec >= fromSec && d.Sec <= toSec {
			out = append(out, d)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Sec < out[j].Sec })
	return out
}

// DamagesBy 返回 heroNPC 在 [fromSec, toSec] 内对英雄造成的全部伤害记录。
func (tl *MatchTimeline) DamagesBy(heroNPC string, fromSec, toSec float64) []DamageRecord {
	if tl == nil || heroNPC == "" || toSec < fromSec {
		return nil
	}
	var out []DamageRecord
	if tl.sorted {
		i := sort.Search(len(tl.Damages), func(i int) bool { return tl.Damages[i].Sec >= fromSec })
		for ; i < len(tl.Damages) && tl.Damages[i].Sec <= toSec; i++ {
			if tl.Damages[i].Attacker == heroNPC {
				out = append(out, tl.Damages[i])
			}
		}
		return out
	}
	for _, d := range tl.Damages {
		if d.Attacker == heroNPC && d.Sec >= fromSec && d.Sec <= toSec {
			out = append(out, d)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Sec < out[j].Sec })
	return out
}

// CastsBy 返回 heroNPC 在 [fromSec, toSec] 内施放的全部技能/物品记录。
func (tl *MatchTimeline) CastsBy(heroNPC string, fromSec, toSec float64) []CastRecord {
	if tl == nil || heroNPC == "" || toSec < fromSec {
		return nil
	}
	var out []CastRecord
	if tl.sorted {
		i := sort.Search(len(tl.Casts), func(i int) bool { return tl.Casts[i].Sec >= fromSec })
		for ; i < len(tl.Casts) && tl.Casts[i].Sec <= toSec; i++ {
			if tl.Casts[i].Caster == heroNPC {
				out = append(out, tl.Casts[i])
			}
		}
		return out
	}
	for _, c := range tl.Casts {
		if c.Caster == heroNPC && c.Sec >= fromSec && c.Sec <= toSec {
			out = append(out, c)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Sec < out[j].Sec })
	return out
}

// HeroPosAt 查询 heroNPC 在游戏时间 sec 时的 2D 世界坐标。
// 在相邻采样跨度 <= 3s 时执行线性插值，否则返回最近的合法历史采样。
func (tl *MatchTimeline) HeroPosAt(heroNPC string, sec float64) (float64, float64, bool) {
	if tl == nil || heroNPC == "" || len(tl.HeroPositions) == 0 {
		return 0, 0, false
	}
	samples := tl.HeroPositions[heroNPC]
	if len(samples) == 0 {
		return 0, 0, false
	}
	if !tl.sorted {
		cp := make([]HeroPosSample, len(samples))
		copy(cp, samples)
		sort.SliceStable(cp, func(i, j int) bool { return cp[i].Sec < cp[j].Sec })
		samples = cp
	}

	idx := sort.Search(len(samples), func(i int) bool { return samples[i].Sec > sec })
	if idx == 0 {
		// 仅有稍后采样时允许小容差回退（如开局或实体刚创建）。
		if samples[0].Sec-sec <= 2.0 {
			return samples[0].X, samples[0].Y, true
		}
		return 0, 0, false
	}
	prev := samples[idx-1]
	if idx < len(samples) {
		next := samples[idx]
		dt := next.Sec - prev.Sec
		if dt > 0 && dt <= 3.0 {
			ratio := (sec - prev.Sec) / dt
			return prev.X + (next.X-prev.X)*ratio, prev.Y + (next.Y-prev.Y)*ratio, true
		}
	}
	return prev.X, prev.Y, true
}

// HeroMaxHPAt 查询 heroNPC 在游戏时间 sec 时的最大生命值。
func (tl *MatchTimeline) HeroMaxHPAt(heroNPC string, sec float64) (int, bool) {
	if tl == nil || heroNPC == "" || len(tl.HeroMaxHPs) == 0 {
		return 0, false
	}
	samples := tl.HeroMaxHPs[heroNPC]
	if len(samples) == 0 {
		return 0, false
	}
	if !tl.sorted {
		cp := make([]HeroMaxHPSample, len(samples))
		copy(cp, samples)
		sort.SliceStable(cp, func(i, j int) bool { return cp[i].Sec < cp[j].Sec })
		samples = cp
	}
	idx := sort.Search(len(samples), func(i int) bool { return samples[i].Sec > sec })
	if idx == 0 {
		return samples[0].MaxHP, samples[0].MaxHP > 0
	}
	v := samples[idx-1].MaxHP
	return v, v > 0
}

// DistanceBetween 计算两名英雄在 sec 时刻的 2D 欧氏距离（Dota 世界单位）。
func (tl *MatchTimeline) DistanceBetween(heroA, heroB string, sec float64) (float64, bool) {
	ax, ay, okA := tl.HeroPosAt(heroA, sec)
	bx, by, okB := tl.HeroPosAt(heroB, sec)
	if !okA || !okB {
		return 0, false
	}
	return math.Hypot(ax-bx, ay-by), true
}

// CombatStartBefore 回溯 [climaxSec-lookbackSec, climaxSec] 窗口，寻找 heroNPC 进入交战的最早时刻
// （优先匹配与敌方英雄的伤害、控制或位移/关键施法），找不到时返回 climaxSec。
func (tl *MatchTimeline) CombatStartBefore(heroNPC string, climaxSec, lookbackSec float64) float64 {
	if tl == nil || heroNPC == "" || lookbackSec <= 0 {
		return climaxSec
	}
	lo := climaxSec - lookbackSec
	if lo < 0 {
		lo = 0
	}
	earliest := climaxSec
	found := false

	check := func(s float64) {
		if s >= lo && s <= climaxSec && (!found || s < earliest) {
			earliest = s
			found = true
		}
	}

	for _, d := range tl.DamagesBy(heroNPC, lo, climaxSec) {
		if d.Target != heroNPC {
			check(d.Sec)
			break
		}
	}
	for _, d := range tl.DamagesTo(heroNPC, lo, climaxSec) {
		if d.AttackerIsHero && d.Attacker != heroNPC {
			check(d.Sec)
			break
		}
	}
	for _, c := range tl.CastsBy(heroNPC, lo, climaxSec) {
		if c.IsMobility || c.IsUltimate || (c.Target != "" && c.Target != heroNPC) {
			check(c.Sec)
			break
		}
	}
	return earliest
}

// IsMobilityAbility 判断给定技能或物品名是否属于位移/切入/传送类技能（唯一来源：internal/catalog）。
func IsMobilityAbility(name string) bool {
	return catalog.Default().IsMobilityAbility(name)
}

// IsRepositionAbility 判断给定技能是否属于强制位移/拉扯类技能（唯一来源：internal/catalog）。
func IsRepositionAbility(name string) bool {
	return catalog.Default().IsRepositionAbility(name)
}

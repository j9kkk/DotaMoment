package analyzer

import (
	"math"
	"sort"
)

// 高光识别的时间与聚合参数。Dota 原生连杀窗口为 18 秒（上一杀之后 18 秒内再杀算连杀）。
const (
	KillWindow = 18.0
	PreExpand  = 10.0
	PostExpand = 5.0

	TeamfightWindow           = 18.0
	TeamfightMinEnemyDeaths   = 3
	TeamfightMinParticipation = 2

	GodlikeStreak = 9

	HighScoreThreshold        = 45
	FallbackMinHighScoreClips = 2
	MaxClips                  = 5
	SoloKillScore             = 35
	AssistTeamfightScore      = 30

	BuybackTurnaroundWindow    = 45.0
	BuybackAnchorMaxGap        = 15.0
	RoshanWipeWindow           = 30.0
	RoshanWipeMinEnemyDeaths   = 3
	RoshanWipeMinParticipation = 1
	ClutchMaxHealth            = 200
	ClutchKillWindow           = 8.0
)

// 高光类型与标签常量（与 internal/catalog/data/scenes.yaml 保持一致）。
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

// Event 是一次底层检测函数产出的原始高光事件（区间尚未扩展、合并）。
type Event struct {
	Type        string
	StartSec    float64
	EndSec      float64
	TargetKills int
	AssistOnly  bool
}

// Chain 是一条连杀链：首杀与末杀的游戏时间（秒）以及总击杀数。
type Chain struct {
	StartSec float64
	EndSec   float64
	Count    int
}

// CombatDeath 表示一次真实敌方英雄阵亡（非幻象、非复生）以及目标玩家是否参与（击杀或助攻）。
type CombatDeath struct {
	Sec                float64
	Victim             string
	TargetParticipated bool
	TargetKilled       bool
}

// KillstreakRecord 是一条引擎连杀（KILLSTREAK）或终结连杀（END_KILLSTREAK）记录。
type KillstreakRecord struct {
	Sec    float64
	Streak int
}

// AegisPoint 是一次 Roshan 击杀或拾盾事件。
type AegisPoint struct {
	Sec float64
	P1  int
}

// TeamOfIndex 把 PlayerResource 索引（0..9）映射到阵营：0..4 天辉(2)、5..9 夜魇(3)。
func TeamOfIndex(idx int) int {
	switch {
	case idx >= 0 && idx < 5:
		return TeamRadiant
	case idx >= 5 && idx < 10:
		return TeamDire
	}
	return 0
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

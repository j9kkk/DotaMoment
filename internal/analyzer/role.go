package analyzer

import (
	"math"
	"sort"
)

const (
	// roleConfidenceThreshold 是启用动态角色画像的最低置信度门槛；低于该值一律归为 flex。
	roleConfidenceThreshold = 0.50
	// roleCoreScoreThreshold 是判定 core 与 support 的对称分值门槛。
	roleCoreScoreThreshold = 0.25
	// DefaultRoleBoostMax 是辅助局在缺少高分击杀片段时对保护/控制/反手类场景的最大有界加分（D-07 规定 <= 8）。
	DefaultRoleBoostMax = 8
)

type teamEcoSnap struct {
	playerIdx     int
	netWorth      int
	lastHits      int
	wards         int
	supportGold   int
	hasData       bool
	allySaveCount int
	allyHealTotal int
}

// RoleProfile 返回（并按 MatchTimeline 缓存）本局的动态定位画像，避免单次分析重复计算。
func (tl *MatchTimeline) RoleProfile() RoleProfile {
	if tl == nil {
		return DefaultRoleProfile()
	}
	if tl.cachedRoleProfile != nil {
		return *tl.cachedRoleProfile
	}
	rp := InferMatchRole(tl)
	tl.cachedRoleProfile = &rp
	return rp
}

// InferMatchRole 基于单局内同队相对经济/补刀/插眼/救人行为动态推断目标玩家的前后期定位轨迹。
//
// 设计原则（D-07）：
//  1. 零英雄静态定位先验：不读英雄名或预设定位，任何英雄按本局实际发育与插眼行为判定；
//  2. 击杀数绝不作为角色特征（防止 4 号位前期拿人头被误判为核心）；
//  3. 使用队内相对排名（天然跨游戏模式兼容 Turbo / Ranked / All Pick）；
//  4. 分前后两段（Early / Late）独立判定，支持识别 support_to_core（辅助转 C）与 core_to_support；
//  5. 置信度不足（< 0.50）一律保守归为 flex。
func InferMatchRole(tl *MatchTimeline) RoleProfile {
	if tl == nil || tl.Target == nil || len(tl.NetWorthSamples) == 0 {
		return DefaultRoleProfile()
	}

	targetIdx := tl.Target.Index
	targetTeam := tl.TargetTeam()
	if targetTeam == 0 {
		targetTeam = TeamOfIndex(targetIdx)
	}
	if targetTeam == 0 {
		return DefaultRoleProfile()
	}

	// 收集同队玩家索引（天辉 0..4 或夜魇 5..9）。
	teammates := collectTeamIndices(tl, targetTeam, targetIdx)
	if len(teammates) < 3 {
		return DefaultRoleProfile()
	}

	// 统计哪些队友拥有经济采样，以及采样时间跨度。
	withSamples := 0
	maxSampleSec := 0.0
	minSampleSec := math.MaxFloat64
	for _, idx := range teammates {
		samples := tl.NetWorthSamples[idx]
		if len(samples) == 0 {
			continue
		}
		withSamples++
		if s := samples[0].Sec; s < minSampleSec {
			minSampleSec = s
		}
		if s := samples[len(samples)-1].Sec; s > maxSampleSec {
			maxSampleSec = s
		}
	}
	if len(tl.NetWorthSamples[targetIdx]) == 0 || withSamples < 3 {
		return DefaultRoleProfile()
	}

	totalDur := tl.DurationSec
	if totalDur <= 0 || maxSampleSec > totalDur {
		totalDur = maxSampleSec
	}
	if totalDur <= 0 {
		return DefaultRoleProfile()
	}

	// 前期截止点：占整局约 40%，夹紧在 [5min, 15min]；若整局很短则取 45%。
	earlySec := totalDur * 0.40
	if earlySec > 900 {
		earlySec = 900
	}
	if totalDur >= 750 && earlySec < 300 {
		earlySec = 300
	}
	if earlySec < minSampleSec {
		earlySec = minSampleSec
	}
	lateSec := totalDur

	// 采集前期与后期快照。
	earlySnaps := snapshotTeamEcoAt(tl, teammates, earlySec, 0, earlySec)
	lateSnaps := snapshotTeamEcoAt(tl, teammates, lateSec, earlySec, lateSec)

	hasDistinctPhases := (maxSampleSec - minSampleSec) >= 180 && earlySec < lateSec-120

	earlyScore, earlyOK := phaseCoreScore(earlySnaps, targetIdx, nil)
	var lateScore float64
	var lateOK bool
	if hasDistinctPhases {
		lateScore, lateOK = phaseCoreScore(lateSnaps, targetIdx, earlySnaps)
	} else {
		lateScore, lateOK = earlyScore, earlyOK
	}
	if !earlyOK && !lateOK {
		return DefaultRoleProfile()
	}
	if !earlyOK {
		earlyScore = lateScore
	}
	if !lateOK {
		lateScore = earlyScore
	}

	// 置信度：由队友采样覆盖率、前后段跨度与信号明确度共同决定。
	teamCoverage := float64(withSamples) / float64(len(teammates))
	spanFactor := 1.0
	if !hasDistinctPhases {
		spanFactor = 0.70
	}
	// 信号明确度：核心/辅助两极越清晰（|score| 越大），置信度越高；居中（3 号位/发育型辅助）置信度适中偏低。
	peakSignal := math.Max(math.Abs(earlyScore), math.Abs(lateScore))
	avgSignal := (math.Abs(earlyScore) + math.Abs(lateScore)) / 2.0
	signalStrength := math.Min(1.0, 0.55*avgSignal+0.45*peakSignal)
	confidence := clampFloat(teamCoverage*spanFactor*(0.30+0.75*signalStrength), 0.0, 1.0)
	confidence = round2(confidence)

	if confidence < roleConfidenceThreshold {
		return RoleProfile{
			Early:      RoleFlex,
			Late:       RoleFlex,
			Arc:        RoleArcFlex,
			Confidence: confidence,
		}
	}

	earlyRole := classifyPhaseRole(earlyScore)
	lateRole := classifyPhaseRole(lateScore)
	arc := deriveRoleArc(earlyRole, lateRole)

	return RoleProfile{
		Early:      earlyRole,
		Late:       lateRole,
		Arc:        arc,
		Confidence: confidence,
	}
}

func collectTeamIndices(tl *MatchTimeline, targetTeam, targetIdx int) []int {
	seen := make(map[int]bool, 5)
	for idx, pl := range tl.Players {
		if pl != nil && pl.Team == targetTeam {
			seen[idx] = true
		}
	}
	// 若 Players 未完整填充，则按同阵营索引范围从 NetWorthSamples 补齐。
	for idx := range tl.NetWorthSamples {
		if TeamOfIndex(idx) == targetTeam {
			seen[idx] = true
		}
	}
	seen[targetIdx] = true
	out := make([]int, 0, len(seen))
	for idx := range seen {
		out = append(out, idx)
	}
	sort.Ints(out)
	return out
}

func snapshotTeamEcoAt(tl *MatchTimeline, teammates []int, atSec, actionLo, actionHi float64) []teamEcoSnap {
	snaps := make([]teamEcoSnap, 0, len(teammates))
	for _, idx := range teammates {
		s, ok := economySampleAt(tl.NetWorthSamples[idx], atSec)
		snap := teamEcoSnap{
			playerIdx:   idx,
			netWorth:    s.NetWorth,
			lastHits:    s.LastHits,
			wards:       s.ObserverWards + s.SentryWards,
			supportGold: s.SupportGold,
			hasData:     ok,
		}
		if pl := tl.Players[idx]; pl != nil && pl.HeroNPC != "" {
			npc := pl.HeroNPC
			for _, hs := range tl.HeroSaves {
				if hs.Saver == npc && hs.Target != npc && hs.Sec >= actionLo && hs.Sec <= actionHi {
					snap.allySaveCount++
				}
			}
			for _, h := range tl.Heals {
				if h.Attacker == npc && h.Target != npc && h.Sec >= actionLo && h.Sec <= actionHi {
					snap.allyHealTotal += h.Value
				}
			}
		}
		snaps = append(snaps, snap)
	}
	return snaps
}

// economySampleAt 查找距 atSec 最近且不超过 atSec+60s 的经济采样。
func economySampleAt(samples []PlayerEconomySample, atSec float64) (PlayerEconomySample, bool) {
	if len(samples) == 0 {
		return PlayerEconomySample{}, false
	}
	best := samples[0]
	found := false
	for _, s := range samples {
		if s.Sec <= atSec+60.0 {
			best = s
			found = true
		} else {
			break
		}
	}
	if !found {
		// 若全部采样都晚于 atSec+60s，回退取首条采样。
		return samples[0], true
	}
	return best, true
}

// phaseCoreScore 计算目标玩家在某阶段相对同队的核心偏向分值（[-1, +1]：正=核心，负=辅助）。
// 若传入 prevSnaps，则在后期同时结合增量经济/增量补刀/增量插眼，准确捕捉「辅助后期转C」与「核心转工具人」。
func phaseCoreScore(snaps []teamEcoSnap, targetIdx int, prevSnaps []teamEcoSnap) (float64, bool) {
	valid := make([]teamEcoSnap, 0, len(snaps))
	for _, s := range snaps {
		if s.hasData {
			valid = append(valid, s)
		}
	}
	n := len(valid)
	if n < 3 {
		return 0, false
	}

	prevByIdx := make(map[int]teamEcoSnap, len(prevSnaps))
	for _, ps := range prevSnaps {
		if ps.hasData {
			prevByIdx[ps.playerIdx] = ps
		}
	}

	nwVals := make([]float64, n)
	lhVals := make([]float64, n)
	deltaNWVals := make([]float64, n)
	deltaLHVals := make([]float64, n)
	phaseWards := make([]float64, n)
	phaseSupGold := make([]float64, n)
	hasDelta := len(prevByIdx) >= 3

	targetPos := -1
	totalNW := 0.0
	totalDeltaNW := 0.0
	totalWards := 0.0
	totalSupGold := 0.0

	for i, s := range valid {
		if s.playerIdx == targetIdx {
			targetPos = i
		}
		nwVals[i] = float64(s.netWorth)
		lhVals[i] = float64(s.lastHits)
		totalNW += nwVals[i]

		if hasDelta {
			if prev, ok := prevByIdx[s.playerIdx]; ok {
				dnw := math.Max(0, float64(s.netWorth-prev.netWorth))
				dlh := math.Max(0, float64(s.lastHits-prev.lastHits))
				dw := math.Max(0, float64(s.wards-prev.wards))
				dsg := math.Max(0, float64(s.supportGold-prev.supportGold))
				deltaNWVals[i] = dnw
				deltaLHVals[i] = dlh
				phaseWards[i] = dw
				phaseSupGold[i] = dsg
				totalDeltaNW += dnw
			} else {
				hasDelta = false
			}
		}
		if !hasDelta {
			phaseWards[i] = float64(s.wards)
			phaseSupGold[i] = float64(s.supportGold)
		}
		totalWards += phaseWards[i]
		totalSupGold += phaseSupGold[i]
	}
	if targetPos < 0 {
		return 0, false
	}

	nwScore := normalizedRankScore(nwVals, targetPos)
	lhScore := normalizedRankScore(lhVals, targetPos)
	if hasDelta && totalDeltaNW > 0 {
		// 后期融合「最终总经济排名」与「后半程增量经济/补刀排名」：辅助后期转 C 在后半程增量排名极高，能准确翻转。
		nwScore = 0.55*nwScore + 0.45*normalizedRankScore(deltaNWVals, targetPos)
		lhScore = 0.55*lhScore + 0.45*normalizedRankScore(deltaLHVals, targetPos)
	}

	// 队内经济占比偏离均值（5 人均值为 0.20）。
	shareScore := 0.0
	if hasDelta && totalDeltaNW > 0 {
		avgShare := 1.0 / float64(n)
		finalShare := 0.0
		if totalNW > 0 {
			finalShare = nwVals[targetPos] / totalNW
		}
		deltaShare := deltaNWVals[targetPos] / totalDeltaNW
		effShare := 0.55*finalShare + 0.45*deltaShare
		shareScore = clampFloat((effShare-avgShare)/0.06, -1.0, 1.0)
	} else if totalNW > 0 {
		avgShare := 1.0 / float64(n)
		shareScore = clampFloat((nwVals[targetPos]/totalNW-avgShare)/0.06, -1.0, 1.0)
	}

	// 辅助贡献信号（插眼 + 辅助消耗金币 + 救人/治疗队友），仅在该阶段显著高于队均值时向 support 方向拉动。
	supportPull := 0.0
	avgWards := totalWards / float64(n)
	if phaseWards[targetPos] >= 3 && phaseWards[targetPos] > avgWards*1.35 {
		supportPull -= clampFloat((phaseWards[targetPos]-avgWards)/math.Max(avgWards, 4.0), 0.0, 1.0)
	}
	avgSupGold := totalSupGold / float64(n)
	if phaseSupGold[targetPos] >= 400 && phaseSupGold[targetPos] > avgSupGold*1.50 {
		supportPull -= 0.30
	}
	if valid[targetPos].allySaveCount >= 2 || valid[targetPos].allyHealTotal >= 2500 {
		supportPull -= 0.20
	}
	supportPull = clampFloat(supportPull, -1.0, 0.0)

	score := 0.45*nwScore + 0.30*lhScore + 0.15*shareScore + 0.10*supportPull
	return clampFloat(score, -1.0, 1.0), true
}

// normalizedRankScore 返回 vals[targetIdx] 在降序排名中的归一化分值：第 1 名 = +1.0，中间名 = 0.0，末名 = -1.0。
// 并列值取平均名次以消除索引偏置。
func normalizedRankScore(vals []float64, targetIdx int) float64 {
	n := len(vals)
	if n <= 1 {
		return 0
	}
	tv := vals[targetIdx]
	greater := 0
	equal := 0
	for _, v := range vals {
		if v > tv+1e-9 {
			greater++
		} else if math.Abs(v-tv) <= 1e-9 {
			equal++
		}
	}
	// 1-based 平均名次
	avgRank := float64(greater) + float64(equal+1)/2.0
	midRank := float64(n+1) / 2.0
	maxDev := float64(n-1) / 2.0
	if maxDev <= 0 {
		return 0
	}
	return (midRank - avgRank) / maxDev
}

func classifyPhaseRole(score float64) string {
	switch {
	case score >= roleCoreScoreThreshold:
		return RoleCore
	case score <= -roleCoreScoreThreshold:
		return RoleSupport
	default:
		return RoleFlex
	}
}

func deriveRoleArc(early, late string) string {
	switch {
	case early == RoleSupport && late == RoleCore:
		return RoleArcSupportToCore
	case early == RoleCore && late == RoleSupport:
		return RoleArcCoreToSupport
	case early == RoleCore || late == RoleCore:
		return RoleArcSteadyCore
	case early == RoleSupport || late == RoleSupport:
		return RoleArcSteadySupport
	default:
		return RoleArcFlex
	}
}

func clampFloat(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// supportRoleBoostForScene 返回辅助局在缺少高分击杀片段时对保护/控制/反手类场景的有界加分（0..maxBoost）。
func supportRoleBoostForScene(sceneType string, assistOnly bool, maxBoost int) int {
	if maxBoost <= 0 {
		return 0
	}
	if maxBoost > DefaultRoleBoostMax {
		maxBoost = DefaultRoleBoostMax
	}
	var raw int
	switch sceneType {
	case TypeClutchSave, TypeClutchInterrupt:
		raw = 8
	case TypeBigUltimate, TypeTPCountergank:
		raw = 6
	case TypeTeamfight:
		if assistOnly {
			// 30+4=34 < SoloKillScore(35)，确保纯助攻团战绝不会以分数反超单杀兜底。
			raw = 4
		}
	default:
		return 0
	}
	if raw > maxBoost {
		return maxBoost
	}
	return raw
}

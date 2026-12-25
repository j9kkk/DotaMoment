package analyzer

import (
	"math"
	"sort"
)

// SynthesizerConfig 控制 ClipSynthesizer 的 4 阶段合成策略。
type SynthesizerConfig struct {
	MaxClips             int     // 单局成片上限（默认 5）
	MinHighScoreClips    int     // 触发兜底的高分片段数量门槛（默认 2）
	HighScoreThreshold   int     // 高分片段判定门槛（默认 45）
	DefaultPreExpandSec  float64 // 全局兜底前扩秒数（默认 10.0）
	DefaultPostExpandSec float64 // 全局兜底后扩秒数（默认 5.0）
	SynergyBonusPerExtra int     // 每多融合一种不同高光类型的协同加分（默认 5）
	MaxSynergyBonus      int     // 协同加分上限（默认 15）
	EnableDurationTrim   bool    // 是否启用超长片段智能峰值裁切（默认 true）
	MinTrimDurationSec   float64 // 智能裁切的最短保留时长下限（默认 10.0）
	RoleBoostMax         int     // 辅助局在缺少高分击杀片段时的最大有界加分上限（默认 8，<=8）
}

// DefaultSynthesizerConfig 返回默认合成配置。
func DefaultSynthesizerConfig() SynthesizerConfig {
	return SynthesizerConfig{
		MaxClips:             MaxClips,
		MinHighScoreClips:    FallbackMinHighScoreClips,
		HighScoreThreshold:   HighScoreThreshold,
		DefaultPreExpandSec:  PreExpand,
		DefaultPostExpandSec: PostExpand,
		SynergyBonusPerExtra: 5,
		MaxSynergyBonus:      15,
		EnableDurationTrim:   true,
		MinTrimDurationSec:   10.0,
		RoleBoostMax:         DefaultRoleBoostMax,
	}
}

// ClipSynthesizer 将多 Detector 产出的 Moment 列表经 4 阶段流水线合成为最终 Clip 列表：
//  1. Dynamic Expand（按 Moment/SceneMeta/全局默认动态扩展并夹紧至 [0, DurationSec]）
//  2. Compound Merge（合并重叠区间，高优先级决定主类型，分值取 max + 有界协同加分，融合 Tags/KeyEvents/Reasons）
//  3. Smart Duration Cap Trim（超长片段按 KeyEvents 权重密度滑窗裁切，聚焦主角高潮动作）
//  4. Graded Fallback & Top-N Cap（分层兜底 + Top-N 筛选 + 按时间排序编号）
type ClipSynthesizer struct {
	cfg    SynthesizerConfig
	scenes map[string]SceneMeta
}

// NewClipSynthesizer 构造合成器。
func NewClipSynthesizer(cfg SynthesizerConfig, scenes map[string]SceneMeta) *ClipSynthesizer {
	if cfg.MaxClips <= 0 {
		cfg.MaxClips = MaxClips
	}
	if cfg.MinHighScoreClips < 0 {
		cfg.MinHighScoreClips = 0
	}
	if cfg.HighScoreThreshold <= 0 {
		cfg.HighScoreThreshold = HighScoreThreshold
	}
	if cfg.DefaultPreExpandSec <= 0 {
		cfg.DefaultPreExpandSec = PreExpand
	}
	if cfg.DefaultPostExpandSec <= 0 {
		cfg.DefaultPostExpandSec = PostExpand
	}
	if cfg.MinTrimDurationSec <= 0 {
		cfg.MinTrimDurationSec = 10.0
	}
	if cfg.MaxSynergyBonus < 0 {
		cfg.MaxSynergyBonus = 0
	}
	if cfg.SynergyBonusPerExtra < 0 {
		cfg.SynergyBonusPerExtra = 0
	}
	if cfg.RoleBoostMax < 0 {
		cfg.RoleBoostMax = 0
	}
	if cfg.RoleBoostMax > DefaultRoleBoostMax {
		cfg.RoleBoostMax = DefaultRoleBoostMax
	}
	return &ClipSynthesizer{cfg: cfg, scenes: scenes}
}

type synthCandidate struct {
	typ         string
	variant     string
	label       string
	start       float64
	end         float64
	rawStart    float64
	rawEnd      float64
	priority    int
	maxScore    int
	score       int
	roleBoost   int
	preExpand   float64
	postExpand  float64
	maxDur      float64
	targetKills int
	assistOnly  bool
	mergedTypes map[string]struct{}
	tags        []string
	keyEvents   []KeyEvent
	reasons     []string
}

func (s *ClipSynthesizer) lookupMeta(sceneType string) (SceneMeta, bool) {
	if s.scenes != nil {
		if m, ok := s.scenes[sceneType]; ok {
			return m, true
		}
	}
	return LookupScene(sceneType)
}

func (s *ClipSynthesizer) isFallbackMoment(m Moment) bool {
	if m.Type == TypeTeamfight && m.AssistOnly {
		return true
	}
	if m.Category == CategoryPrimary {
		return false
	}
	if m.Category == CategoryFallback {
		return true
	}
	if m.Type == TypeSoloKill {
		return true
	}
	if m.Category == "" {
		if meta, ok := s.lookupMeta(m.Type); ok && meta.Category == CategoryFallback {
			return true
		}
	}
	return false
}

func (s *ClipSynthesizer) effectiveMinClips(tl *MatchTimeline) int {
	minClips := s.cfg.MinHighScoreClips
	if tl != nil && minClips > 0 {
		switch {
		case tl.KillsCount >= 10:
			if minClips < 4 {
				minClips = 4
			}
		case tl.KillsCount >= 6:
			if minClips < 3 {
				minClips = 3
			}
		}
		if minClips > s.cfg.MaxClips {
			minClips = s.cfg.MaxClips
		}
	}
	return minClips
}

// Synthesize 执行 4 阶段合成并输出按 StartTick 升序编号的最终 Clips。
func (s *ClipSynthesizer) Synthesize(moments []Moment, tl *MatchTimeline) []Clip {
	if len(moments) == 0 {
		return nil
	}

	var tickRate float64 = 30
	var gameStartTick uint32
	var durationSec float64
	if tl != nil {
		if tl.TickRate > 0 {
			tickRate = tl.TickRate
		}
		gameStartTick = tl.GameStartTick
		durationSec = tl.DurationSec
	}

	var primaryMoments, fallbackMoments []Moment
	for _, m := range moments {
		if s.isFallbackMoment(m) {
			fallbackMoments = append(fallbackMoments, m)
		} else {
			primaryMoments = append(primaryMoments, m)
		}
	}

	// Stage 1 + 2 + 3 for primary moments.
	selected := s.expandAndMerge(primaryMoments, durationSec)
	for i := range selected {
		s.trimCandidate(&selected[i], durationSec)
	}

	// Optional bounded support role boost (D-07):
	// Only activates when match-dynamic RoleProfile confidently identifies a support game
	// AND high-score multi-kill clips are scarce (< 2). Never drops, gates, or displaces any kill clip.
	applySupportBoost := false
	if s.cfg.RoleBoostMax > 0 && tl != nil {
		rp := tl.RoleProfile()
		if rp.Confidence >= roleConfidenceThreshold && (rp.Arc == RoleArcSteadySupport || rp.Late == RoleSupport) {
			highKillClips := 0
			for _, c := range selected {
				if c.targetKills >= 2 && c.score >= s.cfg.HighScoreThreshold {
					highKillClips++
				}
			}
			if highKillClips < 2 {
				applySupportBoost = true
			}
		}
	}
	if applySupportBoost {
		for i := range selected {
			if boost := supportRoleBoostForScene(selected[i].typ, selected[i].assistOnly, s.cfg.RoleBoostMax); boost > 0 {
				selected[i].roleBoost = boost
				selected[i].score += boost
			}
		}
	}

	// Stage 4a: Graded Fallback (dynamic minimum clips based on match kill volume).
	// 使用未加分的原始分统计 highScoreCount，确保自定义 HighScoreThreshold 下角色加分不会减少兜底名额。
	effectiveMin := s.effectiveMinClips(tl)
	highScoreCount := 0
	for _, c := range selected {
		if c.score-c.roleBoost >= s.cfg.HighScoreThreshold {
			highScoreCount++
		}
	}
	if highScoreCount < effectiveMin && len(fallbackMoments) > 0 {
		need := effectiveMin - highScoreCount
		fbCands := s.expandAndMerge(fallbackMoments, durationSec)
		for i := range fbCands {
			s.trimCandidate(&fbCands[i], durationSec)
			if applySupportBoost {
				if boost := supportRoleBoostForScene(fbCands[i].typ, fbCands[i].assistOnly, s.cfg.RoleBoostMax); boost > 0 {
					fbCands[i].roleBoost = boost
					fbCands[i].score += boost
				}
			}
		}
		var nonOverlap []synthCandidate
		for _, fb := range fbCands {
			if !candidateOverlapsAny(fb, selected) {
				nonOverlap = append(nonOverlap, fb)
			}
		}
		picked := selectFallbackCandidates(nonOverlap, need, applySupportBoost)
		selected = append(selected, picked...)
	}

	if len(selected) == 0 {
		return nil
	}

	// Stage 4b: Top-N Cap.
	// 当启用了辅助加分时，先按未加分的原始分算出本可入选的击杀类片段并锁定名额，
	// 剩余名额再按加分后分值排序，确保角色加分绝不会挤掉任何击杀片段（D-07）。
	if len(selected) > s.cfg.MaxClips {
		selected = selectTopNCandidates(selected, s.cfg.MaxClips, applySupportBoost)
	}

	// Build final Clips ordered chronologically.
	clips := make([]Clip, 0, len(selected))
	for _, cand := range selected {
		startTick := SecToTick(cand.start, tickRate, gameStartTick)
		endTick := SecToTick(cand.end, tickRate, gameStartTick)
		if endTick <= startTick {
			endTick = startTick + 1
		}
		startSec := TickToSec(startTick, tickRate, gameStartTick)
		endSec := TickToSec(endTick, tickRate, gameStartTick)

		kes := finalizeClipKeyEvents(cand.keyEvents, startSec, endSec, tl)
		clips = append(clips, Clip{
			Type:      cand.typ,
			Variant:   cand.variant,
			Label:     cand.label,
			LabelCN:   sceneLabelCNFor(cand.typ, cand.label, s.scenes),
			StartTick: startTick,
			EndTick:   endTick,
			StartSec:  startSec,
			EndSec:    endSec,
			Score:     cand.score,
			KeyEvents: kes,
			Tags:      dedupStrings(cand.tags),
		})
	}

	sort.SliceStable(clips, func(i, j int) bool { return clips[i].StartTick < clips[j].StartTick })
	for i := range clips {
		clips[i].ID = clipID(i + 1)
	}
	return clips
}

// expandAndMerge executes Stage 1 (Dynamic Expand) and Stage 2 (Compound Merge).
func (s *ClipSynthesizer) expandAndMerge(moments []Moment, durationSec float64) []synthCandidate {
	if len(moments) == 0 {
		return nil
	}

	expanded := make([]synthCandidate, 0, len(moments))
	for _, m := range moments {
		rawStart := m.StartSec
		rawEnd := m.EndSec
		if rawEnd < rawStart {
			rawStart, rawEnd = rawEnd, rawStart
		}
		meta, hasMeta := s.lookupMeta(m.Type)

		pre := m.PreExpandSec
		if pre <= 0 {
			if hasMeta && meta.PreExpandSec > 0 {
				pre = meta.PreExpandSec
			} else {
				pre = s.cfg.DefaultPreExpandSec
			}
		}
		post := m.PostExpandSec
		if post <= 0 {
			if hasMeta && meta.PostExpandSec > 0 {
				post = meta.PostExpandSec
			} else {
				post = s.cfg.DefaultPostExpandSec
			}
		}
		maxDur := m.MaxDurationSec
		if maxDur <= 0 && hasMeta {
			maxDur = meta.MaxDurationSec
		}

		prio := m.Priority
		if prio == 0 && hasMeta {
			prio = meta.Priority
		}
		score := m.Score
		if score == 0 {
			if m.Type == TypeTeamfight && m.AssistOnly {
				score = AssistTeamfightScore
			} else if hasMeta {
				score = meta.BaseScore
			}
		}

		start := rawStart - pre
		if start < 0 {
			start = 0
		}
		end := rawEnd + post
		if durationSec > 0 && end > durationSec {
			end = durationSec
			if start >= end {
				start = math.Max(0, end-1.0)
			}
		}

		mt := map[string]struct{}{}
		if m.Type != "" {
			mt[m.Type] = struct{}{}
		}
		expanded = append(expanded, synthCandidate{
			typ:         m.Type,
			variant:     m.Variant,
			label:       sceneLabelFor(m.Type, s.scenes),
			start:       start,
			end:         end,
			rawStart:    rawStart,
			rawEnd:      rawEnd,
			priority:    prio,
			maxScore:    score,
			score:       score,
			preExpand:   pre,
			postExpand:  post,
			maxDur:      maxDur,
			targetKills: m.TargetKills,
			assistOnly:  m.AssistOnly,
			mergedTypes: mt,
			tags:        append([]string(nil), m.Tags...),
			keyEvents:   append([]KeyEvent(nil), m.KeyEvents...),
			reasons:     append([]string(nil), m.Reasons...),
		})
	}

	sort.SliceStable(expanded, func(i, j int) bool {
		if expanded[i].start != expanded[j].start {
			return expanded[i].start < expanded[j].start
		}
		if expanded[i].priority != expanded[j].priority {
			return expanded[i].priority > expanded[j].priority
		}
		return expanded[i].score > expanded[j].score
	})

	merged := make([]synthCandidate, 0, len(expanded))
	for _, cur := range expanded {
		if n := len(merged); n > 0 && cur.start <= merged[n-1].end {
			prev := &merged[n-1]
			if cur.end > prev.end {
				prev.end = cur.end
			}
			if cur.rawStart < prev.rawStart {
				prev.rawStart = cur.rawStart
			}
			if cur.rawEnd > prev.rawEnd {
				prev.rawEnd = cur.rawEnd
			}
			if cur.preExpand > prev.preExpand {
				prev.preExpand = cur.preExpand
			}
			if cur.postExpand > prev.postExpand {
				prev.postExpand = cur.postExpand
			}
			if cur.maxDur > prev.maxDur {
				prev.maxDur = cur.maxDur
			}
			if cur.targetKills > prev.targetKills {
				prev.targetKills = cur.targetKills
			}
			prev.assistOnly = prev.assistOnly && cur.assistOnly

			// Highest priority determines type & label (tie-break by score).
			// Preserve hero signature Variant across compound merges unless a higher-priority
			// moment brings its own non-empty Variant.
			if cur.priority > prev.priority || (cur.priority == prev.priority && cur.maxScore > prev.maxScore) {
				prev.typ = cur.typ
				if cur.variant != "" {
					prev.variant = cur.variant
				}
				prev.label = cur.label
				prev.priority = cur.priority
			} else if prev.variant == "" && cur.variant != "" {
				prev.variant = cur.variant
			}

			// Score = max(member scores) + bounded synergy bonus for distinct merged scene types.
			if cur.maxScore > prev.maxScore {
				prev.maxScore = cur.maxScore
			}
			for t := range cur.mergedTypes {
				prev.mergedTypes[t] = struct{}{}
			}
			synergy := 0
			if extra := len(prev.mergedTypes) - 1; extra > 0 && s.cfg.SynergyBonusPerExtra > 0 {
				synergy = extra * s.cfg.SynergyBonusPerExtra
				if synergy > s.cfg.MaxSynergyBonus {
					synergy = s.cfg.MaxSynergyBonus
				}
			}
			prev.score = prev.maxScore + synergy

			prev.tags = dedupStrings(append(prev.tags, cur.tags...))
			prev.keyEvents = mergeKeyEvents(prev.keyEvents, cur.keyEvents)
			prev.reasons = dedupStrings(append(prev.reasons, cur.reasons...))
			continue
		}
		cur.tags = dedupStrings(cur.tags)
		cur.keyEvents = mergeKeyEvents(cur.keyEvents, nil)
		cur.reasons = dedupStrings(cur.reasons)
		merged = append(merged, cur)
	}
	return merged
}

// trimCandidate executes Stage 3 (Smart Duration Cap Trim).
func (s *ClipSynthesizer) trimCandidate(cand *synthCandidate, durationSec float64) {
	if !s.cfg.EnableDurationTrim || cand.maxDur <= 0 {
		return
	}
	maxW := math.Max(cand.maxDur, s.cfg.MinTrimDurationSec)
	if cand.end-cand.start <= maxW+1e-6 {
		return
	}

	// Collect key events inside [cand.start, cand.end].
	var inRange []KeyEvent
	for _, ke := range cand.keyEvents {
		if ke.Sec >= cand.start-0.05 && ke.Sec <= cand.end+0.05 {
			inRange = append(inRange, ke)
		}
	}
	sort.SliceStable(inRange, func(i, j int) bool { return inRange[i].Sec < inRange[j].Sec })

	var winStart, winEnd float64
	if len(inRange) == 0 {
		mid := (cand.rawStart + cand.rawEnd) / 2
		winStart = mid - maxW/2
		winEnd = mid + maxW/2
	} else {
		// Find core span [inRange[i].Sec, inRange[j].Sec] <= maxW maximizing total KeyEvent weight.
		bestWeight := -1.0
		bestClimax := -1
		bestSpan := math.MaxFloat64
		bestEndSec := -1.0
		bestI, bestJ := 0, 0

		for i := 0; i < len(inRange); i++ {
			wSum := 0.0
			climaxCnt := 0
			for j := i; j < len(inRange); j++ {
				span := inRange[j].Sec - inRange[i].Sec
				if span > maxW {
					break
				}
				wSum += effectiveKeyEventWeight(inRange[j])
				if isClimaxKeyEvent(inRange[j]) {
					climaxCnt++
				}
				better := false
				switch {
				case wSum > bestWeight+1e-6:
					better = true
				case math.Abs(wSum-bestWeight) <= 1e-6 && climaxCnt != bestClimax:
					better = climaxCnt > bestClimax
				case math.Abs(wSum-bestWeight) <= 1e-6 && climaxCnt == bestClimax && math.Abs(span-bestSpan) > 1e-6:
					better = span < bestSpan
				case math.Abs(wSum-bestWeight) <= 1e-6 && climaxCnt == bestClimax && math.Abs(span-bestSpan) <= 1e-6:
					better = inRange[j].Sec > bestEndSec
				}
				if better {
					bestWeight = wSum
					bestClimax = climaxCnt
					bestSpan = span
					bestEndSec = inRange[j].Sec
					bestI = i
					bestJ = j
				}
			}
		}

		coreStart := inRange[bestI].Sec
		coreEnd := inRange[bestJ].Sec
		slack := maxW - (coreEnd - coreStart)
		if slack < 0 {
			slack = 0
		}

		maxLead := cand.preExpand
		if maxLead <= 0 {
			maxLead = s.cfg.DefaultPreExpandSec
		}
		maxTail := cand.postExpand
		if maxTail <= 0 {
			maxTail = s.cfg.DefaultPostExpandSec
		}

		var lead, tail float64
		if maxLead+maxTail <= slack {
			lead = maxLead
			tail = maxTail
		} else if maxLead+maxTail > 0 {
			lead = slack * (maxLead / (maxLead + maxTail))
			tail = slack - lead
		}
		winStart = coreStart - lead
		winEnd = coreEnd + tail
	}

	// Clamp [winStart, winEnd] inside [cand.start, cand.end] while keeping duration <= maxW.
	if winStart < cand.start {
		shift := cand.start - winStart
		winStart = cand.start
		winEnd = math.Min(cand.end, winEnd+shift)
	}
	if winEnd > cand.end {
		shift := winEnd - cand.end
		winEnd = cand.end
		winStart = math.Max(cand.start, winStart-shift)
	}
	if winStart < 0 {
		winStart = 0
	}
	if durationSec > 0 && winEnd > durationSec {
		winEnd = durationSec
	}
	if winEnd-winStart > maxW {
		winStart = winEnd - maxW
		if winStart < cand.start {
			winStart = cand.start
			winEnd = math.Min(cand.end, winStart+maxW)
		}
	}

	cand.start = winStart
	cand.end = winEnd
	cand.keyEvents = filterKeyEventsInRange(cand.keyEvents, winStart, winEnd)
}

func fallbackRankLess(a, b synthCandidate, useUnboosted bool) bool {
	scoreA := a.score
	scoreB := b.score
	if useUnboosted {
		scoreA -= a.roleBoost
		scoreB -= b.roleBoost
	}
	if scoreA != scoreB {
		return scoreA > scoreB
	}
	if a.targetKills != b.targetKills {
		return a.targetKills > b.targetKills
	}
	rawSpanA := a.rawEnd - a.rawStart
	rawSpanB := b.rawEnd - b.rawStart
	if math.Abs(rawSpanA-rawSpanB) > 1e-6 {
		return rawSpanA < rawSpanB
	}
	return a.start > b.start
}

// selectFallbackCandidates 从不与主候选重叠的兜底候选中贪心选出最多 need 段。
// 当 protectUnboostedKills=true 时，先按未加分原始分模拟贪心选择并锁定所有击杀类候选，
// 再在剩余名额内按加分后分值选出不重叠的功能候选，确保兜底阶段角色加分绝不挤掉任何击杀片段。
func selectFallbackCandidates(nonOverlap []synthCandidate, need int, protectUnboostedKills bool) []synthCandidate {
	if need <= 0 || len(nonOverlap) == 0 {
		return nil
	}
	if !protectUnboostedKills {
		ordered := make([]synthCandidate, len(nonOverlap))
		copy(ordered, nonOverlap)
		sort.SliceStable(ordered, func(i, j int) bool {
			return fallbackRankLess(ordered[i], ordered[j], false)
		})
		var picked []synthCandidate
		for _, fb := range ordered {
			if len(picked) >= need {
				break
			}
			if candidateOverlapsAny(fb, picked) {
				continue
			}
			picked = append(picked, fb)
		}
		return picked
	}

	// 1. 按未加分原始分模拟选择，找出本可入选的兜底集合，锁定其中所有击杀类片段。
	idxByUnboosted := make([]int, len(nonOverlap))
	for i := range nonOverlap {
		idxByUnboosted[i] = i
	}
	sort.SliceStable(idxByUnboosted, func(i, j int) bool {
		return fallbackRankLess(nonOverlap[idxByUnboosted[i]], nonOverlap[idxByUnboosted[j]], true)
	})
	var unboostedPicked []synthCandidate
	var unboostedIdx []int
	for _, idx := range idxByUnboosted {
		if len(unboostedPicked) >= need {
			break
		}
		if candidateOverlapsAny(nonOverlap[idx], unboostedPicked) {
			continue
		}
		unboostedPicked = append(unboostedPicked, nonOverlap[idx])
		unboostedIdx = append(unboostedIdx, idx)
	}

	protected := make([]bool, len(nonOverlap))
	var picked []synthCandidate
	for _, idx := range unboostedIdx {
		if isKillCandidate(nonOverlap[idx]) {
			protected[idx] = true
			picked = append(picked, nonOverlap[idx])
		}
	}
	if len(picked) >= need {
		return picked[:need]
	}

	// 2. 剩余兜底名额由非受保护候选按加分后分值竞争（且不与已锁定片段重叠）。
	remaining := make([]synthCandidate, 0, len(nonOverlap)-len(picked))
	for i, c := range nonOverlap {
		if !protected[i] {
			remaining = append(remaining, c)
		}
	}
	sort.SliceStable(remaining, func(i, j int) bool {
		return fallbackRankLess(remaining[i], remaining[j], false)
	})
	for _, fb := range remaining {
		if len(picked) >= need {
			break
		}
		if candidateOverlapsAny(fb, picked) {
			continue
		}
		picked = append(picked, fb)
	}
	return picked
}

func candidateRankLess(a, b synthCandidate, useUnboosted bool) bool {
	scoreA := a.score
	scoreB := b.score
	if useUnboosted {
		scoreA -= a.roleBoost
		scoreB -= b.roleBoost
	}
	if scoreA != scoreB {
		return scoreA > scoreB
	}
	rawSpanA := a.rawEnd - a.rawStart
	rawSpanB := b.rawEnd - b.rawStart
	if math.Abs(rawSpanA-rawSpanB) > 1e-6 {
		return rawSpanA < rawSpanB
	}
	if a.targetKills != b.targetKills {
		return a.targetKills > b.targetKills
	}
	return a.start < b.start
}

func isKillCandidate(c synthCandidate) bool {
	if c.targetKills > 0 {
		return true
	}
	switch c.typ {
	case TypeRampage, TypeUltraKill, TypeTripleKill, TypeDoubleKill,
		TypeSoloKill, TypeSkirmish, TypeClutchKill, TypeSkillshotKill,
		TypeBurstDelete, TypeSoloOutplay, TypeGodlike,
		"first_blood", "shutdown":
		return true
	default:
		return false
	}
}

func selectTopNCandidates(cands []synthCandidate, maxClips int, protectUnboostedKills bool) []synthCandidate {
	if len(cands) <= maxClips {
		return cands
	}
	if !protectUnboostedKills {
		sort.SliceStable(cands, func(i, j int) bool {
			return candidateRankLess(cands[i], cands[j], false)
		})
		return cands[:maxClips]
	}

	// 计算无角色加分时的 Top-N 索引，将其中的击杀类片段标为受保护。
	idxByUnboosted := make([]int, len(cands))
	for i := range cands {
		idxByUnboosted[i] = i
	}
	sort.SliceStable(idxByUnboosted, func(i, j int) bool {
		return candidateRankLess(cands[idxByUnboosted[i]], cands[idxByUnboosted[j]], true)
	})
	protected := make([]bool, len(cands))
	out := make([]synthCandidate, 0, maxClips)
	for _, idx := range idxByUnboosted[:maxClips] {
		if isKillCandidate(cands[idx]) {
			protected[idx] = true
			out = append(out, cands[idx])
		}
	}
	if len(out) >= maxClips {
		return out[:maxClips]
	}

	// 剩余名额由非受保护候选按加分后的分值竞争（角色加分只在功能/非受保护片段间排序）。
	remaining := make([]synthCandidate, 0, len(cands)-len(out))
	for i, c := range cands {
		if !protected[i] {
			remaining = append(remaining, c)
		}
	}
	sort.SliceStable(remaining, func(i, j int) bool {
		return candidateRankLess(remaining[i], remaining[j], false)
	})
	need := maxClips - len(out)
	if need > len(remaining) {
		need = len(remaining)
	}
	return append(out, remaining[:need]...)
}

func candidateOverlapsAny(target synthCandidate, existing []synthCandidate) bool {
	for _, c := range existing {
		if target.start <= c.end && c.start <= target.end {
			return true
		}
	}
	return false
}

func effectiveKeyEventWeight(ke KeyEvent) float64 {
	if ke.Weight > 0 {
		return ke.Weight
	}
	switch {
	case ke.Role == KeyEventRoleClimax:
		return 5.0
	case ke.Role == KeyEventRoleSetup:
		return 3.0
	case ke.Role == KeyEventRoleAftermath:
		return 2.0
	case ke.Type == "kill" || ke.Type == TypeAegisSnatch || ke.Type == TypeGodlike:
		return 5.0
	case ke.Type == "assist":
		return 2.0
	default:
		return 1.5
	}
}

func isClimaxKeyEvent(ke KeyEvent) bool {
	if ke.Role == KeyEventRoleClimax {
		return true
	}
	return ke.Type == "kill" || ke.Type == TypeAegisSnatch || ke.Type == TypeGodlike
}

func filterKeyEventsInRange(events []KeyEvent, lo, hi float64) []KeyEvent {
	var out []KeyEvent
	for _, ke := range events {
		if ke.Sec >= lo-0.05 && ke.Sec <= hi+0.05 {
			out = append(out, ke)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Sec < out[j].Sec })
	return out
}

// mergeKeyEvents 合并并去重关键事件（0.25s 内同 Type 且同 Target 视为同一事件，保留信息更完整者）。
func mergeKeyEvents(a, b []KeyEvent) []KeyEvent {
	all := make([]KeyEvent, 0, len(a)+len(b))
	all = append(all, a...)
	all = append(all, b...)
	if len(all) == 0 {
		return nil
	}
	sort.SliceStable(all, func(i, j int) bool {
		if all[i].Sec != all[j].Sec {
			return all[i].Sec < all[j].Sec
		}
		return all[i].Type < all[j].Type
	})
	out := make([]KeyEvent, 0, len(all))
	for _, ke := range all {
		merged := false
		for i := len(out) - 1; i >= 0 && ke.Sec-out[i].Sec <= 0.25; i-- {
			if out[i].Type == ke.Type && out[i].Target == ke.Target {
				if ke.Weight > out[i].Weight {
					out[i].Weight = ke.Weight
				}
				if out[i].Role == "" {
					out[i].Role = ke.Role
				}
				if out[i].Detail == "" {
					out[i].Detail = ke.Detail
				}
				if out[i].TargetSlot == nil {
					out[i].TargetSlot = ke.TargetSlot
				}
				merged = true
				break
			}
		}
		if !merged {
			out = append(out, ke)
		}
	}
	return out
}

func finalizeClipKeyEvents(events []KeyEvent, startSec, endSec float64, tl *MatchTimeline) []KeyEvent {
	inRange := filterKeyEventsInRange(mergeKeyEvents(events, nil), startSec, endSec)

	// 若仅有非助攻主事件则保留；若为空且存在时间线，回退挂载主角直接击杀或助攻时刻。
	if len(inRange) == 0 && tl != nil && tl.Target != nil {
		var fallback []KeyEvent
		for _, k := range tl.Kills {
			if k.Attacker == tl.Target.HeroNPC && k.Sec >= startSec-0.05 && k.Sec <= endSec+0.05 {
				fallback = append(fallback, KeyEvent{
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
		if len(fallback) == 0 {
			for _, ed := range tl.EnemyDeaths {
				if ed.TargetParticipated && !ed.TargetKilled && ed.Sec >= startSec-0.05 && ed.Sec <= endSec+0.05 {
					fallback = append(fallback, KeyEvent{
						Sec:        round2(ed.Sec),
						Type:       "assist",
						Target:     ed.Victim,
						Role:       KeyEventRoleAftermath,
						Weight:     2.0,
						TargetSlot: tl.SlotOfNPC(ed.Victim),
					})
				}
			}
		}
		inRange = filterKeyEventsInRange(mergeKeyEvents(fallback, nil), startSec, endSec)
	}
	return inRange
}

func dedupStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s == "" {
			continue
		}
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

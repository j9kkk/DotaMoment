package analyzer

import (
	"fmt"
	"math"
	"sort"
)

// AegisSnatchDetector 识别极限抢盾（敌方击杀 Roshan 后 20s 内由目标玩家拾取不朽盾）。
type AegisSnatchDetector struct{}

func (AegisSnatchDetector) ID() string { return TypeAegisSnatch }

func (AegisSnatchDetector) Meta() SceneMeta {
	m, _ := LookupScene(TypeAegisSnatch)
	return m
}

func (AegisSnatchDetector) Detect(tl *MatchTimeline) []Moment {
	if tl == nil || tl.Target == nil {
		return nil
	}
	meta := AegisSnatchDetector{}.Meta()

	var roshanPts []AegisPoint
	for _, rs := range tl.Roshans {
		if rs.KillerTeam == TeamRadiant || rs.KillerTeam == TeamDire {
			roshanPts = append(roshanPts, AegisPoint{Sec: rs.Sec, P1: rs.KillerTeam})
		}
	}

	// 融合 ChatEvent AEGIS 与 CombatLog AEGIS_TAKEN，2s 内同玩家去重。
	var aegisPts []AegisPoint
	for _, ag := range tl.AegisPickups {
		idx := ag.PlayerIdx
		if idx < 0 && ag.HeroNPC != "" {
			if mapped, ok := tl.PlayerOfNPC[ag.HeroNPC]; ok {
				idx = mapped
			}
		}
		if idx < 0 {
			continue
		}
		dup := false
		for _, prev := range aegisPts {
			if prev.P1 == idx && math.Abs(prev.Sec-ag.Sec) <= 2.0 {
				dup = true
				break
			}
		}
		if !dup {
			aegisPts = append(aegisPts, AegisPoint{Sec: ag.Sec, P1: idx})
		}
	}

	events := AegisSnatchEvents(roshanPts, aegisPts, tl.TargetIdx(), tl.TargetTeam(), roshanToAegisWindow)
	if len(events) == 0 {
		return nil
	}
	out := make([]Moment, 0, len(events))
	for _, ev := range events {
		out = append(out, Moment{
			Type:           TypeAegisSnatch,
			StartSec:       ev.StartSec,
			EndSec:         ev.EndSec,
			Score:          meta.BaseScore,
			Priority:       meta.Priority,
			Category:       meta.Category,
			PreExpandSec:   meta.PreExpandSec,
			PostExpandSec:  meta.PostExpandSec,
			MaxDurationSec: meta.MaxDurationSec,
			Tags:           []string{"objective", TypeAegisSnatch},
			KeyEvents: []KeyEvent{
				{
					Sec:    round2(ev.StartSec),
					Type:   TypeAegisSnatch,
					Role:   KeyEventRoleClimax,
					Weight: 10.0,
				},
			},
			Reasons: []string{"aegis_snatch"},
		})
	}
	return out
}

// RoshanWipeDetector 识别肉山团灭（Roshan 死亡 ±30s 内敌方阵亡 >=3 名且目标玩家参与 >=1 次）。
type RoshanWipeDetector struct{}

func (RoshanWipeDetector) ID() string { return TypeRoshanWipe }

func (RoshanWipeDetector) Meta() SceneMeta {
	m, _ := LookupScene(TypeRoshanWipe)
	return m
}

func (RoshanWipeDetector) Detect(tl *MatchTimeline) []Moment {
	if tl == nil || tl.Target == nil {
		return nil
	}
	meta := RoshanWipeDetector{}.Meta()

	roshanSecs := make([]float64, 0, len(tl.Roshans))
	for _, rs := range tl.Roshans {
		if rs.Sec > 0 {
			roshanSecs = append(roshanSecs, rs.Sec)
		}
	}

	events := RoshanWipeEvents(roshanSecs, tl.EnemyDeaths)
	if len(events) == 0 {
		return nil
	}
	out := make([]Moment, 0, len(events))
	for _, ev := range events {
		out = append(out, Moment{
			Type:           TypeRoshanWipe,
			StartSec:       ev.StartSec,
			EndSec:         ev.EndSec,
			Score:          meta.BaseScore,
			Priority:       meta.Priority,
			Category:       meta.Category,
			PreExpandSec:   meta.PreExpandSec,
			PostExpandSec:  meta.PostExpandSec,
			MaxDurationSec: meta.MaxDurationSec,
			TargetKills:    ev.TargetKills,
			Tags:           []string{"objective", TypeRoshanWipe},
			Reasons:        []string{fmt.Sprintf("roshan_wipe (kills=%d)", ev.TargetKills)},
		})
	}
	return out
}

// AegisSnatchEvents 判定「抢盾」：Roshan 被敌对阵营击杀后 window 秒内由目标玩家拾取不朽盾。
func AegisSnatchEvents(roshans, aegises []AegisPoint, targetIdx int, targetTeam int, window float64) []Event {
	var events []Event
	for _, rs := range roshans {
		if rs.P1 != TeamRadiant && rs.P1 != TeamDire {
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

// RoshanWipeEvents 检测肉山团灭：Roshan 死亡前后 ±30s 内敌方真实英雄阵亡 >=3 名且目标玩家参与 >=1 次。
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

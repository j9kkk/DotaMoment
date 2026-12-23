package analyzer

import (
	"fmt"
	"math"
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

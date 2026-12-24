package analyzer

import (
	"os"
	"sort"
	"strings"
)

const (
	maxCameraCues             = 2
	minCameraCueSpacingSec    = 1.8
	minSkillshotCueClipDurSec = 4.5
)

func cameraCuesEnabled() bool {
	return strings.TrimSpace(os.Getenv("ENABLE_CAMERA_CUES")) != "0"
}

// CameraRule 描述一条基于 Clip 标签/类型的镜头模式规则（L2 优先级）。
type CameraRule struct {
	Name        string
	RequireTags []string // 命中任一标签即匹配（为空表示不限制标签）
	MatchTypes  []string // 命中任一场景类型即匹配（为空表示不限制类型）
	Mode        ViewMode
	Reason      string
}

// DirectorConfig 控制 CameraDirector 的四级决策优先级：
//
//	L1 ForceMode > L2 Rules > L3 SceneDefaults > L4 DefaultMode (默认 hero_chase)
type DirectorConfig struct {
	ForceMode     ViewMode            // L1: 全局强制覆盖模式
	Rules         []CameraRule        // L2: 按顺序评估的标签/类型规则
	SceneDefaults map[string]ViewMode // L3: 按场景类型的默认模式
	DefaultMode   ViewMode            // L4: 全局兜底模式（默认 hero_chase）
}

// DefaultDirectorConfig 返回默认镜头导演配置：
// 远距离/屏外盲杀/跳刀预判等依赖玩家视角拉屏的高光自动切换为 player_view，其余默认 hero_chase。
func DefaultDirectorConfig() DirectorConfig {
	return DirectorConfig{
		Rules: []CameraRule{
			{
				Name:        "skillshot_long_range",
				RequireTags: []string{"long_range", "blink_read", "fog_blind", "offscreen_kill", "global_snipe", "fog_prediction", "camera_pan"},
				Mode:        ViewModePlayerView,
				Reason:      "rule:skillshot_long_range",
			},
		},
		SceneDefaults: map[string]ViewMode{},
		DefaultMode:   ViewModeHeroChase,
	}
}

// CameraDirector 负责在 Clip 合成后独立决策镜头模式，与具体 Detector 完全解耦。
type CameraDirector struct {
	cfg DirectorConfig
}

// NewCameraDirector 构造镜头导演。
func NewCameraDirector(cfg DirectorConfig) *CameraDirector {
	if cfg.DefaultMode == "" {
		cfg.DefaultMode = ViewModeHeroChase
	}
	return &CameraDirector{cfg: cfg}
}

// Plan 为单段 Clip 生成 CameraPlan。
func (d *CameraDirector) Plan(clip Clip, tl *MatchTimeline) *CameraPlan {
	// L1: 全局强制覆盖
	if d.cfg.ForceMode != "" {
		return &CameraPlan{
			Mode:   d.cfg.ForceMode,
			Reason: "force_mode",
		}
	}

	// L2: 标签/类型规则（按声明顺序首次命中生效）
	for _, rule := range d.cfg.Rules {
		if rule.Mode == "" {
			continue
		}
		if ruleMatchesClip(rule, clip) {
			reason := rule.Reason
			if reason == "" {
				reason = "rule:" + rule.Name
			}
			plan := &CameraPlan{
				Mode:   rule.Mode,
				Reason: reason,
			}
			d.attachCues(plan, clip, tl)
			return plan
		}
	}

	// L2b: skillshot_kill 若无显式远距/盲杀标签但时间线实测击杀距离 >= 1600，同样切换为 player_view。
	if clip.Type == TypeSkillshotKill && tl != nil && tl.Target != nil {
		targetNPC := tl.TargetNPC()
		for _, k := range tl.Kills {
			if k.Attacker != targetNPC || k.Sec < clip.StartSec-0.05 || k.Sec > clip.EndSec+0.05 {
				continue
			}
			dist := k.Distance
			if dist <= 0 {
				if distVal, ok := tl.DistanceBetween(k.Attacker, k.Target, k.Sec); ok {
					dist = distVal
				}
			}
			if dist >= 1600.0 {
				plan := &CameraPlan{
					Mode:   ViewModePlayerView,
					Reason: "rule:skillshot_long_range",
				}
				d.attachCues(plan, clip, tl)
				return plan
			}
		}
	}

	// L3: 场景级默认模式
	if len(d.cfg.SceneDefaults) > 0 {
		if mode, ok := d.cfg.SceneDefaults[clip.Type]; ok && mode != "" {
			plan := &CameraPlan{
				Mode:   mode,
				Reason: "scene_default:" + clip.Type,
			}
			d.attachCues(plan, clip, tl)
			return plan
		}
	}

	// L4: 全局兜底模式
	mode := d.cfg.DefaultMode
	if mode == "" {
		mode = ViewModeHeroChase
	}
	plan := &CameraPlan{
		Mode:   mode,
		Reason: "default",
	}
	d.attachCues(plan, clip, tl)
	return plan
}

// attachCues 在 ENABLE_CAMERA_CUES != "0" 时为特定高光场景生成确定性镜头切换 Cues
// （单段最多 2 条，相邻间距 >= 1.8s，且首条不早于 1.8s）。
func (d *CameraDirector) attachCues(plan *CameraPlan, clip Clip, tl *MatchTimeline) {
	if plan == nil || !cameraCuesEnabled() {
		return
	}
	clipDur := clip.EndSec - clip.StartSec

	var rawCues []CameraCue
	switch clip.Type {
	case TypeSkillshotKill:
		// 远距/盲狙 skillshot_kill 以 player_view 起手，在命中前 0.3s（或命中点）切回 hero_chase 展示后续收割。
		if plan.Mode == ViewModePlayerView && clipDur >= minSkillshotCueClipDurSec {
			if impactSec, ok := findSkillshotImpactSec(clip, tl); ok {
				impactOffset := impactSec - clip.StartSec
				atSec := round2(impactOffset - 0.3)
				if atSec < minCameraCueSpacingSec && impactOffset >= minCameraCueSpacingSec {
					atSec = round2(impactOffset)
				}
				if atSec >= minCameraCueSpacingSec && atSec <= clipDur-0.5 {
					rawCues = append(rawCues, CameraCue{
						AtSec: atSec,
						Mode:  ViewModeHeroChase,
					})
				}
			}
		}

	case TypeTPCountergank:
		// 千里支援以 player_view 观察战场切屏起手，TP 落地瞬间切换为 hero_chase 贴身跟拍反打。
		if tpSec, ok := findTPArrivalSec(clip, tl); ok {
			tpOffset := round2(tpSec - clip.StartSec)
			if tpOffset >= minCameraCueSpacingSec && (clipDur <= 0 || tpOffset <= clipDur-0.5) {
				if plan.Reason == "default" {
					plan.Mode = ViewModePlayerView
					plan.Reason = "rule:tp_countergank"
				}
				rawCues = append(rawCues, CameraCue{
					AtSec: tpOffset,
					Mode:  ViewModeHeroChase,
				})
			}
		}
	}

	if len(rawCues) > 0 {
		plan.Cues = sanitizeCameraCues(rawCues, clipDur)
	}
}

func findSkillshotImpactSec(clip Clip, tl *MatchTimeline) (float64, bool) {
	for _, ke := range clip.KeyEvents {
		if ke.Type == "kill" && ke.Sec >= clip.StartSec-0.05 && ke.Sec <= clip.EndSec+0.05 {
			return ke.Sec, true
		}
	}
	if tl != nil && tl.Target != nil {
		targetNPC := tl.TargetNPC()
		for _, k := range tl.Kills {
			if k.Attacker == targetNPC && k.Sec >= clip.StartSec-0.05 && k.Sec <= clip.EndSec+0.05 {
				return k.Sec, true
			}
		}
	}
	return 0, false
}

func findTPArrivalSec(clip Clip, tl *MatchTimeline) (float64, bool) {
	for _, ke := range clip.KeyEvents {
		if ke.Type == "tp_arrival" && ke.Sec >= clip.StartSec-0.05 && ke.Sec <= clip.EndSec+0.05 {
			return ke.Sec, true
		}
	}
	if tl != nil && tl.Target != nil {
		targetNPC := tl.TargetNPC()
		for _, tp := range tl.Teleports {
			if tp.Hero == targetNPC && tp.Sec >= clip.StartSec-0.05 && tp.Sec <= clip.EndSec+0.05 {
				return tp.Sec, true
			}
		}
	}
	return 0, false
}

func sanitizeCameraCues(cues []CameraCue, clipDur float64) []CameraCue {
	if len(cues) == 0 {
		return nil
	}
	sorted := make([]CameraCue, len(cues))
	copy(sorted, cues)
	sort.SliceStable(sorted, func(i, j int) bool {
		return sorted[i].AtSec < sorted[j].AtSec
	})
	var out []CameraCue
	lastAt := -1e9
	for _, c := range sorted {
		at := round2(c.AtSec)
		if at < minCameraCueSpacingSec {
			continue
		}
		if clipDur > 0 && at > clipDur-0.5 {
			continue
		}
		if len(out) > 0 && at-lastAt < minCameraCueSpacingSec-1e-6 {
			continue
		}
		c.AtSec = at
		out = append(out, c)
		lastAt = at
		if len(out) >= maxCameraCues {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// PlanAll 为一批 Clip 批量填充 Camera 字段。
func (d *CameraDirector) PlanAll(clips []Clip, tl *MatchTimeline) {
	for i := range clips {
		clips[i].Camera = d.Plan(clips[i], tl)
	}
}

func ruleMatchesClip(rule CameraRule, clip Clip) bool {
	if len(rule.MatchTypes) > 0 {
		typeMatched := false
		for _, t := range rule.MatchTypes {
			if t == clip.Type {
				typeMatched = true
				break
			}
		}
		if !typeMatched {
			return false
		}
	}
	if len(rule.RequireTags) > 0 {
		tagMatched := false
		for _, want := range rule.RequireTags {
			for _, have := range clip.Tags {
				if have == want {
					tagMatched = true
					break
				}
			}
			if tagMatched {
				break
			}
		}
		if !tagMatched {
			return false
		}
	}
	return len(rule.MatchTypes) > 0 || len(rule.RequireTags) > 0
}

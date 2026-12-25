package analyzer

import (
	"math"
	"os"
	"sort"
	"strings"
)

const (
	maxCameraCues             = 2
	minCameraCueSpacingSec    = 1.8
	minSkillshotCueClipDurSec = 4.5
	playerViewSummaryTag      = "（第一视角）"
)

func cameraCuesEnabled() bool {
	return strings.TrimSpace(os.Getenv("ENABLE_CAMERA_CUES")) != "0"
}

// AllowPlayerViewEnabled 控制是否允许镜头导演与规范化迁移保留 player_view（第一视角）。
// 仅当环境变量 ALLOW_PLAYER_VIEW 显式设为 1 / true / yes / on（大小写不敏感）时返回 true，默认 false。
func AllowPlayerViewEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("ALLOW_PLAYER_VIEW"))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func cloneCameraPlan(plan *CameraPlan) *CameraPlan {
	if plan == nil {
		return nil
	}
	cp := &CameraPlan{
		Mode:   plan.Mode,
		Reason: plan.Reason,
	}
	if len(plan.Cues) > 0 {
		cp.Cues = make([]CameraCue, len(plan.Cues))
		for i, c := range plan.Cues {
			if c.SubjectSlot != nil {
				slot := *c.SubjectSlot
				c.SubjectSlot = &slot
			}
			cp.Cues[i] = c
		}
	}
	return cp
}

func canonicalViewMode(raw ViewMode) ViewMode {
	switch ViewMode(strings.ToLower(strings.TrimSpace(string(raw)))) {
	case ViewModePlayerView:
		return ViewModePlayerView
	case ViewModeDirected:
		return ViewModeDirected
	case ViewModeFree:
		return ViewModeFree
	default:
		return ViewModeHeroChase
	}
}

// NormalizeCameraPlan 对单段 CameraPlan 执行幂等迁移，返回深拷贝后的新指针（plan == nil 时返回 nil）。
// 会先对 Reason 做 TrimSpace、对 Mode 与各 Cue.Mode 做 TrimSpace+ToLower 规范化（空或未知模式归为 hero_chase）；
// 当 AllowPlayerViewEnabled() 为 false 时（不信任任何外部序列化传入的 Reason，包括 "force_mode"）：
//   - 将 player_view 迁移为 hero_chase；
//   - 将 cues 中的 player_view 迁移为 hero_chase；
//   - 若最终 plan.Mode == hero_chase，过滤掉无意义的纯切回兜底 cue（Mode==hero_chase && SubjectSlot==nil && !ShoulderView）。
// 说明：显式配置的 L1 DirectorConfig.ForceMode 在 CameraDirector.Plan 中直接生效，不经过本函数。
func NormalizeCameraPlan(plan *CameraPlan) *CameraPlan {
	if plan == nil {
		return nil
	}
	out := cloneCameraPlan(plan)
	out.Reason = strings.TrimSpace(out.Reason)
	out.Mode = canonicalViewMode(out.Mode)
	for i := range out.Cues {
		out.Cues[i].Mode = canonicalViewMode(out.Cues[i].Mode)
	}
	if AllowPlayerViewEnabled() {
		return out
	}
	if out.Mode == ViewModePlayerView {
		out.Mode = ViewModeHeroChase
	}
	if len(out.Cues) > 0 {
		filtered := make([]CameraCue, 0, len(out.Cues))
		for _, cue := range out.Cues {
			if cue.Mode == ViewModePlayerView {
				cue.Mode = ViewModeHeroChase
			}
			if out.Mode == ViewModeHeroChase &&
				cue.Mode == ViewModeHeroChase &&
				cue.SubjectSlot == nil &&
				!cue.ShoulderView {
				continue
			}
			filtered = append(filtered, cue)
		}
		if len(filtered) == 0 {
			out.Cues = nil
		} else {
			out.Cues = filtered
		}
	}
	return out
}

func stripPlayerViewSummaryTag(summary string) string {
	if !strings.Contains(summary, playerViewSummaryTag) {
		return summary
	}
	return strings.TrimSpace(strings.ReplaceAll(summary, playerViewSummaryTag, ""))
}

// NormalizeHighlightsCameras 对整份 Highlights 幂等执行 CameraPlan 迁移，
// 并在迁移后不再是 player_view 时清理 Summary 中残留的“（第一视角）”后缀。
func NormalizeHighlightsCameras(h *Highlights) {
	if h == nil {
		return
	}
	for i := range h.Clips {
		h.Clips[i].Camera = NormalizeCameraPlan(h.Clips[i].Camera)
		if h.Clips[i].Camera == nil || h.Clips[i].Camera.Mode != ViewModePlayerView {
			h.Clips[i].Summary = stripPlayerViewSummaryTag(h.Clips[i].Summary)
		}
	}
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
// L2 规则声明远距/屏外盲杀/跳刀预判的目标模式为 player_view，运行时由 CameraDirector.Plan
// 根据 ALLOW_PLAYER_VIEW 统一决策：默认（关闭）降级为 hero_chase（保留 rule:skillshot_long_range），
// 显式开启 ALLOW_PLAYER_VIEW 时启用 player_view。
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
	if strings.TrimSpace(string(cfg.DefaultMode)) == "" {
		cfg.DefaultMode = ViewModeHeroChase
	}
	return &CameraDirector{cfg: cfg}
}

// Plan 为单段 Clip 生成 CameraPlan。
func (d *CameraDirector) Plan(clip Clip, tl *MatchTimeline) *CameraPlan {
	// L1: 全局强制覆盖
	if fm := strings.TrimSpace(string(d.cfg.ForceMode)); fm != "" {
		return &CameraPlan{
			Mode:   canonicalViewMode(ViewMode(fm)),
			Reason: "force_mode",
		}
	}

	allowPV := AllowPlayerViewEnabled()

	// L2: 标签/类型规则（按声明顺序首次命中生效）
	for _, rule := range d.cfg.Rules {
		if strings.TrimSpace(string(rule.Mode)) == "" {
			continue
		}
		if ruleMatchesClip(rule, clip) {
			reason := strings.TrimSpace(rule.Reason)
			if reason == "" {
				reason = "rule:" + rule.Name
			}
			mode := canonicalViewMode(rule.Mode)
			if !allowPV && mode == ViewModePlayerView {
				mode = ViewModeHeroChase
			}
			plan := &CameraPlan{
				Mode:   mode,
				Reason: reason,
			}
			d.attachCues(plan, clip, tl)
			return plan
		}
	}

	// L2b: skillshot_kill 若无显式远距/盲杀标签但时间线实测击杀距离 >= 1600，标记 rule:skillshot_long_range
	// （默认 hero_chase，仅在 ALLOW_PLAYER_VIEW 启用时切换为 player_view）。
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
				mode := ViewModeHeroChase
				if allowPV {
					mode = ViewModePlayerView
				}
				plan := &CameraPlan{
					Mode:   mode,
					Reason: "rule:skillshot_long_range",
				}
				d.attachCues(plan, clip, tl)
				return plan
			}
		}
	}

	// L3: 场景级默认模式
	if len(d.cfg.SceneDefaults) > 0 {
		if rawMode, ok := d.cfg.SceneDefaults[clip.Type]; ok && strings.TrimSpace(string(rawMode)) != "" {
			mode := canonicalViewMode(rawMode)
			if !allowPV && mode == ViewModePlayerView {
				mode = ViewModeHeroChase
			}
			plan := &CameraPlan{
				Mode:   mode,
				Reason: "scene_default:" + clip.Type,
			}
			d.attachCues(plan, clip, tl)
			return plan
		}
	}

	// L4: 全局兜底模式
	mode := canonicalViewMode(d.cfg.DefaultMode)
	if !allowPV && mode == ViewModePlayerView {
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
// player_view -> hero_chase 的切换 cue 仅在 ALLOW_PLAYER_VIEW 启用且主视角为 player_view 时生成。
func (d *CameraDirector) attachCues(plan *CameraPlan, clip Clip, tl *MatchTimeline) {
	if plan == nil || !cameraCuesEnabled() {
		return
	}
	allowPV := AllowPlayerViewEnabled()
	clipDur := clip.EndSec - clip.StartSec

	var rawCues []CameraCue
	switch clip.Type {
	case TypeSkillshotKill:
		// 远距/盲狙 skillshot_kill 以 player_view 起手，在命中前 0.3s（或命中点）切回 hero_chase 展示后续收割。
		if allowPV && plan.Mode == ViewModePlayerView && clipDur >= minSkillshotCueClipDurSec {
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
		if allowPV {
			if tpSec, ok := findTPArrivalSec(clip, tl); ok {
				tpOffset := round2(tpSec - clip.StartSec)
				if tpOffset >= minCameraCueSpacingSec && (clipDur <= 0 || tpOffset <= clipDur-0.5) {
					if plan.Reason == "default" {
						plan.Mode = ViewModePlayerView
						plan.Reason = "rule:tp_countergank"
					}
					if plan.Mode == ViewModePlayerView {
						rawCues = append(rawCues, CameraCue{
							AtSec: tpOffset,
							Mode:  ViewModeHeroChase,
						})
					}
				}
			}
		}
	}

	if len(rawCues) > 0 {
		plan.Cues = sanitizeCameraCues(rawCues, clipDur)
	}
}

func findSkillshotImpactSec(clip Clip, tl *MatchTimeline) (float64, bool) {
	var (
		hasTLKill    bool
		bestTLIsLong bool
		bestTLDist   float64
		bestTLSec    float64
	)
	if tl != nil && tl.Target != nil {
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
			isLong := k.LongRange || dist >= 1600.0
			if !hasTLKill ||
				(isLong != bestTLIsLong && isLong) ||
				(isLong == bestTLIsLong && dist > bestTLDist+1e-6) ||
				(isLong == bestTLIsLong && math.Abs(dist-bestTLDist) <= 1e-6 && k.Sec > bestTLSec) {
				hasTLKill = true
				bestTLIsLong = isLong
				bestTLDist = dist
				bestTLSec = k.Sec
			}
		}
		if hasTLKill && bestTLIsLong {
			return bestTLSec, true
		}
	}

	var (
		hasKE  bool
		bestKE KeyEvent
	)
	for _, ke := range clip.KeyEvents {
		if ke.Type != "kill" || ke.Sec < clip.StartSec-0.05 || ke.Sec > clip.EndSec+0.05 {
			continue
		}
		keIsClimax := ke.Role == KeyEventRoleClimax
		bestIsClimax := bestKE.Role == KeyEventRoleClimax
		if !hasKE ||
			(keIsClimax != bestIsClimax && keIsClimax) ||
			(keIsClimax == bestIsClimax && ke.Weight > bestKE.Weight+1e-6) ||
			(keIsClimax == bestIsClimax && math.Abs(ke.Weight-bestKE.Weight) <= 1e-6 && ke.Sec > bestKE.Sec) {
			hasKE = true
			bestKE = ke
		}
	}
	if hasKE {
		return bestKE.Sec, true
	}
	if hasTLKill {
		return bestTLSec, true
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

package analyzer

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
			return &CameraPlan{
				Mode:   rule.Mode,
				Reason: reason,
			}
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
				if d, ok := tl.DistanceBetween(k.Attacker, k.Target, k.Sec); ok {
					dist = d
				}
			}
			if dist >= 1600.0 {
				return &CameraPlan{
					Mode:   ViewModePlayerView,
					Reason: "rule:skillshot_long_range",
				}
			}
		}
	}

	// L3: 场景级默认模式
	if len(d.cfg.SceneDefaults) > 0 {
		if mode, ok := d.cfg.SceneDefaults[clip.Type]; ok && mode != "" {
			return &CameraPlan{
				Mode:   mode,
				Reason: "scene_default:" + clip.Type,
			}
		}
	}

	// L4: 全局兜底模式
	mode := d.cfg.DefaultMode
	if mode == "" {
		mode = ViewModeHeroChase
	}
	return &CameraPlan{
		Mode:   mode,
		Reason: "default",
	}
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

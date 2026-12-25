package analyzer

import (
	"strings"

	"github.com/j9kkk/dotamoment/internal/catalog"
)

// Detector 是单个高光场景识别器的统一接口。
// 新增任何高光类型只需实现本接口并注册到 Registry，即可自动参与评分、融合、裁切与镜头规划。
type Detector interface {
	ID() string
	Meta() SceneMeta
	Detect(tl *MatchTimeline) []Moment
}

// Enricher 在 Detector 产出候选 Moment 之后、ClipSynthesizer 合成之前对 Moment 进行补充增强
// （如挂载关键事件、补充标签、动态调分等）。
type Enricher interface {
	ID() string
	Enrich(tl *MatchTimeline, m *Moment)
}

// Registry 管理已注册的 Detector、按英雄 O(1) 路由的 HeroDetector、Enricher 以及对应场景元信息。
type Registry struct {
	detectors     []Detector
	byID          map[string]Detector
	heroDetectors map[string][]HeroDetector
	heroByID      map[string]HeroDetector
	enrichers     []Enricher
	enrichIDs     map[string]Enricher
	scenes        map[string]SceneMeta
}

// NewRegistry 创建空注册表。
func NewRegistry() *Registry {
	return &Registry{
		byID:          make(map[string]Detector),
		heroDetectors: make(map[string][]HeroDetector),
		heroByID:      make(map[string]HeroDetector),
		enrichIDs:     make(map[string]Enricher),
		scenes:        make(map[string]SceneMeta),
	}
}

// RegisterHeroDetector 按英雄 slug 注册 O(1) 路由的专属检测器（支持覆盖同 ID）。
func (r *Registry) RegisterHeroDetector(d HeroDetector) {
	if d == nil || d.ID() == "" || d.HeroSlug() == "" {
		return
	}
	id := d.ID()
	slug := catalog.Default().NormalizeHeroSlug(d.HeroSlug())
	if slug == "" {
		slug = strings.ToLower(strings.TrimSpace(d.HeroSlug()))
	}
	meta := d.Meta()
	if meta.Type != "" {
		if _, exists := r.scenes[meta.Type]; !exists {
			r.scenes[meta.Type] = meta
		}
	}
	if _, exists := r.heroByID[id]; exists {
		list := r.heroDetectors[slug]
		for i, existing := range list {
			if existing.ID() == id {
				list[i] = d
				break
			}
		}
	} else {
		r.heroDetectors[slug] = append(r.heroDetectors[slug], d)
	}
	r.heroByID[id] = d
}

// HeroDetectorsFor 按目标英雄 slug O(1) 返回对应的专属检测器列表。
func (r *Registry) HeroDetectorsFor(heroSlug string) []HeroDetector {
	slug := catalog.Default().NormalizeHeroSlug(heroSlug)
	if slug == "" {
		slug = strings.ToLower(strings.TrimSpace(heroSlug))
	}
	list := r.heroDetectors[slug]
	if len(list) == 0 {
		return nil
	}
	out := make([]HeroDetector, len(list))
	copy(out, list)
	return out
}

// AllHeroDetectors 返回全部已注册的英雄专属检测器数量与切片。
func (r *Registry) AllHeroDetectors() []HeroDetector {
	out := make([]HeroDetector, 0, len(r.heroByID))
	for _, list := range r.heroDetectors {
		out = append(out, list...)
	}
	return out
}

// RegisterDetector 注册或覆盖同 ID 的检测器，同时同步其 SceneMeta。
func (r *Registry) RegisterDetector(d Detector) {
	if d == nil || d.ID() == "" {
		return
	}
	id := d.ID()
	meta := d.Meta()
	if meta.Type != "" {
		r.scenes[meta.Type] = meta
	}
	if _, exists := r.byID[id]; exists {
		for i, existing := range r.detectors {
			if existing.ID() == id {
				r.detectors[i] = d
				break
			}
		}
	} else {
		r.detectors = append(r.detectors, d)
	}
	r.byID[id] = d
}

// RegisterEnricher 注册或覆盖同 ID 的增强器。
func (r *Registry) RegisterEnricher(e Enricher) {
	if e == nil || e.ID() == "" {
		return
	}
	id := e.ID()
	if _, exists := r.enrichIDs[id]; exists {
		for i, existing := range r.enrichers {
			if existing.ID() == id {
				r.enrichers[i] = e
				break
			}
		}
	} else {
		r.enrichers = append(r.enrichers, e)
	}
	r.enrichIDs[id] = e
}

// Detector 按 ID 查找检测器。
func (r *Registry) Detector(id string) (Detector, bool) {
	d, ok := r.byID[id]
	return d, ok
}

// Detectors 返回按注册顺序排列的检测器副本。
func (r *Registry) Detectors() []Detector {
	out := make([]Detector, len(r.detectors))
	copy(out, r.detectors)
	return out
}

// Enrichers 返回按注册顺序排列的增强器副本。
func (r *Registry) Enrichers() []Enricher {
	out := make([]Enricher, len(r.enrichers))
	copy(out, r.enrichers)
	return out
}

// SceneMeta 查询本注册表（或全局目录）中的场景元信息。
func (r *Registry) SceneMeta(sceneType string) (SceneMeta, bool) {
	if m, ok := r.scenes[sceneType]; ok {
		return m, true
	}
	return LookupScene(sceneType)
}

// SceneOverride 允许按场景类型在代码配置中覆盖启用状态、基础分值、优先级和扩展/裁切参数。
type SceneOverride struct {
	Enabled        *bool
	BaseScore      *int
	Priority       *int
	PreExpandSec   *float64
	PostExpandSec  *float64
	MaxDurationSec *float64
}

// EngineConfig 控制一次高光分析引擎的完整行为。
type EngineConfig struct {
	DisabledDetectors map[string]bool
	EnabledOnly       map[string]bool
	SceneOverrides    map[string]SceneOverride
	MinHeroRuleStatus string // 英雄专属规则门禁：ga（默认）| beta | experimental
	Synthesis         SynthesizerConfig
	Director          DirectorConfig
}

// DefaultEngineConfig 返回默认引擎配置。
func DefaultEngineConfig() EngineConfig {
	return EngineConfig{
		MinHeroRuleStatus: "ga",
		Synthesis:         DefaultSynthesizerConfig(),
		Director:          DefaultDirectorConfig(),
	}
}

// Engine 串联 Detector -> Enricher -> ClipSynthesizer -> CameraDirector 完整识别管线。
type Engine struct {
	registry    *Registry
	config      EngineConfig
	synthesizer *ClipSynthesizer
	director    *CameraDirector
}

// NewEngine 创建高光识别引擎。
func NewEngine(reg *Registry, cfg EngineConfig) *Engine {
	if reg == nil {
		reg = DefaultRegistry()
	}
	scenes := make(map[string]SceneMeta, len(reg.scenes))
	for k, v := range reg.scenes {
		scenes[k] = applySceneOverride(v, cfg.SceneOverrides[k])
	}
	for k, ov := range cfg.SceneOverrides {
		if _, ok := scenes[k]; !ok {
			if base, exists := LookupScene(k); exists {
				scenes[k] = applySceneOverride(base, ov)
			}
		}
	}
	return &Engine{
		registry:    reg,
		config:      cfg,
		synthesizer: NewClipSynthesizer(cfg.Synthesis, scenes),
		director:    NewCameraDirector(cfg.Director),
	}
}

// DefaultEngine 返回装载全部内置检测器与默认配置的引擎实例。
func DefaultEngine() *Engine {
	return NewEngine(DefaultRegistry(), DefaultEngineConfig())
}

// Analyze 对 MatchTimeline 执行全量识别、增强、合成与镜头规划，返回最终高光片段。
func (e *Engine) Analyze(tl *MatchTimeline) []Clip {
	if tl == nil || tl.Target == nil {
		return nil
	}
	if !tl.sorted {
		tl.Finalize()
	}

	var moments []Moment
	for _, det := range e.registry.Detectors() {
		if !e.isDetectorEnabled(det) {
			continue
		}
		meta := e.effectiveMeta(det.Meta())
		detected := det.Detect(tl)
		for _, m := range detected {
			if m.Type != "" {
				if ov, ok := e.config.SceneOverrides[m.Type]; ok && ov.Enabled != nil && !*ov.Enabled {
					continue
				}
			}
			m = e.normalizeMoment(m, meta)
			for _, en := range e.registry.Enrichers() {
				en.Enrich(tl, &m)
			}
			moments = append(moments, m)
		}
	}

	// O(1) HeroDetector routing: only evaluate signature rules for target's hero
	// honoring experimental/beta/ga status gate (D-09).
	targetSlug := strings.TrimPrefix(tl.Target.HeroNPC, "npc_dota_hero_")
	minRank := heroRuleStatusRank(e.config.MinHeroRuleStatus)
	if minRank == 0 {
		minRank = heroRuleStatusRank("ga")
	}
	for _, hd := range e.registry.HeroDetectorsFor(targetSlug) {
		if heroRuleStatusRank(hd.Status()) < minRank {
			continue
		}
		if !e.isDetectorEnabled(hd) {
			continue
		}
		meta := e.effectiveMeta(hd.Meta())
		detected := hd.Detect(tl)
		for _, m := range detected {
			if m.Type != "" {
				if ov, ok := e.config.SceneOverrides[m.Type]; ok && ov.Enabled != nil && !*ov.Enabled {
					continue
				}
			}
			m = e.normalizeMoment(m, meta)
			for _, en := range e.registry.Enrichers() {
				en.Enrich(tl, &m)
			}
			moments = append(moments, m)
		}
	}

	clips := e.synthesizer.Synthesize(moments, tl)
	e.director.PlanAll(clips, tl)
	PopulateClipSummaries(clips, tl)
	return clips
}

func (e *Engine) isDetectorEnabled(d Detector) bool {
	id := d.ID()
	if len(e.config.EnabledOnly) > 0 && !e.config.EnabledOnly[id] {
		return false
	}
	if e.config.DisabledDetectors[id] {
		return false
	}
	if ov, ok := e.config.SceneOverrides[d.Meta().Type]; ok && ov.Enabled != nil && !*ov.Enabled {
		return false
	}
	return true
}

func (e *Engine) effectiveMeta(base SceneMeta) SceneMeta {
	if ov, ok := e.config.SceneOverrides[base.Type]; ok {
		return applySceneOverride(base, ov)
	}
	return base
}

func (e *Engine) normalizeMoment(m Moment, meta SceneMeta) Moment {
	if m.Type == "" {
		m.Type = meta.Type
	}
	if m.Category == "" {
		m.Category = meta.Category
	}
	if m.Priority == 0 {
		m.Priority = meta.Priority
	}
	if m.Score == 0 {
		if m.Type == TypeTeamfight && m.AssistOnly {
			m.Score = AssistTeamfightScore
		} else {
			m.Score = meta.BaseScore
		}
	}
	if m.PreExpandSec <= 0 {
		m.PreExpandSec = meta.PreExpandSec
	}
	if m.PostExpandSec <= 0 {
		m.PostExpandSec = meta.PostExpandSec
	}
	if m.MaxDurationSec <= 0 {
		m.MaxDurationSec = meta.MaxDurationSec
	}

	// 应用针对最终 m.Type 的显式配置覆盖（支持单个 Detector 产出多种类型，如 multikill 产出 triple/ultra/rampage）。
	if ov, ok := e.config.SceneOverrides[m.Type]; ok {
		if ov.BaseScore != nil && !(m.Type == TypeTeamfight && m.AssistOnly) {
			m.Score = *ov.BaseScore
		}
		if ov.Priority != nil {
			m.Priority = *ov.Priority
		}
		if ov.PreExpandSec != nil {
			m.PreExpandSec = *ov.PreExpandSec
		}
		if ov.PostExpandSec != nil {
			m.PostExpandSec = *ov.PostExpandSec
		}
		if ov.MaxDurationSec != nil {
			m.MaxDurationSec = *ov.MaxDurationSec
		}
	}
	return m
}

func applySceneOverride(meta SceneMeta, ov SceneOverride) SceneMeta {
	if ov.BaseScore != nil {
		meta.BaseScore = *ov.BaseScore
	}
	if ov.Priority != nil {
		meta.Priority = *ov.Priority
	}
	if ov.PreExpandSec != nil {
		meta.PreExpandSec = *ov.PreExpandSec
	}
	if ov.PostExpandSec != nil {
		meta.PostExpandSec = *ov.PostExpandSec
	}
	if ov.MaxDurationSec != nil {
		meta.MaxDurationSec = *ov.MaxDurationSec
	}
	return meta
}

// KeyEventEnricher 自动为候选 Moment 补全区间内主角的击杀/助攻关键事件与目标槽位，
// 确保后续 Smart Duration Trim 与下游动态混剪引擎拥有精确的高潮卡点。
type KeyEventEnricher struct{}

func (KeyEventEnricher) ID() string { return "key_events" }

func (KeyEventEnricher) Enrich(tl *MatchTimeline, m *Moment) {
	if tl == nil || tl.Target == nil || m == nil {
		return
	}
	lo := m.StartSec
	hi := m.EndSec
	if hi < lo {
		lo, hi = hi, lo
	}
	// 包含小幅容差以捕获边界击杀。
	lo -= 0.05
	hi += 0.05

	targetNPC := tl.Target.HeroNPC
	var extras []KeyEvent
	hasKill := false
	for _, k := range tl.Kills {
		if k.Attacker != targetNPC || k.Sec < lo || k.Sec > hi {
			continue
		}
		hasKill = true
		slot := k.TargetSlot
		if slot == nil {
			slot = tl.SlotOfNPC(k.Target)
		}
		extras = append(extras, KeyEvent{
			Sec:        round2(k.Sec),
			Type:       "kill",
			Target:     k.Target,
			Role:       KeyEventRoleClimax,
			Weight:     5.0,
			Detail:     k.Inflictor,
			TargetSlot: slot,
		})
	}
	if !hasKill {
		for _, ed := range tl.EnemyDeaths {
			if !ed.TargetParticipated || ed.TargetKilled || ed.Sec < lo || ed.Sec > hi {
				continue
			}
			extras = append(extras, KeyEvent{
				Sec:        round2(ed.Sec),
				Type:       "assist",
				Target:     ed.Victim,
				Role:       KeyEventRoleAftermath,
				Weight:     2.0,
				TargetSlot: tl.SlotOfNPC(ed.Victim),
			})
		}
	}
	if len(extras) > 0 {
		m.KeyEvents = mergeKeyEvents(m.KeyEvents, extras)
	}
}

// DefaultRegistry 返回注册了全部 16 个内置场景检测器与组合增强器的注册表。
func DefaultRegistry() *Registry {
	reg := NewRegistry()

	// Combat detectors (8 scene types: rampage, ultra_kill, triple_kill, double_kill, skirmish, teamfight, godlike, solo_kill)
	reg.RegisterDetector(MultikillDetector{})
	reg.RegisterDetector(DoubleKillDetector{})
	reg.RegisterDetector(SkirmishDetector{})
	reg.RegisterDetector(TeamfightDetector{})
	reg.RegisterDetector(GodlikeDetector{})
	reg.RegisterDetector(SoloKillDetector{})

	// Clutch detectors (5 scene types: clutch_kill, buyback_turnaround, clutch_save, clutch_interrupt, tp_countergank)
	reg.RegisterDetector(ClutchKillDetector{})
	reg.RegisterDetector(BuybackTurnaroundDetector{})
	reg.RegisterDetector(ClutchSaveDetector{})
	reg.RegisterDetector(ClutchInterruptDetector{})
	reg.RegisterDetector(TPCountergankDetector{})

	// Objective detectors (2 scene types: aegis_snatch, roshan_wipe)
	reg.RegisterDetector(AegisSnatchDetector{})
	reg.RegisterDetector(RoshanWipeDetector{})

	// Skill / Playmaking detectors (4 scene types: skillshot_kill, burst_delete, big_ultimate, solo_outplay)
	reg.RegisterDetector(SkillshotKillDetector{})
	reg.RegisterDetector(BurstDeleteDetector{})
	reg.RegisterDetector(BigUltimateDetector{})
	reg.RegisterDetector(SoloOutplayDetector{})

	// M4-B P0 generic scene detectors (7 scene types: first_blood, shutdown, blink_initiation, great_escape, reincarnation_turn, spell_counter, smoke_gank)
	reg.RegisterDetector(FirstBloodDetector{})
	reg.RegisterDetector(ShutdownDetector{})
	reg.RegisterDetector(BlinkInitiationDetector{})
	reg.RegisterDetector(GreatEscapeDetector{})
	reg.RegisterDetector(ReincarnationTurnDetector{})
	reg.RegisterDetector(SpellCounterDetector{})
	reg.RegisterDetector(SmokeGankDetector{})

	// M4-B O(1) hero signature detectors (24 catalog-parameterized rules across 3 Go constructors)
	RegisterCatalogHeroDetectors(reg)

	// Composable enrichers
	reg.RegisterEnricher(KeyEventEnricher{})
	reg.RegisterEnricher(SkillshotEnricher{})
	reg.RegisterEnricher(ClutchEnricher{})
	reg.RegisterEnricher(BurstEnricher{})
	reg.RegisterEnricher(CounterplayEnricher{})
	reg.RegisterEnricher(CombatBoundaryEnricher{})

	return reg
}

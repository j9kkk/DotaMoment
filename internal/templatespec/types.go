// Package templatespec is the Go-only Single Source of Truth (SSOT) for DotaMoment
// template parsing, single-layer base inheritance (_bases/), strict validation,
// content-addressed asset hashing, per-file fingerprint caching, and server-side
// template recommendation.
package templatespec

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
)

// SpecVersion is the frozen resolved TemplateSpec contract version (template_spec.v2.schema.json).
const SpecVersion = 2

// MaxAssetBytes caps single asset download size for remote workers (32 MiB).
const MaxAssetBytes = 32 << 20

// Template tier and lifecycle status constants.
const (
	TierFree    = "free"
	TierPremium = "premium"

	StatusGA           = "ga"
	StatusBeta         = "beta"
	StatusExperimental = "experimental"
	StatusHidden       = "hidden"

	EditingModeNone    = "none"
	EditingModeMontage = "montage"

	EditingPresetNone          = "none"
	EditingPresetCinemaMontage = "cinema_montage"
	EditingPresetCombatFast    = "combat_fast"
	EditingPresetProCast       = "pro_cast"

	SequencingChronological = "chronological"
	SequencingClimaxFirst   = "climax_first"
	SequencingScoreDesc     = "score_desc"
)

// CanvasSpec defines output dimensions and frame rate.
type CanvasSpec struct {
	Width  int `yaml:"width" json:"width"`
	Height int `yaml:"height" json:"height"`
	FPS    int `yaml:"fps" json:"fps"`
}

// LayoutSpec defines how 16:9 gameplay frames map onto the output canvas.
type LayoutSpec struct {
	Mode           string  `yaml:"mode" json:"mode"`
	CropWidthRatio float64 `yaml:"crop_width_ratio" json:"crop_width_ratio"`
	BlurSigma      float64 `yaml:"blur_sigma" json:"blur_sigma"`
	FGYRatio       float64 `yaml:"fg_y_ratio" json:"fg_y_ratio"`
}

// CardSpec defines intro or outro card rendering.
type CardSpec struct {
	Enabled          bool    `yaml:"enabled" json:"enabled"`
	DurationSec      float64 `yaml:"duration_sec" json:"duration_sec"`
	TitleTemplate    string  `yaml:"title_template" json:"title_template"`
	SubtitleTemplate string  `yaml:"subtitle_template" json:"subtitle_template"`
	Style            string  `yaml:"style" json:"style"`
	ShowHeroPortrait bool    `yaml:"show_hero_portrait" json:"show_hero_portrait"`
	CTAText          string  `yaml:"cta_text" json:"cta_text"`
}

// TransitionSpec defines inter-clip xfade transition settings.
type TransitionSpec struct {
	Type        string  `yaml:"type" json:"type"`
	DurationSec float64 `yaml:"duration_sec" json:"duration_sec"`
}

// BadgeSpec defines per-clip highlight badge overlay settings.
type BadgeSpec struct {
	Enabled     bool   `yaml:"enabled" json:"enabled"`
	Position    string `yaml:"position" json:"position"`
	MarginX     int    `yaml:"margin_x" json:"margin_x"`
	MarginY     int    `yaml:"margin_y" json:"margin_y"`
	AccentColor string `yaml:"accent_color" json:"accent_color"`
	Style       string `yaml:"style" json:"style"`
	Animate     string `yaml:"animate" json:"animate"`
	Bilingual   bool   `yaml:"bilingual" json:"bilingual"`
}

// AudioSpec defines BGM, ducking, loudnorm, and optional SFX pack settings.
type AudioSpec struct {
	BGMFile        string  `yaml:"bgm_file" json:"bgm_file"`
	BGMVolume      float64 `yaml:"bgm_volume" json:"bgm_volume"`
	DuckGameVolume float64 `yaml:"duck_game_volume" json:"duck_game_volume"`
	SmartDuck      bool    `yaml:"smart_duck" json:"smart_duck"`
	Loudnorm       bool    `yaml:"loudnorm" json:"loudnorm"`
	SFXPack        string  `yaml:"sfx_pack,omitempty" json:"sfx_pack,omitempty"`
}

// WatermarkSpec defines watermark overlay defaults.
type WatermarkSpec struct {
	Enabled  bool    `yaml:"enabled" json:"enabled"`
	Text     string  `yaml:"text" json:"text"`
	Position string  `yaml:"position" json:"position"`
	MarginX  int     `yaml:"margin_x" json:"margin_x"`
	MarginY  int     `yaml:"margin_y" json:"margin_y"`
	Opacity  float64 `yaml:"opacity" json:"opacity"`
}

// EffectsSpec defines grading, LUT, flash, glitch, shake, framing, and progress bar effects.
type EffectsSpec struct {
	ColorGrade       string  `yaml:"color_grade" json:"color_grade"`
	LUTFile          string  `yaml:"lut_file,omitempty" json:"lut_file,omitempty"`
	Vignette         float64 `yaml:"vignette" json:"vignette"`
	ClipFlash        string  `yaml:"clip_flash" json:"clip_flash"`
	ClipFlashSec     float64 `yaml:"clip_flash_sec" json:"clip_flash_sec"`
	RGBGlitch        bool    `yaml:"rgb_glitch" json:"rgb_glitch"`
	ImpactShake      bool    `yaml:"impact_shake" json:"impact_shake"`
	BGDim            float64 `yaml:"bg_dim" json:"bg_dim"`
	FGFrame          bool    `yaml:"fg_frame" json:"fg_frame"`
	ProgressBar      bool    `yaml:"progress_bar" json:"progress_bar"`
	ProgressBarColor string  `yaml:"progress_bar_color" json:"progress_bar_color"`
	AudioFadeSec     float64 `yaml:"audio_fade_sec" json:"audio_fade_sec"`
	HeroThemeInject  bool    `yaml:"hero_theme_inject,omitempty" json:"hero_theme_inject,omitempty"`
}

// EditingSpec defines segmenter selection (mode) and montage choreography parameters.
type EditingSpec struct {
	Mode          string  `yaml:"mode" json:"mode"`
	Preset        string  `yaml:"preset" json:"preset"`
	Sequencing    string  `yaml:"sequencing" json:"sequencing"`
	HookPreview   bool    `yaml:"hook_preview" json:"hook_preview"`
	TrimDeadAir   bool    `yaml:"trim_dead_air" json:"trim_dead_air"`
	SpeedRamp     bool    `yaml:"speed_ramp" json:"speed_ramp"`
	ClimaxSpeed   float64 `yaml:"climax_speed" json:"climax_speed"`
	ClimaxZoom    float64 `yaml:"climax_zoom" json:"climax_zoom"`
	ClimaxShake   bool    `yaml:"climax_shake" json:"climax_shake"`
	SpellBloom    float64 `yaml:"spell_bloom" json:"spell_bloom"`
	CinemaBars    float64 `yaml:"cinema_bars" json:"cinema_bars"`
	HitStopSec    float64 `yaml:"hit_stop_sec" json:"hit_stop_sec"`
	ImpactSFX     bool    `yaml:"impact_sfx" json:"impact_sfx"`
	TargetClipSec float64 `yaml:"target_clip_sec" json:"target_clip_sec"`
}

// CalloutSpec defines combat summary bar overlay settings.
type CalloutSpec struct {
	Enabled     bool    `yaml:"enabled" json:"enabled"`
	DurationSec float64 `yaml:"duration_sec" json:"duration_sec"`
	DelaySec    float64 `yaml:"delay_sec" json:"delay_sec"`
	Style       string  `yaml:"style" json:"style"`
	Position    string  `yaml:"position" json:"position"`
}

// HeadlineSpec defines vertical-video top/bottom static headline frame settings.
type HeadlineSpec struct {
	Enabled             bool   `yaml:"enabled" json:"enabled"`
	TopTitleTemplate    string `yaml:"top_title_template" json:"top_title_template"`
	TopSubtitleTemplate string `yaml:"top_subtitle_template" json:"top_subtitle_template"`
	BottomStatsTemplate string `yaml:"bottom_stats_template" json:"bottom_stats_template"`
	AccentColor         string `yaml:"accent_color" json:"accent_color"`
	SecondaryColor      string `yaml:"secondary_color" json:"secondary_color"`
	Style               string `yaml:"style" json:"style"`
	ShowHeroPortrait    bool   `yaml:"show_hero_portrait" json:"show_hero_portrait"`
	CTAText             string `yaml:"cta_text" json:"cta_text"`
}

// EventPluginSpec configures one short-window event overlay plugin.
type EventPluginSpec struct {
	Plugin string         `yaml:"plugin" json:"plugin"`
	Params map[string]any `yaml:"params,omitempty" json:"params,omitempty"`
}

// AssetRef is a content-addressed asset entry bundled inside a resolved TemplateSpec.
type AssetRef struct {
	RelPath   string `json:"rel_path"`
	SHA256    string `json:"sha256"`
	SizeBytes int64  `json:"size_bytes"`
	Kind      string `json:"kind"`
}

// Spec is the fully merged, default-populated, validated TemplateSpec v2 contract
// matching docs/schemas/template_spec.v2.schema.json with additionalProperties: false.
type Spec struct {
	SpecVersion      int                `yaml:"spec_version" json:"spec_version"`
	ID               string             `yaml:"id" json:"id"`
	TemplateHash     string             `yaml:"-" json:"template_hash"`
	Name             string             `yaml:"name" json:"name"`
	Description      string             `yaml:"description" json:"description"`
	Tier             string             `yaml:"tier" json:"tier"`
	ExtraCredits     int                `yaml:"extra_credits" json:"extra_credits"`
	Status           string             `yaml:"status" json:"status"`
	IsDefault        bool               `yaml:"is_default" json:"is_default"`
	Tags             []string           `yaml:"tags,omitempty" json:"tags,omitempty"`
	SceneAffinity    map[string]float64 `yaml:"scene_affinity,omitempty" json:"scene_affinity,omitempty"`
	Canvas           CanvasSpec         `yaml:"canvas" json:"canvas"`
	Layout           LayoutSpec         `yaml:"layout" json:"layout"`
	Intro            CardSpec           `yaml:"intro" json:"intro"`
	Outro            CardSpec           `yaml:"outro" json:"outro"`
	Transition       TransitionSpec     `yaml:"transition" json:"transition"`
	Badge            BadgeSpec          `yaml:"badge" json:"badge"`
	Audio            AudioSpec          `yaml:"audio" json:"audio"`
	Watermark        WatermarkSpec      `yaml:"watermark" json:"watermark"`
	Effects          EffectsSpec        `yaml:"effects" json:"effects"`
	Editing          EditingSpec        `yaml:"editing" json:"editing"`
	Callout          CalloutSpec        `yaml:"callout" json:"callout"`
	Headline         HeadlineSpec       `yaml:"headline" json:"headline"`
	Events           []EventPluginSpec  `yaml:"events,omitempty" json:"events,omitempty"`
	Assets           []AssetRef         `yaml:"-" json:"assets"`
	RequiredFeatures []string           `yaml:"-" json:"required_features"`
}

// Aspect derives the display aspect string ("16:9" or "9:16") purely from Canvas dimensions.
func (s Spec) Aspect() string {
	if s.Canvas.Height > s.Canvas.Width {
		return "9:16"
	}
	return "16:9"
}

// IsPremium reports whether this template's tier is premium.
func (s Spec) IsPremium() bool {
	return s.Tier == TierPremium
}

// IsVisibleInPicker reports whether this template should appear in user-facing template pickers.
func (s Spec) IsVisibleInPicker() bool {
	return s.Status == StatusGA || s.Status == StatusBeta
}

// DefaultBGM returns the normalized stem name of audio.bgm_file (e.g. "epic", "edm", "").
func (s Spec) DefaultBGM() string {
	return NormalizeBGMStem(s.Audio.BGMFile)
}

// MarshalCanonicalJSON serializes Spec deterministically for hashing or transport.
func (s Spec) MarshalCanonicalJSON() ([]byte, error) {
	return json.Marshal(s)
}

// NormalizeBGMStem extracts the normalized stem name from a BGM file or stem reference.
func NormalizeBGMStem(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.ContainsAny(s, `/\`) {
		s = filepath.Base(strings.ReplaceAll(s, `\`, "/"))
	}
	lower := strings.ToLower(s)
	for _, ext := range []string{".mp3", ".wav", ".ogg", ".m4a"} {
		if strings.HasSuffix(lower, ext) {
			s = s[:len(s)-len(ext)]
			break
		}
	}
	return strings.TrimSpace(s)
}

// BGMEntry describes one shipped royalty-free BGM track from templates/_index.yaml.
type BGMEntry struct {
	ID          string  `yaml:"id" json:"id"`
	Name        string  `yaml:"name" json:"name"`
	Genre       string  `yaml:"genre" json:"genre"`
	Mood        string  `yaml:"mood" json:"mood"`
	BPM         float64 `yaml:"bpm" json:"bpm"`
	DurationSec float64 `yaml:"duration_sec" json:"duration_sec"`
	File        string  `yaml:"file" json:"file"`
	BeatsFile   string  `yaml:"beats_file,omitempty" json:"beats_file,omitempty"`
	License     string  `yaml:"license" json:"license"`
	Author      string  `yaml:"author,omitempty" json:"author,omitempty"`
	Source      string  `yaml:"source,omitempty" json:"source,omitempty"`
	PreviewURL  string  `yaml:"-" json:"preview_url"`
}

// IndexFile represents templates/_index.yaml.
type IndexFile struct {
	BGMCatalog []BGMEntry `yaml:"bgm_catalog"`
}

// ResolvedBundle is the deterministic export bundle written by catalogctl resolve-templates.
type ResolvedBundle struct {
	SpecVersion       int      `json:"spec_version"`
	DefaultTemplateID string   `json:"default_template_id"`
	Fingerprint       string   `json:"fingerprint"`
	Templates         []Spec   `json:"templates"`
}

func formatValidationError(templateID, field, msg string) error {
	if field == "" {
		return fmt.Errorf("templatespec[%s]: %s", templateID, msg)
	}
	return fmt.Errorf("templatespec[%s].%s: %s", templateID, field, msg)
}

package templatespec

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

var (
	templateIDRe = regexp.MustCompile(`^[a-z0-9-]+$`)
	baseNameRe   = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	hexColorRe   = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
	pluginNameRe = regexp.MustCompile(`^[a-z0-9_]+$`)

	validTiers = map[string]bool{
		TierFree:    true,
		TierPremium: true,
	}
	validStatuses = map[string]bool{
		StatusGA:           true,
		StatusBeta:         true,
		StatusExperimental: true,
		StatusHidden:       true,
	}
	validLayoutModes = map[string]bool{
		"fit":      true,
		"blur_pad": true,
	}
	validTransitions = map[string]bool{
		"fade": true, "dissolve": true, "fadeblack": true, "fadewhite": true,
		"wipeleft": true, "wiperight": true, "wipeup": true, "wipedown": true,
		"slideleft": true, "slideright": true, "smoothleft": true, "smoothright": true,
		"circleopen": true, "circleclose": true, "hblur": true, "zoomin": true,
		"radial": true, "pixelize": true, "diagtl": true, "diagbr": true,
	}
	validBadgePositions = map[string]bool{
		"top_left": true, "top_right": true, "top_center": true,
		"bottom_left": true, "bottom_right": true, "bottom_center": true,
	}
	validBadgeStyles = map[string]bool{
		"pill": true, "esports_banner": true, "phonk_slash": true, "douyin_fire": true,
	}
	validBadgeAnimations = map[string]bool{
		"none": true, "slide_in": true,
	}
	validCardStyles = map[string]bool{
		"classic": true, "esports_pro": true, "phonk_dark": true,
	}
	validWatermarkPositions = map[string]bool{
		"top_left": true, "top_right": true, "bottom_left": true, "bottom_right": true,
	}
	validHeadlineStyles = map[string]bool{
		"classic": true, "douyin_viral": true, "phonk_cyber": true,
	}
	validColorGrades = map[string]bool{
		"none": true, "vivid_esports": true, "phonk_dark": true, "cinematic_gold": true, "natural_pro": true,
	}
	validClipFlashes = map[string]bool{
		"none": true, "white": true, "black": true,
	}
	validEditingModes = map[string]bool{
		EditingModeNone:    true,
		EditingModeMontage: true,
	}
	validEditingPresets = map[string]bool{
		EditingPresetNone:          true,
		EditingPresetCinemaMontage: true,
		EditingPresetCombatFast:    true,
		EditingPresetProCast:       true,
	}
	validSequencing = map[string]bool{
		SequencingChronological: true,
		SequencingClimaxFirst:   true,
		SequencingScoreDesc:     true,
	}
	validCalloutStyles = map[string]bool{
		"esports_bar": true, "minimal_caption": true, "phonk_bar": true,
	}
	validCalloutPositions = map[string]bool{
		"bottom_center": true, "bottom_left": true, "top_center": true,
	}
)

// defaultSpec returns a Spec pre-populated with canonical renderer defaults.
func defaultSpec() Spec {
	return Spec{
		SpecVersion:  SpecVersion,
		Tier:         TierFree,
		ExtraCredits: 0,
		Status:       StatusGA,
		Intro: CardSpec{
			Style: "classic",
		},
		Outro: CardSpec{
			Style: "classic",
		},
		Badge: BadgeSpec{
			Position:    "top_left",
			AccentColor: "#f59e0b",
			Style:       "pill",
			Animate:     "none",
		},
		Audio: AudioSpec{
			BGMVolume:      0.30,
			DuckGameVolume: 1.0,
		},
		Watermark: WatermarkSpec{
			Enabled:  false,
			Text:     "DotaMoment",
			Position: "bottom_right",
			MarginX:  36,
			MarginY:  28,
			Opacity:  0.65,
		},
		Effects: EffectsSpec{
			ColorGrade:       "none",
			ClipFlash:        "none",
			ClipFlashSec:     0.12,
			ProgressBarColor: "",
		},
		Editing: EditingSpec{
			Mode:          EditingModeNone,
			Preset:        EditingPresetNone,
			Sequencing:    SequencingChronological,
			ClimaxSpeed:   0.50,
			ClimaxZoom:    1.0,
			TargetClipSec: 11.0,
		},
		Callout: CalloutSpec{
			Enabled:     false,
			DurationSec: 3.0,
			DelaySec:    0.4,
			Style:       "esports_bar",
			Position:    "bottom_center",
		},
		Headline: HeadlineSpec{
			Enabled:        false,
			AccentColor:    "#ffb020",
			SecondaryColor: "#ffffff",
			Style:          "classic",
		},
		Assets:           []AssetRef{},
		RequiredFeatures: []string{"base_v2"},
	}
}

// ParseTemplateFile loads, merges single-layer _bases/ inheritance, applies defaults,
// and strictly validates one template.yaml located at <rootDir>/<dirName>/template.yaml.
func ParseTemplateFile(rootDir, dirName string) (Spec, error) {
	if !templateIDRe.MatchString(dirName) {
		return Spec{}, formatValidationError(dirName, "id", "directory name must match ^[a-z0-9-]+$")
	}
	yamlPath := filepath.Join(rootDir, dirName, "template.yaml")
	raw, err := os.ReadFile(yamlPath)
	if err != nil {
		return Spec{}, fmt.Errorf("read %s: %w", yamlPath, err)
	}
	return parseTemplateYAML(rootDir, dirName, raw)
}

func parseTemplateYAML(rootDir, expectedID string, raw []byte) (Spec, error) {
	childMap, err := parseYAMLMapping(raw, expectedID)
	if err != nil {
		return Spec{}, err
	}

	var merged *yaml.Node
	extendsName, hasExtends, err := extractExtends(childMap, expectedID)
	if err != nil {
		return Spec{}, err
	}
	if hasExtends {
		if !baseNameRe.MatchString(extendsName) {
			return Spec{}, formatValidationError(expectedID, "extends", fmt.Sprintf("invalid base name %q", extendsName))
		}
		basePath := filepath.Join(rootDir, "_bases", extendsName+".yaml")
		baseRaw, err := os.ReadFile(basePath)
		if err != nil {
			return Spec{}, formatValidationError(expectedID, "extends", fmt.Sprintf("load base %q: %v", extendsName, err))
		}
		baseMap, err := parseYAMLMapping(baseRaw, "_bases/"+extendsName)
		if err != nil {
			return Spec{}, err
		}
		if _, chained, err := extractExtends(baseMap, "_bases/"+extendsName); err != nil {
			return Spec{}, err
		} else if chained {
			return Spec{}, formatValidationError(expectedID, "extends", fmt.Sprintf("base %q must not declare extends (chained inheritance is forbidden)", extendsName))
		}
		merged = mergeYAMLMapping(baseMap, childMap)
	} else {
		merged = childMap
	}

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	if err := enc.Encode(merged); err != nil {
		return Spec{}, fmt.Errorf("re-encode merged yaml for %s: %w", expectedID, err)
	}
	_ = enc.Close()

	spec := defaultSpec()
	dec := yaml.NewDecoder(&buf)
	dec.KnownFields(true)
	if err := dec.Decode(&spec); err != nil {
		return Spec{}, formatValidationError(expectedID, "", fmt.Sprintf("strict decode failed: %v", err))
	}

	if spec.ID != expectedID {
		return Spec{}, formatValidationError(expectedID, "id", fmt.Sprintf("id %q does not match directory name %q", spec.ID, expectedID))
	}
	if err := ValidateSpec(&spec); err != nil {
		return Spec{}, err
	}
	spec.RequiredFeatures = DeriveRequiredFeatures(spec)
	return spec, nil
}

func parseYAMLMapping(raw []byte, label string) (*yaml.Node, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, formatValidationError(label, "", fmt.Sprintf("yaml parse error: %v", err))
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, formatValidationError(label, "", "root YAML document must be a mapping")
	}
	return doc.Content[0], nil
}

// extractExtends removes and returns the top-level "extends" scalar from m if present.
func extractExtends(m *yaml.Node, label string) (string, bool, error) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		k := m.Content[i]
		v := m.Content[i+1]
		if k.Value == "extends" {
			if v.Kind != yaml.ScalarNode || strings.TrimSpace(v.Value) == "" {
				return "", false, formatValidationError(label, "extends", "must be a non-empty string")
			}
			name := strings.TrimSpace(v.Value)
			m.Content = append(m.Content[:i], m.Content[i+2:]...)
			return name, true, nil
		}
	}
	return "", false, nil
}

// mergeYAMLMapping deep-merges YAML mappings and full-replaces sequences and scalars.
func mergeYAMLMapping(base, child *yaml.Node) *yaml.Node {
	out := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	index := make(map[string]int, len(base.Content)/2+len(child.Content)/2)

	for i := 0; i+1 < len(base.Content); i += 2 {
		k := cloneYAMLNode(base.Content[i])
		v := cloneYAMLNode(base.Content[i+1])
		index[k.Value] = len(out.Content) + 1
		out.Content = append(out.Content, k, v)
	}
	for i := 0; i+1 < len(child.Content); i += 2 {
		k := cloneYAMLNode(child.Content[i])
		v := cloneYAMLNode(child.Content[i+1])
		if pos, exists := index[k.Value]; exists {
			if out.Content[pos].Kind == yaml.MappingNode && v.Kind == yaml.MappingNode {
				out.Content[pos] = mergeYAMLMapping(out.Content[pos], v)
			} else {
				// Sequences (lists) and scalars are fully replaced.
				out.Content[pos] = v
			}
		} else {
			index[k.Value] = len(out.Content) + 1
			out.Content = append(out.Content, k, v)
		}
	}
	return out
}

func cloneYAMLNode(n *yaml.Node) *yaml.Node {
	if n == nil {
		return nil
	}
	cp := *n
	if len(n.Content) > 0 {
		cp.Content = make([]*yaml.Node, len(n.Content))
		for i, c := range n.Content {
			cp.Content[i] = cloneYAMLNode(c)
		}
	}
	return &cp
}

// ValidateSpec enforces every constraint in docs/schemas/template_spec.v2.schema.json.
func ValidateSpec(s *Spec) error {
	id := s.ID
	if !templateIDRe.MatchString(id) {
		return formatValidationError(id, "id", "must match ^[a-z0-9-]+$")
	}
	if s.SpecVersion != SpecVersion {
		return formatValidationError(id, "spec_version", fmt.Sprintf("must be %d, got %d", SpecVersion, s.SpecVersion))
	}
	if strings.TrimSpace(s.Name) == "" {
		return formatValidationError(id, "name", "must be non-empty")
	}
	if !validTiers[s.Tier] {
		return formatValidationError(id, "tier", fmt.Sprintf("invalid tier %q (want free|premium)", s.Tier))
	}
	if s.ExtraCredits < 0 {
		return formatValidationError(id, "extra_credits", "must be >= 0")
	}
	if s.Tier == TierFree && s.ExtraCredits > 0 {
		return formatValidationError(id, "extra_credits", "free tier template must have extra_credits=0")
	}
	if !validStatuses[s.Status] {
		return formatValidationError(id, "status", fmt.Sprintf("invalid status %q", s.Status))
	}

	// Canvas
	if s.Canvas.Width < 320 || s.Canvas.Height < 240 {
		return formatValidationError(id, "canvas", fmt.Sprintf("invalid dimensions %dx%d", s.Canvas.Width, s.Canvas.Height))
	}
	if s.Canvas.FPS < 24 || s.Canvas.FPS > 120 {
		return formatValidationError(id, "canvas.fps", fmt.Sprintf("must be within [24, 120], got %d", s.Canvas.FPS))
	}

	// Layout
	if !validLayoutModes[s.Layout.Mode] {
		return formatValidationError(id, "layout.mode", fmt.Sprintf("invalid mode %q", s.Layout.Mode))
	}
	if s.Layout.CropWidthRatio <= 0 || s.Layout.CropWidthRatio > 1 {
		return formatValidationError(id, "layout.crop_width_ratio", "must be in (0, 1]")
	}
	if s.Layout.BlurSigma < 0 {
		return formatValidationError(id, "layout.blur_sigma", "must be >= 0")
	}
	if s.Layout.FGYRatio < 0 || s.Layout.FGYRatio > 1 {
		return formatValidationError(id, "layout.fg_y_ratio", "must be in [0, 1]")
	}

	// Intro / Outro
	for _, pair := range []struct {
		name string
		card CardSpec
	}{{"intro", s.Intro}, {"outro", s.Outro}} {
		if pair.card.DurationSec < 0 {
			return formatValidationError(id, pair.name+".duration_sec", "must be >= 0")
		}
		if !validCardStyles[pair.card.Style] {
			return formatValidationError(id, pair.name+".style", fmt.Sprintf("invalid style %q", pair.card.Style))
		}
	}

	// Transition
	if !validTransitions[s.Transition.Type] {
		return formatValidationError(id, "transition.type", fmt.Sprintf("invalid transition %q", s.Transition.Type))
	}
	if s.Transition.DurationSec < 0 {
		return formatValidationError(id, "transition.duration_sec", "must be >= 0")
	}

	// Badge
	if !validBadgePositions[s.Badge.Position] {
		return formatValidationError(id, "badge.position", fmt.Sprintf("invalid position %q", s.Badge.Position))
	}
	if !hexColorRe.MatchString(s.Badge.AccentColor) {
		return formatValidationError(id, "badge.accent_color", fmt.Sprintf("invalid hex color %q", s.Badge.AccentColor))
	}
	if !validBadgeStyles[s.Badge.Style] {
		return formatValidationError(id, "badge.style", fmt.Sprintf("invalid style %q", s.Badge.Style))
	}
	if !validBadgeAnimations[s.Badge.Animate] {
		return formatValidationError(id, "badge.animate", fmt.Sprintf("invalid animate %q", s.Badge.Animate))
	}

	// Audio
	if s.Audio.BGMVolume < 0 || s.Audio.BGMVolume > 2 {
		return formatValidationError(id, "audio.bgm_volume", "must be in [0, 2]")
	}
	if s.Audio.DuckGameVolume < 0 || s.Audio.DuckGameVolume > 2 {
		return formatValidationError(id, "audio.duck_game_volume", "must be in [0, 2]")
	}

	// Watermark
	if !validWatermarkPositions[s.Watermark.Position] {
		return formatValidationError(id, "watermark.position", fmt.Sprintf("invalid position %q", s.Watermark.Position))
	}
	if s.Watermark.Opacity < 0 || s.Watermark.Opacity > 1 {
		return formatValidationError(id, "watermark.opacity", "must be in [0, 1]")
	}

	// Effects
	if !validColorGrades[s.Effects.ColorGrade] {
		return formatValidationError(id, "effects.color_grade", fmt.Sprintf("invalid color_grade %q", s.Effects.ColorGrade))
	}
	if s.Effects.Vignette < 0 || s.Effects.Vignette > 1 {
		return formatValidationError(id, "effects.vignette", "must be in [0, 1]")
	}
	if !validClipFlashes[s.Effects.ClipFlash] {
		return formatValidationError(id, "effects.clip_flash", fmt.Sprintf("invalid clip_flash %q", s.Effects.ClipFlash))
	}
	if s.Effects.ClipFlashSec < 0 || s.Effects.ClipFlashSec > 2 {
		return formatValidationError(id, "effects.clip_flash_sec", "must be in [0, 2]")
	}
	if s.Effects.BGDim < 0 || s.Effects.BGDim > 1 {
		return formatValidationError(id, "effects.bg_dim", "must be in [0, 1]")
	}
	if s.Effects.ProgressBarColor != "" && !hexColorRe.MatchString(s.Effects.ProgressBarColor) {
		return formatValidationError(id, "effects.progress_bar_color", fmt.Sprintf("invalid hex color %q", s.Effects.ProgressBarColor))
	}
	if s.Effects.AudioFadeSec < 0 {
		return formatValidationError(id, "effects.audio_fade_sec", "must be >= 0")
	}

	// Editing
	if !validEditingModes[s.Editing.Mode] {
		return formatValidationError(id, "editing.mode", fmt.Sprintf("invalid mode %q (want none|montage)", s.Editing.Mode))
	}
	if !validEditingPresets[s.Editing.Preset] {
		return formatValidationError(id, "editing.preset", fmt.Sprintf("invalid preset %q", s.Editing.Preset))
	}
	if s.Editing.Mode == EditingModeNone && s.Editing.Preset != EditingPresetNone {
		return formatValidationError(id, "editing.preset", "editing.mode=none requires editing.preset=none")
	}
	if !validSequencing[s.Editing.Sequencing] {
		return formatValidationError(id, "editing.sequencing", fmt.Sprintf("invalid sequencing %q", s.Editing.Sequencing))
	}
	if s.Editing.ClimaxSpeed <= 0 || s.Editing.ClimaxSpeed > 2 {
		return formatValidationError(id, "editing.climax_speed", "must be in (0, 2]")
	}
	if s.Editing.ClimaxZoom < 1 || s.Editing.ClimaxZoom > 2 {
		return formatValidationError(id, "editing.climax_zoom", "must be in [1, 2]")
	}
	if s.Editing.SpellBloom < 0 || s.Editing.SpellBloom > 1 {
		return formatValidationError(id, "editing.spell_bloom", "must be in [0, 1]")
	}
	if s.Editing.CinemaBars < 0 || s.Editing.CinemaBars > 0.25 {
		return formatValidationError(id, "editing.cinema_bars", "must be in [0, 0.25]")
	}
	if s.Editing.HitStopSec < 0 || s.Editing.HitStopSec > 0.5 {
		return formatValidationError(id, "editing.hit_stop_sec", "must be in [0, 0.5]")
	}
	if s.Editing.TargetClipSec < 0 {
		return formatValidationError(id, "editing.target_clip_sec", "must be >= 0")
	}

	// Callout
	if s.Callout.DurationSec < 0 || s.Callout.DelaySec < 0 {
		return formatValidationError(id, "callout", "duration_sec and delay_sec must be >= 0")
	}
	if !validCalloutStyles[s.Callout.Style] {
		return formatValidationError(id, "callout.style", fmt.Sprintf("invalid style %q", s.Callout.Style))
	}
	if !validCalloutPositions[s.Callout.Position] {
		return formatValidationError(id, "callout.position", fmt.Sprintf("invalid position %q", s.Callout.Position))
	}

	// Headline
	if !hexColorRe.MatchString(s.Headline.AccentColor) {
		return formatValidationError(id, "headline.accent_color", fmt.Sprintf("invalid hex color %q", s.Headline.AccentColor))
	}
	if !hexColorRe.MatchString(s.Headline.SecondaryColor) {
		return formatValidationError(id, "headline.secondary_color", fmt.Sprintf("invalid hex color %q", s.Headline.SecondaryColor))
	}
	if !validHeadlineStyles[s.Headline.Style] {
		return formatValidationError(id, "headline.style", fmt.Sprintf("invalid style %q", s.Headline.Style))
	}

	// Events
	for i, ev := range s.Events {
		if !pluginNameRe.MatchString(ev.Plugin) {
			return formatValidationError(id, fmt.Sprintf("events[%d].plugin", i), fmt.Sprintf("invalid plugin name %q", ev.Plugin))
		}
	}

	return nil
}

// DeriveRequiredFeatures computes the sorted worker capability list required to render s.
// Feature identifiers follow docs/contracts.md §2:
//   - segmenter.standard | segmenter.montage
//   - effect.lut3d, effect.hero_theme_inject
//   - audio.sfx
//   - sequencing.<mode> (when non-chronological)
//   - event.<plugin>
func DeriveRequiredFeatures(s Spec) []string {
	set := make(map[string]struct{}, 4)
	if s.Editing.Mode == EditingModeMontage {
		set["segmenter.montage"] = struct{}{}
	} else {
		set["segmenter.standard"] = struct{}{}
	}
	if strings.TrimSpace(s.Effects.LUTFile) != "" {
		set["effect.lut3d"] = struct{}{}
	}
	if s.Effects.HeroThemeInject {
		set["effect.hero_theme_inject"] = struct{}{}
	}
	if strings.TrimSpace(s.Audio.SFXPack) != "" {
		set["audio.sfx"] = struct{}{}
	}
	if s.Editing.Sequencing != "" && s.Editing.Sequencing != SequencingChronological {
		set["sequencing."+s.Editing.Sequencing] = struct{}{}
	}
	for _, ev := range s.Events {
		if ev.Plugin != "" {
			set["event."+ev.Plugin] = struct{}{}
		}
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// FallbackSpec returns a minimal, schema-valid resolved v2 Spec when no templates directory is loaded
// (e.g. unit tests running without TEMPLATES_DIR).
func FallbackSpec(templateID string) Spec {
	id := strings.TrimSpace(templateID)
	if id == "" || !templateIDRe.MatchString(id) {
		id = "default-fallback"
	}
	s := defaultSpec()
	s.SpecVersion = SpecVersion
	s.ID = id
	s.Name = id
	s.Description = "Fallback template spec"
	s.Tier = TierFree
	s.Status = StatusGA
	s.IsDefault = true
	s.Canvas = CanvasSpec{
		Width:  1920,
		Height: 1080,
		FPS:    60,
	}
	s.Layout = LayoutSpec{
		Mode:           "fit",
		CropWidthRatio: 1.0,
		FGYRatio:       0.5,
	}
	s.Transition = TransitionSpec{
		Type:        "fade",
		DurationSec: 0.3,
	}
	s.Badge.Enabled = true
	s.Editing.Mode = EditingModeMontage
	s.Editing.Preset = EditingPresetCinemaMontage
	s.Assets = []AssetRef{}
	s.RequiredFeatures = DeriveRequiredFeatures(s)
	if h, err := computeTemplateHash(s); err == nil {
		s.TemplateHash = h
	}
	return s
}

// ParseIndexFile reads and strictly validates templates/_index.yaml (optional if absent).
func ParseIndexFile(rootDir string) (IndexFile, error) {
	indexPath := filepath.Join(rootDir, "_index.yaml")
	raw, err := os.ReadFile(indexPath)
	if err != nil {
		if os.IsNotExist(err) {
			return IndexFile{}, nil
		}
		return IndexFile{}, fmt.Errorf("read %s: %w", indexPath, err)
	}
	var idx IndexFile
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(&idx); err != nil {
		return IndexFile{}, fmt.Errorf("parse %s: %w", indexPath, err)
	}
	seen := make(map[string]bool, len(idx.BGMCatalog))
	for i := range idx.BGMCatalog {
		entry := &idx.BGMCatalog[i]
		entry.ID = strings.TrimSpace(entry.ID)
		if entry.ID == "" || !baseNameRe.MatchString(entry.ID) {
			return IndexFile{}, fmt.Errorf("%s: bgm_catalog[%d].id %q is invalid", indexPath, i, entry.ID)
		}
		if seen[entry.ID] {
			return IndexFile{}, fmt.Errorf("%s: duplicate bgm_catalog id %q", indexPath, entry.ID)
		}
		seen[entry.ID] = true
		if strings.TrimSpace(entry.Name) == "" {
			entry.Name = entry.ID
		}
		if strings.TrimSpace(entry.File) == "" {
			return IndexFile{}, fmt.Errorf("%s: bgm_catalog[%d].file must be non-empty", indexPath, i)
		}
		if strings.TrimSpace(entry.License) == "" {
			return IndexFile{}, fmt.Errorf("%s: bgm_catalog[%d].license must be non-empty", indexPath, i)
		}
		entry.PreviewURL = "/api/assets/bgm/" + entry.ID
	}
	return idx, nil
}

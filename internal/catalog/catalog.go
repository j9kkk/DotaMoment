package catalog

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"io/fs"
	"regexp"
	"sort"
	"strings"
	"sync"
	"unicode"

	"gopkg.in/yaml.v3"
)

//go:embed data/*.yaml
var embeddedDataFS embed.FS

// ExportSchemaVersion is the current schema version for ExportPayload JSON.
const ExportSchemaVersion = 1

var (
	reSnakeID  = regexp.MustCompile(`^[a-z0-9_]+$`)
	reHexColor = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

	allowedTraits = map[string]bool{
		"skillshot":               true,
		"global_travel":           true,
		"dot_only":                true,
		"mobility":                true,
		"reposition":              true,
		"ultimate":                true,
		"save":                    true,
		"channeled_ult":           true,
		"teleport":                true,
		"big_teamfight":           true,
		"high_impact_counterplay": true,
	}
	allowedSceneCategories = map[string]bool{
		"primary":  true,
		"fallback": true,
	}
	allowedSceneFamilies = map[string]bool{
		"multikill": true,
		"skill":     true,
		"clutch":    true,
		"support":   true,
		"objective": true,
		"combat":    true,
		"custom":    true,
	}
	allowedStatuses = map[string]bool{
		"ga":           true,
		"beta":         true,
		"experimental": true,
		"planned":      true,
	}
	allowedHeroRuleConstructors = map[string]bool{
		"projectile_snipe": true,
		"aoe_impact":       true,
		"chain_ability":    true,
	}
	allowedHeroRuleStatuses = map[string]bool{
		"ga":           true,
		"beta":         true,
		"experimental": true,
	}
	allowedKeyEventRoles = map[string]bool{
		"setup":     true,
		"climax":    true,
		"aftermath": true,
	}
)

var (
	defaultOnce    sync.Once
	defaultCatalog *Catalog
	defaultErr     error
)

// Catalog is the immutable, validated Single Source of Truth for Dota 2 heroes,
// abilities, scenes, hero variants, tags, key event types, and game modes.
type Catalog struct {
	contentHash string

	heroes            []Hero
	heroByID          map[int]Hero
	heroBySlug        map[string]Hero
	heroByNPC         map[string]Hero
	heroAliasToSlug   map[string]string
	heroSlugByCN      map[string]string

	abilities          []Ability
	abilityByName      map[string]Ability
	abilityTraits      map[string]map[string]bool
	modifierSuffixes   []string
	teleportTokens     []string
	saveTokens         []string
	channeledUltTokens []string
	bigTeamfightTokens []string
	counterplayTokens  []string

	scenes            []Scene
	sceneByType       map[string]Scene
	sceneByNormKey    map[string]Scene
	sceneLabelAliases map[string]string

	variants    []Variant
	variantByID map[string]Variant

	tags    []Tag
	tagByID map[string]Tag

	keyEventTypes    []KeyEventType
	keyEventTypeByID map[string]KeyEventType

	gameModes     []GameMode
	gameModeByID  map[int]GameMode
	lobbyTypes    []LobbyType
	lobbyTypeByID map[int]LobbyType

	heroRules       []HeroRule
	heroRuleByID    map[string]HeroRule
	heroRulesBySlug map[string][]HeroRule
}

// Default returns the validated embedded catalog singleton.
func Default() *Catalog {
	defaultOnce.Do(func() {
		sub, err := fs.Sub(embeddedDataFS, "data")
		if err != nil {
			defaultErr = fmt.Errorf("catalog embed sub fs: %w", err)
			return
		}
		defaultCatalog, defaultErr = LoadFromFS(sub)
	})
	if defaultErr != nil {
		panic(fmt.Sprintf("failed to load embedded catalog: %v", defaultErr))
	}
	return defaultCatalog
}

// LoadFromFS parses and strictly validates all catalog YAML files from fsys.
func LoadFromFS(fsys fs.FS) (*Catalog, error) {
	fileNames := []string{
		"heroes.yaml",
		"abilities.yaml",
		"scenes.yaml",
		"variants.yaml",
		"tags.yaml",
		"key_event_types.yaml",
		"game_modes.yaml",
	}

	rawFiles := make(map[string][]byte, len(fileNames))
	hasher := sha256.New()
	for _, name := range fileNames {
		raw, err := fs.ReadFile(fsys, name)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", name, err)
		}
		rawFiles[name] = raw
		hasher.Write([]byte(name))
		hasher.Write([]byte{0})
		hasher.Write(raw)
		hasher.Write([]byte{0})
	}

	var hf heroesFile
	if err := decodeStrictYAML(rawFiles["heroes.yaml"], &hf); err != nil {
		return nil, fmt.Errorf("heroes.yaml: %w", err)
	}
	var af abilitiesFile
	if err := decodeStrictYAML(rawFiles["abilities.yaml"], &af); err != nil {
		return nil, fmt.Errorf("abilities.yaml: %w", err)
	}
	var sf scenesFile
	if err := decodeStrictYAML(rawFiles["scenes.yaml"], &sf); err != nil {
		return nil, fmt.Errorf("scenes.yaml: %w", err)
	}
	var vf variantsFile
	if err := decodeStrictYAML(rawFiles["variants.yaml"], &vf); err != nil {
		return nil, fmt.Errorf("variants.yaml: %w", err)
	}
	var tf tagsFile
	if err := decodeStrictYAML(rawFiles["tags.yaml"], &tf); err != nil {
		return nil, fmt.Errorf("tags.yaml: %w", err)
	}
	var kf keyEventTypesFile
	if err := decodeStrictYAML(rawFiles["key_event_types.yaml"], &kf); err != nil {
		return nil, fmt.Errorf("key_event_types.yaml: %w", err)
	}
	var gf gameModesFile
	if err := decodeStrictYAML(rawFiles["game_modes.yaml"], &gf); err != nil {
		return nil, fmt.Errorf("game_modes.yaml: %w", err)
	}
	var hrf heroRulesFile
	if rawHR, err := fs.ReadFile(fsys, "hero_rules.yaml"); err == nil {
		hasher.Write([]byte("hero_rules.yaml"))
		hasher.Write([]byte{0})
		hasher.Write(rawHR)
		hasher.Write([]byte{0})
		if err := decodeStrictYAML(rawHR, &hrf); err != nil {
			return nil, fmt.Errorf("hero_rules.yaml: %w", err)
		}
	}

	c := &Catalog{
		contentHash:        hex.EncodeToString(hasher.Sum(nil)),
		heroes:             hf.Heroes,
		heroByID:           make(map[int]Hero, len(hf.Heroes)),
		heroBySlug:         make(map[string]Hero, len(hf.Heroes)),
		heroByNPC:          make(map[string]Hero, len(hf.Heroes)),
		heroAliasToSlug:    make(map[string]string),
		heroSlugByCN:       make(map[string]string, len(hf.Heroes)),
		abilities:          af.Abilities,
		abilityByName:      make(map[string]Ability, len(af.Abilities)),
		abilityTraits:      make(map[string]map[string]bool, len(af.Abilities)),
		modifierSuffixes:   af.ModifierSuffixes,
		teleportTokens:     af.TeleportTokens,
		saveTokens:         af.SaveTokens,
		channeledUltTokens: af.ChanneledUltTokens,
		bigTeamfightTokens: af.BigTeamfightTokens,
		counterplayTokens:  af.CounterplayTokens,
		scenes:             sf.Scenes,
		sceneByType:        make(map[string]Scene, len(sf.Scenes)),
		sceneByNormKey:     make(map[string]Scene, len(sf.Scenes)*2),
		sceneLabelAliases:  make(map[string]string, len(sf.LabelAliases)),
		variants:           vf.Variants,
		variantByID:        make(map[string]Variant, len(vf.Variants)),
		tags:               tf.Tags,
		tagByID:            make(map[string]Tag, len(tf.Tags)),
		keyEventTypes:      kf.KeyEventTypes,
		keyEventTypeByID:   make(map[string]KeyEventType, len(kf.KeyEventTypes)),
		gameModes:          gf.GameModes,
		gameModeByID:       make(map[int]GameMode, len(gf.GameModes)),
		lobbyTypes:         gf.LobbyTypes,
		lobbyTypeByID:      make(map[int]LobbyType, len(gf.LobbyTypes)),
		heroRules:          hrf.HeroRules,
		heroRuleByID:       make(map[string]HeroRule, len(hrf.HeroRules)),
		heroRulesBySlug:    make(map[string][]HeroRule),
	}

	for k, v := range sf.LabelAliases {
		nk := normalizeSceneKey(k)
		if prev, dup := c.sceneLabelAliases[nk]; dup {
			return nil, fmt.Errorf("scenes.yaml: duplicate normalized label_alias %q (values %q and %q)", nk, prev, strings.TrimSpace(v))
		}
		c.sceneLabelAliases[nk] = strings.TrimSpace(v)
	}

	if err := c.indexAndValidate(); err != nil {
		return nil, err
	}
	return c, nil
}

func decodeStrictYAML(raw []byte, dst any) error {
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	return dec.Decode(dst)
}

func (c *Catalog) indexAndValidate() error {
	// 1. Heroes
	if len(c.heroes) == 0 {
		return fmt.Errorf("heroes.yaml: empty heroes list")
	}
	for i := range c.heroes {
		h := c.heroes[i]
		if h.ID <= 0 {
			return fmt.Errorf("heroes.yaml[%d]: invalid id %d", i, h.ID)
		}
		if !reSnakeID.MatchString(h.Slug) {
			return fmt.Errorf("heroes.yaml[%d]: invalid slug %q", i, h.Slug)
		}
		expectedNPC := "npc_dota_hero_" + h.Slug
		if h.NPC != expectedNPC {
			return fmt.Errorf("heroes.yaml[%d]: npc %q does not match expected %q", i, h.NPC, expectedNPC)
		}
		if strings.TrimSpace(h.CN) == "" {
			return fmt.Errorf("heroes.yaml[%d]: empty cn for %q", i, h.Slug)
		}
		if h.Theme != nil {
			if h.Theme.Primary != "" && !reHexColor.MatchString(h.Theme.Primary) {
				return fmt.Errorf("heroes.yaml[%d]: invalid theme.primary %q", i, h.Theme.Primary)
			}
			if h.Theme.Accent != "" && !reHexColor.MatchString(h.Theme.Accent) {
				return fmt.Errorf("heroes.yaml[%d]: invalid theme.accent %q", i, h.Theme.Accent)
			}
		}
		if _, exists := c.heroByID[h.ID]; exists {
			return fmt.Errorf("heroes.yaml: duplicate hero id %d", h.ID)
		}
		if _, exists := c.heroBySlug[h.Slug]; exists {
			return fmt.Errorf("heroes.yaml: duplicate hero slug %q", h.Slug)
		}
		if _, exists := c.heroByNPC[h.NPC]; exists {
			return fmt.Errorf("heroes.yaml: duplicate hero npc %q", h.NPC)
		}
		cnKey := strings.TrimSpace(h.CN)
		if prev, exists := c.heroSlugByCN[cnKey]; exists {
			return fmt.Errorf("heroes.yaml: duplicate hero cn %q (slugs %q and %q)", cnKey, prev, h.Slug)
		}
		c.heroByID[h.ID] = h
		c.heroBySlug[h.Slug] = h
		c.heroByNPC[h.NPC] = h
		c.heroSlugByCN[cnKey] = h.Slug
	}
	for _, h := range c.heroes {
		for _, alias := range h.Aliases {
			a := strings.ToLower(strings.TrimSpace(alias))
			if !reSnakeID.MatchString(a) {
				return fmt.Errorf("heroes.yaml: invalid alias %q for %q", alias, h.Slug)
			}
			if _, isCanon := c.heroBySlug[a]; isCanon {
				return fmt.Errorf("heroes.yaml: alias %q collides with canonical hero slug", a)
			}
			if prev, exists := c.heroAliasToSlug[a]; exists {
				return fmt.Errorf("heroes.yaml: duplicate alias %q (targets %q and %q)", a, prev, h.Slug)
			}
			c.heroAliasToSlug[a] = h.Slug
		}
	}

	// 2. Abilities
	for i := range c.abilities {
		ab := c.abilities[i]
		if !reSnakeID.MatchString(ab.Name) {
			return fmt.Errorf("abilities.yaml[%d]: invalid ability name %q", i, ab.Name)
		}
		if _, exists := c.abilityByName[ab.Name]; exists {
			return fmt.Errorf("abilities.yaml: duplicate ability %q", ab.Name)
		}
		traitSet := make(map[string]bool, len(ab.Traits))
		for _, tr := range ab.Traits {
			if !allowedTraits[tr] {
				return fmt.Errorf("abilities.yaml: unknown trait %q on %q", tr, ab.Name)
			}
			if traitSet[tr] {
				return fmt.Errorf("abilities.yaml: duplicate trait %q on %q", tr, ab.Name)
			}
			traitSet[tr] = true
		}
		c.abilityByName[ab.Name] = ab
		c.abilityTraits[ab.Name] = traitSet
	}

	// 3. Scenes
	if len(c.scenes) == 0 {
		return fmt.Errorf("scenes.yaml: empty scenes list")
	}
	for i := range c.scenes {
		sc := c.scenes[i]
		if !reSnakeID.MatchString(sc.Type) {
			return fmt.Errorf("scenes.yaml[%d]: invalid type %q", i, sc.Type)
		}
		if strings.TrimSpace(sc.Label) == "" || strings.TrimSpace(sc.LabelCN) == "" {
			return fmt.Errorf("scenes.yaml[%d]: empty label/label_cn for %q", i, sc.Type)
		}
		if !allowedSceneCategories[sc.Category] {
			return fmt.Errorf("scenes.yaml[%d]: invalid category %q for %q", i, sc.Category, sc.Type)
		}
		if !allowedSceneFamilies[sc.Family] {
			return fmt.Errorf("scenes.yaml[%d]: invalid family %q for %q", i, sc.Family, sc.Type)
		}
		if !allowedStatuses[sc.Status] {
			return fmt.Errorf("scenes.yaml[%d]: invalid status %q for %q", i, sc.Status, sc.Type)
		}
		if !reHexColor.MatchString(sc.Color) {
			return fmt.Errorf("scenes.yaml[%d]: invalid hex color %q for %q", i, sc.Color, sc.Type)
		}
		if sc.PreExpandSec < 0 || sc.PostExpandSec < 0 || sc.MaxDurationSec < 0 {
			return fmt.Errorf("scenes.yaml[%d]: negative duration for %q", i, sc.Type)
		}
		if _, exists := c.sceneByType[sc.Type]; exists {
			return fmt.Errorf("scenes.yaml: duplicate scene type %q", sc.Type)
		}
		normType := normalizeSceneKey(sc.Type)
		normLabel := normalizeSceneKey(sc.Label)
		if prev, exists := c.sceneByNormKey[normType]; exists && prev.Type != sc.Type {
			return fmt.Errorf("scenes.yaml: scene type %q collides with %q", sc.Type, prev.Type)
		}
		if prev, exists := c.sceneByNormKey[normLabel]; exists && prev.Type != sc.Type {
			return fmt.Errorf("scenes.yaml: duplicate normalized scene label %q (scenes %q and %q)", sc.Label, prev.Type, sc.Type)
		}
		c.sceneByType[sc.Type] = sc
		c.sceneByNormKey[normType] = sc
		c.sceneByNormKey[normLabel] = sc
	}
	for aliasKey, aliasCN := range c.sceneLabelAliases {
		if aliasKey == "" || aliasCN == "" {
			return fmt.Errorf("scenes.yaml: empty key or value in label_aliases")
		}
		if prev, collides := c.sceneByNormKey[aliasKey]; collides {
			return fmt.Errorf("scenes.yaml: label_alias %q collides with canonical scene %q", aliasKey, prev.Type)
		}
	}

	// 4. Variants
	for i := range c.variants {
		v := c.variants[i]
		if !reSnakeID.MatchString(v.ID) {
			return fmt.Errorf("variants.yaml[%d]: invalid id %q", i, v.ID)
		}
		if _, exists := c.variantByID[v.ID]; exists {
			return fmt.Errorf("variants.yaml: duplicate variant id %q", v.ID)
		}
		if _, ok := c.heroBySlug[v.HeroSlug]; !ok {
			return fmt.Errorf("variants.yaml[%d]: unknown hero_slug %q for %q", i, v.HeroSlug, v.ID)
		}
		if _, ok := c.sceneByType[v.ParentScene]; !ok {
			return fmt.Errorf("variants.yaml[%d]: unknown parent_scene %q for %q", i, v.ParentScene, v.ID)
		}
		if strings.TrimSpace(v.Label) == "" || strings.TrimSpace(v.LabelCN) == "" {
			return fmt.Errorf("variants.yaml[%d]: empty label/label_cn for %q", i, v.ID)
		}
		if !reHexColor.MatchString(v.BadgeColor) {
			return fmt.Errorf("variants.yaml[%d]: invalid badge_color %q for %q", i, v.BadgeColor, v.ID)
		}
		if !allowedStatuses[v.Status] {
			return fmt.Errorf("variants.yaml[%d]: invalid status %q for %q", i, v.Status, v.ID)
		}
		c.variantByID[v.ID] = v
	}

	// 5. Tags
	for i := range c.tags {
		tg := c.tags[i]
		if !reSnakeID.MatchString(tg.ID) {
			return fmt.Errorf("tags.yaml[%d]: invalid tag id %q", i, tg.ID)
		}
		if strings.TrimSpace(tg.LabelCN) == "" {
			return fmt.Errorf("tags.yaml[%d]: empty label_cn for %q", i, tg.ID)
		}
		if _, exists := c.tagByID[tg.ID]; exists {
			return fmt.Errorf("tags.yaml: duplicate tag id %q", tg.ID)
		}
		c.tagByID[tg.ID] = tg
	}

	// 6. KeyEventTypes
	for i := range c.keyEventTypes {
		ke := c.keyEventTypes[i]
		if !reSnakeID.MatchString(ke.ID) {
			return fmt.Errorf("key_event_types.yaml[%d]: invalid id %q", i, ke.ID)
		}
		if strings.TrimSpace(ke.VerbCN) == "" {
			return fmt.Errorf("key_event_types.yaml[%d]: empty verb_cn for %q", i, ke.ID)
		}
		if !allowedKeyEventRoles[ke.DefaultRole] {
			return fmt.Errorf("key_event_types.yaml[%d]: invalid default_role %q for %q", i, ke.DefaultRole, ke.ID)
		}
		if ke.DefaultWeight <= 0 {
			return fmt.Errorf("key_event_types.yaml[%d]: non-positive default_weight for %q", i, ke.ID)
		}
		if _, exists := c.keyEventTypeByID[ke.ID]; exists {
			return fmt.Errorf("key_event_types.yaml: duplicate key_event_type %q", ke.ID)
		}
		c.keyEventTypeByID[ke.ID] = ke
	}

	// 7. GameModes & LobbyTypes
	seenModeCode := make(map[string]bool, len(c.gameModes))
	for i := range c.gameModes {
		gm := c.gameModes[i]
		if gm.ID < 0 || !reSnakeID.MatchString(gm.Code) || strings.TrimSpace(gm.NameCN) == "" {
			return fmt.Errorf("game_modes.yaml: invalid game_mode entry %+v", gm)
		}
		if _, exists := c.gameModeByID[gm.ID]; exists {
			return fmt.Errorf("game_modes.yaml: duplicate game_mode id %d", gm.ID)
		}
		if seenModeCode[gm.Code] {
			return fmt.Errorf("game_modes.yaml: duplicate game_mode code %q", gm.Code)
		}
		seenModeCode[gm.Code] = true
		c.gameModeByID[gm.ID] = gm
	}
	seenLobbyCode := make(map[string]bool, len(c.lobbyTypes))
	for i := range c.lobbyTypes {
		lt := c.lobbyTypes[i]
		if lt.ID < 0 || !reSnakeID.MatchString(lt.Code) || strings.TrimSpace(lt.NameCN) == "" {
			return fmt.Errorf("game_modes.yaml: invalid lobby_type entry %+v", lt)
		}
		if _, exists := c.lobbyTypeByID[lt.ID]; exists {
			return fmt.Errorf("game_modes.yaml: duplicate lobby_type id %d", lt.ID)
		}
		if seenLobbyCode[lt.Code] {
			return fmt.Errorf("game_modes.yaml: duplicate lobby_type code %q", lt.Code)
		}
		seenLobbyCode[lt.Code] = true
		c.lobbyTypeByID[lt.ID] = lt
	}

	// 8. HeroRules (D-09 parameterized Go constructors schema validation)
	seenVariantRule := make(map[string]string, len(c.heroRules))
	for i := range c.heroRules {
		hr := c.heroRules[i]
		if !reSnakeID.MatchString(hr.ID) {
			return fmt.Errorf("hero_rules.yaml[%d]: invalid id %q", i, hr.ID)
		}
		if _, exists := c.heroRuleByID[hr.ID]; exists {
			return fmt.Errorf("hero_rules.yaml: duplicate id %q", hr.ID)
		}
		if prevID, exists := seenVariantRule[hr.VariantID]; exists {
			return fmt.Errorf("hero_rules.yaml[%d]: duplicate variant_id %q (already bound to rule %q)", i, hr.VariantID, prevID)
		}
		if _, ok := c.heroBySlug[hr.HeroSlug]; !ok {
			return fmt.Errorf("hero_rules.yaml[%d]: unknown hero_slug %q for %q", i, hr.HeroSlug, hr.ID)
		}
		v, ok := c.variantByID[hr.VariantID]
		if !ok {
			return fmt.Errorf("hero_rules.yaml[%d]: unknown variant_id %q for %q", i, hr.VariantID, hr.ID)
		}
		if v.HeroSlug != hr.HeroSlug {
			return fmt.Errorf("hero_rules.yaml[%d]: variant %q hero_slug %q != rule hero_slug %q", i, hr.VariantID, v.HeroSlug, hr.HeroSlug)
		}
		if v.ParentScene != hr.ParentScene {
			return fmt.Errorf("hero_rules.yaml[%d]: variant %q parent_scene %q != rule parent_scene %q", i, hr.VariantID, v.ParentScene, hr.ParentScene)
		}
		if v.Status != hr.Status {
			return fmt.Errorf("hero_rules.yaml[%d]: variant %q status %q != rule status %q", i, hr.VariantID, v.Status, hr.Status)
		}
		if _, ok := c.sceneByType[hr.ParentScene]; !ok {
			return fmt.Errorf("hero_rules.yaml[%d]: unknown parent_scene %q for %q", i, hr.ParentScene, hr.ID)
		}
		if !allowedHeroRuleConstructors[hr.Constructor] {
			return fmt.Errorf("hero_rules.yaml[%d]: invalid constructor %q for %q", i, hr.Constructor, hr.ID)
		}
		if !allowedHeroRuleStatuses[hr.Status] {
			return fmt.Errorf("hero_rules.yaml[%d]: invalid status %q for %q", i, hr.Status, hr.ID)
		}
		if hr.ScoreBonus < 0 || hr.ScoreBonus > 25 {
			return fmt.Errorf("hero_rules.yaml[%d]: score_bonus %d out of [0,25] for %q", i, hr.ScoreBonus, hr.ID)
		}
		if err := c.validateHeroRuleParams(hr); err != nil {
			return fmt.Errorf("hero_rules.yaml[%d] (%s): %w", i, hr.ID, err)
		}
		seenVariantRule[hr.VariantID] = hr.ID
		c.heroRuleByID[hr.ID] = hr
		c.heroRulesBySlug[hr.HeroSlug] = append(c.heroRulesBySlug[hr.HeroSlug], hr)
	}

	return nil
}

func (c *Catalog) validateHeroRuleParams(hr HeroRule) error {
	p := hr.Params
	if len(p.Abilities) == 0 {
		return fmt.Errorf("params.abilities must be non-empty")
	}
	if p.WindowSec <= 0 || p.WindowSec > 30 {
		return fmt.Errorf("params.window_sec %.2f out of (0,30]", p.WindowSec)
	}
	seenPrimary := make(map[string]bool, len(p.Abilities))
	for _, ab := range p.Abilities {
		if _, ok := c.abilityByName[ab]; !ok {
			return fmt.Errorf("unknown ability %q (not registered in abilities.yaml)", ab)
		}
		if seenPrimary[ab] {
			return fmt.Errorf("duplicate ability %q in params.abilities", ab)
		}
		seenPrimary[ab] = true
	}
	seenFollow := make(map[string]bool, len(p.FollowUpAbilities))
	for _, ab := range p.FollowUpAbilities {
		if _, ok := c.abilityByName[ab]; !ok {
			return fmt.Errorf("unknown follow_up ability %q (not registered in abilities.yaml)", ab)
		}
		if seenFollow[ab] {
			return fmt.Errorf("duplicate ability %q in params.follow_up_abilities", ab)
		}
		seenFollow[ab] = true
	}
	switch hr.Constructor {
	case "projectile_snipe":
		if p.MinTargets != 0 || p.RequireTeamKills != 0 || p.MinCasts != 0 || p.MinKills != 0 || p.MinDamage != 0 || p.RequireStolenUlt {
			return fmt.Errorf("projectile_snipe disallows aoe_impact/chain_ability params")
		}
		if p.MinDistance < 0 || p.MinDistance > 15000 {
			return fmt.Errorf("projectile_snipe params.min_distance %.1f out of [0,15000]", p.MinDistance)
		}
		if p.MinDistance == 0 && !p.RequireFog {
			return fmt.Errorf("projectile_snipe requires min_distance > 0 or require_fog=true")
		}
	case "aoe_impact":
		if p.MinDistance != 0 || p.RequireFog || p.RequireKill || p.MinCasts != 0 || p.MinKills != 0 || p.MinDamage != 0 || p.RequireStolenUlt {
			return fmt.Errorf("aoe_impact disallows projectile_snipe/chain_ability params")
		}
		if p.MinTargets < 2 || p.MinTargets > 5 {
			return fmt.Errorf("aoe_impact params.min_targets %d out of [2,5]", p.MinTargets)
		}
		if p.RequireTeamKills < 0 || p.RequireTeamKills > 5 {
			return fmt.Errorf("aoe_impact params.require_team_kills %d out of [0,5]", p.RequireTeamKills)
		}
	case "chain_ability":
		if p.MinDistance != 0 || p.RequireFog || p.RequireKill || p.MinTargets != 0 || p.RequireTeamKills != 0 {
			return fmt.Errorf("chain_ability disallows projectile_snipe/aoe_impact params")
		}
		if p.MinCasts < 1 || p.MinCasts > 10 {
			return fmt.Errorf("chain_ability params.min_casts %d out of [1,10]", p.MinCasts)
		}
		if p.MinKills < 0 || p.MinKills > 5 {
			return fmt.Errorf("chain_ability params.min_kills %d out of [0,5]", p.MinKills)
		}
		if p.MinDamage < 0 {
			return fmt.Errorf("chain_ability params.min_damage %d must be >= 0", p.MinDamage)
		}
	}
	return nil
}

// HeroRules returns a copy of all validated hero signature rules from hero_rules.yaml.
func (c *Catalog) HeroRules() []HeroRule {
	out := make([]HeroRule, len(c.heroRules))
	copy(out, c.heroRules)
	return out
}

// HeroRulesForHero returns all validated signature rules registered for heroSlug (O(1) lookup).
func (c *Catalog) HeroRulesForHero(heroSlug string) []HeroRule {
	slug := c.NormalizeHeroSlug(heroSlug)
	rules := c.heroRulesBySlug[slug]
	if len(rules) == 0 {
		return nil
	}
	out := make([]HeroRule, len(rules))
	copy(out, rules)
	return out
}

// ContentHash returns the deterministic SHA-256 hex digest of all catalog YAML files.
func (c *Catalog) ContentHash() string {
	return c.contentHash
}

// ShortHash returns the 12-character prefix of ContentHash for version stamps.
func (c *Catalog) ShortHash() string {
	if len(c.contentHash) >= 12 {
		return c.contentHash[:12]
	}
	return c.contentHash
}

// ---- Hero lookups ----

func (c *Catalog) Heroes() []Hero {
	out := make([]Hero, len(c.heroes))
	copy(out, c.heroes)
	return out
}

func (c *Catalog) HeroByID(id int) (Hero, bool) {
	h, ok := c.heroByID[id]
	return h, ok
}

func (c *Catalog) HeroBySlug(slug string) (Hero, bool) {
	norm := c.NormalizeHeroSlug(slug)
	if norm == "" {
		return Hero{}, false
	}
	h, ok := c.heroBySlug[norm]
	return h, ok
}

func (c *Catalog) HeroByNPC(npc string) (Hero, bool) {
	return c.HeroBySlug(npc)
}

// NormalizeHeroSlug normalizes npc_dota_hero_*, npc_dota_*, whitespace/hyphens, and aliases to canonical slug.
func (c *Catalog) NormalizeHeroSlug(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	s = strings.TrimPrefix(s, "npc_dota_hero_")
	s = strings.TrimPrefix(s, "npc_dota_")
	s = strings.ReplaceAll(s, "-", "_")
	s = strings.Join(strings.Fields(s), "_")
	if mapped, ok := c.heroAliasToSlug[s]; ok {
		return mapped
	}
	return s
}

// HeroCN returns the Simplified Chinese name for a hero NPC name, slug, or alias.
// Falls back to Title Case English when unknown; returns "" for empty input.
func (c *Catalog) HeroCN(npcOrSlug string) string {
	trimmed := strings.TrimSpace(npcOrSlug)
	if trimmed == "" {
		return ""
	}
	slug := c.NormalizeHeroSlug(trimmed)
	if h, ok := c.heroBySlug[slug]; ok {
		return h.CN
	}
	return titleCaseSlug(slug)
}

func (c *Catalog) HeroIDToCN(heroID int) string {
	if h, ok := c.heroByID[heroID]; ok {
		return h.CN
	}
	return ""
}

func (c *Catalog) HeroIDToSlug(heroID int) string {
	if h, ok := c.heroByID[heroID]; ok {
		return h.Slug
	}
	return ""
}

func (c *Catalog) HeroSlugByCN(cn string) string {
	return c.heroSlugByCN[strings.TrimSpace(cn)]
}

// ---- Scene & Variant lookups ----

func (c *Catalog) Scene(sceneType string) (Scene, bool) {
	sc, ok := c.sceneByType[strings.ToLower(strings.TrimSpace(sceneType))]
	return sc, ok
}

// AllScenes returns all scenes sorted by Priority ascending, then Type ascending.
func (c *Catalog) AllScenes() []Scene {
	out := make([]Scene, len(c.scenes))
	copy(out, c.scenes)
	sort.Slice(out, func(i, j int) bool {
		if out[i].Priority != out[j].Priority {
			return out[i].Priority < out[j].Priority
		}
		return out[i].Type < out[j].Type
	})
	return out
}

// SceneLabelCN resolves a scene type or English label to its Simplified Chinese title.
// Empty input returns "高光时刻"; unknown non-empty input is returned unchanged.
func (c *Catalog) SceneLabelCN(typeOrLabel string) string {
	raw := strings.TrimSpace(typeOrLabel)
	if raw == "" {
		return "高光时刻"
	}
	if sc, ok := c.sceneByType[strings.ToLower(raw)]; ok && sc.LabelCN != "" {
		return sc.LabelCN
	}
	norm := normalizeSceneKey(raw)
	if sc, ok := c.sceneByNormKey[norm]; ok && sc.LabelCN != "" {
		return sc.LabelCN
	}
	if cn, ok := c.sceneLabelAliases[norm]; ok && cn != "" {
		return cn
	}
	return raw
}

func (c *Catalog) IsHighImpactScene(typeOrLabel string) bool {
	raw := strings.TrimSpace(typeOrLabel)
	if raw == "" {
		return false
	}
	if sc, ok := c.sceneByType[strings.ToLower(raw)]; ok {
		return sc.HighImpact
	}
	if sc, ok := c.sceneByNormKey[normalizeSceneKey(raw)]; ok {
		return sc.HighImpact
	}
	return false
}

func (c *Catalog) Variant(id string) (Variant, bool) {
	v, ok := c.variantByID[strings.ToLower(strings.TrimSpace(id))]
	return v, ok
}

func (c *Catalog) AllVariants() []Variant {
	out := make([]Variant, len(c.variants))
	copy(out, c.variants)
	return out
}

// ---- Ability lookups ----

func (c *Catalog) Ability(name string) (Ability, bool) {
	ab, ok := c.abilityByName[strings.ToLower(strings.TrimSpace(name))]
	return ab, ok
}

func (c *Catalog) AllAbilities() []Ability {
	out := make([]Ability, len(c.abilities))
	copy(out, c.abilities)
	return out
}

func (c *Catalog) AbilityHasTrait(name, trait string) bool {
	ts, ok := c.abilityTraits[strings.ToLower(strings.TrimSpace(name))]
	if !ok {
		return false
	}
	return ts[trait]
}

func (c *Catalog) IsSkillshot(name string) bool {
	return c.AbilityHasTrait(name, "skillshot")
}

func (c *Catalog) IsGlobalTravelSkillshot(name string) bool {
	return c.AbilityHasTrait(name, "global_travel")
}

func (c *Catalog) IsDotOnlyInflictor(name string) bool {
	return c.AbilityHasTrait(name, "dot_only")
}

func (c *Catalog) IsMobilityAbility(name string) bool {
	return c.AbilityHasTrait(name, "mobility")
}

func (c *Catalog) IsRepositionAbility(name string) bool {
	return c.AbilityHasTrait(name, "reposition")
}

func (c *Catalog) IsKnownUltimate(name string) bool {
	return c.AbilityHasTrait(name, "ultimate")
}

func (c *Catalog) IsSaveAbilityOrModifier(name string) bool {
	if c.AbilityHasTrait(name, "save") {
		return true
	}
	return matchesAnyToken(name, c.saveTokens)
}

func (c *Catalog) IsChanneledUltimate(name string) bool {
	if c.AbilityHasTrait(name, "channeled_ult") || c.AbilityHasTrait(name, "ultimate") {
		return true
	}
	return matchesAnyToken(name, c.channeledUltTokens)
}

func (c *Catalog) IsTeleportAbility(name string) bool {
	if c.AbilityHasTrait(name, "teleport") {
		return true
	}
	return matchesAnyToken(name, c.teleportTokens)
}

func (c *Catalog) IsBigTeamfightModifier(modName, ability string) bool {
	if c.AbilityHasTrait(ability, "big_teamfight") {
		return true
	}
	combined := strings.ToLower(modName + " " + ability)
	for _, tok := range c.bigTeamfightTokens {
		if strings.Contains(combined, tok) {
			return true
		}
	}
	return false
}

func (c *Catalog) IsHighImpactCounterplay(ability string) bool {
	ab := strings.ToLower(strings.TrimSpace(ability))
	if ab == "" {
		return false
	}
	if c.IsKnownUltimate(ab) || c.AbilityHasTrait(ab, "high_impact_counterplay") {
		return true
	}
	return matchesAnyToken(ab, c.counterplayTokens)
}

// AbilityCN resolves an ability, active item, or modifier name to its Simplified Chinese name.
// Handles modifier_ prefix, known modifier suffixes, item_ fallback, and Title Case fallback.
func (c *Catalog) AbilityCN(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	key := strings.ToLower(trimmed)
	if ab, ok := c.abilityByName[key]; ok && ab.CN != "" {
		return ab.CN
	}
	cleaned := key
	if strings.HasPrefix(cleaned, "modifier_") {
		cleaned = strings.TrimPrefix(cleaned, "modifier_")
		if ab, ok := c.abilityByName[cleaned]; ok && ab.CN != "" {
			return ab.CN
		}
		for _, suf := range c.modifierSuffixes {
			if strings.HasSuffix(cleaned, suf) {
				base := strings.TrimSuffix(cleaned, suf)
				if ab, ok := c.abilityByName[base]; ok && ab.CN != "" {
					return ab.CN
				}
			}
		}
		if ab, ok := c.abilityByName["item_"+cleaned]; ok && ab.CN != "" {
			return ab.CN
		}
	}
	fallback := strings.TrimPrefix(cleaned, "item_")
	return titleCaseSlug(fallback)
}

// ---- Tags, KeyEventTypes, GameModes ----

func (c *Catalog) Tag(id string) (Tag, bool) {
	t, ok := c.tagByID[strings.ToLower(strings.TrimSpace(id))]
	return t, ok
}

func (c *Catalog) AllTags() []Tag {
	out := make([]Tag, len(c.tags))
	copy(out, c.tags)
	return out
}

func (c *Catalog) KeyEventType(id string) (KeyEventType, bool) {
	ke, ok := c.keyEventTypeByID[strings.ToLower(strings.TrimSpace(id))]
	return ke, ok
}

func (c *Catalog) AllKeyEventTypes() []KeyEventType {
	out := make([]KeyEventType, len(c.keyEventTypes))
	copy(out, c.keyEventTypes)
	return out
}

func (c *Catalog) GameMode(id int) (GameMode, bool) {
	gm, ok := c.gameModeByID[id]
	return gm, ok
}

func (c *Catalog) LobbyType(id int) (LobbyType, bool) {
	lt, ok := c.lobbyTypeByID[id]
	return lt, ok
}

func (c *Catalog) IsSupportedRecentMatch(gameMode, lobbyType int) bool {
	gm, okG := c.gameModeByID[gameMode]
	lt, okL := c.lobbyTypeByID[lobbyType]
	return okG && gm.SupportedRecent && okL && lt.SupportedRecent
}

// ---- Helpers ----

func normalizeSceneKey(raw string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(strings.ToUpper(strings.TrimSpace(raw)), "_", " ")), " ")
}

func matchesAnyToken(raw string, tokens []string) bool {
	if raw == "" {
		return false
	}
	lower := strings.ToLower(strings.TrimSpace(raw))
	for _, tok := range tokens {
		if tok != "" && strings.Contains(lower, tok) {
			return true
		}
	}
	return false
}

func titleCaseSlug(slug string) string {
	parts := strings.Split(slug, "_")
	words := make([]string, 0, len(parts))
	for _, part := range parts {
		if part == "" {
			continue
		}
		runes := []rune(part)
		runes[0] = unicode.ToUpper(runes[0])
		words = append(words, string(runes))
	}
	return strings.Join(words, " ")
}

package catalog

// HeroTheme holds optional hero-specific accent palette for runtime template theme injection.
type HeroTheme struct {
	Primary string `yaml:"primary,omitempty" json:"primary,omitempty"`
	Accent  string `yaml:"accent,omitempty" json:"accent,omitempty"`
}

// Hero is a canonical Dota 2 hero entry from heroes.yaml.
type Hero struct {
	ID      int        `yaml:"id" json:"id"`
	Slug    string     `yaml:"slug" json:"slug"`
	NPC     string     `yaml:"npc" json:"npc"`
	CN      string     `yaml:"cn" json:"cn"`
	Aliases []string   `yaml:"aliases,omitempty" json:"aliases,omitempty"`
	Theme   *HeroTheme `yaml:"theme,omitempty" json:"theme,omitempty"`
}

// Ability is a canonical Dota 2 ability or active item entry from abilities.yaml.
type Ability struct {
	Name   string   `yaml:"name" json:"name"`
	CN     string   `yaml:"cn,omitempty" json:"cn,omitempty"`
	Traits []string `yaml:"traits,omitempty" json:"traits,omitempty"`
}

// Scene is a canonical highlight scene definition from scenes.yaml.
type Scene struct {
	Type           string  `yaml:"type" json:"type"`
	Label          string  `yaml:"label" json:"label"`
	LabelCN        string  `yaml:"label_cn" json:"label_cn"`
	Category       string  `yaml:"category" json:"category"`
	Family         string  `yaml:"family" json:"family"`
	Status         string  `yaml:"status" json:"status"`
	BaseScore      int     `yaml:"base_score" json:"base_score"`
	Priority       int     `yaml:"priority" json:"priority"`
	PreExpandSec   float64 `yaml:"pre_expand_sec" json:"pre_expand_sec"`
	PostExpandSec  float64 `yaml:"post_expand_sec" json:"post_expand_sec"`
	MaxDurationSec float64 `yaml:"max_duration_sec" json:"max_duration_sec"`
	HighImpact     bool    `yaml:"high_impact" json:"high_impact"`
	Color          string  `yaml:"color" json:"color"`
}

// Variant is an optional hero-specific highlight variant layered on top of a generic scene.
type Variant struct {
	ID          string `yaml:"id" json:"id"`
	HeroSlug    string `yaml:"hero_slug" json:"hero_slug"`
	ParentScene string `yaml:"parent_scene" json:"parent_scene"`
	Label       string `yaml:"label" json:"label"`
	LabelCN     string `yaml:"label_cn" json:"label_cn"`
	BadgeColor  string `yaml:"badge_color" json:"badge_color"`
	Status      string `yaml:"status" json:"status"`
}

// HeroRuleParams holds constructor-specific typed parameters validated strictly from hero_rules.yaml.
type HeroRuleParams struct {
	Abilities         []string `yaml:"abilities" json:"abilities"`
	FollowUpAbilities []string `yaml:"follow_up_abilities,omitempty" json:"follow_up_abilities,omitempty"`
	WindowSec         float64  `yaml:"window_sec" json:"window_sec"`
	MinKills          int      `yaml:"min_kills,omitempty" json:"min_kills,omitempty"`
	MinCasts          int      `yaml:"min_casts,omitempty" json:"min_casts,omitempty"`
	MinTargets        int      `yaml:"min_targets,omitempty" json:"min_targets,omitempty"`
	MinDistance       float64  `yaml:"min_distance,omitempty" json:"min_distance,omitempty"`
	MinDamage         int      `yaml:"min_damage,omitempty" json:"min_damage,omitempty"`
	RequireFog        bool     `yaml:"require_fog,omitempty" json:"require_fog,omitempty"`
	RequireKill       bool     `yaml:"require_kill,omitempty" json:"require_kill,omitempty"`
	RequireTeamKills  int      `yaml:"require_team_kills,omitempty" json:"require_team_kills,omitempty"`
	RequireStolenUlt  bool     `yaml:"require_stolen_ult,omitempty" json:"require_stolen_ult,omitempty"`
}

// HeroRule defines one parameterized hero signature detector rule from hero_rules.yaml (D-09).
type HeroRule struct {
	ID          string         `yaml:"id" json:"id"`
	HeroSlug    string         `yaml:"hero_slug" json:"hero_slug"`
	VariantID   string         `yaml:"variant_id" json:"variant_id"`
	ParentScene string         `yaml:"parent_scene" json:"parent_scene"`
	Constructor string         `yaml:"constructor" json:"constructor"` // projectile_snipe | aoe_impact | chain_ability
	Status      string         `yaml:"status" json:"status"`           // ga | beta | experimental
	ScoreBonus  int            `yaml:"score_bonus" json:"score_bonus"`
	Params      HeroRuleParams `yaml:"params" json:"params"`
}

// Tag is a semantic highlight tag definition from tags.yaml.
type Tag struct {
	ID         string `yaml:"id" json:"id"`
	LabelCN    string `yaml:"label_cn" json:"label_cn"`
	Noisy      bool   `yaml:"noisy" json:"noisy"`
	ColorClass string `yaml:"color_class,omitempty" json:"color_class,omitempty"`
}

// KeyEventType defines a clip key event type from key_event_types.yaml.
type KeyEventType struct {
	ID            string  `yaml:"id" json:"id"`
	VerbCN        string  `yaml:"verb_cn" json:"verb_cn"`
	DefaultRole   string  `yaml:"default_role" json:"default_role"`
	DefaultWeight float64 `yaml:"default_weight" json:"default_weight"`
}

// GameMode defines a Dota 2 game mode from game_modes.yaml.
type GameMode struct {
	ID              int    `yaml:"id" json:"id"`
	Code            string `yaml:"code" json:"code"`
	NameCN          string `yaml:"name_cn" json:"name_cn"`
	SupportedRecent bool   `yaml:"supported_recent" json:"supported_recent"`
	IsTurbo         bool   `yaml:"is_turbo" json:"is_turbo"`
}

// LobbyType defines a Dota 2 lobby type from game_modes.yaml.
type LobbyType struct {
	ID              int    `yaml:"id" json:"id"`
	Code            string `yaml:"code" json:"code"`
	NameCN          string `yaml:"name_cn" json:"name_cn"`
	SupportedRecent bool   `yaml:"supported_recent" json:"supported_recent"`
}

// ExportPayload is the canonical JSON representation served by GET /api/catalog
// and exported to renderer/catalog.json for the Python worker.
type ExportPayload struct {
	SchemaVersion     int               `json:"schema_version"`
	CatalogHash       string            `json:"catalog_hash"`
	Heroes            []Hero            `json:"heroes"`
	HeroAliases       map[string]string `json:"hero_aliases"`
	Abilities         []Ability         `json:"abilities"`
	Scenes            []Scene           `json:"scenes"`
	SceneLabelAliases map[string]string `json:"scene_label_aliases"`
	Variants          []Variant         `json:"variants"`
	Tags              []Tag             `json:"tags"`
	KeyEventTypes     []KeyEventType    `json:"key_event_types"`
	GameModes         []GameMode        `json:"game_modes"`
	LobbyTypes        []LobbyType       `json:"lobby_types"`
}

// Raw YAML file wrappers (strictly unmarshaled with KnownFields(true)).
type heroesFile struct {
	Heroes []Hero `yaml:"heroes"`
}

type abilitiesFile struct {
	ModifierSuffixes   []string  `yaml:"modifier_suffixes"`
	TeleportTokens     []string  `yaml:"teleport_tokens"`
	SaveTokens         []string  `yaml:"save_tokens"`
	ChanneledUltTokens []string  `yaml:"channeled_ult_tokens"`
	BigTeamfightTokens []string  `yaml:"big_teamfight_tokens"`
	CounterplayTokens  []string  `yaml:"counterplay_tokens"`
	Abilities          []Ability `yaml:"abilities"`
}

type scenesFile struct {
	LabelAliases map[string]string `yaml:"label_aliases"`
	Scenes       []Scene           `yaml:"scenes"`
}

type variantsFile struct {
	Variants []Variant `yaml:"variants"`
}

type tagsFile struct {
	Tags []Tag `yaml:"tags"`
}

type keyEventTypesFile struct {
	KeyEventTypes []KeyEventType `yaml:"key_event_types"`
}

type gameModesFile struct {
	GameModes  []GameMode  `yaml:"game_modes"`
	LobbyTypes []LobbyType `yaml:"lobby_types"`
}

type heroRulesFile struct {
	HeroRules []HeroRule `yaml:"hero_rules"`
}

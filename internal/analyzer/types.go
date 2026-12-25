package analyzer

import (
	"encoding/json"
	"time"

	"github.com/j9kkk/dotamoment/internal/catalog"
)

// HighlightsSchemaVersion 是冻结的 Highlights 契约主版本号（见 docs/schemas/highlights.v2.schema.json）。
const HighlightsSchemaVersion = 2

// AnalyzerCodeVersion 是识别引擎代码语义版本；与 catalog 短哈希拼接组成 AnalyzerVersion。
const AnalyzerCodeVersion = "v2.0.0"

// AnalyzerVersion 返回当前分析器完整版本戳（代码版本 + 内嵌 Catalog 短哈希）。
func AnalyzerVersion() string {
	return AnalyzerCodeVersion + "+" + catalog.Default().ShortHash()
}

// 局内动态定位枚举常量（与 highlights.v2.schema.json 对齐）。
const (
	RoleCore    = "core"
	RoleSupport = "support"
	RoleFlex    = "flex"

	RoleArcSteadyCore    = "steady_core"
	RoleArcSteadySupport = "steady_support"
	RoleArcSupportToCore = "support_to_core"
	RoleArcCoreToSupport = "core_to_support"
	RoleArcFlex          = "flex"
)

// KDAStats 表示规范化的局内 KDA（永不省略 0 值，与 kda=null 严格区分）。
type KDAStats struct {
	Kills   int `json:"kills"`
	Deaths  int `json:"deaths"`
	Assists int `json:"assists"`
}

// RoleProfile 描述目标玩家在单局内的动态经济与辅助行为定位轨迹。
// 仅依赖局内队内相对排名与插眼/救人行为，不绑定静态英雄角色，且永不作为片段准入门槛。
type RoleProfile struct {
	Early      string  `json:"early"`
	Late       string  `json:"late"`
	Arc        string  `json:"arc"`
	Confidence float64 `json:"confidence"`
}

// DefaultRoleProfile 返回置信度不足时的保守灵活位画像。
func DefaultRoleProfile() RoleProfile {
	return RoleProfile{
		Early:      RoleFlex,
		Late:       RoleFlex,
		Arc:        RoleArcFlex,
		Confidence: 0,
	}
}

// KeyEventRole 描述关键事件在片段叙事中的角色。
const (
	KeyEventRoleSetup     = "setup"
	KeyEventRoleClimax    = "climax"
	KeyEventRoleAftermath = "aftermath"
)

// SceneCategory 区分主高光场景与兜底补足场景。
type SceneCategory string

const (
	CategoryPrimary  SceneCategory = "primary"
	CategoryFallback SceneCategory = "fallback"
)

// SceneMeta 描述一类高光场景的静态元信息（由 internal/catalog 驱动）。
type SceneMeta struct {
	Type           string        `json:"type"`
	Label          string        `json:"label"`
	LabelCN        string        `json:"label_cn"`
	Category       SceneCategory `json:"category"`
	BaseScore      int           `json:"base_score"`
	Priority       int           `json:"priority"`
	PreExpandSec   float64       `json:"pre_expand_sec"`
	PostExpandSec  float64       `json:"post_expand_sec"`
	MaxDurationSec float64       `json:"max_duration_sec"`
}

// Moment 是单个 Detector 产出的候选高光区间（尚未扩展、合并或裁切）。
type Moment struct {
	Type           string
	Variant        string
	StartSec       float64
	EndSec         float64
	Score          int
	Priority       int
	Category       SceneCategory
	PreExpandSec   float64
	PostExpandSec  float64
	MaxDurationSec float64
	TargetKills    int
	AssistOnly     bool
	Tags           []string
	KeyEvents      []KeyEvent
	Reasons        []string
	Meta           map[string]any
}

// ViewMode 定义片段录制时使用的游戏内镜头模式。
type ViewMode string

const (
	ViewModeHeroChase  ViewMode = "hero_chase"
	ViewModePlayerView ViewMode = "player_view"
	ViewModeDirected   ViewMode = "directed"
	ViewModeFree       ViewMode = "free"
)

// CameraCue 表示片段播放到某一时刻时的镜头切换指令。
type CameraCue struct {
	AtSec        float64  `json:"at_sec"`
	Mode         ViewMode `json:"mode"`
	SubjectSlot  *int     `json:"subject_slot,omitempty"`
	ShoulderView bool     `json:"shoulder_view,omitempty"`
}

// CameraPlan 是 CameraDirector 为单段 Clip 生成的镜头调度方案。
type CameraPlan struct {
	Mode   ViewMode    `json:"mode"`
	Reason string      `json:"reason,omitempty"`
	Cues   []CameraCue `json:"cues,omitempty"`
}

// KeyEvent 记录片段内部的关键高光时刻（游戏时间秒），供动态混剪引擎精确锚定高潮卡点。
type KeyEvent struct {
	Sec        float64 `json:"sec"`
	Type       string  `json:"type"`
	Target     string  `json:"target,omitempty"`
	Role       string  `json:"role,omitempty"`
	Weight     float64 `json:"weight,omitempty"`
	Detail     string  `json:"detail,omitempty"`
	Desc       string  `json:"desc,omitempty"`
	TargetSlot *int    `json:"target_slot,omitempty"`
}

// Clip 是一段可直接进渲染器的高光片段。
//
// start_tick/end_tick 是与游戏内 demo_gototick 对齐的 replay tick；
// start_sec/end_sec 是游戏时间（秒，与 OpenDota objectives/kills_log 同一时钟），
// 两者由 Clock 精确互换，误差 0。
type Clip struct {
	ID        string      `json:"id"`
	Type      string      `json:"type"`
	Variant   string      `json:"variant,omitempty"`
	Label     string      `json:"label"`
	LabelCN   string      `json:"label_cn,omitempty"`
	Summary   string      `json:"summary,omitempty"`
	StartTick uint32      `json:"start_tick"`
	EndTick   uint32      `json:"end_tick"`
	StartSec  float64     `json:"start_sec"`
	EndSec    float64     `json:"end_sec"`
	Score     int         `json:"score"`
	KeyEvents []KeyEvent  `json:"key_events,omitempty"`
	Tags      []string    `json:"tags,omitempty"`
	Camera    *CameraPlan `json:"camera,omitempty"`
}

// CustomClipInput 表示用户自定义的高光片段时间段（游戏时间秒）。
type CustomClipInput struct {
	StartSec float64     `json:"start_sec"`
	EndSec   float64     `json:"end_sec"`
	Label    string      `json:"label,omitempty"`
	LabelCN  string      `json:"label_cn,omitempty"`
	Type     string      `json:"type,omitempty"`
	Tags     []string    `json:"tags,omitempty"`
	Camera   *CameraPlan `json:"camera,omitempty"`
	Summary  string      `json:"summary,omitempty"`
}

// Highlights 是单局分析结果（包含冻结的 v2 语义字段及过渡期下游字段；M2-B 完成 jobs/analyses 迁移后将移除过渡展示字段）。
type Highlights struct {
	SchemaVersion    int          `json:"schema_version,omitempty"`
	AnalyzerVersion  string       `json:"analyzer_version,omitempty"`
	MatchID          int64        `json:"match_id"`
	Steam32ID        int64        `json:"steam32_id"`
	PlayerSlot       int          `json:"player_slot"`
	HeroID           int          `json:"hero_id,omitempty"`
	HeroSlug         string       `json:"hero_slug,omitempty"`
	HeroName         string       `json:"hero_name"`
	HeroCN           string       `json:"hero_cn,omitempty"`
	GameMode         int          `json:"game_mode,omitempty"`
	LobbyType        int          `json:"lobby_type,omitempty"`
	GameStartTick    uint32       `json:"game_start_tick,omitempty"`
	Kills            int          `json:"kills,omitempty"`
	Deaths           int          `json:"deaths,omitempty"`
	Assists          int          `json:"assists,omitempty"`
	KDA              *KDAStats    `json:"kda,omitempty"`
	Win              *bool        `json:"win,omitempty"`
	MatchDurationSec float64      `json:"match_duration_sec,omitempty"`
	TickRate         int          `json:"tick_rate"`
	ReplayURL        string       `json:"replay_url"`
	RoleProfile      *RoleProfile `json:"role_profile,omitempty"`
	Clips            []Clip       `json:"clips"`
}

// Duration 返回全部片段的覆盖时长，供上游记录进度用。
func (h *Highlights) Duration() time.Duration {
	if len(h.Clips) == 0 {
		return 0
	}
	total := 0.0
	for _, c := range h.Clips {
		total += c.EndSec - c.StartSec
	}
	return time.Duration(total * float64(time.Second))
}

// JSON 序列化为 highlights.json 内容（缩进两空格，便于人肉比对）。
func (h *Highlights) JSON() ([]byte, error) {
	return json.MarshalIndent(h, "", "  ")
}

// CameraPlanV2 是严格符合 highlights.v2.schema.json 的镜头计划（reason 字段必出）。
type CameraPlanV2 struct {
	Mode   ViewMode    `json:"mode"`
	Reason string      `json:"reason"`
	Cues   []CameraCue `json:"cues,omitempty"`
}

// KeyEventV2 是严格符合 highlights.v2.schema.json 的关键事件（role/weight 必出）。
type KeyEventV2 struct {
	Sec        float64 `json:"sec"`
	Type       string  `json:"type"`
	Target     string  `json:"target,omitempty"`
	TargetSlot *int    `json:"target_slot,omitempty"`
	Role       string  `json:"role"`
	Weight     float64 `json:"weight"`
	Detail     string  `json:"detail,omitempty"`
	Desc       string  `json:"desc,omitempty"`
}

// ClipV2 是严格符合 highlights.v2.schema.json 的片段契约（不含 label_cn 等冗余展示字段）。
type ClipV2 struct {
	ID        string       `json:"id"`
	Type      string       `json:"type"`
	Variant   string       `json:"variant,omitempty"`
	Label     string       `json:"label"`
	Summary   string       `json:"summary,omitempty"`
	StartTick uint32       `json:"start_tick"`
	EndTick   uint32       `json:"end_tick"`
	StartSec  float64      `json:"start_sec"`
	EndSec    float64      `json:"end_sec"`
	Score     int          `json:"score"`
	Tags      []string     `json:"tags,omitempty"`
	KeyEvents []KeyEventV2 `json:"key_events,omitempty"`
	Camera    CameraPlanV2 `json:"camera"`
}

// HighlightsV2 是严格符合 docs/schemas/highlights.v2.schema.json 的不可变分析契约。
type HighlightsV2 struct {
	SchemaVersion   int         `json:"schema_version"`
	AnalyzerVersion string      `json:"analyzer_version"`
	MatchID         int64       `json:"match_id"`
	Steam32ID       int64       `json:"steam32_id"`
	PlayerSlot      int         `json:"player_slot"`
	HeroID          int         `json:"hero_id"`
	HeroSlug        string      `json:"hero_slug"`
	GameMode        int         `json:"game_mode"`
	LobbyType       int         `json:"lobby_type"`
	TickRate        int         `json:"tick_rate"`
	GameStartTick   uint32      `json:"game_start_tick"`
	DurationSec     float64     `json:"duration_sec"`
	KDA             *KDAStats   `json:"kda"`
	Win             *bool       `json:"win"`
	RoleProfile     RoleProfile `json:"role_profile"`
	Clips           []ClipV2    `json:"clips"`
}

// ToContractV2 将 Highlights 规范化投影为严格遵循 highlights.v2.schema.json 的不可变契约对象。
// 前置条件：调用方需传入完整的 Highlights（如 ParseFile 产物，满足 MatchID>=1、Steam32ID>=1 及有效 HeroSlug）。
func (h *Highlights) ToContractV2() HighlightsV2 {
	if h == nil {
		return HighlightsV2{
			SchemaVersion:   HighlightsSchemaVersion,
			AnalyzerVersion: AnalyzerVersion(),
			TickRate:        30,
			RoleProfile:     DefaultRoleProfile(),
			Clips:           []ClipV2{},
		}
	}
	ver := h.AnalyzerVersion
	if ver == "" {
		ver = AnalyzerVersion()
	}
	heroSlug := h.HeroSlug
	heroID := h.HeroID
	if heroSlug == "" && h.HeroName != "" {
		heroSlug = catalog.Default().NormalizeHeroSlug(h.HeroName)
	}
	if heroSlug == "" {
		heroSlug = "unknown"
	}
	if heroID == 0 && heroSlug != "" && heroSlug != "unknown" {
		if hero, ok := catalog.Default().HeroBySlug(heroSlug); ok {
			heroID = hero.ID
		}
	}
	tickRate := h.TickRate
	if tickRate <= 0 {
		tickRate = 30
	}
	dur := h.MatchDurationSec
	if dur < 0 {
		dur = 0
	}
	var kda *KDAStats
	if h.KDA != nil {
		k := *h.KDA
		kda = &k
	}
	rp := DefaultRoleProfile()
	if h.RoleProfile != nil {
		rp = *h.RoleProfile
	}

	clips := make([]ClipV2, 0, len(h.Clips))
	for i, c := range h.Clips {
		id := c.ID
		if id == "" {
			id = clipID(i + 1)
		}
		endTick := c.EndTick
		if endTick == 0 {
			endTick = c.StartTick + 1
		}
		startSec := c.StartSec
		if startSec < 0 {
			startSec = 0
		}
		endSec := c.EndSec
		if endSec < 0 {
			endSec = 0
		}
		cam := CameraPlanV2{
			Mode:   ViewModeHeroChase,
			Reason: "default",
		}
		if c.Camera != nil {
			if c.Camera.Mode != "" {
				cam.Mode = c.Camera.Mode
			}
			cam.Reason = c.Camera.Reason
			if len(c.Camera.Cues) > 0 {
				cam.Cues = make([]CameraCue, len(c.Camera.Cues))
				copy(cam.Cues, c.Camera.Cues)
			}
		}
		var kes []KeyEventV2
		if len(c.KeyEvents) > 0 {
			kes = make([]KeyEventV2, 0, len(c.KeyEvents))
			for _, ke := range c.KeyEvents {
				sec := ke.Sec
				if sec < 0 {
					sec = 0
				}
				role := ke.Role
				if role != KeyEventRoleSetup && role != KeyEventRoleClimax && role != KeyEventRoleAftermath {
					role = KeyEventRoleClimax
				}
				weight := effectiveKeyEventWeight(ke)
				if weight <= 0 {
					weight = 1.0
				}
				kes = append(kes, KeyEventV2{
					Sec:        sec,
					Type:       ke.Type,
					Target:     ke.Target,
					TargetSlot: ke.TargetSlot,
					Role:       role,
					Weight:     weight,
					Detail:     ke.Detail,
					Desc:       ke.Desc,
				})
			}
		}
		var tags []string
		if len(c.Tags) > 0 {
			tags = append([]string(nil), c.Tags...)
		}
		clipType := c.Type
		if clipType == "" {
			clipType = "custom"
		}
		clipLabel := c.Label
		if clipLabel == "" {
			clipLabel = "CUSTOM CLIP"
		}
		clips = append(clips, ClipV2{
			ID:        id,
			Type:      clipType,
			Variant:   c.Variant,
			Label:     clipLabel,
			Summary:   c.Summary,
			StartTick: c.StartTick,
			EndTick:   endTick,
			StartSec:  startSec,
			EndSec:    endSec,
			Score:     c.Score,
			Tags:      tags,
			KeyEvents: kes,
			Camera:    cam,
		})
	}

	return HighlightsV2{
		SchemaVersion:   HighlightsSchemaVersion,
		AnalyzerVersion: ver,
		MatchID:         h.MatchID,
		Steam32ID:       h.Steam32ID,
		PlayerSlot:      h.PlayerSlot,
		HeroID:          heroID,
		HeroSlug:        heroSlug,
		GameMode:        h.GameMode,
		LobbyType:       h.LobbyType,
		TickRate:        tickRate,
		GameStartTick:   h.GameStartTick,
		DurationSec:     dur,
		KDA:             kda,
		Win:             h.Win,
		RoleProfile:     rp,
		Clips:           clips,
	}
}

// JSON 序列化为严格符合 highlights.v2.schema.json 的 JSON 文本。
func (h HighlightsV2) JSON() ([]byte, error) {
	return json.MarshalIndent(h, "", "  ")
}

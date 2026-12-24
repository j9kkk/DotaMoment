package analyzer

import (
	"encoding/json"
	"time"
)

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

// SceneMeta 描述一类高光场景的静态元信息（唯一真相源）。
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

// Highlights 是 highlights.json 的完整契约（下游渲染卡 3 强依赖）。
type Highlights struct {
	MatchID          int64   `json:"match_id"`
	Steam32ID        int64   `json:"steam32_id"`
	PlayerSlot       int     `json:"player_slot"`
	HeroName         string  `json:"hero_name"`
	HeroCN           string  `json:"hero_cn,omitempty"`
	Kills            int     `json:"kills,omitempty"`
	Deaths           int     `json:"deaths,omitempty"`
	Assists          int     `json:"assists,omitempty"`
	Win              *bool   `json:"win,omitempty"`
	MatchDurationSec float64 `json:"match_duration_sec,omitempty"`
	TickRate         int     `json:"tick_rate"`
	ReplayURL        string  `json:"replay_url"`
	Clips            []Clip  `json:"clips"`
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

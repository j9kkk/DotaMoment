package analyzer

import (
	"encoding/json"
	"time"
)

// Clip 是一段可直接进渲染器的高光片段。
//
// start_tick/end_tick 是与游戏内 demo_gototick 对齐的 replay tick；
// start_sec/end_sec 是游戏时间（秒，与 OpenDota objectives/kills_log 同一时钟），
// 两者由 Clock 精确互换，误差 0。
type Clip struct {
	ID        string  `json:"id"`
	Type      string  `json:"type"`
	Label     string  `json:"label"`
	StartTick uint32  `json:"start_tick"`
	EndTick   uint32  `json:"end_tick"`
	StartSec  float64 `json:"start_sec"`
	EndSec    float64 `json:"end_sec"`
	Score     int     `json:"score"`
}

// Highlights 是 highlights.json 的完整契约（下游渲染卡 3 强依赖）。
type Highlights struct {
	MatchID    int64  `json:"match_id"`
	Steam32ID  int64  `json:"steam32_id"`
	PlayerSlot int    `json:"player_slot"`
	HeroName   string `json:"hero_name"`
	TickRate   int    `json:"tick_rate"`
	ReplayURL  string `json:"replay_url"`
	Clips      []Clip `json:"clips"`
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

package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/j9kkk/dotamoment/internal/analyzer"
	"github.com/j9kkk/dotamoment/internal/billing"
	"github.com/j9kkk/dotamoment/internal/replay"
)

const (
	defaultPreviewCacheTTLHours = 24
	defaultPreviewTimeoutSec    = 120
	maxPreviewBodyBytes         = 16 << 10 // 16 KiB
)

// ErrPreviewTimeout 表示预览解析等待槽位或执行超过 PreviewTimeout。
var ErrPreviewTimeout = errors.New("preview analyze timeout")

// PreviewCacheTTLFromEnv 从 PREVIEW_CACHE_TTL_HOURS 加载预览缓存有效期（默认 24 小时）。
func PreviewCacheTTLFromEnv() time.Duration {
	if raw := strings.TrimSpace(os.Getenv("PREVIEW_CACHE_TTL_HOURS")); raw != "" {
		if h, err := strconv.Atoi(raw); err == nil && h > 0 {
			return time.Duration(h) * time.Hour
		}
	}
	return defaultPreviewCacheTTLHours * time.Hour
}

// PreviewTimeoutFromEnv 从 PREVIEW_TIMEOUT_SEC 加载预览解析超时时间（默认 120 秒）。
func PreviewTimeoutFromEnv() time.Duration {
	if raw := strings.TrimSpace(os.Getenv("PREVIEW_TIMEOUT_SEC")); raw != "" {
		if sec, err := strconv.Atoi(raw); err == nil && sec > 0 {
			return time.Duration(sec) * time.Second
		}
	}
	return defaultPreviewTimeoutSec * time.Second
}

// PreviewClip 是 POST /api/matches/{match_id}/preview 返回的单条候选高光片段。
type PreviewClip struct {
	ID        string               `json:"id"`
	Type      string               `json:"type"`
	Label     string               `json:"label"`
	LabelCN   string               `json:"label_cn"`
	Summary   string               `json:"summary,omitempty"`
	StartTick uint32               `json:"start_tick"`
	EndTick   uint32               `json:"end_tick"`
	StartSec  float64              `json:"start_sec"`
	EndSec    float64              `json:"end_sec"`
	Score     int                  `json:"score"`
	KeyEvents []analyzer.KeyEvent  `json:"key_events,omitempty"`
	Tags      []string             `json:"tags,omitempty"`
	Camera    *analyzer.CameraPlan `json:"camera,omitempty"`
}

// PreviewResponse 是 POST /api/matches/{match_id}/preview 的冻结响应结构。
type PreviewResponse struct {
	MatchID          int64         `json:"match_id"`
	Steam32ID        int64         `json:"steam32_id"`
	HeroName         string        `json:"hero_name"`
	HeroCN           string        `json:"hero_cn"`
	Kills            int           `json:"kills"`
	Deaths           int           `json:"deaths"`
	Assists          int           `json:"assists"`
	Win              bool          `json:"win"`
	MatchDurationSec float64       `json:"match_duration_sec"`
	HasMasterTape    bool          `json:"has_master_tape"`
	Cached           bool          `json:"cached"`
	Clips            []PreviewClip `json:"clips"`
}

type previewCall struct {
	done chan struct{}
	h    *analyzer.Highlights
	err  error
}

type previewMatchReq struct {
	Steam32ID int64 `json:"steam32_id"`
	Force     bool  `json:"force"`
}

func (s *Server) previewCacheTTL() time.Duration {
	if s.PreviewCacheTTL > 0 {
		return s.PreviewCacheTTL
	}
	return defaultPreviewCacheTTLHours * time.Hour
}

func (s *Server) previewTimeout() time.Duration {
	if s.PreviewTimeout > 0 {
		return s.PreviewTimeout
	}
	return defaultPreviewTimeoutSec * time.Second
}

func (s *Server) handleMatchPreview(w http.ResponseWriter, r *http.Request) {
	rawMatchID := strings.TrimSpace(r.PathValue("match_id"))
	matchID, err := strconv.ParseInt(rawMatchID, 10, 64)
	if err != nil || matchID <= 0 {
		writeErr(w, http.StatusBadRequest, "match_id 必须为有效的正整数")
		return
	}

	var req previewMatchReq
	if err := json.NewDecoder(io.LimitReader(r.Body, maxPreviewBodyBytes)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	if req.Steam32ID <= 0 || req.Steam32ID > math.MaxUint32 {
		writeErr(w, http.StatusBadRequest, "steam32_id 必须为有效的正整数（Dota 2 好友代码）")
		return
	}

	if !req.Force {
		prev, gerr := s.Store.GetValidPreview(matchID, req.Steam32ID, time.Now())
		if gerr != nil {
			s.logger().Warn("lookup match preview cache failed", "match_id", matchID, "steam32_id", req.Steam32ID, "error", gerr)
		} else if prev != nil && prev.Highlights != nil {
			writeJSON(w, http.StatusOK, s.buildPreviewResponse(matchID, req.Steam32ID, prev.Highlights, true))
			return
		}
	}

	key := [2]int64{matchID, req.Steam32ID}
	s.previewMu.Lock()
	if s.previewFlights == nil {
		s.previewFlights = make(map[[2]int64]*previewCall)
	}
	call, ok := s.previewFlights[key]
	if !ok {
		call = &previewCall{done: make(chan struct{})}
		s.previewFlights[key] = call
		go func() {
			defer func() {
				s.previewMu.Lock()
				if s.previewFlights[key] == call {
					delete(s.previewFlights, key)
				}
				s.previewMu.Unlock()
				close(call.done)
			}()
			call.h, call.err = s.runPreviewAnalyze(matchID, req.Steam32ID)
		}()
	}
	s.previewMu.Unlock()

	timer := time.NewTimer(s.previewTimeout())
	defer timer.Stop()

	select {
	case <-call.done:
		if call.err != nil {
			switch {
			case errors.Is(call.err, ErrPreviewTimeout):
				writeErr(w, http.StatusGatewayTimeout, "预览解析超时，请稍后重试")
			case errors.Is(call.err, replay.ErrRateLimited):
				writeErr(w, http.StatusTooManyRequests, call.err.Error())
			default:
				writeErr(w, http.StatusBadGateway, "预览解析回放失败: "+call.err.Error())
			}
			return
		}
		writeJSON(w, http.StatusOK, s.buildPreviewResponse(matchID, req.Steam32ID, call.h, false))
	case <-timer.C:
		writeErr(w, http.StatusGatewayTimeout, "预览解析超时，请稍后重试")
		return
	case <-r.Context().Done():
		return
	}
}

func (s *Server) runPreviewAnalyze(matchID, steam32ID int64) (*analyzer.Highlights, error) {
	slotCtx, slotCancel := context.WithTimeout(context.Background(), s.previewTimeout())
	defer slotCancel()

	select {
	case s.analyzeSlots <- struct{}{}:
		defer func() { <-s.analyzeSlots }()
	case <-slotCtx.Done():
		return nil, ErrPreviewTimeout
	}

	replayURL, demPath, _, err := replay.FetchReplay(s.OpenDota, matchID, s.Store.ReplayDir())
	if err != nil {
		return nil, err
	}

	parseFn := s.parseFile
	if parseFn == nil {
		parseFn = analyzer.ParseFile
	}
	h, err := parseFn(demPath, analyzer.Options{
		MatchID:   matchID,
		Steam32ID: steam32ID,
		ReplayURL: replayURL,
	})
	if err != nil {
		return nil, err
	}
	if h == nil {
		return nil, errors.New("解析结果为空")
	}

	now := time.Now()
	if err := s.Store.UpsertPreview(matchID, steam32ID, h, demPath, now, now.Add(s.previewCacheTTL())); err != nil {
		s.logger().Warn("save match preview cache failed", "match_id", matchID, "steam32_id", steam32ID, "error", err)
	}
	return h, nil
}

func (s *Server) buildPreviewResponse(matchID, steam32ID int64, h *analyzer.Highlights, cached bool) PreviewResponse {
	clips := make([]PreviewClip, 0, len(h.Clips))
	for _, c := range h.Clips {
		labelCN := previewClipLabelCN(c)
		clips = append(clips, PreviewClip{
			ID:        c.ID,
			Type:      c.Type,
			Label:     c.Label,
			LabelCN:   labelCN,
			Summary:   c.Summary,
			StartTick: c.StartTick,
			EndTick:   c.EndTick,
			StartSec:  c.StartSec,
			EndSec:    c.EndSec,
			Score:     c.Score,
			KeyEvents: c.KeyEvents,
			Tags:      c.Tags,
			Camera:    c.Camera,
		})
	}
	return PreviewResponse{
		MatchID:          matchID,
		Steam32ID:        steam32ID,
		HeroName:         h.HeroName,
		HeroCN:           h.HeroCN,
		Kills:            h.Kills,
		Deaths:           h.Deaths,
		Assists:          h.Assists,
		Win:              h.Win != nil && *h.Win,
		MatchDurationSec: h.MatchDurationSec,
		HasMasterTape:    s.Store.HasMasterTape(matchID, steam32ID),
		Cached:           cached,
		Clips:            clips,
	}
}

func previewClipLabelCN(c analyzer.Clip) string {
	if t := strings.TrimSpace(c.Type); t != "" {
		cn := analyzer.ClipLabelCN(t)
		if cn != t {
			return cn
		}
	}
	if l := strings.TrimSpace(c.Label); l != "" {
		return analyzer.ClipLabelCN(l)
	}
	return analyzer.ClipLabelCN(c.Type)
}

// resolveEffectiveClipSource 服务端防伪造校验：
// 仅当 clip_source == "preview"、存在自定义片段、命中有效 match_previews 缓存，
// 且全部所选片段的时间边界均在合理范围内时返回 "preview"；否则降级为 "custom"（或原非预览值）。
func (s *Server) resolveEffectiveClipSource(matchID, steam32ID int64, opts *RenderOptions) string {
	if opts == nil || len(opts.CustomClips) == 0 {
		return ""
	}
	cs := strings.TrimSpace(opts.ClipSource)
	if cs != billing.ClipSourcePreview {
		return cs
	}
	if s.Store == nil || matchID <= 0 || steam32ID <= 0 {
		return billing.ClipSourceCustom
	}
	prev, err := s.Store.GetValidPreview(matchID, steam32ID, time.Now())
	if err != nil || prev == nil || prev.Highlights == nil {
		return billing.ClipSourceCustom
	}
	maxDur := prev.Highlights.MatchDurationSec
	for _, c := range opts.CustomClips {
		if c.StartSec < 0 || c.StartSec >= c.EndSec {
			return billing.ClipSourceCustom
		}
		if maxDur > 0 && c.EndSec > maxDur+30.0 {
			return billing.ClipSourceCustom
		}
	}
	return billing.ClipSourcePreview
}

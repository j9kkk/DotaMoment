package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/j9kkk/dotamoment/internal/analyzer"
	"github.com/j9kkk/dotamoment/internal/billing"
	"github.com/j9kkk/dotamoment/internal/replay"
	"github.com/j9kkk/dotamoment/internal/templatespec"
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
	Source               string                        `json:"source,omitempty"`
	AnalysisID           string                        `json:"analysis_id,omitempty"`
	AnalyzerVersion      string                        `json:"analyzer_version,omitempty"`
	RoleProfile          *analyzer.RoleProfile         `json:"role_profile,omitempty"`
	RecommendedTemplates []templatespec.Recommendation `json:"recommended_templates,omitempty"`
	Clips                []PreviewClip                 `json:"clips"`
}

// PreviewStatusResponse 是 GET /api/matches/{match_id}/preview/status 的实时解析进度响应。
type PreviewStatusResponse struct {
	MatchID              int64  `json:"match_id"`
	Steam32ID            int64  `json:"steam32_id"`
	State                string `json:"state"` // "cached" | "running" | "idle"
	Stage                string `json:"stage"`
	Progress             int    `json:"progress"`
	Detail               string `json:"detail,omitempty"`
	AnalyzeQueuePosition int    `json:"analyze_queue_position,omitempty"`
	ElapsedSec           int    `json:"elapsed_sec"`
}

type previewCall struct {
	done            chan struct{}
	h               *analyzer.Highlights
	analysisID      string
	analyzerVersion string
	err             error
	mu              sync.Mutex
	stage           string
	progress        int
	detail          string
	startedAt       time.Time
}

func (c *previewCall) setProgress(stage string, progress int, detail string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.stage = stage
	c.progress = clampPct(progress)
	if detail != "" {
		c.detail = detail
	}
	c.mu.Unlock()
}

func (c *previewCall) snapshot(now time.Time) (stage string, progress int, detail string, elapsedSec int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	elapsed := int(now.Sub(c.startedAt).Seconds())
	if elapsed < 0 {
		elapsed = 0
	}
	return c.stage, c.progress, c.detail, elapsed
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
		// 1. 快照锁定（D-05）：若存在带快照的活跃母带，优先返回母带快照并幂等 upsert 进 analyses + match_previews(source='master')，
		// 彻底隔离引擎升级导致的母带签名雪崩。
		if mh, mAnalysisID, mVer, ok := s.MasterTapes().FindReusableSnapshot(matchID, req.Steam32ID); ok && mh != nil {
			now := time.Now()
			if mAnalysisID == "" {
				if an, aerr := s.Store.EnsureAnalysisForSnapshot(matchID, req.Steam32ID, mh, AnalysisSourceMaster, mVer, s.Store.DemPath(matchID), now); aerr == nil && an != nil {
					mAnalysisID = an.ID
					if mVer == "" {
						mVer = an.AnalyzerVersion
					}
					_ = s.Store.BackfillMasterTapeAnalysisID(matchID, req.Steam32ID, an.ClipsSignature, an.ID)
				}
			}
			_ = s.Store.UpsertPreviewWithMeta(matchID, req.Steam32ID, mh, s.Store.DemPath(matchID), AnalysisSourceMaster, mVer, mAnalysisID, now, now.Add(s.previewCacheTTL()))
			resp := s.buildPreviewResponse(matchID, req.Steam32ID, mh, true)
			resp.Source = AnalysisSourceMaster
			resp.AnalysisID = mAnalysisID
			resp.AnalyzerVersion = mVer
			writeJSON(w, http.StatusOK, resp)
			return
		}

		// 2. 回退到有效预览缓存。
		prev, gerr := s.Store.GetValidPreview(matchID, req.Steam32ID, time.Now())
		if gerr != nil {
			s.logger().Warn("lookup match preview cache failed", "match_id", matchID, "steam32_id", req.Steam32ID, "error", gerr)
		} else if prev != nil && prev.Highlights != nil {
			resp := s.buildPreviewResponse(matchID, req.Steam32ID, prev.Highlights, true)
			resp.Source = prev.Source
			resp.AnalysisID = prev.AnalysisID
			resp.AnalyzerVersion = prev.AnalyzerVersion
			writeJSON(w, http.StatusOK, resp)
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
		call = &previewCall{
			done:      make(chan struct{}),
			stage:     "fetching_replay",
			progress:  3,
			detail:    "准备拉取本局回放",
			startedAt: time.Now(),
		}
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
			call.h, call.err = s.runPreviewAnalyze(matchID, req.Steam32ID, call)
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
		resp := s.buildPreviewResponse(matchID, req.Steam32ID, call.h, false)
		resp.AnalysisID = call.analysisID
		if call.analyzerVersion != "" {
			resp.AnalyzerVersion = call.analyzerVersion
		}
		writeJSON(w, http.StatusOK, resp)
	case <-timer.C:
		writeErr(w, http.StatusGatewayTimeout, "预览解析超时，请稍后重试")
		return
	case <-r.Context().Done():
		return
	}
}

func (s *Server) handleMatchPreviewStatus(w http.ResponseWriter, r *http.Request) {
	rawMatchID := strings.TrimSpace(r.PathValue("match_id"))
	matchID, err := strconv.ParseInt(rawMatchID, 10, 64)
	if err != nil || matchID <= 0 {
		writeErr(w, http.StatusBadRequest, "match_id 必须为有效的正整数")
		return
	}
	rawSteam := strings.TrimSpace(r.URL.Query().Get("steam32_id"))
	steam32ID, err := strconv.ParseInt(rawSteam, 10, 64)
	if err != nil || steam32ID <= 0 || steam32ID > math.MaxUint32 {
		writeErr(w, http.StatusBadRequest, "steam32_id 必须为有效的正整数")
		return
	}

	key := [2]int64{matchID, steam32ID}
	s.previewMu.Lock()
	call := s.previewFlights[key]
	s.previewMu.Unlock()

	if call != nil {
		stage, prog, detail, elapsed := call.snapshot(time.Now())
		qPos := 0
		if stage == "analyze_queued" && s.Store != nil {
			if active, aerr := s.Store.ListActiveQueueSnapshots(); aerr == nil {
				for _, a := range active {
					if a.Status == StatusAnalyzing {
						qPos++
					}
				}
			}
			if qPos == 0 {
				qPos = 1
			}
		}
		writeJSON(w, http.StatusOK, PreviewStatusResponse{
			MatchID:              matchID,
			Steam32ID:            steam32ID,
			State:                "running",
			Stage:                stage,
			Progress:             prog,
			Detail:               detail,
			AnalyzeQueuePosition: qPos,
			ElapsedSec:           elapsed,
		})
		return
	}

	if s.Store != nil && s.Store.HasValidPreview(matchID, steam32ID) {
		writeJSON(w, http.StatusOK, PreviewStatusResponse{
			MatchID:   matchID,
			Steam32ID: steam32ID,
			State:     "cached",
			Stage:     "highlights_ready",
			Progress:  100,
			Detail:    "高光预览已缓存就绪",
		})
		return
	}

	writeJSON(w, http.StatusOK, PreviewStatusResponse{
		MatchID:   matchID,
		Steam32ID: steam32ID,
		State:     "idle",
		Stage:     "",
		Progress:  0,
	})
}

func (s *Server) runPreviewAnalyze(matchID, steam32ID int64, call *previewCall) (*analyzer.Highlights, error) {
	// 1. 回放下载与解压走独立 downloadSlots + 同局去重，不阻塞内存密集型的 analyzeSlots。
	replayURL, demPath, _, err := s.fetchReplayDedup(matchID, func(stage string, subPct int, detail string) {
		call.setProgress(stage, mapFetchProgressToAnalyzePct(stage, subPct), detail)
	})
	if err != nil {
		return nil, err
	}

	// 2. 仅回放解析占用 analyzeSlots。
	if len(s.analyzeSlots) >= cap(s.analyzeSlots) {
		call.setProgress("analyze_queued", 43, "回放已就绪，排队等待解析战斗日志")
	}
	slotCtx, slotCancel := context.WithTimeout(context.Background(), s.previewTimeout())
	defer slotCancel()

	select {
	case s.analyzeSlots <- struct{}{}:
		defer func() { <-s.analyzeSlots }()
	case <-slotCtx.Done():
		return nil, ErrPreviewTimeout
	}

	call.setProgress(analyzer.StageParsing, 45, "正在解析整场战斗日志")
	parseFn := s.parseFile
	if parseFn == nil {
		parseFn = analyzer.ParseFile
	}
	h, err := parseFn(demPath, analyzer.Options{
		MatchID:   matchID,
		Steam32ID: steam32ID,
		ReplayURL: replayURL,
		Progress: func(stage string, pct int) {
			detail := ""
			switch stage {
			case analyzer.StageOpening:
				detail = "正在打开回放文件"
			case analyzer.StageParsing:
				detail = fmt.Sprintf("正在逐帧解析战斗日志（%d%%）", pct)
			case analyzer.StageDetecting:
				detail = "正在筛选高光时刻并生成镜头计划"
			}
			call.setProgress(stage, 45+pct*50/100, detail)
		},
	})
	if err != nil {
		return nil, err
	}
	if h == nil {
		return nil, errors.New("解析结果为空")
	}
	analyzer.NormalizeHighlightsCameras(h)

	call.setProgress("highlights_ready", 100, "高光识别完成")
	now := time.Now()
	ver := strings.TrimSpace(h.AnalyzerVersion)
	if ver == "" {
		ver = analyzer.AnalyzerVersion()
		h.AnalyzerVersion = ver
	}
	var analysisID string
	if an, aerr := s.Store.EnsureAnalysisForSnapshot(matchID, steam32ID, h, AnalysisSourcePreview, ver, demPath, now); aerr != nil {
		s.logger().Warn("save preview analysis failed", "match_id", matchID, "steam32_id", steam32ID, "error", aerr)
	} else if an != nil {
		analysisID = an.ID
	}
	if call != nil {
		call.analysisID = analysisID
		call.analyzerVersion = ver
	}
	if err := s.Store.UpsertPreviewWithMeta(matchID, steam32ID, h, demPath, AnalysisSourcePreview, ver, analysisID, now, now.Add(s.previewCacheTTL())); err != nil {
		s.logger().Warn("save match preview cache failed", "match_id", matchID, "steam32_id", steam32ID, "error", err)
	}
	return h, nil
}

func (s *Server) buildPreviewResponse(matchID, steam32ID int64, h *analyzer.Highlights, cached bool) PreviewResponse {
	clips := make([]PreviewClip, 0, len(h.Clips))
	sceneCounts := make(map[string]int, len(h.Clips))
	for _, c := range h.Clips {
		if t := strings.TrimSpace(c.Type); t != "" {
			sceneCounts[t]++
		}
		labelCN := previewClipLabelCN(c)
		cam := analyzer.NormalizeCameraPlan(c.Camera)
		summary := c.Summary
		if cam == nil || cam.Mode != analyzer.ViewModePlayerView {
			summary = stripPlayerViewSummaryTag(summary)
		}
		clips = append(clips, PreviewClip{
			ID:        c.ID,
			Type:      c.Type,
			Label:     c.Label,
			LabelCN:   labelCN,
			Summary:   summary,
			StartTick: c.StartTick,
			EndTick:   c.EndTick,
			StartSec:  c.StartSec,
			EndSec:    c.EndSec,
			Score:     c.Score,
			KeyEvents: c.KeyEvents,
			Tags:      c.Tags,
			Camera:    cam,
		})
	}
	var recommended []templatespec.Recommendation
	if snap, err := s.templateSnapshot(); err == nil && snap != nil {
		roleArc := ""
		if h.RoleProfile != nil {
			roleArc = string(h.RoleProfile.Arc)
		}
		recommended = templatespec.RecommendTemplates(snap.ListVisible(), sceneCounts, roleArc)
	}
	return PreviewResponse{
		MatchID:              matchID,
		Steam32ID:            steam32ID,
		HeroName:             h.HeroName,
		HeroCN:               h.HeroCN,
		Kills:                h.Kills,
		Deaths:               h.Deaths,
		Assists:              h.Assists,
		Win:                  h.Win != nil && *h.Win,
		MatchDurationSec:     h.MatchDurationSec,
		HasMasterTape:        s.HasMasterTape(matchID, steam32ID),
		Cached:               cached,
		Source:               AnalysisSourcePreview,
		AnalyzerVersion:      h.AnalyzerVersion,
		RoleProfile:          h.RoleProfile,
		RecommendedTemplates: recommended,
		Clips:                clips,
	}
}

func previewClipLabelCN(c analyzer.Clip) string {
	if cn := strings.TrimSpace(c.LabelCN); cn != "" {
		return cn
	}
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
// 委托给 billing.ResolveEffectiveClipSource 共享内核，确保与 /api/billing/estimate 100% 一致。
func (s *Server) resolveEffectiveClipSource(matchID, steam32ID int64, opts *RenderOptions) string {
	if opts == nil || len(opts.CustomClips) == 0 {
		return ""
	}
	ranges := make([]billing.ClipTimeRange, len(opts.CustomClips))
	for i, c := range opts.CustomClips {
		ranges[i] = billing.ClipTimeRange{
			StartSec: c.StartSec,
			EndSec:   c.EndSec,
		}
	}
	lookup := func(int64, int64) (billing.MatchPreviewMeta, bool) {
		return billing.MatchPreviewMeta{}, false
	}
	if s.Store != nil {
		lookup = s.Store.LookupPreviewMeta
	}
	return billing.ResolveEffectiveClipSource(matchID, steam32ID, opts.ClipSource, ranges, lookup, nil)
}

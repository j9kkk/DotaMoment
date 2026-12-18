package jobs

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/j9kkk/dotamoment/internal/analyzer"
	"github.com/j9kkk/dotamoment/internal/replay"
)

// maxVideoUpload 限制成片上传大小（256 MiB），避免单请求把磁盘打满。
const maxVideoUpload = 256 << 20

// Server 是 Control Plane 的 HTTP 服务。
type Server struct {
	Store    *Store
	OpenDota *replay.Client
	// Web 返回单页 HTML（由 cmd/server 注入 embed 内容）。
	Web func() []byte
	// TemplatesDir 是声明式模板清单目录，每次请求实时扫描。
	TemplatesDir string
	// analyzeSlots 限制同时进行的回放解析数（每个解析约占数百 MB 内存）。
	analyzeSlots chan struct{}
	// finishMu 串行化「状态复核 → 成片 rename → Finish」临界区：
	// 并发/迟到的 result 上报既不能覆盖已完成任务的成片，也不能在收尾失败时删掉它。
	finishMu sync.Mutex
	// createMu 串行化「去重查询 → 建库」临界区，避免并发提交穿透去重检查建出重复任务。
	createMu sync.Mutex
	// parseFile 覆盖回放解析入口（单测注入用；为空时默认 analyzer.ParseFile）。
	parseFile func(path string, opts analyzer.Options) (*analyzer.Highlights, error)
}

// NewServer 构造 HTTP 服务。
func NewServer(store *Store, web func() []byte) *Server {
	return &Server{
		Store:        store,
		OpenDota:     replay.NewClient(),
		Web:          web,
		TemplatesDir: TemplatesDirFromEnv(),
		analyzeSlots: make(chan struct{}, 1),
	}
}

// Handler 返回带路由的 http.Handler。
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", s.handleIndex)
	mux.HandleFunc("GET /share/{id}", s.handleShare)
	mux.HandleFunc("GET /api/templates", s.handleListTemplates)
	mux.HandleFunc("GET /api/templates/{id}/sample", s.handleTemplateSample)
	mux.HandleFunc("GET /api/templates/{id}/poster", s.handleTemplatePoster)
	mux.HandleFunc("GET /api/players/{steam32_id}/recent-matches", s.handleRecentMatches)
	mux.HandleFunc("POST /api/players/{steam32_id}/refresh", s.handleRefreshPlayer)
	mux.HandleFunc("POST /api/jobs", s.handleCreateJob)
	mux.HandleFunc("GET /api/jobs", s.handleListJobs)
	mux.HandleFunc("GET /api/jobs/{id}", s.handleGetJob)
	mux.HandleFunc("DELETE /api/jobs/{id}", s.handleDeleteJob)
	mux.HandleFunc("GET /api/jobs/{id}/video", s.handleVideo)
	mux.HandleFunc("POST /api/worker/claim", s.handleClaim)
	mux.HandleFunc("GET /api/worker/jobs/{id}/replay", s.handleWorkerReplay)
	mux.HandleFunc("POST /api/worker/jobs/{id}/heartbeat", s.handleHeartbeat)
	mux.HandleFunc("POST /api/worker/jobs/{id}/result", s.handleResult)
	return logRequests(mux)
}

func logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(s.Web())
}

func (s *Server) handleShare(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(s.Web())
}

func (s *Server) handleRecentMatches(w http.ResponseWriter, r *http.Request) {
	rawID := strings.TrimSpace(r.PathValue("steam32_id"))
	steam32ID, err := strconv.ParseInt(rawID, 10, 64)
	if err != nil || steam32ID <= 0 || steam32ID > math.MaxUint32 {
		writeErr(w, http.StatusBadRequest, "steam32_id 必须为有效的正整数（Dota 2 好友代码）")
		return
	}
	matches, err := s.OpenDota.RecentMatchesContext(r.Context(), steam32ID)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "查询 OpenDota 近期战绩失败: "+err.Error())
		return
	}
	// 当对局为空时顺带探测玩家公开档案，帮助前端明确提示“未开启公开比赛数据 / 需刷新同步”。
	if len(matches) == 0 {
		if prof, pErr := s.OpenDota.PlayerProfileContext(r.Context(), steam32ID); pErr == nil && prof != nil {
			if name := strings.TrimSpace(prof.PersonaName); name != "" {
				w.Header().Set("X-Player-Name", url.QueryEscape(name))
			}
			if prof.HistoryUnavailable {
				w.Header().Set("X-Player-History-Unavailable", "true")
			}
		}
	}
	writeJSON(w, http.StatusOK, matches)
}

func (s *Server) handleRefreshPlayer(w http.ResponseWriter, r *http.Request) {
	rawID := strings.TrimSpace(r.PathValue("steam32_id"))
	steam32ID, err := strconv.ParseInt(rawID, 10, 64)
	if err != nil || steam32ID <= 0 || steam32ID > math.MaxUint32 {
		writeErr(w, http.StatusBadRequest, "steam32_id 必须为有效的正整数（Dota 2 好友代码）")
		return
	}
	if err := s.OpenDota.RefreshPlayerContext(r.Context(), steam32ID); err != nil {
		writeErr(w, http.StatusBadGateway, "触发 OpenDota 战绩同步失败: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "steam32_id": steam32ID})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func (s *Server) handleListTemplates(w http.ResponseWriter, r *http.Request) {
	templates, defaultID, _ := s.templates()
	writeJSON(w, http.StatusOK, map[string]any{
		"default_template_id": defaultID,
		"templates":           templates,
	})
}

func (s *Server) handleTemplateSample(w http.ResponseWriter, r *http.Request) {
	s.serveTemplateSampleAsset(w, r, ".mp4", "video/mp4")
}

func (s *Server) handleTemplatePoster(w http.ResponseWriter, r *http.Request) {
	s.serveTemplateSampleAsset(w, r, ".jpg", "image/jpeg")
}

func (s *Server) serveTemplateSampleAsset(w http.ResponseWriter, r *http.Request, ext, contentType string) {
	id := strings.TrimSpace(r.PathValue("id"))
	if !templateIDRe.MatchString(id) {
		writeErr(w, http.StatusBadRequest, "非法的模板 ID")
		return
	}
	path := filepath.Join(s.Store.DataDir(), "samples", id+ext)
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() == 0 {
		writeErr(w, http.StatusNotFound, "该模板暂无样片")
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "public, max-age=300")
	http.ServeFile(w, r, path)
}

type createJobReq struct {
	MatchID     int64           `json:"match_id"`
	Steam32ID   int64           `json:"steam32_id"`
	TemplateID  string          `json:"template_id"`
	Force       bool            `json:"force"`
	Quality     string          `json:"quality"`
	BGM         string          `json:"bgm"`
	Watermark   *bool           `json:"watermark"`
	CustomTag   string          `json:"custom_tag"`
	CustomClips []CustomClipReq `json:"custom_clips"`
}

func (s *Server) handleCreateJob(w http.ResponseWriter, r *http.Request) {
	var req createJobReq
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	if req.MatchID <= 0 || req.Steam32ID <= 0 {
		writeErr(w, http.StatusBadRequest, "match_id 与 steam32_id 都必须为正整数")
		return
	}

	opts := (&RenderOptions{
		Quality:     req.Quality,
		BGM:         req.BGM,
		Watermark:   req.Watermark,
		CustomTag:   req.CustomTag,
		CustomClips: req.CustomClips,
	}).Normalize()
	if err := opts.Validate(); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}

	templates, defaultID, loaded := s.templates()
	templateID := strings.TrimSpace(req.TemplateID)
	if templateID == "" {
		templateID = defaultID
	}
	if loaded && !hasTemplate(templates, templateID) {
		writeErr(w, http.StatusBadRequest, "不存在的模板: "+templateID)
		return
	}

	if !req.Force {
		s.createMu.Lock()
		existing, err := s.Store.FindReusableWithOptions(req.MatchID, req.Steam32ID, templateID, opts)
		if err != nil {
			s.createMu.Unlock()
			writeErr(w, http.StatusInternalServerError, "查询已有任务失败: "+err.Error())
			return
		}
		if existing != nil {
			s.createMu.Unlock()
			writeJSON(w, http.StatusOK, map[string]any{
				"job_id":         existing.ID,
				"status":         existing.Status,
				"template_id":    existing.TemplateID,
				"render_options": existing.RenderOptions,
				"reused":         true,
			})
			return
		}
		// 持有 createMu 完成建库：并发提交同一场比赛时只有一个能建出任务，其余命中复用。
		job, code, msg := s.createJob(req.MatchID, req.Steam32ID, templateID, opts)
		s.createMu.Unlock()
		if code != 0 {
			writeErr(w, code, msg)
			return
		}
		go s.analyze(job.ID, job.MatchID, job.Steam32ID, job.RenderOptions)
		writeJSON(w, http.StatusOK, map[string]any{
			"job_id":         job.ID,
			"status":         job.Status,
			"template_id":    job.TemplateID,
			"render_options": job.RenderOptions,
		})
		return
	}

	job, code, msg := s.createJob(req.MatchID, req.Steam32ID, templateID, opts)
	if code != 0 {
		writeErr(w, code, msg)
		return
	}
	go s.analyze(job.ID, job.MatchID, job.Steam32ID, job.RenderOptions)
	writeJSON(w, http.StatusOK, map[string]any{
		"job_id":         job.ID,
		"status":         job.Status,
		"template_id":    job.TemplateID,
		"render_options": job.RenderOptions,
	})
}

func (s *Server) createJob(matchID, steam32ID int64, templateID string, opts *RenderOptions) (*Job, int, string) {
	id, err := newJobID()
	if err != nil {
		return nil, http.StatusInternalServerError, "生成任务 ID 失败"
	}
	job, err := s.Store.CreateWithOptions(id, matchID, steam32ID, templateID, 0, opts)
	if err != nil {
		return nil, http.StatusInternalServerError, "创建任务失败: " + err.Error()
	}
	return job, 0, ""
}

func (s *Server) handleListJobs(w http.ResponseWriter, r *http.Request) {
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			limit = n
		}
	}
	list, err := s.Store.List(limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "读取任务列表失败: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleGetJob(w http.ResponseWriter, r *http.Request) {
	job, err := s.Store.Get(r.PathValue("id"))
	if err == ErrNotFound {
		writeErr(w, http.StatusNotFound, "任务不存在")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "读取任务失败: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, job)
}

func (s *Server) handleDeleteJob(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.Store.Delete(id); err != nil {
		switch {
		case errors.Is(err, ErrNotFound):
			writeErr(w, http.StatusNotFound, "任务不存在")
		case errors.Is(err, ErrJobActive):
			writeErr(w, http.StatusConflict, "任务正在分析或渲染中，暂不能删除")
		default:
			writeErr(w, http.StatusInternalServerError, "删除任务失败: "+err.Error())
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "job_id": id})
}

func (s *Server) handleVideo(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	job, err := s.Store.Get(id)
	if err == ErrNotFound {
		writeErr(w, http.StatusNotFound, "任务不存在")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "读取任务失败: "+err.Error())
		return
	}
	if job.Status != StatusDone {
		writeErr(w, http.StatusNotFound, "成片尚未生成")
		return
	}
	path := s.Store.VideoPath(id)
	if _, err := os.Stat(path); err != nil {
		writeErr(w, http.StatusNotFound, "成片文件不存在")
		return
	}
	// ServeFile 支持 Range，浏览器 <video> 可拖动播放。
	w.Header().Set("Content-Type", "video/mp4")
	http.ServeFile(w, r, path)
}

func (s *Server) handleClaim(w http.ResponseWriter, r *http.Request) {
	job, err := s.Store.ClaimNext()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "领取任务失败: "+err.Error())
		return
	}
	if job == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"job_id":              job.ID,
		"match_id":            job.MatchID,
		"steam32_id":          job.Steam32ID,
		"template_id":         job.TemplateID,
		"highlights":          job.Highlights,
		"replay_download_url": fmt.Sprintf("/api/worker/jobs/%s/replay", job.ID),
		"replay_local_path":   s.Store.DemPath(job.MatchID),
		"render_options":      job.WorkerRenderOptions(),
	})
}

func (s *Server) handleWorkerReplay(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	job, err := s.Store.Get(id)
	if err == ErrNotFound {
		writeErr(w, http.StatusNotFound, "任务不存在")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "读取任务失败: "+err.Error())
		return
	}
	path := s.Store.DemPath(job.MatchID)
	f, err := os.Open(path)
	if err != nil {
		writeErr(w, http.StatusNotFound, "回放文件不存在")
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "读取回放文件失败")
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%d.dem"`, job.MatchID))
	http.ServeContent(w, r, fmt.Sprintf("%d.dem", job.MatchID), st.ModTime(), f)
}

func (s *Server) handleHeartbeat(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Stage    string `json:"stage"`
		Progress int    `json:"progress"`
		Message  string `json:"message"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	id := r.PathValue("id")
	if err := s.Store.UpdateWorker(id, req.Stage, req.Progress); err != nil {
		switch {
		case errors.Is(err, ErrNotFound):
			writeErr(w, http.StatusNotFound, "任务不存在")
		case errors.Is(err, ErrNotRendering):
			writeErr(w, http.StatusConflict, "任务已结束（done/failed），不再接受心跳")
		default:
			writeErr(w, http.StatusInternalServerError, "更新进度失败: "+err.Error())
		}
		return
	}
	if req.Message != "" {
		log.Printf("worker[%s] %s %d%%: %s", id, req.Stage, req.Progress, req.Message)
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// formFieldSlack 是 multipart 里普通字段（status/reason）预留的字节数。
const formFieldSlack = 64 << 10

// maxFormField 单个普通表单字段的长度上限。
const maxFormField = 4 << 10

// readField 读取一个普通表单字段（超长截断后 TrimSpace）。
func readField(r io.Reader) string {
	b, _ := io.ReadAll(io.LimitReader(r, maxFormField))
	return strings.TrimSpace(string(b))
}

// writeUpload 把上传流写到 out，返回实际字节数（最多读到 maxVideoUpload+1）。
func writeUpload(r io.Reader, out *os.File) (int64, error) {
	n, err := io.Copy(out, io.LimitReader(r, maxVideoUpload+1))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return n, err
}

// writeFinishErr 把状态机错误映射成 HTTP 状态码。
func writeFinishErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrNotFound):
		writeErr(w, http.StatusNotFound, "任务不存在")
	case errors.Is(err, ErrNotRendering):
		writeErr(w, http.StatusConflict, "任务不在 rendering 状态，拒绝改写结果")
	default:
		writeErr(w, http.StatusInternalServerError, "更新任务失败: "+err.Error())
	}
}

// handleResult 接收 worker 的成片/失败上报。
//
// 用 MultipartReader 流式解析：成片边收边写目标文件，不经过 os.TempDir()。
// 运行镜像 FROM scratch 没有 /tmp，ParseMultipartForm 会把超过 32 MiB 的上传直接判 400。
// 失败上报（无成片附件）同时兼容 application/x-www-form-urlencoded，避免缺少 video 时被 400 卡死任务。
func (s *Server) handleResult(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	job, err := s.Store.Get(id)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			writeErr(w, http.StatusNotFound, "任务不存在")
			return
		}
		writeErr(w, http.StatusInternalServerError, "读取任务失败: "+err.Error())
		return
	}
	// 入口先挡一次：已终态/未领取的任务一律 409，且完全不碰磁盘。
	// 必须先把（有上限的）请求体读完再回 409：否则 worker 还在上传 30+ MiB 成片时
	// 服务端就关闭连接，TCP 以 RST 结束，worker 侧看到的是连接重置而不是明确的状态码。
	if job.Status != StatusRendering {
		r.Body = http.MaxBytesReader(w, r.Body, maxVideoUpload+formFieldSlack)
		_, _ = io.Copy(io.Discard, r.Body)
		writeErr(w, http.StatusConflict, "任务不在 rendering 状态，拒绝改写结果")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxVideoUpload+formFieldSlack)

	mediaType, _, mtErr := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mtErr != nil {
		mediaType = ""
	}
	if mediaType == "application/x-www-form-urlencoded" {
		s.handleResultForm(w, r, id)
		return
	}
	if mediaType != "multipart/form-data" {
		_, _ = io.Copy(io.Discard, r.Body)
		writeErr(w, http.StatusBadRequest, "Content-Type 必须是 multipart/form-data 或 application/x-www-form-urlencoded")
		return
	}

	mr, err := r.MultipartReader()
	if err != nil {
		writeErr(w, http.StatusBadRequest, "解析 multipart 失败: "+err.Error())
		return
	}

	dest := s.Store.VideoPath(id)
	// 用独立临时文件：并发上报不会互相覆盖，也不会波及已完成任务的 dest。
	tmpFile, err := os.CreateTemp(s.Store.OutputDir(), id+".*.part")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "创建临时文件失败: "+err.Error())
		return
	}
	tmp := tmpFile.Name()
	defer func() {
		tmpFile.Close() // 已被 writeUpload 关闭时为 no-op
		os.Remove(tmp)  // 已 rename 时是 no-op；提前失败/409 时清掉本次临时文件
	}()

	var (
		status, reason string
		written        int64
		hasVideo       bool
	)
	for {
		part, perr := mr.NextPart()
		if perr == io.EOF {
			break
		}
		if perr != nil {
			writeErr(w, http.StatusBadRequest, "解析 multipart 失败: "+perr.Error())
			return
		}
		switch part.FormName() {
		case "status":
			status = readField(part)
		case "reason":
			reason = readField(part)
		case "video":
			if hasVideo {
				part.Close()
				writeErr(w, http.StatusBadRequest, "只能上传一个 video 文件")
				return
			}
			hasVideo = true
			n, werr := writeUpload(part, tmpFile)
			if werr != nil {
				part.Close()
				if strings.Contains(werr.Error(), "request body too large") {
					writeErr(w, http.StatusRequestEntityTooLarge, "成片超过 256 MiB 上限")
					return
				}
				writeErr(w, http.StatusInternalServerError, "写入成片失败: "+werr.Error())
				return
			}
			if n > maxVideoUpload {
				part.Close()
				writeErr(w, http.StatusRequestEntityTooLarge, "成片超过 256 MiB 上限")
				return
			}
			written = n
		default:
			_, _ = io.Copy(io.Discard, io.LimitReader(part, maxFormField))
		}
		part.Close()
	}

	switch status {
	case StatusFailed:
		if reason == "" {
			reason = "渲染失败（worker 未提供原因）"
		}
		s.finishMu.Lock()
		err := s.Store.Finish(id, StatusFailed, reason, "")
		s.finishMu.Unlock()
		if err != nil {
			writeFinishErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	case StatusDone:
		if written == 0 {
			writeErr(w, http.StatusBadRequest, "缺少 video 文件或成片为空")
			return
		}
		// 与 Finish 串行化：复核状态 → rename → 落库，全程持锁。
		// 迟到的 done 上报在这里被 409 拒绝，既不会覆盖已有成片，也不会删除它。
		s.finishMu.Lock()
		cur, gerr := s.Store.Get(id)
		switch {
		case gerr != nil:
			s.finishMu.Unlock()
			writeFinishErr(w, gerr)
			return
		case cur.Status != StatusRendering:
			s.finishMu.Unlock()
			writeErr(w, http.StatusConflict, "任务不在 rendering 状态，拒绝改写结果")
			return
		}
		if rerr := os.Rename(tmp, dest); rerr != nil {
			s.finishMu.Unlock()
			writeErr(w, http.StatusInternalServerError, "保存成片失败: "+rerr.Error())
			return
		}
		ferr := s.Store.Finish(id, StatusDone, "", dest)
		s.finishMu.Unlock()
		if ferr != nil {
			// 持锁期间已完成状态复核，dest 一定是本次 rename 出来的，删掉不涉及已发布成片。
			os.Remove(dest)
			writeFinishErr(w, ferr)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":        true,
			"video_url": fmt.Sprintf("/api/jobs/%s/video", id),
		})
	default:
		writeErr(w, http.StatusBadRequest, `status 必须是 "done" 或 "failed"`)
	}
}

// handleResultForm 处理 application/x-www-form-urlencoded 上报：
// 只承载无视频附件的失败上报（status=failed + reason），done 仍强制走 multipart 携带 video。
func (s *Server) handleResultForm(w http.ResponseWriter, r *http.Request, id string) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, formFieldSlack))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "读取请求体失败: "+err.Error())
		return
	}
	vals, err := url.ParseQuery(string(raw))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "解析表单失败: "+err.Error())
		return
	}
	status := strings.TrimSpace(vals.Get("status"))
	reason := strings.TrimSpace(vals.Get("reason"))
	switch status {
	case StatusFailed:
		if reason == "" {
			reason = "渲染失败（worker 未提供原因）"
		}
		s.finishMu.Lock()
		err := s.Store.Finish(id, StatusFailed, reason, "")
		s.finishMu.Unlock()
		if err != nil {
			writeFinishErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	case StatusDone:
		writeErr(w, http.StatusBadRequest, "status=done 必须使用 multipart/form-data 并携带 video 文件")
	default:
		writeErr(w, http.StatusBadRequest, `status 必须是 "done" 或 "failed"`)
	}
}

// analyze 是后台任务：拉回放 → 解析高光 → 落库。串行执行，避免并发解析打满内存。
func (s *Server) analyze(jobID string, matchID, steam32ID int64, opts *RenderOptions) {
	s.analyzeSlots <- struct{}{}
	defer func() { <-s.analyzeSlots }()

	fail := func(msg string) {
		log.Printf("job[%s] failed: %s", jobID, msg)
		_ = s.Store.SetError(jobID, msg)
	}

	_ = s.Store.SetStage(jobID, "fetching_replay", 5)
	replayURL, demPath, size, err := replay.FetchReplay(s.OpenDota, matchID, s.Store.ReplayDir())
	if err != nil {
		fail("拉取回放失败: " + err.Error())
		return
	}
	log.Printf("job[%s] replay ready: %s (%s)", jobID, demPath, replay.HumanSize(size))

	_ = s.Store.SetStage(jobID, analyzer.StageParsing, 40)
	parseFn := s.parseFile
	if parseFn == nil {
		parseFn = analyzer.ParseFile
	}
	var customClips []analyzer.CustomClipInput
	if opts != nil && len(opts.CustomClips) > 0 {
		customClips = toAnalyzerCustomClips(opts.CustomClips)
	}
	h, err := parseFn(demPath, analyzer.Options{
		MatchID:     matchID,
		Steam32ID:   steam32ID,
		ReplayURL:   replayURL,
		CustomClips: customClips,
		Progress: func(stage string, pct int) {
			_ = s.Store.SetStage(jobID, stage, 40+pct*55/100)
		},
	})
	if err != nil {
		fail("解析回放失败: " + err.Error())
		return
	}
	if h == nil {
		fail("解析回放失败: 解析结果为空")
		return
	}
	if len(h.Clips) == 0 {
		if len(customClips) > 0 {
			fail(fmt.Sprintf("比赛 %d 的自定义片段均无效，未生成可渲染片段", matchID))
		} else {
			fail(fmt.Sprintf("玩家 %d 在比赛 %d 中没有识别到三杀/四杀/暴走/抢盾高光", steam32ID, matchID))
		}
		return
	}
	if err := s.Store.SetReadyToRender(jobID, h, demPath); err != nil {
		fail("保存高光失败: " + err.Error())
		return
	}
	log.Printf("job[%s] ready_to_render: %d clips (hero=%s slot=%d)", jobID, len(h.Clips), h.HeroName, h.PlayerSlot)
}

// toAnalyzerCustomClips 将任务选项中的自定义时间段映射为 analyzer.CustomClipInput，
// 由 analyzer.ParseFile 直接基于回放真实 gameStartTick 精确换算 StartTick/EndTick。
func toAnalyzerCustomClips(customClips []CustomClipReq) []analyzer.CustomClipInput {
	if len(customClips) == 0 {
		return nil
	}
	out := make([]analyzer.CustomClipInput, len(customClips))
	for i, cc := range customClips {
		out[i] = analyzer.CustomClipInput{
			StartSec: cc.StartSec,
			EndSec:   cc.EndSec,
			Label:    cc.Label,
		}
	}
	return out
}

func newJobID() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

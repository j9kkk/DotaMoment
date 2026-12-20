package creator

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const maxPresetBodyBytes = 16 << 10 // 16 KiB

type apiError struct {
	Error string `json:"error"`
	Code  string `json:"code,omitempty"`
}

// HandlerDeps 汇聚创作者预设、文案与剪映草稿 HTTP 处理器的外部依赖。
type HandlerDeps struct {
	Presets     *PresetStore
	Jobs        JobLookup
	Identity    IdentityProvider
	Entitlement EntitlementChecker
	Moderator   TextModerator
	Config      Config
	NowFunc     func() time.Time
}

// Handlers 提供 /api/me/presets*、/api/jobs/{id}/publish-kit 与 /api/jobs/{id}/jianying-draft HTTP 端点。
type Handlers struct {
	presets     *PresetStore
	jobs        JobLookup
	identity    IdentityProvider
	entitlement EntitlementChecker
	moderator   TextModerator
	cfg         Config
	nowFunc     func() time.Time
}

// NewHandlers 构造创作者交付套件 HTTP 处理器。
func NewHandlers(deps HandlerDeps) *Handlers {
	cfg := deps.Config
	if cfg.MaxBundleBytes <= 0 {
		cfg.MaxBundleBytes = DefaultMaxBundleBytes
	}
	nowFn := deps.NowFunc
	if nowFn == nil {
		nowFn = time.Now
	}
	return &Handlers{
		presets:     deps.Presets,
		jobs:        deps.Jobs,
		identity:    deps.Identity,
		entitlement: deps.Entitlement,
		moderator:   deps.Moderator,
		cfg:         cfg,
		nowFunc:     nowFn,
	}
}

// Register 将创作者套件全部路由注册到共享 ServeMux。
func (h *Handlers) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/me/presets", h.handleListPresets)
	mux.HandleFunc("POST /api/me/presets", h.handleCreatePreset)
	mux.HandleFunc("DELETE /api/me/presets/{id}", h.handleDeletePreset)
	mux.HandleFunc("GET /api/jobs/{id}/publish-kit", h.handlePublishKit)
	mux.HandleFunc("GET /api/jobs/{id}/jianying-draft", h.handleJianyingDraft)
}

func (h *Handlers) caller(r *http.Request) CallerInfo {
	if h.identity == nil {
		return CallerInfo{}
	}
	return h.identity.Caller(r)
}

func (h *Handlers) now() time.Time {
	if h.nowFunc != nil {
		return h.nowFunc()
	}
	return time.Now()
}

func (h *Handlers) maxBundleBytes() int64 {
	if h.cfg.MaxBundleBytes > 0 {
		return h.cfg.MaxBundleBytes
	}
	return DefaultMaxBundleBytes
}

func (h *Handlers) resolveOwner(r *http.Request) (ownerID string, caller CallerInfo, ok bool) {
	caller = h.caller(r)
	uid := strings.TrimSpace(caller.UserID)
	if h.cfg.AuthEnabled {
		if !caller.Authenticated || uid == "" {
			return "", caller, false
		}
		return uid, caller, true
	}
	if caller.Authenticated && uid != "" {
		return uid, caller, true
	}
	return DefaultLocalOwnerID, caller, true
}

func (h *Handlers) handleListPresets(w http.ResponseWriter, r *http.Request) {
	if h.presets == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "预设服务未就绪", "SERVICE_UNAVAILABLE")
		return
	}
	ownerID, _, ok := h.resolveOwner(r)
	if !ok {
		writeAPIError(w, http.StatusUnauthorized, "请先登录后查看模板预设", "UNAUTHORIZED")
		return
	}
	items, err := h.presets.List(ownerID)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "查询模板预设失败", "INTERNAL_ERROR")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":       items,
		"max_presets": MaxPresetsPerUser,
	})
}

func (h *Handlers) handleCreatePreset(w http.ResponseWriter, r *http.Request) {
	if h.presets == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "预设服务未就绪", "SERVICE_UNAVAILABLE")
		return
	}
	ownerID, caller, ok := h.resolveOwner(r)
	if !ok {
		writeAPIError(w, http.StatusUnauthorized, "请先登录后保存模板预设", "UNAUTHORIZED")
		return
	}

	var req CreatePresetInput
	if err := decodeStrictJSONBody(r, maxPresetBodyBytes, &req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "请求体 JSON 格式错误或超过 16 KiB 上限", "BAD_REQUEST")
		return
	}
	norm, err := req.ValidateAndNormalize()
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error(), "BAD_REQUEST")
		return
	}

	// 前置内容安全审核：严格在任何 SQLite 事务之前执行，绝不持锁发外网请求。
	if norm.CustomTag != "" && h.moderator != nil {
		allowed, msg := h.moderator.CheckText(r.Context(), norm.CustomTag, strings.TrimSpace(caller.MPOpenID))
		if !allowed {
			if strings.TrimSpace(msg) == "" {
				msg = "自定义角标包含不合规内容，请修改后重试"
			}
			writeAPIError(w, http.StatusBadRequest, msg, CodeContentUnsafe)
			return
		}
	}

	preset, err := h.presets.Create(ownerID, norm)
	if err != nil {
		if errors.Is(err, ErrPresetLimit) {
			writeAPIError(w, http.StatusConflict, fmt.Sprintf("最多保存 %d 套模板预设，请先删除旧预设", MaxPresetsPerUser), CodePresetLimitExceeded)
			return
		}
		writeAPIError(w, http.StatusInternalServerError, "保存模板预设失败", "INTERNAL_ERROR")
		return
	}
	writeJSON(w, http.StatusCreated, preset)
}

func (h *Handlers) handleDeletePreset(w http.ResponseWriter, r *http.Request) {
	if h.presets == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "预设服务未就绪", "SERVICE_UNAVAILABLE")
		return
	}
	ownerID, caller, ok := h.resolveOwner(r)
	if !ok {
		writeAPIError(w, http.StatusUnauthorized, "请先登录后删除模板预设", "UNAUTHORIZED")
		return
	}
	presetID := strings.TrimSpace(r.PathValue("id"))
	if presetID == "" {
		writeAPIError(w, http.StatusBadRequest, "缺少预设 ID", "BAD_REQUEST")
		return
	}
	isAdmin := caller.Authenticated && caller.Role == "admin"
	if err := h.presets.Delete(presetID, ownerID, isAdmin); err != nil {
		switch {
		case errors.Is(err, ErrPresetNotFound):
			writeAPIError(w, http.StatusNotFound, "预设不存在", "NOT_FOUND")
		case errors.Is(err, ErrPresetForbidden):
			writeAPIError(w, http.StatusForbidden, "无权删除他人模板预设", "FORBIDDEN")
		default:
			writeAPIError(w, http.StatusInternalServerError, "删除模板预设失败", "INTERNAL_ERROR")
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"preset_id": presetID,
	})
}

func (h *Handlers) handlePublishKit(w http.ResponseWriter, r *http.Request) {
	if h.jobs == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "任务查询服务未就绪", "SERVICE_UNAVAILABLE")
		return
	}
	jobID := strings.TrimSpace(r.PathValue("id"))
	if jobID == "" {
		writeAPIError(w, http.StatusBadRequest, "缺少任务 ID", "BAD_REQUEST")
		return
	}

	job, err := h.jobs.GetJobForRead(r, jobID)
	if err != nil {
		switch {
		case errors.Is(err, ErrJobNotFound):
			writeAPIError(w, http.StatusNotFound, "任务不存在", "NOT_FOUND")
		case errors.Is(err, ErrJobForbidden):
			writeAPIError(w, http.StatusForbidden, "无权访问该任务", "FORBIDDEN")
		default:
			writeAPIError(w, http.StatusInternalServerError, "查询任务信息失败", "INTERNAL_ERROR")
		}
		return
	}
	if job == nil {
		writeAPIError(w, http.StatusNotFound, "任务不存在", "NOT_FOUND")
		return
	}
	if strings.ToLower(strings.TrimSpace(job.Status)) != "done" {
		writeAPIError(w, http.StatusConflict, "任务尚未完成，暂不可生成发布套件", CodeJobNotDone)
		return
	}

	jianyingEligible := h.computeJianyingEligible(r, job)
	kit := BuildPublishKit(job, jianyingEligible)
	writeJSON(w, http.StatusOK, kit)
}

// computeJianyingEligible 严格对齐剪映草稿导出门禁：
//   - AUTH_ENABLED=0 恒为 true；
//   - AUTH_ENABLED=1 下，若经 share_token 访问他人任务（job.IsShareVisitor == true）即使访客持有月卡也必为 false；
//   - 仅当已登录且为管理员或任务归属者且满足月卡/管理员权益时为 true。
func (h *Handlers) computeJianyingEligible(r *http.Request, job *JobSnapshot) bool {
	if !h.cfg.AuthEnabled {
		return true
	}
	if job == nil || job.IsShareVisitor {
		return false
	}
	caller := h.caller(r)
	uid := strings.TrimSpace(caller.UserID)
	if !caller.Authenticated || uid == "" {
		return false
	}
	if caller.Role == "admin" {
		return true
	}
	if strings.TrimSpace(job.UserID) != uid {
		return false
	}
	if h.entitlement == nil {
		return false
	}
	ok, err := h.entitlement.HasCreatorSubscription(uid)
	return err == nil && ok
}

func (h *Handlers) handleJianyingDraft(w http.ResponseWriter, r *http.Request) {
	if h.jobs == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "任务查询服务未就绪", "SERVICE_UNAVAILABLE")
		return
	}
	jobID := strings.TrimSpace(r.PathValue("id"))
	if jobID == "" {
		writeAPIError(w, http.StatusBadRequest, "缺少任务 ID", "BAD_REQUEST")
		return
	}

	// 1. 前置校验 ?mode=（严禁先写任何 ZIP 响应头）
	mode := strings.TrimSpace(r.URL.Query().Get("mode"))
	if mode == "" {
		mode = JianyingModeFull
	}
	if mode != JianyingModeFull && mode != JianyingModeMeta {
		writeAPIError(w, http.StatusBadRequest, "mode 参数仅支持 full 或 meta", "BAD_REQUEST")
		return
	}

	// 2. 前置登录态检查（AUTH_ENABLED=1 强制登录）
	caller := h.caller(r)
	uid := strings.TrimSpace(caller.UserID)
	if h.cfg.AuthEnabled && (!caller.Authenticated || uid == "") {
		writeAPIError(w, http.StatusUnauthorized, "请先登录后导出剪映草稿包", "UNAUTHORIZED")
		return
	}

	// 3. 查询任务并校验归属权（不接受 share_token 访问他人草稿）
	job, err := h.jobs.GetJobForOwner(r, jobID)
	if err != nil {
		switch {
		case errors.Is(err, ErrJobNotFound):
			writeAPIError(w, http.StatusNotFound, "任务不存在", "NOT_FOUND")
		case errors.Is(err, ErrJobForbidden):
			writeAPIError(w, http.StatusForbidden, "无权导出他人任务的剪映草稿包", "FORBIDDEN")
		default:
			writeAPIError(w, http.StatusInternalServerError, "查询任务信息失败", "INTERNAL_ERROR")
		}
		return
	}
	if job == nil {
		writeAPIError(w, http.StatusNotFound, "任务不存在", "NOT_FOUND")
		return
	}

	// 4. 纵深防御：AUTH_ENABLED=1 再次确认非分享访客、非跨用户，并校验创作者月卡/季卡或管理员权益
	if h.cfg.AuthEnabled {
		if job.IsShareVisitor || (caller.Role != "admin" && strings.TrimSpace(job.UserID) != uid) {
			writeAPIError(w, http.StatusForbidden, "无权导出他人任务的剪映草稿包", "FORBIDDEN")
			return
		}
		if caller.Role != "admin" {
			if h.entitlement == nil {
				writeAPIError(w, http.StatusForbidden, "剪映草稿导出为创作者月卡/季卡专属权益，请先开通会员", CodeSubscriptionRequired)
				return
			}
			hasSub, err := h.entitlement.HasCreatorSubscription(uid)
			if err != nil {
				writeAPIError(w, http.StatusInternalServerError, "校验订阅权益失败", "INTERNAL_ERROR")
				return
			}
			if !hasSub {
				writeAPIError(w, http.StatusForbidden, "剪映草稿导出为创作者月卡/季卡专属权益，请先开通会员", CodeSubscriptionRequired)
				return
			}
		}
	}

	// 5. 校验任务已完成
	if strings.ToLower(strings.TrimSpace(job.Status)) != "done" {
		writeAPIError(w, http.StatusConflict, "任务尚未完成，暂不可导出剪映草稿包", CodeJobNotDone)
		return
	}

	// 6. 写响应头前完成 ClipsDir 本地母带预扫描与上限判定
	var (
		mediaFiles   []DraftClipFile
		includeMedia bool
		mediaNote    string
	)
	if mode == JianyingModeMeta {
		mediaNote = "本次以纯工程元数据模式（mode=meta）导出，未包含本地母带视频文件。"
	} else {
		mediaFiles, _, includeMedia, mediaNote = ScanClipsForDraft(job.ClipsDir, h.maxBundleBytes())
	}

	// 7. 全部校验通过后设置 ZIP 响应头并流式写入压缩包
	safeID := sanitizeJobID(job.JobID)
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="dotamoment-%s-jianying.zip"`, safeID))
	w.Header().Set("X-Draft-Media-Included", strconv.FormatBool(includeMedia))
	w.Header().Set("Cache-Control", "private, no-store")
	w.WriteHeader(http.StatusOK)

	_ = WriteJianyingDraftZip(w, job, includeMedia, mediaFiles, mediaNote, h.now())
}

func decodeStrictJSONBody(r *http.Request, limit int64, dst any) error {
	if r.Body == nil {
		return errors.New("empty body")
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		return err
	}
	if int64(len(raw)) > limit {
		return errors.New("request body too large")
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return errors.New("empty body")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return errors.New("unexpected trailing JSON data")
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeAPIError(w http.ResponseWriter, status int, message, code string) {
	writeJSON(w, status, apiError{
		Error: message,
		Code:  code,
	})
}

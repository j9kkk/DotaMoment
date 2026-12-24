package notify

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"unicode"
)

const (
	maxSubscribeBodyBytes = 16 << 10 // 16 KiB
	maxTemplateIDLen      = 128
	maxMockOpenIDLen      = 128
	maxPagePathLen        = 256
)

// CallerInfo 描述调用方身份信息（由 Wave 2 注入 auth 适配器填充）。
type CallerInfo struct {
	UserID        string
	Role          string // "user" | "admin"
	MPOpenID      string // 服务端 users.wechat_mp_openid
	Authenticated bool
}

// IdentityProvider 从 HTTP 请求提取调用方身份。
type IdentityProvider interface {
	Caller(r *http.Request) CallerInfo
}

// JobSummary 提供订阅接口校验任务存在性、归属权与终态所需的最小任务摘要。
type JobSummary struct {
	JobID      string
	UserID     string
	Status     string
	ShareToken string
}

// ErrJobNotFound 表示查询的任务不存在。
var ErrJobNotFound = errors.New("notify: job not found")

// JobLookup 抽象任务只读查询（避免 internal/notify 导入 internal/jobs）。
type JobLookup interface {
	GetJobSummary(jobID string) (*JobSummary, error)
}

type apiError struct {
	Error string `json:"error"`
	Code  string `json:"code,omitempty"`
}

// Handlers 提供 POST /api/jobs/{id}/subscribe HTTP 端点。
type Handlers struct {
	store      *Store
	jobs       JobLookup
	idProvider IdentityProvider
	cfg        Config
}

// NewHandlers 构造订阅消息 HTTP 处理器。
func NewHandlers(store *Store, jobs JobLookup, idProvider IdentityProvider, cfg Config) *Handlers {
	return &Handlers{
		store:      store,
		jobs:       jobs,
		idProvider: idProvider,
		cfg:        cfg,
	}
}

// Register 将订阅相关路由注册到共享 ServeMux。
func (h *Handlers) Register(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/jobs/{id}/subscribe", h.handleSubscribe)
}

func (h *Handlers) caller(r *http.Request) CallerInfo {
	if h.idProvider == nil {
		return CallerInfo{}
	}
	return h.idProvider.Caller(r)
}

func (h *Handlers) handleSubscribe(w http.ResponseWriter, r *http.Request) {
	caller := h.caller(r)
	if !caller.Authenticated || strings.TrimSpace(caller.UserID) == "" {
		writeAPIError(w, http.StatusUnauthorized, "请先登录后再订阅任务通知", "UNAUTHORIZED")
		return
	}

	jobID := strings.TrimSpace(r.PathValue("id"))
	if jobID == "" {
		writeAPIError(w, http.StatusBadRequest, "缺少任务 ID", "BAD_REQUEST")
		return
	}
	if h.jobs == nil || h.store == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "订阅通知服务未就绪", "SERVICE_UNAVAILABLE")
		return
	}

	job, err := h.jobs.GetJobSummary(jobID)
	if err != nil {
		if errors.Is(err, ErrJobNotFound) {
			writeAPIError(w, http.StatusNotFound, "任务不存在", "NOT_FOUND")
			return
		}
		writeAPIError(w, http.StatusInternalServerError, "查询任务信息失败", "INTERNAL_ERROR")
		return
	}
	if job == nil {
		writeAPIError(w, http.StatusNotFound, "任务不存在", "NOT_FOUND")
		return
	}

	callerUserID := strings.TrimSpace(caller.UserID)
	if caller.Role != "admin" && job.UserID != callerUserID {
		writeAPIError(w, http.StatusForbidden, "无权订阅他人任务通知", "FORBIDDEN")
		return
	}

	jobStatus := strings.ToLower(strings.TrimSpace(job.Status))
	if jobStatus == "done" || jobStatus == "failed" || jobStatus == "cancelled" {
		writeAPIError(w, http.StatusConflict, "任务已结束，无需再订阅通知", "JOB_ALREADY_TERMINAL")
		return
	}

	var req struct {
		TemplateID string `json:"template_id"`
		PagePath   string `json:"page_path"`
		MockOpenID string `json:"mock_openid"`
	}
	if err := decodeOptionalJSONBody(r, maxSubscribeBodyBytes, &req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "请求体 JSON 格式错误或超过 16 KiB 上限", "BAD_REQUEST")
		return
	}

	provider := h.cfg.EffectiveProvider()

	// template_id 解析顺序：req.TemplateID -> cfg.SubscribeTemplateID -> (仅 sandbox) DefaultSandboxTemplateID
	templateID := strings.TrimSpace(req.TemplateID)
	if templateID == "" {
		templateID = strings.TrimSpace(h.cfg.SubscribeTemplateID)
	}
	if templateID == "" && provider == ProviderSandbox {
		templateID = DefaultSandboxTemplateID
	}
	if templateID == "" {
		writeAPIError(w, http.StatusBadRequest, "缺少订阅消息模板 ID", "MISSING_TEMPLATE_ID")
		return
	}
	if !isSafeTokenString(templateID, maxTemplateIDLen) {
		writeAPIError(w, http.StatusBadRequest, "订阅消息模板 ID 格式非法", "BAD_REQUEST")
		return
	}

	// mp_openid 防伪造规则：
	// - wechat 模式强制仅使用服务端 CallerInfo.MPOpenID，彻底忽略客户端任何 mock_openid / openid 字段；
	// - sandbox 模式优先使用服务端 MPOpenID，其次可选合法 mock_openid，最后回落 sandbox_openid_<user_id>。
	var mpOpenID string
	if provider == ProviderWeChat {
		mpOpenID = strings.TrimSpace(caller.MPOpenID)
		if mpOpenID == "" {
			writeAPIError(w, http.StatusBadRequest, "请先通过微信小程序登录后再开启订阅消息提醒", "MISSING_MP_OPENID")
			return
		}
	} else {
		mpOpenID = strings.TrimSpace(caller.MPOpenID)
		if mpOpenID == "" {
			mock := strings.TrimSpace(req.MockOpenID)
			if mock != "" {
				if !isSafeTokenString(mock, maxMockOpenIDLen) {
					writeAPIError(w, http.StatusBadRequest, "mock_openid 格式非法", "BAD_REQUEST")
					return
				}
				mpOpenID = mock
			} else {
				mpOpenID = "sandbox_openid_" + callerUserID
			}
		}
	}

	pagePath := strings.TrimSpace(req.PagePath)
	if pagePath == "" {
		pagePath = defaultPagePath(job.JobID, job.ShareToken)
	} else if !isValidPagePath(pagePath) {
		writeAPIError(w, http.StatusBadRequest, "page_path 必须为合法的小程序内 pages/ 路径", "BAD_REQUEST")
		return
	}

	sub, err := h.store.UpsertPending(JobSubscription{
		JobID:      job.JobID,
		UserID:     callerUserID,
		MPOpenID:   mpOpenID,
		TemplateID: templateID,
		PagePath:   pagePath,
	})
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "保存订阅记录失败", "INTERNAL_ERROR")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"subscription_id": sub.ID,
		"job_id":          sub.JobID,
		"template_id":     sub.TemplateID,
		"page_path":       sub.PagePath,
		"status":          sub.Status,
		"provider":        provider,
	})
}

func isSafeTokenString(s string, maxLen int) bool {
	if s == "" || len(s) > maxLen {
		return false
	}
	for _, r := range s {
		if r <= 0x20 || r == 0x7f || unicode.IsSpace(r) {
			return false
		}
	}
	return true
}

func isValidPagePath(p string) bool {
	if len(p) == 0 || len(p) > maxPagePathLen {
		return false
	}
	if !strings.HasPrefix(p, "pages/") {
		return false
	}
	if strings.Contains(p, "..") || strings.Contains(p, "://") || strings.Contains(p, "\\") {
		return false
	}
	for i := 0; i < len(p); i++ {
		c := p[i]
		if c < 0x20 || c == 0x7f {
			return false
		}
	}
	return true
}

func decodeOptionalJSONBody(r *http.Request, limit int64, dst any) error {
	if r.Body == nil {
		return nil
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
		return nil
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

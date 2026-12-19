package analytics

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	maxIngestBodyBytes = 64 << 10 // 64 KiB
	maxFieldLen        = 64
	defaultFunnelDays  = 7
)

// CallerInfo 描述调用方身份上下文（由 Wave 2 注入 auth 上下文适配器填充）。
type CallerInfo struct {
	UserID        string
	Role          string // "user" | "admin"
	GuestID       string // 未登录访客 dm_guest ID（无 "guest:" 前缀）
	Authenticated bool
}

// IdentityProvider 从 HTTP 请求提取调用方身份。
type IdentityProvider interface {
	Caller(r *http.Request) CallerInfo
}

type apiError struct {
	Error string `json:"error"`
	Code  string `json:"code,omitempty"`
}

// clientEventInput 定义客户端埋点请求体；故意不声明 user_id 字段，防止任何客户端伪造身份。
type clientEventInput struct {
	EventName  string          `json:"event_name"`
	SessionKey string          `json:"session_key"`
	Source     string          `json:"source"`
	TemplateID string          `json:"template_id"`
	JobID      string          `json:"job_id"`
	Meta       json.RawMessage `json:"meta"`
}

// Handlers 提供 POST /api/analytics/events 与 GET /api/admin/funnel HTTP 处理器。
type Handlers struct {
	store        *Store
	idProvider   IdentityProvider
	authEnabled  bool
	adminDevOpen bool
	nowFunc      func() time.Time
}

// NewHandlers 构造埋点摄取与管理后台漏斗查询处理器。
// 安全护栏：当 authEnabled == true 时强制忽略 adminDevOpen，绝不允许公网商业模式下绕过管理员鉴权。
func NewHandlers(store *Store, idProvider IdentityProvider, authEnabled, adminDevOpen bool) *Handlers {
	return &Handlers{
		store:        store,
		idProvider:   idProvider,
		authEnabled:  authEnabled,
		adminDevOpen: !authEnabled && adminDevOpen,
		nowFunc:      time.Now,
	}
}

// Register 将埋点与漏斗端点注册到共享 ServeMux。
func (h *Handlers) Register(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/analytics/events", h.handleIngestEvents)
	mux.HandleFunc("GET /api/admin/funnel", h.handleAdminFunnel)
}

func (h *Handlers) caller(r *http.Request) CallerInfo {
	if h.idProvider == nil {
		return CallerInfo{}
	}
	return h.idProvider.Caller(r)
}

func (h *Handlers) now() time.Time {
	if h.nowFunc != nil {
		return h.nowFunc()
	}
	if h.store != nil {
		return h.store.now()
	}
	return time.Now()
}

func (h *Handlers) handleIngestEvents(w http.ResponseWriter, r *http.Request) {
	if h.store == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "埋点存储未就绪", "SERVICE_UNAVAILABLE")
		return
	}

	raw, err := readBodyLimited(r.Body, maxIngestBodyBytes)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "请求体读取失败或超过 64 KiB 上限", "BAD_REQUEST")
		return
	}

	inputs, err := parseClientEventInputs(raw)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "埋点请求体 JSON 格式错误", "BAD_REQUEST")
		return
	}
	if len(inputs) == 0 || len(inputs) > MaxBatchSize {
		writeAPIError(w, http.StatusBadRequest, "单次批量埋点条数必须在 1 到 20 之间", "BAD_REQUEST")
		return
	}

	// user_id 恒由服务端鉴权上下文派生，绝不采信请求体中的任何 user_id 字段。
	caller := h.caller(r)
	var serverUserID string
	if caller.Authenticated && strings.TrimSpace(caller.UserID) != "" {
		serverUserID = strings.TrimSpace(caller.UserID)
	}
	guestID := strings.TrimSpace(caller.GuestID)

	now := h.now().UTC()
	events := make([]Event, 0, len(inputs))
	for _, in := range inputs {
		eventName := strings.TrimSpace(in.EventName)
		if !IsClientAllowedEvent(eventName) {
			writeAPIError(w, http.StatusBadRequest, "不支持或禁止客户端上报的事件类型", CodeInvalidEvent)
			return
		}

		source := strings.ToLower(strings.TrimSpace(in.Source))
		if source == "" {
			source = SourceWeb
		}
		if !IsValidSource(source) {
			writeAPIError(w, http.StatusBadRequest, "source 仅支持 web、miniprogram 或 share", "BAD_REQUEST")
			return
		}

		sessionKey := strings.TrimSpace(in.SessionKey)
		templateID := strings.TrimSpace(in.TemplateID)
		jobID := strings.TrimSpace(in.JobID)
		if len(sessionKey) > maxFieldLen || len(templateID) > maxFieldLen || len(jobID) > maxFieldLen {
			writeAPIError(w, http.StatusBadRequest, "session_key、template_id 与 job_id 长度不得超过 64 字符", "BAD_REQUEST")
			return
		}
		if sessionKey == "" && guestID != "" {
			fallback := "guest:" + guestID
			if len(fallback) > maxFieldLen {
				fallback = fallback[:maxFieldLen]
			}
			sessionKey = fallback
		}

		metaJSON, code, msg := normalizeClientMeta(in.Meta)
		if code != "" {
			writeAPIError(w, http.StatusBadRequest, msg, code)
			return
		}

		events = append(events, Event{
			EventName:  eventName,
			UserID:     serverUserID,
			SessionKey: sessionKey,
			Source:     source,
			TemplateID: templateID,
			JobID:      jobID,
			MetaJSON:   metaJSON,
			CreatedAt:  now,
		})
	}

	if err := h.store.InsertBatch(events); err != nil {
		writeAPIError(w, http.StatusInternalServerError, "埋点写入失败", "INTERNAL_ERROR")
		return
	}

	writeJSON(w, http.StatusAccepted, map[string]any{
		"ok":       true,
		"accepted": len(events),
	})
}

func (h *Handlers) handleAdminFunnel(w http.ResponseWriter, r *http.Request) {
	if !h.authorizeAdmin(w, r) {
		return
	}
	if h.store == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "埋点存储未就绪", "SERVICE_UNAVAILABLE")
		return
	}

	days := defaultFunnelDays
	if rawDays := strings.TrimSpace(r.URL.Query().Get("days")); rawDays != "" {
		if v, err := strconv.Atoi(rawDays); err == nil {
			days = clampFunnelDays(v)
		}
	}

	report, err := h.store.QueryFunnel(days, h.now())
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "查询转化漏斗失败", "INTERNAL_ERROR")
		return
	}

	writeJSON(w, http.StatusOK, report)
}

func (h *Handlers) authorizeAdmin(w http.ResponseWriter, r *http.Request) bool {
	caller := h.caller(r)
	if !h.authEnabled && h.adminDevOpen {
		return true
	}
	if !caller.Authenticated || strings.TrimSpace(caller.UserID) == "" {
		writeAPIError(w, http.StatusUnauthorized, "请先登录管理员账号", "UNAUTHORIZED")
		return false
	}
	if caller.Role != "admin" {
		writeAPIError(w, http.StatusForbidden, "需要管理员权限", "FORBIDDEN")
		return false
	}
	return true
}

func readBodyLimited(body io.ReadCloser, limit int64) ([]byte, error) {
	if body == nil {
		return nil, errors.New("empty request body")
	}
	raw, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > limit {
		return nil, errors.New("request body too large")
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return nil, errors.New("empty request body")
	}
	return raw, nil
}

func parseClientEventInputs(raw []byte) ([]clientEventInput, error) {
	var envelope struct {
		Events    json.RawMessage `json:"events"`
		EventName string          `json:"event_name"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, err
	}

	trimmedEvents := bytes.TrimSpace(envelope.Events)
	if len(trimmedEvents) > 0 && !bytes.Equal(trimmedEvents, []byte("null")) {
		var batch []clientEventInput
		if err := json.Unmarshal(trimmedEvents, &batch); err != nil {
			return nil, err
		}
		return batch, nil
	}

	if strings.TrimSpace(envelope.EventName) != "" {
		var single clientEventInput
		if err := json.Unmarshal(raw, &single); err != nil {
			return nil, err
		}
		return []clientEventInput{single}, nil
	}

	return nil, errors.New("missing events or event_name")
}

func normalizeClientMeta(raw json.RawMessage) (metaJSON, errCode, errMsg string) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", "", ""
	}
	var compacted bytes.Buffer
	if err := json.Compact(&compacted, trimmed); err != nil {
		return "", "BAD_REQUEST", "meta 必须为合法 JSON 对象"
	}
	b := compacted.Bytes()
	if len(b) == 0 || b[0] != '{' {
		return "", "BAD_REQUEST", "meta 必须为 JSON 对象"
	}
	if len(b) > MaxMetaBytes {
		return "", CodeMetaTooLarge, "meta 大小超过 2048 字节上限"
	}
	return string(b), "", ""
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

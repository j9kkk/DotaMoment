package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
)

const (
	ProviderNoop = "noop"

	weChatErrInvalidCredential = 40001
	weChatErrExpiredToken      = 42001
	weChatErrUserRefuse        = 43101
)

// SubscribeField 表示微信订阅消息模板中的单个字段值。
type SubscribeField struct {
	Value string `json:"value"`
}

// SubscribeMessage 是发往微信订阅消息接口或沙箱记录器的标准载荷。
type SubscribeMessage struct {
	ToUser           string                    `json:"touser"`
	TemplateID       string                    `json:"template_id"`
	Page             string                    `json:"page,omitempty"`
	MiniProgramState string                    `json:"miniprogram_state,omitempty"`
	Lang             string                    `json:"lang,omitempty"`
	Data             map[string]SubscribeField `json:"data"`
}

// WeChatAPIError 表示微信服务端返回的非零 errcode 错误。
type WeChatAPIError struct {
	ErrCode int
	ErrMsg  string
}

func (e *WeChatAPIError) Error() string {
	return fmt.Sprintf("wechat api errcode=%d errmsg=%s", e.ErrCode, e.ErrMsg)
}

func isTokenExpiredWeChatErr(err error) bool {
	var apiErr *WeChatAPIError
	if errors.As(err, &apiErr) {
		return apiErr.ErrCode == weChatErrInvalidCredential || apiErr.ErrCode == weChatErrExpiredToken
	}
	return false
}

// Sender 抽象订阅消息发送器（Sandbox / WeChat / Noop）。
type Sender interface {
	Provider() string
	Send(ctx context.Context, msg SubscribeMessage) error
}

// NewSender 根据配置构造对应的订阅消息发送器；
// 当显式配置 wechat 但缺少 MP 凭证时打印 WARN 日志并优雅降级为 *NoopSender，绝不阻断服务启动。
func NewSender(cfg Config, tm *TokenManager, logger *slog.Logger) Sender {
	if logger == nil {
		logger = slog.Default()
	}
	if cfg.EffectiveProvider() == ProviderWeChat {
		if tm == nil || !tm.Configured() {
			logger.Warn("wechat notify provider enabled without MP credentials; degrading to noop sender")
			return NewNoopSender("wechat mp credentials missing", logger)
		}
		client := &http.Client{Timeout: cfg.EffectiveSendTimeout()}
		return NewWeChatSender(tm, cfg.EffectiveWeChatAPIBaseURL(), client, logger)
	}
	return NewSandboxSender(logger)
}

// SandboxSender 在内存中记录模拟推送消息并输出结构化日志，用于开发联调与端到端验证。
type SandboxSender struct {
	logger  *slog.Logger
	mu      sync.RWMutex
	records []SubscribeMessage
}

// NewSandboxSender 构造沙箱订阅消息发送器。
func NewSandboxSender(logger *slog.Logger) *SandboxSender {
	if logger == nil {
		logger = slog.Default()
	}
	return &SandboxSender{
		logger: logger,
	}
}

// Provider 返回 "sandbox"。
func (s *SandboxSender) Provider() string { return ProviderSandbox }

// Send 记录一条模拟订阅推送消息。
func (s *SandboxSender) Send(_ context.Context, msg SubscribeMessage) error {
	cloned := cloneSubscribeMessage(msg)
	s.mu.Lock()
	s.records = append(s.records, cloned)
	s.mu.Unlock()
	s.logger.Info("sandbox subscribe message sent",
		"template_id", cloned.TemplateID,
		"page", cloned.Page,
	)
	return nil
}

// Records 返回已发送模拟消息的副本列表（并发安全）。
func (s *SandboxSender) Records() []SubscribeMessage {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]SubscribeMessage, len(s.records))
	for i, r := range s.records {
		out[i] = cloneSubscribeMessage(r)
	}
	return out
}

// Reset 清空已记录的模拟消息。
func (s *SandboxSender) Reset() {
	s.mu.Lock()
	s.records = nil
	s.mu.Unlock()
}

// NoopSender 为降级空发送器，不发起外网请求且不报错。
type NoopSender struct {
	reason string
	logger *slog.Logger
}

// NewNoopSender 构造降级空发送器。
func NewNoopSender(reason string, logger *slog.Logger) *NoopSender {
	if logger == nil {
		logger = slog.Default()
	}
	return &NoopSender{
		reason: reason,
		logger: logger,
	}
}

// Provider 返回 "noop"。
func (s *NoopSender) Provider() string { return ProviderNoop }

// Send 仅记录降级跳过日志并直接返回 nil。
func (s *NoopSender) Send(_ context.Context, msg SubscribeMessage) error {
	s.logger.Debug("noop subscribe sender skipped message",
		"reason", s.reason,
		"template_id", msg.TemplateID,
	)
	return nil
}

// WeChatSender 调用微信小程序 /cgi-bin/message/subscribe/send 下发真实订阅消息。
type WeChatSender struct {
	tm         *TokenManager
	baseURL    string
	httpClient *http.Client
	logger     *slog.Logger
}

// NewWeChatSender 构造真实微信订阅消息发送器。
func NewWeChatSender(tm *TokenManager, baseURL string, httpClient *http.Client, logger *slog.Logger) *WeChatSender {
	if logger == nil {
		logger = slog.Default()
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: DefaultSendTimeout}
	}
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		if tm != nil {
			baseURL = tm.BaseURL()
		} else {
			baseURL = DefaultWeChatAPIBaseURL
		}
	}
	return &WeChatSender{
		tm:         tm,
		baseURL:    baseURL,
		httpClient: httpClient,
		logger:     logger,
	}
}

// Provider 返回 "wechat"。
func (s *WeChatSender) Provider() string { return ProviderWeChat }

// Send 发送订阅消息；遇到微信 40001/42001（token 失效/过期）时自动失效缓存并重试 1 次。
func (s *WeChatSender) Send(ctx context.Context, msg SubscribeMessage) error {
	if s.tm == nil || !s.tm.Configured() {
		return ErrWeChatNotConfigured
	}
	err := s.sendOnce(ctx, msg)
	if err != nil && isTokenExpiredWeChatErr(err) {
		s.logger.Warn("wechat subscribe send hit expired token; refreshing and retrying once",
			"template_id", msg.TemplateID,
		)
		s.tm.Invalidate()
		return s.sendOnce(ctx, msg)
	}
	return err
}

func (s *WeChatSender) sendOnce(ctx context.Context, msg SubscribeMessage) error {
	if ctx == nil {
		ctx = context.Background()
	}
	token, err := s.tm.GetToken(ctx)
	if err != nil {
		return err
	}

	payload := cloneSubscribeMessage(msg)
	if payload.Lang == "" {
		payload.Lang = "zh_CN"
	}
	if payload.MiniProgramState == "" {
		payload.MiniProgramState = DefaultMiniProgramState
	}

	rawBody, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("notify: marshal subscribe message failed: %w", err)
	}

	endpoint := s.baseURL + "/cgi-bin/message/subscribe/send?access_token=" + url.QueryEscape(token)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawBody))
	if err != nil {
		return errors.New("notify: build subscribe request failed")
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("notify: subscribe send request failed: %w", sanitizeHTTPError(err))
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxWeChatResponseBytes))
	if err != nil {
		return fmt.Errorf("notify: read subscribe response failed: %w", err)
	}

	var apiResp struct {
		ErrCode int    `json:"errcode"`
		ErrMsg  string `json:"errmsg"`
	}
	if err := json.Unmarshal(respBody, &apiResp); err != nil {
		if resp.StatusCode >= http.StatusBadRequest {
			return fmt.Errorf("notify: subscribe endpoint returned HTTP %d", resp.StatusCode)
		}
		return fmt.Errorf("notify: decode subscribe response failed: %w", err)
	}
	if apiResp.ErrCode != 0 {
		return &WeChatAPIError{
			ErrCode: apiResp.ErrCode,
			ErrMsg:  apiResp.ErrMsg,
		}
	}
	if resp.StatusCode >= http.StatusBadRequest {
		return fmt.Errorf("notify: subscribe endpoint returned HTTP %d", resp.StatusCode)
	}
	return nil
}

func cloneSubscribeMessage(msg SubscribeMessage) SubscribeMessage {
	out := msg
	if msg.Data != nil {
		out.Data = make(map[string]SubscribeField, len(msg.Data))
		for k, v := range msg.Data {
			out.Data[k] = v
		}
	}
	return out
}

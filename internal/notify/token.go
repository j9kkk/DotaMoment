package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	defaultTokenSafetyMargin = 300 * time.Second
	maxWeChatResponseBytes   = 1 << 20 // 1 MiB
)

// ErrWeChatNotConfigured 表示微信小程序凭证未配置。
var ErrWeChatNotConfigured = errors.New("notify: wechat mp credentials not configured")

// TokenOption 配置 TokenManager 的可选参数（便于测试注入 BaseURL、HTTPClient 与时钟）。
type TokenOption func(*TokenManager)

// WithBaseURL 覆盖微信 API 基础地址（默认 https://api.weixin.qq.com）。
func WithBaseURL(baseURL string) TokenOption {
	return func(m *TokenManager) {
		if s := strings.TrimRight(strings.TrimSpace(baseURL), "/"); s != "" {
			m.baseURL = s
		}
	}
}

// WithHTTPClient 注入自定义 HTTP 客户端。
func WithHTTPClient(client *http.Client) TokenOption {
	return func(m *TokenManager) {
		if client != nil {
			m.httpClient = client
		}
	}
}

// WithSafetyMargin 设置 token 提前刷新的安全余量（默认 300s）。
func WithSafetyMargin(margin time.Duration) TokenOption {
	return func(m *TokenManager) {
		if margin > 0 {
			m.safetyMargin = margin
		}
	}
}

// WithNowFunc 注入时钟函数（用于单测验证缓存与续期窗口）。
func WithNowFunc(fn func() time.Time) TokenOption {
	return func(m *TokenManager) {
		if fn != nil {
			m.nowFunc = fn
		}
	}
}

// TokenManager 并发安全管理微信小程序 access_token 缓存与自动刷新。
type TokenManager struct {
	appID        string
	appSecret    string
	baseURL      string
	httpClient   *http.Client
	safetyMargin time.Duration
	nowFunc      func() time.Time

	mu          sync.Mutex
	accessToken string
	expiresAt   time.Time
	refreshAt   time.Time
}

// NewTokenManager 构造微信小程序 access_token 管理器。
func NewTokenManager(appID, appSecret string, opts ...TokenOption) *TokenManager {
	m := &TokenManager{
		appID:        strings.TrimSpace(appID),
		appSecret:    strings.TrimSpace(appSecret),
		baseURL:      DefaultWeChatAPIBaseURL,
		httpClient:   &http.Client{Timeout: DefaultSendTimeout},
		safetyMargin: defaultTokenSafetyMargin,
		nowFunc:      time.Now,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(m)
		}
	}
	return m
}

// Configured 返回 AppID 与 AppSecret 是否已完整配置。
func (m *TokenManager) Configured() bool {
	return m != nil && m.appID != "" && m.appSecret != ""
}

// BaseURL 返回当前生效的微信 API 基础地址。
func (m *TokenManager) BaseURL() string {
	if m != nil && m.baseURL != "" {
		return m.baseURL
	}
	return DefaultWeChatAPIBaseURL
}

// Invalidate 立即失效本地缓存的 access_token，迫使下次 GetToken 重新向微信拉取。
func (m *TokenManager) Invalidate() {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.accessToken = ""
	m.expiresAt = time.Time{}
	m.refreshAt = time.Time{}
	m.mu.Unlock()
}

// GetToken 返回有效的 access_token；命中安全余量内缓存时直接返回，否则并发安全刷新。
func (m *TokenManager) GetToken(ctx context.Context) (string, error) {
	if !m.Configured() {
		return "", ErrWeChatNotConfigured
	}
	if ctx == nil {
		ctx = context.Background()
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	now := m.now()
	if m.accessToken != "" && now.Before(m.refreshAt) {
		return m.accessToken, nil
	}

	token, expiresIn, err := m.fetchToken(ctx)
	if err != nil {
		return "", err
	}

	fetchedAt := m.now()
	ttl := time.Duration(expiresIn) * time.Second
	margin := m.safetyMargin
	if margin <= 0 {
		margin = defaultTokenSafetyMargin
	}
	// 若微信返回较短有效期（如 <= 600s 或 <= 2*margin），提前量取 ttl/2。
	if ttl <= 0 {
		m.accessToken = token
		m.expiresAt = fetchedAt
		m.refreshAt = fetchedAt
		return token, nil
	}
	if ttl <= 2*margin {
		margin = ttl / 2
	}
	m.accessToken = token
	m.expiresAt = fetchedAt.Add(ttl)
	m.refreshAt = m.expiresAt.Add(-margin)
	return token, nil
}

func (m *TokenManager) now() time.Time {
	if m.nowFunc != nil {
		return m.nowFunc()
	}
	return time.Now()
}

func (m *TokenManager) fetchToken(ctx context.Context) (string, int, error) {
	q := url.Values{}
	q.Set("grant_type", "client_credential")
	q.Set("appid", m.appID)
	q.Set("secret", m.appSecret)

	endpoint := m.BaseURL() + "/cgi-bin/token?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", 0, errors.New("notify: build token request failed")
	}

	client := m.httpClient
	if client == nil {
		client = &http.Client{Timeout: DefaultSendTimeout}
	}
	resp, err := client.Do(req)
	if err != nil {
		// 严禁将包含 secret 查询参数的原始 URL 暴露在错误字符串或日志中。
		return "", 0, fmt.Errorf("notify: token request failed: %w", sanitizeHTTPError(err))
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxWeChatResponseBytes))
	if err != nil {
		return "", 0, fmt.Errorf("notify: read token response failed: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return "", 0, fmt.Errorf("notify: token endpoint returned HTTP %d", resp.StatusCode)
	}

	var payload struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
		ErrCode     int    `json:"errcode"`
		ErrMsg      string `json:"errmsg"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return "", 0, fmt.Errorf("notify: decode token response failed: %w", err)
	}
	if payload.ErrCode != 0 {
		return "", 0, fmt.Errorf("notify: wechat token errcode=%d errmsg=%s", payload.ErrCode, payload.ErrMsg)
	}
	if strings.TrimSpace(payload.AccessToken) == "" {
		return "", 0, errors.New("notify: wechat token response missing access_token")
	}
	return payload.AccessToken, payload.ExpiresIn, nil
}

// sanitizeHTTPError 剥离 *url.Error 中可能包含 secret/access_token 的完整 URL。
func sanitizeHTTPError(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) && ue.Err != nil {
		return ue.Err
	}
	return err
}

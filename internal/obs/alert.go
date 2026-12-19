package obs

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	AlertFormatGeneric = "generic"
	AlertFormatFeishu  = "feishu"
	AlertFormatWeCom   = "wecom"

	defaultAlertCooldownSec         = 600
	defaultAlertConsecutiveFailures = 3
	defaultAlertTimeout             = 5 * time.Second
	maxConcurrentAlertSends         = 16
)

// AlertConfig 控制 Webhook 告警行为。
type AlertConfig struct {
	WebhookURL          string
	Format              string
	Cooldown            time.Duration
	ConsecutiveFailures int
	Timeout             time.Duration
}

// DefaultAlertConfig 返回默认告警配置（WebhookURL 为空，静默禁用）。
func DefaultAlertConfig() AlertConfig {
	return AlertConfig{
		Format:              AlertFormatGeneric,
		Cooldown:            time.Duration(defaultAlertCooldownSec) * time.Second,
		ConsecutiveFailures: defaultAlertConsecutiveFailures,
		Timeout:             defaultAlertTimeout,
	}
}

// AlertConfigFromEnv 从环境变量加载告警配置：
//   - ALERT_WEBHOOK_URL（默认空 = 禁用告警，仅写 slog.Warn）
//   - ALERT_WEBHOOK_FORMAT（generic | feishu | wecom，默认 generic）
//   - ALERT_COOLDOWN_SEC（默认 600）
//   - ALERT_CONSECUTIVE_FAILURES（默认 3）
func AlertConfigFromEnv() AlertConfig {
	cfg := DefaultAlertConfig()
	cfg.WebhookURL = strings.TrimSpace(os.Getenv("ALERT_WEBHOOK_URL"))
	cfg.Format = normalizeAlertFormat(os.Getenv("ALERT_WEBHOOK_FORMAT"))

	if raw := strings.TrimSpace(os.Getenv("ALERT_COOLDOWN_SEC")); raw != "" {
		if sec, err := strconv.Atoi(raw); err == nil && sec >= 0 {
			cfg.Cooldown = time.Duration(sec) * time.Second
		}
	}
	if raw := strings.TrimSpace(os.Getenv("ALERT_CONSECUTIVE_FAILURES")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			cfg.ConsecutiveFailures = n
		}
	}
	return cfg
}

func normalizeAlertFormat(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case AlertFormatFeishu:
		return AlertFormatFeishu
	case AlertFormatWeCom:
		return AlertFormatWeCom
	default:
		return AlertFormatGeneric
	}
}

// Alerter 提供带按事件冷却去重与非阻塞发送的 Webhook 告警能力。
type Alerter struct {
	cfg     AlertConfig
	client  *http.Client
	logger  *slog.Logger
	nowFunc func() time.Time

	mu       sync.Mutex
	lastSent map[string]time.Time

	sem chan struct{}
	wg  sync.WaitGroup
}

// NewAlerter 构造告警器。WebhookURL 为空时自动静默降级为仅日志输出。
func NewAlerter(cfg AlertConfig) *Alerter {
	cfg.WebhookURL = strings.TrimSpace(cfg.WebhookURL)
	cfg.Format = normalizeAlertFormat(cfg.Format)
	if cfg.Timeout <= 0 {
		cfg.Timeout = defaultAlertTimeout
	}
	if cfg.Cooldown < 0 {
		cfg.Cooldown = 0
	}
	if cfg.ConsecutiveFailures <= 0 {
		cfg.ConsecutiveFailures = defaultAlertConsecutiveFailures
	}
	return &Alerter{
		cfg: cfg,
		client: &http.Client{
			Timeout: cfg.Timeout,
		},
		nowFunc:  time.Now,
		lastSent: make(map[string]time.Time),
		sem:      make(chan struct{}, maxConcurrentAlertSends),
	}
}

// Config 返回生效的告警配置副本。
func (a *Alerter) Config() AlertConfig {
	if a == nil {
		return DefaultAlertConfig()
	}
	return a.cfg
}

// Enabled 返回是否已配置 Webhook URL。
func (a *Alerter) Enabled() bool {
	return a != nil && a.cfg.WebhookURL != ""
}

// SetLogger 覆盖告警器使用的结构化日志实例。
func (a *Alerter) SetLogger(logger *slog.Logger) {
	if a == nil {
		return
	}
	a.mu.Lock()
	a.logger = logger
	a.mu.Unlock()
}

func (a *Alerter) log() *slog.Logger {
	a.mu.Lock()
	l := a.logger
	a.mu.Unlock()
	if l != nil {
		return l
	}
	return slog.Default()
}

func (a *Alerter) now() time.Time {
	a.mu.Lock()
	fn := a.nowFunc
	a.mu.Unlock()
	if fn != nil {
		return fn()
	}
	return time.Now()
}

// ResetCooldown 清除指定事件的冷却记录（例如 worker 恢复上线后重置 worker_offline 冷却）。
func (a *Alerter) ResetCooldown(event string) {
	if a == nil {
		return
	}
	event = strings.TrimSpace(event)
	a.mu.Lock()
	delete(a.lastSent, event)
	a.mu.Unlock()
}

// Wait 等待所有已派发的异步 Webhook 请求完成（用于优雅停机或测试同步）。
func (a *Alerter) Wait() {
	if a == nil {
		return
	}
	a.wg.Wait()
}

// Notify 触发一次告警通知。
//
// 行为保证：
//   - 按 event 维度执行冷却去重，冷却窗口内重复事件直接抑制；
//   - WebhookURL 为空时静默降级为 slog.Warn，不发起网络请求；
//   - 网络发送在受限 goroutine 池中异步执行并带短超时，绝不阻塞调用方。
//
// 返回值表示本次告警是否成功进入异步 Webhook 发送队列（被冷却抑制、未配置 URL 或队列满时返回 false）。
func (a *Alerter) Notify(ctx context.Context, event, severity, title, message string, meta map[string]any) bool {
	if a == nil {
		return false
	}
	event = strings.TrimSpace(event)
	if event == "" {
		event = "alert"
	}
	severity = strings.TrimSpace(severity)
	if severity == "" {
		severity = "warn"
	}

	now := a.now()
	a.mu.Lock()
	if a.cfg.Cooldown > 0 {
		if last, ok := a.lastSent[event]; ok && now.Sub(last) < a.cfg.Cooldown {
			a.mu.Unlock()
			return false
		}
	}
	a.lastSent[event] = now
	a.mu.Unlock()

	if a.cfg.WebhookURL == "" {
		a.log().Warn("alert triggered (webhook disabled)",
			"event", event,
			"severity", severity,
			"title", title,
			"message", message,
			"meta", meta,
		)
		return false
	}

	body, err := buildAlertPayload(a.cfg.Format, event, severity, title, message, now, meta)
	if err != nil {
		a.log().Warn("marshal alert payload failed", "event", event, "error", err)
		return false
	}

	// 非阻塞获取异步发送槽位，防止极端风暴下 goroutine 无限增长。
	select {
	case a.sem <- struct{}{}:
	default:
		a.log().Warn("alert dropped: async send queue full", "event", event, "title", title)
		return false
	}

	baseCtx := context.Background()
	if ctx != nil {
		baseCtx = context.WithoutCancel(ctx)
	}

	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		defer func() { <-a.sem }()

		reqCtx, cancel := context.WithTimeout(baseCtx, a.cfg.Timeout)
		defer cancel()

		req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, a.cfg.WebhookURL, bytes.NewReader(body))
		if err != nil {
			a.log().Warn("build alert request failed", "event", event, "error", err)
			return
		}
		req.Header.Set("Content-Type", "application/json; charset=utf-8")

		resp, err := a.client.Do(req)
		if err != nil {
			a.log().Warn("send alert webhook failed", "event", event, "format", a.cfg.Format, "error", err)
			return
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))

		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			a.log().Warn("alert webhook returned non-2xx",
				"event", event,
				"format", a.cfg.Format,
				"status", resp.StatusCode,
			)
		}
	}()

	return true
}

func buildAlertPayload(format, event, severity, title, message string, ts time.Time, meta map[string]any) ([]byte, error) {
	switch normalizeAlertFormat(format) {
	case AlertFormatFeishu:
		payload := map[string]any{
			"msg_type": "text",
			"content": map[string]string{
				"text": formatAlertText(event, severity, title, message, ts, meta),
			},
		}
		return json.Marshal(payload)

	case AlertFormatWeCom:
		payload := map[string]any{
			"msgtype": "text",
			"text": map[string]string{
				"content": formatAlertText(event, severity, title, message, ts, meta),
			},
		}
		return json.Marshal(payload)

	default:
		payload := map[string]any{
			"event":     event,
			"severity":  severity,
			"title":     title,
			"message":   message,
			"timestamp": ts.UTC().Format(time.RFC3339),
		}
		if len(meta) > 0 {
			payload["meta"] = meta
		}
		return json.Marshal(payload)
	}
}

func formatAlertText(event, severity, title, message string, ts time.Time, meta map[string]any) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[%s] %s", strings.ToUpper(severity), title)
	if message != "" {
		b.WriteString("\n")
		b.WriteString(message)
	}
	fmt.Fprintf(&b, "\nevent=%s time=%s", event, ts.UTC().Format(time.RFC3339))
	if len(meta) > 0 {
		keys := make([]string, 0, len(meta))
		for k := range meta {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(&b, "\n%s=%v", k, meta[k])
		}
	}
	return b.String()
}

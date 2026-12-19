// Package notify 实现微信小程序订阅消息异步推送引擎、access_token 并发安全缓存与内容安全审核。
package notify

import (
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	ProviderSandbox = "sandbox"
	ProviderWeChat  = "wechat"

	SubStatusPending = "pending"
	SubStatusSent    = "sent"
	SubStatusFailed  = "failed"

	DefaultSandboxTemplateID = "sandbox_tpl_job_done"
	CodeContentUnsafe        = "CONTENT_UNSAFE"

	DefaultWeChatAPIBaseURL  = "https://api.weixin.qq.com"
	DefaultMiniProgramState  = "formal"
	DefaultSendTimeout       = 10 * time.Second
	DefaultMaxConcurrency    = 4
	DefaultModerationTimeout = 2500 * time.Millisecond
)

// Config 定义订阅消息推送与内容安全审核配置（对齐 docs/phase3-spec.md §2.1.3）。
type Config struct {
	Provider            string        // WECHAT_NOTIFY_PROVIDER: "sandbox"(默认) | "wechat"
	MPAppID             string        // WECHAT_MP_APP_ID（复用 Phase 2 环境变量）
	MPAppSecret         string        // WECHAT_MP_APP_SECRET（复用 Phase 2 环境变量）
	SubscribeTemplateID string        // WECHAT_SUBSCRIBE_TEMPLATE_ID（默认订阅模板 ID）
	MiniProgramState    string        // WECHAT_SUBSCRIBE_MP_STATE: "formal"(默认) | "trial" | "developer"
	SendTimeout         time.Duration // WECHAT_NOTIFY_TIMEOUT_MS（默认 10000ms）
	MaxConcurrency      int           // 最大并发推送协程数（默认 4）
	WeChatAPIBaseURL    string        // 默认 "https://api.weixin.qq.com"（测试可注入）

	// 内容安全配置
	ModerationEnabled    bool          // MODERATION_ENABLED（默认 true，本地敏感词过滤开关）
	ModerationExtraWords []string      // MODERATION_EXTRA_WORDS（逗号分隔动态补充词）
	WeChatMsgSecCheck    bool          // WECHAT_MSG_SEC_CHECK（默认 false）
	ModerationTimeout    time.Duration // MODERATION_TIMEOUT_MS（默认 2500ms）
	ModerationFailOpen   bool          // MODERATION_FAIL_OPEN（默认 true）
}

// ConfigFromEnv 从环境变量加载 notify 与内容安全配置（全部具备安全默认值）。
func ConfigFromEnv() Config {
	provider := strings.ToLower(strings.TrimSpace(os.Getenv("WECHAT_NOTIFY_PROVIDER")))
	if provider != ProviderWeChat {
		provider = ProviderSandbox
	}

	mpState := strings.ToLower(strings.TrimSpace(os.Getenv("WECHAT_SUBSCRIBE_MP_STATE")))
	switch mpState {
	case "formal", "trial", "developer":
	default:
		mpState = DefaultMiniProgramState
	}

	sendTimeoutMS := envPositiveInt("WECHAT_NOTIFY_TIMEOUT_MS", int(DefaultSendTimeout/time.Millisecond))
	maxConcurrency := envPositiveInt("WECHAT_NOTIFY_MAX_CONCURRENCY", DefaultMaxConcurrency)
	moderationTimeoutMS := envPositiveInt("MODERATION_TIMEOUT_MS", int(DefaultModerationTimeout/time.Millisecond))

	baseURL := strings.TrimRight(strings.TrimSpace(os.Getenv("WECHAT_API_BASE_URL")), "/")
	if baseURL == "" {
		baseURL = DefaultWeChatAPIBaseURL
	}

	return Config{
		Provider:             provider,
		MPAppID:              strings.TrimSpace(os.Getenv("WECHAT_MP_APP_ID")),
		MPAppSecret:          strings.TrimSpace(os.Getenv("WECHAT_MP_APP_SECRET")),
		SubscribeTemplateID:  strings.TrimSpace(os.Getenv("WECHAT_SUBSCRIBE_TEMPLATE_ID")),
		MiniProgramState:     mpState,
		SendTimeout:          time.Duration(sendTimeoutMS) * time.Millisecond,
		MaxConcurrency:       maxConcurrency,
		WeChatAPIBaseURL:     baseURL,
		ModerationEnabled:    envBool("MODERATION_ENABLED", true),
		ModerationExtraWords: parseCSVWords(os.Getenv("MODERATION_EXTRA_WORDS")),
		WeChatMsgSecCheck:    envBool("WECHAT_MSG_SEC_CHECK", false),
		ModerationTimeout:    time.Duration(moderationTimeoutMS) * time.Millisecond,
		ModerationFailOpen:   envBool("MODERATION_FAIL_OPEN", true),
	}
}

// EffectiveProvider 返回规范化后的推送通道名称（"sandbox" 或 "wechat"）。
func (c Config) EffectiveProvider() string {
	if strings.ToLower(strings.TrimSpace(c.Provider)) == ProviderWeChat {
		return ProviderWeChat
	}
	return ProviderSandbox
}

// EffectiveTemplateID 返回默认订阅模板 ID；sandbox 模式下未配置时回落 DefaultSandboxTemplateID。
func (c Config) EffectiveTemplateID() string {
	if id := strings.TrimSpace(c.SubscribeTemplateID); id != "" {
		return id
	}
	if c.EffectiveProvider() == ProviderSandbox {
		return DefaultSandboxTemplateID
	}
	return ""
}

// EffectiveMiniProgramState 返回合法的跳转小程序版本（默认 formal）。
func (c Config) EffectiveMiniProgramState() string {
	switch strings.ToLower(strings.TrimSpace(c.MiniProgramState)) {
	case "formal", "trial", "developer":
		return strings.ToLower(strings.TrimSpace(c.MiniProgramState))
	default:
		return DefaultMiniProgramState
	}
}

// EffectiveSendTimeout 返回单次推送 HTTP 超时时长。
func (c Config) EffectiveSendTimeout() time.Duration {
	if c.SendTimeout > 0 {
		return c.SendTimeout
	}
	return DefaultSendTimeout
}

// EffectiveMaxConcurrency 返回有界异步推送最大并发度。
func (c Config) EffectiveMaxConcurrency() int {
	if c.MaxConcurrency > 0 {
		return c.MaxConcurrency
	}
	return DefaultMaxConcurrency
}

// EffectiveWeChatAPIBaseURL 返回微信 API 基础地址。
func (c Config) EffectiveWeChatAPIBaseURL() string {
	if s := strings.TrimRight(strings.TrimSpace(c.WeChatAPIBaseURL), "/"); s != "" {
		return s
	}
	return DefaultWeChatAPIBaseURL
}

// EffectiveModerationTimeout 返回微信内容安全审核超时时长。
func (c Config) EffectiveModerationTimeout() time.Duration {
	if c.ModerationTimeout > 0 {
		return c.ModerationTimeout
	}
	return DefaultModerationTimeout
}

func envBool(key string, def bool) bool {
	raw := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	if raw == "" {
		return def
	}
	switch raw {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return def
	}
}

func envPositiveInt(key string, def int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return def
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v <= 0 {
		return def
	}
	return v
}

func parseCSVWords(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '，' || r == '\n' || r == '\r'
	})
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if w := strings.TrimSpace(p); w != "" {
			out = append(out, w)
		}
	}
	return out
}

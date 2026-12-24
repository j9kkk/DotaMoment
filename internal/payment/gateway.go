package payment

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"
)

const (
	defaultOrderTTL          = 30 * time.Minute
	defaultReconcileInterval = 60 * time.Second
	defaultSyncCooldown      = 3 * time.Second
	defaultWeChatBaseURL     = "https://api.mch.weixin.qq.com"
)

// SKUInfo 是 payment 层消费的商品 SKU 信息（与 billing.SKU 解耦）。
type SKUInfo struct {
	Code         string
	Kind         string // "credits" | "subscription"
	Name         string
	Description  string
	AmountFen    int
	Currency     string // "CNY"
	Credits      int
	PlanCode     string
	DurationDays int
	MonthlyQuota int
}

// CatalogProvider 提供 SKU 查询（Wave 2 注入 billing.PolicyEngine）。
type CatalogProvider interface {
	GetSKU(code string) (SKUInfo, bool)
}

// Fulfiller 在支付成功同一 SQLite 事务内发放积分或激活/续期月卡（Wave 2 注入 billing.Store）。
type Fulfiller interface {
	FulfillOrderTx(tx *sql.Tx, order *Order, sku SKUInfo) error
}

// RefundOutcome 描述管理员订单退款在同一事务内扣回积分与取消/缩减订阅的统计结果。
type RefundOutcome struct {
	ClawedBackCredits     int  `json:"clawed_back_credits"`
	SubscriptionCancelled bool `json:"subscription_cancelled"`
}

// Refunder 在管理员退款同一 SQLite 事务内执行积分安全扣回或订阅缩减/取消（可由 Fulfiller 同步实现）。
type Refunder interface {
	RefundOrderTx(tx *sql.Tx, order *Order, sku SKUInfo, operatorID, reason string) (RefundOutcome, error)
}

// CallerInfo 表示从请求解析出的调用方身份。
type CallerInfo struct {
	UserID        string
	Role          string // "user" | "admin"
	MPOpenID      string // 服务端 users.wechat_mp_openid，供 JSAPI 支付构建 payer.openid（绝不信任客户端传参）
	Authenticated bool
}

// IdentityProvider 从 HTTP 请求提取当前调用方（Wave 2 注入 auth 中间件读取函数）。
type IdentityProvider interface {
	Caller(r *http.Request) CallerInfo
}

// PrepayRequest 描述一次网关预下单请求。
type PrepayRequest struct {
	OrderNo     string
	Title       string
	AmountFen   int
	Currency    string
	Channel     string // "sandbox" | "native" | "jsapi"
	PayerOpenID string // 仅 JSAPI 使用，由服务端 CallerInfo.MPOpenID 注入
	NotifyURL   string
	ExpiresAt   time.Time
}

// PrepayResult 描述网关预下单返回结果。
type PrepayResult struct {
	Channel      string
	PayURL       string
	PrepayParams *JSAPIPrepayParams
}

// NotifyEvent 是网关验签并解密后的支付回调事件。
type NotifyEvent struct {
	EventID         string
	EventType       string
	OrderNo         string
	ProviderTradeNo string
	AppID           string
	MchID           string
	TradeState      string
	AmountFen       int
	Currency        string
	PaidAt          time.Time
	RawJSON         string
}

// QueryOrderResult 是网关主动查单结果。
type QueryOrderResult struct {
	OrderNo         string
	ProviderTradeNo string
	AppID           string
	MchID           string
	TradeState      string
	AmountFen       int
	Currency        string
	PaidAt          time.Time
	RawJSON         string
}

// Gateway 抽象可插拔支付通道（SandboxGateway / WeChatPayV3Gateway）。
type Gateway interface {
	Name() string // "sandbox" | "wechat_v3"
	CreatePrepay(ctx context.Context, req PrepayRequest) (*PrepayResult, error)
	VerifyAndParseNotify(r *http.Request, rawBody []byte) (*NotifyEvent, error)
	QueryOrder(ctx context.Context, orderNo string) (*QueryOrderResult, error)
}

// Config 汇总支付网关与订单服务配置。
type Config struct {
	Provider                 string // PAYMENT_PROVIDER: "sandbox" (默认) | "wechat_v3"
	PublicBaseURL            string // PUBLIC_BASE_URL
	WeChatMchID              string // WECHAT_PAY_MCH_ID
	WeChatAppID              string // WECHAT_PAY_APP_ID（通用回落 AppID）
	WeChatNativeAppID        string // WECHAT_PAY_NATIVE_APP_ID（空则回落 WECHAT_PAY_APP_ID）
	WeChatJSAPIAppID         string // WECHAT_PAY_JSAPI_APP_ID（空则回落 WECHAT_MP_APP_ID，再回落 WECHAT_PAY_APP_ID）
	WeChatMPAppID            string // WECHAT_MP_APP_ID（微信小程序 AppID，作为 JSAPI AppID 次级回落）
	WeChatMchSerialNo        string // WECHAT_PAY_MCH_SERIAL_NO
	WeChatPrivateKeyPEM      string // WECHAT_PAY_PRIVATE_KEY_PEM
	WeChatPrivateKeyPath     string // WECHAT_PAY_PRIVATE_KEY_PATH
	WeChatAPIV3Key           string // WECHAT_PAY_API_V3_KEY (严格 32 字节)
	WeChatPlatformSerialNo   string // WECHAT_PAY_PLATFORM_SERIAL_NO
	WeChatPlatformPubKeyPEM  string // WECHAT_PAY_PLATFORM_PUBLIC_KEY_PEM
	WeChatPlatformPubKeyPath string // WECHAT_PAY_PLATFORM_PUBLIC_KEY_PATH
	WeChatNotifyURL          string // WECHAT_PAY_NOTIFY_URL
	WeChatBaseURL            string // WECHAT_PAY_BASE_URL

	OrderTTL          time.Duration // 默认 30m
	ReconcileInterval time.Duration // 默认 60s
	SyncCooldown      time.Duration // 默认 3s

	HTTPClient *http.Client     // 可选，单测注入
	NowFunc    func() time.Time // 可选，单测注入时钟
}

// ConfigFromEnv 从环境变量加载支付配置（全部含安全默认值）。
func ConfigFromEnv() Config {
	provider := strings.ToLower(strings.TrimSpace(os.Getenv("PAYMENT_PROVIDER")))
	if provider == "" {
		provider = ProviderSandbox
	}
	publicBase := strings.TrimRight(strings.TrimSpace(os.Getenv("PUBLIC_BASE_URL")), "/")
	notifyURL := strings.TrimSpace(os.Getenv("WECHAT_PAY_NOTIFY_URL"))
	if notifyURL == "" && publicBase != "" {
		notifyURL = publicBase + "/api/billing/webhooks/wechat"
	}
	baseURL := strings.TrimRight(strings.TrimSpace(os.Getenv("WECHAT_PAY_BASE_URL")), "/")
	if baseURL == "" {
		baseURL = defaultWeChatBaseURL
	}
	appID := strings.TrimSpace(os.Getenv("WECHAT_PAY_APP_ID"))
	mpAppID := strings.TrimSpace(os.Getenv("WECHAT_MP_APP_ID"))
	nativeAppID := strings.TrimSpace(os.Getenv("WECHAT_PAY_NATIVE_APP_ID"))
	if nativeAppID == "" {
		nativeAppID = appID
	}
	jsapiAppID := strings.TrimSpace(os.Getenv("WECHAT_PAY_JSAPI_APP_ID"))
	if jsapiAppID == "" {
		jsapiAppID = mpAppID
	}
	if jsapiAppID == "" {
		jsapiAppID = appID
	}

	return Config{
		Provider:                 provider,
		PublicBaseURL:            publicBase,
		WeChatMchID:              strings.TrimSpace(os.Getenv("WECHAT_PAY_MCH_ID")),
		WeChatAppID:              appID,
		WeChatNativeAppID:        nativeAppID,
		WeChatJSAPIAppID:         jsapiAppID,
		WeChatMPAppID:            mpAppID,
		WeChatMchSerialNo:        strings.TrimSpace(os.Getenv("WECHAT_PAY_MCH_SERIAL_NO")),
		WeChatPrivateKeyPEM:      os.Getenv("WECHAT_PAY_PRIVATE_KEY_PEM"),
		WeChatPrivateKeyPath:     strings.TrimSpace(os.Getenv("WECHAT_PAY_PRIVATE_KEY_PATH")),
		WeChatAPIV3Key:           strings.TrimSpace(os.Getenv("WECHAT_PAY_API_V3_KEY")),
		WeChatPlatformSerialNo:   strings.TrimSpace(os.Getenv("WECHAT_PAY_PLATFORM_SERIAL_NO")),
		WeChatPlatformPubKeyPEM:  os.Getenv("WECHAT_PAY_PLATFORM_PUBLIC_KEY_PEM"),
		WeChatPlatformPubKeyPath: strings.TrimSpace(os.Getenv("WECHAT_PAY_PLATFORM_PUBLIC_KEY_PATH")),
		WeChatNotifyURL:          notifyURL,
		WeChatBaseURL:            baseURL,
		OrderTTL:                 defaultOrderTTL,
		ReconcileInterval:        defaultReconcileInterval,
		SyncCooldown:             defaultSyncCooldown,
	}
}

// NewGateway 根据配置创建对应的支付网关；wechat_v3 严格执行 fail-closed 校验。
func NewGateway(cfg Config) (Gateway, error) {
	provider := strings.ToLower(strings.TrimSpace(cfg.Provider))
	if provider == "" {
		provider = ProviderSandbox
	}
	switch provider {
	case ProviderSandbox:
		return NewSandboxGateway(), nil
	case ProviderWeChatV3:
		return NewWeChatPayV3Gateway(cfg)
	default:
		return nil, fmt.Errorf("unsupported payment provider: %q", cfg.Provider)
	}
}

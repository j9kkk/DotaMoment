// Package watcher 提供创作者月卡赛后自动监测、高光对局判定与低 QPS 错峰后台巡检。
// 本包仅依赖 Go 标准库，零内部包循环依赖，供控制面通过消费者接口装配。
package watcher

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultLocalOwnerID      = "local_default"
	DefaultMinKills             = 10
	MinAllowedKills             = 5
	MaxAllowedKills             = 30
	DefaultAutoRenderDailyLimit = 2
	MinAutoRenderDailyLimit     = 1
	MaxAutoRenderDailyLimit     = 5
	StatusUnread                = "unread"
	StatusDismissed          = "dismissed"
	StatusRendered           = "rendered"
	CodeSubscriptionRequired = "SUBSCRIPTION_REQUIRED"
	CodeWatchNotConfigured   = "WATCH_NOT_CONFIGURED"
	CodeSteamBindRequired    = "STEAM_BIND_REQUIRED"
	CodeWatcherDisabled      = "WATCHER_DISABLED"
	CodeRateLimited          = "RATE_LIMITED"

	defaultIntervalSec     = 300
	defaultStaggerMS       = 1500
	defaultMaxPerTick      = 20
	defaultManualCooldownS = 60
)

var (
	ErrRateLimited        = errors.New("watcher: upstream rate limited")
	ErrWatchNotConfigured = errors.New("watcher: watch config not found")
	ErrAlertNotFound      = errors.New("watcher: alert not found")
	ErrAlertForbidden     = errors.New("watcher: alert access forbidden")
)

// CallerInfo 描述调用方身份上下文（由控制面 auth 适配器填充）。
type CallerInfo struct {
	UserID        string
	Role          string // "user" | "admin"
	Steam32ID     int64
	Authenticated bool
}

// IdentityProvider 从 HTTP 请求中提取调用方身份。
type IdentityProvider interface {
	Caller(r *http.Request) CallerInfo
}

// EntitlementChecker 校验用户是否拥有有效的创作者月卡/季卡或管理员监测权益。
type EntitlementChecker interface {
	HasCreatorSubscription(userID string) (bool, error)
}

// RecentMatch 是上游对局列表（如 OpenDota recentMatches）的精简视图。
type RecentMatch struct {
	MatchID       int64
	HeroID        int
	HeroCN        string
	Win           bool
	Kills         int
	Deaths        int
	Assists       int
	Duration      int
	StartTime     int64
	ReplayExpired bool
}

// MatchFetcher 抽象上游最近对局拉取器（避免 internal/watcher 导入 internal/replay）。
type MatchFetcher interface {
	RecentMatches(ctx context.Context, steam32ID int64) ([]RecentMatch, error)
}

// AutoRenderRequest 描述赛后自动入队渲染任务的参数。
type AutoRenderRequest struct {
	UserID    string
	Steam32ID int64
	MatchID   int64
	HeroCN    string
}

// AutoRenderer 抽象创作者月卡赛后自动入队渲染能力（仅消耗月卡额度，绝不扣付费积分）。
type AutoRenderer interface {
	EnqueueAutoRender(ctx context.Context, req AutoRenderRequest) (jobID string, err error)
}

// AlertNotifyEvent 描述新发现高光局或自动入队后的触达通知事件。
type AlertNotifyEvent struct {
	UserID       string
	Alert        WatchAlert
	NotifyWeChat bool
	EmailNotify  bool
	AutoJobID    string
}

// AlertNotifier 抽象赛后高光提醒的微信/邮件触达发送器。
type AlertNotifier interface {
	NotifyAlert(ctx context.Context, ev AlertNotifyEvent) error
}

// Config 控制赛后自动监测的后台轮询频率、错峰间隔与手动检测冷却期。
type Config struct {
	Enabled             bool // WATCHER_ENABLED（默认 false）
	AuthEnabled         bool
	Interval            time.Duration // WATCHER_INTERVAL_SEC（默认 300s）
	Stagger             time.Duration // WATCHER_STAGGER_MS（默认 1500ms）
	MaxPerTick          int           // WATCHER_MAX_PER_TICK（默认 20）
	ManualCheckCooldown time.Duration // 默认 60s（测试可注入 0 或短值）
	NowFunc             func() time.Time
}

// ConfigFromEnv 从环境变量加载赛后自动监测配置（对齐 docs/phase4-spec.md §3.4）。
func ConfigFromEnv(authEnabled bool) Config {
	return Config{
		Enabled:             envBool("WATCHER_ENABLED", false),
		AuthEnabled:         authEnabled,
		Interval:            time.Duration(envIntPositive("WATCHER_INTERVAL_SEC", defaultIntervalSec)) * time.Second,
		Stagger:             time.Duration(envIntNonNeg("WATCHER_STAGGER_MS", defaultStaggerMS)) * time.Millisecond,
		MaxPerTick:          envIntPositive("WATCHER_MAX_PER_TICK", defaultMaxPerTick),
		ManualCheckCooldown: time.Duration(defaultManualCooldownS) * time.Second,
		NowFunc:             time.Now,
	}
}

func normalizeConfig(cfg Config) Config {
	if cfg.Interval <= 0 {
		cfg.Interval = time.Duration(defaultIntervalSec) * time.Second
	}
	if cfg.Stagger < 0 {
		cfg.Stagger = 0
	}
	if cfg.MaxPerTick <= 0 {
		cfg.MaxPerTick = defaultMaxPerTick
	}
	if cfg.ManualCheckCooldown < 0 {
		cfg.ManualCheckCooldown = 0
	}
	if cfg.NowFunc == nil {
		cfg.NowFunc = time.Now
	}
	return cfg
}

func envBool(key string, def bool) bool {
	raw := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	switch raw {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return def
	}
}

func envIntPositive(key string, def int) int {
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

func envIntNonNeg(key string, def int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return def
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v < 0 {
		return def
	}
	return v
}

// Package creator 提供创作者模板预设管理、三端爆款发布文案引擎与纯 Go 剪映 Pro 草稿包导出。
// 本包仅依赖 Go 标准库，零内部包循环依赖，供控制面通过消费者接口装配。
package creator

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
	MaxPresetsPerUser        = 10
	DefaultMaxBundleBytes    = 256 << 20 // 256 MiB
	CodeSubscriptionRequired = "SUBSCRIPTION_REQUIRED"
	CodePresetLimitExceeded  = "PRESET_LIMIT_EXCEEDED"
	CodeJobNotDone           = "JOB_NOT_DONE"
	CodeContentUnsafe        = "CONTENT_UNSAFE"
)

// CallerInfo 描述 HTTP 请求调用方身份上下文（由控制面 auth 适配器填充）。
type CallerInfo struct {
	UserID        string
	Role          string // "user" | "admin"
	MPOpenID      string
	Authenticated bool
}

// IdentityProvider 从 HTTP 请求中提取调用方身份。
type IdentityProvider interface {
	Caller(r *http.Request) CallerInfo
}

// EntitlementChecker 校验用户是否拥有有效的创作者月卡/季卡订阅权益。
type EntitlementChecker interface {
	HasCreatorSubscription(userID string) (bool, error)
}

// TextModerator 在持久化预设 custom_tag 前执行内容安全审核（绝不在 SQLite 事务内调用）。
type TextModerator interface {
	CheckText(ctx context.Context, text, mpOpenID string) (allowed bool, message string)
}

// KeyEventSnapshot 是单段高光内部关键时刻的只读快照，供剪映草稿高光打点标记使用。
type KeyEventSnapshot struct {
	Sec    float64
	Type   string
	Target string
	Role   string
	Detail string
	Desc   string
}

// ClipSnapshot 是单段高光片段的只读快照，供发布文案与剪映草稿时间轴生成使用。
type ClipSnapshot struct {
	ID        string
	Type      string
	Label     string
	LabelCN   string
	Summary   string
	StartSec  float64
	EndSec    float64
	Score     int
	KeyEvents []KeyEventSnapshot
}

// JobSnapshot 是单个任务的只读快照，供 publish-kit 与 jianying-draft 使用。
type JobSnapshot struct {
	JobID          string
	UserID         string
	IsShareVisitor bool // true 表示经由 share_token 访问他人任务（此时 jianying_eligible 必为 false）
	MatchID        int64
	Steam32ID      int64
	TemplateID     string
	Aspect         string // "16:9" | "9:16"
	Width          int
	Height         int
	FPS            int
	Status         string
	HeroName       string
	HeroCN         string
	Kills          int
	Deaths         int
	Assists        int
	Win            *bool
	CustomTag      string
	CoverURL       string
	PosterURL      string
	ShareURL       string
	Clips          []ClipSnapshot
	ClipsDir       string // 本地 data/clips/{match}_{steam32} 目录绝对路径
}

var (
	ErrJobNotFound     = errors.New("creator: job not found")
	ErrJobForbidden    = errors.New("creator: job access forbidden")
	ErrPresetNotFound  = errors.New("creator: preset not found")
	ErrPresetLimit     = errors.New("creator: preset limit exceeded")
	ErrPresetForbidden = errors.New("creator: preset access forbidden")
)

// JobLookup 抽象任务只读查询与权限校验（避免 internal/creator 导入 internal/jobs）。
type JobLookup interface {
	// GetJobForRead 校验读取权限（用于 publish-kit，允许 share_token）。
	GetJobForRead(r *http.Request, jobID string) (*JobSnapshot, error)
	// GetJobForOwner 校验归属权限（用于 jianying-draft，仅允许归属者或管理员，不接受 share_token）。
	GetJobForOwner(r *http.Request, jobID string) (*JobSnapshot, error)
}

// Config 控制创作者交付套件的鉴权开关与剪映草稿包体积上限。
type Config struct {
	AuthEnabled    bool
	MaxBundleBytes int64 // 默认 256 MiB（JIANYING_MAX_BUNDLE_MIB）
}

// ConfigFromEnv 从环境变量加载创作者套件配置（JIANYING_MAX_BUNDLE_MIB 默认 256）。
func ConfigFromEnv(authEnabled bool) Config {
	maxBytes := int64(DefaultMaxBundleBytes)
	if raw := strings.TrimSpace(os.Getenv("JIANYING_MAX_BUNDLE_MIB")); raw != "" {
		if mib, err := strconv.ParseInt(raw, 10, 64); err == nil && mib > 0 {
			maxBytes = mib << 20
		}
	}
	return Config{
		AuthEnabled:    authEnabled,
		MaxBundleBytes: maxBytes,
	}
}

// CreatorPreset 表示用户保存的一套创作者渲染模板组合预设。
type CreatorPreset struct {
	PresetID    string    `json:"preset_id"`
	UserID      string    `json:"user_id"`
	Name        string    `json:"name"`
	TemplateIDs []string  `json:"template_ids"`
	Quality     string    `json:"quality"`
	BGM         string    `json:"bgm"`
	Watermark   *bool     `json:"watermark"`
	ShowCallout *bool     `json:"show_callout,omitempty"`
	CustomTag   string    `json:"custom_tag"`
	IsDefault   bool      `json:"is_default"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// PlatformCopy 表示面向单个内容平台定制的发布文案。
type PlatformCopy struct {
	Platform     string   `json:"platform"`
	PlatformName string   `json:"platform_name"`
	Title        string   `json:"title"`
	Description  string   `json:"description"`
	Hashtags     []string `json:"hashtags"`
	FullText     string   `json:"full_text"`
}

// PublishKitPlatforms 聚合抖音、B 站与微信三端发布文案。
type PublishKitPlatforms struct {
	Douyin   PlatformCopy `json:"douyin"`
	Bilibili PlatformCopy `json:"bilibili"`
	WeChat   PlatformCopy `json:"wechat"`
}

// PublishKitResponse 是 GET /api/jobs/{id}/publish-kit 的冻结响应结构。
type PublishKitResponse struct {
	JobID            string              `json:"job_id"`
	MatchID          int64               `json:"match_id"`
	HeroCN           string              `json:"hero_cn"`
	KDA              string              `json:"kda"`
	TopHighlightCN   string              `json:"top_highlight_cn"`
	CoverURL         string              `json:"cover_url"`
	PosterURL        string              `json:"poster_url"`
	ShareURL         string              `json:"share_url"`
	JianyingEligible bool                `json:"jianying_eligible"`
	JianyingDraftURL string              `json:"jianying_draft_url"`
	Platforms        PublishKitPlatforms `json:"platforms"`
}

// Package analytics 提供轻量转化漏斗埋点摄取、服务端权威事件落库、过期清理与管理后台漏斗聚合查询。
package analytics

import (
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	SourceWeb         = "web"
	SourceMiniprogram = "miniprogram"
	SourceShare       = "share"

	// 客户端允许上报的事件白名单（12 项）
	EventPageView           = "page_view"
	EventRecentLookup       = "recent_lookup"
	EventTemplatePreview    = "template_preview"
	EventSubscribePrompt    = "subscribe_prompt"
	EventSubscribeAccept    = "subscribe_accept"
	EventShareOpen          = "share_open"
	EventShareCTAClick      = "share_cta_click"
	EventSaveAlbum          = "save_album"
	EventShowcaseOpen       = "showcase_open"
	EventShowcaseCloneClick = "showcase_clone_click"
	EventPromoRedeem        = "promo_redeem"
	EventPosterDownload     = "poster_download"

	// 服务端权威事件（仅 RecordServerEvent 可写入，客户端上报一律 400 INVALID_EVENT 拒绝）
	EventJobSubmit = "job_submit"
	EventJobDone   = "job_done"
	EventRegister  = "register"
	EventOrderPaid = "order_paid"

	MaxBatchSize         = 20
	MaxMetaBytes         = 2048
	DefaultRetentionDays = 90
	DefaultPruneInterval = 6 * time.Hour

	CodeInvalidEvent = "INVALID_EVENT"
	CodeMetaTooLarge = "META_TOO_LARGE"
)

// Config 控制埋点数据保留策略与后台清理周期（对齐 docs/phase3-spec.md §2.2.3）。
type Config struct {
	RetentionDays int           // ANALYTICS_RETENTION_DAYS（默认 90，0 表示不自动清理）
	PruneInterval time.Duration // 后台清理周期（默认 6h）
	NowFunc       func() time.Time
}

// ConfigFromEnv 从环境变量加载埋点存储配置。
func ConfigFromEnv() Config {
	retentionDays := DefaultRetentionDays
	if raw := strings.TrimSpace(os.Getenv("ANALYTICS_RETENTION_DAYS")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v >= 0 {
			retentionDays = v
		}
	}
	return Config{
		RetentionDays: retentionDays,
		PruneInterval: DefaultPruneInterval,
		NowFunc:       time.Now,
	}
}

// IsClientAllowedEvent 判断事件名是否属于客户端允许上报的 12 项白名单。
func IsClientAllowedEvent(name string) bool {
	switch name {
	case EventPageView,
		EventRecentLookup,
		EventTemplatePreview,
		EventSubscribePrompt,
		EventSubscribeAccept,
		EventShareOpen,
		EventShareCTAClick,
		EventSaveAlbum,
		EventShowcaseOpen,
		EventShowcaseCloneClick,
		EventPromoRedeem,
		EventPosterDownload:
		return true
	default:
		return false
	}
}

// IsValidSource 判断渠道来源是否合法（web / miniprogram / share）。
func IsValidSource(src string) bool {
	switch src {
	case SourceWeb, SourceMiniprogram, SourceShare:
		return true
	default:
		return false
	}
}

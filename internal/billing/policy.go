// Package billing 实现服务端权威权益裁决、原子积分账本、创作者订阅月卡与邀请首单返点。
package billing

import (
	"fmt"
	"math"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/j9kkk/dotamoment/internal/auth"
)

const (
	PlanOpen       = "open"
	PlanGuest      = "guest"
	PlanCredits    = "credits"
	PlanCreatorSub = "creator_sub"
	PlanAdmin      = "admin"

	BillingModeNone       = "none"
	BillingModeGuestQuota = "guest_quota"
	BillingModeSubQuota   = "sub_quota"
	BillingModeCredits    = "credits"

	PriorityGuest      = 0
	PriorityCredits    = 5
	PriorityCreatorSub = 10
	PriorityAdmin      = 10

	DenialFeatureRequiresLogin = "FEATURE_REQUIRES_LOGIN"
	DenialGuestQuotaExceeded   = "GUEST_QUOTA_EXCEEDED"
	DenialInsufficientCredits  = "INSUFFICIENT_CREDITS"

	SKUKindCredits      = "credits"
	SKUKindSubscription = "subscription"

	PlanCodeCreatorMonthly   = "creator_monthly"
	PlanCodeCreatorQuarterly = "creator_quarterly"
	PlanCodeCreatorTrial     = "creator_trial"

	SubStatusActive    = "active"
	SubStatusExpired   = "expired"
	SubStatusCancelled = "cancelled"

	ClipSourceCustom  = "custom"
	ClipSourcePreview = "preview"

	// PreviewDurationGraceSec 是预览选片允许超出对局时长的宽限秒数（与高光分析结束缓冲一致）。
	PreviewDurationGraceSec = 30.0

	defaultBaseRenderCredits      = 10
	defaultMasterReuseCredits     = 3
	defaultPremiumTemplateCredits = 2
	defaultQualityHighCredits     = 5
	defaultNoWatermarkCredits     = 3
	defaultCustomTagCredits       = 3
	defaultCustomClipsCredits     = 5
	defaultSignupBonusCredits     = 20
	defaultReferralInviterCredits        = 20
	defaultReferralInviteeCredits        = 10
	defaultReferralMilestone3Credits     = 30
	defaultReferralMilestone10TrialDays  = 7
	defaultReferralMilestone10TrialQuota = 10

	subRollingCycle = 30 * 24 * time.Hour
)

// ClipTimeRange 描述单段自定义/预览片段的时间边界（游戏内秒数）。
type ClipTimeRange struct {
	StartSec float64 `json:"start_sec"`
	EndSec   float64 `json:"end_sec"`
}

// MatchPreviewMeta 描述有效对局高光预览缓存的校验元数据（供估价与下单共享）。
type MatchPreviewMeta struct {
	Valid            bool
	MatchDurationSec float64
}

// ResolveEffectiveClipSource 是 /api/billing/estimate 与 POST /api/jobs、/api/jobs/batch
// 共享的 clip_source 服务端防伪造与边界校验内核：
//   - 无自定义片段时返回 ""；
//   - 非 "preview" 时原样返回；
//   - clip_source == "preview" 时，要求 matchID/steam32ID 合法、命中有效预览缓存，
//     且全部片段满足有限数字、0 <= StartSec < EndSec，并在 MatchDurationSec > 0 时满足 EndSec <= MatchDurationSec + 30.0；
//     任意条件不满足均降级为 "custom"。
//
// 当 lookup 与 legacyHasPreview 均为 nil（仅独立单测未注入存储依赖）时，保持兼容直通 "preview"（仍校验片段时间边界）。
func ResolveEffectiveClipSource(
	matchID, steam32ID int64,
	clipSource string,
	clips []ClipTimeRange,
	lookup func(matchID, steam32ID int64) (MatchPreviewMeta, bool),
	legacyHasPreview func(matchID, steam32ID int64) bool,
) string {
	if len(clips) == 0 {
		return ""
	}
	cs := strings.TrimSpace(clipSource)
	if cs != ClipSourcePreview {
		return cs
	}

	var maxDur float64
	if lookup != nil {
		if matchID <= 0 || steam32ID <= 0 {
			return ClipSourceCustom
		}
		meta, ok := lookup(matchID, steam32ID)
		if !ok || !meta.Valid {
			return ClipSourceCustom
		}
		maxDur = meta.MatchDurationSec
	} else if legacyHasPreview != nil {
		if matchID <= 0 || steam32ID <= 0 || !legacyHasPreview(matchID, steam32ID) {
			return ClipSourceCustom
		}
	}

	for _, c := range clips {
		if math.IsNaN(c.StartSec) || math.IsInf(c.StartSec, 0) ||
			math.IsNaN(c.EndSec) || math.IsInf(c.EndSec, 0) {
			return ClipSourceCustom
		}
		if c.StartSec < 0 || c.StartSec >= c.EndSec {
			return ClipSourceCustom
		}
		if maxDur > 0 && c.EndSec > maxDur+PreviewDurationGraceSec {
			return ClipSourceCustom
		}
	}
	return ClipSourcePreview
}

// APIError 表示前后端统一的错误响应体（见 phase2-spec §2.5.1）。
type APIError struct {
	Error            string          `json:"error"`
	Code             string          `json:"code,omitempty"`
	RequiredCredits  int             `json:"required_credits,omitempty"`
	AvailableCredits int             `json:"available_credits,omitempty"`
	Decision         *PolicyDecision `json:"decision,omitempty"`
}

// TemplatePricing 表示由模板目录（internal/templatespec）解析出的单模板计费元数据。
type TemplatePricing struct {
	IsPremium    bool
	ExtraCredits int
}

// PricingConfig 控制积分定价、赠礼与全局紧急限免开关。
// 模板的高级属性与加价由模板目录（templates/*/template.yaml 的 tier / extra_credits）唯一声明，
// 不再在计费层硬编码模板 ID（见 D-10）。
type PricingConfig struct {
	BaseRenderCredits             int
	MasterReuseCredits            int
	PremiumTemplateCredits        int
	QualityHighCredits            int
	NoWatermarkCredits            int
	CustomTagCredits              int
	CustomClipsCredits            int
	SignupBonusCredits            int
	ReferralInviterCredits        int
	ReferralInviteeCredits        int
	ReferralMilestone3Credits     int
	ReferralMilestone10TrialDays  int
	ReferralMilestone10TrialQuota int
	FreeAllTemplates              bool     // 单一紧急全局开关（FREE_ALL_TEMPLATES=1）：所有模板临时免费
	PremiumTemplateIDs            []string // 仅作未注入模板目录时的单测兼容占位，生产由 templatespec 驱动
}

// DefaultPricingConfig 返回默认定价基线配置。
func DefaultPricingConfig() PricingConfig {
	return PricingConfig{
		BaseRenderCredits:             defaultBaseRenderCredits,
		MasterReuseCredits:            defaultMasterReuseCredits,
		PremiumTemplateCredits:        defaultPremiumTemplateCredits,
		QualityHighCredits:            defaultQualityHighCredits,
		NoWatermarkCredits:            defaultNoWatermarkCredits,
		CustomTagCredits:              defaultCustomTagCredits,
		CustomClipsCredits:            defaultCustomClipsCredits,
		SignupBonusCredits:            defaultSignupBonusCredits,
		ReferralInviterCredits:        defaultReferralInviterCredits,
		ReferralInviteeCredits:        defaultReferralInviteeCredits,
		ReferralMilestone3Credits:     defaultReferralMilestone3Credits,
		ReferralMilestone10TrialDays:  defaultReferralMilestone10TrialDays,
		ReferralMilestone10TrialQuota: defaultReferralMilestone10TrialQuota,
		FreeAllTemplates:              false,
		PremiumTemplateIDs:            []string{},
	}
}

func envBoolFlag(key string) bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	return v == "1" || v == "true" || v == "yes" || v == "on"
}

// PricingConfigFromEnv 从环境变量加载定价配置（缺失时回落安全默认值）。
func PricingConfigFromEnv() PricingConfig {
	def := DefaultPricingConfig()
	return PricingConfig{
		BaseRenderCredits:             envIntNonNeg("PRICE_BASE_RENDER", def.BaseRenderCredits),
		MasterReuseCredits:            envIntNonNeg("PRICE_MASTER_REUSE", def.MasterReuseCredits),
		PremiumTemplateCredits:        envIntNonNeg("PRICE_PREMIUM_TEMPLATE", def.PremiumTemplateCredits),
		QualityHighCredits:            envIntNonNeg("PRICE_QUALITY_HIGH", def.QualityHighCredits),
		NoWatermarkCredits:            envIntNonNeg("PRICE_NO_WATERMARK", def.NoWatermarkCredits),
		CustomTagCredits:              envIntNonNeg("PRICE_CUSTOM_TAG", def.CustomTagCredits),
		CustomClipsCredits:            envIntNonNeg("PRICE_CUSTOM_CLIPS", def.CustomClipsCredits),
		SignupBonusCredits:            envIntNonNeg("SIGNUP_BONUS_CREDITS", def.SignupBonusCredits),
		ReferralInviterCredits:        envIntNonNeg("REFERRAL_REWARD_INVITER", def.ReferralInviterCredits),
		ReferralInviteeCredits:        envIntNonNeg("REFERRAL_REWARD_INVITEE", def.ReferralInviteeCredits),
		ReferralMilestone3Credits:     envIntNonNeg("REFERRAL_MILESTONE_3_CREDITS", def.ReferralMilestone3Credits),
		ReferralMilestone10TrialDays:  envIntNonNeg("REFERRAL_MILESTONE_10_TRIAL_DAYS", def.ReferralMilestone10TrialDays),
		ReferralMilestone10TrialQuota: envIntNonNeg("REFERRAL_MILESTONE_10_TRIAL_QUOTA", def.ReferralMilestone10TrialQuota),
		FreeAllTemplates:              envBoolFlag("FREE_ALL_TEMPLATES"),
		PremiumTemplateIDs:            []string{},
	}
}

// PricingSummary 是 GET /api/billing/plans 返回的计费摘要（见 phase2-spec §2.5.4）。
type PricingSummary struct {
	BaseRenderCredits      int      `json:"base_render_credits"`
	MasterReuseCredits     int      `json:"master_reuse_credits"`
	PremiumTemplateCredits int      `json:"premium_template_credits"`
	QualityHighCredits     int      `json:"quality_high_credits"`
	NoWatermarkCredits     int      `json:"no_watermark_credits"`
	CustomTagCredits       int      `json:"custom_tag_credits"`
	CustomClipsCredits     int      `json:"custom_clips_credits"`
	SignupBonusCredits     int      `json:"signup_bonus_credits"`
	ReferralInviterCredits int      `json:"referral_inviter_credits"`
	ReferralInviteeCredits int      `json:"referral_invitee_credits"`
	PremiumTemplateIDs     []string `json:"premium_template_ids"`
}

// Summary 返回对外展示的定价摘要。
func (c PricingConfig) Summary() PricingSummary {
	ids := make([]string, len(c.PremiumTemplateIDs))
	copy(ids, c.PremiumTemplateIDs)
	return PricingSummary{
		BaseRenderCredits:      c.BaseRenderCredits,
		MasterReuseCredits:     c.MasterReuseCredits,
		PremiumTemplateCredits: c.PremiumTemplateCredits,
		QualityHighCredits:     c.QualityHighCredits,
		NoWatermarkCredits:     c.NoWatermarkCredits,
		CustomTagCredits:       c.CustomTagCredits,
		CustomClipsCredits:     c.CustomClipsCredits,
		SignupBonusCredits:     c.SignupBonusCredits,
		ReferralInviterCredits: c.ReferralInviterCredits,
		ReferralInviteeCredits: c.ReferralInviteeCredits,
		PremiumTemplateIDs:     ids,
	}
}

// SKU 描述可售积分包或订阅月卡/季卡商品（见 phase2-spec §2.5.4）。
type SKU struct {
	Code         string `json:"sku"`
	Kind         string `json:"kind"` // "credits" | "subscription"
	Name         string `json:"name"`
	Description  string `json:"description"`
	AmountFen    int    `json:"amount_fen"`
	Currency     string `json:"currency"`          // "CNY"
	Credits      int    `json:"credits,omitempty"` // 积分包到账积分或订阅额外赠积分
	PlanCode     string `json:"plan_code,omitempty"`
	DurationDays int    `json:"duration_days,omitempty"`
	MonthlyQuota int    `json:"monthly_quota,omitempty"`
	Badge        string `json:"badge,omitempty"`
}

// Subscription 表示用户的创作者月卡/季卡订阅视图（见 phase2-spec §2.5.3）。
type Subscription struct {
	ID             string    `json:"subscription_id"`
	UserID         string    `json:"user_id"`
	PlanCode       string    `json:"plan_code"` // "creator_monthly" | "creator_quarterly"
	Status         string    `json:"status"`    // "active" | "expired" | "cancelled"
	StartedAt      time.Time `json:"started_at"`
	ExpiresAt      time.Time `json:"expires_at"`
	MonthlyQuota   int       `json:"monthly_quota"`
	UsedQuota      int       `json:"used_quota"`
	QuotaRemaining int       `json:"quota_remaining"` // max(0, MonthlyQuota - UsedQuota)
	QuotaResetAt   time.Time `json:"quota_reset_at"`
	SourceOrderNo  string    `json:"source_order_no,omitempty"`
}

// IsActive 判断订阅在 now 时刻是否处于有效期内。
func (s *Subscription) IsActive(now time.Time) bool {
	if s == nil || s.Status != SubStatusActive {
		return false
	}
	return now.Before(s.ExpiresAt)
}

// EffectiveAt 按 30 天滚动周期推导 now 时刻的订阅视图（不修改原对象）。
func (s *Subscription) EffectiveAt(now time.Time) *Subscription {
	if s == nil {
		return nil
	}
	cp := *s
	if cp.Status == SubStatusActive && now.Before(cp.ExpiresAt) {
		if !cp.QuotaResetAt.IsZero() && !now.Before(cp.QuotaResetAt) {
			cp.UsedQuota = 0
			cp.QuotaResetAt = advanceQuotaResetAt(cp.QuotaResetAt, now, cp.ExpiresAt)
		}
	}
	rem := cp.MonthlyQuota - cp.UsedQuota
	if rem < 0 {
		rem = 0
	}
	cp.QuotaRemaining = rem
	return &cp
}

func advanceQuotaResetAt(resetAt, now, expiresAt time.Time) time.Time {
	cur := resetAt
	for !cur.After(now) {
		cur = cur.Add(subRollingCycle)
		if !cur.Before(expiresAt) {
			return expiresAt
		}
	}
	if cur.After(expiresAt) {
		return expiresAt
	}
	return cur
}

// PolicyInput 是 EvaluatePolicy 的输入上下文（见 phase2-spec §2.2.4）。
type PolicyInput struct {
	AuthEnabled   bool
	Identity      auth.Identity
	Subscription  *Subscription // 有效期内订阅，无则为 nil
	Balance       int           // 当前可用积分
	GuestQuota    auth.GuestQuotaStatus
	TemplateID    string
	Quality       string // "social" | "high"
	BGM           string
	Watermark     *bool // nil 表示未显式指定
	CustomTag     string
	CustomClips   int    // 自定义片段数量
	ClipSource    string // "" | "custom" | "preview"
	HasMasterTape bool   // data/clips/{match}_{steam32} 是否已有干净母带
}

// CostBreakdownItem 描述单条计费明细项。
type CostBreakdownItem struct {
	Code    string `json:"code"` // "base_render" | "master_reuse" | "premium_template" | "quality_high" | "no_watermark" | "custom_tag" | "custom_clips" | "member_discount" | "sub_quota_cover"
	Label   string `json:"label"`
	Credits int    `json:"credits"`
}

// QueueEstimate 是提交前（/api/billing/estimate、/api/jobs/batch/estimate、/api/queue/status）的实时排队与等待时间预估。
type QueueEstimate struct {
	LoadLevel         string `json:"load_level"` // "idle" | "normal" | "busy" | "offline"
	QueueDepth        int    `json:"queue_depth"`
	RenderingCount    int    `json:"rendering_count"`
	AnalyzingCount    int    `json:"analyzing_count"`
	ActiveWorkers     int    `json:"active_workers"`
	WorkerOnline      bool   `json:"worker_online"`
	AheadTotal        int    `json:"ahead_total"`
	ETAStartSec       int    `json:"eta_start_sec"`
	ETADoneSec        int    `json:"eta_done_sec"`
	VIPEtaDoneSec     int    `json:"vip_eta_done_sec,omitempty"`
	IsMasterReuse     bool   `json:"is_master_reuse"`
	AvgColdRenderSec  int    `json:"avg_cold_render_sec"`
	AvgReuseRenderSec int    `json:"avg_reuse_render_sec"`
}

// PolicyDecision 是服务端权威权益裁决结果（见 phase2-spec §2.2.4）。
type PolicyDecision struct {
	Allowed            bool                `json:"allowed"`
	HTTPStatus         int                 `json:"-"` // 拒绝时 402 或 403
	DenialCode         string              `json:"denial_code,omitempty"`
	DenialMessage      string              `json:"denial_message,omitempty"`
	PlanUsed           string              `json:"plan_used"`    // "open" | "guest" | "credits" | "creator_sub" | "admin"
	BillingMode        string              `json:"billing_mode"` // "none" | "guest_quota" | "sub_quota" | "credits"
	Priority           int                 `json:"priority"`     // 服务端强制：guest=0, credits=5, creator_sub/admin=10
	CostCredits        int                 `json:"cost_credits"` // 本次需冻结积分
	UnlimitedCredits   bool                `json:"unlimited_credits,omitempty"`
	EffectiveQuality   string              `json:"effective_quality"`
	EffectiveWatermark bool                `json:"effective_watermark"`
	HasMasterTape      bool                `json:"has_master_tape"`
	Breakdown          []CostBreakdownItem `json:"breakdown"`
	AvailableCredits   int                 `json:"available_credits"`
	SubQuotaRemaining  int                 `json:"sub_quota_remaining"`
	QueueEstimate      *QueueEstimate      `json:"queue_estimate,omitempty"`
}

// PolicyEngine 负责商品目录查询与服务端权益裁决。
type PolicyEngine struct {
	pricing           PricingConfig
	premiumTemplates  map[string]struct{}
	templatePricingFn func(templateID string) (TemplatePricing, bool)
	listPremiumIDsFn  func() []string
	catalog           []SKU
	catalogIndex      map[string]SKU
	now               func() time.Time
}

// NewPolicyEngine 根据定价配置构造策略引擎与默认商品目录。
func NewPolicyEngine(pricing PricingConfig) *PolicyEngine {
	prem := make(map[string]struct{}, len(pricing.PremiumTemplateIDs))
	for _, id := range pricing.PremiumTemplateIDs {
		if s := strings.TrimSpace(id); s != "" {
			prem[s] = struct{}{}
		}
	}
	catalog := defaultCatalog()
	idx := make(map[string]SKU, len(catalog))
	for _, sku := range catalog {
		idx[sku.Code] = sku
	}
	return &PolicyEngine{
		pricing:          pricing,
		premiumTemplates: prem,
		catalog:          catalog,
		catalogIndex:     idx,
		now:              time.Now,
	}
}

// SetClock 覆盖当前时间源（单测用）。
func (p *PolicyEngine) SetClock(fn func() time.Time) {
	if fn == nil {
		p.now = time.Now
		return
	}
	p.now = fn
}

// Pricing 返回当前定价配置。
func (p *PolicyEngine) Pricing() PricingConfig {
	return p.pricing
}

// SetTemplatePricingLookup 注入来自模板目录（internal/templatespec）的高级模板判定与列表查询器。
func (p *PolicyEngine) SetTemplatePricingLookup(
	lookup func(templateID string) (TemplatePricing, bool),
	listPremium func() []string,
) {
	p.templatePricingFn = lookup
	p.listPremiumIDsFn = listPremium
}

// PricingSummary 返回包含实时模板目录（及 FREE_ALL_TEMPLATES 开关）的对外计费摘要。
func (p *PolicyEngine) PricingSummary() PricingSummary {
	sum := p.pricing.Summary()
	if p.pricing.FreeAllTemplates {
		sum.PremiumTemplateIDs = []string{}
		return sum
	}
	if p.listPremiumIDsFn != nil {
		ids := p.listPremiumIDsFn()
		if ids == nil {
			ids = []string{}
		}
		sum.PremiumTemplateIDs = ids
	}
	return sum
}

// ResolveTemplatePricing 查询指定模板在当前计费策略（含 FREE_ALL_TEMPLATES=1 与模板目录声明）下的最终分级与加价。
func (p *PolicyEngine) ResolveTemplatePricing(templateID string) TemplatePricing {
	if p.pricing.FreeAllTemplates {
		return TemplatePricing{}
	}
	tid := strings.TrimSpace(templateID)
	if tid == "" {
		return TemplatePricing{}
	}
	if p.templatePricingFn != nil {
		if tp, ok := p.templatePricingFn(tid); ok {
			if !tp.IsPremium {
				return TemplatePricing{}
			}
			extra := tp.ExtraCredits
			if extra <= 0 {
				extra = p.pricing.PremiumTemplateCredits
			}
			return TemplatePricing{IsPremium: true, ExtraCredits: extra}
		}
	}
	if _, ok := p.premiumTemplates[tid]; ok {
		return TemplatePricing{IsPremium: true, ExtraCredits: p.pricing.PremiumTemplateCredits}
	}
	return TemplatePricing{}
}

// Catalog 返回全部可售商品 SKU 副本。
func (p *PolicyEngine) Catalog() []SKU {
	out := make([]SKU, len(p.catalog))
	copy(out, p.catalog)
	return out
}

// GetSKU 按 sku 代码查询商品。
func (p *PolicyEngine) GetSKU(code string) (SKU, bool) {
	sku, ok := p.catalogIndex[strings.TrimSpace(code)]
	return sku, ok
}

// EvaluatePolicy 100% 在服务端强制裁决任务权限、规范化选项、队列优先级与所需积分。
func (p *PolicyEngine) EvaluatePolicy(in PolicyInput) PolicyDecision {
	reqQuality := strings.TrimSpace(in.Quality)
	if reqQuality == "" {
		reqQuality = "social"
	}
	tplPricing := p.ResolveTemplatePricing(in.TemplateID)
	wantsHighQuality := reqQuality == "high"
	wantsNoWatermark := in.Watermark != nil && !*in.Watermark
	wantsCustomTag := strings.TrimSpace(in.CustomTag) != ""
	// 仅当存在自定义片段且非合法预览选片时，按高级功能 custom_clips 计费/限权。
	// Phase 2 所有既有调用未传 ClipSource（即 ""），行为 100% 不变。
	wantsCustomClips := in.CustomClips > 0 && strings.TrimSpace(in.ClipSource) != ClipSourcePreview

	// 1. 开放模式（AUTH_ENABLED=0）：零门槛放行，保持客户端选项原样
	if !in.AuthEnabled {
		effWM := true
		if in.Watermark != nil {
			effWM = *in.Watermark
		}
		return PolicyDecision{
			Allowed:            true,
			PlanUsed:           PlanOpen,
			BillingMode:        BillingModeNone,
			Priority:           0,
			CostCredits:        0,
			EffectiveQuality:   reqQuality,
			EffectiveWatermark: effWM,
			HasMasterTape:      in.HasMasterTape,
			Breakdown:          []CostBreakdownItem{},
			AvailableCredits:   in.Balance,
		}
	}

	// 2. 管理员：最高权限，无限积分 0 扣点 + priority=10，Watermark==nil 时默认 false
	if in.Identity.IsAdmin() {
		effWM := false
		if in.Watermark != nil {
			effWM = *in.Watermark
		}
		return PolicyDecision{
			Allowed:            true,
			PlanUsed:           PlanAdmin,
			BillingMode:        BillingModeNone,
			Priority:           PriorityAdmin,
			CostCredits:        0,
			UnlimitedCredits:   true,
			EffectiveQuality:   reqQuality,
			EffectiveWatermark: effWM,
			HasMasterTape:      in.HasMasterTape,
			Breakdown:          []CostBreakdownItem{},
			AvailableCredits:   in.Balance,
		}
	}

	// 3. 访客（未登录）：禁止高级特权，强制 social + 水印，走每日免费配额
	if !in.Identity.Authenticated {
		dec := PolicyDecision{
			PlanUsed:           PlanGuest,
			BillingMode:        BillingModeGuestQuota,
			Priority:           PriorityGuest,
			CostCredits:        0,
			EffectiveQuality:   "social",
			EffectiveWatermark: true,
			HasMasterTape:      in.HasMasterTape,
			Breakdown:          []CostBreakdownItem{},
		}
		if tplPricing.IsPremium || wantsHighQuality || wantsNoWatermark || wantsCustomTag || wantsCustomClips {
			dec.Allowed = false
			dec.HTTPStatus = http.StatusForbidden
			dec.DenialCode = DenialFeatureRequiresLogin
			dec.DenialMessage = "该高级功能需登录后使用"
			return dec
		}
		if in.GuestQuota.Remaining <= 0 {
			dec.Allowed = false
			dec.HTTPStatus = http.StatusPaymentRequired
			dec.DenialCode = DenialGuestQuotaExceeded
			dec.DenialMessage = "今日免费体验配额已用完，登录后即可获得新手积分继续生成"
			return dec
		}
		dec.Allowed = true
		return dec
	}

	now := p.now()

	// 4. 有效创作者月卡/季卡用户
	if in.Subscription != nil && in.Subscription.IsActive(now) {
		effSub := in.Subscription.EffectiveAt(now)
		effWM := false
		if in.Watermark != nil {
			effWM = *in.Watermark
		}
		breakdown, standardTotal := p.computeStandardBreakdown(
			in.HasMasterTape, tplPricing, wantsHighQuality, !effWM, wantsCustomTag, wantsCustomClips,
		)
		dec := PolicyDecision{
			PlanUsed:           PlanCreatorSub,
			Priority:           PriorityCreatorSub,
			EffectiveQuality:   reqQuality,
			EffectiveWatermark: effWM,
			HasMasterTape:      in.HasMasterTape,
			AvailableCredits:   in.Balance,
			SubQuotaRemaining:  effSub.QuotaRemaining,
		}
		if effSub.UsedQuota < effSub.MonthlyQuota {
			breakdown = append(breakdown, CostBreakdownItem{
				Code:    "sub_quota_cover",
				Label:   "月卡额度免扣",
				Credits: -standardTotal,
			})
			dec.Allowed = true
			dec.BillingMode = BillingModeSubQuota
			dec.CostCredits = 0
			dec.Breakdown = breakdown
			return dec
		}

		// 当月配额耗尽：标准公式 5 折向上取整
		discounted := (standardTotal + 1) / 2
		discount := standardTotal - discounted
		if discount > 0 {
			breakdown = append(breakdown, CostBreakdownItem{
				Code:    "member_discount",
				Label:   "会员超额 5 折优惠",
				Credits: -discount,
			})
		}
		dec.BillingMode = BillingModeCredits
		dec.CostCredits = discounted
		dec.Breakdown = breakdown
		if in.Balance < discounted {
			dec.Allowed = false
			dec.HTTPStatus = http.StatusPaymentRequired
			dec.DenialCode = DenialInsufficientCredits
			dec.DenialMessage = fmt.Sprintf("积分不足：本次需要 %d 积分，当前可用 %d 积分", discounted, in.Balance)
			return dec
		}
		dec.Allowed = true
		return dec
	}

	// 5. 普通登录用户（积分模式）：Watermark==nil 时默认 true（保留水印，不加收去水印积分）
	effWM := true
	if in.Watermark != nil {
		effWM = *in.Watermark
	}
	breakdown, total := p.computeStandardBreakdown(
		in.HasMasterTape, tplPricing, wantsHighQuality, !effWM, wantsCustomTag, wantsCustomClips,
	)
	dec := PolicyDecision{
		PlanUsed:           PlanCredits,
		BillingMode:        BillingModeCredits,
		Priority:           PriorityCredits,
		CostCredits:        total,
		EffectiveQuality:   reqQuality,
		EffectiveWatermark: effWM,
		HasMasterTape:      in.HasMasterTape,
		Breakdown:          breakdown,
		AvailableCredits:   in.Balance,
	}
	if in.Balance < total {
		dec.Allowed = false
		dec.HTTPStatus = http.StatusPaymentRequired
		dec.DenialCode = DenialInsufficientCredits
		dec.DenialMessage = fmt.Sprintf("积分不足：本次需要 %d 积分，当前可用 %d 积分", total, in.Balance)
		return dec
	}
	dec.Allowed = true
	return dec
}

func (p *PolicyEngine) computeStandardBreakdown(
	hasMasterTape bool,
	tplPricing TemplatePricing,
	wantsHighQuality, noWatermark, wantsCustomTag, wantsCustomClips bool,
) ([]CostBreakdownItem, int) {
	items := make([]CostBreakdownItem, 0, 6)
	total := 0

	if hasMasterTape {
		items = append(items, CostBreakdownItem{
			Code:    "master_reuse",
			Label:   "母带复用重合成",
			Credits: p.pricing.MasterReuseCredits,
		})
		total += p.pricing.MasterReuseCredits
	} else {
		items = append(items, CostBreakdownItem{
			Code:    "base_render",
			Label:   "基础录制合成",
			Credits: p.pricing.BaseRenderCredits,
		})
		total += p.pricing.BaseRenderCredits
	}

	if tplPricing.IsPremium && tplPricing.ExtraCredits > 0 {
		items = append(items, CostBreakdownItem{
			Code:    "premium_template",
			Label:   "高级模板附加",
			Credits: tplPricing.ExtraCredits,
		})
		total += tplPricing.ExtraCredits
	}
	if wantsHighQuality && p.pricing.QualityHighCredits > 0 {
		items = append(items, CostBreakdownItem{
			Code:    "quality_high",
			Label:   "1080p60 原画",
			Credits: p.pricing.QualityHighCredits,
		})
		total += p.pricing.QualityHighCredits
	}
	if noWatermark && p.pricing.NoWatermarkCredits > 0 {
		items = append(items, CostBreakdownItem{
			Code:    "no_watermark",
			Label:   "去除品牌水印",
			Credits: p.pricing.NoWatermarkCredits,
		})
		total += p.pricing.NoWatermarkCredits
	}
	if wantsCustomTag && p.pricing.CustomTagCredits > 0 {
		items = append(items, CostBreakdownItem{
			Code:    "custom_tag",
			Label:   "主播自定义角标",
			Credits: p.pricing.CustomTagCredits,
		})
		total += p.pricing.CustomTagCredits
	}
	if wantsCustomClips && p.pricing.CustomClipsCredits > 0 {
		items = append(items, CostBreakdownItem{
			Code:    "custom_clips",
			Label:   "自定义高光片段",
			Credits: p.pricing.CustomClipsCredits,
		})
		total += p.pricing.CustomClipsCredits
	}
	return items, total
}

func defaultCatalog() []SKU {
	return []SKU{
		{
			Code:        "credits_50",
			Kind:        SKUKindCredits,
			Name:        "体验积分包（50 积分）",
			Description: "到账 50 积分，长期有效",
			AmountFen:   990,
			Currency:    "CNY",
			Credits:     50,
		},
		{
			Code:        "credits_150",
			Kind:        SKUKindCredits,
			Name:        "开黑积分包（150 积分）",
			Description: "到账 150 积分（含赠 30），长期有效",
			AmountFen:   2490,
			Currency:    "CNY",
			Credits:     150,
			Badge:       "最受欢迎",
		},
		{
			Code:        "credits_400",
			Kind:        SKUKindCredits,
			Name:        "战队积分包（400 积分）",
			Description: "到账 400 积分（含赠 100），长期有效",
			AmountFen:   5990,
			Currency:    "CNY",
			Credits:     400,
			Badge:       "超值",
		},
		{
			Code:         "sub_creator_monthly",
			Kind:         SKUKindSubscription,
			Name:         "创作者月卡（30 天）",
			Description:  "30 天内 60 次全特效免扣点 + VIP 优先插队 + 超额享 5 折",
			AmountFen:    3990,
			Currency:     "CNY",
			PlanCode:     PlanCodeCreatorMonthly,
			DurationDays: 30,
			MonthlyQuota: 60,
			Badge:        "最受欢迎",
		},
		{
			Code:         "sub_creator_quarterly",
			Kind:         SKUKindSubscription,
			Name:         "创作者季卡（90 天）",
			Description:  "90 天内每月 60 次全特效免扣点 + VIP 优先插队 + 额外赠 100 积分",
			AmountFen:    9900,
			Currency:     "CNY",
			Credits:      100,
			PlanCode:     PlanCodeCreatorQuarterly,
			DurationDays: 90,
			MonthlyQuota: 60,
			Badge:        "超值",
		},
	}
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

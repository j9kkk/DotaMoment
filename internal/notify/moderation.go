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
	"unicode"
)

const (
	moderationUnsafeMessage      = "自定义角标包含违规内容，请修改后重试"
	moderationUnavailableMessage = "内容安全服务暂不可用，请稍后重试"

	weChatErrContentRisky = 87014
)

// ModerationResult 表示内容安全审核结果（对齐 docs/phase3-spec.md §2.1.3）。
type ModerationResult struct {
	Allowed  bool   // true=放行，false=违规拦截
	Source   string // "" | "local" | "wechat"
	Message  string // 拦截时的中文提示文案
	Degraded bool   // 微信内容安全接口异常触发 fail-open 降级放行时为 true
}

// 内置基线违禁词表（聚焦涉黄、赌博博彩、诈骗代充黑产、非法引流与违法违禁词，避免误伤常规 Dota 2 电竞术语）。
var defaultSensitiveWords = []string{
	// 赌博 / 博彩 / 假赛
	"博彩", "赌博", "外围盘", "六合彩", "时时彩", "澳门赌场", "线上赌场", "棋牌代理",
	"网赌", "赌球", "盘口", "洗码", "菠菜网", "假赛", "casino", "gambling",
	// 涉黄 / 低俗色情
	"色情", "黄片", "约炮", "裸聊", "嫖娼", "招嫖", "成人视频", "情色",
	"乱伦", "迷药", "春药", "pornhub", "xvideos", "onlyfans",
	// 诈骗 / 黑产 / 违规引流 / 外挂黑产
	"代充黑卡", "黑卡代充", "刷单兼职", "洗钱", "跑分", "办假证", "窃听器",
	"针孔摄像头", "买卖账号", "外挂代练", "开挂私聊", "加微信领福利", "加v领红包",
	"私信领片", "aimbot", "maphack", "crackcheat",
	// 毒品 / 违禁品 / 暴恐 / 邪教
	"冰毒", "海洛因", "大麻", "可卡因", "卖枪", "枪支弹药", "自杀教程", "恐怖袭击", "邪教",
}

// Moderator 提供本地规范化敏感词过滤与可选微信 wxa/msg_sec_check v2 两层内容安全审核。
type Moderator struct {
	cfg          Config
	tm           *TokenManager
	httpClient   *http.Client
	baseURL      string
	logger       *slog.Logger
	blockedWords []string
}

// NewModerator 构造内容安全审核器；启动时对内置词表与 MODERATION_EXTRA_WORDS 完成规范化并去重。
func NewModerator(cfg Config, tm *TokenManager, logger *slog.Logger) *Moderator {
	if logger == nil {
		logger = slog.Default()
	}
	baseURL := cfg.EffectiveWeChatAPIBaseURL()
	if tm != nil && cfg.WeChatAPIBaseURL == "" {
		baseURL = tm.BaseURL()
	}

	seen := make(map[string]struct{}, len(defaultSensitiveWords)+len(cfg.ModerationExtraWords))
	blocked := make([]string, 0, len(defaultSensitiveWords)+len(cfg.ModerationExtraWords))
	addWord := func(w string) {
		norm := normalizeForModeration(w)
		if norm == "" {
			return
		}
		if _, exists := seen[norm]; exists {
			return
		}
		seen[norm] = struct{}{}
		blocked = append(blocked, norm)
	}
	for _, w := range defaultSensitiveWords {
		addWord(w)
	}
	for _, w := range cfg.ModerationExtraWords {
		addWord(w)
	}

	return &Moderator{
		cfg:          cfg,
		tm:           tm,
		httpClient:   &http.Client{Timeout: cfg.EffectiveModerationTimeout()},
		baseURL:      baseURL,
		logger:       logger,
		blockedWords: blocked,
	}
}

// CheckText 对用户输入文本（如 custom_tag）执行本地 + 可选微信两层内容安全审核。
// 该方法应在获取业务写锁或开启 SQLite 事务之前调用，避免外部 HTTP 请求阻塞主链路。
func (m *Moderator) CheckText(ctx context.Context, text, mpOpenID string) ModerationResult {
	if m == nil {
		return ModerationResult{Allowed: true}
	}
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return ModerationResult{Allowed: true}
	}

	// 第一层：本地规范化敏感词过滤（零外网延迟）
	if m.cfg.ModerationEnabled {
		normalized := normalizeForModeration(trimmed)
		if normalized != "" {
			for _, bad := range m.blockedWords {
				if strings.Contains(normalized, bad) {
					return ModerationResult{
						Allowed: false,
						Source:  "local",
						Message: moderationUnsafeMessage,
					}
				}
			}
		}
	}

	// 第二层：可选微信 wxa/msg_sec_check v2
	if !m.cfg.WeChatMsgSecCheck {
		return ModerationResult{Allowed: true}
	}

	if m.tm == nil || !m.tm.Configured() {
		m.logger.Warn("wechat msg_sec_check enabled without MP credentials",
			"fail_open", m.cfg.ModerationFailOpen,
		)
		return m.handleWeChatDegraded()
	}

	if ctx == nil {
		ctx = context.Background()
	}
	checkCtx, cancel := context.WithTimeout(ctx, m.cfg.EffectiveModerationTimeout())
	defer cancel()

	res, err := m.checkWeChatWithRetry(checkCtx, trimmed, strings.TrimSpace(mpOpenID))
	if err != nil {
		m.logger.Warn("wechat msg_sec_check upstream error",
			"fail_open", m.cfg.ModerationFailOpen,
			"error", err,
		)
		return m.handleWeChatDegraded()
	}
	return res
}

func (m *Moderator) handleWeChatDegraded() ModerationResult {
	if m.cfg.ModerationFailOpen {
		return ModerationResult{
			Allowed:  true,
			Degraded: true,
		}
	}
	return ModerationResult{
		Allowed: false,
		Source:  "wechat",
		Message: moderationUnavailableMessage,
	}
}

func (m *Moderator) checkWeChatWithRetry(ctx context.Context, content, mpOpenID string) (ModerationResult, error) {
	res, err := m.checkWeChatOnce(ctx, content, mpOpenID)
	if err != nil && isTokenExpiredWeChatErr(err) {
		m.logger.Warn("wechat msg_sec_check hit expired token; refreshing and retrying once")
		m.tm.Invalidate()
		return m.checkWeChatOnce(ctx, content, mpOpenID)
	}
	return res, err
}

func (m *Moderator) checkWeChatOnce(ctx context.Context, content, mpOpenID string) (ModerationResult, error) {
	token, err := m.tm.GetToken(ctx)
	if err != nil {
		return ModerationResult{}, err
	}

	var payload any
	if mpOpenID != "" {
		payload = struct {
			Content string `json:"content"`
			Version int    `json:"version"`
			Scene   int    `json:"scene"`
			OpenID  string `json:"openid"`
		}{
			Content: content,
			Version: 2,
			Scene:   2,
			OpenID:  mpOpenID,
		}
	} else {
		payload = struct {
			Content string `json:"content"`
		}{
			Content: content,
		}
	}

	rawBody, err := json.Marshal(payload)
	if err != nil {
		return ModerationResult{}, fmt.Errorf("notify: marshal msg_sec_check payload failed: %w", err)
	}

	endpoint := m.baseURL + "/wxa/msg_sec_check?access_token=" + url.QueryEscape(token)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawBody))
	if err != nil {
		return ModerationResult{}, errors.New("notify: build msg_sec_check request failed")
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")

	resp, err := m.httpClient.Do(req)
	if err != nil {
		return ModerationResult{}, fmt.Errorf("notify: msg_sec_check request failed: %w", sanitizeHTTPError(err))
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxWeChatResponseBytes))
	if err != nil {
		return ModerationResult{}, fmt.Errorf("notify: read msg_sec_check response failed: %w", err)
	}

	var apiResp struct {
		ErrCode int    `json:"errcode"`
		ErrMsg  string `json:"errmsg"`
		Result  *struct {
			Suggest string `json:"suggest"`
			Label   int    `json:"label"`
		} `json:"result"`
	}
	if err := json.Unmarshal(body, &apiResp); err != nil {
		if resp.StatusCode >= http.StatusBadRequest {
			return ModerationResult{}, fmt.Errorf("notify: msg_sec_check returned HTTP %d", resp.StatusCode)
		}
		return ModerationResult{}, fmt.Errorf("notify: decode msg_sec_check response failed: %w", err)
	}

	if apiResp.ErrCode == weChatErrContentRisky {
		return ModerationResult{
			Allowed: false,
			Source:  "wechat",
			Message: moderationUnsafeMessage,
		}, nil
	}
	if apiResp.ErrCode != 0 {
		return ModerationResult{}, &WeChatAPIError{
			ErrCode: apiResp.ErrCode,
			ErrMsg:  apiResp.ErrMsg,
		}
	}
	if resp.StatusCode >= http.StatusBadRequest {
		return ModerationResult{}, fmt.Errorf("notify: msg_sec_check returned HTTP %d", resp.StatusCode)
	}
	if apiResp.Result != nil {
		suggest := strings.ToLower(strings.TrimSpace(apiResp.Result.Suggest))
		if suggest == "risky" || suggest == "review" {
			return ModerationResult{
				Allowed: false,
				Source:  "wechat",
				Message: moderationUnsafeMessage,
			}, nil
		}
	}
	return ModerationResult{Allowed: true}, nil
}

// normalizeForModeration 将全角 ASCII 转为半角、转小写，并剔除空白、零宽字符及常见干扰插符。
func normalizeForModeration(text string) string {
	var b strings.Builder
	b.Grow(len(text))
	for _, r := range text {
		// 全角空格 -> 半角空格（随后作为空白剔除）
		if r == '\u3000' {
			continue
		}
		// 全角 ASCII（！..～）-> 半角 ASCII（!..~）
		if r >= 0xff01 && r <= 0xff5e {
			r -= 0xfee0
		}
		if unicode.IsSpace(r) {
			continue
		}
		if isZeroWidthRune(r) || isModerationNoiseRune(r) {
			continue
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

func isZeroWidthRune(r rune) bool {
	return (r >= 0x200b && r <= 0x200f) || r == 0xfeff || r == 0x2060 || r == 0x00ad
}

func isModerationNoiseRune(r rune) bool {
	switch r {
	case '*', '.', '_', '-', '/', '\\', '|', '·', '—', '~',
		'!', '@', '#', '$', '%', '^', '&', '(', ')', '[', ']', '{', '}',
		',', '，', '。', '、', '：', ':', ';', '；', '\'', '"',
		'`', '+', '=', '?', '？', '！', '（', '）', '【', '】', '《', '》', '…', '•':
		return true
	default:
		return false
	}
}

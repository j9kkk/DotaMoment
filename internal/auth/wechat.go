package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	defaultWeChatOpenBaseURL = "https://open.weixin.qq.com"
	defaultWeChatAPIBaseURL  = "https://api.weixin.qq.com"
	maxWeChatRespBytes       = 1 << 20 // 1 MiB
)

// ErrWeChatNotConfigured 表示微信登录所需环境变量未配置。
var ErrWeChatNotConfigured = errors.New("wechat not configured")

// WeChatUserInfo 表示微信网页扫码登录后换取到的用户身份信息。
type WeChatUserInfo struct {
	OpenID    string
	UnionID   string
	Nickname  string
	AvatarURL string
}

// WeChatMPSession 表示微信小程序 jscode2session 返回的会话信息。
type WeChatMPSession struct {
	OpenID     string
	UnionID    string
	SessionKey string
}

// WeChatClient 封装微信开放平台网页扫码 OAuth2 与微信小程序登录 API（纯标准库，支持注入 BaseURL/HTTPClient 单测）。
type WeChatClient struct {
	WebAppID       string
	WebAppSecret   string
	WebRedirectURI string
	MPAppID        string
	MPAppSecret    string
	OpenBaseURL    string
	APIBaseURL     string
	HTTPClient     *http.Client
}

// NewWeChatClient 根据 Config 构造微信客户端。
func NewWeChatClient(cfg Config) *WeChatClient {
	return &WeChatClient{
		WebAppID:       strings.TrimSpace(cfg.WeChatWebAppID),
		WebAppSecret:   strings.TrimSpace(cfg.WeChatWebAppSecret),
		WebRedirectURI: strings.TrimSpace(cfg.WeChatWebRedirect),
		MPAppID:        strings.TrimSpace(cfg.WeChatMPAppID),
		MPAppSecret:    strings.TrimSpace(cfg.WeChatMPAppSecret),
		OpenBaseURL:    defaultWeChatOpenBaseURL,
		APIBaseURL:     defaultWeChatAPIBaseURL,
		HTTPClient:     &http.Client{Timeout: 10 * time.Second},
	}
}

// WebEnabled 返回微信网页扫码登录是否已配置。
func (c *WeChatClient) WebEnabled() bool {
	return c != nil && c.WebAppID != "" && c.WebAppSecret != ""
}

// MPEnabled 返回微信小程序登录是否已配置。
func (c *WeChatClient) MPEnabled() bool {
	return c != nil && c.MPAppID != "" && c.MPAppSecret != ""
}

func (c *WeChatClient) httpClient() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return &http.Client{Timeout: 10 * time.Second}
}

func (c *WeChatClient) openBase() string {
	if s := strings.TrimRight(strings.TrimSpace(c.OpenBaseURL), "/"); s != "" {
		return s
	}
	return defaultWeChatOpenBaseURL
}

func (c *WeChatClient) apiBase() string {
	if s := strings.TrimRight(strings.TrimSpace(c.APIBaseURL), "/"); s != "" {
		return s
	}
	return defaultWeChatAPIBaseURL
}

// AuthorizeURL 构造微信开放平台网页扫码授权地址。
func (c *WeChatClient) AuthorizeURL(state string) (string, error) {
	if !c.WebEnabled() {
		return "", ErrWeChatNotConfigured
	}
	q := url.Values{}
	q.Set("appid", c.WebAppID)
	q.Set("redirect_uri", c.WebRedirectURI)
	q.Set("response_type", "code")
	q.Set("scope", "snsapi_login")
	q.Set("state", state)
	return c.openBase() + "/connect/qrconnect?" + q.Encode() + "#wechat_redirect", nil
}

// ExchangeWebCode 使用回调 code 换取 access_token、openid/unionid 并获取昵称与头像。
func (c *WeChatClient) ExchangeWebCode(ctx context.Context, code string) (*WeChatUserInfo, error) {
	if !c.WebEnabled() {
		return nil, ErrWeChatNotConfigured
	}
	code = strings.TrimSpace(code)
	if code == "" {
		return nil, errors.New("wechat code is empty")
	}

	q := url.Values{}
	q.Set("appid", c.WebAppID)
	q.Set("secret", c.WebAppSecret)
	q.Set("code", code)
	q.Set("grant_type", "authorization_code")

	var tokenResp struct {
		AccessToken string `json:"access_token"`
		OpenID      string `json:"openid"`
		UnionID     string `json:"unionid"`
		ErrCode     int    `json:"errcode"`
		ErrMsg      string `json:"errmsg"`
	}
	if err := c.getJSON(ctx, c.apiBase()+"/sns/oauth2/access_token?"+q.Encode(), &tokenResp); err != nil {
		return nil, fmt.Errorf("wechat access_token: %w", err)
	}
	if tokenResp.ErrCode != 0 {
		return nil, fmt.Errorf("wechat access_token errcode=%d errmsg=%s", tokenResp.ErrCode, tokenResp.ErrMsg)
	}
	if tokenResp.OpenID == "" {
		return nil, errors.New("wechat access_token missing openid")
	}

	info := &WeChatUserInfo{
		OpenID:  tokenResp.OpenID,
		UnionID: tokenResp.UnionID,
	}

	if tokenResp.AccessToken != "" {
		uq := url.Values{}
		uq.Set("access_token", tokenResp.AccessToken)
		uq.Set("openid", tokenResp.OpenID)
		uq.Set("lang", "zh_CN")
		var userResp struct {
			OpenID     string `json:"openid"`
			UnionID    string `json:"unionid"`
			Nickname   string `json:"nickname"`
			HeadImgURL string `json:"headimgurl"`
			ErrCode    int    `json:"errcode"`
			ErrMsg     string `json:"errmsg"`
		}
		if err := c.getJSON(ctx, c.apiBase()+"/sns/userinfo?"+uq.Encode(), &userResp); err == nil && userResp.ErrCode == 0 {
			if userResp.UnionID != "" {
				info.UnionID = userResp.UnionID
			}
			info.Nickname = strings.TrimSpace(userResp.Nickname)
			info.AvatarURL = strings.TrimSpace(userResp.HeadImgURL)
		}
	}
	return info, nil
}

// Code2Session 调用微信小程序 jscode2session 换取 openid 与 unionid。
func (c *WeChatClient) Code2Session(ctx context.Context, code string) (*WeChatMPSession, error) {
	if !c.MPEnabled() {
		return nil, ErrWeChatNotConfigured
	}
	code = strings.TrimSpace(code)
	if code == "" {
		return nil, errors.New("wechat mp code is empty")
	}

	q := url.Values{}
	q.Set("appid", c.MPAppID)
	q.Set("secret", c.MPAppSecret)
	q.Set("js_code", code)
	q.Set("grant_type", "authorization_code")

	var resp struct {
		OpenID     string `json:"openid"`
		SessionKey string `json:"session_key"`
		UnionID    string `json:"unionid"`
		ErrCode    int    `json:"errcode"`
		ErrMsg     string `json:"errmsg"`
	}
	if err := c.getJSON(ctx, c.apiBase()+"/sns/jscode2session?"+q.Encode(), &resp); err != nil {
		return nil, fmt.Errorf("wechat jscode2session: %w", err)
	}
	if resp.ErrCode != 0 {
		return nil, fmt.Errorf("wechat jscode2session errcode=%d errmsg=%s", resp.ErrCode, resp.ErrMsg)
	}
	if resp.OpenID == "" {
		return nil, errors.New("wechat jscode2session missing openid")
	}
	return &WeChatMPSession{
		OpenID:     resp.OpenID,
		UnionID:    resp.UnionID,
		SessionKey: resp.SessionKey,
	}, nil
}

func (c *WeChatClient) getJSON(ctx context.Context, targetURL string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return err
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxWeChatRespBytes))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("unexpected status %d", resp.StatusCode)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	return nil
}

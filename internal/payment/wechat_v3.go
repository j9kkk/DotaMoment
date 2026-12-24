package payment

import (
	"bytes"
	"context"
	"crypto"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	wechatTimestampMaxSkewSec = 300
	wechatMaxRespBytes        = 2 << 20
)

// WeChatPayV3Gateway 是纯 Go 标准库实现的微信支付 V3 网关（Native 扫码 + JSAPI 小程序）。
type WeChatPayV3Gateway struct {
	mchID            string
	appID            string
	nativeAppID      string
	jsapiAppID       string
	mchSerialNo      string
	privKey          *rsa.PrivateKey
	apiV3Key         []byte
	platformSerialNo string
	platformPubKey   *rsa.PublicKey
	notifyURL        string
	baseURL          string
	httpClient       *http.Client
	nowFunc          func() time.Time
}

// NewWeChatPayV3Gateway 严格 fail-closed 校验全部微信支付 V3 必填参数与密钥后构造网关。
func NewWeChatPayV3Gateway(cfg Config) (*WeChatPayV3Gateway, error) {
	mchID := strings.TrimSpace(cfg.WeChatMchID)
	appID := strings.TrimSpace(cfg.WeChatAppID)
	mpAppID := strings.TrimSpace(cfg.WeChatMPAppID)
	nativeAppID := strings.TrimSpace(cfg.WeChatNativeAppID)
	if nativeAppID == "" {
		nativeAppID = appID
	}
	jsapiAppID := strings.TrimSpace(cfg.WeChatJSAPIAppID)
	if jsapiAppID == "" {
		jsapiAppID = mpAppID
	}
	if jsapiAppID == "" {
		jsapiAppID = appID
	}
	mchSerialNo := strings.TrimSpace(cfg.WeChatMchSerialNo)
	if mchID == "" {
		return nil, errors.New("wechat_v3: missing WECHAT_PAY_MCH_ID")
	}
	if nativeAppID == "" && jsapiAppID == "" {
		return nil, errors.New("wechat_v3: missing WECHAT_PAY_APP_ID (or WECHAT_PAY_NATIVE_APP_ID / WECHAT_PAY_JSAPI_APP_ID)")
	}
	if mchSerialNo == "" {
		return nil, errors.New("wechat_v3: missing WECHAT_PAY_MCH_SERIAL_NO")
	}

	apiV3Key := []byte(cfg.WeChatAPIV3Key)
	if len(apiV3Key) != 32 {
		return nil, fmt.Errorf("wechat_v3: WECHAT_PAY_API_V3_KEY must be exactly 32 bytes (got %d)", len(apiV3Key))
	}

	privPEM, err := loadPEMMaterial(cfg.WeChatPrivateKeyPEM, cfg.WeChatPrivateKeyPath, "WECHAT_PAY_PRIVATE_KEY")
	if err != nil {
		return nil, fmt.Errorf("wechat_v3: %w", err)
	}
	privKey, err := parseRSAPrivateKeyPEM(privPEM)
	if err != nil {
		return nil, fmt.Errorf("wechat_v3: invalid merchant private key: %w", err)
	}

	pubPEM, err := loadPEMMaterial(cfg.WeChatPlatformPubKeyPEM, cfg.WeChatPlatformPubKeyPath, "WECHAT_PAY_PLATFORM_PUBLIC_KEY")
	if err != nil {
		return nil, fmt.Errorf("wechat_v3: %w", err)
	}
	platformPubKey, err := parseRSAPublicKeyOrCertPEM(pubPEM)
	if err != nil {
		return nil, fmt.Errorf("wechat_v3: invalid platform public key or certificate: %w", err)
	}

	baseURL := strings.TrimRight(strings.TrimSpace(cfg.WeChatBaseURL), "/")
	if baseURL == "" {
		baseURL = defaultWeChatBaseURL
	}
	notifyURL := strings.TrimSpace(cfg.WeChatNotifyURL)
	if notifyURL == "" && strings.TrimSpace(cfg.PublicBaseURL) != "" {
		notifyURL = strings.TrimRight(strings.TrimSpace(cfg.PublicBaseURL), "/") + "/api/billing/webhooks/wechat"
	}

	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	nowFn := cfg.NowFunc
	if nowFn == nil {
		nowFn = time.Now
	}

	return &WeChatPayV3Gateway{
		mchID:            mchID,
		appID:            appID,
		nativeAppID:      nativeAppID,
		jsapiAppID:       jsapiAppID,
		mchSerialNo:      mchSerialNo,
		privKey:          privKey,
		apiV3Key:         append([]byte(nil), apiV3Key...),
		platformSerialNo: strings.TrimSpace(cfg.WeChatPlatformSerialNo),
		platformPubKey:   platformPubKey,
		notifyURL:        notifyURL,
		baseURL:          baseURL,
		httpClient:       client,
		nowFunc:          nowFn,
	}, nil
}

// NativeAppID 返回 Native 扫码通道生效的 AppID。
func (g *WeChatPayV3Gateway) NativeAppID() string { return g.nativeAppID }

// JSAPIAppID 返回 JSAPI 小程序通道生效的 AppID。
func (g *WeChatPayV3Gateway) JSAPIAppID() string { return g.jsapiAppID }

func (g *WeChatPayV3Gateway) isAllowedAppID(id string) bool {
	trimmed := strings.TrimSpace(id)
	if trimmed == "" {
		return false
	}
	return trimmed == g.nativeAppID || trimmed == g.jsapiAppID || (g.appID != "" && trimmed == g.appID)
}

// Name 返回网关名称 "wechat_v3"。
func (g *WeChatPayV3Gateway) Name() string {
	return ProviderWeChatV3
}

func (g *WeChatPayV3Gateway) now() time.Time {
	if g.nowFunc != nil {
		return g.nowFunc()
	}
	return time.Now()
}

// CreatePrepay 调用微信支付 V3 Native 或 JSAPI 预下单接口。
func (g *WeChatPayV3Gateway) CreatePrepay(ctx context.Context, req PrepayRequest) (*PrepayResult, error) {
	ch := strings.ToLower(strings.TrimSpace(req.Channel))
	if ch == "" {
		ch = ChannelNative
	}
	if ch == ChannelSandbox {
		return nil, fmt.Errorf("%w: sandbox channel is rejected in wechat_v3 mode", ErrInvalidChannel)
	}
	switch ch {
	case ChannelNative:
		return g.CreateNativeOrder(ctx, req)
	case ChannelJSAPI:
		return g.CreateJSAPIOrder(ctx, req)
	default:
		return nil, fmt.Errorf("%w: unsupported channel %q", ErrInvalidChannel, req.Channel)
	}
}

// CreateNativeOrder 使用 nativeAppID 发起微信支付 V3 Native 扫码预下单。
func (g *WeChatPayV3Gateway) CreateNativeOrder(ctx context.Context, req PrepayRequest) (*PrepayResult, error) {
	if g.nativeAppID == "" {
		return nil, errors.New("wechat_v3: missing WECHAT_PAY_NATIVE_APP_ID or WECHAT_PAY_APP_ID")
	}
	notifyURL := strings.TrimSpace(req.NotifyURL)
	if notifyURL == "" {
		notifyURL = g.notifyURL
	}
	if notifyURL == "" {
		return nil, errors.New("wechat_v3: missing WECHAT_PAY_NOTIFY_URL")
	}

	currency := req.Currency
	if currency == "" {
		currency = CurrencyCNY
	}
	payload := map[string]any{
		"appid":        g.nativeAppID,
		"mchid":        g.mchID,
		"description":  req.Title,
		"out_trade_no": req.OrderNo,
		"notify_url":   notifyURL,
		"amount": map[string]any{
			"total":    req.AmountFen,
			"currency": currency,
		},
	}
	if !req.ExpiresAt.IsZero() {
		payload["time_expire"] = req.ExpiresAt.In(beijingLoc).Format(time.RFC3339)
	}

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("wechat_v3: marshal native prepay body: %w", err)
	}
	respBytes, err := g.doSignedRequest(ctx, http.MethodPost, "/v3/pay/transactions/native", bodyBytes)
	if err != nil {
		return nil, err
	}

	var resp struct {
		CodeURL string `json:"code_url"`
	}
	if err := json.Unmarshal(respBytes, &resp); err != nil {
		return nil, fmt.Errorf("wechat_v3: decode native prepay response: %w", err)
	}
	if strings.TrimSpace(resp.CodeURL) == "" {
		return nil, errors.New("wechat_v3: empty code_url in native response")
	}
	return &PrepayResult{
		Channel: ChannelNative,
		PayURL:  resp.CodeURL,
	}, nil
}

// CreateJSAPIOrder 使用 jsapiAppID 发起微信支付 V3 小程序 JSAPI 预下单并生成二次签名参数。
func (g *WeChatPayV3Gateway) CreateJSAPIOrder(ctx context.Context, req PrepayRequest) (*PrepayResult, error) {
	if strings.TrimSpace(req.PayerOpenID) == "" {
		return nil, ErrMissingMPOpenID
	}
	if g.jsapiAppID == "" {
		return nil, errors.New("wechat_v3: missing WECHAT_PAY_JSAPI_APP_ID, WECHAT_MP_APP_ID, or WECHAT_PAY_APP_ID")
	}
	notifyURL := strings.TrimSpace(req.NotifyURL)
	if notifyURL == "" {
		notifyURL = g.notifyURL
	}
	if notifyURL == "" {
		return nil, errors.New("wechat_v3: missing WECHAT_PAY_NOTIFY_URL")
	}

	currency := req.Currency
	if currency == "" {
		currency = CurrencyCNY
	}
	payload := map[string]any{
		"appid":        g.jsapiAppID,
		"mchid":        g.mchID,
		"description":  req.Title,
		"out_trade_no": req.OrderNo,
		"notify_url":   notifyURL,
		"amount": map[string]any{
			"total":    req.AmountFen,
			"currency": currency,
		},
		"payer": map[string]any{
			"openid": strings.TrimSpace(req.PayerOpenID),
		},
	}
	if !req.ExpiresAt.IsZero() {
		payload["time_expire"] = req.ExpiresAt.In(beijingLoc).Format(time.RFC3339)
	}

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("wechat_v3: marshal jsapi prepay body: %w", err)
	}
	respBytes, err := g.doSignedRequest(ctx, http.MethodPost, "/v3/pay/transactions/jsapi", bodyBytes)
	if err != nil {
		return nil, err
	}

	var resp struct {
		PrepayID string `json:"prepay_id"`
	}
	if err := json.Unmarshal(respBytes, &resp); err != nil {
		return nil, fmt.Errorf("wechat_v3: decode jsapi prepay response: %w", err)
	}
	if strings.TrimSpace(resp.PrepayID) == "" {
		return nil, errors.New("wechat_v3: empty prepay_id in jsapi response")
	}

	jsParams, err := g.buildJSAPIPrepayParams(resp.PrepayID)
	if err != nil {
		return nil, err
	}
	return &PrepayResult{
		Channel:      ChannelJSAPI,
		PrepayParams: jsParams,
	}, nil
}

// buildJSAPIPrepayParams 使用商户私钥和 jsapiAppID 为小程序 wx.requestPayment 生成 RSA 二次签名参数。
func (g *WeChatPayV3Gateway) buildJSAPIPrepayParams(prepayID string) (*JSAPIPrepayParams, error) {
	ts := strconv.FormatInt(g.now().Unix(), 10)
	nonce, err := randomHex(16)
	if err != nil {
		return nil, fmt.Errorf("wechat_v3: generate jsapi nonce: %w", err)
	}
	pkg := "prepay_id=" + prepayID
	signMsg := fmt.Sprintf("%s\n%s\n%s\n%s\n", g.jsapiAppID, ts, nonce, pkg)
	sigB64, err := signRSASHA256(g.privKey, []byte(signMsg))
	if err != nil {
		return nil, fmt.Errorf("wechat_v3: sign jsapi prepay params: %w", err)
	}
	return &JSAPIPrepayParams{
		TimeStamp: ts,
		NonceStr:  nonce,
		Package:   pkg,
		SignType:  "RSA",
		PaySign:   sigB64,
	}, nil
}

// VerifyAndParseNotify 校验微信支付 V3 回调时间窗口（<=300s）、序列号、RSA-SHA256 签名，
// 并使用 AES-256-GCM 解密通知体且严格核对 appid 与 mchid。
func (g *WeChatPayV3Gateway) VerifyAndParseNotify(r *http.Request, rawBody []byte) (*NotifyEvent, error) {
	if r == nil {
		return nil, fmt.Errorf("%w: nil request", ErrNotifyUnauthorized)
	}
	tsHeader := strings.TrimSpace(r.Header.Get("Wechatpay-Timestamp"))
	nonceHeader := strings.TrimSpace(r.Header.Get("Wechatpay-Nonce"))
	sigHeader := strings.TrimSpace(r.Header.Get("Wechatpay-Signature"))
	serialHeader := strings.TrimSpace(r.Header.Get("Wechatpay-Serial"))

	if tsHeader == "" || nonceHeader == "" || sigHeader == "" {
		return nil, fmt.Errorf("%w: missing required wechatpay signature headers", ErrNotifyUnauthorized)
	}

	tsUnix, err := strconv.ParseInt(tsHeader, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid Wechatpay-Timestamp", ErrNotifyUnauthorized)
	}
	skew := g.now().Unix() - tsUnix
	if skew < -wechatTimestampMaxSkewSec || skew > wechatTimestampMaxSkewSec {
		return nil, fmt.Errorf("%w: timestamp skew %ds exceeds %ds replay window", ErrNotifyUnauthorized, skew, wechatTimestampMaxSkewSec)
	}

	if g.platformSerialNo != "" && serialHeader != g.platformSerialNo {
		return nil, fmt.Errorf("%w: platform serial mismatch", ErrNotifyUnauthorized)
	}

	sigBytes, err := base64.StdEncoding.DecodeString(sigHeader)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid base64 signature", ErrNotifyUnauthorized)
	}
	verifyMsg := fmt.Sprintf("%s\n%s\n%s\n", tsHeader, nonceHeader, string(rawBody))
	digest := sha256.Sum256([]byte(verifyMsg))
	if err := rsa.VerifyPKCS1v15(g.platformPubKey, crypto.SHA256, digest[:], sigBytes); err != nil {
		return nil, fmt.Errorf("%w: rsa signature verify failed", ErrNotifyUnauthorized)
	}

	var envelope struct {
		ID           string `json:"id"`
		EventType    string `json:"event_type"`
		ResourceType string `json:"resource_type"`
		Resource     struct {
			Algorithm      string `json:"algorithm"`
			Ciphertext     string `json:"ciphertext"`
			AssociatedData string `json:"associated_data"`
			Nonce          string `json:"nonce"`
		} `json:"resource"`
	}
	if err := json.Unmarshal(rawBody, &envelope); err != nil {
		return nil, fmt.Errorf("%w: invalid notify envelope json: %v", ErrNotifyMismatch, err)
	}
	if envelope.Resource.Algorithm != "AEAD_AES_256_GCM" {
		return nil, fmt.Errorf("%w: unsupported cipher algorithm %q", ErrNotifyMismatch, envelope.Resource.Algorithm)
	}

	plaintext, err := decryptAES256GCM(g.apiV3Key, envelope.Resource.Nonce, envelope.Resource.AssociatedData, envelope.Resource.Ciphertext)
	if err != nil {
		return nil, fmt.Errorf("%w: aes-256-gcm decrypt failed: %v", ErrNotifyUnauthorized, err)
	}

	tx, err := parseWeChatTransaction(plaintext, g.now())
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNotifyMismatch, err)
	}
	if !g.isAllowedAppID(tx.AppID) || tx.MchID != g.mchID {
		return nil, fmt.Errorf("%w: appid/mchid mismatch", ErrNotifyMismatch)
	}

	return &NotifyEvent{
		EventID:         envelope.ID,
		EventType:       envelope.EventType,
		OrderNo:         tx.OutTradeNo,
		ProviderTradeNo: tx.TransactionID,
		AppID:           tx.AppID,
		MchID:           tx.MchID,
		TradeState:      tx.TradeState,
		AmountFen:       tx.Amount.Total,
		Currency:        tx.Amount.Currency,
		PaidAt:          tx.paidAt,
		RawJSON:         string(plaintext),
	}, nil
}

// QueryOrder 主动向微信支付 V3 查询商户订单状态，供查单兜底与过期对账使用。
func (g *WeChatPayV3Gateway) QueryOrder(ctx context.Context, orderNo string) (*QueryOrderResult, error) {
	if strings.TrimSpace(orderNo) == "" {
		return nil, fmt.Errorf("%w: empty order_no", ErrInvalidArgument)
	}
	apiPath := fmt.Sprintf("/v3/pay/transactions/out-trade-no/%s?mchid=%s",
		url.PathEscape(orderNo),
		url.QueryEscape(g.mchID),
	)
	respBytes, err := g.doSignedRequest(ctx, http.MethodGet, apiPath, nil)
	if err != nil {
		return nil, err
	}

	tx, err := parseWeChatTransaction(respBytes, g.now())
	if err != nil {
		return nil, fmt.Errorf("wechat_v3: decode query order response: %w", err)
	}
	if !g.isAllowedAppID(tx.AppID) || tx.MchID != g.mchID {
		return nil, fmt.Errorf("%w: query response appid/mchid mismatch", ErrNotifyMismatch)
	}

	return &QueryOrderResult{
		OrderNo:         tx.OutTradeNo,
		ProviderTradeNo: tx.TransactionID,
		AppID:           tx.AppID,
		MchID:           tx.MchID,
		TradeState:      tx.TradeState,
		AmountFen:       tx.Amount.Total,
		Currency:        tx.Amount.Currency,
		PaidAt:          tx.paidAt,
		RawJSON:         string(respBytes),
	}, nil
}

type wechatTransaction struct {
	AppID         string `json:"appid"`
	MchID         string `json:"mchid"`
	OutTradeNo    string `json:"out_trade_no"`
	TransactionID string `json:"transaction_id"`
	TradeState    string `json:"trade_state"`
	SuccessTime   string `json:"success_time"`
	Amount        struct {
		Total      int    `json:"total"`
		PayerTotal int    `json:"payer_total"`
		Currency   string `json:"currency"`
	} `json:"amount"`
	paidAt time.Time
}

func parseWeChatTransaction(raw []byte, fallbackNow time.Time) (*wechatTransaction, error) {
	var tx wechatTransaction
	if err := json.Unmarshal(raw, &tx); err != nil {
		return nil, fmt.Errorf("unmarshal transaction json: %w", err)
	}
	if tx.SuccessTime != "" {
		t, err := time.Parse(time.RFC3339, tx.SuccessTime)
		if err == nil {
			tx.paidAt = t.UTC()
		}
	}
	if tx.paidAt.IsZero() {
		tx.paidAt = fallbackNow.UTC()
	}
	return &tx, nil
}

func (g *WeChatPayV3Gateway) doSignedRequest(ctx context.Context, method, canonicalPath string, body []byte) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	fullURL := g.baseURL + canonicalPath
	var bodyReader io.Reader
	if len(body) > 0 {
		bodyReader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, fullURL, bodyReader)
	if err != nil {
		return nil, fmt.Errorf("wechat_v3: build request: %w", err)
	}
	canonicalURL := req.URL.RequestURI()
	authHeader, err := g.buildAuthorizationHeader(method, canonicalURL, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", authHeader)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "DotaMoment-WeChatPayV3/1.0")
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
	}

	resp, err := g.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("wechat_v3: http request failed: %w", err)
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, wechatMaxRespBytes))
	if err != nil {
		return nil, fmt.Errorf("wechat_v3: read response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("wechat_v3: upstream status %d: %s", resp.StatusCode, strings.TrimSpace(string(respBytes)))
	}
	return respBytes, nil
}

func (g *WeChatPayV3Gateway) buildAuthorizationHeader(method, canonicalURL string, body []byte) (string, error) {
	ts := strconv.FormatInt(g.now().Unix(), 10)
	nonce, err := randomHex(16)
	if err != nil {
		return "", fmt.Errorf("wechat_v3: generate nonce: %w", err)
	}
	signMsg := fmt.Sprintf("%s\n%s\n%s\n%s\n%s\n", method, canonicalURL, ts, nonce, string(body))
	sigB64, err := signRSASHA256(g.privKey, []byte(signMsg))
	if err != nil {
		return "", fmt.Errorf("wechat_v3: sign outbound request: %w", err)
	}
	return fmt.Sprintf(
		`WECHATPAY2-SHA256-RSA2048 mchid="%s",nonce_str="%s",timestamp="%s",serial_no="%s",signature="%s"`,
		g.mchID, nonce, ts, g.mchSerialNo, sigB64,
	), nil
}

func signRSASHA256(priv *rsa.PrivateKey, msg []byte) (string, error) {
	digest := sha256.Sum256(msg)
	sig, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, digest[:])
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(sig), nil
}

func decryptAES256GCM(key []byte, nonce, associatedData, ciphertextB64 string) ([]byte, error) {
	ciphertext, err := base64.StdEncoding.DecodeString(ciphertextB64)
	if err != nil {
		return nil, fmt.Errorf("decode ciphertext base64: %w", err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("init aes cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("init aes-gcm: %w", err)
	}
	nonceBytes := []byte(nonce)
	if len(nonceBytes) != gcm.NonceSize() {
		return nil, fmt.Errorf("invalid gcm nonce length: got %d want %d", len(nonceBytes), gcm.NonceSize())
	}
	plaintext, err := gcm.Open(nil, nonceBytes, ciphertext, []byte(associatedData))
	if err != nil {
		return nil, fmt.Errorf("gcm open: %w", err)
	}
	return plaintext, nil
}

func loadPEMMaterial(inlinePEM, filePath, name string) ([]byte, error) {
	if trimmed := strings.TrimSpace(inlinePEM); trimmed != "" {
		// 兼容 .env 单行注入时以字面 "\n" 表达换行的 PEM。
		if !strings.Contains(trimmed, "\n") && strings.Contains(trimmed, `\n`) {
			trimmed = strings.ReplaceAll(trimmed, `\n`, "\n")
		}
		return []byte(trimmed), nil
	}
	if p := strings.TrimSpace(filePath); p != "" {
		data, err := os.ReadFile(p)
		if err != nil {
			return nil, fmt.Errorf("read %s_PATH (%s): %w", name, p, err)
		}
		return data, nil
	}
	return nil, fmt.Errorf("missing %s_PEM or %s_PATH", name, name)
}

func parseRSAPrivateKeyPEM(pemBytes []byte) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, errors.New("no PEM block found")
	}
	if key, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		rsaKey, ok := key.(*rsa.PrivateKey)
		if !ok {
			return nil, fmt.Errorf("PKCS#8 key is %T, want *rsa.PrivateKey", key)
		}
		return rsaKey, nil
	}
	if rsaKey, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return rsaKey, nil
	}
	return nil, errors.New("unsupported or invalid RSA private key PEM")
}

// parseRSAPublicKeyOrCertPEM 同时支持解析 CERTIFICATE、PUBLIC KEY（PKIX）与 RSA PUBLIC KEY（PKCS#1）PEM 块。
func parseRSAPublicKeyOrCertPEM(pemBytes []byte) (*rsa.PublicKey, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, errors.New("no PEM block found")
	}
	switch block.Type {
	case "CERTIFICATE":
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("parse x509 certificate: %w", err)
		}
		rsaPub, ok := cert.PublicKey.(*rsa.PublicKey)
		if !ok {
			return nil, fmt.Errorf("certificate public key is %T, want *rsa.PublicKey", cert.PublicKey)
		}
		return rsaPub, nil
	case "PUBLIC KEY":
		pub, err := x509.ParsePKIXPublicKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("parse pkix public key: %w", err)
		}
		rsaPub, ok := pub.(*rsa.PublicKey)
		if !ok {
			return nil, fmt.Errorf("pkix public key is %T, want *rsa.PublicKey", pub)
		}
		return rsaPub, nil
	case "RSA PUBLIC KEY":
		rsaPub, err := x509.ParsePKCS1PublicKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("parse pkcs1 public key: %w", err)
		}
		return rsaPub, nil
	default:
		return nil, fmt.Errorf("unsupported PEM block type %q", block.Type)
	}
}

func randomHex(numBytes int) (string, error) {
	b := make([]byte, numBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

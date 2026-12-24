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
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type testRSAFixture struct {
	merchantPriv    *rsa.PrivateKey
	merchantPrivPEM string
	platformPriv    *rsa.PrivateKey
	platformPubPEM  string
	platformCertPEM string
	apiV3Key        string
	mchID           string
	appID           string
	mchSerial       string
	platformSerial  string
}

func generateTestRSAFixture(t *testing.T) *testRSAFixture {
	t.Helper()
	merchantPriv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate merchant rsa key: %v", err)
	}
	platformPriv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate platform rsa key: %v", err)
	}

	pkcs8, err := x509.MarshalPKCS8PrivateKey(merchantPriv)
	if err != nil {
		t.Fatalf("marshal merchant pkcs8: %v", err)
	}
	merchantPrivPEM := string(pem.EncodeToMemory(&pem.Block{
		Type:  "PRIVATE KEY",
		Bytes: pkcs8,
	}))

	pkixPub, err := x509.MarshalPKIXPublicKey(&platformPriv.PublicKey)
	if err != nil {
		t.Fatalf("marshal platform pkix pub: %v", err)
	}
	platformPubPEM := string(pem.EncodeToMemory(&pem.Block{
		Type:  "PUBLIC KEY",
		Bytes: pkixPub,
	}))

	certTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1001),
		Subject:      pkix.Name{CommonName: "wechatpay-platform-test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
	}
	certDER, err := x509.CreateCertificate(rand.Reader, certTmpl, certTmpl, &platformPriv.PublicKey, platformPriv)
	if err != nil {
		t.Fatalf("create self-signed platform cert: %v", err)
	}
	platformCertPEM := string(pem.EncodeToMemory(&pem.Block{
		Type:  "CERTIFICATE",
		Bytes: certDER,
	}))

	return &testRSAFixture{
		merchantPriv:    merchantPriv,
		merchantPrivPEM: merchantPrivPEM,
		platformPriv:    platformPriv,
		platformPubPEM:  platformPubPEM,
		platformCertPEM: platformCertPEM,
		apiV3Key:        "0123456789abcdef0123456789abcdef", // exact 32 bytes
		mchID:           "1900000109",
		appID:           "wx_test_appid_12345",
		mchSerial:       "MCH_SERIAL_001",
		platformSerial:  "PLAT_SERIAL_001",
	}
}

func (f *testRSAFixture) validConfig(baseURL string, nowFn func() time.Time) Config {
	return Config{
		Provider:                ProviderWeChatV3,
		WeChatMchID:             f.mchID,
		WeChatAppID:             f.appID,
		WeChatMchSerialNo:       f.mchSerial,
		WeChatPrivateKeyPEM:     f.merchantPrivPEM,
		WeChatAPIV3Key:          f.apiV3Key,
		WeChatPlatformSerialNo:  f.platformSerial,
		WeChatPlatformPubKeyPEM: f.platformPubPEM,
		WeChatNotifyURL:         "https://dotamoment.test/api/billing/webhooks/wechat",
		WeChatBaseURL:           baseURL,
		NowFunc:                 nowFn,
	}
}

var authHeaderKVRe = regexp.MustCompile(`([a-z_]+)="([^"]+)"`)

func verifyOutboundWeChatSignature(t *testing.T, pub *rsa.PublicKey, r *http.Request, body []byte, wantMchID, wantSerial string) {
	t.Helper()
	auth := r.Header.Get("Authorization")
	const prefix = "WECHATPAY2-SHA256-RSA2048 "
	if !strings.HasPrefix(auth, prefix) {
		t.Fatalf("invalid Authorization prefix: %q", auth)
	}
	kv := make(map[string]string)
	for _, m := range authHeaderKVRe.FindAllStringSubmatch(auth[len(prefix):], -1) {
		kv[m[1]] = m[2]
	}
	if kv["mchid"] != wantMchID {
		t.Fatalf("auth mchid=%q want %q", kv["mchid"], wantMchID)
	}
	if kv["serial_no"] != wantSerial {
		t.Fatalf("auth serial_no=%q want %q", kv["serial_no"], wantSerial)
	}
	if kv["nonce_str"] == "" || kv["timestamp"] == "" || kv["signature"] == "" {
		t.Fatalf("missing auth header fields: %+v", kv)
	}
	sigBytes, err := base64.StdEncoding.DecodeString(kv["signature"])
	if err != nil {
		t.Fatalf("decode auth signature base64: %v", err)
	}
	msg := fmt.Sprintf("%s\n%s\n%s\n%s\n%s\n", r.Method, r.URL.RequestURI(), kv["timestamp"], kv["nonce_str"], string(body))
	sum := sha256.Sum256([]byte(msg))
	if err := rsa.VerifyPKCS1v15(pub, crypto.SHA256, sum[:], sigBytes); err != nil {
		t.Fatalf("outbound WECHATPAY2-SHA256-RSA2048 signature verification failed: %v", err)
	}
}

func buildSignedWeChatNotify(
	t *testing.T,
	platformPriv *rsa.PrivateKey,
	apiV3Key string,
	platformSerial string,
	ts int64,
	txPayload map[string]any,
) (rawBody []byte, headers http.Header) {
	t.Helper()
	plainBytes, err := json.Marshal(txPayload)
	if err != nil {
		t.Fatalf("marshal tx payload: %v", err)
	}
	nonce := "nonce1234567" // 12 bytes for AES-256-GCM
	aad := "transaction"

	block, err := aes.NewCipher([]byte(apiV3Key))
	if err != nil {
		t.Fatalf("aes cipher: %v", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatalf("gcm: %v", err)
	}
	ct := gcm.Seal(nil, []byte(nonce), plainBytes, []byte(aad))

	envelope := map[string]any{
		"id":            "EV_20261219_001",
		"event_type":    "TRANSACTION.SUCCESS",
		"resource_type": "encrypt-resource",
		"resource": map[string]any{
			"algorithm":       "AEAD_AES_256_GCM",
			"ciphertext":      base64.StdEncoding.EncodeToString(ct),
			"associated_data": aad,
			"nonce":           nonce,
		},
	}
	rawBody, err = json.Marshal(envelope)
	if err != nil {
		t.Fatalf("marshal notify envelope: %v", err)
	}

	tsStr := strconv.FormatInt(ts, 10)
	hdrNonce := "wx_hdr_nonce_987654"
	signMsg := fmt.Sprintf("%s\n%s\n%s\n", tsStr, hdrNonce, string(rawBody))
	sum := sha256.Sum256([]byte(signMsg))
	sig, err := rsa.SignPKCS1v15(rand.Reader, platformPriv, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatalf("sign notify: %v", err)
	}

	headers = make(http.Header)
	headers.Set("Wechatpay-Timestamp", tsStr)
	headers.Set("Wechatpay-Nonce", hdrNonce)
	headers.Set("Wechatpay-Signature", base64.StdEncoding.EncodeToString(sig))
	headers.Set("Wechatpay-Serial", platformSerial)
	return rawBody, headers
}

func TestWeChatPayV3FailClosedInitAndPEMFormats(t *testing.T) {
	fix := generateTestRSAFixture(t)

	// 1. 合法 PUBLIC KEY PEM 与 CERTIFICATE PEM、文件路径加载、单行转义 \n 均应成功。
	if _, err := NewGateway(fix.validConfig("https://example.test", nil)); err != nil {
		t.Fatalf("valid PUBLIC KEY PEM should succeed: %v", err)
	}

	certCfg := fix.validConfig("https://example.test", nil)
	certCfg.WeChatPlatformPubKeyPEM = fix.platformCertPEM
	if _, err := NewGateway(certCfg); err != nil {
		t.Fatalf("valid CERTIFICATE PEM should succeed: %v", err)
	}

	tmpDir := t.TempDir()
	privFile := filepath.Join(tmpDir, "priv.pem")
	certFile := filepath.Join(tmpDir, "cert.pem")
	if err := os.WriteFile(privFile, []byte(fix.merchantPrivPEM), 0o600); err != nil {
		t.Fatalf("write priv file: %v", err)
	}
	if err := os.WriteFile(certFile, []byte(fix.platformCertPEM), 0o600); err != nil {
		t.Fatalf("write cert file: %v", err)
	}
	pathCfg := fix.validConfig("https://example.test", nil)
	pathCfg.WeChatPrivateKeyPEM = ""
	pathCfg.WeChatPrivateKeyPath = privFile
	pathCfg.WeChatPlatformPubKeyPEM = ""
	pathCfg.WeChatPlatformPubKeyPath = certFile
	if _, err := NewGateway(pathCfg); err != nil {
		t.Fatalf("file path PEM loading should succeed: %v", err)
	}

	escapedCfg := fix.validConfig("https://example.test", nil)
	escapedCfg.WeChatPrivateKeyPEM = strings.ReplaceAll(fix.merchantPrivPEM, "\n", `\n`)
	if _, err := NewGateway(escapedCfg); err != nil {
		t.Fatalf("escaped newline PEM should succeed: %v", err)
	}

	// 2. Fail-Closed 矩阵：任意关键项缺失或非法均必须报错阻止启动。
	cases := []struct {
		name   string
		mutate func(*Config)
	}{
		{"missing_mchid", func(c *Config) { c.WeChatMchID = "" }},
		{"missing_appid", func(c *Config) { c.WeChatAppID = "" }},
		{"missing_mch_serial", func(c *Config) { c.WeChatMchSerialNo = "" }},
		{"missing_apiv3_key", func(c *Config) { c.WeChatAPIV3Key = "" }},
		{"short_apiv3_key", func(c *Config) { c.WeChatAPIV3Key = "short_key_only_20byt" }},
		{"long_apiv3_key", func(c *Config) { c.WeChatAPIV3Key = "0123456789abcdef0123456789abcdef_extra" }},
		{"missing_priv_key", func(c *Config) { c.WeChatPrivateKeyPEM = ""; c.WeChatPrivateKeyPath = "" }},
		{"corrupt_priv_key", func(c *Config) { c.WeChatPrivateKeyPEM = "NOT A PEM" }},
		{"missing_platform_pub", func(c *Config) { c.WeChatPlatformPubKeyPEM = ""; c.WeChatPlatformPubKeyPath = "" }},
		{"corrupt_platform_pub", func(c *Config) {
			c.WeChatPlatformPubKeyPEM = "-----BEGIN CERTIFICATE-----\nYmFk\n-----END CERTIFICATE-----"
		}},
		{"unsupported_provider", func(c *Config) { c.Provider = "alipay_unknown" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := fix.validConfig("https://example.test", nil)
			tc.mutate(&cfg)
			if _, err := NewGateway(cfg); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}

func TestWeChatPayV3NativeJSAPICryptoAndGuards(t *testing.T) {
	fix := generateTestRSAFixture(t)
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)

	var nativeHits, jsapiHits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		verifyOutboundWeChatSignature(t, &fix.merchantPriv.PublicKey, r, body, fix.mchID, fix.mchSerial)

		var payload map[string]any
		_ = json.Unmarshal(body, &payload)

		switch r.URL.Path {
		case "/v3/pay/transactions/native":
			nativeHits.Add(1)
			if payload["appid"] != fix.appID || payload["mchid"] != fix.mchID {
				t.Errorf("native payload appid/mchid mismatch: %+v", payload)
			}
			writeJSON(w, http.StatusOK, map[string]string{
				"code_url": "weixin://wxpay/bizpayurl?pr=TEST_NATIVE_QR",
			})
		case "/v3/pay/transactions/jsapi":
			jsapiHits.Add(1)
			payer, _ := payload["payer"].(map[string]any)
			if payer == nil || payer["openid"] != "mp_openid_alice_001" {
				t.Errorf("jsapi payer.openid mismatch: %+v", payload)
			}
			writeJSON(w, http.StatusOK, map[string]string{
				"prepay_id": "wx20261219prepayid001",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	db := openTestSQLite(t)
	store, err := NewStore(db)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cfg := fix.validConfig(upstream.URL, func() time.Time { return now })
	gw, err := NewGateway(cfg)
	if err != nil {
		t.Fatalf("NewGateway: %v", err)
	}
	svc := NewService(store, gw, defaultMockCatalog(), newMockFulfiller(t, db), cfg)
	h := NewHandlers(svc, headerIdentityProvider{})
	mux := http.NewServeMux()
	h.Register(mux)

	// 1. wechat_v3 模式下拒绝 channel="sandbox"（400）。
	req := httptest.NewRequest(http.MethodPost, "/api/billing/orders", bytes.NewBufferString(`{"sku":"credits_50","channel":"sandbox"}`))
	req.Header.Set("X-Test-User", "u_alice")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("channel=sandbox in wechat_v3 status = %d, want 400", rec.Code)
	}

	// 2. wechat_v3 模式下沙箱支付接口返回 403。
	req = httptest.NewRequest(http.MethodPost, "/api/billing/sandbox/pay/DM20261219000000deadbeef", nil)
	req.Header.Set("X-Test-User", "u_alice")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("sandbox pay in wechat_v3 status = %d, want 403", rec.Code)
	}

	// 3. Native 下单：校验出站签名与返回的 code_url。
	req = httptest.NewRequest(http.MethodPost, "/api/billing/orders", bytes.NewBufferString(`{"sku":"credits_50","channel":"native"}`))
	req.Header.Set("X-Test-User", "u_alice")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("native create order status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var nativeResp struct {
		Order        Order              `json:"order"`
		PayURL       string             `json:"pay_url"`
		PrepayParams *JSAPIPrepayParams `json:"prepay_params"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &nativeResp)
	if nativeResp.PayURL != "weixin://wxpay/bizpayurl?pr=TEST_NATIVE_QR" || nativeResp.Order.Channel != ChannelNative {
		t.Fatalf("unexpected native resp: %+v", nativeResp)
	}
	if nativeHits.Load() != 1 {
		t.Fatalf("expected 1 native hit, got %d", nativeHits.Load())
	}

	// 4. JSAPI 下单但服务端无 MPOpenID → 返回 400，且绝不调用上游。
	req = httptest.NewRequest(http.MethodPost, "/api/billing/orders", bytes.NewBufferString(`{"sku":"credits_50","channel":"jsapi"}`))
	req.Header.Set("X-Test-User", "u_alice")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("jsapi without mp_openid status = %d, want 400", rec.Code)
	}
	if jsapiHits.Load() != 0 {
		t.Fatalf("jsapi without mp_openid should not call upstream")
	}

	// 5. JSAPI 下单（携带服务端 MPOpenID）→ 校验二次 RSA 签名合法性。
	req = httptest.NewRequest(http.MethodPost, "/api/billing/orders", bytes.NewBufferString(`{"sku":"credits_50","channel":"jsapi"}`))
	req.Header.Set("X-Test-User", "u_alice")
	req.Header.Set("X-Test-MPOpenID", "mp_openid_alice_001")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("jsapi create order status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var jsResp struct {
		Order        Order              `json:"order"`
		PrepayParams *JSAPIPrepayParams `json:"prepay_params"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &jsResp)
	if jsResp.PrepayParams == nil || jsResp.PrepayParams.Package != "prepay_id=wx20261219prepayid001" || jsResp.PrepayParams.SignType != "RSA" {
		t.Fatalf("unexpected jsapi prepay_params: %+v", jsResp.PrepayParams)
	}
	// 用商户公钥验证二次签名 paySign。
	paySignBytes, err := base64.StdEncoding.DecodeString(jsResp.PrepayParams.PaySign)
	if err != nil {
		t.Fatalf("decode paySign: %v", err)
	}
	paySignMsg := fmt.Sprintf("%s\n%s\n%s\n%s\n", fix.appID, jsResp.PrepayParams.TimeStamp, jsResp.PrepayParams.NonceStr, jsResp.PrepayParams.Package)
	payDigest := sha256.Sum256([]byte(paySignMsg))
	if err := rsa.VerifyPKCS1v15(&fix.merchantPriv.PublicKey, crypto.SHA256, payDigest[:], paySignBytes); err != nil {
		t.Fatalf("jsapi paySign RSA verification failed: %v", err)
	}
}

func TestWeChatPayV3WebhookSecurityMatrixAndIdempotency(t *testing.T) {
	fix := generateTestRSAFixture(t)
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"code_url": "weixin://wxpay/qr"})
	}))
	defer upstream.Close()

	db := openTestSQLite(t)
	store, err := NewStore(db)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	// 故意使用 X.509 CERTIFICATE PEM 验证平台证书解析路径。
	cfg := fix.validConfig(upstream.URL, func() time.Time { return now })
	cfg.WeChatPlatformPubKeyPEM = fix.platformCertPEM
	gw, err := NewGateway(cfg)
	if err != nil {
		t.Fatalf("NewGateway: %v", err)
	}
	fulfiller := newMockFulfiller(t, db)
	svc := NewService(store, gw, defaultMockCatalog(), fulfiller, cfg)
	h := NewHandlers(svc, headerIdentityProvider{})
	mux := http.NewServeMux()
	h.Register(mux)

	ord, err := svc.CreateOrder(context.Background(), CallerInfo{
		UserID:        "u_alice",
		Role:          RoleUser,
		Authenticated: true,
	}, "credits_50", ChannelNative)
	if err != nil {
		t.Fatalf("CreateOrder: %v", err)
	}

	baseTx := func() map[string]any {
		return map[string]any{
			"appid":          fix.appID,
			"mchid":          fix.mchID,
			"out_trade_no":   ord.OrderNo,
			"transaction_id": "420000202612190001",
			"trade_state":    "SUCCESS",
			"success_time":   now.Format(time.RFC3339),
			"amount": map[string]any{
				"total":       990,
				"payer_total": 990,
				"currency":    "CNY",
			},
		}
	}

	postWebhook := func(rawBody []byte, hdrs http.Header) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/billing/webhooks/wechat", bytes.NewReader(rawBody))
		for k, vals := range hdrs {
			for _, v := range vals {
				req.Header.Add(k, v)
			}
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	// 1. 伪造签名 → 401。
	body, hdrs := buildSignedWeChatNotify(t, fix.platformPriv, fix.apiV3Key, fix.platformSerial, now.Unix(), baseTx())
	hdrs.Set("Wechatpay-Signature", base64.StdEncoding.EncodeToString([]byte("forged-signature")))
	if rec := postWebhook(body, hdrs); rec.Code != http.StatusUnauthorized {
		t.Fatalf("forged signature status = %d, want 401", rec.Code)
	}

	// 2. 序列号不匹配 → 401。
	body, hdrs = buildSignedWeChatNotify(t, fix.platformPriv, fix.apiV3Key, "WRONG_SERIAL", now.Unix(), baseTx())
	if rec := postWebhook(body, hdrs); rec.Code != http.StatusUnauthorized {
		t.Fatalf("serial mismatch status = %d, want 401", rec.Code)
	}

	// 3. 超时重放（>300s 过去与 >300s 未来）→ 401。
	body, hdrs = buildSignedWeChatNotify(t, fix.platformPriv, fix.apiV3Key, fix.platformSerial, now.Unix()-301, baseTx())
	if rec := postWebhook(body, hdrs); rec.Code != http.StatusUnauthorized {
		t.Fatalf("stale replay (>300s) status = %d, want 401", rec.Code)
	}
	body, hdrs = buildSignedWeChatNotify(t, fix.platformPriv, fix.apiV3Key, fix.platformSerial, now.Unix()+301, baseTx())
	if rec := postWebhook(body, hdrs); rec.Code != http.StatusUnauthorized {
		t.Fatalf("future replay (>300s) status = %d, want 401", rec.Code)
	}

	// 4. 错误 APIv3Key 加密（AES-256-GCM 认证失败）→ 401。
	body, hdrs = buildSignedWeChatNotify(t, fix.platformPriv, "fedcba9876543210fedcba9876543210", fix.platformSerial, now.Unix(), baseTx())
	if rec := postWebhook(body, hdrs); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong aes key status = %d, want 401", rec.Code)
	}

	// 5. appid / mchid / currency / amount.total 篡改均返回 400。
	tamperCases := []struct {
		name   string
		mutate func(map[string]any)
	}{
		{"wrong_appid", func(m map[string]any) { m["appid"] = "wx_evil_appid" }},
		{"wrong_mchid", func(m map[string]any) { m["mchid"] = "9999999999" }},
		{"wrong_currency", func(m map[string]any) { m["amount"].(map[string]any)["currency"] = "USD" }},
		{"empty_currency", func(m map[string]any) { m["amount"].(map[string]any)["currency"] = "" }},
		{"wrong_amount", func(m map[string]any) { m["amount"].(map[string]any)["total"] = 1 }},
	}
	for _, tc := range tamperCases {
		t.Run(tc.name, func(t *testing.T) {
			tx := baseTx()
			tc.mutate(tx)
			b, h := buildSignedWeChatNotify(t, fix.platformPriv, fix.apiV3Key, fix.platformSerial, now.Unix(), tx)
			rec := postWebhook(b, h)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("%s status = %d, want 400 (body=%s)", tc.name, rec.Code, rec.Body.String())
			}
		})
	}
	if fulfiller.Calls() != 0 {
		t.Fatalf("tampered webhooks should never fulfill; calls=%d", fulfiller.Calls())
	}

	// 6. 合法回调 → 200 {"code":"SUCCESS","message":"成功"} + 订单 paid + 履约 1 次。
	body, hdrs = buildSignedWeChatNotify(t, fix.platformPriv, fix.apiV3Key, fix.platformSerial, now.Unix(), baseTx())
	rec := postWebhook(body, hdrs)
	if rec.Code != http.StatusOK {
		t.Fatalf("valid webhook status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var ack map[string]string
	_ = json.Unmarshal(rec.Body.Bytes(), &ack)
	if ack["code"] != "SUCCESS" || ack["message"] != "成功" {
		t.Fatalf("unexpected webhook ack: %+v", ack)
	}
	got, err := store.Get(ord.OrderNo)
	if err != nil || got.Status != StatusPaid || got.ProviderTradeNo != "420000202612190001" {
		t.Fatalf("order after valid webhook: %+v err=%v", got, err)
	}
	if fulfiller.Calls() != 1 || fulfiller.creditsByU["u_alice"] != 50 {
		t.Fatalf("fulfiller calls=%d credits=%d, want 1/50", fulfiller.Calls(), fulfiller.creditsByU["u_alice"])
	}

	// 7. 合法回调重放 → 200 幂等且绝不双发。
	rec = postWebhook(body, hdrs)
	if rec.Code != http.StatusOK {
		t.Fatalf("duplicate valid webhook status = %d, want 200", rec.Code)
	}
	if fulfiller.Calls() != 1 || fulfiller.creditsByU["u_alice"] != 50 {
		t.Fatalf("duplicate webhook caused double fulfillment: calls=%d credits=%d", fulfiller.Calls(), fulfiller.creditsByU["u_alice"])
	}
}

func TestWeChatPayV3QueryOrderSyncAndReconcile(t *testing.T) {
	fix := generateTestRSAFixture(t)
	var nowUnix atomic.Int64
	baseNow := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	nowUnix.Store(baseNow.Unix())

	// 通过 map 控制每笔订单在模拟微信侧的状态。
	orderStates := map[string]string{}
	var queryHits atomic.Int32

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		verifyOutboundWeChatSignature(t, &fix.merchantPriv.PublicKey, r, body, fix.mchID, fix.mchSerial)

		if r.URL.Path == "/v3/pay/transactions/native" {
			writeJSON(w, http.StatusOK, map[string]string{"code_url": "weixin://wxpay/qr"})
			return
		}
		if strings.HasPrefix(r.URL.Path, "/v3/pay/transactions/out-trade-no/") {
			queryHits.Add(1)
			orderNo := strings.TrimPrefix(r.URL.Path, "/v3/pay/transactions/out-trade-no/")
			if r.URL.Query().Get("mchid") != fix.mchID {
				t.Errorf("query mchid=%q want %q", r.URL.Query().Get("mchid"), fix.mchID)
			}
			state := orderStates[orderNo]
			if state == "" {
				state = "NOTPAY"
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"appid":          fix.appID,
				"mchid":          fix.mchID,
				"out_trade_no":   orderNo,
				"transaction_id": "WX_QUERY_" + orderNo,
				"trade_state":    state,
				"success_time":   time.Unix(nowUnix.Load(), 0).UTC().Format(time.RFC3339),
				"amount": map[string]any{
					"total":    990,
					"currency": "CNY",
				},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer upstream.Close()

	db := openTestSQLite(t)
	store, err := NewStore(db)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cfg := fix.validConfig(upstream.URL, func() time.Time { return time.Unix(nowUnix.Load(), 0).UTC() })
	cfg.OrderTTL = 10 * time.Minute
	cfg.SyncCooldown = 3 * time.Second
	gw, err := NewGateway(cfg)
	if err != nil {
		t.Fatalf("NewGateway: %v", err)
	}
	fulfiller := newMockFulfiller(t, db)
	svc := NewService(store, gw, defaultMockCatalog(), fulfiller, cfg)
	h := NewHandlers(svc, headerIdentityProvider{})
	mux := http.NewServeMux()
	h.Register(mux)

	caller := CallerInfo{UserID: "u_alice", Role: RoleUser, Authenticated: true}

	// 订单 A：通过 GET /api/billing/orders/{no}?sync=1 主动查单补单。
	ordA, err := svc.CreateOrder(context.Background(), caller, "credits_50", ChannelNative)
	if err != nil {
		t.Fatalf("create ordA: %v", err)
	}
	orderStates[ordA.OrderNo] = "NOTPAY"

	// 首次 sync=1 查单仍为 NOTPAY。
	req := httptest.NewRequest(http.MethodGet, "/api/billing/orders/"+ordA.OrderNo+"?sync=1", nil)
	req.Header.Set("X-Test-User", "u_alice")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || queryHits.Load() != 1 {
		t.Fatalf("first sync status=%d hits=%d", rec.Code, queryHits.Load())
	}

	// 3 秒冷却期内再次 sync=1 不触发上游请求。
	orderStates[ordA.OrderNo] = "SUCCESS"
	nowUnix.Store(baseNow.Add(1 * time.Second).Unix())
	req = httptest.NewRequest(http.MethodGet, "/api/billing/orders/"+ordA.OrderNo+"?sync=1", nil)
	req.Header.Set("X-Test-User", "u_alice")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if queryHits.Load() != 1 {
		t.Fatalf("sync cooldown did not throttle; hits=%d", queryHits.Load())
	}

	// 超过 3 秒冷却期后 sync=1 查到 SUCCESS 并立即原子履约。
	nowUnix.Store(baseNow.Add(4 * time.Second).Unix())
	req = httptest.NewRequest(http.MethodGet, "/api/billing/orders/"+ordA.OrderNo+"?sync=1", nil)
	req.Header.Set("X-Test-User", "u_alice")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	var getResp struct {
		Order Order `json:"order"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &getResp)
	if getResp.Order.Status != StatusPaid || fulfiller.Calls() != 1 {
		t.Fatalf("sync=1 should complete paid order: status=%s calls=%d", getResp.Order.Status, fulfiller.Calls())
	}

	// 订单 B（已过期但微信侧已付）& 订单 C（已过期且微信侧未付）→ ReconcileExpired 分别补单与关单。
	ordB, err := svc.CreateOrder(context.Background(), caller, "credits_50", ChannelNative)
	if err != nil {
		t.Fatalf("create ordB: %v", err)
	}
	ordC, err := svc.CreateOrder(context.Background(), caller, "credits_50", ChannelNative)
	if err != nil {
		t.Fatalf("create ordC: %v", err)
	}
	orderStates[ordB.OrderNo] = "SUCCESS"
	orderStates[ordC.OrderNo] = "NOTPAY"

	nowUnix.Store(baseNow.Add(20 * time.Minute).Unix())
	paidCount, closedCount, err := svc.ReconcileExpired(context.Background())
	if err != nil {
		t.Fatalf("ReconcileExpired: %v", err)
	}
	if paidCount != 1 || closedCount != 1 {
		t.Fatalf("reconcile paid=%d closed=%d, want 1/1", paidCount, closedCount)
	}
	gotB, _ := store.Get(ordB.OrderNo)
	gotC, _ := store.Get(ordC.OrderNo)
	if gotB.Status != StatusPaid || gotC.Status != StatusClosed {
		t.Fatalf("post-reconcile status B=%s C=%s, want paid/closed", gotB.Status, gotC.Status)
	}
	if fulfiller.Calls() != 2 || fulfiller.creditsByU["u_alice"] != 100 {
		t.Fatalf("post-reconcile fulfiller calls=%d credits=%d, want 2/100", fulfiller.Calls(), fulfiller.creditsByU["u_alice"])
	}
}

func TestWeChatPayV3DualAppIDIsolationAndFallback(t *testing.T) {
	// 1. 环境变量回落规则校验：
	// WECHAT_PAY_NATIVE_APP_ID -> WECHAT_PAY_APP_ID
	// WECHAT_PAY_JSAPI_APP_ID  -> WECHAT_MP_APP_ID -> WECHAT_PAY_APP_ID
	t.Run("env_explicit_dual_appids", func(t *testing.T) {
		t.Setenv("WECHAT_PAY_APP_ID", "wx_base_app")
		t.Setenv("WECHAT_MP_APP_ID", "wx_mp_app")
		t.Setenv("WECHAT_PAY_NATIVE_APP_ID", "wx_native_only")
		t.Setenv("WECHAT_PAY_JSAPI_APP_ID", "wx_jsapi_only")
		cfg := ConfigFromEnv()
		if cfg.WeChatNativeAppID != "wx_native_only" || cfg.WeChatJSAPIAppID != "wx_jsapi_only" {
			t.Fatalf("explicit dual appids mismatch: native=%q jsapi=%q", cfg.WeChatNativeAppID, cfg.WeChatJSAPIAppID)
		}
	})
	t.Run("env_fallback_to_mp_and_base", func(t *testing.T) {
		t.Setenv("WECHAT_PAY_APP_ID", "wx_base_app")
		t.Setenv("WECHAT_MP_APP_ID", "wx_mp_app")
		t.Setenv("WECHAT_PAY_NATIVE_APP_ID", "")
		t.Setenv("WECHAT_PAY_JSAPI_APP_ID", "")
		cfg := ConfigFromEnv()
		if cfg.WeChatNativeAppID != "wx_base_app" || cfg.WeChatJSAPIAppID != "wx_mp_app" {
			t.Fatalf("fallback to mp/base mismatch: native=%q jsapi=%q", cfg.WeChatNativeAppID, cfg.WeChatJSAPIAppID)
		}
	})
	t.Run("env_jsapi_fallback_to_base_when_mp_empty", func(t *testing.T) {
		t.Setenv("WECHAT_PAY_APP_ID", "wx_base_app")
		t.Setenv("WECHAT_MP_APP_ID", "")
		t.Setenv("WECHAT_PAY_NATIVE_APP_ID", "")
		t.Setenv("WECHAT_PAY_JSAPI_APP_ID", "")
		cfg := ConfigFromEnv()
		if cfg.WeChatNativeAppID != "wx_base_app" || cfg.WeChatJSAPIAppID != "wx_base_app" {
			t.Fatalf("fallback to base mismatch: native=%q jsapi=%q", cfg.WeChatNativeAppID, cfg.WeChatJSAPIAppID)
		}
	})

	// 2. 双通道独立 AppID 预下单 + 二次签名 + 回调/查单双 AppID 放行校验。
	fix := generateTestRSAFixture(t)
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	nativeAppID := "wx_web_native_appid_001"
	jsapiAppID := "wx_mini_jsapi_appid_002"

	var gotNativeAppID, gotJSAPIAppID string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		verifyOutboundWeChatSignature(t, &fix.merchantPriv.PublicKey, r, body, fix.mchID, fix.mchSerial)
		var payload map[string]any
		_ = json.Unmarshal(body, &payload)

		switch r.URL.Path {
		case "/v3/pay/transactions/native":
			gotNativeAppID, _ = payload["appid"].(string)
			writeJSON(w, http.StatusOK, map[string]string{"code_url": "weixin://wxpay/native_dual"})
		case "/v3/pay/transactions/jsapi":
			gotJSAPIAppID, _ = payload["appid"].(string)
			writeJSON(w, http.StatusOK, map[string]string{"prepay_id": "wx_dual_prepay_id_002"})
		default:
			if strings.HasPrefix(r.URL.Path, "/v3/pay/transactions/out-trade-no/") {
				orderNo := strings.TrimPrefix(r.URL.Path, "/v3/pay/transactions/out-trade-no/")
				respAppID := nativeAppID
				if strings.HasPrefix(orderNo, "JS_") {
					respAppID = jsapiAppID
				}
				writeJSON(w, http.StatusOK, map[string]any{
					"appid":          respAppID,
					"mchid":          fix.mchID,
					"out_trade_no":   orderNo,
					"transaction_id": "WX_" + orderNo,
					"trade_state":    "SUCCESS",
					"success_time":   now.Format(time.RFC3339),
					"amount":         map[string]any{"total": 990, "currency": "CNY"},
				})
				return
			}
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	cfg := fix.validConfig(upstream.URL, func() time.Time { return now })
	cfg.WeChatAppID = ""
	cfg.WeChatNativeAppID = nativeAppID
	cfg.WeChatJSAPIAppID = jsapiAppID

	gw, err := NewWeChatPayV3Gateway(cfg)
	if err != nil {
		t.Fatalf("NewWeChatPayV3Gateway dual appid: %v", err)
	}
	if gw.NativeAppID() != nativeAppID || gw.JSAPIAppID() != jsapiAppID {
		t.Fatalf("gateway appids mismatch: native=%q jsapi=%q", gw.NativeAppID(), gw.JSAPIAppID())
	}

	// Native 通道必须使用 nativeAppID
	nativeRes, err := gw.CreateNativeOrder(context.Background(), PrepayRequest{
		OrderNo:   "NAT_001",
		Title:     "体验积分包",
		AmountFen: 990,
		Currency:  CurrencyCNY,
		Channel:   ChannelNative,
		ExpiresAt: now.Add(30 * time.Minute),
	})
	if err != nil || nativeRes.PayURL != "weixin://wxpay/native_dual" {
		t.Fatalf("CreateNativeOrder failed: res=%+v err=%v", nativeRes, err)
	}
	if gotNativeAppID != nativeAppID {
		t.Fatalf("native request appid=%q, want %q", gotNativeAppID, nativeAppID)
	}

	// JSAPI 通道必须使用 jsapiAppID 且二次签名 paySign 使用 jsapiAppID
	jsRes, err := gw.CreateJSAPIOrder(context.Background(), PrepayRequest{
		OrderNo:     "JS_002",
		Title:       "体验积分包",
		AmountFen:   990,
		Currency:    CurrencyCNY,
		Channel:     ChannelJSAPI,
		PayerOpenID: "mp_openid_dual_002",
		ExpiresAt:   now.Add(30 * time.Minute),
	})
	if err != nil || jsRes.PrepayParams == nil {
		t.Fatalf("CreateJSAPIOrder failed: res=%+v err=%v", jsRes, err)
	}
	if gotJSAPIAppID != jsapiAppID {
		t.Fatalf("jsapi request appid=%q, want %q", gotJSAPIAppID, jsapiAppID)
	}
	sigBytes, err := base64.StdEncoding.DecodeString(jsRes.PrepayParams.PaySign)
	if err != nil {
		t.Fatalf("decode paySign: %v", err)
	}
	jsSignMsg := fmt.Sprintf("%s\n%s\n%s\n%s\n", jsapiAppID, jsRes.PrepayParams.TimeStamp, jsRes.PrepayParams.NonceStr, jsRes.PrepayParams.Package)
	jsDigest := sha256.Sum256([]byte(jsSignMsg))
	if err := rsa.VerifyPKCS1v15(&fix.merchantPriv.PublicKey, crypto.SHA256, jsDigest[:], sigBytes); err != nil {
		t.Fatalf("jsapi paySign must be signed with jsapiAppID: %v", err)
	}

	// 回调与查单均允许 nativeAppID 与 jsapiAppID，并拒绝陌生 AppID
	for _, app := range []string{nativeAppID, jsapiAppID} {
		raw, hdrs := buildSignedWeChatNotify(t, fix.platformPriv, fix.apiV3Key, fix.platformSerial, now.Unix(), map[string]any{
			"appid":          app,
			"mchid":          fix.mchID,
			"out_trade_no":   "NAT_001",
			"transaction_id": "TX_" + app,
			"trade_state":    "SUCCESS",
			"success_time":   now.Format(time.RFC3339),
			"amount":         map[string]any{"total": 990, "currency": "CNY"},
		})
		req := httptest.NewRequest(http.MethodPost, "/api/billing/webhooks/wechat", bytes.NewReader(raw))
		req.Header = hdrs
		if _, err := gw.VerifyAndParseNotify(req, raw); err != nil {
			t.Fatalf("notify with allowed appid %s should succeed: %v", app, err)
		}
	}
	rawEvil, hdrsEvil := buildSignedWeChatNotify(t, fix.platformPriv, fix.apiV3Key, fix.platformSerial, now.Unix(), map[string]any{
		"appid":          "wx_evil_unknown",
		"mchid":          fix.mchID,
		"out_trade_no":   "NAT_001",
		"transaction_id": "TX_EVIL",
		"trade_state":    "SUCCESS",
		"success_time":   now.Format(time.RFC3339),
		"amount":         map[string]any{"total": 990, "currency": "CNY"},
	})
	reqEvil := httptest.NewRequest(http.MethodPost, "/api/billing/webhooks/wechat", bytes.NewReader(rawEvil))
	reqEvil.Header = hdrsEvil
	if _, err := gw.VerifyAndParseNotify(reqEvil, rawEvil); err == nil {
		t.Fatal("notify with unknown appid should be rejected")
	}

	if qRes, err := gw.QueryOrder(context.Background(), "JS_002"); err != nil || qRes.AppID != jsapiAppID {
		t.Fatalf("QueryOrder jsapi failed: res=%+v err=%v", qRes, err)
	}
}

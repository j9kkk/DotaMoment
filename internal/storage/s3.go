package storage

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	awsAlgorithm     = "AWS4-HMAC-SHA256"
	awsServiceS3     = "s3"
	awsRequestSuffix = "aws4_request"
	unsignedPayload  = "UNSIGNED-PAYLOAD"
	emptyPayloadHash = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"

	maxPresignExpiresSec = 7 * 24 * 60 * 60 // AWS SigV4 预签名最长 7 天
)

// S3Provider 基于纯 Go 标准库实现 AWS Signature Version 4，兼容 AWS S3、阿里云 OSS、腾讯云 COS、R2 与 MinIO。
type S3Provider struct {
	endpoint        *url.URL
	region          string
	bucket          string
	accessKeyID     string
	secretAccessKey string
	keyPrefix       string
	pathStyle       bool
	publicBaseURL   string
	presignTTL      time.Duration
	client          *http.Client
	now             func() time.Time
}

var (
	_ Provider        = (*S3Provider)(nil)
	_ MasterPresigner = (*S3Provider)(nil)
)

// NewS3 校验配置并构造 S3Provider。
func NewS3(cfg S3Config) (*S3Provider, error) {
	rawEndpoint := strings.TrimSpace(cfg.Endpoint)
	if rawEndpoint == "" {
		return nil, errors.New("storage s3: endpoint is required")
	}
	u, err := url.Parse(rawEndpoint)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("storage s3: invalid endpoint %q", rawEndpoint)
	}
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	u.RawQuery = ""
	u.Fragment = ""

	bucket := strings.TrimSpace(cfg.Bucket)
	if bucket == "" || strings.ContainsAny(bucket, "/\\ \t\r\n") {
		return nil, fmt.Errorf("storage s3: invalid bucket %q", cfg.Bucket)
	}
	region := strings.TrimSpace(cfg.Region)
	if region == "" {
		return nil, errors.New("storage s3: region is required")
	}
	accessKey := strings.TrimSpace(cfg.AccessKeyID)
	secretKey := strings.TrimSpace(cfg.SecretAccessKey)
	if accessKey == "" || secretKey == "" {
		return nil, errors.New("storage s3: access key and secret key are required")
	}

	prefix := strings.Trim(strings.TrimSpace(cfg.KeyPrefix), "/")
	if prefix != "" {
		if _, err := validateKey(prefix); err != nil {
			return nil, fmt.Errorf("storage s3: invalid key prefix %q: %w", cfg.KeyPrefix, err)
		}
	}

	publicBase := strings.TrimRight(strings.TrimSpace(cfg.PublicBaseURL), "/")
	if publicBase != "" {
		pu, err := url.Parse(publicBase)
		if err != nil || (pu.Scheme != "http" && pu.Scheme != "https") || pu.Host == "" {
			return nil, fmt.Errorf("storage s3: invalid public base url %q", cfg.PublicBaseURL)
		}
	}

	ttl := cfg.PresignTTL
	if ttl <= 0 {
		ttl = DefaultPresignTTL
	}

	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Minute}
	}

	return &S3Provider{
		endpoint:        u,
		region:          region,
		bucket:          bucket,
		accessKeyID:     accessKey,
		secretAccessKey: secretKey,
		keyPrefix:       prefix,
		pathStyle:       cfg.PathStyle,
		publicBaseURL:   publicBase,
		presignTTL:      ttl,
		client:          client,
		now:             time.Now,
	}, nil
}

// Name 返回 "s3"。
func (p *S3Provider) Name() string { return BackendS3 }

// HasPublicBaseURL 报告是否配置了固定公开/CDN 域名（无需预签名）。
func (p *S3Provider) HasPublicBaseURL() bool { return p.publicBaseURL != "" }

// Put 使用 SigV4 签名向对象存储上传指定 key，显式发送 Content-Length 与 Content-Type 以兼容 OSS/COS。
func (p *S3Provider) Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) error {
	fullKey, err := p.fullKey(key)
	if err != nil {
		return err
	}
	if size < 0 {
		inferred, ok := inferReaderSize(r)
		if !ok {
			return errors.New("storage s3 put: content size must be non-negative")
		}
		size = inferred
	}
	if size > 0 && r == nil {
		return errors.New("storage s3 put: nil reader with positive size")
	}

	objURL, canonicalURI := p.buildObjectURL(fullKey)
	var body io.Reader = http.NoBody
	if size > 0 {
		body = r
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPut, objURL.String(), body)
	if err != nil {
		return fmt.Errorf("storage s3 put build request: %w", err)
	}
	req.URL.RawPath = canonicalURI
	req.ContentLength = size

	ct := strings.TrimSpace(contentType)
	if ct == "" {
		ct = "application/octet-stream"
	}
	req.Header.Set("Content-Type", ct)

	p.signRequest(req, canonicalURI, unsignedPayload)

	resp, err := p.client.Do(req)
	if err != nil {
		return fmt.Errorf("storage s3 put %q: %w", fullKey, err)
	}
	defer drainAndClose(resp.Body)

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := readErrorSnippet(resp.Body)
		return fmt.Errorf("storage s3 put %q: unexpected status %d: %s", fullKey, resp.StatusCode, msg)
	}
	return nil
}

// Delete 使用 SigV4 签名删除对象；404 视为幂等成功。
func (p *S3Provider) Delete(ctx context.Context, key string) error {
	fullKey, err := p.fullKey(key)
	if err != nil {
		return err
	}
	objURL, canonicalURI := p.buildObjectURL(fullKey)

	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, objURL.String(), http.NoBody)
	if err != nil {
		return fmt.Errorf("storage s3 delete build request: %w", err)
	}
	req.URL.RawPath = canonicalURI
	p.signRequest(req, canonicalURI, emptyPayloadHash)

	resp, err := p.client.Do(req)
	if err != nil {
		return fmt.Errorf("storage s3 delete %q: %w", fullKey, err)
	}
	defer drainAndClose(resp.Body)

	if resp.StatusCode == http.StatusNotFound || (resp.StatusCode >= 200 && resp.StatusCode < 300) {
		return nil
	}
	msg := readErrorSnippet(resp.Body)
	return fmt.Errorf("storage s3 delete %q: unexpected status %d: %s", fullKey, resp.StatusCode, msg)
}

// PublicURL 返回对象的对外访问地址：
// 若配置了 PublicBaseURL 则直接拼接公开/CDN 路径；否则签发 AWS SigV4 GET 预签名 URL。
func (p *S3Provider) PublicURL(key string, ttl time.Duration) (string, error) {
	fullKey, err := p.fullKey(key)
	if err != nil {
		return "", err
	}
	if p.publicBaseURL != "" {
		return p.publicBaseURL + "/" + encodeURIPath(fullKey), nil
	}
	return p.presignMethodURL(http.MethodGet, fullKey, ttl)
}

// PresignGet 始终签发 AWS SigV4 GET 预签名 URL（忽略 PublicBaseURL，供内部 Worker 私有拉取母带）。
func (p *S3Provider) PresignGet(key string, ttl time.Duration) (string, error) {
	fullKey, err := p.fullKey(key)
	if err != nil {
		return "", err
	}
	return p.presignMethodURL(http.MethodGet, fullKey, ttl)
}

// PresignPut 签发 AWS SigV4 PUT 预签名 URL（仅签 host，兼容任意 Content-Type 直传）。
func (p *S3Provider) PresignPut(key, _ string, ttl time.Duration) (string, error) {
	fullKey, err := p.fullKey(key)
	if err != nil {
		return "", err
	}
	return p.presignMethodURL(http.MethodPut, fullKey, ttl)
}

func (p *S3Provider) presignMethodURL(method, fullKey string, ttl time.Duration) (string, error) {
	if ttl <= 0 {
		ttl = p.presignTTL
	}
	expiresSec := int64(ttl / time.Second)
	if expiresSec < 1 {
		expiresSec = 1
	}
	if expiresSec > maxPresignExpiresSec {
		expiresSec = maxPresignExpiresSec
	}

	objURL, canonicalURI := p.buildObjectURL(fullKey)
	host := canonicalHost(objURL.Scheme, objURL.Host)

	now := p.now().UTC()
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")
	scope := credentialScope(dateStamp, p.region)

	params := [][2]string{
		{"X-Amz-Algorithm", awsAlgorithm},
		{"X-Amz-Credential", p.accessKeyID + "/" + scope},
		{"X-Amz-Date", amzDate},
		{"X-Amz-Expires", strconv.FormatInt(expiresSec, 10)},
		{"X-Amz-SignedHeaders", "host"},
	}
	canonicalQuery := buildCanonicalQuery(params)
	canonicalHeaders := "host:" + host + "\n"
	canonicalReq := strings.Join([]string{
		method,
		canonicalURI,
		canonicalQuery,
		canonicalHeaders,
		"host",
		unsignedPayload,
	}, "\n")

	sig := p.computeSignature(dateStamp, amzDate, scope, canonicalReq)
	return fmt.Sprintf("%s://%s%s?%s&X-Amz-Signature=%s",
		objURL.Scheme,
		objURL.Host,
		canonicalURI,
		canonicalQuery,
		sig,
	), nil
}

func (p *S3Provider) fullKey(key string) (string, error) {
	clean, err := validateKey(key)
	if err != nil {
		return "", err
	}
	if p.keyPrefix == "" {
		return clean, nil
	}
	return p.keyPrefix + "/" + clean, nil
}

func (p *S3Provider) buildObjectURL(fullKey string) (*url.URL, string) {
	basePath := strings.TrimRight(p.endpoint.Path, "/")
	var host string
	var decodedPath string
	var encodedPath string

	if p.pathStyle {
		host = p.endpoint.Host
		decodedPath = basePath + "/" + p.bucket + "/" + fullKey
		encodedPath = encodeBasePath(basePath) + "/" + encodeURIComponent(p.bucket) + "/" + encodeURIPath(fullKey)
	} else {
		host = p.bucket + "." + p.endpoint.Host
		decodedPath = basePath + "/" + fullKey
		encodedPath = encodeBasePath(basePath) + "/" + encodeURIPath(fullKey)
	}

	u := &url.URL{
		Scheme:  p.endpoint.Scheme,
		Host:    host,
		Path:    decodedPath,
		RawPath: encodedPath,
	}
	return u, encodedPath
}

func (p *S3Provider) signRequest(req *http.Request, canonicalURI, payloadHash string) {
	now := p.now().UTC()
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")
	scope := credentialScope(dateStamp, p.region)

	host := canonicalHost(req.URL.Scheme, req.URL.Host)
	req.Host = host
	req.Header.Set("x-amz-date", amzDate)
	req.Header.Set("x-amz-content-sha256", payloadHash)

	headers := map[string]string{
		"host":                 host,
		"x-amz-content-sha256": payloadHash,
		"x-amz-date":           amzDate,
	}
	if ct := strings.TrimSpace(req.Header.Get("Content-Type")); ct != "" {
		headers["content-type"] = collapseSpaces(ct)
	}

	names := make([]string, 0, len(headers))
	for k := range headers {
		names = append(names, k)
	}
	sort.Strings(names)

	var canonicalHeaders strings.Builder
	for _, k := range names {
		canonicalHeaders.WriteString(k)
		canonicalHeaders.WriteByte(':')
		canonicalHeaders.WriteString(headers[k])
		canonicalHeaders.WriteByte('\n')
	}
	signedHeaders := strings.Join(names, ";")

	canonicalQuery := canonicalQueryFromURL(req.URL.Query())
	canonicalReq := strings.Join([]string{
		req.Method,
		canonicalURI,
		canonicalQuery,
		canonicalHeaders.String(),
		signedHeaders,
		payloadHash,
	}, "\n")

	sig := p.computeSignature(dateStamp, amzDate, scope, canonicalReq)
	authHeader := fmt.Sprintf("%s Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		awsAlgorithm,
		p.accessKeyID,
		scope,
		signedHeaders,
		sig,
	)
	req.Header.Set("Authorization", authHeader)
}

func (p *S3Provider) computeSignature(dateStamp, amzDate, scope, canonicalReq string) string {
	reqHash := sha256Hex([]byte(canonicalReq))
	stringToSign := strings.Join([]string{
		awsAlgorithm,
		amzDate,
		scope,
		reqHash,
	}, "\n")

	kDate := hmacSHA256([]byte("AWS4"+p.secretAccessKey), dateStamp)
	kRegion := hmacSHA256(kDate, p.region)
	kService := hmacSHA256(kRegion, awsServiceS3)
	kSigning := hmacSHA256(kService, awsRequestSuffix)
	return hex.EncodeToString(hmacSHA256(kSigning, stringToSign))
}

func credentialScope(dateStamp, region string) string {
	return dateStamp + "/" + region + "/" + awsServiceS3 + "/" + awsRequestSuffix
}

func hmacSHA256(key []byte, data string) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(data))
	return mac.Sum(nil)
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func canonicalHost(scheme, host string) string {
	h := strings.ToLower(strings.TrimSpace(host))
	if scheme == "http" {
		h = strings.TrimSuffix(h, ":80")
	} else if scheme == "https" {
		h = strings.TrimSuffix(h, ":443")
	}
	return h
}

func encodeBasePath(basePath string) string {
	trimmed := strings.Trim(basePath, "/")
	if trimmed == "" {
		return ""
	}
	return "/" + encodeURIPath(trimmed)
}

// encodeURIPath 按 AWS SigV4 / RFC 3986 编码 URI 路径（保留 "/" 分隔符）。
func encodeURIPath(p string) string {
	parts := strings.Split(p, "/")
	for i, seg := range parts {
		parts[i] = encodeURIComponent(seg)
	}
	return strings.Join(parts, "/")
}

// encodeURIComponent 按 RFC 3986 编码单段路径或查询参数（空格编为 %20，十六进制大写）。
func encodeURIComponent(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	const hexDigits = "0123456789ABCDEF"
	for i := 0; i < len(s); i++ {
		c := s[i]
		if isUnreserved(c) {
			b.WriteByte(c)
		} else {
			b.WriteByte('%')
			b.WriteByte(hexDigits[c>>4])
			b.WriteByte(hexDigits[c&0x0F])
		}
	}
	return b.String()
}

func isUnreserved(c byte) bool {
	return (c >= 'A' && c <= 'Z') ||
		(c >= 'a' && c <= 'z') ||
		(c >= '0' && c <= '9') ||
		c == '-' || c == '_' || c == '.' || c == '~'
}

func buildCanonicalQuery(params [][2]string) string {
	if len(params) == 0 {
		return ""
	}
	encoded := make([][2]string, len(params))
	for i, kv := range params {
		encoded[i] = [2]string{encodeURIComponent(kv[0]), encodeURIComponent(kv[1])}
	}
	sort.Slice(encoded, func(i, j int) bool {
		if encoded[i][0] != encoded[j][0] {
			return encoded[i][0] < encoded[j][0]
		}
		return encoded[i][1] < encoded[j][1]
	})
	var b strings.Builder
	for i, kv := range encoded {
		if i > 0 {
			b.WriteByte('&')
		}
		b.WriteString(kv[0])
		b.WriteByte('=')
		b.WriteString(kv[1])
	}
	return b.String()
}

func canonicalQueryFromURL(values url.Values) string {
	if len(values) == 0 {
		return ""
	}
	var params [][2]string
	for k, vals := range values {
		if len(vals) == 0 {
			params = append(params, [2]string{k, ""})
			continue
		}
		for _, v := range vals {
			params = append(params, [2]string{k, v})
		}
	}
	return buildCanonicalQuery(params)
}

func collapseSpaces(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func inferReaderSize(r io.Reader) (int64, bool) {
	if r == nil {
		return 0, true
	}
	if lr, ok := r.(interface{ Len() int }); ok {
		return int64(lr.Len()), true
	}
	if f, ok := r.(*os.File); ok {
		info, err := f.Stat()
		if err != nil {
			return 0, false
		}
		pos, err := f.Seek(0, io.SeekCurrent)
		if err != nil {
			return 0, false
		}
		rem := info.Size() - pos
		if rem < 0 {
			rem = 0
		}
		return rem, true
	}
	return 0, false
}

func readErrorSnippet(r io.Reader) string {
	data, _ := io.ReadAll(io.LimitReader(r, 1024))
	return strings.TrimSpace(string(data))
}

func drainAndClose(rc io.ReadCloser) {
	if rc == nil {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(rc, 4096))
	_ = rc.Close()
}

package storage

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// verifySigV4Header 在测试用 mock S3 服务端独立重算 AWS SigV4 签名，验证客户端签发的 Authorization 头。
func verifySigV4Header(t *testing.T, r *http.Request, accessKey, secretKey, region string) {
	t.Helper()

	auth := r.Header.Get("Authorization")
	if !strings.HasPrefix(auth, "AWS4-HMAC-SHA256 ") {
		t.Fatalf("missing AWS4-HMAC-SHA256 prefix in Authorization: %q", auth)
	}
	amzDate := r.Header.Get("x-amz-date")
	if len(amzDate) != 16 || !strings.HasSuffix(amzDate, "Z") {
		t.Fatalf("invalid x-amz-date: %q", amzDate)
	}
	payloadHash := r.Header.Get("x-amz-content-sha256")
	if payloadHash == "" {
		t.Fatal("missing x-amz-content-sha256 header")
	}

	parts := strings.Split(strings.TrimPrefix(auth, "AWS4-HMAC-SHA256 "), ",")
	kv := make(map[string]string, len(parts))
	for _, part := range parts {
		p := strings.TrimSpace(part)
		k, v, ok := strings.Cut(p, "=")
		if !ok {
			t.Fatalf("malformed Authorization segment %q", part)
		}
		kv[k] = v
	}

	dateStamp := amzDate[:8]
	wantCred := accessKey + "/" + dateStamp + "/" + region + "/s3/aws4_request"
	if kv["Credential"] != wantCred {
		t.Fatalf("Credential = %q, want %q", kv["Credential"], wantCred)
	}
	signedHeaders := kv["SignedHeaders"]
	if signedHeaders == "" {
		t.Fatal("empty SignedHeaders")
	}
	gotSig := kv["Signature"]
	if len(gotSig) != 64 {
		t.Fatalf("invalid Signature length: %q", gotSig)
	}

	headerNames := strings.Split(signedHeaders, ";")
	var canonicalHeaders strings.Builder
	for _, name := range headerNames {
		var val string
		if name == "host" {
			val = strings.ToLower(r.Host)
		} else {
			val = strings.Join(strings.Fields(r.Header.Get(name)), " ")
		}
		canonicalHeaders.WriteString(name)
		canonicalHeaders.WriteByte(':')
		canonicalHeaders.WriteString(val)
		canonicalHeaders.WriteByte('\n')
	}

	canonicalURI := r.URL.EscapedPath()
	canonicalQuery := canonicalQueryFromURL(r.URL.Query())
	canonicalReq := strings.Join([]string{
		r.Method,
		canonicalURI,
		canonicalQuery,
		canonicalHeaders.String(),
		signedHeaders,
		payloadHash,
	}, "\n")

	scope := dateStamp + "/" + region + "/s3/aws4_request"
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		scope,
		sha256Hex([]byte(canonicalReq)),
	}, "\n")

	kDate := hmacSHA256([]byte("AWS4"+secretKey), dateStamp)
	kRegion := hmacSHA256(kDate, region)
	kService := hmacSHA256(kRegion, "s3")
	kSigning := hmacSHA256(kService, "aws4_request")
	wantSig := bytesToHex(hmacSHA256(kSigning, stringToSign))

	if gotSig != wantSig {
		t.Fatalf("SigV4 signature mismatch:\ngot:  %s\nwant: %s\ncanonicalReq:\n%s", gotSig, wantSig, canonicalReq)
	}
}

func bytesToHex(b []byte) string {
	const digits = "0123456789abcdef"
	out := make([]byte, len(b)*2)
	for i, v := range b {
		out[i*2] = digits[v>>4]
		out[i*2+1] = digits[v&0x0f]
	}
	return string(out)
}

func TestS3ProviderPathStylePutAndDelete(t *testing.T) {
	const (
		accessKey = "AKIAIOSFODNN7EXAMPLE"
		secretKey = "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"
		region    = "cn-hangzhou"
		bucket    = "dotamoment-media"
	)

	var (
		mu      sync.Mutex
		objects = map[string][]byte{}
		putMeta struct {
			path          string
			contentType   string
			contentLength int64
			payloadHash   string
			amzDate       string
			authHeader    string
		}
		deleteCalls int
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		verifySigV4Header(t, r, accessKey, secretKey, region)

		mu.Lock()
		defer mu.Unlock()

		switch r.Method {
		case http.MethodPut:
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Errorf("read put body: %v", err)
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			putMeta.path = r.URL.Path
			putMeta.contentType = r.Header.Get("Content-Type")
			putMeta.contentLength = r.ContentLength
			putMeta.payloadHash = r.Header.Get("x-amz-content-sha256")
			putMeta.amzDate = r.Header.Get("x-amz-date")
			putMeta.authHeader = r.Header.Get("Authorization")
			objects[r.URL.Path] = body
			w.WriteHeader(http.StatusOK)

		case http.MethodDelete:
			deleteCalls++
			if _, ok := objects[r.URL.Path]; !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			delete(objects, r.URL.Path)
			w.WriteHeader(http.StatusNoContent)

		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer srv.Close()

	p, err := NewS3(S3Config{
		Endpoint:        srv.URL,
		Region:          region,
		Bucket:          bucket,
		AccessKeyID:     accessKey,
		SecretAccessKey: secretKey,
		KeyPrefix:       "prod/",
		PathStyle:       true,
		HTTPClient:      srv.Client(),
	})
	if err != nil {
		t.Fatalf("NewS3 failed: %v", err)
	}
	fixedNow := time.Date(2026, 12, 19, 12, 30, 45, 0, time.UTC)
	p.now = func() time.Time { return fixedNow }

	if p.Name() != BackendS3 {
		t.Fatalf("Name() = %q, want %q", p.Name(), BackendS3)
	}

	ctx := context.Background()
	payload := []byte("mock-mp4-video-stream-payload")
	if err := p.Put(ctx, "outputs/job42-r0.mp4", bytes.NewReader(payload), int64(len(payload)), "video/mp4"); err != nil {
		t.Fatalf("Put failed: %v", err)
	}

	mu.Lock()
	wantPath := "/" + bucket + "/prod/outputs/job42-r0.mp4"
	if putMeta.path != wantPath {
		t.Fatalf("PUT path = %q, want %q", putMeta.path, wantPath)
	}
	if putMeta.contentType != "video/mp4" {
		t.Fatalf("Content-Type = %q, want video/mp4", putMeta.contentType)
	}
	if putMeta.contentLength != int64(len(payload)) {
		t.Fatalf("Content-Length = %d, want %d", putMeta.contentLength, len(payload))
	}
	if putMeta.payloadHash != unsignedPayload {
		t.Fatalf("x-amz-content-sha256 = %q, want %q", putMeta.payloadHash, unsignedPayload)
	}
	if putMeta.amzDate != "20261219T123045Z" {
		t.Fatalf("x-amz-date = %q, want 20261219T123045Z", putMeta.amzDate)
	}
	if !bytes.Equal(objects[wantPath], payload) {
		t.Fatalf("stored body = %q, want %q", objects[wantPath], payload)
	}
	mu.Unlock()

	// 第一次 Delete 返回 204
	if err := p.Delete(ctx, "outputs/job42-r0.mp4"); err != nil {
		t.Fatalf("first Delete failed: %v", err)
	}
	// 第二次 Delete 服务端返回 404，客户端必须幂等返回 nil
	if err := p.Delete(ctx, "outputs/job42-r0.mp4"); err != nil {
		t.Fatalf("second Delete (404) should be idempotent, got: %v", err)
	}
	mu.Lock()
	if deleteCalls != 2 {
		t.Fatalf("deleteCalls = %d, want 2", deleteCalls)
	}
	mu.Unlock()
}

func TestS3ProviderVirtualHostStylePutAndPresign(t *testing.T) {
	const (
		accessKey = "TESTAKID"
		secretKey = "TESTSECRETKEY"
		region    = "ap-shanghai"
		bucket    = "dota-videos"
	)

	var (
		gotHost string
		gotPath string
		gotLen  int64
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		verifySigV4Header(t, r, accessKey, secretKey, region)
		gotHost = r.Host
		gotPath = r.URL.Path
		gotLen = r.ContentLength
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	// 将虚拟主机域名路由到本地 httptest.Server，端到端验证 virtual-hosted-style 请求头与签名
	srvAddr := srv.Listener.Addr().String()
	client := &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, network, srvAddr)
			},
		},
	}

	p, err := NewS3(S3Config{
		Endpoint:        "http://cos.ap-shanghai.myqcloud.com",
		Region:          region,
		Bucket:          bucket,
		AccessKeyID:     accessKey,
		SecretAccessKey: secretKey,
		PathStyle:       false,
		HTTPClient:      client,
	})
	if err != nil {
		t.Fatalf("NewS3 virtual-host failed: %v", err)
	}
	fixedNow := time.Date(2026, 12, 19, 8, 0, 0, 0, time.UTC)
	p.now = func() time.Time { return fixedNow }

	data := []byte("jpeg-poster-bytes")
	if err := p.Put(context.Background(), "outputs/j1-r0.jpg", bytes.NewReader(data), int64(len(data)), "image/jpeg"); err != nil {
		t.Fatalf("virtual-host Put failed: %v", err)
	}
	if gotHost != "dota-videos.cos.ap-shanghai.myqcloud.com" {
		t.Fatalf("Host = %q, want dota-videos.cos.ap-shanghai.myqcloud.com", gotHost)
	}
	if gotPath != "/outputs/j1-r0.jpg" {
		t.Fatalf("Path = %q, want /outputs/j1-r0.jpg", gotPath)
	}
	if gotLen != int64(len(data)) {
		t.Fatalf("Content-Length = %d, want %d", gotLen, len(data))
	}

	// 验证 virtual-host 模式下的预签名 URL 与签名一致性
	presigned, err := p.PublicURL("outputs/j1-r0.jpg", 15*time.Minute)
	if err != nil {
		t.Fatalf("PublicURL presign failed: %v", err)
	}
	pu, err := url.Parse(presigned)
	if err != nil {
		t.Fatalf("parse presigned URL: %v", err)
	}
	if pu.Host != "dota-videos.cos.ap-shanghai.myqcloud.com" {
		t.Fatalf("presigned host = %q, want virtual-host", pu.Host)
	}
	if pu.Path != "/outputs/j1-r0.jpg" {
		t.Fatalf("presigned path = %q, want /outputs/j1-r0.jpg", pu.Path)
	}
	q := pu.Query()
	if q.Get("X-Amz-Algorithm") != "AWS4-HMAC-SHA256" {
		t.Fatalf("X-Amz-Algorithm = %q", q.Get("X-Amz-Algorithm"))
	}
	if q.Get("X-Amz-Credential") != "TESTAKID/20261219/ap-shanghai/s3/aws4_request" {
		t.Fatalf("X-Amz-Credential = %q", q.Get("X-Amz-Credential"))
	}
	if q.Get("X-Amz-Date") != "20261219T080000Z" {
		t.Fatalf("X-Amz-Date = %q", q.Get("X-Amz-Date"))
	}
	if q.Get("X-Amz-Expires") != "900" {
		t.Fatalf("X-Amz-Expires = %q, want 900", q.Get("X-Amz-Expires"))
	}
	if q.Get("X-Amz-SignedHeaders") != "host" {
		t.Fatalf("X-Amz-SignedHeaders = %q, want host", q.Get("X-Amz-SignedHeaders"))
	}
	gotSig := q.Get("X-Amz-Signature")
	if len(gotSig) != 64 {
		t.Fatalf("X-Amz-Signature = %q, expected 64 hex chars", gotSig)
	}

	// 独立重算预签名 SigV4，确保与 AWS 规范逐字节一致
	verifyPresignedSignature(t, pu, secretKey, region)
}

func verifyPresignedSignature(t *testing.T, pu *url.URL, secretKey, region string) {
	t.Helper()
	q := pu.Query()
	gotSig := q.Get("X-Amz-Signature")
	q.Del("X-Amz-Signature")

	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var params [][2]string
	for _, k := range keys {
		params = append(params, [2]string{k, q.Get(k)})
	}
	canonicalQuery := buildCanonicalQuery(params)
	host := canonicalHost(pu.Scheme, pu.Host)
	canonicalReq := strings.Join([]string{
		http.MethodGet,
		pu.EscapedPath(),
		canonicalQuery,
		"host:" + host + "\n",
		"host",
		unsignedPayload,
	}, "\n")

	amzDate := q.Get("X-Amz-Date")
	dateStamp := amzDate[:8]
	scope := dateStamp + "/" + region + "/s3/aws4_request"
	stringToSign := strings.Join([]string{
		awsAlgorithm,
		amzDate,
		scope,
		sha256Hex([]byte(canonicalReq)),
	}, "\n")
	kDate := hmacSHA256([]byte("AWS4"+secretKey), dateStamp)
	kRegion := hmacSHA256(kDate, region)
	kService := hmacSHA256(kRegion, "s3")
	kSigning := hmacSHA256(kService, "aws4_request")
	wantSig := bytesToHex(hmacSHA256(kSigning, stringToSign))
	if gotSig != wantSig {
		t.Fatalf("presigned signature mismatch:\ngot:  %s\nwant: %s", gotSig, wantSig)
	}
}

func TestS3ProviderPublicURLModes(t *testing.T) {
	t.Run("CDN PublicBaseURL mode", func(t *testing.T) {
		p, err := NewS3(S3Config{
			Endpoint:        "https://oss-cn-hangzhou.aliyuncs.com",
			Region:          "cn-hangzhou",
			Bucket:          "dota-bucket",
			AccessKeyID:     "AK",
			SecretAccessKey: "SK",
			KeyPrefix:       "/dotamoment/",
			PublicBaseURL:   "https://cdn.dotamoment.cn/",
		})
		if err != nil {
			t.Fatalf("NewS3 failed: %v", err)
		}
		if !p.HasPublicBaseURL() {
			t.Fatal("HasPublicBaseURL() should be true")
		}
		u, err := p.PublicURL("outputs/job 1.mp4", time.Hour)
		if err != nil {
			t.Fatalf("PublicURL failed: %v", err)
		}
		want := "https://cdn.dotamoment.cn/dotamoment/outputs/job%201.mp4"
		if u != want {
			t.Fatalf("PublicURL = %q, want %q", u, want)
		}
	})

	t.Run("Path-style presign default TTL and 7-day cap", func(t *testing.T) {
		p, err := NewS3(S3Config{
			Endpoint:        "http://127.0.0.1:9000",
			Region:          "us-east-1",
			Bucket:          "local-bucket",
			AccessKeyID:     "minioadmin",
			SecretAccessKey: "minioadmin",
			PathStyle:       true,
			PresignTTL:      30 * time.Minute,
		})
		if err != nil {
			t.Fatalf("NewS3 failed: %v", err)
		}
		if p.HasPublicBaseURL() {
			t.Fatal("HasPublicBaseURL() should be false")
		}
		p.now = func() time.Time { return time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC) }

		// ttl <= 0 回退到配置的 PresignTTL (1800s)
		u1, err := p.PublicURL("outputs/abc.mp4", 0)
		if err != nil {
			t.Fatalf("PublicURL(0) failed: %v", err)
		}
		pu1, err := url.Parse(u1)
		if err != nil {
			t.Fatal(err)
		}
		if pu1.Host != "127.0.0.1:9000" || pu1.Path != "/local-bucket/outputs/abc.mp4" {
			t.Fatalf("unexpected path-style URL: %s", u1)
		}
		if pu1.Query().Get("X-Amz-Expires") != "1800" {
			t.Fatalf("X-Amz-Expires = %q, want 1800", pu1.Query().Get("X-Amz-Expires"))
		}
		verifyPresignedSignature(t, pu1, "minioadmin", "us-east-1")

		// 超过 7 天的 TTL 自动封顶至 604800s
		u2, err := p.PublicURL("outputs/abc.mp4", 30*24*time.Hour)
		if err != nil {
			t.Fatalf("PublicURL(30d) failed: %v", err)
		}
		pu2, _ := url.Parse(u2)
		if pu2.Query().Get("X-Amz-Expires") != "604800" {
			t.Fatalf("X-Amz-Expires = %q, want 604800", pu2.Query().Get("X-Amz-Expires"))
		}
	})
}

func TestS3ProviderOfficialAWSVectorPresign(t *testing.T) {
	// 对照 AWS 官方 S3 SigV4 Query Presign 参考样例验证签名算法逐字节正确性:
	// https://docs.aws.amazon.com/AmazonS3/latest/API/sigv4-query-string-auth.html
	p, err := NewS3(S3Config{
		Endpoint:        "https://s3.amazonaws.com",
		Region:          "us-east-1",
		Bucket:          "examplebucket",
		AccessKeyID:     "AKIAIOSFODNN7EXAMPLE",
		SecretAccessKey: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY",
		PathStyle:       false,
	})
	if err != nil {
		t.Fatalf("NewS3 failed: %v", err)
	}
	p.now = func() time.Time {
		return time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC)
	}

	gotURL, err := p.PublicURL("test.txt", 86400*time.Second)
	if err != nil {
		t.Fatalf("PublicURL failed: %v", err)
	}
	pu, err := url.Parse(gotURL)
	if err != nil {
		t.Fatalf("parse url: %v", err)
	}
	const wantSig = "aeeed9bbccd4d02ee5c0109b86d86835f995330da4c265957d157751f604d404"
	if got := pu.Query().Get("X-Amz-Signature"); got != wantSig {
		t.Fatalf("AWS reference vector signature mismatch:\ngot:  %s\nwant: %s\nurl:  %s", got, wantSig, gotURL)
	}
}

func TestS3ProviderErrorHandlingAndValidation(t *testing.T) {
	const secret = "SUPER_SECRET_NEVER_LEAK"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/b/outputs/empty.bin":
			if r.ContentLength != 0 {
				t.Errorf("empty Put Content-Length = %d, want 0", r.ContentLength)
			}
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte("<Error><Code>AccessDenied</Code></Error>"))
		}
	}))
	defer srv.Close()

	p, err := NewS3(S3Config{
		Endpoint:        srv.URL,
		Region:          "us-east-1",
		Bucket:          "b",
		AccessKeyID:     "ak",
		SecretAccessKey: secret,
		PathStyle:       true,
		HTTPClient:      srv.Client(),
	})
	if err != nil {
		t.Fatalf("NewS3 failed: %v", err)
	}

	// 空内容上传应成功且发送 Content-Length: 0
	if err := p.Put(context.Background(), "outputs/empty.bin", bytes.NewReader(nil), 0, ""); err != nil {
		t.Fatalf("empty Put failed: %v", err)
	}

	// 403 错误返回明确报错且绝不泄露 SecretAccessKey
	putErr := p.Put(context.Background(), "outputs/denied.mp4", strings.NewReader("x"), 1, "video/mp4")
	if putErr == nil || !strings.Contains(putErr.Error(), "403") {
		t.Fatalf("expected 403 error from Put, got %v", putErr)
	}
	if strings.Contains(putErr.Error(), secret) {
		t.Fatalf("Put error leaked secret key: %v", putErr)
	}

	delErr := p.Delete(context.Background(), "outputs/denied.mp4")
	if delErr == nil || !strings.Contains(delErr.Error(), "403") {
		t.Fatalf("expected 403 error from Delete, got %v", delErr)
	}

	// 路径穿越 key 拒绝
	if err := p.Put(context.Background(), "../escape.mp4", strings.NewReader("x"), 1, "video/mp4"); !errors.Is(err, ErrInvalidKey) {
		t.Fatalf("Put traversal err = %v, want ErrInvalidKey", err)
	}
	if _, err := p.PublicURL("../escape.mp4", time.Minute); !errors.Is(err, ErrInvalidKey) {
		t.Fatalf("PublicURL traversal err = %v, want ErrInvalidKey", err)
	}

	// 校验 NewS3 参数校验
	badConfigs := []S3Config{
		{Region: "us-east-1", Bucket: "b", AccessKeyID: "a", SecretAccessKey: "s"},
		{Endpoint: "ftp://bad", Region: "us-east-1", Bucket: "b", AccessKeyID: "a", SecretAccessKey: "s"},
		{Endpoint: "https://s3.example.com", Region: "", Bucket: "b", AccessKeyID: "a", SecretAccessKey: "s"},
		{Endpoint: "https://s3.example.com", Region: "r", Bucket: "bad/bucket", AccessKeyID: "a", SecretAccessKey: "s"},
		{Endpoint: "https://s3.example.com", Region: "r", Bucket: "b", AccessKeyID: "", SecretAccessKey: "s"},
		{Endpoint: "https://s3.example.com", Region: "r", Bucket: "b", AccessKeyID: "a", SecretAccessKey: ""},
		{Endpoint: "https://s3.example.com", Region: "r", Bucket: "b", AccessKeyID: "a", SecretAccessKey: "s", KeyPrefix: "../bad"},
		{Endpoint: "https://s3.example.com", Region: "r", Bucket: "b", AccessKeyID: "a", SecretAccessKey: "s", PublicBaseURL: "not-a-url"},
	}
	for i, cfg := range badConfigs {
		if _, err := NewS3(cfg); err == nil {
			t.Errorf("badConfigs[%d] expected error from NewS3", i)
		}
	}
}

func TestS3Provider_PresignPutAndGet(t *testing.T) {
	p, err := NewS3(S3Config{
		Endpoint:        "https://s3.example.com",
		Region:          "ap-shanghai",
		Bucket:          "dotamoment",
		AccessKeyID:     "AKIA_TEST",
		SecretAccessKey: "SECRET_TEST",
		KeyPrefix:       "prod",
		PublicBaseURL:   "https://cdn.example.com",
	})
	if err != nil {
		t.Fatalf("NewS3: %v", err)
	}
	p.now = func() time.Time { return time.Date(2026, 12, 24, 8, 0, 0, 0, time.UTC) }

	putURL, err := p.PresignPut("masters/123_456/abcd/clip-01.mp4", "video/mp4", 15*time.Minute)
	if err != nil {
		t.Fatalf("PresignPut: %v", err)
	}
	getURL, err := p.PresignGet("masters/123_456/abcd/clip-01.mp4", 15*time.Minute)
	if err != nil {
		t.Fatalf("PresignGet: %v", err)
	}
	if putURL == getURL {
		t.Fatalf("expected distinct signatures for PUT vs GET presigned URLs")
	}
	for name, u := range map[string]string{"put": putURL, "get": getURL} {
		if !strings.Contains(u, "X-Amz-Signature=") || !strings.Contains(u, "X-Amz-Expires=900") {
			t.Errorf("%s presigned URL missing SigV4 params: %s", name, u)
		}
		if strings.Contains(u, "cdn.example.com") {
			t.Errorf("%s presigned URL should target private S3 endpoint, not public CDN: %s", name, u)
		}
	}
}

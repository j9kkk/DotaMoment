package jobs

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestWorkerAuthMiddleware(t *testing.T) {
	okHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})

	t.Run("empty token allows requests without header", func(t *testing.T) {
		h := WorkerAuthMiddleware("")(okHandler)
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/worker/claim", nil)
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 in open mode, got %d", rec.Code)
		}
	})

	h := WorkerAuthMiddleware("secret-worker-token-123")(okHandler)

	t.Run("valid bearer token succeeds", func(t *testing.T) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/worker/claim", nil)
		req.Header.Set("Authorization", "Bearer secret-worker-token-123")
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 with valid bearer token, got %d", rec.Code)
		}
	})

	badCases := []struct {
		name string
		auth string
	}{
		{"missing header", ""},
		{"wrong scheme", "Basic c2VjcmV0"},
		{"empty bearer", "Bearer "},
		{"wrong token", "Bearer wrong-token"},
		{"prefix mismatch", "Bearer secret-worker-token-12"},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/worker/claim", nil)
			if tc.auth != "" {
				req.Header.Set("Authorization", tc.auth)
			}
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("expected 401, got %d", rec.Code)
			}
			if got := rec.Header().Get("WWW-Authenticate"); got != "Bearer" {
				t.Fatalf("expected WWW-Authenticate=Bearer, got %q", got)
			}
			var body map[string]string
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("expected json error body, got %q: %v", rec.Body.String(), err)
			}
			if body["error"] != "worker 未授权" {
				t.Fatalf("unexpected error message: %q", body["error"])
			}
		})
	}
}

func TestValidWorkerID(t *testing.T) {
	valid := []string{"gpu-host-1", "worker_01.prod", "A", strings.Repeat("a", 64)}
	for _, id := range valid {
		if got := ValidWorkerID(id); got != id {
			t.Fatalf("expected %q valid, got %q", id, got)
		}
	}
	invalid := []string{"", "   ", "bad worker", "a/b", "host:1", strings.Repeat("a", 65), "中文"}
	for _, id := range invalid {
		if got := ValidWorkerID(id); got != "" {
			t.Fatalf("expected %q invalid, got %q", id, got)
		}
	}
}

func TestClientIPTrustProxyBehavior(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/api/jobs", nil)
	req.RemoteAddr = "198.51.100.10:54321"
	req.Header.Set("X-Forwarded-For", "203.0.113.7, 10.0.0.1")
	req.Header.Set("X-Real-IP", "203.0.113.9")

	// TRUST_PROXY_HEADERS=0 时必须忽略伪造 X-Forwarded-For / X-Real-IP
	if got := ClientIP(req, false); got != "198.51.100.10" {
		t.Fatalf("trustProxy=false should use RemoteAddr, got %q", got)
	}

	// TRUST_PROXY_HEADERS=1 时优先 X-Forwarded-For 最左侧合法 IP
	if got := ClientIP(req, true); got != "203.0.113.7" {
		t.Fatalf("trustProxy=true should use leftmost X-Forwarded-For, got %q", got)
	}

	// XFF 非法时回退 X-Real-IP
	req.Header.Set("X-Forwarded-For", "not-an-ip")
	if got := ClientIP(req, true); got != "203.0.113.9" {
		t.Fatalf("expected fallback to X-Real-IP, got %q", got)
	}

	// 代理头全无时回退 RemoteAddr（支持 IPv6）
	req2 := httptest.NewRequest(http.MethodGet, "/api/jobs", nil)
	req2.RemoteAddr = "[2001:db8::1]:8080"
	if got := ClientIP(req2, true); got != "2001:db8::1" {
		t.Fatalf("expected IPv6 RemoteAddr, got %q", got)
	}
}

func TestRateLimitConfigFromEnv(t *testing.T) {
	t.Setenv("RATE_LIMIT_ENABLED", "")
	t.Setenv("RATE_LIMIT_READ_RPM", "")
	t.Setenv("RATE_LIMIT_WRITE_RPM", "")
	t.Setenv("MAX_INFLIGHT_JOBS_PER_IP", "")
	t.Setenv("TRUST_PROXY_HEADERS", "")

	def := RateLimitConfigFromEnv()
	if def.Enabled || def.ReadRPM != 120 || def.ReadBurst != 30 || def.WriteRPM != 20 || def.WriteBurst != 5 || def.MaxInFlightPerIP != 3 || def.TrustProxyHeaders {
		t.Fatalf("unexpected default RateLimitConfig: %+v", def)
	}

	t.Setenv("RATE_LIMIT_ENABLED", "1")
	t.Setenv("RATE_LIMIT_READ_RPM", "60")
	t.Setenv("RATE_LIMIT_WRITE_RPM", "10")
	t.Setenv("MAX_INFLIGHT_JOBS_PER_IP", "0")
	t.Setenv("TRUST_PROXY_HEADERS", "true")

	cfg := RateLimitConfigFromEnv()
	if !cfg.Enabled || cfg.ReadRPM != 60 || cfg.WriteRPM != 10 || cfg.MaxInFlightPerIP != 0 || !cfg.TrustProxyHeaders {
		t.Fatalf("unexpected overridden RateLimitConfig: %+v", cfg)
	}
}

func TestRateLimiterReadWriteTiersAndRetryAfter(t *testing.T) {
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	rl := NewRateLimiter(RateLimitConfig{
		Enabled:           true,
		ReadRPM:           60, // 1 req/s
		ReadBurst:         3,
		WriteRPM:          12, // 0.2 req/s (5s per token)
		WriteBurst:        2,
		TrustProxyHeaders: false,
	})
	rl.nowFunc = func() time.Time { return now }

	okHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	h := rl.Middleware(okHandler)

	doReq := func(method, path, remoteAddr, xff string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		req.RemoteAddr = remoteAddr
		if xff != "" {
			req.Header.Set("X-Forwarded-For", xff)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// 1. 读接口突桶 3 次放行，第 4 次返回 429 + Retry-After
	for i := 0; i < 3; i++ {
		if rec := doReq(http.MethodGet, "/api/jobs", "10.0.0.1:1000", ""); rec.Code != http.StatusOK {
			t.Fatalf("read #%d expected 200, got %d", i+1, rec.Code)
		}
	}
	rec := doReq(http.MethodGet, "/api/jobs", "10.0.0.1:1001", "203.0.113.99") // 伪造 XFF 不能绕过
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("read #4 expected 429 (forged XFF ignored), got %d", rec.Code)
	}
	retrySec, err := strconv.Atoi(rec.Header().Get("Retry-After"))
	if err != nil || retrySec < 1 {
		t.Fatalf("expected Retry-After >= 1, got %q", rec.Header().Get("Retry-After"))
	}
	var errBody map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &errBody); err != nil || errBody["error"] != "请求过于频繁，请稍后重试" {
		t.Fatalf("unexpected 429 body: %q", rec.Body.String())
	}

	// 2. 写接口独立分桶：同一 IP 仍可使用写突桶 2 次，第 3 次返回 429（Retry-After 约 5s）
	for i := 0; i < 2; i++ {
		if rec := doReq(http.MethodPost, "/api/jobs", "10.0.0.1:1002", ""); rec.Code != http.StatusOK {
			t.Fatalf("write #%d expected 200, got %d", i+1, rec.Code)
		}
	}
	wRec := doReq(http.MethodDelete, "/api/jobs/abc", "10.0.0.1:1003", "")
	if wRec.Code != http.StatusTooManyRequests {
		t.Fatalf("write #3 expected 429, got %d", wRec.Code)
	}
	wRetry, _ := strconv.Atoi(wRec.Header().Get("Retry-After"))
	if wRetry < 4 || wRetry > 6 {
		t.Fatalf("expected write Retry-After around 5s, got %d", wRetry)
	}

	// 3. 豁免路径不受公网 IP 限流影响（含微信支付 V3 回调）
	for _, exempt := range []struct{ method, path string }{
		{http.MethodGet, "/healthz"},
		{http.MethodGet, "/readyz"},
		{http.MethodPost, "/api/worker/claim"},
		{http.MethodPost, "/api/worker/jobs/1/heartbeat"},
		{http.MethodPost, "/api/billing/webhooks/wechat"},
		{http.MethodGet, "/"},
		{http.MethodGet, "/share/abc123"},
	} {
		for i := 0; i < 5; i++ {
			if rec := doReq(exempt.method, exempt.path, "10.0.0.1:2000", ""); rec.Code != http.StatusOK {
				t.Fatalf("exempt route %s %s should not be rate limited, got %d", exempt.method, exempt.path, rec.Code)
			}
		}
	}

	// 4. 推进时间后令牌按速率回充
	now = now.Add(2 * time.Second)
	if rec := doReq(http.MethodGet, "/api/jobs", "10.0.0.1:1004", ""); rec.Code != http.StatusOK {
		t.Fatalf("read after 2s refill expected 200, got %d", rec.Code)
	}
}

func TestRateLimiterAnalyticsEventsUsesReadTier(t *testing.T) {
	if got := classifyRateLimitTier(http.MethodPost, "/api/analytics/events"); got != tierRead {
		t.Fatalf("POST /api/analytics/events expected tierRead (%d), got %d", tierRead, got)
	}
	if got := classifyRateLimitTier(http.MethodPost, "/api/jobs"); got != tierWrite {
		t.Fatalf("POST /api/jobs expected tierWrite (%d), got %d", tierWrite, got)
	}

	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	rl := NewRateLimiter(RateLimitConfig{
		Enabled:    true,
		ReadRPM:    120,
		ReadBurst:  4,
		WriteRPM:   20,
		WriteBurst: 1,
	})
	rl.nowFunc = func() time.Time { return now }

	okHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusAccepted)
	})
	h := rl.Middleware(okHandler)

	doReq := func(method, path string) int {
		req := httptest.NewRequest(method, path, nil)
		req.RemoteAddr = "198.51.100.42:12345"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}

	// 1. 先打满 WriteBurst=1，确认写桶已满。
	if code := doReq(http.MethodPost, "/api/jobs"); code != http.StatusAccepted {
		t.Fatalf("first write expected 202, got %d", code)
	}
	if code := doReq(http.MethodPost, "/api/jobs"); code != http.StatusTooManyRequests {
		t.Fatalf("second write expected 429, got %d", code)
	}

	// 2. 写桶耗尽后，POST /api/analytics/events 仍可使用完整 ReadBurst=4 放行，第 5 次触发读限流 429。
	for i := 0; i < 4; i++ {
		if code := doReq(http.MethodPost, "/api/analytics/events"); code != http.StatusAccepted {
			t.Fatalf("analytics beacon #%d expected 202 via tierRead, got %d", i+1, code)
		}
	}
	if code := doReq(http.MethodPost, "/api/analytics/events"); code != http.StatusTooManyRequests {
		t.Fatalf("analytics beacon #5 expected 429 after exhausting tierRead, got %d", code)
	}
}

func TestRateLimiterBucketCapEvictionAndConcurrency(t *testing.T) {
	rl := NewRateLimiter(RateLimitConfig{
		Enabled:    true,
		ReadRPM:    120,
		ReadBurst:  5,
		MaxBuckets: 16,
	})

	var wg sync.WaitGroup
	for i := 0; i < 64; i++ {
		wg.Add(1)
		ip := fmt.Sprintf("192.0.2.%d", i+1)
		go func(addr string) {
			defer wg.Done()
			rl.AllowRead(addr)
		}(ip)
	}
	wg.Wait()

	rl.mu.Lock()
	n := len(rl.buckets)
	rl.mu.Unlock()
	if n > 16 {
		t.Fatalf("bucket count exceeded MaxBuckets=16: got %d", n)
	}
}

func TestRequestLogMiddlewareRequestIDLevelsAndFlusher(t *testing.T) {
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	var flushed bool
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/jobs", func(w http.ResponseWriter, r *http.Request) {
		if RequestIDFromContext(r.Context()) == "" {
			t.Error("expected request_id in context")
		}
		// 验证 statusRecorder 保留 http.Flusher 与 http.ResponseController.Flush() 能力
		flusher, ok := w.(http.Flusher)
		if !ok {
			t.Error("ResponseWriter should implement http.Flusher")
		} else {
			flusher.Flush()
		}
		rc := http.NewResponseController(w)
		if err := rc.Flush(); err != nil {
			t.Errorf("ResponseController.Flush failed: %v", err)
		}
		flushed = true
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("hello"))
	})
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	mux.HandleFunc("POST /api/worker/claim", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /api/boom", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})

	h := RequestLogMiddleware(logger)(mux)

	t.Run("generates X-Request-ID and preserves Flusher", func(t *testing.T) {
		logBuf.Reset()
		flushed = false
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/jobs", nil)
		req.RemoteAddr = "198.51.100.2:9999"
		h.ServeHTTP(rec, req)

		if !flushed || !rec.Flushed {
			t.Fatal("expected underlying ResponseRecorder to be flushed")
		}
		reqID := rec.Header().Get("X-Request-ID")
		if len(reqID) != 16 {
			t.Fatalf("expected 16-char hex X-Request-ID, got %q", reqID)
		}
		if _, err := hex.DecodeString(reqID); err != nil {
			t.Fatalf("expected valid hex X-Request-ID, got %q: %v", reqID, err)
		}

		var entry map[string]any
		if err := json.Unmarshal(logBuf.Bytes(), &entry); err != nil {
			t.Fatalf("invalid json log: %v (%s)", err, logBuf.String())
		}
		if entry["level"] != "INFO" || entry["method"] != "GET" || entry["path"] != "/api/jobs" ||
			entry["status"] != float64(200) || entry["bytes"] != float64(5) ||
			entry["client_ip"] != "198.51.100.2" || entry["request_id"] != reqID {
			t.Fatalf("unexpected log fields: %#v", entry)
		}
	})

	t.Run("passes through valid X-Request-ID", func(t *testing.T) {
		logBuf.Reset()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/jobs", nil)
		req.Header.Set("X-Request-ID", "trace-abc-999")
		h.ServeHTTP(rec, req)

		if got := rec.Header().Get("X-Request-ID"); got != "trace-abc-999" {
			t.Fatalf("expected passthrough X-Request-ID, got %q", got)
		}
	})

	t.Run("quiet paths downgrade to DEBUG and default worker_id", func(t *testing.T) {
		logBuf.Reset()
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))

		var hEntry map[string]any
		if err := json.Unmarshal(logBuf.Bytes(), &hEntry); err != nil {
			t.Fatalf("invalid json log: %v", err)
		}
		if hEntry["level"] != "DEBUG" {
			t.Fatalf("expected /healthz 200 to log at DEBUG, got %#v", hEntry["level"])
		}

		logBuf.Reset()
		rec2 := httptest.NewRecorder()
		h.ServeHTTP(rec2, httptest.NewRequest(http.MethodPost, "/api/worker/claim", nil))
		var cEntry map[string]any
		if err := json.Unmarshal(logBuf.Bytes(), &cEntry); err != nil {
			t.Fatalf("invalid json log: %v", err)
		}
		if cEntry["level"] != "DEBUG" {
			t.Fatalf("expected /api/worker/claim 204 to log at DEBUG, got %#v", cEntry["level"])
		}
		if cEntry["worker_id"] != "default" {
			t.Fatalf("expected missing X-Worker-ID on worker path to log as default, got %#v", cEntry["worker_id"])
		}
	})

	t.Run("5xx logs at ERROR and Unwrap returns underlying writer", func(t *testing.T) {
		logBuf.Reset()
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/boom", nil))
		var entry map[string]any
		if err := json.Unmarshal(logBuf.Bytes(), &entry); err != nil {
			t.Fatalf("invalid json log: %v", err)
		}
		if entry["level"] != "ERROR" || entry["status"] != float64(500) {
			t.Fatalf("expected ERROR for 500, got %#v", entry)
		}

		inner := httptest.NewRecorder()
		sr := &statusRecorder{ResponseWriter: inner, status: http.StatusOK}
		if sr.Unwrap() != inner {
			t.Fatal("statusRecorder.Unwrap() did not return underlying ResponseWriter")
		}
	})
}

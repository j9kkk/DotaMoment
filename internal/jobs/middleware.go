package jobs

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/netip"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/j9kkk/dotamoment/internal/auth"
	"github.com/j9kkk/dotamoment/internal/obs"
)

const (
	defaultRateLimitReadRPM          = 120
	defaultRateLimitReadBurst        = 30
	defaultRateLimitWriteRPM         = 20
	defaultRateLimitWriteBurst       = 5
	defaultMaxInFlightJobsPerIP      = 3
	defaultRateLimiterMaxBuckets     = 4096
	rateLimiterCleanupOpsInterval    = 256
	rateLimiterMinIdleEvictWindow    = 10 * time.Minute
	maxRequestIDHeaderLen            = 128
	defaultLogWorkerIDWhenUnassigned = "default"
)

var workerIDRe = regexp.MustCompile(`^[a-zA-Z0-9._-]{1,64}$`)

type requestIDCtxKey struct{}

// ValidWorkerID 校验 X-Worker-ID 值是否合法（^[a-zA-Z0-9._-]{1,64}$）；非法或空返回空串。
func ValidWorkerID(raw string) string {
	s := strings.TrimSpace(raw)
	if !workerIDRe.MatchString(s) {
		return ""
	}
	return s
}

// WorkerIDFromRequest 从请求头 X-Worker-ID 提取合法的 Worker ID；缺失或非法返回空串。
func WorkerIDFromRequest(r *http.Request) string {
	if r == nil {
		return ""
	}
	return ValidWorkerID(r.Header.Get("X-Worker-ID"))
}

// WorkerTokenFromEnv 读取环境变量 WORKER_TOKEN（去首尾空白）。
func WorkerTokenFromEnv() string {
	return strings.TrimSpace(os.Getenv("WORKER_TOKEN"))
}

// RequestIDFromContext 读取由 RequestLogMiddleware 写入上下文的 X-Request-ID。
func RequestIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if v, ok := ctx.Value(requestIDCtxKey{}).(string); ok {
		return v
	}
	return ""
}

// WorkerAuthMiddleware 对 /api/worker/* 路由执行 Bearer Token 鉴权。
// token 为空时保持开放模式直接放行；非空时使用常量时间比较防时序攻击，
// 失败返回 401 + WWW-Authenticate: Bearer + {"error":"worker 未授权"}。
func WorkerAuthMiddleware(token string) func(http.Handler) http.Handler {
	expected := strings.TrimSpace(token)
	expectedBytes := []byte(expected)

	return func(next http.Handler) http.Handler {
		if expected == "" {
			return next
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			auth := strings.TrimSpace(r.Header.Get("Authorization"))
			const prefix = "Bearer "
			if len(auth) <= len(prefix) || !strings.EqualFold(auth[:len(prefix)], prefix) {
				writeWorkerUnauthorized(w)
				return
			}
			got := []byte(strings.TrimSpace(auth[len(prefix):]))
			if len(got) == 0 || subtle.ConstantTimeCompare(got, expectedBytes) != 1 {
				writeWorkerUnauthorized(w)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func writeWorkerUnauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", "Bearer")
	writeErr(w, http.StatusUnauthorized, "worker 未授权")
}

// ClientIP 提取客户端真实 IP。
// 仅当 trustProxy 为 true 时信任 X-Forwarded-For（最左侧合法 IP）与 X-Real-IP，
// 否则一律仅使用 r.RemoteAddr，防止伪造头绕过限流。
func ClientIP(r *http.Request, trustProxy bool) string {
	if r == nil {
		return ""
	}
	if trustProxy {
		if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
			for _, part := range strings.Split(xff, ",") {
				if ip := parseIPCandidate(part); ip != "" {
					return ip
				}
			}
		}
		if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" {
			if ip := parseIPCandidate(xri); ip != "" {
				return ip
			}
		}
	}
	return extractRemoteIP(r.RemoteAddr)
}

func parseIPCandidate(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if host, _, err := net.SplitHostPort(s); err == nil {
		s = host
	}
	s = strings.TrimPrefix(strings.TrimSuffix(s, "]"), "[")
	addr, err := netip.ParseAddr(s)
	if err != nil {
		return ""
	}
	return addr.Unmap().String()
}

func extractRemoteIP(remoteAddr string) string {
	s := strings.TrimSpace(remoteAddr)
	if s == "" {
		return ""
	}
	if ip := parseIPCandidate(s); ip != "" {
		return ip
	}
	if host, _, err := net.SplitHostPort(s); err == nil {
		return strings.TrimSpace(host)
	}
	return s
}

// RateLimitConfig 控制公网 API 分层令牌桶限流与在途并发上限。
type RateLimitConfig struct {
	Enabled           bool
	ReadRPM           int
	ReadBurst         int
	WriteRPM          int
	WriteBurst        int
	MaxInFlightPerIP  int
	TrustProxyHeaders bool
	MaxBuckets        int
}

// DefaultRateLimitConfig 返回默认限流配置（本地开发默认关闭）。
func DefaultRateLimitConfig() RateLimitConfig {
	return RateLimitConfig{
		Enabled:           false,
		ReadRPM:           defaultRateLimitReadRPM,
		ReadBurst:         defaultRateLimitReadBurst,
		WriteRPM:          defaultRateLimitWriteRPM,
		WriteBurst:        defaultRateLimitWriteBurst,
		MaxInFlightPerIP:  defaultMaxInFlightJobsPerIP,
		TrustProxyHeaders: false,
		MaxBuckets:        defaultRateLimiterMaxBuckets,
	}
}

// RateLimitConfigFromEnv 从环境变量加载限流配置：
//   - RATE_LIMIT_ENABLED（默认 0）
//   - RATE_LIMIT_READ_RPM（默认 120，突桶 30）
//   - RATE_LIMIT_WRITE_RPM（默认 20，突桶 5）
//   - MAX_INFLIGHT_JOBS_PER_IP（默认 3，0 表示不限制）
//   - TRUST_PROXY_HEADERS（默认 0）
func RateLimitConfigFromEnv() RateLimitConfig {
	cfg := DefaultRateLimitConfig()
	cfg.Enabled = mwEnvBool("RATE_LIMIT_ENABLED", false)
	cfg.ReadRPM = mwEnvInt("RATE_LIMIT_READ_RPM", defaultRateLimitReadRPM, true)
	cfg.ReadBurst = mwEnvInt("RATE_LIMIT_READ_BURST", defaultRateLimitReadBurst, false)
	cfg.WriteRPM = mwEnvInt("RATE_LIMIT_WRITE_RPM", defaultRateLimitWriteRPM, true)
	cfg.WriteBurst = mwEnvInt("RATE_LIMIT_WRITE_BURST", defaultRateLimitWriteBurst, false)
	cfg.MaxInFlightPerIP = mwEnvInt("MAX_INFLIGHT_JOBS_PER_IP", defaultMaxInFlightJobsPerIP, true)
	cfg.TrustProxyHeaders = mwEnvBool("TRUST_PROXY_HEADERS", false)
	return cfg
}

type rateLimitTier uint8

const (
	tierNone rateLimitTier = iota
	tierRead
	tierWrite
)

type rateBucketKey struct {
	tier rateLimitTier
	ip   string
}

type tokenBucket struct {
	tokens     float64
	lastRefill time.Time
	lastSeen   time.Time
}

// RateLimiter 实现基于纯标准库的按 IP 分桶读写分层令牌桶限流器。
type RateLimiter struct {
	cfg     RateLimitConfig
	nowFunc func() time.Time
	Metrics *obs.Metrics

	mu      sync.Mutex
	buckets map[rateBucketKey]*tokenBucket
	ops     uint64
}

// NewRateLimiter 构造令牌桶限流器。
func NewRateLimiter(cfg RateLimitConfig) *RateLimiter {
	if cfg.MaxBuckets <= 0 {
		cfg.MaxBuckets = defaultRateLimiterMaxBuckets
	}
	if cfg.ReadRPM > 0 && cfg.ReadBurst <= 0 {
		cfg.ReadBurst = defaultRateLimitReadBurst
	}
	if cfg.WriteRPM > 0 && cfg.WriteBurst <= 0 {
		cfg.WriteBurst = defaultRateLimitWriteBurst
	}
	return &RateLimiter{
		cfg:     cfg,
		nowFunc: time.Now,
		buckets: make(map[rateBucketKey]*tokenBucket),
	}
}

// Config 返回生效的限流配置。
func (rl *RateLimiter) Config() RateLimitConfig {
	if rl == nil {
		return DefaultRateLimitConfig()
	}
	return rl.cfg
}

// AllowRead 检查指定 IP 是否允许执行一次读请求。
func (rl *RateLimiter) AllowRead(ip string) (bool, time.Duration) {
	if rl == nil || !rl.cfg.Enabled {
		return true, 0
	}
	return rl.allow(tierRead, ip, rl.now())
}

// AllowWrite 检查指定 IP 是否允许执行一次写请求。
func (rl *RateLimiter) AllowWrite(ip string) (bool, time.Duration) {
	if rl == nil || !rl.cfg.Enabled {
		return true, 0
	}
	return rl.allow(tierWrite, ip, rl.now())
}

// Middleware 自动按路由与方法区分公网读写限流；
// /api/worker/*、/healthz、/readyz、非 /api/ 页面路由以及已登录管理员豁免公网 IP 限流。
func (rl *RateLimiter) Middleware(next http.Handler) http.Handler {
	if rl == nil || !rl.cfg.Enabled {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if auth.IdentityFromContext(r.Context()).IsAdmin() {
			next.ServeHTTP(w, r)
			return
		}
		tier := classifyRateLimitTier(r.Method, r.URL.Path)
		if tier == tierNone {
			next.ServeHTTP(w, r)
			return
		}
		rl.serveTier(tier, w, r, next)
	})
}

// ReadMiddleware 对挂载的处理器应用读限流桶。
func (rl *RateLimiter) ReadMiddleware(next http.Handler) http.Handler {
	if rl == nil || !rl.cfg.Enabled {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rl.serveTier(tierRead, w, r, next)
	})
}

// WriteMiddleware 对挂载的处理器应用写限流桶。
func (rl *RateLimiter) WriteMiddleware(next http.Handler) http.Handler {
	if rl == nil || !rl.cfg.Enabled {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rl.serveTier(tierWrite, w, r, next)
	})
}

func (rl *RateLimiter) serveTier(tier rateLimitTier, w http.ResponseWriter, r *http.Request, next http.Handler) {
	ip := ClientIP(r, rl.cfg.TrustProxyHeaders)
	allowed, retryAfter := rl.allow(tier, ip, rl.now())
	if !allowed {
		if rl.Metrics != nil {
			tierName := "read"
			if tier == tierWrite {
				tierName = "write"
			}
			rl.Metrics.IncRateLimitRejected(tierName)
		}
		sec := int(math.Ceil(retryAfter.Seconds()))
		if sec < 1 {
			sec = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(sec))
		writeErr(w, http.StatusTooManyRequests, "请求过于频繁，请稍后重试")
		return
	}
	next.ServeHTTP(w, r)
}

func classifyRateLimitTier(method, path string) rateLimitTier {
	if path == "/healthz" || path == "/readyz" || path == "/metrics" {
		return tierNone
	}
	if path == "/api/worker" || strings.HasPrefix(path, "/api/worker/") {
		return tierNone
	}
	// 微信支付 V3 异步回调豁免公网 IP 写限流，完全依赖 RSA-SHA256 验签保护。
	if path == "/api/billing/webhooks/wechat" {
		return tierNone
	}
	if !strings.HasPrefix(path, "/api/") {
		return tierNone
	}
	// 轻量埋点上报与批量费用预估归入读限流桶，避免高频 beacon 或切换双出开关触发 20 RPM 写限流。
	if method == http.MethodPost && (path == "/api/analytics/events" || path == "/api/jobs/batch/estimate") {
		return tierRead
	}
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return tierWrite
	case http.MethodGet, http.MethodHead:
		return tierRead
	default:
		return tierNone
	}
}

func (rl *RateLimiter) now() time.Time {
	if rl.nowFunc != nil {
		return rl.nowFunc()
	}
	return time.Now()
}

func (rl *RateLimiter) tierParams(tier rateLimitTier) (rpm int, burst int) {
	switch tier {
	case tierWrite:
		return rl.cfg.WriteRPM, rl.cfg.WriteBurst
	case tierRead:
		return rl.cfg.ReadRPM, rl.cfg.ReadBurst
	default:
		return 0, 0
	}
}

func (rl *RateLimiter) allow(tier rateLimitTier, ip string, now time.Time) (bool, time.Duration) {
	rpm, burstInt := rl.tierParams(tier)
	if rpm <= 0 {
		return true, 0
	}
	if burstInt <= 0 {
		burstInt = 1
	}
	if ip == "" {
		ip = "unknown"
	}

	ratePerSec := float64(rpm) / 60.0
	burst := float64(burstInt)
	key := rateBucketKey{tier: tier, ip: ip}

	rl.mu.Lock()
	defer rl.mu.Unlock()

	rl.ops++
	if rl.ops%rateLimiterCleanupOpsInterval == 0 {
		rl.pruneStaleLocked(now)
	}

	b, ok := rl.buckets[key]
	if !ok {
		if len(rl.buckets) >= rl.cfg.MaxBuckets {
			rl.evictForCapacityLocked(now)
		}
		rl.buckets[key] = &tokenBucket{
			tokens:     burst - 1.0,
			lastRefill: now,
			lastSeen:   now,
		}
		return true, 0
	}

	if elapsed := now.Sub(b.lastRefill).Seconds(); elapsed > 0 {
		b.tokens = math.Min(burst, b.tokens+elapsed*ratePerSec)
		b.lastRefill = now
	}
	b.lastSeen = now

	if b.tokens >= 1.0 {
		b.tokens -= 1.0
		return true, 0
	}

	needed := 1.0 - b.tokens
	waitSec := needed / ratePerSec
	retryAfter := time.Duration(math.Ceil(waitSec * float64(time.Second)))
	if retryAfter < time.Second {
		retryAfter = time.Second
	}
	return false, retryAfter
}

func (rl *RateLimiter) bucketIdleTTL(tier rateLimitTier) time.Duration {
	rpm, burst := rl.tierParams(tier)
	if rpm <= 0 || burst <= 0 {
		return rateLimiterMinIdleEvictWindow
	}
	fullRefill := time.Duration(math.Ceil(float64(burst)/(float64(rpm)/60.0))) * time.Second
	if fullRefill < rateLimiterMinIdleEvictWindow {
		return rateLimiterMinIdleEvictWindow
	}
	return fullRefill * 2
}

func (rl *RateLimiter) pruneStaleLocked(now time.Time) {
	for k, b := range rl.buckets {
		if now.Sub(b.lastSeen) >= rl.bucketIdleTTL(k.tier) {
			delete(rl.buckets, k)
		}
	}
}

func (rl *RateLimiter) evictForCapacityLocked(now time.Time) {
	// 第一步先淘汰已经回满且空闲过期的桶。
	rl.pruneStaleLocked(now)
	if len(rl.buckets) < rl.cfg.MaxBuckets {
		return
	}
	// 仍满时淘汰已自然回满令牌的桶（对客户端限流语义零影响）。
	for k, b := range rl.buckets {
		rpm, burst := rl.tierParams(k.tier)
		if rpm <= 0 {
			delete(rl.buckets, k)
			continue
		}
		ratePerSec := float64(rpm) / 60.0
		refilled := b.tokens + now.Sub(b.lastRefill).Seconds()*ratePerSec
		if refilled >= float64(burst) {
			delete(rl.buckets, k)
			if len(rl.buckets) < rl.cfg.MaxBuckets {
				return
			}
		}
	}
	if len(rl.buckets) < rl.cfg.MaxBuckets {
		return
	}
	// 兜底：淘汰最久未活跃（LRU）的单个桶，确保桶数严格不超上限。
	var oldestKey rateBucketKey
	var oldestTime time.Time
	first := true
	for k, b := range rl.buckets {
		if first || b.lastSeen.Before(oldestTime) {
			oldestKey = k
			oldestTime = b.lastSeen
			first = false
		}
	}
	if !first {
		delete(rl.buckets, oldestKey)
	}
}

// statusRecorder 拦截 HTTP 状态码与响应字节数，同时保留 http.Flusher 与 Unwrap() 能力。
type statusRecorder struct {
	http.ResponseWriter
	status      int
	bytes       int64
	wroteHeader bool
}

func (r *statusRecorder) WriteHeader(code int) {
	if r.wroteHeader {
		return
	}
	r.status = code
	r.wroteHeader = true
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(p []byte) (int, error) {
	if !r.wroteHeader {
		r.WriteHeader(http.StatusOK)
	}
	n, err := r.ResponseWriter.Write(p)
	r.bytes += int64(n)
	return n, err
}

func (r *statusRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (r *statusRecorder) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}

// RequestLogMiddleware 记录结构化 HTTP 访问日志，并生成或透传 X-Request-ID。
// 对高频静默路径（如 /healthz、/metrics 或 204 的 /api/worker/claim）降级为 DEBUG 级别。
func RequestLogMiddleware(logger *slog.Logger) func(http.Handler) http.Handler {
	return RequestLogAndMetricsMiddleware(logger, nil)
}

// RequestLogAndMetricsMiddleware 记录结构化 HTTP 访问日志，并在 metrics 非空时上报请求计数与耗时直方图。
func RequestLogAndMetricsMiddleware(logger *slog.Logger, metrics *obs.Metrics) func(http.Handler) http.Handler {
	trustProxy := mwEnvBool("TRUST_PROXY_HEADERS", false)

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			reqID := resolveRequestID(r.Header.Get("X-Request-ID"))
			w.Header().Set("X-Request-ID", reqID)

			ctx := context.WithValue(r.Context(), requestIDCtxKey{}, reqID)
			req := r.WithContext(ctx)

			rec := &statusRecorder{
				ResponseWriter: w,
				status:         http.StatusOK,
			}
			next.ServeHTTP(rec, req)

			dur := time.Since(start)
			if metrics != nil && req.URL.Path != "/metrics" {
				metrics.RecordHTTPRequest(req.URL.Path, req.Method, rec.status, dur.Seconds())
			}

			l := logger
			if l == nil {
				l = slog.Default()
			}

			workerID := WorkerIDFromRequest(req)
			if workerID == "" && (req.URL.Path == "/api/worker" || strings.HasPrefix(req.URL.Path, "/api/worker/")) {
				workerID = defaultLogWorkerIDWhenUnassigned
			}

			level := accessLogLevel(req.URL.Path, rec.status)
			l.Log(req.Context(), level, "http request",
				"method", req.Method,
				"path", req.URL.Path,
				"status", rec.status,
				"bytes", rec.bytes,
				"duration_ms", dur.Milliseconds(),
				"client_ip", ClientIP(req, trustProxy),
				"request_id", reqID,
				"worker_id", workerID,
			)
		})
	}
}

func accessLogLevel(path string, status int) slog.Level {
	if status >= 500 {
		return slog.LevelError
	}
	if status < 400 {
		if path == "/healthz" || path == "/metrics" {
			return slog.LevelDebug
		}
		if path == "/api/worker/claim" && status == http.StatusNoContent {
			return slog.LevelDebug
		}
	}
	return slog.LevelInfo
}

func resolveRequestID(incoming string) string {
	s := strings.TrimSpace(incoming)
	if isSafeRequestID(s) {
		return s
	}
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err == nil {
		return hex.EncodeToString(buf[:])
	}
	return strconv.FormatInt(time.Now().UnixNano(), 16)
}

func isSafeRequestID(s string) bool {
	if s == "" || len(s) > maxRequestIDHeaderLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < 0x21 || c > 0x7e {
			return false
		}
	}
	return true
}

func mwEnvBool(key string, def bool) bool {
	raw := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	switch raw {
	case "":
		return def
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return def
	}
}

func mwEnvInt(key string, def int, allowZero bool) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return def
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v < 0 || (!allowZero && v == 0) {
		return def
	}
	return v
}

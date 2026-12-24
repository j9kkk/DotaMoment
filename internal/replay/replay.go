// Package replay 负责从 OpenDota 找到 Valve 回放直链，并把下载到的压缩回放按魔数解压成 .dem。
package replay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 回放拉取细粒度子阶段（供控制面写入 jobs.stage 与预览实时状态使用）。
const (
	StageSyncingMeta   = "syncing_replay_meta"
	StageDownloading   = "downloading_replay"
	StageDecompressing = "decompressing_replay"
)

// FetchProgressFunc 报告回放拉取过程中的细粒度阶段、阶段内百分比（0..100）与人类可读明细。
type FetchProgressFunc func(stage string, pct int, detail string)

// ErrRateLimited 表示 OpenDota 上游触发 429 限流（重试耗尽后返回）。
var ErrRateLimited = errors.New("OpenDota 接口限流，请 1 分钟后重试")

// OpenDotaBaseURL 是 OpenDota API 根地址，测试时可替换。
const OpenDotaBaseURL = "https://api.opendota.com/api"

// ValveReplayPattern 是 Valve 回放 CDN 的直链模板（默认值）。
const ValveReplayPattern = "http://replay%d.valve.net/570/%d_%d.dem.bz2"

const (
	// metadataTimeout 是 OpenDota 元数据查询的总超时（响应只有几十 KB）。
	metadataTimeout = 60 * time.Second
	// downloadHeaderTimeout 是大回放下载的等首字节超时。
	downloadHeaderTimeout = 60 * time.Second
	// downloadStallTimeout 是下载过程中「连续多久没有新数据」才算失败。
	// 161 MiB 的 bz2 走代理可能要好几分钟，不能给整个下载设总超时。
	downloadStallTimeout = 120 * time.Second
	// maxMetadataBytes 是元数据响应体的读取上限。
	maxMetadataBytes = 8 << 20
	// defaultMatchCacheTTL 是比赛回放元数据持久化缓存默认时长（24 小时）。
	defaultMatchCacheTTL = 24 * time.Hour
	// envRecentCacheTTL 是 NewClientFromEnv 装配的近期战绩默认缓存时长（120 秒）。
	envRecentCacheTTL = 120 * time.Second
	// maxRetryAfter 限制遵循 OpenDota Retry-After 响应头的单次最长等待时长。
	maxRetryAfter = 10 * time.Second
)

// MatchInfo 是 OpenDota 比赛详情（或 /replays 条目）中本卡需要的字段。
//
// replay_salt 是 OpenDota 比赛详情里的顶层字段（不是 od_data.salt），
// 与 cluster 一起拼出 Valve 回放直链。
type MatchInfo struct {
	MatchID      int64  `json:"match_id"`
	Cluster      int    `json:"cluster"`
	ReplaySalt   uint64 `json:"replay_salt"`
	ReplayURLRaw string `json:"replay_url"`
	Duration     int    `json:"duration"`
}

// ReplayURL 返回按默认模板拼装的回放直链（未提供 replay_url 时）。
func (m *MatchInfo) ReplayURL() (string, error) {
	return (&Client{}).replayURL(m)
}

// Client 是 OpenDota API 客户端。HTTP 走 http.ProxyFromEnvironment（自动识别 HTTP_PROXY/HTTPS_PROXY）。
type Client struct {
	BaseURL string
	HTTP    *http.Client
	// APIKey 是可选的 OpenDota API Key；非空时自动附加到所有 OpenDota 请求查询参数。
	APIKey string
	// APIRetryBackoff 覆盖 OpenDota 元数据请求遇到 429/502/503/504 时的重试退避序列。
	// 为空（含零值 &Client{}）时不重试以保持向后兼容；NewClient/NewClientFromEnv 默认 1s/2s。
	APIRetryBackoff []time.Duration
	// ValvePattern 可覆盖 Valve 直链模板（模板参数：cluster、match_id、salt）。
	ValvePattern string
	// downloadBackoff 覆盖下载重试的退避序列（测试用；为空时使用默认 1s/2s/4s）。
	downloadBackoff []time.Duration
	// parsePollDelays 覆盖触发 OpenDota POST /request/{id} 后轮询 /matches/{id} 的等待间隔（测试用）。
	parsePollDelays []time.Duration

	// recentMu 保护近期战绩的内存缓存，防止频繁查询触发 OpenDota 限流。
	recentMu         sync.Mutex
	recentCache      map[int64]recentCacheEntry
	recentCacheTTL   time.Duration
	recentStaleGrace time.Duration
	matchCacheTTL    time.Duration
	nowFunc          func() time.Time
	sleepFunc        func(ctx context.Context, d time.Duration) error

	// cacheMu 保护可选的持久化 SQLite 缓存。
	cacheMu sync.RWMutex
	cache   *SQLiteCache

	// OnHTTPStatus 是可选的 OpenDota 响应状态码回调（供 Prometheus 指标与 429 告警统计）。
	OnHTTPStatus func(endpoint string, status int)
}

// defaultAPIRetryBackoff 是 OpenDota API 遇到 429/5xx 时的默认退避序列：最多重试 2 次（1s → 2s）。
var defaultAPIRetryBackoff = []time.Duration{time.Second, 2 * time.Second}

// downloadRetryBackoff 是回放下载失败后的指数退避序列：最多重试 3 次，间隔 1s / 2s / 4s。
var downloadRetryBackoff = []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}

// defaultParsePollDelays 是触发 OpenDota POST /request/{match_id} 后轮询等待 replay_salt 的间隔。
var defaultParsePollDelays = []time.Duration{2 * time.Second, 3 * time.Second, 4 * time.Second, 5 * time.Second, 6 * time.Second}

var apiKeyQueryRe = regexp.MustCompile(`(?i)([?&]api_key=)[^&\s"'<>]*`)

// NewClient 构造默认客户端（带 429/5xx 退避重试与 24h 比赛元数据缓存 TTL）。
//
// 注意：不能给 http.Client 设 Timeout —— 大回放下载会被全局超时掐断。
// 这里只限制「等首字节」时间，元数据查询另加 context 超时，下载过程中由 stallReader 兜住卡死。
func NewClient() *Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.ResponseHeaderTimeout = downloadHeaderTimeout
	backoff := make([]time.Duration, len(defaultAPIRetryBackoff))
	copy(backoff, defaultAPIRetryBackoff)
	return &Client{
		BaseURL:         OpenDotaBaseURL,
		HTTP:            &http.Client{Transport: tr},
		APIRetryBackoff: backoff,
		matchCacheTTL:   defaultMatchCacheTTL,
	}
}

// NewClientFromEnv 从环境变量装配生产配置：
//   - OPENDOTA_API_KEY
//   - OPENDOTA_RECENT_CACHE_TTL_SEC（默认 120）
//   - OPENDOTA_MATCH_CACHE_TTL_HOURS（默认 24）
//   - APIRetryBackoff 默认 1s / 2s
func NewClientFromEnv() *Client {
	c := NewClient()
	c.APIKey = strings.TrimSpace(os.Getenv("OPENDOTA_API_KEY"))

	recentTTL := envRecentCacheTTL
	if raw := strings.TrimSpace(os.Getenv("OPENDOTA_RECENT_CACHE_TTL_SEC")); raw != "" {
		if sec, err := strconv.Atoi(raw); err == nil && sec > 0 {
			recentTTL = time.Duration(sec) * time.Second
		}
	}
	c.recentCacheTTL = recentTTL

	matchTTL := defaultMatchCacheTTL
	if raw := strings.TrimSpace(os.Getenv("OPENDOTA_MATCH_CACHE_TTL_HOURS")); raw != "" {
		if hrs, err := strconv.Atoi(raw); err == nil && hrs > 0 {
			matchTTL = time.Duration(hrs) * time.Hour
		}
	}
	c.matchCacheTTL = matchTTL
	return c
}

// SetCache 注入独立的 SQLite 持久化缓存；传 nil 可关闭持久化缓存。
func (c *Client) SetCache(cache *SQLiteCache) {
	c.cacheMu.Lock()
	c.cache = cache
	c.cacheMu.Unlock()
}

func (c *Client) getCache() *SQLiteCache {
	c.cacheMu.RLock()
	defer c.cacheMu.RUnlock()
	return c.cache
}

func (c *Client) matchTTL() time.Duration {
	if c.matchCacheTTL > 0 {
		return c.matchCacheTTL
	}
	return defaultMatchCacheTTL
}

func matchReplayCacheKey(matchID int64) string {
	return fmt.Sprintf("match_replay:%d", matchID)
}

func (c *Client) baseURL() string {
	if c.BaseURL == "" {
		return OpenDotaBaseURL
	}
	return strings.TrimRight(c.BaseURL, "/")
}

func (c *Client) httpClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return http.DefaultClient
}

// replayURL 返回比赛的回放直链：优先 OpenDota 给的 replay_url，否则按模板拼装。
func (c *Client) replayURL(m *MatchInfo) (string, error) {
	if u := strings.TrimSpace(m.ReplayURLRaw); u != "" {
		return u, nil
	}
	pattern := c.ValvePattern
	if pattern == "" {
		pattern = ValveReplayPattern
	}
	if m.Cluster == 0 || m.ReplaySalt == 0 {
		return "", fmt.Errorf("比赛 %d 缺少 replay_url 且 cluster/replay_salt 不完整（cluster=%d salt=%d）",
			m.MatchID, m.Cluster, m.ReplaySalt)
	}
	return fmt.Sprintf(pattern, m.Cluster, m.MatchID, m.ReplaySalt), nil
}

// Match 拉取比赛详情。
func (c *Client) Match(matchID int64) (*MatchInfo, error) {
	ctx, cancel := context.WithTimeout(context.Background(), metadataTimeout)
	defer cancel()

	body, err := c.getJSON(ctx, fmt.Sprintf("%s/matches/%d", c.baseURL(), matchID), "OpenDota")
	if err != nil {
		return nil, err
	}
	var mi MatchInfo
	if err := json.Unmarshal(body, &mi); err != nil {
		return nil, fmt.Errorf("解析 OpenDota 响应失败: %w", err)
	}
	if mi.MatchID == 0 {
		mi.MatchID = matchID
	}
	return &mi, nil
}

// Replays 查询 OpenDota /replays?match_id=：部分比赛的详情里没有 cluster/replay_salt，
// 但回放列表接口仍会给出。返回的条目可能为空列表。
func (c *Client) Replays(matchID int64) ([]MatchInfo, error) {
	ctx, cancel := context.WithTimeout(context.Background(), metadataTimeout)
	defer cancel()

	u := fmt.Sprintf("%s/replays?match_id=%d", c.baseURL(), matchID)
	body, err := c.getJSON(ctx, u, "OpenDota /replays")
	if err != nil {
		return nil, err
	}
	var list []MatchInfo
	if err := json.Unmarshal(body, &list); err == nil {
		return list, nil
	}
	var one MatchInfo
	if err := json.Unmarshal(body, &one); err != nil {
		return nil, fmt.Errorf("解析 OpenDota /replays 响应失败: %w", err)
	}
	return []MatchInfo{one}, nil
}

// RequestParse 向 OpenDota POST /request/{match_id} 请求向 Valve GC 拉取回放盐值并解析。
// 普通局/国服局/快速模式（Turbo）在 OpenDota 上通常未预解析，触发后数秒内 /matches/{id} 即可带上 replay_salt/replay_url。
func (c *Client) RequestParse(matchID int64) error {
	ctx, cancel := context.WithTimeout(context.Background(), metadataTimeout)
	defer cancel()

	u := fmt.Sprintf("%s/request/%d", c.baseURL(), matchID)
	_, err := c.postJSON(ctx, u, "OpenDota /request")
	return err
}

// MatchReplay 取比赛的回放直链信息：
//  1. 优先查持久化 SQLite 缓存（若已注入）；
//  2. 查 /matches/{id}；
//  3. 详情存在但缺 replay_salt/replay_url（常见于未解析的国服局、快速模式或新对局）时，
//     自动调用 POST /request/{id} 向 OpenDota 请求拿盐并短暂轮询 /matches/{id}；
//  4. 若仍未拿到，再兼容回落查 /replays?match_id=。
func (c *Client) MatchReplay(matchID int64) (*MatchInfo, error) {
	return c.MatchReplayWithProgress(matchID, nil)
}

// MatchReplayWithProgress 是 MatchReplay 的带进度回调版本，向调用方报告拿盐/轮询子阶段。
func (c *Client) MatchReplayWithProgress(matchID int64, onProgress FetchProgressFunc) (*MatchInfo, error) {
	if cache := c.getCache(); cache != nil {
		if raw, ok, err := cache.Get(matchReplayCacheKey(matchID), c.now()); err == nil && ok {
			var cached MatchInfo
			if json.Unmarshal(raw, &cached) == nil {
				if cached.MatchID == 0 {
					cached.MatchID = matchID
				}
				if _, uErr := c.replayURL(&cached); uErr == nil {
					return &cached, nil
				}
			}
		}
	}

	if onProgress != nil {
		onProgress(StageSyncingMeta, 15, "正在查询 OpenDota 回放信息")
	}

	mi, mErr := c.Match(matchID)
	if mErr == nil {
		if _, err := c.replayURL(mi); err == nil {
			c.cacheMatchReplay(matchID, mi)
			return mi, nil
		}
		// 比赛存在但尚无 replay_salt/replay_url：尝试向 OpenDota 触发一次解析请求并轮询等待拿盐。
		if onProgress != nil {
			onProgress(StageSyncingMeta, 30, "新对局尚未同步回放地址，已向 OpenDota 请求同步")
		}
		if rErr := c.RequestParse(matchID); rErr == nil {
			delays := c.parsePollDelays
			if delays == nil {
				delays = defaultParsePollDelays
			}
			for idx, d := range delays {
				if onProgress != nil {
					pct := 35 + (idx+1)*55/max(1, len(delays))
					onProgress(StageSyncingMeta, pct, fmt.Sprintf("等待 OpenDota 同步官方回放地址（第 %d/%d 次查询）", idx+1, len(delays)))
				}
				if d > 0 {
					time.Sleep(d)
				}
				polled, pErr := c.Match(matchID)
				if pErr == nil {
					if _, err := c.replayURL(polled); err == nil {
						c.cacheMatchReplay(matchID, polled)
						return polled, nil
					}
				}
			}
		}
	} else if errors.Is(mErr, ErrRateLimited) {
		return nil, mErr
	}

	list, lErr := c.Replays(matchID)
	if lErr == nil {
		for i := range list {
			if list[i].MatchID == 0 {
				list[i].MatchID = matchID
			}
			if list[i].MatchID != matchID {
				continue
			}
			if _, err := c.replayURL(&list[i]); err == nil {
				c.cacheMatchReplay(matchID, &list[i])
				return &list[i], nil
			}
		}
	}
	if mErr != nil {
		return nil, mErr
	}
	if lErr != nil {
		return nil, fmt.Errorf("比赛 %d 在 OpenDota 暂未获取到回放盐值（已自动触发解析，可能超过 Valve 保留期或解析队列繁忙，请稍后重试；/replays 回落: %w）", matchID, lErr)
	}
	return nil, fmt.Errorf("比赛 %d 没有可用的回放直链信息（cluster/replay_salt 缺失）", matchID)
}

func (c *Client) cacheMatchReplay(matchID int64, mi *MatchInfo) {
	cache := c.getCache()
	if cache == nil || mi == nil {
		return
	}
	if _, err := c.replayURL(mi); err != nil {
		return
	}
	if data, err := json.Marshal(mi); err == nil {
		_ = cache.Set(matchReplayCacheKey(matchID), data, c.now().Add(c.matchTTL()))
	}
}

// getJSON 发一次 GET 并返回响应体（大小上限 maxMetadataBytes），按 APIRetryBackoff 处理 429/5xx 重试。
func (c *Client) getJSON(ctx context.Context, rawURL, what string) ([]byte, error) {
	return c.doAPIRequest(ctx, http.MethodGet, rawURL, what, maxMetadataBytes)
}

// postJSON 发一次 POST 并返回响应体，按 APIRetryBackoff 处理 429/5xx 重试。
func (c *Client) postJSON(ctx context.Context, rawURL, what string) ([]byte, error) {
	return c.doAPIRequest(ctx, http.MethodPost, rawURL, what, 4096)
}

func (c *Client) doAPIRequest(ctx context.Context, method, rawURL, what string, maxBody int64) ([]byte, error) {
	targetURL, err := c.withAPIKey(rawURL)
	if err != nil {
		return nil, c.sanitizeErr(err)
	}

	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("请求 %s 失败: %w", what, err)
		}

		req, err := http.NewRequestWithContext(ctx, method, targetURL, nil)
		if err != nil {
			return nil, c.sanitizeErr(err)
		}

		resp, err := c.httpClient().Do(req)
		if err != nil {
			return nil, fmt.Errorf("请求 %s 失败: %w", what, c.sanitizeErr(err))
		}
		if c.OnHTTPStatus != nil {
			c.OnHTTPStatus(normalizeOpenDotaEndpoint(what), resp.StatusCode)
		}

		body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxBody))
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, fmt.Errorf("读取 %s 响应失败: %w", what, c.sanitizeErr(readErr))
		}

		if (method == http.MethodGet && resp.StatusCode == http.StatusOK) ||
			(method != http.MethodGet && resp.StatusCode >= 200 && resp.StatusCode < 300) {
			return body, nil
		}

		if isRetryableAPIStatus(resp.StatusCode) && attempt < len(c.APIRetryBackoff) {
			wait := c.APIRetryBackoff[attempt]
			if ra, ok := parseRetryAfter(resp.Header.Get("Retry-After"), c.now()); ok {
				wait = ra
			}
			if err := c.sleepWithContext(ctx, wait); err != nil {
				return nil, fmt.Errorf("请求 %s 失败: %w", what, err)
			}
			continue
		}

		snippet := redactSecretString(strings.TrimSpace(string(body[:min(len(body), 512)])), c.APIKey)
		if resp.StatusCode == http.StatusTooManyRequests {
			return nil, fmt.Errorf("%w (%s 返回 429: %s)", ErrRateLimited, what, snippet)
		}
		return nil, fmt.Errorf("%s 返回 %d: %s", what, resp.StatusCode, snippet)
	}
}

func (c *Client) withAPIKey(rawURL string) (string, error) {
	key := strings.TrimSpace(c.APIKey)
	if key == "" {
		return rawURL, nil
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", err
	}
	q := u.Query()
	q.Set("api_key", key)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func normalizeOpenDotaEndpoint(what string) string {
	w := strings.ToLower(strings.TrimSpace(what))
	switch {
	case strings.Contains(w, "recent"):
		return "recentMatches"
	case strings.Contains(w, "replays"):
		return "replays"
	case strings.Contains(w, "request"):
		return "request"
	case strings.Contains(w, "refresh"):
		return "refresh"
	default:
		return "matches"
	}
}

func redactURL(rawURL string) string {
	if rawURL == "" {
		return ""
	}
	if u, err := url.Parse(rawURL); err == nil {
		q := u.Query()
		if q.Has("api_key") {
			q.Set("api_key", "REDACTED")
			u.RawQuery = q.Encode()
			return u.String()
		}
	}
	return apiKeyQueryRe.ReplaceAllString(rawURL, "${1}REDACTED")
}

func redactSecretString(s, apiKey string) string {
	out := apiKeyQueryRe.ReplaceAllString(s, "${1}REDACTED")
	if key := strings.TrimSpace(apiKey); key != "" {
		out = strings.ReplaceAll(out, key, "REDACTED")
		if esc := url.QueryEscape(key); esc != key {
			out = strings.ReplaceAll(out, esc, "REDACTED")
		}
	}
	return out
}

func (c *Client) sanitizeErr(err error) error {
	if err == nil {
		return nil
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return &url.Error{
			Op:  urlErr.Op,
			URL: redactURL(urlErr.URL),
			Err: c.sanitizeErr(urlErr.Err),
		}
	}
	key := strings.TrimSpace(c.APIKey)
	if key != "" && (strings.Contains(err.Error(), key) || strings.Contains(err.Error(), url.QueryEscape(key))) {
		return errors.New(redactSecretString(err.Error(), key))
	}
	return err
}

func isRetryableAPIStatus(code int) bool {
	return code == http.StatusTooManyRequests ||
		code == http.StatusBadGateway ||
		code == http.StatusServiceUnavailable ||
		code == http.StatusGatewayTimeout
}

func parseRetryAfter(header string, now time.Time) (time.Duration, bool) {
	s := strings.TrimSpace(header)
	if s == "" {
		return 0, false
	}
	if sec, err := strconv.Atoi(s); err == nil {
		if sec < 0 {
			return 0, false
		}
		d := time.Duration(sec) * time.Second
		if d > maxRetryAfter {
			d = maxRetryAfter
		}
		return d, true
	}
	if t, err := http.ParseTime(s); err == nil {
		d := t.Sub(now)
		if d < 0 {
			d = 0
		}
		if d > maxRetryAfter {
			d = maxRetryAfter
		}
		return d, true
	}
	return 0, false
}

func (c *Client) sleepWithContext(ctx context.Context, d time.Duration) error {
	if c.sleepFunc != nil {
		return c.sleepFunc(ctx, d)
	}
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// retryableDownloadError 标记一次下载失败是否值得重试（网络瞬断 / 5xx / 响应截断）。
type retryableDownloadError struct{ err error }

func (e *retryableDownloadError) Error() string { return e.err.Error() }
func (e *retryableDownloadError) Unwrap() error { return e.err }

// Download 把 url 下载到 dest（临时文件 + 原子重命名）。
// 不设总超时：只要还在持续收数据就一直下；连续 downloadStallTimeout 没有新数据才取消。
// 遇到网络瞬断、5xx 或响应被截断（io.ErrUnexpectedEOF）时按 1s/2s/4s 退避最多重试 3 次；
// 每次失败都立即清理 .part 残留，避免下一次重试拼接出坏文件。
func (c *Client) Download(url, dest string) (int64, error) {
	return c.DownloadWithProgress(url, dest, nil)
}

// DownloadWithProgress 把 url 下载到 dest，并在下载过程中节流回调字节进度。
func (c *Client) DownloadWithProgress(url, dest string, onProgress FetchProgressFunc) (int64, error) {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return 0, err
	}
	backoff := c.downloadBackoff
	if backoff == nil {
		backoff = downloadRetryBackoff
	}
	var (
		n   int64
		err error
	)
	for attempt := 0; ; attempt++ {
		if attempt > 0 && onProgress != nil {
			onProgress(StageDownloading, 0, fmt.Sprintf("回放下载波动，正在第 %d 次重试", attempt+1))
		}
		n, err = c.downloadOnce(url, dest, onProgress)
		if err == nil {
			return n, nil
		}
		var retryable *retryableDownloadError
		if !errors.As(err, &retryable) || attempt >= len(backoff) {
			return n, err
		}
		time.Sleep(backoff[attempt])
	}
}

// downloadOnce 执行一次下载尝试；失败时保证 .part 被清理干净。
func (c *Client) downloadOnce(url, dest string, onProgress FetchProgressFunc) (int64, error) {
	tmp := dest + ".part"
	// 清掉上一次失败/进程被杀留下的 .part，绝不续写到旧数据上。
	_ = os.Remove(tmp)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, err
	}
	if onProgress != nil {
		onProgress(StageDownloading, 2, "正在连接 Valve 回放服务器")
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return 0, &retryableDownloadError{fmt.Errorf("下载回放失败: %w", err)}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		derr := fmt.Errorf("下载回放失败: HTTP %d (%s)", resp.StatusCode, url)
		if resp.StatusCode >= 500 {
			return 0, &retryableDownloadError{derr}
		}
		return 0, derr
	}

	f, err := os.Create(tmp)
	if err != nil {
		return 0, err
	}
	stall := time.AfterFunc(downloadStallTimeout, cancel)
	defer stall.Stop()

	var reader io.Reader = &stallReader{r: resp.Body, timer: stall}
	if onProgress != nil {
		reader = &downloadProgressReader{
			r:          reader,
			total:      resp.ContentLength,
			onProgress: onProgress,
			lastEmit:   time.Now().Add(-2 * time.Second),
		}
	}

	n, err := io.Copy(f, reader)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp)
		return n, &retryableDownloadError{fmt.Errorf("写入回放失败: %w", err)}
	}
	if err := os.Rename(tmp, dest); err != nil {
		os.Remove(tmp)
		return n, err
	}
	if onProgress != nil {
		onProgress(StageDownloading, 100, fmt.Sprintf("回放下载完成（%s）", HumanSize(n)))
	}
	return n, nil
}

type downloadProgressReader struct {
	r          io.Reader
	total      int64
	read       int64
	lastPct    int
	lastEmit   time.Time
	onProgress FetchProgressFunc
}

func (d *downloadProgressReader) Read(p []byte) (int, error) {
	n, err := d.r.Read(p)
	if n > 0 {
		d.read += int64(n)
		now := time.Now()
		pct := 50
		var detail string
		if d.total > 0 {
			pct = int(d.read * 100 / d.total)
			if pct > 99 {
				pct = 99
			}
			if pct < 1 {
				pct = 1
			}
			detail = fmt.Sprintf("已下载 %s / %s", HumanSize(d.read), HumanSize(d.total))
		} else {
			detail = fmt.Sprintf("已下载 %s", HumanSize(d.read))
		}
		if pct >= d.lastPct+5 || now.Sub(d.lastEmit) >= 800*time.Millisecond {
			d.lastPct = pct
			d.lastEmit = now
			d.onProgress(StageDownloading, pct, detail)
		}
	}
	return n, err
}

// stallReader 每次收到数据都重置超时计时器；读不到数据超过超时时间时由调用方取消请求。
type stallReader struct {
	r     io.Reader
	timer *time.Timer
}

func (s *stallReader) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	if n > 0 {
		s.timer.Reset(downloadStallTimeout)
	}
	return n, err
}

// FetchReplay 是「拉元数据 → 下载压缩包 → 按魔数解压」的一步入口。
// 若 demPath 已存在且是完整 .dem，则直接复用（不重复下载）。
// 返回回放直链与 dem 文件大小。
func FetchReplay(c *Client, matchID int64, workDir string) (replayURL, demPath string, size int64, err error) {
	return FetchReplayWithProgress(c, matchID, workDir, nil)
}

// FetchReplayWithProgress 是 FetchReplay 的带细粒度进度回调版本。
func FetchReplayWithProgress(c *Client, matchID int64, workDir string, onProgress FetchProgressFunc) (replayURL, demPath string, size int64, err error) {
	demPath = filepath.Join(workDir, fmt.Sprintf("%d.dem", matchID))
	if ok, sz := IsCompleteDem(demPath); ok {
		if onProgress != nil {
			onProgress(StageDownloading, 100, fmt.Sprintf("命中本地回放缓存（%s），跳过下载", HumanSize(sz)))
		}
		return cachedReplayURL(c, matchID, demPath), demPath, sz, nil
	}

	mi, err := c.MatchReplayWithProgress(matchID, onProgress)
	if err != nil {
		return "", "", 0, err
	}
	replayURL, err = c.replayURL(mi)
	if err != nil {
		return "", "", 0, err
	}

	raw := filepath.Join(workDir, fmt.Sprintf("%d.dem.download", matchID))
	defer os.Remove(raw)
	if _, err := c.DownloadWithProgress(replayURL, raw, onProgress); err != nil {
		return replayURL, "", 0, err
	}
	if onProgress != nil {
		onProgress(StageDecompressing, 15, "正在本地解压并校验回放文件")
	}
	if err := DecompressFile(raw, demPath); err != nil {
		return replayURL, "", 0, err
	}
	st, err := os.Stat(demPath)
	if err != nil {
		return replayURL, "", 0, err
	}
	if onProgress != nil {
		onProgress(StageDecompressing, 100, fmt.Sprintf("回放解压就绪（%s）", HumanSize(st.Size())))
	}
	// 记下直链，供缓存命中时回填 highlights.replay_url（契约字段）。
	_ = os.WriteFile(replayURLSidecar(demPath), []byte(replayURL), 0o644)
	return replayURL, demPath, st.Size(), nil
}

// replayURLSidecar 是 demPath 旁的直链记录文件。
func replayURLSidecar(demPath string) string { return demPath + ".url" }

// cachedReplayURL 在复用已解压录像时取回直链：优先读 sidecar；
// 老缓存没有 sidecar 时尽力查一次元数据回填，查询失败不影响复用。
func cachedReplayURL(c *Client, matchID int64, demPath string) string {
	if b, err := os.ReadFile(replayURLSidecar(demPath)); err == nil {
		if u := strings.TrimSpace(string(b)); u != "" {
			return u
		}
	}
	mi, err := c.MatchReplay(matchID)
	if err != nil {
		return ""
	}
	u, err := c.replayURL(mi)
	if err != nil || u == "" {
		return ""
	}
	_ = os.WriteFile(replayURLSidecar(demPath), []byte(u), 0o644)
	return u
}

// IsCompleteDem 判断路径上是否已是一份完整的（未压缩）回放。
func IsCompleteDem(path string) (bool, int64) {
	f, err := os.Open(path)
	if err != nil {
		return false, 0
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Size() <= int64(len(DemMagic)) {
		return false, 0
	}
	head := make([]byte, 8)
	if _, err := io.ReadFull(f, head); err != nil {
		return false, 0
	}
	return string(head[:len(DemMagic)]) == DemMagic, st.Size()
}

// 回放与压缩格式的魔数。
const (
	// DemMagic 是已解压 Source2 回放的文件头。
	DemMagic = "PBDEMS2"
	// ZstdMagic 是 zstd 帧头（0x28 0xB5 0x2F 0xFD）。
	ZstdMagic = "\x28\xb5\x2f\xfd"
	// Bzip2Magic 是 bzip2 文件头（"BZh"）。
	Bzip2Magic = "BZh"
)

// Sniff 根据文件头返回压缩格式："zstd" / "bzip2" / "none"。
func Sniff(head []byte) string {
	switch {
	case len(head) >= 4 && string(head[:4]) == ZstdMagic:
		return "zstd"
	case len(head) >= 3 && string(head[:3]) == Bzip2Magic:
		return "bzip2"
	default:
		return "none"
	}
}

// DecompressFile 按魔数把 src 解压/复制到 dest。
// zstd → klauspost/compress/zstd；bzip2 → 标准库；已是 .dem 则原样复制。
// 遇到未知魔数时报错并保留已有文件不被覆盖。
func DecompressFile(src, dest string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	head := make([]byte, 8)
	n, err := io.ReadFull(in, head)
	if err != nil && err != io.ErrUnexpectedEOF {
		return fmt.Errorf("读取回放文件头失败: %w", err)
	}
	head = head[:n]

	if _, err := in.Seek(0, io.SeekStart); err != nil {
		return err
	}

	kind := Sniff(head)
	if kind == "none" && !strings.HasPrefix(string(head), DemMagic) {
		return fmt.Errorf("无法识别的回放格式（文件头 % x）", head)
	}

	tmp := dest + ".part"
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	defer func() {
		out.Close()
		if err != nil {
			os.Remove(tmp)
		}
	}()

	switch kind {
	case "zstd":
		zr, zerr := newZstdReader(in)
		if zerr != nil {
			err = zerr
			return err
		}
		defer zr.Close()
		if _, err = io.Copy(out, zr); err != nil {
			return fmt.Errorf("zstd 解压失败: %w", err)
		}
	case "bzip2":
		if _, err = io.Copy(out, newBzip2Reader(in)); err != nil {
			return fmt.Errorf("bzip2 解压失败: %w", err)
		}
	default:
		if _, err = io.Copy(out, in); err != nil {
			return fmt.Errorf("复制回放失败: %w", err)
		}
	}

	if err = out.Close(); err != nil {
		return err
	}
	if err = os.Rename(tmp, dest); err != nil {
		return err
	}
	return nil
}

// HumanSize 把字节数格式化成便于日志阅读的字符串。
func HumanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return strconv.FormatInt(n, 10) + " B"
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

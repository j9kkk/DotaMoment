// Package replay 负责从 OpenDota 找到 Valve 回放直链，并把下载到的压缩回放按魔数解压成 .dem。
package replay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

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
	// ValvePattern 可覆盖 Valve 直链模板（模板参数：cluster、match_id、salt）。
	ValvePattern string
	// downloadBackoff 覆盖下载重试的退避序列（测试用；为空时使用默认 1s/2s/4s）。
	downloadBackoff []time.Duration
	// parsePollDelays 覆盖触发 OpenDota POST /request/{id} 后轮询 /matches/{id} 的等待间隔（测试用）。
	parsePollDelays []time.Duration

	// recentMu 保护近期战绩的 60 秒内存缓存，防止频繁查询触发 OpenDota 限流。
	recentMu       sync.Mutex
	recentCache    map[int64]recentCacheEntry
	recentCacheTTL time.Duration
	nowFunc        func() time.Time
}

// downloadRetryBackoff 是回放下载失败后的指数退避序列：最多重试 3 次，间隔 1s / 2s / 4s。
var downloadRetryBackoff = []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}

// defaultParsePollDelays 是触发 OpenDota POST /request/{match_id} 后轮询等待 replay_salt 的间隔。
var defaultParsePollDelays = []time.Duration{2 * time.Second, 3 * time.Second, 4 * time.Second, 5 * time.Second, 6 * time.Second}

// NewClient 构造默认客户端。
//
// 注意：不能给 http.Client 设 Timeout —— 大回放下载会被全局超时掐断。
// 这里只限制「等首字节」时间，元数据查询另加 context 超时，下载过程中由 stallReader 兜住卡死。
func NewClient() *Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.ResponseHeaderTimeout = downloadHeaderTimeout
	return &Client{
		BaseURL: OpenDotaBaseURL,
		HTTP:    &http.Client{Transport: tr},
	}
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
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, nil)
	if err != nil {
		return err
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return fmt.Errorf("请求 OpenDota /request 失败: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("OpenDota /request 返回 %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

// MatchReplay 取比赛的回放直链信息：
//  1. 优先查 /matches/{id}；
//  2. 详情存在但缺 replay_salt/replay_url（常见于未解析的国服局、快速模式或新对局）时，
//     自动调用 POST /request/{id} 向 OpenDota 请求拿盐并短暂轮询 /matches/{id}；
//  3. 若仍未拿到，再兼容回落查 /replays?match_id=。
func (c *Client) MatchReplay(matchID int64) (*MatchInfo, error) {
	mi, mErr := c.Match(matchID)
	if mErr == nil {
		if _, err := c.replayURL(mi); err == nil {
			return mi, nil
		}
		// 比赛存在但尚无 replay_salt/replay_url：尝试向 OpenDota 触发一次解析请求并轮询等待拿盐。
		if rErr := c.RequestParse(matchID); rErr == nil {
			delays := c.parsePollDelays
			if delays == nil {
				delays = defaultParsePollDelays
			}
			for _, d := range delays {
				if d > 0 {
					time.Sleep(d)
				}
				polled, pErr := c.Match(matchID)
				if pErr == nil {
					if _, err := c.replayURL(polled); err == nil {
						return polled, nil
					}
				}
			}
		}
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

// getJSON 发一次 GET 并返回响应体（大小上限 maxMetadataBytes）。
func (c *Client) getJSON(ctx context.Context, url, what string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("请求 %s 失败: %w", what, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxMetadataBytes))
	if err != nil {
		return nil, fmt.Errorf("读取 %s 响应失败: %w", what, err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s 返回 %d: %s", what, resp.StatusCode, strings.TrimSpace(string(body[:min(len(body), 512)])))
	}
	return body, nil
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
		n, err = c.downloadOnce(url, dest)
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
func (c *Client) downloadOnce(url, dest string) (int64, error) {
	tmp := dest + ".part"
	// 清掉上一次失败/进程被杀留下的 .part，绝不续写到旧数据上。
	_ = os.Remove(tmp)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, err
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

	n, err := io.Copy(f, &stallReader{r: resp.Body, timer: stall})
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
	return n, nil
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
	demPath = filepath.Join(workDir, fmt.Sprintf("%d.dem", matchID))
	if ok, sz := IsCompleteDem(demPath); ok {
		return cachedReplayURL(c, matchID, demPath), demPath, sz, nil
	}

	mi, err := c.MatchReplay(matchID)
	if err != nil {
		return "", "", 0, err
	}
	replayURL, err = c.replayURL(mi)
	if err != nil {
		return "", "", 0, err
	}

	raw := filepath.Join(workDir, fmt.Sprintf("%d.dem.download", matchID))
	defer os.Remove(raw)
	if _, err := c.Download(replayURL, raw); err != nil {
		return replayURL, "", 0, err
	}
	if err := DecompressFile(raw, demPath); err != nil {
		return replayURL, "", 0, err
	}
	st, err := os.Stat(demPath)
	if err != nil {
		return replayURL, "", 0, err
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

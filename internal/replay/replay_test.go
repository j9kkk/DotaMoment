package replay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
)

func writeTemp(t *testing.T, dir, name string, data []byte) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatalf("写临时文件失败: %v", err)
	}
	return p
}

func zstdCompress(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	w, err := zstd.NewWriter(&buf)
	if err != nil {
		t.Fatalf("初始化 zstd writer 失败: %v", err)
	}
	if _, err := w.Write(data); err != nil {
		t.Fatalf("zstd 写入失败: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("zstd 关闭失败: %v", err)
	}
	return buf.Bytes()
}

// demPayload 造一个最小的「已解压回放」字节串。
func demPayload() []byte {
	return append([]byte(DemMagic), bytes.Repeat([]byte{0x42}, 4096)...)
}

func TestSniff(t *testing.T) {
	cases := []struct {
		head []byte
		want string
	}{
		{[]byte{0x28, 0xb5, 0x2f, 0xfd, 0x00}, "zstd"},
		{[]byte("BZh9"), "bzip2"},
		{[]byte("PBDEMS2"), "none"},
		{[]byte{0x00, 0x01}, "none"},
	}
	for _, c := range cases {
		if got := Sniff(c.head); got != c.want {
			t.Fatalf("Sniff(% x) = %q, 期望 %q", c.head, got, c.want)
		}
	}
}

func TestDecompressFileZstd(t *testing.T) {
	dir := t.TempDir()
	want := demPayload()
	src := writeTemp(t, dir, "m.dem.bz2", zstdCompress(t, want))
	dest := filepath.Join(dir, "m.dem")

	if err := DecompressFile(src, dest); err != nil {
		t.Fatalf("zstd 解压失败: %v", err)
	}
	got, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("读解压结果失败: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("解压内容不一致: %d vs %d 字节", len(got), len(want))
	}
	if ok, size := IsCompleteDem(dest); !ok || size != int64(len(want)) {
		t.Fatalf("IsCompleteDem 应识别为完整回放: ok=%v size=%d", ok, size)
	}
}

func TestDecompressFileBzip2(t *testing.T) {
	dir := t.TempDir()
	raw := append([]byte(DemMagic), bytes.Repeat([]byte{0x42}, 512)...)
	src := writeTemp(t, dir, "b.dem.bz2", bz2Fixture)
	dest := filepath.Join(dir, "b.dem")
	if err := DecompressFile(src, dest); err != nil {
		t.Fatalf("bzip2 解压失败: %v", err)
	}
	got, _ := os.ReadFile(dest)
	if !bytes.Equal(got, raw) {
		t.Fatalf("bzip2 解压内容不一致: %d vs %d 字节", len(got), len(raw))
	}
}

// bz2Fixture 是 bzip2("PBDEMS2" + 512*0x42) 的真实 bzip2 流（魔数 "BZh9"）。
var bz2Fixture = []byte{66, 90, 104, 57, 49, 65, 89, 38, 83, 89, 32, 249, 255, 62, 0, 0,
	7, 142, 0, 144, 0, 22, 2, 72, 0, 0, 8, 32, 0, 49, 12, 8, 18, 158, 164, 60,
	164, 111, 5, 42, 30, 155, 83, 226, 238, 72, 167, 10, 18, 4, 31, 63, 231, 192}

func TestDecompressFilePlainDem(t *testing.T) {
	dir := t.TempDir()
	want := demPayload()
	src := writeTemp(t, dir, "plain.dem.bz2", want)
	dest := filepath.Join(dir, "plain.dem")
	if err := DecompressFile(src, dest); err != nil {
		t.Fatalf("已是 .dem 的输入应被原样落盘: %v", err)
	}
	got, _ := os.ReadFile(dest)
	if !bytes.Equal(got, want) {
		t.Fatal("内容不一致")
	}
}

func TestDecompressFileUnknownMagic(t *testing.T) {
	dir := t.TempDir()
	src := writeTemp(t, dir, "bad.bin", []byte("NOTADEM\x00\x01\x02"))
	dest := filepath.Join(dir, "bad.dem")
	if err := DecompressFile(src, dest); err == nil {
		t.Fatal("未知魔数应报错")
	}
	if _, err := os.Stat(dest); err == nil {
		t.Fatal("失败时不应留下目标文件")
	}
}

func TestMatchInfoReplayURL(t *testing.T) {
	m := &MatchInfo{MatchID: 123}
	m.Cluster = 378
	m.ReplaySalt = 897466614
	u, err := m.ReplayURL()
	if err != nil {
		t.Fatalf("拼装直链失败: %v", err)
	}
	if want := "http://replay378.valve.net/570/123_897466614.dem.bz2"; u != want {
		t.Fatalf("直链 = %q，期望 %q", u, want)
	}

	withExplicit := &MatchInfo{MatchID: 1, ReplayURLRaw: "http://example.com/a.dem.bz2"}
	if u, err := withExplicit.ReplayURL(); err != nil || u != "http://example.com/a.dem.bz2" {
		t.Fatalf("应优先使用 OpenDota 给的 replay_url: %q %v", u, err)
	}

	missing := &MatchInfo{MatchID: 2}
	if _, err := missing.ReplayURL(); err == nil {
		t.Fatal("缺少 cluster/replay_salt 时应报错")
	}
}

func TestMatchReplayAutoRequestsParseWhenSaltMissing(t *testing.T) {
	var (
		mu         sync.Mutex
		requested  bool
		matchCalls int
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/matches/9118867283":
			mu.Lock()
			matchCalls++
			reqDone := requested
			calls := matchCalls
			mu.Unlock()
			if !reqDone || calls < 3 {
				// 首次及刚请求解析时暂缺 replay_salt
				_ = json.NewEncoder(w).Encode(map[string]any{
					"match_id": 9118867283,
					"cluster":  413,
					"duration": 1680,
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"match_id":    9118867283,
				"cluster":     413,
				"replay_salt": 1148589375,
				"replay_url":  "http://replay413.dota2.com.cn/570/9118867283_1148589375.dem.bz2",
				"duration":    1680,
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/request/9118867283":
			mu.Lock()
			requested = true
			mu.Unlock()
			_, _ = w.Write([]byte(`{"job":{"jobId":776415153}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := &Client{
		BaseURL:         srv.URL + "/api",
		HTTP:            srv.Client(),
		parsePollDelays: []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond},
	}
	mi, err := c.MatchReplay(9118867283)
	if err != nil {
		t.Fatalf("自动触发 OpenDota 解析后应拿到国服回放直链，实际失败: %v", err)
	}
	u, err := mi.ReplayURL()
	if err != nil || u != "http://replay413.dota2.com.cn/570/9118867283_1148589375.dem.bz2" {
		t.Fatalf("直链不符: u=%q err=%v", u, err)
	}
	mu.Lock()
	wasReq := requested
	mu.Unlock()
	if !wasReq {
		t.Fatal("应自动调用 POST /api/request/9118867283")
	}
}

// OpenDota 的 replay_salt 是比赛详情顶层字段；od_data.salt 是不存在的路径，
// 只解析后者会让兜底直链构造永远失败。
func TestMatchInfoParsesTopLevelReplaySalt(t *testing.T) {
	raw := []byte(`{"match_id": 9, "cluster": 411, "replay_salt": 123456, "duration": 2400,
		"od_data": {"salt": 0}}`)
	var mi MatchInfo
	if err := json.Unmarshal(raw, &mi); err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if mi.ReplaySalt != 123456 {
		t.Fatalf("replay_salt 应解析为 123456，实际 %d", mi.ReplaySalt)
	}
	u, err := mi.ReplayURL()
	if err != nil {
		t.Fatalf("拼装直链失败: %v", err)
	}
	if want := "http://replay411.valve.net/570/9_123456.dem.bz2"; u != want {
		t.Fatalf("直链 = %q，期望 %q", u, want)
	}
}

// 比赛详情里没有 cluster/replay_salt 时，回落到 /replays?match_id=。
func TestMatchReplayFallsBackToReplays(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/matches/9", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"match_id": 9, "duration": 2400})
	})
	mux.HandleFunc("/api/replays", func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("match_id"); got != "9" {
			t.Errorf("match_id 参数 = %q，期望 9", got)
		}
		json.NewEncoder(w).Encode([]map[string]any{
			{"match_id": 8, "cluster": 111, "replay_salt": 1},
			{"match_id": 9, "cluster": 411, "replay_salt": 123456},
		})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	c := &Client{BaseURL: srv.URL + "/api", HTTP: srv.Client()}
	mi, err := c.MatchReplay(9)
	if err != nil {
		t.Fatalf("MatchReplay 失败: %v", err)
	}
	u, err := c.replayURL(mi)
	if err != nil {
		t.Fatalf("拼装直链失败: %v", err)
	}
	if want := "http://replay411.valve.net/570/9_123456.dem.bz2"; u != want {
		t.Fatalf("直链 = %q，期望 %q", u, want)
	}
}

// TestFetchReplay 用本地 httptest 模拟 OpenDota 与 Valve CDN，覆盖下载 + 解压 + 缓存复用。
func TestFetchReplay(t *testing.T) {
	dir := t.TempDir()
	want := demPayload()
	zst := zstdCompress(t, want)

	mux := http.NewServeMux()
	mux.HandleFunc("/api/matches/42", func(w http.ResponseWriter, r *http.Request) {
		// 真实 OpenDota /matches/{id} 的字段：顶层 replay_salt + replay_url，od_data 里没有 salt。
		json.NewEncoder(w).Encode(map[string]any{
			"match_id":    42,
			"cluster":     378,
			"replay_salt": 777,
			"duration":    1800,
		})
	})
	var downloads int
	mux.HandleFunc("/570/378_42_777.dem.bz2", func(w http.ResponseWriter, r *http.Request) {
		downloads++
		w.Write(zst)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	c := &Client{BaseURL: srv.URL + "/api", HTTP: srv.Client()}
	// 覆盖 Valve 直链模板（cluster、match_id、salt），指向本地测试服务器。
	c.ValvePattern = srv.URL + "/570/%d_%d_%d.dem.bz2"

	replayURL, demPath, size, err := FetchReplay(c, 42, dir)
	if err != nil {
		t.Fatalf("FetchReplay 失败: %v", err)
	}
	if replayURL != fmt.Sprintf("%s/570/378_42_777.dem.bz2", srv.URL) {
		t.Fatalf("直链不符: %s", replayURL)
	}
	if demPath != filepath.Join(dir, "42.dem") {
		t.Fatalf("回放路径不符: %s", demPath)
	}
	if size != int64(len(want)) {
		t.Fatalf("回放大小 %d，期望 %d", size, len(want))
	}
	if downloads != 1 {
		t.Fatalf("应下载 1 次，实际 %d", downloads)
	}

	// 第二次应命中缓存，不再下载，且直链仍能回填（sidecar）。
	url2, _, size2, err := FetchReplay(c, 42, dir)
	if err != nil || size2 != size {
		t.Fatalf("缓存复用失败: size=%d err=%v", size2, err)
	}
	if url2 != replayURL {
		t.Fatalf("缓存命中后直链丢失: got %q want %q", url2, replayURL)
	}
	if downloads != 1 {
		t.Fatalf("缓存命中后不应再下载，实际下载 %d 次", downloads)
	}
}

// 老缓存（无 sidecar）且元数据不可达时：仍复用录像，直链留空但不报错。
func TestFetchReplayCacheWithoutSidecar(t *testing.T) {
	dir := t.TempDir()
	demPath := filepath.Join(dir, "77.dem")
	if err := os.WriteFile(demPath, []byte(demPayload()), 0o644); err != nil {
		t.Fatal(err)
	}
	c := &Client{BaseURL: "http://127.0.0.1:1/api", HTTP: &http.Client{Timeout: time.Second}}
	url, got, size, err := FetchReplay(c, 77, dir)
	if err != nil {
		t.Fatalf("缓存复用不应失败: %v", err)
	}
	if got != demPath || size != int64(len(demPayload())) {
		t.Fatalf("缓存路径/大小不符: %s %d", got, size)
	}
	if url != "" {
		t.Fatalf("元数据不可达时直链应为空，实际 %q", url)
	}
}

func TestHumanSize(t *testing.T) {
	if HumanSize(999) != "999 B" {
		t.Fatalf("小尺寸格式化不符: %s", HumanSize(999))
	}
	if HumanSize(161752284) == "" {
		t.Fatal("大尺寸不应为空")
	}
}

// fastRetryClient 用零退避客户端跑重试测试，避免单测真的睡 7 秒。
func fastRetryClient(srv *httptest.Server) *Client {
	return &Client{HTTP: srv.Client(), downloadBackoff: []time.Duration{0, 0, 0}}
}

// 默认退避序列必须是 1s / 2s / 4s（最多 3 次重试）。
func TestDownloadRetryBackoffDefaults(t *testing.T) {
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}
	if len(downloadRetryBackoff) != len(want) {
		t.Fatalf("默认退避序列长度 %d，期望 %d", len(downloadRetryBackoff), len(want))
	}
	for i := range want {
		if downloadRetryBackoff[i] != want[i] {
			t.Fatalf("第 %d 次退避 = %v，期望 %v", i+1, downloadRetryBackoff[i], want[i])
		}
	}
	if (&Client{}).downloadBackoff != nil {
		t.Fatal("未显式配置时应走默认退避序列")
	}
}

// 5xx 响应按退避重试，后续成功时最终落盘完整内容且不残留 .part。
func TestDownloadRetriesOn5xx(t *testing.T) {
	dir := t.TempDir()
	payload := []byte("replay-bytes-after-5xx")
	var mu sync.Mutex
	attempts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		attempts++
		n := attempts
		mu.Unlock()
		if n < 3 {
			http.Error(w, "upstream down", http.StatusBadGateway)
			return
		}
		w.Write(payload)
	}))
	defer srv.Close()

	dest := filepath.Join(dir, "m.dem.bz2")
	n, err := fastRetryClient(srv).Download(srv.URL+"/f", dest)
	if err != nil {
		t.Fatalf("5xx 后重试应成功，实际 %v", err)
	}
	if n != int64(len(payload)) {
		t.Fatalf("下载字节数 %d，期望 %d", n, len(payload))
	}
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("落盘内容不符: err=%v len=%d", err, len(got))
	}
	if attempts != 3 {
		t.Fatalf("应请求 3 次（2 次 502 + 1 次成功），实际 %d", attempts)
	}
	if _, err := os.Stat(dest + ".part"); !os.IsNotExist(err) {
		t.Fatalf("成功后不应残留 .part: %v", err)
	}
}

// 响应被截断（io.ErrUnexpectedEOF）时最多重试 3 次，每次失败立即清理 .part。
func TestDownloadRetriesOnUnexpectedEOFAndCleansPart(t *testing.T) {
	dir := t.TempDir()
	dest := filepath.Join(dir, "m.dem.bz2")
	part := dest + ".part"

	var mu sync.Mutex
	attempts := 0
	var stalePartOnAttempt []bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		attempts++
		if _, err := os.Stat(part); !os.IsNotExist(err) {
			stalePartOnAttempt = append(stalePartOnAttempt, true)
		}
		mu.Unlock()
		// 声明 4096 字节却只发 7 字节：客户端读响应体时会拿到 unexpected EOF。
		w.Header().Set("Content-Length", "4096")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("partial"))
	}))
	defer srv.Close()

	if _, err := fastRetryClient(srv).Download(srv.URL+"/f", dest); err == nil {
		t.Fatal("截断响应应返回错误")
	}
	if attempts != 4 {
		t.Fatalf("应尝试 4 次（初始 1 次 + 重试 3 次），实际 %d", attempts)
	}
	if len(stalePartOnAttempt) != 0 {
		t.Fatalf("上一次失败残留的 .part 未在重试前清理（%d 次命中）", len(stalePartOnAttempt))
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatalf("失败不应产出目标文件: %v", err)
	}
	if _, err := os.Stat(part); !os.IsNotExist(err) {
		t.Fatalf("失败后 .part 残留未清理: %v", err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 0 {
		t.Fatalf("下载失败后目录应干净，实际残留 %v", entries)
	}
}

// 网络瞬断（连接被对端直接掐断）同样重试并最终成功。
func TestDownloadRetriesOnNetworkDrop(t *testing.T) {
	dir := t.TempDir()
	payload := []byte("ok-after-drop")
	var mu sync.Mutex
	attempts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		attempts++
		n := attempts
		mu.Unlock()
		if n == 1 {
			hj, ok := w.(http.Hijacker)
			if !ok {
				t.Errorf("ResponseWriter 不支持 Hijack")
				return
			}
			conn, _, err := hj.Hijack()
			if err != nil {
				t.Errorf("Hijack 失败: %v", err)
				return
			}
			conn.Close()
			return
		}
		w.Write(payload)
	}))
	defer srv.Close()

	dest := filepath.Join(dir, "m.dem.bz2")
	n, err := fastRetryClient(srv).Download(srv.URL+"/f", dest)
	if err != nil {
		t.Fatalf("网络瞬断后重试应成功，实际 %v", err)
	}
	if n != int64(len(payload)) {
		t.Fatalf("下载字节数 %d，期望 %d", n, len(payload))
	}
	got, _ := os.ReadFile(dest)
	if !bytes.Equal(got, payload) {
		t.Fatalf("落盘内容不符: %q", got)
	}
	if attempts != 2 {
		t.Fatalf("应请求 2 次，实际 %d", attempts)
	}
}

// 4xx 不重试：立即失败且不残留 .part。
func TestDownloadDoesNotRetry4xx(t *testing.T) {
	dir := t.TempDir()
	attempts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		http.NotFound(w, r)
	}))
	defer srv.Close()

	dest := filepath.Join(dir, "m.dem.bz2")
	if _, err := fastRetryClient(srv).Download(srv.URL+"/f", dest); err == nil {
		t.Fatal("404 应直接失败")
	}
	if attempts != 1 {
		t.Fatalf("4xx 不应重试，实际请求 %d 次", attempts)
	}
	if _, err := os.Stat(dest + ".part"); !os.IsNotExist(err) {
		t.Fatalf("404 后不应残留 .part: %v", err)
	}
}

func TestNewClientAndNewClientFromEnvDefaults(t *testing.T) {
	// 零值 &Client{} 必须保持 60s 近期缓存与 0 次 API 重试，保障向后兼容。
	zero := &Client{}
	if zero.recentTTL() != 60*time.Second {
		t.Fatalf("零值 Client recentTTL = %v，期望 60s", zero.recentTTL())
	}
	if len(zero.APIRetryBackoff) != 0 {
		t.Fatalf("零值 Client APIRetryBackoff 应为空，实际 %v", zero.APIRetryBackoff)
	}

	// NewClient() 默认带 1s/2s 退避。
	nc := NewClient()
	if len(nc.APIRetryBackoff) != 2 || nc.APIRetryBackoff[0] != time.Second || nc.APIRetryBackoff[1] != 2*time.Second {
		t.Fatalf("NewClient APIRetryBackoff = %v，期望 [1s 2s]", nc.APIRetryBackoff)
	}

	// NewClientFromEnv() 默认值（空环境变量）。
	t.Setenv("OPENDOTA_API_KEY", "")
	t.Setenv("OPENDOTA_RECENT_CACHE_TTL_SEC", "")
	t.Setenv("OPENDOTA_MATCH_CACHE_TTL_HOURS", "")
	defEnv := NewClientFromEnv()
	if defEnv.APIKey != "" || defEnv.recentTTL() != 120*time.Second || defEnv.matchTTL() != 24*time.Hour {
		t.Fatalf("NewClientFromEnv 默认值不符: key=%q recent=%v match=%v", defEnv.APIKey, defEnv.recentTTL(), defEnv.matchTTL())
	}
	if len(defEnv.APIRetryBackoff) != 2 {
		t.Fatalf("NewClientFromEnv 应装配重试退避，实际 %v", defEnv.APIRetryBackoff)
	}

	// NewClientFromEnv() 自定义环境变量。
	t.Setenv("OPENDOTA_API_KEY", "  test-od-key-42  ")
	t.Setenv("OPENDOTA_RECENT_CACHE_TTL_SEC", "300")
	t.Setenv("OPENDOTA_MATCH_CACHE_TTL_HOURS", "48")
	custom := NewClientFromEnv()
	if custom.APIKey != "test-od-key-42" {
		t.Fatalf("APIKey = %q，期望 test-od-key-42", custom.APIKey)
	}
	if custom.recentTTL() != 300*time.Second {
		t.Fatalf("recentTTL = %v，期望 300s", custom.recentTTL())
	}
	if custom.matchTTL() != 48*time.Hour {
		t.Fatalf("matchTTL = %v，期望 48h", custom.matchTTL())
	}
}

func TestAPIKeyAttachedAndRedactedInErrors(t *testing.T) {
	const secret = "super-secret-opendota-key-999"
	var (
		mu       sync.Mutex
		seenKeys = make(map[string]string)
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seenKeys[r.Method+" "+r.URL.Path] = r.URL.Query().Get("api_key")
		mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/matches/10":
			_ = json.NewEncoder(w).Encode(map[string]any{"match_id": 10, "cluster": 378, "replay_salt": 123})
		case r.Method == http.MethodGet && r.URL.Path == "/api/replays":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"match_id": 10, "cluster": 378, "replay_salt": 123}})
		case r.Method == http.MethodPost && r.URL.Path == "/api/request/10":
			_, _ = w.Write([]byte(`{"job":{"jobId":1}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/matches/500":
			// 模拟上游错误体回显 URL/secret，验证脱敏。
			http.Error(w, "upstream failed for key="+secret+" url=https://api.opendota.com/api/matches/500?api_key="+secret, http.StatusInternalServerError)
		case r.Method == http.MethodGet && r.URL.Path == "/cdn/file.dem.bz2":
			_, _ = w.Write([]byte("valve-cdn-bytes"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := &Client{
		BaseURL: srv.URL + "/api",
		HTTP:    srv.Client(),
		APIKey:  secret,
	}

	if _, err := c.Match(10); err != nil {
		t.Fatalf("Match 失败: %v", err)
	}
	if _, err := c.Replays(10); err != nil {
		t.Fatalf("Replays 失败: %v", err)
	}
	if err := c.RequestParse(10); err != nil {
		t.Fatalf("RequestParse 失败: %v", err)
	}
	if _, err := c.Download(srv.URL+"/cdn/file.dem.bz2", filepath.Join(t.TempDir(), "f.bz2")); err != nil {
		t.Fatalf("Download 失败: %v", err)
	}

	mu.Lock()
	for _, ep := range []string{"GET /api/matches/10", "GET /api/replays", "POST /api/request/10"} {
		if seenKeys[ep] != secret {
			t.Errorf("%s 未携带 api_key: got %q", ep, seenKeys[ep])
		}
	}
	if seenKeys["GET /cdn/file.dem.bz2"] != "" {
		t.Errorf("Valve CDN 下载绝不应携带 OpenDota api_key: got %q", seenKeys["GET /cdn/file.dem.bz2"])
	}
	mu.Unlock()

	// HTTP 错误响应体不得泄漏 api_key。
	_, httpErr := c.Match(500)
	if httpErr == nil {
		t.Fatal("500 应返回错误")
	}
	if strings.Contains(httpErr.Error(), secret) {
		t.Fatalf("HTTP 错误字符串泄漏了 api_key: %s", httpErr.Error())
	}

	// 网络层错误（*url.Error）不得泄漏 api_key。
	dead := httptest.NewServer(http.NotFoundHandler())
	deadURL := dead.URL
	dead.Close()
	cDead := &Client{BaseURL: deadURL + "/api", HTTP: &http.Client{Timeout: time.Second}, APIKey: secret}
	_, netErr := cDead.Match(10)
	if netErr == nil {
		t.Fatal("不可达服务应返回网络错误")
	}
	if strings.Contains(netErr.Error(), secret) {
		t.Fatalf("网络错误字符串泄漏了 api_key: %s", netErr.Error())
	}
	if !strings.Contains(netErr.Error(), "api_key=REDACTED") {
		t.Fatalf("网络错误 URL 应脱敏为 api_key=REDACTED，实际: %s", netErr.Error())
	}
}

func TestAPIRetryOn429WithRetryAfterAnd5xx(t *testing.T) {
	var (
		mu       sync.Mutex
		attempts int
		slept    []time.Duration
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		attempts++
		n := attempts
		mu.Unlock()
		switch n {
		case 1:
			w.Header().Set("Retry-After", "2")
			http.Error(w, "rate limit 1", http.StatusTooManyRequests)
		case 2:
			// 超大 Retry-After 应封顶到 10s。
			w.Header().Set("Retry-After", "60")
			http.Error(w, "rate limit 2", http.StatusTooManyRequests)
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"match_id": 88, "cluster": 378, "replay_salt": 555})
		}
	}))
	defer srv.Close()

	c := &Client{
		BaseURL:         srv.URL + "/api",
		HTTP:            srv.Client(),
		APIRetryBackoff: []time.Duration{time.Second, 2 * time.Second},
		sleepFunc: func(ctx context.Context, d time.Duration) error {
			mu.Lock()
			slept = append(slept, d)
			mu.Unlock()
			return ctx.Err()
		},
	}

	mi, err := c.Match(88)
	if err != nil {
		t.Fatalf("429 重试后应成功，实际 %v", err)
	}
	if mi.ReplaySalt != 555 {
		t.Fatalf("解析结果不符: %+v", mi)
	}
	if attempts != 3 {
		t.Fatalf("应请求 3 次，实际 %d", attempts)
	}
	if len(slept) != 2 || slept[0] != 2*time.Second || slept[1] != 10*time.Second {
		t.Fatalf("Retry-After 等待序列 = %v，期望 [2s 10s]", slept)
	}

	// 429 重试耗尽应返回包装 ErrRateLimited 的错误。
	always429 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "too many requests", http.StatusTooManyRequests)
	}))
	defer always429.Close()

	c429 := &Client{
		BaseURL:         always429.URL + "/api",
		HTTP:            always429.Client(),
		APIRetryBackoff: []time.Duration{0, 0},
	}
	_, err = c429.Match(88)
	if !errors.Is(err, ErrRateLimited) {
		t.Fatalf("429 耗尽应返回 ErrRateLimited，实际 %v", err)
	}

	// 非 429 的 502 重试耗尽不得包装 ErrRateLimited。
	always502 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "bad gateway", http.StatusBadGateway)
	}))
	defer always502.Close()

	c502 := &Client{
		BaseURL:         always502.URL + "/api",
		HTTP:            always502.Client(),
		APIRetryBackoff: []time.Duration{0},
	}
	_, err = c502.Match(88)
	if err == nil {
		t.Fatal("502 应返回错误")
	}
	if errors.Is(err, ErrRateLimited) {
		t.Fatalf("502 错误不应匹配 ErrRateLimited: %v", err)
	}

	// ctx 取消应立即中断 Retry-After 等待。
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cCancel := &Client{
		BaseURL:         always429.URL + "/api",
		HTTP:            always429.Client(),
		APIRetryBackoff: []time.Duration{5 * time.Second},
	}
	if _, err := cCancel.getJSON(ctx, always429.URL+"/api/matches/88", "OpenDota"); !errors.Is(err, context.Canceled) {
		t.Fatalf("已取消 ctx 应立即返回 context.Canceled，实际 %v", err)
	}
}

func TestMatchReplaySQLiteCachePersistence(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "opendota_cache.db")
	fixedNow := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)

	var (
		mu    sync.Mutex
		calls int
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		mu.Unlock()
		if r.URL.Path == "/api/matches/42" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"match_id":    42,
				"cluster":     378,
				"replay_salt": 777,
				"duration":    1800,
			})
			return
		}
		http.Error(w, "server error", http.StatusInternalServerError)
	}))
	defer srv.Close()

	cache1, err := OpenCache(dbPath)
	if err != nil {
		t.Fatalf("OpenCache 失败: %v", err)
	}
	c1 := &Client{
		BaseURL: srv.URL + "/api",
		HTTP:    srv.Client(),
		nowFunc: func() time.Time { return fixedNow },
	}
	c1.SetCache(cache1)

	mi1, err := c1.MatchReplay(42)
	if err != nil || mi1.ReplaySalt != 777 {
		t.Fatalf("首次 MatchReplay 失败: mi=%+v err=%v", mi1, err)
	}
	// 错误结果绝不写入缓存。
	if _, err := c1.MatchReplay(999); err == nil {
		t.Fatal("500 比赛应返回错误")
	}
	if _, ok, err := cache1.Get(matchReplayCacheKey(999), fixedNow); err != nil || ok {
		t.Fatalf("错误结果不应写入持久化缓存: ok=%v err=%v", ok, err)
	}
	if err := cache1.Close(); err != nil {
		t.Fatal(err)
	}

	// 模拟进程重启：重新打开缓存，24h 内直接命中 SQLite，不再访问 OpenDota。
	cache2, err := OpenCache(dbPath)
	if err != nil {
		t.Fatalf("重启后 OpenCache 失败: %v", err)
	}
	defer cache2.Close()

	c2 := &Client{
		BaseURL: "http://127.0.0.1:1/api", // 不可达地址，确保完全走缓存
		HTTP:    &http.Client{Timeout: time.Second},
		nowFunc: func() time.Time { return fixedNow.Add(12 * time.Hour) },
	}
	c2.SetCache(cache2)

	mi2, err := c2.MatchReplay(42)
	if err != nil || mi2.ReplaySalt != 777 || mi2.Cluster != 378 {
		t.Fatalf("重启后应命中 SQLite 比赛缓存: mi=%+v err=%v", mi2, err)
	}
}

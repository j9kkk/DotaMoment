package replay

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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

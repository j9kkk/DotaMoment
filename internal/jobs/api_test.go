package jobs

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/j9kkk/dotamoment/internal/analyzer"
	"github.com/j9kkk/dotamoment/internal/replay"
	"github.com/j9kkk/dotamoment/web"
)

func newTestServer(t *testing.T) (*Server, *httptest.Server, *Store) {
	t.Helper()
	store := newTestStore(t)
	srv := NewServer(store, func() []byte { return []byte("<!doctype html><title>DotaMoment</title>") })
	// 测试默认不依赖宿主 /templates，按需在单测里指向夹具目录。
	srv.TemplatesDir = filepath.Join(t.TempDir(), "no-templates")

	// 让后台分析走一个必定失败的 OpenDota，避免测试访问外网。
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "not found", http.StatusNotFound)
	}))
	t.Cleanup(fake.Close)
	srv.OpenDota = &replay.Client{BaseURL: fake.URL + "/api", HTTP: fake.Client()}

	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return srv, ts, store
}

func doJSON(t *testing.T, ts *httptest.Server, method, path string, body any) (*http.Response, map[string]any) {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rdr = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, ts.URL+path, rdr)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("%s %s 失败: %v", method, path, err)
	}
	out := map[string]any{}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if len(raw) > 0 {
		json.Unmarshal(raw, &out)
	}
	return resp, out
}

func TestIndexServesSinglePage(t *testing.T) {
	_, ts, _ := newTestServer(t)
	resp, err := ts.Client().Get(ts.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET / = %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("Content-Type 不符: %s", ct)
	}
	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), "DotaMoment") {
		t.Fatal("单页内容未返回")
	}
}

func TestCreateJobValidation(t *testing.T) {
	_, ts, _ := newTestServer(t)

	resp, _ := doJSON(t, ts, http.MethodPost, "/api/jobs", map[string]any{"match_id": 0, "steam32_id": 5})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("缺少 match_id 应 400，实际 %d", resp.StatusCode)
	}

	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/jobs", strings.NewReader("{not json"))
	resp2, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusBadRequest {
		t.Fatalf("非法 JSON 应 400，实际 %d", resp2.StatusCode)
	}
}

func TestCreateJobRunsAnalysisAndFailsGracefully(t *testing.T) {
	_, ts, _ := newTestServer(t)
	resp, body := doJSON(t, ts, http.MethodPost, "/api/jobs", map[string]any{
		"match_id": 9117197032, "steam32_id": 170896543,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("创建任务应 200，实际 %d", resp.StatusCode)
	}
	id, _ := body["job_id"].(string)
	if id == "" || body["status"] != StatusAnalyzing {
		t.Fatalf("返回体不符: %v", body)
	}

	// 后台分析会因 OpenDota 404 失败，最终落到 failed 并带清晰 error。
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		_, job := doJSON(t, ts, http.MethodGet, "/api/jobs/"+id, nil)
		if job["status"] == StatusFailed {
			if msg, _ := job["error"].(string); !strings.Contains(msg, "拉取回放失败") {
				t.Fatalf("失败原因不清晰: %q", msg)
			}
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("任务没有在预期时间内失败")
}

func TestListAndGetJob(t *testing.T) {
	_, ts, store := newTestServer(t)
	if _, err := store.Create("known", 1, 2, ""); err != nil {
		t.Fatal(err)
	}
	resp, _ := doJSON(t, ts, http.MethodGet, "/api/jobs", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("列表应 200，实际 %d", resp.StatusCode)
	}

	resp2, job := doJSON(t, ts, http.MethodGet, "/api/jobs/known", nil)
	if resp2.StatusCode != http.StatusOK || job["job_id"] != "known" {
		t.Fatalf("读取任务不符: %d %v", resp2.StatusCode, job)
	}

	resp3, _ := doJSON(t, ts, http.MethodGet, "/api/jobs/missing", nil)
	if resp3.StatusCode != http.StatusNotFound {
		t.Fatalf("未知任务应 404，实际 %d", resp3.StatusCode)
	}
}

func seedReadyJob(t *testing.T, store *Store, id string) {
	t.Helper()
	if _, err := store.Create(id, 9117197032, 170896543, ""); err != nil {
		t.Fatal(err)
	}
	h := &analyzer.Highlights{
		MatchID: 9117197032, Steam32ID: 170896543, PlayerSlot: 0,
		HeroName: "npc_dota_hero_monkey_king", TickRate: 30,
		Clips: []analyzer.Clip{{ID: "clip-1", Type: analyzer.TypeTripleKill, Label: analyzer.LabelTripleKill,
			StartTick: 100, EndTick: 200, StartSec: 10, EndSec: 20, Score: 50}},
	}
	if err := store.SetReadyToRender(id, h, store.DemPath(9117197032)); err != nil {
		t.Fatal(err)
	}
}

func TestClaimReturns204WhenEmpty(t *testing.T) {
	_, ts, _ := newTestServer(t)
	resp, err := ts.Client().Post(ts.URL+"/api/worker/claim", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("无任务时应 204，实际 %d", resp.StatusCode)
	}
}

func TestWorkerFullFlow(t *testing.T) {
	_, ts, store := newTestServer(t)
	seedReadyJob(t, store, "jobx")

	resp, got := doJSON(t, ts, http.MethodPost, "/api/worker/claim", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("领取应 200，实际 %d", resp.StatusCode)
	}
	if got["job_id"] != "jobx" || got["match_id"].(float64) != 9117197032 {
		t.Fatalf("领取返回体不符: %v", got)
	}
	if got["replay_download_url"] != "/api/worker/jobs/jobx/replay" {
		t.Fatalf("replay_download_url 不符: %v", got["replay_download_url"])
	}
	hl, ok := got["highlights"].(map[string]any)
	if !ok || hl["hero_name"] != "npc_dota_hero_monkey_king" {
		t.Fatalf("领取时应带 highlights: %v", got["highlights"])
	}

	// 心跳更新进度
	resp2, hb := doJSON(t, ts, http.MethodPost, "/api/worker/jobs/jobx/heartbeat", map[string]any{
		"stage": "rendering", "progress": 55, "message": "encoding",
	})
	if resp2.StatusCode != http.StatusOK || hb["ok"] != true {
		t.Fatalf("心跳失败: %d %v", resp2.StatusCode, hb)
	}
	job, _ := store.Get("jobx")
	if job.Progress != 55 || job.Status != StatusRendering {
		t.Fatalf("心跳未落库: %+v", job)
	}

	// 上传成片
	video := bytes.Repeat([]byte{0x11, 0x22, 0x33, 0x44}, 256)
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	mw.WriteField("status", StatusDone)
	fw, err := mw.CreateFormFile("video", "clip.mp4")
	if err != nil {
		t.Fatal(err)
	}
	fw.Write(video)
	mw.Close()

	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/worker/jobs/jobx/result", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	r3, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(r3.Body)
	r3.Body.Close()
	if r3.StatusCode != http.StatusOK {
		t.Fatalf("上传成片应 200，实际 %d: %s", r3.StatusCode, raw)
	}
	if !strings.Contains(string(raw), `"video_url":"/api/jobs/jobx/video"`) {
		t.Fatalf("返回 video_url 不符: %s", raw)
	}

	job, _ = store.Get("jobx")
	if job.Status != StatusDone {
		t.Fatalf("任务应 done: %+v", job)
	}

	// 成片支持 Range（浏览器 <video> 拖动播放依赖）
	req, _ = http.NewRequest(http.MethodGet, ts.URL+"/api/jobs/jobx/video", nil)
	req.Header.Set("Range", "bytes=0-3")
	r4, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	part, _ := io.ReadAll(r4.Body)
	r4.Body.Close()
	if r4.StatusCode != http.StatusPartialContent {
		t.Fatalf("Range 请求应 206，实际 %d", r4.StatusCode)
	}
	if !bytes.Equal(part, video[:4]) {
		t.Fatalf("Range 返回内容不符: % x", part)
	}
}

func TestWorkerResultFailed(t *testing.T) {
	_, ts, store := newTestServer(t)
	seedReadyJob(t, store, "jobf")
	if _, err := store.ClaimNext(); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	mw.WriteField("status", StatusFailed)
	mw.WriteField("reason", "ffmpeg 退出码 1")
	mw.Close()

	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/worker/jobs/jobf/result", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("失败上报应 200，实际 %d", resp.StatusCode)
	}
	job, _ := store.Get("jobf")
	if job.Status != StatusFailed || job.Error != "ffmpeg 退出码 1" {
		t.Fatalf("失败原因未落库: %+v", job)
	}
}

func TestWorkerResultBadStatus(t *testing.T) {
	_, ts, store := newTestServer(t)
	seedReadyJob(t, store, "jobb")
	if _, err := store.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	// 未领取的任务现在直接在入口 409（不碰磁盘），非法 status 只能在 rendering 下判 400。

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	mw.WriteField("status", "whatever")
	mw.Close()
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/worker/jobs/jobb/result", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("非法 status 应 400，实际 %d", resp.StatusCode)
	}
	// 非法 status 不应改变任务状态。
	job, _ := store.Get("jobb")
	if job.Status != StatusRendering {
		t.Fatalf("非法 status 不应改状态: %+v", job)
	}
}

// 未领取（非 rendering）的任务上报结果必须 409，且不在磁盘上留任何文件。
func TestResultWhenNotRenderingIs409AndNoFile(t *testing.T) {
	_, ts, store := newTestServer(t)
	seedReadyJob(t, store, "jobnr")

	if code, raw := postResultBytes(t, ts, "jobnr", StatusDone, "", bytes.Repeat([]byte{0x31}, 1024)); code != http.StatusConflict {
		t.Fatalf("未领取任务上报成片应 409，实际 %d: %s", code, raw)
	}
	if _, err := os.Stat(store.VideoPath("jobnr")); !os.IsNotExist(err) {
		t.Fatalf("409 时不应写出成片: %v", err)
	}
	entries, _ := os.ReadDir(store.OutputDir())
	for _, e := range entries {
		t.Fatalf("409 时不应残留临时文件: %s", e.Name())
	}
	job, _ := store.Get("jobnr")
	if job.Status != StatusReadyToRender {
		t.Fatalf("任务状态被意外改动: %+v", job)
	}
}

func TestVideoBeforeDoneIs404(t *testing.T) {
	_, ts, store := newTestServer(t)
	if _, err := store.Create("pending", 1, 2, ""); err != nil {
		t.Fatal(err)
	}
	resp, _ := doJSON(t, ts, http.MethodGet, "/api/jobs/pending/video", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("未完成任务的成片应 404，实际 %d", resp.StatusCode)
	}
}

// 心跳打到不存在的 job_id 必须是 404，而不是被静默当成成功。
func TestHeartbeatUnknownJobIs404(t *testing.T) {
	_, ts, _ := newTestServer(t)
	resp, _ := doJSON(t, ts, http.MethodPost, "/api/worker/jobs/nope/heartbeat", map[string]any{
		"stage": "rendering", "progress": 10,
	})
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("未知任务心跳应 404，实际 %d", resp.StatusCode)
	}
}

// 迟到的心跳不能把已完成的终态改回 rendering。
func TestHeartbeatAfterDoneIs409(t *testing.T) {
	_, ts, store := newTestServer(t)
	seedReadyJob(t, store, "jobd")
	if _, err := store.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	postResult(t, ts, "jobd", StatusDone, "", 1024)

	resp, body := doJSON(t, ts, http.MethodPost, "/api/worker/jobs/jobd/heartbeat", map[string]any{
		"stage": "rendering", "progress": 40,
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("已完成任务的心跳应 409，实际 %d: %v", resp.StatusCode, body)
	}
	job, err := store.Get("jobd")
	if err != nil {
		t.Fatal(err)
	}
	if job.Status != StatusDone || job.Progress != 100 {
		t.Fatalf("终态被心跳覆盖: %+v", job)
	}
}

// 重复上报结果（任务已 done）必须被拒绝，避免覆盖已经落定的成片。
func TestResultAfterDoneIs409(t *testing.T) {
	_, ts, store := newTestServer(t)
	seedReadyJob(t, store, "jobr")
	if _, err := store.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	postResult(t, ts, "jobr", StatusDone, "", 512)

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	mw.WriteField("status", StatusFailed)
	mw.WriteField("reason", "迟到的失败上报")
	mw.Close()
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/worker/jobs/jobr/result", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("已完成任务的结果上报应 409，实际 %d", resp.StatusCode)
	}
	job, _ := store.Get("jobr")
	if job.Status != StatusDone {
		t.Fatalf("终态被迟到上报覆盖: %+v", job)
	}
}

// zeroReader 生成 size 字节的填充数据，避免在测试里真的分配 33 MiB 缓冲区。
type zeroReader struct{ n int64 }

func (z *zeroReader) Read(p []byte) (int, error) {
	if z.n <= 0 {
		return 0, io.EOF
	}
	if int64(len(p)) > z.n {
		p = p[:z.n]
	}
	for i := range p {
		p[i] = 0x5a
	}
	z.n -= int64(len(p))
	return len(p), nil
}

// 大于 32 MiB 的成片必须能上传：FROM scratch 镜像没有 /tmp，
// 服务端必须用 MultipartReader 流式落盘，而不是 ParseMultipartForm。
func TestWorkerResultLargeUploadStreams(t *testing.T) {
	_, ts, store := newTestServer(t)
	seedReadyJob(t, store, "jobb")
	if _, err := store.ClaimNext(); err != nil {
		t.Fatal(err)
	}

	const size = 33 << 20
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	go func() {
		defer pw.Close()
		if err := mw.WriteField("status", StatusDone); err != nil {
			return
		}
		fw, err := mw.CreateFormFile("video", "big.mp4")
		if err != nil {
			return
		}
		if _, err := io.CopyN(fw, &zeroReader{n: size}, size); err != nil {
			return
		}
		_ = mw.Close()
	}()

	req, err := http.NewRequest(http.MethodPost, ts.URL+"/api/worker/jobs/jobb/result", pr)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("33 MiB 成片上传应 200，实际 %d: %s", resp.StatusCode, raw)
	}

	st, err := os.Stat(store.VideoPath("jobb"))
	if err != nil {
		t.Fatalf("成片未落盘: %v", err)
	}
	if st.Size() != size {
		t.Fatalf("成片大小 %d，期望 %d", st.Size(), size)
	}
	entries, err := os.ReadDir(store.OutputDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".part") {
			t.Fatalf("上传完成后不应残留临时文件: %s", e.Name())
		}
	}
	job, _ := store.Get("jobb")
	if job.Status != StatusDone {
		t.Fatalf("任务应 done: %+v", job)
	}
}

// sendResult 上报一份原始成片字节，返回状态码与响应体（不调用 t.Fatal，可在 goroutine 中使用）。
func sendResult(ts *httptest.Server, id, status, reason string, video []byte) (int, string, error) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	mw.WriteField("status", status)
	if reason != "" {
		mw.WriteField("reason", reason)
	}
	if video != nil {
		fw, err := mw.CreateFormFile("video", "clip.mp4")
		if err != nil {
			return 0, "", err
		}
		fw.Write(video)
	}
	mw.Close()

	req, err := http.NewRequest(http.MethodPost, ts.URL+"/api/worker/jobs/"+id+"/result", &buf)
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := ts.Client().Do(req)
	if err != nil {
		return 0, "", err
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp.StatusCode, string(raw), nil
}

// postResultBytes 是 sendResult 的测试友好包装：出错直接 fail。
func postResultBytes(t *testing.T, ts *httptest.Server, id, status, reason string, video []byte) (int, string) {
	t.Helper()
	code, raw, err := sendResult(ts, id, status, reason, video)
	if err != nil {
		t.Fatalf("上报结果失败: %v", err)
	}
	return code, raw
}

// 已 done 的任务再次收到 status=done（网络抖动重试）必须 409，
// 且已发布的成片既不能被覆盖，也不能被删除。
func TestResultDuplicateDoneKeepsVideo(t *testing.T) {
	_, ts, store := newTestServer(t)
	seedReadyJob(t, store, "jobdup")
	if _, err := store.ClaimNext(); err != nil {
		t.Fatal(err)
	}

	first := bytes.Repeat([]byte{0xA1, 0xB2, 0xC3, 0xD4}, 4096)
	if code, raw := postResultBytes(t, ts, "jobdup", StatusDone, "", first); code != http.StatusOK {
		t.Fatalf("首次成片上报应 200，实际 %d: %s", code, raw)
	}
	dest := store.VideoPath("jobdup")
	saved, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("成片未落盘: %v", err)
	}
	if !bytes.Equal(saved, first) {
		t.Fatalf("成片内容与上传不一致: %d vs %d 字节", len(saved), len(first))
	}

	// 重试上报不同内容：若被覆盖，说明状态守卫没生效。
	second := bytes.Repeat([]byte{0x55}, len(first))
	if code, raw := postResultBytes(t, ts, "jobdup", StatusDone, "", second); code != http.StatusConflict {
		t.Fatalf("重复 done 上报应 409，实际 %d: %s", code, raw)
	}

	job, err := store.Get("jobdup")
	if err != nil {
		t.Fatal(err)
	}
	if job.Status != StatusDone {
		t.Fatalf("重复上报把终态改坏了: %+v", job)
	}
	after, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("重复上报后成片被删掉了: %v", err)
	}
	if !bytes.Equal(after, first) {
		t.Fatalf("重复上报覆盖了已发布成片（%d → %d 字节）", len(first), len(after))
	}

	// 下载接口必须仍然可用，且字节一致。
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/jobs/jobdup/video", nil)
	req.Header.Set("Range", "bytes=0-15")
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent {
		t.Fatalf("/video 应 206，实际 %d", resp.StatusCode)
	}
	if !bytes.Equal(got, first[:16]) {
		t.Fatalf("/video 内容与已发布成片不一致: %x", got)
	}

	// 不应残留本次上报的临时文件。
	entries, err := os.ReadDir(store.OutputDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".part") {
			t.Fatalf("残留临时文件: %s", e.Name())
		}
	}
}

// 并发重复上报（worker 重试风暴）只能有一个成功，成片必须完好。
func TestResultConcurrentDoneKeepsSingleVideo(t *testing.T) {
	_, ts, store := newTestServer(t)
	seedReadyJob(t, store, "jobcc")
	if _, err := store.ClaimNext(); err != nil {
		t.Fatal(err)
	}

	const n = 8
	body := bytes.Repeat([]byte{0x7e}, 64<<10)
	codes := make(chan int, n)
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		go func() {
			<-start
			code, _, err := sendResult(ts, "jobcc", StatusDone, "", body)
			if err != nil {
				codes <- 0
				return
			}
			codes <- code
		}()
	}
	close(start)
	var ok, conflict int
	for i := 0; i < n; i++ {
		switch c := <-codes; c {
		case http.StatusOK:
			ok++
		case http.StatusConflict:
			conflict++
		default:
			t.Fatalf("并发上报出现意外状态码 %d", c)
		}
	}
	if ok != 1 {
		t.Fatalf("并发 done 上报应只有 1 个成功，实际 %d 成功 / %d 409", ok, conflict)
	}

	job, err := store.Get("jobcc")
	if err != nil {
		t.Fatal(err)
	}
	if job.Status != StatusDone {
		t.Fatalf("并发上报后任务应 done: %+v", job)
	}
	saved, err := os.ReadFile(store.VideoPath("jobcc"))
	if err != nil {
		t.Fatalf("并发上报后成片丢失: %v", err)
	}
	if !bytes.Equal(saved, body) {
		t.Fatalf("并发上报损坏了成片: %d vs %d 字节", len(saved), len(body))
	}
	entries, _ := os.ReadDir(store.OutputDir())
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".part") {
			t.Fatalf("残留临时文件: %s", e.Name())
		}
	}
}

// postResult 走真实 multipart 上报一份 size 字节的成片。
func postResult(t *testing.T, ts *httptest.Server, id, status, reason string, size int) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	mw.WriteField("status", status)
	if reason != "" {
		mw.WriteField("reason", reason)
	}
	if status == StatusDone {
		fw, err := mw.CreateFormFile("video", "clip.mp4")
		if err != nil {
			t.Fatal(err)
		}
		fw.Write(bytes.Repeat([]byte{0x11, 0x22, 0x33, 0x44}, size/4))
	}
	mw.Close()

	req, err := http.NewRequest(http.MethodPost, ts.URL+"/api/worker/jobs/"+id+"/result", &buf)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("上报结果应 200，实际 %d: %s", resp.StatusCode, raw)
	}
}

// postForm 发送 application/x-www-form-urlencoded 结果上报（无视频附件）。
func postForm(t *testing.T, ts *httptest.Server, id string, vals url.Values) (int, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, ts.URL+"/api/worker/jobs/"+id+"/result", strings.NewReader(vals.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp.StatusCode, string(raw)
}

// urlencoded 失败上报：无 video 附件也能把任务落定 failed，不再被 400 卡死。
func TestWorkerResultFailedFormURLEncoded(t *testing.T) {
	_, ts, store := newTestServer(t)
	seedReadyJob(t, store, "jobuf")
	if _, err := store.ClaimNext(); err != nil {
		t.Fatal(err)
	}

	code, raw := postForm(t, ts, "jobuf", url.Values{"status": {StatusFailed}, "reason": {"ffmpeg 退出码 1"}})
	if code != http.StatusOK {
		t.Fatalf("urlencoded 失败上报应 200，实际 %d: %s", code, raw)
	}
	job, _ := store.Get("jobuf")
	if job.Status != StatusFailed || job.Error != "ffmpeg 退出码 1" {
		t.Fatalf("失败原因未落库: %+v", job)
	}
}

// urlencoded 失败上报缺 reason 时用默认原因落定 failed，任务不被卡住。
func TestWorkerResultFailedFormURLEncodedDefaultReason(t *testing.T) {
	_, ts, store := newTestServer(t)
	seedReadyJob(t, store, "jobuf2")
	if _, err := store.ClaimNext(); err != nil {
		t.Fatal(err)
	}

	code, raw := postForm(t, ts, "jobuf2", url.Values{"status": {StatusFailed}})
	if code != http.StatusOK {
		t.Fatalf("urlencoded 失败上报应 200，实际 %d: %s", code, raw)
	}
	job, _ := store.Get("jobuf2")
	if job.Status != StatusFailed || job.Error == "" {
		t.Fatalf("失败任务应带默认原因: %+v", job)
	}
}

// status=done 仍强制 multipart + video：urlencoded 与非表单 Content-Type 都返回 400 且不改状态。
func TestWorkerResultDoneRequiresMultipartWithVideo(t *testing.T) {
	_, ts, store := newTestServer(t)
	seedReadyJob(t, store, "jobdm")
	if _, err := store.ClaimNext(); err != nil {
		t.Fatal(err)
	}

	code, raw := postForm(t, ts, "jobdm", url.Values{"status": {StatusDone}})
	if code != http.StatusBadRequest {
		t.Fatalf("urlencoded done 上报应 400，实际 %d: %s", code, raw)
	}

	req, err := http.NewRequest(http.MethodPost, ts.URL+"/api/worker/jobs/jobdm/result", strings.NewReader("x"))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "text/plain")
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("非表单 Content-Type 应 400，实际 %d", resp.StatusCode)
	}

	// multipart 但缺少 video 也必须 400。
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	mw.WriteField("status", StatusDone)
	mw.Close()
	req2, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/worker/jobs/jobdm/result", &buf)
	req2.Header.Set("Content-Type", mw.FormDataContentType())
	resp2, err := ts.Client().Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusBadRequest {
		t.Fatalf("done 缺少 video 应 400，实际 %d", resp2.StatusCode)
	}

	job, _ := store.Get("jobdm")
	if job.Status != StatusRendering {
		t.Fatalf("被拒的 done 上报不应改变状态: %+v", job)
	}
	if _, err := os.Stat(store.VideoPath("jobdm")); !os.IsNotExist(err) {
		t.Fatalf("被拒的 done 上报不应产出成片: %v", err)
	}
}

// waitTerminal 等待后台分析任务落定（done/failed），避免测试结束时 goroutine 还在写库。
func waitTerminal(t *testing.T, store *Store, id string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		job, err := store.Get(id)
		if err == nil && (job.Status == StatusDone || job.Status == StatusFailed) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("任务 %s 未在预期时间内落定", id)
}

// blockAnalysis 让后台分析卡在拉取回放阶段，直到测试结束才放行，
// 避免去重/并发测试中途任务因假 OpenDota 404 提前变成 failed。
func blockAnalysis(t *testing.T, srv *Server) {
	t.Helper()
	release := make(chan struct{})
	hang := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(func() {
		close(release)
		hang.Close()
	})
	srv.OpenDota = &replay.Client{BaseURL: hang.URL + "/api", HTTP: hang.Client()}
}

// 任务幂等去重：默认 force=false 命中同 (match_id, steam32_id) 非 failed 任务返回 reused:true；force=true 强制新建。
func TestCreateJobDedupeAndForce(t *testing.T) {
	srv, ts, store := newTestServer(t)
	blockAnalysis(t, srv)
	const matchID, steam32 = int64(9117197032), int64(170896543)

	if _, err := store.Create("exist", matchID, steam32, ""); err != nil {
		t.Fatal(err)
	}

	// 默认 force=false：命中已有非 failed 任务，200 + reused:true，不重复建库。
	resp, body := doJSON(t, ts, http.MethodPost, "/api/jobs", map[string]any{
		"match_id": matchID, "steam32_id": steam32,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("复用命中应 200，实际 %d", resp.StatusCode)
	}
	if body["reused"] != true || body["job_id"] != "exist" || body["status"] != StatusAnalyzing {
		t.Fatalf("复用返回体不符: %v", body)
	}
	if list, _ := store.List(10); len(list) != 1 {
		t.Fatalf("复用不应新建任务，实际 %d 条", len(list))
	}

	// force=true：跳过去重强制新建。
	resp2, body2 := doJSON(t, ts, http.MethodPost, "/api/jobs", map[string]any{
		"match_id": matchID, "steam32_id": steam32, "force": true,
	})
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("force 创建应 200，实际 %d", resp2.StatusCode)
	}
	if body2["reused"] != nil {
		t.Fatalf("force 创建不应标记 reused: %v", body2)
	}
	newID, _ := body2["job_id"].(string)
	if newID == "" || newID == "exist" {
		t.Fatalf("force 应生成新任务 ID: %v", body2)
	}
	if list, _ := store.List(10); len(list) != 2 {
		t.Fatalf("force 后应有 2 条任务，实际 %d", len(list))
	}

	// 新建任务标记为 failed 后，再提交（force=false）应回落到仍存活的 exist 任务。
	if err := store.SetError(newID, "boom"); err != nil {
		t.Fatal(err)
	}
	resp3, body3 := doJSON(t, ts, http.MethodPost, "/api/jobs", map[string]any{
		"match_id": matchID, "steam32_id": steam32,
	})
	if resp3.StatusCode != http.StatusOK || body3["reused"] != true || body3["job_id"] != "exist" {
		t.Fatalf("failed 任务不应参与复用，应命中 exist: %d %v", resp3.StatusCode, body3)
	}

	// exist 也失败后不再复用：重新建库。
	if err := store.SetError("exist", "boom"); err != nil {
		t.Fatal(err)
	}
	resp4, body4 := doJSON(t, ts, http.MethodPost, "/api/jobs", map[string]any{
		"match_id": matchID, "steam32_id": steam32,
	})
	if resp4.StatusCode != http.StatusOK {
		t.Fatalf("应 200，实际 %d", resp4.StatusCode)
	}
	if body4["reused"] != nil {
		t.Fatalf("全部 failed 时不应复用: %v", body4)
	}
	id4, _ := body4["job_id"].(string)
	if id4 == "" || id4 == "exist" || id4 == newID {
		t.Fatalf("应生成新任务 ID: %v", body4)
	}
}

// 并发提交同一 (match_id, steam32_id) 只能建出一条任务，其余全部命中复用。
func TestCreateJobConcurrentDedupe(t *testing.T) {
	srv, ts, store := newTestServer(t)
	blockAnalysis(t, srv)

	const n = 8
	type result struct {
		id     string
		reused bool
		err    error
	}
	results := make(chan result, n)
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		go func() {
			<-start
			payload := []byte(`{"match_id":424242,"steam32_id":777}`)
			req, err := http.NewRequest(http.MethodPost, ts.URL+"/api/jobs", bytes.NewReader(payload))
			if err != nil {
				results <- result{err: err}
				return
			}
			req.Header.Set("Content-Type", "application/json")
			resp, err := ts.Client().Do(req)
			if err != nil {
				results <- result{err: err}
				return
			}
			var body map[string]any
			_ = json.NewDecoder(resp.Body).Decode(&body)
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				results <- result{err: fmt.Errorf("HTTP %d: %v", resp.StatusCode, body)}
				return
			}
			id, _ := body["job_id"].(string)
			results <- result{id: id, reused: body["reused"] == true}
		}()
	}
	close(start)

	var firstID string
	var reused int
	for i := 0; i < n; i++ {
		r := <-results
		if r.err != nil {
			t.Fatalf("并发提交失败: %v", r.err)
		}
		if firstID == "" {
			firstID = r.id
		} else if r.id != firstID {
			t.Fatalf("并发提交建出了多个任务: %s vs %s", firstID, r.id)
		}
		if r.reused {
			reused++
		}
	}
	if reused != n-1 {
		t.Fatalf("应恰好 1 个新建 + %d 个复用，实际复用 %d", n-1, reused)
	}
	if list, _ := store.List(10); len(list) != 1 {
		t.Fatalf("并发提交后应只有 1 条任务，实际 %d", len(list))
	}
}

// DELETE /api/jobs/{id}：404 / 409(analyzing|rendering) / 200 并清理成片。
func TestDeleteJobAPI(t *testing.T) {
	_, ts, store := newTestServer(t)

	resp, _ := doJSON(t, ts, http.MethodDelete, "/api/jobs/ghost", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("删除不存在任务应 404，实际 %d", resp.StatusCode)
	}

	if _, err := store.Create("an", 1, 2, ""); err != nil {
		t.Fatal(err)
	}
	resp, _ = doJSON(t, ts, http.MethodDelete, "/api/jobs/an", nil)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("analyzing 任务删除应 409，实际 %d", resp.StatusCode)
	}
	if _, err := store.Get("an"); err != nil {
		t.Fatalf("409 后任务不应被删除: %v", err)
	}

	seedReadyJob(t, store, "rd")
	if _, err := store.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	resp, _ = doJSON(t, ts, http.MethodDelete, "/api/jobs/rd", nil)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("rendering 任务删除应 409，实际 %d", resp.StatusCode)
	}

	seedReadyJob(t, store, "rdy")
	resp, _ = doJSON(t, ts, http.MethodDelete, "/api/jobs/rdy", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("ready_to_render 任务删除应 200，实际 %d", resp.StatusCode)
	}
	if _, err := store.Get("rdy"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("删除后记录应消失，实际 %v", err)
	}

	// done 任务：删除记录并清理成片文件。
	seedReadyJob(t, store, "dn")
	if _, err := store.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	postResult(t, ts, "dn", StatusDone, "", 512)
	video := store.VideoPath("dn")
	if _, err := os.Stat(video); err != nil {
		t.Fatalf("成片未生成: %v", err)
	}
	resp, body := doJSON(t, ts, http.MethodDelete, "/api/jobs/dn", nil)
	if resp.StatusCode != http.StatusOK || body["ok"] != true {
		t.Fatalf("done 任务删除应 200: %d %v", resp.StatusCode, body)
	}
	if _, err := store.Get("dn"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("删除后记录应消失，实际 %v", err)
	}
	if _, err := os.Stat(video); !os.IsNotExist(err) {
		t.Fatalf("删除后成片文件应被清理: %v", err)
	}
	resp, _ = doJSON(t, ts, http.MethodGet, "/api/jobs/dn", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("删除后 GET 应 404，实际 %d", resp.StatusCode)
	}
}

// 单页包含强制重录复选框与删除按钮（UI 契约回归，用真实内嵌单页校验）。
func TestIndexHasForceAndDeleteControls(t *testing.T) {
	store := newTestStore(t)
	srv := NewServer(store, web.IndexHTML)
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	resp, err := ts.Client().Get(ts.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	html := string(body)
	for _, want := range []string{`id="force"`, "强制重录", "删除", "DELETE", "reused"} {
		if !strings.Contains(html, want) {
			t.Fatalf("单页缺少 %q", want)
		}
	}
}

// 轮询瞬时错误不得污染持久化用户提示：loadError 与 notice 分离，
// refresh() 成功分支清空 loadError，复用/删除提示仍保留。
func TestIndexPollErrorDoesNotPolluteNotice(t *testing.T) {
	store := newTestStore(t)
	srv := NewServer(store, web.IndexHTML)
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	resp, err := ts.Client().Get(ts.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	html := string(body)

	for _, want := range []string{
		"let notice = '';",
		"let loadError = '';",
		"const msg = loadError || notice;",
		"loadError = '';",
		"loadError = '读取任务列表失败：' + e.message;",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("单页缺少轮询错误分离标记 %q", want)
		}
	}
	if strings.Contains(html, "showNotice('读取任务列表失败") {
		t.Fatal("读取失败提示不得写入持久化 notice")
	}
}

func TestSharePageServesHTML(t *testing.T) {
	_, ts, _ := newTestServer(t)
	resp, err := ts.Client().Get(ts.URL + "/share/abc123")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /share/abc123 应 200，实际 %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("分享页 Content-Type 不符: %s", ct)
	}
	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), "DotaMoment") {
		t.Fatal("分享页应返回前端单页 HTML")
	}
}

func TestRecentMatchesAPI(t *testing.T) {
	srv, ts, _ := newTestServer(t)

	// 非法 steam32_id 一律 400。
	for _, bad := range []string{"abc", "0", "-1", "76561198131162271"} {
		resp, _ := doJSON(t, ts, http.MethodGet, "/api/players/"+bad+"/recent-matches", nil)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("非法 steam32_id=%q 应返回 400，实际 %d", bad, resp.StatusCode)
		}
	}

	// OpenDota 异常返回 502 及清晰中文错误。
	resp502, errBody := doJSON(t, ts, http.MethodGet, "/api/players/170896543/recent-matches", nil)
	if resp502.StatusCode != http.StatusBadGateway {
		t.Fatalf("OpenDota 异常应返回 502，实际 %d: %v", resp502.StatusCode, errBody)
	}
	if msg, _ := errBody["error"].(string); !strings.Contains(msg, "OpenDota") {
		t.Fatalf("502 错误信息不清晰: %q", msg)
	}

	// 正常返回近期战绩 JSON 数组（包含快速模式 game_mode=23，且支持空结果档案诊断与刷新同步）。
	nowSec := time.Now().Add(-2 * 24 * time.Hour).Unix()
	od := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/players/170896543/matches":
			if r.URL.Query().Get("significant") != "0" {
				http.Error(w, "missing significant=0", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"match_id":    9117197032,
					"player_slot": 0,
					"radiant_win": true,
					"hero_id":     114,
					"kills":       16,
					"deaths":      3,
					"assists":     9,
					"duration":    2310,
					"start_time":  nowSec,
					"game_mode":   23,
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/players/172287252/matches":
			_, _ = w.Write([]byte("[]"))
		case r.Method == http.MethodGet && r.URL.Path == "/api/players/172287252":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"profile": map[string]any{
					"account_id":     172287252,
					"personaname":    "祈求者",
					"fh_unavailable": true,
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/players/172287252/refresh":
			_, _ = w.Write([]byte("{}"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(od.Close)
	srv.OpenDota = &replay.Client{BaseURL: od.URL + "/api", HTTP: od.Client()}

	resp, err := ts.Client().Get(ts.URL + "/api/players/170896543/recent-matches")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("正常查询应 200，实际 %d", resp.StatusCode)
	}
	var list []replay.RecentMatch
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if len(list) != 1 || list[0].MatchID != 9117197032 || list[0].HeroCN != "齐天大圣" || !list[0].Win || list[0].GameMode != 23 || list[0].ReplayExpired {
		t.Fatalf("近期战绩返回不符: %+v", list)
	}

	// 空战绩时应附带玩家档案诊断响应头，并支持 POST /refresh。
	emptyResp, err := ts.Client().Get(ts.URL + "/api/players/172287252/recent-matches")
	if err != nil {
		t.Fatal(err)
	}
	defer emptyResp.Body.Close()
	if emptyResp.Header.Get("X-Player-History-Unavailable") != "true" {
		t.Fatalf("应返回 X-Player-History-Unavailable=true，实际 %q", emptyResp.Header.Get("X-Player-History-Unavailable"))
	}
	if emptyResp.Header.Get("X-Player-Name") == "" {
		t.Fatal("应返回 X-Player-Name 响应头")
	}
	refResp, refBody := doJSON(t, ts, http.MethodPost, "/api/players/172287252/refresh", nil)
	if refResp.StatusCode != http.StatusOK || refBody["ok"] != true {
		t.Fatalf("refresh 应返回 200 ok=true，实际 %d: %v", refResp.StatusCode, refBody)
	}
}

func TestCreateJobRenderOptionsAndValidation(t *testing.T) {
	srv, ts, store := newTestServer(t)
	blockAnalysis(t, srv)

	// 校验非法参数全部 400。
	badPayloads := []map[string]any{
		{"match_id": 1, "steam32_id": 2, "quality": "4k"},
		{"match_id": 1, "steam32_id": 2, "bgm": "../etc/passwd"},
		{"match_id": 1, "steam32_id": 2, "custom_tag": strings.Repeat("播", 33)},
		{"match_id": 1, "steam32_id": 2, "custom_clips": []map[string]any{{"start_sec": -1, "end_sec": 10}}},
		{"match_id": 1, "steam32_id": 2, "custom_clips": []map[string]any{{"start_sec": 20, "end_sec": 20}}},
		{"match_id": 1, "steam32_id": 2, "custom_clips": []map[string]any{{"start_sec": 10, "end_sec": 131}}},
		{"match_id": 1, "steam32_id": 2, "custom_clips": []map[string]any{
			{"start_sec": 1, "end_sec": 10}, {"start_sec": 20, "end_sec": 30},
			{"start_sec": 40, "end_sec": 50}, {"start_sec": 60, "end_sec": 70},
			{"start_sec": 80, "end_sec": 90}, {"start_sec": 100, "end_sec": 110},
			{"start_sec": 120, "end_sec": 130},
		}},
	}
	for i, payload := range badPayloads {
		resp, _ := doJSON(t, ts, http.MethodPost, "/api/jobs", payload)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("非法请求 %d 应 400，实际 %d", i, resp.StatusCode)
		}
	}

	// 恰好 32 个中文 rune 应通过，且首尾空白被裁剪。
	tag32 := strings.Repeat("播", 32)
	resp, body := doJSON(t, ts, http.MethodPost, "/api/jobs", map[string]any{
		"match_id":   1234,
		"steam32_id": 5678,
		"quality":    "high",
		"bgm":        "epic",
		"watermark":  true,
		"custom_tag": "  " + tag32 + "  ",
		"custom_clips": []map[string]any{
			{"start_sec": 100, "end_sec": 125, "label": " 极限反杀 "},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("合法扩展参数应 200，实际 %d: %v", resp.StatusCode, body)
	}
	id, _ := body["job_id"].(string)
	job, err := store.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	if job.RenderOptions.Quality != QualityHigh || job.RenderOptions.BGM != "epic" ||
		job.RenderOptions.Watermark == nil || !*job.RenderOptions.Watermark ||
		job.RenderOptions.CustomTag != tag32 || len(job.RenderOptions.CustomClips) != 1 ||
		job.RenderOptions.CustomClips[0].Label != "极限反杀" {
		t.Fatalf("扩展参数落库不符: %+v", job.RenderOptions)
	}

	// 同 match/steam/template 但不同画质不应误命中旧任务复用。
	resp2, body2 := doJSON(t, ts, http.MethodPost, "/api/jobs", map[string]any{
		"match_id":   1234,
		"steam32_id": 5678,
		"quality":    "social",
		"bgm":        "epic",
		"watermark":  true,
		"custom_tag": tag32,
		"custom_clips": []map[string]any{
			{"start_sec": 100, "end_sec": 125, "label": "极限反杀"},
		},
	})
	if resp2.StatusCode != http.StatusOK || body2["reused"] == true || body2["job_id"] == id {
		t.Fatalf("不同 render_options 不应误命中旧任务: %d %v", resp2.StatusCode, body2)
	}
}

func TestCreateJobCustomClipsSucceedsWithoutAutoHighlights(t *testing.T) {
	srv, ts, store := newTestServer(t)

	// 预置一个合法 PBDEMS2 缓存回放，使 FetchReplay 直接命中缓存不走网络。
	const matchID, steam32 = int64(55555), int64(66666)
	demPath := store.DemPath(matchID)
	demData := append([]byte(replay.DemMagic), bytes.Repeat([]byte{0x42}, 512)...)
	if err := os.WriteFile(demPath, demData, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(demPath+".url", []byte("http://replay.test/55555.dem.bz2"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 注入 parseFile：捕获 Options.CustomClips 透传，并按真实 gameStartTick=24000 调用 analyzer.BuildCustomClips。
	const gameStartTick = uint32(24000)
	optsCh := make(chan analyzer.Options, 1)
	srv.parseFile = func(path string, opts analyzer.Options) (*analyzer.Highlights, error) {
		optsCh <- opts
		return &analyzer.Highlights{
			MatchID:    opts.MatchID,
			Steam32ID:  opts.Steam32ID,
			PlayerSlot: 2,
			HeroName:   "npc_dota_hero_pudge",
			TickRate:   30,
			ReplayURL:  opts.ReplayURL,
			Clips:      analyzer.BuildCustomClips(opts.CustomClips, 30, gameStartTick),
		}, nil
	}

	resp, body := doJSON(t, ts, http.MethodPost, "/api/jobs", map[string]any{
		"match_id":   matchID,
		"steam32_id": steam32,
		"custom_clips": []map[string]any{
			{"start_sec": 1200, "end_sec": 1225, "label": "高地盲钩"},
			{"start_sec": 600, "end_sec": 620, "label": ""},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("创建自定义片段任务失败: %d %v", resp.StatusCode, body)
	}
	id, _ := body["job_id"].(string)

	var gotOpts analyzer.Options
	select {
	case gotOpts = <-optsCh:
	case <-time.After(10 * time.Second):
		t.Fatal("未观察到 parseFile 调用")
	}
	if len(gotOpts.CustomClips) != 2 ||
		gotOpts.CustomClips[0] != (analyzer.CustomClipInput{StartSec: 1200, EndSec: 1225, Label: "高地盲钩"}) ||
		gotOpts.CustomClips[1] != (analyzer.CustomClipInput{StartSec: 600, EndSec: 620, Label: ""}) {
		t.Fatalf("Options.CustomClips 透传不符: %+v", gotOpts.CustomClips)
	}

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		job, err := store.Get(id)
		if err == nil && job.Status != StatusAnalyzing {
			if job.Status != StatusReadyToRender {
				t.Fatalf("自定义片段任务不应失败，实际 status=%s err=%s", job.Status, job.Error)
			}
			if job.Highlights == nil || len(job.Highlights.Clips) != 2 {
				t.Fatalf("应生成 2 段自定义高光: %+v", job.Highlights)
			}
			// 应按真实 gameStartTick=24000 精确映射 tick，并按 StartTick 升序排列重新编号。
			c0, c1 := job.Highlights.Clips[0], job.Highlights.Clips[1]
			if c0.ID != "clip-1" || c0.StartSec != 600 || c0.EndSec != 620 ||
				c0.StartTick != 42000 || c0.EndTick != 42600 ||
				c0.Label != analyzer.LabelCustom || c0.Type != analyzer.TypeCustom {
				t.Fatalf("第 1 段自定义 clip 不符: %+v", c0)
			}
			if c1.ID != "clip-2" || c1.StartSec != 1200 || c1.EndSec != 1225 ||
				c1.StartTick != 60000 || c1.EndTick != 60750 ||
				c1.Label != "高地盲钩" || c1.Type != analyzer.TypeCustom {
				t.Fatalf("第 2 段自定义 clip 不符: %+v", c1)
			}
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("自定义片段任务未在预期时间内完成分析")
}

func TestToAnalyzerCustomClipsMapping(t *testing.T) {
	if got := toAnalyzerCustomClips(nil); got != nil {
		t.Fatalf("空输入应返回 nil，实际 %+v", got)
	}
	got := toAnalyzerCustomClips([]CustomClipReq{
		{StartSec: 500, EndSec: 520, Label: "反杀"},
		{StartSec: 900, EndSec: 930, Label: ""},
	})
	if len(got) != 2 ||
		got[0] != (analyzer.CustomClipInput{StartSec: 500, EndSec: 520, Label: "反杀"}) ||
		got[1] != (analyzer.CustomClipInput{StartSec: 900, EndSec: 930, Label: ""}) {
		t.Fatalf("自定义片段映射不符: %+v", got)
	}
	// 确认与 analyzer.BuildCustomClips 衔接时精确按 gameStartTick=24000 换算 tick。
	clips := analyzer.BuildCustomClips(got, 30, 24000)
	if len(clips) != 2 || clips[0].StartTick != 39000 || clips[0].EndTick != 39600 || clips[1].Label != analyzer.LabelCustom {
		t.Fatalf("BuildCustomClips 映射结果不符: %+v", clips)
	}
}

func TestClaimPriorityAndRenderOptionsPassthrough(t *testing.T) {
	_, ts, store := newTestServer(t)
	wm := false

	if _, err := store.CreateWithOptions("low_job", 1, 2, "", 0, &RenderOptions{Quality: QualitySocial}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetReadyToRender("low_job", &analyzer.Highlights{MatchID: 1, Steam32ID: 2, TickRate: 30, Clips: []analyzer.Clip{{ID: "clip-1", StartTick: 10, EndTick: 40, StartSec: 1, EndSec: 2}}}, store.DemPath(1)); err != nil {
		t.Fatal(err)
	}

	if _, err := store.CreateWithOptions("vip_job", 3, 4, "vertical-hype-9x16", 10, &RenderOptions{
		Quality:   QualityHigh,
		BGM:       "edm",
		Watermark: &wm,
		CustomTag: "抖音Dota小王",
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetReadyToRender("vip_job", &analyzer.Highlights{MatchID: 3, Steam32ID: 4, TickRate: 30, Clips: []analyzer.Clip{{ID: "clip-1", StartTick: 10, EndTick: 40, StartSec: 1, EndSec: 2}}}, store.DemPath(3)); err != nil {
		t.Fatal(err)
	}

	resp, got := doJSON(t, ts, http.MethodPost, "/api/worker/claim", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("claim 应 200，实际 %d", resp.StatusCode)
	}
	if got["job_id"] != "vip_job" {
		t.Fatalf("应优先领取高优先级任务 vip_job，实际 %v", got["job_id"])
	}
	ro, ok := got["render_options"].(map[string]any)
	if !ok {
		t.Fatalf("claim 响应缺少 render_options: %v", got)
	}
	if ro["quality"] != QualityHigh || ro["bgm"] != "edm" || ro["watermark"] != false || ro["custom_tag"] != "抖音Dota小王" {
		t.Fatalf("claim 透传 render_options 不符: %v", ro)
	}
}

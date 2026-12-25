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
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/j9kkk/dotamoment/internal/analyzer"
	"github.com/j9kkk/dotamoment/internal/obs"
	"github.com/j9kkk/dotamoment/internal/replay"
	"github.com/j9kkk/dotamoment/internal/storage"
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
	if !ok || hl["hero_slug"] != "monkey_king" || hl["schema_version"].(float64) != 2 {
		t.Fatalf("领取时应带 v2 highlights: %v", got["highlights"])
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
					"match_id":    9163804669,
					"player_slot": 1,
					"radiant_win": false,
					"hero_id":     35,
					"kills":       0,
					"deaths":      5,
					"assists":     0,
					"duration":    3042,
					"start_time":  nowSec,
					"game_mode":   19,
					"lobby_type":  12,
				},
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
					"lobby_type":  0,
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
	if len(list) != 1 || list[0].MatchID != 9117197032 || list[0].HeroCN != "齐天大圣" || !list[0].Win || list[0].GameMode != 23 || list[0].LobbyType != 0 || list[0].ReplayExpired {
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
		!reflect.DeepEqual(gotOpts.CustomClips[0], analyzer.CustomClipInput{StartSec: 1200, EndSec: 1225, Label: "高地盲钩"}) ||
		!reflect.DeepEqual(gotOpts.CustomClips[1], analyzer.CustomClipInput{StartSec: 600, EndSec: 620, Label: ""}) {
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
		!reflect.DeepEqual(got[0], analyzer.CustomClipInput{StartSec: 500, EndSec: 520, Label: "反杀"}) ||
		!reflect.DeepEqual(got[1], analyzer.CustomClipInput{StartSec: 900, EndSec: 930, Label: ""}) {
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

func TestHealthzAndReadyzProbes(t *testing.T) {
	srv, ts, store := newTestServer(t)

	// 1) /healthz 正常 200
	resp, body := doJSON(t, ts, http.MethodGet, "/healthz", nil)
	if resp.StatusCode != http.StatusOK || body["ok"] != true || body["db"] != "ok" {
		t.Fatalf("/healthz 应返回 200 ok: %d %v", resp.StatusCode, body)
	}

	// 造不同状态的任务验证 queue_depth / inflight_jobs
	if _, err := store.Create("q_an", 1, 1, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Create("q_rdy", 2, 1, ""); err != nil {
		t.Fatal(err)
	}
	h := &analyzer.Highlights{MatchID: 2, Steam32ID: 1, Clips: []analyzer.Clip{{ID: "c1"}}}
	if err := store.SetReadyToRender("q_rdy", h, store.DemPath(2)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Create("q_rd", 3, 1, ""); err != nil {
		t.Fatal(err)
	}
	if err := store.SetReadyToRender("q_rd", h, store.DemPath(3)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ClaimNextWithWorkerID("gpu-0"); err != nil {
		t.Fatal(err)
	}

	// ReadyRequireWorker=false 时无活跃 worker 仍返回 200，且 queue_depth=2 / inflight_jobs=3
	resp, body = doJSON(t, ts, http.MethodGet, "/readyz", nil)
	if resp.StatusCode != http.StatusOK || body["ok"] != true || body["worker_online"] != false {
		t.Fatalf("默认 /readyz 应 200 且 worker_online=false: %d %v", resp.StatusCode, body)
	}
	if body["queue_depth"] != float64(2) || body["inflight_jobs"] != float64(3) {
		t.Fatalf("队列指标不符: %v", body)
	}

	// 开启 ReadyRequireWorker=true 后，未见过 worker 时返回 503
	srv.ReadyRequireWorker = true
	resp, body = doJSON(t, ts, http.MethodGet, "/readyz", nil)
	if resp.StatusCode != http.StatusServiceUnavailable || body["ok"] != false {
		t.Fatalf("READY_REQUIRE_WORKER=1 无 worker 时应 503，实际 %d %v", resp.StatusCode, body)
	}

	// Worker 调用一次 claim 报活后，/readyz 变为 200 worker_online=true
	claimReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/worker/claim", nil)
	claimReq.Header.Set("X-Worker-ID", "gpu-1")
	claimResp, err := ts.Client().Do(claimReq)
	if err != nil {
		t.Fatal(err)
	}
	claimResp.Body.Close()

	resp, body = doJSON(t, ts, http.MethodGet, "/readyz", nil)
	if resp.StatusCode != http.StatusOK || body["ok"] != true || body["worker_online"] != true || body["active_workers"] != float64(1) {
		t.Fatalf("worker 上线后 /readyz 应 200: %d %v", resp.StatusCode, body)
	}
}

func TestWorkerAuthEndToEnd(t *testing.T) {
	store := newTestStore(t)
	srv := NewServer(store, func() []byte { return []byte("<!doctype html><title>DotaMoment</title>") })
	srv.WorkerToken = "super-secret-token"
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	seedRendering(t, store, "auth1")
	if err := os.WriteFile(store.DemPath(1), []byte("dem"), 0o644); err != nil {
		t.Fatal(err)
	}

	endpoints := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/api/worker/claim", ""},
		{http.MethodGet, "/api/worker/jobs/auth1/replay", ""},
		{http.MethodPost, "/api/worker/jobs/auth1/heartbeat", `{"stage":"encoding","progress":20}`},
		{http.MethodPost, "/api/worker/jobs/auth1/result", "status=failed&reason=test"},
	}

	// 无头与错头 100% 返回 401 + WWW-Authenticate: Bearer
	for _, ep := range endpoints {
		for _, authHdr := range []string{"", "Bearer wrong-token", "Basic dXNlcjpwYXNz"} {
			req, _ := http.NewRequest(ep.method, ts.URL+ep.path, strings.NewReader(ep.body))
			if authHdr != "" {
				req.Header.Set("Authorization", authHdr)
			}
			resp, err := ts.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusUnauthorized {
				t.Fatalf("%s %s auth=%q 应返回 401，实际 %d", ep.method, ep.path, authHdr, resp.StatusCode)
			}
			if resp.Header.Get("WWW-Authenticate") != "Bearer" {
				t.Fatalf("401 响应缺少 WWW-Authenticate: Bearer")
			}
		}
	}

	// 正确 Bearer Token 放行
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/worker/jobs/auth1/heartbeat", strings.NewReader(`{"stage":"encoding","progress":33}`))
	req.Header.Set("Authorization", "Bearer super-secret-token")
	req.Header.Set("Content-Type", "application/json")
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("正确 token 心跳应 200，实际 %d", resp.StatusCode)
	}
}

func TestResultWithPosterAndShareMetaDynamic(t *testing.T) {
	store := newTestStore(t)
	srv := NewServer(store, func() []byte {
		return []byte(`<!doctype html><html><head><title>DotaMoment</title></head><body>ok</body></html>`)
	})
	srv.PublicBaseURL = "https://dotamoment.example.com"
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	// 准备任务（带中文英雄名与 KDA）
	if _, err := store.Create("pjob", 999001, 12345, "esports-clean-16x9"); err != nil {
		t.Fatal(err)
	}
	win := true
	h := &analyzer.Highlights{
		MatchID: 999001, Steam32ID: 12345, HeroName: "npc_dota_hero_monkey_king", HeroCN: "齐天大圣",
		Kills: 18, Deaths: 2, Assists: 11, Win: &win,
		Clips: []analyzer.Clip{{ID: "clip-1", Label: "三杀"}},
	}
	if err := store.SetReadyToRender("pjob", h, store.DemPath(999001)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ClaimNextWithWorkerID("gpu-1"); err != nil {
		t.Fatal(err)
	}

	// 1) 重复 poster 字段 -> 400 且不残留临时文件
	{
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		_ = mw.WriteField("status", "done")
		w1, _ := mw.CreateFormFile("video", "out.mp4")
		_, _ = w1.Write([]byte("fake-mp4"))
		p1, _ := mw.CreateFormFile("poster", "p1.jpg")
		_, _ = p1.Write([]byte("jpg1"))
		p2, _ := mw.CreateFormFile("poster", "p2.jpg")
		_, _ = p2.Write([]byte("jpg2"))
		mw.Close()

		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/worker/jobs/pjob/result", &buf)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		req.Header.Set("X-Worker-ID", "gpu-1")
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("重复 poster 应返回 400，实际 %d", resp.StatusCode)
		}
	}

	// 2) poster 超过 4 MiB -> 413 且清理临时文件
	{
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		_ = mw.WriteField("status", "done")
		w1, _ := mw.CreateFormFile("video", "out.mp4")
		_, _ = w1.Write([]byte("fake-mp4"))
		p1, _ := mw.CreateFormFile("poster", "huge.jpg")
		_, _ = p1.Write(bytes.Repeat([]byte{0xff}, maxPosterUpload+1024))
		mw.Close()

		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/worker/jobs/pjob/result", &buf)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		req.Header.Set("X-Worker-ID", "gpu-1")
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusRequestEntityTooLarge {
			t.Fatalf("超大 poster 应返回 413，实际 %d", resp.StatusCode)
		}
	}

	// 检查输出目录无残留 .part 临时文件
	entries, _ := os.ReadDir(store.OutputDir())
	if len(entries) != 0 {
		t.Fatalf("失败上传不应残留临时文件，实际: %d", len(entries))
	}

	// 3) 正常携带 video + poster 上传成功
	jpegBytes := []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 'J', 'F', 'I', 'F'}
	{
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		_ = mw.WriteField("status", "done")
		w1, _ := mw.CreateFormFile("video", "out.mp4")
		_, _ = w1.Write([]byte("fake-mp4-data"))
		p1, _ := mw.CreateFormFile("poster", "poster.jpg")
		_, _ = p1.Write(jpegBytes)
		mw.Close()

		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/worker/jobs/pjob/result", &buf)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		req.Header.Set("X-Worker-ID", "gpu-1")
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || out["poster_url"] != "/api/jobs/pjob/poster" {
			t.Fatalf("带 poster 上报失败: %d %v", resp.StatusCode, out)
		}
	}

	// 4) GET /api/jobs/pjob/poster 返回 JPEG 内容
	posterResp, err := ts.Client().Get(ts.URL + "/api/jobs/pjob/poster")
	if err != nil {
		t.Fatal(err)
	}
	posterBody, _ := io.ReadAll(posterResp.Body)
	posterResp.Body.Close()
	if posterResp.StatusCode != http.StatusOK || !strings.HasPrefix(posterResp.Header.Get("Content-Type"), "image/jpeg") || !bytes.Equal(posterBody, jpegBytes) {
		t.Fatalf("GET /poster 响应不符: status=%d ct=%q len=%d", posterResp.StatusCode, posterResp.Header.Get("Content-Type"), len(posterBody))
	}

	// 5) GET /share/pjob 动态注入 OG meta 和自定义 title
	shareResp, err := ts.Client().Get(ts.URL + "/share/pjob")
	if err != nil {
		t.Fatal(err)
	}
	shareBody, _ := io.ReadAll(shareResp.Body)
	shareResp.Body.Close()
	shareHTML := string(shareBody)
	for _, want := range []string{
		"<title>齐天大圣 18/2/11 高光时刻 · DotaMoment</title>",
		`property="og:image" content="https://dotamoment.example.com/api/jobs/pjob/poster"`,
		`property="og:url" content="https://dotamoment.example.com/share/pjob"`,
		`property="og:type" content="video.other"`,
	} {
		if !strings.Contains(shareHTML, want) {
			t.Fatalf("/share/pjob 缺少 %q\n实际 HTML:\n%s", want, shareHTML)
		}
	}
}

func TestS3StorageEndToEndAttemptScopedCleanupAndDelete(t *testing.T) {
	var (
		mu       sync.Mutex
		objects  = make(map[string][]byte)
		putHook  func(key string)
		delCalls []string
	)
	mockS3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimPrefix(r.URL.Path, "/mybucket/")
		switch r.Method {
		case http.MethodPut:
			data, _ := io.ReadAll(r.Body)
			mu.Lock()
			objects[key] = data
			hook := putHook
			mu.Unlock()
			if hook != nil {
				hook(key)
			}
			w.WriteHeader(http.StatusOK)
		case http.MethodDelete:
			mu.Lock()
			delete(objects, key)
			delCalls = append(delCalls, key)
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	t.Cleanup(mockS3.Close)

	s3Cfg := storage.S3Config{
		Endpoint:        mockS3.URL,
		Region:          "cn-hangzhou",
		Bucket:          "mybucket",
		AccessKeyID:     "AKTEST",
		SecretAccessKey: "SKTEST",
		PathStyle:       true,
		PresignTTL:      time.Hour,
		HTTPClient:      mockS3.Client(),
	}
	s3Prov, err := storage.NewS3(s3Cfg)
	if err != nil {
		t.Fatal(err)
	}

	store := newTestStore(t)
	srv := NewServer(store, func() []byte { return []byte("<!doctype html><title>DotaMoment</title>") })
	srv.Storage = s3Prov
	srv.StorageConfig = storage.Config{Backend: storage.BackendS3, PresignTTL: time.Hour, S3: s3Cfg}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	// 1) 正常 S3 上传 video + poster -> 尝试隔离键 outputs/{id}-r0.mp4/.jpg，无本地副本
	if _, err := store.Create("s3ok", 10, 20, ""); err != nil {
		t.Fatal(err)
	}
	if err := store.SetReadyToRender("s3ok", &analyzer.Highlights{MatchID: 10, Clips: []analyzer.Clip{{ID: "c1"}}}, store.DemPath(10)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ClaimNextWithWorkerID("gpu-1"); err != nil {
		t.Fatal(err)
	}

	uploadDone := func(jobID, workerID string) *http.Response {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		_ = mw.WriteField("status", "done")
		vf, _ := mw.CreateFormFile("video", "v.mp4")
		_, _ = vf.Write([]byte("video-bytes"))
		pf, _ := mw.CreateFormFile("poster", "p.jpg")
		_, _ = pf.Write([]byte("poster-bytes"))
		mw.Close()
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/worker/jobs/"+jobID+"/result", &buf)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		req.Header.Set("X-Worker-ID", workerID)
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	resp := uploadDone("s3ok", "gpu-1")
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("S3 上传应 200，实际 %d", resp.StatusCode)
	}
	mu.Lock()
	_, hasVid := objects["outputs/s3ok-r0.mp4"]
	_, hasPos := objects["outputs/s3ok-r0.jpg"]
	mu.Unlock()
	if !hasVid || !hasPos {
		t.Fatalf("S3 缺少尝试隔离键对象: vid=%v pos=%v", hasVid, hasPos)
	}
	if _, err := os.Stat(store.VideoPath("s3ok")); !os.IsNotExist(err) {
		t.Fatalf("默认 KeepLocalCopy=false 不应保留本地 mp4")
	}

	// 2) 预签名模式 GET /video 与 /poster 返回 302 跳转 + SigV4 参数
	noRedirClient := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	for _, ep := range []string{"/api/jobs/s3ok/video", "/api/jobs/s3ok/poster"} {
		r, err := noRedirClient.Get(ts.URL + ep)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode != http.StatusFound {
			t.Fatalf("%s S3 模式应返回 302，实际 %d", ep, r.StatusCode)
		}
		loc := r.Header.Get("Location")
		if !strings.Contains(loc, "X-Amz-Signature=") {
			t.Fatalf("%s 302 Location 缺少预签名参数: %q", ep, loc)
		}
		if r.Header.Get("Cache-Control") != "private, max-age=300" {
			t.Fatalf("%s Cache-Control 不符: %q", ep, r.Header.Get("Cache-Control"))
		}
	}

	// 2b) 固定 CDN 域名模式：GET /api/jobs/{id} 与 GET /api/jobs 直接返回 CDN URL（避免前端缓存过期预签名）
	cdnCfg := s3Cfg
	cdnCfg.PublicBaseURL = "https://cdn.dotamoment.example.com"
	cdnProv, err := storage.NewS3(cdnCfg)
	if err != nil {
		t.Fatal(err)
	}
	srv.Storage = cdnProv
	srv.StorageConfig = storage.Config{Backend: storage.BackendS3, PresignTTL: time.Hour, S3: cdnCfg}
	cdnResp, cdnBody := doJSON(t, ts, http.MethodGet, "/api/jobs/s3ok", nil)
	if cdnResp.StatusCode != http.StatusOK {
		t.Fatalf("CDN 模式 GET /api/jobs/s3ok 应 200，实际 %d", cdnResp.StatusCode)
	}
	if cdnBody["video_url"] != "https://cdn.dotamoment.example.com/outputs/s3ok-r0.mp4" ||
		cdnBody["poster_url"] != "https://cdn.dotamoment.example.com/outputs/s3ok-r0.jpg" {
		t.Fatalf("CDN 模式媒体直链不符: video=%v poster=%v", cdnBody["video_url"], cdnBody["poster_url"])
	}
	// 恢复预签名 provider 继续测试 DELETE 与 409 清理
	srv.Storage = s3Prov
	srv.StorageConfig = storage.Config{Backend: storage.BackendS3, PresignTTL: time.Hour, S3: s3Cfg}

	// 3) DELETE /api/jobs/s3ok 联动删除 S3 对象
	delReq, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/jobs/s3ok", nil)
	delResp, err := ts.Client().Do(delReq)
	if err != nil {
		t.Fatal(err)
	}
	delResp.Body.Close()
	if delResp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE s3ok 应 200，实际 %d", delResp.StatusCode)
	}
	mu.Lock()
	_, stillVid := objects["outputs/s3ok-r0.mp4"]
	_, stillPos := objects["outputs/s3ok-r0.jpg"]
	mu.Unlock()
	if stillVid || stillPos {
		t.Fatalf("DELETE 后 S3 对象应被删除: vid=%v pos=%v", stillVid, stillPos)
	}

	// 4) 模拟 S3 上传期间任务被 Reaper 重排并由 gpu-2 接管 -> 旧 worker-1 收到 409 且自动清理 r0 孤儿对象
	if _, err := store.Create("s3race", 11, 22, ""); err != nil {
		t.Fatal(err)
	}
	if err := store.SetReadyToRender("s3race", &analyzer.Highlights{MatchID: 11, Clips: []analyzer.Clip{{ID: "c1"}}}, store.DemPath(11)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ClaimNextWithWorkerID("gpu-1"); err != nil {
		t.Fatal(err)
	}

	var triggered atomic.Bool
	mu.Lock()
	putHook = func(key string) {
		if key == "outputs/s3race-r0.mp4" && triggered.CompareAndSwap(false, true) {
			// 此时 handleResult 绝不能持有 finishMu，否则这里 ReapStale 拿 finishMu 会死锁！
			srv.FinishMutex().Lock()
			_, _ = store.db.Exec(`UPDATE jobs SET updated_at = 1 WHERE id = 's3race'`)
			_, _ = store.ReapStale(time.Now(), time.Second, time.Hour, 1)
			srv.FinishMutex().Unlock()
			_, _ = store.ClaimNextWithWorkerID("gpu-2")
		}
	}
	mu.Unlock()

	raceResp := uploadDone("s3race", "gpu-1")
	raceResp.Body.Close()
	if raceResp.StatusCode != http.StatusConflict {
		t.Fatalf("上传期间被重排接管后旧 worker 应收到 409，实际 %d", raceResp.StatusCode)
	}
	mu.Lock()
	_, orphanVid := objects["outputs/s3race-r0.mp4"]
	_, orphanPos := objects["outputs/s3race-r0.jpg"]
	mu.Unlock()
	if orphanVid || orphanPos {
		t.Fatalf("409 拒绝后应自动清理本次上传的 r0 S3 孤儿对象: vid=%v pos=%v", orphanVid, orphanPos)
	}
}

func TestMaxInFlightPerIPConcurrencyAndReuse(t *testing.T) {
	srv, ts, _ := newTestServer(t)
	blockAnalysis(t, srv)
	srv.MaxInFlightPerIP = 2
	srv.TrustProxyHeaders = true

	// 并发提交 6 个不同 match_id 的任务（同一 X-Forwarded-For）：严格仅 2 个 200，其余 4 个 429
	const total = 6
	codes := make(chan int, total)
	var wg sync.WaitGroup
	for i := 0; i < total; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			payload, _ := json.Marshal(map[string]any{"match_id": 5000 + idx, "steam32_id": 100})
			req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/jobs", bytes.NewReader(payload))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Forwarded-For", "203.0.113.10")
			resp, err := ts.Client().Do(req)
			if err != nil {
				codes <- 0
				return
			}
			resp.Body.Close()
			codes <- resp.StatusCode
		}(i)
	}
	wg.Wait()
	close(codes)

	var okCount, limitCount int
	for c := range codes {
		switch c {
		case http.StatusOK:
			okCount++
		case http.StatusTooManyRequests:
			limitCount++
		default:
			t.Fatalf("意外状态码: %d", c)
		}
	}
	if okCount != 2 || limitCount != total-2 {
		t.Fatalf("并发单 IP 在途上限应为 2 个 200 + %d 个 429，实际 ok=%d 429=%d", total-2, okCount, limitCount)
	}

	// force=true 在满额时也必须被 429 拦截
	forcePayload, _ := json.Marshal(map[string]any{"match_id": 9999, "steam32_id": 100, "force": true})
	fReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/jobs", bytes.NewReader(forcePayload))
	fReq.Header.Set("Content-Type", "application/json")
	fReq.Header.Set("X-Forwarded-For", "203.0.113.10")
	fResp, err := ts.Client().Do(fReq)
	if err != nil {
		t.Fatal(err)
	}
	fResp.Body.Close()
	if fResp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("满额时 force=true 应返回 429，实际 %d", fResp.StatusCode)
	}

	// 命中已有任务复用（force=false）不应被在途上限拦截
	jobsList, _ := srv.Store.List(10)
	reusePayload, _ := json.Marshal(map[string]any{"match_id": jobsList[0].MatchID, "steam32_id": 100})
	rReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/jobs", bytes.NewReader(reusePayload))
	rReq.Header.Set("Content-Type", "application/json")
	rReq.Header.Set("X-Forwarded-For", "203.0.113.10")
	rResp, err := ts.Client().Do(rReq)
	if err != nil {
		t.Fatal(err)
	}
	var rBody map[string]any
	_ = json.NewDecoder(rResp.Body).Decode(&rBody)
	rResp.Body.Close()
	if rResp.StatusCode != http.StatusOK || rBody["reused"] != true {
		t.Fatalf("满额时复用已有任务仍应返回 200 reused=true，实际 %d %v", rResp.StatusCode, rBody)
	}
}

func TestStrictWorkerOwnershipAPIAndConsecutiveFailureAlert(t *testing.T) {
	var (
		mu     sync.Mutex
		events []string
	)
	webhook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err == nil {
			if ev, ok := body["event"].(string); ok {
				mu.Lock()
				events = append(events, ev)
				mu.Unlock()
			}
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(webhook.Close)

	store := newTestStore(t)
	srv := NewServer(store, func() []byte { return []byte("ok") })
	srv.Alerter = obs.NewAlerter(obs.AlertConfig{
		WebhookURL:          webhook.URL,
		Format:              obs.AlertFormatGeneric,
		Cooldown:            0,
		ConsecutiveFailures: 2,
		Timeout:             2 * time.Second,
	})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	seedNamed := func(id, workerID string) {
		if _, err := store.Create(id, 1, 2, ""); err != nil {
			t.Fatal(err)
		}
		if err := store.SetReadyToRender(id, &analyzer.Highlights{MatchID: 1, Clips: []analyzer.Clip{{ID: "c1"}}}, store.DemPath(1)); err != nil {
			t.Fatal(err)
		}
		if _, err := store.ClaimNextWithWorkerID(workerID); err != nil {
			t.Fatal(err)
		}
	}

	seedNamed("own1", "gpu-a")

	// 错名 worker 与无头 worker 心跳/上报一律 409
	for _, bad := range []string{"gpu-b", ""} {
		hbReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/worker/jobs/own1/heartbeat", strings.NewReader(`{"stage":"encoding","progress":50}`))
		hbReq.Header.Set("Content-Type", "application/json")
		if bad != "" {
			hbReq.Header.Set("X-Worker-ID", bad)
		}
		hbResp, err := ts.Client().Do(hbReq)
		if err != nil {
			t.Fatal(err)
		}
		hbResp.Body.Close()
		if hbResp.StatusCode != http.StatusConflict {
			t.Fatalf("worker=%q 心跳应返回 409，实际 %d", bad, hbResp.StatusCode)
		}

		resReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/worker/jobs/own1/result", strings.NewReader("status=failed&reason=hijack"))
		resReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if bad != "" {
			resReq.Header.Set("X-Worker-ID", bad)
		}
		resResp, err := ts.Client().Do(resReq)
		if err != nil {
			t.Fatal(err)
		}
		resResp.Body.Close()
		if resResp.StatusCode != http.StatusConflict {
			t.Fatalf("worker=%q result 应返回 409，实际 %d", bad, resResp.StatusCode)
		}
	}

	// 归属 worker 连续失败 2 次 -> 第 2 次触发 consecutive_render_failures 告警
	postFail := func(id, wid string) {
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/worker/jobs/"+id+"/result", strings.NewReader("status=failed&reason=gpu_oom"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-Worker-ID", wid)
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("fail 上报应 200，实际 %d", resp.StatusCode)
		}
	}

	postFail("own1", "gpu-a")
	srv.Alerter.Wait()
	mu.Lock()
	if len(events) != 0 {
		mu.Unlock()
		t.Fatalf("第 1 次失败不应触发告警（阈值 2），实际 %v", events)
	}
	mu.Unlock()

	seedNamed("own2", "gpu-a")
	postFail("own2", "gpu-a")
	srv.Alerter.Wait()
	mu.Lock()
	if len(events) != 1 || events[0] != "consecutive_render_failures" {
		mu.Unlock()
		t.Fatalf("第 2 次连续失败应触发 consecutive_render_failures，实际 %v", events)
	}
	mu.Unlock()
}

func TestRecentMatchesRateLimit429AndStaleCacheHeader(t *testing.T) {
	srv, ts, _ := newTestServer(t)

	var return429 atomic.Bool
	od := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if return429.Load() {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":"rate limit"}`))
			return
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"match_id": 777777, "player_slot": 0, "radiant_win": true, "hero_id": 114, "game_mode": 22, "lobby_type": 7, "kills": 10, "deaths": 1, "assists": 5, "duration": 1800, "start_time": time.Now().Unix()},
		})
	}))
	t.Cleanup(od.Close)

	cache, err := replay.OpenCache(filepath.Join(t.TempDir(), "od_cache.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cache.Close() })

	odClient := &replay.Client{BaseURL: od.URL + "/api", HTTP: od.Client()}
	odClient.SetCache(cache)
	srv.OpenDota = odClient

	// 1) 无缓存且上游 429 -> API 返回 429 Too Many Requests
	return429.Store(true)
	resp, _ := doJSON(t, ts, http.MethodGet, "/api/players/10001/recent-matches", nil)
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("OpenDota 429 应映射为 429，实际 %d", resp.StatusCode)
	}

	// 2) 写入一条已过期但在 30 分钟宽限期内的 SQLite 缓存 -> 上游 429 时降级返回 200 + X-Cache-Stale: true
	stalePayload, _ := json.Marshal([]replay.RecentMatch{{MatchID: 888888, HeroID: 114, HeroCN: "齐天大圣", Win: true}})
	if err := cache.Set("recent:10002", stalePayload, time.Now().Add(-5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	staleResp, err := ts.Client().Get(ts.URL + "/api/players/10002/recent-matches")
	if err != nil {
		t.Fatal(err)
	}
	staleResp.Body.Close()
	if staleResp.StatusCode != http.StatusOK || staleResp.Header.Get("X-Cache-Stale") != "true" {
		t.Fatalf("陈旧缓存降级应返回 200 + X-Cache-Stale: true，实际 status=%d header=%q",
			staleResp.StatusCode, staleResp.Header.Get("X-Cache-Stale"))
	}
}

func TestAnalyzeExitsCleanlyOnErrNotAnalyzing(t *testing.T) {
	srv, _, store := newTestServer(t)

	const matchID, steam32 = int64(66666), int64(77777)
	demPath := store.DemPath(matchID)
	demData := append([]byte(replay.DemMagic), bytes.Repeat([]byte{0x11}, 256)...)
	if err := os.WriteFile(demPath, demData, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(demPath+".url", []byte("http://replay.test/66666.dem.bz2"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := store.Create("reaped_an", matchID, steam32, ""); err != nil {
		t.Fatal(err)
	}

	// 在 parseFile 期间模拟 Reaper 判定超时并将任务置为 failed
	srv.parseFile = func(path string, opts analyzer.Options) (*analyzer.Highlights, error) {
		_, _ = store.db.Exec(`UPDATE jobs SET updated_at = 1 WHERE id = 'reaped_an'`)
		_, _ = store.ReapStale(time.Now(), time.Hour, time.Second, 1)
		return &analyzer.Highlights{
			MatchID: matchID, Steam32ID: steam32, HeroName: "npc_dota_hero_axe",
			Clips: []analyzer.Clip{{ID: "clip-1", Label: "三杀"}},
		}, nil
	}

	srv.analyze("reaped_an", matchID, steam32, nil)

	got, err := store.Get("reaped_an")
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != StatusFailed || got.Error != "回放拉取或解析超时，请重试" {
		t.Fatalf("迟到的 analyze 不得覆盖 Reaper 判超时的状态或错误信息，实际: %+v", got)
	}
}

func TestUnknownAPIReturns404JSONForAllMethods(t *testing.T) {
	_, ts, _ := newTestServer(t)

	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		req, err := http.NewRequest(method, ts.URL+"/api/does-not-exist", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()

		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("%s /api/does-not-exist 应返回 404，实际 %d (body=%s)", method, resp.StatusCode, string(body))
		}
		if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
			t.Fatalf("%s /api/does-not-exist 应返回 JSON，实际 Content-Type=%q", method, ct)
		}
		var payload map[string]string
		if err := json.Unmarshal(body, &payload); err != nil || payload["error"] == "" {
			t.Fatalf("%s /api/does-not-exist 应返回错误 JSON，实际 %s", method, string(body))
		}
	}
}

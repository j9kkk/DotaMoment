package jobs

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/j9kkk/dotamoment/internal/analyzer"
	"github.com/j9kkk/dotamoment/internal/obs"
	"github.com/j9kkk/dotamoment/internal/storage"
)

type fakeMasterS3 struct {
	deleted []string
}

func (f *fakeMasterS3) Name() string { return storage.BackendS3 }
func (f *fakeMasterS3) Put(_ context.Context, _ string, _ io.Reader, _ int64, _ string) error {
	return nil
}
func (f *fakeMasterS3) Delete(_ context.Context, key string) error {
	f.deleted = append(f.deleted, key)
	return nil
}
func (f *fakeMasterS3) PublicURL(key string, _ time.Duration) (string, error) {
	return "https://s3.example.test/" + key, nil
}
func (f *fakeMasterS3) PresignPut(key, _ string, _ time.Duration) (string, error) {
	return "https://s3.example.test/put/" + key, nil
}
func (f *fakeMasterS3) PresignGet(key string, _ time.Duration) (string, error) {
	return "https://s3.example.test/get/" + key, nil
}

func makeSampleHighlights(matchID, steam32 int64) *analyzer.Highlights {
	return &analyzer.Highlights{
		MatchID:   matchID,
		Steam32ID: steam32,
		TickRate:  30,
		Clips: []analyzer.Clip{
			{
				ID:        "clip-1",
				Type:      analyzer.TypeTripleKill,
				Label:     analyzer.LabelTripleKill,
				StartTick: 1000,
				EndTick:   1600,
				StartSec:  33.3,
				EndSec:    53.3,
				Camera:    &analyzer.CameraPlan{Mode: analyzer.ViewModeHeroChase},
			},
		},
	}
}

func writeFakeLocalMaster(t *testing.T, store *Store, h *analyzer.Highlights) {
	t.Helper()
	dir := filepath.Join(store.ClipsDir(), masterTapeKey(h.MatchID, h.Steam32ID))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir master: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "clip-01.mp4"), []byte("fake-mp4-bytes"), 0o644); err != nil {
		t.Fatalf("write clip-01: %v", err)
	}
	startTick, endTick := uint32(1000), uint32(1600)
	if len(h.Clips) > 0 && h.Clips[0].EndTick > 0 {
		startTick = h.Clips[0].StartTick
		endTick = h.Clips[0].EndTick
	}
	tl := map[string]any{
		"schema_version": 1,
		"match_id":       h.MatchID,
		"steam32_id":     h.Steam32ID,
		"hud_mode":       "clean",
		"size":           "1920x1080",
		"fps":            60,
		"clips": []map[string]any{
			{
				"id":          "clip-1",
				"file":        "clip-01.mp4",
				"start_tick":  startTick,
				"end_tick":    endTick,
				"camera_mode": "hero_chase",
			},
		},
	}
	raw, _ := json.Marshal(tl)
	if err := os.WriteFile(filepath.Join(dir, "timeline.json"), raw, 0o644); err != nil {
		t.Fatalf("write timeline: %v", err)
	}
}

func TestWorkerCapabilityClaimAndLosslessRelease(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	// 任务 1：冷录任务（无母带，高优先级 10）
	hCold := makeSampleHighlights(93001, 10001)
	if _, err := store.Create("job-cold", 93001, 10001, DefaultTemplateID); err != nil {
		t.Fatal(err)
	}
	_ = store.SetPriority("job-cold", 10)
	if err := store.SetReadyToRender("job-cold", hCold, "/tmp/cold.dem"); err != nil {
		t.Fatal(err)
	}

	// 任务 2：母带复用任务（有本地精确母带，普通优先级 5）
	hReuse := makeSampleHighlights(93002, 10002)
	writeFakeLocalMaster(t, store, hReuse)
	if _, err := store.Create("job-reuse", 93002, 10002, "combat-rush-9x16"); err != nil {
		t.Fatal(err)
	}
	_ = store.SetPriority("job-reuse", 5)
	if err := store.SetReadyToRender("job-reuse", hReuse, "/tmp/reuse.dem"); err != nil {
		t.Fatal(err)
	}

	srv := NewServer(store, func() []byte { return []byte("ok") })
	srv.Metrics = obs.NewMetrics()
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. compose_only Worker 应跳过高优先级的冷录任务，精确领取命中母带的 job-reuse。
	req1, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/worker/claim", nil)
	req1.Header.Set("X-Worker-ID", "cpu-1")
	req1.Header.Set("X-Worker-Capability", WorkerCapComposeOnly)
	resp1, err := http.DefaultClient.Do(req1)
	if err != nil {
		t.Fatalf("claim compose_only: %v", err)
	}
	defer resp1.Body.Close()
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for compose_only claim, got %d", resp1.StatusCode)
	}
	var claimed1 map[string]any
	_ = json.NewDecoder(resp1.Body).Decode(&claimed1)
	master1, _ := claimed1["master"].(map[string]any)
	if claimed1["job_id"] != "job-reuse" || master1 == nil || master1["action"] != MasterActionReuseLocal {
		t.Fatalf("compose_only should claim job-reuse with master.action=reuse_local, got %+v", claimed1)
	}

	// 2. compose_only 模拟母带参数不匹配，调用 /release 无损回队（不递增 retry_count，标记 needs_record=1）。
	relReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/worker/jobs/job-reuse/release",
		bytes.NewBufferString(`{"reason":"master_miss","needs_record":true}`))
	relReq.Header.Set("X-Worker-ID", "cpu-1")
	relReq.Header.Set("X-Worker-Capability", WorkerCapComposeOnly)
	relResp, err := http.DefaultClient.Do(relReq)
	if err != nil {
		t.Fatalf("release job: %v", err)
	}
	relResp.Body.Close()
	if relResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on release, got %d", relResp.StatusCode)
	}

	afterRel, err := store.Get("job-reuse")
	if err != nil {
		t.Fatal(err)
	}
	if afterRel.Status != StatusReadyToRender || afterRel.RetryCount != 0 || !afterRel.NeedsRecord {
		t.Fatalf("release should keep retry=0 and mark needs_record=true, got %+v", afterRel)
	}

	// 3. 再次由 compose_only claim 应返回 204（绝不重复领取已标记 needs_record=1 的任务）。
	req2, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/worker/claim", nil)
	req2.Header.Set("X-Worker-ID", "cpu-1")
	req2.Header.Set("X-Worker-Capability", WorkerCapComposeOnly)
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusNoContent {
		t.Fatalf("expected 204 for compose_only after needs_record=1, got %d", resp2.StatusCode)
	}

	// 4. gpu_record Worker 可按优先级顺序领取 job-cold，随后领取回队的 job-reuse。
	req3, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/worker/claim", nil)
	req3.Header.Set("X-Worker-ID", "gpu-1")
	req3.Header.Set("X-Worker-Capability", WorkerCapGPURecord)
	resp3, err := http.DefaultClient.Do(req3)
	if err != nil {
		t.Fatal(err)
	}
	defer resp3.Body.Close()
	var claimed3 map[string]any
	_ = json.NewDecoder(resp3.Body).Decode(&claimed3)
	if claimed3["job_id"] != "job-cold" {
		t.Fatalf("gpu_record should claim job-cold first, got %+v", claimed3)
	}
}

func TestS3MasterSyncPresignCommitDownloadAndCleanup(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	fakeS3 := &fakeMasterS3{}
	srv := NewServer(store, func() []byte { return []byte("ok") })
	srv.Storage = fakeS3
	srv.MasterSyncEnabled = true
	srv.ClipsTTLDays = 7
	srv.Metrics = obs.NewMetrics()
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	h := makeSampleHighlights(94001, 20001)
	sig := ClipsSignature(h)
	if len(sig) != 64 {
		t.Fatalf("expected 64-char sha256 clips signature, got %q", sig)
	}

	// 1. GPU Worker 请求预签名上传链接。
	upBody, _ := json.Marshal(map[string]any{
		"match_id":   94001,
		"steam32_id": 20001,
		"clips_hash": sig,
		"files": []map[string]string{
			{"name": "timeline.json", "content_type": "application/json"},
			{"name": "clip-01.mp4", "content_type": "video/mp4"},
		},
	})
	upResp, err := http.Post(ts.URL+"/api/worker/masters/presign-upload", "application/json", bytes.NewReader(upBody))
	if err != nil || upResp.StatusCode != http.StatusOK {
		t.Fatalf("presign-upload failed: resp=%v err=%v", upResp, err)
	}
	var upData struct {
		Enabled       bool   `json:"enabled"`
		StoragePrefix string `json:"storage_prefix"`
		Uploads       []struct {
			Name   string `json:"name"`
			PutURL string `json:"put_url"`
		} `json:"uploads"`
	}
	_ = json.NewDecoder(upResp.Body).Decode(&upData)
	upResp.Body.Close()
	if !upData.Enabled || len(upData.Uploads) != 2 || !strings.Contains(upData.Uploads[1].PutURL, "clip-01.mp4") {
		t.Fatalf("unexpected presign-upload response: %+v", upData)
	}

	// 2. Commit 登记到 master_tapes。
	commitBody, _ := json.Marshal(map[string]any{
		"match_id":       94001,
		"steam32_id":     20001,
		"hud_mode":       "clean",
		"size":           "1920x1080",
		"fps":            60,
		"clips_hash":     sig,
		"storage_prefix": upData.StoragePrefix,
		"manifest": map[string]any{
			"schema_version": 1,
			"clips":          []map[string]any{{"id": "clip-1", "file": "clip-01.mp4"}},
		},
		"total_bytes": 102400,
	})
	cResp, err := http.Post(ts.URL+"/api/worker/masters/commit", "application/json", bytes.NewReader(commitBody))
	if err != nil || cResp.StatusCode != http.StatusOK {
		t.Fatalf("commit failed: resp=%v err=%v", cResp, err)
	}
	cResp.Body.Close()

	// 3. 远端 compose_only Worker（本地无母带目录）应能领到该任务，且 claim 带 remote_master.available=true。
	if _, err := store.Create("job-remote", 94001, 20001, "combat-rush-9x16"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetReadyToRender("job-remote", h, "/tmp/94001.dem"); err != nil {
		t.Fatal(err)
	}
	claimReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/worker/claim", nil)
	claimReq.Header.Set("X-Worker-ID", "cpu-remote-1")
	claimReq.Header.Set("X-Worker-Capability", WorkerCapComposeOnly)
	claimResp, err := http.DefaultClient.Do(claimReq)
	if err != nil || claimResp.StatusCode != http.StatusOK {
		t.Fatalf("remote compose_only claim failed: resp=%v err=%v", claimResp, err)
	}
	var claimJSON map[string]any
	_ = json.NewDecoder(claimResp.Body).Decode(&claimJSON)
	claimResp.Body.Close()
	masterObj, _ := claimJSON["master"].(map[string]any)
	if claimJSON["job_id"] != "job-remote" || masterObj == nil || masterObj["action"] != MasterActionReuseS3 || masterObj["remote_key"] != upData.StoragePrefix {
		t.Fatalf("expected master.action=reuse_s3 with remote_key, got %+v", claimJSON)
	}

	// 4. 远端 Worker 请求预签名下载链接。
	dlResp, err := http.Get(ts.URL + "/api/worker/masters/94001/20001/presign-download")
	if err != nil || dlResp.StatusCode != http.StatusOK {
		t.Fatalf("presign-download failed: resp=%v err=%v", dlResp, err)
	}
	var dlData struct {
		Available bool `json:"available"`
		Files     []struct {
			Name   string `json:"name"`
			GetURL string `json:"get_url"`
		} `json:"files"`
	}
	_ = json.NewDecoder(dlResp.Body).Decode(&dlData)
	dlResp.Body.Close()
	if !dlData.Available || len(dlData.Files) != 2 {
		t.Fatalf("unexpected presign-download data: %+v", dlData)
	}

	// 5. Cleaner 过期清理触发 S3 对象删除。
	expired, err := store.PruneExpiredMasterTapes(time.Now().Add(10 * 24 * time.Hour))
	if err != nil || len(expired) != 1 {
		t.Fatalf("expected 1 expired master tape, got len=%d err=%v", len(expired), err)
	}
	DeleteMasterTapeS3Objects(fakeS3, expired[0])
	if len(fakeS3.deleted) != 2 {
		t.Fatalf("expected 2 s3 master objects deleted, got %v", fakeS3.deleted)
	}
}

func TestDualPoolETA_ComposeWorkerUnblocksMasterReuse(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	// 1 个正在冷录的任务 + 1 个命中本地母带的排队任务
	hCold := makeSampleHighlights(95001, 30001)
	if _, err := store.Create("eta-cold", 95001, 30001, DefaultTemplateID); err != nil {
		t.Fatal(err)
	}
	_ = store.SetReadyToRender("eta-cold", hCold, "/tmp/c.dem")
	_, _ = store.ClaimNextWithWorkerID("gpu-1")

	hReuse := makeSampleHighlights(95002, 30002)
	writeFakeLocalMaster(t, store, hReuse)
	if _, err := store.Create("eta-reuse", 95002, 30002, "combat-rush-9x16"); err != nil {
		t.Fatal(err)
	}
	_ = store.SetReadyToRender("eta-reuse", hReuse, "/tmp/r.dem")

	workers := NewWorkerRegistry()
	now := time.Now()
	workers.TouchWithCapability("gpu-1", WorkerCapGPURecord, now)
	workers.TouchWithCapability("cpu-1", WorkerCapComposeOnly, now)

	calc := NewETACalculator(store)
	jobReuse, _ := store.Get("eta-reuse")
	calc.PopulateJobs([]*Job{jobReuse}, workers, 2*time.Minute, false)
	if jobReuse.QueueInfo == nil {
		t.Fatal("expected QueueInfo populated")
	}
	if !jobReuse.QueueInfo.IsMasterReuse || jobReuse.QueueInfo.ETAStartSec != 0 {
		t.Fatalf("expected master reuse job to start immediately on idle compose_only worker, got %+v", jobReuse.QueueInfo)
	}
}

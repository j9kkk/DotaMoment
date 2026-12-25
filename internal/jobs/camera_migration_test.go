package jobs

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/j9kkk/dotamoment/internal/analyzer"
	"github.com/j9kkk/dotamoment/internal/obs"
)

func writeDummyDem(t *testing.T, store *Store, matchID int64) string {
	t.Helper()
	p := store.DemPath(matchID)
	if err := os.WriteFile(p, []byte("PBDEMS2\x00dummy-replay-bytes-for-test"), 0o644); err != nil {
		t.Fatalf("write dummy dem: %v", err)
	}
	return p
}

func waitJobStatus(t *testing.T, store *Store, jobID string, wantStatus string, timeout time.Duration) *Job {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		j, err := store.Get(jobID)
		if err == nil && j != nil && j.Status == wantStatus {
			return j
		}
		time.Sleep(15 * time.Millisecond)
	}
	j, err := store.Get(jobID)
	t.Fatalf("timeout waiting for job %s to reach %q (last=%+v err=%v)", jobID, wantStatus, j, err)
	return nil
}

func TestMatchPreviewCache_TransparentPlayerViewMigration(t *testing.T) {
	srv, ts, store := newTestServer(t)
	now := time.Now()

	// 直接向 SQLite match_previews 写入 24h 存量旧格式缓存：player_view + 无参 hero_chase 兜底 cue + （第一视角）后缀。
	legacyHighlights := map[string]any{
		"match_id":           88001,
		"steam32_id":         10086,
		"hero_name":          "npc_dota_hero_invoker",
		"hero_cn":            "祈求者",
		"tick_rate":          30,
		"match_duration_sec": 2100,
		"clips": []map[string]any{
			{
				"id":         "clip-1",
				"type":       "skillshot_kill",
				"label":      "SKILLSHOT KILL",
				"label_cn":   "预判狙杀",
				"summary":    "超远天火盲视野狙杀莱恩（第一视角）",
				"start_tick": 1000,
				"end_tick":   1600,
				"start_sec":  33.3,
				"end_sec":    53.3,
				"score":      82,
				"tags":       []string{"long_range", "fog_blind"},
				"camera": map[string]any{
					"mode":   "player_view",
					"reason": "rule:skillshot_long_range",
					"cues": []map[string]any{
						{"at_sec": 3.2, "mode": "hero_chase"},
					},
				},
			},
		},
	}
	raw, err := json.Marshal(legacyHighlights)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().Exec(
		`INSERT INTO match_previews (match_id, steam32_id, highlights_json, replay_path, created_at, expires_at) VALUES (?, ?, ?, ?, ?, ?)`,
		88001, 10086, string(raw), "/tmp/88001.dem", now.Unix(), now.Add(24*time.Hour).Unix(),
	); err != nil {
		t.Fatalf("insert legacy match_preview: %v", err)
	}

	// 1. Store.GetValidPreview 读出即透明迁移。
	prev, err := store.GetValidPreview(88001, 10086, now)
	if err != nil || prev == nil || prev.Highlights == nil || len(prev.Highlights.Clips) != 1 {
		t.Fatalf("GetValidPreview failed: prev=%+v err=%v", prev, err)
	}
	c0 := prev.Highlights.Clips[0]
	if c0.Camera == nil || c0.Camera.Mode != analyzer.ViewModeHeroChase {
		t.Fatalf("expected migrated hero_chase camera, got %+v", c0.Camera)
	}
	if c0.Camera.Reason != "rule:skillshot_long_range" {
		t.Fatalf("expected reason preserved, got %q", c0.Camera.Reason)
	}
	if len(c0.Camera.Cues) != 0 {
		t.Fatalf("expected redundant hero_chase cue cleared, got %+v", c0.Camera.Cues)
	}
	if c0.Summary != "超远天火盲视野狙杀莱恩" {
		t.Fatalf("expected （第一视角） stripped from summary, got %q", c0.Summary)
	}

	// 2. POST /api/matches/{id}/preview 命中缓存也不再向前端透出 player_view 与 （第一视角）。
	resp, body := doJSON(t, ts, http.MethodPost, "/api/matches/88001/preview", map[string]any{
		"steam32_id": 10086,
	})
	if resp.StatusCode != http.StatusOK || body["cached"] != true {
		t.Fatalf("preview API failed: %d %+v", resp.StatusCode, body)
	}
	clips, _ := body["clips"].([]any)
	if len(clips) != 1 {
		t.Fatalf("expected 1 clip, got %+v", body)
	}
	clipMap := clips[0].(map[string]any)
	camMap := clipMap["camera"].(map[string]any)
	if camMap["mode"] != "hero_chase" {
		t.Fatalf("preview API leaked non-hero_chase mode: %+v", camMap)
	}
	if _, hasCues := camMap["cues"]; hasCues {
		t.Fatalf("preview API should omit cleared redundant cues: %+v", camMap)
	}
	if summary, _ := clipMap["summary"].(string); strings.Contains(summary, "第一视角") {
		t.Fatalf("preview API leaked （第一视角） in summary: %q", summary)
	}

	// 3. UpsertPreview 写入前也规范化（即使直接传入带 player_view 的 Highlights）。
	if err := store.UpsertPreview(88002, 10086, &analyzer.Highlights{
		MatchID:   88002,
		Steam32ID: 10086,
		Clips: []analyzer.Clip{
			{
				ID:        "clip-1",
				Summary:   "千里支援反打（第一视角）",
				StartTick: 500,
				EndTick:   900,
				Camera: &analyzer.CameraPlan{
					Mode:   analyzer.ViewModePlayerView,
					Reason: "rule:tp_countergank",
					Cues:   []analyzer.CameraCue{{AtSec: 2.0, Mode: analyzer.ViewModeHeroChase}},
				},
			},
		},
	}, "/tmp/88002.dem", now, now.Add(time.Hour)); err != nil {
		t.Fatalf("UpsertPreview: %v", err)
	}
	var storedRaw string
	if err := store.DB().QueryRow(`SELECT highlights_json FROM match_previews WHERE match_id = 88002 AND steam32_id = 10086`).Scan(&storedRaw); err != nil {
		t.Fatalf("query stored preview: %v", err)
	}
	if strings.Contains(storedRaw, "player_view") || strings.Contains(storedRaw, "第一视角") {
		t.Fatalf("UpsertPreview should normalize before persisting, got raw=%s", storedRaw)
	}

	// 4. ALLOW_PLAYER_VIEW=1 时旧缓存行原样保留 player_view、cue 与 （第一视角）。
	t.Setenv("ALLOW_PLAYER_VIEW", "1")
	prevPV, err := store.GetValidPreview(88001, 10086, now)
	if err != nil || prevPV == nil || prevPV.Highlights == nil || len(prevPV.Highlights.Clips) != 1 {
		t.Fatalf("GetValidPreview under ALLOW_PLAYER_VIEW=1 failed: %+v err=%v", prevPV, err)
	}
	pvClip := prevPV.Highlights.Clips[0]
	if pvClip.Camera == nil || pvClip.Camera.Mode != analyzer.ViewModePlayerView || len(pvClip.Camera.Cues) != 1 {
		t.Fatalf("expected player_view and cue preserved under ALLOW_PLAYER_VIEW=1, got %+v", pvClip.Camera)
	}
	if pvClip.Summary != "超远天火盲视野狙杀莱恩（第一视角）" {
		t.Fatalf("expected summary tag preserved under ALLOW_PLAYER_VIEW=1, got %q", pvClip.Summary)
	}
	_ = srv
}

func TestLegacyReadyJobClaim_MigratesAndMatchesHeroChaseMasterSignature(t *testing.T) {
	srv, ts, store := newTestServer(t)
	srv.Storage = &fakeMasterS3{}
	srv.MasterSyncEnabled = true
	srv.Metrics = obs.NewMetrics()

	// 纯 hero_chase 无 cues 期望签名（与 Python recorder.clips_signature 严格逐字节一致）。
	wantSigBytes := sha256.Sum256([]byte("clip-1|1000|1600|hero_chase"))
	wantSig := hex.EncodeToString(wantSigBytes[:])

	// 1. 构造存量纯 hero_chase（无 cues）本地母带，回归校验 ClipsSignature 与 MatchesLocalMasterTape 100% 命中不变。
	pureHeroChase := &analyzer.Highlights{
		MatchID:   89001,
		Steam32ID: 20001,
		TickRate:  30,
		Clips: []analyzer.Clip{
			{
				ID:        "clip-1",
				StartTick: 1000,
				EndTick:   1600,
				Camera:    &analyzer.CameraPlan{Mode: analyzer.ViewModeHeroChase},
			},
		},
	}
	if got := ClipsSignature(pureHeroChase); got != wantSig {
		t.Fatalf("pure hero_chase ClipsSignature mismatch: got=%s want=%s", got, wantSig)
	}
	writeFakeLocalMaster(t, store, pureHeroChase)
	if !store.MatchesLocalMasterTape(&Job{MatchID: 89001, Steam32ID: 20001, Highlights: pureHeroChase}) {
		t.Fatalf("pure hero_chase job must hit local master tape")
	}

	// 2. 在 DB 中直接注入一条存量 ready_to_render 任务，带旧 player_view + 无参 hero_chase cue + （第一视角）。
	if _, err := store.Create("job-legacy-local", 89001, 20001, DefaultTemplateID); err != nil {
		t.Fatal(err)
	}
	legacyJSON := `{"match_id":89001,"steam32_id":20001,"tick_rate":30,"clips":[{"id":"clip-1","type":"skillshot_kill","label":"SKILLSHOT KILL","summary":"盲射狙杀（第一视角）","start_tick":1000,"end_tick":1600,"start_sec":33.3,"end_sec":53.3,"camera":{"mode":"player_view","reason":"rule:skillshot_long_range","cues":[{"at_sec":2.5,"mode":"hero_chase"}]}}]}`
	if _, err := store.DB().Exec(`UPDATE jobs SET status = ?, stage = 'highlights_ready', progress = 100, highlights = ? WHERE id = ?`,
		StatusReadyToRender, legacyJSON, "job-legacy-local"); err != nil {
		t.Fatalf("inject legacy ready job: %v", err)
	}

	// 3. 通过 compose_only Worker 发起 POST /api/worker/claim：
	//    必须在 matcher 与返回前完成迁移，才能命中纯 hero_chase 本地母带，且下发给 worker 的是 hero_chase。
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/worker/claim", nil)
	req.Header.Set("X-Worker-ID", "cpu-legacy-1")
	req.Header.Set("X-Worker-Capability", WorkerCapComposeOnly)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("claim failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected compose_only to claim migrated legacy job (200), got %d", resp.StatusCode)
	}
	var claimed struct {
		JobID               string               `json:"job_id"`
		MasterExpectedReuse bool                 `json:"master_expected_reuse"`
		Highlights          *analyzer.Highlights `json:"highlights"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&claimed); err != nil {
		t.Fatalf("decode claim resp: %v", err)
	}
	if claimed.JobID != "job-legacy-local" || !claimed.MasterExpectedReuse {
		t.Fatalf("unexpected claim metadata: %+v", claimed)
	}
	if claimed.Highlights == nil || len(claimed.Highlights.Clips) != 1 {
		t.Fatalf("missing claimed highlights: %+v", claimed.Highlights)
	}
	gotClip := claimed.Highlights.Clips[0]
	if gotClip.Camera == nil || gotClip.Camera.Mode != analyzer.ViewModeHeroChase || len(gotClip.Camera.Cues) != 0 {
		t.Fatalf("worker received unmigrated camera: %+v", gotClip.Camera)
	}
	if gotClip.Summary != "盲射狙杀" {
		t.Fatalf("worker received unstripped summary: %q", gotClip.Summary)
	}
	if gotSig := ClipsSignature(claimed.Highlights); gotSig != wantSig {
		t.Fatalf("claimed highlights ClipsSignature != pure hero_chase signature: got=%s want=%s", gotSig, wantSig)
	}

	// 校验落库后的 highlights 也已完成迁移。
	afterClaim, err := store.Get("job-legacy-local")
	if err != nil || afterClaim.Highlights == nil || afterClaim.Highlights.Clips[0].Camera.Mode != analyzer.ViewModeHeroChase {
		t.Fatalf("expected persisted job highlights migrated after claim, got %+v err=%v", afterClaim, err)
	}

	// 4. 远端 master_tapes 场景：无本地母带，仅有纯 hero_chase 签名的远端 master_tapes，
	//    存量 player_view ready 任务经 compose_only claim 也能精确命中远端母带签名！
	now := time.Now().UTC()
	if _, err := store.UpsertMasterTape(MasterTape{
		MatchID:       89002,
		Steam32ID:     20002,
		HUDMode:       "clean",
		Size:          "1920x1080",
		FPS:           60,
		ClipsHash:     wantSig,
		StoragePrefix: "masters/89002_20002/" + wantSig + "/",
		ManifestJSON:  `{"schema_version":1,"clips":[{"id":"clip-1","file":"clip-01.mp4"}]}`,
		TotalBytes:    2048,
		CreatedAt:     now,
		ExpiresAt:     now.Add(24 * time.Hour),
	}); err != nil {
		t.Fatalf("UpsertMasterTape: %v", err)
	}
	if _, err := store.Create("job-legacy-remote", 89002, 20002, DefaultTemplateID); err != nil {
		t.Fatal(err)
	}
	legacyRemoteJSON := `{"match_id":89002,"steam32_id":20002,"tick_rate":30,"clips":[{"id":"clip-1","start_tick":1000,"end_tick":1600,"camera":{"mode":"player_view","reason":"rule:skillshot_long_range","cues":[{"at_sec":2.5,"mode":"hero_chase"}]}}]}`
	if _, err := store.DB().Exec(`UPDATE jobs SET status = ?, stage = 'highlights_ready', progress = 100, highlights = ? WHERE id = ?`,
		StatusReadyToRender, legacyRemoteJSON, "job-legacy-remote"); err != nil {
		t.Fatalf("inject legacy remote job: %v", err)
	}
	req2, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/worker/claim", nil)
	req2.Header.Set("X-Worker-ID", "cpu-remote-1")
	req2.Header.Set("X-Worker-Capability", WorkerCapComposeOnly)
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatalf("remote claim failed: %v", err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("expected compose_only remote hit (200), got %d", resp2.StatusCode)
	}
	var claimed2 map[string]any
	_ = json.NewDecoder(resp2.Body).Decode(&claimed2)
	rm, _ := claimed2["remote_master"].(map[string]any)
	if claimed2["job_id"] != "job-legacy-remote" || claimed2["master_expected_reuse"] != true || rm == nil || rm["clips_hash"] != wantSig {
		t.Fatalf("expected remote master hit with hero_chase hash %s, got %+v", wantSig, claimed2)
	}

	// 5. 已完成历史 done 任务只读查询（Store.Get）不篡改历史记录。
	if _, err := store.Create("job-legacy-done", 89003, 20003, DefaultTemplateID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().Exec(`UPDATE jobs SET status = ?, stage = 'rendered', progress = 100, highlights = ? WHERE id = ?`,
		StatusDone, legacyRemoteJSON, "job-legacy-done"); err != nil {
		t.Fatalf("inject legacy done job: %v", err)
	}
	doneJob, err := store.Get("job-legacy-done")
	if err != nil || doneJob.Highlights == nil || doneJob.Highlights.Clips[0].Camera.Mode != analyzer.ViewModePlayerView {
		t.Fatalf("historical done job should remain read-only untouched, got %+v err=%v", doneJob, err)
	}
}

func TestCustomClipsAPI_RejectsPlayerViewForgeryAndHonorsAllowPlayerViewFlag(t *testing.T) {
	srv, ts, store := newTestServer(t)
	writeDummyDem(t, store, 89501)
	writeDummyDem(t, store, 89502)

	// 注入可控 parseFile：直接委托 analyzer.BuildCustomClips 验证真实链路。
	srv.parseFile = func(_ string, opts analyzer.Options) (*analyzer.Highlights, error) {
		clips := analyzer.BuildCustomClips(opts.CustomClips, 30, 0)
		return &analyzer.Highlights{
			MatchID:   opts.MatchID,
			Steam32ID: opts.Steam32ID,
			HeroName:  "npc_dota_hero_invoker",
			HeroCN:    "祈求者",
			TickRate:  30,
			Clips:     clips,
		}, nil
	}

	// 1. 默认配置（ALLOW_PLAYER_VIEW 未设）：客户端伪造 "PLAYER_VIEW" + " force_mode " + 冗余 cue + （第一视角）。
	createResp, createBody := doJSON(t, ts, http.MethodPost, "/api/jobs", map[string]any{
		"match_id":    89501,
		"steam32_id":  30001,
		"template_id": DefaultTemplateID,
		"custom_clips": []map[string]any{
			{
				"start_sec": 100,
				"end_sec":   120,
				"label":     "SKILLSHOT KILL",
				"type":      "skillshot_kill",
				"summary":   "伪造强制狙杀（第一视角）",
				"camera": map[string]any{
					"mode":   "  PLAYER_VIEW ",
					"reason": " force_mode ",
					"cues": []map[string]any{
						{"at_sec": 3.0, "mode": "hero_chase"},
					},
				},
			},
		},
	})
	if createResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/jobs failed: %d %+v", createResp.StatusCode, createBody)
	}
	jobID, _ := createBody["job_id"].(string)
	if jobID == "" {
		t.Fatalf("missing job_id: %+v", createBody)
	}

	// 校验落库后的 options_json 已规范化为 hero_chase。
	readyJob := waitJobStatus(t, store, jobID, StatusReadyToRender, 3*time.Second)
	if readyJob.RenderOptions == nil || len(readyJob.RenderOptions.CustomClips) != 1 {
		t.Fatalf("missing RenderOptions.CustomClips: %+v", readyJob.RenderOptions)
	}
	optClip := readyJob.RenderOptions.CustomClips[0]
	if optClip.Camera == nil || optClip.Camera.Mode != analyzer.ViewModeHeroChase || optClip.Camera.Reason != "force_mode" || len(optClip.Camera.Cues) != 0 {
		t.Fatalf("options_json should store normalized hero_chase, got %+v", optClip.Camera)
	}
	if optClip.Summary != "伪造强制狙杀" {
		t.Fatalf("options_json summary should strip （第一视角）, got %q", optClip.Summary)
	}

	// 校验落库后的 highlights 也为 hero_chase。
	if readyJob.Highlights == nil || len(readyJob.Highlights.Clips) != 1 {
		t.Fatalf("missing ready highlights: %+v", readyJob.Highlights)
	}
	if readyJob.Highlights.Clips[0].Camera == nil || readyJob.Highlights.Clips[0].Camera.Mode != analyzer.ViewModeHeroChase {
		t.Fatalf("jobs.highlights should store hero_chase, got %+v", readyJob.Highlights.Clips[0].Camera)
	}

	// 校验 claim 下发给 worker 的 highlights 仍为 hero_chase。
	claimResp, claimBody := doJSON(t, ts, http.MethodPost, "/api/worker/claim", nil)
	if claimResp.StatusCode != http.StatusOK || claimBody["job_id"] != jobID {
		t.Fatalf("claim failed: %d %+v", claimResp.StatusCode, claimBody)
	}
	hMap := claimBody["highlights"].(map[string]any)
	cList := hMap["clips"].([]any)
	c0 := cList[0].(map[string]any)
	cam0 := c0["camera"].(map[string]any)
	if cam0["mode"] != "hero_chase" {
		t.Fatalf("worker claim leaked player_view on forged custom_clips: %+v", cam0)
	}
	if _, hasCues := cam0["cues"]; hasCues {
		t.Fatalf("worker claim should not include redundant cue: %+v", cam0)
	}
	if s, _ := c0["summary"].(string); s != "伪造强制狙杀" || strings.Contains(s, "（第一视角）") {
		t.Fatalf("worker claim leaked （第一视角）: %q", s)
	}

	// 2. 批量接口 POST /api/jobs/batch 携带伪造 player_view 同样全部落库与 claim 为 hero_chase。
	batchResp, batchBody := doJSON(t, ts, http.MethodPost, "/api/jobs/batch", map[string]any{
		"match_id":     89502,
		"steam32_id":   30002,
		"template_ids": []string{DefaultTemplateID, "combat-rush-9x16"},
		"custom_clips": []map[string]any{
			{
				"start_sec": 200,
				"end_sec":   220,
				"label":     "SKILLSHOT KILL",
				"camera": map[string]any{
					"mode":   "PLAYER_VIEW",
					"reason": " force_mode ",
				},
			},
		},
	})
	if batchResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/jobs/batch failed: %d %+v", batchResp.StatusCode, batchBody)
	}
	batchJobs, _ := batchBody["jobs"].([]any)
	if len(batchJobs) != 2 {
		t.Fatalf("expected 2 batch jobs, got %+v", batchBody)
	}
	for _, rawItem := range batchJobs {
		item := rawItem.(map[string]any)
		bjid, _ := item["job_id"].(string)
		bj := waitJobStatus(t, store, bjid, StatusReadyToRender, 3*time.Second)
		if bj.Highlights == nil || len(bj.Highlights.Clips) != 1 || bj.Highlights.Clips[0].Camera.Mode != analyzer.ViewModeHeroChase {
			t.Fatalf("batch job %s should normalize to hero_chase, got %+v", bjid, bj.Highlights)
		}
	}

	// 3. ALLOW_PLAYER_VIEW=1 时端到端向后兼容：自定义片段与存量 ready job 均保留 player_view。
	t.Setenv("ALLOW_PLAYER_VIEW", "1")
	writeDummyDem(t, store, 89503)
	pvResp, pvBody := doJSON(t, ts, http.MethodPost, "/api/jobs", map[string]any{
		"match_id":    89503,
		"steam32_id":  30003,
		"template_id": DefaultTemplateID,
		"custom_clips": []map[string]any{
			{
				"start_sec": 300,
				"end_sec":   320,
				"label":     "SKILLSHOT KILL",
				"summary":   "显式开启第一视角（第一视角）",
				"camera": map[string]any{
					"mode":   "PLAYER_VIEW",
					"reason": "rule:skillshot_long_range",
					"cues": []map[string]any{
						{"at_sec": 3.0, "mode": "hero_chase"},
					},
				},
			},
		},
	})
	if pvResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/jobs under ALLOW_PLAYER_VIEW=1 failed: %d %+v", pvResp.StatusCode, pvBody)
	}
	pvJobID, _ := pvBody["job_id"].(string)
	pvJob := waitJobStatus(t, store, pvJobID, StatusReadyToRender, 3*time.Second)
	if pvJob.Highlights == nil || len(pvJob.Highlights.Clips) != 1 || pvJob.Highlights.Clips[0].Camera == nil {
		t.Fatalf("missing pvJob highlights: %+v", pvJob.Highlights)
	}
	if pvJob.Highlights.Clips[0].Camera.Mode != analyzer.ViewModePlayerView || len(pvJob.Highlights.Clips[0].Camera.Cues) != 1 {
		t.Fatalf("ALLOW_PLAYER_VIEW=1 should preserve player_view & cue in DB, got %+v", pvJob.Highlights.Clips[0].Camera)
	}
	if pvJob.Highlights.Clips[0].Summary != "显式开启第一视角（第一视角）" {
		t.Fatalf("ALLOW_PLAYER_VIEW=1 should preserve summary tag, got %q", pvJob.Highlights.Clips[0].Summary)
	}

	// 将前面两个 batch job 清出队列后再 claim pvJobID。
	for i := 0; i < 3; i++ {
		cResp, cBody := doJSON(t, ts, http.MethodPost, "/api/worker/claim", nil)
		if cResp.StatusCode != http.StatusOK {
			t.Fatalf("claim #%d failed: %d", i, cResp.StatusCode)
		}
		if cBody["job_id"] == pvJobID {
			ch := cBody["highlights"].(map[string]any)
			cc := ch["clips"].([]any)[0].(map[string]any)
			ccam := cc["camera"].(map[string]any)
			if ccam["mode"] != "player_view" {
				t.Fatalf("ALLOW_PLAYER_VIEW=1 should dispatch player_view to worker, got %+v", ccam)
			}
			cues, _ := ccam["cues"].([]any)
			if len(cues) != 1 {
				t.Fatalf("ALLOW_PLAYER_VIEW=1 should preserve cues on claim, got %+v", ccam)
			}
			return
		}
	}
	t.Fatalf("did not claim pvJobID=%s within expected queue drain", pvJobID)
}

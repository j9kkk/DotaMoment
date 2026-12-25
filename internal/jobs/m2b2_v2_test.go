package jobs

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/j9kkk/dotamoment/internal/analyzer"
	"github.com/j9kkk/dotamoment/internal/obs"
)

func TestMasterTapeService_ProfileMismatchNodeAffinityAndEvict(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	h := &analyzer.Highlights{
		MatchID:         98001,
		Steam32ID:       40001,
		HeroSlug:        "pudge",
		TickRate:        30,
		AnalyzerVersion: "v2.0.0+test",
		Clips: []analyzer.Clip{
			{
				ID:        "clip-1",
				Type:      "triple_kill",
				Label:     "TRIPLE KILL",
				StartTick: 1000,
				EndTick:   1600,
				StartSec:  33.3,
				EndSec:    53.3,
				Score:     70,
				Camera:    &analyzer.CameraPlan{Mode: analyzer.ViewModeHeroChase, Reason: "default"},
			},
		},
	}

	// 1. Write local master tape with wrong FPS (30 instead of 60) -> Resolve MUST reject (fixes Go/Python mismatch bug!).
	dir := filepath.Join(store.ClipsDir(), masterTapeKey(98001, 40001))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "clip-01.mp4"), []byte("fake-mp4"), 0o644); err != nil {
		t.Fatal(err)
	}
	badProf := RecorderProfile{Width: 1920, Height: 1080, FPS: 30, HUDMode: "clean"}
	badManifest, _ := json.Marshal(map[string]any{
		"schema_version":        2,
		"recorder_profile":      badProf,
		"recorder_profile_hash": badProf.Hash(),
		"clips": []map[string]any{
			{"file": "clip-01.mp4", "start_tick": 1000, "end_tick": 1600, "camera": map[string]any{"mode": "hero_chase"}},
		},
	})
	if err := os.WriteFile(filepath.Join(dir, "master.json"), badManifest, 0o644); err != nil {
		t.Fatal(err)
	}

	mts := NewMasterTapeService(store, nil, "vol-sh-01")
	job := &Job{MatchID: 98001, Steam32ID: 40001, Highlights: h}
	dBad := mts.Resolve(job, "vol-sh-01", DefaultRecorderProfile())
	if dBad.Action != MasterActionRecord {
		t.Fatalf("mismatched fps=30 local master must NOT match 60fps profile, got %+v", dBad)
	}

	// 2. Write matching 1080p60 clean master.json & commit to DB on node "vol-sh-01".
	goodProf := DefaultRecorderProfile()
	sig := ComputeClipsSignature(h, goodProf)
	goodManifest, _ := json.Marshal(map[string]any{
		"schema_version":        2,
		"signature":             sig,
		"recorder_profile":      goodProf,
		"recorder_profile_hash": goodProf.Hash(),
		"clips": []map[string]any{
			{"file": "clip-01.mp4", "start_tick": 1000, "end_tick": 1600, "camera": map[string]any{"mode": "hero_chase"}},
		},
	})
	if err := os.WriteFile(filepath.Join(dir, "master.json"), goodManifest, 0o644); err != nil {
		t.Fatal(err)
	}
	snapRaw, _ := json.Marshal(h)
	if _, _, err := mts.Commit(MasterCommitInput{
		MatchID:                98001,
		Steam32ID:              40001,
		StorageBackend:         MasterBackendLocal,
		NodeID:                 "vol-sh-01",
		LocalDir:               dir,
		RecorderProfile:        goodProf,
		ClipsHash:              sig,
		ManifestJSON:           string(goodManifest),
		HighlightsSnapshotJSON: string(snapRaw),
		AnalyzerVersion:        "v2.0.0+test",
		TotalBytes:             1024,
	}); err != nil {
		t.Fatalf("Commit local master: %v", err)
	}

	// Same node -> reuse_local; different node -> record (node affinity enforced!).
	dSame := mts.Resolve(job, "vol-sh-01", goodProf)
	if dSame.Action != MasterActionReuseLocal || dSame.NodeID != "vol-sh-01" || dSame.LocalDir != dir {
		t.Fatalf("same node should get reuse_local, got %+v", dSame)
	}
	dOther := mts.Resolve(job, "gpu-remote-02", goodProf)
	if dOther.Action != MasterActionRecord {
		t.Fatalf("remote node must NOT get reuse_local for another node's local volume, got %+v", dOther)
	}

	// 3. Evict via Cleaner/MasterTapeService -> marks DB evicted AND removes dir -> Probe returns false.
	if err := mts.Evict(98001, 40001, "ttl"); err != nil {
		t.Fatalf("Evict: %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("expected evicted local dir removed, stat err=%v", err)
	}
	if probe := mts.Probe(98001, 40001); probe.Available {
		t.Fatalf("evicted master tape must not probe available: %+v", probe)
	}
	var status string
	if err := store.DB().QueryRow(`SELECT status FROM master_tapes WHERE match_id = 98001 AND steam32_id = 40001`).Scan(&status); err != nil || status != MasterStatusEvicted {
		t.Fatalf("expected master_tapes.status='evicted', got %q err=%v", status, err)
	}
}

func TestCleanerEvictsMasterTapeDBSynchronously(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	mts := store.DefaultMasterTapeService()
	h := makeSampleHighlights(98002, 40002)
	writeFakeLocalMaster(t, store, h)
	sig := ClipsSignature(h)
	if _, _, err := mts.Commit(MasterCommitInput{
		MatchID:         98002,
		Steam32ID:       40002,
		StorageBackend:  MasterBackendLocal,
		NodeID:          DefaultLocalNodeID,
		RecorderProfile: DefaultRecorderProfile(),
		ClipsHash:       sig,
		ManifestJSON:    `{"schema_version":1,"clips":[{"file":"clip-01.mp4"}]}`,
	}); err != nil {
		t.Fatal(err)
	}

	// Age the clips directory past ClipsTTL.
	dir := filepath.Join(store.ClipsDir(), masterTapeKey(98002, 40002))
	oldTime := time.Now().Add(-10 * 24 * time.Hour)
	_ = os.Chtimes(filepath.Join(dir, "timeline.json"), oldTime, oldTime)
	_ = os.Chtimes(filepath.Join(dir, "clip-01.mp4"), oldTime, oldTime)
	_ = os.Chtimes(dir, oldTime, oldTime)

	cfg := DefaultCleanupConfig()
	cfg.ClipsTTL = 7 * 24 * time.Hour
	cfg.MinFreeGiB = 0
	cleaner := NewCleaner(store, cfg)
	rep, err := cleaner.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("Cleaner.RunOnce: %v", err)
	}
	if rep.ClipsRemoved != 1 {
		t.Fatalf("expected 1 clip dir removed, got %+v", rep)
	}
	var status string
	if err := store.DB().QueryRow(`SELECT status FROM master_tapes WHERE match_id = 98002 AND steam32_id = 40002`).Scan(&status); err != nil || status != MasterStatusEvicted {
		t.Fatalf("Cleaner must mark master_tapes row evicted, got status=%q err=%v", status, err)
	}
}

func TestPreviewMasterSnapshotIsolationAndZeroReRecordRerender(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	srv := NewServer(store, func() []byte { return []byte("ok") })
	srv.TemplatesDir = filepath.Join("..", "..", "templates")
	srv.Metrics = obs.NewMetrics()
	parseCalls := 0
	srv.parseFile = func(path string, opts analyzer.Options) (*analyzer.Highlights, error) {
		parseCalls++
		return &analyzer.Highlights{
			MatchID:          opts.MatchID,
			Steam32ID:        opts.Steam32ID,
			HeroSlug:         "pudge",
			HeroName:         "npc_dota_hero_pudge",
			TickRate:         30,
			MatchDurationSec: 2100,
			AnalyzerVersion:  "v2.1.0+new_engine",
			Clips: []analyzer.Clip{
				{ID: "clip-1", Type: "rampage", Label: "RAMPAGE", StartTick: 9000, EndTick: 9600, StartSec: 300, EndSec: 320, Score: 100},
			},
		}, nil
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Seed an active local master tape with a snapshot from an older analyzer version (NO .dem file on disk!).
	oldHighlights := &analyzer.Highlights{
		MatchID:          98003,
		Steam32ID:        40003,
		HeroID:           14,
		HeroSlug:         "pudge",
		HeroName:         "npc_dota_hero_pudge",
		HeroCN:           "帕吉",
		TickRate:         30,
		MatchDurationSec: 2100,
		AnalyzerVersion:  "v1.9.0+old_engine",
		Clips: []analyzer.Clip{
			{
				ID:        "clip-1",
				Type:      "triple_kill",
				Label:     "TRIPLE KILL",
				StartTick: 3000,
				EndTick:   3600,
				StartSec:  100,
				EndSec:    120,
				Score:     75,
				Camera:    &analyzer.CameraPlan{Mode: analyzer.ViewModeHeroChase, Reason: "default"},
			},
		},
	}
	writeFakeLocalMaster(t, store, oldHighlights)
	sig := ClipsSignature(oldHighlights)
	snapRaw, _ := json.Marshal(oldHighlights)
	if _, _, err := srv.MasterTapes().Commit(MasterCommitInput{
		MatchID:                98003,
		Steam32ID:              40003,
		StorageBackend:         MasterBackendLocal,
		NodeID:                 DefaultLocalNodeID,
		RecorderProfile:        DefaultRecorderProfile(),
		ClipsHash:              sig,
		ManifestJSON:           `{"schema_version":1,"clips":[{"file":"clip-01.mp4"}]}`,
		HighlightsSnapshotJSON: string(snapRaw),
		AnalyzerVersion:        "v1.9.0+old_engine",
	}); err != nil {
		t.Fatal(err)
	}

	// 1. POST /api/matches/98003/preview (force=false) MUST return master snapshot without running analyzer!
	resp, got := doJSON(t, ts, http.MethodPost, "/api/matches/98003/preview", map[string]any{
		"steam32_id": 40003,
		"force":      false,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("preview expected 200, got %d: %v", resp.StatusCode, got)
	}
	previewAnalysisID, _ := got["analysis_id"].(string)
	if got["source"] != AnalysisSourceMaster || got["analyzer_version"] != "v1.9.0+old_engine" || got["has_master_tape"] != true || previewAnalysisID == "" {
		t.Fatalf("preview should return locked master snapshot with analysis_id, got %+v", got)
	}
	// Second preview call MUST be idempotent: same analysis_id, zero duplicate rows in analyses, backfilled on master_tapes.
	resp2, got2 := doJSON(t, ts, http.MethodPost, "/api/matches/98003/preview", map[string]any{
		"steam32_id": 40003,
		"force":      false,
	})
	if resp2.StatusCode != http.StatusOK || got2["analysis_id"] != previewAnalysisID {
		t.Fatalf("repeated preview must reuse same analysis_id=%q, got %d %+v", previewAnalysisID, resp2.StatusCode, got2)
	}
	var anCount int
	if err := store.DB().QueryRow(`SELECT COUNT(*) FROM analyses WHERE match_id = 98003 AND steam32_id = 40003`).Scan(&anCount); err != nil || anCount != 1 {
		t.Fatalf("expected exactly 1 analyses row after repeated preview, got %d err=%v", anCount, err)
	}
	if parseCalls != 0 {
		t.Fatalf("preview with active master snapshot must not invoke analyzer, parseCalls=%d", parseCalls)
	}
	// Verify LookupPreviewMeta works seamlessly (match_previews upserted with MatchDurationSec).
	meta, ok := store.LookupPreviewMeta(98003, 40003)
	if !ok || meta.MatchDurationSec != 2100 {
		t.Fatalf("expected match_previews populated from master snapshot, got %+v ok=%v", meta, ok)
	}

	// 2. Re-render with a DIFFERENT template -> reuses EXACT SAME analysis_id & hits reuse_local (0 re-record, 0 analyzer calls)!
	if _, err := store.Create("job-rerender", 98003, 40003, "combat-rush-9x16"); err != nil {
		t.Fatal(err)
	}
	srv.analyzeWithForce("job-rerender", 98003, 40003, nil, false)
	if parseCalls != 0 {
		t.Fatalf("template re-render should reuse master snapshot without analyzer, parseCalls=%d", parseCalls)
	}
	cResp, cBody := doJSON(t, ts, http.MethodPost, "/api/worker/claim", map[string]any{
		"worker_id":        "gpu-local-1",
		"node_id":          DefaultLocalNodeID,
		"protocol_version": 2,
		"capabilities":     []string{"record", "compose"},
		"features":         []string{"segmenter.standard", "segmenter.montage"},
	})
	if cResp.StatusCode != http.StatusOK {
		t.Fatalf("claim expected 200, got %d: %v", cResp.StatusCode, cBody)
	}
	if cBody["analysis_id"] != previewAnalysisID {
		t.Fatalf("re-render job must share preview analysis_id=%q, got %v", previewAnalysisID, cBody["analysis_id"])
	}
	masterObj, _ := cBody["master"].(map[string]any)
	if masterObj == nil || masterObj["action"] != MasterActionReuseLocal || masterObj["signature"] != sig {
		t.Fatalf("re-render with different template must hit reuse_local with same signature, got %+v", masterObj)
	}
}

func TestClaimV2HandshakeFeaturesAndD06QuoteMissAbsorption(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	// Create a temporary templates dir with one standard template and one template requiring effect.lut3d + event.kill_counter.
	tplDir := t.TempDir()
	writeTemplateYAML(t, tplDir, "basic-16x9", `spec_version: 2
id: basic-16x9
name: "基础模板"
description: "基础"
tier: free
extra_credits: 0
status: ga
is_default: true
canvas: { width: 1920, height: 1080, fps: 60 }
layout: { mode: fit, crop_width_ratio: 1.0, blur_sigma: 0, fg_y_ratio: 0.5 }
transition: { type: fade, duration_sec: 0.3 }
badge: { enabled: true, position: top_left, margin_x: 40, margin_y: 40, accent_color: "#f59e0b" }
editing: { mode: none, preset: none }
`)
	if err := os.MkdirAll(filepath.Join(tplDir, "_assets", "luts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tplDir, "_assets", "luts", "cyber.cube"), []byte("TITLE \"cyber\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeTemplateYAML(t, tplDir, "lut-event-16x9", `spec_version: 2
id: lut-event-16x9
name: "特效模板"
description: "LUT + Event"
tier: free
extra_credits: 0
status: ga
is_default: false
canvas: { width: 1920, height: 1080, fps: 60 }
layout: { mode: fit, crop_width_ratio: 1.0, blur_sigma: 0, fg_y_ratio: 0.5 }
transition: { type: fade, duration_sec: 0.3 }
badge: { enabled: true, position: top_left, margin_x: 40, margin_y: 40, accent_color: "#f59e0b" }
editing: { mode: montage, preset: cinema_montage }
effects: { lut_file: "cyber.cube" }
events:
  - plugin: kill_counter
    params:
      trigger: multikill
`)

	srv := NewServer(store, func() []byte { return []byte("ok") })
	srv.TemplatesDir = tplDir
	if _, serr := srv.templateSnapshot(); serr != nil {
		t.Fatalf("load test templates dir: %v", serr)
	}
	srv.Metrics = obs.NewMetrics()
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Seed job requiring lut3d + kill_counter, AND marked reuse_quoted=true (simulating D-06 quote-miss).
	h := makeSampleHighlights(98004, 40004)
	if _, err := store.CreateWithBillingTx(CreateParams{
		ID:          "job-lut",
		MatchID:     98004,
		Steam32ID:   40004,
		TemplateID:  "lut-event-16x9",
		CostCredits: 3,
		ReuseQuoted: true,
	}, nil); err != nil {
		t.Fatal(err)
	}
	if err := store.SetReadyToRender("job-lut", h, store.DemPath(98004)); err != nil {
		t.Fatal(err)
	}

	// 1. Outdated protocol_version=1, explicit protocol_version=0, and conflicting header -> HTTP 426 Upgrade Required!
	resp426, body426 := doJSON(t, ts, http.MethodPost, "/api/worker/claim", map[string]any{
		"worker_id":        "old-worker",
		"protocol_version": 1,
	})
	if resp426.StatusCode != http.StatusUpgradeRequired || body426["code"] != "UPGRADE_REQUIRED" {
		t.Fatalf("expected 426 Upgrade Required for protocol_version=1, got %d %+v", resp426.StatusCode, body426)
	}
	resp426Zero, _ := doJSON(t, ts, http.MethodPost, "/api/worker/claim", map[string]any{
		"worker_id":        "zero-worker",
		"protocol_version": 0,
	})
	if resp426Zero.StatusCode != http.StatusUpgradeRequired {
		t.Fatalf("expected 426 Upgrade Required for explicit protocol_version=0, got %d", resp426Zero.StatusCode)
	}
	reqConflict, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/worker/claim", bytes.NewBufferString(`{"worker_id":"conflict-w","protocol_version":2}`))
	reqConflict.Header.Set("X-Worker-Protocol-Version", "1")
	respConflict, err := http.DefaultClient.Do(reqConflict)
	if err != nil {
		t.Fatal(err)
	}
	respConflict.Body.Close()
	if respConflict.StatusCode != http.StatusUpgradeRequired {
		t.Fatalf("expected 426 Upgrade Required for conflicting header protocol_version=1, got %d", respConflict.StatusCode)
	}

	// 2. Worker lacking effect.lut3d / event.kill_counter -> 204 No Content (must NOT silently degrade!).
	reqOldFeat, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/worker/claim", bytes.NewBufferString(`{
		"worker_id": "worker-basic",
		"node_id": "local",
		"protocol_version": 2,
		"capabilities": ["record", "compose"],
		"features": ["segmenter.standard", "segmenter.montage"]
	}`))
	respNoCap, err := http.DefaultClient.Do(reqOldFeat)
	if err != nil {
		t.Fatal(err)
	}
	respNoCap.Body.Close()
	if respNoCap.StatusCode != http.StatusNoContent {
		t.Fatalf("worker missing required_features must get 204, got %d", respNoCap.StatusCode)
	}

	// 3. Capable worker claims job-lut -> 200 OK, D-06 quote-miss absorbed & counted, user cost_credits unchanged!
	respOK, bodyOK := doJSON(t, ts, http.MethodPost, "/api/worker/claim", map[string]any{
		"worker_id":        "worker-v2",
		"node_id":          "local",
		"protocol_version": 2,
		"capabilities":     []string{"record", "compose"},
		"features":         []string{"segmenter.standard", "segmenter.montage", "effect.lut3d", "event.kill_counter"},
	})
	if respOK.StatusCode != http.StatusOK {
		t.Fatalf("capable worker expected 200, got %d %+v", respOK.StatusCode, bodyOK)
	}
	if bodyOK["protocol_version"].(float64) != 2 || bodyOK["job_id"] != "job-lut" {
		t.Fatalf("unexpected claim v2 response: %+v", bodyOK)
	}
	masterObj, _ := bodyOK["master"].(map[string]any)
	if masterObj == nil || masterObj["action"] != MasterActionRecord {
		t.Fatalf("expected master.action=record after tape missing, got %+v", masterObj)
	}
	// Verify D-06 metric recorded and cost_credits NOT increased.
	jAfter, _ := store.Get("job-lut")
	if jAfter.CostCredits != 3 || !jAfter.ReuseQuoted {
		t.Fatalf("D-06 violated: job cost_credits must stay 3, got %+v", jAfter)
	}
	var mBuf bytes.Buffer
	_ = srv.Metrics.WritePrometheus(&mBuf)
	if !bytes.Contains(mBuf.Bytes(), []byte(`dotamoment_master_tape_events_total{result="quoted_reuse_missed"} 1`)) {
		t.Fatalf("expected quoted_reuse_missed metric incremented, got:\n%s", mBuf.String())
	}
}

func TestClaimPayloadV2_AllActionsContract(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	srv := NewServer(store, func() []byte { return []byte("ok") })
	srv.TemplatesDir = filepath.Join("..", "..", "templates")
	srv.Storage = &fakeMasterS3{}
	srv.MasterSyncEnabled = true
	srv.LocalNodeID = "vol-sh-01"
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	win := true
	makeHL := func(matchID, steamID int64) *analyzer.Highlights {
		return &analyzer.Highlights{
			MatchID:          matchID,
			Steam32ID:        steamID,
			PlayerSlot:       128,
			HeroID:           14,
			HeroSlug:         "pudge",
			HeroName:         "npc_dota_hero_pudge",
			GameMode:         22,
			LobbyType:        7,
			TickRate:         30,
			GameStartTick:    1200,
			MatchDurationSec: 2100,
			KDA:              &analyzer.KDAStats{Kills: 12, Deaths: 0, Assists: 15},
			Win:              &win,
			RoleProfile:      &analyzer.RoleProfile{Early: analyzer.RoleSupport, Late: analyzer.RoleSupport, Arc: analyzer.RoleArcSteadySupport, Confidence: 0.85},
			AnalyzerVersion:  analyzer.AnalyzerVersion(),
			Clips: []analyzer.Clip{
				{
					ID:        "clip-1",
					Type:      "triple_kill",
					Label:     "TRIPLE KILL",
					Summary:   "三杀",
					StartTick: 3000,
					EndTick:   3600,
					StartSec:  100.0,
					EndSec:    120.0,
					Score:     80,
					Tags:      []string{"multikill", "triple_kill"},
					Camera:    &analyzer.CameraPlan{Mode: analyzer.ViewModeHeroChase, Reason: "default"},
				},
			},
		}
	}

	// Case 1: reuse_local
	hLocal := makeHL(99001, 50001)
	writeFakeLocalMaster(t, store, hLocal)
	if _, err := store.Create("job-c1", 99001, 50001, "cinema-combat-16x9"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetReadyToRender("job-c1", hLocal, store.DemPath(99001)); err != nil {
		t.Fatal(err)
	}

	// Case 2: reuse_s3
	hS3 := makeHL(99002, 50002)
	sigS3 := ClipsSignature(hS3)
	if _, _, err := srv.MasterTapes().Commit(MasterCommitInput{
		MatchID:         99002,
		Steam32ID:       50002,
		StorageBackend:  MasterBackendS3,
		RecorderProfile: DefaultRecorderProfile(),
		ClipsHash:       sigS3,
		StoragePrefix:   "masters/99002_50002/" + sigS3 + "/",
		ManifestJSON:    `{"schema_version":2,"clips":[{"file":"clip-01.mp4"}]}`,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Create("job-c2", 99002, 50002, "combat-rush-9x16"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetReadyToRender("job-c2", hS3, store.DemPath(99002)); err != nil {
		t.Fatal(err)
	}

	// Case 3: record
	hRec := makeHL(99003, 50003)
	if _, err := store.Create("job-c3", 99003, 50003, "vertical-hype-9x16"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetReadyToRender("job-c3", hRec, store.DemPath(99003)); err != nil {
		t.Fatal(err)
	}

	dumpDir := os.Getenv("CLAIM_V2_DUMP_DIR")
	wantActions := []struct {
		name   string
		action string
	}{
		{"reuse_local", MasterActionReuseLocal},
		{"reuse_s3", MasterActionReuseS3},
		{"record", MasterActionRecord},
	}

	for _, tc := range wantActions {
		reqBody, _ := json.Marshal(map[string]any{
			"worker_id":        "gpu-schema-test",
			"node_id":          "vol-sh-01",
			"protocol_version": 2,
			"capabilities":     []string{"record", "compose"},
			"features":         []string{"segmenter.standard", "segmenter.montage"},
		})
		resp, err := http.Post(ts.URL+"/api/worker/claim", "application/json", bytes.NewReader(reqBody))
		if err != nil {
			t.Fatalf("%s claim err: %v", tc.name, err)
		}
		var raw bytes.Buffer
		_, _ = raw.ReadFrom(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s expected 200, got %d: %s", tc.name, resp.StatusCode, raw.String())
		}
		var parsed ClaimPayloadV2
		if err := json.Unmarshal(raw.Bytes(), &parsed); err != nil {
			t.Fatalf("%s unmarshal ClaimPayloadV2: %v", tc.name, err)
		}
		if parsed.ProtocolVersion != 2 || parsed.Master.Action != tc.action {
			t.Fatalf("%s got action=%q want %q", tc.name, parsed.Master.Action, tc.action)
		}
		if dumpDir != "" {
			if err := os.MkdirAll(dumpDir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dumpDir, tc.name+".json"), raw.Bytes(), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestMultiVersionS3MasterCoexistenceAndCameraModes(t *testing.T) {
	// 1. Camera modes: directed and free must NOT collapse to hero_chase in signature!
	makeCamHL := func(mode analyzer.ViewMode) *analyzer.Highlights {
		return &analyzer.Highlights{
			MatchID:   99100,
			Steam32ID: 50100,
			Clips: []analyzer.Clip{
				{ID: "clip-1", StartTick: 1000, EndTick: 1600, Camera: &analyzer.CameraPlan{Mode: mode}},
			},
		}
	}
	sigHero := ClipsSignature(makeCamHL(analyzer.ViewModeHeroChase))
	sigDirected := ClipsSignature(makeCamHL(analyzer.ViewModeDirected))
	sigFree := ClipsSignature(makeCamHL(analyzer.ViewModeFree))
	if sigHero == sigDirected || sigHero == sigFree || sigDirected == sigFree {
		t.Fatalf("distinct camera modes must produce distinct signatures: hero=%s directed=%s free=%s", sigHero, sigDirected, sigFree)
	}

	// 2. Multi-version S3 coexistence: committing version B must NOT delete version A S3 objects,
	//    compose_only can still claim a job matching older version A, and presign-download?signature=sigA returns version A.
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	fakeS3 := &fakeMasterS3{}
	srv := NewServer(store, func() []byte { return []byte("ok") })
	srv.Storage = fakeS3
	srv.MasterSyncEnabled = true
	srv.TemplatesDir = filepath.Join("..", "..", "templates")
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	hlA := &analyzer.Highlights{
		MatchID:   99200,
		Steam32ID: 50200,
		HeroSlug:  "pudge",
		TickRate:  30,
		Clips:     []analyzer.Clip{{ID: "clip-1", Type: "triple_kill", Label: "TRIPLE KILL", StartTick: 1000, EndTick: 1600, StartSec: 33, EndSec: 53, Camera: &analyzer.CameraPlan{Mode: analyzer.ViewModeHeroChase}}},
	}
	hlB := &analyzer.Highlights{
		MatchID:   99200,
		Steam32ID: 50200,
		HeroSlug:  "pudge",
		TickRate:  30,
		Clips:     []analyzer.Clip{{ID: "clip-1", Type: "rampage", Label: "RAMPAGE", StartTick: 5000, EndTick: 5800, StartSec: 166, EndSec: 193, Camera: &analyzer.CameraPlan{Mode: analyzer.ViewModeHeroChase}}},
	}
	sigA := ClipsSignature(hlA)
	sigB := ClipsSignature(hlB)

	commitS3 := func(sig string) {
		body := map[string]any{
			"match_id":        99200,
			"steam32_id":      50200,
			"storage_backend": MasterBackendS3,
			"hud_mode":        "clean",
			"size":            "1920x1080",
			"fps":             60,
			"signature":       sig,
			"storage_prefix":  "masters/99200_50200/" + sig + "/",
			"manifest":        map[string]any{"schema_version": 2, "clips": []map[string]any{{"file": "clip-01.mp4"}}},
		}
		resp, res := doJSON(t, ts, http.MethodPost, "/api/worker/masters/commit", body)
		if resp.StatusCode != http.StatusOK || res["ok"] != true {
			t.Fatalf("commit %s failed: %d %+v", sig, resp.StatusCode, res)
		}
	}
	commitS3(sigA)
	commitS3(sigB)

	if len(fakeS3.deleted) != 0 {
		t.Fatalf("coexisting S3 master commit must NOT delete older active version objects, deleted=%v", fakeS3.deleted)
	}

	// Enqueue a job matching older version A; compose_only MUST claim it with reuse_s3 + ?signature=sigA!
	if _, err := store.Create("job-s3-oldver", 99200, 50200, "cinema-combat-16x9"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetReadyToRender("job-s3-oldver", hlA, store.DemPath(99200)); err != nil {
		t.Fatal(err)
	}
	cResp, cBody := doJSON(t, ts, http.MethodPost, "/api/worker/claim", map[string]any{
		"worker_id":        "cpu-multi-1",
		"node_id":          "remote-cpu-node",
		"protocol_version": 2,
		"capabilities":     []string{"compose"},
		"features":         []string{"segmenter.standard", "segmenter.montage"},
	})
	if cResp.StatusCode != http.StatusOK || cBody["job_id"] != "job-s3-oldver" {
		t.Fatalf("compose_only must claim job matching coexisting older S3 signature A, got %d %+v", cResp.StatusCode, cBody)
	}
	masterObj, _ := cBody["master"].(map[string]any)
	wantRemoteURL := "/api/worker/masters/99200/50200/presign-download?signature=" + sigA
	if masterObj == nil || masterObj["action"] != MasterActionReuseS3 || masterObj["remote_url"] != wantRemoteURL {
		t.Fatalf("expected reuse_s3 with signature-qualified remote_url=%q, got %+v", wantRemoteURL, masterObj)
	}

	// Fetch presign-download using the exact remote_url -> MUST return version A's storage_prefix, not B's!
	dlResp, dlBody := doJSON(t, ts, http.MethodGet, wantRemoteURL, nil)
	if dlResp.StatusCode != http.StatusOK || dlBody["available"] != true || dlBody["signature"] != sigA || dlBody["storage_prefix"] != "masters/99200_50200/"+sigA+"/" {
		t.Fatalf("presign-download?signature=sigA returned wrong version: %d %+v", dlResp.StatusCode, dlBody)
	}
}

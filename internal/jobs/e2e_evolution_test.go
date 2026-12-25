package jobs

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"

	"github.com/j9kkk/dotamoment/internal/analyzer"
	"github.com/j9kkk/dotamoment/internal/auth"
	"github.com/j9kkk/dotamoment/internal/billing"
	"github.com/j9kkk/dotamoment/internal/catalog"
	"github.com/j9kkk/dotamoment/internal/obs"
	"github.com/j9kkk/dotamoment/internal/templatespec"
)

// TestM5_E2E_1_ZeroCodeNewHero verifies that adding a brand-new hero ("cosmic_bard"),
// ability, variant, and GA hero_rule solely via catalog YAML enables catalog lookup,
// JSON export, O(1) HeroDetector routing, and Clip.Variant propagation with zero Go code edits.
func TestM5_E2E_1_ZeroCodeNewHero(t *testing.T) {
	dataDir := filepath.Join("..", "..", "internal", "catalog", "data")
	entries, err := os.ReadDir(dataDir)
	if err != nil {
		t.Fatalf("read catalog data dir: %v", err)
	}
	fsys := fstest.MapFS{}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dataDir, e.Name()))
		if err != nil {
			t.Fatalf("read %s: %v", e.Name(), err)
		}
		switch e.Name() {
		case "heroes.yaml":
			raw = append(raw, []byte("\n- id: 999\n  slug: cosmic_bard\n  npc: npc_dota_hero_cosmic_bard\n  cn: \"星界吟游诗人\"\n")...)
		case "abilities.yaml":
			raw = bytes.Replace(raw, []byte("\nabilities:\n"), []byte("\nabilities:\n- name: cosmic_bard_star_hymn\n  cn: \"星海颂歌\"\n  traits: [ultimate, big_teamfight]\n"), 1)
		case "variants.yaml":
			raw = append(raw, []byte("\n  - id: cosmic_bard_symphony\n    hero_slug: cosmic_bard\n    parent_scene: big_ultimate\n    label: \"STAR SYMPHONY\"\n    label_cn: \"星海终章\"\n    badge_color: \"#38bdf8\"\n    status: ga\n")...)
		case "hero_rules.yaml":
			raw = append(raw, []byte("\n  - id: cosmic_bard_symphony_rule\n    hero_slug: cosmic_bard\n    variant_id: cosmic_bard_symphony\n    parent_scene: big_ultimate\n    constructor: aoe_impact\n    status: ga\n    score_bonus: 9\n    params:\n      abilities: [cosmic_bard_star_hymn]\n      window_sec: 6.0\n      min_targets: 3\n      require_team_kills: 2\n")...)
		}
		fsys[e.Name()] = &fstest.MapFile{Data: raw}
	}

	cat, err := catalog.LoadFromFS(fsys)
	if err != nil {
		t.Fatalf("LoadFromFS with new hero failed: %v", err)
	}
	if cn := cat.HeroCN("npc_dota_hero_cosmic_bard"); cn != "星界吟游诗人" {
		t.Fatalf("expected HeroCN=星界吟游诗人, got %q", cn)
	}
	if slug := cat.HeroIDToSlug(999); slug != "cosmic_bard" {
		t.Fatalf("expected HeroIDToSlug(999)=cosmic_bard, got %q", slug)
	}
	if abCN := cat.AbilityCN("cosmic_bard_star_hymn"); abCN != "星海颂歌" {
		t.Fatalf("expected AbilityCN=星海颂歌, got %q", abCN)
	}
	expBytes, err := cat.MarshalExportJSON()
	if err != nil {
		t.Fatalf("MarshalExportJSON: %v", err)
	}
	var exported catalog.ExportPayload
	if err := json.Unmarshal(expBytes, &exported); err != nil {
		t.Fatalf("unmarshal export: %v", err)
	}
	wantHeroCount := len(catalog.Default().Heroes()) + 1
	if len(exported.Heroes) != wantHeroCount {
		t.Fatalf("expected %d heroes in export (baseline+1), got %d", wantHeroCount, len(exported.Heroes))
	}

	// Build O(1) HeroDetector directly from the new YAML rule and run analyzer Engine.
	rules := cat.HeroRulesForHero("cosmic_bard")
	if len(rules) != 1 {
		t.Fatalf("expected 1 rule for cosmic_bard, got %d", len(rules))
	}
	det, err := analyzer.BuildHeroDetector(rules[0])
	if err != nil {
		t.Fatalf("BuildHeroDetector: %v", err)
	}
	reg := analyzer.NewRegistry()
	reg.RegisterHeroDetector(det)
	eng := analyzer.NewEngine(reg, analyzer.DefaultEngineConfig())

	tl := &analyzer.MatchTimeline{
		MatchID:     950001,
		TickRate:    30,
		DurationSec: 1800,
		Target:      &analyzer.Player{Index: 0, Slot: 0, Steam32: 50001, Team: analyzer.TeamRadiant, HeroNPC: "npc_dota_hero_cosmic_bard"},
		Players: map[int]*analyzer.Player{
			0: {Index: 0, Slot: 0, Steam32: 50001, Team: analyzer.TeamRadiant, HeroNPC: "npc_dota_hero_cosmic_bard"},
			5: {Index: 5, Slot: 128, Steam32: 60001, Team: analyzer.TeamDire, HeroNPC: "npc_dota_hero_lion"},
			6: {Index: 6, Slot: 129, Steam32: 60002, Team: analyzer.TeamDire, HeroNPC: "npc_dota_hero_lina"},
			7: {Index: 7, Slot: 130, Steam32: 60003, Team: analyzer.TeamDire, HeroNPC: "npc_dota_hero_sven"},
		},
		Casts: []analyzer.CastRecord{
			{Sec: 600, Caster: "npc_dota_hero_cosmic_bard", Ability: "cosmic_bard_star_hymn", IsUltimate: true},
		},
		Modifiers: []analyzer.ModifierRecord{
			{Sec: 600.2, Caster: "npc_dota_hero_cosmic_bard", Target: "npc_dota_hero_lion", Ability: "cosmic_bard_star_hymn", IsStun: true, IsUltimate: true},
			{Sec: 600.2, Caster: "npc_dota_hero_cosmic_bard", Target: "npc_dota_hero_lina", Ability: "cosmic_bard_star_hymn", IsStun: true, IsUltimate: true},
			{Sec: 600.2, Caster: "npc_dota_hero_cosmic_bard", Target: "npc_dota_hero_sven", Ability: "cosmic_bard_star_hymn", IsStun: true, IsUltimate: true},
		},
		Deaths: []analyzer.DeathRecord{
			{Sec: 602.5, Victim: "npc_dota_hero_lion", Attacker: "npc_dota_hero_cosmic_bard", TargetParticipated: true, TargetKilled: true},
			{Sec: 603.5, Victim: "npc_dota_hero_lina", Attacker: "npc_dota_hero_cosmic_bard", TargetParticipated: true, TargetKilled: true},
		},
	}
	tl.Finalize()

	clips := eng.Analyze(tl)
	if len(clips) != 1 || clips[0].Variant != "cosmic_bard_symphony" || clips[0].Type != analyzer.TypeBigUltimate {
		t.Fatalf("expected 1 big_ultimate clip with variant=cosmic_bard_symphony, got %+v", clips)
	}
}

// TestM5_E2E_2_ZeroCodeNewTemplateAndSHA256Assets verifies that adding a new YAML template
// extending _bases/landscape-16x9.yaml is automatically exposed via GET /api/templates, quoted by billing,
// delivered as a resolved Claim v2 snapshot, and its LUT asset is served by SHA-256.
func TestM5_E2E_2_ZeroCodeNewTemplateAndSHA256Assets(t *testing.T) {
	tplDir := t.TempDir()
	repoTplDir := filepath.Join("..", "..", "templates")
	copyFile := func(src, dst string) {
		t.Helper()
		b, err := os.ReadFile(src)
		if err != nil {
			t.Fatalf("read %s: %v", src, err)
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dst, err)
		}
		if err := os.WriteFile(dst, b, 0o644); err != nil {
			t.Fatalf("write %s: %v", dst, err)
		}
	}
	copyFile(filepath.Join(repoTplDir, "_bases", "landscape-16x9.yaml"), filepath.Join(tplDir, "_bases", "landscape-16x9.yaml"))
	if err := os.WriteFile(filepath.Join(tplDir, "_index.yaml"), []byte("bgm_catalog: []\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	lutContent := []byte("TITLE \"cyber_neon\"\nLUT_3D_SIZE 2\n0 0 0\n1 0 0\n0 1 0\n1 1 0\n0 0 1\n1 0 1\n0 1 1\n1 1 1\n")
	lutSum := sha256.Sum256(lutContent)
	lutSHA := hex.EncodeToString(lutSum[:])
	if err := os.MkdirAll(filepath.Join(tplDir, "_assets", "luts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tplDir, "_assets", "luts", "cyber_neon.cube"), lutContent, 0o644); err != nil {
		t.Fatal(err)
	}

	writeTemplateYAML(t, tplDir, "custom-cyber-16x9", `spec_version: 2
extends: landscape-16x9
id: custom-cyber-16x9
name: "赛博霓虹 (16:9)"
description: "零代码扩展测试模板"
tier: premium
extra_credits: 4
status: ga
is_default: true
transition:
  type: fade
  duration_sec: 0.3
badge:
  enabled: true
  position: top_left
  margin_x: 40
  margin_y: 40
  accent_color: "#22d3ee"
editing:
  mode: montage
  preset: cinema_montage
effects:
  lut_file: "cyber_neon.cube"
  hero_theme_inject: true
`)

	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	srv := NewServer(store, func() []byte { return []byte("ok") })
	srv.TemplatesDir = tplDir
	srv.WorkerToken = "e2e-worker-secret"
	srv.Metrics = obs.NewMetrics()

	// Wire billing PolicyEngine using the production srv.WirePolicyTemplates(pe) path.
	reg := templatespec.NewRegistry(tplDir)
	if _, err := reg.Snapshot(); err != nil {
		t.Fatalf("templatespec.Registry.Snapshot failed: %v", err)
	}
	pe := billing.NewPolicyEngine(billing.DefaultPricingConfig())
	srv.WirePolicyTemplates(pe)
	dec := pe.EvaluatePolicy(billing.PolicyInput{
		AuthEnabled: true,
		Identity:    auth.Identity{Authenticated: true, User: &auth.User{ID: "u-e2e", Role: auth.RoleUser}},
		Balance:     100,
		TemplateID:  "custom-cyber-16x9",
		Quality:     "social",
	})
	wantCredits := billing.DefaultPricingConfig().BaseRenderCredits + 4
	if !dec.Allowed || dec.CostCredits != wantCredits {
		t.Fatalf("expected dynamic premium pricing base+4=%d, got %+v", wantCredits, dec)
	}

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. GET /api/templates auto-discovers custom-cyber-16x9.
	resp, body := doJSON(t, ts, http.MethodGet, "/api/templates", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/templates status=%d body=%v", resp.StatusCode, body)
	}
	tpls, _ := body["templates"].([]any)
	if len(tpls) != 1 {
		t.Fatalf("expected 1 template, got %d: %v", len(tpls), tpls)
	}
	tpl0 := tpls[0].(map[string]any)
	if tpl0["id"] != "custom-cyber-16x9" || tpl0["tier"] != "premium" {
		t.Fatalf("unexpected template summary: %+v", tpl0)
	}

	// 2. Create ready job and claim via worker v2 handshake -> gets resolved snapshot + asset_manifest.
	if _, err := store.Create("job-e2e-tpl", 950002, 50002, "custom-cyber-16x9"); err != nil {
		t.Fatal(err)
	}
	h := makeSampleHighlights(950002, 50002)
	if err := store.SetReadyToRender("job-e2e-tpl", h, store.DemPath(950002)); err != nil {
		t.Fatal(err)
	}
	reqBody, _ := json.Marshal(map[string]any{
		"worker_id":        "gpu-remote-01",
		"node_id":          "gpu-remote-01",
		"protocol_version": 2,
		"capabilities":     []string{"record", "compose"},
		"features":         []string{"segmenter.standard", "segmenter.montage", "effect.lut3d", "effect.hero_theme_inject"},
	})
	cReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/worker/claim", bytes.NewReader(reqBody))
	cReq.Header.Set("Content-Type", "application/json")
	cReq.Header.Set("Authorization", "Bearer e2e-worker-secret")
	cResp, err := http.DefaultClient.Do(cReq)
	if err != nil {
		t.Fatal(err)
	}
	defer cResp.Body.Close()
	if cResp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(cResp.Body)
		t.Fatalf("claim expected 200, got %d: %s", cResp.StatusCode, string(b))
	}
	var claimPayload map[string]any
	if err := json.NewDecoder(cResp.Body).Decode(&claimPayload); err != nil {
		t.Fatal(err)
	}
	snapObj, _ := claimPayload["template_snapshot"].(map[string]any)
	if snapObj == nil || snapObj["id"] != "custom-cyber-16x9" {
		t.Fatalf("expected resolved template_snapshot for custom-cyber-16x9, got %+v", snapObj)
	}
	// Verify snapshot.assets[] actually lists lutSHA (closing snapshot -> SHA-256 fetch chain).
	rawAssets, _ := snapObj["assets"].([]any)
	foundLUTInSnapshot := false
	for _, item := range rawAssets {
		if m, ok := item.(map[string]any); ok && m["sha256"] == lutSHA {
			foundLUTInSnapshot = true
			break
		}
	}
	if !foundLUTInSnapshot {
		t.Fatalf("expected lutSHA %s in template_snapshot.assets, got %+v", lutSHA, rawAssets)
	}

	// 3. Remote worker fetches LUT asset by content SHA-256 via authenticated endpoint.
	aReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/worker/assets/sha256/"+lutSHA, nil)
	aReq.Header.Set("Authorization", "Bearer e2e-worker-secret")
	aResp, err := http.DefaultClient.Do(aReq)
	if err != nil {
		t.Fatal(err)
	}
	defer aResp.Body.Close()
	if aResp.StatusCode != http.StatusOK {
		t.Fatalf("asset fetch expected 200, got %d", aResp.StatusCode)
	}
	gotBytes, _ := io.ReadAll(aResp.Body)
	if string(gotBytes) != string(lutContent) || aResp.Header.Get("X-Content-SHA256") != lutSHA {
		t.Fatalf("asset content or X-Content-SHA256 mismatch")
	}
}

// TestM5_E2E_3_4_5_6_8_MasterLifecycleAndDeploymentModes covers:
//   - E2E-3: Multi-template re-render = 0 re-record (reuse_local)
//   - E2E-4: Analyzer version upgrade -> preview locks master snapshot (force=false) and allows force=true re-analysis
//   - E2E-5: Single-node local master reuse + node affinity rejection on other node
//   - E2E-6: Remote S3 master reuse (reuse_s3 with presigned download URLs)
//   - E2E-8: TTL eviction marks DB evicted + D-06 platform absorbs quote-reuse miss
func TestM5_E2E_3_4_5_6_8_MasterLifecycleAndDeploymentModes(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	fakeS3 := &fakeMasterS3{}
	srv := NewServer(store, func() []byte { return []byte("ok") })
	srv.TemplatesDir = filepath.Join("..", "..", "templates")
	srv.Metrics = obs.NewMetrics()
	srv.Storage = fakeS3
	srv.MasterSyncEnabled = true
	srv.LocalNodeID = "vol-local-1"

	parseCalls := 0
	srv.parseFile = func(path string, opts analyzer.Options) (*analyzer.Highlights, error) {
		parseCalls++
		return &analyzer.Highlights{
			MatchID:          opts.MatchID,
			Steam32ID:        opts.Steam32ID,
			HeroID:           74,
			HeroSlug:         "invoker",
			HeroName:         "npc_dota_hero_invoker",
			TickRate:         30,
			MatchDurationSec: 2200,
			AnalyzerVersion:  analyzer.AnalyzerVersion(),
			Clips: []analyzer.Clip{
				{
					ID:        "clip-1",
					Type:      analyzer.TypeSkillshotKill,
					Variant:   "invoker_sunstrike_snipe",
					Label:     "SKILLSHOT KILL",
					StartTick: 18000,
					EndTick:   18450,
					StartSec:  600,
					EndSec:    615,
					Score:     82,
					Camera:    &analyzer.CameraPlan{Mode: analyzer.ViewModeHeroChase, Reason: "default"},
				},
			},
		}, nil
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Seed a valid-magic local replay file + .url sidecar so force=true preview runs offline.
	demPath := store.DemPath(950003)
	if err := os.MkdirAll(filepath.Dir(demPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(demPath, []byte("PBDEMS2\x00dummy-dem-payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(demPath+".url", []byte("http://replay.local/950003.dem.bz2"), 0o644); err != nil {
		t.Fatal(err)
	}

	// ---- E2E-4 & E2E-5: Commit local master from older analyzer version on node "vol-local-1" ----
	oldHighlights := &analyzer.Highlights{
		MatchID:          950003,
		Steam32ID:        50003,
		HeroID:           74,
		HeroSlug:         "invoker",
		HeroName:         "npc_dota_hero_invoker",
		TickRate:         30,
		MatchDurationSec: 2200,
		AnalyzerVersion:  "v2.0.0+old0000",
		Clips: []analyzer.Clip{
			{
				ID:        "clip-1",
				Type:      analyzer.TypeTripleKill,
				Label:     "TRIPLE KILL",
				StartTick: 9000,
				EndTick:   9600,
				StartSec:  300,
				EndSec:    320,
				Score:     72,
				Camera:    &analyzer.CameraPlan{Mode: analyzer.ViewModeHeroChase, Reason: "default"},
			},
		},
	}
	writeFakeLocalMaster(t, store, oldHighlights)
	prof := DefaultRecorderProfile()
	sig := ComputeClipsSignature(oldHighlights, prof)
	snapRaw, _ := json.Marshal(oldHighlights)
	if _, _, err := srv.MasterTapes().Commit(MasterCommitInput{
		MatchID:                950003,
		Steam32ID:              50003,
		StorageBackend:         MasterBackendLocal,
		NodeID:                 "vol-local-1",
		LocalDir:               filepath.Join(store.ClipsDir(), masterTapeKey(950003, 50003)),
		RecorderProfile:        prof,
		ClipsHash:              sig,
		ManifestJSON:           `{"schema_version":2,"clips":[{"file":"clip-01.mp4"}]}`,
		HighlightsSnapshotJSON: string(snapRaw),
		AnalyzerVersion:        "v2.0.0+old0000",
		TotalBytes:             2048,
	}); err != nil {
		t.Fatalf("commit local master: %v", err)
	}

	// E2E-4a: Preview force=false returns locked master snapshot (0 analyzer runs).
	pResp, pBody := doJSON(t, ts, http.MethodPost, "/api/matches/950003/preview", map[string]any{
		"steam32_id": 50003,
		"force":      false,
	})
	if pResp.StatusCode != http.StatusOK || pBody["source"] != AnalysisSourceMaster || pBody["analyzer_version"] != "v2.0.0+old0000" {
		t.Fatalf("E2E-4a force=false preview expected locked master snapshot, got %d %+v", pResp.StatusCode, pBody)
	}
	if parseCalls != 0 {
		t.Fatalf("E2E-4a expected 0 analyzer calls, got %d", parseCalls)
	}

	// E2E-3 & E2E-5: Re-render with DIFFERENT template on same node -> reuse_local (0 re-record)!
	if _, err := store.Create("job-e2e-rerender", 950003, 50003, "phonk-montage-9x16"); err != nil {
		t.Fatal(err)
	}
	srv.analyzeWithForce("job-e2e-rerender", 950003, 50003, nil, false)
	cResp, cBody := doJSON(t, ts, http.MethodPost, "/api/worker/claim", map[string]any{
		"worker_id":        "gpu-local-1",
		"node_id":          "vol-local-1",
		"protocol_version": 2,
		"capabilities":     []string{"record", "compose"},
		"features":         []string{"segmenter.standard", "segmenter.montage", "effect.lut3d", "effect.hero_theme_inject", "sfx.pack", "event.kill_counter", "event.crosshair", "event.distance_callout", "event.chapter_card"},
	})
	if cResp.StatusCode != http.StatusOK {
		t.Fatalf("E2E-3 claim failed: %d %+v", cResp.StatusCode, cBody)
	}
	masterObj, _ := cBody["master"].(map[string]any)
	if masterObj == nil || masterObj["action"] != MasterActionReuseLocal || masterObj["signature"] != sig {
		t.Fatalf("E2E-3 expected reuse_local with sig=%s, got %+v", sig, masterObj)
	}
	// Node affinity check: remote node without shared volume must NOT get reuse_local.
	dRemote := srv.MasterTapes().Resolve(&Job{MatchID: 950003, Steam32ID: 50003, Highlights: oldHighlights}, "gpu-remote-99", prof)
	if dRemote.Action != MasterActionRecord {
		t.Fatalf("E2E-5 expected remote node without S3 to fall back to record, got %+v", dRemote)
	}

	// E2E-4b: Preview force=true runs upgraded analyzer and returns new version.
	pfResp, pfBody := doJSON(t, ts, http.MethodPost, "/api/matches/950003/preview", map[string]any{
		"steam32_id": 50003,
		"force":      true,
	})
	if pfResp.StatusCode != http.StatusOK || pfBody["source"] != AnalysisSourcePreview || pfBody["analyzer_version"] != analyzer.AnalyzerVersion() {
		t.Fatalf("E2E-4b force=true expected fresh preview with current version %q, got %d %+v", analyzer.AnalyzerVersion(), pfResp.StatusCode, pfBody)
	}
	if parseCalls != 1 {
		t.Fatalf("E2E-4b expected 1 analyzer call, got %d", parseCalls)
	}

	// ---- E2E-6: Remote S3 master reuse via HTTP POST /api/worker/claim ----
	s3Highlights := makeSampleHighlights(950006, 50006)
	s3Sig := ComputeClipsSignature(s3Highlights, prof)
	s3Manifest := `{"schema_version":2,"clips":[{"file":"clip-01.mp4"}]}`
	if _, _, err := srv.MasterTapes().Commit(MasterCommitInput{
		MatchID:         950006,
		Steam32ID:       50006,
		StorageBackend:  MasterBackendS3,
		NodeID:          "s3",
		StoragePrefix:   "masters/950006_50006/" + s3Sig,
		RecorderProfile: prof,
		ClipsHash:       s3Sig,
		ManifestJSON:    s3Manifest,
		AnalyzerVersion: analyzer.AnalyzerVersion(),
	}); err != nil {
		t.Fatalf("E2E-6 commit S3 master: %v", err)
	}
	if _, err := store.Create("job-e2e-s3", 950006, 50006, "esports-clean-16x9"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetReadyToRender("job-e2e-s3", s3Highlights, store.DemPath(950006)); err != nil {
		t.Fatal(err)
	}
	s3Resp, s3Body := doJSON(t, ts, http.MethodPost, "/api/worker/claim", map[string]any{
		"worker_id":        "gpu-remote-99",
		"node_id":          "gpu-remote-99",
		"protocol_version": 2,
		"capabilities":     []string{"record", "compose"},
		"features":         []string{"segmenter.standard", "segmenter.montage", "effect.lut3d", "effect.hero_theme_inject", "sfx.pack", "event.kill_counter", "event.crosshair", "event.distance_callout", "event.chapter_card"},
	})
	if s3Resp.StatusCode != http.StatusOK {
		t.Fatalf("E2E-6 HTTP claim expected 200, got %d %+v", s3Resp.StatusCode, s3Body)
	}
	mS3, _ := s3Body["master"].(map[string]any)
	remoteURL, _ := mS3["remote_url"].(string)
	if mS3 == nil || mS3["action"] != MasterActionReuseS3 || remoteURL == "" {
		t.Fatalf("E2E-6 expected HTTP claim reuse_s3 with non-empty remote_url, got %+v", mS3)
	}

	// ---- E2E-8: Production Cleaner TTL eviction + D-06 platform absorbs quote-reuse miss ----
	// Complete the earlier re-render job so match 950003/50003 is no longer active when Cleaner runs.
	if err := store.FinishWithMedia("job-e2e-rerender", "gpu-local-1", StatusDone, "", "done-rerender.mp4", ""); err != nil {
		t.Fatalf("finish job-e2e-rerender: %v", err)
	}
	// Quote while master tape is still available -> reuse discount (3 credits).
	pe := billing.NewPolicyEngine(billing.DefaultPricingConfig())
	if !srv.MasterTapes().Probe(950003, 50003).Available {
		t.Fatalf("E2E-8 expected master 950003/50003 available before eviction")
	}
	quoteBefore := pe.EvaluatePolicy(billing.PolicyInput{
		AuthEnabled:   true,
		Identity:      auth.Identity{Authenticated: true, User: &auth.User{ID: "u-d06", Role: auth.RoleUser}},
		Balance:       100,
		TemplateID:    "esports-clean-16x9",
		Quality:       "social",
		HasMasterTape: true,
	})
	if quoteBefore.CostCredits != billing.DefaultPricingConfig().MasterReuseCredits {
		t.Fatalf("E2E-8 expected master reuse quote=%d, got %+v", billing.DefaultPricingConfig().MasterReuseCredits, quoteBefore)
	}
	// Age local master tape directory past ClipsTTL and run production Cleaner.RunOnce!
	localDir := filepath.Join(store.ClipsDir(), masterTapeKey(950003, 50003))
	oldTime := time.Now().Add(-10 * 24 * time.Hour)
	_ = filepath.WalkDir(localDir, func(p string, d os.DirEntry, err error) error {
		if err == nil {
			_ = os.Chtimes(p, oldTime, oldTime)
		}
		return nil
	})
	_ = os.Chtimes(localDir, oldTime, oldTime)
	cleanCfg := DefaultCleanupConfig()
	cleanCfg.ClipsTTL = 7 * 24 * time.Hour
	cleanCfg.MinFreeGiB = 0
	if rep, err := NewCleaner(store, cleanCfg).RunOnce(context.Background()); err != nil || rep.ClipsRemoved != 1 {
		t.Fatalf("E2E-8 Cleaner.RunOnce expected 1 clip dir removed, got rep=%+v err=%v", rep, err)
	}
	var dbStatus string
	if err := store.DB().QueryRow(`SELECT status FROM master_tapes WHERE match_id = 950003 AND steam32_id = 50003`).Scan(&dbStatus); err != nil || dbStatus != MasterStatusEvicted {
		t.Fatalf("E2E-8 expected DB master_tapes.status='evicted', got %q err=%v", dbStatus, err)
	}
	// Create job using the pre-eviction locked reuse quote (simulating quote -> eviction -> claim miss).
	if _, err := store.CreateWithBillingTx(CreateParams{
		ID:          "job-e2e-d06",
		MatchID:     950003,
		Steam32ID:   50003,
		TemplateID:  "esports-clean-16x9",
		CostCredits: quoteBefore.CostCredits,
		ReuseQuoted: true,
	}, nil); err != nil {
		t.Fatal(err)
	}
	if err := store.SetReadyToRender("job-e2e-d06", oldHighlights, demPath); err != nil {
		t.Fatal(err)
	}
	if srv.MasterTapes().Probe(950003, 50003).Available {
		t.Fatalf("E2E-8 evicted master must probe unavailable")
	}
	quoteAfter := pe.EvaluatePolicy(billing.PolicyInput{
		AuthEnabled:   true,
		Identity:      auth.Identity{Authenticated: true, User: &auth.User{ID: "u-d06", Role: auth.RoleUser}},
		Balance:       100,
		TemplateID:    "esports-clean-16x9",
		Quality:       "social",
		HasMasterTape: false,
	})
	if quoteAfter.CostCredits != billing.DefaultPricingConfig().BaseRenderCredits {
		t.Fatalf("E2E-8 expected full quote=%d after eviction, got %+v", billing.DefaultPricingConfig().BaseRenderCredits, quoteAfter)
	}
	// Claim the pre-quoted job -> worker gets action=record AND platform absorbs quote miss (D-06)!
	cResp2, cBody2 := doJSON(t, ts, http.MethodPost, "/api/worker/claim", map[string]any{
		"worker_id":        "gpu-local-1",
		"node_id":          "vol-local-1",
		"protocol_version": 2,
		"capabilities":     []string{"record", "compose"},
		"features":         []string{"segmenter.standard", "segmenter.montage", "effect.lut3d", "effect.hero_theme_inject", "sfx.pack", "event.kill_counter", "event.crosshair", "event.distance_callout", "event.chapter_card"},
	})
	if cResp2.StatusCode != http.StatusOK {
		t.Fatalf("E2E-8 claim failed: %d %+v", cResp2.StatusCode, cBody2)
	}
	m2, _ := cBody2["master"].(map[string]any)
	if m2 == nil || m2["action"] != MasterActionRecord {
		t.Fatalf("E2E-8 expected action=record after eviction, got %+v", m2)
	}
	jRec, getErr := store.Get("job-e2e-d06")
	if getErr != nil || !jRec.ReuseQuoted || jRec.CostCredits != quoteBefore.CostCredits {
		t.Fatalf("E2E-8 D-06 violated: expected locked cost=%d & ReuseQuoted=true, got %+v err=%v", quoteBefore.CostCredits, jRec, getErr)
	}
	var mBuf bytes.Buffer
	_ = srv.Metrics.WritePrometheus(&mBuf)
	if !bytes.Contains(mBuf.Bytes(), []byte(`dotamoment_master_tape_events_total{result="quoted_reuse_missed"} 1`)) {
		t.Fatalf("E2E-8 expected quoted_reuse_missed metric incremented, got:\n%s", mBuf.String())
	}
}

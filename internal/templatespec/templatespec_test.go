package templatespec

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

const testBaseYAML = `spec_version: 2
tier: free
extra_credits: 0
status: ga
is_default: false
tags:
  - base_tag_a
  - base_tag_b
canvas:
  width: 1920
  height: 1080
  fps: 60
layout:
  mode: fit
  crop_width_ratio: 1.0
  blur_sigma: 0
  fg_y_ratio: 0.5
intro:
  enabled: false
  duration_sec: 0
outro:
  enabled: true
  duration_sec: 2.0
  title_template: "{hero_cn}"
  subtitle_template: "{kda}"
transition:
  type: fade
  duration_sec: 0.3
badge:
  enabled: true
  position: top_left
  margin_x: 40
  margin_y: 40
  accent_color: "#f59e0b"
watermark:
  enabled: false
  text: "DotaMoment"
  position: top_right
  margin_x: 56
  margin_y: 48
  opacity: 0.55
`

func TestLoadShippedTemplatesAndAssets(t *testing.T) {
	root := filepath.Join("..", "..", "templates")
	snap, err := LoadDir(root)
	if err != nil {
		t.Fatalf("LoadDir(%s) failed: %v", root, err)
	}
	if snap.DefaultTemplateID != "cinema-combat-16x9" {
		t.Fatalf("DefaultTemplateID = %q, want cinema-combat-16x9", snap.DefaultTemplateID)
	}
	if len(snap.Templates) != 15 {
		t.Fatalf("expected 15 shipped templates, got %d", len(snap.Templates))
	}
	if len(snap.BGMCatalog) < 10 {
		t.Fatalf("expected >= 10 BGM catalog entries, got %d", len(snap.BGMCatalog))
	}

	// Verify tier & extra_credits declared in YAML (zero billing hardcode).
	prem := snap.PremiumIDs()
	wantPrem := "clutch-cinema-16x9,combat-rush-9x16,cyber-neon-9x16,dnb-rampage-9x16,phonk-montage-9x16,sniper-lock-16x9"
	if strings.Join(prem, ",") != wantPrem {
		t.Fatalf("PremiumIDs = %v, want [%s]", prem, wantPrem)
	}

	// Every template must have a 64-hex TemplateHash and valid required_features.
	for _, sp := range snap.Templates {
		if len(sp.TemplateHash) != 64 {
			t.Fatalf("%s invalid template_hash: %q", sp.ID, sp.TemplateHash)
		}
		wantSeg := "segmenter.standard"
		if sp.Editing.Mode == EditingModeMontage {
			wantSeg = "segmenter.montage"
		}
		foundSeg := false
		for _, f := range sp.RequiredFeatures {
			if f == wantSeg {
				foundSeg = true
				break
			}
		}
		if !foundSeg {
			t.Fatalf("%s invalid required_features: %v (want %s)", sp.ID, sp.RequiredFeatures, wantSeg)
		}
		for _, a := range sp.Assets {
			ent, ok := snap.Assets.LookupByHash(a.SHA256)
			if !ok || ent.SizeBytes != a.SizeBytes {
				t.Fatalf("%s asset %s (%s) not found in AssetRegistry", sp.ID, a.RelPath, a.SHA256)
			}
		}
	}

	// Verify deterministic JSON serialization & hash stability across two loads.
	snap2, err := LoadDir(root)
	if err != nil {
		t.Fatalf("second LoadDir failed: %v", err)
	}
	for i := range snap.Templates {
		if snap.Templates[i].TemplateHash != snap2.Templates[i].TemplateHash {
			t.Fatalf("non-deterministic hash for %s", snap.Templates[i].ID)
		}
	}
}

func TestSingleLayerExtendsMergeSemantics(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "_bases", "landscape-16x9.yaml"), testBaseYAML)
	writeFile(t, filepath.Join(dir, "custom-16x9", "template.yaml"), `extends: landscape-16x9
id: custom-16x9
name: "自定义横屏"
description: "继承测试"
tags:
  - child_only_tag
watermark:
  margin_y: 120
editing:
  mode: montage
  preset: cinema_montage
`)
	snap, err := LoadDir(dir)
	if err != nil {
		t.Fatalf("LoadDir failed: %v", err)
	}
	sp, ok := snap.Get("custom-16x9")
	if !ok {
		t.Fatal("missing custom-16x9")
	}
	// Map deep-merge: child overrides watermark.margin_y while keeping base watermark.margin_x/position/text.
	if sp.Watermark.MarginY != 120 || sp.Watermark.MarginX != 56 || sp.Watermark.Position != "top_right" {
		t.Fatalf("watermark map deep-merge failed: %+v", sp.Watermark)
	}
	// List full replacement: child tags completely replace base tags.
	if len(sp.Tags) != 1 || sp.Tags[0] != "child_only_tag" {
		t.Fatalf("tags list replacement failed: %v", sp.Tags)
	}
	if sp.Canvas.Width != 1920 || sp.Canvas.Height != 1080 || sp.Canvas.FPS != 60 {
		t.Fatalf("inherited canvas mismatch: %+v", sp.Canvas)
	}
	if sp.Editing.Mode != EditingModeMontage || sp.Editing.Preset != EditingPresetCinemaMontage {
		t.Fatalf("editing mismatch: %+v", sp.Editing)
	}
}

func TestRejectChainedInheritanceAndUnknownFields(t *testing.T) {
	t.Run("reject_chained_extends", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, "_bases", "grandparent.yaml"), testBaseYAML)
		writeFile(t, filepath.Join(dir, "_bases", "parent.yaml"), "extends: grandparent\n")
		writeFile(t, filepath.Join(dir, "child-tpl", "template.yaml"), "extends: parent\nid: child-tpl\nname: Child\n")
		if _, err := LoadDir(dir); err == nil || !strings.Contains(err.Error(), "chained inheritance") {
			t.Fatalf("expected chained inheritance error, got %v", err)
		}
	})

	t.Run("reject_unknown_field", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, "_bases", "landscape-16x9.yaml"), testBaseYAML)
		writeFile(t, filepath.Join(dir, "bad-field", "template.yaml"), `extends: landscape-16x9
id: bad-field
name: Bad
typo_unknown_key: 123
`)
		if _, err := LoadDir(dir); err == nil {
			t.Fatal("expected unknown field error, got nil")
		}
	})

	t.Run("reject_free_tier_with_extra_credits", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, "_bases", "landscape-16x9.yaml"), testBaseYAML)
		writeFile(t, filepath.Join(dir, "bad-tier", "template.yaml"), `extends: landscape-16x9
id: bad-tier
name: BadTier
tier: free
extra_credits: 5
`)
		if _, err := LoadDir(dir); err == nil {
			t.Fatal("expected free tier extra_credits error, got nil")
		}
	})

	t.Run("reject_path_traversal_in_extends", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, "evil-tpl", "template.yaml"), "extends: ../etc/passwd\nid: evil-tpl\nname: Evil\n")
		if _, err := LoadDir(dir); err == nil {
			t.Fatal("expected extends traversal error, got nil")
		}
	})
}

func TestPerFileFingerprintInvalidatesOnInPlaceEdit(t *testing.T) {
	dir := t.TempDir()
	basePath := filepath.Join(dir, "_bases", "landscape-16x9.yaml")
	tplPath := filepath.Join(dir, "live-tpl", "template.yaml")
	writeFile(t, basePath, testBaseYAML)
	writeFile(t, tplPath, "extends: landscape-16x9\nid: live-tpl\nname: Version One\n")

	reg := NewRegistry(dir)
	s1, err := reg.Snapshot()
	if err != nil {
		t.Fatalf("initial snapshot failed: %v", err)
	}
	sp1, _ := s1.Get("live-tpl")
	if sp1.Name != "Version One" {
		t.Fatalf("unexpected name: %q", sp1.Name)
	}

	// In-place edit (directory mtime unchanged on Linux!) — per-file fingerprint MUST detect it.
	time.Sleep(10 * time.Millisecond)
	writeFile(t, tplPath, "extends: landscape-16x9\nid: live-tpl\nname: Version Two Edited\n")

	s2, err := reg.Snapshot()
	if err != nil {
		t.Fatalf("second snapshot failed: %v", err)
	}
	if s1.Fingerprint == s2.Fingerprint {
		t.Fatal("expected per-file fingerprint to change on in-place edit")
	}
	sp2, _ := s2.Get("live-tpl")
	if sp2.Name != "Version Two Edited" || sp2.TemplateHash == sp1.TemplateHash {
		t.Fatalf("expected reload with updated name & hash: %+v", sp2)
	}
}

func TestVisibleVsExperimentalAndRecommend(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "_bases", "landscape-16x9.yaml"), testBaseYAML)
	writeFile(t, filepath.Join(dir, "ga-cinema", "template.yaml"), `extends: landscape-16x9
id: ga-cinema
name: Cinema
is_default: true
status: ga
tags: [montage, combat]
scene_affinity:
  rampage: 1.8
`)
	writeFile(t, filepath.Join(dir, "ga-tactical", "template.yaml"), `extends: landscape-16x9
id: ga-tactical
name: Tactical
status: ga
tags: [tactical, esports]
scene_affinity:
  clutch_save: 1.9
  clutch_interrupt: 1.5
`)
	writeFile(t, filepath.Join(dir, "exp-proto", "template.yaml"), `extends: landscape-16x9
id: exp-proto
name: Experimental
status: experimental
`)

	snap, err := LoadDir(dir)
	if err != nil {
		t.Fatalf("LoadDir: %v", err)
	}
	// Picker list hides experimental, while Get() still resolves it for clones/re-renders.
	if vis := snap.ListVisible(); len(vis) != 2 {
		t.Fatalf("expected 2 visible templates, got %d", len(vis))
	}
	if _, ok := snap.Get("exp-proto"); !ok {
		t.Fatal("experimental template must remain accessible via Get() for clones/re-renders")
	}

	// Recommend for a support clutch-save match -> ga-tactical wins.
	recsSup := RecommendTemplates(snap.Templates, map[string]int{"clutch_save": 2, "clutch_interrupt": 1}, "steady_support")
	if len(recsSup) != 2 || recsSup[0].TemplateID != "ga-tactical" {
		b, _ := json.Marshal(recsSup)
		t.Fatalf("expected ga-tactical first for support clutch match, got %s", b)
	}

	// Recommend for a rampage carry match -> ga-cinema wins.
	recsCore := RecommendTemplates(snap.Templates, map[string]int{"rampage": 1}, "steady_core")
	if len(recsCore) != 2 || recsCore[0].TemplateID != "ga-cinema" {
		b, _ := json.Marshal(recsCore)
		t.Fatalf("expected ga-cinema first for rampage match, got %s", b)
	}
}

func TestAssetRegistrySecurityAndLookup(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "_bases", "landscape-16x9.yaml"), testBaseYAML)
	writeFile(t, filepath.Join(dir, "_assets", "bgm", "track.mp3"), "fake-mp3-payload-123456")
	writeFile(t, filepath.Join(dir, "_assets", "bgm", "track.beats.json"), `{"bpm":128}`)
	writeFile(t, filepath.Join(dir, "with-bgm", "template.yaml"), `extends: landscape-16x9
id: with-bgm
name: WithBGM
audio:
  bgm_file: "track"
  bgm_volume: 0.3
  duck_game_volume: 0.8
`)
	snap, err := LoadDir(dir)
	if err != nil {
		t.Fatalf("LoadDir: %v", err)
	}
	sp, _ := snap.Get("with-bgm")
	if len(sp.Assets) != 2 {
		t.Fatalf("expected 2 assets (bgm + beats), got %+v", sp.Assets)
	}
	for _, ref := range sp.Assets {
		ent, ok := snap.Assets.LookupByHash(ref.SHA256)
		if !ok || ent.RelPath != ref.RelPath {
			t.Fatalf("LookupByHash failed for %+v", ref)
		}
	}
	// Reject invalid hash formats and unknown hashes.
	if _, ok := snap.Assets.LookupByHash("not-a-hash"); ok {
		t.Fatal("invalid hash should fail LookupByHash")
	}
	if _, ok := snap.Assets.LookupByHash(strings.Repeat("0", 64)); ok {
		t.Fatal("unknown hash should fail LookupByHash")
	}
}

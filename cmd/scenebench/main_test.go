package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/j9kkk/dotamoment/internal/analyzer"
	"github.com/j9kkk/dotamoment/internal/catalog"
)

func TestCompareBaselineAndPrecisionGate(t *testing.T) {
	base := BenchReport{
		CorpusCases: 2,
		TotalClips:  4,
		Scenes: map[string]SceneStats{
			"rampage":   {Scene: "rampage", Hits: 2},
			"solo_kill": {Scene: "solo_kill", Hits: 2},
		},
	}

	if diffs := CompareBaseline(base, base, 0); len(diffs) != 0 {
		t.Fatalf("expected zero diffs for identical baseline, got %v", diffs)
	}

	drifted := BenchReport{
		CorpusCases: 2,
		TotalClips:  5,
		Scenes: map[string]SceneStats{
			"rampage":   {Scene: "rampage", Hits: 2},
			"solo_kill": {Scene: "solo_kill", Hits: 3},
		},
	}
	if diffs := CompareBaseline(drifted, base, 0); len(diffs) == 0 {
		t.Fatalf("expected exact baseline mismatch when solo_kill hits changed")
	}
	if diffs := CompareBaseline(drifted, base, 60.0); len(diffs) != 0 {
		t.Fatalf("expected 50%% drift within 60%% budget, got %v", diffs)
	}
	if diffs := CompareBaseline(drifted, base, 10.0); len(diffs) == 0 {
		t.Fatalf("expected 50%% drift to fail 10%% budget")
	}

	pGood := 0.90
	pBad := 0.70
	repBad := BenchReport{
		AnnotatedTotal:   10,
		OverallPrecision: &pBad,
		Scenes: map[string]SceneStats{
			"rampage": {Scene: "rampage", AnnotatedTP: 7, AnnotatedFP: 3, Precision: &pBad},
		},
	}
	if errs := CheckPrecision(repBad, 0.85); len(errs) == 0 {
		t.Fatalf("expected precision gate to fail at 0.70 < 0.85")
	}
	repGood := BenchReport{
		AnnotatedTotal:   10,
		OverallPrecision: &pGood,
		Scenes: map[string]SceneStats{
			"rampage": {Scene: "rampage", AnnotatedTP: 9, AnnotatedFP: 1, Precision: &pGood},
		},
	}
	if errs := CheckPrecision(repGood, 0.85); len(errs) != 0 {
		t.Fatalf("expected precision gate pass at 0.90 >= 0.85, got %v", errs)
	}
}

func TestCorpusRoundTripGzipAndPlain(t *testing.T) {
	dir := t.TempDir()
	tl := &analyzer.MatchTimeline{
		MatchID:       12345,
		TickRate:      30,
		GameStartTick: 3000,
		DurationSec:   600,
		Target:        &analyzer.Player{Index: 0, Slot: 0, Steam32: 42, Team: 2, HeroNPC: "npc_dota_hero_axe"},
		Players: map[int]*analyzer.Player{
			0: {Index: 0, Slot: 0, Steam32: 42, Team: 2, HeroNPC: "npc_dota_hero_axe"},
			5: {Index: 5, Slot: 128, Steam32: 99, Team: 3, HeroNPC: "npc_dota_hero_lion"},
		},
		Kills: []analyzer.KillRecord{
			{Sec: 200, Attacker: "npc_dota_hero_axe", Target: "npc_dota_hero_lion", Inflictor: "axe_culling_blade"},
		},
	}
	cc := CorpusCase{
		CaseID:   "unit_gz",
		MatchID:  12345,
		Steam32:  42,
		HeroNPC:  "npc_dota_hero_axe",
		Timeline: tl,
	}
	gzPath := filepath.Join(dir, "unit_gz.timeline.json.gz")
	if err := WriteCorpusFile(gzPath, cc); err != nil {
		t.Fatalf("WriteCorpusFile gz: %v", err)
	}
	loaded, err := LoadCorpus(dir)
	if err != nil {
		t.Fatalf("LoadCorpus: %v", err)
	}
	if len(loaded) != 1 || loaded[0].CaseID != "unit_gz" {
		t.Fatalf("unexpected loaded corpus: %+v", loaded)
	}
	rep := RunBenchmark(analyzer.DefaultEngine(), loaded, []Annotation{
		{CaseID: "unit_gz", Scene: "solo_kill", StartSec: 190, EndSec: 205, Verdict: "tp"},
	})
	if rep.TotalClips != 1 {
		t.Fatalf("expected 1 clip, got %d", rep.TotalClips)
	}
	if rep.OverallPrecision == nil || *rep.OverallPrecision != 1.0 {
		t.Fatalf("expected 1.0 precision, got %v", rep.OverallPrecision)
	}
	if tbl := FormatTable(rep); !strings.Contains(tbl, "solo_kill") {
		t.Fatalf("expected table to include solo_kill, got:\n%s", tbl)
	}
}

func TestCommittedCorpusMatchesBaseline(t *testing.T) {
	root := filepath.Join("..", "..")
	corpusDir := filepath.Join(root, "testdata", "scenebench", "corpus")
	baselinePath := filepath.Join(root, "testdata", "scenebench", "baseline.json")

	corpus, err := LoadCorpus(corpusDir)
	if err != nil {
		t.Fatalf("LoadCorpus(%s): %v", corpusDir, err)
	}
	raw, err := os.ReadFile(baselinePath)
	if err != nil {
		t.Fatalf("read baseline %s: %v", baselinePath, err)
	}
	var base BenchReport
	if err := json.Unmarshal(raw, &base); err != nil {
		t.Fatalf("decode baseline: %v", err)
	}

	cur := RunBenchmark(analyzer.DefaultEngine(), corpus, nil)
	if diffs := CompareBaseline(cur, base, 0); len(diffs) != 0 {
		t.Fatalf("scenebench baseline drift:\n%s", strings.Join(diffs, "\n"))
	}
	if cur.TotalClips != base.TotalClips {
		t.Fatalf("total_clips mismatch: baseline=%d current=%d", base.TotalClips, cur.TotalClips)
	}
}

func TestCommittedCorpusPrecisionGate(t *testing.T) {
	root := filepath.Join("..", "..")
	corpusDir := filepath.Join(root, "testdata", "scenebench", "corpus")
	annPath := filepath.Join(root, "testdata", "scenebench", "annotations.json")

	corpus, err := LoadCorpus(corpusDir)
	if err != nil {
		t.Fatalf("LoadCorpus(%s): %v", corpusDir, err)
	}
	anns, err := LoadAnnotations(annPath)
	if err != nil {
		t.Fatalf("LoadAnnotations(%s): %v", annPath, err)
	}
	rep := RunBenchmark(analyzer.DefaultEngine(), corpus, anns)
	if rep.OverallPrecision == nil {
		t.Fatalf("expected non-nil overall precision with %d annotations", len(anns))
	}
	if rep.AnnotatedTotal != rep.TotalClips {
		t.Fatalf("expected all %d corpus clips to be annotated, matched %d", rep.TotalClips, rep.AnnotatedTotal)
	}
	const minPrecision = 0.85
	if *rep.OverallPrecision < minPrecision {
		t.Fatalf("precision %.4f below M4-B gate %.2f", *rep.OverallPrecision, minPrecision)
	}
	// Verify all 26 GA scenes (19 original + 7 M4-B P0) are covered in the corpus.
	if len(rep.Scenes) < 26 {
		t.Fatalf("expected at least 26 GA scenes covered by corpus, got %d", len(rep.Scenes))
	}
	// Verify every GA hero rule variant in catalog is covered by corpus & passes precision gate.
	for _, rule := range catalog.Default().HeroRules() {
		if rule.Status != "ga" {
			continue
		}
		vst, ok := rep.Variants[rule.VariantID]
		if !ok || vst.Hits < 1 {
			t.Fatalf("GA hero variant %q (%s) has 0 hits in scenebench corpus", rule.VariantID, rule.HeroSlug)
		}
		if vst.Precision == nil || *vst.Precision < minPrecision {
			t.Fatalf("GA hero variant %q precision %v below gate %.2f", rule.VariantID, vst.Precision, minPrecision)
		}
	}
}

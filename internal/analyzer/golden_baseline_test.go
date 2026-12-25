package analyzer

import (
	"compress/gzip"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

type goldenCorpusCase struct {
	CaseID   string         `json:"case_id"`
	MatchID  int64          `json:"match_id"`
	Steam32  int64          `json:"steam32_id"`
	HeroNPC  string         `json:"hero_npc"`
	HeroCN   string         `json:"hero_cn"`
	Timeline *MatchTimeline `json:"timeline"`
}

type goldenCaseOutput struct {
	CaseID    string `json:"case_id"`
	MatchID   int64  `json:"match_id"`
	Steam32ID int64  `json:"steam32_id"`
	HeroNPC   string `json:"hero_npc"`
	HeroCN    string `json:"hero_cn"`
	ClipCount int    `json:"clip_count"`
	Clips     []Clip `json:"clips"`
}

func TestAnalyzerHighlightsGoldenBaseline(t *testing.T) {
	corpusDir := filepath.Join("..", "..", "testdata", "scenebench", "corpus")
	goldenDir := filepath.Join("..", "..", "testdata", "golden", "analyzer_highlights")

	entries, err := os.ReadDir(corpusDir)
	if err != nil {
		t.Fatalf("read corpus dir: %v", err)
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && (strings.HasSuffix(e.Name(), ".timeline.json") || strings.HasSuffix(e.Name(), ".timeline.json.gz")) {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	if len(names) == 0 {
		t.Fatalf("no corpus fixtures in %s", corpusDir)
	}

	eng := DefaultEngine()
	expectedFiles := make(map[string]struct{}, len(names))
	for _, name := range names {
		cc := loadGoldenCorpusCase(t, filepath.Join(corpusDir, name))
		expectedFiles[cc.CaseID+".json"] = struct{}{}
		clips := eng.Analyze(cc.Timeline)
		heroNPC := cc.HeroNPC
		if heroNPC == "" && cc.Timeline != nil {
			heroNPC = cc.Timeline.TargetNPC()
		}
		heroCN := cc.HeroCN
		if heroCN == "" && heroNPC != "" {
			heroCN = HeroCNName(heroNPC)
		}
		got := goldenCaseOutput{
			CaseID:    cc.CaseID,
			MatchID:   cc.MatchID,
			Steam32ID: cc.Steam32,
			HeroNPC:   heroNPC,
			HeroCN:    heroCN,
			ClipCount: len(clips),
			Clips:     clips,
		}
		gotBytes, err := json.MarshalIndent(got, "", "  ")
		if err != nil {
			t.Fatalf("marshal %s: %v", cc.CaseID, err)
		}
		gotBytes = append(gotBytes, '\n')

		goldenPath := filepath.Join(goldenDir, cc.CaseID+".json")
		if os.Getenv("UPDATE_GOLDEN") == "1" {
			if err := os.MkdirAll(goldenDir, 0o755); err != nil {
				t.Fatalf("mkdir %s: %v", goldenDir, err)
			}
			if err := os.WriteFile(goldenPath, gotBytes, 0o644); err != nil {
				t.Fatalf("write golden %s: %v", goldenPath, err)
			}
			continue
		}

		wantBytes, err := os.ReadFile(goldenPath)
		if err != nil {
			t.Fatalf("read golden %s (run UPDATE_GOLDEN=1 to generate): %v", goldenPath, err)
		}
		if string(gotBytes) != string(wantBytes) {
			t.Errorf("golden highlights mismatch for %s (%s)\n--- want ---\n%s\n--- got ---\n%s",
				cc.CaseID, goldenPath, string(wantBytes), string(gotBytes))
		}
	}

	if os.Getenv("UPDATE_GOLDEN") != "1" {
		goldenEntries, err := os.ReadDir(goldenDir)
		if err != nil {
			t.Fatalf("read golden dir: %v", err)
		}
		for _, e := range goldenEntries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			if _, ok := expectedFiles[e.Name()]; !ok {
				t.Errorf("orphan golden file %s has no matching corpus fixture", filepath.Join(goldenDir, e.Name()))
			}
		}
	}
}

func loadGoldenCorpusCase(t *testing.T, path string) goldenCorpusCase {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	defer f.Close()
	var r io.Reader = f
	if strings.HasSuffix(path, ".gz") {
		gz, err := gzip.NewReader(f)
		if err != nil {
			t.Fatalf("gzip %s: %v", path, err)
		}
		defer gz.Close()
		r = gz
	}
	var cc goldenCorpusCase
	if err := json.NewDecoder(r).Decode(&cc); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
	if cc.Timeline == nil {
		t.Fatalf("missing timeline in %s", path)
	}
	cc.Timeline.Finalize()
	return cc
}

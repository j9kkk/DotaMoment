package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/j9kkk/dotamoment/internal/analyzer"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "dump" {
		if err := runDump(os.Args[2:]); err != nil {
			fmt.Fprintf(os.Stderr, "scenebench dump failed: %v\n", err)
			os.Exit(1)
		}
		return
	}
	if err := runBench(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "scenebench failed: %v\n", err)
		os.Exit(1)
	}
}

func runDump(args []string) error {
	fs := flag.NewFlagSet("dump", flag.ContinueOnError)
	demPath := fs.String("dem", "", "path to a single .dem replay file")
	matchID := fs.Int64("match-id", 0, "match ID (optional; inferred from <matchID>.dem)")
	steam32 := fs.Int64("steam32", 0, "target steam32 ID (0 = extract all players using seed)")
	allPlayers := fs.Bool("all-players", false, "extract every player POV in the replay using --steam32 as seed")
	maxPlayers := fs.Int("max-players", 0, "limit number of players extracted when --all-players is set")
	outDir := fs.String("out", "testdata/scenebench/corpus", "output directory for .timeline.json.gz fixtures")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*demPath) == "" {
		return fmt.Errorf("--dem is required")
	}

	if *allPlayers && *steam32 > 0 {
		tl, err := analyzer.ExtractTimeline(*demPath, analyzer.Options{
			MatchID:   *matchID,
			Steam32ID: *steam32,
		})
		if err != nil {
			return err
		}
		ids := sortedSteamIDs(tl)
		if *maxPlayers > 0 && len(ids) > *maxPlayers {
			ids = ids[:*maxPlayers]
		}
		var allWritten []string
		for _, sid := range ids {
			w, err := DumpReplay(*demPath, *matchID, sid, *outDir, 0)
			if err != nil {
				return err
			}
			allWritten = append(allWritten, w...)
		}
		for _, p := range allWritten {
			fmt.Println("wrote", p)
		}
		return nil
	}

	written, err := DumpReplay(*demPath, *matchID, *steam32, *outDir, *maxPlayers)
	if err != nil {
		return err
	}
	for _, p := range written {
		fmt.Println("wrote", p)
	}
	return nil
}

func runBench(args []string) error {
	fs := flag.NewFlagSet("scenebench", flag.ContinueOnError)
	corpusDir := fs.String("corpus", "testdata/scenebench/corpus", "directory containing *.timeline.json(.gz) fixtures")
	annotationsPath := fs.String("annotations", "", "optional path to TP/FP annotations JSON")
	writeBaseline := fs.String("write-baseline", "", "write current BenchReport JSON to this path")
	writeGoldenDir := fs.String("write-golden-highlights", "", "write per-case deterministic Highlights JSON to this directory")
	checkBaseline := fs.String("check-baseline", "", "compare current report against baseline JSON")
	maxDriftPct := fs.Float64("max-drift-pct", 0.0, "allowed relative per-scene hit drift percentage (0 = exact)")
	minPrecision := fs.Float64("min-precision", 0.0, "minimum required precision (0..1) when annotations are supplied")
	jsonOut := fs.Bool("json", false, "output full BenchReport as JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}

	corpus, err := LoadCorpus(*corpusDir)
	if err != nil {
		return err
	}

	var anns []Annotation
	if strings.TrimSpace(*annotationsPath) != "" {
		anns, err = LoadAnnotations(*annotationsPath)
		if err != nil {
			return err
		}
	}

	rep := RunBenchmark(analyzer.DefaultEngine(), corpus, anns)

	if strings.TrimSpace(*writeBaseline) != "" {
		if err := writeJSONFile(*writeBaseline, rep); err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "wrote baseline: %s\n", *writeBaseline)
	}

	if strings.TrimSpace(*writeGoldenDir) != "" {
		if err := os.MkdirAll(*writeGoldenDir, 0o755); err != nil {
			return err
		}
		for _, cr := range rep.Cases {
			p := filepath.Join(*writeGoldenDir, cr.CaseID+".json")
			if err := writeJSONFile(p, cr); err != nil {
				return err
			}
		}
		fmt.Fprintf(os.Stderr, "wrote %d golden highlight files to %s\n", len(rep.Cases), *writeGoldenDir)
	}

	if *jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(rep); err != nil {
			return err
		}
	} else {
		fmt.Print(FormatTable(rep))
	}

	var failures []string
	if strings.TrimSpace(*checkBaseline) != "" {
		raw, err := os.ReadFile(*checkBaseline)
		if err != nil {
			return fmt.Errorf("read baseline %s: %w", *checkBaseline, err)
		}
		var base BenchReport
		if err := json.Unmarshal(raw, &base); err != nil {
			return fmt.Errorf("decode baseline %s: %w", *checkBaseline, err)
		}
		failures = append(failures, CompareBaseline(rep, base, *maxDriftPct)...)
	}

	if *minPrecision > 0 {
		failures = append(failures, CheckPrecision(rep, *minPrecision)...)
	}

	if len(failures) > 0 {
		for _, f := range failures {
			fmt.Fprintf(os.Stderr, "FAIL: %s\n", f)
		}
		return fmt.Errorf("scenebench gate failed (%d violations)", len(failures))
	}
	return nil
}

func writeJSONFile(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return os.WriteFile(path, raw, 0o644)
}

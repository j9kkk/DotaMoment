# SceneBench Corpus

This directory stores deterministic `MatchTimeline` fixtures used by `cmd/scenebench` and `internal/analyzer/golden_baseline_test.go` to measure highlight detection coverage, drift, and precision without depending on 100 MB+ raw Valve `.dem` files (which expire from Valve CDN after ~2 weeks).

## Data Provenance & Privacy
- `*.timeline.json.gz` fixtures are extracted from public Dota 2 match replays (same match IDs and public Steam32 account IDs accessible via OpenDota). They contain no player display names, tokens, local paths, or private credentials.
- `synthetic_*.timeline.json` fixtures are minimal hand-crafted timelines covering rare scenes (e.g., Rampage, Aegis Snatch, Roshan Wipe, Buyback Turnaround, Clutch Interrupt) so the corpus exercises all builtin scene types deterministically.

## Usage
```bash
# Check current analyzer against committed baseline
go run ./cmd/scenebench -corpus testdata/scenebench/corpus -check-baseline testdata/scenebench/baseline.json

# Run with TP/FP precision gate (M4-B)
go run ./cmd/scenebench -corpus testdata/scenebench/corpus -annotations annotations.json -min-precision 0.85
```

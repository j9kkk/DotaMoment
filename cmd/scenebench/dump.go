package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/j9kkk/dotamoment/internal/analyzer"
)

// DumpReplay extracts one or more player MatchTimeline fixtures from a .dem replay file.
// When steam32ID > 0, only that player is extracted; otherwise all valid players in the replay
// (up to maxPlayers when > 0) are extracted into outDir as <matchID>_<steam32>.timeline.json.gz.
func DumpReplay(demPath string, matchID, steam32ID int64, outDir string, maxPlayers int) ([]string, error) {
	if matchID <= 0 {
		base := strings.TrimSuffix(filepath.Base(demPath), ".dem")
		if parsed, err := strconv.ParseInt(base, 10, 64); err == nil && parsed > 0 {
			matchID = parsed
		}
	}

	if steam32ID > 0 {
		tl, err := analyzer.ExtractTimeline(demPath, analyzer.Options{
			MatchID:   matchID,
			Steam32ID: steam32ID,
		})
		if err != nil {
			return nil, fmt.Errorf("extract %s (steam32=%d): %w", demPath, steam32ID, err)
		}
		return writeSingleTimeline(outDir, matchID, tl)
	}

	// First pass: inspect players in the replay by extracting with Steam32ID=0?
	// ExtractTimeline requires a valid Steam32ID in the match; probe via ProbePlayers helper.
	players, err := discoverReplayPlayers(demPath)
	if err != nil {
		return nil, err
	}
	if maxPlayers > 0 && len(players) > maxPlayers {
		players = players[:maxPlayers]
	}

	var written []string
	for _, sid := range players {
		tl, err := analyzer.ExtractTimeline(demPath, analyzer.Options{
			MatchID:   matchID,
			Steam32ID: sid,
		})
		if err != nil {
			continue
		}
		paths, err := writeSingleTimeline(outDir, matchID, tl)
		if err != nil {
			return written, err
		}
		written = append(written, paths...)
	}
	return written, nil
}

func writeSingleTimeline(outDir string, matchID int64, tl *analyzer.MatchTimeline) ([]string, error) {
	if tl == nil || tl.Target == nil {
		return nil, fmt.Errorf("timeline missing target player")
	}
	caseID := fmt.Sprintf("%d_%d", matchID, tl.Target.Steam32)
	cc := CorpusCase{
		CaseID:   caseID,
		MatchID:  matchID,
		Steam32:  tl.Target.Steam32,
		HeroNPC:  tl.Target.HeroNPC,
		HeroCN:   analyzer.HeroCNName(tl.Target.HeroNPC),
		Timeline: tl,
	}
	outPath := filepath.Join(outDir, caseID+".timeline.json.gz")
	if err := WriteCorpusFile(outPath, cc); err != nil {
		return nil, err
	}
	return []string{outPath}, nil
}

// discoverReplayPlayers reads Steam32 IDs from the replay using manta via analyzer.ExtractTimeline error message
// or a lightweight player scan. To keep cmd/scenebench free of direct manta imports, we accept explicit
// steam32 IDs or parse the player list from timeline.Players once a seed player is extracted.
func discoverReplayPlayers(demPath string) ([]int64, error) {
	// Look for sibling data/clips/<matchID>_<steam32>/timeline.json as a fast seed if available.
	base := strings.TrimSuffix(filepath.Base(demPath), ".dem")
	clipsDir := filepath.Join(filepath.Dir(filepath.Dir(demPath)), "clips")
	entries, err := os.ReadDir(clipsDir)
	if err == nil {
		prefix := base + "_"
		for _, e := range entries {
			if e.IsDir() && strings.HasPrefix(e.Name(), prefix) {
				rawSid := strings.TrimPrefix(e.Name(), prefix)
				if sid, perr := strconv.ParseInt(rawSid, 10, 64); perr == nil && sid > 0 {
					tl, terr := analyzer.ExtractTimeline(demPath, analyzer.Options{Steam32ID: sid})
					if terr == nil && tl != nil {
						return sortedSteamIDs(tl), nil
					}
				}
			}
		}
	}
	return nil, fmt.Errorf("cannot auto-discover seed steam32 for %s; pass --steam32 explicitly", demPath)
}

func sortedSteamIDs(tl *analyzer.MatchTimeline) []int64 {
	var ids []int64
	seen := make(map[int64]bool)
	for _, pl := range tl.Players {
		if pl != nil && pl.Steam32 > 0 && !seen[pl.Steam32] {
			seen[pl.Steam32] = true
			ids = append(ids, pl.Steam32)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

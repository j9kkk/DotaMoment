package main

import (
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/j9kkk/dotamoment/internal/analyzer"
)

// CorpusCase wraps a serialized MatchTimeline fixture for offline replayable benchmarking.
type CorpusCase struct {
	CaseID   string                  `json:"case_id"`
	MatchID  int64                   `json:"match_id"`
	Steam32  int64                   `json:"steam32_id"`
	HeroNPC  string                  `json:"hero_npc"`
	HeroCN   string                  `json:"hero_cn,omitempty"`
	Timeline *analyzer.MatchTimeline `json:"timeline"`
}

// Annotation marks whether a detected clip in a given case is a true positive (TP) or false positive (FP).
type Annotation struct {
	CaseID   string  `json:"case_id"`
	Scene    string  `json:"scene"`
	Variant  string  `json:"variant,omitempty"`
	StartSec float64 `json:"start_sec"`
	EndSec   float64 `json:"end_sec"`
	Verdict  string  `json:"verdict"` // "tp" | "fp"
	Note     string  `json:"note,omitempty"`
}

// SceneStats aggregates benchmark counts and optional annotation precision for one scene type.
type SceneStats struct {
	Scene       string   `json:"scene"`
	LabelCN     string   `json:"label_cn"`
	Hits        int      `json:"hits"`
	MinScore    int      `json:"min_score"`
	AvgScore    float64  `json:"avg_score"`
	MaxScore    int      `json:"max_score"`
	AnnotatedTP int      `json:"annotated_tp,omitempty"`
	AnnotatedFP int      `json:"annotated_fp,omitempty"`
	Precision   *float64 `json:"precision,omitempty"`
}

// CaseResult captures the deterministic clips produced for a single corpus case.
type CaseResult struct {
	CaseID    string          `json:"case_id"`
	MatchID   int64           `json:"match_id"`
	Steam32ID int64           `json:"steam32_id"`
	HeroNPC   string          `json:"hero_npc"`
	HeroCN    string          `json:"hero_cn"`
	ClipCount int             `json:"clip_count"`
	Clips     []analyzer.Clip `json:"clips"`
}

// BenchReport is the structured output of a scenebench run.
type BenchReport struct {
	CorpusCases      int                   `json:"corpus_cases"`
	TotalClips       int                   `json:"total_clips"`
	AvgClipsPerCase  float64               `json:"avg_clips_per_case"`
	AnnotatedTotal   int                   `json:"annotated_total,omitempty"`
	OverallPrecision *float64              `json:"overall_precision,omitempty"`
	Scenes           map[string]SceneStats `json:"scenes"`
	Variants         map[string]SceneStats `json:"variants,omitempty"`
	Cases            []CaseResult          `json:"cases"`
}

// LoadCorpus reads all *.timeline.json and *.timeline.json.gz fixtures from dir in deterministic sorted order.
func LoadCorpus(dir string) ([]CorpusCase, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read corpus dir %s: %w", dir, err)
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		n := e.Name()
		if strings.HasSuffix(n, ".timeline.json") || strings.HasSuffix(n, ".timeline.json.gz") {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	if len(names) == 0 {
		return nil, fmt.Errorf("no *.timeline.json(.gz) fixtures found in %s", dir)
	}

	out := make([]CorpusCase, 0, len(names))
	for _, n := range names {
		full := filepath.Join(dir, n)
		cc, err := loadCorpusFile(full)
		if err != nil {
			return nil, err
		}
		if cc.CaseID == "" {
			cc.CaseID = strings.TrimSuffix(strings.TrimSuffix(n, ".gz"), ".timeline.json")
		}
		out = append(out, cc)
	}
	return out, nil
}

func loadCorpusFile(path string) (CorpusCase, error) {
	f, err := os.Open(path)
	if err != nil {
		return CorpusCase{}, fmt.Errorf("open %s: %w", path, err)
	}
	defer f.Close()

	var r io.Reader = f
	if strings.HasSuffix(path, ".gz") {
		gz, err := gzip.NewReader(f)
		if err != nil {
			return CorpusCase{}, fmt.Errorf("gzip open %s: %w", path, err)
		}
		defer gz.Close()
		r = gz
	}

	var cc CorpusCase
	if err := json.NewDecoder(r).Decode(&cc); err != nil {
		return CorpusCase{}, fmt.Errorf("decode %s: %w", path, err)
	}
	if cc.Timeline == nil {
		return CorpusCase{}, fmt.Errorf("fixture %s missing timeline", path)
	}
	cc.Timeline.Finalize()
	return cc, nil
}

// WriteCorpusFile writes a CorpusCase to a .timeline.json or .timeline.json.gz file.
func WriteCorpusFile(path string, cc CorpusCase) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	raw, err := json.Marshal(cc)
	if err != nil {
		return err
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()

	if strings.HasSuffix(path, ".gz") {
		gz, err := gzip.NewWriterLevel(f, gzip.BestCompression)
		if err != nil {
			return err
		}
		if _, err := gz.Write(raw); err != nil {
			_ = gz.Close()
			return err
		}
		return gz.Close()
	}
	_, err = f.Write(raw)
	return err
}

// LoadAnnotations loads optional ground-truth TP/FP clip annotations.
func LoadAnnotations(path string) ([]Annotation, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var anns []Annotation
	if err := json.Unmarshal(raw, &anns); err != nil {
		return nil, fmt.Errorf("decode annotations %s: %w", path, err)
	}
	return anns, nil
}

// RunBenchmark executes eng over all corpus cases and computes scene statistics & optional precision.
func RunBenchmark(eng *analyzer.Engine, corpus []CorpusCase, anns []Annotation) BenchReport {
	if eng == nil {
		eng = analyzer.DefaultEngine()
	}

	annByCase := make(map[string][]Annotation)
	for _, a := range anns {
		annByCase[a.CaseID] = append(annByCase[a.CaseID], a)
	}

	type acc struct {
		hits     int
		scoreSum int
		minScore int
		maxScore int
		tp       int
		fp       int
	}
	byScene := make(map[string]*acc)
	byVariant := make(map[string]*acc)
	cases := make([]CaseResult, 0, len(corpus))
	totalClips := 0
	totalTP, totalFP := 0, 0

	for _, cc := range corpus {
		clips := eng.Analyze(cc.Timeline)
		heroNPC := cc.HeroNPC
		if heroNPC == "" && cc.Timeline != nil {
			heroNPC = cc.Timeline.TargetNPC()
		}
		heroCN := cc.HeroCN
		if heroCN == "" && heroNPC != "" {
			heroCN = analyzer.HeroCNName(heroNPC)
		}
		cases = append(cases, CaseResult{
			CaseID:    cc.CaseID,
			MatchID:   cc.MatchID,
			Steam32ID: cc.Steam32,
			HeroNPC:   heroNPC,
			HeroCN:    heroCN,
			ClipCount: len(clips),
			Clips:     clips,
		})
		totalClips += len(clips)

		caseAnns := annByCase[cc.CaseID]
		usedAnns := make([]bool, len(caseAnns))
		for _, cl := range clips {
			st := byScene[cl.Type]
			if st == nil {
				st = &acc{minScore: math.MaxInt}
				byScene[cl.Type] = st
			}
			st.hits++
			st.scoreSum += cl.Score
			if cl.Score < st.minScore {
				st.minScore = cl.Score
			}
			if cl.Score > st.maxScore {
				st.maxScore = cl.Score
			}
			var vst *acc
			if cl.Variant != "" {
				vst = byVariant[cl.Variant]
				if vst == nil {
					vst = &acc{minScore: math.MaxInt}
					byVariant[cl.Variant] = vst
				}
				vst.hits++
				vst.scoreSum += cl.Score
				if cl.Score < vst.minScore {
					vst.minScore = cl.Score
				}
				if cl.Score > vst.maxScore {
					vst.maxScore = cl.Score
				}
			}
			if verdict := matchAnnotation(cl, caseAnns, usedAnns); verdict != "" {
				switch verdict {
				case "tp":
					st.tp++
					if vst != nil {
						vst.tp++
					}
					totalTP++
				case "fp":
					st.fp++
					if vst != nil {
						vst.fp++
					}
					totalFP++
				}
			}
		}
	}

	scenes := make(map[string]SceneStats, len(byScene))
	for sc, st := range byScene {
		minS := st.minScore
		if minS == math.MaxInt {
			minS = 0
		}
		avg := 0.0
		if st.hits > 0 {
			avg = math.Round((float64(st.scoreSum)/float64(st.hits))*100) / 100
		}
		ss := SceneStats{
			Scene:       sc,
			LabelCN:     analyzer.ClipLabelCN(sc),
			Hits:        st.hits,
			MinScore:    minS,
			AvgScore:    avg,
			MaxScore:    st.maxScore,
			AnnotatedTP: st.tp,
			AnnotatedFP: st.fp,
		}
		if st.tp+st.fp > 0 {
			p := math.Round((float64(st.tp)/float64(st.tp+st.fp))*10000) / 10000
			ss.Precision = &p
		}
		scenes[sc] = ss
	}

	var variants map[string]SceneStats
	if len(byVariant) > 0 {
		variants = make(map[string]SceneStats, len(byVariant))
		for vid, st := range byVariant {
			minS := st.minScore
			if minS == math.MaxInt {
				minS = 0
			}
			avg := 0.0
			if st.hits > 0 {
				avg = math.Round((float64(st.scoreSum)/float64(st.hits))*100) / 100
			}
			vs := SceneStats{
				Scene:       vid,
				Hits:        st.hits,
				MinScore:    minS,
				AvgScore:    avg,
				MaxScore:    st.maxScore,
				AnnotatedTP: st.tp,
				AnnotatedFP: st.fp,
			}
			if st.tp+st.fp > 0 {
				p := math.Round((float64(st.tp)/float64(st.tp+st.fp))*10000) / 10000
				vs.Precision = &p
			}
			variants[vid] = vs
		}
	}

	avgClips := 0.0
	if len(corpus) > 0 {
		avgClips = math.Round((float64(totalClips)/float64(len(corpus)))*100) / 100
	}

	rep := BenchReport{
		CorpusCases:     len(corpus),
		TotalClips:      totalClips,
		AvgClipsPerCase: avgClips,
		Scenes:          scenes,
		Variants:        variants,
		Cases:           cases,
	}
	if totalTP+totalFP > 0 {
		rep.AnnotatedTotal = totalTP + totalFP
		p := math.Round((float64(totalTP)/float64(totalTP+totalFP))*10000) / 10000
		rep.OverallPrecision = &p
	}
	return rep
}

func matchAnnotation(cl analyzer.Clip, anns []Annotation, used []bool) string {
	for i, a := range anns {
		if used[i] {
			continue
		}
		if a.Scene != "" && a.Scene != cl.Type {
			continue
		}
		if a.Variant != "" && a.Variant != cl.Variant {
			continue
		}
		if cl.StartSec <= a.EndSec+1.0 && a.StartSec <= cl.EndSec+1.0 {
			v := strings.ToLower(strings.TrimSpace(a.Verdict))
			if v == "tp" || v == "fp" {
				used[i] = true
				return v
			}
		}
	}
	return ""
}

// CompareBaseline checks current report against a recorded baseline within allowed relative drift (0 = exact).
func CompareBaseline(current, baseline BenchReport, maxDriftPct float64) []string {
	var diffs []string
	if current.CorpusCases != baseline.CorpusCases {
		diffs = append(diffs, fmt.Sprintf("corpus_cases changed: baseline=%d current=%d", baseline.CorpusCases, current.CorpusCases))
	}
	if maxDriftPct <= 0 && current.TotalClips != baseline.TotalClips {
		diffs = append(diffs, fmt.Sprintf("total_clips changed: baseline=%d current=%d", baseline.TotalClips, current.TotalClips))
	}
	allScenes := make(map[string]struct{})
	for k := range baseline.Scenes {
		allScenes[k] = struct{}{}
	}
	for k := range current.Scenes {
		allScenes[k] = struct{}{}
	}
	keys := make([]string, 0, len(allScenes))
	for k := range allScenes {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, k := range keys {
		bHits := baseline.Scenes[k].Hits
		cHits := current.Scenes[k].Hits
		if bHits == cHits {
			continue
		}
		if maxDriftPct <= 0 {
			diffs = append(diffs, fmt.Sprintf("scene %s hits changed: baseline=%d current=%d", k, bHits, cHits))
			continue
		}
		if bHits == 0 {
			// New scene appearing is tracked as info unless exact mode is requested.
			continue
		}
		drift := math.Abs(float64(cHits-bHits)) / float64(bHits) * 100.0
		if drift > maxDriftPct+1e-9 {
			diffs = append(diffs, fmt.Sprintf("scene %s hits drift %.1f%% exceeds %.1f%% (baseline=%d current=%d)", k, drift, maxDriftPct, bHits, cHits))
		}
	}

	allVariants := make(map[string]struct{})
	for k := range baseline.Variants {
		allVariants[k] = struct{}{}
	}
	for k := range current.Variants {
		allVariants[k] = struct{}{}
	}
	vkeys := make([]string, 0, len(allVariants))
	for k := range allVariants {
		vkeys = append(vkeys, k)
	}
	sort.Strings(vkeys)
	for _, k := range vkeys {
		bHits := baseline.Variants[k].Hits
		cHits := current.Variants[k].Hits
		if bHits == cHits {
			continue
		}
		if maxDriftPct <= 0 {
			diffs = append(diffs, fmt.Sprintf("variant %s hits changed: baseline=%d current=%d", k, bHits, cHits))
			continue
		}
		if bHits == 0 {
			continue
		}
		drift := math.Abs(float64(cHits-bHits)) / float64(bHits) * 100.0
		if drift > maxDriftPct+1e-9 {
			diffs = append(diffs, fmt.Sprintf("variant %s hits drift %.1f%% exceeds %.1f%% (baseline=%d current=%d)", k, drift, maxDriftPct, bHits, cHits))
		}
	}
	return diffs
}

// CheckPrecision enforces a minimum precision threshold on overall and annotated scenes.
func CheckPrecision(rep BenchReport, minPrecision float64) []string {
	if minPrecision <= 0 {
		return nil
	}
	if minPrecision > 1.0 {
		return []string{fmt.Sprintf("invalid min_precision %.4f: must be within (0, 1]", minPrecision)}
	}
	var errs []string
	if rep.OverallPrecision == nil {
		return []string{"precision gate enabled but no annotated clips were matched"}
	}
	if *rep.OverallPrecision < minPrecision {
		errs = append(errs, fmt.Sprintf("overall precision %.2f%% < %.2f%%", *rep.OverallPrecision*100, minPrecision*100))
	}
	keys := make([]string, 0, len(rep.Scenes))
	for k := range rep.Scenes {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		st := rep.Scenes[k]
		if st.Precision != nil && *st.Precision < minPrecision {
			errs = append(errs, fmt.Sprintf("scene %s precision %.2f%% < %.2f%% (tp=%d fp=%d)", k, *st.Precision*100, minPrecision*100, st.AnnotatedTP, st.AnnotatedFP))
		}
	}
	vkeys := make([]string, 0, len(rep.Variants))
	for k := range rep.Variants {
		vkeys = append(vkeys, k)
	}
	sort.Strings(vkeys)
	for _, k := range vkeys {
		st := rep.Variants[k]
		if st.Precision != nil && *st.Precision < minPrecision {
			errs = append(errs, fmt.Sprintf("variant %s precision %.2f%% < %.2f%% (tp=%d fp=%d)", k, *st.Precision*100, minPrecision*100, st.AnnotatedTP, st.AnnotatedFP))
		}
	}
	return errs
}

// FormatTable renders a concise human-readable summary of a BenchReport.
func FormatTable(rep BenchReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "scenebench: cases=%d total_clips=%d avg_clips=%.2f", rep.CorpusCases, rep.TotalClips, rep.AvgClipsPerCase)
	if rep.OverallPrecision != nil {
		fmt.Fprintf(&b, " precision=%.2f%% (%d annotated)", *rep.OverallPrecision*100, rep.AnnotatedTotal)
	}
	b.WriteByte('\n')

	keys := make([]string, 0, len(rep.Scenes))
	for k := range rep.Scenes {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if rep.Scenes[keys[i]].Hits != rep.Scenes[keys[j]].Hits {
			return rep.Scenes[keys[i]].Hits > rep.Scenes[keys[j]].Hits
		}
		return keys[i] < keys[j]
	})

	fmt.Fprintf(&b, "%-22s %-12s %5s %7s %7s %7s %10s\n", "SCENE", "LABEL_CN", "HITS", "MIN", "AVG", "MAX", "PRECISION")
	for _, k := range keys {
		st := rep.Scenes[k]
		prec := "-"
		if st.Precision != nil {
			prec = fmt.Sprintf("%.1f%%", *st.Precision*100)
		}
		fmt.Fprintf(&b, "%-22s %-12s %5d %7d %7.1f %7d %10s\n", st.Scene, st.LabelCN, st.Hits, st.MinScore, st.AvgScore, st.MaxScore, prec)
	}
	return b.String()
}

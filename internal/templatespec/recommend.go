package templatespec

import (
	"math"
	"sort"
)

// Recommendation is one server-ranked template suggestion for a match's highlights.
type Recommendation struct {
	TemplateID string   `json:"template_id"`
	Score      float64  `json:"score"`
	Reasons    []string `json:"reasons,omitempty"`
}

// RecommendTemplates deterministically ranks visible templates based on clip scene distribution
// and optional match-dynamic role arc (server-side SSOT; frontend only renders results).
func RecommendTemplates(specs []Spec, sceneCounts map[string]int, roleArc string) []Recommendation {
	if len(specs) == 0 {
		return nil
	}
	totalClips := 0
	for _, n := range sceneCounts {
		if n > 0 {
			totalClips += n
		}
	}

	recs := make([]Recommendation, 0, len(specs))
	for _, sp := range specs {
		if !sp.IsVisibleInPicker() {
			continue
		}
		score := 1.0
		var reasons []string
		if sp.IsDefault {
			score += 0.25
		}

		// Scene affinity weights declared directly in template.yaml.
		if totalClips > 0 && len(sp.SceneAffinity) > 0 {
			weighted := 0.0
			matchedScenes := make([]string, 0)
			for scene, cnt := range sceneCounts {
				if cnt <= 0 {
					continue
				}
				if w, ok := sp.SceneAffinity[scene]; ok && w != 0 {
					weighted += w * (float64(cnt) / float64(totalClips))
					if w > 0 {
						matchedScenes = append(matchedScenes, scene)
					}
				}
			}
			sort.Strings(matchedScenes)
			score += weighted
			if len(matchedScenes) > 0 {
				reasons = append(reasons, "scene_match:"+matchedScenes[0])
			}
		}

		// Optional role-arc tag affinity (lightweight tie-breaker, never overrides scene evidence).
		if roleArc != "" && len(sp.Tags) > 0 {
			for _, tag := range sp.Tags {
				if (roleArc == "steady_support" && (tag == "tactical" || tag == "esports" || tag == "clean")) ||
					((roleArc == "steady_core" || roleArc == "support_to_core") && (tag == "montage" || tag == "hype" || tag == "combat")) {
					score += 0.15
					reasons = append(reasons, "role_affinity:"+roleArc)
					break
				}
			}
		}

		recs = append(recs, Recommendation{
			TemplateID: sp.ID,
			Score:      math.Round(score*1000) / 1000,
			Reasons:    reasons,
		})
	}

	sort.SliceStable(recs, func(i, j int) bool {
		if recs[i].Score != recs[j].Score {
			return recs[i].Score > recs[j].Score
		}
		return recs[i].TemplateID < recs[j].TemplateID
	})
	return recs
}

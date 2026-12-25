package jobs

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/j9kkk/dotamoment/internal/analyzer"
)

func TestBuildPreviewResponsePropagatesTagsAndCamera(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer store.Close()

	srv := &Server{Store: store}
	win := true
	h := &analyzer.Highlights{
		MatchID:          9135204570,
		Steam32ID:        172287252,
		HeroName:         "npc_dota_hero_invoker",
		HeroCN:           "祈求者",
		Kills:            5,
		Deaths:           0,
		Assists:          12,
		Win:              &win,
		MatchDurationSec: 1342.5,
		Clips: []analyzer.Clip{
			{
				ID:        "clip-1",
				Type:      "skillshot_kill",
				Label:     "SKILLSHOT KILL",
				StartTick: 22416,
				EndTick:   22866,
				StartSec:  747.2,
				EndSec:    762.2,
				Score:     74,
				Tags:      []string{"long_range", "blink_read"},
				Camera: &analyzer.CameraPlan{
					Mode:   analyzer.ViewModePlayerView,
					Reason: "rule:skillshot_long_range",
				},
			},
			{
				ID:        "clip-2",
				Type:      "double_kill",
				Label:     "DOUBLE KILL",
				StartTick: 24324,
				EndTick:   24774,
				StartSec:  810.8,
				EndSec:    825.8,
				Score:     48,
			},
		},
	}

	// 默认关闭 ALLOW_PLAYER_VIEW：preview 响应自动将 player_view 规范化为 hero_chase，保留 Reason。
	resp := srv.buildPreviewResponse(h.MatchID, h.Steam32ID, h, false)
	if len(resp.Clips) != 2 {
		t.Fatalf("expected 2 clips, got %d", len(resp.Clips))
	}
	c0 := resp.Clips[0]
	if len(c0.Tags) != 2 || c0.Tags[0] != "long_range" || c0.Tags[1] != "blink_read" {
		t.Fatalf("unexpected tags: %+v", c0.Tags)
	}
	if c0.Camera == nil || c0.Camera.Mode != analyzer.ViewModeHeroChase || c0.Camera.Reason != "rule:skillshot_long_range" {
		t.Fatalf("unexpected default camera: %+v", c0.Camera)
	}
	c1 := resp.Clips[1]
	if len(c1.Tags) != 0 || c1.Camera != nil {
		t.Fatalf("expected empty tags/nil camera on clip-2, got tags=%+v camera=%+v", c1.Tags, c1.Camera)
	}

	// 开启 ALLOW_PLAYER_VIEW=1 时保留 player_view。
	t.Setenv("ALLOW_PLAYER_VIEW", "1")
	respPV := srv.buildPreviewResponse(h.MatchID, h.Steam32ID, h, false)
	if respPV.Clips[0].Camera == nil || respPV.Clips[0].Camera.Mode != analyzer.ViewModePlayerView || respPV.Clips[0].Camera.Reason != "rule:skillshot_long_range" {
		t.Fatalf("expected player_view when ALLOW_PLAYER_VIEW=1, got %+v", respPV.Clips[0].Camera)
	}

	raw, err := json.Marshal(resp)
	if err != nil {
		t.Fatalf("marshal preview response: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("unmarshal preview response: %v", err)
	}
	rawClips := parsed["clips"].([]any)
	m0 := rawClips[0].(map[string]any)
	m1 := rawClips[1].(map[string]any)
	if _, ok := m0["tags"]; !ok {
		t.Fatalf("expected tags key in clip-1 JSON")
	}
	if _, ok := m0["camera"]; !ok {
		t.Fatalf("expected camera key in clip-1 JSON")
	}
	if _, ok := m1["tags"]; ok {
		t.Fatalf("expected tags omitted in clip-2 JSON")
	}
	if _, ok := m1["camera"]; ok {
		t.Fatalf("expected camera omitted in clip-2 JSON")
	}
}

func TestBuildPreviewResponsePropagatesSummaryAndKeyEventDesc(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer store.Close()

	srv := &Server{Store: store}
	win := true
	h := &analyzer.Highlights{
		MatchID:          9096739298,
		Steam32ID:        172287252,
		HeroName:         "npc_dota_hero_invoker",
		HeroCN:           "祈求者",
		Kills:            13,
		Deaths:           6,
		Assists:          14,
		Win:              &win,
		MatchDurationSec: 2350,
		Clips: []analyzer.Clip{
			{
				ID:        "clip-1",
				Type:      "skirmish",
				Label:     "SKIRMISH",
				Summary:   "河道连续收割敌方双核并拿下残血反杀",
				StartTick: 18000,
				EndTick:   18600,
				StartSec:  600,
				EndSec:    620,
				Score:     72,
				Tags:      []string{"skirmish", "underleveled"},
				KeyEvents: []analyzer.KeyEvent{
					{Sec: 604, Type: "cast", Role: analyzer.KeyEventRoleSetup, Desc: "陨石吹风起手留人"},
					{Sec: 609, Type: "kill", Role: analyzer.KeyEventRoleClimax, Target: "npc_dota_hero_lion", Desc: "天火斩杀莱恩"},
				},
			},
			{
				ID:        "clip-2",
				Type:      "double_kill",
				Label:     "DOUBLE KILL",
				StartTick: 24000,
				EndTick:   24500,
				StartSec:  800,
				EndSec:    816,
				Score:     50,
			},
		},
	}

	resp := srv.buildPreviewResponse(h.MatchID, h.Steam32ID, h, false)
	if len(resp.Clips) != 2 {
		t.Fatalf("expected 2 clips, got %d", len(resp.Clips))
	}
	c0 := resp.Clips[0]
	if c0.LabelCN != "连续收割" {
		t.Fatalf("expected LabelCN=连续收割, got %q", c0.LabelCN)
	}
	if c0.Summary != "河道连续收割敌方双核并拿下残血反杀" {
		t.Fatalf("unexpected Summary: %q", c0.Summary)
	}
	if len(c0.KeyEvents) != 2 || c0.KeyEvents[0].Desc != "陨石吹风起手留人" || c0.KeyEvents[1].Desc != "天火斩杀莱恩" {
		t.Fatalf("unexpected KeyEvents: %+v", c0.KeyEvents)
	}

	raw, err := json.Marshal(resp)
	if err != nil {
		t.Fatalf("marshal preview response: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("unmarshal preview response: %v", err)
	}
	rawClips := parsed["clips"].([]any)
	m0 := rawClips[0].(map[string]any)
	m1 := rawClips[1].(map[string]any)
	if m0["summary"] != "河道连续收割敌方双核并拿下残血反杀" {
		t.Fatalf("expected summary in clip-1 JSON, got %v", m0["summary"])
	}
	evs := m0["key_events"].([]any)
	if evs[1].(map[string]any)["desc"] != "天火斩杀莱恩" {
		t.Fatalf("expected key_events[1].desc in JSON, got %v", evs[1])
	}
	if _, ok := m1["summary"]; ok {
		t.Fatalf("expected empty summary omitted in clip-2 JSON")
	}

	// Verify CustomClipReq preserves Type, Tags, Camera, Summary through Normalize/Equal & toAnalyzerCustomClips
	// (default migrates player_view -> hero_chase while keeping reason; ALLOW_PLAYER_VIEW=1 keeps player_view).
	cam := &analyzer.CameraPlan{Mode: analyzer.ViewModePlayerView, Reason: "rule:skillshot_long_range"}
	rawOpts := &RenderOptions{
		CustomClips: []CustomClipReq{
			{
				StartSec: 600,
				EndSec:   620,
				Label:    "SKIRMISH",
				Type:     "skirmish",
				Tags:     []string{"skirmish", "underleveled"},
				Camera:   cam,
				Summary:  "河道连续收割敌方双核",
			},
		},
		ClipSource: "preview",
	}
	opts := rawOpts.Normalize()
	if !opts.Equal(opts) {
		t.Fatalf("expected normalized RenderOptions to equal itself")
	}
	inputs := toAnalyzerCustomClips(opts.CustomClips)
	if len(inputs) != 1 || inputs[0].Type != "skirmish" || inputs[0].Summary != "河道连续收割敌方双核" ||
		len(inputs[0].Tags) != 2 || inputs[0].Camera == nil ||
		inputs[0].Camera.Mode != analyzer.ViewModeHeroChase || inputs[0].Camera.Reason != "rule:skillshot_long_range" {
		t.Fatalf("toAnalyzerCustomClips did not normalize default metadata as expected: %+v", inputs)
	}

	t.Setenv("ALLOW_PLAYER_VIEW", "1")
	optsPV := rawOpts.Normalize()
	inputsPV := toAnalyzerCustomClips(optsPV.CustomClips)
	if len(inputsPV) != 1 || inputsPV[0].Camera == nil || inputsPV[0].Camera.Mode != analyzer.ViewModePlayerView {
		t.Fatalf("toAnalyzerCustomClips should preserve player_view under ALLOW_PLAYER_VIEW=1: %+v", inputsPV)
	}
}

func TestBuildPreviewResponseIncludesRoleProfileAndRecommendedTemplates(t *testing.T) {
	srv := &Server{
		TemplatesDir: filepath.Join("..", "..", "templates"),
	}
	h := &analyzer.Highlights{
		MatchID:   999002,
		Steam32ID: 170896543,
		HeroName:  "npc_dota_hero_rubick",
		HeroCN:    "拉比克",
		RoleProfile: &analyzer.RoleProfile{
			Early:      "support",
			Late:       "support",
			Arc:        "steady_support",
			Confidence: 0.88,
		},
		Clips: []analyzer.Clip{
			{ID: "clip-1", Type: "clutch_save", Label: "CLUTCH SAVE", Score: 75, StartSec: 300, EndSec: 315},
			{ID: "clip-2", Type: "teamfight", Label: "TEAMFIGHT", Score: 70, StartSec: 600, EndSec: 620},
		},
	}

	resp := srv.buildPreviewResponse(h.MatchID, h.Steam32ID, h, false)
	if resp.RoleProfile == nil || resp.RoleProfile.Arc != "steady_support" {
		t.Fatalf("expected RoleProfile steady_support, got %+v", resp.RoleProfile)
	}
	if len(resp.RecommendedTemplates) == 0 {
		t.Fatalf("expected non-empty RecommendedTemplates from server-side recommender")
	}
	for _, rec := range resp.RecommendedTemplates {
		if rec.TemplateID == "" || rec.Score <= 0 {
			t.Fatalf("invalid recommendation entry: %+v", rec)
		}
	}
}

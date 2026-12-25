package jobs

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/j9kkk/dotamoment/internal/analyzer"
)

func TestClipsSignature_ProfileBoundAndIDIndependent(t *testing.T) {
	// 1. 签名必须包含 recorder_profile 且不包含按位置编号的 clip.id（改 ID 不雪崩，改录制参数必失效）。
	hNoCues := &analyzer.Highlights{
		MatchID:   96001,
		Steam32ID: 10001,
		Clips: []analyzer.Clip{
			{
				ID:        "clip-1",
				StartTick: 1000,
				EndTick:   1600,
				Camera:    &analyzer.CameraPlan{Mode: analyzer.ViewModeHeroChase},
			},
		},
	}
	hRenamedID := &analyzer.Highlights{
		MatchID:   96001,
		Steam32ID: 10001,
		Clips: []analyzer.Clip{
			{
				ID:        "clip-9",
				StartTick: 1000,
				EndTick:   1600,
				Camera:    &analyzer.CameraPlan{Mode: analyzer.ViewModeHeroChase},
			},
		},
	}
	sig1 := ClipsSignature(hNoCues)
	if len(sig1) != 64 {
		t.Fatalf("expected 64-char sha256 signature, got %q", sig1)
	}
	if sig2 := ClipsSignature(hRenamedID); sig2 != sig1 {
		t.Fatalf("renaming clip.id must not invalidate signature: got=%s want=%s", sig2, sig1)
	}
	// Changing recorder_profile (e.g. fps or hud_mode) must change the signature.
	otherProf := DefaultRecorderProfile()
	otherProf.FPS = 30
	if sig30 := ComputeClipsSignature(hNoCues, otherProf); sig30 == sig1 {
		t.Fatalf("different recorder_profile fps must produce different signature")
	}

	// 2. 含 cues 时按 (at_ms, mode, slot, shoulder) 规范化排序，顺序无关。
	slot128 := 128
	hWithCues := &analyzer.Highlights{
		MatchID:   96001,
		Steam32ID: 10001,
		Clips: []analyzer.Clip{
			{
				ID:        "clip-1",
				StartTick: 1000,
				EndTick:   1600,
				Camera: &analyzer.CameraPlan{
					Mode: analyzer.ViewModePlayerView,
					Cues: []analyzer.CameraCue{
						{AtSec: 4.25, Mode: analyzer.ViewModeDirected, SubjectSlot: &slot128, ShoulderView: true},
						{AtSec: 2.1, Mode: analyzer.ViewModeHeroChase},
					},
				},
			},
		},
	}
	hWithCuesSwapped := &analyzer.Highlights{
		MatchID:   96001,
		Steam32ID: 10001,
		Clips: []analyzer.Clip{
			{
				ID:        "clip-2",
				StartTick: 1000,
				EndTick:   1600,
				Camera: &analyzer.CameraPlan{
					Mode: analyzer.ViewModePlayerView,
					Cues: []analyzer.CameraCue{
						{AtSec: 2.1, Mode: analyzer.ViewModeHeroChase},
						{AtSec: 4.25, Mode: analyzer.ViewModeDirected, SubjectSlot: &slot128, ShoulderView: true},
					},
				},
			},
		},
	}
	if gotA, gotB := ClipsSignature(hWithCues), ClipsSignature(hWithCuesSwapped); gotA != gotB || gotA == sig1 {
		t.Fatalf("canonical cues signature mismatch: A=%s B=%s noCues=%s", gotA, gotB, sig1)
	}

	// 3. MatchesLocalMasterTape 严格比对 camera.cues 与 recorder_profile。
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	// 本地母带无 cues -> 命中 hNoCues，不命中 hWithCues。
	writeFakeLocalMaster(t, store, hNoCues)
	jobNoCues := &Job{MatchID: 96001, Steam32ID: 10001, Highlights: hNoCues}
	jobWithCues := &Job{MatchID: 96001, Steam32ID: 10001, Highlights: hWithCues}
	if !store.MatchesLocalMasterTape(jobNoCues) {
		t.Fatalf("无 cues 任务应命中无 cues 本地母带")
	}
	if store.MatchesLocalMasterTape(jobWithCues) {
		t.Fatalf("含 cues 任务不应误命中无 cues 本地母带")
	}

	// 写入带匹配 camera.cues 的 timeline.json -> 应命中！
	dir := filepath.Join(store.ClipsDir(), masterTapeKey(96001, 10001))
	tlWithCues := map[string]any{
		"schema_version": 1,
		"match_id":       96001,
		"steam32_id":     10001,
		"hud_mode":       "clean",
		"size":           "1920x1080",
		"fps":            60,
		"clips": []map[string]any{
			{
				"id":          "clip-1",
				"file":        "clip-01.mp4",
				"start_tick":  1000,
				"end_tick":    1600,
				"camera_mode": "player_view",
				"camera": map[string]any{
					"mode": "player_view",
					"cues": []map[string]any{
						{"at_sec": 2.1, "mode": "hero_chase"},
						{"at_sec": 4.25, "mode": "directed", "subject_slot": 128, "shoulder_view": true},
					},
				},
			},
		},
	}
	raw, _ := json.Marshal(tlWithCues)
	if err := os.WriteFile(filepath.Join(dir, "timeline.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if !store.MatchesLocalMasterTape(jobWithCues) {
		t.Fatalf("含匹配 camera.cues 的本地母带应命中")
	}
}

func TestTemplatesMetadataAndDeclarativeETAMontage(t *testing.T) {
	dir := t.TempDir()
	// pro-cast-16x9 名称不含 montage/combat/rush，但声明 editing.mode: montage (preset: pro_cast) 与 callout.enabled: true
	writeTemplateYAML(t, dir, "pro-cast-16x9", `spec_version: 2
id: pro-cast-16x9
name: "赛事纯享解说 (16:9)"
description: "赛事纯享"
tier: free
extra_credits: 0
status: ga
is_default: false
canvas:
  width: 1920
  height: 1080
  fps: 60
layout:
  mode: fit
  crop_width_ratio: 1.0
  blur_sigma: 0
  fg_y_ratio: 0.5
transition:
  type: smoothleft
  duration_sec: 0.30
badge:
  enabled: true
  position: top_left
  margin_x: 56
  margin_y: 48
  accent_color: "#38bdf8"
editing:
  mode: montage
  preset: pro_cast
callout:
  enabled: true
`)
	// standard-plain-16x9 未配置 callout（默认 false）且 editing.mode: none
	writeTemplateYAML(t, dir, "standard-plain-16x9", `spec_version: 2
id: standard-plain-16x9
name: "标准模板 (16:9)"
description: "标准模板"
tier: free
extra_credits: 0
status: ga
is_default: true
canvas:
  width: 1920
  height: 1080
  fps: 60
layout:
  mode: fit
  crop_width_ratio: 1.0
  blur_sigma: 0
  fg_y_ratio: 0.5
transition:
  type: fade
  duration_sec: 0.30
badge:
  enabled: false
  position: top_left
  margin_x: 0
  margin_y: 0
  accent_color: "#ffffff"
editing:
  mode: none
  preset: none
`)

	list, _, loaded := LoadTemplates(dir)
	if !loaded || len(list) != 2 {
		t.Fatalf("expected 2 templates loaded, got loaded=%v list=%+v", loaded, list)
	}
	byID := map[string]Template{}
	for _, tpl := range list {
		byID[tpl.ID] = tpl
	}
	if !byID["pro-cast-16x9"].IsMontage || byID["pro-cast-16x9"].EditingMode != "montage" || byID["pro-cast-16x9"].EditingPreset != "pro_cast" || !byID["pro-cast-16x9"].CalloutEnabled {
		t.Fatalf("pro-cast-16x9 声明式元数据异常: %+v", byID["pro-cast-16x9"])
	}
	if byID["standard-plain-16x9"].IsMontage || byID["standard-plain-16x9"].EditingMode != "none" || byID["standard-plain-16x9"].CalloutEnabled {
		t.Fatalf("standard-plain-16x9 声明式元数据异常: %+v", byID["standard-plain-16x9"])
	}

	// 验证 ETACalculator 优先使用声明式元数据（而非硬编码名称启发式）。
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	calc := NewETACalculator(store)
	// 未配置目录时回退 isMontageTemplateID：pro-cast-16x9 返回 false
	if calc.isMontageTemplate("pro-cast-16x9") {
		t.Fatalf("未加载模板目录时 pro-cast-16x9 应回退启发式 false")
	}
	// 绑定模板目录后应自动识别 pro-cast-16x9 为混剪模板、standard-plain-16x9 为非混剪模板
	calc.SetTemplatesDir(dir)
	if !calc.isMontageTemplate("pro-cast-16x9") {
		t.Fatalf("加载模板目录后 pro-cast-16x9 应依据 editing.mode 识别为 montage")
	}
	if calc.isMontageTemplate("standard-plain-16x9") {
		t.Fatalf("standard-plain-16x9 不应被识别为 montage")
	}
	b := etaBaselines{avgReuseStandard: 30, avgReuseMontageSec: 65}
	if got := calc.reuseRenderSec("pro-cast-16x9", b); got != 65 {
		t.Fatalf("pro-cast-16x9 reuseRenderSec 期望 65，实际 %d", got)
	}
	if got := calc.reuseRenderSec("standard-plain-16x9", b); got != 30 {
		t.Fatalf("standard-plain-16x9 reuseRenderSec 期望 30，实际 %d", got)
	}
}

func TestShowCalloutOption_ComposeOnlyDedupAndWorkerPassThrough(t *testing.T) {
	srv, ts, store := newTestServer(t)
	blockAnalysis(t, srv)

	// 1. 提交 show_callout=true
	resp1, b1 := doJSON(t, ts, http.MethodPost, "/api/jobs", map[string]any{
		"match_id":     97001,
		"steam32_id":   10001,
		"template_id":  DefaultTemplateID,
		"show_callout": true,
	})
	if resp1.StatusCode != http.StatusOK || b1["reused"] != nil {
		t.Fatalf("首次提交 show_callout=true 应新建任务: %d %v", resp1.StatusCode, b1)
	}
	id1, _ := b1["job_id"].(string)

	// 2. 相同 show_callout=true -> 命中去重
	resp2, b2 := doJSON(t, ts, http.MethodPost, "/api/jobs", map[string]any{
		"match_id":     97001,
		"steam32_id":   10001,
		"template_id":  DefaultTemplateID,
		"show_callout": true,
	})
	if resp2.StatusCode != http.StatusOK || b2["reused"] != true || b2["job_id"] != id1 {
		t.Fatalf("相同 show_callout=true 应去重复用 %s: %d %v", id1, resp2.StatusCode, b2)
	}

	// 3. 切换 show_callout=false -> 不应复用，应新建独立任务
	resp3, b3 := doJSON(t, ts, http.MethodPost, "/api/jobs", map[string]any{
		"match_id":     97001,
		"steam32_id":   10001,
		"template_id":  DefaultTemplateID,
		"show_callout": false,
	})
	if resp3.StatusCode != http.StatusOK || b3["reused"] != nil {
		t.Fatalf("不同 show_callout=false 应新建任务: %d %v", resp3.StatusCode, b3)
	}
	id2, _ := b3["job_id"].(string)
	if id2 == "" || id2 == id1 {
		t.Fatalf("show_callout=false 应生成新 job_id: %v", b3)
	}

	// 4. 推入 ready_to_render 后，Worker claim 应透传 render_options.show_callout=false，且不影响本地母带命中。
	h := makeSampleHighlights(97001, 10001)
	writeFakeLocalMaster(t, store, h)
	if err := store.SetReadyToRender(id2, h, "/tmp/97001.dem"); err != nil {
		t.Fatal(err)
	}
	job2, _ := store.Get(id2)
	if !store.MatchesLocalMasterTape(job2) {
		t.Fatalf("show_callout 是纯合成选项，不应使母带失效")
	}

	claimResp, claimBody := doJSON(t, ts, http.MethodPost, "/api/worker/claim", nil)
	if claimResp.StatusCode != http.StatusOK || claimBody["job_id"] != id2 {
		t.Fatalf("worker claim 失败: %d %v", claimResp.StatusCode, claimBody)
	}
	ro, _ := claimBody["render_options"].(map[string]any)
	if ro == nil || ro["show_callout"] != false {
		t.Fatalf("worker claim 应透传 render_options.show_callout=false，实际 %+v", ro)
	}
}

func TestPreviewResponsePreservesLabelCN(t *testing.T) {
	srv, ts, store := newTestServer(t)
	now := time.Now()
	h := &analyzer.Highlights{
		MatchID:   98001,
		Steam32ID: 12345,
		HeroName:  "npc_dota_hero_rubick",
		HeroCN:    "拉比克",
		TickRate:  30,
		Clips: []analyzer.Clip{
			{
				ID:        "clip-1",
				Type:      analyzer.TypeClutchInterrupt,
				Label:     analyzer.LabelClutchInterrupt,
				LabelCN:   "极限断大",
				Summary:   "极限打断谜团黑洞",
				StartTick: 300,
				EndTick:   600,
				StartSec:  10,
				EndSec:    20,
				Score:     58,
			},
			{
				ID:        "clip-2",
				Type:      analyzer.TypeTPCountergank,
				Label:     analyzer.LabelTPCountergank,
				LabelCN:   "千里支援",
				Summary:   "千里传送支援落地反打",
				StartTick: 900,
				EndTick:   1200,
				StartSec:  30,
				EndSec:    40,
				Score:     56,
			},
		},
	}
	if err := store.UpsertPreview(98001, 12345, h, "/tmp/98001.dem", now, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}

	resp, body := doJSON(t, ts, http.MethodPost, "/api/matches/98001/preview", map[string]any{
		"steam32_id": 12345,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("preview failed: %d %v", resp.StatusCode, body)
	}
	clips, _ := body["clips"].([]any)
	if len(clips) != 2 {
		t.Fatalf("expected 2 clips, got %v", body)
	}
	c0 := clips[0].(map[string]any)
	c1 := clips[1].(map[string]any)
	if c0["label_cn"] != "极限断大" || c1["label_cn"] != "千里支援" {
		t.Fatalf("preview label_cn 未保留: c0=%v c1=%v", c0, c1)
	}
	_ = srv
}

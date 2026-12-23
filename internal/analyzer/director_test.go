package analyzer

import (
	"encoding/json"
	"testing"
)

func TestCameraDirectorPrecedence(t *testing.T) {
	// L4 DefaultMode: 无规则命中时默认 hero_chase。
	dDefault := NewCameraDirector(DefaultDirectorConfig())
	p := dDefault.Plan(Clip{Type: TypeDoubleKill, Tags: []string{"multikill"}}, nil)
	if p == nil || p.Mode != ViewModeHeroChase || p.Reason != "default" {
		t.Fatalf("L4 默认应为 hero_chase，实际 %+v", p)
	}

	// L2 Rules: long_range / offscreen_kill / blink_read 自动切 player_view。
	for _, tag := range []string{"long_range", "offscreen_kill", "blink_read"} {
		plan := dDefault.Plan(Clip{Type: TypeSoloKill, Tags: []string{tag}}, nil)
		if plan == nil || plan.Mode != ViewModePlayerView {
			t.Fatalf("标签 %q 应触发 player_view，实际 %+v", tag, plan)
		}
	}

	// L3 SceneDefaults: 无 L2 规则命中时按场景类型默认切换；命中 L2 规则时 L2 优先于 L3。
	cfgL3 := DefaultDirectorConfig()
	cfgL3.SceneDefaults = map[string]ViewMode{
		TypeTeamfight: ViewModeDirected,
	}
	dL3 := NewCameraDirector(cfgL3)
	if plan := dL3.Plan(Clip{Type: TypeTeamfight, Tags: []string{"teamfight"}}, nil); plan.Mode != ViewModeDirected {
		t.Fatalf("L3 SceneDefaults 应返回 directed，实际 %+v", plan)
	}
	if plan := dL3.Plan(Clip{Type: TypeTeamfight, Tags: []string{"teamfight", "long_range"}}, nil); plan.Mode != ViewModePlayerView {
		t.Fatalf("L2 Rules 应优先于 L3 SceneDefaults，实际 %+v", plan)
	}

	// L1 ForceMode: 强制覆盖全部下层策略。
	cfgL1 := cfgL3
	cfgL1.ForceMode = ViewModeFree
	dL1 := NewCameraDirector(cfgL1)
	if plan := dL1.Plan(Clip{Type: TypeTeamfight, Tags: []string{"long_range"}}, nil); plan.Mode != ViewModeFree || plan.Reason != "force_mode" {
		t.Fatalf("L1 ForceMode 应压制全部规则，实际 %+v", plan)
	}
}

func TestClipCameraAndKeyEventJSONBackwardCompatibility(t *testing.T) {
	// 旧结构零值字段必须因 omitempty 省略。
	legacy := Clip{
		ID:        "clip-1",
		Type:      TypeTripleKill,
		Label:     LabelTripleKill,
		StartTick: 100,
		EndTick:   400,
		StartSec:  10,
		EndSec:    20,
		Score:     50,
		KeyEvents: []KeyEvent{{Sec: 15, Type: "kill", Target: "npc_dota_hero_axe"}},
	}
	raw, err := json.Marshal(legacy)
	if err != nil {
		t.Fatalf("序列化失败: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("反序列化失败: %v", err)
	}
	for _, omitted := range []string{"tags", "camera"} {
		if _, exists := m[omitted]; exists {
			t.Fatalf("零值字段 %q 不应出现: %s", omitted, string(raw))
		}
	}
	kes := m["key_events"].([]any)[0].(map[string]any)
	for _, omitted := range []string{"role", "weight", "detail", "target_slot"} {
		if _, exists := kes[omitted]; exists {
			t.Fatalf("KeyEvent 零值字段 %q 不应出现: %s", omitted, string(raw))
		}
	}

	// 新字段完整 round-trip。
	slot := 128
	enriched := legacy
	enriched.Tags = []string{"long_range", "multikill"}
	enriched.Camera = &CameraPlan{
		Mode:   ViewModePlayerView,
		Reason: "rule:long_range_or_offscreen",
		Cues:   []CameraCue{{AtSec: 14.5, Mode: ViewModePlayerView, SubjectSlot: &slot}},
	}
	enriched.KeyEvents = []KeyEvent{{
		Sec:        15,
		Type:       "kill",
		Target:     "npc_dota_hero_axe",
		Role:       KeyEventRoleClimax,
		Weight:     5.0,
		Detail:     "invoker_sun_strike",
		TargetSlot: &slot,
	}}
	raw2, err := json.Marshal(enriched)
	if err != nil {
		t.Fatalf("v3 序列化失败: %v", err)
	}
	var decoded Clip
	if err := json.Unmarshal(raw2, &decoded); err != nil {
		t.Fatalf("v3 反序列化失败: %v", err)
	}
	if decoded.Camera == nil || decoded.Camera.Mode != ViewModePlayerView || len(decoded.Camera.Cues) != 1 || *decoded.Camera.Cues[0].SubjectSlot != 128 {
		t.Fatalf("CameraPlan round-trip 失败: %+v", decoded.Camera)
	}
	if len(decoded.Tags) != 2 || decoded.KeyEvents[0].Role != KeyEventRoleClimax || *decoded.KeyEvents[0].TargetSlot != 128 {
		t.Fatalf("新字段 round-trip 失败: %+v", decoded)
	}
}

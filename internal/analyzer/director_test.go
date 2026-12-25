package analyzer

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestAllowPlayerViewEnabled(t *testing.T) {
	cases := []struct {
		val  string
		want bool
	}{
		{"", false},
		{"0", false},
		{"false", false},
		{"no", false},
		{"off", false},
		{"random", false},
		{"1", true},
		{"true", true},
		{"TRUE", true},
		{" Yes ", true},
		{"on", true},
		{" ON ", true},
	}
	for _, tc := range cases {
		t.Setenv("ALLOW_PLAYER_VIEW", tc.val)
		if got := AllowPlayerViewEnabled(); got != tc.want {
			t.Fatalf("ALLOW_PLAYER_VIEW=%q: got %v, want %v", tc.val, got, tc.want)
		}
	}
}

func TestCameraDirectorPrecedence(t *testing.T) {
	t.Run("default_disables_player_view", func(t *testing.T) {
		t.Setenv("ALLOW_PLAYER_VIEW", "")
		// L4 DefaultMode: 无规则命中时默认 hero_chase。
		dDefault := NewCameraDirector(DefaultDirectorConfig())
		p := dDefault.Plan(Clip{Type: TypeDoubleKill, Tags: []string{"multikill"}}, nil)
		if p == nil || p.Mode != ViewModeHeroChase || p.Reason != "default" {
			t.Fatalf("L4 默认应为 hero_chase，实际 %+v", p)
		}

		// L2 Rules: long_range / offscreen_kill / blink_read 默认使用 hero_chase，保留 rule:skillshot_long_range。
		for _, tag := range []string{"long_range", "offscreen_kill", "blink_read"} {
			plan := dDefault.Plan(Clip{Type: TypeSoloKill, Tags: []string{tag}}, nil)
			if plan == nil || plan.Mode != ViewModeHeroChase || plan.Reason != "rule:skillshot_long_range" || len(plan.Cues) != 0 {
				t.Fatalf("标签 %q 默认应返回 hero_chase + rule:skillshot_long_range 且无 cue，实际 %+v", tag, plan)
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
		if plan := dL3.Plan(Clip{Type: TypeTeamfight, Tags: []string{"teamfight", "long_range"}}, nil); plan.Mode != ViewModeHeroChase || plan.Reason != "rule:skillshot_long_range" {
			t.Fatalf("L2 Rules 应优先于 L3 SceneDefaults 并返回 hero_chase (rule:skillshot_long_range)，实际 %+v", plan)
		}

		// L1 ForceMode: 强制覆盖全部下层策略（即使强制 player_view 也保留）。
		cfgL1 := cfgL3
		cfgL1.ForceMode = ViewModeFree
		dL1 := NewCameraDirector(cfgL1)
		if plan := dL1.Plan(Clip{Type: TypeTeamfight, Tags: []string{"long_range"}}, nil); plan.Mode != ViewModeFree || plan.Reason != "force_mode" {
			t.Fatalf("L1 ForceMode 应压制全部规则，实际 %+v", plan)
		}
		cfgL1PV := cfgL3
		cfgL1PV.ForceMode = ViewModePlayerView
		dL1PV := NewCameraDirector(cfgL1PV)
		if plan := dL1PV.Plan(Clip{Type: TypeTeamfight, Tags: []string{"long_range"}}, nil); plan.Mode != ViewModePlayerView || plan.Reason != "force_mode" {
			t.Fatalf("L1 ForceMode=player_view 应保持最高优先级，实际 %+v", plan)
		}
	})

	t.Run("allow_player_view_env_restores_legacy_mode", func(t *testing.T) {
		t.Setenv("ALLOW_PLAYER_VIEW", "1")
		dDefault := NewCameraDirector(DefaultDirectorConfig())
		for _, tag := range []string{"long_range", "offscreen_kill", "blink_read"} {
			plan := dDefault.Plan(Clip{Type: TypeSoloKill, Tags: []string{tag}}, nil)
			if plan == nil || plan.Mode != ViewModePlayerView || plan.Reason != "rule:skillshot_long_range" {
				t.Fatalf("ALLOW_PLAYER_VIEW=1 时标签 %q 应触发 player_view，实际 %+v", tag, plan)
			}
		}

		cfgL3 := DefaultDirectorConfig()
		cfgL3.SceneDefaults = map[string]ViewMode{TypeTeamfight: ViewModeDirected}
		dL3 := NewCameraDirector(cfgL3)
		if plan := dL3.Plan(Clip{Type: TypeTeamfight, Tags: []string{"teamfight", "long_range"}}, nil); plan.Mode != ViewModePlayerView {
			t.Fatalf("ALLOW_PLAYER_VIEW=1 时 L2 Rules 应优先于 L3 并返回 player_view，实际 %+v", plan)
		}
	})

	t.Run("runtime_env_toggle_consistent_on_preconstructed_director", func(t *testing.T) {
		// 先在 ALLOW_PLAYER_VIEW 未设时构造 CameraDirector，再在运行时切换环境变量，
		// 验证 L2 规则与 L2b/L3/L4 行为完全一致。
		t.Setenv("ALLOW_PLAYER_VIEW", "")
		t.Setenv("ENABLE_CAMERA_CUES", "1")
		d := NewCameraDirector(DefaultDirectorConfig())
		clip := Clip{
			Type:      TypeSkillshotKill,
			StartSec:  100,
			EndSec:    110,
			Tags:      []string{"long_range"},
			KeyEvents: []KeyEvent{{Sec: 105.5, Type: "kill", Role: KeyEventRoleClimax}},
		}
		if p := d.Plan(clip, nil); p.Mode != ViewModeHeroChase || p.Reason != "rule:skillshot_long_range" || len(p.Cues) != 0 {
			t.Fatalf("运行时关闭开关应降级为 hero_chase 且无 cue，实际 %+v", p)
		}

		t.Setenv("ALLOW_PLAYER_VIEW", "1")
		if p := d.Plan(clip, nil); p.Mode != ViewModePlayerView || p.Reason != "rule:skillshot_long_range" || len(p.Cues) != 1 {
			t.Fatalf("同一实例在运行时开启 ALLOW_PLAYER_VIEW=1 应输出 player_view + cue，实际 %+v", p)
		}

		t.Setenv("ALLOW_PLAYER_VIEW", "0")
		if p := d.Plan(clip, nil); p.Mode != ViewModeHeroChase || p.Reason != "rule:skillshot_long_range" || len(p.Cues) != 0 {
			t.Fatalf("同一实例在运行时重新关闭 ALLOW_PLAYER_VIEW=0 应再次降级为 hero_chase，实际 %+v", p)
		}
	})
}

func TestNormalizeCameraPlanAndIdempotency(t *testing.T) {
	t.Run("nil_returns_nil", func(t *testing.T) {
		if got := NormalizeCameraPlan(nil); got != nil {
			t.Fatalf("nil 应返回 nil，实际 %+v", got)
		}
	})

	t.Run("migrates_player_view_and_filters_redundant_hero_chase_cues", func(t *testing.T) {
		t.Setenv("ALLOW_PLAYER_VIEW", "")
		slot := 128
		orig := &CameraPlan{
			Mode:   ViewModePlayerView,
			Reason: "rule:skillshot_long_range",
			Cues: []CameraCue{
				{AtSec: 2.5, Mode: ViewModeHeroChase},                         // redundant -> drop
				{AtSec: 3.5, Mode: ViewModePlayerView},                        // becomes redundant hero_chase -> drop
				{AtSec: 4.5, Mode: ViewModePlayerView, SubjectSlot: &slot},    // becomes hero_chase with slot -> keep
				{AtSec: 6.5, Mode: ViewModeHeroChase, ShoulderView: true},     // shoulder view -> keep
				{AtSec: 8.5, Mode: ViewModeDirected},                          // other mode -> keep
			},
		}
		once := NormalizeCameraPlan(orig)
		twice := NormalizeCameraPlan(once)
		if !reflect.DeepEqual(once, twice) {
			t.Fatalf("NormalizeCameraPlan 不满足幂等性: once=%+v twice=%+v", once, twice)
		}
		if once.Mode != ViewModeHeroChase || once.Reason != "rule:skillshot_long_range" {
			t.Fatalf("Mode/Reason 迁移不符: %+v", once)
		}
		if len(once.Cues) != 3 {
			t.Fatalf("期望保留 3 条有效 cue，实际 %+v", once.Cues)
		}
		if once.Cues[0].Mode != ViewModeHeroChase || once.Cues[0].SubjectSlot == nil || *once.Cues[0].SubjectSlot != 128 {
			t.Fatalf("带 SubjectSlot 的 cue 迁移不符: %+v", once.Cues[0])
		}
		if !once.Cues[1].ShoulderView || once.Cues[2].Mode != ViewModeDirected {
			t.Fatalf("ShoulderView / Directed cue 保留不符: %+v", once.Cues)
		}

		// 验证深拷贝无别名副作用。
		orig.Mode = ViewModeFree
		slot = 999
		if once.Mode != ViewModeHeroChase || *once.Cues[0].SubjectSlot != 128 {
			t.Fatalf("NormalizeCameraPlan 应深拷贝避免别名副作用: mode=%s slot=%d", once.Mode, *once.Cues[0].SubjectSlot)
		}
	})

	t.Run("all_redundant_cues_become_nil", func(t *testing.T) {
		t.Setenv("ALLOW_PLAYER_VIEW", "")
		orig := &CameraPlan{
			Mode:   ViewModePlayerView,
			Reason: "rule:tp_countergank",
			Cues:   []CameraCue{{AtSec: 5.0, Mode: ViewModeHeroChase}},
		}
		got := NormalizeCameraPlan(orig)
		if got.Mode != ViewModeHeroChase || got.Cues != nil {
			t.Fatalf("纯切回 cue 过滤后应置 Cues=nil，实际 %+v", got)
		}
		if !reflect.DeepEqual(got, NormalizeCameraPlan(got)) {
			t.Fatalf("过滤后二次调用应完全一致")
		}
	})

	t.Run("spoofed_force_mode_reason_cannot_bypass_when_player_view_disabled", func(t *testing.T) {
		t.Setenv("ALLOW_PLAYER_VIEW", "")
		for _, reason := range []string{"force_mode", " force_mode "} {
			orig := &CameraPlan{
				Mode:   "PLAYER_VIEW",
				Reason: reason,
				Cues:   []CameraCue{{AtSec: 5.0, Mode: ViewModeHeroChase}},
			}
			once := NormalizeCameraPlan(orig)
			twice := NormalizeCameraPlan(once)
			if !reflect.DeepEqual(once, twice) {
				t.Fatalf("伪造 Reason=%q 迁移不满足幂等性: once=%+v twice=%+v", reason, once, twice)
			}
			if once.Mode != ViewModeHeroChase || once.Reason != "force_mode" || once.Cues != nil {
				t.Fatalf("伪造 Reason=%q 不得绕过迁移，应降级为 hero_chase 且清空冗余 cue，实际 %+v", reason, once)
			}
		}
	})

	t.Run("allow_player_view_1_preserves_plan", func(t *testing.T) {
		t.Setenv("ALLOW_PLAYER_VIEW", "1")
		orig := &CameraPlan{
			Mode:   ViewModePlayerView,
			Reason: "rule:skillshot_long_range",
			Cues:   []CameraCue{{AtSec: 5.2, Mode: ViewModeHeroChase}},
		}
		got := NormalizeCameraPlan(orig)
		if got == orig || !reflect.DeepEqual(got, orig) {
			t.Fatalf("ALLOW_PLAYER_VIEW=1 时应原样深拷贝保留: orig=%+v got=%+v", orig, got)
		}
	})

	t.Run("directed_mode_keeps_migrated_hero_chase_cue", func(t *testing.T) {
		t.Setenv("ALLOW_PLAYER_VIEW", "")
		orig := &CameraPlan{
			Mode:   ViewModeDirected,
			Reason: "scene_default:teamfight",
			Cues:   []CameraCue{{AtSec: 4.0, Mode: ViewModePlayerView}},
		}
		got := NormalizeCameraPlan(orig)
		if got.Mode != ViewModeDirected || len(got.Cues) != 1 || got.Cues[0].Mode != ViewModeHeroChase {
			t.Fatalf("主视角非 hero_chase 时，迁为 hero_chase 的 cue 应保留，实际 %+v", got)
		}
	})

	t.Run("case_and_whitespace_player_view_variants_cannot_bypass", func(t *testing.T) {
		t.Setenv("ALLOW_PLAYER_VIEW", "")
		slot := 129
		variants := []ViewMode{" player_view ", "Player_View", "PLAYER_VIEW"}
		for _, v := range variants {
			orig := &CameraPlan{
				Mode:   v,
				Reason: "  rule:skillshot_long_range  ",
				Cues: []CameraCue{
					{AtSec: 3.0, Mode: v},
					{AtSec: 5.0, Mode: v, SubjectSlot: &slot},
				},
			}
			once := NormalizeCameraPlan(orig)
			twice := NormalizeCameraPlan(once)
			if !reflect.DeepEqual(once, twice) {
				t.Fatalf("变体 %q 迁移不满足幂等性: once=%+v twice=%+v", v, once, twice)
			}
			if once.Mode != ViewModeHeroChase || once.Reason != "rule:skillshot_long_range" {
				t.Fatalf("变体 %q 应迁移为 hero_chase 且 trim Reason，实际 %+v", v, once)
			}
			if len(once.Cues) != 1 || once.Cues[0].Mode != ViewModeHeroChase || once.Cues[0].SubjectSlot == nil || *once.Cues[0].SubjectSlot != 129 {
				t.Fatalf("变体 %q 的 cue 应过滤无参项并规范化带槽位项，实际 %+v", v, once.Cues)
			}
		}
	})

	t.Run("empty_and_unknown_mode_filter_redundant_hero_chase_cues", func(t *testing.T) {
		t.Setenv("ALLOW_PLAYER_VIEW", "")
		for _, rawMode := range []ViewMode{"", "   ", "unknown", "bogus_mode"} {
			orig := &CameraPlan{
				Mode: rawMode,
				Cues: []CameraCue{
					{AtSec: 3.0, Mode: ViewModeHeroChase},
					{AtSec: 5.0, Mode: " HERO_CHASE "},
					{AtSec: 7.0, Mode: "unknown_cue_mode"},
				},
			}
			once := NormalizeCameraPlan(orig)
			twice := NormalizeCameraPlan(once)
			if !reflect.DeepEqual(once, twice) {
				t.Fatalf("Mode=%q 迁移不满足幂等性: once=%+v twice=%+v", rawMode, once, twice)
			}
			if once.Mode != ViewModeHeroChase || once.Cues != nil {
				t.Fatalf("Mode=%q 应规范为 hero_chase 并过滤冗余 cue，实际 %+v", rawMode, once)
			}
		}
	})
}

func TestNormalizeHighlightsCameras(t *testing.T) {
	// nil 安全
	NormalizeHighlightsCameras(nil)

	t.Setenv("ALLOW_PLAYER_VIEW", "")
	h := &Highlights{
		MatchID: 1001,
		Clips: []Clip{
			{
				ID:      "clip-1",
				Summary: "超远6212码阳炎冲击(天火)狙杀狙击手（高地决战）（第一视角）",
				Camera: &CameraPlan{
					Mode:   ViewModePlayerView,
					Reason: "rule:skillshot_long_range",
					Cues:   []CameraCue{{AtSec: 5.2, Mode: ViewModeHeroChase}},
				},
			},
			{
				ID:      "clip-2",
				Summary: "伪造强制视角测试（第一视角）",
				Camera: &CameraPlan{
					Mode:   ViewModePlayerView,
					Reason: "force_mode",
					Cues:   []CameraCue{{AtSec: 3.5, Mode: ViewModeHeroChase}},
				},
			},
			{
				ID:      "clip-2b",
				Summary: "伪造带空格强制视角测试（第一视角）",
				Camera: &CameraPlan{
					Mode:   "PLAYER_VIEW",
					Reason: " force_mode ",
					Cues:   []CameraCue{{AtSec: 4.0, Mode: " player_view "}},
				},
			},
			{
				ID:      "clip-3",
				Summary: "旧片段无镜头字段（第一视角）",
				Camera:  nil,
			},
			{
				ID:      "clip-4",
				Summary: "大写空格变体测试（第一视角）",
				Camera: &CameraPlan{
					Mode:   " Player_View ",
					Reason: "rule:skillshot_long_range",
					Cues:   []CameraCue{{AtSec: 4.2, Mode: "PLAYER_VIEW"}},
				},
			},
		},
	}

	NormalizeHighlightsCameras(h)
	snapOnce := &Highlights{
		MatchID: h.MatchID,
		Clips:   append([]Clip(nil), h.Clips...),
	}
	NormalizeHighlightsCameras(h)

	if h.Clips[0].Camera.Mode != ViewModeHeroChase || h.Clips[0].Camera.Cues != nil {
		t.Fatalf("clip-1 应迁移为 hero_chase 且清理冗余 cue: %+v", h.Clips[0].Camera)
	}
	if h.Clips[0].Summary != "超远6212码阳炎冲击(天火)狙杀狙击手（高地决战）" {
		t.Fatalf("clip-1 应仅清理（第一视角）后缀，实际 %q", h.Clips[0].Summary)
	}
	if h.Clips[1].Camera.Mode != ViewModeHeroChase || h.Clips[1].Camera.Cues != nil || h.Clips[1].Summary != "伪造强制视角测试" {
		t.Fatalf("clip-2 伪造 force_mode 应迁移为 hero_chase、清空 cue 并清理后缀: %+v", h.Clips[1])
	}
	if h.Clips[2].Camera.Mode != ViewModeHeroChase || h.Clips[2].Camera.Cues != nil || h.Clips[2].Summary != "伪造带空格强制视角测试" {
		t.Fatalf("clip-2b 伪造 ' force_mode ' 应迁移为 hero_chase、清空 cue 并清理后缀: %+v", h.Clips[2])
	}
	if h.Clips[3].Summary != "旧片段无镜头字段" {
		t.Fatalf("clip-3 Camera==nil 应清理（第一视角）后缀，实际 %q", h.Clips[3].Summary)
	}
	if h.Clips[4].Camera.Mode != ViewModeHeroChase || h.Clips[4].Camera.Cues != nil || h.Clips[4].Summary != "大写空格变体测试" {
		t.Fatalf("clip-4 变体 Player_View 应迁移为 hero_chase、清空 cue 并清理后缀: %+v", h.Clips[4])
	}
	if !reflect.DeepEqual(snapOnce.Clips, h.Clips) {
		t.Fatalf("NormalizeHighlightsCameras 应幂等: once=%+v twice=%+v", snapOnce.Clips, h.Clips)
	}
}

func TestFindSkillshotImpactSecMultiKill(t *testing.T) {
	t.Run("timeline_prefers_farthest_long_range_kill", func(t *testing.T) {
		tl := baseTestTimeline()
		tl.Kills = []KillRecord{
			{Sec: 102.0, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_axe", Distance: 450},
			{Sec: 105.0, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_lina", Distance: 1900},
			{Sec: 107.5, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_sniper", Distance: 3400},
			{Sec: 109.0, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_pudge", Distance: 300},
		}
		tl.Finalize()

		clip := Clip{
			Type:     TypeSkillshotKill,
			StartSec: 100.0,
			EndSec:   112.0,
			KeyEvents: []KeyEvent{
				{Sec: 102.0, Type: "kill", Role: KeyEventRoleClimax, Weight: 5.0},
				{Sec: 107.5, Type: "kill", Role: KeyEventRoleClimax, Weight: 5.0},
			},
		}
		sec, ok := findSkillshotImpactSec(clip, tl)
		if !ok || sec != 107.5 {
			t.Fatalf("多击杀片段应选中最远击杀 107.5s，实际 ok=%v sec=%.2f", ok, sec)
		}
	})

	t.Run("timeline_uses_distance_between_when_record_distance_zero", func(t *testing.T) {
		tl := baseTestTimeline()
		tl.HeroPositions = map[string][]HeroPosSample{
			tl.Target.HeroNPC:      {{Sec: 202.0, X: 0, Y: 0}, {Sec: 206.0, X: 0, Y: 0}},
			"npc_dota_hero_axe":    {{Sec: 202.0, X: 300, Y: 0}},
			"npc_dota_hero_sniper": {{Sec: 206.0, X: 2600, Y: 0}},
		}
		tl.Kills = []KillRecord{
			{Sec: 202.0, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_axe"},
			{Sec: 206.0, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_sniper"},
		}
		tl.Finalize()

		clip := Clip{Type: TypeSkillshotKill, StartSec: 200.0, EndSec: 210.0}
		sec, ok := findSkillshotImpactSec(clip, tl)
		if !ok || sec != 206.0 {
			t.Fatalf("应通过 DistanceBetween 命中远距击杀 206.0s，实际 ok=%v sec=%.2f", ok, sec)
		}
	})

	t.Run("key_events_prefers_climax_then_weight_then_latest", func(t *testing.T) {
		clip := Clip{
			Type:     TypeSkillshotKill,
			StartSec: 100.0,
			EndSec:   112.0,
			KeyEvents: []KeyEvent{
				{Sec: 102.0, Type: "kill", Role: KeyEventRoleSetup, Weight: 9.0},
				{Sec: 104.0, Type: "kill", Role: KeyEventRoleClimax, Weight: 5.0},
				{Sec: 106.0, Type: "kill", Role: KeyEventRoleClimax, Weight: 8.0},
				{Sec: 108.5, Type: "kill", Role: KeyEventRoleClimax, Weight: 8.0},
				{Sec: 109.5, Type: "kill", Role: KeyEventRoleAftermath, Weight: 10.0},
			},
		}
		sec, ok := findSkillshotImpactSec(clip, nil)
		if !ok || sec != 108.5 {
			t.Fatalf("无 tl 时应按 climax > Weight > 最晚时间戳选 108.5s，实际 ok=%v sec=%.2f", ok, sec)
		}
	})

	t.Run("non_long_range_timeline_falls_back_to_key_events_before_tl_kill", func(t *testing.T) {
		tl := baseTestTimeline()
		tl.Kills = []KillRecord{
			{Sec: 302.0, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_axe", Distance: 900},
			{Sec: 306.0, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_lina", Distance: 500},
		}
		tl.Finalize()

		// 时间线上无远距击杀时，优先使用 KeyEvents 中的 climax / 最高权重击杀（306.0s）。
		clipWithKE := Clip{
			Type:     TypeSkillshotKill,
			StartSec: 300.0,
			EndSec:   312.0,
			KeyEvents: []KeyEvent{
				{Sec: 302.0, Type: "kill", Role: KeyEventRoleSetup, Weight: 2.0},
				{Sec: 306.0, Type: "kill", Role: KeyEventRoleClimax, Weight: 8.0},
			},
		}
		if sec, ok := findSkillshotImpactSec(clipWithKE, tl); !ok || sec != 306.0 {
			t.Fatalf("非远距场景应优先选用 KeyEvents 的 climax/高权重击杀 306.0s，实际 ok=%v sec=%.2f", ok, sec)
		}

		// 若 KeyEvents 也无 kill，才回退到时间线上距离最远的击杀（302.0s）。
		clipNoKE := Clip{
			Type:     TypeSkillshotKill,
			StartSec: 300.0,
			EndSec:   312.0,
		}
		if sec, ok := findSkillshotImpactSec(clipNoKE, tl); !ok || sec != 302.0 {
			t.Fatalf("无 KeyEvents 时应回退到时间线最远击杀 302.0s，实际 ok=%v sec=%.2f", ok, sec)
		}
	})

	t.Run("plan_cues_anchor_to_long_range_kill_when_player_view_enabled", func(t *testing.T) {
		t.Setenv("ALLOW_PLAYER_VIEW", "1")
		t.Setenv("ENABLE_CAMERA_CUES", "1")
		tl := baseTestTimeline()
		tl.Kills = []KillRecord{
			{Sec: 102.5, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_axe", Distance: 400},
			{Sec: 107.0, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_sniper", Distance: 3100},
		}
		tl.Finalize()
		clip := Clip{
			Type:     TypeSkillshotKill,
			StartSec: 100.0,
			EndSec:   112.0,
			Tags:     []string{"long_range"},
			KeyEvents: []KeyEvent{
				{Sec: 102.5, Type: "kill", Role: KeyEventRoleClimax, Weight: 5.0},
				{Sec: 107.0, Type: "kill", Role: KeyEventRoleClimax, Weight: 5.0},
			},
		}
		d := NewCameraDirector(DefaultDirectorConfig())
		plan := d.Plan(clip, tl)
		if plan == nil || plan.Mode != ViewModePlayerView || len(plan.Cues) != 1 || plan.Cues[0].AtSec != 6.7 {
			t.Fatalf("多击杀远距 skillshot cue 应锚定在 107.0-100.0-0.3=6.7s，实际 %+v", plan)
		}
	})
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

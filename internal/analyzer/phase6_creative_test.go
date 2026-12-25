package analyzer

import (
	"strings"
	"testing"
)

func TestClutchInterruptDetector_ChanneledUltAndTPKill(t *testing.T) {
	eng := DefaultEngine()

	t.Run("channeled_ultimate_interrupt", func(t *testing.T) {
		tl := baseTestTimeline()
		tl.Players[5].HeroNPC = "npc_dota_hero_enigma"
		tl.PlayerOfNPC = nil
		tl.Interrupts = []InterruptRecord{
			{
				Sec:         420.5,
				Interrupter: tl.Target.HeroNPC,
				Target:      "npc_dota_hero_enigma",
				Ability:     "enigma_black_hole",
			},
		}
		clips := eng.Analyze(tl)
		if len(clips) != 1 {
			t.Fatalf("期望 1 段极限断大，实际 %d: %+v", len(clips), clips)
		}
		c := clips[0]
		if c.Type != TypeClutchInterrupt || c.Label != LabelClutchInterrupt || c.LabelCN != "极限断大" {
			t.Fatalf("极限断大元数据不符: %+v", c)
		}
		if c.Score < 58 {
			t.Fatalf("极限断大分值应 >=58，实际 %d", c.Score)
		}
		if !strings.Contains(c.Summary, "黑洞") || !strings.Contains(c.Summary, "打断") {
			t.Fatalf("极限断大中文摘要不符: %q", c.Summary)
		}
	})

	t.Run("tp_interrupt_requires_kill_within_6s", func(t *testing.T) {
		// 1. 断 TP 后 6s 内无击杀 -> 不触发
		tlNoKill := baseTestTimeline()
		tlNoKill.Interrupts = []InterruptRecord{
			{Sec: 300.0, Interrupter: tlNoKill.Target.HeroNPC, Target: "npc_dota_hero_axe", Ability: "item_tpscroll"},
		}
		if clips := eng.Analyze(tlNoKill); len(clips) != 0 {
			t.Fatalf("断 TP 无击杀不应产出高光，实际 %+v", clips)
		}

		// 2. 断 TP 后 4.5s 内击杀 -> 触发 clutch_interrupt
		tlWithKill := baseTestTimeline()
		tlWithKill.Interrupts = []InterruptRecord{
			{Sec: 300.0, Interrupter: tlWithKill.Target.HeroNPC, Target: "npc_dota_hero_axe", Ability: "item_tpscroll"},
		}
		tlWithKill.Kills = []KillRecord{
			{Sec: 304.5, Attacker: tlWithKill.Target.HeroNPC, Target: "npc_dota_hero_axe"},
		}
		clips := eng.Analyze(tlWithKill)
		if len(clips) != 1 || clips[0].Type != TypeClutchInterrupt || clips[0].LabelCN != "极限断大" {
			t.Fatalf("断 TP 击杀应产出 clutch_interrupt，实际 %+v", clips)
		}
		if !clipHasTag(clips[0].Tags, "tp_interrupt") || !strings.Contains(clips[0].Summary, "回城") {
			t.Fatalf("断 TP 击杀应带 tp_interrupt 标签与回城摘要: tags=%v summary=%q", clips[0].Tags, clips[0].Summary)
		}
	})
}

func TestTPCountergankDetector_KillAndAllySave(t *testing.T) {
	eng := DefaultEngine()

	t.Run("tp_arrival_and_kill", func(t *testing.T) {
		tl := baseTestTimeline()
		tl.Teleports = []TeleportRecord{
			{Sec: 500.0, Hero: tl.Target.HeroNPC, X: 3000, Y: -2000},
		}
		tl.Kills = []KillRecord{
			{Sec: 506.0, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_lina", Inflictor: "invoker_tornado"},
		}
		clips := eng.Analyze(tl)
		if len(clips) != 1 {
			t.Fatalf("期望 1 段千里支援，实际 %d: %+v", len(clips), clips)
		}
		c := clips[0]
		if c.Type != TypeTPCountergank || c.Label != LabelTPCountergank || c.LabelCN != "千里支援" {
			t.Fatalf("千里支援元数据不符: %+v", c)
		}
		if c.Score < 56 {
			t.Fatalf("千里支援分值应 >=56，实际 %d", c.Score)
		}
		if !strings.Contains(c.Summary, "千里传送支援") {
			t.Fatalf("千里支援摘要不符: %q", c.Summary)
		}
	})

	t.Run("tp_arrival_ally_save_and_enemy_death", func(t *testing.T) {
		tl := baseTestTimeline()
		tl.Teleports = []TeleportRecord{
			{Sec: 600.0, Hero: tl.Target.HeroNPC, X: -2000, Y: 2500},
		}
		tl.HeroSaves = []HeroSaveRecord{
			{Sec: 602.5, Saver: tl.Target.HeroNPC, Target: "npc_dota_hero_lion", Ability: "item_glimmer_cape"},
		}
		tl.EnemyDeaths = []CombatDeath{
			{Sec: 607.0, Victim: "npc_dota_hero_axe", TargetParticipated: true},
		}
		clips := eng.Analyze(tl)
		if len(clips) != 1 {
			t.Fatalf("期望 1 段救人反打千里支援，实际 %d: %+v", len(clips), clips)
		}
		if clips[0].Type != TypeTPCountergank || !clipHasTag(clips[0].Tags, "tp_save") {
			t.Fatalf("应触发 tp_countergank + tp_save，实际 %+v", clips[0])
		}
	})
}

func TestCounterplayEnricher_SpellReflectAndHighground(t *testing.T) {
	eng := DefaultEngine()
	tl := baseTestTimeline()
	// 构造一段普通 double_kill (BaseScore=48)
	tl.Kills = []KillRecord{
		{Sec: 1500.0, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_axe"},
		{Sec: 1504.0, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_lina"},
	}
	// 莲花/林肯抵挡致死技能 (+8)
	tl.SpellAbsorbs = []SpellDodgeRecord{
		{Sec: 1499.0, Evader: tl.Target.HeroNPC, Attacker: "npc_dota_hero_lina", Ability: "lina_laguna_blade"},
	}
	// 高地三塔摧毁 (+6)
	tl.BuildingKills = []BuildingKillRecord{
		{Sec: 1512.0, Attacker: tl.Target.HeroNPC, Building: "npc_dota_badguys_tower3_mid", TargetTeam: TeamDire},
	}

	clips := eng.Analyze(tl)
	if len(clips) != 1 {
		t.Fatalf("期望 1 段双杀增强片段，实际 %d: %+v", len(clips), clips)
	}
	c := clips[0]
	if !clipHasTag(c.Tags, "spell_reflect") || !clipHasTag(c.Tags, "highground_fight") {
		t.Fatalf("期望同时附加 spell_reflect 与 highground_fight 标签，实际 %v", c.Tags)
	}
	if c.Score != 48+8+6 {
		t.Fatalf("期望分值 62 (48+8+6)，实际 %d", c.Score)
	}
	if !strings.Contains(c.Summary, "神灭斩") || !strings.Contains(c.Summary, "高地决战") {
		t.Fatalf("摘要应包含反制技能与高地决战提示，实际 %q", c.Summary)
	}
}

func TestCameraDirectorCues_SkillshotTPCountergankAndEnvToggle(t *testing.T) {
	t.Run("default_disables_player_view_and_cues_for_skillshot_and_tp", func(t *testing.T) {
		t.Setenv("ALLOW_PLAYER_VIEW", "")
		t.Setenv("ENABLE_CAMERA_CUES", "1")
		d := NewCameraDirector(DefaultDirectorConfig())

		skillClip := Clip{
			ID:       "clip-1",
			Type:     TypeSkillshotKill,
			StartSec: 100.0,
			EndSec:   110.0,
			Tags:     []string{"long_range"},
			KeyEvents: []KeyEvent{
				{Sec: 105.5, Type: "kill", Target: "npc_dota_hero_sniper"},
			},
		}
		skillPlan := d.Plan(skillClip, nil)
		if skillPlan == nil || skillPlan.Mode != ViewModeHeroChase || skillPlan.Reason != "rule:skillshot_long_range" || len(skillPlan.Cues) != 0 {
			t.Fatalf("默认配置下远距 skillshot 应为 hero_chase (rule:skillshot_long_range) 且无 cue，实际 %+v", skillPlan)
		}

		tpClip := Clip{
			ID:       "clip-tp",
			Type:     TypeTPCountergank,
			StartSec: 495.0,
			EndSec:   510.0,
			KeyEvents: []KeyEvent{
				{Sec: 500.0, Type: "tp_arrival"},
				{Sec: 505.0, Type: "kill"},
			},
		}
		tpPlan := d.Plan(tpClip, nil)
		if tpPlan == nil || tpPlan.Mode != ViewModeHeroChase || tpPlan.Reason != "default" || len(tpPlan.Cues) != 0 {
			t.Fatalf("默认配置下 tp_countergank 应为 hero_chase (default) 且无 cue，实际 %+v", tpPlan)
		}
	})

	t.Run("skillshot_long_range_emits_cue_when_player_view_allowed", func(t *testing.T) {
		t.Setenv("ALLOW_PLAYER_VIEW", "1")
		t.Setenv("ENABLE_CAMERA_CUES", "1")
		d := NewCameraDirector(DefaultDirectorConfig())
		clip := Clip{
			ID:       "clip-1",
			Type:     TypeSkillshotKill,
			StartSec: 100.0,
			EndSec:   110.0,
			Tags:     []string{"long_range"},
			KeyEvents: []KeyEvent{
				{Sec: 105.5, Type: "kill", Target: "npc_dota_hero_sniper"},
			},
		}
		plan := d.Plan(clip, nil)
		if plan == nil || plan.Mode != ViewModePlayerView {
			t.Fatalf("ALLOW_PLAYER_VIEW=1 时远距 skillshot 应以 player_view 起手，实际 %+v", plan)
		}
		if len(plan.Cues) != 1 || plan.Cues[0].Mode != ViewModeHeroChase || plan.Cues[0].AtSec != 5.2 {
			t.Fatalf("期望 1 条 @5.2s 切 hero_chase 的 cue，实际 %+v", plan.Cues)
		}
	})

	t.Run("skillshot_too_short_no_cue", func(t *testing.T) {
		t.Setenv("ALLOW_PLAYER_VIEW", "1")
		t.Setenv("ENABLE_CAMERA_CUES", "1")
		d := NewCameraDirector(DefaultDirectorConfig())
		clip := Clip{
			ID:        "clip-short",
			Type:      TypeSkillshotKill,
			StartSec:  100.0,
			EndSec:    104.0, // < 4.5s
			Tags:      []string{"long_range"},
			KeyEvents: []KeyEvent{{Sec: 102.5, Type: "kill"}},
		}
		plan := d.Plan(clip, nil)
		if plan == nil || len(plan.Cues) != 0 {
			t.Fatalf("时长 <4.5s 不应生成 cue，实际 %+v", plan)
		}
	})

	t.Run("tp_countergank_emits_arrival_cue_when_player_view_allowed", func(t *testing.T) {
		t.Setenv("ALLOW_PLAYER_VIEW", "1")
		t.Setenv("ENABLE_CAMERA_CUES", "1")
		d := NewCameraDirector(DefaultDirectorConfig())
		clip := Clip{
			ID:       "clip-tp",
			Type:     TypeTPCountergank,
			StartSec: 495.0,
			EndSec:   510.0,
			KeyEvents: []KeyEvent{
				{Sec: 500.0, Type: "tp_arrival"},
				{Sec: 505.0, Type: "kill"},
			},
		}
		plan := d.Plan(clip, nil)
		if plan == nil || plan.Mode != ViewModePlayerView || plan.Reason != "rule:tp_countergank" || len(plan.Cues) != 1 {
			t.Fatalf("ALLOW_PLAYER_VIEW=1 时 tp_countergank 应以 player_view 起手并在落地处发射 cue，实际 %+v", plan)
		}
		if plan.Cues[0].AtSec != 5.0 || plan.Cues[0].Mode != ViewModeHeroChase {
			t.Fatalf("期望 @5.0s 切 hero_chase，实际 %+v", plan.Cues[0])
		}
	})

	t.Run("env_disable_suppresses_cues", func(t *testing.T) {
		t.Setenv("ALLOW_PLAYER_VIEW", "1")
		t.Setenv("ENABLE_CAMERA_CUES", "0")
		d := NewCameraDirector(DefaultDirectorConfig())
		clip := Clip{
			ID:        "clip-1",
			Type:      TypeSkillshotKill,
			StartSec:  100.0,
			EndSec:    110.0,
			Tags:      []string{"long_range"},
			KeyEvents: []KeyEvent{{Sec: 105.5, Type: "kill"}},
		}
		plan := d.Plan(clip, nil)
		if plan == nil || plan.Mode != ViewModePlayerView || len(plan.Cues) != 0 {
			t.Fatalf("ENABLE_CAMERA_CUES=0 时不应发射 cues，实际 %+v", plan)
		}
	})

	t.Run("sanitize_spacing_and_max_two", func(t *testing.T) {
		raw := []CameraCue{
			{AtSec: 1.2, Mode: ViewModeHeroChase},  // < 1.8s dropped
			{AtSec: 2.0, Mode: ViewModeHeroChase},  // kept #1
			{AtSec: 3.1, Mode: ViewModeDirected},   // < 1.8s after 2.0 dropped
			{AtSec: 4.0, Mode: ViewModeDirected},   // kept #2
			{AtSec: 6.5, Mode: ViewModePlayerView}, // > max 2 dropped
		}
		got := sanitizeCameraCues(raw, 10.0)
		if len(got) != 2 || got[0].AtSec != 2.0 || got[1].AtSec != 4.0 {
			t.Fatalf("sanitizeCameraCues 违背间距/上限约束: %+v", got)
		}
	})
}

func TestBuildCustomClipsPopulatesLabelCN(t *testing.T) {
	clips := BuildCustomClips([]CustomClipInput{
		{StartSec: 10, EndSec: 20, Type: TypeClutchInterrupt, Label: LabelClutchInterrupt},
		{StartSec: 30, EndSec: 40, Label: "天秀五杀"},
		{StartSec: 50, EndSec: 60},
	}, 30, 0)
	if len(clips) != 3 {
		t.Fatalf("expected 3 clips, got %d", len(clips))
	}
	if clips[0].LabelCN != "极限断大" || clips[1].LabelCN != "天秀五杀" || clips[2].LabelCN != "自定义高光" {
		t.Fatalf("BuildCustomClips LabelCN 填充异常: %+v", clips)
	}
}

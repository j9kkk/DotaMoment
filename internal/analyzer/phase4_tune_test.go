package analyzer

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPhase4TuneDynamicFallbackCount(t *testing.T) {
	syn := NewClipSynthesizer(DefaultSynthesizerConfig(), nil)

	makeMoments := func() []Moment {
		return []Moment{
			{Type: TypeSoloKill, StartSec: 100, EndSec: 100, Score: 35, Category: CategoryFallback, TargetKills: 1},
			{Type: TypeSoloKill, StartSec: 300, EndSec: 300, Score: 35, Category: CategoryFallback, TargetKills: 1},
			{Type: TypeSoloKill, StartSec: 600, EndSec: 600, Score: 35, Category: CategoryFallback, TargetKills: 1},
			{Type: TypeSoloKill, StartSec: 900, EndSec: 900, Score: 35, Category: CategoryFallback, TargetKills: 1},
			{Type: TypeSoloKill, StartSec: 1200, EndSec: 1200, Score: 35, Category: CategoryFallback, TargetKills: 1},
		}
	}

	cases := []struct {
		name       string
		killsCount int
		wantClips  int
	}{
		{"low_kill_keeps_default_2", 3, 2},
		{"mid_kill_6_gets_3", 6, 3},
		{"high_kill_10_gets_4", 10, 4},
		{"very_high_kill_13_gets_4", 13, 4},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tl := &MatchTimeline{TickRate: 30, DurationSec: 2000, KillsCount: tc.killsCount}
			clips := syn.Synthesize(makeMoments(), tl)
			if len(clips) != tc.wantClips {
				t.Fatalf("KillsCount=%d 期望 %d 段，实际 %d: %+v", tc.killsCount, tc.wantClips, len(clips), clips)
			}
		})
	}

	// 验证受 MaxClips 夹紧。
	cfg := DefaultSynthesizerConfig()
	cfg.MaxClips = 3
	synCap := NewClipSynthesizer(cfg, nil)
	clips := synCap.Synthesize(makeMoments(), &MatchTimeline{TickRate: 30, DurationSec: 2000, KillsCount: 15})
	if len(clips) != 3 {
		t.Fatalf("MaxClips=3 时动态兜底不得越界，实际 %d", len(clips))
	}
}

func TestPhase4TuneFallbackSortFixesClampedEarlyClipBias(t *testing.T) {
	syn := NewClipSynthesizer(DefaultSynthesizerConfig(), nil)
	tl := &MatchTimeline{TickRate: 30, DurationSec: 2000, KillsCount: 3}

	// 同分单杀：
	// - t=6.2s 起点夹紧至 0 -> 扩展后时长 10.2s（旧 Bug 会因 expanded span 最短而误选它！）
	// - t=400s PreExpand 被收紧至 4.0 -> 扩展后时长 8.0s
	// - t=1200s 完整 12.0s
	// - t=1700s 完整 12.0s
	// 修复后：同分且 rawSpan 均为 0 -> 应按较晚发生优先选出 1200s 与 1700s！
	moments := []Moment{
		{Type: TypeSoloKill, StartSec: 6.2, EndSec: 6.2, Score: 38, Category: CategoryFallback, TargetKills: 1, PreExpandSec: 8, PostExpandSec: 4},
		{Type: TypeSoloKill, StartSec: 400, EndSec: 400, Score: 38, Category: CategoryFallback, TargetKills: 1, PreExpandSec: 4, PostExpandSec: 4},
		{Type: TypeSoloKill, StartSec: 1200, EndSec: 1200, Score: 38, Category: CategoryFallback, TargetKills: 1, PreExpandSec: 8, PostExpandSec: 4},
		{Type: TypeSoloKill, StartSec: 1700, EndSec: 1700, Score: 38, Category: CategoryFallback, TargetKills: 1, PreExpandSec: 8, PostExpandSec: 4},
	}

	clips := syn.Synthesize(moments, tl)
	if len(clips) != 2 {
		t.Fatalf("期望 2 段，实际 %d: %+v", len(clips), clips)
	}
	if clips[0].StartSec < 1180 || clips[1].StartSec < 1680 {
		t.Fatalf("同分单杀不应被 t=0 夹紧或收紧前扩偏置，应选 1200s 与 1700s，实际 %+v", clips)
	}
}

func TestPhase4TuneSoloKillRichnessScoring(t *testing.T) {
	det := SoloKillDetector{}
	tl := baseTestTimeline()
	tl.FirstBlood = &FirstBloodRecord{Sec: 6.2, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_axe"}
	tl.Damages = []DamageRecord{
		// 400s: 主角打出 >=50% MaxHP 伤害（900 / 1400 = 64%）
		{Sec: 398, Attacker: tl.Target.HeroNPC, AttackerIsHero: true, Target: "npc_dota_hero_lina", Value: 900, RemainingHP: 0, MaxHP: 1400},
		// 800s: 主角打出 >=50% MaxHP 伤害（1000 / 1600）+ 技能 + 越级 + 远距 -> 35+5+3+4+6 = 53 >= 48 晋升 Primary!
		{Sec: 798, Attacker: tl.Target.HeroNPC, AttackerIsHero: true, Target: "npc_dota_hero_pudge", Value: 1000, RemainingHP: 0, MaxHP: 1600},
	}
	tl.Kills = []KillRecord{
		// 1) First Blood + 技能 + 中远距(1228): 35 + 10 + 3 + 4 = 52 -> Primary + first_blood + mid_range
		{Sec: 6.2, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_axe", Inflictor: "invoker_sun_strike", Distance: 1228},
		// 2) 高额输出 + 技能: 35 + 5 + 3 = 43 -> 保持 Fallback 池
		{Sec: 400, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_lina", Inflictor: "invoker_chaos_meteor", Distance: 500},
		// 3) 高额输出 + 技能 + 中远距 + 越级: 35 + 5 + 3 + 4 + 6 = 53 >= 48 -> Primary!
		{Sec: 800, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_pudge", Inflictor: "invoker_sun_strike", Distance: 1300, AttackerLevel: 10, TargetLevel: 13},
		// 4) 普通平 A 收人头: 35 -> Fallback
		{Sec: 1200, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_sniper", Distance: 400},
	}
	tl.Finalize()

	got := det.Detect(tl)
	if len(got) != 4 {
		t.Fatalf("期望 4 条单杀 Moment，实际 %d: %+v", len(got), got)
	}
	if got[0].Score != 52 || got[0].Category != CategoryPrimary || !hasTag(got[0].Tags, "first_blood") || !hasTag(got[0].Tags, "mid_range") {
		t.Fatalf("一血中远距天火单杀评分/晋升不符: %+v", got[0])
	}
	if got[1].Score != 43 || got[1].Category != CategoryFallback || !hasTag(got[1].Tags, "solo_damage") {
		t.Fatalf("普通 43 分单杀应保留在 Fallback 池: %+v", got[1])
	}
	if got[2].Score != 53 || got[2].Category != CategoryPrimary || !hasTag(got[2].Tags, "underleveled") || !hasTag(got[2].Tags, "solo_damage") {
		t.Fatalf("53 分高丰富度单杀应晋升 Primary: %+v", got[2])
	}
	if got[3].Score != 35 || got[3].Category != CategoryFallback {
		t.Fatalf("普通平 A 单杀应为 35 分 Fallback: %+v", got[3])
	}
}

func TestPhase4TuneSkirmishDetector(t *testing.T) {
	if got := ClipLabelCN(TypeSkirmish); got != "连续收割" {
		t.Fatalf("ClipLabelCN(skirmish) = %q，期望 连续收割", got)
	}
	if got := ClipLabelCN(LabelSkirmish); got != "连续收割" {
		t.Fatalf("ClipLabelCN(SKIRMISH) = %q，期望 连续收割", got)
	}

	det := SkirmishDetector{}
	tl := baseTestTimeline()
	tl.Kills = []KillRecord{
		// 1) 18s 内的原生双杀（间隔 6s）-> 应留给 DoubleKillDetector，不产出 skirmish
		{Sec: 200, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_axe"},
		{Sec: 206, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_lina"},
		// 2) 23.73s 连续收割（未阵亡）-> 应产出 skirmish 且含 2 条 kill KeyEvent
		{Sec: 1054.67, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_pudge", Inflictor: "invoker_sun_strike"},
		{Sec: 1078.40, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_sniper", Inflictor: "invoker_chaos_meteor"},
		// 3) 20s 间隔但中间主角阵亡 -> 断链，不产出 skirmish
		{Sec: 1500, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_axe"},
		{Sec: 1520, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_lina"},
	}
	tl.Deaths = []DeathRecord{
		{Sec: 1510, Victim: tl.Target.HeroNPC, Attacker: "npc_dota_hero_pudge"},
	}
	tl.Finalize()

	got := det.Detect(tl)
	if len(got) != 1 {
		t.Fatalf("期望 1 段 skirmish，实际 %d: %+v", len(got), got)
	}
	m := got[0]
	if m.Type != TypeSkirmish || m.Score != 46 || m.TargetKills != 2 || len(m.KeyEvents) != 2 {
		t.Fatalf("skirmish 详情不符: %+v", m)
	}
	if !almost(m.StartSec, 1054.67) || !almost(m.EndSec, 1078.40) {
		t.Fatalf("skirmish 区间不符: [%.2f, %.2f]", m.StartSec, m.EndSec)
	}
}

func TestPhase4TuneRelaxedSoloOutplayDetector(t *testing.T) {
	det := SoloOutplayDetector{}
	tl := baseTestTimeline()
	tl.Players[2] = &Player{Index: 2, Slot: 2, Steam32: 1003, Team: TeamRadiant, HeroNPC: "npc_dota_hero_tidehunter"}

	tl.Damages = []DamageRecord{
		// Case 1 (500s): 22级杀26级，1 队友(Lion) 助攻打 400，主角打 1100 (73% >= 50%) -> 允许触发！
		{Sec: 496, Attacker: "npc_dota_hero_lion", AttackerIsHero: true, Target: "npc_dota_hero_axe", Value: 400, RemainingHP: 1600, MaxHP: 2000},
		{Sec: 498, Attacker: tl.Target.HeroNPC, AttackerIsHero: true, Target: "npc_dota_hero_axe", Value: 1100, RemainingHP: 0, MaxHP: 2000},

		// Case 2 (900s): 1 队友打 900，主角只补刀 300 (25% < 50% 且 15% < 45% MaxHP) -> 不触发！
		{Sec: 896, Attacker: "npc_dota_hero_lion", AttackerIsHero: true, Target: "npc_dota_hero_lina", Value: 900, RemainingHP: 300, MaxHP: 2000},
		{Sec: 899, Attacker: tl.Target.HeroNPC, AttackerIsHero: true, Target: "npc_dota_hero_lina", Value: 300, RemainingHP: 0, MaxHP: 2000},

		// Case 3 (1300s): 2 队友(Lion + Tide) 助攻，即便主角打 60% 也不触发（>1 助攻为多人抓人）
		{Sec: 1296, Attacker: "npc_dota_hero_lion", AttackerIsHero: true, Target: "npc_dota_hero_pudge", Value: 200, RemainingHP: 1800, MaxHP: 2000},
		{Sec: 1297, Attacker: "npc_dota_hero_tidehunter", AttackerIsHero: true, Target: "npc_dota_hero_pudge", Value: 200, RemainingHP: 1600, MaxHP: 2000},
		{Sec: 1299, Attacker: tl.Target.HeroNPC, AttackerIsHero: true, Target: "npc_dota_hero_pudge", Value: 1200, RemainingHP: 0, MaxHP: 2000},
	}
	tl.Kills = []KillRecord{
		{Sec: 500, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_axe", AttackerLevel: 22, TargetLevel: 26},
		{Sec: 900, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_lina", AttackerLevel: 12, TargetLevel: 16},
		{Sec: 1300, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_pudge", AttackerLevel: 14, TargetLevel: 18},
	}
	tl.Finalize()

	got := det.Detect(tl)
	if len(got) != 1 || !almost(got[0].EndSec, 500) || !hasTag(got[0].Tags, "underleveled") {
		t.Fatalf("期望仅 500s 1助攻主输出越级反杀触发，实际 %+v", got)
	}
}

func TestPhase4TuneCustomClipPreservesMetadata(t *testing.T) {
	t.Run("default_normalizes_legacy_player_view", func(t *testing.T) {
		t.Setenv("ALLOW_PLAYER_VIEW", "")
		cam := &CameraPlan{
			Mode:   ViewModePlayerView,
			Reason: "rule:skillshot_long_range",
			Cues:   []CameraCue{{AtSec: 165.0, Mode: ViewModePlayerView}},
		}
		inputs := []CustomClipInput{
			{
				StartSec: 160,
				EndSec:   175,
				Label:    LabelSkillshotKill,
				Type:     TypeSkillshotKill,
				Tags:     []string{"long_range", "long_range", "fog_blind"},
				Camera:   cam,
				Summary:  "超远6212码阳炎冲击(天火)狙杀狙击手（第一视角）",
			},
		}
		clips := BuildCustomClips(inputs, 30, 1000)
		if len(clips) != 1 {
			t.Fatalf("期望 1 段，实际 %d", len(clips))
		}
		c := clips[0]
		if c.Type != TypeSkillshotKill || c.Label != LabelSkillshotKill {
			t.Fatalf("Type/Label 未透传: %+v", c)
		}
		if c.Summary != "超远6212码阳炎冲击(天火)狙杀狙击手" {
			t.Fatalf("默认迁移后应清理（第一视角）后缀，实际 %q", c.Summary)
		}
		if c.Camera == nil || c.Camera.Mode != ViewModeHeroChase || c.Camera.Reason != "rule:skillshot_long_range" || len(c.Camera.Cues) != 0 {
			t.Fatalf("默认配置下 BuildCustomClips 应将旧 player_view 迁移为 hero_chase 且过滤无意义 cue: %+v", c.Camera)
		}
		if len(c.Tags) != 2 || c.Tags[0] != "long_range" || c.Tags[1] != "fog_blind" {
			t.Fatalf("Tags 未去重透传: %v", c.Tags)
		}
		// 验证 Camera 深拷贝，修改原对象不影响 Clip。
		cam.Mode = ViewModeFree
		if c.Camera.Mode != ViewModeHeroChase {
			t.Fatalf("Camera 应深拷贝，实际被修改为 %s", c.Camera.Mode)
		}
	})

	t.Run("allow_player_view_1_preserves_player_view", func(t *testing.T) {
		t.Setenv("ALLOW_PLAYER_VIEW", "1")
		cam := &CameraPlan{
			Mode:   ViewModePlayerView,
			Reason: "rule:skillshot_long_range",
			Cues:   []CameraCue{{AtSec: 165.0, Mode: ViewModePlayerView}},
		}
		clips := BuildCustomClips([]CustomClipInput{
			{
				StartSec: 160,
				EndSec:   175,
				Label:    LabelSkillshotKill,
				Type:     TypeSkillshotKill,
				Camera:   cam,
				Summary:  "超远6212码阳炎冲击(天火)狙杀狙击手（第一视角）",
			},
		}, 30, 1000)
		if len(clips) != 1 {
			t.Fatalf("期望 1 段，实际 %d", len(clips))
		}
		c := clips[0]
		if c.Summary != "超远6212码阳炎冲击(天火)狙杀狙击手（第一视角）" {
			t.Fatalf("ALLOW_PLAYER_VIEW=1 时 Summary 应保留后缀: %q", c.Summary)
		}
		if c.Camera == nil || c.Camera.Mode != ViewModePlayerView || len(c.Camera.Cues) != 1 {
			t.Fatalf("ALLOW_PLAYER_VIEW=1 时 Camera 应保留 player_view 与 cue: %+v", c.Camera)
		}
		cam.Mode = ViewModeFree
		if c.Camera.Mode != ViewModePlayerView {
			t.Fatalf("Camera 应深拷贝，实际被修改为 %s", c.Camera.Mode)
		}
	})

	t.Run("spoofed_force_mode_reason_migrated_when_player_view_disabled", func(t *testing.T) {
		t.Setenv("ALLOW_PLAYER_VIEW", "")
		for _, reason := range []string{"force_mode", " force_mode "} {
			clips := BuildCustomClips([]CustomClipInput{
				{
					StartSec: 160,
					EndSec:   175,
					Type:     TypeSkillshotKill,
					Camera: &CameraPlan{
						Mode:   "PLAYER_VIEW",
						Reason: reason,
						Cues:   []CameraCue{{AtSec: 5.0, Mode: ViewModeHeroChase}},
					},
					Summary: "伪造强制第一视角测试（第一视角）",
				},
			}, 30, 1000)
			if len(clips) != 1 || clips[0].Camera == nil || clips[0].Camera.Mode != ViewModeHeroChase || clips[0].Camera.Cues != nil || clips[0].Summary != "伪造强制第一视角测试" {
				t.Fatalf("BuildCustomClips 伪造 Reason=%q 应迁移为 hero_chase、清空 cue 并清理后缀: %+v", reason, clips)
			}
		}
	})

	t.Run("case_and_whitespace_player_view_variants_migrated", func(t *testing.T) {
		t.Setenv("ALLOW_PLAYER_VIEW", "")
		for _, v := range []ViewMode{" player_view ", "Player_View", "PLAYER_VIEW"} {
			clips := BuildCustomClips([]CustomClipInput{
				{
					StartSec: 160,
					EndSec:   175,
					Type:     TypeSkillshotKill,
					Camera: &CameraPlan{
						Mode:   v,
						Reason: "rule:skillshot_long_range",
						Cues:   []CameraCue{{AtSec: 5.0, Mode: v}},
					},
					Summary: "变体盲狙（第一视角）",
				},
			}, 30, 1000)
			if len(clips) != 1 {
				t.Fatalf("变体 %q 期望 1 段，实际 %d", v, len(clips))
			}
			c := clips[0]
			if c.Camera == nil || c.Camera.Mode != ViewModeHeroChase || c.Camera.Cues != nil {
				t.Fatalf("变体 %q 应经 BuildCustomClips 迁移为 hero_chase 且清空冗余 cue: %+v", v, c.Camera)
			}
			if c.Summary != "变体盲狙" {
				t.Fatalf("变体 %q 应清理（第一视角）后缀，实际 %q", v, c.Summary)
			}
			// 验证幂等性
			again := NormalizeCameraPlan(c.Camera)
			if again.Mode != ViewModeHeroChase || again.Cues != nil {
				t.Fatalf("变体 %q 二次规范化应幂等: %+v", v, again)
			}
		}
	})
}

func TestPhase4TuneSummaryAndAbilityCN(t *testing.T) {
	abilityCases := map[string]string{
		"invoker_sun_strike":           "阳炎冲击(天火)",
		"invoker_tornado":              "强袭飓风",
		"invoker_chaos_meteor":         "混沌陨石",
		"invoker_deafening_blast":      "超震声波",
		"invoker_emp":                  "电磁脉冲",
		"invoker_cold_snap":            "急速冷却",
		"invoker_ghost_walk":           "幽灵漫步",
		"invoker_alacrity":             "灵动迅捷",
		"invoker_forge_spirit":         "熔炉精灵",
		"invoker_ice_wall":             "寒冰之墙",
		"modifier_invoker_tornado":     "强袭飓风",
		"modifier_dazzle_shallow_grave": "薄葬",
		"pudge_meat_hook":              "肉钩",
		"item_dagon_5":                 "达贡之神力",
		"item_glimmer_cape":            "微光披风",
		"unknown_custom_spell":         "Unknown Custom Spell",
		"":                             "",
	}
	for raw, want := range abilityCases {
		if got := AbilityCNName(raw); got != want {
			t.Fatalf("AbilityCNName(%q) = %q，期望 %q", raw, got, want)
		}
	}

	evKill := FormatKeyEventDesc(KeyEvent{Type: "kill", Target: "npc_dota_hero_necrolyte", Detail: "invoker_sun_strike"})
	if evKill != "阳炎冲击(天火) 击杀 瘟疫法师" {
		t.Fatalf("kill desc 不符: %q", evKill)
	}
	evLowHP := FormatKeyEventDesc(KeyEvent{Type: "low_hp", Detail: "hp_8%"})
	if evLowHP != "残血 8%" {
		t.Fatalf("low_hp desc 不符: %q", evLowHP)
	}
	evUlt := FormatKeyEventDesc(KeyEvent{Type: "ultimate", Detail: "modifier_invoker_tornado"})
	if evUlt != "强袭飓风 团控" {
		t.Fatalf("ultimate desc 不符: %q", evUlt)
	}

	// 验证一血远距天火单杀摘要与技能狙杀第一视角摘要。
	tl := baseTestTimeline()
	tl.FirstBlood = &FirstBloodRecord{Sec: 6.2, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_necrolyte"}
	tl.Kills = []KillRecord{
		{Sec: 6.2, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_necrolyte", Inflictor: "invoker_sun_strike", Distance: 1228},
	}
	tl.Finalize()
	clipFB := Clip{
		Type:      TypeSoloKill,
		Label:     LabelSoloKill,
		StartSec:  0,
		EndSec:    10.2,
		Tags:      []string{"solo_kill", "first_blood", "mid_range"},
		KeyEvents: []KeyEvent{{Sec: 6.2, Type: "kill", Target: "npc_dota_hero_necrolyte", Detail: "invoker_sun_strike"}},
	}
	s := BuildClipSummary(&clipFB, tl)
	if !strings.Contains(s, "一血") || !strings.Contains(s, "1228码") || !strings.Contains(s, "阳炎冲击(天火)") || !strings.Contains(s, "瘟疫法师") {
		t.Fatalf("一血天火摘要缺少关键事实: %q", s)
	}
	if clipFB.KeyEvents[0].Desc != "阳炎冲击(天火) 击杀 瘟疫法师" {
		t.Fatalf("BuildClipSummary 应同时填充 KeyEvent.Desc，实际 %q", clipFB.KeyEvents[0].Desc)
	}
}

func TestPhase4TuneFourRealReplaysAudit(t *testing.T) {
	replays := []int64{9096739298, 9118867283, 9135204570, 9109212944}
	for _, matchID := range replays {
		demPath := filepath.Join("..", "..", "data", "replays", fmt.Sprintf("%d.dem", matchID))
		if _, err := os.Stat(demPath); err != nil {
			t.Skipf("回放 %s 不存在，跳过", demPath)
		}
		h, err := ParseFile(demPath, Options{MatchID: matchID, Steam32ID: 172287252})
		if err != nil {
			t.Fatalf("ParseFile(%d) 失败: %v", matchID, err)
		}
		totalDur := 0.0
		for _, c := range h.Clips {
			totalDur += c.EndSec - c.StartSec
		}
		t.Logf("=== MATCH %d (%s/%s slot=%d KDA=%d/%d/%d dur=%.2fs clips=%d total=%.2fs) ===",
			matchID, h.HeroName, h.HeroCN, h.PlayerSlot, h.Kills, h.Deaths, h.Assists, h.MatchDurationSec, len(h.Clips), totalDur)
		for _, c := range h.Clips {
			if strings.TrimSpace(c.Summary) == "" {
				t.Fatalf("match %d clip %s 缺少 Summary", matchID, c.ID)
			}
			camMode := ""
			if c.Camera != nil {
				camMode = string(c.Camera.Mode)
			}
			var keDescs []string
			for _, ke := range c.KeyEvents {
				if strings.TrimSpace(ke.Desc) == "" {
					t.Fatalf("match %d clip %s KeyEvent(%+v) 缺少 Desc", matchID, c.ID, ke)
				}
				keDescs = append(keDescs, fmt.Sprintf("%.2fs[%s:%s]", ke.Sec, ke.Type, ke.Desc))
			}
			t.Logf("  %s | %s (%s) | %.2f-%.2fs (%.2fs) | score=%d | cam=%s | tags=%v | summary=%q | ke=%v",
				c.ID, c.Type, ClipLabelCN(c.Type), c.StartSec, c.EndSec, c.EndSec-c.StartSec, c.Score, camMode, c.Tags, c.Summary, keDescs)
		}
	}
}

package analyzer

import (
	"os"
	"path/filepath"
	"testing"
)

func baseTestTimeline() *MatchTimeline {
	return &MatchTimeline{
		MatchID:       42,
		TickRate:      30,
		GameStartTick: 3000,
		DurationSec:   2400,
		Winner:        TeamRadiant,
		Target:        &Player{Index: 0, Slot: 0, Steam32: 1001, Team: TeamRadiant, HeroNPC: "npc_dota_hero_invoker"},
		Players: map[int]*Player{
			0: {Index: 0, Slot: 0, Steam32: 1001, Team: TeamRadiant, HeroNPC: "npc_dota_hero_invoker"},
			1: {Index: 1, Slot: 1, Steam32: 1002, Team: TeamRadiant, HeroNPC: "npc_dota_hero_lion"},
			5: {Index: 5, Slot: 128, Steam32: 2001, Team: TeamDire, HeroNPC: "npc_dota_hero_axe"},
			6: {Index: 6, Slot: 129, Steam32: 2002, Team: TeamDire, HeroNPC: "npc_dota_hero_lina"},
			7: {Index: 7, Slot: 130, Steam32: 2003, Team: TeamDire, HeroNPC: "npc_dota_hero_pudge"},
			8: {Index: 8, Slot: 131, Steam32: 2004, Team: TeamDire, HeroNPC: "npc_dota_hero_sniper"},
			9: {Index: 9, Slot: 132, Steam32: 2005, Team: TeamDire, HeroNPC: "npc_dota_hero_abaddon"},
		},
	}
}

func TestEngineAllElevenMigratedDetectors(t *testing.T) {
	eng := DefaultEngine()

	t.Run("multikill_rampage_and_double", func(t *testing.T) {
		tl := baseTestTimeline()
		tl.Kills = []KillRecord{
			{Sec: 300, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_axe"},
			{Sec: 305, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_lina"},
			{Sec: 600, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_axe"},
			{Sec: 604, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_lina"},
			{Sec: 608, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_pudge"},
			{Sec: 612, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_sniper"},
			{Sec: 616, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_abaddon"},
		}
		clips := eng.Analyze(tl)
		if len(clips) != 2 || clips[0].Type != TypeDoubleKill || clips[1].Type != TypeRampage {
			t.Fatalf("期望 double_kill + rampage，实际 %+v", clips)
		}
		if clips[0].Camera == nil || clips[0].Camera.Mode != ViewModeHeroChase {
			t.Fatalf("默认镜头应为 hero_chase: %+v", clips[0].Camera)
		}
	})

	t.Run("clutch_buyback_aegis_roshan_wipe", func(t *testing.T) {
		tl := baseTestTimeline()
		// 1) Clutch kill @ 400..404
		tl.Damages = []DamageRecord{
			{Sec: 400, Attacker: "npc_dota_hero_axe", AttackerIsHero: true, Target: tl.Target.HeroNPC, Value: 400, RemainingHP: 110},
			{Sec: 911, Attacker: tl.Target.HeroNPC, AttackerIsHero: true, Target: "npc_dota_hero_lina", Value: 500, RemainingHP: 0},
		}
		tl.Kills = []KillRecord{
			{Sec: 404, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_axe", Inflictor: "invoker_sun_strike"},
			{Sec: 912, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_lina"},
			{Sec: 1505, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_pudge"},
		}
		// 2) Buyback turnaround @ 900 -> kill @ 912
		tl.Buybacks = []BuybackEvent{{Sec: 900, PlayerIdx: 0, HeroNPC: tl.Target.HeroNPC}}
		// 3) Aegis snatch @ 1202 via CombatLog AEGIS_TAKEN (fusing both sources)
		tl.Roshans = []RoshanRecord{
			{Sec: 1200, KillerTeam: TeamDire, FromChat: true},
			{Sec: 1500, KillerTeam: TeamRadiant, FromChat: true},
		}
		tl.AegisPickups = []AegisPickupRecord{
			{Sec: 1202, PlayerIdx: -1, HeroNPC: tl.Target.HeroNPC, FromCombatLog: true},
		}
		// 4) Roshan wipe @ 1500 ± 30s (3 enemy deaths, target participated)
		tl.EnemyDeaths = []CombatDeath{
			{Sec: 912, Victim: "npc_dota_hero_lina", TargetParticipated: true, TargetKilled: true},
			{Sec: 1495, Victim: "npc_dota_hero_axe", TargetParticipated: false},
			{Sec: 1505, Victim: "npc_dota_hero_pudge", TargetParticipated: true, TargetKilled: true},
			{Sec: 1510, Victim: "npc_dota_hero_sniper", TargetParticipated: false},
		}

		clips := eng.Analyze(tl)
		want := []string{TypeClutchKill, TypeBuybackTurnaround, TypeAegisSnatch, TypeRoshanWipe}
		if len(clips) != len(want) {
			t.Fatalf("期望 %d 段 (%v)，实际 %d: %+v", len(want), want, len(clips), clips)
		}
		for i, w := range want {
			if clips[i].Type != w {
				t.Fatalf("clip[%d] 期望 %s，实际 %s", i, w, clips[i].Type)
			}
		}
	})

	t.Run("godlike_shutdown_and_solo_kill_fallback", func(t *testing.T) {
		tl := baseTestTimeline()
		tl.Kills = []KillRecord{
			{Sec: 300, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_axe"},
			{Sec: 800, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_lina"},
			{Sec: 1400, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_pudge"},
		}
		tl.EndKillstreaks = []StreakEvent{
			{Sec: 800, Attacker: tl.Target.HeroNPC, Streak: 10},
		}
		clips := eng.Analyze(tl)
		// godlike(42 < HighScoreThreshold=45) -> 0 high-score clips -> 补 2 段不重叠 solo_kill (300, 1400)
		if len(clips) != 3 {
			t.Fatalf("期望 3 段（1 godlike + 2 solo_kill 兜底），实际 %d: %+v", len(clips), clips)
		}
		if clips[1].Type != TypeGodlike {
			t.Fatalf("第 2 段应为 godlike，实际 %+v", clips[1])
		}
	})
}

type fakeBlindSnipeDetector struct{}

func (fakeBlindSnipeDetector) ID() string { return "blind_snipe_custom" }
func (fakeBlindSnipeDetector) Meta() SceneMeta {
	return SceneMeta{
		Type:           "blind_snipe_custom",
		Label:          "BLIND SNIPE",
		LabelCN:        "盲狙天火",
		Category:       CategoryPrimary,
		BaseScore:      66,
		Priority:       8,
		PreExpandSec:   6,
		PostExpandSec:  4,
		MaxDurationSec: 16,
	}
}
func (fakeBlindSnipeDetector) Detect(tl *MatchTimeline) []Moment {
	var out []Moment
	for _, k := range tl.Kills {
		if k.Attacker == tl.TargetNPC() && k.LongRange {
			out = append(out, Moment{
				Type:        "blind_snipe_custom",
				StartSec:    k.Sec,
				EndSec:      k.Sec,
				TargetKills: 1,
				Tags:        []string{"long_range"},
			})
		}
	}
	return out
}

type fakeTagEnricher struct{}

func (fakeTagEnricher) ID() string { return "fake_tagger" }
func (fakeTagEnricher) Enrich(_ *MatchTimeline, m *Moment) {
	m.Tags = append(m.Tags, "enriched_ok")
}

func TestEngineExtensibleCustomDetectorAndEnricher(t *testing.T) {
	reg := NewRegistry()
	reg.RegisterDetector(fakeBlindSnipeDetector{})
	reg.RegisterEnricher(KeyEventEnricher{})
	reg.RegisterEnricher(fakeTagEnricher{})

	eng := NewEngine(reg, DefaultEngineConfig())
	tl := baseTestTimeline()
	tl.Kills = []KillRecord{
		{Sec: 757.2, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_sniper", Inflictor: "invoker_sun_strike", LongRange: true, Distance: 2480},
	}

	clips := eng.Analyze(tl)
	if len(clips) != 1 {
		t.Fatalf("期望 1 段盲狙片段，实际 %d: %+v", len(clips), clips)
	}
	c := clips[0]
	if c.Type != "blind_snipe_custom" || c.Label != "BLIND SNIPE" || c.Score != 66 {
		t.Fatalf("自定义 Detector 输出不符: %+v", c)
	}
	// CameraDirector 自动识别 long_range 标签：默认使用 hero_chase 且保留 rule:skillshot_long_range。
	if c.Camera == nil || c.Camera.Mode != ViewModeHeroChase || c.Camera.Reason != "rule:skillshot_long_range" {
		t.Fatalf("默认配置下 long_range 应规划 hero_chase (rule:skillshot_long_range)，实际 %+v", c.Camera)
	}
	hasEnriched := false
	for _, tag := range c.Tags {
		if tag == "enriched_ok" {
			hasEnriched = true
		}
	}
	if !hasEnriched {
		t.Fatalf("自定义 Enricher 标签未生效: %v", c.Tags)
	}
}

func TestEngineConfigOverridesAndDisable(t *testing.T) {
	cfg := DefaultEngineConfig()
	cfg.DisabledDetectors = map[string]bool{TypeDoubleKill: true}
	boostScore := 88
	maxDur := 14.0
	cfg.SceneOverrides = map[string]SceneOverride{
		TypeTeamfight: {BaseScore: &boostScore, MaxDurationSec: &maxDur},
	}
	eng := NewEngine(DefaultRegistry(), cfg)

	tl := baseTestTimeline()
	tl.Kills = []KillRecord{
		{Sec: 200, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_axe"},
		{Sec: 205, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_lina"},
		{Sec: 600, Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_pudge"},
	}
	tl.EnemyDeaths = []CombatDeath{
		{Sec: 595, Victim: "npc_dota_hero_axe", TargetParticipated: true},
		{Sec: 600, Victim: "npc_dota_hero_pudge", TargetParticipated: true, TargetKilled: true},
		{Sec: 610, Victim: "npc_dota_hero_sniper", TargetParticipated: false},
	}

	clips := eng.Analyze(tl)
	if len(clips) != 1 || clips[0].Type != TypeTeamfight {
		t.Fatalf("禁用 double_kill 后应仅剩 teamfight（且满足高分 >=1 加上单杀兜底? 200/205 为 2-kill 链不算单杀），实际 %+v", clips)
	}
	if clips[0].Score != 88 {
		t.Fatalf("SceneOverrides BaseScore=88 未生效，实际 %d", clips[0].Score)
	}
	if dur := clips[0].EndSec - clips[0].StartSec; dur > 14.05 {
		t.Fatalf("SceneOverrides MaxDurationSec=14 未生效，实际时长 %.2fs", dur)
	}
}

func TestExtractTimelineAndParseFileRealReplaySmoke(t *testing.T) {
	demPath := filepath.Join("..", "..", "data", "replays", "9118867283.dem")
	if _, err := os.Stat(demPath); err != nil {
		t.Skipf("真实回放不存在，跳过冒烟测试: %v", err)
	}

	tl, err := ExtractTimeline(demPath, Options{MatchID: 9118867283, Steam32ID: 172287252})
	if err != nil {
		t.Fatalf("ExtractTimeline 失败: %v", err)
	}
	if tl.Target == nil || tl.Target.HeroNPC != "npc_dota_hero_invoker" || tl.KillsCount != 12 || tl.DeathsCount != 1 || tl.AssistsCount != 22 {
		t.Fatalf("玩家/KDA 解析异常: target=%+v KDA=%d/%d/%d", tl.Target, tl.KillsCount, tl.DeathsCount, tl.AssistsCount)
	}
	if len(tl.HeroPositions["npc_dota_hero_invoker"]) == 0 || len(tl.HeroMaxHPs["npc_dota_hero_invoker"]) == 0 {
		t.Fatalf("稀疏英雄状态追踪未产出位置或最大血量: pos=%d maxhp=%d", len(tl.HeroPositions["npc_dota_hero_invoker"]), len(tl.HeroMaxHPs["npc_dota_hero_invoker"]))
	}
	if len(tl.Casts) == 0 || len(tl.Modifiers) == 0 || len(tl.Damages) == 0 {
		t.Fatalf("战斗事实表缺失: casts=%d mods=%d dmgs=%d", len(tl.Casts), len(tl.Modifiers), len(tl.Damages))
	}

	// 验证真实天火超远距离击杀（~169.87s，距离 ~6212）。
	foundLongRangeSunStrike := false
	for _, k := range tl.Kills {
		if k.Attacker == "npc_dota_hero_invoker" && k.Inflictor == "invoker_sun_strike" && k.LongRange && k.Distance > 5000 {
			foundLongRangeSunStrike = true
			if k.AttackerLevel <= 0 || k.TargetLevel <= 0 {
				t.Fatalf("英雄等级追踪未填充: attLvl=%d tgtLvl=%d", k.AttackerLevel, k.TargetLevel)
			}
			break
		}
	}
	if !foundLongRangeSunStrike {
		t.Fatalf("未在 9118867283 中提取到超远距离天火击杀 (d>5000)")
	}

	// 验证 ParseFile 端到端产出，且臃肿的 47.27s 团战已被裁切到 <= 28s。
	h, err := ParseFile(demPath, Options{MatchID: 9118867283, Steam32ID: 172287252})
	if err != nil {
		t.Fatalf("ParseFile 失败: %v", err)
	}
	if len(h.Clips) == 0 || len(h.Clips) > MaxClips {
		t.Fatalf("期望 1..%d 段高光，实际 %d: %+v", MaxClips, len(h.Clips), h.Clips)
	}
	for _, c := range h.Clips {
		t.Logf("clip %s: type=%s label=%q [%.2f, %.2f] dur=%.2fs score=%d cam=%v tags=%v ke=%+v",
			c.ID, c.Type, c.Label, c.StartSec, c.EndSec, c.EndSec-c.StartSec, c.Score, c.Camera, c.Tags, c.KeyEvents)
		if c.Camera == nil || c.Camera.Mode == "" {
			t.Fatalf("clip %s 未填充 CameraPlan: %+v", c.ID, c)
		}
		if c.Type == TypeTeamfight && (c.EndSec-c.StartSec) > 28.05 {
			t.Fatalf("臃肿团战未被裁切到 <=28s: %s [%.2f, %.2f] dur=%.2fs", c.ID, c.StartSec, c.EndSec, c.EndSec-c.StartSec)
		}
	}
}

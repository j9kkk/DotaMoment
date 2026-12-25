package analyzer

import (
	"os"
	"path/filepath"
	"testing"
)

func makeM4BTimeline(targetNPC string, enemies []string) *MatchTimeline {
	players := map[int]*Player{
		0: {Index: 0, Slot: 0, Steam32: 1001, Team: TeamRadiant, HeroNPC: targetNPC},
		1: {Index: 1, Slot: 1, Steam32: 1002, Team: TeamRadiant, HeroNPC: "npc_dota_hero_crystal_maiden"},
	}
	playerOf := map[string]int{
		targetNPC:                     0,
		"npc_dota_hero_crystal_maiden": 1,
	}
	for i, e := range enemies {
		idx := 5 + i
		players[idx] = &Player{Index: idx, Slot: 128 + i, Steam32: int64(2001 + i), Team: TeamDire, HeroNPC: e}
		playerOf[e] = idx
	}
	return &MatchTimeline{
		MatchID:     900001,
		TickRate:    30,
		DurationSec: 2400,
		Target:      players[0],
		Players:     players,
		PlayerOfNPC: playerOf,
	}
}

func TestM4B_SevenP0GenericDetectors(t *testing.T) {
	enemies := []string{"npc_dota_hero_lion", "npc_dota_hero_lina", "npc_dota_hero_sven"}

	t.Run("first_blood positive and negative", func(t *testing.T) {
		tl := makeM4BTimeline("npc_dota_hero_axe", enemies)
		tl.FirstBlood = &FirstBloodRecord{Sec: 95, Attacker: "npc_dota_hero_axe", Target: "npc_dota_hero_lion"}
		tl.Finalize()
		got := (FirstBloodDetector{}).Detect(tl)
		if len(got) != 1 || got[0].Type != TypeFirstBlood {
			t.Fatalf("expected 1 first_blood moment, got %+v", got)
		}

		tlNeg := makeM4BTimeline("npc_dota_hero_axe", enemies)
		tlNeg.FirstBlood = &FirstBloodRecord{Sec: 95, Attacker: "npc_dota_hero_lion", Target: "npc_dota_hero_axe"}
		tlNeg.Finalize()
		if gotNeg := (FirstBloodDetector{}).Detect(tlNeg); len(gotNeg) != 0 {
			t.Fatalf("expected 0 first_blood moments for enemy attacker, got %+v", gotNeg)
		}
	})

	t.Run("shutdown requires streak >= 5", func(t *testing.T) {
		tl := makeM4BTimeline("npc_dota_hero_axe", enemies)
		tl.EndKillstreaks = []StreakEvent{
			{Sec: 400, Attacker: "npc_dota_hero_axe", Target: "npc_dota_hero_lion", Streak: 3},
			{Sec: 800, Attacker: "npc_dota_hero_axe", Target: "npc_dota_hero_lina", Streak: 7},
		}
		tl.Finalize()
		got := (ShutdownDetector{}).Detect(tl)
		if len(got) != 1 || got[0].Type != TypeShutdown || got[0].StartSec != 800 {
			t.Fatalf("expected 1 shutdown at 800s, got %+v", got)
		}
	})

	t.Run("blink_initiation detects blink into multi-hero CC + multi-kill and rejects noisy silence", func(t *testing.T) {
		tl := makeM4BTimeline("npc_dota_hero_earthshaker", enemies)
		tl.Casts = []CastRecord{
			{Sec: 600, Caster: "npc_dota_hero_earthshaker", Ability: "item_blink", IsItem: true, IsMobility: true},
			{Sec: 600.4, Caster: "npc_dota_hero_earthshaker", Ability: "earthshaker_fissure"},
		}
		tl.Modifiers = []ModifierRecord{
			{Sec: 600.5, Caster: "npc_dota_hero_earthshaker", Target: "npc_dota_hero_lion", Ability: "earthshaker_fissure", IsStun: true},
			{Sec: 600.5, Caster: "npc_dota_hero_earthshaker", Target: "npc_dota_hero_lina", Ability: "earthshaker_fissure", IsStun: true},
		}
		tl.EnemyDeaths = []CombatDeath{
			{Sec: 603.0, Victim: "npc_dota_hero_lion", TargetParticipated: true, TargetKilled: true},
			{Sec: 604.2, Victim: "npc_dota_hero_lina", TargetParticipated: true, TargetKilled: false},
		}
		tl.Finalize()
		got := (BlinkInitiationDetector{}).Detect(tl)
		if len(got) != 1 || got[0].Type != TypeBlinkInitiation {
			t.Fatalf("expected 1 blink_initiation moment, got %+v", got)
		}

		// Non-hard-CC silence (e.g. Orchid) must NOT falsely trigger blink_initiation.
		tlNoise := makeM4BTimeline("npc_dota_hero_invoker", enemies)
		tlNoise.Casts = []CastRecord{
			{Sec: 800, Caster: "npc_dota_hero_invoker", Ability: "item_blink", IsItem: true, IsMobility: true},
			{Sec: 800.3, Caster: "npc_dota_hero_invoker", Ability: "item_orchid", IsItem: true},
		}
		tlNoise.Modifiers = []ModifierRecord{
			{Sec: 800.4, Caster: "npc_dota_hero_invoker", Target: "npc_dota_hero_lion", Ability: "item_orchid", IsSilence: true},
			{Sec: 800.4, Caster: "npc_dota_hero_invoker", Target: "npc_dota_hero_lina", Ability: "item_orchid", IsSilence: true},
		}
		tlNoise.EnemyDeaths = []CombatDeath{
			{Sec: 802.0, Victim: "npc_dota_hero_lion", TargetParticipated: true, TargetKilled: false},
			{Sec: 803.0, Victim: "npc_dota_hero_lina", TargetParticipated: true, TargetKilled: false},
		}
		tlNoise.Finalize()
		if gotNoise := (BlinkInitiationDetector{}).Detect(tlNoise); len(gotNoise) != 0 {
			t.Fatalf("expected silence-only blink to be rejected, got %+v", gotNoise)
		}
	})

	t.Run("great_escape requires critical HP, >=2 attackers, escape ability, and survival", func(t *testing.T) {
		tl := makeM4BTimeline("npc_dota_hero_puck", enemies)
		tl.Damages = []DamageRecord{
			{Sec: 500, Attacker: "npc_dota_hero_lion", AttackerIsHero: true, Target: "npc_dota_hero_puck", Value: 300, RemainingHP: 500, MaxHP: 1200, HPPct: 0.42},
			{Sec: 502, Attacker: "npc_dota_hero_lina", AttackerIsHero: true, Target: "npc_dota_hero_puck", Value: 410, RemainingHP: 90, MaxHP: 1200, HPPct: 0.075},
		}
		tl.Casts = []CastRecord{
			{Sec: 502.3, Caster: "npc_dota_hero_puck", Ability: "item_blink", IsItem: true, IsMobility: true},
		}
		tl.Finalize()
		got := (GreatEscapeDetector{}).Detect(tl)
		if len(got) != 1 || got[0].Type != TypeGreatEscape {
			t.Fatalf("expected 1 great_escape moment, got %+v", got)
		}

		// Dying 4s later must disqualify escape.
		tl.Deaths = []DeathRecord{{Sec: 506, Victim: "npc_dota_hero_puck", Attacker: "npc_dota_hero_sven"}}
		tl.Finalize()
		if gotDead := (GreatEscapeDetector{}).Detect(tl); len(gotDead) != 0 {
			t.Fatalf("expected 0 great_escape moments when dying 4s later, got %+v", gotDead)
		}
	})

	t.Run("reincarnation_turn detects turnaround kill after Aegis/Wraith King revive", func(t *testing.T) {
		tl := makeM4BTimeline("npc_dota_hero_skeleton_king", enemies)
		tl.Deaths = []DeathRecord{
			{Sec: 900, Victim: "npc_dota_hero_skeleton_king", Attacker: "npc_dota_hero_sven", WillReincarnate: true},
		}
		tl.EnemyDeaths = []CombatDeath{
			{Sec: 908, Victim: "npc_dota_hero_sven", TargetParticipated: true, TargetKilled: true},
		}
		tl.Finalize()
		got := (ReincarnationTurnDetector{}).Detect(tl)
		if len(got) != 1 || got[0].Type != TypeReincarnationTurn {
			t.Fatalf("expected 1 reincarnation_turn moment, got %+v", got)
		}
	})

	t.Run("spell_counter requires high-impact enemy ability and turnaround participation", func(t *testing.T) {
		tl := makeM4BTimeline("npc_dota_hero_antimage", enemies)
		tl.SpellAbsorbs = []SpellDodgeRecord{
			{Sec: 700, Evader: "npc_dota_hero_antimage", Attacker: "npc_dota_hero_lion", Ability: "lion_finger_of_death"},
		}
		tl.EnemyDeaths = []CombatDeath{
			{Sec: 703, Victim: "npc_dota_hero_lion", TargetParticipated: true, TargetKilled: true},
		}
		tl.Finalize()
		got := (SpellCounterDetector{}).Detect(tl)
		if len(got) != 1 || got[0].Type != TypeSpellCounter {
			t.Fatalf("expected 1 spell_counter moment, got %+v", got)
		}
	})

	t.Run("smoke_gank detects multi-kill ambush and rejects single-assist noise", func(t *testing.T) {
		tl := makeM4BTimeline("npc_dota_hero_rubick", enemies)
		tl.Modifiers = []ModifierRecord{
			{Sec: 1100, Caster: "npc_dota_hero_rubick", Target: "npc_dota_hero_rubick", Modifier: "modifier_smoke_of_deceit"},
		}
		tl.EnemyDeaths = []CombatDeath{
			{Sec: 1118, Victim: "npc_dota_hero_sven", TargetParticipated: true, TargetKilled: false},
		}
		tl.Finalize()
		if gotSingle := (SmokeGankDetector{}).Detect(tl); len(gotSingle) != 0 {
			t.Fatalf("expected single-assist smoke gank to be rejected, got %+v", gotSingle)
		}

		tl.EnemyDeaths = append(tl.EnemyDeaths, CombatDeath{
			Sec: 1121, Victim: "npc_dota_hero_lina", TargetParticipated: true, TargetKilled: true,
		})
		tl.Finalize()
		got := (SmokeGankDetector{}).Detect(tl)
		if len(got) != 1 || got[0].Type != TypeSmokeGank {
			t.Fatalf("expected 1 smoke_gank moment on multi-kill ambush, got %+v", got)
		}
	})
}

func TestM4B_HeroDetectors_Constructors_O1Routing_AndStatusGates(t *testing.T) {
	enemies := []string{"npc_dota_hero_lion", "npc_dota_hero_lina", "npc_dota_hero_sven"}
	reg := DefaultRegistry()

	if len(reg.AllHeroDetectors()) < 24 {
		t.Fatalf("expected >= 24 registered hero detectors, got %d", len(reg.AllHeroDetectors()))
	}
	// O(1) routing: querying invoker returns only invoker rules, never axe rules.
	invDets := reg.HeroDetectorsFor("invoker")
	if len(invDets) != 1 || invDets[0].VariantID() != "invoker_sunstrike_snipe" {
		t.Fatalf("unexpected O(1) hero routing for invoker: %+v", invDets)
	}

	t.Run("projectile_snipe: invoker sunstrike snipe propagates Clip.Variant", func(t *testing.T) {
		tl := makeM4BTimeline("npc_dota_hero_invoker", enemies)
		tl.Kills = []KillRecord{
			{
				Sec:                   650,
				Attacker:              "npc_dota_hero_invoker",
				Target:                "npc_dota_hero_lion",
				Inflictor:             "invoker_sun_strike",
				Distance:              2400,
				VisibleToAttackerTeam: boolPtr(false),
			},
		}
		tl.Finalize()
		clips := DefaultEngine().Analyze(tl)
		found := false
		for _, c := range clips {
			if c.Variant == "invoker_sunstrike_snipe" && c.Type == TypeSkillshotKill {
				found = true
			}
		}
		if !found {
			t.Fatalf("expected clip with variant=invoker_sunstrike_snipe, got %+v", clips)
		}

		// Regression: missed Sunstrike cast earlier must NOT falsely attribute an unrelated EMP kill.
		tlMiss := makeM4BTimeline("npc_dota_hero_invoker", enemies)
		tlMiss.Casts = []CastRecord{
			{Sec: 647.5, Caster: "npc_dota_hero_invoker", Ability: "invoker_sun_strike"},
		}
		tlMiss.Kills = []KillRecord{
			{
				Sec:       650,
				Attacker:  "npc_dota_hero_invoker",
				Target:    "npc_dota_hero_lion",
				Inflictor: "invoker_emp",
				Distance:  2100,
			},
		}
		tlMiss.Finalize()
		for _, hd := range reg.HeroDetectorsFor("invoker") {
			if m := hd.Detect(tlMiss); len(m) != 0 {
				t.Fatalf("expected missed sunstrike + EMP kill NOT to match invoker_sunstrike_snipe, got %+v", m)
			}
		}
	})

	t.Run("projectile_snipe: pudge blind hook rejects visible target, accepts fog target", func(t *testing.T) {
		tlVis := makeM4BTimeline("npc_dota_hero_pudge", enemies)
		tlVis.Kills = []KillRecord{
			{Sec: 300, Attacker: "npc_dota_hero_pudge", Target: "npc_dota_hero_lion", Inflictor: "pudge_meat_hook", Distance: 1100, VisibleToAttackerTeam: boolPtr(true)},
		}
		tlVis.Finalize()
		for _, hd := range reg.HeroDetectorsFor("pudge") {
			if m := hd.Detect(tlVis); len(m) != 0 {
				t.Fatalf("expected pudge_blind_hook to reject visible kill, got %+v", m)
			}
		}

		tlFog := makeM4BTimeline("npc_dota_hero_pudge", enemies)
		tlFog.Kills = []KillRecord{
			{Sec: 300, Attacker: "npc_dota_hero_pudge", Target: "npc_dota_hero_lion", Inflictor: "pudge_meat_hook", Distance: 1100, VisibleToAttackerTeam: boolPtr(false)},
		}
		tlFog.Finalize()
		got := reg.HeroDetectorsFor("pudge")[0].Detect(tlFog)
		if len(got) != 1 || got[0].Variant != "pudge_blind_hook" {
			t.Fatalf("expected pudge_blind_hook for fog kill, got %+v", got)
		}
	})

	t.Run("aoe_impact: magnataur rp_skewer requires follow_up skewer", func(t *testing.T) {
		tl := makeM4BTimeline("npc_dota_hero_magnataur", enemies)
		tl.Casts = []CastRecord{
			{Sec: 1000, Caster: "npc_dota_hero_magnataur", Ability: "magnataur_reverse_polarity", IsUltimate: true},
		}
		tl.Modifiers = []ModifierRecord{
			{Sec: 1000.2, Caster: "npc_dota_hero_magnataur", Target: "npc_dota_hero_lion", Ability: "magnataur_reverse_polarity", IsStun: true},
			{Sec: 1000.2, Caster: "npc_dota_hero_magnataur", Target: "npc_dota_hero_lina", Ability: "magnataur_reverse_polarity", IsStun: true},
			{Sec: 1000.2, Caster: "npc_dota_hero_magnataur", Target: "npc_dota_hero_sven", Ability: "magnataur_reverse_polarity", IsStun: true},
		}
		tl.EnemyDeaths = []CombatDeath{
			{Sec: 1003, Victim: "npc_dota_hero_lion", TargetParticipated: true, TargetKilled: false},
		}
		tl.Finalize()
		hd := reg.HeroDetectorsFor("magnataur")[0]
		if got := hd.Detect(tl); len(got) != 0 {
			t.Fatalf("expected 0 moments without skewer follow-up, got %+v", got)
		}
		tl.Casts = append(tl.Casts, CastRecord{Sec: 1001.0, Caster: "npc_dota_hero_magnataur", Ability: "magnataur_skewer"})
		tl.Finalize()
		got := hd.Detect(tl)
		if len(got) != 1 || got[0].Variant != "magnataur_rp_skewer" {
			t.Fatalf("expected magnataur_rp_skewer with skewer follow-up, got %+v", got)
		}
	})

	t.Run("chain_ability: axe dunk chain and rubick stolen ult", func(t *testing.T) {
		tlAxe := makeM4BTimeline("npc_dota_hero_axe", enemies)
		tlAxe.Casts = []CastRecord{
			{Sec: 800, Caster: "npc_dota_hero_axe", Ability: "axe_culling_blade", IsUltimate: true},
			{Sec: 804, Caster: "npc_dota_hero_axe", Ability: "axe_culling_blade", IsUltimate: true},
		}
		tlAxe.Kills = []KillRecord{
			{Sec: 800.1, Attacker: "npc_dota_hero_axe", Target: "npc_dota_hero_lion", Inflictor: "axe_culling_blade"},
			{Sec: 804.1, Attacker: "npc_dota_hero_axe", Target: "npc_dota_hero_lina", Inflictor: "axe_culling_blade"},
		}
		tlAxe.Finalize()
		gotAxe := reg.HeroDetectorsFor("axe")[0].Detect(tlAxe)
		if len(gotAxe) != 1 || gotAxe[0].Variant != "axe_dunk_chain" {
			t.Fatalf("expected axe_dunk_chain, got %+v", gotAxe)
		}

		tlRub := makeM4BTimeline("npc_dota_hero_rubick", enemies)
		tlRub.Casts = []CastRecord{
			{Sec: 900, Caster: "npc_dota_hero_rubick", Ability: "rubick_spell_steal", IsUltimate: true},
			{Sec: 902, Caster: "npc_dota_hero_rubick", Ability: "enigma_black_hole", IsUltimate: true},
		}
		tlRub.Kills = []KillRecord{
			{Sec: 905, Attacker: "npc_dota_hero_rubick", Target: "npc_dota_hero_lion", Inflictor: "enigma_black_hole"},
		}
		tlRub.Finalize()
		gotRub := reg.HeroDetectorsFor("rubick")[0].Detect(tlRub)
		if len(gotRub) != 1 || gotRub[0].Variant != "rubick_stolen_ult" {
			t.Fatalf("expected rubick_stolen_ult, got %+v", gotRub)
		}
	})

	t.Run("status gate blocks experimental lion_finger_delete under default ga config", func(t *testing.T) {
		tl := makeM4BTimeline("npc_dota_hero_lion", []string{"npc_dota_hero_axe", "npc_dota_hero_lina"})
		tl.Casts = []CastRecord{{Sec: 700, Caster: "npc_dota_hero_lion", Ability: "lion_finger_of_death", IsUltimate: true}}
		tl.Damages = []DamageRecord{{Sec: 700.2, Attacker: "npc_dota_hero_lion", AttackerIsHero: true, Target: "npc_dota_hero_lina", Inflictor: "lion_finger_of_death", Value: 1050}}
		tl.Kills = []KillRecord{{Sec: 700.2, Attacker: "npc_dota_hero_lion", Target: "npc_dota_hero_lina", Inflictor: "lion_finger_of_death"}}
		tl.Finalize()

		gaClips := DefaultEngine().Analyze(tl)
		for _, c := range gaClips {
			if c.Variant == "lion_finger_delete" {
				t.Fatalf("experimental rule lion_finger_delete must NOT activate under default ga gate")
			}
		}

		expCfg := DefaultEngineConfig()
		expCfg.MinHeroRuleStatus = "experimental"
		expClips := NewEngine(DefaultRegistry(), expCfg).Analyze(tl)
		found := false
		for _, c := range expClips {
			if c.Variant == "lion_finger_delete" {
				found = true
			}
		}
		if !found {
			t.Fatalf("expected lion_finger_delete when MinHeroRuleStatus=experimental, got %+v", expClips)
		}
	})
}

func TestM4B_TimelineUnitOwners_HeroHP_AndUnknownAbilityTelemetry(t *testing.T) {
	tl := makeM4BTimeline("npc_dota_hero_lone_druid", []string{"npc_dota_hero_lion"})
	tl.UnitOwners = map[string]string{
		"npc_dota_spirit_bear_custom": "npc_dota_hero_lone_druid",
	}
	tl.Damages = []DamageRecord{
		{Sec: 300, Attacker: "npc_dota_hero_lion", AttackerIsHero: true, Target: "npc_dota_hero_lone_druid", Value: 600, RemainingHP: 200, MaxHP: 1000, HPPct: 0.2},
	}
	tl.Casts = []CastRecord{
		{Sec: 301, Caster: "npc_dota_hero_lone_druid", Ability: "future_patch_unknown_spell"},
	}
	tl.Finalize()

	if got := tl.CanonicalOwner("npc_dota_lone_druid_bear1"); got != "npc_dota_hero_lone_druid" {
		t.Fatalf("prefix CanonicalOwner failed: got %q", got)
	}
	if got := tl.CanonicalOwner("npc_dota_spirit_bear_custom"); got != "npc_dota_hero_lone_druid" {
		t.Fatalf("UnitOwners CanonicalOwner failed: got %q", got)
	}
	hp, ok := tl.HeroHPAt("npc_dota_hero_lone_druid", 301.5)
	if !ok || hp.HP != 200 || hp.HPPct != 0.2 {
		t.Fatalf("HeroHPAt failed: ok=%v hp=%+v", ok, hp)
	}
	if tl.UnknownAbilities["future_patch_unknown_spell"] != 1 {
		t.Fatalf("expected unknown ability telemetry count=1, got %+v", tl.UnknownAbilities)
	}
}

func TestM4B_SelfKillAndAllyDenyRejectedAcrossDetectors(t *testing.T) {
	reg := DefaultRegistry()
	enemies := []string{"npc_dota_hero_lion", "npc_dota_hero_lina"}

	t.Run("chain_ability rejects self-kill and ally-deny from min_kills count", func(t *testing.T) {
		tl := makeM4BTimeline("npc_dota_hero_juggernaut", enemies)
		tl.Casts = []CastRecord{
			{Sec: 900, Caster: "npc_dota_hero_juggernaut", Ability: "juggernaut_omni_slash", IsUltimate: true},
		}
		// 1 enemy kill + 1 self-kill + 1 ally deny must count as only 1 enemy kill (< min_kills: 2).
		tl.Kills = []KillRecord{
			{Sec: 901.0, Attacker: "npc_dota_hero_juggernaut", Target: "npc_dota_hero_lion", Inflictor: "juggernaut_omni_slash"},
			{Sec: 902.0, Attacker: "npc_dota_hero_juggernaut", Target: "npc_dota_hero_juggernaut"},
			{Sec: 903.0, Attacker: "npc_dota_hero_juggernaut", Target: "npc_dota_hero_crystal_maiden"},
		}
		tl.Finalize()
		for _, hd := range reg.HeroDetectorsFor("juggernaut") {
			if m := hd.Detect(tl); len(m) != 0 {
				t.Fatalf("expected juggernaut_omnislash_wipe to ignore self-kill and ally-deny, got %+v", m)
			}
		}
	})

	t.Run("projectile_snipe rejects ally deny", func(t *testing.T) {
		tl := makeM4BTimeline("npc_dota_hero_invoker", enemies)
		tl.Kills = []KillRecord{
			{Sec: 500, Attacker: "npc_dota_hero_invoker", Target: "npc_dota_hero_crystal_maiden", Inflictor: "invoker_sun_strike", Distance: 2500},
		}
		tl.Finalize()
		for _, hd := range reg.HeroDetectorsFor("invoker") {
			if m := hd.Detect(tl); len(m) != 0 {
				t.Fatalf("expected projectile_snipe to reject ally deny, got %+v", m)
			}
		}
	})

	t.Run("first_blood and shutdown reject self-kill and ally-deny", func(t *testing.T) {
		tl := makeM4BTimeline("npc_dota_hero_axe", enemies)
		tl.FirstBlood = &FirstBloodRecord{Sec: 90, Attacker: "npc_dota_hero_axe", Target: "npc_dota_hero_crystal_maiden"}
		tl.EndKillstreaks = []StreakEvent{
			{Sec: 400, Attacker: "npc_dota_hero_axe", Target: "npc_dota_hero_axe", Streak: 8},
		}
		tl.Finalize()
		if got := (FirstBloodDetector{}).Detect(tl); len(got) != 0 {
			t.Fatalf("expected first_blood to reject ally deny, got %+v", got)
		}
		if got := (ShutdownDetector{}).Detect(tl); len(got) != 0 {
			t.Fatalf("expected shutdown to reject self-kill, got %+v", got)
		}
	})
}

func TestM4B_RealReplayExtractsUnitOwnersAndHeroHP(t *testing.T) {
	replayPath := filepath.Join("..", "..", "data", "replays", "9046220000.dem")
	if _, err := os.Stat(replayPath); err != nil {
		t.Skipf("real replay %s not available: %v", replayPath, err)
	}
	tl, err := ExtractTimeline(replayPath, Options{MatchID: 9046220000, Steam32ID: 112912748})
	if err != nil {
		t.Fatalf("ExtractTimeline(%s): %v", replayPath, err)
	}
	if len(tl.UnitOwners) == 0 {
		t.Fatalf("expected non-empty UnitOwners extracted from real replay 9046220000.dem")
	}
	if got := tl.UnitOwners["npc_dota_invoker_forged_spirit"]; got != "npc_dota_hero_invoker" {
		t.Fatalf("expected UnitOwners[npc_dota_invoker_forged_spirit]=npc_dota_hero_invoker, got %q (all=%v)", got, tl.UnitOwners)
	}
	if got := tl.UnitOwners["npc_dota_witch_doctor_death_ward"]; got != "npc_dota_hero_witch_doctor" {
		t.Fatalf("expected UnitOwners[npc_dota_witch_doctor_death_ward]=npc_dota_hero_witch_doctor, got %q (all=%v)", got, tl.UnitOwners)
	}
	for _, shared := range []string{"npc_dota_courier", "npc_dota_thinker", "npc_dota_ward_base"} {
		if _, leaked := tl.UnitOwners[shared]; leaked {
			t.Fatalf("shared generic unit %q must NOT be attributed in UnitOwners", shared)
		}
	}
	if len(tl.HeroHPSamples) < 10 {
		t.Fatalf("expected HeroHPSamples for 10 heroes, got %d", len(tl.HeroHPSamples))
	}
}

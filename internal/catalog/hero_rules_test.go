package catalog

import (
	"testing"
	"testing/fstest"
)

func TestEmbeddedHeroRulesAndSchemaValidation(t *testing.T) {
	c := Default()
	rules := c.HeroRules()
	if len(rules) < 24 {
		t.Fatalf("expected >= 24 validated hero rules, got %d", len(rules))
	}
	constructors := map[string]int{}
	for _, r := range rules {
		constructors[r.Constructor]++
		if got := c.HeroRulesForHero(r.HeroSlug); len(got) == 0 {
			t.Fatalf("HeroRulesForHero(%q) returned empty", r.HeroSlug)
		}
	}
	for _, want := range []string{"projectile_snipe", "aoe_impact", "chain_ability"} {
		if constructors[want] < 8 {
			t.Fatalf("expected >= 8 rules for constructor %q, got %d", want, constructors[want])
		}
	}
}

func TestHeroRulesRejectInvalidSchema(t *testing.T) {
	makeFS := func(heroRulesYAML string) fstest.MapFS {
		fsys := fstest.MapFS{}
		entries, err := embeddedDataFS.ReadDir("data")
		if err != nil {
			t.Fatalf("read embedded data: %v", err)
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			b, err := embeddedDataFS.ReadFile("data/" + e.Name())
			if err != nil {
				t.Fatalf("read %s: %v", e.Name(), err)
			}
			fsys[e.Name()] = &fstest.MapFile{Data: b}
		}
		fsys["hero_rules.yaml"] = &fstest.MapFile{Data: []byte(heroRulesYAML)}
		return fsys
	}

	cases := []struct {
		name string
		yaml string
	}{
		{
			name: "unknown constructor",
			yaml: "hero_rules:\n  - id: bad_ctor\n    hero_slug: invoker\n    variant_id: invoker_sunstrike_snipe\n    parent_scene: skillshot_kill\n    constructor: custom_dsl\n    status: ga\n    score_bonus: 5\n    params:\n      abilities: [invoker_sun_strike]\n      window_sec: 4\n",
		},
		{
			name: "unknown ability",
			yaml: "hero_rules:\n  - id: bad_ab\n    hero_slug: invoker\n    variant_id: invoker_sunstrike_snipe\n    parent_scene: skillshot_kill\n    constructor: projectile_snipe\n    status: ga\n    score_bonus: 5\n    params:\n      abilities: [invoker_nonexistent_spell]\n      window_sec: 4\n      min_distance: 1000\n",
		},
		{
			name: "mismatched hero_slug vs variant",
			yaml: "hero_rules:\n  - id: bad_hero\n    hero_slug: axe\n    variant_id: invoker_sunstrike_snipe\n    parent_scene: skillshot_kill\n    constructor: projectile_snipe\n    status: ga\n    score_bonus: 5\n    params:\n      abilities: [invoker_sun_strike]\n      window_sec: 4\n      min_distance: 1000\n",
		},
		{
			name: "aoe_impact min_targets < 2",
			yaml: "hero_rules:\n  - id: bad_aoe\n    hero_slug: enigma\n    variant_id: enigma_black_hole_wipe\n    parent_scene: big_ultimate\n    constructor: aoe_impact\n    status: ga\n    score_bonus: 5\n    params:\n      abilities: [enigma_black_hole]\n      window_sec: 5\n      min_targets: 1\n",
		},
		{
			name: "unknown yaml field rejected by KnownFields",
			yaml: "hero_rules:\n  - id: bad_field\n    hero_slug: invoker\n    variant_id: invoker_sunstrike_snipe\n    parent_scene: skillshot_kill\n    constructor: projectile_snipe\n    status: ga\n    score_bonus: 5\n    params:\n      abilities: [invoker_sun_strike]\n      window_sec: 4\n      min_distance: 1000\n      typo_param: true\n",
		},
		{
			name: "mismatched parent_scene vs variant",
			yaml: "hero_rules:\n  - id: bad_parent\n    hero_slug: invoker\n    variant_id: invoker_sunstrike_snipe\n    parent_scene: big_ultimate\n    constructor: projectile_snipe\n    status: ga\n    score_bonus: 5\n    params:\n      abilities: [invoker_sun_strike]\n      window_sec: 4\n      min_distance: 1000\n",
		},
		{
			name: "mismatched status vs variant",
			yaml: "hero_rules:\n  - id: bad_status\n    hero_slug: invoker\n    variant_id: invoker_sunstrike_snipe\n    parent_scene: skillshot_kill\n    constructor: projectile_snipe\n    status: beta\n    score_bonus: 5\n    params:\n      abilities: [invoker_sun_strike]\n      window_sec: 4\n      min_distance: 1000\n",
		},
		{
			name: "duplicate variant_id across rules",
			yaml: "hero_rules:\n  - id: dup_v1\n    hero_slug: invoker\n    variant_id: invoker_sunstrike_snipe\n    parent_scene: skillshot_kill\n    constructor: projectile_snipe\n    status: ga\n    score_bonus: 5\n    params:\n      abilities: [invoker_sun_strike]\n      window_sec: 4\n      min_distance: 1000\n  - id: dup_v2\n    hero_slug: invoker\n    variant_id: invoker_sunstrike_snipe\n    parent_scene: skillshot_kill\n    constructor: projectile_snipe\n    status: ga\n    score_bonus: 5\n    params:\n      abilities: [invoker_sun_strike]\n      window_sec: 4\n      min_distance: 1000\n",
		},
		{
			name: "cross-constructor disallowed param",
			yaml: "hero_rules:\n  - id: bad_cross_param\n    hero_slug: invoker\n    variant_id: invoker_sunstrike_snipe\n    parent_scene: skillshot_kill\n    constructor: projectile_snipe\n    status: ga\n    score_bonus: 5\n    params:\n      abilities: [invoker_sun_strike]\n      window_sec: 4\n      min_distance: 1000\n      min_targets: 3\n",
		},
		{
			name: "duplicate ability in params.abilities",
			yaml: "hero_rules:\n  - id: bad_dup_ab\n    hero_slug: invoker\n    variant_id: invoker_sunstrike_snipe\n    parent_scene: skillshot_kill\n    constructor: projectile_snipe\n    status: ga\n    score_bonus: 5\n    params:\n      abilities: [invoker_sun_strike, invoker_sun_strike]\n      window_sec: 4\n      min_distance: 1000\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := LoadFromFS(makeFS(tc.yaml)); err == nil {
				t.Fatalf("expected LoadFromFS to reject invalid hero_rules.yaml (%s)", tc.name)
			}
		})
	}
}

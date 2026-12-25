package catalog

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
)

func TestDefaultCatalogLoadsAndValidates(t *testing.T) {
	c := Default()
	if len(c.ContentHash()) != 64 {
		t.Fatalf("expected 64-char sha256 content hash, got %q", c.ContentHash())
	}
	if len(c.ShortHash()) != 12 {
		t.Fatalf("expected 12-char short hash, got %q", c.ShortHash())
	}
	if got := len(c.Heroes()); got != 128 {
		t.Fatalf("expected 128 heroes, got %d", got)
	}
	// 19 GA scenes + custom + 7 planned P0 scenes = 27
	if got := len(c.AllScenes()); got != 27 {
		t.Fatalf("expected 27 scenes (19 GA + custom + 7 planned), got %d", got)
	}
	if got := len(c.AllAbilities()); got < 250 {
		t.Fatalf("expected >= 250 abilities, got %d", got)
	}
	if got := len(c.AllVariants()); got < 5 {
		t.Fatalf("expected seeded planned variants, got %d", got)
	}
}

func TestHeroLookupsAndAliases(t *testing.T) {
	c := Default()

	if cn := c.HeroCN("npc_dota_hero_nevermore"); cn != "影魔" {
		t.Fatalf("HeroCN(nevermore) = %q, want 影魔", cn)
	}
	if cn := c.HeroCN("shadow_fiend"); cn != "影魔" {
		t.Fatalf("HeroCN(alias shadow_fiend) = %q, want 影魔", cn)
	}
	if cn := c.HeroCN("npc_dota_hero_zeus"); cn != "宙斯" {
		t.Fatalf("HeroCN(alias zeus) = %q, want 宙斯", cn)
	}
	if slug := c.NormalizeHeroSlug("Clockwerk"); slug != "rattletrap" {
		t.Fatalf("NormalizeHeroSlug(Clockwerk) = %q, want rattletrap", slug)
	}
	if cn := c.HeroCN("npc_dota_hero_future_hero"); cn != "Future Hero" {
		t.Fatalf("unknown hero fallback = %q, want Future Hero", cn)
	}
	if cn := c.HeroIDToCN(155); cn != "朗戈" {
		t.Fatalf("HeroIDToCN(155) = %q, want 朗戈", cn)
	}
	if slug := c.HeroIDToSlug(11); slug != "nevermore" {
		t.Fatalf("HeroIDToSlug(11) = %q, want nevermore", slug)
	}
	if slug := c.HeroSlugByCN("天涯墨客"); slug != "grimstroke" {
		t.Fatalf("HeroSlugByCN(天涯墨客) = %q, want grimstroke", slug)
	}
}

func TestAbilityTraitsAndD3Corrections(t *testing.T) {
	c := Default()

	// Verified D3 corrections:
	if _, ok := c.Ability("clockwerk_hookshot"); ok {
		t.Fatalf("dead alias clockwerk_hookshot must not exist in catalog")
	}
	if !c.IsMobilityAbility("rattletrap_hookshot") || !c.IsSkillshot("rattletrap_hookshot") {
		t.Fatalf("rattletrap_hookshot must have mobility + skillshot traits")
	}
	if !c.IsKnownUltimate("slardar_amplify_damage") {
		t.Fatalf("slardar_amplify_damage must retain ultimate trait")
	}
	if c.IsMobilityAbility("pudge_meat_hook") || !c.IsRepositionAbility("pudge_meat_hook") {
		t.Fatalf("pudge_meat_hook must be reposition (not mobility)")
	}
	if c.IsMobilityAbility("kunkka_x_marks_the_spot") || !c.IsRepositionAbility("kunkka_x_marks_the_spot") {
		t.Fatalf("kunkka_x_marks_the_spot must be reposition (not mobility)")
	}

	// AbilityCN modifier stripping & fallback:
	if cn := c.AbilityCN("modifier_dazzle_shallow_grave_buff"); cn != "薄葬" {
		t.Fatalf("AbilityCN(modifier_dazzle_shallow_grave_buff) = %q, want 薄葬", cn)
	}
	if cn := c.AbilityCN("modifier_item_glimmer_cape_fade"); cn != "微光披风" {
		t.Fatalf("AbilityCN(modifier_item_glimmer_cape_fade) = %q, want 微光披风", cn)
	}
	if cn := c.AbilityCN("item_future_relic"); cn != "Future Relic" {
		t.Fatalf("unknown ability fallback = %q, want Future Relic", cn)
	}
	if !c.IsSaveAbilityOrModifier("modifier_dazzle_shallow_grave") {
		t.Fatalf("expected shallow grave modifier to be recognized as save")
	}
	if !c.IsChanneledUltimate("enigma_black_hole") {
		t.Fatalf("expected black hole to be channeled ultimate")
	}
	if !c.IsTeleportAbility("item_tpscroll") {
		t.Fatalf("expected item_tpscroll to be teleport")
	}
	if !c.IsBigTeamfightModifier("modifier_magnataur_reverse_polarity", "") {
		t.Fatalf("expected RP modifier to be big teamfight")
	}
	if !c.IsHighImpactCounterplay("lina_laguna_blade") {
		t.Fatalf("expected laguna_blade to be high impact counterplay")
	}
}

func TestScenesGameModesAndExport(t *testing.T) {
	c := Default()

	// All 7 P0 scenes exist and are promoted to GA in M4-B.
	for _, sc := range []string{
		"first_blood", "shutdown", "blink_initiation", "great_escape",
		"reincarnation_turn", "spell_counter", "smoke_gank",
	} {
		meta, ok := c.Scene(sc)
		if !ok {
			t.Fatalf("missing P0 scene %q", sc)
		}
		if meta.Status != "ga" {
			t.Fatalf("expected P0 scene %q to have status=ga, got %q", sc, meta.Status)
		}
	}

	if cn := c.SceneLabelCN("BUYBACK TURNAROUND"); cn != "买活反杀" {
		t.Fatalf("SceneLabelCN(BUYBACK TURNAROUND) = %q", cn)
	}
	if cn := c.SceneLabelCN("HIGHLIGHT"); cn != "天秀高光" {
		t.Fatalf("SceneLabelCN(HIGHLIGHT) = %q", cn)
	}
	if !c.IsHighImpactScene("rampage") || !c.IsHighImpactScene("BURST DELETE") || c.IsHighImpactScene("solo_kill") {
		t.Fatalf("unexpected IsHighImpactScene results")
	}
	if !c.IsSupportedRecentMatch(22, 7) || !c.IsSupportedRecentMatch(23, 0) || c.IsSupportedRecentMatch(18, 0) {
		t.Fatalf("unexpected IsSupportedRecentMatch results")
	}

	// Export JSON round-trip & determinism
	j1, err := c.MarshalExportJSON()
	if err != nil {
		t.Fatalf("MarshalExportJSON: %v", err)
	}
	j2, err := c.MarshalExportJSON()
	if err != nil {
		t.Fatalf("MarshalExportJSON(2): %v", err)
	}
	if string(j1) != string(j2) {
		t.Fatalf("MarshalExportJSON is not deterministic")
	}
	var payload ExportPayload
	if err := json.Unmarshal(j1, &payload); err != nil {
		t.Fatalf("Unmarshal exported JSON: %v", err)
	}
	if payload.CatalogHash != c.ContentHash() || len(payload.Heroes) != 128 || len(payload.Scenes) != 27 {
		t.Fatalf("unexpected exported payload summary: hash=%s heroes=%d scenes=%d",
			payload.CatalogHash, len(payload.Heroes), len(payload.Scenes))
	}

	// TS generation contains union types ONLY (no runtime data arrays/maps)
	ts := c.GenerateTypeScript()
	for _, mustContain := range []string{
		"export type HeroSlug =",
		"export type SceneType =",
		"export type VariantID =",
		"export type ClipTag =",
		"export type KeyEventType =",
		"export interface CatalogPayload {",
		"'blink_initiation'",
		"'nevermore'",
	} {
		if !strings.Contains(ts, mustContain) {
			t.Errorf("generated TS missing %q", mustContain)
		}
	}
	if strings.Contains(ts, "export const ") || strings.Contains(ts, "影魔") {
		t.Fatalf("generated TS must not contain static data constants or CN hero names (D-04)")
	}
}

func TestValidationRejectsInvalidCatalogs(t *testing.T) {
	baseFS := func() fstest.MapFS {
		return fstest.MapFS{
			"heroes.yaml": &fstest.MapFile{Data: []byte(`
heroes:
  - id: 1
    slug: axe
    npc: npc_dota_hero_axe
    cn: "斧王"
`)},
			"abilities.yaml": &fstest.MapFile{Data: []byte(`
abilities:
  - name: axe_culling_blade
    cn: "淘汰之刃"
    traits: [ultimate]
`)},
			"scenes.yaml": &fstest.MapFile{Data: []byte(`
scenes:
  - type: solo_kill
    label: "HERO KILL"
    label_cn: "精准单杀"
    category: fallback
    family: combat
    status: ga
    base_score: 35
    priority: 1
    pre_expand_sec: 8
    post_expand_sec: 4
    max_duration_sec: 20
    high_impact: false
    color: "#38bdf8"
`)},
			"variants.yaml":        &fstest.MapFile{Data: []byte("variants: []\n")},
			"tags.yaml":            &fstest.MapFile{Data: []byte("tags: []\n")},
			"key_event_types.yaml": &fstest.MapFile{Data: []byte("key_event_types: []\n")},
			"game_modes.yaml":      &fstest.MapFile{Data: []byte("game_modes: []\nlobby_types: []\n")},
		}
	}

	if _, err := LoadFromFS(baseFS()); err != nil {
		t.Fatalf("minimal valid catalog failed: %v", err)
	}

	// Unknown YAML field rejected (KnownFields)
	f1 := baseFS()
	f1["heroes.yaml"].Data = []byte("heroes:\n  - id: 1\n    slug: axe\n    npc: npc_dota_hero_axe\n    cn: 斧王\n    bogus: 123\n")
	if _, err := LoadFromFS(f1); err == nil {
		t.Fatalf("expected error on unknown YAML field")
	}

	// Unknown ability trait rejected
	f2 := baseFS()
	f2["abilities.yaml"].Data = []byte("abilities:\n  - name: axe_culling_blade\n    traits: [nonexistent_trait]\n")
	if _, err := LoadFromFS(f2); err == nil {
		t.Fatalf("expected error on unknown ability trait")
	}

	// Variant referencing unknown hero rejected
	f3 := baseFS()
	f3["variants.yaml"].Data = []byte("variants:\n  - id: bad_v\n    hero_slug: nobody\n    parent_scene: solo_kill\n    label: X\n    label_cn: X\n    badge_color: '#ffffff'\n    status: planned\n")
	if _, err := LoadFromFS(f3); err == nil {
		t.Fatalf("expected error on variant with unknown hero_slug")
	}

	// Alias colliding with canonical slug rejected
	f4 := baseFS()
	f4["heroes.yaml"].Data = []byte("heroes:\n  - id: 1\n    slug: axe\n    npc: npc_dota_hero_axe\n    cn: 斧王\n    aliases: [axe]\n")
	if _, err := LoadFromFS(f4); err == nil {
		t.Fatalf("expected error on alias colliding with canonical slug")
	}

	// Duplicate hero CN rejected
	f5 := baseFS()
	f5["heroes.yaml"].Data = []byte("heroes:\n  - id: 1\n    slug: axe\n    npc: npc_dota_hero_axe\n    cn: 斧王\n  - id: 2\n    slug: lion\n    npc: npc_dota_hero_lion\n    cn: 斧王\n")
	if _, err := LoadFromFS(f5); err == nil {
		t.Fatalf("expected error on duplicate hero cn")
	}

	// Duplicate normalized scene label rejected
	f6 := baseFS()
	f6["scenes.yaml"].Data = []byte(`
scenes:
  - type: solo_kill
    label: "HERO KILL"
    label_cn: "精准单杀"
    category: fallback
    family: combat
    status: ga
    base_score: 35
    priority: 1
    pre_expand_sec: 8
    post_expand_sec: 4
    max_duration_sec: 20
    high_impact: false
    color: "#38bdf8"
  - type: other_kill
    label: "hero_kill"
    label_cn: "其他单杀"
    category: primary
    family: combat
    status: ga
    base_score: 40
    priority: 2
    pre_expand_sec: 8
    post_expand_sec: 4
    max_duration_sec: 20
    high_impact: false
    color: "#38bdf8"
`)
	if _, err := LoadFromFS(f6); err == nil {
		t.Fatalf("expected error on duplicate normalized scene label")
	}

	// label_aliases colliding with canonical scene label/type rejected
	f7 := baseFS()
	f7["scenes.yaml"].Data = []byte(`
label_aliases:
  HERO KILL: "重复别名"
scenes:
  - type: solo_kill
    label: "HERO KILL"
    label_cn: "精准单杀"
    category: fallback
    family: combat
    status: ga
    base_score: 35
    priority: 1
    pre_expand_sec: 8
    post_expand_sec: 4
    max_duration_sec: 20
    high_impact: false
    color: "#38bdf8"
`)
	if _, err := LoadFromFS(f7); err == nil {
		t.Fatalf("expected error on label_aliases colliding with canonical scene")
	}

	// Duplicate normalized label_aliases keys rejected
	f8 := baseFS()
	f8["scenes.yaml"].Data = []byte(`
label_aliases:
  Highlight: "天秀"
  HIGH_LIGHT: "高光"
  HIGHLIGHT: "重复天秀"
scenes:
  - type: solo_kill
    label: "HERO KILL"
    label_cn: "精准单杀"
    category: fallback
    family: combat
    status: ga
    base_score: 35
    priority: 1
    pre_expand_sec: 8
    post_expand_sec: 4
    max_duration_sec: 20
    high_impact: false
    color: "#38bdf8"
`)
	if _, err := LoadFromFS(f8); err == nil {
		t.Fatalf("expected error on duplicate normalized label_aliases")
	}
}

// TestAnalyzerEmittedTagsAndKeyEventsInCatalog scans production internal/analyzer/*.go
// and asserts every emitted Tag and KeyEvent.Type literal is registered in catalog.Default().
func TestAnalyzerEmittedTagsAndKeyEventsInCatalog(t *testing.T) {
	c := Default()
	analyzerDir := filepath.Join("..", "analyzer")
	entries, err := os.ReadDir(analyzerDir)
	if err != nil {
		t.Fatalf("read internal/analyzer: %v", err)
	}

	reTags := regexp.MustCompile(`(?:Tags:\s*\[\]string|tags\s*[:=]\s*(?:append\([^,]+,\s*)?\[\]string|append\((?:m\.)?[Tt]ags,\s*|RequireTags:\s*\[\]string)([^}\n]+)`)
	reKeyEvent := regexp.MustCompile(`KeyEvent\s*\{[^}]*Type:\s*"([a-z0-9_]+)"`)
	reQuoted := regexp.MustCompile(`"([a-z0-9_]+)"`)

	checkedTags := 0
	checkedEvents := 0
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(analyzerDir, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		txt := string(raw)

		for _, m := range reTags.FindAllStringSubmatch(txt, -1) {
			for _, q := range reQuoted.FindAllStringSubmatch(m[1], -1) {
				tag := q[1]
				checkedTags++
				if _, ok := c.Tag(tag); !ok {
					t.Errorf("analyzer %s emits tag %q not registered in tags.yaml", name, tag)
				}
			}
		}
		for _, m := range reKeyEvent.FindAllStringSubmatch(txt, -1) {
			evType := m[1]
			checkedEvents++
			if _, ok := c.KeyEventType(evType); !ok {
				t.Errorf("analyzer %s emits key_event type %q not registered in key_event_types.yaml", name, evType)
			}
		}
	}
	if checkedTags == 0 || checkedEvents == 0 {
		t.Fatalf("expected non-zero scanned tags (%d) and key_events (%d)", checkedTags, checkedEvents)
	}

	// Also verify EVERY tag, scene type, and key_event type emitted in M0 golden highlight outputs.
	goldenDir := filepath.Join("..", "..", "testdata", "golden", "analyzer_highlights")
	goldenEntries, err := os.ReadDir(goldenDir)
	if err != nil {
		t.Fatalf("read golden analyzer_highlights dir: %v", err)
	}
	goldenClipsChecked := 0
	for _, e := range goldenEntries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(goldenDir, e.Name()))
		if err != nil {
			t.Fatalf("read golden %s: %v", e.Name(), err)
		}
		var doc struct {
			Clips []struct {
				Type      string   `json:"type"`
				Tags      []string `json:"tags"`
				KeyEvents []struct {
					Type string `json:"type"`
				} `json:"key_events"`
			} `json:"clips"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("unmarshal golden %s: %v", e.Name(), err)
		}
		for _, cl := range doc.Clips {
			goldenClipsChecked++
			if _, ok := c.Scene(cl.Type); !ok {
				t.Errorf("golden %s has unregistered scene type %q", e.Name(), cl.Type)
			}
			for _, tg := range cl.Tags {
				if _, ok := c.Tag(tg); !ok {
					t.Errorf("golden %s emits tag %q not registered in tags.yaml", e.Name(), tg)
				}
			}
			for _, ke := range cl.KeyEvents {
				if _, ok := c.KeyEventType(ke.Type); !ok {
					t.Errorf("golden %s emits key_event type %q not registered in key_event_types.yaml", e.Name(), ke.Type)
				}
			}
		}
	}
	if goldenClipsChecked == 0 {
		t.Fatalf("expected golden clips to be checked")
	}
}

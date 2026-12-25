package analyzer

import (
	"testing"

	"github.com/j9kkk/dotamoment/internal/catalog"
)

func TestHeroCNNameKnownAndRecent(t *testing.T) {
	cases := map[string]string{
		"npc_dota_hero_antimage":           "敌法师",
		"npc_dota_hero_nevermore":          "影魔",
		"npc_dota_hero_zuus":               "宙斯",
		"npc_dota_hero_skeleton_king":      "冥魂大帝",
		"npc_dota_hero_rattletrap":         "发条技师",
		"npc_dota_hero_obsidian_destroyer": "殁境神蚀者",
		"npc_dota_hero_wisp":               "艾欧",
		"npc_dota_hero_magnataur":          "马格纳斯",
		"npc_dota_hero_shredder":           "伐木机",
		"npc_dota_hero_abyssal_underlord":  "孽主",
		"npc_dota_hero_monkey_king":        "齐天大圣",
		"npc_dota_hero_dawnbreaker":        "破晓辰星",
		"npc_dota_hero_marci":              "玛西",
		"npc_dota_hero_primal_beast":       "獸",
		"npc_dota_hero_muerta":             "琼英碧灵",
		"npc_dota_hero_ringmaster":         "百戏大王",
		"npc_dota_hero_kez":                "凯",
		"npc_dota_hero_bex":                "贝格和波格",
		"npc_dota_hero_largo":              "朗戈",
		"  NPC_DOTA_HERO_ANTIMAGE  ":       "敌法师",
	}
	for npc, want := range cases {
		if got := HeroCNName(npc); got != want {
			t.Fatalf("HeroCNName(%q) = %q，期望 %q", npc, got, want)
		}
	}
}

func TestHeroCNNameFallback(t *testing.T) {
	cases := map[string]string{
		"":                             "",
		"   ":                          "",
		"npc_dota_hero_future_knight":  "Future Knight",
		"npc_dota_hero_mystery":        "Mystery",
		"NPC_DOTA_HERO_VOID_WALKER_EX": "Void Walker Ex",
		"custom_hero":                  "Custom Hero",
	}
	for npc, want := range cases {
		if got := HeroCNName(npc); got != want {
			t.Fatalf("HeroCNName(%q) = %q，期望 %q", npc, got, want)
		}
	}
}

func TestHeroIDToCN(t *testing.T) {
	cases := map[int]string{
		1:    "敌法师",
		11:   "影魔",
		74:   "祈求者",
		114:  "齐天大圣",
		131:  "百戏大王",
		135:  "破晓辰星",
		136:  "玛西",
		137:  "獸",
		138:  "琼英碧灵",
		145:  "凯",
		150:  "贝格和波格",
		155:  "朗戈",
		0:    "",
		-1:   "",
		24:   "",
		9999: "",
	}
	for id, want := range cases {
		if got := HeroIDToCN(id); got != want {
			t.Fatalf("HeroIDToCN(%d) = %q，期望 %q", id, got, want)
		}
	}
}

func TestAllHeroesTableIntegrity(t *testing.T) {
	all := catalog.Default().Heroes()
	if len(all) < 126 {
		t.Fatalf("英雄映射数量过少: %d", len(all))
	}
	seenID := make(map[int]bool, len(all))
	seenNPC := make(map[string]bool, len(all))
	for _, h := range all {
		if h.ID <= 0 {
			t.Fatalf("非法 hero_id: %+v", h)
		}
		if seenID[h.ID] {
			t.Fatalf("重复 hero_id: %d", h.ID)
		}
		seenID[h.ID] = true

		npc := "npc_dota_hero_" + h.Slug
		if h.Slug == "" || seenNPC[npc] {
			t.Fatalf("非法或重复 npc 名: %+v", h)
		}
		seenNPC[npc] = true

		if h.CN == "" {
			t.Fatalf("中文名为空: %+v", h)
		}
		if got := HeroCNName(npc); got != h.CN {
			t.Fatalf("HeroCNName(%q) = %q，期望 %q", npc, got, h.CN)
		}
		if got := HeroIDToCN(h.ID); got != h.CN {
			t.Fatalf("HeroIDToCN(%d) = %q，期望 %q", h.ID, got, h.CN)
		}
	}
}

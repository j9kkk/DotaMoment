package analyzer

import "testing"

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
	if len(allHeroes) < 126 {
		t.Fatalf("英雄映射数量过少: %d", len(allHeroes))
	}
	seenID := make(map[int]bool, len(allHeroes))
	seenNPC := make(map[string]bool, len(allHeroes))
	for _, h := range allHeroes {
		if h.id <= 0 {
			t.Fatalf("非法 hero_id: %+v", h)
		}
		if seenID[h.id] {
			t.Fatalf("重复 hero_id: %d", h.id)
		}
		seenID[h.id] = true

		if h.npc == "" || seenNPC[h.npc] {
			t.Fatalf("非法或重复 npc 名: %+v", h)
		}
		seenNPC[h.npc] = true

		if h.cn == "" {
			t.Fatalf("中文名为空: %+v", h)
		}
		if got := HeroCNName(h.npc); got != h.cn {
			t.Fatalf("HeroCNName(%q) = %q，期望 %q", h.npc, got, h.cn)
		}
		if got := HeroIDToCN(h.id); got != h.cn {
			t.Fatalf("HeroIDToCN(%d) = %q，期望 %q", h.id, got, h.cn)
		}
	}
}

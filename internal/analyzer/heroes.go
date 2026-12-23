package analyzer

import (
	"strings"
	"unicode"
)

type heroEntry struct {
	id  int
	npc string
	cn  string
}

// allHeroes 收录 Dota 2 全量英雄的 Valve/OpenDota hero_id、内部 npc 名与官方简体中文译名。
var allHeroes = []heroEntry{
	{1, "npc_dota_hero_antimage", "敌法师"},
	{2, "npc_dota_hero_axe", "斧王"},
	{3, "npc_dota_hero_bane", "祸乱之源"},
	{4, "npc_dota_hero_bloodseeker", "血魔"},
	{5, "npc_dota_hero_crystal_maiden", "水晶室女"},
	{6, "npc_dota_hero_drow_ranger", "卓尔游侠"},
	{7, "npc_dota_hero_earthshaker", "撼地者"},
	{8, "npc_dota_hero_juggernaut", "主宰"},
	{9, "npc_dota_hero_mirana", "米拉娜"},
	{10, "npc_dota_hero_morphling", "变体精灵"},
	{11, "npc_dota_hero_nevermore", "影魔"},
	{12, "npc_dota_hero_phantom_lancer", "幻影长矛手"},
	{13, "npc_dota_hero_puck", "帕克"},
	{14, "npc_dota_hero_pudge", "帕吉"},
	{15, "npc_dota_hero_razor", "剃刀"},
	{16, "npc_dota_hero_sand_king", "沙王"},
	{17, "npc_dota_hero_storm_spirit", "风暴之灵"},
	{18, "npc_dota_hero_sven", "斯温"},
	{19, "npc_dota_hero_tiny", "小小"},
	{20, "npc_dota_hero_vengefulspirit", "复仇之魂"},
	{21, "npc_dota_hero_windrunner", "风行者"},
	{22, "npc_dota_hero_zuus", "宙斯"},
	{23, "npc_dota_hero_kunkka", "昆卡"},
	{25, "npc_dota_hero_lina", "莉娜"},
	{26, "npc_dota_hero_lion", "莱恩"},
	{27, "npc_dota_hero_shadow_shaman", "暗影萨满"},
	{28, "npc_dota_hero_slardar", "斯拉达"},
	{29, "npc_dota_hero_tidehunter", "潮汐猎人"},
	{30, "npc_dota_hero_witch_doctor", "巫医"},
	{31, "npc_dota_hero_lich", "巫妖"},
	{32, "npc_dota_hero_riki", "力丸"},
	{33, "npc_dota_hero_enigma", "谜团"},
	{34, "npc_dota_hero_tinker", "修补匠"},
	{35, "npc_dota_hero_sniper", "狙击手"},
	{36, "npc_dota_hero_necrolyte", "瘟疫法师"},
	{37, "npc_dota_hero_warlock", "术士"},
	{38, "npc_dota_hero_beastmaster", "兽王"},
	{39, "npc_dota_hero_queenofpain", "痛苦女王"},
	{40, "npc_dota_hero_venomancer", "剧毒术士"},
	{41, "npc_dota_hero_faceless_void", "虚空假面"},
	{42, "npc_dota_hero_skeleton_king", "冥魂大帝"},
	{43, "npc_dota_hero_death_prophet", "死亡先知"},
	{44, "npc_dota_hero_phantom_assassin", "幻影刺客"},
	{45, "npc_dota_hero_pugna", "帕格纳"},
	{46, "npc_dota_hero_templar_assassin", "圣堂刺客"},
	{47, "npc_dota_hero_viper", "冥界亚龙"},
	{48, "npc_dota_hero_luna", "露娜"},
	{49, "npc_dota_hero_dragon_knight", "龙骑士"},
	{50, "npc_dota_hero_dazzle", "戴泽"},
	{51, "npc_dota_hero_rattletrap", "发条技师"},
	{52, "npc_dota_hero_leshrac", "拉席克"},
	{53, "npc_dota_hero_furion", "先知"},
	{54, "npc_dota_hero_life_stealer", "噬魂鬼"},
	{55, "npc_dota_hero_dark_seer", "黑暗贤者"},
	{56, "npc_dota_hero_clinkz", "克林克兹"},
	{57, "npc_dota_hero_omniknight", "全能骑士"},
	{58, "npc_dota_hero_enchantress", "魅惑魔女"},
	{59, "npc_dota_hero_huskar", "哈斯卡"},
	{60, "npc_dota_hero_night_stalker", "暗夜魔王"},
	{61, "npc_dota_hero_broodmother", "育母蜘蛛"},
	{62, "npc_dota_hero_bounty_hunter", "赏金猎人"},
	{63, "npc_dota_hero_weaver", "编织者"},
	{64, "npc_dota_hero_jakiro", "杰奇洛"},
	{65, "npc_dota_hero_batrider", "蝙蝠骑士"},
	{66, "npc_dota_hero_chen", "陈"},
	{67, "npc_dota_hero_spectre", "幽鬼"},
	{68, "npc_dota_hero_ancient_apparition", "远古冰魄"},
	{69, "npc_dota_hero_doom_bringer", "末日使者"},
	{70, "npc_dota_hero_ursa", "熊战士"},
	{71, "npc_dota_hero_spirit_breaker", "裂魂人"},
	{72, "npc_dota_hero_gyrocopter", "矮人直升机"},
	{73, "npc_dota_hero_alchemist", "炼金术士"},
	{74, "npc_dota_hero_invoker", "祈求者"},
	{75, "npc_dota_hero_silencer", "沉默术士"},
	{76, "npc_dota_hero_obsidian_destroyer", "殁境神蚀者"},
	{77, "npc_dota_hero_lycan", "狼人"},
	{78, "npc_dota_hero_brewmaster", "酒仙"},
	{79, "npc_dota_hero_shadow_demon", "暗影恶魔"},
	{80, "npc_dota_hero_lone_druid", "德鲁伊"},
	{81, "npc_dota_hero_chaos_knight", "混沌骑士"},
	{82, "npc_dota_hero_meepo", "米波"},
	{83, "npc_dota_hero_treant", "树精卫士"},
	{84, "npc_dota_hero_ogre_magi", "食人魔魔法师"},
	{85, "npc_dota_hero_undying", "不朽尸王"},
	{86, "npc_dota_hero_rubick", "拉比克"},
	{87, "npc_dota_hero_disruptor", "干扰者"},
	{88, "npc_dota_hero_nyx_assassin", "司夜刺客"},
	{89, "npc_dota_hero_naga_siren", "娜迦海妖"},
	{90, "npc_dota_hero_keeper_of_the_light", "光之守卫"},
	{91, "npc_dota_hero_wisp", "艾欧"},
	{92, "npc_dota_hero_visage", "维萨吉"},
	{93, "npc_dota_hero_slark", "斯拉克"},
	{94, "npc_dota_hero_medusa", "美杜莎"},
	{95, "npc_dota_hero_troll_warlord", "巨魔战将"},
	{96, "npc_dota_hero_centaur", "半人马战行者"},
	{97, "npc_dota_hero_magnataur", "马格纳斯"},
	{98, "npc_dota_hero_shredder", "伐木机"},
	{99, "npc_dota_hero_bristleback", "钢背兽"},
	{100, "npc_dota_hero_tusk", "巨牙海民"},
	{101, "npc_dota_hero_skywrath_mage", "天怒法师"},
	{102, "npc_dota_hero_abaddon", "亚巴顿"},
	{103, "npc_dota_hero_elder_titan", "上古巨神"},
	{104, "npc_dota_hero_legion_commander", "军团指挥官"},
	{105, "npc_dota_hero_techies", "工程师"},
	{106, "npc_dota_hero_ember_spirit", "灰烬之灵"},
	{107, "npc_dota_hero_earth_spirit", "大地之灵"},
	{108, "npc_dota_hero_abyssal_underlord", "孽主"},
	{109, "npc_dota_hero_terrorblade", "恐怖利刃"},
	{110, "npc_dota_hero_phoenix", "凤凰"},
	{111, "npc_dota_hero_oracle", "神谕者"},
	{112, "npc_dota_hero_winter_wyvern", "寒冬飞龙"},
	{113, "npc_dota_hero_arc_warden", "天穹守望者"},
	{114, "npc_dota_hero_monkey_king", "齐天大圣"},
	{119, "npc_dota_hero_dark_willow", "邪影芳灵"},
	{120, "npc_dota_hero_pangolier", "石鳞剑士"},
	{121, "npc_dota_hero_grimstroke", "天涯墨客"},
	{123, "npc_dota_hero_hoodwink", "森海飞霞"},
	{126, "npc_dota_hero_void_spirit", "虚无之灵"},
	{128, "npc_dota_hero_snapfire", "电炎绝手"},
	{129, "npc_dota_hero_mars", "玛尔斯"},
	{131, "npc_dota_hero_ringmaster", "百戏大王"},
	{135, "npc_dota_hero_dawnbreaker", "破晓辰星"},
	{136, "npc_dota_hero_marci", "玛西"},
	{137, "npc_dota_hero_primal_beast", "獸"},
	{138, "npc_dota_hero_muerta", "琼英碧灵"},
	{145, "npc_dota_hero_kez", "凯"},
	{150, "npc_dota_hero_bex", "贝格和波格"},
	{155, "npc_dota_hero_largo", "朗戈"},
}

var (
	heroCNByNPC  map[string]string
	heroCNByID   map[int]string
	heroSlugByID map[int]string
)

func init() {
	heroCNByNPC = make(map[string]string, len(allHeroes))
	heroCNByID = make(map[int]string, len(allHeroes))
	heroSlugByID = make(map[int]string, len(allHeroes))
	for _, h := range allHeroes {
		heroCNByNPC[h.npc] = h.cn
		heroCNByID[h.id] = h.cn
		heroSlugByID[h.id] = strings.TrimPrefix(h.npc, "npc_dota_hero_")
	}
}

// HeroCNName 将 Dota 2 内部英雄名（如 npc_dota_hero_antimage）转为简体中文名（如 敌法师）。
// 未知英雄回退为去掉 npc_dota_hero_ 前缀并按词首字母大写（Title Case）的英文名；空串返回空串。
func HeroCNName(npcName string) string {
	trimmed := strings.TrimSpace(npcName)
	if trimmed == "" {
		return ""
	}
	key := strings.ToLower(trimmed)
	if cn, ok := heroCNByNPC[key]; ok {
		return cn
	}
	raw := strings.TrimPrefix(key, "npc_dota_hero_")
	parts := strings.Split(raw, "_")
	words := make([]string, 0, len(parts))
	for _, part := range parts {
		if part == "" {
			continue
		}
		runes := []rune(part)
		runes[0] = unicode.ToUpper(runes[0])
		words = append(words, string(runes))
	}
	return strings.Join(words, " ")
}

// HeroIDToCN 将标准 Valve/OpenDota hero_id 映射为简体中文英雄名，未知时返回空串。
func HeroIDToCN(heroID int) string {
	return heroCNByID[heroID]
}

// HeroIDToSlug 将 hero_id 映射为肖像素材文件名 slug（如 11 -> nevermore），未知时返回空串。
func HeroIDToSlug(heroID int) string {
	return heroSlugByID[heroID]
}

// HeroNPCToSlug 将 npc_dota_hero_xxx 转为 slug（如 nevermore）。
func HeroNPCToSlug(npcName string) string {
	key := strings.ToLower(strings.TrimSpace(npcName))
	if key == "" {
		return ""
	}
	return strings.TrimPrefix(key, "npc_dota_hero_")
}

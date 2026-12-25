package analyzer

import "github.com/j9kkk/dotamoment/internal/catalog"

// HeroCNName 将 Dota 2 内部英雄名、slug 或别名转为简体中文名（唯一来源：internal/catalog）。
func HeroCNName(npcName string) string {
	return catalog.Default().HeroCN(npcName)
}

// HeroIDToCN 将标准 Valve/OpenDota hero_id 映射为简体中文英雄名，未知时返回空串。
func HeroIDToCN(heroID int) string {
	return catalog.Default().HeroIDToCN(heroID)
}

// HeroNPCToSlug 将内部英雄名转为规范 slug（例如去前缀并归一化别名）。
func HeroNPCToSlug(npcName string) string {
	return catalog.Default().NormalizeHeroSlug(npcName)
}

// HeroNPCID 将内部英雄名解析为 Valve/OpenDota hero_id，未知时返回 0。
func HeroNPCID(npcName string) int {
	if h, ok := catalog.Default().HeroByNPC(npcName); ok {
		return h.ID
	}
	return 0
}

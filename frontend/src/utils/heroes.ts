// 运行时 Dota 2 英雄语义与肖像解析（单一数据源：GET /api/catalog，严禁硬编码静态表）
import { heroCnFromCatalog, resolveHeroSlugFromCatalog } from '../services/catalog';

export function heroCnByName(name?: string): string {
  return heroCnFromCatalog(name);
}

export function resolveHeroSlug(params: {
  heroId?: number;
  heroName?: string;
  heroCn?: string;
  heroSlug?: string;
}): string {
  return resolveHeroSlugFromCatalog(params);
}

export function heroPortraitURL(params: {
  heroId?: number;
  heroName?: string;
  heroCn?: string;
  heroSlug?: string;
}): string {
  const slug = resolveHeroSlug(params);
  if (!slug) return '';
  return `/api/assets/heroes/${slug}.png`;
}

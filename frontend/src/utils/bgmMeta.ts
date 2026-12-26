import type { BgmCatalogItem } from '../types/api';

export type BgmCategoryId = 'all' | 'epic' | 'electronic' | 'dark_cyber' | 'ambient' | 'other';

export interface BgmCategoryMeta {
  id: BgmCategoryId;
  label: string;
}

export const BGM_CATEGORIES: readonly BgmCategoryMeta[] = Object.freeze([
  { id: 'all', label: '全部' },
  { id: 'epic', label: '史诗燃战' },
  { id: 'electronic', label: '电音高燃' },
  { id: 'dark_cyber', label: '暗黑赛博' },
  { id: 'ambient', label: '氛围战术' },
  { id: 'other', label: '其他风格' },
]);

const DEFAULT_BGM_META_FALLBACK = '精选免版税电竞配乐';

/**
 * 展示层流派本地化映射表（Presentation i18n，不依赖曲目 ID）。
 * 覆盖 templates/_index.yaml 全部流派及测试夹具流派。
 */
const BGM_GENRE_LABELS: Readonly<Record<string, string>> = {
  orchestral_epic: '史诗交响',
  orchestral_esports: '电竞交响',
  orchestral: '交响管弦',
  edm_dnb: '电音舞曲',
  electronic_hype: '高燃电音',
  drum_and_bass: '鼓打贝斯',
  uplifting_electronic: '振奋电音',
  electronic: '电子音乐',
  phonk: '暗黑放克',
  synthwave: '合成器浪潮',
  esports_ambient: '电竞氛围',
  cinematic_ambient: '电影氛围',
};

/**
 * 展示层情绪本地化映射表（Presentation i18n，不依赖曲目 ID）。
 * 覆盖 templates/_index.yaml 全部情绪及测试夹具情绪。
 */
const BGM_MOOD_LABELS: Readonly<Record<string, string>> = {
  epic: '史诗',
  intense: '激烈',
  hype: '高燃',
  aggressive: '凌厉',
  cyber: '赛博',
  tactical: '战术',
  heroic: '英雄',
  hyper: '极速',
  dramatic: '戏剧张力',
  triumphant: '凯旋',
  energetic: '活力',
};

const GENRE_CATEGORY_MAP: Readonly<Record<string, Exclude<BgmCategoryId, 'all'>>> = {
  orchestral_epic: 'epic',
  orchestral_esports: 'epic',
  orchestral: 'epic',
  edm_dnb: 'electronic',
  electronic_hype: 'electronic',
  drum_and_bass: 'electronic',
  uplifting_electronic: 'electronic',
  electronic: 'electronic',
  phonk: 'dark_cyber',
  synthwave: 'dark_cyber',
  esports_ambient: 'ambient',
  cinematic_ambient: 'ambient',
};

const MOOD_CATEGORY_MAP: Readonly<Record<string, Exclude<BgmCategoryId, 'all'>>> = {
  epic: 'epic',
  heroic: 'epic',
  intense: 'electronic',
  hype: 'electronic',
  hyper: 'electronic',
  triumphant: 'electronic',
  energetic: 'electronic',
  aggressive: 'dark_cyber',
  cyber: 'dark_cyber',
  tactical: 'ambient',
  dramatic: 'ambient',
};

function normalizeTokenKey(raw?: string | null): string {
  if (typeof raw !== 'string') return '';
  const trimmed = raw.trim();
  if (!trimmed) return '';
  return trimmed
    .toLowerCase()
    .replace(/[\s-]+/g, '_')
    .replace(/^_+|_+$/g, '')
    .replace(/_+/g, '_');
}

function humanizeUnknownToken(raw: string): string {
  const tokens = raw
    .trim()
    .split(/[_\-\s]+/)
    .filter(Boolean);
  if (tokens.length === 0) return '';
  return tokens
    .map((word) => word.charAt(0).toUpperCase() + word.slice(1).toLowerCase())
    .join(' ');
}

/**
 * 将 BGM 流派枚举本地化为中文；未知英文枚举优雅回退为 Title Case，空输入返回 ''。
 */
export function localizeBgmGenre(genre?: string | null): string {
  if (typeof genre !== 'string') return '';
  const trimmed = genre.trim();
  if (!trimmed) return '';
  const key = normalizeTokenKey(trimmed);
  if (key && Object.prototype.hasOwnProperty.call(BGM_GENRE_LABELS, key)) {
    return BGM_GENRE_LABELS[key];
  }
  return humanizeUnknownToken(trimmed);
}

/**
 * 将 BGM 情绪枚举本地化为中文；未知英文枚举优雅回退为 Title Case，空输入返回 ''。
 */
export function localizeBgmMood(mood?: string | null): string {
  if (typeof mood !== 'string') return '';
  const trimmed = mood.trim();
  if (!trimmed) return '';
  const key = normalizeTokenKey(trimmed);
  if (key && Object.prototype.hasOwnProperty.call(BGM_MOOD_LABELS, key)) {
    return BGM_MOOD_LABELS[key];
  }
  return humanizeUnknownToken(trimmed);
}

/**
 * 将单首曲目按 genre（优先）或 mood 归入粗粒度风格分组；未知风格兜底归入 'other'。
 */
export function classifyBgmCategory(
  item: Pick<BgmCatalogItem, 'genre' | 'mood'>,
): Exclude<BgmCategoryId, 'all'> {
  const genreKey = normalizeTokenKey(item.genre);
  if (genreKey && Object.prototype.hasOwnProperty.call(GENRE_CATEGORY_MAP, genreKey)) {
    return GENRE_CATEGORY_MAP[genreKey];
  }
  const moodKey = normalizeTokenKey(item.mood);
  if (moodKey && Object.prototype.hasOwnProperty.call(MOOD_CATEGORY_MAP, moodKey)) {
    return MOOD_CATEGORY_MAP[moodKey];
  }
  return 'other';
}

/**
 * 聚合曲库中实际命中的风格分组。
 * 约定：
 * - 无曲目（items.length === 0）时返回 []；
 * - 有曲目时按 BGM_CATEGORIES 固定顺序返回：首项固定为 all（count = items.length），
 *   后续仅保留 count > 0 的风格分组。
 */
export function getAvailableBgmCategories(
  items: ReadonlyArray<Pick<BgmCatalogItem, 'genre' | 'mood'>>,
): Array<BgmCategoryMeta & { count: number }> {
  if (items.length === 0) return [];

  const counts = new Map<Exclude<BgmCategoryId, 'all'>, number>();
  for (const item of items) {
    const category = classifyBgmCategory(item);
    counts.set(category, (counts.get(category) ?? 0) + 1);
  }

  const result: Array<BgmCategoryMeta & { count: number }> = [];
  for (const meta of BGM_CATEGORIES) {
    if (meta.id === 'all') {
      result.push({ ...meta, count: items.length });
      continue;
    }
    const count = counts.get(meta.id) ?? 0;
    if (count > 0) {
      result.push({ ...meta, count });
    }
  }
  return result;
}

/**
 * 将音频时长（秒）格式化为 m:ss；无效值（<=0 / NaN / Infinity / 空值）返回 ''。
 */
export function formatBgmDuration(durationSec?: number | null): string {
  if (typeof durationSec !== 'number' || !Number.isFinite(durationSec) || durationSec <= 0) {
    return '';
  }
  const totalSec = Math.round(durationSec);
  if (totalSec <= 0) return '';
  const minutes = Math.floor(totalSec / 60);
  const seconds = totalSec % 60;
  return `${minutes}:${String(seconds).padStart(2, '0')}`;
}

/**
 * 生成 BGM 元数据展示片段数组：[流派, 情绪（去重）, BPM, 时长]。
 * 默认 includeBpm = true, includeDuration = true。
 */
export function formatBgmMetaParts(
  item: Pick<BgmCatalogItem, 'genre' | 'mood' | 'bpm' | 'duration_sec'>,
  options?: { includeBpm?: boolean; includeDuration?: boolean },
): string[] {
  const includeBpm = options?.includeBpm ?? true;
  const includeDuration = options?.includeDuration ?? true;

  const parts: string[] = [];
  const genreLabel = localizeBgmGenre(item.genre);
  const moodLabel = localizeBgmMood(item.mood);

  if (genreLabel && moodLabel) {
    const genreLower = genreLabel.toLowerCase();
    const moodLower = moodLabel.toLowerCase();
    if (genreLower === moodLower || genreLower.includes(moodLower)) {
      parts.push(genreLabel);
    } else if (moodLower.includes(genreLower)) {
      parts.push(moodLabel);
    } else {
      parts.push(genreLabel, moodLabel);
    }
  } else if (genreLabel) {
    parts.push(genreLabel);
  } else if (moodLabel) {
    parts.push(moodLabel);
  }

  if (includeBpm && typeof item.bpm === 'number' && Number.isFinite(item.bpm) && item.bpm > 0) {
    const roundedBpm = Math.round(item.bpm);
    if (roundedBpm > 0) {
      parts.push(`${roundedBpm} BPM`);
    }
  }

  if (includeDuration) {
    const durationLabel = formatBgmDuration(item.duration_sec);
    if (durationLabel) {
      parts.push(durationLabel);
    }
  }

  return parts;
}

/**
 * 生成以 ' · ' 连接的 BGM 副标题文案；无任何有效字段时兜底 '精选免版税电竞配乐'。
 */
export function formatBgmMetaLine(
  item: Pick<BgmCatalogItem, 'genre' | 'mood' | 'bpm' | 'duration_sec'>,
  options?: { includeBpm?: boolean; includeDuration?: boolean },
): string {
  const parts = formatBgmMetaParts(item, options);
  return parts.length > 0 ? parts.join(' · ') : DEFAULT_BGM_META_FALLBACK;
}

import { describe, expect, it } from 'vitest';
import type { BgmCatalogItem } from '../types/api';
import {
  BGM_CATEGORIES,
  classifyBgmCategory,
  formatBgmDuration,
  formatBgmMetaLine,
  formatBgmMetaParts,
  getAvailableBgmCategories,
  localizeBgmGenre,
  localizeBgmMood,
} from '../utils/bgmMeta';

/**
 * 与 templates/_index.yaml 保持一致的 10 首曲库元数据快照，用于验证全覆盖映射与分类聚合。
 */
const INDEX_YAML_TRACKS: Array<Pick<BgmCatalogItem, 'id' | 'genre' | 'mood' | 'bpm' | 'duration_sec'>> = [
  { id: 'epic', genre: 'orchestral_epic', mood: 'epic', bpm: 146.0, duration_sec: 95.85 },
  { id: 'edm', genre: 'edm_dnb', mood: 'intense', bpm: 143.0, duration_sec: 201.46 },
  { id: 'hype', genre: 'electronic_hype', mood: 'hype', bpm: 130.0, duration_sec: 175.44 },
  { id: 'phonk_drift', genre: 'phonk', mood: 'aggressive', bpm: 140.0, duration_sec: 34.29 },
  { id: 'cyber_pulse', genre: 'synthwave', mood: 'cyber', bpm: 128.0, duration_sec: 37.5 },
  { id: 'tactical_focus', genre: 'esports_ambient', mood: 'tactical', bpm: 116.0, duration_sec: 37.24 },
  { id: 'champion_march', genre: 'orchestral_esports', mood: 'heroic', bpm: 134.0, duration_sec: 35.82 },
  { id: 'neon_overdrive', genre: 'drum_and_bass', mood: 'hyper', bpm: 150.0, duration_sec: 35.2 },
  { id: 'ambient_clutch', genre: 'cinematic_ambient', mood: 'dramatic', bpm: 104.0, duration_sec: 36.92 },
  { id: 'victory_anthem', genre: 'uplifting_electronic', mood: 'triumphant', bpm: 124.0, duration_sec: 38.71 },
];

/**
 * 与 frontend/src/test/setup.ts 保持一致的夹具数据。
 */
const SETUP_FIXTURE_TRACKS: Array<Pick<BgmCatalogItem, 'id' | 'genre' | 'mood' | 'bpm'>> = [
  { id: 'epic', genre: 'orchestral', mood: 'epic', bpm: 128 },
  { id: 'edm', genre: 'electronic', mood: 'energetic', bpm: 132 },
  { id: 'hype', genre: 'phonk', mood: 'aggressive', bpm: 138 },
];

describe('bgmMeta', () => {
  describe('BGM_CATEGORIES', () => {
    it('exports categories in fixed order with Chinese labels', () => {
      expect(BGM_CATEGORIES).toEqual([
        { id: 'all', label: '全部' },
        { id: 'epic', label: '史诗燃战' },
        { id: 'electronic', label: '电音高燃' },
        { id: 'dark_cyber', label: '暗黑赛博' },
        { id: 'ambient', label: '氛围战术' },
        { id: 'other', label: '其他风格' },
      ]);
    });
  });

  describe('localizeBgmGenre & localizeBgmMood', () => {
    it('localizes all 10 templates/_index.yaml tracks into Chinese without raw snake_case', () => {
      for (const track of INDEX_YAML_TRACKS) {
        const genreText = localizeBgmGenre(track.genre);
        const moodText = localizeBgmMood(track.mood);
        expect(genreText).toMatch(/[\u4e00-\u9fff]/);
        expect(moodText).toMatch(/[\u4e00-\u9fff]/);
        expect(genreText).not.toContain('_');
        expect(moodText).not.toContain('_');
      }
    });

    it('localizes all setup.ts fixture genres and moods into Chinese', () => {
      expect(localizeBgmGenre('orchestral')).toBe('交响管弦');
      expect(localizeBgmGenre('electronic')).toBe('电子音乐');
      expect(localizeBgmGenre('phonk')).toBe('暗黑放克');
      expect(localizeBgmMood('epic')).toBe('史诗');
      expect(localizeBgmMood('energetic')).toBe('活力');
      expect(localizeBgmMood('aggressive')).toBe('凌厉');
    });

    it('normalizes casing, hyphens and whitespace for known tokens', () => {
      expect(localizeBgmGenre('  ORCHESTRAL_EPIC  ')).toBe('史诗交响');
      expect(localizeBgmGenre('drum-and-bass')).toBe('鼓打贝斯');
      expect(localizeBgmGenre('uplifting electronic')).toBe('振奋电音');
      expect(localizeBgmMood('  TRIUMPHANT ')).toBe('凯旋');
    });

    it('gracefully falls back unknown snake_case and kebab-case tokens to readable Title Case', () => {
      expect(localizeBgmGenre('dark_synth')).toBe('Dark Synth');
      expect(localizeBgmGenre('lo-fi')).toBe('Lo Fi');
      expect(localizeBgmGenre('FUTURE_BASS')).toBe('Future Bass');
      expect(localizeBgmMood('chill_vibe')).toBe('Chill Vibe');
      expect(localizeBgmMood('neo-noir')).toBe('Neo Noir');
      expect(localizeBgmGenre('dark_synth')).not.toContain('_');
      expect(localizeBgmMood('neo-noir')).not.toContain('-');
    });

    it('preserves already localized Chinese text and returns empty string for empty inputs', () => {
      expect(localizeBgmGenre('国风电音')).toBe('国风电音');
      expect(localizeBgmMood('悲壮')).toBe('悲壮');
      expect(localizeBgmGenre('')).toBe('');
      expect(localizeBgmGenre('   ')).toBe('');
      expect(localizeBgmGenre(null)).toBe('');
      expect(localizeBgmGenre(undefined)).toBe('');
      expect(localizeBgmMood('')).toBe('');
      expect(localizeBgmMood('___')).toBe('');
      expect(localizeBgmMood(null)).toBe('');
      expect(localizeBgmMood(undefined)).toBe('');
    });
  });

  describe('classifyBgmCategory', () => {
    it('classifies all 10 templates/_index.yaml tracks into expected coarse categories', () => {
      const actual = Object.fromEntries(
        INDEX_YAML_TRACKS.map((track) => [track.id, classifyBgmCategory(track)]),
      );
      expect(actual).toEqual({
        epic: 'epic',
        champion_march: 'epic',
        edm: 'electronic',
        hype: 'electronic',
        neon_overdrive: 'electronic',
        victory_anthem: 'electronic',
        phonk_drift: 'dark_cyber',
        cyber_pulse: 'dark_cyber',
        tactical_focus: 'ambient',
        ambient_clutch: 'ambient',
      });
    });

    it('classifies setup.ts fixture tracks accurately', () => {
      expect(SETUP_FIXTURE_TRACKS.map((t) => classifyBgmCategory(t))).toEqual([
        'epic',
        'electronic',
        'dark_cyber',
      ]);
    });

    it('falls back to mood when genre is missing and to other for unknown/empty metadata', () => {
      expect(classifyBgmCategory({ mood: 'tactical' })).toBe('ambient');
      expect(classifyBgmCategory({ mood: 'heroic' })).toBe('epic');
      expect(classifyBgmCategory({ genre: 'dark_synth', mood: 'lo-fi' })).toBe('other');
      expect(classifyBgmCategory({ genre: 'jazz' })).toBe('other');
      expect(classifyBgmCategory({})).toBe('other');
    });
  });

  describe('getAvailableBgmCategories', () => {
    it('returns empty array when catalog is empty', () => {
      expect(getAvailableBgmCategories([])).toEqual([]);
    });

    it('returns all first followed by only non-empty categories in fixed order', () => {
      expect(getAvailableBgmCategories(INDEX_YAML_TRACKS)).toEqual([
        { id: 'all', label: '全部', count: 10 },
        { id: 'epic', label: '史诗燃战', count: 2 },
        { id: 'electronic', label: '电音高燃', count: 4 },
        { id: 'dark_cyber', label: '暗黑赛博', count: 2 },
        { id: 'ambient', label: '氛围战术', count: 2 },
      ]);
    });

    it('includes other category only when unknown tracks exist and keeps fixed ordering', () => {
      const subset = [
        { genre: 'lo-fi', mood: 'chill' },
        { genre: 'phonk', mood: 'aggressive' },
        { genre: 'orchestral', mood: 'epic' },
      ];
      expect(getAvailableBgmCategories(subset)).toEqual([
        { id: 'all', label: '全部', count: 3 },
        { id: 'epic', label: '史诗燃战', count: 1 },
        { id: 'dark_cyber', label: '暗黑赛博', count: 1 },
        { id: 'other', label: '其他风格', count: 1 },
      ]);
    });
  });

  describe('formatBgmDuration', () => {
    it('formats positive durations into m:ss with rounding', () => {
      expect(formatBgmDuration(95.85)).toBe('1:36');
      expect(formatBgmDuration(37.24)).toBe('0:37');
      expect(formatBgmDuration(60)).toBe('1:00');
      expect(formatBgmDuration(59.6)).toBe('1:00');
      expect(formatBgmDuration(201.46)).toBe('3:21');
      expect(formatBgmDuration(5)).toBe('0:05');
    });

    it('returns empty string for zero, negative, non-finite or missing values', () => {
      expect(formatBgmDuration(0)).toBe('');
      expect(formatBgmDuration(0.2)).toBe('');
      expect(formatBgmDuration(-12)).toBe('');
      expect(formatBgmDuration(Number.NaN)).toBe('');
      expect(formatBgmDuration(Number.POSITIVE_INFINITY)).toBe('');
      expect(formatBgmDuration(Number.NEGATIVE_INFINITY)).toBe('');
      expect(formatBgmDuration(undefined)).toBe('');
      expect(formatBgmDuration(null)).toBe('');
    });
  });

  describe('formatBgmMetaParts & formatBgmMetaLine', () => {
    it('deduplicates overlapping genre and mood labels (e.g. 史诗交响 + 史诗, 高燃电音 + 高燃)', () => {
      expect(
        formatBgmMetaParts({
          genre: 'orchestral_epic',
          mood: 'epic',
          bpm: 146,
          duration_sec: 95.85,
        }),
      ).toEqual(['史诗交响', '146 BPM', '1:36']);

      expect(
        formatBgmMetaLine({
          genre: 'electronic_hype',
          mood: 'hype',
          bpm: 130,
          duration_sec: 175.44,
        }),
      ).toBe('高燃电音 · 130 BPM · 2:55');
    });

    it('deduplicates when mood equals or contains genre', () => {
      expect(formatBgmMetaParts({ genre: 'dark', mood: 'dark_wave' })).toEqual(['Dark Wave']);
      expect(formatBgmMetaParts({ genre: 'epic_tone', mood: 'epic_tone' })).toEqual(['Epic Tone']);
    });

    it('joins distinct genre, mood, bpm and duration with middle dot and never repeats BPM', () => {
      const line = formatBgmMetaLine({
        genre: 'edm_dnb',
        mood: 'intense',
        bpm: 143.4,
        duration_sec: 201.46,
      });
      expect(line).toBe('电音舞曲 · 激烈 · 143 BPM · 3:21');
      expect(line.match(/BPM/g)?.length).toBe(1);
    });

    it('respects includeBpm and includeDuration options', () => {
      const track = {
        genre: 'synthwave',
        mood: 'cyber',
        bpm: 128,
        duration_sec: 37.5,
      };
      expect(formatBgmMetaParts(track, { includeBpm: false })).toEqual([
        '合成器浪潮',
        '赛博',
        '0:38',
      ]);
      expect(formatBgmMetaParts(track, { includeDuration: false })).toEqual([
        '合成器浪潮',
        '赛博',
        '128 BPM',
      ]);
      expect(formatBgmMetaLine(track, { includeBpm: false, includeDuration: false })).toBe(
        '合成器浪潮 · 赛博',
      );
    });

    it('ignores invalid bpm/duration and falls back to default subtitle when no fields remain', () => {
      expect(
        formatBgmMetaParts({
          genre: '',
          mood: '',
          bpm: 0,
          duration_sec: -1,
        }),
      ).toEqual([]);
      expect(
        formatBgmMetaParts({
          bpm: Number.NaN,
          duration_sec: Number.POSITIVE_INFINITY,
        }),
      ).toEqual([]);
      expect(formatBgmMetaLine({})).toBe('精选免版税电竞配乐');
      expect(formatBgmMetaLine({ bpm: 128 }, { includeBpm: false })).toBe('精选免版税电竞配乐');
    });

    it('formats all 10 templates/_index.yaml tracks without exposing raw snake_case', () => {
      for (const track of INDEX_YAML_TRACKS) {
        const line = formatBgmMetaLine(track);
        expect(line).toMatch(/[\u4e00-\u9fff]/);
        expect(line).not.toContain('_');
        expect(line.match(/BPM/g)?.length).toBe(1);
      }
    });
  });
});

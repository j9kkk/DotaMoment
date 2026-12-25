import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  clipLabelCNFromCatalog,
  gameModeTextFromCatalog,
  getCatalog,
  heroCnFromCatalog,
  hydrateTemplateNames,
  loadCatalog,
  registerTemplateNames,
  resetCatalogForTest,
  resolveTemplateName,
  seedCatalog,
  type MiniCatalogPayload,
} from '../miniprogram/services/catalog';
import { STORAGE_KEYS } from '../miniprogram/services/config';
import {
  setDefaultAdapter,
  type WxAdapter,
  type WxRequestOptions,
  type WxRequestResponse,
} from '../miniprogram/services/wx_adapter';

const SAMPLE_CATALOG: MiniCatalogPayload = {
  schema_version: 2,
  catalog_hash: 'mp_m3_hash_01',
  heroes: [
    {
      id: 999,
      slug: 'cosmic_bard',
      npc: 'npc_dota_hero_cosmic_bard',
      cn: '星界吟游诗人',
    },
  ],
  scenes: [
    {
      type: 'astral_drop',
      label: 'ASTRAL DROP',
      label_cn: '星坠团控',
      color: '#a855f7',
    },
  ],
  scene_label_aliases: { 'STAR DROP': '星坠团控' },
  game_modes: [
    { id: 22, code: 'all_draft', name_cn: '天梯/全选', is_turbo: false },
    { id: 23, code: 'turbo', name_cn: '快速模式', is_turbo: true },
  ],
  lobby_types: [
    { id: 0, code: 'normal', name_cn: '普通匹配' },
    { id: 7, code: 'ranked', name_cn: '天梯' },
  ],
};

function makeAdapter(
  handler: (opts: WxRequestOptions) => WxRequestResponse<unknown>,
  initial: Record<string, string> = {
    [STORAGE_KEYS.API_BASE_URL]: 'https://api.dotamoment.test',
  },
) {
  const store = new Map<string, string>(Object.entries(initial));
  const request = vi.fn(async <T>(opts: WxRequestOptions) => handler(opts) as WxRequestResponse<T>);
  const adapter: WxAdapter = {
    request: request as WxAdapter['request'],
    login: vi.fn(async () => ({ code: 'c' })),
    downloadFile: vi.fn(async () => ({ tempFilePath: '/tmp/a', statusCode: 200 })),
    saveVideoToPhotosAlbum: vi.fn(async () => undefined),
    requestPayment: vi.fn(async () => undefined),
    requestSubscribeMessage: vi.fn(async () => ({})),
    showModal: vi.fn(async () => ({ confirm: true, cancel: false })),
    showToast: vi.fn(async () => undefined),
    showLoading: vi.fn(async () => undefined),
    hideLoading: vi.fn(),
    openSetting: vi.fn(async () => ({ authSetting: {} })),
    getSetting: vi.fn(async () => ({ authSetting: {} })),
    setClipboardData: vi.fn(async () => undefined),
    getStorageSync: (k: string) => store.get(k) || '',
    setStorageSync: (k: string, v: string) => {
      store.set(k, v);
    },
    removeStorageSync: (k: string) => {
      store.delete(k);
    },
  };
  return { adapter, store, request };
}

afterEach(() => {
  setDefaultAdapter(null);
});

describe('MiniProgram runtime catalog service (M3)', () => {
  it('loads /api/catalog with ETag caching, sends If-None-Match, and handles 304 + offline hydration', async () => {
    resetCatalogForTest();
    let callCount = 0;
    const { adapter, request, store } = makeAdapter((opts): WxRequestResponse<unknown> => {
      callCount += 1;
      if (callCount === 1) {
        return {
          statusCode: 200,
          data: SAMPLE_CATALOG,
          header: { ETag: '"mp-etag-1"' },
        };
      }
      expect(opts.header?.['If-None-Match']).toBe('"mp-etag-1"');
      return { statusCode: 304, data: null, header: {} };
    });

    const first = await loadCatalog(adapter);
    expect(first?.catalog_hash).toBe('mp_m3_hash_01');
    expect(store.get('dotamoment.mp.catalog.v2')).toContain('mp-etag-1');

    // Dynamic lookups without hardcoded maps
    expect(heroCnFromCatalog('npc_dota_hero_cosmic_bard')).toBe('星界吟游诗人');
    expect(clipLabelCNFromCatalog('astral_drop')).toBe('星坠团控');
    expect(clipLabelCNFromCatalog('', 'STAR DROP')).toBe('星坠团控');
    expect(gameModeTextFromCatalog(22, 7)).toBe('天梯全选');
    expect(gameModeTextFromCatalog(22, 0)).toBe('普通全选');
    expect(gameModeTextFromCatalog(23, 0)).toBe('快速模式');

    // Second load sends If-None-Match and keeps cached catalog on 304
    const second = await loadCatalog(adapter);
    expect(second?.catalog_hash).toBe('mp_m3_hash_01');
    expect(request).toHaveBeenCalledTimes(2);

    // Cold start hydration from storage even if network fails
    resetCatalogForTest();
    const { adapter: offlineAdapter } = makeAdapter(
      () => {
        throw new Error('offline');
      },
      {
        [STORAGE_KEYS.API_BASE_URL]: 'https://api.dotamoment.test',
        'dotamoment.mp.catalog.v2': store.get('dotamoment.mp.catalog.v2') || '',
      },
    );
    const hydrated = await loadCatalog(offlineAdapter);
    expect(hydrated?.catalog_hash).toBe('mp_m3_hash_01');
    expect(getCatalog()?.heroes[0]?.cn).toBe('星界吟游诗人');
  });

  it('lazily hydrates persisted catalog & template names on cold start without prior loadCatalog()', () => {
    resetCatalogForTest();
    const { adapter, store } = makeAdapter(() => ({ statusCode: 200, data: {}, header: {} }), {
      [STORAGE_KEYS.API_BASE_URL]: 'https://api.dotamoment.test',
      'dotamoment.mp.catalog.v2': JSON.stringify({
        etag: '"cold-mp-etag"',
        payload: SAMPLE_CATALOG,
      }),
    });
    setDefaultAdapter(adapter);

    // Without ever calling loadCatalog(), read helpers lazily hydrate from storage
    expect(getCatalog()?.catalog_hash).toBe('mp_m3_hash_01');
    expect(clipLabelCNFromCatalog('astral_drop')).toBe('星坠团控');
    expect(gameModeTextFromCatalog(22, 7)).toBe('天梯全选');
    expect(heroCnFromCatalog('npc_dota_hero_cosmic_bard')).toBe('星界吟游诗人');

    // registerTemplateNames persists automatically using default adapter when adapter arg omitted
    registerTemplateNames([{ id: 'aurora-support-16x9', name: '极光辅助风 (16:9)' }]);
    expect(store.get('dotamoment.mp.template_names.v2')).toContain('aurora-support-16x9');

    // Reset memory and verify resolveTemplateName hydrates lazily on cold start
    resetCatalogForTest();
    expect(resolveTemplateName('aurora-support-16x9')).toBe('极光辅助风 (16:9)');
  });

  it('persists and hydrates dynamic template names via explicit adapter', () => {
    resetCatalogForTest();
    const { adapter } = makeAdapter(() => ({ statusCode: 200, data: {}, header: {} }));

    registerTemplateNames(
      [{ id: 'aurora-support-16x9', name: '极光辅助风 (16:9)' }],
      adapter,
    );
    expect(resolveTemplateName('aurora-support-16x9')).toBe('极光辅助风 (16:9)');

    // Reset memory and hydrate from storage
    resetCatalogForTest();
    hydrateTemplateNames(adapter);
    expect(resolveTemplateName('aurora-support-16x9')).toBe('极光辅助风 (16:9)');

    // Unregistered fallback
    seedCatalog(SAMPLE_CATALOG);
    expect(resolveTemplateName('unknown-9x16')).toBe('unknown-9x16 (9:16)');
  });
});

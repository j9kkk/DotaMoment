import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { getCatalog, seedCatalog, type MiniCatalogPayload } from '../miniprogram/services/catalog';
import {
  checkWatchNow,
  createBatchJobs,
  createPreset,
  deletePreset,
  dismissWatchAlert,
  estimateBatchJobs,
  getPublishKit,
  getWatchConfig,
  listPresets,
  listWatchAlerts,
  previewMatch,
  updateWatchConfig,
} from '../miniprogram/services/api';
import { STORAGE_KEYS } from '../miniprogram/services/config';
import {
  clipLabelCN,
  formatPublishKitCopy,
} from '../miniprogram/services/format';
import { ApiError } from '../miniprogram/services/request';
import type {
  WxAdapter,
  WxRequestOptions,
  WxRequestResponse,
} from '../miniprogram/services/wx_adapter';
import type { PublishKitResponse } from '../miniprogram/types/api';

function createMockAdapter(handler: (opts: WxRequestOptions) => WxRequestResponse<unknown>) {
  const store = new Map<string, string>([
    [STORAGE_KEYS.API_BASE_URL, 'https://api.dotamoment.test'],
    [STORAGE_KEYS.TOKEN, 'tok_phase4'],
  ]);
  const requestSpy = vi.fn(
    async <T>(opts: WxRequestOptions) => handler(opts) as WxRequestResponse<T>,
  );

  const adapter: WxAdapter = {
    request: requestSpy as WxAdapter['request'],
    login: vi.fn(async () => ({ code: '' })),
    downloadFile: vi.fn(async () => ({ tempFilePath: '', statusCode: 200 })),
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

  return { adapter, requestSpy };
}

const catalogFixture = JSON.parse(
  readFileSync(resolve(__dirname, '../../renderer/catalog.json'), 'utf-8'),
) as MiniCatalogPayload;

describe('Phase 4 Creator Suite (Mini Program)', () => {
  beforeEach(() => {
    seedCatalog(catalogFixture);
  });

  it('maps all GA clip types and labels to Chinese consistently via runtime catalog', () => {
    expect((getCatalog()?.scenes || []).length).toBeGreaterThanOrEqual(20);
    expect(clipLabelCN('buyback_turnaround', 'BUYBACK TURNAROUND')).toBe('买活反杀');
    expect(clipLabelCN('roshan_wipe', 'ROSHAN WIPE')).toBe('肉山团灭');
    expect(clipLabelCN('clutch_kill', 'CLUTCH KILL')).toBe('残血反杀');
    expect(clipLabelCN('skillshot_kill', 'SKILLSHOT KILL')).toBe('预判狙杀');
    expect(clipLabelCN('big_ultimate', 'BIG ULTIMATE')).toBe('完美团控');
    expect(clipLabelCN('clutch_save', 'CLUTCH SAVE')).toBe('极限救人');
    expect(clipLabelCN('clutch_interrupt', 'CLUTCH INTERRUPT')).toBe('极限断大');
    expect(clipLabelCN('tp_countergank', 'TP COUNTERGANK')).toBe('千里支援');
    expect(clipLabelCN('solo_outplay', 'SOLO OUTPLAY')).toBe('以少打多');
    expect(clipLabelCN('burst_delete', 'BURST DELETE')).toBe('瞬间秒杀');
    expect(clipLabelCN('skirmish', 'SKIRMISH')).toBe('连续收割');
    expect(clipLabelCN('rampage')).toBe('五杀暴走');
    expect(clipLabelCN('ultra_kill')).toBe('四杀狂飙');
    expect(clipLabelCN('triple_kill')).toBe('三杀收割');
    expect(clipLabelCN('double_kill')).toBe('双杀斩获');
    expect(clipLabelCN('aegis_snatch')).toBe('极限抢盾');
    expect(clipLabelCN('godlike')).toBe('超越神杀');
    expect(clipLabelCN('teamfight')).toBe('高能团战');
    expect(clipLabelCN('solo_kill', 'HERO KILL')).toBe('精准单杀');
    expect(clipLabelCN('custom', 'CUSTOM CLIP')).toBe('自定义高光');
    expect(clipLabelCN('custom', '高地五杀翻盘')).toBe('高地五杀翻盘');
    // SSOT label_cn preference
    expect(clipLabelCN('tp_countergank', 'TP COUNTERGANK', '千里驰援反杀')).toBe('千里驰援反杀');
  });

  it('formats Douyin, Bilibili, and WeChat publish-kit copy text cleanly', () => {
    const kit: PublishKitResponse = {
      job_id: 'j_401',
      match_id: 8123456789,
      hero_cn: '影魔',
      kda: '18/2/9',
      top_highlight_cn: '买活反杀',
      cover_url: '/api/jobs/j_401/cover',
      poster_url: '/api/jobs/j_401/poster',
      share_url: 'https://dotamoment.test/share/j_401',
      jianying_eligible: true,
      jianying_draft_url: '/api/jobs/j_401/jianying-draft',
      platforms: {
        douyin: {
          platform: 'douyin',
          platform_name: '抖音',
          title: '影魔买活反杀',
          description: '这波直接拉满',
          hashtags: ['#Dota2', '#影魔'],
          full_text: '影魔买活反杀\n\n这波直接拉满\n\n#Dota2 #影魔',
        },
        bilibili: {
          platform: 'bilibili',
          platform_name: 'B站',
          title: '【Dota2高光】影魔 18/2/9 买活反杀',
          description: '20:05 买活反杀',
          hashtags: ['Dota2', '刀塔2'],
          full_text: '',
        },
        wechat: {
          platform: 'wechat',
          platform_name: '微信视频号 / 开黑群',
          title: '兄弟们看我影魔 18/2/9',
          description: '买活反杀翻盘局',
          hashtags: ['#Dota2', '#开黑高光'],
          full_text: '兄弟们看我影魔 18/2/9\n买活反杀翻盘局',
        },
      },
    };

    expect(formatPublishKitCopy(kit, 'douyin')).toContain('#Dota2 #影魔');
    expect(formatPublishKitCopy(kit, 'bilibili')).toBe(
      '【Dota2高光】影魔 18/2/9 买活反杀\n\n20:05 买活反杀\n\nDota2 刀塔2',
    );
    expect(formatPublishKitCopy(kit, 'wechat')).toContain('买活反杀翻盘局');
    expect(formatPublishKitCopy(null, 'douyin')).toBe('');
  });

  it('calls all 12 Phase 4 REST endpoints with exact frozen paths, methods, and payloads', async () => {
    const { adapter, requestSpy } = createMockAdapter((opts) => {
      if (opts.url.endsWith('/api/matches/8123456789/preview') && opts.method === 'POST') {
        return {
          statusCode: 200,
          data: {
            match_id: 8123456789,
            steam32_id: 170896543,
            hero_name: 'npc_dota_hero_nevermore',
            hero_cn: '影魔',
            kills: 18,
            deaths: 2,
            assists: 9,
            win: true,
            match_duration_sec: 2400,
            has_master_tape: false,
            cached: true,
            clips: [
              {
                id: 'clip-1',
                type: 'skirmish',
                label: 'SKIRMISH',
                label_cn: '连续收割',
                start_tick: 12000,
                end_tick: 12600,
                start_sec: 400,
                end_sec: 420,
                score: 62,
                summary: '连斩双核完成连续收割',
                key_events: [{ sec: 408, type: 'kill', role: 'climax', desc: '击杀影魔' }],
              },
            ],
          },
          header: {},
        };
      }
      if (opts.url.endsWith('/api/jobs/batch/estimate') && opts.method === 'POST') {
        return {
          statusCode: 200,
          data: {
            allowed: true,
            denial_code: '',
            denial_message: '',
            total_cost_credits: 13,
            available_credits: 100,
            sub_quota_used: 0,
            sub_quota_remaining: 0,
            items: [],
          },
          header: {},
        };
      }
      if (opts.url.endsWith('/api/jobs/batch') && opts.method === 'POST') {
        return {
          statusCode: 200,
          data: {
            batch_id: 'b_abc12345',
            total_cost_credits: 13,
            jobs: [
              { job_id: 'j1', batch_id: 'b_abc12345', status: 'analyzing', template_id: 'esports-clean-16x9' },
              { job_id: 'j2', batch_id: 'b_abc12345', status: 'analyzing', template_id: 'douyin-headline-9x16' },
            ],
          },
          header: {},
        };
      }
      if (opts.url.endsWith('/api/me/presets') && opts.method === 'GET') {
        return { statusCode: 200, data: { items: [], max_presets: 10 }, header: {} };
      }
      if (opts.url.endsWith('/api/me/presets') && opts.method === 'POST') {
        return {
          statusCode: 201,
          data: { preset_id: 'pr_1', name: '双出常用', template_ids: ['esports-clean-16x9', 'douyin-headline-9x16'] },
          header: {},
        };
      }
      if (opts.url.endsWith('/api/me/presets/pr_1') && opts.method === 'DELETE') {
        return { statusCode: 200, data: { ok: true, preset_id: 'pr_1' }, header: {} };
      }
      if (opts.url.endsWith('/api/jobs/j1/publish-kit?t=tok_share') && opts.method === 'GET') {
        return {
          statusCode: 200,
          data: { job_id: 'j1', hero_cn: '影魔', kda: '18/2/9', jianying_eligible: true },
          header: {},
        };
      }
      if (opts.url.endsWith('/api/me/watch') && opts.method === 'GET') {
        return {
          statusCode: 200,
          data: { watch: null, eligible: true, unread_count: 0, watcher_enabled: false },
          header: {},
        };
      }
      if (opts.url.endsWith('/api/me/watch') && opts.method === 'PUT') {
        return {
          statusCode: 200,
          data: { ok: true, eligible: true, watch: { steam32_id: 170896543, enabled: true, min_kills: 10 } },
          header: {},
        };
      }
      if (opts.url.endsWith('/api/me/watch/alerts?status=unread&limit=15') && opts.method === 'GET') {
        return {
          statusCode: 200,
          data: {
            items: [
              {
                alert_id: 42,
                user_id: 'u1',
                match_id: 8123456789,
                steam32_id: 170896543,
                hero_cn: '影魔',
                kills: 18,
                deaths: 2,
                assists: 9,
                win: true,
                reason: '单场 18 杀高光对局',
                status: 'unread',
                created_at: '2026-12-20T03:00:00Z',
              },
            ],
            unread_count: 1,
          },
          header: {},
        };
      }
      if (opts.url.endsWith('/api/me/watch/alerts/42/dismiss') && opts.method === 'POST') {
        return { statusCode: 200, data: { ok: true, alert_id: 42 }, header: {} };
      }
      if (opts.url.endsWith('/api/me/watch/check-now') && opts.method === 'POST') {
        return {
          statusCode: 200,
          data: { ok: true, checked_matches: 10, new_alerts: [], unread_count: 0 },
          header: {},
        };
      }
      throw new Error(`unhandled: ${opts.method} ${opts.url}`);
    });

    const prev = await previewMatch(8123456789, { steam32_id: 170896543, force: false }, adapter);
    expect(prev.cached).toBe(true);
    expect(prev.clips[0]?.summary).toBe('连斩双核完成连续收割');
    expect(prev.clips[0]?.key_events?.[0]?.desc).toBe('击杀影魔');

    const est = await estimateBatchJobs(
      { template_ids: ['esports-clean-16x9', 'douyin-headline-9x16'], quality: 'social' },
      adapter,
    );
    expect(est.total_cost_credits).toBe(13);

    const batch = await createBatchJobs(
      {
        match_id: 8123456789,
        steam32_id: 170896543,
        template_ids: ['esports-clean-16x9', 'douyin-headline-9x16'],
        clip_source: 'preview',
      },
      adapter,
    );
    expect(batch.batch_id).toBe('b_abc12345');
    expect(batch.jobs).toHaveLength(2);

    const pList = await listPresets(adapter);
    expect(pList.max_presets).toBe(10);

    const pNew = await createPreset(
      { name: '双出常用', template_ids: ['esports-clean-16x9', 'douyin-headline-9x16'] },
      adapter,
    );
    expect(pNew.preset_id).toBe('pr_1');

    const pDel = await deletePreset('pr_1', adapter);
    expect(pDel.ok).toBe(true);

    const kit = await getPublishKit('j1', 'tok_share', adapter);
    expect(kit.hero_cn).toBe('影魔');

    const wGet = await getWatchConfig(adapter);
    expect(wGet.eligible).toBe(true);

    const wPut = await updateWatchConfig({ steam32_id: 170896543, enabled: true, min_kills: 10 }, adapter);
    expect(wPut.ok).toBe(true);

    const wAlerts = await listWatchAlerts('unread', 15, adapter);
    expect(wAlerts.unread_count).toBe(1);
    expect(wAlerts.items[0].alert_id).toBe(42);

    const wDis = await dismissWatchAlert(42, adapter);
    expect(wDis.alert_id).toBe(42);

    const wCheck = await checkWatchNow(adapter);
    expect(wCheck.checked_matches).toBe(10);

    expect(requestSpy).toHaveBeenCalledTimes(12);
  });

  it('surfaces frozen Phase 4 error codes via ApiError', async () => {
    const cases: Array<{ status: number; code: string; msg: string; fn: (a: WxAdapter) => Promise<unknown> }> = [
      {
        status: 403,
        code: 'SUBSCRIPTION_REQUIRED',
        msg: '需要创作者月卡',
        fn: (a) => updateWatchConfig({ steam32_id: 123, enabled: true }, a),
      },
      {
        status: 409,
        code: 'PRESET_LIMIT_EXCEEDED',
        msg: '最多保存 10 套预设',
        fn: (a) => createPreset({ name: 'test', template_ids: ['esports-clean-16x9'] }, a),
      },
      {
        status: 409,
        code: 'JOB_NOT_DONE',
        msg: '任务尚未完成',
        fn: (a) => getPublishKit('j_running', undefined, a),
      },
      {
        status: 400,
        code: 'WATCH_NOT_CONFIGURED',
        msg: '尚未配置自动监测',
        fn: (a) => checkWatchNow(a),
      },
      {
        status: 429,
        code: 'RATE_LIMITED',
        msg: '检测过于频繁',
        fn: (a) => checkWatchNow(a),
      },
    ];

    for (const c of cases) {
      const { adapter } = createMockAdapter(() => ({
        statusCode: c.status,
        data: { error: c.msg, code: c.code },
        header: {},
      }));
      await expect(c.fn(adapter)).rejects.toMatchObject({
        name: 'ApiError',
        status: c.status,
        code: c.code,
        message: c.msg,
      } satisfies Partial<ApiError>);
    }
  });
});

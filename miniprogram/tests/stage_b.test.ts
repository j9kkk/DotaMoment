import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { DotaMomentGlobalData } from '../miniprogram/app';
import type { AuthMeResponse, CreatorPreset, Job, Template, User } from '../miniprogram/types/api';
import { resetAuthManagerState } from '../miniprogram/services/auth';
import { STORAGE_KEYS } from '../miniprogram/services/config';
import { clipLabelCN, templateNameText } from '../miniprogram/services/format';
import { seedRuntimeMetadataForModule } from './setup';
import {
  setDefaultAdapter,
  type WxAdapter,
  type WxRequestOptions,
  type WxRequestResponse,
} from '../miniprogram/services/wx_adapter';

type AnyPageDef = Record<string, unknown> & { data?: Record<string, unknown> };

interface TestPageInstance {
  data: Record<string, unknown>;
  setData(partial: Record<string, unknown>, cb?: () => void): void;
  [key: string]: unknown;
}

const MOCK_USER: User = {
  user_id: 'u_mp_stageb',
  role: 'user',
  nickname: '测试创作者',
  steam32_id: 170896543,
  referral_code: 'STAGEB',
  referred_by: '',
  status: 'active',
  created_at: '2026-12-24T00:00:00Z',
  updated_at: '2026-12-24T00:00:00Z',
};

const TEMPLATES: Template[] = [
  {
    id: 'cinema-combat-16x9',
    name: '电影级战斗混剪 (16:9)',
    description: '横屏模板',
    aspect: '16:9',
    width: 1920,
    height: 1080,
    fps: 60,
    is_default: true,
    editing_mode: 'cinema_montage',
    is_montage: true,
    callout_enabled: true,
  },
  {
    id: 'combat-rush-9x16',
    name: '极速高能战斗剪辑 (9:16)',
    description: '竖屏模板',
    aspect: '9:16',
    width: 1080,
    height: 1920,
    fps: 60,
    is_default: false,
    editing_mode: 'combat_fast',
    is_montage: true,
    callout_enabled: true,
  },
];

function makeAuthMe(): AuthMeResponse {
  return {
    auth_enabled: true,
    authenticated: true,
    is_guest: false,
    guest_id: '',
    user: MOCK_USER,
    balance: 100,
    frozen: 0,
    unlimited_credits: false,
    subscription: null,
    guest_quota: { day: '2026-12-24', used: 0, limit: 1, remaining: 1 },
    features: {
      dev_login_enabled: false,
      wechat_web_enabled: false,
      wechat_mp_enabled: true,
      payment_provider: 'sandbox',
    },
  };
}

function createHarnessAdapter(
  requestHandler: (opts: WxRequestOptions) => WxRequestResponse<unknown>,
) {
  const store = new Map<string, string>([
    [STORAGE_KEYS.API_BASE_URL, 'https://api.dotamoment.test'],
    [STORAGE_KEYS.TOKEN, 'tok_stageb'],
  ]);
  const requestSpy = vi.fn(
    async <T>(opts: WxRequestOptions) => requestHandler(opts) as WxRequestResponse<T>,
  );

  const adapter: WxAdapter = {
    request: requestSpy as WxAdapter['request'],
    login: vi.fn(async () => ({ code: 'wx_code' })),
    downloadFile: vi.fn(async () => ({ tempFilePath: '/tmp/v.mp4', statusCode: 200 })),
    saveVideoToPhotosAlbum: vi.fn(async () => undefined),
    saveImageToPhotosAlbum: vi.fn(async () => undefined),
    requestPayment: vi.fn(async () => undefined),
    requestSubscribeMessage: vi.fn(async () => ({})),
    showModal: vi.fn(async () => ({ confirm: false, cancel: true })),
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

async function loadPageInstance(modulePath: string): Promise<TestPageInstance> {
  let capturedDef: AnyPageDef | null = null;
  (globalThis as Record<string, unknown>).Page = (def: AnyPageDef) => {
    capturedDef = def;
  };
  vi.resetModules();
  const catalogMod = await import('../miniprogram/services/catalog');
  seedRuntimeMetadataForModule(catalogMod);
  await import(modulePath);
  if (!capturedDef) {
    throw new Error(`Page() was not called by ${modulePath}`);
  }
  const def = capturedDef as AnyPageDef;
  const instance: TestPageInstance = {
    data: structuredClone(def.data || {}),
    setData(partial: Record<string, unknown>, cb?: () => void) {
      Object.assign(this.data, partial);
      if (cb) cb();
    },
  };
  for (const [key, val] of Object.entries(def)) {
    if (key === 'data') continue;
    instance[key] = typeof val === 'function' ? val.bind(instance) : val;
  }
  return instance;
}

describe('Stage B (v0.6-creative) MiniProgram features', () => {
  let globalData: DotaMomentGlobalData;

  beforeEach(() => {
    resetAuthManagerState();
    globalData = {
      me: makeAuthMe(),
      pendingRefCode: '',
      pendingRefDirty: false,
      pendingTemplateId: '',
      pendingSteam32: '',
      sessionKey: 'sess_stageb',
      loginPromise: null,
    };
    (globalThis as Record<string, unknown>).getApp = () => ({ globalData });
    (globalThis as Record<string, unknown>).wx = {
      switchTab: vi.fn(),
      navigateTo: vi.fn(),
      stopPullDownRefresh: vi.fn(),
      showToast: vi.fn(),
    };
  });

  afterEach(() => {
    setDefaultAdapter(null);
    resetAuthManagerState();
    delete (globalThis as Record<string, unknown>).Page;
    delete (globalThis as Record<string, unknown>).getApp;
    delete (globalThis as Record<string, unknown>).wx;
  });

  it('supports clutch_interrupt, tp_countergank, SSOT label_cn priority, and pro-cast-16x9 template name', async () => {
    expect(clipLabelCN('clutch_interrupt', 'CLUTCH INTERRUPT')).toBe('极限断大');
    expect(clipLabelCN('tp_countergank', 'TP COUNTERGANK')).toBe('千里支援');
    expect(clipLabelCN('clutch_interrupt', 'CLUTCH INTERRUPT', '瞬断黑洞')).toBe('瞬断黑洞');
    expect(clipLabelCN('future_type', 'FUTURE', '未来场景')).toBe('未来场景');
    expect(templateNameText('pro-cast-16x9')).toBe('赛事纯享解说 (16:9)');

    const shareJob: Job = {
      job_id: 'j_sb_share',
      match_id: 9096739299,
      steam32_id: 170896543,
      template_id: 'pro-cast-16x9',
      priority: 1,
      queue_position: 0,
      status: 'done',
      stage: 'rendered',
      progress: 100,
      video_url: '/api/jobs/j_sb_share/video',
      highlights: {
        match_id: 9096739299,
        steam32_id: 170896543,
        player_slot: 0,
        hero_name: 'npc_dota_hero_rubick',
        hero_cn: '拉比克',
        kills: 10,
        deaths: 2,
        assists: 18,
        win: true,
        tick_rate: 30,
        replay_url: '',
        clips: [
          {
            id: 'c1',
            type: 'solo_kill',
            label: 'HERO KILL',
            label_cn: 'SSOT极限断大',
            start_tick: 1,
            end_tick: 2,
            start_sec: 120,
            end_sec: 135,
            score: 75,
          },
          {
            id: 'c2',
            type: 'tp_countergank',
            label: 'TP COUNTERGANK',
            start_tick: 3,
            end_tick: 4,
            start_sec: 300,
            end_sec: 315,
            score: 70,
          },
        ],
      },
      created_at: '2026-12-24T00:00:00Z',
      updated_at: '2026-12-24T00:01:00Z',
    };

    const { adapter } = createHarnessAdapter((opts) => {
      if (opts.url.includes('/api/jobs/j_sb_share')) {
        return { statusCode: 200, data: shareJob, header: {} };
      }
      return { statusCode: 200, data: { ok: true }, header: {} };
    });

    const sharePage = await loadPageInstance('../miniprogram/pages/share/index.ts');
    const { setDefaultAdapter: setFreshAdapter } = await import('../miniprogram/services/wx_adapter');
    setFreshAdapter(adapter);

    await (sharePage.loadSharedJob as (id: string, tok: string, ref: string) => Promise<void>)(
      'j_sb_share',
      '',
      '',
    );
    expect(sharePage.data.templateName).toBe('赛事纯享解说 (16:9)');
    expect(sharePage.data.clips).toEqual([
      { id: 'c1', label: 'SSOT极限断大', timeRange: '2:00 - 2:15' },
      { id: 'c2', label: '千里支援', timeRange: '5:00 - 5:15' },
    ]);
  });

  it('wires showCallout switch into Studio estimate, single/batch submit, and presets', async () => {
    const estimatePayloads: Array<Record<string, unknown>> = [];
    const batchEstimatePayloads: Array<Record<string, unknown>> = [];
    const createJobPayloads: Array<Record<string, unknown>> = [];
    const createBatchPayloads: Array<Record<string, unknown>> = [];
    const createPresetPayloads: Array<Record<string, unknown>> = [];

    const presetNoCallout: CreatorPreset = {
      preset_id: 'pr_mp_callout_off',
      user_id: 'u_mp_stageb',
      name: '关闭解说条预设',
      template_ids: ['cinema-combat-16x9'],
      quality: 'social',
      bgm: '',
      watermark: null,
      show_callout: false,
      custom_tag: '',
      is_default: false,
      created_at: '2026-12-24T00:00:00Z',
      updated_at: '2026-12-24T00:00:00Z',
    };

    const { adapter } = createHarnessAdapter((opts) => {
      const body = (opts.data || {}) as Record<string, unknown>;
      if (opts.url.endsWith('/api/billing/estimate') && opts.method === 'POST') {
        estimatePayloads.push(body);
        return {
          statusCode: 200,
          data: {
            allowed: true,
            plan_used: 'credits',
            billing_mode: 'credits',
            priority: 1,
            cost_credits: 10,
            effective_quality: 'social',
            effective_watermark: true,
            has_master_tape: false,
            breakdown: [],
            available_credits: 100,
            sub_quota_remaining: 0,
          },
          header: {},
        };
      }
      if (opts.url.endsWith('/api/jobs/batch/estimate') && opts.method === 'POST') {
        batchEstimatePayloads.push(body);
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
      if (opts.url.endsWith('/api/jobs') && opts.method === 'POST') {
        createJobPayloads.push(body);
        return {
          statusCode: 201,
          data: { job_id: 'j_mp_1', status: 'analyzing', template_id: 'cinema-combat-16x9' },
          header: {},
        };
      }
      if (opts.url.endsWith('/api/jobs/batch') && opts.method === 'POST') {
        createBatchPayloads.push(body);
        return {
          statusCode: 201,
          data: {
            batch_id: 'b_mp_1',
            total_cost_credits: 13,
            jobs: [
              { job_id: 'j_mp_b1', status: 'analyzing', template_id: 'cinema-combat-16x9' },
              { job_id: 'j_mp_b2', status: 'analyzing', template_id: 'combat-rush-9x16' },
            ],
          },
          header: {},
        };
      }
      if (opts.url.endsWith('/api/me/presets') && opts.method === 'POST') {
        createPresetPayloads.push(body);
        return {
          statusCode: 201,
          data: {
            ...presetNoCallout,
            preset_id: 'pr_mp_saved',
            name: String(body.name || ''),
            show_callout: body.show_callout as boolean,
          },
          header: {},
        };
      }
      if (opts.url.endsWith('/api/auth/me')) {
        return { statusCode: 200, data: makeAuthMe(), header: {} };
      }
      if (opts.url.includes('/api/me/watch/alerts')) {
        return { statusCode: 200, data: { items: [], unread_count: 0 }, header: {} };
      }
      return { statusCode: 200, data: { ok: true }, header: {} };
    });

    const studio = await loadPageInstance('../miniprogram/pages/studio/index.ts');
    const { setDefaultAdapter: setFreshAdapter } = await import('../miniprogram/services/wx_adapter');
    setFreshAdapter(adapter);

    expect(studio.data.showCallout).toBe(true);

    studio.setData({
      me: makeAuthMe(),
      authenticated: true,
      templates: TEMPLATES,
      selectedTemplateId: 'cinema-combat-16x9',
      steam32Input: '170896543',
      selectedMatchId: 9096739299,
      presets: [presetNoCallout],
    });

    // Default showCallout: true sent to estimate & createJob
    await (studio.refreshEstimate as () => Promise<void>)();
    expect(estimatePayloads.at(-1)?.show_callout).toBe(true);

    await (studio.handleSubmitJob as () => Promise<void>)();
    expect(createJobPayloads.at(-1)?.show_callout).toBe(true);

    // Toggle off -> sends show_callout: false to estimate, createPreset, and batch submit
    (studio.onToggleShowCallout as (e: unknown) => void)({ detail: { value: false } });
    expect(studio.data.showCallout).toBe(false);
    await (studio.refreshEstimate as () => Promise<void>)();
    expect(estimatePayloads.at(-1)?.show_callout).toBe(false);

    studio.setData({ presetNameInput: '无解说预设' });
    await (studio.handleSaveCurrentPreset as () => Promise<void>)();
    expect(createPresetPayloads.at(-1)?.show_callout).toBe(false);

    // Dual export carries show_callout: false into batch estimate & createBatchJobs
    (studio.onToggleDualExport as (e: unknown) => void)({ detail: { value: true } });
    await (studio.refreshEstimate as () => Promise<void>)();
    expect(batchEstimatePayloads.at(-1)?.show_callout).toBe(false);

    await (studio.handleSubmitJob as () => Promise<void>)();
    expect(createBatchPayloads.at(-1)?.show_callout).toBe(false);

    // Toggle back to true, then apply preset with show_callout: false
    (studio.onToggleShowCallout as (e: unknown) => void)({ detail: { value: true } });
    expect(studio.data.showCallout).toBe(true);
    (studio.onApplyPreset as (e: unknown) => void)({
      currentTarget: { dataset: { presetId: 'pr_mp_callout_off' } },
    });
    expect(studio.data.showCallout).toBe(false);
  });
});

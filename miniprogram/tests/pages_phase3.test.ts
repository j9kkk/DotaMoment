import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { DotaMomentGlobalData } from '../miniprogram/app';
import type {
  AuthMeResponse,
  CreatorPreset,
  Job,
  Order,
  PricingSummary,
  PublishKitResponse,
  Template,
  User,
} from '../miniprogram/types/api';
import { resetAuthManagerState } from '../miniprogram/services/auth';
import { STORAGE_KEYS } from '../miniprogram/services/config';
import {
  setDefaultAdapter,
  type WxAdapter,
  type WxRequestOptions,
  type WxRequestResponse,
  type WxShowModalOptions,
} from '../miniprogram/services/wx_adapter';

type AnyPageDef = Record<string, unknown> & { data?: Record<string, unknown> };

interface TestPageInstance {
  data: Record<string, unknown>;
  setData(partial: Record<string, unknown>, cb?: () => void): void;
  [key: string]: unknown;
}

const MOCK_USER: User = {
  user_id: 'u_mp_300',
  email: 'phase3@dota.test',
  wechat_bound: true,
  role: 'user',
  nickname: '卡尔高光王',
  steam32_id: 139876032,
  referral_code: 'REF300',
  referred_by: '',
  status: 'active',
  created_at: '2026-12-20T10:00:00Z',
  updated_at: '2026-12-20T10:00:00Z',
};

const TEMPLATES: Template[] = [
  {
    id: 'esports-clean-16x9',
    name: '电竞简洁风 (16:9)',
    description: '横屏模板',
    aspect: '16:9',
    width: 1920,
    height: 1080,
    fps: 60,
    is_default: true,
  },
  {
    id: 'douyin-headline-9x16',
    name: '抖音标题风 (9:16)',
    description: '竖屏模板',
    aspect: '9:16',
    width: 1080,
    height: 1920,
    fps: 60,
    is_default: false,
  },
];

const PRICING: PricingSummary = {
  base_render_credits: 10,
  master_reuse_credits: 3,
  premium_template_credits: 5,
  quality_high_credits: 5,
  no_watermark_credits: 3,
  custom_tag_credits: 2,
  custom_clips_credits: 5,
  signup_bonus_credits: 20,
  referral_inviter_credits: 20,
  referral_invitee_credits: 10,
  premium_template_ids: ['cinema-combat-16x9'],
};

function makeAuthMe(overrides: Partial<AuthMeResponse> = {}): AuthMeResponse {
  return {
    auth_enabled: true,
    authenticated: true,
    is_guest: false,
    guest_id: '',
    user: MOCK_USER,
    balance: 100,
    frozen: 10,
    unlimited_credits: false,
    subscription: null,
    guest_quota: { day: '2026-12-24', used: 0, limit: 1, remaining: 1 },
    features: {
      email_auth_enabled: true,
      dev_login_enabled: false,
      wechat_web_enabled: false,
      wechat_mp_enabled: true,
      payment_provider: 'sandbox',
      watcher_enabled: true,
    },
    ...overrides,
  };
}

function createHarnessAdapter(
  requestHandler: (
    opts: WxRequestOptions,
  ) => Promise<WxRequestResponse<unknown>> | WxRequestResponse<unknown>,
  initialStorage: Record<string, string> = {
    [STORAGE_KEYS.API_BASE_URL]: 'https://api.dotamoment.test',
    [STORAGE_KEYS.TOKEN]: 'tok_p3',
  },
) {
  const store = new Map<string, string>(Object.entries(initialStorage));
  const requestSpy = vi.fn(
    async <T>(opts: WxRequestOptions) => (await requestHandler(opts)) as WxRequestResponse<T>,
  );
  const showModalSpy = vi.fn(async (_opts: WxShowModalOptions) => ({ confirm: true, cancel: false }));
  const showToastSpy = vi.fn(async () => undefined);
  const showLoadingSpy = vi.fn(async () => undefined);
  const hideLoadingSpy = vi.fn();
  const downloadFileSpy = vi.fn(async () => ({ tempFilePath: '/tmp/cover.jpg', statusCode: 200 }));
  const saveImageSpy = vi.fn(async () => undefined);
  const saveVideoSpy = vi.fn(async () => undefined);

  const adapter: WxAdapter = {
    request: requestSpy as WxAdapter['request'],
    login: vi.fn(async () => ({ code: 'wx_code_p3' })),
    downloadFile: downloadFileSpy,
    saveVideoToPhotosAlbum: saveVideoSpy,
    saveImageToPhotosAlbum: saveImageSpy,
    requestPayment: vi.fn(async () => undefined),
    requestSubscribeMessage: vi.fn(async () => ({})),
    showModal: showModalSpy,
    showToast: showToastSpy,
    showLoading: showLoadingSpy,
    hideLoading: hideLoadingSpy,
    openSetting: vi.fn(async () => ({ authSetting: { 'scope.writePhotosAlbum': true } })),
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

  return {
    adapter,
    store,
    requestSpy,
    showModalSpy,
    showToastSpy,
    showLoadingSpy,
    hideLoadingSpy,
    downloadFileSpy,
    saveImageSpy,
  };
}

async function loadPageInstance(modulePath: string): Promise<TestPageInstance> {
  let capturedDef: AnyPageDef | null = null;
  (globalThis as Record<string, unknown>).Page = (def: AnyPageDef) => {
    capturedDef = def;
  };
  vi.resetModules();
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

describe('Phase 3 MiniProgram upgrades', () => {
  let globalData: DotaMomentGlobalData;
  let switchTabSpy: ReturnType<typeof vi.fn>;
  let navigateToSpy: ReturnType<typeof vi.fn>;

  beforeEach(() => {
    resetAuthManagerState();
    globalData = {
      me: null,
      pendingRefCode: '',
      pendingRefDirty: false,
      pendingTemplateId: '',
      pendingSteam32: '',
      sessionKey: 'sess_p3',
      loginPromise: null,
    };
    switchTabSpy = vi.fn();
    navigateToSpy = vi.fn();

    (globalThis as Record<string, unknown>).getApp = () => ({ globalData });
    (globalThis as Record<string, unknown>).wx = {
      switchTab: switchTabSpy,
      navigateTo: navigateToSpy,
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

  describe('Upgrade 1: Billing pricing summary, pending order sync/cancel, natural ledger, and non-wechat login guard', () => {
    it('loads pricing summary, renders natural ledger semantics, and syncs/cancels pending orders', async () => {
      let orderState: Order[] = [
        {
          order_no: 'ORD_SYNC_1',
          user_id: 'u_mp_300',
          sku: 'credits_100',
          title: '100 积分包',
          amount_fen: 1990,
          currency: 'CNY',
          channel: 'jsapi',
          provider: 'wechat_v3',
          status: 'pending',
          expires_at: '2026-12-24T15:00:00Z',
          created_at: '2026-12-24T14:00:00Z',
          updated_at: '2026-12-24T14:00:00Z',
        },
        {
          order_no: 'ORD_CANCEL_2',
          user_id: 'u_mp_300',
          sku: 'creator_monthly',
          title: '创作者月卡',
          amount_fen: 2900,
          currency: 'CNY',
          channel: 'sandbox',
          provider: 'sandbox',
          status: 'pending',
          expires_at: '2026-12-24T15:00:00Z',
          created_at: '2026-12-24T14:05:00Z',
          updated_at: '2026-12-24T14:05:00Z',
        },
      ];

      let syncCalled = 0;
      let cancelCalled = 0;

      const { adapter, showModalSpy } = createHarnessAdapter((opts) => {
        if (opts.url.endsWith('/api/auth/me')) {
          return { statusCode: 200, data: makeAuthMe(), header: {} };
        }
        if (opts.url.endsWith('/api/billing/plans')) {
          return { statusCode: 200, data: { plans: [], pricing: PRICING }, header: {} };
        }
        if (opts.url.endsWith('/api/billing/balance')) {
          return {
            statusCode: 200,
            data: {
              user_id: 'u_mp_300',
              balance: 100,
              frozen: 10,
              total_earned: 120,
              total_spent: 10,
              subscription: null,
            },
            header: {},
          };
        }
        if (opts.url.includes('/api/billing/ledger')) {
          return {
            statusCode: 200,
            data: {
              items: [
                {
                  id: 1,
                  user_id: 'u_mp_300',
                  kind: 'settle',
                  delta_balance: 0,
                  delta_frozen: -10,
                  balance_after: 90,
                  frozen_after: 0,
                  created_at: '2026-12-24T12:00:00Z',
                },
                {
                  id: 2,
                  user_id: 'u_mp_300',
                  kind: 'freeze',
                  delta_balance: -10,
                  delta_frozen: 10,
                  balance_after: 90,
                  frozen_after: 10,
                  created_at: '2026-12-24T11:55:00Z',
                },
              ],
              total: 2,
              limit: 30,
              offset: 0,
            },
            header: {},
          };
        }
        if (opts.url.includes('/api/billing/orders?limit=')) {
          return { statusCode: 200, data: { items: orderState, total: orderState.length }, header: {} };
        }
        if (opts.url.endsWith('/api/billing/orders/ORD_SYNC_1?sync=1')) {
          syncCalled += 1;
          orderState = orderState.map((o) =>
            o.order_no === 'ORD_SYNC_1' ? { ...o, status: 'paid' } : o,
          );
          return {
            statusCode: 200,
            data: { order: orderState[0] },
            header: {},
          };
        }
        if (opts.url.endsWith('/api/billing/orders/ORD_CANCEL_2/cancel') && opts.method === 'POST') {
          cancelCalled += 1;
          orderState = orderState.map((o) =>
            o.order_no === 'ORD_CANCEL_2' ? { ...o, status: 'closed' } : o,
          );
          return {
            statusCode: 200,
            data: { ok: true, order: orderState[1] },
            header: {},
          };
        }
        if (opts.url.endsWith('/api/me/watch')) {
          return {
            statusCode: 200,
            data: {
              watch: null,
              eligible: false,
              unread_count: 0,
              watcher_enabled: true,
              bound_steam32_id: 139876032,
            },
            header: {},
          };
        }
        return { statusCode: 200, data: { ok: true }, header: {} };
      });

      const billing = await loadPageInstance('../miniprogram/pages/billing/index.ts');
      const { setDefaultAdapter: setFreshAdapter } = await import('../miniprogram/services/wx_adapter');
      setFreshAdapter(adapter);

      await (billing.loadAll as (force?: boolean) => Promise<void>)(true);

      // Transparent pricing items populated from getBillingPlans().pricing
      const pricingItems = billing.data.pricingItems as Array<{ label: string; value: string }>;
      expect(pricingItems.length).toBeGreaterThanOrEqual(5);
      expect(pricingItems[0]).toEqual({ label: '基础高光出片', value: '10 积分/次' });

      // Natural ledger semantics: settle is NOT green +0, freeze is warn
      const ledger = billing.data.ledger as Array<Record<string, unknown>>;
      expect(ledger[0].displayTitle).toBe('渲染结算');
      expect(ledger[0].deltaText).toBe('核销 10');
      expect(ledger[0].deltaTone).toBe('muted');
      expect(ledger[1].displayTitle).toBe('预扣冻结');
      expect(ledger[1].deltaText).toBe('冻结 10');
      expect(ledger[1].deltaTone).toBe('warn');

      // Pending order sync
      await (billing.handleSyncOrder as (e: unknown) => Promise<void>)({
        currentTarget: { dataset: { orderNo: 'ORD_SYNC_1' } },
      });
      expect(syncCalled).toBe(1);
      expect((billing.data.orders as Array<Record<string, unknown>>)[0].status).toBe('paid');
      expect((billing.data.orders as Array<Record<string, unknown>>)[0].isPending).toBe(false);

      // Pending order cancel with confirmation
      showModalSpy.mockResolvedValueOnce({ confirm: true, cancel: false });
      await (billing.handleCancelOrder as (e: unknown) => Promise<void>)({
        currentTarget: { dataset: { orderNo: 'ORD_CANCEL_2' } },
      });
      expect(cancelCalled).toBe(1);
      expect((billing.data.orders as Array<Record<string, unknown>>)[1].status).toBe('closed');
      expect((billing.data.orders as Array<Record<string, unknown>>)[1].isPending).toBe(false);
    });

    it('guides user to email login instead of silent no-op when !wechat_mp_enabled && !dev_login_enabled', async () => {
      const { adapter, showToastSpy } = createHarnessAdapter((opts) => {
        if (opts.url.endsWith('/api/auth/me')) {
          return {
            statusCode: 200,
            data: makeAuthMe({
              authenticated: false,
              is_guest: true,
              user: null,
              features: {
                email_auth_enabled: true,
                dev_login_enabled: false,
                wechat_web_enabled: false,
                wechat_mp_enabled: false,
                payment_provider: 'sandbox',
              },
            }),
            header: {},
          };
        }
        if (opts.url.endsWith('/api/billing/plans')) {
          return { statusCode: 200, data: { plans: [], pricing: PRICING }, header: {} };
        }
        return { statusCode: 200, data: {}, header: {} };
      });

      const billing = await loadPageInstance('../miniprogram/pages/billing/index.ts');
      const { setDefaultAdapter: setFreshAdapter } = await import('../miniprogram/services/wx_adapter');
      setFreshAdapter(adapter);

      await (billing.loadAll as (force?: boolean) => Promise<void>)(true);
      expect(billing.data.wechatMpEnabled).toBe(false);
      expect(billing.data.canDevLoginFallback).toBe(false);
      expect(billing.data.emailFormExpanded).toBe(false);

      // Clicking open email login expands email form
      (billing.handleOpenEmailLogin as () => void)();
      expect(billing.data.emailFormExpanded).toBe(true);

      // Even if handleRetryLogin is invoked directly, it guides to email form rather than silently doing nothing
      billing.setData({ emailFormExpanded: false });
      await (billing.handleRetryLogin as () => Promise<void>)();
      expect(billing.data.emailFormExpanded).toBe(true);
      expect(showToastSpy).toHaveBeenCalledWith(
        expect.objectContaining({ title: expect.stringContaining('邮箱') }),
      );
    });
  });

  describe('Upgrade 2: Watcher config card on Billing & Creator Presets bar on Studio', () => {
    it('loads Watcher config, enforces disabled reasons, updates settings, and runs checkWatchNow', async () => {
      let watcherServiceEnabled = false;
      let savedWatch: Record<string, unknown> | null = null;
      let checkNowCalls = 0;

      const { adapter, requestSpy, showToastSpy } = createHarnessAdapter((opts) => {
        if (opts.url.endsWith('/api/auth/me')) {
          return { statusCode: 200, data: makeAuthMe(), header: {} };
        }
        if (opts.url.endsWith('/api/billing/plans')) {
          return { statusCode: 200, data: { plans: [], pricing: PRICING }, header: {} };
        }
        if (opts.url.endsWith('/api/billing/balance')) {
          return {
            statusCode: 200,
            data: { user_id: 'u_mp_300', balance: 100, frozen: 0, total_earned: 100, total_spent: 0, subscription: null },
            header: {},
          };
        }
        if (opts.url.endsWith('/api/me/watch') && opts.method === 'GET') {
          return {
            statusCode: 200,
            data: {
              watch: savedWatch,
              eligible: true,
              unread_count: savedWatch ? 1 : 0,
              watcher_enabled: watcherServiceEnabled,
              bound_steam32_id: 139876032,
            },
            header: {},
          };
        }
        if (opts.url.endsWith('/api/me/watch') && opts.method === 'PUT') {
          const body = opts.data as { steam32_id: number; enabled: boolean; min_kills: number };
          savedWatch = {
            user_id: 'u_mp_300',
            steam32_id: body.steam32_id,
            enabled: body.enabled,
            min_kills: body.min_kills,
            notify_wechat: false,
            last_seen_match_id: 0,
            last_checked_at: '2026-12-24T12:30:00Z',
            created_at: '2026-12-24T12:00:00Z',
            updated_at: '2026-12-24T12:30:00Z',
          };
          return {
            statusCode: 200,
            data: { ok: true, eligible: true, watch: savedWatch },
            header: {},
          };
        }
        if (opts.url.endsWith('/api/me/watch/check-now') && opts.method === 'POST') {
          checkNowCalls += 1;
          return {
            statusCode: 200,
            data: {
              ok: true,
              checked_matches: 8,
              new_alerts: [
                {
                  alert_id: 99,
                  user_id: 'u_mp_300',
                  match_id: 888999,
                  steam32_id: 139876032,
                  hero_cn: '影魔',
                  kills: 16,
                  deaths: 1,
                  assists: 10,
                  win: true,
                  reason: '单场 16 杀高光对局',
                  status: 'unread',
                  created_at: '2026-12-24T12:31:00Z',
                },
              ],
              unread_count: 1,
            },
            header: {},
          };
        }
        return { statusCode: 200, data: { items: [], total: 0 }, header: {} };
      });

      const billing = await loadPageInstance('../miniprogram/pages/billing/index.ts');
      const { setDefaultAdapter: setFreshAdapter } = await import('../miniprogram/services/wx_adapter');
      setFreshAdapter(adapter);

      // 1) When watcher_enabled === false, toggling ON is rejected with clear message
      await (billing.loadAll as (force?: boolean) => Promise<void>)(true);
      expect(billing.data.watcherServiceEnabled).toBe(false);
      expect(String(billing.data.watchDisabledReason)).toContain('未开启赛后自动监测');

      (billing.onWatchEnabledChange as (e: unknown) => void)({ detail: { value: true } });
      expect(billing.data.watchEnabled).toBe(false);
      expect(showToastSpy).toHaveBeenCalled();

      // 2) When watcher_enabled === true + eligible + bound steam32 -> can configure, save, and check now
      watcherServiceEnabled = true;
      await (billing.loadAll as (force?: boolean) => Promise<void>)(true);
      expect(billing.data.watchDisabledReason).toBe('');

      (billing.onWatchEnabledChange as (e: unknown) => void)({ detail: { value: true } });
      (billing.onSelectWatchMinKills as (e: unknown) => void)({
        currentTarget: { dataset: { kills: 12 } },
      });
      (billing.onStepWatchMinKills as (e: unknown) => void)({
        currentTarget: { dataset: { delta: 1 } },
      });
      expect(billing.data.watchMinKills).toBe(13);

      await (billing.handleSaveWatchConfig as () => Promise<void>)();
      expect(billing.data.watchConfigured).toBe(true);
      expect(billing.data.watchSavedEnabled).toBe(true);
      const putCall = requestSpy.mock.calls.find(
        (c) => c[0].url.endsWith('/api/me/watch') && c[0].method === 'PUT',
      );
      expect(putCall?.[0].data).toEqual({
        steam32_id: 139876032,
        enabled: true,
        min_kills: 13,
      });

      await (billing.handleCheckWatchNow as () => Promise<void>)();
      expect(checkNowCalls).toBe(1);
      expect(billing.data.watchUnreadCount).toBe(1);
      expect(String(billing.data.watchCheckResultText)).toContain('发现 1 场新局高光');
    });

    it('loads, applies, creates, and deletes Creator Presets in Studio', async () => {
      let presetsStore: CreatorPreset[] = [
        {
          preset_id: 'pr_dual',
          user_id: 'u_mp_300',
          name: '横竖双出原画',
          template_ids: ['esports-clean-16x9', 'douyin-headline-9x16'],
          quality: 'high',
          bgm: 'edm',
          watermark: false,
          custom_tag: '绝活影魔',
          is_default: false,
          created_at: '2026-12-24T00:00:00Z',
          updated_at: '2026-12-24T00:00:00Z',
        },
      ];

      const { adapter, showModalSpy } = createHarnessAdapter((opts) => {
        if (opts.url.endsWith('/api/me/presets') && opts.method === 'GET') {
          return { statusCode: 200, data: { items: presetsStore, max_presets: 10 }, header: {} };
        }
        if (opts.url.endsWith('/api/me/presets') && opts.method === 'POST') {
          const body = opts.data as Record<string, unknown>;
          const created: CreatorPreset = {
            preset_id: 'pr_new_2',
            user_id: 'u_mp_300',
            name: String(body.name),
            template_ids: body.template_ids as string[],
            quality: String(body.quality || 'social'),
            bgm: String(body.bgm || ''),
            watermark: (body.watermark as boolean | null) ?? null,
            custom_tag: String(body.custom_tag || ''),
            is_default: false,
            created_at: '2026-12-24T12:00:00Z',
            updated_at: '2026-12-24T12:00:00Z',
          };
          presetsStore = [created, ...presetsStore];
          return { statusCode: 201, data: created, header: {} };
        }
        if (opts.url.endsWith('/api/me/presets/pr_new_2') && opts.method === 'DELETE') {
          presetsStore = presetsStore.filter((p) => p.preset_id !== 'pr_new_2');
          return { statusCode: 200, data: { ok: true, preset_id: 'pr_new_2' }, header: {} };
        }
        if (opts.url.endsWith('/api/jobs/batch/estimate') || opts.url.endsWith('/api/billing/estimate')) {
          return {
            statusCode: 200,
            data: {
              allowed: true,
              total_cost_credits: 13,
              cost_credits: 10,
              billing_mode: 'credits',
              plan_used: 'credits',
              priority: 1,
              effective_quality: 'high',
              effective_watermark: false,
              has_master_tape: false,
              breakdown: [],
              available_credits: 100,
              sub_quota_remaining: 0,
              items: [],
            },
            header: {},
          };
        }
        return { statusCode: 200, data: { ok: true }, header: {} };
      });

      const studio = await loadPageInstance('../miniprogram/pages/studio/index.ts');
      const { setDefaultAdapter: setFreshAdapter } = await import('../miniprogram/services/wx_adapter');
      setFreshAdapter(adapter);

      studio.setData({
        me: makeAuthMe(),
        authenticated: true,
        templates: TEMPLATES,
        selectedTemplateId: 'esports-clean-16x9',
      });

      await (studio.loadPresets as () => Promise<void>)();
      expect((studio.data.presets as CreatorPreset[]).length).toBe(1);

      // Apply preset -> updates dualExport, quality, bgm, removeWatermark, customTag
      (studio.onApplyPreset as (e: unknown) => void)({
        currentTarget: { dataset: { presetId: 'pr_dual' } },
      });
      expect(studio.data.dualExport).toBe(true);
      expect(studio.data.quality).toBe('high');
      expect(studio.data.bgm).toBe('edm');
      expect(studio.data.removeWatermark).toBe(true);
      expect(studio.data.customTag).toBe('绝活影魔');
      expect(studio.data.activePresetId).toBe('pr_dual');

      // Save current params as a new preset
      (studio.onToggleSavePresetForm as () => void)();
      expect(studio.data.savePresetFormVisible).toBe(true);
      (studio.onPresetNameInput as (e: unknown) => void)({ detail: { value: '我的新预设' } });
      await (studio.handleSaveCurrentPreset as () => Promise<void>)();
      expect((studio.data.presets as CreatorPreset[]).some((p) => p.preset_id === 'pr_new_2')).toBe(
        true,
      );
      expect(studio.data.savePresetFormVisible).toBe(false);

      // Delete preset with modal confirmation
      showModalSpy.mockResolvedValueOnce({ confirm: true, cancel: false });
      await (studio.handleDeletePreset as (e: unknown) => Promise<void>)({
        currentTarget: { dataset: { presetId: 'pr_new_2' } },
      });
      expect((studio.data.presets as CreatorPreset[]).some((p) => p.preset_id === 'pr_new_2')).toBe(
        false,
      );
    });
  });

  describe('Upgrade 3: PublishKit cover save & WeChat sharing hooks across pages', () => {
    it('saves PublishKit cover image to album and exposes share hooks on Share, Studio, Jobs, and Guide', async () => {
      const kitPayload: PublishKitResponse = {
        job_id: 'j_kit_1',
        match_id: 900123,
        hero_cn: '影魔',
        kda: '18/2/9',
        top_highlight_cn: '五杀暴走',
        cover_url: '/api/jobs/j_kit_1/cover',
        poster_url: '/api/jobs/j_kit_1/poster',
        share_url: 'https://dotamoment.test/share/j_kit_1',
        jianying_eligible: true,
        jianying_draft_url: '/api/jobs/j_kit_1/jianying-draft',
        platforms: {
          douyin: {
            platform: 'douyin',
            platform_name: '抖音',
            title: '影魔五杀',
            description: '极致拉满',
            hashtags: ['#Dota2'],
            full_text: '影魔五杀\n\n极致拉满\n\n#Dota2',
          },
          bilibili: {
            platform: 'bilibili',
            platform_name: 'B站',
            title: 'B站影魔',
            description: '高能回放',
            hashtags: ['#Dota2'],
            full_text: 'B站影魔',
          },
          wechat: {
            platform: 'wechat',
            platform_name: '微信',
            title: '微信影魔',
            description: '开黑集锦',
            hashtags: ['#Dota2'],
            full_text: '微信影魔',
          },
        },
      };

      const doneJob: Job = {
        job_id: 'j_kit_1',
        match_id: 900123,
        steam32_id: 139876032,
        template_id: 'douyin-headline-9x16',
        priority: 1,
        queue_position: 0,
        status: 'done',
        stage: 'rendered',
        progress: 100,
        share_token: 'st_kit_1',
        cover_url: '/api/jobs/j_kit_1/cover',
        poster_url: '/api/jobs/j_kit_1/poster',
        video_url: '/api/jobs/j_kit_1/video',
        highlights: {
          match_id: 900123,
          steam32_id: 139876032,
          player_slot: 0,
          hero_name: 'npc_dota_hero_nevermore',
          hero_cn: '影魔',
          kills: 18,
          deaths: 2,
          assists: 9,
          tick_rate: 30,
          replay_url: '',
          clips: [],
        },
        created_at: '2026-12-24T00:00:00Z',
        updated_at: '2026-12-24T00:02:00Z',
      };

      const { adapter, saveImageSpy, downloadFileSpy } = createHarnessAdapter((opts) => {
        if (opts.url.includes('/api/jobs?limit=')) {
          return { statusCode: 200, data: [doneJob], header: {} };
        }
        if (opts.url.includes('/api/jobs/j_kit_1/publish-kit')) {
          return { statusCode: 200, data: kitPayload, header: {} };
        }
        if (opts.url.includes('/api/jobs/j_kit_1')) {
          return { statusCode: 200, data: doneJob, header: {} };
        }
        return { statusCode: 200, data: { ok: true }, header: {} };
      });

      globalData.me = makeAuthMe();

      // 1) Jobs PublishKit save cover + onShareAppMessage
      const jobsPage = await loadPageInstance('../miniprogram/pages/jobs/index.ts');
      const { setDefaultAdapter: setJobsAdapter } = await import('../miniprogram/services/wx_adapter');
      setJobsAdapter(adapter);

      await (jobsPage.loadJobs as () => Promise<void>)();
      await (jobsPage.handleOpenPublishKit as (e: unknown) => Promise<void>)({
        currentTarget: { dataset: { jobId: 'j_kit_1' } },
      });
      expect(jobsPage.data.kitVisible).toBe(true);
      expect(jobsPage.data.kitCoverRawUrl).toBe('/api/jobs/j_kit_1/cover');

      await (jobsPage.handleSaveKitCover as () => Promise<void>)();
      expect(downloadFileSpy).toHaveBeenCalledWith(
        expect.objectContaining({
          url: 'https://api.dotamoment.test/api/jobs/j_kit_1/cover?share_token=st_kit_1',
        }),
      );
      expect(saveImageSpy).toHaveBeenCalledWith('/tmp/cover.jpg');

      const jobsShare = (jobsPage.onShareAppMessage as () => { title: string; path: string })();
      expect(jobsShare.path).toBe('/pages/studio/index?ref=REF300');

      // 2) Share page onShareTimeline
      const sharePage = await loadPageInstance('../miniprogram/pages/share/index.ts');
      const { setDefaultAdapter: setShareAdapter } = await import('../miniprogram/services/wx_adapter');
      setShareAdapter(adapter);

      await (sharePage.loadSharedJob as (id: string, tok: string, ref: string) => Promise<void>)(
        'j_kit_1',
        'st_kit_1',
        '',
      );
      const timeline = (
        sharePage.onShareTimeline as () => { title: string; query: string; imageUrl?: string }
      )();
      expect(timeline.title).toContain('影魔 18/2/9');
      expect(timeline.query).toBe('id=j_kit_1&t=st_kit_1&ref=REF300');
      expect(timeline.imageUrl).toContain('/api/jobs/j_kit_1/poster');

      // 3) Studio page onShareAppMessage
      const studioPage = await loadPageInstance('../miniprogram/pages/studio/index.ts');
      studioPage.setData({ me: makeAuthMe() });
      const studioShare = (studioPage.onShareAppMessage as () => { title: string; path: string })();
      expect(studioShare.path).toBe('/pages/studio/index?ref=REF300');

      // 4) Guide page onShareAppMessage
      const guidePage = await loadPageInstance('../miniprogram/pages/guide/index.ts');
      const guideShare = (guidePage.onShareAppMessage as () => { title: string; path: string })();
      expect(guideShare.path).toBe('/pages/guide/index');
      expect(guideShare.title).toContain('Steam32');
    });
  });
});

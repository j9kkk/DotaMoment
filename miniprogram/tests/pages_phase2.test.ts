import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { DotaMomentGlobalData } from '../miniprogram/app';
import type { AuthMeResponse, Job, RecentMatch, Template, User } from '../miniprogram/types/api';
import { resetAuthManagerState } from '../miniprogram/services/auth';
import { STORAGE_KEYS } from '../miniprogram/services/config';
import { seedRuntimeMetadataForModule } from './setup';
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
  user_id: 'u_mp_200',
  email: 'creator@dota.test',
  wechat_bound: true,
  role: 'user',
  nickname: '拉比克绝活哥',
  steam32_id: 139876032,
  referral_code: 'REF200',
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
    default_bgm: 'epic',
    is_premium: false,
    extra_credits: 0,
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
    default_bgm: 'edm',
    is_premium: true,
    extra_credits: 5,
  },
];

function makeAuthMe(overrides: Partial<AuthMeResponse> = {}): AuthMeResponse {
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
      email_auth_enabled: true,
      dev_login_enabled: false,
      wechat_web_enabled: false,
      wechat_mp_enabled: true,
      payment_provider: 'sandbox',
      notify_provider: 'wechat',
      subscribe_template_id: 'tpl_real_job_done',
      storage_backend: 'local',
      outputs_ttl_days: 7,
      clips_ttl_days: 3,
    },
    ...overrides,
  };
}

function makeMatches(count: number, allExpired = false, baseMatchId = 900000): RecentMatch[] {
  return Array.from({ length: count }, (_, idx) => ({
    match_id: baseMatchId + idx,
    hero_id: 11,
    hero_cn: `英雄${idx + 1}`,
    win: idx % 2 === 0,
    kills: 12,
    deaths: 3,
    assists: 8,
    duration: 2100,
    start_time: 1734600000 - idx * 3600,
    game_mode: 22,
    lobby_type: 7,
    replay_expired: allExpired,
  }));
}

function createHarnessAdapter(
  requestHandler: (
    opts: WxRequestOptions,
  ) => Promise<WxRequestResponse<unknown>> | WxRequestResponse<unknown>,
  initialStorage: Record<string, string> = {
    [STORAGE_KEYS.API_BASE_URL]: 'https://api.dotamoment.test',
    [STORAGE_KEYS.TOKEN]: 'tok_live',
  },
) {
  const store = new Map<string, string>(Object.entries(initialStorage));
  const requestSpy = vi.fn(async <T>(opts: WxRequestOptions) => (await requestHandler(opts)) as WxRequestResponse<T>);
  const loginSpy = vi.fn(async () => ({ code: 'wx_bind_code_1' }));
  const showModalSpy = vi.fn(async (_opts: WxShowModalOptions) => ({ confirm: true, cancel: false }));
  const showToastSpy = vi.fn(async () => undefined);
  const showLoadingSpy = vi.fn(async () => undefined);
  const hideLoadingSpy = vi.fn();
  const requestSubscribeMessageSpy = vi.fn(async (ids: string[]) =>
    Object.fromEntries(ids.map((id) => [id, 'accept'])),
  );
  const downloadFileSpy = vi.fn(async () => ({ tempFilePath: '/tmp/v.mp4', statusCode: 200 }));
  const saveVideoSpy = vi.fn(async () => undefined);

  const adapter: WxAdapter = {
    request: requestSpy as WxAdapter['request'],
    login: loginSpy,
    downloadFile: downloadFileSpy,
    saveVideoToPhotosAlbum: saveVideoSpy,
    requestPayment: vi.fn(async () => undefined),
    requestSubscribeMessage: requestSubscribeMessageSpy,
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
    loginSpy,
    showModalSpy,
    showToastSpy,
    showLoadingSpy,
    hideLoadingSpy,
    requestSubscribeMessageSpy,
    downloadFileSpy,
    saveVideoSpy,
  };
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

describe('Phase 2 MiniProgram upgrades', () => {
  let globalData: DotaMomentGlobalData;
  let switchTabSpy: ReturnType<typeof vi.fn>;
  let navigateToSpy: ReturnType<typeof vi.fn>;
  let stopPullDownRefreshSpy: ReturnType<typeof vi.fn>;

  beforeEach(() => {
    resetAuthManagerState();
    globalData = {
      me: null,
      pendingRefCode: '',
      pendingRefDirty: false,
      pendingTemplateId: '',
      pendingSteam32: '',
      sessionKey: 'sess_p2',
      loginPromise: null,
    };
    switchTabSpy = vi.fn();
    navigateToSpy = vi.fn();
    stopPullDownRefreshSpy = vi.fn();

    (globalThis as Record<string, unknown>).getApp = () => ({ globalData });
    (globalThis as Record<string, unknown>).wx = {
      switchTab: switchTabSpy,
      navigateTo: navigateToSpy,
      stopPullDownRefresh: stopPullDownRefreshSpy,
      showToast: vi.fn(),
    };
  });

  afterEach(() => {
    vi.useRealTimers();
    setDefaultAdapter(null);
    resetAuthManagerState();
    delete (globalThis as Record<string, unknown>).Page;
    delete (globalThis as Record<string, unknown>).getApp;
    delete (globalThis as Record<string, unknown>).wx;
  });

  describe('Upgrade 1: Billing cross-platform account unification & admin unlimited credits', () => {
    it('supports email login + auto bind-miniprogram, renders admin unlimited credits, and logs out cleanly', async () => {
      let boundNow = false;
      const adminWebUser: User = {
        ...MOCK_USER,
        user_id: 'u_admin_web',
        email: 'admin@dota.test',
        role: 'admin',
        nickname: '超级管理员',
        wechat_bound: false,
      };

      const { adapter, store, requestSpy, showModalSpy } = createHarnessAdapter((opts) => {
        if (opts.url.endsWith('/api/auth/login') && opts.method === 'POST') {
          return {
            statusCode: 200,
            data: { token: 'web_admin_tok', expires_at: '2026-12-31T00:00:00Z', user: adminWebUser },
            header: {},
          };
        }
        if (opts.url.endsWith('/api/me/wechat/bind-miniprogram') && opts.method === 'POST') {
          boundNow = true;
          return {
            statusCode: 200,
            data: { ok: true, user: { ...adminWebUser, wechat_bound: true } },
            header: {},
          };
        }
        if (opts.url.endsWith('/api/auth/me')) {
          return {
            statusCode: 200,
            data: makeAuthMe({
              authenticated: true,
              user: { ...adminWebUser, wechat_bound: boundNow },
              balance: 0,
              unlimited_credits: true,
            }),
            header: {},
          };
        }
        if (opts.url.endsWith('/api/billing/plans')) {
          return { statusCode: 200, data: { plans: [], pricing: {} }, header: {} };
        }
        if (opts.url.endsWith('/api/billing/balance')) {
          return {
            statusCode: 200,
            data: {
              user_id: 'u_admin_web',
              balance: 0,
              frozen: 0,
              unlimited_credits: true,
              total_earned: 0,
              total_spent: 0,
              subscription: null,
            },
            header: {},
          };
        }
        if (opts.url.endsWith('/api/auth/logout') && opts.method === 'POST') {
          return { statusCode: 200, data: { ok: true }, header: {} };
        }
        return { statusCode: 200, data: { items: [], total: 0 }, header: {} };
      });

      const billing = await loadPageInstance('../miniprogram/pages/billing/index.ts');
      const { setDefaultAdapter: setFreshAdapter } = await import('../miniprogram/services/wx_adapter');
      setFreshAdapter(adapter);

      billing.setData({
        emailInput: 'admin@dota.test',
        passwordInput: 'SuperSecret123',
        emailFormExpanded: true,
      });

      await (billing.handleEmailLoginAndBind as () => Promise<void>)();

      expect(store.get(STORAGE_KEYS.TOKEN)).toBe('web_admin_tok');
      expect(boundNow).toBe(true);
      expect(billing.data.authenticated).toBe(true);
      expect(billing.data.isAdmin).toBe(true);
      expect(billing.data.unlimitedCredits).toBe(true);
      expect((billing.data.user as User).wechat_bound).toBe(true);
      expect(billing.data.emailFormExpanded).toBe(false);
      expect(billing.data.passwordInput).toBe('');

      // Logout clears token, globalData.me, and billing page auth state without re-triggering wx.login
      showModalSpy.mockResolvedValueOnce({ confirm: true, cancel: false });
      const loginCallsBefore = requestSpy.mock.calls.filter((c) =>
        c[0].url.endsWith('/api/auth/wechat/miniprogram'),
      ).length;

      await (billing.handleLogout as () => Promise<void>)();

      expect(store.has(STORAGE_KEYS.TOKEN)).toBe(false);
      expect(globalData.me).toBeNull();
      expect(billing.data.authenticated).toBe(false);
      expect(billing.data.user).toBeNull();
      expect(billing.data.unlimitedCredits).toBe(false);
      const loginCallsAfter = requestSpy.mock.calls.filter((c) =>
        c[0].url.endsWith('/api/auth/wechat/miniprogram'),
      ).length;
      expect(loginCallsAfter).toBe(loginCallsBefore);
    });
  });

  describe('Upgrade 2: Studio debounce/seq guard, match-id bugfixes, match collapse & billing states', () => {
    it('debounces manualMatchId & customTag input by 300ms and clears selectedMatchId to 0 when emptied', async () => {
      vi.useFakeTimers();
      let estimateCalls = 0;

      const { adapter } = createHarnessAdapter((opts) => {
        if (opts.url.endsWith('/api/billing/estimate')) {
          estimateCalls += 1;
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
        return { statusCode: 200, data: { ok: true }, header: {} };
      });

      const studio = await loadPageInstance('../miniprogram/pages/studio/index.ts');
      const { setDefaultAdapter: setFreshAdapter } = await import('../miniprogram/services/wx_adapter');
      setFreshAdapter(adapter);

      studio.setData({ templates: TEMPLATES, selectedTemplateId: 'esports-clean-16x9' });

      (studio.onManualMatchIdInput as (e: unknown) => void)({ detail: { value: '7' } });
      (studio.onManualMatchIdInput as (e: unknown) => void)({ detail: { value: '78' } });
      (studio.onManualMatchIdInput as (e: unknown) => void)({ detail: { value: '789' } });
      expect(studio.data.selectedMatchId).toBe(789);
      expect(estimateCalls).toBe(0);

      // Clear input completely -> selectedMatchId MUST be 0 (no stale last digit!)
      (studio.onManualMatchIdInput as (e: unknown) => void)({ detail: { value: '' } });
      expect(studio.data.selectedMatchId).toBe(0);
      expect(studio.data.manualMatchId).toBe('');

      // Rapid custom tag typing also debounced
      (studio.onCustomTagInput as (e: unknown) => void)({ detail: { value: 'A' } });
      (studio.onCustomTagInput as (e: unknown) => void)({ detail: { value: 'AB' } });
      expect(estimateCalls).toBe(0);

      await vi.advanceTimersByTimeAsync(300);
      expect(estimateCalls).toBe(1);
    });

    it('discards out-of-order estimate responses via request sequence guard', async () => {
      let resolveFirst!: (v: WxRequestResponse<unknown>) => void;
      let resolveSecond!: (v: WxRequestResponse<unknown>) => void;
      let callCount = 0;

      const { adapter } = createHarnessAdapter((opts) => {
        if (opts.url.endsWith('/api/billing/estimate')) {
          callCount += 1;
          if (callCount === 1) {
            return new Promise((r) => {
              resolveFirst = r;
            });
          }
          return new Promise((r) => {
            resolveSecond = r;
          });
        }
        return { statusCode: 200, data: {}, header: {} };
      });

      const studio = await loadPageInstance('../miniprogram/pages/studio/index.ts');
      const { setDefaultAdapter: setFreshAdapter } = await import('../miniprogram/services/wx_adapter');
      setFreshAdapter(adapter);

      const p1 = (studio.refreshEstimate as () => Promise<void>)();
      const p2 = (studio.refreshEstimate as () => Promise<void>)();

      // Second request resolves FIRST with 20 credits
      resolveSecond({
        statusCode: 200,
        data: {
          allowed: true,
          plan_used: 'credits',
          billing_mode: 'credits',
          priority: 1,
          cost_credits: 20,
          effective_quality: 'high',
          effective_watermark: false,
          has_master_tape: false,
          breakdown: [{ code: 'high', label: '原画', credits: 20 }],
          available_credits: 100,
          sub_quota_remaining: 0,
        },
        header: {},
      });
      await p2;
      expect((studio.data.estimate as { cost_credits: number }).cost_credits).toBe(20);

      // First (stale) request resolves LATER with 5 credits -> MUST be ignored!
      resolveFirst({
        statusCode: 200,
        data: {
          allowed: true,
          plan_used: 'credits',
          billing_mode: 'credits',
          priority: 1,
          cost_credits: 5,
          effective_quality: 'social',
          effective_watermark: true,
          has_master_tape: false,
          breakdown: [{ code: 'base', label: '基础', credits: 5 }],
          available_credits: 100,
          sub_quota_remaining: 0,
        },
        header: {},
      });
      await p1;
      expect((studio.data.estimate as { cost_credits: number }).cost_credits).toBe(20);
    });

    it('clears previous selectedMatchId when new player has only expired matches, and collapses 20 matches to 5', async () => {
      const player1Matches = makeMatches(20, false, 100001);
      const player2ExpiredMatches = makeMatches(6, true, 200001);

      const { adapter } = createHarnessAdapter((opts): WxRequestResponse<unknown> => {
        if (opts.url.includes('/api/players/111111/recent-matches')) {
          return { statusCode: 200, data: player1Matches, header: { 'X-Player-Name': 'Player1' } };
        }
        if (opts.url.includes('/api/players/222222/recent-matches')) {
          return {
            statusCode: 200,
            data: player2ExpiredMatches,
            header: { 'X-Player-Name': 'Player2' },
          };
        }
        return {
          statusCode: 200,
          data: {
            ok: true,
            allowed: true,
            plan_used: 'credits',
            billing_mode: 'credits',
            priority: 1,
            cost_credits: 10,
            breakdown: [],
            available_credits: 100,
            sub_quota_remaining: 0,
          },
          header: {},
        };
      });

      const studio = await loadPageInstance('../miniprogram/pages/studio/index.ts');
      const { setDefaultAdapter: setFreshAdapter } = await import('../miniprogram/services/wx_adapter');
      setFreshAdapter(adapter);

      await (studio.fetchMatches as (id: number) => Promise<void>)(111111);
      expect((studio.data.matches as unknown[]).length).toBe(20);
      expect((studio.data.visibleMatches as unknown[]).length).toBe(5);
      expect(studio.data.matchesExpanded).toBe(false);
      expect(studio.data.selectedMatchId).toBe(100001);

      // Expand all 20 matches, then collapse back to 5
      (studio.onToggleMatchesExpanded as () => void)();
      expect((studio.data.visibleMatches as unknown[]).length).toBe(20);
      expect(studio.data.matchesExpanded).toBe(true);

      (studio.onToggleMatchesExpanded as () => void)();
      expect((studio.data.visibleMatches as unknown[]).length).toBe(5);
      expect(studio.data.matchesExpanded).toBe(false);

      // Query new Steam32 player whose matches are ALL expired -> selectedMatchId MUST become 0 (not 100001!)
      await (studio.fetchMatches as (id: number) => Promise<void>)(222222);
      expect(studio.data.selectedMatchId).toBe(0);
    });

    it('marks dual-export sub_quota as batchSubQuotaFree and redirects main CTA to billing when allowed === false', async () => {
      let mode: 'sub_free' | 'no_credits' | 'need_login' = 'sub_free';
      const { adapter } = createHarnessAdapter((opts) => {
        if (opts.url.endsWith('/api/jobs/batch/estimate')) {
          return {
            statusCode: 200,
            data: {
              allowed: true,
              denial_code: '',
              denial_message: '',
              total_cost_credits: 0,
              available_credits: 50,
              sub_quota_used: 2,
              sub_quota_remaining: 18,
              items: [
                {
                  template_id: 'esports-clean-16x9',
                  decision: {
                    allowed: true,
                    plan_used: 'creator_sub',
                    billing_mode: 'sub_quota',
                    priority: 2,
                    cost_credits: 0,
                    effective_quality: 'high',
                    effective_watermark: false,
                    has_master_tape: false,
                    breakdown: [],
                    available_credits: 50,
                    sub_quota_remaining: 19,
                  },
                },
                {
                  template_id: 'douyin-headline-9x16',
                  decision: {
                    allowed: true,
                    plan_used: 'creator_sub',
                    billing_mode: 'sub_quota',
                    priority: 2,
                    cost_credits: 0,
                    effective_quality: 'high',
                    effective_watermark: false,
                    has_master_tape: true,
                    breakdown: [],
                    available_credits: 50,
                    sub_quota_remaining: 18,
                  },
                },
              ],
            },
            header: {},
          };
        }
        if (opts.url.endsWith('/api/billing/estimate')) {
          return {
            statusCode: 200,
            data: {
              allowed: false,
              denial_code: mode === 'need_login' ? 'FEATURE_REQUIRES_LOGIN' : 'INSUFFICIENT_CREDITS',
              denial_message: mode === 'need_login' ? '请先登录' : '积分不足',
              plan_used: 'credits',
              billing_mode: 'credits',
              priority: 1,
              cost_credits: 20,
              effective_quality: 'high',
              effective_watermark: false,
              has_master_tape: false,
              breakdown: [],
              available_credits: 5,
              sub_quota_remaining: 0,
            },
            header: {},
          };
        }
        return { statusCode: 200, data: {}, header: {} };
      });

      const studio = await loadPageInstance('../miniprogram/pages/studio/index.ts');
      const { setDefaultAdapter: setFreshAdapter } = await import('../miniprogram/services/wx_adapter');
      setFreshAdapter(adapter);

      // 1) Dual export hitting sub_quota -> batchSubQuotaFree = true
      studio.setData({
        authenticated: true,
        templates: TEMPLATES,
        selectedTemplateId: 'esports-clean-16x9',
        dualExport: true,
      });
      await (studio.refreshEstimate as () => Promise<void>)();
      expect(studio.data.batchSubQuotaFree).toBe(true);
      expect(String(studio.data.estimateSummary)).toContain('月卡免扣');
      expect(studio.data.submitBlockedAction).toBe('');

      // 2) Single estimate insufficient credits -> submitBlockedAction = 'billing', CTA jumps to billing
      mode = 'no_credits';
      studio.setData({ dualExport: false });
      await (studio.refreshEstimate as () => Promise<void>)();
      expect(studio.data.submitBlockedAction).toBe('billing');
      (studio.handleSubmitJob as () => void)();
      expect(switchTabSpy).toHaveBeenCalledWith({ url: '/pages/billing/index' });

      // 3) Single estimate requires login -> submitBlockedAction = 'login'
      mode = 'need_login';
      studio.setData({ authenticated: false });
      await (studio.refreshEstimate as () => Promise<void>)();
      expect(studio.data.submitBlockedAction).toBe('login');
    });
  });

  describe('Upgrade 3: Jobs anti-polling resurrection, guest subscribe guard, media_expired & save guard', () => {
    it('does NOT resurrect polling when onHide occurs before in-flight loadJobs resolves', async () => {
      vi.useFakeTimers();
      let resolveJobs!: (v: WxRequestResponse<unknown>) => void;
      let listJobsCalls = 0;

      const { adapter } = createHarnessAdapter((opts) => {
        if (opts.url.includes('/api/jobs?limit=')) {
          listJobsCalls += 1;
          return new Promise((r) => {
            resolveJobs = r;
          });
        }
        return { statusCode: 200, data: {}, header: {} };
      });

      const jobsPage = await loadPageInstance('../miniprogram/pages/jobs/index.ts');
      const { setDefaultAdapter: setFreshAdapter } = await import('../miniprogram/services/wx_adapter');
      setFreshAdapter(adapter);

      (jobsPage.onShow as () => void)();
      expect(listJobsCalls).toBe(1);

      // User navigates away BEFORE listJobs resolves
      (jobsPage.onHide as () => void)();

      // Now in-flight response arrives with an active rendering job
      resolveJobs({
        statusCode: 200,
        data: [
          {
            job_id: 'j_inflight_1',
            match_id: 5001,
            steam32_id: 139876032,
            template_id: 'esports-clean-16x9',
            priority: 1,
            queue_position: 1,
            status: 'rendering',
            stage: 'claimed',
            progress: 40,
            created_at: '2026-12-24T00:00:00Z',
            updated_at: '2026-12-24T00:01:00Z',
          },
        ],
        header: {},
      });
      await Promise.resolve();
      await Promise.resolve();

      // Advance 15 seconds -> MUST NOT have started polling!
      await vi.advanceTimersByTimeAsync(15000);
      expect(listJobsCalls).toBe(1);
    });

    it('guards handleSubscribeJob for unauthenticated guests and handles media_expired + save anti-double-click', async () => {
      let resolveDownload!: (v: { tempFilePath: string; statusCode: number }) => void;
      const { adapter, showModalSpy, requestSubscribeMessageSpy, downloadFileSpy, showToastSpy } =
        createHarnessAdapter((opts) => {
          if (opts.url.includes('/api/jobs?limit=')) {
            return {
              statusCode: 200,
              data: [
                {
                  job_id: 'j_active_g',
                  match_id: 6001,
                  steam32_id: 139876032,
                  template_id: 'esports-clean-16x9',
                  priority: 1,
                  queue_position: 1,
                  status: 'analyzing',
                  stage: 'queued',
                  progress: 10,
                  created_at: '2026-12-24T00:00:00Z',
                  updated_at: '2026-12-24T00:01:00Z',
                },
                {
                  job_id: 'j_expired_1',
                  match_id: 6002,
                  steam32_id: 139876032,
                  template_id: 'combat-rush-9x16',
                  priority: 1,
                  queue_position: 0,
                  status: 'done',
                  stage: 'rendered',
                  progress: 100,
                  video_url: '/api/jobs/j_expired_1/video',
                  poster_url: '/api/jobs/j_expired_1/poster',
                  media_expired: true,
                  media_expired_at: '2026-12-24T02:00:00Z',
                  created_at: '2026-12-16T00:00:00Z',
                  updated_at: '2026-12-16T00:05:00Z',
                },
                {
                  job_id: 'j_valid_1',
                  match_id: 6003,
                  steam32_id: 139876032,
                  template_id: 'esports-clean-16x9',
                  priority: 1,
                  queue_position: 0,
                  status: 'done',
                  stage: 'rendered',
                  progress: 100,
                  video_url: '/api/jobs/j_valid_1/video',
                  created_at: '2026-12-24T00:00:00Z',
                  updated_at: '2026-12-24T00:05:00Z',
                },
              ],
              header: {},
            };
          }
          return { statusCode: 200, data: { ok: true }, header: {} };
        });

      downloadFileSpy.mockImplementation(
        () =>
          new Promise((r) => {
            resolveDownload = r;
          }),
      );

      globalData.me = makeAuthMe({ authenticated: false, is_guest: true, user: null });

      const jobsPage = await loadPageInstance('../miniprogram/pages/jobs/index.ts');
      const { setDefaultAdapter: setFreshAdapter } = await import('../miniprogram/services/wx_adapter');
      setFreshAdapter(adapter);

      await (jobsPage.loadJobs as () => Promise<void>)();
      const mapped = jobsPage.data.jobs as Array<Record<string, unknown>>;
      expect(mapped[1].isMediaExpired).toBe(true);
      expect(mapped[1].posterFullUrl).toBe('');
      expect(mapped[1].templateName).toBe('极速高能战斗剪辑 (9:16)');

      // Guest subscribe -> modal + redirect to billing, never calls requestSubscribeMessage
      showModalSpy.mockResolvedValueOnce({ confirm: true, cancel: false });
      await (jobsPage.handleSubscribeJob as (e: unknown) => Promise<void>)({
        currentTarget: { dataset: { jobId: 'j_active_g' } },
      });
      expect(requestSubscribeMessageSpy).not.toHaveBeenCalled();
      expect(switchTabSpy).toHaveBeenCalledWith({ url: '/pages/billing/index' });

      // Expired job save blocked with toast
      await (jobsPage.handleSaveAlbum as (e: unknown) => Promise<void>)({
        currentTarget: { dataset: { jobId: 'j_expired_1' } },
      });
      expect(downloadFileSpy).not.toHaveBeenCalled();
      expect(showToastSpy).toHaveBeenCalledWith(
        expect.objectContaining({ title: expect.stringContaining('已过期') }),
      );

      // Valid job save anti-double-click guard
      const p1 = (jobsPage.handleSaveAlbum as (e: unknown) => Promise<void>)({
        currentTarget: { dataset: { jobId: 'j_valid_1' } },
      });
      const p2 = (jobsPage.handleSaveAlbum as (e: unknown) => Promise<void>)({
        currentTarget: { dataset: { jobId: 'j_valid_1' } },
      });
      await Promise.resolve();
      await Promise.resolve();
      expect(downloadFileSpy).toHaveBeenCalledTimes(1);
      resolveDownload({ tempFilePath: '/tmp/v_valid.mp4', statusCode: 200 });
      await Promise.all([p1, p2]);
      expect(jobsPage.data.savingJobId).toBe('');
    });
  });

  describe('Upgrade 4: Share polling + scene + clipLabelCN + templateName, and Guide live Steam32/64 verify', () => {
    it('parses scene params on Share, formats clipLabelCN & templateName, polls active job every 5s, and stops when done or hidden', async () => {
      vi.useFakeTimers();
      let getJobCalls = 0;

      const { adapter, store } = createHarnessAdapter((opts) => {
        if (opts.url.includes('/api/jobs/job_scn_1')) {
          getJobCalls += 1;
          const isDone = getJobCalls >= 2;
          const job: Job = {
            job_id: 'job_scn_1',
            match_id: 777888,
            steam32_id: 139876032,
            template_id: 'phonk-montage-9x16',
            priority: 1,
            queue_position: 0,
            status: isDone ? 'done' : 'rendering',
            stage: isDone ? 'rendered' : 'claimed',
            progress: isDone ? 100 : 55,
            video_url: isDone ? '/api/jobs/job_scn_1/video' : undefined,
            highlights: {
              match_id: 777888,
              steam32_id: 139876032,
              player_slot: 0,
              hero_name: 'npc_dota_hero_nevermore',
              hero_cn: '影魔',
              kills: 15,
              deaths: 1,
              assists: 7,
              win: true,
              tick_rate: 30,
              replay_url: '',
              clips: [
                {
                  id: 'c1',
                  type: 'buyback_turnaround',
                  label: 'BUYBACK TURNAROUND',
                  start_tick: 1000,
                  end_tick: 1600,
                  start_sec: 300,
                  end_sec: 320,
                  score: 90,
                },
              ],
            },
            created_at: '2026-12-24T00:00:00Z',
            updated_at: '2026-12-24T00:02:00Z',
          };
          return { statusCode: 200, data: job, header: {} };
        }
        return { statusCode: 200, data: { ok: true }, header: {} };
      });

      const sharePage = await loadPageInstance('../miniprogram/pages/share/index.ts');
      const { setDefaultAdapter: setFreshAdapter } = await import('../miniprogram/services/wx_adapter');
      setFreshAdapter(adapter);

      (sharePage.onLoad as (q: Record<string, string>) => void)({
        scene: encodeURIComponent('id=job_scn_1&t=tok_qr&r=qr99'),
      });
      await vi.advanceTimersByTimeAsync(0);

      expect(sharePage.data.jobId).toBe('job_scn_1');
      expect(sharePage.data.shareToken).toBe('tok_qr');
      expect(sharePage.data.refCode).toBe('QR99');
      expect(store.get(STORAGE_KEYS.PENDING_REF)).toBe('QR99');
      expect(sharePage.data.templateName).toBe('Phonk 暗黑踩点 (9:16)');
      expect((sharePage.data.clips as Array<{ label: string }>)[0]?.label).toBe('买活反杀');
      expect(getJobCalls).toBe(1);

      // 5s later: polling fetches again, job transitions to done -> polling stops!
      await vi.advanceTimersByTimeAsync(5000);
      expect(getJobCalls).toBe(2);
      expect((sharePage.data.job as Job).status).toBe('done');

      // Another 15s -> no more polling because job is done
      await vi.advanceTimersByTimeAsync(15000);
      expect(getJobCalls).toBe(2);

      // Pull down refresh triggers a refresh and stops pull-down indicator
      (sharePage.onPullDownRefresh as () => void)();
      await vi.advanceTimersByTimeAsync(0);
      expect(getJobCalls).toBe(3);
      expect(stopPullDownRefreshSpy).toHaveBeenCalledTimes(1);
    });

    it('Guide validates Steam32/Steam64 in real time and fills Studio via pendingSteam32', async () => {
      let fetchedSteam = 0;
      const { adapter, store } = createHarnessAdapter((opts): WxRequestResponse<unknown> => {
        if (opts.url.includes('/api/players/139876032/recent-matches')) {
          fetchedSteam = 139876032;
          return { statusCode: 200, data: makeMatches(3), header: { 'X-Player-Name': 'Dendi' } };
        }
        if (opts.url.endsWith('/api/auth/me')) {
          return { statusCode: 200, data: makeAuthMe(), header: {} };
        }
        return {
          statusCode: 200,
          data: { ok: true, items: [], unread_count: 0, allowed: true, cost_credits: 10, breakdown: [] },
          header: {},
        };
      });

      const guide = await loadPageInstance('../miniprogram/pages/guide/index.ts');
      const { setDefaultAdapter: setGuideAdapter } = await import('../miniprogram/services/wx_adapter');
      setGuideAdapter(adapter);

      // Invalid input
      (guide.onVerifyInput as (e: unknown) => void)({ detail: { value: 'not_a_num' } });
      expect(guide.data.parsedSteam32).toBe(0);
      expect(String(guide.data.verifyError)).toContain('格式无效');

      // Valid 17-digit Steam64 auto-converts to Steam32
      (guide.onVerifyInput as (e: unknown) => void)({ detail: { value: '76561198100141760' } });
      expect(guide.data.parsedSteam32).toBe(139876032);
      expect(guide.data.isConvertedFromSteam64).toBe(true);
      expect(guide.data.verifyError).toBe('');

      // One-tap fill to Studio
      (guide.handleFillToStudio as () => void)();
      expect(store.get(STORAGE_KEYS.STEAM32)).toBe('139876032');
      expect(globalData.pendingSteam32).toBe('139876032');
      expect(switchTabSpy).toHaveBeenCalledWith({ url: '/pages/studio/index' });

      // Studio onShow consumes pendingSteam32 and triggers lookup
      const studio = await loadPageInstance('../miniprogram/pages/studio/index.ts');
      const { setDefaultAdapter: setStudioAdapter } = await import('../miniprogram/services/wx_adapter');
      setStudioAdapter(adapter);

      (studio.onShow as () => void)();
      await new Promise((r) => setTimeout(r, 20));
      expect(globalData.pendingSteam32).toBe('');
      expect(studio.data.steam32Input).toBe('139876032');
      expect(fetchedSteam).toBe(139876032);
    });
  });
});

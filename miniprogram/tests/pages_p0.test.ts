import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { DotaMomentGlobalData } from '../miniprogram/app';
import type { AuthMeResponse, Job, Template, User } from '../miniprogram/types/api';
import { resetAuthManagerState } from '../miniprogram/services/auth';
import { DEFAULT_SUBSCRIBE_TEMPLATE_ID, STORAGE_KEYS } from '../miniprogram/services/config';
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
  user_id: 'u_mp_100',
  role: 'user',
  nickname: '卡尔绝活哥',
  steam32_id: 139876032,
  referral_code: 'MYREF88',
  referred_by: '',
  status: 'active',
  created_at: '2026-12-19T10:00:00Z',
  updated_at: '2026-12-19T10:00:00Z',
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

function makeAuthMe(overrides: Partial<AuthMeResponse> = {}): AuthMeResponse {
  return {
    auth_enabled: true,
    authenticated: true,
    is_guest: false,
    guest_id: '',
    user: MOCK_USER,
    balance: 100,
    frozen: 0,
    subscription: null,
    guest_quota: { day: '2026-12-24', used: 0, limit: 1, remaining: 1 },
    features: {
      dev_login_enabled: false,
      wechat_web_enabled: false,
      wechat_mp_enabled: true,
      payment_provider: 'sandbox',
      notify_provider: 'wechat',
      subscribe_template_id: 'tpl_real_job_done',
    },
    ...overrides,
  };
}

function createHarnessAdapter(
  requestHandler: (opts: WxRequestOptions) => Promise<WxRequestResponse<unknown>> | WxRequestResponse<unknown>,
  initialStorage: Record<string, string> = {
    [STORAGE_KEYS.API_BASE_URL]: 'https://api.dotamoment.test',
    [STORAGE_KEYS.TOKEN]: 'tok_live',
  },
) {
  const store = new Map<string, string>(Object.entries(initialStorage));
  const requestSpy = vi.fn(async <T>(opts: WxRequestOptions) => (await requestHandler(opts)) as WxRequestResponse<T>);
  const requestSubscribeMessageSpy = vi.fn(
    async (tmplIds: string[]): Promise<Record<string, string>> =>
      Object.fromEntries(tmplIds.map((id) => [id, 'accept'])),
  );
  const showModalSpy = vi.fn(async (_opts: WxShowModalOptions) => ({ confirm: false, cancel: true }));
  const showToastSpy = vi.fn(async () => undefined);

  const adapter: WxAdapter = {
    request: requestSpy as WxAdapter['request'],
    login: vi.fn(async () => ({ code: 'wx_code_1' })),
    downloadFile: vi.fn(async () => ({ tempFilePath: '/tmp/v.mp4', statusCode: 200 })),
    saveVideoToPhotosAlbum: vi.fn(async () => undefined),
    requestPayment: vi.fn(async () => undefined),
    requestSubscribeMessage: requestSubscribeMessageSpy,
    showModal: showModalSpy,
    showToast: showToastSpy,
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

  return {
    adapter,
    store,
    requestSpy,
    requestSubscribeMessageSpy,
    showModalSpy,
    showToastSpy,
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

describe('Phase 1 MiniProgram P0 page behaviors', () => {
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
      sessionKey: 'sess_test',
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
    setDefaultAdapter(null);
    resetAuthManagerState();
    delete (globalThis as Record<string, unknown>).Page;
    delete (globalThis as Record<string, unknown>).getApp;
    delete (globalThis as Record<string, unknown>).wx;
  });

  describe('P0-1: Studio synchronous requestSubscribeMessage & accurate modal copy', () => {
    it('calls requestSubscribeMessage synchronously inside bindtap before createJob and subscribes on accept', async () => {
      const callOrder: string[] = [];
      let meFetchCount = 0;

      const { adapter, requestSubscribeMessageSpy, showModalSpy } = createHarnessAdapter((opts) => {
        if (opts.url.endsWith('/api/jobs') && opts.method === 'POST') {
          callOrder.push('createJob');
          return {
            statusCode: 200,
            data: { job_id: 'job_sync_1', status: 'analyzing', template_id: 'esports-clean-16x9', share_token: 'st_1' },
            header: {},
          };
        }
        if (opts.url.endsWith('/api/jobs/job_sync_1/subscribe') && opts.method === 'POST') {
          callOrder.push('subscribeJob:job_sync_1');
          return {
            statusCode: 200,
            data: { ok: true, subscription_id: 1, job_id: 'job_sync_1', template_id: 'tpl_real_job_done', page_path: 'pages/share/index?id=job_sync_1&t=st_1', status: 'pending', provider: 'wechat' },
            header: {},
          };
        }
        if (opts.url.endsWith('/api/auth/me')) {
          meFetchCount += 1;
          return { statusCode: 200, data: makeAuthMe({ balance: 90 }), header: {} };
        }
        if (opts.url.includes('/api/analytics/events') || opts.url.includes('/api/me/watch/alerts')) {
          return { statusCode: 200, data: { ok: true, accepted: 1, items: [], unread_count: 0 }, header: {} };
        }
        throw new Error(`unexpected: ${opts.method} ${opts.url}`);
      });

      requestSubscribeMessageSpy.mockImplementation((tmplIds) => {
        callOrder.push('requestSubscribeMessage');
        return Promise.resolve(Object.fromEntries(tmplIds.map((id) => [id, 'accept'])));
      });

      const studio = await loadPageInstance('../miniprogram/pages/studio/index.ts');
      const { setDefaultAdapter: setFreshAdapter } = await import('../miniprogram/services/wx_adapter');
      setFreshAdapter(adapter);

      studio.setData({
        me: makeAuthMe(),
        authenticated: true,
        steam32Input: '139876032',
        selectedMatchId: 888001,
        templates: TEMPLATES,
        selectedTemplateId: 'esports-clean-16x9',
        dualExport: false,
      });

      // Invoke bindtap handler and check SYNCHRONOUS invocation before awaiting!
      const promise = (studio.handleSubmitJob as () => Promise<void>)();
      expect(callOrder[0]).toBe('requestSubscribeMessage');
      expect(requestSubscribeMessageSpy).toHaveBeenCalledTimes(1);
      expect(requestSubscribeMessageSpy).toHaveBeenCalledWith(['tpl_real_job_done']);

      await promise;

      expect(callOrder).toEqual([
        'requestSubscribeMessage',
        'createJob',
        'subscribeJob:job_sync_1',
      ]);
      expect(showModalSpy).toHaveBeenCalledTimes(1);
      expect(showModalSpy.mock.calls[0][0].content).toContain('将通过微信服务通知提醒您');
      // Post-submit force-refreshed auth balance
      expect(meFetchCount).toBeGreaterThanOrEqual(1);
    });

    it('subscribes ALL jobs on dual export and never claims notification when rejected or placeholder template', async () => {
      const subscribedIds: string[] = [];

      const { adapter, requestSubscribeMessageSpy, showModalSpy } = createHarnessAdapter((opts) => {
        if (opts.url.endsWith('/api/jobs/batch') && opts.method === 'POST') {
          return {
            statusCode: 200,
            data: {
              batch_id: 'b_dual_1',
              total_cost_credits: 13,
              jobs: [
                { job_id: 'j_dual_1', status: 'analyzing', template_id: 'esports-clean-16x9', share_token: 'st_1' },
                { job_id: 'j_dual_2', status: 'analyzing', template_id: 'douyin-headline-9x16', share_token: 'st_2' },
              ],
            },
            header: {},
          };
        }
        if (opts.url.includes('/subscribe') && opts.method === 'POST') {
          const m = /\/api\/jobs\/([^/]+)\/subscribe/.exec(opts.url);
          if (m) subscribedIds.push(m[1]);
          return { statusCode: 200, data: { ok: true }, header: {} };
        }
        if (opts.url.endsWith('/api/jobs') && opts.method === 'POST') {
          return {
            statusCode: 200,
            data: { job_id: 'j_single_reject', status: 'analyzing', template_id: 'esports-clean-16x9' },
            header: {},
          };
        }
        if (opts.url.endsWith('/api/auth/me')) {
          return { statusCode: 200, data: makeAuthMe(), header: {} };
        }
        return { statusCode: 200, data: { ok: true, items: [], unread_count: 0 }, header: {} };
      });

      const studio = await loadPageInstance('../miniprogram/pages/studio/index.ts');
      const { setDefaultAdapter: setFreshAdapter } = await import('../miniprogram/services/wx_adapter');
      setFreshAdapter(adapter);

      // 1) Dual export + accept => subscribes BOTH jobs
      studio.setData({
        me: makeAuthMe(),
        authenticated: true,
        steam32Input: '139876032',
        selectedMatchId: 888002,
        templates: TEMPLATES,
        selectedTemplateId: 'esports-clean-16x9',
        dualExport: true,
      });

      await (studio.handleSubmitJob as () => Promise<void>)();
      expect(subscribedIds).toEqual(['j_dual_1', 'j_dual_2']);
      expect(showModalSpy.mock.calls[0][0].content).toContain('将通过微信服务通知提醒您');

      // 2) User rejects subscribe => NO subscribeJob call, modal does NOT claim notification
      subscribedIds.length = 0;
      showModalSpy.mockClear();
      requestSubscribeMessageSpy.mockResolvedValueOnce({ tpl_real_job_done: 'reject' });
      studio.setData({ dualExport: false });

      await (studio.handleSubmitJob as () => Promise<void>)();
      expect(subscribedIds).toEqual([]);
      expect(showModalSpy.mock.calls[0][0].content).not.toContain('将通过微信服务通知提醒您');

      // 3) Placeholder template sandbox_tpl_job_done => skips requestSubscribeMessage completely
      requestSubscribeMessageSpy.mockClear();
      showModalSpy.mockClear();
      studio.setData({
        me: makeAuthMe({
          features: {
            dev_login_enabled: true,
            wechat_web_enabled: false,
            wechat_mp_enabled: true,
            payment_provider: 'sandbox',
            subscribe_template_id: DEFAULT_SUBSCRIBE_TEMPLATE_ID,
          },
        }),
      });

      await (studio.handleSubmitJob as () => Promise<void>)();
      expect(requestSubscribeMessageSpy).not.toHaveBeenCalled();
      expect(showModalSpy.mock.calls[0][0].content).not.toContain('将通过微信服务通知提醒您');
    });

    it('initiates requestSubscribeMessage synchronously for preview clips submit as well', async () => {
      const order: string[] = [];
      const { adapter, requestSubscribeMessageSpy } = createHarnessAdapter((opts) => {
        if (opts.url.endsWith('/api/jobs') && opts.method === 'POST') {
          order.push('createJob');
          expect((opts.data as Record<string, unknown>).clip_source).toBe('preview');
          return {
            statusCode: 200,
            data: { job_id: 'j_prev_1', status: 'analyzing', template_id: 'esports-clean-16x9' },
            header: {},
          };
        }
        if (opts.url.endsWith('/api/auth/me')) {
          return { statusCode: 200, data: makeAuthMe(), header: {} };
        }
        return { statusCode: 200, data: { ok: true, items: [], unread_count: 0 }, header: {} };
      });

      requestSubscribeMessageSpy.mockImplementation((tmplIds) => {
        order.push('requestSubscribeMessage');
        return Promise.resolve(Object.fromEntries(tmplIds.map((id) => [id, 'accept'])));
      });

      const studio = await loadPageInstance('../miniprogram/pages/studio/index.ts');
      const { setDefaultAdapter: setFreshAdapter } = await import('../miniprogram/services/wx_adapter');
      setFreshAdapter(adapter);

      studio.setData({
        me: makeAuthMe(),
        authenticated: true,
        steam32Input: '139876032',
        selectedMatchId: 888003,
        templates: TEMPLATES,
        selectedTemplateId: 'esports-clean-16x9',
        previewVisible: true,
        previewData: { match_id: 888003, steam32_id: 139876032 },
        previewClips: [
          {
            id: 'c1',
            type: 'rampage',
            label: 'RAMPAGE',
            labelCn: '五杀暴走',
            summary: '',
            startSec: 100,
            endSec: 120,
            rangeText: '1:40 - 2:00',
            score: 95,
            selected: true,
          },
        ],
      });

      const p = (studio.handleSubmitPreviewClips as () => Promise<void>)();
      expect(order[0]).toBe('requestSubscribeMessage');
      await p;
      expect(order).toEqual(['requestSubscribeMessage', 'createJob']);
    });
  });

  describe('P0-3: Placeholder domain & network error fallback on Studio and Billing', () => {
    it('surfaces explicit error instead of infinite loading on Billing for placeholder domain and network errors', async () => {
      // 1) Placeholder API base URL (no API_BASE_URL in storage, release env)
      const { adapter: placeholderAdapter, requestSpy } = createHarnessAdapter(
        () => ({ statusCode: 200, data: {}, header: {} }),
        {},
      );
      const billing = await loadPageInstance('../miniprogram/pages/billing/index.ts');
      const { setDefaultAdapter: setFreshAdapter } = await import('../miniprogram/services/wx_adapter');
      setFreshAdapter(placeholderAdapter);

      await (billing.loadAll as () => Promise<void>)();
      expect(billing.data.loadingPlans).toBe(false);
      expect(String(billing.data.loadError)).toContain('占位域名');
      expect(requestSpy).not.toHaveBeenCalled();

      // 2) Real API URL with network error -> caught and surfaced with retry capability
      let failOnce = true;
      const { adapter: netAdapter } = createHarnessAdapter((opts) => {
        if (failOnce) {
          throw new Error('request:fail timeout');
        }
        if (opts.url.endsWith('/api/auth/me')) {
          return {
            statusCode: 200,
            data: makeAuthMe({
              authenticated: false,
              is_guest: true,
              user: null,
              features: {
                dev_login_enabled: true,
                wechat_web_enabled: false,
                wechat_mp_enabled: false,
                payment_provider: 'sandbox',
              },
            }),
            header: {},
          };
        }
        if (opts.url.endsWith('/api/billing/plans')) {
          return {
            statusCode: 200,
            data: {
              plans: [
                {
                  sku: 'credits_100',
                  kind: 'credits',
                  name: '100 积分包',
                  description: '即充即用',
                  amount_fen: 1990,
                  currency: 'CNY',
                },
              ],
              pricing: {},
            },
            header: {},
          };
        }
        return { statusCode: 200, data: {}, header: {} };
      });
      setFreshAdapter(netAdapter);

      await (billing.loadAll as (force?: boolean) => Promise<void>)(true);
      expect(billing.data.loadingPlans).toBe(false);
      expect(String(billing.data.loadError)).toContain('request:fail timeout');

      // Retry succeeds and clears loadError
      failOnce = false;
      await (billing.loadAll as (force?: boolean) => Promise<void>)(true);
      expect(billing.data.loadError).toBe('');
      expect(Array.isArray(billing.data.plans)).toBe(true);
      expect((billing.data.plans as unknown[]).length).toBe(1);
    });

    it('surfaces bootstrapError on Studio when API base URL is placeholder or offline', async () => {
      const { adapter: placeholderAdapter } = createHarnessAdapter(
        () => ({ statusCode: 200, data: {}, header: {} }),
        {},
      );
      const studio = await loadPageInstance('../miniprogram/pages/studio/index.ts');
      const { setDefaultAdapter: setFreshAdapter } = await import('../miniprogram/services/wx_adapter');
      setFreshAdapter(placeholderAdapter);

      await (studio.bootstrap as () => Promise<void>)();
      expect(String(studio.data.bootstrapError)).toContain('占位域名');
    });
  });

  describe('P0-4: Jobs cancel & refund, active vs terminal flags, and manual refresh fix', () => {
    it('maps active vs terminal jobs accurately, cancels with confirmation + force balance refresh, and handles manual refresh', async () => {
      let authMeCalls = 0;
      let cancelCalls = 0;
      let jobsState: Job[] = [
        {
          job_id: 'j_active',
          match_id: 1001,
          steam32_id: 139876032,
          template_id: 'esports-clean-16x9',
          priority: 1,
          queue_position: 1,
          status: 'rendering',
          stage: 'storing',
          progress: 80,
          created_at: '2026-12-24T00:00:00Z',
          updated_at: '2026-12-24T00:01:00Z',
        },
        {
          job_id: 'j_cancelled',
          match_id: 1002,
          steam32_id: 139876032,
          template_id: 'esports-clean-16x9',
          priority: 1,
          queue_position: 0,
          status: 'cancelled',
          stage: 'cancelled',
          progress: 0,
          billing_state: 'refunded',
          created_at: '2026-12-24T00:00:00Z',
          updated_at: '2026-12-24T00:01:00Z',
        },
      ];

      const { adapter, showModalSpy } = createHarnessAdapter((opts) => {
        if (opts.url.includes('/api/jobs?limit=')) {
          return { statusCode: 200, data: jobsState, header: {} };
        }
        if (opts.url.endsWith('/api/jobs/j_active/cancel') && opts.method === 'POST') {
          cancelCalls += 1;
          jobsState = jobsState.map((j) =>
            j.job_id === 'j_active' ? { ...j, status: 'cancelled', billing_state: 'refunded' } : j,
          );
          return {
            statusCode: 200,
            data: { ok: true, job_id: 'j_active', status: 'cancelled', billing_state: 'refunded', refunded: true },
            header: {},
          };
        }
        if (opts.url.endsWith('/api/auth/me')) {
          authMeCalls += 1;
          return { statusCode: 200, data: makeAuthMe({ balance: 110 }), header: {} };
        }
        throw new Error(`unexpected: ${opts.method} ${opts.url}`);
      });

      const jobsPage = await loadPageInstance('../miniprogram/pages/jobs/index.ts');
      const { setDefaultAdapter: setFreshAdapter } = await import('../miniprogram/services/wx_adapter');
      setFreshAdapter(adapter);

      // Even if a TouchEvent object is passed by mistake, loadJobs treats only strict `true` as silent
      await (jobsPage.loadJobs as (silent?: unknown) => Promise<void>)({ type: 'tap' });
      const mapped = jobsPage.data.jobs as Array<Record<string, unknown>>;
      expect(mapped).toHaveLength(2);
      expect(mapped[0].isActive).toBe(true);
      expect(mapped[0].isTerminal).toBe(false);
      expect(mapped[0].stageLabel).toBe('正在归档成片');
      expect(mapped[1].isActive).toBe(false);
      expect(mapped[1].isTerminal).toBe(true);
      expect(mapped[1].statusLabel).toBe('已取消');
      expect(mapped[1].statusTone).toBe('muted');

      // Cancel active job after confirmation
      showModalSpy.mockResolvedValueOnce({ confirm: true, cancel: false });
      await (jobsPage.handleCancelJob as (e: unknown) => Promise<void>)({
        currentTarget: { dataset: { jobId: 'j_active' } },
      });

      expect(cancelCalls).toBe(1);
      expect(authMeCalls).toBe(1);
      expect(globalData.me?.balance).toBe(110);
      const afterCancel = jobsPage.data.jobs as Array<Record<string, unknown>>;
      expect(afterCancel[0].status).toBe('cancelled');
      expect(afterCancel[0].isTerminal).toBe(true);
      expect(afterCancel[0].isActive).toBe(false);

      // Manual refresh handler exists and runs non-silently
      (jobsPage.handleManualRefresh as () => void)();
      expect(jobsPage.data.loading).toBe(true);
    });
  });

  describe('P0-5: Share terminal state machine & Make-Same template passthrough + referral guard', () => {
    it('sets terminal flags for failed/cancelled jobs and passes pendingTemplateId to Studio without overwriting bound user ref', async () => {
      const failedJob: Job = {
        job_id: 'j_fail_1',
        match_id: 2001,
        steam32_id: 139876032,
        template_id: 'douyin-headline-9x16',
        priority: 1,
        queue_position: 0,
        status: 'failed',
        stage: 'fetching_replay',
        progress: 10,
        error: '回放已过期无法下载',
        created_at: '2026-12-24T00:00:00Z',
        updated_at: '2026-12-24T00:01:00Z',
      };

      const { adapter, store } = createHarnessAdapter(
        (opts) => {
          if (opts.url.includes('/api/jobs/j_fail_1')) {
            return { statusCode: 200, data: failedJob, header: {} };
          }
          if (opts.url.endsWith('/api/auth/me')) {
            return { statusCode: 200, data: makeAuthMe(), header: {} };
          }
          return { statusCode: 200, data: { ok: true, items: [], unread_count: 0 }, header: {} };
        },
        {
          [STORAGE_KEYS.API_BASE_URL]: 'https://api.dotamoment.test',
          [STORAGE_KEYS.TOKEN]: 'tok_live',
          [STORAGE_KEYS.PENDING_REF]: 'ORIG_REF',
        },
      );

      // User already bound to an inviter -> handleMakeSame must NOT overwrite dm_pending_ref!
      globalData.me = makeAuthMe({
        user: { ...MOCK_USER, referred_by: 'u_existing_inviter' },
      });

      const sharePage = await loadPageInstance('../miniprogram/pages/share/index.ts');
      const { setDefaultAdapter: setFreshAdapter } = await import('../miniprogram/services/wx_adapter');
      setFreshAdapter(adapter);

      await (sharePage.loadSharedJob as (id: string, token: string, ref: string) => Promise<void>)(
        'j_fail_1',
        'st_1',
        'NEW_REF',
      );
      sharePage.setData({ refCode: 'NEW_REF' });

      expect(sharePage.data.isFailed).toBe(true);
      expect(sharePage.data.isCancelled).toBe(false);
      expect(sharePage.data.failReason).toBe('回放已过期无法下载');

      (sharePage.handleMakeSame as () => void)();
      expect(globalData.pendingTemplateId).toBe('douyin-headline-9x16');
      expect(store.get(STORAGE_KEYS.PENDING_REF)).toBe('ORIG_REF');
      expect(switchTabSpy).toHaveBeenCalledWith({ url: '/pages/studio/index' });

      // Studio onShow consumes pendingTemplateId and selects douyin-headline-9x16
      const studio = await loadPageInstance('../miniprogram/pages/studio/index.ts');
      const { setDefaultAdapter: setStudioAdapter } = await import('../miniprogram/services/wx_adapter');
      setStudioAdapter(adapter);
      studio.setData({
        templates: TEMPLATES,
        templatesLoaded: true,
        selectedTemplateId: 'esports-clean-16x9',
      });

      (studio.onShow as () => void)();
      expect(studio.data.selectedTemplateId).toBe('douyin-headline-9x16');
      expect(studio.data.selectedTemplateAspect).toBe('9:16');
      expect(globalData.pendingTemplateId).toBe('');
    });

    it('sets isCancelled for cancelled job and saves refCode for unbound user; hot-launch pendingRefDirty forces Studio refresh', async () => {
      let authMeCount = 0;
      const cancelledJob: Job = {
        job_id: 'j_cancel_1',
        match_id: 2002,
        steam32_id: 139876032,
        template_id: 'esports-clean-16x9',
        priority: 1,
        queue_position: 0,
        status: 'cancelled',
        stage: 'cancelled',
        progress: 0,
        created_at: '2026-12-24T00:00:00Z',
        updated_at: '2026-12-24T00:01:00Z',
      };

      const { adapter, store } = createHarnessAdapter((opts) => {
        if (opts.url.includes('/api/jobs/j_cancel_1')) {
          return { statusCode: 200, data: cancelledJob, header: {} };
        }
        if (opts.url.endsWith('/api/auth/me')) {
          authMeCount += 1;
          return { statusCode: 200, data: makeAuthMe(), header: {} };
        }
        if (opts.url.endsWith('/api/me/referral/bind')) {
          return { statusCode: 200, data: { ok: true, inviter_user_id: 'u_inv', inviter_nickname: '好友' }, header: {} };
        }
        return { statusCode: 200, data: { ok: true, items: [], unread_count: 0 }, header: {} };
      });

      // Unbound user (referred_by = '')
      globalData.me = makeAuthMe({ user: { ...MOCK_USER, referred_by: '' } });

      const sharePage = await loadPageInstance('../miniprogram/pages/share/index.ts');
      const { setDefaultAdapter: setFreshAdapter } = await import('../miniprogram/services/wx_adapter');
      setFreshAdapter(adapter);

      await (sharePage.loadSharedJob as (id: string, token: string, ref: string) => Promise<void>)(
        'j_cancel_1',
        '',
        'FRIEND99',
      );
      sharePage.setData({ refCode: 'FRIEND99' });
      expect(sharePage.data.isCancelled).toBe(true);
      expect(sharePage.data.isFailed).toBe(false);

      (sharePage.handleMakeSame as () => void)();
      expect(store.get(STORAGE_KEYS.PENDING_REF)).toBe('FRIEND99');
      expect(globalData.pendingTemplateId).toBe('esports-clean-16x9');

      // Hot-launch new ref triggers force refreshAuthState(true) in studio.onShow
      const studio = await loadPageInstance('../miniprogram/pages/studio/index.ts');
      const { setDefaultAdapter: setStudioAdapter } = await import('../miniprogram/services/wx_adapter');
      setStudioAdapter(adapter);
      globalData.pendingRefDirty = true;

      (studio.onShow as () => void)();
      await new Promise((r) => setTimeout(r, 10));
      expect(globalData.pendingRefDirty).toBe(false);
      expect(authMeCount).toBeGreaterThanOrEqual(1);
    });
  });
});

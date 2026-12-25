import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { DotaMomentGlobalData } from '../miniprogram/app';
import type {
  AuthMeResponse,
  CreatorRecapResponse,
  Job,
  ReferralInfoResponse,
  ShowcaseListResponse,
  Subscription,
  Template,
  User,
} from '../miniprogram/types/api';
import {
  resetDefaultAnalyticsTracker,
  trackEvent,
} from '../miniprogram/services/analytics';
import {
  getCreatorRecap,
  listShowcase,
  listWatchAlerts,
  publishJobToShowcase,
  recordShowcaseView,
  redeemPromoCode,
  saveWatchConfig,
  toggleShowcaseLike,
} from '../miniprogram/services/api';
import { getReferralInfo, resetAuthManagerState } from '../miniprogram/services/auth';
import { STORAGE_KEYS } from '../miniprogram/services/config';
import { formatLedgerEntry, planNameText } from '../miniprogram/services/format';
import { ApiError } from '../miniprogram/services/request';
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
  user_id: 'u_mp_growth',
  email: 'growth@dota.test',
  wechat_bound: true,
  role: 'user',
  nickname: '拉比克魔术师',
  steam32_id: 170896543,
  referral_code: 'GROWTH7',
  referred_by: '',
  status: 'active',
  created_at: '2026-12-20T00:00:00Z',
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
  },
  {
    id: 'phonk-montage-9x16',
    name: 'Phonk 暗黑踩点 (9:16)',
    description: '竖屏卡点模板',
    aspect: '9:16',
    width: 1080,
    height: 1920,
    fps: 60,
    is_default: false,
  },
];

const MOCK_TRIAL_SUB: Subscription = {
  subscription_id: 'sub_trial_1',
  user_id: 'u_mp_growth',
  plan_code: 'creator_trial',
  status: 'active',
  started_at: '2026-12-24T00:00:00Z',
  expires_at: '2026-12-31T00:00:00Z',
  monthly_quota: 10,
  used_quota: 0,
  quota_remaining: 10,
  quota_reset_at: '2026-12-31T00:00:00Z',
};

function makeAuthMe(overrides: Partial<AuthMeResponse> = {}): AuthMeResponse {
  return {
    auth_enabled: true,
    authenticated: true,
    is_guest: false,
    guest_id: '',
    user: MOCK_USER,
    balance: 50,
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
      watcher_enabled: true,
    },
    ...overrides,
  };
}

function createHarnessAdapter(
  requestHandler: (opts: WxRequestOptions) => WxRequestResponse<unknown>,
  initialStorage: Record<string, string> = {
    [STORAGE_KEYS.API_BASE_URL]: 'https://api.dotamoment.test',
    [STORAGE_KEYS.TOKEN]: 'tok_stage_a',
  },
) {
  const store = new Map<string, string>(Object.entries(initialStorage));
  const requestSpy = vi.fn(
    async <T>(opts: WxRequestOptions) => requestHandler(opts) as WxRequestResponse<T>,
  );
  const showToastSpy = vi.fn(async () => undefined);
  const showModalSpy = vi.fn(async () => ({ confirm: true, cancel: false }));

  const adapter: WxAdapter = {
    request: requestSpy as WxAdapter['request'],
    login: vi.fn(async () => ({ code: 'wx_code_growth' })),
    downloadFile: vi.fn(async () => ({ tempFilePath: '/tmp/v.mp4', statusCode: 200 })),
    saveVideoToPhotosAlbum: vi.fn(async () => undefined),
    saveImageToPhotosAlbum: vi.fn(async () => undefined),
    requestPayment: vi.fn(async () => undefined),
    requestSubscribeMessage: vi.fn(async () => ({})),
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

  return { adapter, store, requestSpy, showToastSpy, showModalSpy };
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

describe('Stage A (v0.7-growth) MiniProgram Services & Pages', () => {
  let globalData: DotaMomentGlobalData;
  let switchTabSpy: ReturnType<typeof vi.fn>;
  let navigateToSpy: ReturnType<typeof vi.fn>;

  beforeEach(() => {
    resetAuthManagerState();
    resetDefaultAnalyticsTracker();
    globalData = {
      me: makeAuthMe(),
      pendingRefCode: '',
      pendingRefDirty: false,
      pendingTemplateId: '',
      pendingBgm: null,
      pendingShowCallout: null,
      pendingSteam32: '',
      sessionKey: 'sess_stage_a',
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
    resetDefaultAnalyticsTracker();
    delete (globalThis as Record<string, unknown>).Page;
    delete (globalThis as Record<string, unknown>).getApp;
    delete (globalThis as Record<string, unknown>).wx;
  });

  describe('Services & Frozen Contracts (WS1–WS5)', () => {
    it('calls promo redeem, showcase publish/list/like/view, referral milestones, watcher auto_render, recap, and growth analytics', async () => {
      const showcaseRes: ShowcaseListResponse = {
        items: [
          {
            job_id: 'j_sc_1',
            share_token: 'st_sc_1',
            author_nickname: '绝活影魔',
            template_id: 'phonk-montage-9x16',
            template_name: 'Phonk 暗黑踩点 (9:16)',
            aspect: '9:16',
            hero_name: 'npc_dota_hero_nevermore',
            hero_cn: '影魔',
            kills: 21,
            deaths: 1,
            assists: 12,
            win: true,
            top_label_cn: '五杀暴走',
            top_summary: '高地魂之挽歌收割五杀',
            clip_count: 3,
            video_url: '/api/jobs/j_sc_1/video',
            poster_url: '/api/jobs/j_sc_1/poster',
            cover_url: '/api/jobs/j_sc_1/cover',
            is_featured: true,
            view_count: 128,
            like_count: 24,
            liked_by_me: false,
            render_options: { bgm: 'hype', quality: 'high', show_callout: true },
            created_at: '2026-12-24T08:00:00Z',
          },
        ],
        total: 1,
        require_approval: false,
      };

      const recapRes: CreatorRecapResponse = {
        days: 30,
        total_jobs: 12,
        done_jobs: 10,
        total_clips: 38,
        total_views: 560,
        total_likes: 88,
        top_heroes: [
          { hero_name: 'npc_dota_hero_nevermore', hero_cn: '影魔', count: 5, wins: 4, avg_kills: 15.6 },
        ],
        top_clips: [
          {
            job_id: 'j_sc_1',
            match_id: 9012345678,
            hero_cn: '影魔',
            label_cn: '五杀暴走',
            summary: '高地团战五杀',
            score: 98,
            created_at: '2026-12-24T08:00:00Z',
          },
        ],
        favorite_template: { template_id: 'phonk-montage-9x16', count: 6 },
        weekly_trend: [{ week: '2026-W51', jobs: 6 }],
      };

      const referralRes: ReferralInfoResponse = {
        referral_code: 'GROWTH7',
        share_url: 'https://dotamoment.test/?ref=GROWTH7',
        referred_by: '',
        reward_inviter: 20,
        reward_invitee: 10,
        stats: { invited_count: 4, rewarded_count: 3, total_earned_credits: 90 },
        milestones: [
          {
            key: 'invite_3',
            target_count: 3,
            reward_kind: 'credits',
            reward_value: 30,
            reward_label: '+30 积分',
            unlocked: true,
            unlocked_at: '2026-12-23T12:00:00Z',
          },
          {
            key: 'invite_10',
            target_count: 10,
            reward_kind: 'trial_sub',
            reward_value: 7,
            reward_label: '7天创作者月卡(10次)',
            unlocked: false,
          },
        ],
        next_milestone: {
          key: 'invite_10',
          target_count: 10,
          remaining: 7,
          reward_label: '7天创作者月卡(10次)',
        },
      };

      const { adapter, requestSpy } = createHarnessAdapter((opts) => {
        if (opts.url.endsWith('/api/promo/redeem') && opts.method === 'POST') {
          expect(opts.data).toEqual({ code: 'DOTA2026' });
          return {
            statusCode: 200,
            data: {
              ok: true,
              code: 'DOTA2026',
              reward_kind: 'credits',
              credits_granted: 50,
              trial_days: 0,
              trial_quota: 0,
              balance: 100,
              subscription: null,
              message: '成功兑换 50 积分',
            },
            header: {},
          };
        }
        if (opts.url.endsWith('/api/jobs/j_sc_1/publish') && opts.method === 'PATCH') {
          expect(opts.data).toEqual({ is_public: true });
          return {
            statusCode: 200,
            data: {
              ok: true,
              job_id: 'j_sc_1',
              is_public: true,
              is_featured: false,
              pending_review: false,
            },
            header: {},
          };
        }
        if (
          opts.url.endsWith('/api/showcase?sort=hot&aspect=9%3A16&hero=nevermore&limit=10&offset=5') &&
          opts.method === 'GET'
        ) {
          return { statusCode: 200, data: showcaseRes, header: {} };
        }
        if (opts.url.endsWith('/api/showcase/j_sc_1/like?t=st_sc_1') && opts.method === 'POST') {
          expect(opts.data).toEqual({ like: true });
          return {
            statusCode: 200,
            data: { ok: true, job_id: 'j_sc_1', liked: true, like_count: 25 },
            header: {},
          };
        }
        if (opts.url.endsWith('/api/showcase/j_sc_1/view?t=st_sc_1') && opts.method === 'POST') {
          expect(opts.data).toEqual({});
          return {
            statusCode: 200,
            data: { ok: true, job_id: 'j_sc_1', view_count: 129 },
            header: {},
          };
        }
        if (opts.url.endsWith('/api/me/referral') && opts.method === 'GET') {
          return { statusCode: 200, data: referralRes, header: {} };
        }
        if (opts.url.endsWith('/api/me/watch') && opts.method === 'PUT') {
          expect(opts.data).toEqual({
            steam32_id: 170896543,
            enabled: true,
            min_kills: 12,
            auto_render: true,
            auto_render_daily_limit: 3,
            email_notify: true,
          });
          return {
            statusCode: 200,
            data: {
              ok: true,
              eligible: true,
              auto_rendered_today: 1,
              watch: {
                user_id: 'u_mp_growth',
                steam32_id: 170896543,
                enabled: true,
                min_kills: 12,
                notify_wechat: false,
                auto_render: true,
                auto_render_daily_limit: 3,
                email_notify: true,
                auto_rendered_today: 1,
                last_seen_match_id: 0,
                created_at: '2026-12-24T00:00:00Z',
                updated_at: '2026-12-24T00:00:00Z',
              },
            },
            header: {},
          };
        }
        if (opts.url.includes('/api/me/watch/alerts') && opts.method === 'GET') {
          return {
            statusCode: 200,
            data: {
              items: [
                {
                  alert_id: 7,
                  user_id: 'u_mp_growth',
                  match_id: 9090001,
                  steam32_id: 170896543,
                  hero_cn: '影魔',
                  kills: 19,
                  deaths: 2,
                  assists: 8,
                  win: true,
                  reason: '单场 19 杀高光局',
                  status: 'rendered',
                  auto_job_id: 'j_auto_77',
                  created_at: '2026-12-24T07:00:00Z',
                },
              ],
              unread_count: 1,
            },
            header: {},
          };
        }
        if (opts.url.endsWith('/api/me/recap?days=30') && opts.method === 'GET') {
          return { statusCode: 200, data: recapRes, header: {} };
        }
        if (opts.url.endsWith('/api/analytics/events') && opts.method === 'POST') {
          return { statusCode: 200, data: { ok: true, accepted: 1 }, header: {} };
        }
        throw new Error(`unhandled: ${opts.method} ${opts.url}`);
      });

      const promo = await redeemPromoCode('  dota2026 ', adapter);
      expect(promo.ok).toBe(true);
      expect(promo.credits_granted).toBe(50);
      expect(promo.balance).toBe(100);

      const pub = await publishJobToShowcase('j_sc_1', true, adapter);
      expect(pub.is_public).toBe(true);
      expect(pub.pending_review).toBe(false);

      const sc = await listShowcase(
        { sort: 'hot', aspect: '9:16', hero: 'nevermore', limit: 10, offset: 5 },
        adapter,
      );
      expect(sc.total).toBe(1);
      expect(sc.items[0]?.top_label_cn).toBe('五杀暴走');

      const liked = await toggleShowcaseLike('j_sc_1', true, 'st_sc_1', adapter);
      expect(liked.liked).toBe(true);
      expect(liked.like_count).toBe(25);

      const viewed = await recordShowcaseView('j_sc_1', 'st_sc_1', adapter);
      expect(viewed.view_count).toBe(129);

      const ref = await getReferralInfo(adapter);
      expect(ref.milestones).toHaveLength(2);
      expect(ref.next_milestone?.remaining).toBe(7);

      const watchUpd = await saveWatchConfig(
        {
          steam32_id: 170896543,
          enabled: true,
          min_kills: 12,
          auto_render: true,
          auto_render_daily_limit: 3,
          email_notify: true,
        },
        adapter,
      );
      expect(watchUpd.watch.auto_render).toBe(true);
      expect(watchUpd.auto_rendered_today).toBe(1);

      const alerts = await listWatchAlerts('unread', 10, adapter);
      expect(alerts.items[0]?.auto_job_id).toBe('j_auto_77');

      const recap = await getCreatorRecap(30, adapter);
      expect(recap.done_jobs).toBe(10);
      expect(recap.top_heroes[0]?.hero_cn).toBe('影魔');

      for (const evt of [
        'showcase_open',
        'showcase_clone_click',
        'promo_redeem',
        'poster_download',
      ] as const) {
        const ok = await trackEvent({ event_name: evt, source: 'miniprogram' }, adapter);
        expect(ok).toBe(true);
      }

      expect(requestSpy).toHaveBeenCalledTimes(13);

      // Ledger formatting supports promo_redeem & referral_milestone
      expect(
        formatLedgerEntry({
          kind: 'promo_redeem',
          delta_balance: 50,
          delta_frozen: 0,
          balance_after: 100,
          frozen_after: 0,
        }).title,
      ).toBe('福利码兑换');
      expect(
        formatLedgerEntry({
          kind: 'referral_milestone',
          delta_balance: 30,
          delta_frozen: 0,
          balance_after: 130,
          frozen_after: 0,
        }).title,
      ).toBe('邀请里程碑奖励');
      expect(planNameText('creator_trial')).toBe('创作者体验卡');
    });

    it('surfaces frozen promo error codes via ApiError', async () => {
      for (const errCase of [
        { status: 404, code: 'PROMO_NOT_FOUND', error: '福利码不存在' },
        { status: 400, code: 'PROMO_DISABLED', error: '福利码已停用' },
        { status: 400, code: 'PROMO_EXPIRED', error: '福利码已过期' },
        { status: 409, code: 'PROMO_EXHAUSTED', error: '福利码已被领完' },
        { status: 409, code: 'PROMO_ALREADY_REDEEMED', error: '您已兑换过该福利码' },
      ]) {
        const { adapter } = createHarnessAdapter(() => ({
          statusCode: errCase.status,
          data: { code: errCase.code, error: errCase.error },
          header: {},
        }));
        await expect(redeemPromoCode('BADCODE', adapter)).rejects.toMatchObject({
          name: 'ApiError',
          status: errCase.status,
          code: errCase.code,
          message: errCase.error,
        } satisfies Partial<ApiError>);
      }
    });
  });

  describe('Pages: Billing promo redeem, referral milestones & watcher auto_render', () => {
    it('redeems promo code, refreshes balance/subscription, displays referral milestones, and saves auto_render config', async () => {
      let currentBalance = 50;
      let currentSub: Subscription | null = null;
      const watchPuts: Array<Record<string, unknown>> = [];
      const analyticsEvents: string[] = [];

      const { adapter } = createHarnessAdapter((opts) => {
        if (opts.url.endsWith('/api/auth/me')) {
          return {
            statusCode: 200,
            data: makeAuthMe({ balance: currentBalance, subscription: currentSub }),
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
              user_id: 'u_mp_growth',
              balance: currentBalance,
              frozen: 0,
              total_earned: currentBalance,
              total_spent: 0,
              subscription: currentSub,
            },
            header: {},
          };
        }
        if (opts.url.endsWith('/api/me/referral')) {
          return {
            statusCode: 200,
            data: {
              referral_code: 'GROWTH7',
              share_url: 'https://dotamoment.test/?ref=GROWTH7',
              referred_by: '',
              reward_inviter: 20,
              reward_invitee: 10,
              stats: { invited_count: 3, rewarded_count: 3, total_earned_credits: 90 },
              milestones: [
                {
                  key: 'invite_3',
                  target_count: 3,
                  reward_kind: 'credits',
                  reward_value: 30,
                  reward_label: '+30 积分',
                  unlocked: true,
                },
                {
                  key: 'invite_10',
                  target_count: 10,
                  reward_kind: 'trial_sub',
                  reward_value: 7,
                  reward_label: '7天体验月卡',
                  unlocked: false,
                },
              ],
              next_milestone: {
                key: 'invite_10',
                target_count: 10,
                remaining: 7,
                reward_label: '7天体验月卡',
              },
            },
            header: {},
          };
        }
        if (opts.url.endsWith('/api/promo/redeem') && opts.method === 'POST') {
          const code = String((opts.data as { code: string }).code || '');
          if (code === 'EXPIRED1') {
            return {
              statusCode: 400,
              data: { code: 'PROMO_EXPIRED', error: '该福利码已过期' },
              header: {},
            };
          }
          currentBalance = 50;
          currentSub = MOCK_TRIAL_SUB;
          return {
            statusCode: 200,
            data: {
              ok: true,
              code,
              reward_kind: 'trial_sub',
              credits_granted: 0,
              trial_days: 7,
              trial_quota: 10,
              balance: currentBalance,
              subscription: currentSub,
              message: '已获赠 7 天体验月卡（10 次配额）',
            },
            header: {},
          };
        }
        if (opts.url.endsWith('/api/me/watch') && opts.method === 'GET') {
          return {
            statusCode: 200,
            data: {
              watch: null,
              eligible: true,
              unread_count: 0,
              watcher_enabled: true,
              bound_steam32_id: 170896543,
              auto_rendered_today: 0,
            },
            header: {},
          };
        }
        if (opts.url.endsWith('/api/me/watch') && opts.method === 'PUT') {
          const body = opts.data as Record<string, unknown>;
          watchPuts.push(body);
          return {
            statusCode: 200,
            data: {
              ok: true,
              eligible: true,
              auto_rendered_today: 0,
              watch: {
                user_id: 'u_mp_growth',
                steam32_id: Number(body.steam32_id),
                enabled: Boolean(body.enabled),
                min_kills: Number(body.min_kills),
                notify_wechat: false,
                auto_render: Boolean(body.auto_render),
                auto_render_daily_limit: Number(body.auto_render_daily_limit || 2),
                email_notify: Boolean(body.email_notify),
                last_seen_match_id: 0,
                created_at: '2026-12-24T00:00:00Z',
                updated_at: '2026-12-24T00:00:00Z',
              },
            },
            header: {},
          };
        }
        if (opts.url.endsWith('/api/analytics/events') && opts.method === 'POST') {
          const evts = (opts.data as { events: Array<{ event_name: string }> }).events || [];
          analyticsEvents.push(...evts.map((e) => e.event_name));
          return { statusCode: 200, data: { ok: true, accepted: evts.length }, header: {} };
        }
        return { statusCode: 200, data: { items: [], total: 0 }, header: {} };
      });

      const billing = await loadPageInstance('../miniprogram/pages/billing/index.ts');
      const { setDefaultAdapter: setFreshAdapter } = await import('../miniprogram/services/wx_adapter');
      setFreshAdapter(adapter);

      await (billing.loadAll as (force?: boolean) => Promise<void>)(true);

      // Referral milestones populated
      expect((billing.data.referralMilestones as unknown[]).length).toBe(2);
      expect(billing.data.referralProgressPct).toBe(30);
      expect(String(billing.data.referralNextText)).toContain('7 位好友');
      expect(String(billing.data.referralNextText)).toContain('7天体验月卡');

      // Failed promo redeem surfaces promoError
      (billing.onPromoCodeInput as (e: unknown) => void)({ detail: { value: 'expired1' } });
      await (billing.handleRedeemPromoCode as () => Promise<void>)();
      expect(billing.data.promoError).toBe('该福利码已过期');
      expect(billing.data.subscription).toBeNull();

      // Valid promo redeem grants trial sub, clears input, tracks promo_redeem, refreshes state
      (billing.onPromoCodeInput as (e: unknown) => void)({ detail: { value: 'TRIAL7D' } });
      await (billing.handleRedeemPromoCode as () => Promise<void>)();
      expect(billing.data.promoCodeInput).toBe('');
      expect(billing.data.promoError).toBe('');
      expect(String(billing.data.promoMessage)).toContain('7 天体验月卡');
      expect((billing.data.subscription as Subscription)?.subscription_id).toBe('sub_trial_1');
      expect(billing.data.planName).toBe('创作者体验卡');
      expect(analyticsEvents).toContain('promo_redeem');

      // Watcher auto-render & email notify settings included in PUT payload when toggled
      (billing.onWatchEnabledChange as (e: unknown) => void)({ detail: { value: true } });
      (billing.onWatchAutoRenderChange as (e: unknown) => void)({ detail: { value: true } });
      (billing.onSelectWatchDailyLimit as (e: unknown) => void)({
        currentTarget: { dataset: { limit: 3 } },
      });
      (billing.onWatchEmailNotifyChange as (e: unknown) => void)({ detail: { value: true } });
      await (billing.handleSaveWatchConfig as () => Promise<void>)();
      expect(watchPuts.at(-1)).toEqual({
        steam32_id: 170896543,
        enabled: true,
        min_kills: 10,
        auto_render: true,
        auto_render_daily_limit: 3,
        email_notify: true,
      });
    });
  });

  describe('Pages: Jobs showcase publish toggle & creator recap banner', () => {
    it('loads 30-day creator recap when logged in and toggles publish/unpublish on done jobs', async () => {
      let publishState = false;
      const doneJob: Job = {
        job_id: 'j_pub_1',
        match_id: 9012345678,
        steam32_id: 170896543,
        template_id: 'phonk-montage-9x16',
        priority: 1,
        queue_position: 0,
        status: 'done',
        stage: 'rendered',
        progress: 100,
        video_url: '/api/jobs/j_pub_1/video',
        poster_url: '/api/jobs/j_pub_1/poster',
        is_public: false,
        is_featured: false,
        view_count: 15,
        like_count: 4,
        created_at: '2026-12-24T00:00:00Z',
        updated_at: '2026-12-24T00:02:00Z',
      };

      const { adapter, showToastSpy } = createHarnessAdapter((opts) => {
        if (opts.url.includes('/api/jobs?limit=')) {
          return { statusCode: 200, data: [doneJob], header: {} };
        }
        if (opts.url.endsWith('/api/me/recap?days=30')) {
          return {
            statusCode: 200,
            data: {
              days: 30,
              total_jobs: 8,
              done_jobs: 7,
              total_clips: 22,
              total_views: 310,
              total_likes: 45,
              top_heroes: [
                { hero_name: 'npc_dota_hero_rubick', hero_cn: '拉比克', count: 4, wins: 3, avg_kills: 9.5 },
              ],
              top_clips: [],
              favorite_template: { template_id: 'phonk-montage-9x16', count: 5 },
              weekly_trend: [],
            },
            header: {},
          };
        }
        if (opts.url.endsWith('/api/jobs/j_pub_1/publish') && opts.method === 'PATCH') {
          publishState = Boolean((opts.data as { is_public: boolean }).is_public);
          return {
            statusCode: 200,
            data: {
              ok: true,
              job_id: 'j_pub_1',
              is_public: publishState,
              is_featured: false,
              pending_review: publishState,
            },
            header: {},
          };
        }
        return { statusCode: 200, data: { ok: true }, header: {} };
      });

      const jobsPage = await loadPageInstance('../miniprogram/pages/jobs/index.ts');
      const { setDefaultAdapter: setFreshAdapter } = await import('../miniprogram/services/wx_adapter');
      setFreshAdapter(adapter);

      await Promise.all([
        (jobsPage.loadJobs as () => Promise<void>)(),
        (jobsPage.loadRecap as () => Promise<void>)(),
      ]);

      expect((jobsPage.data.recap as CreatorRecapResponse)?.done_jobs).toBe(7);
      expect(String(jobsPage.data.recapTopHeroText)).toContain('拉比克');
      expect(jobsPage.data.recapFavoriteTemplateName).toBe('Phonk 暗黑踩点 (9:16)');

      const mappedBefore = jobsPage.data.jobs as Array<Record<string, unknown>>;
      expect(mappedBefore[0].isPublic).toBe(false);
      expect(mappedBefore[0].viewCount).toBe(15);
      expect(mappedBefore[0].likeCount).toBe(4);

      // Publish to showcase (pending review)
      await (jobsPage.handleTogglePublish as (e: unknown) => Promise<void>)({
        currentTarget: { dataset: { jobId: 'j_pub_1' } },
      });
      expect((jobsPage.data.jobs as Array<Record<string, unknown>>)[0].isPublic).toBe(true);
      expect(showToastSpy).toHaveBeenCalledWith(
        expect.objectContaining({ title: expect.stringContaining('审核') }),
      );

      // Unpublish from showcase
      await (jobsPage.handleTogglePublish as (e: unknown) => Promise<void>)({
        currentTarget: { dataset: { jobId: 'j_pub_1' } },
      });
      expect((jobsPage.data.jobs as Array<Record<string, unknown>>)[0].isPublic).toBe(false);
      expect(showToastSpy).toHaveBeenCalledWith(
        expect.objectContaining({ title: expect.stringContaining('撤回') }),
      );
    });
  });

  describe('Pages: Share view/like/clone CTA & Studio bgm/callout carry-over + watch auto_job_id', () => {
    it('records showcase view on done job, toggles like, and carries template + bgm + callout into Studio', async () => {
      let viewCalls = 0;
      let likeState = false;
      let likeCount = 12;

      const doneShareJob: Job = {
        job_id: 'j_share_growth',
        match_id: 909888777,
        steam32_id: 170896543,
        template_id: 'phonk-montage-9x16',
        render_options: {
          bgm: 'hype',
          show_callout: false,
          quality: 'high',
        },
        priority: 1,
        queue_position: 0,
        status: 'done',
        stage: 'rendered',
        progress: 100,
        video_url: '/api/jobs/j_share_growth/video',
        poster_url: '/api/jobs/j_share_growth/poster',
        view_count: 40,
        like_count: 12,
        liked_by_me: false,
        created_at: '2026-12-24T00:00:00Z',
        updated_at: '2026-12-24T00:02:00Z',
      };

      const { adapter, store } = createHarnessAdapter((opts) => {
        if (opts.url.includes('/api/jobs/j_share_growth')) {
          return { statusCode: 200, data: doneShareJob, header: {} };
        }
        if (opts.url.endsWith('/api/showcase/j_share_growth/view?t=st_g') && opts.method === 'POST') {
          viewCalls += 1;
          return {
            statusCode: 200,
            data: { ok: true, job_id: 'j_share_growth', view_count: 41 },
            header: {},
          };
        }
        if (opts.url.endsWith('/api/showcase/j_share_growth/like?t=st_g') && opts.method === 'POST') {
          likeState = Boolean((opts.data as { like?: boolean }).like);
          likeCount = likeState ? 13 : 12;
          return {
            statusCode: 200,
            data: { ok: true, job_id: 'j_share_growth', liked: likeState, like_count: likeCount },
            header: {},
          };
        }
        if (opts.url.endsWith('/api/auth/me')) {
          return { statusCode: 200, data: makeAuthMe(), header: {} };
        }
        if (opts.url.endsWith('/api/templates')) {
          return {
            statusCode: 200,
            data: { default_template_id: 'cinema-combat-16x9', templates: TEMPLATES },
            header: {},
          };
        }
        if (opts.url.includes('/api/me/watch/alerts')) {
          return {
            statusCode: 200,
            data: {
              items: [
                {
                  alert_id: 101,
                  user_id: 'u_mp_growth',
                  match_id: 909888777,
                  steam32_id: 170896543,
                  hero_cn: '影魔',
                  kills: 18,
                  deaths: 2,
                  assists: 11,
                  win: true,
                  reason: '18杀超神对局',
                  status: 'rendered',
                  auto_job_id: 'j_auto_99',
                  created_at: '2026-12-24T01:00:00Z',
                },
              ],
              unread_count: 1,
            },
            header: {},
          };
        }
        if (opts.url.endsWith('/api/me/presets')) {
          return { statusCode: 200, data: { items: [], max_presets: 10 }, header: {} };
        }
        if (opts.url.endsWith('/api/billing/estimate')) {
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
              available_credits: 50,
              sub_quota_remaining: 0,
            },
            header: {},
          };
        }
        return { statusCode: 200, data: { ok: true }, header: {} };
      });

      const sharePage = await loadPageInstance('../miniprogram/pages/share/index.ts');
      const { setDefaultAdapter: setShareAdapter } = await import('../miniprogram/services/wx_adapter');
      setShareAdapter(adapter);

      await (sharePage.loadSharedJob as (id: string, t: string, ref: string) => Promise<void>)(
        'j_share_growth',
        'st_g',
        '',
      );
      await Promise.resolve();
      await Promise.resolve();

      expect(viewCalls).toBe(1);
      expect(sharePage.data.viewCount).toBe(41);
      expect(sharePage.data.likeCount).toBe(12);
      expect(sharePage.data.likedByMe).toBe(false);

      // Toggle Like ON then OFF
      await (sharePage.handleToggleLike as () => Promise<void>)();
      expect(sharePage.data.likedByMe).toBe(true);
      expect(sharePage.data.likeCount).toBe(13);

      await (sharePage.handleToggleLike as () => Promise<void>)();
      expect(sharePage.data.likedByMe).toBe(false);
      expect(sharePage.data.likeCount).toBe(12);

      // Click "做同款" -> populates globalData & storage with template, bgm, callout
      (sharePage.handleMakeSame as () => void)();
      expect(globalData.pendingTemplateId).toBe('phonk-montage-9x16');
      expect(globalData.pendingBgm).toBe('hype');
      expect(globalData.pendingShowCallout).toBe(false);
      expect(JSON.parse(store.get(STORAGE_KEYS.PENDING_CLONE_OPTIONS) || '{}')).toEqual({
        template: 'phonk-montage-9x16',
        bgm: 'hype',
        callout: false,
      });
      expect(switchTabSpy).toHaveBeenCalledWith({ url: '/pages/studio/index' });

      // Studio onShow consumes template + bgm + callout from globalData/storage
      const studio = await loadPageInstance('../miniprogram/pages/studio/index.ts');
      const { setDefaultAdapter: setStudioAdapter } = await import('../miniprogram/services/wx_adapter');
      setStudioAdapter(adapter);

      studio.setData({
        templates: TEMPLATES,
        templatesLoaded: true,
        selectedTemplateId: 'cinema-combat-16x9',
        bgm: '',
        showCallout: true,
      });

      (studio.onShow as () => void)();
      expect(studio.data.selectedTemplateId).toBe('phonk-montage-9x16');
      expect(studio.data.bgm).toBe('hype');
      expect(studio.data.showCallout).toBe(false);
      expect(globalData.pendingTemplateId).toBe('');
      expect(globalData.pendingBgm).toBeNull();
      expect(globalData.pendingShowCallout).toBeNull();
      expect(store.has(STORAGE_KEYS.PENDING_CLONE_OPTIONS)).toBe(false);

      // Also verify Studio onLoad query params (?template=...&bgm=edm&callout=0) + watch alert auto_job_id
      const studioFromQuery = await loadPageInstance('../miniprogram/pages/studio/index.ts');
      const { setDefaultAdapter: setStudioQueryAdapter } = await import(
        '../miniprogram/services/wx_adapter'
      );
      setStudioQueryAdapter(adapter);

      (studioFromQuery.onLoad as (q: Record<string, string>) => void)({
        template: 'phonk-montage-9x16',
        bgm: 'edm',
        callout: '0',
      });
      expect(studioFromQuery.data.bgm).toBe('edm');
      expect(studioFromQuery.data.showCallout).toBe(false);
      expect(globalData.pendingTemplateId).toBe('phonk-montage-9x16');

      await (studioFromQuery.loadWatchAlerts as () => Promise<void>)();
      const watchAlerts = studioFromQuery.data.watchAlerts as Array<{ auto_job_id?: string }>;
      expect(watchAlerts[0]?.auto_job_id).toBe('j_auto_99');

      (studioFromQuery.goToJobs as () => void)();
      expect(switchTabSpy).toHaveBeenCalledWith({ url: '/pages/jobs/index' });
    });
  });
});

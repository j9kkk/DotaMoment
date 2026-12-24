import type { DotaMomentGlobalData } from '../../app';
import type {
  AuthMeResponse,
  LedgerEntry,
  Order,
  PricingSummary,
  ReferralInfoResponse,
  ReferralMilestone,
  SKU,
  Subscription,
  UpdateWatchRequest,
  User,
  WatchStatusResponse,
} from '../../types/api';
import { trackEvent } from '../../services/analytics';
import {
  cancelOrder,
  checkWatchNow,
  getBillingBalance,
  getBillingLedger,
  getBillingPlans,
  getOrder,
  getWatchConfig,
  listOrders,
  redeemPromoCode,
  updateWatchConfig,
} from '../../services/api';
import {
  bindMiniprogramToCurrentAccount,
  bindReferral,
  devLogin,
  ensureLogin,
  getPendingRefCode,
  getReferralInfo,
  loginWithEmail,
  logout,
} from '../../services/auth';
import { ApiError } from '../../services/request';
import { isPlaceholderApiBaseUrl } from '../../services/config';
import {
  fmtDateTimeValue,
  fmtISOTime,
  fmtYuan,
  formatLedgerEntry,
  ledgerKindText,
  orderStatusText,
  planNameText,
} from '../../services/format';
import { payForSKU } from '../../services/payment';
import { getDefaultAdapter } from '../../services/wx_adapter';

interface PlanViewItem extends SKU {
  priceText: string;
}

interface PricingItem {
  label: string;
  value: string;
}

interface LedgerViewItem extends LedgerEntry {
  kindLabel: string;
  displayTitle: string;
  deltaText: string;
  deltaTone: 'ok' | 'bad' | 'warn' | 'muted';
  balanceSummary: string;
  createdLabel: string;
}

interface OrderViewItem extends Order {
  amountText: string;
  statusLabel: string;
  createdLabel: string;
  isPending: boolean;
}

const WATCH_MIN_KILLS_MIN = 5;
const WATCH_MIN_KILLS_MAX = 30;
const WATCH_QUICK_KILLS = [8, 10, 12, 15];
const WATCH_DAILY_LIMITS = [1, 2, 3, 5];

function clampMinKills(val: number): number {
  const n = Math.round(Number(val) || 10);
  return Math.max(WATCH_MIN_KILLS_MIN, Math.min(WATCH_MIN_KILLS_MAX, n));
}

function clampDailyLimit(val: number): number {
  const n = Math.round(Number(val) || 2);
  return Math.max(1, Math.min(5, n));
}

interface ReferralMilestoneView extends ReferralMilestone {
  statusLabel: string;
}

function buildReferralMilestonesView(refInfo: ReferralInfoResponse | null): {
  milestones: ReferralMilestoneView[];
  nextText: string;
  progressPct: number;
} {
  if (!refInfo || !Array.isArray(refInfo.milestones) || refInfo.milestones.length === 0) {
    return { milestones: [], nextText: '', progressPct: 0 };
  }
  const milestones: ReferralMilestoneView[] = refInfo.milestones.map((m) => ({
    ...m,
    statusLabel: m.unlocked ? '已解锁' : `需 ${m.target_count} 人`,
  }));
  const rewarded = Number(refInfo.stats?.rewarded_count || 0);
  const next = refInfo.next_milestone || null;
  const maxTarget = milestones.reduce((acc, m) => Math.max(acc, Number(m.target_count || 0)), 0);
  const target = next && next.target_count > 0 ? next.target_count : maxTarget;
  const progressPct =
    target > 0 ? Math.max(0, Math.min(100, Math.round((rewarded / target) * 100))) : 0;
  const nextText = next
    ? `再邀请 ${next.remaining} 位好友达标即可解锁：${next.reward_label}`
    : '恭喜！已解锁全部邀请里程碑奖励';
  return { milestones, nextText, progressPct };
}

function buildPricingItems(pricing?: PricingSummary | null): PricingItem[] {
  if (!pricing || typeof pricing.base_render_credits !== 'number') {
    return [];
  }
  const items: PricingItem[] = [
    { label: '基础高光出片', value: `${pricing.base_render_credits} 积分/次` },
    { label: '同局母带复用', value: `${pricing.master_reuse_credits} 积分/次` },
  ];
  if (typeof pricing.premium_template_credits === 'number') {
    items.push({ label: '精品模板加价', value: `+${pricing.premium_template_credits} 积分` });
  }
  if (typeof pricing.quality_high_credits === 'number') {
    items.push({ label: '1080p60 原画', value: `+${pricing.quality_high_credits} 积分` });
  }
  if (typeof pricing.no_watermark_credits === 'number') {
    items.push({ label: '去除官方水印', value: `+${pricing.no_watermark_credits} 积分` });
  }
  if (typeof pricing.custom_tag_credits === 'number') {
    items.push({ label: '自定义角标', value: `+${pricing.custom_tag_credits} 积分` });
  }
  if (typeof pricing.custom_clips_credits === 'number') {
    items.push({ label: '手动/自定义选片', value: `+${pricing.custom_clips_credits} 积分` });
  }
  return items;
}

function resolveWatchDisabledState(params: {
  watcherServiceEnabled: boolean;
  eligible: boolean;
  boundSteam32: number;
}): { reason: string; action: '' | 'bind_steam' | 'upgrade' } {
  if (!params.watcherServiceEnabled) {
    return {
      reason: '当前服务未开启赛后自动监测，开关与立即检测暂不可用，请联系管理员开启。',
      action: '',
    };
  }
  if (!params.eligible) {
    return {
      reason: '赛后高光自动监测为创作者月卡/季卡专属权益，开通会员后即可开启。',
      action: 'upgrade',
    };
  }
  if (params.boundSteam32 <= 0) {
    return {
      reason: '请先前往工作台查询并绑定 Dota 2 Steam32 ID，绑定后即可开启自动监测。',
      action: 'bind_steam',
    };
  }
  return { reason: '', action: '' };
}

Page({
  data: {
    authEnabled: true,
    authenticated: false,
    isBanned: false,
    canDevLoginFallback: false,
    wechatMpEnabled: false,
    emailAuthEnabled: true,
    paymentProvider: 'sandbox',
    loggingIn: false,
    loadingPlans: false,
    loadError: '',

    user: null as User | null,
    isAdmin: false,
    unlimitedCredits: false,
    emailFormExpanded: false,
    emailInput: '',
    passwordInput: '',
    emailSubmitting: false,
    bindingWechat: false,
    loggingOut: false,

    balance: 0,
    frozen: 0,
    subscription: null as Subscription | null,
    planName: '',
    subExpiresText: '',

    plans: [] as PlanViewItem[],
    pricing: null as PricingSummary | null,
    pricingItems: [] as PricingItem[],
    payingSku: '',

    // Phase 3 / Phase 4: Watcher 赛后高光自动监测配置
    watchConfigured: false,
    watchEnabled: false,
    watchSavedEnabled: false,
    watchMinKills: 10,
    watchQuickKills: WATCH_QUICK_KILLS,
    watchAutoRender: false,
    watchAutoRenderDailyLimit: 2,
    watchDailyLimits: WATCH_DAILY_LIMITS,
    watchEmailNotify: false,
    watchAutoRenderedToday: 0,
    watchAutoOptionsPresent: false,
    watchAutoOptionsDirty: false,
    watchEligible: false,
    watcherServiceEnabled: true,
    watchBoundSteam32: 0,
    watchUnreadCount: 0,
    watchLastCheckedLabel: '',
    watchDisabledReason: '',
    watchDisabledAction: '' as '' | 'bind_steam' | 'upgrade',
    watchSaving: false,
    watchChecking: false,
    watchError: '',
    watchCheckResultText: '',

    // Stage A (v0.7-growth): 福利码兑换
    promoCodeInput: '',
    redeemingPromo: false,
    promoMessage: '',
    promoError: '',

    referral: null as ReferralInfoResponse | null,
    referralMilestones: [] as ReferralMilestoneView[],
    referralNextText: '',
    referralProgressPct: 0,
    bindRefInput: '',
    bindingRef: false,

    historyTab: 'ledger' as 'ledger' | 'orders',
    ledger: [] as LedgerViewItem[],
    orders: [] as OrderViewItem[],
    syncingOrderNo: '',
    cancellingOrderNo: '',
  },

  onShow() {
    void this.loadAll(false);
  },

  onPullDownRefresh() {
    void this.loadAll(true).finally(() => {
      wx.stopPullDownRefresh();
    });
  },

  handleRetryLoad() {
    void this.loadAll(true);
  },

  onShareAppMessage(): WechatMiniprogram.CustomShareContent {
    const refCode = this.data.referral?.referral_code || '';
    const path = refCode ? `/pages/studio/index?ref=${encodeURIComponent(refCode)}` : '/pages/studio/index';
    return {
      title: 'DotaMoment · 一键生成 Dota 2 暴走高光视频，送你免费积分！',
      path,
    };
  },

  async loadAll(force = false): Promise<void> {
    const adapter = getDefaultAdapter();
    if (isPlaceholderApiBaseUrl(adapter)) {
      this.setData({
        loadingPlans: false,
        loadError: '后端服务地址尚未配置（当前仍为占位域名），请配置真实 API 域名后重试。',
      });
      return;
    }

    this.setData({ loadingPlans: true, loadError: '' });
    try {
      const loginRes = await ensureLogin({
        adapter,
        pendingRefCode: getPendingRefCode(adapter),
        force,
      });
      const me: AuthMeResponse = loginRes.me;
      const app = getApp<DotaMomentGlobalData>();
      if (app?.globalData) {
        app.globalData.me = me.auth_error === 'SESSION_EXPIRED' && !me.authenticated ? null : me;
      }

      this.setData({
        authEnabled: me.auth_enabled !== false,
        authenticated: Boolean(me.authenticated),
        isBanned: me.auth_error === 'USER_BANNED',
        canDevLoginFallback: loginRes.canDevLoginFallback,
        wechatMpEnabled: Boolean(me.features?.wechat_mp_enabled),
        emailAuthEnabled: me.features?.email_auth_enabled !== false,
        paymentProvider: me.features?.payment_provider || 'sandbox',
        user: me.user,
        isAdmin: me.user?.role === 'admin',
        unlimitedCredits: Boolean(me.unlimited_credits),
        balance: me.balance || 0,
        frozen: me.frozen || 0,
        subscription: me.subscription,
        planName: me.subscription ? planNameText(me.subscription.plan_code) : '',
        subExpiresText: me.subscription ? fmtISOTime(me.subscription.expires_at) : '',
      });

      const plansRes = await getBillingPlans(adapter);
      const pricing = plansRes.pricing || null;
      this.setData({
        plans: (plansRes.plans || []).map((p) => ({
          ...p,
          priceText: fmtYuan(p.amount_fen),
        })),
        pricing,
        pricingItems: buildPricingItems(pricing),
      });

      if (me.authenticated) {
        const [bal, refInfo, ledgerRes, ordersRes, watchRes] = await Promise.all([
          getBillingBalance(adapter),
          getReferralInfo(adapter).catch(() => null),
          getBillingLedger(30, 0, adapter).catch(() => ({ items: [], total: 0, limit: 30, offset: 0 })),
          listOrders(20, 0, adapter).catch(() => ({ items: [], total: 0 })),
          getWatchConfig(adapter).catch(() => null),
        ]);

        const milestoneView = buildReferralMilestonesView(refInfo);
        this.setData({
          balance: bal.balance,
          frozen: bal.frozen,
          unlimitedCredits: Boolean(bal.unlimited_credits ?? me.unlimited_credits),
          subscription: bal.subscription,
          planName: bal.subscription ? planNameText(bal.subscription.plan_code) : '',
          subExpiresText: bal.subscription ? fmtISOTime(bal.subscription.expires_at) : '',
          referral: refInfo,
          referralMilestones: milestoneView.milestones,
          referralNextText: milestoneView.nextText,
          referralProgressPct: milestoneView.progressPct,
          ledger: (ledgerRes.items || []).map((item) => {
            const formatted = formatLedgerEntry(item);
            return {
              ...item,
              kindLabel: ledgerKindText(item.kind),
              displayTitle: formatted.title,
              deltaText: formatted.deltaText,
              deltaTone: formatted.tone,
              balanceSummary: formatted.balanceSummary,
              createdLabel: fmtISOTime(item.created_at),
            };
          }),
          orders: (ordersRes.items || []).map((o) => ({
            ...o,
            amountText: fmtYuan(o.amount_fen),
            statusLabel: orderStatusText(o.status),
            createdLabel: fmtISOTime(o.created_at),
            isPending: o.status === 'pending',
          })),
        });
        this.applyWatchStatus(watchRes, me);
      } else {
        const watchRes =
          me.auth_enabled === false ? await getWatchConfig(adapter).catch(() => null) : null;
        this.setData({
          referral: null,
          referralMilestones: [],
          referralNextText: '',
          referralProgressPct: 0,
          ledger: [],
          orders: [],
        });
        if (watchRes) {
          this.applyWatchStatus(watchRes, me);
        } else {
          this.resetWatchState();
        }
      }
    } catch (err) {
      this.setData({
        loadError: err instanceof Error ? err.message : '网络异常，加载套餐失败，请点击重试',
      });
    } finally {
      this.setData({ loadingPlans: false });
    }
  },

  applyWatchStatus(watchRes: WatchStatusResponse | null, me?: AuthMeResponse | null) {
    if (!watchRes) {
      this.resetWatchState();
      return;
    }
    const watcherServiceEnabled =
      typeof watchRes.watcher_enabled === 'boolean'
        ? watchRes.watcher_enabled
        : me?.features?.watcher_enabled !== false;
    const boundSteam32 =
      Number(watchRes.bound_steam32_id || 0) ||
      Number(watchRes.watch?.steam32_id || 0) ||
      Number(me?.user?.steam32_id || 0) ||
      Number(this.data.user?.steam32_id || 0);
    const eligible = Boolean(watchRes.eligible);
    const disabledState = resolveWatchDisabledState({
      watcherServiceEnabled,
      eligible,
      boundSteam32,
    });
    const lastCheckedRaw = watchRes.watch?.last_checked_at ?? watchRes.last_checked_at ?? null;
    const savedEnabled = Boolean(watchRes.watch?.enabled);
    const hasAutoFields = Boolean(
      watchRes.watch &&
        (typeof watchRes.watch.auto_render === 'boolean' ||
          typeof watchRes.watch.auto_render_daily_limit === 'number' ||
          typeof watchRes.watch.email_notify === 'boolean'),
    );

    this.setData({
      watchConfigured: Boolean(watchRes.watch),
      watchEnabled: savedEnabled,
      watchSavedEnabled: savedEnabled,
      watchMinKills: clampMinKills(watchRes.watch?.min_kills ?? 10),
      watchAutoRender: Boolean(watchRes.watch?.auto_render),
      watchAutoRenderDailyLimit: clampDailyLimit(watchRes.watch?.auto_render_daily_limit ?? 2),
      watchEmailNotify: Boolean(watchRes.watch?.email_notify),
      watchAutoRenderedToday: Number(
        watchRes.auto_rendered_today ?? watchRes.watch?.auto_rendered_today ?? 0,
      ),
      watchAutoOptionsPresent: hasAutoFields,
      watchAutoOptionsDirty: false,
      watchEligible: eligible,
      watcherServiceEnabled,
      watchBoundSteam32: boundSteam32,
      watchUnreadCount: Number(watchRes.unread_count || 0),
      watchLastCheckedLabel: lastCheckedRaw ? fmtDateTimeValue(lastCheckedRaw) : '',
      watchDisabledReason: disabledState.reason,
      watchDisabledAction: disabledState.action,
      watchError: '',
    });
  },

  resetWatchState() {
    this.setData({
      watchConfigured: false,
      watchEnabled: false,
      watchSavedEnabled: false,
      watchMinKills: 10,
      watchAutoRender: false,
      watchAutoRenderDailyLimit: 2,
      watchEmailNotify: false,
      watchAutoRenderedToday: 0,
      watchAutoOptionsPresent: false,
      watchAutoOptionsDirty: false,
      watchEligible: false,
      watcherServiceEnabled: true,
      watchBoundSteam32: 0,
      watchUnreadCount: 0,
      watchLastCheckedLabel: '',
      watchDisabledReason: '',
      watchDisabledAction: '',
      watchSaving: false,
      watchChecking: false,
      watchError: '',
      watchCheckResultText: '',
    });
  },

  async handleRetryLogin() {
    const adapter = getDefaultAdapter();
    if (!this.data.wechatMpEnabled && !this.data.canDevLoginFallback) {
      if (this.data.emailAuthEnabled) {
        this.setData({ emailFormExpanded: true });
        await adapter.showToast({
          title: '当前环境未开启微信登录，请使用邮箱账号登录',
          icon: 'none',
        });
      } else {
        await adapter.showToast({
          title: '当前环境未开启小程序微信授权登录',
          icon: 'none',
        });
      }
      return;
    }
    this.setData({ loggingIn: true });
    try {
      await this.loadAll(true);
    } finally {
      this.setData({ loggingIn: false });
    }
  },

  handleOpenEmailLogin() {
    this.setData({ emailFormExpanded: true });
  },

  async handleDevLogin() {
    const adapter = getDefaultAdapter();
    this.setData({ loggingIn: true });
    try {
      await devLogin(
        {
          username: 'mp_sandbox_player',
          nickname: '小程序体验玩家',
          initial_credits: 100,
        },
        adapter,
      );
      await this.loadAll(true);
      await adapter.showToast({ title: '沙箱登录成功', icon: 'success' });
    } catch (err) {
      await adapter.showToast({
        title: err instanceof Error ? err.message : '登录失败',
        icon: 'none',
      });
    } finally {
      this.setData({ loggingIn: false });
    }
  },

  onToggleEmailForm() {
    this.setData({ emailFormExpanded: !this.data.emailFormExpanded });
  },

  onEmailInput(e: WechatMiniprogram.CustomEvent<{ value: string }>) {
    this.setData({ emailInput: e.detail.value || '' });
  },

  onPasswordInput(e: WechatMiniprogram.CustomEvent<{ value: string }>) {
    this.setData({ passwordInput: e.detail.value || '' });
  },

  async handleEmailLoginAndBind() {
    const adapter = getDefaultAdapter();
    const email = this.data.emailInput.trim();
    const password = this.data.passwordInput;
    if (!email) {
      await adapter.showToast({ title: '请输入 Web 端注册邮箱', icon: 'none' });
      return;
    }
    if (!password) {
      await adapter.showToast({ title: '请输入登录密码', icon: 'none' });
      return;
    }

    this.setData({ emailSubmitting: true });
    try {
      const loginRes = await loginWithEmail(email, password, adapter);
      let toastTitle = 'Web 邮箱账号登录成功';
      let bindWarning = '';

      if (loginRes.me.features?.wechat_mp_enabled && !loginRes.me.user?.wechat_bound) {
        try {
          await bindMiniprogramToCurrentAccount(adapter);
          toastTitle = '已登录并绑定当前微信，双端权益已打通';
        } catch (bindErr) {
          if (bindErr instanceof ApiError && bindErr.code === 'WECHAT_ALREADY_BOUND') {
            bindWarning = '当前微信已绑定其他账号，已为您切换登录邮箱账号（如需换绑请先在 Web 端解绑微信）。';
          } else {
            bindWarning =
              bindErr instanceof Error
                ? `邮箱已登录，但绑定微信失败：${bindErr.message}`
                : '邮箱已登录，绑定微信暂未成功，可稍后重试。';
          }
        }
      }

      this.setData({
        emailFormExpanded: false,
        passwordInput: '',
      });
      await this.loadAll(true);

      if (bindWarning) {
        await adapter.showModal({
          title: '邮箱账号已登录',
          content: bindWarning,
          showCancel: false,
          confirmText: '我知道了',
        });
      } else {
        await adapter.showToast({ title: toastTitle, icon: 'success' });
      }
    } catch (err) {
      await adapter.showToast({
        title: err instanceof Error ? err.message : '邮箱登录失败，请检查账号密码',
        icon: 'none',
      });
    } finally {
      this.setData({ emailSubmitting: false });
    }
  },

  async handleBindCurrentWechat() {
    const adapter = getDefaultAdapter();
    if (!this.data.authenticated || this.data.bindingWechat) return;
    this.setData({ bindingWechat: true });
    try {
      await bindMiniprogramToCurrentAccount(adapter);
      await this.loadAll(true);
      await adapter.showToast({ title: '已绑定当前小程序微信', icon: 'success' });
    } catch (err) {
      await adapter.showToast({
        title: err instanceof Error ? err.message : '绑定微信失败',
        icon: 'none',
      });
    } finally {
      this.setData({ bindingWechat: false });
    }
  },

  async handleLogout() {
    const adapter = getDefaultAdapter();
    if (this.data.loggingOut) return;

    const modal = await adapter.showModal({
      title: '退出/切换账号',
      content: '确认退出当前账号？退出后可重新使用微信登录或关联其他 Web 邮箱账号。',
      confirmText: '确认退出',
      cancelText: '取消',
    });
    if (!modal.confirm) return;

    this.setData({ loggingOut: true });
    try {
      await logout(adapter).catch(() => ({ ok: false }));
      this.setData({
        authenticated: false,
        isBanned: false,
        user: null,
        isAdmin: false,
        unlimitedCredits: false,
        balance: 0,
        frozen: 0,
        subscription: null,
        planName: '',
        subExpiresText: '',
        referral: null,
        referralMilestones: [],
        referralNextText: '',
        referralProgressPct: 0,
        promoCodeInput: '',
        promoMessage: '',
        promoError: '',
        ledger: [],
        orders: [],
        emailFormExpanded: true,
        passwordInput: '',
      });
      this.resetWatchState();
      await adapter.showToast({ title: '已退出当前账号', icon: 'success' });
    } finally {
      this.setData({ loggingOut: false });
    }
  },

  async handleBuySku(e: WechatMiniprogram.CustomEvent<unknown, { sku: string }>) {
    const adapter = getDefaultAdapter();
    if (!this.data.authenticated) {
      await adapter.showToast({ title: '请先登录后再购买', icon: 'none' });
      return;
    }

    const skuCode = e.currentTarget.dataset.sku;
    const plan = this.data.plans.find((p) => p.sku === skuCode);
    if (!plan) return;

    this.setData({ payingSku: skuCode });
    try {
      const result = await payForSKU(
        {
          sku: plan.sku,
          skuName: plan.name,
          amountFen: plan.amount_fen,
          paymentProvider: this.data.paymentProvider,
        },
        adapter,
      );

      if (result.paid) {
        await adapter.showToast({ title: '支付成功，权益已到账', icon: 'success' });
        await this.loadAll(true);
      } else if (result.cancelled) {
        await adapter.showToast({ title: result.message || '已取消支付', icon: 'none' });
      } else {
        await adapter.showToast({ title: result.message || '订单确认中', icon: 'none' });
        await this.loadAll(true);
      }
    } catch (err) {
      await adapter.showToast({
        title: err instanceof Error ? err.message : '支付失败',
        icon: 'none',
      });
    } finally {
      this.setData({ payingSku: '' });
    }
  },

  async handleCopyRefCode() {
    const code = this.data.referral?.referral_code;
    if (!code) return;
    await getDefaultAdapter().setClipboardData(code);
  },

  onPromoCodeInput(e: WechatMiniprogram.CustomEvent<{ value: string }>) {
    this.setData({
      promoCodeInput: e.detail.value || '',
      promoError: '',
      promoMessage: '',
    });
  },

  async handleRedeemPromoCode() {
    const adapter = getDefaultAdapter();
    if (this.data.redeemingPromo) return;
    if (!this.data.authenticated) {
      await adapter.showToast({ title: '请先登录后再兑换福利码', icon: 'none' });
      return;
    }

    const code = this.data.promoCodeInput.trim().toUpperCase();
    if (!code) {
      this.setData({ promoError: '请输入福利码', promoMessage: '' });
      await adapter.showToast({ title: '请输入福利码', icon: 'none' });
      return;
    }

    this.setData({ redeemingPromo: true, promoError: '', promoMessage: '' });
    try {
      const res = await redeemPromoCode(code, adapter);
      const rewardMsg =
        res.message ||
        (res.reward_kind === 'trial_sub'
          ? `兑换成功！已获得 ${res.trial_days} 天体验月卡（${res.trial_quota} 次配额）`
          : `兑换成功！已到账 ${res.credits_granted} 积分`);

      this.setData({
        promoCodeInput: '',
        promoMessage: rewardMsg,
        promoError: '',
        balance: typeof res.balance === 'number' ? res.balance : this.data.balance,
        subscription: res.subscription !== undefined ? res.subscription : this.data.subscription,
        planName: res.subscription ? planNameText(res.subscription.plan_code) : this.data.planName,
        subExpiresText: res.subscription
          ? fmtISOTime(res.subscription.expires_at)
          : this.data.subExpiresText,
      });

      void trackEvent(
        {
          event_name: 'promo_redeem',
          source: 'miniprogram',
          meta: {
            code: res.code || code,
            reward_kind: res.reward_kind,
            credits_granted: res.credits_granted,
            trial_days: res.trial_days,
          },
        },
        adapter,
      );

      await adapter.showToast({ title: '福利码兑换成功', icon: 'success' });
      await this.loadAll(true);
    } catch (err) {
      const msg = err instanceof Error ? err.message : '福利码兑换失败，请检查后重试';
      this.setData({ promoError: msg, promoMessage: '' });
      await adapter.showToast({ title: msg, icon: 'none' });
    } finally {
      this.setData({ redeemingPromo: false });
    }
  },

  onBindRefInput(e: WechatMiniprogram.CustomEvent<{ value: string }>) {
    this.setData({ bindRefInput: e.detail.value || '' });
  },

  async handleBindReferral() {
    const adapter = getDefaultAdapter();
    const code = this.data.bindRefInput.trim().toUpperCase();
    if (!code) {
      await adapter.showToast({ title: '请输入好友邀请码', icon: 'none' });
      return;
    }
    this.setData({ bindingRef: true });
    try {
      const res = await bindReferral(code, adapter);
      await adapter.showToast({
        title: `已绑定邀请人：${res.inviter_nickname || res.inviter_user_id}`,
        icon: 'success',
      });
      this.setData({ bindRefInput: '' });
      await this.loadAll(true);
    } catch (err) {
      await adapter.showToast({
        title: err instanceof Error ? err.message : '绑定失败',
        icon: 'none',
      });
    } finally {
      this.setData({ bindingRef: false });
    }
  },

  onSwitchHistoryTab(e: WechatMiniprogram.CustomEvent<unknown, { tab: 'ledger' | 'orders' }>) {
    this.setData({ historyTab: e.currentTarget.dataset.tab });
  },

  async handleSyncOrder(e: WechatMiniprogram.CustomEvent<unknown, { orderNo: string }>) {
    const adapter = getDefaultAdapter();
    const orderNo = (e.currentTarget.dataset.orderNo || '').trim();
    if (!orderNo || this.data.syncingOrderNo || this.data.cancellingOrderNo) return;

    this.setData({ syncingOrderNo: orderNo });
    try {
      const res = await getOrder(orderNo, true, adapter);
      const latest = res.order;
      if (latest.status === 'paid') {
        await adapter.showToast({ title: '支付已到账，权益已同步', icon: 'success' });
        await this.loadAll(true);
      } else if (latest.status === 'closed' || latest.status === 'refunded') {
        await adapter.showToast({
          title: `订单状态：${orderStatusText(latest.status)}`,
          icon: 'none',
        });
        await this.loadAll(true);
      } else {
        this.setData({
          orders: this.data.orders.map((o) =>
            o.order_no === orderNo
              ? {
                  ...o,
                  ...latest,
                  amountText: fmtYuan(latest.amount_fen),
                  statusLabel: orderStatusText(latest.status),
                  createdLabel: fmtISOTime(latest.created_at),
                  isPending: latest.status === 'pending',
                }
              : o,
          ),
        });
        await adapter.showToast({ title: '订单仍在待支付状态', icon: 'none' });
      }
    } catch (err) {
      await adapter.showToast({
        title: err instanceof Error ? err.message : '查询订单结果失败',
        icon: 'none',
      });
    } finally {
      this.setData({ syncingOrderNo: '' });
    }
  },

  async handleCancelOrder(e: WechatMiniprogram.CustomEvent<unknown, { orderNo: string }>) {
    const adapter = getDefaultAdapter();
    const orderNo = (e.currentTarget.dataset.orderNo || '').trim();
    if (!orderNo || this.data.cancellingOrderNo || this.data.syncingOrderNo) return;

    const modal = await adapter.showModal({
      title: '取消待支付订单',
      content: `确认取消订单 ${orderNo}？取消后订单将关闭。`,
      confirmText: '确认取消',
      cancelText: '再等等',
    });
    if (!modal.confirm) return;

    this.setData({ cancellingOrderNo: orderNo });
    try {
      const res = await cancelOrder(orderNo, adapter);
      const updated = res.order;
      this.setData({
        orders: this.data.orders.map((o) =>
          o.order_no === orderNo
            ? {
                ...o,
                ...updated,
                amountText: fmtYuan(updated.amount_fen),
                statusLabel: orderStatusText(updated.status),
                createdLabel: fmtISOTime(updated.created_at),
                isPending: updated.status === 'pending',
              }
            : o,
        ),
      });
      await adapter.showToast({ title: '订单已取消', icon: 'success' });
      await this.loadAll(true);
    } catch (err) {
      await adapter.showToast({
        title: err instanceof Error ? err.message : '取消订单失败',
        icon: 'none',
      });
      await this.loadAll(true).catch(() => {});
    } finally {
      this.setData({ cancellingOrderNo: '' });
    }
  },

  onWatchEnabledChange(e: WechatMiniprogram.CustomEvent<{ value: boolean }>) {
    const adapter = getDefaultAdapter();
    const next = Boolean(e.detail.value);
    if (next && this.data.watchDisabledReason) {
      this.setData({ watchEnabled: false });
      void adapter.showToast({ title: this.data.watchDisabledReason, icon: 'none' });
      return;
    }
    this.setData({ watchEnabled: next, watchError: '' });
  },

  onStepWatchMinKills(e: WechatMiniprogram.CustomEvent<unknown, { delta: number | string }>) {
    const delta = Number(e.currentTarget.dataset.delta || 0);
    const next = clampMinKills(this.data.watchMinKills + delta);
    this.setData({ watchMinKills: next, watchError: '' });
  },

  onSelectWatchMinKills(e: WechatMiniprogram.CustomEvent<unknown, { kills: number | string }>) {
    const next = clampMinKills(Number(e.currentTarget.dataset.kills || 10));
    this.setData({ watchMinKills: next, watchError: '' });
  },

  onWatchAutoRenderChange(e: WechatMiniprogram.CustomEvent<{ value: boolean }>) {
    const adapter = getDefaultAdapter();
    const next = Boolean(e.detail.value);
    if (next && this.data.watchDisabledReason) {
      this.setData({ watchAutoRender: false });
      void adapter.showToast({ title: this.data.watchDisabledReason, icon: 'none' });
      return;
    }
    this.setData({ watchAutoRender: next, watchAutoOptionsDirty: true, watchError: '' });
  },

  onSelectWatchDailyLimit(e: WechatMiniprogram.CustomEvent<unknown, { limit: number | string }>) {
    const next = clampDailyLimit(Number(e.currentTarget.dataset.limit || 2));
    this.setData({ watchAutoRenderDailyLimit: next, watchAutoOptionsDirty: true, watchError: '' });
  },

  onWatchEmailNotifyChange(e: WechatMiniprogram.CustomEvent<{ value: boolean }>) {
    this.setData({
      watchEmailNotify: Boolean(e.detail.value),
      watchAutoOptionsDirty: true,
      watchError: '',
    });
  },

  async handleSaveWatchConfig() {
    const adapter = getDefaultAdapter();
    if (this.data.watchSaving) return;

    if (this.data.watchEnabled && this.data.watchDisabledReason) {
      await adapter.showToast({ title: this.data.watchDisabledReason, icon: 'none' });
      return;
    }

    const steam32 = this.data.watchBoundSteam32 || this.data.user?.steam32_id || 0;
    if (steam32 <= 0) {
      await adapter.showToast({ title: '请先前往工作台绑定 Steam32 ID', icon: 'none' });
      return;
    }

    const minKills = clampMinKills(this.data.watchMinKills);
    const reqPayload: UpdateWatchRequest = {
      steam32_id: steam32,
      enabled: this.data.watchEnabled,
      min_kills: minKills,
    };
    if (this.data.watchAutoOptionsPresent || this.data.watchAutoOptionsDirty) {
      reqPayload.auto_render = this.data.watchAutoRender;
      reqPayload.auto_render_daily_limit = clampDailyLimit(this.data.watchAutoRenderDailyLimit);
      reqPayload.email_notify = this.data.watchEmailNotify;
    }

    this.setData({ watchSaving: true, watchError: '' });
    try {
      const res = await updateWatchConfig(reqPayload, adapter);
      const savedEnabled = Boolean(res.watch?.enabled);
      const disabledState = resolveWatchDisabledState({
        watcherServiceEnabled: this.data.watcherServiceEnabled,
        eligible: Boolean(res.eligible),
        boundSteam32: Number(res.watch?.steam32_id || steam32),
      });
      this.setData({
        watchConfigured: true,
        watchEnabled: savedEnabled,
        watchSavedEnabled: savedEnabled,
        watchMinKills: clampMinKills(res.watch?.min_kills ?? minKills),
        watchAutoRender: Boolean(res.watch?.auto_render ?? this.data.watchAutoRender),
        watchAutoRenderDailyLimit: clampDailyLimit(
          res.watch?.auto_render_daily_limit ?? this.data.watchAutoRenderDailyLimit,
        ),
        watchEmailNotify: Boolean(res.watch?.email_notify ?? this.data.watchEmailNotify),
        watchAutoRenderedToday: Number(
          res.auto_rendered_today ??
            res.watch?.auto_rendered_today ??
            this.data.watchAutoRenderedToday,
        ),
        watchAutoOptionsDirty: false,
        watchEligible: Boolean(res.eligible),
        watchBoundSteam32: Number(res.watch?.steam32_id || steam32),
        watchLastCheckedLabel: res.watch?.last_checked_at
          ? fmtDateTimeValue(res.watch.last_checked_at)
          : this.data.watchLastCheckedLabel,
        watchDisabledReason: disabledState.reason,
        watchDisabledAction: disabledState.action,
      });
      await adapter.showToast({
        title: savedEnabled ? '已保存并开启高光监测' : '已保存监测设置',
        icon: 'success',
      });
    } catch (err) {
      const msg = err instanceof Error ? err.message : '保存监测配置失败';
      this.setData({ watchError: msg });
      await adapter.showToast({ title: msg, icon: 'none' });
    } finally {
      this.setData({ watchSaving: false });
    }
  },

  async handleCheckWatchNow() {
    const adapter = getDefaultAdapter();
    if (this.data.watchChecking) return;

    if (this.data.watchDisabledReason) {
      await adapter.showToast({ title: this.data.watchDisabledReason, icon: 'none' });
      return;
    }
    if (!this.data.watchConfigured) {
      await adapter.showToast({ title: '请先保存监测设置后再立即检测', icon: 'none' });
      return;
    }

    this.setData({ watchChecking: true, watchError: '', watchCheckResultText: '' });
    try {
      const res = await checkWatchNow(adapter);
      const newCount = Array.isArray(res.new_alerts) ? res.new_alerts.length : 0;
      const resultText =
        newCount > 0
          ? `已巡检 ${res.checked_matches} 场对局，发现 ${newCount} 场新局高光，可前往工作台一键出片`
          : `已巡检 ${res.checked_matches} 场近期对局，暂未发现新高光`;
      this.setData({
        watchUnreadCount: Number(res.unread_count || 0),
        watchCheckResultText: resultText,
      });
      await adapter.showToast({
        title: newCount > 0 ? `发现 ${newCount} 条新高光提醒` : '检测完成，暂无新高光',
        icon: newCount > 0 ? 'success' : 'none',
      });
      const fresh = await getWatchConfig(adapter).catch(() => null);
      if (fresh) {
        this.applyWatchStatus(fresh, null);
      }
    } catch (err) {
      const msg = err instanceof Error ? err.message : '立即检测失败';
      this.setData({ watchError: msg });
      await adapter.showToast({ title: msg, icon: 'none' });
    } finally {
      this.setData({ watchChecking: false });
    }
  },

  goToStudioForSteam() {
    wx.switchTab({ url: '/pages/studio/index' });
  },
});

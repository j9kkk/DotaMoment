import type { DotaMomentGlobalData } from '../../app';
import type {
  AuthMeResponse,
  LedgerEntry,
  Order,
  ReferralInfoResponse,
  SKU,
  Subscription,
} from '../../types/api';
import {
  getBillingBalance,
  getBillingLedger,
  getBillingPlans,
  listOrders,
} from '../../services/api';
import {
  bindReferral,
  devLogin,
  ensureLogin,
  getPendingRefCode,
  getReferralInfo,
} from '../../services/auth';
import {
  fmtISOTime,
  fmtYuan,
  ledgerKindText,
  orderStatusText,
  planNameText,
} from '../../services/format';
import { payForSKU } from '../../services/payment';
import { getDefaultAdapter } from '../../services/wx_adapter';

interface PlanViewItem extends SKU {
  priceText: string;
}

interface LedgerViewItem extends LedgerEntry {
  kindLabel: string;
  createdLabel: string;
}

interface OrderViewItem extends Order {
  amountText: string;
  statusLabel: string;
  createdLabel: string;
}

Page({
  data: {
    authenticated: false,
    canDevLoginFallback: false,
    paymentProvider: 'sandbox',
    loggingIn: false,

    balance: 0,
    frozen: 0,
    subscription: null as Subscription | null,
    planName: '',
    subExpiresText: '',

    plans: [] as PlanViewItem[],
    payingSku: '',

    referral: null as ReferralInfoResponse | null,
    bindRefInput: '',
    bindingRef: false,

    historyTab: 'ledger' as 'ledger' | 'orders',
    ledger: [] as LedgerViewItem[],
    orders: [] as OrderViewItem[],
  },

  onShow() {
    void this.loadAll();
  },

  onPullDownRefresh() {
    void this.loadAll().finally(() => {
      wx.stopPullDownRefresh();
    });
  },

  onShareAppMessage(): WechatMiniprogram.CustomShareContent {
    const refCode = this.data.referral?.referral_code || '';
    const path = refCode ? `/pages/studio/index?ref=${encodeURIComponent(refCode)}` : '/pages/studio/index';
    return {
      title: 'DotaMoment · 一键生成 Dota 2 暴走高光视频，送你免费积分！',
      path,
    };
  },

  async loadAll(): Promise<void> {
    const adapter = getDefaultAdapter();
    try {
      const loginRes = await ensureLogin(adapter, getPendingRefCode(adapter));
      const me: AuthMeResponse = loginRes.me;
      const app = getApp<DotaMomentGlobalData>();
      app.globalData.me = me;

      this.setData({
        authenticated: Boolean(me.authenticated),
        canDevLoginFallback: loginRes.canDevLoginFallback,
        paymentProvider: me.features?.payment_provider || 'sandbox',
        balance: me.balance || 0,
        frozen: me.frozen || 0,
        subscription: me.subscription,
        planName: me.subscription ? planNameText(me.subscription.plan_code) : '',
        subExpiresText: me.subscription ? fmtISOTime(me.subscription.expires_at) : '',
      });

      const plansRes = await getBillingPlans(adapter);
      this.setData({
        plans: (plansRes.plans || []).map((p) => ({
          ...p,
          priceText: fmtYuan(p.amount_fen),
        })),
      });

      if (me.authenticated) {
        const [bal, refInfo, ledgerRes, ordersRes] = await Promise.all([
          getBillingBalance(adapter),
          getReferralInfo(adapter).catch(() => null),
          getBillingLedger(30, 0, adapter).catch(() => ({ items: [], total: 0, limit: 30, offset: 0 })),
          listOrders(20, 0, adapter).catch(() => ({ items: [], total: 0 })),
        ]);

        this.setData({
          balance: bal.balance,
          frozen: bal.frozen,
          subscription: bal.subscription,
          planName: bal.subscription ? planNameText(bal.subscription.plan_code) : '',
          subExpiresText: bal.subscription ? fmtISOTime(bal.subscription.expires_at) : '',
          referral: refInfo,
          ledger: (ledgerRes.items || []).map((item) => ({
            ...item,
            kindLabel: ledgerKindText(item.kind),
            createdLabel: fmtISOTime(item.created_at),
          })),
          orders: (ordersRes.items || []).map((o) => ({
            ...o,
            amountText: fmtYuan(o.amount_fen),
            statusLabel: orderStatusText(o.status),
            createdLabel: fmtISOTime(o.created_at),
          })),
        });
      }
    } catch {
      // ignore offline error
    }
  },

  async handleRetryLogin() {
    this.setData({ loggingIn: true });
    try {
      await this.loadAll();
    } finally {
      this.setData({ loggingIn: false });
    }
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
      await this.loadAll();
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
        await this.loadAll();
      } else if (result.cancelled) {
        await adapter.showToast({ title: result.message || '已取消支付', icon: 'none' });
      } else {
        await adapter.showToast({ title: result.message || '订单确认中', icon: 'none' });
        await this.loadAll();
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
      await this.loadAll();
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
});

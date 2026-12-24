import {
  AlertTriangle,
  ArrowLeft,
  Award,
  Check,
  Copy,
  Crown,
  Gift,
  RefreshCw,
  ShieldCheck,
  Sparkles,
  Ticket,
  Zap,
} from 'lucide-react';
import React, { useCallback, useEffect, useState } from 'react';
import { Link, useSearchParams } from 'react-router-dom';
import { trackEvent } from '../api/analytics';
import { bindReferral, getReferralInfo } from '../api/auth';
import {
  cancelOrder,
  createOrder,
  getBillingBalance,
  getBillingLedger,
  getBillingPlans,
  getOrder,
  listOrders,
} from '../api/billing';
import { ApiError } from '../api/client';
import { redeemPromoCode } from '../api/promo';
import { CheckoutModal } from '../components/CheckoutModal';
import { useAuth } from '../context/AuthContext';
import type {
  BillingBalanceResponse,
  LedgerEntry,
  Order,
  PricingSummary,
  ReferralInfoResponse,
  SKU,
} from '../types/api';
import {
  ORDER_STATUS_TEXT,
  PLAN_NAME_TEXT,
  copyText,
  fmtISOTime,
  fmtYuan,
  formatLedgerEntry,
} from '../utils/format';

interface BenefitCompareRow {
  feature: string;
  guest: string;
  credits: string;
  creatorSub: string;
  admin: string;
  highlight?: boolean;
}

const BENEFIT_COMPARE_ROWS: BenefitCompareRow[] = [
  {
    feature: '模板权限',
    guest: '基础免费模板',
    credits: '全模板（PRO 模板按次加收积分）',
    creatorSub: '全模板免扣点（含所有 PRO 高阶模板）',
    admin: '全部解锁 · 0 扣点',
  },
  {
    feature: '画质档位（1080p60）',
    guest: '仅社交版（720p30）',
    credits: '支持 1080p60 原画（按次加收积分）',
    creatorSub: '1080p60 原画免扣点畅享',
    admin: '1080p60 原画无限免扣',
  },
  {
    feature: '去水印 & 主播角标',
    guest: '默认带品牌水印',
    credits: '支持去水印 / 自定义角标（按次加收）',
    creatorSub: '默认免费无水印 + 自定义主播角标',
    admin: '默认免费无水印 + 自定义主播角标',
  },
  {
    feature: '剪映多轨草稿 (.zip)',
    guest: '不支持',
    credits: '不支持（请勿为此购买积分包）',
    creatorSub: '专属解锁（完整母带包 / 轻量时间轴）',
    admin: '专属解锁',
    highlight: true,
  },
  {
    feature: '赛后高光自动监测',
    guest: '不支持',
    credits: '不支持（仅会员专属）',
    creatorSub: '专属解锁（高杀/高 KDA 胜局自动发现提醒）',
    admin: '专属解锁',
    highlight: true,
  },
  {
    feature: '计费与排队优先级',
    guest: '每日有限免费体验额度',
    credits: '积分长期有效 · 母带复用 3 折 · 失败全额退还',
    creatorSub: '周期内全特效免扣点 · 超额 5 折 · VIP 优先插队',
    admin: '无限额度 · 最高渲染优先级 · 限流豁免',
  },
];

export function Billing() {
  const { auth, openAuthModal, refreshAuth } = useAuth();
  const [searchParams, setSearchParams] = useSearchParams();

  const fromStudio = searchParams.get('from') === 'studio';
  const rawNeed = Number(searchParams.get('need') || 0);
  const needCredits = Number.isFinite(rawNeed) && rawNeed > 0 ? Math.ceil(rawNeed) : 0;

  const [plans, setPlans] = useState<SKU[]>([]);
  const [pricing, setPricing] = useState<PricingSummary | null>(null);
  const [balanceInfo, setBalanceInfo] = useState<BillingBalanceResponse | null>(null);
  const [orders, setOrders] = useState<Order[]>([]);
  const [ledger, setLedger] = useState<LedgerEntry[]>([]);
  const [referral, setReferral] = useState<ReferralInfoResponse | null>(null);

  const [loading, setLoading] = useState(true);
  const [loadErrors, setLoadErrors] = useState<string[]>([]);
  const [buyingSku, setBuyingSku] = useState<string>('');
  const [cancellingOrderNo, setCancellingOrderNo] = useState<string>('');
  const [checkoutOrder, setCheckoutOrder] = useState<Order | null>(null);
  const [checkoutPayUrl, setCheckoutPayUrl] = useState<string>('');
  const [paidInSession, setPaidInSession] = useState<Order | null>(null);

  const [bindCodeInput, setBindCodeInput] = useState('');
  const [bindingRef, setBindingRef] = useState(false);

  const [promoCodeInput, setPromoCodeInput] = useState('');
  const [redeemingPromo, setRedeemingPromo] = useState(false);
  const [promoFeedback, setPromoFeedback] = useState<{ kind: 'ok' | 'error'; text: string } | null>(
    null,
  );

  const [notice, setNotice] = useState('');
  const [noticeKind, setNoticeKind] = useState<'' | 'ok' | 'error'>('');

  const showNotice = useCallback((msg: string, kind: '' | 'ok' | 'error' = '') => {
    setNotice(msg);
    setNoticeKind(kind);
  }, []);

  const loadBillingData = useCallback(async () => {
    const errors: string[] = [];
    setLoading(true);
    try {
      const plansRes = await getBillingPlans();
      setPlans(plansRes.plans || []);
      setPricing(plansRes.pricing || null);
    } catch (e) {
      errors.push(`商品目录加载失败：${e instanceof Error ? e.message : '未知错误'}`);
    }

    if (auth.authenticated) {
      const [balRes, ordRes, ledRes, refRes] = await Promise.allSettled([
        getBillingBalance(),
        listOrders(20, 0),
        getBillingLedger(30, 0),
        getReferralInfo(),
      ]);

      if (balRes.status === 'fulfilled') {
        setBalanceInfo(balRes.value);
      } else {
        errors.push(`账户余额加载失败：${balRes.reason instanceof Error ? balRes.reason.message : '未知错误'}`);
      }
      if (ordRes.status === 'fulfilled') {
        setOrders(ordRes.value.items || []);
      } else {
        errors.push(`订单记录加载失败：${ordRes.reason instanceof Error ? ordRes.reason.message : '未知错误'}`);
      }
      if (ledRes.status === 'fulfilled') {
        setLedger(ledRes.value.items || []);
      } else {
        errors.push(`积分流水加载失败：${ledRes.reason instanceof Error ? ledRes.reason.message : '未知错误'}`);
      }
      if (refRes.status === 'fulfilled') {
        setReferral(refRes.value);
      } else {
        errors.push(`邀请信息加载失败：${refRes.reason instanceof Error ? refRes.reason.message : '未知错误'}`);
      }
    } else {
      setBalanceInfo(null);
      setOrders([]);
      setLedger([]);
      setReferral(null);
    }
    setLoadErrors(errors);
    setLoading(false);
  }, [auth.authenticated]);

  useEffect(() => {
    void loadBillingData();
  }, [loadBillingData]);

  useEffect(() => {
    const sandboxOrderNo = searchParams.get('sandbox_order');
    if (!sandboxOrderNo || !auth.authenticated) return;
    getOrder(sandboxOrderNo)
      .then((res) => {
        setCheckoutOrder(res.order);
        setCheckoutPayUrl(res.order.pay_url || '');
        const next = new URLSearchParams(searchParams);
        next.delete('sandbox_order');
        setSearchParams(next, { replace: true });
      })
      .catch(() => {
        // ignore invalid order query
      });
  }, [searchParams, setSearchParams, auth.authenticated]);

  const handleBuy = async (sku: SKU) => {
    if (!auth.auth_enabled) {
      showNotice('当前站点处于本地开放模式（AUTH_ENABLED=0），全功能免费可用，无需充值或开通订阅。', 'ok');
      return;
    }
    if (!auth.authenticated) {
      openAuthModal('login');
      return;
    }
    setBuyingSku(sku.sku);
    setNotice('');
    try {
      const channel = auth.features.payment_provider === 'wechat_v3' ? 'native' : 'sandbox';
      const res = await createOrder({ sku: sku.sku, channel });
      setCheckoutOrder(res.order);
      setCheckoutPayUrl(res.pay_url || res.order.pay_url || '');
      await loadBillingData();
    } catch (e) {
      showNotice(`创建订单失败：${e instanceof Error ? e.message : '未知错误'}`, 'error');
    } finally {
      setBuyingSku('');
    }
  };

  const handleCancelPendingOrder = async (order: Order) => {
    if (cancellingOrderNo) return;
    setCancellingOrderNo(order.order_no);
    try {
      await cancelOrder(order.order_no);
      showNotice(`订单 ${order.order_no} 已取消`, 'ok');
      await loadBillingData();
    } catch (e) {
      showNotice(`取消订单失败：${e instanceof Error ? e.message : '未知错误'}`, 'error');
    } finally {
      setCancellingOrderNo('');
    }
  };

  const handleOrderPaid = useCallback(
    async (paidOrder: Order) => {
      setPaidInSession(paidOrder);
      showNotice(`订单 ${paidOrder.order_no}（${paidOrder.title}）支付成功，权益已到账！`, 'ok');
      await Promise.all([refreshAuth(), loadBillingData()]);
    },
    [refreshAuth, loadBillingData, showNotice],
  );

  const handleOrderUpdated = useCallback(
    async (updatedOrder: Order) => {
      if (updatedOrder.status === 'closed') {
        showNotice(`订单 ${updatedOrder.order_no} 已取消或超时关闭`, '');
      } else if (updatedOrder.status === 'refunded') {
        showNotice(`订单 ${updatedOrder.order_no} 已退款`, '');
      }
      await Promise.all([refreshAuth(), loadBillingData()]);
    },
    [refreshAuth, loadBillingData, showNotice],
  );

  const handleCopyRefLink = async () => {
    if (!referral) return;
    const url = referral.share_url || `${window.location.origin}/?ref=${referral.referral_code}`;
    const ok = await copyText(url);
    showNotice(ok ? `已复制专属邀请链接：${url}` : `邀请链接：${url}`, ok ? 'ok' : '');
  };

  const handleBindReferral = async (ev: React.FormEvent) => {
    ev.preventDefault();
    const code = bindCodeInput.trim().toUpperCase();
    if (!code) return;
    setBindingRef(true);
    try {
      const res = await bindReferral(code);
      setBindCodeInput('');
      showNotice(
        `已成功绑定邀请人「${res.inviter_nickname || res.inviter_user_id}」，完成首个成片后双方将获得积分奖励！`,
        'ok',
      );
      await Promise.all([refreshAuth(), loadBillingData()]);
    } catch (e) {
      showNotice(`绑定邀请码失败：${e instanceof Error ? e.message : '未知错误'}`, 'error');
    } finally {
      setBindingRef(false);
    }
  };

  const handleRedeemPromo = async (ev: React.FormEvent) => {
    ev.preventDefault();
    if (auth.auth_enabled && !auth.authenticated) {
      openAuthModal('login');
      return;
    }
    const clean = promoCodeInput.trim().toUpperCase();
    if (!clean) {
      setPromoFeedback({ kind: 'error', text: '请输入福利码或活动兑换码' });
      return;
    }
    setRedeemingPromo(true);
    setPromoFeedback(null);
    try {
      const res = await redeemPromoCode(clean);
      setPromoCodeInput('');
      const summary =
        res.message ||
        (res.reward_kind === 'trial_sub'
          ? `兑换成功！已到账 ${res.trial_days} 天体验会员（含 ${res.trial_quota} 次免扣额度）`
          : `兑换成功！已到账 +${res.credits_granted} 积分，当前可用 ${res.balance} 积分`);
      setPromoFeedback({ kind: 'ok', text: summary });
      showNotice(summary, 'ok');
      trackEvent({
        event_name: 'promo_redeem',
        source: 'web',
        meta: { reward_kind: res.reward_kind, code: res.code },
      });
      await Promise.all([refreshAuth(), loadBillingData()]);
    } catch (e) {
      let msg = e instanceof Error ? e.message : '兑换失败，请稍后重试';
      if (e instanceof ApiError) {
        if (e.code === 'PROMO_NOT_FOUND') msg = '福利码不存在，请核对拼写后重试';
        else if (e.code === 'PROMO_DISABLED') msg = '该福利码已停用';
        else if (e.code === 'PROMO_EXPIRED') msg = '该福利码已过期';
        else if (e.code === 'PROMO_EXHAUSTED') msg = '该福利码已被领完';
        else if (e.code === 'PROMO_ALREADY_REDEEMED') msg = '你已兑换过该福利码，不能重复领取';
      }
      setPromoFeedback({ kind: 'error', text: msg });
      showNotice(`福利码兑换失败：${msg}`, 'error');
    } finally {
      setRedeemingPromo(false);
    }
  };

  const isAdminUnlimited = Boolean(
    auth.user?.role === 'admin' || auth.unlimited_credits || balanceInfo?.unlimited_credits,
  );
  const sub = balanceInfo?.subscription || auth.subscription;
  const hasActiveSub = Boolean(sub && sub.status === 'active');
  const subPlans = plans.filter((p) => p.kind === 'subscription');
  const creditPlans = plans.filter((p) => p.kind !== 'subscription');

  return (
    <div className="dm-shell-bg">
      <main className="page-main">
        <div className="page-header">
          <div>
            <div className="mb-1.5 inline-flex items-center gap-2 text-[11px] font-bold uppercase tracking-[0.16em] text-[#f0b849]">
              <Crown className="h-3.5 w-3.5" />
              MEMBERSHIP &amp; CREDITS
            </div>
            <h1>会员与积分中心</h1>
            <p className="page-sub">
              开通创作者月卡享全特效免扣点、VIP 优先插队、剪映多轨草稿与赛后监测；或按需充值永不过期的积分包。
            </p>
          </div>
          {auth.auth_enabled && (
            <span className="pill info">
              <ShieldCheck className="h-3.5 w-3.5" />
              支付通道：{auth.features.payment_provider === 'wechat_v3' ? '微信支付 V3' : 'Sandbox 模拟支付'}
            </span>
          )}
        </div>

        {/* 创作台充值回流提示条 */}
        {fromStudio && (
          <div
            className="mb-4 flex flex-wrap items-center justify-between gap-3 rounded-xl border border-[#f0b849]/40 bg-gradient-to-r from-[#261d0e]/90 via-[#151822] to-[#0f121a] px-4 py-3 text-sm"
            data-testid="studio-return-banner"
          >
            <div className="flex flex-wrap items-center gap-2 text-white">
              <Sparkles className="h-4 w-4 shrink-0 text-[#f0b849]" />
              {paidInSession ? (
                <span>
                  充值已完成！权益已实时到账，点击右侧按钮立即返回创作台继续制作。
                </span>
              ) : needCredits > 0 ? (
                <span>
                  当前创作还差 <strong className="text-[#f0b849] dm-tnum">{needCredits} 积分</strong>
                  ，完成充值或开通创作者月卡后即可继续制作。
                </span>
              ) : (
                <span>从高光创作台跳转而来，完成充值或开通会员后可一键返回继续创作。</span>
              )}
            </div>
            <Link
              to="/studio"
              className={paidInSession ? 'btn gold sm' : 'btn secondary sm'}
              data-testid={paidInSession ? 'return-studio-after-pay' : 'return-studio-link'}
            >
              <ArrowLeft className="h-3.5 w-3.5" />
              {paidInSession ? '返回继续创作' : '返回创作台'}
            </Link>
          </div>
        )}

        {notice && (
          <div className={`notice${noticeKind ? ` ${noticeKind}` : ''}`} role="status">
            <span>{notice}</span>
            <div className="flex shrink-0 items-center gap-2">
              {paidInSession && fromStudio && (
                <Link to="/studio" className="btn gold sm" data-testid="notice-return-studio-btn">
                  返回继续创作
                </Link>
              )}
              <button type="button" className="dm-btn secondary sm" onClick={() => setNotice('')}>
                关闭
              </button>
            </div>
          </div>
        )}

        {loadErrors.length > 0 && (
          <div className="notice error" role="alert" data-testid="billing-load-error">
            <div className="flex items-start gap-2">
              <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" />
              <div>
                <strong>部分账单数据加载失败：</strong>
                <span>{loadErrors.join('；')}</span>
              </div>
            </div>
            <button
              type="button"
              className="dm-btn secondary sm shrink-0"
              disabled={loading}
              onClick={() => void loadBillingData()}
            >
              <RefreshCw className={`h-3.5 w-3.5${loading ? ' animate-spin' : ''}`} />
              重试加载
            </button>
          </div>
        )}

        {!auth.auth_enabled && (
          <div className="notice ok" data-testid="billing-open-mode-notice">
            当前站点处于本地开放模式（AUTH_ENABLED=0），无需登录与扣点即可体验全部功能；以下为商业化商品与定价预览，无需下单购买。
          </div>
        )}

        {isAdminUnlimited && auth.authenticated && (
          <div className="notice ok" data-testid="admin-unlimited-hint">
            <span>
              <strong>管理员无限额度生效中：</strong>
              当前账号已自动解锁全模板 1080p60 无水印、VIP 最高优先级、剪映多轨草稿与赛后自动监测，所有渲染 0 扣点，无需重复购买积分包或订阅。
            </span>
          </div>
        )}

        {auth.auth_enabled && !auth.authenticated && (
          <div className="card flex flex-wrap items-center justify-between gap-4 border-[#e5484d]/30">
            <div>
              <strong className="text-base text-white">
                登录后查看积分余额、充值记录与专属邀请返点
              </strong>
              <div className="page-sub">
                新用户首次登录自动获赠 {pricing?.signup_bonus_credits ?? 20} 积分，立享 1080p60
                原画与去水印体验。
              </div>
            </div>
            <button type="button" className="dm-btn" onClick={() => openAuthModal('login')}>
              立即登录 / 注册
            </button>
          </div>
        )}

        {/* 账户资产 KPI */}
        {auth.authenticated && (
          <section className="kpi-grid" aria-label="账户资产概览">
            <div className="kpi-card">
              <div className="kpi-label">可用积分</div>
              <div className="kpi-value text-white">
                {isAdminUnlimited ? '∞ 无限' : (balanceInfo?.balance ?? auth.balance)}
              </div>
              <div className="kpi-sub">
                {isAdminUnlimited
                  ? `管理员最高权限 · 全功能 0 扣点（账面 ${balanceInfo?.balance ?? auth.balance}）`
                  : `冻结中：${balanceInfo?.frozen ?? auth.frozen} 积分`}
              </div>
            </div>
            <div className="kpi-card border-[#f0b849]/30">
              <div className="kpi-label">创作者会员状态</div>
              <div className="kpi-value text-xl text-[#f0b849]">
                {isAdminUnlimited
                  ? '管理员全特权'
                  : hasActiveSub && sub
                    ? PLAN_NAME_TEXT[sub.plan_code] || sub.plan_code
                    : '未开通'}
              </div>
              <div className="kpi-sub">
                {isAdminUnlimited
                  ? '自动解锁创作者月卡 / VIP 插队 / 剪映草稿 / 赛后监测 / 豁免限流'
                  : hasActiveSub && sub
                    ? `本期剩余 ${sub.quota_remaining}/${sub.monthly_quota} 次 · 到期 ${fmtISOTime(sub.expires_at)}`
                    : '开通即享 VIP 优先插队 + 剪映草稿'}
              </div>
            </div>
            <div className="kpi-card">
              <div className="kpi-label">累计获得积分</div>
              <div className="kpi-value text-[#30d18d]">{balanceInfo?.total_earned ?? 0}</div>
              <div className="kpi-sub">含充值、赠礼与邀请返点</div>
            </div>
            <div className="kpi-card">
              <div className="kpi-label">累计消耗积分</div>
              <div className="kpi-value text-white/90">{balanceInfo?.total_spent ?? 0}</div>
              <div className="kpi-sub">任务失败/取消均自动全额退还</div>
            </div>
          </section>
        )}

        {/* 兑换福利码 */}
        <section className="card" data-testid="promo-redeem-card" aria-label="兑换福利码">
          <div className="card-title">
            <span className="inline-flex items-center gap-2">
              <Ticket className="h-4 w-4 text-[#f0b849]" />
              兑换福利码
            </span>
            <span className="hint">支持活动积分码与体验会员码，兑换后实时到账</span>
          </div>
          <form
            className="flex flex-col gap-2.5 sm:flex-row sm:items-center"
            onSubmit={(e) => void handleRedeemPromo(e)}
          >
            <input
              aria-label="福利码"
              value={promoCodeInput}
              onChange={(e) => {
                setPromoCodeInput(e.target.value);
                if (promoFeedback) setPromoFeedback(null);
              }}
              placeholder="输入福利码 / 活动兑换码（如 DOTA2026）"
              maxLength={48}
              className="mono flex-1 uppercase"
              data-testid="promo-code-input"
            />
            <button
              type="submit"
              className="dm-btn gold shrink-0"
              disabled={redeemingPromo}
              data-testid="promo-redeem-btn"
            >
              <Ticket className="h-4 w-4" />
              {redeemingPromo
                ? '兑换中…'
                : auth.auth_enabled && !auth.authenticated
                  ? '登录后兑换'
                  : '立即兑换'}
            </button>
          </form>
          {promoFeedback && (
            <div
              className={`mt-3 rounded-xl border px-3.5 py-2.5 text-xs ${
                promoFeedback.kind === 'ok'
                  ? 'border-[#30d18d]/35 bg-[#30d18d]/10 text-[#9df0ca]'
                  : 'border-[#ef5350]/35 bg-[#ef5350]/10 text-[#ffb3b1]'
              }`}
              role={promoFeedback.kind === 'error' ? 'alert' : 'status'}
              data-testid="promo-redeem-feedback"
            >
              {promoFeedback.text}
            </div>
          )}
        </section>

        {/* 权益对比表：访客 / 按需积分 / 创作者月卡 / 管理员 */}
        <section className="card" data-testid="benefits-comparison-table" aria-label="方案权益对比">
          <div className="card-title">
            <span className="inline-flex items-center gap-2">
              <Crown className="h-4 w-4 text-[#f0b849]" />
              方案权益对比（访客 / 按需积分 / 创作者月卡 / 管理员）
            </span>
            <span className="hint">购买前先看差异，按需选择最划算方案</span>
          </div>
          <div className="table-wrap">
            <table>
              <thead>
                <tr>
                  <th>核心能力</th>
                  <th>访客体验</th>
                  <th>按需积分</th>
                  <th className="text-[#f0b849]">创作者月卡 / 季卡</th>
                  <th>管理员</th>
                </tr>
              </thead>
              <tbody>
                {BENEFIT_COMPARE_ROWS.map((row) => (
                  <tr key={row.feature}>
                    <td className="font-semibold text-white">{row.feature}</td>
                    <td className="text-white/60">{row.guest}</td>
                    <td className={row.highlight ? 'text-[#ff9390]' : 'text-white/75'}>
                      {row.credits}
                    </td>
                    <td className="font-semibold text-[#f0b849]">{row.creatorSub}</td>
                    <td className="text-[#30d18d]">{row.admin}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          <div className="mt-3 rounded-xl border border-[#f0b849]/25 bg-[#1b160b]/70 px-3.5 py-2.5 text-xs text-white/75">
            <strong className="text-[#f0b849]">选型提示：</strong>
            「剪映专业版多轨草稿 (.zip)」与「赛后高光自动监测」为<strong>创作者月卡 / 季卡专属权益</strong>
            ，仅充值按需积分包不会解锁上述功能，避免误买。
          </div>
        </section>

        {/* 创作者会员订阅 */}
        {subPlans.length > 0 && (
          <section className="mb-6">
            <div className="mb-3 flex flex-wrap items-baseline justify-between gap-2">
              <h2 className="m-0 flex items-center gap-2 text-lg font-extrabold text-white">
                <Crown className="h-5 w-5 text-[#f0b849]" />
                创作者会员订阅
              </h2>
              <span className="text-xs text-white/55">
                全特效免扣点 · 超额享 5 折积分 · VIP 优先队列 · 剪映多轨草稿 · 赛后自动监测
              </span>
            </div>

            <div className="grid grid-cols-1 gap-4 md:grid-cols-2">
              {subPlans.map((sku) => {
                const isCurrentPlan = Boolean(
                  hasActiveSub && sub && sku.plan_code && sub.plan_code === sku.plan_code,
                );
                const durationDays = sku.duration_days ?? 30;
                const monthlyQuota = sku.monthly_quota ?? 60;
                return (
                  <div
                    key={sku.sku}
                    data-sku={sku.sku}
                    className="relative flex flex-col justify-between gap-4 overflow-hidden rounded-2xl border border-[#f0b849]/45 bg-gradient-to-br from-[#231b0e]/90 via-[#12151f] to-[#0b0d13] p-6 shadow-[0_14px_40px_rgba(0,0,0,0.45)]"
                  >
                    <div>
                      <div className="flex flex-wrap items-center justify-between gap-2">
                        <span className="text-base font-extrabold text-white">{sku.name}</span>
                        <div className="flex flex-wrap items-center gap-1.5">
                          {isCurrentPlan && (
                            <span className="pill ok" data-testid="current-plan-badge">
                              当前方案 · 续费顺延
                            </span>
                          )}
                          {!isCurrentPlan && hasActiveSub && (
                            <span className="pill info">续费/升级时长顺延</span>
                          )}
                          {sku.badge && <span className="pill gold">{sku.badge}</span>}
                        </div>
                      </div>
                      <div className="mt-3 flex flex-wrap items-baseline gap-2.5">
                        <span className="text-3xl font-black tracking-tight text-[#f0b849] dm-tnum">
                          {fmtYuan(sku.amount_fen)}
                        </span>
                        <span className="text-xs font-semibold text-white/65 dm-tnum">
                          / {durationDays} 天 · 每周期 {monthlyQuota} 次免扣点
                        </span>
                      </div>
                      <p className="mt-2 mb-0 text-xs leading-relaxed text-white/70">
                        {sku.description}
                      </p>
                      <ul className="mt-4 mb-0 space-y-1.5 pl-0 list-none text-xs text-white/75">
                        <li className="flex items-center gap-2">
                          <Check className="h-3.5 w-3.5 shrink-0 text-[#f0b849]" />
                          有效时长 <strong>{durationDays} 天</strong>，每周期含{' '}
                          <strong>{monthlyQuota} 次</strong>全模板 1080p60 无水印免扣点
                        </li>
                        <li className="flex items-center gap-2">
                          <Check className="h-3.5 w-3.5 shrink-0 text-[#f0b849]" />
                          超出当期免扣配额后，继续使用积分渲染自动享 <strong>5 折优惠</strong>
                        </li>
                        <li className="flex items-center gap-2">
                          <Check className="h-3.5 w-3.5 shrink-0 text-[#f0b849]" />
                          VIP 高优先级渲染队列插队 + 剪映多轨草稿 .zip + 赛后高光自动监测
                        </li>
                      </ul>
                    </div>

                    <button
                      type="button"
                      className="dm-btn gold w-full py-2.5"
                      disabled={
                        buyingSku === sku.sku || !auth.auth_enabled || isAdminUnlimited
                      }
                      onClick={() => void handleBuy(sku)}
                    >
                      {!auth.auth_enabled
                        ? '开放模式免费畅享'
                        : isAdminUnlimited
                          ? '管理员已享全特权（无需重复购买）'
                          : buyingSku === sku.sku
                            ? '下单中…'
                            : hasActiveSub
                              ? `续费顺延 ${fmtYuan(sku.amount_fen)}`
                              : `立即开通 ${fmtYuan(sku.amount_fen)}`}
                    </button>
                  </div>
                );
              })}
            </div>
          </section>
        )}

        {/* 按需积分充值包 */}
        <section className="card">
          <div className="card-title">
            <span className="inline-flex items-center gap-2">
              <Zap className="h-4 w-4 text-[#38bdf8]" />
              按需积分充值包
            </span>
            <span className="hint">积分长期有效 · 母带复用仅 3 折积分 · 失败自动退还</span>
          </div>

          {loading && plans.length === 0 ? (
            <div className="empty">正在加载商品目录…</div>
          ) : (
            <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-3">
              {creditPlans.map((sku) => (
                <div
                  key={sku.sku}
                  data-sku={sku.sku}
                  className="flex flex-col justify-between gap-4 rounded-xl border border-white/10 bg-[#090b10] p-5 transition hover:border-white/25"
                >
                  <div>
                    <div className="flex items-center justify-between gap-2">
                      <span className="text-sm font-bold text-white">{sku.name}</span>
                      {sku.badge && <span className="pill info">{sku.badge}</span>}
                    </div>
                    <div className="mt-2.5 text-2xl font-black text-white dm-tnum">
                      {fmtYuan(sku.amount_fen)}
                    </div>
                    <div className="mt-1.5 text-xs leading-relaxed text-white/60">
                      {sku.description}
                    </div>
                  </div>
                  <button
                    type="button"
                    className="dm-btn w-full"
                    disabled={buyingSku === sku.sku || !auth.auth_enabled || isAdminUnlimited}
                    onClick={() => void handleBuy(sku)}
                  >
                    {!auth.auth_enabled
                      ? '开放模式免费畅享'
                      : isAdminUnlimited
                        ? '管理员无限额度（无需购买）'
                        : buyingSku === sku.sku
                          ? '下单中…'
                          : `立即购买 ${fmtYuan(sku.amount_fen)}`}
                  </button>
                </div>
              ))}
            </div>
          )}

          {pricing && (
            <div className="mt-4 rounded-xl border border-white/8 bg-[#08090e] px-4 py-3 text-xs text-white/60">
              <Sparkles className="mr-1.5 inline h-3.5 w-3.5 text-[#f0b849]" />
              计费透明说明：基础录制 {pricing.base_render_credits} 积分 · 母带复用{' '}
              {pricing.master_reuse_credits} 积分 · 高级模板 +{pricing.premium_template_credits} ·
              1080p60 原画 +{pricing.quality_high_credits} · 去水印 +{pricing.no_watermark_credits}{' '}
              · 自定义角标 +{pricing.custom_tag_credits} · 自定义片段 +
              {pricing.custom_clips_credits}。
            </div>
          )}
        </section>

        {/* 邀请好友有礼 */}
        {auth.authenticated && referral && (
          <section className="card">
            <div className="card-title">
              <span className="inline-flex items-center gap-2">
                <Gift className="h-4 w-4 text-[#30d18d]" />
                邀请好友得积分
              </span>
              <span className="hint">
                好友完成首单成片：你得 +{referral.reward_inviter} 积分，好友得 +
                {referral.reward_invitee} 积分
              </span>
            </div>
            <div className="grid grid-cols-1 gap-4 md:grid-cols-2">
              <div className="ref-box">
                <div className="kpi-label">我的专属邀请码</div>
                <div className="mt-2 flex items-center justify-between gap-3">
                  <span className="mono text-xl font-black tracking-wider text-[#f0b849]">
                    {referral.referral_code}
                  </span>
                  <button
                    type="button"
                    className="dm-btn sm"
                    onClick={() => void handleCopyRefLink()}
                  >
                    <Copy className="h-3.5 w-3.5" />
                    复制邀请链接
                  </button>
                </div>
                <div className="field-help mt-2">
                  已邀请 {referral.stats.invited_count} 人 · 已首单奖励{' '}
                  {referral.stats.rewarded_count} 人 · 累计获赠{' '}
                  <strong className="text-white">{referral.stats.total_earned_credits}</strong> 积分
                </div>
              </div>

              <div className="ref-box">
                <div className="kpi-label">绑定好友邀请码</div>
                {referral.referred_by ? (
                  <div className="mt-3 text-sm text-white/80">
                    已绑定邀请人：<span className="mono text-[#30d18d]">{referral.referred_by}</span>
                  </div>
                ) : (
                  <form className="mt-2.5 flex gap-2" onSubmit={(e) => void handleBindReferral(e)}>
                    <input
                      value={bindCodeInput}
                      onChange={(e) => setBindCodeInput(e.target.value)}
                      placeholder="输入 8 位好友邀请码"
                      maxLength={16}
                    />
                    <button type="submit" className="dm-btn sm" disabled={bindingRef}>
                      {bindingRef ? '绑定中…' : '绑定'}
                    </button>
                  </form>
                )}
              </div>
            </div>

            {/* WS3: 阶梯裂变里程碑进度条 */}
            {Array.isArray(referral.milestones) && referral.milestones.length > 0 && (() => {
              const sorted = [...referral.milestones].sort(
                (a, b) => a.target_count - b.target_count,
              );
              const maxTarget = Math.max(1, sorted[sorted.length - 1]?.target_count || 10);
              const rewardedCount = referral.stats?.rewarded_count ?? 0;
              const progressPct = Math.max(
                0,
                Math.min(100, Math.round((rewardedCount / maxTarget) * 100)),
              );
              return (
                <div
                  className="mt-4 rounded-xl border border-white/8 bg-[#090b12] p-4"
                  data-testid="referral-milestones"
                >
                  <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
                    <span className="inline-flex items-center gap-1.5 font-bold text-white">
                      <Award className="h-4 w-4 text-[#f0b849]" />
                      邀请里程碑奖励
                    </span>
                    <span className="text-white/65 dm-tnum">
                      {referral.next_milestone ? (
                        <>
                          已达标 <strong className="text-white">{rewardedCount}</strong> 人 · 距离「
                          <span className="text-[#f0b849]">
                            {referral.next_milestone.reward_label}
                          </span>
                          」还差{' '}
                          <strong className="text-[#f0b849]">
                            {referral.next_milestone.remaining}
                          </strong>{' '}
                          人
                        </>
                      ) : (
                        <span className="font-semibold text-[#30d18d]">
                          已解锁全部邀请里程碑（累计达标 {rewardedCount} 人）
                        </span>
                      )}
                    </span>
                  </div>

                  <div className="mt-2.5 h-2 w-full overflow-hidden rounded-full bg-white/10">
                    <div
                      className="h-full rounded-full bg-gradient-to-r from-[#30d18d] via-[#f0b849] to-[#ff613d] transition-all"
                      style={{ width: `${progressPct}%` }}
                      data-testid="referral-milestone-progress"
                    />
                  </div>

                  <div className="mt-3 grid grid-cols-1 gap-2.5 sm:grid-cols-2">
                    {sorted.map((m) => (
                      <div
                        key={m.key}
                        data-testid={`milestone-${m.key}`}
                        className={`flex items-center justify-between gap-2 rounded-xl border px-3 py-2.5 text-xs ${
                          m.unlocked
                            ? 'border-[#30d18d]/35 bg-[#30d18d]/10'
                            : 'border-white/8 bg-white/[0.02]'
                        }`}
                      >
                        <div>
                          <div className="font-bold text-white dm-tnum">
                            邀请达 {m.target_count} 人
                          </div>
                          <div className="mt-0.5 text-[11px] text-white/65">{m.reward_label}</div>
                        </div>
                        {m.unlocked ? (
                          <span className="pill ok shrink-0">
                            <Check className="h-3 w-3" />
                            已解锁
                          </span>
                        ) : (
                          <span className="pill neutral shrink-0 dm-tnum">
                            还差 {Math.max(0, m.target_count - rewardedCount)} 人
                          </span>
                        )}
                      </div>
                    ))}
                  </div>
                </div>
              );
            })()}
          </section>
        )}

        {/* 订单记录 & 积分明细流水 */}
        {auth.authenticated && (
          <div className="grid grid-cols-1 gap-5">
            <section className="card !mb-0">
              <div className="card-title">
                <span>我的订单记录</span>
                <span className="hint">共 {orders.length} 条</span>
              </div>
              {orders.length === 0 ? (
                <div className="empty">暂无充值或订阅订单。</div>
              ) : (
                <div className="table-wrap">
                  <table>
                    <thead>
                      <tr>
                        <th>订单号</th>
                        <th>商品</th>
                        <th>金额</th>
                        <th>通道</th>
                        <th>状态</th>
                        <th>创建时间</th>
                        <th>操作</th>
                      </tr>
                    </thead>
                    <tbody>
                      {orders.map((o) => (
                        <tr key={o.order_no}>
                          <td className="mono">{o.order_no}</td>
                          <td>{o.title}</td>
                          <td className="num">{fmtYuan(o.amount_fen)}</td>
                          <td>{o.provider}</td>
                          <td>
                            <span className={`status ${o.status}`}>
                              {ORDER_STATUS_TEXT[o.status] || o.status}
                            </span>
                          </td>
                          <td className="num">{fmtISOTime(o.created_at)}</td>
                          <td>
                            {o.status === 'pending' ? (
                              <div className="flex flex-wrap items-center gap-1.5">
                                <button
                                  type="button"
                                  className="dm-btn sm"
                                  disabled={cancellingOrderNo === o.order_no}
                                  onClick={() => {
                                    setCheckoutOrder(o);
                                    setCheckoutPayUrl(o.pay_url || '');
                                  }}
                                >
                                  继续支付
                                </button>
                                <button
                                  type="button"
                                  className="dm-btn secondary sm"
                                  disabled={cancellingOrderNo === o.order_no}
                                  onClick={() => void handleCancelPendingOrder(o)}
                                >
                                  {cancellingOrderNo === o.order_no ? '取消中…' : '取消订单'}
                                </button>
                              </div>
                            ) : (
                              '—'
                            )}
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              )}
            </section>

            <section className="card !mb-0" data-testid="billing-ledger-section">
              <div className="card-title">
                <span>积分明细流水</span>
                <span className="hint">最近 {ledger.length} 条账本记录</span>
              </div>
              {ledger.length === 0 ? (
                <div className="empty">暂无积分变动记录。</div>
              ) : (
                <div className="table-wrap">
                  <table>
                    <thead>
                      <tr>
                        <th>时间</th>
                        <th>事项</th>
                        <th>积分变动</th>
                        <th>变动后可用余额</th>
                        <th>说明</th>
                      </tr>
                    </thead>
                    <tbody>
                      {ledger.map((item) => {
                        const friendly = formatLedgerEntry(item);
                        return (
                          <tr key={item.id}>
                            <td className="num">{fmtISOTime(item.created_at)}</td>
                            <td>{friendly.label}</td>
                            <td
                              className="num font-bold"
                              style={{
                                color:
                                  friendly.tone === 'positive'
                                    ? 'var(--ok)'
                                    : friendly.tone === 'negative'
                                      ? 'var(--bad)'
                                      : 'var(--warn, #f0b849)',
                              }}
                            >
                              {friendly.amountText}
                            </td>
                            <td className="num">{friendly.balanceText}</td>
                            <td>{friendly.detail}</td>
                          </tr>
                        );
                      })}
                    </tbody>
                  </table>
                </div>
              )}
            </section>
          </div>
        )}

        <CheckoutModal
          order={checkoutOrder}
          payUrl={checkoutPayUrl}
          fromStudio={fromStudio}
          onClose={() => {
            setCheckoutOrder(null);
            setCheckoutPayUrl('');
          }}
          onPaid={handleOrderPaid}
          onOrderUpdated={handleOrderUpdated}
        />
      </main>
    </div>
  );
}

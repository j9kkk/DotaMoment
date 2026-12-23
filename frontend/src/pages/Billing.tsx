import { Check, Copy, Crown, Gift, ShieldCheck, Sparkles, Zap } from 'lucide-react';
import React, { useCallback, useEffect, useState } from 'react';
import { useSearchParams } from 'react-router-dom';
import { bindReferral, getReferralInfo } from '../api/auth';
import {
  createOrder,
  getBillingBalance,
  getBillingLedger,
  getBillingPlans,
  getOrder,
  listOrders,
} from '../api/billing';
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
  LEDGER_KIND_TEXT,
  ORDER_STATUS_TEXT,
  PLAN_NAME_TEXT,
  copyText,
  fmtISOTime,
  fmtYuan,
} from '../utils/format';

export function Billing() {
  const { auth, openAuthModal, refreshAuth } = useAuth();
  const [searchParams, setSearchParams] = useSearchParams();

  const [plans, setPlans] = useState<SKU[]>([]);
  const [pricing, setPricing] = useState<PricingSummary | null>(null);
  const [balanceInfo, setBalanceInfo] = useState<BillingBalanceResponse | null>(null);
  const [orders, setOrders] = useState<Order[]>([]);
  const [ledger, setLedger] = useState<LedgerEntry[]>([]);
  const [referral, setReferral] = useState<ReferralInfoResponse | null>(null);

  const [loading, setLoading] = useState(true);
  const [buyingSku, setBuyingSku] = useState<string>('');
  const [checkoutOrder, setCheckoutOrder] = useState<Order | null>(null);
  const [checkoutPayUrl, setCheckoutPayUrl] = useState<string>('');

  const [bindCodeInput, setBindCodeInput] = useState('');
  const [bindingRef, setBindingRef] = useState(false);

  const [notice, setNotice] = useState('');
  const [noticeKind, setNoticeKind] = useState<'' | 'ok' | 'error'>('');

  const showNotice = useCallback((msg: string, kind: '' | 'ok' | 'error' = '') => {
    setNotice(msg);
    setNoticeKind(kind);
  }, []);

  const loadBillingData = useCallback(async () => {
    try {
      const plansRes = await getBillingPlans();
      setPlans(plansRes.plans || []);
      setPricing(plansRes.pricing || null);
    } catch (e) {
      showNotice(`加载商品目录失败：${e instanceof Error ? e.message : '未知错误'}`, 'error');
    }

    if (auth.authenticated) {
      const [balRes, ordRes, ledRes, refRes] = await Promise.allSettled([
        getBillingBalance(),
        listOrders(20, 0),
        getBillingLedger(30, 0),
        getReferralInfo(),
      ]);

      if (balRes.status === 'fulfilled') setBalanceInfo(balRes.value);
      if (ordRes.status === 'fulfilled') setOrders(ordRes.value.items || []);
      if (ledRes.status === 'fulfilled') setLedger(ledRes.value.items || []);
      if (refRes.status === 'fulfilled') setReferral(refRes.value);
    } else {
      setBalanceInfo(null);
      setOrders([]);
      setLedger([]);
      setReferral(null);
    }
    setLoading(false);
  }, [auth.authenticated, showNotice]);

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

  const handleOrderPaid = useCallback(
    async (paidOrder: Order) => {
      showNotice(`订单 ${paidOrder.order_no}（${paidOrder.title}）支付成功，权益已到账！`, 'ok');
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

  const isAdminUnlimited = Boolean(
    auth.user?.role === 'admin' || auth.unlimited_credits || balanceInfo?.unlimited_credits,
  );
  const sub = balanceInfo?.subscription || auth.subscription;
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

        {notice && (
          <div className={`notice${noticeKind ? ` ${noticeKind}` : ''}`} role="status">
            <span>{notice}</span>
            <button type="button" className="dm-btn secondary sm" onClick={() => setNotice('')}>
              关闭
            </button>
          </div>
        )}

        {!auth.auth_enabled && (
          <div className="notice ok">
            当前站点处于本地开放模式（AUTH_ENABLED=0），无需登录与扣点即可体验全部功能；以下为商业化商品与定价预览。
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
                  : sub && sub.status === 'active'
                    ? PLAN_NAME_TEXT[sub.plan_code] || sub.plan_code
                    : '未开通'}
              </div>
              <div className="kpi-sub">
                {isAdminUnlimited
                  ? '自动解锁创作者月卡 / VIP 插队 / 剪映草稿 / 赛后监测 / 豁免限流'
                  : sub && sub.status === 'active'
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

        {/* 创作者会员订阅 */}
        {subPlans.length > 0 && (
          <section className="mb-6">
            <div className="mb-3 flex flex-wrap items-baseline justify-between gap-2">
              <h2 className="m-0 flex items-center gap-2 text-lg font-extrabold text-white">
                <Crown className="h-5 w-5 text-[#f0b849]" />
                创作者会员订阅
              </h2>
              <span className="text-xs text-white/55">
                全特效免扣点 · VIP 优先队列 · 剪映多轨草稿 · 赛后自动监测
              </span>
            </div>

            <div className="grid grid-cols-1 gap-4 md:grid-cols-2">
              {subPlans.map((sku) => (
                <div
                  key={sku.sku}
                  data-sku={sku.sku}
                  className="relative flex flex-col justify-between gap-4 overflow-hidden rounded-2xl border border-[#f0b849]/45 bg-gradient-to-br from-[#231b0e]/90 via-[#12151f] to-[#0b0d13] p-6 shadow-[0_14px_40px_rgba(0,0,0,0.45)]"
                >
                  <div>
                    <div className="flex items-center justify-between gap-2">
                      <span className="text-base font-extrabold text-white">{sku.name}</span>
                      {sku.badge && <span className="pill gold">{sku.badge}</span>}
                    </div>
                    <div className="mt-3 text-3xl font-black tracking-tight text-[#f0b849] dm-tnum">
                      {fmtYuan(sku.amount_fen)}
                    </div>
                    <p className="mt-2 mb-0 text-xs leading-relaxed text-white/70">
                      {sku.description}
                    </p>
                    <ul className="mt-4 mb-0 space-y-1.5 pl-0 list-none text-xs text-white/75">
                      <li className="flex items-center gap-2">
                        <Check className="h-3.5 w-3.5 text-[#f0b849]" />
                        全模板 1080p60 无水印原画 + 自定义主播角标
                      </li>
                      <li className="flex items-center gap-2">
                        <Check className="h-3.5 w-3.5 text-[#f0b849]" />
                        VIP 高优先级渲染队列插队 + 剪映多轨草稿 .zip
                      </li>
                      <li className="flex items-center gap-2">
                        <Check className="h-3.5 w-3.5 text-[#f0b849]" />
                        后台赛后高杀局自动巡检提醒
                      </li>
                    </ul>
                  </div>

                  <button
                    type="button"
                    className="dm-btn gold w-full py-2.5"
                    disabled={buyingSku === sku.sku}
                    onClick={() => void handleBuy(sku)}
                  >
                    {buyingSku === sku.sku ? '下单中…' : `立即开通 ${fmtYuan(sku.amount_fen)}`}
                  </button>
                </div>
              ))}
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
                    disabled={buyingSku === sku.sku}
                    onClick={() => void handleBuy(sku)}
                  >
                    {buyingSku === sku.sku ? '下单中…' : `立即购买 ${fmtYuan(sku.amount_fen)}`}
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
                              <button
                                type="button"
                                className="dm-btn sm"
                                onClick={() => {
                                  setCheckoutOrder(o);
                                  setCheckoutPayUrl(o.pay_url || '');
                                }}
                              >
                                继续支付
                              </button>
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

            <section className="card !mb-0">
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
                        <th>类型</th>
                        <th>可用变动</th>
                        <th>冻结变动</th>
                        <th>变动后余额</th>
                        <th>备注</th>
                      </tr>
                    </thead>
                    <tbody>
                      {ledger.map((item) => (
                        <tr key={item.id}>
                          <td className="num">{fmtISOTime(item.created_at)}</td>
                          <td>{LEDGER_KIND_TEXT[item.kind] || item.kind}</td>
                          <td
                            className="num font-bold"
                            style={{
                              color:
                                item.delta_balance > 0
                                  ? 'var(--ok)'
                                  : item.delta_balance < 0
                                    ? 'var(--bad)'
                                    : 'var(--muted)',
                            }}
                          >
                            {item.delta_balance > 0 ? `+${item.delta_balance}` : item.delta_balance}
                          </td>
                          <td className="num">
                            {item.delta_frozen > 0 ? `+${item.delta_frozen}` : item.delta_frozen}
                          </td>
                          <td className="num">{item.balance_after}</td>
                          <td>{item.note || item.ref_id || '—'}</td>
                        </tr>
                      ))}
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
          onClose={() => {
            setCheckoutOrder(null);
            setCheckoutPayUrl('');
          }}
          onPaid={handleOrderPaid}
        />
      </main>
    </div>
  );
}

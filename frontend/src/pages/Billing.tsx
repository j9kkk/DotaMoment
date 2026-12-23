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

  // 支持从 ?sandbox_order=DM... 恢复收银台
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
    <main className="page-main">
      <div className="page-header">
        <div>
          <h1>会员与积分中心</h1>
          <p className="page-sub">
            开通创作者月卡享 60 次全特效免扣点与 VIP 优先插队，或按需充值永不过期的积分包。
          </p>
        </div>
        {auth.auth_enabled && (
          <span className="pill info">
            支付通道：{auth.features.payment_provider === 'wechat_v3' ? '微信支付 V3' : 'Sandbox 模拟支付'}
          </span>
        )}
      </div>

      {notice && (
        <div className={`notice${noticeKind ? ` ${noticeKind}` : ''}`} role="status">
          <span>{notice}</span>
          <button type="button" className="secondary sm" onClick={() => setNotice('')}>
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
        <div className="card" style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 12, flexWrap: 'wrap' }}>
          <div>
            <strong>登录后查看积分余额、充值记录与专属邀请返点</strong>
            <div className="page-sub">
              新用户首次登录自动获赠 {pricing?.signup_bonus_credits ?? 20} 积分，立享 1080p60 原画与去水印。
            </div>
          </div>
          <button type="button" onClick={() => openAuthModal('login')}>
            立即登录 / 注册
          </button>
        </div>
      )}

      {/* 账户资产 KPI */}
      {auth.authenticated && (
        <section className="kpi-grid" aria-label="账户资产概览">
          <div className="kpi-card">
            <div className="kpi-label">可用积分</div>
            <div className="kpi-value">
              {isAdminUnlimited ? '∞ 无限' : (balanceInfo?.balance ?? auth.balance)}
            </div>
            <div className="kpi-sub">
              {isAdminUnlimited
                ? `管理员最高权限 · 全功能 0 扣点（账面 ${balanceInfo?.balance ?? auth.balance}）`
                : `冻结中：${balanceInfo?.frozen ?? auth.frozen} 积分`}
            </div>
          </div>
          <div className="kpi-card">
            <div className="kpi-label">创作者会员状态</div>
            <div className="kpi-value" style={{ fontSize: 18 }}>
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
                  : '开通即享 VIP 优先插队 + 去水印'}
            </div>
          </div>
          <div className="kpi-card">
            <div className="kpi-label">累计获得积分</div>
            <div className="kpi-value">{balanceInfo?.total_earned ?? 0}</div>
            <div className="kpi-sub">含充值、赠礼与邀请返点</div>
          </div>
          <div className="kpi-card">
            <div className="kpi-label">累计消耗积分</div>
            <div className="kpi-value">{balanceInfo?.total_spent ?? 0}</div>
            <div className="kpi-sub">任务失败/取消均自动全额退还</div>
          </div>
        </section>
      )}

      {/* 商品目录：创作者会员 */}
      {subPlans.length > 0 && (
        <section className="card">
          <div className="card-title">
            <span>创作者会员订阅</span>
            <span className="hint">全特效免扣点 · VIP 优先队列 · 超额享 5 折</span>
          </div>
          <div className="sku-grid">
            {subPlans.map((sku) => (
              <div key={sku.sku} className="sku-card featured" data-sku={sku.sku}>
                <div className="sku-head">
                  <div className="sku-name">{sku.name}</div>
                  {sku.badge && <span className="pill gold">{sku.badge}</span>}
                </div>
                <div className="sku-price">{fmtYuan(sku.amount_fen)}</div>
                <div className="sku-desc">{sku.description}</div>
                <button
                  type="button"
                  className="gold"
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

      {/* 商品目录：积分包 */}
      <section className="card">
        <div className="card-title">
          <span>按需积分充值包</span>
          <span className="hint">积分长期有效 · 母带复用仅 3 折积分</span>
        </div>
        {loading && plans.length === 0 ? (
          <div className="empty">正在加载商品目录…</div>
        ) : (
          <div className="sku-grid">
            {creditPlans.map((sku) => (
              <div key={sku.sku} className="sku-card" data-sku={sku.sku}>
                <div className="sku-head">
                  <div className="sku-name">{sku.name}</div>
                  {sku.badge && <span className="pill info">{sku.badge}</span>}
                </div>
                <div className="sku-price">{fmtYuan(sku.amount_fen)}</div>
                <div className="sku-desc">{sku.description}</div>
                <button
                  type="button"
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
          <div className="field-help" style={{ marginTop: 12 }}>
            计费说明：基础录制 {pricing.base_render_credits} 积分 · 母带复用 {pricing.master_reuse_credits} 积分 ·
            高级模板 +{pricing.premium_template_credits} · 1080p60 原画 +{pricing.quality_high_credits} ·
            去水印 +{pricing.no_watermark_credits} · 自定义角标 +{pricing.custom_tag_credits} ·
            自定义片段 +{pricing.custom_clips_credits}。
          </div>
        )}
      </section>

      {/* 邀请有礼 */}
      {auth.authenticated && referral && (
        <section className="card">
          <div className="card-title">
            <span>邀请好友得积分</span>
            <span className="hint">
              好友完成首单成片：你得 +{referral.reward_inviter} 积分，好友得 +{referral.reward_invitee} 积分
            </span>
          </div>
          <div className="referral-grid">
            <div className="ref-box">
              <div className="kpi-label">我的专属邀请码</div>
              <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 10, marginTop: 4 }}>
                <span className="ref-code mono">{referral.referral_code}</span>
                <button type="button" className="sm" onClick={() => void handleCopyRefLink()}>
                  复制邀请链接
                </button>
              </div>
              <div className="field-help" style={{ marginTop: 8 }}>
                已邀请 {referral.stats.invited_count} 人 · 已首单奖励 {referral.stats.rewarded_count} 人 ·
                累计获赠 <strong>{referral.stats.total_earned_credits}</strong> 积分
              </div>
            </div>

            <div className="ref-box">
              <div className="kpi-label">绑定好友邀请码</div>
              {referral.referred_by ? (
                <div style={{ marginTop: 8, fontSize: 13 }}>
                  已绑定邀请人：<span className="mono">{referral.referred_by}</span>
                </div>
              ) : (
                <form
                  style={{ display: 'flex', gap: 8, marginTop: 8 }}
                  onSubmit={(e) => void handleBindReferral(e)}
                >
                  <input
                    value={bindCodeInput}
                    onChange={(e) => setBindCodeInput(e.target.value)}
                    placeholder="输入 8 位好友邀请码"
                    maxLength={16}
                  />
                  <button type="submit" className="sm" disabled={bindingRef}>
                    {bindingRef ? '绑定中…' : '绑定'}
                  </button>
                </form>
              )}
            </div>
          </div>
        </section>
      )}

      {/* 订单记录 */}
      {auth.authenticated && (
        <section className="card">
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
                            className="sm"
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
      )}

      {/* 积分流水 */}
      {auth.authenticated && (
        <section className="card">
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
                        className="num"
                        style={{
                          color:
                            item.delta_balance > 0
                              ? 'var(--ok)'
                              : item.delta_balance < 0
                                ? 'var(--bad)'
                                : 'var(--muted)',
                          fontWeight: 600,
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
  );
}

import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { CheckoutModal } from '../components/CheckoutModal';
import { CostPreviewBar } from '../components/CostPreviewBar';
import { PublishKitModal } from '../components/PublishKitModal';
import { ReRenderModal } from '../components/ReRenderModal';
import { AuthProvider } from '../context/AuthContext';
import { Admin } from '../pages/Admin';
import { Billing } from '../pages/Billing';
import { Settings } from '../pages/Settings';
import type { Job, Order, Template } from '../types/api';
import { buildBillingHref, formatLedgerEntry } from '../utils/format';

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

function makeAuthPayload(overrides: Record<string, unknown> = {}) {
  return {
    auth_enabled: true,
    authenticated: true,
    is_guest: false,
    guest_id: '',
    user: {
      user_id: 'u_p3',
      email: 'p3@example.com',
      role: 'user',
      nickname: '创作者小王',
      steam32_id: 170896543,
      referral_code: 'P3REF888',
      status: 'active',
      created_at: '2026-12-20T00:00:00Z',
      updated_at: '2026-12-20T00:00:00Z',
    },
    balance: 15,
    frozen: 0,
    unlimited_credits: false,
    subscription: null,
    guest_quota: { day: '2026-12-24', used: 0, limit: 2, remaining: 2 },
    features: {
      dev_login_enabled: true,
      wechat_web_enabled: false,
      wechat_mp_enabled: false,
      payment_provider: 'sandbox',
      admin_dev_open: false,
      watcher_enabled: true,
    },
    ...overrides,
  };
}

const SAMPLE_PLANS = {
  plans: [
    {
      sku: 'credits_50',
      kind: 'credits',
      name: '体验积分包（50 积分）',
      description: '到账 50 积分，长期有效',
      amount_fen: 990,
      currency: 'CNY',
      credits: 50,
    },
    {
      sku: 'sub_creator_monthly',
      kind: 'subscription',
      name: '创作者月卡',
      description: '畅享全模板无水印与剪映草稿',
      amount_fen: 3990,
      currency: 'CNY',
      plan_code: 'creator_monthly',
      duration_days: 30,
      monthly_quota: 60,
      badge: '最受欢迎',
    },
  ],
  pricing: {
    base_render_credits: 10,
    master_reuse_credits: 3,
    premium_template_credits: 2,
    quality_high_credits: 5,
    no_watermark_credits: 3,
    custom_tag_credits: 3,
    custom_clips_credits: 5,
    signup_bonus_credits: 20,
    referral_inviter_credits: 20,
    referral_invitee_credits: 10,
    premium_template_ids: ['phonk-montage-9x16'],
  },
};

afterEach(() => {
  vi.restoreAllMocks();
  window.localStorage.clear();
  window.sessionStorage.clear();
});

describe('Phase 3 Web Frontend Upgrades', () => {
  it('1a. formatLedgerEntry & buildBillingHref translate double-entry rows into friendly Chinese', () => {
    expect(buildBillingHref({ from: 'studio', need: 7.2 })).toBe('/billing?from=studio&need=8');
    expect(buildBillingHref({ from: 'studio' })).toBe('/billing?from=studio');

    const freeze = formatLedgerEntry({
      id: 1,
      user_id: 'u1',
      kind: 'freeze',
      delta_balance: -10,
      delta_frozen: 10,
      balance_after: 40,
      frozen_after: 10,
      ref_id: 'job_1',
      created_at: '2026-12-24T00:00:00Z',
    });
    expect(freeze.label).toBe('预扣冻结');
    expect(freeze.amountText).toBe('-10 积分（冻结中）');

    const settle = formatLedgerEntry({
      id: 2,
      user_id: 'u1',
      kind: 'settle',
      delta_balance: 0,
      delta_frozen: -10,
      balance_after: 40,
      frozen_after: 0,
      ref_id: 'job_1',
      created_at: '2026-12-24T00:01:00Z',
    });
    expect(settle.label).toBe('渲染结算');
    expect(settle.amountText).toBe('-10 积分');
    expect(settle.tone).toBe('negative');

    const refund = formatLedgerEntry({
      id: 3,
      user_id: 'u1',
      kind: 'refund',
      delta_balance: 10,
      delta_frozen: -10,
      balance_after: 50,
      frozen_after: 0,
      ref_id: 'job_2',
      created_at: '2026-12-24T00:02:00Z',
    });
    expect(refund.label).toBe('任务取消或失败退还');
    expect(refund.amountText).toBe('+10 积分');

    const clawback = formatLedgerEntry({
      id: 4,
      user_id: 'u1',
      kind: 'admin_refund',
      delta_balance: -50,
      delta_frozen: 0,
      balance_after: 0,
      frozen_after: 0,
      ref_id: 'DM_ORD_1',
      created_at: '2026-12-24T00:03:00Z',
    });
    expect(clawback.label).toBe('退款扣回');
    expect(clawback.amountText).toBe('-50 积分');
  });

  it('1b. Billing renders benefits table, sub duration/quota/50% rule, studio return flow, friendly ledger, error retry, and pending order cancel', async () => {
    const user = userEvent.setup();
    let failLedgerOnce = true;
    const cancelledOrders: string[] = [];
    let ordersState: Order[] = [
      {
        order_no: 'DM_PENDING_1',
        user_id: 'u_p3',
        sku: 'credits_50',
        title: '体验积分包（50 积分）',
        amount_fen: 990,
        currency: 'CNY',
        channel: 'sandbox',
        provider: 'sandbox',
        status: 'pending',
        pay_url: '/billing?sandbox_order=DM_PENDING_1',
        expires_at: '2026-12-24T12:00:00Z',
        created_at: '2026-12-24T11:30:00Z',
        updated_at: '2026-12-24T11:30:00Z',
      },
    ];

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = (init?.method || 'GET').toUpperCase();

      if (url === '/api/auth/me') {
        return jsonResponse(
          makeAuthPayload({
            subscription: {
              subscription_id: 'sub_1',
              user_id: 'u_p3',
              plan_code: 'creator_monthly',
              status: 'active',
              started_at: '2026-12-01T00:00:00Z',
              expires_at: '2027-01-01T00:00:00Z',
              monthly_quota: 60,
              used_quota: 12,
              quota_remaining: 48,
              quota_reset_at: '2027-01-01T00:00:00Z',
            },
          }),
        );
      }
      if (url === '/api/billing/plans') return jsonResponse(SAMPLE_PLANS);
      if (url === '/api/billing/balance') {
        return jsonResponse({
          user_id: 'u_p3',
          balance: 15,
          frozen: 0,
          total_earned: 65,
          total_spent: 50,
          subscription: {
            subscription_id: 'sub_1',
            user_id: 'u_p3',
            plan_code: 'creator_monthly',
            status: 'active',
            started_at: '2026-12-01T00:00:00Z',
            expires_at: '2027-01-01T00:00:00Z',
            monthly_quota: 60,
            used_quota: 12,
            quota_remaining: 48,
            quota_reset_at: '2027-01-01T00:00:00Z',
          },
        });
      }
      if (url.startsWith('/api/billing/orders?')) {
        return jsonResponse({ items: ordersState, total: ordersState.length });
      }
      if (url === '/api/billing/orders/DM_PENDING_1/cancel' && method === 'POST') {
        cancelledOrders.push('DM_PENDING_1');
        ordersState = [{ ...ordersState[0], status: 'closed' }];
        return jsonResponse({ ok: true, order: ordersState[0] });
      }
      if (url === '/api/billing/orders' && method === 'POST') {
        const created: Order = {
          order_no: 'DM_NEW_2',
          user_id: 'u_p3',
          sku: 'credits_50',
          title: '体验积分包（50 积分）',
          amount_fen: 990,
          currency: 'CNY',
          channel: 'sandbox',
          provider: 'sandbox',
          status: 'pending',
          pay_url: '/billing?sandbox_order=DM_NEW_2',
          expires_at: '2026-12-24T12:30:00Z',
          created_at: '2026-12-24T12:00:00Z',
          updated_at: '2026-12-24T12:00:00Z',
        };
        ordersState = [created, ...ordersState];
        return jsonResponse({ order: created, pay_url: created.pay_url, prepay_params: null });
      }
      if (url === '/api/billing/sandbox/pay/DM_NEW_2' && method === 'POST') {
        ordersState = ordersState.map((o) =>
          o.order_no === 'DM_NEW_2' ? { ...o, status: 'paid' } : o,
        );
        return jsonResponse({ ok: true, order: { ...ordersState[0], status: 'paid' } });
      }
      if (url.startsWith('/api/billing/ledger?')) {
        if (failLedgerOnce) {
          return jsonResponse({ error: 'ledger db busy' }, 500);
        }
        return jsonResponse({
          items: [
            {
              id: 101,
              user_id: 'u_p3',
              kind: 'settle',
              delta_balance: 0,
              delta_frozen: -10,
              balance_after: 15,
              frozen_after: 0,
              ref_id: 'job_abc',
              note: '任务完成核销积分',
              created_at: '2026-12-24T10:00:00Z',
            },
          ],
          total: 1,
          limit: 30,
          offset: 0,
        });
      }
      if (url === '/api/me/referral') {
        return jsonResponse({
          referral_code: 'P3REF888',
          share_url: 'http://localhost/?ref=P3REF888',
          referred_by: '',
          reward_inviter: 20,
          reward_invitee: 10,
          stats: { invited_count: 0, rewarded_count: 0, total_earned_credits: 0 },
        });
      }
      return jsonResponse({});
    });

    render(
      <MemoryRouter initialEntries={['/billing?from=studio&need=12']}>
        <AuthProvider>
          <Billing />
        </AuthProvider>
      </MemoryRouter>,
    );

    // 1. Studio return banner with exact credit gap
    const returnBanner = await screen.findByTestId('studio-return-banner');
    expect(returnBanner).toHaveTextContent('当前创作还差 12 积分');

    // 2. Benefits comparison table & sub card duration/quota/50% rule & current plan badge
    const compareTable = screen.getByTestId('benefits-comparison-table');
    expect(compareTable).toHaveTextContent('剪映多轨草稿 (.zip)');
    expect(compareTable).toHaveTextContent('请勿为此购买积分包');
    const subCard = document.querySelector('[data-sku="sub_creator_monthly"]') as HTMLElement;
    expect(within(subCard).getByTestId('current-plan-badge')).toHaveTextContent('当前方案 · 续费顺延');
    expect(subCard).toHaveTextContent('30 天');
    expect(subCard).toHaveTextContent('每周期 60 次免扣点');
    expect(subCard).toHaveTextContent('5 折优惠');

    // 3. Explicit Promise.allSettled error banner + retry recovers friendly ledger
    const errBanner = await screen.findByTestId('billing-load-error');
    expect(errBanner).toHaveTextContent('ledger db busy');
    failLedgerOnce = false;
    await user.click(within(errBanner).getByRole('button', { name: '重试加载' }));
    await waitFor(() => {
      expect(screen.queryByTestId('billing-load-error')).not.toBeInTheDocument();
    });
    const ledgerSection = screen.getByTestId('billing-ledger-section');
    expect(ledgerSection).toHaveTextContent('渲染结算');
    expect(ledgerSection).toHaveTextContent('-10 积分');
    expect(ledgerSection).not.toHaveTextContent('冻结变动');

    // 4. Cancel pending order from table
    await user.click(screen.getByRole('button', { name: '取消订单' }));
    await waitFor(() => {
      expect(cancelledOrders).toEqual(['DM_PENDING_1']);
      expect(screen.getByRole('status')).toHaveTextContent('订单 DM_PENDING_1 已取消');
    });

    // 5. Pay new order -> shows one-click 返回继续创作 button
    await user.click(screen.getByRole('button', { name: '立即购买 ¥9.90' }));
    const dialog = await screen.findByRole('dialog', { name: '订单收银台' });
    await user.click(within(dialog).getByRole('button', { name: '一键模拟支付 ¥9.90' }));
    await waitFor(() => {
      expect(within(dialog).getByTestId('checkout-return-studio-btn')).toHaveAttribute('href', '/studio');
    });
    expect(screen.getByTestId('return-studio-after-pay')).toHaveAttribute('href', '/studio');
  });

  it('1c. Billing open mode disables purchase without login modal; CheckoutModal handles Native countdown, cancel, closed & refunded states; CostPreviewBar & ReRenderModal pass studio return params', async () => {
    const user = userEvent.setup();
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = (init?.method || 'GET').toUpperCase();
      if (url === '/api/auth/me') {
        return jsonResponse(
          makeAuthPayload({
            auth_enabled: false,
            authenticated: false,
            user: null,
          }),
        );
      }
      if (url === '/api/billing/plans') return jsonResponse(SAMPLE_PLANS);
      if (url === '/api/billing/orders/DM_NATIVE_1/cancel' && method === 'POST') {
        return jsonResponse({
          ok: true,
          order: {
            order_no: 'DM_NATIVE_1',
            user_id: 'u_p3',
            sku: 'credits_50',
            title: '体验积分包',
            amount_fen: 990,
            currency: 'CNY',
            channel: 'native',
            provider: 'wechat_v3',
            status: 'closed',
            expires_at: new Date(Date.now() + 20 * 60 * 1000).toISOString(),
            created_at: new Date().toISOString(),
            updated_at: new Date().toISOString(),
          },
        });
      }
      return jsonResponse({});
    });

    const billingView = render(
      <MemoryRouter initialEntries={['/billing']}>
        <AuthProvider>
          <Billing />
        </AuthProvider>
      </MemoryRouter>,
    );
    await screen.findByTestId('billing-open-mode-notice');
    const openBtns = screen.getAllByRole('button', { name: '开放模式免费畅享' });
    expect(openBtns.length).toBeGreaterThanOrEqual(2);
    for (const btn of openBtns) {
      expect(btn).toBeDisabled();
    }
    billingView.unmount();

    // CheckoutModal: Native pending shows countdown & cancel -> transitions to closed
    const onOrderUpdated = vi.fn();
    const nativeOrder: Order = {
      order_no: 'DM_NATIVE_1',
      user_id: 'u_p3',
      sku: 'credits_50',
      title: '体验积分包',
      amount_fen: 990,
      currency: 'CNY',
      channel: 'native',
      provider: 'wechat_v3',
      status: 'pending',
      pay_url: 'weixin://wxpay/bizpayurl?pr=test123',
      expires_at: new Date(Date.now() + 25 * 60 * 1000).toISOString(),
      created_at: new Date().toISOString(),
      updated_at: new Date().toISOString(),
    };
    const modalView = render(
      <MemoryRouter>
        <CheckoutModal
          order={nativeOrder}
          payUrl={nativeOrder.pay_url || ''}
          onClose={vi.fn()}
          onPaid={vi.fn()}
          onOrderUpdated={onOrderUpdated}
        />
      </MemoryRouter>,
    );
    expect(screen.getByTestId('checkout-countdown')).toHaveTextContent(/剩余有效时间 \d{2}:\d{2}/);
    await user.click(screen.getByTestId('checkout-cancel-btn'));
    await waitFor(() => {
      expect(screen.getByTestId('checkout-closed-state')).toHaveTextContent('订单已取消或已过期');
    });
    expect(onOrderUpdated).toHaveBeenCalledTimes(1);

    // Refunded terminal state
    modalView.rerender(
      <MemoryRouter>
        <CheckoutModal
          order={{ ...nativeOrder, status: 'refunded' }}
          payUrl=""
          onClose={vi.fn()}
          onPaid={vi.fn()}
        />
      </MemoryRouter>,
    );
    expect(screen.getByTestId('checkout-refunded-state')).toHaveTextContent('订单已退款');
    modalView.unmount();

    // CostPreviewBar & ReRenderModal carry ?from=studio&need=X
    render(
      <MemoryRouter>
        <CostPreviewBar
          authEnabled
          authStatus="ready"
          loading={false}
          onOpenLogin={vi.fn()}
          decision={{
            allowed: false,
            denial_code: 'INSUFFICIENT_CREDITS',
            denial_message: '积分不足',
            plan_used: 'credits',
            billing_mode: 'credits',
            priority: 5,
            cost_credits: 15,
            effective_quality: 'high',
            effective_watermark: false,
            has_master_tape: false,
            breakdown: [],
            available_credits: 4,
            sub_quota_remaining: 0,
          }}
        />
      </MemoryRouter>,
    );
    expect(screen.getByRole('link', { name: '前往充值 / 开月卡' })).toHaveAttribute(
      'href',
      '/billing?from=studio&need=11',
    );

    // ReRenderModal insufficient credits link
    vi.restoreAllMocks();
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/auth/me') return jsonResponse(makeAuthPayload());
      if (url === '/api/billing/estimate') {
        return jsonResponse({
          allowed: false,
          denial_code: 'INSUFFICIENT_CREDITS',
          denial_message: '余额不足',
          plan_used: 'credits',
          billing_mode: 'credits',
          priority: 5,
          cost_credits: 10,
          effective_quality: 'social',
          effective_watermark: true,
          has_master_tape: false,
          breakdown: [],
          available_credits: 3,
          sub_quota_remaining: 0,
        });
      }
      return jsonResponse({});
    });
    const templates: Template[] = [
      { id: 't1', name: '模板1', description: '', aspect: '16:9', width: 1920, height: 1080, fps: 60, is_default: true },
      { id: 't2', name: '模板2', description: '', aspect: '9:16', width: 1080, height: 1920, fps: 60, is_default: false },
    ];
    const job: Job = {
      job_id: 'j1',
      match_id: 100,
      steam32_id: 200,
      template_id: 't1',
      priority: 0,
      queue_position: 0,
      status: 'done',
      stage: 'rendered',
      progress: 100,
      created_at: '2026-12-24T00:00:00Z',
      updated_at: '2026-12-24T00:00:00Z',
    };
    render(
      <MemoryRouter>
        <AuthProvider>
          <ReRenderModal open job={job} templates={templates} onClose={vi.fn()} onConfirm={vi.fn()} />
        </AuthProvider>
      </MemoryRouter>,
    );
    await waitFor(() => {
      expect(screen.getByRole('link', { name: '去充值 / 开月卡' })).toHaveAttribute(
        'href',
        '/billing?from=studio&need=7',
      );
    });
  });

  it('2. Settings decouples loadWatchState from localSteamDraft, unifies form submit, disables on watcher_enabled=false/non-member, and allows in-place alert dismiss & Studio jump', async () => {
    const user = userEvent.setup();
    let watchGetCount = 0;
    const watchPutCalls: Array<Record<string, unknown>> = [];
    const dismissedIds: number[] = [];

    // Part A: Open mode typing in localSteamDraft MUST NOT re-trigger GET /api/me/watch or overwrite min_kills
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = (init?.method || 'GET').toUpperCase();
      if (url === '/api/auth/me') {
        return jsonResponse(
          makeAuthPayload({
            auth_enabled: false,
            authenticated: false,
            user: null,
            features: {
              dev_login_enabled: false,
              wechat_web_enabled: false,
              wechat_mp_enabled: false,
              payment_provider: 'sandbox',
              watcher_enabled: true,
            },
          }),
        );
      }
      if (url === '/api/me/watch' && method === 'GET') {
        watchGetCount += 1;
        return jsonResponse({
          watch: {
            user_id: 'open',
            steam32_id: 0,
            enabled: false,
            min_kills: 10,
            notify_wechat: false,
            last_seen_match_id: 0,
            last_checked_at: '2026-12-24T08:00:00Z',
            created_at: '2026-12-24T00:00:00Z',
            updated_at: '2026-12-24T08:00:00Z',
          },
          eligible: true,
          unread_count: 2,
          watcher_enabled: true,
          last_checked_at: '2026-12-24T08:00:00Z',
        });
      }
      if (url === '/api/me/watch' && method === 'PUT') {
        const body = JSON.parse(String(init?.body || '{}')) as Record<string, unknown>;
        watchPutCalls.push(body);
        return jsonResponse({
          ok: true,
          eligible: true,
          watch: {
            user_id: 'open',
            steam32_id: body.steam32_id,
            enabled: Boolean(body.enabled),
            min_kills: body.min_kills,
            notify_wechat: false,
            last_seen_match_id: 0,
            last_checked_at: '2026-12-24T08:00:00Z',
            created_at: '2026-12-24T00:00:00Z',
            updated_at: '2026-12-24T08:05:00Z',
          },
        });
      }
      if (url.startsWith('/api/me/watch/alerts') && method === 'GET') {
        return jsonResponse({
          unread_count: 2,
          items: [
            {
              alert_id: 501,
              user_id: 'open',
              match_id: 888111,
              steam32_id: 172287252,
              hero_cn: '影魔',
              kills: 20,
              deaths: 1,
              assists: 8,
              win: true,
              reason: '单场 20 杀',
              status: 'unread',
              created_at: '2026-12-24T07:50:00Z',
            },
            {
              alert_id: 502,
              user_id: 'open',
              match_id: 888222,
              steam32_id: 172287252,
              hero_cn: '帕克',
              kills: 14,
              deaths: 0,
              assists: 16,
              win: true,
              reason: '0 死超神',
              status: 'unread',
              created_at: '2026-12-24T07:55:00Z',
            },
          ],
        });
      }
      if (url === '/api/me/watch/alerts/501/dismiss' && method === 'POST') {
        dismissedIds.push(501);
        return jsonResponse({ ok: true, alert_id: 501 });
      }
      return jsonResponse({});
    });

    const openView = render(
      <MemoryRouter initialEntries={['/settings']}>
        <AuthProvider>
          <Settings />
        </AuthProvider>
      </MemoryRouter>,
    );

    const watchCard = await screen.findByTestId('watch-control-card');
    expect(watchCard).toHaveTextContent('赛后高光自动发现（发现后站内提醒，不会自动录屏扣费）');
    await waitFor(() => {
      expect(screen.getByTestId('watch-last-checked')).not.toHaveTextContent('尚未巡检');
      expect(watchGetCount).toBeGreaterThanOrEqual(1);
    });
    const initialGetCount = watchGetCount;

    // Edit min_kills and type steam32 -> MUST NOT re-fetch /api/me/watch or wipe min_kills
    const minKillsInput = within(watchCard).getByLabelText('最低击杀阈值') as HTMLInputElement;
    await user.clear(minKillsInput);
    await user.type(minKillsInput, '15');

    const steamWatchInput = within(watchCard).getByLabelText('监测 Steam32');
    await user.type(steamWatchInput, '172287252');
    expect(watchGetCount).toBe(initialGetCount);
    expect(minKillsInput.value).toBe('15');

    // Toggling checkbox MUST NOT auto-save; unified submit happens on clicking 保存监测设置
    await user.click(within(watchCard).getByLabelText('开启赛后自动监测'));
    expect(watchPutCalls).toHaveLength(0);

    await user.click(within(watchCard).getByRole('button', { name: '保存监测设置' }));
    await waitFor(() => {
      expect(watchPutCalls).toHaveLength(1);
    });
    expect(watchPutCalls[0]).toMatchObject({
      steam32_id: 172287252,
      enabled: true,
      min_kills: 15,
    });

    // In-place alert actions: Studio link with match_id & steam32 + dismiss button
    expect(screen.getByTestId('watch-alert-studio-501')).toHaveAttribute(
      'href',
      '/studio?match_id=888111&steam32=172287252',
    );
    await user.click(screen.getByTestId('watch-alert-dismiss-501'));
    await waitFor(() => {
      expect(dismissedIds).toEqual([501]);
      expect(screen.queryByTestId('settings-watch-alert-501')).not.toBeInTheDocument();
    });
    openView.unmount();

    // Part B: watcher_enabled === false disables toggle & check-now button with explicit reason
    vi.restoreAllMocks();
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/auth/me') {
        return jsonResponse(
          makeAuthPayload({
            features: {
              dev_login_enabled: true,
              wechat_web_enabled: false,
              wechat_mp_enabled: false,
              payment_provider: 'sandbox',
              watcher_enabled: false,
            },
          }),
        );
      }
      if (url === '/api/me/watch') {
        return jsonResponse({
          watch: null,
          eligible: true,
          unread_count: 0,
          watcher_enabled: false,
        });
      }
      if (url.startsWith('/api/me/watch/alerts')) {
        return jsonResponse({ unread_count: 0, items: [] });
      }
      return jsonResponse({});
    });

    render(
      <MemoryRouter initialEntries={['/settings']}>
        <AuthProvider>
          <Settings />
        </AuthProvider>
      </MemoryRouter>,
    );

    expect(await screen.findByTestId('watch-disabled-reason')).toHaveTextContent(
      '服务端暂未开启赛后自动监测',
    );
    expect(screen.getByLabelText('开启赛后自动监测')).toBeDisabled();
    expect(screen.getByRole('button', { name: '立即检测' })).toBeDisabled();
  });

  it('3. PublishKitModal supports retry on error, disables non-member radios, downloads JianYing zip via fetch+Blob with JSON error handling, shows Win/Mac guide & MP4/ref share actions', async () => {
    const user = userEvent.setup();
    const writeTextMock = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, 'clipboard', {
      value: { writeText: writeTextMock },
      configurable: true,
    });
    const createObjectURLSpy = vi.fn().mockReturnValue('blob:mock-zip');
    const revokeObjectURLSpy = vi.fn();
    Object.defineProperty(URL, 'createObjectURL', {
      value: createObjectURLSpy,
      configurable: true,
      writable: true,
    });
    Object.defineProperty(URL, 'revokeObjectURL', {
      value: revokeObjectURLSpy,
      configurable: true,
      writable: true,
    });

    let kitFailOnce = true;
    let eligible = false;
    let draftFailJson = true;

    const job: Job = {
      job_id: 'job_pk_3',
      match_id: 90001,
      steam32_id: 170896543,
      template_id: 'esports-clean-16x9',
      priority: 5,
      queue_position: 0,
      status: 'done',
      stage: 'rendered',
      progress: 100,
      video_url: '/api/jobs/job_pk_3/video',
      cover_url: '/api/jobs/job_pk_3/cover',
      share_token: 'tok_pk',
      created_at: '2026-12-24T00:00:00Z',
      updated_at: '2026-12-24T00:05:00Z',
    };

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/auth/me') return jsonResponse(makeAuthPayload());
      if (url.startsWith('/api/jobs/job_pk_3/publish-kit')) {
        if (kitFailOnce) {
          kitFailOnce = false;
          return jsonResponse({ error: 'temporary kit timeout' }, 503);
        }
        return jsonResponse({
          job_id: 'job_pk_3',
          match_id: 90001,
          hero_cn: '卡尔',
          kda: '16/2/11',
          top_highlight_cn: '天火狙杀',
          cover_url: '/api/jobs/job_pk_3/cover?t=tok_pk',
          poster_url: '/api/jobs/job_pk_3/poster?t=tok_pk',
          share_url: 'https://dotamoment.example.com/share/job_pk_3?t=tok_pk',
          jianying_eligible: eligible,
          jianying_draft_url: '/api/jobs/job_pk_3/jianying-draft',
          platforms: {
            douyin: {
              platform: 'douyin',
              platform_name: '抖音',
              title: '卡尔天火狙杀',
              description: '高能操作',
              hashtags: ['#Dota2'],
              full_text: '卡尔天火狙杀',
            },
            bilibili: {
              platform: 'bilibili',
              platform_name: 'B站',
              title: 'B站标题',
              description: '简介',
              hashtags: ['Dota2'],
              full_text: 'B站标题',
            },
            wechat: {
              platform: 'wechat',
              platform_name: '微信',
              title: '微信标题',
              description: '简介',
              hashtags: ['#Dota2'],
              full_text: '微信标题',
            },
          },
        });
      }
      if (url.startsWith('/api/jobs/job_pk_3/jianying-draft')) {
        if (draftFailJson) {
          return jsonResponse({ error: '母带文件已过期，无法导出完整草稿' }, 410);
        }
        return new Response(new Blob(['PK\x03\x04zipdata'], { type: 'application/zip' }), {
          status: 200,
          headers: {
            'Content-Type': 'application/zip',
            'Content-Disposition': 'attachment; filename="custom-draft.zip"',
          },
        });
      }
      return jsonResponse({});
    });

    const view = render(
      <MemoryRouter>
        <AuthProvider>
          <PublishKitModal open job={job} onClose={vi.fn()} />
        </AuthProvider>
      </MemoryRouter>,
    );

    // 1. Load failure -> retry button recovers
    expect(await screen.findByTestId('publish-kit-error')).toHaveTextContent('temporary kit timeout');
    await user.click(screen.getByTestId('publish-kit-retry-btn'));

    // 2. Non-member radios disabled + Win/Mac guide + mode diff + MP4 download + ref share link
    await screen.findByTestId('kit-jianying-section');
    expect(screen.getByLabelText('完整草稿包（含干净母带）')).toBeDisabled();
    expect(screen.getByLabelText('仅工程时间轴（轻量）')).toBeDisabled();
    expect(screen.getByTestId('jianying-import-guide')).toHaveTextContent('JianyingPro');
    expect(screen.getByTestId('jianying-mode-diff')).toHaveTextContent('仅工程时间轴（meta）');
    expect(screen.getByTestId('kit-download-mp4-link')).toHaveAttribute(
      'href',
      '/api/jobs/job_pk_3/video',
    );

    await user.click(screen.getByTestId('kit-copy-share-btn'));
    await waitFor(() => {
      expect(writeTextMock).toHaveBeenCalledWith(
        'https://dotamoment.example.com/share/job_pk_3?t=tok_pk&ref=P3REF888',
      );
    });

    // 3. Re-open as eligible member -> fetch+Blob handles JSON error in-place, then downloads valid zip
    eligible = true;
    view.rerender(
      <MemoryRouter>
        <AuthProvider>
          <PublishKitModal open={false} job={job} onClose={vi.fn()} />
        </AuthProvider>
      </MemoryRouter>,
    );
    view.rerender(
      <MemoryRouter>
        <AuthProvider>
          <PublishKitModal open job={job} onClose={vi.fn()} />
        </AuthProvider>
      </MemoryRouter>,
    );

    const dlBtn = await screen.findByTestId('jianying-download-link');
    expect(dlBtn.tagName).toBe('BUTTON');
    await user.click(dlBtn);
    expect(await screen.findByTestId('jianying-download-error')).toHaveTextContent(
      '母带文件已过期，无法导出完整草稿',
    );
    expect(createObjectURLSpy).not.toHaveBeenCalled();

    draftFailJson = false;
    await user.click(dlBtn);
    await waitFor(() => {
      expect(createObjectURLSpy).toHaveBeenCalledTimes(1);
      expect(revokeObjectURLSpy).toHaveBeenCalledWith('blob:mock-zip');
    });
  });

  it('4. Admin loads tabs on-demand, shows Worker health, supports job force-cancel & required-reason order refund, pagination, debounced search, and Chinese template names in funnel', async () => {
    const user = userEvent.setup();
    const requestedUrls: string[] = [];
    const cancelJobCalls: Array<{ url: string; body: Record<string, unknown> }> = [];
    const refundOrderCalls: Array<{ url: string; body: Record<string, unknown> }> = [];

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = (init?.method || 'GET').toUpperCase();
      requestedUrls.push(url);

      if (url === '/api/auth/me') {
        return jsonResponse(
          makeAuthPayload({
            unlimited_credits: true,
            user: {
              ...makeAuthPayload().user,
              user_id: 'u_admin',
              role: 'admin',
              nickname: '超级管理员',
            },
          }),
        );
      }
      if (url === '/api/templates') {
        return jsonResponse({
          default_template_id: 'esports-clean-16x9',
          templates: [
            {
              id: 'esports-clean-16x9',
              name: '电竞简洁风 (16:9)',
              description: '',
              aspect: '16:9',
              width: 1920,
              height: 1080,
              fps: 60,
              is_default: true,
            },
            {
              id: 'douyin-headline-9x16',
              name: '抖音爆款大字报 (9:16)',
              description: '',
              aspect: '9:16',
              width: 1080,
              height: 1920,
              fps: 60,
              is_default: false,
            },
          ],
        });
      }
      if (url === '/api/admin/overview') {
        return jsonResponse({
          users_total: 25,
          active_subs: 4,
          jobs_total: 25,
          jobs_today: 5,
          jobs_by_status: { rendering: 1, done: 24 },
          queue_depth: 1,
          inflight_jobs: 1,
          revenue_fen_total: 9900,
          revenue_fen_today: 990,
          paid_orders_total: 2,
          worker_online: true,
          active_workers: 1,
          worker_count: 2,
          workers: [
            {
              worker_id: 'gpu-worker-01',
              online: true,
              last_seen_at: '2026-12-24T11:20:00Z',
              jobs_claimed: 42,
            },
            {
              worker_id: 'gpu-worker-02',
              online: false,
              last_seen_at: '2026-12-24T09:00:00Z',
              jobs_claimed: 7,
            },
          ],
        });
      }
      if (url.startsWith('/api/admin/jobs?')) {
        const isPage2 = url.includes('offset=20');
        return jsonResponse({
          total: 25,
          items: isPage2
            ? [
                {
                  job_id: 'job_page2_1',
                  user_id: 'u_2',
                  match_id: 99002,
                  steam32_id: 123,
                  template_id: 'esports-clean-16x9',
                  status: 'failed',
                  stage: 'recording',
                  progress: 50,
                  priority: 0,
                  cost_credits: 10,
                  billing_state: 'refunded',
                  retry_count: 2,
                  worker_id: 'gpu-worker-01',
                  error: 'replay download timeout',
                  created_at: '2026-12-24T10:00:00Z',
                  updated_at: '2026-12-24T10:05:00Z',
                },
              ]
            : [
                {
                  job_id: 'job_active_1',
                  user_id: 'u_1',
                  match_id: 99001,
                  steam32_id: 123,
                  template_id: 'esports-clean-16x9',
                  status: 'rendering',
                  stage: 'recording',
                  progress: 35,
                  priority: 10,
                  cost_credits: 10,
                  billing_state: 'frozen',
                  retry_count: 1,
                  worker_id: 'gpu-worker-01',
                  error: '',
                  created_at: '2026-12-24T11:00:00Z',
                  updated_at: '2026-12-24T11:05:00Z',
                },
              ],
        });
      }
      if (url === '/api/admin/jobs/job_active_1/cancel' && method === 'POST') {
        cancelJobCalls.push({ url, body: JSON.parse(String(init?.body || '{}')) });
        return jsonResponse({ ok: true, job_id: 'job_active_1', status: 'cancelled', refunded: true });
      }
      if (url.startsWith('/api/admin/orders?')) {
        return jsonResponse({
          total: 1,
          items: [
            {
              order_no: 'DM_PAID_99',
              user_id: 'u_1',
              sku: 'credits_50',
              title: '体验积分包（50 积分）',
              amount_fen: 990,
              currency: 'CNY',
              channel: 'native',
              provider: 'wechat_v3',
              status: 'paid',
              provider_trade_no: 'WX420000123456',
              paid_at: '2026-12-24T10:30:00Z',
              expires_at: '2026-12-24T11:00:00Z',
              created_at: '2026-12-24T10:28:00Z',
              updated_at: '2026-12-24T10:30:00Z',
            },
          ],
        });
      }
      if (url === '/api/admin/orders/DM_PAID_99/refund' && method === 'POST') {
        refundOrderCalls.push({ url, body: JSON.parse(String(init?.body || '{}')) });
        return jsonResponse({
          ok: true,
          order: { order_no: 'DM_PAID_99', status: 'refunded' },
          clawed_back_credits: 50,
          subscription_cancelled: false,
        });
      }
      if (url.startsWith('/api/admin/funnel')) {
        const is30 = url.includes('days=30');
        if (is30) {
          await new Promise((r) => setTimeout(r, 40));
        }
        return jsonResponse({
          days: is30 ? 30 : 7,
          from_day: is30 ? '2026-11-25' : '2026-12-18',
          to_day: '2026-12-24',
          generated_at: '2026-12-24T11:00:00Z',
          steps: [],
          templates: [
            { template_id: 'douyin-headline-9x16', submits: 20, done: 19, share_opens: 10, paid_orders: 2 },
          ],
          daily: [],
          sources: [],
        });
      }
      return jsonResponse({ items: [], total: 0 });
    });

    render(
      <MemoryRouter initialEntries={['/admin']}>
        <AuthProvider>
          <Admin />
        </AuthProvider>
      </MemoryRouter>,
    );

    // 1. Worker health panel + on-demand loading (orders/users/funnel/audit NOT requested initially)
    const workersPanel = await screen.findByTestId('admin-workers-panel');
    expect(within(workersPanel).getByTestId('worker-node-gpu-worker-01')).toHaveTextContent('在线');
    expect(within(workersPanel).getByTestId('worker-node-gpu-worker-02')).toHaveTextContent('离线');
    expect(requestedUrls.some((u) => u.startsWith('/api/admin/orders'))).toBe(false);
    expect(requestedUrls.some((u) => u.startsWith('/api/admin/users'))).toBe(false);

    // 2. Jobs tab: cancelled option exists, worker_id/retry_count shown, pagination works, force-cancel with reason
    const statusSelect = screen.getByLabelText('按任务状态筛选');
    expect(within(statusSelect).getByRole('option', { name: '已终止' })).toBeInTheDocument();
    await screen.findByText('job_active_1');
    expect(screen.getByTestId('admin-jobs-panel')).toHaveTextContent('重试 1 次');

    await user.click(screen.getByRole('button', { name: '强制终止并退还' }));
    const cancelModal = screen.getByTestId('admin-danger-confirm-modal');
    await user.type(within(cancelModal).getByTestId('admin-danger-reason-input'), '卡死超长渲染强停');
    await user.click(within(cancelModal).getByTestId('admin-danger-confirm-btn'));
    await waitFor(() => {
      expect(cancelJobCalls).toHaveLength(1);
      expect(cancelJobCalls[0].body).toEqual({ reason: '卡死超长渲染强停' });
    });

    // Next page on jobs
    await user.click(within(screen.getByTestId('pagination-jobs')).getByRole('button', { name: '下一页' }));
    await waitFor(() => {
      expect(screen.getByText('job_page2_1')).toBeInTheDocument();
      expect(screen.getByText('replay download timeout')).toBeInTheDocument();
    });

    // 3. Orders tab: provider_trade_no + paid_at + refund requires non-empty reason
    await user.click(screen.getByRole('button', { name: /订单流水/ }));
    await screen.findByText('WX420000123456');
    await user.click(screen.getByRole('button', { name: '退款' }));
    const refundModal = screen.getByTestId('admin-danger-confirm-modal');
    await user.click(within(refundModal).getByTestId('admin-danger-confirm-btn'));
    expect(within(refundModal).getByTestId('admin-danger-error')).toHaveTextContent('请填写订单退款理由');
    expect(refundOrderCalls).toHaveLength(0);

    await user.type(within(refundModal).getByTestId('admin-danger-reason-input'), '用户误购申请退款');
    await user.click(within(refundModal).getByTestId('admin-danger-confirm-btn'));
    await waitFor(() => {
      expect(refundOrderCalls).toHaveLength(1);
      expect(refundOrderCalls[0].body).toEqual({ reason: '用户误购申请退款' });
      expect(screen.getByRole('status')).toHaveTextContent('扣回 50 积分');
    });

    // 4. Funnel tab maps template_id to Chinese name and shows funnelLoading indicator on 7d->30d switch
    await user.click(screen.getByRole('button', { name: '转化漏斗' }));
    await waitFor(() => {
      expect(screen.getByText('抖音爆款大字报 (9:16)')).toBeInTheDocument();
    });
    await user.click(screen.getByRole('button', { name: '近 30 天' }));
    expect(await screen.findByTestId('funnel-loading-indicator')).toHaveTextContent('正在加载近 30 天数据');
    await waitFor(() => {
      expect(screen.getByText('2026-11-25 至 2026-12-24')).toBeInTheDocument();
    });
  });
});

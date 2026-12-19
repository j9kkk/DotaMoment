import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter } from 'react-router-dom';
import { describe, expect, it, vi } from 'vitest';
import { AuthProvider } from '../context/AuthContext';
import { Billing } from '../pages/Billing';

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

describe('Billing page', () => {
  it('displays SKUs, runs sandbox checkout + instant pay, and renders credit ledger', async () => {
    const user = userEvent.setup();
    let balance = 20;
    let orderPaid = false;

    const createdOrder = {
      order_no: 'DM202612190001',
      user_id: 'u_alice',
      sku: 'credits_50',
      title: '体验积分包（50 积分）',
      amount_fen: 990,
      currency: 'CNY',
      channel: 'sandbox',
      provider: 'sandbox',
      status: 'pending',
      pay_url: '/billing?sandbox_order=DM202612190001',
      expires_at: '2026-12-19T13:30:00Z',
      created_at: '2026-12-19T13:00:00Z',
      updated_at: '2026-12-19T13:00:00Z',
    };

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = (init?.method || 'GET').toUpperCase();

      if (url === '/api/auth/me') {
        return jsonResponse({
          auth_enabled: true,
          authenticated: true,
          is_guest: false,
          guest_id: '',
          user: {
            user_id: 'u_alice',
            role: 'user',
            nickname: 'Alice',
            steam32_id: 170896543,
            referral_code: 'ABCD2345',
            status: 'active',
            created_at: '2026-12-19T10:00:00Z',
            updated_at: '2026-12-19T10:00:00Z',
          },
          balance,
          frozen: 0,
          subscription: null,
          guest_quota: { day: '2026-12-19', used: 0, limit: 2, remaining: 2 },
          features: {
            dev_login_enabled: true,
            wechat_web_enabled: false,
            wechat_mp_enabled: false,
            payment_provider: 'sandbox',
          },
        });
      }

      if (url === '/api/billing/plans') {
        return jsonResponse({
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
              name: '创作者月卡（30 天）',
              description: '30 天内 60 次全特效免扣点 + VIP 优先插队',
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
            premium_template_ids: ['douyin-headline-9x16'],
          },
        });
      }

      if (url === '/api/billing/balance') {
        return jsonResponse({
          user_id: 'u_alice',
          balance,
          frozen: 0,
          total_earned: balance,
          total_spent: 0,
          subscription: null,
        });
      }

      if (url.startsWith('/api/billing/orders?')) {
        return jsonResponse({
          items: orderPaid ? [{ ...createdOrder, status: 'paid' }] : [],
          total: orderPaid ? 1 : 0,
        });
      }

      if (url.startsWith('/api/billing/ledger?')) {
        const items = [
          {
            id: 1,
            user_id: 'u_alice',
            kind: 'signup_bonus',
            delta_balance: 20,
            delta_frozen: 0,
            balance_after: 20,
            frozen_after: 0,
            note: '新用户注册赠礼',
            created_at: '2026-12-19T10:00:00Z',
          },
        ];
        if (orderPaid) {
          items.unshift({
            id: 2,
            user_id: 'u_alice',
            kind: 'topup',
            delta_balance: 50,
            delta_frozen: 0,
            balance_after: 70,
            frozen_after: 0,
            note: '充值订单 DM202612190001',
            created_at: '2026-12-19T13:01:00Z',
          });
        }
        return jsonResponse({ items, total: items.length, limit: 30, offset: 0 });
      }

      if (url === '/api/me/referral') {
        return jsonResponse({
          referral_code: 'ABCD2345',
          share_url: 'http://localhost/?ref=ABCD2345',
          referred_by: '',
          reward_inviter: 20,
          reward_invitee: 10,
          stats: { invited_count: 1, rewarded_count: 1, total_earned_credits: 20 },
        });
      }

      if (url === '/api/billing/orders' && method === 'POST') {
        return jsonResponse({
          order: createdOrder,
          pay_url: createdOrder.pay_url,
          prepay_params: null,
        });
      }

      if (url === '/api/billing/sandbox/pay/DM202612190001' && method === 'POST') {
        orderPaid = true;
        balance = 70;
        return jsonResponse({
          ok: true,
          order: { ...createdOrder, status: 'paid' },
        });
      }

      return jsonResponse({});
    });

    render(
      <MemoryRouter initialEntries={['/billing']}>
        <AuthProvider>
          <Billing />
        </AuthProvider>
      </MemoryRouter>,
    );

    // 验证 SKU 与积分流水渲染
    await waitFor(() => {
      expect(screen.getByText('体验积分包（50 积分）')).toBeInTheDocument();
      expect(screen.getByText('创作者月卡（30 天）')).toBeInTheDocument();
      expect(screen.getByText('新用户注册赠礼')).toBeInTheDocument();
    });

    // 点击购买体验积分包 -> 打开 Sandbox 收银台 -> 一键模拟支付
    await user.click(screen.getByRole('button', { name: '立即购买 ¥9.90' }));
    await waitFor(() => {
      expect(screen.getByRole('dialog', { name: '订单收银台' })).toBeInTheDocument();
    });

    await user.click(screen.getByRole('button', { name: '一键模拟支付 ¥9.90' }));
    await waitFor(() => {
      expect(screen.getByText('支付成功！')).toBeInTheDocument();
      expect(screen.getByText('充值订单 DM202612190001')).toBeInTheDocument();
    });
  });
});

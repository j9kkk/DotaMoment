import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter } from 'react-router-dom';
import { describe, expect, it, vi } from 'vitest';
import { AuthProvider } from '../context/AuthContext';
import { Admin } from '../pages/Admin';

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

describe('Admin page', () => {
  it('renders KPIs, lists users, and submits credit adjustment', async () => {
    const user = userEvent.setup();
    let adjustedPayload: Record<string, unknown> | null = null;
    let userBalance = 30;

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
            user_id: 'u_admin',
            role: 'admin',
            nickname: 'Admin',
            steam32_id: 0,
            referral_code: 'ADMIN001',
            status: 'active',
            created_at: '2026-12-19T00:00:00Z',
            updated_at: '2026-12-19T00:00:00Z',
          },
          balance: 999,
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

      if (url === '/api/admin/overview') {
        return jsonResponse({
          users_total: 42,
          active_subs: 5,
          jobs_total: 120,
          jobs_today: 8,
          jobs_by_status: { done: 110, failed: 10 },
          queue_depth: 1,
          inflight_jobs: 2,
          revenue_fen_total: 19950,
          revenue_fen_today: 3990,
          paid_orders_total: 7,
          worker_online: true,
          active_workers: 2,
        });
      }

      if (url.startsWith('/api/admin/jobs')) {
        return jsonResponse({ items: [], total: 0 });
      }

      if (url.startsWith('/api/admin/orders')) {
        return jsonResponse({ items: [], total: 0 });
      }

      if (url.startsWith('/api/admin/users?')) {
        return jsonResponse({
          items: [
            {
              user_id: 'u_player1',
              role: 'user',
              nickname: '刀塔玩家',
              steam32_id: 170896543,
              referral_code: 'PLAY1234',
              status: 'active',
              balance: userBalance,
              frozen: 0,
              created_at: '2026-12-19T08:00:00Z',
            },
          ],
          total: 1,
        });
      }

      if (url === '/api/admin/users/u_player1/credits' && method === 'POST') {
        adjustedPayload = JSON.parse(String(init?.body || '{}')) as Record<string, unknown>;
        userBalance += Number(adjustedPayload.delta || 0);
        return jsonResponse({
          ok: true,
          user_id: 'u_player1',
          balance: userBalance,
          frozen: 0,
          ledger_id: 88,
        });
      }

      return jsonResponse({});
    });

    render(
      <MemoryRouter initialEntries={['/admin']}>
        <AuthProvider>
          <Admin />
        </AuthProvider>
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(screen.getByText('¥199.50')).toBeInTheDocument();
      expect(screen.getByText('在线')).toBeInTheDocument();
    });

    await user.click(screen.getByRole('button', { name: /用户与调账/ }));
    await waitFor(() => {
      expect(screen.getByText('刀塔玩家')).toBeInTheDocument();
    });

    await user.click(screen.getByRole('button', { name: '积分调账' }));
    await user.type(screen.getByLabelText('调账原因'), '补偿渲染失败');
    await user.click(screen.getByRole('button', { name: '确认调账' }));

    await waitFor(() => {
      expect(screen.getByRole('status')).toHaveTextContent('调账成功：用户 u_player1 最新余额 80 积分');
    });
    expect(adjustedPayload).toMatchObject({ delta: 50, reason: '补偿渲染失败' });
  });
});

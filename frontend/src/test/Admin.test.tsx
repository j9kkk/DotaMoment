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

  it('loads 7-step funnel on tab switch, renders breakdown tables, and switches 7d/30d', async () => {
    const user = userEvent.setup();
    const requestedUrls: string[] = [];

    const report7d = {
      days: 7,
      from_day: '2026-12-13',
      to_day: '2026-12-19',
      generated_at: '2026-12-19T14:00:00Z',
      steps: [
        { key: 'page_view', label: '访问曝光', count: 420, distinct_actors: 180, step_conversion_rate: 1.0, total_conversion_rate: 1.0 },
        { key: 'recent_lookup', label: '查询战绩', count: 210, distinct_actors: 110, step_conversion_rate: 0.6111, total_conversion_rate: 0.6111 },
        { key: 'job_submit', label: '提交渲染', count: 135, distinct_actors: 72, step_conversion_rate: 0.6545, total_conversion_rate: 0.4 },
        { key: 'job_done', label: '成片交付', count: 128, distinct_actors: 70, step_conversion_rate: 0.9722, total_conversion_rate: 0.3889 },
        { key: 'share_open', label: '分享打开', count: 96, distinct_actors: 64, step_conversion_rate: 0.9143, total_conversion_rate: 0.3556 },
        { key: 'register', label: '账号注册', count: 32, distinct_actors: 32, step_conversion_rate: 0.5, total_conversion_rate: 0.1778 },
        { key: 'order_paid', label: '订单成交', count: 9, distinct_actors: 7, step_conversion_rate: 0.2188, total_conversion_rate: 0.0389 },
      ],
      templates: [
        { template_id: 'esports-clean-16x9', submits: 45, done: 43, share_opens: 30, paid_orders: 3 },
        { template_id: 'douyin-headline-9x16', submits: 62, done: 60, share_opens: 48, paid_orders: 5 },
      ],
      daily: [
        { day: '2026-12-13', page_views: 55, recent_lookups: 28, job_submits: 18, job_done: 17, share_opens: 12, registers: 4, paid_orders: 1 },
      ],
      sources: [
        { source: 'web', events: 310, distinct_actors: 95, job_submits: 70, share_opens: 14, paid_orders: 4 },
        { source: 'miniprogram', events: 280, distinct_actors: 80, job_submits: 65, share_opens: 18, paid_orders: 5 },
        { source: 'share', events: 110, distinct_actors: 64, job_submits: 0, share_opens: 64, paid_orders: 0 },
      ],
    };

    const report30d = {
      ...report7d,
      days: 30,
      from_day: '2026-11-20',
      to_day: '2026-12-19',
      steps: report7d.steps.map((s) =>
        s.key === 'page_view' ? { ...s, count: 1680, distinct_actors: 620 } : s,
      ),
    };

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input.toString();
      requestedUrls.push(url);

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

      if (url.startsWith('/api/admin/jobs') || url.startsWith('/api/admin/orders') || url.startsWith('/api/admin/users')) {
        return jsonResponse({ items: [], total: 0 });
      }

      if (url === '/api/admin/funnel?days=7') {
        return jsonResponse(report7d);
      }

      if (url === '/api/admin/funnel?days=30') {
        return jsonResponse(report30d);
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
      expect(screen.getByText('全站渲染任务')).toBeInTheDocument();
    });
    // 初始默认 tab 为 jobs，不阻塞请求漏斗接口
    expect(requestedUrls.some((u) => u.startsWith('/api/admin/funnel'))).toBe(false);

    await user.click(screen.getByRole('button', { name: '转化漏斗' }));

    await waitFor(() => {
      expect(screen.getByTestId('admin-funnel-panel')).toBeInTheDocument();
      expect(screen.getByText('2026-12-13 至 2026-12-19')).toBeInTheDocument();
    });

    expect(requestedUrls).toContain('/api/admin/funnel?days=7');
    expect(screen.getByTestId('funnel-step-page_view')).toHaveTextContent('独立人数 180');
    expect(screen.getByTestId('funnel-step-recent_lookup')).toHaveTextContent('步进 61.1%');
    expect(screen.getByTestId('funnel-step-order_paid')).toHaveTextContent('累计 3.9%');
    expect(screen.getByText('Web 网页端')).toBeInTheDocument();
    expect(screen.getByText('微信小程序')).toBeInTheDocument();
    expect(screen.getByText('分享页裂变')).toBeInTheDocument();
    expect(screen.getByText('douyin-headline-9x16')).toBeInTheDocument();
    expect(screen.getByText('96.8%')).toBeInTheDocument();
    expect(screen.getByText('2026-12-13')).toBeInTheDocument();

    // 切换至近 30 天
    await user.click(screen.getByRole('button', { name: '近 30 天' }));
    await waitFor(() => {
      expect(screen.getByText('2026-11-20 至 2026-12-19')).toBeInTheDocument();
      expect(screen.getByTestId('funnel-step-page_view')).toHaveTextContent('独立人数 620');
    });
    expect(requestedUrls).toContain('/api/admin/funnel?days=30');
  });

  it('shows isolated error notice when funnel API fails without disrupting overview KPIs', async () => {
    const user = userEvent.setup();

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input.toString();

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
          users_total: 10,
          active_subs: 2,
          jobs_total: 20,
          jobs_today: 3,
          jobs_by_status: { done: 20 },
          queue_depth: 0,
          inflight_jobs: 0,
          revenue_fen_total: 5000,
          revenue_fen_today: 1000,
          paid_orders_total: 2,
          worker_online: true,
          active_workers: 1,
        });
      }

      if (url.startsWith('/api/admin/funnel')) {
        return jsonResponse({ error: 'analytics store busy' }, 500);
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

    await waitFor(() => {
      expect(screen.getByText('¥50.00')).toBeInTheDocument();
    });

    await user.click(screen.getByRole('button', { name: '转化漏斗' }));

    await waitFor(() => {
      expect(screen.getByRole('alert')).toHaveTextContent('加载转化漏斗失败：analytics store busy');
    });
    // 原有 KPI 仍正常显示
    expect(screen.getByText('¥50.00')).toBeInTheDocument();
  });
});

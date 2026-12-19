import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter } from 'react-router-dom';
import { describe, expect, it, vi } from 'vitest';
import { AuthProvider } from '../context/AuthContext';
import { Jobs } from '../pages/Jobs';

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

describe('Jobs page', () => {
  it('separates pollError from notice, copies share URL with ?t= token, and deletes jobs', async () => {
    const user = userEvent.setup();
    const writeTextMock = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, 'clipboard', {
      value: { writeText: writeTextMock },
      configurable: true,
    });

    let failJobsList = false;
    let deletedJobId = '';

    const sampleJob = {
      job_id: 'job_done_1',
      match_id: 8000001234,
      steam32_id: 170896543,
      template_id: 'esports-clean-16x9',
      priority: 5,
      queue_position: 0,
      status: 'done',
      stage: 'rendered',
      progress: 100,
      video_url: '/api/jobs/job_done_1/video',
      share_token: 'tok_secret_xyz',
      highlights: {
        match_id: 8000001234,
        steam32_id: 170896543,
        player_slot: 0,
        hero_name: 'npc_dota_hero_antimage',
        hero_cn: '敌法师',
        kills: 18,
        deaths: 2,
        assists: 11,
        win: true,
        tick_rate: 30,
        replay_url: '',
        clips: [],
      },
      created_at: '2026-12-19T12:00:00Z',
      updated_at: '2026-12-19T12:05:00Z',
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
          balance: 40,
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
          ],
        });
      }

      if (url.startsWith('/api/jobs?')) {
        if (failJobsList) {
          return jsonResponse({ error: 'temporary backend timeout' }, 503);
        }
        return jsonResponse(deletedJobId ? [] : [sampleJob]);
      }

      if (url === '/api/jobs/job_done_1' && method === 'DELETE') {
        deletedJobId = 'job_done_1';
        return jsonResponse({ ok: true });
      }

      return jsonResponse({});
    });

    render(
      <MemoryRouter initialEntries={['/jobs']}>
        <AuthProvider>
          <Jobs />
        </AuthProvider>
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(screen.getByText('job_done_1')).toBeInTheDocument();
    });

    // 复制分享链接 -> 产生持久 notice 且链接带 ?t=tok_secret_xyz
    await user.click(screen.getByRole('button', { name: '复制分享链接' }));
    await waitFor(() => {
      expect(writeTextMock).toHaveBeenCalledWith(
        expect.stringContaining('/share/job_done_1?t=tok_secret_xyz'),
      );
      expect(screen.getByTestId('notice-bar')).toHaveTextContent('已复制分享链接');
    });

    // 触发一次列表刷新失败 -> pollError 出现，且原有 notice 保持不被覆盖
    failJobsList = true;
    await user.click(screen.getByRole('button', { name: '刷新列表' }));
    await waitFor(() => {
      expect(screen.getByTestId('poll-error')).toHaveTextContent('读取任务列表失败');
    });
    expect(screen.getByTestId('notice-bar')).toHaveTextContent('已复制分享链接');

    // 再次刷新恢复成功 -> pollError 自动清空，notice 依然保留
    failJobsList = false;
    await user.click(screen.getByRole('button', { name: '刷新列表' }));
    await waitFor(() => {
      expect(screen.queryByTestId('poll-error')).not.toBeInTheDocument();
    });
    expect(screen.getByTestId('notice-bar')).toHaveTextContent('已复制分享链接');

    // 点击删除按钮
    await user.click(screen.getByRole('button', { name: '删除' }));
    await waitFor(() => {
      expect(deletedJobId).toBe('job_done_1');
      expect(screen.getByTestId('notice-bar')).toHaveTextContent('已删除任务 job_done_1');
    });
  });
});

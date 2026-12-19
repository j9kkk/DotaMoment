import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { describe, expect, it, vi } from 'vitest';
import { SESSION_KEY_STORAGE_KEY, getSessionKey, trackEvent } from '../api/analytics';
import { AuthProvider } from '../context/AuthContext';
import { Share } from '../pages/Share';
import { Studio } from '../pages/Studio';

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

interface CapturedEvent {
  event_name: string;
  session_key?: string;
  source?: string;
  template_id?: string;
  job_id?: string;
  meta?: Record<string, unknown>;
  user_id?: string;
}

function parseAnalyticsEvents(init?: RequestInit): CapturedEvent[] {
  const parsed = JSON.parse(String(init?.body || '{}')) as { events?: CapturedEvent[] };
  return Array.isArray(parsed.events) ? parsed.events : [];
}

describe('Analytics client & page beacons', () => {
  it('generates and persists dm_session_key in localStorage', () => {
    window.localStorage.clear();
    const first = getSessionKey();
    const second = getSessionKey();

    expect(first).toBeTruthy();
    expect(first.length).toBeLessThanOrEqual(64);
    expect(second).toBe(first);
    expect(window.localStorage.getItem(SESSION_KEY_STORAGE_KEY)).toBe(first);
  });

  it('sends POST /api/analytics/events batch without user_id and swallows network errors', async () => {
    const captured: CapturedEvent[] = [];
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/analytics/events') {
        captured.push(...parseAnalyticsEvents(init));
        return jsonResponse({ ok: true, accepted: 1 }, 202);
      }
      return jsonResponse({});
    });

    trackEvent({
      event_name: 'share_open',
      source: 'share',
      job_id: 'job_abc',
      template_id: 'douyin-headline-9x16',
      meta: { has_ref: true },
    });

    expect(fetchSpy).toHaveBeenCalledWith(
      '/api/analytics/events',
      expect.objectContaining({
        method: 'POST',
        credentials: 'include',
        keepalive: true,
      }),
    );
    expect(captured).toHaveLength(1);
    expect(captured[0]).toMatchObject({
      event_name: 'share_open',
      source: 'share',
      job_id: 'job_abc',
      template_id: 'douyin-headline-9x16',
      meta: { has_ref: true },
    });
    expect(captured[0].session_key).toBeTruthy();
    expect('user_id' in captured[0]).toBe(false);

    // 模拟网络失败，确认不抛出异常也不触发未处理 rejection
    fetchSpy.mockRejectedValueOnce(new Error('network offline'));
    expect(() => {
      trackEvent({ event_name: 'page_view', source: 'web' });
    }).not.toThrow();

    // 等待微任务排空，确认 rejection 已被吞掉
    await Promise.resolve();
  });

  it('tracks page_view and recent_lookup in Studio and displays CONTENT_UNSAFE warning on custom_tag rejection', async () => {
    const user = userEvent.setup();
    const events: CapturedEvent[] = [];

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = (init?.method || 'GET').toUpperCase();

      if (url === '/api/analytics/events' && method === 'POST') {
        events.push(...parseAnalyticsEvents(init));
        return jsonResponse({ ok: true, accepted: 1 }, 202);
      }

      if (url === '/api/auth/me') {
        return jsonResponse({
          auth_enabled: true,
          authenticated: true,
          is_guest: false,
          guest_id: '',
          user: {
            user_id: 'u_demo',
            role: 'user',
            nickname: 'DotaPlayer',
            steam32_id: 170896543,
            referral_code: 'DOTA001',
            status: 'active',
            created_at: '2026-12-19T00:00:00Z',
            updated_at: '2026-12-19T00:00:00Z',
          },
          balance: 100,
          frozen: 0,
          subscription: null,
          guest_quota: { day: '2026-12-19', used: 0, limit: 2, remaining: 2 },
          features: {
            dev_login_enabled: true,
            wechat_web_enabled: false,
            wechat_mp_enabled: false,
            payment_provider: 'sandbox',
            notify_provider: 'sandbox',
            subscribe_template_id: 'sandbox_tpl_job_done',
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
              description: '16:9 横屏电竞简洁风',
              aspect: '16:9',
              width: 1920,
              height: 1080,
              fps: 60,
              is_default: true,
            },
          ],
        });
      }

      if (url === '/api/billing/plans') {
        return jsonResponse({
          plans: [],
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
            premium_template_ids: [],
          },
        });
      }

      if (url === '/api/billing/estimate' && method === 'POST') {
        return jsonResponse({
          allowed: true,
          plan_used: 'credits',
          billing_mode: 'credits',
          priority: 10,
          cost_credits: 13,
          effective_quality: 'social',
          effective_watermark: true,
          has_master_tape: false,
          breakdown: [{ code: 'base_render', label: '基础渲染', credits: 10 }],
          available_credits: 100,
          sub_quota_remaining: 0,
        });
      }

      if (url.startsWith('/api/players/170896543/recent-matches')) {
        return jsonResponse([
          {
            match_id: 8888888888,
            hero_id: 11,
            hero_cn: '影魔',
            win: true,
            kills: 18,
            deaths: 2,
            assists: 9,
            duration: 2100,
            start_time: Math.floor(Date.now() / 1000) - 3600,
            game_mode: 22,
            replay_expired: false,
          },
        ]);
      }

      if (url === '/api/jobs' && method === 'POST') {
        return jsonResponse(
          {
            error: '自定义角标包含违规内容，请修改后重试',
            code: 'CONTENT_UNSAFE',
          },
          400,
        );
      }

      if (url.startsWith('/api/jobs?')) {
        return jsonResponse([]);
      }

      return jsonResponse({});
    });

    render(
      <MemoryRouter initialEntries={['/studio']}>
        <AuthProvider>
          <Studio />
        </AuthProvider>
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(events.some((e) => e.event_name === 'page_view' && e.source === 'web')).toBe(true);
    });

    // 查询近期战绩，触发 recent_lookup
    await user.click(screen.getByRole('button', { name: '查近期战绩' }));
    await waitFor(() => {
      expect(screen.getByText('影魔')).toBeInTheDocument();
    });
    expect(
      events.some(
        (e) =>
          e.event_name === 'recent_lookup' &&
          e.source === 'web' &&
          e.meta?.match_count === 1,
      ),
    ).toBe(true);

    // 填写违规自定义角标并提交，验证 CONTENT_UNSAFE 清晰提示
    const tagInput = screen.getByLabelText(/主播自定义角标/);
    await user.type(tagInput, '违规测试词');
    await user.click(screen.getByRole('button', { name: '一键生成高光' }));

    await waitFor(() => {
      expect(screen.getByTestId('custom-tag-warning')).toHaveTextContent(
        '自定义角标包含违规内容，请修改后重试',
      );
      expect(screen.getByTestId('notice-bar')).toHaveTextContent(
        '自定义角标内容安全审核未通过',
      );
    });

    // 修改角标后行内违规提示清除
    await user.clear(tagInput);
    expect(screen.queryByTestId('custom-tag-warning')).not.toBeInTheDocument();
  });

  it('tracks share_open, save_album, and share_cta_click in Share page', async () => {
    const user = userEvent.setup();
    const events: CapturedEvent[] = [];

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = (init?.method || 'GET').toUpperCase();

      if (url === '/api/analytics/events' && method === 'POST') {
        events.push(...parseAnalyticsEvents(init));
        return jsonResponse({ ok: true, accepted: 1 }, 202);
      }

      if (url === '/api/templates') {
        return jsonResponse({
          default_template_id: 'esports-clean-16x9',
          templates: [
            {
              id: 'douyin-headline-9x16',
              name: '抖音爆款大字报 (9:16)',
              description: '9:16 竖屏',
              aspect: '9:16',
              width: 1080,
              height: 1920,
              fps: 60,
              is_default: false,
            },
          ],
        });
      }

      if (url === '/api/jobs/job_share_88?t=tok_xyz') {
        return jsonResponse({
          job_id: 'job_share_88',
          match_id: 8999999999,
          steam32_id: 170896543,
          template_id: 'douyin-headline-9x16',
          priority: 10,
          queue_position: 0,
          status: 'done',
          stage: 'rendered',
          progress: 100,
          video_url: '/api/jobs/job_share_88/video',
          poster_url: '/api/jobs/job_share_88/poster',
          highlights: {
            match_id: 8999999999,
            steam32_id: 170896543,
            player_slot: 1,
            hero_name: 'npc_dota_hero_nevermore',
            hero_cn: '影魔',
            kills: 21,
            deaths: 3,
            assists: 9,
            win: true,
            tick_rate: 30,
            replay_url: '',
            clips: [],
          },
          created_at: '2026-12-19T12:00:00Z',
          updated_at: '2026-12-19T12:05:00Z',
        });
      }

      return jsonResponse({ error: 'not found' }, 404);
    });

    render(
      <MemoryRouter initialEntries={['/share/job_share_88?t=tok_xyz&ref=FRIEND88']}>
        <Routes>
          <Route path="/share/:id" element={<Share />} />
          <Route path="/studio" element={<div data-testid="studio-landing">Studio</div>} />
        </Routes>
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(screen.getByText('影魔')).toBeInTheDocument();
    });

    expect(
      events.filter(
        (e) =>
          e.event_name === 'share_open' &&
          e.source === 'share' &&
          e.job_id === 'job_share_88' &&
          e.template_id === 'douyin-headline-9x16' &&
          e.meta?.has_ref === true,
      ),
    ).toHaveLength(1);

    // 点击下载保存视频 -> save_album
    const downloadBtn = screen.getByRole('link', { name: '下载保存视频' });
    downloadBtn.addEventListener('click', (e) => e.preventDefault());
    await user.click(downloadBtn);
    expect(
      events.some(
        (e) =>
          e.event_name === 'save_album' &&
          e.source === 'share' &&
          e.job_id === 'job_share_88' &&
          e.template_id === 'douyin-headline-9x16',
      ),
    ).toBe(true);

    // 点击裂变 CTA -> share_cta_click
    await user.click(screen.getByRole('link', { name: '一键做同款高光视频' }));
    expect(
      events.some(
        (e) =>
          e.event_name === 'share_cta_click' &&
          e.source === 'share' &&
          e.job_id === 'job_share_88' &&
          e.template_id === 'douyin-headline-9x16' &&
          e.meta?.has_ref === true,
      ),
    ).toBe(true);
    await waitFor(() => {
      expect(screen.getByTestId('studio-landing')).toBeInTheDocument();
    });
  });
});

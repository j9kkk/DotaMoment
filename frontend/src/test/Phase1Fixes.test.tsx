import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { ErrorBoundary } from '../components/ErrorBoundary';
import { HighlightPreviewModal } from '../components/HighlightPreviewModal';
import { Navbar } from '../components/Navbar';
import { ReRenderModal } from '../components/ReRenderModal';
import { AuthProvider } from '../context/AuthContext';
import { Studio } from '../pages/Studio';
import type { Job, Template } from '../types/api';
import { makeSharePath, makeShareURL } from '../utils/format';

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

const TEMPLATES: Template[] = [
  {
    id: 'cinema-combat-16x9',
    name: '电影级战斗混剪 (16:9)',
    description: '16:9 横屏大片',
    aspect: '16:9',
    width: 1920,
    height: 1080,
    fps: 60,
    is_default: true,
  },
  {
    id: 'combat-rush-9x16',
    name: '极速高能战斗剪辑 (9:16)',
    description: '9:16 竖屏',
    aspect: '9:16',
    width: 1080,
    height: 1920,
    fps: 60,
    is_default: false,
  },
  {
    id: 'phonk-montage-9x16',
    name: 'Phonk 节拍高燃 (9:16)',
    description: '9:16 PRO 模板',
    aspect: '9:16',
    width: 1080,
    height: 1920,
    fps: 60,
    is_default: false,
  },
];

function makeAuthPayload(overrides: Record<string, unknown> = {}) {
  return {
    auth_enabled: true,
    authenticated: true,
    is_guest: false,
    guest_id: '',
    user: {
      user_id: 'u_test',
      role: 'user',
      nickname: '测试玩家',
      steam32_id: 170896543,
      referral_code: 'REF12345',
      status: 'active',
      created_at: '2026-12-20T00:00:00Z',
      updated_at: '2026-12-20T00:00:00Z',
    },
    balance: 5,
    frozen: 0,
    subscription: null,
    guest_quota: { day: '2026-12-20', used: 0, limit: 2, remaining: 2 },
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

afterEach(() => {
  vi.restoreAllMocks();
  window.history.replaceState(null, '', '/');
});

describe('Phase 1 Web P0 fixes', () => {
  it('1. ErrorBoundary catches render crashes and renders recovery actions', async () => {
    const user = userEvent.setup();
    const consoleSpy = vi.spyOn(console, 'error').mockImplementation(() => {});
    const onReload = vi.fn();

    function Boom(): React.ReactElement {
      throw new Error('unexpected render boom');
    }

    render(
      <ErrorBoundary onReload={onReload}>
        <Boom />
      </ErrorBoundary>,
    );

    const fallback = screen.getByTestId('error-boundary-fallback');
    expect(fallback).toHaveTextContent('页面渲染出现异常');
    expect(fallback).toHaveTextContent('unexpected render boom');
    expect(screen.getByRole('link', { name: '返回首页' })).toHaveAttribute('href', '/');

    await user.click(screen.getByRole('button', { name: '刷新页面' }));
    expect(onReload).toHaveBeenCalledTimes(1);
    expect(consoleSpy).toHaveBeenCalled();
  });

  it('2. HighlightPreviewModal shows actionable submitError and Studio keeps modal open on failure', async () => {
    const user = userEvent.setup();
    const onOpenLogin = vi.fn();

    // 2a. Standalone modal: INSUFFICIENT_CREDITS & FEATURE_REQUIRES_LOGIN buttons
    const { rerender, unmount } = render(
      <MemoryRouter>
        <HighlightPreviewModal
          open
          matchId={8001}
          steam32Id={170896543}
          loading={false}
          error=""
          submitError={{ code: 'INSUFFICIENT_CREDITS', message: '积分不足（需 10 积分，当前 5 积分）' }}
          dualExport={false}
          submitting={false}
          onClose={vi.fn()}
          onRefresh={vi.fn()}
          onSubmitSelected={vi.fn().mockResolvedValue(undefined)}
          onOpenLogin={onOpenLogin}
          preview={{
            match_id: 8001,
            steam32_id: 170896543,
            hero_name: 'npc_dota_hero_nevermore',
            hero_cn: '影魔',
            kills: 15,
            deaths: 2,
            assists: 8,
            win: true,
            match_duration_sec: 2000,
            has_master_tape: false,
            cached: true,
            clips: [
              {
                id: 'c1',
                type: 'rampage',
                label: 'RAMPAGE',
                label_cn: '五杀暴走',
                start_tick: 100,
                end_tick: 500,
                start_sec: 100,
                end_sec: 120,
                score: 99,
              },
            ],
          }}
        />
      </MemoryRouter>,
    );

    const errBox = screen.getByTestId('preview-submit-error');
    expect(errBox).toHaveTextContent('积分不足');
    expect(within(errBox).getByRole('link', { name: '去充值 / 开通会员' })).toHaveAttribute(
      'href',
      '/billing?from=studio',
    );

    rerender(
      <MemoryRouter>
        <HighlightPreviewModal
          open
          matchId={8001}
          steam32Id={170896543}
          loading={false}
          error=""
          submitError={{ code: 'FEATURE_REQUIRES_LOGIN', message: '请先登录使用该功能' }}
          dualExport={false}
          submitting={false}
          onClose={vi.fn()}
          onRefresh={vi.fn()}
          onSubmitSelected={vi.fn().mockResolvedValue(undefined)}
          onOpenLogin={onOpenLogin}
          preview={{
            match_id: 8001,
            steam32_id: 170896543,
            hero_name: 'npc_dota_hero_nevermore',
            hero_cn: '影魔',
            kills: 15,
            deaths: 2,
            assists: 8,
            win: true,
            match_duration_sec: 2000,
            has_master_tape: false,
            cached: true,
            clips: [
              {
                id: 'c1',
                type: 'rampage',
                label: 'RAMPAGE',
                label_cn: '五杀暴走',
                start_tick: 100,
                end_tick: 500,
                start_sec: 100,
                end_sec: 120,
                score: 99,
              },
            ],
          }}
        />
      </MemoryRouter>,
    );
    await user.click(within(screen.getByTestId('preview-submit-error')).getByRole('button', { name: '立即登录' }));
    expect(onOpenLogin).toHaveBeenCalledTimes(1);
    unmount();

    // 2b. Studio end-to-end: preview submit fails with INSUFFICIENT_CREDITS -> modal remains open with error; then succeeds -> closes
    let shouldFailSubmit = true;
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = (init?.method || 'GET').toUpperCase();

      if (url === '/api/auth/me') return jsonResponse(makeAuthPayload());
      if (url === '/api/templates') return jsonResponse({ default_template_id: TEMPLATES[0].id, templates: TEMPLATES });
      if (url === '/api/billing/plans') return jsonResponse({ plans: [], pricing: { premium_template_ids: ['phonk-montage-9x16'] } });
      if (url === '/api/billing/estimate') {
        return jsonResponse({
          allowed: true,
          plan_used: 'credits',
          billing_mode: 'credits',
          priority: 5,
          cost_credits: 10,
          effective_quality: 'social',
          effective_watermark: true,
          has_master_tape: false,
          breakdown: [],
          available_credits: 5,
          sub_quota_remaining: 0,
        });
      }
      if (url.startsWith('/api/jobs?')) return jsonResponse([]);
      if (url.startsWith('/api/me/presets')) return jsonResponse({ items: [], max_presets: 10 });
      if (url.startsWith('/api/me/watch/alerts')) {
        return jsonResponse({
          unread_count: 1,
          items: [
            {
              alert_id: 1,
              user_id: 'u_test',
              match_id: 88880001,
              steam32_id: 170896543,
              hero_cn: '影魔',
              kills: 15,
              deaths: 1,
              assists: 7,
              win: true,
              reason: '15 杀超神',
              status: 'unread',
              created_at: '2026-12-20T00:00:00Z',
            },
          ],
        });
      }
      if (url === '/api/matches/88880001/preview' && method === 'POST') {
        return jsonResponse({
          match_id: 88880001,
          steam32_id: 170896543,
          hero_name: 'npc_dota_hero_nevermore',
          hero_cn: '影魔',
          kills: 15,
          deaths: 1,
          assists: 7,
          win: true,
          match_duration_sec: 1900,
          has_master_tape: false,
          cached: true,
          clips: [
            {
              id: 'clip-a',
              type: 'rampage',
              label: 'RAMPAGE',
              label_cn: '五杀暴走',
              start_tick: 100,
              end_tick: 400,
              start_sec: 100,
              end_sec: 120,
              score: 95,
            },
          ],
        });
      }
      if (url === '/api/jobs' && method === 'POST') {
        if (shouldFailSubmit) {
          return jsonResponse(
            {
              error: '积分余额不足',
              code: 'INSUFFICIENT_CREDITS',
              required_credits: 10,
              available_credits: 5,
            },
            402,
          );
        }
        return jsonResponse({ job_id: 'job_ok_1', status: 'analyzing', template_id: TEMPLATES[0].id });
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

    const banner = await screen.findByTestId('watch-alerts-banner');
    await user.click(within(banner).getByRole('button', { name: '预览选片' }));
    const modal = await screen.findByTestId('highlight-preview-modal');

    await user.click(within(modal).getByRole('button', { name: /按所选片段出片/ }));
    await waitFor(() => {
      const submitErr = within(modal).getByTestId('preview-submit-error');
      expect(submitErr).toHaveTextContent('积分余额不足（需 10 积分，当前可用 5 积分）');
      expect(within(submitErr).getByRole('link', { name: '去充值 / 开通会员' })).toBeInTheDocument();
    });
    // Modal MUST stay open on failure
    expect(screen.getByTestId('highlight-preview-modal')).toBeInTheDocument();

    // Retry succeeds -> modal closes
    shouldFailSubmit = false;
    await user.click(within(modal).getByRole('button', { name: /按所选片段出片/ }));
    await waitFor(() => {
      expect(screen.queryByTestId('highlight-preview-modal')).not.toBeInTheDocument();
    });
  });

  it('3. ReRenderModal clears stale estimate on switch, disables confirm on estError, shows inherited params & breakdown, passes clip_source, and catches submit error in-place', async () => {
    const user = userEvent.setup();
    const estimateBodies: Array<Record<string, unknown>> = [];
    const deferred: { reject?: (err: Error) => void } = {};

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = (init?.method || 'GET').toUpperCase();
      if (url === '/api/auth/me') return jsonResponse(makeAuthPayload({ balance: 80 }));
      if (url === '/api/billing/estimate' && method === 'POST') {
        const body = JSON.parse(String(init?.body || '{}')) as Record<string, unknown>;
        estimateBodies.push(body);
        if (body.template_id === 'phonk-montage-9x16') {
          return await new Promise<Response>((_, reject) => {
            deferred.reject = reject;
          });
        }
        return jsonResponse({
          allowed: true,
          plan_used: 'credits',
          billing_mode: 'credits',
          priority: 5,
          cost_credits: 6,
          effective_quality: 'high',
          effective_watermark: false,
          has_master_tape: true,
          breakdown: [
            { code: 'master_reuse', label: '母带复用基础费', credits: 3 },
            { code: 'quality_high', label: '1080p60 原画', credits: 3 },
          ],
          available_credits: 80,
          sub_quota_remaining: 0,
        });
      }
      return jsonResponse({});
    });

    const job: Job = {
      job_id: 'job_src_1',
      match_id: 8000009999,
      steam32_id: 170896543,
      template_id: 'cinema-combat-16x9',
      priority: 5,
      queue_position: 0,
      status: 'done',
      stage: 'rendered',
      progress: 100,
      render_options: {
        quality: 'high',
        bgm: 'epic',
        watermark: false,
        custom_tag: '原任务角标',
        clip_source: 'preview',
        custom_clips: [{ start_sec: 100, end_sec: 120, label: 'RAMPAGE' }],
      },
      created_at: '2026-12-20T00:00:00Z',
      updated_at: '2026-12-20T00:05:00Z',
    };

    const onClose = vi.fn();
    const onConfirm = vi.fn().mockRejectedValueOnce(new Error('服务繁忙，请稍后重试'));

    render(
      <MemoryRouter>
        <AuthProvider>
          <ReRenderModal
            open
            job={job}
            templates={TEMPLATES}
            premiumTemplateIds={['phonk-montage-9x16']}
            onClose={onClose}
            onConfirm={onConfirm}
          />
        </AuthProvider>
      </MemoryRouter>,
    );

    // 校验继承参数摘要、breakdown 与 clip_source 透传
    await waitFor(() => {
      expect(screen.getByTestId('rerender-cost-breakdown')).toHaveTextContent('母带复用基础费: +3 积分');
      expect(screen.getByTestId('rerender-cost-breakdown')).toHaveTextContent('1080p60 原画: +3 积分');
    });
    const inherited = screen.getByTestId('rerender-inherited-params');
    expect(inherited).toHaveTextContent('画质：1080p60 原画');
    expect(inherited).toHaveTextContent('BGM：史诗电竞');
    expect(inherited).toHaveTextContent('水印：无水印');
    expect(inherited).toHaveTextContent('角标：原任务角标');
    expect(inherited).toHaveTextContent('片段：预览选片（1 段）');
    expect(estimateBodies[0].clip_source).toBe('preview');

    // 提交失败时就地展示错误且不关闭弹窗
    await user.click(screen.getByRole('button', { name: '确认换模板重剪' }));
    await waitFor(() => {
      expect(screen.getByTestId('rerender-submit-error')).toHaveTextContent('服务繁忙，请稍后重试');
    });
    expect(onClose).not.toHaveBeenCalled();

    // 切换目标模板时立即清空旧 estimate，并在 estError 时禁用确认按钮
    await user.click(screen.getByRole('button', { name: /Phonk 节拍高燃/ }));
    expect(screen.queryByTestId('rerender-cost-breakdown')).not.toBeInTheDocument();
    expect(screen.getByTestId('rerender-cost-summary')).toHaveTextContent('正在核算');
    expect(screen.getByRole('button', { name: '确认换模板重剪' })).toBeDisabled();

    deferred.reject?.(new Error('计费服务超时'));
    await waitFor(() => {
      expect(screen.getByTestId('rerender-cost-summary')).toHaveTextContent('计费服务超时');
    });
    expect(screen.getByRole('button', { name: '确认换模板重剪' })).toBeDisabled();
  });

  it('3b. Studio re-render strictly inherits job.render_options and never reads right-pane draft', async () => {
    const user = userEvent.setup();
    const createBodies: Array<Record<string, unknown>> = [];

    const existingJob: Job = {
      job_id: 'job_done_strict',
      match_id: 8000007777,
      steam32_id: 170896543,
      template_id: 'cinema-combat-16x9',
      priority: 5,
      queue_position: 0,
      status: 'done',
      stage: 'rendered',
      progress: 100,
      video_url: '/api/jobs/job_done_strict/video',
      // 刻意不设 render_options（或仅设默认值），校验绝不读取 Studio 右栏草稿
      render_options: {
        quality: 'social',
        bgm: '',
        clip_source: 'preview',
        custom_clips: [{ start_sec: 10, end_sec: 25, label: 'KILL' }],
      },
      created_at: '2026-12-20T00:00:00Z',
      updated_at: '2026-12-20T00:05:00Z',
    };

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = (init?.method || 'GET').toUpperCase();
      if (url === '/api/auth/me') return jsonResponse(makeAuthPayload({ balance: 100 }));
      if (url === '/api/templates') return jsonResponse({ default_template_id: TEMPLATES[0].id, templates: TEMPLATES });
      if (url === '/api/billing/plans') return jsonResponse({ plans: [], pricing: { premium_template_ids: [] } });
      if (url === '/api/billing/estimate') {
        return jsonResponse({
          allowed: true,
          plan_used: 'credits',
          billing_mode: 'credits',
          priority: 5,
          cost_credits: 3,
          effective_quality: 'social',
          effective_watermark: true,
          has_master_tape: true,
          breakdown: [],
          available_credits: 100,
          sub_quota_remaining: 0,
        });
      }
      if (url.startsWith('/api/jobs?')) return jsonResponse([existingJob]);
      if (url.startsWith('/api/me/presets')) return jsonResponse({ items: [], max_presets: 10 });
      if (url.startsWith('/api/me/watch/alerts')) return jsonResponse({ unread_count: 0, items: [] });
      if (url === '/api/jobs' && method === 'POST') {
        createBodies.push(JSON.parse(String(init?.body || '{}')));
        return jsonResponse({ job_id: 'job_rerendered', status: 'analyzing', template_id: 'combat-rush-9x16' });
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

    await screen.findByTestId('open-rerender-btn');

    // 把 Studio 右栏草稿改成高画质 + 去水印 + 自定义角标 + BGM
    await user.selectOptions(screen.getByLabelText('画质档位'), 'high');
    await user.type(screen.getByLabelText(/主播自定义角标/), '草稿污染角标');
    await user.click(screen.getByLabelText(/去除品牌水印/));

    // 打开重剪弹窗并确认
    await user.click(screen.getByTestId('open-rerender-btn'));
    const modal = await screen.findByTestId('rerender-confirm-modal');
    await waitFor(() => {
      expect(within(modal).getByRole('button', { name: '确认换模板重剪' })).not.toBeDisabled();
    });
    await user.click(within(modal).getByRole('button', { name: '确认换模板重剪' }));

    await waitFor(() => {
      expect(createBodies).toHaveLength(1);
    });
    expect(createBodies[0]).toMatchObject({
      match_id: 8000007777,
      template_id: 'combat-rush-9x16',
      quality: 'social',
      bgm: '',
      clip_source: 'preview',
    });
    expect(createBodies[0].custom_tag).toBeUndefined();
    expect(createBodies[0].watermark).toBeUndefined();
  });

  it('4. makeShareURL and makeSharePath compose optional token and refCode cleanly', () => {
    expect(makeSharePath('j1')).toBe('/share/j1');
    expect(makeSharePath('j1', 'tok')).toBe('/share/j1?t=tok');
    expect(makeSharePath('j1', undefined, 'REF99')).toBe('/share/j1?ref=REF99');
    expect(makeSharePath('j1', 'tok', 'REF99')).toBe('/share/j1?t=tok&ref=REF99');
    expect(makeShareURL('j1', 'tok', 'REF99')).toBe(`${window.location.origin}/share/j1?t=tok&ref=REF99`);
  });

  it('5. Navbar respects admin_dev_open & open-mode settings nav; AuthContext parses OAuth callback params and renders USER_BANNED banner', async () => {
    const user = userEvent.setup();

    // 5a. Open mode with admin_dev_open=false: hide Admin nav, show Settings nav
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input.toString();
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
              admin_dev_open: false,
              watcher_enabled: true,
            },
          }),
        );
      }
      return jsonResponse({});
    });

    const viewOpenClosed = render(
      <MemoryRouter initialEntries={['/']}>
        <AuthProvider>
          <Navbar />
        </AuthProvider>
      </MemoryRouter>,
    );
    await waitFor(() => {
      expect(screen.getAllByRole('link', { name: '设置' }).length).toBeGreaterThan(0);
    });
    expect(screen.queryByRole('link', { name: '管理后台' })).not.toBeInTheDocument();
    viewOpenClosed.unmount();

    // 5b. Open mode with admin_dev_open=true: show both Admin nav and Settings nav
    vi.restoreAllMocks();
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input.toString();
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
              admin_dev_open: true,
              watcher_enabled: true,
            },
          }),
        );
      }
      return jsonResponse({});
    });

    const viewOpenAdmin = render(
      <MemoryRouter initialEntries={['/']}>
        <AuthProvider>
          <Navbar />
        </AuthProvider>
      </MemoryRouter>,
    );
    await waitFor(() => {
      expect(screen.getAllByRole('link', { name: '管理后台' }).length).toBeGreaterThan(0);
      expect(screen.getAllByRole('link', { name: '设置' }).length).toBeGreaterThan(0);
    });
    viewOpenAdmin.unmount();

    // 5c. OAuth callback params cleaned via replaceState + USER_BANNED banner shown
    vi.restoreAllMocks();
    window.history.replaceState(
      null,
      '',
      '/studio?auth_error=WECHAT_ALREADY_BOUND&auth_msg=%E8%AF%A5%E5%BE%AE%E4%BF%A1%E5%B7%B2%E7%BB%91%E5%AE%9A%E5%85%B6%E4%BB%96%E8%B4%A6%E5%8F%B7&ref=KEEP88',
    );
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/auth/me') {
        return jsonResponse(
          makeAuthPayload({
            auth_enabled: true,
            authenticated: false,
            is_guest: true,
            user: null,
            auth_error: 'USER_BANNED',
          }),
        );
      }
      return jsonResponse({});
    });

    render(
      <MemoryRouter initialEntries={['/studio']}>
        <AuthProvider>
          <div>child</div>
        </AuthProvider>
      </MemoryRouter>,
    );

    const noticeBanner = await screen.findByTestId('auth-notice-banner');
    expect(noticeBanner).toHaveTextContent('该微信已绑定其他账号');
    // URL params cleaned while ref preserved
    expect(window.location.search).toBe('?ref=KEEP88');

    const bannedBanner = await screen.findByTestId('auth-banned-banner');
    expect(bannedBanner).toHaveTextContent('封禁');

    // Closing OAuth notice works
    await user.click(within(noticeBanner).getByRole('button', { name: '关闭授权提示' }));
    expect(screen.queryByTestId('auth-notice-banner')).not.toBeInTheDocument();
  });
});

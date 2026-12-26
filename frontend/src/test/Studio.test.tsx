import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter } from 'react-router-dom';
import { describe, expect, it, vi } from 'vitest';
import { AuthProvider } from '../context/AuthContext';
import { Studio } from '../pages/Studio';
import { formatMatchMode } from '../utils/format';

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

describe('Studio page', () => {
  it('syncs form options with /api/billing/estimate, shows guest lock hint, and preserves #force + reused notice', async () => {
    const user = userEvent.setup();
    const estimateCalls: Array<Record<string, unknown>> = [];
    const createJobCalls: Array<Record<string, unknown>> = [];

    const fetchMock = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = (init?.method || 'GET').toUpperCase();

      if (url === '/api/auth/me') {
        return jsonResponse({
          auth_enabled: true,
          authenticated: false,
          is_guest: true,
          guest_id: 'guest123',
          user: null,
          balance: 0,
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
              description: '16:9 横屏电竞简洁风',
              aspect: '16:9',
              width: 1920,
              height: 1080,
              fps: 60,
              is_default: true,
            },
            {
              id: 'douyin-headline-9x16',
              name: '抖音爆款大字报 (9:16)',
              description: '9:16 竖屏爆款模板',
              aspect: '9:16',
              width: 1080,
              height: 1920,
              fps: 60,
              is_default: false,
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
            premium_template_ids: ['douyin-headline-9x16'],
          },
        });
      }

      if (url === '/api/billing/estimate' && method === 'POST') {
        const body = JSON.parse(String(init?.body || '{}')) as Record<string, unknown>;
        estimateCalls.push(body);
        if (body.quality === 'high') {
          return jsonResponse({
            allowed: false,
            denial_code: 'FEATURE_REQUIRES_LOGIN',
            denial_message: '1080p60 原画需登录后使用',
            plan_used: 'guest',
            billing_mode: 'guest_quota',
            priority: 0,
            cost_credits: 0,
            effective_quality: 'social',
            effective_watermark: true,
            has_master_tape: false,
            breakdown: [],
            available_credits: 0,
            sub_quota_remaining: 0,
          });
        }
        return jsonResponse({
          allowed: true,
          plan_used: 'guest',
          billing_mode: 'guest_quota',
          priority: 0,
          cost_credits: 0,
          effective_quality: 'social',
          effective_watermark: true,
          has_master_tape: false,
          breakdown: [{ code: 'base_render', label: '访客体验', credits: 0 }],
          available_credits: 0,
          sub_quota_remaining: 0,
        });
      }

      if (url.startsWith('/api/jobs?')) {
        return jsonResponse([]);
      }

      if (url === '/api/jobs' && method === 'POST') {
        const body = JSON.parse(String(init?.body || '{}')) as Record<string, unknown>;
        createJobCalls.push(body);
        return jsonResponse({
          job_id: 'job_reuse_001',
          status: 'done',
          template_id: 'esports-clean-16x9',
          reused: true,
        });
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

    // 初始计费预估条加载
    await waitFor(() => {
      expect(screen.getByTestId('cost-preview-bar')).toHaveTextContent('访客免费体验');
    });

    // 切换画质为 1080p60 原画，触发 estimate 并显示访客锁定提示
    await user.selectOptions(screen.getByLabelText('画质档位'), 'high');
    await waitFor(() => {
      expect(screen.getByTestId('cost-preview-bar')).toHaveTextContent('1080p60 原画需登录后使用');
      expect(screen.getByRole('button', { name: '立即登录解锁' })).toBeInTheDocument();
    });
    expect(estimateCalls.some((c) => c.quality === 'high')).toBe(true);

    // 切换至「指定比赛 ID」标签页，校验 id="force" 复选框存在，并提交手动任务验证 reused 提示
    expect(screen.getByRole('tab', { name: '按玩家查战绩' })).toHaveAttribute('aria-selected', 'true');
    await user.click(screen.getByRole('tab', { name: '指定比赛 ID' }));

    const forceCheckbox = document.getElementById('force') as HTMLInputElement;
    expect(forceCheckbox).not.toBeNull();
    expect(forceCheckbox.type).toBe('checkbox');

    await user.type(screen.getByLabelText('比赛 ID（match_id）'), '8123456789');
    await user.type(screen.getByLabelText('玩家好友代码（steam32_id）'), '170896543');
    await user.click(forceCheckbox);
    await user.click(screen.getByRole('button', { name: '提交手动任务' }));

    await waitFor(() => {
      expect(screen.getByTestId('notice-bar')).toHaveTextContent('已复用相同任务 job_reuse_001');
    });
    expect(createJobCalls).toHaveLength(1);
    expect(createJobCalls[0].force).toBe(true);
    expect(fetchMock).toHaveBeenCalled();
  });

  it('allows clicking 预览高光 even when replay_expired is true', async () => {
    const user = userEvent.setup();
    let previewCalled = false;

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = (init?.method || 'GET').toUpperCase();

      if (url === '/api/auth/me') {
        return jsonResponse({
          auth_enabled: false,
          authenticated: false,
          is_guest: false,
          guest_id: '',
          user: null,
          balance: 0,
          frozen: 0,
          subscription: null,
          guest_quota: { day: '2026-12-24', used: 0, limit: 2, remaining: 2 },
          features: {
            dev_login_enabled: false,
            wechat_web_enabled: false,
            wechat_mp_enabled: false,
            payment_provider: 'sandbox',
          },
        });
      }
      if (url === '/api/templates') {
        return jsonResponse({ default_template_id: 'cinema-combat-16x9', templates: [] });
      }
      if (url === '/api/billing/plans') {
        return jsonResponse({ plans: [], pricing: { premium_template_ids: [] } });
      }
      if (url.startsWith('/api/jobs?')) return jsonResponse([]);
      if (url === '/api/players/172287252/recent-matches') {
        return jsonResponse([
          {
            match_id: 9111984664,
            hero_id: 74,
            hero_cn: '祈求者',
            win: true,
            kills: 9,
            deaths: 2,
            assists: 17,
            duration: 2067,
            start_time: Math.floor(Date.now() / 1000) - 23 * 86400,
            game_mode: 23,
            lobby_type: 0,
            replay_expired: true,
          },
        ]);
      }
      if (url === '/api/matches/9111984664/preview' && method === 'POST') {
        previewCalled = true;
        return jsonResponse({
          match_id: 9111984664,
          steam32_id: 172287252,
          hero_name: 'npc_dota_hero_invoker',
          hero_cn: '祈求者',
          kills: 9,
          deaths: 2,
          assists: 17,
          win: true,
          match_duration_sec: 2067,
          has_master_tape: true,
          cached: true,
          clips: [],
        });
      }
      return jsonResponse({});
    });

    render(
      <MemoryRouter initialEntries={['/studio?steam32=172287252']}>
        <AuthProvider>
          <Studio />
        </AuthProvider>
      </MemoryRouter>,
    );

    await user.click(await screen.findByRole('button', { name: '查近期战绩' }));
    const previewBtn = await screen.findByRole('button', { name: '预览高光' });
    expect(previewBtn).not.toBeDisabled();

    await user.click(previewBtn);
    await waitFor(() => {
      expect(previewCalled).toBe(true);
      expect(screen.getByTestId('highlight-preview-modal')).toBeInTheDocument();
    });
  });

  it('formats match mode accurately by combining game_mode and lobby_type', () => {
    expect(formatMatchMode(22, 7)).toBe('天梯全选');
    expect(formatMatchMode(22, 0)).toBe('普通全选');
    expect(formatMatchMode(3, 7)).toBe('天梯随机征召');
    expect(formatMatchMode(2, 7)).toBe('天梯队长模式');
    expect(formatMatchMode(23, 0)).toBe('快速模式');
    expect(formatMatchMode(2, 9)).toBe('勇士联赛 · 队长模式');
    expect(formatMatchMode(2, 2)).toBe('锦标赛 · 队长模式');
    expect(formatMatchMode(22)).toBe('天梯/全选');
  });

  it('mobile quick-config "换 BGM" opens shared BgmPickerModal, updates Studio bgm state and prevents default preset override', async () => {
    const user = userEvent.setup();
    const presetsDeferred: { resolve?: (res: Response) => void } = {};
    const estimateBgms: string[] = [];

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/auth/me') {
        return jsonResponse({
          auth_enabled: true,
          authenticated: true,
          is_guest: false,
          guest_id: '',
          user: { id: 'u1', email: 'u1@example.com', role: 'user' },
          balance: 100,
          frozen: 0,
          subscription: null,
          guest_quota: { day: '2026-12-26', used: 0, limit: 2, remaining: 2 },
          features: {
            dev_login_enabled: false,
            wechat_web_enabled: false,
            wechat_mp_enabled: false,
            payment_provider: 'sandbox',
          },
        });
      }
      if (url === '/api/templates') {
        return jsonResponse({
          default_template_id: 'cinema-combat-16x9',
          templates: [
            {
              id: 'cinema-combat-16x9',
              name: '电影级战斗混剪 (16:9)',
              description: '高燃混剪',
              aspect: '16:9',
              width: 1920,
              height: 1080,
              fps: 60,
              is_default: true,
              default_bgm: 'epic',
            },
          ],
        });
      }
      if (url === '/api/billing/plans') {
        return jsonResponse({ plans: [], pricing: { premium_template_ids: [] } });
      }
      if (url === '/api/me/presets') {
        return new Promise<Response>((resolve) => {
          presetsDeferred.resolve = resolve;
        });
      }
      if (url === '/api/me/watch/alerts') {
        return jsonResponse({ items: [] });
      }
      if (url === '/api/billing/estimate') {
        const body = JSON.parse(String(init?.body || '{}')) as { bgm?: string };
        estimateBgms.push(String(body.bgm ?? ''));
        return jsonResponse({
          allowed: true,
          billing_mode: 'free',
          cost_credits: 0,
          available_credits: 0,
          plan_used: 'free',
        });
      }
      if (url.startsWith('/api/jobs?')) return jsonResponse([]);
      return jsonResponse({});
    });

    render(
      <MemoryRouter initialEntries={['/studio']}>
        <AuthProvider>
          <Studio />
        </AuthProvider>
      </MemoryRouter>,
    );

    const mobileSummary = await screen.findByTestId('mobile-render-summary');
    expect(mobileSummary).toHaveTextContent('BGM: 跟随模板');

    // Expand mobile quick-config bar and click "换 BGM"
    await user.click(screen.getByRole('button', { name: '快捷设置' }));
    await user.click(screen.getByTestId('mobile-open-bgm-picker'));

    // Shared modal opens
    const modal = await screen.findByTestId('bgm-picker-modal');
    expect(modal).toBeInTheDocument();

    // Select "电音高燃" (edm from test setup catalog)
    await user.click(screen.getByRole('button', { name: '选用 电音高燃' }));

    expect(screen.queryByTestId('bgm-picker-modal')).not.toBeInTheDocument();
    expect(mobileSummary).toHaveTextContent('BGM: 电音高燃');
    expect(screen.getByTestId('bgm-summary-card')).toHaveTextContent('电音高燃');

    // Now resolve late default preset with a different BGM -> must NOT override user-modified bgm
    presetsDeferred.resolve?.(
      jsonResponse({
        items: [
          {
            preset_id: 'p_default',
            name: '默认预设',
            is_default: true,
            template_ids: ['cinema-combat-16x9'],
            quality: 'social',
            bgm: 'hype',
            watermark: true,
            show_callout: true,
            custom_tag: '',
          },
        ],
        max_presets: 5,
      }),
    );

    await waitFor(() => {
      expect(screen.getByTestId('preset-p_default')).toBeInTheDocument();
      expect(estimateBgms).toContain('edm');
    });
    expect(mobileSummary).toHaveTextContent('BGM: 电音高燃');
    expect(screen.getByTestId('bgm-summary-card')).toHaveTextContent('电音高燃');
  });
});

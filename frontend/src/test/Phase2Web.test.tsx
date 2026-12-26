import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter, Route, Routes, useLocation } from 'react-router-dom';
import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  ApiError,
  SESSION_SOURCE_KEY,
  apiRequest,
  clearTrafficSource,
  setOnUnauthorizedHandler,
} from '../api/client';
import { AuthModal } from '../components/AuthModal';
import { BgmPicker } from '../components/BgmPicker';
import { CheckoutModal } from '../components/CheckoutModal';
import { CostPreviewBar } from '../components/CostPreviewBar';
import { HeroPortrait } from '../components/HeroPortrait';
import {
  HighlightPreviewModal,
  computeTimelineSwimlanes,
} from '../components/HighlightPreviewModal';
import { JobCard } from '../components/JobCard';
import { Navbar } from '../components/Navbar';
import { PublishKitModal } from '../components/PublishKitModal';
import { ReRenderModal } from '../components/ReRenderModal';
import { TemplatePicker } from '../components/TemplatePicker';
import { AuthProvider, useAuth } from '../context/AuthContext';
import { Jobs } from '../pages/Jobs';
import { Settings } from '../pages/Settings';
import { Studio } from '../pages/Studio';
import type { Job, Order, Template } from '../types/api';
import {
  STAGE_TEXT,
  STORAGE_STEAM_KEY,
  fmtTimeInput,
  parseTimeSec,
} from '../utils/format';
import { resolveHeroSlug } from '../utils/heroes';

function jsonResponse(body: unknown, status = 200, headers: Record<string, string> = {}): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json', ...headers },
  });
}

const TEMPLATES: Template[] = [
  {
    id: 'esports-clean-16x9',
    name: '电竞简洁风 (16:9)',
    description: '16:9 横屏模板',
    aspect: '16:9',
    width: 1920,
    height: 1080,
    fps: 60,
    is_default: true,
    default_bgm: 'epic',
    is_premium: false,
    extra_credits: 0,
    has_sample: true,
    sample_url: '/api/templates/esports-clean-16x9/sample',
    poster_url: '/api/templates/esports-clean-16x9/poster',
  },
  {
    id: 'cinema-combat-16x9',
    name: '电影级战斗混剪 (16:9)',
    description: '16:9 电影混剪',
    aspect: '16:9',
    width: 1920,
    height: 1080,
    fps: 60,
    is_default: false,
    default_bgm: 'epic',
    is_premium: false,
    extra_credits: 0,
    has_sample: true,
    sample_url: '/api/templates/cinema-combat-16x9/sample',
  },
  {
    id: 'phonk-montage-9x16',
    name: 'Phonk 暗黑踩点 (9:16)',
    description: '9:16 高阶模板',
    aspect: '9:16',
    width: 1080,
    height: 1920,
    fps: 60,
    is_default: false,
    default_bgm: 'edm',
    is_premium: true,
    extra_credits: 5,
    has_sample: true,
    sample_url: '/api/templates/phonk-montage-9x16/sample',
  },
];

function makeAuthPayload(overrides: Record<string, unknown> = {}) {
  return {
    auth_enabled: true,
    authenticated: true,
    is_guest: false,
    guest_id: '',
    user: {
      user_id: 'u_p2',
      email: 'p2@example.com',
      email_verified: true,
      phone: '',
      has_password: true,
      wechat_bound: true,
      role: 'user',
      nickname: '老玩家',
      steam32_id: 170896543,
      referral_code: 'P2REF001',
      status: 'active',
      created_at: '2026-12-20T00:00:00Z',
      updated_at: '2026-12-20T00:00:00Z',
    },
    balance: 50,
    frozen: 0,
    unlimited_credits: false,
    subscription: null,
    guest_quota: { day: '2026-12-24', used: 0, limit: 2, remaining: 2 },
    features: {
      email_auth_enabled: true,
      dev_login_enabled: false,
      wechat_web_enabled: true,
      wechat_mp_enabled: false,
      payment_provider: 'sandbox',
      admin_dev_open: false,
      watcher_enabled: true,
      storage_backend: 'local',
      outputs_ttl_days: 7,
      clips_ttl_days: 3,
    },
    ...overrides,
  };
}

function ModalOpener({ tab }: { tab: 'steam' | 'security' }) {
  const { openAuthModal } = useAuth();
  return (
    <button type="button" onClick={() => openAuthModal(tab)}>
      打开弹窗
    </button>
  );
}

function LocationEcho() {
  const loc = useLocation();
  return <div data-testid="loc-echo">{`${loc.pathname}${loc.search}`}</div>;
}

afterEach(() => {
  vi.restoreAllMocks();
  setOnUnauthorizedHandler(null);
  clearTrafficSource();
  window.localStorage.clear();
  window.sessionStorage.clear();
});

describe('Phase 2 Web Frontend Upgrades', () => {
  it('1a. client.ts parses retryAfterSec, triggers 401 handler (excluding /api/auth/me), and injects X-DM-Source on job submit', async () => {
    const onUnauthorized = vi.fn();
    setOnUnauthorizedHandler(onUnauthorized);

    const capturedHeaders: Array<{ url: string; source: string | null }> = [];
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const headers = new Headers(init?.headers);
      capturedHeaders.push({ url, source: headers.get('X-DM-Source') });

      if (url === '/api/rate-limit-test') {
        return jsonResponse({ error: '操作频繁', code: 'RATE_LIMITED', retry_after_sec: 45 }, 429);
      }
      if (url === '/api/protected') {
        return jsonResponse({ error: 'unauthorized', code: 'UNAUTHORIZED' }, 401);
      }
      if (url === '/api/auth/me') {
        return jsonResponse({ error: 'unauthorized' }, 401);
      }
      if (url === '/api/jobs' || url === '/api/jobs/batch') {
        return jsonResponse({ ok: true });
      }
      return jsonResponse({});
    });

    // retryAfterSec
    let caught: unknown;
    try {
      await apiRequest('/api/rate-limit-test');
    } catch (e) {
      caught = e;
    }
    expect(caught).toBeInstanceOf(ApiError);
    expect((caught as ApiError).retryAfterSec).toBe(45);

    // 401 triggers handler on normal API
    await expect(apiRequest('/api/protected')).rejects.toThrow('unauthorized');
    expect(onUnauthorized).toHaveBeenCalledTimes(1);

    // 401 on /api/auth/me MUST NOT recurse
    await expect(apiRequest('/api/auth/me')).rejects.toThrow('unauthorized');
    expect(onUnauthorized).toHaveBeenCalledTimes(1);

    // X-DM-Source attached on POST /api/jobs & /api/jobs/batch
    window.sessionStorage.setItem(SESSION_SOURCE_KEY, 'share');
    await apiRequest('/api/jobs', { method: 'POST', body: JSON.stringify({ match_id: 1 }) });
    await apiRequest('/api/jobs/batch', { method: 'POST', body: JSON.stringify({ match_id: 1 }) });
    expect(capturedHeaders.find((x) => x.url === '/api/jobs')?.source).toBe('share');
    expect(capturedHeaders.find((x) => x.url === '/api/jobs/batch')?.source).toBe('share');
  });

  it('1b. AuthContext three-state machine never fakes open mode on loading/error, shows retryable error banner, and prevents guest 401 spam in Studio', async () => {
    const user = userEvent.setup();
    let authFail = true;
    const calledUrls: string[] = [];

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input.toString();
      calledUrls.push(url);

      if (url === '/api/auth/me') {
        if (authFail) {
          throw new Error('backend unreachable');
        }
        return jsonResponse(
          makeAuthPayload({
            auth_enabled: true,
            authenticated: false,
            is_guest: true,
            guest_id: 'g_guest',
            user: null,
          }),
        );
      }
      if (url === '/api/templates') return jsonResponse({ default_template_id: TEMPLATES[0].id, templates: TEMPLATES });
      if (url === '/api/billing/plans') return jsonResponse({ plans: [], pricing: { premium_template_ids: [] } });
      if (url === '/api/billing/estimate') {
        return jsonResponse({
          allowed: true,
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
      if (url.startsWith('/api/jobs?')) return jsonResponse([]);
      return jsonResponse({});
    });

    render(
      <MemoryRouter initialEntries={['/studio?src=share']}>
        <AuthProvider>
          <Navbar />
          <Studio />
        </AuthProvider>
      </MemoryRouter>,
    );

    // Error state: global retryable banner shown, NEVER shows 本地开放模式 / 开源免费模式
    const errBanner = await screen.findByTestId('auth-error-banner');
    expect(errBanner).toHaveTextContent('backend unreachable');
    expect(screen.queryByText('本地开放模式')).not.toBeInTheDocument();
    expect(screen.queryByText('开源免费模式')).not.toBeInTheDocument();
    expect(screen.getByTestId('cost-preview-bar')).toHaveTextContent('账号服务连接异常');
    expect(window.sessionStorage.getItem(SESSION_SOURCE_KEY)).toBe('share');

    // Click retry -> recovers to ready guest state
    authFail = false;
    await user.click(within(errBanner).getByRole('button', { name: '重试连接' }));
    await waitFor(() => {
      expect(screen.queryByTestId('auth-error-banner')).not.toBeInTheDocument();
      expect(screen.getByText(/访客免费体验/)).toBeInTheDocument();
    });

    // Guest MUST NEVER trigger /api/me/presets or /api/me/watch/alerts
    expect(calledUrls.some((u) => u.startsWith('/api/me/presets'))).toBe(false);
    expect(calledUrls.some((u) => u.startsWith('/api/me/watch/alerts'))).toBe(false);

    // Standalone CostPreviewBar loading state also never fakes open mode
    render(
      <MemoryRouter>
        <CostPreviewBar
          authEnabled={false}
          authStatus="loading"
          decision={null}
          loading={false}
          onOpenLogin={vi.fn()}
        />
      </MemoryRouter>,
    );
    expect(screen.queryByText('开源免费模式')).not.toBeInTheDocument();
  });

  it('2a. Settings shows 管理员全特权 for admins, separates binding vs security entries, and supports inline Steam32 & nickname editing', async () => {
    const user = userEvent.setup();
    let currentSteam = 170896543;
    let currentNick = '超级站长';

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = (init?.method || 'GET').toUpperCase();

      if (url === '/api/auth/me') {
        return jsonResponse(
          makeAuthPayload({
            unlimited_credits: true,
            user: {
              ...makeAuthPayload().user,
              role: 'admin',
              nickname: currentNick,
              steam32_id: currentSteam,
            },
          }),
        );
      }
      if (url === '/api/me/steam32' && method === 'PATCH') {
        const body = JSON.parse(String(init?.body || '{}')) as { steam32_id: number };
        currentSteam = body.steam32_id;
        return jsonResponse({ ok: true, steam32_id: currentSteam });
      }
      if (url === '/api/me/profile' && method === 'PATCH') {
        const body = JSON.parse(String(init?.body || '{}')) as { nickname: string };
        currentNick = body.nickname;
        return jsonResponse({ ok: true, user: { ...makeAuthPayload().user, role: 'admin', nickname: currentNick } });
      }
      if (url === '/api/me/watch') return jsonResponse({ watch: null, eligible: true, watcher_enabled: true });
      if (url.startsWith('/api/me/watch/alerts')) return jsonResponse({ unread_count: 0, items: [] });
      return jsonResponse({});
    });

    render(
      <MemoryRouter initialEntries={['/settings']}>
        <AuthProvider>
          <Settings />
        </AuthProvider>
      </MemoryRouter>,
    );

    expect(await screen.findByTestId('settings-membership-status')).toHaveTextContent('管理员全特权');
    expect(screen.getByRole('button', { name: '管理绑定（Steam32/手机/微信）' })).toBeInTheDocument();
    expect(screen.getAllByRole('button', { name: '修改主邮箱与安全' }).length).toBeGreaterThanOrEqual(1);

    // Wait for initial server values to hydrate before editing
    const steamInput = screen.getByLabelText('Dota 2 好友代码 (Steam32)');
    const nickInput = screen.getByLabelText('昵称');
    await waitFor(() => {
      expect(steamInput).toHaveValue('170896543');
      expect(nickInput).toHaveValue('超级站长');
    });

    // Type dirty nickname draft first, then save Steam32 -> refreshAuth MUST NOT overwrite dirty nickname draft
    await user.clear(nickInput);
    await user.type(nickInput, '新站长昵称');

    await user.clear(steamInput);
    await user.type(steamInput, '987654321');
    await user.click(screen.getByRole('button', { name: '保存 Steam32' }));
    await waitFor(() => {
      expect(screen.getByTestId('settings-notice')).toHaveTextContent('已绑定 Steam32 #987654321');
    });
    expect(nickInput).toHaveValue('新站长昵称');

    // Save the preserved dirty nickname draft
    await user.click(screen.getByRole('button', { name: '保存昵称' }));
    await waitFor(() => {
      expect(screen.getByTestId('settings-notice')).toHaveTextContent('昵称已更新为「新站长昵称」');
    });
  });

  it('2b. AuthModal supports Esc close, confirm password validation, WeChat unbind confirmation, Steam32 unbind localStorage cleanup, and preserves dirty drafts on refresh', async () => {
    const user = userEvent.setup();
    let userState = { ...makeAuthPayload().user, steam32_id: 170896543, phone: '', wechat_bound: true };
    let unbindWechatCalls = 0;
    window.localStorage.setItem(STORAGE_STEAM_KEY, '170896543');

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = (init?.method || 'GET').toUpperCase();

      if (url === '/api/auth/me') {
        return jsonResponse(makeAuthPayload({ user: userState }));
      }
      if (url === '/api/me/steam32' && method === 'PATCH') {
        const body = JSON.parse(String(init?.body || '{}')) as { steam32_id: number };
        userState = { ...userState, steam32_id: body.steam32_id };
        return jsonResponse({ ok: true, steam32_id: body.steam32_id });
      }
      if (url === '/api/me/wechat' && method === 'DELETE') {
        unbindWechatCalls += 1;
        userState = { ...userState, wechat_bound: false };
        return jsonResponse({ ok: true, user: userState });
      }
      return jsonResponse({});
    });

    render(
      <AuthProvider>
        <ModalOpener tab="steam" />
        <AuthModal />
      </AuthProvider>,
    );

    await user.click(await screen.findByRole('button', { name: '打开弹窗' }));
    expect(await screen.findByRole('dialog')).toBeInTheDocument();

    // Type dirty phone input, then unbind Steam32 -> phone draft MUST NOT be wiped by auth.user refresh, and STORAGE_STEAM_KEY removed!
    const phoneInput = screen.getByLabelText('手机号（可选绑定）') as HTMLInputElement;
    await user.type(phoneInput, '13912345678');

    const steamInput = screen.getByLabelText(/Dota 2 好友代码/) as HTMLInputElement;
    await user.clear(steamInput);
    await user.click(screen.getByRole('button', { name: '保存 Steam32' }));

    await waitFor(() => {
      expect(screen.getByText('已解绑 Steam32')).toBeInTheDocument();
    });
    expect(window.localStorage.getItem(STORAGE_STEAM_KEY)).toBeNull();
    expect(phoneInput.value).toBe('13912345678');

    // WeChat unbind requires secondary confirmation
    await user.click(screen.getByRole('button', { name: '解绑微信' }));
    expect(unbindWechatCalls).toBe(0);
    expect(screen.getByTestId('confirm-unbind-wechat-box')).toBeInTheDocument();
    await user.click(screen.getByTestId('confirm-unbind-wechat-btn'));
    await waitFor(() => {
      expect(unbindWechatCalls).toBe(1);
      expect(screen.getByText('已解绑微信账号')).toBeInTheDocument();
    });

    // Security tab: password change validates confirm password mismatch
    await user.click(screen.getByRole('tab', { name: '资料与安全' }));
    await user.type(screen.getByLabelText('当前密码'), 'OldPass123!');
    await user.type(screen.getByLabelText('新密码（至少 8 位）'), 'NewPass123!');
    await user.type(screen.getByLabelText('确认新密码'), 'Mismatch999!');
    await user.click(screen.getByRole('button', { name: '更新密码' }));
    expect(await screen.findByText('两次输入的新密码不一致')).toBeInTheDocument();

    // Esc key closes AuthModal
    fireEvent.keyDown(window, { key: 'Escape' });
    await waitFor(() => {
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    });
  });

  it('3a. Studio isolates manual clipDrafts from recent mode, links selectedMatchId to master-tape estimate, auto-applies default preset & VIP watermark, wires secondary template picker, and renders error CTA', async () => {
    const user = userEvent.setup();
    const estimateCalls: Array<Record<string, unknown>> = [];

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = (init?.method || 'GET').toUpperCase();

      if (url === '/api/auth/me') {
        return jsonResponse(
          makeAuthPayload({
            subscription: {
              subscription_id: 'sub_vip',
              user_id: 'u_p2',
              plan_code: 'creator_monthly',
              status: 'active',
              started_at: '2026-12-01T00:00:00Z',
              expires_at: '2027-01-01T00:00:00Z',
              monthly_quota: 50,
              used_quota: 0,
              quota_remaining: 50,
              quota_reset_at: '2027-01-01T00:00:00Z',
            },
          }),
        );
      }
      if (url === '/api/templates') return jsonResponse({ default_template_id: TEMPLATES[0].id, templates: TEMPLATES });
      if (url === '/api/billing/plans') {
        return jsonResponse({
          plans: [],
          pricing: {
            base_render_credits: 10,
            master_reuse_credits: 3,
            premium_template_credits: 5,
            quality_high_credits: 5,
            no_watermark_credits: 3,
            custom_tag_credits: 3,
            custom_clips_credits: 5,
            signup_bonus_credits: 20,
            referral_inviter_credits: 20,
            referral_invitee_credits: 10,
            premium_template_ids: ['phonk-montage-9x16'],
          },
        });
      }
      if (url === '/api/me/presets') {
        return jsonResponse({
          max_presets: 10,
          items: [
            {
              preset_id: 'pr_def',
              user_id: 'u_p2',
              name: '我的默认高画质',
              template_ids: ['esports-clean-16x9'],
              quality: 'high',
              bgm: 'edm',
              watermark: null,
              custom_tag: '默认角标',
              is_default: true,
              created_at: '2026-12-20T00:00:00Z',
              updated_at: '2026-12-20T00:00:00Z',
            },
          ],
        });
      }
      if (url.startsWith('/api/me/watch/alerts')) return jsonResponse({ unread_count: 0, items: [] });
      if (url.startsWith('/api/jobs?')) return jsonResponse([]);
      if (url === '/api/players/170896543/recent-matches') {
        return jsonResponse(
          [
            {
              match_id: 900111222,
              hero_id: 11,
              hero_cn: '影魔',
              win: true,
              kills: 19,
              deaths: 1,
              assists: 8,
              duration: 2100,
              start_time: Math.floor(Date.now() / 1000) - 1800,
              game_mode: 22,
              lobby_type: 7,
              replay_expired: false,
            },
          ],
          200,
          {
            'X-Player-Name': encodeURIComponent('刀塔战神'),
            'X-Cache-Stale': 'true',
          },
        );
      }
      if (url === '/api/billing/estimate' && method === 'POST') {
        const body = JSON.parse(String(init?.body || '{}')) as Record<string, unknown>;
        estimateCalls.push(body);
        return jsonResponse({
          allowed: true,
          plan_used: 'creator_sub',
          billing_mode: 'sub_quota',
          priority: 10,
          cost_credits: 0,
          effective_quality: 'high',
          effective_watermark: false,
          has_master_tape: body.match_id === 900111222,
          breakdown: [],
          available_credits: 50,
          sub_quota_remaining: 50,
        });
      }
      if (url === '/api/jobs/batch/estimate' && method === 'POST') {
        return jsonResponse({
          allowed: true,
          denial_code: '',
          denial_message: '',
          total_cost_credits: 0,
          available_credits: 50,
          sub_quota_used: 2,
          sub_quota_remaining: 48,
          items: [],
        });
      }
      if (url === '/api/jobs' && method === 'POST') {
        return jsonResponse(
          { error: '积分不足', code: 'INSUFFICIENT_CREDITS', required_credits: 10, available_credits: 2 },
          402,
        );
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

    // Default preset auto-applies (quality=high, customTag=默认角标) + VIP default watermark checked
    await waitFor(() => {
      expect((screen.getByLabelText('画质档位') as HTMLSelectElement).value).toBe('high');
      expect((screen.getByLabelText(/主播自定义角标/) as HTMLInputElement).value).toBe('默认角标');
      expect((screen.getByLabelText(/去除品牌水印/) as HTMLInputElement).checked).toBe(true);
    });
    expect(screen.getByText(/会员默认免费无水印/)).toBeInTheDocument();

    // Desktop right pane scroll class & mobile summary bar exist
    const aside = document.getElementById('studio-render-panel');
    expect(aside?.className).toContain('lg:overflow-y-auto');
    expect(screen.getByTestId('mobile-render-summary')).toBeInTheDocument();

    // Add a manual clip draft in manual tab, then switch back to recent mode -> recent estimate must NOT include custom_clips!
    await user.click(screen.getByRole('tab', { name: '指定比赛 ID' }));
    await user.click(screen.getByRole('button', { name: '添加时间段' }));
    await user.type(screen.getByLabelText('开始时间（分:秒）'), '10:00');
    await user.type(screen.getByLabelText('结束时间（分:秒）'), '10:30');
    await user.click(screen.getByRole('tab', { name: '按玩家查战绩' }));

    // Lookup matches -> shows playerName, cacheStale badge, and non-empty OpenDota refresh button
    await user.click(screen.getByRole('button', { name: '查近期战绩' }));
    expect(await screen.findByTestId('player-name-badge')).toHaveTextContent('玩家：刀塔战神');
    expect(screen.getByTestId('cache-stale-badge')).toBeInTheDocument();
    expect(screen.getByTestId('refresh-opendota-btn')).toBeInTheDocument();

    // Click match card -> selectedMatchId linked to CostPreviewBar -> shows master tape badge without custom_clips!
    const matchCard = document.querySelector('[data-match-id="900111222"]') as HTMLElement;
    await user.click(matchCard);
    await waitFor(() => {
      expect(screen.getByTestId('cost-preview-bar')).toHaveTextContent('命中母带缓存 · 3 折重合成');
    });
    const recentMatchEstimate = estimateCalls.find((c) => c.match_id === 900111222);
    expect(recentMatchEstimate).toBeDefined();
    expect(recentMatchEstimate?.custom_clips).toBeUndefined();

    // Global force checkbox shows warning hint
    const forceBox = document.getElementById('force') as HTMLInputElement;
    await user.click(forceBox);
    expect(screen.getByTestId('force-warning-hint')).toBeInTheDocument();

    // Submit -> INSUFFICIENT_CREDITS renders 去充值 CTA in notice-bar with studio return & credit gap
    await user.click(within(matchCard).getByRole('button', { name: '一键生成高光' }));
    const noticeBar = await screen.findByTestId('notice-bar');
    expect(within(noticeBar).getByTestId('notice-topup-cta')).toHaveAttribute(
      'href',
      '/billing?from=studio&need=8',
    );

    // Dual-export secondary template picker -> defaults to opposite aspect (9:16), selecting same aspect (16:9) updates label to 双模板联剪
    await user.click(screen.getByLabelText(/横竖屏双出联剪/));
    await user.click(screen.getByTestId('secondary-template-card'));
    const picker = await screen.findByTestId('template-picker-modal');
    expect(picker).toHaveTextContent('选择双出副模板');
    // Preferred opposite aspect (9:16) filters to phonk-montage-9x16 first (with +5积分 badge)
    expect(within(picker).getByText(/PRO \+5积分/)).toBeInTheDocument();
    // Switch filter to 16:9 and pick cinema-combat-16x9 (same aspect as primary esports-clean-16x9)
    await user.click(within(picker).getByRole('button', { name: '16:9 横屏' }));
    await user.click(within(picker).getByRole('button', { name: '选用' }));
    await waitFor(() => {
      expect(screen.getByText(/双模板联剪（同比例双风格）/)).toBeInTheDocument();
    });
  });

  it('3b. HighlightPreviewModal swimlane anti-overlap, MM:SS validation, Esc close, BgmPicker single-row highlight + audio mutex, HeroPortrait reset & aliases', async () => {
    const user = userEvent.setup();
    const onClose = vi.fn();

    // Swimlane unit check for overlapping clips
    expect(fmtTimeInput(1205)).toBe('20:05');
    expect(fmtTimeInput(1241.5)).toBe('20:41.5');
    expect(parseTimeSec('20:41.5')).toBe(1241.5);

    const layout = computeTimelineSwimlanes(
      [
        {
          id: 'a',
          type: 'rampage',
          label: 'RAMPAGE',
          labelCn: '五杀暴走',
          score: 90,
          summary: '',
          checked: true,
          startSec: '10:00',
          endSec: '10:30',
          keyEvents: [],
        },
        {
          id: 'b',
          type: 'aegis_snatch',
          label: 'AEGIS',
          labelCn: '极限抢盾',
          score: 85,
          summary: '',
          checked: true,
          startSec: '10:10',
          endSec: '10:40',
          keyEvents: [],
        },
      ],
      1800,
    );
    expect(layout.laneCount).toBe(2);
    expect(layout.segments.map((s) => s.lane)).toEqual([0, 1]);

    // Render modal -> verify 2 swimlanes + Esc close
    render(
      <MemoryRouter>
        <HighlightPreviewModal
          open
          matchId={999}
          steam32Id={123}
          loading={false}
          error=""
          dualExport={false}
          modeSummary="当前模式：单模板出片（电竞简洁风）"
          submitting={false}
          onClose={onClose}
          onRefresh={vi.fn()}
          onSubmitSelected={vi.fn().mockResolvedValue(undefined)}
          preview={{
            match_id: 999,
            steam32_id: 123,
            hero_name: 'npc_dota_hero_nevermore',
            hero_cn: '影魔',
            kills: 15,
            deaths: 2,
            assists: 7,
            win: true,
            match_duration_sec: 1800,
            has_master_tape: false,
            cached: true,
            clips: [
              {
                id: 'a',
                type: 'rampage',
                label: 'RAMPAGE',
                label_cn: '五杀暴走',
                start_tick: 1,
                end_tick: 2,
                start_sec: 600,
                end_sec: 630,
                score: 90,
              },
              {
                id: 'b',
                type: 'aegis_snatch',
                label: 'AEGIS',
                label_cn: '极限抢盾',
                start_tick: 3,
                end_tick: 4,
                start_sec: 610,
                end_sec: 640,
                score: 85,
              },
            ],
          }}
        />
      </MemoryRouter>,
    );

    expect(screen.getByTestId('preview-timeline-swimlanes')).toHaveAttribute('data-lane-count', '2');
    expect(screen.getByTestId('preview-mode-summary')).toHaveTextContent('单模板出片');
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(onClose).toHaveBeenCalledTimes(1);

    // BgmPicker single-row highlight (auto vs epic) + mutex with TemplatePicker
    const pauseSpy = vi.fn();
    class FakeAudio {
      volume = 1;
      currentTime = 0;
      duration = 60;
      ontimeupdate: (() => void) | null = null;
      onended: (() => void) | null = null;
      onerror: (() => void) | null = null;
      play = vi.fn().mockResolvedValue(undefined);
      pause = pauseSpy;
    }
    vi.stubGlobal('Audio', FakeAudio);

    render(
      <>
        <BgmPicker value="" selectedTemplateId="esports-clean-16x9" defaultBgm="epic" onChange={vi.fn()} />
        <TemplatePicker
          open
          templates={TEMPLATES}
          selectedId="esports-clean-16x9"
          premiumTemplateIds={[]}
          onSelect={vi.fn()}
          onClose={vi.fn()}
        />
      </>,
    );

    await user.click(screen.getByRole('button', { name: '试听 跟随模板' }));
    // 打开 BGM 曲库弹窗核对单行高亮（auto 与 epic 不双高亮）
    await user.click(screen.getByTestId('open-bgm-picker'));
    const autoRow = document.querySelector('[data-bgm-row="auto"]');
    const epicRow = document.querySelector('[data-bgm-row="epic"]');
    expect(autoRow).toHaveAttribute('data-playing', 'true');
    expect(epicRow).toHaveAttribute('data-playing', 'false');

    // Opening TemplatePicker sample pauses BgmPicker audio via mutex event
    await user.click(screen.getAllByRole('button', { name: '播样片' })[0]);
    expect(pauseSpy).toHaveBeenCalled();
    expect(autoRow).toHaveAttribute('data-playing', 'false');
    expect(screen.getByTestId('bgm-summary-card')).toHaveAttribute('data-playing', 'false');
    vi.unstubAllGlobals();

    // HeroPortrait alias & src change reset
    expect(resolveHeroSlug({ heroName: 'zeus' })).toBe('zuus');
    expect(resolveHeroSlug({ heroSlug: 'shadow_fiend' })).toBe('nevermore');
    expect(resolveHeroSlug({ heroName: 'wraith_king' })).toBe('skeleton_king');

    const portraitView = render(<HeroPortrait heroSlug="zeus" heroCn="宙斯" />);
    const img1 = within(portraitView.container).getByAltText('宙斯');
    fireEvent.error(img1);
    expect(within(portraitView.container).queryByAltText('宙斯')).not.toBeInTheDocument();
    portraitView.rerender(<HeroPortrait heroSlug="shadow_fiend" heroCn="影魔" />);
    expect(within(portraitView.container).getByAltText('影魔')).toHaveAttribute(
      'src',
      '/api/assets/heroes/nevermore.png',
    );
  });

  it('4. Jobs lifecycle: ready_to_render hides delete & uses 返回, failed/cancelled show edit-retry + expandable error, media_expired & expiring badges, cancelled tab auto-reset, STAGE_TEXT & modal Esc', async () => {
    const user = userEvent.setup();
    expect(STAGE_TEXT.requeued_lease_timeout).toBeTruthy();
    expect(STAGE_TEXT.storing).toBeTruthy();

    const soonIso = new Date(Date.now() + 2 * 86400 * 1000).toISOString();
    const jobsList: Job[] = [
      {
        job_id: 'job_queue',
        match_id: 7001,
        steam32_id: 170896543,
        template_id: 'esports-clean-16x9',
        priority: 5,
        queue_position: 1,
        status: 'ready_to_render',
        stage: 'highlights_ready',
        progress: 0,
        created_at: '2026-12-24T01:00:00Z',
        updated_at: '2026-12-24T01:00:00Z',
      },
      {
        job_id: 'job_failed',
        match_id: 7002,
        steam32_id: 170896543,
        template_id: 'esports-clean-16x9',
        priority: 5,
        queue_position: 0,
        status: 'failed',
        stage: 'recording_clip',
        progress: 30,
        error: 'Valve CDN 回放下载超时，导致无法拉取该局 demo 文件，请稍后重试或检查比赛编号是否正确',
        created_at: '2026-12-24T02:00:00Z',
        updated_at: '2026-12-24T02:01:00Z',
      },
      {
        job_id: 'job_expired',
        match_id: 7003,
        steam32_id: 170896543,
        template_id: 'esports-clean-16x9',
        priority: 5,
        queue_position: 0,
        status: 'done',
        stage: 'rendered',
        progress: 100,
        video_url: '/api/jobs/job_expired/video',
        media_expired: true,
        media_expired_at: '2026-12-24T00:00:00Z',
        created_at: '2026-12-10T01:00:00Z',
        updated_at: '2026-12-10T01:05:00Z',
      },
      {
        job_id: 'job_expiring',
        match_id: 7004,
        steam32_id: 170896543,
        template_id: 'esports-clean-16x9',
        priority: 5,
        queue_position: 0,
        status: 'done',
        stage: 'rendered',
        progress: 100,
        video_url: '/api/jobs/job_expiring/video',
        media_expires_at: soonIso,
        created_at: '2026-12-19T01:00:00Z',
        updated_at: '2026-12-19T01:05:00Z',
      },
      {
        job_id: 'job_cancelled',
        match_id: 7005,
        steam32_id: 170896543,
        template_id: 'esports-clean-16x9',
        priority: 5,
        queue_position: 0,
        status: 'cancelled',
        stage: 'cancelled',
        progress: 0,
        created_at: '2026-12-24T03:00:00Z',
        updated_at: '2026-12-24T03:01:00Z',
      },
    ];

    let currentJobs = [...jobsList];
    const retriedPayloads: Array<Record<string, unknown>> = [];

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = (init?.method || 'GET').toUpperCase();

      if (url === '/api/auth/me') return jsonResponse(makeAuthPayload());
      if (url === '/api/templates') return jsonResponse({ default_template_id: TEMPLATES[0].id, templates: TEMPLATES });
      if (url === '/api/billing/plans') return jsonResponse({ plans: [], pricing: { premium_template_ids: [] } });
      if (url.startsWith('/api/jobs?')) return jsonResponse(currentJobs);
      if (url === '/api/jobs/job_cancelled' && method === 'DELETE') {
        currentJobs = currentJobs.filter((j) => j.job_id !== 'job_cancelled');
        return jsonResponse({ ok: true });
      }
      if (url === '/api/jobs' && method === 'POST') {
        const body = JSON.parse(String(init?.body || '{}')) as Record<string, unknown>;
        retriedPayloads.push(body);
        return jsonResponse({ job_id: 'job_rerender_expired', status: 'analyzing', template_id: body.template_id });
      }
      return jsonResponse({});
    });

    render(
      <MemoryRouter initialEntries={['/jobs']}>
        <AuthProvider>
          <Routes>
            <Route path="/jobs" element={<Jobs />} />
            <Route path="/studio" element={<LocationEcho />} />
          </Routes>
        </AuthProvider>
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(document.querySelector('[data-job-id="job_queue"]')).toBeInTheDocument();
    });

    // 1. ready_to_render hides delete button, keeps 终止并退还 with 返回 in confirmation
    const queueCard = document.querySelector('[data-job-id="job_queue"]') as HTMLElement;
    expect(within(queueCard).queryByTestId('delete-job-btn')).not.toBeInTheDocument();
    await user.click(within(queueCard).getByTestId('cancel-job-btn'));
    expect(within(queueCard).getByRole('button', { name: '返回' })).toBeInTheDocument();
    await user.click(within(queueCard).getByRole('button', { name: '返回' }));

    // 2. failed job shows match_id, expandable full error, and 编辑并重试 link
    const failedCard = document.querySelector('[data-job-id="job_failed"]') as HTMLElement;
    expect(failedCard).toHaveTextContent('match #7002');
    await user.click(within(failedCard).getByRole('button', { name: '查看完整错误' }));
    expect(within(failedCard).getByTestId('job-error-message').className).not.toContain('line-clamp-2');
    expect(within(failedCard).getByTestId('edit-retry-job-link')).toHaveAttribute(
      'href',
      '/studio?match_id=7002&steam32=170896543&template=esports-clean-16x9',
    );

    // 3. expired job disables playback/download, shows badge & 重新渲染 button
    const expiredCard = document.querySelector('[data-job-id="job_expired"]') as HTMLElement;
    expect(within(expiredCard).getByTestId('media-expired-badge')).toHaveTextContent('成片已过期');
    expect(within(expiredCard).queryByRole('button', { name: /播放/ })).not.toBeInTheDocument();
    await user.click(within(expiredCard).getByTestId('expired-rerender-btn'));
    await waitFor(() => {
      expect(retriedPayloads).toHaveLength(1);
      expect(retriedPayloads[0]).toMatchObject({ match_id: 7003, force: true });
    });

    // 4. expiring soon job shows badge
    const expiringCard = document.querySelector('[data-job-id="job_expiring"]') as HTMLElement;
    expect(within(expiringCard).getByTestId('media-expiring-badge')).toHaveTextContent('即将过期');

    // 5. Deleting last cancelled job while on cancelled tab auto-resets filter to all
    await user.click(screen.getByRole('tab', { name: /已终止/ }));
    const cancelledCard = document.querySelector('[data-job-id="job_cancelled"]') as HTMLElement;
    await user.click(within(cancelledCard).getByTestId('delete-job-btn'));
    await user.click(screen.getByTestId('confirm-delete-job-btn'));
    await waitFor(() => {
      expect(screen.getByRole('tab', { name: /全部/ })).toHaveAttribute('aria-selected', 'true');
    });

    // 6. Modals Esc close: ReRenderModal, PublishKitModal, CheckoutModal
    const onCloseRR = vi.fn();
    const onClosePK = vi.fn();
    const onCloseCO = vi.fn();
    const sampleOrder: Order = {
      order_no: 'ORD1',
      user_id: 'u_p2',
      sku: 'credits_50',
      title: '50积分',
      amount_fen: 990,
      currency: 'CNY',
      channel: 'sandbox',
      provider: 'sandbox',
      status: 'pending',
      expires_at: '2026-12-25T00:00:00Z',
      created_at: '2026-12-24T00:00:00Z',
      updated_at: '2026-12-24T00:00:00Z',
    };

    render(
      <MemoryRouter>
        <AuthProvider>
          <ReRenderModal open job={jobsList[3]} templates={TEMPLATES} onClose={onCloseRR} onConfirm={vi.fn()} />
          <PublishKitModal open job={jobsList[3]} onClose={onClosePK} />
          <CheckoutModal order={sampleOrder} payUrl="" onClose={onCloseCO} onPaid={vi.fn()} />
          <JobCard job={jobsList[1]} templates={TEMPLATES} onDelete={vi.fn()} />
        </AuthProvider>
      </MemoryRouter>,
    );
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(onCloseRR).toHaveBeenCalledTimes(1);
    expect(onClosePK).toHaveBeenCalledTimes(1);
    expect(onCloseCO).toHaveBeenCalledTimes(1);
  });
});

import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { AuthProvider } from '../context/AuthContext';
import { Admin } from '../pages/Admin';
import { Billing } from '../pages/Billing';
import { Home } from '../pages/Home';
import { Jobs } from '../pages/Jobs';
import { Settings } from '../pages/Settings';
import { Share } from '../pages/Share';
import { Showcase } from '../pages/Showcase';
import { Studio } from '../pages/Studio';
import { PLAN_NAME_TEXT } from '../utils/format';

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
      user_id: 'u_growth_1',
      role: 'user',
      nickname: '高光战神',
      steam32_id: 170896543,
      referral_code: 'GROW2026',
      status: 'active',
      created_at: '2026-12-20T00:00:00Z',
      updated_at: '2026-12-20T00:00:00Z',
    },
    balance: 20,
    frozen: 0,
    subscription: {
      subscription_id: 'sub_g1',
      user_id: 'u_growth_1',
      plan_code: 'creator_monthly',
      status: 'active',
      started_at: '2026-12-01T00:00:00Z',
      expires_at: '2027-01-01T00:00:00Z',
      monthly_quota: 60,
      used_quota: 5,
      quota_remaining: 55,
      quota_reset_at: '2027-01-01T00:00:00Z',
    },
    guest_quota: { day: '2026-12-24', used: 0, limit: 2, remaining: 2 },
    features: {
      dev_login_enabled: true,
      wechat_web_enabled: false,
      wechat_mp_enabled: false,
      payment_provider: 'sandbox',
      watcher_enabled: true,
    },
    ...overrides,
  };
}

function stubCanvasForPoster() {
  const ctxMock = {
    createLinearGradient: () => ({ addColorStop: vi.fn() }),
    fillRect: vi.fn(),
    beginPath: vi.fn(),
    moveTo: vi.fn(),
    lineTo: vi.fn(),
    quadraticCurveTo: vi.fn(),
    closePath: vi.fn(),
    fill: vi.fn(),
    stroke: vi.fn(),
    fillText: vi.fn(),
    drawImage: vi.fn(),
    save: vi.fn(),
    restore: vi.fn(),
    measureText: (txt: string) => ({ width: txt.length * 12 }),
    fillStyle: '',
    strokeStyle: '',
    lineWidth: 1,
    font: '',
    globalAlpha: 1,
  };
  const getContextSpy = vi
    .spyOn(HTMLCanvasElement.prototype, 'getContext')
    .mockReturnValue(ctxMock as unknown as CanvasRenderingContext2D);
  const toDataURLSpy = vi
    .spyOn(HTMLCanvasElement.prototype, 'toDataURL')
    .mockReturnValue('data:image/png;base64,ZmFrZXBuZw==');
  const anchorClickSpy = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {});
  class InstantFailImage {
    crossOrigin = '';
    onload: (() => void) | null = null;
    onerror: (() => void) | null = null;
    set src(_v: string) {
      queueMicrotask(() => this.onerror?.());
    }
  }
  vi.stubGlobal('Image', InstantFailImage);
  return { getContextSpy, toDataURLSpy, anchorClickSpy };
}

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe('Stage A (v0.7-growth) Web Frontend', () => {
  it('WS1 & WS3: redeems promo code, handles promo errors, and renders referral milestones in Billing', async () => {
    const user = userEvent.setup();
    let balance = 20;
    const redeemCalls: string[] = [];
    const analyticsEvents: string[] = [];

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = (init?.method || 'GET').toUpperCase();

      if (url === '/api/auth/me') return jsonResponse(makeAuthPayload({ balance }));
      if (url === '/api/billing/plans') return jsonResponse({ plans: [], pricing: null });
      if (url === '/api/billing/balance') {
        return jsonResponse({
          user_id: 'u_growth_1',
          balance,
          frozen: 0,
          total_earned: balance,
          total_spent: 0,
          subscription: null,
        });
      }
      if (url.startsWith('/api/billing/orders')) return jsonResponse({ items: [], total: 0 });
      if (url.startsWith('/api/billing/ledger')) {
        return jsonResponse({ items: [], total: 0, limit: 30, offset: 0 });
      }
      if (url === '/api/me/referral') {
        return jsonResponse({
          referral_code: 'GROW2026',
          share_url: 'http://localhost/?ref=GROW2026',
          referred_by: '',
          reward_inviter: 20,
          reward_invitee: 10,
          stats: { invited_count: 5, rewarded_count: 4, total_earned_credits: 110 },
          milestones: [
            {
              key: 'invite_3',
              target_count: 3,
              reward_kind: 'credits',
              reward_value: 30,
              reward_label: '+30 积分里程碑奖励',
              unlocked: true,
              unlocked_at: '2026-12-23T10:00:00Z',
            },
            {
              key: 'invite_10',
              target_count: 10,
              reward_kind: 'trial_sub',
              reward_value: 7,
              reward_label: '7天创作者月卡体验',
              unlocked: false,
            },
          ],
          next_milestone: {
            key: 'invite_10',
            target_count: 10,
            remaining: 6,
            reward_label: '7天创作者月卡体验',
          },
        });
      }
      if (url === '/api/promo/redeem' && method === 'POST') {
        const body = JSON.parse(String(init?.body || '{}')) as { code?: string };
        const code = String(body.code || '');
        redeemCalls.push(code);
        if (code === 'USEDUP') {
          return jsonResponse({ error: 'promo exhausted', code: 'PROMO_EXHAUSTED' }, 409);
        }
        balance += 30;
        return jsonResponse({
          ok: true,
          code,
          reward_kind: 'credits',
          credits_granted: 30,
          trial_days: 0,
          trial_quota: 0,
          balance,
          subscription: null,
          message: '兑换成功，+30 积分已到账！',
        });
      }
      if (url === '/api/analytics/events' && method === 'POST') {
        const body = JSON.parse(String(init?.body || '{}')) as {
          events?: Array<{ event_name: string }>;
        };
        for (const ev of body.events || []) analyticsEvents.push(ev.event_name);
        return jsonResponse({ ok: true });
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

    // WS3: Referral milestones rendered
    const milestonesBox = await screen.findByTestId('referral-milestones');
    expect(milestonesBox).toHaveTextContent('邀请达 3 人');
    expect(milestonesBox).toHaveTextContent('已解锁');
    expect(milestonesBox).toHaveTextContent('邀请达 10 人');
    expect(milestonesBox).toHaveTextContent('还差 6 人');

    // WS1: Promo error handling
    const promoInput = screen.getByTestId('promo-code-input');
    await user.type(promoInput, 'usedup');
    await user.click(screen.getByTestId('promo-redeem-btn'));
    expect(await screen.findByTestId('promo-redeem-feedback')).toHaveTextContent('已被领完');

    // WS1: Promo redeem success
    await user.clear(promoInput);
    await user.type(promoInput, 'dota2026');
    await user.click(screen.getByTestId('promo-redeem-btn'));
    expect(await screen.findByTestId('promo-redeem-feedback')).toHaveTextContent(
      '兑换成功，+30 积分已到账！',
    );
    expect(redeemCalls).toEqual(['USEDUP', 'DOTA2026']);
    await waitFor(() => {
      expect(analyticsEvents).toContain('promo_redeem');
    });
  });

  it('WS2: Showcase supports sort/aspect filters, inline video preview + view record, Like toggle, and Clone CTA', async () => {
    const user = userEvent.setup();
    const requestedUrls: string[] = [];
    const analyticsEvents: string[] = [];
    let liked = false;
    let likeCount = 12;
    let viewCount = 88;

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = (init?.method || 'GET').toUpperCase();
      requestedUrls.push(`${method} ${url}`);

      if (url.startsWith('/api/showcase/job_sc_1/like') && method === 'POST') {
        liked = !liked;
        likeCount += liked ? 1 : -1;
        return jsonResponse({ ok: true, job_id: 'job_sc_1', liked, like_count: likeCount });
      }
      if (url.startsWith('/api/showcase/job_sc_1/view') && method === 'POST') {
        viewCount += 1;
        return jsonResponse({ ok: true, job_id: 'job_sc_1', view_count: viewCount });
      }
      if (url.startsWith('/api/showcase?')) {
        return jsonResponse({
          total: 1,
          require_approval: false,
          items: [
            {
              job_id: 'job_sc_1',
              share_token: 'tok_sc_1',
              author_nickname: '中单法王',
              template_id: 'phonk-montage-9x16',
              template_name: 'Phonk 暗黑踩点 (9:16)',
              aspect: '9:16',
              hero_name: 'npc_dota_hero_nevermore',
              hero_cn: '影魔',
              kills: 21,
              deaths: 2,
              assists: 10,
              win: true,
              top_label_cn: '五杀暴走',
              top_summary: '肉山团五杀收割逆转战局',
              clip_count: 3,
              video_url: '/api/jobs/job_sc_1/video',
              poster_url: '/api/jobs/job_sc_1/poster',
              cover_url: '/api/jobs/job_sc_1/cover',
              is_featured: true,
              view_count: viewCount,
              like_count: likeCount,
              liked_by_me: liked,
              render_options: { bgm: 'edm', quality: 'high', show_callout: false },
              created_at: '2026-12-24T08:00:00Z',
            },
          ],
        });
      }
      if (url === '/api/analytics/events' && method === 'POST') {
        const body = JSON.parse(String(init?.body || '{}')) as {
          events?: Array<{ event_name: string }>;
        };
        for (const ev of body.events || []) analyticsEvents.push(ev.event_name);
        return jsonResponse({ ok: true });
      }
      return jsonResponse({});
    });

    render(
      <MemoryRouter initialEntries={['/showcase']}>
        <Routes>
          <Route path="/showcase" element={<Showcase />} />
          <Route path="/studio" element={<div data-testid="studio-landing">studio</div>} />
        </Routes>
      </MemoryRouter>,
    );

    const card = await screen.findByTestId('showcase-card-job_sc_1');
    expect(card).toHaveTextContent('影魔');
    expect(card).toHaveTextContent('五杀暴走');
    expect(card).toHaveTextContent('中单法王');

    // Clone CTA carries template, bgm, callout, src=showcase
    const cloneLink = screen.getByTestId('showcase-clone-job_sc_1');
    expect(cloneLink).toHaveAttribute(
      'href',
      '/studio?template=phonk-montage-9x16&bgm=edm&callout=0&src=showcase',
    );

    // Filter by sort=hot & aspect=9:16
    await user.click(screen.getByTestId('showcase-sort-hot'));
    await user.click(screen.getByTestId('showcase-aspect-9:16'));
    await waitFor(() => {
      expect(
        requestedUrls.some((u) => u.includes('/api/showcase?sort=hot&aspect=9%3A16')),
      ).toBe(true);
    });

    // Like toggle
    const likeBtn = screen.getByTestId('showcase-like-job_sc_1');
    await user.click(likeBtn);
    await waitFor(() => {
      expect(likeBtn).toHaveTextContent('13');
    });

    // Open video preview modal -> fires POST /api/showcase/job_sc_1/view
    await user.click(screen.getByTestId('showcase-play-job_sc_1'));
    const modal = await screen.findByTestId('showcase-preview-modal');
    expect(modal).toHaveTextContent('89 次观看');
    await waitFor(() => {
      expect(analyticsEvents).toContain('showcase_open');
    });
  });

  it('WS2: Home renders live featured showcase items when available', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/auth/me') return jsonResponse(makeAuthPayload({ authenticated: false, user: null }));
      if (url === '/api/templates') return jsonResponse({ default_template_id: 'cinema-combat-16x9', templates: [] });
      if (url.startsWith('/api/showcase?sort=featured')) {
        return jsonResponse({
          total: 1,
          require_approval: false,
          items: [
            {
              job_id: 'job_home_feat',
              author_nickname: '天梯第一影魔',
              template_id: 'cinema-combat-16x9',
              template_name: '电影级战斗混剪',
              aspect: '16:9',
              hero_name: 'npc_dota_hero_invoker',
              hero_cn: '祈求者',
              kills: 25,
              deaths: 1,
              assists: 14,
              win: true,
              top_label_cn: '极限天火暴走',
              view_count: 320,
              like_count: 66,
              created_at: '2026-12-24T08:00:00Z',
            },
          ],
        });
      }
      return jsonResponse({});
    });

    render(
      <MemoryRouter initialEntries={['/']}>
        <AuthProvider>
          <Home />
        </AuthProvider>
      </MemoryRouter>,
    );

    const list = await screen.findByTestId('home-showcase-list');
    await waitFor(() => {
      expect(list).toHaveTextContent('极限天火暴走');
      expect(list).toHaveTextContent('天梯第一影魔');
      expect(list).toHaveTextContent('赞 66');
    });
    expect(screen.getByTestId('home-showcase-link')).toHaveAttribute('href', '/showcase');
  });

  it('WS2: Share records view, toggles Like, generates Canvas poster PNG, passes bgm/callout on Clone CTA, and Studio reads ?bgm=&callout=0', async () => {
    const user = userEvent.setup();
    const { toDataURLSpy, anchorClickSpy } = stubCanvasForPoster();
    const analyticsEvents: string[] = [];
    const viewCalls: string[] = [];
    const likeCalls: string[] = [];
    const estimateCalls: Array<Record<string, unknown>> = [];

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = (init?.method || 'GET').toUpperCase();

      if (url === '/api/auth/me') return jsonResponse(makeAuthPayload());
      if (url === '/api/templates') {
        return jsonResponse({
          default_template_id: 'cinema-combat-16x9',
          templates: [
            {
              id: 'cinema-combat-16x9',
              name: '电影级战斗混剪 (16:9)',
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
      if (url === '/api/jobs/job_share_g1?t=tok_g1') {
        return jsonResponse({
          job_id: 'job_share_g1',
          match_id: 9123456789,
          steam32_id: 170896543,
          template_id: 'cinema-combat-16x9',
          priority: 10,
          queue_position: 0,
          status: 'done',
          stage: 'rendered',
          progress: 100,
          video_url: '/api/jobs/job_share_g1/video',
          poster_url: '/api/jobs/job_share_g1/poster',
          view_count: 15,
          like_count: 4,
          liked_by_me: false,
          render_options: { bgm: 'edm', quality: 'high', show_callout: false },
          highlights: {
            match_id: 9123456789,
            steam32_id: 170896543,
            player_slot: 0,
            hero_name: 'npc_dota_hero_nevermore',
            hero_cn: '影魔',
            kills: 19,
            deaths: 2,
            assists: 8,
            win: true,
            tick_rate: 30,
            replay_url: '',
            clips: [
              {
                id: 'c1',
                type: 'rampage',
                label: 'RAMPAGE',
                label_cn: '五杀暴走',
                summary: '河道团战极限摇大五杀',
                start_tick: 100,
                end_tick: 400,
                start_sec: 1200,
                end_sec: 1220,
                score: 98,
              },
            ],
          },
          created_at: '2026-12-24T01:00:00Z',
          updated_at: '2026-12-24T01:05:00Z',
        });
      }
      if (url === '/api/showcase/job_share_g1/view?t=tok_g1' && method === 'POST') {
        viewCalls.push(url);
        return jsonResponse({ ok: true, job_id: 'job_share_g1', view_count: 16 });
      }
      if (url === '/api/showcase/job_share_g1/like?t=tok_g1' && method === 'POST') {
        likeCalls.push(url);
        return jsonResponse({ ok: true, job_id: 'job_share_g1', liked: true, like_count: 5 });
      }
      if (url === '/api/billing/plans') return jsonResponse({ plans: [], pricing: { premium_template_ids: [] } });
      if (url.startsWith('/api/jobs?')) return jsonResponse([]);
      if (url === '/api/me/presets') return jsonResponse({ items: [], max_presets: 10 });
      if (url.startsWith('/api/me/watch/alerts')) return jsonResponse({ items: [], unread_count: 0 });
      if (url === '/api/billing/estimate' && method === 'POST') {
        estimateCalls.push(JSON.parse(String(init?.body || '{}')) as Record<string, unknown>);
        return jsonResponse({
          allowed: true,
          plan_used: 'creator_sub',
          billing_mode: 'sub_quota',
          priority: 10,
          cost_credits: 0,
          effective_quality: 'social',
          effective_watermark: false,
          has_master_tape: false,
          breakdown: [],
          available_credits: 20,
          sub_quota_remaining: 55,
        });
      }
      if (url === '/api/analytics/events' && method === 'POST') {
        const body = JSON.parse(String(init?.body || '{}')) as {
          events?: Array<{ event_name: string }>;
        };
        for (const ev of body.events || []) analyticsEvents.push(ev.event_name);
        return jsonResponse({ ok: true });
      }
      return jsonResponse({});
    });

    const { unmount } = render(
      <MemoryRouter initialEntries={['/share/job_share_g1?t=tok_g1&ref=REF888']}>
        <Routes>
          <Route path="/share/:id" element={<Share />} />
        </Routes>
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(viewCalls).toContain('/api/showcase/job_share_g1/view?t=tok_g1');
      expect(screen.getByTestId('share-view-count')).toHaveTextContent('16 次观看');
    });

    // Clone CTA carries template, bgm, callout, ref, src=share
    const ctaLink = screen.getByRole('link', { name: '一键做同款高光视频' });
    expect(ctaLink).toHaveAttribute(
      'href',
      '/studio?template=cinema-combat-16x9&bgm=edm&callout=0&ref=REF888&src=share',
    );

    // Like toggle preserves ?t= share token for private links
    const likeBtn = screen.getByTestId('share-like-btn');
    await user.click(likeBtn);
    await waitFor(() => {
      expect(likeCalls).toContain('/api/showcase/job_share_g1/like?t=tok_g1');
      expect(likeBtn).toHaveTextContent('已赞');
      expect(likeBtn).toHaveTextContent('5');
    });

    // Generate & download Canvas poster PNG
    await user.click(screen.getByTestId('share-poster-btn'));
    await waitFor(() => {
      expect(toDataURLSpy).toHaveBeenCalledWith('image/png');
      expect(anchorClickSpy).toHaveBeenCalled();
      expect(analyticsEvents).toContain('poster_download');
    });
    unmount();

    // Verify Studio reads ?bgm=edm&callout=0 from URL
    render(
      <MemoryRouter initialEntries={['/studio?template=cinema-combat-16x9&bgm=edm&callout=0&src=share']}>
        <AuthProvider>
          <Studio />
        </AuthProvider>
      </MemoryRouter>,
    );

    const calloutCheckbox = (await screen.findByLabelText(/显示动态战况解说条/)) as HTMLInputElement;
    expect(calloutCheckbox.checked).toBe(false);
    await waitFor(() => {
      expect(
        estimateCalls.some((c) => c.bgm === 'edm' && c.show_callout === false),
      ).toBe(true);
    });
  });

  it('WS4: Settings saves auto_render/daily_limit/email_notify and Studio renders auto_job_id badge on watch alerts', async () => {
    const user = userEvent.setup();
    const watchPutBodies: Array<Record<string, unknown>> = [];

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = (init?.method || 'GET').toUpperCase();

      if (url === '/api/auth/me') return jsonResponse(makeAuthPayload());
      if (url === '/api/templates') return jsonResponse({ default_template_id: 'cinema-combat-16x9', templates: [] });
      if (url === '/api/billing/plans') return jsonResponse({ plans: [], pricing: { premium_template_ids: [] } });
      if (url.startsWith('/api/jobs?')) return jsonResponse([]);
      if (url === '/api/me/presets') return jsonResponse({ items: [], max_presets: 10 });
      if (url === '/api/me/watch' && method === 'GET') {
        return jsonResponse({
          watch: {
            user_id: 'u_growth_1',
            steam32_id: 170896543,
            enabled: true,
            min_kills: 10,
            notify_wechat: false,
            auto_render: false,
            auto_render_daily_limit: 2,
            email_notify: false,
            auto_rendered_today: 1,
            last_seen_match_id: 0,
            created_at: '2026-12-24T00:00:00Z',
            updated_at: '2026-12-24T00:00:00Z',
          },
          eligible: true,
          unread_count: 1,
          watcher_enabled: true,
          auto_rendered_today: 1,
        });
      }
      if (url === '/api/me/watch' && method === 'PUT') {
        const body = JSON.parse(String(init?.body || '{}')) as Record<string, unknown>;
        watchPutBodies.push(body);
        return jsonResponse({
          ok: true,
          eligible: true,
          auto_rendered_today: 1,
          watch: {
            user_id: 'u_growth_1',
            steam32_id: body.steam32_id,
            enabled: Boolean(body.enabled),
            min_kills: body.min_kills ?? 10,
            notify_wechat: false,
            auto_render: Boolean(body.auto_render),
            auto_render_daily_limit: Number(body.auto_render_daily_limit || 2),
            email_notify: Boolean(body.email_notify),
            auto_rendered_today: 1,
            last_seen_match_id: 0,
            created_at: '2026-12-24T00:00:00Z',
            updated_at: '2026-12-24T01:00:00Z',
          },
        });
      }
      if (url.startsWith('/api/me/watch/alerts')) {
        return jsonResponse({
          unread_count: 1,
          items: [
            {
              alert_id: 501,
              user_id: 'u_growth_1',
              match_id: 9555555555,
              steam32_id: 170896543,
              hero_cn: '幻影刺客',
              kills: 20,
              deaths: 1,
              assists: 7,
              win: true,
              reason: '单场 20 杀暴走',
              status: 'unread',
              auto_job_id: 'job_auto_501',
              created_at: '2026-12-24T02:00:00Z',
            },
          ],
        });
      }
      return jsonResponse({});
    });

    const { unmount } = render(
      <MemoryRouter initialEntries={['/settings']}>
        <AuthProvider>
          <Settings />
        </AuthProvider>
      </MemoryRouter>,
    );

    const watchCard = await screen.findByTestId('watch-control-card');
    expect(watchCard).toHaveTextContent('仅使用月卡免费额度，绝不扣付费积分');
    expect(await screen.findByTestId('watch-auto-today')).toHaveTextContent('今日已自动入队 1/2');

    await user.click(screen.getByLabelText('高光自动入队渲染'));
    await user.selectOptions(screen.getByLabelText('每日自动上限'), '4');
    await user.click(screen.getByLabelText('高光邮件通知'));
    await user.click(within(watchCard).getByRole('button', { name: '保存监测设置' }));

    await waitFor(() => {
      expect(watchPutBodies).toHaveLength(1);
      expect(watchPutBodies[0]).toMatchObject({
        auto_render: true,
        auto_render_daily_limit: 4,
        email_notify: true,
      });
    });
    unmount();

    // Verify Studio watch alert banner shows "已自动入队" linking to /jobs
    render(
      <MemoryRouter initialEntries={['/studio']}>
        <AuthProvider>
          <Studio />
        </AuthProvider>
      </MemoryRouter>,
    );

    const autoBadge = await screen.findByTestId('watch-alert-auto-job-501');
    expect(autoBadge).toHaveTextContent('已自动入队');
    expect(autoBadge).toHaveAttribute('href', '/jobs');
  });

  it('WS2 & WS5: Jobs embeds CreatorRecapCard (period switch + Canvas export) and JobCard toggles showcase publish & shows stats', async () => {
    const user = userEvent.setup();
    const { toDataURLSpy, anchorClickSpy } = stubCanvasForPoster();
    const recapDaysRequested: string[] = [];
    const publishPayloads: Array<Record<string, unknown>> = [];

    const doneJob = {
      job_id: 'job_pub_1',
      match_id: 9111222333,
      steam32_id: 170896543,
      template_id: 'cinema-combat-16x9',
      priority: 10,
      queue_position: 0,
      status: 'done',
      stage: 'rendered',
      progress: 100,
      video_url: '/api/jobs/job_pub_1/video',
      is_public: false,
      is_featured: false,
      view_count: 42,
      like_count: 9,
      highlights: {
        match_id: 9111222333,
        steam32_id: 170896543,
        player_slot: 0,
        hero_name: 'npc_dota_hero_nevermore',
        hero_cn: '影魔',
        kills: 18,
        deaths: 2,
        assists: 9,
        win: true,
        tick_rate: 30,
        replay_url: '',
        clips: [],
      },
      created_at: '2026-12-24T01:00:00Z',
      updated_at: '2026-12-24T01:05:00Z',
    };

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = (init?.method || 'GET').toUpperCase();

      if (url === '/api/auth/me') return jsonResponse(makeAuthPayload());
      if (url === '/api/templates') return jsonResponse({ default_template_id: 'cinema-combat-16x9', templates: [] });
      if (url === '/api/billing/plans') return jsonResponse({ plans: [], pricing: { premium_template_ids: [] } });
      if (url.startsWith('/api/jobs?')) return jsonResponse([doneJob]);
      if (url === '/api/jobs/job_pub_1/publish' && method === 'PATCH') {
        const body = JSON.parse(String(init?.body || '{}')) as { is_public?: boolean };
        publishPayloads.push(body);
        return jsonResponse({
          ok: true,
          job_id: 'job_pub_1',
          is_public: Boolean(body.is_public),
          is_featured: false,
          pending_review: false,
        });
      }
      if (url.startsWith('/api/me/recap?days=')) {
        const d = url.split('days=')[1];
        recapDaysRequested.push(d);
        return jsonResponse({
          days: Number(d),
          total_jobs: d === '7' ? 3 : 12,
          done_jobs: d === '7' ? 3 : 11,
          total_clips: d === '7' ? 9 : 34,
          total_views: d === '7' ? 120 : 880,
          total_likes: d === '7' ? 18 : 95,
          top_heroes: [
            { hero_name: 'npc_dota_hero_nevermore', hero_cn: '影魔', count: 5, wins: 4, avg_kills: 17.6 },
            { hero_name: 'npc_dota_hero_invoker', hero_cn: '祈求者', count: 3, wins: 2, avg_kills: 14.3 },
          ],
          top_clips: [
            {
              job_id: 'job_pub_1',
              match_id: 9111222333,
              hero_cn: '影魔',
              label_cn: '五杀暴走',
              summary: '高地团战极限反杀五人',
              score: 96,
              created_at: '2026-12-24T01:05:00Z',
            },
          ],
          favorite_template: { template_id: 'cinema-combat-16x9', count: 8 },
          weekly_trend: [{ week: '2026-W51', jobs: 6 }],
        });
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

    // WS5: CreatorRecapCard loaded with default 30d
    const recapCard = await screen.findByTestId('creator-recap-card');
    expect(within(recapCard).getByTestId('recap-kpi-strip')).toHaveTextContent('34');
    expect(within(recapCard).getByTestId('recap-kpi-strip')).toHaveTextContent('95');
    expect(within(recapCard).getByTestId('recap-top-heroes')).toHaveTextContent('影魔');
    expect(within(recapCard).getByTestId('recap-top-clips')).toHaveTextContent('五杀暴走');

    // Switch to 7天 -> fetches ?days=7
    await user.click(screen.getByTestId('recap-period-7'));
    await waitFor(() => {
      expect(recapDaysRequested).toContain('7');
      expect(within(recapCard).getByTestId('recap-kpi-strip')).toHaveTextContent('120');
    });

    // Export recap card PNG
    await user.click(screen.getByTestId('recap-export-card-btn'));
    await waitFor(() => {
      expect(toDataURLSpy).toHaveBeenCalledWith('image/png');
      expect(anchorClickSpy).toHaveBeenCalled();
    });

    // WS2: JobCard shows engagement stats & toggles 投稿广场 -> 已公开(撤回)
    const stats = await screen.findByTestId('job-engagement-stats');
    expect(stats).toHaveTextContent('42');
    expect(stats).toHaveTextContent('9');

    const pubBtn = screen.getByTestId('toggle-publish-btn');
    expect(pubBtn).toHaveTextContent('投稿广场');
    await user.click(pubBtn);
    await waitFor(() => {
      expect(publishPayloads).toEqual([{ is_public: true }]);
      expect(pubBtn).toHaveTextContent('已公开(撤回)');
    });
  });

  it('WS1 & WS2 Admin: manages promos tab (list/create/disable with string id) and features/unpublishes jobs in AdminJobsTab', async () => {
    expect(PLAN_NAME_TEXT.creator_trial).toBe('创作者体验卡');
    const user = userEvent.setup();
    const featurePayloads: Array<Record<string, unknown>> = [];
    const createdPromoPayloads: Array<Record<string, unknown>> = [];
    const updatedPromoPayloads: Array<Record<string, unknown>> = [];

    const promosState = [
      {
        id: 'prm_launch_1',
        code: 'LAUNCH50',
        reward_kind: 'credits',
        credits_amount: 50,
        trial_days: 0,
        trial_quota: 0,
        max_uses: 100,
        used_count: 12,
        per_user_limit: 1,
        campaign: 'launch',
        status: 'active',
        created_at: '2026-12-20T00:00:00Z',
        updated_at: '2026-12-20T00:00:00Z',
      },
    ];

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = (init?.method || 'GET').toUpperCase();

      if (url === '/api/auth/me') {
        return jsonResponse(
          makeAuthPayload({
            user: {
              user_id: 'u_admin',
              role: 'admin',
              nickname: 'Admin',
              steam32_id: 0,
              referral_code: 'ADMIN1',
              status: 'active',
              created_at: '2026-12-20T00:00:00Z',
              updated_at: '2026-12-20T00:00:00Z',
            },
          }),
        );
      }
      if (url === '/api/admin/overview') {
        return jsonResponse({
          users_total: 10,
          active_subs: 2,
          jobs_total: 1,
          jobs_today: 1,
          jobs_by_status: { done: 1 },
          queue_depth: 0,
          inflight_jobs: 0,
          revenue_fen_total: 0,
          revenue_fen_today: 0,
          paid_orders_total: 0,
          worker_online: true,
          active_workers: 1,
        });
      }
      if (url.startsWith('/api/admin/jobs?')) {
        return jsonResponse({
          total: 1,
          items: [
            {
              job_id: 'job_adm_1',
              user_id: 'u_growth_1',
              match_id: 900001,
              steam32_id: 170896543,
              template_id: 'cinema-combat-16x9',
              status: 'done',
              stage: 'rendered',
              progress: 100,
              priority: 10,
              cost_credits: 0,
              billing_state: 'sub_quota',
              retry_count: 0,
              is_public: true,
              is_featured: false,
              view_count: 50,
              like_count: 8,
              created_at: '2026-12-24T00:00:00Z',
              updated_at: '2026-12-24T01:00:00Z',
            },
          ],
        });
      }
      if (url === '/api/admin/jobs/job_adm_1/feature' && method === 'PATCH') {
        const body = JSON.parse(String(init?.body || '{}')) as {
          is_featured?: boolean;
          is_public?: boolean;
        };
        featurePayloads.push(body);
        return jsonResponse({
          ok: true,
          job_id: 'job_adm_1',
          is_public: body.is_public ?? true,
          is_featured: body.is_featured ?? false,
        });
      }
      if (url.startsWith('/api/admin/promos') && method === 'GET') {
        return jsonResponse({ items: promosState, total: promosState.length });
      }
      if (url === '/api/admin/promos' && method === 'POST') {
        const body = JSON.parse(String(init?.body || '{}')) as Record<string, unknown>;
        createdPromoPayloads.push(body);
        const created = {
          id: 'prm_new_2',
          code: String(body.code || 'NEWCODE'),
          reward_kind: String(body.reward_kind || 'credits'),
          credits_amount: Number(body.credits_amount || 30),
          trial_days: Number(body.trial_days || 0),
          trial_quota: Number(body.trial_quota || 0),
          max_uses: Number(body.max_uses || 100),
          used_count: 0,
          per_user_limit: Number(body.per_user_limit || 1),
          campaign: String(body.campaign || ''),
          status: 'active',
          created_at: '2026-12-24T02:00:00Z',
          updated_at: '2026-12-24T02:00:00Z',
        };
        promosState.unshift(created);
        return jsonResponse({ items: [created] }, 201);
      }
      if (url === '/api/admin/promos/prm_launch_1' && method === 'PATCH') {
        const body = JSON.parse(String(init?.body || '{}')) as { status: string };
        updatedPromoPayloads.push(body);
        promosState.forEach((p) => {
          if (p.id === 'prm_launch_1') p.status = body.status;
        });
        return jsonResponse({ ok: true, promo: promosState.find((p) => p.id === 'prm_launch_1') });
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

    // 1. Admin Jobs tab: Feature & Unpublish
    const featureBtn = await screen.findByTestId('admin-feature-job-job_adm_1');
    expect(featureBtn).toHaveTextContent('精选');
    await user.click(featureBtn);
    await waitFor(() => {
      expect(featurePayloads[0]).toEqual({ is_featured: true, is_public: true });
      expect(featureBtn).toHaveTextContent('取消精选');
    });

    const unpublishBtn = screen.getByTestId('admin-unpublish-job-job_adm_1');
    await user.click(unpublishBtn);
    await waitFor(() => {
      expect(featurePayloads[1]).toEqual({ is_public: false, is_featured: false });
    });

    // 2. Switch to "活动码" tab -> list, create, disable
    await user.click(screen.getByRole('button', { name: /活动码/ }));
    const promosPanel = await screen.findByTestId('admin-promos-panel');
    expect(promosPanel).toHaveTextContent('LAUNCH50');

    await user.type(screen.getByLabelText('活动码'), 'TI2026VIP');
    await user.click(screen.getByTestId('admin-create-promo-btn'));
    await waitFor(() => {
      expect(createdPromoPayloads).toHaveLength(1);
      expect(createdPromoPayloads[0]).toMatchObject({ code: 'TI2026VIP', reward_kind: 'credits' });
      expect(screen.getByTestId('admin-created-promos')).toHaveTextContent('TI2026VIP');
    });

    await user.click(screen.getByTestId('admin-promo-toggle-prm_launch_1'));
    await waitFor(() => {
      expect(updatedPromoPayloads).toEqual([{ status: 'disabled' }]);
    });
  });
});

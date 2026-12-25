import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { HighlightPreviewModal } from '../components/HighlightPreviewModal';
import { AuthProvider } from '../context/AuthContext';
import { Jobs } from '../pages/Jobs';
import { Settings } from '../pages/Settings';
import { Studio } from '../pages/Studio';
import { getCatalog } from '../services/catalog';
import {
  cameraReasonCN,
  clipLabelCN,
  clipTagCN,
  formatKeyEventCN,
} from '../utils/format';

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

const TEMPLATES_PAYLOAD = {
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
};

const AUTHED_USER_PAYLOAD = {
  auth_enabled: true,
  authenticated: true,
  is_guest: false,
  guest_id: '',
  user: {
    user_id: 'u_creator',
    role: 'user',
    nickname: '刀塔主播',
    steam32_id: 170896543,
    referral_code: 'CREATOR1',
    status: 'active',
    created_at: '2026-12-20T00:00:00Z',
    updated_at: '2026-12-20T00:00:00Z',
  },
  balance: 100,
  frozen: 0,
  subscription: {
    subscription_id: 'sub_1',
    user_id: 'u_creator',
    plan_code: 'creator_monthly',
    status: 'active',
    started_at: '2026-12-01T00:00:00Z',
    expires_at: '2027-01-01T00:00:00Z',
    monthly_quota: 50,
    used_quota: 5,
    quota_remaining: 45,
    quota_reset_at: '2027-01-01T00:00:00Z',
  },
  guest_quota: { day: '2026-12-20', used: 0, limit: 2, remaining: 2 },
  features: {
    dev_login_enabled: true,
    wechat_web_enabled: false,
    wechat_mp_enabled: false,
    payment_provider: 'sandbox',
  },
};

afterEach(() => {
  vi.restoreAllMocks();
});

describe('Phase 4 Creator Suite (React Web)', () => {
  it('maps all GA clip types and labels to Chinese consistently via runtime catalog', () => {
    const gaScenes = (getCatalog()?.scenes || []).filter((s) => s.status === 'ga');
    expect(gaScenes.length).toBeGreaterThanOrEqual(20);
    expect(clipLabelCN('buyback_turnaround', 'BUYBACK TURNAROUND')).toBe('买活反杀');
    expect(clipLabelCN('roshan_wipe', 'ROSHAN WIPE')).toBe('肉山团灭');
    expect(clipLabelCN('clutch_kill', 'CLUTCH KILL')).toBe('残血反杀');
    expect(clipLabelCN('skillshot_kill', 'SKILLSHOT KILL')).toBe('预判狙杀');
    expect(clipLabelCN('big_ultimate', 'BIG ULTIMATE')).toBe('完美团控');
    expect(clipLabelCN('clutch_save', 'CLUTCH SAVE')).toBe('极限救人');
    expect(clipLabelCN('clutch_interrupt', 'CLUTCH INTERRUPT')).toBe('极限断大');
    expect(clipLabelCN('tp_countergank', 'TP COUNTERGANK')).toBe('千里支援');
    expect(clipLabelCN('solo_outplay', 'SOLO OUTPLAY')).toBe('以少打多');
    expect(clipLabelCN('burst_delete', 'BURST DELETE')).toBe('瞬间秒杀');
    expect(clipLabelCN('skirmish', 'SKIRMISH')).toBe('连续收割');
    expect(clipLabelCN('rampage')).toBe('五杀暴走');
    expect(clipLabelCN('ultra_kill')).toBe('四杀狂飙');
    expect(clipLabelCN('triple_kill')).toBe('三杀收割');
    expect(clipLabelCN('double_kill')).toBe('双杀斩获');
    expect(clipLabelCN('aegis_snatch')).toBe('极限抢盾');
    expect(clipLabelCN('godlike')).toBe('超越神杀');
    expect(clipLabelCN('teamfight')).toBe('高能团战');
    expect(clipLabelCN('solo_kill', 'HERO KILL')).toBe('精准单杀');
    expect(clipLabelCN('custom', 'CUSTOM CLIP')).toBe('自定义高光');
    expect(clipLabelCN('custom', '河道极限反杀')).toBe('河道极限反杀');
    // SSOT label_cn preference
    expect(clipLabelCN('clutch_interrupt', 'CLUTCH INTERRUPT', '精准打断黑洞')).toBe('精准打断黑洞');
  });

  it('supports highlight preview selection with clip_source="preview", dual-export batch, presets CRUD, and watch alerts in Studio', async () => {
    const user = userEvent.setup();
    const createJobCalls: Array<Record<string, unknown>> = [];
    const batchCreateCalls: Array<Record<string, unknown>> = [];
    const batchEstimateCalls: Array<Record<string, unknown>> = [];
    const createPresetCalls: Array<Record<string, unknown>> = [];
    const deletedPresetIds: string[] = [];
    const dismissedAlertIds: number[] = [];

    const presetsState = [
      {
        preset_id: 'pr_dual_1',
        user_id: 'u_creator',
        name: 'B站+抖音双出常用',
        template_ids: ['esports-clean-16x9', 'douyin-headline-9x16'],
        quality: 'high',
        bgm: 'edm',
        watermark: false,
        custom_tag: '抖音@刀塔老哥',
        is_default: false,
        created_at: '2026-12-20T01:00:00Z',
        updated_at: '2026-12-20T01:00:00Z',
      },
    ];

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = (init?.method || 'GET').toUpperCase();

      if (url === '/api/auth/me') return jsonResponse(AUTHED_USER_PAYLOAD);
      if (url === '/api/templates') return jsonResponse(TEMPLATES_PAYLOAD);
      if (url === '/api/billing/plans') {
        return jsonResponse({ plans: [], pricing: { premium_template_ids: ['douyin-headline-9x16'] } });
      }
      if (url.startsWith('/api/jobs?')) return jsonResponse([]);
      if (url === '/api/billing/estimate' && method === 'POST') {
        return jsonResponse({
          allowed: true,
          plan_used: 'creator_sub',
          billing_mode: 'sub_quota',
          priority: 10,
          cost_credits: 0,
          effective_quality: 'high',
          effective_watermark: false,
          has_master_tape: false,
          breakdown: [{ code: 'base', label: '月卡免扣', credits: 0 }],
          available_credits: 100,
          sub_quota_remaining: 45,
        });
      }

      if (url === '/api/me/presets' && method === 'GET') {
        return jsonResponse({ items: presetsState, max_presets: 10 });
      }
      if (url === '/api/me/presets' && method === 'POST') {
        const body = JSON.parse(String(init?.body || '{}')) as Record<string, unknown>;
        createPresetCalls.push(body);
        return jsonResponse(
          {
            preset_id: 'pr_new_2',
            user_id: 'u_creator',
            name: body.name,
            template_ids: body.template_ids,
            quality: body.quality || 'social',
            bgm: body.bgm || '',
            watermark: body.watermark ?? null,
            custom_tag: body.custom_tag || '',
            is_default: Boolean(body.is_default),
            created_at: '2026-12-20T02:00:00Z',
            updated_at: '2026-12-20T02:00:00Z',
          },
          201,
        );
      }
      if (url.startsWith('/api/me/presets/') && method === 'DELETE') {
        const id = url.split('/').pop() || '';
        deletedPresetIds.push(id);
        return jsonResponse({ ok: true, preset_id: id });
      }

      if (url === '/api/me/watch' && method === 'GET') {
        return jsonResponse({
          watch: {
            user_id: 'u_creator',
            steam32_id: 170896543,
            enabled: true,
            min_kills: 10,
            notify_wechat: false,
            last_seen_match_id: 8123456789,
            last_checked_at: '2026-12-20T03:00:00Z',
            created_at: '2026-12-20T00:00:00Z',
            updated_at: '2026-12-20T03:00:00Z',
          },
          eligible: true,
          unread_count: 1,
          watcher_enabled: true,
        });
      }
      if (url === '/api/me/watch' && method === 'PUT') {
        const body = JSON.parse(String(init?.body || '{}')) as Record<string, unknown>;
        return jsonResponse({
          ok: true,
          eligible: true,
          watch: {
            user_id: 'u_creator',
            steam32_id: body.steam32_id,
            enabled: Boolean(body.enabled),
            min_kills: body.min_kills ?? 10,
            notify_wechat: false,
            last_seen_match_id: 0,
            last_checked_at: 0,
            created_at: '2026-12-20T00:00:00Z',
            updated_at: '2026-12-20T03:05:00Z',
          },
        });
      }
      if (url.startsWith('/api/me/watch/alerts') && method === 'GET') {
        return jsonResponse({
          unread_count: 1,
          items: [
            {
              alert_id: 77,
              user_id: 'u_creator',
              match_id: 8123456789,
              steam32_id: 170896543,
              hero_cn: '影魔',
              kills: 18,
              deaths: 2,
              assists: 9,
              win: true,
              reason: '单场 18 杀高光对局',
              status: 'unread',
              created_at: '2026-12-20T03:00:00Z',
            },
          ],
        });
      }
      if (url === '/api/me/watch/alerts/77/dismiss' && method === 'POST') {
        dismissedAlertIds.push(77);
        return jsonResponse({ ok: true, alert_id: 77 });
      }
      if (url === '/api/me/watch/check-now' && method === 'POST') {
        return jsonResponse({
          ok: true,
          checked_matches: 15,
          new_alerts: [
            {
              alert_id: 88,
              user_id: 'u_creator',
              match_id: 8123456999,
              steam32_id: 170896543,
              hero_cn: '祈求者',
              kills: 16,
              deaths: 1,
              assists: 12,
              win: true,
              reason: '超高 KDA 胜局 (16/1/12)',
              status: 'unread',
              created_at: '2026-12-20T03:10:00Z',
            },
          ],
          unread_count: 1,
        });
      }

      if (url === '/api/matches/8123456789/preview' && method === 'POST') {
        return jsonResponse({
          match_id: 8123456789,
          steam32_id: 170896543,
          hero_name: 'npc_dota_hero_nevermore',
          hero_cn: '影魔',
          kills: 18,
          deaths: 2,
          assists: 9,
          win: true,
          match_duration_sec: 2415.5,
          has_master_tape: true,
          cached: true,
          clips: [
            {
              id: 'clip-1',
              type: 'buyback_turnaround',
              label: 'BUYBACK TURNAROUND',
              label_cn: '买活反杀',
              start_tick: 45200,
              end_tick: 46300,
              start_sec: 1205,
              end_sec: 1241.5,
              score: 65,
              key_events: [{ sec: 1215, type: 'kill', target: 'npc_dota_hero_lion' }],
            },
            {
              id: 'clip-2',
              type: 'roshan_wipe',
              label: 'ROSHAN WIPE',
              label_cn: '肉山团灭',
              start_tick: 60000,
              end_tick: 61200,
              start_sec: 1800,
              end_sec: 1840,
              score: 70,
            },
          ],
        });
      }

      if (url === '/api/jobs' && method === 'POST') {
        const body = JSON.parse(String(init?.body || '{}')) as Record<string, unknown>;
        createJobCalls.push(body);
        return jsonResponse({
          job_id: 'job_preview_single',
          status: 'analyzing',
          template_id: body.template_id,
          cost_credits: 0,
        });
      }

      if (url === '/api/jobs/batch/estimate' && method === 'POST') {
        const body = JSON.parse(String(init?.body || '{}')) as Record<string, unknown>;
        batchEstimateCalls.push(body);
        return jsonResponse({
          allowed: true,
          denial_code: '',
          denial_message: '',
          total_cost_credits: 13,
          available_credits: 100,
          sub_quota_used: 0,
          sub_quota_remaining: 45,
          items: [
            {
              template_id: 'esports-clean-16x9',
              decision: {
                allowed: true,
                plan_used: 'credits',
                billing_mode: 'credits',
                priority: 5,
                cost_credits: 10,
                effective_quality: 'high',
                effective_watermark: false,
                has_master_tape: false,
                breakdown: [],
                available_credits: 100,
                sub_quota_remaining: 45,
              },
            },
            {
              template_id: 'douyin-headline-9x16',
              decision: {
                allowed: true,
                plan_used: 'credits',
                billing_mode: 'credits',
                priority: 5,
                cost_credits: 3,
                effective_quality: 'high',
                effective_watermark: false,
                has_master_tape: true,
                breakdown: [],
                available_credits: 90,
                sub_quota_remaining: 45,
              },
            },
          ],
        });
      }

      if (url === '/api/jobs/batch' && method === 'POST') {
        const body = JSON.parse(String(init?.body || '{}')) as Record<string, unknown>;
        batchCreateCalls.push(body);
        return jsonResponse({
          batch_id: 'b_9f1a2b3c4d5e6f70',
          total_cost_credits: 13,
          jobs: [
            {
              job_id: 'job_batch_1',
              batch_id: 'b_9f1a2b3c4d5e6f70',
              status: 'analyzing',
              template_id: 'esports-clean-16x9',
              cost_credits: 10,
            },
            {
              job_id: 'job_batch_2',
              batch_id: 'b_9f1a2b3c4d5e6f70',
              status: 'analyzing',
              template_id: 'douyin-headline-9x16',
              cost_credits: 3,
            },
          ],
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

    // 1. 未读高光提醒横幅渲染 + 预览选片提交 (single mode with clip_source='preview')
    const alertBanner = await screen.findByTestId('watch-alerts-banner');
    expect(alertBanner).toHaveTextContent('影魔');
    expect(alertBanner).toHaveTextContent('单场 18 杀高光对局');

    await user.click(within(alertBanner).getByRole('button', { name: '预览选片' }));
    const previewModal = await screen.findByTestId('highlight-preview-modal');
    expect(within(previewModal).getByTestId('preview-master-badge')).toBeInTheDocument();
    expect(within(previewModal).getByTestId('preview-cached-badge')).toBeInTheDocument();
    expect(previewModal).toHaveTextContent('买活反杀');
    expect(previewModal).toHaveTextContent('肉山团灭');

    // 取消勾选第 2 段并微调第 1 段起止时间（MM:SS 格式）
    await user.click(within(previewModal).getByLabelText('选择片段 肉山团灭'));
    const startInput = within(previewModal).getByLabelText('clip-1 开始时间') as HTMLInputElement;
    expect(startInput.value).toBe('20:05');
    fireEvent.change(startInput, { target: { value: '20:00' } });

    await user.click(within(previewModal).getByRole('button', { name: /按所选片段出片/ }));
    await waitFor(() => {
      expect(createJobCalls).toHaveLength(1);
    });
    expect(createJobCalls[0].clip_source).toBe('preview');
    expect(createJobCalls[0].custom_clips).toEqual([
      {
        start_sec: 1200,
        end_sec: 1241.5,
        label: 'BUYBACK TURNAROUND',
        type: 'buyback_turnaround',
      },
    ]);

    // 2. 应用创作者预设 -> 自动开启横竖屏双出并调用 /api/jobs/batch/estimate
    const presetsBar = screen.getByTestId('presets-bar');
    await user.click(within(presetsBar).getByText(/B站\+抖音双出常用/));
    await waitFor(() => {
      expect(screen.getByTestId('batch-cost-preview-bar')).toHaveTextContent('双出总计消耗 13 积分');
      expect(screen.getByTestId('batch-cost-preview-bar')).toHaveTextContent('母带复用价');
    });
    expect(batchEstimateCalls.length).toBeGreaterThanOrEqual(1);

    // 3. 在双出模式下从提醒一键出片 -> 调用 POST /api/jobs/batch
    await user.click(within(screen.getByTestId('watch-alerts-banner')).getByRole('button', { name: '双出出片' }));
    await waitFor(() => {
      expect(batchCreateCalls).toHaveLength(1);
    });
    expect(batchCreateCalls[0].template_ids).toEqual(['esports-clean-16x9', 'douyin-headline-9x16']);

    // 4. 保存新预设 + 删除旧预设
    await user.click(within(presetsBar).getByRole('button', { name: '+ 保存当前为预设' }));
    await user.type(within(presetsBar).getByLabelText('预设名称'), '我的测试预设');
    await user.click(within(presetsBar).getByRole('button', { name: '保存预设' }));
    await waitFor(() => {
      expect(createPresetCalls).toHaveLength(1);
      expect(presetsBar).toHaveTextContent('我的测试预设');
    });

    await user.click(within(presetsBar).getByLabelText('删除预设 B站+抖音双出常用'));
    await waitFor(() => {
      expect(deletedPresetIds).toContain('pr_dual_1');
    });

    // 5. 忽略提醒；监测设置卡片已迁移至 Settings 页，不再出现在创作台
    await user.click(within(screen.getByTestId('watch-alerts-banner')).getByRole('button', { name: '忽略' }));
    await waitFor(() => {
      expect(dismissedAlertIds).toContain(77);
    });
    expect(screen.queryByTestId('watch-control-card')).not.toBeInTheDocument();
  });

  it('hosts auto-watch settings in Settings page and enforces Steam32 binding before enabling', async () => {
    const user = userEvent.setup();
    const watchPutCalls: Array<Record<string, unknown>> = [];
    let checkNowCalled = false;
    let boundSteam32 = 0;

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = (init?.method || 'GET').toUpperCase();

      if (url === '/api/auth/me') {
        return jsonResponse({
          ...AUTHED_USER_PAYLOAD,
          user: { ...AUTHED_USER_PAYLOAD.user, steam32_id: boundSteam32 },
        });
      }
      if (url === '/api/me/watch' && method === 'GET') {
        return jsonResponse({
          watch:
            boundSteam32 > 0
              ? {
                  user_id: 'u_creator',
                  steam32_id: boundSteam32,
                  enabled: true,
                  min_kills: 10,
                  notify_wechat: false,
                  last_seen_match_id: 0,
                  last_checked_at: '',
                  created_at: '2026-12-20T00:00:00Z',
                  updated_at: '2026-12-20T03:00:00Z',
                }
              : null,
          eligible: true,
          unread_count: 0,
          watcher_enabled: true,
          bound_steam32_id: boundSteam32,
        });
      }
      if (url.startsWith('/api/me/watch/alerts') && method === 'GET') {
        return jsonResponse({ unread_count: 0, items: [] });
      }
      if (url === '/api/me/watch' && method === 'PUT') {
        const body = JSON.parse(String(init?.body || '{}')) as Record<string, unknown>;
        watchPutCalls.push(body);
        return jsonResponse({
          ok: true,
          eligible: true,
          watch: {
            user_id: 'u_creator',
            steam32_id: body.steam32_id,
            enabled: Boolean(body.enabled),
            min_kills: body.min_kills ?? 10,
            notify_wechat: false,
            last_seen_match_id: 0,
            last_checked_at: '',
            created_at: '2026-12-20T00:00:00Z',
            updated_at: '2026-12-20T03:05:00Z',
          },
        });
      }
      if (url === '/api/me/watch/check-now' && method === 'POST') {
        checkNowCalled = true;
        return jsonResponse({
          ok: true,
          checked_matches: 15,
          new_alerts: [
            {
              alert_id: 88,
              user_id: 'u_creator',
              match_id: 8123456999,
              steam32_id: boundSteam32,
              hero_cn: '祈求者',
              kills: 16,
              deaths: 1,
              assists: 12,
              win: true,
              reason: '超高 KDA 胜局 (16/1/12)',
              status: 'unread',
              created_at: '2026-12-20T03:10:00Z',
            },
          ],
          unread_count: 1,
        });
      }
      return jsonResponse({});
    });

    // 1. 未绑定 Steam32 时，设置页明确拦截并展示「立即绑定 Steam32 ID」入口
    const { unmount } = render(
      <MemoryRouter initialEntries={['/settings']}>
        <AuthProvider>
          <Settings />
        </AuthProvider>
      </MemoryRouter>,
    );

    const bindGate = await screen.findByTestId('watch-steam-bind-required');
    expect(bindGate).toHaveTextContent('请先绑定 Dota 2 好友代码（Steam32 ID）');
    expect(screen.queryByRole('button', { name: '保存监测设置' })).not.toBeInTheDocument();
    unmount();

    // 2. 绑定 Steam32 后，可正常保存监测设置并点击立即检测
    boundSteam32 = 170896543;
    render(
      <MemoryRouter initialEntries={['/settings']}>
        <AuthProvider>
          <Settings />
        </AuthProvider>
      </MemoryRouter>,
    );

    const watchCard = await screen.findByTestId('watch-control-card');
    expect(screen.queryByTestId('watch-steam-bind-required')).not.toBeInTheDocument();
    await user.click(within(watchCard).getByRole('button', { name: '立即检测' }));
    await waitFor(() => {
      expect(checkNowCalled).toBe(true);
      expect(screen.getByTestId('settings-notice')).toHaveTextContent('发现 1 条新高光对局提醒');
    });

    await user.click(within(watchCard).getByRole('button', { name: '保存监测设置' }));
    await waitFor(() => {
      expect(watchPutCalls).toHaveLength(1);
      expect(watchPutCalls[0].steam32_id).toBe(170896543);
    });
  });

  it('displays batch badge, opens PublishKitModal with cover fallback, 3-platform copy tabs, and JianYing monthly-pass CTA vs download', async () => {
    const user = userEvent.setup();
    const writeTextMock = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, 'clipboard', {
      value: { writeText: writeTextMock },
      configurable: true,
    });

    let jianyingEligible = false;

    const batchJob = {
      job_id: 'job_kit_1',
      batch_id: 'b_a1b2c3d4e5f60000',
      match_id: 8123456789,
      steam32_id: 170896543,
      template_id: 'esports-clean-16x9',
      priority: 5,
      queue_position: 0,
      status: 'done',
      stage: 'rendered',
      progress: 100,
      video_url: '/api/jobs/job_kit_1/video',
      poster_url: '/api/jobs/job_kit_1/poster',
      cover_url: '/api/jobs/job_kit_1/cover',
      share_token: 'tok_kit',
      highlights: {
        match_id: 8123456789,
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
        clips: [
          {
            id: 'clip-1',
            type: 'clutch_kill',
            label: 'CLUTCH KILL',
            start_tick: 100,
            end_tick: 400,
            start_sec: 10,
            end_sec: 20,
            score: 55,
          },
        ],
      },
      created_at: '2026-12-20T01:00:00Z',
      updated_at: '2026-12-20T01:05:00Z',
    };

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/auth/me') return jsonResponse(AUTHED_USER_PAYLOAD);
      if (url === '/api/templates') return jsonResponse(TEMPLATES_PAYLOAD);
      if (url.startsWith('/api/jobs?')) return jsonResponse([batchJob]);
      if (url.startsWith('/api/jobs/job_kit_1/publish-kit')) {
        return jsonResponse({
          job_id: 'job_kit_1',
          match_id: 8123456789,
          hero_cn: '影魔',
          kda: '18/2/9',
          top_highlight_cn: '残血反杀',
          cover_url: '/api/jobs/job_kit_1/cover?t=tok_kit',
          poster_url: '/api/jobs/job_kit_1/poster?t=tok_kit',
          share_url: 'https://dotamoment.example.com/share/job_kit_1?t=tok_kit',
          jianying_eligible: jianyingEligible,
          jianying_draft_url: '/api/jobs/job_kit_1/jianying-draft',
          platforms: {
            douyin: {
              platform: 'douyin',
              platform_name: '抖音',
              title: '影魔18杀残血反杀！对手直接破防',
              description: '抖音高燃实录',
              hashtags: ['#Dota2', '#影魔', '#残血反杀'],
              full_text: '影魔18杀残血反杀！对手直接破防\n\n抖音高燃实录\n\n#Dota2 #影魔 #残血反杀',
            },
            bilibili: {
              platform: 'bilibili',
              platform_name: 'B站',
              title: '【Dota2高光】影魔 18/2/9 残血反杀名场面',
              description: '00:10 残血反杀',
              hashtags: ['Dota2', '影魔'],
              full_text: '【Dota2高光】影魔 18/2/9 残血反杀名场面\n\n00:10 残血反杀',
            },
            wechat: {
              platform: 'wechat',
              platform_name: '微信视频号 / 开黑群',
              title: '兄弟们看我这把影魔残血反杀！',
              description: '战绩 18/2/9',
              hashtags: ['#Dota2', '#开黑高光'],
              full_text: '兄弟们看我这把影魔残血反杀！\n\n战绩 18/2/9',
            },
          },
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

    // 校验批次徽章与中文高光标签
    expect(await screen.findByTestId('batch-badge')).toHaveTextContent('批次 #a1b2c3d4');
    expect(screen.getByText('残血反杀')).toBeInTheDocument();

    // 打开 PublishKitModal（非月卡状态 -> 显示去开通月卡 CTA）
    await user.click(screen.getByTestId('open-publish-kit-btn'));
    const modal = await screen.findByTestId('publish-kit-modal');
    expect(within(modal).getByTestId('jianying-vip-badge')).toBeInTheDocument();
    expect(within(modal).getByTestId('jianying-upgrade-cta')).toHaveTextContent('去开通月卡');

    // 验证封面图加载失败自动降级 poster_url
    const coverImg = within(modal).getByAltText('影魔封面预览') as HTMLImageElement;
    expect(coverImg.getAttribute('src')).toBe('/api/jobs/job_kit_1/cover?t=tok_kit');
    fireEvent.error(coverImg);
    expect(coverImg.getAttribute('src')).toBe('/api/jobs/job_kit_1/poster?t=tok_kit');

    // 切换 B站 Tab 并一键复制整套文案
    await user.click(within(modal).getByRole('tab', { name: 'B站' }));
    expect(within(modal).getByTestId('kit-copy-bilibili')).toHaveTextContent('00:10 残血反杀');
    await user.click(within(modal).getByRole('button', { name: '一键复制整套文案' }));
    await waitFor(() => {
      expect(writeTextMock).toHaveBeenCalledWith(expect.stringContaining('【Dota2高光】影魔 18/2/9'));
    });

    // 关闭弹窗，切换 jianying_eligible=true 重开 -> 验证完整/轻量模式切换与下载目标 URL
    await user.click(within(modal).getByLabelText('关闭发布套件弹窗'));
    jianyingEligible = true;
    await user.click(screen.getByTestId('open-publish-kit-btn'));
    const modalEligible = await screen.findByTestId('publish-kit-modal');
    const dlBtn = await within(modalEligible).findByTestId('jianying-download-link');
    expect(dlBtn.getAttribute('data-draft-url')).toBe('/api/jobs/job_kit_1/jianying-draft?mode=full');

    await user.click(within(modalEligible).getByLabelText('仅工程时间轴（轻量）'));
    expect(dlBtn.getAttribute('data-draft-url')).toBe('/api/jobs/job_kit_1/jianying-draft?mode=meta');
  });

  it('renders rich preview summaries, translated tags, Chinese key events with climax highlight, camera tooltip, and preserves clip metadata on submit', async () => {
    const user = userEvent.setup();
    const onSubmitSelected = vi.fn().mockResolvedValue(undefined);

    // Unit checks on tag & event translators
    expect(clipTagCN('first_blood')).toBe('一血');
    expect(clipTagCN('blink_read')).toBe('预判位移');
    expect(clipTagCN('fog_blind')).toBe('迷雾盲杀');
    expect(clipTagCN('long_range')).toBe('超远狙杀');
    expect(clipTagCN('underleveled')).toBe('越级反杀');
    expect(clipTagCN('skirmish')).toBe('连续收割');
    expect(clipTagCN('skillshot')).toBeNull();
    expect(clipTagCN('multikill')).toBeNull();
    expect(clipTagCN('solo_kill')).toBeNull();
    expect(clipTagCN('roshan_wipe', '肉山团灭')).toBeNull();

    expect(
      formatKeyEventCN({ sec: 120, type: 'kill', target: 'npc_dota_hero_lion', desc: '超远天火狙杀莱恩' }),
    ).toBe('超远天火狙杀莱恩');
    expect(formatKeyEventCN({ sec: 120, type: 'kill', target: 'npc_dota_hero_lion' })).toBe('击杀莱恩');
    expect(formatKeyEventCN({ sec: 125, type: 'low_hp' })).toBe('残血');
    expect(cameraReasonCN('rule:skillshot_long_range')).toBe('超远/预判狙杀自动切换第一视角');
    expect(cameraReasonCN('rule:skillshot_long_range', 'player_view')).toBe('超远/预判狙杀自动切换第一视角');
    expect(cameraReasonCN('rule:skillshot_long_range', 'hero_chase')).toBe('超远/预判狙杀英雄追踪视角');
    expect(cameraReasonCN('rule:skillshot_long_range', 'hero_chase')).not.toContain('第一视角');
    expect(cameraReasonCN('', 'hero_chase')).toBe('默认英雄追踪视角');
    expect(cameraReasonCN('rule:tp_countergank', 'hero_chase')).toBe('千里支援英雄追踪视角');

    render(
      <HighlightPreviewModal
        open
        matchId={9096739298}
        steam32Id={172287252}
        loading={false}
        error=""
        dualExport={false}
        submitting={false}
        onClose={vi.fn()}
        onRefresh={vi.fn()}
        onSubmitSelected={onSubmitSelected}
        preview={{
          match_id: 9096739298,
          steam32_id: 172287252,
          hero_name: 'npc_dota_hero_invoker',
          hero_cn: '祈求者',
          kills: 13,
          deaths: 6,
          assists: 14,
          win: true,
          match_duration_sec: 2300,
          has_master_tape: false,
          cached: false,
          clips: [
            {
              id: 'clip-1',
              type: 'skillshot_kill',
              label: 'SKILLSHOT KILL',
              label_cn: '预判狙杀',
              start_tick: 1000,
              end_tick: 1500,
              start_sec: 300,
              end_sec: 318,
              score: 78,
              summary: '超远天火盲视野预判击杀莱恩，精准拿下全场一血',
              tags: ['first_blood', 'long_range', 'fog_blind', 'blink_read', 'skillshot', 'mid_range'],
              camera: {
                mode: 'player_view',
                reason: 'rule:skillshot_long_range',
              },
              key_events: [
                { sec: 305, type: 'cast', role: 'setup', desc: '视野外预判施放阳炎冲击' },
                { sec: 309, type: 'kill', role: 'climax', target: 'npc_dota_hero_lion', desc: '天火精准击杀莱恩' },
              ],
            },
            {
              id: 'clip-2',
              type: 'skirmish',
              label: 'SKIRMISH',
              label_cn: '连续收割',
              start_tick: 4000,
              end_tick: 4700,
              start_sec: 900,
              end_sec: 924,
              score: 64,
              // Legacy cached preview without summary & without ev.desc
              tags: ['skirmish', 'underleveled', 'multikill'],
              key_events: [{ sec: 908, type: 'kill', role: 'climax', target: 'npc_dota_hero_nevermore' }],
            },
          ],
        }}
      />,
    );

    // 1. Summary blocks (backend summary + synthesized legacy fallback)
    expect(screen.getByTestId('preview-clip-summary-clip-1')).toHaveTextContent(
      '超远天火盲视野预判击杀莱恩，精准拿下全场一血',
    );
    expect(screen.getByTestId('preview-clip-summary-clip-2')).toHaveTextContent('越级反杀：击杀影魔');

    // 2. Tags: noisy internal tags filtered, max 4 unique tags, duplicates of labelCn skipped
    const tags1 = screen.getByTestId('preview-clip-tags-clip-1');
    expect(tags1).toHaveTextContent('一血');
    expect(tags1).toHaveTextContent('超远狙杀');
    expect(tags1).toHaveTextContent('迷雾盲杀');
    expect(tags1).toHaveTextContent('预判位移');
    expect(tags1).not.toHaveTextContent('skillshot');
    expect(tags1).not.toHaveTextContent('远距命中'); // capped at 4

    const tags2 = screen.getByTestId('preview-clip-tags-clip-2');
    expect(tags2).toHaveTextContent('越级反杀');
    expect(tags2).not.toHaveTextContent('连续收割'); // duplicate of main labelCn
    expect(tags2).not.toHaveTextContent('multikill');

    // 3. Key events use Chinese desc/fallback (never raw "kill") and climax is styled
    const clip1Card = screen.getByTestId('preview-clip-clip-1');
    expect(clip1Card).toHaveTextContent('5:05 视野外预判施放阳炎冲击');
    expect(clip1Card).toHaveTextContent('5:09 天火精准击杀莱恩');
    const climaxChip = within(clip1Card).getByText('天火精准击杀莱恩').closest('span.preview-event-chip');
    expect(climaxChip).toHaveClass('climax');

    const clip2Card = screen.getByTestId('preview-clip-clip-2');
    expect(clip2Card).toHaveTextContent('15:08 击杀影魔');
    expect(clip2Card.textContent).not.toMatch(/15:08\s+kill\b/i);

    // 4. Camera tooltip & timeline segment tooltip include summary
    expect(screen.getByTestId('preview-camera-clip-1')).toHaveAttribute(
      'title',
      '超远/预判狙杀自动切换第一视角',
    );
    const tlButtons = screen
      .getByTestId('highlight-preview-modal')
      .querySelectorAll('button[title*="超远天火盲视野预判击杀莱恩"]');
    expect(tlButtons.length).toBe(1);

    // 5. Submit preserves type, tags, camera, summary on CustomClipReq
    await user.click(screen.getByRole('button', { name: /按所选片段出片/ }));
    await waitFor(() => {
      expect(onSubmitSelected).toHaveBeenCalledTimes(1);
    });
    expect(onSubmitSelected).toHaveBeenCalledWith([
      {
        start_sec: 300,
        end_sec: 318,
        label: 'SKILLSHOT KILL',
        type: 'skillshot_kill',
        tags: ['first_blood', 'long_range', 'fog_blind', 'blink_read', 'skillshot', 'mid_range'],
        camera: { mode: 'player_view', reason: 'rule:skillshot_long_range' },
        summary: '超远天火盲视野预判击杀莱恩，精准拿下全场一血',
      },
      {
        start_sec: 900,
        end_sec: 924,
        label: 'SKIRMISH',
        type: 'skirmish',
        tags: ['skirmish', 'underleveled', 'multikill'],
      },
    ]);
  });

  it('hides player_view badge when camera mode is hero_chase with rule:skillshot_long_range and shows badge only for explicit player_view', async () => {
    const user = userEvent.setup();
    const onSubmitSelected = vi.fn().mockResolvedValue(undefined);

    render(
      <HighlightPreviewModal
        open
        matchId={9096739299}
        steam32Id={172287252}
        loading={false}
        error=""
        dualExport={false}
        submitting={false}
        onClose={vi.fn()}
        onRefresh={vi.fn()}
        onSubmitSelected={onSubmitSelected}
        preview={{
          match_id: 9096739299,
          steam32_id: 172287252,
          hero_name: 'npc_dota_hero_invoker',
          hero_cn: '祈求者',
          kills: 15,
          deaths: 3,
          assists: 11,
          win: true,
          match_duration_sec: 2200,
          has_master_tape: false,
          cached: true,
          clips: [
            {
              id: 'clip-chase',
              type: 'skillshot_kill',
              label: 'SKILLSHOT KILL',
              label_cn: '预判狙杀',
              start_tick: 1000,
              end_tick: 1500,
              start_sec: 300,
              end_sec: 318,
              score: 80,
              summary: '超远天火盲视野击杀莱恩',
              tags: ['long_range', 'fog_blind'],
              camera: {
                mode: 'hero_chase',
                reason: 'rule:skillshot_long_range',
              },
            },
            {
              id: 'clip-pv',
              type: 'skillshot_kill',
              label: 'SKILLSHOT KILL',
              label_cn: '预判狙杀',
              start_tick: 2000,
              end_tick: 2500,
              start_sec: 600,
              end_sec: 618,
              score: 82,
              summary: '超远天火盲视野击杀影魔',
              tags: ['long_range'],
              camera: {
                mode: 'player_view',
                reason: 'rule:skillshot_long_range',
              },
            },
          ],
        }}
      />,
    );

    // hero_chase + rule:skillshot_long_range 不展示“第一视角”徽标
    const chaseCard = screen.getByTestId('preview-clip-clip-chase');
    expect(within(chaseCard).queryByTestId('preview-camera-clip-chase')).not.toBeInTheDocument();
    expect(chaseCard).not.toHaveTextContent('第一视角');

    // 显式 player_view 时正常展示“第一视角”徽标与提示
    const pvCard = screen.getByTestId('preview-clip-clip-pv');
    const pvBadge = within(pvCard).getByTestId('preview-camera-clip-pv');
    expect(pvBadge).toHaveTextContent('第一视角');
    expect(pvBadge).toHaveAttribute('title', '超远/预判狙杀自动切换第一视角');

    // 提交时原样回传各片段 camera，无硬编码 player_view
    await user.click(screen.getByRole('button', { name: /按所选片段出片/ }));
    await waitFor(() => {
      expect(onSubmitSelected).toHaveBeenCalledTimes(1);
    });
    expect(onSubmitSelected).toHaveBeenCalledWith([
      {
        start_sec: 300,
        end_sec: 318,
        label: 'SKILLSHOT KILL',
        type: 'skillshot_kill',
        tags: ['long_range', 'fog_blind'],
        camera: { mode: 'hero_chase', reason: 'rule:skillshot_long_range' },
        summary: '超远天火盲视野击杀莱恩',
      },
      {
        start_sec: 600,
        end_sec: 618,
        label: 'SKILLSHOT KILL',
        type: 'skillshot_kill',
        tags: ['long_range'],
        camera: { mode: 'player_view', reason: 'rule:skillshot_long_range' },
        summary: '超远天火盲视野击杀影魔',
      },
    ]);
  });
});

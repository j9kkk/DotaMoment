import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { HighlightPreviewModal } from '../components/HighlightPreviewModal';
import { JobCard } from '../components/JobCard';
import { AuthProvider } from '../context/AuthContext';
import { Studio } from '../pages/Studio';
import type { CreatorPreset, Job, Template } from '../types/api';
import { clipLabelCN, clipTagCN } from '../utils/format';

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
    description: '16:9 电影级高燃战斗混剪',
    aspect: '16:9',
    width: 1920,
    height: 1080,
    fps: 60,
    is_default: true,
    editing_mode: 'cinema_montage',
    is_montage: true,
    callout_enabled: true,
  },
  {
    id: 'pro-cast-16x9',
    name: '赛事纯享解说 (16:9)',
    description: '16:9 赛事解说纯享版',
    aspect: '16:9',
    width: 1920,
    height: 1080,
    fps: 60,
    is_default: false,
    editing_mode: 'cinema_montage',
    is_montage: true,
    callout_enabled: true,
  },
];

const AUTHED_PAYLOAD = {
  auth_enabled: true,
  authenticated: true,
  is_guest: false,
  guest_id: '',
  user: {
    user_id: 'u_stage_b',
    nickname: '解说创作者',
    role: 'user',
    steam32_id: 170896543,
    referral_code: 'STAGEB',
    status: 'active',
    created_at: '2026-12-24T00:00:00Z',
    updated_at: '2026-12-24T00:00:00Z',
  },
  balance: 100,
  frozen: 0,
  subscription: null,
  guest_quota: { day: '2026-12-24', used: 0, limit: 2, remaining: 2 },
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

describe('Stage B (v0.6-creative) Web features', () => {
  it('prefers SSOT clip.label_cn over local lookup and renders clutch_interrupt / tp_countergank / counterplay tags in HighlightPreviewModal & JobCard', () => {
    expect(clipLabelCN('clutch_interrupt', 'CLUTCH INTERRUPT')).toBe('极限断大');
    expect(clipLabelCN('tp_countergank', 'TP COUNTERGANK')).toBe('千里支援');
    expect(clipLabelCN('clutch_interrupt', 'CLUTCH INTERRUPT', '瞬断黑洞')).toBe('瞬断黑洞');
    expect(clipLabelCN('unseen_future_type', 'FUTURE', '未来高光')).toBe('未来高光');
    expect(clipTagCN('spell_reflect')).toBe('法术反制');
    expect(clipTagCN('highground_fight')).toBe('高地攻防');

    render(
      <HighlightPreviewModal
        open
        matchId={9096739299}
        steam32Id={170896543}
        loading={false}
        error=""
        dualExport={false}
        submitting={false}
        onClose={vi.fn()}
        onRefresh={vi.fn()}
        onSubmitSelected={vi.fn().mockResolvedValue(undefined)}
        preview={{
          match_id: 9096739299,
          steam32_id: 170896543,
          hero_name: 'npc_dota_hero_rubick',
          hero_cn: '拉比克',
          kills: 10,
          deaths: 3,
          assists: 22,
          win: true,
          match_duration_sec: 2400,
          has_master_tape: false,
          cached: false,
          clips: [
            {
              id: 'clip-int',
              type: 'clutch_interrupt',
              label: 'CLUTCH INTERRUPT',
              label_cn: '',
              start_tick: 3000,
              end_tick: 3600,
              start_sec: 800,
              end_sec: 816,
              score: 74,
              summary: '关键秒断谜团黑洞并反杀',
              tags: ['spell_reflect', 'highground_fight'],
            },
            {
              id: 'clip-tp',
              type: 'tp_countergank',
              label: 'TP COUNTERGANK',
              label_cn: '',
              start_tick: 5000,
              end_tick: 5600,
              start_sec: 1200,
              end_sec: 1218,
              score: 68,
              summary: 'TP 落地救下残血队友反斩双杀',
              tags: ['tp_countergank', 'clutch_interrupt'],
            },
            {
              id: 'clip-ssot',
              type: 'solo_kill',
              label: 'HERO KILL',
              label_cn: '服务端直出绝杀',
              start_tick: 7000,
              end_tick: 7500,
              start_sec: 1600,
              end_sec: 1615,
              score: 70,
              summary: 'SSOT 标签优先展示',
            },
          ],
        }}
      />,
    );

    expect(screen.getByTestId('preview-clip-clip-int')).toHaveTextContent('极限断大');
    expect(screen.getByTestId('preview-clip-clip-tp')).toHaveTextContent('千里支援');
    expect(screen.getByTestId('preview-clip-clip-ssot')).toHaveTextContent('服务端直出绝杀');

    const tagsInt = screen.getByTestId('preview-clip-tags-clip-int');
    const spellReflectPill = within(tagsInt).getByText('法术反制');
    const highgroundPill = within(tagsInt).getByText('高地攻防');
    expect(spellReflectPill).toHaveClass('tag-spell_reflect');
    expect(highgroundPill).toHaveClass('tag-highground_fight');

    const tagsTp = screen.getByTestId('preview-clip-tags-clip-tp');
    expect(within(tagsTp).getByText('极限断大')).toHaveClass('tag-clutch_interrupt');
    expect(tagsTp).not.toHaveTextContent('千里支援');

    // JobCard also prefers clip.label_cn and falls back for clutch_interrupt / tp_countergank
    const job: Job = {
      job_id: 'j_stageb_1',
      match_id: 9096739299,
      steam32_id: 170896543,
      template_id: 'pro-cast-16x9',
      priority: 5,
      queue_position: 0,
      status: 'done',
      stage: 'rendered',
      progress: 100,
      highlights: {
        match_id: 9096739299,
        steam32_id: 170896543,
        player_slot: 0,
        hero_name: 'npc_dota_hero_rubick',
        hero_cn: '拉比克',
        kills: 10,
        deaths: 3,
        assists: 22,
        win: true,
        tick_rate: 30,
        replay_url: '',
        clips: [
          {
            id: 'c1',
            type: 'solo_kill',
            label: 'HERO KILL',
            label_cn: 'SSOT极限断大',
            start_tick: 1,
            end_tick: 2,
            start_sec: 100,
            end_sec: 115,
            score: 80,
          },
          {
            id: 'c2',
            type: 'tp_countergank',
            label: 'TP COUNTERGANK',
            start_tick: 3,
            end_tick: 4,
            start_sec: 200,
            end_sec: 215,
            score: 70,
          },
        ],
      },
      created_at: '2026-12-24T00:00:00Z',
      updated_at: '2026-12-24T00:02:00Z',
    };

    vi.spyOn(globalThis, 'fetch').mockResolvedValue(jsonResponse(AUTHED_PAYLOAD));
    const { container } = render(
      <MemoryRouter>
        <AuthProvider>
          <JobCard job={job} templates={TEMPLATES} onDelete={vi.fn().mockResolvedValue(undefined)} />
        </AuthProvider>
      </MemoryRouter>,
    );
    expect(container).toHaveTextContent('SSOT极限断大');
    expect(container).toHaveTextContent('千里支援');
  });

  it('wires show_callout toggle into Studio estimate, job creation, presets save/apply, and re-render inheritance', async () => {
    const user = userEvent.setup();
    const estimateCalls: Array<Record<string, unknown>> = [];
    const createJobCalls: Array<Record<string, unknown>> = [];
    const createPresetCalls: Array<Record<string, unknown>> = [];

    const existingPreset: CreatorPreset = {
      preset_id: 'pr_no_callout',
      user_id: 'u_stage_b',
      name: '纯净无解说条预设',
      template_ids: ['pro-cast-16x9'],
      quality: 'high',
      bgm: 'epic',
      watermark: false,
      show_callout: false,
      custom_tag: '',
      is_default: false,
      created_at: '2026-12-24T00:00:00Z',
      updated_at: '2026-12-24T00:00:00Z',
    };

    const existingJob: Job = {
      job_id: 'job_with_callout_false',
      match_id: 88881111,
      steam32_id: 170896543,
      template_id: 'cinema-combat-16x9',
      priority: 5,
      queue_position: 0,
      status: 'done',
      stage: 'rendered',
      progress: 100,
      video_url: '/api/jobs/job_with_callout_false/video',
      render_options: {
        quality: 'social',
        bgm: '',
        show_callout: false,
      },
      created_at: '2026-12-24T00:00:00Z',
      updated_at: '2026-12-24T00:01:00Z',
    };

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = (init?.method || 'GET').toUpperCase();

      if (url === '/api/auth/me') return jsonResponse(AUTHED_PAYLOAD);
      if (url === '/api/templates') {
        return jsonResponse({ default_template_id: TEMPLATES[0].id, templates: TEMPLATES });
      }
      if (url === '/api/billing/plans') {
        return jsonResponse({ plans: [], pricing: { premium_template_ids: [] } });
      }
      if (url.startsWith('/api/jobs?')) return jsonResponse([existingJob]);
      if (url === '/api/me/presets' && method === 'GET') {
        return jsonResponse({ items: [existingPreset], max_presets: 10 });
      }
      if (url === '/api/me/presets' && method === 'POST') {
        const body = JSON.parse(String(init?.body || '{}')) as Record<string, unknown>;
        createPresetCalls.push(body);
        return jsonResponse({
          preset_id: 'pr_saved_callout',
          user_id: 'u_stage_b',
          name: String(body.name || ''),
          template_ids: (body.template_ids as string[]) || ['cinema-combat-16x9'],
          quality: String(body.quality || 'social'),
          bgm: String(body.bgm || ''),
          watermark: (body.watermark as boolean | null) ?? null,
          show_callout: typeof body.show_callout === 'boolean' ? body.show_callout : true,
          custom_tag: String(body.custom_tag || ''),
          is_default: Boolean(body.is_default),
          created_at: '2026-12-24T00:05:00Z',
          updated_at: '2026-12-24T00:05:00Z',
        });
      }
      if (url.startsWith('/api/me/watch/alerts')) {
        return jsonResponse({ items: [], unread_count: 0 });
      }
      if (url === '/api/billing/estimate' && method === 'POST') {
        const body = JSON.parse(String(init?.body || '{}')) as Record<string, unknown>;
        estimateCalls.push(body);
        return jsonResponse({
          allowed: true,
          plan_used: 'credits',
          billing_mode: 'credits',
          priority: 5,
          cost_credits: 10,
          effective_quality: String(body.quality || 'social'),
          effective_watermark: true,
          has_master_tape: false,
          breakdown: [],
          available_credits: 100,
          sub_quota_remaining: 0,
        });
      }
      if (url === '/api/jobs' && method === 'POST') {
        const body = JSON.parse(String(init?.body || '{}')) as Record<string, unknown>;
        createJobCalls.push(body);
        return jsonResponse({
          job_id: `job_new_${createJobCalls.length}`,
          status: 'analyzing',
          template_id: String(body.template_id || 'cinema-combat-16x9'),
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

    const calloutCheckbox = (await screen.findByLabelText(
      /显示动态战况解说条/,
    )) as HTMLInputElement;
    expect(calloutCheckbox.checked).toBe(true);

    // Wait for initial estimate with show_callout: true
    await waitFor(() => {
      expect(estimateCalls.some((c) => c.show_callout === true)).toBe(true);
    });

    // Re-render existingJob (show_callout: false) while right-pane draft has showCallout: true
    const reRenderBtn = await screen.findByTestId('open-rerender-btn');
    await user.click(reRenderBtn);
    const reRenderModal = await screen.findByTestId('rerender-confirm-modal');
    expect(within(reRenderModal).getByTestId('rerender-inherited-params')).toHaveTextContent(
      '解说条：关闭',
    );
    const confirmBtn = within(reRenderModal).getByRole('button', { name: '确认换模板重剪' });
    await waitFor(() => expect(confirmBtn).not.toBeDisabled());
    await user.click(confirmBtn);
    await waitFor(() => {
      expect(createJobCalls).toHaveLength(1);
    });
    expect(createJobCalls[0].show_callout).toBe(false);

    // Apply preset with show_callout: false -> checkbox becomes unchecked
    const presetsBar = screen.getByTestId('presets-bar');
    await user.click(within(presetsBar).getByText(/纯净无解说条预设/));
    expect(calloutCheckbox.checked).toBe(false);
    await waitFor(() => {
      expect(estimateCalls.some((c) => c.show_callout === false)).toBe(true);
    });

    // Save preset preserves show_callout: false
    await user.click(within(presetsBar).getByRole('button', { name: '+ 保存当前为预设' }));
    await user.type(within(presetsBar).getByLabelText('预设名称'), '无解说测试预设');
    await user.click(within(presetsBar).getByRole('button', { name: '保存预设' }));
    await waitFor(() => {
      expect(createPresetCalls).toHaveLength(1);
    });
    expect(createPresetCalls[0].show_callout).toBe(false);

    // Submit manual job sends show_callout: false
    await user.click(screen.getByRole('tab', { name: '指定比赛 ID' }));
    await user.type(screen.getByLabelText('比赛 ID（match_id）'), '9096739299');
    await user.click(screen.getByRole('button', { name: '提交手动任务' }));
    await waitFor(() => {
      expect(createJobCalls).toHaveLength(2);
    });
    expect(createJobCalls[1].show_callout).toBe(false);
  });
});

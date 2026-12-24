import { render, screen } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { CostPreviewBar } from '../components/CostPreviewBar';
import { HighlightPreviewModal } from '../components/HighlightPreviewModal';
import { JobCard } from '../components/JobCard';
import type { Job, PolicyDecision, Template } from '../types/api';

vi.mock('../context/AuthContext', () => ({
  useAuth: () => ({
    auth: {
      auth_enabled: true,
      authenticated: true,
      is_guest: false,
      guest_id: '',
      user: {
        user_id: 'u_1',
        role: 'user',
        nickname: 'Test',
        steam32_id: 1001,
        referral_code: 'REF1',
        status: 'active',
        created_at: '2026-12-20T00:00:00Z',
        updated_at: '2026-12-20T00:00:00Z',
      },
      balance: 50,
      frozen: 0,
      subscription: null,
      guest_quota: { day: '2026-12-24', used: 0, limit: 2, remaining: 2 },
      features: { dev_login_enabled: false, wechat_web_enabled: false, wechat_mp_enabled: false, payment_provider: 'sandbox' },
    },
    authStatus: 'ready',
    authError: '',
    loading: false,
    refreshAuth: vi.fn(),
    setAuthData: vi.fn(),
    openAuthModal: vi.fn(),
    closeAuthModal: vi.fn(),
    authModalOpen: false,
    authModalMode: 'login',
    authModalHint: '',
  }),
}));

const MOCK_TEMPLATES: Template[] = [
  {
    id: 'cinema-combat-16x9',
    name: '电影级战斗混剪 (16:9)',
    description: 'test',
    aspect: '16:9',
    width: 1920,
    height: 1080,
    fps: 60,
    is_default: true,
  },
];

describe('Queue ETA & Stage 1 UI', () => {
  it('JobCard shows ahead_rendering, ETA, 4-step pipeline, and worker offline notice accurately', () => {
    const queuedJob: Job = {
      job_id: 'j-queued',
      match_id: 9001,
      steam32_id: 1001,
      template_id: 'cinema-combat-16x9',
      priority: 5,
      queue_position: 0,
      status: 'ready_to_render',
      stage: 'highlights_ready',
      progress: 100,
      queue_info: {
        ahead_rendering: 1,
        ahead_queued: 0,
        ahead_analyzing: 0,
        ahead_total: 1,
        queue_total: 2,
        active_workers: 1,
        worker_online: true,
        eta_start_sec: 140,
        eta_done_sec: 320,
        is_master_reuse: false,
        priority_tier: 'standard',
        may_be_preempted: true,
      },
      created_at: '2026-12-24T04:00:00Z',
      updated_at: '2026-12-24T04:01:00Z',
    };

    const { rerender } = render(
      <JobCard job={queuedJob} templates={MOCK_TEMPLATES} onDelete={vi.fn()} />,
    );

    expect(screen.getByTestId('queue-rank-badge').textContent).toContain('第 2 位');
    expect(screen.getByTestId('job-eta-hint').textContent).toContain('约 3 分钟');
    expect(screen.getByTestId('job-eta-hint').textContent).toContain('约 6 分钟');

    const analyzingJob: Job = {
      ...queuedJob,
      job_id: 'j-analyzing',
      status: 'analyzing',
      stage: 'downloading_replay',
      stage_detail: '已下载 42.0 MiB / 110.0 MiB',
      progress: 24,
      highlights: {
        match_id: 9001,
        steam32_id: 1001,
        player_slot: 0,
        hero_name: 'npc_dota_hero_invoker',
        hero_cn: '祈求者',
        kills: 9,
        deaths: 2,
        assists: 17,
        win: true,
        tick_rate: 30,
        replay_url: '',
        clips: [],
      },
      queue_info: {
        ...queuedJob.queue_info!,
        analyze_queue_position: 1,
      },
    };
    rerender(
      <JobCard job={analyzingJob} templates={MOCK_TEMPLATES} onDelete={vi.fn()} />,
    );
    expect(screen.getByTestId('analyze-queue-badge').textContent).toContain('解析排队 #2');
    expect(screen.getByTestId('job-eta-hint').textContent).toContain('已下载 42.0 MiB / 110.0 MiB');

    // 验证 4 步进度图标节点状态 & KDA 语义配色结构 (.k / .d / .a)
    const stepper = screen.getByTestId('job-pipeline-steps');
    expect(stepper.querySelector('[data-step-idx="1"]')).toHaveAttribute('data-step-state', 'current');
    expect(stepper.querySelector('[data-step-idx="2"]')).toHaveAttribute('data-step-state', 'pending');
    expect(document.querySelector('.kda .k')?.textContent).toBe('9');
    expect(document.querySelector('.kda .d')?.textContent).toBe('2');
    expect(document.querySelector('.kda .a')?.textContent).toBe('17');

    const offlineJob: Job = {
      ...queuedJob,
      queue_info: { ...queuedJob.queue_info!, worker_online: false, active_workers: 0 },
    };
    rerender(
      <JobCard job={offlineJob} templates={MOCK_TEMPLATES} onDelete={vi.fn()} />,
    );
    expect(screen.getByTestId('worker-offline-badge').textContent).toContain('节点暂离线');
  });

  it('CostPreviewBar renders queue estimate strip with VIP speedup hint', () => {
    const decision: PolicyDecision = {
      allowed: true,
      plan_used: 'credits',
      billing_mode: 'credits',
      priority: 5,
      cost_credits: 10,
      effective_quality: 'social',
      effective_watermark: true,
      has_master_tape: false,
      breakdown: [{ code: 'base_render', label: '基础录制合成', credits: 10 }],
      available_credits: 50,
      sub_quota_remaining: 0,
      queue_estimate: {
        load_level: 'busy',
        queue_depth: 3,
        rendering_count: 1,
        analyzing_count: 0,
        active_workers: 1,
        worker_online: true,
        ahead_total: 4,
        eta_start_sec: 480,
        eta_done_sec: 690,
        vip_eta_done_sec: 300,
        is_master_reuse: false,
        avg_cold_render_sec: 210,
        avg_reuse_render_sec: 65,
      },
    };

    render(
      <CostPreviewBar
        authEnabled={true}
        authStatus="ready"
        decision={decision}
        loading={false}
        onOpenLogin={vi.fn()}
      />,
    );

    const strip = screen.getByTestId('queue-estimate-strip');
    expect(strip.textContent).toContain('前方 4 个任务');
    expect(strip.textContent).toContain('1 个渲染中');
    expect(strip.textContent).toContain('会员插队可缩短至 约 5 分钟');
  });

  it('HighlightPreviewModal renders live 3-step progress and friendly error tips', () => {
    const { rerender } = render(
      <HighlightPreviewModal
        open={true}
        matchId={9135204570}
        steam32Id={172287252}
        preview={null}
        previewStatus={{
          match_id: 9135204570,
          steam32_id: 172287252,
          state: 'running',
          stage: 'downloading_replay',
          progress: 28,
          detail: '已下载 35.0 MiB / 100.0 MiB',
          elapsed_sec: 16,
        }}
        loading={true}
        error=""
        dualExport={false}
        submitting={false}
        onClose={vi.fn()}
        onRefresh={vi.fn()}
        onSubmitSelected={vi.fn()}
        onManualFallback={vi.fn()}
      />,
    );

    expect(screen.getByTestId('preview-loading').textContent).toContain('下载官方回放');
    expect(screen.getByTestId('preview-live-detail').textContent).toContain('已下载 35.0 MiB / 100.0 MiB');
    expect(screen.getByTestId('preview-loading').textContent).toContain('关闭并后台继续');

    rerender(
      <HighlightPreviewModal
        open={true}
        matchId={9135204570}
        steam32Id={172287252}
        preview={null}
        loading={false}
        error="OpenDota 返回 429 限流"
        dualExport={false}
        submitting={false}
        onClose={vi.fn()}
        onRefresh={vi.fn()}
        onSubmitSelected={vi.fn()}
        onManualFallback={vi.fn()}
      />,
    );
    expect(screen.getByRole('alert').textContent).toContain('请约 1 分钟后重试');
  });
});

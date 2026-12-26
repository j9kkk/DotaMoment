import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter } from 'react-router-dom';
import { describe, expect, it, vi } from 'vitest';
import { BgmPicker } from '../components/BgmPicker';
import { AuthProvider } from '../context/AuthContext';
import { Jobs } from '../pages/Jobs';
import { friendlyJobError } from '../utils/format';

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
      expect(screen.getByText('敌法师')).toBeInTheDocument();
      expect(document.querySelector('[data-job-id="job_done_1"]')).toBeInTheDocument();
    });

    // 验证成片库容器与其他页面保持统一宽度（.page-main，不再覆盖 max-w-none）且网格自适应多列
    const mainEl = document.querySelector('main');
    expect(mainEl).toHaveClass('page-main');
    expect(mainEl?.className).not.toContain('max-w-none');
    const jobsGrid = screen.getByTestId('jobs-grid');
    expect(jobsGrid.className).toContain('repeat(auto-fill,minmax(min(100%,290px),1fr))');

    // 复制分享链接 -> 产生持久 notice 且链接同时携带 ?t=tok_secret_xyz 与 &ref=ABCD2345
    const sharePageLink = screen.getByRole('link', { name: '分享页' });
    expect(sharePageLink).toHaveAttribute('href', '/share/job_done_1?t=tok_secret_xyz&ref=ABCD2345');

    await user.click(screen.getByRole('button', { name: '复制分享链接' }));
    await waitFor(() => {
      expect(writeTextMock).toHaveBeenCalledWith(
        expect.stringContaining('/share/job_done_1?t=tok_secret_xyz&ref=ABCD2345'),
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

    // 点击删除按钮 -> 弹出彻底删除二次确认弹框（不支持找回），确认前不发 DELETE
    await user.click(screen.getByTestId('delete-job-btn'));
    expect(deletedJobId).toBe('');
    expect(screen.getByTestId('delete-confirm-modal')).toHaveTextContent('不支持找回');
    await user.click(screen.getByTestId('confirm-delete-job-btn'));
    await waitFor(() => {
      expect(deletedJobId).toBe('job_done_1');
      expect(screen.getByTestId('notice-bar')).toHaveTextContent('已彻底删除任务 job_done_1');
    });
  });

  it('requires two-step confirmation for re-render with live cost estimate and supports cancelling active jobs', async () => {
    const user = userEvent.setup();
    let cancelledJobId = '';
    let submittedCreateBody: Record<string, unknown> | null = null;
    let estimateCalls = 0;

    const doneJob = {
      job_id: 'job_done_2',
      match_id: 8000002222,
      steam32_id: 170896543,
      template_id: 'cinema-combat-16x9',
      priority: 5,
      queue_position: 0,
      status: 'done',
      stage: 'rendered',
      progress: 100,
      video_url: '/api/jobs/job_done_2/video',
      highlights: {
        match_id: 8000002222,
        steam32_id: 170896543,
        player_slot: 0,
        hero_name: 'npc_dota_hero_invoker',
        hero_cn: '祈求者',
        kills: 15,
        deaths: 2,
        assists: 10,
        win: true,
        tick_rate: 30,
        replay_url: '',
        clips: [],
      },
      created_at: '2026-12-23T12:00:00Z',
      updated_at: '2026-12-23T12:05:00Z',
    };

    const renderingJob = {
      job_id: 'job_active_1',
      match_id: 8000003333,
      steam32_id: 170896543,
      template_id: 'cinema-combat-16x9',
      priority: 5,
      queue_position: 0,
      status: 'rendering',
      stage: 'recording_clip',
      progress: 42,
      highlights: {
        match_id: 8000003333,
        steam32_id: 170896543,
        player_slot: 0,
        hero_name: 'npc_dota_hero_antimage',
        hero_cn: '敌法师',
        kills: 12,
        deaths: 1,
        assists: 8,
        win: true,
        tick_rate: 30,
        replay_url: '',
        clips: [],
      },
      created_at: '2026-12-23T12:10:00Z',
      updated_at: '2026-12-23T12:11:00Z',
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
          guest_quota: { day: '2026-12-23', used: 0, limit: 2, remaining: 2 },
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
            {
              id: 'combat-rush-9x16',
              name: '极速高能战斗剪辑 (9:16)',
              description: '',
              aspect: '9:16',
              width: 1080,
              height: 1920,
              fps: 60,
              is_default: false,
            },
          ],
        });
      }

      if (url === '/api/billing/estimate' && method === 'POST') {
        estimateCalls += 1;
        return jsonResponse({
          allowed: true,
          plan_used: 'payg',
          billing_mode: 'credits',
          cost_credits: 3,
          has_master_tape: true,
          available_credits: 40,
          sub_quota_remaining: 0,
          guest_remaining: 2,
        });
      }

      if (url === '/api/jobs' && method === 'POST') {
        submittedCreateBody = JSON.parse(String(init?.body || '{}'));
        return jsonResponse({
          ...doneJob,
          job_id: 'job_rerender_new',
          template_id: String(submittedCreateBody?.template_id || 'combat-rush-9x16'),
          status: 'analyzing',
        });
      }

      if (url === '/api/jobs/job_active_1/cancel' && method === 'POST') {
        cancelledJobId = 'job_active_1';
        return jsonResponse({
          ...renderingJob,
          status: 'cancelled',
          stage: 'cancelled',
          cost_credits: 0,
          billing_state: 'refunded',
        });
      }

      if (url.startsWith('/api/jobs?')) {
        return jsonResponse([
          cancelledJobId
            ? { ...renderingJob, status: 'cancelled', stage: 'cancelled', cost_credits: 0 }
            : renderingJob,
          doneJob,
        ]);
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
      expect(screen.getByTestId('open-rerender-btn')).toBeInTheDocument();
      expect(screen.getByTestId('cancel-job-btn')).toBeInTheDocument();
    });

    // 1. 点击“换模板重剪” -> 打开二次确认弹窗，尚未提交 POST /api/jobs
    await user.click(screen.getByTestId('open-rerender-btn'));
    await waitFor(() => {
      expect(screen.getByTestId('rerender-confirm-modal')).toBeInTheDocument();
      expect(screen.getByTestId('rerender-cost-summary')).toHaveTextContent('预计消耗 3 积分');
      expect(screen.getByTestId('rerender-cost-summary')).toHaveTextContent('已命中母带');
    });
    expect(estimateCalls).toBeGreaterThanOrEqual(1);
    expect(submittedCreateBody).toBeNull();

    // 确认提交后才发起 POST /api/jobs
    await user.click(screen.getByRole('button', { name: '确认换模板重剪' }));
    await waitFor(() => {
      expect(submittedCreateBody).toMatchObject({
        match_id: 8000002222,
        template_id: 'combat-rush-9x16',
      });
    });

    // 2. 点击进行中任务的“终止任务” -> 需要二次确认“确认终止”
    await user.click(screen.getByTestId('cancel-job-btn'));
    expect(cancelledJobId).toBe('');
    await user.click(screen.getByTestId('confirm-cancel-job-btn'));
    await waitFor(() => {
      expect(cancelledJobId).toBe('job_active_1');
      expect(screen.getByTestId('notice-bar')).toHaveTextContent('未计入消耗');
    });
  });

  it('BgmPicker allows selecting BGM and toggling audio preview', async () => {
    const user = userEvent.setup();
    const playSpy = vi.fn().mockResolvedValue(undefined);
    const pauseSpy = vi.fn();
    const constructedUrls: string[] = [];

    class FakeAudio {
      src: string;
      volume = 1;
      currentTime = 0;
      duration = 60;
      ontimeupdate: (() => void) | null = null;
      onended: (() => void) | null = null;
      onerror: (() => void) | null = null;
      constructor(url: string) {
        this.src = url;
        constructedUrls.push(url);
      }
      play = playSpy;
      pause = pauseSpy;
    }

    vi.stubGlobal('Audio', FakeAudio);
    const onChange = vi.fn();

    render(
      <BgmPicker value="" selectedTemplateId="cinema-combat-16x9" onChange={onChange} />,
    );

    // 打开 BGM 曲库弹窗
    await user.click(screen.getByTestId('open-bgm-picker'));

    // 点击“试听 史诗电竞”（点曲目行仅试听不关窗）
    await user.click(screen.getByRole('button', { name: '试听 史诗电竞' }));
    expect(constructedUrls).toContain('/api/assets/bgm/epic');
    expect(playSpy).toHaveBeenCalledTimes(1);
    expect(screen.getByTestId('bgm-picker-modal')).toBeInTheDocument();

    // 再次点击停止试听
    await user.click(screen.getByRole('button', { name: '暂停试听 史诗电竞' }));
    expect(pauseSpy).toHaveBeenCalled();

    // 点击“选用 电音高燃”提交选中并关闭弹窗
    await user.click(screen.getByRole('button', { name: '选用 电音高燃' }));
    expect(onChange).toHaveBeenCalledWith('edm');
    expect(screen.queryByTestId('bgm-picker-modal')).not.toBeInTheDocument();

    vi.unstubAllGlobals();
  });

  it('translates raw BrokenPipeError and VConsoleError into friendly messages', () => {
    expect(friendlyJobError('BrokenPipeError: [Errno 32] Broken pipe')).toContain('渲染控制通道连接中断');
    expect(friendlyJobError('VConsoleError: 127.0.0.1:29000 not reachable')).toContain('回放控制通道连接异常');
    expect(friendlyJobError('回放文件无法加载')).toBe('回放文件无法加载');
  });
});

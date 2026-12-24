import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { describe, expect, it, vi } from 'vitest';
import { Share } from '../pages/Share';

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

describe('Share page', () => {
  it('requests job with ?t= share token, renders 9:16 vertical player, preserves ref on copy, and passes template+ref+src=share on CTA', async () => {
    const user = userEvent.setup();
    const requestedUrls: string[] = [];
    const writeTextMock = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, 'clipboard', {
      value: { writeText: writeTextMock },
      configurable: true,
    });

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input.toString();
      requestedUrls.push(url);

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

      if (url === '/api/jobs/job_vert_99?t=share_tok_abc') {
        return jsonResponse({
          job_id: 'job_vert_99',
          match_id: 8999999999,
          steam32_id: 170896543,
          template_id: 'douyin-headline-9x16',
          priority: 10,
          queue_position: 0,
          status: 'done',
          stage: 'rendered',
          progress: 100,
          video_url: '/api/jobs/job_vert_99/video',
          poster_url: '/api/jobs/job_vert_99/poster',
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
            clips: [
              {
                id: 'c1',
                type: 'rampage',
                label: '暴走',
                start_tick: 1000,
                end_tick: 1600,
                start_sec: 1500,
                end_sec: 1520,
                score: 100,
              },
            ],
          },
          created_at: '2026-12-19T12:00:00Z',
          updated_at: '2026-12-19T12:05:00Z',
        });
      }

      return jsonResponse({ error: 'not found' }, 404);
    });

    render(
      <MemoryRouter initialEntries={['/share/job_vert_99?t=share_tok_abc&ref=INVITE99']}>
        <Routes>
          <Route path="/share/:id" element={<Share />} />
        </Routes>
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(screen.getByText('影魔')).toBeInTheDocument();
    });

    expect(requestedUrls).toContain('/api/jobs/job_vert_99?t=share_tok_abc');

    const frame = screen.getByTestId('share-video-frame');
    expect(frame).toHaveClass('vertical');

    const videoEl = frame.querySelector('video');
    expect(videoEl).not.toBeNull();
    expect(videoEl?.getAttribute('src')).toBe('/api/jobs/job_vert_99/video?t=share_tok_abc');

    const ctaLink = screen.getByRole('link', { name: '一键做同款高光视频' });
    expect(ctaLink).toHaveAttribute(
      'href',
      '/studio?template=douyin-headline-9x16&ref=INVITE99&src=share',
    );

    // 复制分享链接保留 ref 参数
    await user.click(screen.getByRole('button', { name: '复制分享链接' }));
    await waitFor(() => {
      expect(writeTextMock).toHaveBeenCalledWith(
        expect.stringContaining('/share/job_vert_99?t=share_tok_abc&ref=INVITE99'),
      );
    });
  });

  it('displays clear cancelled notice when job status is cancelled', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/templates') {
        return jsonResponse({ default_template_id: 'cinema-combat-16x9', templates: [] });
      }
      if (url === '/api/jobs/job_cancelled_1') {
        return jsonResponse({
          job_id: 'job_cancelled_1',
          match_id: 8111111111,
          steam32_id: 170896543,
          template_id: 'cinema-combat-16x9',
          priority: 5,
          queue_position: 0,
          status: 'cancelled',
          stage: 'cancelled',
          progress: 0,
          created_at: '2026-12-20T10:00:00Z',
          updated_at: '2026-12-20T10:01:00Z',
        });
      }
      return jsonResponse({ error: 'not found' }, 404);
    });

    render(
      <MemoryRouter initialEntries={['/share/job_cancelled_1']}>
        <Routes>
          <Route path="/share/:id" element={<Share />} />
        </Routes>
      </MemoryRouter>,
    );

    const notice = await screen.findByTestId('share-cancelled-notice');
    expect(notice).toHaveTextContent('该任务已被取消');
  });

  it('distinguishes 404, 403, and network errors with home/studio links and working retry button', async () => {
    const user = userEvent.setup();
    let mode: '404' | '403' | 'network' | 'ok' = '404';

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/templates') {
        return jsonResponse({ default_template_id: 'cinema-combat-16x9', templates: [] });
      }
      if (url.startsWith('/api/jobs/job_err_1')) {
        if (mode === '404') return jsonResponse({ error: 'not found' }, 404);
        if (mode === '403') return jsonResponse({ error: 'forbidden' }, 403);
        if (mode === 'network') throw new Error('network down');
        return jsonResponse({
          job_id: 'job_err_1',
          match_id: 8222222222,
          steam32_id: 170896543,
          template_id: 'cinema-combat-16x9',
          priority: 5,
          queue_position: 0,
          status: 'done',
          stage: 'rendered',
          progress: 100,
          video_url: '/api/jobs/job_err_1/video',
          highlights: {
            match_id: 8222222222,
            steam32_id: 170896543,
            player_slot: 0,
            hero_name: 'npc_dota_hero_juggernaut',
            hero_cn: '主宰',
            kills: 14,
            deaths: 2,
            assists: 7,
            win: true,
            tick_rate: 30,
            replay_url: '',
            clips: [],
          },
          created_at: '2026-12-20T10:00:00Z',
          updated_at: '2026-12-20T10:05:00Z',
        });
      }
      return jsonResponse({});
    });

    render(
      <MemoryRouter initialEntries={['/share/job_err_1?ref=REF777']}>
        <Routes>
          <Route path="/share/:id" element={<Share />} />
        </Routes>
      </MemoryRouter>,
    );

    // 404 状态
    const err404 = await screen.findByTestId('share-error-state');
    expect(err404).toHaveAttribute('data-error-kind', 'not_found');
    expect(err404).toHaveTextContent('未找到该高光视频');
    expect(screen.getByRole('link', { name: '返回首页' })).toHaveAttribute('href', '/');
    expect(screen.getByRole('link', { name: '去创作台' })).toHaveAttribute(
      'href',
      '/studio?ref=REF777&src=share',
    );

    // 切换为 403 并点击重试
    mode = '403';
    await user.click(screen.getByRole('button', { name: '重试' }));
    await waitFor(() => {
      expect(screen.getByTestId('share-error-state')).toHaveAttribute('data-error-kind', 'forbidden');
      expect(screen.getByTestId('share-error-state')).toHaveTextContent('缺少有效访问凭证');
    });

    // 切换为网络异常并点击重试
    mode = 'network';
    await user.click(screen.getByRole('button', { name: '重试' }));
    await waitFor(() => {
      expect(screen.getByTestId('share-error-state')).toHaveAttribute('data-error-kind', 'network');
      expect(screen.getByTestId('share-error-state')).toHaveTextContent('network down');
    });

    // 恢复正常并点击重试
    mode = 'ok';
    await user.click(screen.getByRole('button', { name: '重试' }));
    await waitFor(() => {
      expect(screen.getByText('主宰')).toBeInTheDocument();
      expect(screen.queryByTestId('share-error-state')).not.toBeInTheDocument();
    });
  });
});

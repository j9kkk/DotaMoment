import { render, screen, waitFor } from '@testing-library/react';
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
  it('requests job with ?t= share token, renders 9:16 vertical player with token URL, and displays viral CTA', async () => {
    const requestedUrls: string[] = [];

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
    expect(ctaLink).toHaveAttribute('href', '/studio?ref=INVITE99');
  });
});

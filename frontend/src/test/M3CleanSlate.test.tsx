import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { BgmPicker } from '../components/BgmPicker';
import { HeroPortrait } from '../components/HeroPortrait';
import { HighlightPreviewModal } from '../components/HighlightPreviewModal';
import { TemplatePicker } from '../components/TemplatePicker';
import { AuthProvider } from '../context/AuthContext';
import { Home } from '../pages/Home';
import {
  gameModeNameFromCatalog,
  getCatalog,
  heroCnFromCatalog,
  keyEventVerbCnFromCatalog,
  loadCatalog,
  matchBadgeLabelFromCatalog,
  resetCatalogForTest,
  resolveHeroSlugFromCatalog,
  sceneColorFromCatalog,
  sceneLabelCnFromCatalog,
  seedCatalog,
  tagColorClassFromCatalog,
  tagLabelCnFromCatalog,
} from '../services/catalog';
import {
  fetchBgmCatalog,
  formatBgmLabel,
  resetTemplateServicesForTest,
} from '../services/templates';
import type { PreviewResponse, Template, TemplateRecommendation } from '../types/api';
import type { CatalogPayload } from '../types/catalog.gen';

const TEST_CATALOG = {
  schema_version: 2,
  catalog_hash: 'm3test123456',
  heroes: [
    {
      id: 999,
      slug: 'cosmic_bard',
      npc: 'npc_dota_hero_cosmic_bard',
      cn: '星界吟游诗人',
      aliases: ['bard_alias'],
    },
  ],
  hero_aliases: { bard_alias: 'cosmic_bard' },
  scenes: [
    {
      type: 'astral_drop',
      label: 'ASTRAL DROP',
      label_cn: '星坠团控',
      status: 'ga',
      base_score: 88,
      priority: 1,
      pre_sec: 5,
      post_sec: 4,
      max_sec: 16,
      high_impact: true,
      color: '#a855f7',
    },
  ],
  scene_label_aliases: { 'STAR DROP': '星坠团控' },
  tags: [
    {
      id: 'cosmic_tag',
      label_cn: '星界连招',
      color_class: 'gold',
      noisy: false,
    },
    {
      id: 'internal_noise',
      label_cn: '隐藏标签',
      color_class: 'muted',
      noisy: true,
    },
  ],
  key_event_types: [
    {
      id: 'star_blink',
      verb_cn: '星移切入',
    },
  ],
  game_modes: [
    { id: 22, code: 'all_draft', name_cn: '天梯/全选', supported_recent: true, is_turbo: false },
    { id: 23, code: 'turbo', name_cn: '快速模式', supported_recent: true, is_turbo: true },
  ],
  lobby_types: [
    { id: 0, code: 'normal', name_cn: '普通匹配', supported_recent: true },
    { id: 7, code: 'ranked', name_cn: '天梯', supported_recent: true },
  ],
} as unknown as CatalogPayload;

const TEST_TEMPLATES: Template[] = [
  {
    id: 'cinema-combat-16x9',
    name: '电影级战斗混剪 (16:9)',
    description: '横屏电影风格',
    aspect: '16:9',
    width: 1920,
    height: 1080,
    fps: 60,
    is_default: true,
    tier: 'free',
    tags: ['landscape', 'cinematic', 'carry'],
    default_bgm: 'cinematic_epic',
  },
  {
    id: 'phonk-montage-9x16',
    name: 'Phonk 暗黑踩点 (9:16)',
    description: '竖屏节奏踩点',
    aspect: '9:16',
    width: 1080,
    height: 1920,
    fps: 60,
    is_default: false,
    tier: 'premium',
    tags: ['portrait', 'phonk', 'beat_sync'],
    default_bgm: 'phonk_dark',
  },
  {
    id: 'pro-cast-16x9',
    name: '赛事纯享解说 (16:9)',
    description: '高能团战纯享',
    aspect: '16:9',
    width: 1920,
    height: 1080,
    fps: 60,
    is_default: false,
    tier: 'free',
    tags: ['landscape', 'esports', 'support'],
    default_bgm: 'esports_clean',
  },
];

afterEach(() => {
  vi.restoreAllMocks();
  resetTemplateServicesForTest();
});

describe('M3 Clean-Slate: runtime catalog, dynamic BGM, TemplatePicker v2, zero-hardcode Home', () => {
  it('loads /api/catalog with ETag persistence and handles 304 Not Modified cleanly', async () => {
    resetCatalogForTest();

    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(
        new Response(JSON.stringify(TEST_CATALOG), {
          status: 200,
          headers: {
            'Content-Type': 'application/json',
            ETag: '"etag-m3-v1"',
          },
        }),
      )
      .mockResolvedValueOnce(new Response(null, { status: 304 }));

    vi.stubGlobal('fetch', fetchMock);

    const first = await loadCatalog();
    expect(first?.catalog_hash).toBe('m3test123456');
    expect(getCatalog()?.heroes).toHaveLength(1);

    // Dynamic lookups for a brand-new hero/scene/tag never hardcoded in frontend source
    expect(resolveHeroSlugFromCatalog({ heroId: 999 })).toBe('cosmic_bard');
    expect(resolveHeroSlugFromCatalog({ heroName: 'bard_alias' })).toBe('cosmic_bard');
    expect(heroCnFromCatalog('npc_dota_hero_cosmic_bard')).toBe('星界吟游诗人');
    expect(sceneLabelCnFromCatalog('astral_drop')).toBe('星坠团控');
    expect(sceneLabelCnFromCatalog('', 'STAR DROP')).toBe('星坠团控');
    expect(sceneColorFromCatalog('astral_drop', true)).toBe('#a855f7');
    expect(tagLabelCnFromCatalog('cosmic_tag')).toBe('星界连招');
    expect(tagLabelCnFromCatalog('internal_noise')).toBeNull();
    expect(tagColorClassFromCatalog('cosmic_tag')).toBe('pill gold');
    expect(keyEventVerbCnFromCatalog('star_blink')).toBe('星移切入');
    expect(gameModeNameFromCatalog(22, 7)).toBe('天梯全选');
    expect(gameModeNameFromCatalog(22, 0)).toBe('普通全选');
    expect(gameModeNameFromCatalog(23, 0)).toBe('快速模式');
    expect(matchBadgeLabelFromCatalog(22, 7)).toBe('天梯');
    expect(matchBadgeLabelFromCatalog(23, 0)).toBe('快速');
    expect(matchBadgeLabelFromCatalog(22, 0)).toBeNull();

    // Second call must send If-None-Match and preserve cached catalog on 304
    const second = await loadCatalog();
    expect(second?.catalog_hash).toBe('m3test123456');
    expect(fetchMock).toHaveBeenCalledTimes(2);
    const secondInit = fetchMock.mock.calls[1][1] as RequestInit;
    const secondHeaders = new Headers(secondInit.headers);
    expect(secondHeaders.get('If-None-Match')).toBe('"etag-m3-v1"');
  });

  it('loads dynamic BGM tracks matching Go BGMEntry contract from GET /api/assets/bgm in BgmPicker', async () => {
    resetTemplateServicesForTest();
    const fetchMock = vi.fn().mockResolvedValue(
      new Response(
        JSON.stringify({
          items: [
            {
              id: 'neon_hyperdrive',
              name: '霓虹超频（动态曲目）',
              genre: 'synthwave',
              mood: 'cyber',
              bpm: 138,
              duration_sec: 120,
              file: '_assets/bgm/neon_hyperdrive.mp3',
              license: 'CC0-1.0',
              preview_url: '/api/assets/bgm/neon_hyperdrive',
            },
          ],
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      ),
    );
    vi.stubGlobal('fetch', fetchMock);

    const items = await fetchBgmCatalog(true);
    expect(items).toHaveLength(1);
    expect(items[0].preview_url).toBe('/api/assets/bgm/neon_hyperdrive');
    expect(formatBgmLabel('neon_hyperdrive', items)).toBe('霓虹超频（动态曲目）');

    const audioSpy = vi.fn();
    vi.stubGlobal(
      'Audio',
      class {
        volume = 1;
        src = '';
        pause = vi.fn();
        currentTime = 0;
        play = vi.fn().mockResolvedValue(undefined);
        constructor(url: string) {
          this.src = url;
          audioSpy(url);
        }
      },
    );

    const onChange = vi.fn();
    render(
      <BgmPicker
        value=""
        onChange={onChange}
        defaultBgm="neon_hyperdrive"
      />,
    );

    await waitFor(() => {
      expect(screen.getAllByText('霓虹超频（动态曲目）').length).toBeGreaterThan(0);
    });
    // 摘要卡展示中文流派/情绪、BPM 与时长（不暴露 raw snake_case）
    expect(screen.getByText('合成器浪潮 · 赛博 · 138 BPM · 2:00')).toBeInTheDocument();

    // 打开曲库弹窗进行试听与选用
    fireEvent.click(screen.getByTestId('open-bgm-picker'));

    // Preview button uses backend preview_url directly
    fireEvent.click(screen.getByRole('button', { name: '试听 霓虹超频（动态曲目）' }));
    expect(audioSpy).toHaveBeenCalledWith('/api/assets/bgm/neon_hyperdrive');

    const chooseBtn = screen.getByRole('button', { name: '选用 霓虹超频（动态曲目）' });
    fireEvent.click(chooseBtn);
    expect(onChange).toHaveBeenCalledWith('neon_hyperdrive');
  });

  it('aligns TemplatePicker v2 with real full-list backend Recommendations (reasons[]) and filters matched items only', () => {
    seedCatalog(TEST_CATALOG);
    // Realistic Go templatespec.RecommendTemplates output: ALL visible templates returned,
    // only matched ones carry non-empty `reasons: string[]`.
    const recommendations: TemplateRecommendation[] = [
      {
        template_id: 'pro-cast-16x9',
        score: 1.75,
        reasons: ['scene_match:astral_drop', 'role_affinity:steady_support'],
      },
      {
        template_id: 'cinema-combat-16x9',
        score: 1.25,
      },
      {
        template_id: 'phonk-montage-9x16',
        score: 1.0,
        reasons: [],
      },
    ];
    const onSelect = vi.fn();

    render(
      <TemplatePicker
        open
        templates={TEST_TEMPLATES}
        selectedId="pro-cast-16x9"
        premiumTemplateIds={['phonk-montage-9x16']}
        recommendations={recommendations}
        onSelect={onSelect}
        onClose={vi.fn()}
      />,
    );

    // Only the 1 template with non-empty reasons gets a recommendation badge & count
    expect(screen.getByTestId('template-filter-recommended')).toHaveTextContent('本局智能推荐 (1)');
    expect(screen.getByTestId('template-rec-badge-pro-cast-16x9')).toHaveTextContent('推荐 #1');
    expect(screen.queryByTestId('template-rec-badge-cinema-combat-16x9')).not.toBeInTheDocument();
    expect(screen.queryByTestId('template-rec-badge-phonk-montage-9x16')).not.toBeInTheDocument();

    // Active template detail formats reasons[] with catalog scene name + role affinity
    expect(screen.getByTestId('template-active-rec-reason')).toHaveTextContent(
      '本局推荐 #1 · 匹配「星坠团控」 · 契合辅助节奏',
    );

    // Dynamic tag filter chip extracted from templates[].tags
    const phonkChip = screen.getByRole('button', { name: '#phonk' });
    fireEvent.click(phonkChip);
    expect(screen.getAllByText('Phonk 暗黑踩点 (9:16)').length).toBeGreaterThan(0);
    expect(screen.queryByText('电影级战斗混剪 (16:9)')).not.toBeInTheDocument();

    // Reset tag filter, then enable "only recommended" -> only matched pro-cast-16x9 remains!
    fireEvent.click(screen.getByRole('button', { name: '全部风格' }));
    fireEvent.click(screen.getByTestId('template-filter-recommended'));
    expect(screen.getAllByText('赛事纯享解说 (16:9)').length).toBeGreaterThan(0);
    expect(screen.queryByText('Phonk 暗黑踩点 (9:16)')).not.toBeInTheDocument();
    expect(screen.queryByText('电影级战斗混剪 (16:9)')).not.toBeInTheDocument();
  });

  it('reactively updates HeroPortrait and HighlightPreviewModal when /api/catalog resolves after cold start', async () => {
    resetCatalogForTest();

    let resolveFetch!: (res: Response) => void;
    const fetchMock = vi.fn(
      () =>
        new Promise<Response>((resolve) => {
          resolveFetch = resolve;
        }),
    );
    vi.stubGlobal('fetch', fetchMock);

    const preview: PreviewResponse = {
      match_id: 9001,
      steam32_id: 12345,
      hero_name: 'npc_dota_hero_cosmic_bard',
      hero_cn: '',
      kills: 5,
      deaths: 1,
      assists: 12,
      win: true,
      match_duration_sec: 1800,
      has_master_tape: false,
      cached: false,
      clips: [
        {
          id: 'clip-1',
          type: 'astral_drop',
          label: 'ASTRAL DROP',
          label_cn: '',
          start_tick: 3000,
          end_tick: 3450,
          start_sec: 100,
          end_sec: 115,
          score: 85,
        },
      ],
    };

    render(
      <div>
        <div data-testid="cold-portrait">
          <HeroPortrait heroId={999} />
        </div>
        <HighlightPreviewModal
          open
          matchId={9001}
          steam32Id={12345}
          preview={preview}
          previewStatus={null}
          loading={false}
          error=""
          dualExport={false}
          modeSummary="16:9"
          submitting={false}
          onClose={vi.fn()}
          onRefresh={vi.fn()}
          onSubmitSelected={vi.fn(async () => {})}
          onOpenLogin={vi.fn()}
        />
      </div>,
    );

    const coldPortrait = screen.getByTestId('cold-portrait');
    // Before /api/catalog resolves: HeroPortrait(heroId=999) falls back (no img), scene shows English label
    expect(coldPortrait.querySelector('img[src="/api/assets/heroes/cosmic_bard.png"]')).toBeNull();
    expect(screen.getAllByText('ASTRAL DROP').length).toBeGreaterThan(0);

    // Resolve /api/catalog asynchronously
    await act(async () => {
      resolveFetch(
        new Response(JSON.stringify(TEST_CATALOG), {
          status: 200,
          headers: { 'Content-Type': 'application/json', ETag: '"cold-start-v1"' },
        }),
      );
    });

    // Components reactively update without remounting!
    await waitFor(() => {
      expect(
        coldPortrait.querySelector('img[src="/api/assets/heroes/cosmic_bard.png"]'),
      ).not.toBeNull();
      expect(screen.getAllByText('星坠团控').length).toBeGreaterThan(0);
    });
  });

  it('renders Home dynamically from /api/templates and /api/showcase without hardcoded templates or heroes', async () => {
    seedCatalog(TEST_CATALOG);
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url.includes('/api/auth/me')) {
        return new Response(
          JSON.stringify({
            auth_enabled: false,
            authenticated: false,
            is_guest: false,
            guest_id: '',
            balance: 0,
            frozen: 0,
            unlimited_credits: false,
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.includes('/api/templates')) {
        return new Response(
          JSON.stringify({
            templates: [
              {
                id: 'brand-new-style-16x9',
                name: '全新动态模板 (16:9)',
                description: '完全由后端下发的全新风格',
                aspect: '16:9',
                width: 1920,
                height: 1080,
                fps: 60,
                is_default: true,
                tags: ['landscape', 'dynamic'],
              },
            ],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.includes('/api/showcase')) {
        return new Response(
          JSON.stringify({
            items: [
              {
                job_id: 'j_dyn_1',
                match_id: 999888,
                template_id: 'brand-new-style-16x9',
                hero_name: 'npc_dota_hero_cosmic_bard',
                kills: 11,
                deaths: 1,
                assists: 22,
                clip_count: 4,
                view_count: 100,
                like_count: 25,
                video_url: '/api/jobs/j_dyn_1/video',
                poster_url: '/api/jobs/j_dyn_1/poster',
                created_at: '2026-12-25T10:00:00Z',
              },
            ],
            total: 1,
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return new Response(JSON.stringify({ ok: true }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    });
    vi.stubGlobal('fetch', fetchMock);

    render(
      <MemoryRouter>
        <AuthProvider>
          <Home />
        </AuthProvider>
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(screen.getAllByText(/全新动态模板/).length).toBeGreaterThan(0);
    });
    expect(screen.getAllByText(/星界吟游诗人/).length).toBeGreaterThan(0);
  });
});

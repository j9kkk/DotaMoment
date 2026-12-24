import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter, Route, Routes, useLocation } from 'react-router-dom';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { AuthProvider } from '../context/AuthContext';
import { Navbar } from '../components/Navbar';
import { Home } from '../pages/Home';
import { heroPortraitURL, resolveHeroSlug } from '../utils/heroes';

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

function LocationEcho() {
  const loc = useLocation();
  return <div data-testid="studio-route-echo">{`${loc.pathname}${loc.search}`}</div>;
}

afterEach(() => {
  vi.restoreAllMocks();
});

describe('Home landing page & hero portrait utilities', () => {
  it('resolves Dota 2 hero portraits by id, npc name, and Chinese name', () => {
    expect(resolveHeroSlug({ heroId: 11 })).toBe('nevermore');
    expect(resolveHeroSlug({ heroName: 'npc_dota_hero_phantom_assassin' })).toBe('phantom_assassin');
    expect(resolveHeroSlug({ heroCn: '祈求者' })).toBe('invoker');
    expect(heroPortraitURL({ heroId: 1 })).toBe('/api/assets/heroes/antimage.png');
    expect(heroPortraitURL({})).toBe('');
  });

  it('renders cinematic landing page and navigates directly to /studio with steam32 & autorun=1', async () => {
    const user = userEvent.setup();

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input.toString();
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
          guest_quota: { day: '2026-12-23', used: 0, limit: 2, remaining: 2 },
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
      return jsonResponse({});
    });

    render(
      <MemoryRouter initialEntries={['/']}>
        <AuthProvider>
          <Routes>
            <Route path="/" element={<Home />} />
            <Route path="/studio" element={<LocationEcho />} />
          </Routes>
        </AuthProvider>
      </MemoryRouter>,
    );

    expect(await screen.findByTestId('home-landing')).toBeInTheDocument();
    expect(screen.getByText(/一键成片/)).toBeInTheDocument();

    const input = screen.getByLabelText('首页好友代码输入');
    await user.clear(input);
    await user.type(input, '172287252');
    await user.click(screen.getByRole('button', { name: /一键查战绩出片/ }));

    await waitFor(() => {
      expect(screen.getByTestId('studio-route-echo')).toHaveTextContent(
        '/studio?steam32=172287252&autorun=1',
      );
    });
  });

  it('keeps Navbar brand wordmark and container width consistent between / and /jobs', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input.toString();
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
      return jsonResponse({});
    });

    const { unmount } = render(
      <MemoryRouter initialEntries={['/']}>
        <AuthProvider>
          <Navbar />
        </AuthProvider>
      </MemoryRouter>,
    );

    expect(screen.getByText('DotaMoment')).toBeInTheDocument();
    expect(screen.queryByText('DOTAMOMENT')).not.toBeInTheDocument();
    const homeBar = document.querySelector('header > div');
    expect(homeBar?.className).toContain('max-w-[1220px]');
    unmount();

    render(
      <MemoryRouter initialEntries={['/jobs']}>
        <AuthProvider>
          <Navbar />
        </AuthProvider>
      </MemoryRouter>,
    );

    expect(screen.getByText('DotaMoment')).toBeInTheDocument();
    expect(screen.queryByText('DOTAMOMENT')).not.toBeInTheDocument();
    const jobsBar = document.querySelector('header > div');
    expect(jobsBar?.className).toContain('max-w-[1220px]');
    expect(jobsBar?.className).not.toContain('max-w-none');
  });
});

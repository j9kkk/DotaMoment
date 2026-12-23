import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';
import { AuthModal } from '../components/AuthModal';
import { AuthProvider, type AuthModalTab, useAuth } from '../context/AuthContext';

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

function ModalTrigger({ tab = 'login' }: { tab?: AuthModalTab }) {
  const { openAuthModal } = useAuth();
  return (
    <button type="button" onClick={() => openAuthModal(tab)}>
      打开弹窗
    </button>
  );
}

describe('AuthModal email registration and optional bindings', () => {
  it('registers a user via primary email and displays optional binding controls after login', async () => {
    const user = userEvent.setup();
    let loggedInUser: Record<string, unknown> | null = null;
    let registerPayload: Record<string, unknown> | null = null;
    let phonePayload: Record<string, unknown> | null = null;

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = (init?.method || 'GET').toUpperCase();

      if (url === '/api/auth/me') {
        return jsonResponse({
          auth_enabled: true,
          authenticated: Boolean(loggedInUser),
          is_guest: !loggedInUser,
          guest_id: loggedInUser ? '' : 'guest123456789012',
          user: loggedInUser,
          balance: loggedInUser ? 20 : 0,
          frozen: 0,
          subscription: null,
          guest_quota: { day: '2026-12-23', used: 0, limit: 2, remaining: 2 },
          features: {
            email_auth_enabled: true,
            dev_login_enabled: false,
            wechat_web_enabled: true,
            wechat_mp_enabled: false,
            payment_provider: 'sandbox',
          },
        });
      }

      if (url === '/api/auth/register' && method === 'POST') {
        registerPayload = JSON.parse(String(init?.body || '{}')) as Record<string, unknown>;
        loggedInUser = {
          user_id: 'u_email0001',
          email: String(registerPayload.email).toLowerCase(),
          email_verified: false,
          phone: '',
          has_password: true,
          wechat_bound: false,
          role: 'user',
          nickname: String(registerPayload.nickname || 'player'),
          steam32_id: 0,
          referral_code: 'MAIL0001',
          status: 'active',
          created_at: '2026-12-23T00:00:00Z',
          updated_at: '2026-12-23T00:00:00Z',
        };
        return jsonResponse(
          {
            token: 'tok_email_1',
            expires_at: '2027-01-22T00:00:00Z',
            user: loggedInUser,
            is_new_user: true,
          },
          201,
        );
      }

      if (url === '/api/me/phone' && method === 'PATCH') {
        phonePayload = JSON.parse(String(init?.body || '{}')) as Record<string, unknown>;
        if (loggedInUser) {
          loggedInUser = { ...loggedInUser, phone: String(phonePayload.phone || '') };
        }
        return jsonResponse({ ok: true, phone: String(phonePayload.phone || '') });
      }

      return jsonResponse({ error: `unexpected ${method} ${url}` }, 404);
    });

    render(
      <AuthProvider>
        <ModalTrigger tab="login" />
        <AuthModal />
      </AuthProvider>,
    );

    await user.click(await screen.findByRole('button', { name: '打开弹窗' }));
    await user.click(screen.getByRole('tab', { name: '邮箱注册' }));

    await user.type(screen.getByLabelText('邮箱（主账号 ID）'), 'Player@Example.com');
    await user.type(screen.getByLabelText('设置密码（至少 8 位）'), 'StrongPass123!');
    await user.type(screen.getByLabelText('确认密码'), 'StrongPass123!');
    await user.type(screen.getByLabelText('昵称（可选）'), '幽鬼玩家');
    await user.click(screen.getByRole('button', { name: '注册并登录' }));

    await waitFor(() => {
      expect(registerPayload).toMatchObject({
        email: 'Player@Example.com',
        password: 'StrongPass123!',
        nickname: '幽鬼玩家',
      });
    });

    // Reopen modal in authenticated state to test optional phone binding
    await user.click(screen.getByRole('button', { name: '打开弹窗' }));
    expect(await screen.findByText('player@example.com')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: '扫码绑定微信' })).toBeEnabled();

    await user.type(screen.getByLabelText('手机号（可选绑定）'), '13800138000');
    await user.click(screen.getByRole('button', { name: '保存手机' }));

    await waitFor(() => {
      expect(phonePayload).toEqual({ phone: '13800138000' });
      expect(screen.getByText('已绑定手机号 13800138000')).toBeInTheDocument();
    });
  });

  it('displays unlimited credits and full admin privilege badge for admin in Billing page', async () => {
    const { MemoryRouter } = await import('react-router-dom');
    const { Billing } = await import('../pages/Billing');
    const { Navbar } = await import('../components/Navbar');

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/auth/me') {
        return jsonResponse({
          auth_enabled: true,
          authenticated: true,
          is_guest: false,
          guest_id: '',
          user: {
            user_id: 'u_superadmin',
            email: 'boss@example.com',
            role: 'admin',
            nickname: '站长',
            steam32_id: 0,
            referral_code: 'BOSS0001',
            status: 'active',
            created_at: '2026-12-23T00:00:00Z',
            updated_at: '2026-12-23T00:00:00Z',
          },
          balance: 0,
          frozen: 0,
          unlimited_credits: true,
          subscription: null,
          guest_quota: { day: '2026-12-23', used: 0, limit: 2, remaining: 2 },
          features: {
            email_auth_enabled: true,
            dev_login_enabled: false,
            wechat_web_enabled: false,
            wechat_mp_enabled: false,
            payment_provider: 'sandbox',
          },
        });
      }
      if (url === '/api/billing/plans') {
        return jsonResponse({ plans: [], pricing: { signup_bonus_credits: 20 } });
      }
      if (url === '/api/billing/balance') {
        return jsonResponse({
          user_id: 'u_superadmin',
          balance: 0,
          frozen: 0,
          unlimited_credits: true,
          total_earned: 0,
          total_spent: 0,
          subscription: null,
        });
      }
      if (url.startsWith('/api/billing/ledger') || url.startsWith('/api/billing/orders')) {
        return jsonResponse({ items: [], total: 0 });
      }
      if (url === '/api/me/referral') {
        return jsonResponse({
          referral_code: 'BOSS0001',
          share_url: '/?ref=BOSS0001',
          referred_by: '',
          reward_inviter: 20,
          reward_invitee: 10,
          stats: { invited_count: 0, rewarded_count: 0, total_earned_credits: 0 },
        });
      }
      return jsonResponse({});
    });

    render(
      <MemoryRouter initialEntries={['/billing']}>
        <AuthProvider>
          <Navbar />
          <Billing />
        </AuthProvider>
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(screen.getByText('★ 管理员最高权限')).toBeInTheDocument();
      expect(screen.getAllByText('∞ 无限').length).toBeGreaterThanOrEqual(2);
      expect(screen.getByText('管理员全特权')).toBeInTheDocument();
    });
  });

  it('sends verification code and submits email registration with code when email_verify_required is true', async () => {
    const user = userEvent.setup();
    let sendCodePayload: Record<string, unknown> | null = null;
    let registerPayload: Record<string, unknown> | null = null;
    let loggedInUser: Record<string, unknown> | null = null;

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = (init?.method || 'GET').toUpperCase();

      if (url === '/api/auth/me') {
        return jsonResponse({
          auth_enabled: true,
          authenticated: Boolean(loggedInUser),
          is_guest: !loggedInUser,
          guest_id: loggedInUser ? '' : 'guest_verify_1',
          user: loggedInUser,
          balance: loggedInUser ? 20 : 0,
          frozen: 0,
          subscription: null,
          guest_quota: { day: '2026-12-23', used: 0, limit: 2, remaining: 2 },
          features: {
            email_auth_enabled: true,
            email_verify_required: true,
            email_provider: 'sandbox',
            dev_login_enabled: false,
            wechat_web_enabled: false,
            wechat_mp_enabled: false,
            payment_provider: 'sandbox',
          },
        });
      }

      if (url === '/api/auth/email/send-code' && method === 'POST') {
        sendCodePayload = JSON.parse(String(init?.body || '{}')) as Record<string, unknown>;
        return jsonResponse({
          ok: true,
          expires_in: 600,
          cooldown_sec: 60,
          sandbox_code: '654321',
        });
      }

      if (url === '/api/auth/register' && method === 'POST') {
        registerPayload = JSON.parse(String(init?.body || '{}')) as Record<string, unknown>;
        loggedInUser = {
          user_id: 'u_verified01',
          email: String(registerPayload.email).toLowerCase(),
          email_verified: true,
          has_password: true,
          wechat_bound: false,
          role: 'user',
          nickname: '验证玩家',
          steam32_id: 0,
          referral_code: 'VERI0001',
          status: 'active',
          created_at: '2026-12-23T00:00:00Z',
          updated_at: '2026-12-23T00:00:00Z',
        };
        return jsonResponse(
          {
            token: 'tok_ver_1',
            expires_at: '2027-01-22T00:00:00Z',
            user: loggedInUser,
            is_new_user: true,
          },
          201,
        );
      }

      return jsonResponse({ error: `unexpected ${method} ${url}` }, 404);
    });

    render(
      <AuthProvider>
        <ModalTrigger tab="register" />
        <AuthModal />
      </AuthProvider>,
    );

    await user.click(await screen.findByRole('button', { name: '打开弹窗' }));
    await user.type(screen.getByLabelText('邮箱（主账号 ID）'), 'verify@example.com');
    await user.click(screen.getByRole('button', { name: '发送验证码' }));

    await waitFor(() => {
      expect(sendCodePayload).toEqual({ email: 'verify@example.com', purpose: 'register' });
      expect(screen.getByText('654321')).toBeInTheDocument();
    });

    await user.type(screen.getByLabelText('邮箱验证码（必填）'), '654321');
    await user.type(screen.getByLabelText('设置密码（至少 8 位）'), 'StrongPass123!');
    await user.type(screen.getByLabelText('确认密码'), 'StrongPass123!');
    await user.click(screen.getByRole('button', { name: '注册并登录' }));

    await waitFor(() => {
      expect(registerPayload).toMatchObject({
        email: 'verify@example.com',
        password: 'StrongPass123!',
        code: '654321',
      });
    });
  });

  it('completes forgot-password reset flow and returns to login tab', async () => {
    const user = userEvent.setup();
    let sendCodePayload: Record<string, unknown> | null = null;
    let resetPayload: Record<string, unknown> | null = null;

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = (init?.method || 'GET').toUpperCase();

      if (url === '/api/auth/me') {
        return jsonResponse({
          auth_enabled: true,
          authenticated: false,
          is_guest: true,
          guest_id: 'guest_reset_1',
          user: null,
          balance: 0,
          frozen: 0,
          subscription: null,
          guest_quota: { day: '2026-12-23', used: 0, limit: 2, remaining: 2 },
          features: {
            email_auth_enabled: true,
            email_verify_required: true,
            email_provider: 'sandbox',
            dev_login_enabled: false,
            wechat_web_enabled: false,
            wechat_mp_enabled: false,
            payment_provider: 'sandbox',
          },
        });
      }

      if (url === '/api/auth/email/send-code' && method === 'POST') {
        sendCodePayload = JSON.parse(String(init?.body || '{}')) as Record<string, unknown>;
        return jsonResponse({
          ok: true,
          expires_in: 600,
          cooldown_sec: 60,
          sandbox_code: '987654',
        });
      }

      if (url === '/api/auth/reset-password' && method === 'POST') {
        resetPayload = JSON.parse(String(init?.body || '{}')) as Record<string, unknown>;
        return jsonResponse({ ok: true, revoked_sessions: 2 });
      }

      return jsonResponse({ error: `unexpected ${method} ${url}` }, 404);
    });

    render(
      <AuthProvider>
        <ModalTrigger tab="login" />
        <AuthModal />
      </AuthProvider>,
    );

    await user.click(await screen.findByRole('button', { name: '打开弹窗' }));
    await user.click(screen.getByRole('button', { name: '忘记密码？' }));

    await user.type(screen.getByLabelText('注册邮箱'), 'forgot@example.com');
    await user.click(screen.getByRole('button', { name: '发送重置码' }));

    await waitFor(() => {
      expect(sendCodePayload).toEqual({ email: 'forgot@example.com', purpose: 'reset_password' });
      expect(screen.getByText('987654')).toBeInTheDocument();
    });

    await user.type(screen.getByLabelText('邮箱重置码'), '987654');
    await user.type(screen.getByLabelText('新密码（至少 8 位）'), 'NewSecret999!');
    await user.type(screen.getByLabelText('确认新密码'), 'NewSecret999!');
    await user.click(screen.getByRole('button', { name: '重置密码' }));

    await waitFor(() => {
      expect(resetPayload).toEqual({
        email: 'forgot@example.com',
        code: '987654',
        new_password: 'NewSecret999!',
      });
      expect(screen.getByText(/密码已重置（已下线 2 个旧会话）/)).toBeInTheDocument();
      expect(screen.getByRole('tab', { name: '邮箱登录' })).toHaveAttribute('aria-selected', 'true');
    });
  });

  it('manages sessions, updates profile nickname, and supports self-service account deletion', async () => {
    const user = userEvent.setup();
    let currentUser: Record<string, unknown> | null = {
      user_id: 'u_life001',
      email: 'life@example.com',
      email_verified: true,
      phone: '',
      has_password: true,
      wechat_bound: false,
      role: 'user',
      nickname: '旧昵称',
      steam32_id: 0,
      referral_code: 'LIFE0001',
      status: 'active',
      created_at: '2026-12-23T00:00:00Z',
      updated_at: '2026-12-23T00:00:00Z',
    };
    let sessions = [
      {
        session_id: 'cur0000000000001',
        client_type: 'web',
        user_agent: 'Chrome/130',
        client_ip: '127.0.0.1',
        is_current: true,
        created_at: '2026-12-23T08:00:00Z',
        last_seen_at: '2026-12-23T10:00:00Z',
        expires_at: '2027-01-22T08:00:00Z',
      },
      {
        session_id: 'oth0000000000002',
        client_type: 'miniprogram',
        user_agent: 'WeChat/8.0',
        client_ip: '10.0.0.2',
        is_current: false,
        created_at: '2026-12-22T08:00:00Z',
        last_seen_at: '2026-12-22T09:00:00Z',
        expires_at: '2027-01-21T08:00:00Z',
      },
    ];
    let revokeOthersCalled = false;
    let profilePayload: Record<string, unknown> | null = null;
    let deletePayload: Record<string, unknown> | null = null;

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = (init?.method || 'GET').toUpperCase();

      if (url === '/api/auth/me') {
        return jsonResponse({
          auth_enabled: true,
          authenticated: Boolean(currentUser),
          is_guest: !currentUser,
          guest_id: currentUser ? '' : 'guest_after_del',
          user: currentUser,
          balance: currentUser ? 50 : 0,
          frozen: 0,
          subscription: null,
          guest_quota: { day: '2026-12-23', used: 0, limit: 2, remaining: 2 },
          features: {
            email_auth_enabled: true,
            email_verify_required: false,
            email_provider: 'sandbox',
            dev_login_enabled: false,
            wechat_web_enabled: false,
            wechat_mp_enabled: false,
            payment_provider: 'sandbox',
          },
        });
      }

      if (url === '/api/me/sessions' && method === 'GET') {
        return jsonResponse({ items: sessions });
      }

      if (url === '/api/me/sessions/revoke-others' && method === 'POST') {
        revokeOthersCalled = true;
        const removed = sessions.filter((s) => !s.is_current).length;
        sessions = sessions.filter((s) => s.is_current);
        return jsonResponse({ ok: true, revoked: removed });
      }

      if (url === '/api/me/profile' && method === 'PATCH') {
        profilePayload = JSON.parse(String(init?.body || '{}')) as Record<string, unknown>;
        if (currentUser) {
          currentUser = { ...currentUser, nickname: String(profilePayload.nickname || '') };
        }
        return jsonResponse({ ok: true, user: currentUser });
      }

      if (url === '/api/me' && method === 'DELETE') {
        deletePayload = JSON.parse(String(init?.body || '{}')) as Record<string, unknown>;
        currentUser = null;
        return jsonResponse({ ok: true });
      }

      return jsonResponse({ error: `unexpected ${method} ${url}` }, 404);
    });

    render(
      <AuthProvider>
        <ModalTrigger tab="sessions" />
        <AuthModal />
      </AuthProvider>,
    );

    await user.click(await screen.findByRole('button', { name: '打开弹窗' }));

    // 1) 登录设备列表 & 下线其他全部设备
    await waitFor(() => {
      expect(screen.getByText('当前设备')).toBeInTheDocument();
      expect(screen.getByText('10.0.0.2')).toBeInTheDocument();
    });

    await user.click(screen.getByRole('button', { name: '下线其他全部设备' }));
    await waitFor(() => {
      expect(revokeOthersCalled).toBe(true);
      expect(screen.getByText('已下线其他 1 台设备')).toBeInTheDocument();
      expect(screen.queryByText('10.0.0.2')).not.toBeInTheDocument();
    });

    // 2) 资料与安全 -> 更新昵称
    await user.click(screen.getByRole('tab', { name: '资料与安全' }));
    const nickInput = screen.getByLabelText('昵称');
    await user.clear(nickInput);
    await user.type(nickInput, '全新天辉大哥');
    await user.click(screen.getByRole('button', { name: '保存昵称' }));

    await waitFor(() => {
      expect(profilePayload).toEqual({ nickname: '全新天辉大哥' });
      expect(screen.getByText('昵称已更新为「全新天辉大哥」')).toBeInTheDocument();
    });

    // 3) 自助注销账号
    await user.click(screen.getByRole('button', { name: '注销账号' }));
    await user.type(screen.getByLabelText('当前登录密码'), 'CurrentPass123!');
    await user.type(screen.getByLabelText('输入 DELETE 确认注销'), 'DELETE');
    await user.click(screen.getByRole('button', { name: '确认永久注销' }));

    await waitFor(() => {
      expect(deletePayload).toEqual({
        password: 'CurrentPass123!',
        confirm: 'DELETE',
      });
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    });
  });
});

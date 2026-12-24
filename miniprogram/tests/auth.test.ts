import { afterEach, describe, expect, it, vi } from 'vitest';
import type { AuthMeResponse, User } from '../miniprogram/types/api';
import {
  bindMiniprogramToCurrentAccount,
  bindReferral,
  devLogin,
  ensureLogin,
  getPendingRefCode,
  getStoredSteam32,
  getStoredToken,
  loginWithEmail,
  logout,
  resetAuthManagerState,
  savePendingRefCode,
  updateSteam32,
} from '../miniprogram/services/auth';
import { STORAGE_KEYS } from '../miniprogram/services/config';
import type { WxAdapter, WxRequestOptions, WxRequestResponse } from '../miniprogram/services/wx_adapter';

const MOCK_USER: User = {
  user_id: 'u_mp_001',
  role: 'user',
  nickname: '影魔绝活哥',
  steam32_id: 139876032,
  referral_code: 'DM8888',
  referred_by: '',
  status: 'active',
  created_at: '2026-12-19T10:00:00Z',
  updated_at: '2026-12-19T10:00:00Z',
};

function makeAuthMe(overrides: Partial<AuthMeResponse> = {}): AuthMeResponse {
  return {
    auth_enabled: true,
    authenticated: false,
    is_guest: true,
    guest_id: 'g_1',
    user: null,
    balance: 0,
    frozen: 0,
    subscription: null,
    guest_quota: { day: '2026-12-19', used: 0, limit: 1, remaining: 1 },
    features: {
      dev_login_enabled: true,
      wechat_web_enabled: false,
      wechat_mp_enabled: true,
      payment_provider: 'sandbox',
      notify_provider: 'sandbox',
      subscribe_template_id: 'tpl_done_1',
    },
    ...overrides,
  };
}

function createAuthMockAdapter(
  handler: (opts: WxRequestOptions) => WxRequestResponse<unknown>,
  initialStorage: Record<string, string> = {},
) {
  const store = new Map<string, string>(Object.entries(initialStorage));
  const requestSpy = vi.fn(async <T>(opts: WxRequestOptions) => handler(opts) as WxRequestResponse<T>);
  const loginSpy = vi.fn(async () => ({ code: 'wx_code_999' }));

  const adapter: WxAdapter = {
    request: requestSpy as WxAdapter['request'],
    login: loginSpy,
    downloadFile: vi.fn(async () => ({ tempFilePath: '', statusCode: 200 })),
    saveVideoToPhotosAlbum: vi.fn(async () => undefined),
    requestPayment: vi.fn(async () => undefined),
    requestSubscribeMessage: vi.fn(async () => ({})),
    showModal: vi.fn(async () => ({ confirm: true, cancel: false })),
    showToast: vi.fn(async () => undefined),
    showLoading: vi.fn(async () => undefined),
    hideLoading: vi.fn(),
    openSetting: vi.fn(async () => ({ authSetting: {} })),
    getSetting: vi.fn(async () => ({ authSetting: {} })),
    setClipboardData: vi.fn(async () => undefined),
    getStorageSync: (k: string) => store.get(k) || '',
    setStorageSync: (k: string, v: string) => {
      store.set(k, v);
    },
    removeStorageSync: (k: string) => {
      store.delete(k);
    },
  };

  return { adapter, store, requestSpy, loginSpy };
}

describe('services/auth', () => {
  const originalGetApp = (globalThis as Record<string, unknown>).getApp;

  afterEach(() => {
    resetAuthManagerState();
    if (originalGetApp === undefined) {
      delete (globalThis as Record<string, unknown>).getApp;
    } else {
      (globalThis as Record<string, unknown>).getApp = originalGetApp;
    }
  });
  it('runs wx.login -> POST /api/auth/wechat/miniprogram with pendingRefCode and consumes it', async () => {
    let meCalls = 0;
    const { adapter, requestSpy, loginSpy } = createAuthMockAdapter(
      (opts) => {
        if (opts.url.endsWith('/api/auth/me')) {
          meCalls += 1;
          if (meCalls === 1) {
            return { statusCode: 200, data: makeAuthMe({ authenticated: false }), header: {} };
          }
          return {
            statusCode: 200,
            data: makeAuthMe({
              authenticated: true,
              is_guest: false,
              user: { ...MOCK_USER, referred_by: 'u_inviter' },
              balance: 30,
            }),
            header: {},
          };
        }
        if (opts.url.endsWith('/api/auth/wechat/miniprogram')) {
          return {
            statusCode: 200,
            data: {
              token: 'mp_session_tok_1',
              expires_at: '2026-12-26T10:00:00Z',
              user: MOCK_USER,
              is_new_user: true,
            },
            header: {},
          };
        }
        throw new Error(`unexpected url: ${opts.url}`);
      },
      { [STORAGE_KEYS.API_BASE_URL]: 'https://api.test.local' },
    );

    const res = await ensureLogin(adapter, 'ref777');

    expect(loginSpy).toHaveBeenCalledTimes(1);
    expect(res.loggedInNow).toBe(true);
    expect(res.isNewUser).toBe(true);
    expect(res.me.authenticated).toBe(true);
    expect(res.me.balance).toBe(30);
    expect(getStoredToken(adapter)).toBe('mp_session_tok_1');
    expect(getPendingRefCode(adapter)).toBe('');
    expect(getStoredSteam32(adapter)).toBe(139876032);

    const mpCall = requestSpy.mock.calls.find((c) => c[0].url.endsWith('/api/auth/wechat/miniprogram'));
    expect(mpCall).toBeDefined();
    expect(mpCall?.[0].data).toEqual({
      code: 'wx_code_999',
      referral_code: 'REF777',
    });
  });

  it('signals devLogin fallback when wechat_mp_enabled is false and dev_login_enabled is true', async () => {
    const { adapter, loginSpy } = createAuthMockAdapter((opts) => {
      if (opts.url.endsWith('/api/auth/me')) {
        return {
          statusCode: 200,
          data: makeAuthMe({
            authenticated: false,
            features: {
              dev_login_enabled: true,
              wechat_web_enabled: false,
              wechat_mp_enabled: false,
              payment_provider: 'sandbox',
            },
          }),
          header: {},
        };
      }
      throw new Error(`unexpected url: ${opts.url}`);
    });

    const res = await ensureLogin(adapter);
    expect(loginSpy).not.toHaveBeenCalled();
    expect(res.loggedInNow).toBe(false);
    expect(res.canDevLoginFallback).toBe(true);
  });

  it('devLogin persists token and consumes pending referral code', async () => {
    const { adapter, requestSpy } = createAuthMockAdapter((opts) => {
      if (opts.url.endsWith('/api/auth/dev-login')) {
        return {
          statusCode: 200,
          data: { token: 'dev_tok_42', expires_at: '2026-12-26T00:00:00Z', user: MOCK_USER },
          header: {},
        };
      }
      if (opts.url.endsWith('/api/me/referral/bind')) {
        return {
          statusCode: 200,
          data: { ok: true, inviter_user_id: 'u_inviter', inviter_nickname: '老铁' },
          header: {},
        };
      }
      throw new Error(`unexpected url: ${opts.url}`);
    });

    savePendingRefCode('friend01', adapter);
    const res = await devLogin({ username: 'sandbox_u1', initial_credits: 50 }, adapter);

    expect(res.token).toBe('dev_tok_42');
    expect(getStoredToken(adapter)).toBe('dev_tok_42');
    expect(getPendingRefCode(adapter)).toBe('');

    const bindCall = requestSpy.mock.calls.find((c) => c[0].url.endsWith('/api/me/referral/bind'));
    expect(bindCall?.[0].data).toEqual({ referral_code: 'FRIEND01' });
  });

  it('updateSteam32 and bindReferral hit exact REST endpoints and update local storage', async () => {
    const { adapter, requestSpy } = createAuthMockAdapter(
      (opts) => {
        if (opts.url.endsWith('/api/me/steam32')) {
          return { statusCode: 200, data: { ok: true, steam32_id: 98765432 }, header: {} };
        }
        if (opts.url.endsWith('/api/me/referral/bind')) {
          return {
            statusCode: 200,
            data: { ok: true, inviter_user_id: 'u_9', inviter_nickname: '卡尔大神' },
            header: {},
          };
        }
        if (opts.url.endsWith('/api/auth/logout')) {
          return { statusCode: 200, data: { ok: true }, header: {} };
        }
        throw new Error(`unexpected url: ${opts.url}`);
      },
      { [STORAGE_KEYS.TOKEN]: 'tok_live' },
    );

    const steamRes = await updateSteam32(98765432, adapter);
    expect(steamRes).toEqual({ ok: true, steam32_id: 98765432 });
    expect(getStoredSteam32(adapter)).toBe(98765432);

    const refRes = await bindReferral('  dm9999 ', adapter);
    expect(refRes.ok).toBe(true);
    expect(refRes.inviter_nickname).toBe('卡尔大神');

    const steamCall = requestSpy.mock.calls[0][0];
    expect(steamCall.method).toBe('PATCH');
    expect(steamCall.data).toEqual({ steam32_id: 98765432 });

    const refCall = requestSpy.mock.calls[1][0];
    expect(refCall.method).toBe('POST');
    expect(refCall.data).toEqual({ referral_code: 'DM9999' });

    await logout(adapter);
    expect(getStoredToken(adapter)).toBe('');
  });

  it('deduplicates 3 concurrent cold-start ensureLogin calls into a single wx.login flight', async () => {
    let meCalls = 0;
    let mpCalls = 0;
    const globalData: { me: AuthMeResponse | null; loginPromise: unknown } = {
      me: null,
      loginPromise: null,
    };
    (globalThis as Record<string, unknown>).getApp = () => ({ globalData });

    const { adapter, loginSpy } = createAuthMockAdapter(
      (opts) => {
        if (opts.url.endsWith('/api/auth/me')) {
          meCalls += 1;
          if (meCalls === 1) {
            return { statusCode: 200, data: makeAuthMe({ authenticated: false }), header: {} };
          }
          return {
            statusCode: 200,
            data: makeAuthMe({
              authenticated: true,
              is_guest: false,
              user: MOCK_USER,
              balance: 88,
            }),
            header: {},
          };
        }
        if (opts.url.endsWith('/api/auth/wechat/miniprogram')) {
          mpCalls += 1;
          return {
            statusCode: 200,
            data: {
              token: 'mp_sf_tok',
              expires_at: '2026-12-26T10:00:00Z',
              user: MOCK_USER,
              is_new_user: false,
            },
            header: {},
          };
        }
        throw new Error(`unexpected url: ${opts.url}`);
      },
      { [STORAGE_KEYS.API_BASE_URL]: 'https://api.test.local' },
    );

    const [r1, r2, r3] = await Promise.all([
      ensureLogin({ adapter }),
      ensureLogin({ adapter }),
      ensureLogin({ adapter }),
    ]);

    expect(loginSpy).toHaveBeenCalledTimes(1);
    expect(mpCalls).toBe(1);
    expect(meCalls).toBe(2); // initial /me + fresh /me after login
    expect(r1.me.balance).toBe(88);
    expect(r2.me.balance).toBe(88);
    expect(r3.me.balance).toBe(88);
    expect(globalData.me?.balance).toBe(88);

    // Subsequent non-force call reuses cached auth without hitting network again
    await ensureLogin({ adapter });
    expect(meCalls).toBe(2);

    // Force refresh hits /api/auth/me again and syncs app.globalData.me
    await ensureLogin({ adapter, force: true });
    expect(meCalls).toBe(3);
  });

  it('shows banned modal and skips wx.login when auth_error is USER_BANNED', async () => {
    const globalData: { me: AuthMeResponse | null } = { me: null };
    (globalThis as Record<string, unknown>).getApp = () => ({ globalData });

    const { adapter, loginSpy } = createAuthMockAdapter((opts) => {
      if (opts.url.endsWith('/api/auth/me')) {
        return {
          statusCode: 200,
          data: makeAuthMe({
            authenticated: false,
            is_guest: false,
            auth_error: 'USER_BANNED',
          }),
          header: {},
        };
      }
      throw new Error(`unexpected url: ${opts.url}`);
    });

    const res = await ensureLogin({ adapter });
    expect(res.me.auth_error).toBe('USER_BANNED');
    expect(loginSpy).not.toHaveBeenCalled();
    expect(adapter.showModal).toHaveBeenCalledTimes(1);
    expect(vi.mocked(adapter.showModal).mock.calls[0][0].title).toContain('封禁');
    expect(globalData.me?.auth_error).toBe('USER_BANNED');
  });

  it('clears dm_mp_token and app.globalData.me when auth_error is SESSION_EXPIRED', async () => {
    const globalData: { me: AuthMeResponse | null; loginPromise: unknown } = {
      me: makeAuthMe({ authenticated: true, user: MOCK_USER }),
      loginPromise: Promise.resolve(null),
    };
    (globalThis as Record<string, unknown>).getApp = () => ({ globalData });

    const { adapter, store } = createAuthMockAdapter(
      (opts) => {
        if (opts.url.endsWith('/api/auth/me')) {
          return {
            statusCode: 200,
            data: makeAuthMe({
              authenticated: false,
              is_guest: true,
              auth_error: 'SESSION_EXPIRED',
              features: {
                dev_login_enabled: true,
                wechat_web_enabled: false,
                wechat_mp_enabled: false,
                payment_provider: 'sandbox',
              },
            }),
            header: {},
          };
        }
        throw new Error(`unexpected url: ${opts.url}`);
      },
      { [STORAGE_KEYS.TOKEN]: 'expired_session_tok' },
    );

    const res = await ensureLogin({ adapter, force: true });
    expect(res.me.auth_error).toBe('SESSION_EXPIRED');
    expect(store.has(STORAGE_KEYS.TOKEN)).toBe(false);
    expect(globalData.me).toBeNull();
  });

  it('loginWithEmail persists token, refreshes /api/auth/me, and syncs globalData.me', async () => {
    const globalData: { me: AuthMeResponse | null; loginPromise: unknown } = {
      me: null,
      loginPromise: null,
    };
    (globalThis as Record<string, unknown>).getApp = () => ({ globalData });

    const emailUser: User = {
      ...MOCK_USER,
      user_id: 'u_web_01',
      email: 'pro@dota.test',
      wechat_bound: false,
      steam32_id: 22334455,
    };

    const { adapter, requestSpy } = createAuthMockAdapter((opts) => {
      if (opts.url.endsWith('/api/auth/login') && opts.method === 'POST') {
        expect(opts.data).toEqual({ email: 'pro@dota.test', password: 'Password123' });
        return {
          statusCode: 200,
          data: {
            token: 'email_tok_88',
            expires_at: '2026-12-30T00:00:00Z',
            user: emailUser,
          },
          header: {},
        };
      }
      if (opts.url.endsWith('/api/auth/me')) {
        return {
          statusCode: 200,
          data: makeAuthMe({
            authenticated: true,
            is_guest: false,
            user: emailUser,
            balance: 250,
            unlimited_credits: true,
          }),
          header: {},
        };
      }
      throw new Error(`unexpected url: ${opts.url}`);
    });

    const res = await loginWithEmail('  pro@dota.test ', 'Password123', adapter);
    expect(res.token).toBe('email_tok_88');
    expect(res.me.authenticated).toBe(true);
    expect(res.me.unlimited_credits).toBe(true);
    expect(getStoredToken(adapter)).toBe('email_tok_88');
    expect(getStoredSteam32(adapter)).toBe(22334455);
    expect(globalData.me?.user?.email).toBe('pro@dota.test');
    expect(requestSpy.mock.calls.map((c) => c[0].url)).toEqual([
      expect.stringContaining('/api/auth/login'),
      expect.stringContaining('/api/auth/me'),
    ]);
  });

  it('bindMiniprogramToCurrentAccount exchanges wx.login code and force-refreshes /api/auth/me', async () => {
    const globalData: { me: AuthMeResponse | null; loginPromise: unknown } = {
      me: null,
      loginPromise: null,
    };
    (globalThis as Record<string, unknown>).getApp = () => ({ globalData });

    const boundUser: User = {
      ...MOCK_USER,
      email: 'pro@dota.test',
      wechat_bound: true,
    };

    const { adapter, requestSpy, loginSpy } = createAuthMockAdapter(
      (opts) => {
        if (opts.url.endsWith('/api/me/wechat/bind-miniprogram') && opts.method === 'POST') {
          expect(opts.data).toEqual({ code: 'wx_code_999' });
          return {
            statusCode: 200,
            data: { ok: true, user: boundUser },
            header: {},
          };
        }
        if (opts.url.endsWith('/api/auth/me')) {
          return {
            statusCode: 200,
            data: makeAuthMe({
              authenticated: true,
              is_guest: false,
              user: boundUser,
              balance: 180,
            }),
            header: {},
          };
        }
        throw new Error(`unexpected url: ${opts.url}`);
      },
      { [STORAGE_KEYS.TOKEN]: 'email_tok_88' },
    );

    const res = await bindMiniprogramToCurrentAccount(adapter);
    expect(loginSpy).toHaveBeenCalledTimes(1);
    expect(res.ok).toBe(true);
    expect(res.user.wechat_bound).toBe(true);
    expect(res.me.user?.wechat_bound).toBe(true);
    expect(globalData.me?.user?.wechat_bound).toBe(true);
    expect(requestSpy.mock.calls.some((c) => c[0].url.endsWith('/api/me/wechat/bind-miniprogram'))).toBe(true);
  });

  it('logout clears token, auth cache, and app.globalData.me', async () => {
    const globalData: { me: AuthMeResponse | null; loginPromise: unknown } = {
      me: makeAuthMe({ authenticated: true, user: MOCK_USER }),
      loginPromise: Promise.resolve(null),
    };
    (globalThis as Record<string, unknown>).getApp = () => ({ globalData });

    const { adapter } = createAuthMockAdapter(
      (opts) => {
        if (opts.url.endsWith('/api/auth/logout') && opts.method === 'POST') {
          return { statusCode: 200, data: { ok: true }, header: {} };
        }
        throw new Error(`unexpected url: ${opts.url}`);
      },
      { [STORAGE_KEYS.TOKEN]: 'tok_to_clear' },
    );

    const res = await logout(adapter);
    expect(res.ok).toBe(true);
    expect(getStoredToken(adapter)).toBe('');
    expect(globalData.me).toBeNull();
    expect(globalData.loginPromise).toBeNull();
  });
});

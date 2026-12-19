import { describe, expect, it, vi } from 'vitest';
import type { AuthMeResponse, User } from '../miniprogram/types/api';
import {
  bindReferral,
  devLogin,
  ensureLogin,
  getPendingRefCode,
  getStoredSteam32,
  getStoredToken,
  logout,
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
});

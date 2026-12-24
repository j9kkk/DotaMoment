import type {
  AuthMeResponse,
  BindMiniprogramRequest,
  BindMiniprogramResponse,
  BindReferralResponse,
  DevLoginRequest,
  DevLoginResponse,
  EmailAuthResponse,
  ReferralInfoResponse,
  User,
  WeChatMPLoginRequest,
  WeChatMPLoginResponse,
} from '../types/api';
import { STORAGE_KEYS } from './config';
import { onUnauthorized, request } from './request';
import { getDefaultAdapter, type WxAdapter } from './wx_adapter';

interface GlobalAuthHost extends Record<string, unknown> {
  me?: AuthMeResponse | null;
  loginPromise?: Promise<AuthMeResponse | null> | null;
}

let inflightLoginPromise: Promise<EnsureLoginResult> | null = null;
let inflightLoginAdapter: WxAdapter | null = null;
let lastAuthResult: EnsureLoginResult | null = null;
let lastAuthAdapter: WxAdapter | null = null;
let bannedNoticeShown = false;

function getGlobalAppData(): GlobalAuthHost | null {
  try {
    if (typeof getApp === 'function') {
      const app = getApp<GlobalAuthHost>();
      if (app && app.globalData) {
        return app.globalData;
      }
    }
  } catch {
    // getApp may be unavailable outside MiniProgram runtime or before App() init
  }
  return null;
}

function syncGlobalAuthMe(me: AuthMeResponse | null): void {
  const globalData = getGlobalAppData();
  if (globalData) {
    globalData.me = me;
    if (me === null) {
      globalData.loginPromise = null;
    }
  }
}

export function clearAuthCache(): void {
  lastAuthResult = null;
  lastAuthAdapter = null;
  bannedNoticeShown = false;
}

export function resetAuthManagerState(): void {
  inflightLoginPromise = null;
  inflightLoginAdapter = null;
  clearAuthCache();
}

onUnauthorized(() => {
  clearAuthCache();
  syncGlobalAuthMe(null);
});

export function getStoredToken(adapter: WxAdapter = getDefaultAdapter()): string {
  return adapter.getStorageSync(STORAGE_KEYS.TOKEN).trim();
}

export function setStoredToken(token: string, adapter: WxAdapter = getDefaultAdapter()): void {
  const clean = (token || '').trim();
  if (!clean) {
    adapter.removeStorageSync(STORAGE_KEYS.TOKEN);
    return;
  }
  adapter.setStorageSync(STORAGE_KEYS.TOKEN, clean);
}

export function clearStoredToken(adapter: WxAdapter = getDefaultAdapter()): void {
  adapter.removeStorageSync(STORAGE_KEYS.TOKEN);
}

export function getPendingRefCode(adapter: WxAdapter = getDefaultAdapter()): string {
  return adapter.getStorageSync(STORAGE_KEYS.PENDING_REF).trim().toUpperCase();
}

export function savePendingRefCode(
  refCode: string,
  adapter: WxAdapter = getDefaultAdapter(),
): void {
  const clean = refCode.trim().toUpperCase();
  if (!clean) return;
  adapter.setStorageSync(STORAGE_KEYS.PENDING_REF, clean);
}

export function clearPendingRefCode(adapter: WxAdapter = getDefaultAdapter()): void {
  adapter.removeStorageSync(STORAGE_KEYS.PENDING_REF);
}

export function getStoredSteam32(adapter: WxAdapter = getDefaultAdapter()): number {
  const raw = adapter.getStorageSync(STORAGE_KEYS.STEAM32).trim();
  const parsed = Number(raw);
  return Number.isInteger(parsed) && parsed > 0 ? parsed : 0;
}

export function saveStoredSteam32(
  steam32Id: number,
  adapter: WxAdapter = getDefaultAdapter(),
): void {
  if (Number.isInteger(steam32Id) && steam32Id > 0) {
    adapter.setStorageSync(STORAGE_KEYS.STEAM32, String(steam32Id));
  }
}

export function getAuthMe(adapter: WxAdapter = getDefaultAdapter()): Promise<AuthMeResponse> {
  return request<AuthMeResponse>('/api/auth/me', {}, adapter);
}

export function loginWithWeChatMP(
  req: WeChatMPLoginRequest,
  adapter: WxAdapter = getDefaultAdapter(),
): Promise<WeChatMPLoginResponse> {
  return request<WeChatMPLoginResponse>(
    '/api/auth/wechat/miniprogram',
    {
      method: 'POST',
      data: req,
      skipAuth: true,
    },
    adapter,
  );
}

export async function devLogin(
  req: DevLoginRequest,
  adapter: WxAdapter = getDefaultAdapter(),
): Promise<DevLoginResponse> {
  const res = await request<DevLoginResponse>(
    '/api/auth/dev-login',
    {
      method: 'POST',
      data: req,
      skipAuth: true,
    },
    adapter,
  );

  if (res.token) {
    setStoredToken(res.token, adapter);
  }
  if (res.user?.steam32_id > 0) {
    saveStoredSteam32(res.user.steam32_id, adapter);
  }

  const pendingRef = getPendingRefCode(adapter);
  if (pendingRef && !res.user?.referred_by) {
    try {
      await bindReferral(pendingRef, adapter);
    } catch {
      // Ignore referral conflict / invalid code on sandbox login
    } finally {
      clearPendingRefCode(adapter);
    }
  }

  clearAuthCache();
  syncGlobalAuthMe(null);
  return res;
}

export interface EmailLoginResult extends EmailAuthResponse {
  me: AuthMeResponse;
}

export interface BindMiniprogramResult {
  ok: boolean;
  user: User;
  me: AuthMeResponse;
}

export async function loginWithEmail(
  email: string,
  password: string,
  adapter: WxAdapter = getDefaultAdapter(),
): Promise<EmailLoginResult> {
  const cleanEmail = String(email || '').trim();
  if (!cleanEmail) {
    throw new Error('请输入邮箱地址');
  }
  if (!password) {
    throw new Error('请输入登录密码');
  }

  const res = await request<EmailAuthResponse>(
    '/api/auth/login',
    {
      method: 'POST',
      data: { email: cleanEmail, password },
      skipAuth: true,
    },
    adapter,
  );

  if (res.token) {
    setStoredToken(res.token, adapter);
  }
  if (res.user?.steam32_id > 0) {
    saveStoredSteam32(res.user.steam32_id, adapter);
  }

  const pendingRef = getPendingRefCode(adapter);
  if (pendingRef && !res.user?.referred_by) {
    try {
      await bindReferral(pendingRef, adapter);
    } catch {
      // Ignore referral conflict / invalid code on email login
    } finally {
      clearPendingRefCode(adapter);
    }
  }

  resetAuthManagerState();
  syncGlobalAuthMe(null);

  const me = await getAuthMe(adapter);
  syncGlobalAuthMe(me);
  if (me.authenticated) {
    lastAuthResult = {
      me,
      loggedInNow: true,
      isNewUser: Boolean(res.is_new_user),
      canDevLoginFallback: false,
    };
    lastAuthAdapter = adapter;
  }

  return {
    ...res,
    me,
  };
}

export async function bindMiniprogramToCurrentAccount(
  adapter: WxAdapter = getDefaultAdapter(),
  profile?: { nickname?: string; avatar_url?: string },
): Promise<BindMiniprogramResult> {
  const { code } = await adapter.login();
  const payload: BindMiniprogramRequest = { code };
  if (profile?.nickname) {
    payload.nickname = profile.nickname;
  }
  if (profile?.avatar_url) {
    payload.avatar_url = profile.avatar_url;
  }

  const res = await request<BindMiniprogramResponse>(
    '/api/me/wechat/bind-miniprogram',
    {
      method: 'POST',
      data: payload,
    },
    adapter,
  );

  resetAuthManagerState();
  syncGlobalAuthMe(null);
  const fresh = await ensureLogin({ adapter, force: true });

  return {
    ok: Boolean(res.ok),
    user: res.user,
    me: fresh.me,
  };
}

export async function logout(adapter: WxAdapter = getDefaultAdapter()): Promise<{ ok: boolean }> {
  try {
    return await request<{ ok: boolean }>('/api/auth/logout', { method: 'POST' }, adapter);
  } finally {
    clearStoredToken(adapter);
    resetAuthManagerState();
    syncGlobalAuthMe(null);
  }
}

export async function updateSteam32(
  steam32Id: number,
  adapter: WxAdapter = getDefaultAdapter(),
): Promise<{ ok: boolean; steam32_id: number }> {
  const res = await request<{ ok: boolean; steam32_id: number }>(
    '/api/me/steam32',
    {
      method: 'PATCH',
      data: { steam32_id: steam32Id },
    },
    adapter,
  );
  if (res.steam32_id > 0) {
    saveStoredSteam32(res.steam32_id, adapter);
  }
  return res;
}

export function getReferralInfo(
  adapter: WxAdapter = getDefaultAdapter(),
): Promise<ReferralInfoResponse> {
  return request<ReferralInfoResponse>('/api/me/referral', {}, adapter);
}

export function bindReferral(
  referralCode: string,
  adapter: WxAdapter = getDefaultAdapter(),
): Promise<BindReferralResponse> {
  return request<BindReferralResponse>(
    '/api/me/referral/bind',
    {
      method: 'POST',
      data: { referral_code: referralCode.trim().toUpperCase() },
    },
    adapter,
  );
}

export interface EnsureLoginOptions {
  force?: boolean;
  pendingRefCode?: string;
  adapter?: WxAdapter;
}

export interface EnsureLoginResult {
  me: AuthMeResponse;
  loggedInNow: boolean;
  isNewUser: boolean;
  canDevLoginFallback: boolean;
}

function isWxAdapter(arg: unknown): arg is WxAdapter {
  return Boolean(arg && typeof arg === 'object' && typeof (arg as WxAdapter).request === 'function');
}

async function runEnsureLogin(
  adapter: WxAdapter,
  pendingRefCode?: string,
  force = false,
): Promise<EnsureLoginResult> {
  if (pendingRefCode && pendingRefCode.trim()) {
    savePendingRefCode(pendingRefCode, adapter);
  }
  const effectiveRef = getPendingRefCode(adapter);

  const me = await getAuthMe(adapter);

  if (me.auth_error === 'USER_BANNED') {
    syncGlobalAuthMe(me);
    const result: EnsureLoginResult = {
      me,
      loggedInNow: false,
      isNewUser: false,
      canDevLoginFallback: false,
    };
    lastAuthResult = result;
    lastAuthAdapter = adapter;
    if (!bannedNoticeShown || force) {
      bannedNoticeShown = true;
      await adapter
        .showModal({
          title: '账号已被封禁',
          content: '当前账号已被封禁，无法继续使用相关功能，如有疑问请联系客服。',
          showCancel: false,
          confirmText: '我知道了',
        })
        .catch(() => {});
    }
    return result;
  }

  if (me.auth_error === 'SESSION_EXPIRED') {
    clearStoredToken(adapter);
    clearAuthCache();
    syncGlobalAuthMe(null);
  }

  if (me.authenticated && me.user) {
    bannedNoticeShown = false;
    if (me.user.steam32_id > 0) {
      saveStoredSteam32(me.user.steam32_id, adapter);
    }
    if (effectiveRef && !me.user.referred_by) {
      try {
        await bindReferral(effectiveRef, adapter);
      } catch {
        // Ignore already-referred or invalid ref code
      } finally {
        clearPendingRefCode(adapter);
      }
    }
    syncGlobalAuthMe(me);
    const result: EnsureLoginResult = {
      me,
      loggedInNow: false,
      isNewUser: false,
      canDevLoginFallback: false,
    };
    lastAuthResult = result;
    lastAuthAdapter = adapter;
    return result;
  }

  if (me.features?.wechat_mp_enabled) {
    const { code } = await adapter.login();
    const payload: WeChatMPLoginRequest = { code };
    if (effectiveRef) {
      payload.referral_code = effectiveRef;
    }

    const loginRes = await loginWithWeChatMP(payload, adapter);
    setStoredToken(loginRes.token, adapter);
    if (effectiveRef) {
      clearPendingRefCode(adapter);
    }
    if (loginRes.user?.steam32_id > 0) {
      saveStoredSteam32(loginRes.user.steam32_id, adapter);
    }

    const freshMe = await getAuthMe(adapter);
    if (freshMe.auth_error === 'USER_BANNED') {
      syncGlobalAuthMe(freshMe);
      const bannedResult: EnsureLoginResult = {
        me: freshMe,
        loggedInNow: false,
        isNewUser: false,
        canDevLoginFallback: false,
      };
      lastAuthResult = bannedResult;
      lastAuthAdapter = adapter;
      if (!bannedNoticeShown || force) {
        bannedNoticeShown = true;
        await adapter
          .showModal({
            title: '账号已被封禁',
            content: '当前账号已被封禁，无法继续使用相关功能，如有疑问请联系客服。',
            showCancel: false,
            confirmText: '我知道了',
          })
          .catch(() => {});
      }
      return bannedResult;
    }

    bannedNoticeShown = false;
    syncGlobalAuthMe(freshMe);
    const result: EnsureLoginResult = {
      me: freshMe,
      loggedInNow: true,
      isNewUser: Boolean(loginRes.is_new_user),
      canDevLoginFallback: false,
    };
    lastAuthResult = result;
    lastAuthAdapter = adapter;
    return result;
  }

  const result: EnsureLoginResult = {
    me,
    loggedInNow: false,
    isNewUser: false,
    canDevLoginFallback: Boolean(me.features?.dev_login_enabled),
  };

  if (me.auth_error === 'SESSION_EXPIRED') {
    // Keep dm_mp_token and globalData.me cleared on expired session without auto re-login
    syncGlobalAuthMe(null);
    lastAuthResult = null;
    lastAuthAdapter = null;
  } else {
    syncGlobalAuthMe(me);
    lastAuthResult = result;
    lastAuthAdapter = adapter;
  }

  return result;
}

export function ensureLogin(options?: EnsureLoginOptions): Promise<EnsureLoginResult>;
export function ensureLogin(
  adapter: WxAdapter,
  pendingRefCode?: string,
  options?: { force?: boolean },
): Promise<EnsureLoginResult>;
export function ensureLogin(
  adapterOrOptions?: WxAdapter | EnsureLoginOptions,
  pendingRefCode?: string,
  extraOptions?: { force?: boolean },
): Promise<EnsureLoginResult> {
  let adapter: WxAdapter;
  let refCode: string | undefined;
  let force = false;

  if (isWxAdapter(adapterOrOptions)) {
    adapter = adapterOrOptions;
    refCode = pendingRefCode;
    force = Boolean(extraOptions?.force);
  } else {
    adapter = adapterOrOptions?.adapter ?? getDefaultAdapter();
    refCode = adapterOrOptions?.pendingRefCode;
    force = Boolean(adapterOrOptions?.force);
  }

  const cleanRef = (refCode || '').trim().toUpperCase();
  if (cleanRef) {
    savePendingRefCode(cleanRef, adapter);
  }

  if (!force) {
    if (inflightLoginPromise && inflightLoginAdapter === adapter) {
      return inflightLoginPromise;
    }

    const globalData = getGlobalAppData();
    const globalCleared = globalData !== null && globalData.me === null;
    const hasUnboundPendingRef = Boolean(
      getPendingRefCode(adapter) && !lastAuthResult?.me?.user?.referred_by,
    );

    if (
      lastAuthResult &&
      lastAuthAdapter === adapter &&
      !globalCleared &&
      !hasUnboundPendingRef &&
      lastAuthResult.me.auth_error !== 'SESSION_EXPIRED'
    ) {
      syncGlobalAuthMe(lastAuthResult.me);
      return Promise.resolve(lastAuthResult);
    }
  }

  const previousInflight =
    force && inflightLoginPromise && inflightLoginAdapter === adapter
      ? inflightLoginPromise.catch(() => undefined)
      : null;

  let flight: Promise<EnsureLoginResult> | null = null;
  flight = (async () => {
    try {
      if (previousInflight) {
        await previousInflight;
      }
      return await runEnsureLogin(adapter, cleanRef || undefined, force);
    } finally {
      if (inflightLoginPromise === flight) {
        inflightLoginPromise = null;
        inflightLoginAdapter = null;
      }
    }
  })();

  inflightLoginPromise = flight;
  inflightLoginAdapter = adapter;

  return flight;
}

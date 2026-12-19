import type {
  AuthMeResponse,
  BindReferralResponse,
  DevLoginRequest,
  DevLoginResponse,
  ReferralInfoResponse,
  WeChatMPLoginRequest,
  WeChatMPLoginResponse,
} from '../types/api';
import { STORAGE_KEYS } from './config';
import { request } from './request';
import { getDefaultAdapter, type WxAdapter } from './wx_adapter';

export function getStoredToken(adapter: WxAdapter = getDefaultAdapter()): string {
  return adapter.getStorageSync(STORAGE_KEYS.TOKEN).trim();
}

export function setStoredToken(token: string, adapter: WxAdapter = getDefaultAdapter()): void {
  const clean = token.trim();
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

  return res;
}

export async function logout(adapter: WxAdapter = getDefaultAdapter()): Promise<{ ok: boolean }> {
  try {
    return await request<{ ok: boolean }>('/api/auth/logout', { method: 'POST' }, adapter);
  } finally {
    clearStoredToken(adapter);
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

export interface EnsureLoginResult {
  me: AuthMeResponse;
  loggedInNow: boolean;
  isNewUser: boolean;
  canDevLoginFallback: boolean;
}

export async function ensureLogin(
  adapter: WxAdapter = getDefaultAdapter(),
  pendingRefCode?: string,
): Promise<EnsureLoginResult> {
  if (pendingRefCode && pendingRefCode.trim()) {
    savePendingRefCode(pendingRefCode, adapter);
  }
  const effectiveRef = getPendingRefCode(adapter);

  const me = await getAuthMe(adapter);
  if (me.authenticated && me.user) {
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
    return {
      me,
      loggedInNow: false,
      isNewUser: false,
      canDevLoginFallback: false,
    };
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
    return {
      me: freshMe,
      loggedInNow: true,
      isNewUser: Boolean(loginRes.is_new_user),
      canDevLoginFallback: false,
    };
  }

  return {
    me,
    loggedInNow: false,
    isNewUser: false,
    canDevLoginFallback: Boolean(me.features?.dev_login_enabled),
  };
}

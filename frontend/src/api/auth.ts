import type {
  AuthMeResponse,
  BindReferralResponse,
  DevLoginRequest,
  DevLoginResponse,
  ReferralInfoResponse,
  WeChatQRResponse,
} from '../types/api';
import { apiRequest } from './client';

export function getAuthMe(): Promise<AuthMeResponse> {
  return apiRequest<AuthMeResponse>('/api/auth/me');
}

export function devLogin(req: DevLoginRequest): Promise<DevLoginResponse> {
  return apiRequest<DevLoginResponse>('/api/auth/dev-login', {
    method: 'POST',
    body: JSON.stringify(req),
  });
}

export function getWeChatQR(returnTo = '/studio'): Promise<WeChatQRResponse> {
  const safeReturn = returnTo.startsWith('/') && !returnTo.startsWith('//') ? returnTo : '/studio';
  return apiRequest<WeChatQRResponse>(
    `/api/auth/wechat/qr?return_to=${encodeURIComponent(safeReturn)}`,
  );
}

export function logout(): Promise<{ ok: boolean }> {
  return apiRequest<{ ok: boolean }>('/api/auth/logout', { method: 'POST' });
}

export function updateSteam32(steam32Id: number): Promise<{ ok: boolean; steam32_id: number }> {
  return apiRequest<{ ok: boolean; steam32_id: number }>('/api/me/steam32', {
    method: 'PATCH',
    body: JSON.stringify({ steam32_id: steam32Id }),
  });
}

export function getReferralInfo(): Promise<ReferralInfoResponse> {
  return apiRequest<ReferralInfoResponse>('/api/me/referral');
}

export function bindReferral(referralCode: string): Promise<BindReferralResponse> {
  return apiRequest<BindReferralResponse>('/api/me/referral/bind', {
    method: 'POST',
    body: JSON.stringify({ referral_code: referralCode.trim().toUpperCase() }),
  });
}

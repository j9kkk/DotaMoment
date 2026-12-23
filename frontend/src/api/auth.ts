import type {
  AuthMeResponse,
  BindReferralResponse,
  DeleteAccountRequest,
  DevLoginRequest,
  DevLoginResponse,
  EmailAuthResponse,
  EmailLoginRequest,
  EmailRegisterRequest,
  ReferralInfoResponse,
  ResetPasswordRequest,
  ResetPasswordResponse,
  SendEmailCodeRequest,
  SendEmailCodeResponse,
  SessionInfo,
  UpdateEmailRequest,
  UpdatePasswordRequest,
  UpdateProfileRequest,
  User,
  WeChatQRResponse,
} from '../types/api';
import { apiRequest } from './client';

export function getAuthMe(): Promise<AuthMeResponse> {
  return apiRequest<AuthMeResponse>('/api/auth/me');
}

export function sendEmailCode(req: SendEmailCodeRequest): Promise<SendEmailCodeResponse> {
  return apiRequest<SendEmailCodeResponse>('/api/auth/email/send-code', {
    method: 'POST',
    body: JSON.stringify(req),
  });
}

export function registerWithEmail(req: EmailRegisterRequest): Promise<EmailAuthResponse> {
  return apiRequest<EmailAuthResponse>('/api/auth/register', {
    method: 'POST',
    body: JSON.stringify(req),
  });
}

export function loginWithEmail(req: EmailLoginRequest): Promise<EmailAuthResponse> {
  return apiRequest<EmailAuthResponse>('/api/auth/login', {
    method: 'POST',
    body: JSON.stringify(req),
  });
}

export function resetPassword(req: ResetPasswordRequest): Promise<ResetPasswordResponse> {
  return apiRequest<ResetPasswordResponse>('/api/auth/reset-password', {
    method: 'POST',
    body: JSON.stringify(req),
  });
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

export function getWeChatBindQR(returnTo = '/studio'): Promise<WeChatQRResponse> {
  const safeReturn = returnTo.startsWith('/') && !returnTo.startsWith('//') ? returnTo : '/studio';
  return apiRequest<WeChatQRResponse>(
    `/api/me/wechat/bind-qr?return_to=${encodeURIComponent(safeReturn)}`,
  );
}

export function unbindWeChat(): Promise<{ ok: boolean; user: User }> {
  return apiRequest<{ ok: boolean; user: User }>('/api/me/wechat', {
    method: 'DELETE',
  });
}

export function logout(): Promise<{ ok: boolean }> {
  return apiRequest<{ ok: boolean }>('/api/auth/logout', { method: 'POST' });
}

export function updateEmail(
  req: UpdateEmailRequest,
): Promise<{ ok: boolean; email: string; user: User }> {
  return apiRequest<{ ok: boolean; email: string; user: User }>('/api/me/email', {
    method: 'PATCH',
    body: JSON.stringify(req),
  });
}

export function updatePassword(
  req: UpdatePasswordRequest,
): Promise<{ ok: boolean; revoked_sessions?: number }> {
  return apiRequest<{ ok: boolean; revoked_sessions?: number }>('/api/me/password', {
    method: 'POST',
    body: JSON.stringify(req),
  });
}

export function updateProfile(
  req: UpdateProfileRequest,
): Promise<{ ok: boolean; user: User }> {
  return apiRequest<{ ok: boolean; user: User }>('/api/me/profile', {
    method: 'PATCH',
    body: JSON.stringify(req),
  });
}

export function getSessions(): Promise<{ items: SessionInfo[] }> {
  return apiRequest<{ items: SessionInfo[] }>('/api/me/sessions');
}

export function revokeSession(sessionId: string): Promise<{ ok: boolean }> {
  return apiRequest<{ ok: boolean }>(
    `/api/me/sessions/${encodeURIComponent(sessionId)}`,
    { method: 'DELETE' },
  );
}

export function revokeOtherSessions(): Promise<{ ok: boolean; revoked: number }> {
  return apiRequest<{ ok: boolean; revoked: number }>('/api/me/sessions/revoke-others', {
    method: 'POST',
  });
}

export function deleteAccount(req: DeleteAccountRequest): Promise<{ ok: boolean }> {
  return apiRequest<{ ok: boolean }>('/api/me', {
    method: 'DELETE',
    body: JSON.stringify(req),
  });
}

export function updatePhone(phone: string): Promise<{ ok: boolean; phone: string }> {
  return apiRequest<{ ok: boolean; phone: string }>('/api/me/phone', {
    method: 'PATCH',
    body: JSON.stringify({ phone }),
  });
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

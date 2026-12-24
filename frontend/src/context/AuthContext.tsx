import React, { createContext, useCallback, useContext, useEffect, useRef, useState } from 'react';
import { bindReferral, getAuthMe, logout as apiLogout } from '../api/auth';
import { setOnUnauthorizedHandler } from '../api/client';
import type { AuthMeResponse } from '../types/api';
import {
  STORAGE_PENDING_REF_KEY,
  STORAGE_STEAM_KEY,
  safeLocalStorageGet,
  safeLocalStorageRemove,
  safeLocalStorageSet,
} from '../utils/format';

export type AuthStatus = 'loading' | 'ready' | 'error';

export const DEFAULT_OPEN_AUTH: AuthMeResponse = {
  auth_enabled: false,
  authenticated: false,
  is_guest: false,
  guest_id: '',
  user: null,
  balance: 0,
  frozen: 0,
  unlimited_credits: false,
  subscription: null,
  guest_quota: {
    day: '',
    used: 0,
    limit: 2,
    remaining: 2,
  },
  features: {
    email_auth_enabled: true,
    email_verify_required: false,
    email_provider: 'sandbox',
    dev_login_enabled: false,
    wechat_web_enabled: false,
    wechat_mp_enabled: false,
    payment_provider: 'sandbox',
    admin_dev_open: false,
    watcher_enabled: false,
  },
};

export const INITIAL_UNKNOWN_AUTH: AuthMeResponse = {
  ...DEFAULT_OPEN_AUTH,
  auth_enabled: true,
  authenticated: false,
  is_guest: false,
  guest_quota: {
    day: '',
    used: 0,
    limit: 2,
    remaining: 0,
  },
};

export type AuthModalTab = 'login' | 'register' | 'reset' | 'steam' | 'security' | 'sessions';

export interface AuthNotice {
  kind: 'ok' | 'error';
  message: string;
  code?: string;
}

const AUTH_ERROR_FALLBACK_TEXT: Record<string, string> = {
  USER_BANNED: '当前账号已被封禁，无法登录或使用服务，如有疑问请联系管理员。',
  WECHAT_ALREADY_BOUND: '该微信已绑定其他账号，请先解绑或使用原账号登录。',
  UNAUTHORIZED: '登录状态已失效，请重新登录后再试。',
  WECHAT_ERROR: '微信授权失败，请稍后重试。',
  INVALID_STATE: '授权状态无效或已过期，请重新发起登录。',
  STATE_INVALID: '授权状态无效或已过期，请重新发起登录。',
  STATE_EXPIRED: '授权链接已过期，请重新扫码。',
  BAD_REQUEST: '授权回调参数不完整，请重试。',
  FORBIDDEN: '当前账号无权执行该操作。',
};

const AUTH_OK_FALLBACK_TEXT: Record<string, string> = {
  wechat_bind: '微信账号已成功绑定！',
  bind: '微信账号已成功绑定！',
  wechat_login: '微信登录成功！',
  login: '登录成功！',
};

export interface AuthContextValue {
  auth: AuthMeResponse;
  authStatus: AuthStatus;
  authLoadError: string;
  loading: boolean;
  authModalOpen: boolean;
  authModalTab: AuthModalTab;
  referralBanner: string;
  clearReferralBanner: () => void;
  authNotice: AuthNotice | null;
  clearAuthNotice: () => void;
  openAuthModal: (tab?: AuthModalTab) => void;
  closeAuthModal: () => void;
  refreshAuth: () => Promise<AuthMeResponse>;
  logout: () => Promise<void>;
}

const AuthContext = createContext<AuthContextValue | null>(null);

export function AuthProvider({ children }: { children: React.ReactNode }) {
  const [auth, setAuth] = useState<AuthMeResponse>(INITIAL_UNKNOWN_AUTH);
  const [authStatus, setAuthStatus] = useState<AuthStatus>('loading');
  const [authLoadError, setAuthLoadError] = useState('');
  const [authModalOpen, setAuthModalOpen] = useState(false);
  const [authModalTab, setAuthModalTab] = useState<AuthModalTab>('login');
  const [referralBanner, setReferralBanner] = useState('');
  const [authNotice, setAuthNotice] = useState<AuthNotice | null>(null);
  const [bannedDismissed, setBannedDismissed] = useState(false);
  const bindingRef = useRef(false);
  const unauthorizedInflightRef = useRef(false);
  const refreshSeqRef = useRef(0);

  // 捕获 URL 上的 ?ref= 邀请码与 OAuth 回调提示参数（?auth_error= / ?auth_msg= / ?auth_ok=）
  useEffect(() => {
    try {
      const sp = new URLSearchParams(window.location.search);
      const ref = (sp.get('ref') || '').trim().toUpperCase();
      if (ref && /^[A-Z0-9]{4,16}$/.test(ref)) {
        safeLocalStorageSet(STORAGE_PENDING_REF_KEY, ref);
      }

      const rawErr = (sp.get('auth_error') || '').trim();
      const rawMsg = (sp.get('auth_msg') || '').trim().slice(0, 200);
      const rawOk = (sp.get('auth_ok') || '').trim();

      if (rawErr || rawMsg || rawOk) {
        if (rawErr) {
          const fallback = AUTH_ERROR_FALLBACK_TEXT[rawErr] || `授权登录失败（${rawErr}）`;
          setAuthNotice({
            kind: 'error',
            code: rawErr,
            message: rawMsg || fallback,
          });
        } else if (rawOk) {
          const fallback = AUTH_OK_FALLBACK_TEXT[rawOk] || '账号授权操作成功！';
          setAuthNotice({
            kind: 'ok',
            code: rawOk,
            message: rawMsg || fallback,
          });
        } else if (rawMsg) {
          setAuthNotice({
            kind: 'ok',
            message: rawMsg,
          });
        }

        sp.delete('auth_error');
        sp.delete('auth_msg');
        sp.delete('auth_ok');
        const nextSearch = sp.toString();
        const nextUrl = `${window.location.pathname}${nextSearch ? `?${nextSearch}` : ''}${window.location.hash || ''}`;
        window.history.replaceState(window.history.state, '', nextUrl);
      }
    } catch {
      // ignore
    }
  }, []);

  useEffect(() => {
    if (auth.auth_error === 'USER_BANNED') {
      setBannedDismissed(false);
    }
  }, [auth.auth_error]);

  const refreshAuth = useCallback(async (): Promise<AuthMeResponse> => {
    const seq = ++refreshSeqRef.current;
    try {
      const data = await getAuthMe();
      if (seq !== refreshSeqRef.current) return data;
      setAuth(data);
      setAuthStatus('ready');
      setAuthLoadError('');
      if (data.user && data.user.steam32_id > 0) {
        safeLocalStorageSet(STORAGE_STEAM_KEY, String(data.user.steam32_id));
      }
      return data;
    } catch (e) {
      if (seq !== refreshSeqRef.current) return INITIAL_UNKNOWN_AUTH;
      setAuth(INITIAL_UNKNOWN_AUTH);
      setAuthStatus('error');
      setAuthLoadError(e instanceof Error ? e.message : '无法连接认证服务，请检查网络后重试');
      return INITIAL_UNKNOWN_AUTH;
    }
  }, []);

  useEffect(() => {
    void refreshAuth();
  }, [refreshAuth]);

  // 全局 401 同步：任意业务接口返回 401 时触发单飞会话刷新（/api/auth/me 自身在 client.ts 内已豁免防循环）
  useEffect(() => {
    setOnUnauthorizedHandler(() => {
      if (unauthorizedInflightRef.current) return;
      unauthorizedInflightRef.current = true;
      void refreshAuth().finally(() => {
        unauthorizedInflightRef.current = false;
      });
    });
    return () => {
      setOnUnauthorizedHandler(null);
    };
  }, [refreshAuth]);

  // 登录后若本地暂存了 ?ref= 邀请码且尚未绑定过邀请人，自动绑定一次
  useEffect(() => {
    if (authStatus !== 'ready' || !auth.auth_enabled || !auth.authenticated || !auth.user) return;
    if (auth.user.referred_by) {
      safeLocalStorageRemove(STORAGE_PENDING_REF_KEY);
      return;
    }
    const pending = safeLocalStorageGet(STORAGE_PENDING_REF_KEY).trim().toUpperCase();
    if (!pending || pending === auth.user.referral_code || bindingRef.current) return;

    bindingRef.current = true;
    bindReferral(pending)
      .then((res) => {
        safeLocalStorageRemove(STORAGE_PENDING_REF_KEY);
        setReferralBanner(
          `已自动绑定邀请人「${res.inviter_nickname || res.inviter_user_id}」，首次成功生成高光视频后双方将获得积分奖励！`,
        );
        return refreshAuth();
      })
      .catch(() => {
        // 邀请码无效/自邀/已绑定均清除缓存，避免反复重试
        safeLocalStorageRemove(STORAGE_PENDING_REF_KEY);
      })
      .finally(() => {
        bindingRef.current = false;
      });
  }, [authStatus, auth.auth_enabled, auth.authenticated, auth.user, refreshAuth]);

  const openAuthModal = useCallback((tab: AuthModalTab = 'login') => {
    setAuthModalTab(tab);
    setAuthModalOpen(true);
  }, []);

  const closeAuthModal = useCallback(() => {
    setAuthModalOpen(false);
  }, []);

  const logout = useCallback(async () => {
    try {
      await apiLogout();
    } finally {
      await refreshAuth();
    }
  }, [refreshAuth]);

  const clearReferralBanner = useCallback(() => {
    setReferralBanner('');
  }, []);

  const clearAuthNotice = useCallback(() => {
    setAuthNotice(null);
  }, []);

  const loading = authStatus === 'loading';
  const showBannedBanner =
    authStatus === 'ready' && auth.auth_error === 'USER_BANNED' && !bannedDismissed;

  return (
    <AuthContext.Provider
      value={{
        auth,
        authStatus,
        authLoadError,
        loading,
        authModalOpen,
        authModalTab,
        referralBanner,
        clearReferralBanner,
        authNotice,
        clearAuthNotice,
        openAuthModal,
        closeAuthModal,
        refreshAuth,
        logout,
      }}
    >
      {authStatus === 'error' && (
        <div
          className="border-b border-[#ef5350]/45 bg-[#2a1216] px-4 py-2.5 text-xs text-[#ffb3b1]"
          role="alert"
          data-testid="auth-error-banner"
        >
          <div className="mx-auto flex max-w-[1220px] flex-wrap items-center justify-between gap-2">
            <span>
              <strong className="text-white">账号服务连接异常：</strong>
              {authLoadError || '无法同步会话状态，请检查网络或服务可用性。'}
            </span>
            <button
              type="button"
              className="dm-btn sm"
              onClick={() => {
                setAuthStatus('loading');
                void refreshAuth();
              }}
            >
              重试连接
            </button>
          </div>
        </div>
      )}
      {showBannedBanner && (
        <div
          className="border-b border-[#ef5350]/45 bg-[#2a1216] px-4 py-2.5 text-xs text-[#ffb3b1]"
          role="alert"
          data-testid="auth-banned-banner"
        >
          <div className="mx-auto flex max-w-[1220px] flex-wrap items-center justify-between gap-2">
            <span>
              <strong className="text-white">账号已封禁：</strong>
              当前账号已被管理员封禁，原登录会话已失效。如有疑问请联系站点管理员。
            </span>
            <button
              type="button"
              className="dm-btn secondary sm"
              onClick={() => setBannedDismissed(true)}
            >
              知道了
            </button>
          </div>
        </div>
      )}
      {authNotice && (
        <div
          className={
            authNotice.kind === 'error'
              ? 'border-b border-[#ef5350]/45 bg-[#2a1216] px-4 py-2.5 text-xs text-[#ffb3b1]'
              : 'border-b border-[#30d18d]/40 bg-[#10241d] px-4 py-2.5 text-xs text-[#a7f3d0]'
          }
          role={authNotice.kind === 'error' ? 'alert' : 'status'}
          data-testid="auth-notice-banner"
        >
          <div className="mx-auto flex max-w-[1220px] flex-wrap items-center justify-between gap-2">
            <span>{authNotice.message}</span>
            <button
              type="button"
              className="dm-btn secondary sm"
              aria-label="关闭授权提示"
              onClick={clearAuthNotice}
            >
              关闭
            </button>
          </div>
        </div>
      )}
      {children}
    </AuthContext.Provider>
  );
}

export function useAuth(): AuthContextValue {
  const ctx = useContext(AuthContext);
  if (!ctx) {
    throw new Error('useAuth must be used within AuthProvider');
  }
  return ctx;
}

export function useOptionalAuth(): AuthContextValue | null {
  return useContext(AuthContext);
}

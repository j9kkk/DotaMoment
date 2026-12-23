import React, { createContext, useCallback, useContext, useEffect, useRef, useState } from 'react';
import { bindReferral, getAuthMe, logout as apiLogout } from '../api/auth';
import type { AuthMeResponse } from '../types/api';
import {
  STORAGE_PENDING_REF_KEY,
  STORAGE_STEAM_KEY,
  safeLocalStorageGet,
  safeLocalStorageRemove,
  safeLocalStorageSet,
} from '../utils/format';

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
  },
};

export type AuthModalTab = 'login' | 'register' | 'reset' | 'steam' | 'security' | 'sessions';

export interface AuthContextValue {
  auth: AuthMeResponse;
  loading: boolean;
  authModalOpen: boolean;
  authModalTab: AuthModalTab;
  referralBanner: string;
  clearReferralBanner: () => void;
  openAuthModal: (tab?: AuthModalTab) => void;
  closeAuthModal: () => void;
  refreshAuth: () => Promise<AuthMeResponse>;
  logout: () => Promise<void>;
}

const AuthContext = createContext<AuthContextValue | null>(null);

export function AuthProvider({ children }: { children: React.ReactNode }) {
  const [auth, setAuth] = useState<AuthMeResponse>(DEFAULT_OPEN_AUTH);
  const [loading, setLoading] = useState(true);
  const [authModalOpen, setAuthModalOpen] = useState(false);
  const [authModalTab, setAuthModalTab] = useState<AuthModalTab>('login');
  const [referralBanner, setReferralBanner] = useState('');
  const bindingRef = useRef(false);

  // 捕获 URL 上的 ?ref= 邀请码，待登录后自动绑定
  useEffect(() => {
    try {
      const sp = new URLSearchParams(window.location.search);
      const ref = (sp.get('ref') || '').trim().toUpperCase();
      if (ref && /^[A-Z0-9]{4,16}$/.test(ref)) {
        safeLocalStorageSet(STORAGE_PENDING_REF_KEY, ref);
      }
    } catch {
      // ignore
    }
  }, []);

  const refreshAuth = useCallback(async (): Promise<AuthMeResponse> => {
    try {
      const data = await getAuthMe();
      setAuth(data);
      if (data.user && data.user.steam32_id > 0) {
        safeLocalStorageSet(STORAGE_STEAM_KEY, String(data.user.steam32_id));
      }
      return data;
    } catch {
      setAuth(DEFAULT_OPEN_AUTH);
      return DEFAULT_OPEN_AUTH;
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void refreshAuth();
  }, [refreshAuth]);

  // 登录后若本地暂存了 ?ref= 邀请码且尚未绑定过邀请人，自动绑定一次
  useEffect(() => {
    if (!auth.auth_enabled || !auth.authenticated || !auth.user) return;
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
  }, [auth.auth_enabled, auth.authenticated, auth.user, refreshAuth]);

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

  return (
    <AuthContext.Provider
      value={{
        auth,
        loading,
        authModalOpen,
        authModalTab,
        referralBanner,
        clearReferralBanner,
        openAuthModal,
        closeAuthModal,
        refreshAuth,
        logout,
      }}
    >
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

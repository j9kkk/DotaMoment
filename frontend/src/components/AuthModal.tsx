import React, { useCallback, useEffect, useRef, useState } from 'react';
import {
  deleteAccount,
  devLogin,
  getSessions,
  getWeChatBindQR,
  getWeChatQR,
  loginWithEmail,
  registerWithEmail,
  resetPassword,
  revokeOtherSessions,
  revokeSession,
  sendEmailCode,
  unbindWeChat,
  updateEmail,
  updatePassword,
  updatePhone,
  updateProfile,
  updateSteam32,
} from '../api/auth';
import { ApiError } from '../api/client';
import { useAuth } from '../context/AuthContext';
import type { EmailCodePurpose, SessionInfo } from '../types/api';
import {
  STORAGE_PENDING_REF_KEY,
  STORAGE_STEAM_KEY,
  fmtISOTime,
  safeLocalStorageGet,
  safeLocalStorageRemove,
  safeLocalStorageSet,
} from '../utils/format';

const CLIENT_TYPE_LABELS: Record<string, string> = {
  web: 'Web 网页端',
  miniprogram: '微信小程序',
  api: 'API 客户端',
};

export function AuthModal() {
  const { auth, authModalOpen, authModalTab, closeAuthModal, refreshAuth } = useAuth();
  const [guestMode, setGuestMode] = useState<'login' | 'register' | 'reset'>('login');
  const [accountTab, setAccountTab] = useState<'bindings' | 'security' | 'sessions'>('bindings');

  // 邮箱登录 / 注册状态
  const [emailInput, setEmailInput] = useState('');
  const [passwordInput, setPasswordInput] = useState('');
  const [confirmPasswordInput, setConfirmPasswordInput] = useState('');
  const [regCode, setRegCode] = useState('');
  const [regNickname, setRegNickname] = useState('');
  const [regReferral, setRegReferral] = useState('');

  // 找回密码状态
  const [resetEmail, setResetEmail] = useState('');
  const [resetCode, setResetCode] = useState('');
  const [resetNewPassword, setResetNewPassword] = useState('');
  const [resetConfirmPassword, setResetConfirmPassword] = useState('');

  // 验证码倒计时 & 沙盒验证码提示
  const [cooldowns, setCooldowns] = useState<Record<EmailCodePurpose, number>>({
    register: 0,
    reset_password: 0,
    bind_email: 0,
  });
  const [sendingCode, setSendingCode] = useState(false);
  const [sandboxNotice, setSandboxNotice] = useState<{
    purpose: EmailCodePurpose;
    code: string;
  } | null>(null);

  // Dev 登录状态
  const [username, setUsername] = useState('alice');
  const [nickname, setNickname] = useState('刀塔老哥');
  const [role, setRole] = useState<'user' | 'admin'>('user');
  const [initialCredits, setInitialCredits] = useState('50');

  // 已登录账号绑定与资料安全状态
  const [steamInput, setSteamInput] = useState('');
  const [phoneInput, setPhoneInput] = useState('');
  const [profileNickname, setProfileNickname] = useState('');
  const [bindEmailInput, setBindEmailInput] = useState('');
  const [bindEmailCode, setBindEmailCode] = useState('');
  const [emailCurPassword, setEmailCurPassword] = useState('');
  const [emailInitPassword, setEmailInitPassword] = useState('');
  const [curPassword, setCurPassword] = useState('');
  const [newPassword, setNewPassword] = useState('');
  const [confirmNewPassword, setConfirmNewPassword] = useState('');
  const [confirmingUnbindWechat, setConfirmingUnbindWechat] = useState(false);
  const dirtyFieldsRef = useRef({
    steam: false,
    phone: false,
    nickname: false,
    email: false,
  });
  const lastUserIdRef = useRef<string | null>(null);

  // 注销账号危险操作状态
  const [deleteExpanded, setDeleteExpanded] = useState(false);
  const [deletePassword, setDeletePassword] = useState('');
  const [deleteConfirm, setDeleteConfirm] = useState('');

  // 登录设备会话状态
  const [sessions, setSessions] = useState<SessionInfo[]>([]);
  const [sessionsLoading, setSessionsLoading] = useState(false);
  const sessionsReqIdRef = useRef(0);

  // 微信登录/绑定状态
  const [wechatLoading, setWechatLoading] = useState(false);

  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState('');
  const [message, setMessage] = useState('');

  const emailAuthEnabled = auth.features.email_auth_enabled !== false;
  const emailVerifyRequired = Boolean(auth.features.email_verify_required);
  const hasActiveCooldown =
    cooldowns.register > 0 || cooldowns.reset_password > 0 || cooldowns.bind_email > 0;

  useEffect(() => {
    if (!hasActiveCooldown) return;
    const timer = window.setInterval(() => {
      setCooldowns((prev) => ({
        register: Math.max(0, prev.register - 1),
        reset_password: Math.max(0, prev.reset_password - 1),
        bind_email: Math.max(0, prev.bind_email - 1),
      }));
    }, 1000);
    return () => window.clearInterval(timer);
  }, [hasActiveCooldown]);

  useEffect(() => {
    if (!authModalOpen) return;
    if (auth.authenticated) {
      if (authModalTab === 'security') {
        setAccountTab('security');
      } else if (authModalTab === 'sessions') {
        setAccountTab('sessions');
      } else {
        setAccountTab('bindings');
      }
      setBindEmailCode('');
      setEmailCurPassword('');
      setEmailInitPassword('');
      setCurPassword('');
      setNewPassword('');
      setConfirmNewPassword('');
      setConfirmingUnbindWechat(false);
      setDeleteExpanded(false);
      setDeletePassword('');
      setDeleteConfirm('');
      dirtyFieldsRef.current = { steam: false, phone: false, nickname: false, email: false };
      lastUserIdRef.current = null;
    } else {
      if (authModalTab === 'register') {
        setGuestMode('register');
      } else if (authModalTab === 'reset') {
        setGuestMode('reset');
      } else {
        setGuestMode('login');
      }
      setPasswordInput('');
      setConfirmPasswordInput('');
      setRegCode('');
      setResetCode('');
      setResetNewPassword('');
      setResetConfirmPassword('');
      setRegReferral(safeLocalStorageGet(STORAGE_PENDING_REF_KEY).trim().toUpperCase());
    }
    setSandboxNotice(null);
    setError('');
    setMessage('');
  }, [authModalOpen, authModalTab, auth.authenticated]);

  useEffect(() => {
    if (!authModalOpen) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape' && !submitting) {
        closeAuthModal();
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [authModalOpen, submitting, closeAuthModal]);

  useEffect(() => {
    if (!authModalOpen || !auth.authenticated || !auth.user) return;
    const switchedUser = lastUserIdRef.current !== auth.user.user_id;
    if (switchedUser) {
      lastUserIdRef.current = auth.user.user_id;
      dirtyFieldsRef.current = { steam: false, phone: false, nickname: false, email: false };
    }
    if (switchedUser || !dirtyFieldsRef.current.steam) {
      setSteamInput(auth.user.steam32_id > 0 ? String(auth.user.steam32_id) : '');
    }
    if (switchedUser || !dirtyFieldsRef.current.phone) {
      setPhoneInput(auth.user.phone || '');
    }
    if (switchedUser || !dirtyFieldsRef.current.nickname) {
      setProfileNickname(auth.user.nickname || '');
    }
    if (switchedUser || !dirtyFieldsRef.current.email) {
      setBindEmailInput(auth.user.email || '');
    }
  }, [authModalOpen, auth.authenticated, auth.user]);

  const loadSessions = useCallback(async () => {
    const reqId = ++sessionsReqIdRef.current;
    setSessionsLoading(true);
    try {
      const res = await getSessions();
      if (reqId !== sessionsReqIdRef.current) return;
      setSessions(res.items || []);
    } catch (e) {
      if (reqId !== sessionsReqIdRef.current) return;
      setError(e instanceof ApiError ? e.message : '加载登录设备列表失败');
    } finally {
      if (reqId === sessionsReqIdRef.current) {
        setSessionsLoading(false);
      }
    }
  }, []);

  useEffect(() => {
    if (!authModalOpen || !auth.authenticated || accountTab !== 'sessions') return;
    void loadSessions();
  }, [authModalOpen, auth.authenticated, accountTab, loadSessions]);

  if (!authModalOpen) return null;

  const handleSendCode = async (rawEmail: string, purpose: EmailCodePurpose) => {
    const cleanEmail = rawEmail.trim();
    if (!cleanEmail) {
      setError('请先输入邮箱地址');
      return;
    }
    if (cooldowns[purpose] > 0) return;

    setError('');
    setMessage('');
    setSendingCode(true);
    try {
      const res = await sendEmailCode({ email: cleanEmail, purpose });
      const cd = Number(res.cooldown_sec) > 0 ? Number(res.cooldown_sec) : 60;
      setCooldowns((prev) => ({ ...prev, [purpose]: cd }));
      if (res.sandbox_code) {
        setSandboxNotice({ purpose, code: res.sandbox_code });
      } else {
        setSandboxNotice(null);
      }
      setMessage(
        purpose === 'reset_password'
          ? '若该邮箱已注册，重置码已发送，请查收邮件（10 分钟内有效）。'
          : '验证码已发送，请查收邮件（10 分钟内有效）。',
      );
    } catch (e) {
      if (e instanceof ApiError) {
        const retryHint =
          e.retryAfterSec && !e.message.includes(String(e.retryAfterSec))
            ? `（请在 ${e.retryAfterSec} 秒后重试）`
            : '';
        setError(`${e.message}${retryHint}`);
      } else {
        setError('发送验证码失败');
      }
    } finally {
      setSendingCode(false);
    }
  };

  const handleEmailLogin = async (ev: React.FormEvent) => {
    ev.preventDefault();
    const cleanEmail = emailInput.trim();
    if (!cleanEmail || !passwordInput) {
      setError('请输入邮箱和密码');
      return;
    }
    setError('');
    setSubmitting(true);
    try {
      await loginWithEmail({ email: cleanEmail, password: passwordInput });
      await refreshAuth();
      closeAuthModal();
    } catch (e) {
      if (e instanceof ApiError) {
        const retryHint =
          e.retryAfterSec && !e.message.includes(String(e.retryAfterSec))
            ? `（请在 ${e.retryAfterSec} 秒后重试）`
            : '';
        setError(`${e.message}${retryHint}`);
      } else {
        setError('邮箱登录失败');
      }
    } finally {
      setSubmitting(false);
    }
  };

  const handleEmailRegister = async (ev: React.FormEvent) => {
    ev.preventDefault();
    const cleanEmail = emailInput.trim();
    if (!cleanEmail) {
      setError('请输入邮箱地址');
      return;
    }
    if (emailVerifyRequired && !regCode.trim()) {
      setError('请输入邮箱验证码');
      return;
    }
    if (passwordInput.length < 8) {
      setError('密码至少需要 8 位字符');
      return;
    }
    if (passwordInput !== confirmPasswordInput) {
      setError('两次输入的密码不一致');
      return;
    }
    setError('');
    setSubmitting(true);
    try {
      const refCode = regReferral.trim().toUpperCase();
      await registerWithEmail({
        email: cleanEmail,
        password: passwordInput,
        code: regCode.trim() || undefined,
        nickname: regNickname.trim() || undefined,
        referral_code: refCode || undefined,
      });
      if (refCode) {
        safeLocalStorageRemove(STORAGE_PENDING_REF_KEY);
      }
      await refreshAuth();
      closeAuthModal();
    } catch (e) {
      setError(e instanceof ApiError ? e.message : '邮箱注册失败');
    } finally {
      setSubmitting(false);
    }
  };

  const handleResetPassword = async (ev: React.FormEvent) => {
    ev.preventDefault();
    const cleanEmail = resetEmail.trim();
    const cleanCode = resetCode.trim();
    if (!cleanEmail) {
      setError('请输入注册邮箱地址');
      return;
    }
    if (!cleanCode) {
      setError('请输入邮箱重置码');
      return;
    }
    if (resetNewPassword.length < 8) {
      setError('新密码至少需要 8 位字符');
      return;
    }
    if (resetNewPassword !== resetConfirmPassword) {
      setError('两次输入的新密码不一致');
      return;
    }
    setError('');
    setMessage('');
    setSubmitting(true);
    try {
      const res = await resetPassword({
        email: cleanEmail,
        code: cleanCode,
        new_password: resetNewPassword,
      });
      setEmailInput(cleanEmail);
      setPasswordInput('');
      setResetCode('');
      setResetNewPassword('');
      setResetConfirmPassword('');
      setSandboxNotice(null);
      setGuestMode('login');
      setMessage(
        `密码已重置（已下线 ${res.revoked_sessions} 个旧会话），请使用新密码登录。`,
      );
    } catch (e) {
      setError(e instanceof ApiError ? e.message : '重置密码失败');
    } finally {
      setSubmitting(false);
    }
  };

  const handleWeChatLogin = async () => {
    setError('');
    setWechatLoading(true);
    try {
      const returnTo = `${window.location.pathname}${window.location.search}`;
      const res = await getWeChatQR(returnTo || '/studio');
      if (res.authorize_url) {
        window.location.href = res.authorize_url;
      }
    } catch (e) {
      setError(e instanceof ApiError ? e.message : '获取微信扫码登录链接失败');
    } finally {
      setWechatLoading(false);
    }
  };

  const handleWeChatBind = async () => {
    setError('');
    setMessage('');
    setWechatLoading(true);
    try {
      const returnTo = `${window.location.pathname}${window.location.search}`;
      const res = await getWeChatBindQR(returnTo || '/studio');
      if (res.authorize_url) {
        window.location.href = res.authorize_url;
      }
    } catch (e) {
      setError(e instanceof ApiError ? e.message : '获取微信绑定扫码链接失败');
    } finally {
      setWechatLoading(false);
    }
  };

  const handleUnbindWeChat = async () => {
    setError('');
    setMessage('');
    setSubmitting(true);
    try {
      await unbindWeChat();
      setConfirmingUnbindWechat(false);
      await refreshAuth();
      setMessage('已解绑微信账号');
    } catch (e) {
      setError(e instanceof ApiError ? e.message : '解绑微信失败');
    } finally {
      setSubmitting(false);
    }
  };

  const handleDevLogin = async (ev: React.FormEvent) => {
    ev.preventDefault();
    const cleanUser = username.trim();
    if (!cleanUser) {
      setError('请输入开发登录用户名');
      return;
    }
    setError('');
    setSubmitting(true);
    try {
      const credits = Number(initialCredits);
      await devLogin({
        username: cleanUser,
        nickname: nickname.trim() || cleanUser,
        role,
        initial_credits: Number.isFinite(credits) && credits >= 0 ? Math.floor(credits) : 50,
      });
      await refreshAuth();
      closeAuthModal();
    } catch (e) {
      setError(e instanceof Error ? e.message : '开发登录失败');
    } finally {
      setSubmitting(false);
    }
  };

  const handleSaveSteam32 = async (ev: React.FormEvent) => {
    ev.preventDefault();
    const trimmed = steamInput.trim();
    const num = trimmed === '' ? 0 : Number(trimmed);
    if (!Number.isInteger(num) || num < 0 || num > 4294967295) {
      setError('请输入有效的 Steam32 好友代码（正整数），留空或填 0 表示解绑');
      return;
    }
    setError('');
    setMessage('');
    setSubmitting(true);
    try {
      await updateSteam32(num);
      if (num > 0) {
        safeLocalStorageSet(STORAGE_STEAM_KEY, String(num));
      } else {
        safeLocalStorageRemove(STORAGE_STEAM_KEY);
      }
      dirtyFieldsRef.current.steam = false;
      setSteamInput(num > 0 ? String(num) : '');
      await refreshAuth();
      setMessage(num > 0 ? `已绑定 Steam32 #${num}` : '已解绑 Steam32');
    } catch (e) {
      setError(e instanceof Error ? e.message : '保存 Steam32 失败');
    } finally {
      setSubmitting(false);
    }
  };

  const handleSavePhone = async (ev: React.FormEvent) => {
    ev.preventDefault();
    setError('');
    setMessage('');
    setSubmitting(true);
    try {
      const res = await updatePhone(phoneInput.trim());
      dirtyFieldsRef.current.phone = false;
      setPhoneInput(res.phone || '');
      await refreshAuth();
      setMessage(res.phone ? `已绑定手机号 ${res.phone}` : '已解绑手机号');
    } catch (e) {
      setError(e instanceof ApiError ? e.message : '保存手机号失败');
    } finally {
      setSubmitting(false);
    }
  };

  const handleSaveProfile = async (ev: React.FormEvent) => {
    ev.preventDefault();
    const cleanNick = profileNickname.trim();
    if (!cleanNick) {
      setError('请输入昵称');
      return;
    }
    setError('');
    setMessage('');
    setSubmitting(true);
    try {
      const res = await updateProfile({ nickname: cleanNick });
      dirtyFieldsRef.current.nickname = false;
      setProfileNickname(res.user.nickname);
      await refreshAuth();
      setMessage(`昵称已更新为「${res.user.nickname}」`);
    } catch (e) {
      setError(e instanceof ApiError ? e.message : '更新昵称失败');
    } finally {
      setSubmitting(false);
    }
  };

  const handleSaveEmail = async (ev: React.FormEvent) => {
    ev.preventDefault();
    const cleanEmail = bindEmailInput.trim();
    if (!cleanEmail) {
      setError('请输入主邮箱地址');
      return;
    }
    if (emailVerifyRequired && !bindEmailCode.trim()) {
      setError('请输入邮箱验证码');
      return;
    }
    setError('');
    setMessage('');
    setSubmitting(true);
    try {
      const res = await updateEmail({
        email: cleanEmail,
        code: bindEmailCode.trim() || undefined,
        current_password: emailCurPassword || undefined,
        new_password: !auth.user?.has_password && emailInitPassword ? emailInitPassword : undefined,
      });
      setBindEmailCode('');
      setEmailCurPassword('');
      setEmailInitPassword('');
      setSandboxNotice(null);
      dirtyFieldsRef.current.email = false;
      setBindEmailInput(res.email || cleanEmail);
      await refreshAuth();
      setMessage(`主邮箱已更新为 ${res.email}`);
    } catch (e) {
      setError(e instanceof ApiError ? e.message : '保存主邮箱失败');
    } finally {
      setSubmitting(false);
    }
  };

  const handleSavePassword = async (ev: React.FormEvent) => {
    ev.preventDefault();
    if (newPassword.length < 8) {
      setError('新密码至少需要 8 位字符');
      return;
    }
    if (newPassword !== confirmNewPassword) {
      setError('两次输入的新密码不一致');
      return;
    }
    setError('');
    setMessage('');
    setSubmitting(true);
    try {
      await updatePassword({
        current_password: auth.user?.has_password ? curPassword : undefined,
        new_password: newPassword,
      });
      setCurPassword('');
      setNewPassword('');
      setConfirmNewPassword('');
      await refreshAuth();
      setMessage(auth.user?.has_password ? '登录密码已修改，其他设备已下线' : '登录密码已设置');
    } catch (e) {
      setError(e instanceof ApiError ? e.message : '更新密码失败');
    } finally {
      setSubmitting(false);
    }
  };

  const handleRevokeSession = async (sessionId: string) => {
    setError('');
    setMessage('');
    setSubmitting(true);
    try {
      await revokeSession(sessionId);
      setMessage('已下线该登录设备');
      await loadSessions();
    } catch (e) {
      setError(e instanceof ApiError ? e.message : '下线设备失败');
    } finally {
      setSubmitting(false);
    }
  };

  const handleRevokeOtherSessions = async () => {
    setError('');
    setMessage('');
    setSubmitting(true);
    try {
      const res = await revokeOtherSessions();
      setMessage(`已下线其他 ${res.revoked} 台设备`);
      await loadSessions();
    } catch (e) {
      setError(e instanceof ApiError ? e.message : '批量下线其他设备失败');
    } finally {
      setSubmitting(false);
    }
  };

  const handleDeleteAccount = async (ev: React.FormEvent) => {
    ev.preventDefault();
    if (deleteConfirm.trim().toUpperCase() !== 'DELETE') {
      setError('请输入 DELETE 以确认注销账号');
      return;
    }
    if (auth.user?.has_password && !deletePassword) {
      setError('请输入当前登录密码以确认注销');
      return;
    }
    setError('');
    setMessage('');
    setSubmitting(true);
    try {
      await deleteAccount({
        password: auth.user?.has_password ? deletePassword : undefined,
        confirm: deleteConfirm.trim().toUpperCase(),
      });
      await refreshAuth();
      closeAuthModal();
    } catch (e) {
      setError(e instanceof ApiError ? e.message : '注销账号失败');
    } finally {
      setSubmitting(false);
    }
  };

  const otherSessionsCount = sessions.filter((s) => !s.is_current).length;

  return (
    <div
      className="modal-backdrop"
      role="dialog"
      aria-modal="true"
      aria-label="账号登录与绑定设置"
      onClick={(e) => {
        if (e.target === e.currentTarget) closeAuthModal();
      }}
    >
      <div className="modal-card">
        <div className="modal-head">
          <h2>{auth.authenticated ? '账号与绑定管理' : '登录 / 注册 DotaMoment'}</h2>
          <button
            type="button"
            className="modal-close"
            onClick={closeAuthModal}
            aria-label="关闭弹窗"
          >
            ×
          </button>
        </div>

        {!auth.authenticated && emailAuthEnabled && (
          <div className="modal-tabs" role="tablist" aria-label="登录注册切换">
            <button
              type="button"
              role="tab"
              aria-selected={guestMode === 'login'}
              className={guestMode === 'login' ? 'sm' : 'secondary sm'}
              onClick={() => {
                setGuestMode('login');
                setError('');
                setSandboxNotice(null);
              }}
            >
              邮箱登录
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={guestMode === 'register'}
              className={guestMode === 'register' ? 'sm' : 'secondary sm'}
              onClick={() => {
                setGuestMode('register');
                setError('');
                setMessage('');
                setSandboxNotice(null);
              }}
            >
              邮箱注册
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={guestMode === 'reset'}
              className={guestMode === 'reset' ? 'sm' : 'secondary sm'}
              onClick={() => {
                setGuestMode('reset');
                if (emailInput && !resetEmail) setResetEmail(emailInput);
                setError('');
                setMessage('');
                setSandboxNotice(null);
              }}
            >
              找回密码
            </button>
          </div>
        )}

        {auth.authenticated && (
          <div className="modal-tabs" role="tablist" aria-label="账号管理标签">
            <button
              type="button"
              role="tab"
              aria-selected={accountTab === 'bindings'}
              className={accountTab === 'bindings' ? 'sm' : 'secondary sm'}
              onClick={() => {
                setAccountTab('bindings');
                setError('');
                setMessage('');
              }}
            >
              绑定管理（Steam32 / 手机 / 微信）
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={accountTab === 'security'}
              className={accountTab === 'security' ? 'sm' : 'secondary sm'}
              onClick={() => {
                setAccountTab('security');
                setError('');
                setMessage('');
              }}
            >
              资料与安全
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={accountTab === 'sessions'}
              className={accountTab === 'sessions' ? 'sm' : 'secondary sm'}
              onClick={() => {
                setAccountTab('sessions');
                setError('');
                setMessage('');
              }}
            >
              登录设备
            </button>
          </div>
        )}

        {error && <div className="notice error">{error}</div>}
        {message && <div className="notice ok">{message}</div>}
        {sandboxNotice && (
          <div className="notice warn" role="status">
            <span>
              沙盒模式验证码：<strong className="mono">{sandboxNotice.code}</strong>
              （测试环境直显，生产环境将通过邮件发送）
            </span>
          </div>
        )}

        {!auth.authenticated ? (
          <div className="form-stack">
            {emailAuthEnabled && guestMode === 'login' && (
              <form className="ref-box form-stack" onSubmit={(e) => void handleEmailLogin(e)}>
                <div style={{ fontWeight: 600 }}>邮箱密码登录</div>
                <div>
                  <label htmlFor="auth-login-email">邮箱（主账号 ID）</label>
                  <input
                    id="auth-login-email"
                    type="email"
                    autoComplete="email"
                    value={emailInput}
                    onChange={(e) => setEmailInput(e.target.value)}
                    placeholder="you@example.com"
                    required
                  />
                </div>
                <div>
                  <div
                    style={{
                      display: 'flex',
                      justifyContent: 'space-between',
                      alignItems: 'center',
                    }}
                  >
                    <label htmlFor="auth-login-password">密码</label>
                    <button
                      type="button"
                      className="secondary sm"
                      style={{
                        background: 'transparent',
                        border: 'none',
                        padding: '2px 4px',
                        fontSize: 12,
                      }}
                      onClick={() => {
                        setResetEmail(emailInput.trim());
                        setGuestMode('reset');
                        setError('');
                        setMessage('');
                        setSandboxNotice(null);
                      }}
                    >
                      忘记密码？
                    </button>
                  </div>
                  <input
                    id="auth-login-password"
                    type="password"
                    autoComplete="current-password"
                    value={passwordInput}
                    onChange={(e) => setPasswordInput(e.target.value)}
                    placeholder="请输入登录密码"
                    required
                  />
                </div>
                <button type="submit" disabled={submitting} style={{ width: '100%' }}>
                  {submitting ? '登录中…' : '邮箱登录'}
                </button>
              </form>
            )}

            {emailAuthEnabled && guestMode === 'register' && (
              <form className="ref-box form-stack" onSubmit={(e) => void handleEmailRegister(e)}>
                <div>
                  <div style={{ fontWeight: 600, marginBottom: 4 }}>邮箱自主注册</div>
                  <p className="field-help" style={{ margin: 0 }}>
                    邮箱将作为您的账号主 ID，首次注册自动赠送新手积分；注册后可按需绑定微信、手机号与
                    Steam32。
                  </p>
                </div>
                <div>
                  <label htmlFor="auth-reg-email">邮箱（主账号 ID）</label>
                  <input
                    id="auth-reg-email"
                    type="email"
                    autoComplete="email"
                    value={emailInput}
                    onChange={(e) => setEmailInput(e.target.value)}
                    placeholder="you@example.com"
                    required
                  />
                </div>
                <div>
                  <label htmlFor="auth-reg-code">
                    {emailVerifyRequired ? '邮箱验证码（必填）' : '邮箱验证码（可选）'}
                  </label>
                  <div style={{ display: 'flex', gap: 8 }}>
                    <input
                      id="auth-reg-code"
                      inputMode="numeric"
                      maxLength={6}
                      value={regCode}
                      onChange={(e) => setRegCode(e.target.value)}
                      placeholder="6 位数字验证码"
                      required={emailVerifyRequired}
                    />
                    <button
                      type="button"
                      className="secondary sm"
                      style={{ whiteSpace: 'nowrap' }}
                      disabled={sendingCode || cooldowns.register > 0}
                      onClick={() => void handleSendCode(emailInput, 'register')}
                    >
                      {cooldowns.register > 0
                        ? `${cooldowns.register}s 后重发`
                        : sendingCode
                          ? '发送中…'
                          : '发送验证码'}
                    </button>
                  </div>
                </div>
                <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
                  <div>
                    <label htmlFor="auth-reg-password">设置密码（至少 8 位）</label>
                    <input
                      id="auth-reg-password"
                      type="password"
                      autoComplete="new-password"
                      value={passwordInput}
                      onChange={(e) => setPasswordInput(e.target.value)}
                      placeholder="至少 8 位字符"
                      required
                    />
                  </div>
                  <div>
                    <label htmlFor="auth-reg-confirm">确认密码</label>
                    <input
                      id="auth-reg-confirm"
                      type="password"
                      autoComplete="new-password"
                      value={confirmPasswordInput}
                      onChange={(e) => setConfirmPasswordInput(e.target.value)}
                      placeholder="再次输入密码"
                      required
                    />
                  </div>
                </div>
                <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
                  <div>
                    <label htmlFor="auth-reg-nickname">昵称（可选）</label>
                    <input
                      id="auth-reg-nickname"
                      value={regNickname}
                      onChange={(e) => setRegNickname(e.target.value)}
                      placeholder="默认取邮箱前缀"
                    />
                  </div>
                  <div>
                    <label htmlFor="auth-reg-referral">邀请码（可选）</label>
                    <input
                      id="auth-reg-referral"
                      value={regReferral}
                      onChange={(e) => setRegReferral(e.target.value.toUpperCase())}
                      placeholder="如 PLAY1234"
                    />
                  </div>
                </div>
                <button type="submit" disabled={submitting} style={{ width: '100%' }}>
                  {submitting ? '注册中…' : '注册并登录'}
                </button>
              </form>
            )}

            {emailAuthEnabled && guestMode === 'reset' && (
              <form className="ref-box form-stack" onSubmit={(e) => void handleResetPassword(e)}>
                <div>
                  <div style={{ fontWeight: 600, marginBottom: 4 }}>通过邮箱重置密码</div>
                  <p className="field-help" style={{ margin: 0 }}>
                    验证邮箱重置码后将更新登录密码，并自动下线所有已登录设备。
                  </p>
                </div>
                <div>
                  <label htmlFor="auth-reset-email">注册邮箱</label>
                  <input
                    id="auth-reset-email"
                    type="email"
                    autoComplete="email"
                    value={resetEmail}
                    onChange={(e) => setResetEmail(e.target.value)}
                    placeholder="you@example.com"
                    required
                  />
                </div>
                <div>
                  <label htmlFor="auth-reset-code">邮箱重置码</label>
                  <div style={{ display: 'flex', gap: 8 }}>
                    <input
                      id="auth-reset-code"
                      inputMode="numeric"
                      maxLength={6}
                      value={resetCode}
                      onChange={(e) => setResetCode(e.target.value)}
                      placeholder="请输入 6 位数字重置码"
                      required
                    />
                    <button
                      type="button"
                      className="secondary sm"
                      style={{ whiteSpace: 'nowrap' }}
                      disabled={sendingCode || cooldowns.reset_password > 0}
                      onClick={() => void handleSendCode(resetEmail, 'reset_password')}
                    >
                      {cooldowns.reset_password > 0
                        ? `${cooldowns.reset_password}s 后重发`
                        : sendingCode
                          ? '发送中…'
                          : '发送重置码'}
                    </button>
                  </div>
                </div>
                <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
                  <div>
                    <label htmlFor="auth-reset-password">新密码（至少 8 位）</label>
                    <input
                      id="auth-reset-password"
                      type="password"
                      autoComplete="new-password"
                      value={resetNewPassword}
                      onChange={(e) => setResetNewPassword(e.target.value)}
                      placeholder="至少 8 位字符"
                      required
                    />
                  </div>
                  <div>
                    <label htmlFor="auth-reset-confirm">确认新密码</label>
                    <input
                      id="auth-reset-confirm"
                      type="password"
                      autoComplete="new-password"
                      value={resetConfirmPassword}
                      onChange={(e) => setResetConfirmPassword(e.target.value)}
                      placeholder="再次输入新密码"
                      required
                    />
                  </div>
                </div>
                <button type="submit" disabled={submitting} style={{ width: '100%' }}>
                  {submitting ? '重置中…' : '重置密码'}
                </button>
              </form>
            )}

            <div className="ref-box">
              <div style={{ fontWeight: 600, marginBottom: 6 }}>微信扫码登录（可选）</div>
              <p className="page-sub" style={{ marginBottom: 10 }}>
                支持微信一键登录，登录后也可在「资料与安全」中补绑主邮箱。
              </p>
              <button
                type="button"
                className="secondary"
                style={{ width: '100%' }}
                disabled={wechatLoading || !auth.features.wechat_web_enabled}
                onClick={() => void handleWeChatLogin()}
              >
                {wechatLoading
                  ? '正在跳转微信扫码…'
                  : auth.features.wechat_web_enabled
                    ? '微信扫码登录'
                    : '微信开放平台登录（待配置）'}
              </button>
            </div>

            {auth.features.dev_login_enabled && (
              <form className="ref-box form-stack" onSubmit={(e) => void handleDevLogin(e)}>
                <div
                  style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}
                >
                  <strong>开发快捷登录（Dev Login）</strong>
                  <span className="pill warn">仅测试环境</span>
                </div>
                <div>
                  <label htmlFor="dev-username">用户名（username）</label>
                  <input
                    id="dev-username"
                    value={username}
                    onChange={(e) => setUsername(e.target.value)}
                    placeholder="如 alice"
                  />
                </div>
                <div>
                  <label htmlFor="dev-nickname">昵称（nickname）</label>
                  <input
                    id="dev-nickname"
                    value={nickname}
                    onChange={(e) => setNickname(e.target.value)}
                    placeholder="如 刀塔老哥"
                  />
                </div>
                <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
                  <div>
                    <label htmlFor="dev-role">角色</label>
                    <select
                      id="dev-role"
                      value={role}
                      onChange={(e) => setRole(e.target.value as 'user' | 'admin')}
                    >
                      <option value="user">普通用户</option>
                      <option value="admin">管理员 (admin)</option>
                    </select>
                  </div>
                  <div>
                    <label htmlFor="dev-credits">首建初始积分</label>
                    <input
                      id="dev-credits"
                      type="number"
                      min={0}
                      value={initialCredits}
                      onChange={(e) => setInitialCredits(e.target.value)}
                    />
                  </div>
                </div>
                <button type="submit" disabled={submitting}>
                  {submitting ? '登录中…' : '一键开发登录'}
                </button>
              </form>
            )}
          </div>
        ) : (
          <div className="form-stack">
            <div className="ref-box">
              <div style={{ fontSize: 13 }}>
                主邮箱：
                <strong>
                  {auth.user?.email ? (
                    <span className="mono">{auth.user.email}</span>
                  ) : (
                    '未绑定主邮箱'
                  )}
                </strong>
              </div>
              <div className="field-help">
                昵称：{auth.user?.nickname || '—'} · 内部 ID：
                <span className="mono">{auth.user?.user_id}</span> · 邀请码：
                <strong className="mono">{auth.user?.referral_code}</strong> · 角色：
                {auth.user?.role}
              </div>
              <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap', marginTop: 8 }}>
                <span className={`pill ${auth.user?.email ? 'ok' : 'neutral'}`}>
                  邮箱：
                  {auth.user?.email
                    ? auth.user.email_verified
                      ? '已验证'
                      : '已设'
                    : '未绑'}
                </span>
                <span className={`pill ${auth.user?.wechat_bound ? 'ok' : 'neutral'}`}>
                  微信：{auth.user?.wechat_bound ? '已绑' : '未绑'}
                </span>
                <span className={`pill ${auth.user?.phone ? 'ok' : 'neutral'}`}>
                  手机：{auth.user?.phone || '未绑'}
                </span>
                <span className={`pill ${auth.user && auth.user.steam32_id > 0 ? 'ok' : 'neutral'}`}>
                  Steam32：{auth.user && auth.user.steam32_id > 0 ? `#${auth.user.steam32_id}` : '未绑'}
                </span>
              </div>
            </div>

            {accountTab === 'bindings' ? (
              <>
                <form className="ref-box form-stack" onSubmit={(e) => void handleSaveSteam32(e)}>
                  <label htmlFor="bind-steam32">Dota 2 好友代码（Steam32 ID，可选）</label>
                  <div style={{ display: 'flex', gap: 8 }}>
                    <input
                      id="bind-steam32"
                      inputMode="numeric"
                      value={steamInput}
                      onChange={(e) => {
                        dirtyFieldsRef.current.steam = true;
                        setSteamInput(e.target.value);
                      }}
                      placeholder="例如 170896543（留空或填 0 解绑）"
                    />
                    <button type="submit" className="sm" disabled={submitting}>
                      保存 Steam32
                    </button>
                  </div>
                  <div className="field-help">绑定后工作台将自动填充你的 Steam32 好友代码。</div>
                </form>

                <form className="ref-box form-stack" onSubmit={(e) => void handleSavePhone(e)}>
                  <label htmlFor="bind-phone">手机号（可选绑定）</label>
                  <div style={{ display: 'flex', gap: 8 }}>
                    <input
                      id="bind-phone"
                      type="tel"
                      value={phoneInput}
                      onChange={(e) => {
                        dirtyFieldsRef.current.phone = true;
                        setPhoneInput(e.target.value);
                      }}
                      placeholder="11 位手机号或 +国际区号（留空解绑）"
                    />
                    <button type="submit" className="sm" disabled={submitting}>
                      保存手机
                    </button>
                  </div>
                </form>

                <div className="ref-box form-stack">
                  <div
                    style={{
                      display: 'flex',
                      justifyContent: 'space-between',
                      alignItems: 'center',
                    }}
                  >
                    <strong>微信账号（可选绑定）</strong>
                    <span className={`pill ${auth.user?.wechat_bound ? 'ok' : 'neutral'}`}>
                      {auth.user?.wechat_bound ? '已绑定' : '未绑定'}
                    </span>
                  </div>
                  <div className="field-help">
                    绑定微信后可使用微信扫码快捷登录，并在小程序与 Web 端互通资产。
                  </div>
                  <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap', alignItems: 'center' }}>
                    {auth.user?.wechat_bound ? (
                      !confirmingUnbindWechat ? (
                        <button
                          type="button"
                          className="secondary sm"
                          disabled={submitting}
                          onClick={() => setConfirmingUnbindWechat(true)}
                        >
                          解绑微信
                        </button>
                      ) : (
                        <div
                          className="flex w-full flex-wrap items-center justify-between gap-2 rounded-lg border border-[#ef5350]/35 bg-[#ef5350]/10 px-3 py-2 text-xs text-[#ffb3b1]"
                          data-testid="confirm-unbind-wechat-box"
                        >
                          <span>确认解绑微信账号？解绑后将无法使用微信扫码登录。</span>
                          <div className="flex items-center gap-1.5">
                            <button
                              type="button"
                              className="secondary sm"
                              disabled={submitting}
                              onClick={() => setConfirmingUnbindWechat(false)}
                            >
                              返回
                            </button>
                            <button
                              type="button"
                              className="sm"
                              style={{ background: 'var(--bad, #dc2626)', color: '#fff' }}
                              disabled={submitting}
                              data-testid="confirm-unbind-wechat-btn"
                              onClick={() => void handleUnbindWeChat()}
                            >
                              {submitting ? '解绑中…' : '确认解绑'}
                            </button>
                          </div>
                        </div>
                      )
                    ) : (
                      <button
                        type="button"
                        className="secondary sm"
                        disabled={wechatLoading || !auth.features.wechat_web_enabled}
                        onClick={() => void handleWeChatBind()}
                      >
                        {wechatLoading
                          ? '正在跳转微信扫码…'
                          : auth.features.wechat_web_enabled
                            ? '扫码绑定微信'
                            : '微信开放平台（待配置）'}
                      </button>
                    )}
                  </div>
                </div>
              </>
            ) : accountTab === 'security' ? (
              <>
                <form className="ref-box form-stack" onSubmit={(e) => void handleSaveProfile(e)}>
                  <strong>个人资料</strong>
                  <div>
                    <label htmlFor="me-profile-nickname">昵称</label>
                    <div style={{ display: 'flex', gap: 8 }}>
                      <input
                        id="me-profile-nickname"
                        maxLength={40}
                        value={profileNickname}
                        onChange={(e) => {
                          dirtyFieldsRef.current.nickname = true;
                          setProfileNickname(e.target.value);
                        }}
                        placeholder="输入展示昵称（最多 40 字）"
                        required
                      />
                      <button type="submit" className="sm" disabled={submitting}>
                        保存昵称
                      </button>
                    </div>
                  </div>
                </form>

                <form className="ref-box form-stack" onSubmit={(e) => void handleSaveEmail(e)}>
                  <strong>{auth.user?.email ? '修改主邮箱' : '绑定主邮箱'}</strong>
                  <div>
                    <label htmlFor="me-email-input">主邮箱地址</label>
                    <input
                      id="me-email-input"
                      type="email"
                      value={bindEmailInput}
                      onChange={(e) => {
                        dirtyFieldsRef.current.email = true;
                        setBindEmailInput(e.target.value);
                      }}
                      placeholder="you@example.com"
                      required
                    />
                  </div>
                  <div>
                    <label htmlFor="me-email-code">
                      {emailVerifyRequired ? '邮箱验证码（必填）' : '邮箱验证码（可选）'}
                    </label>
                    <div style={{ display: 'flex', gap: 8 }}>
                      <input
                        id="me-email-code"
                        inputMode="numeric"
                        maxLength={6}
                        value={bindEmailCode}
                        onChange={(e) => setBindEmailCode(e.target.value)}
                        placeholder="6 位数字验证码"
                        required={emailVerifyRequired}
                      />
                      <button
                        type="button"
                        className="secondary sm"
                        style={{ whiteSpace: 'nowrap' }}
                        disabled={sendingCode || cooldowns.bind_email > 0}
                        onClick={() => void handleSendCode(bindEmailInput, 'bind_email')}
                      >
                        {cooldowns.bind_email > 0
                          ? `${cooldowns.bind_email}s 后重发`
                          : sendingCode
                            ? '发送中…'
                            : '发送验证码'}
                      </button>
                    </div>
                  </div>
                  {auth.user?.email && auth.user?.has_password ? (
                    <div>
                      <label htmlFor="me-email-cur-pw">当前密码（修改邮箱需校验）</label>
                      <input
                        id="me-email-cur-pw"
                        type="password"
                        value={emailCurPassword}
                        onChange={(e) => setEmailCurPassword(e.target.value)}
                        placeholder="请输入当前登录密码"
                        required
                      />
                    </div>
                  ) : !auth.user?.has_password ? (
                    <div>
                      <label htmlFor="me-email-init-pw">同时设置登录密码（可选，至少 8 位）</label>
                      <input
                        id="me-email-init-pw"
                        type="password"
                        value={emailInitPassword}
                        onChange={(e) => setEmailInitPassword(e.target.value)}
                        placeholder="留空则稍后设置"
                      />
                    </div>
                  ) : null}
                  <button type="submit" className="sm" disabled={submitting}>
                    保存主邮箱
                  </button>
                </form>

                <form className="ref-box form-stack" onSubmit={(e) => void handleSavePassword(e)}>
                  <strong>{auth.user?.has_password ? '修改登录密码' : '设置登录密码'}</strong>
                  <div className="field-help">修改密码后将自动下线其他已登录设备。</div>
                  {auth.user?.has_password && (
                    <div>
                      <label htmlFor="me-cur-password">当前密码</label>
                      <input
                        id="me-cur-password"
                        type="password"
                        value={curPassword}
                        onChange={(e) => setCurPassword(e.target.value)}
                        placeholder="请输入当前密码"
                        required
                      />
                    </div>
                  )}
                  <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
                    <div>
                      <label htmlFor="me-new-password">新密码（至少 8 位）</label>
                      <input
                        id="me-new-password"
                        type="password"
                        value={newPassword}
                        onChange={(e) => setNewPassword(e.target.value)}
                        placeholder="至少 8 位字符"
                        required
                      />
                    </div>
                    <div>
                      <label htmlFor="me-confirm-new-password">确认新密码</label>
                      <input
                        id="me-confirm-new-password"
                        type="password"
                        value={confirmNewPassword}
                        onChange={(e) => setConfirmNewPassword(e.target.value)}
                        placeholder="再次输入新密码"
                        required
                      />
                    </div>
                  </div>
                  <button type="submit" className="sm" disabled={submitting}>
                    {auth.user?.has_password ? '更新密码' : '设置密码'}
                  </button>
                </form>

                <div
                  className="ref-box form-stack"
                  style={{ borderColor: 'rgba(248, 113, 113, 0.35)' }}
                >
                  <div
                    style={{
                      display: 'flex',
                      justifyContent: 'space-between',
                      alignItems: 'center',
                    }}
                  >
                    <strong style={{ color: 'var(--bad, #f87171)' }}>危险操作：注销账号</strong>
                    {auth.user?.role !== 'admin' && (
                      <button
                        type="button"
                        className="secondary sm"
                        onClick={() => {
                          setDeleteExpanded((v) => !v);
                          setDeletePassword('');
                          setDeleteConfirm('');
                          setError('');
                        }}
                      >
                        {deleteExpanded ? '取消注销' : '注销账号'}
                      </button>
                    )}
                  </div>
                  {auth.user?.role === 'admin' ? (
                    <div className="field-help">
                      超级管理员（admin）账号受保护，不可自助注销。如需调整权限，请通过其他管理员或后端运维操作。
                    </div>
                  ) : !deleteExpanded ? (
                    <div className="field-help">
                      注销将永久匿名化您的邮箱、手机、微信与个人资料并踢出全部登录会话，且无法恢复。
                    </div>
                  ) : (
                    <form className="form-stack" onSubmit={(e) => void handleDeleteAccount(e)}>
                      <div className="field-help" style={{ color: 'var(--bad, #f87171)' }}>
                        此操作不可撤销：账号所有个人标识将被清空，未完成渲染任务时无法注销，历史订单流水将按合规要求保留匿名审计记录。
                      </div>
                      {auth.user?.has_password && (
                        <div>
                          <label htmlFor="me-delete-password">当前登录密码</label>
                          <input
                            id="me-delete-password"
                            type="password"
                            value={deletePassword}
                            onChange={(e) => setDeletePassword(e.target.value)}
                            placeholder="请输入当前密码以验证身份"
                            required
                          />
                        </div>
                      )}
                      <div>
                        <label htmlFor="me-delete-confirm">输入 DELETE 确认注销</label>
                        <input
                          id="me-delete-confirm"
                          value={deleteConfirm}
                          onChange={(e) => setDeleteConfirm(e.target.value)}
                          placeholder="DELETE"
                          required
                        />
                      </div>
                      <button
                        type="submit"
                        className="sm"
                        style={{ background: 'var(--bad, #dc2626)', color: '#fff' }}
                        disabled={
                          submitting ||
                          deleteConfirm.trim().toUpperCase() !== 'DELETE' ||
                          (Boolean(auth.user?.has_password) && !deletePassword)
                        }
                      >
                        {submitting ? '注销中…' : '确认永久注销'}
                      </button>
                    </form>
                  )}
                </div>
              </>
            ) : (
              <div className="ref-box form-stack" data-testid="sessions-panel">
                <div
                  style={{
                    display: 'flex',
                    justifyContent: 'space-between',
                    alignItems: 'center',
                    gap: 8,
                    flexWrap: 'wrap',
                  }}
                >
                  <strong>已登录设备（{sessions.length}）</strong>
                  <div style={{ display: 'flex', gap: 6 }}>
                    <button
                      type="button"
                      className="secondary sm"
                      disabled={sessionsLoading || submitting}
                      onClick={() => void loadSessions()}
                    >
                      刷新
                    </button>
                    <button
                      type="button"
                      className="secondary sm"
                      disabled={sessionsLoading || submitting || otherSessionsCount === 0}
                      onClick={() => void handleRevokeOtherSessions()}
                    >
                      下线其他全部设备
                    </button>
                  </div>
                </div>

                {sessionsLoading && sessions.length === 0 ? (
                  <div className="field-help">正在加载登录设备…</div>
                ) : sessions.length === 0 ? (
                  <div className="field-help">暂无活跃登录会话。</div>
                ) : (
                  <div className="form-stack">
                    {sessions.map((s) => (
                      <div
                        key={s.session_id}
                        style={{
                          display: 'flex',
                          justifyContent: 'space-between',
                          alignItems: 'center',
                          gap: 10,
                          padding: '10px 12px',
                          border: '1px solid rgba(148, 163, 184, 0.2)',
                          borderRadius: 8,
                        }}
                      >
                        <div style={{ minWidth: 0 }}>
                          <div style={{ display: 'flex', gap: 6, alignItems: 'center', flexWrap: 'wrap' }}>
                            <strong>{CLIENT_TYPE_LABELS[s.client_type] || s.client_type || '未知设备'}</strong>
                            {s.is_current && <span className="pill ok">当前设备</span>}
                            <span className="pill neutral mono">{s.session_id}</span>
                          </div>
                          <div className="field-help">
                            IP：<span className="mono">{s.client_ip || '未知'}</span> · 最近活跃：
                            {fmtISOTime(s.last_seen_at)}
                          </div>
                          {s.user_agent && (
                            <div
                              className="field-help"
                              style={{
                                overflow: 'hidden',
                                textOverflow: 'ellipsis',
                                whiteSpace: 'nowrap',
                                maxWidth: 340,
                              }}
                              title={s.user_agent}
                            >
                              {s.user_agent}
                            </div>
                          )}
                        </div>
                        {!s.is_current && (
                          <button
                            type="button"
                            className="secondary sm"
                            disabled={submitting}
                            onClick={() => void handleRevokeSession(s.session_id)}
                          >
                            下线
                          </button>
                        )}
                      </div>
                    ))}
                  </div>
                )}
              </div>
            )}

            <div style={{ display: 'flex', justifyContent: 'flex-end' }}>
              <button type="button" className="secondary" onClick={closeAuthModal}>
                关闭
              </button>
            </div>
          </div>
        )}
      </div>
    </div>
  );
}

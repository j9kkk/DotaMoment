import React, { useEffect, useState } from 'react';
import { devLogin, getWeChatQR, updateSteam32 } from '../api/auth';
import { ApiError } from '../api/client';
import { useAuth } from '../context/AuthContext';
import { STORAGE_STEAM_KEY, safeLocalStorageSet } from '../utils/format';

export function AuthModal() {
  const { auth, authModalOpen, authModalTab, closeAuthModal, refreshAuth } = useAuth();
  const [tab, setTab] = useState<'login' | 'steam'>(authModalTab);

  // Dev 登录状态
  const [username, setUsername] = useState('alice');
  const [nickname, setNickname] = useState('刀塔老哥');
  const [role, setRole] = useState<'user' | 'admin'>('user');
  const [initialCredits, setInitialCredits] = useState('50');

  // Steam32 绑定状态
  const [steamInput, setSteamInput] = useState('');

  // 微信登录状态
  const [wechatLoading, setWechatLoading] = useState(false);

  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState('');
  const [message, setMessage] = useState('');

  useEffect(() => {
    if (!authModalOpen) return;
    setTab(auth.authenticated ? 'steam' : authModalTab);
    setSteamInput(auth.user && auth.user.steam32_id > 0 ? String(auth.user.steam32_id) : '');
    setError('');
    setMessage('');
  }, [authModalOpen, authModalTab, auth.authenticated, auth.user]);

  if (!authModalOpen) return null;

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
      }
      await refreshAuth();
      setMessage(num > 0 ? `已绑定 Steam32 #${num}` : '已解绑 Steam32');
    } catch (e) {
      setError(e instanceof Error ? e.message : '保存 Steam32 失败');
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <div
      className="modal-backdrop"
      role="dialog"
      aria-modal="true"
      aria-label="账号登录与设置"
      onClick={(e) => {
        if (e.target === e.currentTarget) closeAuthModal();
      }}
    >
      <div className="modal-card">
        <div className="modal-head">
          <h2>{auth.authenticated ? '账号与 Steam32 设置' : '登录 DotaMoment'}</h2>
          <button
            type="button"
            className="modal-close"
            onClick={closeAuthModal}
            aria-label="关闭弹窗"
          >
            ×
          </button>
        </div>

        {auth.authenticated && (
          <div className="modal-tabs">
            <button
              type="button"
              className={tab === 'steam' ? 'sm' : 'secondary sm'}
              onClick={() => setTab('steam')}
            >
              绑定 Steam32
            </button>
          </div>
        )}

        {error && <div className="notice error">{error}</div>}
        {message && <div className="notice ok">{message}</div>}

        {!auth.authenticated ? (
          <div className="form-stack">
            <div className="ref-box">
              <div style={{ fontWeight: 600, marginBottom: 6 }}>微信扫码登录</div>
              <p className="page-sub" style={{ marginBottom: 10 }}>
                首次登录自动赠送新用户积分，解锁 1080p60 原画、去水印、自定义角标与云端成片库。
              </p>
              <button
                type="button"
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
                <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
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
                <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: 10 }}>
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
          <form className="form-stack" onSubmit={(e) => void handleSaveSteam32(e)}>
            <div className="ref-box">
              <div style={{ fontSize: 13 }}>
                当前账号：<strong>{auth.user?.nickname || auth.user?.user_id}</strong>（
                <span className="mono">{auth.user?.user_id}</span>）
              </div>
              <div className="field-help">
                邀请码：<strong className="mono">{auth.user?.referral_code}</strong> · 角色：
                {auth.user?.role}
              </div>
            </div>
            <div>
              <label htmlFor="bind-steam32">Dota 2 好友代码（Steam32 ID）</label>
              <input
                id="bind-steam32"
                inputMode="numeric"
                value={steamInput}
                onChange={(e) => setSteamInput(e.target.value)}
                placeholder="例如 170896543（留空或填 0 解绑）"
              />
              <div className="field-help">绑定后工作台将自动填充你的 Steam32 好友代码。</div>
            </div>
            <div style={{ display: 'flex', gap: 8, justifyContent: 'flex-end' }}>
              <button type="button" className="secondary" onClick={closeAuthModal}>
                关闭
              </button>
              <button type="submit" disabled={submitting}>
                {submitting ? '保存中…' : '保存 Steam32'}
              </button>
            </div>
          </form>
        )}
      </div>
    </div>
  );
}

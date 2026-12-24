import {
  AlertTriangle,
  Bell,
  Clock,
  KeyRound,
  Laptop,
  Link2,
  RefreshCw,
  Settings as SettingsIcon,
  Shield,
  Sparkles,
} from 'lucide-react';
import { useCallback, useEffect, useRef, useState } from 'react';
import { Link } from 'react-router-dom';
import { updateProfile, updateSteam32 } from '../api/auth';
import { ApiError } from '../api/client';
import {
  checkWatchNow,
  dismissWatchAlert,
  getWatchStatus,
  listWatchAlerts,
  updateWatchConfig,
} from '../api/creator';
import { useAuth } from '../context/AuthContext';
import type { WatchAlert, WatchConfig } from '../types/api';
import {
  PLAN_NAME_TEXT,
  STORAGE_STEAM_KEY,
  fmtExactTime,
  fmtISOTime,
  safeLocalStorageGet,
  safeLocalStorageRemove,
  safeLocalStorageSet,
} from '../utils/format';

function formatLastCheckedAt(raw?: string | number | null): string {
  if (raw === null || raw === undefined || raw === '' || raw === 0 || raw === '0') {
    return '尚未巡检';
  }
  if (typeof raw === 'number') {
    if (!Number.isFinite(raw) || raw <= 0) return '尚未巡检';
    const ms = raw > 1e12 ? raw : raw * 1000;
    return fmtISOTime(new Date(ms).toISOString());
  }
  const trimmed = String(raw).trim();
  if (!trimmed) return '尚未巡检';
  if (/^\d+$/.test(trimmed)) {
    const num = Number(trimmed);
    if (!Number.isFinite(num) || num <= 0) return '尚未巡检';
    return num > 1e12 ? fmtISOTime(new Date(num).toISOString()) : fmtExactTime(num) || '尚未巡检';
  }
  return fmtISOTime(trimmed);
}

export function Settings() {
  const { auth, authStatus, openAuthModal, refreshAuth } = useAuth();
  const user = auth.user;
  const isReady = authStatus === 'ready';
  const isAdmin = Boolean(isReady && auth.authenticated && (user?.role === 'admin' || auth.unlimited_credits));
  const boundSteam32 = user && user.steam32_id > 0 ? user.steam32_id : 0;
  const canAccessWatchApi = isReady && (!auth.auth_enabled || auth.authenticated);
  const requiresSteamBind = isReady && auth.auth_enabled && boundSteam32 <= 0;

  const [watchConfig, setWatchConfig] = useState<WatchConfig | null>(null);
  const [watchEligible, setWatchEligible] = useState(false);
  const [watcherEnabledOnServer, setWatcherEnabledOnServer] = useState(
    () => auth.features.watcher_enabled !== false,
  );
  const [watchLoaded, setWatchLoaded] = useState(false);
  const [watchLastCheckedAt, setWatchLastCheckedAt] = useState<string | number | null>(null);
  const [watchEnabledDraft, setWatchEnabledDraft] = useState(false);
  const [watchMinKillsDraft, setWatchMinKillsDraft] = useState('10');
  const [watchAutoRenderDraft, setWatchAutoRenderDraft] = useState(false);
  const [watchDailyLimitDraft, setWatchDailyLimitDraft] = useState(2);
  const [watchEmailNotifyDraft, setWatchEmailNotifyDraft] = useState(false);
  const [watchAutoRenderedToday, setWatchAutoRenderedToday] = useState(0);
  const [localSteamDraft, setLocalSteamDraft] = useState(() => safeLocalStorageGet(STORAGE_STEAM_KEY));
  const [inlineSteamDraft, setInlineSteamDraft] = useState('');
  const [inlineSteamSaving, setInlineSteamSaving] = useState(false);
  const [inlineNickDraft, setInlineNickDraft] = useState('');
  const [inlineNickSaving, setInlineNickSaving] = useState(false);
  const dirtyFieldsRef = useRef({ steam: false, nickname: false });
  const lastUserIdRef = useRef<string | null>(null);
  const [watchLoading, setWatchLoading] = useState(false);
  const [watchSaving, setWatchSaving] = useState(false);
  const [watchChecking, setWatchChecking] = useState(false);
  const [dismissingAlertId, setDismissingAlertId] = useState<number | null>(null);
  const [unreadAlerts, setUnreadAlerts] = useState<WatchAlert[]>([]);
  const [notice, setNotice] = useState('');
  const [noticeKind, setNoticeKind] = useState<'' | 'ok' | 'error'>('');

  useEffect(() => {
    if (!isReady) return;
    if (auth.auth_enabled && user) {
      const switchedUser = lastUserIdRef.current !== user.user_id;
      if (switchedUser) {
        lastUserIdRef.current = user.user_id;
        dirtyFieldsRef.current = { steam: false, nickname: false };
      }
      if (switchedUser || !dirtyFieldsRef.current.steam) {
        setInlineSteamDraft(user.steam32_id > 0 ? String(user.steam32_id) : '');
      }
      if (switchedUser || !dirtyFieldsRef.current.nickname) {
        setInlineNickDraft(user.nickname || '');
      }
    } else if (!auth.auth_enabled) {
      const switchedMode = lastUserIdRef.current !== '__open__';
      if (switchedMode) {
        lastUserIdRef.current = '__open__';
        dirtyFieldsRef.current = { steam: false, nickname: false };
      }
      const saved = safeLocalStorageGet(STORAGE_STEAM_KEY);
      if (switchedMode || !dirtyFieldsRef.current.steam) {
        setInlineSteamDraft(saved);
      }
      if (saved) setLocalSteamDraft((prev) => prev || saved);
    }
  }, [isReady, auth.auth_enabled, user?.user_id, user?.steam32_id, user?.nickname]);

  const showNotice = useCallback((msg: string, kind: '' | 'ok' | 'error' = '') => {
    setNotice(msg);
    setNoticeKind(kind);
  }, []);

  // 解耦草稿状态：绝不把 localSteamDraft 放进依赖数组，彻底杜绝击键重拉覆盖表单草稿
  const loadWatchState = useCallback(async () => {
    if (!canAccessWatchApi) {
      setWatchConfig(null);
      setWatchEligible(false);
      setWatchLastCheckedAt(null);
      setWatchLoaded(false);
      setUnreadAlerts([]);
      return;
    }
    setWatchLoading(true);
    try {
      const [watchRes, alertsRes] = await Promise.allSettled([
        getWatchStatus(),
        listWatchAlerts('unread', 20),
      ]);
      if (watchRes.status === 'fulfilled' && watchRes.value) {
        const w = watchRes.value.watch || null;
        setWatchConfig(w);
        setWatchEligible(Boolean(watchRes.value.eligible));
        setWatcherEnabledOnServer(Boolean(watchRes.value.watcher_enabled));
        setWatchLastCheckedAt(watchRes.value.last_checked_at ?? w?.last_checked_at ?? null);
        setWatchEnabledDraft(Boolean(w?.enabled));
        setWatchAutoRenderDraft(Boolean(w?.auto_render));
        if (typeof w?.auto_render_daily_limit === 'number' && w.auto_render_daily_limit >= 1) {
          setWatchDailyLimitDraft(Math.max(1, Math.min(5, Math.round(w.auto_render_daily_limit))));
        } else {
          setWatchDailyLimitDraft(2);
        }
        setWatchEmailNotifyDraft(Boolean(w?.email_notify));
        setWatchAutoRenderedToday(
          Number(watchRes.value.auto_rendered_today ?? w?.auto_rendered_today ?? 0) || 0,
        );
        if (w?.min_kills) {
          setWatchMinKillsDraft(String(w.min_kills));
        }
        if (w?.steam32_id) {
          setLocalSteamDraft((prev) => prev || String(w.steam32_id));
        }
        setWatchLoaded(true);
      }
      if (alertsRes.status === 'fulfilled' && alertsRes.value) {
        setUnreadAlerts(Array.isArray(alertsRes.value.items) ? alertsRes.value.items : []);
      }
    } finally {
      setWatchLoading(false);
    }
  }, [canAccessWatchApi]);

  useEffect(() => {
    void loadWatchState();
  }, [loadWatchState, boundSteam32, auth.subscription?.status]);

  if (authStatus === 'loading') {
    return (
      <div className="dm-shell-bg">
        <main className="page-main">
          <div className="card py-12 text-center text-sm text-white/65">
            正在同步账号状态与创作者设置…
          </div>
        </main>
      </div>
    );
  }

  if (authStatus === 'error') {
    return (
      <div className="dm-shell-bg">
        <main className="page-main">
          <div className="card py-12 text-center">
            <SettingsIcon className="mx-auto h-8 w-8 text-[#ef5350]" />
            <h1 className="mt-3 mb-2 text-xl font-extrabold text-white">账号服务暂不可用</h1>
            <p className="page-sub mb-5">请检查网络后重试加载账号设置。</p>
            <button type="button" className="dm-btn" onClick={() => void refreshAuth()}>
              重试连接
            </button>
          </div>
        </main>
      </div>
    );
  }

  if (auth.auth_enabled && !auth.authenticated) {
    return (
      <div className="dm-shell-bg">
        <main className="page-main">
          <div className="card py-12 text-center">
            <SettingsIcon className="mx-auto h-8 w-8 text-[#f0b849]" />
            <h1 className="mt-3 mb-2 text-xl font-extrabold text-white">请先登录管理账号设置</h1>
            <p className="page-sub mb-5">
              登录后可管理 Steam32 好友代码、赛后高光自动监测、微信/手机绑定与安全设置。
            </p>
            <button type="button" className="dm-btn" onClick={() => openAuthModal('login')}>
              立即登录 / 注册
            </button>
          </div>
        </main>
      </div>
    );
  }

  const serverWatcherDisabled =
    (watchLoaded && !watcherEnabledOnServer) || auth.features.watcher_enabled === false;
  const membershipWatchDisabled = watchLoaded && auth.auth_enabled && !watchEligible;
  const watchFeatureBlocked = serverWatcherDisabled || membershipWatchDisabled;

  const handleSaveInlineSteam = async (ev: React.FormEvent) => {
    ev.preventDefault();
    const trimmed = inlineSteamDraft.trim();
    const num = trimmed === '' ? 0 : Number(trimmed);
    if (!Number.isInteger(num) || num < 0 || num > 4294967295) {
      showNotice('请输入有效的 Steam32 好友代码（正整数），留空或填 0 表示解绑', 'error');
      return;
    }
    if (!auth.auth_enabled) {
      dirtyFieldsRef.current.steam = false;
      if (num > 0) {
        safeLocalStorageSet(STORAGE_STEAM_KEY, String(num));
        setLocalSteamDraft(String(num));
        setInlineSteamDraft(String(num));
        showNotice(`已保存默认 Steam32 #${num}`, 'ok');
      } else {
        safeLocalStorageRemove(STORAGE_STEAM_KEY);
        setLocalSteamDraft('');
        setInlineSteamDraft('');
        showNotice('已清除默认 Steam32', 'ok');
      }
      return;
    }
    setInlineSteamSaving(true);
    try {
      await updateSteam32(num);
      if (num > 0) {
        safeLocalStorageSet(STORAGE_STEAM_KEY, String(num));
      } else {
        safeLocalStorageRemove(STORAGE_STEAM_KEY);
      }
      dirtyFieldsRef.current.steam = false;
      setInlineSteamDraft(num > 0 ? String(num) : '');
      await refreshAuth();
      showNotice(num > 0 ? `已绑定 Steam32 #${num}` : '已解绑 Steam32', 'ok');
    } catch (e) {
      showNotice(`保存 Steam32 失败：${e instanceof Error ? e.message : '未知错误'}`, 'error');
    } finally {
      setInlineSteamSaving(false);
    }
  };

  const handleSaveInlineNickname = async (ev: React.FormEvent) => {
    ev.preventDefault();
    if (!auth.auth_enabled) return;
    const clean = inlineNickDraft.trim();
    if (!clean) {
      showNotice('昵称不能为空', 'error');
      return;
    }
    setInlineNickSaving(true);
    try {
      const res = await updateProfile({ nickname: clean });
      dirtyFieldsRef.current.nickname = false;
      setInlineNickDraft(res.user.nickname);
      await refreshAuth();
      showNotice(`昵称已更新为「${res.user.nickname}」`, 'ok');
    } catch (e) {
      showNotice(`更新昵称失败：${e instanceof Error ? e.message : '未知错误'}`, 'error');
    } finally {
      setInlineNickSaving(false);
    }
  };

  const handleSaveWatch = async (ev?: React.FormEvent) => {
    ev?.preventDefault();
    const enabledVal = watchEnabledDraft;
    if (serverWatcherDisabled && enabledVal) {
      showNotice('当前服务端未开启赛后自动监测，请联系管理员开启后再启用', 'error');
      setWatchEnabledDraft(false);
      return;
    }
    if (membershipWatchDisabled) {
      showNotice('赛后高光自动监测为创作者月卡/季卡专属权益，请先开通会员', 'error');
      return;
    }
    if (auth.auth_enabled && enabledVal && boundSteam32 <= 0) {
      showNotice('请先绑定 Dota 2 好友代码（Steam32 ID）后再开启赛后自动监测', 'error');
      setWatchEnabledDraft(false);
      return;
    }

    const effectiveSteam = auth.auth_enabled
      ? boundSteam32 || watchConfig?.steam32_id || 0
      : Number(localSteamDraft.trim()) || watchConfig?.steam32_id || 0;

    if (!Number.isInteger(effectiveSteam) || effectiveSteam <= 0) {
      showNotice('请先填写或绑定有效的 Dota 2 好友代码（Steam32 ID）', 'error');
      return;
    }

    const parsedMinKills = Number(watchMinKillsDraft);
    const minKills = Number.isFinite(parsedMinKills)
      ? Math.max(5, Math.min(30, Math.round(parsedMinKills)))
      : 10;

    const dailyLimit = Math.max(1, Math.min(5, Math.round(Number(watchDailyLimitDraft) || 2)));

    setWatchSaving(true);
    try {
      const res = await updateWatchConfig({
        steam32_id: effectiveSteam,
        enabled: enabledVal,
        min_kills: minKills,
        notify_wechat: false,
        auto_render: watchAutoRenderDraft,
        auto_render_daily_limit: dailyLimit,
        email_notify: watchEmailNotifyDraft,
      });
      setWatchConfig(res.watch);
      setWatchEligible(Boolean(res.eligible));
      setWatchEnabledDraft(Boolean(res.watch.enabled));
      setWatchMinKillsDraft(String(res.watch.min_kills));
      setWatchAutoRenderDraft(Boolean(res.watch.auto_render));
      if (typeof res.watch.auto_render_daily_limit === 'number' && res.watch.auto_render_daily_limit >= 1) {
        setWatchDailyLimitDraft(Math.max(1, Math.min(5, Math.round(res.watch.auto_render_daily_limit))));
      }
      setWatchEmailNotifyDraft(Boolean(res.watch.email_notify));
      setWatchAutoRenderedToday(
        Number(res.auto_rendered_today ?? res.watch.auto_rendered_today ?? 0) || 0,
      );
      if (res.watch.last_checked_at) {
        setWatchLastCheckedAt(res.watch.last_checked_at);
      }
      showNotice(
        res.watch.enabled
          ? `已保存并开启赛后自动监测（Steam32 #${res.watch.steam32_id}，阈值 ≥ ${res.watch.min_kills} 杀）`
          : '已保存监测设置（当前处于关闭状态）',
        'ok',
      );
    } catch (e) {
      if (e instanceof ApiError) {
        if (e.code === 'WATCHER_DISABLED') {
          setWatchEnabledDraft(false);
          setWatcherEnabledOnServer(false);
          showNotice(e.message || '当前服务未开启赛后自动监测，请联系管理员开启', 'error');
          return;
        }
        if (e.code === 'STEAM_BIND_REQUIRED') {
          setWatchEnabledDraft(false);
          showNotice(e.message || '请先绑定 Steam32 ID 后再开启赛后自动监测', 'error');
          return;
        }
        if (e.code === 'SUBSCRIPTION_REQUIRED') {
          setWatchEnabledDraft(false);
          showNotice(e.message || '赛后自动监测为创作者月卡/季卡专属权益，请先开通会员', 'error');
          return;
        }
      }
      showNotice(`保存监测设置失败：${e instanceof Error ? e.message : '未知错误'}`, 'error');
    } finally {
      setWatchSaving(false);
    }
  };

  const handleCheckWatchNow = async () => {
    if (watchFeatureBlocked) return;
    if (requiresSteamBind) {
      showNotice('请先绑定 Dota 2 好友代码（Steam32 ID）后再执行检测', 'error');
      return;
    }
    setWatchChecking(true);
    try {
      const res = await checkWatchNow();
      setWatchLastCheckedAt(new Date().toISOString());
      if (Array.isArray(res.new_alerts) && res.new_alerts.length > 0) {
        setUnreadAlerts((prev) => {
          const existing = new Set(prev.map((a) => a.alert_id));
          return [...res.new_alerts.filter((a) => !existing.has(a.alert_id)), ...prev];
        });
        showNotice(
          `扫描完成（共检查 ${res.checked_matches} 场），发现 ${res.new_alerts.length} 条新高光对局提醒！可直接在下方前往创作台制作`,
          'ok',
        );
      } else {
        showNotice(`扫描完成（共检查 ${res.checked_matches} 场），暂无新的高光对局提醒`, '');
      }
    } catch (e) {
      if (e instanceof ApiError) {
        if (e.code === 'WATCHER_DISABLED') {
          setWatcherEnabledOnServer(false);
          showNotice(e.message || '当前服务未开启赛后自动监测，请联系管理员开启', 'error');
          return;
        }
        if (e.code === 'STEAM_BIND_REQUIRED') {
          showNotice(e.message || '请先绑定 Steam32 ID 后再执行检测', 'error');
          return;
        }
        if (e.code === 'WATCH_NOT_CONFIGURED') {
          showNotice('请先点击「保存监测设置」后再执行立即检测', 'error');
          return;
        }
        if (e.code === 'RATE_LIMITED') {
          showNotice(e.message || '检测过于频繁，请稍候 1 分钟后再试', 'error');
          return;
        }
        if (e.code === 'SUBSCRIPTION_REQUIRED') {
          showNotice(e.message || '赛后自动监测为创作者月卡/季卡专属权益', 'error');
          return;
        }
      }
      showNotice(`立即检测失败：${e instanceof Error ? e.message : '未知错误'}`, 'error');
    } finally {
      setWatchChecking(false);
    }
  };

  const handleDismissAlert = async (alertId: number) => {
    if (dismissingAlertId !== null) return;
    setDismissingAlertId(alertId);
    try {
      await dismissWatchAlert(alertId);
      setUnreadAlerts((prev) => prev.filter((a) => a.alert_id !== alertId));
      showNotice('已忽略该条赛后高光提醒', '');
    } catch (e) {
      showNotice(`忽略提醒失败：${e instanceof Error ? e.message : '未知错误'}`, 'error');
    } finally {
      setDismissingAlertId(null);
    }
  };

  return (
    <div className="dm-shell-bg">
      <main className="page-main">
        <div className="page-header">
          <div>
            <div className="mb-1.5 inline-flex items-center gap-2 text-[11px] font-bold uppercase tracking-[0.16em] text-[#f0b849]">
              <SettingsIcon className="h-3.5 w-3.5" />
              ACCOUNT &amp; CREATOR SETTINGS
            </div>
            <h1>账号与创作者设置</h1>
            <p className="page-sub">
              集中管理你的 Steam32 好友代码、赛后高光自动监测、登录设备与安全项。
            </p>
          </div>
          <Link to="/studio" className="btn secondary sm">
            返回创作台
          </Link>
        </div>

        {notice && (
          <div
            className={`notice${noticeKind ? ` ${noticeKind}` : ''}`}
            role="status"
            data-testid="settings-notice"
          >
            <span>{notice}</span>
            <button type="button" className="dm-btn secondary sm" onClick={() => setNotice('')}>
              关闭
            </button>
          </div>
        )}

        <div className="grid grid-cols-1 gap-4 md:grid-cols-2">
          {/* 1. 绑定管理 */}
          <section className="card !mb-0 flex flex-col justify-between gap-4">
            <div>
              <div className="flex items-center gap-2 text-base font-bold text-white">
                <Link2 className="h-4 w-4 text-[#38bdf8]" />
                账号与身份绑定
              </div>
              <div className="mt-3 space-y-2.5 text-xs text-white/70">
                <div className="flex items-center justify-between border-b border-white/6 pb-2">
                  <span>主邮箱</span>
                  <span className="mono text-white">
                    {!auth.auth_enabled ? '本地开放模式' : user?.email || '未绑定'}
                  </span>
                </div>
                <form
                  className="space-y-1.5 border-b border-white/6 pb-2.5"
                  onSubmit={(e) => void handleSaveInlineSteam(e)}
                >
                  <div className="flex items-center justify-between">
                    <label htmlFor="settings-steam32" className="!mb-0 text-xs text-white/70">
                      Dota 2 好友代码 (Steam32)
                    </label>
                    <span
                      className={
                        (auth.auth_enabled ? boundSteam32 : Number(localSteamDraft) || 0) > 0
                          ? 'mono font-bold text-[#30d18d]'
                          : 'pill warn'
                      }
                    >
                      {auth.auth_enabled
                        ? boundSteam32 > 0
                          ? `#${boundSteam32}`
                          : '未绑定'
                        : Number(localSteamDraft) > 0
                          ? `#${localSteamDraft}`
                          : '未设置'}
                    </span>
                  </div>
                  <div className="flex items-center gap-2">
                    <input
                      id="settings-steam32"
                      inputMode="numeric"
                      value={inlineSteamDraft}
                      onChange={(e) => {
                        dirtyFieldsRef.current.steam = true;
                        setInlineSteamDraft(e.target.value);
                      }}
                      placeholder="例如 172287252（留空或填 0 解绑）"
                      className="mono !py-1.5 text-xs"
                    />
                    <button
                      type="submit"
                      className="dm-btn sm shrink-0"
                      disabled={inlineSteamSaving}
                    >
                      {inlineSteamSaving ? '保存中…' : '保存 Steam32'}
                    </button>
                  </div>
                </form>
                {auth.auth_enabled && (
                  <>
                    <div className="flex items-center justify-between border-b border-white/6 pb-2">
                      <span>手机号</span>
                      <span className="mono text-white">{user?.phone || '未绑定'}</span>
                    </div>
                    <div className="flex items-center justify-between">
                      <span>微信账号</span>
                      <span className={user?.wechat_bound ? 'pill ok' : 'pill neutral'}>
                        {user?.wechat_bound ? '已绑定' : '未绑定'}
                      </span>
                    </div>
                  </>
                )}
              </div>
            </div>
            {auth.auth_enabled && (
              <div className="flex flex-wrap gap-2">
                <button
                  type="button"
                  className="dm-btn secondary flex-1"
                  onClick={() => openAuthModal('steam')}
                >
                  管理绑定（Steam32/手机/微信）
                </button>
                <button
                  type="button"
                  className="dm-btn secondary flex-1"
                  onClick={() => openAuthModal('security')}
                >
                  修改主邮箱与安全
                </button>
              </div>
            )}
          </section>

          {/* 2. 资料与安全 */}
          <section className="card !mb-0 flex flex-col justify-between gap-4">
            <div>
              <div className="flex items-center gap-2 text-base font-bold text-white">
                <Shield className="h-4 w-4 text-[#f0b849]" />
                个人资料与账号安全
              </div>
              <div className="mt-3 space-y-2.5 text-xs text-white/70">
                {auth.auth_enabled ? (
                  <form
                    className="space-y-1.5 border-b border-white/6 pb-2.5"
                    onSubmit={(e) => void handleSaveInlineNickname(e)}
                  >
                    <div className="flex items-center justify-between">
                      <label htmlFor="settings-nickname" className="!mb-0 text-xs text-white/70">
                        昵称
                      </label>
                      <span className="font-semibold text-white">{user?.nickname || '未设置'}</span>
                    </div>
                    <div className="flex items-center gap-2">
                      <input
                        id="settings-nickname"
                        maxLength={40}
                        value={inlineNickDraft}
                        onChange={(e) => {
                          dirtyFieldsRef.current.nickname = true;
                          setInlineNickDraft(e.target.value);
                        }}
                        placeholder="输入展示昵称（最多 40 字）"
                        className="!py-1.5 text-xs"
                      />
                      <button
                        type="submit"
                        className="dm-btn sm shrink-0"
                        disabled={inlineNickSaving}
                      >
                        {inlineNickSaving ? '保存中…' : '保存昵称'}
                      </button>
                    </div>
                  </form>
                ) : (
                  <div className="flex items-center justify-between border-b border-white/6 pb-2">
                    <span>运行模式</span>
                    <span className="pill ok">本地开放模式</span>
                  </div>
                )}
                {auth.auth_enabled && (
                  <div className="flex items-center justify-between border-b border-white/6 pb-2">
                    <span>登录密码</span>
                    <span className={user?.has_password ? 'pill ok' : 'pill warn'}>
                      {user?.has_password ? '已设置' : '未设置'}
                    </span>
                  </div>
                )}
                <div className="flex items-center justify-between">
                  <span>身份与会员状态</span>
                  <span
                    className="font-semibold text-[#f0b849]"
                    data-testid="settings-membership-status"
                  >
                    {!auth.auth_enabled
                      ? '开源全开放'
                      : isAdmin
                        ? '管理员全特权'
                        : auth.subscription?.status === 'active'
                          ? PLAN_NAME_TEXT[auth.subscription.plan_code] || '创作者会员'
                          : '普通用户'}
                  </span>
                </div>
              </div>
            </div>
            {auth.auth_enabled && (
              <div className="flex flex-wrap gap-2">
                <button
                  type="button"
                  className="dm-btn secondary flex-1"
                  onClick={() => openAuthModal('security')}
                >
                  <KeyRound className="h-3.5 w-3.5" />
                  修改主邮箱与安全
                </button>
                <button
                  type="button"
                  className="dm-btn secondary flex-1"
                  onClick={() => openAuthModal('sessions')}
                >
                  <Laptop className="h-3.5 w-3.5" />
                  登录设备管理
                </button>
              </div>
            )}
          </section>

          {/* 3. 赛后高光自动监测（统一表单提交 + 状态透明 + 就地处理提醒） */}
          <section
            className="card !mb-0 md:col-span-2 space-y-4"
            aria-label="赛后高光自动监测"
            data-testid="watch-control-card"
          >
            <div className="flex flex-wrap items-start justify-between gap-3">
              <div className="flex items-start gap-3">
                <div className="flex h-10 w-10 shrink-0 items-center justify-center rounded-xl bg-[#f0b849]/15 text-[#f0b849]">
                  <Bell className="h-5 w-5" />
                </div>
                <div>
                  <div className="flex flex-wrap items-center gap-2 text-base font-bold text-white">
                    <span>赛后高光自动监测</span>
                    {watchEligible ? (
                      <span className="pill ok">已解锁</span>
                    ) : (
                      <span className="pill gold">月卡专属</span>
                    )}
                    {serverWatcherDisabled && (
                      <span className="pill warn">服务端未开启</span>
                    )}
                    {boundSteam32 > 0 ? (
                      <span className="pill neutral mono">绑定 Steam32 #{boundSteam32}</span>
                    ) : auth.auth_enabled ? (
                      <span className="pill warn">未绑定 Steam32</span>
                    ) : null}
                  </div>
                  <p className="mt-1 mb-0 text-xs text-white/65">
                    赛后高光自动发现（发现后站内提醒，不会自动录屏扣费）：定期巡检你绑定账号的近期对局，命中高杀或高 KDA 胜局后生成站内提醒，由你确认后再制作成片。
                  </p>
                  <div
                    className="mt-1.5 inline-flex items-center gap-1.5 text-[11px] text-white/50"
                    data-testid="watch-last-checked"
                  >
                    <Clock className="h-3 w-3" />
                    <span>最近巡检时间：{formatLastCheckedAt(watchLastCheckedAt)}</span>
                  </div>
                </div>
              </div>

              <div className="flex items-center gap-2">
                {auth.auth_enabled && !watchEligible && (
                  <Link to="/billing" className="btn gold sm">
                    开通月卡解锁
                  </Link>
                )}
                {unreadAlerts.length > 0 && (
                  <Link to="/studio" className="btn sm">
                    <Sparkles className="h-3.5 w-3.5" />
                    查看 {unreadAlerts.length} 条未读高光
                  </Link>
                )}
              </div>
            </div>

            {watchFeatureBlocked && (
              <div
                className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-[#f0b849]/35 bg-[#f0b849]/10 px-4 py-3 text-xs text-white/85"
                role="status"
                data-testid="watch-disabled-reason"
              >
                <div className="flex items-start gap-2">
                  <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0 text-[#f0b849]" />
                  <div>
                    {serverWatcherDisabled ? (
                      <span>
                        <strong>服务端暂未开启赛后自动监测：</strong>
                        当前环境未启用后台 Watcher 服务，已禁用自动监测开关与「立即检测」按钮，请联系管理员开启。
                      </span>
                    ) : (
                      <span>
                        <strong>需要创作者月卡 / 季卡会员：</strong>
                        赛后高光自动监测为会员专属权益，开通会员后即可开启开关并使用「立即检测」。
                      </span>
                    )}
                  </div>
                </div>
                {membershipWatchDisabled && !serverWatcherDisabled && (
                  <Link to="/billing" className="btn gold sm">
                    去开通月卡
                  </Link>
                )}
              </div>
            )}

            {requiresSteamBind ? (
              <div
                className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-[#f0b849]/35 bg-[#f0b849]/10 p-4"
                data-testid="watch-steam-bind-required"
              >
                <div className="flex items-start gap-2.5">
                  <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0 text-[#f0b849]" />
                  <div>
                    <div className="text-xs font-bold text-white">
                      请先绑定 Dota 2 好友代码（Steam32 ID）
                    </div>
                    <p className="mt-0.5 mb-0 text-xs text-white/65">
                      赛后高光自动监测需绑定个人 Steam32 ID 后才能开启，绑定后将自动同步你的对局战绩。
                    </p>
                  </div>
                </div>
                <button
                  type="button"
                  className="dm-btn sm"
                  onClick={() => openAuthModal('steam')}
                >
                  立即绑定 Steam32 ID
                </button>
              </div>
            ) : (
              <form
                className="space-y-3 rounded-xl border border-white/8 bg-[#08090e]/85 p-4"
                onSubmit={(e) => void handleSaveWatch(e)}
                data-testid="watch-config-form"
              >
                <div className="flex flex-wrap items-center justify-between gap-4">
                  <div className="flex flex-wrap items-center gap-5">
                    <label className="check text-xs" htmlFor="watch-enabled">
                      <input
                        id="watch-enabled"
                        type="checkbox"
                        checked={watchEnabledDraft}
                        disabled={watchFeatureBlocked || watchSaving || watchLoading}
                        onChange={(e) => setWatchEnabledDraft(e.target.checked)}
                      />
                      <span>开启赛后自动监测</span>
                    </label>

                    {!auth.auth_enabled && (
                      <label className="mb-0 inline-flex items-center gap-2 text-xs text-white/65">
                        <span>监测 Steam32</span>
                        <input
                          type="text"
                          inputMode="numeric"
                          aria-label="监测 Steam32"
                          placeholder="如 172287252"
                          value={localSteamDraft}
                          onChange={(e) => setLocalSteamDraft(e.target.value)}
                          className="mono !w-32 !py-1 !px-2 text-xs"
                        />
                      </label>
                    )}

                    <label className="mb-0 inline-flex items-center gap-2 text-xs text-white/65">
                      <span>最低击杀阈值</span>
                      <input
                        type="number"
                        min={5}
                        max={30}
                        aria-label="最低击杀阈值"
                        value={watchMinKillsDraft}
                        disabled={watchFeatureBlocked || watchSaving || watchLoading}
                        onChange={(e) => setWatchMinKillsDraft(e.target.value)}
                        className="!w-16 !py-1 !px-2 text-xs dm-tnum"
                      />
                      <span className="text-[11px] text-white/45">杀（5–30）</span>
                    </label>
                  </div>

                  <div className="flex flex-wrap items-center gap-2">
                    <button
                      type="submit"
                      className="dm-btn sm"
                      disabled={
                        watchSaving ||
                        watchLoading ||
                        membershipWatchDisabled ||
                        (serverWatcherDisabled && watchEnabledDraft)
                      }
                    >
                      {watchSaving ? '保存中…' : '保存监测设置'}
                    </button>
                    <button
                      type="button"
                      className="dm-btn secondary sm"
                      disabled={watchFeatureBlocked || watchChecking || watchLoading}
                      onClick={() => void handleCheckWatchNow()}
                    >
                      <RefreshCw className={watchChecking ? 'h-3.5 w-3.5 animate-spin' : 'h-3.5 w-3.5'} />
                      {watchChecking ? '检测中…' : '立即检测'}
                    </button>
                  </div>
                </div>

                {/* WS4: 自动入队渲染 & 邮件触达 */}
                <div className="flex flex-wrap items-center gap-5 border-t border-white/[0.06] pt-3">
                  <div className="flex flex-wrap items-center gap-2">
                    <label className="check text-xs" htmlFor="watch-auto-render">
                      <input
                        id="watch-auto-render"
                        type="checkbox"
                        checked={watchAutoRenderDraft}
                        disabled={watchFeatureBlocked || watchSaving || watchLoading}
                        onChange={(e) => setWatchAutoRenderDraft(e.target.checked)}
                      />
                      <span>高光自动入队渲染</span>
                    </label>
                    <span className="pill ok !text-[10px]">
                      仅使用月卡免费额度，绝不扣付费积分
                    </span>
                    {watchAutoRenderedToday > 0 && (
                      <span className="text-[11px] text-white/55 dm-tnum" data-testid="watch-auto-today">
                        今日已自动入队 {watchAutoRenderedToday}/{watchDailyLimitDraft}
                      </span>
                    )}
                  </div>

                  <label className="mb-0 inline-flex items-center gap-2 text-xs text-white/65" htmlFor="watch-daily-limit">
                    <span>每日自动上限</span>
                    <select
                      id="watch-daily-limit"
                      aria-label="每日自动上限"
                      value={watchDailyLimitDraft}
                      disabled={watchFeatureBlocked || watchSaving || watchLoading}
                      onChange={(e) => setWatchDailyLimitDraft(Number(e.target.value))}
                      className="!w-20 !py-1 !px-2 text-xs dm-tnum"
                    >
                      {[1, 2, 3, 4, 5].map((n) => (
                        <option key={n} value={n}>
                          {n} 次/天
                        </option>
                      ))}
                    </select>
                  </label>

                  <label className="check text-xs" htmlFor="watch-email-notify">
                    <input
                      id="watch-email-notify"
                      type="checkbox"
                      checked={watchEmailNotifyDraft}
                      disabled={watchFeatureBlocked || watchSaving || watchLoading}
                      onChange={(e) => setWatchEmailNotifyDraft(e.target.checked)}
                    />
                    <span>高光邮件通知</span>
                  </label>
                </div>
              </form>
            )}

            {unreadAlerts.length > 0 && (
              <div
                className="rounded-xl border border-white/8 bg-[#0b0d14] p-3.5"
                data-testid="settings-watch-alerts"
              >
                <div className="mb-2.5 flex items-center justify-between text-xs">
                  <span className="font-semibold text-white/85">
                    未读高光对局提醒（共 {unreadAlerts.length} 条）
                  </span>
                  <Link
                    to="/studio"
                    className="font-semibold text-[#f0b849] no-underline hover:underline"
                  >
                    前往创作台查看全部 →
                  </Link>
                </div>
                <div className="flex flex-col gap-2">
                  {unreadAlerts.map((a) => (
                    <div
                      key={a.alert_id}
                      data-testid={`settings-watch-alert-${a.alert_id}`}
                      className="flex flex-wrap items-center justify-between gap-2.5 rounded-lg border border-white/10 bg-white/[0.03] px-3 py-2 text-xs text-white/80"
                    >
                      <div className="flex flex-wrap items-center gap-2">
                        <strong className="text-white">{a.hero_cn || `比赛 #${a.match_id}`}</strong>
                        <span className={`pill !px-1.5 !py-0 !text-[10px] ${a.win ? 'win' : 'loss'}`}>
                          {a.win ? '胜' : '负'}
                        </span>
                        <span className="mono font-bold text-[#30d18d]">
                          {a.kills}/{a.deaths}/{a.assists}
                        </span>
                        <span className="text-white/65">{a.reason}</span>
                        <span className="mono text-[11px] text-white/40">#{a.match_id}</span>
                        {a.auto_job_id && (
                          <Link
                            to="/jobs"
                            className="pill ok no-underline"
                            data-testid={`settings-alert-auto-job-${a.alert_id}`}
                          >
                            已自动入队 →
                          </Link>
                        )}
                      </div>
                      <div className="flex shrink-0 items-center gap-1.5">
                        <Link
                          to={`/studio?match_id=${encodeURIComponent(String(a.match_id))}&steam32=${encodeURIComponent(String(a.steam32_id))}`}
                          className="btn sm"
                          data-testid={`watch-alert-studio-${a.alert_id}`}
                        >
                          去创作台制作
                        </Link>
                        <button
                          type="button"
                          className="dm-btn secondary sm"
                          disabled={dismissingAlertId === a.alert_id}
                          data-testid={`watch-alert-dismiss-${a.alert_id}`}
                          onClick={() => void handleDismissAlert(a.alert_id)}
                        >
                          {dismissingAlertId === a.alert_id ? '处理中…' : '忽略'}
                        </button>
                      </div>
                    </div>
                  ))}
                </div>
              </div>
            )}
          </section>
        </div>
      </main>
    </div>
  );
}

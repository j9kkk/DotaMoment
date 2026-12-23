import {
  AlertTriangle,
  Bell,
  KeyRound,
  Laptop,
  Link2,
  RefreshCw,
  Settings as SettingsIcon,
  Shield,
  Sparkles,
} from 'lucide-react';
import { useCallback, useEffect, useState } from 'react';
import { Link } from 'react-router-dom';
import { ApiError } from '../api/client';
import {
  checkWatchNow,
  getWatchStatus,
  listWatchAlerts,
  updateWatchConfig,
} from '../api/creator';
import { useAuth } from '../context/AuthContext';
import type { WatchAlert, WatchConfig } from '../types/api';
import { PLAN_NAME_TEXT } from '../utils/format';

export function Settings() {
  const { auth, openAuthModal } = useAuth();
  const user = auth.user;
  const boundSteam32 = user && user.steam32_id > 0 ? user.steam32_id : 0;
  const canAccessWatchApi = !auth.auth_enabled || auth.authenticated;
  const requiresSteamBind = auth.auth_enabled && boundSteam32 <= 0;

  const [watchConfig, setWatchConfig] = useState<WatchConfig | null>(null);
  const [watchEligible, setWatchEligible] = useState(false);
  const [watcherEnabledOnServer, setWatcherEnabledOnServer] = useState(false);
  const [watchEnabledDraft, setWatchEnabledDraft] = useState(false);
  const [watchMinKillsDraft, setWatchMinKillsDraft] = useState('10');
  const [localSteamDraft, setLocalSteamDraft] = useState('');
  const [watchLoading, setWatchLoading] = useState(false);
  const [watchSaving, setWatchSaving] = useState(false);
  const [watchChecking, setWatchChecking] = useState(false);
  const [unreadAlerts, setUnreadAlerts] = useState<WatchAlert[]>([]);
  const [notice, setNotice] = useState('');
  const [noticeKind, setNoticeKind] = useState<'' | 'ok' | 'error'>('');

  const showNotice = useCallback((msg: string, kind: '' | 'ok' | 'error' = '') => {
    setNotice(msg);
    setNoticeKind(kind);
  }, []);

  const loadWatchState = useCallback(async () => {
    if (!canAccessWatchApi) {
      setWatchConfig(null);
      setWatchEligible(false);
      setUnreadAlerts([]);
      return;
    }
    setWatchLoading(true);
    try {
      const [watchRes, alertsRes] = await Promise.allSettled([
        getWatchStatus(),
        listWatchAlerts('unread', 10),
      ]);
      if (watchRes.status === 'fulfilled' && watchRes.value) {
        const w = watchRes.value.watch || null;
        setWatchConfig(w);
        setWatchEligible(Boolean(watchRes.value.eligible));
        setWatcherEnabledOnServer(Boolean(watchRes.value.watcher_enabled));
        setWatchEnabledDraft(Boolean(w?.enabled));
        if (w?.min_kills) {
          setWatchMinKillsDraft(String(w.min_kills));
        }
        if (w?.steam32_id && !localSteamDraft) {
          setLocalSteamDraft(String(w.steam32_id));
        }
      }
      if (alertsRes.status === 'fulfilled' && alertsRes.value) {
        setUnreadAlerts(Array.isArray(alertsRes.value.items) ? alertsRes.value.items : []);
      }
    } finally {
      setWatchLoading(false);
    }
  }, [canAccessWatchApi, localSteamDraft]);

  useEffect(() => {
    void loadWatchState();
  }, [loadWatchState, boundSteam32, auth.subscription?.status]);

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

  const handleSaveWatch = async (nextEnabled?: boolean) => {
    const enabledVal = typeof nextEnabled === 'boolean' ? nextEnabled : watchEnabledDraft;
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

    setWatchSaving(true);
    try {
      const res = await updateWatchConfig({
        steam32_id: effectiveSteam,
        enabled: enabledVal,
        min_kills: minKills,
        notify_wechat: false,
      });
      setWatchConfig(res.watch);
      setWatchEligible(Boolean(res.eligible));
      setWatchEnabledDraft(Boolean(res.watch.enabled));
      setWatchMinKillsDraft(String(res.watch.min_kills));
      showNotice(
        res.watch.enabled
          ? `已开启赛后自动监测（Steam32 #${res.watch.steam32_id}，阈值 ≥ ${res.watch.min_kills} 杀）`
          : '已关闭赛后自动监测',
        'ok',
      );
    } catch (e) {
      if (e instanceof ApiError) {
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
    if (requiresSteamBind) {
      showNotice('请先绑定 Dota 2 好友代码（Steam32 ID）后再执行检测', 'error');
      return;
    }
    setWatchChecking(true);
    try {
      const res = await checkWatchNow();
      if (Array.isArray(res.new_alerts) && res.new_alerts.length > 0) {
        setUnreadAlerts((prev) => {
          const existing = new Set(prev.map((a) => a.alert_id));
          return [...res.new_alerts.filter((a) => !existing.has(a.alert_id)), ...prev];
        });
        showNotice(
          `扫描完成（共检查 ${res.checked_matches} 场），发现 ${res.new_alerts.length} 条新高光对局提醒！可前往创作台一键出片`,
          'ok',
        );
      } else {
        showNotice(`扫描完成（共检查 ${res.checked_matches} 场），暂无新的高光对局提醒`, '');
      }
    } catch (e) {
      if (e instanceof ApiError) {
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
              <div className="mt-3 space-y-2 text-xs text-white/70">
                <div className="flex items-center justify-between border-b border-white/6 pb-2">
                  <span>主邮箱</span>
                  <span className="mono text-white">{user?.email || '未绑定'}</span>
                </div>
                <div className="flex items-center justify-between border-b border-white/6 pb-2">
                  <span>Dota 2 好友代码 (Steam32)</span>
                  <span className={boundSteam32 > 0 ? 'mono font-bold text-[#30d18d]' : 'pill warn'}>
                    {boundSteam32 > 0 ? `#${boundSteam32}` : '未绑定'}
                  </span>
                </div>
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
              </div>
            </div>
            <button
              type="button"
              className="dm-btn secondary w-full"
              onClick={() => openAuthModal('steam')}
            >
              编辑 Steam32 / 手机 / 微信绑定
            </button>
          </section>

          {/* 2. 资料与安全 */}
          <section className="card !mb-0 flex flex-col justify-between gap-4">
            <div>
              <div className="flex items-center gap-2 text-base font-bold text-white">
                <Shield className="h-4 w-4 text-[#f0b849]" />
                个人资料与账号安全
              </div>
              <div className="mt-3 space-y-2 text-xs text-white/70">
                <div className="flex items-center justify-between border-b border-white/6 pb-2">
                  <span>昵称</span>
                  <span className="font-semibold text-white">{user?.nickname || '未设置'}</span>
                </div>
                <div className="flex items-center justify-between border-b border-white/6 pb-2">
                  <span>登录密码</span>
                  <span className={user?.has_password ? 'pill ok' : 'pill warn'}>
                    {user?.has_password ? '已设置' : '未设置'}
                  </span>
                </div>
                <div className="flex items-center justify-between">
                  <span>会员状态</span>
                  <span className="font-semibold text-[#f0b849]">
                    {auth.subscription?.status === 'active'
                      ? PLAN_NAME_TEXT[auth.subscription.plan_code] || '创作者会员'
                      : '普通用户'}
                  </span>
                </div>
              </div>
            </div>
            <div className="flex gap-2">
              <button
                type="button"
                className="dm-btn secondary flex-1"
                onClick={() => openAuthModal('security')}
              >
                <KeyRound className="h-3.5 w-3.5" />
                资料与密码安全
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
          </section>

          {/* 3. 赛后高光自动监测（由创作台迁移至此，强制依赖已绑定的 Steam32 ID） */}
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
                    {boundSteam32 > 0 ? (
                      <span className="pill neutral mono">绑定 Steam32 #{boundSteam32}</span>
                    ) : auth.auth_enabled ? (
                      <span className="pill warn">未绑定 Steam32</span>
                    ) : null}
                  </div>
                  <p className="mt-1 mb-0 text-xs text-white/60">
                    {watcherEnabledOnServer
                      ? '后台自动巡检你绑定账号的近期对局，发现高杀或高 KDA 胜局后在创作台顶部推送提醒。'
                      : '基于你绑定的 Steam32 账号扫描近期高杀/高 KDA 胜局，并可在创作台一键预览剪辑。'}
                  </p>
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
              <div className="flex flex-wrap items-center justify-between gap-4 rounded-xl border border-white/8 bg-[#08090e]/85 p-4">
                <div className="flex flex-wrap items-center gap-5">
                  <label className="check text-xs" htmlFor="watch-enabled">
                    <input
                      id="watch-enabled"
                      type="checkbox"
                      checked={watchEnabledDraft}
                      disabled={watchSaving || watchLoading}
                      onChange={(e) => {
                        const next = e.target.checked;
                        setWatchEnabledDraft(next);
                        void handleSaveWatch(next);
                      }}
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
                      onChange={(e) => setWatchMinKillsDraft(e.target.value)}
                      className="!w-16 !py-1 !px-2 text-xs dm-tnum"
                    />
                    <span className="text-[11px] text-white/45">杀（5–30）</span>
                  </label>
                </div>

                <div className="flex flex-wrap items-center gap-2">
                  <button
                    type="button"
                    className="dm-btn secondary sm"
                    disabled={watchSaving || watchLoading}
                    onClick={() => void handleSaveWatch()}
                  >
                    {watchSaving ? '保存中…' : '保存监测设置'}
                  </button>
                  <button
                    type="button"
                    className="dm-btn secondary sm"
                    disabled={watchChecking || watchLoading}
                    onClick={() => void handleCheckWatchNow()}
                  >
                    <RefreshCw className={watchChecking ? 'h-3.5 w-3.5 animate-spin' : 'h-3.5 w-3.5'} />
                    {watchChecking ? '检测中…' : '立即检测'}
                  </button>
                </div>
              </div>
            )}

            {unreadAlerts.length > 0 && (
              <div className="rounded-xl border border-white/8 bg-[#0b0d14] p-3">
                <div className="mb-2 flex items-center justify-between text-xs">
                  <span className="font-semibold text-white/80">
                    最近发现的未读高光对局（{unreadAlerts.length}）
                  </span>
                  <Link
                    to="/studio"
                    className="font-semibold text-[#f0b849] no-underline hover:underline"
                  >
                    前往创作台处理 →
                  </Link>
                </div>
                <div className="flex flex-wrap gap-2">
                  {unreadAlerts.slice(0, 4).map((a) => (
                    <span
                      key={a.alert_id}
                      className="inline-flex items-center gap-1.5 rounded-lg border border-white/10 bg-white/[0.03] px-2.5 py-1 text-[11px] text-white/80"
                    >
                      <strong>{a.hero_cn || `比赛 #${a.match_id}`}</strong>
                      <span className="mono text-[#30d18d]">
                        {a.kills}/{a.deaths}/{a.assists}
                      </span>
                      <span className="text-white/50">{a.reason}</span>
                    </span>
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

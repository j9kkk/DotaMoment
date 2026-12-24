import { Compass, Crown, Film, LogOut, Settings, ShieldCheck, Sparkles } from 'lucide-react';
import { Link, NavLink, useLocation } from 'react-router-dom';
import { useAuth } from '../context/AuthContext';
import { cn } from '../utils/cn';
import { PLAN_NAME_TEXT } from '../utils/format';
import { BrandMark } from './BrandMark';

export function Navbar() {
  const { auth, authStatus, openAuthModal, logout, refreshAuth } = useAuth();
  const location = useLocation();
  const isReady = authStatus === 'ready';
  const isAdmin = isReady && auth.authenticated && auth.user?.role === 'admin';
  const showAdminNav =
    isReady && (isAdmin || (!auth.auth_enabled && Boolean(auth.features?.admin_dev_open)));
  const showSettingsNav = isReady && (auth.authenticated || !auth.auth_enabled);
  const isHome = location.pathname === '/';

  const navLinkClass = ({ isActive }: { isActive: boolean }) =>
    cn(
      'inline-flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-[13px] font-medium transition-colors whitespace-nowrap',
      isActive
        ? 'bg-white/10 text-white font-semibold'
        : 'text-white/65 hover:text-white hover:bg-white/[0.05]',
    );

  const displayName = auth.user?.nickname || auth.user?.email || auth.user?.user_id || '玩家';
  const avatarInitial = Array.from(displayName)[0]?.toUpperCase() || 'D';

  return (
    <header
      className={cn(
        'sticky top-0 z-40 transition-colors',
        isHome
          ? 'border-b border-white/[0.06] bg-[#050608]/75 backdrop-blur-xl'
          : 'border-b border-white/[0.08] bg-[#07080d]/90 backdrop-blur-xl',
      )}
    >
      <div className="mx-auto flex max-w-[1220px] items-center justify-between gap-2 sm:gap-3 px-3 sm:px-6 py-2.5">
        <div className="flex items-center gap-5 min-w-0 shrink-0">
          <Link to="/" className="shrink-0 no-underline">
            <BrandMark size={24} />
          </Link>

          <nav className="hidden md:flex items-center gap-1" aria-label="主导航">
            <NavLink to="/" end className={navLinkClass}>
              首页
            </NavLink>
            <NavLink to="/studio" className={navLinkClass}>
              <Sparkles className="w-3.5 h-3.5 text-[#f0b849]" />
              创作台
            </NavLink>
            <NavLink to="/showcase" className={navLinkClass}>
              <Compass className="w-3.5 h-3.5 text-[#f0b849]" />
              广场
            </NavLink>
            <NavLink to="/jobs" className={navLinkClass}>
              <Film className="w-3.5 h-3.5 text-white/60" />
              成片库
            </NavLink>
            <NavLink to="/billing" className={navLinkClass}>
              <Crown className="w-3.5 h-3.5 text-[#f0b849]" />
              会员与积分
            </NavLink>
            {showSettingsNav && (
              <NavLink to="/settings" className={navLinkClass}>
                <Settings className="w-3.5 h-3.5 text-white/60" />
                设置
              </NavLink>
            )}
            {showAdminNav && (
              <NavLink to="/admin" className={navLinkClass}>
                <ShieldCheck className="w-3.5 h-3.5 text-[#38bdf8]" />
                管理后台
              </NavLink>
            )}
          </nav>
        </div>

        <div className="flex min-w-0 items-center gap-1.5 sm:gap-2">
          {authStatus === 'loading' ? (
            <span
              className="inline-flex items-center rounded-full border border-white/10 bg-white/[0.04] px-3 py-1 text-xs text-white/50"
              data-testid="navbar-auth-loading"
            >
              会话同步中…
            </span>
          ) : authStatus === 'error' ? (
            <button
              type="button"
              onClick={() => void refreshAuth()}
              data-testid="navbar-auth-retry"
              className="rounded-lg border border-[#ef5350]/40 bg-[#ef5350]/12 px-3 py-1.5 text-xs font-medium text-[#ffb3b1] transition hover:bg-[#ef5350]/20 cursor-pointer"
            >
              重连账号服务
            </button>
          ) : !auth.auth_enabled ? (
            <span className="pill ok" title="当前后端处于开源无鉴权模式">
              本地开放模式
            </span>
          ) : auth.authenticated && auth.user ? (
            <>
              <Link
                to="/billing"
                className="inline-flex min-w-0 max-w-full items-center gap-1.5 sm:gap-2 overflow-hidden rounded-full border border-white/10 bg-[#131620] px-2.5 sm:px-3 py-1.5 text-[11px] sm:text-xs text-white/90 no-underline transition hover:border-[#f0b849]/50 dm-tnum whitespace-nowrap"
                title="前往会员与积分中心"
              >
                {isAdmin || auth.unlimited_credits ? (
                  <>
                    <span className="truncate font-bold text-[#f0b849]">★ 管理员最高权限</span>
                    <span className="shrink-0 text-white/70">
                      积分 <strong className="text-white">∞ 无限</strong>
                    </span>
                  </>
                ) : (
                  <>
                    {auth.subscription && auth.subscription.status === 'active' ? (
                      <span className="truncate font-bold text-[#f0b849]">
                        ★ {PLAN_NAME_TEXT[auth.subscription.plan_code] || '会员'} 剩{' '}
                        {auth.subscription.quota_remaining} 次
                      </span>
                    ) : null}
                    <span className="shrink-0 text-white/75">
                      积分 <strong className="text-white">{auth.balance}</strong>
                      {auth.frozen > 0 ? ` (冻结 ${auth.frozen})` : ''}
                    </span>
                  </>
                )}
              </Link>

              <button
                type="button"
                onClick={() => openAuthModal('steam')}
                className="inline-flex shrink-0 items-center gap-2 rounded-full border border-white/10 bg-[#161924] p-1 sm:py-1 sm:pl-1.5 sm:pr-3 text-xs font-medium text-white/90 transition hover:border-white/25 cursor-pointer"
                title="管理主邮箱与绑定微信 / 手机 / Steam32"
              >
                <span className="inline-flex h-6 w-6 items-center justify-center rounded-full bg-gradient-to-br from-[#e5484d] to-[#f0b849] text-[11px] font-extrabold text-[#07080c]">
                  {avatarInitial}
                </span>
                <span className="hidden sm:inline max-w-[140px] truncate">
                  {displayName}
                  {auth.user.steam32_id > 0 ? ` · #${auth.user.steam32_id}` : ''}
                </span>
              </button>

              <button
                type="button"
                onClick={() => void logout()}
                className="inline-flex shrink-0 items-center gap-1 rounded-lg border border-white/10 bg-transparent px-2 sm:px-2.5 py-1.5 text-xs text-white/65 transition hover:border-white/20 hover:text-white cursor-pointer"
                title="退出登录"
              >
                <LogOut className="w-3.5 h-3.5" />
                <span className="hidden sm:inline">退出</span>
              </button>
            </>
          ) : (
            <>
              <span
                className="hidden sm:inline-flex items-center gap-1.5 rounded-full border border-white/10 bg-white/[0.04] px-3 py-1 text-xs text-white/75 dm-tnum"
                title="未登录访客每日免费体验额度"
              >
                访客免费体验 <strong className="text-white">{auth.guest_quota.remaining}</strong>/
                {auth.guest_quota.limit}
              </span>
              <button
                type="button"
                onClick={() => openAuthModal('login')}
                className="rounded-lg border border-white/12 bg-white/[0.05] px-3 py-1.5 text-xs font-medium text-white/90 transition hover:bg-white/10 cursor-pointer"
              >
                登录 / 注册
              </button>
              {isHome && (
                <Link
                  to="/studio"
                  className="inline-flex items-center gap-1 rounded-full bg-gradient-to-r from-[#e5484d] to-[#ff5b37] px-4 py-1.5 text-xs font-bold text-white no-underline shadow-[0_0_20px_rgba(229,72,77,0.4)] transition hover:brightness-110"
                >
                  进入创作台 →
                </Link>
              )}
            </>
          )}
        </div>
      </div>

      {/* 移动端底部紧凑二级导航条 */}
      <nav
        className="flex md:hidden items-center gap-1 overflow-x-auto border-t border-white/[0.06] px-4 py-1.5"
        aria-label="移动端主导航"
      >
        <NavLink to="/" end className={navLinkClass}>
          首页
        </NavLink>
        <NavLink to="/studio" className={navLinkClass}>
          创作台
        </NavLink>
        <NavLink to="/showcase" className={navLinkClass}>
          广场
        </NavLink>
        <NavLink to="/jobs" className={navLinkClass}>
          成片库
        </NavLink>
        <NavLink to="/billing" className={navLinkClass}>
          会员与积分
        </NavLink>
        {showSettingsNav && (
          <NavLink to="/settings" className={navLinkClass}>
            设置
          </NavLink>
        )}
        {showAdminNav && (
          <NavLink to="/admin" className={navLinkClass}>
            管理后台
          </NavLink>
        )}
      </nav>
    </header>
  );
}

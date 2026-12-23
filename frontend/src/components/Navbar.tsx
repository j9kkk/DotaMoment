import { Link, NavLink } from 'react-router-dom';
import { useAuth } from '../context/AuthContext';
import { PLAN_NAME_TEXT } from '../utils/format';

export function Navbar() {
  const { auth, openAuthModal, logout } = useAuth();
  const isAdmin = auth.authenticated && auth.user?.role === 'admin';
  const showAdminNav = isAdmin || !auth.auth_enabled;

  return (
    <header className="navbar">
      <div className="navbar-inner">
        <div className="nav-left">
          <Link to="/" className="brand-link">
            <span className="brand-name">DotaMoment</span>
            <span className="ver-badge">v0.3</span>
          </Link>
          <nav className="nav-links" aria-label="主导航">
            <NavLink
              to="/studio"
              className={({ isActive }) => `nav-link${isActive ? ' active' : ''}`}
            >
              工作台
            </NavLink>
            <NavLink
              to="/jobs"
              className={({ isActive }) => `nav-link${isActive ? ' active' : ''}`}
            >
              我的成片
            </NavLink>
            <NavLink
              to="/billing"
              className={({ isActive }) => `nav-link${isActive ? ' active' : ''}`}
            >
              会员与积分
            </NavLink>
            {showAdminNav && (
              <NavLink
                to="/admin"
                className={({ isActive }) => `nav-link${isActive ? ' active' : ''}`}
              >
                管理后台
              </NavLink>
            )}
          </nav>
        </div>

        <div className="nav-right">
          {!auth.auth_enabled ? (
            <span className="pill ok" title="当前后端处于开源无鉴权模式">
              本地开放模式
            </span>
          ) : auth.authenticated && auth.user ? (
            <>
              <Link to="/billing" className="balance-chip" title="前往会员与积分中心">
                {isAdmin || auth.unlimited_credits ? (
                  <>
                    <span className="vip-dot">★ 管理员最高权限</span>
                    <span>
                      积分 <strong>∞ 无限</strong>
                    </span>
                  </>
                ) : (
                  <>
                    {auth.subscription && auth.subscription.status === 'active' ? (
                      <span className="vip-dot">
                        ★ {PLAN_NAME_TEXT[auth.subscription.plan_code] || '会员'} 剩{' '}
                        {auth.subscription.quota_remaining} 次
                      </span>
                    ) : null}
                    <span>
                      积分 <strong>{auth.balance}</strong>
                      {auth.frozen > 0 ? ` (冻结 ${auth.frozen})` : ''}
                    </span>
                  </>
                )}
              </Link>
              <button
                type="button"
                className="secondary sm"
                onClick={() => openAuthModal('steam')}
                title="管理主邮箱与绑定微信 / 手机 / Steam32"
              >
                {auth.user.nickname || auth.user.email || auth.user.user_id}
                {auth.user.steam32_id > 0 ? ` · #${auth.user.steam32_id}` : ' · 账号绑定'}
              </button>
              <button type="button" className="secondary sm" onClick={() => void logout()}>
                退出
              </button>
            </>
          ) : (
            <>
              <span className="balance-chip" title="未登录访客每日免费体验额度">
                访客体验 <strong>{auth.guest_quota.remaining}</strong>/{auth.guest_quota.limit}
              </span>
              <button type="button" className="sm" onClick={() => openAuthModal('login')}>
                登录 / 注册
              </button>
            </>
          )}
        </div>
      </div>
    </header>
  );
}

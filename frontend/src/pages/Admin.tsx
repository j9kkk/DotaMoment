import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  adjustAdminUserCredits,
  getAdminAuditLogs,
  getAdminFunnel,
  getAdminJobs,
  getAdminOrders,
  getAdminOverview,
  getAdminUsers,
  updateAdminUserRole,
  updateAdminUserStatus,
} from '../api/admin';
import { ApiError } from '../api/client';
import { useAuth } from '../context/AuthContext';
import type {
  AdminJobItem,
  AdminOverview,
  AdminUserItem,
  AuditLogEntry,
  FunnelReport,
  Order,
} from '../types/api';
import {
  BILLING_STATE_TEXT,
  ORDER_STATUS_TEXT,
  fmtISOTime,
  fmtYuan,
  statusText,
} from '../utils/format';

type AdminTab = 'jobs' | 'orders' | 'users' | 'funnel' | 'audit';

const AUDIT_ACTION_LABELS: Record<string, string> = {
  register: '邮箱注册',
  login: '邮箱登录',
  reset_password: '密码重置',
  update_email: '修改主邮箱',
  update_password: '修改密码',
  update_phone: '修改手机号',
  update_profile: '修改资料',
  bind_wechat: '绑定微信',
  unbind_wechat: '解绑微信',
  revoke_session: '下线单设备',
  revoke_other_sessions: '下线其他设备',
  delete_account: '自助注销',
  admin_adjust_credits: '人工调账',
  admin_update_status: '封禁/解封',
  admin_update_role: '角色变更',
};

function auditResultPillClass(result: string): string {
  const norm = String(result || '').toLowerCase();
  if (norm === 'ok' || norm === 'success') return 'ok';
  if (norm === 'locked' || norm === 'blocked' || norm === 'denied') return 'warn';
  if (norm === 'fail' || norm === 'failed' || norm === 'error') return 'bad';
  return 'neutral';
}

const SOURCE_LABELS: Record<string, string> = {
  web: 'Web 网页端',
  miniprogram: '微信小程序',
  share: '分享页裂变',
};

function fmtRate(rate: number): string {
  const n = Number(rate);
  if (!Number.isFinite(n) || n <= 0) return '0.0%';
  return `${(n * 100).toFixed(1)}%`;
}

export function Admin() {
  const { auth, openAuthModal } = useAuth();
  const [tab, setTab] = useState<AdminTab>('jobs');

  const [overview, setOverview] = useState<AdminOverview | null>(null);
  const [jobs, setJobs] = useState<AdminJobItem[]>([]);
  const [orders, setOrders] = useState<Order[]>([]);
  const [users, setUsers] = useState<AdminUserItem[]>([]);

  const [jobStatusFilter, setJobStatusFilter] = useState('');
  const [orderStatusFilter, setOrderStatusFilter] = useState('');
  const [userQuery, setUserQuery] = useState('');

  const [loading, setLoading] = useState(true);
  const [authError, setAuthError] = useState<{ status: number; message: string } | null>(null);
  const [notice, setNotice] = useState('');
  const [noticeKind, setNoticeKind] = useState<'' | 'ok' | 'error'>('');

  // 转化漏斗
  const [funnelDays, setFunnelDays] = useState<7 | 30>(7);
  const [funnel, setFunnel] = useState<FunnelReport | null>(null);
  const [funnelLoading, setFunnelLoading] = useState(false);
  const [funnelError, setFunnelError] = useState('');
  const funnelReqIdRef = useRef(0);

  // 安全审计日志
  const [auditLogs, setAuditLogs] = useState<AuditLogEntry[]>([]);
  const [auditTotal, setAuditTotal] = useState(0);
  const [auditActionFilter, setAuditActionFilter] = useState('');
  const [auditUserFilter, setAuditUserFilter] = useState('');
  const [auditLoading, setAuditLoading] = useState(false);
  const [auditError, setAuditError] = useState('');
  const auditReqIdRef = useRef(0);

  // 人工调账弹窗
  const [adjustUser, setAdjustUser] = useState<AdminUserItem | null>(null);
  const [adjustDelta, setAdjustDelta] = useState('50');
  const [adjustReason, setAdjustReason] = useState('');
  const [adjustIdemKey, setAdjustIdemKey] = useState('');
  const [adjusting, setAdjusting] = useState(false);

  const loadAll = useCallback(async () => {
    setLoading(true);
    setAuthError(null);
    try {
      const ov = await getAdminOverview();
      setOverview(ov);

      const [jobsRes, ordersRes, usersRes] = await Promise.all([
        getAdminJobs({ status: jobStatusFilter || undefined, limit: 50 }),
        getAdminOrders({ status: orderStatusFilter || undefined, limit: 50 }),
        getAdminUsers({ q: userQuery.trim() || undefined, limit: 50 }),
      ]);
      setJobs(jobsRes.items || []);
      setOrders(ordersRes.items || []);
      setUsers(usersRes.items || []);
    } catch (e) {
      if (e instanceof ApiError && (e.status === 401 || e.status === 403)) {
        setAuthError({ status: e.status, message: e.message });
      } else {
        setNotice(`加载管理数据失败：${e instanceof Error ? e.message : '未知错误'}`);
        setNoticeKind('error');
      }
    } finally {
      setLoading(false);
    }
  }, [jobStatusFilter, orderStatusFilter, userQuery]);

  useEffect(() => {
    void loadAll();
  }, [loadAll, auth.authenticated, auth.user?.role]);

  const loadFunnel = useCallback(async (days: 7 | 30) => {
    const reqId = ++funnelReqIdRef.current;
    setFunnelLoading(true);
    setFunnelError('');
    try {
      const report = await getAdminFunnel(days);
      if (reqId !== funnelReqIdRef.current) return;
      setFunnel(report);
    } catch (e) {
      if (reqId !== funnelReqIdRef.current) return;
      if (e instanceof ApiError && (e.status === 401 || e.status === 403)) {
        setAuthError({ status: e.status, message: e.message });
      } else {
        setFunnelError(`加载转化漏斗失败：${e instanceof Error ? e.message : '未知错误'}`);
      }
    } finally {
      if (reqId === funnelReqIdRef.current) {
        setFunnelLoading(false);
      }
    }
  }, []);

  useEffect(() => {
    if (tab !== 'funnel') return;
    void loadFunnel(funnelDays);
  }, [tab, funnelDays, loadFunnel, auth.authenticated, auth.user?.role]);

  const loadAuditLogs = useCallback(async (action: string, userId: string) => {
    const reqId = ++auditReqIdRef.current;
    setAuditLoading(true);
    setAuditError('');
    try {
      const res = await getAdminAuditLogs({
        action: action || undefined,
        user_id: userId.trim() || undefined,
        limit: 100,
        offset: 0,
      });
      if (reqId !== auditReqIdRef.current) return;
      setAuditLogs(res.items || []);
      setAuditTotal(res.total ?? (res.items || []).length);
    } catch (e) {
      if (reqId !== auditReqIdRef.current) return;
      if (e instanceof ApiError && (e.status === 401 || e.status === 403)) {
        setAuthError({ status: e.status, message: e.message });
      } else {
        setAuditError(`加载安全审计日志失败：${e instanceof Error ? e.message : '未知错误'}`);
      }
    } finally {
      if (reqId === auditReqIdRef.current) {
        setAuditLoading(false);
      }
    }
  }, []);

  useEffect(() => {
    if (tab !== 'audit') return;
    void loadAuditLogs(auditActionFilter, auditUserFilter);
  }, [tab, auditActionFilter, auditUserFilter, loadAuditLogs, auth.authenticated, auth.user?.role]);

  const sortedTemplates = useMemo(() => {
    const list = funnel?.templates ?? [];
    return [...list].sort((a, b) => b.submits - a.submits || b.paid_orders - a.paid_orders);
  }, [funnel?.templates]);

  const maxFunnelActors = useMemo(() => {
    const steps = funnel?.steps ?? [];
    return Math.max(1, ...steps.map((s) => Number(s.distinct_actors) || 0));
  }, [funnel?.steps]);

  const handleAdjustSubmit = async (ev: React.FormEvent) => {
    ev.preventDefault();
    if (!adjustUser) return;
    const deltaNum = Number(adjustDelta.trim());
    if (!Number.isInteger(deltaNum) || deltaNum === 0) {
      setNotice('调账积分必须为非零整数');
      setNoticeKind('error');
      return;
    }
    const reason = adjustReason.trim();
    if (!reason) {
      setNotice('请填写人工调账原因');
      setNoticeKind('error');
      return;
    }

    setAdjusting(true);
    try {
      const res = await adjustAdminUserCredits(adjustUser.user_id, {
        delta: deltaNum,
        reason,
        idempotency_key: adjustIdemKey.trim() || undefined,
      });
      setNotice(
        `调账成功：用户 ${res.user_id} 最新余额 ${res.balance} 积分（流水 #${res.ledger_id}）`,
      );
      setNoticeKind('ok');
      setAdjustUser(null);
      setAdjustReason('');
      setAdjustIdemKey('');
      await loadAll();
    } catch (e) {
      setNotice(`调账失败：${e instanceof Error ? e.message : '未知错误'}`);
      setNoticeKind('error');
    } finally {
      setAdjusting(false);
    }
  };

  const handleToggleUserStatus = async (u: AdminUserItem) => {
    const nextStatus = u.status === 'banned' ? 'active' : 'banned';
    try {
      const res = await updateAdminUserStatus(u.user_id, nextStatus);
      setNotice(
        nextStatus === 'banned'
          ? `已封禁用户 ${u.email || u.user_id}（已踢出 ${res.revoked_sessions} 个在线会话）`
          : `已解封用户 ${u.email || u.user_id}`,
      );
      setNoticeKind('ok');
      await loadAll();
    } catch (e) {
      setNotice(`操作失败：${e instanceof Error ? e.message : '未知错误'}`);
      setNoticeKind('error');
    }
  };

  const handleToggleUserRole = async (u: AdminUserItem) => {
    const nextRole = u.role === 'admin' ? 'user' : 'admin';
    try {
      await updateAdminUserRole(u.user_id, nextRole);
      setNotice(
        nextRole === 'admin'
          ? `已将 ${u.email || u.user_id} 设为管理员（无限积分 + 最高权限）`
          : `已将 ${u.email || u.user_id} 调整为普通用户`,
      );
      setNoticeKind('ok');
      await loadAll();
    } catch (e) {
      setNotice(`调整角色失败：${e instanceof Error ? e.message : '未知错误'}`);
      setNoticeKind('error');
    }
  };

  if (authError) {
    return (
      <main className="page-main">
        <div className="page-header">
          <h1>运营管理后台</h1>
        </div>
        <div className="card">
          <div className="notice error" style={{ marginBottom: 12 }}>
            {authError.status === 401
              ? '请先使用管理员账号登录后访问管理后台。'
              : `无权访问管理后台（${authError.message || '仅管理员可操作'}）`}
          </div>
          {authError.status === 401 && (
            <button type="button" onClick={() => openAuthModal('login')}>
              管理员登录
            </button>
          )}
        </div>
      </main>
    );
  }

  return (
    <main className="page-main">
      <div className="page-header">
        <div>
          <h1>运营管理后台</h1>
          <p className="page-sub">监控全站渲染队列、付费订单收入、用户资产与人工积分调账。</p>
        </div>
        <button
          type="button"
          className="secondary sm"
          onClick={() => {
            void loadAll();
            if (tab === 'funnel') {
              void loadFunnel(funnelDays);
            }
            if (tab === 'audit') {
              void loadAuditLogs(auditActionFilter, auditUserFilter);
            }
          }}
        >
          刷新数据
        </button>
      </div>

      {notice && (
        <div className={`notice${noticeKind ? ` ${noticeKind}` : ''}`} role="status">
          <span>{notice}</span>
          <button type="button" className="secondary sm" onClick={() => setNotice('')}>
            关闭
          </button>
        </div>
      )}

      {/* KPI 卡片 */}
      {overview && (
        <section className="kpi-grid" aria-label="运营指标概览">
          <div className="kpi-card">
            <div className="kpi-label">注册用户 / 有效订阅</div>
            <div className="kpi-value">
              {overview.users_total} / {overview.active_subs}
            </div>
            <div className="kpi-sub">活跃付费创作者：{overview.active_subs}</div>
          </div>

          <div className="kpi-card">
            <div className="kpi-label">总任务 / 今日任务</div>
            <div className="kpi-value">
              {overview.jobs_total} / {overview.jobs_today}
            </div>
            <div className="kpi-sub">
              排队 {overview.queue_depth} · 进行中 {overview.inflight_jobs}
            </div>
          </div>

          <div className="kpi-card">
            <div className="kpi-label">累计收入 / 今日收入</div>
            <div className="kpi-value">{fmtYuan(overview.revenue_fen_total)}</div>
            <div className="kpi-sub">
              今日 {fmtYuan(overview.revenue_fen_today)} · 成交 {overview.paid_orders_total} 笔
            </div>
          </div>

          <div className="kpi-card">
            <div className="kpi-label">渲染节点状态</div>
            <div
              className="kpi-value"
              style={{ color: overview.worker_online ? 'var(--ok)' : 'var(--bad)' }}
            >
              {overview.worker_online ? '在线' : '离线'}
            </div>
            <div className="kpi-sub">活跃 Worker 数：{overview.active_workers}</div>
          </div>
        </section>
      )}

      {/* Tab 切换 */}
      <div className="filter-tabs" role="tablist">
        <button
          type="button"
          className={`filter-tab${tab === 'jobs' ? ' active' : ''}`}
          onClick={() => setTab('jobs')}
        >
          全站任务 ({jobs.length})
        </button>
        <button
          type="button"
          className={`filter-tab${tab === 'orders' ? ' active' : ''}`}
          onClick={() => setTab('orders')}
        >
          订单流水 ({orders.length})
        </button>
        <button
          type="button"
          className={`filter-tab${tab === 'users' ? ' active' : ''}`}
          onClick={() => setTab('users')}
        >
          用户与调账 ({users.length})
        </button>
        <button
          type="button"
          className={`filter-tab${tab === 'funnel' ? ' active' : ''}`}
          onClick={() => setTab('funnel')}
        >
          转化漏斗
        </button>
        <button
          type="button"
          className={`filter-tab${tab === 'audit' ? ' active' : ''}`}
          onClick={() => setTab('audit')}
        >
          安全审计日志
        </button>
      </div>

      {loading && !overview ? (
        <div className="empty">正在加载管理后台数据…</div>
      ) : tab === 'jobs' ? (
        <section className="card">
          <div className="card-title">
            <span>全站渲染任务</span>
            <select
              aria-label="按任务状态筛选"
              style={{ width: 160 }}
              value={jobStatusFilter}
              onChange={(e) => setJobStatusFilter(e.target.value)}
            >
              <option value="">全部状态</option>
              <option value="analyzing">分析中</option>
              <option value="ready_to_render">等待渲染</option>
              <option value="rendering">渲染中</option>
              <option value="done">已完成</option>
              <option value="failed">失败</option>
            </select>
          </div>
          <div className="table-wrap">
            <table>
              <thead>
                <tr>
                  <th>Job ID</th>
                  <th>归属用户</th>
                  <th>Match / Steam32</th>
                  <th>模板</th>
                  <th>优先级</th>
                  <th>计费</th>
                  <th>状态</th>
                  <th>更新时间</th>
                </tr>
              </thead>
              <tbody>
                {jobs.map((j) => (
                  <tr key={j.job_id}>
                    <td className="mono">{j.job_id}</td>
                    <td className="mono">{j.user_id || '—'}</td>
                    <td className="num">
                      #{j.match_id} / {j.steam32_id}
                    </td>
                    <td>{j.template_id}</td>
                    <td className="num">{j.priority}</td>
                    <td>
                      {BILLING_STATE_TEXT[j.billing_state] || j.billing_state}
                      {j.cost_credits > 0 ? ` (${j.cost_credits})` : ''}
                    </td>
                    <td>
                      <span className={`status ${j.status}`}>{statusText(j.status)}</span>
                    </td>
                    <td className="num">{fmtISOTime(j.updated_at)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </section>
      ) : tab === 'orders' ? (
        <section className="card">
          <div className="card-title">
            <span>全站支付订单</span>
            <select
              aria-label="按订单状态筛选"
              style={{ width: 160 }}
              value={orderStatusFilter}
              onChange={(e) => setOrderStatusFilter(e.target.value)}
            >
              <option value="">全部状态</option>
              <option value="pending">待支付</option>
              <option value="paid">已支付</option>
              <option value="closed">已关闭</option>
              <option value="refunded">已退款</option>
            </select>
          </div>
          <div className="table-wrap">
            <table>
              <thead>
                <tr>
                  <th>订单号</th>
                  <th>用户 ID</th>
                  <th>商品</th>
                  <th>金额</th>
                  <th>通道</th>
                  <th>状态</th>
                  <th>创建时间</th>
                </tr>
              </thead>
              <tbody>
                {orders.map((o) => (
                  <tr key={o.order_no}>
                    <td className="mono">{o.order_no}</td>
                    <td className="mono">{o.user_id}</td>
                    <td>{o.title}</td>
                    <td className="num">{fmtYuan(o.amount_fen)}</td>
                    <td>{o.provider}/{o.channel}</td>
                    <td>
                      <span className={`status ${o.status}`}>
                        {ORDER_STATUS_TEXT[o.status] || o.status}
                      </span>
                    </td>
                    <td className="num">{fmtISOTime(o.created_at)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </section>
      ) : tab === 'users' ? (
        <section className="card">
          <div className="card-title">
            <span>用户列表与积分调账</span>
            <input
              style={{ width: 260 }}
              value={userQuery}
              onChange={(e) => setUserQuery(e.target.value)}
              placeholder="搜索邮箱 / 手机 / user_id / 昵称 / Steam32"
            />
          </div>
          <div className="table-wrap">
            <table>
              <thead>
                <tr>
                  <th>主邮箱 / ID</th>
                  <th>昵称</th>
                  <th>绑定信息</th>
                  <th>角色</th>
                  <th>Steam32</th>
                  <th>可用 / 冻结</th>
                  <th>当前会员</th>
                  <th>操作</th>
                </tr>
              </thead>
              <tbody>
                {users.map((u) => (
                  <tr key={u.user_id}>
                    <td>
                      {u.email ? (
                        <>
                          <div className="mono">{u.email}</div>
                          <div className="field-help mono">{u.user_id}</div>
                        </>
                      ) : (
                        <span className="mono">{u.user_id}</span>
                      )}
                    </td>
                    <td>{u.nickname || '—'}</td>
                    <td>
                      <div style={{ display: 'flex', gap: 4, flexWrap: 'wrap' }}>
                        {u.wechat_bound && <span className="pill ok">微信</span>}
                        {u.phone && <span className="pill info mono">{u.phone}</span>}
                        {!u.wechat_bound && !u.phone && <span>—</span>}
                      </div>
                    </td>
                    <td>
                      <span className={`pill ${u.role === 'admin' ? 'gold' : 'neutral'}`}>
                        {u.role}
                      </span>{' '}
                      {u.status === 'banned' && <span className="pill danger">已封禁</span>}
                    </td>
                    <td className="num">{u.steam32_id || '—'}</td>
                    <td className="num">
                      {u.role === 'admin' ? (
                        <strong>∞ 无限</strong>
                      ) : (
                        <>
                          <strong>{u.balance}</strong> / {u.frozen}
                        </>
                      )}
                    </td>
                    <td>{u.role === 'admin' ? '管理员全特权' : u.active_plan || '—'}</td>
                    <td>
                      <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap' }}>
                        <button
                          type="button"
                          className="secondary sm"
                          onClick={() => {
                            setAdjustUser(u);
                            setAdjustDelta('50');
                            setAdjustReason('');
                            setAdjustIdemKey('');
                          }}
                        >
                          积分调账
                        </button>
                        {u.user_id !== auth.user?.user_id && (
                          <>
                            <button
                              type="button"
                              className="secondary sm"
                              onClick={() => void handleToggleUserRole(u)}
                            >
                              {u.role === 'admin' ? '降为普通用户' : '设为管理员'}
                            </button>
                            <button
                              type="button"
                              className="secondary sm"
                              onClick={() => void handleToggleUserStatus(u)}
                            >
                              {u.status === 'banned' ? '解封' : '封禁'}
                            </button>
                          </>
                        )}
                      </div>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </section>
      ) : tab === 'funnel' ? (
        <div className="funnel-panel" data-testid="admin-funnel-panel">
          <section className="card">
            <div className="funnel-toolbar">
              <div>
                <div className="card-title" style={{ marginBottom: 4 }}>
                  <span>核心 7 步转化漏斗</span>
                  {funnel && (
                    <span className="pill info">
                      {funnel.from_day} 至 {funnel.to_day}
                    </span>
                  )}
                </div>
                <div className="funnel-meta">
                  按独立用户 / 匿名会话去重统计，追踪从访问曝光到订单成交的全链路转化率。
                  {funnel?.generated_at ? ` · 生成于 ${fmtISOTime(funnel.generated_at)}` : ''}
                </div>
              </div>
              <div className="funnel-range-group" role="group" aria-label="转化漏斗时间窗口">
                <button
                  type="button"
                  className={`filter-tab${funnelDays === 7 ? ' active' : ''}`}
                  aria-pressed={funnelDays === 7}
                  onClick={() => setFunnelDays(7)}
                >
                  近 7 天
                </button>
                <button
                  type="button"
                  className={`filter-tab${funnelDays === 30 ? ' active' : ''}`}
                  aria-pressed={funnelDays === 30}
                  onClick={() => setFunnelDays(30)}
                >
                  近 30 天
                </button>
              </div>
            </div>

            {funnelError && (
              <div className="notice error" role="alert">
                <span>{funnelError}</span>
                <button
                  type="button"
                  className="secondary sm"
                  onClick={() => void loadFunnel(funnelDays)}
                >
                  重试
                </button>
              </div>
            )}

            {funnelLoading && !funnel ? (
              <div className="empty">正在加载转化漏斗数据…</div>
            ) : !funnel ? (
              <div className="empty">暂无漏斗统计数据。</div>
            ) : (
              <div className="funnel-steps" aria-label="7步转化漏斗">
                {(funnel.steps || []).map((step, idx) => {
                  const pct =
                    step.distinct_actors > 0
                      ? Math.max(4, Math.min(100, (step.distinct_actors / maxFunnelActors) * 100))
                      : 0;
                  return (
                    <div key={step.key} className="funnel-step-row" data-testid={`funnel-step-${step.key}`}>
                      <div className="funnel-step-head">
                        <div className="funnel-step-title">
                          <span className="funnel-step-index">
                            {String(idx + 1).padStart(2, '0')}
                          </span>
                          <span className="funnel-step-label">{step.label}</span>
                          <span className="funnel-step-key mono">{step.key}</span>
                        </div>
                        <div className="funnel-step-metrics">
                          <span className="funnel-metric">
                            独立人数 <strong>{step.distinct_actors}</strong>
                          </span>
                          <span className="funnel-metric">
                            事件数 <strong>{step.count}</strong>
                          </span>
                          <span className="pill info funnel-rate-pill">
                            步进 {fmtRate(step.step_conversion_rate)}
                          </span>
                          <span className="pill gold funnel-rate-pill">
                            累计 {fmtRate(step.total_conversion_rate)}
                          </span>
                        </div>
                      </div>
                      <div className="funnel-bar-track" aria-hidden="true">
                        <div
                          className={`funnel-bar-fill step-${idx + 1}`}
                          style={{ width: `${pct.toFixed(2)}%` }}
                        />
                      </div>
                    </div>
                  );
                })}
              </div>
            )}
          </section>

          {funnel && (
            <>
              <section className="card">
                <div className="card-title">
                  <span>渠道来源分布</span>
                  <span className="hint">Web / 微信小程序 / 分享页裂变对比</span>
                </div>
                {funnel.sources && funnel.sources.length > 0 ? (
                  <div className="table-wrap">
                    <table>
                      <thead>
                        <tr>
                          <th>渠道来源</th>
                          <th>总事件数</th>
                          <th>独立人数</th>
                          <th>提交渲染</th>
                          <th>分享打开</th>
                          <th>成交订单</th>
                        </tr>
                      </thead>
                      <tbody>
                        {funnel.sources.map((src) => (
                          <tr key={src.source}>
                            <td>
                              <span>{SOURCE_LABELS[src.source] || src.source}</span>{' '}
                              <span className="pill neutral mono">{src.source}</span>
                            </td>
                            <td className="num">{src.events}</td>
                            <td className="num">
                              <strong>{src.distinct_actors}</strong>
                            </td>
                            <td className="num">{src.job_submits}</td>
                            <td className="num">{src.share_opens}</td>
                            <td className="num">{src.paid_orders}</td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                ) : (
                  <div className="empty">该周期内暂无渠道来源数据。</div>
                )}
              </section>

              <section className="card">
                <div className="card-title">
                  <span>模板转化表现排行</span>
                  <span className="hint">按提交渲染量排序 · 含成片率与归因订单</span>
                </div>
                {sortedTemplates.length > 0 ? (
                  <div className="table-wrap">
                    <table>
                      <thead>
                        <tr>
                          <th>模板 ID</th>
                          <th>提交数</th>
                          <th>出片数</th>
                          <th>出片率</th>
                          <th>分享打开数</th>
                          <th>归因成交订单</th>
                        </tr>
                      </thead>
                      <tbody>
                        {sortedTemplates.map((tpl) => {
                          const doneRate = tpl.submits > 0 ? tpl.done / tpl.submits : 0;
                          return (
                            <tr key={tpl.template_id}>
                              <td className="mono">{tpl.template_id}</td>
                              <td className="num">
                                <strong>{tpl.submits}</strong>
                              </td>
                              <td className="num">{tpl.done}</td>
                              <td className="num">{fmtRate(doneRate)}</td>
                              <td className="num">{tpl.share_opens}</td>
                              <td className="num">{tpl.paid_orders}</td>
                            </tr>
                          );
                        })}
                      </tbody>
                    </table>
                  </div>
                ) : (
                  <div className="empty">该周期内暂无模板提交与转化数据。</div>
                )}
              </section>

              <section className="card">
                <div className="card-title">
                  <span>每日趋势明细</span>
                  <span className="hint">UTC+8 自然日统计</span>
                </div>
                {funnel.daily && funnel.daily.length > 0 ? (
                  <div className="table-wrap">
                    <table>
                      <thead>
                        <tr>
                          <th>日期</th>
                          <th>访问曝光</th>
                          <th>查战绩</th>
                          <th>提交渲染</th>
                          <th>成片交付</th>
                          <th>分享打开</th>
                          <th>账号注册</th>
                          <th>订单成交</th>
                        </tr>
                      </thead>
                      <tbody>
                        {funnel.daily.map((d) => (
                          <tr key={d.day}>
                            <td className="mono">{d.day}</td>
                            <td className="num">{d.page_views}</td>
                            <td className="num">{d.recent_lookups}</td>
                            <td className="num">{d.job_submits}</td>
                            <td className="num">{d.job_done}</td>
                            <td className="num">{d.share_opens}</td>
                            <td className="num">{d.registers}</td>
                            <td className="num">
                              <strong>{d.paid_orders}</strong>
                            </td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                ) : (
                  <div className="empty">该周期内暂无每日趋势数据。</div>
                )}
              </section>
            </>
          )}
        </div>
      ) : (
        <section className="card" data-testid="admin-audit-panel">
          <div className="card-title" style={{ flexWrap: 'wrap', gap: 10 }}>
            <span>安全审计日志（共 {auditTotal} 条）</span>
            <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap', alignItems: 'center' }}>
              <select
                aria-label="按审计动作筛选"
                style={{ width: 170 }}
                value={auditActionFilter}
                onChange={(e) => setAuditActionFilter(e.target.value)}
              >
                <option value="">全部动作</option>
                {Object.entries(AUDIT_ACTION_LABELS).map(([key, label]) => (
                  <option key={key} value={key}>
                    {label} ({key})
                  </option>
                ))}
              </select>
              <input
                aria-label="按用户 ID 筛选审计日志"
                style={{ width: 200 }}
                value={auditUserFilter}
                onChange={(e) => setAuditUserFilter(e.target.value)}
                placeholder="筛选 user_id"
              />
              <button
                type="button"
                className="secondary sm"
                disabled={auditLoading}
                onClick={() => void loadAuditLogs(auditActionFilter, auditUserFilter)}
              >
                刷新日志
              </button>
            </div>
          </div>

          {auditError && (
            <div className="notice error" role="alert">
              <span>{auditError}</span>
              <button
                type="button"
                className="secondary sm"
                onClick={() => void loadAuditLogs(auditActionFilter, auditUserFilter)}
              >
                重试
              </button>
            </div>
          )}

          {auditLoading && auditLogs.length === 0 ? (
            <div className="empty">正在加载安全审计日志…</div>
          ) : auditLogs.length === 0 ? (
            <div className="empty">暂无匹配的安全审计记录。</div>
          ) : (
            <div className="table-wrap">
              <table>
                <thead>
                  <tr>
                    <th>时间</th>
                    <th>动作</th>
                    <th>结果</th>
                    <th>操作者</th>
                    <th>目标用户</th>
                    <th>客户端 IP</th>
                    <th>详情</th>
                  </tr>
                </thead>
                <tbody>
                  {auditLogs.map((log) => (
                    <tr key={log.id}>
                      <td className="num">{fmtISOTime(log.created_at)}</td>
                      <td>
                        <div>{AUDIT_ACTION_LABELS[log.action] || log.action}</div>
                        <div className="field-help mono">{log.action}</div>
                      </td>
                      <td>
                        <span className={`pill ${auditResultPillClass(log.result)}`}>
                          {log.result}
                        </span>
                      </td>
                      <td className="mono">{log.actor_id || '—'}</td>
                      <td className="mono">{log.target_user_id || '—'}</td>
                      <td className="mono">{log.client_ip || '—'}</td>
                      <td>{log.detail || '—'}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </section>
      )}

      {/* 人工积分调账弹窗 */}
      {adjustUser && (
        <div
          className="modal-backdrop"
          role="dialog"
          aria-modal="true"
          aria-label="管理员手工积分调账"
          onClick={(e) => {
            if (e.target === e.currentTarget) setAdjustUser(null);
          }}
        >
          <div className="modal-card">
            <div className="modal-head">
              <h2>人工积分调账</h2>
              <button
                type="button"
                className="modal-close"
                onClick={() => setAdjustUser(null)}
                aria-label="关闭弹窗"
              >
                ×
              </button>
            </div>
            <div className="ref-box" style={{ marginBottom: 12 }}>
              <div>
                目标用户：<strong>{adjustUser.nickname || adjustUser.user_id}</strong>（
                <span className="mono">{adjustUser.user_id}</span>）
              </div>
              <div className="field-help">
                当前可用：{adjustUser.balance} 积分 · 冻结：{adjustUser.frozen} 积分
              </div>
            </div>
            <form className="form-stack" onSubmit={(e) => void handleAdjustSubmit(e)}>
              <div>
                <label htmlFor="adj-delta">变动积分（正数加分，负数扣分）</label>
                <input
                  id="adj-delta"
                  type="number"
                  value={adjustDelta}
                  onChange={(e) => setAdjustDelta(e.target.value)}
                  required
                />
              </div>
              <div>
                <label htmlFor="adj-reason">调账原因</label>
                <input
                  id="adj-reason"
                  value={adjustReason}
                  onChange={(e) => setAdjustReason(e.target.value)}
                  placeholder="如：补偿渲染失败"
                  required
                />
              </div>
              <div>
                <label htmlFor="adj-idem">幂等键（可选，防重复提交）</label>
                <input
                  id="adj-idem"
                  value={adjustIdemKey}
                  onChange={(e) => setAdjustIdemKey(e.target.value)}
                  placeholder="留空则由服务端自动生成"
                />
              </div>
              <div style={{ display: 'flex', gap: 8, justifyContent: 'flex-end' }}>
                <button
                  type="button"
                  className="secondary"
                  onClick={() => setAdjustUser(null)}
                >
                  取消
                </button>
                <button type="submit" disabled={adjusting}>
                  {adjusting ? '提交中…' : '确认调账'}
                </button>
              </div>
            </form>
          </div>
        </div>
      )}
    </main>
  );
}

import React, { useCallback, useEffect, useState } from 'react';
import {
  adjustAdminUserCredits,
  getAdminJobs,
  getAdminOrders,
  getAdminOverview,
  getAdminUsers,
} from '../api/admin';
import { ApiError } from '../api/client';
import { useAuth } from '../context/AuthContext';
import type { AdminJobItem, AdminOverview, AdminUserItem, Order } from '../types/api';
import {
  BILLING_STATE_TEXT,
  ORDER_STATUS_TEXT,
  fmtISOTime,
  fmtYuan,
  statusText,
} from '../utils/format';

type AdminTab = 'jobs' | 'orders' | 'users';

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
        <button type="button" className="secondary sm" onClick={() => void loadAll()}>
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
      ) : (
        <section className="card">
          <div className="card-title">
            <span>用户列表与积分调账</span>
            <input
              style={{ width: 240 }}
              value={userQuery}
              onChange={(e) => setUserQuery(e.target.value)}
              placeholder="搜索 user_id / 昵称 / Steam32"
            />
          </div>
          <div className="table-wrap">
            <table>
              <thead>
                <tr>
                  <th>用户 ID</th>
                  <th>昵称</th>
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
                    <td className="mono">{u.user_id}</td>
                    <td>{u.nickname || '—'}</td>
                    <td>
                      <span className={`pill ${u.role === 'admin' ? 'gold' : 'neutral'}`}>
                        {u.role}
                      </span>
                    </td>
                    <td className="num">{u.steam32_id || '—'}</td>
                    <td className="num">
                      <strong>{u.balance}</strong> / {u.frozen}
                    </td>
                    <td>{u.active_plan || '—'}</td>
                    <td>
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
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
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

import { AlertTriangle, Cpu, Loader2 } from 'lucide-react';
import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  adjustAdminUserCredits,
  cancelAdminJob,
  getAdminAuditLogs,
  getAdminFunnel,
  getAdminJobs,
  getAdminOrders,
  getAdminOverview,
  getAdminUsers,
  refundAdminOrder,
  updateAdminUserRole,
  updateAdminUserStatus,
} from '../api/admin';
import { ApiError } from '../api/client';
import { listTemplates } from '../api/jobs';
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
  ACTIVE_JOB_STATUSES,
  BILLING_STATE_TEXT,
  ORDER_STATUS_TEXT,
  fmtISOTime,
  fmtYuan,
  statusText,
} from '../utils/format';

type AdminTab = 'jobs' | 'orders' | 'users' | 'funnel' | 'audit';

type DangerConfirmAction =
  | { kind: 'role'; user: AdminUserItem }
  | { kind: 'status'; user: AdminUserItem }
  | { kind: 'cancel_job'; job: AdminJobItem }
  | { kind: 'refund_order'; order: Order };

const PAGE_SIZE = 20;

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
  order_refund: '订单退款',
  admin_order_refund: '订单退款',
  admin_job_cancel: '强制终止任务',
};

const BUILTIN_TEMPLATE_NAMES: Record<string, string> = {
  'esports-clean-16x9': '电竞简洁风 (16:9)',
  'cinema-combat-16x9': '电影级战斗混剪 (16:9)',
  'douyin-headline-9x16': '抖音爆款大字报 (9:16)',
  'combat-rush-9x16': '极速高能战斗剪辑 (9:16)',
  'phonk-montage-9x16': 'Phonk 暗黑踩点 (9:16)',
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

function PaginationBar({
  page,
  pageSize,
  total,
  loading,
  testId,
  onPageChange,
}: {
  page: number;
  pageSize: number;
  total: number;
  loading: boolean;
  testId: string;
  onPageChange: (nextPage: number) => void;
}) {
  const totalPages = Math.max(1, Math.ceil(total / pageSize));
  const hasPrev = page > 0;
  const hasNext = (page + 1) * pageSize < total;

  return (
    <div
      className="mt-3 flex flex-wrap items-center justify-between gap-2 border-t border-white/8 pt-3 text-xs text-white/65"
      data-testid={`pagination-${testId}`}
    >
      <span className="dm-tnum">
        第 <strong className="text-white">{page + 1}</strong> / {totalPages} 页 · 共{' '}
        <strong className="text-white">{total}</strong> 条
      </span>
      <div className="flex items-center gap-2">
        <button
          type="button"
          className="dm-btn secondary sm"
          disabled={!hasPrev || loading}
          onClick={() => onPageChange(Math.max(0, page - 1))}
        >
          上一页
        </button>
        <button
          type="button"
          className="dm-btn secondary sm"
          disabled={!hasNext || loading}
          onClick={() => onPageChange(page + 1)}
        >
          下一页
        </button>
      </div>
    </div>
  );
}

export function Admin() {
  const { auth, openAuthModal } = useAuth();
  const [tab, setTab] = useState<AdminTab>('jobs');

  // Overview + 模板名称映射
  const [overview, setOverview] = useState<AdminOverview | null>(null);
  const [overviewLoading, setOverviewLoading] = useState(true);
  const [templateNameMap, setTemplateNameMap] = useState<Record<string, string>>(
    BUILTIN_TEMPLATE_NAMES,
  );

  // 全站任务（按需加载 + 分页）
  const [jobs, setJobs] = useState<AdminJobItem[]>([]);
  const [jobsTotal, setJobsTotal] = useState(0);
  const [jobsLoaded, setJobsLoaded] = useState(false);
  const [jobsLoading, setJobsLoading] = useState(false);
  const [jobStatusFilter, setJobStatusFilter] = useState('');
  const [jobsPage, setJobsPage] = useState(0);
  const jobsReqIdRef = useRef(0);

  // 订单流水（按需加载 + 分页）
  const [orders, setOrders] = useState<Order[]>([]);
  const [ordersTotal, setOrdersTotal] = useState(0);
  const [ordersLoaded, setOrdersLoaded] = useState(false);
  const [ordersLoading, setOrdersLoading] = useState(false);
  const [orderStatusFilter, setOrderStatusFilter] = useState('');
  const [ordersPage, setOrdersPage] = useState(0);
  const ordersReqIdRef = useRef(0);

  // 用户列表（按需加载 + 300ms 防抖 + 分页）
  const [users, setUsers] = useState<AdminUserItem[]>([]);
  const [usersTotal, setUsersTotal] = useState(0);
  const [usersLoaded, setUsersLoaded] = useState(false);
  const [usersLoading, setUsersLoading] = useState(false);
  const [userQuery, setUserQuery] = useState('');
  const [debouncedUserQuery, setDebouncedUserQuery] = useState('');
  const [usersPage, setUsersPage] = useState(0);
  const usersReqIdRef = useRef(0);

  // 转化漏斗
  const [funnelDays, setFunnelDays] = useState<7 | 30>(7);
  const [funnel, setFunnel] = useState<FunnelReport | null>(null);
  const [funnelLoading, setFunnelLoading] = useState(false);
  const [funnelError, setFunnelError] = useState('');
  const funnelReqIdRef = useRef(0);

  // 安全审计日志（按需加载 + 300ms 防抖 + 分页）
  const [auditLogs, setAuditLogs] = useState<AuditLogEntry[]>([]);
  const [auditTotal, setAuditTotal] = useState(0);
  const [auditLoaded, setAuditLoaded] = useState(false);
  const [auditActionFilter, setAuditActionFilter] = useState('');
  const [auditUserFilter, setAuditUserFilter] = useState('');
  const [debouncedAuditUserFilter, setDebouncedAuditUserFilter] = useState('');
  const [auditPage, setAuditPage] = useState(0);
  const [auditLoading, setAuditLoading] = useState(false);
  const [auditError, setAuditError] = useState('');
  const auditReqIdRef = useRef(0);

  const [authError, setAuthError] = useState<{ status: number; message: string } | null>(null);
  const [notice, setNotice] = useState('');
  const [noticeKind, setNoticeKind] = useState<'' | 'ok' | 'error'>('');

  // 人工调账弹窗
  const [adjustUser, setAdjustUser] = useState<AdminUserItem | null>(null);
  const [adjustDelta, setAdjustDelta] = useState('50');
  const [adjustReason, setAdjustReason] = useState('');
  const [adjustIdemKey, setAdjustIdemKey] = useState('');
  const [adjusting, setAdjusting] = useState(false);
  const [adjustError, setAdjustError] = useState('');

  // 高危操作二次确认弹窗（设为管理员 / 撤销管理员 / 封禁 / 解封 / 强制终止任务 / 订单退款）
  const [confirmAction, setConfirmAction] = useState<DangerConfirmAction | null>(null);
  const [confirmReason, setConfirmReason] = useState('');
  const [confirmSubmitting, setConfirmSubmitting] = useState(false);
  const [confirmError, setConfirmError] = useState('');

  // 加载模板列表用于将 template_id 映射为中文模板名
  useEffect(() => {
    let cancelled = false;
    listTemplates()
      .then((res) => {
        if (cancelled || !Array.isArray(res.templates)) return;
        const next: Record<string, string> = { ...BUILTIN_TEMPLATE_NAMES };
        for (const tpl of res.templates) {
          if (tpl.id && tpl.name) {
            next[tpl.id] = tpl.name;
          }
        }
        setTemplateNameMap(next);
      })
      .catch(() => {
        // 保留内置中文映射
      });
    return () => {
      cancelled = true;
    };
  }, []);

  // userQuery 300ms 防抖
  useEffect(() => {
    const timer = window.setTimeout(() => {
      setDebouncedUserQuery(userQuery.trim());
    }, 300);
    return () => window.clearTimeout(timer);
  }, [userQuery]);

  // auditUserFilter 300ms 防抖
  useEffect(() => {
    const timer = window.setTimeout(() => {
      setDebouncedAuditUserFilter(auditUserFilter.trim());
    }, 300);
    return () => window.clearTimeout(timer);
  }, [auditUserFilter]);

  const loadOverview = useCallback(async () => {
    setOverviewLoading(true);
    setAuthError(null);
    try {
      const ov = await getAdminOverview();
      setOverview(ov);
    } catch (e) {
      if (e instanceof ApiError && (e.status === 401 || e.status === 403)) {
        setAuthError({ status: e.status, message: e.message });
      } else {
        setNotice(`加载运营概览失败：${e instanceof Error ? e.message : '未知错误'}`);
        setNoticeKind('error');
      }
    } finally {
      setOverviewLoading(false);
    }
  }, []);

  const loadJobs = useCallback(async (status: string, page: number) => {
    const reqId = ++jobsReqIdRef.current;
    setJobsLoading(true);
    try {
      const res = await getAdminJobs({
        status: status || undefined,
        limit: PAGE_SIZE,
        offset: page * PAGE_SIZE,
      });
      if (reqId !== jobsReqIdRef.current) return;
      setJobs(res.items || []);
      setJobsTotal(res.total ?? (res.items || []).length);
      setJobsLoaded(true);
    } catch (e) {
      if (reqId !== jobsReqIdRef.current) return;
      if (e instanceof ApiError && (e.status === 401 || e.status === 403)) {
        setAuthError({ status: e.status, message: e.message });
      } else {
        setNotice(`加载全站任务失败：${e instanceof Error ? e.message : '未知错误'}`);
        setNoticeKind('error');
      }
    } finally {
      if (reqId === jobsReqIdRef.current) {
        setJobsLoading(false);
      }
    }
  }, []);

  const loadOrders = useCallback(async (status: string, page: number) => {
    const reqId = ++ordersReqIdRef.current;
    setOrdersLoading(true);
    try {
      const res = await getAdminOrders({
        status: status || undefined,
        limit: PAGE_SIZE,
        offset: page * PAGE_SIZE,
      });
      if (reqId !== ordersReqIdRef.current) return;
      setOrders(res.items || []);
      setOrdersTotal(res.total ?? (res.items || []).length);
      setOrdersLoaded(true);
    } catch (e) {
      if (reqId !== ordersReqIdRef.current) return;
      if (e instanceof ApiError && (e.status === 401 || e.status === 403)) {
        setAuthError({ status: e.status, message: e.message });
      } else {
        setNotice(`加载订单流水失败：${e instanceof Error ? e.message : '未知错误'}`);
        setNoticeKind('error');
      }
    } finally {
      if (reqId === ordersReqIdRef.current) {
        setOrdersLoading(false);
      }
    }
  }, []);

  const loadUsers = useCallback(async (q: string, page: number) => {
    const reqId = ++usersReqIdRef.current;
    setUsersLoading(true);
    try {
      const res = await getAdminUsers({
        q: q || undefined,
        limit: PAGE_SIZE,
        offset: page * PAGE_SIZE,
      });
      if (reqId !== usersReqIdRef.current) return;
      setUsers(res.items || []);
      setUsersTotal(res.total ?? (res.items || []).length);
      setUsersLoaded(true);
    } catch (e) {
      if (reqId !== usersReqIdRef.current) return;
      if (e instanceof ApiError && (e.status === 401 || e.status === 403)) {
        setAuthError({ status: e.status, message: e.message });
      } else {
        setNotice(`加载用户列表失败：${e instanceof Error ? e.message : '未知错误'}`);
        setNoticeKind('error');
      }
    } finally {
      if (reqId === usersReqIdRef.current) {
        setUsersLoading(false);
      }
    }
  }, []);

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

  const loadAuditLogs = useCallback(async (action: string, userId: string, page: number) => {
    const reqId = ++auditReqIdRef.current;
    setAuditLoading(true);
    setAuditError('');
    try {
      const res = await getAdminAuditLogs({
        action: action || undefined,
        user_id: userId || undefined,
        limit: PAGE_SIZE,
        offset: page * PAGE_SIZE,
      });
      if (reqId !== auditReqIdRef.current) return;
      setAuditLogs(res.items || []);
      setAuditTotal(res.total ?? (res.items || []).length);
      setAuditLoaded(true);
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

  // 独立刷新 Overview
  useEffect(() => {
    void loadOverview();
  }, [loadOverview, auth.authenticated, auth.user?.role]);

  // 按当前激活 Tab 按需加载
  useEffect(() => {
    if (tab !== 'jobs') return;
    void loadJobs(jobStatusFilter, jobsPage);
  }, [tab, jobStatusFilter, jobsPage, loadJobs, auth.authenticated, auth.user?.role]);

  useEffect(() => {
    if (tab !== 'orders') return;
    void loadOrders(orderStatusFilter, ordersPage);
  }, [tab, orderStatusFilter, ordersPage, loadOrders, auth.authenticated, auth.user?.role]);

  useEffect(() => {
    if (tab !== 'users') return;
    void loadUsers(debouncedUserQuery, usersPage);
  }, [tab, debouncedUserQuery, usersPage, loadUsers, auth.authenticated, auth.user?.role]);

  useEffect(() => {
    if (tab !== 'funnel') return;
    void loadFunnel(funnelDays);
  }, [tab, funnelDays, loadFunnel, auth.authenticated, auth.user?.role]);

  useEffect(() => {
    if (tab !== 'audit') return;
    void loadAuditLogs(auditActionFilter, debouncedAuditUserFilter, auditPage);
  }, [
    tab,
    auditActionFilter,
    debouncedAuditUserFilter,
    auditPage,
    loadAuditLogs,
    auth.authenticated,
    auth.user?.role,
  ]);

  const refreshActiveTab = useCallback(async () => {
    const tasks: Array<Promise<void>> = [loadOverview()];
    if (tab === 'jobs') tasks.push(loadJobs(jobStatusFilter, jobsPage));
    else if (tab === 'orders') tasks.push(loadOrders(orderStatusFilter, ordersPage));
    else if (tab === 'users') tasks.push(loadUsers(debouncedUserQuery, usersPage));
    else if (tab === 'funnel') tasks.push(loadFunnel(funnelDays));
    else if (tab === 'audit') {
      tasks.push(loadAuditLogs(auditActionFilter, debouncedAuditUserFilter, auditPage));
    }
    await Promise.all(tasks);
  }, [
    tab,
    loadOverview,
    loadJobs,
    jobStatusFilter,
    jobsPage,
    loadOrders,
    orderStatusFilter,
    ordersPage,
    loadUsers,
    debouncedUserQuery,
    usersPage,
    loadFunnel,
    funnelDays,
    loadAuditLogs,
    auditActionFilter,
    debouncedAuditUserFilter,
    auditPage,
  ]);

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
    setAdjustError('');
    const deltaNum = Number(adjustDelta.trim());
    if (!Number.isInteger(deltaNum) || deltaNum === 0) {
      setAdjustError('调账积分必须为非零整数');
      return;
    }
    const reason = adjustReason.trim();
    if (!reason) {
      setAdjustError('请填写人工调账原因');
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
      setAdjustError('');
      setAdjustUser(null);
      setAdjustReason('');
      setAdjustIdemKey('');
      await Promise.all([loadOverview(), loadUsers(debouncedUserQuery, usersPage)]);
    } catch (e) {
      setAdjustError(`调账失败：${e instanceof Error ? e.message : '未知错误'}`);
    } finally {
      setAdjusting(false);
    }
  };

  const openDangerConfirm = (action: DangerConfirmAction) => {
    setConfirmError('');
    setConfirmReason('');
    setConfirmAction(action);
  };

  const handleConfirmDangerAction = async () => {
    if (!confirmAction || confirmSubmitting) return;
    const reason = confirmReason.trim();
    if (confirmAction.kind === 'refund_order' && !reason) {
      setConfirmError('请填写订单退款理由（将写入安全审计日志）');
      return;
    }

    setConfirmSubmitting(true);
    setConfirmError('');
    try {
      if (confirmAction.kind === 'status') {
        const u = confirmAction.user;
        const nextStatus = u.status === 'banned' ? 'active' : 'banned';
        const res = await updateAdminUserStatus(u.user_id, nextStatus, reason || undefined);
        setNotice(
          nextStatus === 'banned'
            ? `已封禁用户 ${u.email || u.user_id}（已踢出 ${res.revoked_sessions} 个在线会话）`
            : `已解封用户 ${u.email || u.user_id}`,
        );
        setNoticeKind('ok');
        setConfirmAction(null);
        setConfirmReason('');
        await Promise.all([loadOverview(), loadUsers(debouncedUserQuery, usersPage)]);
      } else if (confirmAction.kind === 'role') {
        const u = confirmAction.user;
        const nextRole = u.role === 'admin' ? 'user' : 'admin';
        await updateAdminUserRole(u.user_id, nextRole, reason || undefined);
        setNotice(
          nextRole === 'admin'
            ? `已将 ${u.email || u.user_id} 设为管理员（无限积分 + 最高权限）`
            : `已撤销 ${u.email || u.user_id} 的管理员权限`,
        );
        setNoticeKind('ok');
        setConfirmAction(null);
        setConfirmReason('');
        await Promise.all([loadOverview(), loadUsers(debouncedUserQuery, usersPage)]);
      } else if (confirmAction.kind === 'cancel_job') {
        const j = confirmAction.job;
        const res = await cancelAdminJob(j.job_id, reason || undefined);
        setNotice(
          res.refunded
            ? `已强制终止任务 ${j.job_id}，并退还冻结积分/配额`
            : `已强制终止任务 ${j.job_id}`,
        );
        setNoticeKind('ok');
        setConfirmAction(null);
        setConfirmReason('');
        await Promise.all([loadOverview(), loadJobs(jobStatusFilter, jobsPage)]);
      } else {
        const o = confirmAction.order;
        const res = await refundAdminOrder(o.order_no, reason);
        const effects: string[] = [];
        if (res.clawed_back_credits && res.clawed_back_credits > 0) {
          effects.push(`扣回 ${res.clawed_back_credits} 积分`);
        }
        if (res.subscription_cancelled) {
          effects.push('已撤销对应会员订阅');
        }
        const suffix = effects.length > 0 ? `（${effects.join('，')}）` : '';
        setNotice(`订单 ${o.order_no} 已完成退款${suffix}`);
        setNoticeKind('ok');
        setConfirmAction(null);
        setConfirmReason('');
        await Promise.all([loadOverview(), loadOrders(orderStatusFilter, ordersPage)]);
      }
    } catch (e) {
      const errPrefix =
        confirmAction.kind === 'status'
          ? '变更封禁状态失败'
          : confirmAction.kind === 'role'
            ? '调整角色失败'
            : confirmAction.kind === 'cancel_job'
              ? '强制终止任务失败'
              : '订单退款失败';
      setConfirmError(`${errPrefix}：${e instanceof Error ? e.message : '未知错误'}`);
    } finally {
      setConfirmSubmitting(false);
    }
  };

  if (authError) {
    return (
      <div className="dm-shell-bg">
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
              <button type="button" className="dm-btn" onClick={() => openAuthModal('login')}>
                管理员登录
              </button>
            )}
          </div>
        </main>
      </div>
    );
  }

  const workersList = Array.isArray(overview?.workers) ? overview.workers : [];

  return (
    <div className="dm-shell-bg">
      <main className="page-main">
        <div className="page-header">
          <div>
            <h1>运营管理后台</h1>
            <p className="page-sub">监控全站渲染队列、付费订单收入、用户资产与安全运维审计。</p>
          </div>
          <button
            type="button"
            className="dm-btn secondary sm"
            onClick={() => void refreshActiveTab()}
          >
            刷新数据
          </button>
        </div>

        {notice && (
          <div className={`notice${noticeKind ? ` ${noticeKind}` : ''}`} role="status">
            <span>{notice}</span>
            <button type="button" className="dm-btn secondary sm" onClick={() => setNotice('')}>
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
              <div className="kpi-sub">
                活跃 Worker 数：{overview.active_workers}
                {typeof (overview.worker_count ?? overview.total_workers) === 'number'
                  ? ` / 总计 ${overview.worker_count ?? overview.total_workers}`
                  : ''}
              </div>
            </div>
          </section>
        )}

        {/* Worker 健康观测面板 */}
        {overview && (
          <section
            className="card"
            aria-label="渲染节点健康观测"
            data-testid="admin-workers-panel"
          >
            <div className="card-title">
              <span className="inline-flex items-center gap-2">
                <Cpu className="h-4 w-4 text-[#38bdf8]" />
                Worker 节点健康观测
              </span>
              <span className="hint">
                在线 {overview.active_workers} 台 · 已登记 {workersList.length} 台
              </span>
            </div>
            {workersList.length === 0 ? (
              <div className="text-xs text-white/55">
                暂无已上报心跳的渲染节点（当渲染 Worker 启动并领单/报活后自动显示节点明细）。
              </div>
            ) : (
              <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2 lg:grid-cols-3">
                {workersList.map((w) => {
                  const isOnline =
                    typeof w.online === 'boolean' ? w.online : w.status === 'online';
                  return (
                    <div
                      key={w.worker_id}
                      data-testid={`worker-node-${w.worker_id}`}
                      className="flex items-center justify-between gap-3 rounded-xl border border-white/10 bg-[#090b10] px-3.5 py-2.5 text-xs"
                    >
                      <div className="min-w-0">
                        <div className="flex items-center gap-2">
                          <span className="mono truncate font-bold text-white">{w.worker_id}</span>
                          <span className={`pill ${isOnline ? 'ok' : 'bad'}`}>
                            {isOnline ? '在线' : '离线'}
                          </span>
                        </div>
                        <div className="mt-1 text-[11px] text-white/55">
                          最后心跳：{fmtISOTime(w.last_seen_at)}
                        </div>
                      </div>
                      {typeof w.jobs_claimed === 'number' && (
                        <span className="pill neutral shrink-0 dm-tnum">
                          已领单 {w.jobs_claimed}
                        </span>
                      )}
                    </div>
                  );
                })}
              </div>
            )}
          </section>
        )}

        {/* Tab 切换 */}
        <div className="filter-tabs" role="tablist">
          <button
            type="button"
            className={`filter-tab${tab === 'jobs' ? ' active' : ''}`}
            onClick={() => setTab('jobs')}
          >
            全站任务 ({jobsLoaded ? jobsTotal : (overview?.jobs_total ?? 0)})
          </button>
          <button
            type="button"
            className={`filter-tab${tab === 'orders' ? ' active' : ''}`}
            onClick={() => setTab('orders')}
          >
            订单流水 ({ordersLoaded ? ordersTotal : (overview?.paid_orders_total ?? 0)})
          </button>
          <button
            type="button"
            className={`filter-tab${tab === 'users' ? ' active' : ''}`}
            onClick={() => setTab('users')}
          >
            用户与调账 ({usersLoaded ? usersTotal : (overview?.users_total ?? 0)})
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
            安全审计日志{auditLoaded ? ` (${auditTotal})` : ''}
          </button>
        </div>

        {overviewLoading && !overview ? (
          <div className="empty">正在加载管理后台数据…</div>
        ) : tab === 'jobs' ? (
          <section className="card" data-testid="admin-jobs-panel">
            <div className="card-title">
              <span>全站渲染任务</span>
              <select
                aria-label="按任务状态筛选"
                style={{ width: 160 }}
                value={jobStatusFilter}
                onChange={(e) => {
                  setJobStatusFilter(e.target.value);
                  setJobsPage(0);
                }}
              >
                <option value="">全部状态</option>
                <option value="analyzing">分析中</option>
                <option value="ready_to_render">等待渲染</option>
                <option value="rendering">渲染中</option>
                <option value="done">已完成</option>
                <option value="failed">失败</option>
                <option value="cancelled">已终止</option>
              </select>
            </div>
            {jobsLoading && jobs.length === 0 ? (
              <div className="empty">正在加载全站任务…</div>
            ) : jobs.length === 0 ? (
              <div className="empty">暂无符合条件的渲染任务。</div>
            ) : (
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
                      <th>执行节点 / 重试</th>
                      <th>状态 / 错误</th>
                      <th>更新时间</th>
                      <th>操作</th>
                    </tr>
                  </thead>
                  <tbody>
                    {jobs.map((j) => {
                      const canForceCancel = ACTIVE_JOB_STATUSES.has(j.status);
                      return (
                        <tr key={j.job_id}>
                          <td className="mono">{j.job_id}</td>
                          <td className="mono">{j.user_id || '—'}</td>
                          <td className="num">
                            #{j.match_id} / {j.steam32_id}
                          </td>
                          <td>
                            <div>{templateNameMap[j.template_id] || j.template_id}</div>
                            {templateNameMap[j.template_id] && (
                              <div className="field-help mono">{j.template_id}</div>
                            )}
                          </td>
                          <td className="num">{j.priority}</td>
                          <td>
                            {BILLING_STATE_TEXT[j.billing_state] || j.billing_state}
                            {j.cost_credits > 0 ? ` (${j.cost_credits})` : ''}
                          </td>
                          <td>
                            <div className="mono text-xs">{j.worker_id || '—'}</div>
                            <div className="field-help dm-tnum">重试 {j.retry_count ?? 0} 次</div>
                          </td>
                          <td>
                            <span className={`status ${j.status}`}>{statusText(j.status)}</span>
                            {j.error && (
                              <div
                                className="mt-1 max-w-[220px] truncate text-[11px] text-[#ff9390]"
                                title={j.error}
                              >
                                {j.error}
                              </div>
                            )}
                          </td>
                          <td className="num">{fmtISOTime(j.updated_at)}</td>
                          <td>
                            {canForceCancel ? (
                              <button
                                type="button"
                                className="dm-btn secondary sm"
                                onClick={() => openDangerConfirm({ kind: 'cancel_job', job: j })}
                              >
                                强制终止并退还
                              </button>
                            ) : (
                              '—'
                            )}
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            )}
            <PaginationBar
              page={jobsPage}
              pageSize={PAGE_SIZE}
              total={jobsTotal}
              loading={jobsLoading}
              testId="jobs"
              onPageChange={setJobsPage}
            />
          </section>
        ) : tab === 'orders' ? (
          <section className="card" data-testid="admin-orders-panel">
            <div className="card-title">
              <span>全站支付订单</span>
              <select
                aria-label="按订单状态筛选"
                style={{ width: 160 }}
                value={orderStatusFilter}
                onChange={(e) => {
                  setOrderStatusFilter(e.target.value);
                  setOrdersPage(0);
                }}
              >
                <option value="">全部状态</option>
                <option value="pending">待支付</option>
                <option value="paid">已支付</option>
                <option value="closed">已关闭</option>
                <option value="refunded">已退款</option>
              </select>
            </div>
            {ordersLoading && orders.length === 0 ? (
              <div className="empty">正在加载订单流水…</div>
            ) : orders.length === 0 ? (
              <div className="empty">暂无符合条件的支付订单。</div>
            ) : (
              <div className="table-wrap">
                <table>
                  <thead>
                    <tr>
                      <th>订单号</th>
                      <th>用户 ID</th>
                      <th>商品</th>
                      <th>金额</th>
                      <th>通道</th>
                      <th>第三方交易号</th>
                      <th>状态</th>
                      <th>创建时间</th>
                      <th>支付时间</th>
                      <th>操作</th>
                    </tr>
                  </thead>
                  <tbody>
                    {orders.map((o) => (
                      <tr key={o.order_no}>
                        <td className="mono">{o.order_no}</td>
                        <td className="mono">{o.user_id}</td>
                        <td>{o.title}</td>
                        <td className="num">{fmtYuan(o.amount_fen)}</td>
                        <td>
                          {o.provider}/{o.channel}
                        </td>
                        <td className="mono">{o.provider_trade_no || '—'}</td>
                        <td>
                          <span className={`status ${o.status}`}>
                            {ORDER_STATUS_TEXT[o.status] || o.status}
                          </span>
                        </td>
                        <td className="num">{fmtISOTime(o.created_at)}</td>
                        <td className="num">{o.paid_at ? fmtISOTime(o.paid_at) : '—'}</td>
                        <td>
                          {o.status === 'paid' ? (
                            <button
                              type="button"
                              className="dm-btn secondary sm"
                              onClick={() => openDangerConfirm({ kind: 'refund_order', order: o })}
                            >
                              退款
                            </button>
                          ) : (
                            '—'
                          )}
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
            <PaginationBar
              page={ordersPage}
              pageSize={PAGE_SIZE}
              total={ordersTotal}
              loading={ordersLoading}
              testId="orders"
              onPageChange={setOrdersPage}
            />
          </section>
        ) : tab === 'users' ? (
          <section className="card" data-testid="admin-users-panel">
            <div className="card-title">
              <span>用户列表与积分调账</span>
              <input
                style={{ width: 260 }}
                value={userQuery}
                onChange={(e) => {
                  setUserQuery(e.target.value);
                  setUsersPage(0);
                }}
                placeholder="搜索邮箱 / 手机 / user_id / 昵称 / Steam32"
              />
            </div>
            {usersLoading && users.length === 0 ? (
              <div className="empty">正在加载用户列表…</div>
            ) : users.length === 0 ? (
              <div className="empty">暂无匹配的用户记录。</div>
            ) : (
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
                              className="dm-btn secondary sm"
                              onClick={() => {
                                setAdjustUser(u);
                                setAdjustDelta('50');
                                setAdjustReason('');
                                setAdjustIdemKey('');
                                setAdjustError('');
                              }}
                            >
                              积分调账
                            </button>
                            {u.user_id !== auth.user?.user_id && (
                              <>
                                <button
                                  type="button"
                                  className="dm-btn secondary sm"
                                  onClick={() => openDangerConfirm({ kind: 'role', user: u })}
                                >
                                  {u.role === 'admin' ? '撤销管理员' : '设为管理员'}
                                </button>
                                <button
                                  type="button"
                                  className="dm-btn secondary sm"
                                  onClick={() => openDangerConfirm({ kind: 'status', user: u })}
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
            )}
            <PaginationBar
              page={usersPage}
              pageSize={PAGE_SIZE}
              total={usersTotal}
              loading={usersLoading}
              testId="users"
              onPageChange={setUsersPage}
            />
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
                    {funnelLoading && (
                      <span
                        className="pill gold inline-flex items-center gap-1"
                        data-testid="funnel-loading-indicator"
                      >
                        <Loader2 className="h-3 w-3 animate-spin" />
                        正在加载近 {funnelDays} 天数据…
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
                    disabled={funnelLoading}
                    onClick={() => setFunnelDays(7)}
                  >
                    近 7 天
                  </button>
                  <button
                    type="button"
                    className={`filter-tab${funnelDays === 30 ? ' active' : ''}`}
                    aria-pressed={funnelDays === 30}
                    disabled={funnelLoading}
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
                    className="dm-btn secondary sm"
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
                <div
                  className={`funnel-steps transition-opacity${funnelLoading ? ' opacity-60' : ''}`}
                  aria-label="7步转化漏斗"
                >
                  {(funnel.steps || []).map((step, idx) => {
                    const pct =
                      step.distinct_actors > 0
                        ? Math.max(4, Math.min(100, (step.distinct_actors / maxFunnelActors) * 100))
                        : 0;
                    return (
                      <div
                        key={step.key}
                        className="funnel-step-row"
                        data-testid={`funnel-step-${step.key}`}
                      >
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
                            <th>模板名称</th>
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
                            const cnName = templateNameMap[tpl.template_id];
                            return (
                              <tr key={tpl.template_id}>
                                <td>
                                  {cnName ? (
                                    <>
                                      <div className="font-semibold text-white">{cnName}</div>
                                      <div className="field-help mono">{tpl.template_id}</div>
                                    </>
                                  ) : (
                                    <span className="mono">{tpl.template_id}</span>
                                  )}
                                </td>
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
                  onChange={(e) => {
                    setAuditActionFilter(e.target.value);
                    setAuditPage(0);
                  }}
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
                  onChange={(e) => {
                    setAuditUserFilter(e.target.value);
                    setAuditPage(0);
                  }}
                  placeholder="筛选 user_id"
                />
                <button
                  type="button"
                  className="dm-btn secondary sm"
                  disabled={auditLoading}
                  onClick={() =>
                    void loadAuditLogs(auditActionFilter, debouncedAuditUserFilter, auditPage)
                  }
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
                  className="dm-btn secondary sm"
                  onClick={() =>
                    void loadAuditLogs(auditActionFilter, debouncedAuditUserFilter, auditPage)
                  }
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
            <PaginationBar
              page={auditPage}
              pageSize={PAGE_SIZE}
              total={auditTotal}
              loading={auditLoading}
              testId="audit"
              onPageChange={setAuditPage}
            />
          </section>
        )}

        {/* 人工积分调账弹窗 */}
        {adjustUser && (
          <div
            className="modal-backdrop"
            role="dialog"
            aria-modal="true"
            aria-label="管理员手工积分调账"
            data-testid="admin-adjust-modal"
            onClick={(e) => {
              if (e.target === e.currentTarget && !adjusting) {
                setAdjustUser(null);
                setAdjustError('');
              }
            }}
          >
            <div className="modal-card">
              <div className="modal-head">
                <h2>人工积分调账</h2>
                <button
                  type="button"
                  className="modal-close"
                  disabled={adjusting}
                  onClick={() => {
                    setAdjustUser(null);
                    setAdjustError('');
                  }}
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
              {adjustError && (
                <div className="notice error" role="alert" data-testid="adjust-error">
                  <span>{adjustError}</span>
                </div>
              )}
              <form noValidate className="form-stack" onSubmit={(e) => void handleAdjustSubmit(e)}>
                <div>
                  <label htmlFor="adj-delta">变动积分（正数加分，负数扣分）</label>
                  <input
                    id="adj-delta"
                    type="number"
                    value={adjustDelta}
                    onChange={(e) => {
                      setAdjustDelta(e.target.value);
                      if (adjustError) setAdjustError('');
                    }}
                    required
                  />
                </div>
                <div>
                  <label htmlFor="adj-reason">调账原因</label>
                  <input
                    id="adj-reason"
                    value={adjustReason}
                    onChange={(e) => {
                      setAdjustReason(e.target.value);
                      if (adjustError) setAdjustError('');
                    }}
                    placeholder="如：补偿渲染失败"
                    required
                  />
                </div>
                <div>
                  <label htmlFor="adj-idem">幂等键（可选，防重复提交）</label>
                  <input
                    id="adj-idem"
                    value={adjustIdemKey}
                    onChange={(e) => {
                      setAdjustIdemKey(e.target.value);
                      if (adjustError) setAdjustError('');
                    }}
                    placeholder="留空则由服务端自动生成"
                  />
                </div>
                <div style={{ display: 'flex', gap: 8, justifyContent: 'flex-end' }}>
                  <button
                    type="button"
                    className="dm-btn secondary"
                    disabled={adjusting}
                    onClick={() => {
                      setAdjustUser(null);
                      setAdjustError('');
                    }}
                  >
                    取消
                  </button>
                  <button type="submit" className="dm-btn" disabled={adjusting}>
                    {adjusting ? '提交中…' : '确认调账'}
                  </button>
                </div>
              </form>
            </div>
          </div>
        )}

        {/* 高危权限/状态/任务终止/订单退款二次确认弹窗（含审计理由输入） */}
        {confirmAction &&
          (() => {
            const isRefund = confirmAction.kind === 'refund_order';
            const isCancelJob = confirmAction.kind === 'cancel_job';
            const isRole = confirmAction.kind === 'role';
            const isStatus = confirmAction.kind === 'status';

            let actionTitle = '';
            let confirmBtnLabel = '';
            let impactText = '';
            let subtitle = '高危管理操作 · 请核对目标信息';

            if (isRole) {
              const isPromote = confirmAction.user.role !== 'admin';
              actionTitle = isPromote ? '确认设为管理员？' : '确认撤销管理员权限？';
              confirmBtnLabel = isPromote ? '确认设为管理员' : '确认撤销管理员';
              impactText = isPromote
                ? '授予管理员权限后，该用户将拥有全站管理后台访问权、无限积分与最高渲染优先级，并可管理其他用户与订单。'
                : '撤销管理员权限后，该用户将立即降为普通用户，失去管理后台访问权限与无限积分特权。';
            } else if (isStatus) {
              const isBan = confirmAction.user.status !== 'banned';
              actionTitle = isBan ? '确认封禁该用户？' : '确认解封该用户？';
              confirmBtnLabel = isBan ? '确认封禁' : '确认解封';
              impactText = isBan
                ? '封禁后该用户将被立即强制踢出全部在线会话，无法登录或发起新的渲染与支付请求。'
                : '解封后该用户将恢复正常登录与积分使用权限。';
            } else if (isCancelJob) {
              actionTitle = '确认强制终止该任务？';
              confirmBtnLabel = '确认强制终止';
              subtitle = '高危任务干预 · 将退还冻结积分/配额';
              impactText =
                '强制终止后，任务将立即置为已终止状态，系统会自动退还该任务已冻结的积分或会员免扣配额，并写入审计日志。';
            } else {
              actionTitle = '确认执行订单退款？';
              confirmBtnLabel = '确认退款';
              subtitle = '不可逆资金逆向操作 · 理由必填';
              impactText =
                '退款后订单状态将变更为「已退款」，并原子扣回对应未消耗积分（不会扣成负数）或撤销关联会员订阅，同时记录安全审计日志。';
            }

            return (
              <div
                className="modal-backdrop"
                role="dialog"
                aria-modal="true"
                aria-label={actionTitle}
                data-testid="admin-danger-confirm-modal"
                onClick={(e) => {
                  if (e.target === e.currentTarget && !confirmSubmitting) {
                    setConfirmAction(null);
                    setConfirmError('');
                    setConfirmReason('');
                  }
                }}
              >
                <div className="modal-card !max-w-[480px]">
                  <div className="modal-head">
                    <div className="flex items-center gap-2.5">
                      <span className="flex h-9 w-9 shrink-0 items-center justify-center rounded-xl border border-[#ef5350]/35 bg-[#ef5350]/15 text-[#ff8a87]">
                        <AlertTriangle className="h-4 w-4" />
                      </span>
                      <div>
                        <h2>{actionTitle}</h2>
                        <p className="mt-0.5 mb-0 text-xs text-white/55">{subtitle}</p>
                      </div>
                    </div>
                    <button
                      type="button"
                      className="modal-close"
                      disabled={confirmSubmitting}
                      onClick={() => {
                        setConfirmAction(null);
                        setConfirmError('');
                        setConfirmReason('');
                      }}
                      aria-label="关闭确认弹窗"
                    >
                      ×
                    </button>
                  </div>

                  <div className="ref-box" style={{ marginBottom: 12 }}>
                    {(isRole || isStatus) && (
                      <>
                        <div>
                          目标用户：
                          <strong>
                            {confirmAction.user.nickname || confirmAction.user.user_id}
                          </strong>
                          {confirmAction.user.email ? (
                            <>
                              {' '}
                              （<span className="mono">{confirmAction.user.email}</span>）
                            </>
                          ) : null}
                        </div>
                        <div className="field-help mono">
                          ID: {confirmAction.user.user_id} · 当前角色: {confirmAction.user.role} ·
                          当前状态: {confirmAction.user.status}
                        </div>
                      </>
                    )}
                    {isCancelJob && (
                      <>
                        <div>
                          目标任务：<strong className="mono">{confirmAction.job.job_id}</strong>
                        </div>
                        <div className="field-help mono">
                          用户: {confirmAction.job.user_id || '—'} · Match #
                          {confirmAction.job.match_id} · 状态: {statusText(confirmAction.job.status)}
                        </div>
                      </>
                    )}
                    {isRefund && (
                      <>
                        <div>
                          退款订单：
                          <strong className="mono">{confirmAction.order.order_no}</strong>（
                          {confirmAction.order.title}）
                        </div>
                        <div className="field-help mono">
                          用户: {confirmAction.order.user_id} · 金额:{' '}
                          {fmtYuan(confirmAction.order.amount_fen)}
                        </div>
                      </>
                    )}
                  </div>

                  <div className="rounded-xl border border-[#ef5350]/35 bg-[#ef5350]/10 px-3.5 py-2.5 text-xs leading-relaxed text-[#ffb3b1]">
                    {impactText}
                  </div>

                  <div className="mt-3">
                    <label
                      htmlFor="admin-danger-reason"
                      className="mb-1 block text-xs font-semibold text-white/80"
                    >
                      操作理由{isRefund ? '（必填）' : '（选填，提交后端审计留痕）'}
                    </label>
                    <input
                      id="admin-danger-reason"
                      data-testid="admin-danger-reason-input"
                      value={confirmReason}
                      disabled={confirmSubmitting}
                      maxLength={200}
                      onChange={(e) => {
                        setConfirmReason(e.target.value);
                        if (confirmError) setConfirmError('');
                      }}
                      placeholder={
                        isRefund
                          ? '请填写退款原因（如：用户误购积分包申请退款）'
                          : '可选填写操作原因，将记入安全审计日志'
                      }
                    />
                  </div>

                  {confirmError && (
                    <div className="notice error mt-3" role="alert" data-testid="admin-danger-error">
                      <span>{confirmError}</span>
                    </div>
                  )}

                  <div className="modal-foot">
                    <span className="hint">操作将写入安全审计日志</span>
                    <div className="flex items-center gap-2">
                      <button
                        type="button"
                        className="dm-btn secondary sm"
                        disabled={confirmSubmitting}
                        onClick={() => {
                          setConfirmAction(null);
                          setConfirmError('');
                          setConfirmReason('');
                        }}
                      >
                        取消
                      </button>
                      <button
                        type="button"
                        className="dm-btn sm"
                        disabled={confirmSubmitting}
                        data-testid="admin-danger-confirm-btn"
                        onClick={() => void handleConfirmDangerAction()}
                      >
                        {confirmSubmitting ? '提交中…' : confirmBtnLabel}
                      </button>
                    </div>
                  </div>
                </div>
              </div>
            );
          })()}
      </main>
    </div>
  );
}

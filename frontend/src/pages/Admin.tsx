import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  adjustAdminUserCredits,
  cancelAdminJob,
  createAdminPromos,
  featureAdminJob,
  getAdminAuditLogs,
  getAdminFunnel,
  getAdminJobs,
  getAdminMetricsSummary,
  getAdminOrders,
  getAdminOverview,
  getAdminPromos,
  getAdminUsers,
  refundAdminOrder,
  triggerAdminBackup,
  updateAdminPromo,
  updateAdminUserRole,
  updateAdminUserStatus,
} from '../api/admin';
import { ApiError } from '../api/client';
import { listTemplates } from '../api/jobs';
import { AdminAuditTab, AdminFunnelTab } from '../components/admin/AdminInsightsTabs';
import {
  AdminAdjustCreditsModal,
  AdminDangerConfirmModal,
} from '../components/admin/AdminModals';
import { AdminPromosTab } from '../components/admin/AdminPromosTab';
import {
  AdminJobsTab,
  AdminOrdersTab,
  AdminUsersTab,
} from '../components/admin/AdminTablesTabs';
import { AdminWorkersAndMetrics } from '../components/admin/AdminWorkersAndMetrics';
import {
  BUILTIN_TEMPLATE_NAMES,
  PAGE_SIZE,
  type AdminTab,
  type DangerConfirmAction,
} from '../components/admin/adminUtils';
import { useAuth } from '../context/AuthContext';
import type {
  AdminCreatePromoRequest,
  AdminJobItem,
  AdminMetricsSummary,
  AdminOverview,
  AdminUserItem,
  AuditLogEntry,
  FunnelReport,
  Order,
  PromoCodeItem,
} from '../types/api';
import { fmtYuan } from '../utils/format';

export function Admin() {
  const { auth, openAuthModal } = useAuth();
  const [tab, setTab] = useState<AdminTab>('jobs');

  // Overview + 24h 性能指标 + 模板名称映射
  const [overview, setOverview] = useState<AdminOverview | null>(null);
  const [overviewLoading, setOverviewLoading] = useState(true);
  const [metricsSummary, setMetricsSummary] = useState<AdminMetricsSummary | null>(null);
  const [backupRunning, setBackupRunning] = useState(false);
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

  // 活动码管理（按需加载 + 分页）
  const [promos, setPromos] = useState<PromoCodeItem[]>([]);
  const [promosTotal, setPromosTotal] = useState(0);
  const [promosLoaded, setPromosLoaded] = useState(false);
  const [promosLoading, setPromosLoading] = useState(false);
  const [promosPage, setPromosPage] = useState(0);
  const promosReqIdRef = useRef(0);
  const [featuringJobId, setFeaturingJobId] = useState('');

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
      // 可选拉取 24h 性能与热备摘要，降级静默处理以兼容旧后端/未 mock 环境
      getAdminMetricsSummary()
        .then((sum) => setMetricsSummary(sum))
        .catch(() => {
          /* best-effort */
        });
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

  const handleTriggerBackup = useCallback(async () => {
    setBackupRunning(true);
    try {
      const res = await triggerAdminBackup();
      setNotice(`SQLite 在线热备完成（${(res.size_bytes / 1024).toFixed(1)} KiB）`);
      setNoticeKind('ok');
      const sum = await getAdminMetricsSummary();
      setMetricsSummary(sum);
    } catch (e) {
      setNotice(`在线热备失败：${e instanceof Error ? e.message : '未知错误'}`);
      setNoticeKind('error');
    } finally {
      setBackupRunning(false);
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

  const loadPromos = useCallback(async (page: number) => {
    const reqId = ++promosReqIdRef.current;
    setPromosLoading(true);
    try {
      const res = await getAdminPromos({
        limit: PAGE_SIZE,
        offset: page * PAGE_SIZE,
      });
      if (reqId !== promosReqIdRef.current) return;
      setPromos(res.items || []);
      setPromosTotal(res.total ?? (res.items || []).length);
      setPromosLoaded(true);
    } catch (e) {
      if (reqId !== promosReqIdRef.current) return;
      if (e instanceof ApiError && (e.status === 401 || e.status === 403)) {
        setAuthError({ status: e.status, message: e.message });
      } else {
        setNotice(`加载活动码列表失败：${e instanceof Error ? e.message : '未知错误'}`);
        setNoticeKind('error');
      }
    } finally {
      if (reqId === promosReqIdRef.current) {
        setPromosLoading(false);
      }
    }
  }, []);

  const handleCreatePromos = useCallback(
    async (req: AdminCreatePromoRequest): Promise<PromoCodeItem[]> => {
      const res = await createAdminPromos(req);
      const items = Array.isArray(res.items) ? res.items : [];
      setNotice(`已成功生成 ${items.length} 个活动码`);
      setNoticeKind('ok');
      setPromosPage(0);
      await loadPromos(0);
      return items;
    },
    [loadPromos],
  );

  const handleTogglePromoStatus = useCallback(
    async (promo: PromoCodeItem) => {
      const nextStatus: 'active' | 'disabled' =
        promo.status === 'active' ? 'disabled' : 'active';
      try {
        await updateAdminPromo(promo.id, { status: nextStatus });
        setNotice(
          nextStatus === 'active'
            ? `已重新启用活动码 ${promo.code}`
            : `已停用活动码 ${promo.code}`,
        );
        setNoticeKind('ok');
        await loadPromos(promosPage);
      } catch (e) {
        setNotice(`更新活动码失败：${e instanceof Error ? e.message : '未知错误'}`);
        setNoticeKind('error');
      }
    },
    [loadPromos, promosPage],
  );

  const handleFeatureJob = useCallback(
    async (job: AdminJobItem, patch: { is_featured?: boolean; is_public?: boolean }) => {
      setFeaturingJobId(job.job_id);
      try {
        const res = await featureAdminJob(job.job_id, patch);
        setJobs((prev) =>
          prev.map((item) =>
            item.job_id === job.job_id
              ? { ...item, is_public: res.is_public, is_featured: res.is_featured }
              : item,
          ),
        );
        const msg =
          patch.is_public === false
            ? `已将任务 ${job.job_id} 从广场下架`
            : res.is_featured
              ? `已将任务 ${job.job_id} 设为广场精选`
              : `已取消任务 ${job.job_id} 的广场精选`;
        setNotice(msg);
        setNoticeKind('ok');
      } catch (e) {
        setNotice(`广场状态更新失败：${e instanceof Error ? e.message : '未知错误'}`);
        setNoticeKind('error');
      } finally {
        setFeaturingJobId('');
      }
    },
    [],
  );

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
    if (tab !== 'promos') return;
    void loadPromos(promosPage);
  }, [tab, promosPage, loadPromos, auth.authenticated, auth.user?.role]);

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
    else if (tab === 'promos') tasks.push(loadPromos(promosPage));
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
    loadPromos,
    promosPage,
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

        {/* Worker 健康观测与 24h 性能/热备面板 */}
        {overview && (
          <AdminWorkersAndMetrics
            overview={overview}
            workersList={workersList}
            metricsSummary={metricsSummary}
            backupRunning={backupRunning}
            onTriggerBackup={() => void handleTriggerBackup()}
          />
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
            className={`filter-tab${tab === 'promos' ? ' active' : ''}`}
            onClick={() => setTab('promos')}
          >
            活动码{promosLoaded ? ` (${promosTotal})` : ''}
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
          <AdminJobsTab
            jobs={jobs}
            jobsTotal={jobsTotal}
            jobsPage={jobsPage}
            jobsLoading={jobsLoading}
            jobStatusFilter={jobStatusFilter}
            templateNameMap={templateNameMap}
            featuringJobId={featuringJobId}
            onFilterChange={(nextStatus) => {
              setJobStatusFilter(nextStatus);
              setJobsPage(0);
            }}
            onPageChange={setJobsPage}
            onDangerAction={openDangerConfirm}
            onFeatureJob={handleFeatureJob}
          />
        ) : tab === 'orders' ? (
          <AdminOrdersTab
            orders={orders}
            ordersTotal={ordersTotal}
            ordersPage={ordersPage}
            ordersLoading={ordersLoading}
            orderStatusFilter={orderStatusFilter}
            onFilterChange={(nextStatus) => {
              setOrderStatusFilter(nextStatus);
              setOrdersPage(0);
            }}
            onPageChange={setOrdersPage}
            onDangerAction={openDangerConfirm}
          />
        ) : tab === 'users' ? (
          <AdminUsersTab
            users={users}
            usersTotal={usersTotal}
            usersPage={usersPage}
            usersLoading={usersLoading}
            userQuery={userQuery}
            currentUserId={auth.user?.user_id}
            onQueryChange={(q) => {
              setUserQuery(q);
              setUsersPage(0);
            }}
            onPageChange={setUsersPage}
            onOpenAdjust={(u) => {
              setAdjustUser(u);
              setAdjustDelta('50');
              setAdjustReason('');
              setAdjustIdemKey('');
              setAdjustError('');
            }}
            onDangerAction={openDangerConfirm}
          />
        ) : tab === 'promos' ? (
          <AdminPromosTab
            promos={promos}
            promosTotal={promosTotal}
            promosPage={promosPage}
            promosLoading={promosLoading}
            onPageChange={setPromosPage}
            onCreatePromos={handleCreatePromos}
            onTogglePromoStatus={handleTogglePromoStatus}
          />
        ) : tab === 'funnel' ? (
          <AdminFunnelTab
            funnel={funnel}
            funnelDays={funnelDays}
            funnelLoading={funnelLoading}
            funnelError={funnelError}
            maxFunnelActors={maxFunnelActors}
            sortedTemplates={sortedTemplates}
            templateNameMap={templateNameMap}
            onDaysChange={setFunnelDays}
            onRetry={() => void loadFunnel(funnelDays)}
          />
        ) : (
          <AdminAuditTab
            auditLogs={auditLogs}
            auditTotal={auditTotal}
            auditPage={auditPage}
            auditLoading={auditLoading}
            auditError={auditError}
            auditActionFilter={auditActionFilter}
            auditUserFilter={auditUserFilter}
            onActionFilterChange={(action) => {
              setAuditActionFilter(action);
              setAuditPage(0);
            }}
            onUserFilterChange={(uid) => {
              setAuditUserFilter(uid);
              setAuditPage(0);
            }}
            onPageChange={setAuditPage}
            onRefresh={() => void loadAuditLogs(auditActionFilter, debouncedAuditUserFilter, auditPage)}
          />
        )}

        {adjustUser && (
          <AdminAdjustCreditsModal
            adjustUser={adjustUser}
            adjustDelta={adjustDelta}
            adjustReason={adjustReason}
            adjustIdemKey={adjustIdemKey}
            adjusting={adjusting}
            adjustError={adjustError}
            onChangeDelta={(v) => {
              setAdjustDelta(v);
              if (adjustError) setAdjustError('');
            }}
            onChangeReason={(v) => {
              setAdjustReason(v);
              if (adjustError) setAdjustError('');
            }}
            onChangeIdemKey={(v) => {
              setAdjustIdemKey(v);
              if (adjustError) setAdjustError('');
            }}
            onClose={() => {
              setAdjustUser(null);
              setAdjustError('');
            }}
            onSubmit={(e) => void handleAdjustSubmit(e)}
          />
        )}

        {confirmAction && (
          <AdminDangerConfirmModal
            confirmAction={confirmAction}
            confirmReason={confirmReason}
            confirmError={confirmError}
            confirmSubmitting={confirmSubmitting}
            onChangeReason={(v) => {
              setConfirmReason(v);
              if (confirmError) setConfirmError('');
            }}
            onClose={() => {
              setConfirmAction(null);
              setConfirmError('');
              setConfirmReason('');
            }}
            onConfirm={() => void handleConfirmDangerAction()}
          />
        )}
      </main>
    </div>
  );
}

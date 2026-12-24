import type {
  AdminCreatePromoRequest,
  AdminCreditAdjustRequest,
  AdminCreditAdjustResult,
  AdminFeatureJobResponse,
  AdminJobCancelResult,
  AdminJobItem,
  AdminMetricsSummary,
  AdminOrderRefundResult,
  AdminOverview,
  AdminUpdatePromoRequest,
  AdminUserItem,
  AuditLogEntry,
  BackupStatus,
  FunnelReport,
  Order,
  PromoCodeItem,
} from '../types/api';
import { apiRequest } from './client';

export function getAdminOverview(): Promise<AdminOverview> {
  return apiRequest<AdminOverview>('/api/admin/overview');
}

export function getAdminJobs(params: {
  status?: string;
  user_id?: string;
  limit?: number;
  offset?: number;
} = {}): Promise<{ items: AdminJobItem[]; total: number }> {
  const sp = new URLSearchParams();
  if (params.status) sp.set('status', params.status);
  if (params.user_id) sp.set('user_id', params.user_id);
  sp.set('limit', String(params.limit ?? 50));
  sp.set('offset', String(params.offset ?? 0));
  return apiRequest<{ items: AdminJobItem[]; total: number }>(`/api/admin/jobs?${sp.toString()}`);
}

export function getAdminOrders(params: {
  status?: string;
  user_id?: string;
  limit?: number;
  offset?: number;
} = {}): Promise<{ items: Order[]; total: number }> {
  const sp = new URLSearchParams();
  if (params.status) sp.set('status', params.status);
  if (params.user_id) sp.set('user_id', params.user_id);
  sp.set('limit', String(params.limit ?? 50));
  sp.set('offset', String(params.offset ?? 0));
  return apiRequest<{ items: Order[]; total: number }>(`/api/admin/orders?${sp.toString()}`);
}

export function getAdminUsers(params: {
  q?: string;
  limit?: number;
  offset?: number;
} = {}): Promise<{ items: AdminUserItem[]; total: number }> {
  const sp = new URLSearchParams();
  if (params.q) sp.set('q', params.q);
  sp.set('limit', String(params.limit ?? 50));
  sp.set('offset', String(params.offset ?? 0));
  return apiRequest<{ items: AdminUserItem[]; total: number }>(`/api/admin/users?${sp.toString()}`);
}

export function adjustAdminUserCredits(
  userId: string,
  req: AdminCreditAdjustRequest,
): Promise<AdminCreditAdjustResult> {
  return apiRequest<AdminCreditAdjustResult>(
    `/api/admin/users/${encodeURIComponent(userId)}/credits`,
    {
      method: 'POST',
      body: JSON.stringify(req),
    },
  );
}

export function updateAdminUserStatus(
  userId: string,
  status: 'active' | 'banned',
  reason?: string,
): Promise<{ ok: boolean; user_id: string; status: string; revoked_sessions: number }> {
  const cleanReason = typeof reason === 'string' ? reason.trim() : '';
  const body = cleanReason ? { status, reason: cleanReason } : { status };
  return apiRequest<{ ok: boolean; user_id: string; status: string; revoked_sessions: number }>(
    `/api/admin/users/${encodeURIComponent(userId)}/status`,
    {
      method: 'PATCH',
      body: JSON.stringify(body),
    },
  );
}

export function updateAdminUserRole(
  userId: string,
  role: 'user' | 'admin',
  reason?: string,
): Promise<{ ok: boolean; user_id: string; role: string }> {
  const cleanReason = typeof reason === 'string' ? reason.trim() : '';
  const body = cleanReason ? { role, reason: cleanReason } : { role };
  return apiRequest<{ ok: boolean; user_id: string; role: string }>(
    `/api/admin/users/${encodeURIComponent(userId)}/role`,
    {
      method: 'PATCH',
      body: JSON.stringify(body),
    },
  );
}

export function refundAdminOrder(
  orderNo: string,
  reason: string,
): Promise<AdminOrderRefundResult> {
  return apiRequest<AdminOrderRefundResult>(
    `/api/admin/orders/${encodeURIComponent(orderNo)}/refund`,
    {
      method: 'POST',
      body: JSON.stringify({ reason: reason.trim() }),
    },
  );
}

export function cancelAdminJob(
  jobId: string,
  reason?: string,
): Promise<AdminJobCancelResult> {
  const cleanReason = typeof reason === 'string' ? reason.trim() : '';
  const body = cleanReason ? { reason: cleanReason } : {};
  return apiRequest<AdminJobCancelResult>(
    `/api/admin/jobs/${encodeURIComponent(jobId)}/cancel`,
    {
      method: 'POST',
      body: JSON.stringify(body),
    },
  );
}

export function getAdminFunnel(days = 7): Promise<FunnelReport> {
  const sp = new URLSearchParams();
  sp.set('days', String(days));
  return apiRequest<FunnelReport>(`/api/admin/funnel?${sp.toString()}`);
}

export function getAdminAuditLogs(params: {
  action?: string;
  user_id?: string;
  limit?: number;
  offset?: number;
} = {}): Promise<{ items: AuditLogEntry[]; total: number }> {
  const sp = new URLSearchParams();
  if (params.action) sp.set('action', params.action);
  if (params.user_id) sp.set('user_id', params.user_id);
  sp.set('limit', String(params.limit ?? 50));
  sp.set('offset', String(params.offset ?? 0));
  return apiRequest<{ items: AuditLogEntry[]; total: number }>(
    `/api/admin/audit-logs?${sp.toString()}`,
  );
}

export function getAdminMetricsSummary(): Promise<AdminMetricsSummary> {
  return apiRequest<AdminMetricsSummary>('/api/admin/metrics/summary');
}

export function triggerAdminBackup(): Promise<{
  ok: boolean;
  local_path: string;
  s3_key?: string;
  size_bytes: number;
  pruned_files: number;
  duration_ms: number;
  status: BackupStatus;
}> {
  return apiRequest('/api/admin/backup', { method: 'POST' });
}

export function getAdminPromos(params: {
  limit?: number;
  offset?: number;
} = {}): Promise<{ items: PromoCodeItem[]; total: number }> {
  const sp = new URLSearchParams();
  sp.set('limit', String(params.limit ?? 50));
  sp.set('offset', String(params.offset ?? 0));
  return apiRequest<{ items: PromoCodeItem[]; total: number }>(
    `/api/admin/promos?${sp.toString()}`,
  );
}

export function createAdminPromos(
  req: AdminCreatePromoRequest,
): Promise<{ items: PromoCodeItem[] }> {
  return apiRequest<{ items: PromoCodeItem[] }>('/api/admin/promos', {
    method: 'POST',
    body: JSON.stringify(req),
  });
}

export function updateAdminPromo(
  id: number,
  req: AdminUpdatePromoRequest,
): Promise<{ ok: boolean; promo: PromoCodeItem }> {
  return apiRequest<{ ok: boolean; promo: PromoCodeItem }>(
    `/api/admin/promos/${encodeURIComponent(String(id))}`,
    {
      method: 'PATCH',
      body: JSON.stringify(req),
    },
  );
}

export function featureAdminJob(
  jobId: string,
  req: { is_featured?: boolean; is_public?: boolean; reason?: string },
): Promise<AdminFeatureJobResponse> {
  return apiRequest<AdminFeatureJobResponse>(
    `/api/admin/jobs/${encodeURIComponent(jobId)}/feature`,
    {
      method: 'PATCH',
      body: JSON.stringify(req),
    },
  );
}

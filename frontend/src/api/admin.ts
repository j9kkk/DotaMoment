import type {
  AdminCreditAdjustRequest,
  AdminCreditAdjustResult,
  AdminJobItem,
  AdminOverview,
  AdminUserItem,
  FunnelReport,
  Order,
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

export function getAdminFunnel(days = 7): Promise<FunnelReport> {
  const sp = new URLSearchParams();
  sp.set('days', String(days));
  return apiRequest<FunnelReport>(`/api/admin/funnel?${sp.toString()}`);
}

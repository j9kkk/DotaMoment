import type {
  BillingBalanceResponse,
  BillingPlansResponse,
  CreateJobRequest,
  CreateJobResponse,
  CreateOrderRequest,
  CreateOrderResponse,
  EstimateRequest,
  Job,
  LedgerResponse,
  OrderDetailResponse,
  OrderListResponse,
  PolicyDecision,
  RecentMatch,
  RecentMatchesResult,
  SandboxPayResponse,
  SubscribeJobRequest,
  SubscribeJobResponse,
  TemplatesResponse,
} from '../types/api';
import { getHeader, request, requestWithMeta } from './request';
import { getDefaultAdapter, type WxAdapter } from './wx_adapter';

export function listTemplates(adapter: WxAdapter = getDefaultAdapter()): Promise<TemplatesResponse> {
  return request<TemplatesResponse>('/api/templates', {}, adapter);
}

export async function getRecentMatches(
  steam32Id: number,
  adapter: WxAdapter = getDefaultAdapter(),
): Promise<RecentMatchesResult> {
  const { data, headers } = await requestWithMeta<RecentMatch[]>(
    `/api/players/${encodeURIComponent(String(steam32Id))}/recent-matches`,
    {},
    adapter,
  );

  let playerName = '';
  const rawName = getHeader(headers, 'X-Player-Name');
  if (rawName) {
    try {
      playerName = decodeURIComponent(rawName.replace(/\+/g, ' '));
    } catch {
      playerName = rawName;
    }
  }

  return {
    matches: Array.isArray(data) ? data : [],
    playerName,
    historyUnavailable: getHeader(headers, 'X-Player-History-Unavailable') === 'true',
    cacheStale: getHeader(headers, 'X-Cache-Stale') === 'true',
  };
}

export function refreshPlayer(
  steam32Id: number,
  adapter: WxAdapter = getDefaultAdapter(),
): Promise<{ ok: boolean; steam32_id: number }> {
  return request<{ ok: boolean; steam32_id: number }>(
    `/api/players/${encodeURIComponent(String(steam32Id))}/refresh`,
    { method: 'POST' },
    adapter,
  );
}

export function estimateJobCost(
  req: EstimateRequest,
  adapter: WxAdapter = getDefaultAdapter(),
): Promise<PolicyDecision> {
  return request<PolicyDecision>(
    '/api/billing/estimate',
    { method: 'POST', data: req },
    adapter,
  );
}

export function createJob(
  req: CreateJobRequest,
  adapter: WxAdapter = getDefaultAdapter(),
): Promise<CreateJobResponse> {
  return request<CreateJobResponse>(
    '/api/jobs',
    { method: 'POST', data: req },
    adapter,
  );
}

export function listJobs(
  limit = 20,
  adapter: WxAdapter = getDefaultAdapter(),
): Promise<Job[]> {
  return request<Job[]>(
    `/api/jobs?limit=${encodeURIComponent(String(limit))}`,
    {},
    adapter,
  );
}

export function getJob(
  jobId: string,
  shareToken?: string,
  adapter: WxAdapter = getDefaultAdapter(),
): Promise<Job> {
  const query = shareToken ? `?t=${encodeURIComponent(shareToken)}` : '';
  return request<Job>(
    `/api/jobs/${encodeURIComponent(jobId)}${query}`,
    {},
    adapter,
  );
}

export function deleteJob(
  jobId: string,
  adapter: WxAdapter = getDefaultAdapter(),
): Promise<{ ok?: boolean }> {
  return request<{ ok?: boolean }>(
    `/api/jobs/${encodeURIComponent(jobId)}`,
    { method: 'DELETE' },
    adapter,
  );
}

export function subscribeJob(
  jobId: string,
  req: SubscribeJobRequest = {},
  adapter: WxAdapter = getDefaultAdapter(),
): Promise<SubscribeJobResponse> {
  return request<SubscribeJobResponse>(
    `/api/jobs/${encodeURIComponent(jobId)}/subscribe`,
    { method: 'POST', data: req },
    adapter,
  );
}

export function getBillingPlans(
  adapter: WxAdapter = getDefaultAdapter(),
): Promise<BillingPlansResponse> {
  return request<BillingPlansResponse>('/api/billing/plans', {}, adapter);
}

export function getBillingBalance(
  adapter: WxAdapter = getDefaultAdapter(),
): Promise<BillingBalanceResponse> {
  return request<BillingBalanceResponse>('/api/billing/balance', {}, adapter);
}

export function getBillingLedger(
  limit = 30,
  offset = 0,
  adapter: WxAdapter = getDefaultAdapter(),
): Promise<LedgerResponse> {
  return request<LedgerResponse>(
    `/api/billing/ledger?limit=${encodeURIComponent(String(limit))}&offset=${encodeURIComponent(String(offset))}`,
    {},
    adapter,
  );
}

export function createOrder(
  req: CreateOrderRequest,
  adapter: WxAdapter = getDefaultAdapter(),
): Promise<CreateOrderResponse> {
  return request<CreateOrderResponse>(
    '/api/billing/orders',
    { method: 'POST', data: req },
    adapter,
  );
}

export function listOrders(
  limit = 20,
  offset = 0,
  adapter: WxAdapter = getDefaultAdapter(),
): Promise<OrderListResponse> {
  return request<OrderListResponse>(
    `/api/billing/orders?limit=${encodeURIComponent(String(limit))}&offset=${encodeURIComponent(String(offset))}`,
    {},
    adapter,
  );
}

export function getOrder(
  orderNo: string,
  sync = false,
  adapter: WxAdapter = getDefaultAdapter(),
): Promise<OrderDetailResponse> {
  const qs = sync ? '?sync=1' : '';
  return request<OrderDetailResponse>(
    `/api/billing/orders/${encodeURIComponent(orderNo)}${qs}`,
    {},
    adapter,
  );
}

export function sandboxPayOrder(
  orderNo: string,
  adapter: WxAdapter = getDefaultAdapter(),
): Promise<SandboxPayResponse> {
  return request<SandboxPayResponse>(
    `/api/billing/sandbox/pay/${encodeURIComponent(orderNo)}`,
    { method: 'POST' },
    adapter,
  );
}

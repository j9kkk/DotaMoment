import type {
  BatchCreateJobRequest,
  BatchCreateJobResponse,
  BatchEstimateRequest,
  BatchEstimateResponse,
  BillingBalanceResponse,
  BillingPlansResponse,
  CancelJobResponse,
  CancelOrderResponse,
  CreateJobRequest,
  CreateJobResponse,
  CreateOrderRequest,
  CreateOrderResponse,
  CreatePresetRequest,
  CreatorPreset,
  CreatorRecapResponse,
  EstimateRequest,
  Job,
  LedgerResponse,
  OrderDetailResponse,
  OrderListResponse,
  PolicyDecision,
  PresetsListResponse,
  PreviewRequest,
  PreviewResponse,
  PreviewStatusResponse,
  PublishJobResponse,
  PublishKitResponse,
  QueueEstimate,
  RecentMatch,
  RecentMatchesResult,
  RecordShowcaseViewResponse,
  RedeemPromoResponse,
  SandboxPayResponse,
  ShowcaseListParams,
  ShowcaseListResponse,
  SubscribeJobRequest,
  SubscribeJobResponse,
  TemplatesResponse,
  ToggleShowcaseLikeResponse,
  UpdateWatchRequest,
  WatchAlertsResponse,
  WatchCheckNowResponse,
  WatchStatusResponse,
  WatchUpdateResponse,
} from '../types/api';
import { getHeader, request, requestWithMeta } from './request';
import { getDefaultAdapter, type WxAdapter } from './wx_adapter';

export interface BgmAssetItem {
  id: string;
  name: string;
  genre?: string;
  mood?: string;
  bpm?: number;
  duration_sec?: number;
  file?: string;
  beats_file?: string;
  license?: string;
  author?: string;
  source?: string;
  preview_url?: string;
}

export function listTemplates(adapter: WxAdapter = getDefaultAdapter()): Promise<TemplatesResponse> {
  return request<TemplatesResponse>('/api/templates', {}, adapter);
}

export function listBgmAssets(
  adapter: WxAdapter = getDefaultAdapter(),
): Promise<{ items: BgmAssetItem[] }> {
  return request<{ items: BgmAssetItem[] }>('/api/assets/bgm', {}, adapter);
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

export function cancelJob(
  jobId: string,
  adapter: WxAdapter = getDefaultAdapter(),
): Promise<CancelJobResponse> {
  return request<CancelJobResponse>(
    `/api/jobs/${encodeURIComponent(jobId)}/cancel`,
    { method: 'POST' },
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

export function cancelOrder(
  orderNo: string,
  adapter: WxAdapter = getDefaultAdapter(),
): Promise<CancelOrderResponse> {
  return request<CancelOrderResponse>(
    `/api/billing/orders/${encodeURIComponent(orderNo)}/cancel`,
    { method: 'POST' },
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

// ==================== Phase 4 (v0.4) 创作者套件与赛后监测 API ====================

export function previewMatch(
  matchId: number,
  req: PreviewRequest,
  adapter: WxAdapter = getDefaultAdapter(),
): Promise<PreviewResponse> {
  return request<PreviewResponse>(
    `/api/matches/${encodeURIComponent(String(matchId))}/preview`,
    { method: 'POST', data: req },
    adapter,
  );
}

export function getPreviewStatus(
  matchId: number,
  steam32Id: number,
  adapter: WxAdapter = getDefaultAdapter(),
): Promise<PreviewStatusResponse> {
  return request<PreviewStatusResponse>(
    `/api/matches/${encodeURIComponent(String(matchId))}/preview/status?steam32_id=${encodeURIComponent(String(steam32Id))}`,
    {},
    adapter,
  );
}

export function getQueueStatus(
  templateId?: string,
  adapter: WxAdapter = getDefaultAdapter(),
): Promise<QueueEstimate> {
  const qs = templateId ? `?template_id=${encodeURIComponent(templateId)}` : '';
  return request<QueueEstimate>(`/api/queue/status${qs}`, {}, adapter);
}

export function estimateBatchJobs(
  req: BatchEstimateRequest,
  adapter: WxAdapter = getDefaultAdapter(),
): Promise<BatchEstimateResponse> {
  return request<BatchEstimateResponse>(
    '/api/jobs/batch/estimate',
    { method: 'POST', data: req },
    adapter,
  );
}

export function createBatchJobs(
  req: BatchCreateJobRequest,
  adapter: WxAdapter = getDefaultAdapter(),
): Promise<BatchCreateJobResponse> {
  return request<BatchCreateJobResponse>(
    '/api/jobs/batch',
    { method: 'POST', data: req },
    adapter,
  );
}

export function listPresets(
  adapter: WxAdapter = getDefaultAdapter(),
): Promise<PresetsListResponse> {
  return request<PresetsListResponse>('/api/me/presets', {}, adapter);
}

export function createPreset(
  req: CreatePresetRequest,
  adapter: WxAdapter = getDefaultAdapter(),
): Promise<CreatorPreset> {
  return request<CreatorPreset>('/api/me/presets', { method: 'POST', data: req }, adapter);
}

export function deletePreset(
  presetId: string,
  adapter: WxAdapter = getDefaultAdapter(),
): Promise<{ ok: boolean; preset_id: string }> {
  return request<{ ok: boolean; preset_id: string }>(
    `/api/me/presets/${encodeURIComponent(presetId)}`,
    { method: 'DELETE' },
    adapter,
  );
}

export function getPublishKit(
  jobId: string,
  shareToken?: string,
  adapter: WxAdapter = getDefaultAdapter(),
): Promise<PublishKitResponse> {
  const query = shareToken ? `?t=${encodeURIComponent(shareToken)}` : '';
  return request<PublishKitResponse>(
    `/api/jobs/${encodeURIComponent(jobId)}/publish-kit${query}`,
    {},
    adapter,
  );
}

export function getWatchConfig(
  adapter: WxAdapter = getDefaultAdapter(),
): Promise<WatchStatusResponse> {
  return request<WatchStatusResponse>('/api/me/watch', {}, adapter);
}

export function updateWatchConfig(
  req: UpdateWatchRequest,
  adapter: WxAdapter = getDefaultAdapter(),
): Promise<WatchUpdateResponse> {
  return request<WatchUpdateResponse>('/api/me/watch', { method: 'PUT', data: req }, adapter);
}

export const saveWatchConfig = updateWatchConfig;

export function listWatchAlerts(
  status: 'unread' | 'all' = 'unread',
  limit = 20,
  adapter: WxAdapter = getDefaultAdapter(),
): Promise<WatchAlertsResponse> {
  return request<WatchAlertsResponse>(
    `/api/me/watch/alerts?status=${encodeURIComponent(status)}&limit=${encodeURIComponent(String(limit))}`,
    {},
    adapter,
  );
}

export function dismissWatchAlert(
  alertId: number,
  adapter: WxAdapter = getDefaultAdapter(),
): Promise<{ ok: boolean; alert_id: number }> {
  return request<{ ok: boolean; alert_id: number }>(
    `/api/me/watch/alerts/${encodeURIComponent(String(alertId))}/dismiss`,
    { method: 'POST' },
    adapter,
  );
}

export function checkWatchNow(
  adapter: WxAdapter = getDefaultAdapter(),
): Promise<WatchCheckNowResponse> {
  return request<WatchCheckNowResponse>('/api/me/watch/check-now', { method: 'POST' }, adapter);
}

// ==================== Stage A (v0.7-growth) 福利码、公开广场与高光生涯 API ====================

export function redeemPromoCode(
  code: string,
  adapter: WxAdapter = getDefaultAdapter(),
): Promise<RedeemPromoResponse> {
  return request<RedeemPromoResponse>(
    '/api/promo/redeem',
    {
      method: 'POST',
      data: { code: String(code || '').trim().toUpperCase() },
    },
    adapter,
  );
}

export function publishJobToShowcase(
  jobId: string,
  isPublic: boolean,
  adapter: WxAdapter = getDefaultAdapter(),
): Promise<PublishJobResponse> {
  return request<PublishJobResponse>(
    `/api/jobs/${encodeURIComponent(jobId)}/publish`,
    {
      method: 'PATCH',
      data: { is_public: Boolean(isPublic) },
    },
    adapter,
  );
}

export function listShowcase(
  params: ShowcaseListParams = {},
  adapter: WxAdapter = getDefaultAdapter(),
): Promise<ShowcaseListResponse> {
  const sort = params.sort || 'featured';
  const limit = params.limit ?? 20;
  const offset = params.offset ?? 0;
  const qsParts: string[] = [`sort=${encodeURIComponent(sort)}`];
  if (params.aspect !== undefined) {
    qsParts.push(`aspect=${encodeURIComponent(params.aspect)}`);
  } else {
    qsParts.push('aspect=');
  }
  if (params.hero) {
    qsParts.push(`hero=${encodeURIComponent(params.hero)}`);
  }
  qsParts.push(`limit=${encodeURIComponent(String(limit))}`);
  qsParts.push(`offset=${encodeURIComponent(String(offset))}`);
  return request<ShowcaseListResponse>(`/api/showcase?${qsParts.join('&')}`, {}, adapter);
}

export function toggleShowcaseLike(
  jobId: string,
  like?: boolean,
  shareTokenOrAdapter?: string | WxAdapter,
  adapterArg?: WxAdapter,
): Promise<ToggleShowcaseLikeResponse> {
  const shareToken = typeof shareTokenOrAdapter === 'string' ? shareTokenOrAdapter.trim() : '';
  const adapter =
    typeof shareTokenOrAdapter === 'object' && shareTokenOrAdapter
      ? shareTokenOrAdapter
      : (adapterArg ?? getDefaultAdapter());
  const query = shareToken ? `?t=${encodeURIComponent(shareToken)}` : '';
  const data = typeof like === 'boolean' ? { like } : {};
  return request<ToggleShowcaseLikeResponse>(
    `/api/showcase/${encodeURIComponent(jobId)}/like${query}`,
    {
      method: 'POST',
      data,
    },
    adapter,
  );
}

export function recordShowcaseView(
  jobId: string,
  shareTokenOrAdapter?: string | WxAdapter,
  adapterArg?: WxAdapter,
): Promise<RecordShowcaseViewResponse> {
  const shareToken = typeof shareTokenOrAdapter === 'string' ? shareTokenOrAdapter.trim() : '';
  const adapter =
    typeof shareTokenOrAdapter === 'object' && shareTokenOrAdapter
      ? shareTokenOrAdapter
      : (adapterArg ?? getDefaultAdapter());
  const query = shareToken ? `?t=${encodeURIComponent(shareToken)}` : '';
  return request<RecordShowcaseViewResponse>(
    `/api/showcase/${encodeURIComponent(jobId)}/view${query}`,
    {
      method: 'POST',
      data: {},
    },
    adapter,
  );
}

export function getCreatorRecap(
  days = 30,
  adapter: WxAdapter = getDefaultAdapter(),
): Promise<CreatorRecapResponse> {
  return request<CreatorRecapResponse>(
    `/api/me/recap?days=${encodeURIComponent(String(days))}`,
    {},
    adapter,
  );
}

import type {
  BatchCreateJobRequest,
  BatchCreateJobResponse,
  BatchEstimateRequest,
  BatchEstimateResponse,
  CreatePresetRequest,
  CreatorPreset,
  CreatorRecapResponse,
  PresetsListResponse,
  PreviewRequest,
  PreviewResponse,
  PreviewStatusResponse,
  PublishKitResponse,
  UpdateWatchRequest,
  WatchAlertsResponse,
  WatchCheckNowResponse,
  WatchStatusResponse,
  WatchUpdateResponse,
} from '../types/api';
import { apiRequest } from './client';

export function previewMatch(
  matchId: number,
  req: PreviewRequest,
  signal?: AbortSignal,
): Promise<PreviewResponse> {
  return apiRequest<PreviewResponse>(
    `/api/matches/${encodeURIComponent(String(matchId))}/preview`,
    {
      method: 'POST',
      body: JSON.stringify(req),
      signal,
    },
  );
}

export function getPreviewStatus(
  matchId: number,
  steam32Id: number,
  signal?: AbortSignal,
): Promise<PreviewStatusResponse> {
  return apiRequest<PreviewStatusResponse>(
    `/api/matches/${encodeURIComponent(String(matchId))}/preview/status?steam32_id=${encodeURIComponent(String(steam32Id))}`,
    { signal },
  );
}

export function estimateBatchJobs(
  req: BatchEstimateRequest,
  signal?: AbortSignal,
): Promise<BatchEstimateResponse> {
  return apiRequest<BatchEstimateResponse>('/api/jobs/batch/estimate', {
    method: 'POST',
    body: JSON.stringify(req),
    signal,
  });
}

export function createBatchJobs(req: BatchCreateJobRequest): Promise<BatchCreateJobResponse> {
  return apiRequest<BatchCreateJobResponse>('/api/jobs/batch', {
    method: 'POST',
    body: JSON.stringify(req),
  });
}

export function listPresets(): Promise<PresetsListResponse> {
  return apiRequest<PresetsListResponse>('/api/me/presets');
}

export function createPreset(req: CreatePresetRequest): Promise<CreatorPreset> {
  return apiRequest<CreatorPreset>('/api/me/presets', {
    method: 'POST',
    body: JSON.stringify(req),
  });
}

export function deletePreset(presetId: string): Promise<{ ok: boolean; preset_id: string }> {
  return apiRequest<{ ok: boolean; preset_id: string }>(
    `/api/me/presets/${encodeURIComponent(presetId)}`,
    { method: 'DELETE' },
  );
}

export function getPublishKit(jobId: string, shareToken?: string): Promise<PublishKitResponse> {
  const query = shareToken ? `?t=${encodeURIComponent(shareToken)}` : '';
  return apiRequest<PublishKitResponse>(
    `/api/jobs/${encodeURIComponent(jobId)}/publish-kit${query}`,
  );
}

export function buildCoverURL(jobId: string, shareToken?: string): string {
  const query = shareToken ? `?t=${encodeURIComponent(shareToken)}` : '';
  return `/api/jobs/${encodeURIComponent(jobId)}/cover${query}`;
}

export function buildJianYingDraftURL(
  jobId: string,
  mode: 'full' | 'meta' = 'full',
  baseDraftURL?: string,
): string {
  const base =
    baseDraftURL && baseDraftURL.trim()
      ? baseDraftURL.trim().split('?')[0]
      : `/api/jobs/${encodeURIComponent(jobId)}/jianying-draft`;
  return `${base}?mode=${encodeURIComponent(mode)}`;
}

export function getWatchStatus(): Promise<WatchStatusResponse> {
  return apiRequest<WatchStatusResponse>('/api/me/watch');
}

export function updateWatchConfig(req: UpdateWatchRequest): Promise<WatchUpdateResponse> {
  return apiRequest<WatchUpdateResponse>('/api/me/watch', {
    method: 'PUT',
    body: JSON.stringify(req),
  });
}

export function listWatchAlerts(
  status: 'unread' | 'all' = 'unread',
  limit = 20,
): Promise<WatchAlertsResponse> {
  return apiRequest<WatchAlertsResponse>(
    `/api/me/watch/alerts?status=${encodeURIComponent(status)}&limit=${encodeURIComponent(String(limit))}`,
  );
}

export function dismissWatchAlert(
  alertId: number,
): Promise<{ ok: boolean; alert_id: number }> {
  return apiRequest<{ ok: boolean; alert_id: number }>(
    `/api/me/watch/alerts/${encodeURIComponent(String(alertId))}/dismiss`,
    { method: 'POST' },
  );
}

export function checkWatchNow(): Promise<WatchCheckNowResponse> {
  return apiRequest<WatchCheckNowResponse>('/api/me/watch/check-now', {
    method: 'POST',
  });
}

export function getCreatorRecap(days = 30): Promise<CreatorRecapResponse> {
  return apiRequest<CreatorRecapResponse>(
    `/api/me/recap?days=${encodeURIComponent(String(days))}`,
  );
}

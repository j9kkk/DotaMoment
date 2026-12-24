import type {
  CreateJobRequest,
  CreateJobResponse,
  Job,
  QueueEstimate,
  RecentMatch,
  RecentMatchesResult,
  TemplatesResponse,
} from '../types/api';
import { apiRequest, apiRequestWithResponse } from './client';

export function getQueueStatus(templateId?: string): Promise<QueueEstimate> {
  const query = templateId ? `?template_id=${encodeURIComponent(templateId)}` : '';
  return apiRequest<QueueEstimate>(`/api/queue/status${query}`);
}

export function listTemplates(): Promise<TemplatesResponse> {
  return apiRequest<TemplatesResponse>('/api/templates');
}

export async function getRecentMatches(steam32Id: number): Promise<RecentMatchesResult> {
  const { data, response } = await apiRequestWithResponse<RecentMatch[]>(
    `/api/players/${encodeURIComponent(String(steam32Id))}/recent-matches`,
  );

  let playerName = '';
  const rawName = response.headers.get('X-Player-Name') || '';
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
    historyUnavailable: response.headers.get('X-Player-History-Unavailable') === 'true',
    cacheStale: response.headers.get('X-Cache-Stale') === 'true',
  };
}

export function refreshPlayer(steam32Id: number): Promise<{ ok: boolean; steam32_id: number }> {
  return apiRequest<{ ok: boolean; steam32_id: number }>(
    `/api/players/${encodeURIComponent(String(steam32Id))}/refresh`,
    { method: 'POST' },
  );
}

export function createJob(req: CreateJobRequest): Promise<CreateJobResponse> {
  return apiRequest<CreateJobResponse>('/api/jobs', {
    method: 'POST',
    body: JSON.stringify(req),
  });
}

export function listJobs(limit = 20): Promise<Job[]> {
  return apiRequest<Job[]>(`/api/jobs?limit=${encodeURIComponent(String(limit))}`);
}

export function getJob(jobId: string, shareToken?: string): Promise<Job> {
  const query = shareToken ? `?t=${encodeURIComponent(shareToken)}` : '';
  return apiRequest<Job>(`/api/jobs/${encodeURIComponent(jobId)}${query}`);
}

export function deleteJob(jobId: string): Promise<{ ok?: boolean }> {
  return apiRequest<{ ok?: boolean }>(`/api/jobs/${encodeURIComponent(jobId)}`, {
    method: 'DELETE',
  });
}

export function cancelJob(
  jobId: string,
): Promise<{ ok: boolean; job_id: string; status: string; billing_state?: string; refunded?: boolean; job?: Job }> {
  return apiRequest(`/api/jobs/${encodeURIComponent(jobId)}/cancel`, {
    method: 'POST',
  });
}

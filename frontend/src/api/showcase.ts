import type {
  PublishJobResponse,
  ShowcaseLikeResponse,
  ShowcaseListResponse,
  ShowcaseSort,
  ShowcaseViewResponse,
} from '../types/api';
import { apiRequest } from './client';

export function listShowcase(params: {
  sort?: ShowcaseSort;
  aspect?: string;
  hero?: string;
  limit?: number;
  offset?: number;
} = {}): Promise<ShowcaseListResponse> {
  const sp = new URLSearchParams();
  if (params.sort) sp.set('sort', params.sort);
  if (params.aspect) sp.set('aspect', params.aspect);
  if (params.hero) sp.set('hero', params.hero);
  sp.set('limit', String(params.limit ?? 20));
  sp.set('offset', String(params.offset ?? 0));
  return apiRequest<ShowcaseListResponse>(`/api/showcase?${sp.toString()}`);
}

export function toggleShowcaseLike(
  jobId: string,
  like?: boolean,
): Promise<ShowcaseLikeResponse> {
  const body = typeof like === 'boolean' ? { like } : {};
  return apiRequest<ShowcaseLikeResponse>(
    `/api/showcase/${encodeURIComponent(jobId)}/like`,
    {
      method: 'POST',
      body: JSON.stringify(body),
    },
  );
}

export function recordShowcaseView(jobId: string): Promise<ShowcaseViewResponse> {
  return apiRequest<ShowcaseViewResponse>(
    `/api/showcase/${encodeURIComponent(jobId)}/view`,
    {
      method: 'POST',
      body: JSON.stringify({}),
    },
  );
}

export function publishJobToShowcase(
  jobId: string,
  isPublic: boolean,
): Promise<PublishJobResponse> {
  return apiRequest<PublishJobResponse>(
    `/api/jobs/${encodeURIComponent(jobId)}/publish`,
    {
      method: 'PATCH',
      body: JSON.stringify({ is_public: isPublic }),
    },
  );
}

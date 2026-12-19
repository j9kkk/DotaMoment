import type { APIErrorPayload, PolicyDecision } from '../types/api';

export class ApiError extends Error {
  readonly status: number;
  readonly code?: string;
  readonly requiredCredits?: number;
  readonly availableCredits?: number;
  readonly decision?: PolicyDecision;

  constructor(status: number, payload: Partial<APIErrorPayload> & { error?: string }) {
    super(payload.error || `HTTP ${status}`);
    this.name = 'ApiError';
    this.status = status;
    this.code = payload.code;
    this.requiredCredits = payload.required_credits;
    this.availableCredits = payload.available_credits;
    this.decision = payload.decision;
  }
}

export async function apiRequest<T>(
  url: string,
  init: RequestInit = {},
): Promise<T> {
  const headers = new Headers(init.headers);
  if (init.body && !headers.has('Content-Type')) {
    headers.set('Content-Type', 'application/json');
  }

  const resp = await fetch(url, {
    credentials: 'include',
    cache: 'no-store',
    ...init,
    headers,
  });

  const text = await resp.text();
  let data: unknown = undefined;
  if (text) {
    try {
      data = JSON.parse(text);
    } catch {
      data = { error: text };
    }
  }

  if (!resp.ok) {
    const payload = (data && typeof data === 'object' ? data : {}) as Partial<APIErrorPayload>;
    throw new ApiError(resp.status, payload);
  }

  return data as T;
}

export async function apiRequestWithResponse<T>(
  url: string,
  init: RequestInit = {},
): Promise<{ data: T; response: Response }> {
  const headers = new Headers(init.headers);
  if (init.body && !headers.has('Content-Type')) {
    headers.set('Content-Type', 'application/json');
  }

  const response = await fetch(url, {
    credentials: 'include',
    cache: 'no-store',
    ...init,
    headers,
  });

  const text = await response.text();
  let data: unknown = undefined;
  if (text) {
    try {
      data = JSON.parse(text);
    } catch {
      data = { error: text };
    }
  }

  if (!response.ok) {
    const payload = (data && typeof data === 'object' ? data : {}) as Partial<APIErrorPayload>;
    throw new ApiError(response.status, payload);
  }

  return { data: data as T, response };
}

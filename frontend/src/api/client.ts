import type { APIErrorPayload, PolicyDecision } from '../types/api';

export const SESSION_SOURCE_KEY = 'dm_utm_source';

let onUnauthorizedHandler: (() => void) | null = null;

export function setOnUnauthorizedHandler(fn: (() => void) | null): void {
  onUnauthorizedHandler = fn;
}

export function setTrafficSource(rawSource: string): void {
  const clean = String(rawSource || '')
    .trim()
    .toLowerCase()
    .replace(/[^a-z0-9_-]/g, '')
    .slice(0, 32);
  if (!clean) return;
  try {
    window.sessionStorage.setItem(SESSION_SOURCE_KEY, clean);
  } catch {
    // ignore storage errors
  }
}

export function getTrafficSource(): string {
  try {
    return (window.sessionStorage.getItem(SESSION_SOURCE_KEY) || '').trim();
  } catch {
    return '';
  }
}

export function clearTrafficSource(): void {
  try {
    window.sessionStorage.removeItem(SESSION_SOURCE_KEY);
  } catch {
    // ignore storage errors
  }
}

function isAuthMeEndpoint(url: string): boolean {
  const path = url.split('?')[0];
  return path === '/api/auth/me';
}

function isJobSubmitEndpoint(url: string, method: string): boolean {
  if (method.toUpperCase() !== 'POST') return false;
  const path = url.split('?')[0];
  return path === '/api/jobs' || path === '/api/jobs/batch';
}

function buildHeaders(url: string, init: RequestInit): Headers {
  const headers = new Headers(init.headers);
  if (init.body && !headers.has('Content-Type')) {
    headers.set('Content-Type', 'application/json');
  }
  const method = init.method || 'GET';
  if (isJobSubmitEndpoint(url, method) && !headers.has('X-DM-Source')) {
    const src = getTrafficSource();
    if (src) {
      headers.set('X-DM-Source', src);
    }
  }
  return headers;
}

function notifyUnauthorizedIfNeeded(url: string, status: number): void {
  if (status === 401 && onUnauthorizedHandler && !isAuthMeEndpoint(url)) {
    try {
      onUnauthorizedHandler();
    } catch {
      // ignore handler errors
    }
  }
}

export class ApiError extends Error {
  readonly status: number;
  readonly code?: string;
  readonly retryAfterSec?: number;
  readonly requiredCredits?: number;
  readonly availableCredits?: number;
  readonly decision?: PolicyDecision;

  constructor(status: number, payload: Partial<APIErrorPayload> & { error?: string }) {
    super(payload.error || `HTTP ${status}`);
    this.name = 'ApiError';
    this.status = status;
    this.code = payload.code;
    this.retryAfterSec =
      typeof payload.retry_after_sec === 'number' && Number.isFinite(payload.retry_after_sec)
        ? payload.retry_after_sec
        : undefined;
    this.requiredCredits = payload.required_credits;
    this.availableCredits = payload.available_credits;
    this.decision = payload.decision;
  }
}

export async function apiRequest<T>(
  url: string,
  init: RequestInit = {},
): Promise<T> {
  const headers = buildHeaders(url, init);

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
    notifyUnauthorizedIfNeeded(url, resp.status);
    const payload = (data && typeof data === 'object' ? data : {}) as Partial<APIErrorPayload>;
    throw new ApiError(resp.status, payload);
  }

  return data as T;
}

export async function apiRequestWithResponse<T>(
  url: string,
  init: RequestInit = {},
): Promise<{ data: T; response: Response }> {
  const headers = buildHeaders(url, init);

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
    notifyUnauthorizedIfNeeded(url, response.status);
    const payload = (data && typeof data === 'object' ? data : {}) as Partial<APIErrorPayload>;
    throw new ApiError(response.status, payload);
  }

  return { data: data as T, response };
}

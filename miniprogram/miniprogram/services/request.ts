import type { APIErrorPayload, PolicyDecision } from '../types/api';
import {
  DM_SOURCE_HEADER,
  DM_SOURCE_VALUE,
  STORAGE_KEYS,
  getApiBaseUrl,
  normalizeBaseUrl,
} from './config';
import { getDefaultAdapter, type WxAdapter } from './wx_adapter';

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

export interface RequestOptions {
  method?: 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE';
  data?: unknown;
  headers?: Record<string, string>;
  timeout?: number;
  skipAuth?: boolean;
  apiBaseUrl?: string;
}

export interface RequestResultWithMeta<T> {
  data: T;
  statusCode: number;
  headers: Record<string, string>;
}

export type UnauthorizedListener = (adapter: WxAdapter) => void;

const unauthorizedListeners = new Set<UnauthorizedListener>();

export function onUnauthorized(listener: UnauthorizedListener): () => void {
  unauthorizedListeners.add(listener);
  return () => {
    unauthorizedListeners.delete(listener);
  };
}

function notifyUnauthorized(adapter: WxAdapter): void {
  adapter.removeStorageSync(STORAGE_KEYS.TOKEN);
  for (const listener of unauthorizedListeners) {
    try {
      listener(adapter);
    } catch {
      // ignore listener errors
    }
  }
  try {
    if (typeof getApp === 'function') {
      const app = getApp<{ me?: unknown; loginPromise?: unknown }>();
      if (app && app.globalData) {
        app.globalData.me = null;
        app.globalData.loginPromise = null;
      }
    }
  } catch {
    // getApp may be unavailable in unit tests or before App() init
  }
}

export function getHeader(headers: Record<string, string> | undefined, name: string): string {
  if (!headers) return '';
  const target = name.toLowerCase();
  for (const key of Object.keys(headers)) {
    if (key.toLowerCase() === target) {
      return headers[key] ?? '';
    }
  }
  return '';
}

function buildUrl(path: string, apiBaseUrl?: string, adapter?: WxAdapter): string {
  if (path.startsWith('http://') || path.startsWith('https://')) {
    return path;
  }
  const base = apiBaseUrl ? normalizeBaseUrl(apiBaseUrl) : getApiBaseUrl(adapter);
  const normalizedPath = path.startsWith('/') ? path : `/${path}`;
  return `${base}${normalizedPath}`;
}

function parseErrorPayload(raw: unknown): Partial<APIErrorPayload> & { error?: string } {
  if (raw && typeof raw === 'object') {
    return raw as Partial<APIErrorPayload>;
  }
  if (typeof raw === 'string') {
    const trimmed = raw.trim();
    if (!trimmed) return {};
    try {
      const parsed = JSON.parse(trimmed);
      if (parsed && typeof parsed === 'object') {
        return parsed as Partial<APIErrorPayload>;
      }
    } catch {
      return { error: trimmed };
    }
    return { error: trimmed };
  }
  return {};
}

export async function requestWithMeta<T>(
  path: string,
  options: RequestOptions = {},
  adapter: WxAdapter = getDefaultAdapter(),
): Promise<RequestResultWithMeta<T>> {
  const url = buildUrl(path, options.apiBaseUrl, adapter);
  const headers: Record<string, string> = {
    [DM_SOURCE_HEADER]: DM_SOURCE_VALUE,
    ...(options.headers || {}),
  };

  if (options.data !== undefined && !getHeader(headers, 'Content-Type')) {
    headers['Content-Type'] = 'application/json';
  }

  if (!options.skipAuth && !getHeader(headers, 'Authorization')) {
    const token = adapter.getStorageSync(STORAGE_KEYS.TOKEN).trim();
    if (token) {
      headers.Authorization = `Bearer ${token}`;
    }
  }

  const res = await adapter.request<T>({
    url,
    method: options.method || 'GET',
    data: options.data,
    header: headers,
    timeout: options.timeout ?? 15000,
  });

  if (res.statusCode === 401) {
    notifyUnauthorized(adapter);
  }

  if (res.statusCode < 200 || res.statusCode >= 300) {
    const payload = parseErrorPayload(res.data);
    throw new ApiError(res.statusCode, payload);
  }

  return {
    data: res.data,
    statusCode: res.statusCode,
    headers: res.header || {},
  };
}

export async function request<T>(
  path: string,
  options: RequestOptions = {},
  adapter: WxAdapter = getDefaultAdapter(),
): Promise<T> {
  const result = await requestWithMeta<T>(path, options, adapter);
  return result.data;
}

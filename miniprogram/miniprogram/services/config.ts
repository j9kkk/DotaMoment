import type { WxStorageAdapter } from './wx_adapter';

export const DEFAULT_API_BASE_URL = 'https://api.dotamoment.example.com';
export const DEFAULT_SUBSCRIBE_TEMPLATE_ID = 'sandbox_tpl_job_done';

export const DM_SOURCE_HEADER = 'X-DM-Source';
export const DM_SOURCE_VALUE = 'miniprogram';

export const STORAGE_KEYS = {
  TOKEN: 'dm_mp_token',
  STEAM32: 'dm_steam32_id',
  PENDING_REF: 'dm_pending_ref',
  SESSION_KEY: 'dm_session_key',
  API_BASE_URL: 'dm_api_base_url',
  SUBSCRIBE_TEMPLATE_ID: 'dm_subscribe_template_id',
} as const;

export interface AppConfig {
  apiBaseUrl: string;
  subscribeTemplateId: string;
  requestTimeoutMs: number;
}

export function normalizeBaseUrl(url: string): string {
  return url.trim().replace(/\/+$/, '');
}

export function getApiBaseUrl(storage?: WxStorageAdapter): string {
  if (storage) {
    const custom = storage.getStorageSync(STORAGE_KEYS.API_BASE_URL);
    if (custom && (custom.startsWith('http://') || custom.startsWith('https://'))) {
      return normalizeBaseUrl(custom);
    }
  }
  return normalizeBaseUrl(DEFAULT_API_BASE_URL);
}

export function setApiBaseUrl(url: string, storage: WxStorageAdapter): void {
  const normalized = normalizeBaseUrl(url);
  if (!normalized) {
    storage.removeStorageSync(STORAGE_KEYS.API_BASE_URL);
    return;
  }
  storage.setStorageSync(STORAGE_KEYS.API_BASE_URL, normalized);
}

export function getSubscribeTemplateId(
  serverTemplateId?: string,
  storage?: WxStorageAdapter,
): string {
  const fromServer = (serverTemplateId || '').trim();
  if (fromServer) return fromServer;
  if (storage) {
    const custom = storage.getStorageSync(STORAGE_KEYS.SUBSCRIBE_TEMPLATE_ID).trim();
    if (custom) return custom;
  }
  return DEFAULT_SUBSCRIBE_TEMPLATE_ID;
}

export function getConfig(storage?: WxStorageAdapter): AppConfig {
  return {
    apiBaseUrl: getApiBaseUrl(storage),
    subscribeTemplateId: getSubscribeTemplateId(undefined, storage),
    requestTimeoutMs: 15000,
  };
}

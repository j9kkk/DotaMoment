import type { WxStorageAdapter } from './wx_adapter';

export type MiniProgramEnvVersion = 'develop' | 'trial' | 'release';

export const DEFAULT_API_BASE_URL = 'https://api.dotamoment.example.com';
export const DEFAULT_SUBSCRIBE_TEMPLATE_ID = 'sandbox_tpl_job_done';

export const ENV_API_BASE_URLS: Record<MiniProgramEnvVersion, string> = {
  develop: 'http://127.0.0.1:8080',
  trial: 'https://staging-api.dotamoment.example.com',
  release: DEFAULT_API_BASE_URL,
};

export const DM_SOURCE_HEADER = 'X-DM-Source';
export const DM_SOURCE_VALUE = 'miniprogram';

export const STORAGE_KEYS = {
  TOKEN: 'dm_mp_token',
  STEAM32: 'dm_steam32_id',
  PENDING_REF: 'dm_pending_ref',
  PENDING_CLONE_OPTIONS: 'dm_pending_clone_options',
  SESSION_KEY: 'dm_session_key',
  API_BASE_URL: 'dm_api_base_url',
  SUBSCRIBE_TEMPLATE_ID: 'dm_subscribe_template_id',
} as const;

export interface AppConfig {
  apiBaseUrl: string;
  subscribeTemplateId: string;
  requestTimeoutMs: number;
  envVersion: MiniProgramEnvVersion;
}

export function normalizeBaseUrl(url: string): string {
  return url.trim().replace(/\/+$/, '');
}

export function getEnvVersion(): MiniProgramEnvVersion {
  try {
    if (typeof wx !== 'undefined' && typeof wx.getAccountInfoSync === 'function') {
      const ver = wx.getAccountInfoSync()?.miniProgram?.envVersion;
      if (ver === 'develop' || ver === 'trial' || ver === 'release') {
        return ver;
      }
    }
  } catch {
    // ignore outside MiniProgram runtime
  }
  return 'release';
}

export function getApiBaseUrl(
  storage?: WxStorageAdapter,
  envVersion?: MiniProgramEnvVersion,
): string {
  if (storage) {
    const custom = storage.getStorageSync(STORAGE_KEYS.API_BASE_URL);
    if (custom && (custom.startsWith('http://') || custom.startsWith('https://'))) {
      return normalizeBaseUrl(custom);
    }
  }
  const env = envVersion ?? getEnvVersion();
  return normalizeBaseUrl(ENV_API_BASE_URLS[env] || DEFAULT_API_BASE_URL);
}

export function isPlaceholderApiBaseUrl(
  urlOrStorage?: string | WxStorageAdapter,
  envVersion?: MiniProgramEnvVersion,
): boolean {
  const url =
    typeof urlOrStorage === 'string'
      ? normalizeBaseUrl(urlOrStorage)
      : getApiBaseUrl(urlOrStorage, envVersion);
  if (!url) return true;
  const match = /^https?:\/\/([^/:?#]+)/i.exec(url);
  if (!match) return true;
  const host = match[1].toLowerCase();
  return host === 'example.com' || host.endsWith('.example.com');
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

export function isValidSubscribeTemplateId(templateId?: string): boolean {
  const clean = (templateId || '').trim();
  return Boolean(clean && clean !== DEFAULT_SUBSCRIBE_TEMPLATE_ID);
}

export function getConfig(
  storage?: WxStorageAdapter,
  envVersion?: MiniProgramEnvVersion,
): AppConfig {
  const env = envVersion ?? getEnvVersion();
  return {
    apiBaseUrl: getApiBaseUrl(storage, env),
    subscribeTemplateId: getSubscribeTemplateId(undefined, storage),
    requestTimeoutMs: 15000,
    envVersion: env,
  };
}

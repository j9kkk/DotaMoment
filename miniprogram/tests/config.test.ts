import { afterEach, describe, expect, it } from 'vitest';
import {
  DEFAULT_API_BASE_URL,
  DEFAULT_SUBSCRIBE_TEMPLATE_ID,
  ENV_API_BASE_URLS,
  STORAGE_KEYS,
  getApiBaseUrl,
  getEnvVersion,
  isPlaceholderApiBaseUrl,
  isValidSubscribeTemplateId,
} from '../miniprogram/services/config';
import type { WxStorageAdapter } from '../miniprogram/services/wx_adapter';

function createStorage(initial: Record<string, string> = {}): WxStorageAdapter {
  const map = new Map<string, string>(Object.entries(initial));
  return {
    getStorageSync: (k) => map.get(k) || '',
    setStorageSync: (k, v) => {
      map.set(k, v);
    },
    removeStorageSync: (k) => {
      map.delete(k);
    },
  };
}

describe('services/config', () => {
  const originalWx = (globalThis as Record<string, unknown>).wx;

  afterEach(() => {
    if (originalWx === undefined) {
      delete (globalThis as Record<string, unknown>).wx;
    } else {
      (globalThis as Record<string, unknown>).wx = originalWx;
    }
  });

  it('reads envVersion from wx.getAccountInfoSync and selects env-specific base URLs', () => {
    delete (globalThis as Record<string, unknown>).wx;
    expect(getEnvVersion()).toBe('release');
    expect(getApiBaseUrl()).toBe(DEFAULT_API_BASE_URL);

    (globalThis as Record<string, unknown>).wx = {
      getAccountInfoSync: () => ({ miniProgram: { envVersion: 'develop' } }),
    };
    expect(getEnvVersion()).toBe('develop');
    expect(getApiBaseUrl()).toBe(ENV_API_BASE_URLS.develop);

    (globalThis as Record<string, unknown>).wx = {
      getAccountInfoSync: () => ({ miniProgram: { envVersion: 'trial' } }),
    };
    expect(getEnvVersion()).toBe('trial');
    expect(getApiBaseUrl()).toBe(ENV_API_BASE_URLS.trial);

    // Explicit storage override wins over envVersion default
    const storage = createStorage({ [STORAGE_KEYS.API_BASE_URL]: 'https://api.dotamoment.gg/' });
    expect(getApiBaseUrl(storage)).toBe('https://api.dotamoment.gg');
  });

  it('detects placeholder example.com API base URLs accurately', () => {
    expect(isPlaceholderApiBaseUrl(DEFAULT_API_BASE_URL)).toBe(true);
    expect(isPlaceholderApiBaseUrl('https://staging-api.dotamoment.example.com')).toBe(true);
    expect(isPlaceholderApiBaseUrl('https://example.com')).toBe(true);
    expect(isPlaceholderApiBaseUrl('')).toBe(true);

    expect(isPlaceholderApiBaseUrl('http://127.0.0.1:8080')).toBe(false);
    expect(isPlaceholderApiBaseUrl('https://api.dotamoment.com')).toBe(false);

    const devStorage = createStorage();
    expect(isPlaceholderApiBaseUrl(devStorage, 'develop')).toBe(false);
    expect(isPlaceholderApiBaseUrl(devStorage, 'release')).toBe(true);

    const customStorage = createStorage({
      [STORAGE_KEYS.API_BASE_URL]: 'https://prod.dotamoment.gg',
    });
    expect(isPlaceholderApiBaseUrl(customStorage, 'release')).toBe(false);
  });

  it('validates real vs placeholder subscribe template IDs', () => {
    expect(isValidSubscribeTemplateId('')).toBe(false);
    expect(isValidSubscribeTemplateId('   ')).toBe(false);
    expect(isValidSubscribeTemplateId(DEFAULT_SUBSCRIBE_TEMPLATE_ID)).toBe(false);
    expect(isValidSubscribeTemplateId('real_wechat_tpl_9988')).toBe(true);
  });
});

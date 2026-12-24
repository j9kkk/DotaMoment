import { describe, expect, it, vi } from 'vitest';
import { DM_SOURCE_HEADER, DM_SOURCE_VALUE, STORAGE_KEYS } from '../miniprogram/services/config';
import {
  ApiError,
  getHeader,
  onUnauthorized,
  request,
  requestWithMeta,
} from '../miniprogram/services/request';
import type { WxAdapter, WxRequestOptions, WxRequestResponse } from '../miniprogram/services/wx_adapter';

function createMockAdapter(
  initialStorage: Record<string, string> = {},
  requestImpl?: <T>(opts: WxRequestOptions) => Promise<WxRequestResponse<T>>,
) {
  const store = new Map<string, string>(Object.entries(initialStorage));
  const requestSpy = vi.fn(
    requestImpl ||
      (async <T>(_opts: WxRequestOptions) => ({
        statusCode: 200,
        data: {} as T,
        header: {},
      })),
  );

  const adapter: WxAdapter = {
    request: requestSpy as WxAdapter['request'],
    login: vi.fn(async () => ({ code: 'mock_code' })),
    downloadFile: vi.fn(async () => ({ tempFilePath: '/tmp/a.mp4', statusCode: 200 })),
    saveVideoToPhotosAlbum: vi.fn(async () => undefined),
    requestPayment: vi.fn(async () => undefined),
    requestSubscribeMessage: vi.fn(async () => ({})),
    showModal: vi.fn(async () => ({ confirm: true, cancel: false })),
    showToast: vi.fn(async () => undefined),
    showLoading: vi.fn(async () => undefined),
    hideLoading: vi.fn(),
    openSetting: vi.fn(async () => ({ authSetting: {} })),
    getSetting: vi.fn(async () => ({ authSetting: {} })),
    setClipboardData: vi.fn(async () => undefined),
    getStorageSync: (k: string) => store.get(k) || '',
    setStorageSync: (k: string, v: string) => {
      store.set(k, v);
    },
    removeStorageSync: (k: string) => {
      store.delete(k);
    },
  };

  return { adapter, store, requestSpy };
}

describe('services/request', () => {
  it('injects Bearer token, X-DM-Source: miniprogram, and JSON Content-Type', async () => {
    const { adapter, requestSpy } = createMockAdapter(
      {
        [STORAGE_KEYS.TOKEN]: 'tok_abc123',
        [STORAGE_KEYS.API_BASE_URL]: 'https://mp.example.com/',
      },
      async () => ({
        statusCode: 200,
        data: { ok: true } as never,
        header: { 'X-Request-Id': 'req-1' },
      }),
    );

    const res = await requestWithMeta<{ ok: boolean }>(
      '/api/jobs',
      { method: 'POST', data: { match_id: 1001 } },
      adapter,
    );

    expect(res.data).toEqual({ ok: true });
    expect(getHeader(res.headers, 'x-request-id')).toBe('req-1');
    expect(requestSpy).toHaveBeenCalledTimes(1);

    const called = requestSpy.mock.calls[0][0];
    expect(called.url).toBe('https://mp.example.com/api/jobs');
    expect(called.method).toBe('POST');
    expect(called.header?.[DM_SOURCE_HEADER]).toBe(DM_SOURCE_VALUE);
    expect(called.header?.Authorization).toBe('Bearer tok_abc123');
    expect(called.header?.['Content-Type']).toBe('application/json');
  });

  it('omits Authorization header when skipAuth is true', async () => {
    const { adapter, requestSpy } = createMockAdapter(
      { [STORAGE_KEYS.TOKEN]: 'tok_should_not_send' },
      async () => ({ statusCode: 200, data: { token: 'new_tok' } as never, header: {} }),
    );

    await request('/api/auth/dev-login', { method: 'POST', data: { username: 'u1' }, skipAuth: true }, adapter);
    const called = requestSpy.mock.calls[0][0];
    expect(called.header?.Authorization).toBeUndefined();
    expect(called.header?.[DM_SOURCE_HEADER]).toBe(DM_SOURCE_VALUE);
  });

  it('parses CONTENT_UNSAFE and INSUFFICIENT_CREDITS into structured ApiError', async () => {
    const { adapter: unsafeAdapter } = createMockAdapter({}, async () => ({
      statusCode: 400,
      data: {
        error: '自定义角标包含违规内容，请修改后重试',
        code: 'CONTENT_UNSAFE',
      } as never,
      header: {},
    }));

    await expect(
      request('/api/jobs', { method: 'POST', data: { custom_tag: 'bad' } }, unsafeAdapter),
    ).rejects.toSatisfy((err: unknown) => {
      expect(err).toBeInstanceOf(ApiError);
      const apiErr = err as ApiError;
      expect(apiErr.status).toBe(400);
      expect(apiErr.code).toBe('CONTENT_UNSAFE');
      expect(apiErr.message).toContain('违规内容');
      return true;
    });

    const { adapter: creditAdapter } = createMockAdapter({}, async () => ({
      statusCode: 402,
      data: JSON.stringify({
        error: '积分不足',
        code: 'INSUFFICIENT_CREDITS',
        required_credits: 15,
        available_credits: 5,
      }) as never,
      header: {},
    }));

    await expect(
      request('/api/jobs', { method: 'POST', data: {} }, creditAdapter),
    ).rejects.toSatisfy((err: unknown) => {
      const apiErr = err as ApiError;
      expect(apiErr).toBeInstanceOf(ApiError);
      expect(apiErr.status).toBe(402);
      expect(apiErr.code).toBe('INSUFFICIENT_CREDITS');
      expect(apiErr.requiredCredits).toBe(15);
      expect(apiErr.availableCredits).toBe(5);
      return true;
    });
  });

  it('clears stale dm_mp_token, app.globalData.me, and invokes onUnauthorized callback on HTTP 401', async () => {
    const originalGetApp = (globalThis as Record<string, unknown>).getApp;
    const globalData: { me: unknown; loginPromise: unknown } = {
      me: { authenticated: true },
      loginPromise: Promise.resolve(null),
    };
    (globalThis as Record<string, unknown>).getApp = () => ({ globalData });

    const unauthSpy = vi.fn();
    const off = onUnauthorized(unauthSpy);

    try {
      const { adapter, store } = createMockAdapter(
        { [STORAGE_KEYS.TOKEN]: 'expired_tok' },
        async () => ({
          statusCode: 401,
          data: { error: '请先登录', code: 'UNAUTHORIZED' } as never,
          header: {},
        }),
      );

      expect(store.get(STORAGE_KEYS.TOKEN)).toBe('expired_tok');

      await expect(request('/api/jobs', {}, adapter)).rejects.toBeInstanceOf(ApiError);
      expect(store.has(STORAGE_KEYS.TOKEN)).toBe(false);
      expect(unauthSpy).toHaveBeenCalledTimes(1);
      expect(globalData.me).toBeNull();
      expect(globalData.loginPromise).toBeNull();
    } finally {
      off();
      if (originalGetApp === undefined) {
        delete (globalThis as Record<string, unknown>).getApp;
      } else {
        (globalThis as Record<string, unknown>).getApp = originalGetApp;
      }
    }
  });
});

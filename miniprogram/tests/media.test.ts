import { describe, expect, it, vi } from 'vitest';
import { STORAGE_KEYS } from '../miniprogram/services/config';
import {
  appendShareTokenToMediaURL,
  resolveMediaURL,
  saveVideoToAlbum,
} from '../miniprogram/services/media';
import type { WxAdapter } from '../miniprogram/services/wx_adapter';

function createMediaMockAdapter(overrides: Partial<WxAdapter> = {}) {
  const store = new Map<string, string>([
    [STORAGE_KEYS.API_BASE_URL, 'https://api.dotamoment.test'],
    [STORAGE_KEYS.TOKEN, 'tok_secret_1'],
  ]);

  const adapter: WxAdapter = {
    request: vi.fn(async () => ({ statusCode: 200, data: {} as never, header: {} })),
    login: vi.fn(async () => ({ code: '' })),
    downloadFile: vi.fn(async () => ({ tempFilePath: '/tmp/highlight.mp4', statusCode: 200 })),
    saveVideoToPhotosAlbum: vi.fn(async () => undefined),
    requestPayment: vi.fn(async () => undefined),
    requestSubscribeMessage: vi.fn(async () => ({})),
    showModal: vi.fn(async () => ({ confirm: true, cancel: false })),
    showToast: vi.fn(async () => undefined),
    showLoading: vi.fn(async () => undefined),
    hideLoading: vi.fn(),
    openSetting: vi.fn(async () => ({ authSetting: { 'scope.writePhotosAlbum': true } })),
    getSetting: vi.fn(async () => ({ authSetting: {} })),
    setClipboardData: vi.fn(async () => undefined),
    getStorageSync: (k: string) => store.get(k) || '',
    setStorageSync: (k: string, v: string) => {
      store.set(k, v);
    },
    removeStorageSync: (k: string) => {
      store.delete(k);
    },
    ...overrides,
  };

  return adapter;
}

describe('services/media', () => {
  it('appendShareTokenToMediaURL guards external CDN URLs and avoids duplicate share_token/t params', () => {
    // External CDN URLs must NEVER be modified
    expect(
      appendShareTokenToMediaURL('https://cdn.example.com/videos/job1.mp4', 'tok123'),
    ).toBe('https://cdn.example.com/videos/job1.mp4');
    expect(
      appendShareTokenToMediaURL('http://cdn.example.com/videos/job1.mp4?v=1', 'tok123'),
    ).toBe('http://cdn.example.com/videos/job1.mp4?v=1');

    // Relative control-plane paths get ?share_token= or &share_token=
    expect(appendShareTokenToMediaURL('/api/jobs/abc/video', 'tok123')).toBe(
      '/api/jobs/abc/video?share_token=tok123',
    );
    expect(appendShareTokenToMediaURL('/api/jobs/abc/video?format=mp4', 'tok123')).toBe(
      '/api/jobs/abc/video?format=mp4&share_token=tok123',
    );

    // Already decorated URLs must NOT duplicate ?share_token= or ?t=
    expect(
      appendShareTokenToMediaURL('/api/jobs/abc/video?share_token=existing', 'tok123'),
    ).toBe('/api/jobs/abc/video?share_token=existing');
    expect(appendShareTokenToMediaURL('/api/jobs/abc/video?t=existing', 'tok123')).toBe(
      '/api/jobs/abc/video?t=existing',
    );

    // Non-/api/jobs/ relative paths remain untouched
    expect(appendShareTokenToMediaURL('/static/sample.mp4', 'tok123')).toBe('/static/sample.mp4');
  });

  it('resolveMediaURL keeps external CDN verbatim and resolves relative paths against apiBaseUrl', () => {
    const adapter = createMediaMockAdapter();
    expect(
      resolveMediaURL('https://cdn.example.com/p/poster.jpg', 'tok1', undefined, adapter),
    ).toBe('https://cdn.example.com/p/poster.jpg');
    expect(resolveMediaURL('/api/jobs/j9/poster', 'tok1', undefined, adapter)).toBe(
      'https://api.dotamoment.test/api/jobs/j9/poster?share_token=tok1',
    );
  });

  it('saveVideoToAlbum downloads with auth for control-plane URL and saves directly on success', async () => {
    const adapter = createMediaMockAdapter();
    const res = await saveVideoToAlbum(
      { videoUrl: '/api/jobs/j1/video', shareToken: 'st_9' },
      adapter,
    );

    expect(res.saved).toBe(true);
    expect(res.downloadUrl).toBe('https://api.dotamoment.test/api/jobs/j1/video?share_token=st_9');
    expect(adapter.downloadFile).toHaveBeenCalledWith({
      url: 'https://api.dotamoment.test/api/jobs/j1/video?share_token=st_9',
      header: {
        'X-DM-Source': 'miniprogram',
        Authorization: 'Bearer tok_secret_1',
      },
      timeout: 60000,
    });
    expect(adapter.saveVideoToPhotosAlbum).toHaveBeenCalledWith('/tmp/highlight.mp4');
  });

  it('does NOT send Authorization header when downloading from external CDN', async () => {
    const adapter = createMediaMockAdapter();
    await saveVideoToAlbum(
      { videoUrl: 'https://cdn.dotamoment.com/j1/video.mp4', shareToken: 'st_9' },
      adapter,
    );

    expect(adapter.downloadFile).toHaveBeenCalledWith({
      url: 'https://cdn.dotamoment.com/j1/video.mp4',
      header: undefined,
      timeout: 60000,
    });
  });

  it('recovers from scope.writePhotosAlbum denial via showModal -> openSetting -> auto retry', async () => {
    let attempts = 0;
    const saveSpy = vi.fn(async () => {
      attempts += 1;
      if (attempts === 1) {
        throw new Error('saveVideoToPhotosAlbum:fail auth deny');
      }
    });
    const showModalSpy = vi.fn(async () => ({ confirm: true, cancel: false }));
    const openSettingSpy = vi.fn(async () => ({
      authSetting: { 'scope.writePhotosAlbum': true },
    }));

    const adapter = createMediaMockAdapter({
      saveVideoToPhotosAlbum: saveSpy,
      showModal: showModalSpy,
      openSetting: openSettingSpy,
    });

    const res = await saveVideoToAlbum({ videoUrl: '/api/jobs/j2/video' }, adapter);

    expect(res.saved).toBe(true);
    expect(res.retriedAfterSetting).toBe(true);
    expect(showModalSpy).toHaveBeenCalledTimes(1);
    expect(openSettingSpy).toHaveBeenCalledTimes(1);
    expect(saveSpy).toHaveBeenCalledTimes(2);
  });

  it('returns cancelled=true when user declines permission modal', async () => {
    const openSettingSpy = vi.fn(async () => ({ authSetting: {} }));
    const adapter = createMediaMockAdapter({
      saveVideoToPhotosAlbum: vi.fn(async () => {
        throw new Error('saveVideoToPhotosAlbum:fail authorize no response');
      }),
      showModal: vi.fn(async () => ({ confirm: false, cancel: true })),
      openSetting: openSettingSpy,
    });

    const res = await saveVideoToAlbum({ videoUrl: '/api/jobs/j3/video' }, adapter);
    expect(res.saved).toBe(false);
    expect(res.cancelled).toBe(true);
    expect(res.permissionDenied).toBe(true);
    expect(openSettingSpy).not.toHaveBeenCalled();
  });
});

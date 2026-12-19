import { describe, expect, it, vi } from 'vitest';
import {
  AnalyticsTracker,
  getOrCreateSessionKey,
  trackEvent,
} from '../miniprogram/services/analytics';
import { STORAGE_KEYS } from '../miniprogram/services/config';
import type { WxAdapter, WxRequestOptions, WxRequestResponse } from '../miniprogram/services/wx_adapter';

function createAnalyticsMockAdapter(
  requestImpl?: (opts: WxRequestOptions) => Promise<WxRequestResponse<unknown>>,
) {
  const store = new Map<string, string>([
    [STORAGE_KEYS.API_BASE_URL, 'https://api.dotamoment.test'],
  ]);
  const requestSpy = vi.fn(
    requestImpl ||
      (async (_opts: WxRequestOptions) => ({
        statusCode: 202,
        data: { ok: true, accepted: 1 },
        header: {},
      })),
  );

  const adapter: WxAdapter = {
    request: requestSpy as WxAdapter['request'],
    login: vi.fn(async () => ({ code: '' })),
    downloadFile: vi.fn(async () => ({ tempFilePath: '', statusCode: 200 })),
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

describe('services/analytics', () => {
  it('persists session_key across calls', () => {
    const { adapter, store } = createAnalyticsMockAdapter();
    const first = getOrCreateSessionKey(adapter);
    const second = getOrCreateSessionKey(adapter);

    expect(first).toMatch(/^mp_/);
    expect(first.length).toBeLessThanOrEqual(64);
    expect(second).toBe(first);
    expect(store.get(STORAGE_KEYS.SESSION_KEY)).toBe(first);
  });

  it('queues events, distinguishes miniprogram vs share sources, and flushes in batches <= 20', async () => {
    const { adapter, requestSpy } = createAnalyticsMockAdapter();
    const tracker = new AnalyticsTracker(adapter, { autoFlush: false });

    tracker.enqueue({ event_name: 'page_view' });
    tracker.enqueue({
      event_name: 'share_open',
      source: 'share',
      job_id: 'job_99',
      template_id: 'douyin-headline-9x16',
      meta: { has_ref: true },
    });

    expect(tracker.getQueueSize()).toBe(2);

    const ok = await tracker.flush();
    expect(ok).toBe(true);
    expect(tracker.getQueueSize()).toBe(0);
    expect(requestSpy).toHaveBeenCalledTimes(1);

    const payload = requestSpy.mock.calls[0][0].data as {
      events: Array<{ event_name: string; source: string; session_key: string; job_id?: string }>;
    };
    expect(payload.events).toHaveLength(2);
    expect(payload.events[0].event_name).toBe('page_view');
    expect(payload.events[0].source).toBe('miniprogram');
    expect(payload.events[0].session_key).toMatch(/^mp_/);
    expect(payload.events[1].event_name).toBe('share_open');
    expect(payload.events[1].source).toBe('share');
    expect(payload.events[1].job_id).toBe('job_99');
  });

  it('splits > 20 events into compliant chunks of at most 20', async () => {
    const { adapter, requestSpy } = createAnalyticsMockAdapter();
    const tracker = new AnalyticsTracker(adapter, { autoFlush: false });

    for (let i = 0; i < 23; i++) {
      tracker.enqueue({ event_name: 'template_preview', template_id: `tpl_${i}` });
    }

    const ok = await tracker.flush();
    expect(ok).toBe(true);
    expect(requestSpy).toHaveBeenCalledTimes(2);

    const firstBatch = (requestSpy.mock.calls[0][0].data as { events: unknown[] }).events;
    const secondBatch = (requestSpy.mock.calls[1][0].data as { events: unknown[] }).events;
    expect(firstBatch).toHaveLength(20);
    expect(secondBatch).toHaveLength(3);
  });

  it('degrades silently without throwing when analytics endpoint fails', async () => {
    const { adapter } = createAnalyticsMockAdapter(async () => {
      throw new Error('network timeout');
    });

    const ok = await trackEvent({ event_name: 'save_album', source: 'share', job_id: 'j1' }, adapter);
    expect(ok).toBe(false);
  });
});

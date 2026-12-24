import { describe, expect, it, vi } from 'vitest';
import {
  cancelJob,
  cancelOrder,
  createJob,
  createOrder,
  deleteJob,
  estimateJobCost,
  getBillingBalance,
  getBillingLedger,
  getBillingPlans,
  getJob,
  getOrder,
  getRecentMatches,
  listJobs,
  listOrders,
  listTemplates,
  refreshPlayer,
  sandboxPayOrder,
  subscribeJob,
} from '../miniprogram/services/api';
import { STORAGE_KEYS } from '../miniprogram/services/config';
import type { WxAdapter, WxRequestOptions, WxRequestResponse } from '../miniprogram/services/wx_adapter';

function createApiMockAdapter(handler: (opts: WxRequestOptions) => WxRequestResponse<unknown>) {
  const store = new Map<string, string>([
    [STORAGE_KEYS.API_BASE_URL, 'https://api.dotamoment.test'],
    [STORAGE_KEYS.TOKEN, 'tok_api'],
  ]);
  const requestSpy = vi.fn(async <T>(opts: WxRequestOptions) => handler(opts) as WxRequestResponse<T>);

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

  return { adapter, requestSpy };
}

describe('services/api', () => {
  it('maps getRecentMatches headers (playerName, historyUnavailable, cacheStale)', async () => {
    const { adapter, requestSpy } = createApiMockAdapter(() => ({
      statusCode: 200,
      data: [
        {
          match_id: 777001,
          hero_id: 11,
          hero_cn: '影魔',
          win: true,
          kills: 18,
          deaths: 2,
          assists: 9,
          duration: 2100,
          start_time: 1734600000,
          game_mode: 22,
          replay_expired: false,
        },
      ],
      header: {
        'x-player-name': encodeURIComponent('Miracle+Carry'),
        'X-Player-History-Unavailable': 'false',
        'X-Cache-Stale': 'true',
      },
    }));

    const res = await getRecentMatches(139876032, adapter);
    expect(res.matches).toHaveLength(1);
    expect(res.playerName).toBe('Miracle+Carry');
    expect(res.historyUnavailable).toBe(false);
    expect(res.cacheStale).toBe(true);
    expect(requestSpy.mock.calls[0][0].url).toBe(
      'https://api.dotamoment.test/api/players/139876032/recent-matches',
    );
  });

  it('calls templates, refresh, estimate, createJob, subscribeJob, listJobs, getJob, deleteJob', async () => {
    const { adapter, requestSpy } = createApiMockAdapter((opts) => {
      if (opts.url.endsWith('/api/templates')) {
        return { statusCode: 200, data: { default_template_id: 'douyin-headline-9x16', templates: [] }, header: {} };
      }
      if (opts.url.endsWith('/api/players/12345/refresh')) {
        return { statusCode: 200, data: { ok: true, steam32_id: 12345 }, header: {} };
      }
      if (opts.url.endsWith('/api/billing/estimate')) {
        return { statusCode: 200, data: { allowed: true, cost_credits: 10, billing_mode: 'credits', breakdown: [] }, header: {} };
      }
      if (opts.url.endsWith('/api/jobs') && opts.method === 'POST') {
        return { statusCode: 200, data: { job_id: 'job_01', status: 'analyzing', template_id: 'douyin-headline-9x16', share_token: 'st_1' }, header: {} };
      }
      if (opts.url.endsWith('/api/jobs/job_01/subscribe')) {
        return {
          statusCode: 200,
          data: {
            ok: true,
            subscription_id: 12,
            job_id: 'job_01',
            template_id: 'tpl_1',
            page_path: 'pages/share/index?id=job_01&t=st_1',
            status: 'pending',
            provider: 'sandbox',
          },
          header: {},
        };
      }
      if (opts.url.includes('/api/jobs?limit=15')) {
        return { statusCode: 200, data: [{ job_id: 'job_01', status: 'done' }], header: {} };
      }
      if (opts.url.endsWith('/api/jobs/job_01?t=st_1')) {
        return { statusCode: 200, data: { job_id: 'job_01', status: 'done' }, header: {} };
      }
      if (opts.url.endsWith('/api/jobs/job_01') && opts.method === 'DELETE') {
        return { statusCode: 200, data: { ok: true }, header: {} };
      }
      throw new Error(`unhandled: ${opts.method} ${opts.url}`);
    });

    const tpls = await listTemplates(adapter);
    expect(tpls.default_template_id).toBe('douyin-headline-9x16');

    const ref = await refreshPlayer(12345, adapter);
    expect(ref.ok).toBe(true);

    const est = await estimateJobCost({ template_id: 'douyin-headline-9x16', quality: 'social' }, adapter);
    expect(est.cost_credits).toBe(10);

    const created = await createJob(
      { match_id: 777001, steam32_id: 12345, template_id: 'douyin-headline-9x16', custom_tag: '暴走影魔' },
      adapter,
    );
    expect(created.job_id).toBe('job_01');

    const sub = await subscribeJob(
      'job_01',
      { template_id: 'tpl_1', page_path: 'pages/share/index?id=job_01&t=st_1' },
      adapter,
    );
    expect(sub.ok).toBe(true);
    expect(sub.subscription_id).toBe(12);

    const jobs = await listJobs(15, adapter);
    expect(jobs).toHaveLength(1);

    const detail = await getJob('job_01', 'st_1', adapter);
    expect(detail.job_id).toBe('job_01');

    const del = await deleteJob('job_01', adapter);
    expect(del.ok).toBe(true);

    expect(requestSpy).toHaveBeenCalledTimes(8);
  });

  it('calls billing & order REST endpoints including ?sync=1', async () => {
    const { adapter, requestSpy } = createApiMockAdapter((opts) => {
      if (opts.url.endsWith('/api/billing/plans')) {
        return { statusCode: 200, data: { plans: [], pricing: {} }, header: {} };
      }
      if (opts.url.endsWith('/api/billing/balance')) {
        return { statusCode: 200, data: { user_id: 'u1', balance: 80, frozen: 0, total_earned: 100, total_spent: 20, subscription: null }, header: {} };
      }
      if (opts.url.endsWith('/api/billing/ledger?limit=10&offset=5')) {
        return { statusCode: 200, data: { items: [], total: 0, limit: 10, offset: 5 }, header: {} };
      }
      if (opts.url.endsWith('/api/billing/orders') && opts.method === 'POST') {
        return { statusCode: 200, data: { order: { order_no: 'ORD_1', status: 'pending' }, pay_url: '', prepay_params: null }, header: {} };
      }
      if (opts.url.endsWith('/api/billing/orders?limit=20&offset=0')) {
        return { statusCode: 200, data: { items: [], total: 0 }, header: {} };
      }
      if (opts.url.endsWith('/api/billing/orders/ORD_1?sync=1')) {
        return { statusCode: 200, data: { order: { order_no: 'ORD_1', status: 'paid' } }, header: {} };
      }
      if (opts.url.endsWith('/api/billing/sandbox/pay/ORD_1') && opts.method === 'POST') {
        return { statusCode: 200, data: { ok: true, order: { order_no: 'ORD_1', status: 'paid' } }, header: {} };
      }
      throw new Error(`unhandled: ${opts.method} ${opts.url}`);
    });

    await getBillingPlans(adapter);
    const bal = await getBillingBalance(adapter);
    expect(bal.balance).toBe(80);
    await getBillingLedger(10, 5, adapter);
    const ord = await createOrder({ sku: 'credits_100', channel: 'jsapi' }, adapter);
    expect(ord.order.order_no).toBe('ORD_1');
    await listOrders(20, 0, adapter);
    const synced = await getOrder('ORD_1', true, adapter);
    expect(synced.order.status).toBe('paid');
    const paid = await sandboxPayOrder('ORD_1', adapter);
    expect(paid.ok).toBe(true);

    expect(requestSpy).toHaveBeenCalledTimes(7);
  });

  it('calls POST /api/jobs/:id/cancel via cancelJob', async () => {
    const { adapter, requestSpy } = createApiMockAdapter((opts) => {
      if (opts.url.endsWith('/api/jobs/job_active_9/cancel') && opts.method === 'POST') {
        return {
          statusCode: 200,
          data: {
            ok: true,
            job_id: 'job_active_9',
            status: 'cancelled',
            billing_state: 'refunded',
            refunded: true,
          },
          header: {},
        };
      }
      throw new Error(`unhandled: ${opts.method} ${opts.url}`);
    });

    const res = await cancelJob('job_active_9', adapter);
    expect(res.ok).toBe(true);
    expect(res.status).toBe('cancelled');
    expect(res.refunded).toBe(true);
    expect(requestSpy).toHaveBeenCalledTimes(1);
    expect(requestSpy.mock.calls[0][0].method).toBe('POST');
  });

  it('calls POST /api/billing/orders/:order_no/cancel via cancelOrder', async () => {
    const { adapter, requestSpy } = createApiMockAdapter((opts) => {
      if (opts.url.endsWith('/api/billing/orders/ORD_PENDING_1/cancel') && opts.method === 'POST') {
        return {
          statusCode: 200,
          data: {
            ok: true,
            order: {
              order_no: 'ORD_PENDING_1',
              status: 'closed',
            },
          },
          header: {},
        };
      }
      throw new Error(`unhandled: ${opts.method} ${opts.url}`);
    });

    const res = await cancelOrder('ORD_PENDING_1', adapter);
    expect(res.order.order_no).toBe('ORD_PENDING_1');
    expect(res.order.status).toBe('closed');
    expect(requestSpy).toHaveBeenCalledTimes(1);
    expect(requestSpy.mock.calls[0][0].method).toBe('POST');
  });
});

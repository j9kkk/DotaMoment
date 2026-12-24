import { describe, expect, it, vi } from 'vitest';
import type { JSAPIPrepayParams, Order } from '../miniprogram/types/api';
import { STORAGE_KEYS } from '../miniprogram/services/config';
import { payForSKU } from '../miniprogram/services/payment';
import type { WxAdapter, WxRequestOptions, WxRequestResponse } from '../miniprogram/services/wx_adapter';

const PREPAY: JSAPIPrepayParams = {
  timeStamp: '1734600000',
  nonceStr: 'nonce_abc',
  package: 'prepay_id=wx202612190001',
  signType: 'RSA',
  paySign: 'sig_xyz',
};

function makeOrder(overrides: Partial<Order> = {}): Order {
  return {
    order_no: 'ORD_20261219_01',
    user_id: 'u_1',
    sku: 'credits_100',
    title: '100 积分包',
    amount_fen: 1990,
    currency: 'CNY',
    channel: 'jsapi',
    provider: 'wechat_v3',
    status: 'pending',
    expires_at: '2026-12-19T15:00:00Z',
    created_at: '2026-12-19T14:00:00Z',
    updated_at: '2026-12-19T14:00:00Z',
    ...overrides,
  };
}

function createPaymentMockAdapter(
  handler: (opts: WxRequestOptions) => WxRequestResponse<unknown>,
  overrides: Partial<WxAdapter> = {},
) {
  const store = new Map<string, string>([
    [STORAGE_KEYS.API_BASE_URL, 'https://api.dotamoment.test'],
    [STORAGE_KEYS.TOKEN, 'tok_pay'],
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
    ...overrides,
  };

  return { adapter, requestSpy };
}

describe('services/payment', () => {
  it('wechat_v3 mode creates jsapi order, invokes wx.requestPayment, and polls ?sync=1 until paid', async () => {
    let pollCount = 0;
    const { adapter, requestSpy } = createPaymentMockAdapter((opts) => {
      if (opts.url.endsWith('/api/billing/orders') && opts.method === 'POST') {
        expect(opts.data).toEqual({ sku: 'credits_100', channel: 'jsapi' });
        return {
          statusCode: 200,
          data: { order: makeOrder(), pay_url: '', prepay_params: PREPAY },
          header: {},
        };
      }
      if (opts.url.endsWith('/api/billing/orders/ORD_20261219_01?sync=1')) {
        pollCount += 1;
        return {
          statusCode: 200,
          data: {
            order: makeOrder({ status: pollCount >= 2 ? 'paid' : 'pending' }),
          },
          header: {},
        };
      }
      throw new Error(`unexpected: ${opts.url}`);
    });

    const res = await payForSKU(
      {
        sku: 'credits_100',
        paymentProvider: 'wechat_v3',
        pollAttempts: 4,
        pollIntervalMs: 1,
        sleep: async () => undefined,
      },
      adapter,
    );

    expect(res.paid).toBe(true);
    expect(res.channel).toBe('jsapi');
    expect(res.order?.status).toBe('paid');
    expect(adapter.requestPayment).toHaveBeenCalledWith(PREPAY);
    expect(pollCount).toBe(2);
    expect(requestSpy).toHaveBeenCalledTimes(3);
  });

  it('wechat_v3 handles user cancel gracefully without polling', async () => {
    const { adapter, requestSpy } = createPaymentMockAdapter(
      (opts) => {
        if (opts.url.endsWith('/api/billing/orders') && opts.method === 'POST') {
          return {
            statusCode: 200,
            data: { order: makeOrder(), pay_url: '', prepay_params: PREPAY },
            header: {},
          };
        }
        throw new Error(`should not poll on cancel: ${opts.url}`);
      },
      {
        requestPayment: vi.fn(async () => {
          throw new Error('requestPayment:fail cancel');
        }),
      },
    );

    const res = await payForSKU(
      { sku: 'credits_100', paymentProvider: 'wechat_v3', sleep: async () => undefined },
      adapter,
    );

    expect(res.paid).toBe(false);
    expect(res.cancelled).toBe(true);
    expect(requestSpy).toHaveBeenCalledTimes(1);
  });

  it('sandbox mode confirms via modal BEFORE creating sandbox order and completes via sandboxPayOrder', async () => {
    const callOrder: string[] = [];
    const { adapter, requestSpy } = createPaymentMockAdapter(
      (opts) => {
        if (opts.url.endsWith('/api/billing/orders') && opts.method === 'POST') {
          callOrder.push('createOrder');
          expect(opts.data).toEqual({ sku: 'creator_monthly', channel: 'sandbox' });
          return {
            statusCode: 200,
            data: {
              order: makeOrder({
                order_no: 'ORD_SB_1',
                sku: 'creator_monthly',
                title: '创作者月卡',
                amount_fen: 2900,
                channel: 'sandbox',
                provider: 'sandbox',
              }),
              pay_url: '',
              prepay_params: null,
            },
            header: {},
          };
        }
        if (opts.url.endsWith('/api/billing/sandbox/pay/ORD_SB_1') && opts.method === 'POST') {
          callOrder.push('sandboxPayOrder');
          return {
            statusCode: 200,
            data: {
              ok: true,
              order: makeOrder({
                order_no: 'ORD_SB_1',
                sku: 'creator_monthly',
                channel: 'sandbox',
                provider: 'sandbox',
                status: 'paid',
              }),
            },
            header: {},
          };
        }
        throw new Error(`unexpected: ${opts.url}`);
      },
      {
        showModal: vi.fn(async () => {
          callOrder.push('showModal');
          return { confirm: true, cancel: false };
        }),
      },
    );

    const res = await payForSKU(
      {
        sku: 'creator_monthly',
        skuName: '创作者月卡',
        amountFen: 2900,
        paymentProvider: 'sandbox',
      },
      adapter,
    );

    expect(res.paid).toBe(true);
    expect(res.channel).toBe('sandbox');
    expect(res.order?.status).toBe('paid');
    expect(callOrder).toEqual(['showModal', 'createOrder', 'sandboxPayOrder']);
    expect(adapter.showModal).toHaveBeenCalledTimes(1);
    expect(requestSpy).toHaveBeenCalledTimes(2);
  });

  it('sandbox mode aborts BEFORE createOrder if user cancels modal (no dirty pending order)', async () => {
    const { adapter, requestSpy } = createPaymentMockAdapter(
      () => {
        throw new Error('createOrder must not be called when user cancels sandbox modal');
      },
      {
        showModal: vi.fn(async () => ({ confirm: false, cancel: true })),
      },
    );

    const res = await payForSKU(
      { sku: 'credits_100', skuName: '100 积分包', amountFen: 1990, paymentProvider: 'sandbox' },
      adapter,
    );
    expect(res.paid).toBe(false);
    expect(res.cancelled).toBe(true);
    expect(res.order).toBeNull();
    expect(adapter.showModal).toHaveBeenCalledTimes(1);
    expect(requestSpy).not.toHaveBeenCalled();
  });
});

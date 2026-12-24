import type { JSAPIPrepayParams, Order } from '../types/api';
import { createOrder, getOrder, sandboxPayOrder } from './api';
import { fmtYuan } from './format';
import { getDefaultAdapter, type WxAdapter } from './wx_adapter';

export interface PayForSKUOptions {
  sku: string;
  skuName?: string;
  amountFen?: number;
  paymentProvider: 'wechat_v3' | 'sandbox' | string;
  pollAttempts?: number;
  pollIntervalMs?: number;
  sleep?: (ms: number) => Promise<void>;
}

export interface PaymentResult {
  paid: boolean;
  cancelled?: boolean;
  channel: 'jsapi' | 'sandbox';
  order: Order | null;
  message?: string;
}

function defaultSleep(ms: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

function isPaymentCancelled(err: unknown): boolean {
  const msg = err instanceof Error ? err.message : String(err || '');
  return msg.toLowerCase().includes('cancel');
}

function validatePrepayParams(params: JSAPIPrepayParams | null | undefined): JSAPIPrepayParams {
  if (
    !params ||
    !params.timeStamp ||
    !params.nonceStr ||
    !params.package ||
    !params.signType ||
    !params.paySign
  ) {
    throw new Error('微信支付预下单参数不完整，请稍后重试');
  }
  return params;
}

async function pollOrderUntilPaid(
  orderNo: string,
  initialOrder: Order,
  attempts: number,
  intervalMs: number,
  sleepFn: (ms: number) => Promise<void>,
  adapter: WxAdapter,
): Promise<Order> {
  let latest = initialOrder;
  const maxAttempts = Math.max(1, attempts);
  for (let i = 0; i < maxAttempts; i++) {
    const detail = await getOrder(orderNo, true, adapter);
    latest = detail.order;
    if (latest.status === 'paid' || latest.status === 'closed' || latest.status === 'refunded') {
      return latest;
    }
    if (i < maxAttempts - 1 && intervalMs > 0) {
      await sleepFn(intervalMs);
    }
  }
  return latest;
}

export async function payForSKU(
  options: PayForSKUOptions,
  adapter: WxAdapter = getDefaultAdapter(),
): Promise<PaymentResult> {
  const provider = (options.paymentProvider || 'sandbox').trim();

  if (provider === 'wechat_v3') {
    const created = await createOrder({ sku: options.sku, channel: 'jsapi' }, adapter);
    const prepay = validatePrepayParams(created.prepay_params || created.order.prepay_params);

    try {
      await adapter.requestPayment(prepay);
    } catch (err) {
      if (isPaymentCancelled(err)) {
        return {
          paid: false,
          cancelled: true,
          channel: 'jsapi',
          order: created.order,
          message: '您已取消微信支付',
        };
      }
      throw err;
    }

    const syncedOrder = await pollOrderUntilPaid(
      created.order.order_no,
      created.order,
      options.pollAttempts ?? 5,
      options.pollIntervalMs ?? 1200,
      options.sleep ?? defaultSleep,
      adapter,
    );

    return {
      paid: syncedOrder.status === 'paid',
      channel: 'jsapi',
      order: syncedOrder,
      message:
        syncedOrder.status === 'paid'
          ? '支付成功，积分/权益已即时到账'
          : '支付结果确认中，请稍后刷新订单',
    };
  }

  // Sandbox fallback channel: confirm BEFORE creating any order so cancel leaves no dirty pending order.
  const itemName = options.skuName || options.sku;
  const priceSuffix =
    typeof options.amountFen === 'number' && Number.isFinite(options.amountFen)
      ? `（${fmtYuan(options.amountFen)}）`
      : '';

  const modal = await adapter.showModal({
    title: '沙箱模拟支付',
    content: `确认模拟支付「${itemName}」${priceSuffix}？该环境不产生真实扣款。`,
    confirmText: '确认支付',
    cancelText: '取消',
    showCancel: true,
  });

  if (!modal.confirm) {
    return {
      paid: false,
      cancelled: true,
      channel: 'sandbox',
      order: null,
      message: '已取消模拟支付',
    };
  }

  const created = await createOrder({ sku: options.sku, channel: 'sandbox' }, adapter);
  const paidRes = await sandboxPayOrder(created.order.order_no, adapter);
  const finalOrder = paidRes.order;

  return {
    paid: Boolean(paidRes.ok || finalOrder.status === 'paid'),
    channel: 'sandbox',
    order: finalOrder,
    message: '沙箱支付成功，权益已到账',
  };
}

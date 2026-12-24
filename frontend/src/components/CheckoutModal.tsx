import { useEffect, useRef, useState } from 'react';
import { Link, useInRouterContext } from 'react-router-dom';
import QRCode from 'qrcode';
import { cancelOrder, getOrder, sandboxPayOrder } from '../api/billing';
import type { Order } from '../types/api';
import { ORDER_STATUS_TEXT, fmtISOTime, fmtYuan } from '../utils/format';

interface CheckoutModalProps {
  order: Order | null;
  payUrl: string;
  fromStudio?: boolean;
  onClose: () => void;
  onPaid: (paidOrder: Order) => Promise<void> | void;
  onOrderUpdated?: (order: Order) => Promise<void> | void;
}

const DEFAULT_NATIVE_TTL_SEC = 30 * 60;

function computeRemainingSec(order: Order | null): number {
  if (!order) return 0;
  const expMs = order.expires_at ? new Date(order.expires_at).getTime() : Number.NaN;
  if (Number.isFinite(expMs) && expMs > 0) {
    return Math.max(0, Math.floor((expMs - Date.now()) / 1000));
  }
  const createdMs = order.created_at ? new Date(order.created_at).getTime() : Number.NaN;
  if (Number.isFinite(createdMs) && createdMs > 0) {
    return Math.max(0, Math.floor((createdMs + DEFAULT_NATIVE_TTL_SEC * 1000 - Date.now()) / 1000));
  }
  return DEFAULT_NATIVE_TTL_SEC;
}

function fmtCountdown(sec: number): string {
  const safe = Math.max(0, Math.floor(sec));
  const m = Math.floor(safe / 60);
  const s = safe % 60;
  return `${String(m).padStart(2, '0')}:${String(s).padStart(2, '0')}`;
}

export function CheckoutModal({
  order,
  payUrl,
  fromStudio = false,
  onClose,
  onPaid,
  onOrderUpdated,
}: CheckoutModalProps) {
  const inRouter = useInRouterContext();
  const [currentOrder, setCurrentOrder] = useState<Order | null>(order);
  const [qrDataUrl, setQrDataUrl] = useState('');
  const [paying, setPaying] = useState(false);
  const [checking, setChecking] = useState(false);
  const [cancelling, setCancelling] = useState(false);
  const [error, setError] = useState('');
  const [remainingSec, setRemainingSec] = useState<number>(() => computeRemainingSec(order));
  const expiredSyncedRef = useRef<string>('');

  useEffect(() => {
    setCurrentOrder(order);
    setError('');
    setQrDataUrl('');
    setRemainingSec(computeRemainingSec(order));
    expiredSyncedRef.current = '';
  }, [order]);

  const effectivePayUrl = payUrl || currentOrder?.pay_url || '';
  const isSandbox = currentOrder?.provider === 'sandbox' || currentOrder?.channel === 'sandbox';
  const isPending = currentOrder?.status === 'pending';

  // 微信 Native 支付二维码离线生成
  useEffect(() => {
    if (!currentOrder || isSandbox || !effectivePayUrl || !isPending) {
      return;
    }
    let cancelled = false;
    QRCode.toDataURL(effectivePayUrl, { width: 220, margin: 1 })
      .then((url) => {
        if (!cancelled) setQrDataUrl(url);
      })
      .catch(() => {
        if (!cancelled) setQrDataUrl('');
      });
    return () => {
      cancelled = true;
    };
  }, [currentOrder, isSandbox, effectivePayUrl, isPending]);

  // 微信 Native 支付倒计时（30 分钟 / 剩余有效时间）
  useEffect(() => {
    if (!currentOrder || isSandbox || !isPending) return;
    const tick = () => {
      const next = computeRemainingSec(currentOrder);
      setRemainingSec(next);
      if (next === 0 && expiredSyncedRef.current !== currentOrder.order_no) {
        expiredSyncedRef.current = currentOrder.order_no;
        void getOrder(currentOrder.order_no, true)
          .then(async (res) => {
            setCurrentOrder(res.order);
            if (res.order.status === 'paid') {
              await onPaid(res.order);
            } else if (res.order.status === 'closed' || res.order.status === 'refunded') {
              await onOrderUpdated?.(res.order);
            }
          })
          .catch(() => {
            // 忽略超时自动核验瞬断
          });
      }
    };
    tick();
    const timer = window.setInterval(tick, 1000);
    return () => window.clearInterval(timer);
  }, [currentOrder, isSandbox, isPending, onPaid, onOrderUpdated]);

  // 微信 Native 支付自动轮询主动查单 (?sync=1)
  useEffect(() => {
    if (!currentOrder || isSandbox || !isPending) return;
    const timer = window.setInterval(async () => {
      try {
        const res = await getOrder(currentOrder.order_no, true);
        setCurrentOrder(res.order);
        if (res.order.status === 'paid') {
          window.clearInterval(timer);
          await onPaid(res.order);
        } else if (res.order.status === 'closed' || res.order.status === 'refunded') {
          window.clearInterval(timer);
          await onOrderUpdated?.(res.order);
        }
      } catch {
        // 忽略单次轮询网络抖动
      }
    }, 3000);
    return () => window.clearInterval(timer);
  }, [currentOrder, isSandbox, isPending, onPaid, onOrderUpdated]);

  useEffect(() => {
    if (!currentOrder) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape' && !paying && !cancelling) {
        onClose();
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [currentOrder, paying, cancelling, onClose]);

  if (!currentOrder) return null;

  const handleSandboxPay = async () => {
    setError('');
    setPaying(true);
    try {
      const res = await sandboxPayOrder(currentOrder.order_no);
      setCurrentOrder(res.order);
      if (res.order.status === 'paid') {
        await onPaid(res.order);
      } else if (res.order.status === 'closed' || res.order.status === 'refunded') {
        await onOrderUpdated?.(res.order);
      }
    } catch (e) {
      setError(e instanceof Error ? e.message : '模拟支付失败');
    } finally {
      setPaying(false);
    }
  };

  const handleManualSync = async () => {
    setError('');
    setChecking(true);
    try {
      const res = await getOrder(currentOrder.order_no, true);
      setCurrentOrder(res.order);
      if (res.order.status === 'paid') {
        await onPaid(res.order);
      } else if (res.order.status === 'closed' || res.order.status === 'refunded') {
        await onOrderUpdated?.(res.order);
      }
    } catch (e) {
      setError(e instanceof Error ? e.message : '查单失败');
    } finally {
      setChecking(false);
    }
  };

  const handleCancelOrder = async () => {
    if (cancelling || paying) return;
    setError('');
    setCancelling(true);
    try {
      const res = await cancelOrder(currentOrder.order_no);
      const updated: Order = res.order || { ...currentOrder, status: 'closed' };
      setCurrentOrder(updated);
      await onOrderUpdated?.(updated);
    } catch (e) {
      setError(e instanceof Error ? e.message : '取消订单失败');
    } finally {
      setCancelling(false);
    }
  };

  return (
    <div
      className="modal-backdrop"
      role="dialog"
      aria-modal="true"
      aria-label="订单收银台"
      onClick={(e) => {
        if (e.target === e.currentTarget && !paying && !cancelling) onClose();
      }}
    >
      <div className="modal-card">
        <div className="modal-head">
          <h2>订单收银台</h2>
          <button
            type="button"
            className="modal-close"
            disabled={paying || cancelling}
            onClick={onClose}
            aria-label="关闭收银台"
          >
            ×
          </button>
        </div>

        <div className="ref-box" style={{ marginBottom: 12 }}>
          <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
            <strong>{currentOrder.title}</strong>
            <span className={`status ${currentOrder.status}`}>
              {ORDER_STATUS_TEXT[currentOrder.status] || currentOrder.status}
            </span>
          </div>
          <div style={{ fontSize: 22, fontWeight: 800, marginTop: 6 }}>
            {fmtYuan(currentOrder.amount_fen)}
          </div>
          <div className="field-help mono">订单号：{currentOrder.order_no}</div>
          <div className="field-help">
            支付通道：{currentOrder.provider} / {currentOrder.channel}
          </div>
          <div className="field-help">过期时间：{fmtISOTime(currentOrder.expires_at)}</div>
        </div>

        {error && (
          <div className="notice error" role="alert">
            {error}
          </div>
        )}

        {currentOrder.status === 'paid' ? (
          <div className="notice ok" data-testid="checkout-paid-state">
            <div>
              <strong>支付成功！</strong>权益与积分已实时到账。
            </div>
            <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
              {fromStudio &&
                (inRouter ? (
                  <Link
                    to="/studio"
                    className="btn gold sm"
                    data-testid="checkout-return-studio-btn"
                    onClick={onClose}
                  >
                    返回继续创作
                  </Link>
                ) : (
                  <a
                    href="/studio"
                    className="btn gold sm"
                    data-testid="checkout-return-studio-btn"
                    onClick={onClose}
                  >
                    返回继续创作
                  </a>
                ))}
              <button type="button" className="dm-btn secondary sm" onClick={onClose}>
                完成
              </button>
            </div>
          </div>
        ) : currentOrder.status === 'closed' ? (
          <div className="notice warn" data-testid="checkout-closed-state">
            <div>
              <strong>订单已取消或已过期</strong>
              <div className="field-help" style={{ marginTop: 4 }}>
                当前订单已关闭，支付二维码已失效。如需继续充值，请关闭收银台后重新下单。
              </div>
            </div>
            <button type="button" className="dm-btn secondary sm" onClick={onClose}>
              关闭
            </button>
          </div>
        ) : currentOrder.status === 'refunded' ? (
          <div className="notice warn" data-testid="checkout-refunded-state">
            <div>
              <strong>订单已退款</strong>
              <div className="field-help" style={{ marginTop: 4 }}>
                该订单已完成退款处理，对应积分或会员权益已按规则扣回或取消。
              </div>
            </div>
            <button type="button" className="dm-btn secondary sm" onClick={onClose}>
              关闭
            </button>
          </div>
        ) : isSandbox ? (
          <div className="form-stack">
            <div className="notice warn" style={{ marginBottom: 0 }}>
              当前为 <strong>Sandbox 模拟支付通道</strong>，点击下方按钮即可模拟微信支付回调完成履约。
            </div>
            <button
              type="button"
              className="dm-btn gold"
              disabled={paying || cancelling}
              onClick={() => void handleSandboxPay()}
            >
              {paying ? '正在模拟支付…' : `一键模拟支付 ${fmtYuan(currentOrder.amount_fen)}`}
            </button>
            <div style={{ display: 'flex', gap: 8 }}>
              <button
                type="button"
                className="dm-btn secondary"
                style={{ flex: 1 }}
                disabled={paying || cancelling}
                data-testid="checkout-cancel-btn"
                onClick={() => void handleCancelOrder()}
              >
                {cancelling ? '取消中…' : '取消订单'}
              </button>
              <button
                type="button"
                className="dm-btn secondary"
                style={{ flex: 1 }}
                disabled={paying || cancelling}
                onClick={onClose}
              >
                稍后支付
              </button>
            </div>
          </div>
        ) : (
          <div className="form-stack" style={{ textAlign: 'center' }}>
            <div style={{ fontSize: 13, color: 'var(--muted)' }}>
              请使用微信扫描下方二维码完成支付（系统每 3 秒自动核验状态）
            </div>
            <div
              className="pill info"
              style={{ justifyContent: 'center' }}
              data-testid="checkout-countdown"
            >
              {remainingSec > 0
                ? `二维码剩余有效时间 ${fmtCountdown(remainingSec)}`
                : '二维码已超过有效时间，请核验订单状态或取消后重新下单'}
            </div>
            {qrDataUrl ? (
              <div className="qr-box">
                <img src={qrDataUrl} alt="微信支付二维码" />
              </div>
            ) : (
              <div className="ref-box mono" style={{ wordBreak: 'break-all', fontSize: 12 }}>
                {effectivePayUrl || '正在生成支付链接…'}
              </div>
            )}
            <div style={{ display: 'flex', gap: 8, justifyContent: 'center', flexWrap: 'wrap' }}>
              <button
                type="button"
                className="dm-btn sm"
                disabled={checking || cancelling}
                onClick={() => void handleManualSync()}
              >
                {checking ? '查单中…' : '我已完成支付，立即核验'}
              </button>
              <button
                type="button"
                className="dm-btn secondary sm"
                disabled={checking || cancelling}
                data-testid="checkout-cancel-btn"
                onClick={() => void handleCancelOrder()}
              >
                {cancelling ? '取消中…' : '取消订单'}
              </button>
              <button
                type="button"
                className="dm-btn secondary sm"
                disabled={cancelling}
                onClick={onClose}
              >
                关闭
              </button>
            </div>
          </div>
        )}
      </div>
    </div>
  );
}

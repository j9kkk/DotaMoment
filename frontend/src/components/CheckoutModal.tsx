import { useEffect, useState } from 'react';
import QRCode from 'qrcode';
import { getOrder, sandboxPayOrder } from '../api/billing';
import type { Order } from '../types/api';
import { ORDER_STATUS_TEXT, fmtISOTime, fmtYuan } from '../utils/format';

interface CheckoutModalProps {
  order: Order | null;
  payUrl: string;
  onClose: () => void;
  onPaid: (paidOrder: Order) => Promise<void> | void;
}

export function CheckoutModal({ order, payUrl, onClose, onPaid }: CheckoutModalProps) {
  const [currentOrder, setCurrentOrder] = useState<Order | null>(order);
  const [qrDataUrl, setQrDataUrl] = useState('');
  const [paying, setPaying] = useState(false);
  const [checking, setChecking] = useState(false);
  const [error, setError] = useState('');

  useEffect(() => {
    setCurrentOrder(order);
    setError('');
    setQrDataUrl('');
  }, [order]);

  const effectivePayUrl = payUrl || currentOrder?.pay_url || '';
  const isSandbox = currentOrder?.provider === 'sandbox' || currentOrder?.channel === 'sandbox';

  // 微信 Native 支付二维码离线生成
  useEffect(() => {
    if (!currentOrder || isSandbox || !effectivePayUrl || currentOrder.status !== 'pending') {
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
  }, [currentOrder, isSandbox, effectivePayUrl]);

  // 微信 Native 支付自动轮询主动查单 (?sync=1)
  useEffect(() => {
    if (!currentOrder || isSandbox || currentOrder.status !== 'pending') return;
    const timer = window.setInterval(async () => {
      try {
        const res = await getOrder(currentOrder.order_no, true);
        setCurrentOrder(res.order);
        if (res.order.status === 'paid') {
          window.clearInterval(timer);
          await onPaid(res.order);
        }
      } catch {
        // 忽略单次轮询网络抖动
      }
    }, 3000);
    return () => window.clearInterval(timer);
  }, [currentOrder, isSandbox, onPaid]);

  if (!currentOrder) return null;

  const handleSandboxPay = async () => {
    setError('');
    setPaying(true);
    try {
      const res = await sandboxPayOrder(currentOrder.order_no);
      setCurrentOrder(res.order);
      if (res.order.status === 'paid') {
        await onPaid(res.order);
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
      }
    } catch (e) {
      setError(e instanceof Error ? e.message : '查单失败');
    } finally {
      setChecking(false);
    }
  };

  return (
    <div
      className="modal-backdrop"
      role="dialog"
      aria-modal="true"
      aria-label="订单收银台"
      onClick={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div className="modal-card">
        <div className="modal-head">
          <h2>订单收银台</h2>
          <button type="button" className="modal-close" onClick={onClose} aria-label="关闭收银台">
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
          <div className="field-help">支付通道：{currentOrder.provider} / {currentOrder.channel}</div>
          <div className="field-help">过期时间：{fmtISOTime(currentOrder.expires_at)}</div>
        </div>

        {error && <div className="notice error">{error}</div>}

        {currentOrder.status === 'paid' ? (
          <div className="notice ok">
            <div>
              <strong>支付成功！</strong>权益与积分已实时到账。
            </div>
            <button type="button" className="sm" onClick={onClose}>
              完成
            </button>
          </div>
        ) : isSandbox ? (
          <div className="form-stack">
            <div className="notice warn" style={{ marginBottom: 0 }}>
              当前为 <strong>Sandbox 模拟支付通道</strong>，点击下方按钮即可模拟微信支付回调完成履约。
            </div>
            <button type="button" className="gold" disabled={paying} onClick={() => void handleSandboxPay()}>
              {paying ? '正在模拟支付…' : `一键模拟支付 ${fmtYuan(currentOrder.amount_fen)}`}
            </button>
            <button type="button" className="secondary" onClick={onClose}>
              稍后支付
            </button>
          </div>
        ) : (
          <div className="form-stack" style={{ textAlign: 'center' }}>
            <div style={{ fontSize: 13, color: 'var(--muted)' }}>
              请使用微信扫描下方二维码完成支付（系统每 3 秒自动核验状态）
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
            <div style={{ display: 'flex', gap: 8, justifyContent: 'center' }}>
              <button
                type="button"
                className="sm"
                disabled={checking}
                onClick={() => void handleManualSync()}
              >
                {checking ? '查单中…' : '我已完成支付，立即核验'}
              </button>
              <button type="button" className="secondary sm" onClick={onClose}>
                关闭
              </button>
            </div>
          </div>
        )}
      </div>
    </div>
  );
}

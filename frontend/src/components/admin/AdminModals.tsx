import { AlertTriangle } from 'lucide-react';
import type React from 'react';
import type { AdminUserItem } from '../../types/api';
import { fmtYuan, statusText } from '../../utils/format';
import type { DangerConfirmAction } from './adminUtils';

export function AdminAdjustCreditsModal({
  adjustUser,
  adjustDelta,
  adjustReason,
  adjustIdemKey,
  adjusting,
  adjustError,
  onChangeDelta,
  onChangeReason,
  onChangeIdemKey,
  onClose,
  onSubmit,
}: {
  adjustUser: AdminUserItem;
  adjustDelta: string;
  adjustReason: string;
  adjustIdemKey: string;
  adjusting: boolean;
  adjustError: string;
  onChangeDelta: (v: string) => void;
  onChangeReason: (v: string) => void;
  onChangeIdemKey: (v: string) => void;
  onClose: () => void;
  onSubmit: (e: React.FormEvent) => void;
}) {
  return (
    <div
      className="modal-backdrop"
      role="dialog"
      aria-modal="true"
      aria-label="管理员手工积分调账"
      data-testid="admin-adjust-modal"
      onClick={(e) => {
        if (e.target === e.currentTarget && !adjusting) onClose();
      }}
    >
      <div className="modal-card">
        <div className="modal-head">
          <h2>人工积分调账</h2>
          <button
            type="button"
            className="modal-close"
            disabled={adjusting}
            onClick={onClose}
            aria-label="关闭弹窗"
          >
            ×
          </button>
        </div>
        <div className="ref-box" style={{ marginBottom: 12 }}>
          <div>
            目标用户：<strong>{adjustUser.nickname || adjustUser.user_id}</strong>（
            <span className="mono">{adjustUser.user_id}</span>）
          </div>
          <div className="field-help">
            当前可用：{adjustUser.balance} 积分 · 冻结：{adjustUser.frozen} 积分
          </div>
        </div>
        {adjustError && (
          <div className="notice error" role="alert" data-testid="adjust-error">
            <span>{adjustError}</span>
          </div>
        )}
        <form noValidate className="form-stack" onSubmit={onSubmit}>
          <div>
            <label htmlFor="adj-delta">变动积分（正数加分，负数扣分）</label>
            <input
              id="adj-delta"
              type="number"
              value={adjustDelta}
              onChange={(e) => onChangeDelta(e.target.value)}
              required
            />
          </div>
          <div>
            <label htmlFor="adj-reason">调账原因</label>
            <input
              id="adj-reason"
              value={adjustReason}
              onChange={(e) => onChangeReason(e.target.value)}
              placeholder="如：补偿渲染失败"
              required
            />
          </div>
          <div>
            <label htmlFor="adj-idem">幂等键（可选，防重复提交）</label>
            <input
              id="adj-idem"
              value={adjustIdemKey}
              onChange={(e) => onChangeIdemKey(e.target.value)}
              placeholder="留空则由服务端自动生成"
            />
          </div>
          <div style={{ display: 'flex', gap: 8, justifyContent: 'flex-end' }}>
            <button type="button" className="dm-btn secondary" disabled={adjusting} onClick={onClose}>
              取消
            </button>
            <button type="submit" className="dm-btn" disabled={adjusting}>
              {adjusting ? '提交中…' : '确认调账'}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}

export function AdminDangerConfirmModal({
  confirmAction,
  confirmReason,
  confirmError,
  confirmSubmitting,
  onChangeReason,
  onClose,
  onConfirm,
}: {
  confirmAction: DangerConfirmAction;
  confirmReason: string;
  confirmError: string;
  confirmSubmitting: boolean;
  onChangeReason: (v: string) => void;
  onClose: () => void;
  onConfirm: () => void;
}) {
  const isRefund = confirmAction.kind === 'refund_order';
  const isCancelJob = confirmAction.kind === 'cancel_job';
  const isRole = confirmAction.kind === 'role';
  const isStatus = confirmAction.kind === 'status';

  let actionTitle = '';
  let confirmBtnLabel = '';
  let impactText = '';
  let subtitle = '高危管理操作 · 请核对目标信息';

  if (isRole) {
    const isPromote = confirmAction.user.role !== 'admin';
    actionTitle = isPromote ? '确认设为管理员？' : '确认撤销管理员权限？';
    confirmBtnLabel = isPromote ? '确认设为管理员' : '确认撤销管理员';
    impactText = isPromote
      ? '授予管理员权限后，该用户将拥有全站管理后台访问权、无限积分与最高渲染优先级，并可管理其他用户与订单。'
      : '撤销管理员权限后，该用户将立即降为普通用户，失去管理后台访问权限与无限积分特权。';
  } else if (isStatus) {
    const isBan = confirmAction.user.status !== 'banned';
    actionTitle = isBan ? '确认封禁该用户？' : '确认解封该用户？';
    confirmBtnLabel = isBan ? '确认封禁' : '确认解封';
    impactText = isBan
      ? '封禁后该用户将被立即强制踢出全部在线会话，无法登录或发起新的渲染与支付请求。'
      : '解封后该用户将恢复正常登录与积分使用权限。';
  } else if (isCancelJob) {
    actionTitle = '确认强制终止该任务？';
    confirmBtnLabel = '确认强制终止';
    subtitle = '高危任务干预 · 将退还冻结积分/配额';
    impactText =
      '强制终止后，任务将立即置为已终止状态，系统会自动退还该任务已冻结的积分或会员免扣配额，并写入审计日志。';
  } else {
    actionTitle = '确认执行订单退款？';
    confirmBtnLabel = '确认退款';
    subtitle = '不可逆资金逆向操作 · 理由必填';
    impactText =
      '退款后订单状态将变更为「已退款」，并原子扣回对应未消耗积分（不会扣成负数）或撤销关联会员订阅，同时记录安全审计日志。';
  }

  return (
    <div
      className="modal-backdrop"
      role="dialog"
      aria-modal="true"
      aria-label={actionTitle}
      data-testid="admin-danger-confirm-modal"
      onClick={(e) => {
        if (e.target === e.currentTarget && !confirmSubmitting) onClose();
      }}
    >
      <div className="modal-card !max-w-[480px]">
        <div className="modal-head">
          <div className="flex items-center gap-2.5">
            <span className="flex h-9 w-9 shrink-0 items-center justify-center rounded-xl border border-[#ef5350]/35 bg-[#ef5350]/15 text-[#ff8a87]">
              <AlertTriangle className="h-4 w-4" />
            </span>
            <div>
              <h2>{actionTitle}</h2>
              <p className="mt-0.5 mb-0 text-xs text-white/55">{subtitle}</p>
            </div>
          </div>
          <button
            type="button"
            className="modal-close"
            disabled={confirmSubmitting}
            onClick={onClose}
            aria-label="关闭确认弹窗"
          >
            ×
          </button>
        </div>

        <div className="ref-box" style={{ marginBottom: 12 }}>
          {(isRole || isStatus) && (
            <>
              <div>
                目标用户：
                <strong>{confirmAction.user.nickname || confirmAction.user.user_id}</strong>
                {confirmAction.user.email ? (
                  <>
                    {' '}
                    （<span className="mono">{confirmAction.user.email}</span>）
                  </>
                ) : null}
              </div>
              <div className="field-help mono">
                ID: {confirmAction.user.user_id} · 当前角色: {confirmAction.user.role} · 当前状态:{' '}
                {confirmAction.user.status}
              </div>
            </>
          )}
          {isCancelJob && (
            <>
              <div>
                目标任务：<strong className="mono">{confirmAction.job.job_id}</strong>
              </div>
              <div className="field-help mono">
                用户: {confirmAction.job.user_id || '—'} · Match #{confirmAction.job.match_id} ·
                状态: {statusText(confirmAction.job.status)}
              </div>
            </>
          )}
          {isRefund && (
            <>
              <div>
                退款订单：
                <strong className="mono">{confirmAction.order.order_no}</strong>（
                {confirmAction.order.title}）
              </div>
              <div className="field-help mono">
                用户: {confirmAction.order.user_id} · 金额: {fmtYuan(confirmAction.order.amount_fen)}
              </div>
            </>
          )}
        </div>

        <div className="rounded-xl border border-[#ef5350]/35 bg-[#ef5350]/10 px-3.5 py-2.5 text-xs leading-relaxed text-[#ffb3b1]">
          {impactText}
        </div>

        <div className="mt-3">
          <label
            htmlFor="admin-danger-reason"
            className="mb-1 block text-xs font-semibold text-white/80"
          >
            操作理由{isRefund ? '（必填）' : '（选填，提交后端审计留痕）'}
          </label>
          <input
            id="admin-danger-reason"
            data-testid="admin-danger-reason-input"
            value={confirmReason}
            disabled={confirmSubmitting}
            maxLength={200}
            onChange={(e) => onChangeReason(e.target.value)}
            placeholder={
              isRefund
                ? '请填写退款原因（如：用户误购积分包申请退款）'
                : '可选填写操作原因，将记入安全审计日志'
            }
          />
        </div>

        {confirmError && (
          <div className="notice error mt-3" role="alert" data-testid="admin-danger-error">
            <span>{confirmError}</span>
          </div>
        )}

        <div className="modal-foot">
          <span className="hint">操作将写入安全审计日志</span>
          <div className="flex items-center gap-2">
            <button
              type="button"
              className="dm-btn secondary sm"
              disabled={confirmSubmitting}
              onClick={onClose}
            >
              取消
            </button>
            <button
              type="button"
              className="dm-btn sm"
              disabled={confirmSubmitting}
              data-testid="admin-danger-confirm-btn"
              onClick={onConfirm}
            >
              {confirmSubmitting ? '提交中…' : confirmBtnLabel}
            </button>
          </div>
        </div>
      </div>
    </div>
  );
}

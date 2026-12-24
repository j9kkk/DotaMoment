import type { AdminJobItem, AdminUserItem, Order } from '../../types/api';

export type AdminTab = 'jobs' | 'orders' | 'users' | 'promos' | 'funnel' | 'audit';

export type DangerConfirmAction =
  | { kind: 'role'; user: AdminUserItem }
  | { kind: 'status'; user: AdminUserItem }
  | { kind: 'cancel_job'; job: AdminJobItem }
  | { kind: 'refund_order'; order: Order };

export const PAGE_SIZE = 20;

export const AUDIT_ACTION_LABELS: Record<string, string> = {
  register: '邮箱注册',
  login: '邮箱登录',
  reset_password: '密码重置',
  update_email: '修改主邮箱',
  update_password: '修改密码',
  update_phone: '修改手机号',
  update_profile: '修改资料',
  bind_wechat: '绑定微信',
  unbind_wechat: '解绑微信',
  revoke_session: '下线单设备',
  revoke_other_sessions: '下线其他设备',
  delete_account: '自助注销',
  admin_adjust_credits: '人工调账',
  admin_update_status: '封禁/解封',
  admin_update_role: '角色变更',
  order_refund: '订单退款',
  admin_order_refund: '订单退款',
  admin_job_cancel: '强制终止任务',
  admin_job_feature: '广场精选运营',
  admin_promo_create: '创建活动码',
  admin_promo_update: '更新活动码',
};

export const BUILTIN_TEMPLATE_NAMES: Record<string, string> = {
  'esports-clean-16x9': '电竞简洁风 (16:9)',
  'cinema-combat-16x9': '电影级战斗混剪 (16:9)',
  'douyin-headline-9x16': '抖音爆款大字报 (9:16)',
  'combat-rush-9x16': '极速高能战斗剪辑 (9:16)',
  'phonk-montage-9x16': 'Phonk 暗黑踩点 (9:16)',
  'vertical-hype-9x16': '竖屏高燃风 (9:16)',
};

export const SOURCE_LABELS: Record<string, string> = {
  web: 'Web 网页端',
  miniprogram: '微信小程序',
  share: '分享页裂变',
};

export const CAPABILITY_LABELS: Record<string, string> = {
  full: '全能节点',
  gpu_record: 'GPU 录制',
  compose_only: 'CPU 合成',
};

export function auditResultPillClass(result: string): string {
  const norm = String(result || '').toLowerCase();
  if (norm === 'ok' || norm === 'success') return 'ok';
  if (norm === 'locked' || norm === 'blocked' || norm === 'denied') return 'warn';
  if (norm === 'fail' || norm === 'failed' || norm === 'error') return 'bad';
  return 'neutral';
}

export function fmtRate(rate: number): string {
  const n = Number(rate);
  if (!Number.isFinite(n) || n <= 0) return '0.0%';
  return `${(n * 100).toFixed(1)}%`;
}

export function fmtBytesGiB(bytes: number): string {
  const n = Number(bytes);
  if (!Number.isFinite(n) || n <= 0) return '—';
  const gib = n / (1024 * 1024 * 1024);
  return `${gib.toFixed(1)} GiB`;
}

export function PaginationBar({
  page,
  pageSize,
  total,
  loading,
  testId,
  onPageChange,
}: {
  page: number;
  pageSize: number;
  total: number;
  loading: boolean;
  testId: string;
  onPageChange: (nextPage: number) => void;
}) {
  const totalPages = Math.max(1, Math.ceil(total / pageSize));
  const hasPrev = page > 0;
  const hasNext = (page + 1) * pageSize < total;

  return (
    <div
      className="mt-3 flex flex-wrap items-center justify-between gap-2 border-t border-white/8 pt-3 text-xs text-white/65"
      data-testid={`pagination-${testId}`}
    >
      <span className="dm-tnum">
        第 <strong className="text-white">{page + 1}</strong> / {totalPages} 页 · 共{' '}
        <strong className="text-white">{total}</strong> 条
      </span>
      <div className="flex items-center gap-2">
        <button
          type="button"
          className="dm-btn secondary sm"
          disabled={!hasPrev || loading}
          onClick={() => onPageChange(Math.max(0, page - 1))}
        >
          上一页
        </button>
        <button
          type="button"
          className="dm-btn secondary sm"
          disabled={!hasNext || loading}
          onClick={() => onPageChange(page + 1)}
        >
          下一页
        </button>
      </div>
    </div>
  );
}

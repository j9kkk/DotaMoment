import { Link } from 'react-router-dom';
import type { PolicyDecision } from '../types/api';

interface CostPreviewBarProps {
  authEnabled: boolean;
  decision: PolicyDecision | null;
  loading: boolean;
  error?: string;
  onOpenLogin: () => void;
}

export function CostPreviewBar({
  authEnabled,
  decision,
  loading,
  error,
  onOpenLogin,
}: CostPreviewBarProps) {
  if (!authEnabled) {
    return (
      <div className="cost-bar" data-testid="cost-preview-bar">
        <div className="cost-bar-left">
          <div className="cost-bar-head">
            <span className="pill ok">开源免费模式</span>
            <span className="cost-amount">预计消耗 0 积分</span>
            {decision?.has_master_tape && <span className="pill info">命中母带秒级重剪</span>}
          </div>
          <div className="cost-breakdown">当前服务端未开启鉴权计费，所有模板与画质均无门槛可用。</div>
        </div>
      </div>
    );
  }

  if (loading && !decision) {
    return (
      <div className="cost-bar" data-testid="cost-preview-bar">
        <div className="cost-bar-left">
          <span className="page-sub">正在计算本次渲染预计消耗…</span>
        </div>
      </div>
    );
  }

  if (error && !decision) {
    return (
      <div className="cost-bar" data-testid="cost-preview-bar">
        <div className="cost-bar-left">
          <span className="err" style={{ marginTop: 0 }}>
            计费预估暂不可用：{error}
          </span>
        </div>
      </div>
    );
  }

  if (!decision) return null;

  const isBlocked = !decision.allowed;
  const isVip = decision.plan_used === 'creator_sub' || decision.plan_used === 'admin';
  const needLogin =
    decision.denial_code === 'FEATURE_REQUIRES_LOGIN' ||
    decision.denial_code === 'GUEST_QUOTA_EXCEEDED';
  const needTopup = decision.denial_code === 'INSUFFICIENT_CREDITS';

  return (
    <div
      className={`cost-bar${isBlocked ? ' blocked' : isVip ? ' vip' : ''}`}
      data-testid="cost-preview-bar"
    >
      <div className="cost-bar-left">
        <div className="cost-bar-head">
          {decision.plan_used === 'creator_sub' && (
            <span className="pill gold">★ 创作者会员 · VIP 优先插队</span>
          )}
          {decision.plan_used === 'admin' && (
            <span className="pill gold">★ 管理员最高权限 · 无限积分</span>
          )}
          {decision.plan_used === 'guest' && <span className="pill info">访客免费体验</span>}
          {decision.plan_used === 'credits' && <span className="pill info">积分计费</span>}

          {decision.has_master_tape && <span className="pill ok">命中母带缓存 · 3 折重合成</span>}

          <span className="cost-amount">
            {decision.plan_used === 'admin' || decision.unlimited_credits
              ? '本次 0 积分（无限额度 · VIP 最高优先级 · 限流豁免）'
              : decision.billing_mode === 'sub_quota'
                ? `本次免扣点（月卡余量 ${decision.sub_quota_remaining} 次）`
                : decision.billing_mode === 'guest_quota'
                  ? '本次 0 积分（消耗 1 次访客体验额度）'
                  : `预计消耗 ${decision.cost_credits} 积分`}
          </span>

          {decision.billing_mode === 'credits' && (
            <span className="pill neutral">当前可用 {decision.available_credits} 积分</span>
          )}
        </div>

        {decision.breakdown && decision.breakdown.length > 0 && (
          <div className="cost-breakdown">
            {decision.breakdown.map((item) => (
              <span key={`${item.code}-${item.label}`} className="cost-breakdown-item">
                {item.label}: {item.credits >= 0 ? `+${item.credits}` : item.credits} 积分
              </span>
            ))}
          </div>
        )}

        {isBlocked && (
          <div className="err" style={{ marginTop: 2 }}>
            {decision.denial_message ||
              (decision.denial_code === 'FEATURE_REQUIRES_LOGIN'
                ? '该高级功能需登录后使用'
                : decision.denial_code === 'GUEST_QUOTA_EXCEEDED'
                  ? '今日访客免费体验次数已用完，登录即可获赠积分继续生成'
                  : '积分余额不足，请充值积分或开通创作者月卡')}
          </div>
        )}
      </div>

      <div className="cost-bar-actions">
        {needLogin && (
          <button type="button" className="sm" onClick={onOpenLogin}>
            立即登录解锁
          </button>
        )}
        {needTopup && (
          <Link to="/billing" className="btn gold sm">
            前往充值 / 开月卡
          </Link>
        )}
      </div>
    </div>
  );
}

import { AlertTriangle, Clock, Crown, Sparkles, Zap } from 'lucide-react';
import { Link } from 'react-router-dom';
import type { AuthStatus } from '../context/AuthContext';
import type { PolicyDecision, QueueEstimate } from '../types/api';
import { cn } from '../utils/cn';
import { buildBillingHref, formatEta } from '../utils/format';

export function QueueEstimateStrip({
  queueEstimate,
  showVipUpsell = false,
}: {
  queueEstimate?: QueueEstimate | null;
  showVipUpsell?: boolean;
}) {
  if (!queueEstimate) return null;
  const offline = queueEstimate.load_level === 'offline' || !queueEstimate.worker_online;
  const etaStart = formatEta(queueEstimate.eta_start_sec);
  const etaDone = formatEta(queueEstimate.eta_done_sec);
  const vipDone = queueEstimate.vip_eta_done_sec ? formatEta(queueEstimate.vip_eta_done_sec) : '';
  const isIdle = !offline && queueEstimate.ahead_total === 0;

  return (
    <div
      className={cn(
        'mt-2.5 flex flex-wrap items-center justify-between gap-2 rounded-lg border px-2.5 py-1.5 text-[11px] dm-tnum',
        offline
          ? 'border-[#f0b849]/35 bg-[#f0b849]/10 text-[#f6d383]'
          : isIdle
            ? 'border-[#30d18d]/25 bg-[#30d18d]/8 text-[#9ff0c8]'
            : 'border-white/10 bg-black/30 text-white/75',
      )}
      data-testid="queue-estimate-strip"
    >
      <span className="inline-flex items-center gap-1.5">
        <Clock className="h-3.5 w-3.5 shrink-0" />
        {offline ? (
          <span>渲染节点暂时离线 · 提交后将安全保留在队列中，恢复后自动制作</span>
        ) : isIdle ? (
          <span>
            当前渲染队列空闲 · 预计 <strong className="text-white">{etaDone || '约 2 分钟'}</strong> 出片
          </span>
        ) : (
          <span>
            当前前方 <strong className="text-white">{queueEstimate.ahead_total}</strong> 个任务
            {queueEstimate.rendering_count > 0 ? `（${queueEstimate.rendering_count} 个渲染中）` : ''}
            {etaStart ? ` · 预计等待 ${etaStart}` : ''}
            {etaDone ? ` · ${etaDone} 出片` : ''}
          </span>
        )}
      </span>
      {!offline && showVipUpsell && vipDone && (
        <span className="text-[10.5px] font-semibold text-[#f0b849]">
          ★ 会员插队可缩短至 {vipDone}
        </span>
      )}
    </div>
  );
}

interface CostPreviewBarProps {
  authEnabled: boolean;
  authStatus?: AuthStatus;
  decision: PolicyDecision | null;
  loading: boolean;
  error?: string;
  onOpenLogin: () => void;
}

export function CostPreviewBar({
  authEnabled,
  authStatus = 'ready',
  decision,
  loading,
  error,
  onOpenLogin,
}: CostPreviewBarProps) {
  if (authStatus === 'loading') {
    return (
      <div
        className="rounded-xl border border-white/10 bg-[#0c0e14] p-3.5 text-xs text-white/60"
        data-testid="cost-preview-bar"
      >
        正在同步账号状态与计费模式…
      </div>
    );
  }

  if (authStatus === 'error') {
    return (
      <div
        className="rounded-xl border border-[#ef5350]/35 bg-[#241115]/70 p-3.5 text-xs text-[#ffb3b1]"
        data-testid="cost-preview-bar"
      >
        账号服务连接异常，计费预估暂不可用，请点击顶部横幅重试连接。
      </div>
    );
  }

  if (!authEnabled) {
    return (
      <div
        className="rounded-xl border border-[#30d18d]/30 bg-[#0d1d17]/80 p-3.5"
        data-testid="cost-preview-bar"
      >
        <div className="flex flex-wrap items-center gap-2">
          <span className="pill ok">开源免费模式</span>
          <span className="text-sm font-bold text-white dm-tnum">预计消耗 0 积分</span>
          {decision?.has_master_tape && <span className="pill info">命中母带秒级重剪</span>}
        </div>
        <div className="mt-1.5 text-xs text-white/60">
          当前服务端未开启鉴权计费，所有模板与画质均无门槛可用。
        </div>
        <QueueEstimateStrip queueEstimate={decision?.queue_estimate} />
      </div>
    );
  }

  if (loading && !decision) {
    return (
      <div
        className="rounded-xl border border-white/10 bg-[#0c0e14] p-3.5 text-xs text-white/60"
        data-testid="cost-preview-bar"
      >
        正在计算本次渲染预计消耗…
      </div>
    );
  }

  if (error && !decision) {
    return (
      <div
        className="rounded-xl border border-[#ef5350]/35 bg-[#241115]/70 p-3.5 text-xs text-[#ffb3b1]"
        data-testid="cost-preview-bar"
      >
        计费预估暂不可用：{error}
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
      className={cn(
        'rounded-xl border p-3.5 transition-colors',
        isBlocked
          ? 'border-[#ef5350]/45 bg-[#221014]/85'
          : isVip
            ? 'border-[#f0b849]/40 bg-gradient-to-br from-[#211a0e]/80 to-[#0d0f16]'
            : 'border-white/10 bg-[#0c0e14]/90',
      )}
      data-testid="cost-preview-bar"
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-1.5">
          {decision.plan_used === 'creator_sub' && (
            <span className="pill gold">
              <Crown className="h-3 w-3" />★ 创作者会员 · VIP 优先插队
            </span>
          )}
          {decision.plan_used === 'admin' && (
            <span className="pill gold">★ 管理员最高权限 · 无限积分</span>
          )}
          {decision.plan_used === 'guest' && (
            <span className="pill info">
              <Sparkles className="h-3 w-3" />
              访客免费体验
            </span>
          )}
          {decision.plan_used === 'credits' && (
            <span className="pill info">
              <Zap className="h-3 w-3" />
              积分计费
            </span>
          )}
          {decision.has_master_tape && <span className="pill ok">命中母带缓存 · 3 折重合成</span>}
        </div>

        {decision.billing_mode === 'credits' && (
          <span className="text-[11px] text-white/60 dm-tnum">
            可用 <strong className="text-white">{decision.available_credits}</strong> 积分
          </span>
        )}
      </div>

      <div className="mt-2 text-sm font-extrabold text-white dm-tnum">
        {decision.plan_used === 'admin' || decision.unlimited_credits
          ? '本次 0 积分（无限额度 · VIP 最高优先级 · 限流豁免）'
          : decision.billing_mode === 'sub_quota'
            ? `本次免扣点（月卡余量 ${decision.sub_quota_remaining} 次）`
            : decision.billing_mode === 'guest_quota'
              ? '本次 0 积分（消耗 1 次访客体验额度）'
              : `预计消耗 ${decision.cost_credits} 积分`}
      </div>

      {decision.breakdown && decision.breakdown.length > 0 && (
        <div className="mt-2 flex flex-wrap gap-1.5">
          {decision.breakdown.map((item) => (
            <span
              key={`${item.code}-${item.label}`}
              className="rounded-md border border-white/8 bg-black/35 px-2 py-0.5 text-[11px] text-white/65 dm-tnum"
            >
              {item.label}: {item.credits >= 0 ? `+${item.credits}` : item.credits} 积分
            </span>
          ))}
        </div>
      )}

      <QueueEstimateStrip queueEstimate={decision.queue_estimate} showVipUpsell={!isVip} />

      {isBlocked && (
        <div className="mt-2.5 flex flex-wrap items-center justify-between gap-2 border-t border-white/10 pt-2.5">
          <div className="flex items-center gap-1.5 text-xs text-[#ff9390]">
            <AlertTriangle className="h-3.5 w-3.5 shrink-0" />
            <span>
              {decision.denial_message ||
                (decision.denial_code === 'FEATURE_REQUIRES_LOGIN'
                  ? '该高级功能需登录后使用'
                  : decision.denial_code === 'GUEST_QUOTA_EXCEEDED'
                    ? '今日访客免费体验次数已用完，登录即可获赠积分继续生成'
                    : '积分余额不足，请充值积分或开通创作者月卡')}
            </span>
          </div>

          {needLogin && (
            <button type="button" className="dm-btn sm" onClick={onOpenLogin}>
              立即登录解锁
            </button>
          )}
          {needTopup && (
            <Link
              to={buildBillingHref({
                from: 'studio',
                need:
                  decision.cost_credits > decision.available_credits
                    ? decision.cost_credits - decision.available_credits
                    : undefined,
              })}
              className="btn gold sm"
            >
              前往充值 / 开月卡
            </Link>
          )}
        </div>
      )}
    </div>
  );
}

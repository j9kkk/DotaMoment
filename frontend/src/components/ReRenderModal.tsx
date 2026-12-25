import { AlertTriangle, Check, Crown, Layers, Sparkles, X } from 'lucide-react';
import { useEffect, useMemo, useState } from 'react';
import { Link } from 'react-router-dom';
import { estimateJobCost } from '../api/billing';
import { ApiError } from '../api/client';
import { useAuth } from '../context/AuthContext';
import { useCatalog } from '../services/catalog';
import { formatBgmLabel, useBgmCatalog } from '../services/templates';
import type { Job, PolicyDecision, Template } from '../types/api';
import { cn } from '../utils/cn';
import {
  QUALITY_TEXT,
  buildBillingHref,
  heroDisplay,
  isSafeURL,
} from '../utils/format';

interface ReRenderModalProps {
  open: boolean;
  job: Job | null;
  templates: Template[];
  premiumTemplateIds?: string[];
  onClose: () => void;
  onConfirm: (job: Job, targetTemplateId: string) => Promise<void>;
}

export function ReRenderModal({
  open,
  job,
  templates,
  premiumTemplateIds = [],
  onClose,
  onConfirm,
}: ReRenderModalProps) {
  const { auth, openAuthModal } = useAuth();
  useCatalog();
  const bgmCatalog = useBgmCatalog();
  const otherTemplates = useMemo(
    () => (job ? templates.filter((t) => t.id !== job.template_id) : []),
    [job, templates],
  );

  const [selectedId, setSelectedId] = useState<string>('');
  const [estimate, setEstimate] = useState<PolicyDecision | null>(null);
  const [estLoading, setEstLoading] = useState(false);
  const [estError, setEstError] = useState('');
  const [submitting, setSubmitting] = useState(false);
  const [submitError, setSubmitError] = useState<{
    message: string;
    code?: string;
    needCredits?: number;
  } | null>(null);

  const premiumSet = useMemo(() => new Set(premiumTemplateIds), [premiumTemplateIds]);

  useEffect(() => {
    if (!open || !job) return;
    setSelectedId(otherTemplates[0]?.id || '');
    setEstimate(null);
    setEstError('');
    setSubmitting(false);
    setSubmitError(null);
  }, [open, job, otherTemplates]);

  useEffect(() => {
    if (!open || !job || !selectedId) return;
    setEstimate(null);
    setEstError('');
    if (!auth.auth_enabled) {
      setEstLoading(false);
      return;
    }

    const controller = new AbortController();
    setEstLoading(true);
    const ro = job.render_options;

    estimateJobCost(
      {
        match_id: job.match_id,
        steam32_id: job.steam32_id,
        template_id: selectedId,
        quality: ro?.quality || 'social',
        bgm: typeof ro?.bgm === 'string' ? ro.bgm : '',
        watermark: typeof ro?.watermark === 'boolean' ? ro.watermark : undefined,
        show_callout: typeof ro?.show_callout === 'boolean' ? ro.show_callout : undefined,
        custom_tag: ro?.custom_tag || undefined,
        custom_clips:
          ro?.custom_clips && ro.custom_clips.length > 0 ? ro.custom_clips : undefined,
        clip_source: ro?.clip_source || undefined,
      },
      controller.signal,
    )
      .then((res) => setEstimate(res))
      .catch((e) => {
        if (e instanceof Error && e.name === 'AbortError') return;
        setEstError(e instanceof Error ? e.message : '费用预估失败');
      })
      .finally(() => {
        if (!controller.signal.aborted) setEstLoading(false);
      });

    return () => controller.abort();
  }, [open, job, selectedId, auth.auth_enabled]);

  useEffect(() => {
    if (!open) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape' && !submitting) {
        onClose();
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [open, submitting, onClose]);

  if (!open || !job) return null;

  const currentTpl = templates.find((t) => t.id === job.template_id);
  const targetTpl = otherTemplates.find((t) => t.id === selectedId);
  const hero = heroDisplay(job.highlights) || `比赛 #${job.match_id}`;
  const blocked = Boolean(auth.auth_enabled && estimate && !estimate.allowed);
  const ro = job.render_options;
  const inheritedQualityLabel = QUALITY_TEXT[ro?.quality || 'social'] || ro?.quality || '社交版';
  const inheritedBgmKey = typeof ro?.bgm === 'string' ? ro.bgm : '';
  const inheritedBgmLabel = formatBgmLabel(inheritedBgmKey, bgmCatalog);
  const inheritedWatermarkLabel =
    ro?.watermark === false ? '无水印' : ro?.watermark === true ? '带品牌水印' : '默认';
  const inheritedCalloutLabel =
    ro?.show_callout === false ? '关闭' : ro?.show_callout === true ? '开启' : '跟随模板';
  const inheritedCustomTagLabel = ro?.custom_tag?.trim() ? ro.custom_tag.trim() : '无';
  const inheritedClipModeLabel =
    ro?.custom_clips && ro.custom_clips.length > 0
      ? ro.clip_source === 'preview'
        ? `预览选片（${ro.custom_clips.length} 段）`
        : `自定义片段（${ro.custom_clips.length} 段）`
      : '自动高光识别';

  const handleConfirm = async () => {
    if (!selectedId || submitting || blocked || estLoading || Boolean(estError)) return;
    setSubmitting(true);
    setSubmitError(null);
    try {
      await onConfirm(job, selectedId);
      onClose();
    } catch (e) {
      if (e instanceof ApiError) {
        const needCredits =
          e.code === 'INSUFFICIENT_CREDITS' &&
          e.requiredCredits != null &&
          e.availableCredits != null
            ? Math.max(1, e.requiredCredits - e.availableCredits)
            : undefined;
        const detail =
          e.code === 'INSUFFICIENT_CREDITS' &&
          e.requiredCredits != null &&
          e.availableCredits != null
            ? `（需 ${e.requiredCredits} 积分，当前可用 ${e.availableCredits} 积分）`
            : '';
        setSubmitError({
          message: `换模板重剪失败：${e.message}${detail}`,
          code: e.code,
          needCredits,
        });
      } else {
        setSubmitError({
          message: `换模板重剪失败：${e instanceof Error ? e.message : '未知错误'}`,
        });
      }
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <div
      className="modal-backdrop"
      role="dialog"
      aria-modal="true"
      aria-label="换模板重剪确认"
      data-testid="rerender-confirm-modal"
      onClick={(e) => {
        if (e.target === e.currentTarget && !submitting) onClose();
      }}
    >
      <div className="modal !max-w-[680px]">
        <div className="modal-head">
          <div>
            <div className="flex items-center gap-2">
              <Layers className="h-4 w-4 text-[#f0b849]" />
              <h2>换模板重剪 · 二次确认</h2>
            </div>
            <p className="mt-0.5 mb-0 text-xs text-white/55">
              {hero}（当前：{currentTpl?.name || job.template_id}）· 自动复用干净母带，秒级重新合成
            </p>
          </div>
          <button
            type="button"
            className="modal-close"
            aria-label="关闭换模板重剪弹窗"
            disabled={submitting}
            onClick={onClose}
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        {otherTemplates.length === 0 ? (
          <div className="empty">暂无其他可切换的模板。</div>
        ) : (
          <>
            <div className="mb-2 text-xs font-semibold text-white/70">请选择目标模板</div>
            <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-3">
              {otherTemplates.map((tpl) => {
                const active = tpl.id === selectedId;
                const isPro = Boolean(tpl.is_premium) || premiumSet.has(tpl.id);
                return (
                  <button
                    key={tpl.id}
                    type="button"
                    onClick={() => {
                      if (tpl.id !== selectedId) {
                        setEstimate(null);
                        setEstError('');
                        setSubmitError(null);
                        setSelectedId(tpl.id);
                      }
                    }}
                    className={cn(
                      'flex flex-col overflow-hidden rounded-xl border bg-[#08090e] p-0 text-left transition cursor-pointer',
                      active
                        ? 'border-[#e5484d] shadow-[0_0_0_1px_rgba(229,72,77,0.45)]'
                        : 'border-white/8 hover:border-white/25',
                    )}
                  >
                    <div className="relative aspect-video w-full overflow-hidden bg-black">
                      {tpl.poster_url && isSafeURL(tpl.poster_url) ? (
                        <img
                          src={tpl.poster_url}
                          alt={tpl.name}
                          className={cn(
                            'h-full w-full object-cover',
                            tpl.aspect === '9:16' && 'object-top',
                          )}
                        />
                      ) : (
                        <div className="flex h-full items-center justify-center text-[11px] text-white/45">
                          {tpl.aspect}
                        </div>
                      )}
                      <span className="absolute left-1.5 top-1.5 rounded bg-black/75 px-1.5 py-0.5 text-[9px] font-bold text-white">
                        {tpl.aspect}
                      </span>
                      {isPro && (
                        <span className="absolute right-1.5 top-1.5 inline-flex items-center gap-0.5 rounded bg-[#f0b849] px-1.5 py-0.5 text-[9px] font-extrabold text-[#07080c]">
                          <Crown className="h-2.5 w-2.5" /> PRO
                        </span>
                      )}
                      {active && (
                        <span className="absolute bottom-1.5 right-1.5 flex h-5 w-5 items-center justify-center rounded-full bg-[#e5484d] text-white shadow">
                          <Check className="h-3 w-3" />
                        </span>
                      )}
                    </div>
                    <div className="p-2.5">
                      <div className="truncate text-xs font-bold text-white">{tpl.name}</div>
                      <div className="mt-0.5 line-clamp-2 text-[10px] leading-relaxed text-white/50">
                        {tpl.description || `${tpl.width}×${tpl.height}`}
                      </div>
                    </div>
                  </button>
                );
              })}
            </div>

            {/* 原任务继承参数摘要 */}
            <div
              className="mt-4 rounded-xl border border-white/10 bg-[#08090e] p-3"
              data-testid="rerender-inherited-params"
            >
              <div className="mb-2 text-[11px] font-semibold text-white/65">
                本次重剪将严格继承原任务参数
              </div>
              <div className="flex flex-wrap gap-1.5 text-[11px]">
                <span className="pill neutral">画质：{inheritedQualityLabel}</span>
                <span className="pill neutral">BGM：{inheritedBgmLabel}</span>
                <span className="pill neutral">水印：{inheritedWatermarkLabel}</span>
                <span className="pill neutral">解说条：{inheritedCalloutLabel}</span>
                <span className="pill neutral">角标：{inheritedCustomTagLabel}</span>
                <span className="pill info">片段：{inheritedClipModeLabel}</span>
              </div>
            </div>

            {/* 费用实时核对条 */}
            <div
              className={cn(
                'mt-4 rounded-xl border p-3.5',
                blocked
                  ? 'border-[#ef5350]/45 bg-[#221014]/85'
                  : 'border-[#f0b849]/30 bg-[#141720]/90',
              )}
              data-testid="rerender-cost-summary"
            >
              {!auth.auth_enabled ? (
                <div className="flex items-center justify-between text-xs">
                  <span className="text-white/75">本地开放模式 · 换模板重剪</span>
                  <strong className="text-sm text-[#30d18d]">0 积分</strong>
                </div>
              ) : estLoading ? (
                <div className="text-xs text-white/60">正在核算本次换模板重剪所需积分…</div>
              ) : estError ? (
                <div className="text-xs text-[#ff9390]">{estError}</div>
              ) : estimate ? (
                <div className="space-y-1.5">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <Sparkles className="h-3.5 w-3.5 text-[#f0b849]" />
                      <span className="text-xs font-semibold text-white">
                        目标：{targetTpl?.name || selectedId}
                      </span>
                      {estimate.has_master_tape && (
                        <span className="pill ok">已命中母带 · 3 折重合成</span>
                      )}
                    </div>
                    <span className="text-sm font-extrabold text-white dm-tnum">
                      {estimate.plan_used === 'admin' || estimate.unlimited_credits
                        ? '0 积分（管理员无限额度）'
                        : estimate.billing_mode === 'sub_quota'
                          ? `月卡免扣点（剩 ${estimate.sub_quota_remaining} 次）`
                          : estimate.billing_mode === 'guest_quota'
                            ? '0 积分（消耗 1 次体验额度）'
                            : `预计消耗 ${estimate.cost_credits} 积分`}
                    </span>
                  </div>

                  {estimate.billing_mode === 'credits' && (
                    <div className="text-[11px] text-white/55 dm-tnum">
                      当前可用余额：{estimate.available_credits} 积分 · 失败或主动终止均全额退还
                    </div>
                  )}

                  {Array.isArray(estimate.breakdown) && estimate.breakdown.length > 0 && (
                    <div
                      className="mt-1.5 flex flex-wrap gap-1.5"
                      data-testid="rerender-cost-breakdown"
                    >
                      {estimate.breakdown.map((item) => (
                        <span
                          key={`${item.code}-${item.label}`}
                          className="rounded-md border border-white/8 bg-black/35 px-2 py-0.5 text-[11px] text-white/65 dm-tnum"
                        >
                          {item.label}: {item.credits >= 0 ? `+${item.credits}` : item.credits} 积分
                        </span>
                      ))}
                    </div>
                  )}

                  {blocked && (
                    <div className="mt-2 flex flex-wrap items-center justify-between gap-2 border-t border-white/10 pt-2 text-xs text-[#ff9390]">
                      <span className="inline-flex items-center gap-1.5">
                        <AlertTriangle className="h-3.5 w-3.5" />
                        {estimate.denial_message || '当前余额或权益不足'}
                      </span>
                      {estimate.denial_code === 'INSUFFICIENT_CREDITS' ? (
                        <Link
                          to={buildBillingHref({
                            from: 'studio',
                            need:
                              estimate.cost_credits > estimate.available_credits
                                ? estimate.cost_credits - estimate.available_credits
                                : undefined,
                          })}
                          className="btn gold sm"
                          onClick={onClose}
                        >
                          去充值 / 开月卡
                        </Link>
                      ) : (
                        <button
                          type="button"
                          className="dm-btn sm"
                          onClick={() => {
                            onClose();
                            openAuthModal('login');
                          }}
                        >
                          立即登录
                        </button>
                      )}
                    </div>
                  )}
                </div>
              ) : null}
            </div>

            {submitError && (
              <div
                className="mt-3 flex flex-wrap items-center justify-between gap-2.5 rounded-xl border border-[#ef5350]/45 bg-[#2a1216]/90 px-3.5 py-2.5 text-xs text-[#ffb3b1]"
                role="alert"
                data-testid="rerender-submit-error"
              >
                <span className="inline-flex items-center gap-1.5">
                  <AlertTriangle className="h-3.5 w-3.5 shrink-0 text-[#ff8a87]" />
                  <span>{submitError.message}</span>
                </span>
                {(submitError.code === 'INSUFFICIENT_CREDITS' ||
                  submitError.code === 'SUBSCRIPTION_REQUIRED') && (
                  <Link
                    to={buildBillingHref({ from: 'studio', need: submitError.needCredits })}
                    className="btn gold sm"
                    onClick={onClose}
                  >
                    去充值 / 开通会员
                  </Link>
                )}
                {(submitError.code === 'FEATURE_REQUIRES_LOGIN' ||
                  submitError.code === 'GUEST_QUOTA_EXCEEDED') && (
                  <button
                    type="button"
                    className="dm-btn sm"
                    onClick={() => {
                      onClose();
                      openAuthModal('login');
                    }}
                  >
                    立即登录
                  </button>
                )}
              </div>
            )}

            <div className="modal-foot">
              <span className="hint">确认后将新建一条重剪任务，不影响原成片</span>
              <div className="flex gap-2">
                <button
                  type="button"
                  className="dm-btn secondary sm"
                  disabled={submitting}
                  onClick={onClose}
                >
                  取消
                </button>
                <button
                  type="button"
                  className="dm-btn sm"
                  disabled={!selectedId || submitting || blocked || estLoading || Boolean(estError)}
                  onClick={() => void handleConfirm()}
                >
                  {submitting ? '提交重剪中…' : '确认换模板重剪'}
                </button>
              </div>
            </div>
          </>
        )}
      </div>
    </div>
  );
}

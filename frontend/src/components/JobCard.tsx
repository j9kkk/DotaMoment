import {
  AlertCircle,
  AlertTriangle,
  Ban,
  Check,
  Clock,
  Download,
  ExternalLink,
  Eye,
  Film,
  Globe,
  Heart,
  Layers,
  Loader2,
  Play,
  RefreshCw,
  RotateCcw,
  ScanSearch,
  Share2,
  Sparkles,
  Square,
  Star,
  Trash2,
  Video,
  X,
} from 'lucide-react';
import { useEffect, useState } from 'react';
import { createPortal } from 'react-dom';
import { Link, useInRouterContext } from 'react-router-dom';
import { publishJobToShowcase } from '../api/showcase';
import { useAuth } from '../context/AuthContext';
import { useCatalog } from '../services/catalog';
import type { Job, PublishJobResponse, Template } from '../types/api';
import { cn } from '../utils/cn';
import {
  ACTIVE_JOB_STATUSES,
  activePipelineStep,
  clipLabelCN,
  copyText,
  fmtISOTime,
  fmtSec,
  formatEta,
  formatKDA,
  friendlyJobError,
  heroDisplay,
  isSafeURL,
  makeSharePath,
  makeShareURL,
  stageHelperHint,
  stageText,
  statusText,
} from '../utils/format';
import { heroPortraitURL } from '../utils/heroes';
import { HeroPortrait } from './HeroPortrait';
import { KdaText } from './KdaText';

interface JobCardProps {
  job: Job;
  templates: Template[];
  onDelete: (job: Job) => Promise<void>;
  onCancel?: (job: Job) => Promise<void>;
  onOpenReRender?: (job: Job) => void;
  onRetryRender?: (job: Job) => Promise<void>;
  onOpenPublishKit?: (job: Job) => void;
  onPublishChange?: (jobId: string, res: PublishJobResponse) => void;
  onNotify?: (msg: string, kind?: '' | 'ok' | 'error') => void;
}

export function JobCard({
  job,
  templates,
  onDelete,
  onCancel,
  onOpenReRender,
  onRetryRender,
  onOpenPublishKit,
  onPublishChange,
  onNotify,
}: JobCardProps) {
  const { auth } = useAuth();
  useCatalog();
  const inRouter = useInRouterContext();
  const [confirmingDelete, setConfirmingDelete] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const [confirmingCancel, setConfirmingCancel] = useState(false);
  const [cancelling, setCancelling] = useState(false);
  const [retryingRender, setRetryingRender] = useState(false);
  const [errorExpanded, setErrorExpanded] = useState(false);
  const [copied, setCopied] = useState(false);
  const [showPlayer, setShowPlayer] = useState(false);
  const [heroBgFailed, setHeroBgFailed] = useState(false);
  const [isPublic, setIsPublic] = useState(Boolean(job.is_public));
  const [isFeatured, setIsFeatured] = useState(Boolean(job.is_featured));
  const [publishing, setPublishing] = useState(false);

  useEffect(() => {
    setIsPublic(Boolean(job.is_public));
    setIsFeatured(Boolean(job.is_featured));
  }, [job.is_public, job.is_featured]);

  const h = job.highlights;
  const tpl = templates.find((t) => t.id === job.template_id);
  const tplName = tpl ? tpl.name : job.template_id;

  const hero = heroDisplay(h) || 'Dota 2 高光集锦';
  const kda = formatKDA(h);
  const clips = Array.isArray(h?.clips) ? h.clips : [];
  const visibleClips = clips.slice(0, 2);
  const extraClipCount = Math.max(0, clips.length - visibleClips.length);
  const active = ACTIVE_JOB_STATUSES.has(job.status);
  const isWaitingQueue = job.status === 'ready_to_render';
  const undeletable = ACTIVE_JOB_STATUSES.has(job.status);
  const isFailed = job.status === 'failed';
  const isCancelled = job.status === 'cancelled';
  const isMediaExpired =
    job.status === 'done' && (Boolean(job.media_expired) || Boolean(job.media_expired_at));
  const expiringSoonDays = (() => {
    if (job.status !== 'done' || isMediaExpired || !job.media_expires_at) return null;
    const ms = new Date(job.media_expires_at).getTime() - Date.now();
    if (!Number.isFinite(ms) || ms <= 0 || ms > 3 * 86400 * 1000) return null;
    return Math.max(1, Math.ceil(ms / 86400000));
  })();
  const pct = Math.max(0, Math.min(100, Number(job.progress) || 0));
  const showIndeterminate = active && (isWaitingQueue || pct <= 0);
  const qi = job.queue_info;
  const queuePos = Number(job.queue_position) || 0;
  const aheadTotal = qi ? qi.ahead_total : queuePos;
  const workerOffline = Boolean(qi && !qi.worker_online);
  const etaStartLabel = qi && qi.worker_online ? formatEta(qi.eta_start_sec) : '';
  const etaDoneLabel = qi && qi.worker_online ? formatEta(qi.eta_done_sec) : '';
  const pipelineStep = activePipelineStep(job.status, job.stage);
  const helperHint = workerOffline
    ? '渲染节点暂时离线，任务已安全保留在队列中，恢复后自动继续处理。'
    : stageHelperHint(job.stage, job.status, job.stage_detail);

  const etaSummary =
    job.status === 'rendering'
      ? `预计剩余 ${etaDoneLabel}`
      : isWaitingQueue && aheadTotal > 0 && etaStartLabel
        ? `预计 ${etaStartLabel} 开始 · ${etaDoneLabel} 出片`
        : `预计 ${etaDoneLabel} 出片`;
  const etaTooltip =
    qi?.may_be_preempted && isWaitingQueue && aheadTotal > 0
      ? `${etaSummary}（受 VIP 优先通道影响可能微调）`
      : etaSummary;

  const activeStageLabel = workerOffline && isWaitingQueue
    ? '渲染节点维护中 · 已安全排队'
    : isWaitingQueue
      ? aheadTotal > 0
        ? qi && qi.ahead_rendering > 0 && qi.ahead_queued === 0
          ? `前方 ${qi.ahead_rendering} 个任务渲染中 · 即将轮到您`
          : `排队中 · 前方 ${aheadTotal} 个任务`
        : '即将开始渲染'
      : pct <= 0
        ? job.status === 'analyzing'
          ? `${stageText(job.stage)} · 准备中`
          : '准备启动渲染'
        : stageText(job.stage);
  const safeStatus = String(job.status || '').replace(/[^a-z0-9_-]/gi, '');
  const vurl =
    job.status === 'done' && !isMediaExpired && isSafeURL(job.video_url) ? job.video_url! : '';

  // 仅使用本任务真实产出的封面/首帧，绝不借用其他对局的模板样片图
  const coverUrl =
    job.status === 'done' && !isMediaExpired && isSafeURL(job.cover_url)
      ? job.cover_url
      : undefined;
  const posterUrl =
    job.status === 'done' && !isMediaExpired && isSafeURL(job.poster_url)
      ? job.poster_url
      : undefined;
  const realMatchMedia = coverUrl || posterUrl;

  const heroBgUrl = heroPortraitURL({ heroName: h?.hero_name, heroCn: hero });
  const batchShort = job.batch_id ? job.batch_id.replace(/^b_/, '').slice(0, 8) : '';
  const refCode = auth.user?.referral_code || undefined;
  const sharePath = makeSharePath(job.job_id, job.share_token, refCode);
  const hasOtherTemplates = templates.some((t) => t.id !== job.template_id);
  const editRetryHref = `/studio?match_id=${encodeURIComponent(String(job.match_id))}&steam32=${encodeURIComponent(String(job.steam32_id))}&template=${encodeURIComponent(job.template_id)}`;

  useEffect(() => {
    if (!confirmingDelete) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape' && !deleting) {
        setConfirmingDelete(false);
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [confirmingDelete, deleting]);

  useEffect(() => {
    if (!confirmingCancel) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape' && !cancelling) {
        setConfirmingCancel(false);
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [confirmingCancel, cancelling]);

  const handleRetryExpiredRender = async () => {
    if (!onRetryRender || retryingRender) return;
    setRetryingRender(true);
    try {
      await onRetryRender(job);
    } finally {
      setRetryingRender(false);
    }
  };

  const handleConfirmDelete = async () => {
    if (undeletable || deleting) return;
    setDeleting(true);
    try {
      await onDelete(job);
      setConfirmingDelete(false);
    } finally {
      setDeleting(false);
    }
  };

  const handleConfirmCancel = async () => {
    if (!onCancel || cancelling) return;
    setCancelling(true);
    try {
      await onCancel(job);
      setConfirmingCancel(false);
    } finally {
      setCancelling(false);
    }
  };

  const handleCopyShare = async () => {
    const url = makeShareURL(job.job_id, job.share_token, refCode);
    const ok = await copyText(url);
    if (ok) {
      setCopied(true);
      onNotify?.(`已复制分享链接：${url}`, 'ok');
      window.setTimeout(() => setCopied(false), 2000);
    } else {
      onNotify?.(`复制失败，分享链接为：${url}`, 'error');
    }
  };

  const handleTogglePublish = async () => {
    if (publishing || job.status !== 'done') return;
    const nextPublic = !isPublic;
    setPublishing(true);
    try {
      const res = await publishJobToShowcase(job.job_id, nextPublic);
      setIsPublic(Boolean(res.is_public));
      setIsFeatured(Boolean(res.is_featured));
      onPublishChange?.(job.job_id, res);
      if (res.is_public) {
        onNotify?.(
          res.pending_review
            ? '已提交广场投稿，待审核通过后将展示在高光广场'
            : '已成功投稿至高光广场！',
          'ok',
        );
      } else {
        onNotify?.('已从高光广场撤回该作品', '');
      }
    } catch (e) {
      onNotify?.(`广场投稿操作失败：${e instanceof Error ? e.message : '未知错误'}`, 'error');
    } finally {
      setPublishing(false);
    }
  };

  return (
    <article
      data-job-id={job.job_id}
      className={cn(
        'group flex flex-col overflow-hidden rounded-xl border bg-[#0c0e15] transition hover:border-white/20',
        active
          ? 'border-[#f0b849]/35'
          : isFailed
            ? 'border-[#ef5350]/30'
            : 'border-white/[0.08]',
      )}
    >
      {/* 顶部统一 16:9 视觉封面舞台 */}
      <div
        className={cn(
          'relative aspect-video w-full overflow-hidden bg-[#06070a]',
          active && 'min-h-[196px]',
        )}
      >
        {showPlayer && vurl ? (
          <video
            key={vurl}
            src={vurl}
            poster={realMatchMedia}
            controls
            autoPlay
            playsInline
            preload="metadata"
            className="h-full w-full bg-black object-contain"
          />
        ) : (
          <>
            {realMatchMedia ? (
              <img
                src={realMatchMedia}
                alt={`${hero} 成片封面`}
                loading="lazy"
                className="h-full w-full object-cover transition-transform duration-500 group-hover:scale-[1.03]"
              />
            ) : (
              <div className="absolute inset-0 overflow-hidden bg-[#080a10]">
                {heroBgUrl && !heroBgFailed && (
                  <img
                    src={heroBgUrl}
                    alt=""
                    aria-hidden="true"
                    onError={() => setHeroBgFailed(true)}
                    className="h-full w-full scale-125 object-cover opacity-30 blur-xl saturate-125"
                  />
                )}
                <div
                  className="absolute inset-0"
                  style={{
                    background: active
                      ? 'radial-gradient(65% 85% at 50% 15%, rgba(240,184,73,0.18) 0%, rgba(12,14,21,0.9) 72%)'
                      : isFailed
                        ? 'radial-gradient(65% 85% at 50% 15%, rgba(239,83,80,0.16) 0%, rgba(12,14,21,0.92) 72%)'
                        : 'radial-gradient(65% 85% at 50% 15%, rgba(148,163,184,0.12) 0%, rgba(12,14,21,0.92) 72%)',
                  }}
                />
              </div>
            )}

            <div className="pointer-events-none absolute inset-0 bg-gradient-to-t from-[#0c0e15] via-black/15 to-black/35" />

            {active ? (
              <div className="relative z-10 flex h-full flex-col justify-between p-2.5">
                {/* 顶部角标：左状态/画幅/批次，右排队位次/节点状态/母带标记 */}
                <div className="flex items-center justify-between gap-1.5">
                  <div className="flex min-w-0 flex-wrap items-center gap-1">
                    <span className={`status ${safeStatus}`}>{statusText(job.status)}</span>
                    {tpl?.aspect && (
                      <span className="rounded bg-black/65 px-1.5 py-0.5 text-[10px] font-bold text-white/90 backdrop-blur-sm">
                        {tpl.aspect}
                      </span>
                    )}
                    {batchShort && (
                      <span
                        className="pill purple !px-1.5 !py-0.5 !text-[10px]"
                        data-testid="batch-badge"
                        title={`双出批次 ${job.batch_id}`}
                      >
                        批次 #{batchShort}
                      </span>
                    )}
                  </div>
                  {workerOffline ? (
                    <span
                      className="pill warn shrink-0 !px-1.5 !py-0.5 !text-[10px] backdrop-blur-sm"
                      data-testid="worker-offline-badge"
                    >
                      节点暂离线
                    </span>
                  ) : isWaitingQueue ? (
                    <span
                      className="pill gold shrink-0 !px-1.5 !py-0.5 !text-[10px] backdrop-blur-sm"
                      data-testid="queue-rank-badge"
                    >
                      {aheadTotal > 0 ? `第 ${aheadTotal + 1} 位` : '即将接单'}
                    </span>
                  ) : job.status === 'analyzing' && (qi?.analyze_queue_position || 0) > 0 ? (
                    <span
                      className="pill gold shrink-0 !px-1.5 !py-0.5 !text-[10px] backdrop-blur-sm"
                      data-testid="analyze-queue-badge"
                    >
                      解析排队 #{(qi?.analyze_queue_position || 0) + 1}
                    </span>
                  ) : aheadTotal > 0 ? (
                    <span
                      className="pill gold shrink-0 !px-1.5 !py-0.5 !text-[10px] backdrop-blur-sm"
                      data-testid="queue-rank-badge"
                    >
                      前方 {aheadTotal} 个
                    </span>
                  ) : qi?.is_master_reuse ? (
                    <span className="pill ok shrink-0 !px-1.5 !py-0.5 !text-[10px] backdrop-blur-sm">
                      母带快剪
                    </span>
                  ) : null}
                </div>

                {/* 中央进度监视面板：整合阶段进度、进度条与 4 步图标管线，保证间距舒展不挤压 */}
                <div className="my-auto w-full rounded-xl border border-white/[0.1] bg-[#090b12]/72 px-3.5 py-3 shadow-[0_8px_28px_rgba(0,0,0,0.42)] backdrop-blur-md">
                  <div className="flex items-center justify-between gap-2 dm-tnum">
                    <span className="inline-flex min-w-0 items-center gap-1.5 text-xs font-semibold text-white/95">
                      <Loader2 className="h-3.5 w-3.5 shrink-0 animate-spin text-[#f0b849]" />
                      <span className="truncate">{activeStageLabel}</span>
                    </span>
                    {!showIndeterminate && (
                      <span className="shrink-0 text-sm font-extrabold leading-none text-[#f0b849]">
                        {pct}%
                      </span>
                    )}
                  </div>

                  <div
                    className={cn(
                      'bar !mt-2.5 !h-1.5 !bg-white/10',
                      showIndeterminate && 'indeterminate',
                    )}
                  >
                    <i
                      className="shadow-[0_0_10px_rgba(240,184,73,0.45)]"
                      style={showIndeterminate ? undefined : { width: `${pct}%` }}
                    />
                  </div>

                  <div
                    className="relative mt-3.5 grid grid-cols-4 gap-2"
                    aria-label="处理阶段进度"
                    data-testid="job-pipeline-steps"
                  >
                    {/* 贯穿 4 个节点的进度连线 */}
                    <div
                      aria-hidden="true"
                      className="pointer-events-none absolute left-[12.5%] right-[12.5%] top-[13px] h-[2px] rounded-full bg-white/10"
                    >
                      <div
                        className="h-full rounded-full bg-gradient-to-r from-[#30d18d] via-[#30d18d] to-[#f0b849] transition-all duration-500"
                        style={{
                          width: `${Math.max(0, Math.min(100, ((pipelineStep - 1) / 3) * 100))}%`,
                        }}
                      />
                    </div>

                    {(
                      [
                        { idx: 1, label: '解析', Icon: ScanSearch },
                        { idx: 2, label: '排队', Icon: Clock },
                        { idx: 3, label: '实录', Icon: Video },
                        { idx: 4, label: '出片', Icon: Sparkles },
                      ] as const
                    ).map(({ idx: stepIdx, label, Icon }) => {
                      const done = pipelineStep > stepIdx;
                      const current = pipelineStep === stepIdx;
                      return (
                        <div
                          key={stepIdx}
                          data-step-idx={stepIdx}
                          data-step-state={done ? 'done' : current ? 'current' : 'pending'}
                          className="relative z-10 flex min-w-0 flex-col items-center gap-1.5"
                        >
                          <div
                            className={cn(
                              'flex h-7 w-7 shrink-0 items-center justify-center rounded-full border transition-all duration-300',
                              done
                                ? 'border-[#30d18d]/60 bg-[#0d241b] text-[#30d18d] shadow-[0_0_12px_rgba(48,209,141,0.3)]'
                                : current
                                  ? 'border-[#f0b849] bg-gradient-to-br from-[#2d210b] to-[#261114] text-[#ffd479] ring-2 ring-[#f0b849]/30 shadow-[0_0_14px_rgba(240,184,73,0.45)]'
                                  : 'border-white/12 bg-[#0d1018] text-white/35',
                            )}
                          >
                            {done ? (
                              <Check className="h-3.5 w-3.5 stroke-[2.75]" />
                            ) : (
                              <Icon
                                className={cn(
                                  'h-3.5 w-3.5',
                                  current && 'animate-pulse',
                                )}
                              />
                            )}
                          </div>
                          <span
                            className={cn(
                              'whitespace-nowrap text-[11px] leading-none tracking-tight transition-colors',
                              done
                                ? 'font-semibold text-[#30d18d]'
                                : current
                                  ? 'font-bold text-[#ffd479]'
                                  : 'font-medium text-white/40',
                            )}
                          >
                            {label}
                          </span>
                        </div>
                      );
                    })}
                  </div>
                </div>

                {/* 封面底部精简高光标签（与成片卡片底部对齐） */}
                {visibleClips.length > 0 && (
                  <div className="pointer-events-none flex items-center gap-1 overflow-hidden">
                    {visibleClips.map((c, idx) => {
                      const safeType = String(c.type || '').replace(/[^a-z0-9_-]/gi, '');
                      return (
                        <span
                          key={c.id || idx}
                          className={`pill neutral tag ${safeType} !border-white/10 !bg-black/70 !px-1.5 !py-0.5 !text-[10px] backdrop-blur-sm truncate`}
                          title={`${fmtSec(c.start_sec)} – ${fmtSec(c.end_sec)}`}
                        >
                          {clipLabelCN(c.type, c.label, c.label_cn)}
                        </span>
                      );
                    })}
                    {extraClipCount > 0 && (
                      <span className="shrink-0 rounded bg-black/70 px-1.5 py-0.5 text-[10px] font-semibold text-white/80 backdrop-blur-sm dm-tnum">
                        +{extraClipCount}
                      </span>
                    )}
                  </div>
                )}
              </div>
            ) : (
              <>
                {/* 顶部精简角标：仅展示必要状态/画幅/批次 */}
                <div className="relative z-10 flex items-center justify-between gap-1.5 px-2.5 pt-2.5">
                  <div className="flex flex-wrap items-center gap-1">
                    {job.status !== 'done' && (
                      <span className={`status ${safeStatus}`}>{statusText(job.status)}</span>
                    )}
                    {isMediaExpired && (
                      <span
                        className="pill warn !px-1.5 !py-0.5 !text-[10px]"
                        data-testid="media-expired-badge"
                        title={
                          job.media_expired_at
                            ? `成片已于 ${fmtISOTime(job.media_expired_at)} 过期清理`
                            : '成片文件已超过保留期限'
                        }
                      >
                        成片已过期
                      </span>
                    )}
                    {expiringSoonDays !== null && (
                      <span
                        className="pill warn !px-1.5 !py-0.5 !text-[10px]"
                        data-testid="media-expiring-badge"
                        title={`预计于 ${fmtISOTime(job.media_expires_at)} 到期清理，请及时下载保存`}
                      >
                        <Clock className="h-2.5 w-2.5" />
                        即将过期 · 剩 {expiringSoonDays} 天
                      </span>
                    )}
                    {tpl?.aspect && (
                      <span className="rounded bg-black/65 px-1.5 py-0.5 text-[10px] font-bold text-white/90 backdrop-blur-sm">
                        {tpl.aspect}
                      </span>
                    )}
                    {batchShort && (
                      <span
                        className="pill purple !px-1.5 !py-0.5 !text-[10px]"
                        data-testid="batch-badge"
                        title={`双出批次 ${job.batch_id}`}
                      >
                        批次 #{batchShort}
                      </span>
                    )}
                    {job.status === 'done' && isFeatured && (
                      <span className="pill gold !px-1.5 !py-0.5 !text-[10px]" data-testid="job-featured-badge">
                        <Star className="h-2.5 w-2.5 fill-current" />
                        广场精选
                      </span>
                    )}
                    {job.status === 'done' && isPublic && !isFeatured && (
                      <span className="pill ok !px-1.5 !py-0.5 !text-[10px]" data-testid="job-public-badge">
                        已公开广场
                      </span>
                    )}
                  </div>
                  {job.billing_state === 'refunded' && (
                    <span className="pill ok !px-1.5 !py-0.5 !text-[10px]">已退还</span>
                  )}
                </div>

                {/* 中央播放按钮或非完成态状态胶囊 */}
                {vurl ? (
                  <button
                    type="button"
                    onClick={() => setShowPlayer(true)}
                    aria-label={`播放 ${hero} 高光视频`}
                    className="absolute left-1/2 top-1/2 z-10 flex h-11 w-11 -translate-x-1/2 -translate-y-1/2 items-center justify-center rounded-full border border-white/30 bg-[#e5484d]/90 text-white shadow-[0_0_24px_rgba(229,72,77,0.5)] transition hover:scale-105 cursor-pointer"
                  >
                    <Play className="h-4 w-4 fill-current pl-0.5" />
                  </button>
                ) : (
                  <div className="absolute inset-0 z-10 flex items-center justify-center px-3">
                    {isCancelled ? (
                      <div className="inline-flex items-center gap-1.5 rounded-full border border-white/15 bg-black/55 px-2.5 py-1 text-[11px] font-medium text-white/70">
                        <Ban className="h-3 w-3" />
                        <span>已终止</span>
                      </div>
                    ) : isFailed ? (
                      <div className="inline-flex items-center gap-1.5 rounded-full border border-[#ef5350]/35 bg-black/55 px-2.5 py-1 text-[11px] font-semibold text-[#ff8a87]">
                        <AlertCircle className="h-3 w-3" />
                        <span>渲染失败</span>
                      </div>
                    ) : isMediaExpired ? (
                      <div className="inline-flex items-center gap-1.5 rounded-full border border-[#f0b849]/35 bg-black/65 px-3 py-1 text-[11px] font-semibold text-[#f0b849]">
                        <Clock className="h-3 w-3" />
                        <span>成片已过期</span>
                      </div>
                    ) : (
                      <div className="inline-flex items-center gap-1.5 rounded-full border border-white/10 bg-black/50 px-2.5 py-1 text-[11px] text-white/60">
                        <Film className="h-3 w-3" />
                        <span>成片已就绪</span>
                      </div>
                    )}
                  </div>
                )}

                {/* 封面底部精简高光标签（最多展示 2 个 + 溢出计数，不撑高卡片） */}
                {visibleClips.length > 0 && (
                  <div className="pointer-events-none absolute inset-x-2.5 bottom-2 z-10 flex items-center gap-1 overflow-hidden">
                    {visibleClips.map((c, idx) => {
                      const safeType = String(c.type || '').replace(/[^a-z0-9_-]/gi, '');
                      return (
                        <span
                          key={c.id || idx}
                          className={`pill neutral tag ${safeType} !border-white/10 !bg-black/70 !px-1.5 !py-0.5 !text-[10px] backdrop-blur-sm truncate`}
                          title={`${fmtSec(c.start_sec)} – ${fmtSec(c.end_sec)}`}
                        >
                          {clipLabelCN(c.type, c.label, c.label_cn)}
                        </span>
                      );
                    })}
                    {extraClipCount > 0 && (
                      <span className="shrink-0 rounded bg-black/70 px-1.5 py-0.5 text-[10px] font-semibold text-white/80 backdrop-blur-sm dm-tnum">
                        +{extraClipCount}
                      </span>
                    )}
                  </div>
                )}
              </>
            )}
          </>
        )}
      </div>

      {/* 精简卡片信息区 */}
      <div className="flex flex-1 flex-col gap-2.5 p-3">
        {/* 1. 英雄 + 胜负 + KDA + 模板 + 删除图标 */}
        <div className="flex items-start justify-between gap-2">
          <div className="flex min-w-0 items-center gap-2">
            <HeroPortrait heroName={h?.hero_name} heroCn={hero} size="sm" />
            <div className="min-w-0">
              <div className="flex items-center gap-1.5 text-[13px] font-bold text-white">
                <span className="truncate">{hero}</span>
                {typeof h?.win === 'boolean' && (
                  <span className={`pill !px-1.5 !py-0 !text-[10px] ${h.win ? 'win' : 'loss'}`}>
                    {h.win ? '胜' : '负'}
                  </span>
                )}
                {kda && (
                  <KdaText
                    kills={h?.kills}
                    deaths={h?.deaths}
                    assists={h?.assists}
                    kda={kda}
                    className="shrink-0 text-[11px]"
                  />
                )}
              </div>
              <div className="mt-0.5 flex flex-wrap items-center gap-2 text-[11px] text-white/50">
                <span className="truncate" title={tplName}>
                  {tplName}
                </span>
                {((job.view_count ?? 0) > 0 || (job.like_count ?? 0) > 0) && (
                  <span
                    className="inline-flex items-center gap-2 text-[10px] text-white/60 dm-tnum"
                    data-testid="job-engagement-stats"
                  >
                    {(job.view_count ?? 0) > 0 && (
                      <span className="inline-flex items-center gap-0.5">
                        <Eye className="h-3 w-3" />
                        {job.view_count}
                      </span>
                    )}
                    {(job.like_count ?? 0) > 0 && (
                      <span className="inline-flex items-center gap-0.5 text-[#ff8a87]">
                        <Heart className="h-3 w-3" />
                        {job.like_count}
                      </span>
                    )}
                  </span>
                )}
              </div>
            </div>
          </div>

          {!undeletable && (
            <button
              type="button"
              disabled={deleting}
              title="彻底删除成片与记录（不可恢复）"
              aria-label="删除"
              data-testid="delete-job-btn"
              onClick={() => setConfirmingDelete(true)}
              className="inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-lg border border-transparent bg-transparent text-white/40 transition hover:border-[#ef5350]/40 hover:bg-[#ef5350]/10 hover:text-[#ff8a87] cursor-pointer"
            >
              <Trash2 className="h-3.5 w-3.5" />
            </button>
          )}
        </div>

        {/* 2. 进行中：紧凑两行信息栏 + 底部操作栏，与成片卡片严格等高对齐 */}
        {active && (
          <div className="mt-auto pt-0.5" data-testid="active-job-panel">
            <div className="space-y-2" data-testid="job-eta-hint">
              {/* 单行实时阶段明细条（与成片卡片主按钮行等高 32px） */}
              <div
                className={cn(
                  'flex h-8 items-center gap-1.5 rounded-lg border px-2.5 text-[11px] dm-tnum',
                  workerOffline
                    ? 'border-[#f0b849]/30 bg-[#f0b849]/[0.07] text-[#f6d383]'
                    : 'border-white/[0.06] bg-[#08090e] text-white/65',
                )}
                title={helperHint || activeStageLabel}
              >
                <span
                  className={cn(
                    'h-1.5 w-1.5 shrink-0 rounded-full bg-[#f0b849]',
                    !workerOffline && 'animate-pulse',
                  )}
                />
                <span className="truncate">{helperHint || activeStageLabel}</span>
              </div>

              {/* 底部状态与操作行（与成片卡片底部链接栏等高对齐） */}
              <div className="flex min-h-[25px] items-center justify-between gap-2 border-t border-white/[0.06] pt-2 text-[11px] dm-tnum">
                {!confirmingCancel ? (
                  <>
                    <div className="min-w-0 flex-1">
                      {!workerOffline && (etaStartLabel || etaDoneLabel) ? (
                        <span
                          className="inline-flex max-w-full items-center gap-1 text-[#f6d383]/90"
                          title={etaTooltip}
                        >
                          <Clock className="h-3 w-3 shrink-0" />
                          <span className="truncate">{etaSummary}</span>
                        </span>
                      ) : workerOffline ? (
                        <span className="inline-flex max-w-full items-center gap-1 text-[#f6d383]/85">
                          <Clock className="h-3 w-3 shrink-0" />
                          <span className="truncate">节点恢复后自动续跑</span>
                        </span>
                      ) : (
                        <span className="inline-flex max-w-full items-center gap-1 text-white/45">
                          <Clock className="h-3 w-3 shrink-0" />
                          <span className="truncate">后台处理中，可离开本页</span>
                        </span>
                      )}
                    </div>
                    {onCancel && (
                      <button
                        type="button"
                        onClick={() => setConfirmingCancel(true)}
                        title="随时可主动终止，不计入积分/配额消耗"
                        data-testid="cancel-job-btn"
                        className="inline-flex shrink-0 items-center gap-1 border-0 bg-transparent p-0 text-[11px] font-semibold text-[#ff8a87]/90 transition hover:text-[#ff6b68] cursor-pointer"
                      >
                        <Square className="h-2.5 w-2.5 fill-current" />
                        终止并退还
                      </button>
                    )}
                  </>
                ) : (
                  <div className="flex w-full items-center justify-between gap-1.5">
                    <span className="truncate font-medium text-[#ffb3b1]">终止并退还？</span>
                    <div className="flex shrink-0 items-center gap-1.5">
                      <button
                        type="button"
                        disabled={cancelling}
                        onClick={() => setConfirmingCancel(false)}
                        className="rounded border border-white/15 bg-white/[0.06] px-2 py-0 text-[11px] leading-[18px] text-white/75 transition hover:bg-white/[0.12] cursor-pointer"
                      >
                        返回
                      </button>
                      <button
                        type="button"
                        disabled={cancelling}
                        onClick={() => void handleConfirmCancel()}
                        data-testid="confirm-cancel-job-btn"
                        className="inline-flex items-center gap-1 rounded border-0 bg-[#ef5350] px-2 py-0 text-[11px] font-bold leading-[18px] text-white transition hover:brightness-110 cursor-pointer"
                      >
                        {cancelling ? '终止中…' : '确认终止'}
                      </button>
                    </div>
                  </div>
                )}
              </div>
            </div>
          </div>
        )}

        {(isFailed || isCancelled) && (
          <div className="mt-auto space-y-2 pt-0.5">
            <div className="flex flex-wrap items-center justify-between gap-1.5 text-[11px] text-white/50">
              <span className="mono">match #{job.match_id}</span>
              <span>{fmtISOTime(job.created_at)}</span>
            </div>

            {job.error && !isCancelled && (() => {
              const displayError = friendlyJobError(job.error);
              return (
                <div className="space-y-1">
                  <div
                    className={cn(
                      'err !mt-0 !px-2.5 !py-1.5 !text-[11px] break-words',
                      !errorExpanded && 'line-clamp-2',
                    )}
                    data-testid="job-error-message"
                    title={job.error}
                  >
                    {displayError}
                  </div>
                  {displayError.length > 36 && (
                    <button
                      type="button"
                      onClick={() => setErrorExpanded((v) => !v)}
                      className="border-0 bg-transparent p-0 text-[11px] font-semibold text-[#ff9390] hover:underline cursor-pointer"
                    >
                      {errorExpanded ? '收起完整错误' : '查看完整错误'}
                    </button>
                  )}
                </div>
              );
            })()}

            <div className="flex items-center gap-1.5 pt-0.5">
              {inRouter ? (
                <Link
                  to={editRetryHref}
                  data-testid="edit-retry-job-link"
                  className="btn secondary sm w-full !px-2.5 !py-1.5 text-xs"
                >
                  <RotateCcw className="h-3.5 w-3.5 shrink-0" />
                  编辑并重试
                </Link>
              ) : (
                <a
                  href={editRetryHref}
                  data-testid="edit-retry-job-link"
                  className="btn secondary sm w-full !px-2.5 !py-1.5 text-xs"
                >
                  <RotateCcw className="h-3.5 w-3.5 shrink-0" />
                  编辑并重试
                </a>
              )}
            </div>
          </div>
        )}

        {/* 3. 完成态：紧凑操作区 */}
        {job.status === 'done' && isMediaExpired && (
          <div className="mt-auto space-y-2 pt-0.5" data-testid="expired-job-actions">
            <div className="rounded-lg border border-[#f0b849]/30 bg-[#f0b849]/8 px-2.5 py-2 text-[11px] text-[#f6d383]">
              成片文件已超过本地保留期限，无法直接播放或下载，可重新渲染生成新成片。
            </div>
            <div className="flex items-center gap-1.5">
              {onRetryRender ? (
                <button
                  type="button"
                  disabled={retryingRender}
                  data-testid="expired-rerender-btn"
                  onClick={() => void handleRetryExpiredRender()}
                  className="dm-btn sm w-full !px-2.5 !py-1.5 text-xs"
                >
                  <RefreshCw className={cn('h-3.5 w-3.5 shrink-0', retryingRender && 'animate-spin')} />
                  {retryingRender ? '重新提交中…' : '重新渲染'}
                </button>
              ) : inRouter ? (
                <Link
                  to={editRetryHref}
                  data-testid="expired-rerender-btn"
                  className="btn sm w-full !px-2.5 !py-1.5 text-xs"
                >
                  <RefreshCw className="h-3.5 w-3.5 shrink-0" />
                  重新渲染
                </Link>
              ) : (
                <a
                  href={editRetryHref}
                  data-testid="expired-rerender-btn"
                  className="btn sm w-full !px-2.5 !py-1.5 text-xs"
                >
                  <RefreshCw className="h-3.5 w-3.5 shrink-0" />
                  重新渲染
                </a>
              )}
            </div>
          </div>
        )}

        {job.status === 'done' && !isMediaExpired && (
          <div className="mt-auto space-y-2 pt-0.5">
            <div className="grid grid-cols-2 gap-1.5">
              {onOpenPublishKit && (
                <button
                  type="button"
                  className="dm-btn sm w-full !px-2 !py-1.5 text-xs"
                  data-testid="open-publish-kit-btn"
                  onClick={() => onOpenPublishKit(job)}
                >
                  <Sparkles className="h-3.5 w-3.5 shrink-0" />
                  发布套件
                </button>
              )}
              {onOpenReRender && hasOtherTemplates ? (
                <button
                  type="button"
                  data-testid="open-rerender-btn"
                  onClick={() => onOpenReRender(job)}
                  className="inline-flex w-full items-center justify-center gap-1 rounded-lg border border-[#f0b849]/35 bg-[#f0b849]/10 px-2 py-1.5 text-xs font-semibold text-[#f0b849] transition hover:bg-[#f0b849]/18 cursor-pointer"
                >
                  <Layers className="h-3.5 w-3.5 shrink-0" />
                  换模板
                </button>
              ) : vurl ? (
                <a
                  className="btn secondary sm w-full !px-2 !py-1.5 text-xs"
                  href={vurl}
                  download={`${job.job_id}.mp4`}
                >
                  <Download className="h-3.5 w-3.5 shrink-0" />
                  下载 MP4
                </a>
              ) : null}
            </div>

            <div className="flex min-h-[25px] flex-wrap items-center justify-between gap-2 border-t border-white/[0.06] pt-2 text-[11px] text-white/60">
              <div className="flex flex-wrap items-center gap-2.5">
                {vurl && (
                  <a
                    href={vurl}
                    download={`${job.job_id}.mp4`}
                    title="下载成片 MP4"
                    aria-label="下载成片 MP4"
                    className="inline-flex items-center gap-1 text-white/70 no-underline transition hover:text-white"
                  >
                    <Download className="h-3.5 w-3.5" />
                    下载
                  </a>
                )}
                <button
                  type="button"
                  onClick={() => void handleCopyShare()}
                  aria-label="复制分享链接"
                  title="复制分享链接"
                  className="inline-flex items-center gap-1 border-0 bg-transparent p-0 text-[11px] text-white/70 transition hover:text-white cursor-pointer"
                >
                  {copied ? (
                    <Check className="h-3.5 w-3.5 text-[#30d18d]" />
                  ) : (
                    <Share2 className="h-3.5 w-3.5" />
                  )}
                  {copied ? '已复制' : '分享'}
                </button>
                <button
                  type="button"
                  disabled={publishing}
                  data-testid="toggle-publish-btn"
                  onClick={() => void handleTogglePublish()}
                  title={isPublic ? '从高光广场撤回公开展示' : '将成片投稿到社区高光广场'}
                  className={cn(
                    'inline-flex items-center gap-1 border-0 bg-transparent p-0 text-[11px] transition cursor-pointer',
                    isPublic
                      ? 'text-[#30d18d] hover:text-white'
                      : 'text-white/70 hover:text-[#f0b849]',
                  )}
                >
                  <Globe className="h-3.5 w-3.5" />
                  {publishing ? '处理中…' : isPublic ? '已公开(撤回)' : '投稿广场'}
                </button>
              </div>
              <a
                href={sharePath}
                target="_blank"
                rel="noopener noreferrer"
                className="inline-flex items-center gap-1 text-white/55 no-underline transition hover:text-white"
              >
                分享页
                <ExternalLink className="h-3 w-3" />
              </a>
            </div>
          </div>
        )}
      </div>

      {/* 彻底删除确认弹框（Portal 至 body，避免被卡片圆角裁剪） */}
      {confirmingDelete &&
        !undeletable &&
        typeof document !== 'undefined' &&
        createPortal(
          <div
            className="modal-backdrop"
            role="dialog"
            aria-modal="true"
            aria-label="确认彻底删除成片"
            data-testid="delete-confirm-modal"
            onClick={(e) => {
              if (e.target === e.currentTarget && !deleting) {
                setConfirmingDelete(false);
              }
            }}
          >
            <div className="modal !max-w-[440px]">
              <div className="modal-head">
                <div className="flex items-center gap-2.5">
                  <span className="flex h-9 w-9 shrink-0 items-center justify-center rounded-xl border border-[#ef5350]/35 bg-[#ef5350]/15 text-[#ff8a87]">
                    <AlertTriangle className="h-4 w-4" />
                  </span>
                  <div>
                    <h2>确认彻底删除？</h2>
                    <p className="mt-0.5 mb-0 text-xs text-white/55">此操作不可撤销</p>
                  </div>
                </div>
                <button
                  type="button"
                  className="modal-close"
                  aria-label="关闭删除确认弹框"
                  disabled={deleting}
                  onClick={() => setConfirmingDelete(false)}
                >
                  <X className="h-4 w-4" />
                </button>
              </div>

              <div className="space-y-3">
                <div className="flex items-center gap-2.5 rounded-xl border border-white/8 bg-[#08090e] p-3">
                  <HeroPortrait heroName={h?.hero_name} heroCn={hero} size="sm" />
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center gap-1.5 text-sm font-bold text-white">
                      <span className="truncate">{hero}</span>
                      {kda && (
                        <KdaText
                          kills={h?.kills}
                          deaths={h?.deaths}
                          assists={h?.assists}
                          kda={kda}
                          className="shrink-0 text-xs"
                        />
                      )}
                    </div>
                    <div className="mt-0.5 truncate text-[11px] text-white/50">
                      {tplName} · match #{job.match_id}
                    </div>
                  </div>
                </div>

                <div className="rounded-xl border border-[#ef5350]/30 bg-[#ef5350]/10 px-3.5 py-2.5 text-xs leading-relaxed text-[#ffb3b1]">
                  删除后将直接彻底清理该任务的<strong className="text-white">成片视频、封面图及任务记录</strong>，不支持找回。
                </div>
              </div>

              <div className="modal-foot">
                <span className="hint mono">{job.job_id.slice(0, 12)}</span>
                <div className="flex items-center gap-2">
                  <button
                    type="button"
                    className="dm-btn secondary sm"
                    disabled={deleting}
                    onClick={() => setConfirmingDelete(false)}
                  >
                    取消
                  </button>
                  <button
                    type="button"
                    disabled={deleting}
                    data-testid="confirm-delete-job-btn"
                    onClick={() => void handleConfirmDelete()}
                    className="inline-flex items-center gap-1.5 rounded-lg border-0 bg-[#ef5350] px-3.5 py-2 text-xs font-bold text-white shadow-[0_6px_18px_rgba(239,83,80,0.35)] transition hover:brightness-110 disabled:opacity-60 cursor-pointer"
                  >
                    <Trash2 className="h-3.5 w-3.5" />
                    {deleting ? '彻底清理中…' : '确认彻底删除'}
                  </button>
                </div>
              </div>
            </div>
          </div>,
          document.body,
        )}
    </article>
  );
}

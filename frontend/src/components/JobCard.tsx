import {
  AlertCircle,
  AlertTriangle,
  Ban,
  Check,
  Download,
  ExternalLink,
  Film,
  Layers,
  Loader2,
  Play,
  Share2,
  Sparkles,
  Square,
  Trash2,
  X,
} from 'lucide-react';
import { useEffect, useState } from 'react';
import { createPortal } from 'react-dom';
import type { Job, Template } from '../types/api';
import { cn } from '../utils/cn';
import {
  ACTIVE_JOB_STATUSES,
  clipLabelCN,
  copyText,
  fmtSec,
  formatKDA,
  heroDisplay,
  isSafeURL,
  makeSharePath,
  makeShareURL,
  stageText,
  statusText,
} from '../utils/format';
import { heroPortraitURL } from '../utils/heroes';
import { HeroPortrait } from './HeroPortrait';

interface JobCardProps {
  job: Job;
  templates: Template[];
  onDelete: (job: Job) => Promise<void>;
  onCancel?: (job: Job) => Promise<void>;
  onOpenReRender?: (job: Job) => void;
  onOpenPublishKit?: (job: Job) => void;
  onNotify?: (msg: string, kind?: '' | 'ok' | 'error') => void;
}

export function JobCard({
  job,
  templates,
  onDelete,
  onCancel,
  onOpenReRender,
  onOpenPublishKit,
  onNotify,
}: JobCardProps) {
  const [confirmingDelete, setConfirmingDelete] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const [confirmingCancel, setConfirmingCancel] = useState(false);
  const [cancelling, setCancelling] = useState(false);
  const [copied, setCopied] = useState(false);
  const [showPlayer, setShowPlayer] = useState(false);
  const [heroBgFailed, setHeroBgFailed] = useState(false);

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
  const undeletable = job.status === 'analyzing' || job.status === 'rendering';
  const isFailed = job.status === 'failed';
  const isCancelled = job.status === 'cancelled';
  const pct = Math.max(0, Math.min(100, Number(job.progress) || 0));
  const showIndeterminate = active && (isWaitingQueue || pct <= 0);
  const queuePos = Number(job.queue_position) || 0;
  const activeStageLabel = isWaitingQueue
    ? queuePos > 0
      ? `排队中 · 前方 ${queuePos} 个`
      : '即将开始渲染'
    : pct <= 0
      ? job.status === 'analyzing'
        ? `${stageText(job.stage)} · 处理中`
        : '准备启动渲染'
      : stageText(job.stage);
  const safeStatus = String(job.status || '').replace(/[^a-z0-9_-]/gi, '');
  const vurl = job.status === 'done' && isSafeURL(job.video_url) ? job.video_url! : '';

  // 仅使用本任务真实产出的封面/首帧，绝不借用其他对局的模板样片图
  const coverUrl = job.status === 'done' && isSafeURL(job.cover_url) ? job.cover_url : undefined;
  const posterUrl = job.status === 'done' && isSafeURL(job.poster_url) ? job.poster_url : undefined;
  const realMatchMedia = coverUrl || posterUrl;

  const heroBgUrl = heroPortraitURL({ heroName: h?.hero_name, heroCn: hero });
  const batchShort = job.batch_id ? job.batch_id.replace(/^b_/, '').slice(0, 8) : '';
  const sharePath = makeSharePath(job.job_id, job.share_token);
  const hasOtherTemplates = templates.some((t) => t.id !== job.template_id);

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
    const url = makeShareURL(job.job_id, job.share_token);
    const ok = await copyText(url);
    if (ok) {
      setCopied(true);
      onNotify?.(`已复制分享链接：${url}`, 'ok');
      window.setTimeout(() => setCopied(false), 2000);
    } else {
      onNotify?.(`复制失败，分享链接为：${url}`, 'error');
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
      <div className="relative aspect-video w-full overflow-hidden bg-[#06070a]">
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

            {/* 顶部精简角标：仅展示必要状态/画幅/批次 */}
            <div className="relative z-10 flex items-center justify-between gap-1.5 px-2.5 pt-2.5">
              <div className="flex flex-wrap items-center gap-1">
                {job.status !== 'done' && (
                  <span className={`status ${safeStatus}`}>{statusText(job.status)}</span>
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
                {active ? (
                  <div className="inline-flex items-center gap-1.5 rounded-full border border-[#f0b849]/35 bg-black/60 px-3 py-1 text-[11px] font-semibold text-[#f0b849] backdrop-blur-md dm-tnum">
                    <Loader2 className="h-3 w-3 animate-spin" />
                    <span>
                      {showIndeterminate ? activeStageLabel : `${activeStageLabel} · ${pct}%`}
                    </span>
                  </div>
                ) : isCancelled ? (
                  <div className="inline-flex items-center gap-1.5 rounded-full border border-white/15 bg-black/55 px-2.5 py-1 text-[11px] font-medium text-white/70">
                    <Ban className="h-3 w-3" />
                    <span>已终止</span>
                  </div>
                ) : isFailed ? (
                  <div className="inline-flex items-center gap-1.5 rounded-full border border-[#ef5350]/35 bg-black/55 px-2.5 py-1 text-[11px] font-semibold text-[#ff8a87]">
                    <AlertCircle className="h-3 w-3" />
                    <span>渲染失败</span>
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
                      {clipLabelCN(c.type, c.label)}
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
                  <span className="mono shrink-0 text-[11px] font-bold text-[#30d18d]">{kda}</span>
                )}
              </div>
              <div className="mt-0.5 truncate text-[11px] text-white/50" title={tplName}>
                {tplName}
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

        {/* 2. 进行中：紧凑进度条与主动终止 */}
        {active && (
          <div className="space-y-2 rounded-lg border border-white/8 bg-[#08090e] p-2.5">
            <div className="flex items-center justify-between gap-2 text-[11px] text-white/75 dm-tnum">
              <span className="truncate font-medium text-white/85">
                {showIndeterminate ? (
                  activeStageLabel
                ) : (
                  <>
                    {activeStageLabel} · <strong className="text-[#f0b849]">{pct}%</strong>
                  </>
                )}
              </span>
              {isWaitingQueue ? (
                <span className="pill gold shrink-0 !px-1.5 !py-0 !text-[10px]">
                  {queuePos > 0 ? `第 ${queuePos + 1} 位` : '即将接单'}
                </span>
              ) : queuePos > 0 ? (
                <span className="pill gold shrink-0 !px-1.5 !py-0 !text-[10px]">
                  排队 {queuePos}
                </span>
              ) : null}
            </div>
            <div className={cn('bar !mt-0', showIndeterminate && 'indeterminate')}>
              <i style={showIndeterminate ? undefined : { width: `${pct}%` }} />
            </div>

            {onCancel && (
              <div className="flex items-center justify-end gap-1.5 pt-0.5">
                {!confirmingCancel ? (
                  <button
                    type="button"
                    onClick={() => setConfirmingCancel(true)}
                    title="随时可主动终止，不计入积分/配额消耗"
                    data-testid="cancel-job-btn"
                    className="inline-flex items-center gap-1 rounded-md border border-[#ef5350]/35 bg-[#ef5350]/10 px-2 py-1 text-[11px] font-semibold text-[#ff8a87] transition hover:bg-[#ef5350]/20 cursor-pointer"
                  >
                    <Square className="h-2.5 w-2.5 fill-current" />
                    终止任务
                  </button>
                ) : (
                  <div className="flex w-full items-center justify-between gap-1.5">
                    <span className="truncate text-[11px] font-medium text-[#ffb3b1]">
                      终止并退还？
                    </span>
                    <div className="flex shrink-0 items-center gap-1">
                      <button
                        type="button"
                        disabled={cancelling}
                        onClick={() => setConfirmingCancel(false)}
                        className="dm-btn secondary sm !px-2 !py-0.5 text-[11px]"
                      >
                        取消
                      </button>
                      <button
                        type="button"
                        disabled={cancelling}
                        onClick={() => void handleConfirmCancel()}
                        data-testid="confirm-cancel-job-btn"
                        className="inline-flex items-center gap-1 rounded-md border-0 bg-[#ef5350] px-2.5 py-1 text-[11px] font-bold text-white transition hover:brightness-110 cursor-pointer"
                      >
                        {cancelling ? '终止中…' : '确认终止'}
                      </button>
                    </div>
                  </div>
                )}
              </div>
            )}
          </div>
        )}

        {job.error && !isCancelled && (
          <div className="err !mt-0 line-clamp-2 !px-2.5 !py-1.5 !text-[11px]" title={job.error}>
            {job.error}
          </div>
        )}

        {/* 3. 完成态：紧凑操作区 */}
        {job.status === 'done' && (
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

            <div className="flex items-center justify-between gap-2 border-t border-white/[0.06] pt-2 text-[11px] text-white/60">
              <div className="flex items-center gap-3">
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
                      {kda && <span className="mono text-xs text-[#30d18d]">{kda}</span>}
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

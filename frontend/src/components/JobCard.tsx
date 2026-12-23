import {
  AlertCircle,
  AlertTriangle,
  Ban,
  Check,
  ChevronDown,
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
  BGM_TEXT,
  BILLING_STATE_TEXT,
  QUALITY_TEXT,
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
  const ro = job.render_options;

  const hero = heroDisplay(h) || 'Dota 2 高光集锦';
  const kda = formatKDA(h);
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
      ? `排队等待渲染 · 前方 ${queuePos} 个任务`
      : '高光已就绪 · 即将开始渲染'
    : pct <= 0
      ? job.status === 'analyzing'
        ? `${stageText(job.stage)} · 正在处理`
        : '渲染引擎已接单 · 准备启动'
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
        'group flex flex-col overflow-hidden rounded-2xl border bg-[#0c0e15] transition hover:border-white/20',
        active
          ? 'border-[#f0b849]/35'
          : isFailed
            ? 'border-[#ef5350]/30'
            : 'border-white/[0.08]',
      )}
    >
      {/* 顶部纯净视觉舞台 */}
      <div
        className={cn(
          'relative w-full overflow-hidden bg-[#06070a]',
          realMatchMedia || (showPlayer && vurl) ? 'aspect-video' : 'min-h-[144px]',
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
                className="h-full w-full object-cover transition-transform duration-500 group-hover:scale-[1.02]"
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

            <div className="pointer-events-none absolute inset-0 bg-gradient-to-t from-[#0c0e15] via-black/15 to-black/40" />

            {/* 顶部极简角标栏 */}
            <div className="relative z-10 flex items-center justify-between gap-2 px-3.5 pt-3">
              <div className="flex items-center gap-1.5">
                <span className={`status ${safeStatus}`}>{statusText(job.status)}</span>
                {tpl?.aspect && (
                  <span className="rounded-md bg-black/65 px-1.5 py-0.5 text-[10px] font-bold text-white/85 backdrop-blur-sm">
                    {tpl.aspect}
                  </span>
                )}
                {batchShort && (
                  <span
                    className="pill purple"
                    data-testid="batch-badge"
                    title={`双出批次 ${job.batch_id}`}
                  >
                    批次 #{batchShort}
                  </span>
                )}
              </div>
            </div>

            {/* 中央播放按钮或状态指示 */}
            {vurl ? (
              <button
                type="button"
                onClick={() => setShowPlayer(true)}
                aria-label={`播放 ${hero} 高光视频`}
                className={cn(
                  'z-10 flex h-12 w-12 items-center justify-center rounded-full border border-white/30 bg-[#e5484d]/90 text-white shadow-[0_0_28px_rgba(229,72,77,0.55)] transition hover:scale-105 cursor-pointer',
                  realMatchMedia
                    ? 'absolute left-1/2 top-1/2 -translate-x-1/2 -translate-y-1/2'
                    : 'relative mx-auto my-4',
                )}
              >
                <Play className="h-5 w-5 fill-current pl-0.5" />
              </button>
            ) : !realMatchMedia ? (
              <div className="relative z-10 flex flex-col items-center justify-center px-4 py-4">
                {active ? (
                  <div className="inline-flex items-center gap-2 rounded-full border border-[#f0b849]/35 bg-black/55 px-3.5 py-1.5 text-xs font-semibold text-[#f0b849] backdrop-blur-md dm-tnum">
                    <Loader2 className="h-3.5 w-3.5 animate-spin" />
                    <span>
                      {showIndeterminate ? activeStageLabel : `${activeStageLabel} · ${pct}%`}
                    </span>
                  </div>
                ) : isCancelled ? (
                  <div className="inline-flex items-center gap-1.5 rounded-full border border-white/15 bg-black/50 px-3 py-1 text-xs font-medium text-white/70">
                    <Ban className="h-3.5 w-3.5" />
                    <span>已主动终止 · 未计入消耗</span>
                  </div>
                ) : isFailed ? (
                  <div className="inline-flex items-center gap-1.5 rounded-full border border-[#ef5350]/35 bg-black/50 px-3 py-1 text-xs font-semibold text-[#ff8a87]">
                    <AlertCircle className="h-3.5 w-3.5" />
                    <span>渲染失败（已自动退还）</span>
                  </div>
                ) : (
                  <div className="inline-flex items-center gap-1.5 rounded-full border border-white/10 bg-black/45 px-3 py-1 text-xs text-white/60">
                    <Film className="h-3.5 w-3.5" />
                    <span>成片已就绪</span>
                  </div>
                )}
              </div>
            ) : null}
          </>
        )}
      </div>

      {/* 清爽疏朗的卡片内容主体 */}
      <div className="flex flex-col gap-3.5 p-4">
        {/* 1. 英雄 + 胜负 + KDA + 模板单行头 */}
        <div className="flex items-center justify-between gap-3">
          <div className="flex min-w-0 items-center gap-2.5">
            <HeroPortrait heroName={h?.hero_name} heroCn={hero} size="sm" />
            <div className="min-w-0">
              <div className="flex items-center gap-1.5 text-sm font-extrabold text-white">
                <span className="truncate">{hero}</span>
                {typeof h?.win === 'boolean' && (
                  <span className={`pill ${h.win ? 'win' : 'loss'}`}>
                    {h.win ? '胜' : '负'}
                  </span>
                )}
                {kda && <span className="mono text-xs font-bold text-[#30d18d]">{kda}</span>}
              </div>
              <div className="mt-0.5 truncate text-xs text-white/50">
                {tplName}
                {ro?.quality && QUALITY_TEXT[ro.quality] ? ` · ${QUALITY_TEXT[ro.quality]}` : ''}
              </div>
            </div>
          </div>

          <div className="flex shrink-0 items-center gap-1.5">
            {job.billing_state === 'refunded' ? (
              <span className="pill ok">已退还</span>
            ) : job.cost_credits && job.cost_credits > 0 ? (
              <span className="pill neutral dm-tnum">{job.cost_credits} 积分</span>
            ) : null}

            {!undeletable && (
              <button
                type="button"
                disabled={deleting}
                title="彻底删除成片与记录（不可恢复）"
                aria-label="删除"
                data-testid="delete-job-btn"
                onClick={() => setConfirmingDelete(true)}
                className="inline-flex items-center gap-1 rounded-lg border border-white/10 bg-white/[0.03] px-2 py-1 text-[11px] font-medium text-white/55 transition hover:border-[#ef5350]/45 hover:text-[#ff8a87] cursor-pointer"
              >
                <Trash2 className="h-3 w-3" />
                <span>删除</span>
              </button>
            )}
          </div>
        </div>

        {/* 2. 进行中：进度条 + 主动终止入口（不计入消耗） */}
        {active && (
          <div className="space-y-2.5 rounded-xl border border-white/8 bg-[#08090e] p-3">
            <div className="flex items-center justify-between gap-2 text-xs text-white/75 dm-tnum">
              <span className="font-medium text-white/85">
                {showIndeterminate ? (
                  activeStageLabel
                ) : (
                  <>
                    {activeStageLabel} · <strong className="text-[#f0b849]">{pct}%</strong>
                  </>
                )}
              </span>
              {isWaitingQueue ? (
                <span className="pill gold shrink-0">
                  {queuePos > 0 ? `排队第 ${queuePos + 1} 位` : '即将接单'}
                </span>
              ) : queuePos > 0 ? (
                <span className="pill gold shrink-0">前方 {queuePos} 人排队</span>
              ) : null}
            </div>
            <div className={cn('bar !mt-0', showIndeterminate && 'indeterminate')}>
              <i style={showIndeterminate ? undefined : { width: `${pct}%` }} />
            </div>
            {isWaitingQueue && (
              <div className="text-[11px] text-white/50">
                任务正常排队中，渲染节点空闲后将自动接单录制，无需重复提交。
              </div>
            )}

            {onCancel && (
              <div className="flex flex-wrap items-center justify-between gap-2 pt-1">
                {!confirmingCancel ? (
                  <>
                    <span className="text-[11px] text-white/45">
                      支持随时主动终止，不计入积分/配额消耗
                    </span>
                    <button
                      type="button"
                      onClick={() => setConfirmingCancel(true)}
                      data-testid="cancel-job-btn"
                      className="inline-flex items-center gap-1 rounded-lg border border-[#ef5350]/35 bg-[#ef5350]/10 px-2.5 py-1 text-xs font-semibold text-[#ff8a87] transition hover:bg-[#ef5350]/20 cursor-pointer"
                    >
                      <Square className="h-3 w-3 fill-current" />
                      终止任务
                    </button>
                  </>
                ) : (
                  <div className="flex w-full flex-wrap items-center justify-between gap-2">
                    <span className="text-xs font-medium text-[#ffb3b1]">
                      确认终止？将全额退还消耗
                    </span>
                    <div className="flex items-center gap-1.5">
                      <button
                        type="button"
                        disabled={cancelling}
                        onClick={() => setConfirmingCancel(false)}
                        className="dm-btn secondary sm !py-1"
                      >
                        继续等待
                      </button>
                      <button
                        type="button"
                        disabled={cancelling}
                        onClick={() => void handleConfirmCancel()}
                        data-testid="confirm-cancel-job-btn"
                        className="inline-flex items-center gap-1 rounded-lg border-0 bg-[#ef5350] px-3 py-1 text-xs font-bold text-white transition hover:brightness-110 cursor-pointer"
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

        {job.error && !isCancelled && <div className="err !mt-0">{job.error}</div>}

        {/* 3. 高光中文标签（清爽精简） */}
        {h && Array.isArray(h.clips) && h.clips.length > 0 && (
          <div className="flex flex-wrap gap-1.5">
            {h.clips.map((c, idx) => {
              const safeType = String(c.type || '').replace(/[^a-z0-9_-]/gi, '');
              return (
                <span
                  key={c.id || idx}
                  className={`pill neutral tag ${safeType}`}
                  title={`${fmtSec(c.start_sec)} – ${fmtSec(c.end_sec)}`}
                >
                  {clipLabelCN(c.type, c.label)} · {fmtSec(c.start_sec)}
                </span>
              );
            })}
          </div>
        )}

        {/* 4. 完成态：分层的清爽操作区（主操作 2 个 + 次操作文本栏） */}
        {job.status === 'done' && (
          <div className="space-y-2.5 pt-1">
            <div className="grid grid-cols-2 gap-2">
              {onOpenPublishKit && (
                <button
                  type="button"
                  className="dm-btn sm w-full py-2"
                  data-testid="open-publish-kit-btn"
                  onClick={() => onOpenPublishKit(job)}
                >
                  <Sparkles className="h-3.5 w-3.5" />
                  发布套件 / 草稿
                </button>
              )}
              {onOpenReRender && hasOtherTemplates ? (
                <button
                  type="button"
                  data-testid="open-rerender-btn"
                  onClick={() => onOpenReRender(job)}
                  className="inline-flex w-full items-center justify-center gap-1.5 rounded-lg border border-[#f0b849]/35 bg-[#f0b849]/10 px-3 py-2 text-xs font-bold text-[#f0b849] transition hover:bg-[#f0b849]/18 cursor-pointer"
                >
                  <Layers className="h-3.5 w-3.5" />
                  换模板重剪
                </button>
              ) : vurl ? (
                <a className="btn secondary sm w-full py-2" href={vurl} download={`${job.job_id}.mp4`}>
                  <Download className="h-3.5 w-3.5" />
                  下载 MP4
                </a>
              ) : null}
            </div>

            <div className="flex items-center justify-between gap-2 border-t border-white/[0.06] pt-2.5 text-xs text-white/60">
              <div className="flex items-center gap-3">
                {vurl && (
                  <a
                    href={vurl}
                    download={`${job.job_id}.mp4`}
                    className="inline-flex items-center gap-1 text-white/70 no-underline transition hover:text-white"
                  >
                    <Download className="h-3.5 w-3.5" />
                    下载成片 MP4
                  </a>
                )}
                <button
                  type="button"
                  onClick={() => void handleCopyShare()}
                  className="inline-flex items-center gap-1 border-0 bg-transparent p-0 text-xs text-white/70 transition hover:text-white cursor-pointer"
                >
                  {copied ? (
                    <Check className="h-3.5 w-3.5 text-[#30d18d]" />
                  ) : (
                    <Share2 className="h-3.5 w-3.5" />
                  )}
                  {copied ? '已复制 ✓' : '复制分享链接'}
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

        {/* 5. 折叠详情与高光时间轴（隐藏 job_id / match_id / tick 等工程信息） */}
        <details className="group/details rounded-lg border border-white/[0.06] bg-[#08090e]/60 text-xs">
          <summary className="flex cursor-pointer list-none items-center justify-between px-3 py-1.5 text-[11px] text-white/45 hover:text-white/80">
            <span>
              任务详情{h?.clips?.length ? ` · ${h.clips.length} 段高光明细` : ''}
            </span>
            <ChevronDown className="h-3.5 w-3.5 transition-transform duration-200 group-open/details:rotate-180" />
          </summary>
          <div className="space-y-2 border-t border-white/[0.06] px-3 py-2.5 text-[11px] text-white/55">
            <div className="flex flex-wrap gap-x-3 gap-y-1">
              <span className="mono">{job.job_id}</span>
              <span className="mono">match #{job.match_id}</span>
              {ro?.bgm && BGM_TEXT[ro.bgm] && <span>BGM {BGM_TEXT[ro.bgm]}</span>}
              {ro?.watermark === false && <span>无水印</span>}
              {ro?.custom_tag && <span>角标 {ro.custom_tag}</span>}
              {job.billing_state && job.billing_state !== 'none' && (
                <span>{BILLING_STATE_TEXT[job.billing_state] || job.billing_state}</span>
              )}
            </div>
            {h && Array.isArray(h.clips) && h.clips.length > 0 && (
              <div className="table-wrap">
                <table>
                  <thead>
                    <tr>
                      <th>#</th>
                      <th>高光事件</th>
                      <th>时间段</th>
                      <th>tick</th>
                      <th>评分</th>
                    </tr>
                  </thead>
                  <tbody>
                    {h.clips.map((c, idx) => {
                      const safeType = String(c.type || '').replace(/[^a-z0-9_-]/gi, '');
                      return (
                        <tr key={c.id || idx}>
                          <td className="num">{c.id || idx + 1}</td>
                          <td className={`tag ${safeType}`}>{clipLabelCN(c.type, c.label)}</td>
                          <td className="num">
                            {fmtSec(c.start_sec)} – {fmtSec(c.end_sec)}
                          </td>
                          <td className="num">
                            {c.start_tick != null && c.end_tick != null
                              ? `${c.start_tick} – ${c.end_tick}`
                              : '—'}
                          </td>
                          <td className="num">{c.score != null ? String(c.score) : '—'}</td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            )}
          </div>
        </details>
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

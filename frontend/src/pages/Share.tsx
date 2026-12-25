import {
  ArrowRight,
  Ban,
  Check,
  Download,
  Eye,
  Heart,
  Home,
  ImageDown,
  RefreshCw,
  Share2,
  Sparkles,
} from 'lucide-react';
import { useCallback, useEffect, useRef, useState } from 'react';
import { Link, useParams, useSearchParams } from 'react-router-dom';
import { trackEvent } from '../api/analytics';
import { ApiError } from '../api/client';
import { getJob, listTemplates } from '../api/jobs';
import { recordShowcaseView, toggleShowcaseLike } from '../api/showcase';
import { BrandMark } from '../components/BrandMark';
import { HeroPortrait } from '../components/HeroPortrait';
import { useCatalog } from '../services/catalog';
import type { Job, Template } from '../types/api';
import { cn } from '../utils/cn';
import { downloadCanvasDataURL, generateSharePosterPNG } from '../utils/posterCanvas';
import {
  ACTIVE_JOB_STATUSES,
  activePipelineStep,
  appendShareTokenToMediaURL,
  clipLabelCN,
  copyText,
  fmtSec,
  formatEta,
  formatKDA,
  friendlyJobError,
  hasKDA,
  heroDisplay,
  isSafeURL,
  makeShareURL,
  stageHelperHint,
  stageText,
} from '../utils/format';

export function Share() {
  const catalog = useCatalog();
  const { id = '' } = useParams();
  const [searchParams] = useSearchParams();
  const shareToken = searchParams.get('t') || searchParams.get('share_token') || '';
  const refCode = searchParams.get('ref') || '';

  const [templates, setTemplates] = useState<Template[]>([]);
  const [job, setJob] = useState<Job | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [errorKind, setErrorKind] = useState<'not_found' | 'forbidden' | 'network' | ''>('');
  const [copied, setCopied] = useState(false);
  const [liked, setLiked] = useState(false);
  const [likeCount, setLikeCount] = useState(0);
  const [viewCount, setViewCount] = useState(0);
  const [liking, setLiking] = useState(false);
  const [generatingPoster, setGeneratingPoster] = useState(false);
  const trackedOpenJobIdRef = useRef('');
  const viewedJobIdRef = useRef('');

  useEffect(() => {
    let cancelled = false;
    listTemplates()
      .then((res) => {
        if (!cancelled && Array.isArray(res.templates) && res.templates.length > 0) {
          setTemplates(res.templates);
        }
      })
      .catch(() => {
        // ignore
      });
    return () => {
      cancelled = true;
    };
  }, []);

  const fetchShareJob = useCallback(async () => {
    if (!id) return;
    try {
      const data = await getJob(id, shareToken || undefined);
      setJob(data);
      setLiked(Boolean(data.liked_by_me));
      setLikeCount(Number(data.like_count) || 0);
      setViewCount(Number(data.view_count) || 0);
      setError('');
      setErrorKind('');
    } catch (e) {
      if (e instanceof ApiError && e.status === 404) {
        setErrorKind('not_found');
        setError('未找到该高光视频，可能已被删除或已过期。');
      } else if (e instanceof ApiError && e.status === 403) {
        setErrorKind('forbidden');
        setError('该分享链接缺少有效访问凭证或已失效，请向作者索取完整分享链接。');
      } else {
        setErrorKind('network');
        setError(`加载分享视频失败：${e instanceof Error ? e.message : '网络异常，请稍后重试'}`);
      }
    } finally {
      setLoading(false);
    }
  }, [id, shareToken]);

  useEffect(() => {
    void fetchShareJob();
  }, [fetchShareJob]);

  const isActive = Boolean(job && ACTIVE_JOB_STATUSES.has(job.status));

  useEffect(() => {
    if (!isActive) return;
    const timer = window.setInterval(() => {
      void fetchShareJob();
    }, 2000);
    return () => window.clearInterval(timer);
  }, [isActive, fetchShareJob]);

  useEffect(() => {
    if (!job) return;
    const hero = heroDisplay(job.highlights) || 'Dota 2 高光集锦';
    const kda = formatKDA(job.highlights);
    document.title = `${hero}${kda ? ` ${kda}` : ''} · DotaMoment`;
  }, [job, catalog]);

  useEffect(() => {
    if (!job?.job_id || trackedOpenJobIdRef.current === job.job_id) return;
    trackedOpenJobIdRef.current = job.job_id;
    trackEvent({
      event_name: 'share_open',
      source: 'share',
      job_id: job.job_id,
      template_id: job.template_id || undefined,
      meta: { has_ref: Boolean(refCode) },
    });
  }, [job?.job_id, job?.template_id, refCode]);

  useEffect(() => {
    if (!job?.job_id || job.status !== 'done' || viewedJobIdRef.current === job.job_id) return;
    viewedJobIdRef.current = job.job_id;
    const effectiveToken = shareToken || job.share_token || undefined;
    void recordShowcaseView(job.job_id, effectiveToken)
      .then((res) => {
        if (typeof res?.view_count === 'number') {
          setViewCount(res.view_count);
        }
      })
      .catch(() => {
        // best-effort view recording
      });
  }, [job?.job_id, job?.status, job?.share_token, shareToken]);

  const matchedTpl = job ? templates.find((t) => t.id === job.template_id) : undefined;
  const isVertical = Boolean(
    matchedTpl?.aspect === '9:16' ||
      (job?.template_id && job.template_id.toLowerCase().includes('9x16')),
  );

  const rawVideoUrl = job && job.status === 'done' && isSafeURL(job.video_url) ? job.video_url! : '';
  const videoUrl = appendShareTokenToMediaURL(rawVideoUrl, shareToken || undefined);
  const rawPosterUrl =
    job && job.status === 'done' && isSafeURL(job.poster_url) ? job.poster_url! : '';
  const posterUrl = rawPosterUrl
    ? appendShareTokenToMediaURL(rawPosterUrl, shareToken || undefined)
    : undefined;

  const h = job?.highlights;
  const hero = heroDisplay(h) || 'Dota 2 高光集锦';
  const pct = Math.max(0, Math.min(100, Number(job?.progress) || 0));
  const studioParams = new URLSearchParams();
  if (job?.template_id) studioParams.set('template', job.template_id);
  if (job?.render_options?.bgm) studioParams.set('bgm', job.render_options.bgm);
  if (typeof job?.render_options?.show_callout === 'boolean') {
    studioParams.set('callout', job.render_options.show_callout ? '1' : '0');
  }
  if (refCode) studioParams.set('ref', refCode);
  studioParams.set('src', 'share');
  const studioHref = `/studio?${studioParams.toString()}`;

  const handleCopyLink = async () => {
    if (!job) return;
    const url = makeShareURL(job.job_id, shareToken || job.share_token, refCode || undefined);
    const ok = await copyText(url);
    if (ok) {
      setCopied(true);
      window.setTimeout(() => setCopied(false), 2200);
    }
  };

  const handleToggleLike = async () => {
    if (!job || liking) return;
    setLiking(true);
    try {
      const effectiveToken = shareToken || job.share_token || undefined;
      const res = await toggleShowcaseLike(job.job_id, undefined, effectiveToken);
      setLiked(Boolean(res.liked));
      if (typeof res.like_count === 'number') {
        setLikeCount(res.like_count);
      }
    } catch {
      // ignore transient like errors
    } finally {
      setLiking(false);
    }
  };

  const handleDownloadPoster = async () => {
    if (!job || generatingPoster) return;
    setGeneratingPoster(true);
    try {
      const topClip = h && Array.isArray(h.clips) && h.clips.length > 0 ? h.clips[0] : undefined;
      const topLabelCn = topClip ? clipLabelCN(topClip.type, topClip.label, topClip.label_cn) : '';
      const shareUrl = makeShareURL(job.job_id, shareToken || job.share_token, refCode || undefined);
      const { dataUrl, filename } = await generateSharePosterPNG({
        jobId: job.job_id,
        matchId: job.match_id,
        heroCn: hero,
        kda: formatKDA(h),
        win: h?.win,
        topLabelCn,
        topSummary: topClip?.summary,
        templateName: matchedTpl?.name || job.template_id,
        posterUrl,
        shareUrl,
      });
      downloadCanvasDataURL(dataUrl, filename);
      trackEvent({
        event_name: 'poster_download',
        source: 'share',
        job_id: job.job_id,
        template_id: job.template_id || undefined,
      });
    } finally {
      setGeneratingPoster(false);
    }
  };

  const handleRetry = () => {
    setLoading(true);
    setError('');
    setErrorKind('');
    void fetchShareJob();
  };

  return (
    <div
      className="min-h-screen bg-[#050608] text-white"
      style={{
        background:
          'radial-gradient(75% 420px at 50% 0%, rgba(229,72,77,0.18) 0%, rgba(240,184,73,0.06) 45%, transparent 75%), #050608',
      }}
    >
      <main
        className={cn(
          'mx-auto px-4 pb-16 pt-5',
          isVertical ? 'max-w-[520px]' : 'max-w-[880px]',
        )}
      >
        <header className="mb-5 flex items-center justify-between gap-3">
          <Link to="/" className="no-underline">
            <BrandMark size={22} />
          </Link>
          <Link className="btn secondary sm" to={studioHref}>
            进入创作台
          </Link>
        </header>

        <section className="rounded-2xl border border-white/10 bg-gradient-to-b from-[#121520]/95 to-[#0a0c12] p-5 shadow-[0_24px_60px_rgba(0,0,0,0.65)]">
          {loading ? (
            <div className="empty">正在加载高光视频…</div>
          ) : error ? (
            <div className="py-6 text-center" data-testid="share-error-state" data-error-kind={errorKind}>
              <div className="mb-1.5 text-sm font-bold text-white">
                {errorKind === 'not_found'
                  ? '视频不存在或已删除'
                  : errorKind === 'forbidden'
                    ? '分享链接无访问权限'
                    : '网络连接异常'}
              </div>
              <div className="err !mt-0 text-sm" role="alert">
                {error}
              </div>
              <div className="mt-5 flex flex-wrap items-center justify-center gap-2.5">
                <button type="button" className="dm-btn sm" onClick={handleRetry}>
                  <RefreshCw className="h-3.5 w-3.5" />
                  重试
                </button>
                <Link to="/" className="btn secondary sm">
                  <Home className="h-3.5 w-3.5" />
                  返回首页
                </Link>
                <Link to={studioHref} className="btn secondary sm">
                  <Sparkles className="h-3.5 w-3.5" />
                  去创作台
                </Link>
              </div>
            </div>
          ) : job ? (
            <>
              {/* 英雄战绩头 */}
              <div className="flex flex-wrap items-center justify-between gap-3">
                <div className="flex items-center gap-3">
                  <HeroPortrait heroName={h?.hero_name} heroCn={hero} size="lg" />
                  <div>
                    <h1 className="m-0 flex flex-wrap items-center gap-2 text-xl font-black text-white">
                      <span>{hero}</span>
                      {h && typeof h.win === 'boolean' && (
                        <span className={`pill ${h.win ? 'win' : 'loss'}`}>
                          {h.win ? '胜利' : '惜败'}
                        </span>
                      )}
                    </h1>
                    <div className="mt-1 flex flex-wrap items-center gap-2 text-xs text-white/55">
                      <span className="mono">比赛 #{job.match_id}</span>
                      {job.template_id && <span>· {matchedTpl?.name || job.template_id}</span>}
                      {job.render_options?.custom_tag && (
                        <span className="text-[#f0b849]">· {job.render_options.custom_tag}</span>
                      )}
                    </div>
                  </div>
                </div>

                {hasKDA(h) && (
                  <div className="rounded-full border border-white/12 bg-[#07080d] px-3.5 py-1.5 text-base font-extrabold dm-tnum">
                    <span className="kda">
                      <span className="k">{h?.kills || 0}</span>
                      <span className="sep">/</span>
                      <span className="d">{h?.deaths || 0}</span>
                      <span className="sep">/</span>
                      <span className="a">{h?.assists || 0}</span>
                    </span>
                  </div>
                )}
              </div>

              {/* 高光时刻胶囊 */}
              {h && Array.isArray(h.clips) && h.clips.length > 0 && (
                <div className="mt-3.5 flex flex-wrap gap-1.5">
                  {h.clips.map((c, idx) => {
                    const safeType = String(c.type || '').replace(/[^a-z0-9_-]/gi, '');
                    return (
                      <span key={c.id || idx} className={`pill neutral tag ${safeType}`}>
                        {clipLabelCN(c.type, c.label, c.label_cn)} · {fmtSec(c.start_sec)}
                      </span>
                    );
                  })}
                </div>
              )}

              {/* 视频舞台或渲染进度 */}
              {isActive ? (() => {
                const qi = job.queue_info;
                const aheadTotal = qi ? qi.ahead_total : Number(job.queue_position) || 0;
                const isWaiting = job.status === 'ready_to_render';
                const workerOffline = Boolean(qi && !qi.worker_online);
                const etaDone = qi && qi.worker_online ? formatEta(qi.eta_done_sec) : '';
                const etaStart = qi && qi.worker_online ? formatEta(qi.eta_start_sec) : '';
                const step = activePipelineStep(job.status, job.stage);
                const helper = workerOffline
                  ? '渲染节点暂时离线，任务已安全排队，恢复后将自动完成。'
                  : stageHelperHint(job.stage, job.status, job.stage_detail);
                const showIndet = isWaiting || pct <= 0;
                return (
                  <div className="mt-5 space-y-2.5 rounded-xl border border-[#f0b849]/30 bg-[#08090e] p-4">
                    <div className="grid grid-cols-4 gap-1.5 text-[11px]">
                      {(
                        [
                          [1, '1. 解析回放'],
                          [2, '2. 排队等待'],
                          [3, '3. 实录剪辑'],
                          [4, '4. 合成出片'],
                        ] as const
                      ).map(([idx, label]) => (
                        <div
                          key={idx}
                          className={`rounded px-2 py-1 text-center font-semibold ${
                            step > idx
                              ? 'bg-[#30d18d]/15 text-[#30d18d]'
                              : step === idx
                                ? 'bg-[#f0b849]/18 text-[#f0b849]'
                                : 'bg-white/[0.04] text-white/35'
                          }`}
                        >
                          {step > idx ? '✓ ' : ''}
                          {label}
                        </div>
                      ))}
                    </div>
                    <div className="flex flex-wrap items-center justify-between gap-2 text-xs text-white/75 dm-tnum">
                      <span>
                        {isWaiting
                          ? aheadTotal > 0
                            ? `排队等待渲染 · 前方 ${aheadTotal} 个任务`
                            : '即将开始渲染'
                          : `视频生成中：${stageText(job.stage)}${pct > 0 ? ` · ${pct}%` : ''}`}
                      </span>
                      <div className="flex items-center gap-1.5">
                        {workerOffline ? (
                          <span className="pill warn">渲染节点暂离线</span>
                        ) : aheadTotal > 0 ? (
                          <span className="pill gold">前方还有 {aheadTotal} 个任务排队</span>
                        ) : null}
                        {!workerOffline && etaDone && (
                          <span className="pill info">
                            {isWaiting && etaStart ? `预计 ${etaStart} 开始 · ${etaDone} 出片` : `预计 ${etaDone} 完成`}
                          </span>
                        )}
                      </div>
                    </div>
                    <div className={`bar !mt-0${showIndet ? ' indeterminate' : ''}`}>
                      <i style={showIndet ? undefined : { width: `${pct}%` }} />
                    </div>
                    {helper && <p className="m-0 text-xs text-white/55">{helper}</p>}
                  </div>
                );
              })() : job.status === 'failed' ? (
                <div className="err mt-4">该高光任务生成失败：{friendlyJobError(job.error)}</div>
              ) : job.status === 'cancelled' ? (
                <div
                  className="mt-4 rounded-xl border border-white/15 bg-[#08090e] p-5 text-center"
                  data-testid="share-cancelled-notice"
                >
                  <div className="inline-flex items-center gap-1.5 text-sm font-bold text-white/90">
                    <Ban className="h-4 w-4 text-white/60" />
                    <span>该任务已被取消</span>
                  </div>
                  <p className="mt-1.5 mb-0 text-xs text-white/55">
                    作者已主动终止该渲染任务，因此暂无可播放成片。
                  </p>
                </div>
              ) : videoUrl ? (
                <>
                  <div
                    className={`share-video-frame mt-4 ${isVertical ? 'vertical' : 'horizontal'}`}
                    data-testid="share-video-frame"
                  >
                    <video
                      key={videoUrl}
                      src={videoUrl}
                      poster={posterUrl}
                      controls
                      playsInline
                      preload="metadata"
                    />
                  </div>

                  <div className="mt-4 flex flex-col gap-2.5 sm:flex-row">
                    <a
                      className="btn flex-1 py-3 text-sm font-bold"
                      href={videoUrl}
                      download={`${job.job_id || 'dotamoment'}.mp4`}
                      onClick={() => {
                        trackEvent({
                          event_name: 'save_album',
                          source: 'share',
                          job_id: job.job_id,
                          template_id: job.template_id || undefined,
                        });
                      }}
                    >
                      <Download className="h-4 w-4" />
                      下载保存视频
                    </a>
                    <button
                      type="button"
                      className="dm-btn secondary flex-1 py-3 text-sm"
                      onClick={() => void handleCopyLink()}
                    >
                      {copied ? <Check className="h-4 w-4 text-[#30d18d]" /> : <Share2 className="h-4 w-4" />}
                      {copied ? '已复制分享链接 ✓' : '复制分享链接'}
                    </button>
                  </div>

                  <div className="mt-2.5 flex flex-wrap items-center justify-between gap-2.5">
                    <div className="flex items-center gap-2">
                      <button
                        type="button"
                        disabled={liking}
                        data-testid="share-like-btn"
                        onClick={() => void handleToggleLike()}
                        className={cn(
                          'dm-btn secondary sm',
                          liked && '!border-[#ff6b68]/50 !bg-[#ff6b68]/12 !text-[#ff8a87]',
                        )}
                      >
                        <Heart className={cn('h-3.5 w-3.5', liked && 'fill-current')} />
                        <span>{liked ? '已赞' : '点赞'}</span>
                        <span className="dm-tnum">{likeCount}</span>
                      </button>
                      {viewCount > 0 && (
                        <span
                          className="inline-flex items-center gap-1 rounded-lg border border-white/10 bg-white/[0.03] px-2.5 py-1.5 text-xs text-white/65 dm-tnum"
                          data-testid="share-view-count"
                        >
                          <Eye className="h-3.5 w-3.5" />
                          {viewCount} 次观看
                        </span>
                      )}
                    </div>

                    <button
                      type="button"
                      disabled={generatingPoster}
                      data-testid="share-poster-btn"
                      onClick={() => void handleDownloadPoster()}
                      className="dm-btn secondary sm"
                    >
                      <ImageDown className="h-3.5 w-3.5 text-[#f0b849]" />
                      {generatingPoster ? '海报生成中…' : '保存战报海报'}
                    </button>
                  </div>
                </>
              ) : (
                <div className="empty">视频暂不可用，请稍后刷新查看。</div>
              )}
            </>
          ) : null}
        </section>

        {/* 高转化裂变卡片 */}
        <section
          className="mt-5 rounded-2xl border border-[#e5484d]/35 p-6 text-center"
          style={{
            background:
              'radial-gradient(80% 110% at 50% 0%, rgba(229,72,77,0.22) 0%, transparent 72%), #0d0f16',
          }}
        >
          <div className="mb-2 inline-flex items-center gap-1.5 text-[11px] font-bold uppercase tracking-[0.16em] text-[#f0b849]">
            <Sparkles className="h-3.5 w-3.5" />
            DOTAMOMENT ONE-CLICK
          </div>
          <h2 className="m-0 text-xl font-black text-white">想要同款电竞高光大片？</h2>
          <p className="mt-2 mb-5 text-xs leading-relaxed text-white/70">
            输入你的 Dota 2 好友代码，自动识别暴走 / 四杀 / 三杀 / 团战 / 抢盾，一键生成 16:9 与 9:16
            个人集锦。
          </p>
          <Link
            className="btn gold w-full py-3 text-sm font-extrabold"
            to={studioHref}
            onClick={() => {
              trackEvent({
                event_name: 'share_cta_click',
                source: 'share',
                job_id: job?.job_id || id || undefined,
                template_id: job?.template_id || undefined,
                meta: { has_ref: Boolean(refCode) },
              });
            }}
          >
            一键做同款高光视频
            <ArrowRight className="h-4 w-4" />
          </Link>
        </section>
      </main>
    </div>
  );
}

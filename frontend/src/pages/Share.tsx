import { ArrowRight, Check, Download, Share2, Sparkles } from 'lucide-react';
import { useCallback, useEffect, useRef, useState } from 'react';
import { Link, useParams, useSearchParams } from 'react-router-dom';
import { trackEvent } from '../api/analytics';
import { ApiError } from '../api/client';
import { getJob, listTemplates } from '../api/jobs';
import { BrandMark } from '../components/BrandMark';
import { HeroPortrait } from '../components/HeroPortrait';
import type { Job, Template } from '../types/api';
import { cn } from '../utils/cn';
import {
  ACTIVE_JOB_STATUSES,
  FALLBACK_TEMPLATE,
  appendShareTokenToMediaURL,
  clipLabelCN,
  copyText,
  fmtSec,
  formatKDA,
  hasKDA,
  heroDisplay,
  isSafeURL,
  makeShareURL,
  stageText,
} from '../utils/format';

export function Share() {
  const { id = '' } = useParams();
  const [searchParams] = useSearchParams();
  const shareToken = searchParams.get('t') || searchParams.get('share_token') || '';
  const refCode = searchParams.get('ref') || '';

  const [templates, setTemplates] = useState<Template[]>([FALLBACK_TEMPLATE]);
  const [job, setJob] = useState<Job | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [copied, setCopied] = useState(false);
  const trackedOpenJobIdRef = useRef('');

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
      setError('');
    } catch (e) {
      if (e instanceof ApiError && e.status === 404) {
        setError('未找到该高光视频，可能已被删除或已过期。');
      } else if (e instanceof ApiError && e.status === 403) {
        setError('该分享链接缺少有效访问凭证或已失效，请向作者索取完整分享链接。');
      } else {
        setError(`加载分享视频失败：${e instanceof Error ? e.message : '未知错误'}`);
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
  }, [job]);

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
  const studioHref = refCode ? `/studio?ref=${encodeURIComponent(refCode)}` : '/studio';

  const handleCopyLink = async () => {
    if (!job) return;
    const url = makeShareURL(job.job_id, shareToken || job.share_token);
    const ok = await copyText(url);
    if (ok) {
      setCopied(true);
      window.setTimeout(() => setCopied(false), 2200);
    }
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
            <BrandMark size={22} uppercase />
          </Link>
          <Link className="btn secondary sm" to={studioHref}>
            进入创作台
          </Link>
        </header>

        <section className="rounded-2xl border border-white/10 bg-gradient-to-b from-[#121520]/95 to-[#0a0c12] p-5 shadow-[0_24px_60px_rgba(0,0,0,0.65)]">
          {loading ? (
            <div className="empty">正在加载高光视频…</div>
          ) : error ? (
            <div className="text-center py-6">
              <div className="err !mt-0 text-sm">{error}</div>
              <Link to={studioHref} className="btn secondary sm mt-4">
                返回 DotaMoment 首页
              </Link>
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
                        {clipLabelCN(c.type, c.label)} · {fmtSec(c.start_sec)}
                      </span>
                    );
                  })}
                </div>
              )}

              {/* 视频舞台或渲染进度 */}
              {isActive ? (
                <div className="mt-5 rounded-xl border border-[#f0b849]/30 bg-[#08090e] p-4">
                  <div className="flex items-center justify-between text-xs text-white/75 dm-tnum">
                    <span>
                      视频生成中：{stageText(job.stage)} · {pct}%
                    </span>
                    {Number(job.queue_position) > 0 && (
                      <span className="pill gold">前方还有 {job.queue_position} 个任务排队</span>
                    )}
                  </div>
                  <div className="bar">
                    <i style={{ width: `${pct}%` }} />
                  </div>
                </div>
              ) : job.status === 'failed' ? (
                <div className="err mt-4">该高光任务生成失败：{job.error || '未知错误'}</div>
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

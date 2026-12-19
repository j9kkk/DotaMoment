import { useCallback, useEffect, useRef, useState } from 'react';
import { Link, useParams, useSearchParams } from 'react-router-dom';
import { trackEvent } from '../api/analytics';
import { ApiError } from '../api/client';
import { getJob, listTemplates } from '../api/jobs';
import type { Job, Template } from '../types/api';
import {
  ACTIVE_JOB_STATUSES,
  FALLBACK_TEMPLATE,
  appendShareTokenToMediaURL,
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
    <main className={`share-main${!isVertical ? ' landscape' : ''}`}>
      <header className="share-topbar">
        <Link className="share-brand" to="/studio">
          <strong>DotaMoment</strong>
          <span className="ver-badge">高光时刻</span>
        </Link>
        <Link className="btn secondary sm" to={studioHref}>
          返回工作台
        </Link>
      </header>

      <section className="share-card">
        {loading ? (
          <div className="empty">正在加载高光视频…</div>
        ) : error ? (
          <div>
            <div className="err" style={{ marginTop: 0 }}>
              {error}
            </div>
            <Link to={studioHref} className="btn secondary sm" style={{ marginTop: 12 }}>
              返回 DotaMoment 首页
            </Link>
          </div>
        ) : job ? (
          <>
            <div className="share-hero-row">
              <h1 className="share-hero-title">
                <span>{hero}</span>
                {h && typeof h.win === 'boolean' && (
                  <span className={`pill ${h.win ? 'win' : 'loss'}`}>
                    {h.win ? '胜利' : '惜败'}
                  </span>
                )}
              </h1>
              {hasKDA(h) && (
                <div className="share-kda">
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

            <div className="share-meta-line">
              <span>比赛 #{job.match_id}</span>
              {job.template_id && <span>· {matchedTpl?.name || job.template_id}</span>}
              {job.render_options?.custom_tag && <span>· {job.render_options.custom_tag}</span>}
            </div>

            {h && Array.isArray(h.clips) && h.clips.length > 0 && (
              <div className="share-tags">
                {h.clips.map((c, idx) => {
                  const safeType = String(c.type || '').replace(/[^a-z0-9_-]/gi, '');
                  return (
                    <span key={c.id || idx} className={`share-tag-chip tag ${safeType}`}>
                      {c.label || c.type || 'HIGHLIGHT'} · {fmtSec(c.start_sec)}
                    </span>
                  );
                })}
              </div>
            )}

            {isActive ? (
              <>
                <div className="stage-row">
                  <span>
                    视频生成中：{stageText(job.stage)} · {pct}%
                  </span>
                  {Number(job.queue_position) > 0 && (
                    <span className="queue-badge">前方还有 {job.queue_position} 个任务排队</span>
                  )}
                </div>
                <div className="bar">
                  <i style={{ width: `${pct}%` }} />
                </div>
              </>
            ) : job.status === 'failed' ? (
              <div className="err">该高光任务生成失败：{job.error || '未知错误'}</div>
            ) : videoUrl ? (
              <>
                <div
                  className={`share-video-frame ${isVertical ? 'vertical' : 'horizontal'}`}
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

                <div className="share-cta-stack">
                  <a
                    className="btn share-download-btn"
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
                    下载保存视频
                  </a>
                  <button
                    type="button"
                    className="secondary"
                    onClick={() => void handleCopyLink()}
                  >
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

      <section className="share-conv-card">
        <h2>想要同款高光视频？</h2>
        <p>输入你的 Dota 2 好友代码，自动识别暴走 / 四杀 / 三杀 / 团战 / 抢盾，一键生成个人集锦。</p>
        <Link
          className="btn share-conv-btn"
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
        </Link>
      </section>
    </main>
  );
}

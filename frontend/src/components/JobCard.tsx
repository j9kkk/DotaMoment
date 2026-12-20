import { useState } from 'react';
import type { Job, Template } from '../types/api';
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
  templateOptionLabel,
} from '../utils/format';

interface JobCardProps {
  job: Job;
  templates: Template[];
  onDelete: (job: Job) => Promise<void>;
  onReRender?: (job: Job, templateId: string) => Promise<void>;
  onOpenPublishKit?: (job: Job) => void;
  onNotify?: (msg: string, kind?: '' | 'ok' | 'error') => void;
}

export function JobCard({
  job,
  templates,
  onDelete,
  onReRender,
  onOpenPublishKit,
  onNotify,
}: JobCardProps) {
  const [deleting, setDeleting] = useState(false);
  const [rerendering, setRerendering] = useState(false);
  const [copied, setCopied] = useState(false);

  const h = job.highlights;
  const tpl = templates.find((t) => t.id === job.template_id);
  const tplName = tpl ? tpl.name : job.template_id;
  const ro = job.render_options;

  const metaParts: Array<{ text: string; highlight?: boolean }> = [];
  if (h) {
    const hero = heroDisplay(h);
    const kda = formatKDA(h);
    const res = typeof h.win === 'boolean' ? (h.win ? '胜' : '负') : '';
    const lead = [hero, res, kda].filter(Boolean).join(' · ');
    if (lead) metaParts.push({ text: lead, highlight: true });
  }
  metaParts.push({ text: `match ${job.match_id}` });
  metaParts.push({ text: `steam32 ${job.steam32_id}` });
  metaParts.push({ text: `模板 ${tplName}` });

  if (ro) {
    if (ro.quality && QUALITY_TEXT[ro.quality]) {
      metaParts.push({ text: QUALITY_TEXT[ro.quality] });
    }
    if (ro.bgm && BGM_TEXT[ro.bgm]) {
      metaParts.push({ text: `BGM ${BGM_TEXT[ro.bgm]}` });
    }
    if (ro.watermark === false) {
      metaParts.push({ text: '无水印' });
    }
    if (ro.custom_tag) {
      metaParts.push({ text: `角标 ${ro.custom_tag}` });
    }
  }
  if (h && Array.isArray(h.clips)) {
    metaParts.push({ text: `${h.clips.length} 段高光` });
  }
  if (job.billing_state && job.billing_state !== 'none') {
    const bLabel = BILLING_STATE_TEXT[job.billing_state] || job.billing_state;
    const costStr = job.cost_credits && job.cost_credits > 0 ? ` · ${job.cost_credits} 积分` : '';
    metaParts.push({ text: `${bLabel}${costStr}` });
  }

  const undeletable = job.status === 'analyzing' || job.status === 'rendering';
  const active = ACTIVE_JOB_STATUSES.has(job.status);
  const pct = Math.max(0, Math.min(100, Number(job.progress) || 0));
  const safeStatus = String(job.status || '').replace(/[^a-z0-9_-]/gi, '');
  const vurl = job.status === 'done' && isSafeURL(job.video_url) ? job.video_url! : '';
  const coverUrl = job.status === 'done' && isSafeURL(job.cover_url) ? job.cover_url : undefined;
  const posterUrl = job.status === 'done' && isSafeURL(job.poster_url) ? job.poster_url : undefined;
  const purl = coverUrl || posterUrl;
  const batchShort = job.batch_id ? job.batch_id.replace(/^b_/, '').slice(0, 8) : '';
  const sharePath = makeSharePath(job.job_id, job.share_token);
  const otherTemplates = templates.filter((t) => t.id !== job.template_id);

  const handleDelete = async () => {
    if (undeletable || deleting) return;
    setDeleting(true);
    try {
      await onDelete(job);
    } finally {
      setDeleting(false);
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

  const handleReRenderChange = async (targetTemplateId: string) => {
    if (!targetTemplateId || !onReRender || rerendering) return;
    setRerendering(true);
    try {
      await onReRender(job, targetTemplateId);
    } finally {
      setRerendering(false);
    }
  };

  return (
    <article className="job" data-job-id={job.job_id}>
      <div className="job-head">
        <span className="job-id">{job.job_id}</span>
        {batchShort && (
          <span className="pill purple" data-testid="batch-badge" title={`双出批次 ${job.batch_id}`}>
            批次 #{batchShort}
          </span>
        )}
        <div className="job-meta">
          {metaParts.map((part, idx) => (
            <span
              key={`${idx}-${part.text}`}
              className={`meta-part${part.highlight ? ' hero-highlight' : ''}`}
            >
              {part.text}
            </span>
          ))}
        </div>
        <span className={`status ${safeStatus}`}>{statusText(job.status)}</span>
        <button
          type="button"
          className="del"
          disabled={undeletable || deleting}
          title={undeletable ? '任务进行中，暂不能删除' : '删除该任务及其成片'}
          onClick={() => void handleDelete()}
        >
          {deleting ? '删除中…' : '删除'}
        </button>
      </div>

      {active && (
        <>
          <div className="stage-row">
            <span>
              {stageText(job.stage)} · {pct}%
            </span>
            {Number(job.queue_position) > 0 && (
              <span className="queue-badge">前方还有 {job.queue_position} 个任务排队</span>
            )}
          </div>
          <div className="bar">
            <i style={{ width: `${pct}%` }} />
          </div>
        </>
      )}

      {job.error && <div className="err">{job.error}</div>}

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

      {vurl && (
        <div className="video-wrap">
          <video key={vurl} src={vurl} poster={purl} controls playsInline preload="metadata" />
        </div>
      )}

      {job.status === 'done' && (
        <div className="video-actions">
          {vurl && (
            <a className="btn sm" href={vurl} download={`${job.job_id}.mp4`}>
              下载成片 MP4
            </a>
          )}
          <button type="button" className="secondary sm" onClick={() => void handleCopyShare()}>
            {copied ? '已复制链接 ✓' : '复制分享链接'}
          </button>
          {onOpenPublishKit && (
            <button
              type="button"
              className="secondary sm"
              data-testid="open-publish-kit-btn"
              onClick={() => onOpenPublishKit(job)}
            >
              发布套件 / 剪映草稿
            </button>
          )}
          <a
            className="btn secondary sm"
            href={sharePath}
            target="_blank"
            rel="noopener noreferrer"
          >
            分享页预览
          </a>

          {onReRender && (
            <div className="rerender">
              <select
                aria-label="换模板重剪"
                value=""
                disabled={otherTemplates.length === 0 || rerendering}
                title={
                  otherTemplates.length === 0 ? '没有其他可用模板' : '选择其他模板，复用母带秒级重剪'
                }
                onChange={(e) => void handleReRenderChange(e.target.value)}
              >
                <option value="">{rerendering ? '提交重剪中…' : '换模板重剪…'}</option>
                {otherTemplates.map((t) => (
                  <option key={t.id} value={t.id}>
                    {templateOptionLabel(t)}
                  </option>
                ))}
              </select>
            </div>
          )}
        </div>
      )}
    </article>
  );
}

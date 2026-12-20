import { useCallback, useEffect, useMemo, useState } from 'react';
import { Link } from 'react-router-dom';
import { createJob, deleteJob, listJobs, listTemplates } from '../api/jobs';
import { JobCard } from '../components/JobCard';
import { PublishKitModal } from '../components/PublishKitModal';
import { useAuth } from '../context/AuthContext';
import type { Job, Template } from '../types/api';
import { ACTIVE_JOB_STATUSES, FALLBACK_TEMPLATE, statusText } from '../utils/format';

type StatusFilter = 'all' | 'active' | 'done' | 'failed';

export function Jobs() {
  const { auth, refreshAuth } = useAuth();
  const [jobs, setJobs] = useState<Job[]>([]);
  const [templates, setTemplates] = useState<Template[]>([FALLBACK_TEMPLATE]);
  const [filter, setFilter] = useState<StatusFilter>('all');
  const [loading, setLoading] = useState(true);
  const [publishKitJob, setPublishKitJob] = useState<Job | null>(null);

  // 严格分离 pollError 与 notice：轮询瞬断不会污染/覆盖用户操作通知，轮询恢复自动清空 pollError
  const [notice, setNotice] = useState('');
  const [noticeKind, setNoticeKind] = useState<'' | 'ok' | 'error'>('');
  const [pollError, setPollError] = useState('');

  const showNotice = useCallback((msg: string, kind: '' | 'ok' | 'error' = '') => {
    setNotice(msg);
    setNoticeKind(kind);
  }, []);

  useEffect(() => {
    let cancelled = false;
    listTemplates()
      .then((res) => {
        if (!cancelled && Array.isArray(res.templates) && res.templates.length > 0) {
          setTemplates(res.templates);
        }
      })
      .catch(() => {
        // fallback template
      });
    return () => {
      cancelled = true;
    };
  }, []);

  const refreshJobs = useCallback(async () => {
    try {
      const data = await listJobs(50);
      setJobs(Array.isArray(data) ? data : []);
      setPollError('');
    } catch (e) {
      setPollError(`读取任务列表失败：${e instanceof Error ? e.message : '网络异常'}`);
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void refreshJobs();
  }, [refreshJobs, auth.authenticated]);

  const hasActiveJobs = useMemo(
    () => jobs.some((j) => ACTIVE_JOB_STATUSES.has(j.status)),
    [jobs],
  );

  useEffect(() => {
    if (!hasActiveJobs && !pollError) return;
    const timer = window.setInterval(() => {
      void refreshJobs();
    }, 2000);
    return () => window.clearInterval(timer);
  }, [hasActiveJobs, pollError, refreshJobs]);

  const filteredJobs = useMemo(() => {
    if (filter === 'all') return jobs;
    if (filter === 'active') return jobs.filter((j) => ACTIVE_JOB_STATUSES.has(j.status));
    return jobs.filter((j) => j.status === filter);
  }, [jobs, filter]);

  const counts = useMemo(
    () => ({
      all: jobs.length,
      active: jobs.filter((j) => ACTIVE_JOB_STATUSES.has(j.status)).length,
      done: jobs.filter((j) => j.status === 'done').length,
      failed: jobs.filter((j) => j.status === 'failed').length,
    }),
    [jobs],
  );

  const handleDelete = async (job: Job) => {
    try {
      await deleteJob(job.job_id);
      showNotice(`已删除任务 ${job.job_id}`, 'ok');
      await Promise.all([refreshJobs(), refreshAuth()]);
    } catch (e) {
      showNotice(`删除失败：${e instanceof Error ? e.message : '未知错误'}`, 'error');
      await refreshJobs();
    }
  };

  const handleReRender = async (job: Job, targetTemplateId: string) => {
    try {
      const ro = job.render_options;
      const res = await createJob({
        match_id: job.match_id,
        steam32_id: job.steam32_id,
        template_id: targetTemplateId,
        quality: ro?.quality || 'social',
        bgm: ro?.bgm || '',
        watermark: typeof ro?.watermark === 'boolean' ? ro.watermark : undefined,
        custom_tag: ro?.custom_tag || undefined,
        custom_clips: ro?.custom_clips && ro.custom_clips.length > 0 ? ro.custom_clips : undefined,
      });
      const targetName = templates.find((t) => t.id === targetTemplateId)?.name || targetTemplateId;
      if (res.reused) {
        showNotice(`已复用该模板任务 ${res.job_id}（${statusText(res.status)}）`, '');
      } else {
        showNotice(`已提交换模板重剪：${targetName}`, 'ok');
      }
      await Promise.all([refreshJobs(), refreshAuth()]);
    } catch (e) {
      showNotice(`换模板重剪失败：${e instanceof Error ? e.message : '未知错误'}`, 'error');
    }
  };

  return (
    <main className="page-main">
      <div className="page-header">
        <div>
          <h1>我的成片库</h1>
          <p className="page-sub">
            {auth.auth_enabled
              ? '仅展示归属当前账号 / 访客会话的高光任务，分享链接默认携带防枚举访问令牌。'
              : '查看所有已生成的高光成片、下载 MP4、复制分享链接或秒级换模板重剪。'}
          </p>
        </div>
        <div style={{ display: 'flex', gap: 8 }}>
          <button type="button" className="secondary sm" onClick={() => void refreshJobs()}>
            刷新列表
          </button>
          <Link to="/studio" className="btn sm">
            + 新建高光任务
          </Link>
        </div>
      </div>

      <div className="filter-tabs" role="tablist" aria-label="任务状态过滤">
        {(
          [
            ['all', `全部 (${counts.all})`],
            ['active', `进行中 (${counts.active})`],
            ['done', `已完成 (${counts.done})`],
            ['failed', `失败 (${counts.failed})`],
          ] as Array<[StatusFilter, string]>
        ).map(([key, label]) => (
          <button
            key={key}
            type="button"
            role="tab"
            aria-selected={filter === key}
            className={`filter-tab${filter === key ? ' active' : ''}`}
            onClick={() => setFilter(key)}
          >
            {label}
          </button>
        ))}
      </div>

      {pollError && (
        <div className="notice error" role="alert" data-testid="poll-error">
          {pollError}
        </div>
      )}

      {notice && (
        <div
          className={`notice${noticeKind ? ` ${noticeKind}` : ''}`}
          role="status"
          data-testid="notice-bar"
        >
          <span>{notice}</span>
          <button type="button" className="secondary sm" onClick={() => setNotice('')}>
            关闭
          </button>
        </div>
      )}

      {loading ? (
        <div className="empty">正在加载任务列表…</div>
      ) : filteredJobs.length === 0 ? (
        <div className="empty">
          {filter === 'all' ? '暂无任务，去工作台挑一场高光对局吧。' : '当前筛选条件下没有任务。'}
        </div>
      ) : (
        <div className="list">
          {filteredJobs.map((job) => (
            <JobCard
              key={job.job_id}
              job={job}
              templates={templates}
              onDelete={handleDelete}
              onReRender={handleReRender}
              onOpenPublishKit={(item) => setPublishKitJob(item)}
              onNotify={showNotice}
            />
          ))}
        </div>
      )}

      <PublishKitModal
        open={Boolean(publishKitJob)}
        job={publishKitJob}
        onClose={() => setPublishKitJob(null)}
        onNotify={showNotice}
      />
    </main>
  );
}

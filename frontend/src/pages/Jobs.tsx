import { Film, Plus, RefreshCw } from 'lucide-react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { Link } from 'react-router-dom';
import { getBillingPlans } from '../api/billing';
import { cancelJob, createJob, deleteJob, listJobs, listTemplates } from '../api/jobs';
import { CreatorRecapCard } from '../components/CreatorRecapCard';
import { JobCard } from '../components/JobCard';
import { PublishKitModal } from '../components/PublishKitModal';
import { ReRenderModal } from '../components/ReRenderModal';
import { useAuth } from '../context/AuthContext';
import { useCatalog } from '../services/catalog';
import type { Job, PublishJobResponse, Template } from '../types/api';
import { ACTIVE_JOB_STATUSES, statusText } from '../utils/format';

const TERMINAL_JOB_STATUSES = new Set(['done', 'failed', 'cancelled']);

type StatusFilter = 'all' | 'active' | 'done' | 'failed' | 'cancelled';

export function Jobs() {
  const { auth, refreshAuth } = useAuth();
  useCatalog();
  const [jobs, setJobs] = useState<Job[]>([]);
  const [templates, setTemplates] = useState<Template[]>([]);
  const [premiumTemplateIds, setPremiumTemplateIds] = useState<string[]>([]);
  const [filter, setFilter] = useState<StatusFilter>('all');
  const [loading, setLoading] = useState(true);
  const [publishKitJob, setPublishKitJob] = useState<Job | null>(null);
  const [reRenderJob, setReRenderJob] = useState<Job | null>(null);

  // 严格分离 pollError 与 notice：轮询瞬断不会污染/覆盖用户操作通知，轮询恢复自动清空 pollError
  const [notice, setNotice] = useState('');
  const [noticeKind, setNoticeKind] = useState<'' | 'ok' | 'error'>('');
  const [pollError, setPollError] = useState('');
  const prevJobStatusesRef = useRef<Map<string, string>>(new Map());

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
    getBillingPlans()
      .then((res) => {
        if (!cancelled && res.pricing && Array.isArray(res.pricing.premium_template_ids)) {
          setPremiumTemplateIds(res.pricing.premium_template_ids);
        }
      })
      .catch(() => {
        // ignore
      });
    return () => {
      cancelled = true;
    };
  }, []);

  const refreshJobs = useCallback(async () => {
    try {
      const data = await listJobs(50);
      const list = Array.isArray(data) ? data : [];
      let anyEnteredTerminal = false;
      const nextMap = new Map<string, string>();
      for (const item of list) {
        nextMap.set(item.job_id, item.status);
        const prevStatus = prevJobStatusesRef.current.get(item.job_id);
        if (
          prevStatus &&
          ACTIVE_JOB_STATUSES.has(prevStatus) &&
          TERMINAL_JOB_STATUSES.has(item.status)
        ) {
          anyEnteredTerminal = true;
        }
      }
      prevJobStatusesRef.current = nextMap;
      setJobs(list);
      setPollError('');
      if (anyEnteredTerminal) {
        void refreshAuth();
      }
    } catch (e) {
      setPollError(`读取任务列表失败：${e instanceof Error ? e.message : '网络异常'}`);
    } finally {
      setLoading(false);
    }
  }, [refreshAuth]);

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
      cancelled: jobs.filter((j) => j.status === 'cancelled').length,
    }),
    [jobs],
  );

  // 若当前位于「已终止」筛选 Tab，且最后一条已终止任务被删除导致 Tab 消失，自动回退至「全部」
  useEffect(() => {
    if (filter === 'cancelled' && counts.cancelled === 0) {
      setFilter('all');
    }
  }, [filter, counts.cancelled]);

  const handleDelete = async (job: Job) => {
    try {
      await deleteJob(job.job_id);
      showNotice(`已彻底删除任务 ${job.job_id} 及关联成片文件（不可恢复）`, 'ok');
      await Promise.all([refreshJobs(), refreshAuth()]);
    } catch (e) {
      showNotice(`删除失败：${e instanceof Error ? e.message : '未知错误'}`, 'error');
      await refreshJobs();
    }
  };

  const handleCancel = async (job: Job) => {
    try {
      const res = await cancelJob(job.job_id);
      showNotice(
        res.refunded
          ? `已主动终止任务 ${job.job_id}，消耗的积分/配额已全额退还`
          : `已主动终止任务 ${job.job_id}（未计入消耗）`,
        'ok',
      );
      await Promise.all([refreshJobs(), refreshAuth()]);
    } catch (e) {
      showNotice(`终止任务失败：${e instanceof Error ? e.message : '未知错误'}`, 'error');
      await refreshJobs();
    }
  };

  const handleReRender = async (job: Job, targetTemplateId: string) => {
    const ro = job.render_options;
    const res = await createJob({
      match_id: job.match_id,
      steam32_id: job.steam32_id,
      template_id: targetTemplateId,
      quality: ro?.quality || 'social',
      bgm: typeof ro?.bgm === 'string' ? ro.bgm : '',
      watermark: typeof ro?.watermark === 'boolean' ? ro.watermark : undefined,
      show_callout: typeof ro?.show_callout === 'boolean' ? ro.show_callout : undefined,
      custom_tag: ro?.custom_tag || undefined,
      custom_clips: ro?.custom_clips && ro.custom_clips.length > 0 ? ro.custom_clips : undefined,
      clip_source: ro?.clip_source || undefined,
    });
    const targetName = templates.find((t) => t.id === targetTemplateId)?.name || targetTemplateId;
    if (res.reused) {
      showNotice(`已复用该模板任务 ${res.job_id}（${statusText(res.status)}）`, '');
    } else {
      showNotice(`已提交换模板重剪：${targetName}`, 'ok');
    }
    await Promise.all([refreshJobs(), refreshAuth()]);
  };

  const handleRetryRender = async (job: Job) => {
    try {
      const ro = job.render_options;
      const res = await createJob({
        match_id: job.match_id,
        steam32_id: job.steam32_id,
        template_id: job.template_id,
        force: true,
        quality: ro?.quality || 'social',
        bgm: typeof ro?.bgm === 'string' ? ro.bgm : '',
        watermark: typeof ro?.watermark === 'boolean' ? ro.watermark : undefined,
        show_callout: typeof ro?.show_callout === 'boolean' ? ro.show_callout : undefined,
        custom_tag: ro?.custom_tag || undefined,
        custom_clips: ro?.custom_clips && ro.custom_clips.length > 0 ? ro.custom_clips : undefined,
        clip_source: ro?.clip_source || undefined,
      });
      showNotice(`已提交重新渲染任务 ${res.job_id}`, 'ok');
      await Promise.all([refreshJobs(), refreshAuth()]);
    } catch (e) {
      showNotice(`重新渲染提交失败：${e instanceof Error ? e.message : '未知错误'}`, 'error');
    }
  };

  const handlePublishChange = useCallback((jobId: string, res: PublishJobResponse) => {
    setJobs((prev) =>
      prev.map((item) =>
        item.job_id === jobId
          ? { ...item, is_public: res.is_public, is_featured: res.is_featured }
          : item,
      ),
    );
  }, []);

  return (
    <div className="dm-shell-bg">
      <main className="page-main">
        <div className="page-header">
          <div>
            <div className="mb-1.5 inline-flex items-center gap-2 text-[11px] font-bold uppercase tracking-[0.16em] text-[#f0b849]">
              <Film className="h-3.5 w-3.5" />
              MEDIA LIBRARY
            </div>
            <h1>我的成片库</h1>
            <p className="page-sub">
              {auth.auth_enabled
                ? '仅展示归属当前账号 / 访客会话的高光成片；进行中的任务可随时主动终止且全额退还。'
                : '查看所有已生成的高光成片、下载 MP4、复制分享链接、导出发布套件或换模板重剪。'}
            </p>
          </div>
          <div className="flex items-center gap-2">
            <button type="button" className="dm-btn secondary sm" onClick={() => void refreshJobs()}>
              <RefreshCw className="h-3.5 w-3.5" />
              刷新列表
            </button>
            <Link to="/studio" className="btn sm">
              <Plus className="h-3.5 w-3.5" />
              新建高光任务
            </Link>
          </div>
        </div>

        {/* WS5: 创作者生涯回顾卡片（仅登录用户展示） */}
        {auth.authenticated && <CreatorRecapCard />}

        <div className="filter-tabs" role="tablist" aria-label="任务状态过滤">
          {(
            [
              ['all', `全部 (${counts.all})`],
              ['active', `进行中 (${counts.active})`],
              ['done', `已完成 (${counts.done})`],
              ['failed', `失败 (${counts.failed})`],
              ...(counts.cancelled > 0 ? ([['cancelled', `已终止 (${counts.cancelled})`]] as Array<[StatusFilter, string]>) : []),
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
            <button type="button" className="dm-btn secondary sm" onClick={() => setNotice('')}>
              关闭
            </button>
          </div>
        )}

        {loading ? (
          <div className="empty">正在加载任务列表…</div>
        ) : filteredJobs.length === 0 ? (
          <div className="rounded-2xl border border-dashed border-white/10 bg-[#0b0d13]/70 py-14 text-center">
            <p className="m-0 text-sm text-white/55">
              {filter === 'all' ? '暂无任务，去工作台挑一场高光对局吧。' : '当前筛选条件下没有任务。'}
            </p>
            <Link to="/studio" className="btn sm mt-4">
              前往创作台一键出片
            </Link>
          </div>
        ) : (
          <div
            data-testid="jobs-grid"
            className="grid items-stretch gap-4 grid-cols-[repeat(auto-fill,minmax(min(100%,290px),1fr))]"
          >
            {filteredJobs.map((job) => (
              <JobCard
                key={job.job_id}
                job={job}
                templates={templates}
                onDelete={handleDelete}
                onCancel={handleCancel}
                onOpenReRender={(item) => setReRenderJob(item)}
                onRetryRender={handleRetryRender}
                onOpenPublishKit={(item) => setPublishKitJob(item)}
                onPublishChange={handlePublishChange}
                onNotify={showNotice}
              />
            ))}
          </div>
        )}

        <ReRenderModal
          open={Boolean(reRenderJob)}
          job={reRenderJob}
          templates={templates}
          premiumTemplateIds={premiumTemplateIds}
          onClose={() => setReRenderJob(null)}
          onConfirm={handleReRender}
        />

        <PublishKitModal
          open={Boolean(publishKitJob)}
          job={publishKitJob}
          onClose={() => setPublishKitJob(null)}
          onNotify={showNotice}
        />
      </main>
    </div>
  );
}

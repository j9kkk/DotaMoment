import type { DotaMomentGlobalData } from '../../app';
import type { Job } from '../../types/api';
import { trackEvent } from '../../services/analytics';
import { deleteJob, listJobs, subscribeJob } from '../../services/api';
import { getSubscribeTemplateId } from '../../services/config';
import {
  ACTIVE_JOB_STATUSES,
  billingStateText,
  buildSharePagePath,
  buildSubscribePagePath,
  fmtISOTime,
  formatKDA,
  heroDisplay,
  stageText,
  statusText,
} from '../../services/format';
import { resolveMediaURL, saveVideoToAlbum } from '../../services/media';
import { getDefaultAdapter } from '../../services/wx_adapter';

interface JobViewItem extends Job {
  heroLabel: string;
  kdaText: string;
  statusLabel: string;
  statusTone: 'ok' | 'bad' | 'accent' | 'warn';
  stageLabel: string;
  billingLabel: string;
  createdLabel: string;
  isActive: boolean;
  posterFullUrl: string;
}

function statusToTone(status: string): 'ok' | 'bad' | 'accent' | 'warn' {
  if (status === 'done') return 'ok';
  if (status === 'failed') return 'bad';
  if (status === 'rendering') return 'accent';
  return 'warn';
}

let pollTimer: ReturnType<typeof setInterval> | null = null;

Page({
  data: {
    jobs: [] as JobViewItem[],
    loading: false,
    errorMessage: '',
  },

  onShow() {
    void this.loadJobs();
  },

  onHide() {
    this.stopPolling();
  },

  onUnload() {
    this.stopPolling();
  },

  onPullDownRefresh() {
    void this.loadJobs().finally(() => {
      wx.stopPullDownRefresh();
    });
  },

  stopPolling() {
    if (pollTimer !== null) {
      clearInterval(pollTimer);
      pollTimer = null;
    }
  },

  schedulePolling(hasActive: boolean) {
    this.stopPolling();
    if (hasActive) {
      pollTimer = setInterval(() => {
        void this.loadJobs(true);
      }, 5000);
    }
  },

  async loadJobs(silent = false) {
    const adapter = getDefaultAdapter();
    if (!silent) {
      this.setData({ loading: true, errorMessage: '' });
    }
    try {
      const list = await listJobs(30, adapter);
      const mapped: JobViewItem[] = (Array.isArray(list) ? list : []).map((j) => ({
        ...j,
        heroLabel: heroDisplay(j.highlights) || `对局 #${j.match_id}`,
        kdaText: formatKDA(j.highlights),
        statusLabel: statusText(j.status),
        statusTone: statusToTone(j.status),
        stageLabel: stageText(j.stage || j.status),
        billingLabel: billingStateText(j.billing_state),
        createdLabel: fmtISOTime(j.created_at),
        isActive: ACTIVE_JOB_STATUSES.has(j.status),
        posterFullUrl: j.poster_url
          ? resolveMediaURL(j.poster_url, j.share_token, undefined, adapter)
          : '',
      }));

      this.setData({ jobs: mapped });
      this.schedulePolling(mapped.some((j) => j.isActive));
    } catch (err) {
      if (!silent) {
        this.setData({
          errorMessage: err instanceof Error ? err.message : '加载成片库失败',
        });
      }
    } finally {
      if (!silent) {
        this.setData({ loading: false });
      }
    }
  },

  openSharePage(e: WechatMiniprogram.CustomEvent<unknown, { jobId: string; token?: string }>) {
    const { jobId, token } = e.currentTarget.dataset;
    const app = getApp<DotaMomentGlobalData>();
    const refCode = app.globalData.me?.user?.referral_code;
    wx.navigateTo({
      url: buildSharePagePath(jobId, token, refCode),
    });
  },

  async handleSaveAlbum(e: WechatMiniprogram.CustomEvent<unknown, { jobId: string }>) {
    const adapter = getDefaultAdapter();
    const job = this.data.jobs.find((j) => j.job_id === e.currentTarget.dataset.jobId);
    if (!job || !job.video_url) return;

    await adapter.showLoading('正在下载视频...');
    try {
      const res = await saveVideoToAlbum(
        {
          videoUrl: job.video_url,
          shareToken: job.share_token,
        },
        adapter,
      );
      adapter.hideLoading();
      if (res.saved) {
        void trackEvent(
          {
            event_name: 'save_album',
            source: 'miniprogram',
            job_id: job.job_id,
            template_id: job.template_id,
          },
          adapter,
        );
        await adapter.showToast({ title: '已保存到手机相册', icon: 'success' });
      } else if (res.permissionDenied && !res.cancelled) {
        await adapter.showToast({ title: '未开启相册权限，保存失败', icon: 'none' });
      }
    } catch (err) {
      adapter.hideLoading();
      await adapter.showToast({
        title: err instanceof Error ? err.message : '保存失败',
        icon: 'none',
      });
    }
  },

  async handleSubscribeJob(e: WechatMiniprogram.CustomEvent<unknown, { jobId: string }>) {
    const adapter = getDefaultAdapter();
    const job = this.data.jobs.find((j) => j.job_id === e.currentTarget.dataset.jobId);
    if (!job) return;

    const app = getApp<DotaMomentGlobalData>();
    const tplId = getSubscribeTemplateId(
      app.globalData.me?.features?.subscribe_template_id,
      adapter,
    );

    void trackEvent(
      {
        event_name: 'subscribe_prompt',
        source: 'miniprogram',
        job_id: job.job_id,
        template_id: job.template_id,
      },
      adapter,
    );

    try {
      const res = await adapter.requestSubscribeMessage([tplId]);
      if (res[tplId] === 'accept') {
        void trackEvent(
          {
            event_name: 'subscribe_accept',
            source: 'miniprogram',
            job_id: job.job_id,
            template_id: job.template_id,
          },
          adapter,
        );
        await subscribeJob(
          job.job_id,
          {
            template_id: tplId,
            page_path: buildSubscribePagePath(job.job_id, job.share_token),
          },
          adapter,
        );
        await adapter.showToast({ title: '已订阅成片完成通知', icon: 'success' });
      } else {
        await adapter.showToast({ title: '未开启订阅通知', icon: 'none' });
      }
    } catch (err) {
      await adapter.showToast({
        title: err instanceof Error ? err.message : '订阅失败',
        icon: 'none',
      });
    }
  },

  async handleDeleteJob(e: WechatMiniprogram.CustomEvent<unknown, { jobId: string }>) {
    const adapter = getDefaultAdapter();
    const jobId = e.currentTarget.dataset.jobId;
    const modal = await adapter.showModal({
      title: '删除成片记录',
      content: '确认删除这条高光记录？删除后将无法通过分享链接访问。',
      confirmText: '确认删除',
      cancelText: '取消',
    });
    if (!modal.confirm) return;

    try {
      await deleteJob(jobId, adapter);
      await adapter.showToast({ title: '已删除', icon: 'success' });
      await this.loadJobs();
    } catch (err) {
      await adapter.showToast({
        title: err instanceof Error ? err.message : '删除失败',
        icon: 'none',
      });
    }
  },

  goToStudio() {
    wx.switchTab({ url: '/pages/studio/index' });
  },
});

import type { DotaMomentGlobalData } from '../../app';
import type { Job, PublishKitResponse, PublishPlatformKey } from '../../types/api';
import { trackEvent } from '../../services/analytics';
import { deleteJob, getPublishKit, listJobs, subscribeJob } from '../../services/api';
import { getSubscribeTemplateId } from '../../services/config';
import {
  ACTIVE_JOB_STATUSES,
  billingStateText,
  buildSharePagePath,
  buildSubscribePagePath,
  fmtISOTime,
  formatKDA,
  formatPublishKitCopy,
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
  batchLabel: string;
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

    // Phase 4: 发布套件抽屉（封面预览 + 三端文案一键复制）
    kitVisible: false,
    kitLoading: false,
    kitError: '',
    kitData: null as PublishKitResponse | null,
    kitCoverFullUrl: '',
    kitActivePlatform: 'douyin' as PublishPlatformKey,
    kitActiveTitle: '',
    kitActiveDesc: '',
    kitActiveHashtags: [] as string[],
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
      const mapped: JobViewItem[] = (Array.isArray(list) ? list : []).map((j) => {
        const thumbUrl = j.cover_url || j.poster_url || '';
        return {
          ...j,
          heroLabel: heroDisplay(j.highlights) || `对局 #${j.match_id}`,
          kdaText: formatKDA(j.highlights),
          statusLabel: statusText(j.status),
          statusTone: statusToTone(j.status),
          stageLabel: stageText(j.stage || j.status),
          billingLabel: billingStateText(j.billing_state),
          batchLabel: j.batch_id ? `批次 #${j.batch_id.replace(/^b_/, '').slice(0, 6)}` : '',
          createdLabel: fmtISOTime(j.created_at),
          isActive: ACTIVE_JOB_STATUSES.has(j.status),
          posterFullUrl: thumbUrl
            ? resolveMediaURL(thumbUrl, j.share_token, undefined, adapter)
            : '',
        };
      });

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

  // Phase 4: 打开三端发布文案与封面抽屉
  async handleOpenPublishKit(e: WechatMiniprogram.CustomEvent<unknown, { jobId: string }>) {
    const adapter = getDefaultAdapter();
    const job = this.data.jobs.find((j) => j.job_id === e.currentTarget.dataset.jobId);
    if (!job) return;

    this.setData({
      kitVisible: true,
      kitLoading: true,
      kitError: '',
      kitData: null,
      kitCoverFullUrl: '',
      kitActivePlatform: 'douyin',
      kitActiveTitle: '',
      kitActiveDesc: '',
      kitActiveHashtags: [],
    });

    try {
      const kit = await getPublishKit(job.job_id, job.share_token, adapter);
      const rawCover = kit.cover_url || kit.poster_url || job.cover_url || job.poster_url || '';
      const coverFull = rawCover
        ? resolveMediaURL(rawCover, job.share_token, undefined, adapter)
        : '';
      const activeCopy = kit.platforms.douyin;
      this.setData({
        kitData: kit,
        kitCoverFullUrl: coverFull,
        kitActivePlatform: 'douyin',
        kitActiveTitle: activeCopy?.title || '',
        kitActiveDesc: activeCopy?.description || '',
        kitActiveHashtags: activeCopy?.hashtags || [],
      });
    } catch (err) {
      this.setData({
        kitError: err instanceof Error ? err.message : '加载发布套件失败',
      });
    } finally {
      this.setData({ kitLoading: false });
    }
  },

  onSwitchKitPlatform(e: WechatMiniprogram.CustomEvent<unknown, { platform: PublishPlatformKey }>) {
    const platform = e.currentTarget.dataset.platform;
    const kit = this.data.kitData;
    if (!kit || !kit.platforms || !kit.platforms[platform]) return;
    const copy = kit.platforms[platform];
    this.setData({
      kitActivePlatform: platform,
      kitActiveTitle: copy.title || '',
      kitActiveDesc: copy.description || '',
      kitActiveHashtags: copy.hashtags || [],
    });
  },

  async handleCopyPublishKit() {
    const adapter = getDefaultAdapter();
    const text = formatPublishKitCopy(this.data.kitData, this.data.kitActivePlatform);
    if (!text) return;
    try {
      await adapter.setClipboardData(text);
      await adapter.showToast({ title: '已复制整套发布文案', icon: 'success' });
    } catch (err) {
      await adapter.showToast({
        title: err instanceof Error ? err.message : '复制失败',
        icon: 'none',
      });
    }
  },

  closePublishKit() {
    this.setData({ kitVisible: false });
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

  noop() {
    // prevent drawer tap bubbling to backdrop
  },
});

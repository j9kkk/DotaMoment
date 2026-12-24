import type { DotaMomentGlobalData } from '../../app';
import type {
  CreatorRecapResponse,
  Job,
  PublishKitResponse,
  PublishPlatformKey,
} from '../../types/api';
import { trackEvent } from '../../services/analytics';
import {
  cancelJob,
  deleteJob,
  getCreatorRecap,
  getPublishKit,
  listJobs,
  publishJobToShowcase,
  subscribeJob,
} from '../../services/api';
import { ensureLogin } from '../../services/auth';
import { getSubscribeTemplateId, isValidSubscribeTemplateId } from '../../services/config';
import {
  ACTIVE_JOB_STATUSES,
  TERMINAL_JOB_STATUSES,
  activePipelineStep,
  billingStateText,
  buildSharePagePath,
  buildSubscribePagePath,
  fmtISOTime,
  formatEta,
  formatKDA,
  formatPublishKitCopy,
  heroDisplay,
  stageHelperHint,
  stageText,
  statusText,
  templateNameText,
} from '../../services/format';
import { resolveMediaURL, saveImageToAlbum, saveVideoToAlbum } from '../../services/media';
import { getDefaultAdapter } from '../../services/wx_adapter';

interface JobViewItem extends Job {
  heroLabel: string;
  kdaText: string;
  templateName: string;
  statusLabel: string;
  statusTone: 'ok' | 'bad' | 'accent' | 'warn' | 'muted';
  stageLabel: string;
  progressLabel: string;
  progressBarPct: number;
  pipelineStep: number;
  etaText: string;
  stageHintText: string;
  workerOffline: boolean;
  billingLabel: string;
  batchLabel: string;
  createdLabel: string;
  isActive: boolean;
  isTerminal: boolean;
  isMediaExpired: boolean;
  mediaExpiredLabel: string;
  posterFullUrl: string;
  isPublic: boolean;
  isFeatured: boolean;
  viewCount: number;
  likeCount: number;
}

function statusToTone(status: string): 'ok' | 'bad' | 'accent' | 'warn' | 'muted' {
  if (status === 'done') return 'ok';
  if (status === 'failed') return 'bad';
  if (status === 'cancelled') return 'muted';
  if (status === 'rendering') return 'accent';
  return 'warn';
}

let pollTimer: ReturnType<typeof setInterval> | null = null;
let isPageVisible = false;

Page({
  data: {
    jobs: [] as JobViewItem[],
    loading: false,
    savingJobId: '',
    publishingJobId: '',
    errorMessage: '',

    // Stage A (v0.7-growth): 我的高光生涯（30天摘要横幅）
    recap: null as CreatorRecapResponse | null,
    recapLoading: false,
    recapTopHeroText: '',
    recapFavoriteTemplateName: '',

    // Phase 4: 发布套件抽屉（封面预览 + 保存封面 + 三端文案一键复制）
    kitVisible: false,
    kitLoading: false,
    kitError: '',
    kitJobId: '',
    kitJobShareToken: '',
    kitData: null as PublishKitResponse | null,
    kitCoverRawUrl: '',
    kitCoverFullUrl: '',
    savingKitCover: false,
    kitActivePlatform: 'douyin' as PublishPlatformKey,
    kitActiveTitle: '',
    kitActiveDesc: '',
    kitActiveHashtags: [] as string[],
  },

  onShow() {
    isPageVisible = true;
    void this.loadJobs();
    void this.loadRecap();
  },

  onHide() {
    isPageVisible = false;
    this.stopPolling();
  },

  onUnload() {
    isPageVisible = false;
    this.stopPolling();
  },

  onPullDownRefresh() {
    void Promise.all([this.loadJobs(), this.loadRecap()]).finally(() => {
      wx.stopPullDownRefresh();
    });
  },

  onShareAppMessage(): WechatMiniprogram.CustomShareContent {
    const app = getApp<DotaMomentGlobalData>();
    const refCode = app?.globalData?.me?.user?.referral_code || '';
    const path = refCode
      ? `/pages/studio/index?ref=${encodeURIComponent(refCode)}`
      : '/pages/studio/index';
    return {
      title: 'DotaMoment · 我的 Dota 2 高光成片库，来一起做集锦！',
      path,
    };
  },

  stopPolling() {
    if (pollTimer !== null) {
      clearInterval(pollTimer);
      pollTimer = null;
    }
  },

  schedulePolling(hasActive: boolean) {
    this.stopPolling();
    if (hasActive && isPageVisible) {
      pollTimer = setInterval(() => {
        if (!isPageVisible) {
          this.stopPolling();
          return;
        }
        void this.loadJobs(true);
      }, 5000);
    }
  },

  handleManualRefresh() {
    void this.loadJobs(false);
    void this.loadRecap();
  },

  async loadRecap(): Promise<void> {
    const adapter = getDefaultAdapter();
    const app = getApp<DotaMomentGlobalData>();
    if (!app?.globalData?.me?.authenticated) {
      this.setData({
        recap: null,
        recapLoading: false,
        recapTopHeroText: '',
        recapFavoriteTemplateName: '',
      });
      return;
    }

    this.setData({ recapLoading: true });
    try {
      const recap = await getCreatorRecap(30, adapter);
      const topHero = Array.isArray(recap.top_heroes) && recap.top_heroes.length > 0 ? recap.top_heroes[0] : null;
      const topHeroText = topHero
        ? `${topHero.hero_cn || topHero.hero_name} · ${topHero.count} 场（均 ${Number(topHero.avg_kills || 0).toFixed(1)} 杀）`
        : '';
      const favTpl = recap.favorite_template?.template_id
        ? templateNameText(recap.favorite_template.template_id) || recap.favorite_template.template_id
        : '';
      this.setData({
        recap,
        recapTopHeroText: topHeroText,
        recapFavoriteTemplateName: favTpl,
      });
    } catch {
      // Best-effort recap summary; never block Jobs page if unavailable
    } finally {
      this.setData({ recapLoading: false });
    }
  },

  async loadJobs(silent = false) {
    const adapter = getDefaultAdapter();
    const isSilent = silent === true;
    if (!isSilent) {
      this.setData({ loading: true, errorMessage: '' });
    }
    try {
      const list = await listJobs(30, adapter);
      const mapped: JobViewItem[] = (Array.isArray(list) ? list : []).map((j) => {
        const thumbUrl = j.cover_url || j.poster_url || '';
        const isMediaExpired = Boolean(j.media_expired);
        const qi = j.queue_info;
        const isWaitingQueue = j.status === 'ready_to_render';
        const aheadTotal = qi ? qi.ahead_total : Number(j.queue_position) || 0;
        const workerOffline = Boolean(qi && !qi.worker_online);
        const etaStart = qi && qi.worker_online ? formatEta(qi.eta_start_sec) : '';
        const etaDone = qi && qi.worker_online ? formatEta(qi.eta_done_sec) : '';

        let stageLabel = stageText(j.stage || j.status);
        if (workerOffline && isWaitingQueue) {
          stageLabel = '渲染节点暂离线 · 已安全排队';
        } else if (isWaitingQueue) {
          stageLabel =
            aheadTotal > 0
              ? qi && qi.ahead_rendering > 0 && qi.ahead_queued === 0
                ? `前方 ${qi.ahead_rendering} 个渲染中 · 即将轮到您`
                : `排队中 · 前方 ${aheadTotal} 个任务`
              : '即将开始渲染';
        }

        let progressLabel = '';
        if (workerOffline) {
          progressLabel = '节点暂离线';
        } else if (isWaitingQueue) {
          progressLabel = aheadTotal > 0 ? `第 ${aheadTotal + 1} 位` : '即将接单';
        } else if (j.status === 'analyzing' && (qi?.analyze_queue_position || 0) > 0) {
          progressLabel = `解析排队 #${(qi?.analyze_queue_position || 0) + 1}`;
        } else {
          const pct = Math.max(0, Math.min(100, Number(j.progress) || 0));
          progressLabel = pct > 0 ? `${pct}%` : '准备中';
        }

        let etaText = '';
        if (!workerOffline && (etaStart || etaDone)) {
          if (j.status === 'rendering') {
            etaText = `预计剩余 ${etaDone}`;
          } else if (isWaitingQueue && aheadTotal > 0 && etaStart) {
            etaText = `预计 ${etaStart} 开始 · ${etaDone} 出片`;
          } else if (etaDone) {
            etaText = `预计 ${etaDone} 出片`;
          }
        }

        const stageHintText = workerOffline
          ? '渲染节点暂时离线，任务已安全排队，恢复后自动处理'
          : stageHelperHint(j.stage, j.status, j.stage_detail);

        const rawPct = Math.max(0, Math.min(100, Number(j.progress) || 0));
        // 修复 ready_to_render 因 SetReadyToRender 写 progress=100 导致进度条满格的显示问题
        const progressBarPct = isWaitingQueue ? 30 : rawPct > 0 ? rawPct : 12;

        return {
          ...j,
          heroLabel: heroDisplay(j.highlights) || `对局 #${j.match_id}`,
          kdaText: formatKDA(j.highlights),
          templateName: templateNameText(j.template_id) || j.template_id,
          statusLabel: statusText(j.status),
          statusTone: statusToTone(j.status),
          stageLabel,
          progressLabel,
          progressBarPct,
          pipelineStep: activePipelineStep(j.status, j.stage),
          etaText,
          stageHintText,
          workerOffline,
          billingLabel: billingStateText(j.billing_state),
          batchLabel: j.batch_id ? `批次 #${j.batch_id.replace(/^b_/, '').slice(0, 6)}` : '',
          createdLabel: fmtISOTime(j.created_at),
          isActive: ACTIVE_JOB_STATUSES.has(j.status),
          isTerminal: TERMINAL_JOB_STATUSES.has(j.status),
          isMediaExpired,
          mediaExpiredLabel: j.media_expired_at ? fmtISOTime(j.media_expired_at) : '',
          posterFullUrl:
            thumbUrl && !isMediaExpired
              ? resolveMediaURL(thumbUrl, j.share_token, undefined, adapter)
              : '',
          isPublic: Boolean(j.is_public),
          isFeatured: Boolean(j.is_featured),
          viewCount: Number(j.view_count || 0),
          likeCount: Number(j.like_count || 0),
        };
      });

      this.setData({ jobs: mapped });
      if (isPageVisible) {
        this.schedulePolling(mapped.some((j) => j.isActive));
      } else {
        this.stopPolling();
      }
    } catch (err) {
      if (!isSilent) {
        this.setData({
          errorMessage: err instanceof Error ? err.message : '加载成片库失败',
        });
      }
    } finally {
      if (!isSilent) {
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

  async handleTogglePublish(e: WechatMiniprogram.CustomEvent<unknown, { jobId: string }>) {
    const adapter = getDefaultAdapter();
    if (this.data.publishingJobId) return;
    const jobId = (e.currentTarget.dataset.jobId || '').trim();
    const job = this.data.jobs.find((j) => j.job_id === jobId);
    if (!job || job.status !== 'done') return;
    if (job.isMediaExpired) {
      await adapter.showToast({ title: '已过期成片无法投稿广场', icon: 'none' });
      return;
    }

    const nextPublic = !job.isPublic;
    this.setData({ publishingJobId: jobId });
    try {
      const res = await publishJobToShowcase(jobId, nextPublic, adapter);
      this.setData({
        jobs: this.data.jobs.map((item) =>
          item.job_id === jobId
            ? {
                ...item,
                is_public: Boolean(res.is_public),
                isPublic: Boolean(res.is_public),
                is_featured: Boolean(res.is_featured),
                isFeatured: Boolean(res.is_featured),
              }
            : item,
        ),
      });
      const toastTitle = res.is_public
        ? res.pending_review
          ? '已投稿，审核通过后将展示在广场'
          : '已投稿至公开广场'
        : '已撤回公开投稿';
      await adapter.showToast({ title: toastTitle, icon: 'success' });
    } catch (err) {
      await adapter.showToast({
        title: err instanceof Error ? err.message : '操作失败，请稍后重试',
        icon: 'none',
      });
    } finally {
      this.setData({ publishingJobId: '' });
    }
  },

  // Phase 4: 打开三端发布文案与封面抽屉
  async handleOpenPublishKit(e: WechatMiniprogram.CustomEvent<unknown, { jobId: string }>) {
    const job = this.data.jobs.find((j) => j.job_id === e.currentTarget.dataset.jobId);
    if (!job) return;
    await this.loadPublishKitForJob(job);
  },

  async handleRetryPublishKit() {
    const job = this.data.jobs.find((j) => j.job_id === this.data.kitJobId);
    if (!job) return;
    await this.loadPublishKitForJob(job);
  },

  async loadPublishKitForJob(job: JobViewItem) {
    const adapter = getDefaultAdapter();

    this.setData({
      kitVisible: true,
      kitLoading: true,
      kitError: '',
      kitJobId: job.job_id,
      kitJobShareToken: job.share_token || '',
      kitData: null,
      kitCoverRawUrl: '',
      kitCoverFullUrl: '',
      savingKitCover: false,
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
        kitCoverRawUrl: rawCover,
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

  async handleSaveKitCover() {
    const adapter = getDefaultAdapter();
    if (this.data.savingKitCover) return;
    const rawUrl = (this.data.kitCoverRawUrl || this.data.kitCoverFullUrl || '').trim();
    if (!rawUrl) {
      await adapter.showToast({ title: '暂无可保存的封面图', icon: 'none' });
      return;
    }

    this.setData({ savingKitCover: true });
    await adapter.showLoading('正在保存封面...');
    try {
      const res = await saveImageToAlbum(
        {
          imageUrl: rawUrl,
          shareToken: this.data.kitJobShareToken || undefined,
        },
        adapter,
      );
      adapter.hideLoading();
      if (res.saved) {
        await adapter.showToast({ title: '封面已保存到手机相册', icon: 'success' });
      } else if (res.permissionDenied && !res.cancelled) {
        await adapter.showToast({ title: '未开启相册权限，保存失败', icon: 'none' });
      }
    } catch (err) {
      adapter.hideLoading();
      await adapter.showToast({
        title: err instanceof Error ? err.message : '保存封面失败',
        icon: 'none',
      });
    } finally {
      this.setData({ savingKitCover: false });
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
    if (this.data.savingJobId) return;
    const job = this.data.jobs.find((j) => j.job_id === e.currentTarget.dataset.jobId);
    if (!job || !job.video_url) return;
    if (job.media_expired) {
      await adapter.showToast({ title: '该成片已过期，无法保存', icon: 'none' });
      return;
    }

    this.setData({ savingJobId: job.job_id });
    let lastPct = -1;
    await adapter.showLoading('正在准备下载...');
    try {
      const res = await saveVideoToAlbum(
        {
          videoUrl: job.video_url,
          shareToken: job.share_token,
          onProgress: (progress) => {
            const pct = Math.max(0, Math.min(100, Math.round(progress)));
            if (pct !== lastPct && (pct === 100 || pct - lastPct >= 10 || lastPct < 0)) {
              lastPct = pct;
              void adapter.showLoading(`下载中 ${pct}%`);
            }
          },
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
    } finally {
      this.setData({ savingJobId: '' });
    }
  },

  async handleSubscribeJob(e: WechatMiniprogram.CustomEvent<unknown, { jobId: string }>) {
    const adapter = getDefaultAdapter();
    const job = this.data.jobs.find((j) => j.job_id === e.currentTarget.dataset.jobId);
    if (!job) return;

    const app = getApp<DotaMomentGlobalData>();
    if (!app?.globalData?.me?.authenticated) {
      const modal = await adapter.showModal({
        title: '请先登录',
        content: '微信服务通知需要绑定账号后才可推送，请先前往「会员积分」页登录。',
        confirmText: '去登录',
        cancelText: '稍后再说',
      });
      if (modal.confirm) {
        wx.switchTab({ url: '/pages/billing/index' });
      }
      return;
    }

    const tplId = getSubscribeTemplateId(
      app?.globalData?.me?.features?.subscribe_template_id,
      adapter,
    );

    if (!isValidSubscribeTemplateId(tplId)) {
      await adapter.showToast({ title: '当前环境暂未配置微信订阅消息模板', icon: 'none' });
      return;
    }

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

  async handleCancelJob(e: WechatMiniprogram.CustomEvent<unknown, { jobId: string }>) {
    const adapter = getDefaultAdapter();
    const jobId = e.currentTarget.dataset.jobId;
    if (!jobId) return;

    const modal = await adapter.showModal({
      title: '终止渲染并退还',
      content: '确认终止该任务？已冻结的积分或会员配额将自动退还。',
      confirmText: '确认终止',
      cancelText: '再等等',
    });
    if (!modal.confirm) return;

    try {
      const res = await cancelJob(jobId, adapter);
      const toastTitle = res.refunded ? '已终止任务并退还权益' : '任务已终止';
      await adapter.showToast({ title: toastTitle, icon: 'success' });
      await ensureLogin({ adapter, force: true }).catch(() => null);
      await this.loadJobs(false);
    } catch (err) {
      await adapter.showToast({
        title: err instanceof Error ? err.message : '终止任务失败',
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

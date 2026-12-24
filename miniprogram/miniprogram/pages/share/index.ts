import type { DotaMomentGlobalData } from '../../app';
import type { Job } from '../../types/api';
import { trackEvent } from '../../services/analytics';
import { getJob, recordShowcaseView, toggleShowcaseLike } from '../../services/api';
import { savePendingRefCode } from '../../services/auth';
import { STORAGE_KEYS } from '../../services/config';
import {
  ACTIVE_JOB_STATUSES,
  buildShareCardTitle,
  buildSharePagePath,
  buildShareTimelineQuery,
  clipLabelCN,
  fmtISOTime,
  fmtSec,
  formatKDA,
  heroDisplay,
  parseSceneParams,
  statusText,
  templateNameText,
} from '../../services/format';
import { resolveMediaURL, saveVideoToAlbum } from '../../services/media';
import { getDefaultAdapter } from '../../services/wx_adapter';

interface ClipViewItem {
  id: string;
  label: string;
  timeRange: string;
}

let sharePollTimer: ReturnType<typeof setInterval> | null = null;
let isSharePageVisible = false;

Page({
  data: {
    jobId: '',
    shareToken: '',
    refCode: '',
    loading: true,
    saving: false,
    errorMessage: '',

    job: null as Job | null,
    isVertical: false,
    templateName: '',
    videoFullUrl: '',
    posterFullUrl: '',
    heroLabel: '',
    kdaText: '',
    winBadgeText: '',
    winBadgeTone: 'ok' as 'ok' | 'bad',
    statusLabel: '',
    isFailed: false,
    isCancelled: false,
    isMediaExpired: false,
    mediaExpiredLabel: '',
    failReason: '',
    clipCount: 0,
    clips: [] as ClipViewItem[],
    viewCount: 0,
    likeCount: 0,
    likedByMe: false,
    liking: false,
    showcaseViewTracked: false,
    shareOpenTracked: false,
  },

  onLoad(query) {
    isSharePageVisible = true;
    const adapter = getDefaultAdapter();
    const sceneParams = parseSceneParams(query?.scene);
    const jobId = (query?.id || sceneParams.id || '').trim();
    const shareToken = (query?.t || query?.share_token || sceneParams.t || '').trim();
    const refCode = (query?.ref || sceneParams.ref || '').trim().toUpperCase();

    if (refCode) {
      const app = getApp<DotaMomentGlobalData>();
      const alreadyReferred = Boolean(app?.globalData?.me?.user?.referred_by);
      const isSelfRef = app?.globalData?.me?.user?.referral_code === refCode;
      if (!alreadyReferred && !isSelfRef) {
        savePendingRefCode(refCode, adapter);
        if (app && app.globalData) {
          app.globalData.pendingRefCode = refCode;
        }
      }
    }

    this.setData({ jobId, shareToken, refCode });

    if (!jobId) {
      this.setData({ loading: false, errorMessage: '缺少有效的高光视频 ID' });
      return;
    }

    void this.loadSharedJob(jobId, shareToken, refCode, false);
  },

  onShow() {
    isSharePageVisible = true;
    if (this.data.job && ACTIVE_JOB_STATUSES.has(this.data.job.status)) {
      this.schedulePolling(true);
    }
  },

  onHide() {
    isSharePageVisible = false;
    this.stopPolling();
  },

  onUnload() {
    isSharePageVisible = false;
    this.stopPolling();
  },

  onPullDownRefresh() {
    if (!this.data.jobId) {
      wx.stopPullDownRefresh();
      return;
    }
    void this.loadSharedJob(this.data.jobId, this.data.shareToken, this.data.refCode, true).finally(
      () => {
        wx.stopPullDownRefresh();
      },
    );
  },

  stopPolling() {
    if (sharePollTimer !== null) {
      clearInterval(sharePollTimer);
      sharePollTimer = null;
    }
  },

  schedulePolling(isActive: boolean) {
    this.stopPolling();
    if (isActive && isSharePageVisible && this.data.jobId) {
      sharePollTimer = setInterval(() => {
        if (!isSharePageVisible) {
          this.stopPolling();
          return;
        }
        void this.loadSharedJob(this.data.jobId, this.data.shareToken, this.data.refCode, true);
      }, 5000);
    }
  },

  async loadSharedJob(
    jobId: string,
    shareToken: string,
    refCode: string,
    silent = false,
  ): Promise<void> {
    const adapter = getDefaultAdapter();
    const isSilent = silent === true;
    if (!isSilent) {
      this.setData({ loading: true, errorMessage: '' });
    }
    try {
      const job = await getJob(jobId, shareToken || undefined, adapter);
      const effectiveToken = shareToken || job.share_token || '';
      const isMediaExpired = Boolean(job.media_expired);
      const videoFullUrl =
        job.video_url && !isMediaExpired
          ? resolveMediaURL(job.video_url, effectiveToken || undefined, undefined, adapter)
          : '';
      const posterFullUrl =
        job.poster_url && !isMediaExpired
          ? resolveMediaURL(job.poster_url, effectiveToken || undefined, undefined, adapter)
          : '';

      const rawClips = job.highlights?.clips || [];
      const clips: ClipViewItem[] = rawClips.map((c) => ({
        id: c.id,
        label: clipLabelCN(c.type, c.label, c.label_cn),
        timeRange: `${fmtSec(c.start_sec)} - ${fmtSec(c.end_sec)}`,
      }));

      const hasWin = typeof job.highlights?.win === 'boolean';
      const isActive = ACTIVE_JOB_STATUSES.has(job.status);

      this.setData({
        job,
        jobId,
        shareToken: effectiveToken,
        isVertical: String(job.template_id || '').includes('9x16'),
        templateName: templateNameText(job.template_id) || job.template_id,
        videoFullUrl,
        posterFullUrl,
        heroLabel: heroDisplay(job.highlights) || `对局 #${job.match_id}`,
        kdaText: formatKDA(job.highlights),
        winBadgeText: hasWin ? (job.highlights?.win ? '胜利' : '落败') : '',
        winBadgeTone: job.highlights?.win ? 'ok' : 'bad',
        statusLabel: statusText(job.status),
        isFailed: job.status === 'failed',
        isCancelled: job.status === 'cancelled',
        isMediaExpired,
        mediaExpiredLabel: job.media_expired_at ? fmtISOTime(job.media_expired_at) : '',
        failReason: (job.error || '').trim(),
        clipCount: clips.length,
        clips,
        viewCount: Number(job.view_count ?? this.data.viewCount ?? 0),
        likeCount: Number(job.like_count ?? this.data.likeCount ?? 0),
        likedByMe:
          typeof job.liked_by_me === 'boolean' ? job.liked_by_me : this.data.likedByMe,
      });

      if (isActive && isSharePageVisible) {
        this.schedulePolling(true);
      } else {
        this.stopPolling();
      }

      if (job.status === 'done' && !this.data.showcaseViewTracked) {
        this.setData({ showcaseViewTracked: true });
        void recordShowcaseView(job.job_id, effectiveToken || undefined, adapter)
          .then((res) => {
            if (res && typeof res.view_count === 'number') {
              this.setData({ viewCount: res.view_count });
            }
          })
          .catch(() => {
            // Best-effort showcase view counter
          });
      }

      if (!this.data.shareOpenTracked) {
        this.setData({ shareOpenTracked: true });
        void trackEvent(
          {
            event_name: 'share_open',
            source: 'share',
            job_id: job.job_id,
            template_id: job.template_id,
            meta: { has_ref: Boolean(refCode) },
          },
          adapter,
        );
      }
    } catch (err) {
      if (!isSilent) {
        this.setData({
          errorMessage: err instanceof Error ? err.message : '无法加载该高光视频，链接可能已失效',
        });
      }
    } finally {
      if (!isSilent) {
        this.setData({ loading: false });
      }
    }
  },

  async handleSaveAlbum() {
    const adapter = getDefaultAdapter();
    if (this.data.saving) return;
    const { job, shareToken } = this.data;
    if (!job || !job.video_url) return;
    if (job.media_expired) {
      await adapter.showToast({ title: '该成片已过期，无法保存', icon: 'none' });
      return;
    }

    this.setData({ saving: true });
    let lastPct = -1;
    await adapter.showLoading('正在准备下载...');
    try {
      const res = await saveVideoToAlbum(
        {
          videoUrl: job.video_url,
          shareToken: shareToken || job.share_token,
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
            source: 'share',
            job_id: job.job_id,
            template_id: job.template_id,
          },
          adapter,
        );
        await adapter.showToast({ title: '已保存到手机相册', icon: 'success' });
      } else if (res.permissionDenied && !res.cancelled) {
        await adapter.showToast({ title: '请在设置中开启相册权限后再试', icon: 'none' });
      }
    } catch (err) {
      adapter.hideLoading();
      await adapter.showToast({
        title: err instanceof Error ? err.message : '保存相册失败',
        icon: 'none',
      });
    } finally {
      this.setData({ saving: false });
    }
  },

  async handleToggleLike() {
    const adapter = getDefaultAdapter();
    const { job, liking, shareToken } = this.data;
    if (!job || job.status !== 'done' || liking) return;

    const nextLike = !this.data.likedByMe;
    const effectiveToken = shareToken || job.share_token || undefined;
    this.setData({ liking: true });
    try {
      const res = await toggleShowcaseLike(job.job_id, nextLike, effectiveToken, adapter);
      this.setData({
        likedByMe: Boolean(res.liked),
        likeCount: typeof res.like_count === 'number' ? res.like_count : this.data.likeCount,
      });
    } catch (err) {
      await adapter.showToast({
        title: err instanceof Error ? err.message : '点赞失败，请稍后重试',
        icon: 'none',
      });
    } finally {
      this.setData({ liking: false });
    }
  },

  handleMakeSame() {
    const adapter = getDefaultAdapter();
    const { job, jobId, refCode } = this.data;
    const app = getApp<DotaMomentGlobalData>();
    const clonePayload: { template?: string; bgm?: string; callout?: boolean } = {};
    if (job?.template_id) {
      clonePayload.template = job.template_id;
      if (app && app.globalData) {
        app.globalData.pendingTemplateId = job.template_id;
      }
    }
    if (typeof job?.render_options?.bgm === 'string') {
      clonePayload.bgm = job.render_options.bgm;
      if (app && app.globalData) {
        app.globalData.pendingBgm = job.render_options.bgm;
      }
    }
    if (typeof job?.render_options?.show_callout === 'boolean') {
      clonePayload.callout = job.render_options.show_callout;
      if (app && app.globalData) {
        app.globalData.pendingShowCallout = job.render_options.show_callout;
      }
    }
    if (Object.keys(clonePayload).length > 0) {
      try {
        adapter.setStorageSync(STORAGE_KEYS.PENDING_CLONE_OPTIONS, JSON.stringify(clonePayload));
      } catch {
        // ignore storage errors
      }
    }
    const alreadyReferred = Boolean(app?.globalData?.me?.user?.referred_by);
    const isSelfRef = Boolean(refCode && app?.globalData?.me?.user?.referral_code === refCode);
    if (refCode && !alreadyReferred && !isSelfRef) {
      savePendingRefCode(refCode, adapter);
      if (app && app.globalData) {
        app.globalData.pendingRefCode = refCode;
      }
    }
    void trackEvent(
      {
        event_name: 'share_cta_click',
        source: 'share',
        job_id: job?.job_id || jobId,
        template_id: job?.template_id,
        meta: {
          bgm: clonePayload.bgm,
          callout: clonePayload.callout,
        },
      },
      adapter,
    );
    wx.switchTab({ url: '/pages/studio/index' });
  },

  onShareAppMessage(): WechatMiniprogram.CustomShareContent {
    const app = getApp<DotaMomentGlobalData>();
    const myRefCode = app?.globalData?.me?.user?.referral_code || this.data.refCode;
    return {
      title: buildShareCardTitle(this.data.job),
      path: buildSharePagePath(this.data.jobId, this.data.shareToken, myRefCode),
      imageUrl: this.data.posterFullUrl || undefined,
    };
  },

  onShareTimeline(): { title?: string; query?: string; imageUrl?: string } {
    const app = getApp<DotaMomentGlobalData>();
    const myRefCode = app?.globalData?.me?.user?.referral_code || this.data.refCode;
    return {
      title: buildShareCardTitle(this.data.job),
      query: buildShareTimelineQuery(this.data.jobId, this.data.shareToken, myRefCode),
      imageUrl: this.data.posterFullUrl || undefined,
    };
  },
});

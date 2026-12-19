import type { DotaMomentGlobalData } from '../../app';
import type { Job } from '../../types/api';
import { trackEvent } from '../../services/analytics';
import { getJob } from '../../services/api';
import { savePendingRefCode } from '../../services/auth';
import {
  buildShareCardTitle,
  buildSharePagePath,
  fmtSec,
  formatKDA,
  heroDisplay,
  statusText,
} from '../../services/format';
import { resolveMediaURL, saveVideoToAlbum } from '../../services/media';
import { getDefaultAdapter } from '../../services/wx_adapter';

interface ClipViewItem {
  id: string;
  label: string;
  timeRange: string;
}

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
    videoFullUrl: '',
    posterFullUrl: '',
    heroLabel: '',
    kdaText: '',
    winBadgeText: '',
    winBadgeTone: 'ok' as 'ok' | 'bad',
    statusLabel: '',
    clipCount: 0,
    clips: [] as ClipViewItem[],
  },

  onLoad(query) {
    const adapter = getDefaultAdapter();
    const jobId = (query?.id || '').trim();
    const shareToken = (query?.t || query?.share_token || '').trim();
    const refCode = (query?.ref || '').trim().toUpperCase();

    if (refCode) {
      savePendingRefCode(refCode, adapter);
      const app = getApp<DotaMomentGlobalData>();
      if (app && app.globalData) {
        app.globalData.pendingRefCode = refCode;
      }
    }

    this.setData({ jobId, shareToken, refCode });

    if (!jobId) {
      this.setData({ loading: false, errorMessage: '缺少有效的高光视频 ID' });
      return;
    }

    void this.loadSharedJob(jobId, shareToken, refCode);
  },

  async loadSharedJob(jobId: string, shareToken: string, refCode: string): Promise<void> {
    const adapter = getDefaultAdapter();
    this.setData({ loading: true, errorMessage: '' });
    try {
      const job = await getJob(jobId, shareToken || undefined, adapter);
      const effectiveToken = shareToken || job.share_token || '';
      const videoFullUrl = job.video_url
        ? resolveMediaURL(job.video_url, effectiveToken || undefined, undefined, adapter)
        : '';
      const posterFullUrl = job.poster_url
        ? resolveMediaURL(job.poster_url, effectiveToken || undefined, undefined, adapter)
        : '';

      const rawClips = job.highlights?.clips || [];
      const clips: ClipViewItem[] = rawClips.map((c) => ({
        id: c.id,
        label: c.label || c.type,
        timeRange: `${fmtSec(c.start_sec)} - ${fmtSec(c.end_sec)}`,
      }));

      const hasWin = typeof job.highlights?.win === 'boolean';
      this.setData({
        job,
        shareToken: effectiveToken,
        isVertical: String(job.template_id || '').includes('9x16'),
        videoFullUrl,
        posterFullUrl,
        heroLabel: heroDisplay(job.highlights) || `对局 #${job.match_id}`,
        kdaText: formatKDA(job.highlights),
        winBadgeText: hasWin ? (job.highlights?.win ? '胜利' : '落败') : '',
        winBadgeTone: job.highlights?.win ? 'ok' : 'bad',
        statusLabel: statusText(job.status),
        clipCount: clips.length,
        clips,
      });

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
    } catch (err) {
      this.setData({
        errorMessage: err instanceof Error ? err.message : '无法加载该高光视频，链接可能已失效',
      });
    } finally {
      this.setData({ loading: false });
    }
  },

  async handleSaveAlbum() {
    const adapter = getDefaultAdapter();
    const { job, shareToken } = this.data;
    if (!job || !job.video_url) return;

    this.setData({ saving: true });
    await adapter.showLoading('正在下载视频...');
    try {
      const res = await saveVideoToAlbum(
        {
          videoUrl: job.video_url,
          shareToken: shareToken || job.share_token,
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

  handleMakeSame() {
    const adapter = getDefaultAdapter();
    const { job, jobId, refCode } = this.data;
    if (refCode) {
      savePendingRefCode(refCode, adapter);
    }
    void trackEvent(
      {
        event_name: 'share_cta_click',
        source: 'share',
        job_id: job?.job_id || jobId,
        template_id: job?.template_id,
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
});

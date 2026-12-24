import type { DotaMomentGlobalData } from '../../app';
import type {
  AuthMeResponse,
  BatchEstimateResponse,
  CameraPlan,
  CustomClipReq,
  PolicyDecision,
  PreviewResponse,
  RecentMatch,
  Template,
  WatchAlert,
} from '../../types/api';
import { trackEvent } from '../../services/analytics';
import {
  createBatchJobs,
  createJob,
  dismissWatchAlert,
  estimateBatchJobs,
  estimateJobCost,
  getRecentMatches,
  listTemplates,
  listWatchAlerts,
  previewMatch,
  refreshPlayer,
  subscribeJob,
} from '../../services/api';
import {
  devLogin,
  ensureLogin,
  getPendingRefCode,
  getStoredSteam32,
  savePendingRefCode,
  saveStoredSteam32,
  updateSteam32,
} from '../../services/auth';
import { getSubscribeTemplateId } from '../../services/config';
import {
  BGM_TEXT,
  FALLBACK_TEMPLATE,
  buildSharePagePath,
  buildSubscribePagePath,
  clipLabelCN,
  fmtRelativeTime,
  fmtSec,
  formatMatchKDA,
  gameModeText,
  getMatchHighlightBadges,
  parseSteam32,
  type MatchBadge,
} from '../../services/format';
import { ApiError } from '../../services/request';
import { getDefaultAdapter } from '../../services/wx_adapter';

interface MatchViewItem extends RecentMatch {
  kdaText: string;
  durationText: string;
  relativeTime: string;
  modeText: string;
  badges: MatchBadge[];
}

interface PreviewClipView {
  id: string;
  type: string;
  label: string;
  labelCn: string;
  summary: string;
  startSec: number;
  endSec: number;
  rangeText: string;
  score: number;
  tags?: string[];
  camera?: CameraPlan;
  selected: boolean;
}

interface BgmOption {
  value: string;
  label: string;
}

const BGM_OPTIONS: BgmOption[] = Object.keys(BGM_TEXT).map((key) => ({
  value: key,
  label: BGM_TEXT[key],
}));

function pickDualTemplates(primaryId: string, templates: Template[]): string[] {
  const primary = templates.find((t) => t.id === primaryId) || templates[0];
  if (!primary) return [];
  const diffAspect = templates.find((t) => t.id !== primary.id && t.aspect !== primary.aspect);
  const secondary = diffAspect || templates.find((t) => t.id !== primary.id);
  return secondary ? [primary.id, secondary.id] : [primary.id];
}

Page({
  data: {
    me: null as AuthMeResponse | null,
    authenticated: false,
    canDevLoginFallback: false,
    balance: 0,
    subQuotaRemaining: 0,
    guestRemaining: 0,
    guestLimit: 0,
    loggingIn: false,

    steam32Input: '',
    playerName: '',
    loadingMatches: false,
    historyUnavailable: false,
    cacheStale: false,
    matches: [] as MatchViewItem[],
    selectedMatchId: 0,
    manualMatchId: '',

    templates: [FALLBACK_TEMPLATE] as Template[],
    selectedTemplateId: FALLBACK_TEMPLATE.id,
    selectedTemplateAspect: FALLBACK_TEMPLATE.aspect,
    dualExport: false,
    dualTemplateSummary: '',
    quality: 'social' as 'social' | 'high',
    bgm: '',
    bgmOptions: BGM_OPTIONS,
    removeWatermark: false,
    customTag: '',

    estimate: null as PolicyDecision | null,
    batchEstimate: null as BatchEstimateResponse | null,
    estimateLoading: false,
    estimateSummary: '选择对局与模板后自动估算费用',
    submitting: false,
    errorMessage: '',

    // Phase 4: 自动监测未读提醒
    watchAlerts: [] as WatchAlert[],

    // Phase 4: 高光预览选片抽屉
    previewVisible: false,
    previewLoading: false,
    previewError: '',
    previewData: null as PreviewResponse | null,
    previewClips: [] as PreviewClipView[],
    previewSelectedCount: 0,
  },

  onLoad(query) {
    const adapter = getDefaultAdapter();
    const ref = (query?.ref || '').trim().toUpperCase();
    if (ref) {
      savePendingRefCode(ref, adapter);
    }
    void trackEvent({ event_name: 'page_view', source: 'miniprogram' }, adapter);
    void this.bootstrap();
  },

  onShow() {
    void this.refreshAuthState().then(() => this.loadWatchAlerts());
  },

  onPullDownRefresh() {
    void this.bootstrap().finally(() => {
      wx.stopPullDownRefresh();
    });
  },

  async bootstrap() {
    await this.refreshAuthState();
    await this.loadTemplates();
    await this.loadWatchAlerts();
    const savedSteam = this.data.me?.user?.steam32_id || getStoredSteam32(getDefaultAdapter());
    if (savedSteam > 0) {
      this.setData({ steam32Input: String(savedSteam) });
      await this.fetchMatches(savedSteam);
    }
    await this.refreshEstimate();
  },

  async refreshAuthState() {
    const adapter = getDefaultAdapter();
    try {
      const app = getApp<DotaMomentGlobalData>();
      let me = app.globalData.me;
      let canDevLoginFallback = Boolean(me && !me.authenticated && me.features?.dev_login_enabled);

      if (!me) {
        const res = await ensureLogin(adapter, getPendingRefCode(adapter));
        me = res.me;
        canDevLoginFallback = res.canDevLoginFallback;
        app.globalData.me = me;
      }

      this.setData({
        me,
        authenticated: Boolean(me.authenticated),
        canDevLoginFallback,
        balance: me.balance || 0,
        subQuotaRemaining: me.subscription?.quota_remaining || 0,
        guestRemaining: me.guest_quota?.remaining || 0,
        guestLimit: me.guest_quota?.limit || 0,
      });
    } catch {
      // keep existing UI state on offline error
    }
  },

  async loadWatchAlerts() {
    const adapter = getDefaultAdapter();
    const me = this.data.me;
    if (me && me.auth_enabled && !me.authenticated) {
      this.setData({ watchAlerts: [] });
      return;
    }
    try {
      const res = await listWatchAlerts('unread', 10, adapter);
      this.setData({
        watchAlerts: Array.isArray(res.items) ? res.items : [],
      });
    } catch {
      // ignore offline or unauthenticated errors
    }
  },

  async loadTemplates() {
    const adapter = getDefaultAdapter();
    try {
      const res = await listTemplates(adapter);
      const templates =
        res.templates && res.templates.length > 0 ? res.templates : [FALLBACK_TEMPLATE];
      const defaultId = res.default_template_id || templates[0].id;
      const chosen = templates.find((t) => t.id === defaultId) || templates[0];
      const dualIds = pickDualTemplates(chosen.id, templates);
      const dualNames = dualIds
        .map((id) => templates.find((t) => t.id === id)?.aspect || id)
        .join(' + ');
      this.setData({
        templates,
        selectedTemplateId: chosen.id,
        selectedTemplateAspect: chosen.aspect || '16:9',
        dualTemplateSummary: dualIds.length >= 2 ? dualNames : '',
      });
    } catch {
      this.setData({
        templates: [FALLBACK_TEMPLATE],
        selectedTemplateId: FALLBACK_TEMPLATE.id,
        selectedTemplateAspect: FALLBACK_TEMPLATE.aspect,
        dualExport: false,
        dualTemplateSummary: '',
      });
    }
  },

  async handleDevLogin() {
    const adapter = getDefaultAdapter();
    this.setData({ loggingIn: true, errorMessage: '' });
    try {
      await devLogin(
        {
          username: 'mp_sandbox_player',
          nickname: '小程序体验玩家',
          initial_credits: 100,
        },
        adapter,
      );
      const app = getApp<DotaMomentGlobalData>();
      app.globalData.me = null;
      await this.refreshAuthState();
      await this.loadWatchAlerts();
      await this.refreshEstimate();
      await adapter.showToast({ title: '沙箱登录成功', icon: 'success' });
    } catch (err) {
      const msg = err instanceof Error ? err.message : '登录失败';
      this.setData({ errorMessage: msg });
    } finally {
      this.setData({ loggingIn: false });
    }
  },

  onSteam32Input(e: WechatMiniprogram.CustomEvent<{ value: string }>) {
    this.setData({ steam32Input: e.detail.value || '' });
  },

  onManualMatchIdInput(e: WechatMiniprogram.CustomEvent<{ value: string }>) {
    const val = (e.detail.value || '').trim();
    const numeric = Number(val);
    this.setData({
      manualMatchId: val,
      selectedMatchId:
        Number.isInteger(numeric) && numeric > 0 ? numeric : this.data.selectedMatchId,
    });
    void this.refreshEstimate();
  },

  async handleLookupMatches() {
    const adapter = getDefaultAdapter();
    const steam32 = parseSteam32(this.data.steam32Input);
    if (!steam32) {
      await adapter.showToast({ title: '请输入有效的 Steam32 ID', icon: 'none' });
      return;
    }

    saveStoredSteam32(steam32, adapter);
    this.setData({ steam32Input: String(steam32), errorMessage: '' });

    if (this.data.authenticated && this.data.me?.user?.steam32_id !== steam32) {
      updateSteam32(steam32, adapter).catch(() => {});
    }

    await this.fetchMatches(steam32);
  },

  async handleRefreshMatches() {
    const adapter = getDefaultAdapter();
    const steam32 = parseSteam32(this.data.steam32Input);
    if (!steam32) return;
    this.setData({ loadingMatches: true });
    try {
      await refreshPlayer(steam32, adapter);
      await this.fetchMatches(steam32);
      await adapter.showToast({ title: '已刷新近期战绩', icon: 'success' });
    } catch (err) {
      await adapter.showToast({
        title: err instanceof Error ? err.message : '刷新失败',
        icon: 'none',
      });
    } finally {
      this.setData({ loadingMatches: false });
    }
  },

  async fetchMatches(steam32: number) {
    const adapter = getDefaultAdapter();
    this.setData({ loadingMatches: true, errorMessage: '' });
    try {
      const res = await getRecentMatches(steam32, adapter);
      const viewMatches: MatchViewItem[] = res.matches.map((m) => ({
        ...m,
        kdaText: formatMatchKDA(m),
        durationText: fmtSec(m.duration),
        relativeTime: fmtRelativeTime(m.start_time),
        modeText: gameModeText(m.game_mode, m.lobby_type),
        badges: getMatchHighlightBadges(m),
      }));

      const firstValid = viewMatches.find((m) => !m.replay_expired);
      this.setData({
        matches: viewMatches,
        playerName: res.playerName,
        historyUnavailable: res.historyUnavailable,
        cacheStale: res.cacheStale,
        selectedMatchId: firstValid ? firstValid.match_id : this.data.selectedMatchId,
      });

      void trackEvent(
        {
          event_name: 'recent_lookup',
          source: 'miniprogram',
          meta: { match_count: viewMatches.length },
        },
        adapter,
      );

      await this.refreshEstimate();
    } catch (err) {
      const msg = err instanceof Error ? err.message : '查询战绩失败';
      this.setData({ errorMessage: msg });
    } finally {
      this.setData({ loadingMatches: false });
    }
  },

  onSelectMatch(e: WechatMiniprogram.CustomEvent<unknown, { matchId: number; expired: boolean }>) {
    const { matchId, expired } = e.currentTarget.dataset;
    if (expired) {
      wx.showToast({ title: '该对局回放已过期，请选择近 7 天对局', icon: 'none' });
      return;
    }
    this.setData({ selectedMatchId: Number(matchId), manualMatchId: '' });
    void this.refreshEstimate();
  },

  onSelectTemplate(e: WechatMiniprogram.CustomEvent<unknown, { id: string }>) {
    const id = e.currentTarget.dataset.id;
    const found = this.data.templates.find((t) => t.id === id);
    const dualIds = pickDualTemplates(id, this.data.templates);
    const dualNames = dualIds
      .map((tid) => this.data.templates.find((t) => t.id === tid)?.aspect || tid)
      .join(' + ');
    this.setData({
      selectedTemplateId: id,
      selectedTemplateAspect: found?.aspect || '16:9',
      dualTemplateSummary: dualIds.length >= 2 ? dualNames : '',
    });
    void trackEvent(
      { event_name: 'template_preview', source: 'miniprogram', template_id: id },
      getDefaultAdapter(),
    );
    void this.refreshEstimate();
  },

  onToggleDualExport(e: WechatMiniprogram.CustomEvent<{ value: boolean }>) {
    const enabled = Boolean(e.detail.value);
    const dualIds = pickDualTemplates(this.data.selectedTemplateId, this.data.templates);
    if (enabled && dualIds.length < 2) {
      wx.showToast({ title: '至少需要 2 套模板才可开启横竖屏双出', icon: 'none' });
      this.setData({ dualExport: false });
      return;
    }
    this.setData({ dualExport: enabled });
    void this.refreshEstimate();
  },

  onSelectQuality(e: WechatMiniprogram.CustomEvent<unknown, { quality: 'social' | 'high' }>) {
    this.setData({ quality: e.currentTarget.dataset.quality });
    void this.refreshEstimate();
  },

  onSelectBgm(e: WechatMiniprogram.CustomEvent<unknown, { bgm: string }>) {
    this.setData({ bgm: e.currentTarget.dataset.bgm ?? '' });
    void this.refreshEstimate();
  },

  onToggleWatermark(e: WechatMiniprogram.CustomEvent<{ value: boolean }>) {
    this.setData({ removeWatermark: Boolean(e.detail.value) });
    void this.refreshEstimate();
  },

  onCustomTagInput(e: WechatMiniprogram.CustomEvent<{ value: string }>) {
    this.setData({ customTag: e.detail.value || '' });
    void this.refreshEstimate();
  },

  async refreshEstimate() {
    const adapter = getDefaultAdapter();
    const steam32 = parseSteam32(this.data.steam32Input) || undefined;
    const matchId = this.data.selectedMatchId || undefined;
    const dualIds = this.data.dualExport
      ? pickDualTemplates(this.data.selectedTemplateId, this.data.templates)
      : [this.data.selectedTemplateId];

    this.setData({ estimateLoading: true });
    try {
      if (dualIds.length >= 2) {
        const batchRes = await estimateBatchJobs(
          {
            match_id: matchId,
            steam32_id: steam32,
            template_ids: dualIds,
            quality: this.data.quality,
            bgm: this.data.bgm || undefined,
            watermark: this.data.removeWatermark ? false : null,
            custom_tag: this.data.customTag.trim() || undefined,
          },
          adapter,
        );
        const summary =
          batchRes.items && batchRes.items.length >= 2
            ? `横竖屏双出 (${batchRes.items.map((x, idx) => `#${idx + 1} ${x.decision.cost_credits}积分`).join(' + ')})`
            : '横竖屏双出（第二套享母带复用价）';
        this.setData({
          estimate: null,
          batchEstimate: batchRes,
          estimateSummary: summary,
        });
      } else {
        const decision = await estimateJobCost(
          {
            match_id: matchId,
            steam32_id: steam32,
            template_id: this.data.selectedTemplateId,
            quality: this.data.quality,
            bgm: this.data.bgm || undefined,
            watermark: this.data.removeWatermark ? false : null,
            custom_tag: this.data.customTag.trim() || undefined,
          },
          adapter,
        );
        const breakdownText =
          decision.breakdown && decision.breakdown.length > 0
            ? decision.breakdown.map((item) => `${item.label}(${item.credits})`).join(' + ')
            : decision.billing_mode === 'sub_quota'
              ? '使用创作者会员配额'
              : '基础高光渲染';
        this.setData({
          estimate: decision,
          batchEstimate: null,
          estimateSummary: breakdownText,
        });
      }
    } catch {
      this.setData({ estimate: null, batchEstimate: null });
    } finally {
      this.setData({ estimateLoading: false });
    }
  },

  // Phase 4: 免费预览本局高光
  async handlePreviewCurrentMatch() {
    const adapter = getDefaultAdapter();
    const steam32 = parseSteam32(this.data.steam32Input);
    const matchId = this.data.selectedMatchId || Number(this.data.manualMatchId);

    if (!steam32) {
      await adapter.showToast({ title: '请先输入有效的 Steam32 ID', icon: 'none' });
      return;
    }
    if (!Number.isInteger(matchId) || matchId <= 0) {
      await adapter.showToast({ title: '请先选择一场有效对局或输入 Match ID', icon: 'none' });
      return;
    }

    this.setData({
      previewVisible: true,
      previewLoading: true,
      previewError: '',
      previewData: null,
      previewClips: [],
      previewSelectedCount: 0,
    });

    try {
      const res = await previewMatch(matchId, { steam32_id: steam32, force: false }, adapter);
      const clips: PreviewClipView[] = (res.clips || []).map((c) => ({
        id: c.id,
        type: c.type,
        label: c.label,
        labelCn: c.label_cn || clipLabelCN(c.type, c.label),
        summary: (c.summary || '').trim(),
        startSec: c.start_sec,
        endSec: c.end_sec,
        rangeText: `${fmtSec(c.start_sec)} – ${fmtSec(c.end_sec)}`,
        score: c.score,
        tags: c.tags,
        camera: c.camera,
        selected: true,
      }));
      this.setData({
        previewData: res,
        previewClips: clips,
        previewSelectedCount: clips.length,
      });
    } catch (err) {
      this.setData({
        previewError: err instanceof Error ? err.message : '高光预览解析失败',
      });
    } finally {
      this.setData({ previewLoading: false });
    }
  },

  onTogglePreviewClip(e: WechatMiniprogram.CustomEvent<unknown, { id: string }>) {
    const id = e.currentTarget.dataset.id;
    const next = this.data.previewClips.map((c) =>
      c.id === id ? { ...c, selected: !c.selected } : c,
    );
    this.setData({
      previewClips: next,
      previewSelectedCount: next.filter((c) => c.selected).length,
    });
  },

  closePreviewModal() {
    this.setData({ previewVisible: false });
  },

  async handleSubmitPreviewClips() {
    const selected: CustomClipReq[] = this.data.previewClips
      .filter((c) => c.selected)
      .map((c) => {
        const req: CustomClipReq = {
          start_sec: c.startSec,
          end_sec: c.endSec,
          label: c.label || c.labelCn,
        };
        if (c.type) req.type = c.type;
        if (c.tags && c.tags.length > 0) req.tags = c.tags;
        if (c.camera) req.camera = c.camera;
        if (c.summary) req.summary = c.summary;
        return req;
      });
    if (selected.length === 0) {
      wx.showToast({ title: '请至少勾选 1 段高光片段', icon: 'none' });
      return;
    }
    const target = this.data.previewData;
    this.setData({ previewVisible: false });
    await this.submitRenderJob({
      matchId: target?.match_id || this.data.selectedMatchId || Number(this.data.manualMatchId),
      steam32: target?.steam32_id || parseSteam32(this.data.steam32Input) || 0,
      customClips: selected,
      clipSource: 'preview',
    });
  },

  // Phase 4: 未读高光提醒操作
  async handleWatchAlertRender(
    e: WechatMiniprogram.CustomEvent<unknown, { matchId: number; steam32Id: number }>,
  ) {
    const { matchId, steam32Id } = e.currentTarget.dataset;
    await this.submitRenderJob({
      matchId: Number(matchId),
      steam32: Number(steam32Id),
    });
  },

  async handleDismissWatchAlert(e: WechatMiniprogram.CustomEvent<unknown, { alertId: number }>) {
    const adapter = getDefaultAdapter();
    const alertId = Number(e.currentTarget.dataset.alertId);
    try {
      await dismissWatchAlert(alertId, adapter);
      this.setData({
        watchAlerts: this.data.watchAlerts.filter((a) => a.alert_id !== alertId),
      });
      await adapter.showToast({ title: '已忽略提醒', icon: 'none' });
    } catch (err) {
      await adapter.showToast({
        title: err instanceof Error ? err.message : '操作失败',
        icon: 'none',
      });
    }
  },

  async handleSubmitJob() {
    const steam32 = parseSteam32(this.data.steam32Input) || 0;
    const matchId = this.data.selectedMatchId || Number(this.data.manualMatchId);
    await this.submitRenderJob({ matchId, steam32 });
  },

  async submitRenderJob(params: {
    matchId: number;
    steam32: number;
    customClips?: CustomClipReq[];
    clipSource?: 'custom' | 'preview' | '';
  }) {
    const adapter = getDefaultAdapter();
    const { matchId, steam32, customClips, clipSource } = params;

    if (!steam32) {
      await adapter.showToast({ title: '请先输入有效的 Steam32 ID', icon: 'none' });
      return;
    }
    if (!Number.isInteger(matchId) || matchId <= 0) {
      await adapter.showToast({ title: '请选择一场有效对局或输入 Match ID', icon: 'none' });
      return;
    }

    const dualIds = this.data.dualExport
      ? pickDualTemplates(this.data.selectedTemplateId, this.data.templates)
      : [this.data.selectedTemplateId];

    this.setData({ submitting: true, errorMessage: '' });
    try {
      if (dualIds.length >= 2) {
        const batchRes = await createBatchJobs(
          {
            match_id: matchId,
            steam32_id: steam32,
            template_ids: dualIds,
            quality: this.data.quality,
            bgm: this.data.bgm || undefined,
            watermark: this.data.removeWatermark ? false : null,
            custom_tag: this.data.customTag.trim() || undefined,
            custom_clips: customClips && customClips.length > 0 ? customClips : undefined,
            clip_source: clipSource || undefined,
          },
          adapter,
        );

        const firstJob = batchRes.jobs && batchRes.jobs[0];
        if (firstJob) {
          await this.promptSubscribeForJob(
            firstJob.job_id,
            firstJob.template_id,
            firstJob.share_token,
          );
        }

        const modal = await adapter.showModal({
          title: '横竖屏双出已启动',
          content: `已提交 ${batchRes.jobs.length} 套模板渲染任务，前往「成片库」查看进度？`,
          confirmText: '前往成片库',
          cancelText: '留在此页',
        });
        if (modal.confirm) {
          wx.switchTab({ url: '/pages/jobs/index' });
        }
      } else {
        const created = await createJob(
          {
            match_id: matchId,
            steam32_id: steam32,
            template_id: this.data.selectedTemplateId,
            quality: this.data.quality,
            bgm: this.data.bgm || undefined,
            watermark: this.data.removeWatermark ? false : null,
            custom_tag: this.data.customTag.trim() || undefined,
            custom_clips: customClips && customClips.length > 0 ? customClips : undefined,
            clip_source: clipSource || undefined,
          },
          adapter,
        );

        if (created.reused && created.status === 'done') {
          wx.navigateTo({
            url: buildSharePagePath(created.job_id, created.share_token),
          });
          return;
        }

        await this.promptSubscribeForJob(created.job_id, created.template_id, created.share_token);

        const modal = await adapter.showModal({
          title: '高光渲染已启动',
          content: '成片生成后将通过微信服务通知提醒您，现在前往「成片库」查看进度？',
          confirmText: '前往成片库',
          cancelText: '留在此页',
        });

        if (modal.confirm) {
          wx.switchTab({ url: '/pages/jobs/index' });
        }
      }
    } catch (err) {
      if (err instanceof ApiError) {
        if (err.code === 'CONTENT_UNSAFE') {
          await adapter.showModal({
            title: '角标内容未通过安全审核',
            content: err.message || '自定义角标包含违规内容，请修改后重试。',
            showCancel: false,
            confirmText: '去修改',
          });
          this.setData({ errorMessage: err.message });
          return;
        }
        if (
          err.status === 402 ||
          err.code === 'INSUFFICIENT_CREDITS' ||
          err.code === 'GUEST_QUOTA_EXCEEDED'
        ) {
          const modal = await adapter.showModal({
            title: err.code === 'GUEST_QUOTA_EXCEEDED' ? '今日访客体验已用完' : '积分余额不足',
            content:
              err.message || '前往会员中心充值积分或开通创作者月卡，立即畅享无水印高光！',
            confirmText: '去充值/开通',
            cancelText: '稍后再说',
          });
          if (modal.confirm) {
            wx.switchTab({ url: '/pages/billing/index' });
          }
          return;
        }
      }
      const msg = err instanceof Error ? err.message : '提交渲染失败，请稍后重试';
      this.setData({ errorMessage: msg });
    } finally {
      this.setData({ submitting: false });
      void this.refreshAuthState();
      void this.loadWatchAlerts();
    }
  },

  async promptSubscribeForJob(jobId: string, templateId: string, shareToken?: string) {
    const adapter = getDefaultAdapter();
    if (!this.data.authenticated) return;

    const tplId = getSubscribeTemplateId(this.data.me?.features?.subscribe_template_id, adapter);
    void trackEvent(
      {
        event_name: 'subscribe_prompt',
        source: 'miniprogram',
        job_id: jobId,
        template_id: templateId,
      },
      adapter,
    );

    try {
      const subRes = await adapter.requestSubscribeMessage([tplId]);
      if (subRes[tplId] === 'accept') {
        void trackEvent(
          {
            event_name: 'subscribe_accept',
            source: 'miniprogram',
            job_id: jobId,
            template_id: templateId,
          },
          adapter,
        );
        await subscribeJob(
          jobId,
          {
            template_id: tplId,
            page_path: buildSubscribePagePath(jobId, shareToken),
          },
          adapter,
        );
      }
    } catch {
      // User rejected or sandbox DevTools without real subscribe template
    }
  },

  goToBilling() {
    wx.switchTab({ url: '/pages/billing/index' });
  },

  goToGuide() {
    wx.navigateTo({ url: '/pages/guide/index' });
  },

  noop() {
    // prevent drawer tap bubbling to backdrop
  },
});

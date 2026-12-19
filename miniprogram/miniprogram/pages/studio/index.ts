import type { DotaMomentGlobalData } from '../../app';
import type {
  AuthMeResponse,
  PolicyDecision,
  RecentMatch,
  Template,
} from '../../types/api';
import { trackEvent } from '../../services/analytics';
import {
  createJob,
  estimateJobCost,
  getRecentMatches,
  listTemplates,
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

interface BgmOption {
  value: string;
  label: string;
}

const BGM_OPTIONS: BgmOption[] = Object.keys(BGM_TEXT).map((key) => ({
  value: key,
  label: BGM_TEXT[key],
}));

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
    quality: 'social' as 'social' | 'high',
    bgm: '',
    bgmOptions: BGM_OPTIONS,
    removeWatermark: false,
    customTag: '',

    estimate: null as PolicyDecision | null,
    estimateLoading: false,
    estimateSummary: '选择对局与模板后自动估算费用',
    submitting: false,
    errorMessage: '',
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
    void this.refreshAuthState();
  },

  onPullDownRefresh() {
    void this.bootstrap().finally(() => {
      wx.stopPullDownRefresh();
    });
  },

  async bootstrap() {
    await this.refreshAuthState();
    await this.loadTemplates();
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

  async loadTemplates() {
    const adapter = getDefaultAdapter();
    try {
      const res = await listTemplates(adapter);
      const templates = res.templates && res.templates.length > 0 ? res.templates : [FALLBACK_TEMPLATE];
      const defaultId = res.default_template_id || templates[0].id;
      const chosen = templates.find((t) => t.id === defaultId) || templates[0];
      this.setData({
        templates,
        selectedTemplateId: chosen.id,
        selectedTemplateAspect: chosen.aspect || '16:9',
      });
    } catch {
      this.setData({
        templates: [FALLBACK_TEMPLATE],
        selectedTemplateId: FALLBACK_TEMPLATE.id,
        selectedTemplateAspect: FALLBACK_TEMPLATE.aspect,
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
      selectedMatchId: Number.isInteger(numeric) && numeric > 0 ? numeric : this.data.selectedMatchId,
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
        modeText: gameModeText(m.game_mode),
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
    this.setData({
      selectedTemplateId: id,
      selectedTemplateAspect: found?.aspect || '16:9',
    });
    void trackEvent(
      { event_name: 'template_preview', source: 'miniprogram', template_id: id },
      getDefaultAdapter(),
    );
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
    this.setData({ estimateLoading: true });
    try {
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
        estimateSummary: breakdownText,
      });
    } catch {
      this.setData({ estimate: null });
    } finally {
      this.setData({ estimateLoading: false });
    }
  },

  async handleSubmitJob() {
    const adapter = getDefaultAdapter();
    const steam32 = parseSteam32(this.data.steam32Input);
    const matchId = this.data.selectedMatchId || Number(this.data.manualMatchId);

    if (!steam32) {
      await adapter.showToast({ title: '请先输入有效的 Steam32 ID', icon: 'none' });
      return;
    }
    if (!Number.isInteger(matchId) || matchId <= 0) {
      await adapter.showToast({ title: '请选择一场有效对局或输入 Match ID', icon: 'none' });
      return;
    }

    this.setData({ submitting: true, errorMessage: '' });
    try {
      const created = await createJob(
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
            content: err.message || '前往会员中心充值积分或开通创作者月卡，立即畅享无水印高光！',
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
});

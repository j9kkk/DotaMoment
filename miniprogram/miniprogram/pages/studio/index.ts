import type { DotaMomentGlobalData } from '../../app';
import type {
  AuthMeResponse,
  BatchEstimateResponse,
  CameraPlan,
  CreatorPreset,
  CustomClipReq,
  PolicyDecision,
  PreviewResponse,
  QueueEstimate,
  RecentMatch,
  Template,
  WatchAlert,
} from '../../types/api';
import { trackEvent } from '../../services/analytics';
import {
  createBatchJobs,
  createJob,
  createPreset,
  deletePreset,
  dismissWatchAlert,
  estimateBatchJobs,
  estimateJobCost,
  getPreviewStatus,
  getRecentMatches,
  listBgmAssets,
  listPresets,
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
import { loadCatalog, registerTemplateNames } from '../../services/catalog';
import {
  STORAGE_KEYS,
  getSubscribeTemplateId,
  isPlaceholderApiBaseUrl,
  isValidSubscribeTemplateId,
} from '../../services/config';
import {
  BGM_TEXT,
  buildSharePagePath,
  buildSubscribePagePath,
  clipLabelCN,
  fmtRelativeTime,
  fmtSec,
  formatElapsedClock,
  formatEta,
  formatMatchKDA,
  friendlyPreviewError,
  gameModeText,
  getMatchHighlightBadges,
  stageText,
  parseSceneParams,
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

const DEFAULT_VISIBLE_MATCHES = 5;
const ESTIMATE_DEBOUNCE_MS = 300;

function parseCalloutParam(val: unknown): boolean | null {
  if (typeof val === 'boolean') return val;
  if (typeof val === 'string') {
    const clean = val.trim().toLowerCase();
    if (clean === '0' || clean === 'false' || clean === 'no' || clean === 'off') return false;
    if (clean === '1' || clean === 'true' || clean === 'yes' || clean === 'on') return true;
  }
  return null;
}

function normalizeCloneBgm(val: unknown): string | null {
  if (typeof val !== 'string') return null;
  const trimmed = val.trim();
  if (!trimmed || trimmed === 'none') return trimmed;
  return /^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$/.test(trimmed) ? trimmed : null;
}

let estimateDebounceTimer: ReturnType<typeof setTimeout> | null = null;
let estimateReqSeq = 0;

function clearEstimateDebounce(): void {
  if (estimateDebounceTimer !== null) {
    clearTimeout(estimateDebounceTimer);
    estimateDebounceTimer = null;
  }
}

function resolveSubmitBlockedAction(
  authenticated: boolean,
  dualExport: boolean,
  estimate: PolicyDecision | null,
  batchEstimate: BatchEstimateResponse | null,
): '' | 'login' | 'billing' {
  const active = dualExport ? batchEstimate : estimate;
  if (!active || active.allowed) return '';
  const code = String(active.denial_code || '').toUpperCase();
  if (
    code === 'FEATURE_REQUIRES_LOGIN' ||
    code === 'UNAUTHORIZED' ||
    (!authenticated && code !== 'INSUFFICIENT_CREDITS')
  ) {
    return 'login';
  }
  return 'billing';
}

function isBatchSubQuotaFree(batchRes: BatchEstimateResponse | null): boolean {
  if (!batchRes || batchRes.total_cost_credits > 0) return false;
  if ((batchRes.sub_quota_used || 0) > 0) return true;
  return Boolean(
    batchRes.items &&
      batchRes.items.length > 0 &&
      batchRes.items.some((item) => item.decision?.billing_mode === 'sub_quota'),
  );
}

function isBatchUnlimited(batchRes: BatchEstimateResponse | null, unlimited: boolean): boolean {
  if (!batchRes) return false;
  if (unlimited && batchRes.total_cost_credits === 0) return true;
  return Boolean(
    batchRes.items &&
      batchRes.items.length > 0 &&
      batchRes.items.every((item) => Boolean(item.decision?.unlimited_credits)),
  );
}

function pickDualTemplates(
  primaryId: string,
  templates: Template[],
  preferredSecondaryId?: string,
): string[] {
  const primary = templates.find((t) => t.id === primaryId) || templates[0];
  if (!primary) return [];
  if (preferredSecondaryId && preferredSecondaryId !== primary.id) {
    const preferred = templates.find((t) => t.id === preferredSecondaryId);
    if (preferred) return [primary.id, preferred.id];
  }
  const diffAspect = templates.find((t) => t.id !== primary.id && t.aspect !== primary.aspect);
  const secondary = diffAspect || templates.find((t) => t.id !== primary.id);
  return secondary ? [primary.id, secondary.id] : [primary.id];
}

function formatQueueEstimateForMP(
  q?: QueueEstimate | null,
  showVipUpsell = false,
): { text: string; vipTip: string; offline: boolean } {
  if (!q) return { text: '', vipTip: '', offline: false };
  const offline = q.load_level === 'offline' || !q.worker_online;
  if (offline) {
    return {
      text: '渲染节点暂时离线 · 提交后将安全保留在队列中',
      vipTip: '',
      offline: true,
    };
  }
  const etaStart = formatEta(q.eta_start_sec);
  const etaDone = formatEta(q.eta_done_sec);
  const vipDone = showVipUpsell && q.vip_eta_done_sec ? formatEta(q.vip_eta_done_sec) : '';
  if (q.ahead_total === 0) {
    return {
      text: `当前队列空闲 · 预计 ${etaDone || '约 2 分钟'} 出片`,
      vipTip: '',
      offline: false,
    };
  }
  const renderPart = q.rendering_count > 0 ? `（${q.rendering_count} 个渲染中）` : '';
  const waitPart = etaStart ? ` · 预计等待 ${etaStart}` : '';
  const donePart = etaDone ? ` · ${etaDone} 出片` : '';
  return {
    text: `当前前方 ${q.ahead_total} 个任务${renderPart}${waitPart}${donePart}`,
    vipTip: vipDone ? `★ 开通创作者月卡优先插队可缩短至 ${vipDone}` : '',
    offline: false,
  };
}

Page({
  data: {
    me: null as AuthMeResponse | null,
    authenticated: false,
    isBanned: false,
    canDevLoginFallback: false,
    canSubscribeNotify: false,
    balance: 0,
    unlimitedCredits: false,
    subQuotaRemaining: 0,
    guestRemaining: 0,
    guestLimit: 0,
    loggingIn: false,
    bootstrapError: '',

    steam32Input: '',
    playerName: '',
    loadingMatches: false,
    historyUnavailable: false,
    cacheStale: false,
    matches: [] as MatchViewItem[],
    visibleMatches: [] as MatchViewItem[],
    matchesExpanded: false,
    selectedMatchId: 0,
    manualMatchId: '',

    templates: [] as Template[],
    templatesLoaded: false,
    selectedTemplateId: '',
    selectedTemplateAspect: '',
    dualExport: false,
    dualSecondaryTemplateId: '',
    dualTemplateSummary: '',
    quality: 'social' as 'social' | 'high',
    bgm: '',
    bgmOptions: BGM_OPTIONS,
    removeWatermark: false,
    showCallout: true,
    customTag: '',

    // Phase 3 / Phase 4: 创作者预设快捷条
    presets: [] as CreatorPreset[],
    maxPresets: 10,
    presetsLoading: false,
    activePresetId: '',
    savePresetFormVisible: false,
    presetNameInput: '',
    savingPreset: false,

    estimate: null as PolicyDecision | null,
    batchEstimate: null as BatchEstimateResponse | null,
    batchSubQuotaFree: false,
    batchUnlimitedFree: false,
    submitBlockedAction: '' as '' | 'login' | 'billing',
    estimateLoading: false,
    estimateSummary: '选择对局与模板后自动估算费用',
    queueEstimateText: '',
    queueVipTip: '',
    queueOffline: false,
    submitting: false,
    errorMessage: '',

    // Phase 4: 自动监测未读提醒
    watchAlerts: [] as WatchAlert[],

    // Phase 4: 高光预览选片抽屉
    previewVisible: false,
    previewLoading: false,
    previewError: '',
    previewStageLabel: '正在拉取并解析本局回放',
    previewProgressPct: 10,
    previewDetailText: '',
    previewStepIndex: 1,
    previewElapsedText: '00:00',
    previewReassuranceText: '正在同步本局回放信息，0 积分免费预览不扣配额…',
    previewData: null as PreviewResponse | null,
    previewClips: [] as PreviewClipView[],
    previewSelectedCount: 0,
  },

  onLoad(query) {
    const adapter = getDefaultAdapter();
    const sceneParams = parseSceneParams(query?.scene);
    const ref = (query?.ref || sceneParams.ref || '').trim().toUpperCase();
    if (ref) {
      savePendingRefCode(ref, adapter);
    }

    const app = getApp<DotaMomentGlobalData>();
    const rawTpl = (query?.template || sceneParams.raw.template || '').trim();
    if (rawTpl && app?.globalData) {
      app.globalData.pendingTemplateId = rawTpl;
    }

    const rawBgm = query?.bgm !== undefined ? query.bgm : sceneParams.raw.bgm;
    const parsedBgm = normalizeCloneBgm(rawBgm);
    const rawCallout =
      query?.callout !== undefined
        ? query.callout
        : query?.show_callout !== undefined
          ? query.show_callout
          : sceneParams.raw.callout;
    const parsedCallout = parseCalloutParam(rawCallout);

    const patch: Record<string, unknown> = {};
    if (parsedBgm !== null) {
      patch.bgm = parsedBgm;
      patch.activePresetId = '';
    }
    if (parsedCallout !== null) {
      patch.showCallout = parsedCallout;
      patch.activePresetId = '';
    }
    if (Object.keys(patch).length > 0) {
      this.setData(patch);
    }

    void trackEvent({ event_name: 'page_view', source: 'miniprogram' }, adapter);
    void this.bootstrap(Boolean(ref));
  },

  onShow() {
    const app = getApp<DotaMomentGlobalData>();
    const appliedTemplate = this.applyPendingTemplate();
    const pendingSteam = (app?.globalData?.pendingSteam32 || '').trim();
    if (pendingSteam && app?.globalData) {
      app.globalData.pendingSteam32 = '';
    }
    const parsedPendingSteam = pendingSteam ? parseSteam32(pendingSteam) : null;
    if (parsedPendingSteam) {
      this.setData({ steam32Input: String(parsedPendingSteam), errorMessage: '' });
    }
    const hasNewRef = Boolean(app?.globalData?.pendingRefDirty);
    if (hasNewRef && app?.globalData) {
      app.globalData.pendingRefDirty = false;
    }
    void this.refreshAuthState(hasNewRef).then(() => {
      void this.loadWatchAlerts();
      void this.loadPresets();
      if (parsedPendingSteam) {
        void this.fetchMatches(parsedPendingSteam);
      } else if (appliedTemplate) {
        void this.refreshEstimate();
      }
    });
  },

  onHide() {
    clearEstimateDebounce();
  },

  onUnload() {
    clearEstimateDebounce();
  },

  onPullDownRefresh() {
    void this.bootstrap(true).finally(() => {
      wx.stopPullDownRefresh();
    });
  },

  handleRetryBootstrap() {
    void this.bootstrap(true);
  },

  onShareAppMessage(): WechatMiniprogram.CustomShareContent {
    const app = getApp<DotaMomentGlobalData>();
    const refCode = this.data.me?.user?.referral_code || app?.globalData?.me?.user?.referral_code || '';
    const path = refCode
      ? `/pages/studio/index?ref=${encodeURIComponent(refCode)}`
      : '/pages/studio/index';
    return {
      title: 'DotaMoment · 一键提取 Dota 2 暴走与团战高光视频',
      path,
    };
  },

  applyPendingTemplate(): boolean {
    const adapter = getDefaultAdapter();
    const app = getApp<DotaMomentGlobalData>();
    let applied = false;

    // 1. Read optional durable clone payload from storage (fallback / cross-relaunch carry-over)
    const rawStored = adapter.getStorageSync(STORAGE_KEYS.PENDING_CLONE_OPTIONS).trim();
    let storedClone: { template?: unknown; bgm?: unknown; callout?: unknown } | null = null;
    if (rawStored) {
      adapter.removeStorageSync(STORAGE_KEYS.PENDING_CLONE_OPTIONS);
      try {
        const parsed = JSON.parse(rawStored);
        if (parsed && typeof parsed === 'object') {
          storedClone = parsed as { template?: unknown; bgm?: unknown; callout?: unknown };
        }
      } catch {
        // ignore malformed storage payload
      }
    }

    const pendingBgmRaw =
      typeof app?.globalData?.pendingBgm === 'string'
        ? app.globalData.pendingBgm
        : storedClone?.bgm;
    const parsedBgm = normalizeCloneBgm(pendingBgmRaw);
    if (app?.globalData && typeof app.globalData.pendingBgm === 'string') {
      app.globalData.pendingBgm = null;
    }

    const pendingCalloutRaw =
      typeof app?.globalData?.pendingShowCallout === 'boolean'
        ? app.globalData.pendingShowCallout
        : storedClone?.callout;
    const parsedCallout = parseCalloutParam(pendingCalloutRaw);
    if (app?.globalData && typeof app.globalData.pendingShowCallout === 'boolean') {
      app.globalData.pendingShowCallout = null;
    }

    const clonePatch: Record<string, unknown> = {};
    if (parsedBgm !== null) {
      clonePatch.bgm = parsedBgm;
      clonePatch.activePresetId = '';
      applied = true;
    }
    if (parsedCallout !== null) {
      clonePatch.showCallout = parsedCallout;
      clonePatch.activePresetId = '';
      applied = true;
    }
    if (Object.keys(clonePatch).length > 0) {
      this.setData(clonePatch);
    }

    // 2. Apply pending template id from globalData or storage
    const storedTpl = typeof storedClone?.template === 'string' ? storedClone.template.trim() : '';
    const pendingId = ((app?.globalData?.pendingTemplateId || '').trim() || storedTpl).trim();
    if (!pendingId) return applied;

    const found = this.data.templates.find((t) => t.id === pendingId);
    if (found) {
      const dualIds = pickDualTemplates(found.id, this.data.templates);
      const dualNames = dualIds
        .map((tid) => this.data.templates.find((t) => t.id === tid)?.aspect || tid)
        .join(' + ');
      this.setData({
        selectedTemplateId: found.id,
        selectedTemplateAspect: found.aspect || '16:9',
        dualTemplateSummary: dualIds.length >= 2 ? dualNames : '',
        activePresetId: '',
      });
      if (app?.globalData) {
        app.globalData.pendingTemplateId = '';
      }
      return true;
    }

    if (this.data.templatesLoaded) {
      if (app?.globalData) {
        app.globalData.pendingTemplateId = '';
      }
    } else if (storedTpl && app?.globalData && !app.globalData.pendingTemplateId) {
      app.globalData.pendingTemplateId = storedTpl;
    }
    return applied;
  },

  async bootstrap(forceAuth = false) {
    const adapter = getDefaultAdapter();
    if (isPlaceholderApiBaseUrl(adapter)) {
      this.setData({
        bootstrapError: '后端服务地址尚未配置（当前仍为占位域名），请配置真实 API 域名后重试。',
      });
      return;
    }
    this.setData({ bootstrapError: '' });
    await this.refreshAuthState(forceAuth);
    await this.loadTemplates();
    await Promise.all([this.loadWatchAlerts(), this.loadPresets()]);
    const savedSteam = this.data.me?.user?.steam32_id || getStoredSteam32(adapter);
    if (savedSteam > 0) {
      this.setData({ steam32Input: String(savedSteam) });
      await this.fetchMatches(savedSteam);
    }
    await this.refreshEstimate();
  },

  async refreshAuthState(force = false) {
    const adapter = getDefaultAdapter();
    if (isPlaceholderApiBaseUrl(adapter)) {
      this.setData({
        bootstrapError: '后端服务地址尚未配置（当前仍为占位域名），请配置真实 API 域名后重试。',
      });
      return;
    }

    try {
      const app = getApp<DotaMomentGlobalData>();
      const res = await ensureLogin({
        adapter,
        pendingRefCode: getPendingRefCode(adapter),
        force,
      });
      const me = res.me;
      if (app?.globalData) {
        app.globalData.me = me.auth_error === 'SESSION_EXPIRED' && !me.authenticated ? null : me;
      }

      const candidateTplId = getSubscribeTemplateId(me.features?.subscribe_template_id, adapter);
      this.setData({
        me,
        authenticated: Boolean(me.authenticated),
        isBanned: me.auth_error === 'USER_BANNED',
        canDevLoginFallback: res.canDevLoginFallback,
        canSubscribeNotify: Boolean(me.authenticated) && isValidSubscribeTemplateId(candidateTplId),
        balance: me.balance || 0,
        unlimitedCredits: Boolean(me.unlimited_credits),
        subQuotaRemaining: me.subscription?.quota_remaining || 0,
        guestRemaining: me.guest_quota?.remaining || 0,
        guestLimit: me.guest_quota?.limit || 0,
        bootstrapError: '',
      });
      this.setData({
        submitBlockedAction: resolveSubmitBlockedAction(
          Boolean(me.authenticated),
          this.data.dualExport,
          this.data.estimate,
          this.data.batchEstimate,
        ),
      });
    } catch (err) {
      const msg = err instanceof Error ? err.message : '网络连接异常，请检查网络后重试';
      this.setData({
        bootstrapError: msg,
      });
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

  async loadPresets() {
    const adapter = getDefaultAdapter();
    const me = this.data.me;
    if (me && me.auth_enabled && !me.authenticated) {
      this.setData({ presets: [], activePresetId: '' });
      return;
    }
    this.setData({ presetsLoading: true });
    try {
      const res = await listPresets(adapter);
      this.setData({
        presets: Array.isArray(res.items) ? res.items : [],
        maxPresets: Number(res.max_presets) || 10,
      });
    } catch {
      // ignore offline or unauthenticated errors
    } finally {
      this.setData({ presetsLoading: false });
    }
  },

  onApplyPreset(e: WechatMiniprogram.CustomEvent<unknown, { presetId: string }>) {
    const adapter = getDefaultAdapter();
    const presetId = (e.currentTarget.dataset.presetId || '').trim();
    const preset = this.data.presets.find((p) => p.preset_id === presetId);
    if (!preset) return;

    const templates = this.data.templates;
    const rawIds = Array.isArray(preset.template_ids) ? preset.template_ids.filter(Boolean) : [];
    const primaryMatch =
      (rawIds[0] && templates.find((t) => t.id === rawIds[0])) ||
      templates.find((t) => t.id === this.data.selectedTemplateId) ||
      templates[0];
    const primaryId = primaryMatch ? primaryMatch.id : rawIds[0] || this.data.selectedTemplateId;
    const preferredSecondary = rawIds.length >= 2 ? rawIds[1] : '';
    const dualIds = pickDualTemplates(primaryId, templates, preferredSecondary);
    const shouldDual = rawIds.length >= 2 && dualIds.length >= 2;
    const dualNames = dualIds
      .map((tid) => templates.find((t) => t.id === tid)?.aspect || tid)
      .join(' + ');

    this.setData({
      selectedTemplateId: primaryId,
      selectedTemplateAspect: primaryMatch?.aspect || this.data.selectedTemplateAspect,
      dualExport: shouldDual,
      dualSecondaryTemplateId: shouldDual ? dualIds[1] || '' : '',
      dualTemplateSummary: dualIds.length >= 2 ? dualNames : '',
      quality: preset.quality === 'high' ? 'high' : 'social',
      bgm: preset.bgm || '',
      removeWatermark: preset.watermark === false,
      showCallout: typeof preset.show_callout === 'boolean' ? preset.show_callout : true,
      customTag: preset.custom_tag || '',
      activePresetId: preset.preset_id,
    });
    void this.refreshEstimate();
    void adapter.showToast({ title: `已应用预设「${preset.name}」`, icon: 'success' });
  },

  onToggleSavePresetForm() {
    const adapter = getDefaultAdapter();
    const me = this.data.me;
    if (me && me.auth_enabled && !me.authenticated) {
      void adapter.showToast({ title: '请先登录后再保存创作者预设', icon: 'none' });
      return;
    }
    const nextVisible = !this.data.savePresetFormVisible;
    this.setData({
      savePresetFormVisible: nextVisible,
      presetNameInput: nextVisible ? this.data.presetNameInput : '',
    });
  },

  onPresetNameInput(e: WechatMiniprogram.CustomEvent<{ value: string }>) {
    this.setData({ presetNameInput: e.detail.value || '' });
  },

  async handleSaveCurrentPreset() {
    const adapter = getDefaultAdapter();
    if (this.data.savingPreset) return;
    const me = this.data.me;
    if (me && me.auth_enabled && !me.authenticated) {
      await adapter.showToast({ title: '请先登录后再保存创作者预设', icon: 'none' });
      return;
    }
    const name = this.data.presetNameInput.trim();
    if (!name) {
      await adapter.showToast({ title: '请输入预设名称', icon: 'none' });
      return;
    }

    const templateIds = this.data.dualExport
      ? pickDualTemplates(
          this.data.selectedTemplateId,
          this.data.templates,
          this.data.dualSecondaryTemplateId || undefined,
        )
      : [this.data.selectedTemplateId];

    this.setData({ savingPreset: true });
    try {
      const created = await createPreset(
        {
          name,
          template_ids: templateIds,
          quality: this.data.quality,
          bgm: this.data.bgm,
          watermark: this.data.removeWatermark ? false : null,
          show_callout: this.data.showCallout,
          custom_tag: this.data.customTag.trim(),
        },
        adapter,
      );
      const nextList = [created, ...this.data.presets.filter((p) => p.preset_id !== created.preset_id)];
      this.setData({
        presets: nextList,
        activePresetId: created.preset_id,
        presetNameInput: '',
        savePresetFormVisible: false,
      });
      await adapter.showToast({ title: `已保存预设「${created.name}」`, icon: 'success' });
    } catch (err) {
      await adapter.showToast({
        title: err instanceof Error ? err.message : '保存预设失败',
        icon: 'none',
      });
    } finally {
      this.setData({ savingPreset: false });
    }
  },

  async handleDeletePreset(e: WechatMiniprogram.CustomEvent<unknown, { presetId: string }>) {
    const adapter = getDefaultAdapter();
    const presetId = (e.currentTarget.dataset.presetId || '').trim();
    const preset = this.data.presets.find((p) => p.preset_id === presetId);
    if (!preset) return;

    const modal = await adapter.showModal({
      title: '删除创作者预设',
      content: `确认删除预设「${preset.name}」？`,
      confirmText: '确认删除',
      cancelText: '取消',
    });
    if (!modal.confirm) return;

    try {
      await deletePreset(presetId, adapter);
      this.setData({
        presets: this.data.presets.filter((p) => p.preset_id !== presetId),
        activePresetId: this.data.activePresetId === presetId ? '' : this.data.activePresetId,
      });
      await adapter.showToast({ title: '已删除预设', icon: 'success' });
    } catch (err) {
      await adapter.showToast({
        title: err instanceof Error ? err.message : '删除预设失败',
        icon: 'none',
      });
    }
  },

  async loadTemplates() {
    const adapter = getDefaultAdapter();
    if (isPlaceholderApiBaseUrl(adapter)) {
      return;
    }
    void loadCatalog(adapter);
    listBgmAssets(adapter)
      .then((res) => {
        const items = Array.isArray(res?.items) ? res.items : [];
        if (items.length > 0) {
          this.setData({
            bgmOptions: [
              { value: '', label: BGM_TEXT[''] },
              ...items.map((item) => ({ value: item.id, label: item.name || item.id })),
              { value: 'none', label: BGM_TEXT.none },
            ],
          });
        }
      })
      .catch(() => {
        // BGM catalog optional on offline/mock tests
      });
    try {
      const res = await listTemplates(adapter);
      const templates = Array.isArray(res.templates) ? res.templates : [];
      if (templates.length === 0) {
        this.setData({
          templates: [],
          templatesLoaded: false,
          selectedTemplateId: '',
          selectedTemplateAspect: '',
          dualExport: false,
          dualTemplateSummary: '',
        });
        return;
      }
      registerTemplateNames(templates, adapter);
      const app = getApp<DotaMomentGlobalData>();
      const pendingId = (app?.globalData?.pendingTemplateId || '').trim();
      const pendingMatch = pendingId ? templates.find((t) => t.id === pendingId) : undefined;
      const defaultId = res.default_template_id || templates[0].id;
      const chosen = pendingMatch || templates.find((t) => t.id === defaultId) || templates[0];
      if (pendingId && app?.globalData) {
        app.globalData.pendingTemplateId = '';
      }
      const dualIds = pickDualTemplates(chosen.id, templates);
      const dualNames = dualIds
        .map((id) => templates.find((t) => t.id === id)?.aspect || id)
        .join(' + ');
      this.setData({
        templates,
        templatesLoaded: true,
        selectedTemplateId: chosen.id,
        selectedTemplateAspect: chosen.aspect || '16:9',
        dualTemplateSummary: dualIds.length >= 2 ? dualNames : '',
      });
    } catch (err) {
      const msg = err instanceof Error ? err.message : '加载模板列表失败，请点击重试';
      this.setData({
        templates: [],
        templatesLoaded: false,
        selectedTemplateId: '',
        selectedTemplateAspect: '',
        dualExport: false,
        dualTemplateSummary: '',
        bootstrapError: this.data.bootstrapError || msg,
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
      if (app?.globalData) {
        app.globalData.me = null;
      }
      await this.refreshAuthState(true);
      await Promise.all([this.loadWatchAlerts(), this.loadPresets()]);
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
    if (!val) {
      this.setData({
        manualMatchId: '',
        selectedMatchId: 0,
      });
      this.scheduleRefreshEstimate(ESTIMATE_DEBOUNCE_MS);
      return;
    }
    const numeric = Number(val);
    this.setData({
      manualMatchId: val,
      selectedMatchId: Number.isInteger(numeric) && numeric > 0 ? numeric : 0,
    });
    this.scheduleRefreshEstimate(ESTIMATE_DEBOUNCE_MS);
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
    this.setData({
      loadingMatches: true,
      errorMessage: '',
      selectedMatchId: 0,
      manualMatchId: '',
      matchesExpanded: false,
    });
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
        visibleMatches: viewMatches.slice(0, DEFAULT_VISIBLE_MATCHES),
        matchesExpanded: false,
        playerName: res.playerName,
        historyUnavailable: res.historyUnavailable,
        cacheStale: res.cacheStale,
        selectedMatchId: firstValid ? firstValid.match_id : 0,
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

  onToggleMatchesExpanded() {
    const nextExpanded = !this.data.matchesExpanded;
    this.setData({
      matchesExpanded: nextExpanded,
      visibleMatches: nextExpanded
        ? this.data.matches
        : this.data.matches.slice(0, DEFAULT_VISIBLE_MATCHES),
    });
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
      dualSecondaryTemplateId: '',
      dualTemplateSummary: dualIds.length >= 2 ? dualNames : '',
      activePresetId: '',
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
    this.setData({ dualExport: enabled, activePresetId: '' });
    void this.refreshEstimate();
  },

  onSelectQuality(e: WechatMiniprogram.CustomEvent<unknown, { quality: 'social' | 'high' }>) {
    this.setData({ quality: e.currentTarget.dataset.quality, activePresetId: '' });
    void this.refreshEstimate();
  },

  onSelectBgm(e: WechatMiniprogram.CustomEvent<unknown, { bgm: string }>) {
    this.setData({ bgm: e.currentTarget.dataset.bgm ?? '', activePresetId: '' });
    void this.refreshEstimate();
  },

  onToggleWatermark(e: WechatMiniprogram.CustomEvent<{ value: boolean }>) {
    this.setData({ removeWatermark: Boolean(e.detail.value), activePresetId: '' });
    void this.refreshEstimate();
  },

  onToggleShowCallout(e: WechatMiniprogram.CustomEvent<{ value: boolean }>) {
    this.setData({ showCallout: Boolean(e.detail.value), activePresetId: '' });
    void this.refreshEstimate();
  },

  onCustomTagInput(e: WechatMiniprogram.CustomEvent<{ value: string }>) {
    this.setData({ customTag: e.detail.value || '', activePresetId: '' });
    this.scheduleRefreshEstimate(ESTIMATE_DEBOUNCE_MS);
  },

  scheduleRefreshEstimate(delayMs = ESTIMATE_DEBOUNCE_MS) {
    clearEstimateDebounce();
    estimateDebounceTimer = setTimeout(() => {
      estimateDebounceTimer = null;
      void this.refreshEstimate();
    }, delayMs);
  },

  async refreshEstimate() {
    clearEstimateDebounce();
    const seq = ++estimateReqSeq;
    const adapter = getDefaultAdapter();
    const steam32 = parseSteam32(this.data.steam32Input) || undefined;
    const matchId = this.data.selectedMatchId || undefined;
    const dualIds = this.data.dualExport
      ? pickDualTemplates(
          this.data.selectedTemplateId,
          this.data.templates,
          this.data.dualSecondaryTemplateId || undefined,
        )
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
            show_callout: this.data.showCallout,
            custom_tag: this.data.customTag.trim() || undefined,
          },
          adapter,
        );
        if (seq !== estimateReqSeq) return;
        const subFree = isBatchSubQuotaFree(batchRes);
        const unlimitedFree = isBatchUnlimited(batchRes, this.data.unlimitedCredits);
        const summary =
          batchRes.items && batchRes.items.length >= 2
            ? `横竖屏双出 (${batchRes.items
                .map((x, idx) => {
                  if (x.decision?.unlimited_credits) return `#${idx + 1} 无限积分`;
                  if (x.decision?.billing_mode === 'sub_quota') return `#${idx + 1} 月卡免扣`;
                  return `#${idx + 1} ${x.decision.cost_credits}积分`;
                })
                .join(' + ')})`
            : subFree
              ? '横竖屏双出（命中创作者月卡免扣配额）'
              : '横竖屏双出（第二套享母带复用价）';
        const qView = formatQueueEstimateForMP(
          batchRes.queue_estimate,
          !subFree && !unlimitedFree && this.data.me?.subscription?.status !== 'active',
        );
        this.setData({
          estimate: null,
          batchEstimate: batchRes,
          batchSubQuotaFree: subFree,
          batchUnlimitedFree: unlimitedFree,
          submitBlockedAction: resolveSubmitBlockedAction(
            this.data.authenticated,
            true,
            null,
            batchRes,
          ),
          estimateSummary: summary,
          queueEstimateText: qView.text,
          queueVipTip: qView.vipTip,
          queueOffline: qView.offline,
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
            show_callout: this.data.showCallout,
            custom_tag: this.data.customTag.trim() || undefined,
          },
          adapter,
        );
        if (seq !== estimateReqSeq) return;
        const breakdownText = decision.unlimited_credits
          ? '管理员无限积分特权'
          : decision.breakdown && decision.breakdown.length > 0
            ? decision.breakdown.map((item) => `${item.label}(${item.credits})`).join(' + ')
            : decision.billing_mode === 'sub_quota'
              ? '使用创作者会员配额'
              : '基础高光渲染';
        const qView = formatQueueEstimateForMP(
          decision.queue_estimate,
          decision.plan_used !== 'creator_sub' && decision.plan_used !== 'admin',
        );
        this.setData({
          estimate: decision,
          batchEstimate: null,
          batchSubQuotaFree: false,
          batchUnlimitedFree: false,
          submitBlockedAction: resolveSubmitBlockedAction(
            this.data.authenticated,
            false,
            decision,
            null,
          ),
          estimateSummary: breakdownText,
          queueEstimateText: qView.text,
          queueVipTip: qView.vipTip,
          queueOffline: qView.offline,
        });
      }
    } catch {
      if (seq !== estimateReqSeq) return;
      this.setData({
        estimate: null,
        batchEstimate: null,
        batchSubQuotaFree: false,
        batchUnlimitedFree: false,
        submitBlockedAction: '',
        queueEstimateText: '',
        queueVipTip: '',
        queueOffline: false,
      });
    } finally {
      if (seq === estimateReqSeq) {
        this.setData({ estimateLoading: false });
      }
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
      previewStageLabel: '正在同步官方回放地址',
      previewProgressPct: 8,
      previewDetailText: '',
      previewStepIndex: 1,
      previewElapsedText: '00:00',
      previewReassuranceText: '正在同步本局回放元数据，0 积分免费预览不扣配额…',
      previewData: null,
      previewClips: [],
      previewSelectedCount: 0,
    });

    const startedAt = Date.now();
    let elapsedTick: ReturnType<typeof setInterval> | null = null;
    let statusTick: ReturnType<typeof setInterval> | null = null;
    const stopPreviewTimers = () => {
      if (elapsedTick !== null) {
        clearInterval(elapsedTick);
        elapsedTick = null;
      }
      if (statusTick !== null) {
        clearInterval(statusTick);
        statusTick = null;
      }
    };

    const updateReassurance = (sec: number) => {
      if (sec < 10) return '正在同步本局回放元数据，0 积分免费预览不扣配额…';
      if (sec < 30) return '首次解析需从 Valve 服务器拉取录像（约 50–150MB），通常需 20–60 秒，解析后缓存 24 小时秒开。';
      if (sec < 60) return '海外节点传输稍慢，系统正在持续下载校验；关闭弹窗不会中断后台解析。';
      return '当前回放较大或上游拥堵，仍在努力处理中；您也可关闭弹窗稍后再点预览（后台不中断）。';
    };

    elapsedTick = setInterval(() => {
      const sec = Math.floor((Date.now() - startedAt) / 1000);
      this.setData({
        previewElapsedText: formatElapsedClock(sec),
        previewReassuranceText: updateReassurance(sec),
      });
    }, 1000);

    statusTick = setInterval(() => {
      void getPreviewStatus(matchId, steam32, adapter)
        .then((st) => {
          if (!this.data.previewLoading) return;
          const stStage = st.stage || '';
          const stepIdx =
            stStage === 'parsing_replay' ||
            stStage === 'opening_replay' ||
            stStage === 'detecting_highlights' ||
            stStage === 'analyze_queued' ||
            stStage === 'highlights_ready'
              ? 3
              : stStage === 'downloading_replay' || stStage === 'decompressing_replay'
                ? 2
                : 1;
          this.setData({
            previewStageLabel: stStage ? stageText(stStage) : '正在拉取并解析本局回放',
            previewProgressPct: Math.max(8, Math.min(98, Number(st.progress) || 8)),
            previewDetailText: st.detail || '',
            previewStepIndex: stepIdx,
          });
        })
        .catch(() => {
          // ignore transient status poll error
        });
    }, 1500);

    try {
      const res = await previewMatch(matchId, { steam32_id: steam32, force: false }, adapter);
      const clips: PreviewClipView[] = (res.clips || []).map((c) => ({
        id: c.id,
        type: c.type,
        label: c.label,
        labelCn: clipLabelCN(c.type, c.label, c.label_cn),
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
        previewError: friendlyPreviewError(err instanceof Error ? err.message : '高光预览解析失败'),
      });
    } finally {
      stopPreviewTimers();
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

  handleSubmitPreviewClips() {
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
      void getDefaultAdapter().showToast({ title: '请至少勾选 1 段高光片段', icon: 'none' });
      return;
    }
    const target = this.data.previewData;
    this.setData({ previewVisible: false });
    return this.submitRenderJob({
      matchId: target?.match_id || this.data.selectedMatchId || Number(this.data.manualMatchId),
      steam32: target?.steam32_id || parseSteam32(this.data.steam32Input) || 0,
      customClips: selected,
      clipSource: 'preview',
    });
  },

  // Phase 4: 未读高光提醒操作
  handleWatchAlertRender(
    e: WechatMiniprogram.CustomEvent<unknown, { matchId: number; steam32Id: number }>,
  ) {
    const { matchId, steam32Id } = e.currentTarget.dataset;
    return this.submitRenderJob({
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

  handleSubmitJob() {
    if (this.data.submitBlockedAction === 'login' || this.data.submitBlockedAction === 'billing') {
      wx.switchTab({ url: '/pages/billing/index' });
      return;
    }
    const steam32 = parseSteam32(this.data.steam32Input) || 0;
    const matchId = this.data.selectedMatchId || Number(this.data.manualMatchId);
    return this.submitRenderJob({ matchId, steam32 });
  },

  async submitRenderJob(params: {
    matchId: number;
    steam32: number;
    customClips?: CustomClipReq[];
    clipSource?: 'custom' | 'preview' | '';
  }) {
    const adapter = getDefaultAdapter();
    const { matchId, steam32, customClips, clipSource } = params;

    if (this.data.submitting) {
      return;
    }
    if (!steam32) {
      void adapter.showToast({ title: '请先输入有效的 Steam32 ID', icon: 'none' });
      return;
    }
    if (!Number.isInteger(matchId) || matchId <= 0) {
      void adapter.showToast({ title: '请选择一场有效对局或输入 Match ID', icon: 'none' });
      return;
    }

    // 同步手势阶段：必须在首次 await 之前发起 requestSubscribeMessage，否则真机触发手势限制报错
    let subscribeTplId = '';
    let subscribePromise: Promise<Record<string, string>> | null = null;
    if (this.data.authenticated) {
      const candidateTplId = getSubscribeTemplateId(
        this.data.me?.features?.subscribe_template_id,
        adapter,
      );
      if (isValidSubscribeTemplateId(candidateTplId)) {
        subscribeTplId = candidateTplId;
        subscribePromise = adapter.requestSubscribeMessage([candidateTplId]);
        void trackEvent(
          {
            event_name: 'subscribe_prompt',
            source: 'miniprogram',
            template_id: this.data.selectedTemplateId,
          },
          adapter,
        );
      }
    }

    const dualIds = this.data.dualExport
      ? pickDualTemplates(
          this.data.selectedTemplateId,
          this.data.templates,
          this.data.dualSecondaryTemplateId || undefined,
        )
      : [this.data.selectedTemplateId];

    this.setData({ submitting: true, errorMessage: '' });

    let subscribeAccepted = false;
    if (subscribePromise && subscribeTplId) {
      try {
        const subRes = await subscribePromise;
        subscribeAccepted = subRes?.[subscribeTplId] === 'accept';
      } catch {
        subscribeAccepted = false;
      }
    }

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
            show_callout: this.data.showCallout,
            custom_tag: this.data.customTag.trim() || undefined,
            custom_clips: customClips && customClips.length > 0 ? customClips : undefined,
            clip_source: clipSource || undefined,
          },
          adapter,
        );

        const jobs = Array.isArray(batchRes.jobs) ? batchRes.jobs : [];
        let subscribedCount = 0;
        if (subscribeAccepted && subscribeTplId && jobs.length > 0) {
          subscribedCount = await this.registerJobSubscriptions(jobs, subscribeTplId);
        }

        const content =
          subscribedCount > 0
            ? `已提交 ${jobs.length} 套模板渲染任务，成片生成后将通过微信服务通知提醒您，现在前往「成片库」查看进度？`
            : `已提交 ${jobs.length} 套模板渲染任务，前往「成片库」查看进度？`;

        const modal = await adapter.showModal({
          title: '横竖屏双出已启动',
          content,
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
            show_callout: this.data.showCallout,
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

        let subscribedOk = false;
        if (subscribeAccepted && subscribeTplId) {
          subscribedOk = (await this.registerJobSubscriptions([created], subscribeTplId)) > 0;
        }

        const content = subscribedOk
          ? '成片生成后将通过微信服务通知提醒您，现在前往「成片库」查看进度？'
          : '渲染任务已提交，现在前往「成片库」查看进度？';

        const modal = await adapter.showModal({
          title: '高光渲染已启动',
          content,
          confirmText: '前往成片库',
          cancelText: '留在此页',
        });

        if (modal.confirm) {
          wx.switchTab({ url: '/pages/jobs/index' });
        }
      }
    } catch (err) {
      if (err instanceof ApiError) {
        if (err.code === 'USER_BANNED') {
          this.setData({ isBanned: true, errorMessage: err.message || '账号已被封禁，无法继续操作' });
          await adapter.showModal({
            title: '账号已被封禁',
            content: err.message || '当前账号已被封禁，无法提交渲染任务，如有疑问请联系客服。',
            showCancel: false,
            confirmText: '我知道了',
          });
          return;
        }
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
      void this.refreshAuthState(true);
      void this.loadWatchAlerts();
    }
  },

  async registerJobSubscriptions(
    jobs: Array<{ job_id: string; template_id: string; share_token?: string; status?: string }>,
    subscribeTplId: string,
  ): Promise<number> {
    const adapter = getDefaultAdapter();
    let subscribedCount = 0;
    for (const job of jobs) {
      if (
        !job.job_id ||
        job.status === 'done' ||
        job.status === 'failed' ||
        job.status === 'cancelled'
      ) {
        continue;
      }
      try {
        await subscribeJob(
          job.job_id,
          {
            template_id: subscribeTplId,
            page_path: buildSubscribePagePath(job.job_id, job.share_token),
          },
          adapter,
        );
        subscribedCount += 1;
        void trackEvent(
          {
            event_name: 'subscribe_accept',
            source: 'miniprogram',
            job_id: job.job_id,
            template_id: job.template_id,
          },
          adapter,
        );
      } catch {
        // Ignore subscribeJob backend failure so job creation flow still completes
      }
    }
    return subscribedCount;
  },

  goToBilling() {
    wx.switchTab({ url: '/pages/billing/index' });
  },

  goToJobs() {
    wx.switchTab({ url: '/pages/jobs/index' });
  },

  goToGuide() {
    wx.navigateTo({ url: '/pages/guide/index' });
  },

  noop() {
    // prevent drawer tap bubbling to backdrop
  },
});

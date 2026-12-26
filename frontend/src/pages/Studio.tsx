import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { Film } from 'lucide-react';
import { Link, useSearchParams } from 'react-router-dom';
import { trackEvent } from '../api/analytics';
import { getBillingPlans } from '../api/billing';
import { ApiError, setTrafficSource } from '../api/client';
import {
  createBatchJobs,
  createPreset,
  deletePreset,
  dismissWatchAlert,
  listPresets,
  listWatchAlerts,
} from '../api/creator';
import {
  cancelJob,
  createJob,
  deleteJob,
  getRecentMatches,
  listJobs,
  listTemplates,
  refreshPlayer,
} from '../api/jobs';
import { HighlightPreviewModal } from '../components/HighlightPreviewModal';
import { PublishKitModal } from '../components/PublishKitModal';
import { ReRenderModal } from '../components/ReRenderModal';
import { StudioConfigSidebar } from '../components/studio/StudioConfigSidebar';
import {
  type ClipDraft,
  StudioMatchInputSection,
} from '../components/studio/StudioMatchInputSection';
import {
  StudioLeftWorkspace,
  StudioWatchAndMobileBanners,
} from '../components/studio/StudioWorkspaceMain';
import { TemplatePicker } from '../components/TemplatePicker';
import { useAuth } from '../context/AuthContext';
import { useCatalog } from '../services/catalog';
import { useStudioEstimate } from '../hooks/useStudioEstimate';
import { useStudioPreview } from '../hooks/useStudioPreview';
import type {
  CreatorPreset,
  CustomClipReq,
  Job,
  PricingSummary,
  RecentMatch,
  Template,
  WatchAlert,
} from '../types/api';
import {
  ACTIVE_JOB_STATUSES,
  STORAGE_STEAM_KEY,
  buildBillingHref,
  parseTimeSec,
  safeLocalStorageGet,
  safeLocalStorageSet,
  statusText,
} from '../utils/format';

const TERMINAL_JOB_STATUSES = new Set(['done', 'failed', 'cancelled']);

const LOADING_TEMPLATE_PLACEHOLDER: Template = {
  id: '',
  name: '加载模板中…',
  description: '',
  aspect: '16:9',
  width: 1920,
  height: 1080,
  fps: 60,
  is_default: false,
};

function pickComplementaryTemplate(primaryId: string, list: Template[]): string {
  const primary = list.find((t) => t.id === primaryId);
  const diffAspect = list.find((t) => t.id !== primaryId && t.aspect !== primary?.aspect);
  if (diffAspect) return diffAspect.id;
  const anyOther = list.find((t) => t.id !== primaryId);
  return anyOther ? anyOther.id : '';
}

export function Studio() {
  useCatalog();
  const { auth, authStatus, openAuthModal, refreshAuth, referralBanner, clearReferralBanner } =
    useAuth();
  const [searchParams, setSearchParams] = useSearchParams();

  const initialSteamFromQuery = searchParams.get('steam32')?.trim() || '';
  const initialTemplateFromQuery = searchParams.get('template')?.trim() || '';
  const initialMatchFromQuery = searchParams.get('match_id')?.trim() || '';
  const initialBgmFromQuery = searchParams.get('bgm')?.trim() || '';
  const initialCalloutFromQuery = searchParams.get('callout')?.trim() || '';

  // 模板与定价（完全由后端 /api/templates 与 /api/billing/plans 驱动，零硬编码）
  const [templates, setTemplates] = useState<Template[]>([]);
  const [templatesLoaded, setTemplatesLoaded] = useState<boolean>(false);
  const [templateId, setTemplateId] = useState<string>(initialTemplateFromQuery);
  const [pricing, setPricing] = useState<PricingSummary | null>(null);
  const [billingPremiumIds, setBillingPremiumIds] = useState<string[]>([]);

  // Phase 4: 横竖屏双出
  const [dualExport, setDualExport] = useState<boolean>(false);
  const [secondaryTemplateId, setSecondaryTemplateId] = useState<string>('');

  // 全局渲染选项
  const [quality, setQuality] = useState<'social' | 'high'>('social');
  const [bgm, setBgm] = useState<string>(initialBgmFromQuery);
  const [customTag, setCustomTag] = useState<string>('');
  const [customTagWarning, setCustomTagWarning] = useState<string>('');
  const [removeWatermark, setRemoveWatermark] = useState<boolean>(false);
  const [showCallout, setShowCallout] = useState<boolean>(() => {
    if (initialCalloutFromQuery === '0' || initialCalloutFromQuery.toLowerCase() === 'false') {
      return false;
    }
    return true;
  });
  const userModifiedDraftRef = useRef<boolean>(false);
  const watermarkTouchedRef = useRef<boolean>(false);
  const defaultPresetAppliedRef = useRef<boolean>(false);

  // 移动端顶部摘要折叠态
  const [mobileQuickConfigOpen, setMobileQuickConfigOpen] = useState<boolean>(false);

  // Phase 4: 创作者模板预设
  const [presets, setPresets] = useState<CreatorPreset[]>([]);
  const [maxPresets, setMaxPresets] = useState<number>(10);
  const [showPresetForm, setShowPresetForm] = useState<boolean>(false);
  const [presetName, setPresetName] = useState<string>('');
  const [presetIsDefault, setPresetIsDefault] = useState<boolean>(false);
  const [presetSaving, setPresetSaving] = useState<boolean>(false);

  // 近期战绩
  const [steamQuery, setSteamQuery] = useState<string>(
    () => initialSteamFromQuery || safeLocalStorageGet(STORAGE_STEAM_KEY),
  );
  const [currentQueriedSteam, setCurrentQueriedSteam] = useState<string>(
    () => initialSteamFromQuery || safeLocalStorageGet(STORAGE_STEAM_KEY),
  );
  const [matches, setMatches] = useState<RecentMatch[]>([]);
  const [playerName, setPlayerName] = useState<string>('');
  const [cacheStale, setCacheStale] = useState<boolean>(false);
  const [selectedMatchId, setSelectedMatchId] = useState<number | null>(null);
  const [matchesLoaded, setMatchesLoaded] = useState(false);
  const [matchesMsg, setMatchesMsg] = useState('');
  const [matchesError, setMatchesError] = useState(false);
  const [showEmptyActions, setShowEmptyActions] = useState(false);
  const [lookupLoading, setLookupLoading] = useState(false);
  const [refreshingPlayer, setRefreshingPlayer] = useState(false);
  const [submittingMatchId, setSubmittingMatchId] = useState<number | null>(null);
  const autoLookupDoneRef = useRef(false);

  // 选局方式：按玩家查近期战绩 | 指定比赛 ID（消除重复入口）
  const [matchInputMode, setMatchInputMode] = useState<'recent' | 'manual'>(
    initialMatchFromQuery ? 'manual' : 'recent',
  );
  const [manualMatch, setManualMatch] = useState(initialMatchFromQuery);
  const [manualSteam, setManualSteam] = useState<string>(
    () => initialSteamFromQuery || safeLocalStorageGet(STORAGE_STEAM_KEY),
  );
  const [force, setForce] = useState(false);
  const [clipDrafts, setClipDrafts] = useState<ClipDraft[]>([]);
  const [manualSubmitting, setManualSubmitting] = useState(false);
  const nextClipKeyRef = useRef(1);

  // 弹窗状态
  const [publishKitJob, setPublishKitJob] = useState<Job | null>(null);
  const [reRenderJob, setReRenderJob] = useState<Job | null>(null);

  const [templatePickerOpen, setTemplatePickerOpen] = useState(false);
  const [templatePreviewId, setTemplatePreviewId] = useState<string | undefined>(undefined);
  const [templatePickerTarget, setTemplatePickerTarget] = useState<'primary' | 'secondary'>(
    'primary',
  );
  const [bgmPickerOpen, setBgmPickerOpen] = useState(false);

  // Phase 4: 赛后自动监测未读提醒（监测配置已迁移至 /settings 设置页）
  const [watchAlerts, setWatchAlerts] = useState<WatchAlert[]>([]);

  // 最近任务与提示（严格分离 notice 与 pollError）
  const [jobs, setJobs] = useState<Job[]>([]);
  const [notice, setNotice] = useState('');
  const [noticeKind, setNoticeKind] = useState<'' | 'ok' | 'error'>('');
  const [noticeCode, setNoticeCode] = useState<string>('');
  const [noticeNeedCredits, setNoticeNeedCredits] = useState<number | null>(null);
  const [pollError, setPollError] = useState('');
  const prevJobStatusesRef = useRef<Map<string, string>>(new Map());

  const canAccessPersonalCreatorApis =
    authStatus === 'ready' && (!auth.auth_enabled || auth.authenticated);
  const isVipOrAdmin =
    authStatus === 'ready' &&
    auth.authenticated &&
    (auth.user?.role === 'admin' ||
      Boolean(auth.unlimited_credits) ||
      auth.subscription?.status === 'active');

  const premiumTemplateIds = useMemo(() => {
    const set = new Set<string>(billingPremiumIds);
    for (const tpl of templates) {
      if (tpl.is_premium || tpl.tier === 'pro') set.add(tpl.id);
    }
    return Array.from(set);
  }, [templates, billingPremiumIds]);

  const getTemplateExtraCredits = useCallback(
    (tpl: Template | undefined): number => {
      if (!tpl) return 0;
      if (typeof tpl.extra_credits === 'number') return tpl.extra_credits;
      if (tpl.is_premium || tpl.tier === 'pro' || billingPremiumIds.includes(tpl.id)) {
        return pricing?.premium_template_credits ?? 0;
      }
      return 0;
    },
    [billingPremiumIds, pricing],
  );

  // 捕获 ?src= 渠道来源（如 ?src=share）并写入 sessionStorage，提交任务时自动透传 X-DM-Source
  useEffect(() => {
    const src = (searchParams.get('src') || '').trim();
    if (src) {
      setTrafficSource(src);
    }
  }, [searchParams]);

  // 有效会员 / 管理员默认勾选去水印（用户未手动切换过且未被预设覆盖时）
  useEffect(() => {
    if (isVipOrAdmin && !watermarkTouchedRef.current && !defaultPresetAppliedRef.current) {
      setRemoveWatermark(true);
    }
  }, [isVipOrAdmin]);

  useEffect(() => {
    trackEvent({ event_name: 'page_view', source: 'web' });
  }, []);

  useEffect(() => {
    if (auth.user && auth.user.steam32_id > 0) {
      const s = String(auth.user.steam32_id);
      setSteamQuery((prev) => prev || s);
      setManualSteam((prev) => prev || s);
      setCurrentQueriedSteam((prev) => prev || s);
    }
  }, [auth.user]);

  useEffect(() => {
    let cancelled = false;
    listTemplates()
      .then((res) => {
        if (cancelled) return;
        const list = Array.isArray(res.templates) ? res.templates : [];
        setTemplates(list);
        setTemplatesLoaded(true);
        const defId = res.default_template_id || list[0]?.id || '';
        setTemplateId((prev) => (prev && list.some((t) => t.id === prev) ? prev : defId));
      })
      .catch(() => {
        if (!cancelled) {
          setTemplates([]);
          setTemplatesLoaded(true);
          showNotice('模板列表加载失败，请刷新页面重试', 'error');
        }
      });

    getBillingPlans()
      .then((res) => {
        if (!cancelled && res.pricing) {
          setPricing(res.pricing);
          if (Array.isArray(res.pricing.premium_template_ids)) {
            setBillingPremiumIds(res.pricing.premium_template_ids);
          }
        }
      })
      .catch(() => {
        // 依赖 /api/templates 返回的 is_premium / extra_credits
      });

    return () => {
      cancelled = true;
    };
  }, []);

  useEffect(() => {
    if (templates.length < 2) {
      setSecondaryTemplateId('');
      setDualExport(false);
      return;
    }
    setSecondaryTemplateId((prev) => {
      if (prev && prev !== templateId && templates.some((t) => t.id === prev)) {
        return prev;
      }
      return pickComplementaryTemplate(templateId, templates);
    });
  }, [templates, templateId]);

  const refreshCreatorMeta = useCallback(async () => {
    if (!canAccessPersonalCreatorApis) {
      setPresets([]);
      setWatchAlerts([]);
      return;
    }

    const [presetsRes, alertsRes] = await Promise.allSettled([
      listPresets(),
      listWatchAlerts('unread', 20),
    ]);

    if (presetsRes.status === 'fulfilled' && presetsRes.value) {
      setPresets(Array.isArray(presetsRes.value.items) ? presetsRes.value.items : []);
      if (typeof presetsRes.value.max_presets === 'number' && presetsRes.value.max_presets > 0) {
        setMaxPresets(presetsRes.value.max_presets);
      }
    }

    if (alertsRes.status === 'fulfilled' && alertsRes.value) {
      setWatchAlerts(Array.isArray(alertsRes.value.items) ? alertsRes.value.items : []);
    }
  }, [canAccessPersonalCreatorApis]);

  useEffect(() => {
    void refreshCreatorMeta();
  }, [refreshCreatorMeta, auth.subscription?.status]);

  // 默认预设（★）自动生效：无 URL ?template=/?bgm=/?callout= 覆盖且用户尚未手改配置时自动应用
  useEffect(() => {
    if (
      !templatesLoaded ||
      presets.length === 0 ||
      defaultPresetAppliedRef.current ||
      Boolean(initialTemplateFromQuery || initialBgmFromQuery || initialCalloutFromQuery) ||
      userModifiedDraftRef.current
    ) {
      return;
    }
    const defPreset = presets.find((p) => p.is_default);
    if (!defPreset) return;
    defaultPresetAppliedRef.current = true;
    const validIds = (defPreset.template_ids || []).filter((id) =>
      templates.some((t) => t.id === id),
    );
    if (validIds.length >= 2) {
      setTemplateId(validIds[0]);
      setSecondaryTemplateId(validIds[1]);
      setDualExport(true);
    } else if (validIds.length === 1) {
      setTemplateId(validIds[0]);
      setDualExport(false);
    }
    if (defPreset.quality === 'social' || defPreset.quality === 'high') {
      setQuality(defPreset.quality);
    }
    setBgm(typeof defPreset.bgm === 'string' ? defPreset.bgm : '');
    if (typeof defPreset.watermark === 'boolean') {
      setRemoveWatermark(defPreset.watermark === false);
    } else if (isVipOrAdmin) {
      setRemoveWatermark(true);
    }
    if (typeof defPreset.show_callout === 'boolean') {
      setShowCallout(defPreset.show_callout);
    }
    setCustomTag(defPreset.custom_tag || '');
  }, [templatesLoaded, presets, templates, initialTemplateFromQuery, isVipOrAdmin]);

  const parsedCustomClipsForEstimate = useMemo<CustomClipReq[]>(() => {
    const out: CustomClipReq[] = [];
    for (const row of clipDrafts) {
      const s = parseTimeSec(row.start);
      const e = parseTimeSec(row.end);
      if (
        s !== null &&
        e !== null &&
        Number.isFinite(s) &&
        Number.isFinite(e) &&
        s >= 0 &&
        e > s &&
        e - s <= 120
      ) {
        out.push({ start_sec: s, end_sec: e, label: row.label.trim() || undefined });
      }
    }
    return out;
  }, [clipDrafts]);

  const activeTemplateIds = useMemo(() => {
    if (dualExport && secondaryTemplateId && secondaryTemplateId !== templateId) {
      return [templateId, secondaryTemplateId];
    }
    return [templateId];
  }, [dualExport, templateId, secondaryTemplateId]);

  const { estimate, batchEstimate, estimateLoading, estimateError } = useStudioEstimate({
    authStatus,
    auth,
    matchInputMode,
    selectedMatchId,
    manualMatch,
    manualSteam,
    currentQueriedSteam,
    steamQuery,
    templateId,
    activeTemplateIds,
    force,
    quality,
    bgm,
    removeWatermark,
    showCallout,
    customTag,
    parsedCustomClipsForEstimate,
  });

  const showNotice = useCallback(
    (msg: string, kind: '' | 'ok' | 'error' = '', code = '', needCredits: number | null = null) => {
      setNotice(msg);
      setNoticeKind(kind);
      setNoticeCode(code);
      setNoticeNeedCredits(needCredits);
    },
    [],
  );

  const fetchJobsList = useCallback(async () => {
    try {
      const data = await listJobs(10);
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
    }
  }, [refreshAuth]);

  useEffect(() => {
    void fetchJobsList();
  }, [fetchJobsList, auth.authenticated]);

  const hasActiveJobs = useMemo(
    () => jobs.some((j) => ACTIVE_JOB_STATUSES.has(j.status)),
    [jobs],
  );

  useEffect(() => {
    if (!hasActiveJobs && !pollError) return;
    const timer = window.setInterval(() => {
      void fetchJobsList();
    }, 2000);
    return () => window.clearInterval(timer);
  }, [hasActiveJobs, pollError, fetchJobsList]);

  const selectedTemplate = useMemo(
    () => templates.find((t) => t.id === templateId) || templates[0] || LOADING_TEMPLATE_PLACEHOLDER,
    [templates, templateId],
  );

  const handleLookupMatches = useCallback(
    async (rawSteam: string) => {
      const clean = rawSteam.trim();
      const steam32 = Number(clean);
      if (!clean || !Number.isInteger(steam32) || steam32 <= 0) {
        setMatchesMsg('请输入有效的数字好友代码（Steam32 ID），例如 172287252。');
        setMatchesError(true);
        setMatchesLoaded(false);
        return;
      }

      safeLocalStorageSet(STORAGE_STEAM_KEY, clean);
      setCurrentQueriedSteam(clean);
      setManualSteam((prev) => prev.trim() || clean);
      setSelectedMatchId(null);
      setSearchParams(
        (prev) => {
          const next = new URLSearchParams(prev);
          next.set('steam32', clean);
          return next;
        },
        { replace: true },
      );

      setLookupLoading(true);
      setShowEmptyActions(false);
      setMatchesError(false);
      setPlayerName('');
      setCacheStale(false);
      setMatchesMsg('正在拉取近期 20 场常规战绩（天梯/普通/快速等）…');

      try {
        const res = await getRecentMatches(steam32);
        setMatches(res.matches);
        setPlayerName(res.playerName || '');
        setCacheStale(Boolean(res.cacheStale));
        setMatchesLoaded(true);
        trackEvent({
          event_name: 'recent_lookup',
          source: 'web',
          meta: { match_count: res.matches.length },
        });

        if (res.matches.length === 0) {
          if (res.historyUnavailable) {
            const who = res.playerName ? `「${res.playerName}」` : String(steam32);
            setMatchesMsg(
              `已找到玩家 ${who}，但 OpenDota 暂未获取到公开对局记录。请在 Dota 2「设置 → 社交」开启“公开比赛数据”后点击刷新同步，或切换至「指定比赛 ID」直接生成。`,
            );
          } else {
            setMatchesMsg(
              '未查到近期对局：请确认好友代码正确并已开启“公开比赛数据”，或点击下方同步战绩重试。',
            );
          }
          setShowEmptyActions(true);
        } else {
          setShowEmptyActions(false);
          const who = res.playerName ? `玩家「${res.playerName}」` : `玩家 #${steam32}`;
          setMatchesMsg(`已加载 ${who} 最近 ${res.matches.length} 场对局，点一下即可出片`);
        }
      } catch (e) {
        setMatches([]);
        setPlayerName('');
        setCacheStale(false);
        setMatchesLoaded(false);
        setShowEmptyActions(false);
        setMatchesError(true);
        setMatchesMsg(`查询战绩失败：${e instanceof Error ? e.message : '未知错误'}`);
      } finally {
        setLookupLoading(false);
      }
    },
    [setSearchParams],
  );

  useEffect(() => {
    if (autoLookupDoneRef.current) return;
    const autorun = searchParams.get('autorun');
    const steamParam = searchParams.get('steam32')?.trim() || '';
    if (autorun === '1' && steamParam) {
      autoLookupDoneRef.current = true;
      setSteamQuery(steamParam);
      void handleLookupMatches(steamParam);
      const next = new URLSearchParams(searchParams);
      next.delete('autorun');
      setSearchParams(next, { replace: true });
    }
  }, [searchParams, setSearchParams, handleLookupMatches]);

  const handleRefreshPlayer = async () => {
    const clean = (currentQueriedSteam || steamQuery).trim();
    const steam32 = Number(clean);
    if (!clean || !Number.isInteger(steam32) || steam32 <= 0) return;

    setRefreshingPlayer(true);
    try {
      await refreshPlayer(steam32);
      setMatchesError(false);
      setMatchesMsg('已向 OpenDota 提交同步请求，3 秒后自动重查…');
      window.setTimeout(() => {
        void handleLookupMatches(clean);
      }, 3000);
    } catch (e) {
      setMatchesError(true);
      setMatchesMsg(`触发同步失败：${e instanceof Error ? e.message : '未知错误'}`);
    } finally {
      setRefreshingPlayer(false);
    }
  };

  const handleJobSubmitError = (prefix: string, err: unknown) => {
    if (err instanceof ApiError) {
      if (err.code === 'CONTENT_UNSAFE') {
        const detail = err.message || '自定义角标包含违规内容，请修改后重试';
        setCustomTagWarning(detail);
        showNotice(
          `${prefix}自定义角标内容安全审核未通过：${detail}（请修改或清空自定义角标后重试）`,
          'error',
          err.code,
        );
        return;
      }
      if (err.code === 'FEATURE_REQUIRES_LOGIN' || err.code === 'GUEST_QUOTA_EXCEEDED') {
        showNotice(`${prefix}${err.message}（请登录后继续）`, 'error', err.code);
        return;
      }
      if (err.code === 'INSUFFICIENT_CREDITS') {
        const need =
          err.requiredCredits != null && err.availableCredits != null
            ? Math.max(1, err.requiredCredits - err.availableCredits)
            : null;
        const detail =
          err.requiredCredits != null && err.availableCredits != null
            ? `（需 ${err.requiredCredits} 积分，当前可用 ${err.availableCredits} 积分）`
            : '';
        showNotice(`${prefix}${err.message}${detail}`, 'error', err.code, need);
        return;
      }
      if (err.code === 'SUBSCRIPTION_REQUIRED') {
        showNotice(`${prefix}${err.message || '该功能为创作者月卡/季卡专属权益'}`, 'error', err.code);
        return;
      }
      if (err.retryAfterSec && !err.message.includes(String(err.retryAfterSec))) {
        showNotice(`${prefix}${err.message}（约 ${err.retryAfterSec} 秒后重试）`, 'error', err.code);
        return;
      }
    }
    showNotice(`${prefix}${err instanceof Error ? err.message : '未知错误'}`, 'error');
  };

  const submitSingleOrBatch = async (params: {
    matchId: number;
    steam32Id: number;
    customClips?: CustomClipReq[];
    clipSource?: 'custom' | 'preview' | '';
    isManual?: boolean;
  }) => {
    const trimmedTag = Array.from(customTag.trim()).slice(0, 32).join('');
    const common = {
      match_id: params.matchId,
      steam32_id: params.steam32Id,
      force,
      quality,
      bgm,
      watermark: removeWatermark ? false : undefined,
      show_callout: showCallout,
      custom_tag: trimmedTag || undefined,
      custom_clips:
        params.customClips && params.customClips.length > 0 ? params.customClips : undefined,
      clip_source: params.clipSource || undefined,
    };

    if (activeTemplateIds.length >= 2) {
      const res = await createBatchJobs({
        ...common,
        template_ids: activeTemplateIds,
      });
      const reusedCount = res.jobs.filter((j) => j.reused).length;
      const newCount = res.jobs.length - reusedCount;
      const costInfo = res.total_cost_credits > 0 ? ` · 共 ${res.total_cost_credits} 积分` : '';
      if (newCount === 0) {
        showNotice(`横竖屏双出已全部复用现有成片（${res.jobs.length} 套）`, '');
      } else {
        showNotice(
          `已提交横竖屏双出批次 ${res.batch_id || ''}（新建 ${newCount} 套${reusedCount > 0 ? `，复用 ${reusedCount} 套` : ''}${costInfo}）`,
          'ok',
        );
      }
    } else {
      const res = await createJob({
        ...common,
        template_id: templateId,
      });

      if (res.reused) {
        if (params.isManual) {
          showNotice(
            `已复用相同任务 ${res.job_id}（${statusText(res.status)}），勾选「强制重录」可重新生成`,
            '',
          );
        } else {
          showNotice(
            `已复用同参数任务 ${res.job_id}（${statusText(res.status)}），如需重录可在高级选项勾选「强制重录」`,
            '',
          );
        }
      } else if (params.isManual) {
        showNotice(
          `已提交任务 ${res.job_id}${params.customClips?.length ? `（含 ${params.customClips.length} 条自定义片段）` : ''}`,
          'ok',
        );
      } else {
        const costInfo = res.cost_credits ? ` · 已冻结 ${res.cost_credits} 积分` : '';
        showNotice(
          `已提交高光任务 ${res.job_id}（比赛 #${params.matchId}${costInfo}）`,
          'ok',
        );
      }
    }

    await Promise.all([fetchJobsList(), refreshAuth(), refreshCreatorMeta()]);
  };

  const handleOneClickMatch = async (matchId: number, steam32: number) => {
    setSelectedMatchId(matchId);
    setSubmittingMatchId(matchId);
    setCustomTagWarning('');
    try {
      await submitSingleOrBatch({ matchId, steam32Id: steam32 });
    } catch (e) {
      handleJobSubmitError('一键生成提交失败：', e);
    } finally {
      setSubmittingMatchId(null);
    }
  };

  const {
    previewTarget,
    previewData,
    previewLoading,
    previewStatus,
    previewError,
    previewSubmitError,
    previewSubmitting,
    openHighlightPreview,
    closePreview,
    clearSubmitError,
    handleSubmitFromPreview,
  } = useStudioPreview({
    onSubmitClips: submitSingleOrBatch,
    onCustomTagWarning: setCustomTagWarning,
  });

  const handleApplyPreset = (preset: CreatorPreset) => {
    userModifiedDraftRef.current = true;
    watermarkTouchedRef.current = true;
    defaultPresetAppliedRef.current = true;
    const validIds = (preset.template_ids || []).filter((id) =>
      templates.some((t) => t.id === id),
    );
    if (validIds.length >= 2) {
      setTemplateId(validIds[0]);
      setSecondaryTemplateId(validIds[1]);
      setDualExport(true);
    } else if (validIds.length === 1) {
      setTemplateId(validIds[0]);
      setDualExport(false);
    }
    if (preset.quality === 'social' || preset.quality === 'high') {
      setQuality(preset.quality);
    }
    setBgm(typeof preset.bgm === 'string' ? preset.bgm : '');
    setRemoveWatermark(preset.watermark === false);
    setShowCallout(typeof preset.show_callout === 'boolean' ? preset.show_callout : true);
    setCustomTag(preset.custom_tag || '');
    setCustomTagWarning('');
    showNotice(`已应用预设「${preset.name}」`, 'ok');
  };

  const handleSavePreset = async (ev: React.FormEvent) => {
    ev.preventDefault();
    const trimmedName = presetName.trim();
    if (!trimmedName) {
      showNotice('请填写预设名称（1–32 字）', 'error');
      return;
    }
    setPresetSaving(true);
    setCustomTagWarning('');
    try {
      const trimmedTag = Array.from(customTag.trim()).slice(0, 32).join('');
      const created = await createPreset({
        name: trimmedName,
        template_ids: activeTemplateIds,
        quality,
        bgm,
        watermark: removeWatermark ? false : null,
        show_callout: showCallout,
        custom_tag: trimmedTag,
        is_default: presetIsDefault,
      });
      setPresets((prev) => {
        const next = created.is_default
          ? prev.map((p) => ({ ...p, is_default: false }))
          : [...prev];
        return [created, ...next];
      });
      setPresetName('');
      setPresetIsDefault(false);
      setShowPresetForm(false);
      showNotice(`已保存创作者预设「${created.name}」`, 'ok');
    } catch (e) {
      if (e instanceof ApiError && e.code === 'PRESET_LIMIT_EXCEEDED') {
        showNotice(`预设数量已达上限（最多 ${maxPresets} 套），请先删除旧预设再保存`, 'error');
      } else {
        handleJobSubmitError('保存预设失败：', e);
      }
    } finally {
      setPresetSaving(false);
    }
  };

  const handleDeletePreset = async (preset: CreatorPreset) => {
    try {
      await deletePreset(preset.preset_id);
      setPresets((prev) => prev.filter((p) => p.preset_id !== preset.preset_id));
      showNotice(`已删除预设「${preset.name}」`, 'ok');
    } catch (e) {
      showNotice(`删除预设失败：${e instanceof Error ? e.message : '未知错误'}`, 'error');
    }
  };

  const handleDismissAlert = async (alertId: number) => {
    try {
      await dismissWatchAlert(alertId);
      setWatchAlerts((prev) => prev.filter((a) => a.alert_id !== alertId));
      showNotice('已忽略该条赛后高光提醒', '');
    } catch (e) {
      showNotice(`忽略提醒失败：${e instanceof Error ? e.message : '未知错误'}`, 'error');
    }
  };

  const addClipDraft = () => {
    if (clipDrafts.length >= 4) return;
    const key = nextClipKeyRef.current++;
    setClipDrafts((prev) => [...prev, { key, start: '', end: '', label: '' }]);
  };

  const updateClipDraft = (key: number, field: 'start' | 'end' | 'label', value: string) => {
    setClipDrafts((prev) =>
      prev.map((item) => (item.key === key ? { ...item, [field]: value } : item)),
    );
  };

  const removeClipDraft = (key: number) => {
    setClipDrafts((prev) => prev.filter((item) => item.key !== key));
  };

  const collectCustomClips = (): CustomClipReq[] => {
    const clips: CustomClipReq[] = [];
    for (let i = 0; i < clipDrafts.length; i++) {
      const row = clipDrafts[i];
      const sRaw = row.start.trim();
      const eRaw = row.end.trim();
      const label = row.label.trim();
      if (!sRaw && !eRaw && !label) continue;

      const startSec = parseTimeSec(sRaw);
      const endSec = parseTimeSec(eRaw);
      if (
        startSec === null ||
        endSec === null ||
        !Number.isFinite(startSec) ||
        !Number.isFinite(endSec)
      ) {
        throw new Error(`第 ${i + 1} 条自定义时间格式无效，请按「分:秒」填写（如 28:30）`);
      }
      if (startSec < 0 || endSec <= startSec) {
        throw new Error(`第 ${i + 1} 条结束时间必须大于开始时间`);
      }
      if (endSec - startSec > 120) {
        throw new Error(`第 ${i + 1} 条单段时长不能超过 120 秒`);
      }
      clips.push({
        start_sec: startSec,
        end_sec: endSec,
        label: label || `自定义高光 #${clips.length + 1}`,
      });
    }
    return clips;
  };

  const handleManualPreview = () => {
    const matchID = Number(manualMatch.trim());
    const steamStr = manualSteam.trim() || steamQuery.trim();
    const steam32 = Number(steamStr);
    if (!Number.isInteger(matchID) || matchID <= 0) {
      showNotice('请填写有效的比赛 ID（match_id）后再预览高光', 'error');
      return;
    }
    if (!Number.isInteger(steam32) || steam32 <= 0) {
      showNotice('请填写有效的玩家好友代码（steam32_id）后再预览高光', 'error');
      return;
    }
    void openHighlightPreview(matchID, steam32, false);
  };

  const handleManualSubmit = async (ev: React.FormEvent) => {
    ev.preventDefault();
    const matchID = Number(manualMatch.trim());
    const steamStr = manualSteam.trim() || steamQuery.trim();
    const steam32 = Number(steamStr);

    if (!Number.isInteger(matchID) || matchID <= 0) {
      showNotice('请填写有效的比赛 ID（match_id）', 'error');
      return;
    }
    if (!Number.isInteger(steam32) || steam32 <= 0) {
      showNotice('请填写有效的玩家好友代码（steam32_id）', 'error');
      return;
    }

    let customClips: CustomClipReq[] = [];
    try {
      customClips = collectCustomClips();
    } catch (e) {
      showNotice(e instanceof Error ? e.message : '自定义片段参数无效', 'error');
      return;
    }

    safeLocalStorageSet(STORAGE_STEAM_KEY, steamStr);
    if (!steamQuery.trim()) setSteamQuery(steamStr);

    setManualSubmitting(true);
    setCustomTagWarning('');
    try {
      await submitSingleOrBatch({
        matchId: matchID,
        steam32Id: steam32,
        customClips,
        clipSource: customClips.length > 0 ? 'custom' : undefined,
        isManual: true,
      });
    } catch (e) {
      handleJobSubmitError('提交失败：', e);
    } finally {
      setManualSubmitting(false);
    }
  };

  const handleDeleteJob = async (job: Job) => {
    try {
      await deleteJob(job.job_id);
      showNotice(`已彻底删除任务 ${job.job_id} 及关联成片文件（不可恢复）`, 'ok');
      await Promise.all([fetchJobsList(), refreshAuth()]);
    } catch (e) {
      showNotice(`删除失败：${e instanceof Error ? e.message : '未知错误'}`, 'error');
      await fetchJobsList();
    }
  };

  const handleCancelJob = async (job: Job) => {
    try {
      const res = await cancelJob(job.job_id);
      showNotice(
        res.refunded
          ? `已主动终止任务 ${job.job_id}，消耗的积分/配额已全额退还`
          : `已主动终止任务 ${job.job_id}（未计入消耗）`,
        'ok',
      );
      await Promise.all([fetchJobsList(), refreshAuth()]);
    } catch (e) {
      showNotice(`终止任务失败：${e instanceof Error ? e.message : '未知错误'}`, 'error');
      await fetchJobsList();
    }
  };

  const handleReRenderJob = async (job: Job, targetTemplateId: string) => {
    setCustomTagWarning('');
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
    await Promise.all([fetchJobsList(), refreshAuth()]);
  };

  const handleRetryRenderJob = async (job: Job) => {
    setCustomTagWarning('');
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
      await Promise.all([fetchJobsList(), refreshAuth()]);
    } catch (e) {
      handleJobSubmitError('重新渲染提交失败：', e);
    }
  };

  const isGuestLocked = authStatus === 'ready' && auth.auth_enabled && !auth.authenticated;
  const secondaryOptions = useMemo(
    () => templates.filter((t) => t.id !== templateId),
    [templates, templateId],
  );
  const secondaryTemplate = useMemo(
    () =>
      secondaryOptions.find((t) => t.id === secondaryTemplateId) || secondaryOptions[0] || null,
    [secondaryOptions, secondaryTemplateId],
  );
  const isCrossAspectDual = Boolean(
    secondaryTemplate && secondaryTemplate.aspect !== selectedTemplate.aspect,
  );
  const dualModeLabel = isCrossAspectDual
    ? '横竖屏双出联剪（16:9 + 9:16）'
    : '双模板联剪（同比例双风格）';
  const activeCount = useMemo(
    () => jobs.filter((j) => ACTIVE_JOB_STATUSES.has(j.status)).length,
    [jobs],
  );
  const primaryExtraCredits = getTemplateExtraCredits(selectedTemplate);
  const secondaryExtraCredits = getTemplateExtraCredits(secondaryTemplate || undefined);
  const previewModeSummary =
    activeTemplateIds.length >= 2 && secondaryTemplate
      ? `当前模式：${isCrossAspectDual ? '横竖屏双出' : '双模板联剪'}（${selectedTemplate.name} + ${secondaryTemplate.name}）`
      : `当前模式：单模板出片（${selectedTemplate.name}）`;

  return (
    <div className="dm-shell-bg">
      <main className="page-main">
        {/* 顶部极简标题栏 */}
        <div className="mb-5 flex flex-wrap items-center justify-between gap-3">
          <div>
            <h1 className="m-0 text-2xl font-black tracking-tight text-white">高光创作台</h1>
            <p className="mt-1 mb-0 text-xs text-white/55">
              查战绩选对局 → 右侧选风格 &amp; 试听 BGM → 点一下即出大片
            </p>
          </div>

          <div className="flex items-center gap-2">
            {activeCount > 0 && (
              <Link
                to="/jobs"
                className="inline-flex items-center gap-1.5 rounded-full border border-[#f0b849]/35 bg-[#f0b849]/12 px-3 py-1.5 text-xs font-bold text-[#f0b849] no-underline"
              >
                <span className="h-2 w-2 rounded-full bg-[#f0b849] dm-rec-blink" />
                {activeCount} 个任务执行中
              </Link>
            )}
            <Link to="/jobs" className="btn secondary sm">
              <Film className="h-3.5 w-3.5" />
              成片库 ({jobs.length})
            </Link>
          </div>
        </div>

        {/* 邀请横幅 & 通知条 */}
        {referralBanner && (
          <div className="notice ok">
            <span>{referralBanner}</span>
            <button type="button" className="dm-btn secondary sm" onClick={clearReferralBanner}>
              知道了
            </button>
          </div>
        )}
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
            <div className="flex shrink-0 items-center gap-2">
              {(noticeCode === 'INSUFFICIENT_CREDITS' ||
                noticeCode === 'SUBSCRIPTION_REQUIRED') && (
                <Link
                  to={buildBillingHref({ from: 'studio', need: noticeNeedCredits })}
                  className="btn gold sm"
                  data-testid="notice-topup-cta"
                >
                  去充值
                </Link>
              )}
              {(noticeCode === 'FEATURE_REQUIRES_LOGIN' ||
                noticeCode === 'GUEST_QUOTA_EXCEEDED') && (
                <button
                  type="button"
                  className="dm-btn sm"
                  data-testid="notice-login-cta"
                  onClick={() => openAuthModal('login')}
                >
                  立即登录
                </button>
              )}
              <button
                type="button"
                className="dm-btn secondary sm"
                onClick={() => {
                  setNotice('');
                  setNoticeCode('');
                  setNoticeNeedCredits(null);
                }}
              >
                关闭
              </button>
            </div>
          </div>
        )}

        {/* ==================== STEP 1: 单一清晰的对局选择区（双 Tab 零重复） ==================== */}
        <StudioMatchInputSection
          matchInputMode={matchInputMode}
          setMatchInputMode={setMatchInputMode}
          steamQuery={steamQuery}
          setSteamQuery={setSteamQuery}
          currentQueriedSteam={currentQueriedSteam}
          lookupLoading={lookupLoading}
          matchesMsg={matchesMsg}
          matchesError={matchesError}
          showEmptyActions={showEmptyActions}
          refreshingPlayer={refreshingPlayer}
          onLookupMatches={(steam) => void handleLookupMatches(steam)}
          onRefreshPlayer={() => void handleRefreshPlayer()}
          manualMatch={manualMatch}
          setManualMatch={setManualMatch}
          manualSteam={manualSteam}
          setManualSteam={setManualSteam}
          manualSubmitting={manualSubmitting}
          dualExport={dualExport}
          isGuestLocked={isGuestLocked}
          isVipOrAdmin={isVipOrAdmin}
          pricing={pricing}
          clipDrafts={clipDrafts}
          onAddClipDraft={addClipDraft}
          onUpdateClipDraft={updateClipDraft}
          onRemoveClipDraft={removeClipDraft}
          onManualPreview={handleManualPreview}
          onManualSubmit={(e) => void handleManualSubmit(e)}
        />

        {/* 赛后自动监测未读提醒 + 移动端制片参数快捷摘要 */}
        <StudioWatchAndMobileBanners
          watchAlerts={watchAlerts}
          submittingMatchId={submittingMatchId}
          dualExport={dualExport}
          onOpenPreview={(matchId, steam32Id) => void openHighlightPreview(matchId, steam32Id)}
          onOneClickMatch={(matchId, steam32Id) => void handleOneClickMatch(matchId, steam32Id)}
          onDismissAlert={(alertId) => void handleDismissAlert(alertId)}
          selectedTemplate={selectedTemplate}
          secondaryTemplate={secondaryTemplate || undefined}
          isCrossAspectDual={isCrossAspectDual}
          quality={quality}
          bgm={bgm}
          auth={auth}
          authStatus={authStatus}
          activeTemplateIds={activeTemplateIds}
          batchEstimate={batchEstimate}
          estimate={estimate}
          mobileQuickConfigOpen={mobileQuickConfigOpen}
          onToggleMobileQuickConfig={() => setMobileQuickConfigOpen((v) => !v)}
          onOpenPrimaryTemplatePicker={() => {
            setTemplatePickerTarget('primary');
            setTemplatePreviewId(undefined);
            setTemplatePickerOpen(true);
          }}
          onOpenBgmPicker={() => setBgmPickerOpen(true)}
          templatesCount={templates.length}
          onToggleDualExport={() => {
            userModifiedDraftRef.current = true;
            setDualExport((v) => !v);
          }}
          onToggleQuality={() => {
            userModifiedDraftRef.current = true;
            setQuality((q) => (q === 'high' ? 'social' : 'high'));
          }}
        />

        {/* ==================== STEP 2 & 3: 黄金双栏核心创作区 ==================== */}
        <div className="grid grid-cols-1 items-start gap-6 lg:grid-cols-[minmax(0,1.35fr)_390px]">
          <StudioLeftWorkspace
            matchesLoaded={matchesLoaded}
            matches={matches}
            playerName={playerName}
            cacheStale={cacheStale}
            refreshingPlayer={refreshingPlayer}
            selectedMatchId={selectedMatchId}
            submittingMatchId={submittingMatchId}
            currentQueriedSteam={currentQueriedSteam}
            steamQuery={steamQuery}
            dualExport={dualExport}
            onSelectMatch={setSelectedMatchId}
            onRefreshPlayer={() => void handleRefreshPlayer()}
            onOpenPreview={(matchId, steam32Id) => void openHighlightPreview(matchId, steam32Id)}
            onOneClickMatch={(matchId, steam32Id) => void handleOneClickMatch(matchId, steam32Id)}
            jobs={jobs}
            templates={templates}
            onDeleteJob={handleDeleteJob}
            onCancelJob={handleCancelJob}
            onOpenReRender={(item) => setReRenderJob(item)}
            onRetryRenderJob={handleRetryRenderJob}
            onOpenPublishKit={(item) => setPublishKitJob(item)}
            onNotify={showNotice}
          />

          <StudioConfigSidebar
            templates={templates}
            templateId={templateId}
            selectedTemplate={selectedTemplate}
            secondaryTemplate={secondaryTemplate || undefined}
            secondaryTemplateId={secondaryTemplateId}
            secondaryOptions={secondaryOptions}
            premiumTemplateIds={premiumTemplateIds}
            primaryExtraCredits={primaryExtraCredits}
            secondaryExtraCredits={secondaryExtraCredits}
            getTemplateExtraCredits={getTemplateExtraCredits}
            onSelectTemplateId={(id) => {
              userModifiedDraftRef.current = true;
              setTemplateId(id);
            }}
            onSelectSecondaryTemplateId={(id) => {
              userModifiedDraftRef.current = true;
              setSecondaryTemplateId(id);
            }}
            onOpenTemplatePicker={(target, previewId) => {
              setTemplatePickerTarget(target);
              setTemplatePreviewId(previewId);
              setTemplatePickerOpen(true);
            }}
            bgm={bgm}
            onChangeBgm={(nextBgm) => {
              userModifiedDraftRef.current = true;
              setBgm(nextBgm);
            }}
            bgmPickerOpen={bgmPickerOpen}
            onBgmPickerOpenChange={setBgmPickerOpen}
            dualExport={dualExport}
            dualModeLabel={dualModeLabel}
            isCrossAspectDual={isCrossAspectDual}
            onToggleDualExport={(next) => {
              userModifiedDraftRef.current = true;
              setDualExport(next);
            }}
            quality={quality}
            onChangeQuality={(q) => {
              userModifiedDraftRef.current = true;
              setQuality(q);
            }}
            customTag={customTag}
            customTagWarning={customTagWarning}
            onChangeCustomTag={(v) => {
              userModifiedDraftRef.current = true;
              setCustomTag(v);
              if (customTagWarning) setCustomTagWarning('');
            }}
            removeWatermark={removeWatermark}
            onToggleRemoveWatermark={(next) => {
              userModifiedDraftRef.current = true;
              watermarkTouchedRef.current = true;
              setRemoveWatermark(next);
            }}
            showCallout={showCallout}
            onToggleShowCallout={(next) => {
              userModifiedDraftRef.current = true;
              setShowCallout(next);
            }}
            force={force}
            onToggleForce={setForce}
            isGuestLocked={isGuestLocked}
            isVipOrAdmin={isVipOrAdmin}
            pricing={pricing}
            canAccessPersonalCreatorApis={canAccessPersonalCreatorApis}
            presets={presets}
            maxPresets={maxPresets}
            showPresetForm={showPresetForm}
            onTogglePresetForm={() => setShowPresetForm((v) => !v)}
            presetName={presetName}
            onChangePresetName={setPresetName}
            presetIsDefault={presetIsDefault}
            onTogglePresetIsDefault={setPresetIsDefault}
            presetSaving={presetSaving}
            onApplyPreset={handleApplyPreset}
            onDeletePreset={(item) => void handleDeletePreset(item)}
            onSavePreset={(e) => void handleSavePreset(e)}
            activeTemplateIds={activeTemplateIds}
            auth={auth}
            authStatus={authStatus}
            estimate={estimate}
            batchEstimate={batchEstimate}
            estimateLoading={estimateLoading}
            estimateError={estimateError}
            onOpenLogin={() => openAuthModal('login')}
          />
        </div>

        {/* 弹窗 1：按需模板选择与样片预览 */}
        <TemplatePicker
          open={templatePickerOpen}
          templates={templatePickerTarget === 'secondary' ? secondaryOptions : templates}
          selectedId={templatePickerTarget === 'secondary' ? secondaryTemplateId : templateId}
          premiumTemplateIds={premiumTemplateIds}
          recommendations={(() => {
            const activeMatchId =
              matchInputMode === 'manual' ? Number(manualMatch.trim()) : Number(selectedMatchId || 0);
            if (!previewData || !activeMatchId || previewData.match_id !== activeMatchId) {
              return undefined;
            }
            return previewData.recommended_templates;
          })()}
          initialPreviewId={templatePreviewId}
          preferredAspect={
            templatePickerTarget === 'secondary'
              ? selectedTemplate.aspect === '16:9'
                ? '9:16'
                : selectedTemplate.aspect === '9:16'
                  ? '16:9'
                  : undefined
              : undefined
          }
          defaultPremiumCredits={pricing?.premium_template_credits ?? 0}
          title={templatePickerTarget === 'secondary' ? '选择双出副模板' : '选择视频包装模板'}
          onSelect={(tid) => {
            userModifiedDraftRef.current = true;
            if (templatePickerTarget === 'secondary') {
              setSecondaryTemplateId(tid);
              const tpl = templates.find((x) => x.id === tid);
              if (tpl) showNotice(`已切换双出副模板为：${tpl.name}`, 'ok');
            } else {
              setTemplateId(tid);
              const tpl = templates.find((x) => x.id === tid);
              if (tpl) showNotice(`已切换默认模板为：${tpl.name}`, 'ok');
            }
          }}
          onClose={() => setTemplatePickerOpen(false)}
        />

        {/* 弹窗 2：交互式高光预览选片 */}
        <HighlightPreviewModal
          open={Boolean(previewTarget)}
          matchId={previewTarget?.matchId || 0}
          steam32Id={previewTarget?.steam32Id || 0}
          preview={previewData}
          previewStatus={previewStatus}
          loading={previewLoading}
          error={previewError}
          submitError={previewSubmitError}
          dualExport={activeTemplateIds.length >= 2}
          modeSummary={previewModeSummary}
          submitting={previewSubmitting}
          onClose={closePreview}
          onRefresh={() => {
            if (previewTarget) {
              void openHighlightPreview(previewTarget.matchId, previewTarget.steam32Id, true);
            }
          }}
          onSubmitSelected={handleSubmitFromPreview}
          onClearSubmitError={clearSubmitError}
          onOpenLogin={() => {
            closePreview();
            openAuthModal('login');
          }}
          onManualFallback={() => {
            if (previewTarget) {
              setManualMatch(String(previewTarget.matchId));
              setManualSteam(String(previewTarget.steam32Id));
            }
            setMatchInputMode('manual');
            if (clipDrafts.length === 0) addClipDraft();
          }}
        />

        {/* 弹窗 3：换模板重剪二次确认 */}
        <ReRenderModal
          open={Boolean(reRenderJob)}
          job={reRenderJob}
          templates={templates}
          premiumTemplateIds={premiumTemplateIds}
          onClose={() => setReRenderJob(null)}
          onConfirm={handleReRenderJob}
        />

        {/* 弹窗 4：发布套件与剪映草稿 */}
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

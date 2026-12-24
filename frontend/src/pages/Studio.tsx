import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  ArrowRightLeft,
  Bell,
  ChevronDown,
  ChevronUp,
  Crown,
  Film,
  Hash,
  Layers,
  Play,
  Plus,
  RefreshCw,
  Search,
  SlidersHorizontal,
  Sparkles,
  Trash2,
} from 'lucide-react';
import { Link, useSearchParams } from 'react-router-dom';
import { trackEvent } from '../api/analytics';
import { estimateJobCost, getBillingPlans } from '../api/billing';
import { ApiError, setTrafficSource } from '../api/client';
import {
  createBatchJobs,
  createPreset,
  deletePreset,
  dismissWatchAlert,
  estimateBatchJobs,
  getPreviewStatus,
  listPresets,
  listWatchAlerts,
  previewMatch,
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
import { BgmPicker } from '../components/BgmPicker';
import { CostPreviewBar, QueueEstimateStrip } from '../components/CostPreviewBar';
import { HeroPortrait } from '../components/HeroPortrait';
import {
  HighlightPreviewModal,
  type PreviewSubmitError,
} from '../components/HighlightPreviewModal';
import { JobCard } from '../components/JobCard';
import { PublishKitModal } from '../components/PublishKitModal';
import { ReRenderModal } from '../components/ReRenderModal';
import { TemplatePicker } from '../components/TemplatePicker';
import { useAuth } from '../context/AuthContext';
import type {
  BatchEstimateResponse,
  CreatorPreset,
  CustomClipReq,
  Job,
  PolicyDecision,
  PreviewResponse,
  PreviewStatusResponse,
  PricingSummary,
  RecentMatch,
  Template,
  WatchAlert,
} from '../types/api';
import { cn } from '../utils/cn';
import {
  ACTIVE_JOB_STATUSES,
  BGM_TEXT,
  FALLBACK_TEMPLATE,
  QUALITY_TEXT,
  STORAGE_STEAM_KEY,
  buildBillingHref,
  fmtExactTime,
  formatMatchMode,
  fmtRelativeTime,
  fmtSec,
  isSafeURL,
  parseTimeSec,
  safeLocalStorageGet,
  safeLocalStorageSet,
  statusText,
  templateOptionLabel,
} from '../utils/format';

const TERMINAL_JOB_STATUSES = new Set(['done', 'failed', 'cancelled']);

interface ClipDraft {
  key: number;
  start: string;
  end: string;
  label: string;
}

function pickComplementaryTemplate(primaryId: string, list: Template[]): string {
  const primary = list.find((t) => t.id === primaryId);
  const diffAspect = list.find((t) => t.id !== primaryId && t.aspect !== primary?.aspect);
  if (diffAspect) return diffAspect.id;
  const anyOther = list.find((t) => t.id !== primaryId);
  return anyOther ? anyOther.id : '';
}

export function Studio() {
  const { auth, authStatus, openAuthModal, refreshAuth, referralBanner, clearReferralBanner } =
    useAuth();
  const [searchParams, setSearchParams] = useSearchParams();

  const initialSteamFromQuery = searchParams.get('steam32')?.trim() || '';
  const initialTemplateFromQuery = searchParams.get('template')?.trim() || '';
  const initialMatchFromQuery = searchParams.get('match_id')?.trim() || '';

  // 模板与定价
  const [templates, setTemplates] = useState<Template[]>([FALLBACK_TEMPLATE]);
  const [templatesLoaded, setTemplatesLoaded] = useState<boolean>(false);
  const [templateId, setTemplateId] = useState<string>(
    initialTemplateFromQuery || FALLBACK_TEMPLATE.id,
  );
  const [pricing, setPricing] = useState<PricingSummary | null>(null);
  const [planPremiumIds, setPlanPremiumIds] = useState<string[]>(['phonk-montage-9x16']);

  // Phase 4: 横竖屏双出
  const [dualExport, setDualExport] = useState<boolean>(false);
  const [secondaryTemplateId, setSecondaryTemplateId] = useState<string>('');

  // 全局渲染选项
  const [quality, setQuality] = useState<'social' | 'high'>('social');
  const [bgm, setBgm] = useState<string>('');
  const [customTag, setCustomTag] = useState<string>('');
  const [customTagWarning, setCustomTagWarning] = useState<string>('');
  const [removeWatermark, setRemoveWatermark] = useState<boolean>(false);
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

  // 计费实时预估（单任务 / 双出批量）
  const [estimate, setEstimate] = useState<PolicyDecision | null>(null);
  const [batchEstimate, setBatchEstimate] = useState<BatchEstimateResponse | null>(null);
  const [estimateLoading, setEstimateLoading] = useState(false);
  const [estimateError, setEstimateError] = useState('');
  const estimateSeqRef = useRef(0);

  // 弹窗状态
  const [previewTarget, setPreviewTarget] = useState<{ matchId: number; steam32Id: number } | null>(
    null,
  );
  const [previewData, setPreviewData] = useState<PreviewResponse | null>(null);
  const [previewStatus, setPreviewStatus] = useState<PreviewStatusResponse | null>(null);
  const [previewLoading, setPreviewLoading] = useState(false);
  const [previewError, setPreviewError] = useState('');
  const [previewSubmitting, setPreviewSubmitting] = useState(false);
  const [previewSubmitError, setPreviewSubmitError] = useState<PreviewSubmitError | null>(null);
  const previewAbortRef = useRef<AbortController | null>(null);

  const [publishKitJob, setPublishKitJob] = useState<Job | null>(null);
  const [reRenderJob, setReRenderJob] = useState<Job | null>(null);

  const [templatePickerOpen, setTemplatePickerOpen] = useState(false);
  const [templatePreviewId, setTemplatePreviewId] = useState<string | undefined>(undefined);
  const [templatePickerTarget, setTemplatePickerTarget] = useState<'primary' | 'secondary'>(
    'primary',
  );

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
    const set = new Set<string>(planPremiumIds);
    for (const tpl of templates) {
      if (tpl.is_premium) set.add(tpl.id);
    }
    return Array.from(set);
  }, [templates, planPremiumIds]);

  const getTemplateExtraCredits = useCallback(
    (tpl: Template | undefined): number => {
      if (!tpl) return 0;
      if (typeof tpl.extra_credits === 'number') return tpl.extra_credits;
      if (tpl.is_premium || planPremiumIds.includes(tpl.id)) {
        return pricing?.premium_template_credits ?? 0;
      }
      return 0;
    },
    [planPremiumIds, pricing],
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
        const list =
          Array.isArray(res.templates) && res.templates.length > 0
            ? res.templates
            : [FALLBACK_TEMPLATE];
        setTemplates(list);
        setTemplatesLoaded(true);
        const defId = res.default_template_id || list[0].id;
        setTemplateId((prev) => (list.some((t) => t.id === prev) ? prev : defId));
      })
      .catch(() => {
        if (!cancelled) {
          setTemplates([FALLBACK_TEMPLATE]);
          setTemplatesLoaded(true);
        }
      });

    getBillingPlans()
      .then((res) => {
        if (!cancelled && res.pricing) {
          setPricing(res.pricing);
          if (Array.isArray(res.pricing.premium_template_ids)) {
            setPlanPremiumIds(res.pricing.premium_template_ids);
          }
        }
      })
      .catch(() => {
        // 保留默认高级模板清单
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

  // 默认预设（★）自动生效：无 URL ?template= 覆盖且用户尚未手改配置时自动应用
  useEffect(() => {
    if (
      !templatesLoaded ||
      presets.length === 0 ||
      defaultPresetAppliedRef.current ||
      Boolean(initialTemplateFromQuery) ||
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

  useEffect(() => {
    if (authStatus !== 'ready') {
      return;
    }

    const reqSeq = ++estimateSeqRef.current;
    const controller = new AbortController();
    const isManualMode = matchInputMode === 'manual';
    const rawMatchNum = isManualMode ? Number(manualMatch.trim()) : Number(selectedMatchId || 0);
    const effectiveMatchId =
      Number.isInteger(rawMatchNum) && rawMatchNum > 0 ? rawMatchNum : undefined;
    const rawSteamNum = Number(
      (isManualMode ? manualSteam || steamQuery : currentQueriedSteam || steamQuery).trim(),
    );
    const effectiveSteamId =
      Number.isInteger(rawSteamNum) && rawSteamNum > 0 ? rawSteamNum : undefined;
    const trimmedTag = Array.from(customTag.trim()).slice(0, 32).join('');
    // 作用域隔离：recent 模式下估价绝不携带 manual Tab 的 clipDrafts
    const scopedCustomClips =
      isManualMode && parsedCustomClipsForEstimate.length > 0
        ? parsedCustomClipsForEstimate
        : undefined;

    setEstimateLoading(true);
    setEstimateError('');

    const timer = window.setTimeout(() => {
      if (activeTemplateIds.length >= 2) {
        setEstimate(null);
        estimateBatchJobs(
          {
            match_id: effectiveMatchId,
            steam32_id: effectiveSteamId,
            template_ids: activeTemplateIds,
            force: force || undefined,
            quality,
            bgm,
            watermark: removeWatermark ? false : undefined,
            custom_tag: trimmedTag || undefined,
            custom_clips: scopedCustomClips,
          },
          controller.signal,
        )
          .then((res) => {
            if (reqSeq !== estimateSeqRef.current) return;
            setBatchEstimate(res);
          })
          .catch((e) => {
            if (reqSeq !== estimateSeqRef.current) return;
            if (e instanceof Error && e.name === 'AbortError') return;
            setEstimateError(e instanceof Error ? e.message : '批量计费预估失败');
          })
          .finally(() => {
            if (reqSeq === estimateSeqRef.current && !controller.signal.aborted) {
              setEstimateLoading(false);
            }
          });
      } else {
        setBatchEstimate(null);
        estimateJobCost(
          {
            match_id: effectiveMatchId,
            steam32_id: effectiveSteamId,
            template_id: templateId,
            quality,
            bgm,
            watermark: removeWatermark ? false : undefined,
            custom_tag: trimmedTag || undefined,
            custom_clips: scopedCustomClips,
          },
          controller.signal,
        )
          .then((res) => {
            if (reqSeq !== estimateSeqRef.current) return;
            setEstimate(res);
          })
          .catch((e) => {
            if (reqSeq !== estimateSeqRef.current) return;
            if (e instanceof Error && e.name === 'AbortError') return;
            setEstimateError(e instanceof Error ? e.message : '计费预估失败');
          })
          .finally(() => {
            if (reqSeq === estimateSeqRef.current && !controller.signal.aborted) {
              setEstimateLoading(false);
            }
          });
      }
    }, 300);

    return () => {
      window.clearTimeout(timer);
      controller.abort();
    };
  }, [
    authStatus,
    matchInputMode,
    selectedMatchId,
    activeTemplateIds,
    templateId,
    force,
    quality,
    bgm,
    customTag,
    removeWatermark,
    manualMatch,
    manualSteam,
    currentQueriedSteam,
    steamQuery,
    parsedCustomClipsForEstimate,
    auth.authenticated,
    auth.balance,
    auth.auth_enabled,
    auth.subscription?.quota_remaining,
    auth.guest_quota.remaining,
  ]);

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

  useEffect(() => {
    return () => {
      previewAbortRef.current?.abort();
    };
  }, []);

  const selectedTemplate = useMemo(
    () => templates.find((t) => t.id === templateId) || templates[0] || FALLBACK_TEMPLATE,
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

  const openHighlightPreview = useCallback(
    async (matchId: number, steam32Id: number, forceReparse = false) => {
      previewAbortRef.current?.abort();
      const controller = new AbortController();
      previewAbortRef.current = controller;

      setPreviewTarget({ matchId, steam32Id });
      setPreviewLoading(true);
      setPreviewError('');
      setPreviewStatus(null);
      setPreviewSubmitError(null);
      if (!forceReparse) setPreviewData(null);

      try {
        const res = await previewMatch(
          matchId,
          { steam32_id: steam32Id, force: forceReparse },
          controller.signal,
        );
        setPreviewData(res);
      } catch (e) {
        if (e instanceof Error && e.name === 'AbortError') return;
        setPreviewError(e instanceof Error ? e.message : '预览解析失败');
      } finally {
        if (!controller.signal.aborted) {
          setPreviewLoading(false);
          setPreviewStatus(null);
        }
      }
    },
    [],
  );

  useEffect(() => {
    if (!previewTarget || !previewLoading) return;
    let disposed = false;
    const poll = () => {
      getPreviewStatus(previewTarget.matchId, previewTarget.steam32Id)
        .then((st) => {
          if (!disposed) setPreviewStatus(st);
        })
        .catch(() => {
          // 轮询状态失败不影响主预览请求
        });
    };
    const timer = window.setInterval(poll, 1200);
    return () => {
      disposed = true;
      window.clearInterval(timer);
    };
  }, [previewTarget, previewLoading]);

  const handleSubmitFromPreview = async (selectedClips: CustomClipReq[]) => {
    if (!previewTarget) return;
    setPreviewSubmitting(true);
    setPreviewSubmitError(null);
    setCustomTagWarning('');
    try {
      await submitSingleOrBatch({
        matchId: previewTarget.matchId,
        steam32Id: previewTarget.steam32Id,
        customClips: selectedClips,
        clipSource: 'preview',
      });
      setPreviewTarget(null);
      setPreviewSubmitError(null);
    } catch (e) {
      if (e instanceof ApiError) {
        if (e.code === 'CONTENT_UNSAFE') {
          const detail = e.message || '自定义角标包含违规内容，请修改后重试';
          setCustomTagWarning(detail);
          setPreviewSubmitError({
            code: e.code,
            message: `自定义角标内容安全审核未通过：${detail}`,
          });
        } else if (e.code === 'INSUFFICIENT_CREDITS') {
          const needCredits =
            e.requiredCredits != null && e.availableCredits != null
              ? Math.max(1, e.requiredCredits - e.availableCredits)
              : undefined;
          const detail =
            e.requiredCredits != null && e.availableCredits != null
              ? `（需 ${e.requiredCredits} 积分，当前可用 ${e.availableCredits} 积分）`
              : '';
          setPreviewSubmitError({
            code: e.code,
            message: `${e.message || '当前积分余额不足'}${detail}`,
            needCredits,
          });
        } else if (e.code === 'FEATURE_REQUIRES_LOGIN' || e.code === 'GUEST_QUOTA_EXCEEDED') {
          setPreviewSubmitError({
            code: e.code,
            message: e.message || '请登录后继续使用该功能',
          });
        } else if (e.code === 'SUBSCRIPTION_REQUIRED') {
          setPreviewSubmitError({
            code: e.code,
            message: e.message || '该功能为创作者月卡/季卡专属权益',
          });
        } else {
          setPreviewSubmitError({
            code: e.code,
            message: e.message || '预览选片提交失败',
          });
        }
      } else {
        setPreviewSubmitError({
          message: `预览选片提交失败：${e instanceof Error ? e.message : '未知错误'}`,
        });
      }
    } finally {
      setPreviewSubmitting(false);
    }
  };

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
        <section
          aria-label="选择对局"
          className="mb-6 rounded-2xl border border-white/10 bg-gradient-to-r from-[#131622] via-[#10131d] to-[#0c0e15] p-4 sm:p-5 shadow-[0_14px_36px_rgba(0,0,0,0.35)]"
        >
          {/* 顶部栏：步骤标题 + 二选一模式切换 */}
          <div className="mb-3.5 flex flex-wrap items-center justify-between gap-3">
            <div className="flex items-center gap-2">
              <span className="inline-flex h-5 w-5 items-center justify-center rounded-md bg-[#e5484d]/20 text-[11px] font-black text-[#ff8585]">
                1
              </span>
              <span className="text-sm font-extrabold text-white">选择要剪辑的对局</span>
              <span className="hidden md:inline text-xs text-white/45">
                {matchInputMode === 'recent'
                  ? '输入 Dota 2 好友代码自动拉取近期对局'
                  : '已知比赛编号时直接指定对局，可选自定义片段时间段'}
              </span>
            </div>

            <div
              role="tablist"
              aria-label="选局方式"
              className="inline-flex rounded-xl border border-white/10 bg-[#08090e] p-1"
            >
              <button
                type="button"
                role="tab"
                aria-selected={matchInputMode === 'recent'}
                onClick={() => setMatchInputMode('recent')}
                className={cn(
                  'inline-flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-semibold transition cursor-pointer border-0',
                  matchInputMode === 'recent'
                    ? 'bg-[#e5484d] text-white shadow-sm'
                    : 'bg-transparent text-white/60 hover:text-white',
                )}
              >
                <Search className="h-3.5 w-3.5" />
                按玩家查战绩
              </button>
              <button
                type="button"
                role="tab"
                aria-selected={matchInputMode === 'manual'}
                onClick={() => {
                  setMatchInputMode('manual');
                  const fallbackSteam = (currentQueriedSteam || steamQuery).trim();
                  if (fallbackSteam && !manualSteam.trim()) {
                    setManualSteam(fallbackSteam);
                  }
                }}
                className={cn(
                  'inline-flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-semibold transition cursor-pointer border-0',
                  matchInputMode === 'manual'
                    ? 'bg-[#e5484d] text-white shadow-sm'
                    : 'bg-transparent text-white/60 hover:text-white',
                )}
              >
                <Hash className="h-3.5 w-3.5" />
                指定比赛 ID
              </button>
            </div>
          </div>

          {matchInputMode === 'recent' ? (
            <>
              <form
                noValidate
                onSubmit={(e) => {
                  e.preventDefault();
                  void handleLookupMatches(steamQuery);
                }}
                className="flex flex-col gap-2.5 sm:flex-row sm:items-center"
              >
                <div className="relative flex-1 min-w-0">
                  <label htmlFor="steam-query" className="sr-only">
                    Dota 2 好友代码（Steam32）
                  </label>
                  <input
                    id="steam-query"
                    inputMode="numeric"
                    value={steamQuery}
                    onChange={(e) => setSteamQuery(e.target.value)}
                    placeholder="输入 Dota 2 好友代码（Steam32），如 172287252"
                    autoComplete="off"
                    className="mono !py-2.5 text-sm"
                  />
                </div>

                <button
                  type="submit"
                  disabled={lookupLoading}
                  className="dm-btn h-[42px] shrink-0 px-6 text-sm"
                >
                  <Search className="h-4 w-4" />
                  {lookupLoading ? '查询中…' : '查近期战绩'}
                </button>
              </form>

              {matchesMsg && (
                <div
                  className={cn(
                    'mt-3 flex flex-wrap items-center justify-between gap-2.5 rounded-xl border px-3.5 py-2.5 text-xs',
                    matchesError
                      ? 'border-[#ef5350]/30 bg-[#ef5350]/8 text-[#ff8a87]'
                      : showEmptyActions
                        ? 'border-[#f0b849]/25 bg-[#f0b849]/8 text-white/80'
                        : 'border-white/[0.06] bg-[#08090e]/60 text-white/60',
                  )}
                >
                  <span>{matchesMsg}</span>
                  {showEmptyActions && (
                    <div className="flex flex-wrap items-center gap-2">
                      <button
                        type="button"
                        className="dm-btn secondary sm"
                        disabled={refreshingPlayer}
                        onClick={() => void handleRefreshPlayer()}
                      >
                        <RefreshCw className={cn('h-3 w-3', refreshingPlayer && 'animate-spin')} />
                        {refreshingPlayer ? '同步中…' : '刷新 OpenDota 同步'}
                      </button>
                      <button
                        type="button"
                        className="inline-flex items-center gap-1 border-0 bg-transparent px-1 py-1 text-xs font-semibold text-[#f0b849] hover:text-[#ffd479] cursor-pointer"
                        onClick={() => {
                          setMatchInputMode('manual');
                          if (currentQueriedSteam && !manualSteam.trim()) {
                            setManualSteam(currentQueriedSteam);
                          }
                        }}
                      >
                        改用指定比赛 ID →
                      </button>
                    </div>
                  )}
                </div>
              )}
            </>
          ) : (
            <form noValidate onSubmit={(e) => void handleManualSubmit(e)} className="space-y-3.5">
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <div>
                  <label htmlFor="manual-match">比赛 ID（match_id）</label>
                  <input
                    id="manual-match"
                    name="match_id"
                    inputMode="numeric"
                    value={manualMatch}
                    onChange={(e) => setManualMatch(e.target.value)}
                    placeholder="例如 8000000000"
                    className="mono"
                    required
                  />
                </div>
                <div>
                  <label htmlFor="manual-steam">玩家好友代码（steam32_id）</label>
                  <input
                    id="manual-steam"
                    name="steam32_id"
                    inputMode="numeric"
                    value={manualSteam}
                    onChange={(e) => setManualSteam(e.target.value)}
                    placeholder="例如 172287252"
                    className="mono"
                    required
                  />
                </div>
              </div>

              <div className="rounded-xl border border-white/8 bg-[#08090e]/85 p-3">
                <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
                  <span className="text-xs text-white/55">
                    自定义片段时间段（可选，1–4 条，单段 ≤ 120 秒；留空则自动识别高光
                    {isGuestLocked
                      ? ' · 需登录'
                      : !isVipOrAdmin && pricing?.custom_clips_credits
                        ? ` · +${pricing.custom_clips_credits} 积分`
                        : ''}
                    ）
                  </span>
                  <button
                    type="button"
                    className="dm-btn secondary sm"
                    disabled={clipDrafts.length >= 4}
                    onClick={addClipDraft}
                  >
                    {clipDrafts.length < 4 && <Plus className="h-3 w-3" />}
                    {clipDrafts.length >= 4 ? '已达上限 (4/4)' : '添加时间段'}
                  </button>
                </div>
                {clipDrafts.length > 0 && (
                  <div className="flex flex-col gap-2">
                    {clipDrafts.map((row) => (
                      <div
                        key={row.key}
                        className="grid grid-cols-[1fr_auto_1fr] sm:grid-cols-[110px_16px_110px_1fr_auto] items-center gap-2"
                      >
                        <input
                          aria-label="开始时间（分:秒）"
                          placeholder="开始 28:30"
                          value={row.start}
                          onChange={(e) => updateClipDraft(row.key, 'start', e.target.value)}
                        />
                        <span className="text-center text-white/40">~</span>
                        <input
                          aria-label="结束时间（分:秒）"
                          placeholder="结束 28:55"
                          value={row.end}
                          onChange={(e) => updateClipDraft(row.key, 'end', e.target.value)}
                        />
                        <input
                          className="col-span-2 sm:col-span-1"
                          aria-label="片段标签"
                          placeholder="标签（如：极限反杀）"
                          maxLength={32}
                          value={row.label}
                          onChange={(e) => updateClipDraft(row.key, 'label', e.target.value)}
                        />
                        <button
                          type="button"
                          className="dm-btn secondary sm"
                          title="移除该时间段"
                          onClick={() => removeClipDraft(row.key)}
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                        </button>
                      </div>
                    ))}
                  </div>
                )}
              </div>

              <div className="flex flex-wrap items-center justify-between gap-3">
                <span className="text-[11px] text-white/45">
                  如需忽略缓存重录，可在右侧「高级选项」开启强制重录
                </span>
                <div className="flex gap-2">
                  <button
                    type="button"
                    className="dm-btn secondary sm"
                    disabled={manualSubmitting}
                    onClick={handleManualPreview}
                  >
                    先预览高光
                  </button>
                  <button type="submit" className="dm-btn sm" disabled={manualSubmitting}>
                    {manualSubmitting ? '提交中…' : dualExport ? '双出提交任务' : '提交手动任务'}
                  </button>
                </div>
              </div>
            </form>
          )}
        </section>

        {/* 赛后自动监测未读提醒条（仅在有新提醒时出现；配置项位于设置页） */}
        {watchAlerts.length > 0 && (
          <section
            className="mb-6 rounded-2xl border border-[#f0b849]/35 bg-gradient-to-r from-[#221a0d]/85 via-[#141720]/95 to-[#101218] p-4"
            data-testid="watch-alerts-banner"
          >
            <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
              <div className="flex items-center gap-2 text-sm font-bold text-white">
                <Bell className="h-4 w-4 text-[#f0b849]" />
                <span>赛后高光提醒</span>
                <span className="pill gold">{watchAlerts.length} 条未读</span>
              </div>
              <div className="flex items-center gap-3 text-xs">
                <span className="text-white/55">自动发现的高杀 / 高 KDA 胜局</span>
                <Link
                  to="/settings"
                  className="font-semibold text-[#f0b849] no-underline hover:underline"
                >
                  监测设置 →
                </Link>
              </div>
            </div>

            <div className="flex flex-col gap-2">
              {watchAlerts.map((alert) => (
                <div
                  key={alert.alert_id}
                  data-testid={`watch-alert-${alert.alert_id}`}
                  className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-white/10 bg-[#08090e]/80 px-3.5 py-2.5"
                >
                  <div className="flex flex-wrap items-center gap-2.5">
                    <HeroPortrait heroCn={alert.hero_cn} size="sm" />
                    <strong className="text-sm font-bold text-white">
                      {alert.hero_cn || '未知英雄'}
                    </strong>
                    <span className={`pill ${alert.win ? 'win' : 'loss'}`}>
                      {alert.win ? '胜' : '负'}
                    </span>
                    <span className="pill info mono">
                      {alert.kills}/{alert.deaths}/{alert.assists}
                    </span>
                    <span className="text-xs text-white/75">{alert.reason}</span>
                    <span className="mono text-[11px] text-white/40">#{alert.match_id}</span>
                  </div>

                  <div className="flex items-center gap-1.5">
                    <button
                      type="button"
                      className="dm-btn secondary sm"
                      onClick={() => void openHighlightPreview(alert.match_id, alert.steam32_id)}
                    >
                      预览选片
                    </button>
                    <button
                      type="button"
                      className="dm-btn sm"
                      disabled={submittingMatchId === alert.match_id}
                      onClick={() => void handleOneClickMatch(alert.match_id, alert.steam32_id)}
                    >
                      {submittingMatchId === alert.match_id
                        ? '提交中…'
                        : dualExport
                          ? '双出出片'
                          : '一键出片'}
                    </button>
                    <button
                      type="button"
                      className="dm-btn secondary sm"
                      onClick={() => void handleDismissAlert(alert.alert_id)}
                    >
                      忽略
                    </button>
                  </div>
                </div>
              ))}
            </div>
          </section>
        )}

        {/* 移动端顶部制片参数摘要与快捷折叠/跳转（避免翻过 20 条战绩才看到参数配置） */}
        <section
          className="mb-5 rounded-2xl border border-white/10 bg-[#0d1018]/95 p-3.5 lg:hidden"
          data-testid="mobile-render-summary"
        >
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="min-w-0 flex-1">
              <div className="flex flex-wrap items-center gap-1.5 text-xs font-bold text-white">
                <SlidersHorizontal className="h-3.5 w-3.5 text-[#f0b849]" />
                <span className="truncate">{selectedTemplate.name}</span>
                {dualExport && secondaryTemplate && (
                  <span className="pill purple !px-1.5 !py-0 !text-[10px]">
                    {isCrossAspectDual ? '横竖双出' : '双模板联剪'}
                  </span>
                )}
              </div>
              <div className="mt-1 flex flex-wrap items-center gap-2 text-[11px] text-white/55">
                <span>{QUALITY_TEXT[quality] || quality}</span>
                <span>·</span>
                <span>BGM: {BGM_TEXT[bgm] || bgm || '跟随模板'}</span>
                {authStatus === 'ready' && auth.auth_enabled && (
                  <>
                    <span>·</span>
                    <span className="text-[#f0b849] dm-tnum">
                      {activeTemplateIds.length >= 2
                        ? batchEstimate
                          ? `预计 ${batchEstimate.total_cost_credits} 积分`
                          : '核算中…'
                        : estimate
                          ? estimate.plan_used === 'admin' || estimate.unlimited_credits
                            ? '0 积分'
                            : estimate.billing_mode === 'sub_quota'
                              ? '月卡免扣'
                              : `预计 ${estimate.cost_credits} 积分`
                          : '核算中…'}
                    </span>
                  </>
                )}
              </div>
            </div>
            <div className="flex shrink-0 items-center gap-1.5">
              <button
                type="button"
                className="dm-btn secondary sm"
                onClick={() => setMobileQuickConfigOpen((v) => !v)}
              >
                {mobileQuickConfigOpen ? (
                  <>
                    收起
                    <ChevronUp className="h-3 w-3" />
                  </>
                ) : (
                  <>
                    快捷设置
                    <ChevronDown className="h-3 w-3" />
                  </>
                )}
              </button>
              <button
                type="button"
                className="dm-btn secondary sm"
                onClick={() => {
                  document
                    .getElementById('studio-render-panel')
                    ?.scrollIntoView({ behavior: 'smooth', block: 'start' });
                }}
              >
                全部参数
              </button>
            </div>
          </div>

          {mobileQuickConfigOpen && (
            <div className="mt-3 flex flex-wrap items-center gap-2 border-t border-white/10 pt-3">
              <button
                type="button"
                className="dm-btn secondary sm"
                onClick={() => {
                  setTemplatePickerTarget('primary');
                  setTemplatePreviewId(undefined);
                  setTemplatePickerOpen(true);
                }}
              >
                切换模板
              </button>
              <button
                type="button"
                className="dm-btn secondary sm"
                disabled={templates.length < 2}
                onClick={() => {
                  userModifiedDraftRef.current = true;
                  setDualExport((v) => !v);
                }}
              >
                {dualExport ? '关闭双出' : '开启双出'}
              </button>
              <button
                type="button"
                className="dm-btn secondary sm"
                onClick={() => {
                  userModifiedDraftRef.current = true;
                  setQuality((q) => (q === 'high' ? 'social' : 'high'));
                }}
              >
                画质：{quality === 'high' ? '1080p60 原画' : '社交版'}
              </button>
            </div>
          )}
        </section>

        {/* ==================== STEP 2 & 3: 黄金双栏核心创作区 ==================== */}
        <div className="grid grid-cols-1 items-start gap-6 lg:grid-cols-[minmax(0,1.35fr)_390px]">
          {/* 左栏：选对局 + 最近成片 */}
          <div className="flex min-w-0 flex-col gap-6">
            {/* 战绩列表 / 新手引导空态 */}
            {matchesLoaded && matches.length > 0 ? (
              <section>
                <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="inline-flex h-5 w-5 items-center justify-center rounded-md bg-[#30d18d]/18 text-[11px] font-black text-[#30d18d]">
                      2
                    </span>
                    <h2 className="m-0 text-base font-extrabold text-white">选择一场对局出片</h2>
                    {playerName && (
                      <span className="pill info" data-testid="player-name-badge">
                        玩家：{playerName}
                      </span>
                    )}
                    <span className="pill neutral">最近 {matches.length} 场</span>
                    {cacheStale && (
                      <span
                        className="pill warn"
                        data-testid="cache-stale-badge"
                        title="当前展示的是本地缓存战绩，可点击右侧按钮向 OpenDota 触发同步"
                      >
                        缓存数据 · 建议同步
                      </span>
                    )}
                  </div>
                  <div className="flex items-center gap-2">
                    <button
                      type="button"
                      className="dm-btn secondary sm"
                      disabled={refreshingPlayer}
                      data-testid="refresh-opendota-btn"
                      onClick={() => void handleRefreshPlayer()}
                    >
                      <RefreshCw className={cn('h-3 w-3', refreshingPlayer && 'animate-spin')} />
                      {refreshingPlayer ? '同步中…' : '刷新 OpenDota 同步'}
                    </button>
                  </div>
                </div>

                <div className="max-h-[480px] space-y-2 overflow-y-auto pr-1">
                  {matches.slice(0, 20).map((m) => {
                    const hName = m.hero_cn?.trim() ? m.hero_cn.trim() : `英雄 #${m.hero_id}`;
                    const modeName = formatMatchMode(m.game_mode, m.lobby_type);
                    const isSubmitting = submittingMatchId === m.match_id;
                    const isSelectedMatch = selectedMatchId === m.match_id;
                    const matchSteam = Number(currentQueriedSteam || steamQuery);
                    return (
                      <div
                        key={m.match_id}
                        tabIndex={0}
                        data-match-id={m.match_id}
                        data-selected={isSelectedMatch ? 'true' : 'false'}
                        onClick={() => setSelectedMatchId(m.match_id)}
                        onFocus={() => setSelectedMatchId(m.match_id)}
                        className={cn(
                          'relative flex flex-wrap items-center justify-between gap-3 overflow-hidden rounded-xl border py-3 pl-4 pr-3.5 transition cursor-pointer outline-none',
                          isSelectedMatch
                            ? 'border-[#f0b849]/55 bg-[#151826] shadow-[0_0_0_1px_rgba(240,184,73,0.28)]'
                            : 'border-white/[0.08] bg-[#0c0e15] hover:border-white/20 hover:bg-[#121520]',
                        )}
                      >
                        <span
                          className={cn(
                            'absolute bottom-0 left-0 top-0 w-[3px]',
                            m.win ? 'bg-[#30d18d]' : 'bg-[#ef5350]',
                          )}
                        />

                        <div className="flex min-w-0 flex-1 items-center gap-3">
                          <HeroPortrait heroId={m.hero_id} heroCn={hName} size="md" />
                          <div className="min-w-0">
                            <div className="flex flex-wrap items-center gap-1.5">
                              <span className="text-sm font-bold text-white">{hName}</span>
                              <span className={`pill ${m.win ? 'win' : 'loss'}`}>
                                {m.win ? '胜' : '负'}
                              </span>
                              {isSelectedMatch && (
                                <span className="pill gold !px-1.5 !py-0 !text-[10px]">
                                  已选定 · 估价已联动
                                </span>
                              )}
                              {m.lobby_type === 7 && <span className="pill neutral">天梯</span>}
                              {m.game_mode === 23 && <span className="pill neutral">快速</span>}
                              {m.lobby_type === 9 && <span className="pill neutral">勇士联赛</span>}
                              {m.lobby_type === 2 && <span className="pill neutral">锦标赛</span>}
                              {m.replay_expired && (
                                <span
                                  className="pill warn"
                                  title="超过 10 天的对局 Valve CDN 回放可能已清理"
                                >
                                  回放可能过期
                                </span>
                              )}
                            </div>

                            <div className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-0.5 text-xs text-white/55 dm-tnum">
                              <span className="kda">
                                <span className="k">{m.kills}</span>
                                <span className="sep">/</span>
                                <span className="d">{m.deaths}</span>
                                <span className="sep">/</span>
                                <span className="a">{m.assists}</span>
                              </span>
                              <span>{fmtSec(m.duration)}</span>
                              <span title={fmtExactTime(m.start_time)}>
                                {fmtRelativeTime(m.start_time)}
                              </span>
                              {modeName && <span className="text-white/40">{modeName}</span>}
                            </div>
                          </div>
                        </div>

                        <div className="flex shrink-0 items-center gap-1.5">
                          <button
                            type="button"
                            className="dm-btn secondary sm"
                            disabled={m.replay_expired}
                            title={
                              m.replay_expired
                                ? '回放可能已过期'
                                : '0 积分免费解析并勾选高光片段'
                            }
                            onClick={(e) => {
                              e.stopPropagation();
                              setSelectedMatchId(m.match_id);
                              void openHighlightPreview(m.match_id, matchSteam);
                            }}
                          >
                            预览高光
                          </button>
                          <button
                            type="button"
                            className={cn('dm-btn sm', m.replay_expired && 'secondary')}
                            disabled={isSubmitting}
                            onClick={(e) => {
                              e.stopPropagation();
                              void handleOneClickMatch(m.match_id, matchSteam);
                            }}
                          >
                            {isSubmitting
                              ? '提交中…'
                              : dualExport
                                ? '双出生成'
                                : '一键生成高光'}
                          </button>
                        </div>
                      </div>
                    );
                  })}
                </div>
              </section>
            ) : (
              <section className="rounded-2xl border border-white/[0.08] bg-[#0b0d14]/80 p-5">
                <div className="mb-3 flex items-center gap-2 text-xs font-bold uppercase tracking-[0.14em] text-[#f0b849]">
                  <Sparkles className="h-3.5 w-3.5" />
                  3 步极速出大片
                </div>
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
                  {[
                    { n: '01', t: '上方查战绩', d: '输入好友代码自动同步近期 20 场对局' },
                    { n: '02', t: '右侧挑风格 & 试听', d: '4 套精选大片模板 + 实时试听 BGM' },
                    { n: '03', t: '点一下即刻成片', d: '支持 0 积分先预览选片，随时可终止不扣费' },
                  ].map((s) => (
                    <div
                      key={s.n}
                      className="rounded-xl border border-white/[0.06] bg-[#08090e] p-3.5"
                    >
                      <div className="mono text-[11px] font-extrabold text-[#e5484d]">{s.n}</div>
                      <div className="mt-1 text-xs font-bold text-white">{s.t}</div>
                      <div className="mt-1 text-[11px] leading-relaxed text-white/50">{s.d}</div>
                    </div>
                  ))}
                </div>
              </section>
            )}

            {/* 最近生成任务（核心工作区直接可见） */}
            <section aria-label="最近生成任务">
              <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
                <div className="flex items-center gap-2">
                  <h2 className="m-0 text-base font-extrabold text-white">最近生成任务</h2>
                  {jobs.length > 0 && <span className="pill neutral">最近 {jobs.length} 条</span>}
                </div>
                <Link to="/jobs" className="btn secondary sm">
                  查看全部成片库 →
                </Link>
              </div>

              {jobs.length === 0 ? (
                <div className="rounded-2xl border border-dashed border-white/10 bg-[#0b0d13]/50 py-8 text-center text-xs text-white/45">
                  暂无生成任务，在上方输入好友代码查战绩即可一键生成高光大片。
                </div>
              ) : (
                <div className="grid grid-cols-1 items-start gap-4 xl:grid-cols-2">
                  {jobs.map((job) => (
                    <JobCard
                      key={job.job_id}
                      job={job}
                      templates={templates}
                      onDelete={handleDeleteJob}
                      onCancel={handleCancelJob}
                      onOpenReRender={(item) => setReRenderJob(item)}
                      onRetryRender={handleRetryRenderJob}
                      onOpenPublishKit={(item) => setPublishKitJob(item)}
                      onNotify={showNotice}
                    />
                  ))}
                </div>
              )}
            </section>
          </div>

          {/* 右栏：极简制片控制面板（桌面端吸顶且可独立滚动防裁切 CostPreviewBar） */}
          <aside
            id="studio-render-panel"
            className="card !mb-0 min-w-0 space-y-4 lg:sticky lg:top-20 lg:max-h-[calc(100vh-5.5rem)] lg:overflow-y-auto"
            aria-label="全局渲染设置"
          >
            <div className="flex items-center justify-between gap-2">
              <div className="flex items-center gap-2">
                <Sparkles className="h-4 w-4 text-[#f0b849]" />
                <h2 className="m-0 text-sm font-extrabold text-white">成片风格与参数</h2>
              </div>
              <span className="text-[11px] text-white/45">换参数 3 折秒重剪</span>
            </div>

            {/* 1. 已选模板摘要卡（无冗余下拉，按需弹窗切换/看样片） */}
            <div className="relative">
              <div className="mb-1.5 flex items-center justify-between">
                <label htmlFor="template" className="!mb-0">
                  包装模板
                </label>
                <button
                  type="button"
                  onClick={() => {
                    setTemplatePickerTarget('primary');
                    setTemplatePreviewId(undefined);
                    setTemplatePickerOpen(true);
                  }}
                  className="inline-flex items-center gap-1 border-0 bg-transparent p-0 text-xs font-semibold text-[#f0b849] hover:text-[#ffd479] cursor-pointer"
                >
                  <ArrowRightLeft className="h-3 w-3" />
                  切换模板 ({templates.length})
                </button>
              </div>

              <select
                id="template"
                name="template_id"
                value={templateId}
                onChange={(e) => {
                  userModifiedDraftRef.current = true;
                  setTemplateId(e.target.value);
                }}
                className="sr-only"
              >
                {templates.map((t) => (
                  <option key={t.id} value={t.id}>
                    {templateOptionLabel(t)}
                  </option>
                ))}
              </select>

              <div className="flex items-center gap-3 rounded-xl border border-white/10 bg-[#08090e] p-2.5">
                <button
                  type="button"
                  onClick={() => {
                    setTemplatePickerTarget('primary');
                    setTemplatePreviewId(
                      selectedTemplate.has_sample ? selectedTemplate.id : undefined,
                    );
                    setTemplatePickerOpen(true);
                  }}
                  aria-label={`预览 ${selectedTemplate.name} 样片`}
                  className="group relative h-14 w-24 shrink-0 overflow-hidden rounded-lg border border-white/12 bg-black p-0 cursor-pointer"
                >
                  {selectedTemplate.poster_url && isSafeURL(selectedTemplate.poster_url) ? (
                    <img
                      src={selectedTemplate.poster_url}
                      alt={selectedTemplate.name}
                      className={cn(
                        'h-full w-full object-cover transition group-hover:scale-105',
                        selectedTemplate.aspect === '9:16' && 'object-top',
                      )}
                    />
                  ) : (
                    <div className="flex h-full items-center justify-center text-[10px] text-white/45">
                      {selectedTemplate.aspect}
                    </div>
                  )}
                  <span className="absolute left-1 top-1 rounded bg-black/80 px-1 py-0.5 text-[9px] font-bold text-white">
                    {selectedTemplate.aspect}
                  </span>
                  {selectedTemplate.has_sample && (
                    <span className="absolute inset-0 flex items-center justify-center bg-black/35 transition group-hover:bg-black/20">
                      <span className="flex h-6 w-6 items-center justify-center rounded-full bg-[#e5484d]/90 text-white">
                        <Play className="h-3 w-3 fill-current pl-0.5" />
                      </span>
                    </span>
                  )}
                </button>

                <div className="min-w-0 flex-1">
                  <div className="flex items-center gap-1.5">
                    <span className="truncate text-xs font-bold text-white">
                      {selectedTemplate.name}
                    </span>
                    {premiumTemplateIds.includes(selectedTemplate.id) && (
                      <span className="shrink-0 rounded bg-[#f0b849]/20 px-1.5 py-0.5 text-[9px] font-extrabold text-[#f0b849]">
                        PRO{primaryExtraCredits > 0 ? ` +${primaryExtraCredits}积分` : ''}
                      </span>
                    )}
                  </div>
                  <div className="mt-0.5 line-clamp-1 text-[11px] text-white/50">
                    {selectedTemplate.description ||
                      `${selectedTemplate.width}×${selectedTemplate.height} @ ${selectedTemplate.fps || 60}fps`}
                  </div>
                  <div className="mt-1.5 flex items-center gap-1.5">
                    <button
                      type="button"
                      className="dm-btn secondary sm !py-1 !px-2 text-[11px]"
                      onClick={() => {
                        setTemplatePickerTarget('primary');
                        setTemplatePreviewId(undefined);
                        setTemplatePickerOpen(true);
                      }}
                    >
                      切换模板
                    </button>
                    {selectedTemplate.has_sample && (
                      <button
                        type="button"
                        className="dm-btn secondary sm !py-1 !px-2 text-[11px]"
                        onClick={() => {
                          setTemplatePickerTarget('primary');
                          setTemplatePreviewId(selectedTemplate.id);
                          setTemplatePickerOpen(true);
                        }}
                      >
                        <Play className="h-3 w-3" />
                        看样片
                      </button>
                    )}
                  </div>
                </div>
              </div>
            </div>

            {/* 2. 背景音乐 BGM（支持实时音频试听） */}
            <BgmPicker
              value={bgm}
              selectedTemplateId={templateId}
              defaultBgm={selectedTemplate.default_bgm}
              onChange={(nextBgm) => {
                userModifiedDraftRef.current = true;
                setBgm(nextBgm);
              }}
            />

            {/* 3. 核心竞争力：横竖屏双出 / 双模板联剪开关 */}
            <div className="rounded-xl border border-[#a78bfa]/25 bg-[#121020]/70 p-3">
              <label className="check text-xs" htmlFor="dual-export">
                <input
                  id="dual-export"
                  type="checkbox"
                  disabled={templates.length < 2}
                  checked={dualExport}
                  onChange={(e) => {
                    userModifiedDraftRef.current = true;
                    setDualExport(e.target.checked);
                  }}
                />
                <span className="flex flex-col">
                  <span className="inline-flex items-center gap-1 font-bold text-white">
                    <Layers className="h-3.5 w-3.5 text-[#a78bfa]" />
                    {dualModeLabel}
                  </span>
                  <span className="text-[10px] text-white/55">
                    一次录制双端交付，第二套自动享 3 折母带价
                  </span>
                </span>
              </label>

              {dualExport && secondaryOptions.length > 0 && (
                <div className="mt-2.5 space-y-2 border-t border-white/10 pt-2.5" data-testid="dual-export-panel">
                  <div className="flex items-center justify-between gap-2">
                    <label htmlFor="secondary-template" className="!mb-0">
                      副模板（双出第二套）
                    </label>
                    <button
                      type="button"
                      data-testid="open-secondary-template-picker"
                      onClick={() => {
                        setTemplatePickerTarget('secondary');
                        setTemplatePreviewId(undefined);
                        setTemplatePickerOpen(true);
                      }}
                      className="inline-flex items-center gap-1 border-0 bg-transparent p-0 text-xs font-semibold text-[#a78bfa] hover:text-white cursor-pointer"
                    >
                      <ArrowRightLeft className="h-3 w-3" />
                      选副模板
                    </button>
                  </div>

                  {secondaryTemplate && (
                    <button
                      type="button"
                      data-testid="secondary-template-card"
                      onClick={() => {
                        setTemplatePickerTarget('secondary');
                        setTemplatePreviewId(undefined);
                        setTemplatePickerOpen(true);
                      }}
                      className="flex w-full items-center gap-2.5 rounded-lg border border-white/10 bg-[#08090e] p-2 text-left transition hover:border-[#a78bfa]/50 cursor-pointer"
                    >
                      <span className="shrink-0 rounded bg-[#a78bfa]/20 px-1.5 py-0.5 text-[10px] font-bold text-[#c4b5fd]">
                        {secondaryTemplate.aspect}
                      </span>
                      <span className="min-w-0 flex-1 truncate text-xs font-semibold text-white">
                        {secondaryTemplate.name}
                      </span>
                      {premiumTemplateIds.includes(secondaryTemplate.id) && (
                        <span className="shrink-0 rounded bg-[#f0b849]/20 px-1.5 py-0.5 text-[9px] font-extrabold text-[#f0b849]">
                          PRO{secondaryExtraCredits > 0 ? ` +${secondaryExtraCredits}积分` : ''}
                        </span>
                      )}
                    </button>
                  )}

                  <select
                    id="secondary-template"
                    aria-label="副模板（双出）"
                    value={secondaryTemplateId}
                    onChange={(e) => {
                      userModifiedDraftRef.current = true;
                      setSecondaryTemplateId(e.target.value);
                    }}
                    className="!py-1.5 text-xs"
                  >
                    {secondaryOptions.map((t) => {
                      const extra = getTemplateExtraCredits(t);
                      return (
                        <option key={t.id} value={t.id}>
                          {templateOptionLabel(t)}
                          {premiumTemplateIds.includes(t.id)
                            ? extra > 0
                              ? ` [PRO +${extra}积分]`
                              : ' [高级]'
                            : ''}
                        </option>
                      );
                    })}
                  </select>
                </div>
              )}
            </div>

            {/* 4. 清晰收口的进阶选项（画质 / 水印 / 角标 / 预设 / 高级选项） */}
            <div className="space-y-3 rounded-xl border border-white/[0.08] bg-[#08090e] p-3">
              <div className="grid grid-cols-1 gap-2.5">
                <div>
                  <label htmlFor="quality">画质档位</label>
                  <select
                    id="quality"
                    name="quality"
                    value={quality}
                    onChange={(e) => {
                      userModifiedDraftRef.current = true;
                      setQuality(e.target.value as 'social' | 'high');
                    }}
                    className="!py-1.5 text-xs"
                  >
                    <option value="social">社交分享版（微信秒发推荐）</option>
                    <option value="high">
                      1080p60 原画版
                      {isGuestLocked
                        ? '（需登录）'
                        : !isVipOrAdmin && pricing?.quality_high_credits
                          ? `（+${pricing.quality_high_credits} 积分）`
                          : ''}
                    </option>
                  </select>
                </div>

                <div>
                  <label htmlFor="custom-tag">
                    主播自定义角标（可选
                    {isGuestLocked
                      ? ' · 需登录'
                      : !isVipOrAdmin && pricing?.custom_tag_credits
                        ? ` · +${pricing.custom_tag_credits} 积分`
                        : ''}
                    ）
                  </label>
                  <input
                    id="custom-tag"
                    name="custom_tag"
                    maxLength={32}
                    aria-invalid={Boolean(customTagWarning)}
                    value={customTag}
                    onChange={(e) => {
                      userModifiedDraftRef.current = true;
                      setCustomTag(e.target.value);
                      if (customTagWarning) setCustomTagWarning('');
                    }}
                    placeholder="如：抖音@刀塔老哥（限32字）"
                    className="!py-1.5 text-xs"
                  />
                  {customTagWarning && (
                    <div className="err" role="alert" data-testid="custom-tag-warning">
                      {customTagWarning}
                    </div>
                  )}
                </div>

                <label className="check text-xs" htmlFor="no-watermark">
                  <input
                    id="no-watermark"
                    type="checkbox"
                    checked={removeWatermark}
                    onChange={(e) => {
                      userModifiedDraftRef.current = true;
                      watermarkTouchedRef.current = true;
                      setRemoveWatermark(e.target.checked);
                    }}
                  />
                  <span>
                    去除品牌水印
                    {isGuestLocked
                      ? '（登录后解锁）'
                      : isVipOrAdmin
                        ? '（会员默认免费无水印）'
                        : pricing?.no_watermark_credits
                          ? `（+${pricing.no_watermark_credits} 积分）`
                          : ''}
                  </span>
                </label>
              </div>

              {/* 全局高级选项折叠区（force 覆盖全部选局模式） */}
              <details
                className="border-t border-white/[0.08] pt-2.5"
                data-testid="global-advanced-options"
              >
                <summary className="cursor-pointer select-none text-[11px] font-semibold text-white/65 hover:text-white">
                  高级选项{force ? '（已开启强制重录）' : ''}
                </summary>
                <div className="mt-2 space-y-2">
                  <label className="check text-xs" htmlFor="force">
                    <input
                      id="force"
                      name="force"
                      type="checkbox"
                      checked={force}
                      onChange={(e) => setForce(e.target.checked)}
                    />
                    <span>强制重录（忽略已缓存的同参数任务与母带）</span>
                  </label>
                  {force && (
                    <div
                      className="rounded-lg border border-[#f0b849]/35 bg-[#f0b849]/10 px-2.5 py-1.5 text-[11px] text-[#f6d383]"
                      data-testid="force-warning-hint"
                    >
                      已开启强制重录：将跳过同参数缓存与母带复用，按全新录制任务重新计费并执行。
                    </div>
                  )}
                </div>
              </details>

              {/* 创作者预设 */}
              {canAccessPersonalCreatorApis && (
                <div className="border-t border-white/[0.08] pt-2.5" data-testid="presets-bar">
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-[11px] font-semibold text-white/65">
                      常用预设（{presets.length}/{maxPresets}）
                    </span>
                    <button
                      type="button"
                      className="dm-btn secondary sm !py-1 !px-2 text-[11px]"
                      onClick={() => setShowPresetForm((v) => !v)}
                    >
                      {showPresetForm ? '收起' : '+ 保存当前为预设'}
                    </button>
                  </div>

                  {presets.length > 0 && (
                    <div className="mt-2 flex flex-wrap gap-1.5">
                      {presets.map((p) => (
                        <div
                          key={p.preset_id}
                          data-testid={`preset-${p.preset_id}`}
                          className="inline-flex items-center overflow-hidden rounded-full border border-white/12 bg-[#141722] text-xs"
                        >
                          <button
                            type="button"
                            onClick={() => handleApplyPreset(p)}
                            title={`应用预设：${p.template_ids.join(' + ')}`}
                            className="border-0 bg-transparent px-2.5 py-1 text-[11px] font-medium text-white/90 hover:bg-white/8 cursor-pointer"
                          >
                            {p.is_default ? '★ ' : ''}
                            {p.name}
                            {p.template_ids.length >= 2 ? ' (双出)' : ''}
                          </button>
                          <button
                            type="button"
                            aria-label={`删除预设 ${p.name}`}
                            onClick={() => void handleDeletePreset(p)}
                            className="border-0 border-l border-white/10 bg-transparent px-1.5 py-1 text-[11px] text-white/45 hover:bg-[#ef5350]/20 hover:text-[#ff7e7b] cursor-pointer"
                          >
                            ×
                          </button>
                        </div>
                      ))}
                    </div>
                  )}

                  {showPresetForm && (
                    <form
                      className="mt-2 flex flex-wrap items-center gap-2"
                      onSubmit={(e) => void handleSavePreset(e)}
                    >
                      <input
                        aria-label="预设名称"
                        maxLength={32}
                        value={presetName}
                        onChange={(e) => setPresetName(e.target.value)}
                        placeholder="如：B站+抖音双出常用"
                        className="flex-1 min-w-[130px] !py-1.5 text-xs"
                      />
                      <label className="check text-xs">
                        <input
                          type="checkbox"
                          checked={presetIsDefault}
                          onChange={(e) => setPresetIsDefault(e.target.checked)}
                        />
                        <span>默认</span>
                      </label>
                      <button type="submit" className="dm-btn sm" disabled={presetSaving}>
                        {presetSaving ? '保存中…' : '保存预设'}
                      </button>
                    </form>
                  )}
                </div>
              )}
            </div>

            {/* 5. 实时计费条 */}
            {activeTemplateIds.length >= 2 ? (
              <div
                className={cn(
                  'rounded-xl border p-3.5',
                  batchEstimate && !batchEstimate.allowed
                    ? 'border-[#ef5350]/45 bg-[#221014]/85'
                    : 'border-[#a78bfa]/35 bg-[#151226]/75',
                )}
                data-testid="batch-cost-preview-bar"
              >
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <span className="pill purple">
                    {isCrossAspectDual ? '横竖屏双出 · 2 套模板' : '双模板联剪 · 2 套模板'}
                  </span>
                  {authStatus === 'ready' && auth.auth_enabled && batchEstimate && (
                    <span className="text-[11px] text-white/60 dm-tnum">
                      当前可用 {batchEstimate.available_credits} 积分
                    </span>
                  )}
                </div>

                {authStatus === 'loading' ? (
                  <div className="mt-2 text-xs text-white/60">正在同步账号状态与计费模式…</div>
                ) : authStatus === 'error' ? (
                  <div className="mt-2 text-xs text-[#ffb3b1]">账号服务连接异常，请点击顶部横幅重试。</div>
                ) : estimateLoading && !batchEstimate ? (
                  <div className="mt-2 text-xs text-white/60">正在计算双出批量预估…</div>
                ) : batchEstimate ? (
                  <>
                    <div className="mt-2 flex flex-wrap items-center gap-2">
                      <span className="text-sm font-extrabold text-white dm-tnum">
                        {!auth.auth_enabled
                          ? '开源免费模式 · 预计 0 积分'
                          : `双出总计消耗 ${batchEstimate.total_cost_credits} 积分`}
                      </span>
                      {batchEstimate.sub_quota_used > 0 && (
                        <span className="pill gold">
                          <Crown className="h-3 w-3" />
                          月卡抵扣 {batchEstimate.sub_quota_used} 次（剩{' '}
                          {batchEstimate.sub_quota_remaining} 次）
                        </span>
                      )}
                    </div>

                    {Array.isArray(batchEstimate.items) && (
                      <div className="mt-2 flex flex-wrap gap-1.5">
                        {batchEstimate.items.map((item, idx) => {
                          const tName =
                            templates.find((t) => t.id === item.template_id)?.name ||
                            item.template_id;
                          return (
                            <span
                              key={item.template_id}
                              className="rounded-md border border-white/8 bg-black/35 px-2 py-0.5 text-[11px] text-white/70 dm-tnum"
                            >
                              #{idx + 1} {tName}: {item.decision.cost_credits} 积分
                              {item.decision.has_master_tape ? '（母带复用价）' : ''}
                            </span>
                          );
                        })}
                      </div>
                    )}

                    <QueueEstimateStrip
                      queueEstimate={batchEstimate.queue_estimate}
                      showVipUpsell={!auth.subscription && auth.user?.role !== 'admin'}
                    />

                    {!batchEstimate.allowed && (
                      <div className="mt-2.5 flex flex-wrap items-center justify-between gap-2 border-t border-white/10 pt-2">
                        <span className="text-xs text-[#ff9390]">
                          {batchEstimate.denial_message || '当前权益或余额不足以提交双出批次'}
                        </span>
                        {(batchEstimate.denial_code === 'FEATURE_REQUIRES_LOGIN' ||
                          batchEstimate.denial_code === 'GUEST_QUOTA_EXCEEDED') && (
                          <button
                            type="button"
                            className="dm-btn sm"
                            onClick={() => openAuthModal('login')}
                          >
                            立即登录解锁
                          </button>
                        )}
                        {batchEstimate.denial_code === 'INSUFFICIENT_CREDITS' && (
                          <Link
                            to={buildBillingHref({
                              from: 'studio',
                              need:
                                batchEstimate.total_cost_credits > batchEstimate.available_credits
                                  ? batchEstimate.total_cost_credits -
                                    batchEstimate.available_credits
                                  : undefined,
                            })}
                            className="btn gold sm"
                          >
                            前往充值 / 开月卡
                          </Link>
                        )}
                      </div>
                    )}
                  </>
                ) : (
                  <div className="err">{estimateError || '双出计费预估暂不可用'}</div>
                )}
              </div>
            ) : (
              <CostPreviewBar
                authEnabled={auth.auth_enabled}
                authStatus={authStatus}
                decision={estimate}
                loading={estimateLoading}
                error={estimateError}
                onOpenLogin={() => openAuthModal('login')}
              />
            )}
          </aside>
        </div>

        {/* 弹窗 1：按需模板选择与样片预览 */}
        <TemplatePicker
          open={templatePickerOpen}
          templates={templatePickerTarget === 'secondary' ? secondaryOptions : templates}
          selectedId={templatePickerTarget === 'secondary' ? secondaryTemplateId : templateId}
          premiumTemplateIds={premiumTemplateIds}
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
          onClose={() => {
            previewAbortRef.current?.abort();
            setPreviewTarget(null);
            setPreviewSubmitError(null);
          }}
          onRefresh={() => {
            if (previewTarget) {
              void openHighlightPreview(previewTarget.matchId, previewTarget.steam32Id, true);
            }
          }}
          onSubmitSelected={handleSubmitFromPreview}
          onClearSubmitError={() => setPreviewSubmitError(null)}
          onOpenLogin={() => {
            previewAbortRef.current?.abort();
            setPreviewTarget(null);
            setPreviewSubmitError(null);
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

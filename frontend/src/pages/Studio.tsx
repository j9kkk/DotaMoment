import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { Link } from 'react-router-dom';
import { trackEvent } from '../api/analytics';
import { estimateJobCost, getBillingPlans } from '../api/billing';
import { ApiError } from '../api/client';
import {
  checkWatchNow,
  createBatchJobs,
  createPreset,
  deletePreset,
  dismissWatchAlert,
  estimateBatchJobs,
  getWatchStatus,
  listPresets,
  listWatchAlerts,
  previewMatch,
  updateWatchConfig,
} from '../api/creator';
import {
  createJob,
  deleteJob,
  getRecentMatches,
  listJobs,
  listTemplates,
  refreshPlayer,
} from '../api/jobs';
import { CostPreviewBar } from '../components/CostPreviewBar';
import { HighlightPreviewModal } from '../components/HighlightPreviewModal';
import { JobCard } from '../components/JobCard';
import { PublishKitModal } from '../components/PublishKitModal';
import { TemplatePicker } from '../components/TemplatePicker';
import { useAuth } from '../context/AuthContext';
import type {
  BatchEstimateResponse,
  CreatorPreset,
  CustomClipReq,
  Job,
  PolicyDecision,
  PreviewResponse,
  RecentMatch,
  Template,
  WatchAlert,
  WatchConfig,
} from '../types/api';
import {
  ACTIVE_JOB_STATUSES,
  FALLBACK_TEMPLATE,
  GAME_MODE_TEXT,
  STORAGE_STEAM_KEY,
  fmtExactTime,
  fmtRelativeTime,
  fmtSec,
  parseTimeSec,
  safeLocalStorageGet,
  safeLocalStorageSet,
  statusText,
  templateOptionLabel,
} from '../utils/format';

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
  const { auth, openAuthModal, refreshAuth, referralBanner, clearReferralBanner } = useAuth();

  // 模板与定价
  const [templates, setTemplates] = useState<Template[]>([FALLBACK_TEMPLATE]);
  const [templateId, setTemplateId] = useState<string>(FALLBACK_TEMPLATE.id);
  const [premiumTemplateIds, setPremiumTemplateIds] = useState<string[]>(['douyin-headline-9x16']);

  // Phase 4: 横竖屏双出
  const [dualExport, setDualExport] = useState<boolean>(false);
  const [secondaryTemplateId, setSecondaryTemplateId] = useState<string>('');

  // 全局渲染选项
  const [quality, setQuality] = useState<'social' | 'high'>('social');
  const [bgm, setBgm] = useState<string>('');
  const [customTag, setCustomTag] = useState<string>('');
  const [customTagWarning, setCustomTagWarning] = useState<string>('');
  const [removeWatermark, setRemoveWatermark] = useState<boolean>(false);

  // Phase 4: 创作者模板预设
  const [presets, setPresets] = useState<CreatorPreset[]>([]);
  const [maxPresets, setMaxPresets] = useState<number>(10);
  const [showPresetForm, setShowPresetForm] = useState<boolean>(false);
  const [presetName, setPresetName] = useState<string>('');
  const [presetIsDefault, setPresetIsDefault] = useState<boolean>(false);
  const [presetSaving, setPresetSaving] = useState<boolean>(false);

  // 近期战绩
  const [steamQuery, setSteamQuery] = useState<string>(() => safeLocalStorageGet(STORAGE_STEAM_KEY));
  const [currentQueriedSteam, setCurrentQueriedSteam] = useState<string>(() =>
    safeLocalStorageGet(STORAGE_STEAM_KEY),
  );
  const [matches, setMatches] = useState<RecentMatch[]>([]);
  const [matchesLoaded, setMatchesLoaded] = useState(false);
  const [matchesMsg, setMatchesMsg] = useState('');
  const [matchesError, setMatchesError] = useState(false);
  const [showEmptyActions, setShowEmptyActions] = useState(false);
  const [lookupLoading, setLookupLoading] = useState(false);
  const [refreshingPlayer, setRefreshingPlayer] = useState(false);
  const [submittingMatchId, setSubmittingMatchId] = useState<number | null>(null);

  // 高级区（手动输入 + 自定义片段 + 强制重录）
  const [advancedOpen, setAdvancedOpen] = useState(false);
  const [manualMatch, setManualMatch] = useState('');
  const [manualSteam, setManualSteam] = useState<string>(() =>
    safeLocalStorageGet(STORAGE_STEAM_KEY),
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

  // Phase 4: 交互式高光预览弹窗
  const [previewTarget, setPreviewTarget] = useState<{ matchId: number; steam32Id: number } | null>(
    null,
  );
  const [previewData, setPreviewData] = useState<PreviewResponse | null>(null);
  const [previewLoading, setPreviewLoading] = useState(false);
  const [previewError, setPreviewError] = useState('');
  const [previewSubmitting, setPreviewSubmitting] = useState(false);
  const previewAbortRef = useRef<AbortController | null>(null);

  // Phase 4: 赛后自动监测与未读提醒
  const [watchConfig, setWatchConfig] = useState<WatchConfig | null>(null);
  const [watchEligible, setWatchEligible] = useState<boolean>(false);
  const [watcherEnabledOnServer, setWatcherEnabledOnServer] = useState<boolean>(false);
  const [watchEnabledDraft, setWatchEnabledDraft] = useState<boolean>(false);
  const [watchMinKillsDraft, setWatchMinKillsDraft] = useState<string>('10');
  const [watchSaving, setWatchSaving] = useState<boolean>(false);
  const [watchChecking, setWatchChecking] = useState<boolean>(false);
  const [watchAlerts, setWatchAlerts] = useState<WatchAlert[]>([]);

  // Phase 4: 发布套件弹窗
  const [publishKitJob, setPublishKitJob] = useState<Job | null>(null);

  // 最近任务与提示（严格分离 notice 与 pollError）
  const [jobs, setJobs] = useState<Job[]>([]);
  const [notice, setNotice] = useState('');
  const [noticeKind, setNoticeKind] = useState<'' | 'ok' | 'error'>('');
  const [pollError, setPollError] = useState('');

  const canAccessPersonalCreatorApis = !auth.auth_enabled || auth.authenticated;

  // 页面访问埋点
  useEffect(() => {
    trackEvent({ event_name: 'page_view', source: 'web' });
  }, []);

  // 当已登录用户绑定了 Steam32 时自动填充输入框
  useEffect(() => {
    if (auth.user && auth.user.steam32_id > 0) {
      const s = String(auth.user.steam32_id);
      setSteamQuery((prev) => prev || s);
      setManualSteam((prev) => prev || s);
      setCurrentQueriedSteam((prev) => prev || s);
    }
  }, [auth.user]);

  // 加载模板清单与高级模板列表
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
        const defId = res.default_template_id || list[0].id;
        setTemplateId((prev) => (list.some((t) => t.id === prev) ? prev : defId));
      })
      .catch(() => {
        if (!cancelled) {
          setTemplates([FALLBACK_TEMPLATE]);
        }
      });

    getBillingPlans()
      .then((res) => {
        if (!cancelled && res.pricing && Array.isArray(res.pricing.premium_template_ids)) {
          setPremiumTemplateIds(res.pricing.premium_template_ids);
        }
      })
      .catch(() => {
        // 保留默认高级模板清单
      });

    return () => {
      cancelled = true;
    };
  }, []);

  // 维护双出副模板不与主模板重复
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

  // 加载创作者预设与自动监测状态（仅在本地免登模式或已登录时请求）
  const refreshCreatorMeta = useCallback(async () => {
    if (!canAccessPersonalCreatorApis) {
      setPresets([]);
      setWatchConfig(null);
      setWatchAlerts([]);
      setWatchEligible(false);
      return;
    }

    const [presetsRes, watchRes, alertsRes] = await Promise.allSettled([
      listPresets(),
      getWatchStatus(),
      listWatchAlerts('unread', 20),
    ]);

    if (presetsRes.status === 'fulfilled' && presetsRes.value) {
      setPresets(Array.isArray(presetsRes.value.items) ? presetsRes.value.items : []);
      if (typeof presetsRes.value.max_presets === 'number' && presetsRes.value.max_presets > 0) {
        setMaxPresets(presetsRes.value.max_presets);
      }
    }

    if (watchRes.status === 'fulfilled' && watchRes.value) {
      const w = watchRes.value.watch || null;
      setWatchConfig(w);
      setWatchEligible(Boolean(watchRes.value.eligible));
      setWatcherEnabledOnServer(Boolean(watchRes.value.watcher_enabled));
      setWatchEnabledDraft(Boolean(w?.enabled));
      if (w?.min_kills) {
        setWatchMinKillsDraft(String(w.min_kills));
      }
    }

    if (alertsRes.status === 'fulfilled' && alertsRes.value) {
      setWatchAlerts(Array.isArray(alertsRes.value.items) ? alertsRes.value.items : []);
    }
  }, [canAccessPersonalCreatorApis]);

  useEffect(() => {
    void refreshCreatorMeta();
  }, [refreshCreatorMeta, auth.subscription?.status]);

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

  // 实时请求 POST /api/billing/estimate 或 POST /api/jobs/batch/estimate
  useEffect(() => {
    const controller = new AbortController();
    const matchNum = Number(manualMatch.trim());
    const steamNum = Number((manualSteam || steamQuery).trim());
    const trimmedTag = Array.from(customTag.trim()).slice(0, 32).join('');

    setEstimateLoading(true);
    setEstimateError('');

    if (activeTemplateIds.length >= 2) {
      setEstimate(null);
      estimateBatchJobs(
        {
          match_id: Number.isInteger(matchNum) && matchNum > 0 ? matchNum : undefined,
          steam32_id: Number.isInteger(steamNum) && steamNum > 0 ? steamNum : undefined,
          template_ids: activeTemplateIds,
          quality,
          bgm,
          watermark: removeWatermark ? false : undefined,
          custom_tag: trimmedTag || undefined,
          custom_clips:
            parsedCustomClipsForEstimate.length > 0 ? parsedCustomClipsForEstimate : undefined,
        },
        controller.signal,
      )
        .then((res) => {
          setBatchEstimate(res);
        })
        .catch((e) => {
          if (e instanceof Error && e.name === 'AbortError') return;
          setEstimateError(e instanceof Error ? e.message : '批量计费预估失败');
        })
        .finally(() => {
          if (!controller.signal.aborted) {
            setEstimateLoading(false);
          }
        });
    } else {
      setBatchEstimate(null);
      estimateJobCost(
        {
          match_id: Number.isInteger(matchNum) && matchNum > 0 ? matchNum : undefined,
          steam32_id: Number.isInteger(steamNum) && steamNum > 0 ? steamNum : undefined,
          template_id: templateId,
          quality,
          bgm,
          watermark: removeWatermark ? false : undefined,
          custom_tag: trimmedTag || undefined,
          custom_clips:
            parsedCustomClipsForEstimate.length > 0 ? parsedCustomClipsForEstimate : undefined,
        },
        controller.signal,
      )
        .then((res) => {
          setEstimate(res);
        })
        .catch((e) => {
          if (e instanceof Error && e.name === 'AbortError') return;
          setEstimateError(e instanceof Error ? e.message : '计费预估失败');
        })
        .finally(() => {
          if (!controller.signal.aborted) {
            setEstimateLoading(false);
          }
        });
    }

    return () => controller.abort();
  }, [
    activeTemplateIds,
    templateId,
    quality,
    bgm,
    customTag,
    removeWatermark,
    manualMatch,
    manualSteam,
    steamQuery,
    parsedCustomClipsForEstimate,
    auth.authenticated,
    auth.balance,
    auth.auth_enabled,
    auth.subscription?.quota_remaining,
    auth.guest_quota.remaining,
  ]);

  const showNotice = useCallback((msg: string, kind: '' | 'ok' | 'error' = '') => {
    setNotice(msg);
    setNoticeKind(kind);
  }, []);

  const fetchJobsList = useCallback(async () => {
    try {
      const data = await listJobs(10);
      setJobs(Array.isArray(data) ? data : []);
      setPollError('');
    } catch (e) {
      setPollError(`读取任务列表失败：${e instanceof Error ? e.message : '网络异常'}`);
    }
  }, []);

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

  const handleLookupMatches = async (rawSteam: string) => {
    const clean = rawSteam.trim();
    const steam32 = Number(clean);
    if (!clean || !Number.isInteger(steam32) || steam32 <= 0) {
      setMatchesMsg('请输入有效的数字好友代码（Steam32 ID），例如 123456789。');
      setMatchesError(true);
      setMatchesLoaded(false);
      return;
    }

    safeLocalStorageSet(STORAGE_STEAM_KEY, clean);
    setCurrentQueriedSteam(clean);
    if (!manualSteam.trim()) setManualSteam(clean);

    setLookupLoading(true);
    setShowEmptyActions(false);
    setMatchesError(false);
    setMatchesMsg('正在拉取近期 20 场战绩（含快速模式）…');

    try {
      const res = await getRecentMatches(steam32);
      setMatches(res.matches);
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
            `已找到玩家 ${who}，但 OpenDota 暂未获取到公开对局记录（含快速模式）。请在 Dota 2「设置 → 社交」中勾选「公开比赛数据」，然后点击下方「同步战绩」重试；若不愿公开战绩，也可展开手动输入单局 match_id 生成。`,
          );
        } else {
          setMatchesMsg(
            '未查到近期对局（含普通/天梯/快速模式）：请确认好友代码正确、已在 Dota 2 设置中开启「公开比赛数据」，或点击下方「同步战绩」刷新后再试。',
          );
        }
        setShowEmptyActions(true);
      } else {
        setShowEmptyActions(false);
        setMatchesMsg(
          `已加载最近 ${res.matches.length} 场对局（支持先免费「预览高光」选片，或直接一键/双出生成）`,
        );
      }
    } catch (e) {
      setMatches([]);
      setMatchesLoaded(false);
      setShowEmptyActions(false);
      setMatchesError(true);
      setMatchesMsg(`查询战绩失败：${e instanceof Error ? e.message : '未知错误'}`);
    } finally {
      setLookupLoading(false);
    }
  };

  const handleRefreshPlayer = async () => {
    const clean = (currentQueriedSteam || steamQuery).trim();
    const steam32 = Number(clean);
    if (!clean || !Number.isInteger(steam32) || steam32 <= 0) return;

    setRefreshingPlayer(true);
    try {
      await refreshPlayer(steam32);
      setMatchesError(false);
      setMatchesMsg(
        '已向 OpenDota 提交同步请求，3 秒后自动重查（若刚开启公开比赛数据，完整同步可能需要 1–2 分钟）…',
      );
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
        );
        return;
      }
      if (err.code === 'FEATURE_REQUIRES_LOGIN' || err.code === 'GUEST_QUOTA_EXCEEDED') {
        showNotice(`${prefix}${err.message}（请登录后继续）`, 'error');
        return;
      }
      if (err.code === 'INSUFFICIENT_CREDITS') {
        const detail =
          err.requiredCredits != null && err.availableCredits != null
            ? `（需 ${err.requiredCredits} 积分，当前可用 ${err.availableCredits} 积分）`
            : '';
        showNotice(`${prefix}${err.message}${detail}`, 'error');
        return;
      }
      if (err.code === 'SUBSCRIPTION_REQUIRED') {
        showNotice(`${prefix}${err.message || '该功能为创作者月卡/季卡专属权益'}`, 'error');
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

  // Phase 4: 打开高光预览弹窗
  const openHighlightPreview = useCallback(
    async (matchId: number, steam32Id: number, forceReparse = false) => {
      previewAbortRef.current?.abort();
      const controller = new AbortController();
      previewAbortRef.current = controller;

      setPreviewTarget({ matchId, steam32Id });
      setPreviewLoading(true);
      setPreviewError('');
      if (!forceReparse) {
        setPreviewData(null);
      }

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
        }
      }
    },
    [],
  );

  const handleSubmitFromPreview = async (selectedClips: CustomClipReq[]) => {
    if (!previewTarget) return;
    setPreviewSubmitting(true);
    setCustomTagWarning('');
    try {
      await submitSingleOrBatch({
        matchId: previewTarget.matchId,
        steam32Id: previewTarget.steam32Id,
        customClips: selectedClips,
        clipSource: 'preview',
      });
      setPreviewTarget(null);
    } catch (e) {
      handleJobSubmitError('预览选片提交失败：', e);
    } finally {
      setPreviewSubmitting(false);
    }
  };

  // Phase 4: 创作者预设操作
  const handleApplyPreset = (preset: CreatorPreset) => {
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

  // Phase 4: 赛后自动监测操作
  const handleSaveWatch = async (nextEnabled?: boolean) => {
    const enabledVal = typeof nextEnabled === 'boolean' ? nextEnabled : watchEnabledDraft;
    const steamStr = (
      currentQueriedSteam ||
      steamQuery ||
      manualSteam ||
      (watchConfig?.steam32_id ? String(watchConfig.steam32_id) : '')
    ).trim();
    const steam32 = Number(steamStr);
    if (!Number.isInteger(steam32) || steam32 <= 0) {
      showNotice('请先在上方填写有效的 Dota 2 好友代码（Steam32 ID）后再配置自动监测', 'error');
      return;
    }

    const parsedMinKills = Number(watchMinKillsDraft);
    const minKills = Number.isFinite(parsedMinKills)
      ? Math.max(5, Math.min(30, Math.round(parsedMinKills)))
      : 10;

    setWatchSaving(true);
    try {
      const res = await updateWatchConfig({
        steam32_id: steam32,
        enabled: enabledVal,
        min_kills: minKills,
        notify_wechat: false,
      });
      setWatchConfig(res.watch);
      setWatchEligible(Boolean(res.eligible));
      setWatchEnabledDraft(Boolean(res.watch.enabled));
      setWatchMinKillsDraft(String(res.watch.min_kills));
      showNotice(
        res.watch.enabled
          ? `已开启赛后自动监测（Steam32 ${res.watch.steam32_id}，阈值 ≥ ${res.watch.min_kills} 杀）`
          : '已关闭赛后自动监测',
        'ok',
      );
    } catch (e) {
      if (e instanceof ApiError && e.code === 'SUBSCRIPTION_REQUIRED') {
        showNotice(e.message || '赛后自动监测为创作者月卡/季卡专属权益，请先开通会员', 'error');
      } else {
        showNotice(`更新监测设置失败：${e instanceof Error ? e.message : '未知错误'}`, 'error');
      }
    } finally {
      setWatchSaving(false);
    }
  };

  const handleCheckWatchNow = async () => {
    setWatchChecking(true);
    try {
      const res = await checkWatchNow();
      if (Array.isArray(res.new_alerts) && res.new_alerts.length > 0) {
        setWatchAlerts((prev) => {
          const existing = new Set(prev.map((a) => a.alert_id));
          const merged = [
            ...res.new_alerts.filter((a) => !existing.has(a.alert_id)),
            ...prev,
          ];
          return merged;
        });
        showNotice(
          `扫描完成（共检查 ${res.checked_matches} 场），发现 ${res.new_alerts.length} 条新高光对局提醒！`,
          'ok',
        );
      } else {
        showNotice(`扫描完成（共检查 ${res.checked_matches} 场），暂无新的高光对局提醒`, '');
      }
    } catch (e) {
      if (e instanceof ApiError) {
        if (e.code === 'WATCH_NOT_CONFIGURED') {
          showNotice('请先保存赛后自动监测配置后再点击立即检测', 'error');
          return;
        }
        if (e.code === 'RATE_LIMITED') {
          showNotice(e.message || '检测过于频繁，请稍候 1 分钟后再试', 'error');
          return;
        }
        if (e.code === 'SUBSCRIPTION_REQUIRED') {
          showNotice(e.message || '赛后自动监测为创作者月卡/季卡专属权益', 'error');
          return;
        }
      }
      showNotice(`立即检测失败：${e instanceof Error ? e.message : '未知错误'}`, 'error');
    } finally {
      setWatchChecking(false);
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
      showNotice(`已删除任务 ${job.job_id}`, 'ok');
      await Promise.all([fetchJobsList(), refreshAuth()]);
    } catch (e) {
      showNotice(`删除失败：${e instanceof Error ? e.message : '未知错误'}`, 'error');
      await fetchJobsList();
    }
  };

  const handleReRenderJob = async (job: Job, targetTemplateId: string) => {
    setCustomTagWarning('');
    try {
      const ro = job.render_options;
      const res = await createJob({
        match_id: job.match_id,
        steam32_id: job.steam32_id,
        template_id: targetTemplateId,
        quality: ro?.quality || quality,
        bgm: typeof ro?.bgm === 'string' ? ro.bgm : bgm,
        watermark:
          typeof ro?.watermark === 'boolean' ? ro.watermark : removeWatermark ? false : undefined,
        custom_tag:
          ro?.custom_tag || Array.from(customTag.trim()).slice(0, 32).join('') || undefined,
        custom_clips:
          ro?.custom_clips && ro.custom_clips.length > 0 ? ro.custom_clips : undefined,
      });
      const targetName = templates.find((t) => t.id === targetTemplateId)?.name || targetTemplateId;
      if (res.reused) {
        showNotice(`已复用该模板任务 ${res.job_id}（${statusText(res.status)}）`, '');
      } else {
        showNotice(`已提交换模板重剪：${targetName}`, 'ok');
      }
      await Promise.all([fetchJobsList(), refreshAuth()]);
    } catch (e) {
      handleJobSubmitError('换模板重剪失败：', e);
    }
  };

  const isGuestLocked = auth.auth_enabled && !auth.authenticated;
  const secondaryOptions = templates.filter((t) => t.id !== templateId);

  return (
    <main className="page-main">
      <div className="page-header">
        <div>
          <h1>高光创作工作台</h1>
          <p className="page-sub">
            输入 Dota 2 好友代码查近期战绩，支持免费先预览选片、一键横竖屏双出与三端爆款发布套件。
          </p>
        </div>
      </div>

      {referralBanner && (
        <div className="notice ok">
          <span>{referralBanner}</span>
          <button type="button" className="secondary sm" onClick={clearReferralBanner}>
            知道了
          </button>
        </div>
      )}

      {/* 0. 赛后自动监测未读提醒横幅 */}
      {watchAlerts.length > 0 && (
        <section className="card watch-alerts-card" data-testid="watch-alerts-banner">
          <div className="card-title">
            <span>
              赛后高光提醒 <span className="pill gold">{watchAlerts.length} 条未读</span>
            </span>
            <span className="hint">自动监测到的高杀 / 高 KDA 胜局，可直接预览选片或一键出片</span>
          </div>
          <div className="watch-alert-list">
            {watchAlerts.map((alert) => (
              <div
                key={alert.alert_id}
                className="watch-alert-row"
                data-testid={`watch-alert-${alert.alert_id}`}
              >
                <div className="watch-alert-info">
                  <strong>{alert.hero_cn || '未知英雄'}</strong>
                  <span className={`pill ${alert.win ? 'win' : 'loss'}`}>
                    {alert.win ? '胜' : '负'}
                  </span>
                  <span className="pill info mono">
                    {alert.kills}/{alert.deaths}/{alert.assists}
                  </span>
                  <span className="watch-alert-reason">{alert.reason}</span>
                  <span className="hint mono">#{alert.match_id}</span>
                </div>
                <div className="watch-alert-actions">
                  <button
                    type="button"
                    className="secondary sm"
                    onClick={() => void openHighlightPreview(alert.match_id, alert.steam32_id)}
                  >
                    预览选片
                  </button>
                  <button
                    type="button"
                    className="sm"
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
                    className="secondary sm"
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

      {/* 1. 全局渲染参数 */}
      <section className="card" aria-label="全局渲染设置">
        <div className="card-title">
          <span>渲染参数设置</span>
          <span className="hint">一键生成与手动提交共用 · 换参数秒级复用母带</span>
        </div>

        {/* Phase 4: 创作者预设栏 */}
        {canAccessPersonalCreatorApis && (
          <div className="presets-bar" data-testid="presets-bar">
            <div className="presets-bar-head">
              <span className="presets-label">
                创作者预设（{presets.length}/{maxPresets}）：
              </span>
              <div className="presets-pills">
                {presets.length === 0 ? (
                  <span className="hint">暂无预设，可将常用双出/BGM/角标组合保存为预设</span>
                ) : (
                  presets.map((p) => (
                    <div key={p.preset_id} className="preset-chip" data-testid={`preset-${p.preset_id}`}>
                      <button
                        type="button"
                        className="preset-apply-btn"
                        onClick={() => handleApplyPreset(p)}
                        title={`应用预设：${p.template_ids.join(' + ')}`}
                      >
                        {p.is_default ? '★ ' : ''}
                        {p.name}
                        {p.template_ids.length >= 2 ? ' (双出)' : ''}
                      </button>
                      <button
                        type="button"
                        className="preset-del-btn"
                        aria-label={`删除预设 ${p.name}`}
                        onClick={() => void handleDeletePreset(p)}
                      >
                        ×
                      </button>
                    </div>
                  ))
                )}
              </div>
              <button
                type="button"
                className="secondary sm"
                onClick={() => setShowPresetForm((v) => !v)}
              >
                {showPresetForm ? '收起' : '+ 保存当前为预设'}
              </button>
            </div>

            {showPresetForm && (
              <form className="preset-form" onSubmit={(e) => void handleSavePreset(e)}>
                <input
                  aria-label="预设名称"
                  maxLength={32}
                  value={presetName}
                  onChange={(e) => setPresetName(e.target.value)}
                  placeholder="预设名称，如：B站+抖音双出常用"
                />
                <label className="check">
                  <input
                    type="checkbox"
                    checked={presetIsDefault}
                    onChange={(e) => setPresetIsDefault(e.target.checked)}
                  />
                  <span>设为默认</span>
                </label>
                <button type="submit" className="sm" disabled={presetSaving}>
                  {presetSaving ? '保存中…' : '保存预设'}
                </button>
              </form>
            )}
          </div>
        )}

        <div className="settings-grid">
          <div>
            <label htmlFor="template">视频模板</label>
            <select
              id="template"
              name="template_id"
              value={templateId}
              onChange={(e) => setTemplateId(e.target.value)}
            >
              {templates.map((t) => (
                <option key={t.id} value={t.id}>
                  {templateOptionLabel(t)}
                  {premiumTemplateIds.includes(t.id) ? ' [高级]' : ''}
                </option>
              ))}
            </select>
          </div>

          <div>
            <label htmlFor="quality">画质档位</label>
            <select
              id="quality"
              name="quality"
              value={quality}
              onChange={(e) => setQuality(e.target.value as 'social' | 'high')}
            >
              <option value="social">社交分享版（推荐，微信友好）</option>
              <option value="high">
                1080p60 原画版{isGuestLocked ? '（需登录）' : ''}
              </option>
            </select>
          </div>

          <div>
            <label htmlFor="bgm">背景音乐（BGM）</label>
            <select id="bgm" name="bgm" value={bgm} onChange={(e) => setBgm(e.target.value)}>
              <option value="">跟随模板</option>
              <option value="none">纯游戏原声</option>
              <option value="epic">史诗电竞</option>
              <option value="edm">电音高燃</option>
              <option value="hype">节奏卡点</option>
            </select>
          </div>

          <div>
            <label htmlFor="custom-tag">
              主播自定义角标（可选{isGuestLocked ? ' · 需登录' : ''}）
            </label>
            <input
              id="custom-tag"
              name="custom_tag"
              maxLength={32}
              aria-invalid={Boolean(customTagWarning)}
              value={customTag}
              onChange={(e) => {
                setCustomTag(e.target.value);
                if (customTagWarning) setCustomTagWarning('');
              }}
              placeholder="如：抖音@刀塔老哥（限32字）"
            />
            {customTagWarning && (
              <div className="err" role="alert" data-testid="custom-tag-warning">
                {customTagWarning}
              </div>
            )}
          </div>
        </div>

        <div className="settings-extras">
          <div style={{ display: 'flex', alignItems: 'center', gap: 16, flexWrap: 'wrap' }}>
            <label className="check" htmlFor="no-watermark">
              <input
                id="no-watermark"
                type="checkbox"
                checked={removeWatermark}
                onChange={(e) => setRemoveWatermark(e.target.checked)}
              />
              <span>
                去除品牌水印
                {isGuestLocked
                  ? '（登录后解锁）'
                  : auth.subscription?.status === 'active'
                    ? '（会员默认无水印）'
                    : ''}
              </span>
            </label>

            {/* Phase 4: 横竖屏双出开关 */}
            <label className="check" htmlFor="dual-export">
              <input
                id="dual-export"
                type="checkbox"
                disabled={templates.length < 2}
                checked={dualExport}
                onChange={(e) => setDualExport(e.target.checked)}
              />
              <span>横竖屏双出（16:9 + 9:16 一次解析，第二套享母带复用价）</span>
            </label>
          </div>

          <span className="hint" style={{ fontSize: 12, color: 'var(--muted)' }}>
            {selectedTemplate.description}
            {selectedTemplate.width && selectedTemplate.height
              ? `（${selectedTemplate.width}×${selectedTemplate.height} @ ${selectedTemplate.fps || 60}fps）`
              : ''}
          </span>
        </div>

        {dualExport && secondaryOptions.length > 0 && (
          <div className="dual-export-row" data-testid="dual-export-panel">
            <label htmlFor="secondary-template">副模板（双出第二套，自动享母带复用折扣）</label>
            <select
              id="secondary-template"
              aria-label="副模板（双出）"
              value={secondaryTemplateId}
              onChange={(e) => setSecondaryTemplateId(e.target.value)}
            >
              {secondaryOptions.map((t) => (
                <option key={t.id} value={t.id}>
                  {templateOptionLabel(t)}
                  {premiumTemplateIds.includes(t.id) ? ' [高级]' : ''}
                </option>
              ))}
            </select>
          </div>
        )}
      </section>

      {/* 1.2 实时计费条（单任务 / 双出批量） */}
      {activeTemplateIds.length >= 2 ? (
        <div
          className={`cost-bar${batchEstimate && !batchEstimate.allowed ? ' blocked' : ''}`}
          data-testid="batch-cost-preview-bar"
        >
          <div className="cost-bar-left">
            <div className="cost-bar-head">
              <span className="pill purple">横竖屏双出 · 2 套模板</span>
              {estimateLoading && !batchEstimate ? (
                <span className="page-sub">正在计算双出批量预估…</span>
              ) : batchEstimate ? (
                <>
                  <span className="cost-amount">
                    {!auth.auth_enabled
                      ? '开源免费模式 · 预计 0 积分'
                      : `双出总计消耗 ${batchEstimate.total_cost_credits} 积分`}
                  </span>
                  {auth.auth_enabled && (
                    <span className="pill neutral">
                      当前可用 {batchEstimate.available_credits} 积分
                    </span>
                  )}
                  {batchEstimate.sub_quota_used > 0 && (
                    <span className="pill gold">
                      月卡抵扣 {batchEstimate.sub_quota_used} 次（剩余{' '}
                      {batchEstimate.sub_quota_remaining} 次）
                    </span>
                  )}
                </>
              ) : (
                <span className="err" style={{ marginTop: 0 }}>
                  {estimateError || '双出计费预估暂不可用'}
                </span>
              )}
            </div>

            {batchEstimate && Array.isArray(batchEstimate.items) && (
              <div className="cost-breakdown">
                {batchEstimate.items.map((item, idx) => {
                  const tName =
                    templates.find((t) => t.id === item.template_id)?.name || item.template_id;
                  return (
                    <span key={item.template_id} className="cost-breakdown-item">
                      #{idx + 1} {tName}: {item.decision.cost_credits} 积分
                      {item.decision.has_master_tape ? '（母带复用价）' : ''}
                    </span>
                  );
                })}
              </div>
            )}

            {batchEstimate && !batchEstimate.allowed && (
              <div className="err" style={{ marginTop: 2 }}>
                {batchEstimate.denial_message || '当前权益或余额不足以提交双出批次'}
              </div>
            )}
          </div>

          {batchEstimate && !batchEstimate.allowed && (
            <div className="cost-bar-actions">
              {(batchEstimate.denial_code === 'FEATURE_REQUIRES_LOGIN' ||
                batchEstimate.denial_code === 'GUEST_QUOTA_EXCEEDED') && (
                <button type="button" className="sm" onClick={() => openAuthModal('login')}>
                  立即登录解锁
                </button>
              )}
              {batchEstimate.denial_code === 'INSUFFICIENT_CREDITS' && (
                <Link to="/billing" className="btn gold sm">
                  前往充值 / 开月卡
                </Link>
              )}
            </div>
          )}
        </div>
      ) : (
        <CostPreviewBar
          authEnabled={auth.auth_enabled}
          decision={estimate}
          loading={estimateLoading}
          error={estimateError}
          onOpenLogin={() => openAuthModal('login')}
        />
      )}

      {/* 1.5 模板画廊与样片预览 */}
      <TemplatePicker
        templates={templates}
        selectedId={templateId}
        premiumTemplateIds={premiumTemplateIds}
        onSelect={(tid) => {
          setTemplateId(tid);
          const tpl = templates.find((x) => x.id === tid);
          if (tpl) showNotice(`已切换默认模板为：${tpl.name}`, 'ok');
        }}
      />

      {/* 2. 主入口：查近期战绩 */}
      <section className="card" aria-label="查近期战绩">
        <div className="card-title">
          <span>近期战绩一键出片</span>
          <span className="hint">自动记忆好友代码，支持免费预览选片与双出生成</span>
        </div>

        <form
          className="lookup-row"
          noValidate
          onSubmit={(e) => {
            e.preventDefault();
            void handleLookupMatches(steamQuery);
          }}
        >
          <div className="lookup-field">
            <label htmlFor="steam-query">Dota 2 好友代码（Steam32）</label>
            <input
              id="steam-query"
              inputMode="numeric"
              value={steamQuery}
              onChange={(e) => setSteamQuery(e.target.value)}
              placeholder="例如 123456789"
              autoComplete="off"
            />
          </div>
          <button type="submit" disabled={lookupLoading}>
            {lookupLoading ? '查询中…' : '查近期战绩'}
          </button>
        </form>

        <div className="field-help">
          提示：好友代码即「游戏内个人资料右上角数字」，支持普通、天梯及快速模式（Turbo），需在
          Dota 2「设置 → 社交」中开启“公开比赛数据”。
        </div>

        {matchesMsg && (
          <div className={`matches-msg${matchesError ? ' error' : ''}`}>{matchesMsg}</div>
        )}

        {showEmptyActions && (
          <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap', marginTop: 8 }}>
            <button
              type="button"
              className="secondary sm"
              disabled={refreshingPlayer}
              onClick={() => void handleRefreshPlayer()}
            >
              {refreshingPlayer ? '正在请求同步…' : '同步战绩（刷新 OpenDota）'}
            </button>
            <button
              type="button"
              className="secondary sm"
              onClick={() => {
                setAdvancedOpen(true);
                if (currentQueriedSteam && !manualSteam.trim()) {
                  setManualSteam(currentQueriedSteam);
                }
              }}
            >
              展开手动输入 match_id
            </button>
          </div>
        )}

        {matchesLoaded && matches.length > 0 && (
          <div className="matches-wrap">
            <div className="matches-scroll">
              {matches.slice(0, 20).map((m) => {
                const hName = m.hero_cn?.trim() ? m.hero_cn.trim() : `英雄 #${m.hero_id}`;
                const modeName = GAME_MODE_TEXT[m.game_mode] || '';
                const isSubmitting = submittingMatchId === m.match_id;
                const matchSteam = Number(currentQueriedSteam || steamQuery);
                return (
                  <div key={m.match_id} className="match-row">
                    <div className="match-hero">
                      <div className="match-hero-name">
                        <span>{hName}</span>
                        {m.game_mode === 23 && <span className="pill neutral">快速模式</span>}
                        {m.replay_expired && (
                          <span
                            className="pill warn"
                            title="超过 10 天的对局 Valve CDN 回放可能已清理"
                          >
                            回放可能过期
                          </span>
                        )}
                      </div>
                      <div className="match-sub">
                        #{m.match_id}
                        {modeName ? ` · ${modeName}` : ''}
                      </div>
                    </div>

                    <div className="match-result">
                      <span className={`pill ${m.win ? 'win' : 'loss'}`}>
                        {m.win ? '胜' : '负'}
                      </span>
                    </div>

                    <div className="match-kda">
                      <span className="kda">
                        <span className="k">{m.kills}</span>
                        <span className="sep">/</span>
                        <span className="d">{m.deaths}</span>
                        <span className="sep">/</span>
                        <span className="a">{m.assists}</span>
                      </span>
                    </div>

                    <div className="match-dur">{fmtSec(m.duration)}</div>
                    <div className="match-time" title={fmtExactTime(m.start_time)}>
                      {fmtRelativeTime(m.start_time)}
                    </div>

                    <div className="match-action">
                      <button
                        type="button"
                        className="secondary sm"
                        disabled={m.replay_expired}
                        title={
                          m.replay_expired
                            ? '回放可能已过期'
                            : '0 积分免费解析并勾选高光片段'
                        }
                        onClick={() => void openHighlightPreview(m.match_id, matchSteam)}
                      >
                        预览高光
                      </button>
                      <button
                        type="button"
                        className={m.replay_expired ? 'secondary sm' : 'sm'}
                        disabled={isSubmitting}
                        onClick={() => void handleOneClickMatch(m.match_id, matchSteam)}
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
          </div>
        )}
      </section>

      {/* 2.5 赛后自动监测控制条 */}
      <section className="card" aria-label="赛后自动监测" data-testid="watch-control-card">
        <div className="card-title">
          <span>
            赛后高光自动监测{' '}
            {watchEligible ? (
              <span className="pill ok">已解锁</span>
            ) : (
              <span className="pill gold">创作者月卡专属</span>
            )}
          </span>
          <span className="hint">
            {watcherEnabledOnServer
              ? '后台巡检已开启，自动发现高杀/高 KDA 胜局'
              : '可随时点击「立即检测」扫描近期高光对局'}
          </span>
        </div>

        {!canAccessPersonalCreatorApis ? (
          <div className="watch-guest-row">
            <span className="hint">登录后可保存创作者预设并开启赛后高光自动监测。</span>
            <button type="button" className="secondary sm" onClick={() => openAuthModal('login')}>
              立即登录
            </button>
          </div>
        ) : (
          <div className="watch-controls-row">
            <label className="check" htmlFor="watch-enabled">
              <input
                id="watch-enabled"
                type="checkbox"
                checked={watchEnabledDraft}
                disabled={watchSaving}
                onChange={(e) => {
                  const next = e.target.checked;
                  setWatchEnabledDraft(next);
                  void handleSaveWatch(next);
                }}
              />
              <span>开启赛后自动监测</span>
            </label>

            <label className="watch-kills-field">
              <span>最低击杀提醒阈值</span>
              <input
                type="number"
                min={5}
                max={30}
                aria-label="最低击杀阈值"
                value={watchMinKillsDraft}
                onChange={(e) => setWatchMinKillsDraft(e.target.value)}
              />
            </label>

            <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
              <button
                type="button"
                className="secondary sm"
                disabled={watchSaving}
                onClick={() => void handleSaveWatch()}
              >
                {watchSaving ? '保存中…' : '保存监测设置'}
              </button>
              <button
                type="button"
                className="secondary sm"
                disabled={watchChecking}
                onClick={() => void handleCheckWatchNow()}
              >
                {watchChecking ? '检测中…' : '立即检测'}
              </button>
              {auth.auth_enabled && !watchEligible && (
                <Link to="/billing" className="btn gold sm">
                  开通月卡解锁
                </Link>
              )}
            </div>
          </div>
        )}
      </section>

      {/* 3. 折叠高级区 */}
      <details
        className="advanced"
        open={advancedOpen}
        onToggle={(e) => setAdvancedOpen(e.currentTarget.open)}
      >
        <summary>高级选项：手动输入 match_id / 自定义片段时间段 / 强制重录</summary>
        <div className="advanced-body">
          <form noValidate onSubmit={(e) => void handleManualSubmit(e)}>
            <div className="manual-grid">
              <div>
                <label htmlFor="manual-match">比赛 ID（match_id）</label>
                <input
                  id="manual-match"
                  name="match_id"
                  inputMode="numeric"
                  value={manualMatch}
                  onChange={(e) => setManualMatch(e.target.value)}
                  placeholder="例如 8000000000"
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
                  placeholder="例如 123456789"
                  required
                />
              </div>
            </div>

            <div className="clips-builder">
              <div className="clips-builder-head">
                <span>
                  自定义片段时间段（可选，1–4 条，单段 ≤ 120 秒；留空则自动识别高光
                  {isGuestLocked ? ' · 需登录' : ''}）
                </span>
                <button
                  type="button"
                  className="secondary sm"
                  disabled={clipDrafts.length >= 4}
                  onClick={addClipDraft}
                >
                  {clipDrafts.length >= 4 ? '已达上限 (4/4)' : '+ 添加时间段'}
                </button>
              </div>
              <div className="clip-rows">
                {clipDrafts.map((row) => (
                  <div key={row.key} className="clip-row">
                    <input
                      aria-label="开始时间（分:秒）"
                      placeholder="开始 28:30"
                      value={row.start}
                      onChange={(e) => updateClipDraft(row.key, 'start', e.target.value)}
                    />
                    <span className="tilde">~</span>
                    <input
                      aria-label="结束时间（分:秒）"
                      placeholder="结束 28:55"
                      value={row.end}
                      onChange={(e) => updateClipDraft(row.key, 'end', e.target.value)}
                    />
                    <input
                      className="clip-label-input"
                      aria-label="片段标签"
                      placeholder="标签（如：极限反杀）"
                      maxLength={32}
                      value={row.label}
                      onChange={(e) => updateClipDraft(row.key, 'label', e.target.value)}
                    />
                    <button
                      type="button"
                      className="secondary sm clip-rm-btn"
                      title="移除该时间段"
                      onClick={() => removeClipDraft(row.key)}
                    >
                      ×
                    </button>
                  </div>
                ))}
              </div>
            </div>

            <div className="advanced-foot">
              <label className="check" htmlFor="force">
                <input
                  id="force"
                  name="force"
                  type="checkbox"
                  checked={force}
                  onChange={(e) => setForce(e.target.checked)}
                />
                强制重录（忽略已缓存的同参数任务与母带）
              </label>
              <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
                <button
                  type="button"
                  className="secondary"
                  disabled={manualSubmitting}
                  onClick={handleManualPreview}
                >
                  先预览高光
                </button>
                <button type="submit" disabled={manualSubmitting}>
                  {manualSubmitting ? '提交中…' : dualExport ? '双出提交任务' : '提交手动任务'}
                </button>
              </div>
            </div>
          </form>
        </div>
      </details>

      {/* 4. 最近任务列表 */}
      <div className="section-bar">
        <h2>最近生成任务</h2>
        <div style={{ display: 'flex', alignItems: 'center', gap: 10 }}>
          {jobs.length > 0 && <span className="count">显示最近 {jobs.length} 条</span>}
          <Link to="/jobs" className="btn secondary sm">
            查看全部成片库 →
          </Link>
        </div>
      </div>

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
          <button type="button" className="secondary sm" onClick={() => setNotice('')}>
            关闭
          </button>
        </div>
      )}

      {jobs.length === 0 ? (
        <div className="empty">暂无任务，输入上方好友代码查询战绩即可一键生成高光。</div>
      ) : (
        <div className="list">
          {jobs.map((job) => (
            <JobCard
              key={job.job_id}
              job={job}
              templates={templates}
              onDelete={handleDeleteJob}
              onReRender={handleReRenderJob}
              onOpenPublishKit={(item) => setPublishKitJob(item)}
              onNotify={showNotice}
            />
          ))}
        </div>
      )}

      {/* Phase 4 弹窗：交互式高光预览选片 */}
      <HighlightPreviewModal
        open={Boolean(previewTarget)}
        matchId={previewTarget?.matchId || 0}
        steam32Id={previewTarget?.steam32Id || 0}
        preview={previewData}
        loading={previewLoading}
        error={previewError}
        dualExport={activeTemplateIds.length >= 2}
        submitting={previewSubmitting}
        onClose={() => {
          previewAbortRef.current?.abort();
          setPreviewTarget(null);
        }}
        onRefresh={() => {
          if (previewTarget) {
            void openHighlightPreview(previewTarget.matchId, previewTarget.steam32Id, true);
          }
        }}
        onSubmitSelected={handleSubmitFromPreview}
        onManualFallback={() => {
          if (previewTarget) {
            setManualMatch(String(previewTarget.matchId));
            setManualSteam(String(previewTarget.steam32Id));
          }
          setAdvancedOpen(true);
          if (clipDrafts.length === 0) addClipDraft();
        }}
      />

      {/* Phase 4 弹窗：发布套件与剪映草稿 */}
      <PublishKitModal
        open={Boolean(publishKitJob)}
        job={publishKitJob}
        onClose={() => setPublishKitJob(null)}
        onNotify={showNotice}
      />
    </main>
  );
}

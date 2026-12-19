import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { Link } from 'react-router-dom';
import { trackEvent } from '../api/analytics';
import { estimateJobCost, getBillingPlans } from '../api/billing';
import { ApiError } from '../api/client';
import {
  createJob,
  deleteJob,
  getRecentMatches,
  listJobs,
  listTemplates,
  refreshPlayer,
} from '../api/jobs';
import { CostPreviewBar } from '../components/CostPreviewBar';
import { JobCard } from '../components/JobCard';
import { TemplatePicker } from '../components/TemplatePicker';
import { useAuth } from '../context/AuthContext';
import type {
  CustomClipReq,
  Job,
  PolicyDecision,
  RecentMatch,
  Template,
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

export function Studio() {
  const { auth, openAuthModal, refreshAuth, referralBanner, clearReferralBanner } = useAuth();

  // 模板与定价
  const [templates, setTemplates] = useState<Template[]>([FALLBACK_TEMPLATE]);
  const [templateId, setTemplateId] = useState<string>(FALLBACK_TEMPLATE.id);
  const [premiumTemplateIds, setPremiumTemplateIds] = useState<string[]>(['douyin-headline-9x16']);

  // 全局渲染选项
  const [quality, setQuality] = useState<'social' | 'high'>('social');
  const [bgm, setBgm] = useState<string>('');
  const [customTag, setCustomTag] = useState<string>('');
  const [customTagWarning, setCustomTagWarning] = useState<string>('');
  const [removeWatermark, setRemoveWatermark] = useState<boolean>(false);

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

  // 计费实时预估
  const [estimate, setEstimate] = useState<PolicyDecision | null>(null);
  const [estimateLoading, setEstimateLoading] = useState(false);
  const [estimateError, setEstimateError] = useState('');

  // 最近任务与提示（严格分离 notice 与 pollError）
  const [jobs, setJobs] = useState<Job[]>([]);
  const [notice, setNotice] = useState('');
  const [noticeKind, setNoticeKind] = useState<'' | 'ok' | 'error'>('');
  const [pollError, setPollError] = useState('');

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
        const list = Array.isArray(res.templates) && res.templates.length > 0 ? res.templates : [FALLBACK_TEMPLATE];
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

  const parsedCustomClipsForEstimate = useMemo<CustomClipReq[]>(() => {
    const out: CustomClipReq[] = [];
    for (const row of clipDrafts) {
      const s = parseTimeSec(row.start);
      const e = parseTimeSec(row.end);
      if (s !== null && e !== null && Number.isFinite(s) && Number.isFinite(e) && s >= 0 && e > s && e - s <= 120) {
        out.push({ start_sec: s, end_sec: e, label: row.label.trim() || undefined });
      }
    }
    return out;
  }, [clipDrafts]);

  // 实时请求 POST /api/billing/estimate
  useEffect(() => {
    const controller = new AbortController();
    const matchNum = Number(manualMatch.trim());
    const steamNum = Number((manualSteam || steamQuery).trim());
    const trimmedTag = Array.from(customTag.trim()).slice(0, 32).join('');

    const payload = {
      match_id: Number.isInteger(matchNum) && matchNum > 0 ? matchNum : undefined,
      steam32_id: Number.isInteger(steamNum) && steamNum > 0 ? steamNum : undefined,
      template_id: templateId,
      quality,
      bgm,
      watermark: removeWatermark ? false : undefined,
      custom_tag: trimmedTag || undefined,
      custom_clips: parsedCustomClipsForEstimate.length > 0 ? parsedCustomClipsForEstimate : undefined,
    };

    setEstimateLoading(true);
    setEstimateError('');
    estimateJobCost(payload, controller.signal)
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

    return () => controller.abort();
  }, [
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
          `已加载最近 ${res.matches.length} 场对局（点击「一键生成高光」将使用上方渲染参数）`,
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
    }
    showNotice(`${prefix}${err instanceof Error ? err.message : '未知错误'}`, 'error');
  };

  const handleOneClickMatch = async (matchId: number, steam32: number) => {
    setSubmittingMatchId(matchId);
    setCustomTagWarning('');
    try {
      const trimmedTag = Array.from(customTag.trim()).slice(0, 32).join('');
      const res = await createJob({
        match_id: matchId,
        steam32_id: steam32,
        template_id: templateId,
        force,
        quality,
        bgm,
        watermark: removeWatermark ? false : undefined,
        custom_tag: trimmedTag || undefined,
      });

      if (res.reused) {
        showNotice(
          `已复用同参数任务 ${res.job_id}（${statusText(res.status)}），如需重录可在高级选项勾选「强制重录」`,
          '',
        );
      } else {
        const costInfo = res.cost_credits ? ` · 已冻结 ${res.cost_credits} 积分` : '';
        showNotice(`已提交高光任务 ${res.job_id}（比赛 #${matchId}${costInfo}）`, 'ok');
      }
      await Promise.all([fetchJobsList(), refreshAuth()]);
    } catch (e) {
      handleJobSubmitError('一键生成提交失败：', e);
    } finally {
      setSubmittingMatchId(null);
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
      if (startSec === null || endSec === null || !Number.isFinite(startSec) || !Number.isFinite(endSec)) {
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
      const trimmedTag = Array.from(customTag.trim()).slice(0, 32).join('');
      const res = await createJob({
        match_id: matchID,
        steam32_id: steam32,
        template_id: templateId,
        force,
        quality,
        bgm,
        watermark: removeWatermark ? false : undefined,
        custom_tag: trimmedTag || undefined,
        custom_clips: customClips.length > 0 ? customClips : undefined,
      });

      if (res.reused) {
        showNotice(
          `已复用相同任务 ${res.job_id}（${statusText(res.status)}），勾选「强制重录」可重新生成`,
          '',
        );
      } else {
        showNotice(
          `已提交任务 ${res.job_id}${customClips.length ? `（含 ${customClips.length} 条自定义片段）` : ''}`,
          'ok',
        );
      }
      await Promise.all([fetchJobsList(), refreshAuth()]);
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
        watermark: typeof ro?.watermark === 'boolean' ? ro.watermark : removeWatermark ? false : undefined,
        custom_tag: ro?.custom_tag || Array.from(customTag.trim()).slice(0, 32).join('') || undefined,
        custom_clips: ro?.custom_clips && ro.custom_clips.length > 0 ? ro.custom_clips : undefined,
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

  return (
    <main className="page-main">
      <div className="page-header">
        <div>
          <h1>高光创作工作台</h1>
          <p className="page-sub">
            输入 Dota 2 好友代码查近期战绩，一键自动录制并合成 16:9 / 9:16 电竞高光视频。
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

      {/* 1. 全局渲染参数 */}
      <section className="card" aria-label="全局渲染设置">
        <div className="card-title">
          <span>渲染参数设置</span>
          <span className="hint">一键生成与手动提交共用 · 换参数秒级复用母带</span>
        </div>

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
          <span className="hint" style={{ fontSize: 12, color: 'var(--muted)' }}>
            {selectedTemplate.description}
            {selectedTemplate.width && selectedTemplate.height
              ? `（${selectedTemplate.width}×${selectedTemplate.height} @ ${selectedTemplate.fps || 60}fps）`
              : ''}
          </span>
        </div>
      </section>

      {/* 1.2 实时计费条 */}
      <CostPreviewBar
        authEnabled={auth.auth_enabled}
        decision={estimate}
        loading={estimateLoading}
        error={estimateError}
        onOpenLogin={() => openAuthModal('login')}
      />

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
          <span className="hint">自动记忆好友代码，免查 match_id</span>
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
                        className={m.replay_expired ? 'secondary sm' : 'sm'}
                        disabled={isSubmitting}
                        onClick={() =>
                          void handleOneClickMatch(
                            m.match_id,
                            Number(currentQueriedSteam || steamQuery),
                          )
                        }
                      >
                        {isSubmitting ? '提交中…' : '一键生成高光'}
                      </button>
                    </div>
                  </div>
                );
              })}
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
              <button type="submit" disabled={manualSubmitting}>
                {manualSubmitting ? '提交中…' : '提交手动任务'}
              </button>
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
              onNotify={showNotice}
            />
          ))}
        </div>
      )}
    </main>
  );
}

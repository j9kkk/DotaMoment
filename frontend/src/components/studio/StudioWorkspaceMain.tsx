import { Bell, ChevronDown, ChevronUp, RefreshCw, SlidersHorizontal, Sparkles } from 'lucide-react';
import { Link } from 'react-router-dom';
import type {
  AuthMeResponse,
  BatchEstimateResponse,
  Job,
  PolicyDecision,
  RecentMatch,
  Template,
  WatchAlert,
} from '../../types/api';
import { matchBadgeLabelFromCatalog, useCatalog } from '../../services/catalog';
import { formatBgmLabel, useBgmCatalog } from '../../services/templates';
import { cn } from '../../utils/cn';
import {
  QUALITY_TEXT,
  fmtExactTime,
  fmtRelativeTime,
  fmtSec,
  formatMatchMode,
} from '../../utils/format';
import { HeroPortrait } from '../HeroPortrait';
import { JobCard } from '../JobCard';

export interface StudioWatchAndMobileProps {
  watchAlerts: WatchAlert[];
  submittingMatchId: number | null;
  dualExport: boolean;
  onOpenPreview: (matchId: number, steam32Id: number) => void;
  onOneClickMatch: (matchId: number, steam32Id: number) => void;
  onDismissAlert: (alertId: number) => void;
  selectedTemplate: Template;
  secondaryTemplate?: Template;
  isCrossAspectDual: boolean;
  quality: 'social' | 'high';
  bgm: string;
  auth: AuthMeResponse;
  authStatus: 'loading' | 'ready' | 'error';
  activeTemplateIds: string[];
  batchEstimate: BatchEstimateResponse | null;
  estimate: PolicyDecision | null;
  mobileQuickConfigOpen: boolean;
  onToggleMobileQuickConfig: () => void;
  onOpenPrimaryTemplatePicker: () => void;
  onOpenBgmPicker: () => void;
  templatesCount: number;
  onToggleDualExport: () => void;
  onToggleQuality: () => void;
}

export function StudioWatchAndMobileBanners({
  watchAlerts,
  submittingMatchId,
  dualExport,
  onOpenPreview,
  onOneClickMatch,
  onDismissAlert,
  selectedTemplate,
  secondaryTemplate,
  isCrossAspectDual,
  quality,
  bgm,
  auth,
  authStatus,
  activeTemplateIds,
  batchEstimate,
  estimate,
  mobileQuickConfigOpen,
  onToggleMobileQuickConfig,
  onOpenPrimaryTemplatePicker,
  onOpenBgmPicker,
  templatesCount,
  onToggleDualExport,
  onToggleQuality,
}: StudioWatchAndMobileProps) {
  useCatalog();
  const bgmCatalog = useBgmCatalog();
  return (
    <>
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
                  {alert.auto_job_id && (
                    <Link
                      to="/jobs"
                      data-testid={`watch-alert-auto-job-${alert.alert_id}`}
                      className="pill ok no-underline"
                      title={`已自动入队任务 ${alert.auto_job_id}`}
                    >
                      已自动入队 →
                    </Link>
                  )}
                </div>

                <div className="flex items-center gap-1.5">
                  <button
                    type="button"
                    className="dm-btn secondary sm"
                    onClick={() => onOpenPreview(alert.match_id, alert.steam32_id)}
                  >
                    预览选片
                  </button>
                  <button
                    type="button"
                    className="dm-btn sm"
                    disabled={submittingMatchId === alert.match_id}
                    onClick={() => onOneClickMatch(alert.match_id, alert.steam32_id)}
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
                    onClick={() => onDismissAlert(alert.alert_id)}
                  >
                    忽略
                  </button>
                </div>
              </div>
            ))}
          </div>
        </section>
      )}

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
              <span>BGM: {formatBgmLabel(bgm, bgmCatalog)}</span>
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
              onClick={onToggleMobileQuickConfig}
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
              onClick={onOpenPrimaryTemplatePicker}
            >
              切换模板
            </button>
            <button
              type="button"
              data-testid="mobile-open-bgm-picker"
              className="dm-btn secondary sm"
              onClick={onOpenBgmPicker}
            >
              换 BGM
            </button>
            <button
              type="button"
              className="dm-btn secondary sm"
              disabled={templatesCount < 2}
              onClick={onToggleDualExport}
            >
              {dualExport ? '关闭双出' : '开启双出'}
            </button>
            <button type="button" className="dm-btn secondary sm" onClick={onToggleQuality}>
              画质：{quality === 'high' ? '1080p60 原画' : '社交版'}
            </button>
          </div>
        )}
      </section>
    </>
  );
}

export interface StudioLeftWorkspaceProps {
  matchesLoaded: boolean;
  matches: RecentMatch[];
  playerName: string;
  cacheStale: boolean;
  refreshingPlayer: boolean;
  selectedMatchId: number | null;
  submittingMatchId: number | null;
  currentQueriedSteam: string;
  steamQuery: string;
  dualExport: boolean;
  onSelectMatch: (matchId: number) => void;
  onRefreshPlayer: () => void;
  onOpenPreview: (matchId: number, steam32Id: number) => void;
  onOneClickMatch: (matchId: number, steam32Id: number) => void;
  jobs: Job[];
  templates: Template[];
  onDeleteJob: (job: Job) => Promise<void>;
  onCancelJob: (job: Job) => Promise<void>;
  onOpenReRender: (job: Job) => void;
  onRetryRenderJob: (job: Job) => Promise<void>;
  onOpenPublishKit: (job: Job) => void;
  onNotify: (msg: string, kind?: '' | 'ok' | 'error') => void;
}

export function StudioLeftWorkspace({
  matchesLoaded,
  matches,
  playerName,
  cacheStale,
  refreshingPlayer,
  selectedMatchId,
  submittingMatchId,
  currentQueriedSteam,
  steamQuery,
  dualExport,
  onSelectMatch,
  onRefreshPlayer,
  onOpenPreview,
  onOneClickMatch,
  jobs,
  templates,
  onDeleteJob,
  onCancelJob,
  onOpenReRender,
  onRetryRenderJob,
  onOpenPublishKit,
  onNotify,
}: StudioLeftWorkspaceProps) {
  return (
    <div className="flex min-w-0 flex-col gap-6">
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
                onClick={onRefreshPlayer}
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
                  onClick={() => onSelectMatch(m.match_id)}
                  onFocus={() => onSelectMatch(m.match_id)}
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
                        {(() => {
                          const badge = matchBadgeLabelFromCatalog(m.game_mode, m.lobby_type);
                          return badge ? <span className="pill neutral">{badge}</span> : null;
                        })()}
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
                      title={
                        m.replay_expired
                          ? '超过 10 天的对局官方 CDN 回放可能已清理，仍可 0 积分免费尝试解析或命中本地缓存'
                          : '0 积分免费解析并勾选高光片段'
                      }
                      onClick={(e) => {
                        e.stopPropagation();
                        onSelectMatch(m.match_id);
                        onOpenPreview(m.match_id, matchSteam);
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
                        onOneClickMatch(m.match_id, matchSteam);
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
                onDelete={onDeleteJob}
                onCancel={onCancelJob}
                onOpenReRender={onOpenReRender}
                onRetryRender={onRetryRenderJob}
                onOpenPublishKit={onOpenPublishKit}
                onNotify={onNotify}
              />
            ))}
          </div>
        )}
      </section>
    </div>
  );
}

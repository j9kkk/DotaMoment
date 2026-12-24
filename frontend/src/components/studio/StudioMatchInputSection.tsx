import { Hash, Plus, RefreshCw, Search, Trash2 } from 'lucide-react';
import type React from 'react';
import type { PricingSummary } from '../../types/api';
import { cn } from '../../utils/cn';

export interface ClipDraft {
  key: number;
  start: string;
  end: string;
  label: string;
}

export interface StudioMatchInputSectionProps {
  matchInputMode: 'recent' | 'manual';
  setMatchInputMode: (mode: 'recent' | 'manual') => void;
  steamQuery: string;
  setSteamQuery: (v: string) => void;
  currentQueriedSteam: string;
  lookupLoading: boolean;
  matchesMsg: string;
  matchesError: boolean;
  showEmptyActions: boolean;
  refreshingPlayer: boolean;
  onLookupMatches: (steam: string) => void;
  onRefreshPlayer: () => void;
  manualMatch: string;
  setManualMatch: (v: string) => void;
  manualSteam: string;
  setManualSteam: (v: string) => void;
  manualSubmitting: boolean;
  dualExport: boolean;
  isGuestLocked: boolean;
  isVipOrAdmin: boolean;
  pricing: PricingSummary | null;
  clipDrafts: ClipDraft[];
  onAddClipDraft: () => void;
  onUpdateClipDraft: (key: number, field: 'start' | 'end' | 'label', value: string) => void;
  onRemoveClipDraft: (key: number) => void;
  onManualPreview: () => void;
  onManualSubmit: (ev: React.FormEvent) => void;
}

export function StudioMatchInputSection({
  matchInputMode,
  setMatchInputMode,
  steamQuery,
  setSteamQuery,
  currentQueriedSteam,
  lookupLoading,
  matchesMsg,
  matchesError,
  showEmptyActions,
  refreshingPlayer,
  onLookupMatches,
  onRefreshPlayer,
  manualMatch,
  setManualMatch,
  manualSteam,
  setManualSteam,
  manualSubmitting,
  dualExport,
  isGuestLocked,
  isVipOrAdmin,
  pricing,
  clipDrafts,
  onAddClipDraft,
  onUpdateClipDraft,
  onRemoveClipDraft,
  onManualPreview,
  onManualSubmit,
}: StudioMatchInputSectionProps) {
  return (
    <section
      aria-label="选择对局"
      className="mb-6 rounded-2xl border border-white/10 bg-gradient-to-r from-[#131622] via-[#10131d] to-[#0c0e15] p-4 sm:p-5 shadow-[0_14px_36px_rgba(0,0,0,0.35)]"
    >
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
              onLookupMatches(steamQuery);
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
                    onClick={onRefreshPlayer}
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
        <form noValidate onSubmit={onManualSubmit} className="space-y-3.5">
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
                onClick={onAddClipDraft}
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
                      onChange={(e) => onUpdateClipDraft(row.key, 'start', e.target.value)}
                    />
                    <span className="text-center text-white/40">~</span>
                    <input
                      aria-label="结束时间（分:秒）"
                      placeholder="结束 28:55"
                      value={row.end}
                      onChange={(e) => onUpdateClipDraft(row.key, 'end', e.target.value)}
                    />
                    <input
                      className="col-span-2 sm:col-span-1"
                      aria-label="片段标签"
                      placeholder="标签（如：极限反杀）"
                      maxLength={32}
                      value={row.label}
                      onChange={(e) => onUpdateClipDraft(row.key, 'label', e.target.value)}
                    />
                    <button
                      type="button"
                      className="dm-btn secondary sm"
                      title="移除该时间段"
                      onClick={() => onRemoveClipDraft(row.key)}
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
                onClick={onManualPreview}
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
  );
}

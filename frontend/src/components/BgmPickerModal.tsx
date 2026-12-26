import { Check, Music, Search, Square, Volume2, VolumeX, X } from 'lucide-react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import type { BgmPlayerController } from '../hooks/useBgmPlayer';
import { resolveEffectiveTrackId } from '../hooks/useBgmPlayer';
import type { BgmCatalogItem } from '../types/api';
import {
  type BgmCategoryId,
  classifyBgmCategory,
  formatBgmDuration,
  formatBgmMetaLine,
  getAvailableBgmCategories,
  localizeBgmGenre,
  localizeBgmMood,
} from '../utils/bgmMeta';
import { cn } from '../utils/cn';

const SEARCH_THRESHOLD = 12;

export interface BgmPickerModalProps {
  open: boolean;
  value: string;
  templateTrackId: string;
  templateTrackItem?: BgmCatalogItem;
  catalogItems: BgmCatalogItem[];
  player: BgmPlayerController;
  onSelect: (nextValue: string) => void;
  onClose: () => void;
}

export function BgmPickerModal({
  open,
  value,
  templateTrackId,
  templateTrackItem,
  catalogItems,
  player,
  onSelect,
  onClose,
}: BgmPickerModalProps) {
  const [activeCategory, setActiveCategory] = useState<BgmCategoryId>('all');
  const [searchQuery, setSearchQuery] = useState<string>('');
  const pointerDraggingRef = useRef<boolean>(false);
  const lastDragRatioRef = useRef<number>(0);
  const cleanupWindowDragRef = useRef<(() => void) | null>(null);

  const { setScrubbing, seekToRatio } = player;

  const detachWindowDragListeners = useCallback(() => {
    if (cleanupWindowDragRef.current) {
      cleanupWindowDragRef.current();
      cleanupWindowDragRef.current = null;
    }
  }, []);

  const cancelSliderDrag = useCallback(() => {
    detachWindowDragListeners();
    if (pointerDraggingRef.current) {
      pointerDraggingRef.current = false;
      setScrubbing(false);
    }
  }, [detachWindowDragListeners, setScrubbing]);

  const commitSliderDrag = useCallback(() => {
    detachWindowDragListeners();
    if (!pointerDraggingRef.current) return;
    pointerDraggingRef.current = false;
    seekToRatio(lastDragRatioRef.current);
    setScrubbing(false);
  }, [detachWindowDragListeners, seekToRatio, setScrubbing]);

  useEffect(() => {
    if (!open) return;
    setActiveCategory('all');
    setSearchQuery('');
  }, [open]);

  // 关窗、切曲、停播或卸载时无条件清理拖拽锁与全局监听，防止 scrubbingRef 永久冻结
  useEffect(() => {
    if (!open || !player.isPlaying) {
      cancelSliderDrag();
    }
    return () => {
      cancelSliderDrag();
    };
  }, [open, player.isPlaying, player.playingTrackId, cancelSliderDrag]);

  useEffect(() => {
    if (!open) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        onClose();
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [open, onClose]);

  const categories = useMemo(
    () => getAvailableBgmCategories(catalogItems),
    [catalogItems],
  );

  const showSearch = catalogItems.length > SEARCH_THRESHOLD;

  const filteredTracks = useMemo(() => {
    const q = showSearch ? searchQuery.trim().toLowerCase() : '';
    return catalogItems.filter((item) => {
      if (activeCategory !== 'all' && classifyBgmCategory(item) !== activeCategory) {
        return false;
      }
      if (!q) return true;
      const haystack = [
        item.name,
        item.id,
        item.genre,
        item.mood,
        localizeBgmGenre(item.genre),
        localizeBgmMood(item.mood),
      ]
        .filter(Boolean)
        .join(' ')
        .toLowerCase();
      return haystack.includes(q);
    });
  }, [catalogItems, activeCategory, searchQuery, showSearch]);

  if (!open) return null;

  const isAutoSelected = value === '';
  const isNoneSelected = value === 'none';
  const isAutoPlaying = Boolean(templateTrackId) && player.playingRowKey === '__auto__';

  const effectiveSelectedTrackId = resolveEffectiveTrackId(value, templateTrackId);
  const playingCatalogItem = player.playingTrackId
    ? catalogItems.find((item) => item.id === player.playingTrackId) ||
      (templateTrackItem?.id === player.playingTrackId ? templateTrackItem : undefined)
    : undefined;

  const playingTrackLabel = playingCatalogItem?.name || player.playingTrackId;
  const hasValidAudioDuration = Number.isFinite(player.duration) && player.duration > 0;
  const displayTotalSec = hasValidAudioDuration
    ? player.duration
    : playingCatalogItem?.duration_sec;

  const canQuickAdoptPlaying =
    player.isPlaying &&
    Boolean(player.playingTrackId) &&
    (player.playingRowKey === '__auto__'
      ? !isAutoSelected
      : value !== player.playingTrackId &&
        !(isAutoSelected && effectiveSelectedTrackId === player.playingTrackId));

  const adoptTargetValue =
    player.playingRowKey === '__auto__' ? '' : player.playingTrackId;

  const handleSliderPointerDown = () => {
    if (!hasValidAudioDuration || pointerDraggingRef.current) return;
    pointerDraggingRef.current = true;
    const initialRatio = player.progressPct / 100;
    lastDragRatioRef.current = initialRatio;
    player.setScrubbing(true, initialRatio);

    const onWindowCommit = () => commitSliderDrag();
    const onWindowCancel = () => cancelSliderDrag();
    window.addEventListener('pointerup', onWindowCommit);
    window.addEventListener('mouseup', onWindowCommit);
    window.addEventListener('touchend', onWindowCommit);
    window.addEventListener('pointercancel', onWindowCancel);
    window.addEventListener('touchcancel', onWindowCancel);
    cleanupWindowDragRef.current = () => {
      window.removeEventListener('pointerup', onWindowCommit);
      window.removeEventListener('mouseup', onWindowCommit);
      window.removeEventListener('touchend', onWindowCommit);
      window.removeEventListener('pointercancel', onWindowCancel);
      window.removeEventListener('touchcancel', onWindowCancel);
    };
  };

  const handleSliderChange = (nextPct: number) => {
    if (!hasValidAudioDuration) return;
    const ratio = nextPct / 100;
    lastDragRatioRef.current = ratio;
    if (pointerDraggingRef.current) {
      player.setScrubbing(true, ratio);
    } else {
      player.seekToRatio(ratio);
    }
  };

  const modalContent = (
    <div
      className="modal-backdrop"
      role="dialog"
      aria-modal="true"
      aria-label="选择背景音乐（BGM）"
      data-testid="bgm-picker-modal"
      onClick={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div className="modal flex max-h-[88vh] !max-w-[760px] flex-col !overflow-hidden !p-5 sm:!p-6">
        {/* 顶栏 */}
        <div className="modal-head !mb-3 shrink-0">
          <div className="min-w-0">
            <div className="flex flex-wrap items-center gap-2">
              <Music className="h-4 w-4 shrink-0 text-[#f0b849]" />
              <h2>选择背景音乐（BGM）</h2>
              {catalogItems.length > 0 && (
                <span className="rounded-full border border-white/10 bg-white/[0.04] px-2 py-0.5 text-[11px] font-semibold text-white/65 dm-tnum">
                  {catalogItems.length} 首曲目
                </span>
              )}
            </div>
            <p className="mt-0.5 mb-0 text-xs text-white/55">
              点击曲目行试听对比，点击右侧「选用」确认并关闭
            </p>
          </div>
          <button
            type="button"
            className="modal-close shrink-0"
            aria-label="关闭背景音乐弹窗"
            onClick={onClose}
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        {/* 顶部双快捷模式卡 */}
        <div className="mb-3 grid shrink-0 grid-cols-1 gap-2 sm:grid-cols-2">
          <div
            data-bgm-row="auto"
            data-playing={isAutoPlaying ? 'true' : 'false'}
            className={cn(
              'relative flex items-center justify-between gap-2 overflow-hidden rounded-xl border px-3 py-2.5 transition',
              isAutoSelected
                ? 'border-[#e5484d]/65 bg-[#e5484d]/10'
                : 'border-white/10 bg-[#08090e] hover:border-white/25',
            )}
          >
            {isAutoPlaying && (
              <div
                className="pointer-events-none absolute inset-y-0 left-0 bg-[#f0b849]/12 transition-all duration-200"
                style={{ width: `${player.progressPct}%` }}
              />
            )}

            <button
              type="button"
              onClick={() => onSelect('')}
              className="relative z-10 flex min-w-0 flex-1 items-center gap-2.5 border-0 bg-transparent p-0 text-left cursor-pointer"
            >
              <span
                className={cn(
                  'h-2.5 w-2.5 shrink-0 rounded-full',
                  isAutoSelected ? 'bg-[#e5484d] shadow-[0_0_8px_#e5484d]' : 'bg-white/20',
                )}
              />
              <div className="min-w-0 flex-1">
                <div className="flex items-center gap-1.5 text-xs font-bold text-white">
                  <span>跟随模板</span>
                  {isAutoSelected && (
                    <span className="inline-flex items-center gap-0.5 rounded bg-[#e5484d]/20 px-1.5 py-0.5 text-[10px] font-semibold text-[#ff9390]">
                      <Check className="h-2.5 w-2.5" />
                      已选
                    </span>
                  )}
                </div>
                <div className="mt-0.5 truncate text-[11px] text-white/55">
                  {templateTrackId
                    ? `模板内置：${templateTrackItem?.name || templateTrackId}`
                    : '当前模板无内置配乐（使用原声）'}
                </div>
              </div>
            </button>

            {templateTrackId && (
              <button
                type="button"
                onClick={(e) => {
                  e.stopPropagation();
                  player.togglePreview({
                    rowKey: '__auto__',
                    trackId: templateTrackId,
                    url: templateTrackItem?.preview_url,
                  });
                }}
                aria-label={isAutoPlaying ? '暂停试听 跟随模板' : '试听 跟随模板'}
                className={cn(
                  'relative z-10 inline-flex h-7 shrink-0 items-center gap-1 rounded-md border px-2 text-[11px] font-semibold transition cursor-pointer',
                  isAutoPlaying
                    ? 'border-[#f0b849]/55 bg-[#f0b849]/15 text-[#f0b849]'
                    : 'border-white/10 bg-white/[0.04] text-white/75 hover:border-white/25 hover:text-white',
                )}
              >
                {isAutoPlaying ? (
                  <>
                    <Square className="h-2.5 w-2.5 fill-current" />
                    <span>停止</span>
                  </>
                ) : (
                  <>
                    <Volume2 className="h-3 w-3" />
                    <span>试听</span>
                  </>
                )}
              </button>
            )}
          </div>

          <div
            data-bgm-row="none"
            data-playing="false"
            className={cn(
              'relative flex items-center justify-between gap-2 rounded-xl border px-3 py-2.5 transition',
              isNoneSelected
                ? 'border-[#e5484d]/65 bg-[#e5484d]/10'
                : 'border-white/10 bg-[#08090e] hover:border-white/25',
            )}
          >
            <button
              type="button"
              onClick={() => onSelect('none')}
              className="flex min-w-0 flex-1 items-center gap-2.5 border-0 bg-transparent p-0 text-left cursor-pointer"
            >
              <span
                className={cn(
                  'h-2.5 w-2.5 shrink-0 rounded-full',
                  isNoneSelected ? 'bg-[#e5484d] shadow-[0_0_8px_#e5484d]' : 'bg-white/20',
                )}
              />
              <div className="min-w-0 flex-1">
                <div className="flex items-center gap-1.5 text-xs font-bold text-white">
                  <span>纯游戏原声</span>
                  {isNoneSelected && (
                    <span className="inline-flex items-center gap-0.5 rounded bg-[#e5484d]/20 px-1.5 py-0.5 text-[10px] font-semibold text-[#ff9390]">
                      <Check className="h-2.5 w-2.5" />
                      已选
                    </span>
                  )}
                </div>
                <div className="mt-0.5 truncate text-[11px] text-white/55">
                  保留原汁原味击杀播报与技能音效
                </div>
              </div>
              <VolumeX className="h-4 w-4 shrink-0 text-white/35" aria-hidden="true" />
            </button>
          </div>
        </div>

        {/* 粗粒度情绪/风格筛选 + 超过 12 首时渐进展示搜索框 */}
        {(categories.length > 1 || showSearch) && (
          <div className="mb-3 flex shrink-0 flex-wrap items-center justify-between gap-2">
            {categories.length > 1 && (
              <div
                className="flex flex-wrap items-center gap-1.5"
                role="tablist"
                aria-label="按风格筛选背景音乐"
              >
                {categories.map((cat) => {
                  const active = activeCategory === cat.id;
                  return (
                    <button
                      key={cat.id}
                      type="button"
                      role="tab"
                      aria-selected={active}
                      onClick={() => setActiveCategory(cat.id)}
                      className={cn(
                        'rounded-full border px-2.5 py-1 text-[11px] font-semibold transition cursor-pointer',
                        active
                          ? 'border-[#f0b849]/60 bg-[#f0b849]/15 text-[#f0b849]'
                          : 'border-white/10 bg-[#08090e] text-white/65 hover:border-white/25 hover:text-white',
                      )}
                    >
                      {cat.label} ({cat.count})
                    </button>
                  );
                })}
              </div>
            )}

            {showSearch && (
              <div className="relative min-w-[180px] flex-1 sm:max-w-[220px] sm:flex-initial">
                <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-white/40" />
                <input
                  type="search"
                  value={searchQuery}
                  onChange={(e) => setSearchQuery(e.target.value)}
                  placeholder="搜索曲名或风格…"
                  aria-label="搜索背景音乐"
                  data-testid="bgm-search-input"
                  className="!py-1 !pl-8 !pr-2.5 text-xs"
                />
              </div>
            )}
          </div>
        )}

        {/* 曲库列表（独立滚动，overscroll-contain 避免穿透） */}
        <div
          className="min-h-0 flex-1 space-y-1.5 overflow-y-auto overscroll-contain pr-1"
          data-testid="bgm-track-list"
        >
          {catalogItems.length === 0 ? (
            <div className="rounded-xl border border-white/10 bg-[#08090e] px-4 py-8 text-center text-xs text-white/55">
              曲库加载中或暂无可选配乐，你可以直接使用上方的「跟随模板」或「纯游戏原声」。
            </div>
          ) : filteredTracks.length === 0 ? (
            <div className="rounded-xl border border-white/10 bg-[#08090e] px-4 py-8 text-center text-xs text-white/55">
              <div>未找到匹配的配乐</div>
              <button
                type="button"
                className="dm-btn secondary sm mt-2"
                onClick={() => {
                  setActiveCategory('all');
                  setSearchQuery('');
                }}
              >
                重置筛选
              </button>
            </div>
          ) : (
            filteredTracks.map((item) => {
              const trackLabel = item.name || item.id;
              const isSelected = value === item.id;
              const isRowPlaying = player.playingRowKey === item.id;
              const isTemplateDefault = Boolean(templateTrackId) && templateTrackId === item.id;
              const metaLine = formatBgmMetaLine(item);

              return (
                <div
                  key={item.id}
                  data-bgm-row={item.id}
                  data-playing={isRowPlaying ? 'true' : 'false'}
                  className={cn(
                    'relative flex items-center justify-between gap-2 overflow-hidden rounded-xl border px-3 py-2.5 transition',
                    isSelected
                      ? 'border-[#e5484d]/65 bg-[#e5484d]/10'
                      : isRowPlaying
                        ? 'border-[#f0b849]/50 bg-[#f0b849]/[0.07]'
                        : 'border-white/8 bg-[#08090e] hover:border-white/20',
                  )}
                >
                  {isRowPlaying && (
                    <div
                      className="pointer-events-none absolute inset-y-0 left-0 bg-[#f0b849]/12 transition-all duration-200"
                      style={{ width: `${player.progressPct}%` }}
                    />
                  )}

                  {/* 点击曲目行主体 = 试听 / 暂停，绝不误关弹窗 */}
                  <button
                    type="button"
                    onClick={() =>
                      player.togglePreview({
                        rowKey: item.id,
                        trackId: item.id,
                        url: item.preview_url,
                      })
                    }
                    aria-label={isRowPlaying ? `暂停试听 ${trackLabel}` : `试听 ${trackLabel}`}
                    className="relative z-10 flex min-w-0 flex-1 items-center gap-2.5 border-0 bg-transparent p-0 text-left cursor-pointer"
                  >
                    <span
                      className={cn(
                        'flex h-8 w-8 shrink-0 items-center justify-center rounded-lg border transition',
                        isRowPlaying
                          ? 'border-[#f0b849]/55 bg-[#f0b849]/18 text-[#f0b849]'
                          : 'border-white/10 bg-white/[0.04] text-white/70',
                      )}
                    >
                      {isRowPlaying ? (
                        <Square className="h-3 w-3 fill-current" />
                      ) : (
                        <Volume2 className="h-3.5 w-3.5" />
                      )}
                    </span>

                    <div className="min-w-0 flex-1">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <span
                          className="truncate text-xs font-semibold text-white"
                          title={trackLabel}
                        >
                          {trackLabel}
                        </span>
                        {isTemplateDefault && (
                          <span className="shrink-0 rounded bg-[#f0b849]/15 px-1.5 py-0.5 text-[10px] font-semibold text-[#f0b849]">
                            模板默认
                          </span>
                        )}
                        {isRowPlaying && (
                          <span className="shrink-0 text-[10px] font-semibold text-[#f0b849]">
                            试听中
                          </span>
                        )}
                      </div>
                      <div className="mt-0.5 truncate text-[11px] text-white/50 dm-tnum">
                        {metaLine}
                      </div>
                    </div>
                  </button>

                  {/* 显式选用按钮 = 选中并关闭弹窗 */}
                  <button
                    type="button"
                    onClick={() => onSelect(item.id)}
                    aria-label={isSelected ? `已选用 ${trackLabel}` : `选用 ${trackLabel}`}
                    className={cn(
                      'relative z-10 inline-flex h-7 shrink-0 items-center gap-1 rounded-md border px-2.5 text-[11px] font-semibold transition cursor-pointer',
                      isSelected
                        ? 'border-[#e5484d]/60 bg-[#e5484d]/20 text-[#ffb3b1]'
                        : 'border-white/12 bg-white/[0.05] text-white/85 hover:border-[#e5484d]/60 hover:bg-[#e5484d]/15 hover:text-white',
                    )}
                  >
                    {isSelected ? (
                      <>
                        <Check className="h-3 w-3" />
                        <span>已选</span>
                      </>
                    ) : (
                      <span>选用</span>
                    )}
                  </button>
                </div>
              );
            })
          )}
        </div>

        {/* 音频试听错误提示 */}
        {player.audioError && (
          <div className="mt-2 shrink-0 text-xs text-[#ff9390]" role="alert">
            {player.audioError}
          </div>
        )}

        {/* 底部迷你试听控制条（试听中出现） */}
        {player.isPlaying && (
          <div
            data-testid="bgm-mini-player"
            className="mt-3 flex shrink-0 flex-wrap items-center gap-2.5 rounded-xl border border-[#f0b849]/30 bg-[#12151f] px-3 py-2.5"
          >
            <button
              type="button"
              onClick={player.stopAudio}
              aria-label="停止试听"
              className="inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-lg border border-[#f0b849]/50 bg-[#f0b849]/15 text-[#f0b849] hover:bg-[#f0b849]/25 cursor-pointer"
            >
              <Square className="h-3 w-3 fill-current" />
            </button>

            <div className="min-w-[110px] flex-1">
              <div className="flex items-center justify-between gap-2 text-[11px]">
                <span className="truncate font-semibold text-white" title={playingTrackLabel}>
                  {playingTrackLabel}
                </span>
                <span className="shrink-0 text-[10px] text-white/55 dm-tnum">
                  {formatBgmDuration(player.currentTime) || '0:00'} /{' '}
                  {formatBgmDuration(displayTotalSec) || '--:--'}
                </span>
              </div>
              <input
                type="range"
                min={0}
                max={100}
                step={0.5}
                value={Number.isFinite(player.progressPct) ? player.progressPct : 0}
                disabled={!hasValidAudioDuration}
                aria-label="试听进度"
                data-testid="bgm-mini-seek"
                onPointerDown={handleSliderPointerDown}
                onMouseDown={handleSliderPointerDown}
                onTouchStart={handleSliderPointerDown}
                onChange={(e) => handleSliderChange(Number(e.target.value))}
                onPointerUp={commitSliderDrag}
                onMouseUp={commitSliderDrag}
                onTouchEnd={commitSliderDrag}
                onPointerCancel={cancelSliderDrag}
                onTouchCancel={cancelSliderDrag}
                onBlur={commitSliderDrag}
                className="mt-1 h-1.5 w-full cursor-pointer !border-0 !bg-transparent !p-0 !shadow-none accent-[#f0b849] focus:!shadow-none disabled:cursor-not-allowed disabled:opacity-45"
              />
            </div>

            {canQuickAdoptPlaying && (
              <button
                type="button"
                data-testid="bgm-mini-use-track"
                onClick={() => onSelect(adoptTargetValue)}
                className="dm-btn sm shrink-0 !px-2.5 !py-1 text-[11px]"
              >
                使用这首
              </button>
            )}
          </div>
        )}
      </div>
    </div>
  );

  return createPortal(modalContent, document.body);
}

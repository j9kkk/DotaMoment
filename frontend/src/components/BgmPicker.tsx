import { ArrowRightLeft, Music, Square, Volume2, VolumeX } from 'lucide-react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { resolveEffectiveTrackId, useBgmPlayer } from '../hooks/useBgmPlayer';
import { useBgmCatalog } from '../services/templates';
import { formatBgmMetaLine } from '../utils/bgmMeta';
import { cn } from '../utils/cn';
import { BgmPickerModal } from './BgmPickerModal';

export interface BgmPickerProps {
  value: string;
  selectedTemplateId?: string;
  defaultBgm?: string;
  onChange: (next: string) => void;
  /** 可选受控弹窗开关（供移动端快捷栏等外部入口复用同一弹窗与音频实例） */
  pickerOpen?: boolean;
  onPickerOpenChange?: (open: boolean) => void;
}

export function BgmPicker({
  value,
  defaultBgm,
  onChange,
  pickerOpen,
  onPickerOpenChange,
}: BgmPickerProps) {
  const catalogItems = useBgmCatalog();
  const [internalOpen, setInternalOpen] = useState(false);
  const triggerBtnRef = useRef<HTMLButtonElement | null>(null);
  const lastTriggerElRef = useRef<HTMLElement | null>(null);
  const prevOpenRef = useRef<boolean>(pickerOpen !== undefined ? pickerOpen : false);
  const handledCloseRef = useRef<boolean>(false);

  const isPickerOpen = pickerOpen !== undefined ? pickerOpen : internalOpen;
  const setPickerOpen = useCallback(
    (next: boolean) => {
      if (pickerOpen === undefined) {
        setInternalOpen(next);
      }
      onPickerOpenChange?.(next);
    },
    [pickerOpen, onPickerOpenChange],
  );

  const templateTrackId =
    typeof defaultBgm === 'string' && defaultBgm.trim() && defaultBgm.trim() !== 'none'
      ? defaultBgm.trim()
      : '';

  const templateTrackItem = useMemo(
    () => (templateTrackId ? catalogItems.find((item) => item.id === templateTrackId) : undefined),
    [catalogItems, templateTrackId],
  );

  const effectiveTrackId = resolveEffectiveTrackId(value, templateTrackId);
  const effectiveTrackItem = useMemo(
    () => (effectiveTrackId ? catalogItems.find((item) => item.id === effectiveTrackId) : undefined),
    [catalogItems, effectiveTrackId],
  );

  const player = useBgmPlayer({
    activeValue: value,
    templateTrackId,
  });

  const isAutoMode = value === '';
  const isNoneMode = value === 'none';
  const isCustomMode = !isAutoMode && !isNoneMode;

  const restoreTriggerFocus = useCallback(() => {
    const active = document.activeElement;
    const insideModal =
      active instanceof Element && Boolean(active.closest('[data-testid="bgm-picker-modal"]'));
    if (insideModal || active === document.body) {
      const remembered = lastTriggerElRef.current;
      if (remembered && remembered.isConnected && remembered !== document.body) {
        remembered.focus();
        return;
      }
      triggerBtnRef.current?.focus();
    }
  }, []);

  const { reconcileOnModalClose, reconcileOnSelect } = player;

  const handleClosePicker = useCallback(() => {
    handledCloseRef.current = true;
    reconcileOnModalClose(value, templateTrackId);
    setPickerOpen(false);
    restoreTriggerFocus();
  }, [reconcileOnModalClose, value, templateTrackId, setPickerOpen, restoreTriggerFocus]);

  const handleModalSelect = useCallback(
    (nextValue: string) => {
      handledCloseRef.current = true;
      reconcileOnSelect(nextValue, templateTrackId);
      onChange(nextValue);
      setPickerOpen(false);
      restoreTriggerFocus();
    },
    [reconcileOnSelect, templateTrackId, onChange, setPickerOpen, restoreTriggerFocus],
  );

  // 捕获受控 pickerOpen 由外部从 true 直接变为 false 的关闭边沿，防止音频泄漏与状态失步
  useEffect(() => {
    const wasOpen = prevOpenRef.current;
    prevOpenRef.current = isPickerOpen;

    if (!wasOpen && isPickerOpen) {
      handledCloseRef.current = false;
      const active = document.activeElement;
      lastTriggerElRef.current =
        active instanceof HTMLElement && active !== document.body ? active : null;
      return;
    }

    if (wasOpen && !isPickerOpen) {
      if (!handledCloseRef.current) {
        reconcileOnModalClose(value, templateTrackId);
        restoreTriggerFocus();
      }
      handledCloseRef.current = false;
    }
  }, [isPickerOpen, reconcileOnModalClose, value, templateTrackId, restoreTriggerFocus]);

  const handleQuickMode = (mode: 'auto' | 'custom' | 'none') => {
    if (mode === 'custom') {
      setPickerOpen(true);
      return;
    }
    const nextValue = mode === 'auto' ? '' : 'none';
    player.reconcileOnSelect(nextValue, templateTrackId);
    onChange(nextValue);
  };

  const canPreviewSelected = Boolean(effectiveTrackId);
  const isSummaryPlaying =
    canPreviewSelected && player.isPlaying && player.playingTrackId === effectiveTrackId;

  const summaryTitle = isNoneMode
    ? '纯游戏原声'
    : isAutoMode
      ? templateTrackId
        ? templateTrackItem?.name || templateTrackId
        : '跟随模板'
      : effectiveTrackItem?.name || value;

  const summaryModeBadge = isNoneMode ? '原声' : isAutoMode ? '跟随模板' : '自选';

  const summarySubtitle = isNoneMode
    ? '保留原汁原味击杀播报与技能音效'
    : isAutoMode && !templateTrackId
      ? '当前模板无内置配乐（使用原声）'
      : effectiveTrackItem
        ? formatBgmMetaLine(effectiveTrackItem)
        : isCustomMode
          ? `自定义配乐（${value}）`
          : '使用所选模板内置节奏';

  const previewAriaTarget = isAutoMode ? '跟随模板' : summaryTitle;

  const hasUnknownValue =
    isCustomMode && !catalogItems.some((item) => item.id === value);

  const handleToggleSummaryPreview = () => {
    if (!effectiveTrackId) return;
    const targetRowKey = isAutoMode ? '__auto__' : effectiveTrackId;
    if (isSummaryPlaying) {
      player.stopAudio();
      return;
    }
    player.togglePreview({
      rowKey: targetRowKey,
      trackId: effectiveTrackId,
      url: effectiveTrackItem?.preview_url,
    });
  };

  return (
    <div data-testid="bgm-picker" className="relative">
      {/* 标题栏（对齐上方「包装模板 / 切换模板」） */}
      <div className="mb-1.5 flex items-center justify-between gap-2">
        <label htmlFor="bgm" className="!mb-0 inline-flex items-center gap-1.5">
          <Music className="h-3.5 w-3.5 text-[#f0b849]" />
          <span>背景音乐（BGM）</span>
        </label>
        <button
          ref={triggerBtnRef}
          type="button"
          data-testid="open-bgm-picker"
          onClick={() => setPickerOpen(true)}
          className="inline-flex items-center gap-1 border-0 bg-transparent p-0 text-xs font-semibold text-[#f0b849] hover:text-[#ffd479] cursor-pointer"
        >
          <ArrowRightLeft className="h-3 w-3" />
          <span>
            切换配乐{catalogItems.length > 0 ? ` (${catalogItems.length})` : ''}
          </span>
        </button>
      </div>

      {/* 隐藏同步 select，保持无障碍标签与表单语义（含未知 ID 兜底） */}
      <select
        id="bgm"
        name="bgm"
        value={value}
        onChange={(e) => {
          const next = e.target.value;
          player.reconcileOnSelect(next, templateTrackId);
          onChange(next);
        }}
        className="sr-only"
      >
        <option value="">跟随模板</option>
        {catalogItems.map((item) => (
          <option key={item.id} value={item.id}>
            {item.name || item.id}
          </option>
        ))}
        {hasUnknownValue && <option value={value}>{value}</option>}
        <option value="none">纯游戏原声</option>
      </select>

      {/* 紧凑已选摘要卡 */}
      <div
        data-testid="bgm-summary-card"
        data-bgm-active-mode={isNoneMode ? 'none' : isAutoMode ? 'auto' : 'custom'}
        data-playing={isSummaryPlaying ? 'true' : 'false'}
        className={cn(
          'relative flex items-center gap-2.5 overflow-hidden rounded-xl border bg-[#08090e] p-2.5 transition',
          isSummaryPlaying
            ? 'border-[#f0b849]/50'
            : 'border-white/10 hover:border-white/20',
        )}
      >
        {isSummaryPlaying && (
          <div
            className="pointer-events-none absolute inset-x-0 bottom-0 h-0.5 bg-white/10"
            aria-hidden="true"
          >
            <div
              className="h-full bg-[#f0b849] transition-all duration-200"
              style={{ width: `${player.progressPct}%` }}
            />
          </div>
        )}

        <button
          type="button"
          onClick={() => setPickerOpen(true)}
          className="flex min-w-0 flex-1 items-center gap-2.5 border-0 bg-transparent p-0 text-left cursor-pointer"
        >
          <span
            className={cn(
              'flex h-9 w-9 shrink-0 items-center justify-center rounded-lg border transition',
              isNoneMode
                ? 'border-white/10 bg-white/[0.03] text-white/40'
                : isSummaryPlaying
                  ? 'border-[#f0b849]/55 bg-[#f0b849]/15 text-[#f0b849]'
                  : 'border-white/10 bg-[#141722] text-[#f0b849]',
            )}
          >
            {isNoneMode ? (
              <VolumeX className="h-4 w-4" />
            ) : (
              <Music className="h-4 w-4" />
            )}
          </span>

          <div className="min-w-0 flex-1">
            <div className="flex items-center gap-1.5">
              <span
                className={cn(
                  'shrink-0 rounded px-1.5 py-0.5 text-[9px] font-bold',
                  isNoneMode
                    ? 'bg-white/10 text-white/65'
                    : isAutoMode
                      ? 'bg-[#e5484d]/20 text-[#ff9390]'
                      : 'bg-[#f0b849]/20 text-[#f0b849]',
                )}
              >
                {summaryModeBadge}
              </span>
              <span
                className="min-w-0 flex-1 truncate text-xs font-bold text-white"
                title={summaryTitle}
              >
                {summaryTitle}
              </span>
            </div>
            <div className="mt-0.5 truncate text-[11px] text-white/50 dm-tnum">
              {summarySubtitle}
            </div>
          </div>
        </button>

        {canPreviewSelected && (
          <button
            type="button"
            onClick={handleToggleSummaryPreview}
            aria-label={
              isSummaryPlaying
                ? `暂停试听 ${previewAriaTarget}`
                : `试听 ${previewAriaTarget}`
            }
            title={isSummaryPlaying ? '停止试听' : `试听 ${previewAriaTarget}`}
            className={cn(
              'inline-flex h-7 shrink-0 items-center gap-1 rounded-md border px-2 text-[11px] font-semibold transition cursor-pointer',
              isSummaryPlaying
                ? 'border-[#f0b849]/50 bg-[#f0b849]/15 text-[#f0b849]'
                : 'border-white/10 bg-white/[0.04] text-white/75 hover:border-white/25 hover:text-white',
            )}
          >
            {isSummaryPlaying ? (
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

      {/* 语义化三态快捷分段条 */}
      <div
        role="group"
        aria-label="背景音乐快捷模式"
        className="mt-1.5 grid grid-cols-3 gap-1 rounded-lg border border-white/[0.08] bg-[#08090e] p-1"
      >
        <button
          type="button"
          data-testid="bgm-quick-auto"
          aria-pressed={isAutoMode}
          onClick={() => handleQuickMode('auto')}
          className={cn(
            'rounded-md border-0 py-1 text-[11px] font-semibold transition cursor-pointer',
            isAutoMode
              ? 'bg-[#e5484d]/20 text-white shadow-[inset_0_0_0_1px_rgba(229,72,77,0.45)]'
              : 'bg-transparent text-white/60 hover:bg-white/[0.05] hover:text-white',
          )}
        >
          跟随模板
        </button>
        <button
          type="button"
          data-testid="bgm-quick-custom"
          aria-pressed={isCustomMode}
          onClick={() => handleQuickMode('custom')}
          className={cn(
            'rounded-md border-0 py-1 text-[11px] font-semibold transition cursor-pointer',
            isCustomMode
              ? 'bg-[#f0b849]/20 text-[#ffd479] shadow-[inset_0_0_0_1px_rgba(240,184,73,0.45)]'
              : 'bg-transparent text-white/60 hover:bg-white/[0.05] hover:text-white',
          )}
        >
          曲库自选
        </button>
        <button
          type="button"
          data-testid="bgm-quick-none"
          aria-pressed={isNoneMode}
          onClick={() => handleQuickMode('none')}
          className={cn(
            'rounded-md border-0 py-1 text-[11px] font-semibold transition cursor-pointer',
            isNoneMode
              ? 'bg-white/15 text-white shadow-[inset_0_0_0_1px_rgba(255,255,255,0.22)]'
              : 'bg-transparent text-white/60 hover:bg-white/[0.05] hover:text-white',
          )}
        >
          纯游戏原声
        </button>
      </div>

      {!isPickerOpen && player.audioError && (
        <div className="mt-1.5 text-[11px] text-[#ff9390]" role="alert">
          {player.audioError}
        </div>
      )}

      <BgmPickerModal
        open={isPickerOpen}
        value={value}
        templateTrackId={templateTrackId}
        templateTrackItem={templateTrackItem}
        catalogItems={catalogItems}
        player={player}
        onSelect={handleModalSelect}
        onClose={handleClosePicker}
      />
    </div>
  );
}

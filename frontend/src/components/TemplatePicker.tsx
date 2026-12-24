import { Check, Crown, Play, Sparkles, X } from 'lucide-react';
import { useEffect, useMemo, useRef, useState } from 'react';
import type { Template } from '../types/api';
import { cn } from '../utils/cn';
import { isSafeURL } from '../utils/format';

interface TemplatePickerProps {
  open: boolean;
  templates: Template[];
  selectedId: string;
  premiumTemplateIds: string[];
  initialPreviewId?: string;
  preferredAspect?: string;
  defaultPremiumCredits?: number;
  title?: string;
  onSelect: (templateId: string) => void;
  onClose: () => void;
}

type AspectFilter = 'all' | '16:9' | '9:16';

export function TemplatePicker({
  open,
  templates,
  selectedId,
  premiumTemplateIds,
  initialPreviewId,
  preferredAspect,
  defaultPremiumCredits = 0,
  title,
  onSelect,
  onClose,
}: TemplatePickerProps) {
  const [previewTemplateId, setPreviewTemplateId] = useState<string | null>(null);
  const [aspectFilter, setAspectFilter] = useState<AspectFilter>('all');
  const videoRef = useRef<HTMLVideoElement | null>(null);
  const premiumSet = useMemo(() => new Set(premiumTemplateIds), [premiumTemplateIds]);

  useEffect(() => {
    if (!open) {
      setPreviewTemplateId(null);
      setAspectFilter('all');
      return;
    }
    setPreviewTemplateId(initialPreviewId || null);
    if (
      (preferredAspect === '16:9' || preferredAspect === '9:16') &&
      templates.some((t) => t.aspect === preferredAspect)
    ) {
      setAspectFilter(preferredAspect);
    } else {
      setAspectFilter('all');
    }
  }, [open, initialPreviewId, preferredAspect]);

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

  useEffect(() => {
    if (!previewTemplateId) return;
    window.dispatchEvent(
      new CustomEvent('dm:media-play', { detail: { source: 'template-sample' } }),
    );
  }, [previewTemplateId]);

  useEffect(() => {
    if (!open) return;
    const onMediaPlay = (ev: Event) => {
      const detail = (ev as CustomEvent<{ source?: string }>).detail;
      if (detail?.source && detail.source !== 'template-sample' && videoRef.current) {
        videoRef.current.pause();
      }
    };
    window.addEventListener('dm:media-play', onMediaPlay);
    return () => window.removeEventListener('dm:media-play', onMediaPlay);
  }, [open]);

  const previewTemplate = useMemo(() => {
    if (!previewTemplateId) return null;
    const target = templates.find((t) => t.id === previewTemplateId) || null;
    if (target && target.has_sample && isSafeURL(target.sample_url)) {
      return target;
    }
    return null;
  }, [templates, previewTemplateId]);

  const filtered = useMemo(() => {
    if (aspectFilter === 'all') return templates;
    return templates.filter((t) => t.aspect === aspectFilter);
  }, [templates, aspectFilter]);

  if (!open || templates.length === 0) return null;

  const hasPreview = Boolean(previewTemplate);

  const handleChoose = (tid: string) => {
    onSelect(tid);
    onClose();
  };

  return (
    <div
      className="modal-backdrop"
      role="dialog"
      aria-modal="true"
      aria-label="选择视频包装模板"
      data-testid="template-picker-modal"
      onClick={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div className="modal !max-w-[980px]">
        <div className="modal-head">
          <div>
            <div className="flex items-center gap-2">
              <Sparkles className="h-4 w-4 text-[#f0b849]" />
              <h2>{title || '选择视频包装模板'}</h2>
            </div>
            <p className="mt-0.5 mb-0 text-xs text-white/55">
              点击任意模板即可预览真实成片样片；选定后自动关闭，保持工作台清爽专注
            </p>
          </div>

          <div className="flex items-center gap-2">
            <div className="inline-flex items-center gap-1 rounded-lg border border-white/10 bg-[#08090e] p-1">
              {(
                [
                  ['all', `全部 (${templates.length})`],
                  ['16:9', '16:9 横屏'],
                  ['9:16', '9:16 竖屏'],
                ] as Array<[AspectFilter, string]>
              ).map(([key, label]) => (
                <button
                  key={key}
                  type="button"
                  onClick={() => setAspectFilter(key)}
                  className={cn(
                    'rounded-md border-0 px-2.5 py-1 text-xs font-semibold transition cursor-pointer',
                    aspectFilter === key
                      ? 'bg-white/12 text-white'
                      : 'bg-transparent text-white/55 hover:text-white',
                  )}
                >
                  {label}
                </button>
              ))}
            </div>
            <button
              type="button"
              className="modal-close"
              aria-label="关闭模板选择器"
              onClick={onClose}
            >
              <X className="h-4 w-4" />
            </button>
          </div>
        </div>

        {/* 顶部按需展开的真实样片播放器 */}
        {previewTemplate && previewTemplate.sample_url && isSafeURL(previewTemplate.sample_url) && (
          <div className="mb-4 overflow-hidden rounded-xl border border-[#f0b849]/35 bg-[#07080c] p-3">
            <div className="mb-2.5 flex flex-wrap items-center justify-between gap-2">
              <div className="flex items-center gap-2 text-xs font-bold text-white">
                <span className="pill gold">{previewTemplate.aspect}</span>
                <span>样片播放：{previewTemplate.name}</span>
              </div>
              <div className="flex items-center gap-2">
                <button
                  type="button"
                  className="dm-btn sm"
                  onClick={() => handleChoose(previewTemplate.id)}
                >
                  {previewTemplate.id === selectedId ? '继续使用此模板 ✓' : '选用此模板并关闭'}
                </button>
                <button
                  type="button"
                  className="dm-btn secondary sm"
                  onClick={() => setPreviewTemplateId(null)}
                >
                  收起样片
                </button>
              </div>
            </div>
            <video
              ref={videoRef}
              key={previewTemplate.sample_url}
              src={previewTemplate.sample_url}
              poster={
                previewTemplate.poster_url && isSafeURL(previewTemplate.poster_url)
                  ? previewTemplate.poster_url
                  : undefined
              }
              controls
              autoPlay
              playsInline
              preload="metadata"
              onPlay={() =>
                window.dispatchEvent(
                  new CustomEvent('dm:media-play', { detail: { source: 'template-sample' } }),
                )
              }
              className="mx-auto block max-h-[48vh] w-full rounded-lg bg-black object-contain"
            />
          </div>
        )}

        {/* 模板卡片网格 */}
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-4">
          {filtered.map((tpl) => {
            const isSelected = tpl.id === selectedId;
            const isPreviewing = previewTemplate?.id === tpl.id;
            const isPremium = Boolean(tpl.is_premium) || premiumSet.has(tpl.id);
            const extraCredits =
              typeof tpl.extra_credits === 'number'
                ? tpl.extra_credits
                : isPremium
                  ? defaultPremiumCredits
                  : 0;
            const canPlay = Boolean(tpl.has_sample && isSafeURL(tpl.sample_url));

            return (
              <div
                key={tpl.id}
                data-template-id={tpl.id}
                data-selected={isSelected ? 'true' : 'false'}
                data-previewing={isPreviewing ? 'true' : 'false'}
                className={cn(
                  'group flex flex-col overflow-hidden rounded-xl border bg-[#090b10] transition-all',
                  isPreviewing
                    ? 'border-[#f0b849] bg-[#14110b] shadow-[0_0_0_1px_rgba(240,184,73,0.55),0_8px_24px_rgba(240,184,73,0.16)]'
                    : isSelected
                      ? hasPreview
                        ? 'border-[#e5484d]/35 hover:border-[#e5484d]/60'
                        : 'border-[#e5484d] shadow-[0_0_0_1px_rgba(229,72,77,0.4)]'
                      : 'border-white/8 hover:border-white/25',
                )}
              >
                <div
                  onClick={() => {
                    if (canPlay) setPreviewTemplateId(tpl.id);
                    else handleChoose(tpl.id);
                  }}
                  className="relative aspect-video w-full cursor-pointer overflow-hidden bg-black"
                >
                  {tpl.poster_url && isSafeURL(tpl.poster_url) ? (
                    <img
                      src={tpl.poster_url}
                      alt={`${tpl.name} 样片封面`}
                      loading="lazy"
                      className={cn(
                        'h-full w-full object-cover transition-transform duration-300 group-hover:scale-105',
                        tpl.aspect === '9:16' && 'object-top',
                      )}
                    />
                  ) : (
                    <div className="flex h-full w-full items-center justify-center bg-gradient-to-br from-[#171b26] to-[#08090d] text-xs text-white/50">
                      {tpl.width}×{tpl.height} @ {tpl.fps}fps
                    </div>
                  )}

                  <div className="pointer-events-none absolute inset-0 bg-gradient-to-t from-black/75 via-transparent to-black/30" />
                  <span className="absolute left-2 top-2 rounded-md border border-white/15 bg-black/70 px-1.5 py-0.5 text-[10px] font-bold text-white">
                    {tpl.aspect}
                  </span>
                  {isPremium && (
                    <span className="absolute right-2 top-2 inline-flex items-center gap-1 rounded-md bg-[#f0b849] px-1.5 py-0.5 text-[10px] font-extrabold text-[#090b10]">
                      <Crown className="h-2.5 w-2.5" /> PRO
                      {extraCredits > 0 ? ` +${extraCredits}积分` : ''}
                    </span>
                  )}
                  {isPreviewing ? (
                    <span className="pointer-events-none absolute bottom-2 left-2 inline-flex items-center gap-1.5 rounded-md bg-[#f0b849] px-2 py-0.5 text-[10px] font-extrabold text-[#090b10] shadow-sm">
                      <span className="h-1.5 w-1.5 rounded-full bg-[#090b10]" />
                      预览中
                    </span>
                  ) : (
                    canPlay && (
                      <span className="pointer-events-none absolute left-1/2 top-1/2 flex h-9 w-9 -translate-x-1/2 -translate-y-1/2 items-center justify-center rounded-full bg-[#e5484d]/90 text-white shadow-[0_0_18px_rgba(229,72,77,0.5)] transition-transform group-hover:scale-110">
                        <Play className="h-3.5 w-3.5 fill-current pl-0.5" />
                      </span>
                    )
                  )}
                </div>

                <div className="flex flex-1 flex-col gap-2 p-3">
                  <div className="flex items-center justify-between gap-2 text-xs font-bold text-white">
                    <span className="truncate">{tpl.name || tpl.id}</span>
                    {tpl.is_default && <span className="pill info">默认</span>}
                  </div>
                  <div className="line-clamp-2 flex-1 text-[11px] leading-relaxed text-white/55">
                    {tpl.description || `${tpl.width}×${tpl.height} @ ${tpl.fps}fps`}
                  </div>
                  <div className="mt-1 flex gap-1.5">
                    {canPlay && (
                      <button
                        type="button"
                        aria-pressed={isPreviewing}
                        className={cn('dm-btn sm flex-1', isPreviewing ? 'gold' : 'secondary')}
                        onClick={() => setPreviewTemplateId(tpl.id)}
                      >
                        {isPreviewing ? '预览中' : '播样片'}
                      </button>
                    )}
                    <button
                      type="button"
                      className={cn(
                        'dm-btn sm flex-1',
                        !isSelected
                          ? 'secondary'
                          : hasPreview && !isPreviewing
                            ? 'secondary !border-[#e5484d]/45 !bg-[#e5484d]/12 !text-[#ff9b9e]'
                            : '',
                      )}
                      onClick={() => handleChoose(tpl.id)}
                    >
                      {isSelected ? (
                        <>
                          <Check className="h-3.5 w-3.5" /> 已选
                        </>
                      ) : (
                        '选用'
                      )}
                    </button>
                  </div>
                </div>
              </div>
            );
          })}
        </div>
      </div>
    </div>
  );
}

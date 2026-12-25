import { Check, Crown, Film, MessageSquareText, Music2, Play, Sparkles, Sliders, Tag, X } from 'lucide-react';
import { useEffect, useMemo, useRef, useState } from 'react';
import { sceneLabelCnFromCatalog, useCatalog } from '../services/catalog';
import { formatBgmLabel, useBgmCatalog } from '../services/templates';
import type { Template, TemplateRecommendation } from '../types/api';
import { cn } from '../utils/cn';
import { isSafeURL } from '../utils/format';

const ROLE_ARC_LABEL: Record<string, string> = {
  steady_support: '契合辅助节奏',
  steady_core: '契合核心 Carry',
  support_to_core: '契合辅助转核',
  core_to_support: '契合团队转辅',
  flex: '全能节奏适配',
};

function formatRecommendationReasons(reasons?: string[]): string {
  if (!Array.isArray(reasons) || reasons.length === 0) return '';
  const parts: string[] = [];
  for (const raw of reasons) {
    const clean = String(raw || '').trim();
    if (!clean) continue;
    if (clean.startsWith('scene_match:')) {
      const sceneType = clean.slice('scene_match:'.length).trim();
      const label = sceneLabelCnFromCatalog(sceneType);
      parts.push(`匹配「${label}」`);
    } else if (clean.startsWith('role_affinity:')) {
      const arc = clean.slice('role_affinity:'.length).trim();
      parts.push(ROLE_ARC_LABEL[arc] || arc);
    } else {
      parts.push(clean);
    }
  }
  return parts.join(' · ');
}

interface TemplatePickerProps {
  open: boolean;
  templates: Template[];
  selectedId: string;
  premiumTemplateIds: string[];
  recommendations?: TemplateRecommendation[];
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
  recommendations = [],
  initialPreviewId,
  preferredAspect,
  defaultPremiumCredits = 0,
  title,
  onSelect,
  onClose,
}: TemplatePickerProps) {
  useCatalog();
  const bgmCatalog = useBgmCatalog();
  const [previewTemplateId, setPreviewTemplateId] = useState<string | null>(null);
  const [focusedTemplateId, setFocusedTemplateId] = useState<string | null>(null);
  const [aspectFilter, setAspectFilter] = useState<AspectFilter>('all');
  const [tagFilter, setTagFilter] = useState<string>('all');
  const [onlyRecommended, setOnlyRecommended] = useState<boolean>(false);
  const videoRef = useRef<HTMLVideoElement | null>(null);
  const premiumSet = useMemo(() => new Set(premiumTemplateIds), [premiumTemplateIds]);

  const { rankOrderMap, recommendationMap } = useMemo(() => {
    const order = new Map<string, number>();
    const matched = new Map<string, { rank: number; item: TemplateRecommendation }>();
    let matchedRank = 0;
    recommendations.forEach((item, idx) => {
      if (!item.template_id) return;
      if (!order.has(item.template_id)) {
        order.set(item.template_id, idx + 1);
      }
      if (Array.isArray(item.reasons) && item.reasons.length > 0 && !matched.has(item.template_id)) {
        matchedRank += 1;
        matched.set(item.template_id, { rank: matchedRank, item });
      }
    });
    return { rankOrderMap: order, recommendationMap: matched };
  }, [recommendations]);

  const availableTags = useMemo(() => {
    const counts = new Map<string, number>();
    for (const tpl of templates) {
      for (const raw of tpl.tags || []) {
        const clean = String(raw || '').trim().toLowerCase();
        if (!clean || clean === 'landscape' || clean === 'portrait') continue;
        counts.set(clean, (counts.get(clean) || 0) + 1);
      }
    }
    return Array.from(counts.entries())
      .sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]))
      .map(([tag]) => tag);
  }, [templates]);

  useEffect(() => {
    if (!open) {
      setPreviewTemplateId(null);
      setFocusedTemplateId(null);
      setAspectFilter('all');
      setTagFilter('all');
      setOnlyRecommended(false);
      return;
    }
    setPreviewTemplateId(initialPreviewId || null);
    setFocusedTemplateId(initialPreviewId || selectedId || null);
    setTagFilter('all');
    setOnlyRecommended(false);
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

  const filtered = useMemo(() => {
    let list = templates;
    if (aspectFilter !== 'all') {
      list = list.filter((t) => t.aspect === aspectFilter);
    }
    if (tagFilter !== 'all') {
      list = list.filter((t) =>
        (t.tags || []).some((tag) => String(tag || '').trim().toLowerCase() === tagFilter),
      );
    }
    if (onlyRecommended && recommendationMap.size > 0) {
      list = list.filter((t) => recommendationMap.has(t.id));
    }
    if (rankOrderMap.size > 0) {
      return [...list].sort((a, b) => {
        const ra = rankOrderMap.get(a.id) ?? Number.MAX_SAFE_INTEGER;
        const rb = rankOrderMap.get(b.id) ?? Number.MAX_SAFE_INTEGER;
        return ra - rb;
      });
    }
    return list;
  }, [templates, aspectFilter, tagFilter, onlyRecommended, recommendationMap, rankOrderMap]);

  const previewTemplate = useMemo(() => {
    if (!previewTemplateId) return null;
    const target = filtered.find((t) => t.id === previewTemplateId) || null;
    if (target && target.has_sample && isSafeURL(target.sample_url)) {
      return target;
    }
    return null;
  }, [filtered, previewTemplateId]);

  const activeTemplate = useMemo(() => {
    if (previewTemplate) return previewTemplate;
    if (focusedTemplateId) {
      const focused = filtered.find((t) => t.id === focusedTemplateId);
      if (focused) return focused;
    }
    const selectedInFiltered = filtered.find((t) => t.id === selectedId);
    if (selectedInFiltered) return selectedInFiltered;
    return filtered[0] || templates[0] || null;
  }, [previewTemplate, focusedTemplateId, filtered, selectedId, templates]);

  if (!open || templates.length === 0) return null;

  const hasPreview = Boolean(previewTemplate);
  const hasActiveOther = Boolean(activeTemplate && activeTemplate.id !== selectedId);
  const dimSelectedCard = hasPreview || hasActiveOther;

  const handleChoose = (tid: string) => {
    onSelect(tid);
    onClose();
  };

  const handleStartPreview = (tpl: Template) => {
    setFocusedTemplateId(tpl.id);
    if (tpl.has_sample && isSafeURL(tpl.sample_url)) {
      setPreviewTemplateId(tpl.id);
    } else {
      setPreviewTemplateId(null);
    }
  };

  const handleFocusCard = (tpl: Template) => {
    setFocusedTemplateId(tpl.id);
    if (previewTemplateId && previewTemplateId !== tpl.id) {
      if (tpl.has_sample && isSafeURL(tpl.sample_url)) {
        setPreviewTemplateId(tpl.id);
      } else {
        setPreviewTemplateId(null);
      }
    }
  };

  const getTemplatePricing = (tpl: Template) => {
    const isPremium = Boolean(tpl.is_premium) || premiumSet.has(tpl.id);
    const extraCredits =
      typeof tpl.extra_credits === 'number'
        ? tpl.extra_credits
        : isPremium
          ? defaultPremiumCredits
          : 0;
    return { isPremium, extraCredits };
  };

  const activePricing = activeTemplate ? getTemplatePricing(activeTemplate) : null;
  const activeCanPlay = Boolean(
    activeTemplate && activeTemplate.has_sample && isSafeURL(activeTemplate.sample_url),
  );
  const isActivePlaying = Boolean(
    activeTemplate && previewTemplate && previewTemplate.id === activeTemplate.id,
  );
  const activeBgmLabel = activeTemplate?.default_bgm
    ? formatBgmLabel(activeTemplate.default_bgm, bgmCatalog)
    : '跟随原声 / 自选 BGM';
  const activeEditingLabel = activeTemplate?.is_montage
    ? activeTemplate.editing_preset === 'combat_fast' || activeTemplate.editing_mode === 'combat_fast'
      ? '极速高能踩点剪辑'
      : '电影级节奏混剪'
    : '标准高光集锦';
  const activeRecommendation = activeTemplate ? recommendationMap.get(activeTemplate.id) : undefined;
  const activeRecommendationText = formatRecommendationReasons(activeRecommendation?.item.reasons);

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
      <div className="modal !max-w-[1060px] !p-5 sm:!p-6">
        <div className="modal-head !mb-4">
          <div>
            <div className="flex items-center gap-2">
              <Sparkles className="h-4 w-4 text-[#f0b849]" />
              <h2>{title || '选择视频包装模板'}</h2>
            </div>
            <p className="mt-0.5 mb-0 text-xs text-white/55">
              左侧切换模板查看完整风格说明，右侧实时播放成片样片并确认选用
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
                  onClick={() => {
                    setAspectFilter(key);
                    if (
                      key !== 'all' &&
                      previewTemplateId &&
                      !templates.some((t) => t.id === previewTemplateId && t.aspect === key)
                    ) {
                      setPreviewTemplateId(null);
                    }
                  }}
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

        {/* 标签筛选条与服务端推荐过滤 */}
        {(availableTags.length > 0 || recommendationMap.size > 0) && (
          <div
            className="mb-3 flex flex-wrap items-center gap-1.5"
            data-testid="template-picker-tag-bar"
          >
            <Tag className="h-3.5 w-3.5 text-white/45" />
            <button
              type="button"
              onClick={() => {
                setTagFilter('all');
                setOnlyRecommended(false);
              }}
              className={cn(
                'rounded-full border px-2.5 py-0.5 text-[11px] font-semibold transition cursor-pointer',
                tagFilter === 'all' && !onlyRecommended
                  ? 'border-[#f0b849]/50 bg-[#f0b849]/15 text-[#f0b849]'
                  : 'border-white/10 bg-white/[0.03] text-white/60 hover:text-white',
              )}
            >
              全部风格
            </button>
            {recommendationMap.size > 0 && (
              <button
                type="button"
                data-testid="template-filter-recommended"
                onClick={() => setOnlyRecommended((v) => !v)}
                className={cn(
                  'inline-flex items-center gap-1 rounded-full border px-2.5 py-0.5 text-[11px] font-semibold transition cursor-pointer',
                  onlyRecommended
                    ? 'border-[#30d18d]/60 bg-[#30d18d]/18 text-[#7debb8]'
                    : 'border-[#30d18d]/30 bg-[#30d18d]/8 text-[#7debb8]/85 hover:border-[#30d18d]/60',
                )}
              >
                <Sparkles className="h-3 w-3" />
                本局智能推荐 ({recommendationMap.size})
              </button>
            )}
            {availableTags.map((tag) => (
              <button
                key={tag}
                type="button"
                data-template-tag-chip={tag}
                onClick={() => setTagFilter((cur) => (cur === tag ? 'all' : tag))}
                className={cn(
                  'rounded-full border px-2.5 py-0.5 text-[11px] font-medium transition cursor-pointer',
                  tagFilter === tag
                    ? 'border-[#38bdf8]/60 bg-[#38bdf8]/16 text-[#7dd3fc]'
                    : 'border-white/10 bg-white/[0.03] text-white/55 hover:border-white/25 hover:text-white',
                )}
              >
                #{tag}
              </button>
            ))}
          </div>
        )}

        {/* 左右两列布局：左列紧凑模板清单，右列实景样片与完整描述舞台 */}
        <div className="grid grid-cols-1 gap-4 lg:grid-cols-[minmax(0,370px)_minmax(0,1fr)] lg:items-start">
          {/* 左列：模板列表 */}
          <div
            className="flex flex-col gap-2.5 lg:max-h-[68vh] lg:overflow-y-auto lg:pr-1"
            data-testid="template-picker-list"
          >
            {filtered.map((tpl) => {
              const isSelected = tpl.id === selectedId;
              const isPreviewing = previewTemplate?.id === tpl.id;
              const isFocused = activeTemplate?.id === tpl.id;
              const isHighlighted = isPreviewing || (isFocused && !isSelected);
              const { isPremium, extraCredits } = getTemplatePricing(tpl);
              const canPlay = Boolean(tpl.has_sample && isSafeURL(tpl.sample_url));
              const rec = recommendationMap.get(tpl.id);

              return (
                <div
                  key={tpl.id}
                  tabIndex={0}
                  data-template-id={tpl.id}
                  data-selected={isSelected ? 'true' : 'false'}
                  data-previewing={isPreviewing ? 'true' : 'false'}
                  data-focused={isFocused ? 'true' : 'false'}
                  onClick={() => handleFocusCard(tpl)}
                  onKeyDown={(e) => {
                    if (e.target === e.currentTarget && (e.key === 'Enter' || e.key === ' ')) {
                      e.preventDefault();
                      handleFocusCard(tpl);
                    }
                  }}
                  className={cn(
                    'group flex cursor-pointer items-stretch gap-3 overflow-hidden rounded-xl border bg-[#090b10] p-2.5 transition-all outline-none',
                    isHighlighted
                      ? 'border-[#f0b849] bg-[#14110b] shadow-[0_0_0_1px_rgba(240,184,73,0.55),0_8px_24px_rgba(240,184,73,0.16)]'
                      : isSelected
                        ? dimSelectedCard
                          ? 'border-[#e5484d]/35 hover:border-[#e5484d]/60'
                          : 'border-[#e5484d] bg-[#130d10] shadow-[0_0_0_1px_rgba(229,72,77,0.4)]'
                        : 'border-white/8 hover:border-white/25 hover:bg-[#0e111a]',
                  )}
                >
                  {/* 左侧缩略图（点击非播放键区域同样切换当前查看模板） */}
                  <div className="relative h-[74px] w-[112px] shrink-0 overflow-hidden rounded-lg border border-white/10 bg-black">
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
                      <div className="flex h-full w-full flex-col items-center justify-center gap-1 bg-gradient-to-br from-[#161c2b] via-[#0e121c] to-[#08090d] px-1 text-center text-[10px] text-white/55">
                        <Film className="h-3.5 w-3.5 text-[#38bdf8]/75" />
                        <span>{tpl.aspect}</span>
                      </div>
                    )}

                    <div className="pointer-events-none absolute inset-0 bg-gradient-to-t from-black/75 via-transparent to-black/25" />
                    <span className="pointer-events-none absolute left-1.5 top-1.5 rounded bg-black/75 px-1.5 py-0.5 text-[9px] font-bold text-white">
                      {tpl.aspect}
                    </span>

                    {isPreviewing ? (
                      <span className="pointer-events-none absolute bottom-1.5 left-1.5 inline-flex items-center gap-1 rounded bg-[#f0b849] px-1.5 py-0.5 text-[9px] font-extrabold text-[#090b10]">
                        <span className="h-1.5 w-1.5 rounded-full bg-[#090b10]" />
                        预览中
                      </span>
                    ) : isFocused && !isSelected ? (
                      <span className="pointer-events-none absolute bottom-1.5 left-1.5 inline-flex items-center gap-1 rounded bg-[#f0b849]/95 px-1.5 py-0.5 text-[9px] font-extrabold text-[#090b10]">
                        <span className="h-1.5 w-1.5 rounded-full bg-[#090b10]" />
                        查看中
                      </span>
                    ) : null}

                    {!isPreviewing && canPlay && (
                      <button
                        type="button"
                        aria-label={`播放 ${tpl.name || tpl.id} 样片`}
                        onClick={(e) => {
                          e.stopPropagation();
                          handleStartPreview(tpl);
                        }}
                        className="absolute left-1/2 top-1/2 flex h-7 w-7 -translate-x-1/2 -translate-y-1/2 items-center justify-center rounded-full border-0 bg-[#e5484d]/90 p-0 text-white shadow-[0_0_14px_rgba(229,72,77,0.5)] transition-transform hover:scale-110 cursor-pointer"
                      >
                        <Play className="h-3 w-3 fill-current pl-0.5" />
                      </button>
                    )}
                  </div>

                  {/* 右侧简要信息与快捷操作 */}
                  <div className="flex min-w-0 flex-1 flex-col justify-between gap-1.5">
                    <div>
                      <div className="flex items-center gap-1.5">
                        <span className="truncate text-xs font-bold text-white">
                          {tpl.name || tpl.id}
                        </span>
                        {rec && (
                          <span
                            className="pill ok shrink-0 !px-1.5 !py-0 !text-[10px]"
                            data-testid={`template-rec-badge-${tpl.id}`}
                          >
                            推荐 #{rec.rank}
                          </span>
                        )}
                        {tpl.is_default && (
                          <span className="pill info shrink-0 !px-1.5 !py-0 !text-[10px]">默认</span>
                        )}
                      </div>

                      <div className="mt-1 flex flex-wrap items-center gap-1.5">
                        {isPremium && (
                          <span className="inline-flex items-center gap-0.5 rounded bg-[#f0b849] px-1.5 py-0.5 text-[9px] font-extrabold text-[#090b10]">
                            <Crown className="h-2.5 w-2.5" /> PRO
                            {extraCredits > 0 ? ` +${extraCredits}积分` : ''}
                          </span>
                        )}
                        <span className="line-clamp-1 min-w-0 flex-1 text-[11px] text-white/50">
                          {tpl.description || `${tpl.width}×${tpl.height} @ ${tpl.fps}fps`}
                        </span>
                      </div>
                    </div>

                    <div className="flex items-center gap-1.5">
                      {canPlay && (
                        <button
                          type="button"
                          aria-pressed={isPreviewing}
                          className={cn(
                            'dm-btn sm !px-2.5 !py-1 text-[11px]',
                            isPreviewing ? 'gold' : 'secondary',
                          )}
                          onClick={(e) => {
                            e.stopPropagation();
                            handleStartPreview(tpl);
                          }}
                        >
                          {isPreviewing ? '预览中' : '播样片'}
                        </button>
                      )}
                      <button
                        type="button"
                        className={cn(
                          'dm-btn sm !px-2.5 !py-1 text-[11px]',
                          !isSelected
                            ? 'secondary'
                            : dimSelectedCard && !isPreviewing
                              ? 'secondary !border-[#e5484d]/45 !bg-[#e5484d]/12 !text-[#ff9b9e]'
                              : '',
                        )}
                        onClick={(e) => {
                          e.stopPropagation();
                          handleChoose(tpl.id);
                        }}
                      >
                        {isSelected ? (
                          <>
                            <Check className="h-3 w-3" /> 已选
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

          {/* 右列：实景样片播放 + 完整模板描述与规格舞台 */}
          {activeTemplate && (
            <div
              className="flex flex-col gap-3.5 rounded-2xl border border-white/10 bg-[#080a10] p-4"
              data-testid="template-detail-panel"
            >
              {/* 1. 样片播放器 / 静态封面舞台 */}
              {isActivePlaying &&
              activeTemplate.sample_url &&
              isSafeURL(activeTemplate.sample_url) ? (
                <div className="overflow-hidden rounded-xl border border-[#f0b849]/35 bg-[#050609] p-2.5">
                  <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
                    <div className="flex items-center gap-2 text-xs font-bold text-white">
                      <span className="pill gold">{activeTemplate.aspect}</span>
                      <span>样片播放：{activeTemplate.name}</span>
                    </div>
                    <button
                      type="button"
                      className="dm-btn secondary sm !py-1 !px-2.5 text-[11px]"
                      onClick={() => setPreviewTemplateId(null)}
                    >
                      收起样片
                    </button>
                  </div>
                  <video
                    ref={videoRef}
                    key={activeTemplate.sample_url}
                    src={activeTemplate.sample_url}
                    poster={
                      activeTemplate.poster_url && isSafeURL(activeTemplate.poster_url)
                        ? activeTemplate.poster_url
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
                    className="mx-auto block max-h-[42vh] w-full rounded-lg bg-black object-contain"
                  />
                </div>
              ) : (
                <div className="relative aspect-video w-full overflow-hidden rounded-xl border border-white/10 bg-[#050609]">
                  {activeTemplate.poster_url && isSafeURL(activeTemplate.poster_url) ? (
                    activeTemplate.aspect === '9:16' ? (
                      <>
                        <img
                          src={activeTemplate.poster_url}
                          alt=""
                          aria-hidden="true"
                          className="absolute inset-0 h-full w-full scale-110 object-cover opacity-30 blur-xl"
                        />
                        <img
                          src={activeTemplate.poster_url}
                          alt={`${activeTemplate.name} 预览封面`}
                          className="relative z-10 mx-auto h-full w-auto max-w-full object-contain"
                        />
                      </>
                    ) : (
                      <img
                        src={activeTemplate.poster_url}
                        alt={`${activeTemplate.name} 预览封面`}
                        className="h-full w-full object-cover"
                      />
                    )
                  ) : (
                    <div className="flex h-full w-full flex-col items-center justify-center gap-2.5 bg-gradient-to-br from-[#141a29] via-[#0c101a] to-[#06080d] px-6 text-center">
                      <span className="flex h-11 w-11 items-center justify-center rounded-2xl border border-[#38bdf8]/30 bg-[#38bdf8]/10 text-[#38bdf8]">
                        <Film className="h-5 w-5" />
                      </span>
                      <div className="text-sm font-bold text-white">{activeTemplate.name}</div>
                      <div className="text-xs text-white/55">
                        {activeTemplate.width}×{activeTemplate.height} @ {activeTemplate.fps}fps ·{' '}
                        {activeTemplate.aspect}
                      </div>
                      <span className="rounded-full border border-white/10 bg-white/[0.04] px-2.5 py-0.5 text-[11px] text-white/60">
                        实景样片待生成 · 已就绪可直接选用出片
                      </span>
                    </div>
                  )}

                  <div className="pointer-events-none absolute inset-0 bg-gradient-to-t from-black/65 via-transparent to-black/25" />
                  <span className="absolute left-3 top-3 z-20 rounded-md border border-white/15 bg-black/75 px-2 py-0.5 text-[11px] font-bold text-white backdrop-blur-sm">
                    {activeTemplate.aspect}
                  </span>
                  {activePricing?.isPremium && (
                    <span className="absolute right-3 top-3 z-20 inline-flex items-center gap-1 rounded-md bg-[#f0b849] px-2 py-0.5 text-[11px] font-extrabold text-[#090b10]">
                      <Crown className="h-3 w-3" /> PRO 专享
                    </span>
                  )}

                  {activeCanPlay && (
                    <button
                      type="button"
                      onClick={() => setPreviewTemplateId(activeTemplate.id)}
                      className="absolute left-1/2 top-1/2 z-20 inline-flex -translate-x-1/2 -translate-y-1/2 items-center gap-2 rounded-full border border-white/25 bg-[#e5484d]/92 px-4 py-2 text-xs font-bold text-white shadow-[0_0_24px_rgba(229,72,77,0.55)] backdrop-blur-sm transition hover:scale-105 hover:brightness-110 cursor-pointer"
                    >
                      <Play className="h-3.5 w-3.5 fill-current" />
                      播放真实成片样片
                    </button>
                  )}
                </div>
              )}

              {/* 2. 模板标题与核心规格标签 */}
              <div>
                <div className="flex flex-wrap items-center gap-2">
                  <h3 className="m-0 text-base font-extrabold text-white">
                    {activeTemplate.name || activeTemplate.id}
                  </h3>
                  {activeRecommendation && (
                    <span className="pill ok" data-testid="template-active-rec-reason">
                      本局推荐 #{activeRecommendation.rank}
                      {activeRecommendationText ? ` · ${activeRecommendationText}` : ''}
                    </span>
                  )}
                  {activeTemplate.is_default && <span className="pill info">默认推荐</span>}
                  {activeTemplate.id === selectedId && <span className="pill ok">当前已选</span>}
                </div>

                <div className="mt-2 flex flex-wrap items-center gap-1.5 text-[11px]">
                  <span className="inline-flex items-center gap-1 rounded-md border border-white/10 bg-white/[0.04] px-2 py-0.5 text-white/75 dm-tnum">
                    <Sliders className="h-3 w-3 text-[#38bdf8]" />
                    {activeTemplate.width}×{activeTemplate.height} · {activeTemplate.fps}fps
                  </span>
                  <span className="inline-flex items-center gap-1 rounded-md border border-white/10 bg-white/[0.04] px-2 py-0.5 text-white/75">
                    <Sparkles className="h-3 w-3 text-[#f0b849]" />
                    {activeEditingLabel}
                  </span>
                  <span className="inline-flex items-center gap-1 rounded-md border border-white/10 bg-white/[0.04] px-2 py-0.5 text-white/75">
                    <Music2 className="h-3 w-3 text-[#a78bfa]" />
                    默认 BGM：{activeBgmLabel}
                  </span>
                  {activeTemplate.callout_enabled && (
                    <span className="inline-flex items-center gap-1 rounded-md border border-[#30d18d]/25 bg-[#30d18d]/10 px-2 py-0.5 text-[#7debb8]">
                      <MessageSquareText className="h-3 w-3" />
                      支持战况解说条
                    </span>
                  )}
                </div>
              </div>

              {/* 3. 完整模板描述（不截断、清晰易读） */}
              <div className="rounded-xl border border-white/[0.08] bg-white/[0.025] p-3.5">
                <div className="mb-1.5 text-[11px] font-semibold tracking-wide text-white/50">
                  模板风格与剪辑特性
                </div>
                <p
                  className="m-0 text-[13px] leading-relaxed text-white/85 whitespace-pre-line"
                  data-testid="template-detail-description"
                >
                  {activeTemplate.description ||
                    `${activeTemplate.width}×${activeTemplate.height} @ ${activeTemplate.fps}fps 标准视频包装模板。`}
                </p>
              </div>

              {/* 4. 底部确认栏 */}
              <div className="flex flex-wrap items-center justify-between gap-2.5 border-t border-white/[0.08] pt-3">
                <span className="text-xs text-white/50">
                  {activePricing?.isPremium
                    ? activePricing.extraCredits > 0
                      ? `PRO 高级模板 · 额外消耗 +${activePricing.extraCredits} 积分`
                      : 'PRO 高级模板'
                    : '基础模板 · 无额外模板加价'}
                </span>
                <div className="flex items-center gap-2">
                  {activeCanPlay && !isActivePlaying && (
                    <button
                      type="button"
                      className="dm-btn secondary sm"
                      onClick={() => setPreviewTemplateId(activeTemplate.id)}
                    >
                      <Play className="h-3.5 w-3.5" />
                      播放样片
                    </button>
                  )}
                  <button
                    type="button"
                    className="dm-btn sm"
                    onClick={() => handleChoose(activeTemplate.id)}
                  >
                    {activeTemplate.id === selectedId ? '继续使用此模板 ✓' : '选用此模板并关闭'}
                  </button>
                </div>
              </div>
            </div>
          )}
        </div>
      </div>
    </div>
  );
}

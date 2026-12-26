import { ArrowRightLeft, Crown, Layers, Play, Sparkles } from 'lucide-react';
import type React from 'react';
import { Link } from 'react-router-dom';
import type {
  AuthMeResponse,
  BatchEstimateResponse,
  CreatorPreset,
  PolicyDecision,
  PricingSummary,
  Template,
} from '../../types/api';
import { cn } from '../../utils/cn';
import { buildBillingHref, isSafeURL, templateOptionLabel } from '../../utils/format';
import { BgmPicker } from '../BgmPicker';
import { CostPreviewBar, QueueEstimateStrip } from '../CostPreviewBar';

export interface StudioConfigSidebarProps {
  templates: Template[];
  templateId: string;
  selectedTemplate: Template;
  secondaryTemplate?: Template;
  secondaryTemplateId: string;
  secondaryOptions: Template[];
  premiumTemplateIds: string[];
  primaryExtraCredits: number;
  secondaryExtraCredits: number;
  getTemplateExtraCredits: (tpl: Template) => number;
  onSelectTemplateId: (id: string) => void;
  onSelectSecondaryTemplateId: (id: string) => void;
  onOpenTemplatePicker: (target: 'primary' | 'secondary', previewId?: string) => void;
  bgm: string;
  onChangeBgm: (bgm: string) => void;
  bgmPickerOpen?: boolean;
  onBgmPickerOpenChange?: (open: boolean) => void;
  dualExport: boolean;
  dualModeLabel: string;
  isCrossAspectDual: boolean;
  onToggleDualExport: (next: boolean) => void;
  quality: 'social' | 'high';
  onChangeQuality: (q: 'social' | 'high') => void;
  customTag: string;
  customTagWarning: string;
  onChangeCustomTag: (v: string) => void;
  removeWatermark: boolean;
  onToggleRemoveWatermark: (next: boolean) => void;
  showCallout: boolean;
  onToggleShowCallout: (next: boolean) => void;
  force: boolean;
  onToggleForce: (next: boolean) => void;
  isGuestLocked: boolean;
  isVipOrAdmin: boolean;
  pricing: PricingSummary | null;
  canAccessPersonalCreatorApis: boolean;
  presets: CreatorPreset[];
  maxPresets: number;
  showPresetForm: boolean;
  onTogglePresetForm: () => void;
  presetName: string;
  onChangePresetName: (v: string) => void;
  presetIsDefault: boolean;
  onTogglePresetIsDefault: (v: boolean) => void;
  presetSaving: boolean;
  onApplyPreset: (p: CreatorPreset) => void;
  onDeletePreset: (p: CreatorPreset) => void;
  onSavePreset: (ev: React.FormEvent) => void;
  activeTemplateIds: string[];
  auth: AuthMeResponse;
  authStatus: 'loading' | 'ready' | 'error';
  estimate: PolicyDecision | null;
  batchEstimate: BatchEstimateResponse | null;
  estimateLoading: boolean;
  estimateError: string;
  onOpenLogin: () => void;
}

export function StudioConfigSidebar({
  templates,
  templateId,
  selectedTemplate,
  secondaryTemplate,
  secondaryTemplateId,
  secondaryOptions,
  premiumTemplateIds,
  primaryExtraCredits,
  secondaryExtraCredits,
  getTemplateExtraCredits,
  onSelectTemplateId,
  onSelectSecondaryTemplateId,
  onOpenTemplatePicker,
  bgm,
  onChangeBgm,
  bgmPickerOpen,
  onBgmPickerOpenChange,
  dualExport,
  dualModeLabel,
  isCrossAspectDual,
  onToggleDualExport,
  quality,
  onChangeQuality,
  customTag,
  customTagWarning,
  onChangeCustomTag,
  removeWatermark,
  onToggleRemoveWatermark,
  showCallout,
  onToggleShowCallout,
  force,
  onToggleForce,
  isGuestLocked,
  isVipOrAdmin,
  pricing,
  canAccessPersonalCreatorApis,
  presets,
  maxPresets,
  showPresetForm,
  onTogglePresetForm,
  presetName,
  onChangePresetName,
  presetIsDefault,
  onTogglePresetIsDefault,
  presetSaving,
  onApplyPreset,
  onDeletePreset,
  onSavePreset,
  activeTemplateIds,
  auth,
  authStatus,
  estimate,
  batchEstimate,
  estimateLoading,
  estimateError,
  onOpenLogin,
}: StudioConfigSidebarProps) {
  return (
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

      {/* 1. 已选模板摘要卡 */}
      <div className="relative">
        <div className="mb-1.5 flex items-center justify-between">
          <label htmlFor="template" className="!mb-0">
            包装模板
          </label>
          <button
            type="button"
            onClick={() => onOpenTemplatePicker('primary', undefined)}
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
          onChange={(e) => onSelectTemplateId(e.target.value)}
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
            onClick={() =>
              onOpenTemplatePicker(
                'primary',
                selectedTemplate.has_sample ? selectedTemplate.id : undefined,
              )
            }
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
              <span className="truncate text-xs font-bold text-white">{selectedTemplate.name}</span>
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
                onClick={() => onOpenTemplatePicker('primary', undefined)}
              >
                切换模板
              </button>
              {selectedTemplate.has_sample && (
                <button
                  type="button"
                  className="dm-btn secondary sm !py-1 !px-2 text-[11px]"
                  onClick={() => onOpenTemplatePicker('primary', selectedTemplate.id)}
                >
                  <Play className="h-3 w-3" />
                  看样片
                </button>
              )}
            </div>
          </div>
        </div>
      </div>

      {/* 2. 背景音乐 BGM */}
      <BgmPicker
        value={bgm}
        selectedTemplateId={templateId}
        defaultBgm={selectedTemplate.default_bgm}
        onChange={onChangeBgm}
        pickerOpen={bgmPickerOpen}
        onPickerOpenChange={onBgmPickerOpenChange}
      />

      {/* 3. 横竖屏双出 / 双模板联剪开关 */}
      <div className="rounded-xl border border-[#a78bfa]/25 bg-[#121020]/70 p-3">
        <label className="check text-xs" htmlFor="dual-export">
          <input
            id="dual-export"
            type="checkbox"
            disabled={templates.length < 2}
            checked={dualExport}
            onChange={(e) => onToggleDualExport(e.target.checked)}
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
          <div
            className="mt-2.5 space-y-2 border-t border-white/10 pt-2.5"
            data-testid="dual-export-panel"
          >
            <div className="flex items-center justify-between gap-2">
              <label htmlFor="secondary-template" className="!mb-0">
                副模板（双出第二套）
              </label>
              <button
                type="button"
                data-testid="open-secondary-template-picker"
                onClick={() => onOpenTemplatePicker('secondary', undefined)}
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
                onClick={() => onOpenTemplatePicker('secondary', undefined)}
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
              onChange={(e) => onSelectSecondaryTemplateId(e.target.value)}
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

      {/* 4. 进阶选项（画质 / 角标 / 水印 / 高级选项 / 预设） */}
      <div className="space-y-3 rounded-xl border border-white/[0.08] bg-[#08090e] p-3">
        <div className="grid grid-cols-1 gap-2.5">
          <div>
            <label htmlFor="quality">画质档位</label>
            <select
              id="quality"
              name="quality"
              value={quality}
              onChange={(e) => onChangeQuality(e.target.value as 'social' | 'high')}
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
              onChange={(e) => onChangeCustomTag(e.target.value)}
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
              onChange={(e) => onToggleRemoveWatermark(e.target.checked)}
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

          <label className="check text-xs" htmlFor="show-callout">
            <input
              id="show-callout"
              type="checkbox"
              checked={showCallout}
              onChange={(e) => onToggleShowCallout(e.target.checked)}
            />
            <span>显示动态战况解说条（0 积分，自动展示本段高光金句）</span>
          </label>
        </div>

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
                onChange={(e) => onToggleForce(e.target.checked)}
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

        {canAccessPersonalCreatorApis && (
          <div className="border-t border-white/[0.08] pt-2.5" data-testid="presets-bar">
            <div className="flex items-center justify-between gap-2">
              <span className="text-[11px] font-semibold text-white/65">
                常用预设（{presets.length}/{maxPresets}）
              </span>
              <button
                type="button"
                className="dm-btn secondary sm !py-1 !px-2 text-[11px]"
                onClick={onTogglePresetForm}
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
                      onClick={() => onApplyPreset(p)}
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
                      onClick={() => onDeletePreset(p)}
                      className="border-0 border-l border-white/10 bg-transparent px-1.5 py-1 text-[11px] text-white/45 hover:bg-[#ef5350]/20 hover:text-[#ff7e7b] cursor-pointer"
                    >
                      ×
                    </button>
                  </div>
                ))}
              </div>
            )}

            {showPresetForm && (
              <form className="mt-2 flex flex-wrap items-center gap-2" onSubmit={onSavePreset}>
                <input
                  aria-label="预设名称"
                  maxLength={32}
                  value={presetName}
                  onChange={(e) => onChangePresetName(e.target.value)}
                  placeholder="如：B站+抖音双出常用"
                  className="flex-1 min-w-[130px] !py-1.5 text-xs"
                />
                <label className="check text-xs">
                  <input
                    type="checkbox"
                    checked={presetIsDefault}
                    onChange={(e) => onTogglePresetIsDefault(e.target.checked)}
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
                      templates.find((t) => t.id === item.template_id)?.name || item.template_id;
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
                    <button type="button" className="dm-btn sm" onClick={onOpenLogin}>
                      立即登录解锁
                    </button>
                  )}
                  {batchEstimate.denial_code === 'INSUFFICIENT_CREDITS' && (
                    <Link
                      to={buildBillingHref({
                        from: 'studio',
                        need:
                          batchEstimate.total_cost_credits > batchEstimate.available_credits
                            ? batchEstimate.total_cost_credits - batchEstimate.available_credits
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
          onOpenLogin={onOpenLogin}
        />
      )}
    </aside>
  );
}

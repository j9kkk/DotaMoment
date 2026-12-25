import { AlertTriangle, CheckCircle2, Clock, Loader2, RefreshCw, Sparkles, X } from 'lucide-react';
import { useEffect, useMemo, useState } from 'react';
import { Link, useInRouterContext } from 'react-router-dom';
import type { CustomClipReq, PreviewClip, PreviewResponse, PreviewStatusResponse } from '../types/api';
import { cn } from '../utils/cn';
import {
  buildBillingHref,
  cameraReasonCN,
  clipLabelCN,
  clipTagCN,
  fmtSec,
  fmtTimeInput,
  formatElapsedClock,
  formatKeyEventCN,
  friendlyPreviewError,
  heroShort,
  parseTimeSec,
  stageText,
} from '../utils/format';
import { HeroPortrait } from './HeroPortrait';

interface EditablePreviewClip {
  id: string;
  type: string;
  label: string;
  labelCn: string;
  score: number;
  summary: string;
  checked: boolean;
  startSec: string;
  endSec: string;
  keyEvents: PreviewClip['key_events'];
  tags?: string[];
  camera?: PreviewClip['camera'];
}

export interface PreviewSubmitError {
  message: string;
  code?: string;
  needCredits?: number;
}

interface HighlightPreviewModalProps {
  open: boolean;
  matchId: number;
  steam32Id: number;
  preview: PreviewResponse | null;
  previewStatus?: PreviewStatusResponse | null;
  loading: boolean;
  error: string;
  submitError?: PreviewSubmitError | null;
  dualExport: boolean;
  modeSummary?: string;
  submitting: boolean;
  onClose: () => void;
  onRefresh: () => void;
  onSubmitSelected: (clips: CustomClipReq[]) => Promise<void>;
  onOpenLogin?: () => void;
  onClearSubmitError?: () => void;
  onManualFallback?: () => void;
}

function parseEditableSec(raw: string): number {
  const parsed = parseTimeSec(raw);
  if (parsed === null) return Number.NaN;
  return parsed;
}

function segmentColor(type: string, checked: boolean): string {
  if (!checked) return 'rgba(255, 255, 255, 0.14)';
  switch (type) {
    case 'rampage':
    case 'ultra_kill':
      return '#ff5b37';
    case 'aegis_snatch':
    case 'roshan_wipe':
    case 'buyback_turnaround':
      return '#f0b849';
    case 'skillshot_kill':
      return '#22d3ee';
    case 'big_ultimate':
      return '#c084fc';
    case 'clutch_save':
      return '#4ade80';
    case 'clutch_interrupt':
      return '#e879f9';
    case 'tp_countergank':
      return '#60a5fa';
    case 'solo_outplay':
      return '#fb7185';
    case 'burst_delete':
      return '#f97316';
    case 'skirmish':
      return '#2dd4bf';
    default:
      return '#38bdf8';
  }
}

interface TagBadge {
  key: string;
  label: string;
}

function tagBadgeClass(tagKey: string): string {
  switch (tagKey) {
    case 'clutch_interrupt':
      return 'pill tag-clutch_interrupt';
    case 'tp_countergank':
      return 'pill tag-tp_countergank';
    case 'spell_reflect':
      return 'pill tag-spell_reflect';
    case 'highground_fight':
      return 'pill tag-highground_fight';
    default:
      return 'pill purple';
  }
}

function getUniqueTagBadges(tags: string[] | undefined, labelCn: string): TagBadge[] {
  if (!tags || tags.length === 0) return [];
  const out: TagBadge[] = [];
  const seen = new Set<string>();
  for (const raw of tags) {
    const cn = clipTagCN(raw, labelCn);
    if (!cn || seen.has(cn)) continue;
    seen.add(cn);
    const key = String(raw || '')
      .trim()
      .toLowerCase()
      .replace(/[\s-]+/g, '_');
    out.push({ key, label: cn });
    if (out.length >= 4) break;
  }
  return out;
}

function getDisplaySummary(row: EditablePreviewClip, tagBadges: TagBadge[]): string {
  const direct = row.summary.trim();
  if (direct) return direct;

  const eventParts: string[] = [];
  const seenEv = new Set<string>();
  for (const ev of row.keyEvents || []) {
    const text = formatKeyEventCN(ev);
    if (!text || seenEv.has(text)) continue;
    seenEv.add(text);
    eventParts.push(text);
    if (eventParts.length >= 3) break;
  }

  const tagsPart = tagBadges
    .slice(0, 2)
    .map((b) => b.label)
    .join(' · ');
  const eventsPart = eventParts.join('、');
  if (tagsPart && eventsPart) return `${tagsPart}：${eventsPart}`;
  if (eventsPart) return `${row.labelCn}：${eventsPart}`;
  if (tagsPart) return `${row.labelCn}（${tagsPart}）`;
  return `${row.labelCn}高光片段`;
}

interface SwimlaneSegment {
  row: EditablePreviewClip;
  startSec: number;
  endSec: number;
  leftPct: number;
  widthPct: number;
  lane: number;
}

export function computeTimelineSwimlanes(
  rows: EditablePreviewClip[],
  timelineTotalSec: number,
): { segments: SwimlaneSegment[]; laneCount: number } {
  const safeTotal = Math.max(1, timelineTotalSec);
  const prepared = rows.map((row) => {
    const rawS = parseEditableSec(row.startSec);
    const rawE = parseEditableSec(row.endSec);
    const s = Number.isFinite(rawS) ? Math.max(0, rawS) : 0;
    const e = Number.isFinite(rawE) && rawE > s ? rawE : s + 15;
    const leftPct = Math.min(94, (s / safeTotal) * 100);
    const widthPct = Math.max(6, Math.min(100 - leftPct, ((e - s) / safeTotal) * 100));
    return {
      row,
      startSec: s,
      endSec: e,
      leftPct,
      widthPct,
      rightPct: leftPct + widthPct,
    };
  });

  const sorted = [...prepared].sort((a, b) =>
    a.leftPct !== b.leftPct ? a.leftPct - b.leftPct : a.rightPct - b.rightPct,
  );

  const laneEnds: number[] = [];
  const segments: SwimlaneSegment[] = [];

  for (const item of sorted) {
    let assigned = -1;
    for (let i = 0; i < laneEnds.length; i++) {
      if (laneEnds[i] <= item.leftPct + 0.1) {
        assigned = i;
        laneEnds[i] = item.rightPct;
        break;
      }
    }
    if (assigned === -1) {
      assigned = laneEnds.length;
      laneEnds.push(item.rightPct);
    }
    segments.push({
      row: item.row,
      startSec: item.startSec,
      endSec: item.endSec,
      leftPct: item.leftPct,
      widthPct: item.widthPct,
      lane: assigned,
    });
  }

  return { segments, laneCount: Math.max(1, laneEnds.length) };
}

export function HighlightPreviewModal({
  open,
  matchId,
  steam32Id,
  preview,
  previewStatus = null,
  loading,
  error,
  submitError = null,
  dualExport,
  modeSummary,
  submitting,
  onClose,
  onRefresh,
  onSubmitSelected,
  onOpenLogin,
  onClearSubmitError,
  onManualFallback,
}: HighlightPreviewModalProps) {
  const inRouter = useInRouterContext();
  const [rows, setRows] = useState<EditablePreviewClip[]>([]);
  const [validationError, setValidationError] = useState('');
  const [elapsedSec, setElapsedSec] = useState(0);

  useEffect(() => {
    if (!open || !loading) {
      setElapsedSec(0);
      return;
    }
    const started = Date.now();
    const timer = window.setInterval(() => {
      setElapsedSec(Math.floor((Date.now() - started) / 1000));
    }, 1000);
    return () => window.clearInterval(timer);
  }, [open, loading, matchId, steam32Id]);

  useEffect(() => {
    if (!open) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape' && !submitting) {
        onClose();
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [open, submitting, onClose]);

  useEffect(() => {
    if (!preview || !Array.isArray(preview.clips)) {
      setRows([]);
      setValidationError('');
      return;
    }
    setRows(
      preview.clips.map((clip) => ({
        id: clip.id,
        type: clip.type,
        label: clip.label,
        labelCn: clipLabelCN(clip.type, clip.label, clip.label_cn),
        score: clip.score,
        summary: (clip.summary || '').trim(),
        checked: true,
        startSec: fmtTimeInput(clip.start_sec),
        endSec: fmtTimeInput(clip.end_sec),
        keyEvents: clip.key_events || [],
        tags: clip.tags || [],
        camera: clip.camera,
      })),
    );
    setValidationError('');
  }, [preview]);

  const selectedCount = useMemo(() => rows.filter((r) => r.checked).length, [rows]);
  const totalSelectedDur = useMemo(() => {
    return rows.reduce((acc, r) => {
      if (!r.checked) return acc;
      const s = parseEditableSec(r.startSec);
      const e = parseEditableSec(r.endSec);
      if (Number.isFinite(s) && Number.isFinite(e) && e > s) return acc + (e - s);
      return acc;
    }, 0);
  }, [rows]);
  const timelineTotalSec = useMemo(() => {
    if (preview && preview.match_duration_sec > 0) return preview.match_duration_sec;
    const maxClipEnd = rows.reduce((m, r) => {
      const e = parseEditableSec(r.endSec);
      return Math.max(m, Number.isFinite(e) ? e : 0);
    }, 0);
    return Math.max(maxClipEnd, 1800);
  }, [preview, rows]);

  const swimlaneLayout = useMemo(
    () => computeTimelineSwimlanes(rows, timelineTotalSec),
    [rows, timelineTotalSec],
  );

  if (!open) return null;

  const toggleRow = (id: string) => {
    setRows((prev) => prev.map((r) => (r.id === id ? { ...r, checked: !r.checked } : r)));
    setValidationError('');
    onClearSubmitError?.();
  };

  const toggleAll = (checked: boolean) => {
    setRows((prev) => prev.map((r) => ({ ...r, checked })));
    setValidationError('');
    onClearSubmitError?.();
  };

  const updateRowSec = (id: string, field: 'startSec' | 'endSec', value: string) => {
    setRows((prev) => prev.map((r) => (r.id === id ? { ...r, [field]: value } : r)));
    setValidationError('');
    onClearSubmitError?.();
  };

  const handleSubmit = async () => {
    const selected = rows.filter((r) => r.checked);
    if (selected.length === 0) {
      setValidationError('请至少勾选 1 段高光片段。');
      return;
    }

    const maxEnd =
      preview && preview.match_duration_sec > 0
        ? preview.match_duration_sec + 30
        : Number.POSITIVE_INFINITY;
    const customClips: CustomClipReq[] = [];
    for (let i = 0; i < selected.length; i++) {
      const r = selected[i];
      const start = parseEditableSec(r.startSec);
      const end = parseEditableSec(r.endSec);
      if (!Number.isFinite(start) || !Number.isFinite(end) || start < 0 || end <= start) {
        setValidationError(
          `片段「${r.labelCn}」的开始/结束时间格式无效（请使用 MM:SS 如 20:05），且结束时间必须大于开始时间。`,
        );
        return;
      }
      if (end - start > 120) {
        setValidationError(`片段「${r.labelCn}」单段时长不能超过 120 秒。`);
        return;
      }
      if (end > maxEnd) {
        setValidationError(`片段「${r.labelCn}」结束时间超出了本局比赛总时长。`);
        return;
      }
      const clipReq: CustomClipReq = {
        start_sec: Math.round(start * 100) / 100,
        end_sec: Math.round(end * 100) / 100,
        label: r.label || r.labelCn,
      };
      if (r.type) clipReq.type = r.type;
      if (r.tags && r.tags.length > 0) clipReq.tags = r.tags;
      if (r.camera) clipReq.camera = r.camera;
      if (r.summary) clipReq.summary = r.summary;
      customClips.push(clipReq);
    }

    setValidationError('');
    await onSubmitSelected(customClips);
  };

  const heroTitle = preview ? preview.hero_cn || heroShort(preview.hero_name) || '未知英雄' : '';
  const laneHeight = 26;
  const timelineHeight = swimlaneLayout.laneCount * laneHeight + 8;

  return (
    <div
      className="modal-backdrop"
      role="dialog"
      aria-modal="true"
      aria-label="高光预览与选片"
      data-testid="highlight-preview-modal"
      onClick={(e) => {
        if (e.target === e.currentTarget && !submitting) onClose();
      }}
    >
      <div className="modal modal-wide">
        <div className="modal-head">
          <div className="flex items-center gap-2">
            <Sparkles className="h-4 w-4 text-[#f0b849]" />
            <h2>高光预览与选片 · 比赛 #{matchId}</h2>
          </div>
          <button
            type="button"
            className="modal-close"
            aria-label="关闭高光预览弹窗"
            disabled={submitting}
            onClick={onClose}
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        {loading && (() => {
          const stStage = previewStatus?.stage || '';
          const stPct = Math.max(0, Math.min(100, Number(previewStatus?.progress) || 0));
          const displayElapsed = Math.max(elapsedSec, Number(previewStatus?.elapsed_sec) || 0);
          const stepIndex =
            stStage === 'parsing_replay' ||
            stStage === 'opening_replay' ||
            stStage === 'detecting_highlights' ||
            stStage === 'analyze_queued' ||
            stStage === 'highlights_ready'
              ? 3
              : stStage === 'downloading_replay' || stStage === 'decompressing_replay'
                ? 2
                : 1;
          const timeReassurance =
            displayElapsed < 10
              ? '正在同步本局回放元数据并准备拉取录像，请稍候…'
              : displayElapsed < 30
                ? '首次解析新对局需从 Valve 服务器拉取完整录像（约 50–150MB），通常需 20–60 秒；解析完成后将缓存 24 小时，后续预览与出片均可秒开。'
                : displayElapsed < 60
                  ? '海外回放节点传输稍慢，系统正在持续下载并校验数据，请耐心等待或先关闭弹窗（后台将继续解析并写入缓存）。'
                  : '当前回放文件较大或上游节点拥堵，仍在努力处理中；您也可以先关闭弹窗（后台不中断），或直接切换手动填写时间段。';

          const steps = [
            { idx: 1, title: '连接 OpenDota 获取官方回放地址' },
            { idx: 2, title: '从 Valve 服务器下载并解压录像文件' },
            { idx: 3, title: '逐帧解析战斗日志并智能识别高光时刻' },
          ];

          return (
            <div
              className="space-y-4 rounded-xl border border-[#38bdf8]/25 bg-[#0b1320]/80 p-5"
              data-testid="preview-loading"
            >
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex items-center gap-2 text-sm font-bold text-white">
                  <Loader2 className="h-4 w-4 animate-spin text-[#38bdf8]" />
                  <span>
                    {stStage ? stageText(stStage) : '正在拉取并解析本局回放'}
                    {stPct > 0 ? ` · ${stPct}%` : '…'}
                  </span>
                </div>
                <div className="flex items-center gap-2 text-xs text-white/65 dm-tnum">
                  <span className="pill ok !text-[10px]">0 积分免费预览</span>
                  <span className="inline-flex items-center gap-1 rounded-md border border-white/10 bg-black/35 px-2 py-0.5 font-mono">
                    <Clock className="h-3 w-3 text-[#38bdf8]" />
                    {formatElapsedClock(displayElapsed)}
                  </span>
                </div>
              </div>

              <div className={cn('bar !mt-0', stPct <= 0 && 'indeterminate')}>
                <i style={stPct > 0 ? { width: `${stPct}%` } : undefined} />
              </div>

              {previewStatus?.detail && (
                <div className="text-xs font-medium text-[#7dd3fc] dm-tnum" data-testid="preview-live-detail">
                  {previewStatus.detail}
                  {previewStatus.analyze_queue_position && previewStatus.analyze_queue_position > 0
                    ? `（解析队列前方 ${previewStatus.analyze_queue_position} 场）`
                    : ''}
                </div>
              )}

              <div className="space-y-2 rounded-lg border border-white/8 bg-[#070b12]/80 p-3">
                {steps.map((s) => {
                  const done = stepIndex > s.idx;
                  const activeStep = stepIndex === s.idx;
                  return (
                    <div
                      key={s.idx}
                      className={cn(
                        'flex items-center justify-between gap-2 text-xs',
                        done ? 'text-[#30d18d]' : activeStep ? 'font-semibold text-white' : 'text-white/40',
                      )}
                    >
                      <span className="inline-flex items-center gap-2">
                        {done ? (
                          <CheckCircle2 className="h-3.5 w-3.5 shrink-0 text-[#30d18d]" />
                        ) : activeStep ? (
                          <Loader2 className="h-3.5 w-3.5 shrink-0 animate-spin text-[#38bdf8]" />
                        ) : (
                          <span className="inline-block h-2 w-2 rounded-full bg-white/25 mx-0.5" />
                        )}
                        <span>
                          {s.idx}. {s.title}
                        </span>
                      </span>
                      <span className="text-[11px]">
                        {done ? '已完成' : activeStep ? '进行中' : '等待中'}
                      </span>
                    </div>
                  );
                })}
              </div>

              <p className="m-0 text-xs leading-relaxed text-white/65">
                {timeReassurance}
              </p>

              <div className="flex flex-wrap items-center justify-between gap-2 border-t border-white/8 pt-3">
                <span className="text-[11px] text-white/45">
                  不扣配额、不占用 GPU 渲染队列；关闭弹窗不会中断后台解析。
                </span>
                <div className="flex items-center gap-2">
                  {onManualFallback && (
                    <button
                      type="button"
                      className="dm-btn secondary sm"
                      onClick={() => {
                        onManualFallback();
                        onClose();
                      }}
                    >
                      不等了，手动填时间
                    </button>
                  )}
                  <button type="button" className="dm-btn secondary sm" onClick={onClose}>
                    关闭并后台继续
                  </button>
                </div>
              </div>
            </div>
          );
        })()}

        {!loading && error && (
          <div className="notice error" role="alert">
            <span>预览解析失败：{friendlyPreviewError(error)}</span>
            <div className="flex shrink-0 items-center gap-2">
              {onManualFallback && (
                <button
                  type="button"
                  className="dm-btn secondary sm"
                  onClick={() => {
                    onManualFallback();
                    onClose();
                  }}
                >
                  改为手动填时间
                </button>
              )}
              <button type="button" className="dm-btn secondary sm" onClick={onRefresh}>
                重试解析
              </button>
            </div>
          </div>
        )}

        {!loading && preview && (
          <>
            {/* 英雄战绩摘要栏 */}
            <div
              className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-white/10 bg-[#08090e] p-3.5"
              data-testid="preview-summary"
            >
              <div className="flex flex-wrap items-center gap-2.5">
                <HeroPortrait heroName={preview.hero_name} heroCn={heroTitle} size="md" />
                <strong className="text-base font-extrabold text-white">{heroTitle}</strong>
                <span className={`pill ${preview.win ? 'win' : 'loss'}`}>
                  {preview.win ? '胜利' : '惜败'}
                </span>
                <span className="pill info mono">
                  KDA {preview.kills}/{preview.deaths}/{preview.assists}
                </span>
                {preview.match_duration_sec > 0 && (
                  <span className="pill neutral">时长 {fmtSec(preview.match_duration_sec)}</span>
                )}
                {preview.has_master_tape && (
                  <span className="pill ok" data-testid="preview-master-badge">
                    已命中母带 · 复用折扣
                  </span>
                )}
                {preview.cached && (
                  <span className="pill purple" data-testid="preview-cached-badge">
                    已缓存秒开
                  </span>
                )}
              </div>
              <button
                type="button"
                className="dm-btn secondary sm"
                disabled={loading || submitting}
                onClick={onRefresh}
              >
                <RefreshCw className="h-3.5 w-3.5" />
                重新解析
              </button>
            </div>

            {rows.length === 0 ? (
              <div
                className="mt-4 rounded-xl border border-white/10 bg-[#08090e] p-6 text-center"
                data-testid="preview-empty"
              >
                <p className="m-0 text-sm text-white/70">未自动识别到高光，可展开手动添加片段。</p>
                {onManualFallback && (
                  <button
                    type="button"
                    className="dm-btn secondary sm mt-3"
                    onClick={() => {
                      onManualFallback();
                      onClose();
                    }}
                  >
                    展开手动添加片段
                  </button>
                )}
              </div>
            ) : (
              <>
                {/* 整局可视化高光时间轴（多轨 Swimlane 防重叠布局） */}
                <div className="mt-4 rounded-xl border border-[#38bdf8]/25 bg-[#090d16] p-3.5">
                  <div className="mb-2 flex items-center justify-between text-xs">
                    <span className="font-semibold text-white/85">
                      整局高光时间轴（点击色块快速切换勾选
                      {swimlaneLayout.laneCount > 1
                        ? ` · 已自动展开 ${swimlaneLayout.laneCount} 轨防重叠`
                        : ''}
                      ）
                    </span>
                    <span className="text-white/50 dm-tnum">
                      0:00 — {fmtSec(timelineTotalSec)}
                    </span>
                  </div>
                  <div
                    className="relative w-full overflow-hidden rounded-lg border border-white/10 bg-[#050609]"
                    style={{ height: `${timelineHeight}px` }}
                    data-testid="preview-timeline-swimlanes"
                    data-lane-count={swimlaneLayout.laneCount}
                  >
                    {swimlaneLayout.segments.map((seg) => {
                      const { row, startSec: s, endSec: e, leftPct, widthPct, lane } = seg;
                      const tagBadges = getUniqueTagBadges(row.tags, row.labelCn);
                      const segSummary = getDisplaySummary(row, tagBadges);
                      const segTitle = segSummary
                        ? `${row.labelCn} (${fmtSec(s)} – ${fmtSec(e)}) · ${segSummary}`
                        : `${row.labelCn} (${fmtSec(s)} – ${fmtSec(e)})`;
                      return (
                        <button
                          key={`tl-${row.id}`}
                          type="button"
                          data-lane={lane}
                          onClick={() => toggleRow(row.id)}
                          title={segTitle}
                          className="absolute flex items-center justify-center overflow-hidden rounded px-1 text-[10px] font-extrabold text-[#07080c] transition hover:brightness-110 cursor-pointer border-0"
                          style={{
                            left: `${leftPct}%`,
                            width: `${widthPct}%`,
                            top: `${lane * laneHeight + 4}px`,
                            height: `${laneHeight - 4}px`,
                            background: segmentColor(row.type, row.checked),
                            color: row.checked ? '#07080c' : 'rgba(255,255,255,0.55)',
                          }}
                        >
                          <span className="truncate">{row.labelCn}</span>
                        </button>
                      );
                    })}
                  </div>
                </div>

                {/* 工具栏 */}
                <div className="mt-4 mb-2.5 flex flex-wrap items-center justify-between gap-2">
                  <span className="text-xs text-white/65 dm-tnum">
                    已选 <strong className="text-white">{selectedCount}</strong> / {rows.length}{' '}
                    段（预计成片约 {Math.round(totalSelectedDur)} 秒 · Steam32: {steam32Id}）
                  </span>
                  <div className="flex gap-1.5">
                    <button
                      type="button"
                      className="dm-btn secondary sm"
                      onClick={() => toggleAll(true)}
                    >
                      全选
                    </button>
                    <button
                      type="button"
                      className="dm-btn secondary sm"
                      onClick={() => toggleAll(false)}
                    >
                      全不选
                    </button>
                  </div>
                </div>

                {/* 片段精细调整列表 */}
                <div className="flex flex-col gap-2.5">
                  {rows.map((row) => {
                    const startNum = parseEditableSec(row.startSec);
                    const endNum = parseEditableSec(row.endSec);
                    const durText =
                      Number.isFinite(startNum) && Number.isFinite(endNum) && endNum > startNum
                        ? `${fmtSec(startNum)} – ${fmtSec(endNum)} (${Math.round(endNum - startNum)}s)`
                        : '时间范围无效';
                    const tagBadges = getUniqueTagBadges(row.tags, row.labelCn);
                    const displaySummary = getDisplaySummary(row, tagBadges);
                    return (
                      <div
                        key={row.id}
                        className={cn(
                          'rounded-xl border p-3 transition-colors',
                          row.checked
                            ? 'border-[#e5484d]/40 bg-[#141722]'
                            : 'border-white/8 bg-[#090b10] opacity-70',
                        )}
                        data-testid={`preview-clip-${row.id}`}
                      >
                        <div className="flex flex-wrap items-center justify-between gap-2">
                          <label className="check">
                            <input
                              type="checkbox"
                              checked={row.checked}
                              aria-label={`选择片段 ${row.labelCn}`}
                              onChange={() => toggleRow(row.id)}
                            />
                            <span className="pill gold">{row.labelCn}</span>
                            <span className="pill neutral">评分 {row.score}</span>
                            {row.camera?.mode === 'player_view' && (
                              <span
                                className="pill info"
                                data-testid={`preview-camera-${row.id}`}
                                title={cameraReasonCN(row.camera.reason, row.camera.mode)}
                              >
                                第一视角
                              </span>
                            )}
                            <span className="mono text-xs text-white/75">{durText}</span>
                          </label>

                          <div className="flex items-center gap-2">
                            <label className="mb-0 inline-flex items-center gap-1.5 text-[11px] text-white/60">
                              <span>开始(MM:SS)</span>
                              <input
                                type="text"
                                inputMode="numeric"
                                placeholder="MM:SS"
                                aria-label={`${row.id} 开始时间`}
                                value={row.startSec}
                                onChange={(e) => updateRowSec(row.id, 'startSec', e.target.value)}
                                className="mono !w-24 !py-1 !px-2 text-xs dm-tnum"
                              />
                            </label>
                            <label className="mb-0 inline-flex items-center gap-1.5 text-[11px] text-white/60">
                              <span>结束(MM:SS)</span>
                              <input
                                type="text"
                                inputMode="numeric"
                                placeholder="MM:SS"
                                aria-label={`${row.id} 结束时间`}
                                value={row.endSec}
                                onChange={(e) => updateRowSec(row.id, 'endSec', e.target.value)}
                                className="mono !w-24 !py-1 !px-2 text-xs dm-tnum"
                              />
                            </label>
                          </div>
                        </div>

                        {displaySummary && (
                          <div
                            className="preview-clip-summary mt-2.5"
                            data-testid={`preview-clip-summary-${row.id}`}
                          >
                            {displaySummary}
                          </div>
                        )}

                        {tagBadges.length > 0 && (
                          <div
                            className="mt-2 flex flex-wrap items-center gap-1.5"
                            data-testid={`preview-clip-tags-${row.id}`}
                          >
                            {tagBadges.map((tag) => (
                              <span
                                key={`${row.id}-tag-${tag.label}`}
                                data-tag={tag.key}
                                className={tagBadgeClass(tag.key)}
                              >
                                {tag.label}
                              </span>
                            ))}
                          </div>
                        )}

                        {row.keyEvents && row.keyEvents.length > 0 && (
                          <div className="mt-2 flex flex-wrap items-center gap-1.5 text-[11px] text-white/55">
                            <span>关键时刻：</span>
                            {row.keyEvents.slice(0, 5).map((ev, idx) => {
                              const isClimax = ev.role === 'climax';
                              return (
                                <span
                                  key={`${row.id}-ev-${idx}`}
                                  data-role={ev.role || undefined}
                                  className={cn('preview-event-chip', isClimax && 'climax')}
                                >
                                  <span className="mono">{fmtSec(ev.sec)}</span>{' '}
                                  <span>{formatKeyEventCN(ev)}</span>
                                </span>
                              );
                            })}
                          </div>
                        )}
                      </div>
                    );
                  })}
                </div>
              </>
            )}

            {validationError && (
              <div className="err mt-2" role="alert">
                {validationError}
              </div>
            )}

            {submitError && (
              <div
                className="mt-3 flex flex-wrap items-center justify-between gap-2.5 rounded-xl border border-[#ef5350]/45 bg-[#2a1216]/90 px-3.5 py-2.5 text-xs text-[#ffb3b1]"
                role="alert"
                data-testid="preview-submit-error"
              >
                <span className="inline-flex items-center gap-1.5">
                  <AlertTriangle className="h-3.5 w-3.5 shrink-0 text-[#ff8a87]" />
                  <span>{submitError.message}</span>
                </span>
                <div className="flex shrink-0 items-center gap-2">
                  {(submitError.code === 'INSUFFICIENT_CREDITS' ||
                    submitError.code === 'SUBSCRIPTION_REQUIRED') &&
                    (() => {
                      const billingHref = buildBillingHref({
                        from: 'studio',
                        need: submitError.needCredits,
                      });
                      return inRouter ? (
                        <Link to={billingHref} className="btn gold sm" onClick={onClose}>
                          去充值 / 开通会员
                        </Link>
                      ) : (
                        <a href={billingHref} className="btn gold sm" onClick={onClose}>
                          去充值 / 开通会员
                        </a>
                      );
                    })()}
                  {(submitError.code === 'FEATURE_REQUIRES_LOGIN' ||
                    submitError.code === 'GUEST_QUOTA_EXCEEDED') && (
                    <button
                      type="button"
                      className="dm-btn sm"
                      onClick={() => onOpenLogin?.()}
                    >
                      立即登录
                    </button>
                  )}
                </div>
              </div>
            )}

            <div className="modal-foot">
              <div className="flex flex-col gap-0.5 text-left">
                <span className="text-[11px] font-semibold text-white/80" data-testid="preview-mode-summary">
                  {modeSummary || (dualExport ? '当前模式：双模板联剪' : '当前模式：单模板出片')}
                </span>
                <span className="hint">从预览勾选片段免收自定义剪辑附加费</span>
              </div>
              <div className="flex gap-2">
                <button
                  type="button"
                  className="dm-btn secondary sm"
                  disabled={submitting}
                  onClick={onClose}
                >
                  取消
                </button>
                <button
                  type="button"
                  className="dm-btn sm"
                  disabled={submitting || rows.length === 0 || selectedCount === 0}
                  onClick={() => void handleSubmit()}
                >
                  {submitting
                    ? '提交中…'
                    : dualExport
                      ? `按所选片段双出生成 (${selectedCount}段)`
                      : `按所选片段出片 (${selectedCount}段)`}
                </button>
              </div>
            </div>
          </>
        )}
      </div>
    </div>
  );
}

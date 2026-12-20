import { useEffect, useMemo, useState } from 'react';
import type { CustomClipReq, PreviewClip, PreviewResponse } from '../types/api';
import { clipLabelCN, fmtSec, heroShort } from '../utils/format';

interface EditablePreviewClip {
  id: string;
  type: string;
  label: string;
  labelCn: string;
  score: number;
  checked: boolean;
  startSec: string;
  endSec: string;
  keyEvents: PreviewClip['key_events'];
}

interface HighlightPreviewModalProps {
  open: boolean;
  matchId: number;
  steam32Id: number;
  preview: PreviewResponse | null;
  loading: boolean;
  error: string;
  dualExport: boolean;
  submitting: boolean;
  onClose: () => void;
  onRefresh: () => void;
  onSubmitSelected: (clips: CustomClipReq[]) => Promise<void>;
  onManualFallback?: () => void;
}

function round1(v: number): string {
  if (!Number.isFinite(v)) return '0';
  return String(Math.max(0, Math.round(v * 10) / 10));
}

export function HighlightPreviewModal({
  open,
  matchId,
  steam32Id,
  preview,
  loading,
  error,
  dualExport,
  submitting,
  onClose,
  onRefresh,
  onSubmitSelected,
  onManualFallback,
}: HighlightPreviewModalProps) {
  const [rows, setRows] = useState<EditablePreviewClip[]>([]);
  const [validationError, setValidationError] = useState('');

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
        labelCn: clip.label_cn || clipLabelCN(clip.type, clip.label),
        score: clip.score,
        checked: true,
        startSec: round1(clip.start_sec),
        endSec: round1(clip.end_sec),
        keyEvents: clip.key_events || [],
      })),
    );
    setValidationError('');
  }, [preview]);

  const selectedCount = useMemo(() => rows.filter((r) => r.checked).length, [rows]);

  if (!open) return null;

  const toggleRow = (id: string) => {
    setRows((prev) => prev.map((r) => (r.id === id ? { ...r, checked: !r.checked } : r)));
    setValidationError('');
  };

  const toggleAll = (checked: boolean) => {
    setRows((prev) => prev.map((r) => ({ ...r, checked })));
    setValidationError('');
  };

  const updateRowSec = (id: string, field: 'startSec' | 'endSec', value: string) => {
    setRows((prev) => prev.map((r) => (r.id === id ? { ...r, [field]: value } : r)));
    setValidationError('');
  };

  const handleSubmit = async () => {
    const selected = rows.filter((r) => r.checked);
    if (selected.length === 0) {
      setValidationError('请至少勾选 1 段高光片段。');
      return;
    }

    const maxEnd =
      preview && preview.match_duration_sec > 0 ? preview.match_duration_sec + 30 : Number.POSITIVE_INFINITY;
    const customClips: CustomClipReq[] = [];
    for (let i = 0; i < selected.length; i++) {
      const r = selected[i];
      const start = Number(r.startSec);
      const end = Number(r.endSec);
      if (!Number.isFinite(start) || !Number.isFinite(end) || start < 0 || end <= start) {
        setValidationError(`片段「${r.labelCn}」的开始/结束秒数无效，结束时间必须大于开始时间。`);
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
      customClips.push({
        start_sec: Math.round(start * 100) / 100,
        end_sec: Math.round(end * 100) / 100,
        label: r.label || r.labelCn,
      });
    }

    setValidationError('');
    await onSubmitSelected(customClips);
  };

  const heroTitle = preview ? preview.hero_cn || heroShort(preview.hero_name) || '未知英雄' : '';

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
          <h2>
            高光预览与选片 · 比赛 #{matchId}
          </h2>
          <button
            type="button"
            className="modal-close"
            aria-label="关闭高光预览弹窗"
            disabled={submitting}
            onClick={onClose}
          >
            ×
          </button>
        </div>

        {loading && (
          <div className="preview-loading" data-testid="preview-loading">
            正在拉取并解析本局回放（0 积分免费预览，不扣配额、不触发 GPU 录制）…
          </div>
        )}

        {!loading && error && (
          <div className="notice error" role="alert">
            <span>预览解析失败：{error}</span>
            <button type="button" className="secondary sm" onClick={onRefresh}>
              重试解析
            </button>
          </div>
        )}

        {!loading && preview && (
          <>
            <div className="preview-summary" data-testid="preview-summary">
              <div className="preview-summary-main">
                <strong className="preview-hero">{heroTitle}</strong>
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
                className="secondary sm"
                disabled={loading || submitting}
                onClick={onRefresh}
              >
                重新解析
              </button>
            </div>

            {rows.length === 0 ? (
              <div className="preview-empty" data-testid="preview-empty">
                <p>未自动识别到高光，可展开手动添加片段。</p>
                {onManualFallback && (
                  <button
                    type="button"
                    className="secondary sm"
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
                <div className="preview-toolbar">
                  <span className="hint">
                    已选 <strong>{selectedCount}</strong> / {rows.length} 段（可勾选并微调起止秒数，Steam32: {steam32Id}）
                  </span>
                  <div style={{ display: 'flex', gap: 6 }}>
                    <button
                      type="button"
                      className="secondary sm"
                      onClick={() => toggleAll(true)}
                    >
                      全选
                    </button>
                    <button
                      type="button"
                      className="secondary sm"
                      onClick={() => toggleAll(false)}
                    >
                      全不选
                    </button>
                  </div>
                </div>

                <div className="preview-clip-list">
                  {rows.map((row) => {
                    const startNum = Number(row.startSec);
                    const endNum = Number(row.endSec);
                    const durText =
                      Number.isFinite(startNum) && Number.isFinite(endNum) && endNum > startNum
                        ? `${fmtSec(startNum)} – ${fmtSec(endNum)} (${Math.round(endNum - startNum)}s)`
                        : '时间范围无效';
                    return (
                      <div
                        key={row.id}
                        className={`preview-clip-item${row.checked ? ' selected' : ''}`}
                        data-testid={`preview-clip-${row.id}`}
                      >
                        <div className="preview-clip-top">
                          <label className="check">
                            <input
                              type="checkbox"
                              checked={row.checked}
                              aria-label={`选择片段 ${row.labelCn}`}
                              onChange={() => toggleRow(row.id)}
                            />
                            <span className="pill gold">{row.labelCn}</span>
                            <span className="pill neutral">评分 {row.score}</span>
                            <span className="preview-clip-dur mono">{durText}</span>
                          </label>
                        </div>

                        <div className="preview-clip-inputs">
                          <label className="preview-sec-field">
                            <span>开始(秒)</span>
                            <input
                              type="number"
                              min={0}
                              step="0.5"
                              aria-label={`${row.id} 开始秒数`}
                              value={row.startSec}
                              onChange={(e) => updateRowSec(row.id, 'startSec', e.target.value)}
                            />
                          </label>
                          <label className="preview-sec-field">
                            <span>结束(秒)</span>
                            <input
                              type="number"
                              min={1}
                              step="0.5"
                              aria-label={`${row.id} 结束秒数`}
                              value={row.endSec}
                              onChange={(e) => updateRowSec(row.id, 'endSec', e.target.value)}
                            />
                          </label>
                        </div>

                        {row.keyEvents && row.keyEvents.length > 0 && (
                          <div className="preview-key-events">
                            关键时刻：
                            {row.keyEvents.slice(0, 5).map((ev, idx) => (
                              <span key={`${row.id}-ev-${idx}`} className="preview-event-chip">
                                {fmtSec(ev.sec)} {ev.type}
                              </span>
                            ))}
                          </div>
                        )}
                      </div>
                    );
                  })}
                </div>
              </>
            )}

            {validationError && (
              <div className="err" role="alert">
                {validationError}
              </div>
            )}

            <div className="modal-foot">
              <span className="hint">从预览勾选片段免收自定义剪辑附加费</span>
              <div style={{ display: 'flex', gap: 8 }}>
                <button
                  type="button"
                  className="secondary sm"
                  disabled={submitting}
                  onClick={onClose}
                >
                  取消
                </button>
                <button
                  type="button"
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

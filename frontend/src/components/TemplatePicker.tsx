import { useState } from 'react';
import type { Template } from '../types/api';
import { isSafeURL } from '../utils/format';

interface TemplatePickerProps {
  templates: Template[];
  selectedId: string;
  premiumTemplateIds: string[];
  onSelect: (templateId: string) => void;
}

export function TemplatePicker({
  templates,
  selectedId,
  premiumTemplateIds,
  onSelect,
}: TemplatePickerProps) {
  const [previewTemplate, setPreviewTemplate] = useState<Template | null>(null);
  const premiumSet = new Set(premiumTemplateIds);

  if (templates.length === 0) return null;

  return (
    <section className="card" aria-label="模板样片速览">
      <div className="card-title">
        <span>模板画廊与样片预览</span>
        <span className="hint">点击样片实时预览成片效果 · 同一母带可秒级换模板重剪</span>
      </div>

      <div className="samples-grid">
        {templates.map((tpl) => {
          const isSelected = tpl.id === selectedId;
          const isPremium = premiumSet.has(tpl.id);
          const canPlay = Boolean(tpl.has_sample && isSafeURL(tpl.sample_url));

          return (
            <div
              key={tpl.id}
              className={`sample-card${isSelected ? ' active' : ''}`}
              data-template-id={tpl.id}
            >
              <div
                className="sample-thumb"
                onClick={() => {
                  if (canPlay) setPreviewTemplate(tpl);
                  else onSelect(tpl.id);
                }}
              >
                {tpl.poster_url && isSafeURL(tpl.poster_url) ? (
                  <img src={tpl.poster_url} alt={`${tpl.name} 样片封面`} loading="lazy" />
                ) : (
                  <div className="sample-thumb-placeholder">
                    <div>{tpl.width}×{tpl.height} @ {tpl.fps}fps</div>
                  </div>
                )}
                <span className="sample-aspect-pill">{tpl.aspect}</span>
                {isPremium && <span className="sample-premium-pill">高级模板</span>}
                {canPlay && <span className="sample-play-badge">▶</span>}
              </div>

              <div className="sample-body">
                <div className="sample-title">
                  <span>{tpl.name || tpl.id}</span>
                  {tpl.is_default && <span className="pill info">默认</span>}
                </div>
                <div className="sample-desc">
                  {tpl.description || `${tpl.width}×${tpl.height} @ ${tpl.fps}fps`}
                </div>
                <div className="sample-actions">
                  {canPlay && (
                    <button
                      type="button"
                      className="sm"
                      onClick={() => setPreviewTemplate(tpl)}
                    >
                      播放样片
                    </button>
                  )}
                  <button
                    type="button"
                    className={isSelected ? 'sm' : 'secondary sm'}
                    onClick={() => onSelect(tpl.id)}
                  >
                    {isSelected ? '当前已选 ✓' : '选用此模板'}
                  </button>
                </div>
              </div>
            </div>
          );
        })}
      </div>

      {previewTemplate && previewTemplate.sample_url && isSafeURL(previewTemplate.sample_url) && (
        <div className="sample-player-wrap">
          <div className="sample-player-head">
            <span className="sample-player-title">
              样片预览：{previewTemplate.name}（{previewTemplate.aspect}）
            </span>
            <div className="sample-player-actions">
              <button
                type="button"
                className="sm"
                onClick={() => onSelect(previewTemplate.id)}
              >
                {previewTemplate.id === selectedId ? '当前已选 ✓' : '使用此模板'}
              </button>
              <button
                type="button"
                className="secondary sm"
                onClick={() => setPreviewTemplate(null)}
              >
                收起预览
              </button>
            </div>
          </div>
          <video
            key={previewTemplate.sample_url}
            src={previewTemplate.sample_url}
            poster={
              previewTemplate.poster_url && isSafeURL(previewTemplate.poster_url)
                ? previewTemplate.poster_url
                : undefined
            }
            controls
            playsInline
            preload="metadata"
          />
        </div>
      )}
    </section>
  );
}

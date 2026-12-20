import { useEffect, useState } from 'react';
import { Link } from 'react-router-dom';
import { buildCoverURL, buildJianYingDraftURL, getPublishKit } from '../api/creator';
import type { Job, PublishKitResponse, PublishPlatformKey } from '../types/api';
import { copyText, isSafeURL } from '../utils/format';

interface PublishKitModalProps {
  open: boolean;
  job: Job | null;
  onClose: () => void;
  onNotify?: (msg: string, kind?: '' | 'ok' | 'error') => void;
}

const PLATFORM_TABS: Array<{ key: PublishPlatformKey; label: string }> = [
  { key: 'douyin', label: '抖音' },
  { key: 'bilibili', label: 'B站' },
  { key: 'wechat', label: '微信视频号 / 群聊' },
];

export function PublishKitModal({ open, job, onClose, onNotify }: PublishKitModalProps) {
  const [kit, setKit] = useState<PublishKitResponse | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');
  const [activePlatform, setActivePlatform] = useState<PublishPlatformKey>('douyin');
  const [draftMode, setDraftMode] = useState<'full' | 'meta'>('full');
  const [coverFallback, setCoverFallback] = useState(false);
  const [copiedKey, setCopiedKey] = useState('');

  useEffect(() => {
    if (!open || !job) return;
    let cancelled = false;
    setLoading(true);
    setError('');
    setKit(null);
    setCoverFallback(false);
    setCopiedKey('');

    getPublishKit(job.job_id, job.share_token)
      .then((res) => {
        if (!cancelled) {
          setKit(res);
        }
      })
      .catch((e) => {
        if (!cancelled) {
          setError(e instanceof Error ? e.message : '加载发布套件失败');
        }
      })
      .finally(() => {
        if (!cancelled) {
          setLoading(false);
        }
      });

    return () => {
      cancelled = true;
    };
  }, [open, job]);

  if (!open || !job) return null;

  const rawCoverUrl = kit?.cover_url || job.cover_url || buildCoverURL(job.job_id, job.share_token);
  const rawPosterUrl = kit?.poster_url || job.poster_url || '';
  const primaryCover = isSafeURL(rawCoverUrl) ? rawCoverUrl : '';
  const fallbackPoster = isSafeURL(rawPosterUrl) ? rawPosterUrl : '';
  const activeCoverUrl = !coverFallback && primaryCover ? primaryCover : fallbackPoster || primaryCover;

  const activeCopy = kit?.platforms?.[activePlatform];
  const draftUrl = buildJianYingDraftURL(job.job_id, draftMode, kit?.jianying_draft_url);

  const handleCopy = async (key: string, label: string, text: string) => {
    if (!text) return;
    const ok = await copyText(text);
    if (ok) {
      setCopiedKey(key);
      onNotify?.(`已复制${label}`, 'ok');
      window.setTimeout(() => {
        setCopiedKey((prev) => (prev === key ? '' : prev));
      }, 2000);
    } else {
      onNotify?.(`复制${label}失败，请手动选中复制`, 'error');
    }
  };

  return (
    <div
      className="modal-backdrop"
      role="dialog"
      aria-modal="true"
      aria-label="创作者发布套件与剪映草稿"
      data-testid="publish-kit-modal"
      onClick={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div className="modal modal-wide">
        <div className="modal-head">
          <h2>创作者发布套件 · {job.job_id}</h2>
          <button
            type="button"
            className="modal-close"
            aria-label="关闭发布套件弹窗"
            onClick={onClose}
          >
            ×
          </button>
        </div>

        {loading && <div className="preview-loading">正在生成三端爆款文案与封面预览…</div>}

        {!loading && error && (
          <div className="notice error" role="alert">
            <span>加载发布套件失败：{error}</span>
          </div>
        )}

        {!loading && kit && (
          <div className="kit-layout">
            {/* 1. 自动电竞封面区 */}
            <section className="kit-section">
              <div className="kit-section-head">
                <div>
                  <strong>自动电竞高对比封面</strong>
                  <div className="hint">
                    {kit.hero_cn} · KDA {kit.kda}
                    {kit.top_highlight_cn ? ` · 主高光：${kit.top_highlight_cn}` : ''}
                  </div>
                </div>
                {activeCoverUrl && (
                  <a
                    className="btn secondary sm"
                    href={activeCoverUrl}
                    download={`${job.job_id}-cover.jpg`}
                  >
                    下载封面 JPG
                  </a>
                )}
              </div>

              {activeCoverUrl && (
                <div className="kit-cover-frame">
                  <img
                    src={activeCoverUrl}
                    alt={`${kit.hero_cn || '高光'}封面预览`}
                    onError={() => {
                      if (!coverFallback && fallbackPoster && fallbackPoster !== activeCoverUrl) {
                        setCoverFallback(true);
                      }
                    }}
                  />
                </div>
              )}
            </section>

            {/* 2. 三端爆款文案区 */}
            <section className="kit-section">
              <div className="kit-section-head">
                <strong>三端爆款发布文案</strong>
                <div className="modal-tabs" role="tablist" aria-label="发布平台切换" style={{ marginBottom: 0 }}>
                  {PLATFORM_TABS.map((tab) => (
                    <button
                      key={tab.key}
                      type="button"
                      role="tab"
                      aria-selected={activePlatform === tab.key}
                      className={`filter-tab${activePlatform === tab.key ? ' active' : ''}`}
                      onClick={() => setActivePlatform(tab.key)}
                    >
                      {tab.label}
                    </button>
                  ))}
                </div>
              </div>

              {activeCopy && (
                <div className="kit-copy-box" data-testid={`kit-copy-${activePlatform}`}>
                  <div className="kit-copy-field">
                    <div className="kit-copy-field-head">
                      <span className="kit-copy-label">标题</span>
                      <button
                        type="button"
                        className="secondary sm"
                        onClick={() =>
                          void handleCopy(`${activePlatform}-title`, `${activeCopy.platform_name}标题`, activeCopy.title)
                        }
                      >
                        {copiedKey === `${activePlatform}-title` ? '已复制 ✓' : '复制标题'}
                      </button>
                    </div>
                    <div className="kit-copy-title">{activeCopy.title}</div>
                  </div>

                  <div className="kit-copy-field">
                    <div className="kit-copy-field-head">
                      <span className="kit-copy-label">正文 / 章节简介</span>
                      <button
                        type="button"
                        className="secondary sm"
                        onClick={() =>
                          void handleCopy(
                            `${activePlatform}-desc`,
                            `${activeCopy.platform_name}正文`,
                            activeCopy.description,
                          )
                        }
                      >
                        {copiedKey === `${activePlatform}-desc` ? '已复制 ✓' : '复制正文'}
                      </button>
                    </div>
                    <pre className="kit-copy-desc">{activeCopy.description}</pre>
                  </div>

                  {Array.isArray(activeCopy.hashtags) && activeCopy.hashtags.length > 0 && (
                    <div className="kit-copy-field">
                      <div className="kit-copy-field-head">
                        <span className="kit-copy-label">话题标签</span>
                        <button
                          type="button"
                          className="secondary sm"
                          onClick={() =>
                            void handleCopy(
                              `${activePlatform}-tags`,
                              `${activeCopy.platform_name}标签`,
                              activeCopy.hashtags.join(' '),
                            )
                          }
                        >
                          {copiedKey === `${activePlatform}-tags` ? '已复制 ✓' : '复制标签'}
                        </button>
                      </div>
                      <div className="kit-hashtags">
                        {activeCopy.hashtags.map((tag) => (
                          <span key={tag} className="pill info">
                            {tag}
                          </span>
                        ))}
                      </div>
                    </div>
                  )}

                  <div style={{ display: 'flex', justifyContent: 'flex-end', marginTop: 8 }}>
                    <button
                      type="button"
                      className="sm"
                      onClick={() =>
                        void handleCopy(
                          `${activePlatform}-full`,
                          `${activeCopy.platform_name}整套文案`,
                          activeCopy.full_text ||
                            [activeCopy.title, activeCopy.description, activeCopy.hashtags?.join(' ')]
                              .filter(Boolean)
                              .join('\n\n'),
                        )
                      }
                    >
                      {copiedKey === `${activePlatform}-full` ? '已复制整套文案 ✓' : '一键复制整套文案'}
                    </button>
                  </div>
                </div>
              )}
            </section>

            {/* 3. 剪映专业版草稿导出区 */}
            <section className="kit-section kit-jianying" data-testid="kit-jianying-section">
              <div className="kit-section-head">
                <div>
                  <strong>剪映专业版草稿导出（.zip）</strong>
                  <div className="hint">
                    解压至剪映专业版「JianyingPro Drafts」目录即可打开多轨时间轴二次精剪。
                  </div>
                </div>
                {!kit.jianying_eligible && (
                  <span className="pill gold" data-testid="jianying-vip-badge">
                    创作者月卡 / 季卡专属
                  </span>
                )}
              </div>

              <div className="kit-jianying-controls">
                <div className="kit-mode-group" role="radiogroup" aria-label="剪映草稿打包模式">
                  <label className="check">
                    <input
                      type="radio"
                      name="jianying-mode"
                      value="full"
                      checked={draftMode === 'full'}
                      onChange={() => setDraftMode('full')}
                    />
                    <span>完整草稿包（含干净母带）</span>
                  </label>
                  <label className="check">
                    <input
                      type="radio"
                      name="jianying-mode"
                      value="meta"
                      checked={draftMode === 'meta'}
                      onChange={() => setDraftMode('meta')}
                    />
                    <span>仅工程时间轴（轻量）</span>
                  </label>
                </div>

                {kit.jianying_eligible ? (
                  <a
                    className="btn sm"
                    href={draftUrl}
                    download={`dotamoment-${job.job_id}-jianying.zip`}
                    data-testid="jianying-download-link"
                  >
                    导出剪映草稿 .zip
                  </a>
                ) : (
                  <div className="kit-upgrade-cta" data-testid="jianying-upgrade-cta">
                    <span className="hint">开通创作者月卡/季卡即可导出剪映多轨草稿包</span>
                    <Link to="/billing" className="btn gold sm" onClick={onClose}>
                      去开通月卡
                    </Link>
                  </div>
                )}
              </div>
            </section>
          </div>
        )}
      </div>
    </div>
  );
}

import { Check, Copy, Crown, Download, Film, Sparkles, X } from 'lucide-react';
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
        if (!cancelled) setKit(res);
      })
      .catch((e) => {
        if (!cancelled) setError(e instanceof Error ? e.message : '加载发布套件失败');
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });

    return () => {
      cancelled = true;
    };
  }, [open, job]);

  if (!open || !job) return null;

  const rawCoverUrl =
    kit?.cover_url || job.cover_url || buildCoverURL(job.job_id, job.share_token);
  const rawPosterUrl = kit?.poster_url || job.poster_url || '';
  const primaryCover = isSafeURL(rawCoverUrl) ? rawCoverUrl : '';
  const fallbackPoster = isSafeURL(rawPosterUrl) ? rawPosterUrl : '';
  const activeCoverUrl =
    !coverFallback && primaryCover ? primaryCover : fallbackPoster || primaryCover;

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
          <div className="flex items-center gap-2">
            <Sparkles className="h-4 w-4 text-[#f0b849]" />
            <h2>创作者发布套件 · {job.job_id}</h2>
          </div>
          <button
            type="button"
            className="modal-close"
            aria-label="关闭发布套件弹窗"
            onClick={onClose}
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        {loading && (
          <div className="rounded-xl border border-white/10 bg-[#08090e] p-6 text-center text-sm text-white/70">
            正在生成三端爆款文案与封面预览…
          </div>
        )}

        {!loading && error && (
          <div className="notice error" role="alert">
            <span>加载发布套件失败：{error}</span>
          </div>
        )}

        {!loading && kit && (
          <div className="space-y-4">
            {/* 双栏布局：左封面 + 右文案 */}
            <div className="grid grid-cols-1 gap-4 md:grid-cols-[0.9fr_1.1fr]">
              {/* 1. 自动电竞封面区 */}
              <section className="flex flex-col rounded-xl border border-white/10 bg-[#08090e] p-4">
                <div className="mb-3 flex items-start justify-between gap-2">
                  <div>
                    <div className="text-sm font-bold text-white">自动电竞高对比封面</div>
                    <div className="mt-0.5 text-xs text-white/55">
                      {kit.hero_cn} · KDA {kit.kda}
                      {kit.top_highlight_cn ? ` · ${kit.top_highlight_cn}` : ''}
                    </div>
                  </div>
                  {activeCoverUrl && (
                    <a
                      className="btn secondary sm"
                      href={activeCoverUrl}
                      download={`${job.job_id}-cover.jpg`}
                    >
                      <Download className="h-3.5 w-3.5" />
                      下载封面 JPG
                    </a>
                  )}
                </div>

                {activeCoverUrl && (
                  <div className="flex flex-1 items-center justify-center overflow-hidden rounded-lg border border-white/10 bg-black">
                    <img
                      src={activeCoverUrl}
                      alt={`${kit.hero_cn || '高光'}封面预览`}
                      onError={() => {
                        if (!coverFallback && fallbackPoster && fallbackPoster !== activeCoverUrl) {
                          setCoverFallback(true);
                        }
                      }}
                      className="max-h-[300px] w-full object-contain"
                    />
                  </div>
                )}
              </section>

              {/* 2. 三端爆款文案区 */}
              <section className="flex flex-col rounded-xl border border-white/10 bg-[#08090e] p-4">
                <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
                  <strong className="text-sm text-white">三端爆款发布文案</strong>
                  <div
                    className="inline-flex gap-1 rounded-lg border border-white/10 bg-[#11141e] p-1"
                    role="tablist"
                    aria-label="发布平台切换"
                  >
                    {PLATFORM_TABS.map((tab) => (
                      <button
                        key={tab.key}
                        type="button"
                        role="tab"
                        aria-selected={activePlatform === tab.key}
                        className={`filter-tab !py-1 !px-2.5${activePlatform === tab.key ? ' active' : ''}`}
                        onClick={() => setActivePlatform(tab.key)}
                      >
                        {tab.label}
                      </button>
                    ))}
                  </div>
                </div>

                {activeCopy && (
                  <div className="space-y-3" data-testid={`kit-copy-${activePlatform}`}>
                    <div>
                      <div className="mb-1 flex items-center justify-between">
                        <span className="text-[11px] font-semibold text-white/55">标题</span>
                        <button
                          type="button"
                          className="dm-btn secondary sm !py-1 !px-2 text-[11px]"
                          onClick={() =>
                            void handleCopy(
                              `${activePlatform}-title`,
                              `${activeCopy.platform_name}标题`,
                              activeCopy.title,
                            )
                          }
                        >
                          {copiedKey === `${activePlatform}-title` ? '已复制 ✓' : '复制标题'}
                        </button>
                      </div>
                      <div className="rounded-lg border border-white/8 bg-[#12151f] px-3 py-2 text-xs font-bold text-white">
                        {activeCopy.title}
                      </div>
                    </div>

                    <div>
                      <div className="mb-1 flex items-center justify-between">
                        <span className="text-[11px] font-semibold text-white/55">
                          正文 / 章节简介
                        </span>
                        <button
                          type="button"
                          className="dm-btn secondary sm !py-1 !px-2 text-[11px]"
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
                      <pre className="m-0 max-h-[120px] overflow-y-auto whitespace-pre-wrap rounded-lg border border-white/8 bg-[#12151f] px-3 py-2 font-sans text-xs leading-relaxed text-white/80">
                        {activeCopy.description}
                      </pre>
                    </div>

                    {Array.isArray(activeCopy.hashtags) && activeCopy.hashtags.length > 0 && (
                      <div>
                        <div className="mb-1 flex items-center justify-between">
                          <span className="text-[11px] font-semibold text-white/55">话题标签</span>
                          <button
                            type="button"
                            className="dm-btn secondary sm !py-1 !px-2 text-[11px]"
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
                        <div className="flex flex-wrap gap-1.5">
                          {activeCopy.hashtags.map((tag) => (
                            <span key={tag} className="pill info">
                              {tag}
                            </span>
                          ))}
                        </div>
                      </div>
                    )}

                    <div className="flex justify-end pt-1">
                      <button
                        type="button"
                        className="dm-btn sm"
                        onClick={() =>
                          void handleCopy(
                            `${activePlatform}-full`,
                            `${activeCopy.platform_name}整套文案`,
                            activeCopy.full_text ||
                              [
                                activeCopy.title,
                                activeCopy.description,
                                activeCopy.hashtags?.join(' '),
                              ]
                                .filter(Boolean)
                                .join('\n\n'),
                          )
                        }
                      >
                        {copiedKey === `${activePlatform}-full` ? (
                          <Check className="h-3.5 w-3.5" />
                        ) : (
                          <Copy className="h-3.5 w-3.5" />
                        )}
                        {copiedKey === `${activePlatform}-full`
                          ? '已复制整套文案 ✓'
                          : '一键复制整套文案'}
                      </button>
                    </div>
                  </div>
                )}
              </section>
            </div>

            {/* 3. 剪映专业版草稿导出区 */}
            <section
              className="rounded-xl border border-[#f0b849]/30 bg-gradient-to-r from-[#1e180d]/85 to-[#0b0d13] p-4"
              data-testid="kit-jianying-section"
            >
              <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
                <div className="flex items-center gap-2">
                  <Film className="h-4 w-4 text-[#f0b849]" />
                  <div>
                    <strong className="text-sm text-white">剪映专业版草稿导出（.zip）</strong>
                    <div className="text-xs text-white/55">
                      解压至剪映专业版「JianyingPro Drafts」目录即可打开多轨时间轴二次精剪。
                    </div>
                  </div>
                </div>
                {!kit.jianying_eligible && (
                  <span className="pill gold" data-testid="jianying-vip-badge">
                    <Crown className="h-3 w-3" />
                    创作者月卡 / 季卡专属
                  </span>
                )}
              </div>

              <div className="flex flex-wrap items-center justify-between gap-3">
                <div
                  className="flex flex-wrap items-center gap-4"
                  role="radiogroup"
                  aria-label="剪映草稿打包模式"
                >
                  <label className="check text-xs">
                    <input
                      type="radio"
                      name="jianying-mode"
                      value="full"
                      checked={draftMode === 'full'}
                      onChange={() => setDraftMode('full')}
                    />
                    <span>完整草稿包（含干净母带）</span>
                  </label>
                  <label className="check text-xs">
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
                    className="btn gold sm"
                    href={draftUrl}
                    download={`dotamoment-${job.job_id}-jianying.zip`}
                    data-testid="jianying-download-link"
                  >
                    <Download className="h-3.5 w-3.5" />
                    导出剪映草稿 .zip
                  </a>
                ) : (
                  <div className="flex flex-wrap items-center gap-2.5" data-testid="jianying-upgrade-cta">
                    <span className="text-xs text-white/60">
                      开通创作者月卡/季卡即可导出剪映多轨草稿包
                    </span>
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

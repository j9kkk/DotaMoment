import {
  AlertTriangle,
  Check,
  Copy,
  Crown,
  Download,
  Film,
  FolderOpen,
  Loader2,
  RefreshCw,
  Share2,
  Sparkles,
  X,
} from 'lucide-react';
import { useCallback, useEffect, useState } from 'react';
import { Link, useInRouterContext } from 'react-router-dom';
import { buildCoverURL, buildJianYingDraftURL, getPublishKit } from '../api/creator';
import { useOptionalAuth } from '../context/AuthContext';
import type { Job, PublishKitResponse, PublishPlatformKey } from '../types/api';
import { copyText, isSafeURL, makeShareURL } from '../utils/format';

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

function resolveShareLinkWithRef(
  kitShareUrl: string | undefined,
  job: Job,
  refCode?: string,
): string {
  const cleanRef = String(refCode || '').trim();
  const raw = String(kitShareUrl || '').trim();
  if (raw && isSafeURL(raw)) {
    try {
      const full = new URL(raw, window.location.origin);
      if (cleanRef && !full.searchParams.get('ref')) {
        full.searchParams.set('ref', cleanRef);
      }
      return full.toString();
    } catch {
      return raw;
    }
  }
  return makeShareURL(job.job_id, job.share_token, cleanRef || undefined);
}

function parseDownloadFilename(contentDisposition: string | null, fallback: string): string {
  if (!contentDisposition) return fallback;
  const utf8Match = contentDisposition.match(/filename\*=UTF-8''([^;]+)/i);
  if (utf8Match?.[1]) {
    try {
      return decodeURIComponent(utf8Match[1].trim());
    } catch {
      // fall through
    }
  }
  const plainMatch = contentDisposition.match(/filename="?([^";]+)"?/i);
  if (plainMatch?.[1]) {
    return plainMatch[1].trim();
  }
  return fallback;
}

export function PublishKitModal({ open, job, onClose, onNotify }: PublishKitModalProps) {
  const authCtx = useOptionalAuth();
  const inRouter = useInRouterContext();
  const [kit, setKit] = useState<PublishKitResponse | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');
  const [reloadTick, setReloadTick] = useState(0);
  const [activePlatform, setActivePlatform] = useState<PublishPlatformKey>('douyin');
  const [draftMode, setDraftMode] = useState<'full' | 'meta'>('full');
  const [downloadingDraft, setDownloadingDraft] = useState(false);
  const [draftError, setDraftError] = useState('');
  const [coverFallback, setCoverFallback] = useState(false);
  const [copiedKey, setCopiedKey] = useState('');

  useEffect(() => {
    if (!open || !job) return;
    let cancelled = false;
    setLoading(true);
    setError('');
    setDraftError('');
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
  }, [open, job, reloadTick]);

  useEffect(() => {
    if (!open) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape' && !downloadingDraft) {
        onClose();
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [open, downloadingDraft, onClose]);

  const handleRetryLoad = useCallback(() => {
    setReloadTick((v) => v + 1);
  }, []);

  if (!open || !job) return null;

  const rawCoverUrl =
    kit?.cover_url || job.cover_url || buildCoverURL(job.job_id, job.share_token);
  const rawPosterUrl = kit?.poster_url || job.poster_url || '';
  const primaryCover = isSafeURL(rawCoverUrl) ? rawCoverUrl : '';
  const fallbackPoster = isSafeURL(rawPosterUrl) ? rawPosterUrl : '';
  const activeCoverUrl =
    !coverFallback && primaryCover ? primaryCover : fallbackPoster || primaryCover;

  const isMediaExpired = Boolean(job.media_expired) || Boolean(job.media_expired_at);
  const videoDownloadUrl =
    !isMediaExpired && isSafeURL(job.video_url) ? job.video_url! : '';
  const refCode = authCtx?.auth.user?.referral_code || undefined;
  const shareLink = resolveShareLinkWithRef(kit?.share_url, job, refCode);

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

  const handleDownloadJianYingDraft = async () => {
    if (!kit?.jianying_eligible || downloadingDraft) return;
    setDownloadingDraft(true);
    setDraftError('');
    try {
      const resp = await fetch(draftUrl, {
        credentials: 'include',
        cache: 'no-store',
      });
      const contentType = (resp.headers.get('content-type') || '').toLowerCase();

      if (!resp.ok || contentType.includes('application/json')) {
        let msg = `导出剪映草稿失败（HTTP ${resp.status}）`;
        try {
          const text = await resp.text();
          if (text) {
            try {
              const parsed = JSON.parse(text) as { error?: string; message?: string };
              if (parsed.error || parsed.message) {
                msg = parsed.error || parsed.message || msg;
              }
            } catch {
              msg = text.slice(0, 200);
            }
          }
        } catch {
          // keep fallback msg
        }
        setDraftError(msg);
        onNotify?.(msg, 'error');
        return;
      }

      const blob = await resp.blob();
      const fallbackName = `dotamoment-${job.job_id}-${draftMode}-jianying.zip`;
      const filename = parseDownloadFilename(
        resp.headers.get('content-disposition'),
        fallbackName,
      );
      const objectUrl = URL.createObjectURL(blob);
      try {
        const anchor = document.createElement('a');
        anchor.href = objectUrl;
        anchor.download = filename;
        document.body.appendChild(anchor);
        anchor.click();
        anchor.remove();
      } finally {
        URL.revokeObjectURL(objectUrl);
      }
      onNotify?.(`已开始下载剪映草稿包（${filename}）`, 'ok');
    } catch (e) {
      const msg = `下载剪映草稿失败：${e instanceof Error ? e.message : '网络异常'}`;
      setDraftError(msg);
      onNotify?.(msg, 'error');
    } finally {
      setDownloadingDraft(false);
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
        if (e.target === e.currentTarget && !downloadingDraft) onClose();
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
            disabled={downloadingDraft}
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
          <div className="notice error" role="alert" data-testid="publish-kit-error">
            <span>加载发布套件失败：{error}</span>
            <button
              type="button"
              className="dm-btn secondary sm"
              data-testid="publish-kit-retry-btn"
              onClick={handleRetryLoad}
            >
              <RefreshCw className="h-3.5 w-3.5" />
              重新加载
            </button>
          </div>
        )}

        {!loading && kit && (
          <div className="space-y-4">
            {/* 快捷发布动线栏：成片 MP4 下载 + 带作者 ref 分享链接 */}
            <div
              className="flex flex-wrap items-center justify-between gap-2.5 rounded-xl border border-white/10 bg-[#0c0f18] px-4 py-3"
              data-testid="publish-kit-quick-actions"
            >
              <div className="text-xs text-white/75">
                <strong className="text-white">一站式发布动线：</strong>
                <span>下载成片与封面，复制文案与专属裂变分享链接即可发稿。</span>
              </div>
              <div className="flex flex-wrap items-center gap-2">
                {videoDownloadUrl && (
                  <a
                    className="btn secondary sm"
                    href={videoDownloadUrl}
                    download={`${job.job_id}.mp4`}
                    data-testid="kit-download-mp4-link"
                  >
                    <Download className="h-3.5 w-3.5" />
                    下载成片 MP4
                  </a>
                )}
                <button
                  type="button"
                  className="dm-btn secondary sm"
                  data-testid="kit-copy-share-btn"
                  onClick={() => void handleCopy('share-link', '分享链接', shareLink)}
                >
                  {copiedKey === 'share-link' ? (
                    <Check className="h-3.5 w-3.5 text-[#30d18d]" />
                  ) : (
                    <Share2 className="h-3.5 w-3.5" />
                  )}
                  {copiedKey === 'share-link' ? '已复制分享链接 ✓' : '复制分享链接'}
                </button>
              </div>
            </div>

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
              className="rounded-xl border border-[#f0b849]/30 bg-gradient-to-r from-[#1e180d]/85 to-[#0b0d13] p-4 space-y-3"
              data-testid="kit-jianying-section"
            >
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex items-center gap-2">
                  <Film className="h-4 w-4 text-[#f0b849]" />
                  <div>
                    <strong className="text-sm text-white">剪映专业版草稿导出（.zip）</strong>
                    <div className="text-xs text-white/55">
                      支持带母带多轨工程与轻量时间轴两种打包模式，导入剪映专业版即可二次精剪。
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
                  <label
                    className={`check text-xs${!kit.jianying_eligible ? ' opacity-55 cursor-not-allowed' : ''}`}
                  >
                    <input
                      type="radio"
                      name="jianying-mode"
                      value="full"
                      checked={draftMode === 'full'}
                      disabled={!kit.jianying_eligible || downloadingDraft}
                      onChange={() => {
                        setDraftMode('full');
                        setDraftError('');
                      }}
                    />
                    <span>完整草稿包（含干净母带）</span>
                  </label>
                  <label
                    className={`check text-xs${!kit.jianying_eligible ? ' opacity-55 cursor-not-allowed' : ''}`}
                  >
                    <input
                      type="radio"
                      name="jianying-mode"
                      value="meta"
                      checked={draftMode === 'meta'}
                      disabled={!kit.jianying_eligible || downloadingDraft}
                      onChange={() => {
                        setDraftMode('meta');
                        setDraftError('');
                      }}
                    />
                    <span>仅工程时间轴（轻量）</span>
                  </label>
                </div>

                {kit.jianying_eligible ? (
                  <button
                    type="button"
                    className="dm-btn gold sm"
                    disabled={downloadingDraft}
                    data-testid="jianying-download-link"
                    data-draft-url={draftUrl}
                    onClick={() => void handleDownloadJianYingDraft()}
                  >
                    {downloadingDraft ? (
                      <Loader2 className="h-3.5 w-3.5 animate-spin" />
                    ) : (
                      <Download className="h-3.5 w-3.5" />
                    )}
                    {downloadingDraft ? '正在打包下载…' : '导出剪映草稿 .zip'}
                  </button>
                ) : (
                  <div className="flex flex-wrap items-center gap-2.5" data-testid="jianying-upgrade-cta">
                    <span className="text-xs text-white/60">
                      开通创作者月卡/季卡即可导出剪映多轨草稿包
                    </span>
                    {inRouter ? (
                      <Link to="/billing" className="btn gold sm" onClick={onClose}>
                        去开通月卡
                      </Link>
                    ) : (
                      <a href="/billing" className="btn gold sm" onClick={onClose}>
                        去开通月卡
                      </a>
                    )}
                  </div>
                )}
              </div>

              {draftError && (
                <div
                  className="notice error !mb-0"
                  role="alert"
                  data-testid="jianying-download-error"
                >
                  <span className="inline-flex items-center gap-1.5">
                    <AlertTriangle className="h-3.5 w-3.5 shrink-0" />
                    <span>{draftError}</span>
                  </span>
                </div>
              )}

              {/* 模式差异与 Win/Mac 导入指引 */}
              <div className="grid grid-cols-1 gap-2.5 md:grid-cols-2 text-[11px] leading-relaxed text-white/65">
                <div
                  className="rounded-lg border border-white/8 bg-black/30 p-3"
                  data-testid="jianying-mode-diff"
                >
                  <div className="mb-1 font-semibold text-white/90">打包模式差异说明</div>
                  <ul className="m-0 space-y-1 pl-4">
                    <li>
                      <strong className="text-white">完整草稿包（full）</strong>
                      ：内含无字幕干净母带 MP4 + 多轨时间轴工程，解压即可直接开剪（体积较大，适合精剪/二次调色）。
                    </li>
                    <li>
                      <strong className="text-white">仅工程时间轴（meta）</strong>
                      ：仅含剪映 JSON 工程与高光标记，不含母带视频（体积极小秒下，适合本地已有素材或仅导入时间轴结构）。
                    </li>
                  </ul>
                </div>
                <div
                  className="rounded-lg border border-white/8 bg-black/30 p-3"
                  data-testid="jianying-import-guide"
                >
                  <div className="mb-1 flex items-center gap-1.5 font-semibold text-white/90">
                    <FolderOpen className="h-3.5 w-3.5 text-[#f0b849]" />
                    <span>Win / Mac 剪映专业版导入目录</span>
                  </div>
                  <div className="space-y-1">
                    <div>
                      <strong className="text-white">Windows：</strong>
                      <code className="mono break-all text-white/80">
                        C:\Users\&lt;用户名&gt;\AppData\Local\JianyingPro\User Data\Projects\com.lveditor.draft\
                      </code>
                    </div>
                    <div>
                      <strong className="text-white">macOS：</strong>
                      <code className="mono break-all text-white/80">
                        ~/Movies/JianyingPro/User Data/Projects/com.lveditor.draft/
                      </code>
                    </div>
                    <div className="text-white/50">
                      将解压后的草稿文件夹放入上述目录，重启剪映专业版即可在首页草稿箱打开。
                    </div>
                  </div>
                </div>
              </div>
            </section>
          </div>
        )}
      </div>
    </div>
  );
}

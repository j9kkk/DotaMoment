import {
  Compass,
  Eye,
  Flame,
  Heart,
  Play,
  RefreshCw,
  Sparkles,
  Star,
  X,
} from 'lucide-react';
import { useCallback, useEffect, useState } from 'react';
import { Link } from 'react-router-dom';
import { trackEvent } from '../api/analytics';
import { listShowcase, recordShowcaseView, toggleShowcaseLike } from '../api/showcase';
import { HeroPortrait } from '../components/HeroPortrait';
import { KdaText } from '../components/KdaText';
import { useCatalog } from '../services/catalog';
import type { ShowcaseItem, ShowcaseSort } from '../types/api';
import { cn } from '../utils/cn';
import { isSafeURL, makeSharePath } from '../utils/format';

function buildShowcaseCloneHref(item: ShowcaseItem): string {
  const sp = new URLSearchParams();
  if (item.template_id) sp.set('template', item.template_id);
  if (item.render_options?.bgm) sp.set('bgm', item.render_options.bgm);
  if (typeof item.render_options?.show_callout === 'boolean') {
    sp.set('callout', item.render_options.show_callout ? '1' : '0');
  }
  sp.set('src', 'showcase');
  return `/studio?${sp.toString()}`;
}

export function Showcase() {
  useCatalog();
  const [sort, setSort] = useState<ShowcaseSort>('featured');
  const [aspect, setAspect] = useState<'' | '16:9' | '9:16'>('');
  const [heroFilter, setHeroFilter] = useState('');
  const [items, setItems] = useState<ShowcaseItem[]>([]);
  const [total, setTotal] = useState(0);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [likingId, setLikingId] = useState('');
  const [previewItem, setPreviewItem] = useState<ShowcaseItem | null>(null);

  useEffect(() => {
    trackEvent({ event_name: 'showcase_open', source: 'web' });
  }, []);

  const loadItems = useCallback(async () => {
    setLoading(true);
    setError('');
    try {
      const res = await listShowcase({
        sort,
        aspect: aspect || undefined,
        hero: heroFilter.trim() || undefined,
        limit: 24,
        offset: 0,
      });
      setItems(Array.isArray(res.items) ? res.items : []);
      setTotal(res.total ?? (res.items || []).length);
    } catch (e) {
      setError(`加载高光广场失败：${e instanceof Error ? e.message : '网络异常'}`);
    } finally {
      setLoading(false);
    }
  }, [sort, aspect, heroFilter]);

  useEffect(() => {
    void loadItems();
  }, [loadItems]);

  const handleOpenPreview = (item: ShowcaseItem) => {
    setPreviewItem(item);
    void recordShowcaseView(item.job_id)
      .then((res) => {
        setItems((prev) =>
          prev.map((it) =>
            it.job_id === item.job_id ? { ...it, view_count: res.view_count } : it,
          ),
        );
        setPreviewItem((cur) =>
          cur && cur.job_id === item.job_id ? { ...cur, view_count: res.view_count } : cur,
        );
      })
      .catch(() => {
        // best-effort view count
      });
  };

  const handleToggleLike = async (item: ShowcaseItem) => {
    if (likingId === item.job_id) return;
    setLikingId(item.job_id);
    try {
      const res = await toggleShowcaseLike(item.job_id);
      setItems((prev) =>
        prev.map((it) =>
          it.job_id === item.job_id
            ? { ...it, liked_by_me: res.liked, like_count: res.like_count }
            : it,
        ),
      );
      setPreviewItem((cur) =>
        cur && cur.job_id === item.job_id
          ? { ...cur, liked_by_me: res.liked, like_count: res.like_count }
          : cur,
      );
    } catch {
      // ignore transient like errors
    } finally {
      setLikingId('');
    }
  };

  return (
    <div className="dm-shell-bg">
      <main className="page-main" data-testid="showcase-page">
        <div className="page-header">
          <div>
            <div className="mb-1.5 inline-flex items-center gap-2 text-[11px] font-bold uppercase tracking-[0.16em] text-[#f0b849]">
              <Compass className="h-3.5 w-3.5" />
              HIGHLIGHT SHOWCASE
            </div>
            <h1>高光广场</h1>
            <p className="page-sub">
              浏览社区玩家公开投稿的 Dota 2 封神名场面，点赞收藏，或点击「一键做同款」直接套用同款模板与 BGM。
            </p>
          </div>
          <div className="flex items-center gap-2">
            <button
              type="button"
              className="dm-btn secondary sm"
              onClick={() => void loadItems()}
            >
              <RefreshCw className={cn('h-3.5 w-3.5', loading && 'animate-spin')} />
              刷新
            </button>
            <Link to="/studio" className="btn sm">
              <Sparkles className="h-3.5 w-3.5" />
              去制作我的高光
            </Link>
          </div>
        </div>

        {/* 排序与画幅筛选栏 */}
        <div className="mb-5 flex flex-wrap items-center justify-between gap-3">
          <div className="flex flex-wrap items-center gap-2">
            <div className="filter-tabs !mb-0" role="tablist" aria-label="排序方式">
              {(
                [
                  ['featured', '精选推荐'],
                  ['hot', '热门飙升'],
                  ['latest', '最新发布'],
                ] as Array<[ShowcaseSort, string]>
              ).map(([key, label]) => (
                <button
                  key={key}
                  type="button"
                  role="tab"
                  aria-selected={sort === key}
                  className={`filter-tab${sort === key ? ' active' : ''}`}
                  data-testid={`showcase-sort-${key}`}
                  onClick={() => setSort(key)}
                >
                  {label}
                </button>
              ))}
            </div>

            <div className="filter-tabs !mb-0" role="tablist" aria-label="画幅筛选">
              {(
                [
                  ['', '全部画幅'],
                  ['16:9', '16:9 横屏'],
                  ['9:16', '9:16 竖屏'],
                ] as Array<['' | '16:9' | '9:16', string]>
              ).map(([key, label]) => (
                <button
                  key={key || 'all'}
                  type="button"
                  role="tab"
                  aria-selected={aspect === key}
                  className={`filter-tab${aspect === key ? ' active' : ''}`}
                  data-testid={`showcase-aspect-${key || 'all'}`}
                  onClick={() => setAspect(key)}
                >
                  {label}
                </button>
              ))}
            </div>
          </div>

          <div className="flex items-center gap-2">
            <input
              aria-label="按英雄筛选"
              value={heroFilter}
              onChange={(e) => setHeroFilter(e.target.value)}
              placeholder="搜英雄（如 影魔 / nevermore）"
              className="!w-52 !py-1.5 text-xs"
            />
            <span className="text-xs text-white/50 dm-tnum">共 {total} 条作品</span>
          </div>
        </div>

        {error && (
          <div className="notice error" role="alert">
            <span>{error}</span>
            <button type="button" className="dm-btn secondary sm" onClick={() => void loadItems()}>
              重试
            </button>
          </div>
        )}

        {loading && items.length === 0 ? (
          <div className="empty">正在加载高光广场作品…</div>
        ) : items.length === 0 ? (
          <div className="rounded-2xl border border-dashed border-white/10 bg-[#0b0d13]/70 py-14 text-center">
            <Flame className="mx-auto h-7 w-7 text-[#f0b849]/70" />
            <p className="mt-3 mb-0 text-sm text-white/65">
              暂无符合条件的广场作品，成为第一位投稿封神名场面的玩家吧！
            </p>
            <Link to="/jobs" className="btn sm mt-4">
              去成片库投稿我的作品
            </Link>
          </div>
        ) : (
          <div
            data-testid="showcase-grid"
            className="grid gap-4 grid-cols-[repeat(auto-fill,minmax(min(100%,300px),1fr))]"
          >
            {items.map((item) => {
              const cover = isSafeURL(item.cover_url)
                ? item.cover_url
                : isSafeURL(item.poster_url)
                  ? item.poster_url
                  : undefined;
              const cloneHref = buildShowcaseCloneHref(item);
              const hasKda =
                typeof item.kills === 'number' ||
                typeof item.deaths === 'number' ||
                typeof item.assists === 'number';
              const kdaText = hasKda
                ? `${item.kills ?? 0}/${item.deaths ?? 0}/${item.assists ?? 0}`
                : '';

              return (
                <article
                  key={item.job_id}
                  data-testid={`showcase-card-${item.job_id}`}
                  className="group flex flex-col overflow-hidden rounded-xl border border-white/[0.08] bg-[#0c0e15] transition hover:border-white/20"
                >
                  <div className="relative aspect-video w-full overflow-hidden bg-[#06070a]">
                    {cover ? (
                      <img
                        src={cover}
                        alt={`${item.hero_cn || '高光'} 作品封面`}
                        loading="lazy"
                        className="h-full w-full object-cover transition-transform duration-500 group-hover:scale-[1.03]"
                      />
                    ) : (
                      <div className="flex h-full w-full items-center justify-center bg-[#090b12] text-xs text-white/40">
                        DotaMoment 高光成片
                      </div>
                    )}
                    <div className="pointer-events-none absolute inset-0 bg-gradient-to-t from-[#0c0e15] via-black/20 to-black/35" />

                    <div className="absolute inset-x-2.5 top-2.5 flex items-center justify-between gap-1.5">
                      <div className="flex flex-wrap items-center gap-1">
                        {item.is_featured && (
                          <span className="pill gold !px-1.5 !py-0.5 !text-[10px]">
                            <Star className="h-2.5 w-2.5 fill-current" />
                            精选
                          </span>
                        )}
                        {item.aspect && (
                          <span className="rounded bg-black/65 px-1.5 py-0.5 text-[10px] font-bold text-white/90">
                            {item.aspect}
                          </span>
                        )}
                      </div>
                      {item.top_label_cn && (
                        <span className="rounded bg-[#e5484d]/85 px-1.5 py-0.5 text-[10px] font-bold text-white">
                          {item.top_label_cn}
                        </span>
                      )}
                    </div>

                    <button
                      type="button"
                      aria-label={`预览播放 ${item.hero_cn || item.job_id}`}
                      data-testid={`showcase-play-${item.job_id}`}
                      onClick={() => handleOpenPreview(item)}
                      className="absolute left-1/2 top-1/2 flex h-11 w-11 -translate-x-1/2 -translate-y-1/2 items-center justify-center rounded-full border border-white/30 bg-[#e5484d]/90 text-white shadow-[0_0_24px_rgba(229,72,77,0.5)] transition hover:scale-105 cursor-pointer"
                    >
                      <Play className="h-4 w-4 fill-current pl-0.5" />
                    </button>
                  </div>

                  <div className="flex flex-1 flex-col gap-2.5 p-3.5">
                    <div className="flex items-start justify-between gap-2">
                      <div className="flex min-w-0 items-center gap-2">
                        <HeroPortrait
                          heroName={item.hero_name}
                          heroCn={item.hero_cn}
                          size="sm"
                        />
                        <div className="min-w-0">
                          <div className="flex items-center gap-1.5 text-sm font-bold text-white">
                            <span className="truncate">{item.hero_cn || 'Dota 2 英雄'}</span>
                            {typeof item.win === 'boolean' && (
                              <span
                                className={`pill !px-1.5 !py-0 !text-[10px] ${item.win ? 'win' : 'loss'}`}
                              >
                                {item.win ? '胜' : '负'}
                              </span>
                            )}
                            {kdaText && (
                              <KdaText
                                kills={item.kills}
                                deaths={item.deaths}
                                assists={item.assists}
                                kda={kdaText}
                                className="shrink-0 text-[11px]"
                              />
                            )}
                          </div>
                          <div className="mt-0.5 truncate text-[11px] text-white/50">
                            {item.author_nickname || '匿名玩家'} ·{' '}
                            {item.template_name || item.template_id}
                          </div>
                        </div>
                      </div>
                    </div>

                    {item.top_summary && (
                      <p className="m-0 line-clamp-2 text-xs leading-relaxed text-white/70">
                        {item.top_summary}
                      </p>
                    )}

                    <div className="mt-auto flex items-center justify-between gap-2 border-t border-white/[0.06] pt-2.5">
                      <div className="flex items-center gap-3 text-xs text-white/60 dm-tnum">
                        <button
                          type="button"
                          disabled={likingId === item.job_id}
                          data-testid={`showcase-like-${item.job_id}`}
                          onClick={() => void handleToggleLike(item)}
                          className={cn(
                            'inline-flex items-center gap-1 border-0 bg-transparent p-0 text-xs font-semibold transition cursor-pointer',
                            item.liked_by_me
                              ? 'text-[#ff6b68]'
                              : 'text-white/65 hover:text-white',
                          )}
                        >
                          <Heart
                            className={cn('h-3.5 w-3.5', item.liked_by_me && 'fill-current')}
                          />
                          <span>{item.like_count ?? 0}</span>
                        </button>
                        <span className="inline-flex items-center gap-1">
                          <Eye className="h-3.5 w-3.5" />
                          <span>{item.view_count ?? 0}</span>
                        </span>
                      </div>

                      <Link
                        to={cloneHref}
                        data-testid={`showcase-clone-${item.job_id}`}
                        onClick={() => {
                          trackEvent({
                            event_name: 'showcase_clone_click',
                            source: 'web',
                            job_id: item.job_id,
                            template_id: item.template_id,
                          });
                        }}
                        className="btn gold sm !px-2.5 !py-1 text-xs"
                      >
                        <Sparkles className="h-3 w-3" />
                        一键做同款
                      </Link>
                    </div>
                  </div>
                </article>
              );
            })}
          </div>
        )}

        {/* 内联视频预览弹窗 */}
        {previewItem && (
          <div
            className="modal-backdrop"
            role="dialog"
            aria-modal="true"
            aria-label="广场高光预览"
            data-testid="showcase-preview-modal"
            onClick={(e) => {
              if (e.target === e.currentTarget) setPreviewItem(null);
            }}
          >
            <div className="modal !max-w-[760px]">
              <div className="modal-head">
                <div className="flex items-center gap-2">
                  <HeroPortrait
                    heroName={previewItem.hero_name}
                    heroCn={previewItem.hero_cn}
                    size="sm"
                  />
                  <div>
                    <h2>
                      {previewItem.hero_cn || 'Dota 2 高光'}
                      {previewItem.top_label_cn ? ` · ${previewItem.top_label_cn}` : ''}
                    </h2>
                    <div className="text-xs text-white/55">
                      {previewItem.author_nickname || '匿名玩家'} ·{' '}
                      {previewItem.template_name || previewItem.template_id}
                    </div>
                  </div>
                </div>
                <button
                  type="button"
                  className="modal-close"
                  aria-label="关闭广场预览"
                  onClick={() => setPreviewItem(null)}
                >
                  <X className="h-4 w-4" />
                </button>
              </div>

              <div className="overflow-hidden rounded-xl bg-black">
                {isSafeURL(previewItem.video_url) ? (
                  <video
                    key={previewItem.video_url}
                    src={previewItem.video_url}
                    poster={
                      isSafeURL(previewItem.poster_url)
                        ? previewItem.poster_url
                        : isSafeURL(previewItem.cover_url)
                          ? previewItem.cover_url
                          : undefined
                    }
                    controls
                    autoPlay
                    playsInline
                    className="max-h-[60vh] w-full object-contain"
                  />
                ) : (
                  <div className="empty">视频暂不可预览</div>
                )}
              </div>

              <div className="modal-foot">
                <div className="flex items-center gap-3 text-xs text-white/70 dm-tnum">
                  <button
                    type="button"
                    className={cn(
                      'dm-btn secondary sm',
                      previewItem.liked_by_me && '!border-[#ff6b68]/50 !text-[#ff8a87]',
                    )}
                    onClick={() => void handleToggleLike(previewItem)}
                  >
                    <Heart
                      className={cn('h-3.5 w-3.5', previewItem.liked_by_me && 'fill-current')}
                    />
                    点赞 ({previewItem.like_count ?? 0})
                  </button>
                  <span className="inline-flex items-center gap-1">
                    <Eye className="h-3.5 w-3.5" />
                    {previewItem.view_count ?? 0} 次观看
                  </span>
                </div>

                <div className="flex items-center gap-2">
                  <Link
                    to={makeSharePath(previewItem.job_id, previewItem.share_token)}
                    className="btn secondary sm"
                  >
                    完整分享页
                  </Link>
                  <Link
                    to={buildShowcaseCloneHref(previewItem)}
                    onClick={() => {
                      trackEvent({
                        event_name: 'showcase_clone_click',
                        source: 'web',
                        job_id: previewItem.job_id,
                        template_id: previewItem.template_id,
                      });
                    }}
                    className="btn gold sm"
                  >
                    <Sparkles className="h-3.5 w-3.5" />
                    一键做同款
                  </Link>
                </div>
              </div>
            </div>
          </div>
        )}
      </main>
    </div>
  );
}

import React, { useEffect, useMemo, useRef, useState } from 'react';
import { ArrowRight, Play, Sparkles, Volume2, VolumeX } from 'lucide-react';
import { Link, useNavigate } from 'react-router-dom';
import { trackEvent } from '../api/analytics';
import { listTemplates } from '../api/jobs';
import { listShowcase } from '../api/showcase';
import { HeroPortrait } from '../components/HeroPortrait';
import { KdaText } from '../components/KdaText';
import { useAuth } from '../context/AuthContext';
import { useCatalog } from '../services/catalog';
import type { ShowcaseItem, Template } from '../types/api';
import { cn } from '../utils/cn';
import { STORAGE_STEAM_KEY, isSafeURL, safeLocalStorageGet } from '../utils/format';
import { heroCnByName, resolveHeroSlug } from '../utils/heroes';

interface HeroScene {
  id: string;
  num: string;
  label: string;
  artWord: string;
  ambientTag: string;
  posterUrl: string;
  sampleUrl: string;
}

interface DemoMatch {
  id: string;
  heroSlug: string;
  heroCn: string;
  kda: string;
  sub: string;
  templateId: string;
  img16: string;
  img9: string;
  cap16: string;
  cap9: string;
  isReal: boolean;
  cloneHref: string;
}

interface FilmSliceMeta {
  id: string;
  aspectTag: string;
  name: string;
  desc: string;
  posterUrl: string;
  sampleUrl?: string;
  objectPos?: string;
}

const HERO_ART_WORDS = ['ONE CLICK', 'RAMPAGE', '60 FPS'];

function cleanTemplateTitle(tpl: Template): string {
  return String(tpl.name || tpl.id).replace(/\s*\((16:9|9:16)\)\s*$/, '');
}

export function Home() {
  const catalog = useCatalog();
  const navigate = useNavigate();
  const { auth, referralBanner, clearReferralBanner } = useAuth();

  const [steamInput, setSteamInput] = useState<string>(() => safeLocalStorageGet(STORAGE_STEAM_KEY));
  const [sceneIdx, setSceneIdx] = useState(0);
  const [videoMuted, setVideoMuted] = useState(true);
  const [videoFailedMap, setVideoFailedMap] = useState<Record<string, boolean>>({});
  const [activeMatchIdx, setActiveMatchIdx] = useState(0);
  const [expandedSliceId, setExpandedSliceId] = useState<string>('');
  const [hoveredSliceId, setHoveredSliceId] = useState<string>('');
  const [templates, setTemplates] = useState<Template[]>([]);
  const [featuredShowcase, setFeaturedShowcase] = useState<ShowcaseItem[]>([]);
  const [parallax, setParallax] = useState({ nx: 0, ny: 0, scrollY: 0 });
  const [heroInputErr, setHeroInputErr] = useState('');

  const rafRef = useRef<number | null>(null);
  const mouseRafRef = useRef<number | null>(null);
  const pendingMouseRef = useRef<{ nx: number; ny: number } | null>(null);

  useEffect(() => {
    trackEvent({ event_name: 'page_view', source: 'web', meta: { page: 'home' } });
  }, []);

  useEffect(() => {
    if (auth.user && auth.user.steam32_id > 0) {
      setSteamInput((prev) => prev || String(auth.user!.steam32_id));
    }
  }, [auth.user]);

  useEffect(() => {
    let cancelled = false;
    listTemplates()
      .then((res) => {
        if (!cancelled && Array.isArray(res.templates)) {
          setTemplates(res.templates);
          if (res.templates.length > 0) {
            setExpandedSliceId((prev) => prev || res.default_template_id || res.templates[0].id);
          }
        }
      })
      .catch(() => {
        // 无后端数据时保持空列表安全降级
      });
    listShowcase({ sort: 'featured', limit: 3 })
      .then((res) => {
        if (!cancelled && Array.isArray(res.items) && res.items.length > 0) {
          setFeaturedShowcase(res.items.slice(0, 3));
        }
      })
      .catch(() => {
        // 离线或无精选作品时平滑回退至内置演示
      });
    return () => {
      cancelled = true;
    };
  }, []);

  // 轻量 GPU 滚动视差
  useEffect(() => {
    const reduced =
      typeof window !== 'undefined' &&
      typeof window.matchMedia === 'function' &&
      window.matchMedia('(prefers-reduced-motion: reduce)').matches;
    if (reduced) return;

    const onScroll = () => {
      if (rafRef.current !== null) return;
      rafRef.current = window.requestAnimationFrame(() => {
        rafRef.current = null;
        setParallax((prev) => ({ ...prev, scrollY: Math.min(window.scrollY || 0, 900) }));
      });
    };
    window.addEventListener('scroll', onScroll, { passive: true });
    return () => {
      window.removeEventListener('scroll', onScroll);
      if (rafRef.current !== null) window.cancelAnimationFrame(rafRef.current);
      if (mouseRafRef.current !== null) window.cancelAnimationFrame(mouseRafRef.current);
    };
  }, []);

  const heroScenes = useMemo<HeroScene[]>(() => {
    const picked = templates.slice(0, 3);
    if (picked.length === 0) {
      return [
        {
          id: 'default-stage',
          num: '01',
          label: 'AI 自动高光剪辑',
          artWord: HERO_ART_WORDS[0],
          ambientTag: 'LIVE 60FPS · DOTA 2 自动高光实录引擎',
          posterUrl: '',
          sampleUrl: '',
        },
      ];
    }
    return picked.map((tpl, idx) => {
      const title = cleanTemplateTitle(tpl);
      return {
        id: tpl.id,
        num: String(idx + 1).padStart(2, '0'),
        label: title,
        artWord: HERO_ART_WORDS[idx % HERO_ART_WORDS.length],
        ambientTag: `LIVE ${tpl.fps || 60}FPS · ${title}实录背景`,
        posterUrl: tpl.poster_url || `/api/templates/${encodeURIComponent(tpl.id)}/poster`,
        sampleUrl: tpl.sample_url || (tpl.has_sample ? `/api/templates/${encodeURIComponent(tpl.id)}/sample` : ''),
      };
    });
  }, [templates]);

  const filmSlices = useMemo<FilmSliceMeta[]>(() => {
    return templates.slice(0, 6).map((tpl) => {
      const tagStr = (tpl.tags && tpl.tags[0] ? tpl.tags[0] : tpl.is_montage ? 'MONTAGE' : 'HIGHLIGHT').toUpperCase();
      return {
        id: tpl.id,
        aspectTag: `${tpl.aspect} · ${tagStr}`,
        name: cleanTemplateTitle(tpl),
        desc: tpl.description || `${tpl.width}×${tpl.height} @ ${tpl.fps}fps 专业视频包装模板`,
        posterUrl: tpl.poster_url || `/api/templates/${encodeURIComponent(tpl.id)}/poster`,
        sampleUrl: tpl.sample_url || (tpl.has_sample ? `/api/templates/${encodeURIComponent(tpl.id)}/sample` : undefined),
        objectPos: tpl.aspect === '9:16' ? 'center 22%' : undefined,
      };
    });
  }, [templates]);

  const showcaseMatches = useMemo<DemoMatch[]>(() => {
    const landscapeTpl = templates.find((t) => t.aspect === '16:9') || templates[0];
    const portraitTpl = templates.find((t) => t.aspect === '9:16') || templates[1] || templates[0];
    const defaultImg16 = landscapeTpl?.poster_url || (landscapeTpl ? `/api/templates/${encodeURIComponent(landscapeTpl.id)}/poster` : '');
    const defaultImg9 = portraitTpl?.poster_url || (portraitTpl ? `/api/templates/${encodeURIComponent(portraitTpl.id)}/poster` : '');

    if (featuredShowcase.length > 0) {
      return featuredShowcase.map((item) => {
        const slug = resolveHeroSlug({ heroName: item.hero_name, heroCn: item.hero_cn });
        const heroCn = item.hero_cn || heroCnByName(item.hero_name) || 'Dota 2 英雄';
        const hasKda =
          typeof item.kills === 'number' ||
          typeof item.deaths === 'number' ||
          typeof item.assists === 'number';
        const kda = hasKda ? `${item.kills ?? 0}/${item.deaths ?? 0}/${item.assists ?? 0}` : '';
        const mediaImg =
          (isSafeURL(item.cover_url) && item.cover_url) ||
          (isSafeURL(item.poster_url) && item.poster_url) ||
          defaultImg16;
        const sp = new URLSearchParams();
        if (item.template_id) sp.set('template', item.template_id);
        if (item.render_options?.bgm) sp.set('bgm', item.render_options.bgm);
        if (typeof item.render_options?.show_callout === 'boolean') {
          sp.set('callout', item.render_options.show_callout ? '1' : '0');
        }
        sp.set('src', 'showcase');
        return {
          id: item.job_id,
          heroSlug: slug,
          heroCn,
          kda,
          sub: [
            item.top_label_cn || '精选高光',
            item.author_nickname ? `by ${item.author_nickname}` : '',
            `赞 ${item.like_count ?? 0} · 浏览 ${item.view_count ?? 0}`,
          ]
            .filter(Boolean)
            .join(' · '),
          templateId: item.template_id || landscapeTpl?.id || '',
          img16: mediaImg,
          img9: mediaImg || defaultImg9,
          cap16: `${heroCn}${kda ? ` · ${kda}` : ''} · ${item.template_name || item.template_id}`,
          cap9: item.top_label_cn ? `${item.top_label_cn} · 广场精选` : '9:16 同步生成',
          isReal: true,
          cloneHref: `/studio?${sp.toString()}`,
        };
      });
    }

    return templates.slice(0, 3).map((tpl) => {
      const title = cleanTemplateTitle(tpl);
      const poster = tpl.poster_url || `/api/templates/${encodeURIComponent(tpl.id)}/poster`;
      return {
        id: tpl.id,
        heroSlug: '',
        heroCn: title,
        kda: `${tpl.width}×${tpl.height}`,
        sub: tpl.description || `${tpl.aspect} · ${tpl.fps}fps 专业高光模板`,
        templateId: tpl.id,
        img16: tpl.aspect === '16:9' ? poster : defaultImg16 || poster,
        img9: tpl.aspect === '9:16' ? poster : defaultImg9 || poster,
        cap16: `${title} · ${tpl.aspect} · ${tpl.fps}fps`,
        cap9: `${portraitTpl ? cleanTemplateTitle(portraitTpl) : title} · 9:16 同步生成`,
        isReal: false,
        cloneHref: `/studio?template=${encodeURIComponent(tpl.id)}`,
      };
    });
  }, [featuredShowcase, templates, catalog]);

  const activeScene = heroScenes[sceneIdx] || heroScenes[0];
  const activeMatch = showcaseMatches[activeMatchIdx] || showcaseMatches[0] || null;

  const handleHeroSubmit = (ev: React.FormEvent) => {
    ev.preventDefault();
    const clean = steamInput.trim();
    if (!clean) {
      navigate('/studio');
      return;
    }
    const num = Number(clean);
    if (!Number.isInteger(num) || num <= 0) {
      setHeroInputErr('请输入纯数字 Dota 2 好友代码（如 172287252），或直接留空进入创作台');
      return;
    }
    setHeroInputErr('');
    navigate(`/studio?steam32=${encodeURIComponent(clean)}&autorun=1`);
  };

  const handleMouseMove = (ev: React.MouseEvent<HTMLDivElement>) => {
    if (
      typeof window !== 'undefined' &&
      typeof window.matchMedia === 'function' &&
      window.matchMedia('(prefers-reduced-motion: reduce)').matches
    ) {
      return;
    }
    const rect = ev.currentTarget.getBoundingClientRect();
    if (!rect.width || !rect.height) return;
    const nx = (ev.clientX - rect.left) / rect.width - 0.5;
    const ny = (ev.clientY - rect.top) / rect.height - 0.5;
    pendingMouseRef.current = { nx, ny };
    if (mouseRafRef.current !== null) return;
    mouseRafRef.current = window.requestAnimationFrame(() => {
      mouseRafRef.current = null;
      const next = pendingMouseRef.current;
      if (next) {
        setParallax((prev) => ({ ...prev, nx: next.nx, ny: next.ny }));
      }
    });
  };

  const bgScrollOffset = parallax.scrollY * 0.25;
  const wordScrollOffset = parallax.scrollY * 0.4;

  return (
    <div
      className="relative min-h-screen overflow-x-hidden bg-[#050608] text-[#f6f7fa]"
      onMouseMove={handleMouseMove}
      data-testid="home-landing"
    >
      {/* 好友邀请横幅（若从 /?ref= 进入） */}
      {referralBanner && (
        <div className="relative z-30 border-b border-[#30d18d]/30 bg-[#0d1f18]/90 px-4 py-2 text-center text-xs text-[#9df0ca]">
          <span>{referralBanner}</span>
          <button
            type="button"
            onClick={clearReferralBanner}
            className="ml-3 rounded-full border border-white/15 px-2.5 py-0.5 text-[11px] text-white/80 hover:text-white cursor-pointer"
          >
            知道了
          </button>
        </div>
      )}

      {/* ==================== SECTION 1: 全出血背景视频 HERO ==================== */}
      <section className="relative flex min-h-[78vh] flex-col justify-end overflow-hidden px-5 pb-12 pt-20 sm:px-10 lg:px-16">
        {/* 全屏背景视频层 + 静态封面无缝降级 */}
        <div
          className="pointer-events-none absolute -inset-6 z-0 will-change-transform"
          style={{ transform: `translate3d(0, ${bgScrollOffset}px, 0)` }}
        >
          {activeScene.sampleUrl && !videoFailedMap[activeScene.id] ? (
            <video
              key={activeScene.sampleUrl}
              src={activeScene.sampleUrl}
              poster={activeScene.posterUrl || undefined}
              autoPlay
              muted={videoMuted}
              loop
              playsInline
              preload="metadata"
              onError={() =>
                setVideoFailedMap((prev) => ({ ...prev, [activeScene.id]: true }))
              }
              className="h-full w-full object-cover brightness-[0.62] contrast-[1.08] saturate-[1.15] dm-ken-burns"
            />
          ) : activeScene.posterUrl ? (
            <img
              src={activeScene.posterUrl}
              alt={activeScene.label}
              className="h-full w-full object-cover brightness-[0.62] contrast-[1.08] saturate-[1.15] dm-ken-burns"
            />
          ) : (
            <div className="h-full w-full bg-gradient-to-br from-[#141926] via-[#090b10] to-[#050608]" />
          )}
        </div>

        {/* 电影渐晕遮罩：让画面无缝融进底部纯黑 */}
        <div
          className="pointer-events-none absolute inset-0 z-[1]"
          style={{
            background:
              'radial-gradient(65% 60% at 50% 25%, rgba(229,72,77,0.16) 0%, transparent 65%), linear-gradient(180deg, rgba(5,6,8,0.48) 0%, rgba(5,6,8,0.2) 32%, rgba(5,6,8,0.8) 76%, #050608 100%)',
          }}
        />

        {/* 背景巨型镂空艺术字（鼠标 + 滚动双视差） */}
        <div
          aria-hidden="true"
          className="pointer-events-none absolute left-1/2 top-[28%] z-[1] select-none whitespace-nowrap text-[clamp(72px,14vw,190px)] font-black italic tracking-[0.08em] text-transparent will-change-transform"
          style={{
            WebkitTextStroke: '1px rgba(255,255,255,0.11)',
            transform: `translate3d(calc(-50% + ${parallax.nx * -34}px), calc(-50% + ${parallax.ny * -18 + wordScrollOffset * 0.25}px), 0)`,
          }}
        >
          {activeScene.artWord}
        </div>

        {/* 右上角实录状态与静音切换（无边框） */}
        <div className="absolute right-5 top-6 z-10 flex items-center gap-3 text-[11px] font-bold tracking-[0.08em] text-white/75 sm:right-10">
          <span className="inline-flex items-center gap-2 uppercase">
            <span className="h-2 w-2 rounded-full bg-[#e5484d] shadow-[0_0_12px_#e5484d] dm-rec-blink" />
            {activeScene.ambientTag}
          </span>
          <button
            type="button"
            onClick={() => setVideoMuted((m) => !m)}
            className="inline-flex h-7 w-7 items-center justify-center rounded-full bg-black/40 text-white/75 backdrop-blur-md transition hover:text-white cursor-pointer"
            aria-label={videoMuted ? '开启背景音' : '静音背景'}
            title={videoMuted ? '开启背景音' : '静音背景'}
          >
            {videoMuted ? <VolumeX className="h-3.5 w-3.5" /> : <Volume2 className="h-3.5 w-3.5" />}
          </button>
        </div>

        {/* Hero 主内容 */}
        <div className="relative z-10 mx-auto w-full max-w-[1220px]">
          <div className="max-w-[740px]">
            <div className="mb-3 inline-flex items-center gap-2.5 text-[11px] font-bold uppercase tracking-[0.2em] text-[#f0b849]">
              <span className="h-[2px] w-7 bg-gradient-to-r from-[#e5484d] to-[#f0b849]" />
              DOTA 2 自动化高光制片引擎
            </div>

            <h1 className="m-0 text-[clamp(40px,6.4vw,76px)] font-black leading-[1.04] tracking-[-0.035em] text-white drop-shadow-[0_14px_40px_rgba(0,0,0,0.75)]">
              一局高光，
              <br />
              <span className="bg-gradient-to-r from-[#fff6e0] via-[#f5c451] to-[#ff613d] bg-clip-text text-transparent">
                一键成片。
              </span>
              <span
                className="ml-3 hidden italic tracking-[0.03em] text-transparent sm:inline text-[clamp(32px,4.8vw,60px)]"
                style={{ WebkitTextStroke: '1.3px rgba(255,255,255,0.78)' }}
              >
                RAMPAGE
              </span>
            </h1>

            <p className="mt-4 max-w-[560px] text-sm leading-relaxed text-white/80 sm:text-[15px]">
              不录屏、不找回放、不学剪辑。输入 Dota 2 好友代码，AI 自动定位暴走与翻盘团战，硬件实录直出
              B 站 16:9 与抖音 9:16 爆款大片。
            </p>

            {/* 无重边框的悬浮磨砂胶囊「一键出片」主入口 */}
            <form
              onSubmit={handleHeroSubmit}
              className="mt-7 flex max-w-[540px] flex-col gap-2 sm:flex-row sm:items-center sm:rounded-full sm:bg-[#0c0e14]/75 sm:p-1.5 sm:pl-5 sm:backdrop-blur-xl sm:shadow-[inset_0_1px_0_rgba(255,255,255,0.16),0_18px_46px_rgba(0,0,0,0.6),0_0_0_1px_rgba(255,255,255,0.1)]"
            >
              <input
                type="text"
                inputMode="numeric"
                value={steamInput}
                onChange={(e) => {
                  setSteamInput(e.target.value);
                  if (heroInputErr) setHeroInputErr('');
                }}
                placeholder="输入你的 Dota 2 好友代码（如 172287252）"
                aria-label="首页好友代码输入"
                className="!border-0 !bg-[#0c0e14]/80 sm:!bg-transparent !px-4 sm:!px-1 !py-3 sm:!py-2 !text-sm !text-white !shadow-none placeholder:!text-white/45 rounded-full focus:!ring-0"
              />
              <button
                type="submit"
                className="inline-flex shrink-0 items-center justify-center gap-1.5 rounded-full bg-gradient-to-r from-[#e5484d] to-[#ff5b37] px-6 py-3 text-sm font-bold text-white shadow-[0_0_28px_rgba(229,72,77,0.48)] transition hover:scale-[1.02] hover:brightness-110 cursor-pointer whitespace-nowrap"
              >
                <Sparkles className="h-4 w-4" />
                一键查战绩出片
                <ArrowRight className="h-4 w-4" />
              </button>
            </form>
            {heroInputErr && (
              <div className="mt-2 pl-4 text-xs text-[#ff8585]" role="alert">
                {heroInputErr}
              </div>
            )}
          </div>

          {/* 底部场景切换 hairline 条 */}
          <div className="mt-10 flex flex-wrap items-center justify-between gap-4 border-t border-white/10 pt-4 text-xs text-white/60">
            <div className="flex flex-wrap items-center gap-6">
              {heroScenes.map((scene, idx) => (
                <button
                  key={scene.id}
                  type="button"
                  onClick={() => setSceneIdx(idx)}
                  className={cn(
                    'inline-flex items-center gap-2 border-0 bg-transparent p-0 text-xs font-semibold transition cursor-pointer',
                    idx === sceneIdx ? 'text-white' : 'text-white/45 hover:text-white/80',
                  )}
                >
                  {idx === sceneIdx && (
                    <span className="h-[2px] w-4 rounded-full bg-gradient-to-r from-[#e5484d] to-[#f0b849]" />
                  )}
                  <span className="mono">{scene.num}</span>
                  <span>{scene.label}</span>
                </button>
              ))}
            </div>
            <Link
              to="/studio"
              className="inline-flex items-center gap-1 text-xs font-semibold text-[#f0b849] no-underline hover:text-[#ffd479]"
            >
              直接进入完整创作台 →
            </Link>
          </div>
        </div>
      </section>

      {/* ==================== SECTION 2: 「一键出片」无边框交互演播台 ==================== */}
      <section className="relative mx-auto max-w-[1220px] px-5 py-16 sm:px-10 lg:px-16">
        <div
          aria-hidden="true"
          className="pointer-events-none absolute right-2 top-6 select-none text-[clamp(64px,11vw,140px)] font-black italic tracking-[0.04em] text-transparent will-change-transform"
          style={{
            WebkitTextStroke: '1px rgba(255,255,255,0.055)',
            transform: `translate3d(${parallax.nx * 28}px, 0, 0)`,
          }}
        >
          INSTANT
        </div>

        <div className="relative z-10 mb-8 flex flex-wrap items-end justify-between gap-4">
          <div>
            <div className="mb-2 text-[11px] font-extrabold uppercase tracking-[0.22em] text-[#e5484d]">
              {featuredShowcase.length > 0 ? 'COMMUNITY FEATURED SHOWCASE' : 'FROM MATCH TO MASTERPIECE'}
            </div>
            <h2 className="m-0 text-[clamp(26px,3.6vw,40px)] font-black tracking-[-0.03em] text-white">
              {featuredShowcase.length > 0
                ? '社区精选高光，点一下即刻做同款'
                : '点一下对局，横竖双屏瞬间成型'}
            </h2>
          </div>
          <Link
            to="/showcase"
            data-testid="home-showcase-link"
            className="inline-flex items-center gap-1 text-xs font-semibold text-[#f0b849] no-underline hover:text-[#ffd479]"
          >
            探索全部高光广场 →
          </Link>
        </div>

        <div className="relative z-10 grid grid-cols-1 items-center gap-10 lg:grid-cols-[0.92fr_1.25fr]">
          {/* 左：无框对局流，悬停/点击联动右侧双屏 */}
          <div className="flex flex-col" data-testid="home-showcase-list">
            {showcaseMatches.map((m, idx) => {
              const active = idx === activeMatchIdx;
              return (
                <div
                  key={m.id}
                  onMouseEnter={() => setActiveMatchIdx(idx)}
                  onClick={() => {
                    setActiveMatchIdx(idx);
                    navigate(m.cloneHref);
                  }}
                  role="button"
                  tabIndex={0}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter' || e.key === ' ') {
                      e.preventDefault();
                      navigate(m.cloneHref);
                    }
                  }}
                  className={cn(
                    'group relative flex items-center gap-4 border-b border-white/[0.08] py-4 transition-all cursor-pointer',
                    idx === 0 && 'border-t border-white/[0.08]',
                    active
                      ? 'bg-gradient-to-r from-[#e5484d]/14 via-[#e5484d]/4 to-transparent pl-5 pr-3'
                      : 'px-2 hover:pl-4 hover:bg-white/[0.02]',
                  )}
                >
                  <span
                    className={cn(
                      'absolute left-0 top-[18%] bottom-[18%] w-[2.5px] rounded-full bg-gradient-to-b from-[#e5484d] to-[#f0b849] transition-opacity',
                      active ? 'opacity-100' : 'opacity-0 group-hover:opacity-60',
                    )}
                  />
                  <HeroPortrait heroSlug={m.heroSlug} heroCn={m.heroCn} size="md" />
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center gap-2 text-sm font-extrabold text-white">
                      <span>{m.heroCn}</span>
                      <KdaText kda={m.kda} className="text-xs" />
                    </div>
                    <div className="mt-1 text-xs text-white/60">{m.sub}</div>
                  </div>
                  <span
                    className={cn(
                      'shrink-0 text-xs font-bold text-[#f0b849] transition-all',
                      active ? 'opacity-100 translate-x-0.5' : 'opacity-40 group-hover:opacity-100',
                    )}
                  >
                    一键出片 →
                  </span>
                </div>
              );
            })}
          </div>

          {/* 右：无边框悬浮双屏 3D 视差舞台 */}
          {activeMatch && (
          <div className="relative h-[260px] sm:h-[340px] [perspective:1000px]">
            <div
              className="pointer-events-none absolute inset-6 rounded-full blur-3xl"
              style={{
                background:
                  'radial-gradient(circle, rgba(229,72,77,0.28) 0%, rgba(240,184,73,0.1) 48%, transparent 72%)',
              }}
            />

            {/* 16:9 横屏主视觉 */}
            <div
              className="absolute left-0 top-2 w-[82%] aspect-video overflow-hidden rounded-xl shadow-[0_28px_65px_rgba(0,0,0,0.85)] transition-transform duration-200 ease-out"
              style={{
                transform: `rotateY(${parallax.nx * 6}deg) rotateX(${parallax.ny * -5}deg) translate3d(${parallax.nx * -10}px, ${parallax.ny * -6}px, 0)`,
              }}
            >
              {activeMatch.img16 ? (
                <img
                  src={activeMatch.img16}
                  alt={activeMatch.cap16}
                  className="h-full w-full object-cover"
                />
              ) : (
                <div className="h-full w-full bg-gradient-to-br from-[#161c2c] to-[#08090e]" />
              )}
              <div className="absolute inset-0 bg-gradient-to-t from-[#050608]/90 via-transparent to-transparent" />
              <div className="absolute bottom-3 left-4 right-4">
                <div className="text-[10px] font-extrabold uppercase tracking-[0.12em] text-[#f0b849]">
                  16:9 B站横屏 · <span className="text-[#30d18d]">1080p60</span>
                </div>
                <div className="mt-0.5 text-sm font-bold text-white">{activeMatch.cap16}</div>
              </div>
            </div>

            {/* 9:16 悬浮竖屏手机视角 */}
            <div
              className="absolute bottom-0 right-0 w-[34%] aspect-[9/14] overflow-hidden rounded-2xl shadow-[-16px_22px_54px_rgba(0,0,0,0.92),0_0_32px_rgba(240,184,73,0.22)] transition-transform duration-200 ease-out"
              style={{
                transform: `rotateY(${parallax.nx * 9}deg) rotateX(${parallax.ny * -6}deg) translate3d(${parallax.nx * 14}px, ${parallax.ny * -10}px, 28px)`,
              }}
            >
              {activeMatch.img9 ? (
                <img
                  src={activeMatch.img9}
                  alt={activeMatch.cap9}
                  className="h-full w-full object-cover object-top"
                />
              ) : (
                <div className="h-full w-full bg-gradient-to-br from-[#1b1428] to-[#08090e]" />
              )}
              <div className="absolute inset-x-0 bottom-0 bg-gradient-to-t from-[#050608]/95 via-[#050608]/60 to-transparent px-3 pb-2.5 pt-8 text-[11px] font-extrabold text-[#f0b849]">
                {activeMatch.cap9}
              </div>
            </div>
          </div>
          )}
        </div>
      </section>

      {/* ==================== SECTION 3: 全出血悬停展开电影胶片模板流 ==================== */}
      <section className="py-12">
        <div className="mx-auto mb-6 flex max-w-[1220px] flex-wrap items-end justify-between gap-4 px-5 sm:px-10 lg:px-16">
          <div>
            <div className="mb-2 text-[11px] font-extrabold uppercase tracking-[0.22em] text-[#e5484d]">
              SIGNATURE TEMPLATES
            </div>
            <h2 className="m-0 text-[clamp(26px,3.6vw,38px)] font-black tracking-[-0.03em] text-white">
              同一条母带，{filmSlices.length > 0 ? `${filmSlices.length} 大精选大片风格秒切` : '多款精选大片风格秒切'}
            </h2>
          </div>
          <span className="text-xs text-white/45">
            悬停胶片预览动态实拍 · 点击直达该模板创作
          </span>
        </div>

        <div className="mx-auto flex h-[280px] sm:h-[340px] max-w-[1380px] gap-1.5 px-3 sm:px-6 overflow-x-auto sm:overflow-hidden">
          {filmSlices.map((slice) => {
            const expanded = expandedSliceId === slice.id;
            const isHovered = hoveredSliceId === slice.id;
            return (
              <button
                key={slice.id}
                type="button"
                onMouseEnter={() => {
                  setExpandedSliceId(slice.id);
                  setHoveredSliceId(slice.id);
                }}
                onMouseLeave={() => setHoveredSliceId('')}
                onFocus={() => setExpandedSliceId(slice.id)}
                onClick={() => navigate(`/studio?template=${encodeURIComponent(slice.id)}`)}
                className={cn(
                  'group relative min-w-[160px] sm:min-w-0 overflow-hidden rounded-lg border-0 bg-[#08090e] p-0 text-left transition-all duration-500 ease-[cubic-bezier(0.22,1,0.36,1)] cursor-pointer',
                  expanded
                    ? 'flex-[2.5] brightness-105 saturate-110'
                    : 'flex-1 brightness-[0.72] saturate-[0.88] hover:brightness-95',
                )}
              >
                {isHovered && slice.sampleUrl && !videoFailedMap[`slice-${slice.id}`] ? (
                  <video
                    src={slice.sampleUrl}
                    poster={slice.posterUrl}
                    autoPlay
                    muted
                    loop
                    playsInline
                    onError={() =>
                      setVideoFailedMap((prev) => ({ ...prev, [`slice-${slice.id}`]: true }))
                    }
                    className="h-full w-full object-cover"
                    style={slice.objectPos ? { objectPosition: slice.objectPos } : undefined}
                  />
                ) : (
                  <img
                    src={slice.posterUrl}
                    alt={slice.name}
                    loading="lazy"
                    className={cn(
                      'h-full w-full object-cover transition-transform duration-500',
                      expanded && 'scale-105',
                    )}
                    style={slice.objectPos ? { objectPosition: slice.objectPos } : undefined}
                  />
                )}

                <div className="absolute inset-0 flex flex-col justify-end bg-gradient-to-t from-[#050608]/95 via-[#050608]/25 to-transparent p-4">
                  <div className="flex items-center justify-between gap-2">
                    <span className="whitespace-nowrap text-[10px] font-extrabold uppercase tracking-[0.12em] text-[#f0b849]">
                      {slice.aspectTag}
                    </span>
                    {expanded && (
                      <span className="inline-flex items-center gap-1 rounded-full bg-white/15 px-2.5 py-0.5 text-[10px] font-bold text-white backdrop-blur-md">
                        <Play className="h-2.5 w-2.5 fill-current" /> 选用
                      </span>
                    )}
                  </div>
                  <div className="mt-1 whitespace-nowrap text-lg font-black text-white">
                    {slice.name}
                  </div>
                  <div
                    className={cn(
                      'mt-1 text-xs leading-snug text-white/75 transition-all duration-300',
                      expanded ? 'max-h-14 opacity-100' : 'max-h-0 opacity-0 overflow-hidden',
                    )}
                  >
                    {slice.desc}
                  </div>
                </div>
              </button>
            );
          })}
        </div>
      </section>

      {/* ==================== SECTION 4: 雕塑感核心指标带（纯线条，零方框） ==================== */}
      <section className="mx-auto max-w-[1220px] px-5 py-10 sm:px-10 lg:px-16">
        <div
          className="grid grid-cols-2 md:grid-cols-4 border-y border-white/10 py-8"
          style={{
            borderImage: 'linear-gradient(90deg, transparent, rgba(255,255,255,0.16), transparent) 1',
          }}
        >
          {[
            { num: '0 积分', label: '先预览高光再渲染', note: '10 秒解析整局时间轴', warm: true },
            { num: '128', label: '全英雄中文战绩库', note: '暴走 / 抢盾 / 买活反杀' },
            { num: '3 折', label: '干净母带秒级重剪', note: '换模板免重录直接合成' },
            { num: '1080p60', label: '原生画质 + 剪映草稿', note: '附三端封面与爆款文案' },
          ].map((item, idx) => (
            <div
              key={item.label}
              className={cn(
                'px-4 py-3 sm:px-6',
                idx > 0 && 'md:border-l md:border-white/10',
              )}
            >
              <div
                className={cn(
                  'text-3xl sm:text-4xl font-black tracking-[-0.04em] dm-tnum',
                  item.warm
                    ? 'bg-gradient-to-r from-[#ffd479] to-[#ff613d] bg-clip-text text-transparent'
                    : 'bg-gradient-to-b from-white to-white/55 bg-clip-text text-transparent',
                )}
              >
                {item.num}
              </div>
              <div className="mt-2 text-xs font-bold text-white">{item.label}</div>
              <div className="mt-1 text-[11px] text-white/45">{item.note}</div>
            </div>
          ))}
        </div>
      </section>

      {/* ==================== SECTION 5: 无边框编辑杂志风核心价值 ==================== */}
      <section className="mx-auto grid max-w-[1220px] grid-cols-1 items-center gap-10 px-5 py-14 sm:px-10 lg:grid-cols-[1.1fr_1fr] lg:px-16">
        <div>
          <div className="mb-2 text-[11px] font-extrabold uppercase tracking-[0.22em] text-[#e5484d]">
            BUILT FOR PLAYERS &amp; CREATORS
          </div>
          <h2 className="m-0 text-[clamp(26px,3.6vw,38px)] font-black leading-[1.2] tracking-[-0.03em] text-white">
            不只是录屏工具，
            <br />
            是你的<span className="text-[#f0b849]">专属电竞制片厂</span>。
          </h2>
          <p className="mt-4 max-w-[480px] text-sm leading-relaxed text-white/65">
            无论是开黑群里随手甩一条暴走炫耀，还是刀塔切片 UP 主批量日更抖音与 B 站，从识别、实录、卡点混剪到封面文案，全链路都在云端自动完成。
          </p>
        </div>

        <div className="flex flex-col">
          {[
            {
              idx: '01',
              title: '赛后高杀局自动巡检',
              desc: '创作者月卡后台自动监测近期战绩，打完暴走或高 KDA 胜局即时推送提醒，不错过任何一把天秀。',
            },
            {
              idx: '02',
              title: '一站交付封面 + 爆款文案 + 剪映多轨草稿',
              desc: '成片完成自动产出高对比电竞封面与三端文案，导出 .zip 直接拖进剪映专业版二次精剪。',
            },
            {
              idx: '03',
              title: 'Web 工作台 × 微信小程序双端互通',
              desc: '微信开黑群卡片直达播放、一键存相册，好友代码、成片库与积分权益双端无缝同步。',
            },
          ].map((item, idx) => (
            <div
              key={item.idx}
              className={cn(
                'flex items-baseline gap-4 py-4',
                idx < 2 && 'border-b border-white/[0.08]',
              )}
            >
              <span className="mono text-xs font-extrabold text-[#e5484d]">{item.idx}</span>
              <div>
                <div className="text-sm font-bold text-white">{item.title}</div>
                <p className="mt-1 mb-0 text-xs leading-relaxed text-white/60">{item.desc}</p>
              </div>
            </div>
          ))}
        </div>
      </section>

      {/* ==================== SECTION 6: 落幕地平线光幕 SLOGAN ==================== */}
      <section
        className="relative px-5 py-20 text-center sm:px-10"
        style={{
          background:
            'radial-gradient(70% 95% at 50% 100%, rgba(229,72,77,0.28) 0%, rgba(240,184,73,0.08) 42%, transparent 72%)',
        }}
      >
        <h2 className="m-0 text-[clamp(32px,5vw,52px)] font-black tracking-[-0.03em] text-white">
          打完这把，直接出片。
        </h2>
        <p className="mt-3 mb-8 text-sm text-white/65">
          每日免费体验额度 · 新用户注册即赠积分 · 失败任务 100% 自动退还
        </p>
        <div className="flex flex-wrap items-center justify-center gap-5">
          <Link
            to="/studio"
            className="inline-flex items-center gap-2 rounded-full bg-gradient-to-r from-[#e5484d] to-[#ff5b37] px-8 py-3.5 text-sm font-bold text-white no-underline shadow-[0_0_32px_rgba(229,72,77,0.48)] transition hover:scale-[1.02] hover:brightness-110"
          >
            立即免费一键出片
            <ArrowRight className="h-4 w-4" />
          </Link>
          <Link
            to="/billing"
            className="inline-flex items-center gap-1 text-sm font-semibold text-[#f0b849] no-underline hover:text-[#ffd479]"
          >
            查看会员与积分方案 →
          </Link>
        </div>
      </section>

      <footer className="border-t border-white/[0.06] px-5 py-6 text-xs text-white/40 sm:px-10">
        <div className="mx-auto flex max-w-[1220px] flex-wrap items-center justify-between gap-3">
          <span>© 2026 DOTAMOMENT</span>
          <span>DOTA 2 自动化高光视频引擎 · Web 创作台 × 微信小程序 · 微信支付安全保障</span>
        </div>
      </footer>
    </div>
  );
}

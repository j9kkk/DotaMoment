import { Award, Eye, Film, Flame, Heart, ImageDown, Sparkles, Trophy } from 'lucide-react';
import { useCallback, useEffect, useState } from 'react';
import { Link } from 'react-router-dom';
import { trackEvent } from '../api/analytics';
import { getCreatorRecap } from '../api/creator';
import { useAuth } from '../context/AuthContext';
import type { CreatorRecapResponse } from '../types/api';
import { downloadCanvasDataURL, generateRecapPosterPNG } from '../utils/posterCanvas';
import { HeroPortrait } from './HeroPortrait';

type RecapPeriod = 7 | 30 | 0;

const PERIOD_OPTIONS: Array<{ days: RecapPeriod; label: string }> = [
  { days: 7, label: '7天' },
  { days: 30, label: '30天' },
  { days: 0, label: '全部' },
];

export function CreatorRecapCard() {
  const { auth } = useAuth();
  const [days, setDays] = useState<RecapPeriod>(30);
  const [recap, setRecap] = useState<CreatorRecapResponse | null>(null);
  const [loading, setLoading] = useState(false);
  const [exporting, setExporting] = useState(false);

  const loadRecap = useCallback(async (period: RecapPeriod) => {
    setLoading(true);
    try {
      const data = await getCreatorRecap(period);
      if (data && typeof data.total_jobs === 'number') {
        setRecap(data);
      } else {
        setRecap(null);
      }
    } catch {
      setRecap(null);
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    if (!auth.authenticated) {
      setRecap(null);
      return;
    }
    void loadRecap(days);
  }, [auth.authenticated, days, loadRecap]);

  if (!auth.authenticated || (!loading && !recap)) {
    return null;
  }

  const periodLabel = PERIOD_OPTIONS.find((p) => p.days === days)?.label || '30天';
  const topHeroes = Array.isArray(recap?.top_heroes) ? recap!.top_heroes.slice(0, 3) : [];
  const topClips = Array.isArray(recap?.top_clips) ? recap!.top_clips.slice(0, 3) : [];

  const handleExportCard = async () => {
    if (!recap || exporting) return;
    setExporting(true);
    try {
      const referralUrl = auth.user?.referral_code
        ? `${window.location.origin}/?ref=${auth.user.referral_code}`
        : window.location.origin;
      const { dataUrl, filename } = await generateRecapPosterPNG({
        nickname: auth.user?.nickname || auth.user?.email || 'Dota 2 创作者',
        periodLabel,
        recap,
        referralUrl,
      });
      downloadCanvasDataURL(dataUrl, filename);
      trackEvent({
        event_name: 'poster_download',
        source: 'web',
        meta: { kind: 'recap', days },
      });
    } finally {
      setExporting(false);
    }
  };

  return (
    <section
      className="card mb-5 border-[#f0b849]/25 bg-gradient-to-br from-[#16131f]/95 via-[#0e1018] to-[#0a0c12]"
      data-testid="creator-recap-card"
      aria-label="我的高光生涯回顾"
    >
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex items-center gap-2">
          <Trophy className="h-4 w-4 text-[#f0b849]" />
          <h2 className="m-0 text-base font-extrabold text-white">我的高光生涯回顾</h2>
          {recap?.favorite_template?.template_id && (
            <span className="pill neutral text-[11px]">
              最爱模板：{recap.favorite_template.template_id}
            </span>
          )}
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <div className="filter-tabs !mb-0" role="tablist" aria-label="回顾统计周期">
            {PERIOD_OPTIONS.map((opt) => (
              <button
                key={opt.days}
                type="button"
                role="tab"
                aria-selected={days === opt.days}
                data-testid={`recap-period-${opt.days}`}
                className={`filter-tab !py-1 !text-xs${days === opt.days ? ' active' : ''}`}
                onClick={() => setDays(opt.days)}
              >
                {opt.label}
              </button>
            ))}
          </div>

          <button
            type="button"
            disabled={exporting || !recap}
            data-testid="recap-export-card-btn"
            onClick={() => void handleExportCard()}
            className="dm-btn gold sm"
          >
            <ImageDown className="h-3.5 w-3.5" />
            {exporting ? '生成名片中…' : '导出高光名片'}
          </button>
        </div>
      </div>

      {loading && !recap ? (
        <div className="py-6 text-center text-xs text-white/55">正在统计你的高光生涯数据…</div>
      ) : recap ? (
        <div className="mt-4 space-y-4">
          {/* KPI Strip */}
          <div className="grid grid-cols-2 gap-3 sm:grid-cols-4" data-testid="recap-kpi-strip">
            <div className="rounded-xl border border-white/8 bg-[#090b12] px-3.5 py-2.5">
              <div className="flex items-center gap-1 text-[11px] text-white/55">
                <Film className="h-3 w-3 text-[#38bdf8]" />
                总成片
              </div>
              <div className="mt-1 text-xl font-black text-white dm-tnum">
                {recap.done_jobs}
                <span className="ml-1 text-xs font-normal text-white/45">
                  / {recap.total_jobs} 任务
                </span>
              </div>
            </div>

            <div className="rounded-xl border border-white/8 bg-[#090b12] px-3.5 py-2.5">
              <div className="flex items-center gap-1 text-[11px] text-white/55">
                <Sparkles className="h-3 w-3 text-[#f0b849]" />
                总高光
              </div>
              <div className="mt-1 text-xl font-black text-[#f0b849] dm-tnum">
                {recap.total_clips}
              </div>
            </div>

            <div className="rounded-xl border border-white/8 bg-[#090b12] px-3.5 py-2.5">
              <div className="flex items-center gap-1 text-[11px] text-white/55">
                <Heart className="h-3 w-3 text-[#ff6b68]" />
                总获赞
              </div>
              <div className="mt-1 text-xl font-black text-[#ff8a87] dm-tnum">
                {recap.total_likes}
              </div>
            </div>

            <div className="rounded-xl border border-white/8 bg-[#090b12] px-3.5 py-2.5">
              <div className="flex items-center gap-1 text-[11px] text-white/55">
                <Eye className="h-3 w-3 text-[#30d18d]" />
                总浏览
              </div>
              <div className="mt-1 text-xl font-black text-[#30d18d] dm-tnum">
                {recap.total_views}
              </div>
            </div>
          </div>

          {/* Top 3 本命英雄 & Top 3 名场面 */}
          {(topHeroes.length > 0 || topClips.length > 0) && (
            <div className="grid grid-cols-1 gap-3 lg:grid-cols-2">
              <div className="rounded-xl border border-white/8 bg-[#090b12] p-3.5">
                <div className="mb-2.5 flex items-center gap-1.5 text-xs font-bold text-white">
                  <Award className="h-3.5 w-3.5 text-[#f0b849]" />
                  Top 3 本命英雄
                </div>
                {topHeroes.length === 0 ? (
                  <div className="text-xs text-white/45">该周期暂无成片英雄数据</div>
                ) : (
                  <div className="space-y-2" data-testid="recap-top-heroes">
                    {topHeroes.map((h, idx) => {
                      const winRate = h.count > 0 ? Math.round((h.wins / h.count) * 100) : 0;
                      return (
                        <div
                          key={`${h.hero_name || h.hero_cn}-${idx}`}
                          className="flex items-center justify-between gap-2 rounded-lg border border-white/[0.06] bg-white/[0.02] px-2.5 py-1.5 text-xs"
                        >
                          <div className="flex items-center gap-2">
                            <span className="mono font-bold text-[#f0b849]">#{idx + 1}</span>
                            <HeroPortrait heroName={h.hero_name} heroCn={h.hero_cn} size="sm" />
                            <span className="font-bold text-white">{h.hero_cn || h.hero_name}</span>
                          </div>
                          <div className="flex items-center gap-2 text-[11px] text-white/65 dm-tnum">
                            <span>{h.count} 场</span>
                            <span className="text-[#30d18d]">胜率 {winRate}%</span>
                            <span>均 {Number(h.avg_kills || 0).toFixed(1)} 杀</span>
                          </div>
                        </div>
                      );
                    })}
                  </div>
                )}
              </div>

              <div className="rounded-xl border border-white/8 bg-[#090b12] p-3.5">
                <div className="mb-2.5 flex items-center gap-1.5 text-xs font-bold text-white">
                  <Flame className="h-3.5 w-3.5 text-[#e5484d]" />
                  Top 3 名场面
                </div>
                {topClips.length === 0 ? (
                  <div className="text-xs text-white/45">该周期暂无高光名场面记录</div>
                ) : (
                  <div className="space-y-2" data-testid="recap-top-clips">
                    {topClips.map((c, idx) => (
                      <Link
                        key={`${c.job_id}-${idx}`}
                        to={`/share/${encodeURIComponent(c.job_id)}`}
                        className="flex items-center justify-between gap-2 rounded-lg border border-white/[0.06] bg-white/[0.02] px-2.5 py-2 text-xs text-white no-underline transition hover:border-[#f0b849]/35"
                      >
                        <div className="min-w-0">
                          <div className="flex items-center gap-1.5 font-bold">
                            <span className="text-white">{c.hero_cn}</span>
                            <span className="pill gold !px-1.5 !py-0 !text-[10px]">
                              {c.label_cn}
                            </span>
                          </div>
                          {c.summary && (
                            <div className="mt-0.5 truncate text-[11px] text-white/55">
                              {c.summary}
                            </div>
                          )}
                        </div>
                        <span className="mono shrink-0 text-[11px] font-bold text-[#f0b849]">
                          {Math.round(c.score)} 分
                        </span>
                      </Link>
                    ))}
                  </div>
                )}
              </div>
            </div>
          )}
        </div>
      ) : null}
    </section>
  );
}

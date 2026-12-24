import { Music, Square, Volume2, VolumeX } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import { cn } from '../utils/cn';

export interface BgmOption {
  value: string;
  label: string;
  desc: string;
  track?: string;
}

export const BGM_OPTIONS: BgmOption[] = [
  { value: '', label: '跟随模板', desc: '使用所选模板内置节奏' },
  { value: 'epic', label: '史诗电竞', desc: '宏大交响电音，适合团战翻盘', track: 'epic' },
  { value: 'edm', label: '电音高燃', desc: '强鼓点电子节拍，适合快剪连杀', track: 'edm' },
  { value: 'hype', label: '节奏卡点', desc: '重低音强踩点，适合高能混剪', track: 'hype' },
  { value: 'none', label: '纯游戏原声', desc: '保留原汁原味击杀播报与技能音效' },
];

// 与 templates/*/template.yaml 中 audio.bgm_file 保持一致，供“跟随模板”时直接试听
const TEMPLATE_DEFAULT_BGM: Record<string, string> = {
  'cinema-combat-16x9': 'epic',
  'combat-rush-9x16': 'edm',
  'phonk-montage-9x16': '',
  'vertical-hype-9x16': '',
};

interface BgmPickerProps {
  value: string;
  selectedTemplateId?: string;
  defaultBgm?: string;
  onChange: (next: string) => void;
}

export function BgmPicker({ value, selectedTemplateId, defaultBgm, onChange }: BgmPickerProps) {
  const audioRef = useRef<HTMLAudioElement | null>(null);
  const [playingRowKey, setPlayingRowKey] = useState<string>('');
  const [progressPct, setProgressPct] = useState<number>(0);
  const [audioErr, setAudioErr] = useState<string>('');

  const stopAudio = () => {
    const a = audioRef.current;
    if (a) {
      a.pause();
      a.currentTime = 0;
    }
    setPlayingRowKey('');
    setProgressPct(0);
  };

  useEffect(() => {
    const onMediaPlay = (ev: Event) => {
      const detail = (ev as CustomEvent<{ source?: string }>).detail;
      if (detail?.source && detail.source !== 'bgm') {
        stopAudio();
      }
    };
    window.addEventListener('dm:media-play', onMediaPlay);
    return () => {
      window.removeEventListener('dm:media-play', onMediaPlay);
      if (audioRef.current) {
        audioRef.current.pause();
        audioRef.current.src = '';
        audioRef.current = null;
      }
    };
  }, []);

  const togglePreview = (rowKey: string, trackKey: string) => {
    if (!trackKey) return;
    setAudioErr('');

    if (playingRowKey === rowKey) {
      stopAudio();
      return;
    }

    stopAudio();
    window.dispatchEvent(new CustomEvent('dm:media-play', { detail: { source: 'bgm' } }));
    const url = `/api/assets/bgm/${encodeURIComponent(trackKey)}.mp3`;
    try {
      const audio = new Audio(url);
      audioRef.current = audio;
      audio.volume = 0.7;

      audio.ontimeupdate = () => {
        if (audio.duration && Number.isFinite(audio.duration)) {
          setProgressPct(Math.min(100, (audio.currentTime / audio.duration) * 100));
        }
      };
      audio.onended = () => {
        setPlayingRowKey('');
        setProgressPct(0);
      };
      audio.onerror = () => {
        setPlayingRowKey('');
        setProgressPct(0);
        setAudioErr('试听音频加载失败，请确认服务端素材可用');
      };

      setPlayingRowKey(rowKey);
      const p = audio.play();
      if (p && typeof p.catch === 'function') {
        p.catch(() => {
          setPlayingRowKey('');
          setProgressPct(0);
          setAudioErr('浏览器拦截了自动播放，请再次点击试听');
        });
      }
    } catch {
      setPlayingRowKey('');
      setAudioErr('当前环境不支持音频试听');
    }
  };

  const templateTrack =
    typeof defaultBgm === 'string'
      ? defaultBgm === 'none'
        ? ''
        : defaultBgm
      : selectedTemplateId
        ? TEMPLATE_DEFAULT_BGM[selectedTemplateId] || ''
        : '';

  return (
    <div data-testid="bgm-picker" className="relative">
      <div className="mb-1.5 flex items-center justify-between gap-2">
        <label htmlFor="bgm" className="!mb-0 inline-flex items-center gap-1.5">
          <Music className="h-3.5 w-3.5 text-[#f0b849]" />
          <span>背景音乐（BGM）</span>
        </label>
        {playingRowKey && (
          <button
            type="button"
            onClick={stopAudio}
            className="inline-flex items-center gap-1 border-0 bg-transparent p-0 text-[11px] font-semibold text-[#ff8585] hover:text-white cursor-pointer"
          >
            <Square className="h-2.5 w-2.5 fill-current" />
            停止试听
          </button>
        )}
      </div>

      {/* 隐藏同步 select，保持无障碍标签与表单语义 */}
      <select
        id="bgm"
        name="bgm"
        value={value}
        onChange={(e) => onChange(e.target.value)}
        className="sr-only"
      >
        {BGM_OPTIONS.map((opt) => (
          <option key={opt.value} value={opt.value}>
            {opt.label}
          </option>
        ))}
      </select>

      <div className="grid grid-cols-1 gap-1.5">
        {BGM_OPTIONS.map((opt) => {
          const rowKey = opt.value || '__auto__';
          const isSelected = value === opt.value;
          const previewKey = opt.value === '' ? templateTrack : opt.track || '';
          const isPlaying = Boolean(previewKey) && playingRowKey === rowKey;
          const isMute = opt.value === 'none';

          return (
            <div
              key={opt.value || 'auto'}
              data-bgm-row={opt.value || 'auto'}
              data-playing={isPlaying ? 'true' : 'false'}
              className={cn(
                'relative flex items-center justify-between gap-2 overflow-hidden rounded-lg border px-2.5 py-2 transition',
                isSelected
                  ? 'border-[#e5484d]/60 bg-[#e5484d]/10'
                  : 'border-white/8 bg-[#08090e] hover:border-white/20',
              )}
            >
              {/* 试听进度底纹 */}
              {isPlaying && (
                <div
                  className="pointer-events-none absolute inset-y-0 left-0 bg-[#f0b849]/12 transition-all duration-200"
                  style={{ width: `${progressPct}%` }}
                />
              )}

              <button
                type="button"
                onClick={() => onChange(opt.value)}
                className="relative z-10 flex min-w-0 flex-1 items-center gap-2 border-0 bg-transparent p-0 text-left cursor-pointer"
              >
                <span
                  className={cn(
                    'h-2 w-2 shrink-0 rounded-full',
                    isSelected ? 'bg-[#e5484d] shadow-[0_0_8px_#e5484d]' : 'bg-white/20',
                  )}
                />
                <div className="min-w-0 flex-1">
                  <div className="flex items-center gap-1.5 text-xs font-semibold text-white">
                    <span>{opt.label}</span>
                    {opt.value === '' && templateTrack && (
                      <span className="text-[10px] font-normal text-white/45">
                        ({BGM_OPTIONS.find((x) => x.value === templateTrack)?.label || templateTrack})
                      </span>
                    )}
                  </div>
                  <div className="truncate text-[10px] text-white/45">{opt.desc}</div>
                </div>
              </button>

              {previewKey ? (
                <button
                  type="button"
                  onClick={() => togglePreview(rowKey, previewKey)}
                  aria-label={isPlaying ? `暂停试听 ${opt.label}` : `试听 ${opt.label}`}
                  title={isPlaying ? '暂停试听' : `试听 ${opt.label}`}
                  className={cn(
                    'relative z-10 inline-flex h-7 shrink-0 items-center gap-1 rounded-md border px-2 text-[11px] font-semibold transition cursor-pointer',
                    isPlaying
                      ? 'border-[#f0b849]/50 bg-[#f0b849]/15 text-[#f0b849]'
                      : 'border-white/10 bg-white/[0.04] text-white/75 hover:border-white/25 hover:text-white',
                  )}
                >
                  {isPlaying ? (
                    <>
                      <Square className="h-2.5 w-2.5 fill-current" />
                      <span>停止</span>
                    </>
                  ) : (
                    <>
                      <Volume2 className="h-3 w-3" />
                      <span>试听</span>
                    </>
                  )}
                </button>
              ) : isMute ? (
                <span className="relative z-10 pr-1 text-white/30" aria-hidden="true">
                  <VolumeX className="h-3.5 w-3.5" />
                </span>
              ) : null}
            </div>
          );
        })}
      </div>

      {audioErr && (
        <div className="mt-1.5 text-[11px] text-[#ff9390]" role="alert">
          {audioErr}
        </div>
      )}
    </div>
  );
}

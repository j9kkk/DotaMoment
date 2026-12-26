import { useCallback, useEffect, useRef, useState } from 'react';

export interface BgmPreviewTarget {
  rowKey: string;
  trackId: string;
  url?: string;
}

export interface UseBgmPlayerOptions {
  /** 当前已选中的 bgm 值（''=跟随模板, 'none'=纯游戏原声, 其他=曲目 ID） */
  activeValue: string;
  /** 当前模板默认 BGM 的 trackId（无或 'none' 时传 ''） */
  templateTrackId: string;
}

export interface BgmPlayerController {
  playingRowKey: string;
  playingTrackId: string;
  isPlaying: boolean;
  currentTime: number;
  duration: number;
  progressPct: number;
  audioError: string;
  togglePreview: (target: BgmPreviewTarget) => void;
  stopAudio: () => void;
  seekToRatio: (ratio: number) => void;
  setScrubbing: (scrubbing: boolean, previewRatio?: number) => void;
  reconcileOnModalClose: (selectedValue: string, templateTrackId: string) => void;
  reconcileOnSelect: (nextValue: string, templateTrackId: string) => void;
}

const AUDIO_LOAD_ERROR = '试听音频加载失败，请确认服务端素材可用';
const AUDIO_AUTOPLAY_ERROR = '浏览器拦截了自动播放，请再次点击试听';
const AUDIO_UNSUPPORTED_ERROR = '当前环境不支持音频试听';
const DEFAULT_AUDIO_VOLUME = 0.7;

function normalizeTemplateTrackId(templateTrackId: string): string {
  const trimmed = templateTrackId.trim();
  return trimmed && trimmed !== 'none' ? trimmed : '';
}

export function resolveEffectiveTrackId(selectedValue: string, templateTrackId: string): string {
  if (selectedValue === '') {
    return normalizeTemplateTrackId(templateTrackId);
  }
  if (selectedValue === 'none') {
    return '';
  }
  return selectedValue.trim();
}

function isValidDuration(value: number): boolean {
  return Number.isFinite(value) && value > 0;
}

function clampRatio(ratio: number): number {
  return Math.min(1, Math.max(0, ratio));
}

export function useBgmPlayer(options: UseBgmPlayerOptions): BgmPlayerController {
  const { activeValue, templateTrackId } = options;
  const normalizedTemplateTrackId = normalizeTemplateTrackId(templateTrackId);

  const audioRef = useRef<HTMLAudioElement | null>(null);
  const playbackSeqRef = useRef<number>(0);
  const playingRowKeyRef = useRef<string>('');
  const playingTrackIdRef = useRef<string>('');
  const durationRef = useRef<number>(0);
  const scrubbingRef = useRef<boolean>(false);

  const prevActiveValueRef = useRef<string>(activeValue);
  const prevTemplateTrackIdRef = useRef<string>(normalizedTemplateTrackId);

  const [playingRowKey, setPlayingRowKey] = useState<string>('');
  const [playingTrackId, setPlayingTrackId] = useState<string>('');
  const [currentTime, setCurrentTime] = useState<number>(0);
  const [duration, setDuration] = useState<number>(0);
  const [progressPct, setProgressPct] = useState<number>(0);
  const [audioError, setAudioError] = useState<string>('');

  const teardownAudio = useCallback(() => {
    playbackSeqRef.current += 1;
    const audio = audioRef.current;
    if (audio) {
      audio.ontimeupdate = null;
      audio.onended = null;
      audio.onerror = null;
      audio.onloadedmetadata = null;
      try {
        audio.pause();
      } catch {
        // 忽略非完整媒体环境中的 pause 异常
      }
      try {
        audio.currentTime = 0;
      } catch {
        // 忽略未就绪音频重置 currentTime 抛出的异常
      }
      try {
        audio.src = '';
      } catch {
        // 忽略清理 src 时的异常
      }
      audioRef.current = null;
    }
  }, []);

  const resetPlaybackState = useCallback(() => {
    playingRowKeyRef.current = '';
    playingTrackIdRef.current = '';
    durationRef.current = 0;
    scrubbingRef.current = false;
    setPlayingRowKey('');
    setPlayingTrackId('');
    setCurrentTime(0);
    setDuration(0);
    setProgressPct(0);
  }, []);

  const stopAudio = useCallback(() => {
    teardownAudio();
    resetPlaybackState();
  }, [resetPlaybackState, teardownAudio]);

  // 监听全局媒体互斥事件，并在卸载时移除监听与清理音频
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
      teardownAudio();
      playingRowKeyRef.current = '';
      playingTrackIdRef.current = '';
      durationRef.current = 0;
      scrubbingRef.current = false;
    };
  }, [stopAudio, teardownAudio]);

  // 外部状态变更止音防线 1：activeValue 外部变更且与当前播放曲目不一致时自动止音（含切静音、应用预设切曲）
  useEffect(() => {
    const prevActive = prevActiveValueRef.current;
    prevActiveValueRef.current = activeValue;
    if (prevActive === activeValue || !playingTrackIdRef.current) {
      return;
    }
    const nextEffective = resolveEffectiveTrackId(activeValue, normalizedTemplateTrackId);
    if (!nextEffective || playingTrackIdRef.current !== nextEffective) {
      stopAudio();
    }
  }, [activeValue, normalizedTemplateTrackId, stopAudio]);

  // 外部状态变更止音防线 2：跟随模板时 templateTrackId 变更且正在播放旧模板曲时自动止音
  useEffect(() => {
    const prevTpl = prevTemplateTrackIdRef.current;
    prevTemplateTrackIdRef.current = normalizedTemplateTrackId;
    if (prevTpl === normalizedTemplateTrackId) {
      return;
    }
    if (activeValue !== '' || !playingTrackIdRef.current) {
      return;
    }
    const isPlayingOldTemplateTrack =
      playingRowKeyRef.current === '__auto__' ||
      (Boolean(prevTpl) && playingTrackIdRef.current === prevTpl);
    if (isPlayingOldTemplateTrack) {
      stopAudio();
    }
  }, [activeValue, normalizedTemplateTrackId, stopAudio]);

  const togglePreview = useCallback(
    (target: BgmPreviewTarget) => {
      const trackId = target.trackId.trim();
      if (!trackId) return;

      setAudioError('');

      if (playingRowKeyRef.current === target.rowKey && playingTrackIdRef.current === trackId) {
        stopAudio();
        return;
      }

      stopAudio();
      window.dispatchEvent(new CustomEvent('dm:media-play', { detail: { source: 'bgm' } }));

      const url = target.url || `/api/assets/bgm/${encodeURIComponent(trackId)}`;
      const seq = playbackSeqRef.current + 1;
      playbackSeqRef.current = seq;

      try {
        const audio = new Audio(url);
        audioRef.current = audio;
        audio.volume = DEFAULT_AUDIO_VOLUME;

        const isCurrent = () => audioRef.current === audio && playbackSeqRef.current === seq;

        audio.onloadedmetadata = () => {
          if (!isCurrent()) return;
          if (isValidDuration(audio.duration)) {
            durationRef.current = audio.duration;
            setDuration(audio.duration);
          }
        };

        audio.ontimeupdate = () => {
          if (!isCurrent()) return;
          const validDuration = isValidDuration(audio.duration);
          if (validDuration) {
            durationRef.current = audio.duration;
            setDuration(audio.duration);
          }
          if (scrubbingRef.current) return;
          const nextTime =
            Number.isFinite(audio.currentTime) && audio.currentTime >= 0 ? audio.currentTime : 0;
          setCurrentTime(nextTime);
          if (validDuration) {
            setProgressPct(Math.min(100, Math.max(0, (nextTime / audio.duration) * 100)));
          }
        };

        audio.onended = () => {
          if (!isCurrent()) return;
          stopAudio();
        };

        audio.onerror = () => {
          if (!isCurrent()) return;
          teardownAudio();
          resetPlaybackState();
          setAudioError(AUDIO_LOAD_ERROR);
        };

        playingRowKeyRef.current = target.rowKey;
        playingTrackIdRef.current = trackId;
        setPlayingRowKey(target.rowKey);
        setPlayingTrackId(trackId);

        const playPromise = audio.play();
        if (playPromise && typeof playPromise.catch === 'function') {
          playPromise.catch(() => {
            if (!isCurrent()) return;
            teardownAudio();
            resetPlaybackState();
            setAudioError(AUDIO_AUTOPLAY_ERROR);
          });
        }
      } catch {
        teardownAudio();
        resetPlaybackState();
        setAudioError(AUDIO_UNSUPPORTED_ERROR);
      }
    },
    [resetPlaybackState, stopAudio, teardownAudio],
  );

  const seekToRatio = useCallback((ratio: number) => {
    if (Number.isNaN(ratio)) return;
    const audio = audioRef.current;
    if (!audio || !isValidDuration(audio.duration)) return;

    const clamped = clampRatio(ratio);
    const nextTime = clamped * audio.duration;
    try {
      audio.currentTime = nextTime;
    } catch {
      return;
    }

    durationRef.current = audio.duration;
    setDuration(audio.duration);
    setCurrentTime(nextTime);
    setProgressPct(clamped * 100);
  }, []);

  const setScrubbing = useCallback((scrubbing: boolean, previewRatio?: number) => {
    scrubbingRef.current = scrubbing;
    if (!scrubbing) return;
    if (typeof previewRatio !== 'number' || Number.isNaN(previewRatio)) return;

    const audio = audioRef.current;
    const effectiveDuration =
      audio && isValidDuration(audio.duration) ? audio.duration : durationRef.current;
    if (!audio || !isValidDuration(effectiveDuration)) return;

    const clamped = clampRatio(previewRatio);
    setProgressPct(clamped * 100);
    setCurrentTime(clamped * effectiveDuration);
  }, []);

  const reconcileOnModalClose = useCallback(
    (selectedValue: string, nextTemplateTrackId: string) => {
      const currentTrackId = playingTrackIdRef.current;
      if (!currentTrackId) return;

      const trimmedSelected = selectedValue.trim();
      const effectiveTrackId = resolveEffectiveTrackId(trimmedSelected, nextTemplateTrackId);
      if (effectiveTrackId && currentTrackId === effectiveTrackId) {
        const normalizedRowKey = trimmedSelected === '' ? '__auto__' : effectiveTrackId;
        playingRowKeyRef.current = normalizedRowKey;
        setPlayingRowKey(normalizedRowKey);
        return;
      }

      stopAudio();
    },
    [stopAudio],
  );

  const reconcileOnSelect = useCallback(
    (nextValue: string, nextTemplateTrackId: string) => {
      const currentTrackId = playingTrackIdRef.current;
      if (!currentTrackId) return;

      const trimmedNext = nextValue.trim();
      const nextEffectiveTrackId = resolveEffectiveTrackId(trimmedNext, nextTemplateTrackId);
      if (nextEffectiveTrackId && currentTrackId === nextEffectiveTrackId) {
        const nextRowKey = trimmedNext === '' ? '__auto__' : nextEffectiveTrackId;
        playingRowKeyRef.current = nextRowKey;
        setPlayingRowKey(nextRowKey);
        return;
      }

      stopAudio();
    },
    [stopAudio],
  );

  return {
    playingRowKey,
    playingTrackId,
    isPlaying: Boolean(playingTrackId),
    currentTime,
    duration,
    progressPct,
    audioError,
    togglePreview,
    stopAudio,
    seekToRatio,
    setScrubbing,
    reconcileOnModalClose,
    reconcileOnSelect,
  };
}

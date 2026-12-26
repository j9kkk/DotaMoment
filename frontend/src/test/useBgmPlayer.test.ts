import { act, renderHook } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  resolveEffectiveTrackId,
  useBgmPlayer,
  type UseBgmPlayerOptions,
} from '../hooks/useBgmPlayer';

interface Deferred<T> {
  promise: Promise<T>;
  resolve: (value: T | PromiseLike<T>) => void;
  reject: (reason?: unknown) => void;
}

function createDeferred<T = void>(): Deferred<T> {
  let resolve!: (value: T | PromiseLike<T>) => void;
  let reject!: (reason?: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

class MockAudio {
  src: string;
  volume = 1;
  duration = Number.NaN;
  private _currentTime = 0;
  throwOnSetCurrentTime = false;

  ontimeupdate: ((ev?: Event) => void) | null = null;
  onended: ((ev?: Event) => void) | null = null;
  onerror: ((ev?: Event) => void) | null = null;
  onloadedmetadata: ((ev?: Event) => void) | null = null;

  pause = vi.fn();
  play: ReturnType<typeof vi.fn<() => Promise<void>>>;

  constructor(src = '', playImpl?: () => Promise<void>) {
    this.src = src;
    this.play = vi.fn(playImpl ?? (() => Promise.resolve()));
  }

  get currentTime(): number {
    return this._currentTime;
  }

  set currentTime(val: number) {
    if (this.throwOnSetCurrentTime) {
      throw new Error('currentTime not writable');
    }
    this._currentTime = val;
  }
}

describe('useBgmPlayer', () => {
  const originalAudio = globalThis.Audio;
  let createdAudios: MockAudio[] = [];
  let nextPlayImpl: (() => Promise<void>) | undefined;

  beforeEach(() => {
    createdAudios = [];
    nextPlayImpl = undefined;

    const AudioMock = vi.fn().mockImplementation((url?: string) => {
      const impl = nextPlayImpl;
      nextPlayImpl = undefined;
      const instance = new MockAudio(url, impl);
      createdAudios.push(instance);
      return instance;
    });

    vi.stubGlobal('Audio', AudioMock);
  });

  afterEach(() => {
    vi.stubGlobal('Audio', originalAudio);
  });

  describe('resolveEffectiveTrackId', () => {
    it('resolves template, none, and explicit track IDs properly', () => {
      expect(resolveEffectiveTrackId('', 'epic')).toBe('epic');
      expect(resolveEffectiveTrackId('', '')).toBe('');
      expect(resolveEffectiveTrackId('', 'none')).toBe('');
      expect(resolveEffectiveTrackId('none', 'epic')).toBe('');
      expect(resolveEffectiveTrackId('edm', 'epic')).toBe('edm');
    });
  });

  describe('basic playback, URL fallback, volume, and error handling', () => {
    it('ignores empty trackId without creating Audio or dispatching events', () => {
      const mediaEvents: Event[] = [];
      const listener = (ev: Event) => mediaEvents.push(ev);
      window.addEventListener('dm:media-play', listener);

      const { result } = renderHook(() =>
        useBgmPlayer({ activeValue: '', templateTrackId: '' }),
      );

      act(() => {
        result.current.togglePreview({ rowKey: '__auto__', trackId: '' });
        result.current.togglePreview({ rowKey: '__auto__', trackId: '   ' });
      });

      expect(createdAudios).toHaveLength(0);
      expect(mediaEvents).toHaveLength(0);
      expect(result.current.isPlaying).toBe(false);

      window.removeEventListener('dm:media-play', listener);
    });

    it('uses explicit url or falls back to /api/assets/bgm/<encodedId>, sets volume=0.7, and toggles off on second click', () => {
      const { result } = renderHook(() =>
        useBgmPlayer({ activeValue: '', templateTrackId: 'epic' }),
      );

      act(() => {
        result.current.togglePreview({
          rowKey: 'custom',
          trackId: 'track/with space',
        });
      });

      expect(createdAudios).toHaveLength(1);
      expect(createdAudios[0].src).toBe('/api/assets/bgm/track%2Fwith%20space');
      expect(createdAudios[0].volume).toBe(0.7);
      expect(result.current.isPlaying).toBe(true);
      expect(result.current.playingRowKey).toBe('custom');
      expect(result.current.playingTrackId).toBe('track/with space');

      // Toggle off same target
      act(() => {
        result.current.togglePreview({
          rowKey: 'custom',
          trackId: 'track/with space',
        });
      });

      expect(createdAudios).toHaveLength(1);
      expect(createdAudios[0].pause).toHaveBeenCalledTimes(1);
      expect(createdAudios[0].src).toBe('');
      expect(result.current.isPlaying).toBe(false);
      expect(result.current.playingRowKey).toBe('');
      expect(result.current.playingTrackId).toBe('');

      // Explicit URL takes priority
      act(() => {
        result.current.togglePreview({
          rowKey: 'edm',
          trackId: 'edm',
          url: 'https://cdn.example.com/edm.mp3',
        });
      });

      expect(createdAudios).toHaveLength(2);
      expect(createdAudios[1].src).toBe('https://cdn.example.com/edm.mp3');
    });

    it('resets state on natural playback end (onended)', () => {
      const { result } = renderHook(() =>
        useBgmPlayer({ activeValue: 'epic', templateTrackId: '' }),
      );

      act(() => {
        result.current.togglePreview({ rowKey: 'epic', trackId: 'epic' });
      });

      const audio = createdAudios[0];
      audio.duration = 100;
      audio.currentTime = 50;
      act(() => {
        audio.ontimeupdate?.();
      });
      expect(result.current.progressPct).toBe(50);

      act(() => {
        audio.onended?.();
      });

      expect(result.current.isPlaying).toBe(false);
      expect(result.current.playingRowKey).toBe('');
      expect(result.current.playingTrackId).toBe('');
      expect(result.current.currentTime).toBe(0);
      expect(result.current.duration).toBe(0);
      expect(result.current.progressPct).toBe(0);
      expect(audio.src).toBe('');
    });

    it('reports load error, autoplay error, and unsupported environment error with expected messages', async () => {
      const { result } = renderHook(() =>
        useBgmPlayer({ activeValue: 'epic', templateTrackId: '' }),
      );

      // 1. Load error via onerror
      act(() => {
        result.current.togglePreview({ rowKey: 'epic', trackId: 'epic' });
      });
      act(() => {
        createdAudios[0].onerror?.();
      });
      expect(result.current.isPlaying).toBe(false);
      expect(result.current.audioError).toBe('试听音频加载失败，请确认服务端素材可用');

      // 2. Autoplay blocked via play() reject
      const deferred = createDeferred<void>();
      nextPlayImpl = () => deferred.promise;
      act(() => {
        result.current.togglePreview({ rowKey: 'edm', trackId: 'edm' });
      });
      expect(result.current.audioError).toBe('');
      await act(async () => {
        deferred.reject(new Error('NotAllowedError'));
        await Promise.resolve();
      });
      expect(result.current.isPlaying).toBe(false);
      expect(result.current.audioError).toBe('浏览器拦截了自动播放，请再次点击试听');

      // 3. Unsupported environment when Audio constructor throws
      vi.stubGlobal(
        'Audio',
        vi.fn().mockImplementation(() => {
          throw new Error('Audio unsupported');
        }),
      );
      act(() => {
        result.current.togglePreview({ rowKey: 'hype', trackId: 'hype' });
      });
      expect(result.current.isPlaying).toBe(false);
      expect(result.current.audioError).toBe('当前环境不支持音频试听');
    });
  });

  describe('AC-1: old Audio cleanup and rapid switch A -> B race protection', () => {
    it('unbinds all handlers, pauses, resets currentTime (safely), and clears src on stop/switch', () => {
      const { result } = renderHook(() =>
        useBgmPlayer({ activeValue: '', templateTrackId: 'epic' }),
      );

      act(() => {
        result.current.togglePreview({ rowKey: 'a', trackId: 'a' });
      });

      const audioA = createdAudios[0];
      audioA.currentTime = 12;
      audioA.throwOnSetCurrentTime = true;

      expect(audioA.ontimeupdate).toBeTypeOf('function');
      expect(audioA.onended).toBeTypeOf('function');
      expect(audioA.onerror).toBeTypeOf('function');
      expect(audioA.onloadedmetadata).toBeTypeOf('function');

      act(() => {
        result.current.stopAudio();
      });

      expect(audioA.ontimeupdate).toBeNull();
      expect(audioA.onended).toBeNull();
      expect(audioA.onerror).toBeNull();
      expect(audioA.onloadedmetadata).toBeNull();
      expect(audioA.pause).toHaveBeenCalledTimes(1);
      expect(audioA.src).toBe('');
      expect(result.current.isPlaying).toBe(false);
    });

    it('prevents stale onerror or delayed play() rejection from track A from disrupting track B', async () => {
      const { result } = renderHook(() =>
        useBgmPlayer({ activeValue: '', templateTrackId: 'epic' }),
      );

      const playDeferredA = createDeferred<void>();
      nextPlayImpl = () => playDeferredA.promise;

      act(() => {
        result.current.togglePreview({ rowKey: 'a', trackId: 'a' });
      });

      const audioA = createdAudios[0];
      const staleOnErrorA = audioA.onerror;
      const staleOnEndedA = audioA.onended;
      const staleOnTimeUpdateA = audioA.ontimeupdate;

      // Rapidly switch to B before A's play() resolves/rejects
      act(() => {
        result.current.togglePreview({ rowKey: 'b', trackId: 'b' });
      });

      const audioB = createdAudios[1];
      expect(audioA.onerror).toBeNull();
      expect(audioA.onended).toBeNull();
      expect(audioA.ontimeupdate).toBeNull();
      expect(audioA.onloadedmetadata).toBeNull();
      expect(audioA.pause).toHaveBeenCalledTimes(1);
      expect(audioA.src).toBe('');

      expect(result.current.isPlaying).toBe(true);
      expect(result.current.playingRowKey).toBe('b');
      expect(result.current.playingTrackId).toBe('b');

      // Fire stale closures and reject A's play promise
      audioA.duration = 99;
      audioA.currentTime = 44;
      await act(async () => {
        staleOnTimeUpdateA?.();
        staleOnErrorA?.();
        staleOnEndedA?.();
        playDeferredA.reject(new Error('Aborted A'));
        await Promise.resolve();
      });

      // Track B must remain untouched and error-free
      expect(result.current.isPlaying).toBe(true);
      expect(result.current.playingRowKey).toBe('b');
      expect(result.current.playingTrackId).toBe('b');
      expect(result.current.audioError).toBe('');
      expect(result.current.currentTime).toBe(0);
      expect(audioB.pause).not.toHaveBeenCalled();
    });

    it('ignores delayed play() rejection after unmount', async () => {
      const playDeferred = createDeferred<void>();
      nextPlayImpl = () => playDeferred.promise;

      const { result, unmount } = renderHook(() =>
        useBgmPlayer({ activeValue: 'epic', templateTrackId: '' }),
      );

      act(() => {
        result.current.togglePreview({ rowKey: 'epic', trackId: 'epic' });
      });

      unmount();

      await act(async () => {
        playDeferred.reject(new Error('Post-unmount reject'));
        await Promise.resolve();
      });

      expect(createdAudios[0].pause).toHaveBeenCalledTimes(1);
      expect(createdAudios[0].src).toBe('');
    });
  });

  describe('AC-2: dm:media-play mutual exclusion and unmount cleanup', () => {
    it('dispatches dm:media-play with source="bgm" and stops when another source plays', () => {
      const receivedSources: Array<string | undefined> = [];
      const spyListener = (ev: Event) => {
        receivedSources.push((ev as CustomEvent<{ source?: string }>).detail?.source);
      };
      window.addEventListener('dm:media-play', spyListener);

      const { result } = renderHook(() =>
        useBgmPlayer({ activeValue: 'epic', templateTrackId: '' }),
      );

      act(() => {
        result.current.togglePreview({ rowKey: 'epic', trackId: 'epic' });
      });

      expect(receivedSources).toEqual(['bgm']);
      expect(result.current.isPlaying).toBe(true);

      // Same source 'bgm' does not stop playback
      act(() => {
        window.dispatchEvent(new CustomEvent('dm:media-play', { detail: { source: 'bgm' } }));
      });
      expect(result.current.isPlaying).toBe(true);

      // Different source stops playback immediately
      act(() => {
        window.dispatchEvent(new CustomEvent('dm:media-play', { detail: { source: 'preview' } }));
      });
      expect(result.current.isPlaying).toBe(false);
      expect(createdAudios[0].pause).toHaveBeenCalledTimes(1);
      expect(createdAudios[0].src).toBe('');

      window.removeEventListener('dm:media-play', spyListener);
    });

    it('removes dm:media-play listener and cleans up active Audio on unmount', () => {
      const removeListenerSpy = vi.spyOn(window, 'removeEventListener');

      const { result, unmount } = renderHook(() =>
        useBgmPlayer({ activeValue: 'epic', templateTrackId: '' }),
      );

      act(() => {
        result.current.togglePreview({ rowKey: 'epic', trackId: 'epic' });
      });

      const audio = createdAudios[0];
      audio.currentTime = 15;

      unmount();

      expect(removeListenerSpy).toHaveBeenCalledWith('dm:media-play', expect.any(Function));
      expect(audio.ontimeupdate).toBeNull();
      expect(audio.onended).toBeNull();
      expect(audio.onerror).toBeNull();
      expect(audio.onloadedmetadata).toBeNull();
      expect(audio.pause).toHaveBeenCalledTimes(1);
      expect(audio.currentTime).toBe(0);
      expect(audio.src).toBe('');
    });
  });

  describe('AC-3: duration guards, seekToRatio safety, and scrubbing lock', () => {
    it('safely no-ops seekToRatio when idle or duration is NaN/0/Infinity', () => {
      const { result } = renderHook(() =>
        useBgmPlayer({ activeValue: 'epic', templateTrackId: '' }),
      );

      // Idle
      expect(() => {
        act(() => {
          result.current.seekToRatio(0.5);
        });
      }).not.toThrow();
      expect(result.current.currentTime).toBe(0);
      expect(result.current.progressPct).toBe(0);

      act(() => {
        result.current.togglePreview({ rowKey: 'epic', trackId: 'epic' });
      });
      const audio = createdAudios[0];

      for (const badDuration of [Number.NaN, 0, -10, Number.POSITIVE_INFINITY]) {
        audio.duration = badDuration;
        audio.currentTime = 5;
        act(() => {
          audio.onloadedmetadata?.();
          audio.ontimeupdate?.();
          result.current.seekToRatio(0.5);
        });
        expect(result.current.duration).toBe(0);
        expect(result.current.progressPct).toBe(0);
        expect(audio.currentTime).toBe(5);
        expect(Number.isNaN(result.current.currentTime)).toBe(false);
        expect(Number.isNaN(result.current.progressPct)).toBe(false);
      }

      // Valid duration but NaN ratio -> safe no-op
      audio.duration = 120;
      act(() => {
        audio.onloadedmetadata?.();
        result.current.seekToRatio(Number.NaN);
      });
      expect(result.current.duration).toBe(120);
      expect(audio.currentTime).toBe(5);
    });

    it('clamps seekToRatio into [0, 1] and syncs audio.currentTime, currentTime, and progressPct', () => {
      const { result } = renderHook(() =>
        useBgmPlayer({ activeValue: 'epic', templateTrackId: '' }),
      );

      act(() => {
        result.current.togglePreview({ rowKey: 'epic', trackId: 'epic' });
      });
      const audio = createdAudios[0];
      audio.duration = 200;

      act(() => {
        audio.onloadedmetadata?.();
      });
      expect(result.current.duration).toBe(200);

      act(() => {
        result.current.seekToRatio(0.25);
      });
      expect(audio.currentTime).toBe(50);
      expect(result.current.currentTime).toBe(50);
      expect(result.current.progressPct).toBe(25);

      act(() => {
        result.current.seekToRatio(1.5);
      });
      expect(audio.currentTime).toBe(200);
      expect(result.current.currentTime).toBe(200);
      expect(result.current.progressPct).toBe(100);

      act(() => {
        result.current.seekToRatio(-0.4);
      });
      expect(audio.currentTime).toBe(0);
      expect(result.current.currentTime).toBe(0);
      expect(result.current.progressPct).toBe(0);
    });

    it('blocks ontimeupdate overwrites while setScrubbing(true) and resumes sync on setScrubbing(false)', () => {
      const { result } = renderHook(() =>
        useBgmPlayer({ activeValue: 'epic', templateTrackId: '' }),
      );

      act(() => {
        result.current.togglePreview({ rowKey: 'epic', trackId: 'epic' });
      });
      const audio = createdAudios[0];
      audio.duration = 100;
      audio.currentTime = 10;

      act(() => {
        audio.onloadedmetadata?.();
        audio.ontimeupdate?.();
      });
      expect(result.current.currentTime).toBe(10);
      expect(result.current.progressPct).toBe(10);

      // Start scrubbing to 75%
      act(() => {
        result.current.setScrubbing(true, 0.75);
      });
      expect(result.current.progressPct).toBe(75);
      expect(result.current.currentTime).toBe(75);

      // Incoming ontimeupdate must NOT overwrite scrubbed progress
      audio.currentTime = 18;
      act(() => {
        audio.ontimeupdate?.();
      });
      expect(result.current.progressPct).toBe(75);
      expect(result.current.currentTime).toBe(75);

      // Release scrubbing -> next ontimeupdate resumes syncing
      act(() => {
        result.current.setScrubbing(false);
      });
      audio.currentTime = 32;
      act(() => {
        audio.ontimeupdate?.();
      });
      expect(result.current.currentTime).toBe(32);
      expect(result.current.progressPct).toBe(32);
    });
  });

  describe('AC-4: external state guards and modal close / select reconciliation', () => {
    it('stops audio when activeValue externally changes to "none", but allows previewing while already "none"', () => {
      const { result, rerender } = renderHook(
        (props: UseBgmPlayerOptions) => useBgmPlayer(props),
        {
          initialProps: { activeValue: 'epic', templateTrackId: 'epic' },
        },
      );

      act(() => {
        result.current.togglePreview({ rowKey: 'epic', trackId: 'epic' });
      });
      expect(result.current.isPlaying).toBe(true);

      // Switch to 'none' -> auto-stop
      rerender({ activeValue: 'none', templateTrackId: 'epic' });
      expect(result.current.isPlaying).toBe(false);
      expect(createdAudios[0].pause).toHaveBeenCalledTimes(1);

      // While already 'none', user can still preview tracks inside modal
      act(() => {
        result.current.togglePreview({ rowKey: 'edm', trackId: 'edm' });
      });
      expect(result.current.isPlaying).toBe(true);
      expect(result.current.playingTrackId).toBe('edm');
    });

    it('stops audio when activeValue === "" and templateTrackId changes while playing old template track', () => {
      const { result, rerender } = renderHook(
        (props: UseBgmPlayerOptions) => useBgmPlayer(props),
        {
          initialProps: { activeValue: '', templateTrackId: 'epic' },
        },
      );

      // Playing template row __auto__
      act(() => {
        result.current.togglePreview({ rowKey: '__auto__', trackId: 'epic' });
      });
      expect(result.current.isPlaying).toBe(true);

      // Rerender without changing templateTrackId -> must NOT stop
      rerender({ activeValue: '', templateTrackId: 'epic' });
      expect(result.current.isPlaying).toBe(true);

      // Template changes epic -> edm -> auto-stop
      rerender({ activeValue: '', templateTrackId: 'edm' });
      expect(result.current.isPlaying).toBe(false);
      expect(createdAudios[0].pause).toHaveBeenCalledTimes(1);

      // Playing the old template track via explicit rowKey ('edm') while template changes edm -> '' -> auto-stop
      act(() => {
        result.current.togglePreview({ rowKey: 'edm', trackId: 'edm' });
      });
      rerender({ activeValue: '', templateTrackId: '' });
      expect(result.current.isPlaying).toBe(false);
      expect(createdAudios[1].pause).toHaveBeenCalledTimes(1);

      // Reset template to edm, then play an unrelated track ('hype') in modal while template changes edm -> epic -> must NOT stop
      rerender({ activeValue: '', templateTrackId: 'edm' });
      act(() => {
        result.current.togglePreview({ rowKey: 'hype', trackId: 'hype' });
      });
      rerender({ activeValue: '', templateTrackId: 'epic' });
      expect(result.current.isPlaying).toBe(true);
      expect(result.current.playingTrackId).toBe('hype');

      // Explicit track selected (activeValue === 'hype') and template changes -> must NOT stop
      rerender({ activeValue: 'hype', templateTrackId: 'edm' });
      expect(result.current.isPlaying).toBe(true);
    });

    it('reconcileOnModalClose keeps playing & normalizes rowKey when effective track matches, otherwise stops', () => {
      const { result } = renderHook(() =>
        useBgmPlayer({ activeValue: '', templateTrackId: 'epic' }),
      );

      // Idle -> no-op
      act(() => {
        result.current.reconcileOnModalClose('', 'epic');
      });
      expect(result.current.isPlaying).toBe(false);

      // Playing row 'epic', modal closes with selectedValue='' (templateTrackId='epic') -> keep playing, rowKey='__auto__'
      act(() => {
        result.current.togglePreview({ rowKey: 'epic', trackId: 'epic' });
      });
      act(() => {
        result.current.reconcileOnModalClose('', 'epic');
      });
      expect(result.current.isPlaying).toBe(true);
      expect(result.current.playingTrackId).toBe('epic');
      expect(result.current.playingRowKey).toBe('__auto__');
      expect(createdAudios[0].pause).not.toHaveBeenCalled();

      // Playing row '__auto__' (track 'epic'), modal closes with selectedValue='epic' -> keep playing, rowKey='epic'
      act(() => {
        result.current.reconcileOnModalClose('epic', 'edm');
      });
      expect(result.current.isPlaying).toBe(true);
      expect(result.current.playingTrackId).toBe('epic');
      expect(result.current.playingRowKey).toBe('epic');
      expect(createdAudios[0].pause).not.toHaveBeenCalled();

      // Modal closes with mismatched selectedValue='edm' -> stop audio
      act(() => {
        result.current.reconcileOnModalClose('edm', 'epic');
      });
      expect(result.current.isPlaying).toBe(false);
      expect(createdAudios[0].pause).toHaveBeenCalledTimes(1);

      // Playing 'edm', modal closes with 'none' -> stop audio
      act(() => {
        result.current.togglePreview({ rowKey: 'edm', trackId: 'edm' });
      });
      act(() => {
        result.current.reconcileOnModalClose('none', 'edm');
      });
      expect(result.current.isPlaying).toBe(false);
      expect(createdAudios[1].pause).toHaveBeenCalledTimes(1);
    });

    it('reconcileOnSelect keeps playing & syncs rowKey when next effective track matches, otherwise stops', () => {
      const { result, rerender } = renderHook(
        (props: UseBgmPlayerOptions) => useBgmPlayer(props),
        {
          initialProps: { activeValue: 'edm', templateTrackId: 'epic' },
        },
      );

      // Idle -> no-op
      act(() => {
        result.current.reconcileOnSelect('epic', 'epic');
      });
      expect(result.current.isPlaying).toBe(false);

      // Playing row 'epic', select '' (follow template whose track is 'epic') -> keep playing & sync rowKey='__auto__'
      act(() => {
        result.current.togglePreview({ rowKey: 'epic', trackId: 'epic' });
      });
      act(() => {
        result.current.reconcileOnSelect('', 'epic');
      });
      rerender({ activeValue: '', templateTrackId: 'epic' });
      expect(result.current.isPlaying).toBe(true);
      expect(result.current.playingRowKey).toBe('__auto__');
      expect(result.current.playingTrackId).toBe('epic');
      expect(createdAudios[0].pause).not.toHaveBeenCalled();

      // Select explicit 'epic' while playing '__auto__' (track 'epic') -> keep playing & sync rowKey='epic'
      act(() => {
        result.current.reconcileOnSelect('epic', 'epic');
      });
      rerender({ activeValue: 'epic', templateTrackId: 'epic' });
      expect(result.current.isPlaying).toBe(true);
      expect(result.current.playingRowKey).toBe('epic');
      expect(createdAudios[0].pause).not.toHaveBeenCalled();

      // Select a different track 'edm' -> stop audio
      act(() => {
        result.current.reconcileOnSelect('edm', 'epic');
      });
      expect(result.current.isPlaying).toBe(false);
      expect(createdAudios[0].pause).toHaveBeenCalledTimes(1);

      // Playing 'edm', select 'none' -> stop audio
      act(() => {
        result.current.togglePreview({ rowKey: 'edm', trackId: 'edm' });
      });
      act(() => {
        result.current.reconcileOnSelect('none', 'epic');
      });
      expect(result.current.isPlaying).toBe(false);
      expect(createdAudios[1].pause).toHaveBeenCalledTimes(1);

      // Playing 'edm', select '' when template has no BGM -> stop audio
      act(() => {
        result.current.togglePreview({ rowKey: 'edm', trackId: 'edm' });
      });
      act(() => {
        result.current.reconcileOnSelect('', '');
      });
      expect(result.current.isPlaying).toBe(false);
      expect(createdAudios[2].pause).toHaveBeenCalledTimes(1);
    });
  });
});

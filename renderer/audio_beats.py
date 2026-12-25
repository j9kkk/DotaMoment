"""Real-BGM beat/drop analysis and FFmpeg section-stitching engine.

Pure Python stdlib + FFmpeg (zero external audio/scientific dependencies):

1. :func:`analyze_track_beats`:
   - Decodes mono 16 kHz ``f32le`` PCM via FFmpeg.
   - Computes orthogonal low-band (~0-220 Hz kick/sub-bass), mid/high-band, and
     full-band log-RMS onset flux at 100 Hz (10 ms hop).
   - Estimates tempo via normalized onset-flux autocorrelation + harmonic comb
     scoring folded into the ``105-155 BPM`` esports editing sweet spot.
   - Resolves beat phase and bar downbeat ``beat_offset``, then locates genuine
     high-energy musical drops (strong buildup-to-drop energy jumps onto high
     sustained loudness), snapped to exact bar downbeats.
2. :func:`save_beat_map` / :func:`load_beat_map`:
   - Persists and reads ``<audio_stem>.beats.json`` sidecars.
3. :func:`build_stitched_bgm_filter`:
   - Emits a pure FFmpeg ``filter_complex`` chain (zero temp WAV files) that
     slices ``[bgm_input_idx:a]`` into ``N + 1`` segments (opening hook + one
     segment per climax drop in ``drop_times``), aligning each climax drop to
     an exact musical drop from ``beat_map`` with ``<5 ms`` precision across
     matched triangular crossfade seams (``afade(tri) + adelay + amix``).
"""

from __future__ import annotations

import array
import json
import logging
import math
import operator
import os
import subprocess
import sys
from dataclasses import dataclass
from typing import List, Optional, Sequence, Tuple

log = logging.getLogger("audio_beats")

ANALYSIS_SR = 16000
ANALYSIS_HOP = 160          # 10 ms frame hop -> 100 Hz feature rate
ANALYSIS_FPS = ANALYSIS_SR / float(ANALYSIS_HOP)
LOWPASS_BLOCK = 32          # 32-sample boxcar @ 16 kHz -> -3 dB cutoff ~221 Hz
OUTPUT_SR = 48000

BPM_MIN = 105.0
BPM_MAX = 155.0
DEFAULT_XFADE_SEC = 0.18


@dataclass(frozen=True)
class BeatMap:
    """Tempo, beat phase, and musical drop markers for a BGM track."""

    bpm: float
    beat_offset: float
    bar_sec: float
    drops: Tuple[float, ...]
    best_drop_sec: float
    duration_sec: float
    style: str = "esports"

    @property
    def beat_sec(self) -> float:
        return 60.0 / max(60.0, float(self.bpm))


def _clamp(val: float, lo: float, hi: float) -> float:
    return max(lo, min(hi, val))


def _sidecar_path(audio_path: str) -> str:
    stem, _ = os.path.splitext(audio_path)
    return stem + ".beats.json"


def _percentile(sorted_vals: Sequence[float], q: float) -> float:
    if not sorted_vals:
        return 0.0
    idx = int(_clamp(q, 0.0, 1.0) * (len(sorted_vals) - 1))
    return float(sorted_vals[idx])


def _decode_mono_pcm(audio_path: str, sample_rate: int = ANALYSIS_SR) -> array.array:
    """Decode ``audio_path`` to mono float32 PCM via FFmpeg."""
    if not audio_path or not os.path.isfile(audio_path):
        raise FileNotFoundError(f"audio file not found: {audio_path}")

    cmd = [
        "ffmpeg", "-hide_banner", "-loglevel", "error",
        "-i", audio_path,
        "-vn", "-ac", "1", "-ar", str(sample_rate),
        "-f", "f32le", "pipe:1",
    ]
    proc = subprocess.run(cmd, capture_output=True, timeout=120)
    if proc.returncode != 0:
        err = (proc.stderr or b"").decode("utf-8", errors="replace").strip()
        raise RuntimeError(f"ffmpeg decode failed for {audio_path}: {err}")

    raw = proc.stdout
    usable = (len(raw) // 4) * 4
    if usable == 0:
        raise ValueError(f"decoded audio stream is empty: {audio_path}")

    samples = array.array("f")
    samples.frombytes(raw[:usable])
    if sys.byteorder != "little":
        samples.byteswap()
    return samples


def _extract_multiband_features(
    samples: array.array,
) -> Tuple[List[float], List[float], List[float], List[float]]:
    """Compute 100 Hz full-band RMS, low-band RMS, and adaptive onset flux.

    Uses orthogonal 32-sample block means (``-3 dB`` at ~221 Hz) so
    ``low_energy <= full_energy`` strictly by Parseval projection, running in
    C-speed ``sum`` / ``map(mul, ...)`` loops with zero third-party deps.
    """
    n_frames = len(samples) // ANALYSIS_HOP
    if n_frames < 2:
        return [0.0], [0.0], [0.0], [0.0]

    mul = operator.mul
    inv_hop = 1.0 / float(ANALYSIS_HOP)
    inv_blk = 1.0 / float(LOWPASS_BLOCK)
    n_blocks = ANALYSIS_HOP // LOWPASS_BLOCK  # 5 blocks of 32 samples
    inv_n_blk = 1.0 / float(n_blocks)

    full_rms: List[float] = [0.0] * n_frames
    low_rms: List[float] = [0.0] * n_frames
    full_env: List[float] = [0.0] * n_frames
    low_env: List[float] = [0.0] * n_frames
    high_env: List[float] = [0.0] * n_frames

    for i in range(n_frames):
        base = i * ANALYSIS_HOP
        frame = samples[base : base + ANALYSIS_HOP]
        fe = sum(map(mul, frame, frame)) * inv_hop

        le_sum = 0.0
        for b in range(n_blocks):
            b0 = b * LOWPASS_BLOCK
            mean_b = sum(frame[b0 : b0 + LOWPASS_BLOCK]) * inv_blk
            le_sum += mean_b * mean_b
        le = le_sum * inv_n_blk
        he = fe - le if fe > le else 0.0

        fr = math.sqrt(fe) if fe > 0.0 else 0.0
        lr = math.sqrt(le) if le > 0.0 else 0.0
        hr = math.sqrt(he) if he > 0.0 else 0.0

        full_rms[i] = fr
        low_rms[i] = lr
        full_env[i] = math.log1p(120.0 * fr)
        low_env[i] = math.log1p(120.0 * lr)
        high_env[i] = math.log1p(120.0 * hr)

    raw_flux: List[float] = [0.0] * n_frames
    low_flux: List[float] = [0.0] * n_frames
    for i in range(1, n_frames):
        dl = low_env[i] - low_env[i - 1]
        df = full_env[i] - full_env[i - 1]
        dh = high_env[i] - high_env[i - 1]
        dl_pos = dl if dl > 0.0 else 0.0
        df_pos = df if df > 0.0 else 0.0
        dh_pos = dh if dh > 0.0 else 0.0
        low_flux[i] = dl_pos
        raw_flux[i] = 0.55 * dl_pos + 0.30 * df_pos + 0.15 * dh_pos

    # Local adaptive mean subtraction (±15 frames = ±0.15 s) via prefix sums
    prefix = [0.0] * (n_frames + 1)
    acc = 0.0
    for i, val in enumerate(raw_flux):
        acc += val
        prefix[i + 1] = acc

    radius = 15
    flux: List[float] = [0.0] * n_frames
    for i in range(n_frames):
        lo = i - radius if i > radius else 0
        hi = i + radius + 1 if i + radius + 1 < n_frames else n_frames
        local_mean = (prefix[hi] - prefix[lo]) / float(hi - lo)
        v = raw_flux[i] - 0.85 * local_mean
        if v > 0.0:
            flux[i] = v

    return full_rms, low_rms, flux, low_flux


def _fold_bpm(bpm: float, lo: float = BPM_MIN, hi: float = BPM_MAX) -> float:
    """Fold a raw tempo by powers of two toward the [lo, hi] sweet spot."""
    if bpm <= 0.0:
        return 128.0
    val = float(bpm)
    while val < lo and val * 2.0 <= hi + 6.0:
        val *= 2.0
    while val > hi and val * 0.5 >= lo - 6.0:
        val *= 0.5
    return _clamp(val, lo, hi)


def _estimate_bpm(flux: Sequence[float]) -> float:
    """Estimate BPM via normalized onset-flux autocorrelation + harmonic comb."""
    n_total = len(flux)
    if n_total < int(ANALYSIS_FPS * 4.0):
        return 128.0

    # Use up to 120 seconds of active audio for crisp, fast autocorrelation
    window = list(flux[: min(n_total, int(ANALYSIS_FPS * 120.0))])
    n = len(window)
    energy = sum(map(operator.mul, window, window))
    if energy <= 1e-12:
        return 128.0

    min_lag = max(12, int(math.floor(ANALYSIS_FPS * 60.0 / 340.0)))  # ~17
    max_lag = min(n // 2, int(math.ceil(ANALYSIS_FPS * 60.0 / 24.0)))  # ~250
    if max_lag <= min_lag + 4:
        return 128.0

    mul = operator.mul
    acf_cache: dict[int, float] = {}

    def acf_lag(lag: int) -> float:
        if lag < min_lag or lag >= n - 50:
            return 0.0
        cached = acf_cache.get(lag)
        if cached is not None:
            return cached
        overlap = n - lag
        corr = sum(map(mul, window[:overlap], window[lag:]))
        val = (corr / energy) * (float(n) / float(overlap))
        acf_cache[lag] = val
        return val

    for lag in range(min_lag, max_lag + 1):
        acf_lag(lag)

    def acf_at(pos: float) -> float:
        if pos < min_lag or pos >= n - 52:
            return 0.0
        idx = int(pos)
        frac = pos - idx
        return acf_lag(idx) * (1.0 - frac) + acf_lag(idx + 1) * frac

    def comb_score(bpm: float, *, long_range: bool = False) -> float:
        period = ANALYSIS_FPS * 60.0 / bpm
        s = (
            1.00 * acf_at(period)
            + 0.72 * acf_at(2.0 * period)
            + 0.50 * acf_at(4.0 * period)
            + 0.22 * acf_at(0.5 * period)
        )
        if long_range:
            s += (
                0.55 * acf_at(8.0 * period)
                + 0.45 * acf_at(12.0 * period)
                + 0.45 * acf_at(16.0 * period)
            )
        # Gentle tie-breaker favoring 120-140 BPM when 2x/0.5x harmonics tie
        prior = 0.94 + 0.06 * math.exp(-(((bpm - 130.0) / 28.0) ** 2))
        return s * prior

    # Coarse scan across 105-155 BPM (0.25 BPM steps)
    best_bpm = 128.0
    best_score = -1.0
    steps = int(round((BPM_MAX - BPM_MIN) / 0.25)) + 1
    for k in range(steps):
        cand = BPM_MIN + k * 0.25
        sc = comb_score(cand, long_range=False)
        if sc > best_score:
            best_score = sc
            best_bpm = cand

    if best_score <= 1e-6:
        return 128.0

    # Long-range multi-bar refinement (±2.0 BPM at 0.10 BPM, then ±0.30 BPM at 0.02 BPM)
    # Using 8x/12x/16x bar lags cancels single-frame lag quantization error to <0.1 BPM.
    lo_b = max(BPM_MIN, best_bpm - 2.0)
    hi_b = min(BPM_MAX, best_bpm + 2.0)
    best_long_bpm = best_bpm
    best_long_score = -1.0
    cur = lo_b
    while cur <= hi_b + 1e-9:
        sc = comb_score(cur, long_range=True)
        if sc > best_long_score:
            best_long_score = sc
            best_long_bpm = cur
        cur += 0.10

    lo_f = max(BPM_MIN, best_long_bpm - 0.30)
    hi_f = min(BPM_MAX, best_long_bpm + 0.30)
    cur = lo_f
    while cur <= hi_f + 1e-9:
        sc = comb_score(cur, long_range=True)
        if sc > best_long_score:
            best_long_score = sc
            best_long_bpm = cur
        cur += 0.02

    best_bpm = best_long_bpm
    # Snap cleanly to integer BPM when within 0.15 BPM and virtually tied
    nearest_int = round(best_bpm)
    if BPM_MIN <= nearest_int <= BPM_MAX and abs(best_bpm - nearest_int) <= 0.15:
        if comb_score(float(nearest_int), long_range=True) >= best_long_score * 0.96:
            best_bpm = float(nearest_int)

    return round(_fold_bpm(best_bpm), 2)


def _estimate_beat_offset(
    flux: Sequence[float],
    low_flux: Sequence[float],
    full_rms: Sequence[float],
    bpm: float,
) -> float:
    """Find beat phase and strongest bar downbeat offset in ``[0, bar_sec)``."""
    n = len(flux)
    beat_sec = 60.0 / max(60.0, bpm)
    bar_sec = 4.0 * beat_sec
    dur = n / ANALYSIS_FPS
    if dur < beat_sec * 2.0:
        return 0.0

    # Locate first audible frame so leading silence doesn't skew Beat 1
    peak_rms = max(full_rms) if full_rms else 0.0
    thresh = peak_rms * 0.06
    first_active_frame = 0
    for i, r in enumerate(full_rms):
        if r >= thresh:
            first_active_frame = i
            break
    first_active_sec = first_active_frame / ANALYSIS_FPS

    # Step 1: Fine beat phase scan over [0, beat_sec) at 5 ms steps
    step = 0.005
    n_steps = max(1, int(round(beat_sec / step)))
    best_phase = 0.0
    best_score = -1.0
    max_t = min(dur - 0.05, first_active_sec + 90.0)

    for s in range(n_steps):
        phi = s * step
        t = phi
        if t < first_active_sec - 0.02:
            k_skip = int(math.ceil((first_active_sec - 0.02 - phi) / beat_sec))
            t = phi + k_skip * beat_sec
        total = 0.0
        count = 0
        while t < max_t:
            idx = int(round(t * ANALYSIS_FPS))
            if 2 <= idx < n - 2:
                # Narrow triangular kernel (±20 ms) tolerates slight human groove
                total += (
                    0.25 * flux[idx - 2]
                    + 0.60 * flux[idx - 1]
                    + 1.00 * flux[idx]
                    + 0.60 * flux[idx + 1]
                    + 0.25 * flux[idx + 2]
                )
                count += 1
            t += beat_sec
        avg = total / float(count) if count > 0 else 0.0
        if avg > best_score:
            best_score = avg
            best_phase = phi

    # Step 2: Pick bar downbeat (m in 0..3) using low-band punch + bar contrast
    bar_scores: List[float] = []
    for m in range(4):
        cand_offset = (best_phase + m * beat_sec) % bar_sec
        t = cand_offset
        if t < first_active_sec - 0.02:
            k_skip = int(math.ceil((first_active_sec - 0.02 - cand_offset) / bar_sec))
            t = cand_offset + k_skip * bar_sec
        score_sum = 0.0
        count = 0
        while t < max_t:
            idx = int(round(t * ANALYSIS_FPS))
            if 2 <= idx < n - 2:
                punch = (
                    0.5 * low_flux[idx - 1]
                    + 1.0 * low_flux[idx]
                    + 0.5 * low_flux[idx + 1]
                    + 0.4 * flux[idx]
                )
                score_sum += punch
                count += 1
            t += bar_sec
        bar_scores.append(score_sum / float(count) if count > 0 else 0.0)

    # Prefer beat 0 if it is within 92% of the peak (tracks usually start on Beat 1)
    best_m = 0
    max_bs = max(bar_scores) if bar_scores else 0.0
    if max_bs > 0.0:
        winner = bar_scores.index(max_bs)
        if bar_scores[0] >= max_bs * 0.92:
            best_m = 0
        else:
            best_m = winner

    offset = (best_phase + best_m * beat_sec) % bar_sec
    return round(offset, 3)


def _mean_range(prefix: Sequence[float], start_sec: float, end_sec: float) -> float:
    n = len(prefix) - 1
    if n <= 0:
        return 0.0
    lo = int(_clamp(math.floor(start_sec * ANALYSIS_FPS), 0, n))
    hi = int(_clamp(math.ceil(end_sec * ANALYSIS_FPS), 0, n))
    if hi <= lo:
        return 0.0
    return (prefix[hi] - prefix[lo]) / float(hi - lo)


def _detect_drops(
    full_rms: Sequence[float],
    low_rms: Sequence[float],
    flux: Sequence[float],
    *,
    duration_sec: float,
    beat_offset: float,
    bar_sec: float,
) -> Tuple[Tuple[float, ...], float]:
    """Detect high-energy musical drops snapped strictly to bar downbeats."""
    n = len(full_rms)
    if n < 10 or duration_sec < 2.0:
        d = round(max(0.0, min(beat_offset, duration_sec * 0.5)), 3)
        return (d,), d

    # Prefix sums for O(1) window means
    full_pre = [0.0] * (n + 1)
    low_pre = [0.0] * (n + 1)
    acc_f = 0.0
    acc_l = 0.0
    for i in range(n):
        acc_f += full_rms[i]
        acc_l += low_rms[i]
        full_pre[i + 1] = acc_f
        low_pre[i + 1] = acc_l

    sorted_full = sorted(full_rms)
    sorted_low = sorted(low_rms)
    sorted_flux = sorted(flux)
    p90_full = max(_percentile(sorted_full, 0.90), 1e-6)
    p50_full = _percentile(sorted_full, 0.50)
    p90_low = max(_percentile(sorted_low, 0.90), 1e-6)
    p95_flux = max(_percentile(sorted_flux, 0.95), 1e-6)

    # Margin ensures usable buildup before the drop and chorus tail after it
    if duration_sec >= 24.0:
        min_lead = max(3.5, 2.0 * bar_sec)
        min_tail = max(4.0, 2.0 * bar_sec)
    elif duration_sec >= 10.0:
        min_lead = max(1.5, bar_sec)
        min_tail = max(2.0, bar_sec)
    else:
        min_lead = min(1.0, duration_sec * 0.25)
        min_tail = min(1.0, duration_sec * 0.25)

    # Enumerate every bar downbeat within [min_lead, duration_sec - min_tail]
    candidates: List[Tuple[float, float]] = []  # (downbeat_sec, score)
    k = 0
    while True:
        t = beat_offset + k * bar_sec
        k += 1
        if t > duration_sec - min_tail:
            break
        if t < min_lead:
            continue

        pre_short_f = _mean_range(full_pre, t - 0.75 * bar_sec, t - 0.04)
        pre_long_f = _mean_range(full_pre, t - 2.0 * bar_sec, t - 0.04)
        post_short_f = _mean_range(full_pre, t, t + 1.0 * bar_sec)
        post_long_f = _mean_range(full_pre, t, t + 2.5 * bar_sec)

        pre_short_l = _mean_range(low_pre, t - 0.75 * bar_sec, t - 0.04)
        pre_long_l = _mean_range(low_pre, t - 2.0 * bar_sec, t - 0.04)
        post_short_l = _mean_range(low_pre, t, t + 1.0 * bar_sec)
        post_long_l = _mean_range(low_pre, t, t + 2.5 * bar_sec)

        # Transient impact right on the downbeat (±60 ms)
        i_lo = max(0, int(round((t - 0.06) * ANALYSIS_FPS)))
        i_hi = min(n, int(round((t + 0.08) * ANALYSIS_FPS)) + 1)
        impact = max(flux[i_lo:i_hi]) if i_hi > i_lo else 0.0

        low_jump = (
            max(0.0, post_short_l - pre_short_l)
            + 0.65 * max(0.0, post_long_l - pre_long_l)
        ) / p90_low
        full_jump = (
            max(0.0, post_short_f - pre_short_f)
            + 0.65 * max(0.0, post_long_f - pre_long_f)
        ) / p90_full
        impact_norm = min(2.0, impact / p95_flux)

        sustained = post_long_f / p90_full
        # Reject quiet-to-quiet transitions (must reach strong chorus energy)
        if post_long_f < p50_full * 0.85:
            score = 0.0
        else:
            energy_gate = 0.40 + 0.60 * _clamp(sustained, 0.0, 1.35)
            score = (
                (0.45 * low_jump + 0.35 * full_jump + 0.20 * impact_norm) * energy_gate
                + 0.10 * max(0.0, sustained - 0.85)
            )
        candidates.append((round(t, 3), score))

    if not candidates:
        fallback = round(beat_offset + max(1, int(round(duration_sec * 0.35 / bar_sec))) * bar_sec, 3)
        fallback = round(_clamp(fallback, 0.0, max(0.0, duration_sec - 0.5)), 3)
        return (fallback,), fallback

    # Greedy non-maximum suppression across bar downbeats to pick distinct drops
    min_sep = max(6.0, 4.0 * bar_sec) if duration_sec >= 24.0 else max(2.5, 2.0 * bar_sec)
    max_drops = 5 if duration_sec >= 40.0 else 3

    ranked = sorted(candidates, key=lambda item: item[1], reverse=True)
    selected: List[Tuple[float, float]] = []
    for t, sc in ranked:
        if len(selected) >= max_drops:
            break
        if selected and sc < ranked[0][1] * 0.35:
            break
        if all(abs(t - prev_t) >= min_sep for prev_t, _ in selected):
            selected.append((t, sc))

    if not selected:
        selected = [ranked[0]]

    # Choose best_drop_sec: highest-scoring drop, preferring one with >= 4 bars of lead when nearly tied
    best_t, best_sc = selected[0]
    preferred_lead = max(6.0, 4.0 * bar_sec)
    if best_t < preferred_lead:
        for t, sc in selected[1:]:
            if t >= preferred_lead and sc >= best_sc * 0.82:
                best_t, best_sc = t, sc
                break

    drops_sorted = tuple(sorted(t for t, _ in selected))
    return drops_sorted, best_t


def analyze_track_beats(audio_path: str, *, style: str = "esports") -> BeatMap:
    """Analyze a real audio track via FFmpeg PCM decode and pure-Python DSP."""
    samples = _decode_mono_pcm(audio_path, sample_rate=ANALYSIS_SR)
    duration_sec = round(len(samples) / float(ANALYSIS_SR), 3)

    full_rms, low_rms, flux, low_flux = _extract_multiband_features(samples)
    bpm = _estimate_bpm(flux)
    bar_sec = round(4.0 * 60.0 / max(60.0, bpm), 4)
    beat_offset = _estimate_beat_offset(flux, low_flux, full_rms, bpm)
    drops, best_drop_sec = _detect_drops(
        full_rms,
        low_rms,
        flux,
        duration_sec=duration_sec,
        beat_offset=beat_offset,
        bar_sec=bar_sec,
    )

    beat_map = BeatMap(
        bpm=bpm,
        beat_offset=beat_offset,
        bar_sec=bar_sec,
        drops=drops,
        best_drop_sec=best_drop_sec,
        duration_sec=duration_sec,
        style=style,
    )
    log.info(
        "analyzed %s: dur=%.2fs bpm=%.2f offset=%.3fs bar=%.4fs best_drop=%.3fs drops=%s",
        os.path.basename(audio_path),
        duration_sec,
        bpm,
        beat_offset,
        bar_sec,
        best_drop_sec,
        list(drops),
    )
    return beat_map


def save_beat_map(audio_path: str, beat_map: BeatMap) -> str:
    """Write ``<audio_stem>.beats.json`` next to ``audio_path`` and return its path."""
    sidecar = _sidecar_path(audio_path)
    payload = {
        "bpm": round(float(beat_map.bpm), 3),
        "beat_offset": round(float(beat_map.beat_offset), 4),
        "bar_sec": round(float(beat_map.bar_sec), 4),
        "drops": [round(float(d), 3) for d in beat_map.drops],
        "best_drop_sec": round(float(beat_map.best_drop_sec), 3),
        "duration_sec": round(float(beat_map.duration_sec), 3),
        "style": str(beat_map.style or "esports"),
    }
    os.makedirs(os.path.dirname(os.path.abspath(sidecar)), exist_ok=True)
    with open(sidecar, "w", encoding="utf-8") as fh:
        json.dump(payload, fh, indent=2)
        fh.write("\n")
    return sidecar


def load_beat_map(
    audio_path: Optional[str],
    *,
    sidecar_path: Optional[str] = None,
) -> Optional[BeatMap]:
    """Load ``<audio_stem>.beats.json`` (or explicit ``sidecar_path``) if present and valid."""
    if not audio_path and not sidecar_path:
        return None
    sidecar = sidecar_path or _sidecar_path(str(audio_path))
    if not os.path.isfile(sidecar):
        return None
    try:
        with open(sidecar, "r", encoding="utf-8") as fh:
            data = json.load(fh)
        if not isinstance(data, dict):
            return None
        bpm = float(data["bpm"])
        if bpm <= 0.0:
            return None
        beat_offset = max(0.0, float(data.get("beat_offset", 0.0)))
        bar_sec = float(data.get("bar_sec") or (4.0 * 60.0 / bpm))
        if bar_sec <= 0.0:
            bar_sec = 4.0 * 60.0 / bpm

        raw_drops = data.get("drops")
        drops_list: List[float] = []
        if isinstance(raw_drops, list):
            for item in raw_drops:
                val = float(item)
                if val >= 0.0:
                    drops_list.append(round(val, 3))

        raw_best = data.get("best_drop_sec")
        if raw_best is None:
            raw_best = data.get("drop_sec")
        if raw_best is not None:
            best_drop_sec = max(0.0, float(raw_best))
        elif drops_list:
            best_drop_sec = drops_list[0]
        else:
            best_drop_sec = round(beat_offset + 4.0 * bar_sec, 3)

        if not drops_list:
            drops_list = [round(best_drop_sec, 3)]

        duration_sec = max(0.0, float(data.get("duration_sec") or 0.0))
        style = str(data.get("style") or "esports")

        return BeatMap(
            bpm=bpm,
            beat_offset=beat_offset,
            bar_sec=bar_sec,
            drops=tuple(drops_list),
            best_drop_sec=best_drop_sec,
            duration_sec=duration_sec,
            style=style,
        )
    except (OSError, KeyError, ValueError, TypeError) as exc:
        log.warning("failed reading beat map %s: %s", sidecar, exc)
        return None


def _ordered_drop_pool(beat_map: BeatMap) -> List[float]:
    """Return distinct usable track drops, placing ``best_drop_sec`` first."""
    pool: List[float] = []
    track_dur = max(0.0, float(beat_map.duration_sec))

    def _add(val: float) -> None:
        v = max(0.0, float(val))
        if track_dur > 0.5 and v >= track_dur - 0.25:
            return
        if all(abs(v - existing) > 0.5 for existing in pool):
            pool.append(v)

    _add(beat_map.best_drop_sec)
    for d in beat_map.drops:
        _add(d)
    if not pool:
        pool.append(max(0.0, min(float(beat_map.best_drop_sec), max(0.0, track_dur * 0.5))))
    return pool


def _filter_drop_times(drop_times: Sequence[float], total_duration: float) -> List[float]:
    """Sort and deduplicate valid climax timestamps inside ``(0.15, total - 0.15)``."""
    cleaned: List[float] = []
    for raw in sorted(float(t) for t in drop_times):
        if raw <= 0.15 or raw >= total_duration - 0.15:
            continue
        if cleaned and (raw - cleaned[-1]) < 0.65:
            continue
        cleaned.append(raw)
    return cleaned


def _format_tail_chain(
    in_label: str,
    total_duration: float,
    bgm_volume: float,
    fade_sec: float,
    out_label: str,
) -> str:
    vol = max(0.0, float(bgm_volume))
    parts = [
        f"atrim=0:{total_duration:.4f}",
        "asetpts=PTS-STARTPTS",
        f"volume={vol:.4f}",
    ]
    fade_d = min(max(0.0, float(fade_sec)), total_duration * 0.45)
    if fade_d >= 0.02:
        fade_st = max(0.0, total_duration - fade_d)
        parts.append(f"afade=t=out:st={fade_st:.4f}:d={fade_d:.4f}")
    return f"[{in_label}]" + ",".join(parts) + f"[{out_label}]"


def build_stitched_bgm_filter(
    bgm_input_idx: int,
    total_duration: float,
    drop_times: Sequence[float],
    beat_map: BeatMap,
    *,
    bgm_volume: float = 0.34,
    fade_sec: float = 0.40,
    out_label: str = "abgm",
) -> List[str]:
    """Build a pure FFmpeg ``filter_complex`` chain locking BGM drops to ``drop_times``.

    Exact crossfade timing invariant:
      Segment ``j`` is trimmed to ``D_j = (T_{j+1} - T_j) + xf_{j+1}``, faded
      with matching triangular ``afade`` ramps over each overlap ``xf``, placed
      at exact sample offset ``round(T_j * 48000)`` via ``adelay``, and summed
      with ``amix(normalize=0)``. Setting segment ``j``'s source start to
      ``src_drop - (drop_t - T_j)`` places ``src_drop`` at output time
      ``T_j + (drop_t - T_j) = drop_t`` with ``< 1 ms`` precision at 48 kHz.
    """
    total_duration = max(0.25, float(total_duration))
    bar_sec = max(0.5, float(beat_map.bar_sec or (4.0 * beat_map.beat_sec)))
    track_dur = float(beat_map.duration_sec or 0.0)
    beat_offset = max(0.0, float(beat_map.beat_offset or 0.0))
    if track_dur > 0.5 and beat_offset >= track_dur - 0.5:
        beat_offset = 0.0

    prefix = f"_bgm{bgm_input_idx}"
    base_label = f"{prefix}_base"
    filters: List[str] = [
        f"[{bgm_input_idx}:a]aformat=sample_rates={OUTPUT_SR}:channel_layouts=stereo,"
        f"asetpts=PTS-STARTPTS[{base_label}]"
    ]

    valid_drops = _filter_drop_times(drop_times, total_duration)

    # Edge case: no climax drops -> simple beat-offset-aligned loop + trim
    if not valid_drops:
        src_start = beat_offset
        need_end = src_start + total_duration + 0.25
        src_label = base_label
        if track_dur > 0.25 and need_end > track_dur - 0.05:
            reps = max(2, int(math.ceil(need_end / max(track_dur, 0.25))) + 1)
            rep_labels = [f"{prefix}_r{r}" for r in range(reps)]
            filters.append(
                f"[{base_label}]asplit={reps}" + "".join(f"[{lbl}]" for lbl in rep_labels)
            )
            src_label = f"{prefix}_loop"
            filters.append(
                "".join(f"[{lbl}]" for lbl in rep_labels)
                + f"concat=n={reps}:v=0:a=1[{src_label}]"
            )
        trimmed = f"{prefix}_trim"
        filters.append(
            f"[{src_label}]atrim=start={src_start:.4f}:duration={total_duration + 0.15:.4f},"
            f"asetpts=PTS-STARTPTS[{trimmed}]"
        )
        filters.append(_format_tail_chain(trimmed, total_duration, bgm_volume, fade_sec, out_label))
        return filters

    drop_pool = _ordered_drop_pool(beat_map)

    # Plan segments: [(out_start_T, src_start, is_drop_seg)]
    # Usually N+1 segments: opening hook S_0 + one drop segment S_{i+1} per climax drop.
    # If drop_0 is very close to 0 and track has enough pre-drop audio, fold S_0 into S_1.
    seg_starts: List[float] = []
    seg_src_starts: List[float] = []

    first_drop_t = valid_drops[0]
    first_src_drop = drop_pool[0]

    # Minimum opening hook length before seam into Drop 0
    min_hook = 0.60
    if first_drop_t <= 1.25 and first_src_drop >= first_drop_t:
        # Fold opening directly into Drop 0 segment -> zero extra seam, exact lock
        seg_starts.append(0.0)
        seg_src_starts.append(max(0.0, first_src_drop - first_drop_t))
        start_drop_idx = 1
    else:
        # Opening hook S_0 starts at beat_offset (aligned to bar downbeat)
        seg_starts.append(0.0)
        seg_src_starts.append(beat_offset)

        # Pick generous pre-drop buildup lead for Drop 0
        desired_lead_0 = min(first_src_drop, max(2.0 * bar_sec, first_drop_t * 0.55))
        max_lead_0 = min(first_src_drop, max(0.15, first_drop_t - min_hook))
        if first_drop_t <= min_hook + 0.15:
            # Very early drop with short track pre-drop: keep T_1 >= 0.10
            lead_0 = min(first_src_drop, max(0.05, first_drop_t - 0.10))
        else:
            lead_0 = _clamp(desired_lead_0, min(0.25, max_lead_0), max_lead_0)
        t_1 = first_drop_t - lead_0
        src_1 = max(0.0, first_src_drop - lead_0)
        seg_starts.append(t_1)
        seg_src_starts.append(src_1)
        start_drop_idx = 1

    # Add one drop-locked segment for each subsequent climax drop
    for i in range(start_drop_idx, len(valid_drops)):
        prev_drop_t = valid_drops[i - 1]
        drop_t = valid_drops[i]
        src_drop = drop_pool[i % len(drop_pool)]
        gap = drop_t - prev_drop_t

        # Leave at least ~52% of the inter-drop gap for previous chorus tail,
        # and give this segment up to ~2 bars (or 44% of gap) of natural pre-drop buildup.
        min_post_tail = min(max(0.45, gap * 0.52), max(0.30, gap - 0.25))
        max_lead = min(src_drop, max(0.15, gap - min_post_tail))
        desired_lead = min(src_drop, 2.0 * bar_sec, gap * 0.44)
        lead = _clamp(desired_lead, min(0.20, max_lead), max_lead)

        t_j = drop_t - lead
        # Guarantee strictly monotonic segment start times with safe margin
        if t_j <= seg_starts[-1] + 0.30:
            t_j = min(drop_t - 0.05, seg_starts[-1] + 0.30)
            lead = max(0.0, drop_t - t_j)
        src_j = max(0.0, src_drop - lead)

        seg_starts.append(t_j)
        seg_src_starts.append(src_j)

    n_segs = len(seg_starts)

    # Compute crossfade durations xf_j for j = 1..n_segs-1 and exact segment durations D_j
    xfades: List[float] = []
    seg_durs: List[float] = []
    for j in range(n_segs):
        if j < n_segs - 1:
            span = seg_starts[j + 1] - seg_starts[j]
            next_end = seg_starts[j + 2] if (j + 2) < n_segs else total_duration
            next_span = max(0.20, next_end - seg_starts[j + 1])
            xf = min(DEFAULT_XFADE_SEC, span * 0.35, next_span * 0.35)
            xf = max(0.02, round(xf, 4))
            xfades.append(xf)
            seg_durs.append(span + xf)
        else:
            # Final segment extends slightly past total_duration so final atrim is exact
            seg_durs.append(max(0.30, (total_duration - seg_starts[j]) + 0.25))

    # If any segment would read past track_dur (e.g. very short track), tile cleanly
    max_src_end = max(s + d for s, d in zip(seg_src_starts, seg_durs))
    src_label = base_label
    if track_dur > 0.25 and max_src_end > track_dur - 0.05:
        reps = max(2, int(math.ceil(max_src_end / max(track_dur, 0.25))) + 1)
        rep_labels = [f"{prefix}_r{r}" for r in range(reps)]
        filters.append(
            f"[{base_label}]asplit={reps}" + "".join(f"[{lbl}]" for lbl in rep_labels)
        )
        src_label = f"{prefix}_loop"
        filters.append(
            "".join(f"[{lbl}]" for lbl in rep_labels)
            + f"concat=n={reps}:v=0:a=1[{src_label}]"
        )

    # Split source once into n_segs branches, trim each segment, apply matching
    # triangular fade-in/out ramps at every seam, place each segment at its
    # exact sample-aligned output timestamp via adelay, and sum with normalize=0.
    #
    # Why afade(tri) + adelay(samples S) + amix(normalize=0) instead of chained
    # acrossfade?
    # 1. Sample-for-sample identical to acrossfade=c1=tri:c2=tri: during each
    #    overlap [T_j, T_j + xf_j], gain_prev(u) + gain_cur(u) = (1 - u) + u = 1.
    # 2. Immune to FFmpeg's chained acrossfade + asplit premature-EOF bug when
    #    segments seek non-monotonically across the source track (e.g. 47s -> 7s).
    # 3. Zero cumulative drift: every drop hits within <1 ms at 48 kHz.
    if n_segs == 1:
        seg_out = f"{prefix}_s0"
        filters.append(
            f"[{src_label}]atrim=start={seg_src_starts[0]:.4f}:duration={seg_durs[0]:.4f},"
            f"asetpts=PTS-STARTPTS[{seg_out}]"
        )
        stitched_label = seg_out
    else:
        split_labels = [f"{prefix}_in{j}" for j in range(n_segs)]
        filters.append(
            f"[{src_label}]asplit={n_segs}" + "".join(f"[{lbl}]" for lbl in split_labels)
        )
        seg_labels = [f"{prefix}_s{j}" for j in range(n_segs)]
        for j in range(n_segs):
            chain = [
                f"atrim=start={seg_src_starts[j]:.4f}:duration={seg_durs[j]:.4f}",
                "asetpts=PTS-STARTPTS",
            ]
            if j > 0:
                xf_in = xfades[j - 1]
                chain.append(f"afade=t=in:st=0:d={xf_in:.4f}:curve=tri")
            if j < n_segs - 1:
                xf_out = xfades[j]
                fade_out_st = max(0.0, seg_durs[j] - xf_out)
                chain.append(f"afade=t=out:st={fade_out_st:.4f}:d={xf_out:.4f}:curve=tri")
            delay_samples = int(round(seg_starts[j] * OUTPUT_SR))
            if delay_samples > 0:
                chain.append(f"adelay={delay_samples}S:all=1")
            filters.append(f"[{split_labels[j]}]" + ",".join(chain) + f"[{seg_labels[j]}]")

        stitched_label = f"{prefix}_mix"
        filters.append(
            "".join(f"[{lbl}]" for lbl in seg_labels)
            + f"amix=inputs={n_segs}:duration=longest:dropout_transition=0:normalize=0[{stitched_label}]"
        )

    filters.append(
        _format_tail_chain(stitched_label, total_duration, bgm_volume, fade_sec, out_label)
    )
    return filters

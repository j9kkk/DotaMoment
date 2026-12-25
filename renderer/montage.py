"""Dynamic combat montage engine: calibrated peak detection, beat-locked EDL & impact SFX.

Single-responsibility Audio-First combat editing core:

1. **Key-Event Anchored + Calibrated Peak Detection** (:func:`detect_clip_peak`):
   - When the replay analyzer provides exact ``key_events`` (e.g. hero kill /
     aegis snatch offsets inside each clip), anchors directly on the dramatic
     finishing kill and runs a fast ±1.5s local visual+audio transient scan to
     cancel out recording pre-roll jitter.
   - Falls back to full-clip FFmpeg ``scdet`` (``lavfi.scd.score``) + audio
     onset-flux detection (frame-to-frame RMS delta + excess loudness above
     median) with **no artificial positional bias** for legacy master tapes.
2. **Audio-First Beat/Drop-Locked Timeline Planning** (:class:`BeatGrid`,
   :func:`plan_hook_cuts`, :func:`plan_clip_phases`):
   - Driven directly by a real BGM :class:`audio_beats.BeatMap` (or fallback
     :class:`BeatGrid` when BGM is disabled/missing).
   - Every cold-open hook flash-cut advances by exact half-bars / bars so
     Main Fight 1 starts on an exact Bar Downbeat.
   - Every main combat clip solves its natural ``buildup`` speed (~1.25x,
     clamped to ``[1.10, 1.38]``) & window so ``buildup + engage`` equals an
     exact integer number of bars, landing the ``climax`` kill slow-mo (0.50x,
     1–1.5 bars) + white flash + zoom punch on an **exact musical Drop / Bar
     Downbeat (<15ms error)**.
   - Every ``exit`` phase runs at a gentle speed (~1.12x, clamped to
     ``[0.92, 1.30]``) so inter-fight transitions land on an exact Bar boundary
     with zero cumulative drift.
3. **Lightweight Cinema Impact SFX** (:func:`synthesize_impact_sfx_track`):
   - Synthesizes subtle stereo 48 kHz sub-bass drop booms on climax hits and
     directional air whooshes on transitions — designed to layer cleanly on top
     of real studio-mastered section-stitched BGM without any MIDI drum/synth bed.
"""

from __future__ import annotations

import array
import dataclasses
import logging
import math
import os
import re
import subprocess
import wave
from dataclasses import dataclass
from typing import Any, List, Mapping, Optional, Sequence, Tuple, Union

log = logging.getLogger("montage")

SAMPLE_RATE = 48000

BUILDUP_SPEED_DEFAULT = 1.25
BUILDUP_SPEED_MIN = 1.10
BUILDUP_SPEED_MAX = 1.38

EXIT_SPEED_DEFAULT = 1.12
EXIT_SPEED_MIN = 0.92
EXIT_SPEED_MAX = 1.30


@dataclass(frozen=True)
class BeatGrid:
    """Fallback musical tempo grid when no real BGM BeatMap is available."""
    bpm: float = 128.0
    beat_offset: float = 0.0
    style: str = "esports"

    @property
    def beat_sec(self) -> float:
        return 60.0 / max(60.0, float(self.bpm))

    @property
    def bar_sec(self) -> float:
        return 4.0 * self.beat_sec


def default_beat_grid(editing_mode: str) -> BeatGrid:
    """Return a default tempo grid for ``editing_mode`` when BGM BeatMap is absent."""
    if editing_mode == "combat_fast":
        return BeatGrid(bpm=132.0, beat_offset=0.0, style="edm")
    return BeatGrid(bpm=128.0, beat_offset=0.0, style="esports")


@dataclass(frozen=True)
class SubPhase:
    """One contiguous speed/effect sub-segment carved out of a master clip."""
    kind: str            # hook | buildup | engage | climax | exit | full
    src_start: float
    src_end: float
    speed: float         # >1 faster, <1 slow-mo
    zoom_start: float = 1.0
    zoom_end: float = 1.0
    impact_hit: bool = False  # triggers white flash + RGB split + shake + bass boom
    hit_stop_sec: float = 0.0  # optional freeze-frame hold at phase entry (climax hit-stop)
    micro_hit_offsets: Tuple[float, ...] = ()  # local output-sec timestamps for secondary kill punches

    @property
    def src_duration(self) -> float:
        return max(0.05, self.src_end - self.src_start)

    @property
    def out_duration(self) -> float:
        return round(max(0.0, float(self.hit_stop_sec)) + self.src_duration / self.speed, 3)


def _clamp(val: float, lo: float, hi: float) -> float:
    return max(lo, min(hi, val))


def _snap_to_frame(t: float, fps: int, *, hi: Optional[float] = None) -> float:
    """Snap a timestamp (seconds) onto the nearest ``1/fps`` frame grid point."""
    frame_rate = max(1, int(fps))
    n = int(round(max(0.0, float(t)) * frame_rate))
    if hi is not None:
        max_n = int(math.floor(max(0.0, float(hi)) * frame_rate + 1e-6))
        if n > max_n:
            n = max_n
    return round(n / float(frame_rate), 6)


# --------------------------------------------------------------------------- #
# 1. Climax peak detection (key-event anchor + ±1.5s local transient calibration)
# --------------------------------------------------------------------------- #
_SCDET_RE = re.compile(
    r"lavfi\.scd\.(?:score|mafd):\s*([0-9.]+).*?lavfi\.scd\.time:\s*([0-9.]+)"
)


def _scan_av_transients(clip_path: str, scan_start: float, scan_dur: float,
                        buckets_per_sec: float = 4.0) -> Tuple[List[float], List[float], List[float]]:
    """Measure visual scene-change score and audio RMS/onset in a window.

    Returns ``(vis_scores, aud_onset_scores, aud_excess_scores)`` indexed by
    ``int(rel_t * buckets_per_sec)``.
    """
    n_buckets = max(2, int(math.ceil(scan_dur * buckets_per_sec)))
    vis_scores = [0.0] * n_buckets
    rms_db: List[Optional[float]] = [None] * n_buckets

    seek_args = ["-ss", "%.3f" % scan_start, "-t", "%.3f" % scan_dur] if scan_start > 0.01 or scan_dur > 0 else []

    try:
        vproc = subprocess.run([
            "ffmpeg", "-hide_banner", *seek_args, "-i", clip_path,
            "-an", "-vf", "fps=4,scale=320:-2,scdet=t=0:s=1",
            "-f", "null", "-",
        ], capture_output=True, text=True, timeout=45)
        for m in _SCDET_RE.finditer(vproc.stderr or ""):
            score = float(m.group(1))
            t = float(m.group(2))
            idx = int(t * buckets_per_sec)
            if 0 <= idx < n_buckets:
                vis_scores[idx] = max(vis_scores[idx], score)
    except (OSError, subprocess.SubprocessError) as exc:
        log.warning("visual peak scan failed for %s: %s", clip_path, exc)

    try:
        reset_samples = max(1024, int(round(SAMPLE_RATE / buckets_per_sec)))
        aproc = subprocess.run([
            "ffmpeg", "-hide_banner", *seek_args, "-i", clip_path,
            "-vn", "-af",
            "astats=metadata=1:reset=%d,ametadata=print:key=lavfi.astats.Overall.RMS_level:file=-" % reset_samples,
            "-f", "null", "-",
        ], capture_output=True, text=True, timeout=45)
        cur_t = 0.0
        for line in (aproc.stdout or "").splitlines():
            tm = re.search(r"pts_time:([0-9.]+)", line)
            if tm:
                cur_t = float(tm.group(1))
            rm = re.search(r"RMS_level=(-?[0-9.]+)", line)
            if rm:
                db = float(rm.group(1))
                idx = int(cur_t * buckets_per_sec)
                if 0 <= idx < n_buckets:
                    prev = rms_db[idx]
                    rms_db[idx] = db if prev is None else max(prev, db)
    except (OSError, subprocess.SubprocessError) as exc:
        log.warning("audio peak scan failed for %s: %s", clip_path, exc)

    valid_dbs = sorted(d for d in rms_db if d is not None and d > -80.0)
    median_db = valid_dbs[len(valid_dbs) // 2] if valid_dbs else -30.0
    filled_db = [d if (d is not None and d > -80.0) else median_db for d in rms_db]

    # Audio transient onset (sudden dB jump on spell impact / kill SFX) + excess above median
    aud_onset = [0.0] * n_buckets
    aud_excess = [0.0] * n_buckets
    for i in range(n_buckets):
        if i > 0:
            aud_onset[i] = max(0.0, filled_db[i] - filled_db[i - 1])
        aud_excess[i] = max(0.0, filled_db[i] - median_db)

    return vis_scores, aud_onset, aud_excess


def _normalize_explicit_peaks(
    explicit_peaks: Sequence[Union[float, Mapping[str, Any]]],
) -> List[Tuple[float, str, float, str]]:
    """Normalize legacy floats or structured peak dicts to ``(offset, role, weight, type)``."""
    entries: List[Tuple[float, str, float, str]] = []
    for item in explicit_peaks:
        if isinstance(item, Mapping):
            raw_off = item.get("offset")
            if raw_off is None:
                raw_off = item.get("sec")
            if raw_off is None or isinstance(raw_off, bool):
                continue
            try:
                offset = float(raw_off)
            except (TypeError, ValueError):
                continue
            role = str(item.get("role") or "").strip().lower()
            ev_type = str(item.get("type") or "").strip().lower()
            raw_w = item.get("weight")
            weight = 0.0
            if raw_w is not None and not isinstance(raw_w, bool):
                try:
                    weight = float(raw_w)
                except (TypeError, ValueError):
                    weight = 0.0
            entries.append((offset, role, weight, ev_type))
        else:
            if isinstance(item, bool):
                continue
            try:
                offset = float(item)
            except (TypeError, ValueError):
                continue
            entries.append((offset, "", 0.0, ""))
    return entries


def _peak_rank_key(entry: Tuple[float, str, float, str]) -> Tuple[int, float, float]:
    """Rank candidate explicit peaks: ``role=='climax'`` > non-assist > setup/aftermath > assist,
    then highest ``weight``, then latest ``offset``."""
    offset, role, weight, ev_type = entry
    if role == "climax":
        role_rank = 3
    elif ev_type == "assist":
        role_rank = 0
    elif role in ("setup", "aftermath"):
        role_rank = 1
    else:
        role_rank = 2
    return (role_rank, weight, offset)


def _calibrate_anchor(clip_path: str, duration: float, anchor: float,
                      safe_lo: float, safe_hi: float) -> float:
    """Refine an explicit peak anchor within ``±1.5s`` using local AV transient flux."""
    if os.path.isfile(clip_path) and duration > 4.0:
        scan_start = max(0.0, anchor - 2.0)
        scan_dur = min(4.0, duration - scan_start)
        if scan_dur >= 1.5:
            bps = 4.0
            vis, onset, excess = _scan_av_transients(clip_path, scan_start, scan_dur, bps)
            max_v = max(vis) if vis else 0.0
            max_o = max(onset) if onset else 0.0
            max_e = max(excess) if excess else 0.0
            if max_v > 1.5 or max_o > 1.2:
                best_t = anchor
                best_s = -1.0
                for i in range(len(vis)):
                    t = scan_start + (i + 0.5) / bps
                    if abs(t - anchor) > 1.5 or t < safe_lo or t > safe_hi:
                        continue
                    nv = vis[i] / max(max_v, 1.0)
                    no = onset[i] / max(max_o, 1.0)
                    ne = excess[i] / max(max_e, 1.0)
                    # Gentle Gaussian preference toward analyzer's ground-truth kill timestamp
                    prox = 0.72 + 0.28 * math.exp(-((t - anchor) / 0.85) ** 2)
                    s = (0.50 * nv + 0.35 * no + 0.15 * ne) * prox
                    if s > best_s:
                        best_s = s
                        best_t = t
                log.info("calibrated peak for %s: anchor=%.2fs -> peak=%.2fs (max_v=%.1f max_o=%.1fdB)",
                         os.path.basename(clip_path), anchor, best_t, max_v, max_o)
                return round(best_t, 2)
    return round(anchor, 2)


def detect_clip_peak(
    clip_path: str,
    duration: float,
    explicit_peaks: Optional[Sequence[Union[float, Mapping[str, Any]]]] = None,
) -> float:
    """Return the timestamp (seconds within ``clip_path``) of the fiercest combat peak.

    - Accepts either legacy ``Sequence[float]`` offsets or structured event mappings
      (``{"offset": float, "role": str, "weight": float}``).
    - When ``explicit_peaks`` are supplied, prioritizes ``role == "climax"``,
      then highest ``weight``, then latest valid peak, and refines within a tight
      ``±1.5s`` window via visual+audio transient flux to compensate for recorder
      pre-roll jitter.
    - When ``explicit_peaks`` are absent (legacy master tapes), runs a full-clip
      ``scdet`` + audio-onset transient scan with zero artificial positional bias.
    """
    safe_lo = min(max(1.2, duration * 0.12), max(0.5, duration - 1.5))
    safe_hi = max(safe_lo + 0.5, duration - min(1.8, duration * 0.10))

    if explicit_peaks:
        entries = _normalize_explicit_peaks(explicit_peaks)
        if entries:
            valid = [e for e in entries if safe_lo <= e[0] <= safe_hi]
            if valid:
                best = max(valid, key=_peak_rank_key)
                anchor = best[0]
            else:
                best = max(entries, key=_peak_rank_key)
                anchor = _clamp(best[0], safe_lo, safe_hi)
            return _calibrate_anchor(clip_path, duration, anchor, safe_lo, safe_hi)

    if duration <= 4.5 or not os.path.isfile(clip_path):
        return round(duration * 0.55, 2)

    bps = 4.0
    vis_scores, aud_onset, aud_excess = _scan_av_transients(clip_path, 0.0, duration, bps)
    n_buckets = len(vis_scores)
    max_v = max(vis_scores) or 1.0
    max_o = max(aud_onset) or 1.0
    max_e = max(aud_excess) or 1.0

    best_t = duration * 0.55
    best_score = -1.0
    for i in range(n_buckets):
        t = (i + 0.5) / bps
        if t < safe_lo or t > safe_hi:
            continue
        # 0.75s local energy window (3 buckets @ 4Hz) favors spell bursts over single-frame glitches
        lo_i = max(0, i - 1)
        hi_i = min(n_buckets, i + 2)
        w_vis = sum(vis_scores[lo_i:hi_i]) / float(hi_i - lo_i) / max_v
        w_on = max(aud_onset[lo_i:hi_i]) / max_o
        w_ex = sum(aud_excess[lo_i:hi_i]) / float(hi_i - lo_i) / max_e
        score = 0.50 * w_vis + 0.32 * w_on + 0.18 * w_ex
        if score > best_score:
            best_score = score
            best_t = t

    log.info("peak detected for %s (dur=%.2fs): peak_t=%.2fs score=%.3f (max_v=%.1f max_o=%.1fdB)",
             os.path.basename(clip_path), duration, best_t, best_score, max_v, max_o)
    return round(best_t, 2)


def detect_clip_peaks(
    clip_path: str,
    duration: float,
    explicit_peaks: Optional[Sequence[Union[float, Mapping[str, Any]]]] = None,
    max_peaks: int = 3,
) -> List[float]:
    """Return up to ``max_peaks`` well-separated combat peak timestamps (chronological).

    Extensible multi-peak helper for multi-kill / teamfight montage editing.
    Prioritizes ``role == "climax"``, highest ``weight``, and latest timestamp when
    selecting from ``explicit_peaks``, deduplicating peaks closer than ``2.0s``.
    """
    limit = int(max_peaks)
    if limit <= 0:
        return []
    if limit == 1:
        return [detect_clip_peak(clip_path, duration, explicit_peaks=explicit_peaks)]

    safe_lo = min(max(1.2, duration * 0.12), max(0.5, duration - 1.5))
    safe_hi = max(safe_lo + 0.5, duration - min(1.8, duration * 0.10))

    if explicit_peaks:
        entries = _normalize_explicit_peaks(explicit_peaks)
        if entries:
            valid = [e for e in entries if safe_lo <= e[0] <= safe_hi]
            pool = valid if valid else entries
            ranked = sorted(pool, key=_peak_rank_key, reverse=True)
            chosen_anchors: List[float] = []
            for entry in ranked:
                anchor = entry[0] if valid else _clamp(entry[0], safe_lo, safe_hi)
                if any(abs(anchor - prev) < 2.0 for prev in chosen_anchors):
                    continue
                chosen_anchors.append(anchor)
                if len(chosen_anchors) >= limit:
                    break
            calibrated = [
                _calibrate_anchor(clip_path, duration, a, safe_lo, safe_hi)
                for a in chosen_anchors
            ]
            return sorted(calibrated)

    if duration <= 4.5 or not os.path.isfile(clip_path):
        return [round(duration * 0.55, 2)]

    bps = 4.0
    vis_scores, aud_onset, aud_excess = _scan_av_transients(clip_path, 0.0, duration, bps)
    n_buckets = len(vis_scores)
    max_v = max(vis_scores) or 1.0
    max_o = max(aud_onset) or 1.0
    max_e = max(aud_excess) or 1.0

    scored: List[Tuple[float, float]] = []
    for i in range(n_buckets):
        t = (i + 0.5) / bps
        if t < safe_lo or t > safe_hi:
            continue
        lo_i = max(0, i - 1)
        hi_i = min(n_buckets, i + 2)
        w_vis = sum(vis_scores[lo_i:hi_i]) / float(hi_i - lo_i) / max_v
        w_on = max(aud_onset[lo_i:hi_i]) / max_o
        w_ex = sum(aud_excess[lo_i:hi_i]) / float(hi_i - lo_i) / max_e
        score = 0.50 * w_vis + 0.32 * w_on + 0.18 * w_ex
        scored.append((score, t))

    scored.sort(key=lambda item: (-item[0], -item[1]))
    chosen: List[float] = []
    for _score, t in scored:
        if any(abs(t - prev) < 2.5 for prev in chosen):
            continue
        chosen.append(round(t, 2))
        if len(chosen) >= limit:
            break
    return sorted(chosen) if chosen else [round(duration * 0.55, 2)]


def detect_micro_hit_offsets(
    explicit_peaks: Optional[Sequence[Union[float, Mapping[str, Any]]]],
    primary_peak: float,
    *,
    min_spacing: float = 1.2,
    max_hits: int = 4,
) -> List[float]:
    """Detect secondary ``kill`` key_event offsets spaced >= ``min_spacing`` from ``primary_peak`` and each other."""
    if not explicit_peaks or max_hits <= 0:
        return []
    entries = _normalize_explicit_peaks(explicit_peaks)
    kill_offsets = sorted(
        offset for (offset, _role, _weight, ev_type) in entries
        if ev_type == "kill" and offset >= 0.0
    )
    chosen: List[float] = []
    spacing = max(0.2, float(min_spacing))
    for off in kill_offsets:
        if abs(off - float(primary_peak)) < spacing - 1e-6:
            continue
        if any(abs(off - prev) < spacing - 1e-6 for prev in chosen):
            continue
        chosen.append(round(off, 3))
        if len(chosen) >= int(max_hits):
            break
    return chosen


def attach_micro_hits(
    phases: Sequence[SubPhase],
    src_micro_hits: Sequence[float],
) -> Tuple[List[SubPhase], List[float]]:
    """Map clip-relative micro-hit offsets onto planned ``SubPhase`` local & unit timelines."""
    if not phases or not src_micro_hits:
        return list(phases), []
    updated: List[SubPhase] = []
    unit_hits: List[float] = []
    unit_cursor = 0.0
    for ph in phases:
        local_hits: List[float] = []
        for src_t in src_micro_hits:
            if ph.src_start + 0.05 <= src_t <= ph.src_end - 0.05:
                local_t = round(max(0.0, float(ph.hit_stop_sec)) + (src_t - ph.src_start) / ph.speed, 3)
                if ph.impact_hit and local_t < 0.35:
                    continue
                if local_t + 0.08 <= ph.out_duration:
                    local_hits.append(local_t)
                    unit_hits.append(round(unit_cursor + local_t, 3))
        if local_hits:
            updated.append(dataclasses.replace(ph, micro_hit_offsets=tuple(local_hits)))
        else:
            updated.append(ph)
        unit_cursor += ph.out_duration
    return updated, unit_hits


# --------------------------------------------------------------------------- #
# 2. Audio-First Beat/Drop-Locked Speed-Ramp EDL planning (pure, unit-tested)
# --------------------------------------------------------------------------- #
def plan_clip_phases(duration: float, peak_t: float, *,
                     trim_dead_air: bool = True,
                     speed_ramp: bool = True,
                     climax_zoom: float = 1.28,
                     target_clip_sec: float = 11.0,
                     fast_speed: float = BUILDUP_SPEED_DEFAULT,
                     slow_speed: float = 0.50,
                     hit_stop_sec: float = 0.0,
                     beat_grid: Optional[Any] = None,
                     transition_out: float = 0.0,
                     fps: int = 60) -> List[SubPhase]:
    """Carve a raw master clip into beat-locked speed-ramped combat phases.

    Accepts either an :class:`audio_beats.BeatMap` or a :class:`BeatGrid` as
    ``beat_grid``. When ``speed_ramp=True``, aligns:

    - ``buildup`` (~1.25x, clamped ``[1.10, 1.38]``) + ``engage`` (1.0x, 1 bar)
      to an **exact integer number of musical bars** so the ``climax`` slow-mo
      impact hits on an exact musical Drop / Bar Downbeat (<15ms error).
    - ``climax`` (0.50x slow-mo, 1–1.5 bars) anchored tightly at ``peak_t - 0.08s``
      so the killing blow lands inside the white flash + zoom punch + bass boom.
    - ``exit`` (~1.12x, clamped ``[0.92, 1.30]``) sized so
      ``unit_duration - transition_out`` is an **exact integer number of bars**,
      keeping the next fight locked to the musical grid with zero drift.
    - All phase source boundaries (``src_start`` / ``src_end``) are snapped to the
      ``1/fps`` frame grid with exact contiguity, and every non-climax seam
      enforces ``phases[i].zoom_end == phases[i+1].zoom_start``.
    """
    duration = max(0.5, float(duration))
    peak_t = _clamp(float(peak_t), min(1.0, duration * 0.25), max(duration - 0.6, duration * 0.5))
    grid = beat_grid or BeatGrid(bpm=128.0)
    beat = float(grid.beat_sec)
    bar = float(grid.bar_sec)
    buildup_target = _clamp(float(fast_speed), BUILDUP_SPEED_MIN, BUILDUP_SPEED_MAX)
    tr_out = max(0.0, float(transition_out))
    frame_rate = max(1, int(fps))

    if not speed_ramp:
        if trim_dead_air and duration > target_clip_sec:
            win_start = _clamp(peak_t - target_clip_sec * 0.65, 0.0, max(0.0, duration - target_clip_sec))
            win_end = min(duration, win_start + target_clip_sec)
        else:
            win_start, win_end = 0.0, duration
        s0 = _snap_to_frame(win_start, frame_rate, hi=duration)
        s1 = _snap_to_frame(win_end, frame_rate, hi=duration)
        if s1 <= s0:
            s1 = _snap_to_frame(duration, frame_rate, hi=duration)
        return [SubPhase("full", s0, s1, 1.0,
                         1.0, 1.0, impact_hit=False)]

    # Anchor climax impact tightly right on the kill blow (0.08s lead -> 0.16s at 0.5x slow-mo)
    c_start = _snap_to_frame(
        _clamp(peak_t - 0.08, min(0.5, duration * 0.2), max(0.5, duration - 0.65)),
        frame_rate, hi=duration,
    )
    avail_post = max(0.4, duration - c_start)

    # Pre-climax bar budget: buildup (~1.25x) + 1-bar real-time engage (1.0x)
    phases: List[SubPhase] = []
    if c_start >= bar + 1.8 and trim_dead_air:
        e_start = _snap_to_frame(c_start - bar, frame_rate, hi=c_start)
        actual_engage_out = max(0.05, c_start - e_start)
        avail_b = e_start
        # 2 bars buildup + 1 bar engage = 3 bars pre-drop for ~10s+ targets, else 1+1 = 2 bars
        want_buildup_bars = (
            2 if (avail_b >= 2.0 * bar * BUILDUP_SPEED_MIN and target_clip_sec >= 10.0) else 1
        )
        # Compensate engage's 1/fps frame snap so (buildup + engage) hits exact integer bars
        buildup_out = max(0.5, (want_buildup_bars + 1) * bar - actual_engage_out)
        if avail_b >= buildup_out * BUILDUP_SPEED_MIN:
            target_src = min(avail_b, buildup_out * buildup_target)
            b_speed = _clamp(target_src / buildup_out, BUILDUP_SPEED_MIN, BUILDUP_SPEED_MAX)
            b_src = min(avail_b, buildup_out * b_speed)
            win_start = _snap_to_frame(max(0.0, e_start - b_src), frame_rate, hi=e_start)
            actual_b_src = max(0.05, e_start - win_start)
            b_speed = round(_clamp(actual_b_src / buildup_out, BUILDUP_SPEED_MIN, BUILDUP_SPEED_MAX), 4)
            phases.append(SubPhase(
                "buildup", win_start, e_start,
                speed=b_speed, zoom_start=1.0, zoom_end=1.04, impact_hit=False,
            ))
            phases.append(SubPhase(
                "engage", e_start, c_start,
                speed=1.0, zoom_start=1.04, zoom_end=1.10, impact_hit=False,
            ))
        else:
            # Not enough pre-roll for buildup: keep exact 1-bar engage
            phases.append(SubPhase(
                "engage", e_start, c_start,
                speed=1.0, zoom_start=1.02, zoom_end=1.08, impact_hit=False,
            ))
    elif c_start >= bar:
        e_start = _snap_to_frame(c_start - bar, frame_rate, hi=c_start)
        actual_engage_out = max(0.05, c_start - e_start)
        has_buildup = False
        if not trim_dead_air and e_start >= bar * BUILDUP_SPEED_MIN:
            b_bars = max(1, int(round((e_start / buildup_target) / bar)))
            while b_bars > 1 and e_start < ((b_bars + 1) * bar - actual_engage_out) * BUILDUP_SPEED_MIN:
                b_bars -= 1
            b_out = max(0.5, (b_bars + 1) * bar - actual_engage_out)
            if e_start >= b_out * BUILDUP_SPEED_MIN:
                b_speed = _clamp(e_start / b_out, BUILDUP_SPEED_MIN, BUILDUP_SPEED_MAX)
                b_src = min(e_start, b_out * b_speed)
                win_start = _snap_to_frame(max(0.0, e_start - b_src), frame_rate, hi=e_start)
                actual_b_src = max(0.05, e_start - win_start)
                b_speed = round(_clamp(actual_b_src / b_out, BUILDUP_SPEED_MIN, BUILDUP_SPEED_MAX), 4)
                phases.append(SubPhase(
                    "buildup", win_start, e_start,
                    speed=b_speed, zoom_start=1.0, zoom_end=1.04, impact_hit=False,
                ))
                has_buildup = True
        phases.append(SubPhase(
            "engage", e_start, c_start,
            speed=1.0,
            zoom_start=(1.04 if has_buildup else 1.02),
            zoom_end=(1.10 if has_buildup else 1.08),
            impact_hit=False,
        ))
    elif c_start >= 2.0 * beat:
        e_start = _snap_to_frame(c_start - 2.0 * beat, frame_rate, hi=c_start)
        phases.append(SubPhase(
            "engage", e_start, c_start,
            speed=1.0, zoom_start=1.02, zoom_end=1.08, impact_hit=False,
        ))
    elif c_start >= 0.4:
        phases.append(SubPhase(
            "engage", 0.0, c_start,
            speed=1.0, zoom_start=1.02, zoom_end=1.08, impact_hit=False,
        ))

    # Climax slow-mo: exact 6 beats (1.5 bars) if enough tail remains for a gentle exit, else 4 beats (1.0 bar)
    slow_target = _clamp(float(slow_speed), 0.30, 1.0)
    lo_slow = min(0.35, max(0.25, slow_target - 0.08))
    hi_slow = max(0.75, min(1.0, slow_target + 0.08))
    need_for_6 = 6 * beat * slow_target + (0.5 * bar + tr_out) * EXIT_SPEED_MIN
    climax_beats = 6 if avail_post >= need_for_6 else 4
    climax_out = climax_beats * beat
    want_hs = _clamp(float(hit_stop_sec), 0.0, 0.25)
    applied_hs = round(want_hs, 3) if (want_hs > 0.005 and slow_target < 0.70 and climax_out - want_hs >= 0.55) else 0.0
    moving_out = max(0.55, climax_out - applied_hs)
    climax_src = min(avail_post, moving_out * slow_target)
    if climax_src < moving_out * slow_target * 0.75:
        moving_out = max(0.8 - applied_hs, round(climax_src / slow_target, 3))
    c_end = _snap_to_frame(min(duration, c_start + climax_src), frame_rate, hi=duration)
    actual_c_src = max(0.05, c_end - c_start)
    actual_slow = round(_clamp(actual_c_src / max(0.2, moving_out), lo_slow, hi_slow), 4)
    if applied_hs > 0.0 and actual_slow >= 0.70:
        applied_hs = 0.0
        actual_slow = round(_clamp(actual_c_src / max(0.2, climax_out), lo_slow, hi_slow), 4)

    z_peak = max(1.0, float(climax_zoom))
    climax_zoom_end = max(1.04, z_peak - 0.08)
    phases.append(SubPhase(
        "climax", c_start, c_end,
        speed=actual_slow, zoom_start=z_peak, zoom_end=climax_zoom_end,
        impact_hit=True, hit_stop_sec=applied_hs,
    ))

    # Exit phase: pad out to exact integer Bar multiple PLUS transition_out so the
    # next clip starts on an exact musical Bar Downbeat after xfade overlap.
    rem_src = max(0.0, duration - c_end)
    cur_out = sum(p.out_duration for p in phases)
    min_total_net = cur_out + 0.7
    target_bars = max(1, int(math.ceil(min_total_net / bar)))
    # Add 1 extra breathing bar only when aftermath footage cleanly covers it at gentle exit speed
    next_exit_out = ((target_bars + 1) * bar) - cur_out + tr_out
    if (target_bars * bar) < (target_clip_sec - 0.8) and rem_src >= next_exit_out * EXIT_SPEED_MIN:
        target_bars += 1
    exit_out = max(0.55, (target_bars * bar) - cur_out + tr_out)

    if rem_src >= 0.55:
        desired_src = min(rem_src, exit_out * EXIT_SPEED_DEFAULT)
        ex_speed = _clamp(desired_src / exit_out, EXIT_SPEED_MIN, EXIT_SPEED_MAX)
        ex_src = min(rem_src, exit_out * ex_speed)
        if ex_src >= 0.45:
            ex_end = _snap_to_frame(min(duration, c_end + ex_src), frame_rate, hi=duration)
            if ex_end > c_end:
                actual_ex_src = max(0.05, ex_end - c_end)
                raw_speed = actual_ex_src / exit_out
                if raw_speed >= EXIT_SPEED_MIN:
                    ex_speed = round(_clamp(raw_speed, EXIT_SPEED_MIN, EXIT_SPEED_MAX), 4)
                else:
                    # Ultra-short post-peak tail fallback: relax floor slightly to preserve bar lock
                    ex_speed = round(_clamp(raw_speed, 0.70, EXIT_SPEED_MAX), 4)
                phases.append(SubPhase(
                    "exit", c_end, ex_end,
                    speed=ex_speed, zoom_start=climax_zoom_end, zoom_end=1.0, impact_hit=False,
                ))

    return phases


def plan_hook_cuts(clip_durations: Sequence[float], peaks: Sequence[float],
                   max_cuts: int = 3, cut_sec: float = 1.15, *,
                   beat_grid: Optional[Any] = None,
                   flash_transition: float = 0.12,
                   exit_transition: float = 0.28,
                   fps: int = 60) -> List[Tuple[int, SubPhase]]:
    """Build a beat-locked cold-open flash-cut hook from the hottest kill moments.

    Every cut advances on exact half-bars / bars so Fight 1 lands squarely on
    Bar 2 (1–2 hooks) or Bar 3 (3 hooks) with zero drift, with source cut
    boundaries aligned to the ``1/fps`` frame grid.
    """
    if not clip_durations or len(clip_durations) != len(peaks):
        return []
    grid = beat_grid or BeatGrid(bpm=128.0)
    beat = float(grid.beat_sec)
    frame_rate = max(1, int(fps))
    count = min(max_cuts, len(clip_durations))

    if len(clip_durations) == 1:
        indices = [0]
    else:
        step = max(1, len(clip_durations) // count)
        indices = list(range(0, len(clip_durations), step))[:count]

    # Exact beat schedule per cut so total net hook length is an exact Bar multiple:
    # 1 cut -> 4 beats (1 bar); 2 cuts -> 2+2=4 beats (1 bar); 3 cuts -> 2+2+4=8 beats (2 bars)
    if len(indices) == 1:
        beat_spans = [4]
    elif len(indices) == 2:
        beat_spans = [2, 2]
    else:
        beat_spans = [2, 2, 4][:len(indices)]

    chosen: List[Tuple[int, SubPhase]] = []
    for hi, (ci, n_beats) in enumerate(zip(indices, beat_spans)):
        dur, pk = clip_durations[ci], peaks[ci]
        is_last = (hi == len(indices) - 1)
        tr_out = exit_transition if is_last else flash_transition
        want_out = n_beats * beat + tr_out
        # Anchor directly on the hero kill (0.10s lead-in so impact explodes immediately)
        src_len = min(dur, want_out)
        s0 = _snap_to_frame(_clamp(pk - 0.10, 0.0, max(0.0, dur - src_len)), frame_rate, hi=dur)
        s1 = _snap_to_frame(min(dur, s0 + src_len), frame_rate, hi=dur)
        if s1 - s0 >= 0.45:
            speed = round(_clamp((s1 - s0) / want_out, 0.65, 1.35), 4)
            chosen.append((ci, SubPhase(
                "hook", s0, s1,
                speed=speed, zoom_start=1.16, zoom_end=1.26, impact_hit=True,
            )))
    return chosen


# --------------------------------------------------------------------------- #
# 3. Lightweight cinema impact SFX (sub-bass drop booms + transition whooshes)
# --------------------------------------------------------------------------- #
def _load_wav_mono_resampled(wav_path: str, target_sr: int = SAMPLE_RATE) -> Optional[List[float]]:
    """Load a 16-bit PCM WAV sample and linearly resample to ``target_sr`` mono floats."""
    if not wav_path or not os.path.isfile(wav_path):
        return None
    try:
        with wave.open(wav_path, "rb") as wf:
            ch = wf.getnchannels()
            sw = wf.getsampwidth()
            sr = wf.getframerate()
            raw = wf.readframes(wf.getnframes())
        if sw != 2 or sr <= 0 or not raw:
            return None
        pcm = array.array("h")
        pcm.frombytes(raw)
        if ch > 1:
            mono = [
                sum(pcm[i + c] for c in range(ch)) / (ch * 32768.0)
                for i in range(0, len(pcm) - ch + 1, ch)
            ]
        else:
            mono = [s / 32768.0 for s in pcm]
        if sr == target_sr or len(mono) < 2:
            return mono
        out_len = max(1, int(round(len(mono) * float(target_sr) / float(sr))))
        ratio = float(len(mono) - 1) / float(max(1, out_len - 1))
        out: List[float] = []
        for i in range(out_len):
            pos = i * ratio
            lo = int(pos)
            hi = min(len(mono) - 1, lo + 1)
            frac = pos - lo
            out.append(mono[lo] * (1.0 - frac) + mono[hi] * frac)
        return out
    except (OSError, wave.Error, ValueError):
        return None


def synthesize_impact_sfx_track(total_duration: float,
                                hit_times: Sequence[float],
                                whoosh_times: Sequence[float],
                                out_wav: str,
                                *,
                                micro_hit_times: Sequence[float] = (),
                                sfx_pack_files: Optional[Mapping[str, str]] = None) -> str:
    """Write a stereo 48kHz WAV containing subtle cinema sub-bass booms, hit-markers, and transition whooshes.

    When ``sfx_pack_files`` provides CC0 WAV assets (``hit``, ``whoosh``, ``micro_hit``),
    those pack samples are mixed directly into the timeline; otherwise falls back to
    built-in procedural synthesis.
    """
    n_samples = max(SAMPLE_RATE, int(round(total_duration * SAMPLE_RATE)))
    buf_l = array.array("f", [0.0]) * n_samples
    buf_r = array.array("f", [0.0]) * n_samples

    pack_hit = _load_wav_mono_resampled(sfx_pack_files.get("hit", "")) if sfx_pack_files else None
    pack_whoosh = _load_wav_mono_resampled(sfx_pack_files.get("whoosh", "")) if sfx_pack_files else None
    pack_micro = _load_wav_mono_resampled(sfx_pack_files.get("micro_hit", "")) if sfx_pack_files else None

    def mix_sample(samples: Sequence[float], t0: float, gain: float) -> None:
        start = int(round(t0 * SAMPLE_RATE))
        for i, val in enumerate(samples):
            idx = start + i
            if 0 <= idx < n_samples:
                v = val * gain
                buf_l[idx] += v
                buf_r[idx] += v

    def add_bass_drop(t0: float, gain: float = 0.72) -> None:
        if pack_hit is not None:
            mix_sample(pack_hit, t0, gain)
            return
        start = int(round(t0 * SAMPLE_RATE))
        dur_s = int(0.80 * SAMPLE_RATE)
        phase = 0.0
        for i in range(dur_s):
            idx = start + i
            if idx < 0 or idx >= n_samples:
                continue
            u = i / float(SAMPLE_RATE)
            freq = 36.0 + 104.0 * math.exp(-u * 10.5)
            phase += 2.0 * math.pi * freq / SAMPLE_RATE
            env = min(1.0, u / 0.005) * math.exp(-u * 4.0)
            val = math.tanh(math.sin(phase) * 1.75) * env * gain
            if u < 0.020:
                val += math.sin(2.0 * math.pi * 680.0 * u) * (1.0 - u / 0.020) * 0.20 * gain
            buf_l[idx] += val
            buf_r[idx] += val

    def add_micro_hit_tick(t0: float, gain: float = 0.46) -> None:
        if pack_micro is not None:
            mix_sample(pack_micro, t0, gain)
            return
        start = int(round(t0 * SAMPLE_RATE))
        dur_s = int(0.068 * SAMPLE_RATE)
        hi_phase = 0.0
        lo_phase = 0.0
        for i in range(dur_s):
            idx = start + i
            if idx < 0 or idx >= n_samples:
                continue
            u = i / float(SAMPLE_RATE)
            # Crisp esports hit-marker tick (2200->1400 Hz fast chirp) + tight punch (190->95 Hz)
            hi_freq = 1400.0 + 800.0 * math.exp(-u * 140.0)
            lo_freq = 95.0 + 95.0 * math.exp(-u * 55.0)
            hi_phase += 2.0 * math.pi * hi_freq / SAMPLE_RATE
            lo_phase += 2.0 * math.pi * lo_freq / SAMPLE_RATE
            hi_env = min(1.0, u / 0.0015) * math.exp(-u * 95.0)
            lo_env = min(1.0, u / 0.0025) * math.exp(-u * 42.0)
            val = (0.55 * math.sin(hi_phase) * hi_env + 0.45 * math.sin(lo_phase) * lo_env) * gain
            buf_l[idx] += val
            buf_r[idx] += val

    def add_whoosh(t0: float, gain: float = 0.28) -> None:
        if pack_whoosh is not None:
            mix_sample(pack_whoosh, max(0.0, t0 - 0.16), gain)
            return
        start = int(round((t0 - 0.16) * SAMPLE_RATE))
        dur_s = int(0.32 * SAMPLE_RATE)
        state = (start * 1103515245 + 1234567) & 0x7FFFFFFF
        lp = 0.0
        for i in range(dur_s):
            idx = start + i
            if idx < 0 or idx >= n_samples:
                continue
            u = i / float(dur_s)
            env = math.sin(math.pi * u) ** 1.6
            state = (1103515245 * state + 12345) & 0x7FFFFFFF
            noise = (state / 1073741824.0) - 1.0
            cutoff = 0.04 + 0.25 * env
            lp += cutoff * (noise - lp)
            pan = 0.5 + 0.35 * (2.0 * u - 1.0)
            val = lp * env * gain
            buf_l[idx] += val * (1.0 - pan) * 1.4
            buf_r[idx] += val * pan * 1.4

    for wt in whoosh_times:
        add_whoosh(float(wt))
    for mt in micro_hit_times:
        add_micro_hit_tick(float(mt))
    for ht in hit_times:
        add_bass_drop(float(ht))

    os.makedirs(os.path.dirname(out_wav) or ".", exist_ok=True)
    pcm = array.array("h")
    tanh = math.tanh
    for i in range(n_samples):
        l_i = int(_clamp(tanh(buf_l[i] * 1.05), -0.98, 0.98) * 32767)
        r_i = int(_clamp(tanh(buf_r[i] * 1.05), -0.98, 0.98) * 32767)
        pcm.append(l_i)
        pcm.append(r_i)

    with wave.open(out_wav, "wb") as wf:
        wf.setnchannels(2)
        wf.setsampwidth(2)
        wf.setframerate(SAMPLE_RATE)
        wf.writeframes(pcm.tobytes())
    return out_wav

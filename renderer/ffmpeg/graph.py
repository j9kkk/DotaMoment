"""FFmpeg input registry, timeline math, and plan data structures."""

from __future__ import annotations

from dataclasses import dataclass, field
from typing import Dict, List, Optional, Sequence, Tuple

from templates import Template


@dataclass(frozen=True)
class Segment:
    kind: str            # intro | clip | outro
    video_input: int
    audio_input: int
    duration: float
    clip_index: int = -1


@dataclass
class ComposePlan:
    cmd: List[str]
    graph: str
    expected_duration: float
    badge_windows: List[Tuple[int, float, float]]
    headline_window: Optional[Tuple[float, float]] = None
    has_watermark: bool = False
    callout_windows: List[Tuple[int, float, float]] = field(default_factory=list)
    recommended_poster_sec: Optional[float] = None


@dataclass
class MontagePlan:
    cmd: List[str]
    graph: str
    expected_duration: float
    hit_times: List[float]
    whoosh_times: List[float]
    badge_windows: List[Tuple[int, float, float]]
    peaks: List[float]
    drop_times: List[float]
    hook_end: float = 0.0
    bpm: float = 128.0
    buildup_speeds: List[float] = field(default_factory=list)
    bgm_stitched: bool = False
    micro_hit_times: List[float] = field(default_factory=list)
    callout_windows: List[Tuple[int, float, float]] = field(default_factory=list)
    recommended_poster_sec: Optional[float] = None


@dataclass
class GraphicAndAudioInputs:
    badge_inputs: Dict[int, int]
    headline_input: Optional[int]
    fg_frame_input: Optional[int]
    watermark_input: Optional[int]
    bgm_input: Optional[int]
    sfx_input: Optional[int]


class InputRegistry:
    """Sequential FFmpeg input registrar that keeps ``cmd`` and stream indices in lockstep."""

    def __init__(self, initial_cmd: Optional[List[str]] = None) -> None:
        self.cmd: List[str] = (
            list(initial_cmd)
            if initial_cmd is not None
            else ["ffmpeg", "-hide_banner", "-loglevel", "warning", "-nostdin", "-y"]
        )
        self.next_index: int = 0

    def add(self, *args: str) -> int:
        """Append one FFmpeg ``-i`` argument sequence and return its allocated input index."""
        idx = self.next_index
        self.cmd.extend(args)
        self.next_index += 1
        return idx

    def add_file(self, path: str) -> int:
        return self.add("-i", path)

    def add_trimmed_file(self, path: str, src_start: float, src_duration: float) -> int:
        return self.add("-ss", "%.3f" % src_start, "-t", "%.3f" % src_duration, "-i", path)

    def add_still_with_silence(self, png: Optional[str], duration: float, fps: int, what: str) -> Tuple[int, int]:
        if not png:
            raise ValueError("%s已启用但缺少预渲染 PNG" % what)
        v_idx = self.add("-loop", "1", "-framerate", str(fps), "-t", "%.3f" % duration, "-i", png)
        a_idx = self.add("-f", "lavfi", "-t", "%.3f" % duration, "-i", "anullsrc=r=48000:cl=stereo")
        return v_idx, a_idx

    def add_looped_still(self, png: str, duration: float, fps: int) -> int:
        return self.add("-loop", "1", "-framerate", str(fps), "-t", "%.3f" % duration, "-i", png)

    def register_overlays_and_audio(
        self,
        template: Template,
        clip_count: int,
        *,
        badge_pngs: Optional[Sequence[str]] = None,
        headline_png: Optional[str] = None,
        fg_frame_png: Optional[str] = None,
        watermark_png: Optional[str] = None,
        bgm_path: Optional[str] = None,
        bgm_loop: bool = True,
        sfx_wav_path: Optional[str] = None,
    ) -> GraphicAndAudioInputs:
        """Register overlay graphics and BGM/SFX inputs in canonical index order."""
        badge_inputs: Dict[int, int] = {}
        if template.badge.enabled:
            if not badge_pngs or len(badge_pngs) != clip_count:
                raise ValueError("角标已启用但预渲染角标数量与片段不一致")
            for i, png in enumerate(badge_pngs):
                badge_inputs[i] = self.add_file(png)

        headline_input: Optional[int] = None
        if template.headline.enabled:
            if not headline_png:
                raise ValueError("大字报已启用但缺少预渲染 PNG")
            headline_input = self.add_file(headline_png)

        fg_frame_input: Optional[int] = None
        if fg_frame_png and headline_input is None:
            fg_frame_input = self.add_file(fg_frame_png)

        watermark_input: Optional[int] = None
        if watermark_png:
            watermark_input = self.add_file(watermark_png)

        bgm_input: Optional[int] = None
        if bgm_path:
            if bgm_loop:
                bgm_input = self.add("-stream_loop", "-1", "-i", bgm_path)
            else:
                bgm_input = self.add_file(bgm_path)

        sfx_input: Optional[int] = None
        if sfx_wav_path:
            sfx_input = self.add_file(sfx_wav_path)

        return GraphicAndAudioInputs(
            badge_inputs=badge_inputs,
            headline_input=headline_input,
            fg_frame_input=fg_frame_input,
            watermark_input=watermark_input,
            bgm_input=bgm_input,
            sfx_input=sfx_input,
        )


def _pick_best_clip_index(count: int, clip_scores: Optional[Sequence[float]] = None) -> int:
    """Pick the highest-scoring clip index (ties -> first; fallback -> 0)."""
    if count <= 0:
        return 0
    if not clip_scores:
        return 0
    best_i = 0
    best_s = float("-inf")
    for i in range(min(count, len(clip_scores))):
        try:
            s = float(clip_scores[i])
        except (TypeError, ValueError):
            s = 0.0
        if s > best_s:
            best_s = s
            best_i = i
    return best_i


def clamp_poster_sec(target: float, total: float) -> float:
    """Clamp a recommended poster timestamp cleanly inside ``[0.1, total - 0.1]``."""
    tot = max(0.0, float(total))
    if tot <= 0.25:
        return round(max(0.0, tot * 0.5), 3)
    return round(max(0.1, min(tot - 0.1, float(target))), 3)


def build_timeline(durations: Sequence[float], transition: float) -> Tuple[List[float], float]:
    """Return ``(segment_starts, total_duration)`` for an xfade chain."""
    if not durations:
        raise ValueError("至少需要一段素材")
    if transition < 0:
        raise ValueError("转场时长不能为负: %r" % (transition,))
    starts: List[float] = []
    cursor = 0.0
    for i, duration in enumerate(durations):
        if duration <= 0:
            raise ValueError("片段 %d 时长非法: %r" % (i, duration))
        starts.append(round(cursor, 3))
        cursor = cursor + duration - transition
    if len(durations) > 1 and transition > 0:
        for i, duration in enumerate(durations):
            if duration <= transition:
                raise ValueError("片段 %d 时长 %.2fs 不足以容纳 %.2fs 转场"
                                 % (i, duration, transition))
    total = round(starts[-1] + durations[-1], 3)
    return starts, total


def badge_windows(segments: Sequence[Segment], starts: Sequence[float], total: float,
                  transition: float) -> List[Tuple[int, Tuple[float, float]]]:
    """Per-clip badge windows on the composed timeline."""
    windows: List[Tuple[int, Tuple[float, float]]] = []
    clip_positions = [i for i, seg in enumerate(segments) if seg.kind == "clip"]
    for seg_i in clip_positions:
        seg = segments[seg_i]
        begin = 0.0 if seg_i == 0 else round(starts[seg_i] + transition / 2.0, 3)
        end = (total if seg_i == len(segments) - 1
               else round(starts[seg_i + 1] + transition / 2.0, 3))
        if end <= begin:
            raise ValueError("片段 %d 的角标窗口为空 (%.3f..%.3f)" % (seg.clip_index, begin, end))
        windows.append((seg.clip_index, (begin, end)))
    return windows


def body_window(segments: Sequence[Segment], starts: Sequence[float], total: float,
                transition: float) -> Tuple[float, float]:
    """Continuous output-time window covering all clip segments (excluding intro/outro)."""
    windows = badge_windows(segments, starts, total, transition)
    if not windows:
        raise ValueError("时间线中不存在主体片段")
    return windows[0][1][0], windows[-1][1][1]

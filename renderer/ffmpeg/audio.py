"""Shared FFmpeg audio chains, BGM/SFX mixing, sidechain ducking, and loudnorm."""

from __future__ import annotations

import logging
import shutil
import subprocess
from functools import lru_cache
from typing import Any, List, Optional, Sequence

import audio_beats
import montage
from ffmpeg.graph import Segment
from templates import Template

log = logging.getLogger("compositor")


@lru_cache(maxsize=None)
def _has_ffmpeg_filter(filter_name: str) -> bool:
    """Return True if the installed FFmpeg supports ``filter_name`` (defaults True if ffmpeg absent)."""
    if not shutil.which("ffmpeg"):
        return True
    try:
        proc = subprocess.run(
            ["ffmpeg", "-hide_banner", "-filters"],
            capture_output=True, text=True, timeout=10,
        )
        if proc.returncode != 0:
            return True
        return filter_name in (proc.stdout or "")
    except (OSError, subprocess.SubprocessError):
        return True


def _atempo_chain(speed: float) -> str:
    """Build chained FFmpeg ``atempo`` filters for any speed in ``[0.25, 4.0]``."""
    s = max(0.25, min(4.0, float(speed)))
    if abs(s - 1.0) < 0.01:
        return ""
    stages: List[str] = []
    while s > 2.0:
        stages.append("atempo=2.000")
        s /= 2.0
    while s < 0.5:
        stages.append("atempo=0.500")
        s /= 0.5
    stages.append("atempo=%.3f" % s)
    return ",".join(stages)


def _audio_chain(seg: Segment, n: int) -> str:
    return (
        "[%d:a]asetpts=PTS-STARTPTS,aresample=48000,"
        "aformat=sample_fmts=fltp:channel_layouts=stereo,"
        "atrim=0:%.3f,asetpts=PTS-STARTPTS[a%d]"
        % (seg.audio_input, seg.duration, n)
    )


def _phase_audio_chain(a_input: int, phase: montage.SubPhase, out_label: str) -> str:
    tempo = _atempo_chain(phase.speed)
    parts = [
        "asetpts=PTS-STARTPTS",
        "aresample=48000",
        "aformat=sample_fmts=fltp:channel_layouts=stereo",
    ]
    if tempo:
        parts.append(tempo)
    if phase.speed < 0.70:
        parts.append("lowpass=f=4800")
    if float(phase.hit_stop_sec) > 0.005:
        delay_ms = max(1, int(round(float(phase.hit_stop_sec) * 1000.0)))
        parts.append("adelay=%d|%d" % (delay_ms, delay_ms))
    parts.append("atrim=0:%.3f" % phase.out_duration)
    parts.append("asetpts=PTS-STARTPTS")
    return "[%d:a]%s[%s]" % (a_input, ",".join(parts), out_label)


def append_bgm_and_sfx_filters(
    template: Template,
    parts: List[str],
    acur: str,
    total: float,
    *,
    bgm_input: Optional[int],
    sfx_input: Optional[int] = None,
    resolved_beat_map: Optional[Any] = None,
    drop_times: Sequence[float] = (),
    beat_offset: Optional[float] = None,
) -> bool:
    """Append BGM stream preparation, optional SFX track, and final audio mix.

    Returns ``True`` if beat-stitched BGM was used.
    """
    bgm_stitched = False
    if bgm_input is not None:
        if resolved_beat_map is not None:
            parts.extend(audio_beats.build_stitched_bgm_filter(
                bgm_input,
                total,
                list(drop_times),
                resolved_beat_map,
                bgm_volume=float(template.audio.bgm_volume),
                fade_sec=float(template.effects.audio_fade_sec),
                out_label="abgm",
            ))
            bgm_stitched = True
        elif beat_offset is not None:
            parts.append(
                "[%d:a]atrim=start=%.3f:duration=%.3f,asetpts=PTS-STARTPTS,aresample=48000,"
                "aformat=sample_fmts=fltp:channel_layouts=stereo,volume=%.3f[abgm]"
                % (bgm_input, beat_offset, total, template.audio.bgm_volume)
            )
        else:
            parts.append(
                "[%d:a]atrim=0:%.3f,asetpts=PTS-STARTPTS,aresample=48000,"
                "aformat=sample_fmts=fltp:channel_layouts=stereo,volume=%.3f[abgm]"
                % (bgm_input, total, template.audio.bgm_volume)
            )

    if sfx_input is not None:
        sfx_vol = 0.62 if bgm_input is not None else 0.78
        parts.append(
            "[%d:a]atrim=0:%.3f,asetpts=PTS-STARTPTS,aresample=48000,"
            "aformat=sample_fmts=fltp:channel_layouts=stereo,volume=%.2f[asfx]"
            % (sfx_input, total, sfx_vol)
        )

    append_audio_mix_filters(
        template, parts, acur, total,
        has_bgm=(bgm_input is not None), has_sfx=(sfx_input is not None),
    )
    return bgm_stitched


def append_audio_mix_filters(
    template: Template,
    parts: List[str],
    acur: str,
    total: float,
    *,
    has_bgm: bool,
    has_sfx: bool,
) -> None:
    """Append smart sidechain ducking, amix, fade, and optional EBU R128 loudnorm."""
    audio_fade = float(template.effects.audio_fade_sec)
    want_smart_duck = bool(template.audio.smart_duck) and has_bgm
    if want_smart_duck and not _has_ffmpeg_filter("sidechaincompress"):
        log.warning("FFmpeg 缺少 sidechaincompress 滤镜，安全降级为静态音量混合")
        want_smart_duck = False
    want_loudnorm = bool(template.audio.loudnorm)
    if want_loudnorm and not _has_ffmpeg_filter("loudnorm"):
        log.warning("FFmpeg 缺少 loudnorm 滤镜，跳过响度标准化")
        want_loudnorm = False

    mix_inputs: List[str] = []
    if has_bgm or has_sfx:
        parts.append("[%s]volume=%.3f[agame]" % (acur, template.audio.duck_game_volume))
        if want_smart_duck:
            parts.append("[agame]asplit=2[agame_mix][agame_sc]")
            parts.append(
                "[abgm][agame_sc]sidechaincompress=threshold=0.04:ratio=3.5:attack=40:release=320:makeup=1[abgm_duck]"
            )
            mix_inputs.append("[agame_mix]")
            mix_inputs.append("[abgm_duck]")
        else:
            mix_inputs.append("[agame]")
            if has_bgm:
                mix_inputs.append("[abgm]")
        if has_sfx:
            mix_inputs.append("[asfx]")
    else:
        mix_inputs.append("[%s]" % acur)

    has_post = audio_fade > 0 or want_loudnorm
    if len(mix_inputs) == 1:
        cur = acur if not (has_bgm or has_sfx) else "agame"
    else:
        amix_lbl = "amix0" if has_post else "aout"
        parts.append("%samix=inputs=%d:duration=first:dropout_transition=0:normalize=0[%s]"
                     % ("".join(mix_inputs), len(mix_inputs), amix_lbl))
        cur = amix_lbl

    if audio_fade > 0:
        fd = min(audio_fade, max(0.05, total / 3.0))
        fade_out_lbl = "afaded" if want_loudnorm else "aout"
        parts.append("[%s]afade=t=in:st=0:d=%.3f,afade=t=out:st=%.3f:d=%.3f[%s]"
                     % (cur, fd, max(0.0, total - fd), fd, fade_out_lbl))
        cur = fade_out_lbl

    if want_loudnorm:
        parts.append("[%s]loudnorm=I=-14:TP=-1.5:LRA=11,aresample=48000[aout]" % cur)
        cur = "aout"

    if cur != "aout":
        parts.append("[%s]anull[aout]" % cur)

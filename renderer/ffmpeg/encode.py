"""Shared FFmpeg H.264/AAC encoding & command finalizer."""

from __future__ import annotations

from typing import List, Sequence, Tuple

from ffmpeg.graph import InputRegistry


def finalize_ffmpeg_cmd(
    registry: InputRegistry,
    parts: Sequence[str],
    *,
    fps: int,
    preset: str,
    encode_args: Sequence[str],
    out_path: str,
) -> Tuple[List[str], str]:
    """Assemble final ``-filter_complex`` and H.264/AAC output arguments."""
    gop = max(1, int(fps) * 2)
    keyint_min = max(1, int(fps))
    graph = ";".join(parts)
    cmd = list(registry.cmd)
    cmd += [
        "-filter_complex", graph,
        "-map", "[vout]", "-map", "[aout]",
        "-c:v", "libx264", "-preset", preset, *encode_args,
        "-profile:v", "high", "-level:v", "4.2",
        "-g", str(gop), "-keyint_min", str(keyint_min),
        "-pix_fmt", "yuv420p", "-r", str(fps),
        "-c:a", "aac", "-b:a", "160k", "-ar", "48000", "-ac", "2",
        "-movflags", "+faststart", "-shortest", out_path,
    ]
    return cmd, graph

"""Template compositor: Pillow prerender + FFmpeg ``filter_complex``.

The compositor turns a validated :class:`templates.Template` plus the clean
master clips into the final MP4:

1. Pillow renders full-frame intro/outro cards and per-clip transparent badge
   PNGs (Noto CJK / DejaVu fonts shipped in the renderer image).
2. FFmpeg normalises every segment to the template canvas (``fit`` letterbox or
   ``blur_pad`` vertical layout), chains the segments with ``xfade`` /
   ``acrossfade`` (``transition.type`` / ``transition.duration_sec``), overlays
   each clip's badge PNG inside its own half-open output-time window (so a
   transition frame can never show two badges), optionally mixes a BGM track,
   and writes a yuv420p H.264 + AAC 48k stereo MP4 with ``+faststart``.
"""

from __future__ import annotations

import logging
import os
import shutil
import subprocess
import tempfile
from dataclasses import dataclass
from functools import lru_cache
from typing import Any, Dict, List, Mapping, Optional, Sequence, Tuple

from PIL import Image, ImageDraw, ImageFont

from templates import Template

log = logging.getLogger("compositor")

BOLD_FONT_CANDIDATES = (
    "/usr/share/fonts/opentype/noto/NotoSansCJK-Bold.ttc",
    "/usr/share/fonts/truetype/dejavu/DejaVuSans-Bold.ttf",
)
REGULAR_FONT_CANDIDATES = (
    "/usr/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc",
    "/usr/share/fonts/truetype/dejavu/DejaVuSans.ttf",
)
CARD_TOP_COLOR = (11, 16, 28)
CARD_BOTTOM_COLOR = (23, 32, 52)
CARD_TITLE_COLOR = (241, 245, 249)
CARD_SUBTITLE_COLOR = (148, 163, 184)
BADGE_PLATE_COLOR = (8, 12, 20, 210)
BADGE_TEXT_COLOR = (255, 255, 255, 255)


# --------------------------------------------------------------------------- #
# fonts / text helpers
# --------------------------------------------------------------------------- #
def find_font(bold: bool = False) -> str:
    """First available font file from the renderer image's font packages."""
    for path in (BOLD_FONT_CANDIDATES if bold else REGULAR_FONT_CANDIDATES):
        if os.path.exists(path):
            return path
    raise RuntimeError("找不到可用字体（需要 Noto CJK 或 DejaVu，检查镜像字体包）")


@lru_cache(maxsize=None)
def _face_index(path: str) -> int:
    """Pick the Simplified-Chinese face inside a Noto CJK ``.ttc`` collection."""
    if not path.endswith(".ttc"):
        return 0
    for idx in range(8):
        try:
            family, _style = ImageFont.truetype(path, 12, index=idx).getname()
        except OSError:
            break
        if family and family.split()[-1] == "SC":
            return idx
    return 0


def load_font(path: str, size: int) -> ImageFont.FreeTypeFont:
    return ImageFont.truetype(path, max(1, int(size)), index=_face_index(path))


def hero_display_name(raw: str) -> str:
    """``npc_dota_hero_antimage`` -> ``Antimage`` for card text."""
    name = (raw or "").strip()
    for prefix in ("npc_dota_hero_", "npc_dota_"):
        if name.startswith(prefix):
            name = name[len(prefix):]
            break
    return name.replace("_", " ").title()


class _SafeDict(dict):
    def __missing__(self, key):  # noqa: D105 - missing placeholder renders empty
        return ""


def format_text(template_str: str, context: Mapping[str, Any]) -> str:
    """Format a card title/subtitle template; unknown placeholders render empty."""
    if not template_str:
        return ""
    try:
        return str(template_str).format_map(_SafeDict(context))
    except (ValueError, IndexError, KeyError):
        return str(template_str)


def wrap_text(draw: ImageDraw.ImageDraw, text: str, font: ImageFont.FreeTypeFont,
              max_width: int) -> List[str]:
    """Greedy per-character wrap (works for CJK and latin alike)."""
    lines: List[str] = []
    for raw in (str(text).splitlines() or [""]):
        if not raw:
            lines.append("")
            continue
        cur = ""
        for ch in raw:
            trial = cur + ch
            if cur and draw.textlength(trial, font=font) > max_width:
                lines.append(cur)
                cur = ch
            else:
                cur = trial
        if cur:
            lines.append(cur)
    return lines or [""]


def _hex_to_rgb(value: str) -> Tuple[int, int, int]:
    value = value.lstrip("#")
    return int(value[0:2], 16), int(value[2:4], 16), int(value[4:6], 16)


def card_context(meta: Any, clip_count: int) -> Dict[str, Any]:
    """Placeholders available in ``title_template`` / ``subtitle_template``."""
    if isinstance(meta, Mapping):
        hero_raw = meta.get("hero_name") or ""
        match_id = meta.get("match_id") or ""
        steam32 = meta.get("steam32_id") or ""
    else:
        hero_raw = getattr(meta, "hero_name", "") or ""
        match_id = getattr(meta, "match_id", "") or ""
        steam32 = getattr(meta, "steam32_id", "") or ""
    hero = hero_display_name(str(hero_raw))
    return {
        "hero_name": hero or "DOTA 2",
        "match_id": match_id,
        "steam32_id": steam32,
        "clip_count": int(clip_count),
    }


# --------------------------------------------------------------------------- #
# Pillow prerendering
# --------------------------------------------------------------------------- #
def _gradient_canvas(width: int, height: int) -> Image.Image:
    base = Image.new("RGB", (width, height), CARD_TOP_COLOR)
    bottom = Image.new("RGB", (width, height), CARD_BOTTOM_COLOR)
    mask = Image.linear_gradient("L").resize((width, height))
    return Image.composite(bottom, base, mask)


def render_card_png(template: Template, kind: str, context: Mapping[str, Any],
                    out_path: str) -> str:
    """Render the intro or outro card at the template's exact canvas size."""
    if kind not in ("intro", "outro"):
        raise ValueError("kind 必须是 intro/outro，实际 %r" % (kind,))
    card = template.intro if kind == "intro" else template.outro
    w, h = template.width, template.height
    unit = min(w, h)
    img = _gradient_canvas(w, h)
    draw = ImageDraw.Draw(img)
    accent = _hex_to_rgb(template.badge.accent_color)

    brand_font = load_font(find_font(False), max(16, int(unit * 0.024)))
    draw.text((int(w * 0.06), int(h * 0.065)), "DOTAMOMENT",
              font=brand_font, fill=CARD_SUBTITLE_COLOR)

    title = format_text(card.title_template, context).strip()
    subtitle = format_text(card.subtitle_template, context).strip()
    title_font = load_font(find_font(True), max(28, int(unit * 0.105)))
    title_lines = wrap_text(draw, title, title_font, int(w * 0.82))
    title_line_h = int(title_font.size * 1.2)

    sub_font = load_font(find_font(False), max(16, int(unit * 0.038)))
    sub_lines = wrap_text(draw, subtitle, sub_font, int(w * 0.78)) if subtitle else []
    sub_line_h = int(sub_font.size * 1.45)
    sub_gap = int(unit * 0.05) if sub_lines else 0

    block_h = title_line_h * len(title_lines) + sub_gap + sub_line_h * len(sub_lines)
    top = (h - block_h) // 2

    bar_w = int(min(w * 0.18, unit * 0.22))
    bar_h = max(4, int(unit * 0.008))
    bar_y = top - int(unit * 0.055)
    draw.rounded_rectangle(((w - bar_w) // 2, bar_y, (w + bar_w) // 2, bar_y + bar_h),
                           radius=bar_h // 2, fill=accent)

    y = top
    for line in title_lines:
        draw.text((w // 2, y + title_line_h // 2), line, font=title_font,
                  fill=CARD_TITLE_COLOR, anchor="mm")
        y += title_line_h
    y += sub_gap
    for line in sub_lines:
        draw.text((w // 2, y + sub_line_h // 2), line, font=sub_font,
                  fill=CARD_SUBTITLE_COLOR, anchor="mm")
        y += sub_line_h

    os.makedirs(os.path.dirname(out_path) or ".", exist_ok=True)
    img.save(out_path, "PNG")
    return out_path


def render_badge_png(template: Template, label: str, out_path: str) -> str:
    """Render a transparent highlight badge (plate + accent bar + bold label)."""
    unit = min(template.width, template.height)
    font_size = max(24, int(round(unit * 0.05)))
    font = load_font(find_font(True), font_size)
    text = (label or "").strip() or "HIGHLIGHT"

    probe = ImageDraw.Draw(Image.new("RGBA", (8, 8)))
    bbox = probe.textbbox((0, 0), text, font=font)
    text_w, text_h = bbox[2] - bbox[0], bbox[3] - bbox[1]

    pad_x = int(font_size * 0.55)
    pad_y = int(font_size * 0.36)
    bar_w = max(6, int(font_size * 0.16))
    bar_inset = max(5, int(font_size * 0.16))
    gap = int(font_size * 0.30)
    plate_w = pad_x * 2 + bar_w + gap + text_w
    plate_h = text_h + pad_y * 2
    radius = max(8, int(plate_h * 0.24))

    img = Image.new("RGBA", (plate_w, plate_h), (0, 0, 0, 0))
    draw = ImageDraw.Draw(img)
    draw.rounded_rectangle((0, 0, plate_w - 1, plate_h - 1), radius=radius,
                           fill=BADGE_PLATE_COLOR)
    accent = _hex_to_rgb(template.badge.accent_color) + (255,)
    draw.rounded_rectangle((bar_inset, bar_inset, bar_inset + bar_w, plate_h - 1 - bar_inset),
                           radius=bar_w // 2, fill=accent)
    tx = pad_x + bar_w + gap
    draw.text((tx - bbox[0], (plate_h - text_h) // 2 - bbox[1]), text,
              font=font, fill=BADGE_TEXT_COLOR)

    os.makedirs(os.path.dirname(out_path) or ".", exist_ok=True)
    img.save(out_path, "PNG")
    return out_path


def prepare_assets(template: Template, labels: Sequence[str],
                   context: Mapping[str, Any], asset_dir: str) -> Dict[str, Any]:
    """Render every PNG the filtergraph needs into ``asset_dir``."""
    os.makedirs(asset_dir, exist_ok=True)
    assets: Dict[str, Any] = {"intro": None, "outro": None, "badges": []}
    if template.intro.enabled:
        assets["intro"] = render_card_png(
            template, "intro", context, os.path.join(asset_dir, "intro.png"))
    if template.outro.enabled:
        assets["outro"] = render_card_png(
            template, "outro", context, os.path.join(asset_dir, "outro.png"))
    if template.badge.enabled:
        assets["badges"] = [
            render_badge_png(template, label,
                             os.path.join(asset_dir, "badge-%02d.png" % (i + 1)))
            for i, label in enumerate(labels)
        ]
    return assets


# --------------------------------------------------------------------------- #
# timeline + filtergraph (pure, unit tested)
# --------------------------------------------------------------------------- #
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
    """Per-clip badge windows on the composed timeline.

    A clip's badge appears at the midpoint of the transition leading into its
    segment and disappears at the midpoint of the transition leading out of it.
    Windows are contiguous and half-open, so two badges are never on screen
    together and no badge shows during intro/outro-only time.
    """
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


def overlay_xy(template: Template) -> Tuple[str, str]:
    """FFmpeg overlay ``x``/``y`` expressions for the badge position."""
    b = template.badge
    mx, my = b.margin_x, b.margin_y
    return {
        "top_left": (str(mx), str(my)),
        "top_right": ("W-w-%d" % mx, str(my)),
        "top_center": ("(W-w)/2", str(my)),
        "bottom_left": (str(mx), "H-h-%d" % my),
        "bottom_right": ("W-w-%d" % mx, "H-h-%d" % my),
        "bottom_center": ("(W-w)/2", "H-h-%d" % my),
    }[b.position]


def _video_chain(template: Template, seg: Segment, n: int) -> List[str]:
    w, h, fps = template.width, template.height, template.fps
    if template.layout.mode != "blur_pad" or seg.kind != "clip":
        # ``fit`` clips are letterboxed; intro/outro cards are already rendered
        # at the exact canvas size, so in blur_pad templates they must bypass
        # the crop/zoom chain entirely (otherwise the brand mark is cropped off
        # and text is re-scaled around 1/crop_width_ratio).
        if seg.kind == "clip":
            normalise = (
                "scale=%d:%d:force_original_aspect_ratio=decrease,"
                "pad=%d:%d:(ow-iw)/2:(oh-ih)/2:color=black" % (w, h, w, h))
        else:
            normalise = "scale=%d:%d:flags=lanczos" % (w, h)
        return [
            "[%d:v]setpts=PTS-STARTPTS,fps=%d,%s,setsar=1,format=yuv420p[v%d]"
            % (seg.video_input, fps, normalise, n)
        ]
    # blur_pad: blurred cover background + centred sharp foreground band.
    # The blur runs at quarter resolution (sigma/4) and is scaled back up: a
    # gaussian of radius 28 on 1080x1920 is ~16x more expensive per frame for
    # visually identical padding, and the master-tape hit must stay fast.
    bw = max(2, (w // 4) // 2 * 2)
    bh = max(2, (h // 4) // 2 * 2)
    sigma = float(template.layout.blur_sigma) / 4.0
    ratio = float(template.layout.crop_width_ratio)
    fy = float(template.layout.fg_y_ratio)
    blur = ",gblur=sigma=%.2f" % sigma if sigma > 0 else ""
    p = "s%d" % n
    return [
        "[%d:v]setpts=PTS-STARTPTS,fps=%d,split=2[%sbg][%sfg]"
        % (seg.video_input, fps, p, p),
        "[%sbg]scale=%d:%d:force_original_aspect_ratio=increase,crop=%d:%d%s,"
        "scale=%d:%d:flags=bilinear[%sbg2]" % (p, bw, bh, bw, bh, blur, w, h, p),
        "[%sfg]crop=iw*%.4f:ih:iw*(1-%.4f)/2:0,scale=%d:-2:flags=lanczos[%sfg2]"
        % (p, ratio, ratio, w, p),
        "[%sbg2][%sfg2]overlay=x=(W-w)/2:y=(H-h)*%.4f:format=auto,"
        "setsar=1,format=yuv420p[v%d]" % (p, p, fy, n),
    ]


def _audio_chain(seg: Segment, n: int) -> str:
    return ("[%d:a]asetpts=PTS-STARTPTS,aresample=48000,"
            "aformat=sample_fmts=fltp:channel_layouts=stereo,"
            "atrim=0:%.3f,asetpts=PTS-STARTPTS[a%d]"
            % (seg.audio_input, seg.duration, n))


def build_compose_plan(template: Template, clip_paths: Sequence[str],
                       clip_durations: Sequence[float], labels: Sequence[str],
                       out_path: str, *, intro_png: Optional[str] = None,
                       outro_png: Optional[str] = None,
                       badge_pngs: Optional[Sequence[str]] = None,
                       bgm_path: Optional[str] = None, crf: int = 20,
                       preset: str = "veryfast") -> ComposePlan:
    """Build the complete ``ffmpeg`` argv and filtergraph for one template."""
    if not (len(clip_paths) == len(clip_durations) == len(labels)):
        raise ValueError("clip_paths/durations/labels 长度不一致")
    if not clip_paths:
        raise ValueError("至少需要一段素材")

    w, h, fps = template.width, template.height, template.fps
    transition = template.transition.duration_sec
    cmd: List[str] = ["ffmpeg", "-hide_banner", "-loglevel", "warning", "-nostdin", "-y"]
    segments: List[Segment] = []
    idx = 0

    def add_still(png: Optional[str], duration: float, what: str) -> Tuple[int, int]:
        nonlocal idx
        if not png:
            raise ValueError("%s已启用但缺少预渲染 PNG" % what)
        cmd.extend(["-loop", "1", "-framerate", str(fps), "-t", "%.3f" % duration, "-i", png])
        v = idx
        idx += 1
        cmd.extend(["-f", "lavfi", "-t", "%.3f" % duration, "-i", "anullsrc=r=48000:cl=stereo"])
        a = idx
        idx += 1
        return v, a

    if template.intro.enabled:
        v, a = add_still(intro_png, template.intro.duration_sec, "片头")
        segments.append(Segment("intro", v, a, template.intro.duration_sec))
    for i, (path, duration) in enumerate(zip(clip_paths, clip_durations)):
        # One clip file carries both streams: [k:v] and [k:a] refer to it.
        cmd.extend(["-i", path])
        v = a = idx
        idx += 1
        segments.append(Segment("clip", v, a, float(duration), clip_index=i))
    if template.outro.enabled:
        v, a = add_still(outro_png, template.outro.duration_sec, "片尾")
        segments.append(Segment("outro", v, a, template.outro.duration_sec))

    starts, total = build_timeline([seg.duration for seg in segments], transition)

    badge_inputs: Dict[int, int] = {}
    if template.badge.enabled:
        if not badge_pngs or len(badge_pngs) != len(clip_paths):
            raise ValueError("角标已启用但预渲染角标数量与片段不一致")
        for i, png in enumerate(badge_pngs):
            cmd.extend(["-i", png])
            badge_inputs[i] = idx
            idx += 1

    bgm_input: Optional[int] = None
    if bgm_path:
        cmd.extend(["-stream_loop", "-1", "-i", bgm_path])
        bgm_input = idx
        idx += 1

    parts: List[str] = []
    for n, seg in enumerate(segments):
        parts.extend(_video_chain(template, seg, n))
        parts.append(_audio_chain(seg, n))

    vcur, acur = "v0", "a0"
    for k in range(1, len(segments)):
        if transition > 0:
            parts.append("[%s][v%d]xfade=transition=%s:duration=%.3f:offset=%.3f[vx%d]"
                         % (vcur, k, template.transition.type, transition, starts[k], k))
            parts.append("[%s][a%d]acrossfade=d=%.3f:c1=tri:c2=tri[ax%d]"
                         % (acur, k, transition, k))
        else:
            parts.append("[%s][v%d]concat=n=2:v=1:a=0[vx%d]" % (vcur, k, k))
            parts.append("[%s][a%d]concat=n=2:v=0:a=1[ax%d]" % (acur, k, k))
        vcur, acur = "vx%d" % k, "ax%d" % k

    windows: List[Tuple[int, float, float]] = []
    if template.badge.enabled:
        xexpr, yexpr = overlay_xy(template)
        for clip_index, (begin, end) in badge_windows(segments, starts, total, transition):
            nxt = "vb%d" % clip_index
            parts.append(
                "[%s][%d:v]overlay=x=%s:y=%s:enable='gte(t\\,%.3f)*lt(t\\,%.3f)':format=auto[%s]"
                % (vcur, badge_inputs[clip_index], xexpr, yexpr, begin, end, nxt))
            vcur = nxt
            windows.append((clip_index, begin, end))
    # Normalise to limited-range yuv420p even when a master clip is full-range
    # (wf-recorder writes yuvj420p; format=yuv420p alone would keep pc range).
    parts.append("[%s]scale=out_range=tv,format=yuv420p[vout]" % vcur)

    if bgm_input is not None:
        parts.append("[%s]volume=%.3f[agame]" % (acur, template.audio.duck_game_volume))
        parts.append(
            "[%d:a]atrim=0:%.3f,asetpts=PTS-STARTPTS,aresample=48000,"
            "aformat=sample_fmts=fltp:channel_layouts=stereo,volume=%.3f[abgm]"
            % (bgm_input, total, template.audio.bgm_volume))
        parts.append("[agame][abgm]amix=inputs=2:duration=first:dropout_transition=0:"
                     "normalize=0[aout]")
    else:
        parts.append("[%s]anull[aout]" % acur)

    graph = ";".join(parts)
    cmd += [
        "-filter_complex", graph,
        "-map", "[vout]", "-map", "[aout]",
        "-c:v", "libx264", "-preset", preset, "-crf", str(crf), "-profile:v", "high",
        "-pix_fmt", "yuv420p", "-r", str(fps),
        "-c:a", "aac", "-b:a", "160k", "-ar", "48000", "-ac", "2",
        "-movflags", "+faststart", "-shortest", out_path,
    ]
    return ComposePlan(cmd=cmd, graph=graph, expected_duration=total, badge_windows=windows)


# --------------------------------------------------------------------------- #
# execution
# --------------------------------------------------------------------------- #
def probe_duration(path: str) -> float:
    out = subprocess.run(
        ["ffprobe", "-v", "error", "-show_entries", "format=duration",
         "-of", "default=noprint_wrappers=1:nokey=1", path],
        capture_output=True, text=True, check=True).stdout.strip()
    return float(out)


def compose_template(template: Template, clip_paths: Sequence[str], labels: Sequence[str],
                     out_path: str, *, meta: Any = None, work_dir: Optional[str] = None,
                     asset_dir: Optional[str] = None, crf: int = 20,
                     preset: str = "veryfast", timeout: float = 3600.0) -> str:
    """Render ``out_path`` from the clean clips using ``template``."""
    if len(clip_paths) != len(labels):
        raise ValueError("clip_paths 与 labels 长度不一致")
    durations = [probe_duration(p) for p in clip_paths]
    context = card_context(meta, len(clip_paths))

    owns_assets = asset_dir is None and work_dir is None
    adir = asset_dir or (os.path.join(work_dir, "template-assets") if work_dir
                         else tempfile.mkdtemp(prefix="compose-assets-"))
    os.makedirs(adir, exist_ok=True)
    try:
        assets = prepare_assets(template, labels, context, adir)
        bgm = template.bgm_path()
        if bgm and not os.path.isfile(bgm):
            raise RuntimeError("模板 %s 的 BGM 文件不存在: %s" % (template.id, bgm))
        plan = build_compose_plan(
            template, list(clip_paths), durations, list(labels), out_path,
            intro_png=assets["intro"], outro_png=assets["outro"],
            badge_pngs=assets["badges"], bgm_path=bgm, crf=crf, preset=preset)
        log.info("compose template=%s clips=%d expected=%.2fs -> %s",
                 template.id, len(clip_paths), plan.expected_duration, out_path)
        proc = subprocess.run(plan.cmd, capture_output=True, text=True, timeout=timeout)
        if proc.returncode != 0:
            raise RuntimeError("FFmpeg 模板合成失败 (rc=%d): %s"
                               % (proc.returncode, (proc.stderr or proc.stdout or "")[-1200:]))
        if not os.path.isfile(out_path) or os.path.getsize(out_path) <= 0:
            raise RuntimeError("FFmpeg 模板合成没有产出文件: %s" % out_path)
        return out_path
    finally:
        if owns_assets:
            shutil.rmtree(adir, ignore_errors=True)

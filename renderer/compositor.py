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
import re
import shutil
import subprocess
import tempfile
from dataclasses import dataclass
from functools import lru_cache
from typing import Any, Dict, List, Mapping, Optional, Sequence, Tuple

try:
    from PIL import Image, ImageDraw, ImageFont
except ImportError:  # pragma: no cover - host unit tests without Pillow
    Image = None  # type: ignore[assignment]
    ImageDraw = None  # type: ignore[assignment]
    ImageFont = None  # type: ignore[assignment]

from heroes import hero_display_name
from templates import (
    Template, build_text_context, default_templates_dir, format_template_text,
)

log = logging.getLogger("compositor")

QUALITY_SOCIAL = "social"
QUALITY_HIGH = "high"
QUALITY_MODES = (QUALITY_SOCIAL, QUALITY_HIGH)

BGM_EXTENSIONS = (".mp3", ".wav", ".ogg", ".m4a")
_BGM_ID_RE = re.compile(r"^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$")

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


def _require_pil() -> None:
    if Image is None or ImageDraw is None or ImageFont is None:
        raise RuntimeError("缺少 Pillow (PIL)，无法预渲染模板图片素材")


@lru_cache(maxsize=None)
def _face_index(path: str) -> int:
    """Pick the Simplified-Chinese face inside a Noto CJK ``.ttc`` collection."""
    _require_pil()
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
    _require_pil()
    return ImageFont.truetype(path, max(1, int(size)), index=_face_index(path))


def format_text(template_str: str, context: Mapping[str, Any]) -> str:
    """Format a card/headline/watermark template and clean orphaned ``·`` separators."""
    return format_template_text(template_str, context)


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


def card_context(meta: Any, clip_count: int,
                 render_options: Optional[Mapping[str, Any]] = None) -> Dict[str, Any]:
    """Placeholders available in ``intro`` / ``outro`` / ``headline`` / ``watermark``."""
    return build_text_context(meta, clip_count, render_options=render_options)


def resolve_watermark_text(template: Template, context: Mapping[str, Any],
                           render_options: Optional[Mapping[str, Any]] = None) -> Optional[str]:
    """Return the watermark string to render, or ``None`` when disabled."""
    wm_override: Optional[bool] = None
    if isinstance(render_options, Mapping) and render_options.get("watermark") is not None:
        wm_override = bool(render_options.get("watermark"))
    enabled = template.watermark.enabled if wm_override is None else wm_override
    custom_tag = str(context.get("custom_tag") or "").strip()
    if enabled:
        base_tpl = template.watermark.text or "DotaMoment"
        rendered = format_text(base_tpl, context).strip()
        if custom_tag and "{custom_tag}" not in base_tpl:
            return "%s · %s" % (rendered, custom_tag) if rendered else custom_tag
        return rendered or custom_tag or "DotaMoment"
    if custom_tag:
        return custom_tag
    return None


def resolve_bgm_path(template: Template, bgm_option: Optional[str] = None,
                     templates_dir: Optional[str] = None) -> Optional[str]:
    """Resolve the BGM audio file from task ``bgm`` option or template default.

    * ``bgm_option == "none"`` forces no BGM even if the template configures one.
    * Non-empty BGM IDs look up ``<templates_dir>/_assets/bgm/{id}.{mp3,wav,ogg,m4a}``.
    * Missing files log a warning and degrade gracefully to ``None`` (game audio only).
    """
    opt = (bgm_option or "").strip()
    if opt.lower() == "none":
        return None
    root = (templates_dir
            or (os.path.dirname(os.path.abspath(template.directory))
                if template.directory else default_templates_dir()))
    bgm_dir = os.path.join(root, "_assets", "bgm")

    if opt:
        if not _BGM_ID_RE.match(opt):
            log.warning("非法 BGM 标识 %r，降级为无 BGM", opt)
            return None
        for ext in BGM_EXTENSIONS:
            candidate = os.path.join(bgm_dir, opt + ext)
            if os.path.isfile(candidate):
                return candidate
        log.warning("BGM %r 素材未找到（查找目录 %s），安全降级为无 BGM", opt, bgm_dir)
        return None

    tpl_bgm = template.bgm_path()
    if not tpl_bgm:
        return None
    if os.path.isfile(tpl_bgm):
        return tpl_bgm
    raw_name = (template.audio.bgm_file or "").strip()
    if _BGM_ID_RE.match(raw_name):
        for ext in BGM_EXTENSIONS:
            candidate = os.path.join(bgm_dir, raw_name + ext)
            if os.path.isfile(candidate):
                return candidate
    log.warning("模板 %s 的 BGM 文件不存在（%s），安全降级为无 BGM", template.id, tpl_bgm)
    return None


def quality_encode_args(quality: Optional[str] = None,
                        crf: Optional[int] = None) -> List[str]:
    """Return x264 rate-control flags for the requested quality tier."""
    if quality is None or not str(quality).strip():
        return ["-crf", str(20 if crf is None else int(crf))]
    q = str(quality).strip().lower()
    if q not in QUALITY_MODES:
        raise ValueError("非法画质档位 %r（可选 %s）" % (quality, "/".join(QUALITY_MODES)))
    if q == QUALITY_HIGH:
        # Keep CRF 20 quality while capping transient bitrate spikes (~23 Mbps
        # bursts caused mobile progressive playback stutter).
        return ["-crf", str(20 if crf is None else int(crf)), "-maxrate", "12M", "-bufsize", "24M"]
    # social: WeChat / mobile-friendly bitrate ceiling (~20-30 MB for ~50s 1080p60)
    return ["-crf", str(23 if crf is None else int(crf)), "-maxrate", "6M", "-bufsize", "12M"]


# --------------------------------------------------------------------------- #
# Pillow prerendering
# --------------------------------------------------------------------------- #
def _gradient_canvas(width: int, height: int) -> Image.Image:
    _require_pil()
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
    _require_pil()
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


def render_watermark_png(template: Template, text: str, out_path: str) -> str:
    """Render a translucent corner watermark / creator tag PNG."""
    _require_pil()
    unit = min(template.width, template.height)
    font_size = max(18, int(round(unit * 0.026)))
    font = load_font(find_font(True), font_size)
    label = (text or "").strip() or "DotaMoment"
    opacity = max(0.0, min(1.0, float(template.watermark.opacity)))

    probe = ImageDraw.Draw(Image.new("RGBA", (8, 8)))
    bbox = probe.textbbox((0, 0), label, font=font)
    text_w, text_h = bbox[2] - bbox[0], bbox[3] - bbox[1]

    pad_x = max(12, int(font_size * 0.55))
    pad_y = max(6, int(font_size * 0.32))
    plate_w = text_w + pad_x * 2
    plate_h = text_h + pad_y * 2
    radius = max(6, int(plate_h * 0.28))

    img = Image.new("RGBA", (plate_w, plate_h), (0, 0, 0, 0))
    draw = ImageDraw.Draw(img)
    plate_alpha = int(round(135 * opacity))
    text_alpha = int(round(255 * opacity))
    shadow_alpha = int(round(160 * opacity))

    draw.rounded_rectangle((0, 0, plate_w - 1, plate_h - 1), radius=radius,
                           fill=(8, 12, 20, plate_alpha))
    tx = pad_x - bbox[0]
    ty = (plate_h - text_h) // 2 - bbox[1]
    draw.text((tx + 1, ty + 1), label, font=font, fill=(0, 0, 0, shadow_alpha))
    draw.text((tx, ty), label, font=font, fill=(248, 250, 252, text_alpha))

    os.makedirs(os.path.dirname(out_path) or ".", exist_ok=True)
    img.save(out_path, "PNG")
    return out_path


def render_headline_png(template: Template, context: Mapping[str, Any],
                        out_path: str) -> str:
    """Render a full-frame transparent PNG for Douyin-style top/bottom headlines.

    Leaves the centre gameplay band completely transparent so the Dota 2 footage
    is never occluded while framing it with a bold top title and bottom stats bar.
    """
    _require_pil()
    hl = template.headline
    w, h = template.width, template.height
    unit = min(w, h)
    accent_rgb = _hex_to_rgb(hl.accent_color or template.badge.accent_color)

    top_title = format_text(hl.top_title_template, context).strip()
    top_subtitle = format_text(hl.top_subtitle_template, context).strip()
    bottom_stats = format_text(hl.bottom_stats_template, context).strip()

    img = Image.new("RGBA", (w, h), (0, 0, 0, 0))
    draw = ImageDraw.Draw(img)

    # Top headline band (occupies top ~24% of canvas)
    if top_title or top_subtitle:
        scrim_h = max(16, int(h * 0.24))
        top_alpha = Image.linear_gradient("L").resize((w, scrim_h)).point(
            lambda v: int((255 - v) * 190 / 255))
        top_scrim = Image.new("RGBA", (w, scrim_h), (8, 12, 22, 0))
        top_scrim.putalpha(top_alpha)
        img.alpha_composite(top_scrim, (0, 0))
        draw = ImageDraw.Draw(img)

        bar_w = int(w * 0.16)
        bar_h = max(6, int(unit * 0.008))
        bar_y = int(h * 0.042)
        draw.rounded_rectangle(
            ((w - bar_w) // 2, bar_y, (w + bar_w) // 2, bar_y + bar_h),
            radius=bar_h // 2, fill=accent_rgb + (255,))

        y = bar_y + bar_h + int(h * 0.025)
        if top_title:
            title_font = load_font(find_font(True), max(36, int(w * 0.072)))
            title_lines = wrap_text(draw, top_title, title_font, int(w * 0.88))
            if len(title_lines) > 2:
                title_font = load_font(find_font(True), max(28, int(w * 0.056)))
                title_lines = wrap_text(draw, top_title, title_font, int(w * 0.88))[:2]
            title_line_h = int(title_font.size * 1.22)
            stroke_w = max(2, title_font.size // 18)
            for line in title_lines:
                draw.text((w // 2, y + title_line_h // 2), line, font=title_font,
                          fill=(255, 255, 255, 255), anchor="mm",
                          stroke_width=stroke_w, stroke_fill=(6, 10, 18, 230))
                y += title_line_h
            y += int(h * 0.012)

        if top_subtitle:
            sub_font = load_font(find_font(True), max(22, int(w * 0.036)))
            sub_lines = wrap_text(draw, top_subtitle, sub_font, int(w * 0.86))[:2]
            sub_line_h = int(sub_font.size * 1.35)
            stroke_w = max(1, sub_font.size // 18)
            for line in sub_lines:
                draw.text((w // 2, y + sub_line_h // 2), line, font=sub_font,
                          fill=accent_rgb + (255,), anchor="mm",
                          stroke_width=stroke_w, stroke_fill=(6, 10, 18, 220))
                y += sub_line_h

    # Bottom stats bar (occupies bottom ~20% of canvas)
    if bottom_stats:
        scrim_h = max(16, int(h * 0.20))
        bot_alpha = Image.linear_gradient("L").resize((w, scrim_h)).point(
            lambda v: int(v * 165 / 255))
        bot_scrim = Image.new("RGBA", (w, scrim_h), (8, 12, 22, 0))
        bot_scrim.putalpha(bot_alpha)
        img.alpha_composite(bot_scrim, (0, h - scrim_h))
        draw = ImageDraw.Draw(img)

        stats_font = load_font(find_font(True), max(20, int(w * 0.034)))
        stats_lines = wrap_text(draw, bottom_stats, stats_font, int(w * 0.78))[:2]
        line_h = int(stats_font.size * 1.35)
        max_line_w = max(int(draw.textlength(line, font=stats_font)) for line in stats_lines)

        pad_x = int(stats_font.size * 0.85)
        pad_y = int(stats_font.size * 0.45)
        stripe_w = max(6, int(stats_font.size * 0.18))
        stripe_inset = max(6, int(stats_font.size * 0.22))
        gap = int(stats_font.size * 0.40)

        plate_w = min(int(w * 0.90), pad_x * 2 + stripe_w + gap + max_line_w)
        plate_h = line_h * len(stats_lines) + pad_y * 2
        px0 = (w - plate_w) // 2
        py0 = int(h * 0.865) - plate_h // 2
        radius = max(10, int(plate_h * 0.22))

        draw.rounded_rectangle((px0, py0, px0 + plate_w, py0 + plate_h),
                               radius=radius, fill=(8, 12, 20, 215))
        draw.rounded_rectangle(
            (px0 + stripe_inset, py0 + stripe_inset,
             px0 + stripe_inset + stripe_w, py0 + plate_h - stripe_inset),
            radius=stripe_w // 2, fill=accent_rgb + (255,))

        text_center_x = px0 + stripe_inset + stripe_w + (plate_w - stripe_inset - stripe_w) // 2
        ty = py0 + pad_y
        for line in stats_lines:
            draw.text((text_center_x, ty + line_h // 2), line, font=stats_font,
                      fill=(248, 250, 252, 255), anchor="mm")
            ty += line_h

    os.makedirs(os.path.dirname(out_path) or ".", exist_ok=True)
    img.save(out_path, "PNG")
    return out_path


def prepare_assets(template: Template, labels: Sequence[str],
                   context: Mapping[str, Any], asset_dir: str,
                   render_options: Optional[Mapping[str, Any]] = None) -> Dict[str, Any]:
    """Render every PNG the filtergraph needs into ``asset_dir``."""
    os.makedirs(asset_dir, exist_ok=True)
    assets: Dict[str, Any] = {
        "intro": None,
        "outro": None,
        "badges": [],
        "watermark": None,
        "headline": None,
    }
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
    wm_text = resolve_watermark_text(template, context, render_options=render_options)
    if wm_text:
        assets["watermark"] = render_watermark_png(
            template, wm_text, os.path.join(asset_dir, "watermark.png"))
    if template.headline.enabled:
        assets["headline"] = render_headline_png(
            template, context, os.path.join(asset_dir, "headline.png"))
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
    headline_window: Optional[Tuple[float, float]] = None
    has_watermark: bool = False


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


def body_window(segments: Sequence[Segment], starts: Sequence[float], total: float,
                transition: float) -> Tuple[float, float]:
    """Continuous output-time window covering all clip segments (excluding intro/outro)."""
    windows = badge_windows(segments, starts, total, transition)
    if not windows:
        raise ValueError("时间线中不存在主体片段")
    return windows[0][1][0], windows[-1][1][1]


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


def watermark_overlay_xy(template: Template) -> Tuple[str, str]:
    """FFmpeg overlay ``x``/``y`` expressions for the corner watermark."""
    wm = template.watermark
    mx, my = wm.margin_x, wm.margin_y
    return {
        "top_left": (str(mx), str(my)),
        "top_right": ("W-w-%d" % mx, str(my)),
        "bottom_left": (str(mx), "H-h-%d" % my),
        "bottom_right": ("W-w-%d" % mx, "H-h-%d" % my),
    }[wm.position]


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
                       watermark_png: Optional[str] = None,
                       headline_png: Optional[str] = None,
                       bgm_path: Optional[str] = None,
                       quality: Optional[str] = None,
                       crf: Optional[int] = None,
                       preset: str = "veryfast") -> ComposePlan:
    """Build the complete ``ffmpeg`` argv and filtergraph for one template."""
    if not (len(clip_paths) == len(clip_durations) == len(labels)):
        raise ValueError("clip_paths/durations/labels 长度不一致")
    if not clip_paths:
        raise ValueError("至少需要一段素材")
    encode_args = quality_encode_args(quality=quality, crf=crf)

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

    headline_input: Optional[int] = None
    if template.headline.enabled:
        if not headline_png:
            raise ValueError("大字报已启用但缺少预渲染 PNG")
        cmd.extend(["-i", headline_png])
        headline_input = idx
        idx += 1

    watermark_input: Optional[int] = None
    if watermark_png:
        cmd.extend(["-i", watermark_png])
        watermark_input = idx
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

    hl_window: Optional[Tuple[float, float]] = None
    if headline_input is not None:
        hl_begin, hl_end = body_window(segments, starts, total, transition)
        parts.append(
            "[%s][%d:v]overlay=x=0:y=0:enable='gte(t\\,%.3f)*lt(t\\,%.3f)':format=auto[vhl]"
            % (vcur, headline_input, hl_begin, hl_end))
        vcur = "vhl"
        hl_window = (hl_begin, hl_end)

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

    if watermark_input is not None:
        wx, wy = watermark_overlay_xy(template)
        parts.append(
            "[%s][%d:v]overlay=x=%s:y=%s:format=auto[vwm]"
            % (vcur, watermark_input, wx, wy))
        vcur = "vwm"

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

    gop = max(1, int(fps) * 2)
    keyint_min = max(1, int(fps))
    graph = ";".join(parts)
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
    return ComposePlan(
        cmd=cmd, graph=graph, expected_duration=total, badge_windows=windows,
        headline_window=hl_window, has_watermark=watermark_input is not None,
    )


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
                     asset_dir: Optional[str] = None, quality: str = QUALITY_SOCIAL,
                     render_options: Optional[Mapping[str, Any]] = None,
                     crf: Optional[int] = None,
                     preset: str = "veryfast", timeout: float = 3600.0) -> str:
    """Render ``out_path`` from the clean clips using ``template``."""
    if len(clip_paths) != len(labels):
        raise ValueError("clip_paths 与 labels 长度不一致")
    opts = render_options if isinstance(render_options, Mapping) else {}
    effective_quality = str(opts.get("quality") or "").strip() or quality
    # Validate quality up front before running ffprobe / Pillow.
    quality_encode_args(quality=effective_quality, crf=crf)

    durations = [probe_duration(p) for p in clip_paths]
    context = card_context(meta, len(clip_paths), render_options=opts)

    owns_assets = asset_dir is None and work_dir is None
    adir = asset_dir or (os.path.join(work_dir, "template-assets") if work_dir
                         else tempfile.mkdtemp(prefix="compose-assets-"))
    os.makedirs(adir, exist_ok=True)
    try:
        assets = prepare_assets(template, labels, context, adir, render_options=opts)
        bgm = resolve_bgm_path(template, opts.get("bgm"))
        plan = build_compose_plan(
            template, list(clip_paths), durations, list(labels), out_path,
            intro_png=assets["intro"], outro_png=assets["outro"],
            badge_pngs=assets["badges"], watermark_png=assets["watermark"],
            headline_png=assets["headline"], bgm_path=bgm,
            quality=effective_quality, crf=crf, preset=preset)
        log.info("compose template=%s quality=%s clips=%d expected=%.2fs -> %s",
                 template.id, effective_quality, len(clip_paths),
                 plan.expected_duration, out_path)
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

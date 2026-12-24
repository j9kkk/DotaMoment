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
from concurrent.futures import ThreadPoolExecutor
from dataclasses import dataclass, field
from functools import lru_cache
from typing import Any, Dict, List, Mapping, Optional, Sequence, Tuple

try:
    from PIL import Image, ImageDraw, ImageFilter, ImageFont
except ImportError:  # pragma: no cover - host unit tests without Pillow
    Image = None  # type: ignore[assignment]
    ImageDraw = None  # type: ignore[assignment]
    ImageFilter = None  # type: ignore[assignment]
    ImageFont = None  # type: ignore[assignment]

import audio_beats
from heroes import clip_label_cn, find_hero_portrait, hero_display_name
import montage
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
def _resample_lanczos():
    resampling = getattr(Image, "Resampling", None)
    return resampling.LANCZOS if resampling is not None else getattr(Image, "LANCZOS", 1)


def _resolve_templates_root(template: Template) -> str:
    if template.directory:
        return os.path.dirname(os.path.abspath(template.directory))
    return default_templates_dir()


def _fg_band_rect(template: Template) -> Tuple[int, int, int, int]:
    """Pixel rect ``(x0, y0, x1, y1)`` of the sharp 16:9 gameplay band."""
    w, h = template.width, template.height
    if template.layout.mode != "blur_pad":
        return 0, 0, w, h
    ratio = max(0.1, min(1.0, float(template.layout.crop_width_ratio)))
    fg_h = int(round(w / ((16.0 / 9.0) * ratio)))
    fg_h = max(2, min(h, (fg_h // 2) * 2))
    y0 = int(round((h - fg_h) * float(template.layout.fg_y_ratio)))
    y0 = max(0, min(h - fg_h, y0))
    return 0, y0, w, y0 + fg_h


def _load_hero_portrait(template: Template, context: Mapping[str, Any],
                        size: Tuple[int, int]) -> Optional[Image.Image]:
    """Load and cover-crop the cached local hero portrait, or ``None``."""
    _require_pil()
    hero_key = str(context.get("hero_slug") or context.get("hero_name") or "").strip()
    if not hero_key:
        return None
    path = find_hero_portrait(hero_key, _resolve_templates_root(template))
    if not path:
        return None
    try:
        src = Image.open(path).convert("RGBA")
    except OSError:
        return None
    tw, th = size
    sw, sh = src.size
    if sw <= 0 or sh <= 0:
        return None
    scale = max(tw / float(sw), th / float(sh))
    nw, nh = max(tw, int(round(sw * scale))), max(th, int(round(sh * scale)))
    resized = src.resize((nw, nh), _resample_lanczos())
    left = max(0, (nw - tw) // 2)
    top = max(0, (nh - th) // 2)
    return resized.crop((left, top, left + tw, top + th))


def _rounded_mask(size: Tuple[int, int], radius: int) -> Image.Image:
    mask = Image.new("L", size, 0)
    ImageDraw.Draw(mask).rounded_rectangle(
        (0, 0, size[0] - 1, size[1] - 1), radius=radius, fill=255)
    return mask


def _paste_portrait_badge(canvas: Image.Image, template: Template,
                          context: Mapping[str, Any], box: Tuple[int, int, int, int],
                          accent_rgb: Tuple[int, int, int]) -> None:
    """Composite a glowing rounded hero portrait (or geometric monogram fallback)."""
    x0, y0, x1, y1 = box
    bw, bh = x1 - x0, y1 - y0
    radius = max(10, int(min(bw, bh) * 0.16))

    # Soft outer glow behind the portrait frame
    glow_pad = 16
    glow = Image.new("RGBA", (bw + glow_pad * 2, bh + glow_pad * 2), (0, 0, 0, 0))
    ImageDraw.Draw(glow).rounded_rectangle(
        (glow_pad, glow_pad, glow_pad + bw, glow_pad + bh),
        radius=radius, fill=accent_rgb + (135,))
    if ImageFilter is not None:
        glow = glow.filter(ImageFilter.GaussianBlur(radius=10))
    canvas.alpha_composite(glow, (x0 - glow_pad, y0 - glow_pad))

    portrait = _load_hero_portrait(template, context, (bw, bh))
    tile = Image.new("RGBA", (bw, bh), (14, 18, 28, 245))
    if portrait is not None:
        tile.paste(portrait, (0, 0))
    else:
        # Clean geometric hero emblem fallback when local portrait is absent
        td = ImageDraw.Draw(tile)
        td.polygon([(0, bh), (bw, 0), (bw, bh)], fill=(24, 32, 50, 255))
        td.line([(0, bh), (bw, 0)], fill=accent_rgb + (140,), width=3)
        initials = (str(context.get("hero_cn") or context.get("hero_name") or "D2").strip())[:2]
        mfont = load_font(find_font(True), max(22, int(bh * 0.42)))
        td.text((bw // 2, bh // 2), initials, font=mfont, fill=(248, 250, 252, 255), anchor="mm")

    mask = _rounded_mask((bw, bh), radius)
    framed = Image.new("RGBA", (bw, bh), (0, 0, 0, 0))
    framed.paste(tile, (0, 0), mask)
    fd = ImageDraw.Draw(framed)
    fd.rounded_rectangle((1, 1, bw - 2, bh - 2), radius=radius,
                         outline=accent_rgb + (245,), width=max(3, min(bw, bh) // 34))
    canvas.alpha_composite(framed, (x0, y0))


def _draw_glow_text(canvas: Image.Image, pos: Tuple[int, int], text: str,
                    font: ImageFont.FreeTypeFont, fill: Tuple[int, int, int, int],
                    *, anchor: str = "mm", stroke_width: int = 0,
                    stroke_fill: Optional[Tuple[int, int, int, int]] = None,
                    glow_color: Optional[Tuple[int, int, int, int]] = None,
                    glow_radius: int = 10) -> None:
    if glow_color is not None and ImageFilter is not None:
        layer = Image.new("RGBA", canvas.size, (0, 0, 0, 0))
        ld = ImageDraw.Draw(layer)
        ld.text(pos, text, font=font, fill=glow_color, anchor=anchor)
        layer = layer.filter(ImageFilter.GaussianBlur(radius=glow_radius))
        canvas.alpha_composite(layer)
    draw = ImageDraw.Draw(canvas)
    if stroke_width > 0 and stroke_fill is not None:
        draw.text(pos, text, font=font, fill=fill, anchor=anchor,
                  stroke_width=stroke_width, stroke_fill=stroke_fill)
    else:
        draw.text(pos, text, font=font, fill=fill, anchor=anchor)


def _draw_esports_bezel(canvas: Image.Image, template: Template,
                        accent_rgb: Tuple[int, int, int],
                        secondary_rgb: Tuple[int, int, int]) -> None:
    """Draw a luminous esports monitor bezel strictly OUTSIDE the gameplay band."""
    w, h = template.width, template.height
    _x0, y0, _x1, y1 = _fg_band_rect(template)
    if template.layout.mode != "blur_pad":
        return

    # Soft outer drop shadows above & below the gameplay band (never inside y0..y1)
    shadow_h = min(46, max(12, y0))
    if shadow_h > 4 and y0 >= shadow_h:
        alpha = Image.linear_gradient("L").resize((w, shadow_h)).point(
            lambda v: int(v * 155 / 255))
        sh_top = Image.new("RGBA", (w, shadow_h), (0, 0, 0, 0))
        sh_top.putalpha(alpha)
        canvas.alpha_composite(sh_top, (0, y0 - shadow_h))

    bot_avail = h - y1
    bot_sh = min(46, max(12, bot_avail))
    if bot_sh > 4 and bot_avail >= bot_sh:
        alpha = Image.linear_gradient("L").resize((w, bot_sh)).point(
            lambda v: int((255 - v) * 155 / 255))
        sh_bot = Image.new("RGBA", (w, bot_sh), (0, 0, 0, 0))
        sh_bot.putalpha(alpha)
        canvas.alpha_composite(sh_bot, (0, y1))

    # Crisp 3px accent trim lines right outside top & bottom edges of gameplay
    draw = ImageDraw.Draw(canvas)
    if y0 >= 4:
        draw.rectangle((0, y0 - 4, w, y0 - 1), fill=accent_rgb + (235,))
        # Corner tech ticks above gameplay
        tick_w = int(w * 0.14)
        draw.rectangle((0, y0 - 8, tick_w, y0 - 1), fill=secondary_rgb + (245,))
        draw.rectangle((w - tick_w, y0 - 8, w, y0 - 1), fill=secondary_rgb + (245,))
    if y1 + 4 <= h:
        draw.rectangle((0, y1 + 1, w, y1 + 4), fill=accent_rgb + (235,))
        tick_w = int(w * 0.14)
        draw.rectangle((0, y1 + 1, tick_w, y1 + 8), fill=secondary_rgb + (245,))
        draw.rectangle((w - tick_w, y1 + 1, w, y1 + 8), fill=secondary_rgb + (245,))


def _gradient_canvas(width: int, height: int,
                     top_color: Tuple[int, int, int] = CARD_TOP_COLOR,
                     bottom_color: Tuple[int, int, int] = CARD_BOTTOM_COLOR) -> Image.Image:
    _require_pil()
    base = Image.new("RGB", (width, height), top_color)
    bottom = Image.new("RGB", (width, height), bottom_color)
    mask = Image.linear_gradient("L").resize((width, height))
    return Image.composite(bottom, base, mask)


def _render_esports_card_png(template: Template, kind: str, context: Mapping[str, Any],
                             out_path: str) -> str:
    """Render an esports-broadcast / Phonk intro or outro card with KDA & portrait."""
    card = template.intro if kind == "intro" else template.outro
    w, h = template.width, template.height
    unit = min(w, h)
    accent = _hex_to_rgb(template.badge.accent_color)
    is_phonk = card.style == "phonk_dark"

    top_bg = (9, 6, 14) if is_phonk else (8, 12, 22)
    bot_bg = (22, 9, 24) if is_phonk else (18, 26, 44)
    canvas = _gradient_canvas(w, h, top_bg, bot_bg).convert("RGBA")

    # Atmospheric radial accent spotlight behind centre
    spot = Image.new("RGBA", (w, h), (0, 0, 0, 0))
    sd = ImageDraw.Draw(spot)
    rx, ry = int(w * 0.42), int(h * 0.28)
    sd.ellipse((w // 2 - rx, h // 2 - ry, w // 2 + rx, h // 2 + ry),
               fill=accent + (52 if is_phonk else 42,))
    if ImageFilter is not None:
        spot = spot.filter(ImageFilter.GaussianBlur(radius=max(32, int(unit * 0.08))))
    canvas.alpha_composite(spot)

    # Diagonal esports energy slashes & corner frame brackets
    deco = Image.new("RGBA", (w, h), (0, 0, 0, 0))
    dd = ImageDraw.Draw(deco)
    slash_alpha = 26 if is_phonk else 20
    dd.polygon([(int(w * 0.72), 0), (int(w * 0.86), 0),
                (int(w * 0.62), h), (int(w * 0.48), h)], fill=accent + (slash_alpha,))
    dd.polygon([(int(w * 0.89), 0), (int(w * 0.93), 0),
                (int(w * 0.69), h), (int(w * 0.65), h)], fill=(255, 255, 255, 16))
    if is_phonk:
        for sy in range(0, h, 8):
            dd.line([(0, sy), (w, sy)], fill=(0, 0, 0, 34), width=1)
    # Corner L-brackets
    m = int(unit * 0.045)
    arm = int(unit * 0.055)
    bw = max(3, int(unit * 0.005))
    for (cx, cy, dx, dy) in (
        (m, m, 1, 1), (w - m, m, -1, 1),
        (m, h - m, 1, -1), (w - m, h - m, -1, -1),
    ):
        dd.line([(cx, cy), (cx + dx * arm, cy)], fill=accent + (210,), width=bw)
        dd.line([(cx, cy), (cx, cy + dy * arm)], fill=accent + (210,), width=bw)
    canvas.alpha_composite(deco)

    draw = ImageDraw.Draw(canvas)
    brand_font = load_font(find_font(True), max(18, int(unit * 0.024)))
    draw.text((int(w * 0.075), int(h * 0.068)), "DOTAMOMENT // DOTA 2",
              font=brand_font, fill=(180, 194, 214, 210))

    # Victory / Defeat pill at top right
    win_val = context.get("win")
    result_cn = str(context.get("result_cn") or "").strip()
    if result_cn:
        pill_rgb = (16, 185, 129) if win_val is True else (239, 68, 68)
        pill_text = "%s · %s" % (result_cn, "VICTORY" if win_val is True else "DEFEAT")
        pfont = load_font(find_font(True), max(18, int(unit * 0.024)))
        pb = draw.textbbox((0, 0), pill_text, font=pfont)
        pw = (pb[2] - pb[0]) + 44
        ph = (pb[3] - pb[1]) + 22
        px1 = int(w * 0.925)
        px0 = px1 - pw
        py0 = int(h * 0.060)
        draw.rounded_rectangle((px0, py0, px1, py0 + ph), radius=ph // 2,
                               fill=pill_rgb + (48,), outline=pill_rgb + (235,), width=2)
        draw.text(((px0 + px1) // 2, py0 + ph // 2), pill_text,
                  font=pfont, fill=(248, 250, 252, 255), anchor="mm")

    # Compute central stack height dynamically
    is_vertical = h > w
    cursor_y = int(h * (0.20 if is_vertical else 0.17))

    if card.show_hero_portrait:
        pw = int(unit * (0.36 if is_vertical else 0.30))
        ph = int(round(pw * 9.0 / 16.0))
        px0 = (w - pw) // 2
        _paste_portrait_badge(canvas, template, context, (px0, cursor_y, px0 + pw, cursor_y + ph), accent)
        cursor_y += ph + int(unit * 0.045)
        draw = ImageDraw.Draw(canvas)

    # Accent energy bar
    bar_w = int(min(w * 0.24, unit * 0.28))
    bar_h = max(5, int(unit * 0.008))
    draw.rounded_rectangle(((w - bar_w) // 2, cursor_y, (w + bar_w) // 2, cursor_y + bar_h),
                           radius=bar_h // 2, fill=accent + (255,))
    cursor_y += bar_h + int(unit * 0.032)

    title = format_text(card.title_template, context).strip()
    subtitle = format_text(card.subtitle_template, context).strip()
    title_font = load_font(find_font(True), max(32, int(unit * (0.095 if is_vertical else 0.088))))
    title_lines = wrap_text(draw, title, title_font, int(w * 0.84))[:2]
    title_line_h = int(title_font.size * 1.18)
    for line in title_lines:
        if is_phonk:
            draw.text((w // 2 - 4, cursor_y + title_line_h // 2), line, font=title_font,
                      fill=(0, 245, 212, 180), anchor="mm")
            draw.text((w // 2 + 4, cursor_y + title_line_h // 2), line, font=title_font,
                      fill=(255, 0, 85, 190), anchor="mm")
        _draw_glow_text(
            canvas, (w // 2, cursor_y + title_line_h // 2), line, title_font,
            (255, 255, 255, 255), anchor="mm",
            stroke_width=max(2, title_font.size // 24), stroke_fill=(6, 10, 18, 220),
            glow_color=accent + (120,), glow_radius=12,
        )
        cursor_y += title_line_h

    draw = ImageDraw.Draw(canvas)
    cursor_y += int(unit * 0.022)
    if subtitle:
        sub_font = load_font(find_font(True), max(18, int(unit * 0.036)))
        sub_lines = wrap_text(draw, subtitle, sub_font, int(w * 0.82))[:2]
        sub_line_h = int(sub_font.size * 1.35)
        for line in sub_lines:
            draw.text((w // 2, cursor_y + sub_line_h // 2), line, font=sub_font,
                      fill=accent + (245,), anchor="mm")
            cursor_y += sub_line_h

    # Structured K / D / A stat boxes when KDA is available
    kills, deaths, assists = context.get("kills"), context.get("deaths"), context.get("assists")
    if kills != "" and deaths != "" and assists != "":
        cursor_y += int(unit * 0.040)
        box_w = int(unit * (0.24 if is_vertical else 0.19))
        box_h = int(unit * (0.145 if is_vertical else 0.135))
        gap = int(unit * 0.028)
        total_w = box_w * 3 + gap * 2
        sx = (w - total_w) // 2
        num_font = load_font(find_font(True), max(28, int(box_h * 0.48)))
        lbl_font = load_font(find_font(False), max(14, int(box_h * 0.19)))
        stats = (
            (str(kills), "击杀 KILLS", accent),
            (str(deaths), "死亡 DEATHS", (248, 113, 113)),
            (str(assists), "助攻 ASSISTS", (96, 165, 250)),
        )
        for idx, (val, lbl, col) in enumerate(stats):
            bx0 = sx + idx * (box_w + gap)
            by0 = cursor_y
            draw.rounded_rectangle((bx0, by0, bx0 + box_w, by0 + box_h),
                                   radius=14, fill=(14, 20, 34, 210),
                                   outline=col + (185,), width=2)
            draw.rectangle((bx0 + 18, by0 + 2, bx0 + box_w - 18, by0 + 6), fill=col + (255,))
            draw.text((bx0 + box_w // 2, by0 + int(box_h * 0.42)), val,
                      font=num_font, fill=(248, 250, 252, 255), anchor="mm")
            draw.text((bx0 + box_w // 2, by0 + int(box_h * 0.78)), lbl,
                      font=lbl_font, fill=(160, 174, 192, 240), anchor="mm")
        cursor_y += box_h

    cta = format_text(card.cta_text, context).strip()
    if cta:
        cta_y = min(int(h * 0.86), cursor_y + int(unit * 0.075))
        cfont = load_font(find_font(True), max(18, int(unit * 0.030)))
        cb = draw.textbbox((0, 0), cta, font=cfont)
        cw = min(int(w * 0.86), (cb[2] - cb[0]) + 56)
        ch = (cb[3] - cb[1]) + 28
        cx0 = (w - cw) // 2
        draw.rounded_rectangle((cx0, cta_y - ch // 2, cx0 + cw, cta_y + ch // 2),
                               radius=ch // 2, fill=accent + (38,),
                               outline=accent + (220,), width=2)
        draw.text((w // 2, cta_y), cta, font=cfont, fill=(255, 255, 255, 255), anchor="mm")

    os.makedirs(os.path.dirname(out_path) or ".", exist_ok=True)
    canvas.convert("RGB").save(out_path, "PNG")
    return out_path


def render_card_png(template: Template, kind: str, context: Mapping[str, Any],
                    out_path: str) -> str:
    """Render the intro or outro card at the template's exact canvas size."""
    if kind not in ("intro", "outro"):
        raise ValueError("kind 必须是 intro/outro，实际 %r" % (kind,))
    card = template.intro if kind == "intro" else template.outro
    if card.style in ("esports_pro", "phonk_dark"):
        return _render_esports_card_png(template, kind, context, out_path)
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


def _render_styled_badge_png(template: Template, label: str, out_path: str) -> str:
    """Render upgraded viral badge styles (esports_banner / phonk_slash / douyin_fire)."""
    _require_pil()
    badge = template.badge
    unit = min(template.width, template.height)
    accent = _hex_to_rgb(badge.accent_color)
    raw = (label or "").strip() or "HIGHLIGHT"
    cn_title = clip_label_cn(raw) if badge.bilingual else raw
    en_sub = raw.upper() if badge.bilingual and cn_title != raw else ""

    main_size = max(26, int(round(unit * (0.048 if en_sub else 0.052))))
    sub_size = max(14, int(round(main_size * 0.42)))
    main_font = load_font(find_font(True), main_size)
    sub_font = load_font(find_font(True), sub_size)

    probe = ImageDraw.Draw(Image.new("RGBA", (8, 8)))
    mb = probe.textbbox((0, 0), cn_title, font=main_font)
    mw, mh = mb[2] - mb[0], mb[3] - mb[1]
    sw = sh = 0
    if en_sub:
        sb = probe.textbbox((0, 0), en_sub, font=sub_font)
        sw, sh = sb[2] - sb[0], sb[3] - sb[1]

    text_w = max(mw, sw)
    text_h = mh + (int(sub_size * 0.32) + sh if en_sub else 0)
    skew = int(main_size * 0.42)
    pad_x = int(main_size * 0.72)
    pad_y = int(main_size * 0.34)
    glow_pad = 14

    inner_w = text_w + pad_x * 2 + skew * 2
    inner_h = text_h + pad_y * 2
    img = Image.new("RGBA", (inner_w + glow_pad * 2, inner_h + glow_pad * 2), (0, 0, 0, 0))

    x0, y0 = glow_pad, glow_pad
    x1, y1 = glow_pad + inner_w, glow_pad + inner_h
    poly = [(x0 + skew, y0), (x1, y0), (x1 - skew, y1), (x0, y1)]

    # Soft accent glow behind the badge
    glow = Image.new("RGBA", img.size, (0, 0, 0, 0))
    ImageDraw.Draw(glow).polygon(poly, fill=accent + (135,))
    if ImageFilter is not None:
        glow = glow.filter(ImageFilter.GaussianBlur(radius=9))
    img.alpha_composite(glow)

    draw = ImageDraw.Draw(img)
    if badge.style == "phonk_slash":
        fill_col = (14, 6, 18, 232)
        draw.polygon(poly, fill=fill_col)
        # Top & bottom neon laser edges
        draw.line([poly[0], poly[1]], fill=(0, 245, 212, 240), width=3)
        draw.line([poly[3], poly[2]], fill=accent + (255,), width=4)
        # Left diagonal crimson slash
        slash = [(x0 + skew, y0), (x0 + skew + 14, y0), (x0 + 14, y1), (x0, y1)]
        draw.polygon(slash, fill=accent + (255,))
    elif badge.style == "douyin_fire":
        fill_col = (12, 10, 18, 230)
        draw.polygon(poly, fill=fill_col, outline=accent + (245,))
        draw.line([poly[0], poly[1]], fill=accent + (255,), width=3)
        draw.line([poly[3], poly[2]], fill=(255, 65, 92, 245), width=3)
        left_bar = [(x0 + skew, y0), (x0 + skew + 16, y0), (x0 + 16, y1), (x0, y1)]
        draw.polygon(left_bar, fill=accent + (255,))
        right_bar = [(x1 - 12, y0), (x1, y0), (x1 - skew, y1), (x1 - skew - 12, y1)]
        draw.polygon(right_bar, fill=(255, 65, 92, 245))
    else:  # esports_banner
        fill_col = (10, 15, 26, 232)
        draw.polygon(poly, fill=fill_col)
        draw.line([poly[0], poly[1], poly[2], poly[3], poly[0]], fill=accent + (235,), width=3)
        stripe = [(x0 + skew, y0), (x0 + skew + 18, y0), (x0 + 18, y1), (x0, y1)]
        draw.polygon(stripe, fill=accent + (255,))
        stripe2 = [(x0 + skew + 24, y0), (x0 + skew + 30, y0), (x0 + 30, y1), (x0 + 24, y1)]
        draw.polygon(stripe2, fill=(255, 255, 255, 190))

    cx = img.width // 2 + 4
    if en_sub:
        main_y = y0 + pad_y + mh // 2
        sub_y = y0 + pad_y + mh + int(sub_size * 0.32) + sh // 2
    else:
        main_y = (y0 + y1) // 2
        sub_y = 0

    if badge.style == "phonk_slash":
        draw.text((cx - 3, main_y), cn_title, font=main_font, fill=(0, 245, 212, 210), anchor="mm")
        draw.text((cx + 3, main_y), cn_title, font=main_font, fill=accent + (220,), anchor="mm")
    draw.text((cx, main_y), cn_title, font=main_font, fill=(255, 255, 255, 255),
              anchor="mm", stroke_width=2, stroke_fill=(6, 8, 14, 235))
    if en_sub:
        draw.text((cx, sub_y), en_sub, font=sub_font, fill=accent + (255,), anchor="mm")

    os.makedirs(os.path.dirname(out_path) or ".", exist_ok=True)
    img.save(out_path, "PNG")
    return out_path


def render_badge_png(template: Template, label: str, out_path: str) -> str:
    """Render a transparent highlight badge (plate + accent bar + bold label)."""
    _require_pil()
    if template.badge.style != "pill":
        return _render_styled_badge_png(template, label, out_path)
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


def _render_viral_headline_png(template: Template, context: Mapping[str, Any],
                               out_path: str) -> str:
    """Render viral Douyin / Phonk vertical framing PNG respecting Douyin safe zones.

    Layout geometry:
    * Top zone: starts below Douyin's 140px status bar and stays above the
      gameplay band ``fg_y0``. Features hero portrait + status pill + dual-tone
      glowing hook title (or Phonk RGB-split cyber title).
    * Gameplay band ``fg_y0..fg_y1``: 100% transparent interior; draws a sleek
      luminous bezel strictly outside ``fg_y0..fg_y1`` when ``effects.fg_frame``
      is enabled.
    * Bottom zone: starts right under ``fg_y1`` and finishes above Douyin's
      380px bottom caption/button safe zone (``<= 0.805 * h``), left-inset to
      stay clear of the right 140px like/comment rail.
    """
    _require_pil()
    hl = template.headline
    w, h = template.width, template.height
    accent_rgb = _hex_to_rgb(hl.accent_color or template.badge.accent_color)
    secondary_rgb = _hex_to_rgb(hl.secondary_color or "#ffffff")
    is_phonk = hl.style == "phonk_cyber"

    top_title = format_text(hl.top_title_template, context).strip()
    top_subtitle = format_text(hl.top_subtitle_template, context).strip()
    bottom_stats = format_text(hl.bottom_stats_template, context).strip()
    cta_text = format_text(hl.cta_text, context).strip()

    _fx0, fg_y0, _fx1, fg_y1 = _fg_band_rect(template)
    img = Image.new("RGBA", (w, h), (0, 0, 0, 0))

    # Top scrim strictly above gameplay band
    if fg_y0 > 24:
        top_alpha = Image.linear_gradient("L").resize((w, fg_y0)).point(
            lambda v: int((255 - v) * (215 if is_phonk else 195) / 255))
        top_scrim = Image.new("RGBA", (w, fg_y0), (10, 6, 16, 0) if is_phonk else (6, 10, 20, 0))
        top_scrim.putalpha(top_alpha)
        img.alpha_composite(top_scrim, (0, 0))

    # Bottom scrim strictly below gameplay band
    bot_h = max(0, h - fg_y1)
    if bot_h > 24:
        bot_alpha = Image.linear_gradient("L").resize((w, bot_h)).point(
            lambda v: int(v * 175 / 255))
        bot_scrim = Image.new("RGBA", (w, bot_h), (10, 6, 16, 0) if is_phonk else (6, 10, 20, 0))
        bot_scrim.putalpha(bot_alpha)
        img.alpha_composite(bot_scrim, (0, fg_y1))

    if template.effects.fg_frame:
        _draw_esports_bezel(img, template, accent_rgb, secondary_rgb)

    draw = ImageDraw.Draw(img)

    # Top safe-zone header (y >= 132px, stays strictly above fg_y0 - 18)
    top_start = max(int(h * 0.072), 120)
    top_limit = max(top_start + 80, fg_y0 - 22)

    if is_phonk:
        ghost = str(context.get("hero_name") or "DOTA 2").upper()
        gfont = load_font(find_font(True), max(54, int(w * 0.125)))
        draw.text((w // 2, min(top_limit - 40, top_start + 95)), ghost,
                  font=gfont, fill=accent_rgb + (34,), anchor="mm")

    cur_y = top_start
    # Row 1: Hero portrait + status pill (compact esports header)
    if hl.show_hero_portrait or top_subtitle:
        row_h = min(84, max(54, int((top_limit - top_start) * 0.28)))
        pill_text = top_subtitle or format_text("{result_cn} · {kda}", context).strip()
        pfont = load_font(find_font(True), max(22, int(w * 0.032)))
        pw_port = int(round(row_h * 16.0 / 9.0)) if hl.show_hero_portrait else 0
        pb = draw.textbbox((0, 0), pill_text, font=pfont) if pill_text else (0, 0, 0, 0)
        pill_w = ((pb[2] - pb[0]) + 42) if pill_text else 0
        gap = 18 if (pw_port and pill_w) else 0
        total_w = min(int(w * 0.88), pw_port + gap + pill_w)
        rx = (w - total_w) // 2

        if hl.show_hero_portrait:
            _paste_portrait_badge(
                img, template, context,
                (rx, cur_y, rx + pw_port, cur_y + row_h), accent_rgb)
            draw = ImageDraw.Draw(img)
            rx += pw_port + gap

        if pill_text:
            pill_h = min(row_h, (pb[3] - pb[1]) + 26)
            py0 = cur_y + (row_h - pill_h) // 2
            pill_w = min(pill_w, int(w * 0.88) - (pw_port + gap))
            fill_bg = (22, 8, 24, 215) if is_phonk else (12, 18, 32, 220)
            draw.rounded_rectangle((rx, py0, rx + pill_w, py0 + pill_h),
                                   radius=pill_h // 2, fill=fill_bg,
                                   outline=accent_rgb + (235,), width=2)
            draw.text((rx + pill_w // 2, py0 + pill_h // 2), pill_text,
                      font=pfont, fill=accent_rgb + (255,), anchor="mm")
        cur_y += row_h + 22

    # Row 2: Giant glowing hook title (two-tone highlight on hero_cn)
    if top_title:
        avail_h = max(60, top_limit - cur_y)
        t_size = min(max(44, int(w * 0.082)), int(avail_h * 0.52))
        tfont = load_font(find_font(True), t_size)
        lines = wrap_text(draw, top_title, tfont, int(w * 0.88))
        if len(lines) > 2:
            tfont = load_font(find_font(True), max(34, int(t_size * 0.78)))
            lines = wrap_text(draw, top_title, tfont, int(w * 0.88))[:2]
        lh = int(tfont.size * 1.18)
        stroke_w = max(3, tfont.size // 16)
        block_h = lh * len(lines)
        ty = cur_y + max(0, (avail_h - block_h) // 2)
        hero_token = str(context.get("hero_cn") or "").strip()

        for idx_l, line in enumerate(lines):
            cy = ty + lh // 2
            if is_phonk:
                draw = ImageDraw.Draw(img)
                draw.text((w // 2 - 4, cy), line, font=tfont,
                          fill=(0, 245, 212, 200), anchor="mm")
                draw.text((w // 2 + 4, cy), line, font=tfont,
                          fill=accent_rgb + (215,), anchor="mm")
                _draw_glow_text(
                    img, (w // 2, cy), line, tfont, (255, 255, 255, 255),
                    anchor="mm", stroke_width=stroke_w, stroke_fill=(6, 6, 12, 240),
                    glow_color=accent_rgb + (130,), glow_radius=12)
            elif idx_l == 0 and hero_token and hero_token in line and line != hero_token:
                # Two-tone viral Douyin headline: hero name in blazing gold + rest in white
                pre, post = line.split(hero_token, 1)
                w_pre = draw.textlength(pre, font=tfont)
                w_tok = draw.textlength(hero_token, font=tfont)
                w_post = draw.textlength(post, font=tfont)
                sx = int((w - (w_pre + w_tok + w_post)) / 2.0)
                if pre:
                    _draw_glow_text(
                        img, (sx + int(w_pre / 2), cy), pre, tfont, secondary_rgb + (255,),
                        anchor="mm", stroke_width=stroke_w, stroke_fill=(6, 10, 18, 240))
                _draw_glow_text(
                    img, (sx + int(w_pre + w_tok / 2), cy), hero_token, tfont,
                    accent_rgb + (255,), anchor="mm",
                    stroke_width=stroke_w, stroke_fill=(6, 10, 18, 240),
                    glow_color=accent_rgb + (145,), glow_radius=14)
                if post:
                    _draw_glow_text(
                        img, (sx + int(w_pre + w_tok + w_post / 2), cy), post, tfont,
                        secondary_rgb + (255,), anchor="mm",
                        stroke_width=stroke_w, stroke_fill=(6, 10, 18, 240),
                        glow_color=(255, 255, 255, 65), glow_radius=8)
            else:
                col = accent_rgb + (255,) if idx_l == 1 else secondary_rgb + (255,)
                _draw_glow_text(
                    img, (w // 2, cy), line, tfont, col, anchor="mm",
                    stroke_width=stroke_w, stroke_fill=(6, 10, 18, 240),
                    glow_color=accent_rgb + (110,), glow_radius=12)
            draw = ImageDraw.Draw(img)
            ty += lh

    # Bottom safe-zone telemetry dock: strictly BELOW fg_y1 + 26 and ABOVE Douyin bottom 380px
    # (y <= h - 380 -> 1540px on 1080x1920) and shifted slightly left to clear right 140px icons.
    safe_bot_limit = min(h - 360, int(h * 0.815))
    dock_y = fg_y1 + 26
    if (bottom_stats or cta_text) and dock_y + 52 <= safe_bot_limit:
        left_margin = 48
        right_margin = 148  # clears Douyin right-side like/comment/share rail
        avail_w = max(320, w - left_margin - right_margin)

        if bottom_stats:
            sfont = load_font(find_font(True), max(22, int(w * 0.030)))
            sb = draw.textbbox((0, 0), bottom_stats, font=sfont)
            sw, sh = sb[2] - sb[0], sb[3] - sb[1]
            plate_w = min(avail_w, sw + 62)
            plate_h = sh + 28
            px0 = left_margin
            py0 = dock_y
            bg_col = (16, 8, 22, 225) if is_phonk else (10, 14, 24, 225)
            draw.rounded_rectangle((px0, py0, px0 + plate_w, py0 + plate_h),
                                   radius=12, fill=bg_col,
                                   outline=accent_rgb + (180,), width=2)
            draw.rounded_rectangle((px0 + 10, py0 + 8, px0 + 17, py0 + plate_h - 8),
                                   radius=3, fill=accent_rgb + (255,))
            draw.text((px0 + 30, py0 + plate_h // 2), bottom_stats,
                      font=sfont, fill=(248, 250, 252, 255), anchor="lm")
            dock_y += plate_h + 14

        if cta_text and dock_y + 44 <= safe_bot_limit:
            cfont = load_font(find_font(True), max(20, int(w * 0.026)))
            cb = draw.textbbox((0, 0), cta_text, font=cfont)
            cw, ch = cb[2] - cb[0], cb[3] - cb[1]
            pill_w = min(avail_w, cw + 46)
            pill_h = ch + 20
            draw.rounded_rectangle((left_margin, dock_y, left_margin + pill_w, dock_y + pill_h),
                                   radius=pill_h // 2, fill=accent_rgb + (42,),
                                   outline=accent_rgb + (210,), width=2)
            draw.text((left_margin + pill_w // 2, dock_y + pill_h // 2), cta_text,
                      font=cfont, fill=(255, 255, 255, 255), anchor="mm")

    os.makedirs(os.path.dirname(out_path) or ".", exist_ok=True)
    img.save(out_path, "PNG")
    return out_path


def render_fg_frame_png(template: Template, out_path: str) -> str:
    """Render a standalone luminous gameplay bezel PNG when headline is disabled."""
    _require_pil()
    w, h = template.width, template.height
    accent_rgb = _hex_to_rgb(template.badge.accent_color)
    img = Image.new("RGBA", (w, h), (0, 0, 0, 0))
    _draw_esports_bezel(img, template, accent_rgb, (255, 255, 255))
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
    if hl.style in ("douyin_viral", "phonk_cyber"):
        return _render_viral_headline_png(template, context, out_path)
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
        "fg_frame": None,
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
    elif template.effects.fg_frame and template.layout.mode == "blur_pad":
        assets["fg_frame"] = render_fg_frame_png(
            template, os.path.join(asset_dir, "fg_frame.png"))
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


def badge_overlay_xy(template: Template, begin: float) -> Tuple[str, str]:
    """Return static or animated (cubic ease-out slide-in) overlay ``x``/``y``."""
    base_x, base_y = overlay_xy(template)
    if template.badge.animate != "slide_in":
        return base_x, base_y
    pos = template.badge.position
    ease = "pow(max(0\\,1-(t-%.3f)/0.280)\\,3)" % begin
    if pos in ("top_left", "bottom_left"):
        return "'(%s)-180*%s'" % (base_x, ease), base_y
    if pos in ("top_right", "bottom_right"):
        return "'(%s)+180*%s'" % (base_x, ease), base_y
    if pos == "top_center":
        return base_x, "'(%s)-90*%s'" % (base_y, ease)
    return base_x, "'(%s)+90*%s'" % (base_y, ease)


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


def _color_grade_filters(color_grade: str) -> List[str]:
    if color_grade == "vivid_esports":
        return [
            "eq=contrast=1.08:saturation=1.22:brightness=0.01",
            "unsharp=5:5:0.45:5:5:0.0",
        ]
    if color_grade == "phonk_dark":
        return [
            "eq=contrast=1.18:saturation=1.26:brightness=-0.04:gamma=0.94",
            "colorbalance=rs=-0.05:gs=-0.02:bs=0.08:rh=0.07:gh=-0.02:bh=-0.04",
            "unsharp=5:5:0.65:5:5:0.0",
        ]
    if color_grade == "cinematic_gold":
        return [
            "eq=contrast=1.10:saturation=1.14:brightness=0.00",
            "colorbalance=rs=-0.04:gs=0.00:bs=0.06:rh=0.07:gh=0.03:bh=-0.05",
            "unsharp=5:5:0.35:5:5:0.0",
        ]
    return []


def _clip_fx_filters(template: Template) -> List[str]:
    """Return per-clip visual FX filters inspired by viral Dota/Phonk edits."""
    fx = template.effects
    chain: List[str] = list(_color_grade_filters(fx.color_grade))
    if fx.vignette > 0:
        denom = max(2.2, 5.5 - 3.0 * float(fx.vignette))
        chain.append("vignette=angle=PI/%.2f" % denom)
    if fx.rgb_glitch:
        chain.append("format=yuv420p,chromashift=cbh=8:crh=-8:cbv=2:crv=-2:enable='lt(t\\,0.180)'")
    if fx.clip_flash in ("white", "black"):
        chain.append("fade=t=in:st=0:d=%.3f:color=%s" % (fx.clip_flash_sec, fx.clip_flash))
    return chain


def _impact_shake_filters(w: int, h: int) -> List[str]:
    """Damped 0.28s micro camera shake on clip entry without out-of-bounds crop."""
    return [
        "scale=%d:%d:flags=bilinear" % (w + 24, h + 24),
        "crop=%d:%d:'12+if(lt(t\\,0.280)\\,10*(1-t/0.280)*sin(t*55)\\,0)':"
        "'12+if(lt(t\\,0.280)\\,8*(1-t/0.280)*cos(t*48)\\,0)'" % (w, h),
    ]


def _video_chain(template: Template, seg: Segment, n: int) -> List[str]:
    w, h, fps = template.width, template.height, template.fps
    fx = template.effects
    if template.layout.mode != "blur_pad" or seg.kind != "clip":
        # ``fit`` clips are letterboxed; intro/outro cards are already rendered
        # at the exact canvas size, so in blur_pad templates they must bypass
        # the crop/zoom chain entirely (otherwise the brand mark is cropped off
        # and text is re-scaled around 1/crop_width_ratio).
        if seg.kind == "clip":
            normalise = (
                "scale=%d:%d:force_original_aspect_ratio=decrease,"
                "pad=%d:%d:(ow-iw)/2:(oh-ih)/2:color=black" % (w, h, w, h))
            extra = _clip_fx_filters(template)
            if fx.impact_shake:
                extra.extend(_impact_shake_filters(w, h))
            fx_str = ("," + ",".join(extra)) if extra else ""
        else:
            normalise = "scale=%d:%d:flags=lanczos" % (w, h)
            fx_str = ""
        return [
            "[%d:v]setpts=PTS-STARTPTS,fps=%d,%s%s,setsar=1,format=yuv420p[v%d]"
            % (seg.video_input, fps, normalise, fx_str, n)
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
    bg_dim = (",eq=brightness=-%.2f:saturation=0.80" % fx.bg_dim) if fx.bg_dim > 0 else ""
    fg_fx = _clip_fx_filters(template)
    fg_fx_str = ("," + ",".join(fg_fx)) if fg_fx else ""
    shake_str = ("," + ",".join(_impact_shake_filters(w, h))) if fx.impact_shake else ""
    p = "s%d" % n
    return [
        "[%d:v]setpts=PTS-STARTPTS,fps=%d,split=2[%sbg][%sfg]"
        % (seg.video_input, fps, p, p),
        "[%sbg]scale=%d:%d:force_original_aspect_ratio=increase,crop=%d:%d%s%s,"
        "scale=%d:%d:flags=bilinear[%sbg2]" % (p, bw, bh, bw, bh, blur, bg_dim, w, h, p),
        "[%sfg]crop=iw*%.4f:ih:iw*(1-%.4f)/2:0,scale=%d:-2:flags=lanczos%s[%sfg2]"
        % (p, ratio, ratio, w, fg_fx_str, p),
        "[%sbg2][%sfg2]overlay=x=(W-w)/2:y=(H-h)*%.4f:format=auto%s,"
        "setsar=1,format=yuv420p[v%d]" % (p, p, fy, shake_str, n),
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
                       fg_frame_png: Optional[str] = None,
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

    fg_frame_input: Optional[int] = None
    if fg_frame_png and headline_input is None:
        cmd.extend(["-i", fg_frame_png])
        fg_frame_input = idx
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
    elif fg_frame_input is not None:
        fb_begin, fb_end = body_window(segments, starts, total, transition)
        parts.append(
            "[%s][%d:v]overlay=x=0:y=0:enable='gte(t\\,%.3f)*lt(t\\,%.3f)':format=auto[vfr]"
            % (vcur, fg_frame_input, fb_begin, fb_end))
        vcur = "vfr"

    windows: List[Tuple[int, float, float]] = []
    if template.badge.enabled:
        for clip_index, (begin, end) in badge_windows(segments, starts, total, transition):
            xexpr, yexpr = badge_overlay_xy(template, begin)
            nxt = "vb%d" % clip_index
            parts.append(
                "[%s][%d:v]overlay=x=%s:y=%s:enable='gte(t\\,%.3f)*lt(t\\,%.3f)':format=auto[%s]"
                % (vcur, badge_inputs[clip_index], xexpr, yexpr, begin, end, nxt))
            vcur = nxt
            windows.append((clip_index, begin, end))

    if template.effects.progress_bar:
        pb_hex = (template.effects.progress_bar_color or template.badge.accent_color).lstrip("#")
        bar_h = 6
        if template.layout.mode == "blur_pad":
            _fx0, _fy0, _fx1, fy1 = _fg_band_rect(template)
            bar_y = min(h - bar_h, fy1)
            pb_begin, pb_end = body_window(segments, starts, total, transition)
            pb_dur = max(0.1, pb_end - pb_begin)
            parts.append("color=c=0x%s:s=%dx%d:r=%d:d=%.3f[pbar]" % (pb_hex, w, bar_h, fps, total))
            parts.append(
                "[%s][pbar]overlay=x='-W*(1-min(1\\,max(0\\,t-%.3f)/%.3f))':y=%d:"
                "enable='gte(t\\,%.3f)*lt(t\\,%.3f)':shortest=1[vpb]"
                % (vcur, pb_begin, pb_dur, bar_y, pb_begin, pb_end))
        else:
            bar_y = h - bar_h
            parts.append("color=c=0x%s:s=%dx%d:r=%d:d=%.3f[pbar]" % (pb_hex, w, bar_h, fps, total))
            parts.append(
                "[%s][pbar]overlay=x='-W*(1-min(1\\,t/%.3f))':y=%d:shortest=1[vpb]"
                % (vcur, max(0.1, total), bar_y))
        vcur = "vpb"

    if watermark_input is not None:
        wx, wy = watermark_overlay_xy(template)
        parts.append(
            "[%s][%d:v]overlay=x=%s:y=%s:format=auto[vwm]"
            % (vcur, watermark_input, wx, wy))
        vcur = "vwm"

    # Normalise to limited-range yuv420p even when a master clip is full-range
    # (wf-recorder writes yuvj420p; format=yuv420p alone would keep pc range).
    parts.append("[%s]scale=out_range=tv,format=yuv420p[vout]" % vcur)

    audio_fade = float(template.effects.audio_fade_sec)
    if bgm_input is not None:
        parts.append("[%s]volume=%.3f[agame]" % (acur, template.audio.duck_game_volume))
        parts.append(
            "[%d:a]atrim=0:%.3f,asetpts=PTS-STARTPTS,aresample=48000,"
            "aformat=sample_fmts=fltp:channel_layouts=stereo,volume=%.3f[abgm]"
            % (bgm_input, total, template.audio.bgm_volume))
        mix_out = "amix0" if audio_fade > 0 else "aout"
        parts.append("[agame][abgm]amix=inputs=2:duration=first:dropout_transition=0:"
                     "normalize=0[%s]" % mix_out)
        if audio_fade > 0:
            fd = min(audio_fade, max(0.05, total / 3.0))
            parts.append("[amix0]afade=t=in:st=0:d=%.3f,afade=t=out:st=%.3f:d=%.3f[aout]"
                         % (fd, max(0.0, total - fd), fd))
    elif audio_fade > 0:
        fd = min(audio_fade, max(0.05, total / 3.0))
        parts.append("[%s]afade=t=in:st=0:d=%.3f,afade=t=out:st=%.3f:d=%.3f[aout]"
                     % (acur, fd, max(0.0, total - fd), fd))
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
# Dynamic combat montage engine (speed-ramp, climax zoom/bloom/shake, hook, SFX)
# --------------------------------------------------------------------------- #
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


def _phase_video_chain(template: Template, v_input: int, phase: montage.SubPhase,
                       tag: str, out_label: str) -> List[str]:
    """Build per-sub-phase FFmpeg filters: speed, zoompan, shake, bloom, flash, RGB tear."""
    w, h, fps = template.width, template.height, template.fps
    fx = template.effects
    ed = template.editing
    out_dur = phase.out_duration
    n_frames = max(1, int(round(out_dur * fps)))
    speed = phase.speed
    is_blur = template.layout.mode == "blur_pad"

    if is_blur:
        _fx0, fy0, _fx1, fy1 = _fg_band_rect(template)
        fg_w, fg_h = w, max(2, fy1 - fy0)
    else:
        fg_w, fg_h = w, h

    parts: List[str] = []
    # Base speed + CFR normalization
    pts_expr = "(PTS-STARTPTS)/%.4f" % speed if abs(speed - 1.0) >= 0.01 else "PTS-STARTPTS"

    def _apply_fx_to_fg(in_lbl: str, dst_lbl: str) -> None:
        cur = in_lbl
        steps: List[str] = []
        # Color grade + vignette
        steps.extend(_color_grade_filters(fx.color_grade))
        if fx.vignette > 0:
            denom = max(2.2, 5.5 - 3.0 * float(fx.vignette))
            steps.append("vignette=angle=PI/%.2f" % denom)

        # Dynamic camera zoom + damped climax impact shake via zoompan
        want_zoom = abs(phase.zoom_start - 1.0) > 0.005 or abs(phase.zoom_end - 1.0) > 0.005
        want_shake = phase.impact_hit and ed.climax_shake
        if want_zoom or want_shake:
            z0 = max(1.0, float(phase.zoom_start))
            z1 = max(1.0, float(phase.zoom_end))
            if want_shake and z0 < 1.06:
                z0 = 1.06
            if want_shake and z1 < 1.04:
                z1 = 1.04
            z_expr = "%.4f+(%.4f)*min(1\\,in/%d)" % (z0, z1 - z0, n_frames)
            if want_shake:
                sf = max(6, int(round(0.32 * fps)))
                x_expr = "iw/2-(iw/zoom/2)+if(lt(in\\,%d)\\,14*(1-in/%d)*sin(in*1.15)\\,0)" % (sf, sf)
                y_expr = "ih/2-(ih/zoom/2)+if(lt(in\\,%d)\\,10*(1-in/%d)*cos(in*0.95)\\,0)" % (sf, sf)
            else:
                x_expr = "iw/2-(iw/zoom/2)"
                y_expr = "ih/2-(ih/zoom/2)"
            steps.append(
                "zoompan=z='%s':d=1:x='%s':y='%s':s=%dx%d:fps=%d,setpts=PTS-STARTPTS"
                % (z_expr, x_expr, y_expr, fg_w, fg_h, fps))

        if steps:
            mid = "%s_g" % tag
            parts.append("[%s]%s[%s]" % (cur, ",".join(steps), mid))
            cur = mid

        # Cinema spell bloom (must run in RGB gbrp — screen blend on YUV shifts U/V to magenta!).
        # Downscale the bloom branch to 1/4 resolution before gblur (sigma/4) and
        # upscale back with bilinear: visually indistinguishable glow, 5-10x faster CPU!
        bloom = float(ed.spell_bloom)
        if bloom > 0:
            if phase.impact_hit:
                bloom = min(0.72, bloom + 0.14)
            bl_w = max(2, (fg_w // 4) // 2 * 2)
            bl_h = max(2, (fg_h // 4) // 2 * 2)
            b_base, b_hi, b_gl, b_out = "%s_bb" % tag, "%s_bh" % tag, "%s_bg" % tag, "%s_bo" % tag
            parts.append("[%s]format=gbrp,split=2[%s][%s]" % (cur, b_base, b_hi))
            parts.append(
                "[%s]scale=%d:%d:flags=bilinear,eq=brightness=-0.42:contrast=2.15,"
                "gblur=sigma=3.0,scale=%d:%d:flags=bilinear[%s]"
                % (b_hi, bl_w, bl_h, fg_w, fg_h, b_gl)
            )
            parts.append("[%s][%s]blend=all_mode=screen:all_opacity=%.2f,format=yuv420p[%s]"
                         % (b_base, b_gl, bloom, b_out))
            cur = b_out

        # Climax hit: RGB chromatic tear + crisp white flash RIGHT ON THE CLIMAX FRAME
        hit_steps: List[str] = []
        if phase.impact_hit:
            hit_steps.append("format=yuv420p,chromashift=cbh=10:crh=-10:cbv=3:crv=-3:enable='lt(t\\,0.220)'")
            hit_steps.append("fade=t=in:st=0:d=0.110:color=white")
        hit_steps.extend(["trim=0:%.3f" % out_dur, "setpts=PTS-STARTPTS", "fps=%d" % fps, "setsar=1", "format=yuv420p"])
        parts.append("[%s]%s[%s]" % (cur, ",".join(hit_steps), dst_lbl))

    if not is_blur:
        parts.append(
            "[%d:v]setpts=%s,fps=%d,scale=%d:%d:force_original_aspect_ratio=decrease,"
            "pad=%d:%d:(ow-iw)/2:(oh-ih)/2:color=black[%s_n]"
            % (v_input, pts_expr, fps, w, h, w, h, tag))
        _apply_fx_to_fg("%s_n" % tag, out_label)
        return parts

    # blur_pad (9:16): dimmed blurred backdrop + dynamically zoomed/bloomed foreground window
    bw = max(2, (w // 4) // 2 * 2)
    bh = max(2, (h // 4) // 2 * 2)
    sigma = float(template.layout.blur_sigma) / 4.0
    ratio = float(template.layout.crop_width_ratio)
    fy = float(template.layout.fg_y_ratio)
    blur = ",gblur=sigma=%.2f" % sigma if sigma > 0 else ""
    bg_dim = (",eq=brightness=-%.2f:saturation=0.78" % fx.bg_dim) if fx.bg_dim > 0 else ""

    parts.append("[%d:v]setpts=%s,fps=%d,split=2[%s_bg][%s_fg]" % (v_input, pts_expr, fps, tag, tag))
    parts.append(
        "[%s_bg]scale=%d:%d:force_original_aspect_ratio=increase,crop=%d:%d%s%s,"
        "scale=%d:%d:flags=bilinear,trim=0:%.3f,setpts=PTS-STARTPTS[%s_bg2]"
        % (tag, bw, bh, bw, bh, blur, bg_dim, w, h, out_dur, tag))
    parts.append(
        "[%s_fg]crop=iw*%.4f:ih:iw*(1-%.4f)/2:0,scale=%d:%d:flags=lanczos[%s_fg0]"
        % (tag, ratio, ratio, fg_w, fg_h, tag))
    _apply_fx_to_fg("%s_fg0" % tag, "%s_fg2" % tag)
    parts.append(
        "[%s_bg2][%s_fg2]overlay=x=(W-w)/2:y=(H-h)*%.4f:format=auto,"
        "trim=0:%.3f,setpts=PTS-STARTPTS,fps=%d,setsar=1,format=yuv420p[%s]"
        % (tag, tag, fy, out_dur, fps, out_label))
    return parts


def _phase_audio_chain(a_input: int, phase: montage.SubPhase, out_label: str) -> str:
    tempo = _atempo_chain(phase.speed)
    parts = [
        "asetpts=PTS-STARTPTS",
        "aresample=48000",
        "aformat=sample_fmts=fltp:channel_layouts=stereo",
    ]
    if tempo:
        parts.append(tempo)
    if phase.speed < 0.75:
        parts.append("lowpass=f=4800")
    parts.append("atrim=0:%.3f" % phase.out_duration)
    parts.append("asetpts=PTS-STARTPTS")
    return "[%d:a]%s[%s]" % (a_input, ",".join(parts), out_label)


def build_montage_plan(template: Template, clip_paths: Sequence[str],
                       clip_durations: Sequence[float], labels: Sequence[str],
                       peaks: Sequence[float], out_path: str, *,
                       intro_png: Optional[str] = None,
                       outro_png: Optional[str] = None,
                       badge_pngs: Optional[Sequence[str]] = None,
                       watermark_png: Optional[str] = None,
                       headline_png: Optional[str] = None,
                       fg_frame_png: Optional[str] = None,
                       bgm_path: Optional[str] = None,
                       sfx_wav_path: Optional[str] = None,
                       beat_map: Optional[Any] = None,
                       beat_grid: Optional[Any] = None,
                       quality: Optional[str] = None,
                       crf: Optional[int] = None,
                       preset: str = "veryfast") -> MontagePlan:
    """Build a complete FFmpeg filtergraph for dynamic Audio-First combat montage templates."""
    if not (len(clip_paths) == len(clip_durations) == len(labels) == len(peaks)):
        raise ValueError("clip_paths/durations/labels/peaks 长度不一致")
    if not clip_paths:
        raise ValueError("至少需要一段素材")
    encode_args = quality_encode_args(quality=quality, crf=crf)

    w, h, fps = template.width, template.height, template.fps
    ed = template.editing
    resolved_beat_map = (
        beat_map if beat_map is not None
        else (audio_beats.load_beat_map(bgm_path) if bgm_path else None)
    )
    grid = beat_grid or resolved_beat_map or montage.default_beat_grid(ed.mode)
    cmd: List[str] = ["ffmpeg", "-hide_banner", "-loglevel", "warning", "-nostdin", "-y"]
    idx = 0
    parts: List[str] = []

    # Each "unit" is joined to the next via xfade (hook flash-cut or main transition).
    # Inside a main clip unit, its speed-ramp phases are seamlessly concat'd!
    # unit tuple: (kind, v_lbl, a_lbl, dur, transition_to_next_type, transition_to_next_dur,
    #              clip_index, local_hit_offsets, local_climax_window)
    units: List[Tuple[str, str, str, float, str, float, int, List[float], Optional[Tuple[float, float]]]] = []

    def add_still_unit(png: Optional[str], duration: float, what: str, unit_kind: str) -> None:
        nonlocal idx
        if not png:
            raise ValueError("%s已启用但缺少预渲染 PNG" % what)
        cmd.extend(["-loop", "1", "-framerate", str(fps), "-t", "%.3f" % duration, "-i", png])
        v_i = idx
        idx += 1
        cmd.extend(["-f", "lavfi", "-t", "%.3f" % duration, "-i", "anullsrc=r=48000:cl=stereo"])
        a_i = idx
        idx += 1
        vl, al = "uv%d" % len(units), "ua%d" % len(units)
        parts.append("[%d:v]setpts=PTS-STARTPTS,fps=%d,scale=%d:%d:flags=lanczos,setsar=1,format=yuv420p[%s]"
                     % (v_i, fps, w, h, vl))
        parts.append("[%d:a]asetpts=PTS-STARTPTS,aresample=48000,aformat=sample_fmts=fltp:channel_layouts=stereo,"
                     "atrim=0:%.3f,asetpts=PTS-STARTPTS[%s]" % (a_i, duration, al))
        units.append((unit_kind, vl, al, float(duration),
                      template.transition.type, float(template.transition.duration_sec),
                      -1, [], None))

    # 1. Cold-open explosive hook preview (beat-locked half-bar/bar cuts right at t=0!)
    flash_tr = 0.12
    hook_exit_tr = min(0.28, max(0.18, float(template.transition.duration_sec)))
    if ed.hook_preview:
        hook_cuts = montage.plan_hook_cuts(
            clip_durations, peaks, max_cuts=3,
            beat_grid=grid, flash_transition=flash_tr, exit_transition=hook_exit_tr,
        )
        for hi, (ci, hphase) in enumerate(hook_cuts):
            cmd.extend(["-ss", "%.3f" % hphase.src_start, "-t", "%.3f" % hphase.src_duration,
                        "-i", clip_paths[ci]])
            in_i = idx
            idx += 1
            tag = "hk%d" % hi
            vl, al = "uv%d" % len(units), "ua%d" % len(units)
            parts.extend(_phase_video_chain(template, in_i, hphase, tag, vl))
            parts.append(_phase_audio_chain(in_i, hphase, al))
            # Staccato flash-cut between hooks; snappy transition out of last hook onto Bar Downbeat
            tr_type = "fadewhite" if hi < len(hook_cuts) - 1 else template.transition.type
            tr_dur = flash_tr if hi < len(hook_cuts) - 1 else hook_exit_tr
            units.append(("hook", vl, al, hphase.out_duration, tr_type, tr_dur, -1, [0.0], None))

    # 2. Optional intro card (placed after cold-open hook if both enabled, or at t=0)
    if template.intro.enabled:
        add_still_unit(intro_png, template.intro.duration_sec, "片头", "intro")

    # 3. Main speed-ramped combat fights (Audio-First: climax kill locked to exact Bar Downbeat!)
    main_tr = float(template.transition.duration_sec)
    buildup_speeds: List[float] = []
    for ci, (path, dur, pk) in enumerate(zip(clip_paths, clip_durations, peaks)):
        has_next_unit = (ci < len(clip_paths) - 1) or template.outro.enabled
        phases = montage.plan_clip_phases(
            dur, pk,
            trim_dead_air=ed.trim_dead_air,
            speed_ramp=ed.speed_ramp,
            climax_zoom=ed.climax_zoom,
            target_clip_sec=ed.target_clip_sec,
            beat_grid=grid,
            transition_out=(main_tr if has_next_unit else 0.0),
        )
        for ph in phases:
            if ph.kind == "buildup":
                buildup_speeds.append(round(ph.speed, 4))
        pv_labels: List[str] = []
        pa_labels: List[str] = []
        local_cursor = 0.0
        local_hits: List[float] = []
        climax_win: Optional[Tuple[float, float]] = None

        for pi, ph in enumerate(phases):
            cmd.extend(["-ss", "%.3f" % ph.src_start, "-t", "%.3f" % ph.src_duration, "-i", path])
            in_i = idx
            idx += 1
            tag = "c%dp%d" % (ci, pi)
            pvl, pal = "pv_%s" % tag, "pa_%s" % tag
            parts.extend(_phase_video_chain(template, in_i, ph, tag, pvl))
            parts.append(_phase_audio_chain(in_i, ph, pal))
            pv_labels.append(pvl)
            pa_labels.append(pal)
            if ph.impact_hit:
                local_hits.append(round(local_cursor, 3))
                climax_win = (round(local_cursor, 3), round(local_cursor + ph.out_duration + 1.1, 3))
            local_cursor += ph.out_duration

        unit_dur = round(local_cursor, 3)
        vl, al = "uv%d" % len(units), "ua%d" % len(units)
        if len(phases) == 1:
            parts.append("[%s]fps=%d,setsar=1,format=yuv420p[%s]" % (pv_labels[0], fps, vl))
            parts.append("[%s]anull[%s]" % (pa_labels[0], al))
        else:
            parts.append("%sconcat=n=%d:v=1:a=0,fps=%d,setsar=1,format=yuv420p[%s]"
                         % ("".join("[%s]" % s for s in pv_labels), len(phases), fps, vl))
            parts.append("%sconcat=n=%d:v=0:a=1[%s]"
                         % ("".join("[%s]" % s for s in pa_labels), len(phases), al))
        units.append(("clip", vl, al, unit_dur,
                      template.transition.type, main_tr,
                      ci, local_hits, climax_win))

    # 4. Optional outro card
    if template.outro.enabled:
        add_still_unit(outro_png, template.outro.duration_sec, "片尾", "outro")

    # Compute exact xfade timeline across all units
    unit_starts: List[float] = []
    cursor = 0.0
    whoosh_times: List[float] = []
    for ui, u in enumerate(units):
        unit_starts.append(round(cursor, 3))
        if ui < len(units) - 1:
            tr_d = min(u[5], u[3] * 0.4, units[ui + 1][3] * 0.4)
            cursor = cursor + u[3] - tr_d
            if tr_d > 0 and u[0] in ("hook", "clip") and units[ui + 1][0] == "clip":
                whoosh_times.append(round(cursor + tr_d * 0.5, 3))
        else:
            cursor = cursor + u[3]
    total = round(cursor, 3)

    # Collect exact output hit timestamps, main climax drop timestamps & climax-only badge windows
    hit_times: List[float] = []
    drop_times: List[float] = []
    windows: List[Tuple[int, float, float]] = []
    hook_end = 0.0
    body_begin = total
    body_end = 0.0
    for ui, u in enumerate(units):
        ukind, _vl, _al, udur, _tt, _td, ci, lhits, cwin = u
        u_start = unit_starts[ui]
        if ukind == "hook":
            next_start = unit_starts[ui + 1] if ui + 1 < len(units) else round(u_start + udur, 3)
            hook_end = max(hook_end, next_start)
        if ukind in ("hook", "clip"):
            body_begin = min(body_begin, u_start)
            body_end = max(body_end, round(u_start + udur, 3))
        for lh in lhits:
            t_hit = round(u_start + lh, 3)
            hit_times.append(t_hit)
            if ukind == "clip":
                drop_times.append(t_hit)
        if ukind == "clip" and ci >= 0:
            if cwin is not None:
                b0 = round(u_start + cwin[0], 3)
                b1 = round(min(u_start + udur, u_start + cwin[1]), 3)
            else:
                b0, b1 = u_start, round(u_start + udur, 3)
            if b1 > b0 + 0.1:
                windows.append((ci, b0, b1))
    if body_end <= body_begin:
        body_begin, body_end = 0.0, total

    # Attach graphic & audio overlay inputs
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

    fg_frame_input: Optional[int] = None
    if fg_frame_png and headline_input is None:
        cmd.extend(["-i", fg_frame_png])
        fg_frame_input = idx
        idx += 1

    watermark_input: Optional[int] = None
    if watermark_png:
        cmd.extend(["-i", watermark_png])
        watermark_input = idx
        idx += 1

    bgm_input: Optional[int] = None
    if bgm_path:
        if resolved_beat_map is not None:
            cmd.extend(["-i", bgm_path])
        else:
            cmd.extend(["-stream_loop", "-1", "-i", bgm_path])
        bgm_input = idx
        idx += 1

    sfx_input: Optional[int] = None
    if sfx_wav_path:
        cmd.extend(["-i", sfx_wav_path])
        sfx_input = idx
        idx += 1

    # Chain all units with dynamic xfade transitions
    vcur, acur = units[0][1], units[0][2]
    for k in range(1, len(units)):
        prev_u = units[k - 1]
        cur_u = units[k]
        tr_type = prev_u[4]
        tr_d = min(prev_u[5], prev_u[3] * 0.4, cur_u[3] * 0.4)
        offset = unit_starts[k]
        if tr_d > 0.01:
            parts.append("[%s][%s]xfade=transition=%s:duration=%.3f:offset=%.3f[vx%d]"
                         % (vcur, cur_u[1], tr_type, tr_d, offset, k))
            parts.append("[%s][%s]acrossfade=d=%.3f:c1=tri:c2=tri[ax%d]"
                         % (acur, cur_u[2], tr_d, k))
        else:
            parts.append("[%s][%s]concat=n=2:v=1:a=0[vx%d]" % (vcur, cur_u[1], k))
            parts.append("[%s][%s]concat=n=2:v=0:a=1[ax%d]" % (acur, cur_u[2], k))
        vcur, acur = "vx%d" % k, "ax%d" % k

    # 2.35:1 Cinema letterbox bars on combat body window (for cinema_montage 16:9)
    if ed.cinema_bars > 0:
        bar_h = max(4, int(round(h * float(ed.cinema_bars))) // 2 * 2)
        en = "gte(t\\,%.3f)*lt(t\\,%.3f)" % (body_begin, body_end)
        parts.append(
            "[%s]drawbox=x=0:y=0:w=%d:h=%d:color=black:t=fill:enable='%s',"
            "drawbox=x=0:y=%d:w=%d:h=%d:color=black:t=fill:enable='%s'[vcb]"
            % (vcur, w, bar_h, en, h - bar_h, w, bar_h, en))
        vcur = "vcb"

    if headline_input is not None:
        parts.append(
            "[%s][%d:v]overlay=x=0:y=0:enable='gte(t\\,%.3f)*lt(t\\,%.3f)':format=auto[vhl]"
            % (vcur, headline_input, body_begin, body_end))
        vcur = "vhl"
    elif fg_frame_input is not None:
        parts.append(
            "[%s][%d:v]overlay=x=0:y=0:enable='gte(t\\,%.3f)*lt(t\\,%.3f)':format=auto[vfr]"
            % (vcur, fg_frame_input, body_begin, body_end))
        vcur = "vfr"

    # Climax-only animated kill badges (slide in right when slow-mo climax hits!)
    if template.badge.enabled:
        for clip_index, begin, end in windows:
            xexpr, yexpr = badge_overlay_xy(template, begin)
            nxt = "vb%d" % clip_index
            parts.append(
                "[%s][%d:v]overlay=x=%s:y=%s:enable='gte(t\\,%.3f)*lt(t\\,%.3f)':format=auto[%s]"
                % (vcur, badge_inputs[clip_index], xexpr, yexpr, begin, end, nxt))
            vcur = nxt

    if template.effects.progress_bar:
        pb_hex = (template.effects.progress_bar_color or template.badge.accent_color).lstrip("#")
        bar_h = 5
        if template.layout.mode == "blur_pad":
            _fx0, _fy0, _fx1, fy1 = _fg_band_rect(template)
            bar_y = min(h - bar_h, fy1)
        elif ed.cinema_bars > 0:
            bar_y = h - max(4, int(round(h * float(ed.cinema_bars))) // 2 * 2) - bar_h
        else:
            bar_y = h - bar_h
        pb_dur = max(0.1, body_end - body_begin)
        parts.append("color=c=0x%s:s=%dx%d:r=%d:d=%.3f[pbar]" % (pb_hex, w, bar_h, fps, total))
        parts.append(
            "[%s][pbar]overlay=x='-W*(1-min(1\\,max(0\\,t-%.3f)/%.3f))':y=%d:"
            "enable='gte(t\\,%.3f)*lt(t\\,%.3f)':shortest=1[vpb]"
            % (vcur, body_begin, pb_dur, bar_y, body_begin, body_end))
        vcur = "vpb"

    if watermark_input is not None:
        wx, wy = watermark_overlay_xy(template)
        parts.append("[%s][%d:v]overlay=x=%s:y=%s:format=auto[vwm]"
                     % (vcur, watermark_input, wx, wy))
        vcur = "vwm"

    parts.append("[%s]scale=out_range=tv,format=yuv420p[vout]" % vcur)

    # Audio mixing: game audio + section-stitched real BGM + subtle cinema impact SFX
    mix_inputs: List[str] = []
    game_vol = template.audio.duck_game_volume if (bgm_input is not None or sfx_input is not None) else 1.0
    parts.append("[%s]volume=%.3f[agame]" % (acur, game_vol))
    mix_inputs.append("[agame]")

    bgm_stitched = False
    if bgm_input is not None:
        if resolved_beat_map is not None:
            parts.extend(audio_beats.build_stitched_bgm_filter(
                bgm_input,
                total,
                drop_times,
                resolved_beat_map,
                bgm_volume=float(template.audio.bgm_volume),
                fade_sec=float(template.effects.audio_fade_sec),
                out_label="abgm",
            ))
            bgm_stitched = True
        else:
            bgm_trim_start = round(float(grid.beat_offset), 3) if getattr(grid, "beat_offset", 0.0) > 0.0 else 0.0
            parts.append(
                "[%d:a]atrim=start=%.3f:duration=%.3f,asetpts=PTS-STARTPTS,aresample=48000,"
                "aformat=sample_fmts=fltp:channel_layouts=stereo,volume=%.3f[abgm]"
                % (bgm_input, bgm_trim_start, total, template.audio.bgm_volume))
        mix_inputs.append("[abgm]")

    if sfx_input is not None:
        sfx_vol = 0.62 if bgm_input is not None else 0.78
        parts.append(
            "[%d:a]atrim=0:%.3f,asetpts=PTS-STARTPTS,aresample=48000,"
            "aformat=sample_fmts=fltp:channel_layouts=stereo,volume=%.2f[asfx]"
            % (sfx_input, total, sfx_vol))
        mix_inputs.append("[asfx]")

    audio_fade = float(template.effects.audio_fade_sec)
    if len(mix_inputs) == 1:
        amix_lbl = "agame"
    else:
        amix_lbl = "amix0" if audio_fade > 0 else "aout"
        parts.append("%samix=inputs=%d:duration=first:dropout_transition=0:normalize=0[%s]"
                     % ("".join(mix_inputs), len(mix_inputs), amix_lbl))

    if audio_fade > 0:
        fd = min(audio_fade, max(0.05, total / 3.0))
        parts.append("[%s]afade=t=in:st=0:d=%.3f,afade=t=out:st=%.3f:d=%.3f[aout]"
                     % (amix_lbl, fd, max(0.0, total - fd), fd))
    elif amix_lbl != "aout":
        parts.append("[%s]anull[aout]" % amix_lbl)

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
    return MontagePlan(
        cmd=cmd, graph=graph, expected_duration=total,
        hit_times=hit_times, whoosh_times=whoosh_times,
        badge_windows=windows, peaks=list(peaks),
        drop_times=drop_times, hook_end=round(hook_end, 3), bpm=float(grid.bpm),
        buildup_speeds=buildup_speeds, bgm_stitched=bgm_stitched,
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
                     clip_events: Optional[Sequence[Sequence[Any]]] = None,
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
        if template.editing.mode != "none":
            beat_map = audio_beats.load_beat_map(bgm) if bgm else None
            grid = beat_map or montage.default_beat_grid(template.editing.mode)
            def _detect_one(args: Tuple[int, str, float]) -> float:
                i, p, d = args
                explicit = clip_events[i] if (clip_events is not None and i < len(clip_events)) else None
                return montage.detect_clip_peak(p, d, explicit_peaks=explicit)

            clip_args = [(i, p, d) for i, (p, d) in enumerate(zip(clip_paths, durations))]
            if len(clip_args) > 1:
                with ThreadPoolExecutor(max_workers=min(4, len(clip_args))) as pool:
                    peaks = list(pool.map(_detect_one, clip_args))
            else:
                peaks = [_detect_one(a) for a in clip_args]
            sfx_wav = os.path.join(adir, "montage-sfx.wav") if template.editing.impact_sfx else None
            plan = build_montage_plan(
                template, list(clip_paths), durations, list(labels), peaks, out_path,
                intro_png=assets["intro"], outro_png=assets["outro"],
                badge_pngs=assets["badges"], watermark_png=assets["watermark"],
                headline_png=assets["headline"], fg_frame_png=assets["fg_frame"],
                bgm_path=bgm, sfx_wav_path=sfx_wav, beat_map=beat_map, beat_grid=grid,
                quality=effective_quality, crf=crf, preset=preset)
            if sfx_wav:
                montage.synthesize_impact_sfx_track(
                    plan.expected_duration,
                    plan.hit_times,
                    plan.whoosh_times,
                    sfx_wav,
                )
            log.info(
                "montage beat-lock: bpm=%.1f bgm=%s stitched=%s buildup_speeds=%s "
                "peaks=%s hook_end=%.3fs drops=%s hits=%s",
                plan.bpm,
                os.path.basename(bgm) if bgm else "none",
                plan.bgm_stitched,
                plan.buildup_speeds,
                peaks,
                plan.hook_end,
                plan.drop_times,
                plan.hit_times,
            )
        else:
            plan = build_compose_plan(
                template, list(clip_paths), durations, list(labels), out_path,
                intro_png=assets["intro"], outro_png=assets["outro"],
                badge_pngs=assets["badges"], watermark_png=assets["watermark"],
                headline_png=assets["headline"], fg_frame_png=assets["fg_frame"],
                bgm_path=bgm, quality=effective_quality, crf=crf, preset=preset)
        log.info("compose template=%s mode=%s quality=%s clips=%d expected=%.2fs -> %s",
                 template.id, template.editing.mode, effective_quality, len(clip_paths),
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

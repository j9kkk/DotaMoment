"""Pillow asset helpers, badges, watermarks, fonts, and BGM/quality resolvers."""

from __future__ import annotations

import colorsys
import hashlib
import logging
import os
import re
import shutil
import tempfile
from dataclasses import replace
from functools import lru_cache
from typing import Any, Callable, Dict, List, Mapping, Optional, Sequence, Tuple

try:
    from PIL import Image, ImageDraw, ImageFilter, ImageFont
except ImportError:  # pragma: no cover - host unit tests without Pillow
    Image = None  # type: ignore[assignment]
    ImageDraw = None  # type: ignore[assignment]
    ImageFilter = None  # type: ignore[assignment]
    ImageFont = None  # type: ignore[assignment]

from heroes import clip_label_cn, find_hero_portrait, hero_display_name, hero_slug
from style_registry import BADGE_STYLES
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


def resolve_callout_enabled(template: Template,
                            render_options: Optional[Mapping[str, Any]] = None) -> bool:
    """Return True when combat callout lower-thirds should be rendered."""
    if isinstance(render_options, Mapping) and render_options.get("show_callout") is not None:
        return bool(render_options.get("show_callout"))
    callout = getattr(template, "callout", None)
    return bool(getattr(callout, "enabled", False))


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
            cached = template.resolve_asset(f"_assets/bgm/{opt}{ext}")
            if cached:
                return cached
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
            cached = template.resolve_asset(f"_assets/bgm/{raw_name}{ext}")
            if cached:
                return cached
        for ext in BGM_EXTENSIONS:
            candidate = os.path.join(bgm_dir, raw_name + ext)
            if os.path.isfile(candidate):
                return candidate
    log.warning("模板 %s 的 BGM 文件不存在（%s），安全降级为无 BGM", template.id, tpl_bgm)
    return None


def _ffmpeg_threads_args() -> List[str]:
    raw = str(os.environ.get("FFMPEG_THREADS", "")).strip()
    if not raw:
        return []
    try:
        n = int(raw)
    except ValueError:
        return []
    return ["-threads", str(n)] if n > 0 else []


def quality_encode_args(quality: Optional[str] = None,
                        crf: Optional[int] = None) -> List[str]:
    """Return x264 rate-control flags for the requested quality tier."""
    extra = _ffmpeg_threads_args()
    if quality is None or not str(quality).strip():
        return ["-crf", str(20 if crf is None else int(crf))] + extra
    q = str(quality).strip().lower()
    if q not in QUALITY_MODES:
        raise ValueError("非法画质档位 %r（可选 %s）" % (quality, "/".join(QUALITY_MODES)))
    if q == QUALITY_HIGH:
        # Keep CRF 20 quality while capping transient bitrate spikes (~23 Mbps
        # bursts caused mobile progressive playback stutter).
        return ["-crf", str(20 if crf is None else int(crf)), "-maxrate", "12M", "-bufsize", "24M"] + extra
    # social: WeChat / mobile-friendly bitrate ceiling (~20-30 MB for ~50s 1080p60)
    return ["-crf", str(23 if crf is None else int(crf)), "-maxrate", "6M", "-bufsize", "12M"] + extra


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
    slug = hero_slug(hero_key)
    path = template.resolve_hero_portrait(slug) if slug else None
    if not path:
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



def _draw_badge_phonk_slash(draw, poly, x0, y0, x1, y1, skew, accent):
    draw.polygon(poly, fill=(14, 6, 18, 232))
    draw.line([poly[0], poly[1]], fill=(0, 245, 212, 240), width=3)
    draw.line([poly[3], poly[2]], fill=accent + (255,), width=4)
    slash = [(x0 + skew, y0), (x0 + skew + 14, y0), (x0 + 14, y1), (x0, y1)]
    draw.polygon(slash, fill=accent + (255,))


def _draw_badge_douyin_fire(draw, poly, x0, y0, x1, y1, skew, accent):
    draw.polygon(poly, fill=(12, 10, 18, 230), outline=accent + (245,))
    draw.line([poly[0], poly[1]], fill=accent + (255,), width=3)
    draw.line([poly[3], poly[2]], fill=(255, 65, 92, 245), width=3)
    left_bar = [(x0 + skew, y0), (x0 + skew + 16, y0), (x0 + 16, y1), (x0, y1)]
    draw.polygon(left_bar, fill=accent + (255,))
    right_bar = [(x1 - 12, y0), (x1, y0), (x1 - skew, y1), (x1 - skew - 12, y1)]
    draw.polygon(right_bar, fill=(255, 65, 92, 245))


def _draw_badge_esports_banner(draw, poly, x0, y0, x1, y1, skew, accent):
    draw.polygon(poly, fill=(10, 15, 26, 232))
    draw.line([poly[0], poly[1], poly[2], poly[3], poly[0]], fill=accent + (235,), width=3)
    stripe = [(x0 + skew, y0), (x0 + skew + 18, y0), (x0 + 18, y1), (x0, y1)]
    draw.polygon(stripe, fill=accent + (255,))
    stripe2 = [(x0 + skew + 24, y0), (x0 + skew + 30, y0), (x0 + 30, y1), (x0 + 24, y1)]
    draw.polygon(stripe2, fill=(255, 255, 255, 190))


_BADGE_CHROME = {
    "phonk_slash": (_draw_badge_phonk_slash, True),
    "douyin_fire": (_draw_badge_douyin_fire, False),
    "esports_banner": (_draw_badge_esports_banner, False),
}


@BADGE_STYLES.register("esports_banner", "phonk_slash", "douyin_fire")
def _render_styled_badge_png(template: Template, label: str, out_path: str,
                             *, label_cn: Optional[str] = None) -> str:
    """Render upgraded viral badge styles (esports_banner / phonk_slash / douyin_fire)."""
    _require_pil()
    badge = template.badge
    unit = min(template.width, template.height)
    accent = _hex_to_rgb(badge.accent_color)
    raw = (label or "").strip() or "HIGHLIGHT"
    explicit_cn = " ".join(str(label_cn or "").split())
    if explicit_cn:
        cn_title = explicit_cn
    else:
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
    chrome_fn, rgb_split = _BADGE_CHROME.get(badge.style, _BADGE_CHROME["esports_banner"])
    chrome_fn(draw, poly, x0, y0, x1, y1, skew, accent)

    cx = img.width // 2 + 4
    if en_sub:
        main_y = y0 + pad_y + mh // 2
        sub_y = y0 + pad_y + mh + int(sub_size * 0.32) + sh // 2
    else:
        main_y = (y0 + y1) // 2
        sub_y = 0

    if rgb_split:
        draw.text((cx - 3, main_y), cn_title, font=main_font, fill=(0, 245, 212, 210), anchor="mm")
        draw.text((cx + 3, main_y), cn_title, font=main_font, fill=accent + (220,), anchor="mm")
    draw.text((cx, main_y), cn_title, font=main_font, fill=(255, 255, 255, 255),
              anchor="mm", stroke_width=2, stroke_fill=(6, 8, 14, 235))
    if en_sub:
        draw.text((cx, sub_y), en_sub, font=sub_font, fill=accent + (255,), anchor="mm")

    os.makedirs(os.path.dirname(out_path) or ".", exist_ok=True)
    img.save(out_path, "PNG")
    return out_path


@BADGE_STYLES.register("pill")
def _render_pill_badge_png(template: Template, label: str, out_path: str,
                           *, label_cn: Optional[str] = None) -> str:
    """Render the classic rounded pill highlight badge."""
    _require_pil()
    unit = min(template.width, template.height)
    font_size = max(24, int(round(unit * 0.05)))
    font = load_font(find_font(True), font_size)
    explicit_cn = " ".join(str(label_cn or "").split())
    text = explicit_cn or (label or "").strip() or "HIGHLIGHT"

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


def render_badge_png(template: Template, label: str, out_path: str,
                     *, label_cn: Optional[str] = None) -> str:
    """Render a transparent highlight badge via :data:`style_registry.BADGE_STYLES`."""
    _require_pil()
    renderer = BADGE_STYLES.resolve(template.badge.style)
    return renderer(template, label, out_path, label_cn=label_cn)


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





def derive_hero_theme_colors(hero_slug: str) -> Tuple[str, str]:
    """Deterministically derive a high-contrast (accent, secondary) hex palette from ``hero_slug``.

    Uses SHA-256 + HSV color math with zero hardcoded hero tables (D-14 compliant).
    """
    slug = str(hero_slug or "").strip().lower()
    if not slug:
        return "#f59e0b", "#38bdf8"
    digest = hashlib.sha256(slug.encode("utf-8")).digest()
    hue = ((digest[0] << 8) | digest[1]) / 65535.0
    sec_hue = (hue + 0.14) % 1.0
    r1, g1, b1 = colorsys.hsv_to_rgb(hue, 0.78, 0.96)
    r2, g2, b2 = colorsys.hsv_to_rgb(sec_hue, 0.58, 0.98)
    accent = "#%02x%02x%02x" % (int(round(r1 * 255)), int(round(g1 * 255)), int(round(b1 * 255)))
    secondary = "#%02x%02x%02x" % (int(round(r2 * 255)), int(round(g2 * 255)), int(round(b2 * 255)))
    return accent, secondary


def apply_hero_theme_override(template: Template, hero_slug: str = "") -> Template:
    """Apply hero-specific accent palette when ``template.effects.hero_theme_inject`` is enabled."""
    if not getattr(template.effects, "hero_theme_inject", False):
        return template
    slug = str(hero_slug or "").strip().lower()
    if not slug:
        return template
    accent, secondary = derive_hero_theme_colors(slug)
    return replace(
        template,
        badge=replace(template.badge, accent_color=accent),
        headline=replace(template.headline, accent_color=accent, secondary_color=secondary),
        effects=replace(
            template.effects,
            progress_bar_color=(accent if template.effects.progress_bar else template.effects.progress_bar_color),
        ),
    )


def resolve_sfx_pack_files(template: Template) -> Optional[Dict[str, str]]:
    """Resolve optional CC0 SFX pack WAV files (``hit``, ``whoosh``, ``micro_hit``)."""
    pack = str(getattr(template.audio, "sfx_pack", "") or "").strip()
    if not pack:
        return None
    troot = _resolve_templates_root(template)
    out: Dict[str, str] = {}
    for stem in ("hit", "whoosh", "micro_hit"):
        rel = "_assets/sfx/%s/%s.wav" % (pack, stem)
        cached = template.resolve_asset(rel)
        if cached and os.path.isfile(cached):
            out[stem] = cached
            continue
        if troot:
            cand = os.path.join(troot, "_assets", "sfx", pack, stem + ".wav")
            if os.path.isfile(cand):
                out[stem] = cand
    return out or None


def static_overlay_cache_dir() -> str:
    """Directory for pre-composited static PNG cache keyed by ``(template, hero, aspect)``."""
    explicit = os.environ.get("STATIC_OVERLAY_CACHE_DIR", "").strip()
    if explicit:
        return explicit
    base = os.environ.get("ASSET_CACHE_DIR", "").strip()
    if base:
        return os.path.join(base, "static-overlays")
    return os.path.join(tempfile.gettempdir(), "dotamoment-static-overlays")


def _portrait_fingerprint(template: Template, context: Mapping[str, Any]) -> str:
    """Return a stable fingerprint of the hero portrait file (if enabled & present)."""
    if not template.headline.show_hero_portrait:
        return "portrait:off"
    slug = str(context.get("hero_slug") or "").strip() or hero_slug(str(context.get("hero_name") or ""))
    if not slug:
        return "portrait:none"
    p = template.resolve_hero_portrait(slug)
    if not p:
        p = find_hero_portrait(slug, _resolve_templates_root(template))
    if not p or not os.path.isfile(p):
        return "portrait:missing:" + slug
    try:
        st = os.stat(p)
        return "portrait:%s:%d:%d" % (p, st.st_size, st.st_mtime_ns)
    except OSError:
        return "portrait:err:" + p


def _static_overlay_cache_key(
    template: Template,
    hero_slug: str,
    kind: str,
    extra: str = "",
) -> str:
    payload = "|".join([
        str(template.template_hash or template.id),
        str(hero_slug or ""),
        "%dx%d" % (template.width, template.height),
        "layout:%s:%.4f:%.2f:%.4f" % (
            template.layout.mode,
            float(template.layout.crop_width_ratio),
            float(template.layout.blur_sigma),
            float(template.layout.fg_y_ratio),
        ),
        "badge:%s:%s" % (template.badge.style, template.badge.accent_color),
        "hl:%s:%s:%s:%d" % (
            template.headline.style,
            template.headline.accent_color,
            template.headline.secondary_color,
            int(bool(template.headline.show_hero_portrait)),
        ),
        "fx:%d:%.3f" % (int(bool(template.effects.fg_frame)), float(template.effects.bg_dim)),
        "wm:%.3f:%s" % (float(template.watermark.opacity), template.watermark.position),
        kind,
        extra,
    ])
    return hashlib.sha256(payload.encode("utf-8")).hexdigest()[:32]


def _render_with_static_cache(
    cache_key: str,
    out_path: str,
    render_fn: Callable[[str], str],
) -> str:
    """Reuse pre-composited static PNG from disk cache or render + store atomically."""
    if os.environ.get("DISABLE_STATIC_OVERLAY_CACHE", "").strip() == "1":
        return render_fn(out_path)
    cdir = static_overlay_cache_dir()
    cached_path = os.path.join(cdir, cache_key + ".png")
    if os.path.isfile(cached_path) and os.path.getsize(cached_path) > 0:
        os.makedirs(os.path.dirname(out_path) or ".", exist_ok=True)
        shutil.copy2(cached_path, out_path)
        return out_path
    result = render_fn(out_path)
    tmp_path = ""
    try:
        os.makedirs(cdir, exist_ok=True)
        fd, tmp_path = tempfile.mkstemp(prefix=cache_key + ".", suffix=".tmp", dir=cdir)
        os.close(fd)
        shutil.copy2(result, tmp_path)
        os.replace(tmp_path, cached_path)
    except OSError:
        if tmp_path and os.path.exists(tmp_path):
            try:
                os.unlink(tmp_path)
            except OSError:
                pass
    return result


def prepare_assets(template: Template, labels: Sequence[str],
                   context: Mapping[str, Any], asset_dir: str,
                   render_options: Optional[Mapping[str, Any]] = None,
                   *,
                   label_cns: Optional[Sequence[Optional[str]]] = None,
                   summaries: Optional[Sequence[Optional[str]]] = None) -> Dict[str, Any]:
    """Render every PNG the filtergraph needs into ``asset_dir``."""
    from compositor_cards import render_callout_png, render_card_png, render_headline_png

    os.makedirs(asset_dir, exist_ok=True)
    hero_slug = str(context.get("hero_slug") or context.get("hero") or "").strip().lower()
    assets: Dict[str, Any] = {
        "intro": None,
        "outro": None,
        "badges": [],
        "callouts": [],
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
        badges: List[str] = []
        for i, label in enumerate(labels):
            lcn = label_cns[i] if (label_cns is not None and i < len(label_cns)) else None
            badges.append(render_badge_png(
                template, label,
                os.path.join(asset_dir, "badge-%02d.png" % (i + 1)),
                label_cn=lcn,
            ))
        assets["badges"] = badges
    if resolve_callout_enabled(template, render_options) and summaries:
        callouts: List[Optional[str]] = []
        for i, raw_sum in enumerate(summaries):
            text = " ".join(str(raw_sum or "").split())
            if not text:
                callouts.append(None)
                continue
            lcn = (
                str(label_cns[i] or "").strip()
                if (label_cns is not None and i < len(label_cns))
                else ""
            )
            if not lcn and i < len(labels):
                lcn = clip_label_cn(labels[i])
            callouts.append(render_callout_png(
                template, text,
                os.path.join(asset_dir, "callout-%02d.png" % (i + 1)),
                label_cn=lcn,
            ))
        assets["callouts"] = callouts
    wm_text = resolve_watermark_text(template, context, render_options=render_options)
    if wm_text:
        wm_key = _static_overlay_cache_key(template, hero_slug, "watermark", wm_text)
        assets["watermark"] = _render_with_static_cache(
            wm_key,
            os.path.join(asset_dir, "watermark.png"),
            lambda p: render_watermark_png(template, wm_text, p),
        )
    if template.headline.enabled:
        formatted_sub = format_text(template.headline.top_subtitle_template, context)
        fallback_pill = format_text("{result_cn} · {kda}", context)
        hl_sig = "|".join([
            format_text(template.headline.top_title_template, context),
            formatted_sub or fallback_pill,
            format_text(template.headline.bottom_stats_template, context),
            format_text(template.headline.cta_text, context),
            str(context.get("hero_cn") or ""),
            str(context.get("hero_name") or ""),
            _portrait_fingerprint(template, context),
        ])
        hl_key = _static_overlay_cache_key(template, hero_slug, "headline", hl_sig)
        assets["headline"] = _render_with_static_cache(
            hl_key,
            os.path.join(asset_dir, "headline.png"),
            lambda p: render_headline_png(template, context, p),
        )
    elif template.effects.fg_frame and template.layout.mode == "blur_pad":
        fg_key = _static_overlay_cache_key(template, hero_slug, "fg_frame")
        assets["fg_frame"] = _render_with_static_cache(
            fg_key,
            os.path.join(asset_dir, "fg_frame.png"),
            lambda p: render_fg_frame_png(template, p),
        )
    return assets

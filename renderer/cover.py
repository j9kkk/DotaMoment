"""Pure-Pillow high-contrast esports cover image generator (Phase 4 / v0.4).

Generates a 16:9 (1280x720) or 9:16 (1080x1920) JPEG thumbnail from match
highlights metadata, template styling, optional hero portrait, and optional
extracted video poster frame.  Designed to be strictly best-effort: any error
(missing Pillow, corrupt poster, font failure, etc.) logs a warning and returns
``None`` so it can never fail a render job.
"""

from __future__ import annotations

import logging
import os
import re
from typing import Any, Dict, Mapping, Optional, Tuple

try:
    from PIL import Image, ImageDraw, ImageFilter, ImageFont
except ImportError:  # pragma: no cover - host unit tests without Pillow
    Image = None  # type: ignore[assignment]
    ImageDraw = None  # type: ignore[assignment]
    ImageFilter = None  # type: ignore[assignment]
    ImageFont = None  # type: ignore[assignment]

import compositor
import heroes
from style_registry import COVER_LAYOUTS
import templates

log = logging.getLogger("cover")

COVER_SIZE_16X9: Tuple[int, int] = (1280, 720)
COVER_SIZE_9X16: Tuple[int, int] = (1080, 1920)
DEFAULT_ACCENT_HEX = "#FFB020"
_HEX_RE = re.compile(r"^#?([0-9a-fA-F]{6})$")

BG_TOP_LEFT = (11, 16, 28)       # #0B101C
BG_BOTTOM_RIGHT = (23, 32, 52)   # #172034
GOLD_TITLE_RGBA = (255, 224, 102, 255)
WHITE_RGBA = (248, 250, 252, 255)
MUTED_RGBA = (176, 190, 212, 235)
STROKE_DARK_RGBA = (6, 10, 18, 245)


def cover_dimensions(template: Optional[templates.Template]) -> Tuple[int, int]:
    """Return ``(1080, 1920)`` for 9:16 templates and ``(1280, 720)`` otherwise."""
    aspect = getattr(template, "aspect", "16:9") if template is not None else "16:9"
    if str(aspect).strip() == "9:16":
        return COVER_SIZE_9X16
    return COVER_SIZE_16X9


def _parse_hex_rgb(raw: Optional[str],
                   fallback: Tuple[int, int, int] = (255, 176, 32)) -> Tuple[int, int, int]:
    if not raw:
        return fallback
    match = _HEX_RE.match(str(raw).strip())
    if not match:
        return fallback
    hx = match.group(1)
    return int(hx[0:2], 16), int(hx[2:4], 16), int(hx[4:6], 16)


def select_top_clip(highlights: Optional[Mapping[str, Any]]) -> Optional[Mapping[str, Any]]:
    """Pick the highest-scoring clip mapping (ties -> first), or ``None``."""
    clips = []
    if isinstance(highlights, Mapping):
        raw_clips = highlights.get("clips")
        if isinstance(raw_clips, (list, tuple)):
            clips = [c for c in raw_clips if isinstance(c, Mapping)]
    if not clips:
        return None
    best = clips[0]
    best_score = _numeric_score(best.get("score"))
    for clip in clips[1:]:
        score = _numeric_score(clip.get("score"))
        if score > best_score:
            best = clip
            best_score = score
    return best


def select_top_highlight(highlights: Optional[Mapping[str, Any]]) -> Tuple[str, str]:
    """Pick the highest-scoring clip (ties -> first) and return ``(cn_title, raw_label)``."""
    best = select_top_clip(highlights)
    if best is None:
        return "高光时刻", "HIGHLIGHT"

    raw_label = " ".join(str(best.get("label") or best.get("type") or "").split())
    explicit_cn = " ".join(str(best.get("label_cn") or "").split())
    if explicit_cn:
        cn_title = explicit_cn
    else:
        cn_title = " ".join((heroes.clip_label_cn(raw_label) if raw_label else "高光时刻").split())
    display_raw = raw_label.replace("_", " ").upper() if raw_label else "HIGHLIGHT"
    return cn_title, display_raw


def _numeric_score(val: Any) -> float:
    if isinstance(val, bool) or val is None:
        return 0.0
    try:
        return float(val)
    except (TypeError, ValueError):
        return 0.0


def _resolve_templates_dir(template: Optional[templates.Template],
                           templates_dir: Optional[str]) -> str:
    if templates_dir:
        return templates_dir
    tpl_dir = getattr(template, "directory", "") if template is not None else ""
    if tpl_dir:
        return os.path.dirname(os.path.abspath(tpl_dir))
    return templates.default_templates_dir()


def build_cover_metadata(
    highlights: Optional[Mapping[str, Any]],
    template: Optional[templates.Template],
    *,
    render_options: Optional[Mapping[str, Any]] = None,
    templates_dir: Optional[str] = None,
) -> Dict[str, Any]:
    """Extract normalized display fields used to draw a cover image."""
    hl: Mapping[str, Any] = highlights if isinstance(highlights, Mapping) else {}
    opts: Mapping[str, Any] = render_options if isinstance(render_options, Mapping) else {}

    width, height = cover_dimensions(template)
    is_vertical = height > width

    hero_name = str(hl.get("hero_name") or hl.get("hero_slug") or "").strip()
    slug = heroes.hero_slug(hero_name)
    hero_cn_name = " ".join(str(hl.get("hero_cn") or "").split())
    if not hero_cn_name and hero_name:
        hero_cn_name = " ".join(heroes.hero_cn(hero_name).split())
    if not hero_cn_name:
        hero_cn_name = "DOTA 2"

    resolved_tpl_dir = _resolve_templates_dir(template, templates_dir)
    portrait_path = None
    if slug and template is not None and hasattr(template, "resolve_hero_portrait"):
        portrait_path = template.resolve_hero_portrait(slug)
    if not portrait_path and (slug or hero_name):
        portrait_path = heroes.find_hero_portrait(slug or hero_name, resolved_tpl_dir)

    top_clip = select_top_clip(hl)
    top_title_cn, top_label_raw = select_top_highlight(hl)
    top_summary = " ".join(str(top_clip.get("summary") or "").split()) if top_clip is not None else ""
    kda_str = heroes.format_kda(hl)
    result_cn = heroes.format_result_cn(hl)
    win_val = hl.get("win") if isinstance(hl.get("win"), bool) else None

    raw_clips = hl.get("clips")
    clip_count = len(raw_clips) if isinstance(raw_clips, (list, tuple)) else 0

    custom_tag = " ".join(str(opts.get("custom_tag") or "").split())

    wm_override = opts.get("watermark")
    tpl_wm = getattr(template, "watermark", None)
    if wm_override is not None:
        watermark_enabled = bool(wm_override)
    elif tpl_wm is not None:
        watermark_enabled = bool(getattr(tpl_wm, "enabled", False))
    else:
        watermark_enabled = False

    badge = getattr(template, "badge", None)
    accent_hex = getattr(badge, "accent_color", DEFAULT_ACCENT_HEX) if badge is not None else DEFAULT_ACCENT_HEX
    accent_rgb = _parse_hex_rgb(accent_hex)

    return {
        "width": width,
        "height": height,
        "is_vertical": is_vertical,
        "hero_name": hero_name,
        "hero_slug": slug,
        "hero_cn": hero_cn_name,
        "portrait_path": portrait_path,
        "top_title_cn": top_title_cn,
        "top_label_raw": top_label_raw,
        "top_summary": top_summary,
        "kda": kda_str,
        "win": win_val,
        "result_cn": result_cn,
        "clip_count": clip_count,
        "custom_tag": custom_tag,
        "watermark_enabled": watermark_enabled,
        "accent_rgb": accent_rgb,
    }


def _resample_lanczos():
    resampling = getattr(Image, "Resampling", None)
    return resampling.LANCZOS if resampling is not None else getattr(Image, "LANCZOS", 1)


def _resample_bilinear():
    resampling = getattr(Image, "Resampling", None)
    return resampling.BILINEAR if resampling is not None else getattr(Image, "BILINEAR", 2)


def _cover_crop(src: "Image.Image", target_size: Tuple[int, int]) -> "Image.Image":
    tw, th = target_size
    sw, sh = src.size
    if sw <= 0 or sh <= 0:
        return Image.new("RGBA", target_size, BG_TOP_LEFT + (255,))
    scale = max(tw / float(sw), th / float(sh))
    nw = max(tw, int(round(sw * scale)))
    nh = max(th, int(round(sh * scale)))
    resized = src.resize((nw, nh), _resample_lanczos())
    left = max(0, (nw - tw) // 2)
    top = max(0, (nh - th) // 2)
    return resized.crop((left, top, left + tw, top + th))


def _diagonal_gradient(width: int, height: int,
                       c0: Tuple[int, int, int] = BG_TOP_LEFT,
                       c1: Tuple[int, int, int] = BG_BOTTOM_RIGHT) -> "Image.Image":
    """Fast diagonal RGB gradient from top-left ``c0`` to bottom-right ``c1``."""
    grid = 64
    small = Image.new("RGB", (grid, grid))
    pixels = []
    denom = float(2 * (grid - 1))
    for y in range(grid):
        for x in range(grid):
            t = (x + y) / denom
            r = int(round(c0[0] + (c1[0] - c0[0]) * t))
            g = int(round(c0[1] + (c1[1] - c0[1]) * t))
            b = int(round(c0[2] + (c1[2] - c0[2]) * t))
            pixels.append((r, g, b))
    small.putdata(pixels)
    return small.resize((width, height), _resample_bilinear())


def _build_background(width: int, height: int,
                      accent_rgb: Tuple[int, int, int],
                      poster_path: Optional[str]) -> "Image.Image":
    """Build RGBA esports backdrop from blurred poster or diagonal gradient."""
    unit = min(width, height)
    loaded_poster = False
    canvas: Optional[Image.Image] = None

    if poster_path and os.path.isfile(poster_path):
        try:
            with Image.open(poster_path) as raw:
                cropped = _cover_crop(raw.convert("RGB"), (width, height))
            if ImageFilter is not None:
                cropped = cropped.filter(ImageFilter.GaussianBlur(radius=12))
            canvas = cropped.convert("RGBA")
            # Dark blue-black vignette wash (rgba(8, 12, 22, 0.72))
            wash = Image.new("RGBA", (width, height), (8, 12, 22, 184))
            canvas = Image.alpha_composite(canvas, wash)
            # Extra bottom gradient for crisp text contrast
            grad_alpha = Image.linear_gradient("L").resize((width, height)).point(
                lambda v: int(v * 95 / 255)
            )
            bottom_shade = Image.new("RGBA", (width, height), (5, 8, 16, 0))
            bottom_shade.putalpha(grad_alpha)
            canvas = Image.alpha_composite(canvas, bottom_shade)
            loaded_poster = True
        except Exception as exc:  # noqa: BLE001 - fall back to synthetic esports backdrop
            log.warning("封面底图 %s 读取失败，回退至电竞渐变底图: %s", poster_path, exc)
            canvas = None

    if not loaded_poster or canvas is None:
        canvas = _diagonal_gradient(width, height).convert("RGBA")

    # Soft radial accent glow
    glow = Image.new("RGBA", (width, height), (0, 0, 0, 0))
    gd = ImageDraw.Draw(glow)
    if height > width:
        cx, cy = width // 2, int(height * 0.34)
        rx, ry = int(width * 0.56), int(height * 0.24)
    else:
        cx, cy = int(width * 0.30), int(height * 0.50)
        rx, ry = int(width * 0.38), int(height * 0.44)
    gd.ellipse((cx - rx, cy - ry, cx + rx, cy + ry),
               fill=accent_rgb + (58 if not loaded_poster else 44,))
    if ImageFilter is not None:
        glow = glow.filter(ImageFilter.GaussianBlur(radius=max(36, int(unit * 0.09))))
    canvas = Image.alpha_composite(canvas, glow)

    # Diagonal esports energy slashes & corner frame ticks
    deco = Image.new("RGBA", (width, height), (0, 0, 0, 0))
    dd = ImageDraw.Draw(deco)
    dd.polygon(
        [(int(width * 0.74), 0), (int(width * 0.88), 0),
         (int(width * 0.64), height), (int(width * 0.50), height)],
        fill=accent_rgb + (22,),
    )
    dd.polygon(
        [(int(width * 0.90), 0), (int(width * 0.93), 0),
         (int(width * 0.69), height), (int(width * 0.66), height)],
        fill=(255, 255, 255, 16),
    )
    margin = int(unit * 0.036)
    arm = int(unit * 0.055)
    bw = max(3, int(unit * 0.005))
    for cx0, cy0, dx, dy in (
        (margin, margin, 1, 1),
        (width - margin, margin, -1, 1),
        (margin, height - margin, 1, -1),
        (width - margin, height - margin, -1, -1),
    ):
        dd.line([(cx0, cy0), (cx0 + dx * arm, cy0)], fill=accent_rgb + (215,), width=bw)
        dd.line([(cx0, cy0), (cx0, cy0 + dy * arm)], fill=accent_rgb + (215,), width=bw)
    return Image.alpha_composite(canvas, deco)


def _rounded_mask(size: Tuple[int, int], radius: int) -> "Image.Image":
    mask = Image.new("L", size, 0)
    ImageDraw.Draw(mask).rounded_rectangle(
        (0, 0, size[0] - 1, size[1] - 1), radius=radius, fill=255
    )
    return mask


def _draw_portrait_card(canvas: "Image.Image", box: Tuple[int, int, int, int],
                        portrait_path: Optional[str], hero_cn_name: str,
                        accent_rgb: Tuple[int, int, int],
                        bold_font_path: str) -> None:
    x0, y0, x1, y1 = box
    bw, bh = x1 - x0, y1 - y0
    radius = max(14, int(min(bw, bh) * 0.12))

    # Outer accent glow
    pad = 18
    glow = Image.new("RGBA", (bw + pad * 2, bh + pad * 2), (0, 0, 0, 0))
    ImageDraw.Draw(glow).rounded_rectangle(
        (pad, pad, pad + bw, pad + bh), radius=radius, fill=accent_rgb + (145,)
    )
    if ImageFilter is not None:
        glow = glow.filter(ImageFilter.GaussianBlur(radius=12))
    canvas.alpha_composite(glow, (x0 - pad, y0 - pad))

    tile = Image.new("RGBA", (bw, bh), (14, 20, 34, 245))
    portrait_img = None
    if portrait_path and os.path.isfile(portrait_path):
        try:
            with Image.open(portrait_path) as raw:
                portrait_img = _cover_crop(raw.convert("RGBA"), (bw, bh))
        except Exception as exc:  # noqa: BLE001 - degrade to monogram emblem
            log.warning("英雄肖像 %s 加载失败，降级为徽章: %s", portrait_path, exc)
            portrait_img = None

    if portrait_img is not None:
        tile.paste(portrait_img, (0, 0))
        # Subtle bottom gradient inside portrait for polish
        fade_h = max(24, bh // 3)
        fade_alpha = Image.linear_gradient("L").resize((bw, fade_h)).point(
            lambda v: int(v * 145 / 255)
        )
        fade = Image.new("RGBA", (bw, fade_h), (6, 10, 18, 0))
        fade.putalpha(fade_alpha)
        tile.alpha_composite(fade, (0, bh - fade_h))
    else:
        # Geometric hero monogram emblem fallback
        td = ImageDraw.Draw(tile)
        td.polygon([(0, bh), (bw, 0), (bw, bh)], fill=(24, 34, 56, 255))
        td.line([(0, bh), (bw, 0)], fill=accent_rgb + (155,), width=4)
        initials = (hero_cn_name or "D2").strip()[:2]
        mfont = compositor.load_font(bold_font_path, max(36, int(min(bw, bh) * 0.40)))
        td.text((bw // 2, bh // 2), initials, font=mfont, fill=WHITE_RGBA, anchor="mm")

    mask = _rounded_mask((bw, bh), radius)
    framed = Image.new("RGBA", (bw, bh), (0, 0, 0, 0))
    framed.paste(tile, (0, 0), mask)
    fd = ImageDraw.Draw(framed)
    border_w = max(4, min(bw, bh) // 48)
    fd.rounded_rectangle(
        (border_w // 2, border_w // 2, bw - border_w // 2 - 1, bh - border_w // 2 - 1),
        radius=radius, outline=accent_rgb + (245,), width=border_w,
    )
    canvas.alpha_composite(framed, (x0, y0))


def _fit_font(draw: "ImageDraw.ImageDraw", text: str, font_path: str,
              max_size: int, min_size: int, max_width: int) -> "ImageFont.FreeTypeFont":
    size = max_size
    while size > min_size:
        font = compositor.load_font(font_path, size)
        if draw.textlength(text, font=font) <= max_width:
            return font
        size = max(min_size, int(size * 0.88))
    return compositor.load_font(font_path, min_size)


def _draw_glow_headline(canvas: "Image.Image", pos: Tuple[int, int], text: str,
                        font: "ImageFont.FreeTypeFont",
                        fill: Tuple[int, int, int, int],
                        accent_rgb: Tuple[int, int, int],
                        *, anchor: str = "mm") -> None:
    if ImageFilter is not None:
        glow_layer = Image.new("RGBA", canvas.size, (0, 0, 0, 0))
        gd = ImageDraw.Draw(glow_layer)
        gd.text(pos, text, font=font, fill=accent_rgb + (165,), anchor=anchor)
        glow_layer = glow_layer.filter(ImageFilter.GaussianBlur(radius=14))
        canvas.alpha_composite(glow_layer)
    draw = ImageDraw.Draw(canvas)
    stroke_w = max(4, font.size // 14)
    draw.text(
        pos, text, font=font, fill=fill, anchor=anchor,
        stroke_width=stroke_w, stroke_fill=STROKE_DARK_RGBA,
    )


def _draw_pill(draw: "ImageDraw.ImageDraw", cx_or_x: int, cy: int, text: str,
               font: "ImageFont.FreeTypeFont",
               bg_rgba: Tuple[int, int, int, int],
               border_rgba: Tuple[int, int, int, int],
               text_rgba: Tuple[int, int, int, int] = WHITE_RGBA,
               *, align: str = "left", pad_x: int = 24, pad_y: int = 12) -> Tuple[int, int, int, int]:
    bbox = draw.textbbox((0, 0), text, font=font)
    tw = bbox[2] - bbox[0]
    th = bbox[3] - bbox[1]
    pw = tw + pad_x * 2
    ph = th + pad_y * 2
    if align == "right":
        x1 = cx_or_x
        x0 = x1 - pw
    elif align == "center":
        x0 = cx_or_x - pw // 2
        x1 = x0 + pw
    else:
        x0 = cx_or_x
        x1 = x0 + pw
    y0 = cy - ph // 2
    y1 = y0 + ph
    draw.rounded_rectangle((x0, y0, x1, y1), radius=ph // 2,
                           fill=bg_rgba, outline=border_rgba, width=2)
    draw.text(((x0 + x1) // 2, (y0 + y1) // 2), text, font=font,
              fill=text_rgba, anchor="mm")
    return x0, y0, x1, y1


def _render_landscape(canvas: "Image.Image", meta: Dict[str, Any],
                      bold_path: str, regular_path: str) -> None:
    """16:9 (1280x720) high-contrast esports thumbnail layout."""
    w, h = meta["width"], meta["height"]
    accent = meta["accent_rgb"]
    draw = ImageDraw.Draw(canvas)

    # Top bar: brand label on left, custom_tag pill on right
    brand_font = compositor.load_font(bold_path, 22)
    draw.text((54, 42), "DOTAMOMENT  //  DOTA 2", font=brand_font, fill=MUTED_RGBA)

    if meta["custom_tag"]:
        tag_font = compositor.load_font(bold_path, 24)
        _draw_pill(
            draw, w - 54, 54, meta["custom_tag"], tag_font,
            bg_rgba=accent + (55,), border_rgba=accent + (240,),
            text_rgba=WHITE_RGBA, align="right", pad_x=24, pad_y=10,
        )

    # Left column: glowing hero portrait card
    p_x0 = 64
    p_w = 456
    p_h = 340
    p_y0 = 152
    _draw_portrait_card(
        canvas, (p_x0, p_y0, p_x0 + p_w, p_y0 + p_h),
        meta["portrait_path"], meta["hero_cn"], accent, bold_path,
    )
    draw = ImageDraw.Draw(canvas)

    # Hero Chinese name ribbon beneath portrait
    hero_font = _fit_font(draw, meta["hero_cn"], bold_path, 48, 28, p_w)
    draw.text(
        (p_x0 + p_w // 2, p_y0 + p_h + 44), meta["hero_cn"],
        font=hero_font, fill=WHITE_RGBA, anchor="mm",
        stroke_width=3, stroke_fill=STROKE_DARK_RGBA,
    )
    if meta["hero_slug"]:
        sub_slug = meta["hero_slug"].replace("_", " ").upper()
        slug_font = compositor.load_font(regular_path, 20)
        draw.text(
            (p_x0 + p_w // 2, p_y0 + p_h + 84), sub_slug,
            font=slug_font, fill=accent + (220,), anchor="mm",
        )

    # Right column: accent bar + top highlight headline + stats card
    rx0 = 568
    rx1 = w - 64
    r_max_w = rx1 - rx0
    r_cx = (rx0 + rx1) // 2

    # Accent bar + English sub-label
    draw.rounded_rectangle((rx0, 146, rx0 + 108, 154), radius=4, fill=accent + (255,))
    raw_lbl_font = compositor.load_font(bold_path, 22)
    draw.text((rx0 + 124, 150), meta["top_label_raw"],
              font=raw_lbl_font, fill=accent + (240,), anchor="lm")

    # Main high-impact Chinese headline (+ optional concise summary subtitle pill)
    top_summary = str(meta.get("top_summary") or "").strip()
    headline_y = 236 if top_summary else 256
    headline_font = _fit_font(draw, meta["top_title_cn"], bold_path, 114 if top_summary else 118, 52, r_max_w)
    _draw_glow_headline(
        canvas, (r_cx, headline_y), meta["top_title_cn"], headline_font,
        GOLD_TITLE_RGBA, accent, anchor="mm",
    )
    draw = ImageDraw.Draw(canvas)

    if top_summary:
        display_sum = (top_summary[:26] + "…") if len(top_summary) > 27 else top_summary
        sum_font = _fit_font(draw, display_sum, bold_path, 24, 16, r_max_w - 48)
        _draw_pill(
            draw, r_cx, 322, display_sum, sum_font,
            bg_rgba=(10, 15, 28, 205), border_rgba=accent + (185,),
            text_rgba=WHITE_RGBA, align="center", pad_x=22, pad_y=8,
        )

    # Stats card (K/D/A + result + clip count)
    card_y0 = 360
    card_y1 = 584
    draw.rounded_rectangle(
        (rx0, card_y0, rx1, card_y1), radius=22,
        fill=(10, 15, 28, 215), outline=accent + (180,), width=2,
    )

    kda_text = meta["kda"] or "MVP HIGHLIGHT"
    kda_lbl_font = compositor.load_font(regular_path, 20)
    draw.text((rx0 + 34, card_y0 + 34), "MATCH K / D / A" if meta["kda"] else "FEATURED MATCH",
              font=kda_lbl_font, fill=MUTED_RGBA, anchor="lm")

    kda_font = _fit_font(draw, kda_text, bold_path, 58, 32, r_max_w - 68)
    draw.text((rx0 + 34, card_y0 + 96), kda_text, font=kda_font,
              fill=WHITE_RGBA, anchor="lm")

    # Pill row inside stats card: win/loss + clip count
    pill_y = card_y1 - 46
    pill_x = rx0 + 34
    pill_font = compositor.load_font(bold_path, 24)
    if meta["result_cn"]:
        res_rgb = (16, 185, 129) if meta["win"] is True else (239, 68, 68)
        res_text = "%s · %s" % (meta["result_cn"], "WIN" if meta["win"] is True else "LOSS")
        box = _draw_pill(
            draw, pill_x, pill_y, res_text, pill_font,
            bg_rgba=res_rgb + (56,), border_rgba=res_rgb + (235,),
            text_rgba=WHITE_RGBA, align="left", pad_x=22, pad_y=10,
        )
        pill_x = box[2] + 18

    if meta["clip_count"] > 0:
        clip_text = "%d 段高光" % meta["clip_count"]
        _draw_pill(
            draw, pill_x, pill_y, clip_text, pill_font,
            bg_rgba=accent + (46,), border_rgba=accent + (225,),
            text_rgba=WHITE_RGBA, align="left", pad_x=22, pad_y=10,
        )

    # Bottom-right watermark when enabled
    if meta["watermark_enabled"]:
        wm_font = compositor.load_font(bold_path, 22)
        draw.text((w - 54, h - 40), "DotaMoment",
                  font=wm_font, fill=(226, 232, 240, 175), anchor="rm")


def _render_portrait(canvas: "Image.Image", meta: Dict[str, Any],
                     bold_path: str, regular_path: str) -> None:
    """9:16 (1080x1920) vertical Douyin/TikTok esports cover layout."""
    w, h = meta["width"], meta["height"]
    accent = meta["accent_rgb"]
    draw = ImageDraw.Draw(canvas)

    # Top bar: brand label + optional custom_tag pill
    brand_font = compositor.load_font(bold_path, 28)
    draw.text((64, 68), "DOTAMOMENT", font=brand_font, fill=MUTED_RGBA)

    if meta["custom_tag"]:
        tag_font = compositor.load_font(bold_path, 30)
        _draw_pill(
            draw, w - 64, 82, meta["custom_tag"], tag_font,
            bg_rgba=accent + (60,), border_rgba=accent + (245,),
            text_rgba=WHITE_RGBA, align="right", pad_x=28, pad_y=12,
        )

    # Upper-center: wide glowing hero portrait card
    p_w = 780
    p_h = 440
    p_x0 = (w - p_w) // 2
    p_y0 = 210
    _draw_portrait_card(
        canvas, (p_x0, p_y0, p_x0 + p_w, p_y0 + p_h),
        meta["portrait_path"], meta["hero_cn"], accent, bold_path,
    )
    draw = ImageDraw.Draw(canvas)

    # Accent bar + English highlight label
    bar_w = 180
    bar_y = p_y0 + p_h + 76
    draw.rounded_rectangle(((w - bar_w) // 2, bar_y, (w + bar_w) // 2, bar_y + 10),
                           radius=5, fill=accent + (255,))
    raw_lbl_font = compositor.load_font(bold_path, 30)
    draw.text((w // 2, bar_y + 48), meta["top_label_raw"],
              font=raw_lbl_font, fill=accent + (245,), anchor="mm")

    # Giant bold Chinese highlight headline (+ optional concise summary subtitle pill)
    top_summary = str(meta.get("top_summary") or "").strip()
    headline_y = bar_y + (164 if top_summary else 184)
    headline_font = _fit_font(draw, meta["top_title_cn"], bold_path, 146 if top_summary else 152, 68, w - 110)
    _draw_glow_headline(
        canvas, (w // 2, headline_y), meta["top_title_cn"], headline_font,
        GOLD_TITLE_RGBA, accent, anchor="mm",
    )
    draw = ImageDraw.Draw(canvas)

    if top_summary:
        display_sum = (top_summary[:22] + "…") if len(top_summary) > 23 else top_summary
        sum_font = _fit_font(draw, display_sum, bold_path, 30, 20, w - 140)
        _draw_pill(
            draw, w // 2, headline_y + 104, display_sum, sum_font,
            bg_rgba=(10, 15, 28, 210), border_rgba=accent + (195,),
            text_rgba=WHITE_RGBA, align="center", pad_x=26, pad_y=10,
        )
        hero_y = headline_y + 188
    else:
        hero_y = headline_y + 132

    # Hero Chinese name below headline
    hero_font = _fit_font(draw, meta["hero_cn"], bold_path, 68, 36, w - 140)
    draw.text(
        (w // 2, hero_y), meta["hero_cn"], font=hero_font, fill=WHITE_RGBA,
        anchor="mm", stroke_width=4, stroke_fill=STROKE_DARK_RGBA,
    )

    # Stats card
    card_x0 = 84
    card_x1 = w - 84
    card_y0 = hero_y + (76 if top_summary else 92)
    card_y1 = card_y0 + 340
    draw.rounded_rectangle(
        (card_x0, card_y0, card_x1, card_y1), radius=28,
        fill=(10, 15, 28, 220), outline=accent + (195,), width=3,
    )

    kda_text = meta["kda"] or "MVP HIGHLIGHT"
    kda_lbl_font = compositor.load_font(regular_path, 26)
    draw.text((w // 2, card_y0 + 54), "MATCH K / D / A" if meta["kda"] else "FEATURED MATCH",
              font=kda_lbl_font, fill=MUTED_RGBA, anchor="mm")

    kda_font = _fit_font(draw, kda_text, bold_path, 76, 40, (card_x1 - card_x0) - 80)
    draw.text((w // 2, card_y0 + 146), kda_text, font=kda_font,
              fill=WHITE_RGBA, anchor="mm")

    # Result + clip count pills centered on bottom row of stats card
    pill_y = card_y1 - 74
    pill_font = compositor.load_font(bold_path, 32)
    pills = []
    if meta["result_cn"]:
        res_rgb = (16, 185, 129) if meta["win"] is True else (239, 68, 68)
        res_text = "%s · %s" % (meta["result_cn"], "WIN" if meta["win"] is True else "LOSS")
        pills.append((res_text, res_rgb + (58,), res_rgb + (240,)))
    if meta["clip_count"] > 0:
        pills.append(("%d 段高光" % meta["clip_count"], accent + (50,), accent + (235,)))

    if len(pills) == 1:
        text, bg_c, bd_c = pills[0]
        _draw_pill(draw, w // 2, pill_y, text, pill_font, bg_c, bd_c,
                   align="center", pad_x=30, pad_y=14)
    elif len(pills) == 2:
        widths = []
        for text, _bg, _bd in pills:
            bb = draw.textbbox((0, 0), text, font=pill_font)
            widths.append((bb[2] - bb[0]) + 60)
        gap = 28
        total_w = widths[0] + gap + widths[1]
        start_x = (w - total_w) // 2
        b0 = _draw_pill(draw, start_x, pill_y, pills[0][0], pill_font,
                        pills[0][1], pills[0][2], align="left", pad_x=30, pad_y=14)
        _draw_pill(draw, b0[2] + gap, pill_y, pills[1][0], pill_font,
                   pills[1][1], pills[1][2], align="left", pad_x=30, pad_y=14)

    # Bottom-right watermark when enabled
    if meta["watermark_enabled"]:
        wm_font = compositor.load_font(bold_path, 28)
        draw.text((w - 64, h - 68), "DotaMoment",
                  font=wm_font, fill=(226, 232, 240, 175), anchor="rm")


def resolve_cover_layout_name(template: Optional[templates.Template]) -> str:
    """Choose a registered :data:`style_registry.COVER_LAYOUTS` name from template styling."""
    if template is None:
        return "esports_classic"
    tags = {str(t).strip().lower() for t in (getattr(template, "tags", ()) or ())}
    hl_style = str(getattr(getattr(template, "headline", None), "style", "") or "").strip().lower()
    badge_style = str(getattr(getattr(template, "badge", None), "style", "") or "").strip().lower()
    if hl_style == "phonk_cyber" or badge_style == "phonk_slash" or "phonk" in tags or "cyber" in tags:
        return "phonk_neon"
    if "support" in tags:
        return "support_tactical"
    if "cinematic" in tags or "film" in tags or getattr(getattr(template, "editing", None), "cinema_bars", 0.0) > 0:
        return "cinematic_split"
    return "esports_classic"


@COVER_LAYOUTS.register("esports_classic")
def _layout_esports_classic(canvas: Any, meta: Mapping[str, Any], bold_path: str, regular_path: str) -> None:
    if meta["is_vertical"]:
        _render_portrait(canvas, meta, bold_path, regular_path)
    else:
        _render_landscape(canvas, meta, bold_path, regular_path)


@COVER_LAYOUTS.register("phonk_neon")
def _layout_phonk_neon(canvas: Any, meta: Mapping[str, Any], bold_path: str, regular_path: str) -> None:
    draw = ImageDraw.Draw(canvas, "RGBA")
    w, h = canvas.size
    accent = meta["accent_rgb"]
    # Subtle neon scanline accents + diagonal slash framing
    for y in range(0, h, 8):
        draw.line((0, y, w, y), fill=(0, 0, 0, 26), width=1)
    draw.polygon([(0, 0), (int(w * 0.28), 0), (int(w * 0.14), h), (0, h)], fill=accent + (26,))
    _layout_esports_classic(canvas, meta, bold_path, regular_path)


@COVER_LAYOUTS.register("cinematic_split")
def _layout_cinematic_split(canvas: Any, meta: Mapping[str, Any], bold_path: str, regular_path: str) -> None:
    draw = ImageDraw.Draw(canvas, "RGBA")
    w, h = canvas.size
    bar_h = max(24, int(round(h * 0.055)))
    draw.rectangle((0, 0, w, bar_h), fill=(4, 6, 12, 235))
    draw.rectangle((0, h - bar_h, w, h), fill=(4, 6, 12, 235))
    _layout_esports_classic(canvas, meta, bold_path, regular_path)


@COVER_LAYOUTS.register("support_tactical")
def _layout_support_tactical(canvas: Any, meta: Mapping[str, Any], bold_path: str, regular_path: str) -> None:
    draw = ImageDraw.Draw(canvas, "RGBA")
    w, h = canvas.size
    accent = meta["accent_rgb"]
    # Clean tactical corner brackets
    m, ln = 28, 44
    for (x0, y0, dx, dy) in ((m, m, 1, 1), (w - m, m, -1, 1), (m, h - m, 1, -1), (w - m, h - m, -1, -1)):
        draw.line((x0, y0, x0 + dx * ln, y0), fill=accent + (210,), width=4)
        draw.line((x0, y0, x0, y0 + dy * ln), fill=accent + (210,), width=4)
    _layout_esports_classic(canvas, meta, bold_path, regular_path)


def generate_cover(
    highlights: Mapping[str, Any],
    template: templates.Template,
    dest_path: str,
    *,
    render_options: Optional[Mapping[str, Any]] = None,
    templates_dir: Optional[str] = None,
    poster_path: Optional[str] = None,
) -> Optional[str]:
    """Generate a high-contrast esports JPEG cover image (best-effort).

    Returns ``dest_path`` on success, or ``None`` (after logging a warning) on
    any error so cover generation can never fail a render job.
    """
    if not dest_path:
        log.warning("生成电竞封面跳过：dest_path 为空")
        return None
    if Image is None or ImageDraw is None or ImageFont is None:
        log.warning("生成电竞封面跳过：当前环境未安装 Pillow (PIL)")
        return None
    try:
        meta = build_cover_metadata(
            highlights, template,
            render_options=render_options,
            templates_dir=templates_dir,
        )
        bold_path = compositor.find_font(bold=True)
        try:
            regular_path = compositor.find_font(bold=False)
        except Exception:  # noqa: BLE001
            regular_path = bold_path

        canvas = _build_background(
            meta["width"], meta["height"], meta["accent_rgb"], poster_path
        )
        layout_fn = COVER_LAYOUTS.resolve(resolve_cover_layout_name(template))
        layout_fn(canvas, meta, bold_path, regular_path)

        parent = os.path.dirname(dest_path)
        if parent:
            os.makedirs(parent, exist_ok=True)
        canvas.convert("RGB").save(dest_path, format="JPEG", quality=90, optimize=True)

        if not os.path.isfile(dest_path) or os.path.getsize(dest_path) <= 0:
            log.warning("生成电竞封面失败：未写入有效 JPEG (%s)", dest_path)
            if os.path.exists(dest_path):
                try:
                    os.unlink(dest_path)
                except OSError:
                    pass
            return None
        return dest_path
    except Exception as exc:  # noqa: BLE001 - best-effort, never fail the job
        log.warning("生成电竞封面失败（忽略，不影响成片上传）: %s", exc)
        return None

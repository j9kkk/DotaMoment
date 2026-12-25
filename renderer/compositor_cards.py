"""Pillow intro/outro cards and vertical viral headline renderers."""

from __future__ import annotations

import os
from typing import Any, List, Mapping, Tuple

from compositor_assets import (
    CARD_BOTTOM_COLOR, CARD_SUBTITLE_COLOR, CARD_TITLE_COLOR, CARD_TOP_COLOR,
    Image, ImageDraw, ImageFilter,
    _draw_esports_bezel, _draw_glow_text, _fg_band_rect, _hex_to_rgb,
    _paste_portrait_badge, _require_pil,
    find_font, format_text, load_font, wrap_text,
)
from style_registry import (
    CALLOUT_STYLES, CARD_STYLES, HEADLINE_STYLES,
    get_callout_theme, get_card_theme, get_headline_theme,
)
from templates import Template

def _gradient_canvas(width: int, height: int,
                     top_color: Tuple[int, int, int] = CARD_TOP_COLOR,
                     bottom_color: Tuple[int, int, int] = CARD_BOTTOM_COLOR) -> Image.Image:
    _require_pil()
    base = Image.new("RGB", (width, height), top_color)
    bottom = Image.new("RGB", (width, height), bottom_color)
    mask = Image.linear_gradient("L").resize((width, height))
    return Image.composite(bottom, base, mask)


@CARD_STYLES.register("esports_pro", "phonk_dark")
def _render_esports_card_png(template: Template, kind: str, context: Mapping[str, Any],
                             out_path: str) -> str:
    """Render an esports-broadcast / Phonk intro or outro card with KDA & portrait."""
    card = template.intro if kind == "intro" else template.outro
    w, h = template.width, template.height
    unit = min(w, h)
    accent = _hex_to_rgb(template.badge.accent_color)
    theme = get_card_theme(card.style)

    canvas = _gradient_canvas(w, h, theme.top_bg, theme.bottom_bg).convert("RGBA")

    # Atmospheric radial accent spotlight behind centre
    spot = Image.new("RGBA", (w, h), (0, 0, 0, 0))
    sd = ImageDraw.Draw(spot)
    rx, ry = int(w * 0.42), int(h * 0.28)
    sd.ellipse((w // 2 - rx, h // 2 - ry, w // 2 + rx, h // 2 + ry),
               fill=accent + (theme.spot_alpha,))
    if ImageFilter is not None:
        spot = spot.filter(ImageFilter.GaussianBlur(radius=max(32, int(unit * 0.08))))
    canvas.alpha_composite(spot)

    # Diagonal esports energy slashes & corner frame brackets
    deco = Image.new("RGBA", (w, h), (0, 0, 0, 0))
    dd = ImageDraw.Draw(deco)
    dd.polygon([(int(w * 0.72), 0), (int(w * 0.86), 0),
                (int(w * 0.62), h), (int(w * 0.48), h)], fill=accent + (theme.slash_alpha,))
    dd.polygon([(int(w * 0.89), 0), (int(w * 0.93), 0),
                (int(w * 0.69), h), (int(w * 0.65), h)], fill=(255, 255, 255, 16))
    if theme.scanlines:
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
        if theme.rgb_split_title:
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


@CARD_STYLES.register("classic")
def _render_classic_card_png(template: Template, kind: str, context: Mapping[str, Any],
                             out_path: str) -> str:
    """Render the classic gradient intro/outro card."""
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


def render_card_png(template: Template, kind: str, context: Mapping[str, Any],
                    out_path: str) -> str:
    """Render the intro or outro card via :data:`style_registry.CARD_STYLES`."""
    if kind not in ("intro", "outro"):
        raise ValueError("kind 必须是 intro/outro，实际 %r" % (kind,))
    card = template.intro if kind == "intro" else template.outro
    renderer = CARD_STYLES.resolve(card.style)
    return renderer(template, kind, context, out_path)



@HEADLINE_STYLES.register("douyin_viral", "phonk_cyber")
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
    theme = get_headline_theme(hl.style)

    top_title = format_text(hl.top_title_template, context).strip()
    top_subtitle = format_text(hl.top_subtitle_template, context).strip()
    bottom_stats = format_text(hl.bottom_stats_template, context).strip()
    cta_text = format_text(hl.cta_text, context).strip()

    _fx0, fg_y0, _fx1, fg_y1 = _fg_band_rect(template)
    img = Image.new("RGBA", (w, h), (0, 0, 0, 0))

    # Top scrim strictly above gameplay band
    if fg_y0 > 24:
        top_alpha = Image.linear_gradient("L").resize((w, fg_y0)).point(
            lambda v: int((255 - v) * theme.top_scrim_alpha / 255))
        top_scrim = Image.new("RGBA", (w, fg_y0), theme.scrim_rgb + (0,))
        top_scrim.putalpha(top_alpha)
        img.alpha_composite(top_scrim, (0, 0))

    # Bottom scrim strictly below gameplay band
    bot_h = max(0, h - fg_y1)
    if bot_h > 24:
        bot_alpha = Image.linear_gradient("L").resize((w, bot_h)).point(
            lambda v: int(v * 175 / 255))
        bot_scrim = Image.new("RGBA", (w, bot_h), theme.scrim_rgb + (0,))
        bot_scrim.putalpha(bot_alpha)
        img.alpha_composite(bot_scrim, (0, fg_y1))

    if template.effects.fg_frame:
        _draw_esports_bezel(img, template, accent_rgb, secondary_rgb)

    draw = ImageDraw.Draw(img)

    # Top safe-zone header (y >= 132px, stays strictly above fg_y0 - 18)
    top_start = max(int(h * 0.072), 120)
    top_limit = max(top_start + 80, fg_y0 - 22)

    if theme.ghost_hero_bg:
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
            draw.rounded_rectangle((rx, py0, rx + pill_w, py0 + pill_h),
                                   radius=pill_h // 2, fill=theme.pill_bg,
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
            if theme.rgb_split_title:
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
            draw.rounded_rectangle((px0, py0, px0 + plate_w, py0 + plate_h),
                                   radius=12, fill=theme.dock_bg,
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


@HEADLINE_STYLES.register("classic")
def _render_classic_headline_png(template: Template, context: Mapping[str, Any],
                                 out_path: str) -> str:
    """Render the classic transparent top/bottom headline overlay."""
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


def render_headline_png(template: Template, context: Mapping[str, Any],
                        out_path: str) -> str:
    """Render a full-frame transparent PNG via :data:`style_registry.HEADLINE_STYLES`."""
    _require_pil()
    renderer = HEADLINE_STYLES.resolve(template.headline.style)
    return renderer(template, context, out_path)


@CALLOUT_STYLES.register("esports_bar", "phonk_bar", "minimal_caption")
def _render_themed_callout_png(template: Template, text: str, out_path: str,
                               *, label_cn: str = "") -> str:
    """Render a semi-transparent esports lower-third PNG card for ``clip.summary``."""
    _require_pil()
    summary = " ".join(str(text or "").split())
    if not summary:
        raise ValueError("callout 文案不能为空")

    w, h = template.width, template.height
    unit = min(w, h)
    accent = _hex_to_rgb(template.badge.accent_color)
    style = getattr(template.callout, "style", "esports_bar")
    theme = get_callout_theme(style)

    font_size = max(22, int(round(unit * 0.029)))
    font = load_font(find_font(True), font_size)
    tag_font = load_font(find_font(True), max(18, int(round(font_size * 0.78))))

    max_plate_w = int(w * (0.76 if w >= h else 0.88))
    probe = ImageDraw.Draw(Image.new("RGBA", (8, 8)))

    tag_text = " ".join(str(label_cn or "").split())
    if len(tag_text) > 8 or theme.hide_tag:
        tag_text = ""

    pad_x = max(18, int(font_size * 0.75))
    pad_y = max(12, int(font_size * 0.44))
    stripe_w = max(5, int(font_size * 0.18))
    gap = max(12, int(font_size * 0.45))

    tag_w = 0
    tag_h = 0
    if tag_text:
        tb = probe.textbbox((0, 0), tag_text, font=tag_font)
        tag_w = (tb[2] - tb[0]) + 26
        tag_h = (tb[3] - tb[1]) + 14

    reserved_w = pad_x * 2 + stripe_w + gap + (tag_w + gap if tag_text else 0)
    text_max_w = max(200, max_plate_w - reserved_w)
    lines = wrap_text(probe, summary, font, text_max_w)
    if len(lines) > 2:
        second = lines[1]
        while second and probe.textlength(second + "…", font=font) > text_max_w:
            second = second[:-1]
        lines = [lines[0], (second + "…") if second else "…"]

    line_h = int(round(font_size * 1.32))
    max_line_w = max(int(probe.textlength(line, font=font)) for line in lines)
    text_block_h = line_h * len(lines)

    plate_w = min(max_plate_w, reserved_w + max_line_w + 4)
    plate_h = max(text_block_h, tag_h) + pad_y * 2
    radius = max(10, int(plate_h * 0.22))

    img = Image.new("RGBA", (plate_w, plate_h), (0, 0, 0, 0))
    draw = ImageDraw.Draw(img)

    bg_rgba = theme.bg_rgba
    border_rgba = theme.fixed_border if theme.fixed_border is not None else accent + (theme.border_alpha,)

    draw.rounded_rectangle(
        (1, 1, plate_w - 2, plate_h - 2),
        radius=radius, fill=bg_rgba, outline=border_rgba, width=2,
    )

    cursor_x = pad_x
    draw.rounded_rectangle(
        (cursor_x, pad_y, cursor_x + stripe_w, plate_h - pad_y),
        radius=max(2, stripe_w // 2), fill=accent + (255,),
    )
    cursor_x += stripe_w + gap

    if tag_text:
        ty0 = (plate_h - tag_h) // 2
        draw.rounded_rectangle(
            (cursor_x, ty0, cursor_x + tag_w, ty0 + tag_h),
            radius=tag_h // 2, fill=accent + (46,), outline=accent + (235,), width=2,
        )
        draw.text(
            (cursor_x + tag_w // 2, plate_h // 2), tag_text,
            font=tag_font, fill=accent + (255,), anchor="mm",
        )
        cursor_x += tag_w + gap

    ty = (plate_h - text_block_h) // 2
    for line in lines:
        draw.text(
            (cursor_x, ty + line_h // 2), line,
            font=font, fill=(248, 250, 252, 255), anchor="lm",
            stroke_width=2, stroke_fill=(6, 10, 18, 220),
        )
        ty += line_h

    os.makedirs(os.path.dirname(out_path) or ".", exist_ok=True)
    img.save(out_path, "PNG")
    return out_path


def render_callout_png(template: Template, text: str, out_path: str,
                       *, label_cn: str = "") -> str:
    """Render a combat callout PNG via :data:`style_registry.CALLOUT_STYLES`."""
    _require_pil()
    style = getattr(template.callout, "style", "esports_bar")
    renderer = CALLOUT_STYLES.resolve(style)
    return renderer(template, text, out_path, label_cn=label_cn)




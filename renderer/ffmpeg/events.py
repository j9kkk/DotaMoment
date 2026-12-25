"""Short-window event overlay plugins for DotaMoment compositor.

Every plugin renders lightweight Pillow RGBA chips and attaches them to the
FFmpeg filtergraph with bounded ``-loop 1 -framerate <fps> -t <dur>`` inputs
plus ``setpts=PTS+<begin>/TB`` so FFmpeg NEVER decodes full-timeline overlay
streams (only the short active event window is decoded).
"""

from __future__ import annotations

import math
import os
from dataclasses import dataclass
from typing import Any, Dict, List, Mapping, Optional, Sequence, Tuple

from compositor_assets import (
    Image,
    ImageDraw,
    ImageFilter,
    _fg_band_rect,
    _hex_to_rgb,
    _require_pil,
    find_font,
    load_font,
)
from ffmpeg.graph import InputRegistry
from heroes import clip_label_cn
from style_registry import EVENT_PLUGINS
from templates import EventPlugin, Template


@dataclass(frozen=True)
class EventOverlayItem:
    """One short-window event overlay asset scheduled on the output timeline."""

    plugin: str
    png_path: str
    begin_sec: float
    end_sec: float
    x_expr: str
    y_expr: str
    clip_index: int = -1


def _safe_window(begin: float, dur: float, clip_end: float) -> Optional[Tuple[float, float]]:
    b = round(max(0.0, begin), 3)
    e = round(min(clip_end, b + max(0.35, dur)), 3)
    if e <= b + 0.25:
        return None
    return b, e


def _render_kill_counter_png(template: Template, count: int, out_path: str) -> str:
    _require_pil()
    unit = min(template.width, template.height)
    font_sm = load_font(find_font(True), max(16, int(round(unit * 0.022))))
    font_lg = load_font(find_font(True), max(28, int(round(unit * 0.046))))
    accent = _hex_to_rgb(template.badge.accent_color)
    label = "KILLS"
    num = "×%d" % max(1, count)

    probe = ImageDraw.Draw(Image.new("RGBA", (8, 8)))
    b_lbl = probe.textbbox((0, 0), label, font=font_sm)
    b_num = probe.textbbox((0, 0), num, font=font_lg)
    w_lbl, h_lbl = b_lbl[2] - b_lbl[0], b_lbl[3] - b_lbl[1]
    w_num, h_num = b_num[2] - b_num[0], b_num[3] - b_num[1]

    pad_x = max(18, int(round(unit * 0.024)))
    pad_y = max(10, int(round(unit * 0.014)))
    gap = max(12, int(round(unit * 0.014)))
    pw = pad_x * 2 + w_lbl + gap + w_num
    ph = pad_y * 2 + max(h_lbl, h_num)

    img = Image.new("RGBA", (pw, ph), (0, 0, 0, 0))
    draw = ImageDraw.Draw(img)
    draw.rounded_rectangle(
        (0, 0, pw - 1, ph - 1),
        radius=max(8, ph // 4),
        fill=(10, 14, 24, 215),
        outline=accent + (235,),
        width=2,
    )
    draw.text((pad_x, (ph - h_lbl) // 2 - b_lbl[1]), label, font=font_sm, fill=(210, 222, 240, 235))
    draw.text((pad_x + w_lbl + gap, (ph - h_num) // 2 - b_num[1]), num, font=font_lg, fill=accent + (255,))
    os.makedirs(os.path.dirname(out_path) or ".", exist_ok=True)
    img.save(out_path, "PNG")
    return out_path


def _render_crosshair_png(template: Template, out_path: str) -> str:
    _require_pil()
    unit = min(template.width, template.height)
    size = max(120, int(round(unit * 0.16)))
    size += size % 2
    accent = _hex_to_rgb(template.badge.accent_color)
    img = Image.new("RGBA", (size, size), (0, 0, 0, 0))
    glow = Image.new("RGBA", (size, size), (0, 0, 0, 0))
    c = size // 2
    r_outer = int(size * 0.36)
    r_inner = int(size * 0.16)
    tick = max(10, int(size * 0.12))

    gd = ImageDraw.Draw(glow)
    gd.ellipse((c - r_outer, c - r_outer, c + r_outer, c + r_outer), outline=accent + (180,), width=6)
    if ImageFilter is not None:
        glow = glow.filter(ImageFilter.GaussianBlur(radius=4))
    img.alpha_composite(glow)

    d = ImageDraw.Draw(img)
    d.ellipse((c - r_outer, c - r_outer, c + r_outer, c + r_outer), outline=accent + (235,), width=3)
    d.ellipse((c - r_inner, c - r_inner, c + r_inner, c + r_inner), outline=(255, 255, 255, 220), width=2)
    for dx, dy in ((1, 0), (-1, 0), (0, 1), (0, -1)):
        x0 = c + dx * (r_inner + 4)
        y0 = c + dy * (r_inner + 4)
        x1 = c + dx * (r_outer + tick)
        y1 = c + dy * (r_outer + tick)
        d.line((x0, y0, x1, y1), fill=accent + (245,), width=3)
    d.ellipse((c - 3, c - 3, c + 3, c + 3), fill=(255, 255, 255, 255))
    os.makedirs(os.path.dirname(out_path) or ".", exist_ok=True)
    img.save(out_path, "PNG")
    return out_path


def _render_distance_callout_png(template: Template, text: str, out_path: str) -> str:
    _require_pil()
    unit = min(template.width, template.height)
    font = load_font(find_font(True), max(20, int(round(unit * 0.028))))
    accent = _hex_to_rgb(template.badge.accent_color)
    clean = " ".join(str(text or "精准狙杀").split())[:28]

    probe = ImageDraw.Draw(Image.new("RGBA", (8, 8)))
    bb = probe.textbbox((0, 0), clean, font=font)
    tw, th = bb[2] - bb[0], bb[3] - bb[1]
    pad_x = max(18, int(round(unit * 0.024)))
    pad_y = max(10, int(round(unit * 0.014)))
    pw, ph = tw + pad_x * 2 + 12, th + pad_y * 2

    img = Image.new("RGBA", (pw, ph), (0, 0, 0, 0))
    d = ImageDraw.Draw(img)
    d.rounded_rectangle(
        (0, 0, pw - 1, ph - 1),
        radius=max(6, ph // 5),
        fill=(8, 13, 24, 215),
        outline=accent + (220,),
        width=2,
    )
    d.rectangle((6, 6, 11, ph - 7), fill=accent + (255,))
    d.text((pad_x + 8, (ph - th) // 2 - bb[1]), clean, font=font, fill=(248, 250, 252, 255))
    os.makedirs(os.path.dirname(out_path) or ".", exist_ok=True)
    img.save(out_path, "PNG")
    return out_path


def _render_chapter_card_png(template: Template, index_num: int, total_num: int,
                             title: str, out_path: str) -> str:
    _require_pil()
    unit = min(template.width, template.height)
    font_idx = load_font(find_font(True), max(18, int(round(unit * 0.024))))
    font_title = load_font(find_font(True), max(22, int(round(unit * 0.030))))
    accent = _hex_to_rgb(template.badge.accent_color)
    idx_txt = "%02d / %02d" % (index_num, max(1, total_num))
    title_txt = " ".join(str(title or "高光时刻").split())[:20]

    probe = ImageDraw.Draw(Image.new("RGBA", (8, 8)))
    b1 = probe.textbbox((0, 0), idx_txt, font=font_idx)
    b2 = probe.textbbox((0, 0), title_txt, font=font_title)
    w1, h1 = b1[2] - b1[0], b1[3] - b1[1]
    w2, h2 = b2[2] - b2[0], b2[3] - b2[1]

    pad_x = max(18, int(round(unit * 0.022)))
    pad_y = max(10, int(round(unit * 0.013)))
    sep_gap = max(14, int(round(unit * 0.016)))
    pw = pad_x * 2 + w1 + sep_gap * 2 + 2 + w2
    ph = pad_y * 2 + max(h1, h2)

    img = Image.new("RGBA", (pw, ph), (0, 0, 0, 0))
    d = ImageDraw.Draw(img)
    d.rounded_rectangle(
        (0, 0, pw - 1, ph - 1),
        radius=max(6, ph // 5),
        fill=(9, 13, 22, 210),
        outline=(255, 255, 255, 65),
        width=1,
    )
    d.rectangle((0, ph - 4, pw, ph), fill=accent + (245,))
    d.text((pad_x, (ph - h1) // 2 - b1[1]), idx_txt, font=font_idx, fill=accent + (255,))
    sep_x = pad_x + w1 + sep_gap
    d.line((sep_x, pad_y, sep_x, ph - pad_y), fill=(255, 255, 255, 95), width=2)
    d.text((sep_x + sep_gap, (ph - h2) // 2 - b2[1]), title_txt, font=font_title, fill=(250, 252, 255, 255))
    os.makedirs(os.path.dirname(out_path) or ".", exist_ok=True)
    img.save(out_path, "PNG")
    return out_path


def _anchor_y(template: Template, zone: str) -> str:
    if template.layout.mode == "blur_pad":
        _fx0, fy0, _fx1, fy1 = _fg_band_rect(template)
        if zone == "top":
            return str(max(24, fy0 + 28))
        if zone == "center":
            return str((fy0 + fy1) // 2) + "-h/2"
        return "%d-h" % max(24, fy1 - 28)
    if zone == "top":
        return "56"
    if zone == "center":
        return "(H-h)/2"
    return "H-h-96"


def _extract_event_offset(ev: Mapping[str, Any]) -> Optional[float]:
    """Read event relative time from production ``offset`` or legacy/script ``sec``."""
    for key in ("offset", "sec"):
        val = ev.get(key)
        if val is not None:
            try:
                return float(val)
            except (TypeError, ValueError):
                continue
    return None


def _extract_event_desc(ev: Mapping[str, Any]) -> str:
    """Read human description from ``desc`` or production ``detail``."""
    for key in ("desc", "detail"):
        val = ev.get(key)
        if val is not None:
            s = str(val).strip()
            if s:
                return s
    return ""


def map_source_offset_to_output(
    src_off: float,
    phases: Optional[Sequence[Any]],
) -> Optional[float]:
    """Map a source-clip timestamp onto the Montage speed-ramped/trimmed output clip axis.

    When ``phases`` is ``None`` or empty (StandardSegmenter), returns ``src_off`` unchanged.
    """
    if not phases:
        return float(src_off)
    out_cursor = 0.0
    for ph in phases:
        s0 = float(getattr(ph, "src_start", 0.0))
        s1 = float(getattr(ph, "src_end", 0.0))
        speed = max(0.05, float(getattr(ph, "speed", 1.0)))
        hit_stop = max(0.0, float(getattr(ph, "hit_stop_sec", 0.0)))
        out_dur = float(getattr(ph, "out_duration", max(0.0, (s1 - s0) / speed + hit_stop)))
        if s0 - 0.15 <= src_off <= s1 + 0.15:
            clamped = max(s0, min(s1, src_off))
            rel = hit_stop + (clamped - s0) / speed
            return round(out_cursor + min(out_dur, max(0.0, rel)), 3)
        out_cursor += out_dur
    return None


@EVENT_PLUGINS.register("kill_counter")
def _build_kill_counter_overlays(
    template: Template,
    params: Mapping[str, Any],
    clip_windows: Sequence[Tuple[int, float, float]],
    clip_labels: Sequence[str],
    clip_label_cns: Optional[Sequence[Optional[str]]],
    clip_events: Optional[Sequence[Sequence[Any]]],
    asset_dir: str,
    clip_phases: Optional[Mapping[int, Sequence[Any]]] = None,
) -> List[EventOverlayItem]:
    dur = float(params.get("duration_sec", 1.8) or 1.8)
    items: List[EventOverlayItem] = []
    running = 0
    for idx, (ci, c_begin, c_end) in enumerate(clip_windows):
        evs = clip_events[ci] if (clip_events is not None and 0 <= ci < len(clip_events)) else ()
        phases = clip_phases.get(ci) if clip_phases else None
        kill_evs = [
            e for e in (evs or ())
            if isinstance(e, Mapping) and "kill" in str(e.get("type") or "").lower()
        ]
        mapped_starts: List[float] = []
        for kev in kill_evs[:5]:
            raw_off = _extract_event_offset(kev)
            if raw_off is None:
                continue
            mapped = map_source_offset_to_output(raw_off, phases)
            if mapped is None:
                continue
            t_start = c_begin + max(0.0, mapped)
            if t_start < c_end - 0.25:
                mapped_starts.append(round(t_start, 3))
        mapped_starts.sort()

        # If kill events existed in source but were trimmed or lacked timestamps, emit 1 fallback badge for the clip
        if not mapped_starts:
            win = _safe_window(c_begin + 0.35, dur, c_end)
            if win:
                running += 1
                png = _render_kill_counter_png(
                    template, running,
                    os.path.join(asset_dir, "ev-kill-%02d.png" % (idx + 1)),
                )
                items.append(EventOverlayItem(
                    plugin="kill_counter", png_path=png, begin_sec=win[0], end_sec=win[1],
                    x_expr="W-w-44", y_expr=_anchor_y(template, "top"), clip_index=ci,
                ))
            continue

        # Ensure multi-kill badges in the same clip NEVER overlap in time
        clip_wins: List[Tuple[float, float]] = []
        for k_i, t_start in enumerate(mapped_starts):
            next_start = mapped_starts[k_i + 1] if k_i + 1 < len(mapped_starts) else c_end
            # Separate simultaneous kills by at least 0.45s so each increment is readable
            if clip_wins and t_start < clip_wins[-1][0] + 0.45:
                t_start = round(clip_wins[-1][0] + 0.45, 3)
            max_end = min(c_end, next_start if next_start > t_start + 0.35 else c_end)
            win = _safe_window(t_start, dur, max_end)
            if not win:
                continue
            if clip_wins and clip_wins[-1][1] > win[0]:
                prev_b = clip_wins[-1][0]
                if win[0] > prev_b + 0.25:
                    clip_wins[-1] = (prev_b, win[0])
                else:
                    continue
            clip_wins.append(win)

        for k_i, win in enumerate(clip_wins):
            running += 1
            png = _render_kill_counter_png(
                template, running,
                os.path.join(asset_dir, "ev-kill-%02d-%02d.png" % (idx + 1, k_i + 1)),
            )
            items.append(EventOverlayItem(
                plugin="kill_counter", png_path=png, begin_sec=win[0], end_sec=win[1],
                x_expr="W-w-44", y_expr=_anchor_y(template, "top"), clip_index=ci,
            ))
    return items


@EVENT_PLUGINS.register("crosshair")
def _build_crosshair_overlays(
    template: Template,
    params: Mapping[str, Any],
    clip_windows: Sequence[Tuple[int, float, float]],
    clip_labels: Sequence[str],
    clip_label_cns: Optional[Sequence[Optional[str]]],
    clip_events: Optional[Sequence[Sequence[Any]]],
    asset_dir: str,
    clip_phases: Optional[Mapping[int, Sequence[Any]]] = None,
) -> List[EventOverlayItem]:
    dur = float(params.get("duration_sec", 1.15) or 1.15)
    png = _render_crosshair_png(template, os.path.join(asset_dir, "ev-crosshair.png"))
    items: List[EventOverlayItem] = []
    for ci, c_begin, c_end in clip_windows:
        mid = c_begin + min(max(0.4, (c_end - c_begin) * 0.35), max(0.4, c_end - c_begin - dur))
        win = _safe_window(mid, dur, c_end)
        if not win:
            continue
        items.append(EventOverlayItem(
            plugin="crosshair", png_path=png, begin_sec=win[0], end_sec=win[1],
            x_expr="(W-w)/2", y_expr=_anchor_y(template, "center"), clip_index=ci,
        ))
    return items


@EVENT_PLUGINS.register("distance_callout")
def _build_distance_callout_overlays(
    template: Template,
    params: Mapping[str, Any],
    clip_windows: Sequence[Tuple[int, float, float]],
    clip_labels: Sequence[str],
    clip_label_cns: Optional[Sequence[Optional[str]]],
    clip_events: Optional[Sequence[Sequence[Any]]],
    asset_dir: str,
    clip_phases: Optional[Mapping[int, Sequence[Any]]] = None,
) -> List[EventOverlayItem]:
    dur = float(params.get("duration_sec", 2.0) or 2.0)
    prefix = str(params.get("prefix") or "远程锁定").strip()
    items: List[EventOverlayItem] = []
    for idx, (ci, c_begin, c_end) in enumerate(clip_windows):
        evs = clip_events[ci] if (clip_events is not None and 0 <= ci < len(clip_events)) else ()
        phases = clip_phases.get(ci) if clip_phases else None
        desc = ""
        ev_off: Optional[float] = None
        for e in (evs or ()):
            if not isinstance(e, Mapping):
                continue
            d = _extract_event_desc(e)
            if d:
                desc = d
                raw_off = _extract_event_offset(e)
                if raw_off is not None:
                    ev_off = map_source_offset_to_output(raw_off, phases)
                break
        if not desc:
            raw_lbl = clip_labels[ci] if (0 <= ci < len(clip_labels)) else ""
            lcn = clip_label_cns[ci] if (clip_label_cns and 0 <= ci < len(clip_label_cns)) else ""
            desc = "%s · %s" % (prefix, lcn or clip_label_cn(raw_lbl))
        clip_len = max(0.0, c_end - c_begin)
        if ev_off is None or ev_off < 0.0 or ev_off > max(0.0, clip_len - 0.5):
            ev_off = min(0.45, max(0.0, clip_len * 0.2))
        win = _safe_window(c_begin + ev_off, dur, c_end)
        if not win:
            continue
        png = _render_distance_callout_png(
            template, desc, os.path.join(asset_dir, "ev-dist-%02d.png" % (idx + 1)),
        )
        items.append(EventOverlayItem(
            plugin="distance_callout", png_path=png, begin_sec=win[0], end_sec=win[1],
            x_expr="48", y_expr=_anchor_y(template, "bottom"), clip_index=ci,
        ))
    return items


@EVENT_PLUGINS.register("chapter_card")
def _build_chapter_card_overlays(
    template: Template,
    params: Mapping[str, Any],
    clip_windows: Sequence[Tuple[int, float, float]],
    clip_labels: Sequence[str],
    clip_label_cns: Optional[Sequence[Optional[str]]],
    clip_events: Optional[Sequence[Sequence[Any]]],
    asset_dir: str,
    clip_phases: Optional[Mapping[int, Sequence[Any]]] = None,
) -> List[EventOverlayItem]:
    dur = float(params.get("duration_sec", 1.8) or 1.8)
    total_clips = len(clip_windows)
    items: List[EventOverlayItem] = []
    for idx, (ci, c_begin, c_end) in enumerate(clip_windows):
        win = _safe_window(c_begin + 0.15, dur, c_end)
        if not win:
            continue
        lcn = ""
        if clip_label_cns and 0 <= ci < len(clip_label_cns):
            lcn = str(clip_label_cns[ci] or "").strip()
        if not lcn and 0 <= ci < len(clip_labels):
            lcn = clip_label_cn(clip_labels[ci])
        png = _render_chapter_card_png(
            template, idx + 1, total_clips, lcn or "高光时刻",
            os.path.join(asset_dir, "ev-chap-%02d.png" % (idx + 1)),
        )
        items.append(EventOverlayItem(
            plugin="chapter_card", png_path=png, begin_sec=win[0], end_sec=win[1],
            x_expr="(W-w)/2", y_expr=_anchor_y(template, "top"), clip_index=ci,
        ))
    return items


def prepare_event_overlays(
    template: Template,
    clip_windows: Sequence[Tuple[int, float, float]],
    clip_labels: Sequence[str],
    asset_dir: str,
    *,
    clip_label_cns: Optional[Sequence[Optional[str]]] = None,
    clip_events: Optional[Sequence[Sequence[Any]]] = None,
    clip_phases: Optional[Mapping[int, Sequence[Any]]] = None,
) -> List[EventOverlayItem]:
    """Render all configured short-window event plugin overlays for ``template``."""
    if not template.events or not clip_windows:
        return []
    os.makedirs(asset_dir, exist_ok=True)
    out: List[EventOverlayItem] = []
    for ev_spec in template.events:
        if not isinstance(ev_spec, EventPlugin) or not ev_spec.plugin:
            continue
        if ev_spec.plugin not in EVENT_PLUGINS.names():
            continue
        builder = EVENT_PLUGINS.resolve(ev_spec.plugin)
        out.extend(builder(
            template,
            ev_spec.params or {},
            clip_windows,
            clip_labels,
            clip_label_cns,
            clip_events,
            asset_dir,
            clip_phases,
        ))
    return out


def append_event_overlays(
    template: Template,
    registry: InputRegistry,
    parts: List[str],
    vcur: str,
    event_overlays: Optional[Sequence[EventOverlayItem]],
) -> str:
    """Attach bounded short-window event overlays to the FFmpeg filtergraph.

    Uses ``-loop 1 -framerate <fps> -t <window_dur> -i <png>`` + ``setpts=PTS+<begin>/TB``
    so each overlay input is decoded ONLY for its short active duration.
    """
    if not event_overlays:
        return vcur
    fps = template.fps
    for i, item in enumerate(event_overlays):
        if not item.png_path:
            continue
        dur = round(float(item.end_sec) - float(item.begin_sec), 3)
        if dur <= 0.15:
            continue
        fade_d = round(min(0.20, dur / 3.5), 3)
        fade_out_st = round(max(0.0, dur - fade_d), 3)
        ev_in = registry.add_looped_still(item.png_path, dur, fps)
        ev_lbl = "ev%d" % i
        parts.append(
            "[%d:v]format=rgba,fade=t=in:st=0:d=%.3f:alpha=1,"
            "fade=t=out:st=%.3f:d=%.3f:alpha=1,setpts=PTS+%.3f/TB[%s]"
            % (ev_in, fade_d, fade_out_st, fade_d, item.begin_sec, ev_lbl)
        )
        nxt = "vev%d" % i
        parts.append(
            "[%s][%s]overlay=x=%s:y=%s:enable='gte(t\\,%.3f)*lt(t\\,%.3f)':eof_action=pass:format=auto[%s]"
            % (vcur, ev_lbl, item.x_expr, item.y_expr, item.begin_sec, item.end_sec, nxt)
        )
        vcur = nxt
    return vcur

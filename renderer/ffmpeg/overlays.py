"""Shared overlay filter builders (cinema bars, headline/frame, badges, callouts, progress bar, watermark)."""

from __future__ import annotations

from typing import Any, List, Optional, Sequence, Tuple

from compositor_assets import _fg_band_rect
from ffmpeg.events import append_event_overlays
from ffmpeg.graph import GraphicAndAudioInputs, InputRegistry
from templates import Template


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


def callout_overlay_xy(template: Template, begin: float) -> Tuple[str, str]:
    """FFmpeg overlay ``x``/``y`` with smooth cubic ease-out slide-in for lower-third callouts."""
    pos = template.callout.position
    if template.layout.mode == "blur_pad":
        _fx0, fy0, _fx1, fy1 = _fg_band_rect(template)
        base_bottom_y = "%d-h" % max(24, fy1 - 24)
        base_top_y = "%d" % max(24, fy0 + 24)
    elif template.editing.cinema_bars > 0:
        bar_h = max(4, int(round(template.height * float(template.editing.cinema_bars))) // 2 * 2)
        base_bottom_y = "H-h-%d" % (bar_h + 24)
        base_top_y = "%d" % (bar_h + 24)
    else:
        base_bottom_y = "H-h-180"
        base_top_y = "48"

    if pos == "top_center":
        x_expr = "(W-w)/2"
        base_y = base_top_y
        sign = "-"
    elif pos == "bottom_left":
        x_expr = "56"
        base_y = base_bottom_y
        sign = "+"
    else:  # bottom_center
        x_expr = "(W-w)/2"
        base_y = base_bottom_y
        sign = "+"
    ease = "pow(max(0\\,1-(t-%.3f)/0.280)\\,3)" % begin
    y_expr = "'(%s)%s28*%s'" % (base_y, sign, ease)
    return x_expr, y_expr


def append_callout_overlays(
    template: Template,
    cmd: List[str],
    parts: List[str],
    vcur: str,
    idx: int,
    clip_windows: Sequence[Tuple[int, float, float]],
    callout_pngs: Optional[Sequence[Optional[str]]],
) -> Tuple[str, int, List[Tuple[int, float, float]]]:
    """Attach per-clip lower-third callout PNG overlays with slide-in & alpha fade."""
    if not callout_pngs:
        return vcur, idx, []
    fps = template.fps
    delay = float(template.callout.delay_sec)
    dur_limit = float(template.callout.duration_sec)
    windows: List[Tuple[int, float, float]] = []
    for clip_index, clip_begin, clip_end in clip_windows:
        if clip_index < 0 or clip_index >= len(callout_pngs):
            continue
        png = callout_pngs[clip_index]
        if not png:
            continue
        c_begin = round(clip_begin + delay, 3)
        c_end = round(min(clip_end, c_begin + dur_limit), 3)
        if c_end <= c_begin + 0.15:
            continue
        c_dur = round(c_end - c_begin, 3)
        fade_d = round(min(0.25, c_dur / 3.0), 3)
        fade_out_st = round(max(0.0, c_dur - fade_d), 3)
        cmd.extend(["-loop", "1", "-framerate", str(fps), "-t", "%.3f" % c_dur, "-i", png])
        co_in = idx
        idx += 1
        co_lbl = "co%d" % clip_index
        parts.append(
            "[%d:v]format=rgba,fade=t=in:st=0:d=%.3f:alpha=1,"
            "fade=t=out:st=%.3f:d=%.3f:alpha=1,setpts=PTS+%.3f/TB[%s]"
            % (co_in, fade_d, fade_out_st, fade_d, c_begin, co_lbl)
        )
        xexpr, yexpr = callout_overlay_xy(template, c_begin)
        nxt = "vco%d" % clip_index
        parts.append(
            "[%s][%s]overlay=x=%s:y=%s:enable='gte(t\\,%.3f)*lt(t\\,%.3f)':eof_action=pass:format=auto[%s]"
            % (vcur, co_lbl, xexpr, yexpr, c_begin, c_end, nxt)
        )
        vcur = nxt
        windows.append((clip_index, c_begin, c_end))
    return vcur, idx, windows


def append_common_overlays(
    template: Template,
    registry: InputRegistry,
    parts: List[str],
    vcur: str,
    inputs: GraphicAndAudioInputs,
    *,
    total: float,
    body_range: Tuple[float, float],
    badge_win_list: Sequence[Tuple[int, float, float]],
    callout_clip_windows: Sequence[Tuple[int, float, float]],
    callout_pngs: Optional[Sequence[Optional[str]]],
    event_overlays: Optional[Sequence[Any]] = None,
    enable_cinema_bars: bool = False,
    progress_bar_height: int = 5,
    progress_bar_fit_full_timeline: bool = False,
) -> Tuple[str, List[Tuple[int, float, float]]]:
    """Apply the shared overlay stack shared by StandardSegmenter and MontageSegmenter.

    Order: cinema bars -> headline/fg_frame -> badges -> callouts -> progress bar -> watermark -> TV-range yuv420p.
    """
    w, h, fps = template.width, template.height, template.fps
    body_begin, body_end = body_range

    if enable_cinema_bars and template.editing.cinema_bars > 0:
        bar_h = max(4, int(round(h * float(template.editing.cinema_bars))) // 2 * 2)
        en = "gte(t\\,%.3f)*lt(t\\,%.3f)" % (body_begin, body_end)
        parts.append(
            "[%s]drawbox=x=0:y=0:w=%d:h=%d:color=black:t=fill:enable='%s',"
            "drawbox=x=0:y=%d:w=%d:h=%d:color=black:t=fill:enable='%s'[vcb]"
            % (vcur, w, bar_h, en, h - bar_h, w, bar_h, en)
        )
        vcur = "vcb"

    if inputs.headline_input is not None:
        parts.append(
            "[%s][%d:v]overlay=x=0:y=0:enable='gte(t\\,%.3f)*lt(t\\,%.3f)':format=auto[vhl]"
            % (vcur, inputs.headline_input, body_begin, body_end)
        )
        vcur = "vhl"
    elif inputs.fg_frame_input is not None:
        parts.append(
            "[%s][%d:v]overlay=x=0:y=0:enable='gte(t\\,%.3f)*lt(t\\,%.3f)':format=auto[vfr]"
            % (vcur, inputs.fg_frame_input, body_begin, body_end)
        )
        vcur = "vfr"

    if template.badge.enabled:
        for clip_index, begin, end in badge_win_list:
            xexpr, yexpr = badge_overlay_xy(template, begin)
            nxt = "vb%d" % clip_index
            parts.append(
                "[%s][%d:v]overlay=x=%s:y=%s:enable='gte(t\\,%.3f)*lt(t\\,%.3f)':format=auto[%s]"
                % (vcur, inputs.badge_inputs[clip_index], xexpr, yexpr, begin, end, nxt)
            )
            vcur = nxt

    vcur, registry.next_index, co_windows = append_callout_overlays(
        template, registry.cmd, parts, vcur, registry.next_index,
        callout_clip_windows, callout_pngs,
    )

    if event_overlays:
        vcur = append_event_overlays(template, registry, parts, vcur, event_overlays)

    if template.effects.progress_bar:
        pb_hex = (template.effects.progress_bar_color or template.badge.accent_color).lstrip("#")
        bar_h = progress_bar_height
        if template.layout.mode == "blur_pad":
            _fx0, _fy0, _fx1, fy1 = _fg_band_rect(template)
            bar_y = min(h - bar_h, fy1)
            pb_dur = max(0.1, body_end - body_begin)
            parts.append("color=c=0x%s:s=%dx%d:r=%d:d=%.3f[pbar]" % (pb_hex, w, bar_h, fps, total))
            parts.append(
                "[%s][pbar]overlay=x='-W*(1-min(1\\,max(0\\,t-%.3f)/%.3f))':y=%d:"
                "enable='gte(t\\,%.3f)*lt(t\\,%.3f)':shortest=1[vpb]"
                % (vcur, body_begin, pb_dur, bar_y, body_begin, body_end)
            )
        elif progress_bar_fit_full_timeline:
            bar_y = h - bar_h
            parts.append("color=c=0x%s:s=%dx%d:r=%d:d=%.3f[pbar]" % (pb_hex, w, bar_h, fps, total))
            parts.append(
                "[%s][pbar]overlay=x='-W*(1-min(1\\,t/%.3f))':y=%d:shortest=1[vpb]"
                % (vcur, max(0.1, total), bar_y)
            )
        else:
            if enable_cinema_bars and template.editing.cinema_bars > 0:
                bar_y = h - max(4, int(round(h * float(template.editing.cinema_bars))) // 2 * 2) - bar_h
            else:
                bar_y = h - bar_h
            pb_dur = max(0.1, body_end - body_begin)
            parts.append("color=c=0x%s:s=%dx%d:r=%d:d=%.3f[pbar]" % (pb_hex, w, bar_h, fps, total))
            parts.append(
                "[%s][pbar]overlay=x='-W*(1-min(1\\,max(0\\,t-%.3f)/%.3f))':y=%d:"
                "enable='gte(t\\,%.3f)*lt(t\\,%.3f)':shortest=1[vpb]"
                % (vcur, body_begin, pb_dur, bar_y, body_begin, body_end)
            )
        vcur = "vpb"

    if inputs.watermark_input is not None:
        wx, wy = watermark_overlay_xy(template)
        parts.append("[%s][%d:v]overlay=x=%s:y=%s:format=auto[vwm]"
                     % (vcur, inputs.watermark_input, wx, wy))
        vcur = "vwm"

    # Normalise to limited-range yuv420p even when a master clip is full-range
    # (wf-recorder writes yuvj420p; format=yuv420p alone would keep pc range).
    parts.append("[%s]scale=out_range=tv,format=yuv420p[vout]" % vcur)
    return "vout", co_windows

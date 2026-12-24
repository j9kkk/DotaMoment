"""Template compositor: Pillow prerender + FFmpeg ``filter_complex``.

This module orchestrates :mod:`compositor_assets`, :mod:`compositor_cards`, and
:mod:`compositor_filters`, while re-exporting all historical symbols so callers
and tests remain 100% backward compatible.
"""

from __future__ import annotations

import logging
import os
import shutil
import subprocess
import tempfile
from concurrent.futures import ThreadPoolExecutor
from typing import Any, Dict, List, Mapping, Optional, Sequence, Tuple

import audio_beats
import montage
from heroes import clip_label_cn, find_hero_portrait, hero_display_name
from templates import (
    Template, build_text_context, default_templates_dir, format_template_text,
)

from compositor_assets import (  # noqa: F401 - re-exported for callers/tests
    BADGE_PLATE_COLOR, BADGE_TEXT_COLOR, BGM_EXTENSIONS, BOLD_FONT_CANDIDATES,
    CARD_BOTTOM_COLOR, CARD_SUBTITLE_COLOR, CARD_TITLE_COLOR, CARD_TOP_COLOR,
    Image, ImageDraw, ImageFilter, ImageFont,
    QUALITY_HIGH, QUALITY_MODES, QUALITY_SOCIAL, REGULAR_FONT_CANDIDATES,
    _BGM_ID_RE, _draw_esports_bezel, _draw_glow_text, _face_index,
    _ffmpeg_threads_args, _fg_band_rect, _hex_to_rgb, _load_hero_portrait,
    _paste_portrait_badge, _render_styled_badge_png, _require_pil,
    _resample_lanczos, _resolve_templates_root, _rounded_mask,
    card_context, find_font, format_text, load_font, prepare_assets,
    quality_encode_args, render_badge_png, render_fg_frame_png,
    render_watermark_png, resolve_bgm_path, resolve_watermark_text, wrap_text,
)
from compositor_cards import (  # noqa: F401 - re-exported for callers/tests
    _gradient_canvas, _render_esports_card_png, _render_viral_headline_png,
    render_card_png, render_headline_png,
)
from compositor_filters import (  # noqa: F401 - re-exported for callers/tests
    ComposePlan, MontagePlan, Segment,
    _atempo_chain, _audio_chain, _clip_fx_filters, _color_grade_filters,
    _impact_shake_filters, _phase_audio_chain, _phase_video_chain,
    _video_chain, badge_overlay_xy, badge_windows, body_window,
    build_compose_plan, build_timeline, overlay_xy, watermark_overlay_xy,
)

log = logging.getLogger("compositor")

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

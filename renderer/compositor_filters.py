"""Pure FFmpeg timeline & filtergraph builders for standard and montage composition."""

from __future__ import annotations

from dataclasses import dataclass, field
from typing import List, Optional, Sequence, Tuple

import montage
from compositor_assets import (
    QUALITY_SOCIAL, _fg_band_rect, quality_encode_args,
)
from templates import Template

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



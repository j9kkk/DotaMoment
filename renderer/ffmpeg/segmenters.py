"""Strategy-pattern segmenters: StandardSegmenter (editing.mode=='none') and MontageSegmenter."""

from __future__ import annotations

import os
import shutil
import tempfile
from typing import Any, Callable, Dict, List, Optional, Sequence, Tuple, Union

import audio_beats
import montage
from catalog_loader import is_high_impact_scene
from compositor_assets import _fg_band_rect, _resolve_templates_root, quality_encode_args
from ffmpeg.audio import _audio_chain, _phase_audio_chain, append_bgm_and_sfx_filters
from ffmpeg.encode import finalize_ffmpeg_cmd
from ffmpeg.graph import (
    ComposePlan,
    InputRegistry,
    MontagePlan,
    Segment,
    _pick_best_clip_index,
    badge_windows,
    body_window,
    build_timeline,
    clamp_poster_sec,
)
from ffmpeg.overlays import append_common_overlays
from templates import Template


def _clip_eligible_for_hit_stop(
    label: str,
    clip_type: str = "",
    clip_score: float = 0.0,
) -> bool:
    if float(clip_score or 0.0) >= 50.0:
        return True
    return is_high_impact_scene(clip_type=clip_type, label=label)


# --------------------------------------------------------------------------- #
# Visual FX chains shared across StandardSegmenter & MontageSegmenter
# --------------------------------------------------------------------------- #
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
    if color_grade == "natural_pro":
        return [
            "eq=contrast=1.04:saturation=1.06:brightness=0.00",
            "unsharp=5:5:0.25:5:5:0.0",
        ]
    return []


def _ensure_cube_extension(path: str) -> str:
    """Ensure a LUT file path ends with ``.cube`` so FFmpeg ``lut3d`` detects its format.

    ``AssetCache`` stores files by extensionless SHA-256 hash; creating a sibling
    ``<sha>.cube`` symlink (or atomic copy fallback) makes remote cache hits work
    transparently with FFmpeg without duplicating disk usage.
    """
    if path.lower().endswith(".cube"):
        return path
    cube_path = path + ".cube"
    if os.path.isfile(cube_path) and os.path.getsize(cube_path) > 0:
        return cube_path
    parent = os.path.dirname(path) or "."
    try:
        fd, tmp_link = tempfile.mkstemp(prefix=".lut-", suffix=".tmp", dir=parent)
        os.close(fd)
        os.unlink(tmp_link)
        try:
            os.symlink(os.path.basename(path), tmp_link)
        except OSError:
            shutil.copy2(path, tmp_link)
        os.replace(tmp_link, cube_path)
        return cube_path
    except OSError:
        return path


def _resolve_lut_path(template: Template) -> Optional[str]:
    """Resolve ``template.effects.lut_file`` via ``AssetCache`` first, then templates root."""
    raw = str(getattr(template.effects, "lut_file", "") or "").strip()
    if not raw:
        return None
    cached = template.resolve_asset(raw)
    if cached and os.path.isfile(cached):
        return _ensure_cube_extension(cached)
    norm = raw.replace("\\", "/").lstrip("/")
    if not norm.startswith("_assets/"):
        cached_shared = template.resolve_asset("_assets/luts/" + norm)
        if cached_shared and os.path.isfile(cached_shared):
            return _ensure_cube_extension(cached_shared)
    roots: List[str] = []
    if template.directory:
        roots.append(template.directory)
    troot = _resolve_templates_root(template)
    if troot:
        roots.append(os.path.join(troot, "_assets", "luts"))
        roots.append(troot)
    for base in roots:
        cand = os.path.join(base, norm)
        if os.path.isfile(cand):
            return _ensure_cube_extension(cand)
    return None


def _lut3d_filter(template: Template) -> Optional[str]:
    lut_path = _resolve_lut_path(template)
    if not lut_path:
        return None
    escaped = lut_path.replace("\\", "/").replace(":", "\\:").replace("'", "\\'")
    return "lut3d=file='%s':interp=nearest" % escaped


def _sequence_clip_order(
    n_clips: int,
    sequencing: str,
    clip_scores: Optional[Sequence[float]],
) -> List[int]:
    """Return clip playback index order honoring ``template.editing.sequencing``."""
    order = list(range(n_clips))
    mode = str(sequencing or "chronological").strip().lower()
    if n_clips <= 1 or mode == "chronological":
        return order
    scores = [
        float(clip_scores[i]) if (clip_scores is not None and i < len(clip_scores)) else 0.0
        for i in range(n_clips)
    ]
    if mode == "score_desc":
        return sorted(order, key=lambda i: (-scores[i], i))
    if mode == "climax_first":
        best = max(order, key=lambda i: (scores[i], -i))
        return [best] + [i for i in order if i != best]
    return order


def _clip_fx_filters(template: Template) -> List[str]:
    """Return per-clip visual FX filters inspired by viral Dota/Phonk edits."""
    fx = template.effects
    chain: List[str] = list(_color_grade_filters(fx.color_grade))
    lut_flt = _lut3d_filter(template)
    if lut_flt:
        chain.append(lut_flt)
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
        if seg.kind == "clip":
            normalise = (
                "scale=%d:%d:force_original_aspect_ratio=decrease,"
                "pad=%d:%d:(ow-iw)/2:(oh-ih)/2:color=black" % (w, h, w, h)
            )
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
    pts_expr = "(PTS-STARTPTS)/%.4f" % speed if abs(speed - 1.0) >= 0.01 else "PTS-STARTPTS"

    def _apply_fx_to_fg(in_lbl: str, dst_lbl: str) -> None:
        cur = in_lbl
        steps: List[str] = []
        steps.extend(_color_grade_filters(fx.color_grade))
        lut_flt = _lut3d_filter(template)
        if lut_flt:
            steps.append(lut_flt)
        if fx.vignette > 0:
            denom = max(2.2, 5.5 - 3.0 * float(fx.vignette))
            steps.append("vignette=angle=PI/%.2f" % denom)

        want_zoom = abs(phase.zoom_start - 1.0) > 0.005 or abs(phase.zoom_end - 1.0) > 0.005
        want_shake = phase.impact_hit and ed.climax_shake
        want_micro = bool(phase.micro_hit_offsets)
        if want_zoom or want_shake or want_micro:
            z0 = max(1.0, float(phase.zoom_start))
            z1 = max(1.0, float(phase.zoom_end))
            if want_shake and z0 < 1.06:
                z0 = 1.06
            if want_shake and z1 < 1.04:
                z1 = 1.04
            if want_micro:
                z0 = max(z0, 1.03)
                z1 = max(z1, 1.03)
            z_expr = "%.4f+(%.4f)*min(1\\,in/%d)" % (z0, z1 - z0, n_frames)
            x_terms = ["iw/2-(iw/zoom/2)"]
            y_terms = ["ih/2-(ih/zoom/2)"]
            if want_shake:
                sf = max(6, int(round(0.32 * fps)))
                x_terms.append("if(lt(in\\,%d)\\,14*(1-in/%d)*sin(in*1.15)\\,0)" % (sf, sf))
                y_terms.append("if(lt(in\\,%d)\\,10*(1-in/%d)*cos(in*0.95)\\,0)" % (sf, sf))
            if want_micro:
                msf = max(4, int(round(0.14 * fps)))
                for mh_t in phase.micro_hit_offsets:
                    mf = max(0, int(round(float(mh_t) * fps)))
                    x_terms.append(
                        "if(between(in\\,%d\\,%d)\\,7*(1-(in-%d)/%d)*sin((in-%d)*1.40)\\,0)"
                        % (mf, mf + msf, mf, msf, mf)
                    )
                    y_terms.append(
                        "if(between(in\\,%d\\,%d)\\,5*(1-(in-%d)/%d)*cos((in-%d)*1.20)\\,0)"
                        % (mf, mf + msf, mf, msf, mf)
                    )
            x_expr = "+".join(x_terms)
            y_expr = "+".join(y_terms)
            steps.append(
                "zoompan=z='%s':d=1:x='%s':y='%s':s=%dx%d:fps=%d,setpts=PTS-STARTPTS"
                % (z_expr, x_expr, y_expr, fg_w, fg_h, fps)
            )

        if steps:
            mid = "%s_g" % tag
            parts.append("[%s]%s[%s]" % (cur, ",".join(steps), mid))
            cur = mid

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

        hit_steps: List[str] = []
        if phase.impact_hit and (ed.climax_shake or ed.impact_sfx or phase.speed < 0.65):
            hit_steps.append("format=yuv420p,chromashift=cbh=10:crh=-10:cbv=3:crv=-3:enable='lt(t\\,0.220)'")
            hit_steps.append("fade=t=in:st=0:d=0.110:color=white")
        for mh_t in phase.micro_hit_offsets:
            mh_end = round(float(mh_t) + 0.070, 3)
            hit_steps.append(
                "drawbox=x=0:y=0:w=iw:h=ih:color=white@0.28:t=fill:enable='between(t\\,%.3f\\,%.3f)'"
                % (float(mh_t), mh_end)
            )
        hit_steps.extend(["trim=0:%.3f" % out_dur, "setpts=PTS-STARTPTS", "fps=%d" % fps, "setsar=1", "format=yuv420p"])
        parts.append("[%s]%s[%s]" % (cur, ",".join(hit_steps), dst_lbl))

    hit_stop_flt = (
        ",tpad=start_duration=%.3f:start_mode=clone,setpts=PTS-STARTPTS" % float(phase.hit_stop_sec)
        if float(phase.hit_stop_sec) > 0.005 else ""
    )

    if not is_blur:
        parts.append(
            "[%d:v]setpts=%s,fps=%d%s,scale=%d:%d:force_original_aspect_ratio=decrease,"
            "pad=%d:%d:(ow-iw)/2:(oh-ih)/2:color=black[%s_n]"
            % (v_input, pts_expr, fps, hit_stop_flt, w, h, w, h, tag)
        )
        _apply_fx_to_fg("%s_n" % tag, out_label)
        return parts

    bw = max(2, (w // 4) // 2 * 2)
    bh = max(2, (h // 4) // 2 * 2)
    sigma = float(template.layout.blur_sigma) / 4.0
    ratio = float(template.layout.crop_width_ratio)
    fy = float(template.layout.fg_y_ratio)
    blur = ",gblur=sigma=%.2f" % sigma if sigma > 0 else ""
    bg_dim = (",eq=brightness=-%.2f:saturation=0.78" % fx.bg_dim) if fx.bg_dim > 0 else ""

    parts.append("[%d:v]setpts=%s,fps=%d%s,split=2[%s_bg][%s_fg]" % (v_input, pts_expr, fps, hit_stop_flt, tag, tag))
    parts.append(
        "[%s_bg]scale=%d:%d:force_original_aspect_ratio=increase,crop=%d:%d%s%s,"
        "scale=%d:%d:flags=bilinear,trim=0:%.3f,setpts=PTS-STARTPTS[%s_bg2]"
        % (tag, bw, bh, bw, bh, blur, bg_dim, w, h, out_dur, tag)
    )
    parts.append(
        "[%s_fg]crop=iw*%.4f:ih:iw*(1-%.4f)/2:0,scale=%d:%d:flags=lanczos[%s_fg0]"
        % (tag, ratio, ratio, fg_w, fg_h, tag)
    )
    _apply_fx_to_fg("%s_fg0" % tag, "%s_fg2" % tag)
    parts.append(
        "[%s_bg2][%s_fg2]overlay=x=(W-w)/2:y=(H-h)*%.4f:format=auto,"
        "trim=0:%.3f,setpts=PTS-STARTPTS,fps=%d,setsar=1,format=yuv420p[%s]"
        % (tag, tag, fy, out_dur, fps, out_label)
    )
    return parts


def _chain_transitions(
    parts: List[str],
    v_labels: Sequence[str],
    a_labels: Sequence[str],
    transitions: Sequence[Tuple[str, float, float]],
) -> Tuple[str, str]:
    """Chain N video/audio streams with per-boundary ``(xfade_type, dur, offset)``."""
    vcur, acur = v_labels[0], a_labels[0]
    for k in range(1, len(v_labels)):
        tr_type, tr_d, offset = transitions[k - 1]
        if tr_d > 0.01:
            parts.append("[%s][%s]xfade=transition=%s:duration=%.3f:offset=%.3f[vx%d]"
                         % (vcur, v_labels[k], tr_type, tr_d, offset, k))
            parts.append("[%s][%s]acrossfade=d=%.3f:c1=tri:c2=tri[ax%d]"
                         % (acur, a_labels[k], tr_d, k))
        else:
            parts.append("[%s][%s]concat=n=2:v=1:a=0[vx%d]" % (vcur, v_labels[k], k))
            parts.append("[%s][%s]concat=n=2:v=0:a=1[ax%d]" % (acur, a_labels[k], k))
        vcur, acur = "vx%d" % k, "ax%d" % k
    return vcur, acur


# --------------------------------------------------------------------------- #
# Segmenter strategies (StandardSegmenter vs MontageSegmenter)
# --------------------------------------------------------------------------- #
class Segmenter:
    """Base strategy interface for template FFmpeg plan builders."""

    mode_name: str = ""

    def build_plan(self, *args: Any, **kwargs: Any) -> Union[ComposePlan, MontagePlan]:
        raise NotImplementedError


class StandardSegmenter(Segmenter):
    """Linear clip-by-clip segmenter used when ``template.editing.mode == 'none'``."""

    mode_name = "standard"

    def build_plan(
        self,
        template: Template,
        clip_paths: Sequence[str],
        clip_durations: Sequence[float],
        labels: Sequence[str],
        out_path: str,
        *,
        intro_png: Optional[str] = None,
        outro_png: Optional[str] = None,
        badge_pngs: Optional[Sequence[str]] = None,
        callout_pngs: Optional[Sequence[Optional[str]]] = None,
        watermark_png: Optional[str] = None,
        headline_png: Optional[str] = None,
        fg_frame_png: Optional[str] = None,
        bgm_path: Optional[str] = None,
        clip_scores: Optional[Sequence[float]] = None,
        clip_peaks: Optional[Sequence[Optional[float]]] = None,
        event_overlays: Optional[Sequence[Any]] = None,
        event_overlay_factory: Optional[Callable[[Sequence[Tuple[int, float, float]]], Sequence[Any]]] = None,
        quality: Optional[str] = None,
        crf: Optional[int] = None,
        preset: str = "veryfast",
    ) -> ComposePlan:
        if not (len(clip_paths) == len(clip_durations) == len(labels)):
            raise ValueError("clip_paths/durations/labels 长度不一致")
        if not clip_paths:
            raise ValueError("至少需要一段素材")
        encode_args = quality_encode_args(quality=quality, crf=crf)

        fps = template.fps
        transition = template.transition.duration_sec
        registry = InputRegistry()
        segments: List[Segment] = []

        if template.intro.enabled:
            v, a = registry.add_still_with_silence(intro_png, template.intro.duration_sec, fps, "片头")
            segments.append(Segment("intro", v, a, template.intro.duration_sec))
        clip_order = _sequence_clip_order(len(clip_paths), template.editing.sequencing, clip_scores)
        for i in clip_order:
            idx = registry.add_file(clip_paths[i])
            segments.append(Segment("clip", idx, idx, float(clip_durations[i]), clip_index=i))
        if template.outro.enabled:
            v, a = registry.add_still_with_silence(outro_png, template.outro.duration_sec, fps, "片尾")
            segments.append(Segment("outro", v, a, template.outro.duration_sec))

        starts, total = build_timeline([seg.duration for seg in segments], transition)

        inputs = registry.register_overlays_and_audio(
            template,
            len(clip_paths),
            badge_pngs=badge_pngs,
            headline_png=headline_png,
            fg_frame_png=fg_frame_png,
            watermark_png=watermark_png,
            bgm_path=bgm_path,
            bgm_loop=True,
        )

        parts: List[str] = []
        v_labels: List[str] = []
        a_labels: List[str] = []
        for n, seg in enumerate(segments):
            parts.extend(_video_chain(template, seg, n))
            parts.append(_audio_chain(seg, n))
            v_labels.append("v%d" % n)
            a_labels.append("a%d" % n)

        transitions = [
            (template.transition.type, transition if transition > 0 else 0.0, starts[k])
            for k in range(1, len(segments))
        ]
        vcur, acur = _chain_transitions(parts, v_labels, a_labels, transitions)

        body_range = body_window(segments, starts, total, transition)
        hl_window: Optional[Tuple[float, float]] = body_range if inputs.headline_input is not None else None
        clip_time_windows = [
            (ci, begin, end) for ci, (begin, end) in badge_windows(segments, starts, total, transition)
        ]
        active_badge_windows = list(clip_time_windows) if template.badge.enabled else []

        resolved_events = (
            list(event_overlays)
            if event_overlays is not None
            else (list(event_overlay_factory(clip_time_windows)) if event_overlay_factory is not None else None)
        )
        _vout, co_windows = append_common_overlays(
            template,
            registry,
            parts,
            vcur,
            inputs,
            total=total,
            body_range=body_range,
            badge_win_list=active_badge_windows,
            callout_clip_windows=clip_time_windows,
            callout_pngs=callout_pngs,
            event_overlays=resolved_events,
            enable_cinema_bars=False,
            progress_bar_height=6,
            progress_bar_fit_full_timeline=True,
        )

        append_bgm_and_sfx_filters(
            template, parts, acur, total,
            bgm_input=inputs.bgm_input, sfx_input=None,
        )

        best_ci = _pick_best_clip_index(len(clip_paths), clip_scores)
        best_seg_start = 0.0
        best_seg_dur = float(clip_durations[best_ci])
        for seg_i, seg in enumerate(segments):
            if seg.kind == "clip" and seg.clip_index == best_ci:
                best_seg_start = starts[seg_i]
                best_seg_dur = seg.duration
                break
        peak_off: Optional[float] = None
        if clip_peaks is not None and best_ci < len(clip_peaks) and clip_peaks[best_ci] is not None:
            peak_off = max(0.2, min(best_seg_dur - 0.2, float(clip_peaks[best_ci])))
        rec_poster = clamp_poster_sec(
            best_seg_start + (peak_off if peak_off is not None else best_seg_dur * 0.5),
            total,
        )

        cmd, graph = finalize_ffmpeg_cmd(
            registry, parts, fps=fps, preset=preset, encode_args=encode_args, out_path=out_path,
        )
        return ComposePlan(
            cmd=cmd, graph=graph, expected_duration=total, badge_windows=active_badge_windows,
            headline_window=hl_window, has_watermark=inputs.watermark_input is not None,
            callout_windows=co_windows, recommended_poster_sec=rec_poster,
        )


class MontageSegmenter(Segmenter):
    """Audio-first beat-locked speed-ramp segmenter for ``template.editing.mode != 'none'``."""

    mode_name = "montage"

    def build_plan(
        self,
        template: Template,
        clip_paths: Sequence[str],
        clip_durations: Sequence[float],
        labels: Sequence[str],
        peaks: Sequence[float],
        out_path: str,
        *,
        intro_png: Optional[str] = None,
        outro_png: Optional[str] = None,
        badge_pngs: Optional[Sequence[str]] = None,
        callout_pngs: Optional[Sequence[Optional[str]]] = None,
        watermark_png: Optional[str] = None,
        headline_png: Optional[str] = None,
        fg_frame_png: Optional[str] = None,
        bgm_path: Optional[str] = None,
        sfx_wav_path: Optional[str] = None,
        beat_map: Optional[Any] = None,
        beat_grid: Optional[Any] = None,
        clip_events: Optional[Sequence[Sequence[Any]]] = None,
        clip_scores: Optional[Sequence[float]] = None,
        clip_types: Optional[Sequence[str]] = None,
        event_overlays: Optional[Sequence[Any]] = None,
        event_overlay_factory: Optional[Callable[[Sequence[Tuple[int, float, float]]], Sequence[Any]]] = None,
        quality: Optional[str] = None,
        crf: Optional[int] = None,
        preset: str = "veryfast",
    ) -> MontagePlan:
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
        grid = beat_grid or resolved_beat_map or montage.default_beat_grid(ed.preset or ed.mode)
        registry = InputRegistry()
        parts: List[str] = []

        units: List[Tuple[str, str, str, float, str, float, int, List[float], Optional[Tuple[float, float]], List[float]]] = []

        def add_still_unit(png: Optional[str], duration: float, what: str, unit_kind: str) -> None:
            v_i, a_i = registry.add_still_with_silence(png, duration, fps, what)
            vl, al = "uv%d" % len(units), "ua%d" % len(units)
            parts.append("[%d:v]setpts=PTS-STARTPTS,fps=%d,scale=%d:%d:flags=lanczos,setsar=1,format=yuv420p[%s]"
                         % (v_i, fps, w, h, vl))
            parts.append("[%d:a]asetpts=PTS-STARTPTS,aresample=48000,aformat=sample_fmts=fltp:channel_layouts=stereo,"
                         "atrim=0:%.3f,asetpts=PTS-STARTPTS[%s]" % (a_i, duration, al))
            units.append((unit_kind, vl, al, float(duration),
                          template.transition.type, float(template.transition.duration_sec),
                          -1, [], None, []))

        # 1. Cold-open hook preview
        flash_tr = 0.12
        hook_exit_tr = min(0.28, max(0.18, float(template.transition.duration_sec)))
        if ed.hook_preview:
            hook_cuts = montage.plan_hook_cuts(
                clip_durations, peaks, max_cuts=3,
                beat_grid=grid, flash_transition=flash_tr, exit_transition=hook_exit_tr,
                fps=fps,
            )
            for hi, (ci, hphase) in enumerate(hook_cuts):
                in_i = registry.add_trimmed_file(clip_paths[ci], hphase.src_start, hphase.src_duration)
                tag = "hk%d" % hi
                vl, al = "uv%d" % len(units), "ua%d" % len(units)
                parts.extend(_phase_video_chain(template, in_i, hphase, tag, vl))
                parts.append(_phase_audio_chain(in_i, hphase, al))
                tr_type = "fadewhite" if hi < len(hook_cuts) - 1 else template.transition.type
                tr_dur = flash_tr if hi < len(hook_cuts) - 1 else hook_exit_tr
                units.append(("hook", vl, al, hphase.out_duration, tr_type, tr_dur, -1, [0.0], None, []))

        # 2. Optional intro card
        if template.intro.enabled:
            add_still_unit(intro_png, template.intro.duration_sec, "片头", "intro")

        # 3. Main speed-ramped combat fights
        main_tr = float(template.transition.duration_sec)
        buildup_speeds: List[float] = []
        clip_phase_map: Dict[int, List[montage.SubPhase]] = {}
        clip_order = _sequence_clip_order(len(clip_paths), ed.sequencing, clip_scores)
        for pos, ci in enumerate(clip_order):
            path, dur, pk = clip_paths[ci], clip_durations[ci], peaks[ci]
            has_next_unit = (pos < len(clip_order) - 1) or template.outro.enabled
            c_score = float(clip_scores[ci]) if (clip_scores is not None and ci < len(clip_scores)) else 0.0
            c_type = str(clip_types[ci]) if (clip_types is not None and ci < len(clip_types)) else ""
            c_hit_stop = (
                float(ed.hit_stop_sec)
                if (float(ed.hit_stop_sec) > 0.0 and _clip_eligible_for_hit_stop(labels[ci], c_type, c_score))
                else 0.0
            )
            phases = montage.plan_clip_phases(
                dur, pk,
                trim_dead_air=ed.trim_dead_air,
                speed_ramp=ed.speed_ramp,
                climax_zoom=ed.climax_zoom,
                target_clip_sec=ed.target_clip_sec,
                slow_speed=ed.climax_speed,
                hit_stop_sec=c_hit_stop,
                beat_grid=grid,
                transition_out=(main_tr if has_next_unit else 0.0),
                fps=fps,
            )
            clip_phase_map[ci] = list(phases)
            ev_list = clip_events[ci] if (clip_events is not None and ci < len(clip_events)) else None
            src_micro = montage.detect_micro_hit_offsets(ev_list, pk) if ev_list else []
            phases, local_micro_hits = montage.attach_micro_hits(phases, src_micro)

            for ph in phases:
                if ph.kind == "buildup":
                    buildup_speeds.append(round(ph.speed, 4))
            pv_labels: List[str] = []
            pa_labels: List[str] = []
            local_cursor = 0.0
            local_hits: List[float] = []
            climax_win: Optional[Tuple[float, float]] = None

            for pi, ph in enumerate(phases):
                in_i = registry.add_trimmed_file(path, ph.src_start, ph.src_duration)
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
                          ci, local_hits, climax_win, local_micro_hits))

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

        hit_times: List[float] = []
        drop_times: List[float] = []
        clip_drop_map: Dict[int, float] = {}
        micro_hit_times: List[float] = []
        windows: List[Tuple[int, float, float]] = []
        clip_unit_windows: List[Tuple[int, float, float]] = []
        hook_end = 0.0
        body_begin = total
        body_end = 0.0
        for ui, u in enumerate(units):
            ukind, _vl, _al, udur, _tt, _td, ci, lhits, cwin, lmicro = u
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
                    if ci >= 0 and ci not in clip_drop_map:
                        clip_drop_map[ci] = t_hit
            for lm in lmicro:
                micro_hit_times.append(round(u_start + lm, 3))
            if ukind == "clip" and ci >= 0:
                clip_unit_windows.append((ci, u_start, round(u_start + udur, 3)))
                if cwin is not None:
                    b0 = round(u_start + cwin[0], 3)
                    b1 = round(min(u_start + udur, u_start + cwin[1]), 3)
                else:
                    b0, b1 = u_start, round(u_start + udur, 3)
                if b1 > b0 + 0.1:
                    windows.append((ci, b0, b1))
        if body_end <= body_begin:
            body_begin, body_end = 0.0, total

        inputs = registry.register_overlays_and_audio(
            template,
            len(clip_paths),
            badge_pngs=badge_pngs,
            headline_png=headline_png,
            fg_frame_png=fg_frame_png,
            watermark_png=watermark_png,
            bgm_path=bgm_path,
            bgm_loop=(resolved_beat_map is None),
            sfx_wav_path=sfx_wav_path,
        )

        v_labels = [u[1] for u in units]
        a_labels = [u[2] for u in units]
        transitions = [
            (units[k - 1][4], min(units[k - 1][5], units[k - 1][3] * 0.4, units[k][3] * 0.4), unit_starts[k])
            for k in range(1, len(units))
        ]
        vcur, acur = _chain_transitions(parts, v_labels, a_labels, transitions)

        if event_overlays is not None:
            resolved_events = list(event_overlays)
        elif event_overlay_factory is not None:
            try:
                resolved_events = list(event_overlay_factory(clip_unit_windows, clip_phase_map))  # type: ignore[call-arg]
            except TypeError:
                resolved_events = list(event_overlay_factory(clip_unit_windows))
        else:
            resolved_events = None
        _vout, co_windows = append_common_overlays(
            template,
            registry,
            parts,
            vcur,
            inputs,
            total=total,
            body_range=(body_begin, body_end),
            badge_win_list=windows,
            callout_clip_windows=clip_unit_windows,
            callout_pngs=callout_pngs,
            event_overlays=resolved_events,
            enable_cinema_bars=True,
            progress_bar_height=5,
            progress_bar_fit_full_timeline=False,
        )

        bgm_trim_start = round(float(grid.beat_offset), 3) if getattr(grid, "beat_offset", 0.0) > 0.0 else 0.0
        bgm_stitched = append_bgm_and_sfx_filters(
            template, parts, acur, total,
            bgm_input=inputs.bgm_input,
            sfx_input=inputs.sfx_input,
            resolved_beat_map=resolved_beat_map,
            drop_times=drop_times,
            beat_offset=bgm_trim_start,
        )

        best_ci = _pick_best_clip_index(len(clip_paths), clip_scores)
        if best_ci in clip_drop_map:
            rec_poster = clamp_poster_sec(clip_drop_map[best_ci] + 0.14, total)
        elif drop_times:
            rec_poster = clamp_poster_sec(drop_times[0] + 0.14, total)
        else:
            rec_poster = clamp_poster_sec((body_begin + body_end) * 0.5, total)

        cmd, graph = finalize_ffmpeg_cmd(
            registry, parts, fps=fps, preset=preset, encode_args=encode_args, out_path=out_path,
        )
        return MontagePlan(
            cmd=cmd, graph=graph, expected_duration=total,
            hit_times=hit_times, whoosh_times=whoosh_times,
            badge_windows=windows, peaks=list(peaks),
            drop_times=drop_times, hook_end=round(hook_end, 3), bpm=float(grid.bpm),
            buildup_speeds=buildup_speeds, bgm_stitched=bgm_stitched,
            micro_hit_times=micro_hit_times, callout_windows=co_windows,
            recommended_poster_sec=rec_poster,
        )


def select_segmenter(template: Template) -> Segmenter:
    """Select segmenter strategy SOLELY by ``template.editing.mode`` (never by template ID)."""
    mode = str(getattr(template.editing, "mode", "none") or "none").strip().lower()
    if mode == "none":
        return StandardSegmenter()
    return MontageSegmenter()


def build_compose_plan(*args: Any, **kwargs: Any) -> ComposePlan:
    return StandardSegmenter().build_plan(*args, **kwargs)


def build_montage_plan(*args: Any, **kwargs: Any) -> MontagePlan:
    return MontageSegmenter().build_plan(*args, **kwargs)

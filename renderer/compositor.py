"""Template compositor facade: Pillow prerender + ``renderer/ffmpeg/`` pipeline."""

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
from heroes import clip_label_cn, find_hero_portrait, hero_display_name  # noqa: F401
from templates import (  # noqa: F401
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
    apply_hero_theme_override, card_context, derive_hero_theme_colors,
    find_font, format_text, load_font, prepare_assets,
    quality_encode_args, render_badge_png, render_fg_frame_png,
    render_watermark_png, resolve_bgm_path, resolve_callout_enabled,
    resolve_sfx_pack_files, resolve_watermark_text, static_overlay_cache_dir,
    wrap_text,
)
from compositor_cards import (  # noqa: F401 - re-exported for callers/tests
    _gradient_canvas, _render_esports_card_png, _render_viral_headline_png,
    render_callout_png, render_card_png, render_headline_png,
)
from ffmpeg import (  # noqa: F401 - re-exported from renderer/ffmpeg/
    ComposePlan, EventOverlayItem, InputRegistry, MontagePlan,
    MontageSegmenter, Segment, Segmenter, StandardSegmenter,
    _atempo_chain, _audio_chain, _clip_eligible_for_hit_stop, _clip_fx_filters,
    _color_grade_filters, _has_ffmpeg_filter, _impact_shake_filters,
    _lut3d_filter, _phase_audio_chain, _phase_video_chain, _pick_best_clip_index,
    _resolve_lut_path, _sequence_clip_order, _video_chain,
    append_audio_mix_filters, append_callout_overlays, append_event_overlays,
    badge_overlay_xy, badge_windows, body_window, build_compose_plan,
    build_montage_plan, build_timeline, callout_overlay_xy, clamp_poster_sec,
    finalize_ffmpeg_cmd, overlay_xy, prepare_event_overlays, select_segmenter,
    watermark_overlay_xy,
)

log = logging.getLogger("compositor")


def _spec_field(spec: Any, key: str, default: Any = "") -> Any:
    if spec is None:
        return default
    if isinstance(spec, Mapping):
        val = spec.get(key)
        return default if val is None else val
    val = getattr(spec, key, None)
    return default if val is None else val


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
                     clip_specs: Optional[Sequence[Any]] = None,
                     plan_out: Optional[Dict[str, Any]] = None,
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
    template = apply_hero_theme_override(template, str(context.get("hero_slug") or ""))

    clip_label_cns: Optional[List[str]] = None
    clip_summaries: Optional[List[str]] = None
    clip_scores: Optional[List[float]] = None
    clip_types: Optional[List[str]] = None
    if clip_specs is not None and len(clip_specs) == len(clip_paths):
        clip_label_cns = [str(_spec_field(s, "label_cn", "")).strip() for s in clip_specs]
        clip_summaries = [str(_spec_field(s, "summary", "")).strip() for s in clip_specs]
        clip_scores = [float(_spec_field(s, "score", 0.0) or 0.0) for s in clip_specs]
        clip_types = [str(_spec_field(s, "type", "")).strip() for s in clip_specs]

    owns_assets = asset_dir is None and work_dir is None
    adir = asset_dir or (os.path.join(work_dir, "template-assets") if work_dir
                         else tempfile.mkdtemp(prefix="compose-assets-"))
    os.makedirs(adir, exist_ok=True)
    try:
        assets = prepare_assets(
            template, labels, context, adir,
            render_options=opts,
            label_cns=clip_label_cns,
            summaries=clip_summaries,
        )
        bgm = resolve_bgm_path(template, opts.get("bgm"))
        event_factory = None
        if template.events:
            def _make_events(
                c_wins: Sequence[Tuple[int, float, float]],
                c_phases: Optional[Mapping[int, Sequence[Any]]] = None,
            ) -> Sequence[EventOverlayItem]:
                return prepare_event_overlays(
                    template, c_wins, list(labels), adir,
                    clip_label_cns=clip_label_cns, clip_events=clip_events,
                    clip_phases=c_phases,
                )
            event_factory = _make_events
        segmenter = select_segmenter(template)
        if isinstance(segmenter, MontageSegmenter):
            beats_sidecar = None
            if bgm and template.resolved_assets:
                for rel_p, local_p in template.resolved_assets:
                    if local_p == bgm:
                        stem_rel, _ = os.path.splitext(rel_p)
                        beats_sidecar = template.resolve_asset(stem_rel + ".beats.json")
                        break
            beat_map = (
                audio_beats.load_beat_map(bgm, sidecar_path=beats_sidecar)
                if bgm
                else None
            )
            grid = beat_map or montage.default_beat_grid(template.editing.preset or template.editing.mode)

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
            plan = segmenter.build_plan(
                template, list(clip_paths), durations, list(labels), peaks, out_path,
                intro_png=assets["intro"], outro_png=assets["outro"],
                badge_pngs=assets["badges"], callout_pngs=assets.get("callouts"),
                watermark_png=assets["watermark"],
                headline_png=assets["headline"], fg_frame_png=assets["fg_frame"],
                bgm_path=bgm, sfx_wav_path=sfx_wav, beat_map=beat_map, beat_grid=grid,
                clip_events=clip_events, clip_scores=clip_scores, clip_types=clip_types,
                event_overlay_factory=event_factory,
                quality=effective_quality, crf=crf, preset=preset,
            )
            if sfx_wav:
                montage.synthesize_impact_sfx_track(
                    plan.expected_duration,
                    plan.hit_times,
                    plan.whoosh_times,
                    sfx_wav,
                    micro_hit_times=plan.micro_hit_times,
                    sfx_pack_files=resolve_sfx_pack_files(template),
                )
            log.info(
                "montage beat-lock: bpm=%.1f bgm=%s stitched=%s buildup_speeds=%s "
                "peaks=%s hook_end=%.3fs drops=%s hits=%s micro_hits=%s poster=%.3fs",
                plan.bpm,
                os.path.basename(bgm) if bgm else "none",
                plan.bgm_stitched,
                plan.buildup_speeds,
                peaks,
                plan.hook_end,
                plan.drop_times,
                plan.hit_times,
                plan.micro_hit_times,
                plan.recommended_poster_sec or 0.0,
            )
        else:
            std_peaks: Optional[List[Optional[float]]] = None
            if clip_events is not None:
                std_peaks = []
                for i, d in enumerate(durations):
                    ev = clip_events[i] if i < len(clip_events) else None
                    if ev:
                        entries = montage._normalize_explicit_peaks(ev)
                        best = max(entries, key=montage._peak_rank_key) if entries else None
                        std_peaks.append(best[0] if best is not None else None)
                    else:
                        std_peaks.append(None)
            plan = segmenter.build_plan(
                template, list(clip_paths), durations, list(labels), out_path,
                intro_png=assets["intro"], outro_png=assets["outro"],
                badge_pngs=assets["badges"], callout_pngs=assets.get("callouts"),
                watermark_png=assets["watermark"],
                headline_png=assets["headline"], fg_frame_png=assets["fg_frame"],
                bgm_path=bgm, clip_scores=clip_scores, clip_peaks=std_peaks,
                event_overlay_factory=event_factory,
                quality=effective_quality, crf=crf, preset=preset,
            )
        if plan_out is not None:
            plan_out["recommended_poster_sec"] = plan.recommended_poster_sec
            plan_out["expected_duration"] = plan.expected_duration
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

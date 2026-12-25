#!/usr/bin/env python3
"""Render, check, and benchmark DotaMoment templates & semantic slots.

Modes:
  1. Default render mode: renders preview MP4 + poster JPG into ``--samples-dir``
     from a cached master tape (supports ``master.json`` v2 and legacy ``timeline.json``).
  2. ``--check``: validates ALL resolved templates, verifies every referenced asset
     (BGM, beats sidecar, 3D LUT, SFX pack), verifies worker feature support, and
     builds FFmpeg filtergraph plans for every template without needing a Dota 2 replay.
  3. ``--bench``: runs real FFmpeg encode benchmarks on a synthetic 1080p60 test clip
     comparing baseline vs ``lut3d`` color grading to enforce the LUT render-time
     overhead budget (default ``--max-lut-overhead-pct 15.0``).
"""

from __future__ import annotations

import argparse
import json
import os
import subprocess
import sys
import tempfile
import time
from dataclasses import replace
from typing import Any, Dict, List, Optional

_explicit_src = os.environ.get("RENDERER_SRC", "").strip()
_repo_renderer = os.path.join(os.path.dirname(os.path.dirname(os.path.abspath(__file__))), "renderer")
if _explicit_src and os.path.isdir(_explicit_src):
    sys.path.insert(0, _explicit_src)
elif os.path.isdir(_repo_renderer):
    sys.path.insert(0, _repo_renderer)
elif os.path.isdir("/opt/renderer"):
    sys.path.insert(0, "/opt/renderer")

import compositor  # noqa: E402
import templates  # noqa: E402
import worker  # noqa: E402


def extract_poster(video_path: str, poster_path: str, at_sec: float) -> None:
    subprocess.run([
        "ffmpeg", "-hide_banner", "-loglevel", "error", "-y",
        "-ss", "%.2f" % max(0.0, at_sec), "-i", video_path,
        "-frames:v", "1", "-q:v", "2", poster_path,
    ], check=True)


def discover_master_dir(clips_root: str = "/data/clips") -> Optional[str]:
    """Pick the richest cached master tape directory under ``clips_root``."""
    if not os.path.isdir(clips_root):
        return None
    best_path: Optional[str] = None
    best_key = (-1, -1.0)
    for entry in sorted(os.listdir(clips_root)):
        cand = os.path.join(clips_root, entry)
        meta_path = os.path.join(cand, "master.json")
        if not os.path.isfile(meta_path):
            meta_path = os.path.join(cand, "timeline.json")
        if not os.path.isfile(meta_path):
            continue
        try:
            with open(meta_path, "r", encoding="utf-8") as fh:
                tl = json.load(fh)
            clips = tl.get("clips") or []
            valid = [c for c in clips if c.get("file") and os.path.isfile(os.path.join(cand, c["file"]))]
            if not valid:
                continue
            has_summaries = sum(1 for c in valid if str(c.get("summary") or "").strip())
            key = (len(valid) * 10 + has_summaries, os.path.getmtime(meta_path))
            if key > best_key:
                best_key = key
                best_path = cand
        except (OSError, ValueError, TypeError):
            continue
    return best_path


def run_check(all_tpls: List[templates.Template], templates_dir: str) -> Dict[str, Any]:
    """Validate all templates, assets, feature flags, and FFmpeg filtergraph plans."""
    worker_feats = set(worker.DEFAULT_WORKER_FEATURES)
    errors: List[str] = []
    checked: List[Dict[str, Any]] = []

    with tempfile.TemporaryDirectory(prefix="dm-tpl-check-") as tmpdir:
        dummy_clip = os.path.join(tmpdir, "clip-1.mp4")
        with open(dummy_clip, "wb") as fh:
            fh.write(b"dummy")
        dummy_meta = {
            "match_id": 100001,
            "steam32_id": 123456,
            "hero_name": "npc_dota_hero_nevermore",
            "hero_slug": "nevermore",
            "kills": 14,
            "deaths": 2,
            "assists": 9,
            "win": True,
        }
        dummy_events = [[
            {"sec": 3.5, "type": "kill", "desc": "影压收割敌方核心"},
            {"sec": 5.0, "type": "multikill", "desc": "暴走终结团战"},
        ]]

        for tpl in all_tpls:
            missing_feats = [f for f in tpl.required_features if f not in worker_feats]
            if missing_feats:
                errors.append("%s: missing worker features %s" % (tpl.id, missing_feats))

            # Asset presence verification
            if tpl.audio.bgm_file:
                bgm_path = compositor.resolve_bgm_path(tpl, None)
                if not bgm_path or not os.path.isfile(bgm_path):
                    errors.append("%s: unresolved bgm_file %r" % (tpl.id, tpl.audio.bgm_file))
            if tpl.effects.lut_file:
                lut_path = compositor._resolve_lut_path(tpl)
                if not lut_path or not os.path.isfile(lut_path):
                    errors.append("%s: unresolved lut_file %r" % (tpl.id, tpl.effects.lut_file))
            if tpl.audio.sfx_pack:
                sfx_files = compositor.resolve_sfx_pack_files(tpl)
                if not sfx_files or not all(k in sfx_files for k in ("hit", "whoosh", "micro_hit")):
                    errors.append("%s: incomplete sfx_pack %r" % (tpl.id, tpl.audio.sfx_pack))

            # Full asset + filtergraph plan build check
            t_dir = os.path.join(tmpdir, tpl.id)
            os.makedirs(t_dir, exist_ok=True)
            eff_tpl = compositor.apply_hero_theme_override(tpl, "nevermore")
            ctx = compositor.card_context(dummy_meta, 1)
            try:
                assets = compositor.prepare_assets(
                    eff_tpl, ["RAMPAGE"], ctx, t_dir,
                    label_cns=["暴走"], summaries=["高台影压瞬秒收割"],
                )
                bgm = compositor.resolve_bgm_path(eff_tpl, None)
                ev_factory = (
                    (lambda wins, phases=None, _t=eff_tpl, _d=t_dir: compositor.prepare_event_overlays(
                        _t, wins, ["RAMPAGE"], _d,
                        clip_label_cns=["暴走"], clip_events=dummy_events,
                        clip_phases=phases,
                    ))
                    if eff_tpl.events
                    else None
                )
                seg = compositor.select_segmenter(eff_tpl)
                out_mp4 = os.path.join(t_dir, "out.mp4")
                if isinstance(seg, compositor.MontageSegmenter):
                    plan = seg.build_plan(
                        eff_tpl, [dummy_clip], [10.0], ["RAMPAGE"], [5.0], out_mp4,
                        intro_png=assets["intro"], outro_png=assets["outro"],
                        badge_pngs=assets["badges"], callout_pngs=assets["callouts"],
                        watermark_png=assets["watermark"],
                        headline_png=assets["headline"], fg_frame_png=assets["fg_frame"],
                        bgm_path=bgm, sfx_wav_path=(os.path.join(t_dir, "sfx.wav") if eff_tpl.editing.impact_sfx else None),
                        clip_events=dummy_events, clip_scores=[95.0], clip_types=["rampage"],
                        event_overlay_factory=ev_factory,
                    )
                else:
                    plan = seg.build_plan(
                        eff_tpl, [dummy_clip], [10.0], ["RAMPAGE"], out_mp4,
                        intro_png=assets["intro"], outro_png=assets["outro"],
                        badge_pngs=assets["badges"], callout_pngs=assets["callouts"],
                        watermark_png=assets["watermark"],
                        headline_png=assets["headline"], fg_frame_png=assets["fg_frame"],
                        bgm_path=bgm, clip_scores=[95.0], clip_peaks=[5.0],
                        event_overlay_factory=ev_factory,
                    )
                checked.append({
                    "id": tpl.id,
                    "aspect": tpl.aspect,
                    "mode": tpl.editing.mode,
                    "lut": tpl.effects.lut_file or "",
                    "hero_theme_inject": bool(tpl.effects.hero_theme_inject),
                    "sfx_pack": tpl.audio.sfx_pack or "",
                    "events": [e.plugin for e in tpl.events],
                    "expected_duration": round(plan.expected_duration, 2),
                })
            except Exception as exc:  # noqa: BLE001
                errors.append("%s: plan build failed: %s" % (tpl.id, exc))

    return {
        "templates_dir": templates_dir,
        "total": len(all_tpls),
        "passed": len(checked),
        "errors": errors,
        "templates": checked,
    }


def _generate_synthetic_clip(out_path: str, duration_sec: float = 4.0,
                             width: int = 1920, height: int = 1080, fps: int = 60) -> None:
    subprocess.run([
        "ffmpeg", "-hide_banner", "-loglevel", "error", "-y",
        "-f", "lavfi", "-i",
        "nullsrc=size=%dx%d:rate=%d:duration=%.2f,geq=random(1)*255:128:128,gblur=sigma=1.5"
        % (width, height, fps, duration_sec),
        "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000:duration=%.2f" % duration_sec,
        "-c:v", "libx264", "-preset", "veryfast", "-crf", "20", "-pix_fmt", "yuv420p",
        "-c:a", "aac", "-b:a", "128k", out_path,
    ], check=True)


def run_bench(all_tpls: List[templates.Template], max_lut_overhead_pct: float = 15.0,
              clip_duration: float = 4.0) -> Dict[str, Any]:
    """Benchmark full ``compose_template`` render time at 1080p60: baseline vs ``lut3d``."""
    lut_tpl = next((t for t in all_tpls if t.effects.lut_file and t.aspect == "16:9"), None)
    if lut_tpl is None:
        raise RuntimeError("No 16:9 LUT template found for --bench")
    lut_path = compositor._resolve_lut_path(lut_tpl)
    if not lut_path:
        raise RuntimeError("Could not resolve LUT path for %s" % lut_tpl.id)

    base_tpl = replace(lut_tpl, effects=replace(lut_tpl.effects, lut_file=""))
    meta = {
        "match_id": 100001, "steam32_id": 123456,
        "hero_name": "npc_dota_hero_nevermore", "hero_slug": "nevermore",
        "kills": 14, "deaths": 2, "assists": 9, "win": True,
    }
    clip_specs = [{"label": "RAMPAGE", "label_cn": "暴走", "score": 95, "type": "rampage", "summary": "高台影压"}]

    with tempfile.TemporaryDirectory(prefix="dm-lut-bench-") as tmpdir:
        src = os.path.join(tmpdir, "src_1080p60.mp4")
        _generate_synthetic_clip(src, duration_sec=clip_duration, width=1920, height=1080, fps=60)

        def _time_compose(tpl: templates.Template, out_name: str) -> float:
            out_p = os.path.join(tmpdir, out_name)
            t0 = time.perf_counter()
            compositor.compose_template(
                tpl, [src], ["RAMPAGE"], out_p,
                meta=meta, quality=compositor.QUALITY_SOCIAL,
                clip_specs=clip_specs,
            )
            return time.perf_counter() - t0

        # Warmup pass to eliminate filesystem/CPU governor cold jitter
        _time_compose(base_tpl, "warmup.mp4")

        base_runs = [_time_compose(base_tpl, "base_%d.mp4" % i) for i in range(2)]
        lut_runs = [_time_compose(lut_tpl, "lut_%d.mp4" % i) for i in range(2)]

        base_med = sorted(base_runs)[len(base_runs) // 2]
        lut_med = sorted(lut_runs)[len(lut_runs) // 2]
        overhead_pct = ((lut_med - base_med) / max(0.001, base_med)) * 100.0

    return {
        "lut_template": lut_tpl.id,
        "lut_file": lut_tpl.effects.lut_file,
        "clip_duration_sec": clip_duration,
        "baseline_sec": round(base_med, 4),
        "lut_sec": round(lut_med, 4),
        "overhead_pct": round(overhead_pct, 2),
        "max_lut_overhead_pct": max_lut_overhead_pct,
        "within_budget": overhead_pct <= max_lut_overhead_pct,
    }


def main() -> int:
    parser = argparse.ArgumentParser(description="Generate, validate, and benchmark DotaMoment templates.")
    parser.add_argument(
        "--master-dir",
        default="",
        help="Cached master tape directory (default: auto-discover richest under /data/clips)",
    )
    parser.add_argument("--clips-root", default="/data/clips")
    parser.add_argument("--templates-dir", default=templates.default_templates_dir())
    parser.add_argument("--samples-dir", default="/data/samples")
    parser.add_argument("--only", nargs="*", help="Specific template IDs (default: all)")
    parser.add_argument("--quality", default="social")
    parser.add_argument("--check", action="store_true", help="Validate all templates, assets, features, and filtergraphs")
    parser.add_argument("--bench", action="store_true", help="Run 1080p60 LUT render-time overhead benchmark")
    parser.add_argument("--max-lut-overhead-pct", type=float, default=15.0,
                        help="Maximum allowed LUT encode overhead percentage (default: 15.0)")
    parser.add_argument("--bench-duration", type=float, default=4.0,
                        help="Synthetic benchmark clip duration in seconds (default: 4.0)")
    args = parser.parse_args()

    all_tpls = templates.load_templates(args.templates_dir)
    if args.only:
        wanted = set(args.only)
        all_tpls = [t for t in all_tpls if t.id in wanted]

    if args.check or args.bench:
        report: Dict[str, Any] = {}
        exit_code = 0
        if args.check:
            chk = run_check(all_tpls, args.templates_dir)
            report["check"] = chk
            if chk["errors"]:
                exit_code = 1
        if args.bench:
            bn = run_bench(all_tpls, max_lut_overhead_pct=args.max_lut_overhead_pct,
                           clip_duration=args.bench_duration)
            report["bench"] = bn
            if not bn["within_budget"]:
                exit_code = 1
        print(json.dumps(report, ensure_ascii=False, indent=2), flush=True)
        return exit_code

    master_dir = args.master_dir.strip()
    meta_file = os.path.join(master_dir, "master.json") if master_dir else ""
    if not meta_file or not os.path.isfile(meta_file):
        meta_file = os.path.join(master_dir, "timeline.json") if master_dir else ""
    if not master_dir or not os.path.isfile(meta_file):
        discovered = discover_master_dir(args.clips_root)
        if not discovered:
            raise SystemExit("No cached master tape found under %s" % args.clips_root)
        master_dir = discovered
        meta_file = os.path.join(master_dir, "master.json")
        if not os.path.isfile(meta_file):
            meta_file = os.path.join(master_dir, "timeline.json")
    print("Using master tape: %s" % master_dir, flush=True)

    with open(meta_file, "r", encoding="utf-8") as fh:
        tl = json.load(fh)

    clips = tl.get("clips") or []
    clip_paths = [os.path.join(master_dir, c["file"]) for c in clips]
    labels = [c.get("label") or c.get("type") or "HIGHLIGHT" for c in clips]
    clip_events = []
    for c in clips:
        start_sec = float(c.get("start_sec") or 0.0)
        evs = c.get("key_events") or []
        rel_evs = []
        for e in evs:
            if "sec" not in e:
                continue
            item = dict(e)
            item["sec"] = round(float(e["sec"]) - start_sec, 3)
            rel_evs.append(item)
        clip_events.append(rel_evs)
    meta = {
        "match_id": tl["match_id"],
        "steam32_id": tl["steam32_id"],
        "hero_name": tl["hero_name"],
        "kills": tl.get("kills", 18),
        "deaths": tl.get("deaths", 2),
        "assists": tl.get("assists", 11),
        "win": tl.get("win", True),
    }
    opts = {"custom_tag": "抖音@DotaMoment", "quality": args.quality, "show_callout": True}

    os.makedirs(args.samples_dir, exist_ok=True)
    for tpl in all_tpls:
        mp4 = os.path.join(args.samples_dir, "%s.mp4" % tpl.id)
        jpg = os.path.join(args.samples_dir, "%s.jpg" % tpl.id)
        plan_out: Dict[str, Any] = {}
        print("Rendering %s -> %s ..." % (tpl.id, mp4), flush=True)
        compositor.compose_template(
            tpl,
            clip_paths,
            labels,
            mp4,
            meta=meta,
            quality=args.quality,
            render_options=opts,
            clip_events=(clip_events if any(clip_events) else None),
            clip_specs=clips,
            plan_out=plan_out,
        )
        rec_poster = plan_out.get("recommended_poster_sec")
        if isinstance(rec_poster, (int, float)) and rec_poster > 0:
            poster_at = float(rec_poster)
        elif tpl.editing.mode != "none":
            poster_at = 9.5
        else:
            poster_at = (tpl.intro.duration_sec if tpl.intro.enabled else 0.0) + 4.0
        extract_poster(mp4, jpg, poster_at)
        print("  ok: %s (%.1f MB) + %s (poster @ %.2fs)" % (
            mp4, os.path.getsize(mp4) / 1e6, jpg, poster_at), flush=True)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())

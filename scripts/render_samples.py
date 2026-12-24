#!/usr/bin/env python3
"""Render template preview MP4s and poster JPGs into data/samples/ from a cached master tape.

Run inside the renderer container (where FFmpeg + Pillow + Noto CJK live):

    docker compose exec renderer python3 /templates/../scripts/render_samples.py
    # or:
    docker run --rm -v "$PWD/data:/data" -v "$PWD/templates:/templates:ro" \\
      -v "$PWD/scripts:/scripts:ro" dotamoment/renderer:0.1 \\
      python3 /scripts/render_samples.py --only pro-cast-16x9
"""

from __future__ import annotations

import argparse
import json
import os
import subprocess
import sys
from typing import Optional

sys.path.insert(0, os.environ.get("RENDERER_SRC", "/opt/renderer"))
if not os.path.isdir(os.environ.get("RENDERER_SRC", "/opt/renderer")):
    sys.path.insert(0, os.path.join(os.path.dirname(os.path.dirname(os.path.abspath(__file__))), "renderer"))

import compositor  # noqa: E402
import templates  # noqa: E402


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
        tl_path = os.path.join(cand, "timeline.json")
        if not os.path.isfile(tl_path):
            continue
        try:
            with open(tl_path, "r", encoding="utf-8") as fh:
                tl = json.load(fh)
            clips = tl.get("clips") or []
            valid = [c for c in clips if c.get("file") and os.path.isfile(os.path.join(cand, c["file"]))]
            if not valid:
                continue
            has_summaries = sum(1 for c in valid if str(c.get("summary") or "").strip())
            key = (len(valid) * 10 + has_summaries, os.path.getmtime(tl_path))
            if key > best_key:
                best_key = key
                best_path = cand
        except (OSError, ValueError, TypeError):
            continue
    return best_path


def main() -> int:
    parser = argparse.ArgumentParser(description="Generate template sample MP4 + JPG previews.")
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
    args = parser.parse_args()

    master_dir = args.master_dir.strip()
    if not master_dir or not os.path.isfile(os.path.join(master_dir, "timeline.json")):
        discovered = discover_master_dir(args.clips_root)
        if not discovered:
            raise SystemExit("No cached master tape with timeline.json found under %s" % args.clips_root)
        master_dir = discovered
    print("Using master tape: %s" % master_dir, flush=True)

    timeline_path = os.path.join(master_dir, "timeline.json")
    with open(timeline_path, "r", encoding="utf-8") as fh:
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
        "kills": tl.get("kills", 12 if "invoker" in str(tl.get("hero_name") or "") else 18),
        "deaths": tl.get("deaths", 1 if "invoker" in str(tl.get("hero_name") or "") else 2),
        "assists": tl.get("assists", 22 if "invoker" in str(tl.get("hero_name") or "") else 11),
        "win": tl.get("win", True),
    }
    opts = {"custom_tag": "抖音@DotaMoment", "quality": args.quality, "show_callout": True}

    all_tpls = templates.load_templates(args.templates_dir)
    if args.only:
        wanted = set(args.only)
        all_tpls = [t for t in all_tpls if t.id in wanted]

    os.makedirs(args.samples_dir, exist_ok=True)
    for tpl in all_tpls:
        mp4 = os.path.join(args.samples_dir, "%s.mp4" % tpl.id)
        jpg = os.path.join(args.samples_dir, "%s.jpg" % tpl.id)
        plan_out = {}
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

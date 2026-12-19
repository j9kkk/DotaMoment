#!/usr/bin/env python3
"""Render template preview MP4s and poster JPGs into data/samples/ from a cached master tape.

Run inside the renderer container (where FFmpeg + Pillow + Noto CJK live):

    docker compose exec renderer python3 /templates/../scripts/render_samples.py
    # or:
    docker run --rm -v "$PWD/data:/data" -v "$PWD/templates:/templates:ro" \\
      -v "$PWD/scripts:/scripts:ro" dotamoment/renderer:0.1 \\
      python3 /scripts/render_samples.py
"""

from __future__ import annotations

import argparse
import json
import os
import subprocess
import sys

sys.path.insert(0, os.environ.get("RENDERER_SRC", "/opt/renderer"))
if not os.path.isdir(os.environ.get("RENDERER_SRC", "/opt/renderer")):
    sys.path.insert(0, os.path.join(os.path.dirname(os.path.dirname(os.path.abspath(__file__))), "renderer"))

import compositor  # noqa: E402
import templates  # noqa: E402


def extract_poster(video_path: str, poster_path: str, at_sec: float) -> None:
    subprocess.run([
        "ffmpeg", "-hide_banner", "-loglevel", "error", "-y",
        "-ss", "%.2f" % at_sec, "-i", video_path,
        "-frames:v", "1", "-q:v", "2", poster_path,
    ], check=True)


def main() -> int:
    parser = argparse.ArgumentParser(description="Generate template sample MP4 + JPG previews.")
    parser.add_argument("--master-dir", default="/data/clips/9115058345_1171243748")
    parser.add_argument("--templates-dir", default=templates.default_templates_dir())
    parser.add_argument("--samples-dir", default="/data/samples")
    parser.add_argument("--only", nargs="*", help="Specific template IDs (default: all)")
    parser.add_argument("--quality", default="social")
    args = parser.parse_args()

    timeline_path = os.path.join(args.master_dir, "timeline.json")
    with open(timeline_path, "r", encoding="utf-8") as fh:
        tl = json.load(fh)

    clip_paths = [os.path.join(args.master_dir, c["file"]) for c in tl["clips"]]
    labels = [c.get("label") or c.get("type") or "HIGHLIGHT" for c in tl["clips"]]
    clip_events = []
    for c in tl["clips"]:
        start_sec = float(c.get("start_sec") or 0.0)
        evs = c.get("key_events") or []
        primary = [round(float(e["sec"]) - start_sec, 3) for e in evs if e.get("type") != "assist" and "sec" in e]
        fallback = [round(float(e["sec"]) - start_sec, 3) for e in evs if e.get("type") == "assist" and "sec" in e]
        clip_events.append(sorted(primary) if primary else sorted(fallback))
    meta = {
        "match_id": tl["match_id"],
        "steam32_id": tl["steam32_id"],
        "hero_name": tl["hero_name"],
        "kills": 12 if "invoker" in str(tl.get("hero_name") or "") else 18,
        "deaths": 1 if "invoker" in str(tl.get("hero_name") or "") else 2,
        "assists": 22 if "invoker" in str(tl.get("hero_name") or "") else 11,
        "win": True,
    }
    opts = {"custom_tag": "抖音@DotaMoment", "quality": args.quality}

    all_tpls = templates.load_templates(args.templates_dir)
    if args.only:
        wanted = set(args.only)
        all_tpls = [t for t in all_tpls if t.id in wanted]

    os.makedirs(args.samples_dir, exist_ok=True)
    for tpl in all_tpls:
        mp4 = os.path.join(args.samples_dir, "%s.mp4" % tpl.id)
        jpg = os.path.join(args.samples_dir, "%s.jpg" % tpl.id)
        print("Rendering %s -> %s ..." % (tpl.id, mp4), flush=True)
        compositor.compose_template(
            tpl, clip_paths, labels, mp4, meta=meta,
            quality=args.quality, render_options=opts,
            clip_events=(clip_events if any(clip_events) else None))
        if tpl.editing.mode != "none":
            poster_at = 9.5
        else:
            poster_at = (tpl.intro.duration_sec if tpl.intro.enabled else 0.0) + 4.0
        extract_poster(mp4, jpg, poster_at)
        print("  ok: %s (%.1f MB) + %s" % (mp4, os.path.getsize(mp4) / 1e6, jpg), flush=True)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())

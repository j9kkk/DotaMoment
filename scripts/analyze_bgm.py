#!/usr/bin/env python3
"""Analyze royalty-free BGM tracks and write ``<stem>.beats.json`` sidecars.

Usage:
    python3 scripts/analyze_bgm.py                           # all tracks in templates/_assets/bgm/
    python3 scripts/analyze_bgm.py path/to/epic.mp3          # single track
    python3 scripts/analyze_bgm.py --style edm track.mp3     # override style tag
"""

from __future__ import annotations

import argparse
import logging
import os
import sys
from typing import List

REPO_ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
RENDERER_DIR = os.path.join(REPO_ROOT, "renderer")
if RENDERER_DIR not in sys.path:
    sys.path.insert(0, RENDERER_DIR)

import audio_beats  # noqa: E402

AUDIO_EXTS = (".mp3", ".wav", ".ogg", ".m4a", ".flac")
DEFAULT_BGM_DIR = os.path.join(REPO_ROOT, "templates", "_assets", "bgm")

STYLE_BY_STEM = {
    "epic": "esports",
    "edm": "edm",
    "hype": "hype",
}


def _collect_targets(paths: List[str]) -> List[str]:
    if not paths:
        if not os.path.isdir(DEFAULT_BGM_DIR):
            return []
        return sorted(
            os.path.join(DEFAULT_BGM_DIR, name)
            for name in os.listdir(DEFAULT_BGM_DIR)
            if os.path.splitext(name)[1].lower() in AUDIO_EXTS
        )

    targets: List[str] = []
    for raw in paths:
        if os.path.isdir(raw):
            for name in sorted(os.listdir(raw)):
                if os.path.splitext(name)[1].lower() in AUDIO_EXTS:
                    targets.append(os.path.join(raw, name))
        else:
            targets.append(raw)
    return targets


def main(argv: List[str] | None = None) -> int:
    parser = argparse.ArgumentParser(
        description="Analyze BGM audio files and generate <stem>.beats.json beat maps."
    )
    parser.add_argument(
        "paths",
        nargs="*",
        help="Audio file(s) or directory to analyze (default: templates/_assets/bgm/)",
    )
    parser.add_argument(
        "--style",
        default="",
        help="Optional style label stored in BeatMap (default: inferred from filename)",
    )
    parser.add_argument(
        "-v", "--verbose",
        action="store_true",
        help="Enable verbose analyzer logging",
    )
    args = parser.parse_args(argv)

    logging.basicConfig(
        level=logging.INFO if args.verbose else logging.WARNING,
        format="%(levelname)s %(name)s: %(message)s",
    )

    targets = _collect_targets(args.paths)
    if not targets:
        print("No audio files found to analyze.", file=sys.stderr)
        return 1

    for path in targets:
        stem = os.path.splitext(os.path.basename(path))[0].lower()
        style = args.style or STYLE_BY_STEM.get(stem, "esports")
        bm = audio_beats.analyze_track_beats(path, style=style)
        out_json = audio_beats.save_beat_map(path, bm)
        drops_str = ", ".join(f"{d:.2f}s" for d in bm.drops)
        print(
            f"{os.path.basename(path):16s} | dur={bm.duration_sec:6.2f}s | "
            f"bpm={bm.bpm:6.2f} | offset={bm.beat_offset:5.3f}s | "
            f"bar={bm.bar_sec:5.3f}s | best_drop={bm.best_drop_sec:6.2f}s | "
            f"drops=[{drops_str}] -> {os.path.basename(out_json)}"
        )

    return 0


if __name__ == "__main__":
    raise SystemExit(main())

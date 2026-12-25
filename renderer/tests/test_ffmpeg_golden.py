"""M0 Golden snapshots for FFmpeg filtergraphs across all 5 templates x 3 fixtures.

Run with ``UPDATE_GOLDEN=1`` to regenerate snapshots under
``testdata/golden/ffmpeg_plans/``. Used as a strict regression gate for the
M2-C2 ``renderer/ffmpeg/`` refactor (diff must be empty).
"""

from __future__ import annotations

import json
import os
import sys
import unittest
from typing import Any, Dict, List
from unittest import mock

REPO_ROOT = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
RENDERER_DIR = os.path.join(REPO_ROOT, "renderer")
TEMPLATES_DIR = os.path.join(REPO_ROOT, "templates")
GOLDEN_DIR = os.path.join(REPO_ROOT, "testdata", "golden", "ffmpeg_plans")

if RENDERER_DIR not in sys.path:
    sys.path.insert(0, RENDERER_DIR)

import audio_beats  # noqa: E402
import compositor  # noqa: E402
import ffmpeg.audio as ffmpeg_audio  # noqa: E402
import templates  # noqa: E402

SHIPPED_TEMPLATE_IDS = (
    "cinema-combat-16x9",
    "combat-rush-9x16",
    "phonk-montage-9x16",
    "pro-cast-16x9",
    "vertical-hype-9x16",
)

FIXTURES: Dict[str, Dict[str, Any]] = {
    "single_skillshot": {
        "clip_paths": ["/fixture/clips/clip-01.mp4"],
        "clip_durations": [14.5],
        "labels": ["SKILLSHOT KILL"],
        "peaks": [9.2],
        "clip_events": [
            [
                {"sec": 6.4, "type": "cast", "role": "setup", "weight": 3.5},
                {"sec": 9.2, "type": "kill", "role": "climax", "weight": 7.0},
            ]
        ],
        "clip_scores": [74.0],
        "clip_types": ["skillshot_kill"],
        "has_callouts": [True],
        "quality": "social",
    },
    "multi_rampage_teamfight": {
        "clip_paths": [
            "/fixture/clips/clip-01.mp4",
            "/fixture/clips/clip-02.mp4",
            "/fixture/clips/clip-03.mp4",
        ],
        "clip_durations": [22.0, 16.0, 15.0],
        "labels": ["RAMPAGE", "TEAMFIGHT", "CLUTCH KILL"],
        "peaks": [16.4, 10.5, 9.8],
        "clip_events": [
            [
                {"sec": 8.0, "type": "kill", "role": "climax", "weight": 5.0},
                {"sec": 11.2, "type": "kill", "role": "climax", "weight": 5.0},
                {"sec": 13.8, "type": "kill", "role": "climax", "weight": 5.0},
                {"sec": 16.4, "type": "kill", "role": "climax", "weight": 7.0},
            ],
            [
                {"sec": 7.0, "type": "kill", "role": "climax", "weight": 5.0},
                {"sec": 10.5, "type": "kill", "role": "climax", "weight": 6.0},
            ],
            [
                {"sec": 7.2, "type": "low_hp", "role": "setup", "weight": 3.0},
                {"sec": 9.8, "type": "kill", "role": "climax", "weight": 6.0},
            ],
        ],
        "clip_scores": [105.0, 52.0, 60.0],
        "clip_types": ["rampage", "teamfight", "clutch_kill"],
        "has_callouts": [True, True, True],
        "quality": "high",
    },
    "fallback_no_events": {
        "clip_paths": [
            "/fixture/clips/clip-01.mp4",
            "/fixture/clips/clip-02.mp4",
        ],
        "clip_durations": [12.0, 13.5],
        "labels": ["DOUBLE KILL", "HERO KILL"],
        "peaks": [7.5, 8.1],
        "clip_events": [[], []],
        "clip_scores": [48.0, 35.0],
        "clip_types": ["double_kill", "solo_kill"],
        "has_callouts": [False, False],
        "quality": "social",
    },
}


def _normalize_repo_paths(value: Any) -> Any:
    if isinstance(value, str):
        return value.replace(REPO_ROOT, "<REPO>")
    if isinstance(value, list):
        return [_normalize_repo_paths(v) for v in value]
    if isinstance(value, tuple):
        return [_normalize_repo_paths(v) for v in value]
    if isinstance(value, dict):
        return {k: _normalize_repo_paths(v) for k, v in value.items()}
    return value


def _build_snapshot(template_id: str, fixture_id: str) -> Dict[str, Any]:
    tpl = templates.load_template(template_id, TEMPLATES_DIR)
    fx = FIXTURES[fixture_id]
    n = len(fx["clip_paths"])

    intro_png = "/fixture/assets/intro.png" if tpl.intro.enabled else None
    outro_png = "/fixture/assets/outro.png" if tpl.outro.enabled else None
    badge_pngs = ["/fixture/assets/badge-%02d.png" % (i + 1) for i in range(n)] if tpl.badge.enabled else None
    callout_pngs = (
        [
            ("/fixture/assets/callout-%02d.png" % (i + 1)) if has_co else None
            for i, has_co in enumerate(fx["has_callouts"])
        ]
        if tpl.callout.enabled
        else None
    )
    headline_png = "/fixture/assets/headline.png" if tpl.headline.enabled else None
    fg_frame_png = (
        "/fixture/assets/fg_frame.png"
        if (tpl.effects.fg_frame and tpl.layout.mode == "blur_pad" and not tpl.headline.enabled)
        else None
    )
    watermark_png = "/fixture/assets/watermark.png" if tpl.watermark.enabled else None
    bgm_path = compositor.resolve_bgm_path(tpl, None, templates_dir=TEMPLATES_DIR)

    with mock.patch.object(ffmpeg_audio, "_has_ffmpeg_filter", return_value=True), \
         mock.patch.dict(os.environ, {"FFMPEG_THREADS": ""}, clear=False):
        if tpl.editing.mode != "none":
            beat_map = audio_beats.load_beat_map(bgm_path) if bgm_path else None
            sfx_wav = "/fixture/assets/montage-sfx.wav" if tpl.editing.impact_sfx else None
            plan = compositor.build_montage_plan(
                tpl,
                fx["clip_paths"],
                fx["clip_durations"],
                fx["labels"],
                fx["peaks"],
                "/fixture/out/final.mp4",
                intro_png=intro_png,
                outro_png=outro_png,
                badge_pngs=badge_pngs,
                callout_pngs=callout_pngs,
                watermark_png=watermark_png,
                headline_png=headline_png,
                fg_frame_png=fg_frame_png,
                bgm_path=bgm_path,
                sfx_wav_path=sfx_wav,
                beat_map=beat_map,
                clip_events=fx["clip_events"],
                clip_scores=fx["clip_scores"],
                clip_types=fx["clip_types"],
                quality=fx["quality"],
            )
            payload: Dict[str, Any] = {
                "template_id": template_id,
                "fixture_id": fixture_id,
                "plan_kind": "montage",
                "expected_duration": plan.expected_duration,
                "recommended_poster_sec": plan.recommended_poster_sec,
                "bpm": plan.bpm,
                "bgm_stitched": plan.bgm_stitched,
                "hook_end": plan.hook_end,
                "hit_times": plan.hit_times,
                "drop_times": plan.drop_times,
                "micro_hit_times": plan.micro_hit_times,
                "whoosh_times": plan.whoosh_times,
                "buildup_speeds": plan.buildup_speeds,
                "badge_windows": [list(w) for w in plan.badge_windows],
                "callout_windows": [list(w) for w in plan.callout_windows],
                "graph": plan.graph,
                "cmd": plan.cmd,
            }
        else:
            clip_peaks: List[Any] = [
                (fx["peaks"][i] if fx["clip_events"][i] else None) for i in range(n)
            ]
            plan = compositor.build_compose_plan(
                tpl,
                fx["clip_paths"],
                fx["clip_durations"],
                fx["labels"],
                "/fixture/out/final.mp4",
                intro_png=intro_png,
                outro_png=outro_png,
                badge_pngs=badge_pngs,
                callout_pngs=callout_pngs,
                watermark_png=watermark_png,
                headline_png=headline_png,
                fg_frame_png=fg_frame_png,
                bgm_path=bgm_path,
                clip_scores=fx["clip_scores"],
                clip_peaks=clip_peaks,
                quality=fx["quality"],
            )
            payload = {
                "template_id": template_id,
                "fixture_id": fixture_id,
                "plan_kind": "compose",
                "expected_duration": plan.expected_duration,
                "recommended_poster_sec": plan.recommended_poster_sec,
                "headline_window": list(plan.headline_window) if plan.headline_window else None,
                "has_watermark": plan.has_watermark,
                "badge_windows": [list(w) for w in plan.badge_windows],
                "callout_windows": [list(w) for w in plan.callout_windows],
                "graph": plan.graph,
                "cmd": plan.cmd,
            }
    return _normalize_repo_paths(payload)


class FFmpegGoldenTests(unittest.TestCase):
    maxDiff = None

    def test_all_shipped_templates_match_ffmpeg_golden(self) -> None:
        update = os.environ.get("UPDATE_GOLDEN") == "1"
        if update:
            os.makedirs(GOLDEN_DIR, exist_ok=True)

        expected_files = set()
        for tid in SHIPPED_TEMPLATE_IDS:
            for fid in sorted(FIXTURES.keys()):
                with self.subTest(template=tid, fixture=fid):
                    got = _build_snapshot(tid, fid)
                    got_text = json.dumps(got, ensure_ascii=False, indent=2, sort_keys=True) + "\n"
                    fname = "%s__%s.json" % (tid, fid)
                    expected_files.add(fname)
                    golden_path = os.path.join(GOLDEN_DIR, fname)
                    if update:
                        with open(golden_path, "w", encoding="utf-8") as fh:
                            fh.write(got_text)
                        continue
                    self.assertTrue(
                        os.path.isfile(golden_path),
                        "Missing FFmpeg golden %s (run UPDATE_GOLDEN=1 to generate)" % golden_path,
                    )
                    with open(golden_path, "r", encoding="utf-8") as fh:
                        want_text = fh.read()
                    self.assertEqual(got_text, want_text)

        if not update:
            actual_files = {
                name for name in os.listdir(GOLDEN_DIR) if name.endswith(".json")
            }
            self.assertEqual(
                actual_files,
                expected_files,
                "Orphan or missing FFmpeg golden files in %s" % GOLDEN_DIR,
            )


if __name__ == "__main__":
    unittest.main()

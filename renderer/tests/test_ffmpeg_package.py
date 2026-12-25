"""Unit tests for the modular renderer/ffmpeg/ package (M2-C2)."""

from __future__ import annotations

import os
import sys
import unittest
from dataclasses import replace

REPO_ROOT = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
RENDERER_DIR = os.path.join(REPO_ROOT, "renderer")
TEMPLATES_DIR = os.path.join(REPO_ROOT, "templates")

if RENDERER_DIR not in sys.path:
    sys.path.insert(0, RENDERER_DIR)

import templates  # noqa: E402
from ffmpeg import (  # noqa: E402
    InputRegistry,
    MontageSegmenter,
    StandardSegmenter,
    finalize_ffmpeg_cmd,
    select_segmenter,
)


class FFmpegPackageUnitTests(unittest.TestCase):
    def test_input_registry_allocates_monotonic_indices(self) -> None:
        reg = InputRegistry()
        i0 = reg.add_file("/a.mp4")
        i1, i2 = reg.add_still_with_silence("/intro.png", 2.0, 60, "片头")
        i3 = reg.add_trimmed_file("/b.mp4", 1.5, 4.0)
        self.assertEqual((i0, i1, i2, i3), (0, 1, 2, 3))
        self.assertEqual(reg.next_index, 4)
        self.assertIn("anullsrc=r=48000:cl=stereo", reg.cmd)

        with self.assertRaises(ValueError):
            reg.add_still_with_silence(None, 2.0, 60, "片头")

    def test_select_segmenter_depends_solely_on_editing_mode(self) -> None:
        base_montage = templates.load_template("cinema-combat-16x9", TEMPLATES_DIR)
        base_standard = templates.load_template("vertical-hype-9x16", TEMPLATES_DIR)

        self.assertIsInstance(select_segmenter(base_montage), MontageSegmenter)
        self.assertIsInstance(select_segmenter(base_standard), StandardSegmenter)

        # Flip editing.mode on the same template IDs — strategy MUST follow editing.mode, never template.id.
        montage_forced_none = replace(base_montage, editing=replace(base_montage.editing, mode="none"))
        standard_forced_montage = replace(base_standard, editing=replace(base_standard.editing, mode="montage"))
        self.assertIsInstance(select_segmenter(montage_forced_none), StandardSegmenter)
        self.assertIsInstance(select_segmenter(standard_forced_montage), MontageSegmenter)

    def test_finalize_ffmpeg_cmd_attaches_graph_and_encode_flags(self) -> None:
        reg = InputRegistry()
        reg.add_file("/clip.mp4")
        cmd, graph = finalize_ffmpeg_cmd(
            reg,
            ["[0:v]null[vout]", "[0:a]anull[aout]"],
            fps=60,
            preset="veryfast",
            encode_args=["-crf", "23"],
            out_path="/out.mp4",
        )
        self.assertEqual(graph, "[0:v]null[vout];[0:a]anull[aout]")
        self.assertIn("-filter_complex", cmd)
        self.assertIn("-g", cmd)
        self.assertEqual(cmd[cmd.index("-g") + 1], "120")
        self.assertEqual(cmd[-1], "/out.mp4")
        # Does not mutate registry.cmd in place
        self.assertNotIn("-filter_complex", reg.cmd)

    def test_legacy_compositor_filters_file_removed(self) -> None:
        self.assertFalse(
            os.path.exists(os.path.join(RENDERER_DIR, "compositor_filters.py")),
            "obsolete renderer/compositor_filters.py must be deleted after M2-C2 refactor",
        )


if __name__ == "__main__":
    unittest.main()

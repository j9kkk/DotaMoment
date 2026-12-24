"""Unit tests for renderer/cover.py (pure metadata helpers + real Pillow JPEG output)."""
import os
import shutil
import sys
import tempfile
import unittest
from unittest import mock

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))

import cover  # noqa: E402
import templates  # noqa: E402

try:
    from PIL import Image, ImageStat  # noqa: E402
    HAVE_PIL = True
except ImportError:
    Image = ImageStat = None
    HAVE_PIL = False


def _shipped_templates():
    root = templates.default_templates_dir()
    return (
        templates.load_template("cinema-combat-16x9", root),
        templates.load_template("vertical-hype-9x16", root),
        root,
    )


def _sample_highlights(clips=None, **overrides):
    data = {
        "match_id": 8123456789,
        "steam32_id": 123456789,
        "hero_name": "npc_dota_hero_nevermore",
        "hero_cn": "影魔",
        "kills": 18,
        "deaths": 2,
        "assists": 9,
        "win": True,
        "clips": clips if clips is not None else [
            {"id": "clip-1", "type": "double_kill", "label": "DOUBLE KILL", "score": 48},
            {"id": "clip-2", "type": "buyback_turnaround", "label": "BUYBACK TURNAROUND", "score": 65},
            {"id": "clip-3", "type": "teamfight", "label": "TEAMFIGHT", "score": 45},
        ],
    }
    data.update(overrides)
    return data


class CoverMetadataTests(unittest.TestCase):
    def test_cover_dimensions_16x9_and_9x16(self):
        t16, t916, _root = _shipped_templates()
        self.assertEqual(cover.cover_dimensions(t16), (1280, 720))
        self.assertEqual(cover.cover_dimensions(t916), (1080, 1920))
        self.assertEqual(cover.cover_dimensions(None), (1280, 720))

    def test_select_top_highlight_picks_highest_score_and_ties_first(self):
        cn, raw = cover.select_top_highlight(_sample_highlights())
        self.assertEqual(cn, "买活反杀")
        self.assertEqual(raw, "BUYBACK TURNAROUND")

        # Ties pick the first clip with the top score.
        tied = _sample_highlights(clips=[
            {"id": "clip-1", "type": "roshan_wipe", "label": "ROSHAN WIPE", "score": 70},
            {"id": "clip-2", "type": "buyback_turnaround", "label": "BUYBACK TURNAROUND", "score": 70},
        ])
        self.assertEqual(cover.select_top_highlight(tied), ("肉山团灭", "ROSHAN WIPE"))

        # Clutch kill fallback via type when label is absent.
        clutch = _sample_highlights(clips=[
            {"id": "clip-1", "type": "clutch_kill", "score": 55},
        ])
        self.assertEqual(cover.select_top_highlight(clutch), ("残血反杀", "CLUTCH KILL"))

        # Empty clips fall back cleanly.
        self.assertEqual(cover.select_top_highlight({"clips": []}), ("高光时刻", "HIGHLIGHT"))

        # SSOT label_cn takes priority over local dictionary lookup.
        ssot = _sample_highlights(clips=[
            {"id": "clip-1", "type": "clutch_interrupt", "label": "CLUTCH INTERRUPT",
             "label_cn": "史诗断大", "score": 88, "summary": "精准打断谜团黑洞扭转团战"},
        ])
        self.assertEqual(cover.select_top_highlight(ssot), ("史诗断大", "CLUTCH INTERRUPT"))

        # Fallback dictionary handles new Stage B scenes when label_cn absent.
        for typ, expected_cn in (("clutch_interrupt", "极限断大"), ("tp_countergank", "千里支援")):
            res = cover.select_top_highlight(_sample_highlights(clips=[
                {"id": "c1", "type": typ, "score": 60},
            ]))
            self.assertEqual(res[0], expected_cn)

    def test_build_cover_metadata_extracts_fields_and_options(self):
        t16, _t916, root = _shipped_templates()
        meta = cover.build_cover_metadata(
            _sample_highlights(),
            t16,
            render_options={"custom_tag": "抖音@刀塔老哥", "watermark": True},
            templates_dir=root,
        )
        self.assertEqual((meta["width"], meta["height"]), (1280, 720))
        self.assertFalse(meta["is_vertical"])
        self.assertEqual(meta["hero_cn"], "影魔")
        self.assertEqual(meta["hero_slug"], "nevermore")
        self.assertIsNotNone(meta["portrait_path"])
        self.assertTrue(meta["portrait_path"].endswith("nevermore.png"))
        self.assertEqual(meta["top_title_cn"], "买活反杀")
        self.assertEqual(meta["kda"], "18 / 2 / 9")
        self.assertEqual(meta["result_cn"], "胜利")
        self.assertEqual(meta["clip_count"], 3)
        self.assertEqual(meta["custom_tag"], "抖音@刀塔老哥")
        self.assertTrue(meta["watermark_enabled"])
        self.assertEqual(meta["top_summary"], "")

        meta_sum = cover.build_cover_metadata(
            _sample_highlights(clips=[
                {"id": "clip-1", "type": "tp_countergank", "label": "TP COUNTERGANK",
                 "label_cn": "千里支援", "score": 78, "summary": "TP落地反打双杀带走敌方双核"},
            ]),
            t16, templates_dir=root,
        )
        self.assertEqual(meta_sum["top_title_cn"], "千里支援")
        self.assertEqual(meta_sum["top_summary"], "TP落地反打双杀带走敌方双核")

    def test_generate_cover_returns_none_gracefully_on_empty_dest_or_missing_pil(self):
        t16, _t916, root = _shipped_templates()
        with self.assertLogs("cover", level="WARNING"):
            self.assertIsNone(cover.generate_cover(_sample_highlights(), t16, "", templates_dir=root))

        with mock.patch.object(cover, "Image", None):
            with self.assertLogs("cover", level="WARNING"):
                self.assertIsNone(
                    cover.generate_cover(
                        _sample_highlights(), t16, "/tmp/should-not-write.jpg", templates_dir=root
                    )
                )


@unittest.skipUnless(HAVE_PIL, "Pillow not installed")
class CoverRenderTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.mkdtemp(prefix="cover-test-")
        self.t16, self.t916, self.tpl_dir = _shipped_templates()

    def tearDown(self):
        shutil.rmtree(self.tmp, ignore_errors=True)

    def _assert_valid_jpeg(self, path, expected_size):
        self.assertIsNotNone(path)
        self.assertTrue(os.path.isfile(path))
        self.assertGreater(os.path.getsize(path), 4096)
        with open(path, "rb") as fh:
            self.assertEqual(fh.read(2), b"\xff\xd8", "output must start with JPEG SOI marker")
        with Image.open(path) as img:
            self.assertEqual(img.format, "JPEG")
            self.assertEqual(img.mode, "RGB")
            self.assertEqual(img.size, expected_size)
            # Non-flat image check (visual elements actually rendered)
            stddev = ImageStat.Stat(img).stddev
            self.assertGreater(sum(stddev), 15.0)

    def test_generate_cover_16x9_valid_jpeg(self):
        dest = os.path.join(self.tmp, "sub", "cover-16x9.jpg")
        out = cover.generate_cover(
            _sample_highlights(),
            self.t16,
            dest,
            render_options={"custom_tag": "B站@刀塔老哥", "watermark": True},
            templates_dir=self.tpl_dir,
        )
        self.assertEqual(out, dest)
        self._assert_valid_jpeg(out, (1280, 720))

    def test_generate_cover_9x16_valid_jpeg(self):
        dest = os.path.join(self.tmp, "cover-9x16.jpg")
        out = cover.generate_cover(
            _sample_highlights(win=False, clips=[
                {"id": "clip-1", "type": "roshan_wipe", "label": "ROSHAN WIPE", "score": 70},
            ]),
            self.t916,
            dest,
            render_options={"custom_tag": "抖音@刀塔老哥", "watermark": True},
            templates_dir=self.tpl_dir,
        )
        self.assertEqual(out, dest)
        self._assert_valid_jpeg(out, (1080, 1920))

    def test_generate_cover_with_poster_background(self):
        poster = os.path.join(self.tmp, "poster.jpg")
        # Create a real colourful source poster frame
        bg = Image.new("RGB", (1920, 1080), (40, 80, 140))
        bg.save(poster, format="JPEG", quality=85)

        dest = os.path.join(self.tmp, "cover-from-poster.jpg")
        out = cover.generate_cover(
            _sample_highlights(),
            self.t16,
            dest,
            templates_dir=self.tpl_dir,
            poster_path=poster,
        )
        self._assert_valid_jpeg(out, (1280, 720))

    def test_generate_cover_missing_portrait_and_corrupt_poster_degrade_gracefully(self):
        corrupt_poster = os.path.join(self.tmp, "corrupt.jpg")
        with open(corrupt_poster, "wb") as fh:
            fh.write(b"not-a-valid-jpeg")

        dest = os.path.join(self.tmp, "cover-fallback.jpg")
        with self.assertLogs("cover", level="WARNING"):
            out = cover.generate_cover(
                _sample_highlights(
                    hero_name="npc_dota_hero_unknown_xyz",
                    hero_cn="",
                    kills=None,
                    deaths=None,
                    assists=None,
                    win=None,
                    clips=[],
                ),
                self.t16,
                dest,
                templates_dir=self.tpl_dir,
                poster_path=corrupt_poster,
            )
        self._assert_valid_jpeg(out, (1280, 720))

    def test_generate_cover_renders_all_three_phase4_highlight_titles(self):
        for typ, label in (
            ("buyback_turnaround", "BUYBACK TURNAROUND"),
            ("roshan_wipe", "ROSHAN WIPE"),
            ("clutch_kill", "CLUTCH KILL"),
        ):
            dest = os.path.join(self.tmp, "%s.jpg" % typ)
            out = cover.generate_cover(
                _sample_highlights(clips=[
                    {"id": "clip-1", "type": typ, "label": label, "score": 65},
                ]),
                self.t16,
                dest,
                templates_dir=self.tpl_dir,
            )
            self._assert_valid_jpeg(out, (1280, 720))

    def test_generate_cover_with_top_summary_subtitle_landscape_and_portrait(self):
        hl = _sample_highlights(clips=[
            {
                "id": "clip-1",
                "type": "clutch_interrupt",
                "label": "CLUTCH INTERRUPT",
                "label_cn": "极限断大",
                "score": 85,
                "summary": "秒断谜团黑洞，一波反打团灭对手",
            },
        ])
        out16 = cover.generate_cover(
            hl, self.t16, os.path.join(self.tmp, "sum-16x9.jpg"),
            templates_dir=self.tpl_dir,
        )
        self._assert_valid_jpeg(out16, (1280, 720))
        out916 = cover.generate_cover(
            hl, self.t916, os.path.join(self.tmp, "sum-9x16.jpg"),
            templates_dir=self.tpl_dir,
        )
        self._assert_valid_jpeg(out916, (1080, 1920))

    def test_generate_cover_best_effort_on_internal_font_error(self):
        dest = os.path.join(self.tmp, "fail-cover.jpg")
        with mock.patch.object(cover.compositor, "find_font", side_effect=RuntimeError("no font")):
            with self.assertLogs("cover", level="WARNING"):
                out = cover.generate_cover(
                    _sample_highlights(), self.t16, dest, templates_dir=self.tpl_dir
                )
        self.assertIsNone(out)
        self.assertFalse(os.path.exists(dest))


if __name__ == "__main__":
    unittest.main()

"""Compositor tests: pure filtergraph/timeline checks + real FFmpeg renders."""
import dataclasses
import io
import json
import os
import shutil
import statistics
import subprocess
import sys
import tempfile
import unittest

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))

import compositor  # noqa: E402
import montage  # noqa: E402
import templates  # noqa: E402
from compositor import (  # noqa: E402
    QUALITY_HIGH, QUALITY_SOCIAL, Segment, badge_windows, body_window,
    build_compose_plan, build_timeline, card_context, compose_template,
    format_text, hero_display_name, overlay_xy, quality_encode_args,
    render_badge_png, render_card_png, render_headline_png,
    render_watermark_png, resolve_bgm_path, resolve_watermark_text,
    watermark_overlay_xy, wrap_text,
)
try:
    from PIL import Image, ImageDraw, ImageFont  # noqa: E402
    HAVE_PIL = True
except ImportError:
    Image = ImageDraw = ImageFont = None
    HAVE_PIL = False

HAVE_FFMPEG = shutil.which("ffmpeg") and shutil.which("ffprobe")


def shipped_templates():
    root = templates.default_templates_dir()
    base16 = templates.load_template("cinema-combat-16x9", root)
    # Build a clean classic 16:9 fixture with intro/outro enabled for non-montage filtergraph assertions.
    t16 = dataclasses.replace(
        base16,
        id="esports-clean-16x9",
        intro=templates.Card(
            enabled=True, duration_sec=2.5,
            title_template="{hero_cn} · 高光时刻",
            subtitle_template="{kda} · MATCH {match_id}",
            style="classic",
        ),
        outro=templates.Card(
            enabled=True, duration_sec=2.0,
            title_template="本局战绩",
            subtitle_template="{clip_count} 段高光 · MATCH {match_id}",
            style="classic",
        ),
        transition=templates.Transition(type="fade", duration_sec=0.6),
        badge=templates.Badge(
            enabled=True, position="top_right", margin_x=64, margin_y=56,
            accent_color="#ffb020", style="pill", animate="none", bilingual=False,
        ),
        watermark=templates.Watermark(
            enabled=False, text="DotaMoment", position="bottom_right",
            margin_x=36, margin_y=28, opacity=0.65,
        ),
        audio=templates.Audio(bgm_file="", bgm_volume=0.25, duck_game_volume=1.0),
        effects=templates.Effects(),
        editing=templates.Editing(),
    )
    return (t16, templates.load_template("vertical-hype-9x16", root))


def _headline_template_fixture():
    root = templates.default_templates_dir()
    base = templates.load_template("vertical-hype-9x16", root)
    return dataclasses.replace(
        base,
        id="douyin-headline-9x16",
        intro=templates.Card(
            enabled=True, duration_sec=1.5,
            title_template="{hero_cn}", subtitle_template="{kda}",
        ),
        outro=templates.Card(
            enabled=True, duration_sec=1.8,
            title_template="战绩回顾", subtitle_template="{kda}",
        ),
        transition=templates.Transition(type="fade", duration_sec=0.4),
        headline=templates.Headline(
            enabled=True,
            top_title_template="{hero_cn} 天秀集锦",
            top_subtitle_template="{result_cn} · {kda}",
            bottom_stats_template="{hero_cn} · {kda} · MATCH {match_id}",
            accent_color="#ffbe0b",
            style="classic",
        ),
    )


class TextHelperTests(unittest.TestCase):
    def test_hero_display_name(self):
        self.assertEqual(hero_display_name("npc_dota_hero_antimage"), "Antimage")
        self.assertEqual(hero_display_name("npc_dota_hero_queenofpain"), "Queenofpain")
        self.assertEqual(hero_display_name("npc_dota_hero_phantom_assassin"), "Phantom Assassin")
        self.assertEqual(hero_display_name(""), "")

    def test_format_text_placeholders(self):
        ctx = card_context({"hero_name": "npc_dota_hero_antimage", "match_id": 9115058345}, 2)
        self.assertEqual(ctx["hero_name"], "Antimage")
        self.assertEqual(format_text("{hero_name} · MATCH {match_id}", ctx),
                         "Antimage · MATCH 9115058345")
        self.assertEqual(format_text("unknown {nope} placeholder", ctx), "unknown  placeholder")
        self.assertEqual(format_text("", ctx), "")
        self.assertEqual(format_text("literal { broken", ctx), "literal { broken")

    @unittest.skipUnless(HAVE_PIL, "Pillow not installed")
    def test_wrap_text_breaks_long_lines(self):
        font = compositor.load_font(compositor.find_font(True), 40)
        draw = ImageDraw.Draw(Image.new("RGB", (10, 10)))
        lines = wrap_text(draw, "A" * 200, font, 400)
        self.assertGreater(len(lines), 1)
        self.assertEqual("".join(lines), "A" * 200)


class TimelineTests(unittest.TestCase):
    def test_build_timeline_offsets_accumulate(self):
        starts, total = build_timeline([10.0, 10.0, 10.0], 0.5)
        self.assertEqual(starts, [0.0, 9.5, 19.0])
        self.assertAlmostEqual(total, 29.0, places=3)

    def test_build_timeline_rejects_empty_and_short_segments(self):
        with self.assertRaises(ValueError):
            build_timeline([], 0.5)
        with self.assertRaises(ValueError):
            build_timeline([0.2, 10.0], 0.5)
        with self.assertRaises(ValueError):
            build_timeline([10.0, 10.0], -1)
        # the xfade tail segment is also a transition input and must be long enough
        with self.assertRaises(ValueError):
            build_timeline([2.5, 0.3], 0.6)
        # a single-segment timeline never xfades, so its duration is unconstrained
        self.assertEqual(build_timeline([0.3], 0.6), ([0.0], 0.3))

    def test_badge_windows_are_contiguous_and_half_open(self):
        segs = [Segment("clip", 0, 1, 2.0, 0), Segment("clip", 2, 3, 2.0, 1)]
        starts, total = build_timeline([2.0, 2.0], 0.6)
        windows = badge_windows(segs, starts, total, 0.6)
        self.assertEqual(windows, [(0, (0.0, 1.7)), (1, (1.7, 3.4))])
        for t in (0.0, 0.8, 1.699, 1.701, 2.5, 3.399):
            self.assertEqual(sum(1 for _i, (a, b) in windows if a <= t < b), 1, "t=%s" % t)

    def test_badge_windows_skip_intro_and_outro_only_time(self):
        segs = [
            Segment("intro", 0, 1, 2.5),
            Segment("clip", 2, 3, 2.0, 0),
            Segment("clip", 4, 5, 2.0, 1),
            Segment("outro", 6, 7, 2.0),
        ]
        starts, total = build_timeline([2.5, 2.0, 2.0, 2.0], 0.6)
        self.assertEqual(starts, [0.0, 1.9, 3.3, 4.7])
        self.assertAlmostEqual(total, 6.7, places=3)
        windows = badge_windows(segs, starts, total, 0.6)
        self.assertEqual(windows, [(0, (2.2, 3.6)), (1, (3.6, 5.0))])
        # no badge during the intro card, the intro->clip0 first half, or the outro
        for t in (0.0, 1.0, 2.1, 5.1, 6.0):
            self.assertEqual(sum(1 for _i, (a, b) in windows if a <= t < b), 0, "t=%s" % t)
        for t in (2.25, 2.8, 3.59, 3.61, 4.2, 4.99):
            self.assertEqual(sum(1 for _i, (a, b) in windows if a <= t < b), 1, "t=%s" % t)


class FilterPlanTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.t16, cls.t916 = shipped_templates()

    def _plan(self, template, labels=("TRIPLE KILL", "RAMPAGE"), durations=(2.0, 2.0), **kw):
        assets = {
            "intro_png": "/tmp/intro.png",
            "outro_png": "/tmp/outro.png",
            "badge_pngs": ["/tmp/b%d.png" % i for i in range(len(labels))],
            "bgm_path": template.bgm_path(),
        }
        assets.update(kw)
        return build_compose_plan(
            template, ["/tmp/c%d.mp4" % i for i in range(len(labels))],
            list(durations), list(labels), "/tmp/out.mp4", **assets)

    def test_16x9_fit_plan_has_intro_clips_outro_and_gated_badges(self):
        plan = self._plan(self.t16)
        self.assertAlmostEqual(plan.expected_duration, 6.7, places=3)
        self.assertEqual(plan.badge_windows, [(0, 2.2, 3.6), (1, 3.6, 5.0)])
        graph = plan.graph
        self.assertIn("scale=1920:1080:force_original_aspect_ratio=decrease", graph)
        self.assertIn("pad=1920:1080:(ow-iw)/2:(oh-ih)/2:color=black", graph)
        self.assertNotIn("gblur", graph)
        self.assertNotIn("drawtext", graph)
        self.assertIn("xfade=transition=fade:duration=0.600:offset=1.900", graph)
        self.assertIn("xfade=transition=fade:duration=0.600:offset=3.300", graph)
        self.assertIn("xfade=transition=fade:duration=0.600:offset=4.700", graph)
        self.assertEqual(graph.count("acrossfade=d=0.600"), 3)
        self.assertIn("overlay=x=W-w-64:y=56:enable='gte(t\\,2.200)*lt(t\\,3.600)'", graph)
        self.assertIn("overlay=x=W-w-64:y=56:enable='gte(t\\,3.600)*lt(t\\,5.000)'", graph)
        self.assertIn("scale=out_range=tv,format=yuv420p[vout]", graph)
        cmd = plan.cmd
        self.assertEqual(cmd[0], "ffmpeg")
        self.assertEqual(cmd.count("-i"), 8)           # intro v+a, 2 clips, outro v+a, 2 badges
        self.assertIn("libx264", cmd)
        self.assertIn("aac", cmd)
        self.assertIn("+faststart", cmd)
        self.assertEqual(cmd[cmd.index("-r") + 1], "60")
        self.assertEqual(cmd[-1], "/tmp/out.mp4")

    def test_9x16_blur_pad_plan_and_bottom_badge(self):
        plan = self._plan(self.t916, durations=(2.0, 2.0))
        self.assertAlmostEqual(plan.expected_duration, 6.5, places=3)
        self.assertEqual(plan.badge_windows, [(0, 1.75, 3.25), (1, 3.25, 4.75)])
        graph = plan.graph
        self.assertIn("split=2", graph)
        self.assertIn("crop=iw*0.6200:ih:iw*(1-0.6200)/2:0", graph)
        self.assertIn("gblur=sigma=7.00", graph)       # blur_sigma 28 at 1/4 resolution
        self.assertIn("overlay=x=(W-w)/2:y=(H-h)*0.5000", graph)
        self.assertIn("overlay=x=(W-w)/2:y=H-h-260", graph)
        self.assertIn("xfade=transition=fade:duration=0.500:offset=1.500", graph)
        self.assertEqual(plan.cmd[plan.cmd.index("-r") + 1], "60")

    def test_9x16_blur_pad_only_applies_to_clip_segments(self):
        """Intro/outro cards are full-canvas PNGs: no crop/zoom/blur chains."""
        plan = self._plan(self.t916, durations=(2.0, 2.0))
        parts = plan.graph.split(";")
        # input layout: intro v=0/a=1, clip0=2, clip1=3, outro v=4/a=5, badges 6/7
        intro = [p for p in parts if p.startswith("[0:v]")]
        outro = [p for p in parts if p.startswith("[4:v]")]
        clip0 = [p for p in parts if p.startswith("[2:v]")]
        clip1 = [p for p in parts if p.startswith("[3:v]")]
        self.assertEqual(len(intro), 1)
        self.assertEqual(len(outro), 1)
        for name, chain in (("intro", intro[0]), ("outro", outro[0])):
            self.assertNotIn("gblur", chain, name)
            self.assertNotIn("crop=iw*", chain, name)
            self.assertNotIn("split=2", chain, name)
            self.assertIn("fps=60", chain)
            self.assertIn("scale=1080:1920:flags=lanczos", chain)
            self.assertIn("setsar=1", chain)
            self.assertIn("format=yuv420p", chain)
        self.assertEqual(len(clip0), 1)
        self.assertEqual(len(clip1), 1)
        for name, chain, tag in (("clip0", clip0[0], "s1"), ("clip1", clip1[0], "s2")):
            self.assertIn("split=2[%sbg][%sfg]" % (tag, tag), chain, name)
            bg = [p for p in parts if p.startswith("[%sbg]" % tag)]
            fg = [p for p in parts if p.startswith("[%sfg]" % tag)]
            self.assertEqual(len(bg), 1, name)
            self.assertEqual(len(fg), 1, name)
            self.assertIn("gblur=sigma=7.00", bg[0], name)
            self.assertIn("crop=iw*0.6200:ih:iw*(1-0.6200)/2:0", fg[0], name)
        self.assertEqual(plan.graph.count("gblur=sigma=7.00"), 2)
        self.assertEqual(plan.graph.count("crop=iw*0.6200"), 2)

    def test_single_clip_without_cards_has_no_xfade(self):
        t = dataclasses.replace(
            self.t16,
            intro=dataclasses.replace(self.t16.intro, enabled=False),
            outro=dataclasses.replace(self.t16.outro, enabled=False))
        plan = self._plan(t, labels=("AEGIS SNATCH",), durations=(3.0,))
        self.assertAlmostEqual(plan.expected_duration, 3.0, places=3)
        self.assertNotIn("xfade", plan.graph)
        self.assertIn("overlay=x=W-w-64:y=56:enable='gte(t\\,0.000)*lt(t\\,3.000)'", plan.graph)
        self.assertEqual(plan.cmd.count("-i"), 2)      # clip (v+a) + badge

    def test_zero_transition_falls_back_to_concat(self):
        t = dataclasses.replace(
            self.t16,
            transition=dataclasses.replace(self.t16.transition, duration_sec=0.0),
            intro=dataclasses.replace(self.t16.intro, enabled=False),
            outro=dataclasses.replace(self.t16.outro, enabled=False))
        plan = self._plan(t, durations=(2.0, 2.0))
        self.assertAlmostEqual(plan.expected_duration, 4.0, places=3)
        self.assertNotIn("xfade", plan.graph)
        self.assertIn("concat=n=2:v=1:a=0", plan.graph)
        self.assertIn("concat=n=2:v=0:a=1", plan.graph)

    def test_bgm_adds_loop_input_and_ducked_mix(self):
        t = dataclasses.replace(
            self.t16,
            audio=dataclasses.replace(self.t16.audio, bgm_file="/music/hype.wav",
                                      bgm_volume=0.4, duck_game_volume=0.6))
        plan = self._plan(t)
        self.assertIn("-stream_loop", plan.cmd)
        self.assertIn("/music/hype.wav", plan.cmd)
        self.assertIn("volume=0.600[agame]", plan.graph)
        self.assertIn("atrim=0:6.700", plan.graph)
        self.assertIn("volume=0.400[abgm]", plan.graph)
        self.assertIn("amix=inputs=2:duration=first:dropout_transition=0:normalize=0[aout]",
                      plan.graph)

    def test_badge_positions(self):
        expected = {
            "top_left": ("64", "56"),
            "top_right": ("W-w-64", "56"),
            "top_center": ("(W-w)/2", "56"),
            "bottom_left": ("64", "H-h-56"),
            "bottom_right": ("W-w-64", "H-h-56"),
            "bottom_center": ("(W-w)/2", "H-h-56"),
        }
        for position, xy in expected.items():
            t = dataclasses.replace(
                self.t16, badge=dataclasses.replace(self.t16.badge, position=position))
            self.assertEqual(overlay_xy(t), xy, position)

    def test_plan_rejects_bad_inputs(self):
        with self.assertRaises(ValueError):
            self._plan(self.t16, labels=("A", "B"), durations=(2.0, 2.0), badge_pngs=["/b0.png"])
        with self.assertRaises(ValueError):
            self._plan(self.t16, intro_png=None)
        with self.assertRaises(ValueError):
            self._plan(self.t16, badge_pngs=None)
        with self.assertRaises(ValueError):
            build_compose_plan(self.t16, ["/a.mp4"], [2.0], ["A", "B"], "/o.mp4",
                               intro_png="/i.png", outro_png="/o.png",
                               badge_pngs=["/b.png"])
        with self.assertRaises(ValueError):
            build_compose_plan(self.t16, ["/a.mp4", "/b.mp4"], [2.0, 2.0], ["A", "B"],
                               "/o.mp4", intro_png="/i.png", outro_png="/o.png",
                               badge_pngs=["/b0.png"])
        with self.assertRaises(ValueError):
            build_compose_plan(self.t16, [], [], [], "/o.mp4")

    def test_quality_tiers_encode_flags(self):
        self.assertEqual(quality_encode_args(QUALITY_HIGH),
                         ["-crf", "20", "-maxrate", "12M", "-bufsize", "24M"])
        self.assertEqual(quality_encode_args(QUALITY_SOCIAL),
                         ["-crf", "23", "-maxrate", "6M", "-bufsize", "12M"])
        with self.assertRaises(ValueError):
            quality_encode_args("ultra4k")
        plan = build_compose_plan(
            self.t16, ["/a.mp4"], [6.0], ["TRIPLE KILL"], "/o.mp4",
            intro_png="/i.png", outro_png="/out.png", badge_pngs=["/b.png"],
            quality=QUALITY_SOCIAL,
        )
        self.assertIn("-level:v", plan.cmd)
        self.assertEqual(plan.cmd[plan.cmd.index("-level:v") + 1], "4.2")
        self.assertIn("-g", plan.cmd)
        self.assertEqual(plan.cmd[plan.cmd.index("-g") + 1], str(self.t16.fps * 2))
        self.assertIn("-keyint_min", plan.cmd)
        self.assertEqual(plan.cmd[plan.cmd.index("-keyint_min") + 1], str(self.t16.fps))

        plan_social = self._plan(self.t16, quality=QUALITY_SOCIAL)
        self.assertEqual(plan_social.cmd[plan_social.cmd.index("-crf") + 1], "23")
        self.assertEqual(plan_social.cmd[plan_social.cmd.index("-maxrate") + 1], "6M")
        self.assertEqual(plan_social.cmd[plan_social.cmd.index("-bufsize") + 1], "12M")

        plan_high = self._plan(self.t16, quality=QUALITY_HIGH)
        self.assertEqual(plan_high.cmd[plan_high.cmd.index("-crf") + 1], "20")
        self.assertEqual(plan_high.cmd[plan_high.cmd.index("-maxrate") + 1], "12M")
        self.assertEqual(plan_high.cmd[plan_high.cmd.index("-bufsize") + 1], "24M")

    def test_watermark_resolution_and_overlay_plan(self):
        ctx_no_tag = card_context({"hero_name": "npc_dota_hero_antimage"}, 2)
        ctx_tag = card_context({"hero_name": "npc_dota_hero_antimage"}, 2,
                               render_options={"custom_tag": "抖音@老陈"})
        # Default template watermark disabled
        self.assertIsNone(resolve_watermark_text(self.t16, ctx_no_tag))
        # custom_tag shows in watermark slot even when watermark is disabled
        self.assertEqual(resolve_watermark_text(self.t16, ctx_tag, {"watermark": False}),
                         "抖音@老陈")
        # render_options["watermark"]=True forces brand watermark
        self.assertEqual(resolve_watermark_text(self.t16, ctx_no_tag, {"watermark": True}),
                         "DotaMoment")
        self.assertEqual(resolve_watermark_text(self.t16, ctx_tag, {"watermark": True}),
                         "DotaMoment · 抖音@老陈")
        # Template enabled, overridden off via render_options
        t_wm = dataclasses.replace(
            self.t16, watermark=dataclasses.replace(self.t16.watermark, enabled=True))
        self.assertEqual(resolve_watermark_text(t_wm, ctx_no_tag), "DotaMoment")
        self.assertIsNone(resolve_watermark_text(t_wm, ctx_no_tag, {"watermark": False}))

        # Watermark positions
        for pos, expected_xy in (
            ("top_left", ("36", "28")),
            ("top_right", ("W-w-36", "28")),
            ("bottom_left", ("36", "H-h-28")),
            ("bottom_right", ("W-w-36", "H-h-28")),
        ):
            t_pos = dataclasses.replace(
                self.t16, watermark=dataclasses.replace(self.t16.watermark, position=pos))
            self.assertEqual(watermark_overlay_xy(t_pos), expected_xy)

        # Overlay appears full-duration after transitions & badges
        plan = self._plan(self.t16, watermark_png="/tmp/wm.png")
        self.assertTrue(plan.has_watermark)
        self.assertIn("/tmp/wm.png", plan.cmd)
        self.assertIn("overlay=x=W-w-36:y=H-h-28:format=auto[vwm]", plan.graph)
        self.assertIn("[vwm]scale=out_range=tv,format=yuv420p[vout]", plan.graph)

    def test_douyin_headline_overlay_only_covers_body_clips(self):
        tdouyin = _headline_template_fixture()
        # Missing headline_png must raise
        with self.assertRaises(ValueError):
            self._plan(tdouyin, durations=(2.0, 2.0))
        plan = self._plan(tdouyin, durations=(2.0, 2.0), headline_png="/tmp/headline.png")
        # intro=1.5, clip0=2.0, clip1=2.0, outro=1.8, transition=0.4
        # starts: [0.0, 1.1, 2.7, 4.3], total=6.1
        # body_window: [1.1 + 0.2, 4.3 + 0.2) = [1.3, 4.5)
        self.assertAlmostEqual(plan.expected_duration, 6.1, places=3)
        self.assertEqual(plan.headline_window, (1.3, 4.5))
        self.assertIn("overlay=x=0:y=0:enable='gte(t\\,1.300)*lt(t\\,4.500)':format=auto[vhl]",
                      plan.graph)
        self.assertIn("/tmp/headline.png", plan.cmd)

    def test_bgm_resolution_options_and_graceful_fallback(self):
        tmp = tempfile.mkdtemp(prefix="bgm-test-")
        try:
            bgm_dir = os.path.join(tmp, "_assets", "bgm")
            os.makedirs(bgm_dir)
            epic_mp3 = os.path.join(bgm_dir, "epic.mp3")
            edm_wav = os.path.join(bgm_dir, "edm.wav")
            tpl_bgm = os.path.join(tmp, "esports-clean-16x9", "default.wav")
            os.makedirs(os.path.dirname(tpl_bgm), exist_ok=True)
            for p in (epic_mp3, edm_wav, tpl_bgm):
                with open(p, "wb") as fh:
                    fh.write(b"audio")

            t = dataclasses.replace(
                self.t16,
                directory=os.path.join(tmp, "esports-clean-16x9"),
                audio=dataclasses.replace(self.t16.audio, bgm_file="default.wav"),
            )
            # "none" forces no BGM even when template defines one
            self.assertIsNone(resolve_bgm_path(t, "none"))
            # Empty option follows template default
            self.assertEqual(resolve_bgm_path(t, ""), tpl_bgm)
            self.assertEqual(resolve_bgm_path(t, None), tpl_bgm)
            # Named IDs resolve from _assets/bgm/{id}.{mp3,wav,ogg,m4a}
            self.assertEqual(resolve_bgm_path(t, "epic"), epic_mp3)
            self.assertEqual(resolve_bgm_path(t, "edm"), edm_wav)
            # Missing BGM file degrades gracefully to None with a warning
            with self.assertLogs("compositor", level="WARNING"):
                self.assertIsNone(resolve_bgm_path(t, "hype"))
            # Path traversal attempt degrades safely to None
            with self.assertLogs("compositor", level="WARNING"):
                self.assertIsNone(resolve_bgm_path(t, "../secret"))
            # Template default BGM preset ID resolves from _assets/bgm/
            t_preset = dataclasses.replace(
                self.t16,
                directory=os.path.join(tmp, "cinema-combat-16x9"),
                audio=dataclasses.replace(self.t16.audio, bgm_file="epic"),
            )
            self.assertEqual(resolve_bgm_path(t_preset, None), epic_mp3)
            self.assertIsNone(resolve_bgm_path(t_preset, "none"))
        finally:
            shutil.rmtree(tmp, ignore_errors=True)

    def test_viral_templates_filtergraph_effects_and_animations(self):
        root = templates.default_templates_dir()

        # 1. Phonk 9:16: 0s hook (no intro), phonk_dark grade, vignette, chromashift,
        #    white clip flash, impact shake, dimmed blur bg, slide-in badge, progress bar, afade
        ph = templates.load_template("phonk-montage-9x16", root)
        plan_ph = self._plan(ph, durations=(4.0, 4.0), intro_png=None, headline_png="/tmp/hl.png")
        # 4.0 + 4.0 + 1.5 - 2 * 0.22 = 9.06
        self.assertAlmostEqual(plan_ph.expected_duration, 9.06, places=3)
        self.assertEqual(plan_ph.headline_window, (0.0, 7.67))
        g_ph = plan_ph.graph
        self.assertIn("colorbalance=", g_ph)
        self.assertIn("vignette=angle=PI/", g_ph)
        self.assertIn("format=yuv420p,chromashift=cbh=8:crh=-8", g_ph)
        self.assertIn("fade=t=in:st=0:d=0.090:color=white", g_ph)
        self.assertIn("scale=1104:1944:flags=bilinear", g_ph)
        self.assertIn("sin(t*55)", g_ph)
        self.assertIn("eq=brightness=-0.30:saturation=0.80", g_ph)
        self.assertIn("pow(max(0\\,1-(t-0.000)/0.280)\\,3)", g_ph)
        self.assertIn("color=c=0xff1e56:s=1080x6:r=60", g_ph)
        self.assertIn("afade=t=in:st=0:d=0.300", g_ph)

        # 2. Douyin Viral 9:16 fixture: 0s hook, vivid_esports grade, fadewhite transition,
        #    no rgb_glitch/shake, gold progress bar
        dy = dataclasses.replace(
            ph,
            id="douyin-viral-9x16",
            transition=templates.Transition(type="fadewhite", duration_sec=0.25),
            badge=dataclasses.replace(ph.badge, style="douyin_fire", bilingual=True, accent_color="#ffbe0b"),
            headline=dataclasses.replace(ph.headline, style="douyin_viral", accent_color="#ffbe0b"),
            effects=templates.Effects(
                color_grade="vivid_esports", vignette=0.18, clip_flash="white",
                clip_flash_sec=0.10, rgb_glitch=False, impact_shake=False,
                bg_dim=0.22, fg_frame=True, progress_bar=True,
                progress_bar_color="#ffbe0b", audio_fade_sec=0.25,
            ),
        )
        plan_dy = self._plan(dy, durations=(4.0, 4.0), intro_png=None, headline_png="/tmp/hl.png")
        g_dy = plan_dy.graph
        self.assertIn("xfade=transition=fadewhite:duration=0.250", g_dy)
        self.assertIn("eq=contrast=1.08:saturation=1.22", g_dy)
        self.assertIn("fade=t=in:st=0:d=0.100:color=white", g_dy)
        self.assertNotIn("chromashift", g_dy)
        self.assertNotIn("sin(t*55)", g_dy)
        self.assertIn("color=c=0xffbe0b:s=1080x6:r=60", g_dy)

        # 3. Bilibili Esports 16:9 fixture: 1.8s intro + smoothleft + cinematic_gold + top_left slide_in
        bili = dataclasses.replace(
            self.t16,
            id="bilibili-esports-16x9",
            intro=dataclasses.replace(self.t16.intro, enabled=True, duration_sec=1.8, style="esports_pro"),
            outro=dataclasses.replace(self.t16.outro, enabled=True, duration_sec=2.0, style="esports_pro"),
            transition=templates.Transition(type="smoothleft", duration_sec=0.35),
            badge=templates.Badge(
                enabled=True, position="top_left", margin_x=56, margin_y=52,
                accent_color="#f59e0b", style="esports_banner", animate="slide_in", bilingual=True,
            ),
            effects=templates.Effects(
                color_grade="cinematic_gold", vignette=0.22, progress_bar=True,
                progress_bar_color="#f59e0b", audio_fade_sec=0.25,
            ),
        )
        plan_bili = self._plan(bili, durations=(4.0, 4.0))
        g_bili = plan_bili.graph
        self.assertIn("xfade=transition=smoothleft:duration=0.350", g_bili)
        self.assertIn("colorbalance=", g_bili)
        self.assertIn("color=c=0xf59e0b:s=1920x6:r=60", g_bili)
        self.assertIn("x='(56)-180*pow(max(0\\,1-(t-", g_bili)


@unittest.skipUnless(HAVE_PIL, "Pillow not installed")
class PillowAssetTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.t16, cls.t916 = shipped_templates()
        cls.tmp = tempfile.mkdtemp(prefix="assets-test-")

    @classmethod
    def tearDownClass(cls):
        shutil.rmtree(cls.tmp, ignore_errors=True)

    def test_intro_and_outro_cards_match_canvas_and_contain_text(self):
        ctx = card_context({"hero_name": "npc_dota_hero_antimage", "match_id": 9115058345}, 2)
        for template in (self.t16, self.t916):
            for kind in ("intro", "outro"):
                path = os.path.join(self.tmp, "%s-%s.png" % (template.id, kind))
                render_card_png(template, kind, ctx, path)
                img = Image.open(path)
                self.assertEqual(img.size, (template.width, template.height))
                self.assertEqual(img.mode, "RGB")
                gray = img.convert("L")
                bright = sum(1 for v in gray.getdata() if v > 200)
                self.assertGreater(bright, 500, "%s %s 没有渲染出文字" % (template.id, kind))
                # corners are the dark gradient backdrop, not text
                corner = gray.crop((0, 0, 80, 80))
                self.assertLess(statistics.mean(corner.getdata()), 80)

    def test_badge_png_is_transparent_with_plate_and_accent(self):
        a = os.path.join(self.tmp, "badge-a.png")
        b = os.path.join(self.tmp, "badge-b.png")
        render_badge_png(self.t16, "TRIPLE KILL", a)
        render_badge_png(self.t16, "RAMPAGE", b)
        img_a = Image.open(a)
        self.assertEqual(img_a.mode, "RGBA")
        self.assertGreater(img_a.width, 200)
        self.assertGreater(img_a.height, 40)
        self.assertEqual(img_a.getpixel((0, 0))[3], 0, "圆角外侧必须透明")
        alphas = [px[3] for px in img_a.getdata()]
        self.assertGreater(sum(1 for v in alphas if v > 200), 100)
        # accent bar colour (#ffb020) is present
        rgb = img_a.convert("RGB")
        accent_hits = sum(1 for px in rgb.getdata()
                          if abs(px[0] - 255) < 12 and abs(px[1] - 176) < 12 and px[2] < 60)
        self.assertGreater(accent_hits, 50)
        img_b = Image.open(b)
        self.assertNotEqual(img_a.size, img_b.size, "不同标签的角标宽度应随文字变化")

    def test_watermark_and_headline_pngs(self):
        tdouyin = _headline_template_fixture()
        wm_path = os.path.join(self.tmp, "watermark.png")
        render_watermark_png(self.t16, "DotaMoment · 抖音@老陈", wm_path)
        wm = Image.open(wm_path)
        self.assertEqual(wm.mode, "RGBA")
        self.assertGreater(wm.width, 80)
        self.assertEqual(wm.getpixel((0, 0))[3], 0)
        self.assertGreater(max(px[3] for px in wm.getdata()), 100)

        hl_path = os.path.join(self.tmp, "headline.png")
        ctx = card_context({
            "hero_name": "npc_dota_hero_antimage",
            "match_id": 9115058345,
            "kills": 18, "deaths": 2, "assists": 11, "win": True,
        }, 2, render_options={"custom_tag": "抖音@老陈"})
        render_headline_png(tdouyin, ctx, hl_path)
        hl = Image.open(hl_path)
        self.assertEqual(hl.mode, "RGBA")
        self.assertEqual(hl.size, (tdouyin.width, tdouyin.height))
        # Centre gameplay band must stay completely transparent
        mid = hl.crop((0, int(tdouyin.height * 0.30), tdouyin.width, int(tdouyin.height * 0.72)))
        self.assertEqual(max(px[3] for px in mid.getdata()), 0, "大字报中间对局区域必须完全透明")
        # Top and bottom regions must contain visible rendered content
        top_band = hl.crop((0, 0, tdouyin.width, int(tdouyin.height * 0.25)))
        bot_band = hl.crop((0, int(tdouyin.height * 0.78), tdouyin.width, tdouyin.height))
        self.assertGreater(sum(1 for px in top_band.getdata() if px[3] > 200), 500)
        self.assertGreater(sum(1 for px in bot_band.getdata() if px[3] > 200), 500)

    def test_viral_templates_pillow_assets_render_cleanly(self):
        root = templates.default_templates_dir()
        ctx = card_context({
            "hero_name": "npc_dota_hero_antimage",
            "match_id": 9115058345,
            "kills": 18, "deaths": 2, "assists": 11, "win": True,
        }, 2, render_options={"custom_tag": "抖音@DotaMoment"})
        for tid in ("cinema-combat-16x9", "combat-rush-9x16", "phonk-montage-9x16", "pro-cast-16x9", "vertical-hype-9x16"):
            tpl = templates.load_template(tid, root)
            out_dir = os.path.join(self.tmp, tid)
            assets = compositor.prepare_assets(tpl, ["ULTRA KILL", "RAMPAGE"], ctx, out_dir)
            self.assertEqual(len(assets["badges"]), 2)
            for bp in assets["badges"]:
                with Image.open(bp) as bimg:
                    self.assertEqual(bimg.mode, "RGBA")
                    self.assertGreater(bimg.width, 160)
            if tpl.outro.enabled:
                with Image.open(assets["outro"]) as oimg:
                    self.assertEqual(oimg.size, (tpl.width, tpl.height))
                    self.assertEqual(oimg.mode, "RGB")
            if tpl.headline.enabled:
                with Image.open(assets["headline"]) as himg:
                    self.assertEqual(himg.size, (tpl.width, tpl.height))
                    self.assertEqual(himg.mode, "RGBA")
                    _x0, fy0, _x1, fy1 = compositor._fg_band_rect(tpl)
                    # Gameplay interior must stay 100% transparent
                    inner = himg.crop((0, fy0 + 2, tpl.width, fy1 - 2))
                    self.assertEqual(max(px[3] for px in inner.getdata()), 0,
                                     "%s 中间对局区必须完全透明" % tid)

    def test_callout_lower_third_png_and_show_callout_override(self):
        root = templates.default_templates_dir()
        pro = templates.load_template("pro-cast-16x9", root)
        self.assertTrue(compositor.resolve_callout_enabled(pro, None))
        self.assertFalse(compositor.resolve_callout_enabled(pro, {"show_callout": False}))
        self.assertTrue(compositor.resolve_callout_enabled(self.t916, {"show_callout": True}))
        self.assertFalse(compositor.resolve_callout_enabled(self.t916, None))

        ctx = card_context({"hero_name": "npc_dota_hero_rubick", "match_id": 9115058345}, 2)
        out_dir = os.path.join(self.tmp, "callout-check")
        assets = compositor.prepare_assets(
            pro, ["CLUTCH INTERRUPT", "DOUBLE KILL"], ctx, out_dir,
            label_cns=["极限断大", "双杀斩获"],
            summaries=["精准打断黑洞，反手团灭对手", ""],
        )
        self.assertEqual(len(assets["callouts"]), 2)
        self.assertIsNotNone(assets["callouts"][0])
        self.assertIsNone(assets["callouts"][1])
        with Image.open(assets["callouts"][0]) as cimg:
            self.assertEqual(cimg.mode, "RGBA")
            self.assertGreater(cimg.width, 300)
            self.assertGreater(cimg.height, 44)
            self.assertEqual(cimg.getpixel((0, 0))[3], 0)

        # show_callout=False suppresses callouts even when template.callout.enabled is True
        assets_off = compositor.prepare_assets(
            pro, ["CLUTCH INTERRUPT"], ctx, os.path.join(self.tmp, "callout-off"),
            render_options={"show_callout": False},
            summaries=["应被隐藏的解说条"],
        )
        self.assertEqual(assets_off["callouts"], [])

        # Standard compose plan wires callout windows & smart poster sec
        plan = build_compose_plan(
            dataclasses.replace(self.t16, callout=templates.CalloutConfig(enabled=True, duration_sec=3.0, delay_sec=0.4)),
            ["/tmp/a.mp4", "/tmp/b.mp4"], [6.0, 6.0], ["DOUBLE KILL", "RAMPAGE"], "/tmp/o.mp4",
            intro_png="/tmp/i.png", outro_png="/tmp/out.png",
            badge_pngs=["/tmp/b0.png", "/tmp/b1.png"],
            callout_pngs=["/tmp/co0.png", None],
            clip_scores=[40.0, 90.0],
        )
        self.assertEqual(len(plan.callout_windows), 1)
        self.assertAlmostEqual(plan.callout_windows[0][1], plan.badge_windows[0][1] + 0.4, places=3)
        self.assertIn("fade=t=in:st=0:", plan.graph)
        self.assertIsNotNone(plan.recommended_poster_sec)
        # Highest-scoring clip is index 1 -> poster lands inside clip 1 window
        self.assertGreaterEqual(plan.recommended_poster_sec, plan.badge_windows[1][1])
        self.assertLessEqual(plan.recommended_poster_sec, plan.badge_windows[1][2])


@unittest.skipUnless(HAVE_FFMPEG and HAVE_PIL, "ffmpeg/ffprobe or Pillow not installed")
class ComposeIntegrationTests(unittest.TestCase):
    """Real FFmpeg renders of the shipped templates against synthetic clips."""

    @classmethod
    def setUpClass(cls):
        cls.t16, cls.t916 = shipped_templates()
        cls.dir = tempfile.mkdtemp(prefix="compose-int-")

        def make_clip(name, video_src, tone, dur=2):
            path = os.path.join(cls.dir, name)
            subprocess.run([
                "ffmpeg", "-hide_banner", "-loglevel", "error", "-y",
                "-f", "lavfi", "-i", video_src,
                "-f", "lavfi", "-i", "sine=frequency=%d:sample_rate=48000:duration=%d" % (tone, dur),
                "-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p",
                "-c:a", "aac", "-ar", "48000", "-ac", "2", "-shortest", path,
            ], check=True)
            return path

        cls.clips = [
            make_clip("clip-a.mp4", "color=c=0x203040:s=1920x1080:r=60:d=2", 440),
            make_clip("clip-b.mp4", "color=c=0x402010:s=1920x1080:r=60:d=2", 660),
        ]
        cls.flat_clips = [
            make_clip("flat-a.mp4", "color=c=0x303030:s=1920x1080:r=60:d=2", 440),
            make_clip("flat-b.mp4", "color=c=0x303030:s=1920x1080:r=60:d=2", 660),
        ]
        cls.pattern_clips = [
            make_clip("pat-a.mp4", "testsrc2=s=1920x1080:r=60:d=2", 440),
            make_clip("pat-b.mp4", "testsrc2=s=1920x1080:r=60:d=2", 660),
        ]

    @classmethod
    def tearDownClass(cls):
        shutil.rmtree(cls.dir, ignore_errors=True)

    def _probe(self, path):
        out = subprocess.run(
            ["ffprobe", "-v", "error", "-print_format", "json", "-show_streams",
             "-show_format", path], capture_output=True, text=True, check=True).stdout
        return json.loads(out)

    def _frame(self, path, t):
        buf = subprocess.run(
            ["ffmpeg", "-hide_banner", "-loglevel", "error", "-ss", "%.3f" % t,
             "-i", path, "-frames:v", "1", "-f", "image2pipe", "-vcodec", "png", "-"],
            capture_output=True, check=True).stdout
        return Image.open(io.BytesIO(buf)).convert("RGB")

    @staticmethod
    def _bright_count(img, box, threshold=180):
        crop = img.crop(box).convert("L")
        return sum(1 for v in crop.getdata() if v > threshold)

    @staticmethod
    def _hf_energy(img, box):
        """Mean horizontal pixel-to-pixel jump: high on sharp detail, low when blurred."""
        crop = img.crop(box).convert("L")
        w, h = crop.size
        px = crop.tobytes()
        total = 0
        for y in range(h):
            row = px[y * w:(y + 1) * w]
            total += sum(abs(row[x + 1] - row[x]) for x in range(w - 1))
        return total / float(h * (w - 1))

    def _assert_av(self, path, width, height, duration):
        probe = self._probe(path)
        streams = probe["streams"]
        video = [s for s in streams if s["codec_type"] == "video"][0]
        audio = [s for s in streams if s["codec_type"] == "audio"][0]
        self.assertEqual(video["codec_name"], "h264")
        self.assertEqual((video["width"], video["height"]), (width, height))
        self.assertEqual(video["avg_frame_rate"], "60/1")
        self.assertEqual(video["pix_fmt"], "yuv420p")
        self.assertEqual(audio["codec_name"], "aac")
        self.assertEqual(audio["sample_rate"], "48000")
        self.assertEqual(audio["channels"], 2)
        actual = float(probe["format"]["duration"])
        self.assertAlmostEqual(actual, duration, delta=0.6)
        return probe

    def test_16x9_shipped_template_end_to_end(self):
        out = os.path.join(self.dir, "out-16x9.mp4")
        meta = {"hero_name": "npc_dota_hero_antimage", "match_id": 9115058345}
        compose_template(self.t16, self.clips, ["TRIPLE KILL", "RAMPAGE"], out,
                         meta=meta, preset="ultrafast")
        self.assertGreater(os.path.getsize(out), 50_000)
        # intro 2.5 + clip 2 + clip 2 + outro 2.0 - 3 * 0.6 = 6.7
        self._assert_av(out, 1920, 1080, 6.7)

        center = (460, 350, 1460, 700)
        top_right = (1220, 0, 1920, 220)

        intro = self._frame(out, 0.5)
        self.assertGreater(self._bright_count(intro, center), 200, "片头卡标题缺失")
        self.assertLess(self._bright_count(intro, top_right), 30, "片头期间不应出现角标")

        body = self._frame(out, 2.8)
        self.assertGreater(self._bright_count(body, top_right), 100, "右上角角标缺失")
        self.assertLess(self._bright_count(body, center), 30, "主体画面不应有片头文字残留")

        outro = self._frame(out, 6.3)
        self.assertGreater(self._bright_count(outro, center), 200, "片尾卡标题缺失")
        self.assertLess(self._bright_count(outro, top_right), 30, "片尾期间角标应已消失")

    def test_9x16_vertical_template_end_to_end(self):
        out = os.path.join(self.dir, "out-9x16.mp4")
        meta = {"hero_name": "npc_dota_hero_antimage", "match_id": 9115058345}
        compose_template(self.t916, self.pattern_clips, ["TRIPLE KILL", "RAMPAGE"], out,
                         meta=meta, preset="ultrafast")
        self.assertGreater(os.path.getsize(out), 50_000)
        # intro 2.0 + clip 2 + clip 2 + outro 2.0 - 3 * 0.5 = 6.5
        self._assert_av(out, 1080, 1920, 6.5)

        body = self._frame(out, 2.3)
        # blur_pad: sharp fg band (1080x980 centred at fg_y_ratio 0.5 -> y 470..1450)
        fg_hf = self._hf_energy(body, (0, 500, 1080, 1420))
        bg_hf = self._hf_energy(body, (0, 0, 1080, 420))
        self.assertGreater(fg_hf, 0.8, "前景带应保留清晰细节 fg_hf=%.2f" % fg_hf)
        self.assertGreater(fg_hf, bg_hf * 3.0,
                           "背景应为模糊填充 fg_hf=%.2f bg_hf=%.2f" % (fg_hf, bg_hf))

        bottom = (200, 1460, 880, 1740)
        self.assertGreater(self._bright_count(body, bottom), 100, "底部高光角标缺失")
        intro = self._frame(out, 0.5)
        self.assertLess(self._bright_count(intro, bottom), 30, "片头期间不应出现角标")

    def test_9x16_intro_outro_preserve_brand_and_long_name(self):
        """blur_pad must not re-crop intro/outro cards: brand + long text intact."""
        meta = {"hero_name": "npc_dota_hero_phantom_assassin", "match_id": 9115058345}
        out = os.path.join(self.dir, "out-9x16-long-name.mp4")
        compose_template(self.t916, self.pattern_clips, ["TRIPLE KILL", "RAMPAGE"], out,
                         meta=meta, preset="ultrafast")
        self._assert_av(out, 1080, 1920, 6.5)

        def bright_bbox(img, threshold=130):
            gray = img.convert("L")
            mask = gray.point(lambda v: 255 if v > threshold else 0)
            bbox = mask.getbbox()
            self.assertIsNotNone(bbox, "画面没有任何亮色文字")
            return bbox

        brand_box = (40, 100, 380, 190)
        ctx = card_context(meta, 2)
        for kind, at in (("intro", 0.5), ("outro", 6.0)):
            frame = self._frame(out, at)
            # brand mark DOTAMOMENT sits at 6% width / 6.5% height on the card
            self.assertGreater(
                self._bright_count(frame, brand_box, threshold=120), 200,
                "%s 片头/片尾左上角 DOTAMOMENT 品牌角标缺失" % kind)

            ref_path = os.path.join(self.dir, "ref-9x16-%s.png" % kind)
            render_card_png(self.t916, kind, ctx, ref_path)
            ref_bbox = bright_bbox(Image.open(ref_path))
            frame_bbox = bright_bbox(frame)
            # long hero name (Phantom Assassin · MATCH 9115058345) wraps inside
            # the 0.78*w safe area and must never touch the canvas edge
            self.assertGreater(frame_bbox[0], 40, "%s 文字左侧被截断: %r" % (kind, frame_bbox))
            self.assertLess(frame_bbox[2], 1040, "%s 文字右侧被截断: %r" % (kind, frame_bbox))
            for edge, name in ((0, "left"), (1, "top"), (2, "right"), (3, "bottom")):
                self.assertAlmostEqual(
                    frame_bbox[edge], ref_bbox[edge], delta=25,
                    msg="%s 片头/片尾相对原始卡片发生缩放/位移 (%s: frame=%r ref=%r)"
                        % (kind, name, frame_bbox, ref_bbox))

    def test_transition_frames_show_exactly_one_badge(self):
        """Every sampled transition frame matches ONE badge reference, never both."""
        t = dataclasses.replace(
            self.t16,
            intro=dataclasses.replace(self.t16.intro, enabled=False),
            outro=dataclasses.replace(self.t16.outro, enabled=False))
        out = os.path.join(self.dir, "transition.mp4")
        compose_template(t, self.flat_clips, ["TRIPLE KILL", "ULTRA KILL"], out,
                         preset="ultrafast")
        # windows: clip0 [0, 1.7), clip1 [1.7, 3.4)
        crop = "800:240:1100:20"

        def raw(path, at):
            proc = subprocess.run(
                ["ffmpeg", "-hide_banner", "-loglevel", "error", "-ss", "%.3f" % at,
                 "-i", path, "-frames:v", "1", "-vf", "crop=%s" % crop,
                 "-f", "rawvideo", "-pix_fmt", "rgb24", "-"],
                capture_output=True, check=True)
            return proc.stdout

        def mad(a, b):
            n = min(len(a), len(b))
            return sum(abs(a[i] - b[i]) for i in range(n)) / float(n)

        ref = {}
        for key, label in (("A", "TRIPLE KILL"), ("B", "ULTRA KILL")):
            path = os.path.join(self.dir, "ref-%s.mp4" % key)
            compose_template(t, [self.flat_clips[0 if key == "A" else 1]], [label],
                             path, preset="ultrafast")
            ref[key] = raw(path, 1.0)

        for at, expected in ((0.5, "A"), (1.55, "A"), (1.85, "B"), (2.6, "B")):
            frame = raw(out, at)
            da, db = mad(frame, ref["A"]), mad(frame, ref["B"])
            closest = "A" if da < db else "B"
            self.assertEqual(closest, expected, "t=%.2f da=%.3f db=%.3f" % (at, da, db))
            self.assertLess(min(da, db), 3.0,
                            "t=%.2f 角标与参考帧不符 da=%.3f db=%.3f" % (at, da, db))
            self.assertGreater(max(da, db), 5.0,
                               "t=%.2f 两段角标疑似叠影 da=%.3f db=%.3f" % (at, da, db))

    def test_full_range_source_is_normalised_to_yuv420p(self):
        """wf-recorder master clips are yuvj420p (pc range); output must be yuv420p."""
        full = os.path.join(self.dir, "full-range.mp4")
        subprocess.run([
            "ffmpeg", "-hide_banner", "-loglevel", "error", "-y",
            "-f", "lavfi", "-i", "testsrc2=s=1920x1080:r=60:d=1",
            "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000:duration=1",
            "-vf", "format=yuvj420p", "-color_range", "pc",
            "-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuvj420p",
            "-c:a", "aac", "-ar", "48000", "-ac", "2", "-shortest", full], check=True)
        t = dataclasses.replace(
            self.t16,
            intro=dataclasses.replace(self.t16.intro, enabled=False),
            outro=dataclasses.replace(self.t16.outro, enabled=False))
        out = os.path.join(self.dir, "full-range-out.mp4")
        compose_template(t, [full], ["TRIPLE KILL"], out, preset="ultrafast")
        probe = self._probe(out)
        video = [s for s in probe["streams"] if s["codec_type"] == "video"][0]
        self.assertEqual(video["pix_fmt"], "yuv420p")
        self.assertNotEqual(video.get("color_range"), "pc")

    def test_bgm_mix_produces_audio_track(self):
        bgm = os.path.join(self.dir, "bgm.wav")
        subprocess.run([
            "ffmpeg", "-hide_banner", "-loglevel", "error", "-y",
            "-f", "lavfi", "-i", "sine=frequency=880:sample_rate=48000:duration=3",
            "-ac", "2", bgm], check=True)
        t = dataclasses.replace(
            self.t16,
            intro=dataclasses.replace(self.t16.intro, enabled=False),
            outro=dataclasses.replace(self.t16.outro, enabled=False),
            audio=dataclasses.replace(self.t16.audio, bgm_file=bgm,
                                      bgm_volume=0.4, duck_game_volume=0.6))
        out = os.path.join(self.dir, "bgm-out.mp4")
        compose_template(t, [self.clips[0]], ["TRIPLE KILL"], out, preset="ultrafast")
        probe = self._probe(out)
        audio = [s for s in probe["streams"] if s["codec_type"] == "audio"]
        self.assertEqual(len(audio), 1)
        self.assertEqual(audio[0]["codec_name"], "aac")
        self.assertAlmostEqual(float(probe["format"]["duration"]), 2.0, delta=0.5)

    def test_cinema_montage_seam_zoom_and_frame_continuity(self):
        """Real FFmpeg cinema_montage render: smooth zoom across buildup->engage & climax->exit seams."""
        w, h, fps = 640, 360, 60
        src = os.path.join(self.dir, "seam-src.mp4")
        # Animated background + centered bright calibration box (tracks zoom scale)
        # + per-frame moving cyan bar (detects any frozen/duplicate frames).
        gen_graph = (
            "[0:v]eq=brightness=-0.45:contrast=0.55,"
            "drawbox=x=240:y=135:w=160:h=90:color=white:t=fill[bg];"
            "color=c=0x00ffff:s=48x18:r=%d:d=16[bar];"
            "[bg][bar]overlay=x='mod(n*9\\,580)':y=252[v]" % fps
        )
        subprocess.run([
            "ffmpeg", "-hide_banner", "-loglevel", "error", "-y",
            "-f", "lavfi", "-i", "testsrc2=s=%dx%d:r=%d:d=16" % (w, h, fps),
            "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000:duration=16",
            "-filter_complex", gen_graph, "-map", "[v]", "-map", "1:a",
            "-c:v", "libx264", "-preset", "ultrafast", "-g", "15", "-pix_fmt", "yuv420p",
            "-c:a", "aac", "-ar", "48000", "-ac", "2", "-shortest", src,
        ], check=True)

        root = templates.default_templates_dir()
        base = templates.load_template("cinema-combat-16x9", root)
        tpl = dataclasses.replace(
            base,
            width=w, height=h, fps=fps,
            intro=dataclasses.replace(base.intro, enabled=False),
            outro=dataclasses.replace(base.outro, enabled=False),
            badge=dataclasses.replace(base.badge, enabled=False),
            callout=dataclasses.replace(base.callout, enabled=False),
            watermark=dataclasses.replace(base.watermark, enabled=False),
            audio=templates.Audio(bgm_file="", bgm_volume=0.0, duck_game_volume=1.0,
                                  smart_duck=False, loudnorm=False),
            effects=dataclasses.replace(base.effects, progress_bar=False),
            editing=dataclasses.replace(
                base.editing,
                hook_preview=False,
                impact_sfx=False,
                hit_stop_sec=0.0,
            ),
        )
        out = os.path.join(self.dir, "cinema-seam-out.mp4")
        compose_template(tpl, [src], ["ULTRA KILL"], out, clip_events=[[10.0]], preset="ultrafast")
        self.assertGreater(os.path.getsize(out), 50_000)

        # Recover exact phase boundaries used by the montage planner.
        dur = compositor.probe_duration(src)
        peak = montage.detect_clip_peak(src, dur, explicit_peaks=[10.0])
        grid = montage.default_beat_grid(tpl.editing.preset or tpl.editing.mode)
        phases = montage.plan_clip_phases(
            dur, peak,
            trim_dead_air=tpl.editing.trim_dead_air,
            speed_ramp=tpl.editing.speed_ramp,
            climax_zoom=tpl.editing.climax_zoom,
            target_clip_sec=tpl.editing.target_clip_sec,
            slow_speed=tpl.editing.climax_speed,
            hit_stop_sec=0.0,
            beat_grid=grid,
            transition_out=0.0,
            fps=fps,
        )
        self.assertEqual([p.kind for p in phases], ["buildup", "engage", "climax", "exit"])

        t_be = phases[0].out_duration
        t_ec = t_be + phases[1].out_duration
        t_ce = t_ec + phases[2].out_duration
        t_end = t_ce + phases[3].out_duration
        f_be = int(round(t_be * fps))
        f_ce = int(round(t_ce * fps))
        f_end = int(round(t_end * fps))

        frame_bytes = w * h * 3

        def read_frames(start_f, end_f):
            proc = subprocess.run([
                "ffmpeg", "-hide_banner", "-loglevel", "error", "-i", out,
                "-vf", "trim=start_frame=%d:end_frame=%d,setpts=PTS-STARTPTS" % (start_f, end_f),
                "-fps_mode", "passthrough", "-f", "rawvideo", "-pix_fmt", "rgb24", "-",
            ], capture_output=True, check=True)
            raw = proc.stdout
            count = len(raw) // frame_bytes
            return [raw[i * frame_bytes:(i + 1) * frame_bytes] for i in range(count)]

        def box_width(rgb):
            # Horizontal bright white span along the vertical centerline (y = h // 2)
            row_off = (h // 2) * w * 3
            xs = [
                x for x in range(w)
                if rgb[row_off + x * 3] > 205
                and rgb[row_off + x * 3 + 1] > 205
                and rgb[row_off + x * 3 + 2] > 205
            ]
            self.assertGreater(len(xs), 80, "calibration white box missing or frame is black")
            return xs[-1] - xs[0] + 1

        def center_luma(rgb):
            # Visible center region excluding top/bottom cinema letterbox bars
            y0, y1 = int(h * 0.16), int(h * 0.84)
            step = 12
            total = 0
            cnt = 0
            for y in range(y0, y1, 4):
                row = y * w * 3
                for x in range(0, w, step):
                    p = row + x * 3
                    total += (rgb[p] + rgb[p + 1] + rgb[p + 2])
                    cnt += 3
            return total / float(max(1, cnt))

        def visible_mad(a, b):
            y0, y1 = int(h * 0.16), int(h * 0.84)
            diff = 0
            cnt = 0
            for y in range(y0, y1, 2):
                row = y * w * 3
                for x in range(0, w, 2):
                    p = row + x * 3
                    diff += abs(a[p] - b[p]) + abs(a[p + 1] - b[p + 1]) + abs(a[p + 2] - b[p + 2])
                    cnt += 3
            return diff / float(max(1, cnt))

        # 1. buildup -> engage seam: no zoom drop, no black frames, no frozen frames
        be_frames = read_frames(max(0, f_be - 4), f_be + 5)
        self.assertGreaterEqual(len(be_frames), 7)
        be_widths = [box_width(fr) for fr in be_frames]
        for idx_f, fr in enumerate(be_frames):
            self.assertGreater(center_luma(fr), 25.0, "black frame near buildup->engage at +%d" % idx_f)
        for i in range(len(be_widths) - 1):
            rel_jump = abs(be_widths[i + 1] - be_widths[i]) / float(be_widths[i])
            self.assertLess(rel_jump, 0.04,
                            "zoom discontinuity at buildup->engage: widths=%r" % (be_widths,))
            self.assertGreaterEqual(be_widths[i + 1], be_widths[i] - 3,
                                    "backward zoom shrink at buildup->engage: widths=%r" % (be_widths,))
            self.assertGreater(visible_mad(be_frames[i], be_frames[i + 1]), 0.3,
                               "stalled/duplicate frame at buildup->engage seam i=%d" % i)

        # 2. climax -> exit seam: no ~14% single-frame shrink jump, no black/frozen frames
        ce_start = max(0, f_ce - 4)
        ce_frames = read_frames(ce_start, f_ce + 6)
        self.assertGreaterEqual(len(ce_frames), 8)
        ce_widths = [box_width(fr) for fr in ce_frames]
        for idx_f, fr in enumerate(ce_frames):
            self.assertGreater(center_luma(fr), 25.0, "black frame near climax->exit at +%d" % idx_f)
        for i in range(len(ce_widths) - 1):
            rel_jump = abs(ce_widths[i + 1] - ce_widths[i]) / float(ce_widths[i])
            self.assertLess(rel_jump, 0.05,
                            "zoom discontinuity at climax->exit: widths=%r" % (ce_widths,))
        # Climax is 0.5x slow-mo (advances every 2 output frames); exit (>=0.92x) advances every frame
        for i in range(len(ce_frames) - 2):
            self.assertGreater(visible_mad(ce_frames[i], ce_frames[i + 2]), 0.3,
                               "stalled video across climax->exit seam at i=%d" % i)
        seam_idx = f_ce - ce_start
        for i in range(seam_idx, len(ce_frames) - 1):
            self.assertGreater(visible_mad(ce_frames[i], ce_frames[i + 1]), 0.3,
                               "stalled/duplicate frame entering exit phase at i=%d" % i)

        # Verify exit eases back smoothly toward 1.0x by the end of the phase
        tail_frames = read_frames(max(f_ce + 6, f_end - 8), max(f_ce + 10, f_end - 2))
        self.assertTrue(tail_frames)
        self.assertLess(
            box_width(tail_frames[-1]), ce_widths[-1] * 0.90,
            "exit phase did not smoothly ease out from climax zoom (%d -> %d)"
            % (ce_widths[-1], box_width(tail_frames[-1])),
        )

        # 3. engage 1.0x interior: smooth frame-by-frame motion without stalls or jump cuts
        eng_start = f_be + 10
        eng_frames = read_frames(eng_start, eng_start + 24)
        self.assertEqual(len(eng_frames), 24)
        for i in range(len(eng_frames) - 1):
            self.assertGreater(center_luma(eng_frames[i]), 25.0)
            m = visible_mad(eng_frames[i], eng_frames[i + 1])
            self.assertGreater(m, 0.4, "stalled frame in 1.0x engage at offset %d (mad=%.3f)" % (i, m))
            self.assertLess(m, 25.0, "abrupt jump in 1.0x engage at offset %d (mad=%.3f)" % (i, m))


if __name__ == "__main__":
    unittest.main()

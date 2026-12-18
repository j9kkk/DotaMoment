"""Template package tests: loading, schema validation, shipped templates."""
import copy
import os
import shutil
import sys
import tempfile
import unittest

import yaml

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))

import templates  # noqa: E402
from templates import TemplateError, load_template, load_templates  # noqa: E402


def shipped_dir():
    return templates.default_templates_dir()


class ShippedTemplateTests(unittest.TestCase):
    def setUp(self):
        self.root = shipped_dir()
        self.t16 = load_template("esports-clean-16x9", self.root)
        self.t916 = load_template("vertical-hype-9x16", self.root)
        self.tdouyin = load_template("douyin-headline-9x16", self.root)

    def test_load_templates_lists_all_shipped_packages(self):
        loaded = {t.id: t for t in load_templates(self.root)}
        self.assertIn("esports-clean-16x9", loaded)
        self.assertIn("vertical-hype-9x16", loaded)
        self.assertIn("douyin-headline-9x16", loaded)
        self.assertNotIn("_assets", loaded)
        self.assertTrue(loaded["esports-clean-16x9"].is_default)
        self.assertFalse(loaded["vertical-hype-9x16"].is_default)
        self.assertFalse(loaded["douyin-headline-9x16"].is_default)

    def test_esports_clean_16x9_contract(self):
        t = self.t16
        self.assertEqual(t.id, "esports-clean-16x9")
        self.assertEqual(t.name, "电竞简洁风 (16:9)")
        self.assertEqual(t.aspect, "16:9")
        self.assertEqual((t.width, t.height, t.fps), (1920, 1080, 60))
        self.assertTrue(t.is_default)
        self.assertEqual(t.layout.mode, "fit")
        self.assertAlmostEqual(t.intro.duration_sec, 2.5)
        self.assertTrue(t.intro.enabled)
        self.assertAlmostEqual(t.outro.duration_sec, 2.0)
        self.assertTrue(t.outro.enabled)
        self.assertEqual(t.transition.type, "fade")
        self.assertAlmostEqual(t.transition.duration_sec, 0.6)
        self.assertTrue(t.badge.enabled)
        self.assertEqual(t.badge.position, "top_right")
        self.assertEqual(t.badge.accent_color, "#ffb020")
        self.assertTrue(t.description)
        self.assertTrue(t.intro.title_template)
        self.assertTrue(t.outro.title_template)

    def test_vertical_hype_9x16_contract(self):
        t = self.t916
        self.assertEqual(t.id, "vertical-hype-9x16")
        self.assertEqual(t.name, "竖屏高燃风 (9:16)")
        self.assertEqual(t.aspect, "9:16")
        self.assertEqual((t.width, t.height, t.fps), (1080, 1920, 60))
        self.assertFalse(t.is_default)
        self.assertEqual(t.layout.mode, "blur_pad")
        self.assertAlmostEqual(t.layout.crop_width_ratio, 0.62)
        self.assertAlmostEqual(t.layout.blur_sigma, 28.0)
        self.assertAlmostEqual(t.layout.fg_y_ratio, 0.50)
        self.assertAlmostEqual(t.intro.duration_sec, 2.0)
        self.assertAlmostEqual(t.outro.duration_sec, 2.0)
        self.assertEqual(t.transition.type, "fade")
        self.assertAlmostEqual(t.transition.duration_sec, 0.5)
        self.assertTrue(t.badge.enabled)
        self.assertEqual(t.badge.position, "bottom_center")
        self.assertEqual(t.badge.accent_color, "#ff3b5c")
        self.assertFalse(t.watermark.enabled)
        self.assertFalse(t.headline.enabled)
        self.assertIn("{hero_cn}", t.intro.title_template)
        self.assertIn("{kda}", t.intro.subtitle_template)

    def test_douyin_headline_9x16_contract(self):
        t = self.tdouyin
        self.assertEqual(t.id, "douyin-headline-9x16")
        self.assertEqual(t.aspect, "9:16")
        self.assertEqual((t.width, t.height, t.fps), (1080, 1920, 60))
        self.assertFalse(t.is_default)
        self.assertEqual(t.layout.mode, "blur_pad")
        self.assertTrue(t.headline.enabled)
        self.assertIn("{hero_cn}", t.headline.top_title_template)
        self.assertIn("{kda}", t.headline.bottom_stats_template)
        self.assertEqual(t.headline.accent_color, "#ffbe0b")
        self.assertFalse(t.watermark.enabled)

    def test_directory_and_bgm_resolution(self):
        self.assertTrue(self.t16.directory.endswith(os.path.join("esports-clean-16x9")))
        self.assertIsNone(self.t16.bgm_path())
        with open(os.path.join(self.t16.directory, "template.yaml"), encoding="utf-8") as fh:
            data = yaml.safe_load(fh)
        data["audio"]["bgm_file"] = "assets/hype.wav"
        t = templates.validate_template(data, expected_id="esports-clean-16x9",
                                        directory="/templates/esports-clean-16x9")
        self.assertEqual(t.bgm_path(), "/templates/esports-clean-16x9/assets/hype.wav")


class TemplateValidationTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        base = load_template("esports-clean-16x9", shipped_dir())
        with open(os.path.join(base.directory, "template.yaml"), encoding="utf-8") as fh:
            cls.base = yaml.safe_load(fh)

    def setUp(self):
        self.tmp = tempfile.mkdtemp(prefix="tpl-test-")

    def tearDown(self):
        shutil.rmtree(self.tmp, ignore_errors=True)

    def _write(self, template_id, data):
        d = os.path.join(self.tmp, template_id)
        os.makedirs(d, exist_ok=True)
        with open(os.path.join(d, "template.yaml"), "w", encoding="utf-8") as fh:
            if isinstance(data, str):
                fh.write(data)
            else:
                yaml.safe_dump(data, fh, allow_unicode=True, sort_keys=False)
        return template_id

    def _bad(self, mutate, template_id="esports-clean-16x9"):
        data = copy.deepcopy(self.base)
        mutate(data)
        self._write(template_id, data)
        with self.assertRaises(TemplateError):
            load_template(template_id, self.tmp)

    def test_valid_template_roundtrip(self):
        self._write("esports-clean-16x9", self.base)
        t = load_template("esports-clean-16x9", self.tmp)
        self.assertEqual(t.id, "esports-clean-16x9")

    def test_missing_template_directory(self):
        with self.assertRaises(TemplateError) as ctx:
            load_template("no-such-template", self.tmp)
        self.assertIn("no-such-template", str(ctx.exception))
        self.assertIn("template.yaml", str(ctx.exception))

    def test_invalid_template_id_format(self):
        for bad in ("../etc", "UPPER", "", "a/b", "-lead", "x" * 80):
            with self.assertRaises(TemplateError):
                load_template(bad, self.tmp)

    def test_missing_templates_dir(self):
        with self.assertRaises(TemplateError):
            load_templates(os.path.join(self.tmp, "nope"))

    def test_broken_yaml_and_empty_file(self):
        for content in ("id: [unclosed", "", "null\n", "[]\n", "- a\n- b\n"):
            self._write("esports-clean-16x9", content)
            with self.assertRaises(TemplateError):
                load_template("esports-clean-16x9", self.tmp)

    def test_id_must_match_directory_name(self):
        self._bad(lambda d: d.__setitem__("id", "other-id"))

    def test_id_charset(self):
        self._bad(lambda d: d.__setitem__("id", "Bad ID"))

    def test_missing_required_fields(self):
        for key in ("id", "name", "aspect", "width", "height", "fps",
                    "layout", "intro", "outro", "transition", "badge"):
            self._bad(lambda d, k=key: d.pop(k))

    def test_aspect_must_be_supported_and_match_dimensions(self):
        self._bad(lambda d: d.__setitem__("aspect", "4:3"))
        self._bad(lambda d: (d.__setitem__("width", 1080), d.__setitem__("height", 1920)))
        self._bad(lambda d: d.__setitem__("width", 1921))

    def test_fps_and_bool_types(self):
        self._bad(lambda d: d.__setitem__("fps", 0))
        self._bad(lambda d: d.__setitem__("fps", "60"))
        self._bad(lambda d: d.__setitem__("fps", True))
        self._bad(lambda d: d.__setitem__("is_default", "yes"))

    def test_layout_validation(self):
        self._bad(lambda d: d["layout"].__setitem__("mode", "stretch"))
        self._bad(lambda d: d["layout"].__setitem__("crop_width_ratio", 0.0))
        self._bad(lambda d: d["layout"].__setitem__("fg_y_ratio", 1.5))
        self._bad(lambda d: d["layout"].__setitem__("blur_sigma", -1))
        self._bad(lambda d: (d["layout"].__setitem__("mode", "blur_pad"),
                             d["layout"].__setitem__("crop_width_ratio", 1.0)))

    def test_card_validation(self):
        self._bad(lambda d: d["intro"].__setitem__("duration_sec", 0))
        self._bad(lambda d: d["intro"].__setitem__("duration_sec", -1))
        self._bad(lambda d: d["outro"].__setitem__("enabled", "true"))
        self._bad(lambda d: d["intro"].__setitem__("title_template", 123))
        # disabled card may carry duration 0
        data = copy.deepcopy(self.base)
        data["intro"]["enabled"] = False
        data["intro"]["duration_sec"] = 0
        self._write("esports-clean-16x9", data)
        self.assertFalse(load_template("esports-clean-16x9", self.tmp).intro.enabled)

    def test_transition_validation(self):
        self._bad(lambda d: d["transition"].__setitem__("type", "spin"))
        self._bad(lambda d: d["transition"].__setitem__("duration_sec", -0.1))
        self._bad(lambda d: d["transition"].__setitem__("duration_sec", 9))

    def test_badge_validation(self):
        self._bad(lambda d: d["badge"].__setitem__("position", "middle"))
        self._bad(lambda d: d["badge"].__setitem__("accent_color", "red"))
        self._bad(lambda d: d["badge"].__setitem__("accent_color", "#fff"))
        self._bad(lambda d: d["badge"].__setitem__("margin_x", -1))
        self._bad(lambda d: d["badge"].__setitem__("margin_y", "10"))

    def test_audio_validation(self):
        self._bad(lambda d: d["audio"].__setitem__("bgm_volume", 5))
        self._bad(lambda d: d["audio"].__setitem__("duck_game_volume", 2))
        self._bad(lambda d: d["audio"].__setitem__("bgm_file", 42))

    def test_audio_section_is_optional(self):
        data = copy.deepcopy(self.base)
        data.pop("audio")
        self._write("esports-clean-16x9", data)
        t = load_template("esports-clean-16x9", self.tmp)
        self.assertEqual(t.audio.bgm_file, "")
        self.assertAlmostEqual(t.audio.bgm_volume, 0.25)

    def test_watermark_and_headline_are_optional_with_defaults(self):
        data = copy.deepcopy(self.base)
        data.pop("watermark", None)
        data.pop("headline", None)
        self._write("esports-clean-16x9", data)
        t = load_template("esports-clean-16x9", self.tmp)
        self.assertFalse(t.watermark.enabled)
        self.assertEqual(t.watermark.text, "DotaMoment")
        self.assertEqual(t.watermark.position, "bottom_right")
        self.assertEqual((t.watermark.margin_x, t.watermark.margin_y), (36, 28))
        self.assertAlmostEqual(t.watermark.opacity, 0.65)
        self.assertFalse(t.headline.enabled)
        self.assertEqual(t.headline.top_title_template, "")
        self.assertEqual(t.headline.accent_color, t.badge.accent_color)

    def test_watermark_validation(self):
        self._bad(lambda d: d.__setitem__("watermark", "bad"))
        self._bad(lambda d: d.__setitem__("watermark", {"position": "top_center"}))
        self._bad(lambda d: d.__setitem__("watermark", {"opacity": 1.5}))
        self._bad(lambda d: d.__setitem__("watermark", {"opacity": -0.1}))
        self._bad(lambda d: d.__setitem__("watermark", {"margin_x": -5}))
        self._bad(lambda d: d.__setitem__("watermark", {"enabled": "yes"}))

    def test_headline_validation(self):
        self._bad(lambda d: d.__setitem__("headline", ["bad"]))
        self._bad(lambda d: d.__setitem__("headline", {"enabled": 1}))
        self._bad(lambda d: d.__setitem__("headline", {"accent_color": "gold"}))
        self._bad(lambda d: d.__setitem__("headline", {"top_title_template": 123}))
        # accent_color omitted inherits badge.accent_color
        data = copy.deepcopy(self.base)
        data["headline"] = {"enabled": True, "top_title_template": "{hero_cn}"}
        self._write("esports-clean-16x9", data)
        t = load_template("esports-clean-16x9", self.tmp)
        self.assertTrue(t.headline.enabled)
        self.assertEqual(t.headline.accent_color, t.badge.accent_color)


class TextFormattingTests(unittest.TestCase):
    def test_placeholders_and_separator_cleanup(self):
        meta = {
            "hero_name": "npc_dota_hero_antimage",
            "match_id": 9115058345,
            "kills": 18,
            "deaths": 2,
            "assists": 11,
            "win": True,
        }
        ctx = templates.build_text_context(meta, 3, render_options={"custom_tag": "抖音@老陈"})
        self.assertEqual(ctx["hero_cn"], "敌法师")
        self.assertEqual(ctx["kda"], "18 / 2 / 11")
        self.assertEqual(ctx["result_cn"], "胜利")
        self.assertEqual(ctx["custom_tag"], "抖音@老陈")
        self.assertEqual(
            templates.format_template_text("{hero_cn} · {kda} · {result_cn} · {custom_tag}", ctx),
            "敌法师 · 18 / 2 / 11 · 胜利 · 抖音@老陈",
        )

    def test_explicit_hero_cn_takes_precedence(self):
        ctx = templates.build_text_context(
            {"hero_name": "npc_dota_hero_monkey_king", "hero_cn": "大圣"}, 1)
        self.assertEqual(ctx["hero_cn"], "大圣")

    def test_empty_optional_fields_never_leave_orphan_separators(self):
        ctx = templates.build_text_context(
            {"hero_name": "npc_dota_hero_antimage", "match_id": 9115058345}, 2)
        self.assertEqual(ctx["kda"], "")
        self.assertEqual(ctx["result_cn"], "")
        self.assertEqual(ctx["custom_tag"], "")
        self.assertEqual(
            templates.format_template_text("{kda} · {result_cn} · MATCH {match_id}", ctx),
            "MATCH 9115058345",
        )
        self.assertEqual(
            templates.format_template_text("{hero_cn} · {kda} · {result_cn} · {custom_tag}", ctx),
            "敌法师",
        )
        self.assertEqual(
            templates.format_template_text("{kda} · {result_cn}", ctx),
            "",
        )
        # Non-separator lines keep original spacing
        self.assertEqual(
            templates.format_template_text("unknown {nope} placeholder", ctx),
            "unknown  placeholder",
        )


if __name__ == "__main__":
    unittest.main()

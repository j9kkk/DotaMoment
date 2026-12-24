"""Template package tests: loading, schema validation, shipped templates."""
import copy
import dataclasses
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
        self.t16 = load_template("cinema-combat-16x9", self.root)
        self.t916 = load_template("vertical-hype-9x16", self.root)
        self.tphonk = load_template("phonk-montage-9x16", self.root)
        self.trush = load_template("combat-rush-9x16", self.root)

    def test_load_templates_lists_all_shipped_packages(self):
        loaded = {t.id: t for t in load_templates(self.root)}
        self.assertEqual(
            set(loaded.keys()),
            {
                "cinema-combat-16x9", "combat-rush-9x16",
                "phonk-montage-9x16", "pro-cast-16x9", "vertical-hype-9x16",
            },
        )
        self.assertNotIn("_assets", loaded)
        self.assertTrue(loaded["cinema-combat-16x9"].is_default)
        self.assertFalse(loaded["vertical-hype-9x16"].is_default)
        self.assertFalse(loaded["phonk-montage-9x16"].is_default)
        self.assertFalse(loaded["combat-rush-9x16"].is_default)
        self.assertFalse(loaded["pro-cast-16x9"].is_default)

    def test_viral_shipped_templates_contracts(self):
        ph = load_template("phonk-montage-9x16", self.root)
        self.assertEqual((ph.aspect, ph.width, ph.height, ph.fps), ("9:16", 1080, 1920, 60))
        self.assertFalse(ph.intro.enabled)
        self.assertEqual(ph.outro.style, "phonk_dark")
        self.assertEqual(ph.headline.style, "phonk_cyber")
        self.assertEqual(ph.badge.style, "phonk_slash")
        self.assertEqual(ph.effects.color_grade, "phonk_dark")
        self.assertTrue(ph.effects.rgb_glitch)
        self.assertTrue(ph.effects.impact_shake)
        self.assertGreater(ph.effects.vignette, 0.3)
        self.assertEqual(ph.editing.mode, "combat_fast")
        self.assertTrue(ph.editing.hook_preview)
        self.assertTrue(ph.editing.trim_dead_air)
        self.assertTrue(ph.editing.speed_ramp)
        self.assertAlmostEqual(ph.editing.climax_zoom, 1.28)
        self.assertTrue(ph.editing.climax_shake)
        self.assertAlmostEqual(ph.editing.spell_bloom, 0.40)
        self.assertAlmostEqual(ph.editing.hit_stop_sec, 0.10)
        self.assertTrue(ph.editing.impact_sfx)
        self.assertAlmostEqual(ph.editing.target_clip_sec, 9.0)
        self.assertEqual(ph.audio.bgm_file, "hype")
        self.assertTrue(ph.audio.smart_duck)
        self.assertTrue(ph.audio.loudnorm)
        self.assertTrue(ph.callout.enabled)

    def test_combat_montage_templates_contracts(self):
        editing_fields = {f.name for f in dataclasses.fields(templates.Editing)}
        self.assertEqual(
            editing_fields,
            {
                "mode", "hook_preview", "trim_dead_air", "speed_ramp",
                "climax_speed", "climax_zoom", "climax_shake", "spell_bloom",
                "cinema_bars", "hit_stop_sec", "impact_sfx", "target_clip_sec",
            },
        )
        cinema = load_template("cinema-combat-16x9", self.root)
        self.assertEqual((cinema.aspect, cinema.width, cinema.height, cinema.fps), ("16:9", 1920, 1080, 60))
        self.assertEqual(cinema.editing.mode, "cinema_montage")
        self.assertTrue(cinema.editing.hook_preview)
        self.assertTrue(cinema.editing.trim_dead_air)
        self.assertTrue(cinema.editing.speed_ramp)
        self.assertAlmostEqual(cinema.editing.hit_stop_sec, 0.08)
        self.assertTrue(cinema.editing.impact_sfx)
        self.assertEqual(cinema.audio.bgm_file, "epic")
        self.assertAlmostEqual(cinema.audio.bgm_volume, 0.36)
        self.assertAlmostEqual(cinema.audio.duck_game_volume, 0.78)
        self.assertTrue(cinema.audio.smart_duck)
        self.assertTrue(cinema.audio.loudnorm)
        self.assertTrue(cinema.callout.enabled)

        rush = load_template("combat-rush-9x16", self.root)
        self.assertEqual((rush.aspect, rush.width, rush.height, rush.fps), ("9:16", 1080, 1920, 60))
        self.assertEqual(rush.editing.mode, "combat_fast")
        self.assertTrue(rush.editing.hook_preview)
        self.assertTrue(rush.editing.trim_dead_air)
        self.assertTrue(rush.editing.speed_ramp)
        self.assertAlmostEqual(rush.editing.hit_stop_sec, 0.10)
        self.assertTrue(rush.editing.impact_sfx)
        self.assertEqual(rush.audio.bgm_file, "edm")
        self.assertAlmostEqual(rush.audio.bgm_volume, 0.38)
        self.assertAlmostEqual(rush.audio.duck_game_volume, 0.75)
        self.assertTrue(rush.audio.smart_duck)
        self.assertTrue(rush.audio.loudnorm)
        self.assertTrue(rush.callout.enabled)

        pro = load_template("pro-cast-16x9", self.root)
        self.assertEqual((pro.aspect, pro.width, pro.height, pro.fps), ("16:9", 1920, 1080, 60))
        self.assertEqual(pro.name, "赛事纯享解说 (16:9)")
        self.assertFalse(pro.is_default)
        self.assertEqual(pro.layout.mode, "fit")
        self.assertEqual(pro.effects.color_grade, "natural_pro")
        self.assertAlmostEqual(pro.effects.vignette, 0.15)
        self.assertEqual(pro.effects.clip_flash, "none")
        self.assertFalse(pro.effects.rgb_glitch)
        self.assertFalse(pro.effects.impact_shake)
        self.assertEqual(pro.editing.mode, "cinema_montage")
        self.assertFalse(pro.editing.hook_preview)
        self.assertTrue(pro.editing.trim_dead_air)
        self.assertTrue(pro.editing.speed_ramp)
        self.assertAlmostEqual(pro.editing.climax_speed, 0.72)
        self.assertAlmostEqual(pro.editing.climax_zoom, 1.12)
        self.assertFalse(pro.editing.climax_shake)
        self.assertAlmostEqual(pro.editing.spell_bloom, 0.12)
        self.assertAlmostEqual(pro.editing.cinema_bars, 0.0)
        self.assertAlmostEqual(pro.editing.hit_stop_sec, 0.0)
        self.assertFalse(pro.editing.impact_sfx)
        self.assertAlmostEqual(pro.editing.target_clip_sec, 11.0)
        self.assertEqual(pro.audio.bgm_file, "epic")
        self.assertAlmostEqual(pro.audio.bgm_volume, 0.22)
        self.assertAlmostEqual(pro.audio.duck_game_volume, 0.90)
        self.assertTrue(pro.audio.smart_duck)
        self.assertTrue(pro.audio.loudnorm)
        self.assertTrue(pro.callout.enabled)

    def test_cinema_combat_16x9_default_contract(self):
        t = self.t16
        self.assertEqual(t.id, "cinema-combat-16x9")
        self.assertEqual(t.aspect, "16:9")
        self.assertEqual((t.width, t.height, t.fps), (1920, 1080, 60))
        self.assertTrue(t.is_default)
        self.assertEqual(t.layout.mode, "fit")
        self.assertFalse(t.intro.enabled)
        self.assertTrue(t.outro.enabled)
        self.assertTrue(t.badge.enabled)
        self.assertTrue(t.description)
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

    def test_phonk_headline_9x16_contract(self):
        t = self.tphonk
        self.assertEqual(t.id, "phonk-montage-9x16")
        self.assertEqual(t.aspect, "9:16")
        self.assertEqual((t.width, t.height, t.fps), (1080, 1920, 60))
        self.assertFalse(t.is_default)
        self.assertEqual(t.layout.mode, "blur_pad")
        self.assertTrue(t.headline.enabled)
        self.assertIn("{hero_cn}", t.headline.top_title_template)

    def test_directory_and_bgm_resolution(self):
        self.assertTrue(self.t916.directory.endswith(os.path.join("vertical-hype-9x16")))
        self.assertIsNone(self.t916.bgm_path())
        with open(os.path.join(self.t916.directory, "template.yaml"), encoding="utf-8") as fh:
            data = yaml.safe_load(fh)
        data["audio"]["bgm_file"] = "assets/hype.wav"
        t = templates.validate_template(data, expected_id="vertical-hype-9x16",
                                        directory="/templates/vertical-hype-9x16")
        self.assertEqual(t.bgm_path(), "/templates/vertical-hype-9x16/assets/hype.wav")


class TemplateValidationTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        base = load_template("cinema-combat-16x9", shipped_dir())
        with open(os.path.join(base.directory, "template.yaml"), encoding="utf-8") as fh:
            cls.base = yaml.safe_load(fh)
        cls.base["id"] = "esports-clean-16x9"
        cls.base["intro"] = {
            "enabled": True,
            "duration_sec": 2.5,
            "title_template": "HIGHLIGHT",
            "subtitle_template": "{hero_cn}",
        }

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

    def test_viral_style_and_effects_validation(self):
        self._bad(lambda d: d["intro"].__setitem__("style", "neon_rainbow"))
        self._bad(lambda d: d["badge"].__setitem__("style", "comic"))
        self._bad(lambda d: d["badge"].__setitem__("animate", "bounce"))
        self._bad(lambda d: d["badge"].__setitem__("bilingual", "yes"))
        self._bad(lambda d: d.__setitem__("headline", {"style": "unknown"}))
        self._bad(lambda d: d.__setitem__("headline", {"secondary_color": "white"}))
        self._bad(lambda d: d.__setitem__("effects", "bad"))
        self._bad(lambda d: d.__setitem__("effects", {"color_grade": "sepia"}))
        self._bad(lambda d: d.__setitem__("effects", {"clip_flash": "red"}))
        self._bad(lambda d: d.__setitem__("effects", {"vignette": 1.5}))
        self._bad(lambda d: d.__setitem__("effects", {"bg_dim": 0.9}))
        self._bad(lambda d: d.__setitem__("effects", {"progress_bar_color": "gold"}))
        self._bad(lambda d: d.__setitem__("effects", {"rgb_glitch": 1}))
        self._bad(lambda d: d.__setitem__("effects", {"audio_fade_sec": 9.0}))
        self._bad(lambda d: d.__setitem__("editing", "bad"))
        self._bad(lambda d: d.__setitem__("editing", {"mode": "magic"}))
        self._bad(lambda d: d.__setitem__("editing", {"climax_zoom": 2.5}))
        self._bad(lambda d: d.__setitem__("editing", {"spell_bloom": 1.2}))
        self._bad(lambda d: d.__setitem__("editing", {"cinema_bars": 0.4}))
        self._bad(lambda d: d.__setitem__("editing", {"target_clip_sec": 1.0}))
        self._bad(lambda d: d.__setitem__("editing", {"hit_stop_sec": 0.5}))
        self._bad(lambda d: d.__setitem__("editing", {"climax_speed": 1.5}))
        self._bad(lambda d: d.__setitem__("audio", {"smart_duck": "yes"}))
        self._bad(lambda d: d.__setitem__("audio", {"loudnorm": 1}))
        self._bad(lambda d: d.__setitem__("callout", "bad"))
        self._bad(lambda d: d.__setitem__("callout", {"style": "unknown"}))
        self._bad(lambda d: d.__setitem__("callout", {"position": "middle"}))
        self._bad(lambda d: d.__setitem__("callout", {"duration_sec": 0.1}))
        self._bad(lambda d: d.__setitem__("callout", {"delay_sec": -1.0}))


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

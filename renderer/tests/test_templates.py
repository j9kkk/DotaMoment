"""Tests for Go-resolved TemplateSpec v2 snapshot loading and text formatting."""
import copy
import dataclasses
import json
import os
import sys
import unittest

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))

import templates  # noqa: E402
from templates import Template, TemplateError, load_template, load_templates  # noqa: E402


def shipped_dir():
    return templates.default_templates_dir()


class ShippedTemplateSnapshotTests(unittest.TestCase):
    def setUp(self):
        self.root = shipped_dir()
        self.t16 = load_template("cinema-combat-16x9", self.root)
        self.t916 = load_template("vertical-hype-9x16", self.root)
        self.tphonk = load_template("phonk-montage-9x16", self.root)
        self.trush = load_template("combat-rush-9x16", self.root)
        self.tpro = load_template("pro-cast-16x9", self.root)

    def test_load_templates_lists_all_shipped_packages(self):
        loaded = {t.id: t for t in load_templates(self.root)}
        self.assertEqual(
            set(loaded.keys()),
            {
                "cinema-combat-16x9", "clutch-cinema-16x9", "combat-rush-9x16",
                "cyber-neon-9x16", "dnb-rampage-9x16", "douyin-viral-9x16",
                "esports-clean-16x9", "hero-aura-16x9", "phonk-montage-9x16",
                "pro-cast-16x9", "retro-film-16x9", "sniper-lock-16x9",
                "support-mvp-9x16", "support-tactical-16x9", "vertical-hype-9x16",
            },
        )
        self.assertTrue(loaded["cinema-combat-16x9"].is_default)
        self.assertEqual(loaded["cinema-combat-16x9"].tier, "free")
        self.assertEqual(loaded["combat-rush-9x16"].tier, "premium")
        self.assertEqual(loaded["combat-rush-9x16"].extra_credits, 2)
        self.assertEqual(loaded["phonk-montage-9x16"].tier, "premium")
        self.assertEqual(loaded["phonk-montage-9x16"].extra_credits, 2)
        for tpl in loaded.values():
            self.assertEqual(tpl.spec_version, 2)
            self.assertEqual(len(tpl.template_hash), 64)
            expected_seg = "segmenter.montage" if tpl.editing.mode == "montage" else "segmenter.standard"
            self.assertIn(expected_seg, tpl.required_features)

    def test_editing_mode_and_preset_contracts(self):
        editing_fields = {f.name for f in dataclasses.fields(templates.Editing)}
        self.assertIn("mode", editing_fields)
        self.assertIn("preset", editing_fields)
        self.assertIn("sequencing", editing_fields)

        self.assertEqual((self.t16.editing.mode, self.t16.editing.preset), ("montage", "cinema_montage"))
        self.assertEqual((self.trush.editing.mode, self.trush.editing.preset), ("montage", "combat_fast"))
        self.assertEqual((self.tphonk.editing.mode, self.tphonk.editing.preset), ("montage", "combat_fast"))
        self.assertEqual((self.tpro.editing.mode, self.tpro.editing.preset), ("montage", "pro_cast"))
        self.assertEqual((self.t916.editing.mode, self.t916.editing.preset), ("none", "none"))

    def test_shipped_template_dimensions_and_effects(self):
        self.assertEqual((self.t16.aspect, self.t16.width, self.t16.height, self.t16.fps), ("16:9", 1920, 1080, 60))
        self.assertEqual((self.t916.aspect, self.t916.width, self.t916.height, self.t916.fps), ("9:16", 1080, 1920, 60))
        self.assertEqual(self.tphonk.effects.color_grade, "phonk_dark")
        self.assertTrue(self.tphonk.effects.rgb_glitch)
        self.assertTrue(self.tphonk.effects.impact_shake)
        self.assertEqual(self.tpro.effects.color_grade, "natural_pro")
        self.assertAlmostEqual(self.tpro.editing.climax_speed, 0.72)
        self.assertTrue(self.t916.directory.endswith(os.path.join("vertical-hype-9x16")))
        self.assertIsNone(self.t916.bgm_path())

    def test_from_snapshot_rejects_bad_spec_version_and_id(self):
        with open(templates.default_resolved_bundle_path(), "r", encoding="utf-8") as fh:
            bundle = json.load(fh)
        sample = copy.deepcopy(bundle["templates"][0])
        parsed = Template.from_snapshot(sample, directory="/tmp/tpl")
        self.assertEqual(parsed.id, sample["id"])

        bad_ver = copy.deepcopy(sample)
        bad_ver["spec_version"] = 1
        with self.assertRaises(TemplateError):
            Template.from_snapshot(bad_ver)

        bad_id = copy.deepcopy(sample)
        bad_id["id"] = "../evil"
        with self.assertRaises(TemplateError):
            Template.from_snapshot(bad_id)

        with self.assertRaises(TemplateError):
            load_template("no-such-template", self.root)

    def test_placeholder_formatting_and_cleanup(self):
        ctx = templates.build_text_context(
            {"hero_name": "npc_dota_hero_nevermore", "kills": 12, "deaths": 0, "assists": 8, "win": True, "match_id": 123},
            clip_count=3,
            render_options={"custom_tag": "@MidOrFeed"},
        )
        self.assertEqual(ctx["hero_cn"], "影魔")
        self.assertEqual(ctx["kda"], "12 / 0 / 8")
        self.assertEqual(ctx["result_cn"], "胜利")
        self.assertEqual(ctx["custom_tag"], "@MidOrFeed")
        self.assertEqual(
            templates.format_template_text("{hero_cn} · {missing} · {kda}", ctx),
            "影魔 · 12 / 0 / 8",
        )


if __name__ == "__main__":
    unittest.main()

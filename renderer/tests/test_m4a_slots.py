"""M4-A unit & integration tests: semantic slots, LUT3D, hero theme, static PNG cache,
short-window event plugins, CC0 SFX packs, cover layout registry, and 15-template catalog."""

from __future__ import annotations

import dataclasses
import os
import shutil
import subprocess
import tempfile
import unittest
from unittest import mock

import compositor
import compositor_assets
import cover
import montage
import templates
import worker
from style_registry import COVER_LAYOUTS, EVENT_PLUGINS

REPO_ROOT = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
TEMPLATES_DIR = os.path.join(REPO_ROOT, "templates")


class TestM4ASemanticSlots(unittest.TestCase):
    def setUp(self) -> None:
        self.all_templates = templates.load_templates(TEMPLATES_DIR)
        self.by_id = {t.id: t for t in self.all_templates}

    def test_15_templates_loaded_and_all_required_features_supported_by_worker(self) -> None:
        self.assertEqual(len(self.all_templates), 15)
        landscape = [t for t in self.all_templates if t.aspect == "16:9"]
        portrait = [t for t in self.all_templates if t.aspect == "9:16"]
        self.assertEqual(len(landscape), 8)
        self.assertEqual(len(portrait), 7)

        worker_feats = set(worker.DEFAULT_WORKER_FEATURES)
        for tpl in self.all_templates:
            missing = set(tpl.required_features) - worker_feats
            self.assertEqual(missing, set(), f"template {tpl.id} requires unsupported features: {missing}")

    def test_lut3d_filter_resolves_for_lut_templates_and_omits_for_m0_templates(self) -> None:
        # M0 template has no LUT -> None (preserves 0-byte golden diff)
        self.assertIsNone(compositor._lut3d_filter(self.by_id["cinema-combat-16x9"]))

        # M4-A LUT template emits nearest lut3d filter pointing to existing .cube file
        for tid in ("support-tactical-16x9", "sniper-lock-16x9", "clutch-cinema-16x9",
                    "retro-film-16x9", "cyber-neon-9x16"):
            tpl = self.by_id[tid]
            lut_path = compositor._resolve_lut_path(tpl)
            self.assertIsNotNone(lut_path, tid)
            self.assertTrue(os.path.isfile(lut_path or ""), tid)
            flt = compositor._lut3d_filter(tpl)
            self.assertIn("lut3d=file=", flt or "")
            self.assertIn("interp=nearest", flt or "")

    def test_remote_asset_cache_extensionless_lut_works_with_real_ffmpeg(self) -> None:
        if shutil.which("ffmpeg") is None:
            self.skipTest("ffmpeg not installed on host")
        src_cube = os.path.join(TEMPLATES_DIR, "_assets", "luts", "esports_crisp.cube")
        tpl = self.by_id["support-tactical-16x9"]
        with tempfile.TemporaryDirectory() as cache_dir:
            # Simulate AssetCache storing content at extensionless SHA-256 path with NO local templates dir
            extless_path = os.path.join(cache_dir, "a" * 64)
            shutil.copy2(src_cube, extless_path)
            remote_tpl = dataclasses.replace(tpl, directory="").with_resolved_assets({
                "_assets/luts/esports_crisp.cube": extless_path,
            })
            resolved = compositor._resolve_lut_path(remote_tpl)
            self.assertIsNotNone(resolved)
            self.assertTrue((resolved or "").endswith(".cube"))
            self.assertTrue(os.path.isfile(resolved or ""))
            flt = compositor._lut3d_filter(remote_tpl)
            self.assertIsNotNone(flt)
            proc = subprocess.run([
                "ffmpeg", "-hide_banner", "-loglevel", "error", "-y",
                "-f", "lavfi", "-i", "color=c=blue:s=64x64:d=0.1",
                "-vf", flt or "",
                "-f", "null", "-",
            ], capture_output=True, text=True)
            self.assertEqual(proc.returncode, 0, proc.stderr)

    def test_hero_theme_inject_derives_deterministic_palette_without_mutating_non_theme_templates(self) -> None:
        base = self.by_id["cinema-combat-16x9"]
        self.assertIs(compositor.apply_hero_theme_override(base, "nevermore"), base)

        themed = self.by_id["hero-aura-16x9"]
        over_a = compositor.apply_hero_theme_override(themed, "nevermore")
        over_a2 = compositor.apply_hero_theme_override(themed, "nevermore")
        over_b = compositor.apply_hero_theme_override(themed, "crystal_maiden")
        self.assertEqual(over_a.badge.accent_color, over_a2.badge.accent_color)
        self.assertNotEqual(over_a.badge.accent_color, over_b.badge.accent_color)
        self.assertTrue(over_a.badge.accent_color.startswith("#"))
        self.assertEqual(len(over_a.badge.accent_color), 7)
        self.assertEqual(over_a.effects.progress_bar_color, over_a.badge.accent_color)

    def test_static_overlay_png_cache_avoids_duplicate_pillow_renders(self) -> None:
        if compositor.Image is None:
            self.skipTest("Pillow not installed on host")
        tpl = self.by_id["douyin-viral-9x16"]
        ctx = compositor.card_context({
            "match_id": 777, "hero_name": "npc_dota_hero_nevermore",
            "kills": 15, "deaths": 1, "assists": 8, "win": True,
        }, 2)
        with tempfile.TemporaryDirectory() as cache_dir, \
             tempfile.TemporaryDirectory() as out1, \
             tempfile.TemporaryDirectory() as out2, \
             mock.patch.dict(os.environ, {"STATIC_OVERLAY_CACHE_DIR": cache_dir}):
            with mock.patch("compositor_cards.render_headline_png", wraps=compositor.render_headline_png) as spy:
                res1 = compositor.prepare_assets(tpl, ["RAMPAGE"], ctx, out1)
                res2 = compositor.prepare_assets(tpl, ["RAMPAGE"], ctx, out2)
                self.assertEqual(spy.call_count, 1, "Second render should hit static PNG cache")
            self.assertTrue(os.path.isfile(res1["headline"]))
            self.assertTrue(os.path.isfile(res2["headline"]))
            self.assertEqual(os.path.getsize(res1["headline"]), os.path.getsize(res2["headline"]))

    def test_short_window_event_plugins_use_bounded_decode_inputs_and_setpts(self) -> None:
        if compositor.Image is None:
            self.skipTest("Pillow not installed on host")
        self.assertEqual(
            set(EVENT_PLUGINS.names()),
            {"chapter_card", "crosshair", "distance_callout", "kill_counter"},
        )
        with tempfile.TemporaryDirectory() as tmpdir:
            for tid, expected_plugins in (
                ("support-tactical-16x9", {"chapter_card"}),
                ("hero-aura-16x9", {"kill_counter"}),
                ("sniper-lock-16x9", {"crosshair", "distance_callout"}),
                ("dnb-rampage-9x16", {"kill_counter", "distance_callout"}),
            ):
                tpl = self.by_id[tid]
                overlays = compositor.prepare_event_overlays(
                    tpl,
                    [(0, 0.0, 9.0), (1, 8.8, 17.5)],
                    ["SKILLSHOT KILL", "RAMPAGE"],
                    os.path.join(tmpdir, tid),
                    clip_label_cns=["精准狙杀", "暴走"],
                    clip_events=[
                        [{"sec": 2.0, "type": "kill", "desc": "天火超远斩杀"}],
                        [{"sec": 3.0, "type": "kill", "desc": "五杀暴走"}],
                    ],
                )
                self.assertGreater(len(overlays), 0, tid)
                self.assertTrue(expected_plugins.issubset({o.plugin for o in overlays}), tid)

                reg = compositor.InputRegistry()
                parts: list[str] = []
                vout = compositor.append_event_overlays(tpl, reg, parts, "vin", overlays)
                self.assertNotEqual(vout, "vin")
                # Every event overlay MUST use bounded -t <short_dur> and setpts=PTS+<begin>/TB
                joined_cmd = " ".join(reg.cmd)
                self.assertIn("-t", joined_cmd)
                joined_graph = ";".join(parts)
                self.assertIn("setpts=PTS+", joined_graph)
                self.assertIn("eof_action=pass", joined_graph)

    def test_event_plugins_support_production_offset_detail_schema_and_montage_phase_mapping(self) -> None:
        if compositor.Image is None:
            self.skipTest("Pillow not installed on host")
        tpl = self.by_id["dnb-rampage-9x16"]
        # Production recorder.py schema uses `offset` and `detail`, and Montage trims a 22s clip into ~10s
        phases = [
            montage.SubPhase("buildup", 12.0, 16.0, speed=1.25),
            montage.SubPhase("climax", 16.0, 19.0, speed=0.50, hit_stop_sec=0.08),
            montage.SubPhase("exit", 19.0, 21.0, speed=1.10),
        ]
        with tempfile.TemporaryDirectory() as tmpdir:
            overlays = compositor.prepare_event_overlays(
                tpl,
                [(0, 0.0, 10.5)],
                ["RAMPAGE"],
                tmpdir,
                clip_label_cns=["暴走"],
                clip_events=[[
                    {"offset": 14.0, "type": "kill", "detail": "超远天火斩杀敌方一号位"},
                    {"offset": 17.0, "type": "kill", "detail": "高潮瞬间双杀"},
                ]],
                clip_phases={0: phases},
            )
            kills = [o for o in overlays if o.plugin == "kill_counter"]
            dists = [o for o in overlays if o.plugin == "distance_callout"]
            self.assertEqual(len(kills), 2)
            self.assertEqual(len(dists), 1)
            # Multi-kill windows must be strictly non-overlapping
            self.assertLessEqual(kills[0].end_sec, kills[1].begin_sec)
            self.assertGreater(kills[1].begin_sec, kills[0].begin_sec)

    def test_static_overlay_cache_key_distinguishes_opacity_style_kda_and_formatted_cta(self) -> None:
        tpl = self.by_id["douyin-viral-9x16"]
        k_op1 = compositor_assets._static_overlay_cache_key(
            dataclasses.replace(tpl, watermark=dataclasses.replace(tpl.watermark, opacity=0.1)),
            "nevermore", "watermark", "WM",
        )
        k_op2 = compositor_assets._static_overlay_cache_key(
            dataclasses.replace(tpl, watermark=dataclasses.replace(tpl.watermark, opacity=0.95)),
            "nevermore", "watermark", "WM",
        )
        self.assertNotEqual(k_op1, k_op2)

        k_st1 = compositor_assets._static_overlay_cache_key(
            dataclasses.replace(tpl, headline=dataclasses.replace(tpl.headline, style="douyin_viral")),
            "nevermore", "headline", "sig",
        )
        k_st2 = compositor_assets._static_overlay_cache_key(
            dataclasses.replace(tpl, headline=dataclasses.replace(tpl.headline, style="phonk_cyber")),
            "nevermore", "headline", "sig",
        )
        self.assertNotEqual(k_st1, k_st2)

        if compositor.Image is None:
            self.skipTest("Pillow not installed on host")
        dyn_tpl = dataclasses.replace(
            tpl,
            headline=dataclasses.replace(
                tpl.headline,
                top_subtitle_template="",
                cta_text="{custom_tag}",
            ),
        )
        ctx_a = compositor.card_context(
            {"match_id": 1, "hero_name": "npc_dota_hero_nevermore", "kills": 20, "deaths": 0, "assists": 10, "win": True},
            2, render_options={"custom_tag": "TAG_A"},
        )
        ctx_b = compositor.card_context(
            {"match_id": 2, "hero_name": "npc_dota_hero_nevermore", "kills": 1, "deaths": 15, "assists": 2, "win": False},
            2, render_options={"custom_tag": "TAG_B"},
        )
        with tempfile.TemporaryDirectory() as cache_dir, \
             tempfile.TemporaryDirectory() as out_a, \
             tempfile.TemporaryDirectory() as out_b, \
             mock.patch.dict(os.environ, {"STATIC_OVERLAY_CACHE_DIR": cache_dir}):
            res_a = compositor.prepare_assets(dyn_tpl, ["RAMPAGE"], ctx_a, out_a)
            res_b = compositor.prepare_assets(dyn_tpl, ["RAMPAGE"], ctx_b, out_b)
            with open(res_a["headline"], "rb") as fa, open(res_b["headline"], "rb") as fb:
                self.assertNotEqual(fa.read(), fb.read(), "Different KDA/win/cta_text must not collide in cache")

    def test_sequencing_order_modes(self) -> None:
        self.assertEqual(compositor._sequence_clip_order(3, "chronological", [40, 95, 70]), [0, 1, 2])
        self.assertEqual(compositor._sequence_clip_order(3, "climax_first", [40, 95, 70]), [1, 0, 2])
        self.assertEqual(compositor._sequence_clip_order(3, "score_desc", [40, 95, 70]), [1, 2, 0])

    def test_sfx_pack_resolution_and_wav_mixing(self) -> None:
        for tid in ("hero-aura-16x9", "sniper-lock-16x9", "clutch-cinema-16x9", "cyber-neon-9x16"):
            tpl = self.by_id[tid]
            files = compositor.resolve_sfx_pack_files(tpl)
            self.assertIsNotNone(files, tid)
            self.assertEqual(set((files or {}).keys()), {"hit", "whoosh", "micro_hit"})
            for p in (files or {}).values():
                self.assertTrue(os.path.isfile(p))

        with tempfile.TemporaryDirectory() as tmpdir:
            out_wav = os.path.join(tmpdir, "sfx.wav")
            files = compositor.resolve_sfx_pack_files(self.by_id["clutch-cinema-16x9"])
            montage.synthesize_impact_sfx_track(
                4.0, [1.0, 2.5], [0.5], out_wav, micro_hit_times=[1.5], sfx_pack_files=files,
            )
            self.assertTrue(os.path.isfile(out_wav))
            self.assertGreater(os.path.getsize(out_wav), 44)

    def test_cover_layout_registry(self) -> None:
        self.assertEqual(
            set(COVER_LAYOUTS.names()),
            {"cinematic_split", "esports_classic", "phonk_neon", "support_tactical"},
        )
        self.assertEqual(cover.resolve_cover_layout_name(self.by_id["phonk-montage-9x16"]), "phonk_neon")
        self.assertEqual(cover.resolve_cover_layout_name(self.by_id["support-tactical-16x9"]), "support_tactical")
        self.assertEqual(cover.resolve_cover_layout_name(self.by_id["clutch-cinema-16x9"]), "cinematic_split")
        self.assertEqual(cover.resolve_cover_layout_name(self.by_id["pro-cast-16x9"]), "esports_classic")

        if cover.Image is None:
            self.skipTest("Pillow not installed on host")
        hl = {
            "match_id": 1001, "steam32_id": 123,
            "hero_name": "npc_dota_hero_rubick", "kills": 8, "deaths": 2, "assists": 21, "win": True,
            "clips": [{"id": "c1", "type": "clutch_save", "label": "CLUTCH SAVE", "score": 88}],
        }
        with tempfile.TemporaryDirectory() as tmpdir:
            for tid in ("support-tactical-16x9", "cyber-neon-9x16", "clutch-cinema-16x9", "esports-clean-16x9"):
                out = os.path.join(tmpdir, tid + ".jpg")
                res = cover.generate_cover(hl, self.by_id[tid], out, templates_dir=TEMPLATES_DIR)
                self.assertEqual(res, out)
                self.assertTrue(os.path.isfile(out))
                self.assertGreater(os.path.getsize(out), 1024)


if __name__ == "__main__":
    unittest.main()

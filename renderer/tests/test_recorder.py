"""Recorder tests: highlight parsing, capture/compose command assembly, cleanup."""
import os
import shutil
import subprocess
import sys
import tempfile
import time
import unittest
from unittest import mock

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))

import recorder  # noqa: E402
from recorder import (  # noqa: E402
    Clip, ProcessRegistry, ReplayRenderer, build_record_cmd, parse_highlights,
    probe_duration, spectator_index,
)

HIGHLIGHTS = {
    "match_id": 8000000000,
    "steam32_id": 123456789,
    "player_slot": 128,
    "hero_name": "npc_dota_hero_magnataur",
    "tick_rate": 30,
    "replay_url": "http://replay1.valve.net/570/x.dem.bz2",
    "clips": [
        {"id": "clip-1", "type": "triple_kill", "label": "TRIPLE KILL",
         "start_tick": 45000, "end_tick": 45900, "start_sec": 1500.0, "end_sec": 1530.0,
         "score": 50},
        {"id": "clip-2", "type": "rampage", "label": "RAMPAGE",
         "start_tick": 66000, "end_tick": 66600, "start_sec": 2200.0, "end_sec": 2220.0,
         "score": 100},
    ],
}

HAVE_FFMPEG = shutil.which("ffmpeg") and shutil.which("ffprobe")


class ParseHighlightsTests(unittest.TestCase):
    def test_parses_clips_and_spectator_index(self):
        clips, index, tick_rate = parse_highlights(HIGHLIGHTS)
        self.assertEqual(len(clips), 2)
        self.assertEqual(clips[0].label, "TRIPLE KILL")
        self.assertEqual(clips[0].duration, 30.0)
        self.assertEqual(clips[1].duration, 20.0)
        self.assertEqual(index, 5)          # dire player_slot 128 -> hero index 5
        self.assertEqual(tick_rate, 30)

    def test_radiant_slot_maps_directly(self):
        self.assertEqual(spectator_index(0), 0)
        self.assertEqual(spectator_index(4), 4)
        self.assertEqual(spectator_index(132), 9)
        with self.assertRaises(ValueError):
            spectator_index(99)

    def test_rejects_missing_fields_and_empty(self):
        with self.assertRaises(ValueError):
            parse_highlights({"clips": []})
        with self.assertRaises(ValueError):
            parse_highlights({"clips": [{"id": "clip-1"}]})
        with self.assertRaises(ValueError):
            parse_highlights({"clips": [{"id": "c", "start_tick": 1, "end_tick": 2,
                                         "start_sec": 5, "end_sec": 5}]})

    def test_minimum_clip_length(self):
        clip = Clip("c", "X", 100, 110, 10.0, 11.0)
        self.assertEqual(clip.duration, recorder.MIN_CLIP_SEC)


class RecordCommandTests(unittest.TestCase):
    def test_dual_process_record_args(self):
        cmd = build_record_cmd("/tmp/c1.mp4", 12.5)
        self.assertTrue(cmd[0].endswith("record.sh"))
        self.assertEqual(cmd[cmd.index("-o") + 1], "/tmp/c1.mp4")
        self.assertEqual(cmd[cmd.index("-d") + 1], "12.50")
        self.assertEqual(cmd[cmd.index("-r") + 1], "60")
        self.assertEqual(cmd[cmd.index("--backend") + 1], "wayland")


class RendererWiringTests(unittest.TestCase):
    def test_seek_and_follow_send_verified_commands(self):
        sent = []

        class FakeVC:
            def send(self, cmd):
                sent.append(cmd)
                return len(cmd)

            def send_all(self, cmds):
                for c in cmds:
                    sent.append(c)

        r = ReplayRenderer(work_dir=tempfile.mkdtemp(prefix="wiring-"))
        r._vc = FakeVC()  # type: ignore[assignment]  # fake, not a VConsole2
        try:
            r.follow_player(5)
            self.assertIn("dota_spectator_hero_index 5", sent)
            self.assertIn("dota_spectator_mode 2", sent)
            r.wait_in_game = lambda *a, **k: 3_000_000   # skip screen probing
            r.seek(45000)
            self.assertIn("demo_gototick 45000", sent)
            self.assertIn("demo_resume", sent)          # jump while playing
            self.assertIn("demo_pause", sent)           # freeze for the capture
            self.assertLess(sent.index("demo_timescale 1"), sent.index("demo_gototick 45000"))
        finally:
            shutil.rmtree(r.work_dir, ignore_errors=True)

    def test_seek_retries_when_not_in_game(self):
        sent = []

        class FakeVC:
            def send(self, cmd):
                sent.append(cmd)

            def send_all(self, cmds):
                sent.extend(cmds)

        r = ReplayRenderer(work_dir=tempfile.mkdtemp(prefix="wiring-"))
        r._vc = FakeVC()  # type: ignore[assignment]
        attempts = {"n": 0}

        def flaky(*a, **k):
            attempts["n"] += 1
            if attempts["n"] < 3:
                raise RuntimeError("not in game yet")
            return 3_000_000

        r.wait_in_game = flaky
        r._dismiss_broadcaster = lambda: sent.append("click:965,465")
        try:
            r.seek(1234)
            self.assertEqual(attempts["n"], 3)
            self.assertIn("click:965,465", sent)
            # 3 seek attempts + 1 precision snap-back after wait_in_game succeeds
            self.assertEqual(sent.count("demo_gototick 1234"), 4)
        finally:
            shutil.rmtree(r.work_dir, ignore_errors=True)

    def test_env_forces_xwayland_for_dota(self):
        r = ReplayRenderer(backend="wayland")
        env = r._env()
        self.assertEqual(env["DISPLAY"], os.environ.get("XWAYLAND_DISPLAY", ":0"))
        self.assertEqual(env["SDL_VIDEO_DRIVER"], "x11")
        r_x11 = ReplayRenderer(backend="x11")
        self.assertEqual(r_x11._env().get("DISPLAY"), os.environ.get("DISPLAY"))


class SizeAndThresholdTests(unittest.TestCase):
    def test_parse_size_accepts_common_formats(self):
        self.assertEqual(recorder.parse_size("1920x1080"), (1920, 1080))
        self.assertEqual(recorder.parse_size("1280X720"), (1280, 720))
        self.assertEqual(recorder.parse_size(" 2560x1440 "), (2560, 1440))

    def test_parse_size_rejects_garbage(self):
        for bad in ("", "1920", "1920x", "axb", "0x1080", "1920x-1", "1920x1080x24"):
            with self.assertRaises(ValueError):
                recorder.parse_size(bad)

    def test_floor_bytes_scales_with_pixel_area(self):
        self.assertEqual(recorder.in_game_floor_bytes("1920x1080"), 2_600_000)
        self.assertEqual(recorder.in_game_floor_bytes("1280x720"), 1_155_555)  # 2.6M * 720/1080
        self.assertGreater(recorder.in_game_floor_bytes("2560x1440"), 4_000_000)
        self.assertEqual(recorder.in_game_floor_bytes("320x180"), 200_000)     # absolute floor

    def test_renderer_validates_size_and_hud_mode(self):
        with self.assertRaises(ValueError):
            ReplayRenderer(size="1920")
        with self.assertRaises(ValueError):
            ReplayRenderer(hud_mode="shiny")
        r = ReplayRenderer(size="1280x720", hud_mode=recorder.HUD_MODE_RAW)
        self.assertEqual((r.width, r.height), (1280, 720))
        self.assertEqual(r.hud_mode, "raw")


class MatchMetaTests(unittest.TestCase):
    def test_parses_match_meta_from_highlights(self):
        meta = recorder.parse_match_meta(HIGHLIGHTS)
        self.assertEqual(meta.match_id, 8000000000)
        self.assertEqual(meta.steam32_id, 123456789)
        self.assertEqual(meta.player_slot, 128)
        self.assertEqual(meta.hero_name, "npc_dota_hero_magnataur")
        self.assertEqual(meta.hero_cn, "")
        self.assertIsNone(meta.kills)
        self.assertIsNone(meta.win)

    def test_parses_optional_v02_stats_fields(self):
        payload = dict(HIGHLIGHTS, hero_cn="马格纳斯", kills=14, deaths=3,
                       assists=22, win=True, match_duration_sec=2450.5)
        meta = recorder.parse_match_meta(payload)
        self.assertEqual(meta.hero_cn, "马格纳斯")
        self.assertEqual((meta.kills, meta.deaths, meta.assists), (14, 3, 22))
        self.assertIs(meta.win, True)
        self.assertAlmostEqual(meta.match_duration_sec, 2450.5)

    def test_requires_match_identity(self):
        for drop in ("match_id", "steam32_id"):
            payload = dict(HIGHLIGHTS)
            payload.pop(drop)
            with self.assertRaises(ValueError):
                recorder.parse_match_meta(payload)

    def test_clips_carry_type_and_score(self):
        clips, _, _ = parse_highlights(HIGHLIGHTS)
        self.assertEqual(clips[0].type, "triple_kill")
        self.assertEqual(clips[0].score, 50)
        self.assertEqual(clips[1].type, "rampage")
        self.assertEqual(clips[1].score, 100)
        # missing type/score stays optional for forward compatibility
        clips, _, _ = parse_highlights({"clips": [{
            "id": "c", "label": "X", "start_tick": 0, "end_tick": 100,
            "start_sec": 0.0, "end_sec": 5.0}]})
        self.assertEqual((clips[0].type, clips[0].score), ("", 0.0))


class HudModeTests(unittest.TestCase):
    def test_clean_mode_sends_nothing_at_prepare_time(self):
        # Pre-hiding the cursor (or any HUD command) before the replay starts
        # makes the panel ignore the collapse click; clean is purely in-game.
        self.assertEqual(ReplayRenderer.clean_mode_commands(), [])

    def test_apply_hud_mode_sends_per_mode_commands(self):
        sent = []

        class FakeVC:
            def send(self, cmd):
                sent.append(cmd)

            def send_all(self, cmds):
                sent.extend(cmds)

        for mode, expect, forbid in (
            ("cinematic", ["sv_cheats 1", "r_drawpanorama 0", "dota_hide_cursor 1"], []),
            ("clean", [], ["r_drawpanorama 0", "dota_hide_cursor 1"]),
            ("raw", [], ["dota_hide_cursor 1"]),
        ):
            sent.clear()
            r = ReplayRenderer(hud_mode=mode)
            r._vc = FakeVC()
            r.apply_hud_mode()
            for cmd in expect:
                self.assertIn(cmd, sent, mode)
            for cmd in forbid:
                self.assertNotIn(cmd, sent, mode)

    def test_raw_mode_skips_vconsole_entirely(self):
        class ExplodingVC:
            def send(self, cmd):
                raise AssertionError("raw mode must not touch vconsole")

            send_all = send

        r = ReplayRenderer(hud_mode=recorder.HUD_MODE_RAW)
        r._vc = ExplodingVC()
        r.apply_hud_mode()      # must not raise

    def test_clean_mode_collapses_the_replay_panel_once(self):
        calls = []

        class Proc:
            returncode = 0

        def fake_run(cmd, **kw):
            calls.append(cmd)
            return Proc()

        lumas = [71.0, 116.0]       # before the click: panel; after: scene
        vc_sent = []

        class FakeVC:
            def send(self, cmd):
                vc_sent.append(cmd)

        with mock.patch.object(recorder.subprocess, "run", fake_run), \
                mock.patch.object(recorder.ReplayRenderer, "_panel_luma",
                                  side_effect=lambda *a: lumas.pop(0)):
            r = ReplayRenderer(hud_mode="clean")
            r._vc = FakeVC()  # type: ignore[assignment]
            self.assertTrue(r.collapse_replay_panel())
            self.assertFalse(r.collapse_replay_panel(), "collapsed panel must not be clicked again")
        self.assertEqual(calls, [
            ["xdotool", "mousemove", str(recorder.PANEL_COLLAPSE_CLICK[0]),
             str(recorder.PANEL_COLLAPSE_CLICK[1])],
            ["xdotool", "click", "1"],
            ["xdotool", "mousemove", str(recorder.PANEL_PARK_MOUSE[0]),
             str(recorder.PANEL_PARK_MOUSE[1])],
        ])
        # the pointer is hidden only AFTER the panel is gone
        self.assertEqual(vc_sent, ["dota_hide_cursor 1"])

    def test_collapse_is_clicked_only_once_and_not_confirmed_on_no_change(self):
        clicks = []

        class Proc:
            returncode = 0

        def fake_run(cmd, **kw):
            if cmd[1] == "click":
                clicks.append(cmd)
            return Proc()

        # same luma before/after -> the click did not toggle anything
        with mock.patch.object(recorder.subprocess, "run", fake_run), \
                mock.patch.object(recorder.ReplayRenderer, "_panel_luma",
                                  side_effect=lambda *a: 71.0):
            r = ReplayRenderer(hud_mode="clean")
            self.assertFalse(r.collapse_replay_panel())
            self.assertFalse(r._panel_collapsed)
        self.assertEqual(len(clicks), 1, "绝不能二次点击：折叠后再点同一点会点开 <<")

    def test_collapse_with_unreadable_probe_is_not_claimed(self):
        with mock.patch.object(recorder.subprocess, "run",
                               return_value=type("P", (), {"returncode": 0})()), \
                mock.patch.object(recorder.ReplayRenderer, "_panel_luma",
                                  side_effect=lambda *a: None):
            r = ReplayRenderer(hud_mode="clean")
            self.assertFalse(r.collapse_replay_panel())
            self.assertFalse(r._panel_collapsed)
            self.assertTrue(r._panel_attempted)

    def test_unconfirmed_collapse_is_never_retried_on_the_next_clip(self):
        """_panel_attempted vs _panel_collapsed: one click per game even when
        the luma probe could not confirm it (a retry would hit the << expand
        glyph and re-open the panel)."""
        clicks = []

        class Proc:
            returncode = 0

        def fake_run(cmd, **kw):
            if cmd[1] == "click":
                clicks.append(cmd)
            return Proc()

        with mock.patch.object(recorder.subprocess, "run", fake_run), \
                mock.patch.object(recorder.ReplayRenderer, "_panel_luma",
                                  side_effect=lambda *a: 71.0):
            r = ReplayRenderer(hud_mode="clean")
            self.assertFalse(r.collapse_replay_panel())     # clip 1: click, unconfirmed
            self.assertFalse(r.collapse_replay_panel())     # clip 2: must be a no-op
            self.assertFalse(r._panel_collapsed)
        self.assertEqual(len(clicks), 1, "单局严格只点一次折叠钮")
        self.assertTrue(r._panel_attempted)

    def test_confirmed_collapse_sets_both_flags(self):
        class Proc:
            returncode = 0

        lumas = [60.0, 110.0]

        class FakeVC:
            def send(self, cmd):
                pass

        with mock.patch.object(recorder.subprocess, "run",
                               return_value=Proc()), \
                mock.patch.object(recorder.ReplayRenderer, "_panel_luma",
                                  side_effect=lambda *a: lumas.pop(0)):
            r = ReplayRenderer(hud_mode="clean")
            r._vc = FakeVC()  # type: ignore[assignment]
            self.assertTrue(r.collapse_replay_panel())
        self.assertTrue(r._panel_attempted)
        self.assertTrue(r._panel_collapsed)
        self.assertFalse(r.collapse_replay_panel())

    def test_raw_and_cinematic_never_click_the_panel(self):
        for mode in (recorder.HUD_MODE_RAW, recorder.HUD_MODE_CINEMATIC):
            r = ReplayRenderer(hud_mode=mode)
            with mock.patch.object(recorder.subprocess, "run",
                                   side_effect=AssertionError("mode %s must not click" % mode)):
                self.assertFalse(r.collapse_replay_panel())


class MasterTapeTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.mkdtemp(prefix="master-")
        self.clips, _, self.tick_rate = parse_highlights(HIGHLIGHTS)
        self.meta = recorder.parse_match_meta(HIGHLIGHTS)
        self.r = ReplayRenderer(
            outputs_dir=os.path.join(self.tmp, "out"),
            work_dir=os.path.join(self.tmp, "work"),
            clips_dir=os.path.join(self.tmp, "clips"), hud_mode="clean")
        os.makedirs(self.r.outputs_dir, exist_ok=True)
        os.makedirs(self.r.work_dir, exist_ok=True)
        self.dir = self.r.master_dir(self.meta)

    def tearDown(self):
        shutil.rmtree(self.tmp, ignore_errors=True)

    def _recorded(self):
        paths = []
        for i, _ in enumerate(self.clips, start=1):
            p = os.path.join(self.tmp, "work", "clip-%d.mp4" % i)
            with open(p, "wb") as fh:
                fh.write(b"frame" * (100 * i))
            paths.append(p)
        return paths

    def _publish(self):
        import json
        with mock.patch.object(recorder, "probe_duration", return_value=30.0):
            self.r.persist_master(self.dir, self.clips, self._recorded(), self.meta,
                                  self.tick_rate)
        timeline = os.path.join(self.dir, recorder.TIMELINE_NAME)
        with open(timeline) as fh:
            return json.load(fh), timeline

    def test_persist_writes_clips_and_timeline(self):
        timeline, path = self._publish()
        self.assertEqual(timeline["schema_version"], 1)
        self.assertEqual(timeline["match_id"], 8000000000)
        self.assertEqual(timeline["steam32_id"], 123456789)
        self.assertEqual(timeline["player_slot"], 128)
        self.assertEqual(timeline["hero_name"], "npc_dota_hero_magnataur")
        self.assertEqual(timeline["tick_rate"], 30)
        self.assertEqual(timeline["size"], "1920x1080")
        self.assertEqual(timeline["fps"], 60)
        self.assertEqual(timeline["hud_mode"], "clean")
        self.assertEqual([c["file"] for c in timeline["clips"]], ["clip-01.mp4", "clip-02.mp4"])
        first = timeline["clips"][0]
        self.assertEqual(first["id"], "clip-1")
        self.assertEqual(first["type"], "triple_kill")
        self.assertEqual(first["label"], "TRIPLE KILL")
        self.assertEqual(first["start_tick"], 45000)
        self.assertEqual(first["end_tick"], 45900)
        self.assertEqual(first["duration_sec"], 30.0)
        self.assertEqual(first["score"], 50)
        self.assertEqual(os.listdir(self.dir).count("clip-01.mp4"), 1)
        self.assertFalse([f for f in os.listdir(self.dir) if f.endswith(".tmp")],
                         "原子落盘后不得残留 .tmp")
        self.assertTrue(path.endswith("8000000000_123456789/timeline.json"))

    def test_load_master_hits_after_persist(self):
        self._publish()
        got = self.r.load_master(self.dir, self.clips)
        self.assertEqual(got, [os.path.join(self.dir, "clip-01.mp4"),
                               os.path.join(self.dir, "clip-02.mp4")])

    def test_load_master_rejects_mismatches(self):
        import json
        _, path = self._publish()
        with open(path) as fh:
            good = json.load(fh)
        cases = {
            "hud_mode": dict(good, hud_mode="raw"),
            "size": dict(good, size="1280x720"),
            "fps": dict(good, fps=30),
            "fps_not_a_number": dict(good, fps="sixty"),
            "fps_list": dict(good, fps=[60]),
            "fps_dict": dict(good, fps={"value": 60}),
            "fps_missing": {k: v for k, v in good.items() if k != "fps"},
            "schema": dict(good, schema_version=2),
            "clip_order": dict(good, clips=[good["clips"][1], good["clips"][0]]),
            "clip_ticks": dict(good, clips=[dict(good["clips"][0], start_tick=1),
                                            good["clips"][1]]),
            "clip_count": dict(good, clips=good["clips"][:1]),
        }
        for label, bad in cases.items():
            with open(path, "w") as fh:
                json.dump(bad, fh)
            self.assertIsNone(self.r.load_master(self.dir, self.clips), label)
        os.remove(os.path.join(self.dir, "clip-02.mp4"))
        with open(path, "w") as fh:
            json.dump(good, fh)
        self.assertIsNone(self.r.load_master(self.dir, self.clips), "missing clip file")
        open(os.path.join(self.dir, "clip-02.mp4"), "wb").close()
        self.assertIsNone(self.r.load_master(self.dir, self.clips), "empty clip file")
        with open(path, "w") as fh:
            fh.write("{not json")
        self.assertIsNone(self.r.load_master(self.dir, self.clips), "corrupt timeline")
        self.assertIsNone(self.r.load_master(os.path.join(self.tmp, "nope"), self.clips))

    def test_render_reuses_master_and_skips_dota(self):
        self._publish()
        r = self.r
        seen = {}

        def fake_compose(clip_paths, labels, out_path, meta=None):
            seen["paths"] = list(clip_paths)
            seen["meta"] = meta
            seen["labels"] = list(labels)
            with open(out_path, "wb") as fh:
                fh.write(b"x" * 10)
            return out_path

        r.compose = fake_compose
        r._launch_dota = lambda *a, **k: self.fail("must not launch Dota 2 on master hit")
        r.record_clip = lambda *a, **k: self.fail("must not record clips on master hit")
        with mock.patch.object(recorder, "probe_duration", return_value=40.0):
            out = r.render(HIGHLIGHTS, "/tmp/x.dem", "jobabc")
        self.assertEqual(out, os.path.join(r.outputs_dir, "jobabc.mp4"))
        self.assertEqual(seen["paths"], [os.path.join(self.dir, "clip-01.mp4"),
                                         os.path.join(self.dir, "clip-02.mp4")])
        self.assertEqual(seen["labels"], ["TRIPLE KILL", "RAMPAGE"])
        self.assertEqual(seen["meta"].match_id, 8000000000)
        self.assertEqual(r.template.id, "esports-clean-16x9")

    def test_master_hit_uses_the_requested_template(self):
        self._publish()
        r = ReplayRenderer(
            outputs_dir=os.path.join(self.tmp, "out"),
            work_dir=os.path.join(self.tmp, "work"),
            clips_dir=os.path.join(self.tmp, "clips"), hud_mode="clean",
            template_id="vertical-hype-9x16")
        self.assertEqual(r.template.id, "vertical-hype-9x16")
        self.assertEqual((r.template.width, r.template.height), (1080, 1920))
        seen = {}

        def fake_compose(clip_paths, labels, out_path, meta=None):
            seen["template"] = r.template.id
            with open(out_path, "wb") as fh:
                fh.write(b"x")
            return out_path

        r.compose = fake_compose
        r._launch_dota = lambda *a, **k: self.fail("must not launch Dota 2 on master hit")
        with mock.patch.object(recorder, "probe_duration", return_value=40.0):
            r.render(HIGHLIGHTS, "/tmp/x.dem", "jobv")
        self.assertEqual(seen["template"], "vertical-hype-9x16")

    def test_unknown_template_id_is_rejected_clearly(self):
        from templates import TemplateError
        with self.assertRaises(TemplateError):
            ReplayRenderer(template_id="no-such-template")
        with self.assertRaises(TemplateError):
            ReplayRenderer(template_id="../etc/passwd")

    def test_render_rerecords_when_force_rerecord(self):
        self._publish()
        r = ReplayRenderer(
            outputs_dir=os.path.join(self.tmp, "out"),
            work_dir=os.path.join(self.tmp, "work"),
            clips_dir=os.path.join(self.tmp, "clips"), hud_mode="clean",
            force_rerecord=True)
        calls = []

        def fake_record(clip, spectator, index, total):
            calls.append(clip.id)
            p = os.path.join(self.tmp, "work", "rec-%s.mp4" % clip.id)
            with open(p, "wb") as fh:
                fh.write(b"v" * 50)
            return p

        r._launch_dota = lambda *a, **k: None
        r.prepare_replay = lambda *a, **k: None
        r.record_clip = fake_record
        seen = {}

        def fake_compose(paths, labels, out, meta=None):
            seen["paths"] = list(paths)
            seen["meta"] = meta
            with open(out, "wb") as fh:
                fh.write(b"x")

        r.compose = fake_compose
        with mock.patch.object(recorder, "probe_duration", return_value=30.0):
            out = r.render(HIGHLIGHTS, "/tmp/x.dem", "jobabc")
        self.assertEqual(calls, ["clip-1", "clip-2"])
        self.assertEqual(seen["paths"], [os.path.join(self.dir, "clip-01.mp4"),
                                         os.path.join(self.dir, "clip-02.mp4")])
        self.assertTrue(os.path.isfile(out))
        self.assertTrue(os.path.isfile(os.path.join(self.dir, "timeline.json")))

    def test_master_hit_unaffected_by_render_options_and_forwards_to_compositor(self):
        self._publish()
        r = ReplayRenderer(
            outputs_dir=os.path.join(self.tmp, "out"),
            work_dir=os.path.join(self.tmp, "work"),
            clips_dir=os.path.join(self.tmp, "clips"), hud_mode="clean",
            template_id="douyin-headline-9x16")
        r._launch_dota = lambda *a, **k: self.fail("换模板/画质/BGM/水印/角标必须复用干净母带")
        r.record_clip = lambda *a, **k: self.fail("不得重录")

        captured = {}

        def fake_compose_template(template, clip_paths, labels, out_path, **kw):
            captured["template_id"] = template.id
            captured["clip_paths"] = list(clip_paths)
            captured["quality"] = kw.get("quality")
            captured["render_options"] = kw.get("render_options")
            captured["meta"] = kw.get("meta")
            with open(out_path, "wb") as fh:
                fh.write(b"mp4")
            return out_path

        opts = {
            "quality": "high",
            "bgm": "epic",
            "watermark": True,
            "custom_tag": "抖音@老陈",
        }
        payload = dict(HIGHLIGHTS, hero_cn="马格纳斯", kills=18, deaths=2, assists=11, win=True)
        with mock.patch.object(recorder.compositor, "compose_template", fake_compose_template), \
                mock.patch.object(recorder, "probe_duration", return_value=40.0):
            out = r.render(payload, "/tmp/x.dem", "jobopts", render_options=opts)

        self.assertTrue(os.path.isfile(out))
        self.assertEqual(captured["template_id"], "douyin-headline-9x16")
        self.assertEqual(captured["clip_paths"], [os.path.join(self.dir, "clip-01.mp4"),
                                                  os.path.join(self.dir, "clip-02.mp4")])
        self.assertEqual(captured["quality"], "high")
        self.assertEqual(captured["render_options"], opts)
        self.assertEqual(captured["meta"].hero_cn, "马格纳斯")
        self.assertEqual(captured["meta"].kills, 18)


if __name__ == "__main__":
    unittest.main()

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

    def test_parses_camera_tags_and_enriched_key_events(self):
        payload = {
            "match_id": 9118867283,
            "steam32_id": 172287252,
            "player_slot": 0,
            "tick_rate": 30,
            "clips": [
                {
                    "id": "clip-1",
                    "type": "skillshot_kill",
                    "label": "SKILLSHOT KILL",
                    "start_tick": 22200,
                    "end_tick": 22740,
                    "start_sec": 740.0,
                    "end_sec": 758.0,
                    "score": 74,
                    "tags": ["blink_read", "long_range", "  "],
                    "camera": {
                        "mode": "player_view",
                        "reason": "rule:skillshot_long_range",
                        "cues": [{"at_sec": 755.0, "mode": "player_view"}],
                    },
                    "key_events": [
                        {"sec": 755.5, "type": "cast", "role": "setup", "weight": 0.6, "detail": "invoker_sun_strike"},
                        {"sec": 757.2, "type": "kill", "target": "npc_dota_hero_bex",
                         "role": "climax", "weight": 2.0, "detail": "invoker_sun_strike", "target_slot": 128},
                    ],
                },
                {
                    "id": "clip-2",
                    "type": "double_kill",
                    "label": "DOUBLE KILL",
                    "start_tick": 25000,
                    "end_tick": 25600,
                    "start_sec": 833.3,
                    "end_sec": 853.3,
                    "camera": {"mode": "unknown_camera_mode", "reason": "bad"},
                    "key_events": [
                        {"sec": 840.0, "type": "assist"},
                        {"sec": 845.0, "type": "kill"},
                    ],
                },
            ],
        }
        clips, idx, tick_rate = parse_highlights(payload)
        self.assertEqual((idx, tick_rate), (0, 30))
        c1, c2 = clips
        self.assertEqual(c1.tags, ("blink_read", "long_range"))
        self.assertEqual(c1.camera_mode, "player_view")
        self.assertEqual(c1.camera["mode"], "player_view")
        self.assertEqual(c1.camera["reason"], "rule:skillshot_long_range")
        self.assertEqual(len(c1.camera["cues"]), 1)
        self.assertEqual(c1.key_events[1]["role"], "climax")
        self.assertEqual(c1.key_events[1]["weight"], 2.0)
        self.assertEqual(c1.key_events[1]["detail"], "invoker_sun_strike")
        self.assertEqual(c1.key_events[1]["target_slot"], 128)
        # relative_peak_events keeps full structured metadata sorted by offset
        rel_events = c1.relative_peak_events()
        self.assertEqual([e["offset"] for e in rel_events], [15.5, 17.2])
        self.assertEqual(rel_events[0]["role"], "setup")
        self.assertEqual(rel_events[1]["role"], "climax")
        self.assertEqual(rel_events[1]["weight"], 2.0)
        # relative_peak_offsets prioritizes climax events
        self.assertEqual(c1.relative_peak_offsets(), [17.2])
        # unknown camera mode safely falls back to hero_chase; legacy non-assist still prioritized
        self.assertEqual(c2.camera_mode, "hero_chase")
        self.assertEqual(c2.camera["mode"], "hero_chase")
        self.assertEqual(c2.relative_peak_offsets(), [11.7])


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

    def test_record_clip_uses_camera_mode_for_spectator_command(self):
        sent = []

        class FakeVC:
            def send(self, cmd):
                sent.append(cmd)

            def send_all(self, cmds):
                sent.extend(cmds)

        tmp = tempfile.mkdtemp(prefix="rec-cam-")
        r = ReplayRenderer(work_dir=tmp, hud_mode="raw", template_id="cinema-combat-16x9")
        r._vc = FakeVC()  # type: ignore[assignment]
        r.seek = lambda *a, **k: None
        r.collapse_replay_panel = lambda: False

        class FakeProc:
            returncode = 0

            def __init__(self, out_path):
                self._out = out_path

            def communicate(self, timeout=None):
                with open(self._out, "wb") as fh:
                    fh.write(b"0" * (70 * 1024))
                return ("ok", "")

        def fake_popen(cmd, **kw):
            out_path = cmd[cmd.index("-o") + 1]
            return FakeProc(out_path)

        r.procs.popen = fake_popen  # type: ignore[method-assign]
        try:
            clip_pv = Clip(
                id="clip-pv", label="SKILLSHOT KILL",
                start_tick=3000, end_tick=3300, start_sec=100.0, end_sec=110.0,
                camera_mode="player_view", camera={"mode": "player_view", "reason": "rule:skillshot"},
            )
            clip_hc = Clip(
                id="clip-hc", label="DOUBLE KILL",
                start_tick=4000, end_tick=4300, start_sec=133.0, end_sec=143.0,
                camera_mode="hero_chase",
            )
            with mock.patch.object(recorder, "probe_duration", return_value=10.0), \
                    mock.patch.object(recorder.time, "sleep", lambda *_: None):
                r.record_clip(clip_pv, 3, 1, 2)
                self.assertIn("dota_spectator_hero_index 3", sent)
                self.assertIn("dota_spectator_mode 3", sent)
                sent.clear()
                r.record_clip(clip_hc, 3, 2, 2)
                self.assertIn("dota_spectator_mode 2", sent)
        finally:
            shutil.rmtree(tmp, ignore_errors=True)

    def test_camera_cues_scheduling_spacing_and_cap(self):
        cues = [
            {"at_sec": 6.5, "mode": "hero_chase"},
            {"at_sec": 2.0, "mode": "hero_chase", "subject_slot": 129, "shoulder_view": True},
            {"at_sec": 3.2, "mode": "directed"},  # <1.8s after 2.0 -> skipped
            {"at_sec": 4.0, "mode": "player_view"},  # >=1.8s after 2.0 -> accepted (#2, hits cap)
            {"at_sec": -1.0, "mode": "free"},  # out of range
            {"at_sec": 12.0, "mode": "free"},  # >= clip_duration
        ]
        sched = recorder.schedule_camera_cues(cues, clip_duration=10.0)
        self.assertEqual(len(sched), 2)
        self.assertAlmostEqual(sched[0]["at_sec"], 2.0)
        self.assertEqual(sched[0]["subject_slot"], 129)
        self.assertTrue(sched[0]["shoulder_view"])
        self.assertAlmostEqual(sched[1]["at_sec"], 4.0)
        self.assertEqual(sched[1]["mode"], "player_view")
        cmds0 = recorder.build_camera_cue_commands(sched[0])
        self.assertEqual(
            cmds0,
            ["dota_spectator_hero_index 6", "dota_spectator_mode 2", "dota_spectator_shoulder_view 1"],
        )

    def test_record_clip_executes_camera_cues_and_respects_env_and_errors(self):
        sent = []
        fail_cue = False

        class FakeVC:
            def send(self, cmd):
                sent.append(cmd)

            def send_all(self, cmds):
                if fail_cue and any("dota_spectator_shoulder_view 1" in c for c in cmds):
                    raise recorder.VConsoleError("transient cue send error")
                sent.extend(cmds)

        tmp = tempfile.mkdtemp(prefix="rec-cues-")
        r = ReplayRenderer(work_dir=tmp, hud_mode="raw", template_id="cinema-combat-16x9")
        r._vc = FakeVC()  # type: ignore[assignment]
        r.seek = lambda *a, **k: None
        r.collapse_replay_panel = lambda: False

        real_sleep = time.sleep

        class SlowFakeProc:
            returncode = 0

            def __init__(self, out_path, hold_sec=0.18):
                self._out = out_path
                self._hold = hold_sec
                self._done = False

            def poll(self):
                return 0 if self._done else None

            def communicate(self, timeout=None):
                real_sleep(self._hold)
                self._done = True
                with open(self._out, "wb") as fh:
                    fh.write(b"0" * (70 * 1024))
                return ("ok", "")

        def fake_popen(cmd, **kw):
            return SlowFakeProc(cmd[cmd.index("-o") + 1])

        r.procs.popen = fake_popen  # type: ignore[method-assign]
        clip_with_cue = Clip(
            id="clip-cue", label="SKILLSHOT KILL",
            start_tick=3000, end_tick=3300, start_sec=100.0, end_sec=110.0,
            camera_mode="player_view",
            camera={
                "mode": "player_view",
                "cues": [
                    {"at_sec": 0.03, "mode": "hero_chase", "subject_slot": 2, "shoulder_view": True},
                ],
            },
        )
        try:
            with mock.patch.object(recorder, "probe_duration", return_value=10.0), \
                    mock.patch.object(recorder.time, "sleep", lambda *_: None), \
                    mock.patch.dict(os.environ, {"ENABLE_CAMERA_CUES": "1"}):
                out = r.record_clip(clip_with_cue, 3, 1, 1)
                self.assertTrue(os.path.isfile(out))
                self.assertIn("dota_spectator_hero_index 2", sent)
                self.assertIn("dota_spectator_mode 2", sent)
                self.assertIn("dota_spectator_shoulder_view 1", sent)

            # ENABLE_CAMERA_CUES=0 disables cue execution
            sent.clear()
            with mock.patch.object(recorder, "probe_duration", return_value=10.0), \
                    mock.patch.object(recorder.time, "sleep", lambda *_: None), \
                    mock.patch.dict(os.environ, {"ENABLE_CAMERA_CUES": "0"}):
                r.record_clip(clip_with_cue, 3, 1, 1)
                self.assertNotIn("dota_spectator_shoulder_view 1", sent)
                self.assertNotIn("dota_spectator_hero_index 2", sent)

            # Cue VConsole2 error logs warning and NEVER fails recording
            sent.clear()
            fail_cue = True
            with mock.patch.object(recorder, "probe_duration", return_value=10.0), \
                    mock.patch.object(recorder.time, "sleep", lambda *_: None), \
                    mock.patch.dict(os.environ, {"ENABLE_CAMERA_CUES": "1"}), \
                    self.assertLogs("recorder", level="WARNING"):
                out2 = r.record_clip(clip_with_cue, 3, 1, 1)
                self.assertTrue(os.path.isfile(out2))
        finally:
            shutil.rmtree(tmp, ignore_errors=True)

    def test_master_v2_cues_invalidation_and_highlights_snapshot_sidecar(self):
        import json
        # Go is sole signature authority; Python must NOT implement clips_signature
        self.assertFalse(hasattr(recorder, "clips_signature"))

        payload = {
            **HIGHLIGHTS,
            "clips": [
                {
                    **HIGHLIGHTS["clips"][0],
                    "type": "clutch_interrupt",
                    "label": "CLUTCH INTERRUPT",
                    "label_cn": "极限断大",
                    "summary": "瞬断谜团黑洞扭转局势",
                    "camera": {
                        "mode": "player_view",
                        "reason": "rule:skillshot",
                        "cues": [{"at_sec": 2.1, "mode": "hero_chase"}],
                    },
                },
            ],
        }
        clips, _idx, _rate = recorder.parse_highlights(payload)
        self.assertEqual(clips[0].label_cn, "极限断大")
        self.assertEqual(clips[0].resolved_label_cn, "极限断大")
        self.assertEqual(clips[0].summary, "瞬断谜团黑洞扭转局势")

        tmp = tempfile.mkdtemp(prefix="rec-sig-")
        try:
            r = ReplayRenderer(work_dir=tmp, clips_dir=tmp, hud_mode="raw", template_id="cinema-combat-16x9")
            src = os.path.join(tmp, "src.mp4")
            with open(src, "wb") as fh:
                fh.write(b"fake-mp4-data")
            meta = recorder.parse_match_meta(payload)
            go_sig = "ab" * 32
            with mock.patch.object(recorder, "probe_duration", return_value=12.0):
                r.persist_master(tmp, clips, [src], meta, 30, signature=go_sig, highlights_snapshot=payload)
            with open(os.path.join(tmp, recorder.MASTER_MANIFEST_NAME), encoding="utf-8") as fh:
                mf = json.load(fh)
            self.assertEqual(mf["schema_version"], 2)
            self.assertEqual(mf["signature"], go_sig)
            self.assertEqual(mf["clips"][0]["camera"]["mode"], "player_view")
            self.assertEqual(mf["clips"][0]["camera"]["cues"], [{"at_sec": 2.1, "mode": "hero_chase"}])
            # Sidecar highlights.snapshot.json preserves display metadata
            with open(os.path.join(tmp, recorder.HIGHLIGHTS_SNAPSHOT_NAME), encoding="utf-8") as sfh:
                snap = json.load(sfh)
            self.assertEqual(snap["clips"][0]["summary"], "瞬断谜团黑洞扭转局势")
            self.assertIsNotNone(r.load_master(tmp, clips, expected_signature=go_sig))
            # Positional clip.id change MUST NOT invalidate master cache (D-05)
            clips_renamed_id = [
                Clip(
                    id="clip-99", label=clips[0].label,
                    start_tick=clips[0].start_tick, end_tick=clips[0].end_tick,
                    start_sec=clips[0].start_sec, end_sec=clips[0].end_sec,
                    camera_mode="player_view",
                    camera={"mode": "player_view", "reason": "rule:skillshot", "cues": [{"at_sec": 2.1, "mode": "hero_chase"}]},
                ),
            ]
            self.assertIsNotNone(r.load_master(tmp, clips_renamed_id, expected_signature=go_sig))
            # Changing camera cues MUST invalidate master cache
            clips_diff_cue = [
                Clip(
                    id=clips[0].id, label=clips[0].label,
                    start_tick=clips[0].start_tick, end_tick=clips[0].end_tick,
                    start_sec=clips[0].start_sec, end_sec=clips[0].end_sec,
                    camera_mode="player_view",
                    camera={"mode": "player_view", "cues": [{"at_sec": 3.5, "mode": "hero_chase"}]},
                ),
            ]
            self.assertIsNone(r.load_master(tmp, clips_diff_cue))
        finally:
            shutil.rmtree(tmp, ignore_errors=True)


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
            self.r.persist_master(
                self.dir, self.clips, self._recorded(), self.meta,
                self.tick_rate, signature="c" * 64, highlights_snapshot=HIGHLIGHTS,
            )
        manifest_path = os.path.join(self.dir, recorder.MASTER_MANIFEST_NAME)
        with open(manifest_path, encoding="utf-8") as fh:
            return json.load(fh), manifest_path

    def test_persist_writes_clips_and_master_manifest_v2(self):
        manifest, path = self._publish()
        self.assertEqual(manifest["schema_version"], 2)
        self.assertEqual(manifest["match_id"], 8000000000)
        self.assertEqual(manifest["steam32_id"], 123456789)
        self.assertEqual(manifest["signature"], "c" * 64)
        self.assertEqual(manifest["recorder_profile"], {
            "width": 1920, "height": 1080, "fps": 60, "hud_mode": "clean",
        })
        self.assertEqual(manifest["storage_backend"], "local")
        self.assertEqual([c["file"] for c in manifest["clips"]], ["clip-01.mp4", "clip-02.mp4"])
        first = manifest["clips"][0]
        self.assertNotIn("id", first, "master.json v2 must not store positional clip id")
        self.assertEqual(first["start_tick"], 45000)
        self.assertEqual(first["end_tick"], 45900)
        self.assertEqual(first["duration_sec"], 30.0)
        self.assertEqual(len(first["sha256"]), 64)
        self.assertEqual(first["camera"]["mode"], "hero_chase")
        self.assertEqual(os.listdir(self.dir).count("clip-01.mp4"), 1)
        self.assertTrue(os.path.isfile(os.path.join(self.dir, recorder.HIGHLIGHTS_SNAPSHOT_NAME)))
        self.assertFalse([f for f in os.listdir(self.dir) if f.endswith(".tmp")],
                         "原子落盘后不得残留 .tmp")
        self.assertTrue(path.endswith("8000000000_123456789/master.json"))

    def test_load_master_hits_after_persist(self):
        self._publish()
        got = self.r.load_master(self.dir, self.clips)
        self.assertEqual(got, [os.path.join(self.dir, "clip-01.mp4"),
                               os.path.join(self.dir, "clip-02.mp4")])

    def test_load_master_rejects_mismatches(self):
        import json
        _, path = self._publish()
        with open(path, encoding="utf-8") as fh:
            good = json.load(fh)
        good_prof = good["recorder_profile"]
        cases = {
            "hud_mode": dict(good, recorder_profile=dict(good_prof, hud_mode="raw")),
            "size": dict(good, recorder_profile=dict(good_prof, width=1280, height=720)),
            "fps": dict(good, recorder_profile=dict(good_prof, fps=30)),
            "fps_not_a_number": dict(good, recorder_profile=dict(good_prof, fps="sixty")),
            "fps_list": dict(good, recorder_profile=dict(good_prof, fps=[60])),
            "fps_dict": dict(good, recorder_profile=dict(good_prof, fps={"value": 60})),
            "fps_missing": dict(good, recorder_profile={k: v for k, v in good_prof.items() if k != "fps"}),
            "schema": dict(good, schema_version=1),
            "clip_order": dict(good, clips=[good["clips"][1], good["clips"][0]]),
            "clip_ticks": dict(good, clips=[dict(good["clips"][0], start_tick=1),
                                            good["clips"][1]]),
            "clip_count": dict(good, clips=good["clips"][:1]),
        }
        for label, bad in cases.items():
            with open(path, "w", encoding="utf-8") as fh:
                json.dump(bad, fh)
            self.assertIsNone(self.r.load_master(self.dir, self.clips), label)
        with open(path, "w", encoding="utf-8") as fh:
            json.dump(good, fh)
        self.assertIsNone(
            self.r.load_master(self.dir, self.clips, expected_signature="f" * 64),
            "signature mismatch",
        )
        os.remove(os.path.join(self.dir, "clip-02.mp4"))
        self.assertIsNone(self.r.load_master(self.dir, self.clips), "missing clip file")
        open(os.path.join(self.dir, "clip-02.mp4"), "wb").close()
        self.assertIsNone(self.r.load_master(self.dir, self.clips), "empty clip file")
        with open(path, "w", encoding="utf-8") as fh:
            fh.write("{not json")
        self.assertIsNone(self.r.load_master(self.dir, self.clips), "corrupt manifest")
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
        self.assertEqual(r.template.id, "cinema-combat-16x9")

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
        self.assertTrue(os.path.isfile(os.path.join(self.dir, recorder.MASTER_MANIFEST_NAME)))

    def test_master_hit_unaffected_by_render_options_and_forwards_to_compositor(self):
        self._publish()
        r = ReplayRenderer(
            outputs_dir=os.path.join(self.tmp, "out"),
            work_dir=os.path.join(self.tmp, "work"),
            clips_dir=os.path.join(self.tmp, "clips"), hud_mode="clean",
            template_id="combat-rush-9x16")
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
        self.assertEqual(captured["template_id"], "combat-rush-9x16")
        self.assertEqual(captured["clip_paths"], [os.path.join(self.dir, "clip-01.mp4"),
                                                  os.path.join(self.dir, "clip-02.mp4")])
        self.assertEqual(captured["quality"], "high")
        self.assertEqual(captured["render_options"], opts)
        self.assertEqual(captured["meta"].hero_cn, "马格纳斯")
        self.assertEqual(captured["meta"].kills, 18)


class CameraMasterTapeTests(unittest.TestCase):
    """Tests camera_mode / tags persistence, legacy tape reuse, and structured peak forwarding."""

    def setUp(self):
        self.tmp = tempfile.mkdtemp(prefix="cam-master-")
        self.clips, _, self.tick_rate = parse_highlights(HIGHLIGHTS)
        self.meta = recorder.parse_match_meta(HIGHLIGHTS)
        self.r = ReplayRenderer(
            outputs_dir=os.path.join(self.tmp, "out"),
            work_dir=os.path.join(self.tmp, "work"),
            clips_dir=os.path.join(self.tmp, "clips"),
            hud_mode="clean",
            template_id="cinema-combat-16x9",
        )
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

    def _publish(self, clips=None):
        import json
        target_clips = clips if clips is not None else self.clips
        with mock.patch.object(recorder, "probe_duration", return_value=30.0):
            self.r.persist_master(self.dir, target_clips, self._recorded(), self.meta, self.tick_rate)
        manifest_path = os.path.join(self.dir, recorder.MASTER_MANIFEST_NAME)
        with open(manifest_path, encoding="utf-8") as fh:
            return json.load(fh), manifest_path

    def test_load_master_camera_mode_invalidation_and_reload(self):
        import json
        manifest, _path = self._publish()
        self.assertEqual(manifest["clips"][0]["camera"]["mode"], "hero_chase")

        # 1. Upgrading a clip to player_view MUST invalidate the hero_chase master tape
        upgraded = [
            Clip(
                id=self.clips[0].id, label=self.clips[0].label,
                start_tick=self.clips[0].start_tick, end_tick=self.clips[0].end_tick,
                start_sec=self.clips[0].start_sec, end_sec=self.clips[0].end_sec,
                type=self.clips[0].type, score=self.clips[0].score,
                tags=("long_range",), camera_mode="player_view",
                camera={"mode": "player_view", "reason": "rule:skillshot_long_range"},
            ),
            self.clips[1],
        ]
        self.assertIsNone(self.r.load_master(self.dir, upgraded))

        # 2. Persisting player_view clips stores camera.mode/reason and hits on reload,
        #    while rejecting fallback back to hero_chase.
        saved, _ = self._publish(upgraded)
        self.assertEqual(saved["clips"][0]["camera"]["mode"], "player_view")
        self.assertEqual(saved["clips"][0]["camera"]["reason"], "rule:skillshot_long_range")
        self.assertIsNotNone(self.r.load_master(self.dir, upgraded))
        self.assertIsNone(self.r.load_master(self.dir, self.clips))

    def test_render_forwards_structured_peak_events_to_compose(self):
        self._publish()
        seen = {}

        def fake_compose(clip_paths, labels, out_path, meta=None, **kw):
            seen["clip_events"] = kw.get("clip_events")
            with open(out_path, "wb") as fh:
                fh.write(b"mp4")
            return out_path

        self.r.compose = fake_compose  # type: ignore[method-assign]
        self.r._launch_dota = lambda *a, **k: self.fail("must reuse master")
        payload = {
            **HIGHLIGHTS,
            "clips": [
                {
                    **HIGHLIGHTS["clips"][0],
                    "key_events": [
                        {"sec": 1510.0, "type": "low_hp", "role": "setup", "weight": 0.5},
                        {"sec": 1515.5, "type": "kill", "role": "climax", "weight": 2.0},
                    ],
                },
                HIGHLIGHTS["clips"][1],
            ],
        }
        with mock.patch.object(recorder, "probe_duration", return_value=30.0):
            self.r.render(payload, "/tmp/x.dem", "jobpeaks")
        self.assertEqual(len(seen["clip_events"]), 2)
        self.assertEqual(seen["clip_events"][0][0]["offset"], 10.0)
        self.assertEqual(seen["clip_events"][0][0]["role"], "setup")
        self.assertEqual(seen["clip_events"][0][1]["offset"], 15.5)
        self.assertEqual(seen["clip_events"][0][1]["role"], "climax")
        self.assertEqual(seen["clip_events"][0][1]["weight"], 2.0)


class ReliabilityAndDiagnosticsTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.mkdtemp(prefix="rec-rel-")
        self.dota_dir = os.path.join(self.tmp, "dota2")
        os.makedirs(os.path.join(self.dota_dir, "game", "dota"), exist_ok=True)
        self.console_log = os.path.join(self.dota_dir, "game", "dota", "console.log")

    def tearDown(self):
        shutil.rmtree(self.tmp, ignore_errors=True)

    def _make_renderer(self, **kwargs):
        defaults = dict(
            dota2_dir=self.dota_dir,
            work_dir=os.path.join(self.tmp, "work"),
            outputs_dir=os.path.join(self.tmp, "out"),
            clips_dir=os.path.join(self.tmp, "clips"),
            template_id="cinema-combat-16x9",
        )
        defaults.update(kwargs)
        return ReplayRenderer(**defaults)

    def test_prepare_replay_waits_for_pregame_before_connecting_vconsole(self):
        order = []
        r = self._make_renderer(hud_mode="raw")

        def fake_wait(marker, timeout=300.0):
            order.append("wait:" + marker)
            return True

        class FakeVC:
            def __init__(self, *args, **kwargs):
                order.append("vc_init")

            def connect(self, **kwargs):
                order.append("vc_connect")
                return self

            def ping(self, timeout=3.0):
                order.append("vc_ping")
                return True

            def send_all(self, cmds):
                order.extend("cmd:" + c for c in cmds)

            def close(self):
                pass

        r._wait_console_marker = fake_wait  # type: ignore[method-assign]
        with mock.patch.object(recorder, "VConsole2", FakeVC):
            r.prepare_replay(3)

        self.assertLess(order.index("wait:PregameHud"), order.index("vc_connect"))
        self.assertLess(order.index("vc_connect"), order.index("vc_ping"))
        self.assertIn("cmd:tv_nochat 1", order)
        self.assertIn("cmd:dota_spectator_hero_index 3", order)

    def test_wait_console_marker_fails_fast_when_dota_exits(self):
        r = self._make_renderer()
        r._is_dota_alive = lambda: False  # type: ignore[method-assign]
        t0 = time.monotonic()
        with self.assertRaises(recorder.DotaCrashError) as ctx:
            r._wait_console_marker("PregameHud", timeout=30.0)
        self.assertLess(time.monotonic() - t0, 2.0)
        self.assertTrue(ctx.exception.retryable)

    def test_wait_console_marker_fails_fast_on_corrupt_demo_marker(self):
        with open(self.console_log, "w", encoding="utf-8") as fh:
            fh.write("12/24 06:23:32 [Demo] CDemoFile::Open: couldn't open /data/replays/bad.dem\n")
        r = self._make_renderer()
        with self.assertRaises(recorder.ReplayLoadError) as ctx:
            r._wait_console_marker("PregameHud", timeout=30.0)
        self.assertFalse(ctx.exception.retryable)
        self.assertIn("无法加载", ctx.exception.user_message)

    def test_seek_does_not_swallow_vconsole_error(self):
        calls = {"n": 0}

        class BrokenVC:
            def send_all(self, cmds):
                calls["n"] += 1
                raise recorder.VConsoleDisconnectedError("pipe broken")

            def send(self, cmd):
                raise recorder.VConsoleDisconnectedError("pipe broken")

        r = self._make_renderer()
        r._vc = BrokenVC()  # type: ignore[assignment]
        with self.assertRaises(recorder.RenderError):
            r.seek(45000, attempts=8)
        self.assertEqual(calls["n"], 1, "VConsole error must not be retried 8 times as not-in-game")

    def test_startup_retry_recovers_from_transient_engine_error(self):
        r = self._make_renderer(
            diag_dir=os.path.join(self.tmp, "failed"),
            startup_retries=1,
            hud_mode="raw",
        )
        launches = {"n": 0}
        prepares = {"n": 0}

        def fake_launch(dem_path):
            launches["n"] += 1

        def fake_prepare(spec_idx):
            prepares["n"] += 1
            if prepares["n"] == 1:
                raise recorder.DotaCrashError("首次启动失败", retryable=True)

        def fake_record(clip, spec_idx, idx, total):
            p = os.path.join(r.work_dir, "%s-%02d.mp4" % (clip.id, idx))
            with open(p, "wb") as fh:
                fh.write(b"mp4-data" * 1024)
            return p

        def fake_compose(paths, labels, out_path, meta=None, **kw):
            with open(out_path, "wb") as fh:
                fh.write(b"final-mp4")
            return out_path

        r._launch_dota = fake_launch  # type: ignore[method-assign]
        r.prepare_replay = fake_prepare  # type: ignore[method-assign]
        r.record_clip = fake_record  # type: ignore[method-assign]
        r.compose = fake_compose  # type: ignore[method-assign]
        r._stop_dota = lambda: None  # type: ignore[method-assign]
        r._stop_event.wait = lambda *a, **k: False  # type: ignore[method-assign]

        with mock.patch.object(recorder, "probe_duration", return_value=20.0):
            out = r.render(HIGHLIGHTS, "/tmp/demo.dem", "job-retry")
        self.assertTrue(os.path.isfile(out))
        self.assertEqual(launches["n"], 2)
        self.assertEqual(prepares["n"], 2)
        self.assertFalse(os.path.exists(os.path.join(self.tmp, "failed")),
                         "successful render must not create failure diagnostic bundles")

    def test_failure_saves_diagnostic_bundle_with_console_tail(self):
        with open(self.console_log, "w", encoding="utf-8") as fh:
            fh.write("12/24 06:23:39 [Client] PregameHud - visible\n")
            fh.write("12/24 06:23:40 [VConComm] VConsole client connection from 127.0.0.1\n")
        diag_dir = os.path.join(self.tmp, "failed")
        r = self._make_renderer(
            diag_dir=diag_dir,
            startup_retries=0,
        )
        r._launch_dota = lambda dem: None  # type: ignore[method-assign]
        r._stop_dota = lambda: None  # type: ignore[method-assign]
        r.prepare_replay = lambda idx: (_ for _ in ()).throw(
            recorder.RenderError("回放控制通道连接中断，自动重连失败，请重试本任务",
                                 detail="BrokenPipeError: [Errno 32]")
        )  # type: ignore[method-assign]
        with self.assertRaises(recorder.RenderError):
            r.render(HIGHLIGHTS, "/tmp/demo.dem", "job-diag-1")
        bundles = os.listdir(diag_dir)
        self.assertEqual(len(bundles), 1)
        bundle = os.path.join(diag_dir, bundles[0])
        self.assertTrue(os.path.isfile(os.path.join(bundle, "diag.json")))
        self.assertTrue(os.path.isfile(os.path.join(bundle, "console_tail.log")))
        with open(os.path.join(bundle, "diag.json"), encoding="utf-8") as fh:
            diag = __import__("json").load(fh)
        self.assertEqual(diag["job_id"], "job-diag-1")
        self.assertEqual(diag["match_id"], HIGHLIGHTS["match_id"])
        self.assertIn("BrokenPipeError", diag["detail"])
        with open(os.path.join(bundle, "console_tail.log"), encoding="utf-8") as fh:
            self.assertIn("PregameHud", fh.read())


class CaptureStatsTests(unittest.TestCase):
    """Tests B3 capture health probe, warning thresholds, timeline persistence, and real ffmpeg."""

    @staticmethod
    def _framemd5_stdout(hashes):
        lines = [
            "#format: frame checksums",
            "#version: 2",
            "#hash: MD5",
            "#stream#, dts, pts, duration, size, hash",
        ]
        for idx, h in enumerate(hashes):
            lines.append("0, %10d, %10d, 1, 2304, %s" % (idx, idx, h))
        return "\n".join(lines) + "\n"

    def test_probe_capture_stats_parses_unique_single_and_duplicate_runs(self):
        # 1. All unique frames (fallback to expected_fps when duration probe unavailable)
        unique_out = self._framemd5_stdout(["h1", "h2", "h3", "h4", "h5"])
        proc_ok = subprocess.CompletedProcess(["ffmpeg"], 0, stdout=unique_out, stderr="")
        with mock.patch.object(recorder.subprocess, "run", return_value=proc_ok), \
                mock.patch.object(recorder, "probe_duration", side_effect=RuntimeError("no ffprobe")):
            stats = recorder.probe_capture_stats("/fake/unique.mp4", expected_fps=60.0)
        self.assertEqual(stats, {
            "total_frames": 5,
            "dup_frames": 0,
            "dup_ratio": 0.0,
            "eff_fps": 60.0,
            "max_dup_run": 0,
        })

        # 2. Single frame edge case -> dup_ratio=0.0
        single_out = self._framemd5_stdout(["only_frame"])
        proc_single = subprocess.CompletedProcess(["ffmpeg"], 0, stdout=single_out, stderr="")
        with mock.patch.object(recorder.subprocess, "run", return_value=proc_single), \
                mock.patch.object(recorder, "probe_duration", side_effect=RuntimeError("no ffprobe")):
            stats_one = recorder.probe_capture_stats("/fake/one.mp4", expected_fps=60.0)
        self.assertEqual(stats_one, {
            "total_frames": 1,
            "dup_frames": 0,
            "dup_ratio": 0.0,
            "eff_fps": 60.0,
            "max_dup_run": 0,
        })

        # 3. Duplicate frames + consecutive run: [a, a, b, c, c, c, c, d] -> 8 frames, 4 dups, max_dup_run=3
        dup_out = self._framemd5_stdout(["a", "a", "b", "c", "c", "c", "c", "d"])
        proc_dup = subprocess.CompletedProcess(["ffmpeg"], 0, stdout=dup_out, stderr="")
        with mock.patch.object(recorder.subprocess, "run", return_value=proc_dup), \
                mock.patch.object(recorder, "probe_duration", side_effect=RuntimeError("no ffprobe")):
            stats_dup = recorder.probe_capture_stats("/fake/dup.mp4", expected_fps=60.0)
        self.assertEqual(stats_dup, {
            "total_frames": 8,
            "dup_frames": 4,
            "dup_ratio": round(4 / 7, 4),
            "eff_fps": round(60.0 * (1.0 - round(4 / 7, 4)), 2),
            "max_dup_run": 3,
        })

        # 4. When actual duration_sec > 0 is available, eff_fps uses (total_frames - dup_frames) / duration_sec
        with mock.patch.object(recorder.subprocess, "run", return_value=proc_dup), \
                mock.patch.object(recorder, "probe_duration", return_value=0.2):
            stats_dur = recorder.probe_capture_stats("/fake/dup.mp4", expected_fps=60.0)
        self.assertEqual(stats_dur["eff_fps"], 20.0)

    def test_probe_capture_stats_degrades_gracefully_on_failures(self):
        cases = [
            ("missing_ffmpeg", mock.patch.object(recorder.subprocess, "run", side_effect=FileNotFoundError("ffmpeg"))),
            ("timeout", mock.patch.object(
                recorder.subprocess, "run",
                side_effect=subprocess.TimeoutExpired(cmd=["ffmpeg"], timeout=30.0),
            )),
            ("nonzero_rc", mock.patch.object(
                recorder.subprocess, "run",
                return_value=subprocess.CompletedProcess(["ffmpeg"], 1, stdout="", stderr="Invalid data"),
            )),
            ("empty_output", mock.patch.object(
                recorder.subprocess, "run",
                return_value=subprocess.CompletedProcess(["ffmpeg"], 0, stdout="#format: frame checksums\n", stderr=""),
            )),
        ]
        for label, patcher in cases:
            with self.subTest(case=label):
                with patcher, self.assertLogs("recorder", level="WARNING"):
                    self.assertIsNone(recorder.probe_capture_stats("/fake/bad.mp4"))

    def test_record_clip_logs_capture_stats_warns_on_threshold_and_returns_str(self):
        tmp = tempfile.mkdtemp(prefix="rec-stats-")

        class FakeVC:
            def send(self, cmd):
                pass

            def send_all(self, cmds):
                pass

        class FakeProc:
            returncode = 0

            def __init__(self, out_path):
                self._out = out_path

            def communicate(self, timeout=None):
                with open(self._out, "wb") as fh:
                    fh.write(b"0" * (70 * 1024))
                return ("ok", "")

        r = ReplayRenderer(work_dir=tmp, hud_mode="raw", template_id="cinema-combat-16x9", fps=60)
        r._vc = FakeVC()  # type: ignore[assignment]
        r.seek = lambda *a, **k: None
        r.collapse_replay_panel = lambda: False
        r.procs.popen = lambda cmd, **kw: FakeProc(cmd[cmd.index("-o") + 1])  # type: ignore[method-assign]

        clip = Clip(id="clip-1", label="DOUBLE KILL", start_tick=3000, end_tick=3300,
                    start_sec=100.0, end_sec=110.0)
        try:
            # Healthy clip: INFO logged, NO WARNING, and duration_sec=got is forwarded
            healthy = {"total_frames": 600, "dup_frames": 6, "dup_ratio": 0.01, "eff_fps": 59.4, "max_dup_run": 1}
            with mock.patch.object(recorder, "probe_duration", return_value=10.0), \
                    mock.patch.object(recorder, "probe_capture_stats", return_value=healthy) as mock_probe_stats, \
                    mock.patch.object(recorder.time, "sleep", lambda *_: None), \
                    self.assertLogs("recorder", level="INFO") as cm:
                out = r.record_clip(clip, 0, 1, 1)
            mock_probe_stats.assert_called_once_with(out, expected_fps=60.0, duration_sec=10.0)
            self.assertIsInstance(out, str)
            self.assertTrue(os.path.isfile(out))
            self.assertEqual(r._clip_capture_stats[out], healthy)
            self.assertTrue(any("clip 1 capture_stats: frames=600 dup=6 (1.0%) eff_fps=59.4 max_dup_run=1" in m
                                for m in cm.output))
            self.assertFalse(any("WARNING" in m for m in cm.output))

            # High dup_ratio (> 0.10) triggers WARNING
            high_dup = {"total_frames": 600, "dup_frames": 120, "dup_ratio": 0.2003, "eff_fps": 48.0, "max_dup_run": 1}
            with mock.patch.object(recorder, "probe_duration", return_value=10.0), \
                    mock.patch.object(recorder, "probe_capture_stats", return_value=high_dup), \
                    mock.patch.object(recorder.time, "sleep", lambda *_: None), \
                    self.assertLogs("recorder", level="WARNING") as cm_warn:
                out2 = r.record_clip(clip, 0, 1, 1)
            self.assertIsInstance(out2, str)
            self.assertTrue(any("high duplicate frames" in m for m in cm_warn.output))

            # Long consecutive duplicate run (max_dup_run >= 3) triggers WARNING even with low dup_ratio
            long_run = {"total_frames": 600, "dup_frames": 3, "dup_ratio": 0.005, "eff_fps": 59.7, "max_dup_run": 3}
            with mock.patch.object(recorder, "probe_duration", return_value=10.0), \
                    mock.patch.object(recorder, "probe_capture_stats", return_value=long_run), \
                    mock.patch.object(recorder.time, "sleep", lambda *_: None), \
                    self.assertLogs("recorder", level="WARNING") as cm_run:
                r.record_clip(clip, 0, 1, 1)
            self.assertTrue(any("max_dup_run=3" in m for m in cm_run.output))

            # Env CAPTURE_DUP_WARN_RATIO overrides default 0.10 threshold
            mid_dup = {"total_frames": 600, "dup_frames": 48, "dup_ratio": 0.08, "eff_fps": 55.2, "max_dup_run": 1}
            with mock.patch.dict(os.environ, {"CAPTURE_DUP_WARN_RATIO": "0.05"}), \
                    mock.patch.object(recorder, "probe_duration", return_value=10.0), \
                    mock.patch.object(recorder, "probe_capture_stats", return_value=mid_dup), \
                    mock.patch.object(recorder.time, "sleep", lambda *_: None), \
                    self.assertLogs("recorder", level="WARNING") as cm_env:
                r.record_clip(clip, 0, 1, 1)
            self.assertTrue(any("high duplicate frames" in m for m in cm_env.output))

            # Probe returning None never fails recording and clears cached stats
            with mock.patch.object(recorder, "probe_duration", return_value=10.0), \
                    mock.patch.object(recorder, "probe_capture_stats", return_value=None), \
                    mock.patch.object(recorder.time, "sleep", lambda *_: None):
                out_none = r.record_clip(clip, 0, 1, 1)
            self.assertIsInstance(out_none, str)
            self.assertNotIn(out_none, r._clip_capture_stats)
            self.assertNotIn(clip.id, r._clip_capture_stats)
        finally:
            shutil.rmtree(tmp, ignore_errors=True)

    def test_persist_master_writes_capture_stats_without_breaking_v2_schema(self):
        import json
        tmp = tempfile.mkdtemp(prefix="rec-master-stats-")
        try:
            clips, _, tick_rate = parse_highlights(HIGHLIGHTS)
            meta = recorder.parse_match_meta(HIGHLIGHTS)
            r = ReplayRenderer(
                outputs_dir=os.path.join(tmp, "out"),
                work_dir=os.path.join(tmp, "work"),
                clips_dir=os.path.join(tmp, "clips"),
                hud_mode="clean",
            )
            os.makedirs(r.work_dir, exist_ok=True)
            p1 = os.path.join(r.work_dir, "clip-1-01.mp4")
            p2 = os.path.join(r.work_dir, "clip-2-02.mp4")
            for p in (p1, p2):
                with open(p, "wb") as fh:
                    fh.write(b"fake-video-data")
            stats_1 = {"total_frames": 1800, "dup_frames": 18, "dup_ratio": 0.01, "eff_fps": 59.4, "max_dup_run": 1}
            r._clip_capture_stats[p1] = stats_1
            # p2 has no capture_stats -> must be omitted from master.json

            mdir = r.master_dir(meta)
            with mock.patch.object(recorder, "probe_duration", return_value=30.0):
                r.persist_master(mdir, clips, [p1, p2], meta, tick_rate, signature="d" * 64)

            with open(os.path.join(mdir, recorder.MASTER_MANIFEST_NAME), encoding="utf-8") as fh:
                mf = json.load(fh)
            self.assertEqual(mf["schema_version"], 2)
            self.assertEqual(mf["signature"], "d" * 64)
            self.assertEqual(mf["clips"][0]["capture_stats"], stats_1)
            self.assertNotIn("capture_stats", mf["clips"][1])
            # Master tape with capture_stats stays 100% reusable by load_master
            self.assertIsNotNone(r.load_master(mdir, clips, expected_signature="d" * 64))
        finally:
            shutil.rmtree(tmp, ignore_errors=True)

    @unittest.skipUnless(HAVE_FFMPEG, "requires ffmpeg & ffprobe")
    def test_probe_capture_stats_real_ffmpeg_distinguishes_unique_and_duplicated_frames(self):
        tmp = tempfile.mkdtemp(prefix="rec-ffmpeg-stats-")
        try:
            unique_mp4 = os.path.join(tmp, "unique_10fps.mp4")
            dup_mp4 = os.path.join(tmp, "dup_20fps.mp4")
            subprocess.run(
                [
                    "ffmpeg", "-y", "-hide_banner", "-loglevel", "error",
                    "-f", "lavfi", "-i", "testsrc2=duration=1:size=160x90:rate=10",
                    "-c:v", "libx264", "-crf", "0", "-pix_fmt", "yuv420p",
                    unique_mp4,
                ],
                check=True,
                timeout=30,
            )
            subprocess.run(
                [
                    "ffmpeg", "-y", "-hide_banner", "-loglevel", "error",
                    "-f", "lavfi", "-i", "testsrc2=duration=1:size=160x90:rate=10",
                    "-vf", "fps=20",
                    "-c:v", "libx264", "-crf", "0", "-pix_fmt", "yuv420p",
                    dup_mp4,
                ],
                check=True,
                timeout=30,
            )

            stats_unique = recorder.probe_capture_stats(unique_mp4, expected_fps=10.0)
            stats_dup = recorder.probe_capture_stats(dup_mp4, expected_fps=20.0)

            self.assertIsNotNone(stats_unique)
            self.assertIsNotNone(stats_dup)
            assert stats_unique is not None and stats_dup is not None

            # Pure 10fps unique frames: 0% duplicate ratio, ~10 eff_fps
            self.assertEqual(stats_unique["total_frames"], 10)
            self.assertEqual(stats_unique["dup_frames"], 0)
            self.assertEqual(stats_unique["dup_ratio"], 0.0)
            self.assertEqual(stats_unique["max_dup_run"], 0)
            self.assertAlmostEqual(stats_unique["eff_fps"], 10.0, delta=0.5)

            # 10fps duplicated to 20fps: ~50% duplicate ratio (10/19 ≈ 0.5263), ~10 eff_fps
            self.assertEqual(stats_dup["total_frames"], 20)
            self.assertEqual(stats_dup["dup_frames"], 10)
            self.assertGreaterEqual(stats_dup["dup_ratio"], 0.45)
            self.assertLessEqual(stats_dup["dup_ratio"], 0.55)
            self.assertEqual(stats_dup["max_dup_run"], 1)
            self.assertAlmostEqual(stats_dup["eff_fps"], 10.0, delta=0.5)
        finally:
            shutil.rmtree(tmp, ignore_errors=True)

    def test_probe_capture_stats_maps_video_stream0_and_skips_probe_duration_when_duration_given(self):
        # Mix a stream-1 line into framemd5 output to ensure only stream 0 is counted
        mixed_stdout = (
            self._framemd5_stdout(["a", "a", "b", "c"])
            + "1,          0,          0, 1, 1024, ignored_audio_hash\n"
        )
        proc_ok = subprocess.CompletedProcess(["ffmpeg"], 0, stdout=mixed_stdout, stderr="")
        with mock.patch.object(recorder.subprocess, "run", return_value=proc_ok) as mock_run, \
                mock.patch.object(
                    recorder,
                    "probe_duration",
                    side_effect=AssertionError("probe_duration must not be called when duration_sec is provided"),
                ):
            stats = recorder.probe_capture_stats("/fake/clip.mp4", expected_fps=60.0, duration_sec=0.5)

        called_cmd = mock_run.call_args[0][0]
        self.assertIn("-map", called_cmd)
        self.assertEqual(called_cmd[called_cmd.index("-map") + 1], "0:v:0")
        self.assertIn("-an", called_cmd)
        self.assertIn("-sn", called_cmd)
        self.assertIn("-dn", called_cmd)
        self.assertEqual(stats, {
            "total_frames": 4,
            "dup_frames": 1,
            "dup_ratio": round(1 / 3, 4),
            "eff_fps": 6.0,
            "max_dup_run": 1,
        })

    def test_capture_dup_warn_ratio_validates_bounds_and_warns_above_one(self):
        for valid_raw, expected in (("0", 0.0), ("0.05", 0.05), ("1.0", 1.0)):
            with mock.patch.dict(os.environ, {"CAPTURE_DUP_WARN_RATIO": valid_raw}):
                self.assertAlmostEqual(recorder.capture_dup_warn_ratio(), expected)

        for invalid_raw in ("1.01", "1.5", "-0.1", "nan", "inf", "not_a_number"):
            with self.subTest(raw=invalid_raw):
                with mock.patch.dict(os.environ, {"CAPTURE_DUP_WARN_RATIO": invalid_raw}), \
                        self.assertLogs("recorder", level="WARNING"):
                    self.assertAlmostEqual(
                        recorder.capture_dup_warn_ratio(),
                        recorder.CAPTURE_DUP_WARN_RATIO,
                    )


class GraphicsProfileTests(unittest.TestCase):
    """Tests B1 graphics ConVar presets, fps_max validation, and VConsole2 readback."""

    EXPECTED_BALANCED_11 = [
        "mat_viewportscale 1.0",
        "cl_globallight_shadow_mode 1",
        "dota_cheap_water 1",
        "r_ssao 0",
        "r_deferred_specular 0",
        "r_deferred_specular_bloom 0",
        "r_deferred_height_fog 0",
        "dota_ambient_creatures 0",
        "r_dota_allow_wind_on_trees 0",
        "r_grass_quality 0",
        "r_dota_fxaa 0",
    ]

    def test_graphics_profile_commands_balanced_ultra_off_and_unknown_fallback(self):
        clean_env = {k: v for k, v in os.environ.items()
                     if k not in ("RENDERER_GRAPHICS_PROFILE", "RENDERER_FPS_MAX")}
        with mock.patch.dict(os.environ, clean_env, clear=True):
            cmds = recorder.graphics_profile_commands()
        self.assertEqual(cmds, self.EXPECTED_BALANCED_11 + ["fps_max 120"])

        with mock.patch.dict(os.environ, {**clean_env, "RENDERER_GRAPHICS_PROFILE": "ultra"}, clear=True):
            self.assertEqual(recorder.graphics_profile_commands(), ["fps_max 120"])

        with mock.patch.dict(os.environ, {**clean_env, "RENDERER_GRAPHICS_PROFILE": "off"}, clear=True):
            self.assertEqual(recorder.graphics_profile_commands(), [])

        with mock.patch.dict(os.environ, {**clean_env, "RENDERER_GRAPHICS_PROFILE": "turbo_potato"}, clear=True), \
                self.assertLogs("recorder", level="WARNING") as cm:
            fallback = recorder.graphics_profile_commands()
        self.assertEqual(fallback, self.EXPECTED_BALANCED_11 + ["fps_max 120"])
        self.assertTrue(any("RENDERER_GRAPHICS_PROFILE" in m for m in cm.output))

    def test_renderer_fps_max_parsing_warnings_and_fallbacks(self):
        clean_env = {k: v for k, v in os.environ.items() if k != "RENDERER_FPS_MAX"}
        with mock.patch.dict(os.environ, clean_env, clear=True):
            self.assertEqual(recorder.renderer_fps_max(), 120)

        for valid_raw, expected in (("0", 0), ("90", 90), ("120", 120), ("144", 144)):
            with mock.patch.dict(os.environ, {"RENDERER_FPS_MAX": valid_raw}):
                self.assertEqual(recorder.renderer_fps_max(), expected)

        # Explicit 60 logs beat-frequency warning but respects user's choice
        with mock.patch.dict(os.environ, {"RENDERER_FPS_MAX": "60", "RENDERER_GRAPHICS_PROFILE": "balanced"}), \
                self.assertLogs("recorder", level="WARNING") as cm60:
            val = recorder.renderer_fps_max()
            cmds = recorder.graphics_profile_commands()
        self.assertEqual(val, 60)
        self.assertEqual(cmds[-1], "fps_max 60")
        self.assertTrue(any("60Hz" in m or "拍频" in m for m in cm60.output))

        # Invalid values warn and fall back to 120
        for bad_raw in ("-1", "30", "75", "89", "abc", "120.5"):
            with self.subTest(fps_max=bad_raw):
                with mock.patch.dict(os.environ, {"RENDERER_FPS_MAX": bad_raw}), \
                        self.assertLogs("recorder", level="WARNING"):
                    self.assertEqual(recorder.renderer_fps_max(), 120)

    def test_apply_graphics_profile_sends_and_logs_readback(self):
        class ReadbackVC:
            def __init__(self):
                self.sent = []
                self._buf = ""

            def mark(self):
                return len(self._buf)

            def send_all(self, cmds):
                for cmd in cmds:
                    self.sent.append(cmd)
                    if cmd == "cl_globallight_shadow_mode":
                        self._buf += "cl_globallight_shadow_mode = 1\n"
                    elif cmd == "dota_cheap_water":
                        self._buf += '"dota_cheap_water" = "1"\n'
                    elif cmd == "r_ssao":
                        self._buf += "[Console] r_ssao = 0\n"
                    elif cmd == "fps_max":
                        self._buf += "fps_max = 120.000000\n"
                    elif cmd.startswith("echo "):
                        self._buf += cmd[5:] + "\n"

            def text_since(self, mark):
                return self._buf[mark:], len(self._buf)

        clean_env = {k: v for k, v in os.environ.items()
                     if k not in ("RENDERER_GRAPHICS_PROFILE", "RENDERER_FPS_MAX")}
        r = ReplayRenderer(hud_mode="raw")
        vc = ReadbackVC()
        r._vc = vc  # type: ignore[assignment]

        with mock.patch.dict(os.environ, clean_env, clear=True), \
                self.assertLogs("recorder", level="INFO") as cm:
            result = r.apply_graphics_profile(readback_timeout=0.5)

        for expected_cmd in self.EXPECTED_BALANCED_11 + ["fps_max 120"]:
            self.assertIn(expected_cmd, vc.sent)
        self.assertEqual(result, {
            "cl_globallight_shadow_mode": "1",
            "dota_cheap_water": "1",
            "r_ssao": "0",
            "fps_max": "120.000000",
        })
        self.assertTrue(any("graphics profile readback" in m and "r_ssao=0" in m for m in cm.output))
        self.assertFalse(any("WARNING" in m for m in cm.output))

        # ultra mode sends fps_max only (no balanced downgrade ConVars)
        vc_ultra = ReadbackVC()
        r._vc = vc_ultra  # type: ignore[assignment]
        with mock.patch.dict(os.environ, {**clean_env, "RENDERER_GRAPHICS_PROFILE": "ultra", "RENDERER_FPS_MAX": "0"}, clear=True), \
                self.assertLogs("recorder", level="INFO"):
            r.apply_graphics_profile(readback_timeout=0.5)
        self.assertIn("fps_max 0", vc_ultra.sent)
        self.assertNotIn("r_ssao 0", vc_ultra.sent)

        # Live Dota 2 VConsole2 PRNT prefixes (e.g. pc_d / cons directly preceding ConVar name)
        parsed = recorder._parse_convar_readback(
            "pc_dcl_globallight_shadow_mode = 1\n"
            "consdota_cheap_water = true\n"
            "r_ssao = false\n"
            "fps_max = 120\n",
            recorder.GRAPHICS_READBACK_CVARS,
        )
        self.assertEqual(parsed, {
            "cl_globallight_shadow_mode": "1",
            "dota_cheap_water": "true",
            "r_ssao": "false",
            "fps_max": "120",
        })

        # off mode must skip VConsole entirely
        class ExplodingVC:
            def send_all(self, cmds):
                raise AssertionError("off mode must not touch VConsole2")

            send = send_all

        r._vc = ExplodingVC()  # type: ignore[assignment]
        with mock.patch.dict(os.environ, {**clean_env, "RENDERER_GRAPHICS_PROFILE": "off"}, clear=True):
            self.assertEqual(r.apply_graphics_profile(), {})

    def test_apply_graphics_profile_degrades_non_fatally_on_vconsole_errors(self):
        clean_env = {k: v for k, v in os.environ.items()
                     if k not in ("RENDERER_GRAPHICS_PROFILE", "RENDERER_FPS_MAX")}
        r = ReplayRenderer(hud_mode="raw")

        # 1. Mock VC without readback methods -> sends commands, warns, does not raise
        sent = []

        class MinimalVC:
            def send_all(self, cmds):
                sent.extend(cmds)

        r._vc = MinimalVC()  # type: ignore[assignment]
        with mock.patch.dict(os.environ, clean_env, clear=True), \
                self.assertLogs("recorder", level="WARNING") as cm_unsup:
            res = r.apply_graphics_profile()
        self.assertEqual(res, {})
        self.assertEqual(sent, self.EXPECTED_BALANCED_11 + ["fps_max 120"])
        self.assertTrue(any("readback unsupported" in m for m in cm_unsup.output))

        # 2. VConsole send error -> warns, does not raise
        class FailingSendVC:
            def send_all(self, cmds):
                raise recorder.VConsoleDisconnectedError("pipe broken")

        r._vc = FailingSendVC()  # type: ignore[assignment]
        with mock.patch.dict(os.environ, clean_env, clear=True), \
                self.assertLogs("recorder", level="WARNING") as cm_send:
            self.assertEqual(r.apply_graphics_profile(), {})
        self.assertTrue(any("send failed" in m for m in cm_send.output))

        # 3. VConsole readback exception -> warns, does not raise
        class FailingReadbackVC:
            def send_all(self, cmds):
                pass

            def mark(self):
                return 0

            def text_since(self, mark):
                raise recorder.VConsoleError("readback error")

        r._vc = FailingReadbackVC()  # type: ignore[assignment]
        with mock.patch.dict(os.environ, clean_env, clear=True), \
                self.assertLogs("recorder", level="WARNING") as cm_rb:
            self.assertEqual(r.apply_graphics_profile(readback_timeout=0.1), {})
        self.assertTrue(any("readback failed" in m for m in cm_rb.output))

        # 4. Readback timeout (no sentinel echoed) -> warns, does not raise
        class SilentVC:
            def send_all(self, cmds):
                pass

            def mark(self):
                return 0

            def text_since(self, mark):
                return "", 0

        r._vc = SilentVC()  # type: ignore[assignment]
        with mock.patch.dict(os.environ, clean_env, clear=True), \
                self.assertLogs("recorder", level="WARNING") as cm_to:
            self.assertEqual(r.apply_graphics_profile(readback_timeout=0.02), {})
        self.assertTrue(any("readback incomplete" in m for m in cm_to.output))

    def test_prepare_replay_invokes_apply_graphics_profile(self):
        sent = []

        class FakeVC:
            def __init__(self, *args, **kwargs):
                pass

            def connect(self, **kwargs):
                return self

            def ping(self, timeout=3.0):
                return True

            def send_all(self, cmds):
                sent.extend(cmds)

            def close(self):
                pass

        clean_env = {k: v for k, v in os.environ.items()
                     if k not in ("RENDERER_GRAPHICS_PROFILE", "RENDERER_FPS_MAX")}
        r = ReplayRenderer(hud_mode="raw")
        r._wait_console_marker = lambda *a, **k: True  # type: ignore[method-assign]
        with mock.patch.dict(os.environ, clean_env, clear=True), \
                mock.patch.object(recorder, "VConsole2", FakeVC):
            r.prepare_replay(2)
        for cmd in self.EXPECTED_BALANCED_11 + ["fps_max 120"]:
            self.assertIn(cmd, sent)


class RendererEnvScriptsTests(unittest.TestCase):
    """Static and shell assertions for B2 xenv.sh (@60Hz) and launch-dota2.sh (Mesa shader cache)."""

    @staticmethod
    def _docker_renderer_script(filename: str) -> str:
        repo_root = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
        candidate = os.path.join(repo_root, "docker", "renderer", filename)
        if os.path.isfile(candidate):
            return candidate
        container_path = os.path.join("/docker", "renderer", filename)
        if os.path.isfile(container_path):
            return container_path
        raise FileNotFoundError("cannot locate docker/renderer/%s" % filename)

    def test_xenv_sh_sets_60hz_refresh_without_duplicate_at(self):
        script_path = self._docker_renderer_script("xenv.sh")
        with open(script_path, "r", encoding="utf-8") as fh:
            content = fh.read()
        self.assertIn("RENDERER_WAYLAND_REFRESH=${RENDERER_WAYLAND_REFRESH:-60}", content)
        self.assertIn("renderer_wayland_mode", content)
        self.assertIn("*@*)", content)
        self.assertIn("output ${RENDERER_WAYLAND_OUTPUT} resolution ${wayland_mode}", content)

        # Verify syntax and actual renderer_wayland_mode() behavior by sourcing xenv.sh
        proc = subprocess.run(["bash", "-n", script_path], capture_output=True, text=True)
        self.assertEqual(proc.returncode, 0, proc.stderr)

        out = subprocess.run(
            [
                "bash", "-c",
                'set -euo pipefail; . "$1"; '
                'renderer_wayland_mode; '
                'renderer_wayland_mode "1920x1080@60Hz" "60"; '
                'renderer_wayland_mode "1280x720" "120"',
                "_", script_path,
            ],
            check=True,
            capture_output=True,
            text=True,
        ).stdout
        self.assertEqual(out.splitlines(), ["1920x1080@60Hz", "1920x1080@60Hz", "1280x720@120Hz"])

    def test_launch_dota2_sh_persists_mesa_shader_cache(self):
        script_path = self._docker_renderer_script("launch-dota2.sh")
        with open(script_path, "r", encoding="utf-8") as fh:
            content = fh.read()
        self.assertIn('export MESA_SHADER_CACHE_DIR="${MESA_SHADER_CACHE_DIR:-/data/shader_cache}"', content)
        self.assertIn('export MESA_SHADER_CACHE_DISABLE="${MESA_SHADER_CACHE_DISABLE:-false}"', content)
        self.assertIn('mkdir -p "$MESA_SHADER_CACHE_DIR" 2>/dev/null || true', content)
        self.assertIn('MESA_SHADER_CACHE_DIR="$MESA_SHADER_CACHE_DIR"', content)
        self.assertIn('MESA_SHADER_CACHE_DISABLE="$MESA_SHADER_CACHE_DISABLE"', content)

        proc = subprocess.run(["bash", "-n", script_path], capture_output=True, text=True)
        self.assertEqual(proc.returncode, 0, proc.stderr)


if __name__ == "__main__":
    unittest.main()

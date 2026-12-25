"""Unit & integration tests for the dynamic combat montage engine."""
import os
import shutil
import struct
import subprocess
import sys
import tempfile
import unittest
import wave

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))

import audio_beats  # noqa: E402
import compositor  # noqa: E402
import montage  # noqa: E402
import templates  # noqa: E402

try:
    from PIL import Image  # noqa: E402
    HAVE_PIL = True
except ImportError:
    Image = None
    HAVE_PIL = False

HAVE_FFMPEG = bool(shutil.which("ffmpeg") and shutil.which("ffprobe"))


class MontagePlanningTests(unittest.TestCase):
    def test_plan_clip_phases_carves_natural_four_phase_speed_ramp(self):
        for bpm in (108.0, 128.0, 132.0, 145.0):
            grid = montage.BeatGrid(bpm=bpm)
            phases = montage.plan_clip_phases(
                duration=30.0, peak_t=19.5,
                trim_dead_air=True, speed_ramp=True, climax_zoom=1.30, target_clip_sec=10.5,
                beat_grid=grid, transition_out=0.28,
            )
            kinds = [p.kind for p in phases]
            self.assertEqual(kinds, ["buildup", "engage", "climax", "exit"], f"bpm={bpm}")
            # Natural buildup speed in [1.10, 1.38] (around 1.25x, NOT 1.65x-2x!)
            self.assertGreaterEqual(phases[0].speed, 1.10, f"bpm={bpm}")
            self.assertLessEqual(phases[0].speed, 1.38, f"bpm={bpm}")
            self.assertAlmostEqual(phases[1].speed, 1.0)
            self.assertLess(phases[2].speed, 0.7)
            self.assertTrue(phases[2].impact_hit)
            self.assertAlmostEqual(phases[2].zoom_start, 1.30)
            # Gentle exit speed in [0.92, 1.30]
            self.assertGreaterEqual(phases[3].speed, 0.92, f"bpm={bpm}")
            self.assertLessEqual(phases[3].speed, 1.30, f"bpm={bpm}")
            # Pre-climax (buildup + engage) must hit exact integer bars (<15ms)
            pre_out = phases[0].out_duration + phases[1].out_duration
            bar_err = abs(pre_out - round(pre_out / grid.bar_sec) * grid.bar_sec)
            self.assertLess(bar_err, 0.015, f"bpm={bpm}: pre_out={pre_out} off bar grid")
            # Net clip duration (minus transition_out) must also hit exact integer bars (<15ms)
            net_out = sum(p.out_duration for p in phases) - 0.28
            net_err = abs(net_out - round(net_out / grid.bar_sec) * grid.bar_sec)
            self.assertLess(net_err, 0.015, f"bpm={bpm}: net_out={net_out} off bar grid")
            # Trims dead air significantly (30s raw -> ~10-12s montage)
            total_out = sum(p.out_duration for p in phases)
            self.assertLess(total_out, 14.0)
            self.assertGreater(total_out, 7.0)

    def test_plan_hook_cuts_picks_spaced_explosive_moments(self):
        bmap = audio_beats.BeatMap(
            bpm=126.0, beat_offset=0.05, bar_sec=4.0 * 60.0 / 126.0,
            drops=(15.2, 30.4), best_drop_sec=15.2, duration_sec=60.0, style="esports",
        )
        hooks = montage.plan_hook_cuts(
            [28.0, 29.0, 31.0, 33.0, 47.0],
            [19.0, 19.5, 21.0, 22.5, 31.5],
            max_cuts=3, beat_grid=bmap,
        )
        self.assertEqual(len(hooks), 3)
        for _ci, ph in hooks:
            self.assertEqual(ph.kind, "hook")
            self.assertTrue(ph.impact_hit)
            self.assertGreater(ph.zoom_start, 1.1)

    def test_synthesize_impact_sfx_track_writes_clean_sfx_without_midi_bed(self):
        tmp = tempfile.mkdtemp(prefix="sfx-test-")
        try:
            out = os.path.join(tmp, "impact-sfx.wav")
            montage.synthesize_impact_sfx_track(
                total_duration=8.0,
                hit_times=[3.5],
                whoosh_times=[6.0],
                out_wav=out,
            )
            with wave.open(out, "rb") as wf:
                self.assertEqual(wf.getnchannels(), 2)
                self.assertEqual(wf.getframerate(), 48000)
                self.assertEqual(wf.getsampwidth(), 2)
                self.assertGreaterEqual(wf.getnframes(), 48000 * 8)
                raw = wf.readframes(wf.getnframes())

            def window_rms(t0: float, t1: float) -> float:
                s0 = int(t0 * 48000) * 2
                s1 = int(t1 * 48000) * 2
                vals = struct.unpack_from("<%dh" % (s1 - s0), raw, s0 * 2)
                return (sum(v * v for v in vals) / max(1, len(vals))) ** 0.5

            # Quiet outside impact/whoosh windows (no MIDI drum/bass/cowbell bed!)
            quiet_rms = window_rms(1.0, 2.5)
            hit_rms = window_rms(3.52, 3.85)
            whoosh_rms = window_rms(5.90, 6.10)
            self.assertLess(quiet_rms, 1.0, f"expected silence outside SFX windows, got rms={quiet_rms:.2f}")
            self.assertGreater(hit_rms, 2000.0, f"expected strong bass boom at hit, got rms={hit_rms:.1f}")
            self.assertGreater(whoosh_rms, 200.0, f"expected audible whoosh at transition, got rms={whoosh_rms:.1f}")
        finally:
            shutil.rmtree(tmp, ignore_errors=True)

    def test_audio_first_beat_and_drop_lock_precision_with_beat_map(self):
        root = templates.default_templates_dir()
        for tpl_id in ("cinema-combat-16x9", "combat-rush-9x16"):
            tpl = templates.load_template(tpl_id, root)
            bgm_path = compositor.resolve_bgm_path(tpl)
            self.assertIsNotNone(bgm_path, f"{tpl_id} should resolve its default real BGM preset")
            bmap = audio_beats.load_beat_map(bgm_path)
            self.assertIsNotNone(bmap, f"{tpl_id} BGM {bgm_path} must have a valid .beats.json BeatMap")

            plan = compositor.build_montage_plan(
                tpl, ["/tmp/a.mp4", "/tmp/b.mp4", "/tmp/c.mp4"],
                [28.5, 20.4, 47.2],
                ["DOUBLE KILL", "DOUBLE KILL", "TEAMFIGHT"],
                [11.5, 15.4, 42.3], "/tmp/out.mp4",
                outro_png="/tmp/outro.png",
                badge_pngs=["/tmp/b0.png", "/tmp/b1.png", "/tmp/b2.png"],
                headline_png=("/tmp/hl.png" if tpl.headline.enabled else None),
                bgm_path=bgm_path,
                sfx_wav_path="/tmp/sfx.wav",
            )
            self.assertTrue(plan.bgm_stitched, f"{tpl_id} must use real section-stitched BGM filter")
            self.assertAlmostEqual(plan.bpm, bmap.bpm, places=2)
            self.assertIn("[abgm]", plan.graph)
            self.assertTrue(plan.buildup_speeds)
            for sp in plan.buildup_speeds:
                self.assertGreaterEqual(sp, 1.10, f"{tpl_id} buildup speed {sp} below 1.10")
                self.assertLessEqual(sp, 1.38, f"{tpl_id} buildup speed {sp} above 1.38")

            bar_sec = bmap.bar_sec
            beat_sec = bmap.beat_sec
            # Hook end must land on an exact bar boundary (<15ms)
            hook_bar_err = abs(plan.hook_end - round(plan.hook_end / bar_sec) * bar_sec)
            self.assertLess(hook_bar_err, 0.015, f"{tpl_id}: hook_end={plan.hook_end} off bar grid")
            # Every main fight climax drop must land on an exact musical Bar Downbeat (<15ms)!
            self.assertEqual(len(plan.drop_times), 3)
            for dt in plan.drop_times:
                bar_err = abs(dt - round(dt / bar_sec) * bar_sec)
                self.assertLess(bar_err, 0.015, f"{tpl_id}: drop {dt}s off bar grid by {bar_err*1000:.1f}ms")
            # Every hook/climax hit must land on an exact beat boundary (<15ms)!
            for ht in plan.hit_times:
                beat_err = abs(ht - round(ht / beat_sec) * beat_sec)
                self.assertLess(beat_err, 0.015, f"{tpl_id}: hit {ht}s off beat grid by {beat_err*1000:.1f}ms")

    def test_audio_first_fallback_when_bgm_disabled(self):
        root = templates.default_templates_dir()
        for tpl_id, expected_bpm in (("cinema-combat-16x9", 128.0), ("combat-rush-9x16", 132.0)):
            tpl = templates.load_template(tpl_id, root)
            plan = compositor.build_montage_plan(
                tpl, ["/tmp/a.mp4", "/tmp/b.mp4"],
                [28.5, 24.0], ["DOUBLE KILL", "TRIPLE KILL"],
                [14.0, 15.0], "/tmp/out.mp4",
                outro_png="/tmp/outro.png",
                badge_pngs=["/tmp/b0.png", "/tmp/b1.png"],
                headline_png=("/tmp/hl.png" if tpl.headline.enabled else None),
                bgm_path=None, sfx_wav_path="/tmp/sfx.wav",
            )
            self.assertFalse(plan.bgm_stitched)
            self.assertAlmostEqual(plan.bpm, expected_bpm)
            bar_sec = 4.0 * 60.0 / expected_bpm
            for dt in plan.drop_times:
                bar_err = abs(dt - round(dt / bar_sec) * bar_sec)
                self.assertLess(bar_err, 0.015)

    def test_detect_clip_peak_anchors_on_explicit_key_event(self):
        # Missing file exercises pure anchor fallback (last kill in double kill)
        pk = montage.detect_clip_peak("/nonexistent/clip.mp4", 47.2, explicit_peaks=[42.27])
        self.assertAlmostEqual(pk, 42.27, places=2)
        pk2 = montage.detect_clip_peak("/nonexistent/clip.mp4", 28.7, explicit_peaks=[10.0, 11.54])
        self.assertAlmostEqual(pk2, 11.54, places=2)

    def test_detect_clip_peak_prioritizes_climax_role_and_weight(self):
        # Climax beats later aftermath and higher-weight setup
        events = [
            {"offset": 8.0, "type": "low_hp", "role": "setup", "weight": 5.0},
            {"offset": 12.5, "type": "kill", "role": "climax", "weight": 1.5},
            {"offset": 16.0, "type": "assist", "role": "aftermath", "weight": 2.0},
        ]
        pk = montage.detect_clip_peak("/nonexistent/clip.mp4", 24.0, explicit_peaks=events)
        self.assertAlmostEqual(pk, 12.5, places=2)

        # Among multiple climaxes, highest weight wins; equal weight picks latest valid peak
        multi_climax = [
            {"offset": 10.0, "type": "kill", "role": "climax", "weight": 2.5},
            {"offset": 14.0, "type": "kill", "role": "climax", "weight": 1.0},
        ]
        self.assertAlmostEqual(
            montage.detect_clip_peak("/nonexistent/clip.mp4", 24.0, explicit_peaks=multi_climax),
            10.0, places=2,
        )
        equal_climax = [
            {"offset": 10.0, "type": "kill", "role": "climax", "weight": 1.5},
            {"offset": 14.2, "type": "kill", "role": "climax", "weight": 1.5},
        ]
        self.assertAlmostEqual(
            montage.detect_clip_peak("/nonexistent/clip.mp4", 24.0, explicit_peaks=equal_climax),
            14.2, places=2,
        )

    def test_detect_clip_peaks_returns_deduped_chronological_multi_peaks(self):
        events = [
            {"offset": 7.0, "type": "cast", "role": "setup", "weight": 0.5},
            {"offset": 10.0, "type": "kill", "role": "climax", "weight": 1.5},
            {"offset": 10.8, "type": "kill", "role": "climax", "weight": 1.0},  # <2s from 10.0 -> deduped
            {"offset": 15.5, "type": "kill", "role": "climax", "weight": 2.0},
            {"offset": 20.0, "type": "kill", "role": "climax", "weight": 1.2},
        ]
        peaks = montage.detect_clip_peaks("/nonexistent/clip.mp4", 26.0, explicit_peaks=events, max_peaks=3)
        self.assertEqual(peaks, [10.0, 15.5, 20.0])
        # max_peaks=1 matches detect_clip_peak (highest-weight climax = 15.5)
        self.assertEqual(
            montage.detect_clip_peaks("/nonexistent/clip.mp4", 26.0, explicit_peaks=events, max_peaks=1),
            [15.5],
        )
        self.assertEqual(
            montage.detect_clip_peaks("/nonexistent/clip.mp4", 26.0, explicit_peaks=events, max_peaks=0),
            [],
        )

    def test_build_montage_plan_emits_speed_ramp_zoom_bloom_bars_and_stitched_bgm(self):
        root = templates.default_templates_dir()
        cinema = templates.load_template("cinema-combat-16x9", root)
        epic_bgm = compositor.resolve_bgm_path(cinema)
        plan = compositor.build_montage_plan(
            cinema, ["/tmp/a.mp4", "/tmp/b.mp4"], [28.0, 30.0],
            ["TEAMFIGHT", "ULTRA KILL"], [19.0, 20.0], "/tmp/out.mp4",
            outro_png="/tmp/outro.png", badge_pngs=["/tmp/b0.png", "/tmp/b1.png"],
            bgm_path=epic_bgm, sfx_wav_path="/tmp/sfx.wav",
        )
        self.assertGreaterEqual(len(plan.hit_times), 4)  # 2 hook hits + 2 climax hits
        self.assertGreaterEqual(len(plan.whoosh_times), 1)
        self.assertTrue(plan.bgm_stitched)
        self.assertTrue(all(1.10 <= s <= 1.38 for s in plan.buildup_speeds))
        g = plan.graph
        self.assertIn("zoompan=z=", g)
        self.assertIn("blend=all_mode=screen", g)
        self.assertIn("chromashift=cbh=10:crh=-10", g)
        self.assertIn("fade=t=in:st=0:d=0.110:color=white", g)
        self.assertIn("xfade=transition=hblur", g)
        self.assertIn("drawbox=x=0:y=0:w=1920", g)
        self.assertIn("atempo=0.500", g)
        self.assertIn("atempo=1.25", g)
        self.assertIn("[abgm]", g)
        self.assertIn("amix=inputs=3", g)

        rush = templates.load_template("combat-rush-9x16", root)
        edm_bgm = compositor.resolve_bgm_path(rush)
        plan_r = compositor.build_montage_plan(
            rush, ["/tmp/a.mp4", "/tmp/b.mp4"], [28.0, 30.0],
            ["TEAMFIGHT", "ULTRA KILL"], [19.0, 20.0], "/tmp/out-r.mp4",
            outro_png="/tmp/outro.png", badge_pngs=["/tmp/b0.png", "/tmp/b1.png"],
            headline_png="/tmp/hl.png", bgm_path=edm_bgm, sfx_wav_path="/tmp/sfx.wav",
        )
        self.assertTrue(plan_r.bgm_stitched)
        self.assertIn("xfade=transition=zoomin", plan_r.graph)
        self.assertIn("zoompan=z=", plan_r.graph)
        self.assertIn("blend=all_mode=screen", plan_r.graph)
        self.assertIn("[abgm]", plan_r.graph)

    def test_ws3_micro_hits_hit_stop_smart_duck_and_loudnorm(self):
        # 1. Micro-hit detection spaces secondary kills >= 1.2s from primary climax and each other
        events = [
            {"offset": 12.0, "type": "kill", "role": "setup", "weight": 1.0},
            {"offset": 12.6, "type": "kill", "role": "setup", "weight": 1.0},  # <1.2s from 12.0 -> skipped
            {"offset": 15.0, "type": "kill", "role": "setup", "weight": 1.0},
            {"offset": 18.2, "type": "kill", "role": "climax", "weight": 2.5},  # <1.2s from primary 19.0 -> skipped
            {"offset": 19.0, "type": "kill", "role": "climax", "weight": 3.0},
            {"offset": 21.5, "type": "assist", "role": "aftermath", "weight": 1.0},  # non-kill -> skipped
        ]
        micro = montage.detect_micro_hit_offsets(events, primary_peak=19.0)
        self.assertEqual(micro, [12.0, 15.0])

        # 2. Build montage plan with hit_stop_sec + micro-hits + smart_duck + loudnorm + pro-cast
        root = templates.default_templates_dir()
        cinema = templates.load_template("cinema-combat-16x9", root)
        epic_bgm = compositor.resolve_bgm_path(cinema)
        bmap = audio_beats.load_beat_map(epic_bgm)
        plan = compositor.build_montage_plan(
            cinema, ["/tmp/a.mp4", "/tmp/b.mp4"], [28.0, 30.0],
            ["TEAMFIGHT", "ULTRA KILL"], [19.0, 20.0], "/tmp/out.mp4",
            outro_png="/tmp/outro.png", badge_pngs=["/tmp/b0.png", "/tmp/b1.png"],
            bgm_path=epic_bgm, sfx_wav_path="/tmp/sfx.wav",
            clip_events=[events, [{"offset": 17.5, "type": "kill"}, {"offset": 20.0, "type": "kill", "role": "climax"}]],
            clip_scores=[40.0, 72.0], clip_types=["teamfight", "ultra_kill"],
        )
        # Hit-stop applied to ULTRA KILL (score 72) with matching tpad + adelay
        self.assertIn("tpad=start_duration=0.080:start_mode=clone", plan.graph)
        self.assertIn("adelay=80|80", plan.graph)
        # Smart sidechain ducking + EBU R128 loudnorm active
        self.assertIn("sidechaincompress=", plan.graph)
        self.assertIn("loudnorm=I=-14:TP=-1.5:LRA=11", plan.graph)
        # Multi-hit micro-punch flash & micro_hit_times emitted
        self.assertTrue(plan.micro_hit_times)
        self.assertIn("color=white@0.28:t=fill:enable='between(t\\,", plan.graph)
        # Bar-lock precision STILL <15ms even with hit-stop freeze!
        for dt in plan.drop_times:
            bar_err = abs(dt - round(dt / bmap.bar_sec) * bmap.bar_sec)
            self.assertLess(bar_err, 0.015, f"hit-stop drifted bar lock by {bar_err*1000:.1f}ms")
        # Smart poster targets highest-scoring clip's drop_time + 0.14s
        self.assertIsNotNone(plan.recommended_poster_sec)
        self.assertAlmostEqual(plan.recommended_poster_sec, plan.drop_times[1] + 0.14, places=2)

        # 3. Synthesized impact SFX contains audible hit-marker tick at micro_hit_times
        tmp = tempfile.mkdtemp(prefix="sfx-micro-")
        try:
            wav_path = os.path.join(tmp, "micro.wav")
            montage.synthesize_impact_sfx_track(
                total_duration=6.0, hit_times=[4.0], whoosh_times=[],
                out_wav=wav_path, micro_hit_times=[2.0],
            )
            with wave.open(wav_path, "rb") as wf:
                raw = wf.readframes(wf.getnframes())

            def _rms(t0: float, t1: float) -> float:
                s0 = int(t0 * 48000) * 2
                s1 = int(t1 * 48000) * 2
                vals = struct.unpack_from("<%dh" % (s1 - s0), raw, s0 * 2)
                return (sum(v * v for v in vals) / max(1, len(vals))) ** 0.5

            self.assertLess(_rms(0.5, 1.5), 1.0)
            self.assertGreater(_rms(2.0, 2.05), 800.0)
        finally:
            shutil.rmtree(tmp, ignore_errors=True)

        # 4. pro-cast-16x9 uses natural_pro, 0.72x climax speed, no hook/hit-stop/flash/shake
        pro = templates.load_template("pro-cast-16x9", root)
        plan_pro = compositor.build_montage_plan(
            pro, ["/tmp/a.mp4", "/tmp/b.mp4"], [28.0, 30.0],
            ["CLUTCH INTERRUPT", "TP COUNTERGANK"], [19.0, 20.0], "/tmp/pro.mp4",
            outro_png="/tmp/outro.png", badge_pngs=["/tmp/b0.png", "/tmp/b1.png"],
            callout_pngs=["/tmp/co0.png", None], bgm_path=epic_bgm,
            clip_scores=[62.0, 58.0],
        )
        self.assertAlmostEqual(plan_pro.hook_end, 0.0)
        self.assertIn("eq=contrast=1.04:saturation=1.06", plan_pro.graph)
        self.assertIn("sidechaincompress=", plan_pro.graph)
        self.assertIn("loudnorm=I=-14:TP=-1.5:LRA=11", plan_pro.graph)
        self.assertNotIn("tpad=", plan_pro.graph)
        self.assertNotIn("chromashift", plan_pro.graph)
        self.assertNotIn("fade=t=in:st=0:d=0.110:color=white", plan_pro.graph)
        self.assertEqual(len(plan_pro.callout_windows), 1)
        self.assertEqual(plan_pro.callout_windows[0][0], 0)
        self.assertAlmostEqual(plan_pro.recommended_poster_sec, plan_pro.drop_times[0] + 0.14, places=2)

    def test_non_climax_seam_zoom_continuity(self):
        # Explicit 4-phase check at climax_zoom=1.30: buildup->engage and climax->exit match exactly
        grid = montage.BeatGrid(bpm=128.0)
        phases = montage.plan_clip_phases(
            duration=30.0, peak_t=19.5,
            trim_dead_air=True, speed_ramp=True, climax_zoom=1.30, target_clip_sec=10.5,
            beat_grid=grid, transition_out=0.28, fps=60,
        )
        self.assertEqual([p.kind for p in phases], ["buildup", "engage", "climax", "exit"])
        self.assertAlmostEqual(phases[0].zoom_start, 1.0, places=6)
        self.assertAlmostEqual(phases[0].zoom_end, 1.04, places=6)
        self.assertAlmostEqual(phases[1].zoom_start, 1.04, places=6)
        self.assertAlmostEqual(phases[1].zoom_end, 1.10, places=6)
        self.assertAlmostEqual(phases[2].zoom_start, 1.30, places=6)
        self.assertAlmostEqual(phases[2].zoom_end, 1.22, places=6)
        self.assertAlmostEqual(phases[3].zoom_start, 1.22, places=6)
        self.assertAlmostEqual(phases[3].zoom_end, 1.0, places=6)

        # Short clip without buildup keeps engage zoom 1.02 -> 1.08
        short_phases = montage.plan_clip_phases(
            duration=6.0, peak_t=2.5,
            trim_dead_air=True, speed_ramp=True, climax_zoom=1.25, target_clip_sec=10.5,
            beat_grid=grid, fps=60,
        )
        self.assertEqual(short_phases[0].kind, "engage")
        self.assertAlmostEqual(short_phases[0].zoom_start, 1.02, places=6)
        self.assertAlmostEqual(short_phases[0].zoom_end, 1.08, places=6)

        # Universal invariant across short/medium/long durations, climax_zoom, trim_dead_air, BPMs
        cases = [
            (3.2, 1.6),
            (5.5, 2.8),
            (10.0, 6.2),
            (14.5, 9.0),
            (28.0, 19.0),
            (36.0, 24.5),
        ]
        for dur, pk in cases:
            for z in (1.0, 1.12, 1.25, 1.30):
                for trim in (True, False):
                    for bpm in (108.0, 128.0, 132.0, 146.0):
                        ps = montage.plan_clip_phases(
                            duration=dur, peak_t=pk,
                            trim_dead_air=trim, speed_ramp=True, climax_zoom=z,
                            target_clip_sec=10.5, beat_grid=montage.BeatGrid(bpm=bpm),
                            transition_out=0.28, fps=60,
                        )
                        for i in range(len(ps) - 1):
                            if not ps[i + 1].impact_hit:
                                self.assertLess(
                                    abs(ps[i].zoom_end - ps[i + 1].zoom_start), 1e-6,
                                    f"seam zoom jump {ps[i].kind}->{ps[i+1].kind}: "
                                    f"{ps[i].zoom_end} != {ps[i+1].zoom_start} "
                                    f"(dur={dur}, pk={pk}, z={z}, trim={trim}, bpm={bpm})",
                                )

    def test_phase_and_hook_boundaries_align_to_frame_grid_and_stay_contiguous(self):
        bmap = audio_beats.BeatMap(
            bpm=146.0, beat_offset=0.526, bar_sec=1.6438,
            drops=(10.389, 26.827, 51.484), best_drop_sec=51.484,
            duration_sec=95.852, style="esports",
        )
        for fps in (30, 60):
            for grid in (montage.BeatGrid(bpm=108.0), montage.BeatGrid(bpm=128.0), bmap):
                for dur, pk in ((6.7, 3.3), (12.345, 7.89), (28.5, 19.23), (30.0, 19.5)):
                    for speed_ramp in (True, False):
                        for trim in (True, False):
                            phases = montage.plan_clip_phases(
                                duration=dur, peak_t=pk,
                                trim_dead_air=trim, speed_ramp=speed_ramp,
                                climax_zoom=1.30, target_clip_sec=10.5,
                                beat_grid=grid, transition_out=0.28, fps=fps,
                            )
                            self.assertTrue(phases)
                            for ph in phases:
                                self.assertGreaterEqual(ph.src_start, 0.0)
                                self.assertLess(ph.src_start, ph.src_end)
                                self.assertLessEqual(ph.src_end, dur + 1e-6)
                                s0_err = abs(ph.src_start * fps - round(ph.src_start * fps))
                                s1_err = abs(ph.src_end * fps - round(ph.src_end * fps))
                                self.assertLess(s0_err, 1e-3, f"src_start={ph.src_start} off 1/{fps} grid")
                                self.assertLess(s1_err, 1e-3, f"src_end={ph.src_end} off 1/{fps} grid")
                                if ph.kind == "engage":
                                    out_err = abs(ph.out_duration * fps - round(ph.out_duration * fps))
                                    self.assertLess(out_err, 0.05, f"engage out_duration={ph.out_duration} off 1/{fps}")
                            # Adjacent phases must share exact source cut boundaries
                            for i in range(len(phases) - 1):
                                self.assertEqual(
                                    phases[i].src_end, phases[i + 1].src_start,
                                    f"non-contiguous phases {phases[i].kind}->{phases[i+1].kind}",
                                )
                            # Full 4-phase clips keep bar/drop lock precision <15ms
                            if speed_ramp and [p.kind for p in phases] == ["buildup", "engage", "climax", "exit"]:
                                pre_out = phases[0].out_duration + phases[1].out_duration
                                pre_err = abs(pre_out - round(pre_out / grid.bar_sec) * grid.bar_sec)
                                self.assertLess(pre_err, 0.015, f"fps={fps} pre_out={pre_out} err={pre_err*1000:.1f}ms")
                                net_out = sum(p.out_duration for p in phases) - 0.28
                                net_err = abs(net_out - round(net_out / grid.bar_sec) * grid.bar_sec)
                                self.assertLess(net_err, 0.015, f"fps={fps} net_out={net_out} err={net_err*1000:.1f}ms")

            # Hook cuts also snap source boundaries to 1/fps grid and keep bar lock <15ms
            hooks = montage.plan_hook_cuts(
                [28.5, 20.4, 47.2], [11.5, 15.4, 42.3],
                max_cuts=3, beat_grid=bmap,
                flash_transition=0.12, exit_transition=0.28, fps=fps,
            )
            self.assertEqual(len(hooks), 3)
            hook_net = 0.0
            for idx_h, (_ci, ph) in enumerate(hooks):
                s0_err = abs(ph.src_start * fps - round(ph.src_start * fps))
                s1_err = abs(ph.src_end * fps - round(ph.src_end * fps))
                self.assertLess(s0_err, 1e-3, f"hook src_start={ph.src_start} off 1/{fps} grid")
                self.assertLess(s1_err, 1e-3, f"hook src_end={ph.src_end} off 1/{fps} grid")
                tr = 0.28 if idx_h == len(hooks) - 1 else 0.12
                hook_net += ph.out_duration - tr
            hook_err = abs(hook_net - round(hook_net / bmap.bar_sec) * bmap.bar_sec)
            self.assertLess(hook_err, 0.015, f"fps={fps} hook_net={hook_net} err={hook_err*1000:.1f}ms")


@unittest.skipUnless(HAVE_FFMPEG and HAVE_PIL, "ffmpeg/ffprobe or Pillow not installed")
class MontageIntegrationTests(unittest.TestCase):
    def _make_clips(self, tmp: str):
        clips = []
        for i, freq in enumerate((440, 660)):
            p = os.path.join(tmp, f"c{i}.mp4")
            subprocess.run([
                "ffmpeg", "-hide_banner", "-loglevel", "error", "-y",
                "-f", "lavfi", "-i", "testsrc2=s=1280x720:r=60:d=12",
                "-f", "lavfi", "-i", f"sine=frequency={freq}:sample_rate=48000:duration=12",
                "-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p",
                "-c:a", "aac", "-ar", "48000", "-ac", "2", "-shortest", p,
            ], check=True)
            clips.append(p)
        return clips

    def test_cinema_combat_16x9_renders_end_to_end_with_real_stitched_bgm(self):
        tmp = tempfile.mkdtemp(prefix="montage-cinema-e2e-")
        try:
            clips = self._make_clips(tmp)
            tpl = templates.load_template("cinema-combat-16x9", templates.default_templates_dir())
            out = os.path.join(tmp, "cinema-out.mp4")
            meta = {"hero_name": "npc_dota_hero_invoker", "match_id": 9118867283,
                    "kills": 16, "deaths": 3, "assists": 14, "win": True}
            compositor.compose_template(
                tpl, clips, ["TEAMFIGHT", "ULTRA KILL"], out,
                meta=meta, clip_events=[[7.5], [8.0]], preset="ultrafast",
            )
            self.assertGreater(os.path.getsize(out), 100_000)
            dur = compositor.probe_duration(out)
            self.assertGreater(dur, 12.0)
        finally:
            shutil.rmtree(tmp, ignore_errors=True)

    def test_combat_rush_9x16_renders_end_to_end_with_real_stitched_bgm(self):
        tmp = tempfile.mkdtemp(prefix="montage-rush-e2e-")
        try:
            clips = self._make_clips(tmp)
            tpl = templates.load_template("combat-rush-9x16", templates.default_templates_dir())
            out = os.path.join(tmp, "rush-out.mp4")
            meta = {"hero_name": "npc_dota_hero_invoker", "match_id": 9118867283,
                    "kills": 16, "deaths": 3, "assists": 14, "win": True}
            compositor.compose_template(
                tpl, clips, ["DOUBLE KILL", "TEAMFIGHT"], out,
                meta=meta, clip_events=[[7.5], [8.0]], preset="ultrafast",
            )
            self.assertGreater(os.path.getsize(out), 100_000)
            dur = compositor.probe_duration(out)
            self.assertGreater(dur, 10.0)
        finally:
            shutil.rmtree(tmp, ignore_errors=True)

    def test_pro_cast_16x9_renders_end_to_end_with_callout_and_smart_poster(self):
        tmp = tempfile.mkdtemp(prefix="montage-procast-e2e-")
        try:
            clips = self._make_clips(tmp)
            tpl = templates.load_template("pro-cast-16x9", templates.default_templates_dir())
            out = os.path.join(tmp, "pro-cast-out.mp4")
            meta = {"hero_name": "npc_dota_hero_rubick", "match_id": 9118867299,
                    "kills": 8, "deaths": 2, "assists": 22, "win": True}
            specs = [
                {"label": "CLUTCH INTERRUPT", "label_cn": "极限断大", "type": "clutch_interrupt",
                 "score": 68, "summary": "隔墙偷取黑洞瞬间反打团灭对手"},
                {"label": "TP COUNTERGANK", "label_cn": "千里支援", "type": "tp_countergank",
                 "score": 56, "summary": ""},
            ]
            plan_meta = {}
            compositor.compose_template(
                tpl, clips, ["CLUTCH INTERRUPT", "TP COUNTERGANK"], out,
                meta=meta, clip_events=[[{"offset": 5.5, "type": "kill"}, {"offset": 7.8, "type": "kill", "role": "climax"}], [{"offset": 8.0, "type": "kill", "role": "climax"}]],
                clip_specs=specs, plan_out=plan_meta, preset="ultrafast",
            )
            self.assertGreater(os.path.getsize(out), 100_000)
            dur = compositor.probe_duration(out)
            self.assertGreater(dur, 10.0)
            self.assertIsNotNone(plan_meta.get("recommended_poster_sec"))
            self.assertGreater(plan_meta["recommended_poster_sec"], 0.1)
            self.assertLess(plan_meta["recommended_poster_sec"], dur)
        finally:
            shutil.rmtree(tmp, ignore_errors=True)

    def test_phonk_montage_9x16_renders_end_to_end_with_hit_stop_and_hype_bgm(self):
        tmp = tempfile.mkdtemp(prefix="montage-phonk-e2e-")
        try:
            clips = self._make_clips(tmp)
            tpl = templates.load_template("phonk-montage-9x16", templates.default_templates_dir())
            out = os.path.join(tmp, "phonk-out.mp4")
            meta = {"hero_name": "npc_dota_hero_nevermore", "match_id": 9118867300,
                    "kills": 20, "deaths": 1, "assists": 10, "win": True}
            specs = [
                {"label": "ULTRA KILL", "label_cn": "四杀狂飙", "type": "ultra_kill",
                 "score": 82, "summary": "魂之挽歌瞬间融化四人"},
                {"label": "RAMPAGE", "label_cn": "五杀暴走", "type": "rampage",
                 "score": 95, "summary": "高地五杀暴走终结比赛"},
            ]
            compositor.compose_template(
                tpl, clips, ["ULTRA KILL", "RAMPAGE"], out,
                meta=meta,
                clip_events=[
                    [{"offset": 5.2, "type": "kill"}, {"offset": 7.5, "type": "kill", "role": "climax"}],
                    [{"offset": 6.0, "type": "kill"}, {"offset": 8.0, "type": "kill", "role": "climax"}],
                ],
                clip_specs=specs, preset="ultrafast",
            )
            self.assertGreater(os.path.getsize(out), 100_000)
            dur = compositor.probe_duration(out)
            self.assertGreater(dur, 10.0)
        finally:
            shutil.rmtree(tmp, ignore_errors=True)


if __name__ == "__main__":
    unittest.main()

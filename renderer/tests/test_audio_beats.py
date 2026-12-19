"""Unit and FFmpeg integration tests for renderer/audio_beats.py."""

from __future__ import annotations

import array
import json
import math
import os
import shutil
import subprocess
import sys
import tempfile
import unittest
import wave

RENDERER_DIR = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
REPO_ROOT = os.path.dirname(RENDERER_DIR)
if RENDERER_DIR not in sys.path:
    sys.path.insert(0, RENDERER_DIR)

import audio_beats  # noqa: E402
from audio_beats import (  # noqa: E402
    BeatMap,
    analyze_track_beats,
    build_stitched_bgm_filter,
    load_beat_map,
    save_beat_map,
)

HAS_FFMPEG = shutil.which("ffmpeg") is not None and shutil.which("ffprobe") is not None


def _resolve_bgm_assets_dir() -> str:
    candidates = [
        os.path.join(REPO_ROOT, "templates", "_assets", "bgm"),
        os.path.join(os.environ.get("TEMPLATES_DIR", "/templates"), "_assets", "bgm"),
        "/templates/_assets/bgm",
    ]
    for cand in candidates:
        if os.path.isdir(cand):
            return cand
    return candidates[0]


BGM_ASSETS_DIR = _resolve_bgm_assets_dir()


def _write_wav_mono(path: str, samples: list[float], sample_rate: int = 16000) -> None:
    pcm = array.array(
        "h",
        (max(-32767, min(32767, int(round(s * 32767.0)))) for s in samples),
    )
    with wave.open(path, "wb") as wf:
        wf.setnchannels(1)
        wf.setsampwidth(2)
        wf.setframerate(sample_rate)
        wf.writeframes(pcm.tobytes())


def _ffprobe_audio(path: str) -> tuple[float, int, int]:
    out = subprocess.check_output(
        [
            "ffprobe", "-v", "error",
            "-select_streams", "a:0",
            "-show_entries", "stream=sample_rate,channels:format=duration",
            "-of", "default=noprint_wrappers=1:nokey=0",
            path,
        ],
        text=True,
    )
    vals: dict[str, str] = {}
    for line in out.splitlines():
        if "=" in line:
            k, v = line.split("=", 1)
            vals[k.strip()] = v.strip()
    return float(vals["duration"]), int(vals["sample_rate"]), int(vals["channels"])


class BeatMapUnitTests(unittest.TestCase):
    def test_beat_sec_property_and_frozen(self) -> None:
        bm = BeatMap(
            bpm=128.0,
            beat_offset=0.125,
            bar_sec=1.875,
            drops=(15.125, 30.125),
            best_drop_sec=15.125,
            duration_sec=120.0,
            style="esports",
        )
        self.assertAlmostEqual(bm.beat_sec, 60.0 / 128.0, places=6)
        with self.assertRaises(AttributeError):
            bm.bpm = 140.0  # type: ignore[misc]

        slow = BeatMap(
            bpm=30.0, beat_offset=0.0, bar_sec=4.0,
            drops=(4.0,), best_drop_sec=4.0, duration_sec=30.0,
        )
        self.assertAlmostEqual(slow.beat_sec, 1.0, places=6)

    def test_save_and_load_round_trip(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            audio_path = os.path.join(tmp, "track.mp3")
            bm = BeatMap(
                bpm=140.0,
                beat_offset=0.05,
                bar_sec=1.7143,
                drops=(13.764, 27.479, 54.907),
                best_drop_sec=27.479,
                duration_sec=142.5,
                style="edm",
            )
            sidecar = save_beat_map(audio_path, bm)
            self.assertEqual(sidecar, os.path.join(tmp, "track.beats.json"))
            self.assertTrue(os.path.isfile(sidecar))

            loaded = load_beat_map(audio_path)
            self.assertIsNotNone(loaded)
            assert loaded is not None
            self.assertAlmostEqual(loaded.bpm, 140.0, places=3)
            self.assertAlmostEqual(loaded.beat_offset, 0.05, places=3)
            self.assertAlmostEqual(loaded.bar_sec, 1.7143, places=4)
            self.assertEqual(loaded.drops, (13.764, 27.479, 54.907))
            self.assertAlmostEqual(loaded.best_drop_sec, 27.479, places=3)
            self.assertAlmostEqual(loaded.duration_sec, 142.5, places=2)
            self.assertEqual(loaded.style, "edm")

    def test_load_missing_and_invalid_sidecars(self) -> None:
        self.assertIsNone(load_beat_map(None))
        self.assertIsNone(load_beat_map(""))
        with tempfile.TemporaryDirectory() as tmp:
            missing = os.path.join(tmp, "missing.mp3")
            self.assertIsNone(load_beat_map(missing))

            bad_audio = os.path.join(tmp, "bad.mp3")
            with open(os.path.join(tmp, "bad.beats.json"), "w", encoding="utf-8") as fh:
                fh.write("{not valid json")
            self.assertIsNone(load_beat_map(bad_audio))

            legacy_audio = os.path.join(tmp, "legacy.mp3")
            with open(os.path.join(tmp, "legacy.beats.json"), "w", encoding="utf-8") as fh:
                json.dump({"bpm": 128.0, "drop_sec": 7.5}, fh)
            loaded = load_beat_map(legacy_audio)
            self.assertIsNotNone(loaded)
            assert loaded is not None
            self.assertAlmostEqual(loaded.best_drop_sec, 7.5, places=3)
            self.assertAlmostEqual(loaded.bar_sec, 1.875, places=4)


class FilterBuilderUnitTests(unittest.TestCase):
    def setUp(self) -> None:
        self.bm = BeatMap(
            bpm=128.0,
            beat_offset=0.10,
            bar_sec=1.875,
            drops=(15.1, 30.1, 45.1),
            best_drop_sec=15.1,
            duration_sec=96.0,
            style="esports",
        )

    def test_multi_drop_filter_structure(self) -> None:
        filters = build_stitched_bgm_filter(
            bgm_input_idx=2,
            total_duration=36.0,
            drop_times=[7.5, 19.5, 30.0],
            beat_map=self.bm,
            bgm_volume=0.36,
            fade_sec=0.50,
            out_label="mybgm",
        )
        joined = ";".join(filters)
        self.assertIn("[2:a]aformat=sample_rates=48000:channel_layouts=stereo", joined)
        self.assertIn("asplit=4", joined)
        self.assertEqual(joined.count("curve=tri"), 6)  # 3 seams * (out + in)
        self.assertIn("amix=inputs=4:duration=longest:dropout_transition=0:normalize=0", joined)
        self.assertIn("atrim=0:36.0000", joined)
        self.assertIn("volume=0.3600", joined)
        self.assertIn("afade=t=out:st=35.5000:d=0.5000", joined)
        self.assertTrue(filters[-1].endswith("[mybgm]"))

    def test_empty_drop_times_simple_trim(self) -> None:
        filters = build_stitched_bgm_filter(
            bgm_input_idx=1,
            total_duration=20.0,
            drop_times=[],
            beat_map=self.bm,
            bgm_volume=0.30,
            fade_sec=0.40,
            out_label="abgm",
        )
        joined = ";".join(filters)
        self.assertNotIn("amix=", joined)
        self.assertIn("atrim=start=0.1000", joined)
        self.assertIn("atrim=0:20.0000", joined)
        self.assertTrue(filters[-1].endswith("[abgm]"))

    def test_edge_case_drop_closer_than_best_drop_to_zero(self) -> None:
        filters = build_stitched_bgm_filter(
            bgm_input_idx=0,
            total_duration=15.0,
            drop_times=[0.85, 8.5],
            beat_map=self.bm,
        )
        joined = ";".join(filters)
        self.assertNotIn("start=-", joined)
        self.assertIn("atrim=start=14.2500", joined)  # 15.1 - 0.85 == 14.25 exact lock!
        self.assertTrue(filters[-1].endswith("[abgm]"))

    def test_edge_case_short_track_tiles_cleanly(self) -> None:
        short_bm = BeatMap(
            bpm=130.0,
            beat_offset=0.05,
            bar_sec=1.8462,
            drops=(3.742,),
            best_drop_sec=3.742,
            duration_sec=8.0,
            style="hype",
        )
        filters = build_stitched_bgm_filter(
            bgm_input_idx=0,
            total_duration=25.0,
            drop_times=[6.0, 15.0],
            beat_map=short_bm,
        )
        joined = ";".join(filters)
        self.assertIn("concat=n=", joined)
        self.assertNotIn("start=-", joined)


@unittest.skipUnless(HAS_FFMPEG, "ffmpeg/ffprobe not installed on host")
class AudioBeatsFFmpegIntegrationTests(unittest.TestCase):
    def test_analyze_synthetic_128bpm_track_with_clear_drops(self) -> None:
        sr = 16000
        dur = 26.0
        bpm = 128.0
        beat_sec = 60.0 / bpm
        bar_sec = 4.0 * beat_sec  # 1.875 s
        drop1 = 4.0 * bar_sec     # 7.500 s
        drop2 = 10.0 * bar_sec    # 18.750 s
        n = int(dur * sr)
        samples = [0.0] * n

        # Build rhythmic kick drum on every beat; quiet buildup before drops, loud chorus after drops
        t_beat = 0.0
        beat_idx = 0
        while t_beat < dur - 0.15:
            in_chorus = (drop1 <= t_beat < drop1 + 3.5 * bar_sec) or (t_beat >= drop2)
            pre_drop_dip = (drop1 - 1.5 * bar_sec <= t_beat < drop1) or (drop2 - 1.5 * bar_sec <= t_beat < drop2)
            amp = 0.85 if in_chorus else (0.14 if pre_drop_dip else 0.30)
            if beat_idx % 4 == 0:
                amp *= 1.15
            start_i = int(round(t_beat * sr))
            kick_len = int(0.14 * sr)
            for k in range(kick_len):
                idx = start_i + k
                if idx >= n:
                    break
                tk = k / float(sr)
                # Pitch-swept kick (140 Hz -> 48 Hz) + subtle synth harmonic during chorus
                freq = 48.0 + 92.0 * math.exp(-tk * 28.0)
                env = math.exp(-tk * 16.0)
                sig = amp * env * math.sin(2.0 * math.pi * freq * tk)
                if in_chorus:
                    sig += 0.25 * amp * math.exp(-tk * 8.0) * math.sin(2.0 * math.pi * 440.0 * tk)
                samples[idx] = max(-0.98, min(0.98, samples[idx] + sig))
            beat_idx += 1
            t_beat = beat_idx * beat_sec

        with tempfile.TemporaryDirectory() as tmp:
            wav_path = os.path.join(tmp, "synth_128.wav")
            _write_wav_mono(wav_path, samples, sample_rate=sr)
            bm = analyze_track_beats(wav_path, style="esports")

            self.assertAlmostEqual(bm.bpm, 128.0, delta=0.5)
            self.assertAlmostEqual(bm.bar_sec, bar_sec, delta=0.02)
            self.assertAlmostEqual(bm.duration_sec, dur, delta=0.05)
            self.assertGreaterEqual(len(bm.drops), 1)
            # Best drop must lock tightly onto one of the real drops (7.5s or 18.75s)
            min_err = min(abs(bm.best_drop_sec - drop1), abs(bm.best_drop_sec - drop2))
            self.assertLess(min_err, 0.12, f"best_drop_sec={bm.best_drop_sec} missed drops ({drop1}, {drop2})")
            # Every detected drop should lie on the bar downbeat grid
            for d in bm.drops:
                phase_err = abs(((d - bm.beat_offset) + 0.5 * bm.bar_sec) % bm.bar_sec - 0.5 * bm.bar_sec)
                self.assertLess(phase_err, 0.02)

    def test_stitched_bgm_drop_lock_under_5ms_precision(self) -> None:
        """Verify EVERY stitched drop lands within <5 ms of its target timestamp in FFmpeg output."""
        sr = 48000
        dur = 30.0
        drop_a = 10.000
        drop_b = 20.000
        n = int(dur * sr)
        # Quiet 220 Hz bed + sharp 20 ms 1 kHz impulse burst right at drop_a and drop_b
        samples = [0.02 * math.sin(2.0 * math.pi * 220.0 * (i / sr)) for i in range(n)]
        burst_len = int(0.012 * sr)
        for marker in (drop_a, drop_b):
            start_i = int(round(marker * sr))
            for k in range(burst_len):
                samples[start_i + k] = 0.95 * math.sin(2.0 * math.pi * 1000.0 * (k / sr))

        bm = BeatMap(
            bpm=128.0,
            beat_offset=0.0,
            bar_sec=1.875,
            drops=(drop_a, drop_b),
            best_drop_sec=drop_a,
            duration_sec=dur,
            style="esports",
        )
        targets = [5.250, 13.750, 19.500]
        total_dur = 24.0

        with tempfile.TemporaryDirectory() as tmp:
            src_wav = os.path.join(tmp, "markers.wav")
            out_wav = os.path.join(tmp, "stitched.wav")
            _write_wav_mono(src_wav, samples, sample_rate=sr)

            fc = ";".join(
                build_stitched_bgm_filter(
                    0,
                    total_dur,
                    targets,
                    bm,
                    bgm_volume=1.0,
                    fade_sec=0.30,
                    out_label="abgm",
                )
            )
            subprocess.run(
                [
                    "ffmpeg", "-hide_banner", "-loglevel", "error", "-y",
                    "-i", src_wav,
                    "-filter_complex", fc,
                    "-map", "[abgm]",
                    "-c:a", "pcm_s16le", "-ar", "48000", "-ac", "1",
                    out_wav,
                ],
                check=True,
            )

            out_dur, out_sr, out_ch = _ffprobe_audio(out_wav)
            self.assertAlmostEqual(out_dur, total_dur, delta=0.02)
            self.assertEqual(out_sr, 48000)
            self.assertEqual(out_ch, 1)

            with wave.open(out_wav, "rb") as wf:
                raw = wf.readframes(wf.getnframes())
            pcm = array.array("h")
            pcm.frombytes(raw)
            if sys.byteorder != "little":
                pcm.byteswap()

            # Locate first onset sample above threshold inside ±0.25s around each target drop
            for target_t in targets:
                lo = max(0, int((target_t - 0.25) * sr))
                hi = min(len(pcm), int((target_t + 0.25) * sr))
                onset_idx = None
                for idx in range(lo, hi):
                    if abs(pcm[idx]) > 10000:  # > 0.30 full scale vs 0.02 bed
                        onset_idx = idx
                        break
                self.assertIsNotNone(onset_idx, f"no drop impulse found near {target_t:.3f}s")
                assert onset_idx is not None
                measured_t = onset_idx / float(sr)
                err_ms = abs(measured_t - target_t) * 1000.0
                self.assertLess(
                    err_ms,
                    5.0,
                    f"drop at target={target_t:.4f}s landed at {measured_t:.4f}s (err={err_ms:.2f}ms >= 5ms)",
                )

    def test_real_bgm_library_assets_and_live_stitch_render(self) -> None:
        """Verify all 3 real CC0 BGM tracks, sidecars, and real FFmpeg stitching."""
        for stem in ("epic", "edm", "hype"):
            mp3_path = os.path.join(BGM_ASSETS_DIR, f"{stem}.mp3")
            self.assertTrue(os.path.isfile(mp3_path), f"missing real BGM asset: {mp3_path}")

            dur, sr, ch = _ffprobe_audio(mp3_path)
            self.assertGreaterEqual(dur, 45.0, f"{stem}.mp3 too short ({dur:.1f}s < 45s)")
            self.assertEqual(sr, 48000, f"{stem}.mp3 must be 48 kHz")
            self.assertEqual(ch, 2, f"{stem}.mp3 must be stereo")

            bm = load_beat_map(mp3_path)
            self.assertIsNotNone(bm, f"missing/invalid sidecar for {stem}.mp3")
            assert bm is not None
            self.assertGreaterEqual(bm.bpm, 105.0)
            self.assertLessEqual(bm.bpm, 155.0)
            self.assertGreaterEqual(len(bm.drops), 1)
            self.assertIn(bm.best_drop_sec, bm.drops)
            self.assertAlmostEqual(bm.duration_sec, dur, delta=0.5)

        # Execute real FFmpeg section-stitching on epic.mp3 (3 drops) and edm.mp3 (0 drops)
        epic_path = os.path.join(BGM_ASSETS_DIR, "epic.mp3")
        epic_bm = load_beat_map(epic_path)
        assert epic_bm is not None

        edm_path = os.path.join(BGM_ASSETS_DIR, "edm.mp3")
        edm_bm = load_beat_map(edm_path)
        assert edm_bm is not None

        with tempfile.TemporaryDirectory() as tmp:
            stitched_epic = os.path.join(tmp, "epic_stitched.m4a")
            fc_epic = ";".join(
                build_stitched_bgm_filter(
                    0,
                    32.0,
                    [7.5, 17.5, 26.0],
                    epic_bm,
                    bgm_volume=0.36,
                    fade_sec=0.45,
                    out_label="abgm",
                )
            )
            subprocess.run(
                [
                    "ffmpeg", "-hide_banner", "-loglevel", "error", "-y",
                    "-i", epic_path,
                    "-filter_complex", fc_epic,
                    "-map", "[abgm]",
                    "-c:a", "aac", "-b:a", "192k", "-ar", "48000", "-ac", "2",
                    stitched_epic,
                ],
                check=True,
            )
            dur_e, sr_e, ch_e = _ffprobe_audio(stitched_epic)
            self.assertAlmostEqual(dur_e, 32.0, delta=0.06)
            self.assertEqual(sr_e, 48000)
            self.assertEqual(ch_e, 2)

            # Empty drops edge case on real MP3
            stitched_edm = os.path.join(tmp, "edm_looped.m4a")
            fc_edm = ";".join(
                build_stitched_bgm_filter(
                    0,
                    14.0,
                    [],
                    edm_bm,
                    bgm_volume=0.34,
                    fade_sec=0.40,
                    out_label="abgm",
                )
            )
            subprocess.run(
                [
                    "ffmpeg", "-hide_banner", "-loglevel", "error", "-y",
                    "-i", edm_path,
                    "-filter_complex", fc_edm,
                    "-map", "[abgm]",
                    "-c:a", "aac", "-b:a", "192k", "-ar", "48000", "-ac", "2",
                    stitched_edm,
                ],
                check=True,
            )
            dur_d, sr_d, ch_d = _ffprobe_audio(stitched_edm)
            self.assertAlmostEqual(dur_d, 14.0, delta=0.06)
            self.assertEqual(sr_d, 48000)
            self.assertEqual(ch_d, 2)

    def test_short_track_and_early_drop_ffmpeg_execution(self) -> None:
        """Verify short-track tiling and early drop (< best_drop_sec) run cleanly in FFmpeg."""
        sr = 48000
        dur = 6.0
        drop_src = 3.500
        n = int(dur * sr)
        samples = [0.02 * math.sin(2.0 * math.pi * 220.0 * (i / sr)) for i in range(n)]
        start_i = int(round(drop_src * sr))
        for k in range(int(0.012 * sr)):
            samples[start_i + k] = 0.95 * math.sin(2.0 * math.pi * 1000.0 * (k / sr))

        short_bm = BeatMap(
            bpm=130.0,
            beat_offset=0.0,
            bar_sec=1.8462,
            drops=(drop_src,),
            best_drop_sec=drop_src,
            duration_sec=dur,
            style="hype",
        )
        # First drop at 0.85s (< best_drop_sec=3.5s); second at 11.5s (> track_dur=6.0s!)
        targets = [0.850, 11.500]
        total_dur = 16.0

        with tempfile.TemporaryDirectory() as tmp:
            src_wav = os.path.join(tmp, "short.wav")
            out_wav = os.path.join(tmp, "short_stitched.wav")
            _write_wav_mono(src_wav, samples, sample_rate=sr)

            fc = ";".join(
                build_stitched_bgm_filter(
                    0, total_dur, targets, short_bm,
                    bgm_volume=1.0, fade_sec=0.20, out_label="abgm",
                )
            )
            subprocess.run(
                [
                    "ffmpeg", "-hide_banner", "-loglevel", "error", "-y",
                    "-i", src_wav,
                    "-filter_complex", fc,
                    "-map", "[abgm]",
                    "-c:a", "pcm_s16le", "-ar", "48000", "-ac", "1",
                    out_wav,
                ],
                check=True,
            )
            out_dur, out_sr, _ = _ffprobe_audio(out_wav)
            self.assertAlmostEqual(out_dur, total_dur, delta=0.02)
            self.assertEqual(out_sr, 48000)

            with wave.open(out_wav, "rb") as wf:
                raw = wf.readframes(wf.getnframes())
            pcm = array.array("h")
            pcm.frombytes(raw)
            if sys.byteorder != "little":
                pcm.byteswap()

            for target_t in targets:
                lo = max(0, int((target_t - 0.20) * sr))
                hi = min(len(pcm), int((target_t + 0.20) * sr))
                onset_idx = next((idx for idx in range(lo, hi) if abs(pcm[idx]) > 10000), None)
                self.assertIsNotNone(onset_idx, f"missing impulse near {target_t:.3f}s")
                assert onset_idx is not None
                err_ms = abs((onset_idx / float(sr)) - target_t) * 1000.0
                self.assertLess(err_ms, 5.0, f"target={target_t:.3f}s err={err_ms:.2f}ms")


if __name__ == "__main__":
    unittest.main()

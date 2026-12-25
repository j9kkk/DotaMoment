"""Unit tests for Stage C WS2/WS3: scoped GPU lock, compose_only release, and S3 master sync."""
import contextlib
import hashlib
import json
import os
import shutil
import sys
import tempfile
import unittest
from unittest import mock

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))

import compositor  # noqa: E402
import recorder  # noqa: E402
import worker  # noqa: E402

SAMPLE_HIGHLIGHTS = {
    "match_id": 96001,
    "steam32_id": 40001,
    "player_slot": 0,
    "hero_name": "npc_dota_hero_nevermore",
    "tick_rate": 30,
    "clips": [
        {
            "id": "clip-1",
            "type": "triple_kill",
            "label": "TRIPLE KILL",
            "start_tick": 1000,
            "end_tick": 1600,
            "start_sec": 33.3,
            "end_sec": 53.3,
            "camera": {"mode": "hero_chase"},
        }
    ],
}


class ScopedGpuLockAndCapabilityTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.mkdtemp(prefix="stagec-worker-")
        self.clips_dir = os.path.join(self.tmp, "clips")
        self.out_dir = os.path.join(self.tmp, "outputs")
        self.work_dir = os.path.join(self.tmp, "work")
        os.makedirs(self.clips_dir, exist_ok=True)
        os.makedirs(self.out_dir, exist_ok=True)
        os.makedirs(self.work_dir, exist_ok=True)

    def tearDown(self):
        shutil.rmtree(self.tmp, ignore_errors=True)

    def _publish_local_master(self):
        mdir = os.path.join(self.clips_dir, "96001_40001")
        os.makedirs(mdir, exist_ok=True)
        clip_path = os.path.join(mdir, "clip-01.mp4")
        with open(clip_path, "wb") as fh:
            fh.write(b"x" * 128)
        prof = recorder.build_recorder_profile(1920, 1080, 60, "clean")
        manifest = {
            "schema_version": recorder.MASTER_SCHEMA_VERSION,
            "match_id": 96001,
            "steam32_id": 40001,
            "signature": "a" * 64,
            "recorder_profile": prof,
            "recorder_profile_hash": recorder.recorder_profile_hash(prof),
            "storage_backend": "local",
            "node_id": "local",
            "analyzer_version": "v2.0.0",
            "created_at": 1700000000,
            "clips": [
                {
                    "file": "clip-01.mp4",
                    "start_tick": 1000,
                    "end_tick": 1600,
                    "duration_sec": 20.0,
                    "sha256": hashlib.sha256(b"x" * 128).hexdigest(),
                    "camera": {"mode": "hero_chase", "reason": "default"},
                }
            ],
        }
        with open(os.path.join(mdir, recorder.MASTER_MANIFEST_NAME), "w", encoding="utf-8") as fh:
            json.dump(manifest, fh)
        return mdir

    def test_python_has_no_clips_signature_and_profile_hash_matches_go(self):
        self.assertFalse(hasattr(recorder, "clips_signature"))
        prof = recorder.build_recorder_profile(1920, 1080, 60, "clean")
        expected = hashlib.sha256(
            b'{"width":1920,"height":1080,"fps":60,"hud_mode":"clean"}'
        ).hexdigest()
        self.assertEqual(recorder.recorder_profile_hash(prof), expected)

    def test_master_hit_never_acquires_gpu_lock(self):
        self._publish_local_master()
        events = []

        @contextlib.contextmanager
        def gpu_lock_factory():
            events.append("gpu_lock_acquired")
            try:
                yield
            finally:
                events.append("gpu_lock_released")

        r = recorder.ReplayRenderer(
            outputs_dir=self.out_dir,
            work_dir=self.work_dir,
            clips_dir=self.clips_dir,
            hud_mode="clean",
            gpu_lock_factory=gpu_lock_factory,
        )

        def fake_compose(paths, labels, out_path, meta=None, **kw):
            events.append("compose")
            with open(out_path, "wb") as fh:
                fh.write(b"mp4")
            return out_path

        r.compose = fake_compose
        r._launch_dota = lambda *a, **k: self.fail("must not launch Dota 2 on master hit")
        with mock.patch.object(recorder, "probe_duration", return_value=20.0):
            r.render(SAMPLE_HIGHLIGHTS, "", "job-hit")
        self.assertTrue(r.master_reused)
        self.assertEqual(events, ["compose"], "命中母带全程不得申请 GPU 锁")

    def test_cold_record_releases_gpu_lock_before_compose_and_s3_publish(self):
        events = []

        @contextlib.contextmanager
        def gpu_lock_factory():
            events.append("gpu_lock_acquired")
            try:
                yield
            finally:
                events.append("gpu_lock_released")

        def fake_publish(*args):
            events.append("s3_publish")

        r = recorder.ReplayRenderer(
            outputs_dir=self.out_dir,
            work_dir=self.work_dir,
            clips_dir=self.clips_dir,
            hud_mode="clean",
            gpu_lock_factory=gpu_lock_factory,
            remote_master_publisher=fake_publish,
        )

        def fake_launch(_dem):
            events.append("launch_dota")

        def fake_record(clip, spectator, idx, total):
            events.append("record_clip")
            p = os.path.join(self.work_dir, "rec-%s.mp4" % clip.id)
            with open(p, "wb") as fh:
                fh.write(b"v" * 64)
            return p

        def fake_compose(paths, labels, out_path, meta=None, **kw):
            events.append("compose")
            with open(out_path, "wb") as fh:
                fh.write(b"mp4")
            return out_path

        r._launch_dota = fake_launch
        r.prepare_replay = lambda *a, **k: None
        r.record_clip = fake_record
        r.compose = fake_compose
        with mock.patch.object(recorder, "probe_duration", return_value=20.0):
            r.render(SAMPLE_HIGHLIGHTS, "/tmp/fake.dem", "job-cold")

        self.assertFalse(r.master_reused)
        self.assertEqual(
            events,
            ["gpu_lock_acquired", "launch_dota", "record_clip", "gpu_lock_released", "s3_publish", "compose"],
        )

    def test_compose_only_raises_master_miss_and_worker_releases_losslessly(self):
        r = recorder.ReplayRenderer(
            outputs_dir=self.out_dir,
            work_dir=os.path.join(self.work_dir, "sub-r"),
            clips_dir=self.clips_dir,
            hud_mode="clean",
            compose_only=True,
        )
        with self.assertRaises(recorder.MasterMissError):
            r.render(SAMPLE_HIGHLIGHTS, "", "job-miss")

        class StubPlane:
            def __init__(self):
                self.worker_id = "cpu-1"
                self.base_url = "http://127.0.0.1:8080"
                self.released = []
                self.results = []

            def heartbeat(self, *a, **k):
                return True

            def release_job(self, job_id, reason="master_miss", needs_record=True):
                self.released.append((job_id, reason, needs_record))
                return {"ok": True}

            def post_result(self, job_id, status, **kw):
                self.results.append((job_id, status, kw))
                return {"ok": True}

        plane = StubPlane()

        class MissRenderer:
            supports_scoped_gpu_lock = True
            master_reused = False

            def render(self, *a, **k):
                raise recorder.MasterMissError("no tape")

            def close(self):
                pass

        w = worker.RenderWorker(
            server_url=plane.base_url,
            work_dir=self.work_dir,
            outputs_dir=self.out_dir,
            clips_dir=self.clips_dir,
            plane=plane,
            renderer_factory=lambda p, t: MissRenderer(),
            capability=worker.WORKER_CAP_COMPOSE_ONLY,
            once=True,
        )
        w.process({
            "job_id": "job-miss-1",
            "match_id": 96001,
            "steam32_id": 40001,
            "template_id": "cinema-combat-16x9",
            "highlights": SAMPLE_HIGHLIGHTS,
        })
        self.assertEqual(plane.released, [("job-miss-1", "master_miss", True)])
        self.assertEqual(plane.results, [], "compose_only miss 必须无损 release，不得标 failed")

    def test_ffmpeg_threads_env_appended_to_encode_args(self):
        with mock.patch.dict(os.environ, {"FFMPEG_THREADS": "4"}):
            args = compositor.quality_encode_args("social")
            self.assertIn("-threads", args)
            self.assertEqual(args[args.index("-threads") + 1], "4")
        with mock.patch.dict(os.environ, {"FFMPEG_THREADS": "0"}):
            args = compositor.quality_encode_args("social")
            self.assertNotIn("-threads", args)


if __name__ == "__main__":
    unittest.main()

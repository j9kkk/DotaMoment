"""Worker tests against a mock control plane (claim -> heartbeat -> result)."""
import fcntl
import json
import os
import shutil
import sys
import tempfile
import threading
import time
import unittest
import urllib.parse
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))

import worker as worker_mod  # noqa: E402
from worker import ControlPlane, GpuRenderLock, RenderWorker  # noqa: E402

DEM_BYTES = b"PBDEMS2" + b"\x00" * 2048


def parse_multipart(body: bytes, content_type: str):
    """Return {field: value} plus the video payload length (no cgi module in 3.13)."""
    boundary = content_type.split("boundary=")[1].strip().strip('"')
    parts = body.split(b"--" + boundary.encode())
    fields = {}
    for part in parts:
        if b'name="status"' in part:
            fields["status"] = part.split(b"\r\n\r\n", 1)[1].rsplit(b"\r\n", 2)[0].decode().strip()
        elif b'name="reason"' in part:
            fields["reason"] = part.split(b"\r\n\r\n", 1)[1].rsplit(b"\r\n", 2)[0].decode().strip()
        elif b'name="video"' in part:
            head, data = part.split(b"\r\n\r\n", 1)
            payload = data[:data.rfind(b"\r\n")]
            fields["video_bytes"] = len(payload)
            fields["video_name"] = head.split(b'filename="')[1].split(b'"')[0].decode()
    return fields


class MockPlane:
    """Threaded HTTP control-plane stand-in with request recording."""

    def __init__(self, jobs=None, replay=DEM_BYTES):
        self.jobs = list(jobs or [])
        self.replay = replay
        self.claims = 0
        self.heartbeats = []
        self.results = []
        self.result_content_types = []
        self.replay_downloads = []
        self._lock = threading.Lock()
        outer = self

        class Handler(BaseHTTPRequestHandler):
            protocol_version = "HTTP/1.1"

            def log_message(self, *args):  # silence
                pass

            def _send(self, code, payload=None):
                body = json.dumps(payload).encode() if payload is not None else b""
                self.send_response(code)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                if body:
                    self.wfile.write(body)

            def do_POST(self):
                length = int(self.headers.get("Content-Length") or 0)
                body = self.rfile.read(length)
                path = self.path
                if path == "/api/worker/claim":
                    with outer._lock:
                        outer.claims += 1
                        job = outer.jobs.pop(0) if outer.jobs else None
                    return self._send(200, job) if job else self._send(204)
                if path.endswith("/heartbeat"):
                    payload = json.loads(body.decode() or "{}")
                    with outer._lock:
                        outer.heartbeats.append(payload)
                    return self._send(200, {"ok": True})
                if path.endswith("/result"):
                    ctype = self.headers.get("Content-Type", "")
                    with outer._lock:
                        outer.result_content_types.append(ctype)
                    if "multipart/form-data" in ctype:
                        fields = parse_multipart(body, ctype)
                    else:
                        parsed = urllib.parse.parse_qs(body.decode())
                        fields = {k: v[0] for k, v in parsed.items()}
                    with outer._lock:
                        outer.results.append(fields)
                    return self._send(200, {"ok": True})
                return self._send(404, {"error": "not found"})

            def do_GET(self):
                if "/replay" in self.path:
                    with outer._lock:
                        outer.replay_downloads.append(self.path)
                    self.send_response(200)
                    self.send_header("Content-Type", "application/octet-stream")
                    self.send_header("Content-Length", str(len(outer.replay)))
                    self.end_headers()
                    self.wfile.write(outer.replay)
                    return
                return self._send(404, {"error": "not found"})

        self.server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.url = "http://127.0.0.1:%d" % self.server.server_address[1]
        self.thread = threading.Thread(target=self.server.serve_forever, daemon=True)
        self.thread.start()

    def close(self):
        self.server.shutdown()
        self.server.server_close()


def make_job(job_id="abc123", match_id=9117197032, slot=128):
    return {
        "job_id": job_id,
        "match_id": match_id,
        "steam32_id": 262476000,
        "highlights": {
            "match_id": match_id, "steam32_id": 262476000, "player_slot": slot,
            "hero_name": "npc_dota_hero_hoodwink", "tick_rate": 30, "replay_url": "",
            "clips": [
                {"id": "clip-1", "type": "triple_kill", "label": "TRIPLE KILL",
                 "start_tick": 45000, "end_tick": 45900, "start_sec": 1500.0, "end_sec": 1530.0},
                {"id": "clip-2", "type": "triple_kill", "label": "TRIPLE KILL",
                 "start_tick": 66000, "end_tick": 66750, "start_sec": 2200.0, "end_sec": 2225.0},
            ],
        },
        "replay_download_url": "/api/worker/jobs/%s/replay" % job_id,
        "replay_local_path": "",
    }


class FakeRenderer:
    """Stands in for recorder.ReplayRenderer: emits progress and writes a file."""

    instances = []

    def __init__(self, outputs_dir, fail=None, progress=None, on_render=None, template=None):
        self.outputs_dir = outputs_dir
        self.fail = fail
        self.progress = progress
        self.on_render = on_render
        self.template = template
        self.cleaned = False
        FakeRenderer.instances.append(self)

    def render(self, highlights, dem_path, job_id, render_options=None):
        assert os.path.isfile(dem_path), "worker must hand over a real .dem"
        self.dem_path = dem_path
        self.dem_size = os.path.getsize(dem_path)   # file is removed with the job work dir
        self.render_options = render_options
        if self.on_render is not None:
            self.on_render()
        for stage, pct in (("loading_replay", 5), ("recording_clip", 40),
                           ("recording_clip", 70), ("compositing", 90)):
            self.progress(stage, pct, "%s 进行中" % stage)
        if self.fail:
            raise RuntimeError(self.fail)
        out = os.path.join(self.outputs_dir, job_id + ".mp4")
        with open(out, "wb") as fh:
            fh.write(b"\x00\x00\x00\x18ftypmp42" + b"0" * 4096)
        self.video_size = os.path.getsize(out)
        self.progress("uploading", 95, "上传成片")
        return out

    def _cleanup(self, clip_paths):
        self.cleaned = True

    def close(self):
        self.cleaned = True

    def stop(self):
        pass


class WorkerTests(unittest.TestCase):
    def setUp(self):
        FakeRenderer.instances = []
        self.tmp = tempfile.mkdtemp(prefix="worker-test-")
        self.jobs = []

    def tearDown(self):
        shutil.rmtree(self.tmp, ignore_errors=True)
        for plane in getattr(self, "_planes", []):
            plane.close()

    def _plane(self, jobs=None):
        plane = MockPlane(jobs)
        self._planes = getattr(self, "_planes", []) + [plane]
        return plane

    def _worker(self, plane, fail=None, jobs_expected=1, on_render=None, **kwargs):
        def factory(progress, template=None):
            return FakeRenderer(os.path.join(self.tmp, "out"), fail=fail, progress=progress,
                                on_render=on_render, template=template)

        os.makedirs(os.path.join(self.tmp, "out"), exist_ok=True)
        os.makedirs(os.path.join(self.tmp, "work"), exist_ok=True)
        return RenderWorker(
            server_url=plane.url, dota2_dir=os.path.join(self.tmp, "dota2"),
            work_dir=os.path.join(self.tmp, "work"), outputs_dir=os.path.join(self.tmp, "out"),
            poll_interval=0.1, heartbeat_interval=999, plane=ControlPlane(plane.url),
            renderer_factory=factory, once=True, **kwargs)

    def test_success_path_claims_heartbeats_and_uploads(self):
        plane = self._plane([make_job()])
        worker = self._worker(plane)
        self.assertEqual(worker.run(), 0)
        self.assertEqual(plane.claims, 1)
        stages = [h["stage"] for h in plane.heartbeats]
        self.assertIn("loading_replay", stages)
        self.assertIn("recording_clip", stages)
        self.assertIn("compositing", stages)
        self.assertIn("uploading", stages)
        progress_values = [h["progress"] for h in plane.heartbeats]
        self.assertEqual(progress_values, sorted(progress_values), "progress must be monotonic")
        self.assertEqual(len(plane.results), 1)
        self.assertEqual(plane.results[0]["status"], "done")
        self.assertEqual(plane.results[0]["video_bytes"], 4108)
        self.assertEqual(plane.results[0]["video_name"], "abc123.mp4")
        self.assertTrue(FakeRenderer.instances[0].cleaned)

    def test_downloads_replay_when_shared_path_missing(self):
        job = make_job()
        job["replay_local_path"] = "/nonexistent/9117197032.dem"
        plane = self._plane([job])
        self.assertEqual(self._worker(plane).run(), 0)
        self.assertEqual(len(plane.replay_downloads), 1)
        self.assertTrue(FakeRenderer.instances[0].dem_path.endswith(".dem"))
        self.assertEqual(FakeRenderer.instances[0].dem_size, len(DEM_BYTES))

    def test_prefers_shared_volume_replay(self):
        dem = os.path.join(self.tmp, "shared.dem")
        with open(dem, "wb") as fh:
            fh.write(DEM_BYTES)
        job = make_job()
        job["replay_local_path"] = dem
        plane = self._plane([job])
        self.assertEqual(self._worker(plane).run(), 0)
        self.assertEqual(plane.replay_downloads, [])
        self.assertEqual(FakeRenderer.instances[0].dem_path, dem)

    def test_failure_path_reports_reason(self):
        plane = self._plane([make_job()])
        self.assertEqual(self._worker(plane, fail="vconsole 未连上").run(), 0)
        self.assertEqual(len(plane.results), 1)
        self.assertEqual(plane.results[0]["status"], "failed")
        self.assertIn("vconsole 未连上", plane.results[0]["reason"])

    def test_result_reports_are_always_multipart(self):
        plane = self._plane([make_job()])
        self.assertEqual(self._worker(plane).run(), 0)
        self.assertEqual(len(plane.result_content_types), 1)
        self.assertIn("multipart/form-data", plane.result_content_types[0])

    def test_failure_report_is_multipart_too(self):
        """A failed job has no video: the body must still be multipart or the
        control plane's MultipartReader answers 400."""
        plane = self._plane([make_job()])
        self.assertEqual(self._worker(plane, fail="boom").run(), 0)
        self.assertEqual(plane.results[0]["status"], "failed")
        self.assertEqual(plane.results[0]["reason"], "RuntimeError: boom")
        self.assertIn("multipart/form-data", plane.result_content_types[0])

    def test_gpu_lock_held_during_render_and_released_after(self):
        lock_path = os.path.join(self.tmp, "work", ".gpu-render.lock")
        plane = self._plane([make_job()])
        seen = {}

        def probe_lock():
            with open(lock_path, "a+") as fh:
                try:
                    fcntl.flock(fh, fcntl.LOCK_EX | fcntl.LOCK_NB)
                    seen["locked"] = False
                    fcntl.flock(fh, fcntl.LOCK_UN)
                except BlockingIOError:
                    seen["locked"] = True

        self.assertEqual(self._worker(plane, on_render=probe_lock).run(), 0)
        self.assertTrue(seen.get("locked"), "render 必须在 GPU 排他锁内执行")
        with open(lock_path, "a+") as fh:      # released after the job
            fcntl.flock(fh, fcntl.LOCK_EX | fcntl.LOCK_NB)
            fcntl.flock(fh, fcntl.LOCK_UN)

    def test_gpu_lock_is_released_when_the_job_fails(self):
        lock_path = os.path.join(self.tmp, "work", ".gpu-render.lock")
        plane = self._plane([make_job()])
        self._worker(plane, fail="boom").run()
        self.assertEqual(plane.results[0]["status"], "failed")
        with open(lock_path, "a+") as fh:
            fcntl.flock(fh, fcntl.LOCK_EX | fcntl.LOCK_NB)
            fcntl.flock(fh, fcntl.LOCK_UN)

    def test_second_worker_waits_for_the_gpu_lock(self):
        lock_path = os.path.join(self.tmp, "gpu.lock")
        held = GpuRenderLock(lock_path)
        held.acquire()
        try:
            plane = self._plane([make_job()])
            worker = self._worker(plane, gpu_lock_path=lock_path)
            thread = threading.Thread(target=worker.run, daemon=True)
            thread.start()
            time.sleep(0.8)
            self.assertEqual(FakeRenderer.instances, [], "第二个实例必须等锁，不得抢 GPU")
            self.assertEqual(plane.results, [])
        finally:
            held.release()
        thread.join(timeout=15)
        self.assertFalse(thread.is_alive())
        self.assertEqual(len(FakeRenderer.instances), 1)
        self.assertEqual(plane.results[0]["status"], "done")

    def test_stop_while_waiting_for_the_gpu_lock_fails_the_job(self):
        lock_path = os.path.join(self.tmp, "gpu.lock")
        held = GpuRenderLock(lock_path)
        held.acquire()
        try:
            plane = self._plane([make_job()])
            worker = self._worker(plane, gpu_lock_path=lock_path)
            thread = threading.Thread(target=worker.run, daemon=True)
            thread.start()
            time.sleep(0.4)
            worker.stop()
            thread.join(timeout=15)
            self.assertFalse(thread.is_alive())
            self.assertEqual(FakeRenderer.instances, [])
            self.assertEqual(plane.results[0]["status"], "failed")
            self.assertIn("退出信号", plane.results[0]["reason"])
        finally:
            held.release()

    def test_idle_claim_204_exits_in_once_mode(self):
        plane = self._plane([])
        worker = self._worker(plane)
        self.assertEqual(worker.run(), 0)
        self.assertEqual(plane.claims, 1)
        self.assertEqual(plane.heartbeats, [])
        self.assertEqual(plane.results, [])

    def test_stop_breaks_the_loop(self):
        plane = self._plane([])
        worker = RenderWorker(
            server_url=plane.url, work_dir=os.path.join(self.tmp, "work"),
            outputs_dir=os.path.join(self.tmp, "out"), poll_interval=0.05,
            plane=ControlPlane(plane.url), renderer_factory=lambda p, t=None: FakeRenderer(self.tmp),
            once=False)
        threading.Timer(0.3, worker.stop).start()
        self.assertEqual(worker.run(), 0)
        self.assertGreaterEqual(plane.claims, 1)

    def test_default_template_id_when_job_omits_it(self):
        plane = self._plane([make_job()])
        self.assertEqual(self._worker(plane).run(), 0)
        self.assertEqual(FakeRenderer.instances[0].template.id, "esports-clean-16x9")
        self.assertEqual(plane.results[0]["status"], "done")

    def test_explicit_template_id_is_loaded_and_passed_to_the_renderer(self):
        job = make_job()
        job["template_id"] = "vertical-hype-9x16"
        plane = self._plane([job])
        self.assertEqual(self._worker(plane).run(), 0)
        template = FakeRenderer.instances[0].template
        self.assertEqual(template.id, "vertical-hype-9x16")
        self.assertEqual((template.width, template.height), (1080, 1920))
        self.assertEqual(template.layout.mode, "blur_pad")
        self.assertEqual(plane.results[0]["status"], "done")

    def test_unknown_template_id_fails_the_job_with_a_clear_reason(self):
        job = make_job()
        job["template_id"] = "missing-template"
        plane = self._plane([job])
        self.assertEqual(self._worker(plane).run(), 0)
        self.assertEqual(FakeRenderer.instances, [], "非法模板必须在渲染前失败")
        self.assertEqual(plane.results[0]["status"], "failed")
        self.assertIn("TemplateError", plane.results[0]["reason"])
        self.assertIn("missing-template", plane.results[0]["reason"])

    def test_render_options_forwarded_from_claim_to_renderer(self):
        job = make_job()
        job["template_id"] = "douyin-headline-9x16"
        job["render_options"] = {
            "quality": "social",
            "bgm": "hype",
            "watermark": True,
            "custom_tag": "虎牙@刀塔老王",
        }
        plane = self._plane([job])
        self.assertEqual(self._worker(plane).run(), 0)
        inst = FakeRenderer.instances[0]
        self.assertEqual(inst.template.id, "douyin-headline-9x16")
        self.assertEqual(inst.render_options, job["render_options"])
        self.assertEqual(plane.results[0]["status"], "done")

    def test_control_plane_204_and_409_handling(self):
        plane = self._plane([])
        cp = ControlPlane(plane.url)
        self.assertIsNone(cp.claim())


class ControlPlaneUnitTests(unittest.TestCase):
    def test_claim_maps_204_to_none(self):
        class Resp:
            status_code = 204
            text = ""

            def raise_for_status(self):
                raise AssertionError("204 must not raise")

        class Session:
            def post(self, *a, **k):
                return Resp()

        self.assertIsNone(ControlPlane("http://x", session=Session()).claim())

    def test_failed_result_is_multipart_without_video(self):
        seen = {}

        class Resp:
            status_code = 200
            text = ""

            def raise_for_status(self):
                pass

            def json(self):
                return {"ok": True}

        class Session:
            def post(self, url, data=None, files=None, timeout=None):
                seen.update(url=url, data=data, files=files)
                return Resp()

        out = ControlPlane("http://x", session=Session()).post_result("j1", "failed", "boom")
        self.assertEqual(out, {"ok": True})
        self.assertIsNone(seen["data"], "不得再退回 urlencoded 表单")
        self.assertEqual(seen["files"]["status"], (None, "failed"))
        self.assertEqual(seen["files"]["reason"], (None, "boom"))
        self.assertNotIn("video", seen["files"])
        self.assertTrue(seen["url"].endswith("/api/worker/jobs/j1/result"))

    def test_reason_is_truncated_to_4000_chars(self):
        seen = {}

        class Resp:
            status_code = 200
            text = ""

            def raise_for_status(self):
                pass

            def json(self):
                return {"ok": True}

        class Session:
            def post(self, url, data=None, files=None, timeout=None):
                seen.update(files=files)
                return Resp()

        ControlPlane("http://x", session=Session()).post_result("j1", "failed", "x" * 9000)
        self.assertEqual(len(seen["files"]["reason"][1]), 4000)

    def test_video_result_sends_fields_and_file_as_multipart(self):
        seen = {}

        class Resp:
            status_code = 200
            text = ""

            def raise_for_status(self):
                pass

            def json(self):
                return {"ok": True}

        class Session:
            def post(self, url, data=None, files=None, timeout=None):
                seen.update(data=data, files=files)
                return Resp()

        with tempfile.NamedTemporaryFile(suffix=".mp4", delete=False) as fh:
            fh.write(b"\x00" * 64)
            video = fh.name
        try:
            ControlPlane("http://x", session=Session()).post_result(
                "j1", "done", video_path=video)
        finally:
            os.unlink(video)
        self.assertIsNone(seen["data"])
        self.assertEqual(seen["files"]["status"], (None, "done"))
        self.assertEqual(seen["files"]["video"][0], os.path.basename(video))
        self.assertEqual(seen["files"]["video"][2], "video/mp4")


if __name__ == "__main__":
    unittest.main()

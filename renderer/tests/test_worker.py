"""Worker tests against a mock control plane (claim -> heartbeat -> result)."""
import fcntl
import json
import os
import shutil
import socket
import subprocess
import sys
import tempfile
import threading
import time
import unittest
import urllib.parse
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from unittest import mock

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))

import worker as worker_mod  # noqa: E402
from worker import (  # noqa: E402
    ControlPlane, GpuRenderLock, HeartbeatThread, RenderWorker,
    WorkerAuthError, extract_poster,
)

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
        elif b'name="poster"' in part:
            head, data = part.split(b"\r\n\r\n", 1)
            payload = data[:data.rfind(b"\r\n")]
            fields["poster_bytes"] = len(payload)
            fields["poster_name"] = head.split(b'filename="')[1].split(b'"')[0].decode()
            if b"Content-Type:" in head:
                fields["poster_content_type"] = (
                    head.split(b"Content-Type:", 1)[1].split(b"\r\n", 1)[0].decode().strip()
                )
        elif b'name="cover"' in part:
            head, data = part.split(b"\r\n\r\n", 1)
            payload = data[:data.rfind(b"\r\n")]
            fields["cover_bytes"] = len(payload)
            fields["cover_name"] = head.split(b'filename="')[1].split(b'"')[0].decode()
            if b"Content-Type:" in head:
                fields["cover_content_type"] = (
                    head.split(b"Content-Type:", 1)[1].split(b"\r\n", 1)[0].decode().strip()
                )
    return fields


class MockPlane:
    """Threaded HTTP control-plane stand-in with request recording."""

    def __init__(self, jobs=None, replay=DEM_BYTES,
                 expected_token=None,
                 claim_status=None,
                 heartbeat_status=None,
                 result_status=None):
        self.jobs = list(jobs or [])
        self.replay = replay
        self.expected_token = expected_token
        self.claim_status = claim_status
        self.heartbeat_status = heartbeat_status
        self.result_status = result_status
        self.claims = 0
        self.heartbeats = []
        self.results = []
        self.result_content_types = []
        self.replay_downloads = []
        self.recorded_headers = []
        self._lock = threading.Lock()
        outer = self

        class Handler(BaseHTTPRequestHandler):
            protocol_version = "HTTP/1.1"

            def log_message(self, *args):  # silence
                pass

            def _record_and_check_auth(self):
                auth = self.headers.get("Authorization")
                wid = self.headers.get("X-Worker-ID")
                with outer._lock:
                    outer.recorded_headers.append({
                        "method": self.command,
                        "path": self.path,
                        "authorization": auth,
                        "worker_id": wid,
                    })
                if outer.expected_token:
                    if auth != "Bearer %s" % outer.expected_token:
                        self._send(401, {"error": "worker 未授权"})
                        return False
                return True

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
                if not self._record_and_check_auth():
                    return
                path = self.path
                if path == "/api/worker/claim":
                    with outer._lock:
                        outer.claims += 1
                        forced = outer.claim_status
                        job = outer.jobs.pop(0) if (forced is None and outer.jobs) else None
                    if forced is not None:
                        return self._send(forced, {"error": "forced %d" % forced})
                    return self._send(200, job) if job else self._send(204)
                if path.endswith("/heartbeat"):
                    payload = json.loads(body.decode() or "{}")
                    with outer._lock:
                        outer.heartbeats.append(payload)
                        forced = outer.heartbeat_status
                    if forced is not None:
                        return self._send(forced, {"error": "forced %d" % forced})
                    return self._send(200, {"ok": True})
                if path.endswith("/result"):
                    ctype = self.headers.get("Content-Type", "")
                    with outer._lock:
                        outer.result_content_types.append(ctype)
                        forced = outer.result_status
                    if forced is not None:
                        return self._send(forced, {"error": "forced %d" % forced})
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
                if not self._record_and_check_auth():
                    return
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

    def _plane(self, jobs=None, **kwargs):
        plane = MockPlane(jobs, **kwargs)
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
        self.assertEqual(FakeRenderer.instances[0].template.id, "cinema-combat-16x9")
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
        job["template_id"] = "combat-rush-9x16"
        job["render_options"] = {
            "quality": "social",
            "bgm": "hype",
            "watermark": True,
            "custom_tag": "虎牙@刀塔老王",
        }
        plane = self._plane([job])
        self.assertEqual(self._worker(plane).run(), 0)
        inst = FakeRenderer.instances[0]
        self.assertEqual(inst.template.id, "combat-rush-9x16")
        self.assertEqual(inst.render_options, job["render_options"])
        self.assertEqual(plane.results[0]["status"], "done")

    def test_control_plane_204_and_409_handling(self):
        plane = self._plane([])
        cp = ControlPlane(plane.url)
        self.assertIsNone(cp.claim())

    def test_auth_headers_sent_on_all_worker_endpoints(self):
        secret = "super-secret-worker-token-9876"
        plane = self._plane([make_job()], expected_token=secret)
        env = {"WORKER_TOKEN": secret, "WORKER_ID": "gpu-node-42"}
        with mock.patch.dict(os.environ, env, clear=False):
            cp = ControlPlane(plane.url)
            worker = RenderWorker(
                server_url=plane.url,
                dota2_dir=os.path.join(self.tmp, "dota2"),
                work_dir=os.path.join(self.tmp, "work"),
                outputs_dir=os.path.join(self.tmp, "out"),
                poll_interval=0.1, heartbeat_interval=999,
                plane=cp,
                renderer_factory=lambda p, t=None: FakeRenderer(
                    os.path.join(self.tmp, "out"), progress=p, template=t),
                once=True,
            )
            os.makedirs(os.path.join(self.tmp, "out"), exist_ok=True)
            os.makedirs(os.path.join(self.tmp, "work"), exist_ok=True)
            with self.assertLogs("worker", level="INFO") as cm:
                self.assertEqual(worker.run(), 0)
        self.assertEqual(plane.results[0]["status"], "done")
        seen_paths = [h["path"] for h in plane.recorded_headers]
        self.assertIn("/api/worker/claim", seen_paths)
        self.assertTrue(any(p.endswith("/replay") for p in seen_paths))
        self.assertTrue(any(p.endswith("/heartbeat") for p in seen_paths))
        self.assertTrue(any(p.endswith("/result") for p in seen_paths))
        for rec in plane.recorded_headers:
            self.assertEqual(rec["authorization"], "Bearer " + secret)
            self.assertEqual(rec["worker_id"], "gpu-node-42")
        for msg in cm.output:
            self.assertNotIn(secret, msg, "WORKER_TOKEN 不得写入任何日志")

    def test_claim_401_does_not_crash_and_triggers_extended_backoff(self):
        secret = "wrong-token-value-1234"
        plane = self._plane([make_job()], expected_token="expected-real-token")
        cp = ControlPlane(plane.url, worker_token=secret, worker_id="w-401")
        worker = RenderWorker(
            server_url=plane.url,
            work_dir=os.path.join(self.tmp, "work"),
            outputs_dir=os.path.join(self.tmp, "out"),
            poll_interval=0.05,
            plane=cp,
            renderer_factory=lambda p, t=None: FakeRenderer(self.tmp),
            once=False,
        )
        # Verify the exact backoff formula in _claim(): max(poll_interval * 4, 30.0)
        waits = []
        with mock.patch.object(worker._stop, "wait", side_effect=lambda t: waits.append(t) or False):
            with self.assertLogs("worker", level="ERROR") as cm:
                self.assertIsNone(worker._claim())
        self.assertEqual(waits, [30.0])
        self.assertTrue(any("401" in m for m in cm.output))
        for m in cm.output:
            self.assertNotIn(secret, m)

        worker_slow = RenderWorker(
            server_url=plane.url,
            work_dir=os.path.join(self.tmp, "work"),
            outputs_dir=os.path.join(self.tmp, "out"),
            poll_interval=10.0,
            plane=cp,
            renderer_factory=lambda p, t=None: FakeRenderer(self.tmp),
            once=False,
        )
        waits_slow = []
        with mock.patch.object(worker_slow._stop, "wait",
                               side_effect=lambda t: waits_slow.append(t) or False):
            with self.assertLogs("worker", level="ERROR"):
                self.assertIsNone(worker_slow._claim())
        self.assertEqual(waits_slow, [40.0])

        # End-to-end loop: with poll_interval=0.05, extended 30s backoff prevents rapid retry spam.
        plane_loop = self._plane([make_job()], claim_status=401)
        worker_loop = RenderWorker(
            server_url=plane_loop.url,
            work_dir=os.path.join(self.tmp, "work"),
            outputs_dir=os.path.join(self.tmp, "out"),
            poll_interval=0.05,
            plane=ControlPlane(plane_loop.url, worker_token=secret, worker_id="w-401"),
            renderer_factory=lambda p, t=None: FakeRenderer(self.tmp),
            once=False,
        )
        threading.Timer(0.25, worker_loop.stop).start()
        with self.assertLogs("worker", level="ERROR"):
            self.assertEqual(worker_loop.run(), 0)
        self.assertEqual(plane_loop.claims, 1, "401 长退避期间不得高频重试刷屏")

    def test_heartbeat_409_stops_heartbeat_thread(self):
        plane = self._plane([], heartbeat_status=409)
        cp = ControlPlane(plane.url, worker_token="", worker_id="w-stale")
        beat = HeartbeatThread(cp, "job-stale", interval=0.05, min_interval=0.01)
        with self.assertLogs("worker", level="WARNING") as cm:
            beat.start()
            beat.join(timeout=3.0)
        self.assertFalse(beat.is_alive(), "收到 409 后心跳线程应立即停止")
        self.assertTrue(beat.stopped)
        self.assertEqual(len(plane.heartbeats), 1, "停止后不得继续发送心跳")
        self.assertTrue(any("409" in m for m in cm.output))

    def test_extract_poster_failure_does_not_fail_main_job(self):
        plane = self._plane([make_job()])
        with mock.patch.object(worker_mod.subprocess, "run",
                               side_effect=subprocess.CalledProcessError(1, ["ffmpeg"])):
            with self.assertLogs("worker", level="WARNING") as cm:
                self.assertEqual(self._worker(plane).run(), 0)
        self.assertEqual(len(plane.results), 1)
        self.assertEqual(plane.results[0]["status"], "done")
        self.assertEqual(plane.results[0]["video_bytes"], 4108)
        self.assertNotIn("poster_bytes", plane.results[0])
        self.assertTrue(any("提取封面帧失败" in m for m in cm.output))

    def test_extract_poster_success_attaches_poster_to_result(self):
        plane = self._plane([make_job()])
        fake_jpg = b"\xff\xd8\xff\xe0" + b"J" * 128 + b"\xff\xd9"

        def fake_extract(video_path, dest_path, at_sec=None, *, template=None):
            with open(dest_path, "wb") as fh:
                fh.write(fake_jpg)
            return dest_path

        with mock.patch.object(worker_mod, "extract_poster", side_effect=fake_extract):
            self.assertEqual(self._worker(plane).run(), 0)
        self.assertEqual(len(plane.results), 1)
        self.assertEqual(plane.results[0]["status"], "done")
        self.assertEqual(plane.results[0]["video_bytes"], 4108)
        self.assertEqual(plane.results[0]["poster_bytes"], len(fake_jpg))
        self.assertEqual(plane.results[0]["poster_name"], "abc123.jpg")
        self.assertEqual(plane.results[0]["poster_content_type"], "image/jpeg")

    def test_worker_passes_recommended_poster_sec_to_extract_poster(self):
        plane = self._plane([make_job()])
        fake_jpg = b"\xff\xd8\xff\xe0" + b"S" * 64 + b"\xff\xd9"
        captured = {}

        def fake_extract(video_path, dest_path, at_sec=None, *, template=None):
            captured["at_sec"] = at_sec
            with open(dest_path, "wb") as fh:
                fh.write(fake_jpg)
            return dest_path

        def set_poster():
            FakeRenderer.instances[-1].recommended_poster_sec = 7.42

        with mock.patch.object(worker_mod, "extract_poster", side_effect=fake_extract):
            self.assertEqual(self._worker(plane, on_render=set_poster).run(), 0)
        self.assertAlmostEqual(captured.get("at_sec"), 7.42, places=3)

    def test_generate_cover_failure_does_not_fail_main_job(self):
        plane = self._plane([make_job()])
        fake_jpg = b"\xff\xd8\xff\xe0" + b"P" * 64 + b"\xff\xd9"

        def fake_extract(video_path, dest_path, at_sec=None, *, template=None):
            with open(dest_path, "wb") as fh:
                fh.write(fake_jpg)
            return dest_path

        with mock.patch.object(worker_mod, "extract_poster", side_effect=fake_extract), \
                mock.patch.object(worker_mod.cover, "generate_cover",
                                  side_effect=RuntimeError("pillow boom")):
            with self.assertLogs("worker", level="WARNING") as cm:
                self.assertEqual(self._worker(plane).run(), 0)
        self.assertEqual(len(plane.results), 1)
        self.assertEqual(plane.results[0]["status"], "done")
        self.assertEqual(plane.results[0]["video_bytes"], 4108)
        self.assertEqual(plane.results[0]["poster_bytes"], len(fake_jpg))
        self.assertNotIn("cover_bytes", plane.results[0])
        self.assertTrue(any("生成电竞封面失败" in m for m in cm.output))

    def test_generate_cover_success_attaches_cover_to_result(self):
        plane = self._plane([make_job()])
        fake_poster = b"\xff\xd8\xff\xe0" + b"P" * 64 + b"\xff\xd9"
        fake_cover = b"\xff\xd8\xff\xe0" + b"C" * 192 + b"\xff\xd9"

        def fake_extract(video_path, dest_path, at_sec=None, *, template=None):
            with open(dest_path, "wb") as fh:
                fh.write(fake_poster)
            return dest_path

        def fake_cover_gen(highlights, template, dest_path, *,
                           render_options=None, templates_dir=None, poster_path=None):
            self.assertEqual(poster_path.endswith("abc123.jpg"), True)
            with open(dest_path, "wb") as fh:
                fh.write(fake_cover)
            return dest_path

        with mock.patch.object(worker_mod, "extract_poster", side_effect=fake_extract), \
                mock.patch.object(worker_mod.cover, "generate_cover", side_effect=fake_cover_gen):
            self.assertEqual(self._worker(plane).run(), 0)
        self.assertEqual(len(plane.results), 1)
        self.assertEqual(plane.results[0]["status"], "done")
        self.assertEqual(plane.results[0]["video_bytes"], 4108)
        self.assertEqual(plane.results[0]["poster_bytes"], len(fake_poster))
        self.assertEqual(plane.results[0]["cover_bytes"], len(fake_cover))
        self.assertEqual(plane.results[0]["cover_name"], "abc123-cover.jpg")
        self.assertEqual(plane.results[0]["cover_content_type"], "image/jpeg")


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

    def test_control_plane_default_and_env_headers(self):
        with mock.patch.dict(os.environ, {}, clear=False):
            os.environ.pop("WORKER_TOKEN", None)
            os.environ.pop("WORKER_ID", None)
            cp = ControlPlane("http://127.0.0.1:8080")
            self.assertNotIn("Authorization", cp.session.headers)
            self.assertEqual(cp.session.headers.get("X-Worker-ID"), socket.gethostname())

        with mock.patch.dict(os.environ, {"WORKER_TOKEN": "tok-abc", "WORKER_ID": "gpu-1"},
                             clear=False):
            cp = ControlPlane("http://127.0.0.1:8080")
            self.assertEqual(cp.session.headers.get("Authorization"), "Bearer tok-abc")
            self.assertEqual(cp.session.headers.get("X-Worker-ID"), "gpu-1")

    def test_heartbeat_and_post_result_401_and_409(self):
        class Resp:
            def __init__(self, code):
                self.status_code = code
                self.text = "err %d" % code

            def raise_for_status(self):
                raise AssertionError("401/409 must be handled without raise_for_status")

        class Session:
            def __init__(self, code):
                self.code = code
                self.headers = {}

            def post(self, *a, **k):
                return Resp(self.code)

        secret = "never-log-me-999"
        cp_401 = ControlPlane("http://x", session=Session(401), worker_token=secret,
                              worker_id="w1")
        with self.assertLogs("worker", level="ERROR") as cm:
            with self.assertRaises(WorkerAuthError):
                cp_401.claim()
            self.assertIsNone(cp_401.heartbeat("j1", "recording", 50))
            res = cp_401.post_result("j1", "done")
            self.assertEqual(res, {"ok": False, "status": 401})
        self.assertGreaterEqual(len(cm.output), 3)
        for line in cm.output:
            self.assertIn("401", line)
            self.assertNotIn(secret, line)

        cp_409 = ControlPlane("http://x", session=Session(409), worker_token="", worker_id="w1")
        with self.assertLogs("worker", level="WARNING"):
            self.assertIs(cp_409.heartbeat("j1", "recording", 50), False)
            self.assertEqual(cp_409.post_result("j1", "done"), {"ok": False, "status": 409})

    def test_post_result_with_poster_attaches_both_and_closes_handles(self):
        seen = {}
        captured_handles = []

        class Resp:
            status_code = 200
            text = ""

            def raise_for_status(self):
                pass

            def json(self):
                return {"ok": True}

        class Session:
            def __init__(self, boom=False):
                self.boom = boom
                self.headers = {}

            def post(self, url, data=None, files=None, timeout=None):
                seen.clear()
                seen.update(data=data, files=files)
                captured_handles.clear()
                for key in ("video", "poster"):
                    if key in files:
                        fh = files[key][1]
                        assert not fh.closed, "%s handle must be open during post" % key
                        captured_handles.append(fh)
                if self.boom:
                    raise RuntimeError("network drop")
                return Resp()

        with tempfile.NamedTemporaryFile(suffix=".mp4", delete=False) as vfh:
            vfh.write(b"\x00" * 64)
            video = vfh.name
        with tempfile.NamedTemporaryFile(suffix=".jpg", delete=False) as pfh:
            pfh.write(b"\xff\xd8\xff\xd9")
            poster = pfh.name
        with tempfile.NamedTemporaryFile(suffix=".jpg", delete=False) as efh:
            empty_poster = efh.name
        try:
            out = ControlPlane("http://x", session=Session()).post_result(
                "j1", "done", video_path=video, poster_path=poster)
            self.assertEqual(out, {"ok": True})
            self.assertEqual(seen["files"]["video"][0], os.path.basename(video))
            self.assertEqual(seen["files"]["video"][2], "video/mp4")
            self.assertEqual(seen["files"]["poster"][0], os.path.basename(poster))
            self.assertEqual(seen["files"]["poster"][2], "image/jpeg")
            self.assertEqual(len(captured_handles), 2)
            self.assertTrue(all(fh.closed for fh in captured_handles),
                            "video 与 poster 文件句柄必须在 finally 中关闭")

            # Even when session.post raises, both handles must still be closed.
            with self.assertRaises(RuntimeError):
                ControlPlane("http://x", session=Session(boom=True)).post_result(
                    "j1", "done", video_path=video, poster_path=poster)
            self.assertEqual(len(captured_handles), 2)
            self.assertTrue(all(fh.closed for fh in captured_handles))

            # Empty poster file is ignored gracefully.
            ControlPlane("http://x", session=Session()).post_result(
                "j1", "done", video_path=video, poster_path=empty_poster)
            self.assertNotIn("poster", seen["files"])
        finally:
            for p in (video, poster, empty_poster):
                if os.path.exists(p):
                    os.unlink(p)

    def test_post_result_with_cover_attaches_all_and_closes_handles(self):
        seen = {}
        captured_handles = []

        class Resp:
            status_code = 200
            text = ""

            def raise_for_status(self):
                pass

            def json(self):
                return {"ok": True}

        class Session:
            def __init__(self, boom=False):
                self.boom = boom
                self.headers = {}

            def post(self, url, data=None, files=None, timeout=None):
                seen.clear()
                seen.update(data=data, files=files)
                captured_handles.clear()
                for key in ("video", "poster", "cover"):
                    if key in files:
                        fh = files[key][1]
                        assert not fh.closed, "%s handle must be open during post" % key
                        captured_handles.append(fh)
                if self.boom:
                    raise RuntimeError("network drop")
                return Resp()

        with tempfile.NamedTemporaryFile(suffix=".mp4", delete=False) as vfh:
            vfh.write(b"\x00" * 64)
            video = vfh.name
        with tempfile.NamedTemporaryFile(suffix=".jpg", delete=False) as pfh:
            pfh.write(b"\xff\xd8\xff\xd9")
            poster = pfh.name
        with tempfile.NamedTemporaryFile(suffix="-cover.jpg", delete=False) as cfh:
            cfh.write(b"\xff\xd8\xff\xe0" + b"C" * 32 + b"\xff\xd9")
            cover_path = cfh.name
        with tempfile.NamedTemporaryFile(suffix="-empty.jpg", delete=False) as efh:
            empty_cover = efh.name
        try:
            out = ControlPlane("http://x", session=Session()).post_result(
                "j1", "done", video_path=video, poster_path=poster, cover_path=cover_path)
            self.assertEqual(out, {"ok": True})
            self.assertEqual(seen["files"]["cover"][0], os.path.basename(cover_path))
            self.assertEqual(seen["files"]["cover"][2], "image/jpeg")
            self.assertEqual(len(captured_handles), 3)
            self.assertTrue(all(fh.closed for fh in captured_handles),
                            "video/poster/cover 全部文件句柄必须在 finally 中关闭")

            with self.assertRaises(RuntimeError):
                ControlPlane("http://x", session=Session(boom=True)).post_result(
                    "j1", "done", video_path=video, poster_path=poster, cover_path=cover_path)
            self.assertEqual(len(captured_handles), 3)
            self.assertTrue(all(fh.closed for fh in captured_handles))

            # Empty or missing cover file is ignored gracefully.
            ControlPlane("http://x", session=Session()).post_result(
                "j1", "done", video_path=video, cover_path=empty_cover)
            self.assertNotIn("cover", seen["files"])
            ControlPlane("http://x", session=Session()).post_result(
                "j1", "done", video_path=video, cover_path="/nonexistent/cover.jpg")
            self.assertNotIn("cover", seen["files"])
        finally:
            for p in (video, poster, cover_path, empty_cover):
                if os.path.exists(p):
                    os.unlink(p)

    def test_extract_poster_ffmpeg_args_and_fallback(self):
        tmp = tempfile.mkdtemp(prefix="poster-unit-")
        try:
            video = os.path.join(tmp, "out.mp4")
            dest = os.path.join(tmp, "sub", "out.jpg")
            with open(video, "wb") as fh:
                fh.write(b"fake-mp4")

            recorded_cmd = []

            def fake_run(cmd, **kwargs):
                recorded_cmd.extend(cmd)
                with open(cmd[-1], "wb") as out_fh:
                    out_fh.write(b"\xff\xd8\xff\xd9")
                return subprocess.CompletedProcess(cmd, 0)

            with mock.patch.object(worker_mod.subprocess, "run", side_effect=fake_run):
                got = extract_poster(video, dest, at_sec=4.25)
            self.assertEqual(got, dest)
            self.assertEqual(
                recorded_cmd,
                [
                    "ffmpeg", "-hide_banner", "-loglevel", "error", "-y",
                    "-ss", "4.25", "-i", video,
                    "-frames:v", "1", "-q:v", "3", dest,
                ],
            )

            # Default timestamp formulas: editing mode vs intro mode vs probe failure.
            class DummyIntro:
                enabled = True
                duration_sec = 2.5

            class DummyEditing:
                def __init__(self, mode):
                    self.mode = mode

            class DummyTpl:
                def __init__(self, mode):
                    self.intro = DummyIntro()
                    self.editing = DummyEditing(mode)

            with mock.patch.object(worker_mod.compositor, "probe_duration", return_value=30.0):
                self.assertAlmostEqual(
                    worker_mod._default_poster_time(video, DummyTpl("combat_fast")), 9.5)
                self.assertAlmostEqual(
                    worker_mod._default_poster_time(video, DummyTpl("none")), 5.5)
            with mock.patch.object(worker_mod.compositor, "probe_duration", return_value=10.0):
                self.assertAlmostEqual(
                    worker_mod._default_poster_time(video, DummyTpl("combat_fast")), 3.5)
                self.assertAlmostEqual(
                    worker_mod._default_poster_time(video, DummyTpl("none")), 5.0)
            with mock.patch.object(worker_mod.compositor, "probe_duration",
                                   side_effect=FileNotFoundError("ffprobe")):
                self.assertAlmostEqual(
                    worker_mod._default_poster_time(video, DummyTpl("none")), 0.5)

            # Missing ffmpeg binary returns None without raising.
            dest2 = os.path.join(tmp, "out2.jpg")
            with mock.patch.object(worker_mod.subprocess, "run",
                                   side_effect=FileNotFoundError("ffmpeg")):
                with self.assertLogs("worker", level="WARNING"):
                    self.assertIsNone(extract_poster(video, dest2, at_sec=1.0))
        finally:
            shutil.rmtree(tmp, ignore_errors=True)


class WorkerOptimizationTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.mkdtemp(prefix="worker-opt-test-")
        self.planes = []

    def tearDown(self):
        for p in self.planes:
            p.close()
        shutil.rmtree(self.tmp, ignore_errors=True)

    def test_heartbeat_409_aborts_active_renderer_without_reporting_failure(self):
        job = make_job("cancel-409")
        job["template_id"] = "cinema-combat-16x9"
        plane = MockPlane([job], heartbeat_status=200)
        self.planes.append(plane)

        stopped = threading.Event()

        class BlockingRenderer:
            master_reused = False

            def __init__(self, progress, template):
                self.progress = progress

            def render(self, highlights, dem_path, job_id, render_options=None):
                plane.heartbeat_status = 409
                self.progress("recording_clip", 30, "录制中")
                stopped.wait(timeout=3.0)
                raise RuntimeError("aborted by stop()")

            def stop(self):
                stopped.set()

            def close(self):
                pass

        w = RenderWorker(
            server_url=plane.url,
            work_dir=os.path.join(self.tmp, "work"),
            outputs_dir=os.path.join(self.tmp, "out"),
            poll_interval=0.05,
            heartbeat_interval=0.05,
            renderer_factory=lambda p, t: BlockingRenderer(p, t),
            once=True,
        )
        os.makedirs(w.work_dir, exist_ok=True)
        os.makedirs(w.outputs_dir, exist_ok=True)
        self.assertEqual(w.run(), 0)
        self.assertTrue(stopped.is_set(), "收到心跳 409 必须立即调用 renderer.stop() 中止渲染")
        self.assertEqual(plane.results, [], "被控制面 409 取消的任务不得再上报 failed/done")

    def test_master_reused_propagated_in_heartbeat_and_result(self):
        job = make_job("reuse-meta")
        job["template_id"] = "cinema-combat-16x9"
        plane = MockPlane([job])
        self.planes.append(plane)

        class ReuseRenderer:
            def __init__(self, outputs_dir, progress, template):
                self.outputs_dir = outputs_dir
                self.progress = progress
                self.master_reused = False

            def render(self, highlights, dem_path, job_id, render_options=None):
                self.master_reused = True
                self.progress("compositing", 90, "复用母带合成中")
                out = os.path.join(self.outputs_dir, job_id + ".mp4")
                with open(out, "wb") as fh:
                    fh.write(b"\x00\x00\x00\x18ftypmp42" + b"0" * 1024)
                return out

            def stop(self):
                pass

            def close(self):
                pass

        out_dir = os.path.join(self.tmp, "out")
        w = RenderWorker(
            server_url=plane.url,
            work_dir=os.path.join(self.tmp, "work"),
            outputs_dir=out_dir,
            poll_interval=0.05,
            heartbeat_interval=30.0,
            renderer_factory=lambda p, t: ReuseRenderer(out_dir, p, t),
            once=True,
        )
        os.makedirs(w.work_dir, exist_ok=True)
        os.makedirs(out_dir, exist_ok=True)
        with mock.patch.object(worker_mod, "extract_poster", return_value=None):
            with mock.patch.object(worker_mod.cover, "generate_cover", return_value=None):
                self.assertEqual(w.run(), 0)
        self.assertTrue(any(h.get("master_reused") is True for h in plane.heartbeats))
        self.assertEqual(len(plane.results), 1)
        self.assertEqual(plane.results[0]["status"], "done")

    def test_format_user_error_hides_raw_broken_pipe_and_uses_render_error_message(self):
        self.assertEqual(
            worker_mod.format_user_error(BrokenPipeError(32, "Broken pipe")),
            "渲染服务内部通信中断，请稍后重试",
        )
        self.assertEqual(
            worker_mod.format_user_error(
                worker_mod.recorder.RenderError("回放控制通道连接中断，请重试", detail="errno=32")
            ),
            "回放控制通道连接中断，请重试",
        )
        self.assertEqual(
            worker_mod.format_user_error(worker_mod.vconsole.VConsoleError("socket closed")),
            "回放控制通道连接异常，请重试本任务",
        )

    def test_worker_reports_friendly_message_for_broken_pipe_failure(self):
        job = make_job("pipe-err")
        job["template_id"] = "cinema-combat-16x9"
        plane = MockPlane([job])
        self.planes.append(plane)

        class PipeFailRenderer:
            def render(self, highlights, dem_path, job_id, render_options=None):
                raise BrokenPipeError(32, "Broken pipe")

            def stop(self):
                pass

            def close(self):
                pass

        w = RenderWorker(
            server_url=plane.url,
            work_dir=os.path.join(self.tmp, "work"),
            outputs_dir=os.path.join(self.tmp, "out"),
            poll_interval=0.05,
            heartbeat_interval=30.0,
            renderer_factory=lambda p, t: PipeFailRenderer(),
            once=True,
        )
        os.makedirs(w.work_dir, exist_ok=True)
        os.makedirs(w.outputs_dir, exist_ok=True)
        self.assertEqual(w.run(), 0)
        self.assertEqual(len(plane.results), 1)
        self.assertEqual(plane.results[0]["status"], "failed")
        self.assertNotIn("BrokenPipeError", plane.results[0]["reason"])
        self.assertIn("内部通信中断", plane.results[0]["reason"])


if __name__ == "__main__":
    unittest.main()

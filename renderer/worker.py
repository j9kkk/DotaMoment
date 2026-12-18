"""Render worker: claim jobs from the DotaMoment control plane and render them.

Contract (see the P0 card / internal/jobs/api.go):

    POST /api/worker/claim                      -> 204 (idle) | 200 job JSON
    GET  /api/worker/jobs/{id}/replay           -> streamed .dem (Range aware)
    POST /api/worker/jobs/{id}/heartbeat        -> {"stage","progress","message"} -> 200
    POST /api/worker/jobs/{id}/result           -> multipart: status/reason/video -> 200

Environment:

    SERVER_URL          control plane base URL (default http://127.0.0.1:8080)
    DOTA2_DIR           Dota 2 client root inside the container (default /data/dota2)
    WORK_DIR            scratch dir for downloads/clips (default /data/work)
    OUTPUTS_DIR         where finished MP4s are written (default /data/outputs)
    CLIPS_DIR           persistent clean master tapes (default /data/clips)
    TEMPLATES_DIR       declarative template packages (default /templates)
    HUD_MODE            clean | raw | cinematic (default clean)
    FORCE_RERECORD      "1" = ignore a cached master tape and record again
    GPU_LOCK_PATH       single-host GPU/VConsole lock (default /data/work/.gpu-render.lock)
    POLL_INTERVAL_SEC   idle poll period (default 5)
    HEARTBEAT_INTERVAL_SEC  periodic heartbeat while a stage is running (default 30)
    WORKER_ONCE         "1" = process at most one job then exit (used by probes/tests)
"""

from __future__ import annotations

import fcntl
import logging
import os
import shutil
import signal
import sys
import tempfile
import threading
import time
import urllib.parse
from typing import Dict, Optional

import requests

import recorder
import templates

log = logging.getLogger("worker")


class WorkerStopped(RuntimeError):
    """Raised when a signal asks the worker to stop mid-job."""


class GpuRenderLock:
    """Exclusive cross-process lock so one host renders one job at a time.

    Two workers on the same machine would fight over /dev/dri and the single
    VConsole2 port (29000) of the Dota 2 client, so ``RenderWorker.process``
    takes this ``flock`` for the whole render and drops it in ``finally``.
    """

    def __init__(self, path: str, poll: float = 0.5) -> None:
        self.path = path
        self.poll = poll
        self._fh = None
        self.waited = False

    def acquire(self, stop: Optional[threading.Event] = None) -> "GpuRenderLock":
        directory = os.path.dirname(self.path) or "."
        os.makedirs(directory, exist_ok=True)
        fh = open(self.path, "a+")
        try:
            try:
                fcntl.flock(fh, fcntl.LOCK_EX | fcntl.LOCK_NB)
            except BlockingIOError:
                self.waited = True
                log.info("GPU 渲染锁 %s 被占用，等待其它任务结束", self.path)
                logged = time.monotonic()
                while True:
                    if stop is not None and stop.is_set():
                        raise WorkerStopped("等待 GPU 渲染锁时收到退出信号")
                    try:
                        fcntl.flock(fh, fcntl.LOCK_EX | fcntl.LOCK_NB)
                        break
                    except BlockingIOError:
                        if time.monotonic() - logged > 30:
                            log.info("仍在等待 GPU 渲染锁 %s ...", self.path)
                            logged = time.monotonic()
                        time.sleep(self.poll)
        except BaseException:
            fh.close()
            raise
        self._fh = fh
        return self

    def release(self) -> None:
        fh, self._fh = self._fh, None
        if fh is None:
            return
        try:
            fcntl.flock(fh, fcntl.LOCK_UN)
        finally:
            fh.close()

    def __enter__(self) -> "GpuRenderLock":
        return self.acquire()

    def __exit__(self, *exc_info) -> None:
        self.release()


class ControlPlane:
    """Thin HTTP client for the control plane (injectable session for tests)."""

    def __init__(self, base_url: str, session: Optional[requests.Session] = None,
                 timeout: float = 30.0) -> None:
        self.base_url = base_url.rstrip("/")
        self.session = session or requests.Session()
        self.timeout = timeout
        # A container-wide HTTP_PROXY must not be applied to the control plane on
        # loopback (the renderer image exports the host proxy for Steam/CDN).
        host = urllib.parse.urlparse(self.base_url).hostname
        if host in ("127.0.0.1", "localhost", "::1"):
            self.session.trust_env = False

    def _url(self, path: str) -> str:
        if path.startswith("http://") or path.startswith("https://"):
            return path
        return self.base_url + (path if path.startswith("/") else "/" + path)

    def claim(self) -> Optional[Dict]:
        resp = self.session.post(self._url("/api/worker/claim"), timeout=self.timeout)
        if resp.status_code == 204:
            return None
        resp.raise_for_status()
        return resp.json()

    def heartbeat(self, job_id: str, stage: str, progress: int, message: str = "") -> None:
        resp = self.session.post(
            self._url("/api/worker/jobs/%s/heartbeat" % job_id),
            json={"stage": stage, "progress": int(progress), "message": message},
            timeout=self.timeout)
        if resp.status_code == 409:
            # Job already finished (done/failed): the render result is moot, but
            # it must not crash the worker loop.
            log.warning("heartbeat 409 for job %s: %s", job_id, resp.text[:200])
            return
        resp.raise_for_status()

    def download_replay(self, job_id: str, url: str, dest: str) -> str:
        os.makedirs(os.path.dirname(dest), exist_ok=True)
        with self.session.get(self._url(url), stream=True, timeout=600) as resp:
            resp.raise_for_status()
            tmp = dest + ".part"
            with open(tmp, "wb") as fh:
                for chunk in resp.iter_content(chunk_size=1 << 20):
                    if chunk:
                        fh.write(chunk)
            os.replace(tmp, dest)
        return dest

    def post_result(self, job_id: str, status: str, reason: str = "",
                    video_path: Optional[str] = None) -> Dict:
        """Report a job result. Always multipart/form-data.

        The control plane reads the body with ``r.MultipartReader()`` (it streams
        the video straight to disk), so a urlencoded body — what ``requests``
        sends when there are no files — is rejected with 400. ``status`` and
        ``reason`` therefore travel as (filename-less) multipart fields even
        when there is no video.
        """
        files = {"status": (None, status)}
        if reason:
            files["reason"] = (None, reason[:4000])
        fh = None
        if video_path:
            fh = open(video_path, "rb")
            files["video"] = (os.path.basename(video_path), fh, "video/mp4")
        try:
            resp = self.session.post(
                self._url("/api/worker/jobs/%s/result" % job_id),
                files=files, timeout=3600)
        finally:
            if fh is not None:
                fh.close()
        if resp.status_code == 409:
            log.warning("result 409 for job %s: %s", job_id, resp.text[:200])
            return {"ok": False, "status": 409}
        resp.raise_for_status()
        try:
            return resp.json()
        except ValueError:
            return {"ok": True}


class HeartbeatThread(threading.Thread):
    """Repeats the last stage/progress so long clips keep the job fresh."""

    def __init__(self, plane: ControlPlane, job_id: str, interval: float) -> None:
        super().__init__(name="heartbeat", daemon=True)
        self.plane = plane
        self.job_id = job_id
        self.interval = max(5.0, interval)
        self._stage = "claimed"
        self._progress = 0
        self._message = ""
        self._lock = threading.Lock()
        self._stop = threading.Event()

    def update(self, stage: str, progress: int, message: str = "") -> None:
        with self._lock:
            self._stage, self._progress, self._message = stage, int(progress), message

    def stop(self) -> None:
        self._stop.set()

    def run(self) -> None:
        while not self._stop.wait(self.interval):
            with self._lock:
                stage, progress, message = self._stage, self._progress, self._message
            try:
                self.plane.heartbeat(self.job_id, stage, progress, message)
            except Exception as exc:  # noqa: BLE001 - heartbeat must never kill the job
                log.warning("heartbeat failed: %s", exc)


class RenderWorker:
    def __init__(self, *, server_url: str, dota2_dir: str = "/data/dota2",
                 work_dir: str = "/data/work", outputs_dir: str = "/data/outputs",
                 poll_interval: float = 5.0, heartbeat_interval: float = 30.0,
                 plane: Optional[ControlPlane] = None,
                 renderer_factory=None, once: bool = False,
                 clips_dir: Optional[str] = None, hud_mode: Optional[str] = None,
                 force_rerecord: Optional[bool] = None,
                 gpu_lock_path: Optional[str] = None,
                 templates_dir: Optional[str] = None) -> None:
        self.plane = plane or ControlPlane(server_url)
        self.dota2_dir = dota2_dir
        self.work_dir = work_dir
        self.outputs_dir = outputs_dir
        self.poll_interval = poll_interval
        self.heartbeat_interval = heartbeat_interval
        self.once = once
        self.renderer_factory = renderer_factory or self._default_renderer
        self.clips_dir = clips_dir or os.environ.get("CLIPS_DIR", "/data/clips")
        self.templates_dir = (templates_dir or os.environ.get("TEMPLATES_DIR")
                              or templates.default_templates_dir())
        self.hud_mode = hud_mode or os.environ.get("HUD_MODE", recorder.HUD_MODE_CLEAN)
        if force_rerecord is None:
            force_rerecord = os.environ.get("FORCE_RERECORD", "0") == "1"
        self.force_rerecord = bool(force_rerecord)
        self.gpu_lock_path = gpu_lock_path or os.environ.get(
            "GPU_LOCK_PATH", os.path.join(self.work_dir, ".gpu-render.lock"))
        self._stop = threading.Event()
        self._renderer: Optional[recorder.ReplayRenderer] = None
        self.jobs_done = 0

    # -- construction ------------------------------------------------------- #
    def _default_renderer(self, progress, template: templates.Template) -> recorder.ReplayRenderer:
        return recorder.ReplayRenderer(
            dota2_dir=self.dota2_dir, outputs_dir=self.outputs_dir,
            work_dir=tempfile.mkdtemp(prefix="render-", dir=self.work_dir),
            size=os.environ.get("RENDERER_SIZE", "1920x1080"),
            fps=int(os.environ.get("RENDERER_FPS", "60")),
            bitrate=os.environ.get("RENDERER_BITRATE", "12M"),
            backend=os.environ.get("RENDERER_BACKEND", "wayland"),
            vconsole_port=int(os.environ.get("VCONSOLE_PORT", "29000")),
            clips_dir=self.clips_dir, hud_mode=self.hud_mode,
            force_rerecord=self.force_rerecord, template=template,
            progress=progress)

    # -- lifecycle ---------------------------------------------------------- #
    def stop(self) -> None:
        self._stop.set()
        if self._renderer is not None:
            self._renderer.stop()

    @property
    def stopped(self) -> bool:
        return self._stop.is_set()

    def run(self) -> int:
        log.info("worker polling %s (dota2=%s work=%s)", self.plane.base_url,
                 self.dota2_dir, self.work_dir)
        while not self._stop.is_set():
            job = self._claim()
            if not job:
                if self.once:
                    log.info("no job available (once mode), exiting")
                    return 0
                self._stop.wait(self.poll_interval)
                continue
            self.process(job)
            self.jobs_done += 1
            if self.once:
                return 0
        return 0

    def _claim(self) -> Optional[Dict]:
        try:
            return self.plane.claim()
        except requests.RequestException as exc:
            log.warning("claim failed: %s", exc)
            self._stop.wait(max(self.poll_interval, 2.0))
            return None

    # -- one job ------------------------------------------------------------ #
    def process(self, job: Dict) -> None:
        job_id = str(job.get("job_id") or "")
        if not job_id:
            log.error("claim returned a job without job_id: %r", job)
            return
        template_id = str(job.get("template_id") or templates.DEFAULT_TEMPLATE_ID)
        raw_opts = job.get("render_options")
        render_options = dict(raw_opts) if isinstance(raw_opts, dict) else None
        log.info("job %s: match=%s steam32=%s template=%s options=%s", job_id, job.get("match_id"),
                 job.get("steam32_id"), template_id, render_options or {})
        beat = HeartbeatThread(self.plane, job_id, self.heartbeat_interval)

        def progress(stage: str, pct: int, message: str) -> None:
            beat.update(stage, pct, message)
            log.info("[%s %d%%] %s", stage, pct, message)
            try:
                self.plane.heartbeat(job_id, stage, pct, message)
            except Exception as exc:  # noqa: BLE001 - progress must not abort a job
                log.warning("heartbeat failed: %s", exc)

        beat.start()
        work = tempfile.mkdtemp(prefix="job-%s-" % job_id, dir=self.work_dir)
        renderer = None
        lock = GpuRenderLock(self.gpu_lock_path)
        try:
            # Resolve the template first: a missing/invalid template must fail
            # the job with a clear reason without waiting for the GPU lock.
            template = templates.load_template(template_id, self.templates_dir)
            lock.acquire(stop=self._stop)
            dem = self._resolve_replay(job, work, progress)
            renderer = self.renderer_factory(progress, template)
            self._renderer = renderer
            if render_options:
                video = renderer.render(job.get("highlights") or {}, dem, job_id,
                                        render_options=render_options)
            else:
                video = renderer.render(job.get("highlights") or {}, dem, job_id)
            progress("uploading", 95, "上传成片 %s（%.1f MB）"
                     % (os.path.basename(video), os.path.getsize(video) / 1e6))
            result = self.plane.post_result(job_id, "done", video_path=video)
            log.info("job %s done: %s", job_id, result)
        except WorkerStopped:
            self._fail(job_id, "worker 收到退出信号，渲染中断")
        except Exception as exc:  # noqa: BLE001 - report any failure to the plane
            log.exception("job %s failed", job_id)
            self._fail(job_id, "%s: %s" % (type(exc).__name__, exc))
        finally:
            beat.stop()
            self._renderer = None
            if renderer is not None:
                renderer.close()   # idempotent: kills Dota 2/ffmpeg children
            lock.release()
            shutil.rmtree(work, ignore_errors=True)

    def _fail(self, job_id: str, reason: str) -> None:
        try:
            self.plane.post_result(job_id, "failed", reason=reason)
        except Exception as exc:  # noqa: BLE001
            log.error("could not report failure for %s: %s", job_id, exc)

    def _resolve_replay(self, job: Dict, work: str, progress) -> str:
        """Prefer the shared volume path; fall back to the streaming endpoint."""
        local = job.get("replay_local_path") or ""
        if local and os.path.isfile(local) and os.path.getsize(local) > 1024:
            progress("loading_replay", 3, "使用共享卷回放 %s" % local)
            return local
        url = job.get("replay_download_url") or ""
        if not url:
            raise RuntimeError("任务既没有可读的 replay_local_path，也没有 replay_download_url")
        dest = os.path.join(work, "%s.dem" % job.get("match_id"))
        progress("loading_replay", 3, "下载回放 %s" % url)
        downloaded = self.plane.download_replay(job["job_id"], url, dest)
        if os.path.getsize(downloaded) <= 1024:
            raise RuntimeError("下载到的回放为空")
        return downloaded


def main(argv=None) -> int:
    logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(message)s")
    server_url = os.environ.get("SERVER_URL", "http://127.0.0.1:8080")
    worker = RenderWorker(
        server_url=server_url,
        dota2_dir=os.environ.get("DOTA2_DIR", "/data/dota2"),
        work_dir=os.environ.get("WORK_DIR", "/data/work"),
        outputs_dir=os.environ.get("OUTPUTS_DIR", "/data/outputs"),
        clips_dir=os.environ.get("CLIPS_DIR", "/data/clips"),
        hud_mode=os.environ.get("HUD_MODE", recorder.HUD_MODE_CLEAN),
        force_rerecord=os.environ.get("FORCE_RERECORD", "0") == "1",
        gpu_lock_path=os.environ.get("GPU_LOCK_PATH") or None,
        templates_dir=os.environ.get("TEMPLATES_DIR") or None,
        poll_interval=float(os.environ.get("POLL_INTERVAL_SEC", "5")),
        heartbeat_interval=float(os.environ.get("HEARTBEAT_INTERVAL_SEC", "30")),
        once=os.environ.get("WORKER_ONCE", "0") == "1",
    )

    def handler(signum, _frame):
        log.warning("signal %d: stopping after the current step", signum)
        worker.stop()

    signal.signal(signal.SIGTERM, handler)
    signal.signal(signal.SIGINT, handler)
    os.makedirs(worker.work_dir, exist_ok=True)
    return worker.run()


if __name__ == "__main__":
    sys.exit(main())

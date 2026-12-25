"""Render worker: claim jobs from the DotaMoment control plane and render them.

Contract (see the P0 card / internal/jobs/api.go):

    POST /api/worker/claim                      -> 204 (idle) | 200 job JSON
    GET  /api/worker/jobs/{id}/replay           -> streamed .dem (Range aware)
    POST /api/worker/jobs/{id}/heartbeat        -> {"stage","progress","message"} -> 200
    POST /api/worker/jobs/{id}/result           -> multipart: status/reason/video[/poster][/cover] -> 200

Environment:

    SERVER_URL          control plane base URL (default http://127.0.0.1:8080)
    WORKER_TOKEN        optional Bearer token for /api/worker/* auth (default empty)
    WORKER_ID           worker identifier sent via X-Worker-ID (default hostname)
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

import contextlib
import fcntl
import json
import logging
import math
import os
import shutil
import signal
import socket
import subprocess
import sys
import tempfile
import threading
import time
import urllib.parse
from typing import Any, Callable, Dict, Iterable, Mapping, Optional, Sequence, Tuple

import requests

import asset_cache
import compositor
import cover
import recorder
import templates
import vconsole

log = logging.getLogger("worker")

AUTH_ERROR_MSG = "worker 鉴权失败 (401)，请检查 WORKER_TOKEN 配置"
PROTOCOL_ERROR_MSG = "worker 协议版本不兼容 (426 Upgrade Required)，请升级 renderer 镜像"
WORKER_PROTOCOL_VERSION = 2
DEFAULT_WORKER_FEATURES: Tuple[str, ...] = (
    "segmenter.standard",
    "segmenter.montage",
    "effect.lut3d",
    "effect.hero_theme_inject",
    "audio.sfx",
    "sequencing.climax_first",
    "sequencing.score_desc",
    "event.kill_counter",
    "event.crosshair",
    "event.distance_callout",
    "event.chapter_card",
)


def format_user_error(exc: Exception) -> str:
    """Convert an internal render exception into a user-friendly failure reason.

    Structured :class:`recorder.RenderError` instances carry an explicit
    ``user_message``. Low-level transport/pipe exceptions (such as bare
    ``BrokenPipeError`` or ``VConsoleError``) are translated into readable
    Chinese instead of leaking Python class names / errnos into ``jobs.error``.
    Generic ``RuntimeError`` / ``TemplateError`` fall back to ``Type: msg`` so
    configuration and test diagnostics stay intact.
    """
    if isinstance(exc, recorder.RenderError):
        return exc.user_message
    if isinstance(exc, vconsole.VConsoleError):
        return "回放控制通道连接异常，请重试本任务"
    if isinstance(exc, (BrokenPipeError, ConnectionResetError, ConnectionAbortedError)):
        return "渲染服务内部通信中断，请稍后重试"
    if isinstance(exc, TimeoutError):
        return "渲染处理超时，请稍后重试"
    return "%s: %s" % (type(exc).__name__, exc)


class WorkerStopped(RuntimeError):
    """Raised when a signal asks the worker to stop mid-job."""


class WorkerAuthError(requests.HTTPError):
    """Raised when the control plane rejects worker credentials with 401."""


class WorkerProtocolError(requests.HTTPError):
    """Raised when the control plane rejects worker protocol version with 426."""


def _default_poster_time(video_path: str,
                         template: Optional[templates.Template] = None) -> float:
    """Compute the default poster extraction timestamp for a rendered video."""
    try:
        duration = float(compositor.probe_duration(video_path))
    except Exception:  # noqa: BLE001 - ffprobe missing or invalid video
        return 0.5
    if not math.isfinite(duration) or duration <= 0:
        return 0.5
    editing = getattr(template, "editing", None)
    if editing is not None and getattr(editing, "mode", "none") != "none":
        target = min(duration * 0.35, 9.5)
    else:
        intro = getattr(template, "intro", None)
        intro_dur = (
            float(intro.duration_sec)
            if (intro is not None and getattr(intro, "enabled", False))
            else 0.0
        )
        target = min(intro_dur + 3.0, duration * 0.5)
    if target <= 0:
        target = min(0.5, duration * 0.5)
    if target >= duration:
        target = max(0.0, duration - 0.1)
    return target


def extract_poster(video_path: str, dest_path: str,
                   at_sec: Optional[float] = None,
                   *, template: Optional[templates.Template] = None) -> Optional[str]:
    """Best-effort single-frame JPEG extraction via FFmpeg.

    Returns ``dest_path`` on success, or ``None`` (after logging a warning) on
    any failure so poster extraction can never fail a render job.
    """
    if not video_path or not os.path.isfile(video_path):
        log.warning("提取封面帧跳过：视频文件不存在 (%s)", video_path)
        return None
    try:
        seek_sec = (
            max(0.0, float(at_sec))
            if at_sec is not None
            else _default_poster_time(video_path, template=template)
        )
        dest_dir = os.path.dirname(dest_path)
        if dest_dir:
            os.makedirs(dest_dir, exist_ok=True)
        subprocess.run(
            [
                "ffmpeg", "-hide_banner", "-loglevel", "error", "-y",
                "-ss", "%.2f" % seek_sec, "-i", video_path,
                "-frames:v", "1", "-q:v", "3", dest_path,
            ],
            capture_output=True, text=True, check=True, timeout=30,
        )
        if not os.path.isfile(dest_path) or os.path.getsize(dest_path) <= 0:
            log.warning("提取封面帧失败：未生成有效图片 %s", dest_path)
            if os.path.exists(dest_path):
                try:
                    os.unlink(dest_path)
                except OSError:
                    pass
            return None
        return dest_path
    except Exception as exc:  # noqa: BLE001 - best-effort, never fail the job
        log.warning("提取封面帧失败（忽略，不影响成片上传）: %s", exc)
        return None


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


WORKER_CAP_FULL = "full"
WORKER_CAP_GPU_RECORD = "gpu_record"
WORKER_CAP_COMPOSE_ONLY = "compose_only"


def normalize_worker_capability(raw: Optional[str]) -> str:
    val = str(raw or "").strip().lower()
    if val in (WORKER_CAP_GPU_RECORD, "gpu", "record"):
        return WORKER_CAP_GPU_RECORD
    if val in (WORKER_CAP_COMPOSE_ONLY, "compose", "cpu"):
        return WORKER_CAP_COMPOSE_ONLY
    return WORKER_CAP_FULL


class ControlPlane:
    """Thin HTTP client for the control plane (injectable session for tests)."""

    def __init__(self, base_url: str, session: Optional[requests.Session] = None,
                 timeout: float = 30.0,
                 worker_token: Optional[str] = None,
                 worker_id: Optional[str] = None,
                 capability: Optional[str] = None,
                 accept_reuse_on_gpu: Optional[bool] = None,
                 node_id: Optional[str] = None,
                 features: Optional[Sequence[str]] = None) -> None:
        self.base_url = base_url.rstrip("/")
        self.session = session or requests.Session()
        self.timeout = timeout
        if worker_token is None:
            worker_token = os.environ.get("WORKER_TOKEN", "")
        self.worker_token = str(worker_token).strip()
        if worker_id is None:
            env_wid = os.environ.get("WORKER_ID", "").strip()
            worker_id = env_wid or socket.gethostname()
        self.worker_id = str(worker_id).strip()
        if capability is None:
            capability = os.environ.get("WORKER_CAPABILITY", WORKER_CAP_FULL)
        self.capability = normalize_worker_capability(capability)
        if accept_reuse_on_gpu is None:
            accept_reuse_on_gpu = os.environ.get("GPU_WORKER_ACCEPT_REUSE", "1").strip().lower() not in ("0", "false", "no", "off")
        self.accept_reuse_on_gpu = bool(accept_reuse_on_gpu)
        if node_id is None:
            node_id = (
                os.environ.get("MASTER_NODE_ID", "").strip()
                or os.environ.get("WORKER_NODE_ID", "").strip()
                or "local"
            )
        self.node_id = str(node_id).strip() or "local"
        if features is None:
            env_feats = os.environ.get("WORKER_FEATURES", "").strip()
            if env_feats:
                features = [f.strip() for f in env_feats.split(",") if f.strip()]
            else:
                features = list(DEFAULT_WORKER_FEATURES)
        self.features: Tuple[str, ...] = tuple(dict.fromkeys(str(f).strip() for f in features if str(f).strip()))
        # A container-wide HTTP_PROXY must not be applied to the control plane on
        # loopback (the renderer image exports the host proxy for Steam/CDN).
        host = urllib.parse.urlparse(self.base_url).hostname
        if host in ("127.0.0.1", "localhost", "::1"):
            self.session.trust_env = False
        headers = getattr(self.session, "headers", None)
        if headers is not None:
            if self.worker_token:
                headers["Authorization"] = "Bearer %s" % self.worker_token
            if self.worker_id:
                headers["X-Worker-ID"] = self.worker_id
            headers["X-Worker-Capability"] = self.capability
            headers["X-Worker-Accept-Reuse"] = "1" if self.accept_reuse_on_gpu else "0"
            headers["X-Worker-Node-ID"] = self.node_id
            headers["X-Worker-Protocol-Version"] = str(WORKER_PROTOCOL_VERSION)

    def _url(self, path: str) -> str:
        if path.startswith("http://") or path.startswith("https://"):
            return path
        return self.base_url + (path if path.startswith("/") else "/" + path)

    def claim(self) -> Optional[Dict]:
        payload = {
            "worker_id": self.worker_id,
            "node_id": self.node_id,
            "protocol_version": WORKER_PROTOCOL_VERSION,
            "capabilities": [self.capability],
            "features": list(self.features),
        }
        resp = self.session.post(
            self._url("/api/worker/claim"),
            json=payload,
            timeout=self.timeout,
        )
        if resp.status_code == 204:
            return None
        if resp.status_code == 401:
            log.error(AUTH_ERROR_MSG)
            raise WorkerAuthError(AUTH_ERROR_MSG, response=resp)
        if resp.status_code == 426:
            log.error("%s: %s", PROTOCOL_ERROR_MSG, resp.text[:200])
            raise WorkerProtocolError(PROTOCOL_ERROR_MSG, response=resp)
        resp.raise_for_status()
        return resp.json()

    def fetch_asset_by_sha256(self, digest: str) -> Iterable[bytes]:
        """Stream a content-addressed template asset from ``GET /api/worker/assets/sha256/{hash}``."""
        sha = str(digest or "").strip().lower()
        if not asset_cache.is_valid_sha256(sha):
            raise asset_cache.AssetCacheError("非法素材 SHA-256: %r" % (digest,))
        with self.session.get(
            self._url("/api/worker/assets/sha256/%s" % sha),
            stream=True,
            timeout=120,
        ) as resp:
            if resp.status_code == 401:
                log.error("%s (fetch_asset sha256=%s)", AUTH_ERROR_MSG, sha[:12])
                raise WorkerAuthError(AUTH_ERROR_MSG, response=resp)
            resp.raise_for_status()
            for chunk in resp.iter_content(chunk_size=1 << 16):
                if chunk:
                    yield chunk

    def heartbeat(self, job_id: str, stage: str, progress: int,
                  message: str = "",
                  master_reused: Optional[bool] = None) -> Optional[bool]:
        payload: Dict = {"stage": stage, "progress": int(progress), "message": message}
        if master_reused is not None:
            payload["master_reused"] = bool(master_reused)
        resp = self.session.post(
            self._url("/api/worker/jobs/%s/heartbeat" % job_id),
            json=payload,
            timeout=self.timeout)
        if resp.status_code == 401:
            log.error("%s (heartbeat job=%s)", AUTH_ERROR_MSG, job_id)
            return None
        if resp.status_code == 409:
            # Job already finished (done/failed) or reclaimed by another worker:
            # return False so HeartbeatThread stops cleanly without crashing.
            log.warning("heartbeat 409 for job %s: %s", job_id, resp.text[:200])
            return False
        resp.raise_for_status()
        return True

    def download_replay(self, job_id: str, url: str, dest: str) -> str:
        os.makedirs(os.path.dirname(dest), exist_ok=True)
        with self.session.get(self._url(url), stream=True, timeout=600) as resp:
            if resp.status_code == 401:
                log.error("%s (download_replay job=%s)", AUTH_ERROR_MSG, job_id)
                raise WorkerAuthError(AUTH_ERROR_MSG, response=resp)
            resp.raise_for_status()
            tmp = dest + ".part"
            with open(tmp, "wb") as fh:
                for chunk in resp.iter_content(chunk_size=1 << 20):
                    if chunk:
                        fh.write(chunk)
            os.replace(tmp, dest)
        return dest

    def post_result(self, job_id: str, status: str, reason: str = "",
                    video_path: Optional[str] = None,
                    poster_path: Optional[str] = None,
                    cover_path: Optional[str] = None,
                    master_reused: Optional[bool] = None) -> Dict:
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
        if master_reused is not None:
            files["master_reused"] = (None, "1" if master_reused else "0")
        handles = []
        try:
            if video_path:
                video_fh = open(video_path, "rb")
                handles.append(video_fh)
                files["video"] = (os.path.basename(video_path), video_fh, "video/mp4")
            if poster_path and os.path.isfile(poster_path) and os.path.getsize(poster_path) > 0:
                poster_fh = open(poster_path, "rb")
                handles.append(poster_fh)
                files["poster"] = (os.path.basename(poster_path), poster_fh, "image/jpeg")
            if cover_path and os.path.isfile(cover_path) and os.path.getsize(cover_path) > 0:
                cover_fh = open(cover_path, "rb")
                handles.append(cover_fh)
                files["cover"] = (os.path.basename(cover_path), cover_fh, "image/jpeg")
            resp = self.session.post(
                self._url("/api/worker/jobs/%s/result" % job_id),
                files=files, timeout=3600)
        finally:
            for fh in handles:
                fh.close()
        if resp.status_code == 401:
            log.error("%s (result job=%s)", AUTH_ERROR_MSG, job_id)
            return {"ok": False, "status": 401}
        if resp.status_code == 409:
            log.warning("result 409 for job %s: %s", job_id, resp.text[:200])
            return {"ok": False, "status": 409}
        resp.raise_for_status()
        try:
            return resp.json()
        except ValueError:
            return {"ok": True}

    def release_job(self, job_id: str, reason: str = "master_miss",
                    needs_record: bool = True) -> Dict:
        """Losslessly return a claimed job to ready_to_render (used by compose_only on miss)."""
        resp = self.session.post(
            self._url("/api/worker/jobs/%s/release" % job_id),
            json={"reason": reason, "needs_record": bool(needs_record)},
            timeout=self.timeout,
        )
        if resp.status_code in (401, 409):
            log.warning("release_job %s returned %d: %s", job_id, resp.status_code, resp.text[:200])
            return {"ok": False, "status": resp.status_code}
        resp.raise_for_status()
        try:
            return resp.json()
        except ValueError:
            return {"ok": True}

    def _read_master_dir_payload(self, master_dir: str) -> Optional[Tuple[Dict[str, Any], Optional[Dict[str, Any]], Dict[str, str], int]]:
        """Read ``master.json``, optional ``highlights.snapshot.json``, and clip file sizes."""
        mf_path = os.path.join(master_dir, recorder.MASTER_MANIFEST_NAME)
        if not os.path.isfile(mf_path):
            return None
        with open(mf_path, "r", encoding="utf-8") as fh:
            manifest = json.load(fh)
        entries = manifest.get("clips") or []
        file_paths: Dict[str, str] = {recorder.MASTER_MANIFEST_NAME: mf_path}
        total_bytes = os.path.getsize(mf_path)
        snap_data: Optional[Dict[str, Any]] = None
        snap_path = os.path.join(master_dir, recorder.HIGHLIGHTS_SNAPSHOT_NAME)
        if os.path.isfile(snap_path):
            with open(snap_path, "r", encoding="utf-8") as sfh:
                snap_data = json.load(sfh)
            file_paths[recorder.HIGHLIGHTS_SNAPSHOT_NAME] = snap_path
            total_bytes += os.path.getsize(snap_path)
        for item in entries:
            name = os.path.basename(str(item.get("file") or ""))
            full = os.path.join(master_dir, name)
            if not name or not os.path.isfile(full):
                return None
            file_paths[name] = full
            total_bytes += os.path.getsize(full)
        return manifest, snap_data, file_paths, total_bytes

    def commit_local_master(
        self,
        match_id: int,
        steam32_id: int,
        master_dir: str,
        signature: str,
        *,
        recorder_profile: Optional[Mapping[str, Any]] = None,
        analysis_id: str = "",
        analyzer_version: str = "",
    ) -> bool:
        """Register a locally persisted v2 master tape in the control plane ``master_tapes`` index."""
        loaded = self._read_master_dir_payload(master_dir)
        if loaded is None:
            return False
        manifest, snap_data, _file_paths, total_bytes = loaded
        prof = dict(recorder_profile or manifest.get("recorder_profile") or {})
        payload: Dict[str, Any] = {
            "match_id": int(match_id),
            "steam32_id": int(steam32_id),
            "storage_backend": "local",
            "node_id": self.node_id,
            "local_dir": master_dir,
            "recorder_profile": prof,
            "signature": signature,
            "clips_hash": signature,
            "manifest": manifest,
            "total_bytes": int(total_bytes),
        }
        if snap_data is not None:
            payload["highlights_snapshot"] = snap_data
        if analysis_id:
            payload["analysis_id"] = str(analysis_id)
        av = str(analyzer_version or manifest.get("analyzer_version") or "").strip()
        if av:
            payload["analyzer_version"] = av
        resp = self.session.post(
            self._url("/api/worker/masters/commit"),
            json=payload,
            timeout=self.timeout,
        )
        if resp.status_code in (401, 404):
            return False
        resp.raise_for_status()
        return True

    def upload_master_to_s3(
        self,
        match_id: int,
        steam32_id: int,
        master_dir: str,
        hud_mode: str,
        size: str,
        fps: int,
        clips_hash: str,
        *,
        recorder_profile: Optional[Mapping[str, Any]] = None,
        analysis_id: str = "",
        analyzer_version: str = "",
    ) -> bool:
        """Upload local v2 master tape (clips + ``highlights.snapshot.json`` + ``master.json``) to S3 and commit."""
        loaded = self._read_master_dir_payload(master_dir)
        if loaded is None:
            return False
        manifest, snap_data, file_paths, total_bytes = loaded
        files_meta = []
        for name in file_paths:
            ct = "application/json" if name.endswith(".json") else "video/mp4"
            files_meta.append({"name": name, "content_type": ct})

        resp = self.session.post(
            self._url("/api/worker/masters/presign-upload"),
            json={
                "match_id": int(match_id),
                "steam32_id": int(steam32_id),
                "clips_hash": clips_hash,
                "files": files_meta,
            },
            timeout=self.timeout,
        )
        if resp.status_code != 200:
            return False
        data = resp.json()
        if not data.get("enabled"):
            return False
        storage_prefix = str(data.get("storage_prefix") or "")
        uploads = data.get("uploads") or []
        for u in uploads:
            name = str(u.get("name") or "")
            put_url = str(u.get("put_url") or "")
            ct = str(u.get("content_type") or "application/octet-stream")
            local_path = file_paths.get(name)
            if not local_path or not put_url:
                return False
            with open(local_path, "rb") as fh:
                put_resp = requests.put(put_url, data=fh, headers={"Content-Type": ct}, timeout=600)
                put_resp.raise_for_status()

        prof = dict(recorder_profile or manifest.get("recorder_profile") or {})
        commit_body: Dict[str, Any] = {
            "match_id": int(match_id),
            "steam32_id": int(steam32_id),
            "storage_backend": "s3",
            "node_id": "s3",
            "hud_mode": hud_mode,
            "size": size,
            "fps": int(fps),
            "recorder_profile": prof,
            "signature": clips_hash,
            "clips_hash": clips_hash,
            "storage_prefix": storage_prefix,
            "manifest": manifest,
            "total_bytes": int(total_bytes),
        }
        if snap_data is not None:
            commit_body["highlights_snapshot"] = snap_data
        if analysis_id:
            commit_body["analysis_id"] = str(analysis_id)
        av = str(analyzer_version or manifest.get("analyzer_version") or "").strip()
        if av:
            commit_body["analyzer_version"] = av
        commit_resp = self.session.post(
            self._url("/api/worker/masters/commit"),
            json=commit_body,
            timeout=self.timeout,
        )
        commit_resp.raise_for_status()
        return True

    def download_master_from_s3(
        self,
        match_id: int,
        steam32_id: int,
        master_dir: str,
        expected_clips_hash: str,
        *,
        remote_url: Optional[str] = None,
    ) -> bool:
        """Fetch a matching remote S3 v2 master tape into local ``master_dir`` atomically."""
        if remote_url:
            url = self._url(remote_url)
        else:
            path = "/api/worker/masters/%d/%d/presign-download" % (int(match_id), int(steam32_id))
            if expected_clips_hash:
                path += "?signature=" + urllib.parse.quote(expected_clips_hash, safe="")
            url = self._url(path)
        resp = self.session.get(url, timeout=self.timeout)
        if resp.status_code != 200:
            return False
        data = resp.json()
        if not data.get("available"):
            return False
        remote_hash = str(data.get("signature") or data.get("clips_hash") or "")
        if expected_clips_hash and remote_hash and remote_hash != expected_clips_hash:
            return False
        files = data.get("files") or []
        if not files:
            return False
        os.makedirs(master_dir, exist_ok=True)
        # Download clips & snapshot first, publish master.json LAST so load_master never sees a partial tape.
        ordered = sorted(
            files,
            key=lambda x: (1 if x.get("name") == recorder.MASTER_MANIFEST_NAME else 0, str(x.get("name") or "")),
        )
        for item in ordered:
            name = os.path.basename(str(item.get("name") or ""))
            get_url = str(item.get("get_url") or "")
            if not name or not get_url:
                return False
            dst = os.path.join(master_dir, name)
            tmp = dst + ".s3tmp"
            try:
                with requests.get(get_url, stream=True, timeout=600) as r:
                    r.raise_for_status()
                    with open(tmp, "wb") as fh:
                        for chunk in r.iter_content(chunk_size=1 << 20):
                            if chunk:
                                fh.write(chunk)
                        fh.flush()
                        os.fsync(fh.fileno())
                os.replace(tmp, dst)
            except BaseException:
                try:
                    if os.path.exists(tmp):
                        os.unlink(tmp)
                except OSError:
                    pass
                raise
        return True


class HeartbeatThread(threading.Thread):
    """Repeats the last stage/progress so long clips keep the job fresh."""

    def __init__(self, plane: ControlPlane, job_id: str, interval: float,
                 min_interval: float = 5.0,
                 on_conflict: Optional[Callable[[], None]] = None) -> None:
        super().__init__(name="heartbeat", daemon=True)
        self.plane = plane
        self.job_id = job_id
        self.interval = max(min_interval, interval)
        self._on_conflict = on_conflict
        self._stage = "claimed"
        self._progress = 0
        self._message = ""
        self._master_reused: Optional[bool] = None
        self._lock = threading.Lock()
        self._stop = threading.Event()

    def update(self, stage: str, progress: int, message: str = "",
               master_reused: Optional[bool] = None) -> None:
        with self._lock:
            self._stage, self._progress, self._message = stage, int(progress), message
            if master_reused is not None:
                self._master_reused = bool(master_reused)

    def stop(self) -> None:
        self._stop.set()

    @property
    def stopped(self) -> bool:
        return self._stop.is_set()

    def run(self) -> None:
        while not self._stop.wait(self.interval):
            with self._lock:
                stage, progress, message, reused = (
                    self._stage, self._progress, self._message, self._master_reused
                )
            try:
                ok = self.plane.heartbeat(
                    self.job_id, stage, progress, message, master_reused=reused
                )
            except Exception as exc:  # noqa: BLE001 - heartbeat must never kill the job
                log.warning("heartbeat failed: %s", exc)
                continue
            if ok is False:
                log.warning("heartbeat thread stopping for job %s after 409 conflict", self.job_id)
                self.stop()
                if self._on_conflict is not None:
                    try:
                        self._on_conflict()
                    except Exception as exc:  # noqa: BLE001
                        log.warning("on_conflict handler failed for job %s: %s", self.job_id, exc)
                break


class RenderWorker:
    def __init__(self, *, server_url: str, dota2_dir: str = "/data/dota2",
                 work_dir: str = "/data/work", outputs_dir: str = "/data/outputs",
                 poll_interval: float = 5.0, heartbeat_interval: float = 30.0,
                 plane: Optional[ControlPlane] = None,
                 renderer_factory=None, once: bool = False,
                 clips_dir: Optional[str] = None, hud_mode: Optional[str] = None,
                 force_rerecord: Optional[bool] = None,
                 gpu_lock_path: Optional[str] = None,
                 templates_dir: Optional[str] = None,
                 worker_token: Optional[str] = None,
                 worker_id: Optional[str] = None,
                 capability: Optional[str] = None,
                 accept_reuse_on_gpu: Optional[bool] = None,
                 master_sync_enabled: Optional[bool] = None,
                 node_id: Optional[str] = None,
                 features: Optional[Sequence[str]] = None,
                 asset_cache_dir: Optional[str] = None) -> None:
        if capability is None:
            capability = os.environ.get("WORKER_CAPABILITY", WORKER_CAP_FULL)
        self.capability = normalize_worker_capability(capability)
        if master_sync_enabled is None:
            master_sync_enabled = os.environ.get("MASTER_SYNC_ENABLED", "0").strip().lower() in ("1", "true", "yes", "on")
        self.master_sync_enabled = bool(master_sync_enabled)
        self.plane = plane or ControlPlane(
            server_url, worker_token=worker_token, worker_id=worker_id,
            capability=self.capability, accept_reuse_on_gpu=accept_reuse_on_gpu,
            node_id=node_id, features=features)
        self.node_id = getattr(self.plane, "node_id", None) or (node_id or "local")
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
        self.asset_cache_dir = (
            asset_cache_dir
            or os.environ.get("ASSET_CACHE_DIR")
            or os.path.join(self.work_dir, "asset-cache")
        )
        self.asset_cache = asset_cache.AssetCache(self.asset_cache_dir)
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
    def _gpu_lock_cm(self):
        @contextlib.contextmanager
        def _ctx():
            lock = GpuRenderLock(self.gpu_lock_path)
            lock.acquire(stop=self._stop)
            try:
                yield lock
            finally:
                lock.release()
        return _ctx()

    def _default_renderer(
        self,
        progress,
        template: templates.Template,
        dem_resolver: Optional[Callable[[], str]] = None,
        *,
        master_directive: Optional[Mapping[str, Any]] = None,
    ) -> recorder.ReplayRenderer:
        directive_action = (
            str(master_directive.get("action") or "").strip().lower()
            if isinstance(master_directive, Mapping)
            else ""
        )
        allow_remote_fetch = self.master_sync_enabled or directive_action == "reuse_s3"
        fetcher = self.plane.download_master_from_s3 if allow_remote_fetch else None
        publisher = self.plane.upload_master_to_s3 if self.master_sync_enabled else None
        local_committer = (
            self.plane.commit_local_master
            if hasattr(self.plane, "commit_local_master")
            else None
        )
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
            progress=progress,
            diag_dir=os.path.join(self.work_dir, "failed"),
            compose_only=(self.capability == WORKER_CAP_COMPOSE_ONLY),
            node_id=self.node_id,
            gpu_lock_factory=self._gpu_lock_cm,
            local_master_committer=local_committer,
            remote_master_fetcher=fetcher,
            remote_master_publisher=publisher,
            dem_resolver=dem_resolver)

    # -- lifecycle ---------------------------------------------------------- #
    def stop(self) -> None:
        self._stop.set()
        if self._renderer is not None:
            self._renderer.stop()

    @property
    def stopped(self) -> bool:
        return self._stop.is_set()

    def run(self) -> int:
        log.info("worker polling %s (worker_id=%s dota2=%s work=%s)",
                 self.plane.base_url, self.plane.worker_id, self.dota2_dir, self.work_dir)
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
        except (WorkerAuthError, WorkerProtocolError):
            self._stop.wait(max(self.poll_interval * 4, 30.0))
            return None
        except requests.RequestException as exc:
            log.warning("claim failed: %s", exc)
            self._stop.wait(max(self.poll_interval, 2.0))
            return None

    def _resolve_template(self, job: Dict) -> templates.Template:
        """Build a ``Template`` from Claim v2 ``template_snapshot`` + ``AssetCache``, or fall back by id."""
        snapshot = job.get("template_snapshot")
        if isinstance(snapshot, Mapping):
            tid = str(snapshot.get("id") or "").strip()
            fetcher = (
                self.plane.fetch_asset_by_sha256
                if hasattr(self.plane, "fetch_asset_by_sha256")
                else None
            )
            resolved_assets = self.asset_cache.ensure_template_assets(
                snapshot,
                fetcher=fetcher,
                templates_dir=self.templates_dir,
            )
            return templates.Template.from_snapshot(
                snapshot,
                directory=os.path.join(self.templates_dir, tid) if tid else "",
                resolved_assets=resolved_assets,
            )
        template_id = str(job.get("template_id") or templates.default_template_id())
        return templates.load_template(template_id, self.templates_dir)

    # -- one job ------------------------------------------------------------ #
    def process(self, job: Dict) -> None:
        job_id = str(job.get("job_id") or "")
        if not job_id:
            log.error("claim returned a job without job_id: %r", job)
            return
        snapshot = job.get("template_snapshot")
        template_id = (
            str(snapshot.get("id") or "")
            if isinstance(snapshot, Mapping)
            else str(job.get("template_id") or "")
        )
        raw_opts = job.get("render_options")
        render_options = dict(raw_opts) if isinstance(raw_opts, dict) else None
        master_directive = job.get("master") if isinstance(job.get("master"), Mapping) else None
        analysis_id = str(job.get("analysis_id") or "")
        log.info("job %s: match=%s steam32=%s template=%s master_action=%s options=%s",
                 job_id, job.get("match_id"), job.get("steam32_id"),
                 template_id or "<default>",
                 (master_directive.get("action") if master_directive else "legacy"),
                 render_options or {})
        cancelled_by_plane = threading.Event()

        def abort_active_render() -> None:
            if cancelled_by_plane.is_set():
                return
            cancelled_by_plane.set()
            log.warning("job %s cancelled/reclaimed on control plane (409), aborting active render immediately", job_id)
            active_r = self._renderer
            if active_r is not None:
                try:
                    active_r.stop()
                except Exception as exc:  # noqa: BLE001
                    log.warning("abort renderer failed for job %s: %s", job_id, exc)

        beat = HeartbeatThread(
            self.plane, job_id, self.heartbeat_interval, on_conflict=abort_active_render
        )

        def progress(stage: str, pct: int, message: str) -> None:
            reused = getattr(self._renderer, "master_reused", None) if self._renderer is not None else None
            beat.update(stage, pct, message, master_reused=reused)
            log.info("[%s %d%%] %s", stage, pct, message)
            try:
                ok = self.plane.heartbeat(job_id, stage, pct, message, master_reused=reused)
            except Exception as exc:  # noqa: BLE001 - progress must not abort a job
                log.warning("heartbeat failed: %s", exc)
            else:
                if ok is False:
                    beat.stop()
                    abort_active_render()

        beat.start()
        work = tempfile.mkdtemp(prefix="job-%s-" % job_id, dir=self.work_dir)
        renderer = None
        outer_lock: Optional[GpuRenderLock] = None
        try:
            # Resolve the template first (consuming Claim v2 template_snapshot + AssetCache):
            # a missing/invalid template or corrupted asset fails fast without taking GPU lock.
            template = self._resolve_template(job)
            if cancelled_by_plane.is_set():
                log.info("job %s aborted before render start", job_id)
                return

            using_default_factory = (self.renderer_factory == self._default_renderer)
            if using_default_factory:
                renderer = self._default_renderer(
                    progress, template,
                    dem_resolver=lambda: self._resolve_replay(job, work, progress),
                    master_directive=master_directive,
                )
            else:
                # Backward-compatible path for custom/mock renderer_factory in tests.
                if self.capability != WORKER_CAP_COMPOSE_ONLY:
                    outer_lock = GpuRenderLock(self.gpu_lock_path)
                    outer_lock.acquire(stop=self._stop)
                    if cancelled_by_plane.is_set():
                        log.info("job %s aborted before replay resolution", job_id)
                        return
                renderer = self.renderer_factory(progress, template)

            self._renderer = renderer
            scoped = bool(getattr(renderer, "supports_scoped_gpu_lock", False))
            if scoped:
                # Real ReplayRenderer handles master-check unlocked and acquires GPU lock
                # strictly around Dota 2 cold-record + persist_master.
                dem = ""
            else:
                dem = self._resolve_replay(job, work, progress)
                if cancelled_by_plane.is_set():
                    log.info("job %s aborted before render start", job_id)
                    return

            render_kwargs: Dict[str, Any] = {}
            if render_options:
                render_kwargs["render_options"] = render_options
            if master_directive is not None and recorder._accepts_kwarg(renderer.render, "master_directive"):
                render_kwargs["master_directive"] = master_directive
            if analysis_id and recorder._accepts_kwarg(renderer.render, "analysis_id"):
                render_kwargs["analysis_id"] = analysis_id
            video = renderer.render(job.get("highlights") or {}, dem, job_id, **render_kwargs)

            # Release outer lock (if any) immediately after render() so poster/cover/upload never block GPU.
            if outer_lock is not None:
                outer_lock.release()
                outer_lock = None

            if cancelled_by_plane.is_set():
                log.info("job %s aborted after render; skipping poster/upload", job_id)
                return
            rec_poster_sec = getattr(renderer, "recommended_poster_sec", None)
            poster_kwargs: Dict = {"template": template}
            if rec_poster_sec is not None:
                poster_kwargs["at_sec"] = rec_poster_sec
            poster = extract_poster(video, os.path.join(work, "%s.jpg" % job_id),
                                    **poster_kwargs)
            try:
                cover_file = cover.generate_cover(
                    job.get("highlights") or {},
                    template,
                    os.path.join(work, "%s-cover.jpg" % job_id),
                    render_options=render_options,
                    templates_dir=self.templates_dir,
                    poster_path=poster,
                )
            except Exception as exc:  # noqa: BLE001 - best-effort, never fail the job
                log.warning("生成电竞封面失败（忽略，不影响成片上传）: %s", exc)
                cover_file = None
            if cancelled_by_plane.is_set():
                log.info("job %s aborted before upload", job_id)
                return
            progress("uploading", 95, "上传成片 %s（%.1f MB）"
                     % (os.path.basename(video), os.path.getsize(video) / 1e6))
            reused_flag = getattr(renderer, "master_reused", None)
            result = self.plane.post_result(job_id, "done", video_path=video,
                                            poster_path=poster, cover_path=cover_file,
                                            master_reused=reused_flag)
            log.info("job %s done: %s", job_id, result)
        except recorder.MasterMissError as exc:
            log.warning("job %s compose_only master miss, releasing back to queue: %s", job_id, exc.detail)
            try:
                self.plane.release_job(job_id, reason="master_miss", needs_record=True)
            except Exception as rel_exc:  # noqa: BLE001
                log.error("release_job failed for %s: %s", job_id, rel_exc)
                self._fail(job_id, format_user_error(exc))
        except WorkerStopped:
            self._fail(job_id, "worker 收到退出信号，渲染中断")
        except recorder.RenderCancelledError as exc:
            if cancelled_by_plane.is_set():
                log.info("job %s stopped after control-plane 409 cancellation: %s", job_id, exc)
            else:
                self._fail(job_id, "worker 收到退出信号，渲染中断")
        except WorkerAuthError:
            log.error("job %s aborted due to 401 auth error", job_id)
        except Exception as exc:  # noqa: BLE001 - report any failure to the plane
            if cancelled_by_plane.is_set():
                log.info("job %s stopped after control-plane 409 cancellation: %s", job_id, exc)
            else:
                log.exception("job %s failed", job_id)
                self._fail(job_id, format_user_error(exc))
        finally:
            beat.stop()
            self._renderer = None
            if renderer is not None:
                renderer.close()   # idempotent: kills Dota 2/ffmpeg children
            if outer_lock is not None:
                outer_lock.release()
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
        poll_interval=float(os.environ.get("POLL_INTERVAL_SEC", "3")),
        heartbeat_interval=float(os.environ.get("HEARTBEAT_INTERVAL_SEC", "15")),
        once=os.environ.get("WORKER_ONCE", "0") == "1",
        worker_token=os.environ.get("WORKER_TOKEN", ""),
        worker_id=os.environ.get("WORKER_ID") or None,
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

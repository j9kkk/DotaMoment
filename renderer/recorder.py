"""Dota 2 replay recording + clean master-tape persistence for the render worker.

Final composition is template-driven and lives in :mod:`compositor` /
:mod:`templates` (see ``docs/templates.md``); this module records the clean
clips, persists/reuses the master tape and hands it to the compositor.

Hard constraints inherited from the renderer image (docs/renderer-env.md §4):

* Dota 2 cannot present a Vulkan swapchain on Xvfb, so the client runs as an X11
  client on Xwayland (DISPLAY=:0) inside sway's headless output.
* Video and audio MUST be captured by two independent processes and muxed with
  ``-c copy`` afterwards. One ffmpeg doing ``x11grab`` + ``pulse`` in the same
  process collapses to ~4.4 fps. ``record.sh`` already implements exactly that
  (wf-recorder for video, ffmpeg for audio) and is reused here.
* Audio source is the PulseAudio monitor ``virt.monitor``.

Camera / seeking: driven through :class:`renderer.vconsole.VConsole2`, which is
the only channel that was verified to work on the live client
(``demo_gototick`` / ``demo_pause`` / ``demo_resume`` /
``dota_spectator_hero_index`` / ``dota_spectator_mode``).
"""

from __future__ import annotations

import contextlib
import fcntl
import hashlib
import inspect
import json
import logging
import math
import os
import re
import shutil
import signal
import subprocess
import threading
import time
from dataclasses import dataclass
from typing import Any, Callable, Dict, List, Mapping, Optional, Sequence, Tuple

import compositor
import heroes
from compositor import probe_duration
from templates import Template, default_template_id, load_template
from vconsole import VConsole2, VConsoleClosedError, VConsoleDisconnectedError, VConsoleError

log = logging.getLogger("recorder")


# --------------------------------------------------------------------------- #
# structured render exceptions (friendly user text + technical detail)
# --------------------------------------------------------------------------- #
class RenderError(RuntimeError):
    """Render failure carrying both a user-friendly message and technical detail."""

    def __init__(self, user_message: str, detail: str = "", *, retryable: bool = False) -> None:
        self.user_message = str(user_message).strip() or "渲染失败，请重试本任务"
        self.detail = str(detail).strip() or self.user_message
        self.retryable = bool(retryable)
        super().__init__(self.detail)


class RenderCancelledError(RenderError):
    """Raised when a render is aborted by a stop signal or control-plane 409."""

    def __init__(self, message: str = "收到停止信号，终止渲染") -> None:
        super().__init__(message, detail=message, retryable=False)


class MasterMissError(RenderError):
    """Raised on compose_only workers when no matching local/remote master tape exists."""

    def __init__(self, detail: str = "master tape missing or incompatible on compose_only worker") -> None:
        super().__init__("母带缺失，需交由 GPU 节点录制", detail=detail, retryable=True)


class MasterDirLock:
    """Per-match directory flock preventing concurrent record/read races on the same master tape."""

    def __init__(self, master_dir: str, poll: float = 0.25) -> None:
        self.path = os.path.join(master_dir, ".master.lock")
        self.poll = poll
        self._fh = None

    def acquire(self, stop: Optional[threading.Event] = None) -> "MasterDirLock":
        os.makedirs(os.path.dirname(self.path) or ".", exist_ok=True)
        fh = open(self.path, "a+")
        try:
            while True:
                if stop is not None and stop.is_set():
                    raise RenderCancelledError()
                try:
                    fcntl.flock(fh, fcntl.LOCK_EX | fcntl.LOCK_NB)
                    break
                except BlockingIOError:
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

    def __enter__(self) -> "MasterDirLock":
        return self.acquire()

    def __exit__(self, *exc_info) -> None:
        self.release()


CAMERA_CUE_MIN_SPACING_SEC = 1.8
CAMERA_CUE_MAX_COUNT = 2


def camera_cues_enabled() -> bool:
    """Return False only when ``ENABLE_CAMERA_CUES`` explicitly disables cues."""
    raw = str(os.environ.get("ENABLE_CAMERA_CUES", "1")).strip().lower()
    return raw not in ("0", "false", "no", "off")


def _round_ms(at_sec: float) -> int:
    """Half-away-from-zero rounding to milliseconds (matches Go ``math.Round``)."""
    val = float(at_sec) * 1000.0
    return int(math.floor(val + 0.5)) if val >= 0.0 else int(math.ceil(val - 0.5))


def _normalize_cue_mode(raw_mode: Any) -> str:
    mode = str(raw_mode or "").strip().lower()
    return mode if mode in VIEW_MODE_TO_SPEC else "hero_chase"


def normalize_camera_cues(raw_cues: Any) -> List[Tuple[int, str, int, int]]:
    """Normalize ``camera.cues`` into sorted canonical tuples ``(at_ms, mode, slot_or_neg1, shoulder_0_or_1)``."""
    if not isinstance(raw_cues, (list, tuple)):
        return []
    tuples: List[Tuple[int, str, int, int]] = []
    for cue in raw_cues:
        if not isinstance(cue, Mapping):
            continue
        raw_at = cue.get("at_sec")
        if raw_at is None or isinstance(raw_at, bool):
            continue
        try:
            at_ms = _round_ms(float(raw_at))
        except (TypeError, ValueError):
            continue
        mode = _normalize_cue_mode(cue.get("mode"))
        raw_slot = cue.get("subject_slot")
        if raw_slot is not None and not isinstance(raw_slot, bool):
            try:
                slot = int(raw_slot)
            except (TypeError, ValueError):
                slot = -1
        else:
            slot = -1
        shoulder = 1 if bool(cue.get("shoulder_view")) else 0
        tuples.append((at_ms, mode, slot, shoulder))
    tuples.sort()
    return tuples


def schedule_camera_cues(
    raw_cues: Any,
    clip_duration: float,
    *,
    min_spacing: float = CAMERA_CUE_MIN_SPACING_SEC,
    max_cues: int = CAMERA_CUE_MAX_COUNT,
) -> List[Dict[str, Any]]:
    """Filter and sort camera cues for playback, enforcing spacing >= ``min_spacing`` and cap ``max_cues``."""
    if not isinstance(raw_cues, (list, tuple)) or max_cues <= 0 or clip_duration <= 0:
        return []
    candidates: List[Dict[str, Any]] = []
    for cue in raw_cues:
        if not isinstance(cue, Mapping):
            continue
        raw_at = cue.get("at_sec")
        if raw_at is None or isinstance(raw_at, bool):
            continue
        try:
            at_sec = float(raw_at)
        except (TypeError, ValueError):
            continue
        if not math.isfinite(at_sec) or at_sec < 0.0 or at_sec >= float(clip_duration):
            continue
        raw_slot = cue.get("subject_slot")
        subject_slot: Optional[int] = None
        if raw_slot is not None and not isinstance(raw_slot, bool):
            try:
                subject_slot = int(raw_slot)
            except (TypeError, ValueError):
                subject_slot = None
        candidates.append({
            "at_sec": at_sec,
            "mode": _normalize_cue_mode(cue.get("mode")),
            "subject_slot": subject_slot,
            "shoulder_view": bool(cue.get("shoulder_view")),
        })
    candidates.sort(key=lambda c: c["at_sec"])
    accepted: List[Dict[str, Any]] = []
    for cand in candidates:
        if accepted and (cand["at_sec"] - accepted[-1]["at_sec"]) < (float(min_spacing) - 1e-6):
            continue
        accepted.append(cand)
        if len(accepted) >= int(max_cues):
            break
    return accepted


def build_camera_cue_commands(cue: Mapping[str, Any]) -> List[str]:
    """Translate a normalized camera cue into VConsole2 spectator commands."""
    cmds: List[str] = []
    raw_slot = cue.get("subject_slot")
    if raw_slot is not None and not isinstance(raw_slot, bool):
        try:
            slot_int = int(raw_slot)
            if 0 <= slot_int < 5 or 128 <= slot_int < 133:
                hero_idx = spectator_index(slot_int)
                cmds.append("dota_spectator_hero_index %d" % hero_idx)
            elif 5 <= slot_int <= 9:
                cmds.append("dota_spectator_hero_index %d" % slot_int)
            else:
                log.warning("camera cue has out-of-range subject_slot=%r; skipping hero_index", raw_slot)
        except (TypeError, ValueError):
            log.warning("camera cue has invalid subject_slot=%r; skipping hero_index", raw_slot)
    mode = _normalize_cue_mode(cue.get("mode"))
    spec_mode = VIEW_MODE_TO_SPEC.get(mode, SPEC_MODE_CHASE)
    cmds.append("dota_spectator_mode %d" % spec_mode)
    cmds.append("dota_spectator_shoulder_view %d" % (1 if bool(cue.get("shoulder_view")) else 0))
    return cmds


def _accepts_kwarg(fn: Callable[..., Any], name: str) -> bool:
    try:
        sig = inspect.signature(fn)
    except (TypeError, ValueError):
        return False
    for param in sig.parameters.values():
        if param.kind == inspect.Parameter.VAR_KEYWORD or param.name == name:
            return True
    return False


def build_recorder_profile(
    width: int,
    height: int,
    fps: int,
    hud_mode: str,
    graphics_profile: str = "",
) -> Dict[str, Any]:
    """Build a normalized RecorderProfile dict matching Go ``jobs.RecorderProfile``."""
    prof: Dict[str, Any] = {
        "width": int(width) if int(width) > 0 else 1920,
        "height": int(height) if int(height) > 0 else 1080,
        "fps": int(fps) if int(fps) > 0 else 60,
        "hud_mode": str(hud_mode or HUD_MODE_CLEAN).strip().lower() or HUD_MODE_CLEAN,
    }
    gp = str(graphics_profile or "").strip()
    if gp:
        prof["graphics_profile"] = gp
    return prof


def recorder_profile_hash(profile: Mapping[str, Any]) -> str:
    """Deterministic SHA-256 over normalized RecorderProfile (matches Go ``RecorderProfile.Hash``)."""
    norm = build_recorder_profile(
        int(profile.get("width") or 1920),
        int(profile.get("height") or 1080),
        int(profile.get("fps") or 60),
        str(profile.get("hud_mode") or HUD_MODE_CLEAN),
        str(profile.get("graphics_profile") or ""),
    )
    raw = json.dumps(norm, separators=(",", ":")).encode("utf-8")
    return hashlib.sha256(raw).hexdigest()


def _file_sha256(path: str) -> str:
    h = hashlib.sha256()
    with open(path, "rb") as fh:
        while True:
            chunk = fh.read(1 << 20)
            if not chunk:
                break
            h.update(chunk)
    return h.hexdigest()


def _sanitize_camera_plan(clip: "Clip") -> Dict[str, Any]:
    """Return a strict ``CameraPlan`` object matching ``highlights.v2.schema.json``."""
    mode = _normalize_cue_mode(clip.camera_mode)
    reason = ""
    cues_out: List[Dict[str, Any]] = []
    if isinstance(clip.camera, Mapping):
        if clip.camera.get("mode"):
            mode = _normalize_cue_mode(clip.camera.get("mode"))
        reason = str(clip.camera.get("reason") or "")
        raw_cues = clip.camera.get("cues")
        if isinstance(raw_cues, (list, tuple)):
            for cue in raw_cues:
                if not isinstance(cue, Mapping):
                    continue
                raw_at = cue.get("at_sec")
                if raw_at is None or isinstance(raw_at, bool):
                    continue
                try:
                    at_sec = float(raw_at)
                except (TypeError, ValueError):
                    continue
                if not math.isfinite(at_sec) or at_sec < 0.0:
                    continue
                item: Dict[str, Any] = {
                    "at_sec": at_sec,
                    "mode": _normalize_cue_mode(cue.get("mode")),
                }
                raw_slot = cue.get("subject_slot")
                if raw_slot is not None and not isinstance(raw_slot, bool):
                    try:
                        slot_i = int(raw_slot)
                        if (0 <= slot_i <= 9) or (128 <= slot_i <= 132):
                            item["subject_slot"] = slot_i
                    except (TypeError, ValueError):
                        pass
                if "shoulder_view" in cue and cue.get("shoulder_view") is not None:
                    item["shoulder_view"] = bool(cue.get("shoulder_view"))
                cues_out.append(item)
    plan: Dict[str, Any] = {"mode": mode, "reason": reason}
    if cues_out:
        plan["cues"] = cues_out
    return plan


def _default_node_id() -> str:
    return (
        os.environ.get("MASTER_NODE_ID", "").strip()
        or os.environ.get("WORKER_NODE_ID", "").strip()
        or "local"
    )


class DotaCrashError(RenderError):
    """Raised when the Dota 2 client exits unexpectedly."""


class ReplayLoadError(RenderError):
    """Raised when a replay cannot be loaded or never enters in-game footage."""


class NotInGameError(ReplayLoadError):
    """Transient probe error: screen has not transitioned into in-game footage yet."""


class ClipRecordError(RenderError):
    """Raised when capturing or validating a highlight clip fails."""


#: console.log markers indicating the replay definitely failed to load.
_DEMO_CORRUPT_MARKERS = (
    "CDemoFile::Open: couldn't open",
    "Failed to open demo",
    "Could not load demo",
    "Invalid demo file",
    "corrupt demo",
    "Unsupported demo",
)
_DOTA_EXIT_MARKERS = (
    "HostStateRequest::Start(HSR_QUIT)",
    "NETWORK_DISCONNECT_EXITING",
)
_MAX_DIAG_BUNDLES = 10

SCRIPT_DIR = os.environ.get("RENDERER_SCRIPT_DIR", "/opt/renderer")

#: dota_spectator_mode values (verified live, see docs/renderer-env.md §9).
SPEC_MODE_DIRECTED = 0  # directed camera
SPEC_MODE_FREE = 1      # free camera
SPEC_MODE_CHASE = 2     # hero chase: camera follows the hero, observer HUD stays
SPEC_MODE_PLAYER = 3    # player view: the player's own camera + HUD
VIEW_MODE_TO_SPEC: Dict[str, int] = {
    "directed": SPEC_MODE_DIRECTED,
    "free": SPEC_MODE_FREE,
    "hero_chase": SPEC_MODE_CHASE,
    "player_view": SPEC_MODE_PLAYER,
}
#: Minimum clip we bother recording; a shorter one has no footage to grade.
MIN_CLIP_SEC = 3.0
#: Reference resolution the in-game frame-size heuristic was calibrated on.
REF_PIXELS = 1920 * 1080
REF_FLOOR_BYTES = 2_600_000

#: HUD modes (env ``HUD_MODE``): what the recorder leaves on screen.
HUD_MODE_CLEAN = "clean"           # gameplay HUD, replay control panel gone
HUD_MODE_RAW = "raw"               # untouched P0 frame
HUD_MODE_CINEMATIC = "cinematic"   # no panorama at all
HUD_MODES = (HUD_MODE_CLEAN, HUD_MODE_RAW, HUD_MODE_CINEMATIC)

#: Top-right replay control panel geometry on 1920x1080 (docs/renderer-worker.md
#: §6): its collapse chevron and a neutral pointer position used to park the
#: mouse after the click so hover-expand never re-opens the panel.
PANEL_COLLAPSE_CLICK = (1905, 68)
PANEL_PARK_MOUSE = (960, 540)
#: Luma change of the panel-body crop (260x260 @ 1640,40) that means the panel
#: toggled: the panel is a dark translucent box, so collapsing replaces it with
#: the scene — measured delta 42-45 on 1080p probe frames, 12 is a safe floor.
PANEL_TOGGLE_DELTA = 12.0

#: Master-tape v2 contract (strictly conforms to docs/schemas/master.v2.schema.json).
MASTER_SCHEMA_VERSION = 2
MASTER_MANIFEST_NAME = "master.json"
HIGHLIGHTS_SNAPSHOT_NAME = "highlights.snapshot.json"
CLIP_FILE_PATTERN = "clip-%02d.mp4"
_MASTER_CLIP_FILE_RE = re.compile(r"^[a-zA-Z0-9._-]+\.mp4$")
_MASTER_SIG_RE = re.compile(r"^[a-f0-9]{16,64}$")

#: Capture-health observability thresholds (duplicate-frame / effective FPS probe).
#: ``max_dup_run`` counts consecutive duplicate-frame comparisons (a value of ``k``
#: means ``k + 1`` identical frames in a row; ``>= 3`` means at least 4 identical
#: frames in a row, ~50ms+ stutter at 60fps).
CAPTURE_DUP_WARN_RATIO = 0.10
CAPTURE_MAX_DUP_RUN_WARN = 3
CAPTURE_PROBE_TIMEOUT_SEC = 30.0

#: Graphics profile presets applied via VConsole2 before recording clips.
#: ``balanced`` preserves native 1080p resolution (``mat_viewportscale 1.0``)
#: and full spell particle fidelity while disabling heavy GPU post-processing
#: features for integrated GPUs (all 11 ConVars verified against libclient.so).
GRAPHICS_PROFILE_BALANCED = "balanced"
GRAPHICS_PROFILE_ULTRA = "ultra"
GRAPHICS_PROFILE_OFF = "off"
GRAPHICS_PROFILES = (
    GRAPHICS_PROFILE_BALANCED,
    GRAPHICS_PROFILE_ULTRA,
    GRAPHICS_PROFILE_OFF,
)
DEFAULT_GRAPHICS_PROFILE = GRAPHICS_PROFILE_BALANCED
DEFAULT_RENDERER_FPS_MAX = 120
RENDERER_FPS_MAX_MIN_RECOMMENDED = 90
GRAPHICS_READBACK_TIMEOUT_SEC = 2.0
GRAPHICS_READBACK_CVARS: Tuple[str, ...] = (
    "cl_globallight_shadow_mode",
    "dota_cheap_water",
    "r_ssao",
    "fps_max",
)
BALANCED_GRAPHICS_CVARS: Tuple[str, ...] = (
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
)


def renderer_graphics_profile(raw: Optional[str] = None) -> str:
    """Resolve ``RENDERER_GRAPHICS_PROFILE`` (``balanced`` / ``ultra`` / ``off``).

    Unknown values log a warning and fall back to ``"balanced"``.
    """
    value = os.environ.get("RENDERER_GRAPHICS_PROFILE") if raw is None else raw
    if value is None or not str(value).strip():
        return DEFAULT_GRAPHICS_PROFILE
    norm = str(value).strip().lower()
    if norm in GRAPHICS_PROFILES:
        return norm
    log.warning(
        "unknown RENDERER_GRAPHICS_PROFILE=%r (expected %s); falling back to %r",
        value,
        "/".join(GRAPHICS_PROFILES),
        DEFAULT_GRAPHICS_PROFILE,
    )
    return DEFAULT_GRAPHICS_PROFILE


def renderer_fps_max(raw: Optional[Any] = None) -> int:
    """Resolve ``RENDERER_FPS_MAX`` (default ``120``).

    Accepts ``0`` (uncapped) or integers ``>= 90``. An explicit ``60`` emits a
    warning about potential beat-frequency duplicate frames against a 60Hz
    headless Wayland output, while still honoring the user's explicit value.
    Invalid values log a warning and fall back to ``120``.
    """
    value = os.environ.get("RENDERER_FPS_MAX") if raw is None else raw
    if value is None:
        return DEFAULT_RENDERER_FPS_MAX
    if isinstance(value, bool):
        log.warning("invalid RENDERER_FPS_MAX=%r; falling back to %d", value, DEFAULT_RENDERER_FPS_MAX)
        return DEFAULT_RENDERER_FPS_MAX
    text = str(value).strip()
    if not text:
        return DEFAULT_RENDERER_FPS_MAX
    try:
        parsed = int(text)
    except ValueError:
        log.warning("invalid RENDERER_FPS_MAX=%r; falling back to %d", value, DEFAULT_RENDERER_FPS_MAX)
        return DEFAULT_RENDERER_FPS_MAX
    if parsed == 0 or parsed >= RENDERER_FPS_MAX_MIN_RECOMMENDED:
        return parsed
    if parsed == 60:
        log.warning(
            "RENDERER_FPS_MAX=60 可能与 60Hz headless 输出产生拍频/重复帧，建议设为 %d 或 0；仍尊重显式设定",
            DEFAULT_RENDERER_FPS_MAX,
        )
        return parsed
    log.warning(
        "invalid RENDERER_FPS_MAX=%r (expected 0 or >=%d); falling back to %d",
        value,
        RENDERER_FPS_MAX_MIN_RECOMMENDED,
        DEFAULT_RENDERER_FPS_MAX,
    )
    return DEFAULT_RENDERER_FPS_MAX


def graphics_profile_commands(
    profile: Optional[str] = None,
    fps_max: Optional[Any] = None,
) -> List[str]:
    """Build VConsole2 ConVar commands for the configured graphics profile."""
    resolved_profile = renderer_graphics_profile(profile)
    if resolved_profile == GRAPHICS_PROFILE_OFF:
        return []
    resolved_fps = renderer_fps_max(fps_max)
    if resolved_profile == GRAPHICS_PROFILE_ULTRA:
        return ["fps_max %d" % resolved_fps]
    return list(BALANCED_GRAPHICS_CVARS) + ["fps_max %d" % resolved_fps]


def _parse_convar_readback(output: str, cvars: Sequence[str]) -> Dict[str, str]:
    """Extract ``name = value`` pairs from VConsole2 PRNT output."""
    found: Dict[str, str] = {}
    if not output or not cvars:
        return found
    for raw_line in output.splitlines():
        line = raw_line.strip()
        if not line:
            continue
        for cvar in cvars:
            match = re.search(
                r'(?:^|[\s"\'\[\]]|cons|pc_d)' + re.escape(cvar) + r'["\']?\s*=\s*["\']?([^\s"\'()]+)',
                line,
            )
            if match:
                found[cvar] = match.group(1)
    return found


def capture_dup_warn_ratio() -> float:
    """Return duplicate-frame warning ratio threshold (env ``CAPTURE_DUP_WARN_RATIO``, 0.0..1.0)."""
    raw = os.environ.get("CAPTURE_DUP_WARN_RATIO")
    if raw is None or not str(raw).strip():
        return CAPTURE_DUP_WARN_RATIO
    try:
        val = float(raw)
        if math.isfinite(val) and 0.0 <= val <= 1.0:
            return val
    except (TypeError, ValueError):
        pass
    log.warning(
        "invalid CAPTURE_DUP_WARN_RATIO=%r (expected 0.0..1.0); falling back to %.2f",
        raw,
        CAPTURE_DUP_WARN_RATIO,
    )
    return CAPTURE_DUP_WARN_RATIO


def probe_capture_stats(
    video_path: str,
    expected_fps: float = 60.0,
    *,
    duration_sec: Optional[float] = None,
    timeout: float = CAPTURE_PROBE_TIMEOUT_SEC,
) -> Optional[Dict[str, Any]]:
    """Probe master clip frame health via downsampled grayscale ``framemd5``.

    Returns ``{total_frames, dup_frames, dup_ratio, eff_fps, max_dup_run}``, or
    ``None`` when ffmpeg is missing, times out, fails, or produces no frames.
    ``max_dup_run`` is the longest consecutive streak of duplicate-frame
    comparisons (``max_dup_run >= 3`` means at least 4 consecutive identical
    frames, ~50ms+ stutter at 60fps).
    Never raises so observability cannot fail recording or rendering.
    """
    cmd = [
        "ffmpeg", "-hide_banner", "-loglevel", "error",
        "-i", video_path,
        "-map", "0:v:0",
        "-an", "-sn", "-dn",
        "-vf", "scale=64:36,format=gray",
        "-f", "framemd5", "-",
    ]
    try:
        proc = subprocess.run(cmd, capture_output=True, text=True, timeout=timeout)
    except FileNotFoundError:
        log.warning("probe_capture_stats skipped: ffmpeg not found (%s)", video_path)
        return None
    except subprocess.TimeoutExpired:
        log.warning("probe_capture_stats timed out after %.1fs (%s)", timeout, video_path)
        return None
    except (OSError, subprocess.SubprocessError) as exc:
        log.warning("probe_capture_stats failed to run ffmpeg (%s): %s", video_path, exc)
        return None

    if proc.returncode != 0:
        snippet = (proc.stderr or proc.stdout or "")[-400:].strip()
        log.warning(
            "probe_capture_stats ffmpeg exited rc=%d (%s): %s",
            proc.returncode, video_path, snippet,
        )
        return None

    hashes: List[str] = []
    for raw_line in (proc.stdout or "").splitlines():
        line = raw_line.strip()
        if not line or line.startswith("#"):
            continue
        if "," in line:
            parts = [p.strip() for p in line.split(",")]
            if parts[0] != "0":
                continue
            token = parts[-1]
        else:
            token = line.split()[-1].strip()
        if token:
            hashes.append(token)

    total_frames = len(hashes)
    if total_frames == 0:
        log.warning("probe_capture_stats got empty framemd5 output (%s)", video_path)
        return None

    dup_frames = 0
    cur_dup_run = 0
    max_dup_run = 0
    for i in range(1, total_frames):
        if hashes[i] == hashes[i - 1]:
            dup_frames += 1
            cur_dup_run += 1
            if cur_dup_run > max_dup_run:
                max_dup_run = cur_dup_run
        else:
            cur_dup_run = 0

    dup_ratio = 0.0 if total_frames <= 1 else round(dup_frames / max(1, total_frames - 1), 4)

    resolved_dur = duration_sec
    if resolved_dur is None:
        try:
            resolved_dur = float(probe_duration(video_path))
        except Exception:  # noqa: BLE001 - optional duration lookup
            resolved_dur = None

    if resolved_dur is not None and math.isfinite(resolved_dur) and resolved_dur > 0.0:
        eff_fps = round(max(0, total_frames - dup_frames) / resolved_dur, 2)
    else:
        eff_fps = round(float(expected_fps) * (1.0 - dup_ratio), 2)

    return {
        "total_frames": total_frames,
        "dup_frames": dup_frames,
        "dup_ratio": dup_ratio,
        "eff_fps": eff_fps,
        "max_dup_run": max_dup_run,
    }


def parse_size(size: str) -> "Tuple[int, int]":
    """``"1920x1080"`` -> ``(1920, 1080)``."""
    try:
        w, h = size.lower().replace("*", "x").split("x", 1)
        width, height = int(w), int(h)
    except (AttributeError, ValueError) as exc:
        raise ValueError("非法分辨率 %r（应形如 1920x1080）" % (size,)) from exc
    if width <= 0 or height <= 0:
        raise ValueError("非法分辨率 %r" % (size,))
    return width, height


def in_game_floor_bytes(size: str = "1920x1080") -> int:
    """Minimum PNG byte size that counts as an in-game frame for ``size``.

    A rendered 1080p frame is 2.6–3.5 MB while the draft/splash UI stays around
    2.2 MB, so the threshold is a pixel-area ratio of the 1080p calibration —
    720p lands near 1.16 MB instead of never matching the 1080p constant.
    """
    width, height = parse_size(size)
    return max(200_000, int(REF_FLOOR_BYTES * (width * height) / REF_PIXELS))


ProgressFn = Callable[[str, int, str], None]


def _noop_progress(stage: str, pct: int, message: str) -> None:  # pragma: no cover
    log.info("%s %d%% %s", stage, pct, message)


# --------------------------------------------------------------------------- #
# highlights contract
# --------------------------------------------------------------------------- #
@dataclass(frozen=True)
class Clip:
    id: str
    label: str
    start_tick: int
    end_tick: int
    start_sec: float
    end_sec: float
    type: str = ""
    score: float = 0.0
    key_events: Tuple[Dict, ...] = ()
    tags: Tuple[str, ...] = ()
    camera_mode: str = "hero_chase"
    camera: Optional[Dict] = None
    label_cn: str = ""
    summary: str = ""

    @property
    def duration(self) -> float:
        return max(MIN_CLIP_SEC, round(self.end_sec - self.start_sec, 3))

    @property
    def resolved_label_cn(self) -> str:
        explicit = str(self.label_cn or "").strip()
        return explicit if explicit else heroes.clip_label_cn(self.label)

    def relative_peak_events(self) -> List[Dict]:
        """Return clip-relative structured peak events sorted chronologically."""
        events: List[Dict] = []
        for ev in self.key_events:
            if not isinstance(ev, dict):
                continue
            try:
                sec = float(ev["sec"])
            except (KeyError, TypeError, ValueError):
                continue
            rel = round(sec - self.start_sec, 3)
            if rel < 0.0:
                continue
            raw_weight = ev.get("weight")
            weight = 0.0
            if raw_weight is not None and not isinstance(raw_weight, bool):
                try:
                    weight = float(raw_weight)
                except (TypeError, ValueError):
                    weight = 0.0
            item: Dict = {
                "offset": rel,
                "type": str(ev.get("type") or "kill"),
                "role": str(ev.get("role") or "").strip().lower(),
                "weight": weight,
            }
            if ev.get("target"):
                item["target"] = str(ev["target"])
            if ev.get("detail"):
                item["detail"] = str(ev["detail"])
            events.append(item)
        events.sort(key=lambda e: (e["offset"], 0 if e["role"] == "climax" else 1, -e["weight"]))
        return events

    def relative_peak_offsets(self) -> List[float]:
        """Return clip-relative seconds of key hero events (climax / kills prioritized)."""
        climax: List[float] = []
        primary: List[float] = []
        fallback: List[float] = []
        for ev in self.key_events:
            if not isinstance(ev, dict):
                continue
            try:
                sec = float(ev["sec"])
            except (KeyError, TypeError, ValueError):
                continue
            rel = round(sec - self.start_sec, 3)
            if rel < 0.0:
                continue
            role = str(ev.get("role") or "").strip().lower()
            if role == "climax":
                climax.append(rel)
            elif str(ev.get("type") or "") == "assist":
                fallback.append(rel)
            else:
                primary.append(rel)
        if climax:
            return sorted(climax)
        return sorted(primary) if primary else sorted(fallback)


ClipSpec = Clip


@dataclass(frozen=True)
class MatchMeta:
    """Replay identity & optional match stats carried into master manifest/compositor."""
    match_id: int
    steam32_id: int
    player_slot: int
    hero_name: str
    hero_slug: str = ""
    hero_cn: str = ""
    kills: Optional[int] = None
    deaths: Optional[int] = None
    assists: Optional[int] = None
    win: Optional[bool] = None
    match_duration_sec: Optional[float] = None
    analyzer_version: str = ""


def _opt_int(payload: Dict, key: str) -> Optional[int]:
    val = payload.get(key)
    if val is None or isinstance(val, bool):
        return None
    try:
        return int(val)
    except (TypeError, ValueError):
        return None


def _opt_float(payload: Dict, key: str) -> Optional[float]:
    val = payload.get(key)
    if val is None or isinstance(val, bool):
        return None
    try:
        return float(val)
    except (TypeError, ValueError):
        return None


def parse_match_meta(payload: Dict) -> MatchMeta:
    if not isinstance(payload, dict):
        raise ValueError("highlights 不是 JSON 对象")
    try:
        win_raw = payload.get("win")
        raw_slug = str(payload.get("hero_slug") or "").strip()
        raw_name = str(payload.get("hero_name") or "").strip()
        if not raw_name and raw_slug:
            raw_name = raw_slug if raw_slug.startswith("npc_dota_hero_") else ("npc_dota_hero_" + raw_slug)
        resolved_slug = heroes.hero_slug(raw_slug or raw_name)
        kda_tuple = heroes.extract_kda_tuple(payload)
        dur = _opt_float(payload, "duration_sec")
        if dur is None:
            dur = _opt_float(payload, "match_duration_sec")
        return MatchMeta(
            match_id=int(payload["match_id"]),
            steam32_id=int(payload["steam32_id"]),
            player_slot=int(payload.get("player_slot") or 0),
            hero_name=raw_name,
            hero_slug=resolved_slug,
            hero_cn=str(payload.get("hero_cn") or "").strip(),
            kills=kda_tuple[0] if kda_tuple is not None else _opt_int(payload, "kills"),
            deaths=kda_tuple[1] if kda_tuple is not None else _opt_int(payload, "deaths"),
            assists=kda_tuple[2] if kda_tuple is not None else _opt_int(payload, "assists"),
            win=win_raw if isinstance(win_raw, bool) else None,
            match_duration_sec=dur,
            analyzer_version=str(payload.get("analyzer_version") or "").strip(),
        )
    except (KeyError, TypeError, ValueError) as exc:
        raise ValueError("highlights 缺少对局标识: %s" % (exc,)) from exc


def parse_highlights(payload: Dict) -> "tuple[List[Clip], int, int]":
    """Return (clips, spectator_index, tick_rate) from a claim's ``highlights``."""
    if not isinstance(payload, dict):
        raise ValueError("highlights 不是 JSON 对象")
    clips: List[Clip] = []
    for raw in payload.get("clips") or []:
        try:
            raw_ke = raw.get("key_events")
            key_events: List[Dict] = []
            if isinstance(raw_ke, list):
                for item in raw_ke:
                    if isinstance(item, dict) and "sec" in item:
                        try:
                            ke: Dict = {"sec": float(item["sec"]), "type": str(item.get("type") or "kill")}
                            if item.get("target"):
                                ke["target"] = str(item["target"])
                            if item.get("role"):
                                ke["role"] = str(item["role"]).strip().lower()
                            raw_w = item.get("weight")
                            if raw_w is not None and not isinstance(raw_w, bool):
                                try:
                                    ke["weight"] = float(raw_w)
                                except (TypeError, ValueError):
                                    pass
                            if item.get("detail"):
                                ke["detail"] = str(item["detail"])
                            raw_ts = item.get("target_slot")
                            if raw_ts is not None and not isinstance(raw_ts, bool):
                                try:
                                    ke["target_slot"] = int(raw_ts)
                                except (TypeError, ValueError):
                                    pass
                            key_events.append(ke)
                        except (TypeError, ValueError):
                            continue
            raw_tags = raw.get("tags")
            tags: Tuple[str, ...] = ()
            if isinstance(raw_tags, (list, tuple)):
                tags = tuple(
                    str(t).strip()
                    for t in raw_tags
                    if isinstance(t, str) and t.strip()
                )
            camera: Optional[Dict] = None
            camera_mode = "hero_chase"
            raw_cam = raw.get("camera")
            if isinstance(raw_cam, dict):
                cand_mode = str(raw_cam.get("mode") or "").strip().lower()
                camera_mode = cand_mode if cand_mode in VIEW_MODE_TO_SPEC else "hero_chase"
                camera = {"mode": camera_mode}
                if raw_cam.get("reason"):
                    camera["reason"] = str(raw_cam["reason"])
                if isinstance(raw_cam.get("cues"), list):
                    camera["cues"] = list(raw_cam["cues"])
            elif raw.get("camera_mode"):
                cand_mode = str(raw.get("camera_mode") or "").strip().lower()
                camera_mode = cand_mode if cand_mode in VIEW_MODE_TO_SPEC else "hero_chase"
            clip = Clip(
                id=str(raw.get("id") or "clip-%d" % (len(clips) + 1)),
                label=str(raw.get("label") or raw.get("type") or "HIGHLIGHT"),
                start_tick=int(raw["start_tick"]),
                end_tick=int(raw["end_tick"]),
                start_sec=float(raw["start_sec"]),
                end_sec=float(raw["end_sec"]),
                type=str(raw.get("type") or ""),
                score=float(raw.get("score") or 0),
                key_events=tuple(key_events),
                tags=tags,
                camera_mode=camera_mode,
                camera=camera,
                label_cn=str(raw.get("label_cn") or "").strip(),
                summary=str(raw.get("summary") or "").strip(),
            )
        except (KeyError, TypeError, ValueError) as exc:
            raise ValueError("高光片段缺少必需字段: %s (%r)" % (exc, raw)) from exc
        if clip.end_sec <= clip.start_sec:
            raise ValueError("高光片段 %s 的 end_sec 不大于 start_sec" % clip.id)
        clips.append(clip)
    if not clips:
        raise ValueError("highlights.clips 为空，无法录制")
    tick_rate = int(payload.get("tick_rate") or 30)
    slot = int(payload.get("player_slot") or 0)
    return clips, spectator_index(slot), tick_rate


def spectator_index(player_slot: int) -> int:
    """Map an OpenDota ``player_slot`` to the replay's hero index (0..9).

    OpenDota encodes radiant as 0..4 and dire as 128..132; the replay UI (and
    ``dota_spectator_hero_index``) numbers them 0..9 with dire after radiant.
    """
    if 0 <= player_slot < 5:
        return player_slot
    if 128 <= player_slot < 128 + 5:
        return 5 + (player_slot - 128)
    raise ValueError("非法 player_slot: %r" % (player_slot,))


# --------------------------------------------------------------------------- #
# recording command (pure, unit tested)
# --------------------------------------------------------------------------- #
def build_record_cmd(out_path: str, duration: float, *, size: str = "1920x1080",
                     fps: int = 60, bitrate: str = "12M",
                     backend: str = "wayland") -> List[str]:
    """``record.sh`` argv: dual-process (wf-recorder + ffmpeg pulse) capture."""
    return [
        os.path.join(SCRIPT_DIR, "record.sh"),
        "-o", out_path,
        "-d", "%.2f" % duration,
        "-s", size,
        "-r", str(fps),
        "-b", bitrate,
        "--backend", backend,
    ]


# --------------------------------------------------------------------------- #
# small shell helpers
# --------------------------------------------------------------------------- #
class ProcessRegistry:
    """Tracks child processes so a signal/exception can always reap them."""

    def __init__(self) -> None:
        self._procs: List[subprocess.Popen] = []

    def add(self, proc: subprocess.Popen) -> subprocess.Popen:
        self._procs.append(proc)
        return proc

    def run(self, cmd: Sequence[str], *, timeout: Optional[float] = None,
            **kwargs) -> subprocess.CompletedProcess:
        return subprocess.run(cmd, timeout=timeout, **kwargs)

    def popen(self, cmd: Sequence[str], **kwargs) -> subprocess.Popen:
        log.info("spawn: %s", " ".join(cmd))
        return self.add(subprocess.Popen(cmd, **kwargs))

    def terminate_all(self) -> None:
        for proc in self._procs:
            if proc.poll() is None:
                try:
                    proc.terminate()
                except OSError:
                    pass
        deadline = time.monotonic() + 10
        for proc in self._procs:
            while proc.poll() is None and time.monotonic() < deadline:
                time.sleep(0.1)
            if proc.poll() is None:
                try:
                    proc.kill()
                except OSError:
                    pass
        self._procs.clear()


# --------------------------------------------------------------------------- #
# renderer
# --------------------------------------------------------------------------- #
class ReplayRenderer:
    """Records one replay's highlight clips and composes the final MP4."""

    def __init__(self, *, dota2_dir: str = "/data/dota2", outputs_dir: str = "/data/outputs",
                 work_dir: Optional[str] = None, size: str = "1920x1080", fps: int = 60,
                 bitrate: str = "12M", backend: str = "wayland",
                 vconsole_host: str = "127.0.0.1", vconsole_port: int = 29000,
                 vconsole_wait: float = 240.0, template: Optional[Template] = None,
                 template_id: Optional[str] = None, templates_dir: Optional[str] = None,
                 keep_clips: bool = False,
                 clips_dir: str = "/data/clips", force_rerecord: bool = False,
                 hud_mode: str = HUD_MODE_CLEAN,
                 render_options: Optional[Dict] = None,
                 progress: ProgressFn = _noop_progress,
                 diag_dir: Optional[str] = None,
                 startup_retries: int = 1,
                 compose_only: bool = False,
                 node_id: Optional[str] = None,
                 gpu_lock_factory: Optional[Callable[[], Any]] = None,
                 local_master_committer: Optional[Callable[..., Any]] = None,
                 remote_master_fetcher: Optional[Callable[..., bool]] = None,
                 remote_master_publisher: Optional[Callable[..., Any]] = None,
                 dem_resolver: Optional[Callable[[], str]] = None) -> None:
        if hud_mode not in HUD_MODES:
            raise ValueError("非法 HUD_MODE %r（可选 %s）" % (hud_mode, "/".join(HUD_MODES)))
        self.width, self.height = parse_size(size)
        self.dota2_dir = dota2_dir
        self.outputs_dir = outputs_dir
        self.size = size
        self.fps = fps
        self.bitrate = bitrate
        self.backend = backend
        self.vconsole_host = vconsole_host
        self.vconsole_port = vconsole_port
        self.vconsole_wait = vconsole_wait
        # Composition is always template-driven: the caller hands in a Go-resolved
        # Template snapshot (worker) or a template id (probes/tests).
        self.template = template or load_template(
            template_id or default_template_id(), templates_dir)
        self.keep_clips = keep_clips
        self.clips_dir = clips_dir
        self.force_rerecord = force_rerecord
        self.hud_mode = hud_mode
        self.node_id = str(node_id).strip() if node_id else _default_node_id()
        self.render_options = dict(render_options) if isinstance(render_options, dict) else {}
        self.progress = progress
        self.work_dir = work_dir or os.path.join("/tmp", "render-%d" % int(time.time()))
        self.diag_dir = (
            diag_dir if diag_dir is not None else os.environ.get("RENDERER_DIAG_DIR", "")
        )
        self.startup_retries = max(0, int(startup_retries))
        self.procs = ProcessRegistry()
        self._vc: Optional[VConsole2] = None
        self._stopped = False
        self._stop_event = threading.Event()
        self._dota_pid: Optional[int] = None
        self._current_stage = "init"
        self._current_detail = ""
        self._current_job_id = ""
        self._current_match_id: Optional[int] = None
        self._panel_attempted = False
        self._panel_collapsed = False
        self.master_reused = False
        self.recommended_poster_sec: Optional[float] = None
        self._clip_capture_stats: Dict[str, Dict[str, Any]] = {}
        self.supports_scoped_gpu_lock = True
        self.compose_only = bool(compose_only)
        self.gpu_lock_factory = gpu_lock_factory
        self.local_master_committer = local_master_committer
        self.remote_master_fetcher = remote_master_fetcher
        self.remote_master_publisher = remote_master_publisher
        self.dem_resolver = dem_resolver

    # -- lifecycle ---------------------------------------------------------- #
    def stop(self) -> None:
        """Signal handler target: stop everything we spawned, immediately."""
        self._stopped = True
        self._stop_event.set()
        self.procs.terminate_all()
        if self._vc is not None:
            self._vc.close()

    def _check_stopped(self) -> None:
        if self._stopped or self._stop_event.is_set():
            raise RenderCancelledError()

    def _report(self, stage: str, pct: int, message: str) -> None:
        self._current_stage = stage
        self._current_detail = message
        self.progress(stage, pct, message)

    def _console_log_path(self) -> str:
        return os.path.join(self.dota2_dir, "game", "dota", "console.log")

    def _tail_file(self, path: str, max_lines: int = 80) -> List[str]:
        try:
            with open(path, "r", errors="replace") as fh:
                lines = fh.readlines()
            return [line.rstrip("\r\n") for line in lines[-max_lines:]]
        except OSError:
            return []

    def _is_dota_alive(self) -> bool:
        """Return False if we launched a Dota 2 PID and it has already exited."""
        pid = self._dota_pid
        if pid is None:
            return True
        try:
            os.kill(pid, 0)
        except ProcessLookupError:
            return False
        except PermissionError:
            return True
        except OSError:
            return False
        # Guard against zombie processes where kill(pid, 0) still succeeds.
        try:
            with open("/proc/%d/stat" % pid, "r") as fh:
                stat = fh.read()
            rparen = stat.rfind(")")
            if rparen >= 0:
                state = stat[rparen + 2:rparen + 3]
                if state == "Z":
                    return False
        except OSError:
            pass
        return True

    def _close_vc(self) -> None:
        vc, self._vc = self._vc, None
        if vc is not None:
            vc.close()

    def _wrap_vconsole_error(self, exc: Exception, action: str) -> RenderError:
        if isinstance(exc, VConsoleClosedError) or self._stopped or self._stop_event.is_set():
            return RenderCancelledError()
        if not self._is_dota_alive():
            return DotaCrashError(
                "回放客户端在%s过程中意外退出，请重试本任务" % action,
                detail="%s失败（Dota 2 进程 pid=%s 已退出）: %s" % (action, self._dota_pid, exc),
                retryable=True,
            )
        return RenderError(
            "回放控制通道连接中断，自动重连失败，请重试本任务",
            detail="%s失败（VConsole2 %s:%d）: %s"
            % (action, self.vconsole_host, self.vconsole_port, exc),
            retryable=True,
        )

    def _env(self) -> Dict[str, str]:
        env = dict(os.environ)
        if self.backend == "wayland":
            # The renderer image ships DISPLAY=:99, but Dota 2 must talk to
            # Xwayland, and SDL3 would otherwise prefer the (headless) Wayland
            # surface where nothing can inject input.
            env["DISPLAY"] = env.get("XWAYLAND_DISPLAY", ":0")
            env["SDL_VIDEO_DRIVER"] = "x11"
            env.setdefault("WAYLAND_DISPLAY", "wayland-1")
        env.setdefault("XDG_RUNTIME_DIR", "/tmp/xdg-runtime")
        env.setdefault("PULSE_SERVER", "unix:/tmp/pulse-native")
        return env

    def _launch_dota(self, dem_path: str) -> None:
        self._check_stopped()
        self._dota_pid = None
        cmd = [os.path.join(SCRIPT_DIR, "launch-dota2.sh"), "-m", dem_path, "-s", self.size]
        log.info("launching Dota 2: %s", " ".join(cmd))
        try:
            proc = subprocess.run(cmd, env=self._env(), capture_output=True, text=True,
                                  timeout=self.vconsole_wait)
        except subprocess.TimeoutExpired as exc:
            raise ReplayLoadError(
                "回放客户端启动超时，请稍后重试",
                detail="launch-dota2.sh 启动超时（%.0fs）" % self.vconsole_wait,
                retryable=True,
            ) from exc
        if proc.returncode != 0:
            snippet = (proc.stderr or proc.stdout or "")[-800:].strip()
            raise DotaCrashError(
                "回放客户端启动失败，请稍后重试",
                detail="Dota 2 启动失败 (rc=%d): %s" % (proc.returncode, snippet),
                retryable=True,
            )
        lines = [line.strip() for line in (proc.stdout or "").splitlines() if line.strip()]
        for line in reversed(lines):
            if line.isdigit():
                self._dota_pid = int(line)
                break
        log.info("dota2 up: pid=%s stdout=%s", self._dota_pid, lines[-1:])

    def _stop_dota(self) -> None:
        self._dota_pid = None
        subprocess.run(["pkill", "-x", "dota2"], check=False)
        for _ in range(40):
            if subprocess.run(["pgrep", "-x", "dota2"], capture_output=True).returncode != 0:
                break
            time.sleep(0.25)
        subprocess.run(["pkill", "-9", "-x", "dota2"], check=False)
        subprocess.run(["pkill", "-x", "wf-recorder"], check=False)

    # -- replay control ----------------------------------------------------- #
    def _inspect_console_fatal(self, content: str) -> Optional[RenderError]:
        for pat in _DEMO_CORRUPT_MARKERS:
            if pat in content:
                return ReplayLoadError(
                    "回放文件无法加载（可能已损坏或与当前客户端版本不兼容）",
                    detail="console.log 命中回放错误特征 %r" % pat,
                    retryable=False,
                )
        for pat in _DOTA_EXIT_MARKERS:
            if pat in content:
                return DotaCrashError(
                    "回放客户端加载时意外退出，请重试本任务",
                    detail="console.log 命中退出特征 %r" % pat,
                    retryable=True,
                )
        return None

    def _wait_console_marker(self, marker: str, timeout: float = 300.0) -> bool:
        """Wait for a ``-condebug`` console.log marker (client-side, file backed).

        Fails fast when Dota 2 exits, a fatal demo error is logged, or stop() is
        signalled instead of stalling for the full 300s timeout.
        """
        path = self._console_log_path()
        deadline = time.monotonic() + timeout
        while True:
            self._check_stopped()
            content = ""
            try:
                with open(path, "r", errors="replace") as fh:
                    content = fh.read()
            except OSError:
                pass
            if marker in content:
                return True
            fatal = self._inspect_console_fatal(content)
            if fatal is not None:
                raise fatal
            if not self._is_dota_alive():
                # Re-read once in case Dota 2 flushed a final marker/error before exit.
                try:
                    with open(path, "r", errors="replace") as fh:
                        content = fh.read()
                except OSError:
                    pass
                if marker in content:
                    return True
                fatal = self._inspect_console_fatal(content)
                if fatal is not None:
                    raise fatal
                raise DotaCrashError(
                    "回放客户端加载时异常退出，可能是录像版本不兼容或环境异常，请稍后重试",
                    detail="等待 %s 期间 Dota 2 进程 (pid=%s) 已退出" % (marker, self._dota_pid),
                    retryable=True,
                )
            remaining = deadline - time.monotonic()
            if remaining <= 0:
                return False
            if self._stop_event.wait(min(1.0, remaining)):
                raise RenderCancelledError()

    def _grim(self, path: str) -> int:
        subprocess.run(["grim", "-o", os.environ.get("RENDERER_WAYLAND_OUTPUT", "HEADLESS-1"),
                        path], env=self._env(), capture_output=True)
        try:
            return os.path.getsize(path)
        except OSError:
            return 0

    def _in_game_frame(self) -> int:
        return self._grim(os.path.join(self.work_dir, "probe.png"))

    def _dismiss_broadcaster(self) -> None:
        """Pre-game broadcast/audio modal: harmless to click, needed if it lingers."""
        subprocess.run(["xdotool", "mousemove", "965", "465", "click", "1"],
                       env=self._env(), capture_output=True, timeout=15)

    def prepare_replay(self, spectator_index: int) -> None:
        """Wait for the replay to load, then connect VConsole2 and lock the camera."""
        self._check_stopped()
        self._report("loading_replay", 15, "等待回放加载（PregameHud）")
        if not self._wait_console_marker("PregameHud", timeout=300):
            log.warning("PregameHud marker not seen within timeout; continuing to VConsole2")
        self._check_stopped()
        self._report("loading_replay", 20, "连接回放控制通道（VConsole2）")
        try:
            vc = VConsole2(
                self.vconsole_host,
                self.vconsole_port,
                is_alive=self._is_dota_alive,
                stop_event=self._stop_event,
            ).connect(wait_seconds=self.vconsole_wait)
            self._vc = vc
            if hasattr(vc, "ping"):
                if not vc.ping(timeout=3.0):
                    log.warning("VConsole2 initial ping did not echo within 3s; continuing")
            self._check_stopped()
            self._report("loading_replay", 23, "初始化观战视角与界面配置")
            # Observer hygiene + deterministic camera: kill the auto-director so the
            # hero-chase camera we select stays put, and drop the chat feed.
            vc.send_all(["tv_nochat 1", "spec_autodirector 0"])
            self.apply_graphics_profile()
            self.follow_player(spectator_index)
            self.apply_hud_mode()
        except RenderError:
            raise
        except (VConsoleError, OSError) as exc:
            raise self._wrap_vconsole_error(exc, "初始化回放控制") from exc

    def apply_graphics_profile(
        self,
        *,
        readback_timeout: float = GRAPHICS_READBACK_TIMEOUT_SEC,
    ) -> Dict[str, str]:
        """Apply iGPU-friendly graphics & fps_max ConVars via VConsole2 and log readback.

        Any VConsole2 send/readback failure or unsupported mock VConsole is
        logged as a warning and never blocks or fails recording.
        """
        profile = renderer_graphics_profile()
        if profile == GRAPHICS_PROFILE_OFF:
            log.info("graphics_profile=off: skipping graphics & fps_max ConVars")
            return {}
        cmds = graphics_profile_commands(profile=profile)
        vc = self._vc
        if vc is None:
            log.warning("apply_graphics_profile skipped: VConsole2 not connected (profile=%s)", profile)
            return {}
        try:
            if callable(getattr(vc, "send_all", None)):
                vc.send_all(cmds)
            else:
                for cmd in cmds:
                    vc.send(cmd)
        except Exception as exc:  # noqa: BLE001 - graphics preset must never fail recording
            log.warning(
                "apply_graphics_profile send failed (profile=%s, non-fatal): %s",
                profile,
                exc,
            )
            return {}
        log.info("applied graphics_profile=%s (%d ConVars): %s", profile, len(cmds), "; ".join(cmds))

        if not (callable(getattr(vc, "mark", None)) and callable(getattr(vc, "text_since", None))):
            log.warning(
                "graphics profile readback unsupported on %s (profile=%s, non-fatal)",
                type(vc).__name__,
                profile,
            )
            return {}

        readback: Dict[str, str] = {}
        try:
            sentinel = "__gfx_readback_%d" % int(time.monotonic() * 1000)
            mark = vc.mark()
            query_cmds = list(GRAPHICS_READBACK_CVARS) + ["echo %s" % sentinel]
            if callable(getattr(vc, "send_all", None)):
                vc.send_all(query_cmds)
            else:
                for cmd in query_cmds:
                    vc.send(cmd)
            deadline = time.monotonic() + max(0.0, float(readback_timeout))
            raw_out = ""
            reached_sentinel = False
            while True:
                raw_out, _ = vc.text_since(mark)
                if sentinel in raw_out:
                    reached_sentinel = True
                    break
                if self._stopped or self._stop_event.is_set():
                    break
                remaining = deadline - time.monotonic()
                if remaining <= 0:
                    break
                time.sleep(min(0.05, remaining))
            readback = _parse_convar_readback(raw_out, GRAPHICS_READBACK_CVARS)
            if readback:
                summary = " ".join(
                    "%s=%s" % (name, readback[name])
                    for name in GRAPHICS_READBACK_CVARS
                    if name in readback
                )
                log.info("graphics profile readback (profile=%s): %s", profile, summary)
            missing = [name for name in GRAPHICS_READBACK_CVARS if name not in readback]
            if missing or not reached_sentinel:
                log.warning(
                    "graphics profile readback incomplete (profile=%s, sentinel=%s, missing=%s)",
                    profile,
                    reached_sentinel,
                    missing,
                )
        except Exception as exc:  # noqa: BLE001 - readback failure must never fail recording
            log.warning(
                "graphics profile readback failed (profile=%s, non-fatal): %s",
                profile,
                exc,
            )
        return readback

    def apply_hud_mode(self) -> None:
        """Shape the on-screen HUD according to ``self.hud_mode`` (see docs)."""
        if self._vc is None:
            raise RuntimeError("VConsole2 未连接")
        if self.hud_mode == HUD_MODE_RAW:
            log.info("hud_mode=raw: 保持 P0 原始画面")
            return
        if self.hud_mode == HUD_MODE_CINEMATIC:
            self._vc.send_all(["sv_cheats 1", "r_drawpanorama 0", "dota_hide_cursor 1"])
            log.info("hud_mode=cinematic: r_drawpanorama 0 + dota_hide_cursor 1")
            return
        # clean: keep the gameplay HUD; the replay panel is collapsed once the
        # replay is on screen (collapse_replay_panel) and only then the cursor
        # is hidden. Sending ``dota_hide_cursor 1`` here — before the replay
        # starts — makes the panel ignore mouse clicks afterwards (measured:
        # with the cursor pre-hidden the collapse click is silently dropped).
        log.info("hud_mode=clean: 对局内折叠回放面板 + 隐藏指针（见 collapse_replay_panel）")

    @staticmethod
    def clean_mode_commands() -> List[str]:
        """Commands sent at prepare time for ``clean``.

        Empty on purpose: the panel collapse is an in-game gesture (not a
        console command) and pre-hiding the cursor breaks it.
        """
        return []

    def _panel_luma(self) -> Optional[float]:
        """Mean luma (YAVG) of the panel-body crop in the top-right corner.

        The replay panel is a dark translucent box over the scene, so its
        absolute luma depends on what is behind it — the *delta* across a click
        is the reliable signal (expanded panel hides the scene: delta >> 12).
        Returns ``None`` when the probe could not be read.
        """
        path = os.path.join(self.work_dir, "panel.png")
        self._grim(path)
        try:
            out = subprocess.run(
                ["ffmpeg", "-hide_banner", "-i", path, "-vf",
                 "crop=260:260:1640:40,signalstats,metadata=print:file=-",
                 "-f", "null", "-"],
                capture_output=True, text=True, timeout=60).stdout
        except (OSError, subprocess.SubprocessError):
            return None
        m = re.search(r"YAVG=([0-9.]+)", out or "")
        return float(m.group(1)) if m else None

    def _hide_cursor(self) -> None:
        """Hide the in-game pointer once the panel is collapsed.

        Sent only after the collapse click: pre-hiding the cursor makes the
        replay panel ignore mouse clicks (measured live). The recorder never
        captures the pointer anyway (wlr-screencopy), so this only keeps the
        on-screen state clean.
        """
        if self._vc is None:
            return
        try:
            self._vc.send("dota_hide_cursor 1")
        except Exception as exc:  # noqa: BLE001 - cosmetic, never fail a render
            log.warning("dota_hide_cursor 1 failed: %s", exc)

    def collapse_replay_panel(self) -> bool:
        """Collapse the top-right replay control panel (clean HUD mode).

        No convar hides that panel: the full client ``cvarlist`` (2639 entries)
        has no replay/spectator/dvr HUD toggle — ``r_drawpanorama 0`` is the only
        UI switch and it also removes the gameplay HUD. So ``clean`` uses the
        panel's own collapse chevron, clicked with xdotool once per game, and
        parks the pointer mid-screen so hover-expand never re-opens it. After the
        click only the tiny close ``X`` + ``<<`` glyphs remain in the corner.

        The click is sent exactly once per game: ``_panel_attempted`` is set
        before the click, so a second call (e.g. for the next clip) returns
        immediately even when the luma check could not confirm the collapse —
        the same point is the ``<<`` expand glyph once collapsed, so a retry
        could re-open the panel. ``_panel_collapsed`` records only a confirmed
        collapse. The result is verified by comparing the panel-body luma
        before/after (the panel is translucent, so absolute luma is
        scene-dependent). The cursor is hidden only after the collapse — with
        ``dota_hide_cursor 1`` sent before the replay starts the panel ignores
        mouse clicks (measured live).
        """
        if self.hud_mode != HUD_MODE_CLEAN or self._panel_attempted:
            return False
        self._panel_attempted = True
        cx, cy = PANEL_COLLAPSE_CLICK
        px, py = PANEL_PARK_MOUSE
        before = self._panel_luma()
        subprocess.run(["xdotool", "mousemove", str(cx), str(cy)],
                       env=self._env(), capture_output=True, timeout=15)
        time.sleep(0.35)          # let the hover state settle before clicking
        subprocess.run(["xdotool", "click", "1"],
                       env=self._env(), capture_output=True, timeout=15)
        time.sleep(0.6)
        subprocess.run(["xdotool", "mousemove", str(px), str(py)],
                       env=self._env(), capture_output=True, timeout=15)
        time.sleep(1.4)           # the panel slides away over ~1 s
        after = self._panel_luma()
        if before is not None and after is not None and abs(after - before) >= PANEL_TOGGLE_DELTA:
            self._panel_collapsed = True
            self._hide_cursor()
            log.info("replay control panel collapsed (chevron %d,%d, luma %.1f -> %.1f, "
                     "pointer parked %d,%d)", cx, cy, before, after, px, py)
            return True
        log.warning("replay control panel collapse NOT confirmed (luma %s -> %s); "
                    "not clicking again to avoid re-expanding", before, after)
        return False

    def follow_player(self, spectator_index: int, mode: int = SPEC_MODE_CHASE) -> None:
        if self._vc is None:
            raise RuntimeError("VConsole2 未连接")
        self._vc.send_all([
            "dota_spectator_hero_index %d" % spectator_index,
            "dota_spectator_mode %d" % mode,
            "dota_spectator_shoulder_view 0",
        ])
        log.info("camera locked on hero index %d (mode %d)", spectator_index, mode)

    def wait_in_game(self, timeout: float = 15.0,
                     floor_bytes: Optional[int] = None) -> int:
        """Wait until two consecutive captures look like in-game footage.

        ``floor_bytes`` defaults to :func:`in_game_floor_bytes` for ``self.size``
        so 720p and 1080p both work (the old 2.6 MB constant never matched 720p).
        """
        floor = in_game_floor_bytes(self.size) if floor_bytes is None else floor_bytes
        deadline = time.monotonic() + timeout
        prev = 0
        while time.monotonic() < deadline:
            self._check_stopped()
            if not self._is_dota_alive():
                raise DotaCrashError(
                    "回放客户端在等待对局画面时意外退出，请重试本任务",
                    detail="wait_in_game 期间 Dota 2 (pid=%s) 已退出" % self._dota_pid,
                    retryable=True,
                )
            size = self._in_game_frame()
            # Two consecutive frames above the in-game PNG floor suffice; using a
            # tight 2% size-diff check stalled for 10+ seconds during teamfight
            # spell explosions while the unpaused replay drifted far past seek_tick.
            if prev >= floor and size >= floor:
                return size
            prev = size
            if self._stop_event.wait(0.5):
                raise RenderCancelledError()
        raise NotInGameError(
            "等待回放进入对局画面超时，请稍后重试",
            detail="回放画面未进入对局（最后一帧 %d 字节）" % prev,
            retryable=True,
        )

    def seek(self, tick: int, attempts: int = 8) -> None:
        """Jump to ``tick`` and wait until the replay actually shows the game.

        ``demo_gototick`` is accepted by the demo player while the client is
        still booting, and a *paused* demo keeps painting the pre-game draft HUD
        even after the skip lands (`Demo Skipping finished at tick N` in
        console.log). So: keep the demo playing while jumping, poll the captured
        frame until it is in-game footage, then snap back to ``tick`` and freeze
        immediately so ``wait_in_game`` polling never introduces multi-second
        clock drift between ``clip.start_sec`` and ``clip-XX.mp4`` ``t=0``.
        """
        if self._vc is None:
            raise RuntimeError("VConsole2 未连接")
        target_tick = max(0, int(tick))
        last_err: Optional[str] = None
        for attempt in range(1, attempts + 1):
            self._check_stopped()
            if not self._is_dota_alive():
                raise DotaCrashError(
                    "回放客户端在定位片段时意外退出，请重试本任务",
                    detail="seek tick=%d 前 Dota 2 (pid=%s) 已退出" % (target_tick, self._dota_pid),
                    retryable=True,
                )
            try:
                self._vc.send_all(["demo_timescale 1", "demo_resume"])
                time.sleep(0.2)
                self._vc.send("demo_gototick %d" % target_tick)
                time.sleep(1.0)
            except (VConsoleError, OSError) as exc:
                raise self._wrap_vconsole_error(exc, "定位回放进度") from exc
            try:
                self.wait_in_game(timeout=12.0)
            except (RenderCancelledError, DotaCrashError, VConsoleError):
                raise
            except RuntimeError as exc:
                last_err = str(exc)
                log.info("seek attempt %d/%d for tick %d not in-game yet", attempt, attempts, target_tick)
                self._dismiss_broadcaster()
                if self._stop_event.wait(1.0):
                    raise RenderCancelledError()
                continue
            # Precision snap-back: wait_in_game ran while unpaused (1.5–12s drift);
            # now that shaders/in-game HUD are live, snap cleanly back to target_tick
            # and pause within ~0.35s so clip-XX.mp4 t=0 aligns with clip.start_sec!
            try:
                self._vc.send("demo_gototick %d" % target_tick)
                time.sleep(0.35)
                self._vc.send("demo_pause")
                time.sleep(0.35)
            except (VConsoleError, OSError) as exc:
                raise self._wrap_vconsole_error(exc, "校准回放进度") from exc
            if attempt > 1:
                log.info("seek to tick %d succeeded on attempt %d", target_tick, attempt)
            return
        raise ReplayLoadError(
            "回放未能进入对局画面，请稍后重试",
            detail="无法跳到 tick %d（%d 次尝试仍停在选人/加载画面）: %s"
            % (target_tick, attempts, last_err),
            retryable=True,
        )

    def record_clip(self, clip: Clip, spectator_index: int, index: int,
                    total: int) -> str:
        """Seek to the clip and capture it with the dual-process recorder."""
        self._check_stopped()
        base = 25 + int(60 * (index - 1) / max(1, total))
        self._report("recording_clip", base,
                     "录制第 %d/%d 段 %s (tick %d)" % (index, total, clip.label, clip.start_tick))
        # Pre-roll 1.5s before clip.start_tick so Dota 2 finishes streaming
        # shaders/particles after demo_gototick before wf-recorder starts
        # capturing (avoids frame-rate dips in the first few seconds).
        preroll_sec = 1.5 if clip.start_tick > 60 else 0.5
        seek_tick = max(0, clip.start_tick - int(round(preroll_sec * 30))) if clip.start_tick > 60 else clip.start_tick
        self.seek(seek_tick)
        spec_mode = VIEW_MODE_TO_SPEC.get(clip.camera_mode, SPEC_MODE_CHASE)
        try:
            self.follow_player(spectator_index, mode=spec_mode)
        except (VConsoleError, OSError) as exc:
            raise self._wrap_vconsole_error(exc, "锁定观战视角") from exc
        self.collapse_replay_panel()
        out = os.path.join(self.work_dir, "%s-%02d.mp4" % (clip.id, index))
        cmd = build_record_cmd(out, clip.duration, size=self.size, fps=self.fps,
                               bitrate=self.bitrate, backend=self.backend)
        log.info("capturing %.2fs -> %s (preroll=%.1fs)", clip.duration, out, preroll_sec)
        # Unpause BEFORE the capture starts: a paused replay paints the big
        # "PLAYBACK PAUSED" banner, and that banner would land in the clip.
        # Subtract the ~0.35s snap settle already consumed in seek() so t=0 of
        # the recorded MP4 lands squarely on clip.start_tick (±0.25s).
        if self._vc is not None:
            try:
                self._vc.send_all(["demo_timescale 1", "demo_resume"])
            except (VConsoleError, OSError) as exc:
                raise self._wrap_vconsole_error(exc, "恢复回放播放") from exc
        time.sleep(max(0.25, preroll_sec - 0.35))
        proc = self.procs.popen(cmd, env=self._env(), stdout=subprocess.PIPE,
                                stderr=subprocess.STDOUT, text=True)
        cue_stop = threading.Event()
        cue_thread: Optional[threading.Thread] = None
        raw_cues = clip.camera.get("cues") if isinstance(clip.camera, Mapping) else None
        scheduled_cues = (
            schedule_camera_cues(raw_cues, clip.duration)
            if (self._vc is not None and camera_cues_enabled() and raw_cues)
            else []
        )
        if scheduled_cues and self._vc is not None:
            vc_ref = self._vc

            def _run_camera_cues() -> None:
                t0 = time.monotonic()
                for cue in scheduled_cues:
                    wait_s = cue["at_sec"] - (time.monotonic() - t0)
                    if wait_s > 0:
                        if cue_stop.wait(wait_s) or self._stop_event.is_set():
                            return
                    if cue_stop.is_set() or self._stop_event.is_set():
                        return
                    if hasattr(proc, "poll") and proc.poll() is not None:
                        return
                    cmds = build_camera_cue_commands(cue)
                    try:
                        vc_ref.send_all(cmds)
                        log.info("clip %d camera cue @ %.2fs -> %s", index, cue["at_sec"], cmds)
                    except Exception as exc:  # noqa: BLE001 - cue errors must never fail recording
                        log.warning(
                            "clip %d camera cue @ %.2fs failed (non-fatal): %s",
                            index, cue["at_sec"], exc,
                        )

            cue_thread = threading.Thread(target=_run_camera_cues, name="camera-cues", daemon=True)
            cue_thread.start()
        try:
            stdout, _ = proc.communicate(timeout=clip.duration + 180)
        except subprocess.TimeoutExpired as exc:
            proc.kill()
            raise ClipRecordError(
                "第 %d 段高光录制超时，请重试本任务" % index,
                detail="第 %d 段录制超时（%.0fs）" % (index, clip.duration + 180),
                retryable=False,
            ) from exc
        finally:
            cue_stop.set()
            if cue_thread is not None:
                cue_thread.join(timeout=2.0)
        self._check_stopped()
        if proc.returncode != 0:
            raise ClipRecordError(
                "第 %d 段高光录制异常中断，请重试本任务" % index,
                detail="第 %d 段录制失败 (rc=%d): %s"
                % (index, proc.returncode, (stdout or "")[-800:]),
                retryable=False,
            )
        if self._vc is not None:
            try:
                self._vc.send("demo_pause")
            except (VConsoleError, OSError) as exc:
                log.warning("post-clip demo_pause failed (non-fatal if clip ok): %s", exc)
        if not os.path.exists(out) or os.path.getsize(out) < 64 * 1024:
            raise ClipRecordError(
                "第 %d 段高光未生成有效视频，请重试本任务" % index,
                detail="第 %d 段没有产出可用视频 (%s)" % (index, out),
                retryable=False,
            )
        got = probe_duration(out)
        if got < clip.duration * 0.6:
            raise ClipRecordError(
                "第 %d 段高光录制时长不足，请重试本任务" % index,
                detail="第 %d 段时长不足: %.2fs < %.2fs" % (index, got, clip.duration),
                retryable=False,
            )
        try:
            stats = probe_capture_stats(out, expected_fps=float(self.fps), duration_sec=got)
        except Exception as exc:  # noqa: BLE001 - observability must never fail recording
            log.warning("clip %d probe_capture_stats unexpected error (non-fatal): %s", index, exc)
            stats = None
        if stats is not None:
            self._clip_capture_stats[out] = stats
            self._clip_capture_stats[clip.id] = stats
            log.info(
                "clip %d capture_stats: frames=%d dup=%d (%.1f%%) eff_fps=%.1f max_dup_run=%d",
                index,
                stats["total_frames"],
                stats["dup_frames"],
                stats["dup_ratio"] * 100.0,
                stats["eff_fps"],
                stats["max_dup_run"],
            )
            warn_ratio = capture_dup_warn_ratio()
            if stats["dup_ratio"] > warn_ratio or stats["max_dup_run"] >= CAPTURE_MAX_DUP_RUN_WARN:
                log.warning(
                    "clip %d high duplicate frames: dup_ratio=%.1f%% (threshold=%.1f%%) "
                    "max_dup_run=%d (%d identical frames in a row, threshold>=%d) eff_fps=%.1f/%s (%s)",
                    index,
                    stats["dup_ratio"] * 100.0,
                    warn_ratio * 100.0,
                    stats["max_dup_run"],
                    stats["max_dup_run"] + 1 if stats["max_dup_run"] > 0 else 1,
                    CAPTURE_MAX_DUP_RUN_WARN,
                    stats["eff_fps"],
                    self.fps,
                    out,
                )
        else:
            self._clip_capture_stats.pop(out, None)
            self._clip_capture_stats.pop(clip.id, None)
        log.info("clip %d ok: %.2fs %s", index, got, out)
        return out

    # -- composition -------------------------------------------------------- #
    def compose(self, clip_paths: Sequence[str], labels: Sequence[str], out_path: str,
                meta: Optional[MatchMeta] = None,
                render_options: Optional[Dict] = None,
                clip_events: Optional[Sequence[Sequence[Any]]] = None,
                clip_specs: Optional[Sequence[Any]] = None) -> str:
        """Compose the final MP4 through the declarative template engine."""
        opts = render_options if render_options is not None else self.render_options
        quality = (str(opts.get("quality") or "").strip()
                   if isinstance(opts, dict) else "") or compositor.QUALITY_SOCIAL
        self.progress("compositing", 90, "模板 %s 合成 %d 段（画质=%s）"
                      % (self.template.id, len(clip_paths), quality))
        plan_meta: Dict[str, Any] = {}
        extra_kw: Dict[str, Any] = {}
        if clip_specs is not None and _accepts_kwarg(compositor.compose_template, "clip_specs"):
            extra_kw["clip_specs"] = clip_specs
        if _accepts_kwarg(compositor.compose_template, "plan_out"):
            extra_kw["plan_out"] = plan_meta
        compositor.compose_template(
            self.template, list(clip_paths), list(labels), out_path,
            meta=meta, work_dir=self.work_dir, quality=quality,
            render_options=opts, clip_events=clip_events, timeout=3600.0,
            **extra_kw)
        rec_poster = plan_meta.get("recommended_poster_sec")
        self.recommended_poster_sec = float(rec_poster) if rec_poster is not None else None
        log.info("compose done: template=%s quality=%s duration=%.2fs -> %s",
                 self.template.id, quality, probe_duration(out_path), out_path)
        return out_path

    # -- master tape v2: clean clips + master.json + highlights.snapshot.json #
    def master_dir(self, meta: MatchMeta) -> str:
        return os.path.join(self.clips_dir, "%d_%d" % (meta.match_id, meta.steam32_id))

    def recorder_profile(self, override: Optional[Mapping[str, Any]] = None) -> Dict[str, Any]:
        if isinstance(override, Mapping):
            return build_recorder_profile(
                int(override.get("width") or self.width),
                int(override.get("height") or self.height),
                int(override.get("fps") or self.fps),
                str(override.get("hud_mode") or self.hud_mode),
                str(override.get("graphics_profile") or ""),
            )
        return build_recorder_profile(self.width, self.height, int(self.fps), self.hud_mode)

    def load_master(
        self,
        master_dir: str,
        clips: Sequence[Clip],
        *,
        expected_signature: str = "",
        expected_profile: Optional[Mapping[str, Any]] = None,
    ) -> Optional[List[str]]:
        """Return the master clip paths when ``master_dir`` holds a reusable v2 tape.

        Strictly checks ``master.json`` (``schema_version == 2``), Go-issued
        ``signature`` (when provided), ``recorder_profile`` (width/height/fps/hud_mode),
        per-clip ``start_tick``/``end_tick``/``camera`` (without positional ``clip.id``),
        and non-empty ``clip-*.mp4`` files on disk.
        """
        try:
            with open(os.path.join(master_dir, MASTER_MANIFEST_NAME), "r", encoding="utf-8") as fh:
                manifest = json.load(fh)
        except (OSError, ValueError):
            return None
        if not isinstance(manifest, dict):
            return None
        if manifest.get("schema_version") != MASTER_SCHEMA_VERSION:
            return None

        sig_want = str(expected_signature or "").strip()
        if sig_want:
            sig_got = str(manifest.get("signature") or "").strip()
            if sig_got != sig_want:
                return None

        raw_prof = manifest.get("recorder_profile")
        if not isinstance(raw_prof, Mapping):
            return None
        try:
            raw_fps = raw_prof.get("fps")
            raw_w = raw_prof.get("width")
            raw_h = raw_prof.get("height")
            if any(isinstance(v, bool) or v is None for v in (raw_fps, raw_w, raw_h)):
                return None
            got_prof = build_recorder_profile(
                int(raw_w),
                int(raw_h),
                int(raw_fps),
                str(raw_prof.get("hud_mode") or ""),
                str(raw_prof.get("graphics_profile") or ""),
            )
        except (TypeError, ValueError):
            return None
        want_prof = self.recorder_profile(expected_profile)
        if recorder_profile_hash(got_prof) != recorder_profile_hash(want_prof):
            return None

        entries = manifest.get("clips")
        if not isinstance(entries, list) or len(entries) != len(clips):
            return None
        paths: List[str] = []
        for entry, clip in zip(entries, clips):
            if not isinstance(entry, dict):
                return None
            try:
                same_ticks = (
                    int(entry["start_tick"]) == clip.start_tick
                    and int(entry["end_tick"]) == clip.end_tick
                )
            except (KeyError, TypeError, ValueError):
                return None
            if not same_ticks:
                return None
            saved_cam = entry.get("camera")
            if not isinstance(saved_cam, Mapping):
                return None
            saved_mode = _normalize_cue_mode(saved_cam.get("mode"))
            if saved_mode != clip.camera_mode:
                return None
            saved_raw_cues = saved_cam.get("cues")
            want_raw_cues = clip.camera.get("cues") if isinstance(clip.camera, Mapping) else None
            if normalize_camera_cues(saved_raw_cues) != normalize_camera_cues(want_raw_cues):
                return None
            name = os.path.basename(str(entry.get("file") or ""))
            if not name or not _MASTER_CLIP_FILE_RE.match(name):
                return None
            path = os.path.join(master_dir, name)
            if not os.path.isfile(path) or os.path.getsize(path) <= 0:
                return None
            paths.append(path)
        return paths

    def persist_master(
        self,
        master_dir: str,
        clips: Sequence[Clip],
        clip_paths: Sequence[str],
        meta: MatchMeta,
        tick_rate: int,
        capture_stats: Optional[Sequence[Optional[Mapping[str, Any]]]] = None,
        *,
        signature: str = "",
        recorder_profile: Optional[Mapping[str, Any]] = None,
        recorder_profile_hash_override: str = "",
        highlights_snapshot: Optional[Mapping[str, Any]] = None,
        storage_backend: str = "local",
        node_id: str = "",
    ) -> List[str]:
        """Publish clean clips + ``highlights.snapshot.json`` + ``master.json`` v2 atomically.

        All clip MP4 files are fsynced first, then ``highlights.snapshot.json``
        is written atomically, and ``master.json`` (conforming strictly to
        ``docs/schemas/master.v2.schema.json``) is committed LAST via ``fsync``
        + ``os.replace`` so readers never observe a half-written tape.
        """
        if len(clips) != len(clip_paths):
            raise ValueError("clips 与录制产物数量不一致")
        os.makedirs(master_dir, exist_ok=True)
        entries: List[Dict[str, Any]] = []
        published: List[str] = []
        for i, (clip, src) in enumerate(zip(clips, clip_paths), start=1):
            name = CLIP_FILE_PATTERN % i
            dst = os.path.join(master_dir, name)
            tmp = dst + ".tmp"
            try:
                if os.path.exists(tmp):
                    os.unlink(tmp)
                os.link(src, tmp)
                with open(tmp, "rb") as sync_fh:
                    os.fsync(sync_fh.fileno())
            except OSError:
                with open(src, "rb") as fin, open(tmp, "wb") as fout:
                    shutil.copyfileobj(fin, fout, length=1 << 20)
                    fout.flush()
                    os.fsync(fout.fileno())
            clip_sha = _file_sha256(tmp)
            os.replace(tmp, dst)
            published.append(dst)
            dur = round(float(probe_duration(dst)), 3)
            if dur <= 0.0:
                dur = round(max(0.001, clip.duration), 3)
            entry: Dict[str, Any] = {
                "file": name,
                "start_tick": int(clip.start_tick),
                "end_tick": int(clip.end_tick),
                "duration_sec": dur,
                "sha256": clip_sha,
                "camera": _sanitize_camera_plan(clip),
            }
            if capture_stats is not None:
                clip_stats: Optional[Mapping[str, Any]] = (
                    capture_stats[i - 1] if (i - 1) < len(capture_stats) else None
                )
            else:
                clip_stats = self._clip_capture_stats.get(src)
                if clip_stats is None:
                    clip_stats = self._clip_capture_stats.get(clip.id)
            if isinstance(clip_stats, Mapping):
                entry["capture_stats"] = {
                    "total_frames": int(clip_stats["total_frames"]),
                    "dup_frames": int(clip_stats["dup_frames"]),
                    "dup_ratio": float(clip_stats["dup_ratio"]),
                    "eff_fps": float(clip_stats["eff_fps"]),
                    "max_dup_run": int(clip_stats["max_dup_run"]),
                }
            entries.append(entry)

        # Write highlights.snapshot.json sidecar before committing master.json.
        if isinstance(highlights_snapshot, Mapping):
            snap_path = os.path.join(master_dir, HIGHLIGHTS_SNAPSHOT_NAME)
            snap_tmp = snap_path + ".tmp"
            with open(snap_tmp, "w", encoding="utf-8") as sfh:
                json.dump(dict(highlights_snapshot), sfh, ensure_ascii=False, indent=2)
                sfh.write("\n")
                sfh.flush()
                os.fsync(sfh.fileno())
            os.replace(snap_tmp, snap_path)

        prof = self.recorder_profile(recorder_profile)
        prof_hash = (
            str(recorder_profile_hash_override or "").strip()
            or recorder_profile_hash(prof)
        )
        sig = str(signature or "").strip()
        if not _MASTER_SIG_RE.match(sig):
            sig = "0" * 64
        backend = "s3" if str(storage_backend or "").strip().lower() == "s3" else "local"
        resolved_node = str(node_id or self.node_id or "local").strip() or "local"
        analyzer_ver = str(meta.analyzer_version or "").strip() or "v2.0.0"

        manifest: Dict[str, Any] = {
            "schema_version": MASTER_SCHEMA_VERSION,
            "match_id": int(meta.match_id),
            "steam32_id": int(meta.steam32_id),
            "signature": sig,
            "recorder_profile": prof,
            "recorder_profile_hash": prof_hash,
            "storage_backend": backend,
            "node_id": resolved_node,
            "analyzer_version": analyzer_ver,
            "created_at": max(1, int(time.time())),
            "clips": entries,
        }
        path = os.path.join(master_dir, MASTER_MANIFEST_NAME)
        tmp = path + ".tmp"
        with open(tmp, "w", encoding="utf-8") as fh:
            json.dump(manifest, fh, ensure_ascii=False, indent=2)
            fh.write("\n")
            fh.flush()
            os.fsync(fh.fileno())
        os.replace(tmp, path)
        log.info("master tape v2 published: %s (%d clips, hud_mode=%s, sig=%s)",
                 master_dir, len(published), prof["hud_mode"], sig[:12])
        return published

    def _save_failure_diagnostics(self, exc: Exception) -> Optional[str]:
        """Persist a compact failure snapshot before cleanup wipes work_dir/console.log."""
        if isinstance(exc, (RenderCancelledError, MasterMissError)) or self._stopped:
            return None
        try:
            dota_alive = self._is_dota_alive()
            vc_stats: Dict[str, Any] = {}
            vc_tail: List[str] = []
            if self._vc is not None:
                if hasattr(self._vc, "stats"):
                    vc_stats = self._vc.stats()
                if hasattr(self._vc, "tail"):
                    vc_tail = self._vc.tail(30)
            console_tail = self._tail_file(self._console_log_path(), max_lines=200)
            dota2_log_path = os.environ.get("DOTA2_LOG", "/tmp/dota2.log")
            dota2_tail = self._tail_file(dota2_log_path, max_lines=100)
            key_console = [
                line for line in console_tail
                if any(k in line for k in ("VConComm", "PregameHud", "HostState", "Demo", "Disconnect", "Error", "ERROR"))
            ][-10:]
            log.error(
                "render failure summary: job=%s match=%s stage=%s detail=%r err=%s(%s) "
                "dota_pid=%s dota_alive=%s vconsole=%s console_key=%s",
                self._current_job_id,
                self._current_match_id,
                self._current_stage,
                self._current_detail,
                type(exc).__name__,
                getattr(exc, "detail", str(exc)),
                self._dota_pid,
                dota_alive,
                vc_stats,
                key_console[-4:],
            )
            if not self.diag_dir:
                return None
            os.makedirs(self.diag_dir, exist_ok=True)
            stamp = time.strftime("%Y%m%d-%H%M%S", time.localtime())
            safe_job = re.sub(r"[^A-Za-z0-9_.-]+", "_", self._current_job_id or "unknown")
            bundle_dir = os.path.join(self.diag_dir, "%s-%s" % (stamp, safe_job))
            os.makedirs(bundle_dir, exist_ok=True)
            diag = {
                "timestamp": time.strftime("%Y-%m-%dT%H:%M:%S%z", time.localtime()),
                "job_id": self._current_job_id,
                "match_id": self._current_match_id,
                "stage": self._current_stage,
                "stage_detail": self._current_detail,
                "error_type": type(exc).__name__,
                "user_message": getattr(exc, "user_message", str(exc)),
                "detail": getattr(exc, "detail", str(exc)),
                "retryable": bool(getattr(exc, "retryable", False)),
                "dota_pid": self._dota_pid,
                "dota_alive": dota_alive,
                "vconsole": vc_stats,
                "vconsole_tail": vc_tail,
            }
            with open(os.path.join(bundle_dir, "diag.json"), "w", encoding="utf-8") as fh:
                json.dump(diag, fh, ensure_ascii=False, indent=2)
                fh.write("\n")
            if console_tail:
                with open(os.path.join(bundle_dir, "console_tail.log"), "w", encoding="utf-8") as fh:
                    fh.write("\n".join(console_tail) + "\n")
            if dota2_tail:
                with open(os.path.join(bundle_dir, "dota2_tail.log"), "w", encoding="utf-8") as fh:
                    fh.write("\n".join(dota2_tail) + "\n")
            for img_name in ("probe.png", "panel.png"):
                src = os.path.join(self.work_dir, img_name)
                if os.path.isfile(src):
                    try:
                        shutil.copy2(src, os.path.join(bundle_dir, img_name))
                    except OSError:
                        pass
            self._prune_diag_bundles()
            log.info("saved failure diagnostic bundle: %s", bundle_dir)
            return bundle_dir
        except Exception as diag_exc:  # noqa: BLE001 - diagnostics must never mask errors
            log.warning("failed to save diagnostic bundle: %s", diag_exc)
            return None

    def _prune_diag_bundles(self) -> None:
        if not self.diag_dir or not os.path.isdir(self.diag_dir):
            return
        entries = []
        for name in os.listdir(self.diag_dir):
            full = os.path.join(self.diag_dir, name)
            if os.path.isdir(full):
                try:
                    entries.append((os.path.getmtime(full), full))
                except OSError:
                    pass
        entries.sort(reverse=True)
        for _, old_dir in entries[_MAX_DIAG_BUNDLES:]:
            shutil.rmtree(old_dir, ignore_errors=True)

    # -- orchestration ------------------------------------------------------ #
    def render(
        self,
        highlights: Dict,
        dem_path: str,
        job_id: str,
        render_options: Optional[Dict] = None,
        *,
        master_directive: Optional[Mapping[str, Any]] = None,
        analysis_id: str = "",
    ) -> str:
        """Full pipeline: master reuse | launch → capture → persist → compose."""
        clips, spectator_index, tick_rate = parse_highlights(highlights)
        meta = parse_match_meta(highlights)
        self._current_job_id = str(job_id)
        self._current_match_id = meta.match_id
        self.recommended_poster_sec = None
        self._clip_capture_stats.clear()
        effective_opts = render_options if render_options is not None else self.render_options
        os.makedirs(self.work_dir, exist_ok=True)
        os.makedirs(self.outputs_dir, exist_ok=True)

        directive = master_directive if isinstance(master_directive, Mapping) else {}
        action = str(directive.get("action") or "").strip().lower()
        directive_sig = str(directive.get("signature") or "").strip()
        directive_prof = (
            directive.get("recorder_profile")
            if isinstance(directive.get("recorder_profile"), Mapping)
            else None
        )
        directive_prof_hash = str(directive.get("recorder_profile_hash") or "").strip()
        directive_local_dir = str(directive.get("local_dir") or "").strip()
        directive_remote_url = str(directive.get("remote_url") or "").strip()
        directive_node_id = str(directive.get("node_id") or self.node_id or "local").strip()

        master_dir = (
            directive_local_dir
            if (action == "reuse_local" and directive_local_dir)
            else self.master_dir(meta)
        )
        final = os.path.join(self.outputs_dir, "%s.mp4" % job_id)
        labels = [c.label for c in clips]
        clip_events = [c.relative_peak_events() for c in clips]
        recorded: List[str] = []

        def _run_compose(paths: Sequence[str]) -> None:
            kwargs: Dict = {}
            if effective_opts:
                kwargs["render_options"] = effective_opts
            if any(clip_events):
                kwargs["clip_events"] = clip_events
            if _accepts_kwarg(self.compose, "clip_specs"):
                kwargs["clip_specs"] = clips
            self.compose(paths, labels, final, meta, **kwargs)

        def _acquire_gpu_lock():
            if self.gpu_lock_factory is None:
                return contextlib.nullcontext()
            return self.gpu_lock_factory()

        def _try_load_or_fetch_master() -> Optional[List[str]]:
            if self.force_rerecord:
                return None
            found = self.load_master(
                master_dir,
                clips,
                expected_signature=directive_sig,
                expected_profile=directive_prof,
            )
            if found:
                return found
            allow_remote = action in ("", "reuse_s3")
            if allow_remote and self.remote_master_fetcher is not None and meta.match_id > 0 and meta.steam32_id > 0:
                try:
                    if _accepts_kwarg(self.remote_master_fetcher, "remote_url"):
                        fetched = self.remote_master_fetcher(
                            meta.match_id,
                            meta.steam32_id,
                            master_dir,
                            directive_sig,
                            remote_url=directive_remote_url or None,
                        )
                    else:
                        fetched = self.remote_master_fetcher(
                            meta.match_id,
                            meta.steam32_id,
                            master_dir,
                            directive_sig,
                        )
                except Exception as exc:  # noqa: BLE001 - best-effort remote cache
                    log.warning("拉取远端母带失败（降级本地录制）: %s", exc)
                    fetched = False
                if fetched:
                    return self.load_master(
                        master_dir,
                        clips,
                        expected_signature=directive_sig,
                        expected_profile=directive_prof,
                    )
            return None

        try:
            # 1. Fast path: check local (or remote S3) master tape WITHOUT taking the GPU lock.
            master_clips = None
            mlock = MasterDirLock(master_dir)
            mlock.acquire(stop=self._stop_event)
            try:
                master_clips = _try_load_or_fetch_master()
            finally:
                mlock.release()

            if master_clips:
                self.master_reused = True
                self._report("loading_replay", 5,
                             "命中干净母带 %s（hud_mode=%s，%d 段），跳过 Dota 2 录制"
                             % (master_dir, self.hud_mode, len(master_clips)))
                log.info("master tape hit: %s (template=%s)", master_dir, self.template.id)
                _run_compose(master_clips)
                total = probe_duration(final)
                self._report("compositing", 99, "成片 %.2fs（复用母带 %d 段，tick_rate=%d）"
                             % (total, len(clips), tick_rate))
                return final

            if self.compose_only:
                raise MasterMissError(
                    "compose_only 节点未命中匹配母带 (dir=%s, sig=%s)"
                    % (master_dir, directive_sig[:12])
                )

            # 2. Cold record path: acquire GPU lock ONLY for Dota 2 launch + capture + master persist.
            with _acquire_gpu_lock():
                self._check_stopped()
                # Double-check master tape after acquiring GPU lock (a sibling job in the same
                # batch may have finished recording this exact match while we waited for the lock).
                mlock = MasterDirLock(master_dir)
                mlock.acquire(stop=self._stop_event)
                try:
                    master_clips = _try_load_or_fetch_master()
                finally:
                    mlock.release()

                if master_clips:
                    self.master_reused = True
                    log.info("master tape hit on double-check after GPU lock: %s", master_dir)
                else:
                    self.master_reused = False
                    effective_dem = dem_path
                    if not effective_dem and self.dem_resolver is not None:
                        effective_dem = self.dem_resolver()
                    for startup_try in range(1 + self.startup_retries):
                        self._check_stopped()
                        if startup_try == 0:
                            self._report("loading_replay", 5, "启动 Dota 2 回放 %s" % os.path.basename(effective_dem))
                        else:
                            self._report("loading_replay", 8,
                                         "回放引擎启动异常，正在第 %d 次自动重试..." % startup_try)
                        try:
                            self._launch_dota(effective_dem)
                            self.prepare_replay(spectator_index)
                            break
                        except RenderError as exc:
                            if exc.retryable and startup_try < self.startup_retries and not self._stopped:
                                log.warning("startup attempt %d/%d failed (%s), restarting Dota 2 cleanly",
                                            startup_try + 1, 1 + self.startup_retries, exc.detail)
                                self._close_vc()
                                self._stop_dota()
                                self._panel_attempted = False
                                self._panel_collapsed = False
                                if self._stop_event.wait(2.0):
                                    raise RenderCancelledError() from exc
                                continue
                            raise
                    for i, clip in enumerate(clips, start=1):
                        self._check_stopped()
                        recorded.append(self.record_clip(clip, spectator_index, i, len(clips)))
                    # Release Dota 2 immediately after recording finishes so FFmpeg
                    # compositing gets full CPU/RAM/GPU headroom and GPU lock can drop right away.
                    self._close_vc()
                    self._stop_dota()
                    mlock = MasterDirLock(master_dir)
                    mlock.acquire(stop=self._stop_event)
                    try:
                        master_clips = self.persist_master(
                            master_dir,
                            clips,
                            recorded,
                            meta,
                            tick_rate,
                            signature=directive_sig,
                            recorder_profile=directive_prof,
                            recorder_profile_hash_override=directive_prof_hash,
                            highlights_snapshot=highlights,
                            node_id=directive_node_id,
                        )
                    finally:
                        mlock.release()

            # 3. GPU lock is now released: best-effort commit local index & sync S3, then composite unlocked.
            if not self.master_reused and meta.match_id > 0 and meta.steam32_id > 0:
                if self.local_master_committer is not None and _MASTER_SIG_RE.match(directive_sig):
                    try:
                        self.local_master_committer(
                            meta.match_id,
                            meta.steam32_id,
                            master_dir,
                            directive_sig,
                            recorder_profile=self.recorder_profile(directive_prof),
                            analysis_id=analysis_id,
                            analyzer_version=meta.analyzer_version,
                        )
                    except Exception as exc:  # noqa: BLE001 - best-effort local index commit
                        log.warning("登记本地母带索引失败（忽略，不影响成片合成）: %s", exc)
                if self.remote_master_publisher is not None:
                    try:
                        if _accepts_kwarg(self.remote_master_publisher, "analysis_id"):
                            self.remote_master_publisher(
                                meta.match_id,
                                meta.steam32_id,
                                master_dir,
                                self.hud_mode,
                                self.size,
                                int(self.fps),
                                directive_sig,
                                recorder_profile=self.recorder_profile(directive_prof),
                                analysis_id=analysis_id,
                                analyzer_version=meta.analyzer_version,
                            )
                        else:
                            self.remote_master_publisher(
                                meta.match_id,
                                meta.steam32_id,
                                master_dir,
                                self.hud_mode,
                                self.size,
                                int(self.fps),
                                directive_sig,
                            )
                    except Exception as exc:  # noqa: BLE001 - best-effort S3 sync must never fail render
                        log.warning("同步母带至对象存储失败（忽略，不影响成片合成）: %s", exc)

            if self.master_reused:
                self._report("loading_replay", 5,
                             "命中干净母带 %s（hud_mode=%s，%d 段），跳过 Dota 2 录制"
                             % (master_dir, self.hud_mode, len(master_clips)))
            _run_compose(master_clips)
            total = probe_duration(final)
            if self.master_reused:
                self._report("compositing", 99, "成片 %.2fs（复用母带 %d 段，tick_rate=%d）"
                             % (total, len(clips), tick_rate))
            else:
                self._report("compositing", 99, "成片 %.2fs（%d 段，tick_rate=%d）" % (total, len(clips), tick_rate))
            return final
        except Exception as exc:
            self._save_failure_diagnostics(exc)
            raise
        finally:
            self._cleanup(recorded)

    def _cleanup(self, clip_paths: Sequence[str]) -> None:
        self._close_vc()
        self._stop_dota()
        self.procs.terminate_all()
        if not self.keep_clips:
            for path in clip_paths:
                try:
                    os.remove(path)
                except OSError:
                    pass
            shutil.rmtree(self.work_dir, ignore_errors=True)
        else:
            log.info("keeping clips in %s", self.work_dir)

    def close(self) -> None:
        """Reap everything we spawned (idempotent; safe after ``render``)."""
        self._cleanup([])


def _install_signal_handlers(renderer: ReplayRenderer) -> None:  # pragma: no cover
    def handler(signum, _frame):
        log.warning("signal %d received, stopping renderer", signum)
        renderer.stop()

    for sig in (signal.SIGTERM, signal.SIGINT):
        signal.signal(sig, handler)


def render_highlights(highlights: Dict, dem_path: str, job_id: str, **kwargs) -> str:
    """Convenience entry point used by ``worker.py`` and manual probes."""
    renderer = ReplayRenderer(**kwargs)
    _install_signal_handlers(renderer)
    return renderer.render(highlights, dem_path, job_id)


if __name__ == "__main__":  # pragma: no cover - manual single-job probe
    import argparse

    logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(message)s")
    ap = argparse.ArgumentParser(description="render highlights.json against a .dem")
    ap.add_argument("highlights", help="highlights.json path")
    ap.add_argument("dem", help="decompressed .dem path")
    ap.add_argument("--job-id", default="probe")
    ap.add_argument("--outputs-dir", default="/data/outputs")
    ap.add_argument("--work-dir", default=None)
    ap.add_argument("--clips-dir", default=os.environ.get("CLIPS_DIR", "/data/clips"))
    ap.add_argument("--hud-mode", default=os.environ.get("HUD_MODE", HUD_MODE_CLEAN))
    ap.add_argument("--force-rerecord", action="store_true")
    ap.add_argument("--keep-clips", action="store_true")
    args = ap.parse_args()
    with open(args.highlights) as fh:
        payload = json.load(fh)
    print(render_highlights(payload, args.dem, args.job_id, outputs_dir=args.outputs_dir,
                            work_dir=args.work_dir, keep_clips=args.keep_clips,
                            clips_dir=args.clips_dir, hud_mode=args.hud_mode,
                            force_rerecord=args.force_rerecord,
                            progress=lambda s, p, m: print("[%s %d%%] %s" % (s, p, m), flush=True)))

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

import json
import logging
import os
import re
import shutil
import signal
import subprocess
import time
from dataclasses import dataclass
from typing import Any, Callable, Dict, List, Mapping, Optional, Sequence, Tuple

import compositor
from compositor import probe_duration
from templates import DEFAULT_TEMPLATE_ID, Template, load_template
from vconsole import VConsole2

log = logging.getLogger("recorder")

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

#: Master-tape contract (consumed by the P1 template engine).
TIMELINE_SCHEMA_VERSION = 1
TIMELINE_NAME = "timeline.json"
CLIP_FILE_PATTERN = "clip-%02d.mp4"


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

    @property
    def duration(self) -> float:
        return max(MIN_CLIP_SEC, round(self.end_sec - self.start_sec, 3))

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


@dataclass(frozen=True)
class MatchMeta:
    """Replay identity & optional match stats carried into timeline/compositor."""
    match_id: int
    steam32_id: int
    player_slot: int
    hero_name: str
    hero_cn: str = ""
    kills: Optional[int] = None
    deaths: Optional[int] = None
    assists: Optional[int] = None
    win: Optional[bool] = None
    match_duration_sec: Optional[float] = None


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
        return MatchMeta(
            match_id=int(payload["match_id"]),
            steam32_id=int(payload["steam32_id"]),
            player_slot=int(payload.get("player_slot") or 0),
            hero_name=str(payload.get("hero_name") or ""),
            hero_cn=str(payload.get("hero_cn") or "").strip(),
            kills=_opt_int(payload, "kills"),
            deaths=_opt_int(payload, "deaths"),
            assists=_opt_int(payload, "assists"),
            win=win_raw if isinstance(win_raw, bool) else None,
            match_duration_sec=_opt_float(payload, "match_duration_sec"),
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
                 progress: ProgressFn = _noop_progress) -> None:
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
        # Composition is always template-driven (P1): the caller may hand in a
        # loaded Template (worker) or just a template id (probes/tests).
        self.template = template or load_template(
            template_id or DEFAULT_TEMPLATE_ID, templates_dir)
        self.keep_clips = keep_clips
        self.clips_dir = clips_dir
        self.force_rerecord = force_rerecord
        self.hud_mode = hud_mode
        self.render_options = dict(render_options) if isinstance(render_options, dict) else {}
        self.progress = progress
        self.work_dir = work_dir or os.path.join("/tmp", "render-%d" % int(time.time()))
        self.procs = ProcessRegistry()
        self._vc: Optional[VConsole2] = None
        self._stopped = False
        self._panel_attempted = False
        self._panel_collapsed = False
        self.master_reused = False

    # -- lifecycle ---------------------------------------------------------- #
    def stop(self) -> None:
        """Signal handler target: stop everything we spawned, immediately."""
        self._stopped = True
        self.procs.terminate_all()
        if self._vc is not None:
            self._vc.close()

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
        cmd = [os.path.join(SCRIPT_DIR, "launch-dota2.sh"), "-m", dem_path, "-s", self.size]
        log.info("launching Dota 2: %s", " ".join(cmd))
        proc = subprocess.run(cmd, env=self._env(), capture_output=True, text=True,
                              timeout=self.vconsole_wait)
        if proc.returncode != 0:
            raise RuntimeError("Dota 2 启动失败 (rc=%d): %s"
                               % (proc.returncode, (proc.stderr or proc.stdout)[-800:]))
        log.info("dota2 up: %s", proc.stdout.strip().splitlines()[-1:])

    def _stop_dota(self) -> None:
        subprocess.run(["pkill", "-x", "dota2"], check=False)
        for _ in range(40):
            if subprocess.run(["pgrep", "-x", "dota2"], capture_output=True).returncode != 0:
                break
            time.sleep(0.25)
        subprocess.run(["pkill", "-9", "-x", "dota2"], check=False)
        subprocess.run(["pkill", "-x", "wf-recorder"], check=False)

    # -- replay control ----------------------------------------------------- #
    def _wait_console_marker(self, marker: str, timeout: float = 300.0) -> bool:
        """Wait for a ``-condebug`` console.log marker (client-side, file backed)."""
        path = os.path.join(self.dota2_dir, "game", "dota", "console.log")
        deadline = time.monotonic() + timeout
        while time.monotonic() < deadline:
            try:
                with open(path, "r", errors="replace") as fh:
                    if marker in fh.read():
                        return True
            except OSError:
                pass
            time.sleep(1.0)
        return False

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
        """Connect to VConsole2, quiet the overlay and lock the camera on the player."""
        vc = VConsole2(self.vconsole_host, self.vconsole_port).connect(
            wait_seconds=self.vconsole_wait)
        self._vc = vc
        self.progress("loading_replay", 20, "等待回放加载（PregameHud）")
        if not self._wait_console_marker("PregameHud", timeout=300):
            log.warning("PregameHud marker not seen; continuing anyway")
        # Observer hygiene + deterministic camera: kill the auto-director so the
        # hero-chase camera we select stays put, and drop the chat feed.
        vc.send_all(["tv_nochat 1", "spec_autodirector 0"])
        self.follow_player(spectator_index)
        self.apply_hud_mode()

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
            size = self._in_game_frame()
            # Two consecutive frames above the in-game PNG floor suffice; using a
            # tight 2% size-diff check stalled for 10+ seconds during teamfight
            # spell explosions while the unpaused replay drifted far past seek_tick.
            if prev >= floor and size >= floor:
                return size
            prev = size
            time.sleep(0.5)
        raise RuntimeError("回放画面未进入对局（最后一帧 %d 字节）" % prev)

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
            self._vc.send_all(["demo_timescale 1", "demo_resume"])
            time.sleep(0.2)
            self._vc.send("demo_gototick %d" % target_tick)
            time.sleep(1.0)
            try:
                self.wait_in_game(timeout=12.0)
                # Precision snap-back: wait_in_game ran while unpaused (1.5–12s drift);
                # now that shaders/in-game HUD are live, snap cleanly back to target_tick
                # and pause within ~0.35s so clip-XX.mp4 t=0 aligns with clip.start_sec!
                self._vc.send("demo_gototick %d" % target_tick)
                time.sleep(0.35)
                self._vc.send("demo_pause")
                time.sleep(0.35)
                if attempt > 1:
                    log.info("seek to tick %d succeeded on attempt %d", target_tick, attempt)
                return
            except RuntimeError as exc:
                last_err = str(exc)
                log.info("seek attempt %d/%d for tick %d not in-game yet", attempt, attempts, target_tick)
                self._dismiss_broadcaster()
                time.sleep(1.0)
        raise RuntimeError("无法跳到 tick %d（%d 次尝试仍停在选人/加载画面）: %s"
                           % (target_tick, attempts, last_err))

    def record_clip(self, clip: Clip, spectator_index: int, index: int,
                    total: int) -> str:
        """Seek to the clip and capture it with the dual-process recorder."""
        base = 25 + int(60 * (index - 1) / max(1, total))
        self.progress("recording_clip", base,
                      "录制第 %d/%d 段 %s (tick %d)" % (index, total, clip.label, clip.start_tick))
        # Pre-roll 1.5s before clip.start_tick so Dota 2 finishes streaming
        # shaders/particles after demo_gototick before wf-recorder starts
        # capturing (avoids frame-rate dips in the first few seconds).
        preroll_sec = 1.5 if clip.start_tick > 60 else 0.5
        seek_tick = max(0, clip.start_tick - int(round(preroll_sec * 30))) if clip.start_tick > 60 else clip.start_tick
        self.seek(seek_tick)
        spec_mode = VIEW_MODE_TO_SPEC.get(clip.camera_mode, SPEC_MODE_CHASE)
        self.follow_player(spectator_index, mode=spec_mode)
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
            self._vc.send_all(["demo_timescale 1", "demo_resume"])
        time.sleep(max(0.25, preroll_sec - 0.35))
        proc = self.procs.popen(cmd, env=self._env(), stdout=subprocess.PIPE,
                                stderr=subprocess.STDOUT, text=True)
        try:
            stdout, _ = proc.communicate(timeout=clip.duration + 180)
        except subprocess.TimeoutExpired:
            proc.kill()
            raise RuntimeError("第 %d 段录制超时（%.0fs）" % (index, clip.duration + 180))
        if proc.returncode != 0:
            raise RuntimeError("第 %d 段录制失败 (rc=%d): %s"
                               % (index, proc.returncode, (stdout or "")[-800:]))
        if self._vc is not None:
            self._vc.send("demo_pause")
        if not os.path.exists(out) or os.path.getsize(out) < 64 * 1024:
            raise RuntimeError("第 %d 段没有产出可用视频 (%s)" % (index, out))
        got = probe_duration(out)
        if got < clip.duration * 0.6:
            raise RuntimeError("第 %d 段时长不足: %.2fs < %.2fs" % (index, got, clip.duration))
        log.info("clip %d ok: %.2fs %s", index, got, out)
        return out

    # -- composition -------------------------------------------------------- #
    def compose(self, clip_paths: Sequence[str], labels: Sequence[str], out_path: str,
                meta: Optional[MatchMeta] = None,
                render_options: Optional[Dict] = None,
                clip_events: Optional[Sequence[Sequence[Any]]] = None) -> str:
        """Compose the final MP4 through the declarative template engine."""
        opts = render_options if render_options is not None else self.render_options
        quality = (str(opts.get("quality") or "").strip()
                   if isinstance(opts, dict) else "") or compositor.QUALITY_SOCIAL
        self.progress("compositing", 90, "模板 %s 合成 %d 段（画质=%s）"
                      % (self.template.id, len(clip_paths), quality))
        compositor.compose_template(
            self.template, list(clip_paths), list(labels), out_path,
            meta=meta, work_dir=self.work_dir, quality=quality,
            render_options=opts, clip_events=clip_events, timeout=3600.0)
        log.info("compose done: template=%s quality=%s duration=%.2fs -> %s",
                 self.template.id, quality, probe_duration(out_path), out_path)
        return out_path

    # -- master tape: clean clips + timeline.json (P1 contract) -------------- #
    def master_dir(self, meta: MatchMeta) -> str:
        return os.path.join(self.clips_dir, "%d_%d" % (meta.match_id, meta.steam32_id))

    def load_master(self, master_dir: str, clips: Sequence[Clip]) -> Optional[List[str]]:
        """Return the master clip paths when ``master_dir`` holds a reusable tape.

        Reusable means: same ``hud_mode`` / ``size`` / ``fps``, every
        ``clip.id/start_tick/end_tick`` matches ``clips`` in order, and every
        referenced ``clip-*.mp4`` exists and is non-empty. A corrupt
        ``timeline.json`` (including a non-numeric ``fps``) degrades to ``None``
        so the caller re-records instead of crashing.
        """
        try:
            with open(os.path.join(master_dir, TIMELINE_NAME), "r", encoding="utf-8") as fh:
                timeline = json.load(fh)
        except (OSError, ValueError):
            return None
        if not isinstance(timeline, dict):
            return None
        if timeline.get("schema_version") != TIMELINE_SCHEMA_VERSION:
            return None
        try:
            fps_matches = int(timeline.get("fps") or 0) == int(self.fps)
        except (TypeError, ValueError):
            return None
        if (timeline.get("hud_mode") != self.hud_mode
                or timeline.get("size") != self.size
                or not fps_matches):
            return None
        entries = timeline.get("clips")
        if not isinstance(entries, list) or len(entries) != len(clips):
            return None
        paths: List[str] = []
        for entry, clip in zip(entries, clips):
            if not isinstance(entry, dict):
                return None
            try:
                same = (str(entry.get("id")) == clip.id
                        and int(entry["start_tick"]) == clip.start_tick
                        and int(entry["end_tick"]) == clip.end_tick)
            except (KeyError, TypeError, ValueError):
                return None
            if not same:
                return None
            saved_cam = entry.get("camera")
            raw_saved_mode = entry.get("camera_mode") or (
                saved_cam.get("mode") if isinstance(saved_cam, dict) else None
            )
            saved_mode = str(raw_saved_mode or "hero_chase").strip().lower()
            if saved_mode not in VIEW_MODE_TO_SPEC:
                saved_mode = "hero_chase"
            if saved_mode != clip.camera_mode:
                return None
            name = os.path.basename(str(entry.get("file") or ""))
            path = os.path.join(master_dir, name)
            if not name or not os.path.isfile(path) or os.path.getsize(path) <= 0:
                return None
            paths.append(path)
        return paths

    def persist_master(self, master_dir: str, clips: Sequence[Clip],
                       clip_paths: Sequence[str], meta: MatchMeta,
                       tick_rate: int) -> List[str]:
        """Publish the un-badged clips + ``timeline.json`` atomically.

        Every file lands through a ``.tmp`` + ``os.replace`` pair and the
        timeline is written last, so a half-published tape never looks complete
        to :meth:`load_master`.
        """
        if len(clips) != len(clip_paths):
            raise ValueError("clips 与录制产物数量不一致")
        os.makedirs(master_dir, exist_ok=True)
        entries: List[Dict] = []
        published: List[str] = []
        for i, (clip, src) in enumerate(zip(clips, clip_paths), start=1):
            name = CLIP_FILE_PATTERN % i
            dst = os.path.join(master_dir, name)
            tmp = dst + ".tmp"
            try:
                if os.path.exists(tmp):
                    os.unlink(tmp)
                # Fast path: zero-copy hardlink when work_dir and clips_dir
                # share the same mount (e.g. /data). Falls back to copy+fsync
                # across devices/filesystems.
                os.link(src, tmp)
            except OSError:
                with open(src, "rb") as fin, open(tmp, "wb") as fout:
                    shutil.copyfileobj(fin, fout, length=1 << 20)
                    fout.flush()
                    os.fsync(fout.fileno())
            os.replace(tmp, dst)
            published.append(dst)
            entry: Dict = {
                "id": clip.id,
                "file": name,
                "type": clip.type,
                "label": clip.label,
                "start_tick": clip.start_tick,
                "end_tick": clip.end_tick,
                "start_sec": clip.start_sec,
                "end_sec": clip.end_sec,
                "duration_sec": round(probe_duration(dst), 3),
                "score": int(clip.score) if float(clip.score).is_integer() else clip.score,
            }
            if clip.key_events:
                entry["key_events"] = list(clip.key_events)
            if clip.tags:
                entry["tags"] = list(clip.tags)
            entry["camera_mode"] = clip.camera_mode
            if clip.camera:
                entry["camera"] = dict(clip.camera)
            entries.append(entry)
        timeline = {
            "schema_version": TIMELINE_SCHEMA_VERSION,
            "match_id": meta.match_id,
            "steam32_id": meta.steam32_id,
            "player_slot": meta.player_slot,
            "hero_name": meta.hero_name,
            "tick_rate": tick_rate,
            "size": self.size,
            "fps": self.fps,
            "hud_mode": self.hud_mode,
            "clips": entries,
        }
        path = os.path.join(master_dir, TIMELINE_NAME)
        tmp = path + ".tmp"
        with open(tmp, "w", encoding="utf-8") as fh:
            json.dump(timeline, fh, ensure_ascii=False, indent=2)
            fh.write("\n")
            fh.flush()
            os.fsync(fh.fileno())
        os.replace(tmp, path)
        log.info("master tape published: %s (%d clips, hud_mode=%s)",
                 master_dir, len(published), self.hud_mode)
        return published

    # -- orchestration ------------------------------------------------------ #
    def render(self, highlights: Dict, dem_path: str, job_id: str,
               render_options: Optional[Dict] = None) -> str:
        """Full pipeline: master reuse | launch → capture → persist → compose."""
        clips, spectator_index, tick_rate = parse_highlights(highlights)
        meta = parse_match_meta(highlights)
        effective_opts = render_options if render_options is not None else self.render_options
        os.makedirs(self.work_dir, exist_ok=True)
        os.makedirs(self.outputs_dir, exist_ok=True)
        master_dir = self.master_dir(meta)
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
            self.compose(paths, labels, final, meta, **kwargs)

        try:
            master_clips = None
            if not self.force_rerecord:
                master_clips = self.load_master(master_dir, clips)
            if master_clips:
                self.master_reused = True
                self.progress("loading_replay", 5,
                              "命中干净母带 %s（hud_mode=%s，%d 段），跳过 Dota 2 录制"
                              % (master_dir, self.hud_mode, len(master_clips)))
                log.info("master tape hit: %s (template=%s)", master_dir, self.template.id)
                _run_compose(master_clips)
                total = probe_duration(final)
                self.progress("compositing", 99, "成片 %.2fs（复用母带 %d 段，tick_rate=%d）"
                              % (total, len(clips), tick_rate))
                return final
            self.master_reused = False
            self.progress("loading_replay", 5, "启动 Dota 2 回放 %s" % os.path.basename(dem_path))
            self._launch_dota(dem_path)
            self.prepare_replay(spectator_index)
            for i, clip in enumerate(clips, start=1):
                if self._stopped:
                    raise RuntimeError("收到停止信号，终止渲染")
                recorded.append(self.record_clip(clip, spectator_index, i, len(clips)))
            # Release Dota 2 immediately after recording finishes so FFmpeg
            # compositing gets full CPU/RAM/GPU headroom instead of competing
            # with a live Source 2 client until finally().
            if self._vc is not None:
                self._vc.close()
                self._vc = None
            self._stop_dota()
            master_clips = self.persist_master(master_dir, clips, recorded, meta, tick_rate)
            _run_compose(master_clips)
            total = probe_duration(final)
            self.progress("compositing", 99, "成片 %.2fs（%d 段，tick_rate=%d）" % (total, len(clips), tick_rate))
            return final
        finally:
            self._cleanup(recorded)

    def _cleanup(self, clip_paths: Sequence[str]) -> None:
        if self._vc is not None:
            self._vc.close()
            self._vc = None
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

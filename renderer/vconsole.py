"""Source 2 VConsole2 client (TCP) for driving a headless Dota 2 replay.

The wire format is *not* a plain command line. Every message on the socket is a
frame:

    offset 0  4 bytes   magic tag, ASCII: "AINF" / "CHAN" / "PRNT" / "ADON" / "CVRB"
                        (server -> client) and "CMND" (client -> server)
    offset 4  4 bytes   protocol version, constant 0x00D40000
    offset 8  2 bytes   total frame length in bytes, big endian **including** the
                        12-byte header
    offset 10 2 bytes   reserved (zero)
    offset 12 ...       payload

A "PRNT" payload starts with a 24-byte echo/sequence preamble; the console text
follows as UTF-8 (NUL terminated).

Verified against a live headless Dota 2 client (`-vconsole`):

    >>> pack_command_frame("echo MARKA")[:12].hex()
    '434d4e4400d4000000 1f 00000000'  # CMND + 0x00D40000 + len(31) BE + pad

Commands sent this way are executed by the *server/sim* console, which is what a
replay needs: ``demo_pause`` / ``demo_resume`` / ``demo_gototick`` /
``demo_timescale`` all take effect (verified: paused frames are byte-identical
while resumed frames differ), and client convars such as
``dota_spectator_mode`` / ``dota_spectator_hero_index`` / ``tv_nochat`` are
applied as well. Client *commands* (``spec_goto``, ``spec_mode``) are silently
ignored, so the replay controller only uses commands that were verified live.
"""

from __future__ import annotations

import logging
import socket
import struct
import threading
import time
from collections import deque
from dataclasses import dataclass
from typing import Callable, Deque, Dict, Iterable, List, Optional

log = logging.getLogger("vconsole")

#: Protocol version field of every frame (recorded from the live client).
PROTOCOL_VERSION = b"\x00\xd4\x00\x00"
MAGIC_COMMAND = b"CMND"
HEADER_SIZE = 12
#: PRNT payload preamble (echo id / sequence / flags) before the console text.
PRINT_PREAMBLE_SIZE = 24
#: Hard cap of the 16-bit total-length field.
MAX_FRAME_SIZE = 0xFFFF

SERVER_MAGICS = frozenset({b"AINF", b"CHAN", b"PRNT", b"ADON", b"CVRB", b"CMND"})


class VConsoleError(RuntimeError):
    """Raised for protocol/connection problems."""


class VConsoleDisconnectedError(VConsoleError):
    """Raised when the VConsole2 peer closes/drops and cannot be reconnected."""


class VConsoleClosedError(VConsoleError):
    """Raised when an operation is attempted after close() or cancellation."""


def _enable_tcp_keepalive(sock: socket.socket) -> None:
    """Best-effort TCP keepalive so dead/half-open loopback peers are detected."""
    try:
        sock.setsockopt(socket.SOL_SOCKET, socket.SO_KEEPALIVE, 1)
    except OSError:
        return
    for opt_name, value in (("TCP_KEEPIDLE", 15), ("TCP_KEEPINTVL", 5), ("TCP_KEEPCNT", 3)):
        opt = getattr(socket, opt_name, None)
        if opt is not None:
            try:
                sock.setsockopt(socket.IPPROTO_TCP, opt, value)
            except OSError:
                pass


# --------------------------------------------------------------------------- #
# framing helpers (pure functions, unit tested with exact byte expectations)
# --------------------------------------------------------------------------- #
def pack_command_frame(command: str) -> bytes:
    """Build a client -> server "CMND" frame for one console command line."""
    if "\x00" in command:
        raise ValueError("command must not contain NUL bytes")
    payload = command.encode("utf-8") + b"\x00"
    total = HEADER_SIZE + len(payload)
    if total > MAX_FRAME_SIZE:
        raise ValueError("command too long for the 16-bit length field: %d" % total)
    return MAGIC_COMMAND + PROTOCOL_VERSION + struct.pack(">H", total) + b"\x00\x00" + payload


def frame_length(raw: bytes) -> int:
    """Total frame length read from a 12-byte header."""
    if len(raw) < HEADER_SIZE:
        raise VConsoleError("short header: %r" % (raw,))
    return struct.unpack(">H", raw[8:10])[0]


@dataclass(frozen=True)
class Frame:
    magic: bytes
    length: int
    payload: bytes

    @property
    def text(self) -> str:
        """Console text of a PRNT frame (decoded, NULs stripped)."""
        body = self.payload
        if self.magic == b"PRNT" and len(body) > PRINT_PREAMBLE_SIZE:
            body = body[PRINT_PREAMBLE_SIZE:]
        return body.replace(b"\x00", b"").decode("utf-8", "replace")


def iter_frames(buf: bytes) -> "tuple[List[Frame], bytes]":
    """Split ``buf`` into complete frames plus the leftover partial tail."""
    frames: List[Frame] = []
    off = 0
    size = len(buf)
    while off + HEADER_SIZE <= size:
        magic = buf[off:off + 4]
        if magic not in SERVER_MAGICS:
            # Desync guard: realign on the next known magic tag.
            nxt = _next_magic(buf, off + 1)
            if nxt < 0:
                return frames, buf[off:]
            off = nxt
            continue
        total = frame_length(buf[off:off + HEADER_SIZE])
        if total < HEADER_SIZE:
            raise VConsoleError("invalid frame length %d for %r" % (total, magic))
        if off + total > size:
            break
        frames.append(Frame(magic, total, buf[off + HEADER_SIZE:off + total]))
        off += total
    return frames, buf[off:]


def _next_magic(buf: bytes, start: int) -> int:
    best = -1
    for magic in SERVER_MAGICS:
        idx = buf.find(magic, start)
        if idx >= 0 and (best < 0 or idx < best):
            best = idx
    return best


def console_text_lines(frames: Iterable[Frame]) -> List[str]:
    """Flatten PRNT frames into console lines."""
    out: List[str] = []
    for frame in frames:
        if frame.magic != b"PRNT":
            continue
        out.extend(line.rstrip() for line in frame.text.splitlines() if line.strip())
    return out


# --------------------------------------------------------------------------- #
# client
# --------------------------------------------------------------------------- #
class VConsole2:
    """Threaded VConsole2 client: send commands, collect console output."""

    def __init__(self, host: str = "127.0.0.1", port: int = 29000,
                 max_lines: int = 4000, name: str = "vconsole",
                 *,
                 auto_reconnect: bool = True,
                 reconnect_attempts: int = 2,
                 reconnect_wait: float = 10.0,
                 reconnect_interval: float = 0.5,
                 is_alive: Optional[Callable[[], bool]] = None,
                 stop_event: Optional[threading.Event] = None):
        self.host = host
        self.port = port
        self.name = name
        self.auto_reconnect = bool(auto_reconnect)
        self.reconnect_attempts = max(0, int(reconnect_attempts))
        self.reconnect_wait = float(reconnect_wait)
        self.reconnect_interval = float(reconnect_interval)
        self._is_alive = is_alive
        self._external_stop = stop_event
        self._sock_lock = threading.RLock()
        self._sock: Optional[socket.socket] = None
        self._reader: Optional[threading.Thread] = None
        self._conn_id = 0
        self._connect_count = 0
        self._reconnect_count = 0
        self._ever_connected = False
        self._closed = False
        self._disconnect_reason: Optional[str] = None
        self._stop = threading.Event()
        self._cond = threading.Condition()
        self._lines: Deque[str] = deque(maxlen=max_lines)
        self._seq = 0          # monotonic count of appended lines
        self._partial = ""
        # Raw console stream kept for substring waits: PRNT frames are chunks,
        # not lines, so a marker can straddle two frames without a newline.
        self._raw = ""
        self._raw_base = 0     # absolute stream offset of self._raw[0]
        self._partial_frames = b""

    def _aborted(self) -> bool:
        return self._closed or (self._external_stop is not None and self._external_stop.is_set())

    def _peer_alive(self) -> bool:
        if self._is_alive is None:
            return True
        try:
            return bool(self._is_alive())
        except Exception:  # noqa: BLE001 - defensive
            return True

    def _sleep(self, seconds: float) -> bool:
        """Interruptible sleep; returns False if aborted while sleeping."""
        if seconds <= 0:
            return not self._aborted()
        if self._external_stop is not None:
            return not self._external_stop.wait(seconds) and not self._closed
        deadline = time.monotonic() + seconds
        while time.monotonic() < deadline:
            if self._aborted():
                return False
            time.sleep(min(0.1, max(0.0, deadline - time.monotonic())))
        return not self._aborted()

    @staticmethod
    def _close_sock(sock: Optional[socket.socket]) -> None:
        if sock is None:
            return
        try:
            sock.shutdown(socket.SHUT_RDWR)
        except OSError:
            pass
        try:
            sock.close()
        except OSError:
            pass

    # -- lifecycle ----------------------------------------------------------- #
    def _open_connection(self, wait_seconds: float, retry_interval: float,
                         timeout: float, *, is_reconnect: bool = False) -> "VConsole2":
        deadline = time.monotonic() + wait_seconds
        last_err: Optional[Exception] = None
        while True:
            if self._aborted():
                raise VConsoleClosedError("VConsole2 连接已取消")
            if not self._peer_alive():
                raise VConsoleDisconnectedError(
                    "目标游戏进程已退出，无法%s VConsole2 (%s:%d)"
                    % ("重连" if is_reconnect else "连接", self.host, self.port))
            try:
                sock = socket.create_connection((self.host, self.port), timeout=timeout)
                sock.settimeout(0.25)
                sock.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, 1)
                _enable_tcp_keepalive(sock)
                old_sock: Optional[socket.socket] = None
                with self._sock_lock:
                    if self._aborted():
                        self._close_sock(sock)
                        raise VConsoleClosedError("VConsole2 连接已取消")
                    old_sock = self._sock
                    self._conn_id += 1
                    conn_id = self._conn_id
                    self._sock = sock
                    self._stop.clear()
                    self._partial_frames = b""
                    self._disconnect_reason = None
                    self._ever_connected = True
                    self._connect_count += 1
                    if is_reconnect:
                        self._reconnect_count += 1
                    reader = threading.Thread(
                        target=self._read_loop,
                        args=(sock, conn_id),
                        name="%s-reader-%d" % (self.name, conn_id),
                        daemon=True,
                    )
                    self._reader = reader
                    reader.start()
                if old_sock is not None:
                    self._close_sock(old_sock)
                if is_reconnect:
                    log.info("reconnected to VConsole2 at %s:%d (reconnect #%d)",
                             self.host, self.port, self._reconnect_count)
                else:
                    log.info("connected to VConsole2 at %s:%d", self.host, self.port)
                return self
            except VConsoleError:
                raise
            except OSError as exc:
                last_err = exc
                remaining = deadline - time.monotonic()
                if remaining <= 0:
                    break
                if not self._sleep(min(retry_interval, remaining)):
                    raise VConsoleClosedError("VConsole2 连接已取消") from exc
        if is_reconnect:
            raise VConsoleDisconnectedError(
                "VConsole2 %s:%d 重连失败（等待 %.1fs）: %s"
                % (self.host, self.port, wait_seconds, last_err))
        raise VConsoleError("VConsole2 %s:%d not reachable after %.0fs: %s"
                            % (self.host, self.port, wait_seconds, last_err))

    def connect(self, wait_seconds: float = 180.0, retry_interval: float = 1.0,
                timeout: float = 2.0) -> "VConsole2":
        """Wait until the game's VConsole2 listener accepts a connection."""
        self._closed = False
        return self._open_connection(wait_seconds, retry_interval, timeout, is_reconnect=False)

    def _reconnect(self, reason: str, attempt: int) -> None:
        log.warning("VConsole2 %s:%d 尝试第 %d/%d 次自动重连（原因: %s）",
                    self.host, self.port, attempt, self.reconnect_attempts, reason)
        self._open_connection(
            wait_seconds=self.reconnect_wait,
            retry_interval=self.reconnect_interval,
            timeout=2.0,
            is_reconnect=True,
        )

    @property
    def connected(self) -> bool:
        with self._sock_lock:
            return (
                self._sock is not None
                and not self._stop.is_set()
                and not self._closed
            )

    def stats(self) -> Dict[str, object]:
        """Diagnostic snapshot of connection health for logs/failure bundles."""
        with self._sock_lock:
            return {
                "host": self.host,
                "port": self.port,
                "connected": self.connected,
                "connect_count": self._connect_count,
                "reconnect_count": self._reconnect_count,
                "disconnect_reason": self._disconnect_reason,
            }

    def close(self) -> None:
        with self._sock_lock:
            self._closed = True
            self._stop.set()
            self._conn_id += 1
            sock, self._sock = self._sock, None
            reader, self._reader = self._reader, None
        self._close_sock(sock)
        with self._cond:
            self._cond.notify_all()
        if reader is not None and reader is not threading.current_thread():
            reader.join(timeout=2.0)
        log.info("vconsole closed")

    def __enter__(self) -> "VConsole2":
        return self

    def __exit__(self, *exc_info) -> None:
        self.close()

    # -- reader ------------------------------------------------------------- #
    def _on_peer_disconnect(self, sock: socket.socket, conn_id: int, reason: str) -> None:
        dropped = False
        with self._sock_lock:
            if self._conn_id == conn_id and self._sock is sock:
                self._sock = None
                self._disconnect_reason = reason
                dropped = True
        if dropped:
            self._close_sock(sock)
            if not self._stop.is_set() and not self._closed:
                log.warning("VConsole2 peer disconnected (%s:%d): %s",
                            self.host, self.port, reason)
            with self._cond:
                self._cond.notify_all()

    def _read_loop(self, sock: socket.socket, conn_id: int) -> None:
        buf = b""
        while not self._stop.is_set():
            if self._conn_id != conn_id:
                return
            try:
                chunk = sock.recv(1 << 16)
            except socket.timeout:
                continue
            except OSError as exc:
                self._on_peer_disconnect(sock, conn_id, "recv error: %s" % exc)
                return
            if not chunk:
                self._on_peer_disconnect(sock, conn_id, "peer closed connection (EOF)")
                return
            buf += chunk
            try:
                frames, buf = iter_frames(buf)
            except VConsoleError as exc:  # pragma: no cover - defensive
                log.warning("framing error, dropping buffer: %s", exc)
                buf = b""
                continue
            text = "".join(f.text for f in frames if f.magic == b"PRNT")
            if text:
                self._feed(text)
        self._partial_frames = buf

    def _feed(self, text: str) -> None:
        data = self._partial + text
        parts = data.split("\n")
        self._partial = parts.pop()
        if len(self._partial) > 8192:      # runaway line: flush it to keep memory flat
            parts.append(self._partial)
            self._partial = ""
        with self._cond:
            for line in parts:
                self._lines.append(line.rstrip())
            self._seq += len(parts)
            self._raw += text
            if len(self._raw) > 200_000:
                drop = len(self._raw) - 100_000
                self._raw = self._raw[drop:]
                self._raw_base += drop
            self._cond.notify_all()

    # -- commands ----------------------------------------------------------- #
    def send(self, command: str) -> int:
        """Send one console command; auto-reconnects if the peer dropped mid-session."""
        frame = pack_command_frame(command)
        if not self._ever_connected:
            raise VConsoleError("not connected")
        if self._aborted():
            raise VConsoleClosedError("VConsole2 已关闭")

        max_retries = self.reconnect_attempts if self.auto_reconnect else 0
        reconnects_used = 0
        last_err: Optional[Exception] = None

        while True:
            with self._sock_lock:
                sock = self._sock
                conn_id = self._conn_id
                reason = self._disconnect_reason or "connection lost"

            if sock is None:
                if self._aborted():
                    raise VConsoleClosedError("VConsole2 已关闭")
                if not self._peer_alive():
                    raise VConsoleDisconnectedError(
                        "目标游戏进程已退出，VConsole2 连接中断（%s）" % reason)
                if reconnects_used >= max_retries:
                    raise VConsoleDisconnectedError(
                        "VConsole2 通道断开，重连 %d 次后仍失败（%s）: %s"
                        % (reconnects_used, command, last_err or reason))
                reconnects_used += 1
                if reconnects_used > 1 and not self._sleep(0.5 * (reconnects_used - 1)):
                    raise VConsoleClosedError("VConsole2 重连已取消")
                try:
                    self._reconnect(reason, reconnects_used)
                except VConsoleError as exc:
                    last_err = exc
                    if not self._peer_alive() or isinstance(exc, VConsoleClosedError):
                        raise
                    continue
                with self._sock_lock:
                    sock = self._sock
                    conn_id = self._conn_id
                if sock is None:
                    continue

            try:
                with self._sock_lock:
                    if self._sock is not sock or self._conn_id != conn_id:
                        raise ConnectionResetError("socket replaced concurrently")
                    sock.sendall(frame)
                log.debug(">> %s", command)
                return len(frame)
            except (BrokenPipeError, ConnectionResetError, ConnectionAbortedError,
                    TimeoutError, socket.timeout, OSError) as exc:
                last_err = exc
                self._on_peer_disconnect(
                    sock, conn_id, "send %r failed (%s: %s)" % (command, type(exc).__name__, exc))
                if self._aborted():
                    raise VConsoleClosedError("VConsole2 已关闭") from exc
                if not self._peer_alive():
                    raise VConsoleDisconnectedError(
                        "目标游戏进程已退出，VConsole2 发送命令失败: %s" % exc) from exc
                if reconnects_used >= max_retries:
                    raise VConsoleDisconnectedError(
                        "VConsole2 通道断开，重连 %d 次后仍失败（%s）: %s"
                        % (reconnects_used, command, exc)) from exc
                # Back off slightly before the next loop iteration reconnects.
                if not self._sleep(0.5 * (reconnects_used + 1)):
                    raise VConsoleClosedError("VConsole2 重连已取消") from exc

    def send_all(self, commands: Iterable[str]) -> None:
        for cmd in commands:
            self.send(cmd)

    def ping(self, timeout: float = 3.0) -> bool:
        """Application-level liveness probe: send an echo and confirm PRNT echo."""
        marker = "__vc_ping_%d" % int(time.monotonic() * 1000)
        mark = self.mark()
        self.send("echo %s" % marker)
        deadline = time.monotonic() + timeout
        with self._cond:
            while True:
                rel = max(0, mark - self._raw_base)
                if marker in self._raw[rel:]:
                    return True
                if self._aborted() or self._sock is None:
                    return False
                remaining = deadline - time.monotonic()
                if remaining <= 0:
                    return False
                self._cond.wait(min(remaining, 0.25))

    # -- output ------------------------------------------------------------- #
    def poll(self, timeout: float = 0.0) -> List[str]:
        """Return console lines received since the last call (optionally wait)."""
        with self._cond:
            if timeout:
                self._cond.wait(timeout)
            lines = list(self._lines)
            self._lines.clear()
            return lines

    def wait_for(self, pattern: str, timeout: float = 30.0) -> bool:
        """Wait until the console stream contains ``pattern`` (text after the call)."""
        deadline = time.monotonic() + timeout
        with self._cond:
            start_abs = self._raw_base + len(self._raw)
            while True:
                rel = max(0, start_abs - self._raw_base)
                if pattern in self._raw[rel:]:
                    return True
                if self._aborted() or self._sock is None:
                    return False
                remaining = deadline - time.monotonic()
                if remaining <= 0:
                    return False
                self._cond.wait(min(remaining, 0.5))

    def text_since(self, mark: int) -> "tuple[str, int]":
        """Return console text received after absolute offset ``mark``."""
        with self._cond:
            rel = max(0, mark - self._raw_base)
            return self._raw[rel:], self._raw_base + len(self._raw)

    def mark(self) -> int:
        """Absolute stream offset to pass to :meth:`text_since` later."""
        with self._cond:
            return self._raw_base + len(self._raw)

    def tail(self, count: int = 20) -> List[str]:
        with self._cond:
            return list(self._lines)[-count:]


if __name__ == "__main__":  # pragma: no cover - manual probe helper
    import sys

    logging.basicConfig(level=logging.INFO, format="%(message)s")
    vc = VConsole2().connect(wait_seconds=10)
    try:
        for cmd in sys.argv[1:] or ["echo vconsole-ok"]:
            vc.send(cmd)
            time.sleep(0.6)
            for line in vc.poll():
                print(line)
    finally:
        vc.close()

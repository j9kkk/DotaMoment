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
from typing import Deque, Iterable, List, Optional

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
                 max_lines: int = 4000, name: str = "vconsole"):
        self.host = host
        self.port = port
        self.name = name
        self._sock: Optional[socket.socket] = None
        self._reader: Optional[threading.Thread] = None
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

    # -- lifecycle ----------------------------------------------------------- #
    def connect(self, wait_seconds: float = 180.0, retry_interval: float = 1.0,
                timeout: float = 2.0) -> "VConsole2":
        """Wait until the game's VConsole2 listener accepts a connection."""
        deadline = time.monotonic() + wait_seconds
        last_err: Optional[Exception] = None
        while time.monotonic() < deadline:
            try:
                sock = socket.create_connection((self.host, self.port), timeout=timeout)
                sock.settimeout(0.25)
                sock.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, 1)
                self._sock = sock
                self._stop.clear()
                self._reader = threading.Thread(target=self._read_loop, name=self.name + "-reader",
                                                daemon=True)
                self._reader.start()
                log.info("connected to VConsole2 at %s:%d", self.host, self.port)
                return self
            except OSError as exc:
                last_err = exc
                time.sleep(retry_interval)
        raise VConsoleError("VConsole2 %s:%d not reachable after %.0fs: %s"
                            % (self.host, self.port, wait_seconds, last_err))

    @property
    def connected(self) -> bool:
        return self._sock is not None and not self._stop.is_set()

    def close(self) -> None:
        self._stop.set()
        sock, self._sock = self._sock, None
        if sock is not None:
            try:
                sock.shutdown(socket.SHUT_RDWR)
            except OSError:
                pass
            try:
                sock.close()
            except OSError:
                pass
        if self._reader is not None:
            self._reader.join(timeout=2.0)
            self._reader = None
        log.info("vconsole closed")

    def __enter__(self) -> "VConsole2":
        return self

    def __exit__(self, *exc_info) -> None:
        self.close()

    # -- reader ------------------------------------------------------------- #
    def _read_loop(self) -> None:
        buf = self._partial_frames
        while not self._stop.is_set():
            sock = self._sock
            if sock is None:
                return
            try:
                chunk = sock.recv(1 << 16)
            except socket.timeout:
                continue
            except OSError:
                return
            if not chunk:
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
        """Send one console command; returns the number of bytes written."""
        sock = self._sock
        if sock is None:
            raise VConsoleError("not connected")
        frame = pack_command_frame(command)
        sock.sendall(frame)
        log.debug(">> %s", command)
        return len(frame)

    def send_all(self, commands: Iterable[str]) -> None:
        for cmd in commands:
            self.send(cmd)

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

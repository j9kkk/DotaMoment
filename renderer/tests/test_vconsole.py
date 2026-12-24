"""VConsole2 framing + client tests (byte-exact, no game required)."""
import os
import socket
import struct
import sys
import threading
import time
import unittest

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))

from vconsole import (  # noqa: E402
    Frame, HEADER_SIZE, MAGIC_COMMAND, PROTOCOL_VERSION, VConsole2,
    VConsoleClosedError, VConsoleDisconnectedError, VConsoleError,
    console_text_lines, iter_frames, pack_command_frame,
)

PRNT_PREAMBLE = bytes.fromhex("094098ad") + b"\x00\x00\x00\x01" + b"\x00\x00\x00\x02" + \
    b"\x00\x00\x00\x00" + b"\x00\x08\x3fdb" + b"\x00\x00\x00\x00"


def prnt_frame(text: str) -> bytes:
    payload = PRNT_PREAMBLE + text.encode() + b"\x00"
    return b"PRNT" + PROTOCOL_VERSION + struct.pack(">H", HEADER_SIZE + len(payload)) + b"\x00\x00" + payload


class PackCommandTests(unittest.TestCase):
    def test_exact_header_bytes(self):
        frame = pack_command_frame("echo hi")
        self.assertEqual(frame[:4], b"CMND")
        self.assertEqual(frame[4:8], bytes.fromhex("00d40000"))
        # total length includes the 12-byte header, big endian
        self.assertEqual(frame[8:10], struct.pack(">H", 12 + len("echo hi\0")))
        self.assertEqual(frame[10:12], b"\x00\x00")
        self.assertEqual(frame[12:], b"echo hi\x00")
        self.assertEqual(len(frame), 20)

    def test_matches_live_protocol_size_field(self):
        # "cvarlist spec_mode" + NUL = 19 -> 31 bytes total
        frame = pack_command_frame("cvarlist spec_mode")
        self.assertEqual(frame[8:10], b"\x00\x1f")
        self.assertEqual(len(frame), 31)

    def test_rejects_nul_and_oversize(self):
        with self.assertRaises(ValueError):
            pack_command_frame("bad\x00cmd")
        with self.assertRaises(ValueError):
            pack_command_frame("x" * 70000)


class FrameParsingTests(unittest.TestCase):
    def test_single_frame(self):
        buf = prnt_frame("hello world")
        frames, rest = iter_frames(buf)
        self.assertEqual(rest, b"")
        self.assertEqual(len(frames), 1)
        self.assertEqual(frames[0].magic, b"PRNT")
        self.assertEqual(frames[0].text, "hello world")
        self.assertEqual(frames[0].length, len(buf))

    def test_partial_frame_kept_as_tail(self):
        buf = prnt_frame("first") + prnt_frame("second")
        frames, rest = iter_frames(buf[:-5])
        self.assertEqual(len(frames), 1)
        self.assertEqual(frames[0].text, "first")
        self.assertTrue(rest and len(rest) < len(prnt_frame("second")))

    def test_multiple_frames_and_multi_line(self):
        buf = prnt_frame("a\nb") + prnt_frame("c")
        frames, rest = iter_frames(buf)
        self.assertEqual(rest, b"")
        self.assertEqual(console_text_lines(frames), ["a", "b", "c"])

    def test_unknown_magic_is_skipped(self):
        junk = b"\xde\xad\xbe\xef" * 3
        buf = junk + prnt_frame("after junk")
        frames, _ = iter_frames(buf)
        self.assertEqual(len(frames), 1)
        self.assertEqual(frames[0].text, "after junk")

    def test_non_print_frames_are_not_text(self):
        chan = b"CHAN" + PROTOCOL_VERSION + struct.pack(">H", HEADER_SIZE + 4) + b"\x00\x00" + b"abcd"
        frames, _ = iter_frames(chan + prnt_frame("x"))
        self.assertEqual([f.magic for f in frames], [b"CHAN", b"PRNT"])
        self.assertEqual(console_text_lines(frames), ["x"])

    def test_bad_length_raises(self):
        bad = b"PRNT" + PROTOCOL_VERSION + struct.pack(">H", 4) + b"\x00\x00"
        with self.assertRaises(VConsoleError):
            iter_frames(bad)


class FakeConsoleServer:
    """Minimal stand-in for the game's VConsole2 listener."""

    def __init__(self, greeting=("booting", "PregameHud - visible"), port=0):
        self.sock = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
        self.sock.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        self.sock.bind(("127.0.0.1", port))
        self.sock.listen(4)
        self.port = self.sock.getsockname()[1]
        self.received = []
        self.greeting = greeting
        self.drop_first_after_greeting = False
        self.connections = 0
        self._active_conns = []
        self._stop = threading.Event()
        self.thread = threading.Thread(target=self._serve, daemon=True)
        self.thread.start()

    def _serve(self):
        while not self._stop.is_set():
            try:
                conn, _ = self.sock.accept()
            except OSError:
                return
            self.connections += 1
            self._active_conns.append(conn)
            threading.Thread(
                target=self._handle, args=(conn, self.connections), daemon=True
            ).start()

    def drop_clients(self):
        for conn in list(self._active_conns):
            try:
                conn.shutdown(socket.SHUT_RDWR)
            except OSError:
                pass
            try:
                conn.close()
            except OSError:
                pass
        self._active_conns.clear()

    def _handle(self, conn, conn_num):
        with conn:
            try:
                for line in self.greeting:
                    conn.sendall(prnt_frame(line + "\n"))
            except OSError:
                return
            if self.drop_first_after_greeting and conn_num == 1:
                return
            buf = b""
            while not self._stop.is_set():
                try:
                    conn.settimeout(0.3)
                    chunk = conn.recv(4096)
                except socket.timeout:
                    continue
                except OSError:
                    return
                if not chunk:
                    return
                buf += chunk
                while len(buf) >= HEADER_SIZE:
                    total = struct.unpack(">H", buf[8:10])[0]
                    if len(buf) < total:
                        break
                    frame, buf = buf[:total], buf[total:]
                    self.received.append(frame)
                    cmd = frame[HEADER_SIZE:].rstrip(b"\x00").decode()
                    try:
                        conn.sendall(prnt_frame("echo " + cmd + "\n"))
                    except OSError:
                        return

    def close(self):
        self._stop.set()
        self.drop_clients()
        self.sock.close()


class ClientTests(unittest.TestCase):
    def setUp(self):
        self.server = FakeConsoleServer()
        self.vc = VConsole2(port=self.server.port)

    def tearDown(self):
        self.vc.close()
        self.server.close()

    def test_connect_send_and_read(self):
        self.vc.connect(wait_seconds=5)
        self.assertTrue(self.vc.connected)
        self.assertTrue(self.vc.wait_for("PregameHud", timeout=5))
        self.vc.send("demo_pause")
        self.assertTrue(self.vc.wait_for("echo demo_pause", timeout=5))
        self.assertEqual(len(self.server.received), 1)
        self.assertEqual(self.server.received[0][:4], b"CMND")
        self.assertEqual(self.server.received[0][12:].rstrip(b"\x00"), b"demo_pause")

    def test_connect_retries_until_listening(self):
        # Grab a port, release it, connect with retry, then start the server.
        probe = socket.socket()
        probe.bind(("127.0.0.1", 0))
        port = probe.getsockname()[1]
        probe.close()
        vc = VConsole2(port=port)
        holder = {}

        def late_server():
            time.sleep(1.2)
            holder["srv"] = FakeConsoleServer(port=port)

        threading.Thread(target=late_server, daemon=True).start()
        try:
            vc.connect(wait_seconds=10, retry_interval=0.2)
            self.assertTrue(vc.connected)
        finally:
            vc.close()
            if "srv" in holder:
                holder["srv"].close()

    def test_connect_times_out(self):
        vc = VConsole2(port=1)  # nothing listens on port 1
        with self.assertRaises(VConsoleError):
            vc.connect(wait_seconds=0.6, retry_interval=0.2)

    def test_poll_drains_lines(self):
        self.vc.connect(wait_seconds=5)
        self.vc.wait_for("booting", timeout=5)
        first = self.vc.poll()
        self.assertIn("booting", first)
        self.assertEqual(self.vc.poll(), [])

    def test_send_without_connection_raises(self):
        with self.assertRaises(VConsoleError):
            self.vc.send("demo_pause")

    def test_peer_disconnect_updates_connected_and_wakes_wait_for(self):
        self.vc.connect(wait_seconds=5)
        self.assertTrue(self.vc.wait_for("PregameHud", timeout=5))
        t0 = time.monotonic()
        threading.Timer(0.15, self.server.drop_clients).start()
        found = self.vc.wait_for("never-arrives", timeout=5.0)
        elapsed = time.monotonic() - t0
        self.assertFalse(found)
        self.assertLess(elapsed, 2.0, "wait_for should abort promptly on peer disconnect")
        self.assertFalse(self.vc.connected)

    def test_send_auto_reconnects_after_peer_drops(self):
        self.server.drop_first_after_greeting = True
        vc = VConsole2(port=self.server.port, reconnect_attempts=2, reconnect_wait=5.0,
                       reconnect_interval=0.1)
        try:
            vc.connect(wait_seconds=5)
            # Wait briefly for the first connection to be dropped by the peer.
            deadline = time.monotonic() + 3.0
            while vc.connected and time.monotonic() < deadline:
                time.sleep(0.05)
            self.assertFalse(vc.connected)
            vc.send("tv_nochat 1")
            self.assertTrue(vc.connected)
            self.assertTrue(vc.wait_for("echo tv_nochat 1", timeout=5))
            self.assertEqual(vc.stats()["reconnect_count"], 1)
            self.assertGreaterEqual(self.server.connections, 2)
        finally:
            vc.close()

    def test_send_aborts_immediately_when_peer_process_is_dead(self):
        alive = {"ok": True}
        vc = VConsole2(port=self.server.port, reconnect_attempts=2, reconnect_wait=5.0,
                       is_alive=lambda: alive["ok"])
        try:
            vc.connect(wait_seconds=5)
            self.assertTrue(vc.wait_for("PregameHud", timeout=5))
            self.server.drop_clients()
            deadline = time.monotonic() + 2.0
            while vc.connected and time.monotonic() < deadline:
                time.sleep(0.05)
            alive["ok"] = False
            t0 = time.monotonic()
            with self.assertRaises(VConsoleDisconnectedError):
                vc.send("demo_pause")
            self.assertLess(time.monotonic() - t0, 1.0)
            self.assertEqual(vc.stats()["reconnect_count"], 0)
        finally:
            vc.close()

    def test_send_after_close_raises_closed_error(self):
        self.vc.connect(wait_seconds=5)
        self.vc.close()
        with self.assertRaises(VConsoleClosedError):
            self.vc.send("demo_pause")

    def test_ping_confirms_echo_roundtrip(self):
        self.vc.connect(wait_seconds=5)
        self.assertTrue(self.vc.ping(timeout=3.0))


class FrameDataclassTests(unittest.TestCase):
    def test_text_strips_nul_decode(self):
        frame = Frame(b"PRNT", 40, PRNT_PREAMBLE + b"hola\x00")
        self.assertEqual(frame.text, "hola")


if __name__ == "__main__":
    unittest.main()

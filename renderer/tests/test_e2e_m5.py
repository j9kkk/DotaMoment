"""M5 End-to-End Integration Tests for Renderer v2 (E2E-7 & Zero-Code Hero/Template)."""

from __future__ import annotations

import hashlib
import http.server
import json
import os
import shutil
import socketserver
import subprocess
import tempfile
import threading
import unittest
from unittest import mock
import urllib.request

import asset_cache
import catalog_loader
import compositor
import templates


class _AssetHTTPHandler(http.server.BaseHTTPRequestHandler):
    token = "e2e-m5-token"
    assets_by_hash: dict[str, bytes] = {}
    hits: list[str] = []

    def do_GET(self):  # noqa: N802
        auth = self.headers.get("Authorization", "")
        if auth != f"Bearer {self.token}":
            self.send_response(401)
            self.end_headers()
            return
        prefix = "/api/worker/assets/sha256/"
        if not self.path.startswith(prefix):
            self.send_response(404)
            self.end_headers()
            return
        sha = self.path[len(prefix):]
        data = self.assets_by_hash.get(sha)
        if data is None:
            self.send_response(404)
            self.end_headers()
            return
        self.hits.append(sha)
        self.send_response(200)
        self.send_header("Content-Type", "application/octet-stream")
        self.send_header("X-Content-SHA256", sha)
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def log_message(self, fmt, *args):  # noqa: A002
        return


def _read_bytes(path: str) -> bytes:
    with open(path, "rb") as fh:
        return fh.read()


class TestM5E2EWorkerAndEvolution(unittest.TestCase):
    def test_e2e_7_remote_worker_zero_templates_dir_fetches_all_assets_and_renders_mp4(self):
        """E2E-7: Remote worker with NO local templates/ directory fetches BGM, beats,
        extensionless LUT (.cube), SFX wav, and portrait via SHA-256 and renders valid MP4."""
        if shutil.which("ffmpeg") is None:
            self.skipTest("ffmpeg not available")

        repo_root = os.path.abspath(os.path.join(os.path.dirname(__file__), "..", ".."))
        lut_src = os.path.join(repo_root, "templates", "_assets", "luts", "cyber_neon.cube")
        bgm_src = os.path.join(repo_root, "templates", "_assets", "bgm", "epic.mp3")
        beats_src = os.path.join(repo_root, "templates", "_assets", "bgm", "epic.beats.json")
        sfx_src = os.path.join(repo_root, "templates", "_assets", "sfx", "esports_clean", "hit.wav")

        with tempfile.TemporaryDirectory(prefix="m5-e2e7-") as tmp:
            portrait_bytes = (
                b"\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x02\x00\x00\x00\x02"
                b"\x08\x02\x00\x00\x00\xfd\xd4\x9as\x00\x00\x00\x12IDATx\x9cc\xf8\xcf"
                b"\xc0\xc0\xc0\xc0\xc0\xc0\x00\x00\x00\x18\x00\x07\x12\x8a\x03\xb5\x00"
                b"\x00\x00\x00IEND\xaeB`\x82"
            )
            file_map = {
                "_assets/luts/cyber_neon.cube": _read_bytes(lut_src),
                "_assets/bgm/epic.mp3": _read_bytes(bgm_src),
                "_assets/bgm/epic.beats.json": _read_bytes(beats_src),
                "_assets/sfx/esports_clean/hit.wav": _read_bytes(sfx_src),
                "_assets/heroes/cosmic_bard.png": portrait_bytes,
            }
            manifest = []
            by_hash = {}
            for rel, data in file_map.items():
                sha = hashlib.sha256(data).hexdigest()
                by_hash[sha] = data
                manifest.append({"rel_path": rel, "sha256": sha, "size_bytes": len(data), "kind": "asset"})

            _AssetHTTPHandler.assets_by_hash = by_hash
            _AssetHTTPHandler.hits = []
            httpd = socketserver.TCPServer(("127.0.0.1", 0), _AssetHTTPHandler)
            port = httpd.server_address[1]
            t = threading.Thread(target=httpd.serve_forever, daemon=True)
            t.start()

            try:
                def http_fetcher(digest: str) -> bytes:
                    req = urllib.request.Request(
                        f"http://127.0.0.1:{port}/api/worker/assets/sha256/{digest}",
                        headers={"Authorization": f"Bearer {_AssetHTTPHandler.token}"},
                    )
                    with urllib.request.urlopen(req, timeout=10) as resp:
                        return resp.read()

                # Start from a real Go-resolved snapshot schema (zero local templates/ dir).
                with open(os.path.join(repo_root, "renderer", "resolved_templates.json"), "r", encoding="utf-8") as fh:
                    bundle = json.load(fh)
                snap = dict(next(t for t in bundle["templates"] if t["id"] == "hero-aura-16x9"))
                snap["id"] = "custom-remote-cyber-16x9"
                snap["name"] = "远程赛博测试"
                snap["canvas"] = {"width": 640, "height": 360, "fps": 30}
                snap["intro"] = {**snap["intro"], "enabled": False, "duration_sec": 0.0}
                snap["outro"] = {**snap["outro"], "enabled": False, "duration_sec": 0.0}
                snap["transition"] = {**snap["transition"], "duration_sec": 0.0}
                snap["audio"] = {**snap["audio"], "bgm_file": "_assets/bgm/epic.mp3", "bgm_volume": 0.2}
                snap["editing"] = {**snap["editing"], "mode": "none", "preset": "none"}
                snap["effects"] = {
                    **snap["effects"],
                    "lut_file": "_assets/luts/cyber_neon.cube",
                    "hero_theme_inject": True,
                }
                snap["events"] = [{"plugin": "kill_counter", "params": {"trigger": "multikill"}}]
                snap["assets"] = manifest

                cache = asset_cache.AssetCache(os.path.join(tmp, "asset_cache"))
                resolved = cache.ensure_template_assets(snap, fetcher=http_fetcher, templates_dir=None)
                self.assertEqual(len(resolved), len(manifest))
                self.assertEqual(len(_AssetHTTPHandler.hits), len(manifest))

                # Second prefetch hits local content-addressed disk cache (0 additional HTTP requests).
                resolved2 = cache.ensure_template_assets(snap, fetcher=http_fetcher, templates_dir=None)
                self.assertEqual(resolved, resolved2)
                self.assertEqual(len(_AssetHTTPHandler.hits), len(manifest))

                # Generate a short 3s synthetic clip MP4.
                clip_mp4 = os.path.join(tmp, "clip-01.mp4")
                subprocess.run(
                    [
                        "ffmpeg", "-y", "-hide_banner", "-loglevel", "error",
                        "-f", "lavfi", "-i", "testsrc2=size=640x360:rate=30:duration=3",
                        "-f", "lavfi", "-i", "sine=frequency=440:duration=3",
                        "-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac",
                        clip_mp4,
                    ],
                    check=True,
                )

                tpl = templates.Template.from_snapshot(snap).with_resolved_assets(resolved)
                out_mp4 = os.path.join(tmp, "final.mp4")
                work_dir = os.path.join(tmp, "work")
                empty_tpl_dir = os.path.join(tmp, "empty_templates")
                os.makedirs(work_dir, exist_ok=True)
                os.makedirs(empty_tpl_dir, exist_ok=True)

                # Strictly isolate worker from any container-baked /templates directory!
                plan_out: dict = {}
                with mock.patch.dict(os.environ, {"TEMPLATES_DIR": empty_tpl_dir}):
                    compositor.compose_template(
                        tpl,
                        [clip_mp4],
                        ["TRIPLE KILL"],
                        out_mp4,
                        meta={
                            "hero_name": "npc_dota_hero_cosmic_bard",
                            "match_id": 950007,
                            "steam32_id": 50007,
                            "kills": 12,
                            "deaths": 0,
                            "assists": 15,
                            "win": True,
                        },
                        work_dir=work_dir,
                        clip_events=[[{"offset": 1.2, "type": "kill", "detail": "cosmic_bard_star_hymn"}]],
                        plan_out=plan_out,
                    )
                self.assertTrue(os.path.isfile(out_mp4))
                self.assertGreater(os.path.getsize(out_mp4), 1024)
                # Verify via ffprobe that output contains valid h264 video + aac audio + >= 2.5s duration.
                if shutil.which("ffprobe"):
                    probe = subprocess.run(
                        [
                            "ffprobe", "-v", "error", "-show_streams", "-show_format",
                            "-of", "json", out_mp4,
                        ],
                        check=True, capture_output=True, text=True,
                    )
                    info = json.loads(probe.stdout)
                    codecs = {s.get("codec_name") for s in info.get("streams", [])}
                    self.assertIn("h264", codecs)
                    self.assertIn("aac", codecs)
                    self.assertGreaterEqual(float(info["format"]["duration"]), 2.5)
            finally:
                httpd.shutdown()
                httpd.server_close()

    def test_e2e_1b_python_catalog_handles_zero_code_new_hero(self):
        """E2E-1 (Python side): load_catalog resolves brand-new hero from catalog JSON with 0 code edits."""
        with tempfile.TemporaryDirectory(prefix="m5-cat-") as tmp:
            cat_path = os.path.join(tmp, "catalog.json")
            with open(cat_path, "w", encoding="utf-8") as f:
                json.dump({
                    "schema_version": 2,
                    "catalog_hash": "e2e-cosmic-bard-hash",
                    "heroes": [
                        {"id": 999, "slug": "cosmic_bard", "cn": "星界吟游诗人"},
                    ],
                    "hero_aliases": {"bard": "cosmic_bard"},
                    "scenes": [
                        {"type": "big_ultimate", "label": "BIG ULTIMATE", "label_cn": "完美团控", "high_impact": True, "color": "#c084fc"},
                    ],
                }, f, ensure_ascii=False)

            cat = catalog_loader.load_catalog(cat_path)
            self.assertEqual(cat.hero_cn_by_slug["cosmic_bard"], "星界吟游诗人")
            self.assertEqual(cat.hero_aliases["bard"], "cosmic_bard")
            self.assertEqual(cat.scene_label_cn["BIG ULTIMATE"], "完美团控")
            self.assertIn("big_ultimate", cat.high_impact_scenes)


if __name__ == "__main__":
    unittest.main()

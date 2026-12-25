"""M2-C1 unit & contract tests: catalog_loader, asset_cache, style_registry,
master.json v2 schema compliance, and Claim v2 worker protocol."""
from __future__ import annotations

import hashlib
import json
import os
import shutil
import sys
import tempfile
import threading
import unittest
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from unittest import mock

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))

import asset_cache  # noqa: E402
import audio_beats  # noqa: E402
import catalog_loader  # noqa: E402
import compositor_assets  # noqa: E402
import compositor_cards  # noqa: E402
import heroes  # noqa: E402
import recorder  # noqa: E402
import style_registry  # noqa: E402
import templates  # noqa: E402
import worker  # noqa: E402

REPO_ROOT = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
SCHEMAS_DIR = os.path.join(REPO_ROOT, "docs", "schemas")


def _try_jsonschema():
    try:
        import jsonschema  # type: ignore
        import referencing  # type: ignore
        return jsonschema, referencing
    except ImportError:
        return None, None


class CatalogLoaderTests(unittest.TestCase):
    def test_loads_embedded_catalog_and_resolves_heroes_scenes(self):
        cat = catalog_loader.load_catalog()
        self.assertGreaterEqual(cat.schema_version, 1)
        self.assertEqual(len(cat.catalog_hash), 64)
        self.assertGreaterEqual(len(cat.hero_cn_by_slug), 128)
        self.assertGreaterEqual(len(cat.scene_label_cn), 27)
        self.assertEqual(heroes.hero_cn("npc_dota_hero_antimage"), "敌法师")
        self.assertEqual(heroes.hero_slug("zeus"), "zuus")
        self.assertEqual(heroes.clip_label_cn("RAMPAGE"), "五杀暴走")
        self.assertTrue(catalog_loader.is_high_impact_scene("rampage"))
        self.assertTrue(catalog_loader.is_high_impact_scene("ultra_kill"))
        self.assertFalse(catalog_loader.is_high_impact_scene("solo_kill"))

    def test_default_template_id_comes_from_resolved_bundle_not_hardcode(self):
        self.assertFalse(hasattr(templates, "DEFAULT_TEMPLATE_ID"))
        tid = templates.default_template_id()
        self.assertRegex(tid, templates.TEMPLATE_ID_RE)
        tpl = templates.load_template(tid)
        self.assertEqual(tpl.id, tid)
        self.assertTrue(tpl.is_default)


class StyleRegistryTests(unittest.TestCase):
    def test_builtin_styles_registered_and_extensible(self):
        self.assertTrue({"classic", "esports_pro", "phonk_dark"}.issubset(set(style_registry.CARD_STYLES.names())))
        self.assertTrue({"classic", "douyin_viral", "phonk_cyber"}.issubset(set(style_registry.HEADLINE_STYLES.names())))
        self.assertTrue({"pill", "esports_banner", "phonk_slash", "douyin_fire"}.issubset(set(style_registry.BADGE_STYLES.names())))
        self.assertTrue({"esports_bar", "phonk_bar", "minimal_caption"}.issubset(set(style_registry.CALLOUT_STYLES.names())))

        # Unknown style degrades cleanly to the registry default.
        self.assertIs(
            style_registry.CARD_STYLES.resolve("nonexistent_future_style"),
            style_registry.CARD_STYLES.resolve("classic"),
        )
        self.assertEqual(style_registry.get_card_theme("phonk_dark").scanlines, True)
        self.assertEqual(style_registry.get_card_theme("esports_pro").scanlines, False)
        self.assertEqual(style_registry.get_callout_theme("minimal_caption").hide_tag, True)

        # Custom style registration works without touching core dispatchers.
        reg = style_registry.StyleRegistry("demo", default_name="base")

        @reg.register("base")
        def _base():
            return "base"

        @reg.register("neon")
        def _neon():
            return "neon"

        self.assertEqual(reg.resolve("neon")(), "neon")
        self.assertEqual(reg.resolve("unknown")(), "base")
        # Ensure importing compositor_cards / compositor_assets populated registries
        self.assertIsNotNone(compositor_cards.render_card_png)
        self.assertIsNotNone(compositor_assets.render_badge_png)


class AssetCacheTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.mkdtemp(prefix="asset-cache-test-")
        self.cache_dir = os.path.join(self.tmp, "cache")
        self.cache = asset_cache.AssetCache(self.cache_dir, max_bytes=1024)

    def tearDown(self):
        shutil.rmtree(self.tmp, ignore_errors=True)

    def test_fetch_verify_cache_hit_and_corrupt_refetch(self):
        data = b"fake-bgm-mp3-payload-123456"
        digest = hashlib.sha256(data).hexdigest()
        snap = {
            "id": "demo-tpl",
            "assets": [
                {"rel_path": "_assets/bgm/demo.mp3", "sha256": digest, "size_bytes": len(data), "kind": "bgm"},
            ],
        }
        calls = []

        def fetcher(sha):
            calls.append(sha)
            return [data[:10], data[10:]]

        # 1. Cache miss -> fetched, verified, atomically published.
        resolved = self.cache.ensure_template_assets(snap, fetcher=fetcher)
        self.assertEqual(calls, [digest])
        cached_path = resolved["_assets/bgm/demo.mp3"]
        self.assertTrue(os.path.isfile(cached_path))
        self.assertFalse(any(n.endswith(".part") for n in os.listdir(os.path.dirname(cached_path))))

        # 2. Second call -> disk cache hit, fetcher not invoked.
        resolved2 = self.cache.ensure_template_assets(snap, fetcher=fetcher)
        self.assertEqual(calls, [digest])
        self.assertEqual(resolved2["_assets/bgm/demo.mp3"], cached_path)

        # 3. Corrupted cached file -> detected and transparently re-fetched.
        with open(cached_path, "wb") as fh:
            fh.write(b"corrupted")
        resolved3 = self.cache.ensure_template_assets(snap, fetcher=fetcher)
        self.assertEqual(len(calls), 2)
        with open(resolved3["_assets/bgm/demo.mp3"], "rb") as fh:
            self.assertEqual(fh.read(), data)

    def test_security_rejections_whitelist_sha_size_and_path_traversal(self):
        good = b"hello-world"
        good_sha = hashlib.sha256(good).hexdigest()
        other_sha = hashlib.sha256(b"other").hexdigest()

        # Whitelist reject
        with self.assertRaises(asset_cache.AssetCacheError):
            self.cache.ensure_asset(good_sha, fetcher=lambda _: good, whitelist={other_sha})

        # SHA-256 mismatch reject (must not publish corrupt target)
        with self.assertRaises(asset_cache.AssetCacheError):
            self.cache.ensure_asset(good_sha, fetcher=lambda _: b"tampered", whitelist={good_sha})
        self.assertFalse(os.path.exists(self.cache.path_for_hash(good_sha)))

        # Declared size over max_bytes reject
        with self.assertRaises(asset_cache.AssetCacheError):
            self.cache.ensure_asset(good_sha, fetcher=lambda _: good, expected_size=2048)

        # Actual streamed size over max_bytes reject
        big = b"x" * 2048
        big_sha = hashlib.sha256(big).hexdigest()
        with self.assertRaises(asset_cache.AssetCacheError):
            self.cache.ensure_asset(big_sha, fetcher=lambda _: big)

        # Path traversal reject
        for bad_path in ("../etc/passwd", "/etc/passwd", "a/../../b", ""):
            with self.assertRaises(asset_cache.AssetCacheError):
                asset_cache.validate_rel_path(bad_path)


class MasterManifestV2SchemaTests(unittest.TestCase):
    def test_persist_master_conforms_strictly_to_master_v2_schema(self):
        tmp = tempfile.mkdtemp(prefix="master-v2-schema-")
        try:
            highlights_v2 = {
                "schema_version": 2,
                "analyzer_version": "v2.0.0+deadbeef1234",
                "match_id": 8800001234,
                "steam32_id": 123456789,
                "player_slot": 128,
                "tick_rate": 30,
                "hero_id": 97,
                "hero_slug": "magnataur",
                "game_mode": 22,
                "lobby_type": 7,
                "win": True,
                "duration_sec": 2410.5,
                "game_start_tick": 2700,
                "kda": {"kills": 12, "deaths": 0, "assists": 19},
                "clips": [
                    {
                        "id": "clip-1",
                        "type": "triple_kill",
                        "label": "TRIPLE KILL",
                        "start_tick": 45000,
                        "end_tick": 45900,
                        "start_sec": 1500.0,
                        "end_sec": 1530.0,
                        "score": 78,
                        "camera": {
                            "mode": "player_view",
                            "reason": "rule:skillshot",
                            "cues": [
                                {"at_sec": 2.5, "mode": "directed", "subject_slot": 128, "shoulder_view": True},
                            ],
                        },
                    },
                    {
                        "id": "clip-2",
                        "type": "big_ultimate",
                        "label": "BIG ULTIMATE",
                        "start_tick": 60000,
                        "end_tick": 60750,
                        "start_sec": 2000.0,
                        "end_sec": 2025.0,
                        "score": 65,
                        "camera": {"mode": "hero_chase", "reason": "default"},
                    },
                ],
            }
            clips, spec_idx, tick_rate = recorder.parse_highlights(highlights_v2)
            meta = recorder.parse_match_meta(highlights_v2)
            self.assertEqual(spec_idx, 5)
            self.assertEqual(meta.hero_slug, "magnataur")
            self.assertEqual((meta.kills, meta.deaths, meta.assists), (12, 0, 19))
            self.assertEqual(meta.match_duration_sec, 2410.5)
            self.assertEqual(meta.analyzer_version, "v2.0.0+deadbeef1234")

            r = recorder.ReplayRenderer(
                outputs_dir=os.path.join(tmp, "out"),
                work_dir=os.path.join(tmp, "work"),
                clips_dir=os.path.join(tmp, "clips"),
                hud_mode="clean",
                node_id="gpu-node-01",
            )
            os.makedirs(r.work_dir, exist_ok=True)
            c1 = os.path.join(r.work_dir, "c1.mp4")
            c2 = os.path.join(r.work_dir, "c2.mp4")
            for p in (c1, c2):
                with open(p, "wb") as fh:
                    fh.write(b"0000mp4data" * 32)
            r._clip_capture_stats[c1] = {
                "total_frames": 1800,
                "dup_frames": 12,
                "dup_ratio": 0.0067,
                "eff_fps": 59.6,
                "max_dup_run": 1,
            }
            mdir = r.master_dir(meta)
            go_sig = "1234567890abcdef" * 4
            with mock.patch.object(recorder, "probe_duration", return_value=28.5):
                r.persist_master(
                    mdir, clips, [c1, c2], meta, tick_rate,
                    signature=go_sig, highlights_snapshot=highlights_v2,
                )

            with open(os.path.join(mdir, recorder.MASTER_MANIFEST_NAME), encoding="utf-8") as fh:
                manifest = json.load(fh)

            jsonschema, referencing = _try_jsonschema()
            if jsonschema is not None and referencing is not None:
                with open(os.path.join(SCHEMAS_DIR, "master.v2.schema.json"), encoding="utf-8") as fh:
                    master_schema = json.load(fh)
                with open(os.path.join(SCHEMAS_DIR, "highlights.v2.schema.json"), encoding="utf-8") as fh:
                    hl_schema = json.load(fh)
                registry = referencing.Registry().with_resources([
                    (master_schema["$id"], referencing.Resource.from_contents(master_schema)),
                    (hl_schema["$id"], referencing.Resource.from_contents(hl_schema)),
                ])
                validator = jsonschema.Draft202012Validator(master_schema, registry=registry)
                validator.validate(manifest)
            else:
                self.assertEqual(manifest["schema_version"], 2)
                self.assertEqual(manifest["signature"], go_sig)
                self.assertEqual(manifest["node_id"], "gpu-node-01")
        finally:
            shutil.rmtree(tmp, ignore_errors=True)


class ClaimV2AndRemoteAssetWorkerTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.mkdtemp(prefix="claim-v2-worker-")
        self.bgm_bytes = b"ID3-fake-mp3-audio-payload"
        self.bgm_sha = hashlib.sha256(self.bgm_bytes).hexdigest()
        self.beats_bytes = json.dumps({
            "bpm": 128.0, "beat_offset": 0.1, "bar_sec": 1.875,
            "drops": [12.0, 28.0], "best_drop_sec": 12.0, "duration_sec": 60.0,
        }).encode("utf-8")
        self.beats_sha = hashlib.sha256(self.beats_bytes).hexdigest()
        self.assets_by_sha = {
            self.bgm_sha: self.bgm_bytes,
            self.beats_sha: self.beats_bytes,
        }
        self.recorded_claims = []
        self.asset_requests = []
        self.master_commits = []
        self.presign_download_urls = []
        self.released_jobs = []
        self.posted_results = []
        self.s3_objects = {}
        self.s3_presign_response = None
        self.force_claim_status = None
        self.queued_jobs = []
        self._lock = threading.Lock()
        outer = self

        class Handler(BaseHTTPRequestHandler):
            protocol_version = "HTTP/1.1"

            def log_message(self, *args):
                pass

            def _send_json(self, code, obj=None):
                body = json.dumps(obj).encode("utf-8") if obj is not None else b""
                self.send_response(code)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                if body:
                    self.wfile.write(body)

            def do_POST(self):
                length = int(self.headers.get("Content-Length") or 0)
                body = self.rfile.read(length)
                if self.path == "/api/worker/claim":
                    req_json = json.loads(body.decode("utf-8") or "{}")
                    with outer._lock:
                        outer.recorded_claims.append({
                            "body": req_json,
                            "proto_hdr": self.headers.get("X-Worker-Protocol-Version"),
                            "node_hdr": self.headers.get("X-Worker-Node-ID"),
                        })
                        forced = outer.force_claim_status
                        job = outer.queued_jobs.pop(0) if (forced is None and outer.queued_jobs) else None
                    if forced is not None:
                        return self._send_json(forced, {"error": "upgrade required"})
                    return self._send_json(200, job) if job else self._send_json(204)
                if self.path == "/api/worker/masters/commit":
                    with outer._lock:
                        outer.master_commits.append(json.loads(body.decode("utf-8") or "{}"))
                    return self._send_json(200, {"ok": True})
                if self.path.endswith("/release"):
                    with outer._lock:
                        outer.released_jobs.append(json.loads(body.decode("utf-8") or "{}"))
                    return self._send_json(200, {"ok": True})
                if self.path.endswith("/heartbeat"):
                    return self._send_json(200, {"ok": True})
                if self.path.endswith("/result"):
                    with outer._lock:
                        outer.posted_results.append(self.path)
                    return self._send_json(200, {"ok": True})
                return self._send_json(404, {"error": "not found"})

            def do_GET(self):
                if self.path.startswith("/api/worker/assets/sha256/"):
                    sha = self.path.rsplit("/", 1)[-1]
                    with outer._lock:
                        outer.asset_requests.append(sha)
                    blob = outer.assets_by_sha.get(sha)
                    if blob is None:
                        return self._send_json(404, {"error": "not found"})
                    self.send_response(200)
                    self.send_header("Content-Type", "application/octet-stream")
                    self.send_header("Content-Length", str(len(blob)))
                    self.end_headers()
                    self.wfile.write(blob)
                    return
                if self.path.startswith("/s3-mock/"):
                    key = self.path[len("/s3-mock/"):]
                    blob = outer.s3_objects.get(key)
                    if blob is None:
                        return self._send_json(404, {"error": "s3 object not found"})
                    self.send_response(200)
                    self.send_header("Content-Type", "application/octet-stream")
                    self.send_header("Content-Length", str(len(blob)))
                    self.end_headers()
                    self.wfile.write(blob)
                    return
                if "/presign-download" in self.path:
                    with outer._lock:
                        outer.presign_download_urls.append(self.path)
                        resp_obj = outer.s3_presign_response
                    if resp_obj is not None:
                        return self._send_json(200, resp_obj)
                    return self._send_json(200, {"available": False})
                return self._send_json(404, {"error": "not found"})

        self.server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.url = "http://127.0.0.1:%d" % self.server.server_address[1]
        self.thread = threading.Thread(target=self.server.serve_forever, daemon=True)
        self.thread.start()

    def tearDown(self):
        self.server.shutdown()
        self.server.server_close()
        shutil.rmtree(self.tmp, ignore_errors=True)

    def test_claim_v2_handshake_and_426_upgrade_error(self):
        plane = worker.ControlPlane(
            self.url,
            worker_id="gpu-01",
            node_id="vol-a",
            features=("segmenter.standard", "segmenter.montage"),
        )
        self.assertIsNone(plane.claim())
        self.assertEqual(len(self.recorded_claims), 1)
        rec = self.recorded_claims[0]
        self.assertEqual(rec["proto_hdr"], "2")
        self.assertEqual(rec["node_hdr"], "vol-a")
        self.assertEqual(rec["body"]["protocol_version"], 2)
        self.assertEqual(rec["body"]["worker_id"], "gpu-01")
        self.assertEqual(rec["body"]["node_id"], "vol-a")
        self.assertEqual(rec["body"]["features"], ["segmenter.standard", "segmenter.montage"])

        self.force_claim_status = 426
        with self.assertRaises(worker.WorkerProtocolError):
            plane.claim()

    def test_worker_consumes_template_snapshot_and_fetches_remote_assets_without_local_templates_dir(self):
        # Load a real Go-resolved snapshot and point its BGM + .beats.json at our mock control-plane assets.
        bundle_path = templates.default_resolved_bundle_path()
        with open(bundle_path, encoding="utf-8") as fh:
            bundle = json.load(fh)
        snap = dict(bundle["templates"][0])
        snap["audio"] = dict(snap["audio"], bgm_file="_assets/bgm/remote-track.mp3")
        snap["assets"] = [
            {"rel_path": "_assets/bgm/remote-track.mp3", "sha256": self.bgm_sha, "size_bytes": len(self.bgm_bytes), "kind": "bgm"},
            {"rel_path": "_assets/bgm/remote-track.beats.json", "sha256": self.beats_sha, "size_bytes": len(self.beats_bytes), "kind": "beats"},
        ]

        seen = {}

        class InspectRenderer:
            supports_scoped_gpu_lock = True
            master_reused = True

            def __init__(self, template):
                self.template = template

            def render(self, highlights, dem_path, job_id, render_options=None, *, master_directive=None, analysis_id=""):
                seen["template"] = self.template
                seen["master_directive"] = master_directive
                seen["analysis_id"] = analysis_id
                out = os.path.join(self.template.directory or tempfile.gettempdir(), "ignored")
                out = os.path.join(outer_tmp, "%s.mp4" % job_id)
                with open(out, "wb") as fh:
                    fh.write(b"fake-video-bytes")
                return out

            def close(self):
                pass

        outer_tmp = self.tmp
        empty_templates_dir = os.path.join(self.tmp, "empty-templates")
        os.makedirs(empty_templates_dir, exist_ok=True)
        work_dir = os.path.join(self.tmp, "work")
        out_dir = os.path.join(self.tmp, "out")
        os.makedirs(work_dir, exist_ok=True)
        os.makedirs(out_dir, exist_ok=True)

        w = worker.RenderWorker(
            server_url=self.url,
            work_dir=work_dir,
            outputs_dir=out_dir,
            templates_dir=empty_templates_dir,
            renderer_factory=lambda prog, tpl: InspectRenderer(tpl),
            once=True,
        )
        w.process({
            "protocol_version": 2,
            "job_id": "job-v2-1",
            "match_id": 99123,
            "steam32_id": 555,
            "analysis_id": "an-xyz-1",
            "template_snapshot": snap,
            "master": {
                "action": "reuse_local",
                "signature": "e" * 64,
                "recorder_profile": {"width": 1920, "height": 1080, "fps": 60, "hud_mode": "clean"},
                "recorder_profile_hash": recorder.recorder_profile_hash(
                    {"width": 1920, "height": 1080, "fps": 60, "hud_mode": "clean"}
                ),
                "node_id": "local",
                "local_dir": os.path.join(self.tmp, "clips", "99123_555"),
            },
            "render_options": {"quality": "social", "bgm": "", "watermark": None, "custom_tag": ""},
            "highlights": {
                "schema_version": 2,
                "analyzer_version": "v2.0.0",
                "match_id": 99123,
                "steam32_id": 555,
                "player_slot": 0,
                "tick_rate": 30,
                "hero_slug": "antimage",
                "clips": [
                    {"id": "clip-1", "type": "triple_kill", "label": "TRIPLE KILL",
                     "start_tick": 1000, "end_tick": 1600, "start_sec": 33.3, "end_sec": 53.3},
                ],
            },
        })

        self.assertEqual(set(self.asset_requests), {self.bgm_sha, self.beats_sha})
        tpl = seen["template"]
        bgm_resolved = compositor_assets.resolve_bgm_path(tpl)
        self.assertIsNotNone(bgm_resolved)
        self.assertTrue(os.path.isfile(bgm_resolved))
        beats_resolved = tpl.resolve_asset("_assets/bgm/remote-track.beats.json")
        self.assertIsNotNone(beats_resolved)
        bm = audio_beats.load_beat_map(bgm_resolved, sidecar_path=beats_resolved)
        self.assertIsNotNone(bm)
        self.assertEqual(bm.bpm, 128.0)
        self.assertEqual(seen["analysis_id"], "an-xyz-1")
        self.assertEqual(seen["master_directive"]["action"], "reuse_local")

    def test_commit_local_master_and_download_s3_uses_remote_url_signature(self):
        plane = worker.ControlPlane(self.url, node_id="gpu-node-2")
        mdir = os.path.join(self.tmp, "clips", "777_888")
        os.makedirs(mdir, exist_ok=True)
        clip_path = os.path.join(mdir, "clip-01.mp4")
        with open(clip_path, "wb") as fh:
            fh.write(b"mp4-content")
        snap = {"schema_version": 2, "match_id": 777, "steam32_id": 888, "clips": []}
        with open(os.path.join(mdir, recorder.HIGHLIGHTS_SNAPSHOT_NAME), "w", encoding="utf-8") as fh:
            json.dump(snap, fh)
        prof = recorder.build_recorder_profile(1920, 1080, 60, "clean")
        mf = {
            "schema_version": 2,
            "match_id": 777,
            "steam32_id": 888,
            "signature": "a" * 64,
            "recorder_profile": prof,
            "recorder_profile_hash": recorder.recorder_profile_hash(prof),
            "storage_backend": "local",
            "node_id": "gpu-node-2",
            "analyzer_version": "v2.0.0+abc",
            "created_at": 1700000000,
            "clips": [{"file": "clip-01.mp4", "start_tick": 1, "end_tick": 2, "duration_sec": 1.0,
                       "camera": {"mode": "hero_chase", "reason": ""}}],
        }
        with open(os.path.join(mdir, recorder.MASTER_MANIFEST_NAME), "w", encoding="utf-8") as fh:
            json.dump(mf, fh)

        ok = plane.commit_local_master(
            777, 888, mdir, "a" * 64,
            recorder_profile=prof, analysis_id="an-1", analyzer_version="v2.0.0+abc",
        )
        self.assertTrue(ok)
        self.assertEqual(len(self.master_commits), 1)
        committed = self.master_commits[0]
        self.assertEqual(committed["storage_backend"], "local")
        self.assertEqual(committed["node_id"], "gpu-node-2")
        self.assertEqual(committed["signature"], "a" * 64)
        self.assertEqual(committed["analysis_id"], "an-1")
        self.assertEqual(committed["highlights_snapshot"], snap)

        # download_master_from_s3 honors directive remote_url with ?signature=...
        plane.download_master_from_s3(
            777, 888, mdir, "a" * 64,
            remote_url="/api/worker/masters/777/888/presign-download?signature=" + ("a" * 64),
        )
        self.assertEqual(
            self.presign_download_urls,
            ["/api/worker/masters/777/888/presign-download?signature=" + ("a" * 64)],
        )

    def test_default_compose_only_worker_executes_reuse_s3_directive_without_master_sync_env(self):
        """P1 regression: master_sync_enabled=False compose_only worker must honor master.action=='reuse_s3'."""
        sig = "b" * 64
        prof = recorder.build_recorder_profile(1920, 1080, 60, "clean")
        clip_bytes = b"0000ftypmp42-s3-clip-data"
        mf_dict = {
            "schema_version": 2,
            "match_id": 88101,
            "steam32_id": 77202,
            "signature": sig,
            "recorder_profile": prof,
            "recorder_profile_hash": recorder.recorder_profile_hash(prof),
            "storage_backend": "s3",
            "node_id": "s3",
            "analyzer_version": "v2.0.0",
            "created_at": 1700000000,
            "clips": [
                {
                    "file": "clip-01.mp4",
                    "start_tick": 1000,
                    "end_tick": 1600,
                    "duration_sec": 20.0,
                    "sha256": hashlib.sha256(clip_bytes).hexdigest(),
                    "camera": {"mode": "hero_chase", "reason": "default"},
                }
            ],
        }
        self.s3_objects["clip-01.mp4"] = clip_bytes
        self.s3_objects["master.json"] = json.dumps(mf_dict).encode("utf-8")
        self.s3_presign_response = {
            "available": True,
            "signature": sig,
            "clips_hash": sig,
            "files": [
                {"name": "master.json", "get_url": self.url + "/s3-mock/master.json"},
                {"name": "clip-01.mp4", "get_url": self.url + "/s3-mock/clip-01.mp4"},
            ],
        }

        work_dir = os.path.join(self.tmp, "s3-work")
        out_dir = os.path.join(self.tmp, "s3-out")
        clips_dir = os.path.join(self.tmp, "s3-clips")
        os.makedirs(work_dir, exist_ok=True)
        os.makedirs(out_dir, exist_ok=True)
        os.makedirs(clips_dir, exist_ok=True)

        w = worker.RenderWorker(
            server_url=self.url,
            work_dir=work_dir,
            outputs_dir=out_dir,
            clips_dir=clips_dir,
            capability=worker.WORKER_CAP_COMPOSE_ONLY,
            master_sync_enabled=False,
            once=True,
        )

        composed_paths = []

        def fake_compose(self_r, paths, labels, out_path, meta=None, **kw):
            composed_paths.extend(paths)
            with open(out_path, "wb") as fh:
                fh.write(b"composed-mp4")
            return out_path

        remote_url = "/api/worker/masters/88101/77202/presign-download?signature=" + sig
        with mock.patch.object(recorder.ReplayRenderer, "compose", fake_compose), \
                mock.patch.object(recorder, "probe_duration", return_value=20.0):
            w.process({
                "protocol_version": 2,
                "job_id": "job-s3-reuse-1",
                "match_id": 88101,
                "steam32_id": 77202,
                "analysis_id": "an-s3-1",
                "template_id": templates.default_template_id(),
                "master": {
                    "action": "reuse_s3",
                    "signature": sig,
                    "recorder_profile": prof,
                    "recorder_profile_hash": recorder.recorder_profile_hash(prof),
                    "remote_key": "masters/88101_77202/%s/" % sig,
                    "remote_url": remote_url,
                },
                "render_options": {"quality": "social", "bgm": "", "watermark": None, "custom_tag": ""},
                "highlights": {
                    "schema_version": 2,
                    "analyzer_version": "v2.0.0",
                    "match_id": 88101,
                    "steam32_id": 77202,
                    "player_slot": 0,
                    "tick_rate": 30,
                    "hero_slug": "antimage",
                    "clips": [
                        {
                            "id": "clip-1",
                            "type": "triple_kill",
                            "label": "TRIPLE KILL",
                            "start_tick": 1000,
                            "end_tick": 1600,
                            "start_sec": 33.3,
                            "end_sec": 53.3,
                            "camera": {"mode": "hero_chase", "reason": "default"},
                        }
                    ],
                },
            })

        self.assertEqual(self.presign_download_urls, [remote_url])
        self.assertEqual(self.released_jobs, [], "reuse_s3 必须成功拉取并合成，不得 release 退回 GPU 重录")
        self.assertEqual(len(self.posted_results), 1)
        self.assertEqual(len(composed_paths), 1)
        self.assertTrue(composed_paths[0].endswith("clip-01.mp4"))

    def test_download_master_from_s3_cleans_up_s3tmp_on_stream_failure_and_portrait_extensions(self):
        plane = worker.ControlPlane(self.url, node_id="gpu-node-3")
        sig = "f" * 64
        self.s3_presign_response = {
            "available": True,
            "signature": sig,
            "files": [
                {"name": "clip-01.mp4", "get_url": self.url + "/s3-mock/missing-object"},
            ],
        }
        mdir = os.path.join(self.tmp, "s3-fail-dir")
        with self.assertRaises(Exception):
            plane.download_master_from_s3(1, 2, mdir, sig)
        self.assertEqual(
            [f for f in os.listdir(mdir) if f.endswith(".s3tmp")],
            [],
            "S3 下载失败不得残留 .s3tmp 临时文件",
        )

        # Also verify Template.resolve_hero_portrait supports .webp/.jpg/.png
        webp_path = os.path.join(self.tmp, "antimage.webp")
        with open(webp_path, "wb") as fh:
            fh.write(b"RIFF....WEBP")
        tpl = templates.load_template(templates.default_template_id()).with_resolved_assets({
            "_assets/heroes/antimage.webp": webp_path,
        })
        self.assertEqual(tpl.resolve_hero_portrait("antimage"), webp_path)


if __name__ == "__main__":
    unittest.main()

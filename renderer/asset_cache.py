"""Content-addressed SHA-256 asset cache for remote render workers (D-03).

Remote workers do not need a shared ``templates/`` filesystem or image rebuild
when templates add/change BGM, ``.beats.json``, LUTs, SFX, fonts, or portraits.
``AssetCache`` validates every asset reference declared in a Claim v2
``template_snapshot.assets[]`` whitelist, checks local/cache hits by SHA-256,
streams misses from ``GET /api/worker/assets/sha256/{hash}``, enforces the
32 MiB cap + digest integrity, and atomically publishes via ``os.replace``.
"""

from __future__ import annotations

import hashlib
import logging
import os
import re
import tempfile
from typing import Any, Callable, Dict, Iterable, Mapping, Optional, Set, Union

log = logging.getLogger("asset_cache")

MAX_ASSET_BYTES = 32 * 1024 * 1024  # 32 MiB (matches Go templatespec.MaxAssetBytes)
_SHA256_RE = re.compile(r"^[a-f0-9]{64}$")

AssetFetcher = Callable[[str], Union[bytes, Iterable[bytes]]]


class AssetCacheError(RuntimeError):
    """Raised when an asset fails whitelist, size, path, or SHA-256 verification."""


def is_valid_sha256(value: str) -> bool:
    return bool(_SHA256_RE.match(str(value or "").strip()))


def validate_rel_path(rel_path: str) -> str:
    raw = str(rel_path or "").strip().replace("\\", "/")
    if not raw or raw.startswith("/") or ".." in raw.split("/"):
        raise AssetCacheError("非法素材相对路径: %r" % (rel_path,))
    norm = os.path.normpath(raw).replace("\\", "/")
    if norm.startswith("/") or norm == "." or norm == ".." or norm.startswith("../"):
        raise AssetCacheError("非法素材相对路径: %r" % (rel_path,))
    return norm


def file_sha256(path: str) -> str:
    h = hashlib.sha256()
    with open(path, "rb") as fh:
        while True:
            chunk = fh.read(1 << 16)
            if not chunk:
                break
            h.update(chunk)
    return h.hexdigest()


class AssetCache:
    """Content-addressed SHA-256 disk cache for template assets."""

    def __init__(self, cache_dir: str, *, max_bytes: int = MAX_ASSET_BYTES) -> None:
        self.cache_dir = os.path.abspath(cache_dir)
        self.max_bytes = max(1, int(max_bytes))

    def path_for_hash(self, digest: str) -> str:
        if not is_valid_sha256(digest):
            raise AssetCacheError("非法 SHA-256 哈希: %r" % (digest,))
        return os.path.join(self.cache_dir, "sha256", digest[:2], digest)

    @staticmethod
    def snapshot_whitelist(template_snapshot: Mapping[str, Any]) -> Set[str]:
        """Return the set of valid SHA-256 digests declared in ``template_snapshot.assets``."""
        allowed: Set[str] = set()
        for entry in template_snapshot.get("assets") or ():
            if not isinstance(entry, Mapping):
                continue
            digest = str(entry.get("sha256") or "").strip().lower()
            if is_valid_sha256(digest):
                allowed.add(digest)
        return allowed

    def ensure_asset(
        self,
        digest: str,
        *,
        fetcher: AssetFetcher,
        whitelist: Optional[Set[str]] = None,
        expected_size: Optional[int] = None,
        local_candidate: Optional[str] = None,
    ) -> str:
        """Ensure ``digest`` exists locally with verified SHA-256 and return its path."""
        sha = str(digest or "").strip().lower()
        if not is_valid_sha256(sha):
            raise AssetCacheError("非法素材 SHA-256: %r" % (digest,))
        if whitelist is not None and sha not in whitelist:
            raise AssetCacheError("素材哈希 %s 不在当前模板快照白名单中" % sha)
        if expected_size is not None and int(expected_size) > self.max_bytes:
            raise AssetCacheError(
                "素材 %s 声明大小 %d 超过上限 %d 字节" % (sha, int(expected_size), self.max_bytes)
            )

        # 1. Fast path: local templates_dir copy already has exact SHA-256.
        if local_candidate and os.path.isfile(local_candidate):
            try:
                if os.path.getsize(local_candidate) <= self.max_bytes and file_sha256(local_candidate) == sha:
                    return local_candidate
            except OSError:
                pass

        # 2. Content-addressed disk cache hit (verified on read to protect against corruption).
        target = self.path_for_hash(sha)
        if os.path.isfile(target):
            try:
                if os.path.getsize(target) <= self.max_bytes and file_sha256(target) == sha:
                    return target
                log.warning("asset cache corrupted for %s, re-fetching", sha)
            except OSError:
                pass

        # 3. Cache miss: fetch from control plane -> temp file -> verify size + sha256 -> atomic rename.
        parent = os.path.dirname(target)
        os.makedirs(parent, exist_ok=True)
        fd, tmp_path = tempfile.mkstemp(prefix=".asset-", suffix=".part", dir=parent)
        hasher = hashlib.sha256()
        total = 0
        try:
            with os.fdopen(fd, "wb") as fh:
                payload = fetcher(sha)
                if isinstance(payload, (bytes, bytearray)):
                    chunks: Iterable[bytes] = (bytes(payload),)
                else:
                    chunks = payload
                for chunk in chunks:
                    if not chunk:
                        continue
                    total += len(chunk)
                    if total > self.max_bytes:
                        raise AssetCacheError(
                            "素材 %s 实际大小超过上限 %d 字节" % (sha, self.max_bytes)
                        )
                    hasher.update(chunk)
                    fh.write(chunk)
                fh.flush()
                os.fsync(fh.fileno())
            got_sha = hasher.hexdigest()
            if got_sha != sha:
                raise AssetCacheError(
                    "素材 %s 完整性校验失败（实际 sha256=%s）" % (sha, got_sha)
                )
            if expected_size is not None and expected_size > 0 and total != int(expected_size):
                raise AssetCacheError(
                    "素材 %s 字节数不符（期望 %d，实际 %d）" % (sha, int(expected_size), total)
                )
            os.replace(tmp_path, target)
            return target
        except BaseException:
            try:
                os.unlink(tmp_path)
            except OSError:
                pass
            raise

    def ensure_template_assets(
        self,
        template_snapshot: Mapping[str, Any],
        *,
        fetcher: Optional[AssetFetcher] = None,
        templates_dir: Optional[str] = None,
    ) -> Dict[str, str]:
        """Resolve all ``template_snapshot.assets[]`` into ``{rel_path: local_path}``."""
        raw_assets = template_snapshot.get("assets") or ()
        if not raw_assets:
            return {}
        whitelist = self.snapshot_whitelist(template_snapshot)
        resolved: Dict[str, str] = {}
        for entry in raw_assets:
            if not isinstance(entry, Mapping):
                continue
            rel = validate_rel_path(str(entry.get("rel_path") or ""))
            sha = str(entry.get("sha256") or "").strip().lower()
            size_bytes = entry.get("size_bytes")
            local_cand = (
                os.path.join(templates_dir, rel.replace("/", os.sep))
                if templates_dir
                else None
            )
            if fetcher is None:
                # Offline mode: accept local copy or pre-populated cache without network fetch.
                if local_cand and os.path.isfile(local_cand):
                    resolved[rel] = local_cand
                    continue
                cached = self.path_for_hash(sha)
                if os.path.isfile(cached) and file_sha256(cached) == sha:
                    resolved[rel] = cached
                continue
            resolved[rel] = self.ensure_asset(
                sha,
                fetcher=fetcher,
                whitelist=whitelist,
                expected_size=int(size_bytes) if size_bytes is not None else None,
                local_candidate=local_cand,
            )
        return resolved

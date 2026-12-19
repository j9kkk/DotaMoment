#!/usr/bin/env python3
"""Fetch official Dota 2 hero portraits from Valve CDN into templates/_assets/heroes/.

Defaults to fetching the complete Dota 2 hero roster parsed from
``internal/analyzer/heroes.go`` (merged with ``renderer/heroes.py::HERO_CN_MAP``),
and optionally merges live OpenDota ``/api/heroes`` when ``--opendota`` is set.
Existing valid PNG files are skipped unless ``--force`` is set.
"""

from __future__ import annotations

import argparse
import concurrent.futures
import json
import os
import re
import sys
import time
import urllib.request
from typing import Iterable, List, Tuple

REPO_ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
sys.path.insert(0, os.path.join(REPO_ROOT, "renderer"))

from heroes import HERO_CN_MAP, hero_slug  # noqa: E402

VALVE_HERO_CDN = "https://cdn.cloudflare.steamstatic.com/apps/dota2/images/dota_react/heroes/%s.png"
OPENDOTA_HEROES_API = "https://api.opendota.com/api/heroes"
HEROES_GO_PATH = os.path.join(REPO_ROOT, "internal", "analyzer", "heroes.go")
PNG_MAGIC = b"\x89PNG\r\n\x1a\n"
MIN_PNG_BYTES = 1024

POPULAR_HEROES = (
    "antimage", "invoker", "phantom_assassin", "nevermore", "juggernaut",
    "pudge", "faceless_void", "ember_spirit", "storm_spirit", "puck",
    "rubick", "earthshaker", "enigma", "morphling", "monkey_king",
    "lina", "mars", "kunkka", "sven", "slark",
    "templar_assassin", "tinker", "void_spirit", "axe", "magnataur",
    "tiny", "queenofpain", "spectre", "terrorblade", "zuus",
    "drow_ranger", "sniper", "windrunner", "medusa", "ursa",
    "lion", "marci", "dawnbreaker", "kez", "ringmaster",
)

_GO_NPC_RE = re.compile(r'"(npc_dota_hero_[a-z0-9_]+)"')


def is_valid_png_file(path: str) -> bool:
    if not os.path.isfile(path) or os.path.getsize(path) < MIN_PNG_BYTES:
        return False
    try:
        with open(path, "rb") as fh:
            return fh.read(len(PNG_MAGIC)) == PNG_MAGIC
    except OSError:
        return False


def load_heroes_from_go(path: str = HEROES_GO_PATH) -> List[str]:
    if not os.path.isfile(path):
        return []
    with open(path, "r", encoding="utf-8") as fh:
        return _GO_NPC_RE.findall(fh.read())


def load_heroes_from_opendota(timeout: int = 15) -> List[str]:
    req = urllib.request.Request(
        OPENDOTA_HEROES_API,
        headers={"User-Agent": "DotaMoment-AssetFetcher/1.0"},
    )
    with urllib.request.urlopen(req, timeout=timeout) as resp:
        payload = json.loads(resp.read().decode("utf-8"))
    return [entry["name"] for entry in payload if isinstance(entry, dict) and entry.get("name")]


def collect_all_hero_slugs(include_opendota: bool = False) -> List[str]:
    raw: List[str] = []
    raw.extend(load_heroes_from_go())
    raw.extend(HERO_CN_MAP.keys())
    if include_opendota:
        raw.extend(load_heroes_from_opendota())
    seen = set()
    slugs: List[str] = []
    for item in raw:
        s = hero_slug(item)
        if s and s not in seen:
            seen.add(s)
            slugs.append(s)
    return sorted(slugs)


def fetch_one(slug: str, out_dir: str, force: bool = False, retries: int = 2) -> Tuple[str, str]:
    dest = os.path.join(out_dir, "%s.png" % slug)
    if not force and is_valid_png_file(dest):
        return slug, "skip"
    url = VALVE_HERO_CDN % slug
    req = urllib.request.Request(url, headers={"User-Agent": "DotaMoment-AssetFetcher/1.0"})
    tmp = dest + ".tmp"
    last_err = "unknown"
    for attempt in range(retries + 1):
        try:
            with urllib.request.urlopen(req, timeout=20) as resp:
                data = resp.read()
            if len(data) < MIN_PNG_BYTES or not data.startswith(PNG_MAGIC):
                last_err = "invalid_png(%dB)" % len(data)
            else:
                with open(tmp, "wb") as fh:
                    fh.write(data)
                os.replace(tmp, dest)
                return slug, "ok(%dB)" % len(data)
        except Exception as exc:  # noqa: BLE001
            last_err = str(exc)
        finally:
            if os.path.exists(tmp):
                try:
                    os.remove(tmp)
                except OSError:
                    pass
        if attempt < retries:
            time.sleep(0.5 * (attempt + 1))
    return slug, "err:%s" % last_err


def fetch_heroes(slugs: Iterable[str], out_dir: str, force: bool = False, workers: int = 12) -> int:
    os.makedirs(out_dir, exist_ok=True)
    normalized = []
    seen = set()
    for raw in slugs:
        s = hero_slug(raw)
        if s and s not in seen:
            seen.add(s)
            normalized.append(s)
    ok = skip = err = 0
    with concurrent.futures.ThreadPoolExecutor(max_workers=workers) as pool:
        for slug, status in pool.map(lambda s: fetch_one(s, out_dir, force=force), normalized):
            if status.startswith("ok"):
                ok += 1
            elif status == "skip":
                skip += 1
            else:
                err += 1
                print("FAIL %s: %s" % (slug, status), file=sys.stderr)
    print("heroes fetched: total=%d ok=%d skip=%d err=%d dir=%s" % (len(normalized), ok, skip, err, out_dir))
    return 0 if err == 0 else 1


def main() -> int:
    parser = argparse.ArgumentParser(description="Fetch Valve CDN Dota 2 hero portraits.")
    parser.add_argument("--all", action="store_true", help="Fetch all heroes (default)")
    parser.add_argument("--popular", action="store_true", help="Fetch only top 40 popular heroes")
    parser.add_argument("--opendota", action="store_true", help="Also merge live OpenDota /api/heroes roster")
    parser.add_argument("--force", action="store_true", help="Re-download existing valid PNGs")
    parser.add_argument("--workers", type=int, default=12, help="Concurrent download workers (default: 12)")
    parser.add_argument("--out", default=os.path.join(REPO_ROOT, "templates", "_assets", "heroes"))
    parser.add_argument("heroes", nargs="*", help="Specific hero slugs/npc names (default: complete roster)")
    args = parser.parse_args()
    if args.heroes:
        targets = args.heroes
    elif args.popular and not args.all:
        targets = list(POPULAR_HEROES)
    else:
        targets = collect_all_hero_slugs(include_opendota=args.opendota)
    return fetch_heroes(targets, args.out, force=args.force, workers=max(1, args.workers))


if __name__ == "__main__":
    raise SystemExit(main())

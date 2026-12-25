"""Dota 2 hero Simplified-Chinese names and match-stat text formatters.

Backed by Go-exported ``renderer/catalog.json`` via :mod:`catalog_loader`
(Architecture Decision D-04: zero duplicated static hero/scene maps in Python).
"""

from __future__ import annotations

import os
from typing import Any, Mapping, Optional, Tuple

from catalog_loader import is_high_impact_scene, load_catalog


def hero_slug(npc_name: str) -> str:
    """Normalize a Valve hero internal name or alias to canonical hero slug."""
    raw = (npc_name or "").strip().lower()
    if not raw:
        return ""
    for prefix in ("npc_dota_hero_", "npc_dota_"):
        if raw.startswith(prefix):
            raw = raw[len(prefix):]
            break
    return load_catalog().hero_aliases.get(raw, raw)


def hero_display_name(raw: str) -> str:
    """Format a hero slug or internal hero name into Title Case English fallback."""
    name = (raw or "").strip()
    for prefix in ("npc_dota_hero_", "npc_dota_"):
        if name.startswith(prefix):
            name = name[len(prefix):]
            break
    return name.replace("_", " ").title()


def hero_cn(npc_name: str) -> str:
    """Map hero slug / internal name to Simplified Chinese name via catalog.json."""
    raw = (npc_name or "").strip()
    if not raw:
        return ""
    slug = hero_slug(raw)
    cn = load_catalog().hero_cn_by_slug.get(slug)
    if cn:
        return cn
    return hero_display_name(raw)


def clip_label_cn(label: str) -> str:
    """Map standard highlight scene type or label to Simplified Chinese via catalog.json."""
    raw = (label or "").strip()
    if not raw:
        return "高光时刻"
    key = " ".join(raw.upper().replace("_", " ").split())
    return load_catalog().scene_label_cn.get(key, raw)


def find_hero_portrait(npc_name: str, templates_dir: Optional[str] = None) -> Optional[str]:
    """Locate a cached local hero portrait under ``<templates_dir>/_assets/heroes/``."""
    slug = hero_slug(npc_name)
    if not slug or not templates_dir:
        return None
    heroes_dir = os.path.join(templates_dir, "_assets", "heroes")
    for ext in (".png", ".jpg", ".jpeg", ".webp"):
        candidate = os.path.join(heroes_dir, slug + ext)
        if os.path.isfile(candidate):
            return candidate
    return None


def _extract_field(obj: Any, key: str) -> Any:
    if obj is None:
        return None
    if isinstance(obj, Mapping):
        return obj.get(key)
    return getattr(obj, key, None)


def _optional_int(value: Any) -> Optional[int]:
    if value is None or isinstance(value, bool):
        return None
    if isinstance(value, int):
        return value
    try:
        return int(value)
    except (TypeError, ValueError):
        return None


def extract_kda_tuple(highlights: Any) -> Optional[Tuple[int, int, int]]:
    """Return ``(kills, deaths, assists)`` from v2 nested ``kda`` or flat stats."""
    if highlights is None:
        return None
    nested = _extract_field(highlights, "kda")
    if isinstance(nested, Mapping):
        k = _optional_int(nested.get("kills"))
        d = _optional_int(nested.get("deaths"))
        a = _optional_int(nested.get("assists"))
        if k is None and d is None and a is None:
            return None
        return (k or 0, d or 0, a or 0)
    k = _optional_int(_extract_field(highlights, "kills"))
    d = _optional_int(_extract_field(highlights, "deaths"))
    a = _optional_int(_extract_field(highlights, "assists"))
    if k is None and d is None and a is None:
        return None
    return (k or 0, d or 0, a or 0)


def format_kda(highlights: Any) -> str:
    """Format K/D/A as ``"18 / 2 / 11"`` when stats exist, else ``""``."""
    tup = extract_kda_tuple(highlights)
    if tup is None:
        return ""
    return "%d / %d / %d" % tup


def format_result_cn(highlights: Any) -> str:
    """Format match outcome: ``True -> "胜利"``, ``False -> "惜败"``, else ``""``."""
    win = _extract_field(highlights, "win")
    if win is True:
        return "胜利"
    if win is False:
        return "惜败"
    return ""


__all__ = [
    "clip_label_cn",
    "extract_kda_tuple",
    "find_hero_portrait",
    "format_kda",
    "format_result_cn",
    "hero_cn",
    "hero_display_name",
    "hero_slug",
    "is_high_impact_scene",
]

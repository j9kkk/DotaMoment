"""Declarative style registries & theme tokens for Pillow overlay renderers.

Replaces scattered ``if style == "phonk_dark"`` / ``is_phonk`` / ``classic``
conditional branches across ``compositor_assets.py`` and ``compositor_cards.py``
with clean, extensible registries ready for M4-A template expansion.
"""

from __future__ import annotations

from dataclasses import dataclass
from typing import Any, Callable, Dict, Mapping, Optional, Tuple

RGB = Tuple[int, int, int]
RGBA = Tuple[int, int, int, int]


@dataclass(frozen=True)
class CardTheme:
    top_bg: RGB
    bottom_bg: RGB
    spot_alpha: int
    slash_alpha: int
    scanlines: bool = False
    rgb_split_title: bool = False


@dataclass(frozen=True)
class HeadlineTheme:
    top_scrim_alpha: int
    scrim_rgb: RGB
    pill_bg: RGBA
    dock_bg: RGBA
    ghost_hero_bg: bool = False
    rgb_split_title: bool = False


@dataclass(frozen=True)
class CalloutTheme:
    bg_rgba: RGBA
    border_alpha: int
    fixed_border: Optional[RGBA] = None
    hide_tag: bool = False


CARD_THEMES: Dict[str, CardTheme] = {
    "esports_pro": CardTheme(
        top_bg=(8, 12, 22),
        bottom_bg=(18, 26, 44),
        spot_alpha=42,
        slash_alpha=20,
        scanlines=False,
        rgb_split_title=False,
    ),
    "phonk_dark": CardTheme(
        top_bg=(9, 6, 14),
        bottom_bg=(22, 9, 24),
        spot_alpha=52,
        slash_alpha=26,
        scanlines=True,
        rgb_split_title=True,
    ),
}

HEADLINE_THEMES: Dict[str, HeadlineTheme] = {
    "douyin_viral": HeadlineTheme(
        top_scrim_alpha=195,
        scrim_rgb=(6, 10, 20),
        pill_bg=(12, 18, 32, 220),
        dock_bg=(10, 14, 24, 225),
        ghost_hero_bg=False,
        rgb_split_title=False,
    ),
    "phonk_cyber": HeadlineTheme(
        top_scrim_alpha=215,
        scrim_rgb=(10, 6, 16),
        pill_bg=(22, 8, 24, 215),
        dock_bg=(16, 8, 22, 225),
        ghost_hero_bg=True,
        rgb_split_title=True,
    ),
}

CALLOUT_THEMES: Dict[str, CalloutTheme] = {
    "esports_bar": CalloutTheme(bg_rgba=(10, 15, 28, 208), border_alpha=195),
    "phonk_bar": CalloutTheme(bg_rgba=(16, 8, 22, 214), border_alpha=225),
    "minimal_caption": CalloutTheme(
        bg_rgba=(8, 12, 20, 185),
        border_alpha=70,
        fixed_border=(255, 255, 255, 70),
        hide_tag=True,
    ),
}


class StyleRegistry:
    """Generic named-renderer registry with explicit default fallback."""

    def __init__(self, kind: str, default_name: str) -> None:
        self.kind = kind
        self.default_name = default_name
        self._handlers: Dict[str, Callable[..., Any]] = {}

    def register(self, *names: str) -> Callable[[Callable[..., Any]], Callable[..., Any]]:
        def _decorator(fn: Callable[..., Any]) -> Callable[..., Any]:
            for name in names:
                key = str(name).strip().lower()
                if not key:
                    raise ValueError("empty style name for %s registry" % self.kind)
                self._handlers[key] = fn
            return fn
        return _decorator

    def resolve(self, name: Optional[str]) -> Callable[..., Any]:
        key = str(name or "").strip().lower()
        if key in self._handlers:
            return self._handlers[key]
        if self.default_name in self._handlers:
            return self._handlers[self.default_name]
        raise KeyError("style %r not registered in %s registry" % (name, self.kind))

    def names(self) -> Tuple[str, ...]:
        return tuple(sorted(self._handlers.keys()))


CARD_STYLES = StyleRegistry("card", default_name="classic")
HEADLINE_STYLES = StyleRegistry("headline", default_name="classic")
BADGE_STYLES = StyleRegistry("badge", default_name="pill")
CALLOUT_STYLES = StyleRegistry("callout", default_name="esports_bar")
COVER_LAYOUTS = StyleRegistry("cover", default_name="esports_classic")
EVENT_PLUGINS = StyleRegistry("event", default_name="chapter_card")


def get_card_theme(style: str) -> CardTheme:
    return CARD_THEMES.get(str(style or "").strip().lower(), CARD_THEMES["esports_pro"])


def get_headline_theme(style: str) -> HeadlineTheme:
    return HEADLINE_THEMES.get(str(style or "").strip().lower(), HEADLINE_THEMES["douyin_viral"])


def get_callout_theme(style: str) -> CalloutTheme:
    return CALLOUT_THEMES.get(str(style or "").strip().lower(), CALLOUT_THEMES["esports_bar"])

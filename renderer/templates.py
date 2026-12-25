"""Resolved template snapshot loader for the DotaMoment renderer.

Per Architecture Decision D-02, Go ``internal/templatespec`` is the sole
authority for YAML parsing, single-layer ``_bases/`` inheritance merging,
defaults, validation, and content hashing.  Python consumes Go-resolved
``TemplateSpec v2`` snapshots directly via :meth:`Template.from_snapshot`
(from the ``claim v2`` payload in production, or from Go-exported
``renderer/resolved_templates.json`` in local CLI/tests).
"""

from __future__ import annotations

import json
import os
import re
from dataclasses import dataclass, field, replace
from typing import Any, Dict, List, Mapping, Optional, Tuple

from heroes import (
    extract_kda_tuple, format_kda, format_result_cn, hero_cn,
    hero_display_name, hero_slug,
)

TEMPLATE_ID_RE = re.compile(r"^[a-z0-9][a-z0-9_-]{0,63}$")
RESOLVED_BUNDLE_FILENAME = "resolved_templates.json"


class TemplateError(ValueError):
    """模板快照缺失或格式非法。"""


@dataclass(frozen=True)
class Layout:
    mode: str
    crop_width_ratio: float
    blur_sigma: float
    fg_y_ratio: float


@dataclass(frozen=True)
class Card:
    enabled: bool
    duration_sec: float
    title_template: str
    subtitle_template: str
    style: str = "classic"
    show_hero_portrait: bool = False
    cta_text: str = ""


@dataclass(frozen=True)
class Transition:
    type: str
    duration_sec: float


@dataclass(frozen=True)
class Badge:
    enabled: bool
    position: str
    margin_x: int
    margin_y: int
    accent_color: str
    style: str = "pill"
    animate: str = "none"
    bilingual: bool = False


@dataclass(frozen=True)
class Audio:
    bgm_file: str
    bgm_volume: float
    duck_game_volume: float
    smart_duck: bool = False
    loudnorm: bool = False
    sfx_pack: str = ""


@dataclass(frozen=True)
class Watermark:
    enabled: bool = False
    text: str = "DotaMoment"
    position: str = "bottom_right"
    margin_x: int = 36
    margin_y: int = 28
    opacity: float = 0.65


@dataclass(frozen=True)
class Headline:
    enabled: bool = False
    top_title_template: str = ""
    top_subtitle_template: str = ""
    bottom_stats_template: str = ""
    accent_color: str = "#ffb020"
    style: str = "classic"
    show_hero_portrait: bool = False
    cta_text: str = ""
    secondary_color: str = "#ffffff"


@dataclass(frozen=True)
class Effects:
    color_grade: str = "none"
    vignette: float = 0.0
    clip_flash: str = "none"
    clip_flash_sec: float = 0.12
    rgb_glitch: bool = False
    impact_shake: bool = False
    bg_dim: float = 0.0
    fg_frame: bool = False
    progress_bar: bool = False
    progress_bar_color: str = ""
    audio_fade_sec: float = 0.0
    lut_file: str = ""
    hero_theme_inject: bool = False


@dataclass(frozen=True)
class Editing:
    mode: str = "none"
    preset: str = "none"
    sequencing: str = "chronological"
    hook_preview: bool = False
    trim_dead_air: bool = False
    speed_ramp: bool = False
    climax_speed: float = 0.50
    climax_zoom: float = 1.0
    climax_shake: bool = False
    spell_bloom: float = 0.0
    cinema_bars: float = 0.0
    hit_stop_sec: float = 0.0
    impact_sfx: bool = False
    target_clip_sec: float = 11.0


@dataclass(frozen=True)
class CalloutConfig:
    enabled: bool = False
    duration_sec: float = 3.0
    delay_sec: float = 0.4
    style: str = "esports_bar"
    position: str = "bottom_center"


@dataclass(frozen=True)
class AssetRef:
    rel_path: str
    sha256: str
    size_bytes: int
    kind: str


@dataclass(frozen=True)
class EventPlugin:
    plugin: str
    params: Dict[str, Any] = field(default_factory=dict)


@dataclass(frozen=True)
class Template:
    id: str
    name: str
    description: str
    aspect: str
    width: int
    height: int
    fps: int
    is_default: bool
    layout: Layout
    intro: Card
    outro: Card
    transition: Transition
    badge: Badge
    audio: Audio
    directory: str = ""
    watermark: Watermark = Watermark()
    headline: Headline = Headline()
    effects: Effects = Effects()
    editing: Editing = Editing()
    callout: CalloutConfig = CalloutConfig()
    spec_version: int = 2
    template_hash: str = ""
    tier: str = "free"
    extra_credits: int = 0
    status: str = "ga"
    tags: Tuple[str, ...] = ()
    assets: Tuple[AssetRef, ...] = ()
    required_features: Tuple[str, ...] = ("segmenter.standard",)
    events: Tuple[EventPlugin, ...] = ()
    resolved_assets: Tuple[Tuple[str, str], ...] = ()

    def with_resolved_assets(self, asset_map: Mapping[str, str]) -> "Template":
        """Return a copy of this template with ``AssetCache`` resolved local paths."""
        items = tuple(sorted((str(k).replace("\\", "/"), str(v)) for k, v in asset_map.items() if k and v))
        return replace(self, resolved_assets=items)

    def resolve_asset(self, rel_path: str) -> Optional[str]:
        """Look up a pre-fetched local asset path from ``resolved_assets``."""
        if not rel_path or not self.resolved_assets:
            return None
        norm = str(rel_path).strip().replace("\\", "/")
        while norm.startswith("./"):
            norm = norm[2:]
        while norm.startswith("../"):
            norm = norm[3:]
        asset_dict = dict(self.resolved_assets)
        candidates = [norm]
        if self.id and not norm.startswith(self.id + "/") and not norm.startswith("_assets/"):
            candidates.append(f"{self.id}/{norm}")
        for cand in candidates:
            hit = asset_dict.get(cand)
            if hit and os.path.isfile(hit):
                return hit
        return None

    def resolve_hero_portrait(self, slug: str) -> Optional[str]:
        """Resolve a cached hero portrait across supported image extensions."""
        clean = str(slug or "").strip().lower()
        if not clean:
            return None
        for ext in (".png", ".jpg", ".jpeg", ".webp"):
            hit = self.resolve_asset(f"_assets/heroes/{clean}{ext}")
            if hit:
                return hit
        return None

    def bgm_path(self) -> Optional[str]:
        """Absolute BGM path (checking ``AssetCache`` first), or ``None``."""
        name = (self.audio.bgm_file or "").strip()
        if not name:
            return None
        cached = self.resolve_asset(name)
        if cached:
            return cached
        if os.path.isabs(name):
            return name
        return os.path.join(self.directory, name)

    @classmethod
    def from_snapshot(
        cls,
        data: Mapping[str, Any],
        *,
        directory: str = "",
        resolved_assets: Optional[Mapping[str, str]] = None,
    ) -> "Template":
        """Deserialize a Go-resolved ``TemplateSpec v2`` dict (zero YAML/merge logic)."""
        if not isinstance(data, Mapping):
            raise TemplateError("template snapshot 应为对象，实际为 %s" % type(data).__name__)
        tid = str(data.get("id") or "").strip()
        if not tid or not TEMPLATE_ID_RE.match(tid):
            raise TemplateError("非法模板快照 id: %r" % (tid,))
        spec_ver = int(data.get("spec_version", 2))
        if spec_ver != 2:
            raise TemplateError("不支持的 template_snapshot spec_version=%r（仅支持 2）" % (spec_ver,))

        canvas = data.get("canvas")
        if not isinstance(canvas, Mapping):
            raise TemplateError("模板 %s 缺少 canvas 对象" % tid)
        try:
            width = int(canvas["width"])
            height = int(canvas["height"])
            fps = int(canvas["fps"])
            aspect = "9:16" if height > width else "16:9"

            lay = data["layout"]
            intro_d = data["intro"]
            outro_d = data["outro"]
            trans_d = data["transition"]
            badge_d = data["badge"]
            audio_d = data["audio"]
            wm_d = data["watermark"]
            hl_d = data["headline"]
            fx_d = data["effects"]
            ed_d = data["editing"]
            co_d = data["callout"]

            assets = tuple(
                AssetRef(
                    rel_path=str(a["rel_path"]),
                    sha256=str(a["sha256"]),
                    size_bytes=int(a["size_bytes"]),
                    kind=str(a["kind"]),
                )
                for a in (data.get("assets") or [])
            )
            events = tuple(
                EventPlugin(
                    plugin=str(ev["plugin"]),
                    params=dict(ev.get("params") or {}),
                )
                for ev in (data.get("events") or [])
            )

            return cls(
                id=tid,
                name=str(data.get("name") or tid),
                description=str(data.get("description") or ""),
                aspect=aspect,
                width=width,
                height=height,
                fps=fps,
                is_default=bool(data.get("is_default", False)),
                layout=Layout(
                    mode=str(lay["mode"]),
                    crop_width_ratio=float(lay["crop_width_ratio"]),
                    blur_sigma=float(lay["blur_sigma"]),
                    fg_y_ratio=float(lay["fg_y_ratio"]),
                ),
                intro=Card(
                    enabled=bool(intro_d["enabled"]),
                    duration_sec=float(intro_d["duration_sec"]),
                    title_template=str(intro_d.get("title_template") or ""),
                    subtitle_template=str(intro_d.get("subtitle_template") or ""),
                    style=str(intro_d.get("style") or "classic"),
                    show_hero_portrait=bool(intro_d.get("show_hero_portrait", False)),
                    cta_text=str(intro_d.get("cta_text") or ""),
                ),
                outro=Card(
                    enabled=bool(outro_d["enabled"]),
                    duration_sec=float(outro_d["duration_sec"]),
                    title_template=str(outro_d.get("title_template") or ""),
                    subtitle_template=str(outro_d.get("subtitle_template") or ""),
                    style=str(outro_d.get("style") or "classic"),
                    show_hero_portrait=bool(outro_d.get("show_hero_portrait", False)),
                    cta_text=str(outro_d.get("cta_text") or ""),
                ),
                transition=Transition(
                    type=str(trans_d["type"]),
                    duration_sec=float(trans_d["duration_sec"]),
                ),
                badge=Badge(
                    enabled=bool(badge_d["enabled"]),
                    position=str(badge_d["position"]),
                    margin_x=int(badge_d["margin_x"]),
                    margin_y=int(badge_d["margin_y"]),
                    accent_color=str(badge_d["accent_color"]),
                    style=str(badge_d.get("style") or "pill"),
                    animate=str(badge_d.get("animate") or "none"),
                    bilingual=bool(badge_d.get("bilingual", False)),
                ),
                audio=Audio(
                    bgm_file=str(audio_d.get("bgm_file") or ""),
                    bgm_volume=float(audio_d["bgm_volume"]),
                    duck_game_volume=float(audio_d["duck_game_volume"]),
                    smart_duck=bool(audio_d.get("smart_duck", False)),
                    loudnorm=bool(audio_d.get("loudnorm", False)),
                    sfx_pack=str(audio_d.get("sfx_pack") or ""),
                ),
                directory=directory,
                watermark=Watermark(
                    enabled=bool(wm_d["enabled"]),
                    text=str(wm_d.get("text") or ""),
                    position=str(wm_d["position"]),
                    margin_x=int(wm_d["margin_x"]),
                    margin_y=int(wm_d["margin_y"]),
                    opacity=float(wm_d["opacity"]),
                ),
                headline=Headline(
                    enabled=bool(hl_d["enabled"]),
                    top_title_template=str(hl_d.get("top_title_template") or ""),
                    top_subtitle_template=str(hl_d.get("top_subtitle_template") or ""),
                    bottom_stats_template=str(hl_d.get("bottom_stats_template") or ""),
                    accent_color=str(hl_d["accent_color"]),
                    style=str(hl_d["style"]),
                    show_hero_portrait=bool(hl_d.get("show_hero_portrait", False)),
                    cta_text=str(hl_d.get("cta_text") or ""),
                    secondary_color=str(hl_d["secondary_color"]),
                ),
                effects=Effects(
                    color_grade=str(fx_d["color_grade"]),
                    vignette=float(fx_d["vignette"]),
                    clip_flash=str(fx_d["clip_flash"]),
                    clip_flash_sec=float(fx_d["clip_flash_sec"]),
                    rgb_glitch=bool(fx_d["rgb_glitch"]),
                    impact_shake=bool(fx_d["impact_shake"]),
                    bg_dim=float(fx_d["bg_dim"]),
                    fg_frame=bool(fx_d["fg_frame"]),
                    progress_bar=bool(fx_d["progress_bar"]),
                    progress_bar_color=str(fx_d.get("progress_bar_color") or ""),
                    audio_fade_sec=float(fx_d["audio_fade_sec"]),
                    lut_file=str(fx_d.get("lut_file") or ""),
                    hero_theme_inject=bool(fx_d.get("hero_theme_inject", False)),
                ),
                editing=Editing(
                    mode=str(ed_d["mode"]),
                    preset=str(ed_d.get("preset") or "none"),
                    sequencing=str(ed_d.get("sequencing") or "chronological"),
                    hook_preview=bool(ed_d["hook_preview"]),
                    trim_dead_air=bool(ed_d["trim_dead_air"]),
                    speed_ramp=bool(ed_d["speed_ramp"]),
                    climax_speed=float(ed_d["climax_speed"]),
                    climax_zoom=float(ed_d["climax_zoom"]),
                    climax_shake=bool(ed_d["climax_shake"]),
                    spell_bloom=float(ed_d["spell_bloom"]),
                    cinema_bars=float(ed_d["cinema_bars"]),
                    hit_stop_sec=float(ed_d["hit_stop_sec"]),
                    impact_sfx=bool(ed_d["impact_sfx"]),
                    target_clip_sec=float(ed_d["target_clip_sec"]),
                ),
                callout=CalloutConfig(
                    enabled=bool(co_d["enabled"]),
                    duration_sec=float(co_d["duration_sec"]),
                    delay_sec=float(co_d["delay_sec"]),
                    style=str(co_d["style"]),
                    position=str(co_d["position"]),
                ),
                spec_version=spec_ver,
                template_hash=str(data.get("template_hash") or ""),
                tier=str(data.get("tier") or "free"),
                extra_credits=int(data.get("extra_credits") or 0),
                status=str(data.get("status") or "ga"),
                tags=tuple(str(t) for t in (data.get("tags") or [])),
                assets=assets,
                required_features=tuple(
                    str(f)
                    for f in (
                        data.get("required_features")
                        or (
                            ("segmenter.montage",)
                            if str(ed_d.get("mode") or "none").strip().lower() != "none"
                            else ("segmenter.standard",)
                        )
                    )
                ),
                events=events,
                resolved_assets=tuple(
                    sorted((str(k).replace("\\", "/"), str(v)) for k, v in (resolved_assets or {}).items() if k and v)
                ),
            )
        except (KeyError, TypeError, ValueError) as exc:
            raise TemplateError("模板快照 %s 字段缺失或类型非法: %s" % (tid, exc)) from exc


def default_templates_dir() -> str:
    """``TEMPLATES_DIR`` env, else ``/templates``, else the repo ``templates/``."""
    env = os.environ.get("TEMPLATES_DIR")
    if env:
        return env
    repo = os.path.join(os.path.dirname(os.path.dirname(os.path.abspath(__file__))), "templates")
    if os.path.isdir("/templates"):
        return "/templates"
    if os.path.isdir(repo):
        return repo
    return "/templates"


def default_resolved_bundle_path() -> str:
    """Path to Go-generated ``resolved_templates.json`` shipped alongside renderer code."""
    env = (os.environ.get("RESOLVED_TEMPLATES_JSON") or "").strip()
    if env:
        return env
    return os.path.join(os.path.dirname(os.path.abspath(__file__)), RESOLVED_BUNDLE_FILENAME)


def _load_resolved_bundle_raw(bundle_path: Optional[str] = None) -> Mapping[str, Any]:
    path = bundle_path or default_resolved_bundle_path()
    if not os.path.isfile(path):
        raise TemplateError("找不到 Go 导出的已解析模板包: %s" % path)
    try:
        with open(path, "r", encoding="utf-8") as fh:
            raw = json.load(fh)
    except (OSError, ValueError) as exc:
        raise TemplateError("读取已解析模板包 %s 失败: %s" % (path, exc)) from exc
    if not isinstance(raw, Mapping) or not isinstance(raw.get("templates"), list):
        raise TemplateError("已解析模板包 %s 缺少 templates 数组" % path)
    return raw


def _load_resolved_bundle(bundle_path: Optional[str] = None) -> Dict[str, Mapping[str, Any]]:
    raw = _load_resolved_bundle_raw(bundle_path)
    items = raw["templates"]
    by_id: Dict[str, Mapping[str, Any]] = {}
    for item in items:
        if isinstance(item, Mapping) and item.get("id"):
            by_id[str(item["id"])] = item
    return by_id


def default_template_id(bundle_path: Optional[str] = None) -> str:
    """Return the default template ID from Go-exported ``resolved_templates.json``."""
    raw = _load_resolved_bundle_raw(bundle_path)
    explicit = str(raw.get("default_template_id") or "").strip()
    if explicit and TEMPLATE_ID_RE.match(explicit):
        return explicit
    for item in raw["templates"]:
        if isinstance(item, Mapping) and item.get("is_default") and item.get("id"):
            return str(item["id"])
    ids = sorted(str(item["id"]) for item in raw["templates"] if isinstance(item, Mapping) and item.get("id"))
    if not ids:
        raise TemplateError("已解析模板包中没有任何模板")
    return ids[0]


# --------------------------------------------------------------------------- #
# placeholder formatting & separator cleanup
# --------------------------------------------------------------------------- #
class _SafeFormatDict(dict):
    def __missing__(self, key):  # noqa: D105 - missing placeholder renders empty
        return ""


def clean_formatted_text(text: str) -> str:
    """Drop empty segments around ``·`` separators so missing fields never leave ``· ·``."""
    if not text:
        return ""
    lines: List[str] = []
    for line in str(text).splitlines():
        if "·" in line:
            parts = [part.strip() for part in line.split("·")]
            parts = [part for part in parts if part]
            lines.append(" · ".join(parts))
        else:
            lines.append(line)
    return "\n".join(lines)


def format_template_text(template_str: str, context: Mapping[str, Any]) -> str:
    """Format a template text string and clean orphaned ``·`` separators."""
    if not template_str:
        return ""
    try:
        rendered = str(template_str).format_map(_SafeFormatDict(context))
    except (ValueError, IndexError, KeyError):
        return str(template_str)
    return clean_formatted_text(rendered)


def build_text_context(meta: Any, clip_count: int,
                       render_options: Optional[Mapping[str, Any]] = None) -> Dict[str, Any]:
    """Placeholders available in ``intro`` / ``outro`` / ``headline`` / ``watermark``."""
    if isinstance(meta, Mapping):
        hero_raw = meta.get("hero_name") or meta.get("hero_slug") or ""
        hero_cn_explicit = meta.get("hero_cn") or ""
        match_id = meta.get("match_id") or ""
        steam32 = meta.get("steam32_id") or ""
        meta_tag = meta.get("custom_tag") or ""
    else:
        hero_raw = getattr(meta, "hero_name", "") or getattr(meta, "hero_slug", "") or ""
        hero_cn_explicit = getattr(meta, "hero_cn", "") or ""
        match_id = getattr(meta, "match_id", "") or ""
        steam32 = getattr(meta, "steam32_id", "") or ""
        meta_tag = getattr(meta, "custom_tag", "") or ""

    hero_en = hero_display_name(str(hero_raw))
    hero_zh = str(hero_cn_explicit).strip() or hero_cn(str(hero_raw))

    opt_tag = ""
    if isinstance(render_options, Mapping):
        raw_tag = render_options.get("custom_tag")
        if raw_tag is not None:
            opt_tag = str(raw_tag).strip()
    custom_tag = opt_tag or str(meta_tag).strip()

    kda_tuple = extract_kda_tuple(meta)
    win_val = meta.get("win") if isinstance(meta, Mapping) else getattr(meta, "win", None)
    return {
        "hero_name": hero_en or "DOTA 2",
        "hero_cn": hero_zh or "DOTA 2",
        "hero_slug": hero_slug(str(hero_raw)),
        "kda": format_kda(meta),
        "kills": kda_tuple[0] if kda_tuple is not None else "",
        "deaths": kda_tuple[1] if kda_tuple is not None else "",
        "assists": kda_tuple[2] if kda_tuple is not None else "",
        "win": win_val if isinstance(win_val, bool) else None,
        "result_cn": format_result_cn(meta),
        "custom_tag": custom_tag,
        "match_id": match_id,
        "steam32_id": steam32,
        "clip_count": int(clip_count),
    }


# --------------------------------------------------------------------------- #
# loading (via Go-resolved snapshot bundle; zero YAML merging in Python)
# --------------------------------------------------------------------------- #
def load_template(
    template_id: str,
    templates_dir: Optional[str] = None,
    *,
    bundle_path: Optional[str] = None,
) -> Template:
    """Load one Go-resolved template by ID from ``resolved_templates.json``."""
    if not isinstance(template_id, str) or not TEMPLATE_ID_RE.match(template_id):
        raise TemplateError("非法模板 id %r（应匹配 ^[a-z0-9][a-z0-9_-]{0,63}$）" % (template_id,))
    root = templates_dir or default_templates_dir()
    by_id = _load_resolved_bundle(bundle_path)
    if template_id not in by_id:
        raise TemplateError("模板 %r 不存在于已解析模板包中" % (template_id,))
    directory = os.path.join(root, template_id)
    return Template.from_snapshot(by_id[template_id], directory=directory)


def load_templates(
    templates_dir: Optional[str] = None,
    *,
    bundle_path: Optional[str] = None,
) -> List[Template]:
    """Load all Go-resolved templates (sorted by id)."""
    root = templates_dir or default_templates_dir()
    by_id = _load_resolved_bundle(bundle_path)
    return [
        Template.from_snapshot(by_id[tid], directory=os.path.join(root, tid))
        for tid in sorted(by_id.keys())
    ]

"""Declarative template packages for the DotaMoment renderer.

A template is a directory ``<TEMPLATES_DIR>/<id>/template.yaml``.  The control
plane (P1-1) scans the same directory to publish ``GET /api/templates``, so the
schema here and the Go structs in ``internal/jobs`` must stay in lockstep:

    id, name, description, aspect, width, height, fps, is_default,
    layout{mode,crop_width_ratio,blur_sigma,fg_y_ratio},
    intro{enabled,duration_sec,title_template,subtitle_template},
    outro{enabled,duration_sec,title_template,subtitle_template},
    transition{type,duration_sec},
    badge{enabled,position,margin_x,margin_y,accent_color},
    audio{bgm_file,bgm_volume,duck_game_volume},
    watermark{enabled,text,position,margin_x,margin_y,opacity},
    headline{enabled,top_title_template,top_subtitle_template,bottom_stats_template,accent_color}

Missing or malformed templates raise :class:`TemplateError` with the offending
path and field, never a silent default.
"""

from __future__ import annotations

import os
import re
from dataclasses import dataclass
from typing import Any, Dict, List, Mapping, Optional

import yaml

from heroes import (
    extract_kda_tuple, format_kda, format_result_cn, hero_cn,
    hero_display_name, hero_slug,
)

DEFAULT_TEMPLATE_ID = "cinema-combat-16x9"
TEMPLATE_FILE = "template.yaml"
TEMPLATE_ID_RE = re.compile(r"^[a-z0-9][a-z0-9_-]{0,63}$")
ASPECT_RATIOS = {"16:9": (16.0, 9.0), "9:16": (9.0, 16.0)}
LAYOUT_MODES = ("fit", "blur_pad")
BADGE_POSITIONS = (
    "top_left", "top_right", "top_center",
    "bottom_left", "bottom_right", "bottom_center",
)
BADGE_STYLES = ("pill", "esports_banner", "phonk_slash", "douyin_fire")
BADGE_ANIMATIONS = ("none", "slide_in")
CARD_STYLES = ("classic", "esports_pro", "phonk_dark")
HEADLINE_STYLES = ("classic", "douyin_viral", "phonk_cyber")
COLOR_GRADES = ("none", "vivid_esports", "phonk_dark", "cinematic_gold", "natural_pro")
CLIP_FLASH_MODES = ("none", "white", "black")
CALLOUT_STYLES = ("esports_bar", "minimal_caption", "phonk_bar")
CALLOUT_POSITIONS = ("bottom_center", "bottom_left", "top_center")
WATERMARK_POSITIONS = (
    "top_left", "top_right", "bottom_left", "bottom_right",
)
#: ffmpeg ``xfade`` transition names we accept for ``transition.type``.
XFADE_TRANSITIONS = (
    "fade", "dissolve", "fadeblack", "fadewhite",
    "wipeleft", "wiperight", "wipeup", "wipedown",
    "slideleft", "slideright", "smoothleft", "smoothright",
    "circleopen", "circleclose", "hblur", "zoomin",
    "radial", "pixelize", "diagtl", "diagbr",
)
EDITING_MODES = ("none", "combat_fast", "cinema_montage")
HEX_COLOR_RE = re.compile(r"^#[0-9a-fA-F]{6}$")


class TemplateError(ValueError):
    """模板缺失或字段非法（消息里带模板路径与字段名，便于直接定位）。"""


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


@dataclass(frozen=True)
class Editing:
    mode: str = "none"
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

    def bgm_path(self) -> Optional[str]:
        """Absolute BGM path, or ``None`` when the template ships no BGM."""
        name = (self.audio.bgm_file or "").strip()
        if not name:
            return None
        if os.path.isabs(name):
            return name
        return os.path.join(self.directory, name)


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


# --------------------------------------------------------------------------- #
# field helpers (explicit types, explicit errors)
# --------------------------------------------------------------------------- #
def _fail(where: str, message: str) -> TemplateError:
    return TemplateError("%s: %s" % (where, message))


def _mapping(data: Any, where: str) -> Mapping:
    if not isinstance(data, dict):
        raise _fail(where, "应为映射（YAML object），实际为 %s" % type(data).__name__)
    return data


def _require(data: Mapping, key: str, where: str) -> Any:
    if key not in data or data[key] is None:
        raise _fail(where, "缺少必填字段 %s" % key)
    return data[key]


def _str(data: Mapping, key: str, where: str, *, required: bool = True,
         default: str = "") -> str:
    if key not in data or data[key] is None:
        if required:
            raise _fail(where, "缺少必填字段 %s" % key)
        return default
    value = data[key]
    if not isinstance(value, str):
        raise _fail(where, "字段 %s 应为字符串，实际为 %s" % (key, type(value).__name__))
    if required and not value.strip():
        raise _fail(where, "字段 %s 不能为空" % key)
    return value


def _bool(data: Mapping, key: str, where: str, *, default: Optional[bool] = None) -> bool:
    if key not in data or data[key] is None:
        if default is None:
            raise _fail(where, "缺少必填字段 %s" % key)
        return default
    value = data[key]
    if not isinstance(value, bool):
        raise _fail(where, "字段 %s 应为布尔值，实际为 %r" % (key, value))
    return value


def _number(data: Mapping, key: str, where: str, *, default: Optional[float] = None,
            minimum: Optional[float] = None, maximum: Optional[float] = None,
            exclusive_min: bool = False) -> float:
    if key not in data or data[key] is None:
        if default is None:
            raise _fail(where, "缺少必填字段 %s" % key)
        value = float(default)
    else:
        raw = data[key]
        if isinstance(raw, bool) or not isinstance(raw, (int, float)):
            raise _fail(where, "字段 %s 应为数值，实际为 %r" % (key, raw))
        value = float(raw)
    if minimum is not None:
        if exclusive_min and value <= minimum:
            raise _fail(where, "字段 %s 必须大于 %s，实际 %s" % (key, minimum, value))
        if not exclusive_min and value < minimum:
            raise _fail(where, "字段 %s 不能小于 %s，实际 %s" % (key, minimum, value))
    if maximum is not None and value > maximum:
        raise _fail(where, "字段 %s 不能大于 %s，实际 %s" % (key, maximum, value))
    return value


def _integer(data: Mapping, key: str, where: str, *, default: Optional[int] = None,
             minimum: Optional[int] = None, maximum: Optional[int] = None) -> int:
    if key not in data or data[key] is None:
        if default is None:
            raise _fail(where, "缺少必填字段 %s" % key)
        value = int(default)
    else:
        raw = data[key]
        if isinstance(raw, bool) or not isinstance(raw, int):
            raise _fail(where, "字段 %s 应为整数，实际为 %r" % (key, raw))
        value = int(raw)
    if minimum is not None and value < minimum:
        raise _fail(where, "字段 %s 不能小于 %d，实际 %d" % (key, minimum, value))
    if maximum is not None and value > maximum:
        raise _fail(where, "字段 %s 不能大于 %d，实际 %d" % (key, maximum, value))
    return value


# --------------------------------------------------------------------------- #
# schema validation
# --------------------------------------------------------------------------- #
def validate_template(data: Any, *, expected_id: Optional[str] = None,
                      path: str = TEMPLATE_FILE, directory: str = "") -> Template:
    """Validate a parsed YAML document and build a :class:`Template`."""
    where = path
    doc = _mapping(data, where)

    template_id = _str(doc, "id", where)
    if not TEMPLATE_ID_RE.match(template_id):
        raise _fail(where, "id %r 不匹配 ^[a-z0-9][a-z0-9_-]{0,63}$" % template_id)
    if expected_id is not None and template_id != expected_id:
        raise _fail(where, "id %r 与模板目录名 %r 不一致" % (template_id, expected_id))

    name = _str(doc, "name", where)
    description = _str(doc, "description", where, required=False)
    aspect = _str(doc, "aspect", where)
    if aspect not in ASPECT_RATIOS:
        raise _fail(where, "aspect %r 非法（可选 %s）" % (aspect, "/".join(ASPECT_RATIOS)))
    width = _integer(doc, "width", where, minimum=16, maximum=7680)
    height = _integer(doc, "height", where, minimum=16, maximum=7680)
    if width % 2 or height % 2:
        raise _fail(where, "width/height 必须为偶数（H.264 yuv420p），实际 %dx%d" % (width, height))
    ratio = float(width) / float(height)
    want = ASPECT_RATIOS[aspect][0] / ASPECT_RATIOS[aspect][1]
    if abs(ratio - want) > 0.02:
        raise _fail(where, "width:height=%dx%d 与 aspect %s 不一致" % (width, height, aspect))
    fps = _integer(doc, "fps", where, minimum=1, maximum=240)
    is_default = _bool(doc, "is_default", where, default=False)

    layout_doc = _mapping(_require(doc, "layout", where), "%s.layout" % where)
    lw = "%s.layout" % where
    mode = _str(layout_doc, "mode", lw)
    if mode not in LAYOUT_MODES:
        raise _fail(lw, "mode %r 非法（可选 %s）" % (mode, "/".join(LAYOUT_MODES)))
    layout = Layout(
        mode=mode,
        crop_width_ratio=_number(layout_doc, "crop_width_ratio", lw, default=1.0,
                                 minimum=0.1, maximum=1.0),
        blur_sigma=_number(layout_doc, "blur_sigma", lw, default=0.0,
                           minimum=0.0, maximum=200.0),
        fg_y_ratio=_number(layout_doc, "fg_y_ratio", lw, default=0.5,
                           minimum=0.0, maximum=1.0),
    )
    if mode == "blur_pad" and layout.crop_width_ratio > 0.98:
        raise _fail(lw, "blur_pad 模式需要 crop_width_ratio < 1（实际 %s）" % layout.crop_width_ratio)

    def _card(key: str) -> Card:
        cw = "%s.%s" % (where, key)
        card_doc = _mapping(_require(doc, key, where), cw)
        enabled = _bool(card_doc, "enabled", cw)
        duration = _number(card_doc, "duration_sec", cw, default=0.0, minimum=0.0, maximum=30.0)
        if enabled and duration <= 0:
            raise _fail(cw, "enabled=true 时 duration_sec 必须大于 0")
        card_style = _str(card_doc, "style", cw, required=False, default="classic")
        if card_style not in CARD_STYLES:
            raise _fail(cw, "style %r 非法（可选 %s）" % (card_style, "/".join(CARD_STYLES)))
        return Card(
            enabled=enabled,
            duration_sec=duration,
            title_template=_str(card_doc, "title_template", cw, required=False),
            subtitle_template=_str(card_doc, "subtitle_template", cw, required=False),
            style=card_style,
            show_hero_portrait=_bool(card_doc, "show_hero_portrait", cw, default=False),
            cta_text=_str(card_doc, "cta_text", cw, required=False, default=""),
        )

    intro = _card("intro")
    outro = _card("outro")

    tw = "%s.transition" % where
    transition_doc = _mapping(_require(doc, "transition", where), tw)
    transition_type = _str(transition_doc, "type", tw)
    if transition_type not in XFADE_TRANSITIONS:
        raise _fail(tw, "type %r 非法（可选 %s）" % (transition_type, "/".join(XFADE_TRANSITIONS)))
    transition = Transition(
        type=transition_type,
        duration_sec=_number(transition_doc, "duration_sec", tw, default=0.0,
                             minimum=0.0, maximum=5.0),
    )

    bw = "%s.badge" % where
    badge_doc = _mapping(_require(doc, "badge", where), bw)
    position = _str(badge_doc, "position", bw, required=False, default="top_right")
    if position not in BADGE_POSITIONS:
        raise _fail(bw, "position %r 非法（可选 %s）" % (position, "/".join(BADGE_POSITIONS)))
    accent = _str(badge_doc, "accent_color", bw, required=False, default="#ffb020")
    if not HEX_COLOR_RE.match(accent):
        raise _fail(bw, "accent_color %r 应为 #RRGGBB" % accent)
    badge_style = _str(badge_doc, "style", bw, required=False, default="pill")
    if badge_style not in BADGE_STYLES:
        raise _fail(bw, "style %r 非法（可选 %s）" % (badge_style, "/".join(BADGE_STYLES)))
    badge_animate = _str(badge_doc, "animate", bw, required=False, default="none")
    if badge_animate not in BADGE_ANIMATIONS:
        raise _fail(bw, "animate %r 非法（可选 %s）" % (badge_animate, "/".join(BADGE_ANIMATIONS)))
    badge = Badge(
        enabled=_bool(badge_doc, "enabled", bw, default=False),
        position=position,
        margin_x=_integer(badge_doc, "margin_x", bw, default=0, minimum=0, maximum=4096),
        margin_y=_integer(badge_doc, "margin_y", bw, default=0, minimum=0, maximum=4096),
        accent_color=accent,
        style=badge_style,
        animate=badge_animate,
        bilingual=_bool(badge_doc, "bilingual", bw, default=False),
    )

    aw = "%s.audio" % where
    audio_doc = _mapping(doc.get("audio") or {}, aw)
    audio = Audio(
        bgm_file=_str(audio_doc, "bgm_file", aw, required=False, default=""),
        bgm_volume=_number(audio_doc, "bgm_volume", aw, default=0.25, minimum=0.0, maximum=2.0),
        duck_game_volume=_number(audio_doc, "duck_game_volume", aw, default=1.0,
                                 minimum=0.0, maximum=1.0),
        smart_duck=_bool(audio_doc, "smart_duck", aw, default=False),
        loudnorm=_bool(audio_doc, "loudnorm", aw, default=False),
    )

    ww = "%s.watermark" % where
    raw_wm = doc.get("watermark")
    wm_doc = _mapping({} if raw_wm is None else raw_wm, ww)
    wm_position = _str(wm_doc, "position", ww, required=False, default="bottom_right")
    if wm_position not in WATERMARK_POSITIONS:
        raise _fail(ww, "position %r 非法（可选 %s）" % (wm_position, "/".join(WATERMARK_POSITIONS)))
    watermark = Watermark(
        enabled=_bool(wm_doc, "enabled", ww, default=False),
        text=_str(wm_doc, "text", ww, required=False, default="DotaMoment"),
        position=wm_position,
        margin_x=_integer(wm_doc, "margin_x", ww, default=36, minimum=0, maximum=4096),
        margin_y=_integer(wm_doc, "margin_y", ww, default=28, minimum=0, maximum=4096),
        opacity=_number(wm_doc, "opacity", ww, default=0.65, minimum=0.0, maximum=1.0),
    )

    hw = "%s.headline" % where
    raw_hl = doc.get("headline")
    hl_doc = _mapping({} if raw_hl is None else raw_hl, hw)
    hl_accent = _str(hl_doc, "accent_color", hw, required=False, default=badge.accent_color)
    if not hl_accent:
        hl_accent = badge.accent_color
    if not HEX_COLOR_RE.match(hl_accent):
        raise _fail(hw, "accent_color %r 应为 #RRGGBB" % hl_accent)
    hl_style = _str(hl_doc, "style", hw, required=False, default="classic")
    if hl_style not in HEADLINE_STYLES:
        raise _fail(hw, "style %r 非法（可选 %s）" % (hl_style, "/".join(HEADLINE_STYLES)))
    hl_secondary = _str(hl_doc, "secondary_color", hw, required=False, default="#ffffff")
    if not hl_secondary:
        hl_secondary = "#ffffff"
    if not HEX_COLOR_RE.match(hl_secondary):
        raise _fail(hw, "secondary_color %r 应为 #RRGGBB" % hl_secondary)
    headline = Headline(
        enabled=_bool(hl_doc, "enabled", hw, default=False),
        top_title_template=_str(hl_doc, "top_title_template", hw, required=False, default=""),
        top_subtitle_template=_str(hl_doc, "top_subtitle_template", hw, required=False, default=""),
        bottom_stats_template=_str(hl_doc, "bottom_stats_template", hw, required=False, default=""),
        accent_color=hl_accent,
        style=hl_style,
        show_hero_portrait=_bool(hl_doc, "show_hero_portrait", hw, default=False),
        cta_text=_str(hl_doc, "cta_text", hw, required=False, default=""),
        secondary_color=hl_secondary,
    )

    ew = "%s.effects" % where
    raw_fx = doc.get("effects")
    fx_doc = _mapping({} if raw_fx is None else raw_fx, ew)
    color_grade = _str(fx_doc, "color_grade", ew, required=False, default="none")
    if color_grade not in COLOR_GRADES:
        raise _fail(ew, "color_grade %r 非法（可选 %s）" % (color_grade, "/".join(COLOR_GRADES)))
    clip_flash = _str(fx_doc, "clip_flash", ew, required=False, default="none")
    if clip_flash not in CLIP_FLASH_MODES:
        raise _fail(ew, "clip_flash %r 非法（可选 %s）" % (clip_flash, "/".join(CLIP_FLASH_MODES)))
    pb_color = _str(fx_doc, "progress_bar_color", ew, required=False, default="")
    if pb_color and not HEX_COLOR_RE.match(pb_color):
        raise _fail(ew, "progress_bar_color %r 应为 #RRGGBB" % pb_color)
    effects = Effects(
        color_grade=color_grade,
        vignette=_number(fx_doc, "vignette", ew, default=0.0, minimum=0.0, maximum=1.0),
        clip_flash=clip_flash,
        clip_flash_sec=_number(fx_doc, "clip_flash_sec", ew, default=0.12,
                               minimum=0.02, maximum=0.5),
        rgb_glitch=_bool(fx_doc, "rgb_glitch", ew, default=False),
        impact_shake=_bool(fx_doc, "impact_shake", ew, default=False),
        bg_dim=_number(fx_doc, "bg_dim", ew, default=0.0, minimum=0.0, maximum=0.7),
        fg_frame=_bool(fx_doc, "fg_frame", ew, default=False),
        progress_bar=_bool(fx_doc, "progress_bar", ew, default=False),
        progress_bar_color=pb_color,
        audio_fade_sec=_number(fx_doc, "audio_fade_sec", ew, default=0.0,
                               minimum=0.0, maximum=3.0),
    )

    edw = "%s.editing" % where
    raw_ed = doc.get("editing")
    ed_doc = _mapping({} if raw_ed is None else raw_ed, edw)
    ed_mode = _str(ed_doc, "mode", edw, required=False, default="none")
    if ed_mode not in EDITING_MODES:
        raise _fail(edw, "mode %r 非法（可选 %s）" % (ed_mode, "/".join(EDITING_MODES)))
    editing = Editing(
        mode=ed_mode,
        hook_preview=_bool(ed_doc, "hook_preview", edw, default=False),
        trim_dead_air=_bool(ed_doc, "trim_dead_air", edw, default=False),
        speed_ramp=_bool(ed_doc, "speed_ramp", edw, default=False),
        climax_speed=_number(ed_doc, "climax_speed", edw, default=0.50, minimum=0.30, maximum=1.0),
        climax_zoom=_number(ed_doc, "climax_zoom", edw, default=1.0, minimum=1.0, maximum=1.5),
        climax_shake=_bool(ed_doc, "climax_shake", edw, default=False),
        spell_bloom=_number(ed_doc, "spell_bloom", edw, default=0.0, minimum=0.0, maximum=0.85),
        cinema_bars=_number(ed_doc, "cinema_bars", edw, default=0.0, minimum=0.0, maximum=0.20),
        hit_stop_sec=_number(ed_doc, "hit_stop_sec", edw, default=0.0, minimum=0.0, maximum=0.25),
        impact_sfx=_bool(ed_doc, "impact_sfx", edw, default=False),
        target_clip_sec=_number(ed_doc, "target_clip_sec", edw, default=11.0,
                                minimum=4.0, maximum=45.0),
    )

    cow = "%s.callout" % where
    raw_co = doc.get("callout")
    co_doc = _mapping({} if raw_co is None else raw_co, cow)
    co_style = _str(co_doc, "style", cow, required=False, default="esports_bar")
    if co_style not in CALLOUT_STYLES:
        raise _fail(cow, "style %r 非法（可选 %s）" % (co_style, "/".join(CALLOUT_STYLES)))
    co_pos = _str(co_doc, "position", cow, required=False, default="bottom_center")
    if co_pos not in CALLOUT_POSITIONS:
        raise _fail(cow, "position %r 非法（可选 %s）" % (co_pos, "/".join(CALLOUT_POSITIONS)))
    callout = CalloutConfig(
        enabled=_bool(co_doc, "enabled", cow, default=False),
        duration_sec=_number(co_doc, "duration_sec", cow, default=3.0, minimum=0.5, maximum=15.0),
        delay_sec=_number(co_doc, "delay_sec", cow, default=0.4, minimum=0.0, maximum=5.0),
        style=co_style,
        position=co_pos,
    )

    return Template(
        id=template_id, name=name, description=description, aspect=aspect,
        width=width, height=height, fps=fps, is_default=is_default,
        layout=layout, intro=intro, outro=outro, transition=transition,
        badge=badge, audio=audio, directory=directory,
        watermark=watermark, headline=headline, effects=effects,
        editing=editing, callout=callout,
    )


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
        hero_raw = meta.get("hero_name") or ""
        hero_cn_explicit = meta.get("hero_cn") or ""
        match_id = meta.get("match_id") or ""
        steam32 = meta.get("steam32_id") or ""
        meta_tag = meta.get("custom_tag") or ""
    else:
        hero_raw = getattr(meta, "hero_name", "") or ""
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
# loading
# --------------------------------------------------------------------------- #
def load_template(template_id: str, templates_dir: Optional[str] = None) -> Template:
    """Load and validate ``<templates_dir>/<template_id>/template.yaml``."""
    if not isinstance(template_id, str) or not TEMPLATE_ID_RE.match(template_id):
        raise TemplateError("非法模板 id %r（应匹配 ^[a-z0-9][a-z0-9_-]{0,63}$）" % (template_id,))
    root = templates_dir or default_templates_dir()
    directory = os.path.join(root, template_id)
    path = os.path.join(directory, TEMPLATE_FILE)
    if not os.path.isfile(path):
        raise TemplateError("模板 %r 不存在: 找不到 %s" % (template_id, path))
    try:
        with open(path, "r", encoding="utf-8") as fh:
            data = yaml.safe_load(fh)
    except yaml.YAMLError as exc:
        raise TemplateError("模板 %s YAML 解析失败: %s" % (path, exc)) from exc
    except OSError as exc:
        raise TemplateError("模板 %s 无法读取: %s" % (path, exc)) from exc
    if data is None:
        raise TemplateError("模板 %s 为空" % path)
    return validate_template(data, expected_id=template_id, path=path, directory=directory)


def load_templates(templates_dir: Optional[str] = None) -> List[Template]:
    """Load every valid template under ``templates_dir`` (sorted by id)."""
    root = templates_dir or default_templates_dir()
    if not os.path.isdir(root):
        raise TemplateError("模板目录不存在: %s" % root)
    found: List[Template] = []
    for entry in sorted(os.listdir(root)):
        path = os.path.join(root, entry, TEMPLATE_FILE)
        if os.path.isfile(path):
            found.append(load_template(entry, root))
    return found

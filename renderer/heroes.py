"""Dota 2 hero Simplified-Chinese names and match-stat text formatters.

Used by ``templates.py`` / ``compositor.py`` to populate ``{hero_cn}``,
``{kda}`` and ``{result_cn}`` placeholders in intro/outro cards and vertical
headline overlays.
"""

from __future__ import annotations

import os
from typing import Any, Dict, Mapping, Optional, Tuple

#: Complete Dota 2 hero internal name (without ``npc_dota_hero_``) -> CN name.
HERO_CN_MAP: Dict[str, str] = {
    "abaddon": "亚巴顿",
    "abyssal_underlord": "孽主",
    "alchemist": "炼金术士",
    "ancient_apparition": "远古冰魄",
    "antimage": "敌法师",
    "arc_warden": "天穹守望者",
    "axe": "斧王",
    "bane": "祸乱之源",
    "batrider": "蝙蝠骑士",
    "beastmaster": "兽王",
    "bex": "贝格和波格",
    "bloodseeker": "血魔",
    "bounty_hunter": "赏金猎人",
    "brewmaster": "酒仙",
    "bristleback": "钢背兽",
    "broodmother": "育母蜘蛛",
    "centaur": "半人马战行者",
    "chaos_knight": "混沌骑士",
    "chen": "陈",
    "clinkz": "克林克兹",
    "crystal_maiden": "水晶室女",
    "dark_seer": "黑暗贤者",
    "dark_willow": "邪影芳灵",
    "dawnbreaker": "破晓辰星",
    "dazzle": "戴泽",
    "death_prophet": "死亡先知",
    "disruptor": "干扰者",
    "doom_bringer": "末日使者",
    "dragon_knight": "龙骑士",
    "drow_ranger": "卓尔游侠",
    "earth_spirit": "大地之灵",
    "earthshaker": "撼地者",
    "elder_titan": "上古巨神",
    "ember_spirit": "灰烬之灵",
    "enchantress": "魅惑魔女",
    "enigma": "谜团",
    "faceless_void": "虚空假面",
    "furion": "先知",
    "grimstroke": "天涯墨客",
    "gyrocopter": "矮人直升机",
    "hoodwink": "森海飞霞",
    "huskar": "哈斯卡",
    "invoker": "祈求者",
    "jakiro": "杰奇洛",
    "juggernaut": "主宰",
    "keeper_of_the_light": "光之守卫",
    "kez": "凯",
    "kunkka": "昆卡",
    "largo": "朗戈",
    "legion_commander": "军团指挥官",
    "leshrac": "拉席克",
    "lich": "巫妖",
    "life_stealer": "噬魂鬼",
    "lina": "莉娜",
    "lion": "莱恩",
    "lone_druid": "德鲁伊",
    "luna": "露娜",
    "lycan": "狼人",
    "magnataur": "马格纳斯",
    "marci": "玛西",
    "mars": "玛尔斯",
    "medusa": "美杜莎",
    "meepo": "米波",
    "mirana": "米拉娜",
    "monkey_king": "齐天大圣",
    "morphling": "变体精灵",
    "muerta": "琼英碧灵",
    "naga_siren": "娜迦海妖",
    "necrolyte": "瘟疫法师",
    "nevermore": "影魔",
    "night_stalker": "暗夜魔王",
    "nyx_assassin": "司夜刺客",
    "obsidian_destroyer": "殁境神蚀者",
    "ogre_magi": "食人魔魔法师",
    "omniknight": "全能骑士",
    "oracle": "神谕者",
    "pangolier": "石鳞剑士",
    "phantom_assassin": "幻影刺客",
    "phantom_lancer": "幻影长矛手",
    "phoenix": "凤凰",
    "primal_beast": "獸",
    "puck": "帕克",
    "pudge": "帕吉",
    "pugna": "帕格纳",
    "queenofpain": "痛苦女王",
    "rattletrap": "发条技师",
    "razor": "剃刀",
    "riki": "力丸",
    "ringmaster": "百戏大王",
    "rubick": "拉比克",
    "sand_king": "沙王",
    "shadow_demon": "暗影恶魔",
    "shadow_shaman": "暗影萨满",
    "shredder": "伐木机",
    "silencer": "沉默术士",
    "skeleton_king": "冥魂大帝",
    "skywrath_mage": "天怒法师",
    "slardar": "斯拉达",
    "slark": "斯拉克",
    "snapfire": "电炎绝手",
    "sniper": "狙击手",
    "spectre": "幽鬼",
    "spirit_breaker": "裂魂人",
    "storm_spirit": "风暴之灵",
    "sven": "斯温",
    "techies": "工程师",
    "templar_assassin": "圣堂刺客",
    "terrorblade": "恐怖利刃",
    "tidehunter": "潮汐猎人",
    "tinker": "修补匠",
    "tiny": "小小",
    "treant": "树精卫士",
    "troll_warlord": "巨魔战将",
    "tusk": "巨牙海民",
    "undying": "不朽尸王",
    "ursa": "熊战士",
    "vengefulspirit": "复仇之魂",
    "venomancer": "剧毒术士",
    "viper": "冥界亚龙",
    "visage": "维萨吉",
    "void_spirit": "虚无之灵",
    "warlock": "术士",
    "weaver": "编织者",
    "windrunner": "风行者",
    "winter_wyvern": "寒冬飞龙",
    "wisp": "艾欧",
    "witch_doctor": "巫医",
    "zuus": "宙斯",
}

#: Common alternate slugs that may appear in third-party feeds.
_HERO_ALIASES: Dict[str, str] = {
    "underlord": "abyssal_underlord",
    "zeus": "zuus",
    "io": "wisp",
    "outworld_destroyer": "obsidian_destroyer",
    "outworld_devourer": "obsidian_destroyer",
    "natures_prophet": "furion",
    "wraith_king": "skeleton_king",
    "windranger": "windrunner",
    "necrophos": "necrolyte",
    "lifestealer": "life_stealer",
    "queen_of_pain": "queenofpain",
    "vengeful_spirit": "vengefulspirit",
    "shadow_fiend": "nevermore",
    "clockwerk": "rattletrap",
    "timbersaw": "shredder",
    "doom": "doom_bringer",
    "magnus": "magnataur",
}


#: Highlight event labels -> punchy Chinese esports copy for viral badges.
CLIP_LABEL_CN_MAP: Dict[str, str] = {
    "RAMPAGE": "五杀暴走",
    "ULTRA KILL": "四杀狂飙",
    "TRIPLE KILL": "三杀收割",
    "DOUBLE KILL": "双杀斩获",
    "AEGIS SNATCH": "极限抢盾",
    "GODLIKE": "超越神杀",
    "TEAMFIGHT": "高能团战",
    "HERO KILL": "精准单杀",
    "SOLO KILL": "精准单杀",
    "BUYBACK TURNAROUND": "买活反杀",
    "ROSHAN WIPE": "肉山团灭",
    "CLUTCH KILL": "残血反杀",
    "SKILLSHOT KILL": "预判狙杀",
    "BIG ULTIMATE": "完美团控",
    "CLUTCH SAVE": "极限救人",
    "SOLO OUTPLAY": "以少打多",
    "BURST DELETE": "瞬间秒杀",
    "CLUTCH INTERRUPT": "极限断大",
    "TP COUNTERGANK": "千里支援",
    "SKIRMISH": "连续收割",
    "HIGHLIGHT": "天秀高光",
    "CUSTOM": "高光时刻",
    "CUSTOM CLIP": "自定义高光",
}

#: Alias for callers referencing ``CLIP_LABEL_CN``.
CLIP_LABEL_CN = CLIP_LABEL_CN_MAP


def hero_slug(npc_name: str) -> str:
    """Normalize ``npc_dota_hero_*`` / alias to canonical Valve CDN hero slug."""
    raw = (npc_name or "").strip().lower()
    if not raw:
        return ""
    for prefix in ("npc_dota_hero_", "npc_dota_"):
        if raw.startswith(prefix):
            raw = raw[len(prefix):]
            break
    return _HERO_ALIASES.get(raw, raw)


def hero_display_name(raw: str) -> str:
    """``npc_dota_hero_antimage`` -> ``Antimage`` for English fallback text."""
    name = (raw or "").strip()
    for prefix in ("npc_dota_hero_", "npc_dota_"):
        if name.startswith(prefix):
            name = name[len(prefix):]
            break
    return name.replace("_", " ").title()


def hero_cn(npc_name: str) -> str:
    """Map ``npc_dota_hero_*`` to Simplified Chinese name; fallback to English."""
    raw = (npc_name or "").strip()
    if not raw:
        return ""
    slug = hero_slug(raw)
    if slug in HERO_CN_MAP:
        return HERO_CN_MAP[slug]
    return hero_display_name(raw)


def clip_label_cn(label: str) -> str:
    """Map standard highlight label to punchy Simplified Chinese esports title."""
    raw = (label or "").strip()
    if not raw:
        return "高光时刻"
    key = " ".join(raw.upper().replace("_", " ").split())
    return CLIP_LABEL_CN_MAP.get(key, raw)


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


def extract_kda_tuple(highlights: Any) -> Optional[Tuple[int, int, int]]:
    """Return ``(kills, deaths, assists)`` when at least one stat is present."""
    if highlights is None:
        return None
    k = _optional_int(_extract_field(highlights, "kills"))
    d = _optional_int(_extract_field(highlights, "deaths"))
    a = _optional_int(_extract_field(highlights, "assists"))
    if k is None and d is None and a is None:
        return None
    return (k or 0, d or 0, a or 0)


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


def format_kda(highlights: Any) -> str:
    """Format K/D/A as ``"18 / 2 / 11"`` when stats exist, else ``""``.

    Go serializes zero-value K/D/A fields with ``omitempty`` (e.g. a 18/0/11
    game omits ``deaths``). If at least one of ``kills``/``deaths``/``assists``
    is present and valid, missing siblings default to ``0``; when none are
    present (legacy v0.1 payloads), returns ``""``.
    """
    if highlights is None:
        return ""
    raw_k = _extract_field(highlights, "kills")
    raw_d = _extract_field(highlights, "deaths")
    raw_a = _extract_field(highlights, "assists")
    k = _optional_int(raw_k)
    d = _optional_int(raw_d)
    a = _optional_int(raw_a)
    if k is None and d is None and a is None:
        return ""
    return "%d / %d / %d" % (k or 0, d or 0, a or 0)


def format_result_cn(highlights: Any) -> str:
    """Format match outcome: ``True -> "胜利"``, ``False -> "惜败"``, else ``""``."""
    win = _extract_field(highlights, "win")
    if win is True:
        return "胜利"
    if win is False:
        return "惜败"
    return ""

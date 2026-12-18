"""Unit tests for renderer/heroes.py: Chinese hero names, KDA and result formatting."""
import os
import sys
import unittest
from dataclasses import dataclass

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))

import heroes  # noqa: E402
from heroes import HERO_CN_MAP, format_kda, format_result_cn, hero_cn, hero_display_name  # noqa: E402


@dataclass
class _DummyMeta:
    kills: int = None
    deaths: int = None
    assists: int = None
    win: bool = None


class HeroCNTests(unittest.TestCase):
    def test_hero_table_covers_full_dota2_roster(self):
        self.assertGreaterEqual(len(HERO_CN_MAP), 126)
        for slug, cn in HERO_CN_MAP.items():
            self.assertTrue(slug and slug == slug.lower(), slug)
            self.assertTrue(cn and cn.strip(), slug)

    def test_classic_and_quirky_internal_names(self):
        cases = {
            "npc_dota_hero_antimage": "敌法师",
            "npc_dota_hero_nevermore": "影魔",
            "npc_dota_hero_furion": "先知",
            "npc_dota_hero_wisp": "艾欧",
            "npc_dota_hero_zuus": "宙斯",
            "npc_dota_hero_abyssal_underlord": "孽主",
            "npc_dota_hero_obsidian_destroyer": "殁境神蚀者",
            "npc_dota_hero_rattletrap": "发条技师",
            "npc_dota_hero_shredder": "伐木机",
            "npc_dota_hero_skeleton_king": "冥魂大帝",
            "npc_dota_hero_phantom_assassin": "幻影刺客",
            "npc_dota_hero_magnataur": "马格纳斯",
            "npc_dota_hero_hoodwink": "森海飞霞",
            "npc_dota_hero_monkey_king": "齐天大圣",
        }
        for npc, expected in cases.items():
            self.assertEqual(hero_cn(npc), expected, npc)

    def test_recent_heroes(self):
        cases = {
            "npc_dota_hero_dawnbreaker": "破晓辰星",
            "npc_dota_hero_marci": "玛西",
            "npc_dota_hero_primal_beast": "獸",
            "npc_dota_hero_muerta": "琼英碧灵",
            "npc_dota_hero_ringmaster": "百戏大王",
            "npc_dota_hero_kez": "凯",
        }
        for npc, expected in cases.items():
            self.assertEqual(hero_cn(npc), expected, npc)

    def test_bare_slugs_case_and_aliases(self):
        self.assertEqual(hero_cn("antimage"), "敌法师")
        self.assertEqual(hero_cn("  NPC_DOTA_HERO_AXE  "), "斧王")
        self.assertEqual(hero_cn("underlord"), "孽主")
        self.assertEqual(hero_cn("zeus"), "宙斯")
        self.assertEqual(hero_cn("io"), "艾欧")

    def test_unknown_hero_falls_back_to_english_display_name(self):
        self.assertEqual(hero_cn("npc_dota_hero_future_knight"), "Future Knight")
        self.assertEqual(hero_cn("mystery_hero"), "Mystery Hero")
        self.assertEqual(hero_cn(""), "")
        self.assertEqual(hero_display_name("npc_dota_hero_phantom_assassin"), "Phantom Assassin")


class FormatStatsTests(unittest.TestCase):
    def test_format_kda_with_full_and_omitempty_payloads(self):
        self.assertEqual(format_kda({"kills": 18, "deaths": 2, "assists": 11}), "18 / 2 / 11")
        # Go omitempty omits zero fields (e.g. 0 deaths or 0 kills)
        self.assertEqual(format_kda({"kills": 18, "assists": 11}), "18 / 0 / 11")
        self.assertEqual(format_kda({"deaths": 5, "assists": 12}), "0 / 5 / 12")
        self.assertEqual(format_kda({"kills": 0, "deaths": 0, "assists": 0}), "0 / 0 / 0")
        # Legacy highlights without any KDA fields
        self.assertEqual(format_kda({}), "")
        self.assertEqual(format_kda(None), "")
        self.assertEqual(format_kda({"kills": True, "deaths": False}), "")
        # Object / dataclass support
        self.assertEqual(format_kda(_DummyMeta(kills=10, deaths=1, assists=9)), "10 / 1 / 9")
        self.assertEqual(format_kda(_DummyMeta()), "")

    def test_format_result_cn(self):
        self.assertEqual(format_result_cn({"win": True}), "胜利")
        self.assertEqual(format_result_cn({"win": False}), "惜败")
        self.assertEqual(format_result_cn({"win": None}), "")
        self.assertEqual(format_result_cn({}), "")
        self.assertEqual(format_result_cn({"win": "true"}), "")
        self.assertEqual(format_result_cn(None), "")
        self.assertEqual(format_result_cn(_DummyMeta(win=True)), "胜利")
        self.assertEqual(format_result_cn(_DummyMeta(win=False)), "惜败")
        self.assertEqual(format_result_cn(_DummyMeta(win=None)), "")


if __name__ == "__main__":
    unittest.main()

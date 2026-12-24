"""Unit tests for renderer/heroes.py: Chinese hero names, KDA and result formatting."""
import os
import re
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
            "npc_dota_hero_bex": "贝格和波格",
            "npc_dota_hero_largo": "朗戈",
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

    def test_hero_slug_clip_label_cn_and_portrait_lookup(self):
        self.assertEqual(heroes.hero_slug("npc_dota_hero_antimage"), "antimage")
        self.assertEqual(heroes.hero_slug("zeus"), "zuus")
        self.assertEqual(heroes.hero_slug("shadow_fiend"), "nevermore")
        self.assertEqual(heroes.hero_slug(""), "")

        self.assertEqual(heroes.clip_label_cn("RAMPAGE"), "五杀暴走")
        self.assertEqual(heroes.clip_label_cn("ULTRA KILL"), "四杀狂飙")
        self.assertEqual(heroes.clip_label_cn("HERO KILL"), "精准单杀")
        self.assertEqual(heroes.clip_label_cn("solo_kill"), "精准单杀")
        self.assertEqual(heroes.clip_label_cn("aegis_snatch"), "极限抢盾")
        self.assertEqual(heroes.clip_label_cn("BUYBACK TURNAROUND"), "买活反杀")
        self.assertEqual(heroes.clip_label_cn("buyback_turnaround"), "买活反杀")
        self.assertEqual(heroes.clip_label_cn("ROSHAN WIPE"), "肉山团灭")
        self.assertEqual(heroes.clip_label_cn("roshan_wipe"), "肉山团灭")
        self.assertEqual(heroes.clip_label_cn("CLUTCH KILL"), "残血反杀")
        self.assertEqual(heroes.clip_label_cn("clutch_kill"), "残血反杀")
        self.assertEqual(heroes.clip_label_cn("SKILLSHOT KILL"), "预判狙杀")
        self.assertEqual(heroes.clip_label_cn("skillshot_kill"), "预判狙杀")
        self.assertEqual(heroes.clip_label_cn("BIG ULTIMATE"), "完美团控")
        self.assertEqual(heroes.clip_label_cn("big_ultimate"), "完美团控")
        self.assertEqual(heroes.clip_label_cn("CLUTCH SAVE"), "极限救人")
        self.assertEqual(heroes.clip_label_cn("clutch_save"), "极限救人")
        self.assertEqual(heroes.clip_label_cn("SOLO OUTPLAY"), "以少打多")
        self.assertEqual(heroes.clip_label_cn("solo_outplay"), "以少打多")
        self.assertEqual(heroes.clip_label_cn("BURST DELETE"), "瞬间秒杀")
        self.assertEqual(heroes.clip_label_cn("burst_delete"), "瞬间秒杀")
        self.assertEqual(heroes.clip_label_cn("CLUTCH INTERRUPT"), "极限断大")
        self.assertEqual(heroes.clip_label_cn("clutch_interrupt"), "极限断大")
        self.assertEqual(heroes.clip_label_cn("TP COUNTERGANK"), "千里支援")
        self.assertEqual(heroes.clip_label_cn("tp_countergank"), "千里支援")
        self.assertEqual(heroes.CLIP_LABEL_CN["CLUTCH INTERRUPT"], "极限断大")
        self.assertEqual(heroes.CLIP_LABEL_CN["TP COUNTERGANK"], "千里支援")
        self.assertEqual(heroes.clip_label_cn("SKIRMISH"), "连续收割")
        self.assertEqual(heroes.clip_label_cn("skirmish"), "连续收割")
        self.assertEqual(heroes.clip_label_cn("CUSTOM CLIP"), "自定义高光")
        self.assertEqual(heroes.clip_label_cn("custom_clip"), "自定义高光")
        self.assertEqual(heroes.clip_label_cn("自定义标签"), "自定义标签")
        self.assertEqual(heroes.clip_label_cn(""), "高光时刻")

        self.assertEqual(heroes.extract_kda_tuple({"kills": 18, "deaths": 2, "assists": 11}), (18, 2, 11))
        self.assertEqual(heroes.extract_kda_tuple({"kills": 5}), (5, 0, 0))
        self.assertIsNone(heroes.extract_kda_tuple({}))

        import templates as tpl_mod
        portrait = heroes.find_hero_portrait("npc_dota_hero_antimage", tpl_mod.default_templates_dir())
        self.assertIsNotNone(portrait)
        self.assertTrue(portrait.endswith("antimage.png"))
        self.assertIsNone(heroes.find_hero_portrait("npc_dota_hero_nonexistent_xyz", tpl_mod.default_templates_dir()))

    def test_all_go_heroes_resolve_slug_cn_and_valid_portrait(self):
        repo_root = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
        heroes_go = os.path.join(repo_root, "internal", "analyzer", "heroes.go")
        if os.path.isfile(heroes_go):
            with open(heroes_go, "r", encoding="utf-8") as fh:
                entries = re.findall(r'\{\d+,\s*"(npc_dota_hero_[a-z0-9_]+)",\s*"([^"]+)"\}', fh.read())
        else:
            # Inside the renderer container (/opt/renderer), internal/analyzer/heroes.go is not bundled;
            # validate the complete HERO_CN_MAP roster and all cached portraits with zero skips.
            entries = [("npc_dota_hero_" + slug, cn) for slug, cn in sorted(HERO_CN_MAP.items())]
        self.assertGreaterEqual(len(entries), 128)

        import templates as tpl_mod
        templates_dir = tpl_mod.default_templates_dir()
        missing_portraits = []
        broken_portraits = []
        for npc, expected_cn in entries:
            slug = heroes.hero_slug(npc)
            self.assertTrue(slug, npc)
            self.assertIn(slug, HERO_CN_MAP, npc)
            self.assertEqual(hero_cn(npc), expected_cn, npc)
            portrait = heroes.find_hero_portrait(npc, templates_dir)
            if not portrait:
                missing_portraits.append(slug)
                continue
            self.assertTrue(portrait.endswith(".png"), portrait)
            size = os.path.getsize(portrait)
            with open(portrait, "rb") as pfh:
                header = pfh.read(8)
            if size < 1024 or header != b"\x89PNG\r\n\x1a\n":
                broken_portraits.append((slug, size, header))

        self.assertEqual(missing_portraits, [], f"Missing hero portraits: {missing_portraits}")
        self.assertEqual(broken_portraits, [], f"Broken hero portraits: {broken_portraits}")


if __name__ == "__main__":
    unittest.main()

package analyzer

import (
	"fmt"
	"math"
	"strings"
	"unicode"
)

// abilityCNMap 收录 Dota 2 标志性技能、物品与状态名的中文译名，用于生成可读的高光摘要与事件说明。
var abilityCNMap = map[string]string{
	// 祈求者 (Invoker) 全部技能
	"invoker_sun_strike":      "阳炎冲击(天火)",
	"invoker_cataclysm":       "天火降世",
	"invoker_tornado":         "强袭飓风",
	"invoker_chaos_meteor":    "混沌陨石",
	"invoker_deafening_blast": "超震声波",
	"invoker_emp":             "电磁脉冲",
	"invoker_cold_snap":       "急速冷却",
	"invoker_ghost_walk":      "幽灵漫步",
	"invoker_alacrity":        "灵动迅捷",
	"invoker_forge_spirit":    "熔炉精灵",
	"invoker_ice_wall":        "寒冰之墙",

	// 经典预判 / 远程 / 全图技能
	"pudge_meat_hook":                "肉钩",
	"pudge_rot":                      "腐烂",
	"pudge_dismember":                "肢解",
	"mirana_arrow":                   "月神之箭",
	"mirana_starfall":                "群星风暴",
	"kunkka_torrent":                 "洪流",
	"kunkka_ghostship":               "幽灵船",
	"kunkka_tidebringer":             "潮汐使者",
	"kunkka_x_marks_the_spot":        "X标记",
	"ancient_apparition_ice_blast":   "冰晶爆轰",
	"ancient_apparition_cold_feet":   "寒霜之足",
	"windrunner_powershot":           "强力击",
	"windrunner_shackleshot":         "束缚击",
	"rattletrap_hookshot":            "发射钩爪",
	"rattletrap_rocket_flare":        "照明火箭",
	"clockwerk_hookshot":             "发射钩爪",
	"hoodwink_sharpshooter":          "一箭穿心",
	"hoodwink_bushwhack":             "野地奇袭",
	"hoodwink_acorn_shot":            "爆栗出击",
	"snapfire_mortimer_kisses":       "蜥蜴绝吻",
	"snapfire_scatterblast":          "电光石火",
	"sniper_assassinate":             "暗杀",
	"sniper_shrapnel":                "榴霰弹",
	"zuus_thundergods_wrath":         "雷神之怒",
	"zuus_lightning_bolt":            "雷击",
	"zuus_arc_lightning":             "弧形闪电",
	"furion_wrath_of_nature":         "自然之怒",
	"gyrocopter_call_down":           "召唤飞弹",
	"gyrocopter_homing_missile":      "追踪导弹",
	"gyrocopter_rocket_barrage":      "火箭弹幕",
	"muerta_dead_shot":               "穿心冷枪",
	"muerta_pierce_the_veil":         "越界",
	"techies_sticky_bomb":            "粘性炸弹",
	"techies_land_mines":             "感应地雷",
	"techies_suicide":                "爆破起飞",
	"keeper_of_the_light_illuminate": "冲击波",
	"skywrath_mage_mystic_flare":     "神秘之耀",
	"skywrath_mage_arcane_bolt":      "奥法鹰隼",
	"grimstroke_dark_artistry":       "命运之笔",
	"grimstroke_soul_chain":          "缚魂",

	// 经典团控 / 爆发 / 核爆大招
	"enigma_black_hole":           "黑洞",
	"magnataur_reverse_polarity":  "两级反转",
	"magnataur_skewer":            "巨角冲撞",
	"magnataur_shockwave":         "震荡波",
	"tidehunter_ravage":           "毁灭",
	"faceless_void_chronosphere":  "时间结界",
	"earthshaker_echo_slam":       "回音击",
	"earthshaker_fissure":         "沟壑",
	"earthshaker_enchant_totem":   "强化图腾",
	"puck_dream_coil":             "梦境缠绕",
	"puck_illusory_orb":           "幻象法球",
	"puck_waning_rift":            "新月之痕",
	"mars_arena_of_blood":         "热血竞技场",
	"mars_spear":                  "战神迅矛",
	"mars_gods_rebuke":            "神之谴戒",
	"lina_laguna_blade":           "神灭斩",
	"lina_light_strike_array":     "光击阵",
	"lina_dragon_slave":           "龙破斩",
	"lion_finger_of_death":        "死亡一指",
	"lion_impale":                 "裂地尖刺",
	"lion_voodoo":                 "妖术",
	"nyx_assassin_impale":         "穿刺",
	"nyx_assassin_vendetta":       "复仇",
	"leshrac_split_earth":         "撕裂大地",
	"leshrac_pulse_nova":          "脉冲新星",
	"elder_titan_earth_splitter":  "裂地沟壑",
	"earth_spirit_boulder_smash":  "巨石冲击",
	"earth_spirit_rolling_boulder": "巨石翻滚",
	"sandking_epicenter":          "地震",
	"sandking_burrowstrike":       "掘地穿刺",
	"crystal_maiden_freezing_field": "极寒领域",
	"crystal_maiden_frostbite":    "冰封禁制",
	"disruptor_static_storm":      "静态风暴",
	"disruptor_glimpse":           "恶念瞥视",
	"silencer_global_silence":     "全领域静默",
	"treant_overgrowth":           "疯狂生长",
	"winter_wyvern_winters_curse": "寒冬诅咒",
	"winter_wyvern_cold_embrace":  "极寒之拥",
	"phoenix_supernova":           "超新星",
	"phoenix_sun_ray":             "烈日炙烤",
	"jakiro_ice_path":             "冰封路径",
	"jakiro_macropyre":            "烈焰焚身",
	"jakiro_dual_breath":          "冰火交加",
	"dark_seer_wall_of_replica":   "复制之墙",
	"dark_seer_vacuum":            "真空",
	"warlock_rain_of_chaos":       "混乱之祭",
	"warlock_fatal_bonds":         "致命链接",
	"naga_siren_song_of_the_siren": "海妖之歌",
	"centaur_stampede":            "奔袭冲撞",
	"centaur_hoof_stomp":          "马蹄践踏",

	// 经典核心 / 游走 / 斩杀 / 位移技能
	"antimage_mana_void":                "法力虚空",
	"antimage_blink":                    "闪烁",
	"queenofpain_sonic_wave":            "超声冲击波",
	"queenofpain_scream_of_pain":        "痛苦尖叫",
	"queenofpain_shadow_strike":         "暗影突袭",
	"queenofpain_blink":                 "闪烁",
	"nevermore_shadowraze1":             "毁灭阴影(近)",
	"nevermore_shadowraze2":             "毁灭阴影(中)",
	"nevermore_shadowraze3":             "毁灭阴影(远)",
	"nevermore_requiem":                 "魂之挽歌",
	"juggernaut_omni_slash":             "无敌斩",
	"juggernaut_blade_fury":             "剑刃风暴",
	"phantom_assassin_coup_de_grace":    "恩赐解脱",
	"phantom_assassin_stifling_dagger":  "窒息之刃",
	"phantom_assassin_phantom_strike":   "魅影无形",
	"storm_spirit_ball_lightning":       "球状闪电",
	"storm_spirit_electric_vortex":      "电子涡流",
	"ember_spirit_sleight_of_fist":      "无影拳",
	"ember_spirit_activate_fire_remnant": "激活残焰",
	"ember_spirit_searing_chains":       "炎阳索",
	"void_spirit_astral_step":           "太虚之径",
	"void_spirit_aether_remnant":        "残阴",
	"void_spirit_dissimilate":           "异化",
	"void_spirit_resonant_pulse":        "共鸣脉冲",
	"monkey_king_wukongs_command":       "猴子猴孙",
	"monkey_king_boundless_strike":      "棒击大地",
	"axe_culling_blade":                 "淘汰之刃",
	"axe_berserkers_call":               "狂战士之吼",
	"axe_battle_hunger":                 "战斗饥渴",
	"necrolyte_reapers_scythe":          "死神镰刀",
	"necrolyte_death_pulse":             "死亡脉冲",
	"doom_bringer_doom":                 "末日",
	"legion_commander_duel":             "决斗",
	"tiny_avalanche":                    "山崩",
	"tiny_toss":                         "投掷",
	"tusk_walrus_punch":                 "海象神拳",
	"tusk_snowball":                     "雪球",
	"shredder_chakram":                  "锯齿飞轮",
	"shredder_chakram_2":                "锯齿飞轮",
	"shredder_whirling_death":           "死亡旋风",
	"tinker_laser":                      "激光",
	"tinker_heat_seeking_missile":       "热导飞弹",
	"spirit_breaker_charge_of_darkness": "暗影冲刺",
	"spirit_breaker_nether_strike":      "幽冥一击",
	"bloodseeker_rupture":               "割裂",
	"ursa_earthshock":                   "震撼大地",
	"ursa_fury_swipes":                  "怒意狂击",
	"slark_pounce":                      "突袭",
	"slark_dark_pact":                   "黑暗契约",
	"morphling_adaptive_strike_agi":     "变体打击",
	"morphling_waveform":                "波浪形态",
	"templar_assassin_meld":             "隐匿",
	"primal_beast_rock_throw":           "投掷巨石",
	"primal_beast_pulverize":            "捶",
	"primal_beast_onslaught":            "突",
	"dawnbreaker_solar_guardian":        "天光现世",
	"ringmaster_tame_the_beasts":        "驯兽鞭",
	"witch_doctor_death_ward":           "死亡守卫",
	"witch_doctor_maledict":             "诅咒",
	"lich_chain_frost":                  "连环霜冻",
	"bane_fiends_grip":                  "魔爪",
	"shadow_shaman_shackles":            "枷锁",
	"venomancer_venomous_gale":          "瘴气",
	"venomancer_poison_nova":            "剧毒新星",
	"viper_viper_strike":                "蝮蛇突袭",
	"huskar_burning_spear":              "沸血之矛",
	"ogre_magi_fireblast":               "火焰爆轰",
	"ogre_magi_ignite":                  "引燃",
	"meepo_earthbind":                   "地之束缚",
	"meepo_poof":                        "忽悠",
	"rubick_fade_bolt":                  "弱化能流",
	"rubick_telekinesis":                "隔空取物",
	"pugna_life_drain":                  "生命汲取",
	"warlock_upheaval":                  "剧变",
	"batrider_flaming_lasso":            "燃烧枷锁",
	"beastmaster_primal_roar":           "原始咆哮",
	"terrorblade_sunder":                "魂断",
	"tinker_keen_teleport":              "基恩传送",
	"furion_teleportation":              "传送",

	// 经典救人 / 辅助技能
	"dazzle_shallow_grave":                "薄葬",
	"dazzle_shadow_wave":                  "暗影波",
	"oracle_false_promise":                "虚妄之诺",
	"oracle_fates_edict":                  "命运敕令",
	"oracle_purifying_flames":             "涤罪之焰",
	"shadow_demon_disruption":             "崩裂禁锢",
	"obsidian_destroyer_astral_imprisonment": "星体禁锢",
	"abaddon_aphotic_shield":              "无光之盾",
	"abaddon_death_coil":                  "迷雾缠绕",
	"omniknight_guardian_angel":           "守护天使",
	"omniknight_purification":             "洗礼",
	"vengefulspirit_nether_swap":          "移形换位",
	"chen_hand_of_god":                    "上帝之手",
	"ringmaster_the_box":                  "逃生魔盒",
	"snapfire_gobble_up":                  "血盆大口",

	// 经典主动物品
	"item_blink":              "闪烁匕首",
	"item_overwhelming_blink": "盛势闪光",
	"item_swift_blink":        "迅疾闪光",
	"item_arcane_blink":       "秘奥闪光",
	"item_dagon":              "达贡之神力",
	"item_dagon_2":            "达贡之神力",
	"item_dagon_3":            "达贡之神力",
	"item_dagon_4":            "达贡之神力",
	"item_dagon_5":            "达贡之神力",
	"item_sheepstick":         "邪恶镰刀",
	"item_orchid":             "紫怨",
	"item_bloodthorn":         "血棘",
	"item_ethereal_blade":     "虚灵之刃",
	"item_shivas_guard":       "希瓦的守护",
	"item_radiance":           "辉耀",
	"item_urn_of_shadows":     "影之灵龛",
	"item_spirit_vessel":      "魂之灵瓮",
	"item_blade_mail":         "刃甲",
	"item_force_staff":        "原力法杖",
	"item_hurricane_pike":     "飓风长戟",
	"item_glimmer_cape":       "微光披风",
	"item_mekansm":            "梅肯斯姆",
	"item_guardian_greaves":   "卫士胫甲",
	"item_lotus_orb":          "清莲宝珠",
	"item_solar_crest":        "炎阳纹章",
	"item_pipe":               "洞察烟斗",
	"item_crimson_guard":      "赤红甲",
	"item_pavise":             "长盾",
	"item_black_king_bar":     "黑皇杖",
	"item_rod_of_atos":        "阿托斯之棍",
	"item_gungir":             "缚灵索",
	"item_cyclone":            "Eul的神圣法杖",
	"item_wind_waker":         "风之杖",
	"item_witch_blade":        "巫师之刃",
	"item_devastator":         "绝刃",
	"item_phylactery":         "灵匣",
	"item_angels_demise":      "绝刃",
	"item_mjollnir":           "雷神之锤",
	"item_maelstrom":          "漩涡",
	"item_abyssal_blade":      "深渊之刃",
	"item_nullifier":          "否决坠饰",
	"item_revenants_brooch":   "英灵胸针",
	"item_refresher":          "刷新球",
	"item_tpscroll":           "回城卷轴",
	"item_travel_boots":       "远行鞋",
	"item_travel_boots_2":     "远行鞋",
	"item_orb_of_venom":       "淬毒之珠",
	"item_disperser":          "散魂剑",
	"item_diffusal_blade":     "净魂之刃",
	"item_manta":              "幻影斧",
	"item_satanic":            "撒旦之邪力",
}

// modifierSuffixes 用于清理 modifier 名称中的常见后缀，映射到对应技能名。
var modifierSuffixes = []string{
	"_debuff", "_buff", "_fade", "_stun", "_stunned", "_slow", "_root",
	"_silence", "_aura", "_thinker", "_burn", "_active", "_target", "_cast",
}

// AbilityCNName 将 Dota 2 技能、物品或状态名（如 invoker_sun_strike / modifier_invoker_tornado / item_dagon_5）
// 映射为可读中文名；未收录时回退为清洗前缀后的 Title Case 英文名；空串返回空串。
func AbilityCNName(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	key := strings.ToLower(trimmed)
	if cn, ok := abilityCNMap[key]; ok {
		return cn
	}

	// 处理 modifier_ 前缀与常见状态后缀（例如 modifier_invoker_tornado / modifier_dazzle_shallow_grave）
	cleaned := key
	if strings.HasPrefix(cleaned, "modifier_") {
		cleaned = strings.TrimPrefix(cleaned, "modifier_")
		if cn, ok := abilityCNMap[cleaned]; ok {
			return cn
		}
		for _, suf := range modifierSuffixes {
			if strings.HasSuffix(cleaned, suf) {
				trimmedSuf := strings.TrimSuffix(cleaned, suf)
				if cn, ok := abilityCNMap[trimmedSuf]; ok {
					return cn
				}
			}
		}
		if cn, ok := abilityCNMap["item_"+cleaned]; ok {
			return cn
		}
	}

	// 兼容 dota_unknown 或未知技能的优雅回退：清理前缀并 Title Case。
	fallback := cleaned
	fallback = strings.TrimPrefix(fallback, "item_")
	parts := strings.Split(fallback, "_")
	words := make([]string, 0, len(parts))
	for _, part := range parts {
		if part == "" {
			continue
		}
		runes := []rune(part)
		runes[0] = unicode.ToUpper(runes[0])
		words = append(words, string(runes))
	}
	return strings.Join(words, " ")
}

// FormatKeyEventDesc 将单条 KeyEvent 格式化为面向用户的简明中文事件描述。
func FormatKeyEventDesc(ev KeyEvent) string {
	targetCN := HeroCNName(ev.Target)
	abilityCN := AbilityCNName(ev.Detail)

	switch ev.Type {
	case "kill":
		switch {
		case abilityCN != "" && targetCN != "":
			return fmt.Sprintf("%s 击杀 %s", abilityCN, targetCN)
		case targetCN != "":
			return fmt.Sprintf("击杀 %s", targetCN)
		case abilityCN != "":
			return fmt.Sprintf("%s 击杀", abilityCN)
		default:
			return "完成击杀"
		}
	case "assist":
		if targetCN != "" {
			return fmt.Sprintf("助攻 %s", targetCN)
		}
		return "参与助攻"
	case "low_hp":
		return formatLowHPDetail(ev.Detail)
	case "ally_low_hp":
		if targetCN != "" {
			return fmt.Sprintf("队友 %s 濒危", targetCN)
		}
		return "队友残血"
	case "cast":
		if abilityCN != "" {
			return fmt.Sprintf("预判释放 %s", abilityCN)
		}
		return "预判施法"
	case "ultimate":
		if abilityCN != "" {
			return fmt.Sprintf("%s 团控", abilityCN)
		}
		return "完美团控"
	case "save":
		switch {
		case abilityCN != "" && targetCN != "":
			return fmt.Sprintf("%s 救下 %s", abilityCN, targetCN)
		case targetCN != "":
			return fmt.Sprintf("极限救下 %s", targetCN)
		case abilityCN != "":
			return fmt.Sprintf("%s 极限救人", abilityCN)
		default:
			return "极限救人"
		}
	case "buyback":
		return "买活重返战场"
	case TypeAegisSnatch:
		return "极限抢下不朽盾"
	case TypeGodlike:
		return "达成超越神杀"
	case "burst_start":
		if targetCN != "" {
			return fmt.Sprintf("爆发集火 %s", targetCN)
		}
		return "爆发起手"
	case "interrupt":
		switch {
		case targetCN != "" && abilityCN != "":
			return fmt.Sprintf("打断 %s %s", targetCN, abilityCN)
		case abilityCN != "":
			return fmt.Sprintf("极限打断 %s", abilityCN)
		case targetCN != "":
			return fmt.Sprintf("打断 %s 施法", targetCN)
		default:
			return "极限打断持续施法"
		}
	case "tp_arrival":
		return "传送支援落地"
	case "spell_reflect":
		if abilityCN != "" {
			return fmt.Sprintf("反制抵挡 %s", abilityCN)
		}
		return "关键技能弹反"
	default:
		if targetCN != "" {
			return fmt.Sprintf("%s %s", ClipLabelCN(ev.Type), targetCN)
		}
		if abilityCN != "" {
			return abilityCN
		}
		return ClipLabelCN(ev.Type)
	}
}

func formatLowHPDetail(detail string) string {
	d := strings.TrimSpace(detail)
	if strings.HasPrefix(d, "hp_") {
		val := strings.TrimPrefix(d, "hp_")
		if strings.HasSuffix(val, "%") {
			return "残血 " + val
		}
		if val != "" {
			return "残血 " + val + " HP"
		}
	}
	return "极限残血"
}

// PopulateClipSummaries 批量为每个 Clip 填充可读中文 Summary 及每条 KeyEvent 的 Desc。
// 若 Clip 已有非空 Summary（如用户预览选中并回传的摘要），保持原样不覆盖。
func PopulateClipSummaries(clips []Clip, tl *MatchTimeline) {
	for i := range clips {
		for j := range clips[i].KeyEvents {
			if strings.TrimSpace(clips[i].KeyEvents[j].Desc) == "" {
				clips[i].KeyEvents[j].Desc = FormatKeyEventDesc(clips[i].KeyEvents[j])
			}
		}
		if strings.TrimSpace(clips[i].Summary) == "" {
			clips[i].Summary = BuildClipSummary(&clips[i], tl)
		}
	}
}

// BuildClipSummary 根据片段类型、标签、关键事件与时间线事实，生成一句清晰准确的中文高光说明。
func BuildClipSummary(clip *Clip, tl *MatchTimeline) string {
	if clip == nil {
		return ""
	}
	for i := range clip.KeyEvents {
		if strings.TrimSpace(clip.KeyEvents[i].Desc) == "" {
			clip.KeyEvents[i].Desc = FormatKeyEventDesc(clip.KeyEvents[i])
		}
	}

	kills := collectClipKills(clip, tl)
	victims := collectVictimCNs(kills, clip.KeyEvents)
	victimList := formatHeroList(victims, 3)

	var primaryAbility string
	var maxDist float64
	var maxDistVictim, maxDistAbility string
	var maxLvlDiff, attLvl, tgtLvl int
	var underleveledVictim string
	for _, k := range kills {
		if primaryAbility == "" && k.Inflictor != "" {
			primaryAbility = AbilityCNName(k.Inflictor)
		}
		d := k.Distance
		if d <= 0 && tl != nil {
			if dist, ok := tl.DistanceBetween(k.Attacker, k.Target, k.Sec); ok {
				d = dist
			}
		}
		if d > maxDist {
			maxDist = d
			maxDistVictim = HeroCNName(k.Target)
			maxDistAbility = AbilityCNName(k.Inflictor)
		}
		if k.TargetLevel > 0 && k.AttackerLevel > 0 && k.TargetLevel-k.AttackerLevel > maxLvlDiff {
			maxLvlDiff = k.TargetLevel - k.AttackerLevel
			attLvl = k.AttackerLevel
			tgtLvl = k.TargetLevel
			underleveledVictim = HeroCNName(k.Target)
		}
	}

	lowHPText := ""
	for _, ke := range clip.KeyEvents {
		if ke.Type == "low_hp" {
			lowHPText = formatLowHPDetail(ke.Detail)
			break
		}
	}

	firstBlood := clipHasTag(clip.Tags, "first_blood")
	if !firstBlood && tl != nil && tl.FirstBlood != nil && tl.Target != nil {
		for _, k := range kills {
			if isFirstBloodKill(tl, k, tl.TargetNPC()) {
				firstBlood = true
				break
			}
		}
	}

	var summary string
	switch clip.Type {
	case TypeSkillshotKill:
		var cues []string
		if clipHasTag(clip.Tags, "blink_read") {
			cues = append(cues, "预判位移")
		}
		if clipHasTag(clip.Tags, "fog_blind") {
			cues = append(cues, "迷雾盲狙")
		}
		if clipHasTag(clip.Tags, "long_range") && len(cues) == 0 {
			cues = append(cues, "超远狙杀")
		}
		prefix := strings.Join(cues, "+")
		if maxDist >= 1000 {
			distStr := fmt.Sprintf("%d码", int(math.Round(maxDist)))
			if prefix != "" {
				prefix += "，" + distStr
			} else {
				prefix = distStr
			}
		}
		snipeTarget := victimList
		snipeSkill := primaryAbility
		if len(kills) >= 2 && maxDistVictim != "" {
			snipeTarget = maxDistVictim
			if maxDistAbility != "" {
				snipeSkill = maxDistAbility
			}
		}
		action := buildKillAction(snipeSkill, snipeTarget, "狙杀")
		if prefix != "" {
			summary = prefix + action
		} else {
			summary = "精准预判" + action
		}
		if len(kills) >= 2 && maxDistVictim != "" {
			others := otherHeroes(victims, maxDistVictim)
			if len(others) > 0 {
				summary += "，同段击杀" + formatHeroList(others, 2)
			}
		}

	case TypeSoloOutplay:
		var parts []string
		if clipHasTag(clip.Tags, "underleveled") && maxLvlDiff >= 2 {
			v := underleveledVictim
			if v == "" {
				v = firstOrEmpty(victims)
			}
			parts = append(parts, fmt.Sprintf("%d级越级反杀%d级%s", attLvl, tgtLvl, v))
		} else if clipHasTag(clip.Tags, "outnumbered") {
			enemyCnt := countEnemyAttackers(clip, kills, tl)
			if enemyCnt >= 2 {
				parts = append(parts, fmt.Sprintf("1v%d以少打多反杀%s", enemyCnt, victimList))
			} else {
				parts = append(parts, "以少打多反杀"+victimList)
			}
		} else {
			parts = append(parts, "极限操作反杀"+victimList)
		}
		if len(kills) >= 2 && victimList != "" && !strings.Contains(parts[0], "、") {
			parts = append(parts, fmt.Sprintf("连续收割%s", victimList))
		} else if primaryAbility != "" {
			parts = append(parts, primaryAbility+"终结")
		}
		if lowHPText != "" {
			parts = append(parts, lowHPText+"存活")
		}
		summary = strings.Join(parts, "，")

	case TypeBurstDelete:
		verb := "瞬间秒杀"
		if clipHasTag(clip.Tags, "crit_delete") {
			verb = "暴击一击秒杀"
		}
		burstTarget := ""
		burstAbility := primaryAbility
		for _, ke := range clip.KeyEvents {
			if ke.Type == "burst_start" && ke.Target != "" {
				burstTarget = HeroCNName(ke.Target)
				break
			}
		}
		if burstTarget != "" {
			for _, k := range kills {
				if HeroCNName(k.Target) == burstTarget && k.Inflictor != "" {
					burstAbility = AbilityCNName(k.Inflictor)
					break
				}
			}
		}
		targetText := victimList
		if burstTarget != "" && len(kills) >= 2 {
			targetText = burstTarget
		}
		if burstAbility != "" && targetText != "" {
			summary = fmt.Sprintf("2秒内%s%s%s", burstAbility, verb, targetText)
		} else if targetText != "" {
			summary = fmt.Sprintf("2秒内高额爆发%s%s", verb, targetText)
		} else {
			summary = "瞬间爆发秒杀敌方英雄"
		}
		if burstTarget != "" && len(kills) >= 2 {
			if others := otherHeroes(victims, burstTarget); len(others) > 0 {
				summary += "，同段击杀" + formatHeroList(others, 2)
			}
		}
		if clipHasTag(clip.Tags, "godlike") {
			summary += "（达成超越神杀）"
		}

	case TypeClutchKill:
		hpPrefix := lowHPText
		if hpPrefix == "" {
			hpPrefix = "残血"
		}
		action := buildKillAction(primaryAbility, victimList, "反杀")
		if clipHasTag(clip.Tags, "clutch_trade") {
			summary = fmt.Sprintf("%s极限换掉%s", hpPrefix, fallbackHero(victimList))
		} else {
			summary = fmt.Sprintf("%s%s并成功存活", hpPrefix, action)
		}

	case TypeClutchSave:
		var saveAbility, saveAlly string
		for _, ke := range clip.KeyEvents {
			if ke.Type == "save" {
				saveAbility = AbilityCNName(ke.Detail)
				saveAlly = HeroCNName(ke.Target)
				break
			}
		}
		switch {
		case saveAbility != "" && saveAlly != "":
			summary = fmt.Sprintf("%s极限救下濒危队友%s", saveAbility, saveAlly)
		case saveAlly != "":
			summary = fmt.Sprintf("极限救下濒危队友%s", saveAlly)
		default:
			summary = "关键时刻极限救下队友"
		}

	case TypeClutchInterrupt:
		var intTarget, intAbility string
		for _, ke := range clip.KeyEvents {
			if ke.Type == "interrupt" {
				intTarget = HeroCNName(ke.Target)
				intAbility = AbilityCNName(ke.Detail)
				break
			}
		}
		if clipHasTag(clip.Tags, "tp_interrupt") {
			if intTarget != "" && victimList != "" {
				summary = fmt.Sprintf("极限打断%s回城，留人击杀%s", intTarget, victimList)
			} else if intTarget != "" {
				summary = fmt.Sprintf("极限打断%s回城并完成留人击杀", intTarget)
			} else {
				summary = "极限打断敌方回城并留人击杀"
			}
		} else {
			switch {
			case intTarget != "" && intAbility != "":
				summary = fmt.Sprintf("极限打断%s%s", intTarget, intAbility)
			case intAbility != "":
				summary = fmt.Sprintf("关键时刻极限打断%s", intAbility)
			case intTarget != "":
				summary = fmt.Sprintf("极限打断%s关键大招", intTarget)
			default:
				summary = "关键时刻极限打断敌方持续大招"
			}
			if victimList != "" {
				summary += "，反杀" + victimList
			}
		}

	case TypeTPCountergank:
		var saveAlly string
		for _, ke := range clip.KeyEvents {
			if ke.Type == "save" && ke.Target != "" {
				saveAlly = HeroCNName(ke.Target)
				break
			}
		}
		switch {
		case saveAlly != "" && victimList != "":
			summary = fmt.Sprintf("千里传送支援救下%s，反打击杀%s", saveAlly, victimList)
		case saveAlly != "":
			summary = fmt.Sprintf("千里传送支援救下%s，配合队友完成反杀", saveAlly)
		case victimList != "":
			summary = fmt.Sprintf("千里传送支援落地反打，击杀%s", victimList)
		default:
			summary = "千里传送支援落地扭转局部战局"
		}

	case TypeBigUltimate:
		var ultAbility string
		for _, ke := range clip.KeyEvents {
			if ke.Type == "ultimate" {
				ultAbility = AbilityCNName(ke.Detail)
				break
			}
		}
		if ultAbility == "" {
			ultAbility = "关键大招"
		}
		if victimList != "" {
			summary = fmt.Sprintf("%s完美团控开团，收割%s", ultAbility, victimList)
		} else {
			summary = fmt.Sprintf("%s完美团控多名敌人，助力团战获胜", ultAbility)
		}

	case TypeAegisSnatch:
		if victimList != "" {
			summary = fmt.Sprintf("肉山坑极限抢盾，并击杀%s", victimList)
		} else {
			summary = "敌方击杀肉山瞬间极限抢下不朽之守护"
		}

	case TypeRoshanWipe:
		if victimList != "" {
			summary = fmt.Sprintf("肉山团灭对手，击杀%s", victimList)
		} else {
			summary = "肉山团战配合队友团灭对手"
		}

	case TypeBuybackTurnaround:
		if victimList != "" {
			summary = fmt.Sprintf("买活重返战场完成翻盘反杀，击杀%s", victimList)
		} else {
			summary = "买活重返战场扭转团战局势"
		}

	case TypeRampage, TypeUltraKill, TypeTripleKill, TypeDoubleKill:
		title := ClipLabelCN(clip.Type)
		spanStr := formatKillSpan(kills)
		base := title
		if spanStr != "" {
			base = spanStr + title
		}
		if victimList != "" {
			base += " " + victimList
		}
		var extras []string
		if lowHPText != "" {
			extras = append(extras, lowHPText+"存活")
		}
		if clipHasTag(clip.Tags, "long_range") && maxDist >= 1800 {
			extras = append(extras, fmt.Sprintf("%d码远距狙杀", int(math.Round(maxDist))))
		}
		if len(extras) > 0 {
			summary = base + "（" + strings.Join(extras, "、") + "）"
		} else {
			summary = base
		}

	case TypeSkirmish:
		nKills := len(kills)
		if nKills < 2 {
			nKills = countKeyEventType(clip.KeyEvents, "kill")
		}
		spanStr := formatKillSpan(kills)
		var base string
		if spanStr != "" && nKills >= 2 {
			base = fmt.Sprintf("%s连续收割%d人", spanStr, nKills)
		} else if nKills >= 2 {
			base = fmt.Sprintf("连续收割%d人", nKills)
		} else {
			base = "连续收割敌方英雄"
		}
		if victimList != "" {
			base += "：击杀" + victimList
		}
		if primaryAbility != "" {
			base += "（" + primaryAbility + "）"
		}
		summary = base

	case TypeGodlike:
		if victimList != "" {
			summary = fmt.Sprintf("击杀%s达成超越神杀", victimList)
		} else {
			summary = "连杀势不可挡，达成超越神杀"
		}

	case TypeTeamfight:
		assistVictims := collectAssistCNs(clip.KeyEvents)
		if victimList != "" {
			if len(assistVictims) > 0 {
				summary = fmt.Sprintf("高能团战击杀%s，并参与%d次助攻", victimList, len(assistVictims))
			} else {
				summary = fmt.Sprintf("高能团战收割%s", victimList)
			}
		} else if len(assistVictims) > 0 {
			summary = fmt.Sprintf("关键团战协助击杀%s", formatHeroList(assistVictims, 3))
		} else {
			summary = "高能团战关键输出"
		}

	case TypeSoloKill:
		var prefix []string
		if firstBlood {
			prefix = append(prefix, "一血！")
		}
		var quals []string
		if maxLvlDiff >= 2 {
			quals = append(quals, fmt.Sprintf("%d级越级", attLvl))
		}
		if maxDist >= 1000 {
			quals = append(quals, fmt.Sprintf("%d码", int(math.Round(maxDist))))
		} else if clipHasTag(clip.Tags, "solo_damage") {
			quals = append(quals, "高额单杀")
		}
		action := buildKillAction(primaryAbility, victimList, "击杀")
		if len(quals) == 1 && quals[0] == "高额单杀" && primaryAbility == "" && victimList != "" {
			summary = strings.Join(prefix, "") + "高额输出单杀" + victimList
		} else {
			summary = strings.Join(prefix, "") + strings.Join(quals, "") + action
		}

	default:
		if victimList != "" {
			summary = buildKillAction(primaryAbility, victimList, "击杀")
		} else if assistVictims := collectAssistCNs(clip.KeyEvents); len(assistVictims) > 0 {
			summary = "团战助攻 " + formatHeroList(assistVictims, 3)
		} else {
			summary = ClipLabelCN(clip.Label)
		}
	}

	if firstBlood && clip.Type != TypeSoloKill && !strings.HasPrefix(summary, "一血") {
		summary = "一血！" + summary
	}
	if clipHasTag(clip.Tags, "spell_reflect") && !strings.Contains(summary, "反制") && !strings.Contains(summary, "弹反") {
		var reflectAbility string
		for _, ke := range clip.KeyEvents {
			if ke.Type == "spell_reflect" && ke.Detail != "" {
				reflectAbility = AbilityCNName(ke.Detail)
				break
			}
		}
		if reflectAbility != "" {
			summary += fmt.Sprintf("（反制%s）", reflectAbility)
		} else {
			summary += "（关键技能弹反）"
		}
	}
	if clipHasTag(clip.Tags, "highground_fight") && !strings.Contains(summary, "高地") {
		summary += "（高地决战）"
	}
	if clip.Camera != nil && clip.Camera.Mode == ViewModePlayerView && !strings.Contains(summary, "第一视角") {
		summary += "（第一视角）"
	}
	return summary
}

func collectClipKills(clip *Clip, tl *MatchTimeline) []KillRecord {
	if tl != nil && tl.Target != nil {
		targetNPC := tl.TargetNPC()
		var out []KillRecord
		for _, k := range tl.Kills {
			if k.Attacker == targetNPC && k.Sec >= clip.StartSec-0.05 && k.Sec <= clip.EndSec+0.05 {
				out = append(out, k)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	var out []KillRecord
	for _, ke := range clip.KeyEvents {
		if ke.Type == "kill" {
			out = append(out, KillRecord{
				Sec:       ke.Sec,
				Target:    ke.Target,
				Inflictor: ke.Detail,
			})
		}
	}
	return out
}

func collectVictimCNs(kills []KillRecord, events []KeyEvent) []string {
	var out []string
	for _, k := range kills {
		if cn := HeroCNName(k.Target); cn != "" {
			out = append(out, cn)
		}
	}
	if len(out) == 0 {
		for _, ke := range events {
			if ke.Type == "kill" {
				if cn := HeroCNName(ke.Target); cn != "" {
					out = append(out, cn)
				}
			}
		}
	}
	return out
}

func collectAssistCNs(events []KeyEvent) []string {
	var out []string
	for _, ke := range events {
		if ke.Type == "assist" {
			if cn := HeroCNName(ke.Target); cn != "" {
				out = append(out, cn)
			}
		}
	}
	return dedupStrings(out)
}

func formatHeroList(names []string, limit int) string {
	if len(names) == 0 {
		return ""
	}
	if limit <= 0 || len(names) <= limit {
		return strings.Join(names, "、")
	}
	return fmt.Sprintf("%s等%d人", strings.Join(names[:limit], "、"), len(names))
}

func firstOrEmpty(names []string) string {
	if len(names) == 0 {
		return ""
	}
	return names[0]
}

func otherHeroes(names []string, exclude string) []string {
	var out []string
	skipped := false
	for _, n := range names {
		if !skipped && n == exclude {
			skipped = true
			continue
		}
		out = append(out, n)
	}
	return out
}

func fallbackHero(name string) string {
	if name == "" {
		return "敌方英雄"
	}
	return name
}

func buildKillAction(abilityCN, victimList, verb string) string {
	switch {
	case abilityCN != "" && victimList != "":
		return fmt.Sprintf("%s%s%s", abilityCN, verb, victimList)
	case victimList != "":
		return fmt.Sprintf("%s%s", verb, victimList)
	case abilityCN != "":
		return fmt.Sprintf("%s%s敌方英雄", abilityCN, verb)
	default:
		return verb + "敌方英雄"
	}
}

func formatKillSpan(kills []KillRecord) string {
	if len(kills) < 2 {
		return ""
	}
	span := kills[len(kills)-1].Sec - kills[0].Sec
	if span < 0.2 {
		return "瞬间"
	}
	if span < 10.0 {
		return fmt.Sprintf("%.1f秒内", span)
	}
	return fmt.Sprintf("%d秒内", int(math.Round(span)))
}

func countKeyEventType(events []KeyEvent, typ string) int {
	n := 0
	for _, ke := range events {
		if ke.Type == typ {
			n++
		}
	}
	return n
}

func clipHasTag(tags []string, want string) bool {
	for _, t := range tags {
		if t == want {
			return true
		}
	}
	return false
}

func countEnemyAttackers(clip *Clip, kills []KillRecord, tl *MatchTimeline) int {
	if tl == nil || tl.Target == nil {
		return 0
	}
	targetNPC := tl.TargetNPC()
	hi := clip.EndSec
	if len(kills) > 0 {
		hi = kills[0].Sec
	}
	lo := hi - 6.0
	if lo < 0 {
		lo = 0
	}
	attackers := map[string]struct{}{}
	for _, d := range tl.DamagesTo(targetNPC, lo, hi+0.05) {
		if d.AttackerIsHero && tl.IsEnemy(d.Attacker) {
			attackers[d.Attacker] = struct{}{}
		}
	}
	return len(attackers)
}

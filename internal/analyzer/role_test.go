package analyzer

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func buildRoleTestTimeline(targetIdx int, durationSec float64, eco map[int][]PlayerEconomySample) *MatchTimeline {
	heroes := map[int]string{
		0: "npc_dota_hero_antimage",
		1: "npc_dota_hero_invoker",
		2: "npc_dota_hero_axe",
		3: "npc_dota_hero_earthshaker",
		4: "npc_dota_hero_lion",
	}
	players := make(map[int]*Player, 5)
	for i := 0; i < 5; i++ {
		players[i] = &Player{Index: i, Slot: playerSlot(i), Team: TeamRadiant, HeroNPC: heroes[i]}
	}
	tl := &MatchTimeline{
		MatchID:         900001,
		TickRate:        30,
		GameStartTick:   1000,
		DurationSec:     durationSec,
		Target:          players[targetIdx],
		Players:         players,
		NetWorthSamples: eco,
	}
	tl.Finalize()
	return tl
}

func TestInferMatchRoleProfiles(t *testing.T) {
	t.Run("steady_core_pos1", func(t *testing.T) {
		eco := map[int][]PlayerEconomySample{
			0: {{Sec: 600, NetWorth: 6500, LastHits: 95}, {Sec: 2100, NetWorth: 26000, LastHits: 340}},
			1: {{Sec: 600, NetWorth: 5800, LastHits: 80}, {Sec: 2100, NetWorth: 22000, LastHits: 270}},
			2: {{Sec: 600, NetWorth: 4600, LastHits: 60}, {Sec: 2100, NetWorth: 16500, LastHits: 190}},
			3: {{Sec: 600, NetWorth: 2900, LastHits: 20, ObserverWards: 4, SentryWards: 4, SupportGold: 600}, {Sec: 2100, NetWorth: 10500, LastHits: 65, ObserverWards: 10, SentryWards: 12, SupportGold: 1800}},
			4: {{Sec: 600, NetWorth: 2200, LastHits: 10, ObserverWards: 6, SentryWards: 6, SupportGold: 900}, {Sec: 2100, NetWorth: 8000, LastHits: 35, ObserverWards: 16, SentryWards: 20, SupportGold: 3000}},
		}
		rp := InferMatchRole(buildRoleTestTimeline(0, 2100, eco))
		if rp.Early != RoleCore || rp.Late != RoleCore || rp.Arc != RoleArcSteadyCore || rp.Confidence < 0.70 {
			t.Fatalf("Pos 1 应判定为 steady_core，实际 %+v", rp)
		}
	})

	t.Run("steady_support_pos5_not_fooled_by_kills", func(t *testing.T) {
		eco := map[int][]PlayerEconomySample{
			0: {{Sec: 600, NetWorth: 6500, LastHits: 95}, {Sec: 2100, NetWorth: 26000, LastHits: 340}},
			1: {{Sec: 600, NetWorth: 5800, LastHits: 80}, {Sec: 2100, NetWorth: 22000, LastHits: 270}},
			2: {{Sec: 600, NetWorth: 4600, LastHits: 60}, {Sec: 2100, NetWorth: 16500, LastHits: 190}},
			3: {{Sec: 600, NetWorth: 3100, LastHits: 22, ObserverWards: 3, SentryWards: 3, SupportGold: 450}, {Sec: 2100, NetWorth: 11000, LastHits: 70, ObserverWards: 8, SentryWards: 10, SupportGold: 1400}},
			4: {{Sec: 600, NetWorth: 2200, LastHits: 10, ObserverWards: 6, SentryWards: 6, SupportGold: 900}, {Sec: 2100, NetWorth: 8000, LastHits: 35, ObserverWards: 16, SentryWards: 20, SupportGold: 3000}},
		}
		tl := buildRoleTestTimeline(4, 2100, eco)
		// 即使辅助前期拿了 4 个人头，也不应被误判为核心（D-07：击杀不作为角色特征）。
		tl.KillsCount = 4
		for i := 0; i < 4; i++ {
			tl.Kills = append(tl.Kills, KillRecord{Sec: float64(200 + i*60), Attacker: tl.Target.HeroNPC, Target: "npc_dota_hero_lina"})
		}
		rp := InferMatchRole(tl)
		if rp.Early != RoleSupport || rp.Late != RoleSupport || rp.Arc != RoleArcSteadySupport || rp.Confidence < 0.70 {
			t.Fatalf("带人头的 Pos 5 仍应判定为 steady_support，实际 %+v", rp)
		}
	})

	t.Run("support_to_core_late_transition", func(t *testing.T) {
		// 4 号位（莱恩）前期经济倒数第一且狂插眼，中后期转大哥经济冲到队内第 2、后半程增量第 1。
		eco := map[int][]PlayerEconomySample{
			0: {{Sec: 600, NetWorth: 6500, LastHits: 90}, {Sec: 2700, NetWorth: 29000, LastHits: 370}},
			1: {{Sec: 600, NetWorth: 5900, LastHits: 82}, {Sec: 2700, NetWorth: 20500, LastHits: 240}},
			2: {{Sec: 600, NetWorth: 4800, LastHits: 64}, {Sec: 2700, NetWorth: 18000, LastHits: 210}},
			3: {{Sec: 600, NetWorth: 3400, LastHits: 30, ObserverWards: 2, SentryWards: 2, SupportGold: 300}, {Sec: 2700, NetWorth: 11500, LastHits: 85, ObserverWards: 12, SentryWards: 14, SupportGold: 2200}},
			4: {{Sec: 600, NetWorth: 2100, LastHits: 8, ObserverWards: 6, SentryWards: 5, SupportGold: 850}, {Sec: 2700, NetWorth: 26500, LastHits: 290, ObserverWards: 7, SentryWards: 6, SupportGold: 1000}},
		}
		rp := InferMatchRole(buildRoleTestTimeline(4, 2700, eco))
		if rp.Early != RoleSupport || rp.Late != RoleCore || rp.Arc != RoleArcSupportToCore || rp.Confidence < 0.50 {
			t.Fatalf("辅助后期转C 应判定为 support_to_core，实际 %+v", rp)
		}
	})

	t.Run("core_to_support_transition", func(t *testing.T) {
		// 前期经济第 1，后期让经济买真假眼转工具人。
		eco := map[int][]PlayerEconomySample{
			0: {{Sec: 600, NetWorth: 6800, LastHits: 100}, {Sec: 2400, NetWorth: 11000, LastHits: 125, ObserverWards: 12, SentryWards: 14, SupportGold: 2400}},
			1: {{Sec: 600, NetWorth: 5200, LastHits: 70}, {Sec: 2400, NetWorth: 26000, LastHits: 340}},
			2: {{Sec: 600, NetWorth: 4500, LastHits: 55}, {Sec: 2400, NetWorth: 23000, LastHits: 280}},
			3: {{Sec: 600, NetWorth: 3500, LastHits: 35}, {Sec: 2400, NetWorth: 18500, LastHits: 220}},
			4: {{Sec: 600, NetWorth: 2400, LastHits: 15, ObserverWards: 5, SentryWards: 4, SupportGold: 700}, {Sec: 2400, NetWorth: 14500, LastHits: 140, ObserverWards: 6, SentryWards: 5, SupportGold: 850}},
		}
		rp := InferMatchRole(buildRoleTestTimeline(0, 2400, eco))
		if rp.Early != RoleCore || rp.Late != RoleSupport || rp.Arc != RoleArcCoreToSupport || rp.Confidence < 0.50 {
			t.Fatalf("核心后期转工具人应判定为 core_to_support，实际 %+v", rp)
		}
	})

	t.Run("turbo_mode_scale_invariant", func(t *testing.T) {
		// 加速模式绝对经济翻 2.5 倍，队内相对排名逻辑保持完全一致。
		eco := map[int][]PlayerEconomySample{
			0: {{Sec: 420, NetWorth: 16250, LastHits: 95}, {Sec: 1200, NetWorth: 65000, LastHits: 260}},
			1: {{Sec: 420, NetWorth: 14500, LastHits: 80}, {Sec: 1200, NetWorth: 55000, LastHits: 210}},
			2: {{Sec: 420, NetWorth: 11500, LastHits: 60}, {Sec: 1200, NetWorth: 41000, LastHits: 150}},
			3: {{Sec: 420, NetWorth: 7250, LastHits: 20, ObserverWards: 4, SentryWards: 4, SupportGold: 600}, {Sec: 1200, NetWorth: 26000, LastHits: 55, ObserverWards: 10, SentryWards: 12, SupportGold: 1800}},
			4: {{Sec: 420, NetWorth: 5500, LastHits: 10, ObserverWards: 6, SentryWards: 6, SupportGold: 900}, {Sec: 1200, NetWorth: 20000, LastHits: 30, ObserverWards: 16, SentryWards: 20, SupportGold: 3000}},
		}
		tlCore := buildRoleTestTimeline(0, 1200, eco)
		tlCore.GameMode = 23
		if rp := InferMatchRole(tlCore); rp.Arc != RoleArcSteadyCore {
			t.Fatalf("Turbo 模式 1 号位应为 steady_core，实际 %+v", rp)
		}
		tlSup := buildRoleTestTimeline(4, 1200, eco)
		tlSup.GameMode = 23
		if rp := InferMatchRole(tlSup); rp.Arc != RoleArcSteadySupport {
			t.Fatalf("Turbo 模式 5 号位应为 steady_support，实际 %+v", rp)
		}
	})

	t.Run("missing_data_or_ambiguous_midpack_falls_back_to_flex", func(t *testing.T) {
		if rp := InferMatchRole(&MatchTimeline{}); rp.Arc != RoleArcFlex || rp.Confidence != 0 {
			t.Fatalf("无采样应返回 flex/0，实际 %+v", rp)
		}
		// 队内 3 号位（经济、补刀均居中且无插眼倾向）置信度应低于 0.50 -> flex。
		eco := map[int][]PlayerEconomySample{
			0: {{Sec: 600, NetWorth: 6500, LastHits: 90}, {Sec: 2100, NetWorth: 25000, LastHits: 310}},
			1: {{Sec: 600, NetWorth: 5600, LastHits: 75}, {Sec: 2100, NetWorth: 21000, LastHits: 260}},
			2: {{Sec: 600, NetWorth: 4500, LastHits: 55}, {Sec: 2100, NetWorth: 16500, LastHits: 180}},
			3: {{Sec: 600, NetWorth: 3400, LastHits: 35}, {Sec: 2100, NetWorth: 12000, LastHits: 100}},
			4: {{Sec: 600, NetWorth: 2500, LastHits: 15}, {Sec: 2100, NetWorth: 8000, LastHits: 40}},
		}
		rp := InferMatchRole(buildRoleTestTimeline(2, 2100, eco))
		if rp.Early != RoleFlex || rp.Late != RoleFlex || rp.Arc != RoleArcFlex {
			t.Fatalf("中庸 3 号位应保守归为 flex，实际 %+v", rp)
		}
	})
}

func TestSynthesizerBoundedSupportRoleBoost(t *testing.T) {
	eco := map[int][]PlayerEconomySample{
		0: {{Sec: 600, NetWorth: 6500, LastHits: 95}, {Sec: 2100, NetWorth: 26000, LastHits: 340}},
		1: {{Sec: 600, NetWorth: 5800, LastHits: 80}, {Sec: 2100, NetWorth: 22000, LastHits: 270}},
		2: {{Sec: 600, NetWorth: 4600, LastHits: 60}, {Sec: 2100, NetWorth: 16500, LastHits: 190}},
		3: {{Sec: 600, NetWorth: 3000, LastHits: 20, ObserverWards: 3, SentryWards: 3, SupportGold: 450}, {Sec: 2100, NetWorth: 10500, LastHits: 65, ObserverWards: 8, SentryWards: 10, SupportGold: 1500}},
		4: {{Sec: 600, NetWorth: 2100, LastHits: 10, ObserverWards: 6, SentryWards: 6, SupportGold: 900}, {Sec: 2100, NetWorth: 7800, LastHits: 30, ObserverWards: 16, SentryWards: 20, SupportGold: 3000}},
	}
	synth := NewClipSynthesizer(DefaultSynthesizerConfig(), nil)

	// 1. 辅助局且缺少高分击杀片段：clutch_save (+8) / big_ultimate (+6) 获得有界加分（<=8）。
	tlSup := buildRoleTestTimeline(4, 2100, eco)
	baseSave, _ := LookupScene(TypeClutchSave)
	baseUlt, _ := LookupScene(TypeBigUltimate)
	clipsSup := synth.Synthesize([]Moment{
		{Type: TypeClutchSave, StartSec: 500, EndSec: 504},
		{Type: TypeBigUltimate, StartSec: 900, EndSec: 908},
	}, tlSup)
	if len(clipsSup) != 2 {
		t.Fatalf("期望 2 段，实际 %d", len(clipsSup))
	}
	if clipsSup[0].Score != baseSave.BaseScore+8 {
		t.Fatalf("辅助局 clutch_save 应加 +8 (%d)，实际 %d", baseSave.BaseScore+8, clipsSup[0].Score)
	}
	if clipsSup[1].Score != baseUlt.BaseScore+6 {
		t.Fatalf("辅助局 big_ultimate 应加 +6 (%d)，实际 %d", baseUlt.BaseScore+6, clipsSup[1].Score)
	}

	// 2. 辅助局如果已经有 >=2 段高分多杀片段（辅助杀疯了），不再触发辅助加分，也绝不门控击杀片段。
	clipsRampagingSup := synth.Synthesize([]Moment{
		{Type: TypeDoubleKill, StartSec: 300, EndSec: 305, TargetKills: 2},
		{Type: TypeTripleKill, StartSec: 600, EndSec: 610, TargetKills: 3},
		{Type: TypeClutchSave, StartSec: 900, EndSec: 904},
	}, tlSup)
	if len(clipsRampagingSup) != 3 {
		t.Fatalf("辅助拿多杀不应被门控，期望 3 段，实际 %d", len(clipsRampagingSup))
	}
	if clipsRampagingSup[2].Score != baseSave.BaseScore {
		t.Fatalf("已有 >=2 高分击杀片段时 clutch_save 不应再加分，期望 %d 实际 %d", baseSave.BaseScore, clipsRampagingSup[2].Score)
	}

	// 3. 核心局不触发辅助加分。
	tlCore := buildRoleTestTimeline(0, 2100, eco)
	clipsCore := synth.Synthesize([]Moment{
		{Type: TypeClutchSave, StartSec: 500, EndSec: 504},
	}, tlCore)
	if len(clipsCore) != 1 || clipsCore[0].Score != baseSave.BaseScore {
		t.Fatalf("核心局 clutch_save 应保持基础分 %d，实际 %+v", baseSave.BaseScore, clipsCore)
	}

	// 4. Top-N 截断回归测试（D-07：角色永不当闸门）：
	// 辅助局有 >= MaxClips(5) 段高分单杀片段（2x skillshot_kill=62 + 3x shutdown=56）+ 1 段 clutch_save(55->63)，
	// 启用加分时最终保留的击杀片段集合必须与关闭加分（RoleBoostMax=0）时完全一致，绝不可挤掉任何击杀片段。
	overCapMoments := []Moment{
		{Type: TypeSkillshotKill, StartSec: 200, EndSec: 204, Score: 62, TargetKills: 1},
		{Type: TypeSkillshotKill, StartSec: 400, EndSec: 404, Score: 62, TargetKills: 1},
		{Type: "shutdown", StartSec: 600, EndSec: 604, Score: 56, TargetKills: 1},
		{Type: "shutdown", StartSec: 800, EndSec: 804, Score: 56, TargetKills: 1},
		{Type: "shutdown", StartSec: 1000, EndSec: 1004, Score: 56, TargetKills: 1},
		{Type: TypeClutchSave, StartSec: 1200, EndSec: 1204, Score: 55},
	}
	noBoostCfg := DefaultSynthesizerConfig()
	noBoostCfg.RoleBoostMax = 0
	noBoostSynth := NewClipSynthesizer(noBoostCfg, nil)

	clipsNoBoost := noBoostSynth.Synthesize(overCapMoments, tlSup)
	clipsWithBoost := synth.Synthesize(overCapMoments, tlSup)
	if len(clipsNoBoost) != MaxClips || len(clipsWithBoost) != MaxClips {
		t.Fatalf("Top-N 截断后期望 %d 段，实际 noBoost=%d withBoost=%d", MaxClips, len(clipsNoBoost), len(clipsWithBoost))
	}
	for i := 0; i < MaxClips; i++ {
		if clipsWithBoost[i].Type != clipsNoBoost[i].Type || !almost(clipsWithBoost[i].StartSec, clipsNoBoost[i].StartSec) {
			t.Fatalf("辅助加分不得挤掉击杀片段: idx=%d withBoost=%s@%.1f noBoost=%s@%.1f",
				i, clipsWithBoost[i].Type, clipsWithBoost[i].StartSec, clipsNoBoost[i].Type, clipsNoBoost[i].StartSec)
		}
	}

	// 5. 功能片段之间允许加分生效：1 段击杀(skillshot_kill=62) + 5 段功能片段（含 aegis_snatch=60, clutch_save=55->63），
	// 受保护的 skillshot_kill 稳稳保留，同时 clutch_save(63) 可在剩余功能名额中胜过 aegis_snatch(60)。
	mixedOverCap := []Moment{
		{Type: TypeSkillshotKill, StartSec: 200, EndSec: 204, Score: 62, TargetKills: 1},
		{Type: TypeBuybackTurnaround, StartSec: 400, EndSec: 408, Score: 65},
		{Type: TypeBigUltimate, StartSec: 600, EndSec: 608, Score: 58},
		{Type: TypeTPCountergank, StartSec: 800, EndSec: 808, Score: 56},
		{Type: TypeAegisSnatch, StartSec: 1000, EndSec: 1004, Score: 60},
		{Type: TypeClutchSave, StartSec: 1200, EndSec: 1204, Score: 55},
	}
	clipsMixed := synth.Synthesize(mixedOverCap, tlSup)
	if len(clipsMixed) != MaxClips {
		t.Fatalf("混合场景期望 %d 段，实际 %d", MaxClips, len(clipsMixed))
	}
	hasSkillshot, hasClutchSave, hasAegis := false, false, false
	for _, c := range clipsMixed {
		switch c.Type {
		case TypeSkillshotKill:
			hasSkillshot = true
		case TypeClutchSave:
			hasClutchSave = true
		case TypeAegisSnatch:
			hasAegis = true
		}
	}
	if !hasSkillshot || !hasClutchSave || hasAegis {
		t.Fatalf("混合场景应保留受保护的 skillshot_kill 并让加分后的 clutch_save(63) 胜过 aegis_snatch(60)，实际 %+v", clipsMixed)
	}

	// 6. Stage 4a 兜底阶段回归测试（D-07：角色加分绝不挤掉兜底 solo_kill）：
	// 场景：steady_support 置信度高；主片段 clutch_save(55) + 兜底 solo_kill(38) + 经 enricher 加分后的纯助攻 teamfight(35 -> +4 = 39)。
	// 启用加分时必须仍选出 [clutch_save, solo_kill]，绝不可因 teamfight 35+4=39 > 38 而挤掉 solo_kill。
	fallbackMoments := []Moment{
		{Type: TypeClutchSave, StartSec: 300, EndSec: 304, Score: 55},
		{Type: TypeSoloKill, StartSec: 700, EndSec: 704, Score: 38, TargetKills: 1},
		{Type: TypeTeamfight, StartSec: 1100, EndSec: 1110, Score: 35, AssistOnly: true},
	}
	fbNoBoost := noBoostSynth.Synthesize(fallbackMoments, tlSup)
	fbWithBoost := synth.Synthesize(fallbackMoments, tlSup)
	if len(fbNoBoost) != 2 || len(fbWithBoost) != 2 {
		t.Fatalf("兜底阶段期望 2 段，实际 noBoost=%d withBoost=%d", len(fbNoBoost), len(fbWithBoost))
	}
	if fbWithBoost[0].Type != TypeClutchSave || fbWithBoost[1].Type != TypeSoloKill {
		t.Fatalf("辅助加分不得在兜底阶段挤掉 solo_kill: noBoost=%+v withBoost=%+v", fbNoBoost, fbWithBoost)
	}

	// 7. 自定义 HighScoreThreshold 回归测试：
	// 当 HighScoreThreshold=60 时，clutch_save 原始分 55 < 60，即便加分后 63 >= 60，
	// highScoreCount 必须按原始分计算，不得因加分减少兜底名额从而门控掉 solo_kill。
	highThreshCfg := DefaultSynthesizerConfig()
	highThreshCfg.HighScoreThreshold = 60
	highThreshCfg.MinHighScoreClips = 2
	highThreshNoBoostCfg := highThreshCfg
	highThreshNoBoostCfg.RoleBoostMax = 0
	htWithBoost := NewClipSynthesizer(highThreshCfg, nil).Synthesize([]Moment{
		{Type: TypeClutchSave, StartSec: 200, EndSec: 204, Score: 55},
		{Type: TypeBigUltimate, StartSec: 500, EndSec: 508, Score: 58},
		{Type: TypeSoloKill, StartSec: 900, EndSec: 904, Score: 38, TargetKills: 1},
	}, tlSup)
	htNoBoost := NewClipSynthesizer(highThreshNoBoostCfg, nil).Synthesize([]Moment{
		{Type: TypeClutchSave, StartSec: 200, EndSec: 204, Score: 55},
		{Type: TypeBigUltimate, StartSec: 500, EndSec: 508, Score: 58},
		{Type: TypeSoloKill, StartSec: 900, EndSec: 904, Score: 38, TargetKills: 1},
	}, tlSup)
	if len(htWithBoost) != len(htNoBoost) || len(htWithBoost) != 3 {
		t.Fatalf("自定义 HighScoreThreshold=60 下加分不得减少兜底名额: withBoost=%d noBoost=%d", len(htWithBoost), len(htNoBoost))
	}
}

func TestHighlightsToContractV2(t *testing.T) {
	win := true
	slot := 128
	h := &Highlights{
		SchemaVersion:    HighlightsSchemaVersion,
		AnalyzerVersion:  AnalyzerVersion(),
		MatchID:          9046220000,
		Steam32ID:        12345678,
		PlayerSlot:       0,
		HeroName:         "npc_dota_hero_invoker",
		HeroCN:           "祈求者",
		GameMode:         23,
		LobbyType:        0,
		GameStartTick:    4500,
		KDA:              &KDAStats{Kills: 15, Deaths: 0, Assists: 9},
		Win:              &win,
		MatchDurationSec: 1620.5,
		TickRate:         30,
		ReplayURL:        "http://example.invalid/9046220000.dem",
		RoleProfile:      &RoleProfile{Early: RoleCore, Late: RoleCore, Arc: RoleArcSteadyCore, Confidence: 0.88},
		Clips: []Clip{
			{
				ID:        "clip-1",
				Type:      TypeTripleKill,
				Variant:   "sunstrike_snipe",
				Label:     LabelTripleKill,
				LabelCN:   "三杀收割",
				Summary:   "天火三杀",
				StartTick: 20000,
				EndTick:   20600,
				StartSec:  516.67,
				EndSec:    536.67,
				Score:     62,
				Tags:      []string{"multikill", "triple_kill"},
				KeyEvents: []KeyEvent{{Sec: 525.0, Type: "kill", Target: "npc_dota_hero_axe", TargetSlot: &slot}},
				Camera:    &CameraPlan{Mode: ViewModeHeroChase, Reason: "default", Cues: []CameraCue{{AtSec: 524, Mode: ViewModeHeroChase, SubjectSlot: &slot}}},
			},
		},
	}

	v2 := h.ToContractV2()
	raw, err := v2.JSON()
	if err != nil {
		t.Fatalf("v2 JSON marshal failed: %v", err)
	}
	text := string(raw)

	// 验证契约清理字段（无 hero_cn / label_cn / replay_url）且 0 死亡显式输出。
	for _, forbidden := range []string{`"hero_cn"`, `"label_cn"`, `"replay_url"`} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("HighlightsV2 不应包含废弃字段 %s:\n%s", forbidden, text)
		}
	}
	if !strings.Contains(text, `"deaths": 0`) {
		t.Fatalf("HighlightsV2.kda 必须显式输出 deaths: 0:\n%s", text)
	}
	if v2.HeroID != 74 || v2.HeroSlug != "invoker" {
		t.Fatalf("HeroID/HeroSlug 期望 74/invoker，实际 %d/%q", v2.HeroID, v2.HeroSlug)
	}
	if !strings.HasPrefix(v2.AnalyzerVersion, AnalyzerCodeVersion+"+") {
		t.Fatalf("AnalyzerVersion 格式不符: %q", v2.AnalyzerVersion)
	}
	if v2.Clips[0].KeyEvents[0].Role != KeyEventRoleClimax || v2.Clips[0].KeyEvents[0].Weight <= 0 {
		t.Fatalf("KeyEventV2 应补齐 role/weight: %+v", v2.Clips[0].KeyEvents[0])
	}

	// kda=nil 必须序列化为 "kda": null
	hNilKDA := &Highlights{MatchID: 1, Steam32ID: 1, HeroName: "npc_dota_hero_axe", TickRate: 30}
	rawNil, _ := hNilKDA.ToContractV2().JSON()
	var parsed map[string]any
	if err := json.Unmarshal(rawNil, &parsed); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if v, exists := parsed["kda"]; !exists || v != nil {
		t.Fatalf("nil KDA 应显式序列化为 null，实际 exists=%v val=%v", exists, v)
	}
}

func TestExtractTimelineRealReplayEconomyAndGameMode(t *testing.T) {
	demPath := filepath.Join("..", "..", "data", "replays", "9046220000.dem")
	if _, err := os.Stat(demPath); err != nil {
		t.Skipf("real replay %s not present: %v", demPath, err)
	}
	// 从同局已知玩家中动态定位目标：先探测任意有效玩家或使用已知 steam32。
	// 9046220000 是本仓库本地样本回放，先查 corpus 里的 steam32 或跳过若不存在。
	corpusPath := filepath.Join("..", "..", "testdata", "scenebench", "corpus")
	entries, err := os.ReadDir(corpusPath)
	if err != nil {
		t.Skipf("no corpus dir: %v", err)
	}
	var steam32 int64
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "9046220000_") {
			cc := loadGoldenCorpusCase(t, filepath.Join(corpusPath, e.Name()))
			steam32 = cc.Steam32
			break
		}
	}
	if steam32 == 0 {
		t.Skip("no 9046220000 corpus entry to pick steam32")
	}

	tl, err := ExtractTimeline(demPath, Options{MatchID: 9046220000, Steam32ID: steam32})
	if err != nil {
		t.Fatalf("ExtractTimeline(%s) failed: %v", demPath, err)
	}
	if tl.GameMode != 23 {
		t.Fatalf("9046220000 GameMode 期望 23 (Turbo)，实际 %d", tl.GameMode)
	}
	if len(tl.NetWorthSamples) < 10 {
		t.Fatalf("NetWorthSamples 期望包含全部 10 名玩家，实际 %d", len(tl.NetWorthSamples))
	}
	for pIdx, samples := range tl.NetWorthSamples {
		if len(samples) < 5 {
			t.Fatalf("玩家 %d 经济采样条数过少: %d", pIdx, len(samples))
		}
		last := samples[len(samples)-1]
		if last.NetWorth <= 0 {
			t.Fatalf("玩家 %d 末条 NetWorth 应 > 0，实际 %+v", pIdx, last)
		}
		for i := 1; i < len(samples); i++ {
			if samples[i].Sec < samples[i-1].Sec {
				t.Fatalf("玩家 %d 经济采样未按时间升序: %v < %v", pIdx, samples[i].Sec, samples[i-1].Sec)
			}
		}
	}
	rp := InferMatchRole(tl)
	if rp.Confidence < 0 || rp.Confidence > 1 {
		t.Fatalf("RoleProfile confidence 越界: %+v", rp)
	}

	h, err := ParseFile(demPath, Options{MatchID: 9046220000, Steam32ID: steam32})
	if err != nil {
		t.Fatalf("ParseFile(%s) failed: %v", demPath, err)
	}
	if h.SchemaVersion != HighlightsSchemaVersion || h.HeroID <= 0 || h.HeroSlug == "" || h.KDA == nil || h.RoleProfile == nil {
		t.Fatalf("ParseFile v2 字段未填充完整: schema=%d hero=%d/%q kda=%+v rp=%+v",
			h.SchemaVersion, h.HeroID, h.HeroSlug, h.KDA, h.RoleProfile)
	}
	v2Raw, err := h.ToContractV2().JSON()
	if err != nil {
		t.Fatalf("ToContractV2().JSON() failed: %v", err)
	}
	if outPath := os.Getenv("DM_DUMP_V2_PATH"); outPath != "" {
		if err := os.WriteFile(outPath, v2Raw, 0o644); err != nil {
			t.Fatalf("write DM_DUMP_V2_PATH: %v", err)
		}
	}
	t.Logf("real replay 9046220000: game_mode=%d players_with_eco=%d target_samples=%d hero=%d/%s role_profile=%+v clips=%d",
		tl.GameMode, len(tl.NetWorthSamples), len(tl.NetWorthSamples[tl.Target.Index]), h.HeroID, h.HeroSlug, rp, len(h.Clips))
}

package analyzer

import (
	"strings"

	"github.com/j9kkk/dotamoment/internal/catalog"
)

// Phase 2 & Stage B 新增高光类型与标签常量（与 internal/catalog/data/scenes.yaml 一致）。
const (
	TypeSkillshotKill   = "skillshot_kill"
	TypeBigUltimate     = "big_ultimate"
	TypeClutchSave      = "clutch_save"
	TypeSoloOutplay     = "solo_outplay"
	TypeBurstDelete     = "burst_delete"
	TypeSkirmish        = "skirmish"
	TypeClutchInterrupt   = "clutch_interrupt"
	TypeTPCountergank     = "tp_countergank"
	TypeFirstBlood        = "first_blood"
	TypeShutdown          = "shutdown"
	TypeBlinkInitiation   = "blink_initiation"
	TypeGreatEscape       = "great_escape"
	TypeReincarnationTurn = "reincarnation_turn"
	TypeSpellCounter      = "spell_counter"
	TypeSmokeGank         = "smoke_gank"

	LabelSkillshotKill    = "SKILLSHOT KILL"
	LabelBigUltimate      = "BIG ULTIMATE"
	LabelClutchSave       = "CLUTCH SAVE"
	LabelSoloOutplay      = "SOLO OUTPLAY"
	LabelBurstDelete      = "BURST DELETE"
	LabelSkirmish         = "SKIRMISH"
	LabelClutchInterrupt  = "CLUTCH INTERRUPT"
	LabelTPCountergank    = "TP COUNTERGANK"
	LabelFirstBlood       = "FIRST BLOOD"
	LabelShutdown         = "SHUTDOWN"
	LabelBlinkInitiation  = "BLINK INITIATION"
	LabelGreatEscape      = "GREAT ESCAPE"
	LabelReincarnationTurn = "REINCARNATION TURN"
	LabelSpellCounter     = "SPELL COUNTER"
	LabelSmokeGank        = "SMOKE GANK"
)

func sceneMetaFromCatalog(sc catalog.Scene) SceneMeta {
	return SceneMeta{
		Type:           sc.Type,
		Label:          sc.Label,
		LabelCN:        sc.LabelCN,
		Category:       SceneCategory(sc.Category),
		BaseScore:      sc.BaseScore,
		Priority:       sc.Priority,
		PreExpandSec:   sc.PreExpandSec,
		PostExpandSec:  sc.PostExpandSec,
		MaxDurationSec: sc.MaxDurationSec,
	}
}

// LookupScene 按场景类型从唯一真相源 internal/catalog 查询 SceneMeta。
func LookupScene(sceneType string) (SceneMeta, bool) {
	sc, ok := catalog.Default().Scene(sceneType)
	if !ok {
		return SceneMeta{}, false
	}
	return sceneMetaFromCatalog(sc), true
}

// ClipLabelCN 将高光类型或英文标签映射为统一的中文高光短标题（唯一来源：internal/catalog）。
func ClipLabelCN(clipTypeOrLabel string) string {
	return catalog.Default().SceneLabelCN(clipTypeOrLabel)
}

// sceneLabelFor 返回场景对应的英文展示标签，未注册时回退原类型名。
func sceneLabelFor(sceneType string, extra map[string]SceneMeta) string {
	if extra != nil {
		if m, ok := extra[sceneType]; ok && m.Label != "" {
			return m.Label
		}
	}
	if m, ok := LookupScene(sceneType); ok && m.Label != "" {
		return m.Label
	}
	return sceneType
}

// sceneLabelCNFor 返回场景对应的中文短标题（唯一真相源），优先读取注入目录，回退 internal/catalog。
func sceneLabelCNFor(sceneType, label string, extra map[string]SceneMeta) string {
	if extra != nil {
		if m, ok := extra[sceneType]; ok && m.LabelCN != "" {
			return m.LabelCN
		}
	}
	if m, ok := LookupScene(sceneType); ok && m.LabelCN != "" {
		return m.LabelCN
	}
	if t := strings.TrimSpace(sceneType); t != "" {
		cn := ClipLabelCN(t)
		if cn != t {
			return cn
		}
	}
	if l := strings.TrimSpace(label); l != "" {
		return ClipLabelCN(l)
	}
	return ClipLabelCN(sceneType)
}

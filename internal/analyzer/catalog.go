package analyzer

import (
	"sort"
	"strings"
	"sync"
)

// Phase 2 & Stage B 新增高光类型与标签常量（与 Python / Frontend 冻结契约一致）。
const (
	TypeSkillshotKill   = "skillshot_kill"
	TypeBigUltimate     = "big_ultimate"
	TypeClutchSave      = "clutch_save"
	TypeSoloOutplay     = "solo_outplay"
	TypeBurstDelete     = "burst_delete"
	TypeSkirmish        = "skirmish"
	TypeClutchInterrupt = "clutch_interrupt"
	TypeTPCountergank   = "tp_countergank"

	LabelSkillshotKill   = "SKILLSHOT KILL"
	LabelBigUltimate     = "BIG ULTIMATE"
	LabelClutchSave      = "CLUTCH SAVE"
	LabelSoloOutplay     = "SOLO OUTPLAY"
	LabelBurstDelete     = "BURST DELETE"
	LabelSkirmish        = "SKIRMISH"
	LabelClutchInterrupt = "CLUTCH INTERRUPT"
	LabelTPCountergank   = "TP COUNTERGANK"
)

var (
	catalogMu      sync.RWMutex
	sceneCatalog   = map[string]SceneMeta{}
	labelCNAliases = map[string]string{
		"HIGHLIGHT": "天秀高光",
		"CUSTOM":    "自定义高光",
	}
)

var builtinScenes = []SceneMeta{
	{
		Type:           TypeSoloKill,
		Label:          LabelSoloKill,
		LabelCN:        "精准单杀",
		Category:       CategoryFallback,
		BaseScore:      SoloKillScore,
		Priority:       1,
		PreExpandSec:   8.0,
		PostExpandSec:  4.0,
		MaxDurationSec: 20.0,
	},
	{
		Type:           TypeTeamfight,
		Label:          LabelTeamfight,
		LabelCN:        "高能团战",
		Category:       CategoryPrimary,
		BaseScore:      45,
		Priority:       2,
		PreExpandSec:   8.0,
		PostExpandSec:  5.0,
		MaxDurationSec: 28.0,
	},
	{
		Type:           TypeSkirmish,
		Label:          LabelSkirmish,
		LabelCN:        "连续收割",
		Category:       CategoryPrimary,
		BaseScore:      46,
		Priority:       2,
		PreExpandSec:   5.5,
		PostExpandSec:  4.0,
		MaxDurationSec: 28.0,
	},
	{
		Type:           TypeGodlike,
		Label:          LabelGodlike,
		LabelCN:        "超越神杀",
		Category:       CategoryPrimary,
		BaseScore:      42,
		Priority:       3,
		PreExpandSec:   10.0,
		PostExpandSec:  5.0,
		MaxDurationSec: 24.0,
	},
	{
		Type:           TypeDoubleKill,
		Label:          LabelDoubleKill,
		LabelCN:        "双杀斩获",
		Category:       CategoryPrimary,
		BaseScore:      48,
		Priority:       4,
		PreExpandSec:   10.0,
		PostExpandSec:  5.0,
		MaxDurationSec: 28.0,
	},
	{
		Type:           TypeTripleKill,
		Label:          LabelTripleKill,
		LabelCN:        "三杀收割",
		Category:       CategoryPrimary,
		BaseScore:      50,
		Priority:       5,
		PreExpandSec:   10.0,
		PostExpandSec:  5.0,
		MaxDurationSec: 36.0,
	},
	{
		Type:           TypeBurstDelete,
		Label:          LabelBurstDelete,
		LabelCN:        "瞬间秒杀",
		Category:       CategoryPrimary,
		BaseScore:      54,
		Priority:       6,
		PreExpandSec:   5.0,
		PostExpandSec:  4.0,
		MaxDurationSec: 18.0,
	},
	{
		Type:           TypeClutchKill,
		Label:          LabelClutchKill,
		LabelCN:        "残血反杀",
		Category:       CategoryPrimary,
		BaseScore:      55,
		Priority:       6,
		PreExpandSec:   8.0,
		PostExpandSec:  5.0,
		MaxDurationSec: 24.0,
	},
	{
		Type:           TypeClutchSave,
		Label:          LabelClutchSave,
		LabelCN:        "极限救人",
		Category:       CategoryPrimary,
		BaseScore:      55,
		Priority:       6,
		PreExpandSec:   5.0,
		PostExpandSec:  5.0,
		MaxDurationSec: 20.0,
	},
	{
		Type:           TypeSoloOutplay,
		Label:          LabelSoloOutplay,
		LabelCN:        "以少打多",
		Category:       CategoryPrimary,
		BaseScore:      55,
		Priority:       6,
		PreExpandSec:   6.0,
		PostExpandSec:  4.5,
		MaxDurationSec: 22.0,
	},
	{
		Type:           TypeBigUltimate,
		Label:          LabelBigUltimate,
		LabelCN:        "完美团控",
		Category:       CategoryPrimary,
		BaseScore:      58,
		Priority:       6,
		PreExpandSec:   6.0,
		PostExpandSec:  6.0,
		MaxDurationSec: 24.0,
	},
	{
		Type:           TypeClutchInterrupt,
		Label:          LabelClutchInterrupt,
		LabelCN:        "极限断大",
		Category:       CategoryPrimary,
		BaseScore:      58,
		Priority:       6,
		PreExpandSec:   5.5,
		PostExpandSec:  4.5,
		MaxDurationSec: 20.0,
	},
	{
		Type:           TypeTPCountergank,
		Label:          LabelTPCountergank,
		LabelCN:        "千里支援",
		Category:       CategoryPrimary,
		BaseScore:      56,
		Priority:       6,
		PreExpandSec:   5.0,
		PostExpandSec:  5.0,
		MaxDurationSec: 24.0,
	},
	{
		Type:           TypeAegisSnatch,
		Label:          LabelAegisSnatch,
		LabelCN:        "极限抢盾",
		Category:       CategoryPrimary,
		BaseScore:      60,
		Priority:       7,
		PreExpandSec:   10.0,
		PostExpandSec:  8.0,
		MaxDurationSec: 25.0,
	},
	{
		Type:           TypeSkillshotKill,
		Label:          LabelSkillshotKill,
		LabelCN:        "预判狙杀",
		Category:       CategoryPrimary,
		BaseScore:      62,
		Priority:       8,
		PreExpandSec:   5.5,
		PostExpandSec:  4.0,
		MaxDurationSec: 20.0,
	},
	{
		Type:           TypeBuybackTurnaround,
		Label:          LabelBuybackTurnaround,
		LabelCN:        "买活反杀",
		Category:       CategoryPrimary,
		BaseScore:      65,
		Priority:       8,
		PreExpandSec:   8.0,
		PostExpandSec:  5.0,
		MaxDurationSec: 30.0,
	},
	{
		Type:           TypeRoshanWipe,
		Label:          LabelRoshanWipe,
		LabelCN:        "肉山团灭",
		Category:       CategoryPrimary,
		BaseScore:      70,
		Priority:       9,
		PreExpandSec:   8.0,
		PostExpandSec:  5.0,
		MaxDurationSec: 32.0,
	},
	{
		Type:           TypeUltraKill,
		Label:          LabelUltraKill,
		LabelCN:        "四杀狂飙",
		Category:       CategoryPrimary,
		BaseScore:      80,
		Priority:       10,
		PreExpandSec:   10.0,
		PostExpandSec:  5.0,
		MaxDurationSec: 45.0,
	},
	{
		Type:           TypeRampage,
		Label:          LabelRampage,
		LabelCN:        "五杀暴走",
		Category:       CategoryPrimary,
		BaseScore:      100,
		Priority:       11,
		PreExpandSec:   10.0,
		PostExpandSec:  5.0,
		MaxDurationSec: 55.0,
	},
	{
		Type:           TypeCustom,
		Label:          LabelCustom,
		LabelCN:        "自定义高光",
		Category:       CategoryPrimary,
		BaseScore:      100,
		Priority:       100,
		PreExpandSec:   0,
		PostExpandSec:  0,
		MaxDurationSec: 0,
	},
}

func init() {
	for _, meta := range builtinScenes {
		sceneCatalog[meta.Type] = meta
	}
}

// RegisterScene 向全局场景目录注册或更新一个场景定义（支持扩展新 Detector 时自动接入中文标题与合成参数）。
func RegisterScene(meta SceneMeta) {
	if meta.Type == "" {
		return
	}
	catalogMu.Lock()
	defer catalogMu.Unlock()
	sceneCatalog[meta.Type] = meta
}

// UnregisterScene 从全局场景目录移除一个自定义场景（主要用于测试清理）。
func UnregisterScene(sceneType string) {
	if sceneType == "" {
		return
	}
	catalogMu.Lock()
	defer catalogMu.Unlock()
	delete(sceneCatalog, sceneType)
}

// LookupScene 按场景类型查询 SceneMeta。
func LookupScene(sceneType string) (SceneMeta, bool) {
	catalogMu.RLock()
	defer catalogMu.RUnlock()
	m, ok := sceneCatalog[sceneType]
	return m, ok
}

// AllScenes 返回按 Priority 升序排列的全部已注册场景。
func AllScenes() []SceneMeta {
	catalogMu.RLock()
	out := make([]SceneMeta, 0, len(sceneCatalog))
	for _, m := range sceneCatalog {
		out = append(out, m)
	}
	catalogMu.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].Priority != out[j].Priority {
			return out[i].Priority < out[j].Priority
		}
		return out[i].Type < out[j].Type
	})
	return out
}

func normalizeSceneKey(raw string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(strings.ToUpper(strings.TrimSpace(raw)), "_", " ")), " ")
}

// ClipLabelCN 将高光类型（如 "buyback_turnaround"）或英文标签（如 "BUYBACK TURNAROUND"）
// 映射为统一的中文高光短标题。空串回退 "高光时刻"，未知非空字符串原样返回以保留自定义标题。
func ClipLabelCN(clipTypeOrLabel string) string {
	raw := strings.TrimSpace(clipTypeOrLabel)
	if raw == "" {
		return "高光时刻"
	}
	norm := normalizeSceneKey(raw)

	catalogMu.RLock()
	defer catalogMu.RUnlock()

	if direct, ok := sceneCatalog[strings.ToLower(raw)]; ok && direct.LabelCN != "" {
		return direct.LabelCN
	}
	// 按 Type 升序确定性遍历，避免 Go map 遍历顺序随机。
	keys := make([]string, 0, len(sceneCatalog))
	for k := range sceneCatalog {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		meta := sceneCatalog[k]
		if meta.LabelCN == "" {
			continue
		}
		if normalizeSceneKey(meta.Type) == norm || normalizeSceneKey(meta.Label) == norm {
			return meta.LabelCN
		}
	}
	if cn, ok := labelCNAliases[norm]; ok {
		return cn
	}
	return raw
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

// sceneLabelCNFor 返回场景对应的中文短标题（唯一真相源），优先读取注册目录的 LabelCN，回退 ClipLabelCN。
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

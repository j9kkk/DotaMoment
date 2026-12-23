package creator

import (
	"fmt"
	"math"
	"strings"
	"unicode/utf8"
)

// clipLabelCNMap 对齐四端统一中文高光映射（覆盖全部 18 类高光与常见别名）。
var clipLabelCNMap = map[string]string{
	"RAMPAGE":            "五杀暴走",
	"ULTRA KILL":         "四杀狂飙",
	"TRIPLE KILL":        "三杀收割",
	"DOUBLE KILL":        "双杀斩获",
	"AEGIS SNATCH":       "极限抢盾",
	"GODLIKE":            "超越神杀",
	"TEAMFIGHT":          "高能团战",
	"HERO KILL":          "精准单杀",
	"SOLO KILL":          "精准单杀",
	"BUYBACK TURNAROUND": "买活反杀",
	"ROSHAN WIPE":        "肉山团灭",
	"CLUTCH KILL":        "残血反杀",
	"SKILLSHOT KILL":     "预判狙杀",
	"BIG ULTIMATE":       "完美团控",
	"CLUTCH SAVE":        "极限救人",
	"SOLO OUTPLAY":       "以少打多",
	"BURST DELETE":       "瞬间秒杀",
	"SKIRMISH":           "连续收割",
	"CUSTOM":             "自定义高光",
	"CUSTOM CLIP":        "自定义高光",
	"HIGHLIGHT":          "天秀高光",
}

// ClipLabelCN 将高光类型（如 buyback_turnaround）或英文标签（如 BUYBACK TURNAROUND）映射为中文短标题。
func ClipLabelCN(clipTypeOrLabel string) string {
	raw := strings.TrimSpace(clipTypeOrLabel)
	if raw == "" {
		return "高光时刻"
	}
	key := strings.Join(strings.Fields(strings.ToUpper(strings.ReplaceAll(raw, "_", " "))), " ")
	if cn, ok := clipLabelCNMap[key]; ok {
		return cn
	}
	return raw
}

func resolveClipLabelCN(c ClipSnapshot) string {
	if strings.TrimSpace(c.Type) != "" {
		cn := ClipLabelCN(c.Type)
		if cn != strings.TrimSpace(c.Type) {
			return cn
		}
	}
	if strings.TrimSpace(c.Label) != "" {
		return ClipLabelCN(c.Label)
	}
	if strings.TrimSpace(c.Type) != "" {
		return ClipLabelCN(c.Type)
	}
	return "高光时刻"
}

// BuildPublishKit 纯 Go 确定性生成抖音、B 站与微信三端爆款发布文案（零外网依赖，<1ms）。
func BuildPublishKit(job *JobSnapshot, jianyingEligible bool) PublishKitResponse {
	if job == nil {
		job = &JobSnapshot{}
	}

	heroCN := resolveHeroDisplay(job)
	kda := fmt.Sprintf("%d/%d/%d", job.Kills, job.Deaths, job.Assists)
	topHighlightCN, distinctLabels := summarizeHighlights(job.Clips)
	resultTag := resolveResultLabel(job.Win)

	douyin := buildDouyinCopy(job, heroCN, kda, topHighlightCN, distinctLabels, resultTag)
	bilibili := buildBilibiliCopy(job, heroCN, kda, topHighlightCN, distinctLabels, resultTag)
	wechat := buildWeChatCopy(job, heroCN, kda, topHighlightCN, distinctLabels, resultTag)

	draftURL := ""
	if strings.TrimSpace(job.JobID) != "" {
		draftURL = fmt.Sprintf("/api/jobs/%s/jianying-draft", strings.TrimSpace(job.JobID))
	}

	return PublishKitResponse{
		JobID:            job.JobID,
		MatchID:          job.MatchID,
		HeroCN:           heroCN,
		KDA:              kda,
		TopHighlightCN:   topHighlightCN,
		CoverURL:         job.CoverURL,
		PosterURL:        job.PosterURL,
		ShareURL:         job.ShareURL,
		JianyingEligible: jianyingEligible,
		JianyingDraftURL: draftURL,
		Platforms: PublishKitPlatforms{
			Douyin:   douyin,
			Bilibili: bilibili,
			WeChat:   wechat,
		},
	}
}

func buildDouyinCopy(job *JobSnapshot, heroCN, kda, topCN string, distinct []string, resultTag string) PlatformCopy {
	var title string
	if job.Kills > 0 {
		title = fmt.Sprintf("%s%d杀%s！这波操作对手直接破防", heroCN, job.Kills, topCN)
	} else {
		title = fmt.Sprintf("%s%s名场面！这波操作直接拉满", heroCN, topCN)
	}
	title = truncateRunes(title, 30)

	var descParts []string
	if resultTag != "" {
		descParts = append(descParts, fmt.Sprintf("%s本局战绩 %s（%s），%d 段高能操作一镜到底！", heroCN, kda, resultTag, maxInt(len(job.Clips), 1)))
	} else {
		descParts = append(descParts, fmt.Sprintf("%s本局战绩 %s，%d 段高能操作一镜到底！", heroCN, kda, maxInt(len(job.Clips), 1)))
	}
	if len(distinct) >= 2 {
		descParts = append(descParts, fmt.Sprintf("全程高能：%s + %s，看到最后绝对值回票价！", distinct[0], distinct[1]))
	} else {
		descParts = append(descParts, fmt.Sprintf("核心高光：%s，评论区说说这波你打几分？", topCN))
	}
	if tag := strings.TrimSpace(job.CustomTag); tag != "" {
		descParts = append(descParts, "关注 "+tag+"，每天更新 Dota2 实战名场面！")
	}
	desc := strings.Join(descParts, " ")

	tags := dedupeTags([]string{
		"#Dota2",
		"#刀塔2",
		"#Dota2高光",
		"#" + heroCN,
		"#" + topCN,
		"#电竞名场面",
	})
	for _, lbl := range distinct {
		if len(tags) >= 8 {
			break
		}
		tags = appendUniqueTag(tags, "#"+lbl)
	}
	if len(tags) < 6 {
		tags = appendUniqueTag(tags, "#Dota2精彩集锦")
	}

	fullText := strings.Join([]string{title, desc, strings.Join(tags, " ")}, "\n")
	return PlatformCopy{
		Platform:     "douyin",
		PlatformName: "抖音",
		Title:        title,
		Description:  desc,
		Hashtags:     tags,
		FullText:     fullText,
	}
}

func buildBilibiliCopy(job *JobSnapshot, heroCN, kda, topCN string, distinct []string, resultTag string) PlatformCopy {
	highlightCombo := topCN
	if len(distinct) >= 2 {
		highlightCombo = distinct[0] + "+" + distinct[1]
	}
	title := fmt.Sprintf("【Dota2高光】%s %s %s！全员拉满名场面实录", heroCN, kda, highlightCombo)
	title = truncateRunes(title, 50)

	var lines []string
	summary := fmt.Sprintf("对局 ID：%d | 英雄：%s | 战绩：%s", job.MatchID, heroCN, kda)
	if resultTag != "" {
		summary += "（" + resultTag + "）"
	}
	lines = append(lines, summary)

	if len(job.Clips) > 0 {
		lines = append(lines, "", "高光时间轴：")
		for _, c := range job.Clips {
			lines = append(lines, fmt.Sprintf("%s %s", formatMMSS(c.StartSec), resolveClipLabelCN(c)))
		}
	} else {
		lines = append(lines, "", fmt.Sprintf("高光时间轴：\n00:00 %s", topCN))
	}

	if tag := strings.TrimSpace(job.CustomTag); tag != "" {
		lines = append(lines, "", "创作者："+tag)
	}
	lines = append(lines, "", "如果喜欢这波操作，欢迎一键三连支持！")
	desc := strings.Join(lines, "\n")

	tags := dedupeTags([]string{
		"Dota2",
		"刀塔2",
		"电子竞技",
		heroCN,
		topCN,
		"Dota2高光",
	})
	for _, lbl := range distinct {
		if len(tags) >= 8 {
			break
		}
		tags = appendUniqueTag(tags, lbl)
	}

	fullText := title + "\n\n" + desc + "\n\n标签：" + strings.Join(tags, " / ")
	return PlatformCopy{
		Platform:     "bilibili",
		PlatformName: "B站",
		Title:        title,
		Description:  desc,
		Hashtags:     tags,
		FullText:     fullText,
	}
}

func buildWeChatCopy(job *JobSnapshot, heroCN, kda, topCN string, distinct []string, resultTag string) PlatformCopy {
	title := fmt.Sprintf("刚打完一局%s（%s），这波%s必须发群里晒一下！", heroCN, kda, topCN)
	title = truncateRunes(title, 40)

	var lines []string
	switch resultTag {
	case "胜利":
		lines = append(lines, fmt.Sprintf("这把%s手感拉满，打出 %s 拿下胜利！", heroCN, kda))
	case "惜败":
		lines = append(lines, fmt.Sprintf("虽然惜败，但这把%s %s 的%s操作尽力局必须留档！", heroCN, kda, topCN))
	default:
		lines = append(lines, fmt.Sprintf("今日开黑战报：%s %s，直接奉上%s名场面！", heroCN, kda, topCN))
	}
	if len(distinct) >= 2 {
		lines = append(lines, fmt.Sprintf("本局集锦包含 %s、%s 等 %d 段高光。", distinct[0], distinct[1], len(job.Clips)))
	}
	if tag := strings.TrimSpace(job.CustomTag); tag != "" {
		lines = append(lines, "来自 "+tag)
	}
	if shareURL := strings.TrimSpace(job.ShareURL); shareURL != "" {
		lines = append(lines, "高光成片直达："+shareURL)
	}
	desc := strings.Join(lines, "\n")

	tags := dedupeTags([]string{
		"#Dota2",
		"#开黑高光",
		"#" + heroCN,
		"#" + topCN,
		"#Dota2高光",
	})

	fullText := strings.Join([]string{title, desc, strings.Join(tags, " ")}, "\n")
	return PlatformCopy{
		Platform:     "wechat",
		PlatformName: "微信视频号 / 开黑群",
		Title:        title,
		Description:  desc,
		Hashtags:     tags,
		FullText:     fullText,
	}
}

func summarizeHighlights(clips []ClipSnapshot) (topCN string, distinct []string) {
	if len(clips) == 0 {
		return "天秀高光", []string{"天秀高光"}
	}
	bestIdx := 0
	for i := 1; i < len(clips); i++ {
		if clips[i].Score > clips[bestIdx].Score {
			bestIdx = i
		}
	}
	topCN = resolveClipLabelCN(clips[bestIdx])

	seen := map[string]struct{}{topCN: {}}
	distinct = append(distinct, topCN)
	for _, c := range clips {
		lbl := resolveClipLabelCN(c)
		if _, ok := seen[lbl]; ok {
			continue
		}
		seen[lbl] = struct{}{}
		distinct = append(distinct, lbl)
	}
	return topCN, distinct
}

func resolveHeroDisplay(job *JobSnapshot) string {
	if cn := strings.TrimSpace(job.HeroCN); cn != "" {
		return cn
	}
	name := strings.TrimSpace(job.HeroName)
	name = strings.TrimPrefix(name, "npc_dota_hero_")
	name = strings.TrimPrefix(name, "npc_dota_")
	name = strings.ReplaceAll(name, "_", " ")
	name = strings.TrimSpace(name)
	if name != "" {
		return name
	}
	return "英雄"
}

func resolveResultLabel(win *bool) string {
	if win == nil {
		return ""
	}
	if *win {
		return "胜利"
	}
	return "惜败"
}

func formatMMSS(sec float64) string {
	if sec < 0 || math.IsNaN(sec) || math.IsInf(sec, 0) {
		sec = 0
	}
	total := int(math.Floor(sec + 0.5))
	mins := total / 60
	rem := total % 60
	return fmt.Sprintf("%02d:%02d", mins, rem)
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	return string(runes[:maxRunes])
}

func dedupeTags(tags []string) []string {
	out := make([]string, 0, len(tags))
	for _, t := range tags {
		out = appendUniqueTag(out, t)
	}
	return out
}

func appendUniqueTag(tags []string, candidate string) []string {
	c := strings.TrimSpace(candidate)
	if c == "" || c == "#" {
		return tags
	}
	for _, existing := range tags {
		if existing == c {
			return tags
		}
	}
	return append(tags, c)
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

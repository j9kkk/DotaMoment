package analyzer

import (
	"sort"
	"strings"
)

// AttachKeyEvents 将落入每段 clip [StartSec, EndSec] 区间内的精确关键时刻写入 clip.KeyEvents。
// 优先挂载主角直接击杀/抢盾/超神时刻；若某段（如纯助攻团战）内无直接击杀，则退回挂载主角助攻时刻。
func AttachKeyEvents(clips []Clip, primaryEvents, assistEvents []KeyEvent) {
	if len(clips) == 0 {
		return
	}
	filterIn := func(pool []KeyEvent, lo, hi float64) []KeyEvent {
		var out []KeyEvent
		for _, ev := range pool {
			if ev.Sec >= lo-0.05 && ev.Sec <= hi+0.05 {
				out = append(out, ev)
			}
		}
		sort.SliceStable(out, func(i, j int) bool { return out[i].Sec < out[j].Sec })
		return out
	}
	for i := range clips {
		matched := filterIn(primaryEvents, clips[i].StartSec, clips[i].EndSec)
		if len(matched) == 0 && len(assistEvents) > 0 {
			matched = filterIn(assistEvents, clips[i].StartSec, clips[i].EndSec)
		}
		clips[i].KeyEvents = matched
	}
}

// BuildCustomClips 将用户自定义的时间段列表映射到精确的 replay tick，
// 过滤无效区间（EndSec <= StartSec 或 EndSec <= 0），按 StartTick 升序排列并编号 clip-1..clip-N。
// Label 为空时回退为 LabelCustom（"CUSTOM CLIP"）。
func BuildCustomClips(inputs []CustomClipInput, tickRate float64, gameStartTick uint32) []Clip {
	if tickRate <= 0 {
		tickRate = 30
	}
	clips := make([]Clip, 0, len(inputs))
	for _, in := range inputs {
		start := in.StartSec
		if start < 0 {
			start = 0
		}
		if in.EndSec <= start {
			continue
		}
		label := strings.TrimSpace(in.Label)
		if label == "" {
			label = LabelCustom
		}
		typ := strings.TrimSpace(in.Type)
		if typ == "" {
			typ = TypeCustom
		}
		cam := NormalizeCameraPlan(in.Camera)
		summary := strings.TrimSpace(in.Summary)
		if cam == nil || cam.Mode != ViewModePlayerView {
			summary = stripPlayerViewSummaryTag(summary)
		}
		startTick := SecToTick(start, tickRate, gameStartTick)
		endTick := SecToTick(in.EndSec, tickRate, gameStartTick)
		if endTick <= startTick {
			endTick = startTick + 1
		}
		labelCN := strings.TrimSpace(in.LabelCN)
		if labelCN == "" {
			if typ != "" && typ != TypeCustom {
				cn := ClipLabelCN(typ)
				if cn != typ {
					labelCN = cn
				}
			}
			if labelCN == "" {
				labelCN = ClipLabelCN(label)
			}
		}
		clips = append(clips, Clip{
			Type:      typ,
			Label:     label,
			LabelCN:   labelCN,
			Summary:   summary,
			StartTick: startTick,
			EndTick:   endTick,
			StartSec:  TickToSec(startTick, tickRate, gameStartTick),
			EndSec:    TickToSec(endTick, tickRate, gameStartTick),
			Score:     100,
			Tags:      dedupStrings(in.Tags),
			Camera:    cam,
		})
	}
	sort.SliceStable(clips, func(i, j int) bool { return clips[i].StartTick < clips[j].StartTick })
	for i := range clips {
		clips[i].ID = clipID(i + 1)
	}
	return clips
}

package analyzer

import (
	"math"
	"testing"
)

func almost(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

// 连杀事件必须覆盖整条连杀链的 [首杀, 末杀]，而不是第 3/4/5 杀那一刻。
func TestMultikillEventsChain(t *testing.T) {
	cases := []struct {
		name  string
		kills []float64
		want  []Event
	}{
		{
			name:  "双杀不出高光",
			kills: []float64{100, 110},
			want:  nil,
		},
		{
			name:  "三杀覆盖首杀到末杀",
			kills: []float64{100, 110, 120},
			want:  []Event{{Type: TypeTripleKill, StartSec: 100, EndSec: 120}},
		},
		{
			name:  "四杀只在连杀链上产出一个 ultra_kill",
			kills: []float64{100, 110, 120, 130},
			want:  []Event{{Type: TypeUltraKill, StartSec: 100, EndSec: 130}},
		},
		{
			name:  "暴走",
			kills: []float64{100, 110, 120, 130, 140},
			want:  []Event{{Type: TypeRampage, StartSec: 100, EndSec: 140}},
		},
		{
			name:  "六连杀（买活再杀）仍算一条链的最高等级",
			kills: []float64{100, 110, 120, 130, 140, 150},
			want:  []Event{{Type: TypeRampage, StartSec: 100, EndSec: 150}},
		},
		{
			name:  "间隔正好 18 秒仍算连杀",
			kills: []float64{100, 118, 136},
			want:  []Event{{Type: TypeTripleKill, StartSec: 100, EndSec: 136}},
		},
		{
			name:  "间隔超过 18 秒断链",
			kills: []float64{100, 118.5, 137},
			want:  nil,
		},
		{
			name:  "乱序输入按时间排序",
			kills: []float64{120, 100, 110},
			want:  []Event{{Type: TypeTripleKill, StartSec: 100, EndSec: 120}},
		},
		{
			name:  "空输入",
			kills: nil,
			want:  nil,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := MultikillEvents(tc.kills, nil)
			if len(got) != len(tc.want) {
				t.Fatalf("事件数 %d，期望 %d（%v）", len(got), len(tc.want), got)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("事件 %d = %+v，期望 %+v", i, got[i], tc.want[i])
				}
			}
		})
	}
}

func TestMultikillEventsDeathResetsChain(t *testing.T) {
	// 100、110 两杀之间玩家自己死了一次 → 链重置，110 与 120 才起新链，不足三杀。
	kills := []float64{100, 110, 120}
	deaths := []float64{105}
	if got := MultikillEvents(kills, deaths); len(got) != 0 {
		t.Fatalf("死亡后应重置连杀链，实际 %v", got)
	}

	// 无死亡时同样三杀成立，反证前一条不是窗口问题。
	got := MultikillEvents(kills, nil)
	if len(got) != 1 || got[0].Type != TypeTripleKill || !almost(got[0].StartSec, 100) || !almost(got[0].EndSec, 120) {
		t.Fatalf("无死亡应产出三杀 [100,120]，实际 %v", got)
	}
}

// 评审给出的两个硬性案例：起点必须来自连杀链首杀，且同一条链不能被拆成两段。
func TestBuildClipsChainWindow(t *testing.T) {
	// 100/115/130 三杀 → clip 起点 90s、终点 135s。
	clips := BuildClips(MultikillEvents([]float64{100, 115, 130}, nil), 30, 0)
	if len(clips) != 1 {
		t.Fatalf("期望 1 段，实际 %d: %+v", len(clips), clips)
	}
	c := clips[0]
	if c.Type != TypeTripleKill || !almost(c.StartSec, 90) || !almost(c.EndSec, 135) {
		t.Fatalf("三杀窗口应为 triple_kill [90,135]，实际 %s [%v,%v]", c.Type, c.StartSec, c.EndSec)
	}
}

func TestBuildClipsChainNotSplit(t *testing.T) {
	// 100/115/130/147：130→147 间隔 17s ≤ 18s，属同一条四杀链，不得拆成三段 clip。
	clips := BuildClips(MultikillEvents([]float64{100, 115, 130, 147}, nil), 30, 0)
	if len(clips) != 1 {
		t.Fatalf("同一条连杀链应合并为 1 段，实际 %d: %+v", len(clips), clips)
	}
	c := clips[0]
	if c.Type != TypeUltraKill || !almost(c.StartSec, 90) || !almost(c.EndSec, 152) {
		t.Fatalf("四杀窗口应为 ultra_kill [90,152]，实际 %s [%v,%v]", c.Type, c.StartSec, c.EndSec)
	}
}

func TestBuildClipsExpandAndClamp(t *testing.T) {
	// 事件在 5s：起点前扩 10s 会被夹紧到 0，终点后扩 5s = 10s。
	clips := BuildClips([]Event{{Type: TypeTripleKill, StartSec: 5, EndSec: 5}}, 30, 1000)
	if len(clips) != 1 {
		t.Fatalf("期望 1 段，实际 %d", len(clips))
	}
	c := clips[0]
	if c.ID != "clip-1" || c.Type != TypeTripleKill || c.Label != LabelTripleKill || c.Score != 50 {
		t.Fatalf("clip 字段不符: %+v", c)
	}
	if c.StartSec != 0 || c.StartTick != 1000 {
		t.Fatalf("起点应夹紧到 0 秒/tick 1000：%+v", c)
	}
	if !almost(c.EndSec, 10) || c.EndTick != 1300 {
		t.Fatalf("终点应为 10 秒/tick 1300：%+v", c)
	}
}

func TestBuildClipsTickSecConsistent(t *testing.T) {
	clips := BuildClips([]Event{{Type: TypeRampage, StartSec: 1200.5, EndSec: 1200.5}}, 30, 21514)
	if len(clips) != 1 {
		t.Fatalf("期望 1 段，实际 %d", len(clips))
	}
	c := clips[0]
	if got := SecToTick(c.StartSec, 30, 21514); got != c.StartTick {
		t.Fatalf("start_sec -> tick 不一致: %d vs %d", got, c.StartTick)
	}
	if got := SecToTick(c.EndSec, 30, 21514); got != c.EndTick {
		t.Fatalf("end_sec -> tick 不一致: %d vs %d", got, c.EndTick)
	}
	if !almost(c.StartSec, 1190.5) || !almost(c.EndSec, 1205.5) {
		t.Fatalf("前后扩展不符: %+v", c)
	}
}

// 扩展后的区间重叠时必须合并，并取最高优先级类型。
func TestBuildClipsMergeOverlapKeepsHighestPriority(t *testing.T) {
	// 连杀链 [100,110] 扩展成 [90,115]，抢盾 [112,112] 扩展成 [102,117]，两段重叠。
	events := []Event{
		{Type: TypeTripleKill, StartSec: 100, EndSec: 110},
		{Type: TypeRampage, StartSec: 112, EndSec: 112},
	}
	clips := BuildClips(events, 30, 0)
	if len(clips) != 1 {
		t.Fatalf("重叠区间应合并为 1 段，实际 %d: %+v", len(clips), clips)
	}
	c := clips[0]
	if c.Type != TypeRampage || c.Label != LabelRampage || c.Score != 100 {
		t.Fatalf("合并后应取最高优先级 rampage：%+v", c)
	}
	if !almost(c.StartSec, 90) || !almost(c.EndSec, 117) {
		t.Fatalf("合并区间应为 [90,117]，实际 [%v,%v]", c.StartSec, c.EndSec)
	}
}

// 连杀链区间本身较长时，后段不得因为只按末杀扩展而截断。
func TestBuildClipsLongChainCovered(t *testing.T) {
	kills := []float64{3588, 3603, 3612, 3615}
	clips := BuildClips(MultikillEvents(kills, nil), 30, 21514)
	if len(clips) != 1 {
		t.Fatalf("期望 1 段，实际 %d", len(clips))
	}
	c := clips[0]
	if !almost(c.StartSec, 3578) || !almost(c.EndSec, 3620) {
		t.Fatalf("四杀链应覆盖 [3578,3620]，实际 [%v,%v]", c.StartSec, c.EndSec)
	}
}

func TestBuildClipsDisjointOrdered(t *testing.T) {
	events := []Event{
		{Type: TypeAegisSnatch, StartSec: 300, EndSec: 300},
		{Type: TypeTripleKill, StartSec: 100, EndSec: 100},
		{Type: TypeUltraKill, StartSec: 600, EndSec: 600},
	}
	clips := BuildClips(events, 30, 0)
	if len(clips) != 3 {
		t.Fatalf("期望 3 段，实际 %d", len(clips))
	}
	if clips[0].ID != "clip-1" || clips[1].ID != "clip-2" || clips[2].ID != "clip-3" {
		t.Fatalf("id 应按时间序编号：%v", []string{clips[0].ID, clips[1].ID, clips[2].ID})
	}
	if clips[0].Type != TypeTripleKill || clips[1].Type != TypeAegisSnatch || clips[2].Type != TypeUltraKill {
		t.Fatalf("顺序不符: %+v", clips)
	}
	if clips[1].Score != 60 {
		t.Fatalf("aegis_snatch 分值应为 60，实际 %d", clips[1].Score)
	}
}

func TestBuildClipsEmpty(t *testing.T) {
	if clips := BuildClips(nil, 30, 0); len(clips) != 0 {
		t.Fatalf("无事件不应产出 clip，实际 %+v", clips)
	}
}

func TestPlayerSlotRoundTrip(t *testing.T) {
	for idx := 0; idx < 10; idx++ {
		slot := playerSlot(idx)
		if got := PlayerSlotToIndex(slot); got != idx {
			t.Fatalf("索引 %d -> slot %d -> %d", idx, slot, got)
		}
	}
	if playerSlot(5) != 128 || playerSlot(9) != 132 {
		t.Fatalf("夜魇槽位应从 128 起：%d %d", playerSlot(5), playerSlot(9))
	}
}

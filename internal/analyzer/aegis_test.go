package analyzer

import "testing"

func TestTeamOfIndex(t *testing.T) {
	cases := map[int]int{-1: 0, 0: 2, 4: 2, 5: 3, 9: 3, 10: 0, 132: 0}
	for idx, want := range cases {
		if got := TeamOfIndex(idx); got != want {
			t.Fatalf("TeamOfIndex(%d) = %d, 期望 %d", idx, got, want)
		}
	}
}

func TestAegisSnatchEvents(t *testing.T) {
	// 真实回放实测语义：ROSHAN_KILL.P1 = 击杀方阵营(2/3)，AEGIS.P1 = 拾盾者 PR 索引(0..9)。
	cases := []struct {
		name     string
		roshans  []AegisPoint
		aegises  []AegisPoint
		target   int
		team     int
		want     int
		wantSecs []float64
	}{
		{
			name:     "敌方打盾后目标玩家抢到盾",
			roshans:  []AegisPoint{{Sec: 2224.27, P1: 2}},
			aegises:  []AegisPoint{{Sec: 2224.50, P1: 5}},
			target:   5,
			team:     3,
			want:     1,
			wantSecs: []float64{2224.50},
		},
		{
			name:    "己方打盾自己拿盾不算抢盾",
			roshans: []AegisPoint{{Sec: 1895.63, P1: 2}},
			aegises: []AegisPoint{{Sec: 1895.77, P1: 0}},
			target:  0,
			team:    2,
			want:    0,
		},
		{
			name:    "敌方打盾但盾被队友拿走",
			roshans: []AegisPoint{{Sec: 1895.63, P1: 3}},
			aegises: []AegisPoint{{Sec: 1895.77, P1: 1}},
			target:  0,
			team:    2,
			want:    0,
		},
		{
			name:    "拾盾超出 20 秒窗口",
			roshans: []AegisPoint{{Sec: 100, P1: 3}},
			aegises: []AegisPoint{{Sec: 121, P1: 0}},
			target:  0,
			team:    2,
			want:    0,
		},
		{
			name:    "拾盾早于 Roshan 死亡不计",
			roshans: []AegisPoint{{Sec: 100, P1: 3}},
			aegises: []AegisPoint{{Sec: 99, P1: 0}},
			target:  0,
			team:    2,
			want:    0,
		},
		{
			name:    "Roshan 击杀方阵营未知（如被小兵收掉）不判定，避免误报",
			roshans: []AegisPoint{{Sec: 100, P1: -1}},
			aegises: []AegisPoint{{Sec: 101, P1: 0}},
			target:  0,
			team:    2,
			want:    0,
		},
		{
			name:     "同一局多次抢盾",
			roshans:  []AegisPoint{{Sec: 100, P1: 3}, {Sec: 900, P1: 3}},
			aegises:  []AegisPoint{{Sec: 100.4, P1: 2}, {Sec: 901, P1: 2}},
			target:   2,
			team:     2,
			want:     2,
			wantSecs: []float64{100.4, 901},
		},
	}

	for _, c := range cases {
		got := AegisSnatchEvents(c.roshans, c.aegises, c.target, c.team, 20.0)
		if len(got) != c.want {
			t.Fatalf("%s: 事件数 %d，期望 %d (%v)", c.name, len(got), c.want, got)
		}
		for i, sec := range c.wantSecs {
			if got[i].Type != TypeAegisSnatch {
				t.Fatalf("%s: 类型应为 aegis_snatch，实际 %s", c.name, got[i].Type)
			}
			// 抢盾事件是单点区间 [拾盾时刻, 拾盾时刻]。
			if !almost(got[i].StartSec, sec) || !almost(got[i].EndSec, sec) {
				t.Fatalf("%s: 第 %d 个区间 [%.2f,%.2f]，期望单点 %.2f", c.name, i, got[i].StartSec, got[i].EndSec, sec)
			}
		}
	}
}

// 抢盾片段在合成器中优先于重叠的三杀。
func TestAegisClipPriorityOverTriple(t *testing.T) {
	moments := []Moment{
		{Type: TypeTripleKill, StartSec: 1000, EndSec: 1000},
		{Type: TypeAegisSnatch, StartSec: 1004, EndSec: 1004},
	}
	synth := NewClipSynthesizer(DefaultSynthesizerConfig(), nil)
	clips := synth.Synthesize(moments, &MatchTimeline{TickRate: 30, DurationSec: 2000})
	if len(clips) != 1 {
		t.Fatalf("重叠事件应合并成 1 段，实际 %d", len(clips))
	}
	c := clips[0]
	if c.Type != TypeAegisSnatch || c.Label != LabelAegisSnatch {
		t.Fatalf("合并后应取 aegis_snatch，实际 %s/%s", c.Type, c.Label)
	}
	// triple_kill (pre=10,post=5 -> [990,1005]) 与 aegis_snatch (pre=8,post=8 -> [996,1012]) 合并为 [990,1012]。
	if !almost(c.StartSec, 990) || !almost(c.EndSec, 1012) {
		t.Fatalf("时间窗应为 [990,1012]，实际 [%.2f,%.2f]", c.StartSec, c.EndSec)
	}
	if c.Score != 65 {
		t.Fatalf("抢盾融合三杀分值应为 65 (60+5协同)，实际 %d", c.Score)
	}
}

package jobs

import (
	"errors"
	"os"
	"testing"

	"github.com/j9kkk/dotamoment/internal/analyzer"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("打开 store 失败: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestStoreCreateAndGet(t *testing.T) {
	s := newTestStore(t)
	job, err := s.Create("job1", 8000000000, 123456789, "")
	if err != nil {
		t.Fatalf("创建任务失败: %v", err)
	}
	if job.ID != "job1" || job.Status != StatusAnalyzing || job.MatchID != 8000000000 || job.Steam32ID != 123456789 {
		t.Fatalf("任务字段不符: %+v", job)
	}
	if job.VideoURL != "" {
		t.Fatalf("未完成的任务不应有 video_url: %s", job.VideoURL)
	}

	got, err := s.Get("job1")
	if err != nil {
		t.Fatalf("读取任务失败: %v", err)
	}
	if got.Status != StatusAnalyzing {
		t.Fatalf("状态应保持 analyzing: %s", got.Status)
	}

	if _, err := s.Get("nope"); err != ErrNotFound {
		t.Fatalf("不存在的任务应返回 ErrNotFound，实际 %v", err)
	}
}

func TestStoreListOrderAndLimit(t *testing.T) {
	s := newTestStore(t)
	for _, id := range []string{"a", "b", "c"} {
		if _, err := s.Create(id, 1, 2, ""); err != nil {
			t.Fatalf("创建 %s 失败: %v", id, err)
		}
	}
	list, err := s.List(2)
	if err != nil {
		t.Fatalf("列表失败: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("limit 应生效，实际 %d 条", len(list))
	}
}

func TestStoreAnalyzeFailure(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.Create("j", 1, 2, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.SetStage("j", "fetching_replay", 30); err != nil {
		t.Fatal(err)
	}
	if err := s.SetError("j", "拉取回放失败: HTTP 404"); err != nil {
		t.Fatal(err)
	}
	job, _ := s.Get("j")
	if job.Status != StatusFailed || job.Error == "" {
		t.Fatalf("失败任务应带 error: %+v", job)
	}
}

func TestStoreReadyThenClaimOnlyOnce(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.Create("j", 9117197032, 170896543, ""); err != nil {
		t.Fatal(err)
	}
	h := &analyzer.Highlights{
		MatchID: 9117197032, Steam32ID: 170896543, PlayerSlot: 0,
		HeroName: "npc_dota_hero_monkey_king", TickRate: 30,
		Clips: []analyzer.Clip{{ID: "clip-1", Type: analyzer.TypeTripleKill, Label: analyzer.LabelTripleKill,
			StartTick: 1, EndTick: 2, StartSec: 1, EndSec: 2, Score: 50}},
	}
	if err := s.SetReadyToRender("j", h, s.DemPath(9117197032)); err != nil {
		t.Fatal(err)
	}

	job, err := s.Get("j")
	if err != nil {
		t.Fatal(err)
	}
	if job.Status != StatusReadyToRender || job.Highlights == nil || len(job.Highlights.Clips) != 1 {
		t.Fatalf("高光未正确持久化: %+v", job)
	}
	if job.ReplayPath != s.DemPath(9117197032) {
		t.Fatalf("回放路径未持久化: %s", job.ReplayPath)
	}

	claimed, err := s.ClaimNext()
	if err != nil {
		t.Fatalf("领取失败: %v", err)
	}
	if claimed == nil || claimed.ID != "j" || claimed.Status != StatusRendering {
		t.Fatalf("领取结果不符: %+v", claimed)
	}

	// 同一个任务不能被领取两次。
	if again, err := s.ClaimNext(); err != nil || again != nil {
		t.Fatalf("任务应只能被领取一次: %+v %v", again, err)
	}
}

func TestStoreClaimEmpty(t *testing.T) {
	s := newTestStore(t)
	job, err := s.ClaimNext()
	if err != nil {
		t.Fatalf("空队列领取不应报错: %v", err)
	}
	if job != nil {
		t.Fatalf("空队列应返回 nil，实际 %+v", job)
	}
}

// seedRendering 把一个任务推进到 rendering（ready_to_render 后由 worker 领取）。
func seedRendering(t *testing.T, s *Store, id string) {
	t.Helper()
	h := &analyzer.Highlights{
		MatchID: 1, Steam32ID: 2, PlayerSlot: 0,
		HeroName: "npc_dota_hero_monkey_king", TickRate: 30,
		Clips: []analyzer.Clip{{ID: "clip-1", Type: analyzer.TypeTripleKill, Label: analyzer.LabelTripleKill,
			StartTick: 1, EndTick: 2, StartSec: 1, EndSec: 2, Score: 50}},
	}
	if _, err := s.Create(id, 1, 2, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.SetReadyToRender(id, h, s.DemPath(1)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClaimNext(); err != nil {
		t.Fatal(err)
	}
}

func TestStoreFinishDone(t *testing.T) {
	s := newTestStore(t)
	seedRendering(t, s, "j")
	if err := s.UpdateWorker("j", "encoding", 42); err != nil {
		t.Fatalf("rendering 任务应接受心跳: %v", err)
	}
	if err := s.Finish("j", StatusDone, "", s.VideoPath("j")); err != nil {
		t.Fatalf("rendering 任务应能落定 done: %v", err)
	}
	job, _ := s.Get("j")
	if job.Status != StatusDone || job.Progress != 100 {
		t.Fatalf("完成后状态不符: %+v", job)
	}
	if job.VideoURL != "/api/jobs/j/video" {
		t.Fatalf("完成任务的 video_url 不符: %q", job.VideoURL)
	}
	// 重复上报不能改写已落定的终态。
	if err := s.Finish("j", StatusFailed, "迟到的失败", ""); !errors.Is(err, ErrNotRendering) {
		t.Fatalf("重复 Finish 应返回 ErrNotRendering，实际 %v", err)
	}
	job, _ = s.Get("j")
	if job.Status != StatusDone || job.Error != "" {
		t.Fatalf("终态被重复上报覆盖: %+v", job)
	}
}

// 未领取（ready_to_render）的任务不接受心跳，也不能被直接 Finish。
func TestStoreHeartbeatAndFinishRequireRendering(t *testing.T) {
	s := newTestStore(t)
	h := &analyzer.Highlights{MatchID: 1, Steam32ID: 2, Clips: []analyzer.Clip{{ID: "clip-1"}}}
	if _, err := s.Create("r", 1, 2, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.SetReadyToRender("r", h, s.DemPath(1)); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateWorker("r", "rendering", 10); !errors.Is(err, ErrNotRendering) {
		t.Fatalf("未领取任务的心跳应被拒绝，实际 %v", err)
	}
	if err := s.Finish("r", StatusDone, "", s.VideoPath("r")); !errors.Is(err, ErrNotRendering) {
		t.Fatalf("未领取任务的 Finish 应被拒绝，实际 %v", err)
	}
	job, _ := s.Get("r")
	if job.Status != StatusReadyToRender {
		t.Fatalf("状态被误改: %+v", job)
	}
}

// 心跳打错 job_id 必须返回 ErrNotFound，而不是静默成功。
func TestStoreHeartbeatUnknownJob(t *testing.T) {
	s := newTestStore(t)
	if err := s.UpdateWorker("ghost", "rendering", 5); !errors.Is(err, ErrNotFound) {
		t.Fatalf("未知任务心跳应返回 ErrNotFound，实际 %v", err)
	}
	if err := s.Finish("ghost", StatusDone, "", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("未知任务 Finish 应返回 ErrNotFound，实际 %v", err)
	}
}

// 重启恢复：rendering → ready_to_render（可被 Worker 续跑），analyzing → failed（带明确原因）。
func TestStoreRecoverInFlight(t *testing.T) {
	s := newTestStore(t)

	// 遗留 analyzing 任务。
	if _, err := s.Create("an", 11, 22, ""); err != nil {
		t.Fatal(err)
	}
	// 遗留 rendering 任务。
	seedRendering(t, s, "rd")
	if err := s.UpdateWorker("rd", "encoding", 37); err != nil {
		t.Fatal(err)
	}
	// ready_to_render 任务应保持原样等待领取。
	if _, err := s.Create("rdy", 33, 44, ""); err != nil {
		t.Fatal(err)
	}
	h := &analyzer.Highlights{MatchID: 33, Steam32ID: 44, Clips: []analyzer.Clip{{ID: "clip-1"}}}
	if err := s.SetReadyToRender("rdy", h, s.DemPath(33)); err != nil {
		t.Fatal(err)
	}

	requeued, failed, err := s.RecoverInFlight()
	if err != nil {
		t.Fatalf("RecoverInFlight 失败: %v", err)
	}
	if requeued != 1 || failed != 1 {
		t.Fatalf("恢复计数不符: requeued=%d failed=%d，期望 1/1", requeued, failed)
	}

	an, _ := s.Get("an")
	if an.Status != StatusFailed || an.Error != "控制面重启，分析中断，请重试" {
		t.Fatalf("analyzing 任务应被标记 failed 并带原因: %+v", an)
	}

	rd, _ := s.Get("rd")
	if rd.Status != StatusReadyToRender || rd.Stage != "requeued_after_restart" || rd.Progress != 0 {
		t.Fatalf("rendering 任务应被重置为 ready_to_render: %+v", rd)
	}
	if rd.Highlights == nil || len(rd.Highlights.Clips) != 1 {
		t.Fatalf("重置后应保留高光数据: %+v", rd.Highlights)
	}

	// 幂等：没有在途任务时再调一次不应有任何变化。
	if r2, f2, err := s.RecoverInFlight(); err != nil || r2 != 0 || f2 != 0 {
		t.Fatalf("第二次恢复应为 0/0，实际 %d/%d err=%v", r2, f2, err)
	}

	// 重新排队后 Worker 应能再次领取。
	claimed, err := s.ClaimNext()
	if err != nil {
		t.Fatal(err)
	}
	if claimed == nil || claimed.ID != "rd" {
		t.Fatalf("重置后的任务应可被重新领取，实际 %+v", claimed)
	}

	rdy, _ := s.Get("rdy")
	if rdy.Status != StatusReadyToRender || rdy.Stage != "highlights_ready" {
		t.Fatalf("ready_to_render 任务不应被恢复逻辑改动: %+v", rdy)
	}
}

// FindReusable 只复用同 (match_id, steam32_id) 且非 failed 的最新任务。
func TestStoreFindReusable(t *testing.T) {
	s := newTestStore(t)

	if j, err := s.FindReusable(1, 2, ""); err != nil || j != nil {
		t.Fatalf("空库应返回 nil, nil，实际 %+v %v", j, err)
	}
	if _, err := s.Create("old", 100, 200, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create("new", 100, 200, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create("other", 100, 999, ""); err != nil {
		t.Fatal(err)
	}

	got, err := s.FindReusable(100, 200, "")
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || got.ID != "new" {
		t.Fatalf("应复用最新的同 (match,steam) 任务，实际 %+v", got)
	}

	// 最新任务失败后回落到更早的非 failed 任务。
	if err := s.SetError("new", "boom"); err != nil {
		t.Fatal(err)
	}
	got, err = s.FindReusable(100, 200, "")
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || got.ID != "old" {
		t.Fatalf("最新任务失败后应回落到更早的非 failed 任务，实际 %+v", got)
	}

	// 全部失败时没有可复用任务。
	if err := s.SetError("old", "boom"); err != nil {
		t.Fatal(err)
	}
	if got, err := s.FindReusable(100, 200, ""); err != nil || got != nil {
		t.Fatalf("全部 failed 时不应复用，实际 %+v %v", got, err)
	}
}

// Delete：done/ready_to_render 可删并清理成片；analyzing/rendering 拒绝；不存在报 ErrNotFound。
func TestStoreDelete(t *testing.T) {
	s := newTestStore(t)

	if err := s.Delete("ghost"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("删除不存在任务应返回 ErrNotFound，实际 %v", err)
	}

	// analyzing 不可删。
	if _, err := s.Create("an", 1, 2, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete("an"); !errors.Is(err, ErrJobActive) {
		t.Fatalf("analyzing 任务应拒绝删除，实际 %v", err)
	}
	if _, err := s.Get("an"); err != nil {
		t.Fatalf("被拒绝删除的任务应仍在: %v", err)
	}

	// rendering 不可删。
	seedRendering(t, s, "rd")
	if err := s.Delete("rd"); !errors.Is(err, ErrJobActive) {
		t.Fatalf("rendering 任务应拒绝删除，实际 %v", err)
	}

	// ready_to_render 可删。
	if _, err := s.Create("rdy", 5, 6, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.SetReadyToRender("rdy", &analyzer.Highlights{MatchID: 5}, s.DemPath(5)); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete("rdy"); err != nil {
		t.Fatalf("ready_to_render 任务应可删除: %v", err)
	}
	if _, err := s.Get("rdy"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("删除后记录应消失，实际 %v", err)
	}

	// done 任务删除时同时清理成片文件。
	if _, err := s.Create("dn", 7, 8, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.SetReadyToRender("dn", &analyzer.Highlights{MatchID: 7}, s.DemPath(7)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	video := s.VideoPath("dn")
	if err := os.WriteFile(video, []byte("mp4"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := s.Finish("dn", StatusDone, "", video); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete("dn"); err != nil {
		t.Fatalf("done 任务应可删除: %v", err)
	}
	if _, err := os.Stat(video); !os.IsNotExist(err) {
		t.Fatalf("删除任务后成片文件应被清理: %v", err)
	}
}

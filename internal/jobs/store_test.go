package jobs

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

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

// 旧版 jobs.db（无 template_id/priority/options_json 列）打开时必须无损自动迁移。
func TestStoreLegacyDBMigration(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "jobs.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	legacySchema := `
CREATE TABLE jobs (
	id TEXT PRIMARY KEY,
	match_id INTEGER NOT NULL,
	steam32_id INTEGER NOT NULL,
	status TEXT NOT NULL,
	stage TEXT NOT NULL DEFAULT '',
	progress INTEGER NOT NULL DEFAULT 0,
	error TEXT NOT NULL DEFAULT '',
	highlights TEXT NOT NULL DEFAULT '',
	replay_path TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
INSERT INTO jobs (id, match_id, steam32_id, status, stage, progress, created_at, updated_at)
VALUES ('legacy1', 8888, 12345, 'done', 'rendered', 100, 1700000000, 1700000100);
`
	if _, err := db.Exec(legacySchema); err != nil {
		db.Close()
		t.Fatalf("造旧表失败: %v", err)
	}
	db.Close()

	s, err := Open(dir)
	if err != nil {
		t.Fatalf("迁移旧库失败: %v", err)
	}
	defer s.Close()

	old, err := s.Get("legacy1")
	if err != nil {
		t.Fatalf("迁移后读取旧任务失败: %v", err)
	}
	if old.TemplateID != DefaultTemplateID || old.Priority != 0 || old.RenderOptions == nil || old.RenderOptions.Quality != QualitySocial {
		t.Fatalf("旧任务默认值不符: %+v opt=%+v", old, old.RenderOptions)
	}

	// 旧记录应可与默认渲染选项命中复用，而不被不同选项误命中。
	reused, err := s.FindReusableWithOptions(8888, 12345, DefaultTemplateID, &RenderOptions{Quality: QualitySocial})
	if err != nil || reused == nil || reused.ID != "legacy1" {
		t.Fatalf("旧记录应命中默认选项复用: %+v err=%v", reused, err)
	}
	notReused, err := s.FindReusableWithOptions(8888, 12345, DefaultTemplateID, &RenderOptions{Quality: QualityHigh})
	if err != nil || notReused != nil {
		t.Fatalf("不同画质不应误命中旧记录: %+v err=%v", notReused, err)
	}
}

// 优先级队列：ClaimNext 与 QueuePosition 均按 priority DESC, created_at ASC, rowid ASC 排序。
func TestStorePriorityClaimAndQueuePosition(t *testing.T) {
	s := newTestStore(t)

	for _, item := range []struct {
		id       string
		priority int
	}{
		{"low1", 0},
		{"low2", 0},
		{"high1", 10},
		{"mid1", 5},
	} {
		if _, err := s.CreateWithOptions(item.id, 100, 200, "", item.priority, nil); err != nil {
			t.Fatal(err)
		}
		if err := s.SetReadyToRender(item.id, &analyzer.Highlights{MatchID: 100}, s.DemPath(100)); err != nil {
			t.Fatal(err)
		}
	}

	// 预期队列顺序：high1(0), mid1(1), low1(2), low2(3)
	wantPos := map[string]int{"high1": 0, "mid1": 1, "low1": 2, "low2": 3}
	for id, want := range wantPos {
		j, err := s.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		if j.QueuePosition != want {
			t.Fatalf("Get(%s).QueuePosition = %d，期望 %d", id, j.QueuePosition, want)
		}
	}

	// List 也应填充同样的 QueuePosition。
	list, err := s.List(10)
	if err != nil {
		t.Fatal(err)
	}
	for _, j := range list {
		if want, ok := wantPos[j.ID]; ok && j.QueuePosition != want {
			t.Fatalf("List 中 %s.QueuePosition = %d，期望 %d", j.ID, j.QueuePosition, want)
		}
	}

	// 领取顺序应严格按 high1 -> mid1 -> low1 -> low2。
	for _, wantID := range []string{"high1", "mid1", "low1", "low2"} {
		claimed, err := s.ClaimNext()
		if err != nil {
			t.Fatal(err)
		}
		if claimed == nil || claimed.ID != wantID {
			t.Fatalf("ClaimNext 应先领取 %s，实际 %+v", wantID, claimed)
		}
		// 已进入 rendering 的任务 queue_position 为 0。
		cur, err := s.Get(wantID)
		if err != nil {
			t.Fatal(err)
		}
		if cur.QueuePosition != 0 {
			t.Fatalf("rendering 任务 queue_position 应为 0，实际 %d", cur.QueuePosition)
		}
	}
}

// 渲染选项持久化与去重隔离：quality/bgm/watermark/custom_tag/custom_clips 任一不同都不应误复用。
func TestStoreRenderOptionsPersistenceAndDedupe(t *testing.T) {
	s := newTestStore(t)
	wmTrue := true
	wmFalse := false

	optsA := &RenderOptions{
		Quality:   QualityHigh,
		BGM:       "epic",
		Watermark: &wmTrue,
		CustomTag: "  斗鱼888  ",
		CustomClips: []CustomClipReq{
			{StartSec: 600, EndSec: 630, Label: " 极限反杀 "},
		},
	}
	job, err := s.CreateWithOptions("optA", 500, 600, "vertical-hype-9x16", 3, optsA)
	if err != nil {
		t.Fatal(err)
	}
	if job.Priority != 3 || job.RenderOptions == nil {
		t.Fatalf("优先级/选项未持久化: %+v", job)
	}
	if job.RenderOptions.Quality != QualityHigh || job.RenderOptions.BGM != "epic" ||
		job.RenderOptions.Watermark == nil || !*job.RenderOptions.Watermark ||
		job.RenderOptions.CustomTag != "斗鱼888" || len(job.RenderOptions.CustomClips) != 1 ||
		job.RenderOptions.CustomClips[0].Label != "极限反杀" {
		t.Fatalf("选项回读不符: %+v", job.RenderOptions)
	}

	// 相同选项（含首尾空白规范化后一致）应命中复用。
	if hit, err := s.FindReusableWithOptions(500, 600, "vertical-hype-9x16", &RenderOptions{
		Quality:     QualityHigh,
		BGM:         "epic",
		Watermark:   &wmTrue,
		CustomTag:   "斗鱼888",
		CustomClips: []CustomClipReq{{StartSec: 600, EndSec: 630, Label: "极限反杀"}},
	}); err != nil || hit == nil || hit.ID != "optA" {
		t.Fatalf("相同选项应命中复用: %+v err=%v", hit, err)
	}

	// 任一选项变化均不应命中复用。
	variants := []*RenderOptions{
		{Quality: QualitySocial, BGM: "epic", Watermark: &wmTrue, CustomTag: "斗鱼888", CustomClips: optsA.CustomClips},
		{Quality: QualityHigh, BGM: "none", Watermark: &wmTrue, CustomTag: "斗鱼888", CustomClips: optsA.CustomClips},
		{Quality: QualityHigh, BGM: "epic", Watermark: &wmFalse, CustomTag: "斗鱼888", CustomClips: optsA.CustomClips},
		{Quality: QualityHigh, BGM: "epic", Watermark: nil, CustomTag: "斗鱼888", CustomClips: optsA.CustomClips},
		{Quality: QualityHigh, BGM: "epic", Watermark: &wmTrue, CustomTag: "虎牙999", CustomClips: optsA.CustomClips},
		{Quality: QualityHigh, BGM: "epic", Watermark: &wmTrue, CustomTag: "斗鱼888", CustomClips: nil},
	}
	for i, v := range variants {
		if hit, err := s.FindReusableWithOptions(500, 600, "vertical-hype-9x16", v); err != nil || hit != nil {
			t.Fatalf("变体 %d 不应误复用 optA: %+v err=%v", i, hit, err)
		}
	}
}

func TestStoreActiveResources(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.Create("an", 10, 1, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create("done1", 20, 2, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.SetReadyToRender("done1", &analyzer.Highlights{MatchID: 20}, s.DemPath(20)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	if err := s.Finish("done1", StatusDone, "", s.VideoPath("done1")); err != nil {
		t.Fatal(err)
	}

	res, err := s.ActiveResources()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := res.JobIDs["an"]; !ok {
		t.Fatal("analyzing 任务应在活跃集合中")
	}
	if _, ok := res.MatchIDs[10]; !ok {
		t.Fatal("analyzing 比赛应在活跃集合中")
	}
	if _, ok := res.ClipDirs["10_1"]; !ok {
		t.Fatal("analyzing 母带目录应在活跃集合中")
	}
	if _, ok := res.JobIDs["done1"]; ok {
		t.Fatal("done 任务不应在活跃集合中")
	}
}

func TestStorePhase1MigrationStrictWorkerAndStats(t *testing.T) {
	// 1) 验证旧表 5 列增量迁移幂等
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "jobs.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	legacy := `
CREATE TABLE jobs (
	id TEXT PRIMARY KEY,
	match_id INTEGER NOT NULL,
	steam32_id INTEGER NOT NULL,
	status TEXT NOT NULL,
	stage TEXT NOT NULL DEFAULT '',
	progress INTEGER NOT NULL DEFAULT 0,
	error TEXT NOT NULL DEFAULT '',
	highlights TEXT NOT NULL DEFAULT '',
	replay_path TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);`
	if _, err := db.Exec(legacy); err != nil {
		db.Close()
		t.Fatal(err)
	}
	db.Close()

	s, err := Open(dir)
	if err != nil {
		t.Fatalf("首次迁移失败: %v", err)
	}
	s.Close()
	// 第二次打开验证幂等
	s, err = Open(dir)
	if err != nil {
		t.Fatalf("重复打开迁移应幂等: %v", err)
	}
	defer s.Close()

	for _, col := range []string{"retry_count", "worker_id", "client_ip", "video_key", "poster_key"} {
		ok, err := s.hasColumn("jobs", col)
		if err != nil || !ok {
			t.Fatalf("迁移后缺少列 jobs.%s (ok=%v err=%v)", col, ok, err)
		}
	}

	// 2) ClientIP 持久化、CountInFlightByIP 与 QueueStats
	if _, err := s.CreateWithOptionsAndIP("ip1", 101, 1, "", 0, nil, "10.0.0.1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateWithOptionsAndIP("ip2", 102, 1, "", 0, nil, "10.0.0.1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateWithOptionsAndIP("ip3", 103, 2, "", 0, nil, "10.0.0.2"); err != nil {
		t.Fatal(err)
	}

	cnt1, err := s.CountInFlightByIP("10.0.0.1")
	if err != nil || cnt1 != 2 {
		t.Fatalf("10.0.0.1 在途数应为 2，实际 %d err=%v", cnt1, err)
	}
	qd, inf, err := s.QueueStats()
	if err != nil || qd != 3 || inf != 3 {
		t.Fatalf("QueueStats 应为 (3,3)，实际 (%d,%d) err=%v", qd, inf, err)
	}

	// 3) 分析阶段守卫：进入 ready_to_render 后，SetStage/SetError/SetReadyToRender 均返回 ErrNotAnalyzing
	h := &analyzer.Highlights{MatchID: 101, Steam32ID: 1, Clips: []analyzer.Clip{{ID: "c1"}}}
	if err := s.SetReadyToRender("ip1", h, s.DemPath(101)); err != nil {
		t.Fatal(err)
	}
	if err := s.SetStage("ip1", "late", 90); !errors.Is(err, ErrNotAnalyzing) {
		t.Fatalf("非 analyzing 任务 SetStage 应返回 ErrNotAnalyzing，实际 %v", err)
	}
	if err := s.SetError("ip1", "late fail"); !errors.Is(err, ErrNotAnalyzing) {
		t.Fatalf("非 analyzing 任务 SetError 应返回 ErrNotAnalyzing，实际 %v", err)
	}
	if err := s.SetReadyToRender("ip1", h, s.DemPath(101)); !errors.Is(err, ErrNotAnalyzing) {
		t.Fatalf("非 analyzing 任务 SetReadyToRender 应返回 ErrNotAnalyzing，实际 %v", err)
	}

	// 4) 具名 Worker 严格租约归属：拒绝错名与无头请求
	claimed, err := s.ClaimNextWithWorkerID("gpu-a")
	if err != nil || claimed == nil || claimed.ID != "ip1" || claimed.WorkerID != "gpu-a" {
		t.Fatalf("ClaimNextWithWorkerID 失败: %+v err=%v", claimed, err)
	}
	// ip1 进入 rendering 后，queue_depth=2，inflight_jobs=3
	qd, inf, err = s.QueueStats()
	if err != nil || qd != 2 || inf != 3 {
		t.Fatalf("领取后 QueueStats 应为 (2,3)，实际 (%d,%d) err=%v", qd, inf, err)
	}

	for _, badWorker := range []string{"gpu-b", ""} {
		if err := s.UpdateWorkerWithID("ip1", badWorker, "encoding", 50); !errors.Is(err, ErrWorkerMismatch) {
			t.Fatalf("worker=%q 心跳应返回 ErrWorkerMismatch，实际 %v", badWorker, err)
		}
		if err := s.FinishWithMedia("ip1", badWorker, StatusDone, "", "outputs/ip1.mp4", ""); !errors.Is(err, ErrWorkerMismatch) {
			t.Fatalf("worker=%q FinishWithMedia 应返回 ErrWorkerMismatch，实际 %v", badWorker, err)
		}
	}

	// 正确 Worker 更新与带 poster_key 完成（不写本地文件验证零 os.Stat 填充 poster_url）
	if err := s.UpdateWorkerWithID("ip1", "gpu-a", "encoding", 75); err != nil {
		t.Fatalf("归属 Worker 心跳失败: %v", err)
	}
	if err := s.FinishWithMedia("ip1", "gpu-a", StatusDone, "", "outputs/ip1-r0.mp4", "outputs/ip1-r0.jpg"); err != nil {
		t.Fatalf("归属 Worker FinishWithMedia 失败: %v", err)
	}
	got, err := s.Get("ip1")
	if err != nil {
		t.Fatal(err)
	}
	if got.VideoKey != "outputs/ip1-r0.mp4" || got.PosterKey != "outputs/ip1-r0.jpg" {
		t.Fatalf("媒体 key 未持久化: %+v", got)
	}
	if got.PosterURL != "/api/jobs/ip1/poster" {
		t.Fatalf("Get 应根据 poster_key 填充 poster_url，实际 %q", got.PosterURL)
	}
	// ip1 完成后 10.0.0.1 在途数降为 1
	cnt1, err = s.CountInFlightByIP("10.0.0.1")
	if err != nil || cnt1 != 1 {
		t.Fatalf("完成后 10.0.0.1 在途数应为 1，实际 %d err=%v", cnt1, err)
	}

	// DeleteReturningMedia 应同时清理本地 mp4 + jpg 并返回持久化的媒体 key
	if err := os.WriteFile(s.VideoPath("ip1"), []byte("mp4"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.PosterPath("ip1"), []byte("jpg"), 0o644); err != nil {
		t.Fatal(err)
	}
	vk, pk, err := s.DeleteReturningMedia("ip1")
	if err != nil {
		t.Fatalf("DeleteReturningMedia 失败: %v", err)
	}
	if vk != "outputs/ip1-r0.mp4" || pk != "outputs/ip1-r0.jpg" {
		t.Fatalf("返回的媒体 key 不符: vk=%q pk=%q", vk, pk)
	}
	if _, err := os.Stat(s.PosterPath("ip1")); !os.IsNotExist(err) {
		t.Fatalf("删除任务后本地封面文件应被清理: err=%v", err)
	}
}

func TestStorePhase2MigrationAndDB(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "jobs.db")

	// 构造不含 Phase 2 4 列的旧库，验证幂等增量迁移与索引创建。
	legacyDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = legacyDB.Exec(`CREATE TABLE jobs (
		id TEXT PRIMARY KEY,
		match_id INTEGER NOT NULL,
		steam32_id INTEGER NOT NULL,
		status TEXT NOT NULL,
		stage TEXT NOT NULL DEFAULT '',
		progress INTEGER NOT NULL DEFAULT 0,
		error TEXT NOT NULL DEFAULT '',
		highlights TEXT NOT NULL DEFAULT '',
		replay_path TEXT NOT NULL DEFAULT '',
		created_at INTEGER NOT NULL,
		updated_at INTEGER NOT NULL
	)`)
	if err != nil {
		legacyDB.Close()
		t.Fatal(err)
	}
	_, err = legacyDB.Exec(`INSERT INTO jobs (id, match_id, steam32_id, status, created_at, updated_at) VALUES ('old1', 100, 200, 'done', 1000, 1000)`)
	legacyDB.Close()
	if err != nil {
		t.Fatal(err)
	}

	s, err := Open(dir)
	if err != nil {
		t.Fatalf("迁移旧库失败: %v", err)
	}
	defer s.Close()

	if s.DB() == nil {
		t.Fatal("DB() 不应为 nil")
	}
	for _, col := range []string{"user_id", "cost_credits", "billing_state", "share_token"} {
		has, err := s.hasColumn("jobs", col)
		if err != nil || !has {
			t.Fatalf("缺少 Phase 2 迁移列 jobs.%s: has=%v err=%v", col, has, err)
		}
	}
	for _, idx := range []string{"idx_jobs_user_created", "idx_jobs_share_token", "idx_jobs_billing_frozen"} {
		var name string
		if err := s.DB().QueryRow(`SELECT name FROM sqlite_master WHERE type='index' AND name=?`, idx).Scan(&name); err != nil {
			t.Fatalf("缺少索引 %s: %v", idx, err)
		}
	}

	oldJob, err := s.Get("old1")
	if err != nil {
		t.Fatalf("读取旧库记录失败: %v", err)
	}
	if oldJob.UserID != "" || oldJob.CostCredits != 0 || oldJob.BillingState != BillingStateNone || oldJob.ShareToken != "" {
		t.Fatalf("旧库默认值不符: %+v", oldJob)
	}
}

func TestStorePhase2MultiTenantAndAdminHelpers(t *testing.T) {
	s := newTestStore(t)

	// 1. CreateWithBillingTx 原子回滚：beforeInsert 返回错误时 jobs 表不落库
	boom := errors.New("insufficient credits")
	if _, err := s.CreateWithBillingTx(CreateParams{
		ID: "rollback1", MatchID: 1, Steam32ID: 2, UserID: "u_a", BillingState: BillingStateFrozen, CostCredits: 10,
	}, func(tx *sql.Tx) error { return boom }); !errors.Is(err, boom) {
		t.Fatalf("期望返回 boom，实际 %v", err)
	}
	if _, err := s.Get("rollback1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("事务回滚后任务不应存在，实际 %v", err)
	}

	// 2. 多用户去重、按用户列表、访客迁移
	wmTrue := true
	opts := &RenderOptions{Quality: QualitySocial, Watermark: &wmTrue}
	jA, err := s.CreateWithBillingTx(CreateParams{
		ID: "ja1", MatchID: 9001, Steam32ID: 1001, TemplateID: DefaultTemplateID,
		Priority: 5, Options: opts, UserID: "guest:g1", CostCredits: 0,
		BillingState: BillingStateGuestQuota, ShareToken: "tok_a1",
	}, nil)
	if err != nil || jA.ShareToken != "tok_a1" || jA.UserID != "guest:g1" {
		t.Fatalf("创建 guest 任务失败: %+v err=%v", jA, err)
	}
	if _, err := s.CreateWithBillingTx(CreateParams{
		ID: "jb1", MatchID: 9001, Steam32ID: 1001, TemplateID: DefaultTemplateID,
		Priority: 5, Options: opts, UserID: "u_b", CostCredits: 10,
		BillingState: BillingStateFrozen, ShareToken: "tok_b1",
	}, nil); err != nil {
		t.Fatal(err)
	}

	if got, err := s.FindReusableWithOptionsByUser("guest:g1", 9001, 1001, DefaultTemplateID, opts); err != nil || got == nil || got.ID != "ja1" {
		t.Fatalf("guest:g1 去重应命中 ja1，实际 %+v err=%v", got, err)
	}
	if got, err := s.FindReusableWithOptionsByUser("u_c", 9001, 1001, DefaultTemplateID, opts); err != nil || got != nil {
		t.Fatalf("u_c 不应命中其他用户任务，实际 %+v err=%v", got, err)
	}

	migrated, err := s.MigrateGuestJobs(context.Background(), "guest:g1", "u_a")
	if err != nil || migrated != 1 {
		t.Fatalf("MigrateGuestJobs 应迁移 1 条，实际 %d err=%v", migrated, err)
	}
	listA, err := s.ListByUser("u_a", 10)
	if err != nil || len(listA) != 1 || listA[0].ID != "ja1" {
		t.Fatalf("u_a 列表应仅含 ja1: %+v err=%v", listA, err)
	}

	// 3. AdminListJobs & AdminJobStats
	allJobs, total, err := s.AdminListJobs("", "", 10, 0)
	if err != nil || total != 2 || len(allJobs) != 2 {
		t.Fatalf("AdminListJobs 全部应返回 2 条，实际 total=%d len=%d err=%v", total, len(allJobs), err)
	}
	filtered, fTotal, err := s.AdminListJobs(StatusAnalyzing, "u_b", 10, 0)
	if err != nil || fTotal != 1 || len(filtered) != 1 || filtered[0].ID != "jb1" {
		t.Fatalf("AdminListJobs 过滤结果不符: total=%d items=%+v err=%v", fTotal, filtered, err)
	}
	jTotal, jToday, byStatus, err := s.AdminJobStats(time.Now())
	if err != nil || jTotal != 2 || jToday != 2 || byStatus[StatusAnalyzing] != 2 {
		t.Fatalf("AdminJobStats 不符: total=%d today=%d byStatus=%v err=%v", jTotal, jToday, byStatus, err)
	}

	// 4. HasMasterTape
	if s.HasMasterTape(9001, 1001) {
		t.Fatal("无母带目录时 HasMasterTape 应为 false")
	}
	clipDir := filepath.Join(s.ClipsDir(), "9001_1001")
	if err := os.MkdirAll(clipDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(clipDir, "timeline.json"), []byte(`{"clips":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if !s.HasMasterTape(9001, 1001) {
		t.Fatal("存在 timeline.json 时 HasMasterTape 应为 true")
	}
}

func TestStoreLifecycleHooksSingleTxAtomicity(t *testing.T) {
	s := newTestStore(t)

	var doneCalls, failCalls []string
	var injectFailErr error
	s.SetLifecycleHooks(&LifecycleHooks{
		OnJobDoneTx: func(tx *sql.Tx, info JobBillingInfo) (string, error) {
			doneCalls = append(doneCalls, info.JobID)
			if injectFailErr != nil {
				return "", injectFailErr
			}
			return BillingStateSettled, nil
		},
		OnJobFailedTx: func(tx *sql.Tx, info JobBillingInfo) (string, error) {
			failCalls = append(failCalls, info.JobID)
			if injectFailErr != nil {
				return "", injectFailErr
			}
			return BillingStateRefunded, nil
		},
	})

	h := &analyzer.Highlights{MatchID: 1, Steam32ID: 2, Clips: []analyzer.Clip{{ID: "c1"}}}

	// 1. SetError 钩子报错时状态必须回滚保持 analyzing
	if _, err := s.CreateWithBillingTx(CreateParams{
		ID: "hook_err", MatchID: 1, Steam32ID: 2, UserID: "u_1", CostCredits: 10, BillingState: BillingStateFrozen,
	}, nil); err != nil {
		t.Fatal(err)
	}
	injectFailErr = errors.New("hook failed")
	if err := s.SetError("hook_err", "boom"); err == nil {
		t.Fatal("钩子失败时 SetError 应返回错误")
	}
	if j, _ := s.Get("hook_err"); j.Status != StatusAnalyzing || j.BillingState != BillingStateFrozen {
		t.Fatalf("事务回滚失败，任务状态被污染: %+v", j)
	}
	injectFailErr = nil
	if err := s.SetError("hook_err", "boom"); err != nil {
		t.Fatalf("SetError 应成功: %v", err)
	}
	if j, _ := s.Get("hook_err"); j.Status != StatusFailed || j.BillingState != BillingStateRefunded {
		t.Fatalf("SetError 后应为 failed+refunded: %+v", j)
	}

	// 2. FinishWithMedia done 触发 OnJobDoneTx 置 settled
	if _, err := s.CreateWithBillingTx(CreateParams{
		ID: "hook_done", MatchID: 2, Steam32ID: 2, UserID: "u_1", CostCredits: 10, BillingState: BillingStateFrozen,
	}, nil); err != nil {
		t.Fatal(err)
	}
	_ = s.SetReadyToRender("hook_done", h, s.DemPath(2))
	_, _ = s.ClaimNextWithWorkerID("w1")
	if err := s.FinishWithMedia("hook_done", "w1", StatusDone, "", "outputs/hook_done.mp4", ""); err != nil {
		t.Fatal(err)
	}
	if j, _ := s.Get("hook_done"); j.BillingState != BillingStateSettled {
		t.Fatalf("FinishWithMedia done 后应为 settled: %+v", j)
	}
	if len(doneCalls) != 1 || doneCalls[0] != "hook_done" {
		t.Fatalf("OnJobDoneTx 调用记录不符: %v", doneCalls)
	}

	// 3. DeleteReturningMedia 仅在 ready_to_render 时调用 OnJobFailedTx（删除 done 不触发）
	if _, _, err := s.DeleteReturningMedia("hook_done"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateWithBillingTx(CreateParams{
		ID: "hook_del", MatchID: 3, Steam32ID: 2, UserID: "u_1", CostCredits: 10, BillingState: BillingStateFrozen,
	}, nil); err != nil {
		t.Fatal(err)
	}
	_ = s.SetReadyToRender("hook_del", h, s.DemPath(3))
	beforeDel := len(failCalls)
	if _, _, err := s.DeleteReturningMedia("hook_del"); err != nil {
		t.Fatal(err)
	}
	if len(failCalls) != beforeDel+1 || failCalls[len(failCalls)-1] != "hook_del" {
		t.Fatalf("删除 ready_to_render 应触发一次 OnJobFailedTx: %v", failCalls)
	}
}

func TestStoreOnJobCancelledHook(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	var cleaned []string
	s.SetOnJobCancelled(func(jobID string) error {
		cleaned = append(cleaned, jobID)
		return nil
	})

	if _, err := s.Create("cancel_me", 10, 20, ""); err != nil {
		t.Fatal(err)
	}
	job, err := s.Cancel("cancel_me")
	if err != nil {
		t.Fatalf("Cancel failed: %v", err)
	}
	if job.Status != StatusCancelled {
		t.Fatalf("expected status cancelled, got %s", job.Status)
	}
	if len(cleaned) != 1 || cleaned[0] != "cancel_me" {
		t.Fatalf("expected onCancel hook invoked once for cancel_me, got %v", cleaned)
	}

	// 再次取消终态任务返回 ErrJobNotCancellable，且不得重复触发清理钩子
	if _, err := s.Cancel("cancel_me"); !errors.Is(err, ErrJobNotCancellable) {
		t.Fatalf("expected ErrJobNotCancellable on second cancel, got %v", err)
	}
	if len(cleaned) != 1 {
		t.Fatalf("expected onCancel hook not re-invoked on failed cancel, got %v", cleaned)
	}
}

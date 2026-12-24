package jobs

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/j9kkk/dotamoment/internal/analyzer"
	"github.com/j9kkk/dotamoment/internal/storage"
)

func TestCleanupConfigFromEnv(t *testing.T) {
	t.Setenv("REPLAY_TTL_HOURS", "")
	t.Setenv("CLIPS_TTL_DAYS", "")
	t.Setenv("OUTPUTS_TTL_DAYS", "")
	t.Setenv("DISK_MIN_FREE_GIB", "")
	t.Setenv("CLEANUP_INTERVAL_MIN", "")

	def := CleanupConfigFromEnv()
	if def.ReplayTTL != 48*time.Hour || def.ClipsTTL != 7*24*time.Hour || def.OutputsTTL != 14*24*time.Hour {
		t.Fatalf("默认 TTL 不符: %+v", def)
	}
	if def.MinFreeGiB != 15 || def.Interval != 60*time.Minute {
		t.Fatalf("默认水位/周期不符: %+v", def)
	}

	t.Setenv("REPLAY_TTL_HOURS", "24")
	t.Setenv("CLIPS_TTL_DAYS", "3")
	t.Setenv("OUTPUTS_TTL_DAYS", "10")
	t.Setenv("DISK_MIN_FREE_GIB", "20")
	t.Setenv("CLEANUP_INTERVAL_MIN", "15")

	custom := CleanupConfigFromEnv()
	if custom.ReplayTTL != 24*time.Hour || custom.ClipsTTL != 3*24*time.Hour || custom.OutputsTTL != 10*24*time.Hour {
		t.Fatalf("自定义 TTL 不符: %+v", custom)
	}
	if custom.MinFreeGiB != 20 || custom.Interval != 15*time.Minute {
		t.Fatalf("自定义水位/周期不符: %+v", custom)
	}

	// 非法值或 interval=0 应回退默认值，不能触发 panic。
	t.Setenv("REPLAY_TTL_HOURS", "-5")
	t.Setenv("CLEANUP_INTERVAL_MIN", "0")
	bad := CleanupConfigFromEnv()
	if bad.ReplayTTL != 48*time.Hour || bad.Interval != 60*time.Minute {
		t.Fatalf("非法配置应回退默认值: %+v", bad)
	}
}

func writeDatedFile(t *testing.T, path string, size int, modTime time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, bytes.Repeat([]byte("x"), size), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, modTime, modTime); err != nil {
		t.Fatal(err)
	}
}

func TestCleanerTTLRemovesExpiredOnly(t *testing.T) {
	s := newTestStore(t)
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)

	// 回放：过期（50h）+ 未过期（10h）
	oldDem := s.DemPath(1001)
	oldDemURL := oldDem + ".url"
	freshDem := s.DemPath(1002)
	writeDatedFile(t, oldDem, 1024, now.Add(-50*time.Hour))
	writeDatedFile(t, oldDemURL, 32, now.Add(-50*time.Hour))
	writeDatedFile(t, freshDem, 1024, now.Add(-10*time.Hour))

	// 母带目录：过期（9d）+ 目录旧但内部文件新（1d，不应删）
	oldClipDir := filepath.Join(s.ClipsDir(), "1001_10")
	writeDatedFile(t, filepath.Join(oldClipDir, "clip-01.mp4"), 2048, now.Add(-9*24*time.Hour))
	_ = os.Chtimes(oldClipDir, now.Add(-9*24*time.Hour), now.Add(-9*24*time.Hour))

	freshClipDir := filepath.Join(s.ClipsDir(), "1002_20")
	writeDatedFile(t, filepath.Join(freshClipDir, "clip-01.mp4"), 2048, now.Add(-1*24*time.Hour))
	_ = os.Chtimes(freshClipDir, now.Add(-9*24*time.Hour), now.Add(-9*24*time.Hour))

	// 成片：过期（20d）+ 未过期（5d）
	oldOut := s.VideoPath("oldjob")
	freshOut := s.VideoPath("freshjob")
	writeDatedFile(t, oldOut, 4096, now.Add(-20*24*time.Hour))
	writeDatedFile(t, freshOut, 4096, now.Add(-5*24*time.Hour))

	cleaner := NewCleaner(s, DefaultCleanupConfig())
	cleaner.nowFunc = func() time.Time { return now }
	cleaner.freeSpaceFunc = func(string) (uint64, error) { return 100 << 30, nil }

	rep, err := cleaner.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce 失败: %v", err)
	}
	if rep.ReplaysRemoved != 1 || rep.ClipsRemoved != 1 || rep.OutputsRemoved != 1 || rep.LRURemoved != 0 {
		t.Fatalf("清理计数不符: %+v", rep)
	}

	// 验证过期的已删（含 sidecar），未过期的保留。
	for _, gone := range []string{oldDem, oldDemURL, oldClipDir, oldOut} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Fatalf("过期路径 %s 应已删除，实际 err=%v", gone, err)
		}
	}
	for _, kept := range []string{freshDem, freshClipDir, freshOut} {
		if _, err := os.Stat(kept); err != nil {
			t.Fatalf("未过期路径 %s 不应被删除: %v", kept, err)
		}
	}
}

func TestCleanerProtectsActiveJobs(t *testing.T) {
	s := newTestStore(t)
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	ancient := now.Add(-30 * 24 * time.Hour)

	// 1) analyzing 任务
	if _, err := s.Create("job_an", 2001, 11, ""); err != nil {
		t.Fatal(err)
	}
	// 2) ready_to_render 任务
	if _, err := s.Create("job_rdy", 2002, 22, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.SetReadyToRender("job_rdy", &analyzer.Highlights{MatchID: 2002}, s.DemPath(2002)); err != nil {
		t.Fatal(err)
	}
	// 3) rendering 任务
	if _, err := s.Create("job_rd", 2003, 33, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.SetReadyToRender("job_rd", &analyzer.Highlights{MatchID: 2003}, s.DemPath(2003)); err != nil {
		t.Fatal(err)
	}
	// 先领取 job_rdy 再领取 job_rd：都处于活跃态（rendering / ready_to_render）。
	if _, err := s.ClaimNext(); err != nil {
		t.Fatal(err)
	}

	// 4) done 任务（非活跃，应被清理）
	if _, err := s.Create("job_done", 2004, 44, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.SetReadyToRender("job_done", &analyzer.Highlights{MatchID: 2004}, s.DemPath(2004)); err != nil {
		t.Fatal(err)
	}
	// 把 job_done 推到 done
	if err := s.SetPriority("job_done", 10); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	if err := s.Finish("job_done", StatusDone, "", s.VideoPath("job_done")); err != nil {
		t.Fatal(err)
	}

	// 给所有 4 个任务都造 30 天前的回放、母带、成片文件。
	protectedPaths := []string{
		s.DemPath(2001),
		s.DemPath(2001) + ".part",
		s.DemPath(2002),
		s.DemPath(2002) + ".url",
		s.DemPath(2003),
		filepath.Join(s.ClipsDir(), "2001_11", "clip-01.mp4"),
		filepath.Join(s.ClipsDir(), "2002_22", "clip-01.mp4"),
		filepath.Join(s.ClipsDir(), "2003_33", "clip-01.mp4"),
		s.VideoPath("job_an"),
		s.VideoPath("job_rdy"),
		s.VideoPath("job_rd"),
		filepath.Join(s.OutputDir(), "job_rd.tmp123.part"),
	}
	for _, p := range protectedPaths {
		writeDatedFile(t, p, 4096, ancient)
	}
	for _, d := range []string{"2001_11", "2002_22", "2003_33"} {
		_ = os.Chtimes(filepath.Join(s.ClipsDir(), d), ancient, ancient)
	}

	inactivePaths := []string{
		s.DemPath(2004),
		filepath.Join(s.ClipsDir(), "2004_44", "clip-01.mp4"),
		s.VideoPath("job_done"),
	}
	for _, p := range inactivePaths {
		writeDatedFile(t, p, 4096, ancient)
	}
	_ = os.Chtimes(filepath.Join(s.ClipsDir(), "2004_44"), ancient, ancient)

	cleaner := NewCleaner(s, DefaultCleanupConfig())
	cleaner.nowFunc = func() time.Time { return now }
	// 即使磁盘严重告急（剩余仅 1 GiB < 15 GiB），在途任务资源也绝不可删！
	cleaner.freeSpaceFunc = func(string) (uint64, error) { return 1 << 30, nil }

	rep, err := cleaner.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce 失败: %v", err)
	}
	if rep.ReplaysRemoved != 1 || rep.ClipsRemoved != 1 || rep.OutputsRemoved != 1 {
		t.Fatalf("仅非活跃任务资源应被清理，实际 %+v", rep)
	}

	for _, p := range protectedPaths {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("在途任务资源 %s 被误删: %v", p, err)
		}
	}
	for _, p := range inactivePaths {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("非活跃过期资源 %s 应被清理，实际 err=%v", p, err)
		}
	}
}

func TestCleanerLowDiskLRUEviction(t *testing.T) {
	s := newTestStore(t)
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)

	// 全部在 TTL 内，不会触发 TTL 清理。
	oldestReplay := s.DemPath(3001)
	middleClipDir := filepath.Join(s.ClipsDir(), "3002_1")
	newestReplay := s.DemPath(3003)

	writeDatedFile(t, oldestReplay, 2000, now.Add(-6*time.Hour))
	writeDatedFile(t, filepath.Join(middleClipDir, "clip-01.mp4"), 2000, now.Add(-4*time.Hour))
	_ = os.Chtimes(middleClipDir, now.Add(-4*time.Hour), now.Add(-4*time.Hour))
	writeDatedFile(t, newestReplay, 2000, now.Add(-1*time.Hour))

	cfg := DefaultCleanupConfig()
	cfg.MinFreeGiB = 15
	cleaner := NewCleaner(s, cfg)
	cleaner.nowFunc = func() time.Time { return now }
	// 距离 15 GiB 水位还差 3000 字节：应按 LRU 删最老回放（2000B）+ 次老母带（2000B），保留最新回放。
	minBytes := uint64(15) << 30
	cleaner.freeSpaceFunc = func(string) (uint64, error) { return minBytes - 3000, nil }

	rep, err := cleaner.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce 失败: %v", err)
	}
	if rep.LRURemoved != 2 || rep.ReplaysRemoved != 1 || rep.ClipsRemoved != 1 {
		t.Fatalf("LRU 清理结果不符: %+v", rep)
	}
	if _, err := os.Stat(oldestReplay); !os.IsNotExist(err) {
		t.Fatalf("最老回放应被 LRU 淘汰: %v", err)
	}
	if _, err := os.Stat(middleClipDir); !os.IsNotExist(err) {
		t.Fatalf("次老母带应被 LRU 淘汰: %v", err)
	}
	if _, err := os.Stat(newestReplay); err != nil {
		t.Fatalf("达到水位后最新回放应保留: %v", err)
	}
}

func TestCleanerRunStopsOnContextCancel(t *testing.T) {
	s := newTestStore(t)
	cfg := DefaultCleanupConfig()
	cfg.Interval = time.Hour
	cleaner := NewCleaner(s, cfg)
	cleaner.freeSpaceFunc = func(string) (uint64, error) { return 100 << 30, nil }

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		cleaner.Run(ctx)
	}()

	time.Sleep(30 * time.Millisecond)
	cancel()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Cleaner.Run 未在 context 取消后及时退出")
	}
}

func TestCleanerOutputsTTLRemovesCompanionPosterAndProtectsActivePoster(t *testing.T) {
	s := newTestStore(t)
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)

	// 过期成片 + 伴生封面应一同删除
	oldMP4 := s.VideoPath("old_with_poster")
	oldJPG := s.PosterPath("old_with_poster")
	writeDatedFile(t, oldMP4, 4096, now.Add(-20*24*time.Hour))
	writeDatedFile(t, oldJPG, 512, now.Add(-20*24*time.Hour))

	// 未过期成片 + 过期时间戳封面：封面随未过期成片保留，不被误拆
	freshMP4 := s.VideoPath("fresh_with_poster")
	freshJPG := s.PosterPath("fresh_with_poster")
	writeDatedFile(t, freshMP4, 4096, now.Add(-3*24*time.Hour))
	writeDatedFile(t, freshJPG, 512, now.Add(-20*24*time.Hour))

	// 在途任务封面必须受保护
	if _, err := s.Create("active_p", 9001, 1, ""); err != nil {
		t.Fatal(err)
	}
	activeJPG := s.PosterPath("active_p")
	writeDatedFile(t, activeJPG, 512, now.Add(-30*24*time.Hour))

	cleaner := NewCleaner(s, DefaultCleanupConfig())
	cleaner.nowFunc = func() time.Time { return now }
	cleaner.freeSpaceFunc = func(string) (uint64, error) { return 100 << 30, nil }

	rep, err := cleaner.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce 失败: %v", err)
	}
	if rep.OutputsRemoved != 1 {
		t.Fatalf("应仅清理 1 组过期成片，实际 %+v", rep)
	}
	if rep.BytesReclaimed != 4096+512 {
		t.Fatalf("BytesReclaimed 应包含封面字节数 %d，实际 %d", 4096+512, rep.BytesReclaimed)
	}
	for _, gone := range []string{oldMP4, oldJPG} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Fatalf("过期文件 %s 应已删除: err=%v", gone, err)
		}
	}
	for _, kept := range []string{freshMP4, freshJPG, activeJPG} {
		if _, err := os.Stat(kept); err != nil {
			t.Fatalf("应保留的文件 %s 被误删: %v", kept, err)
		}
	}
}

func TestCleanerLowDiskCallbackTriggeredOnlyWhenStillBelowMinFree(t *testing.T) {
	s := newTestStore(t)
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)

	// 写入一个可淘汰的 1000B 回放，但磁盘距水位差 5000B，清理后仍不足 -> 必须触发回调。
	writeDatedFile(t, s.DemPath(4001), 1000, now.Add(-2*time.Hour))

	cfg := DefaultCleanupConfig()
	cfg.MinFreeGiB = 15
	minBytes := uint64(15) << 30

	var (
		called          int
		gotFree, gotMin uint64
	)
	cleaner := NewCleaner(s, cfg)
	cleaner.nowFunc = func() time.Time { return now }
	cleaner.freeSpaceFunc = func(string) (uint64, error) { return minBytes - 5000, nil }
	cleaner.SetLowDiskCallback(func(freeBytes, minFreeBytes uint64) {
		called++
		gotFree = freeBytes
		gotMin = minFreeBytes
	})

	if _, err := cleaner.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce 失败: %v", err)
	}
	if called != 1 {
		t.Fatalf("清理后仍低于水位应触发 1 次 onLowDisk，实际 %d", called)
	}
	if gotFree != minBytes-4000 || gotMin != minBytes {
		t.Fatalf("回调参数不符: free=%d min=%d", gotFree, gotMin)
	}

	// 当清理后达到水位时，不应触发回调。
	writeDatedFile(t, s.DemPath(4002), 6000, now.Add(-2*time.Hour))
	called = 0
	if _, err := cleaner.RunOnce(context.Background()); err != nil {
		t.Fatalf("第二次 RunOnce 失败: %v", err)
	}
	if called != 0 {
		t.Fatalf("清理达到水位后不应触发 onLowDisk，实际 %d", called)
	}
}

func TestCleanerMarksMediaExpiredAndVideoReturns410Gone(t *testing.T) {
	srv, ts, s := newTestServer(t)
	srv.OutputsTTLDays = 14
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)

	// 验证 CleanupConfig 天数换算
	cfg := DefaultCleanupConfig()
	if cfg.OutputsTTLDays() != 14 || cfg.ClipsTTLDays() != 7 {
		t.Fatalf("CleanupConfig TTL days mismatch: outputs=%d clips=%d", cfg.OutputsTTLDays(), cfg.ClipsTTLDays())
	}

	// 创建两个已完成任务：job_old（本地文件已过期）与 job_fresh（未过期）
	seedDone := func(id string, matchID int64, fileAge time.Duration) {
		t.Helper()
		if _, err := s.Create(id, matchID, 777, DefaultTemplateID); err != nil {
			t.Fatal(err)
		}
		if err := s.SetReadyToRender(id, &analyzer.Highlights{MatchID: matchID}, s.DemPath(matchID)); err != nil {
			t.Fatal(err)
		}
		if _, err := s.ClaimNext(); err != nil {
			t.Fatal(err)
		}
		videoPath := s.VideoPath(id)
		writeDatedFile(t, videoPath, 2048, now.Add(-fileAge))
		if err := s.Finish(id, StatusDone, "", videoPath); err != nil {
			t.Fatal(err)
		}
	}

	seedDone("job_old", 81001, 20*24*time.Hour)
	seedDone("job_fresh", 81002, 2*24*time.Hour)

	// 清理前：未过期任务 JSON 应包含 media_expires_at 且无 media_expired
	respPre, bodyPre := doJSON(t, ts, http.MethodGet, "/api/jobs/job_fresh", nil)
	if respPre.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/jobs/job_fresh status=%d", respPre.StatusCode)
	}
	expiresAtStr, _ := bodyPre["media_expires_at"].(string)
	if expiresAtStr == "" {
		t.Fatalf("expected media_expires_at on local non-expired done job, got %+v", bodyPre)
	}
	if _, err := time.Parse(time.RFC3339, expiresAtStr); err != nil {
		t.Fatalf("media_expires_at should be RFC3339, got %q: %v", expiresAtStr, err)
	}
	if _, hasExp := bodyPre["media_expired"]; hasExp {
		t.Fatalf("non-expired job should omit media_expired, got %+v", bodyPre)
	}

	// 执行 Cleaner：删除 job_old.mp4 并同步标记 media_expired_at
	cleaner := NewCleaner(s, cfg)
	cleaner.nowFunc = func() time.Time { return now }
	cleaner.freeSpaceFunc = func(string) (uint64, error) { return 100 << 30, nil }
	rep, err := cleaner.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce failed: %v", err)
	}
	if rep.OutputsRemoved != 1 {
		t.Fatalf("expected 1 expired output removed, got %+v", rep)
	}

	// 验证数据库与 GET /api/jobs/{id} 反映 media_expired=true & media_expired_at 且无 media_expires_at
	gotOld, err := s.Get("job_old")
	if err != nil {
		t.Fatal(err)
	}
	wantExpAt := now.UTC().Format(time.RFC3339)
	if !gotOld.MediaExpired || gotOld.MediaExpiredAt != wantExpAt {
		t.Fatalf("expected job_old marked expired at %s, got %+v", wantExpAt, gotOld)
	}

	respOld, bodyOld := doJSON(t, ts, http.MethodGet, "/api/jobs/job_old", nil)
	if respOld.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/jobs/job_old status=%d", respOld.StatusCode)
	}
	if bodyOld["media_expired"] != true || bodyOld["media_expired_at"] != wantExpAt {
		t.Fatalf("expected media_expired=true & media_expired_at=%s in API JSON, got %+v", wantExpAt, bodyOld)
	}
	if _, hasExpires := bodyOld["media_expires_at"]; hasExpires {
		t.Fatalf("expired job should not expose media_expires_at, got %+v", bodyOld)
	}

	// 已过期任务不再参与三元组去重，确保用户点击「重新渲染」会新建任务
	reusable, err := s.FindReusable(81001, 777, DefaultTemplateID)
	if err != nil {
		t.Fatal(err)
	}
	if reusable != nil {
		t.Fatalf("expired job should not be reused, got %+v", reusable)
	}

	// GET /api/jobs/job_old/video 必须返回 410 Gone JSON（MEDIA_EXPIRED）
	vidResp, err := ts.Client().Get(ts.URL + "/api/jobs/job_old/video")
	if err != nil {
		t.Fatal(err)
	}
	defer vidResp.Body.Close()
	if vidResp.StatusCode != http.StatusGone {
		t.Fatalf("expected 410 Gone for expired video, got %d", vidResp.StatusCode)
	}
	var vidErr map[string]string
	if err := json.NewDecoder(vidResp.Body).Decode(&vidErr); err != nil {
		t.Fatalf("decode 410 json: %v", err)
	}
	if vidErr["code"] != "MEDIA_EXPIRED" || vidErr["error"] != "成片文件已超过本地保留期限，可点击重新渲染" {
		t.Fatalf("unexpected 410 payload: %+v", vidErr)
	}

	// 未过期视频仍正常 200
	freshVidResp, err := ts.Client().Get(ts.URL + "/api/jobs/job_fresh/video")
	if err != nil {
		t.Fatal(err)
	}
	freshVidResp.Body.Close()
	if freshVidResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for fresh video, got %d", freshVidResp.StatusCode)
	}

	// S3 模式下不填充 local media_expires_at
	srv.Storage = &storage.S3Provider{}
	respS3, bodyS3 := doJSON(t, ts, http.MethodGet, "/api/jobs/job_fresh", nil)
	if respS3.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/jobs/job_fresh in s3 mode status=%d", respS3.StatusCode)
	}
	if _, hasExpires := bodyS3["media_expires_at"]; hasExpires {
		t.Fatalf("s3 mode should not compute local media_expires_at, got %+v", bodyS3)
	}
}

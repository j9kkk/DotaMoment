package replay

import (
	"bytes"
	"path/filepath"
	"testing"
	"time"
)

func TestOpenCacheEmptyPath(t *testing.T) {
	if _, err := OpenCache(""); err == nil {
		t.Fatal("空路径应返回错误")
	}
}

func TestSQLiteCacheSetGetOverwriteDelete(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "sub", "opendota_cache.db")
	cache, err := OpenCache(dbPath)
	if err != nil {
		t.Fatalf("OpenCache 失败: %v", err)
	}
	defer cache.Close()

	base := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)

	// 未写入时应 miss。
	if got, ok, err := cache.Get("recent:100", base); err != nil || ok || got != nil {
		t.Fatalf("未写入键应 miss: got=%v ok=%v err=%v", got, ok, err)
	}

	// 写入并命中。
	want1 := []byte(`[{"match_id":1}]`)
	if err := cache.Set("recent:100", want1, base.Add(120*time.Second)); err != nil {
		t.Fatalf("Set 失败: %v", err)
	}
	got, ok, err := cache.Get("recent:100", base.Add(60*time.Second))
	if err != nil || !ok || !bytes.Equal(got, want1) {
		t.Fatalf("Get 未命中或内容不符: got=%q ok=%v err=%v", got, ok, err)
	}

	// 覆盖写入。
	want2 := []byte(`[{"match_id":2}]`)
	if err := cache.Set("recent:100", want2, base.Add(240*time.Second)); err != nil {
		t.Fatalf("覆盖 Set 失败: %v", err)
	}
	got, ok, err = cache.Get("recent:100", base.Add(180*time.Second))
	if err != nil || !ok || !bytes.Equal(got, want2) {
		t.Fatalf("覆盖后 Get 不符: got=%q ok=%v err=%v", got, ok, err)
	}

	// Delete 删除并幂等。
	if err := cache.Delete("recent:100"); err != nil {
		t.Fatalf("Delete 失败: %v", err)
	}
	if err := cache.Delete("recent:100"); err != nil {
		t.Fatalf("幂等 Delete 不应报错: %v", err)
	}
	if _, ok, err := cache.Get("recent:100", base); err != nil || ok {
		t.Fatalf("删除后应 miss: ok=%v err=%v", ok, err)
	}
}

func TestSQLiteCacheExpiryStaleAndPrune(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "cache.db")
	cache, err := OpenCache(dbPath)
	if err != nil {
		t.Fatalf("OpenCache 失败: %v", err)
	}
	defer cache.Close()

	base := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	if err := cache.Set("recent:1", []byte("v1"), base.Add(60*time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := cache.Set("match_replay:99", []byte("v99"), base.Add(24*time.Hour)); err != nil {
		t.Fatal(err)
	}

	// 刚到过期点（+60s）：Get 应 miss。
	if _, ok, err := cache.Get("recent:1", base.Add(60*time.Second)); err != nil || ok {
		t.Fatalf("到期时刻应 miss: ok=%v err=%v", ok, err)
	}

	// 宽限期内（过期后 15 分钟，宽限 30 分钟）：GetStale 应命中且 stale=true。
	got, stale, ok, err := cache.GetStale("recent:1", base.Add(60*time.Second+15*time.Minute), 30*time.Minute)
	if err != nil || !ok || !stale || string(got) != "v1" {
		t.Fatalf("宽限期内 GetStale 应命中陈旧值: got=%q stale=%v ok=%v err=%v", got, stale, ok, err)
	}

	// 超过宽限期（过期后 31 分钟）：GetStale 应 miss。
	if _, _, ok, err := cache.GetStale("recent:1", base.Add(60*time.Second+31*time.Minute), 30*time.Minute); err != nil || ok {
		t.Fatalf("超出宽限期 GetStale 应 miss: ok=%v err=%v", ok, err)
	}

	// Prune 仅删除已过期的 recent:1，保留未过期的 match_replay:99。
	pruned, err := cache.Prune(base.Add(60 * time.Second))
	if err != nil {
		t.Fatalf("Prune 失败: %v", err)
	}
	if pruned != 1 {
		t.Fatalf("应清理 1 条记录，实际 %d", pruned)
	}
	if _, _, ok, err := cache.GetStale("recent:1", base.Add(60*time.Second), 30*time.Minute); err != nil || ok {
		t.Fatalf("Prune 后已过期条目应被移除: ok=%v err=%v", ok, err)
	}
	if got, ok, err := cache.Get("match_replay:99", base.Add(time.Hour)); err != nil || !ok || string(got) != "v99" {
		t.Fatalf("未过期条目不应被 Prune 删除: got=%q ok=%v err=%v", got, ok, err)
	}
}

func TestSQLiteCachePersistsAcrossReopen(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "persist.db")
	base := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)

	c1, err := OpenCache(dbPath)
	if err != nil {
		t.Fatalf("首次 OpenCache 失败: %v", err)
	}
	if err := c1.Set("match_replay:42", []byte(`{"match_id":42,"cluster":378,"replay_salt":777}`), base.Add(24*time.Hour)); err != nil {
		t.Fatalf("写入失败: %v", err)
	}
	if err := c1.Close(); err != nil {
		t.Fatalf("关闭失败: %v", err)
	}

	// 模拟进程重启后重新打开同一个 SQLite 文件。
	c2, err := OpenCache(dbPath)
	if err != nil {
		t.Fatalf("重启后 OpenCache 失败: %v", err)
	}
	defer c2.Close()

	got, ok, err := c2.Get("match_replay:42", base.Add(2*time.Hour))
	if err != nil || !ok {
		t.Fatalf("重启后应命中持久化缓存: ok=%v err=%v", ok, err)
	}
	if !bytes.Contains(got, []byte(`"replay_salt":777`)) {
		t.Fatalf("重启后读取内容不符: %q", got)
	}
}

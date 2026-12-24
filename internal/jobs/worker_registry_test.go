package jobs

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestWorkerRegistryNeverAlertsBeforeFirstSeen(t *testing.T) {
	reg := NewWorkerRegistry()
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)

	snap := reg.Snapshot(now, 120*time.Second)
	if snap.EverSeen {
		t.Fatal("expected EverSeen=false before any Touch")
	}
	if snap.Online {
		t.Fatal("expected Online=false before any Touch")
	}
	if snap.ActiveWorkers != 0 || snap.TotalWorkers != 0 {
		t.Fatalf("expected 0 workers, got active=%d total=%d", snap.ActiveWorkers, snap.TotalWorkers)
	}
	if snap.LastSeenSec != -1 {
		t.Fatalf("expected LastSeenSec=-1 when unseen, got %d", snap.LastSeenSec)
	}
	if snap.OfflineAlert {
		t.Fatal("must NEVER raise OfflineAlert before a worker has ever been seen")
	}

	ev, _ := reg.CheckAlertTransition(now, 120*time.Second)
	if ev != "" {
		t.Fatalf("expected no alert event before first seen, got %q", ev)
	}
}

func TestWorkerRegistryLifecycleOfflineAndRecovery(t *testing.T) {
	reg := NewWorkerRegistry()
	t0 := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	window := 120 * time.Second

	// 1. Worker 上线（空 ID 自动归入 "default"）
	reg.Touch("", t0)
	snap := reg.Snapshot(t0.Add(15*time.Second), window)
	if !snap.EverSeen || !snap.Online || snap.ActiveWorkers != 1 || snap.TotalWorkers != 1 {
		t.Fatalf("unexpected online snapshot: %+v", snap)
	}
	if snap.LastSeenSec != 15 || snap.OfflineAlert {
		t.Fatalf("unexpected LastSeenSec/OfflineAlert: %+v", snap)
	}
	if _, ok := snap.Workers["default"]; !ok {
		t.Fatalf("expected empty worker ID to normalize to default, got %#v", snap.Workers)
	}
	if ev, _ := reg.CheckAlertTransition(t0.Add(15*time.Second), window); ev != "" {
		t.Fatalf("expected no transition while online, got %q", ev)
	}

	// 2. 边界时刻（正好等于 offlineAfter）仍在线
	if snap := reg.Snapshot(t0.Add(window), window); !snap.Online || snap.OfflineAlert {
		t.Fatalf("worker at exact boundary should still be online: %+v", snap)
	}

	// 3. 超过 offlineAfter 后标记离线并触发 worker_offline
	tOffline := t0.Add(window + time.Second)
	ev, snap := reg.CheckAlertTransition(tOffline, window)
	if ev != "worker_offline" {
		t.Fatalf("expected worker_offline event, got %q", ev)
	}
	if !snap.EverSeen || snap.Online || snap.ActiveWorkers != 0 || !snap.OfflineAlert || snap.LastSeenSec != 121 {
		t.Fatalf("unexpected offline snapshot: %+v", snap)
	}

	// 4. Worker 恢复报活后重置离线状态并触发一次 worker_recovered
	tRecover := tOffline.Add(10 * time.Second)
	reg.Touch("gpu-host-1", tRecover)
	ev, snap = reg.CheckAlertTransition(tRecover.Add(2*time.Second), window)
	if ev != "worker_recovered" {
		t.Fatalf("expected worker_recovered event, got %q", ev)
	}
	if !snap.Online || snap.OfflineAlert || snap.ActiveWorkers != 1 || snap.TotalWorkers != 2 || snap.LastSeenSec != 2 {
		t.Fatalf("unexpected recovered snapshot: %+v", snap)
	}

	// 5. 恢复后的下一次巡检不再重复发 worker_recovered
	ev, _ = reg.CheckAlertTransition(tRecover.Add(5*time.Second), window)
	if ev != "" {
		t.Fatalf("expected steady online state after recovery, got %q", ev)
	}
}

func TestWorkerRegistryMultipleWorkersAndOutOfOrderTouch(t *testing.T) {
	reg := NewWorkerRegistry()
	t0 := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	window := 60 * time.Second

	reg.Touch("gpu-1", t0)
	reg.Touch("gpu-2", t0.Add(40*time.Second))
	// 乱序更早的时间戳不能回退 LastSeen
	reg.Touch("gpu-2", t0.Add(10*time.Second))

	// t0+70s 时 gpu-1 离线，gpu-2 仍活跃 -> 整体仍在线
	snap := reg.Snapshot(t0.Add(70*time.Second), window)
	if !snap.Online || snap.OfflineAlert || snap.ActiveWorkers != 1 || snap.TotalWorkers != 2 {
		t.Fatalf("expected 1 active of 2 workers online: %+v", snap)
	}
	if snap.LastSeenSec != 30 {
		t.Fatalf("expected LastSeenSec=30 (out-of-order touch ignored), got %d", snap.LastSeenSec)
	}

	// 非法 workerID 归入 default
	reg.Touch("bad id/with spaces", t0.Add(75*time.Second))
	snap2 := reg.Snapshot(t0.Add(80*time.Second), window)
	if _, ok := snap2.Workers["default"]; !ok {
		t.Fatalf("expected invalid worker ID normalized to default, got %#v", snap2.Workers)
	}
}

func TestWorkerOfflineWindowFromEnv(t *testing.T) {
	t.Setenv("WORKER_OFFLINE_SEC", "")
	if got := WorkerOfflineWindowFromEnv(); got != 120*time.Second {
		t.Fatalf("expected default 120s, got %v", got)
	}

	t.Setenv("WORKER_OFFLINE_SEC", "45")
	if got := WorkerOfflineWindowFromEnv(); got != 45*time.Second {
		t.Fatalf("expected 45s, got %v", got)
	}

	t.Setenv("WORKER_OFFLINE_SEC", "invalid")
	if got := WorkerOfflineWindowFromEnv(); got != 120*time.Second {
		t.Fatalf("expected fallback 120s for invalid env, got %v", got)
	}
}

func TestWorkerRegistryConcurrentAccess(t *testing.T) {
	reg := NewWorkerRegistry()
	base := time.Now()

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(2)
		id := fmt.Sprintf("worker-%d", i)
		go func(wid string, offset int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				reg.Touch(wid, base.Add(time.Duration(offset+j)*time.Second))
			}
		}(id, i)
		go func(offset int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				_ = reg.Snapshot(base.Add(time.Duration(offset+j)*time.Second), 60*time.Second)
			}
		}(i)
	}
	wg.Wait()

	snap := reg.Snapshot(base.Add(30*time.Second), 120*time.Second)
	if !snap.Online || snap.TotalWorkers != 16 {
		t.Fatalf("unexpected concurrent final snapshot: %+v", snap)
	}
}

func TestWorkerRegistryListWorkersAndClaims(t *testing.T) {
	reg := NewWorkerRegistry()
	t0 := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	window := 60 * time.Second

	reg.Touch("gpu-old", t0)
	reg.Touch("gpu-old", t0.Add(10*time.Second))
	reg.RecordClaim("gpu-active-a", t0.Add(20*time.Second))
	reg.RecordClaim("gpu-active-a", t0.Add(50*time.Second))
	reg.RecordClaim("gpu-active-b", t0.Add(60*time.Second))

	// At t0+80s: gpu-old is offline (lastSeen=t0+10s, 70s ago); gpu-active-b (20s ago) & gpu-active-a (30s ago) are online
	list := reg.ListWorkers(t0.Add(80*time.Second), window)
	if len(list) != 3 {
		t.Fatalf("expected 3 workers, got %d: %+v", len(list), list)
	}
	if list[0].WorkerID != "gpu-active-b" || !list[0].Online || list[0].JobsClaimed != 1 || list[0].UptimeSec != 20 || list[0].LastSeenSec != 20 {
		t.Fatalf("unexpected list[0]: %+v", list[0])
	}
	if list[1].WorkerID != "gpu-active-a" || !list[1].Online || list[1].JobsClaimed != 2 || list[1].UptimeSec != 60 || list[1].LastSeenSec != 30 {
		t.Fatalf("unexpected list[1]: %+v", list[1])
	}
	if list[2].WorkerID != "gpu-old" || list[2].Online || list[2].JobsClaimed != 0 || list[2].UptimeSec != 10 || list[2].LastSeenSec != 70 {
		t.Fatalf("unexpected list[2]: %+v", list[2])
	}
}

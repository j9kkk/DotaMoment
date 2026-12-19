package jobs

import (
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultWorkerOfflineSec = 120
	defaultWorkerRegistryID = "default"
)

// WorkerStatusSnapshot 描述当前渲染 Worker 的在线状态快照，供 /readyz 与离线告警巡检使用。
type WorkerStatusSnapshot struct {
	// EverSeen 表示进程启动以来是否至少见到过一次 Worker 报活。
	EverSeen bool `json:"ever_seen"`
	// Online 表示当前是否存在活跃（未超过 offlineAfter）的 Worker。
	Online bool `json:"worker_online"`
	// ActiveWorkers 为当前活跃的 Worker 数量。
	ActiveWorkers int `json:"active_workers"`
	// TotalWorkers 为历史上报过活的去重 Worker 数量。
	TotalWorkers int `json:"total_workers"`
	// LastSeen 为最近一次任意 Worker 报活的时间（未见过时为零值）。
	LastSeen time.Time `json:"last_seen,omitempty"`
	// LastSeenSec 为距离最近一次报活的秒数（未见过 Worker 时为 -1）。
	LastSeenSec int64 `json:"last_worker_seen_sec"`
	// OfflineAlert 仅在 EverSeen && !Online 时为 true，避免刚启动或无 Worker 环境下误报离线告警。
	OfflineAlert bool `json:"offline_alert"`
	// Workers 为各 Worker ID 最近报活时间的副本。
	Workers map[string]time.Time `json:"-"`
}

// WorkerRegistry 维护渲染 Worker 的最近存活时间表。
type WorkerRegistry struct {
	mu         sync.Mutex
	workers    map[string]time.Time
	everSeen   bool
	lastSeen   time.Time
	wasOffline bool
}

// NewWorkerRegistry 构造一个空的 Worker 存活注册表。
func NewWorkerRegistry() *WorkerRegistry {
	return &WorkerRegistry{
		workers: make(map[string]time.Time),
	}
}

// WorkerOfflineWindowFromEnv 读取 WORKER_OFFLINE_SEC（默认 120 秒）。
func WorkerOfflineWindowFromEnv() time.Duration {
	raw := strings.TrimSpace(os.Getenv("WORKER_OFFLINE_SEC"))
	if raw == "" {
		return time.Duration(defaultWorkerOfflineSec) * time.Second
	}
	sec, err := strconv.Atoi(raw)
	if err != nil || sec <= 0 {
		return time.Duration(defaultWorkerOfflineSec) * time.Second
	}
	return time.Duration(sec) * time.Second
}

// Touch 记录一次来自 Worker 的保活/领单信号。
// 缺失或非法的 workerID 自动归入 "default"（与 DB 租约空串职责分离）。
func (r *WorkerRegistry) Touch(workerID string, now time.Time) {
	if r == nil {
		return
	}
	if now.IsZero() {
		now = time.Now()
	}
	id := ValidWorkerID(workerID)
	if id == "" {
		id = defaultWorkerRegistryID
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if prev, ok := r.workers[id]; !ok || now.After(prev) {
		r.workers[id] = now
	}
	if !r.everSeen || now.After(r.lastSeen) {
		r.lastSeen = now
	}
	r.everSeen = true
}

// Snapshot 返回指定时刻 now 与离线判定窗口 offlineAfter 下的只读状态快照。
// 从未见到过 Worker 时，Online 为 false 且 OfflineAlert 恒为 false。
func (r *WorkerRegistry) Snapshot(now time.Time, offlineAfter time.Duration) WorkerStatusSnapshot {
	if r == nil {
		return WorkerStatusSnapshot{LastSeenSec: -1}
	}
	if now.IsZero() {
		now = time.Now()
	}
	if offlineAfter <= 0 {
		offlineAfter = time.Duration(defaultWorkerOfflineSec) * time.Second
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	return r.snapshotLocked(now, offlineAfter)
}

// CheckAlertTransition 计算当前快照并追踪「在线 <-> 离线」状态跃迁：
//   - 从未见过 Worker：返回 ("", snap)
//   - 曾经上线且当前离线：置 wasOffline=true 并返回 ("worker_offline", snap)
//   - 曾经离线且当前恢复在线：重置 wasOffline=false 并返回 ("worker_recovered", snap)
//   - 持续在线：返回 ("", snap)
func (r *WorkerRegistry) CheckAlertTransition(now time.Time, offlineAfter time.Duration) (string, WorkerStatusSnapshot) {
	if r == nil {
		return "", WorkerStatusSnapshot{LastSeenSec: -1}
	}
	if now.IsZero() {
		now = time.Now()
	}
	if offlineAfter <= 0 {
		offlineAfter = time.Duration(defaultWorkerOfflineSec) * time.Second
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	snap := r.snapshotLocked(now, offlineAfter)
	if !snap.EverSeen {
		r.wasOffline = false
		return "", snap
	}
	if snap.OfflineAlert {
		r.wasOffline = true
		return "worker_offline", snap
	}
	if snap.Online && r.wasOffline {
		r.wasOffline = false
		return "worker_recovered", snap
	}
	return "", snap
}

func (r *WorkerRegistry) snapshotLocked(now time.Time, offlineAfter time.Duration) WorkerStatusSnapshot {
	if !r.everSeen {
		return WorkerStatusSnapshot{
			EverSeen:     false,
			Online:       false,
			LastSeenSec:  -1,
			OfflineAlert: false,
		}
	}

	workersCopy := make(map[string]time.Time, len(r.workers))
	active := 0
	for id, seen := range r.workers {
		workersCopy[id] = seen
		if now.Sub(seen) <= offlineAfter {
			active++
		}
	}

	lastSeenSec := int64(now.Sub(r.lastSeen).Seconds())
	if lastSeenSec < 0 {
		lastSeenSec = 0
	}

	online := active > 0
	return WorkerStatusSnapshot{
		EverSeen:      true,
		Online:        online,
		ActiveWorkers: active,
		TotalWorkers:  len(r.workers),
		LastSeen:      r.lastSeen,
		LastSeenSec:   lastSeenSec,
		OfflineAlert:  !online,
		Workers:       workersCopy,
	}
}

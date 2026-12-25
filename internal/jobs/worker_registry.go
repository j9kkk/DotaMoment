package jobs

import (
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultWorkerOfflineSec = 120
	defaultWorkerRegistryID = "default"

	// Worker 能力角色：full（全能）、gpu_record（专注冷录）、compose_only（纯 CPU 合成复用）。
	WorkerCapFull        = "full"
	WorkerCapGPURecord   = "gpu_record"
	WorkerCapComposeOnly = "compose_only"
)

// NormalizeWorkerCapability 将请求头或环境变量中的 Worker 能力角色归一化（未知/空一律归为 full）。
func NormalizeWorkerCapability(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case WorkerCapGPURecord, "gpu", "record":
		return WorkerCapGPURecord
	case WorkerCapComposeOnly, "compose", "cpu":
		return WorkerCapComposeOnly
	default:
		return WorkerCapFull
	}
}

// WorkerInfo 描述单个已注册渲染 Worker 节点的实时观测明细。
type WorkerInfo struct {
	WorkerID        string    `json:"worker_id"`
	NodeID          string    `json:"node_id,omitempty"`
	ProtocolVersion int       `json:"protocol_version,omitempty"`
	Capability      string    `json:"capability"`
	Features        []string  `json:"features,omitempty"`
	Online          bool      `json:"online"`
	FirstSeenAt     time.Time `json:"first_seen_at"`
	LastSeenAt      time.Time `json:"last_seen_at"`
	LastSeenSec     int64     `json:"last_seen_sec"`
	UptimeSec       int64     `json:"uptime_sec"`
	JobsClaimed     int64     `json:"jobs_claimed"`
}

type workerRecord struct {
	firstSeen       time.Time
	lastSeen        time.Time
	jobsClaimed     int64
	capability      string
	nodeID          string
	protocolVersion int
	features        []string
}

// WorkerHasAllFeatures checks whether a worker's declared feature set covers every required feature.
func WorkerHasAllFeatures(workerFeatures, required []string) bool {
	if len(required) == 0 {
		return true
	}
	have := make(map[string]struct{}, len(workerFeatures))
	for _, f := range workerFeatures {
		if trimmed := strings.TrimSpace(f); trimmed != "" {
			have[trimmed] = struct{}{}
		}
	}
	for _, req := range required {
		if trimmed := strings.TrimSpace(req); trimmed != "" {
			if _, ok := have[trimmed]; !ok {
				return false
			}
		}
	}
	return true
}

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

// WorkerRegistry 维护渲染 Worker 的最近存活时间表与节点观测指标。
type WorkerRegistry struct {
	mu         sync.Mutex
	workers    map[string]*workerRecord
	everSeen   bool
	lastSeen   time.Time
	wasOffline bool
}

// NewWorkerRegistry 构造一个空的 Worker 存活注册表。
func NewWorkerRegistry() *WorkerRegistry {
	return &WorkerRegistry{
		workers: make(map[string]*workerRecord),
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
	r.TouchWithCapability(workerID, "", now)
}

// TouchWithCapability 记录来自 Worker 的保活信号并更新其能力角色（capability 为空时保留原值或默认 full）。
func (r *WorkerRegistry) TouchWithCapability(workerID, capability string, now time.Time) {
	r.TouchWithProfile(workerID, capability, "", 0, nil, now)
}

// TouchWithProfile 记录来自 Worker 的保活与协议/节点/特性握手画像。
func (r *WorkerRegistry) TouchWithProfile(workerID, capability, nodeID string, protocolVersion int, features []string, now time.Time) {
	if r == nil {
		return
	}
	if now.IsZero() {
		now = time.Now()
	}
	id := normalizeRegistryWorkerID(workerID)

	r.mu.Lock()
	defer r.mu.Unlock()
	rec := r.touchLocked(id, now)
	r.applyProfileLocked(rec, capability, nodeID, protocolVersion, features)
}

// RecordClaim 记录一次 Worker 成功领取任务并刷新其存活时间。
func (r *WorkerRegistry) RecordClaim(workerID string, now time.Time) {
	r.RecordClaimWithCapability(workerID, "", now)
}

// RecordClaimWithCapability 记录 Worker 领取任务并同步能力角色。
func (r *WorkerRegistry) RecordClaimWithCapability(workerID, capability string, now time.Time) {
	r.RecordClaimWithProfile(workerID, capability, "", 0, nil, now)
}

// RecordClaimWithProfile 记录 Worker 领取任务并同步完整节点与特性画像。
func (r *WorkerRegistry) RecordClaimWithProfile(workerID, capability, nodeID string, protocolVersion int, features []string, now time.Time) {
	if r == nil {
		return
	}
	if now.IsZero() {
		now = time.Now()
	}
	id := normalizeRegistryWorkerID(workerID)

	r.mu.Lock()
	defer r.mu.Unlock()
	rec := r.touchLocked(id, now)
	r.applyProfileLocked(rec, capability, nodeID, protocolVersion, features)
	rec.jobsClaimed++
}

func (r *WorkerRegistry) applyProfileLocked(rec *workerRecord, capability, nodeID string, protocolVersion int, features []string) {
	if strings.TrimSpace(capability) != "" {
		rec.capability = NormalizeWorkerCapability(capability)
	} else if rec.capability == "" {
		rec.capability = WorkerCapFull
	}
	if n := strings.TrimSpace(nodeID); n != "" {
		rec.nodeID = n
	}
	if protocolVersion > 0 {
		rec.protocolVersion = protocolVersion
	}
	if features != nil {
		cp := make([]string, 0, len(features))
		for _, f := range features {
			if trimmed := strings.TrimSpace(f); trimmed != "" {
				cp = append(cp, trimmed)
			}
		}
		sort.Strings(cp)
		rec.features = cp
	}
}

func normalizeRegistryWorkerID(workerID string) string {
	id := ValidWorkerID(workerID)
	if id == "" {
		return defaultWorkerRegistryID
	}
	return id
}

func (r *WorkerRegistry) touchLocked(id string, now time.Time) *workerRecord {
	rec, ok := r.workers[id]
	if !ok {
		rec = &workerRecord{
			firstSeen: now,
			lastSeen:  now,
		}
		r.workers[id] = rec
	} else {
		if now.Before(rec.firstSeen) {
			rec.firstSeen = now
		}
		if now.After(rec.lastSeen) {
			rec.lastSeen = now
		}
	}
	if !r.everSeen || now.After(r.lastSeen) {
		r.lastSeen = now
	}
	r.everSeen = true
	return rec
}

// ListWorkers 返回所有已注册/近期心跳 Worker 节点明细（按在线优先、最近心跳倒序、ID 升序排列）。
func (r *WorkerRegistry) ListWorkers(now time.Time, offlineAfter time.Duration) []WorkerInfo {
	if r == nil {
		return []WorkerInfo{}
	}
	if now.IsZero() {
		now = time.Now()
	}
	if offlineAfter <= 0 {
		offlineAfter = time.Duration(defaultWorkerOfflineSec) * time.Second
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	out := make([]WorkerInfo, 0, len(r.workers))
	for id, rec := range r.workers {
		online := now.Sub(rec.lastSeen) <= offlineAfter
		lastSeenSec := int64(now.Sub(rec.lastSeen).Seconds())
		if lastSeenSec < 0 {
			lastSeenSec = 0
		}
		var uptimeSec int64
		if online {
			uptimeSec = int64(now.Sub(rec.firstSeen).Seconds())
		} else {
			uptimeSec = int64(rec.lastSeen.Sub(rec.firstSeen).Seconds())
		}
		if uptimeSec < 0 {
			uptimeSec = 0
		}
		var feats []string
		if len(rec.features) > 0 {
			feats = append([]string(nil), rec.features...)
		}
		out = append(out, WorkerInfo{
			WorkerID:        id,
			NodeID:          rec.nodeID,
			ProtocolVersion: rec.protocolVersion,
			Capability:      NormalizeWorkerCapability(rec.capability),
			Features:        feats,
			Online:          online,
			FirstSeenAt:     rec.firstSeen.UTC(),
			LastSeenAt:      rec.lastSeen.UTC(),
			LastSeenSec:     lastSeenSec,
			UptimeSec:       uptimeSec,
			JobsClaimed:     rec.jobsClaimed,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Online != out[j].Online {
			return out[i].Online
		}
		if !out[i].LastSeenAt.Equal(out[j].LastSeenAt) {
			return out[i].LastSeenAt.After(out[j].LastSeenAt)
		}
		return out[i].WorkerID < out[j].WorkerID
	})
	return out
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
	for id, rec := range r.workers {
		workersCopy[id] = rec.lastSeen
		if now.Sub(rec.lastSeen) <= offlineAfter {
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

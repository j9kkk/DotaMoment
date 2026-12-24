package obs

import (
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

// DefaultDurationBuckets 是 HTTP 请求耗时的默认直方图桶（秒）。
var DefaultDurationBuckets = []float64{0.01, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 15, 60}

// StageDurationBuckets 是任务阶段耗时（分析/排队/冷录/复用）的默认直方图桶（秒）。
var StageDurationBuckets = []float64{5, 15, 30, 60, 120, 240, 480, 900}

type histData struct {
	buckets []float64
	counts  []uint64
	sum     float64
	total   uint64
}

func newHistData(buckets []float64) *histData {
	b := make([]float64, len(buckets))
	copy(b, buckets)
	return &histData{
		buckets: b,
		counts:  make([]uint64, len(b)),
	}
}

func (h *histData) observe(v float64) {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return
	}
	h.sum += v
	h.total++
	for i, bound := range h.buckets {
		if v <= bound {
			h.counts[i]++
		}
	}
}

// MetricsSnapshot 提供给 Admin 面板 JSON 聚合接口的只读内存指标快照。
type MetricsSnapshot struct {
	OpenDotaRequestsTotal int64            `json:"opendota_requests_total"`
	OpenDota429Total      int64            `json:"opendota_429_total"`
	RateLimitRejected     map[string]int64 `json:"rate_limit_rejected"`
	MasterTapeEvents      map[string]int64 `json:"master_tape_events"`
	FailureCategories     map[string]int64 `json:"failure_categories"`
}

// Metrics 实现零第三方依赖的线程安全 Prometheus Text 0.0.4 指标注册表。
type Metrics struct {
	mu sync.Mutex

	httpRequests map[string]uint64
	httpDuration map[string]*histData
	rateRejected map[string]uint64

	jobsFinished map[string]uint64
	jobFailures  map[string]uint64
	stageDur     map[string]*histData
	masterEvents map[string]uint64

	openDotaReqs    map[string]uint64
	openDotaTotal   int64
	openDota429     int64
	openDotaConsec429 int64
	storageOps      map[string]uint64

	backupSuccessTotal atomic.Int64
	backupFailureTotal atomic.Int64
	backupLastSuccess  atomic.Int64 // unix seconds

	dynamicCollector func(b *strings.Builder)
	onOpenDota429    func(consec int64, endpoint string)
}

// NewMetrics 构造空的线程安全指标注册表。
func NewMetrics() *Metrics {
	return &Metrics{
		httpRequests: make(map[string]uint64),
		httpDuration: make(map[string]*histData),
		rateRejected: make(map[string]uint64),
		jobsFinished: make(map[string]uint64),
		jobFailures:  make(map[string]uint64),
		stageDur:     make(map[string]*histData),
		masterEvents: make(map[string]uint64),
		openDotaReqs: make(map[string]uint64),
		storageOps:   make(map[string]uint64),
	}
}

// SetDynamicCollector 注册抓取 /metrics 时的实时 Gauge 采集回调（队列深度、在线 Worker、磁盘剩余等）。
func (m *Metrics) SetDynamicCollector(fn func(b *strings.Builder)) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.dynamicCollector = fn
	m.mu.Unlock()
}

// SetOpenDota429Callback 注册 OpenDota 触发 429 限流时的回调（供冷却告警联动）。
func (m *Metrics) SetOpenDota429Callback(fn func(consec int64, endpoint string)) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.onOpenDota429 = fn
	m.mu.Unlock()
}

// RecordHTTPRequest 记录单次 HTTP 请求计数与耗时。
func (m *Metrics) RecordHTTPRequest(route, method string, status int, durSec float64) {
	if m == nil {
		return
	}
	route = NormalizeHTTPRoute(route)
	method = strings.ToUpper(strings.TrimSpace(method))
	if method == "" {
		method = "UNKNOWN"
	}
	st := strconv.Itoa(status)
	reqKey := fmt.Sprintf(`route=%q,method=%q,status=%q`, route, method, st)
	durKey := fmt.Sprintf(`route=%q,method=%q`, route, method)

	m.mu.Lock()
	m.httpRequests[reqKey]++
	h, ok := m.httpDuration[durKey]
	if !ok {
		h = newHistData(DefaultDurationBuckets)
		m.httpDuration[durKey] = h
	}
	h.observe(durSec)
	m.mu.Unlock()
}

// IncRateLimitRejected 记录一次被限流拒绝的请求。
func (m *Metrics) IncRateLimitRejected(tier string) {
	if m == nil {
		return
	}
	t := strings.TrimSpace(tier)
	if t == "" {
		t = "unknown"
	}
	m.mu.Lock()
	m.rateRejected[t]++
	m.mu.Unlock()
}

// IncJobFinished 记录任务进入终态（done / failed / cancelled）。
func (m *Metrics) IncJobFinished(status, templateID string, masterReused bool) {
	if m == nil {
		return
	}
	reused := "false"
	if masterReused {
		reused = "true"
	}
	key := fmt.Sprintf(`status=%q,template_id=%q,master_reused=%q`,
		strings.TrimSpace(status), strings.TrimSpace(templateID), reused)
	m.mu.Lock()
	m.jobsFinished[key]++
	m.mu.Unlock()
}

// IncJobFailure 按分类记录失败任务计数。
func (m *Metrics) IncJobFailure(reason string) {
	if m == nil {
		return
	}
	cat := ClassifyFailureReason(reason)
	m.mu.Lock()
	m.jobFailures[cat]++
	m.mu.Unlock()
}

// ObserveStageDuration 记录任务各阶段耗时（analyze / queue_wait / render_cold / render_reuse）。
func (m *Metrics) ObserveStageDuration(stage string, durSec float64) {
	if m == nil || durSec < 0 || math.IsNaN(durSec) || math.IsInf(durSec, 0) {
		return
	}
	s := strings.TrimSpace(stage)
	if s == "" {
		return
	}
	key := fmt.Sprintf(`stage=%q`, s)
	m.mu.Lock()
	h, ok := m.stageDur[key]
	if !ok {
		h = newHistData(StageDurationBuckets)
		m.stageDur[key] = h
	}
	h.observe(durSec)
	m.mu.Unlock()
}

// IncMasterTapeEvent 记录母带命中、未命中、远端同步与无损释放事件。
func (m *Metrics) IncMasterTapeEvent(result string) {
	if m == nil {
		return
	}
	r := strings.TrimSpace(result)
	if r == "" {
		r = "unknown"
	}
	m.mu.Lock()
	m.masterEvents[r]++
	m.mu.Unlock()
}

// RecordOpenDotaRequest 记录 OpenDota 上游调用状态，并在触发 429 时通知回调。
func (m *Metrics) RecordOpenDotaRequest(endpoint string, status int) {
	if m == nil {
		return
	}
	ep := strings.TrimSpace(endpoint)
	if ep == "" {
		ep = "unknown"
	}
	key := fmt.Sprintf(`endpoint=%q,status=%q`, ep, strconv.Itoa(status))

	var cb func(consec int64, endpoint string)
	var consec int64
	m.mu.Lock()
	m.openDotaReqs[key]++
	m.openDotaTotal++
	if status == 429 {
		m.openDota429++
		m.openDotaConsec429++
		consec = m.openDotaConsec429
		cb = m.onOpenDota429
	} else if status >= 200 && status < 400 {
		m.openDotaConsec429 = 0
	}
	m.mu.Unlock()

	if cb != nil {
		cb(consec, ep)
	}
}

// IncStorageOp 记录存储操作（put / delete / presign_put / presign_get）。
func (m *Metrics) IncStorageOp(backend, op, result string) {
	if m == nil {
		return
	}
	key := fmt.Sprintf(`backend=%q,op=%q,result=%q`,
		strings.TrimSpace(backend), strings.TrimSpace(op), strings.TrimSpace(result))
	m.mu.Lock()
	m.storageOps[key]++
	m.mu.Unlock()
}

// RecordBackupResult 记录一次 SQLite 在线热备结果。
func (m *Metrics) RecordBackupResult(ok bool, completedUnix int64) {
	if m == nil {
		return
	}
	if ok {
		m.backupSuccessTotal.Add(1)
		if completedUnix > 0 {
			m.backupLastSuccess.Store(completedUnix)
		}
	} else {
		m.backupFailureTotal.Add(1)
	}
}

// Snapshot 返回进程内指标的轻量结构化副本（供 Admin API 展示）。
func (m *Metrics) Snapshot() MetricsSnapshot {
	snap := MetricsSnapshot{
		RateLimitRejected: make(map[string]int64),
		MasterTapeEvents:  make(map[string]int64),
		FailureCategories: make(map[string]int64),
	}
	if m == nil {
		return snap
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	snap.OpenDotaRequestsTotal = m.openDotaTotal
	snap.OpenDota429Total = m.openDota429
	for k, v := range m.rateRejected {
		snap.RateLimitRejected[k] = int64(v)
	}
	for k, v := range m.masterEvents {
		snap.MasterTapeEvents[k] = int64(v)
	}
	for k, v := range m.jobFailures {
		snap.FailureCategories[k] = int64(v)
	}
	return snap
}

// WritePrometheus 按 Prometheus Text Exposition Format 0.0.4 输出所有指标。
func (m *Metrics) WritePrometheus(w io.Writer) error {
	if m == nil {
		return nil
	}
	var b strings.Builder

	m.mu.Lock()
	dyn := m.dynamicCollector

	writeCounterMap(&b, "dotamoment_http_requests_total",
		"Total HTTP requests handled by DotaMoment control plane.", m.httpRequests, true)
	writeHistogramMap(&b, "dotamoment_http_request_duration_seconds",
		"HTTP request latency distribution in seconds.", m.httpDuration)

	rateMap := make(map[string]uint64, len(m.rateRejected))
	for k, v := range m.rateRejected {
		rateMap[fmt.Sprintf(`tier=%q`, k)] = v
	}
	writeCounterMap(&b, "dotamoment_rate_limit_rejected_total",
		"Total requests rejected by per-IP rate limiter.", rateMap, true)

	writeCounterMap(&b, "dotamoment_jobs_finished_total",
		"Total jobs reaching terminal status.", m.jobsFinished, true)

	failMap := make(map[string]uint64, len(m.jobFailures))
	for k, v := range m.jobFailures {
		failMap[fmt.Sprintf(`category=%q`, k)] = v
	}
	writeCounterMap(&b, "dotamoment_job_failures_total",
		"Total job failures grouped by normalized failure category.", failMap, true)

	writeHistogramMap(&b, "dotamoment_stage_duration_seconds",
		"Job pipeline stage duration in seconds.", m.stageDur)

	masterMap := make(map[string]uint64, len(m.masterEvents))
	for k, v := range m.masterEvents {
		masterMap[fmt.Sprintf(`result=%q`, k)] = v
	}
	writeCounterMap(&b, "dotamoment_master_tape_events_total",
		"Master tape cache and sync events.", masterMap, true)

	writeCounterMap(&b, "dotamoment_opendota_requests_total",
		"Upstream OpenDota API requests grouped by endpoint and status.", m.openDotaReqs, true)
	writeCounterMap(&b, "dotamoment_storage_ops_total",
		"Media storage operations grouped by backend, op and result.", m.storageOps, true)
	m.mu.Unlock()

	// Backup counters & timestamp gauge
	b.WriteString("# HELP dotamoment_backup_runs_total Total SQLite online backup runs by result.\n")
	b.WriteString("# TYPE dotamoment_backup_runs_total counter\n")
	fmt.Fprintf(&b, "dotamoment_backup_runs_total{result=\"ok\"} %d\n", m.backupSuccessTotal.Load())
	fmt.Fprintf(&b, "dotamoment_backup_runs_total{result=\"error\"} %d\n", m.backupFailureTotal.Load())
	b.WriteString("# HELP dotamoment_backup_last_success_timestamp_seconds Unix timestamp of last successful SQLite backup.\n")
	b.WriteString("# TYPE dotamoment_backup_last_success_timestamp_seconds gauge\n")
	fmt.Fprintf(&b, "dotamoment_backup_last_success_timestamp_seconds %d\n", m.backupLastSuccess.Load())

	if dyn != nil {
		dyn(&b)
	}

	_, err := io.WriteString(w, b.String())
	return err
}

func writeCounterMap(b *strings.Builder, name, help string, data map[string]uint64, hasLabels bool) {
	fmt.Fprintf(b, "# HELP %s %s\n", name, help)
	fmt.Fprintf(b, "# TYPE %s counter\n", name)
	if len(data) == 0 {
		return
	}
	keys := make([]string, 0, len(data))
	for k := range data {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if hasLabels && k != "" {
			fmt.Fprintf(b, "%s{%s} %d\n", name, k, data[k])
		} else {
			fmt.Fprintf(b, "%s %d\n", name, data[k])
		}
	}
}

func writeHistogramMap(b *strings.Builder, name, help string, data map[string]*histData) {
	fmt.Fprintf(b, "# HELP %s %s\n", name, help)
	fmt.Fprintf(b, "# TYPE %s histogram\n", name)
	if len(data) == 0 {
		return
	}
	keys := make([]string, 0, len(data))
	for k := range data {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		h := data[k]
		prefix := ""
		if k != "" {
			prefix = k + ","
		}
		for i, bound := range h.buckets {
			fmt.Fprintf(b, "%s_bucket{%sle=%q} %d\n", name, prefix, strconv.FormatFloat(bound, 'f', -1, 64), h.counts[i])
		}
		fmt.Fprintf(b, "%s_bucket{%sle=\"+Inf\"} %d\n", name, prefix, h.total)
		if k != "" {
			fmt.Fprintf(b, "%s_sum{%s} %s\n", name, k, strconv.FormatFloat(h.sum, 'f', 6, 64))
			fmt.Fprintf(b, "%s_count{%s} %d\n", name, k, h.total)
		} else {
			fmt.Fprintf(b, "%s_sum %s\n", name, strconv.FormatFloat(h.sum, 'f', 6, 64))
			fmt.Fprintf(b, "%s_count %d\n", name, h.total)
		}
	}
}

// ClassifyFailureReason 将任务失败原因归一化为低基数分类标签（用于指标与故障统计）。
func ClassifyFailureReason(reason string) string {
	s := strings.ToLower(strings.TrimSpace(reason))
	if s == "" {
		return "other"
	}
	switch {
	case strings.Contains(s, "vconsole") || strings.Contains(s, "回放控制通道") || strings.Contains(s, "broken pipe"):
		return "vconsole"
	case strings.Contains(s, "dota") || strings.Contains(s, "回放引擎") || strings.Contains(s, "启动失败"):
		return "dota_launch"
	case strings.Contains(s, "opendota") || strings.Contains(s, "回放") && (strings.Contains(s, "拉取") || strings.Contains(s, "下载") || strings.Contains(s, "过期")):
		return "replay_fetch"
	case strings.Contains(s, "ffmpeg") || strings.Contains(s, "合成") || strings.Contains(s, "编码") || strings.Contains(s, "templateerror"):
		return "ffmpeg"
	case strings.Contains(s, "租约") || strings.Contains(s, "心跳超时") || strings.Contains(s, "lease") || strings.Contains(s, "timeout") || strings.Contains(s, "超时"):
		return "lease_timeout"
	case strings.Contains(s, "取消") || strings.Contains(s, "终止") || strings.Contains(s, "cancel"):
		return "cancelled"
	default:
		return "other"
	}
}

// NormalizeHTTPRoute 将动态路径参数归一化为低基数路由标签，防止 Prometheus label 爆炸。
func NormalizeHTTPRoute(path string) string {
	p := strings.TrimSpace(path)
	if p == "" || p == "/" {
		return "/"
	}
	switch {
	case p == "/healthz" || p == "/readyz" || p == "/metrics":
		return p
	case strings.HasPrefix(p, "/assets/"):
		return "/assets/*"
	case strings.HasPrefix(p, "/share/"):
		return "/share/:id"
	case strings.HasPrefix(p, "/api/jobs/batch"):
		return p
	case strings.HasPrefix(p, "/api/jobs/"):
		parts := strings.Split(strings.TrimPrefix(p, "/api/jobs/"), "/")
		if len(parts) == 1 {
			return "/api/jobs/:id"
		}
		return "/api/jobs/:id/" + parts[1]
	case strings.HasPrefix(p, "/api/matches/"):
		parts := strings.Split(strings.TrimPrefix(p, "/api/matches/"), "/")
		if len(parts) >= 2 {
			return "/api/matches/:id/" + strings.Join(parts[1:], "/")
		}
		return "/api/matches/:id"
	case strings.HasPrefix(p, "/api/players/"):
		parts := strings.Split(strings.TrimPrefix(p, "/api/players/"), "/")
		if len(parts) >= 2 {
			return "/api/players/:id/" + parts[1]
		}
		return "/api/players/:id"
	case strings.HasPrefix(p, "/api/templates/"):
		parts := strings.Split(strings.TrimPrefix(p, "/api/templates/"), "/")
		if len(parts) >= 2 {
			return "/api/templates/:id/" + parts[1]
		}
		return "/api/templates/:id"
	case strings.HasPrefix(p, "/api/worker/jobs/"):
		parts := strings.Split(strings.TrimPrefix(p, "/api/worker/jobs/"), "/")
		if len(parts) >= 2 {
			return "/api/worker/jobs/:id/" + parts[1]
		}
		return "/api/worker/jobs/:id"
	case strings.HasPrefix(p, "/api/worker/masters/"):
		parts := strings.Split(strings.TrimPrefix(p, "/api/worker/masters/"), "/")
		if len(parts) == 1 {
			return "/api/worker/masters/" + parts[0]
		}
		return "/api/worker/masters/:match/:steam32/" + parts[len(parts)-1]
	case strings.HasPrefix(p, "/api/assets/"):
		parts := strings.Split(strings.TrimPrefix(p, "/api/assets/"), "/")
		if len(parts) >= 1 {
			return "/api/assets/" + parts[0] + "/:name"
		}
		return "/api/assets/*"
	case strings.HasPrefix(p, "/api/me/presets/"):
		return "/api/me/presets/:id"
	case strings.HasPrefix(p, "/api/me/watch/alerts/"):
		return "/api/me/watch/alerts/:id/dismiss"
	case strings.HasPrefix(p, "/api/admin/"):
		parts := strings.Split(strings.TrimPrefix(p, "/api/admin/"), "/")
		if len(parts) >= 2 && (parts[0] == "users" || parts[0] == "orders") {
			return "/api/admin/" + parts[0] + "/:id"
		}
		return p
	case strings.HasPrefix(p, "/api/"):
		return p
	default:
		return "/spa"
	}
}

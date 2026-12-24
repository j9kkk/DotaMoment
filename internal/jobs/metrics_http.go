package jobs

import (
	"crypto/subtle"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/j9kkk/dotamoment/internal/auth"
	"github.com/j9kkk/dotamoment/internal/obs"
)

// MetricsTokenFromEnv 读取可选的 METRICS_TOKEN（用于保护 GET /metrics）。
func MetricsTokenFromEnv() string {
	return strings.TrimSpace(os.Getenv("METRICS_TOKEN"))
}

// AdminMetricsSummary 是 GET /api/admin/metrics/summary 返回的 24h 性能与运维摘要。
type AdminMetricsSummary struct {
	WindowHours           int                 `json:"window_hours"`
	QueueDepth            map[string]int      `json:"queue_depth"`
	Jobs24hDone           int                 `json:"jobs_24h_done"`
	Jobs24hFailed         int                 `json:"jobs_24h_failed"`
	Jobs24hCancelled      int                 `json:"jobs_24h_cancelled"`
	MasterHitRatePct      float64             `json:"master_hit_rate_pct"`
	MasterHits24h         int                 `json:"master_hits_24h"`
	MasterMisses24h       int                 `json:"master_misses_24h"`
	MedianAnalyzeSec      int                 `json:"median_analyze_sec"`
	MedianRenderColdSec   int                 `json:"median_render_cold_sec"`
	MedianRenderReuseSec  int                 `json:"median_render_reuse_sec"`
	FailureBreakdown24h   map[string]int      `json:"failure_breakdown_24h"`
	DiskFreeBytes         uint64              `json:"disk_free_bytes"`
	WorkersByCapability   map[string]int      `json:"workers_by_capability"`
	ProcessMetrics        obs.MetricsSnapshot `json:"process_metrics"`
	Backup                BackupStatus        `json:"backup"`
	GeneratedAt           time.Time           `json:"generated_at"`
}

func (s *Server) metrics() *obs.Metrics {
	if s.Metrics == nil {
		s.Metrics = obs.NewMetrics()
	}
	return s.Metrics
}

func (s *Server) authorizeMetrics(r *http.Request) bool {
	expected := strings.TrimSpace(s.MetricsToken)
	if expected == "" {
		return true
	}
	authHdr := strings.TrimSpace(r.Header.Get("Authorization"))
	const prefix = "Bearer "
	if len(authHdr) <= len(prefix) || !strings.EqualFold(authHdr[:len(prefix)], prefix) {
		return false
	}
	got := []byte(strings.TrimSpace(authHdr[len(prefix):]))
	return len(got) > 0 && subtle.ConstantTimeCompare(got, []byte(expected)) == 1
}

func (s *Server) authorizeAdminOps(r *http.Request) bool {
	if !s.AuthEnabled {
		return true
	}
	if s.AdminDevOpen {
		return true
	}
	return auth.IdentityFromContext(r.Context()).IsAdmin()
}

func (s *Server) handleMetrics(w http.ResponseWriter, r *http.Request) {
	if !s.authorizeMetrics(r) {
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeErr(w, http.StatusUnauthorized, "metrics 未授权")
		return
	}
	m := s.metrics()
	m.SetDynamicCollector(func(b *strings.Builder) {
		s.collectDynamicMetrics(b)
	})
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = m.WritePrometheus(w)
}

func (s *Server) collectDynamicMetrics(b *strings.Builder) {
	if s.Store != nil {
		depths := s.queryQueueDepth()
		b.WriteString("# HELP dotamoment_queue_depth Current number of jobs grouped by status.\n")
		b.WriteString("# TYPE dotamoment_queue_depth gauge\n")
		for _, st := range []string{StatusAnalyzing, StatusReadyToRender, StatusRendering, StatusDone, StatusFailed, StatusCancelled} {
			fmt.Fprintf(b, "dotamoment_queue_depth{status=%q} %d\n", st, depths[st])
		}
		if freeBytes, err := diskFreeBytes(s.Store.DataDir()); err == nil {
			b.WriteString("# HELP dotamoment_disk_free_bytes Available disk space in bytes on DATA_DIR.\n")
			b.WriteString("# TYPE dotamoment_disk_free_bytes gauge\n")
			fmt.Fprintf(b, "dotamoment_disk_free_bytes %d\n", freeBytes)
		}
	}
	if s.Workers != nil {
		byCap := s.countOnlineWorkersByCapability()
		b.WriteString("# HELP dotamoment_worker_online Currently online render workers grouped by capability.\n")
		b.WriteString("# TYPE dotamoment_worker_online gauge\n")
		for _, capName := range []string{WorkerCapFull, WorkerCapGPURecord, WorkerCapComposeOnly} {
			fmt.Fprintf(b, "dotamoment_worker_online{capability=%q} %d\n", capName, byCap[capName])
		}
	}
}

func (s *Server) queryQueueDepth() map[string]int {
	res := map[string]int{
		StatusAnalyzing:     0,
		StatusReadyToRender: 0,
		StatusRendering:     0,
		StatusDone:          0,
		StatusFailed:        0,
		StatusCancelled:     0,
	}
	if s.Store == nil || s.Store.DB() == nil {
		return res
	}
	rows, err := s.Store.DB().Query(`SELECT status, COUNT(*) FROM jobs GROUP BY status`)
	if err != nil {
		return res
	}
	defer rows.Close()
	for rows.Next() {
		var st string
		var cnt int
		if err := rows.Scan(&st, &cnt); err == nil {
			res[st] = cnt
		}
	}
	return res
}

func (s *Server) countOnlineWorkersByCapability() map[string]int {
	out := map[string]int{
		WorkerCapFull:        0,
		WorkerCapGPURecord:   0,
		WorkerCapComposeOnly: 0,
	}
	if s.Workers == nil {
		return out
	}
	for _, w := range s.Workers.ListWorkers(time.Now(), s.workerOfflineWindow()) {
		if !w.Online {
			continue
		}
		capName := NormalizeWorkerCapability(w.Capability)
		out[capName]++
	}
	return out
}

func (s *Server) handleAdminMetricsSummary(w http.ResponseWriter, r *http.Request) {
	if !s.authorizeAdminOps(r) {
		writeErr(w, http.StatusForbidden, "需要管理员权限")
		return
	}
	now := time.Now().UTC()
	since := now.Add(-24 * time.Hour).Unix()

	summary := AdminMetricsSummary{
		WindowHours:         24,
		QueueDepth:          s.queryQueueDepth(),
		FailureBreakdown24h: make(map[string]int),
		WorkersByCapability: s.countOnlineWorkersByCapability(),
		ProcessMetrics:      s.metrics().Snapshot(),
		Backup:              s.Backuper.Status(),
		GeneratedAt:         now,
	}
	if s.Store != nil {
		if freeBytes, err := diskFreeBytes(s.Store.DataDir()); err == nil {
			summary.DiskFreeBytes = freeBytes
		}
		if s.Store.DB() != nil {
			rows, err := s.Store.DB().Query(`
				SELECT status, master_reused, error, created_at, ready_at, render_started_at, finished_at
				FROM jobs
				WHERE created_at >= ?
			`, since)
			if err == nil {
				var analyzeSamples, coldSamples, reuseSamples []int
				for rows.Next() {
					var (
						status, errMsg                       string
						masterReused                         int
						createdAt, readyAt, started, finished int64
					)
					if scanErr := rows.Scan(&status, &masterReused, &errMsg, &createdAt, &readyAt, &started, &finished); scanErr != nil {
						continue
					}
					switch status {
					case StatusDone:
						summary.Jobs24hDone++
						if masterReused != 0 {
							summary.MasterHits24h++
						} else {
							summary.MasterMisses24h++
						}
						if readyAt > createdAt && createdAt > 0 {
							analyzeSamples = append(analyzeSamples, int(readyAt-createdAt))
						}
						if finished > started && started > 0 {
							d := int(finished - started)
							if masterReused != 0 {
								reuseSamples = append(reuseSamples, d)
							} else {
								coldSamples = append(coldSamples, d)
							}
						}
					case StatusFailed:
						summary.Jobs24hFailed++
						cat := obs.ClassifyFailureReason(errMsg)
						summary.FailureBreakdown24h[cat]++
					case StatusCancelled:
						summary.Jobs24hCancelled++
					}
				}
				rows.Close()

				if totalDone := summary.MasterHits24h + summary.MasterMisses24h; totalDone > 0 {
					summary.MasterHitRatePct = float64(summary.MasterHits24h*1000/totalDone) / 10.0
				}
				summary.MedianAnalyzeSec = medianIntSlice(analyzeSamples)
				summary.MedianRenderColdSec = medianIntSlice(coldSamples)
				summary.MedianRenderReuseSec = medianIntSlice(reuseSamples)
			}
		}
	}

	writeJSON(w, http.StatusOK, summary)
}

func (s *Server) handleAdminBackupNow(w http.ResponseWriter, r *http.Request) {
	if !s.authorizeAdminOps(r) {
		writeErr(w, http.StatusForbidden, "需要管理员权限")
		return
	}
	if s.Backuper == nil {
		writeErr(w, http.StatusServiceUnavailable, "数据库热备服务未初始化")
		return
	}
	res, err := s.Backuper.RunOnce(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "在线热备失败: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"local_path":   res.LocalPath,
		"s3_key":       res.S3Key,
		"size_bytes":   res.SizeBytes,
		"pruned_files": res.PrunedFiles,
		"duration_ms":  res.Duration.Milliseconds(),
		"status":       s.Backuper.Status(),
	})
}

func medianIntSlice(vals []int) int {
	n := len(vals)
	if n == 0 {
		return 0
	}
	cp := make([]int, n)
	copy(cp, vals)
	sort.Ints(cp)
	if n%2 == 1 {
		return cp[n/2]
	}
	return (cp[n/2-1] + cp[n/2]) / 2
}

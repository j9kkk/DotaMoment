package jobs

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/j9kkk/dotamoment/internal/analyzer"
	"github.com/j9kkk/dotamoment/internal/obs"
)

func TestMetricsEndpoint_OpenAndBearerAuthAndDynamicGauges(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	if _, err := store.Create("m-job-1", 9101, 1001, DefaultTemplateID); err != nil {
		t.Fatalf("create job: %v", err)
	}

	srv := NewServer(store, func() []byte { return []byte("ok") })
	srv.Metrics = obs.NewMetrics()
	srv.MetricsToken = "prom-secret-123"
	srv.Workers.TouchWithCapability("gpu-1", WorkerCapGPURecord, time.Now())
	srv.Workers.TouchWithCapability("cpu-1", WorkerCapComposeOnly, time.Now())

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 先触发一个普通 API 请求，确认 HTTP 指标被统计。
	resp, err := http.Get(ts.URL + "/healthz")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("healthz failed: resp=%v err=%v", resp, err)
	}
	resp.Body.Close()

	// 未带 Token 请求 /metrics 应返回 401。
	resp, err = http.Get(ts.URL + "/metrics")
	if err != nil {
		t.Fatalf("get metrics unauth: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for missing metrics token, got %d", resp.StatusCode)
	}

	// 携带合法 Bearer Token 获取 Prometheus 文本指标。
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/metrics", nil)
	req.Header.Set("Authorization", "Bearer prom-secret-123")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("get metrics auth: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for authorized metrics, got %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "text/plain") {
		t.Fatalf("unexpected content-type: %q", ct)
	}

	buf := make([]byte, 32*1024)
	n, _ := resp.Body.Read(buf)
	body := string(buf[:n])
	for _, want := range []string{
		`dotamoment_http_requests_total{route="/healthz",method="GET",status="200"}`,
		`dotamoment_queue_depth{status="analyzing"} 1`,
		`dotamoment_worker_online{capability="gpu_record"} 1`,
		`dotamoment_worker_online{capability="compose_only"} 1`,
		`dotamoment_disk_free_bytes `,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("metrics response missing %q\nbody:\n%s", want, body)
		}
	}
}

func TestAdminMetricsSummaryAndManualBackup(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	if _, err := store.Create("sum-1", 9201, 2001, DefaultTemplateID); err != nil {
		t.Fatalf("create sum-1: %v", err)
	}
	if err := store.SetReadyToRender("sum-1", &analyzer.Highlights{}, "/tmp/a.dem"); err != nil {
		t.Fatalf("ready sum-1: %v", err)
	}
	if _, err := store.ClaimNextWithWorkerID("gpu-1"); err != nil {
		t.Fatalf("claim sum-1: %v", err)
	}
	reusedTrue := true
	if err := store.FinishWithResultMeta("sum-1", "gpu-1", StatusDone, "", "outputs/sum-1.mp4", "", "", &reusedTrue); err != nil {
		t.Fatalf("finish sum-1: %v", err)
	}

	srv := NewServer(store, func() []byte { return []byte("ok") })
	srv.Metrics = obs.NewMetrics()
	srv.Backuper = NewDBBackuper(store, DefaultBackupConfig(), nil, nil)
	srv.AuthEnabled = false

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 手动触发在线热备。
	resp, err := http.Post(ts.URL+"/api/admin/backup", "application/json", nil)
	if err != nil {
		t.Fatalf("post backup: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on manual backup, got %d", resp.StatusCode)
	}

	// 读取 24h 性能摘要。
	sResp, err := http.Get(ts.URL + "/api/admin/metrics/summary")
	if err != nil {
		t.Fatalf("get summary: %v", err)
	}
	defer sResp.Body.Close()
	if sResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on summary, got %d", sResp.StatusCode)
	}
	var summary AdminMetricsSummary
	if err := json.NewDecoder(sResp.Body).Decode(&summary); err != nil {
		t.Fatalf("decode summary: %v", err)
	}
	if summary.Jobs24hDone != 1 || summary.MasterHits24h != 1 || summary.MasterHitRatePct != 100 {
		t.Fatalf("unexpected 24h summary: %+v", summary)
	}
	if summary.Backup.TotalSuccess != 1 {
		t.Fatalf("expected backup success count 1, got %+v", summary.Backup)
	}
}

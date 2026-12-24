package obs

import (
	"bytes"
	"strings"
	"testing"
)

func TestMetrics_WritePrometheusAndClassification(t *testing.T) {
	m := NewMetrics()

	m.RecordHTTPRequest("/api/jobs/abc123/video", "GET", 200, 0.12)
	m.RecordHTTPRequest("/api/jobs/def456/video", "GET", 200, 0.35)
	m.IncRateLimitRejected("write")
	m.IncJobFinished("done", "cinema-combat-16x9", true)
	m.IncJobFailure("回放控制通道连接异常，请重试本任务")
	m.IncJobFailure("FFmpeg 合成失败")
	m.ObserveStageDuration("render_reuse", 28.5)
	m.IncMasterTapeEvent("hit")

	var got429Consec int64
	m.SetOpenDota429Callback(func(consec int64, _ string) {
		got429Consec = consec
	})
	m.RecordOpenDotaRequest("matches", 429)
	m.RecordOpenDotaRequest("matches", 429)
	if got429Consec != 2 {
		t.Fatalf("expected consecutive 429 count 2, got %d", got429Consec)
	}
	m.RecordOpenDotaRequest("matches", 200)
	m.IncStorageOp("s3", "put", "ok")
	m.RecordBackupResult(true, 1766545200)

	m.SetDynamicCollector(func(b *strings.Builder) {
		b.WriteString("# TYPE dotamoment_queue_depth gauge\n")
		b.WriteString("dotamoment_queue_depth{status=\"ready_to_render\"} 3\n")
	})

	var buf bytes.Buffer
	if err := m.WritePrometheus(&buf); err != nil {
		t.Fatalf("WritePrometheus: %v", err)
	}
	out := buf.String()

	for _, want := range []string{
		`dotamoment_http_requests_total{route="/api/jobs/:id/video",method="GET",status="200"} 2`,
		`dotamoment_http_request_duration_seconds_count{route="/api/jobs/:id/video",method="GET"} 2`,
		`dotamoment_rate_limit_rejected_total{tier="write"} 1`,
		`dotamoment_jobs_finished_total{status="done",template_id="cinema-combat-16x9",master_reused="true"} 1`,
		`dotamoment_job_failures_total{category="vconsole"} 1`,
		`dotamoment_job_failures_total{category="ffmpeg"} 1`,
		`dotamoment_stage_duration_seconds_count{stage="render_reuse"} 1`,
		`dotamoment_master_tape_events_total{result="hit"} 1`,
		`dotamoment_opendota_requests_total{endpoint="matches",status="429"} 2`,
		`dotamoment_storage_ops_total{backend="s3",op="put",result="ok"} 1`,
		`dotamoment_backup_runs_total{result="ok"} 1`,
		`dotamoment_backup_last_success_timestamp_seconds 1766545200`,
		`dotamoment_queue_depth{status="ready_to_render"} 3`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("prometheus output missing %q\nfull output:\n%s", want, out)
		}
	}

	snap := m.Snapshot()
	if snap.OpenDota429Total != 2 || snap.OpenDotaRequestsTotal != 3 {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}
	if snap.FailureCategories["vconsole"] != 1 || snap.MasterTapeEvents["hit"] != 1 {
		t.Fatalf("unexpected snapshot categories: %+v", snap)
	}
}

func TestNormalizeHTTPRoute(t *testing.T) {
	cases := map[string]string{
		"/api/jobs/deadbeef1234/cover":           "/api/jobs/:id/cover",
		"/api/matches/9118867283/preview/status": "/api/matches/:id/preview/status",
		"/api/players/172287252/recent-matches":  "/api/players/:id/recent-matches",
		"/api/worker/jobs/abc/release":           "/api/worker/jobs/:id/release",
		"/share/abcd1234":                        "/share/:id",
		"/metrics":                               "/metrics",
	}
	for in, want := range cases {
		if got := NormalizeHTTPRoute(in); got != want {
			t.Errorf("NormalizeHTTPRoute(%q) = %q, want %q", in, got, want)
		}
	}
}

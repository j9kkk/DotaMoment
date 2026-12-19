package obs

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestInitLoggerFromEnvAndFormats(t *testing.T) {
	t.Run("json format and debug level", func(t *testing.T) {
		var buf bytes.Buffer
		l := NewLogger(&buf, "json", "debug")
		l.Debug("hello debug", "k", "v")

		var entry map[string]any
		if err := json.Unmarshal(buf.Bytes(), &entry); err != nil {
			t.Fatalf("expected json log line, got %q: %v", buf.String(), err)
		}
		if entry["msg"] != "hello debug" || entry["level"] != "DEBUG" || entry["k"] != "v" {
			t.Fatalf("unexpected json log entry: %#v", entry)
		}
	})

	t.Run("text format and info level filters debug", func(t *testing.T) {
		var buf bytes.Buffer
		l := NewLogger(&buf, "text", "info")
		l.Debug("hidden")
		l.Info("visible", "n", 42)
		out := buf.String()
		if strings.Contains(out, "hidden") {
			t.Fatalf("debug should be filtered at info level, got %q", out)
		}
		if !strings.Contains(out, "visible") || !strings.Contains(out, "n=42") {
			t.Fatalf("expected info log in text output, got %q", out)
		}
	})

	t.Run("InitLoggerFromEnv sets default", func(t *testing.T) {
		prev := slog.Default()
		defer slog.SetDefault(prev)

		t.Setenv("LOG_FORMAT", "json")
		t.Setenv("LOG_LEVEL", "warn")
		l := InitLoggerFromEnv()
		if l == nil {
			t.Fatal("InitLoggerFromEnv returned nil")
		}
		if slog.Default() != l {
			t.Fatal("InitLoggerFromEnv did not set slog.Default()")
		}
		if ParseLevel("warning") != slog.LevelWarn || ParseLevel("error") != slog.LevelError || ParseLevel("bad") != slog.LevelInfo {
			t.Fatal("ParseLevel returned unexpected level")
		}
	})
}

func TestAlertConfigFromEnv(t *testing.T) {
	t.Setenv("ALERT_WEBHOOK_URL", "  https://hooks.example.com/abc  ")
	t.Setenv("ALERT_WEBHOOK_FORMAT", "FEISHU")
	t.Setenv("ALERT_COOLDOWN_SEC", "120")
	t.Setenv("ALERT_CONSECUTIVE_FAILURES", "5")

	cfg := AlertConfigFromEnv()
	if cfg.WebhookURL != "https://hooks.example.com/abc" {
		t.Fatalf("unexpected WebhookURL: %q", cfg.WebhookURL)
	}
	if cfg.Format != AlertFormatFeishu {
		t.Fatalf("unexpected Format: %q", cfg.Format)
	}
	if cfg.Cooldown != 120*time.Second {
		t.Fatalf("unexpected Cooldown: %v", cfg.Cooldown)
	}
	if cfg.ConsecutiveFailures != 5 {
		t.Fatalf("unexpected ConsecutiveFailures: %d", cfg.ConsecutiveFailures)
	}

	// 非法值回退默认值
	t.Setenv("ALERT_WEBHOOK_URL", "")
	t.Setenv("ALERT_WEBHOOK_FORMAT", "unknown")
	t.Setenv("ALERT_COOLDOWN_SEC", "-5")
	t.Setenv("ALERT_CONSECUTIVE_FAILURES", "0")
	defCfg := AlertConfigFromEnv()
	if defCfg.Format != AlertFormatGeneric || defCfg.Cooldown != 600*time.Second || defCfg.ConsecutiveFailures != 3 {
		t.Fatalf("invalid env should fallback to defaults, got %+v", defCfg)
	}
}

func TestAlerterPayloads(t *testing.T) {
	fixedTime := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name   string
		format string
		verify func(t *testing.T, body map[string]any)
	}{
		{
			name:   "generic payload",
			format: AlertFormatGeneric,
			verify: func(t *testing.T, body map[string]any) {
				if body["event"] != "worker_offline" {
					t.Fatalf("unexpected event: %#v", body["event"])
				}
				if body["severity"] != "critical" {
					t.Fatalf("unexpected severity: %#v", body["severity"])
				}
				if body["title"] != "Worker 离线" {
					t.Fatalf("unexpected title: %#v", body["title"])
				}
				if body["message"] != "超过 120s 未收到心跳" {
					t.Fatalf("unexpected message: %#v", body["message"])
				}
				if body["timestamp"] != "2026-05-01T12:00:00Z" {
					t.Fatalf("unexpected timestamp: %#v", body["timestamp"])
				}
				meta, ok := body["meta"].(map[string]any)
				if !ok || meta["worker"] != "gpu-1" {
					t.Fatalf("unexpected meta: %#v", body["meta"])
				}
			},
		},
		{
			name:   "feishu payload",
			format: AlertFormatFeishu,
			verify: func(t *testing.T, body map[string]any) {
				if body["msg_type"] != "text" {
					t.Fatalf("expected feishu msg_type=text, got %#v", body)
				}
				content, ok := body["content"].(map[string]any)
				if !ok {
					t.Fatalf("missing feishu content object: %#v", body)
				}
				text, _ := content["text"].(string)
				for _, want := range []string{"[CRITICAL] Worker 离线", "超过 120s 未收到心跳", "event=worker_offline", "worker=gpu-1"} {
					if !strings.Contains(text, want) {
						t.Fatalf("feishu text %q missing %q", text, want)
					}
				}
			},
		},
		{
			name:   "wecom payload",
			format: AlertFormatWeCom,
			verify: func(t *testing.T, body map[string]any) {
				if body["msgtype"] != "text" {
					t.Fatalf("expected wecom msgtype=text, got %#v", body)
				}
				textObj, ok := body["text"].(map[string]any)
				if !ok {
					t.Fatalf("missing wecom text object: %#v", body)
				}
				content, _ := textObj["content"].(string)
				for _, want := range []string{"[CRITICAL] Worker 离线", "超过 120s 未收到心跳", "event=worker_offline", "worker=gpu-1"} {
					if !strings.Contains(content, want) {
						t.Fatalf("wecom content %q missing %q", content, want)
					}
				}
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var (
				mu          sync.Mutex
				gotBody     []byte
				gotCT       string
				gotReqCount int
			)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				mu.Lock()
				gotBody = b
				gotCT = r.Header.Get("Content-Type")
				gotReqCount++
				mu.Unlock()
				w.WriteHeader(http.StatusOK)
			}))
			defer srv.Close()

			alerter := NewAlerter(AlertConfig{
				WebhookURL: srv.URL,
				Format:     tc.format,
				Cooldown:   time.Minute,
				Timeout:    2 * time.Second,
			})
			alerter.nowFunc = func() time.Time { return fixedTime }

			sent := alerter.Notify(context.Background(), "worker_offline", "critical", "Worker 离线", "超过 120s 未收到心跳", map[string]any{"worker": "gpu-1"})
			if !sent {
				t.Fatal("expected Notify to dispatch webhook")
			}
			alerter.Wait()

			mu.Lock()
			defer mu.Unlock()
			if gotReqCount != 1 {
				t.Fatalf("expected 1 webhook request, got %d", gotReqCount)
			}
			if !strings.HasPrefix(gotCT, "application/json") {
				t.Fatalf("expected json Content-Type, got %q", gotCT)
			}
			var decoded map[string]any
			if err := json.Unmarshal(gotBody, &decoded); err != nil {
				t.Fatalf("invalid json payload %q: %v", string(gotBody), err)
			}
			tc.verify(t, decoded)
		})
	}
}

func TestAlerterCooldownDedupAndIsolation(t *testing.T) {
	var count atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	now := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	var nowMu sync.Mutex
	alerter := NewAlerter(AlertConfig{
		WebhookURL: srv.URL,
		Format:     AlertFormatGeneric,
		Cooldown:   10 * time.Minute,
		Timeout:    2 * time.Second,
	})
	alerter.nowFunc = func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return now
	}

	// 首次发送成功
	if !alerter.Notify(context.Background(), "worker_offline", "error", "t1", "m1", nil) {
		t.Fatal("first event should send")
	}
	// 冷却窗口内重复事件被抑制
	nowMu.Lock()
	now = now.Add(5 * time.Minute)
	nowMu.Unlock()
	if alerter.Notify(context.Background(), "worker_offline", "error", "t1", "m1", nil) {
		t.Fatal("duplicate event within cooldown should be suppressed")
	}
	// 不同事件互不干扰
	if !alerter.Notify(context.Background(), "low_disk_space", "warn", "t2", "m2", nil) {
		t.Fatal("distinct event should not be suppressed")
	}
	// 超过冷却期后再次发送成功
	nowMu.Lock()
	now = now.Add(5*time.Minute + time.Second)
	nowMu.Unlock()
	if !alerter.Notify(context.Background(), "worker_offline", "error", "t1", "m3", nil) {
		t.Fatal("event after cooldown expiry should send")
	}
	// ResetCooldown 后即使在冷却期内也立即放行
	alerter.ResetCooldown("worker_offline")
	if !alerter.Notify(context.Background(), "worker_offline", "error", "t1", "m4", nil) {
		t.Fatal("event after ResetCooldown should send")
	}

	alerter.Wait()
	if got := count.Load(); got != 4 {
		t.Fatalf("expected 4 webhook deliveries, got %d", got)
	}
}

func TestAlerterEmptyURLGracefulNoOp(t *testing.T) {
	var buf bytes.Buffer
	alerter := NewAlerter(AlertConfig{
		WebhookURL: "",
		Cooldown:   time.Minute,
	})
	alerter.SetLogger(NewLogger(&buf, "text", "warn"))

	if alerter.Enabled() {
		t.Fatal("expected Enabled()=false when WebhookURL is empty")
	}
	if alerter.Notify(context.Background(), "low_disk_space", "warn", "磁盘不足", "剩余 5GiB", map[string]any{"free_gib": 5}) {
		t.Fatal("expected Notify to return false when WebhookURL is empty")
	}
	if !strings.Contains(buf.String(), "webhook disabled") || !strings.Contains(buf.String(), "low_disk_space") {
		t.Fatalf("expected warn log for disabled webhook, got %q", buf.String())
	}
}

func TestAlerterTimeoutNonBlocking(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)

	var logBuf bytes.Buffer
	alerter := NewAlerter(AlertConfig{
		WebhookURL: srv.URL,
		Format:     AlertFormatGeneric,
		Cooldown:   0,
		Timeout:    80 * time.Millisecond,
	})
	alerter.SetLogger(NewLogger(&logBuf, "text", "warn"))

	start := time.Now()
	ok := alerter.Notify(context.Background(), "slow_webhook", "warn", "timeout test", "should not block", nil)
	elapsed := time.Since(start)
	if !ok {
		t.Fatal("expected Notify to enqueue async send")
	}
	if elapsed > 50*time.Millisecond {
		t.Fatalf("Notify blocked caller for %v; expected immediate return", elapsed)
	}

	// 等待异步请求按短超时退出（不会永久阻塞）
	done := make(chan struct{})
	go func() {
		alerter.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("alerter async send did not abort on client timeout")
	}
	if !strings.Contains(logBuf.String(), "send alert webhook failed") {
		t.Fatalf("expected timeout warning log, got %q", logBuf.String())
	}
}

func TestAlerterConcurrentSafety(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	alerter := NewAlerter(AlertConfig{
		WebhookURL: srv.URL,
		Cooldown:   time.Minute,
		Timeout:    time.Second,
	})

	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			alerter.Notify(context.Background(), "race_event", "error", "race", "msg", nil)
		}()
	}
	wg.Wait()
	alerter.Wait()

	if got := hits.Load(); got != 1 {
		t.Fatalf("expected cooldown to dedupe 20 concurrent calls to 1 delivery, got %d", got)
	}
}

package storage

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLocalProviderPutDeleteAndIdempotentDelete(t *testing.T) {
	dir := t.TempDir()
	p := NewLocal(dir)

	if p.Name() != BackendLocal {
		t.Fatalf("Name() = %q, want %q", p.Name(), BackendLocal)
	}

	ctx := context.Background()
	payload := []byte("fake-mp4-video-content")
	key := "outputs/job123.mp4"

	if err := p.Put(ctx, key, bytes.NewReader(payload), int64(len(payload)), "video/mp4"); err != nil {
		t.Fatalf("Put(%q) failed: %v", key, err)
	}

	// 验证逻辑 key "outputs/job123.mp4" 精确落盘到 <outputsDir>/job123.mp4
	wantPath := filepath.Join(dir, "job123.mp4")
	got, err := os.ReadFile(wantPath)
	if err != nil {
		t.Fatalf("read stored file %q: %v", wantPath, err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("stored bytes = %q, want %q", got, payload)
	}

	resolvedPath, err := p.Path(key)
	if err != nil || resolvedPath != wantPath {
		t.Fatalf("Path(%q) = (%q, %v), want (%q, nil)", key, resolvedPath, err, wantPath)
	}

	// 覆盖写入应原子生效
	payload2 := []byte("updated-mp4-content")
	if err := p.Put(ctx, key, bytes.NewReader(payload2), int64(len(payload2)), "video/mp4"); err != nil {
		t.Fatalf("overwrite Put(%q) failed: %v", key, err)
	}
	got2, err := os.ReadFile(wantPath)
	if err != nil || !bytes.Equal(got2, payload2) {
		t.Fatalf("overwritten bytes = (%q, %v), want %q", got2, err, payload2)
	}

	// PublicURL 在本地模式返回空串
	u, err := p.PublicURL(key, time.Hour)
	if err != nil || u != "" {
		t.Fatalf("PublicURL(%q) = (%q, %v), want (\"\", nil)", key, u, err)
	}

	// 正常删除
	if err := p.Delete(ctx, key); err != nil {
		t.Fatalf("Delete(%q) failed: %v", key, err)
	}
	if _, err := os.Stat(wantPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("file %q should be deleted, stat err = %v", wantPath, err)
	}

	// 幂等删除：不存在的对象视为 nil
	if err := p.Delete(ctx, key); err != nil {
		t.Fatalf("second Delete(%q) should be idempotent, got: %v", key, err)
	}
	if err := p.Delete(ctx, "outputs/never-existed.jpg"); err != nil {
		t.Fatalf("Delete non-existent key should return nil, got: %v", err)
	}
}

func TestLocalProviderNestedKeyAndNoPrefixKey(t *testing.T) {
	dir := t.TempDir()
	p := NewLocal(dir)
	ctx := context.Background()

	if err := p.Put(ctx, "job456.jpg", strings.NewReader("jpeg-bytes"), 10, "image/jpeg"); err != nil {
		t.Fatalf("Put plain key failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "job456.jpg")); err != nil {
		t.Fatalf("expected file at root of outputsDir: %v", err)
	}

	if err := p.Put(ctx, "outputs/sub/job789.jpg", strings.NewReader("nested"), 6, "image/jpeg"); err != nil {
		t.Fatalf("Put nested key failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "sub", "job789.jpg")); err != nil {
		t.Fatalf("expected nested file: %v", err)
	}
}

func TestLocalProviderRejectsPathTraversalKeys(t *testing.T) {
	dir := t.TempDir()
	p := NewLocal(dir)
	ctx := context.Background()

	badKeys := []string{
		"",
		"   ",
		".",
		"..",
		"../escape.mp4",
		"outputs/../escape.mp4",
		"outputs/../../etc/passwd",
		"a/b/../../../escape",
		"/etc/passwd",
		"/outputs/job1.mp4",
		"outputs/",
		"outputs//job1.mp4",
		"outputs/./job1.mp4",
		`outputs\..\escape.mp4`,
		"outputs/bad\x00.mp4",
	}

	for _, key := range badKeys {
		if err := p.Put(ctx, key, strings.NewReader("evil"), 4, "application/octet-stream"); !errors.Is(err, ErrInvalidKey) {
			t.Errorf("Put(%q) err = %v, want ErrInvalidKey", key, err)
		}
		if err := p.Delete(ctx, key); !errors.Is(err, ErrInvalidKey) {
			t.Errorf("Delete(%q) err = %v, want ErrInvalidKey", key, err)
		}
		if _, err := p.PublicURL(key, time.Minute); !errors.Is(err, ErrInvalidKey) {
			t.Errorf("PublicURL(%q) err = %v, want ErrInvalidKey", key, err)
		}
		if _, err := p.Path(key); !errors.Is(err, ErrInvalidKey) {
			t.Errorf("Path(%q) err = %v, want ErrInvalidKey", key, err)
		}
	}
}

func TestLocalProviderContextCancelled(t *testing.T) {
	dir := t.TempDir()
	p := NewLocal(dir)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := p.Put(ctx, "outputs/cancel.mp4", strings.NewReader("abc"), 3, "video/mp4"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Put with cancelled ctx = %v, want context.Canceled", err)
	}
	if err := p.Delete(ctx, "outputs/cancel.mp4"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Delete with cancelled ctx = %v, want context.Canceled", err)
	}
}

func TestConfigFromEnvAndNewFromConfig(t *testing.T) {
	t.Run("defaults to local", func(t *testing.T) {
		for _, k := range []string{
			"STORAGE_BACKEND", "STORAGE_KEEP_LOCAL_COPY", "S3_PRESIGN_TTL_SEC",
			"S3_ENDPOINT", "S3_REGION", "S3_BUCKET", "S3_ACCESS_KEY_ID",
			"S3_SECRET_ACCESS_KEY", "S3_KEY_PREFIX", "S3_PATH_STYLE", "S3_PUBLIC_BASE_URL",
		} {
			t.Setenv(k, "")
		}

		cfg := ConfigFromEnv()
		if cfg.Backend != BackendLocal {
			t.Fatalf("Backend = %q, want %q", cfg.Backend, BackendLocal)
		}
		if cfg.KeepLocalCopy {
			t.Fatal("KeepLocalCopy should default to false")
		}
		if cfg.PresignTTL != DefaultPresignTTL {
			t.Fatalf("PresignTTL = %v, want %v", cfg.PresignTTL, DefaultPresignTTL)
		}
		if cfg.HasStaticPublicURL() {
			t.Fatal("HasStaticPublicURL should be false in local mode")
		}

		prov, err := NewFromConfig(cfg, t.TempDir())
		if err != nil {
			t.Fatalf("NewFromConfig(local) error: %v", err)
		}
		if prov.Name() != BackendLocal {
			t.Fatalf("Provider.Name() = %q, want %q", prov.Name(), BackendLocal)
		}
	})

	t.Run("parses s3 env vars", func(t *testing.T) {
		t.Setenv("STORAGE_BACKEND", "S3")
		t.Setenv("STORAGE_KEEP_LOCAL_COPY", "1")
		t.Setenv("S3_ENDPOINT", "https://oss-cn-hangzhou.aliyuncs.com")
		t.Setenv("S3_REGION", "cn-hangzhou")
		t.Setenv("S3_BUCKET", "dota-bucket")
		t.Setenv("S3_ACCESS_KEY_ID", "AKID123")
		t.Setenv("S3_SECRET_ACCESS_KEY", "SECRET456")
		t.Setenv("S3_KEY_PREFIX", "dotamoment/")
		t.Setenv("S3_PATH_STYLE", "true")
		t.Setenv("S3_PUBLIC_BASE_URL", "https://cdn.dotamoment.cn/")
		t.Setenv("S3_PRESIGN_TTL_SEC", "900")

		cfg := ConfigFromEnv()
		if cfg.Backend != BackendS3 || !cfg.KeepLocalCopy || cfg.PresignTTL != 900*time.Second {
			t.Fatalf("unexpected top-level cfg: %+v", cfg)
		}
		if !cfg.S3.PathStyle || cfg.S3.Bucket != "dota-bucket" || cfg.S3.KeyPrefix != "dotamoment/" {
			t.Fatalf("unexpected s3 cfg: %+v", cfg.S3)
		}
		if !cfg.HasStaticPublicURL() {
			t.Fatal("HasStaticPublicURL should be true when S3_PUBLIC_BASE_URL is configured")
		}

		prov, err := NewFromConfig(cfg, t.TempDir())
		if err != nil {
			t.Fatalf("NewFromConfig(s3) error: %v", err)
		}
		if prov.Name() != BackendS3 {
			t.Fatalf("Provider.Name() = %q, want %q", prov.Name(), BackendS3)
		}
	})

	t.Run("rejects unknown backend", func(t *testing.T) {
		if _, err := NewFromConfig(Config{Backend: "gcs"}, t.TempDir()); err == nil {
			t.Fatal("expected error for unsupported storage backend")
		}
	})
}

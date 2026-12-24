package jobs

import (
	"compress/gzip"
	"context"
	"database/sql"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/j9kkk/dotamoment/internal/storage"
)

type fakeBackupS3 struct {
	putKeys   []string
	putBytes  map[string][]byte
	putErr    error
}

func (f *fakeBackupS3) Name() string { return storage.BackendS3 }
func (f *fakeBackupS3) Put(_ context.Context, key string, r io.Reader, _ int64, _ string) error {
	if f.putErr != nil {
		return f.putErr
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	if f.putBytes == nil {
		f.putBytes = map[string][]byte{}
	}
	f.putKeys = append(f.putKeys, key)
	f.putBytes[key] = data
	return nil
}
func (f *fakeBackupS3) Delete(_ context.Context, _ string) error                   { return nil }
func (f *fakeBackupS3) PublicURL(_ string, _ time.Duration) (string, error)        { return "", nil }

func TestDBBackuper_RunOnceAndIntegrityAndRotation(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(dir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	if _, err := store.Create("job-bak-1", 910001, 123456, DefaultTemplateID); err != nil {
		t.Fatalf("create job: %v", err)
	}

	fakeS3 := &fakeBackupS3{}
	now := time.Date(2026, 12, 24, 3, 0, 0, 0, time.UTC)
	cfg := BackupConfig{
		Interval: 24 * time.Hour,
		KeepDays: 7,
		MaxFiles: 2,
		UploadS3: true,
	}
	backuper := NewDBBackuper(store, cfg, fakeS3, nil)
	backuper.nowFunc = func() time.Time { return now }

	res, err := backuper.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce #1: %v", err)
	}
	if res.SizeBytes <= 0 {
		t.Fatalf("expected positive gzip size, got %d", res.SizeBytes)
	}
	if !strings.HasPrefix(res.S3Key, "backups/jobs-") || !strings.HasSuffix(res.S3Key, ".db.gz") {
		t.Fatalf("unexpected s3 key: %q", res.S3Key)
	}
	if len(fakeS3.putKeys) != 1 || fakeS3.putKeys[0] != res.S3Key {
		t.Fatalf("expected 1 s3 upload, got %v", fakeS3.putKeys)
	}

	// 解压备份并用 SQLite 验证 PRAGMA integrity_check 及数据完整性。
	gzFile, err := os.Open(res.LocalPath)
	if err != nil {
		t.Fatalf("open backup: %v", err)
	}
	defer gzFile.Close()
	gr, err := gzip.NewReader(gzFile)
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	defer gr.Close()

	restoredPath := filepath.Join(t.TempDir(), "restored.db")
	out, err := os.Create(restoredPath)
	if err != nil {
		t.Fatalf("create restored.db: %v", err)
	}
	if _, err := io.Copy(out, gr); err != nil {
		t.Fatalf("decompress: %v", err)
	}
	_ = out.Close()

	rdb, err := sql.Open("sqlite", restoredPath)
	if err != nil {
		t.Fatalf("open restored sqlite: %v", err)
	}
	defer rdb.Close()

	var integrity string
	if err := rdb.QueryRow("PRAGMA integrity_check").Scan(&integrity); err != nil || integrity != "ok" {
		t.Fatalf("integrity_check failed: %q err=%v", integrity, err)
	}
	var count int
	if err := rdb.QueryRow("SELECT COUNT(*) FROM jobs WHERE id = 'job-bak-1'").Scan(&count); err != nil || count != 1 {
		t.Fatalf("expected backed-up job-bak-1, got count=%d err=%v", count, err)
	}

	// 再生成 2 份不同时间戳备份，验证 MaxFiles=2 触发轮转淘汰。
	now = now.Add(2 * time.Second)
	res2, err := backuper.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce #2: %v", err)
	}
	_ = os.Chtimes(res.LocalPath, now.Add(-10*time.Second), now.Add(-10*time.Second))
	_ = os.Chtimes(res2.LocalPath, now.Add(-5*time.Second), now.Add(-5*time.Second))

	now = now.Add(2 * time.Second)
	res3, err := backuper.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce #3: %v", err)
	}
	if res3.PrunedFiles < 1 {
		t.Fatalf("expected oldest backup to be pruned when MaxFiles=2, got pruned=%d", res3.PrunedFiles)
	}

	st := backuper.Status()
	if st.TotalSuccess != 3 || st.TotalFailures != 0 || st.LastError != "" {
		t.Fatalf("unexpected backup status: %+v", st)
	}
}

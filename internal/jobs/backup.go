package jobs

import (
	"compress/gzip"
	"context"
	"database/sql"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/j9kkk/dotamoment/internal/storage"
)

const (
	defaultBackupIntervalHours = 0
	defaultBackupKeepDays      = 7
	defaultBackupMaxFiles      = 14
	backupFilenamePrefix       = "jobs-"
	backupFilenameSuffix       = ".db.gz"
)

// BackupConfig 控制内置 SQLite 在线热备行为（VACUUM INTO + gzip + 轮转 + 可选 S3 上传）。
type BackupConfig struct {
	Interval  time.Duration
	KeepDays  int
	MaxFiles  int
	UploadS3  bool
	BackupDir string
}

// DefaultBackupConfig 返回默认热备配置（默认关闭，保持本地零噪音）。
func DefaultBackupConfig() BackupConfig {
	return BackupConfig{
		Interval: time.Duration(defaultBackupIntervalHours) * time.Hour,
		KeepDays: defaultBackupKeepDays,
		MaxFiles: defaultBackupMaxFiles,
		UploadS3: false,
	}
}

// BackupConfigFromEnv 读取热备环境变量：
//   - BACKUP_INTERVAL_HOURS（默认 0 关闭；生产建议 24）
//   - BACKUP_KEEP_DAYS（默认 7）
//   - BACKUP_MAX_FILES（默认 14）
//   - BACKUP_UPLOAD_S3（默认 0；为 1 且配置 S3 时同步上传至 backups/）
func BackupConfigFromEnv() BackupConfig {
	cfg := DefaultBackupConfig()
	if raw := strings.TrimSpace(os.Getenv("BACKUP_INTERVAL_HOURS")); raw != "" {
		if h, err := strconv.Atoi(raw); err == nil && h >= 0 {
			cfg.Interval = time.Duration(h) * time.Hour
		}
	}
	if raw := strings.TrimSpace(os.Getenv("BACKUP_KEEP_DAYS")); raw != "" {
		if d, err := strconv.Atoi(raw); err == nil && d >= 0 {
			cfg.KeepDays = d
		}
	}
	if raw := strings.TrimSpace(os.Getenv("BACKUP_MAX_FILES")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			cfg.MaxFiles = n
		}
	}
	switch strings.ToLower(strings.TrimSpace(os.Getenv("BACKUP_UPLOAD_S3"))) {
	case "1", "true", "yes", "on":
		cfg.UploadS3 = true
	}
	return cfg
}

// BackupStatus 记录最近一次热备执行状态（供 /metrics 与 Admin 面板展示）。
type BackupStatus struct {
	Enabled       bool      `json:"enabled"`
	IntervalHours int       `json:"interval_hours"`
	UploadS3      bool      `json:"upload_s3"`
	LastRunAt     time.Time `json:"last_run_at,omitempty"`
	LastSuccessAt time.Time `json:"last_success_at,omitempty"`
	LastPath      string    `json:"last_path,omitempty"`
	LastS3Key     string    `json:"last_s3_key,omitempty"`
	LastSizeBytes int64     `json:"last_size_bytes,omitempty"`
	LastError     string    `json:"last_error,omitempty"`
	TotalSuccess  int64     `json:"total_success"`
	TotalFailures int64     `json:"total_failures"`
}

// BackupResult 是单次热备的执行明细。
type BackupResult struct {
	LocalPath    string
	S3Key        string
	SizeBytes    int64
	PrunedFiles  int
	Duration     time.Duration
	CompletedAt  time.Time
}

// DBBackuper 基于 SQLite VACUUM INTO 执行零停机在线热备。
type DBBackuper struct {
	db      *sql.DB
	dir     string
	cfg     BackupConfig
	storage storage.Provider
	logger  *slog.Logger
	nowFunc func() time.Time

	onResult func(res BackupResult, err error)

	runMu  sync.Mutex
	statMu sync.RWMutex
	status BackupStatus
}

// NewDBBackuper 构造 SQLite 在线热备器。
func NewDBBackuper(store *Store, cfg BackupConfig, sp storage.Provider, logger *slog.Logger) *DBBackuper {
	dir := strings.TrimSpace(cfg.BackupDir)
	if dir == "" && store != nil {
		dir = filepath.Join(store.DataDir(), "backups")
	}
	if logger == nil {
		logger = slog.Default()
	}
	var db *sql.DB
	if store != nil {
		db = store.DB()
	}
	return &DBBackuper{
		db:      db,
		dir:     dir,
		cfg:     cfg,
		storage: sp,
		logger:  logger,
		nowFunc: time.Now,
		status: BackupStatus{
			Enabled:       cfg.Interval > 0,
			IntervalHours: int(cfg.Interval / time.Hour),
			UploadS3:      cfg.UploadS3 && sp != nil && sp.Name() == storage.BackendS3,
		},
	}
}

// SetResultCallback 注册热备完成回调（用于更新指标与触发告警）。
func (b *DBBackuper) SetResultCallback(fn func(res BackupResult, err error)) {
	b.onResult = fn
}

// Status 返回当前热备状态快照。
func (b *DBBackuper) Status() BackupStatus {
	if b == nil {
		return BackupStatus{}
	}
	b.statMu.RLock()
	defer b.statMu.RUnlock()
	return b.status
}

// RunOnce 立即执行一次在线热备（VACUUM INTO 临时文件 -> gzip -> 原子落盘 -> 轮转 -> 可选 S3 上传）。
// 文件压缩与 S3 上传均在 SQLite VACUUM 完成后执行，绝不在事务/锁内做外网 I/O。
func (b *DBBackuper) RunOnce(ctx context.Context) (BackupResult, error) {
	b.runMu.Lock()
	defer b.runMu.Unlock()

	var res BackupResult
	if b == nil || b.db == nil {
		return res, fmt.Errorf("backup: database not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	started := b.now()
	if err := os.MkdirAll(b.dir, 0o755); err != nil {
		b.recordOutcome(started, res, err)
		return res, fmt.Errorf("backup: mkdir %s: %w", b.dir, err)
	}

	stamp := started.UTC().Format("20060102-150405")
	rawTmp := filepath.Join(b.dir, fmt.Sprintf(".%s%s.tmp.db", backupFilenamePrefix, stamp))
	gzTmp := filepath.Join(b.dir, fmt.Sprintf(".%s%s.tmp.db.gz", backupFilenamePrefix, stamp))
	finalName := fmt.Sprintf("%s%s%s", backupFilenamePrefix, stamp, backupFilenameSuffix)
	finalPath := filepath.Join(b.dir, finalName)

	defer func() {
		_ = os.Remove(rawTmp)
		_ = os.Remove(gzTmp)
	}()

	// 1. SQLite 在线快照（VACUUM INTO 在单文件内生成干净无 WAL 依赖的一致性副本）。
	quotedDest := "'" + strings.ReplaceAll(rawTmp, "'", "''") + "'"
	if _, err := b.db.ExecContext(ctx, "VACUUM INTO "+quotedDest); err != nil {
		b.recordOutcome(started, res, err)
		return res, fmt.Errorf("backup: vacuum into failed: %w", err)
	}

	// 2. 流式 gzip 压缩并原子落盘（不持 DB 锁）。
	gzSize, err := gzipFile(rawTmp, gzTmp)
	if err != nil {
		b.recordOutcome(started, res, err)
		return res, fmt.Errorf("backup: gzip failed: %w", err)
	}
	if err := os.Rename(gzTmp, finalPath); err != nil {
		b.recordOutcome(started, res, err)
		return res, fmt.Errorf("backup: publish %s: %w", finalPath, err)
	}
	_ = os.Remove(rawTmp)

	res.LocalPath = finalPath
	res.SizeBytes = gzSize

	// 3. 可选上传 S3（在 DB 操作外执行）。
	if b.cfg.UploadS3 && b.storage != nil && b.storage.Name() == storage.BackendS3 {
		s3Key := "backups/" + finalName
		f, openErr := os.Open(finalPath)
		if openErr != nil {
			b.recordOutcome(started, res, openErr)
			return res, fmt.Errorf("backup: open %s for s3 upload: %w", finalPath, openErr)
		}
		putErr := b.storage.Put(ctx, s3Key, f, gzSize, "application/gzip")
		_ = f.Close()
		if putErr != nil {
			b.recordOutcome(started, res, putErr)
			return res, fmt.Errorf("backup: s3 upload %s: %w", s3Key, putErr)
		}
		res.S3Key = s3Key
	}

	// 4. 轮转清理本地旧备份。
	pruned, pruneErr := b.pruneOldBackups(started)
	if pruneErr != nil {
		b.logger.Warn("prune old db backups failed", "dir", b.dir, "error", pruneErr)
	}
	res.PrunedFiles = pruned
	res.CompletedAt = b.now()
	res.Duration = res.CompletedAt.Sub(started)

	b.recordOutcome(started, res, nil)
	b.logger.Info("sqlite online backup completed",
		"path", res.LocalPath,
		"s3_key", res.S3Key,
		"size_bytes", res.SizeBytes,
		"pruned", res.PrunedFiles,
		"duration_ms", res.Duration.Milliseconds(),
	)
	return res, nil
}

// Start 在后台周期性执行在线热备（Interval <= 0 时不启动）。
func (b *DBBackuper) Start(ctx context.Context) {
	if b == nil || b.cfg.Interval <= 0 {
		return
	}
	go func() {
		ticker := time.NewTicker(b.cfg.Interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if _, err := b.RunOnce(ctx); err != nil && ctx.Err() == nil {
					b.logger.Error("scheduled sqlite backup failed", "error", err)
				}
			}
		}
	}()
}

func (b *DBBackuper) now() time.Time {
	if b.nowFunc != nil {
		return b.nowFunc()
	}
	return time.Now()
}

func (b *DBBackuper) recordOutcome(started time.Time, res BackupResult, err error) {
	b.statMu.Lock()
	b.status.LastRunAt = started
	if err != nil {
		b.status.LastError = err.Error()
		b.status.TotalFailures++
	} else {
		b.status.LastSuccessAt = res.CompletedAt
		b.status.LastPath = res.LocalPath
		b.status.LastS3Key = res.S3Key
		b.status.LastSizeBytes = res.SizeBytes
		b.status.LastError = ""
		b.status.TotalSuccess++
	}
	b.statMu.Unlock()

	if b.onResult != nil {
		b.onResult(res, err)
	}
}

func (b *DBBackuper) pruneOldBackups(now time.Time) (int, error) {
	entries, err := os.ReadDir(b.dir)
	if err != nil {
		return 0, err
	}
	type item struct {
		path    string
		modTime time.Time
	}
	var backups []item
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasPrefix(name, backupFilenamePrefix) || !strings.HasSuffix(name, backupFilenameSuffix) {
			continue
		}
		info, ierr := e.Info()
		if ierr != nil {
			continue
		}
		backups = append(backups, item{
			path:    filepath.Join(b.dir, name),
			modTime: info.ModTime(),
		})
	}
	sort.Slice(backups, func(i, j int) bool {
		if !backups[i].modTime.Equal(backups[j].modTime) {
			return backups[i].modTime.After(backups[j].modTime)
		}
		return backups[i].path > backups[j].path
	})

	cutoff := time.Time{}
	if b.cfg.KeepDays > 0 {
		cutoff = now.Add(-time.Duration(b.cfg.KeepDays) * 24 * time.Hour)
	}
	pruned := 0
	for idx, it := range backups {
		overCount := b.cfg.MaxFiles > 0 && idx >= b.cfg.MaxFiles
		expired := !cutoff.IsZero() && it.modTime.Before(cutoff)
		// 至少保留最新 1 份备份，防止系统时钟跳变清空所有快照。
		if idx == 0 {
			continue
		}
		if overCount || expired {
			if err := os.Remove(it.path); err == nil {
				pruned++
			}
		}
	}
	return pruned, nil
}

func gzipFile(srcPath, dstPath string) (int64, error) {
	in, err := os.Open(srcPath)
	if err != nil {
		return 0, err
	}
	defer in.Close()

	out, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, err
	}
	gw, err := gzip.NewWriterLevel(out, gzip.DefaultCompression)
	if err != nil {
		_ = out.Close()
		return 0, err
	}
	if _, err := io.Copy(gw, in); err != nil {
		_ = gw.Close()
		_ = out.Close()
		return 0, err
	}
	if err := gw.Close(); err != nil {
		_ = out.Close()
		return 0, err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return 0, err
	}
	st, err := out.Stat()
	if err != nil {
		_ = out.Close()
		return 0, err
	}
	if err := out.Close(); err != nil {
		return 0, err
	}
	return st.Size(), nil
}

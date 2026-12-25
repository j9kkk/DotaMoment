package jobs

import (
	"context"
	"fmt"
	"io/fs"
	"log"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	defaultReplayTTLHours   = 48.0
	defaultClipsTTLDays     = 7.0
	defaultOutputsTTLDays   = 14.0
	defaultDiskMinFreeGiB   = 15.0
	defaultCleanupIntervalM = 60.0

	bytesPerGiB = 1 << 30
)

// CleanupConfig 控制单机防爆盘 TTL 与低剩余空间 LRU 清理策略。
type CleanupConfig struct {
	// ReplayTTL 是 data/replays 中非活跃回放的最大保留时长（默认 48 小时）。
	ReplayTTL time.Duration
	// ClipsTTL 是 data/clips 中非活跃母带目录的最大保留时长（默认 7 天）。
	ClipsTTL time.Duration
	// OutputsTTL 是 data/outputs 中非活跃成片的最大保留时长（默认 14 天）。
	OutputsTTL time.Duration
	// MinFreeGiB 是磁盘最低剩余空间水位（GiB，默认 15）；低于该值时按 LRU 清理非活跃回放与母带。
	MinFreeGiB float64
	// Interval 是后台定时间隔（默认 60 分钟）。
	Interval time.Duration
}

// OutputsTTLDays 返回成片本地保留天数（0 表示关闭按天过期清理）。
func (c CleanupConfig) OutputsTTLDays() int {
	if c.OutputsTTL <= 0 {
		return 0
	}
	return int(math.Round(c.OutputsTTL.Hours() / 24))
}

// ClipsTTLDays 返回母带本地保留天数（0 表示关闭按天过期清理）。
func (c CleanupConfig) ClipsTTLDays() int {
	if c.ClipsTTL <= 0 {
		return 0
	}
	return int(math.Round(c.ClipsTTL.Hours() / 24))
}

// DefaultCleanupConfig 返回默认清理配置。
func DefaultCleanupConfig() CleanupConfig {
	return CleanupConfig{
		ReplayTTL:  time.Duration(defaultReplayTTLHours * float64(time.Hour)),
		ClipsTTL:   time.Duration(defaultClipsTTLDays * float64(24*time.Hour)),
		OutputsTTL: time.Duration(defaultOutputsTTLDays * float64(24*time.Hour)),
		MinFreeGiB: defaultDiskMinFreeGiB,
		Interval:   time.Duration(defaultCleanupIntervalM * float64(time.Minute)),
	}
}

// CleanupConfigFromEnv 从环境变量加载清理配置：
//   - REPLAY_TTL_HOURS=48
//   - CLIPS_TTL_DAYS=7
//   - OUTPUTS_TTL_DAYS=14
//   - DISK_MIN_FREE_GIB=15
//   - CLEANUP_INTERVAL_MIN=60
func CleanupConfigFromEnv() CleanupConfig {
	return CleanupConfig{
		ReplayTTL:  time.Duration(envFloat("REPLAY_TTL_HOURS", defaultReplayTTLHours, true) * float64(time.Hour)),
		ClipsTTL:   time.Duration(envFloat("CLIPS_TTL_DAYS", defaultClipsTTLDays, true) * float64(24*time.Hour)),
		OutputsTTL: time.Duration(envFloat("OUTPUTS_TTL_DAYS", defaultOutputsTTLDays, true) * float64(24*time.Hour)),
		MinFreeGiB: envFloat("DISK_MIN_FREE_GIB", defaultDiskMinFreeGiB, true),
		Interval:   time.Duration(envFloat("CLEANUP_INTERVAL_MIN", defaultCleanupIntervalM, false) * float64(time.Minute)),
	}
}

func envFloat(key string, def float64, allowZero bool) float64 {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return def
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || (!allowZero && v == 0) {
		log.Printf("清理配置 %s=%q 非法，回退默认值 %g", key, raw, def)
		return def
	}
	return v
}

// CleanupReport 记录一次清理扫描的回收统计。
type CleanupReport struct {
	ReplaysRemoved int
	ClipsRemoved   int
	OutputsRemoved int
	LRURemoved     int
	BytesReclaimed uint64
}

// Cleaner 定期清理过期回放、母带与成片，并在磁盘空间不足时按 LRU 淘汰非活跃缓存。
type Cleaner struct {
	store                *Store
	cfg                  CleanupConfig
	nowFunc              func() time.Time
	freeSpaceFunc        func(path string) (uint64, error)
	onLowDisk            func(freeBytes, minFreeBytes uint64)
	onMasterTapePrune    func(tape MasterTape)
	skipMarkMediaExpired bool
}

// SetMasterTapePruneCallback 注册过期远端母带索引被删除时的 S3 对象回收回调。
func (c *Cleaner) SetMasterTapePruneCallback(fn func(tape MasterTape)) {
	c.onMasterTapePrune = fn
}

// SetLowDiskCallback 注册磁盘在清理后仍低于 MinFreeGiB 水位时的回调（如接入 Webhook 告警）。
func (c *Cleaner) SetLowDiskCallback(fn func(freeBytes, minFreeBytes uint64)) {
	c.onLowDisk = fn
}

// SetSkipMarkMediaExpired 控制删除本地 .mp4 时是否跳过标记 jobs.media_expired_at（S3 模式下本地仅作缓存副本时可跳过）。
func (c *Cleaner) SetSkipMarkMediaExpired(skip bool) {
	c.skipMarkMediaExpired = skip
}

// NewCleaner 构造磁盘清理器。
func NewCleaner(store *Store, cfg CleanupConfig) *Cleaner {
	if cfg.Interval <= 0 {
		cfg.Interval = time.Duration(defaultCleanupIntervalM * float64(time.Minute))
	}
	return &Cleaner{
		store: store,
		cfg:   cfg,
	}
}

func (c *Cleaner) now() time.Time {
	if c.nowFunc != nil {
		return c.nowFunc()
	}
	return time.Now()
}

func (c *Cleaner) freeSpace(path string) (uint64, error) {
	if c.freeSpaceFunc != nil {
		return c.freeSpaceFunc(path)
	}
	return diskFreeBytes(path)
}

func diskFreeBytes(path string) (uint64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, err
	}
	if st.Bsize <= 0 {
		return 0, fmt.Errorf("无效文件系统块大小: %d", st.Bsize)
	}
	return uint64(st.Bavail) * uint64(st.Bsize), nil
}

// Run 启动后台清理循环：启动时立即执行一次，随后按 cfg.Interval 定时执行，收到 ctx.Done() 优雅退出。
func (c *Cleaner) Run(ctx context.Context) {
	c.runLogged(ctx)
	interval := c.cfg.Interval
	if interval <= 0 {
		interval = time.Duration(defaultCleanupIntervalM * float64(time.Minute))
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			c.runLogged(ctx)
		}
	}
}

func (c *Cleaner) runLogged(ctx context.Context) {
	rep, err := c.RunOnce(ctx)
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("磁盘清理执行失败: %v", err)
		}
		return
	}
	if rep.ReplaysRemoved > 0 || rep.ClipsRemoved > 0 || rep.OutputsRemoved > 0 {
		log.Printf("磁盘清理完成: replays=%d clips=%d outputs=%d (lru=%d, reclaimed=%d MiB)",
			rep.ReplaysRemoved, rep.ClipsRemoved, rep.OutputsRemoved, rep.LRURemoved, rep.BytesReclaimed>>20)
	}
}

type cleanupCandidate struct {
	kind    string // "replay" | "clip"
	path    string
	isDir   bool
	modTime time.Time
	size    uint64
}

// RunOnce 执行单次 TTL + 低磁盘 LRU 清理，绝不删除在途任务（analyzing/ready_to_render/rendering）关联资源。
func (c *Cleaner) RunOnce(ctx context.Context) (CleanupReport, error) {
	var rep CleanupReport
	if err := ctx.Err(); err != nil {
		return rep, err
	}

	active, err := c.store.ActiveResources()
	if err != nil {
		return rep, fmt.Errorf("查询在途任务资源失败: %w", err)
	}
	now := c.now()

	if c.cfg.ReplayTTL > 0 {
		if err := c.cleanReplaysTTL(ctx, active, now.Add(-c.cfg.ReplayTTL), &rep); err != nil {
			return rep, err
		}
	}
	if c.cfg.ClipsTTL > 0 {
		if err := c.cleanClipsTTL(ctx, active, now.Add(-c.cfg.ClipsTTL), &rep); err != nil {
			return rep, err
		}
	}
	if c.cfg.OutputsTTL > 0 {
		if err := c.cleanOutputsTTL(ctx, active, now, now.Add(-c.cfg.OutputsTTL), &rep); err != nil {
			return rep, err
		}
	}
	if expiredTapes, perr := c.store.PruneExpiredMasterTapes(now); perr == nil && len(expiredTapes) > 0 && c.onMasterTapePrune != nil {
		for _, tape := range expiredTapes {
			c.onMasterTapePrune(tape)
		}
	}

	if c.cfg.MinFreeGiB > 0 {
		if err := c.cleanLowDiskLRU(ctx, active, &rep); err != nil {
			return rep, err
		}
	}
	if _, perr := c.store.PruneExpiredPreviews(now); perr != nil {
		log.Printf("清理过期预览缓存失败: %v", perr)
	}
	if _, perr := c.store.PruneExpiredAnalyses(now); perr != nil {
		log.Printf("清理过期分析快照失败: %v", perr)
	}
	return rep, nil
}

func (c *Cleaner) cleanReplaysTTL(ctx context.Context, active *ActiveResources, cutoff time.Time, rep *CleanupReport) error {
	dir := c.store.ReplayDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("扫描回放目录失败: %w", err)
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := entry.Name()
		if strings.HasPrefix(name, ".") || isActiveReplay(name, active) {
			continue
		}
		// 若 .url sidecar 对应的 .dem 仍在，则跟随 .dem 一同处理，避免误拆。
		if strings.HasSuffix(name, ".url") {
			base := filepath.Join(dir, strings.TrimSuffix(name, ".url"))
			if _, err := os.Stat(base); err == nil {
				continue
			}
		}
		full := filepath.Join(dir, name)
		modTime, size, err := entryStat(full, entry.IsDir())
		if err != nil || !modTime.Before(cutoff) {
			continue
		}
		freed, removed := removeReplayPath(full, entry.IsDir(), size)
		if removed {
			rep.ReplaysRemoved++
			rep.BytesReclaimed += freed
		}
	}
	return nil
}

func (c *Cleaner) cleanClipsTTL(ctx context.Context, active *ActiveResources, cutoff time.Time, rep *CleanupReport) error {
	dir := c.store.ClipsDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("扫描母带目录失败: %w", err)
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := entry.Name()
		if strings.HasPrefix(name, ".") || isActiveClipDir(name, active) {
			continue
		}
		full := filepath.Join(dir, name)
		modTime, size, err := entryStat(full, entry.IsDir())
		if err != nil || !modTime.Before(cutoff) {
			continue
		}
		if err := c.store.EvictLocalMasterDir(name, entry.IsDir(), "ttl"); err != nil {
			log.Printf("清理过期母带 %s 失败: %v", full, err)
			continue
		}
		rep.ClipsRemoved++
		rep.BytesReclaimed += size
	}
	return nil
}

func (c *Cleaner) cleanOutputsTTL(ctx context.Context, active *ActiveResources, now, cutoff time.Time, rep *CleanupReport) error {
	dir := c.store.OutputDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("扫描成片目录失败: %w", err)
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := entry.Name()
		if strings.HasPrefix(name, ".") || isActiveOutput(name, active) {
			continue
		}
		// 若 .jpg 或 -cover.jpg 对应的 .mp4 仍在，则跟随 .mp4 一同清理，避免误拆。
		if strings.HasSuffix(name, "-cover.jpg") {
			baseMP4 := filepath.Join(dir, strings.TrimSuffix(name, "-cover.jpg")+".mp4")
			if _, err := os.Stat(baseMP4); err == nil {
				continue
			}
		} else if strings.HasSuffix(name, ".jpg") {
			baseMP4 := filepath.Join(dir, strings.TrimSuffix(name, ".jpg")+".mp4")
			if _, err := os.Stat(baseMP4); err == nil {
				continue
			}
		}
		full := filepath.Join(dir, name)
		modTime, size, err := entryStat(full, entry.IsDir())
		if err != nil || !modTime.Before(cutoff) {
			continue
		}
		if err := removePath(full, entry.IsDir()); err != nil {
			log.Printf("清理过期成片 %s 失败: %v", full, err)
			continue
		}
		freed := size
		if !entry.IsDir() && strings.HasSuffix(full, ".mp4") {
			base := strings.TrimSuffix(full, ".mp4")
			for _, companion := range []string{base + ".jpg", base + "-cover.jpg"} {
				if st, statErr := os.Stat(companion); statErr == nil && !st.IsDir() {
					if remErr := os.Remove(companion); remErr == nil && st.Size() > 0 {
						freed += uint64(st.Size())
					}
				}
			}
			if !c.skipMarkMediaExpired && c.store != nil {
				jobID := strings.TrimSuffix(name, ".mp4")
				if merr := c.store.MarkMediaExpired(jobID, now); merr != nil {
					log.Printf("同步标记成片过期态失败 (job_id=%s): %v", jobID, merr)
				}
			}
		}
		rep.OutputsRemoved++
		rep.BytesReclaimed += freed
	}
	return nil
}

func (c *Cleaner) cleanLowDiskLRU(ctx context.Context, active *ActiveResources, rep *CleanupReport) error {
	minFreeBytes := uint64(c.cfg.MinFreeGiB * float64(bytesPerGiB))
	freeBytes, err := c.freeSpace(c.store.DataDir())
	if err != nil {
		return fmt.Errorf("读取磁盘剩余空间失败: %w", err)
	}
	if freeBytes >= minFreeBytes {
		return nil
	}

	var candidates []cleanupCandidate

	if entries, err := os.ReadDir(c.store.ReplayDir()); err == nil {
		for _, entry := range entries {
			name := entry.Name()
			if strings.HasPrefix(name, ".") || isActiveReplay(name, active) {
				continue
			}
			if strings.HasSuffix(name, ".url") {
				base := filepath.Join(c.store.ReplayDir(), strings.TrimSuffix(name, ".url"))
				if _, err := os.Stat(base); err == nil {
					continue
				}
			}
			full := filepath.Join(c.store.ReplayDir(), name)
			modTime, size, err := entryStat(full, entry.IsDir())
			if err != nil {
				continue
			}
			candidates = append(candidates, cleanupCandidate{
				kind:    "replay",
				path:    full,
				isDir:   entry.IsDir(),
				modTime: modTime,
				size:    size,
			})
		}
	}

	if entries, err := os.ReadDir(c.store.ClipsDir()); err == nil {
		for _, entry := range entries {
			name := entry.Name()
			if strings.HasPrefix(name, ".") || isActiveClipDir(name, active) {
				continue
			}
			full := filepath.Join(c.store.ClipsDir(), name)
			modTime, size, err := entryStat(full, entry.IsDir())
			if err != nil {
				continue
			}
			candidates = append(candidates, cleanupCandidate{
				kind:    "clip",
				path:    full,
				isDir:   entry.IsDir(),
				modTime: modTime,
				size:    size,
			})
		}
	}

	// 按修改时间从老到新（LRU）排序，时间相同按路径稳定排序。
	sort.Slice(candidates, func(i, j int) bool {
		if !candidates[i].modTime.Equal(candidates[j].modTime) {
			return candidates[i].modTime.Before(candidates[j].modTime)
		}
		return candidates[i].path < candidates[j].path
	})

	var lruFreed uint64
	for _, cand := range candidates {
		if err := ctx.Err(); err != nil {
			return err
		}
		if freeBytes+lruFreed >= minFreeBytes {
			break
		}
		if cand.kind == "replay" {
			freed, removed := removeReplayPath(cand.path, cand.isDir, cand.size)
			if removed {
				rep.ReplaysRemoved++
				rep.LRURemoved++
				rep.BytesReclaimed += freed
				lruFreed += freed
			}
		} else {
			if err := c.store.EvictLocalMasterDir(filepath.Base(cand.path), cand.isDir, "lru"); err != nil {
				log.Printf("低磁盘 LRU 清理母带 %s 失败: %v", cand.path, err)
				continue
			}
			rep.ClipsRemoved++
			rep.LRURemoved++
			rep.BytesReclaimed += cand.size
			lruFreed += cand.size
		}
	}
	if freeBytes+lruFreed < minFreeBytes && c.onLowDisk != nil {
		c.onLowDisk(freeBytes+lruFreed, minFreeBytes)
	}
	return nil
}

func isActiveReplay(name string, active *ActiveResources) bool {
	if active == nil {
		return false
	}
	if _, ok := active.ReplayBase[name]; ok {
		return true
	}
	if strings.HasSuffix(name, ".url") {
		if _, ok := active.ReplayBase[strings.TrimSuffix(name, ".url")]; ok {
			return true
		}
	}
	for matchID := range active.MatchIDs {
		dem := fmt.Sprintf("%d.dem", matchID)
		if name == dem || strings.HasPrefix(name, dem+".") {
			return true
		}
	}
	return false
}

func isActiveClipDir(name string, active *ActiveResources) bool {
	if active == nil {
		return false
	}
	_, ok := active.ClipDirs[name]
	return ok
}

func isActiveOutput(name string, active *ActiveResources) bool {
	if active == nil {
		return false
	}
	for jobID := range active.JobIDs {
		if name == jobID+".mp4" || name == jobID+"-cover.jpg" || strings.HasPrefix(name, jobID+".") {
			return true
		}
	}
	return false
}

func entryStat(path string, isDir bool) (time.Time, uint64, error) {
	st, err := os.Stat(path)
	if err != nil {
		return time.Time{}, 0, err
	}
	if !isDir {
		var sz uint64
		if st.Size() > 0 {
			sz = uint64(st.Size())
		}
		return st.ModTime(), sz, nil
	}
	latest := st.ModTime()
	var total uint64
	err = filepath.WalkDir(path, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		info, infoErr := d.Info()
		if infoErr != nil {
			return nil
		}
		if info.ModTime().After(latest) {
			latest = info.ModTime()
		}
		if !d.IsDir() && info.Size() > 0 {
			total += uint64(info.Size())
		}
		return nil
	})
	if err != nil {
		return time.Time{}, 0, err
	}
	return latest, total, nil
}

func removePath(path string, isDir bool) error {
	if isDir {
		return os.RemoveAll(path)
	}
	err := os.Remove(path)
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

func removeReplayPath(path string, isDir bool, size uint64) (uint64, bool) {
	if err := removePath(path, isDir); err != nil {
		log.Printf("清理回放 %s 失败: %v", path, err)
		return 0, false
	}
	freed := size
	if !isDir && strings.HasSuffix(path, ".dem") {
		sidecar := path + ".url"
		if st, err := os.Stat(sidecar); err == nil {
			if err := os.Remove(sidecar); err == nil && st.Size() > 0 {
				freed += uint64(st.Size())
			}
		}
	}
	return freed, true
}

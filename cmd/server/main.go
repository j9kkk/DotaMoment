package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/j9kkk/dotamoment/internal/jobs"
	"github.com/j9kkk/dotamoment/internal/obs"
	"github.com/j9kkk/dotamoment/internal/replay"
	"github.com/j9kkk/dotamoment/internal/storage"
	"github.com/j9kkk/dotamoment/web"
)

func main() {
	log.SetFlags(log.LstdFlags | log.Lmsgprefix)
	log.SetPrefix("[dotamoment] ")

	logger := obs.InitLoggerFromEnv()

	port := envOr("PORT", "8080")
	listenAddr := strings.TrimSpace(os.Getenv("LISTEN_ADDR"))
	if listenAddr == "" {
		listenAddr = ":" + port
	}
	dataDir := envOr("DATA_DIR", "/data")

	store, err := jobs.Open(dataDir)
	if err != nil {
		logger.Error("open jobs store failed", "data_dir", dataDir, "error", err)
		os.Exit(1)
	}
	defer store.Close()

	// 启动监听前先收口上次进程遗留的在途任务，避免任务永久卡在 analyzing/rendering。
	requeued, failed, err := store.RecoverInFlight()
	if err != nil {
		logger.Error("recover in-flight jobs failed", "error", err)
		os.Exit(1)
	}
	if requeued > 0 || failed > 0 {
		logger.Info("recovered in-flight jobs on startup", "requeued", requeued, "failed", failed)
	}

	storageCfg := storage.ConfigFromEnv()
	storageProvider, err := storage.NewFromConfig(storageCfg, store.OutputDir())
	if err != nil {
		logger.Error("init storage provider failed", "backend", storageCfg.Backend, "error", err)
		os.Exit(1)
	}

	alertCfg := obs.AlertConfigFromEnv()
	alerter := obs.NewAlerter(alertCfg)
	alerter.SetLogger(logger)

	odClient := replay.NewClientFromEnv()
	cacheDBPath := strings.TrimSpace(os.Getenv("OPENDOTA_CACHE_DB"))
	if cacheDBPath == "" {
		cacheDBPath = filepath.Join(dataDir, "opendota_cache.db")
	}
	odCache, err := replay.OpenCache(cacheDBPath)
	if err != nil {
		logger.Warn("open opendota persistent cache failed, continuing without sqlite cache", "path", cacheDBPath, "error", err)
	} else {
		defer odCache.Close()
		odClient.SetCache(odCache)
	}

	workerToken := jobs.WorkerTokenFromEnv()
	if workerToken == "" {
		logger.Warn("WORKER_TOKEN is not set; /api/worker/* endpoints are running in open mode (recommended for local dev only)")
	}

	rateCfg := jobs.RateLimitConfigFromEnv()
	rateLimiter := jobs.NewRateLimiter(rateCfg)
	workers := jobs.NewWorkerRegistry()
	workerOfflineAfter := jobs.WorkerOfflineWindowFromEnv()
	readyRequireWorker := envBool("READY_REQUIRE_WORKER", false)

	srv := jobs.NewServer(store, web.IndexHTML)
	srv.OpenDota = odClient
	srv.WorkerToken = workerToken
	srv.RateLimiter = rateLimiter
	srv.MaxInFlightPerIP = rateCfg.MaxInFlightPerIP
	srv.TrustProxyHeaders = rateCfg.TrustProxyHeaders
	srv.Workers = workers
	srv.WorkerOfflineAfter = workerOfflineAfter
	srv.ReadyRequireWorker = readyRequireWorker
	srv.Storage = storageProvider
	srv.StorageConfig = storageCfg
	srv.PublicBaseURL = strings.TrimSpace(os.Getenv("PUBLIC_BASE_URL"))
	srv.Alerter = alerter
	srv.Logger = logger

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	var bgWG sync.WaitGroup

	// 启动后台单机防爆盘 TTL/LRU 清理器，随 ctx 取消优雅退出。
	cleanupCfg := jobs.CleanupConfigFromEnv()
	cleaner := jobs.NewCleaner(store, cleanupCfg)
	cleaner.SetLowDiskCallback(func(freeBytes, minFreeBytes uint64) {
		freeGiB := float64(freeBytes) / float64(1<<30)
		minGiB := float64(minFreeBytes) / float64(1<<30)
		alerter.Notify(
			ctx,
			"low_disk_space",
			"warn",
			"磁盘剩余空间不足告警",
			fmt.Sprintf("清理后磁盘剩余空间 %.2f GiB 仍低于安全水位 %.2f GiB", freeGiB, minGiB),
			map[string]any{
				"free_gib":     fmt.Sprintf("%.2f", freeGiB),
				"min_free_gib": fmt.Sprintf("%.2f", minGiB),
				"data_dir":     dataDir,
			},
		)
	})
	bgWG.Add(1)
	go func() {
		defer bgWG.Done()
		cleaner.Run(ctx)
	}()
	logger.Info("disk cleaner started",
		"replay_ttl", cleanupCfg.ReplayTTL.String(),
		"clips_ttl", cleanupCfg.ClipsTTL.String(),
		"outputs_ttl", cleanupCfg.OutputsTTL.String(),
		"min_free_gib", cleanupCfg.MinFreeGiB,
		"interval", cleanupCfg.Interval.String(),
	)

	// 启动后台租约超时回收器 + Worker 离线巡检，随 ctx 取消优雅退出。
	reaperCfg := jobs.ReaperConfigFromEnv()
	reaper := jobs.NewReaper(store, reaperCfg)
	reaper.SetFinishMutex(srv.FinishMutex())
	reaper.SetWorkerRegistry(workers)
	reaper.SetAlerter(alerter)
	reaper.SetLogger(logger)
	bgWG.Add(1)
	go func() {
		defer bgWG.Done()
		reaper.Run(ctx)
	}()
	logger.Info("lease reaper started",
		"render_timeout", reaperCfg.RenderLeaseTimeout.String(),
		"analyze_timeout", reaperCfg.AnalyzeTimeout.String(),
		"max_retries", reaperCfg.MaxRetries,
		"interval", reaperCfg.Interval.String(),
		"worker_offline_after", reaperCfg.WorkerOfflineAfter.String(),
	)

	// 定期清理过期的 OpenDota 持久化缓存条目，防止 opendota_cache.db 无限增长。
	if odCache != nil {
		bgWG.Add(1)
		go func() {
			defer bgWG.Done()
			pruneCache := func() {
				if n, perr := odCache.Prune(time.Now()); perr != nil {
					logger.Warn("prune opendota cache failed", "error", perr)
				} else if n > 0 {
					logger.Debug("pruned expired opendota cache entries", "removed", n)
				}
			}
			pruneCache()
			ticker := time.NewTicker(time.Hour)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					pruneCache()
				}
			}
		}()
	}

	httpSrv := &http.Server{
		Addr:              listenAddr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 15 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("control plane listening",
			"addr", listenAddr,
			"data_dir", dataDir,
			"storage_backend", storageProvider.Name(),
			"worker_auth_enabled", workerToken != "",
			"rate_limit_enabled", rateCfg.Enabled,
			"max_inflight_per_ip", rateCfg.MaxInFlightPerIP,
			"ready_require_worker", readyRequireWorker,
			"alert_webhook_enabled", alerter.Enabled(),
			"proxy", proxyHint(),
		)
		if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		stop()
		bgWG.Wait()
		alerter.Wait()
		if err != nil {
			logger.Error("http server exited with error", "error", err)
			os.Exit(1)
		}
	case <-ctx.Done():
		logger.Info("shutdown signal received, draining server")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := httpSrv.Shutdown(shutdownCtx); err != nil {
			logger.Warn("http server shutdown error", "error", err)
		}
		bgWG.Wait()
		alerter.Wait()
	}
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envBool(key string, def bool) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(key))) {
	case "":
		return def
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return def
	}
}

func proxyHint() string {
	for _, k := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy"} {
		if v := os.Getenv(k); v != "" {
			return k + "=" + v
		}
	}
	return "(none)"
}

package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/j9kkk/dotamoment/internal/jobs"
	"github.com/j9kkk/dotamoment/web"
)

func main() {
	log.SetFlags(log.LstdFlags | log.Lmsgprefix)
	log.SetPrefix("[dotamoment] ")

	port := envOr("PORT", "8080")
	dataDir := envOr("DATA_DIR", "/data")

	store, err := jobs.Open(dataDir)
	if err != nil {
		log.Fatalf("%v", err)
	}
	defer store.Close()

	// 启动监听前先收口上次进程遗留的在途任务，避免任务永久卡在 analyzing/rendering。
	requeued, failed, err := store.RecoverInFlight()
	if err != nil {
		log.Fatalf("恢复在途任务失败: %v", err)
	}
	if requeued > 0 || failed > 0 {
		log.Printf("启动恢复：%d 个 rendering 任务重新排队，%d 个 analyzing 任务标记失败", requeued, failed)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// 启动后台单机防爆盘 TTL/LRU 清理器，随 ctx 取消优雅退出。
	cleanupCfg := jobs.CleanupConfigFromEnv()
	cleaner := jobs.NewCleaner(store, cleanupCfg)
	var bgWG sync.WaitGroup
	bgWG.Add(1)
	go func() {
		defer bgWG.Done()
		cleaner.Run(ctx)
	}()
	log.Printf("磁盘清理器已启动 (replay=%v, clips=%v, outputs=%v, min_free=%.1fGiB, interval=%v)",
		cleanupCfg.ReplayTTL, cleanupCfg.ClipsTTL, cleanupCfg.OutputsTTL, cleanupCfg.MinFreeGiB, cleanupCfg.Interval)

	srv := jobs.NewServer(store, web.IndexHTML)

	httpSrv := &http.Server{
		Addr:              ":" + port,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 15 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		log.Printf("listening on :%s (DATA_DIR=%s, proxy=%s)", port, dataDir, proxyHint())
		if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		stop()
		bgWG.Wait()
		if err != nil {
			log.Fatalf("HTTP 服务异常退出: %v", err)
		}
	case <-ctx.Done():
		log.Printf("收到退出信号，正在优雅关闭服务...")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := httpSrv.Shutdown(shutdownCtx); err != nil {
			log.Printf("HTTP 服务关闭异常: %v", err)
		}
		bgWG.Wait()
	}
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func proxyHint() string {
	for _, k := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy"} {
		if v := os.Getenv(k); v != "" {
			return k + "=" + v
		}
	}
	return "(none)"
}

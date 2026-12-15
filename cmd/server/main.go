package main

import (
	"log"
	"net/http"
	"os"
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

	srv := jobs.NewServer(store, web.IndexHTML)

	httpSrv := &http.Server{
		Addr:              ":" + port,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 15 * time.Second,
	}
	log.Printf("listening on :%s (DATA_DIR=%s, proxy=%s)", port, dataDir, proxyHint())
	if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("HTTP 服务异常退出: %v", err)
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

package main

import (
	"context"
	"database/sql"
	"errors"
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

	"github.com/j9kkk/dotamoment/internal/auth"
	"github.com/j9kkk/dotamoment/internal/billing"
	"github.com/j9kkk/dotamoment/internal/jobs"
	"github.com/j9kkk/dotamoment/internal/obs"
	"github.com/j9kkk/dotamoment/internal/payment"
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

	// Phase 2: 共享单写连接 jobs.db 初始化 auth / billing / payment 仓库与网关（wechat_v3 缺密钥 fail-fast）。
	authCfg := auth.ConfigFromEnv()
	pricingCfg := billing.PricingConfigFromEnv()
	payCfg := payment.ConfigFromEnv()
	adminDevOpen := envBool("ADMIN_DEV_OPEN", false)

	authStore, err := auth.NewStore(store.DB(), authCfg)
	if err != nil {
		logger.Error("init auth store failed", "error", err)
		os.Exit(1)
	}
	billingStore, err := billing.NewStore(store.DB(), pricingCfg)
	if err != nil {
		logger.Error("init billing store failed", "error", err)
		os.Exit(1)
	}
	policyEngine := billing.NewPolicyEngine(pricingCfg)

	payStore, err := payment.NewStore(store.DB())
	if err != nil {
		logger.Error("init payment store failed", "error", err)
		os.Exit(1)
	}
	payGateway, err := payment.NewGateway(payCfg)
	if err != nil {
		logger.Error("init payment gateway failed", "provider", payCfg.Provider, "error", err)
		os.Exit(1)
	}

	// AUTH_ENABLED=1 时必须在 RecoverInFlight 前注入单事务生命周期钩子，
	// 确保重启收口 analyzing->failed 任务时同步原子退还冻结积分/配额。
	if authCfg.Enabled {
		store.SetLifecycleHooks(jobs.NewBillingLifecycleHooks(authStore, billingStore))
	}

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

	srv := jobs.NewServer(store, web.SPAIndexHTML)
	if distFS, ok := web.DistFS(); ok {
		srv.WebFS = distFS
	}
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

	// Phase 2 账号、计费、支付与管理后台处理器装配（AUTH_ENABLED=0 时仍暴露 /api/auth/me 与 /api/billing/estimate 兼容前端）。
	authMiddleware := auth.NewMiddleware(authStore, authCfg)
	authHandlers := auth.NewHandlers(authStore, authCfg, auth.HandlerDeps{
		PaymentProvider: payGateway.Name(),
		RewardInviter:   pricingCfg.ReferralInviterCredits,
		RewardInvitee:   pricingCfg.ReferralInviteeCredits,
		GetBillingSummary: func(userID string) (*auth.BillingSummary, error) {
			acc, err := billingStore.GetAccount(userID)
			if err != nil {
				return nil, err
			}
			sub, err := billingStore.GetActiveSubscription(userID)
			if err != nil {
				return nil, err
			}
			return &auth.BillingSummary{
				Balance:      acc.Balance,
				Frozen:       acc.Frozen,
				Subscription: sub,
			}, nil
		},
		OnNewUser: func(ctx context.Context, userID string) error {
			return billingStore.GrantSignupBonus(userID)
		},
		GrantDevCredits: func(ctx context.Context, userID string, credits int, idemKey string) error {
			return billingStore.Grant(userID, credits, billing.LedgerKindAdminAdjust, billing.RefTypeSignup, userID, idemKey, "开发模式初始积分")
		},
		OnUserLogin: func(ctx context.Context, guestOwnerKey, userID string) error {
			_, err := store.MigrateGuestJobs(ctx, guestOwnerKey, userID)
			return err
		},
		ReferralStats: func(userID string) (*auth.ReferralStats, error) {
			st, err := billingStore.GetReferralStats(userID)
			if err != nil {
				return nil, err
			}
			return &auth.ReferralStats{
				InvitedCount:       st.InvitedCount,
				RewardedCount:      st.RewardedCount,
				TotalEarnedCredits: st.TotalEarnedCredits,
			}, nil
		},
		BindReferral: func(inviterID, inviteeID string) error {
			return billingStore.BindReferral(inviterID, inviteeID)
		},
	})
	billingHandlers := billing.NewHandlers(billingStore, policyEngine, billing.HandlerDeps{
		AuthEnabled:   authCfg.Enabled,
		HasMasterTape: store.HasMasterTape,
		GetGuestQuota: func(r *http.Request, id auth.Identity) (auth.GuestQuotaStatus, error) {
			return authStore.GetGuestQuota(id.GuestID, jobs.ClientIP(r, rateCfg.TrustProxyHeaders), time.Now())
		},
	})
	idAdapter := paymentIdentityAdapter{}
	paySvc := payment.NewService(
		payStore,
		payGateway,
		paymentCatalogAdapter{engine: policyEngine},
		paymentFulfillerAdapter{billingStore: billingStore},
		payCfg,
	)
	paySvc.SetLogger(logger)
	payHandlers := payment.NewHandlers(paySvc, idAdapter)
	adminBackend := &adminBackendAdapter{
		jobStore:           store,
		authStore:          authStore,
		billingStore:       billingStore,
		workers:            workers,
		workerOfflineAfter: workerOfflineAfter,
	}
	adminHandlers := payment.NewAdminHandlers(adminBackend, payStore, idAdapter, authCfg.Enabled, adminDevOpen)

	srv.AuthEnabled = authCfg.Enabled
	srv.AuthMiddleware = authMiddleware
	srv.AuthStore = authStore
	srv.AuthHandlers = authHandlers
	srv.BillingStore = billingStore
	srv.PolicyEngine = policyEngine
	srv.BillingHandlers = billingHandlers
	srv.PaymentHandlers = payHandlers
	srv.AdminHandlers = adminHandlers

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

	// 启动后台订单对账与过期关单协程，随 ctx 取消优雅退出。
	bgWG.Add(1)
	go func() {
		defer bgWG.Done()
		paySvc.StartReconciler(ctx)
	}()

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
			"auth_enabled", authCfg.Enabled,
			"dev_login_enabled", authCfg.DevLoginEnabled,
			"payment_provider", payGateway.Name(),
			"spa_embedded", srv.WebFS != nil,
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

type paymentCatalogAdapter struct {
	engine *billing.PolicyEngine
}

func (a paymentCatalogAdapter) GetSKU(code string) (payment.SKUInfo, bool) {
	sku, ok := a.engine.GetSKU(code)
	if !ok {
		return payment.SKUInfo{}, false
	}
	return payment.SKUInfo{
		Code:         sku.Code,
		Kind:         sku.Kind,
		Name:         sku.Name,
		Description:  sku.Description,
		AmountFen:    sku.AmountFen,
		Currency:     sku.Currency,
		Credits:      sku.Credits,
		PlanCode:     sku.PlanCode,
		DurationDays: sku.DurationDays,
		MonthlyQuota: sku.MonthlyQuota,
	}, true
}

type paymentFulfillerAdapter struct {
	billingStore *billing.Store
}

func (a paymentFulfillerAdapter) FulfillOrderTx(tx *sql.Tx, order *payment.Order, sku payment.SKUInfo) error {
	switch sku.Kind {
	case billing.SKUKindCredits:
		return a.billingStore.GrantTx(
			tx,
			order.UserID,
			sku.Credits,
			billing.LedgerKindTopup,
			billing.RefTypeOrder,
			order.OrderNo,
			"order:topup:"+order.OrderNo,
			"购买"+sku.Name,
		)
	case billing.SKUKindSubscription:
		_, err := a.billingStore.ActivateSubscriptionTx(
			tx,
			order.UserID,
			sku.PlanCode,
			sku.DurationDays,
			sku.MonthlyQuota,
			sku.Credits,
			order.OrderNo,
		)
		return err
	default:
		return fmt.Errorf("unsupported sku kind: %q", sku.Kind)
	}
}

type paymentIdentityAdapter struct{}

func (paymentIdentityAdapter) Caller(r *http.Request) payment.CallerInfo {
	id := auth.IdentityFromContext(r.Context())
	if !id.Authenticated || id.User == nil {
		return payment.CallerInfo{}
	}
	return payment.CallerInfo{
		UserID:        id.User.ID,
		Role:          id.User.Role,
		MPOpenID:      id.User.WeChatMPOpenID,
		Authenticated: true,
	}
}

type adminBackendAdapter struct {
	jobStore           *jobs.Store
	authStore          *auth.Store
	billingStore       *billing.Store
	workers            *jobs.WorkerRegistry
	workerOfflineAfter time.Duration
}

func (a *adminBackendAdapter) Overview(ctx context.Context) (*payment.AdminOverview, error) {
	now := time.Now()
	usersTotal, err := a.authStore.CountUsers()
	if err != nil {
		return nil, err
	}
	activeSubs, err := a.billingStore.CountActiveSubscriptions(now)
	if err != nil {
		return nil, err
	}
	jobsTotal, jobsToday, byStatus, err := a.jobStore.AdminJobStats(now)
	if err != nil {
		return nil, err
	}
	queueDepth, inflight, err := a.jobStore.QueueStats()
	if err != nil {
		return nil, err
	}
	var snap jobs.WorkerStatusSnapshot
	if a.workers != nil {
		snap = a.workers.Snapshot(now, a.workerOfflineAfter)
	}
	return &payment.AdminOverview{
		UsersTotal:    usersTotal,
		ActiveSubs:    activeSubs,
		JobsTotal:     jobsTotal,
		JobsToday:     jobsToday,
		JobsByStatus:  byStatus,
		QueueDepth:    queueDepth,
		InFlightJobs:  inflight,
		WorkerOnline:  snap.Online,
		ActiveWorkers: snap.ActiveWorkers,
	}, nil
}

func (a *adminBackendAdapter) ListJobs(ctx context.Context, filter payment.AdminJobFilter) ([]payment.AdminJobItem, int, error) {
	list, total, err := a.jobStore.AdminListJobs(filter.Status, filter.UserID, filter.Limit, filter.Offset)
	if err != nil {
		return nil, 0, err
	}
	items := make([]payment.AdminJobItem, 0, len(list))
	for _, j := range list {
		items = append(items, payment.AdminJobItem{
			JobID:        j.ID,
			UserID:       j.UserID,
			MatchID:      j.MatchID,
			Steam32ID:    j.Steam32ID,
			TemplateID:   j.TemplateID,
			Status:       j.Status,
			Stage:        j.Stage,
			Progress:     j.Progress,
			Priority:     j.Priority,
			CostCredits:  j.CostCredits,
			BillingState: j.BillingState,
			RetryCount:   j.RetryCount,
			WorkerID:     j.WorkerID,
			Error:        j.Error,
			CreatedAt:    j.CreatedAt.UTC(),
			UpdatedAt:    j.UpdatedAt.UTC(),
		})
	}
	return items, total, nil
}

func (a *adminBackendAdapter) ListUsers(ctx context.Context, q string, limit, offset int) ([]payment.AdminUserItem, int, error) {
	users, total, err := a.authStore.ListUsers(q, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	items := make([]payment.AdminUserItem, 0, len(users))
	for _, u := range users {
		item := payment.AdminUserItem{
			UserID:       u.ID,
			Role:         u.Role,
			Nickname:     u.Nickname,
			Steam32ID:    u.Steam32ID,
			ReferralCode: u.ReferralCode,
			Status:       u.Status,
			CreatedAt:    u.CreatedAt.UTC(),
		}
		if acc, aerr := a.billingStore.GetAccount(u.ID); aerr == nil && acc != nil {
			item.Balance = acc.Balance
			item.Frozen = acc.Frozen
		}
		if sub, serr := a.billingStore.GetActiveSubscription(u.ID); serr == nil && sub != nil {
			item.ActivePlan = sub.PlanCode
			exp := sub.ExpiresAt.UTC()
			item.SubExpiresAt = &exp
		}
		items = append(items, item)
	}
	return items, total, nil
}

func (a *adminBackendAdapter) AdjustUserCredits(ctx context.Context, userID string, delta int, reason, idempotencyKey, operatorID string) (*payment.AdminCreditAdjustResult, error) {
	if _, err := a.authStore.GetUserByID(userID); err != nil {
		if errors.Is(err, auth.ErrUserNotFound) {
			return nil, payment.ErrUserNotFound
		}
		return nil, err
	}
	res, err := a.billingStore.AdminAdjust(userID, delta, reason, idempotencyKey, operatorID)
	if err != nil {
		switch {
		case errors.Is(err, billing.ErrNegativeBalance):
			return nil, payment.ErrNegativeBalance
		case errors.Is(err, billing.ErrInvalidAmount):
			return nil, payment.ErrInvalidArgument
		default:
			return nil, err
		}
	}
	return &payment.AdminCreditAdjustResult{
		OK:       true,
		UserID:   res.UserID,
		Balance:  res.Balance,
		Frozen:   res.Frozen,
		LedgerID: res.LedgerID,
	}, nil
}

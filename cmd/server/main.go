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

	"github.com/j9kkk/dotamoment/internal/analytics"
	"github.com/j9kkk/dotamoment/internal/auth"
	"github.com/j9kkk/dotamoment/internal/billing"
	"github.com/j9kkk/dotamoment/internal/creator"
	"github.com/j9kkk/dotamoment/internal/jobs"
	"github.com/j9kkk/dotamoment/internal/notify"
	"github.com/j9kkk/dotamoment/internal/obs"
	"github.com/j9kkk/dotamoment/internal/payment"
	"github.com/j9kkk/dotamoment/internal/replay"
	"github.com/j9kkk/dotamoment/internal/storage"
	"github.com/j9kkk/dotamoment/internal/watcher"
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
	if err := auth.ValidateRuntimeConfig(authCfg); err != nil {
		logger.Error("invalid auth runtime config", "error", err)
		os.Exit(1)
	}
	pricingCfg := billing.PricingConfigFromEnv()
	payCfg := payment.ConfigFromEnv()
	if payCfg.WeChatJSAPIAppID == "" && authCfg.WeChatMPAppID != "" {
		payCfg.WeChatJSAPIAppID = authCfg.WeChatMPAppID
	}
	adminDevOpen := envBool("ADMIN_DEV_OPEN", false)

	authStore, err := auth.NewStore(store.DB(), authCfg)
	if err != nil {
		logger.Error("init auth store failed", "error", err)
		os.Exit(1)
	}
	if err := authStore.MigrateLifecycle(); err != nil {
		logger.Error("migrate auth lifecycle tables failed", "error", err)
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

	// Phase 3: 共享单写连接 jobs.db 初始化微信订阅消息推送、内容安全审核与漏斗埋点。
	notifyCfg := notify.ConfigFromEnv()
	notifyStore, err := notify.NewStore(store.DB())
	if err != nil {
		logger.Error("init notify store failed", "error", err)
		os.Exit(1)
	}
	notifyTM := notify.NewTokenManager(
		notifyCfg.MPAppID,
		notifyCfg.MPAppSecret,
		notify.WithBaseURL(notifyCfg.EffectiveWeChatAPIBaseURL()),
	)
	notifySender := notify.NewSender(notifyCfg, notifyTM, logger)
	notifyDispatcher := notify.NewDispatcher(notifyStore, notifySender, notifyCfg, logger)
	moderator := notify.NewModerator(notifyCfg, notifyTM, logger)

	analyticsCfg := analytics.ConfigFromEnv()
	analyticsStore, err := analytics.NewStore(store.DB(), analyticsCfg)
	if err != nil {
		logger.Error("init analytics store failed", "error", err)
		os.Exit(1)
	}

	// Phase 4: 共享单写连接 jobs.db 初始化创作者模板预设库与赛后自动监测仓库。
	creatorCfg := creator.ConfigFromEnv(authCfg.Enabled)
	presetStore, err := creator.NewPresetStore(store.DB())
	if err != nil {
		logger.Error("init creator preset store failed", "error", err)
		os.Exit(1)
	}
	watcherCfg := watcher.ConfigFromEnv(authCfg.Enabled)
	watcherStore, err := watcher.NewStore(store.DB())
	if err != nil {
		logger.Error("init watcher store failed", "error", err)
		os.Exit(1)
	}

	// AUTH_ENABLED=1 时必须在 RecoverInFlight 前注入单事务生命周期钩子，
	// 确保重启收口 analyzing->failed 任务时同步原子退还冻结积分/配额。
	if authCfg.Enabled {
		store.SetLifecycleHooks(jobs.NewBillingLifecycleHooks(authStore, billingStore))
	}
	store.SetOnJobCancelled(func(jobID string) error {
		_, err := notifyStore.DeletePendingByJob(jobID)
		return err
	})

	// 启动监听前先收口上次进程遗留的在途任务：
	// - analyzing（控制面进程内）立即收口并退款；
	// - rendering（独立渲染容器）仅重置超过租约宽限期的失联任务，避免控制面热重启打断正在录屏/合成的节点。
	reaperCfg := jobs.ReaperConfigFromEnv()
	requeued, failed, err := store.RecoverInFlightWithGrace(reaperCfg.RenderLeaseTimeout)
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
	cleanupCfg := jobs.CleanupConfigFromEnv()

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
	metricsReg := obs.NewMetrics()
	rateLimiter.Metrics = metricsReg
	metricsReg.SetOpenDota429Callback(func(consec int64, endpoint string) {
		if consec >= 3 && alerter != nil {
			alerter.Notify(
				context.Background(),
				"opendota_rate_limited",
				"warn",
				"OpenDota 连续 429 限流告警",
				fmt.Sprintf("OpenDota %s 接口已连续触发 %d 次 429 限流，请检查 OPENDOTA_API_KEY 或缓存配置", endpoint, consec),
				map[string]any{"consecutive_429": consec, "endpoint": endpoint},
			)
		}
	})
	odClient.OnHTTPStatus = metricsReg.RecordOpenDotaRequest

	backupCfg := jobs.BackupConfigFromEnv()
	dbBackuper := jobs.NewDBBackuper(store, backupCfg, storageProvider, logger)
	dbBackuper.SetResultCallback(func(res jobs.BackupResult, err error) {
		if err != nil {
			metricsReg.RecordBackupResult(false, 0)
			if alerter != nil {
				alerter.Notify(
					context.Background(),
					"sqlite_backup_failed",
					"error",
					"SQLite 在线热备失败告警",
					fmt.Sprintf("数据库在线热备失败: %v", err),
					map[string]any{"error": err.Error()},
				)
			}
			return
		}
		metricsReg.RecordBackupResult(true, res.CompletedAt.Unix())
	})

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
	srv.OutputsTTLDays = cleanupCfg.OutputsTTLDays()
	srv.PublicBaseURL = strings.TrimSpace(os.Getenv("PUBLIC_BASE_URL"))
	srv.Alerter = alerter
	srv.Logger = logger
	srv.Metrics = metricsReg
	srv.MetricsToken = jobs.MetricsTokenFromEnv()
	srv.Backuper = dbBackuper
	srv.AdminDevOpen = adminDevOpen
	srv.MasterSyncEnabled = jobs.MasterSyncEnabledFromEnv()
	srv.LocalNodeID = jobs.WorkerNodeIDFromEnv()
	srv.ClipsTTLDays = cleanupCfg.ClipsTTLDays()
	srv.PreviewCacheTTL = jobs.PreviewCacheTTLFromEnv()
	srv.PreviewTimeout = jobs.PreviewTimeoutFromEnv()
	srv.ShowcaseRequireApproval = jobs.ShowcaseRequireApprovalFromEnv()

	// Phase 2 账号、计费、支付与管理后台处理器装配（AUTH_ENABLED=0 时仍暴露 /api/auth/me 与 /api/billing/estimate 兼容前端）。
	authMiddleware := auth.NewMiddleware(authStore, authCfg)
	emailSender := auth.NewEmailSender(authCfg)
	authLifecycleHandlers := auth.NewLifecycleHandlers(authStore, authCfg, auth.LifecycleDeps{
		AuthEnabled:  authCfg.Enabled,
		AdminDevOpen: adminDevOpen,
		ModerateText: func(ctx context.Context, text, mpOpenID string) (bool, string) {
			if moderator == nil {
				return true, ""
			}
			res := moderator.CheckText(ctx, text, mpOpenID)
			return res.Allowed, res.Message
		},
		HasInFlightJobs: func(userID string) (bool, error) {
			var count int
			err := store.DB().QueryRow(
				`SELECT COUNT(*) FROM jobs WHERE user_id = ? AND status IN (?, ?, ?)`,
				userID, jobs.StatusAnalyzing, jobs.StatusReadyToRender, jobs.StatusRendering,
			).Scan(&count)
			return count > 0, err
		},
		CleanupUserData: func(ctx context.Context, userID string) error {
			tx, err := store.DB().BeginTx(ctx, nil)
			if err != nil {
				return err
			}
			defer tx.Rollback()
			for _, stmt := range []string{
				`DELETE FROM creator_presets WHERE user_id = ?`,
				`DELETE FROM match_watches WHERE user_id = ?`,
				`DELETE FROM watch_alerts WHERE user_id = ?`,
				`DELETE FROM job_subscriptions WHERE user_id = ?`,
			} {
				if _, err := tx.ExecContext(ctx, stmt, userID); err != nil {
					return err
				}
			}
			return tx.Commit()
		},
	})
	authHandlers := auth.NewHandlers(authStore, authCfg, auth.HandlerDeps{
		PaymentProvider:     payGateway.Name(),
		NotifyProvider:      notifyDispatcher.Provider(),
		SubscribeTemplateID: notifyDispatcher.DefaultTemplateID(),
		AdminDevOpen:        adminDevOpen,
		WatcherEnabled:      watcherCfg.Enabled,
		RewardInviter:       pricingCfg.ReferralInviterCredits,
		RewardInvitee:       pricingCfg.ReferralInviteeCredits,
		Mailer:              emailSender,
		Audit: func(actorID, targetUserID, action, result, clientIP, userAgent, detail string) {
			if err := authStore.RecordAudit(actorID, targetUserID, action, result, clientIP, userAgent, detail); err != nil {
				logger.Warn("record auth audit log failed", "action", action, "target_user_id", targetUserID, "error", err)
			}
		},
		ExtraRegister: authLifecycleHandlers.Register,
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
		OnUserRegistered: func(ctx context.Context, userID, clientType string) {
			src := analytics.SourceWeb
			if clientType == auth.ClientTypeMiniprogram {
				src = analytics.SourceMiniprogram
			}
			if err := analyticsStore.RecordServerEvent(analytics.Event{
				EventName: analytics.EventRegister,
				UserID:    userID,
				Source:    src,
				Meta: map[string]any{
					"client_type": clientType,
				},
			}); err != nil {
				logger.Warn("record register analytics event failed", "user_id", userID, "error", err)
			}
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
			milestones := make([]auth.ReferralMilestone, 0, len(st.Milestones))
			for _, m := range st.Milestones {
				milestones = append(milestones, auth.ReferralMilestone{
					Key:         m.Key,
					TargetCount: m.TargetCount,
					RewardKind:  m.RewardKind,
					RewardValue: m.RewardValue,
					RewardLabel: m.RewardLabel,
					Unlocked:    m.Unlocked,
					UnlockedAt:  m.UnlockedAt,
				})
			}
			var next *auth.NextReferralMilestone
			if st.NextMilestone != nil {
				next = &auth.NextReferralMilestone{
					Key:         st.NextMilestone.Key,
					TargetCount: st.NextMilestone.TargetCount,
					Remaining:   st.NextMilestone.Remaining,
					RewardLabel: st.NextMilestone.RewardLabel,
				}
			}
			return &auth.ReferralStats{
				InvitedCount:       st.InvitedCount,
				RewardedCount:      st.RewardedCount,
				TotalEarnedCredits: st.TotalEarnedCredits,
				Milestones:         milestones,
				NextMilestone:      next,
			}, nil
		},
		BindReferral: func(inviterID, inviteeID string) error {
			return billingStore.BindReferral(inviterID, inviteeID)
		},
	})
	authHandlers.SetStorageFeatures(storageProvider.Name(), cleanupCfg.OutputsTTLDays(), cleanupCfg.ClipsTTLDays())
	billingHandlers := billing.NewHandlers(billingStore, policyEngine, billing.HandlerDeps{
		AuthEnabled:     authCfg.Enabled,
		HasMasterTape:   srv.HasMasterTape,
		HasMatchPreview: store.HasValidPreview,
		GetMatchPreview: store.LookupPreviewMeta,
		GetGuestQuota: func(r *http.Request, id auth.Identity) (auth.GuestQuotaStatus, error) {
			return authStore.GetGuestQuota(id.GuestID, jobs.ClientIP(r, rateCfg.TrustProxyHeaders), time.Now())
		},
		EstimateQueue: srv.EstimateQueueForBilling,
		OnPromoRedeemed: func(r *http.Request, userID string, res *billing.PromoRedeemResult) {
			if analyticsStore == nil || res == nil {
				return
			}
			src := analytics.SourceWeb
			if r != nil {
				if rawSrc := strings.ToLower(strings.TrimSpace(r.Header.Get("X-DM-Source"))); analytics.IsValidSource(rawSrc) {
					src = rawSrc
				}
			}
			if err := analyticsStore.RecordServerEvent(analytics.Event{
				EventName: analytics.EventPromoRedeem,
				UserID:    userID,
				Source:    src,
				Meta: map[string]any{
					"code":            res.Code,
					"reward_kind":     res.RewardKind,
					"credits_granted": res.CreditsGranted,
					"trial_days":      res.TrialDays,
					"trial_quota":     res.TrialQuota,
				},
			}); err != nil {
				logger.Warn("record promo_redeem analytics event failed", "user_id", userID, "code", res.Code, "error", err)
			}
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
	paySvc.SetOnOrderRefundedTx(func(tx *sql.Tx, order *payment.Order, outcome payment.RefundOutcome, operatorID, reason string) error {
		if order == nil {
			return nil
		}
		detail := fmt.Sprintf(
			"order_no=%s user_id=%s amount_fen=%d clawed_back_credits=%d subscription_cancelled=%v reason=%s",
			order.OrderNo, order.UserID, order.AmountFen, outcome.ClawedBackCredits, outcome.SubscriptionCancelled, reason,
		)
		return authStore.RecordAuditTx(tx, operatorID, order.UserID, "order_refund", "ok", "", "", detail)
	})
	paySvc.SetOnOrderPaid(func(order *payment.Order) {
		if order == nil {
			return
		}
		src := analytics.SourceWeb
		if strings.EqualFold(strings.TrimSpace(order.Channel), payment.ChannelJSAPI) {
			src = analytics.SourceMiniprogram
		}
		tplID, terr := analyticsStore.LastSubmitTemplateForUser(order.UserID)
		if terr != nil {
			logger.Warn("lookup last submit template for paid order failed", "order_no", order.OrderNo, "user_id", order.UserID, "error", terr)
		}
		if err := analyticsStore.RecordServerEvent(analytics.Event{
			EventName:  analytics.EventOrderPaid,
			UserID:     order.UserID,
			Source:     src,
			TemplateID: tplID,
			Meta: map[string]any{
				"order_no":   order.OrderNo,
				"sku":        order.SKU,
				"amount_fen": order.AmountFen,
				"channel":    order.Channel,
			},
		}); err != nil {
			logger.Warn("record order_paid analytics event failed", "order_no", order.OrderNo, "error", err)
		}
	})
	payHandlers := payment.NewHandlers(paySvc, idAdapter)
	adminBackend := &adminBackendAdapter{
		jobStore:           store,
		authStore:          authStore,
		billingStore:       billingStore,
		workers:            workers,
		workerOfflineAfter: workerOfflineAfter,
		finishMu:           srv.FinishMutex(),
	}
	adminHandlers := payment.NewAdminHandlers(adminBackend, payStore, idAdapter, authCfg.Enabled, adminDevOpen)
	adminHandlers.SetPaymentService(paySvc)
	notifyHandlers := notify.NewHandlers(notifyStore, notifyJobLookupAdapter{store: store}, notifyIdentityAdapter{}, notifyCfg)
	analyticsHandlers := analytics.NewHandlers(analyticsStore, analyticsIdentityAdapter{}, authCfg.Enabled, adminDevOpen)

	entitlementAdapter := creatorEntitlementAdapter{
		authStore:    authStore,
		billingStore: billingStore,
	}
	creatorHandlers := creator.NewHandlers(creator.HandlerDeps{
		Presets:     presetStore,
		Jobs:        srv.NewCreatorJobLookup(),
		Identity:    creatorIdentityAdapter{},
		Entitlement: entitlementAdapter,
		Moderator:   creatorModeratorAdapter{moderator: moderator},
		Config:      creatorCfg,
	})
	matchWatcher := watcher.New(
		watcherStore,
		watcherMatchFetcherAdapter{client: odClient},
		entitlementAdapter,
		watcherCfg,
	)
	matchWatcher.SetAutoRenderer(watcherAutoRendererAdapter{srv: srv})
	matchWatcher.SetAlertNotifier(newWatcherAlertNotifierAdapter(authStore, emailSender, notifySender, notifyCfg, logger))
	watcherHandlers := watcher.NewHandlers(watcher.HandlerDeps{
		Store:       watcherStore,
		Watcher:     matchWatcher,
		Identity:    watcherIdentityAdapter{},
		Entitlement: entitlementAdapter,
		Config:      watcherCfg,
	})

	srv.AuthEnabled = authCfg.Enabled
	srv.AuthMiddleware = authMiddleware
	srv.AuthStore = authStore
	srv.AuthHandlers = authHandlers
	srv.BillingStore = billingStore
	srv.PolicyEngine = policyEngine
	srv.WirePolicyTemplates(policyEngine)
	srv.BillingHandlers = billingHandlers
	srv.PaymentHandlers = payHandlers
	srv.AdminHandlers = adminHandlers
	srv.Moderator = moderator
	srv.NotifyHandlers = notifyHandlers
	srv.NotifyDispatcher = notifyDispatcher
	srv.AnalyticsStore = analyticsStore
	srv.AnalyticsHandlers = analyticsHandlers
	srv.CreatorHandlers = creatorHandlers
	srv.WatcherHandlers = watcherHandlers
	srv.WatcherStore = watcherStore

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	var bgWG sync.WaitGroup

	// 启动后台单机防爆盘 TTL/LRU 清理器，随 ctx 取消优雅退出。
	cleaner := jobs.NewCleaner(store, cleanupCfg)
	cleaner.SetSkipMarkMediaExpired(storageProvider.Name() == storage.BackendS3)
	cleaner.SetMasterTapePruneCallback(func(tape jobs.MasterTape) {
		jobs.DeleteMasterTapeS3Objects(storageProvider, tape)
	})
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
	reaper := jobs.NewReaper(store, reaperCfg)
	reaper.SetFinishMutex(srv.FinishMutex())
	reaper.SetWorkerRegistry(workers)
	reaper.SetAlerter(alerter)
	reaper.SetLogger(logger)
	reaper.SetOnJobFailed(srv.OnJobTerminalFailed)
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

	// 定期清理过期的 OpenDota 持久化缓存条目与 match_previews 预览缓存，防止 SQLite 无限增长。
	bgWG.Add(1)
	go func() {
		defer bgWG.Done()
		pruneCaches := func() {
			now := time.Now()
			if odCache != nil {
				if n, perr := odCache.Prune(now); perr != nil {
					logger.Warn("prune opendota cache failed", "error", perr)
				} else if n > 0 {
					logger.Debug("pruned expired opendota cache entries", "removed", n)
				}
			}
			if n, perr := store.PrunePreviews(now); perr != nil {
				logger.Warn("prune match previews failed", "error", perr)
			} else if n > 0 {
				logger.Debug("pruned expired match previews", "removed", n)
			}
			if n, perr := authStore.PruneExpiredSessions(now); perr != nil {
				logger.Warn("prune expired sessions failed", "error", perr)
			} else if n > 0 {
				logger.Debug("pruned expired auth sessions", "removed", n)
			}
			if n, perr := authStore.PruneGuestDailyUsage(now, 7); perr != nil {
				logger.Warn("prune guest daily usage failed", "error", perr)
			} else if n > 0 {
				logger.Debug("pruned old guest daily usage", "removed", n)
			}
			if n, perr := authStore.PruneVerificationCodes(now); perr != nil {
				logger.Warn("prune verification codes failed", "error", perr)
			} else if n > 0 {
				logger.Debug("pruned expired verification codes", "removed", n)
			}
			if n, perr := authStore.PruneAuditLogs(now, 180); perr != nil {
				logger.Warn("prune auth audit logs failed", "error", perr)
			} else if n > 0 {
				logger.Debug("pruned old auth audit logs", "removed", n)
			}
		}
		pruneCaches()
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				pruneCaches()
			}
		}
	}()

	// Phase 4: 仅当 WATCHER_ENABLED=1 时启动后台错峰赛后自动监测协程，随 ctx 取消优雅退出。
	if watcherCfg.Enabled {
		bgWG.Add(1)
		go func() {
			defer bgWG.Done()
			matchWatcher.Run(ctx)
		}()
		logger.Info("post-match watcher started",
			"interval", watcherCfg.Interval.String(),
			"stagger", watcherCfg.Stagger.String(),
			"max_per_tick", watcherCfg.MaxPerTick,
		)
	}

	// 启动后台订单对账与过期关单协程，随 ctx 取消优雅退出。
	bgWG.Add(1)
	go func() {
		defer bgWG.Done()
		paySvc.StartReconciler(ctx)
	}()

	// Phase 3: 启动后台过期埋点定期清理协程，随 ctx 取消优雅退出。
	bgWG.Add(1)
	go func() {
		defer bgWG.Done()
		analyticsStore.StartPruner(ctx, logger)
	}()

	// Phase 5 (Stage C): 若配置 BACKUP_INTERVAL_HOURS > 0，启动 SQLite 在线热备后台协程。
	if backupCfg.Interval > 0 {
		dbBackuper.Start(ctx)
		logger.Info("sqlite online backuper started",
			"interval", backupCfg.Interval.String(),
			"keep_days", backupCfg.KeepDays,
			"max_files", backupCfg.MaxFiles,
			"upload_s3", backupCfg.UploadS3,
		)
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
			"auth_enabled", authCfg.Enabled,
			"email_provider", emailSender.Provider(),
			"email_verify_required", authCfg.EmailVerifyRequired,
			"dev_login_enabled", authCfg.DevLoginEnabled,
			"payment_provider", payGateway.Name(),
			"notify_provider", notifyDispatcher.Provider(),
			"moderation_enabled", notifyCfg.ModerationEnabled,
			"wechat_msg_sec_check", notifyCfg.WeChatMsgSecCheck,
			"analytics_retention_days", analyticsCfg.RetentionDays,
			"preview_cache_ttl", srv.PreviewCacheTTL.String(),
			"preview_timeout", srv.PreviewTimeout.String(),
			"jianying_max_bundle_mib", creatorCfg.MaxBundleBytes>>20,
			"watcher_enabled", watcherCfg.Enabled,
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
		notifyDispatcher.Close()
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
		notifyDispatcher.Close()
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

func (a paymentFulfillerAdapter) RefundOrderTx(tx *sql.Tx, order *payment.Order, sku payment.SKUInfo, operatorID, reason string) (payment.RefundOutcome, error) {
	var out payment.RefundOutcome
	switch sku.Kind {
	case billing.SKUKindCredits:
		if sku.Credits > 0 {
			clawed, err := a.billingStore.ClawbackCreditsTx(tx, order.UserID, sku.Credits, order.OrderNo, operatorID, reason)
			if err != nil {
				return out, err
			}
			out.ClawedBackCredits = clawed
		}
	case billing.SKUKindSubscription:
		cancelled, err := a.billingStore.RevokeSubscriptionForOrderTx(tx, order.UserID, sku.DurationDays, order.OrderNo)
		if err != nil {
			return out, err
		}
		out.SubscriptionCancelled = cancelled
		if sku.Credits > 0 {
			clawed, err := a.billingStore.ClawbackCreditsTx(tx, order.UserID, sku.Credits, order.OrderNo, operatorID, reason)
			if err != nil {
				return out, err
			}
			out.ClawedBackCredits = clawed
		}
	}
	return out, nil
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

type notifyIdentityAdapter struct{}

func (notifyIdentityAdapter) Caller(r *http.Request) notify.CallerInfo {
	id := auth.IdentityFromContext(r.Context())
	if !id.Authenticated || id.User == nil {
		return notify.CallerInfo{}
	}
	return notify.CallerInfo{
		UserID:        id.User.ID,
		Role:          id.User.Role,
		MPOpenID:      id.User.WeChatMPOpenID,
		Authenticated: true,
	}
}

type notifyJobLookupAdapter struct {
	store *jobs.Store
}

func (a notifyJobLookupAdapter) GetJobSummary(jobID string) (*notify.JobSummary, error) {
	job, err := a.store.Get(jobID)
	if err != nil {
		if errors.Is(err, jobs.ErrNotFound) {
			return nil, notify.ErrJobNotFound
		}
		return nil, err
	}
	return &notify.JobSummary{
		JobID:      job.ID,
		UserID:     job.UserID,
		Status:     job.Status,
		ShareToken: job.ShareToken,
	}, nil
}

type analyticsIdentityAdapter struct{}

func (analyticsIdentityAdapter) Caller(r *http.Request) analytics.CallerInfo {
	id := auth.IdentityFromContext(r.Context())
	info := analytics.CallerInfo{
		GuestID:       id.GuestID,
		Authenticated: id.Authenticated && id.User != nil,
	}
	if id.Authenticated && id.User != nil {
		info.UserID = id.User.ID
		info.Role = id.User.Role
	}
	return info
}

type adminBackendAdapter struct {
	jobStore           *jobs.Store
	authStore          *auth.Store
	billingStore       *billing.Store
	workers            *jobs.WorkerRegistry
	workerOfflineAfter time.Duration
	finishMu           *sync.Mutex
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
	workerItems := make([]payment.AdminWorkerItem, 0)
	if a.workers != nil {
		snap = a.workers.Snapshot(now, a.workerOfflineAfter)
		for _, w := range a.workers.ListWorkers(now, a.workerOfflineAfter) {
			workerItems = append(workerItems, payment.AdminWorkerItem{
				WorkerID:    w.WorkerID,
				Capability:  w.Capability,
				Online:      w.Online,
				FirstSeenAt: w.FirstSeenAt,
				LastSeenAt:  w.LastSeenAt,
				LastSeenSec: w.LastSeenSec,
				UptimeSec:   w.UptimeSec,
				JobsClaimed: w.JobsClaimed,
			})
		}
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
		WorkerCount:   snap.ActiveWorkers,
		Workers:       workerItems,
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
			IsPublic:     j.IsPublic,
			IsFeatured:   j.IsFeatured,
			ViewCount:    j.ViewCount,
			LikeCount:    j.LikeCount,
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
			Email:        u.Email,
			Phone:        u.Phone,
			WeChatBound:  u.WeChatBound,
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
	_ = a.authStore.RecordAudit(
		operatorID,
		userID,
		"admin_adjust_credits",
		"ok",
		"",
		"",
		fmt.Sprintf("delta=%d balance=%d ledger_id=%d reason=%s", delta, res.Balance, res.LedgerID, reason),
	)
	return &payment.AdminCreditAdjustResult{
		OK:       true,
		UserID:   res.UserID,
		Balance:  res.Balance,
		Frozen:   res.Frozen,
		LedgerID: res.LedgerID,
	}, nil
}

func (a *adminBackendAdapter) UpdateUserStatus(ctx context.Context, userID, status, operatorID, reason string) (string, int64, error) {
	u, revoked, err := a.authStore.UpdateUserStatus(userID, status)
	if err != nil {
		if errors.Is(err, auth.ErrUserNotFound) {
			return "", 0, payment.ErrUserNotFound
		}
		return "", 0, err
	}
	actor := strings.TrimSpace(operatorID)
	if actor == "" {
		actor = adminActorFromContext(ctx)
	}
	detail := fmt.Sprintf("status=%s revoked_sessions=%d", u.Status, revoked)
	if r := strings.TrimSpace(reason); r != "" {
		detail += " reason=" + r
	}
	_ = a.authStore.RecordAudit(
		actor,
		userID,
		"admin_update_status",
		"ok",
		"",
		"",
		detail,
	)
	return u.Status, revoked, nil
}

func (a *adminBackendAdapter) UpdateUserRole(ctx context.Context, userID, role, operatorID, reason string) (string, error) {
	u, err := a.authStore.UpdateUserRole(userID, role)
	if err != nil {
		if errors.Is(err, auth.ErrUserNotFound) {
			return "", payment.ErrUserNotFound
		}
		return "", err
	}
	actor := strings.TrimSpace(operatorID)
	if actor == "" {
		actor = adminActorFromContext(ctx)
	}
	detail := fmt.Sprintf("role=%s", u.Role)
	if r := strings.TrimSpace(reason); r != "" {
		detail += " reason=" + r
	}
	_ = a.authStore.RecordAudit(
		actor,
		userID,
		"admin_update_role",
		"ok",
		"",
		"",
		detail,
	)
	return u.Role, nil
}

func (a *adminBackendAdapter) CancelJob(ctx context.Context, jobID, operatorID, reason string) (*payment.AdminJobCancelResult, error) {
	msg := "已由管理员强制终止（已退还积分/配额）"
	trimmedReason := strings.TrimSpace(reason)
	if trimmedReason != "" {
		msg = "已由管理员强制终止：" + trimmedReason
	}
	if a.finishMu != nil {
		a.finishMu.Lock()
	}
	cancelledJob, err := a.jobStore.CancelWithMessage(jobID, msg)
	if a.finishMu != nil {
		a.finishMu.Unlock()
	}
	if err != nil {
		switch {
		case errors.Is(err, jobs.ErrNotFound):
			return nil, payment.ErrJobNotFound
		case errors.Is(err, jobs.ErrJobNotCancellable):
			return nil, payment.ErrJobNotCancellable
		default:
			return nil, err
		}
	}
	actor := strings.TrimSpace(operatorID)
	if actor == "" {
		actor = adminActorFromContext(ctx)
	}
	refunded := cancelledJob.BillingState == jobs.BillingStateRefunded
	detail := fmt.Sprintf("job_id=%s billing_state=%s refunded=%v", cancelledJob.ID, cancelledJob.BillingState, refunded)
	if trimmedReason != "" {
		detail += " reason=" + trimmedReason
	}
	_ = a.authStore.RecordAudit(
		actor,
		cancelledJob.UserID,
		"admin_job_cancel",
		"ok",
		"",
		"",
		detail,
	)
	return &payment.AdminJobCancelResult{
		OK:           true,
		JobID:        cancelledJob.ID,
		UserID:       cancelledJob.UserID,
		Status:       cancelledJob.Status,
		BillingState: cancelledJob.BillingState,
		Refunded:     refunded,
		Reason:       trimmedReason,
	}, nil
}

func (a *adminBackendAdapter) FeatureJob(ctx context.Context, jobID string, isFeatured, isPublic *bool, operatorID, reason string) (*payment.AdminJobFeatureResult, error) {
	updated, err := a.jobStore.AdminSetJobShowcase(jobID, isFeatured, isPublic)
	if err != nil {
		switch {
		case errors.Is(err, jobs.ErrNotFound):
			return nil, payment.ErrJobNotFound
		case errors.Is(err, jobs.ErrJobNotDone):
			return nil, payment.ErrJobNotDone
		default:
			return nil, err
		}
	}
	actor := strings.TrimSpace(operatorID)
	if actor == "" {
		actor = adminActorFromContext(ctx)
	}
	detail := fmt.Sprintf("job_id=%s is_public=%v is_featured=%v", updated.ID, updated.IsPublic, updated.IsFeatured)
	if r := strings.TrimSpace(reason); r != "" {
		detail += " reason=" + r
	}
	_ = a.authStore.RecordAudit(
		actor,
		updated.UserID,
		"admin_job_feature",
		"ok",
		"",
		"",
		detail,
	)
	return &payment.AdminJobFeatureResult{
		OK:         true,
		JobID:      updated.ID,
		IsPublic:   updated.IsPublic,
		IsFeatured: updated.IsFeatured,
	}, nil
}

func (a *adminBackendAdapter) ListPromos(ctx context.Context, limit, offset int) ([]payment.AdminPromoItem, int, error) {
	list, total, err := a.billingStore.ListPromoCodes(limit, offset)
	if err != nil {
		return nil, 0, err
	}
	items := make([]payment.AdminPromoItem, 0, len(list))
	for _, p := range list {
		items = append(items, toAdminPromoItem(p))
	}
	return items, total, nil
}

func (a *adminBackendAdapter) CreatePromos(ctx context.Context, req payment.AdminCreatePromoRequest, operatorID string) ([]payment.AdminPromoItem, error) {
	created, err := a.billingStore.CreatePromoCodes(billing.CreatePromoInput{
		Code:          req.Code,
		Prefix:        req.Prefix,
		Count:         req.Count,
		RewardKind:    req.RewardKind,
		CreditsAmount: req.CreditsAmount,
		TrialDays:     req.TrialDays,
		TrialQuota:    req.TrialQuota,
		MaxUses:       req.MaxUses,
		PerUserLimit:  req.PerUserLimit,
		Campaign:      req.Campaign,
		ExpiresAt:     req.ExpiresAt,
		Note:          req.Note,
	})
	if err != nil {
		switch {
		case errors.Is(err, billing.ErrPromoCodeConflict):
			return nil, payment.ErrPromoCodeConflict
		case errors.Is(err, billing.ErrPromoInvalid):
			return nil, fmt.Errorf("%w: %v", payment.ErrInvalidArgument, err)
		default:
			return nil, err
		}
	}
	actor := strings.TrimSpace(operatorID)
	if actor == "" {
		actor = adminActorFromContext(ctx)
	}
	firstCode := ""
	if len(created) > 0 {
		firstCode = created[0].Code
	}
	_ = a.authStore.RecordAudit(
		actor,
		"",
		"admin_promo_create",
		"ok",
		"",
		"",
		fmt.Sprintf("count=%d first_code=%s reward_kind=%s campaign=%s", len(created), firstCode, req.RewardKind, strings.TrimSpace(req.Campaign)),
	)
	items := make([]payment.AdminPromoItem, 0, len(created))
	for _, p := range created {
		items = append(items, toAdminPromoItem(p))
	}
	return items, nil
}

func (a *adminBackendAdapter) UpdatePromo(ctx context.Context, id, status string, note *string, operatorID string) (*payment.AdminPromoItem, error) {
	updated, err := a.billingStore.UpdatePromoCode(id, status, note)
	if err != nil {
		switch {
		case errors.Is(err, billing.ErrPromoNotFound):
			return nil, payment.ErrPromoNotFound
		case errors.Is(err, billing.ErrPromoInvalid):
			return nil, fmt.Errorf("%w: %v", payment.ErrInvalidArgument, err)
		default:
			return nil, err
		}
	}
	actor := strings.TrimSpace(operatorID)
	if actor == "" {
		actor = adminActorFromContext(ctx)
	}
	_ = a.authStore.RecordAudit(
		actor,
		"",
		"admin_promo_update",
		"ok",
		"",
		"",
		fmt.Sprintf("promo_id=%s code=%s status=%s", updated.ID, updated.Code, updated.Status),
	)
	item := toAdminPromoItem(*updated)
	return &item, nil
}

func toAdminPromoItem(p billing.PromoCode) payment.AdminPromoItem {
	return payment.AdminPromoItem{
		ID:            p.ID,
		Code:          p.Code,
		RewardKind:    p.RewardKind,
		CreditsAmount: p.CreditsAmount,
		TrialDays:     p.TrialDays,
		TrialQuota:    p.TrialQuota,
		MaxUses:       p.MaxUses,
		UsedCount:     p.UsedCount,
		PerUserLimit:  p.PerUserLimit,
		Campaign:      p.Campaign,
		Status:        p.Status,
		ExpiresAt:     p.ExpiresAt,
		Note:          p.Note,
		CreatedAt:     p.CreatedAt,
		UpdatedAt:     p.UpdatedAt,
	}
}

func adminActorFromContext(ctx context.Context) string {
	id := auth.IdentityFromContext(ctx)
	if id.Authenticated && id.User != nil && strings.TrimSpace(id.User.ID) != "" {
		return id.User.ID
	}
	return "dev_admin"
}

type creatorIdentityAdapter struct{}

func (creatorIdentityAdapter) Caller(r *http.Request) creator.CallerInfo {
	id := auth.IdentityFromContext(r.Context())
	if !id.Authenticated || id.User == nil {
		return creator.CallerInfo{}
	}
	return creator.CallerInfo{
		UserID:        id.User.ID,
		Role:          id.User.Role,
		MPOpenID:      id.User.WeChatMPOpenID,
		Authenticated: true,
	}
}

type watcherIdentityAdapter struct{}

func (watcherIdentityAdapter) Caller(r *http.Request) watcher.CallerInfo {
	id := auth.IdentityFromContext(r.Context())
	if !id.Authenticated || id.User == nil {
		return watcher.CallerInfo{}
	}
	return watcher.CallerInfo{
		UserID:        id.User.ID,
		Role:          id.User.Role,
		Steam32ID:     id.User.Steam32ID,
		Authenticated: true,
	}
}

type creatorEntitlementAdapter struct {
	authStore    *auth.Store
	billingStore *billing.Store
}

func (a creatorEntitlementAdapter) HasCreatorSubscription(userID string) (bool, error) {
	uid := strings.TrimSpace(userID)
	if uid == "" {
		return false, nil
	}
	if a.authStore != nil {
		if u, err := a.authStore.GetUserByID(uid); err == nil && u != nil && u.Role == auth.RoleAdmin {
			return true, nil
		}
	}
	if a.billingStore == nil {
		return false, nil
	}
	sub, err := a.billingStore.GetActiveSubscription(uid)
	if err != nil {
		return false, err
	}
	return sub != nil && sub.IsActive(time.Now()), nil
}

type creatorModeratorAdapter struct {
	moderator *notify.Moderator
}

func (a creatorModeratorAdapter) CheckText(ctx context.Context, text, mpOpenID string) (bool, string) {
	if a.moderator == nil {
		return true, ""
	}
	res := a.moderator.CheckText(ctx, text, mpOpenID)
	return res.Allowed, res.Message
}

type watcherMatchFetcherAdapter struct {
	client *replay.Client
}

func (a watcherMatchFetcherAdapter) RecentMatches(ctx context.Context, steam32ID int64) ([]watcher.RecentMatch, error) {
	if a.client == nil {
		return nil, errors.New("opendota client not configured")
	}
	matches, _, err := a.client.RecentMatchesWithMeta(ctx, steam32ID)
	if err != nil {
		if errors.Is(err, replay.ErrRateLimited) {
			return nil, watcher.ErrRateLimited
		}
		return nil, err
	}
	out := make([]watcher.RecentMatch, 0, len(matches))
	for _, m := range matches {
		out = append(out, watcher.RecentMatch{
			MatchID:       m.MatchID,
			HeroID:        m.HeroID,
			HeroCN:        m.HeroCN,
			Win:           m.Win,
			Kills:         m.Kills,
			Deaths:        m.Deaths,
			Assists:       m.Assists,
			Duration:      m.Duration,
			StartTime:     m.StartTime,
			ReplayExpired: m.ReplayExpired,
		})
	}
	return out, nil
}

type watcherAutoRendererAdapter struct {
	srv *jobs.Server
}

func (a watcherAutoRendererAdapter) EnqueueAutoRender(ctx context.Context, req watcher.AutoRenderRequest) (string, error) {
	if a.srv == nil {
		return "", nil
	}
	return a.srv.EnqueueCreatorAutoRender(ctx, req.UserID, req.MatchID, req.Steam32ID)
}

type watcherAlertNotifierAdapter struct {
	authStore    *auth.Store
	mailer       auth.EmailSender
	notifySender notify.Sender
	notifyCfg    notify.Config
	logger       interface{ Warn(msg string, args ...any) }

	mu       sync.Mutex
	cooldown map[string]time.Time
}

func newWatcherAlertNotifierAdapter(
	authStore *auth.Store,
	mailer auth.EmailSender,
	notifySender notify.Sender,
	notifyCfg notify.Config,
	logger interface{ Warn(msg string, args ...any) },
) *watcherAlertNotifierAdapter {
	return &watcherAlertNotifierAdapter{
		authStore:    authStore,
		mailer:       mailer,
		notifySender: notifySender,
		notifyCfg:    notifyCfg,
		logger:       logger,
		cooldown:     make(map[string]time.Time),
	}
}

func (a *watcherAlertNotifierAdapter) NotifyAlert(ctx context.Context, ev watcher.AlertNotifyEvent) error {
	if a == nil || a.authStore == nil {
		return nil
	}
	uid := strings.TrimSpace(ev.UserID)
	if uid == "" {
		return nil
	}

	now := time.Now()
	a.mu.Lock()
	if prev, ok := a.cooldown[uid]; ok && now.Sub(prev) < 5*time.Minute {
		a.mu.Unlock()
		return nil
	}
	a.cooldown[uid] = now
	a.mu.Unlock()

	u, err := a.authStore.GetUserByID(uid)
	if err != nil || u == nil {
		return nil
	}

	hero := strings.TrimSpace(ev.Alert.HeroCN)
	if hero == "" {
		hero = "Dota 2 英雄"
	}
	kda := fmt.Sprintf("%d/%d/%d", ev.Alert.Kills, ev.Alert.Deaths, ev.Alert.Assists)

	if ev.EmailNotify && u.EmailVerified && strings.TrimSpace(u.Email) != "" {
		if ps, ok := a.mailer.(auth.PlainEmailSender); ok {
			subject := fmt.Sprintf("【Dota Moment】赛后高光提醒：%s %s", hero, kda)
			body := fmt.Sprintf(
				"您好 %s，\r\n\r\n监测到您的对局 %d（%s，KDA %s）触发高光提醒：%s。\r\n",
				u.Nickname, ev.Alert.MatchID, hero, kda, ev.Alert.Reason,
			)
			if ev.AutoJobID != "" {
				body += fmt.Sprintf("系统已使用您的创作者月卡额度自动入队渲染（任务 ID：%s）。\r\n", ev.AutoJobID)
			} else {
				body += "登录 Dota Moment 即可一键生成高光成片。\r\n"
			}
			body += "\r\n—— Dota Moment 团队\r\n"
			if serr := ps.SendPlainEmail(ctx, u.Email, subject, body); serr != nil && a.logger != nil {
				a.logger.Warn("watcher email alert notify failed", "user_id", uid, "match_id", ev.Alert.MatchID, "error", serr)
			}
		}
	}

	if ev.NotifyWeChat && a.notifySender != nil && strings.TrimSpace(u.WeChatMPOpenID) != "" {
		tplID := a.notifyCfg.EffectiveTemplateID()
		if tplID != "" {
			statusText := "发现高光局"
			if ev.AutoJobID != "" {
				statusText = "已自动入队"
			}
			msg := notify.SubscribeMessage{
				ToUser:           strings.TrimSpace(u.WeChatMPOpenID),
				TemplateID:       tplID,
				Page:             "pages/studio/index",
				MiniProgramState: a.notifyCfg.EffectiveMiniProgramState(),
				Lang:             "zh_CN",
				Data: map[string]notify.SubscribeField{
					"thing1":  {Value: fmt.Sprintf("%s %s", hero, kda)},
					"phrase2": {Value: statusText},
					"time3":   {Value: now.UTC().Format("2006-01-02 15:04")},
				},
			}
			if serr := a.notifySender.Send(ctx, msg); serr != nil && a.logger != nil {
				a.logger.Warn("watcher wechat alert notify failed", "user_id", uid, "match_id", ev.Alert.MatchID, "error", serr)
			}
		}
	}
	return nil
}

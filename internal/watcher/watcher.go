package watcher

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strings"
	"time"
)

const firstScanMaxAgeSec = 24 * 3600

// EvaluateMatchAlert 判断单场对局是否达到高光提醒门槛（对齐 docs/phase4-spec.md §2.4.2）。
func EvaluateMatchAlert(m RecentMatch, minKills int) (bool, string) {
	if m.ReplayExpired {
		return false, ""
	}
	if minKills == 0 {
		minKills = DefaultMinKills
	}
	if minKills < MinAllowedKills {
		minKills = MinAllowedKills
	}
	if minKills > MaxAllowedKills {
		minKills = MaxAllowedKills
	}

	if m.Kills >= minKills {
		return true, fmt.Sprintf("单场 %d 杀高光对局", m.Kills)
	}

	kdaMinKills := minKills - 2
	if kdaMinKills < 8 {
		kdaMinKills = 8
	}
	kda := float64(m.Kills+m.Assists) / math.Max(1, float64(m.Deaths))
	if m.Win && m.Kills >= kdaMinKills && kda >= 6.0 {
		return true, fmt.Sprintf("超高 KDA 胜局 (%d/%d/%d)", m.Kills, m.Deaths, m.Assists)
	}
	return false, ""
}

// CheckResult 描述单次对某用户执行赛后高光检测的结果。
type CheckResult struct {
	CheckedMatches int
	NewAlerts      []WatchAlert
}

// Watcher 执行单用户手动检测与低 QPS 错峰后台定时巡检。
type Watcher struct {
	store         *Store
	fetcher       MatchFetcher
	entitlement   EntitlementChecker
	autoRenderer  AutoRenderer
	alertNotifier AlertNotifier
	cfg           Config
	logger        *slog.Logger
}

// SetAutoRenderer 注入可选的创作者月卡赛后自动渲染入队钩子。
func (w *Watcher) SetAutoRenderer(r AutoRenderer) {
	if w != nil {
		w.autoRenderer = r
	}
}

// SetAlertNotifier 注入可选的高光提醒触达钩子（微信订阅消息 / 已验证邮箱）。
func (w *Watcher) SetAlertNotifier(n AlertNotifier) {
	if w != nil {
		w.alertNotifier = n
	}
}

// New 构造赛后自动监测器。
func New(store *Store, fetcher MatchFetcher, entitlement EntitlementChecker, cfg Config) *Watcher {
	return &Watcher{
		store:       store,
		fetcher:     fetcher,
		entitlement: entitlement,
		cfg:         normalizeConfig(cfg),
		logger:      slog.Default(),
	}
}

func (w *Watcher) now() time.Time {
	if w.cfg.NowFunc != nil {
		return w.cfg.NowFunc()
	}
	return time.Now()
}

// CheckUser 拉取指定用户的最近对局，应用首扫水位线保护并幂等写入新提醒。
// 全程不在 SQLite 事务内发起上游 HTTP 请求。
func (w *Watcher) CheckUser(ctx context.Context, userID string) (*CheckResult, error) {
	if w.store == nil || w.fetcher == nil {
		return nil, errors.New("watcher: store or fetcher is nil")
	}
	uid := strings.TrimSpace(userID)
	watch, err := w.store.GetWatch(uid)
	if err != nil {
		return nil, err
	}
	if watch == nil {
		return nil, ErrWatchNotConfigured
	}

	matches, err := w.fetcher.RecentMatches(ctx, watch.Steam32ID)
	nowTime := w.now().UTC()
	nowUnix := nowTime.Unix()
	if err != nil {
		_ = w.store.TouchLastChecked(uid, nowUnix)
		return nil, err
	}

	newLastSeen := watch.LastSeenMatchID
	for _, m := range matches {
		if m.MatchID > newLastSeen {
			newLastSeen = m.MatchID
		}
	}

	var candidates []RecentMatch
	if watch.LastSeenMatchID == 0 {
		// 首扫水位线保护：仅评估最新 1 场且距离当前 <= 24 小时的对局，并将水位线推至最大 match_id。
		if len(matches) > 0 {
			newest := matches[0]
			for _, m := range matches[1:] {
				if m.MatchID > newest.MatchID || (m.MatchID == newest.MatchID && m.StartTime > newest.StartTime) {
					newest = m
				}
			}
			if newest.StartTime > 0 && nowUnix-newest.StartTime <= firstScanMaxAgeSec {
				candidates = append(candidates, newest)
			}
		}
	} else {
		for _, m := range matches {
			if m.MatchID > watch.LastSeenMatchID {
				candidates = append(candidates, m)
			}
		}
		sort.Slice(candidates, func(i, j int) bool {
			return candidates[i].MatchID < candidates[j].MatchID
		})
	}

	newAlerts := make([]WatchAlert, 0)
	for _, m := range candidates {
		ok, reason := EvaluateMatchAlert(m, watch.MinKills)
		if !ok {
			continue
		}
		inserted, created, err := w.store.InsertAlert(WatchAlert{
			UserID:    uid,
			MatchID:   m.MatchID,
			Steam32ID: watch.Steam32ID,
			HeroCN:    m.HeroCN,
			Kills:     m.Kills,
			Deaths:    m.Deaths,
			Assists:   m.Assists,
			Win:       m.Win,
			Reason:    reason,
			Status:    StatusUnread,
			CreatedAt: nowTime,
		})
		if err != nil {
			w.logger.Warn("watcher insert alert failed", "user_id", uid, "match_id", m.MatchID, "err", err)
			continue
		}
		if created && inserted != nil {
			if watch.AutoRender && w.autoRenderer != nil {
				dailyLimit := clampAutoRenderLimit(watch.AutoRenderDailyLimit)
				todayCount, cerr := w.store.CountAutoRenderedToday(uid, nowTime)
				if cerr != nil {
					w.logger.Warn("watcher count auto rendered today failed", "user_id", uid, "err", cerr)
				} else if todayCount < dailyLimit {
					jobID, aerr := w.autoRenderer.EnqueueAutoRender(ctx, AutoRenderRequest{
						UserID:    uid,
						Steam32ID: watch.Steam32ID,
						MatchID:   m.MatchID,
						HeroCN:    m.HeroCN,
					})
					if aerr != nil {
						w.logger.Warn("watcher auto render enqueue failed", "user_id", uid, "match_id", m.MatchID, "err", aerr)
					} else if trimmedID := strings.TrimSpace(jobID); trimmedID != "" {
						if serr := w.store.SetAlertAutoJobID(inserted.ID, trimmedID); serr != nil {
							w.logger.Warn("watcher set alert auto_job_id failed", "alert_id", inserted.ID, "job_id", trimmedID, "err", serr)
						} else {
							inserted.AutoJobID = trimmedID
							inserted.Status = StatusRendered
						}
					}
				}
			}
			if w.alertNotifier != nil && (watch.NotifyWeChat || watch.EmailNotify) {
				if nerr := w.alertNotifier.NotifyAlert(ctx, AlertNotifyEvent{
					UserID:       uid,
					Alert:        *inserted,
					NotifyWeChat: watch.NotifyWeChat,
					EmailNotify:  watch.EmailNotify,
					AutoJobID:    inserted.AutoJobID,
				}); nerr != nil {
					w.logger.Warn("watcher alert notify failed", "user_id", uid, "match_id", m.MatchID, "err", nerr)
				}
			}
			newAlerts = append(newAlerts, *inserted)
		}
	}

	if err := w.store.UpdateWatchProgress(uid, newLastSeen, nowUnix); err != nil {
		return nil, err
	}

	return &CheckResult{
		CheckedMatches: len(matches),
		NewAlerts:      newAlerts,
	}, nil
}

// RunTick 执行单轮错峰巡检（按 last_checked_at ASC 扫描最多 MaxPerTick 位启用用户）。
// ListDueWatches 会在调用 CheckUser 前显式关闭 sql.Rows，确保 MaxOpenConns(1) 下零死锁。
func (w *Watcher) RunTick(ctx context.Context) {
	if w.store == nil || w.fetcher == nil {
		return
	}
	if ctx.Err() != nil {
		return
	}

	watches, err := w.store.ListDueWatches(w.cfg.MaxPerTick)
	if err != nil {
		w.logger.Warn("watcher list due watches failed", "err", err)
		return
	}
	if len(watches) == 0 {
		return
	}

	for i, watch := range watches {
		if ctx.Err() != nil {
			return
		}

		// AUTH_ENABLED=1 下检查有效创作者月卡/管理员权限；过期用户自动跳过但不删除配置。
		if w.cfg.AuthEnabled && w.entitlement != nil {
			ok, err := w.entitlement.HasCreatorSubscription(watch.UserID)
			if err != nil {
				w.logger.Warn("watcher entitlement check failed", "user_id", watch.UserID, "err", err)
				_ = w.store.TouchLastChecked(watch.UserID, w.now().UTC().Unix())
				continue
			}
			if !ok {
				_ = w.store.TouchLastChecked(watch.UserID, w.now().UTC().Unix())
				continue
			}
		}

		if _, err := w.CheckUser(ctx, watch.UserID); err != nil {
			if errors.Is(err, ErrRateLimited) {
				w.logger.Warn("watcher hit upstream rate limit, aborting remaining tick", "user_id", watch.UserID)
				return
			}
			w.logger.Warn("watcher check user failed", "user_id", watch.UserID, "steam32_id", watch.Steam32ID, "err", err)
		}

		if i < len(watches)-1 && w.cfg.Stagger > 0 {
			timer := time.NewTimer(w.cfg.Stagger)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
	}
}

// Run 启动低 QPS 错峰后台巡检循环，直到 ctx 取消时优雅退出。
// 当 Config.Enabled == false（默认）时立即返回，保证本地模式零后台噪音。
func (w *Watcher) Run(ctx context.Context) {
	if !w.cfg.Enabled {
		return
	}
	ticker := time.NewTicker(w.cfg.Interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			w.RunTick(ctx)
		}
	}
}

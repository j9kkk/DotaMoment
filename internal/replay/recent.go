package replay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/j9kkk/dotamoment/internal/catalog"
)

const (
	// defaultRecentCacheTTL 是近期战绩内存缓存的默认过期时长（零值 &Client{} 保持 60s 向后兼容）。
	defaultRecentCacheTTL = 60 * time.Second
	// defaultRecentStaleGrace 是遭遇 OpenDota 429 限流时允许降级返回陈旧战绩的最大宽限期（30 分钟）。
	defaultRecentStaleGrace = 30 * time.Minute
	// replayExpireWindow 是 Valve 回放 CDN 的近似保留窗口（超过 10 天标记可能已过期）。
	replayExpireWindow = 10 * 24 * time.Hour
	// openDotaMatchesFetchLimit 向上游拉取更大的原始窗口，过滤活动/人机/自定义局后仍能尽量凑足 20 场常规对战。
	openDotaMatchesFetchLimit = 100
	// recentMatchesMaxReturn 对外返回的近期战绩最大条数。
	recentMatchesMaxReturn = 20
	// maxRecentCacheEntries 防止长期运行下缓存键无限增长。
	maxRecentCacheEntries = 512
)

// IsSupportedRecentMatch 判断 OpenDota 单场对局是否属于近期战绩允许展示的常规对战模式（唯一来源：internal/catalog）。
func IsSupportedRecentMatch(gameMode, lobbyType int) bool {
	return catalog.Default().IsSupportedRecentMatch(gameMode, lobbyType)
}

// PlayerProfile 是 OpenDota GET /api/players/{steam32_id} 返回的公开档案摘要。
type PlayerProfile struct {
	AccountID          int64  `json:"account_id"`
	PersonaName        string `json:"personaname"`
	HistoryUnavailable bool   `json:"fh_unavailable"`
}

// RecentMatch 是 GET /api/players/{steam32_id}/recent-matches 返回的单场战绩摘要。
type RecentMatch struct {
	MatchID       int64  `json:"match_id"`
	HeroID        int    `json:"hero_id"`
	HeroCN        string `json:"hero_cn"`
	Win           bool   `json:"win"`
	Kills         int    `json:"kills"`
	Deaths        int    `json:"deaths"`
	Assists       int    `json:"assists"`
	Duration      int    `json:"duration"`
	StartTime     int64  `json:"start_time"`
	GameMode      int    `json:"game_mode"`
	LobbyType     int    `json:"lobby_type"`
	ReplayExpired bool   `json:"replay_expired"`
}

// openDotaRecentMatch 对应 OpenDota GET /api/players/{steam32_id}/matches 的原始条目。
type openDotaRecentMatch struct {
	MatchID    int64 `json:"match_id"`
	PlayerSlot int   `json:"player_slot"`
	RadiantWin bool  `json:"radiant_win"`
	Win        *bool `json:"win"`
	Duration   int   `json:"duration"`
	GameMode   int   `json:"game_mode"`
	LobbyType  int   `json:"lobby_type"`
	HeroID     int   `json:"hero_id"`
	StartTime  int64 `json:"start_time"`
	Kills      int   `json:"kills"`
	Deaths     int   `json:"deaths"`
	Assists    int   `json:"assists"`
}

type recentCacheEntry struct {
	expiresAt time.Time
	matches   []RecentMatch
}

func (c *Client) now() time.Time {
	if c.nowFunc != nil {
		return c.nowFunc()
	}
	return time.Now()
}

func (c *Client) recentTTL() time.Duration {
	if c.recentCacheTTL > 0 {
		return c.recentCacheTTL
	}
	return defaultRecentCacheTTL
}

func (c *Client) staleGrace() time.Duration {
	if c.recentStaleGrace > 0 {
		return c.recentStaleGrace
	}
	return defaultRecentStaleGrace
}

func recentCacheKey(steam32ID int64) string {
	return fmt.Sprintf("recent:%d", steam32ID)
}

// RecentMatches 查询指定玩家（Steam32 好友代码）在 OpenDota 的近期战绩，并做缓存。
func (c *Client) RecentMatches(steam32ID int64) ([]RecentMatch, error) {
	return c.RecentMatchesContext(context.Background(), steam32ID)
}

// RecentMatchesContext 是带 Context 的近期战绩查询。
func (c *Client) RecentMatchesContext(ctx context.Context, steam32ID int64) ([]RecentMatch, error) {
	matches, _, err := c.RecentMatchesWithMeta(ctx, steam32ID)
	return matches, err
}

// RecentMatchesWithMeta 查询近期战绩并标明是否命中了 429 限流宽限期内的陈旧缓存（stale=true）。
// 调用方（如 HTTP API）可据此设置 X-Cache-Stale: true 响应头。
func (c *Client) RecentMatchesWithMeta(ctx context.Context, steam32ID int64) ([]RecentMatch, bool, error) {
	if steam32ID <= 0 {
		return nil, false, fmt.Errorf("非法的 steam32_id: %d", steam32ID)
	}

	now := c.now()
	if cached, ok := c.getRecentCache(steam32ID, now); ok {
		return cached, false, nil
	}
	if cached, exp, ok := c.getRecentSQLiteCache(steam32ID, now); ok {
		c.putRecentCache(steam32ID, cached, now, exp)
		return cached, false, nil
	}

	reqCtx, cancel := context.WithTimeout(ctx, metadataTimeout)
	defer cancel()

	// 使用 /matches?limit=100&significant=0 而不是 /recentMatches：
	// 1) OpenDota 的 /recentMatches 默认只返回 significant=1，会把快速模式（Turbo, game_mode=23）过滤掉；
	// 2) OpenDota /matches 不支持多值 OR 筛选 game_mode/lobby_type，且玩家可能连续进行多场活动局（如迷乱奇境），
	//    因此单次拉取 100 场并在后端按白名单过滤后截取最新 20 场。
	u := fmt.Sprintf("%s/players/%d/matches?limit=%d&significant=0", c.baseURL(), steam32ID, openDotaMatchesFetchLimit)
	body, err := c.getJSON(reqCtx, u, "OpenDota /matches")
	if err != nil {
		if errors.Is(err, ErrRateLimited) {
			if staleMatches, ok := c.getStaleRecentCache(steam32ID, c.now()); ok {
				return staleMatches, true, nil
			}
		}
		return nil, false, err
	}

	var raw []openDotaRecentMatch
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, false, fmt.Errorf("解析 OpenDota 近期战绩失败: %w", err)
	}

	fetchNow := c.now()
	capHint := len(raw)
	if capHint > recentMatchesMaxReturn {
		capHint = recentMatchesMaxReturn
	}
	matches := make([]RecentMatch, 0, capHint)
	for _, r := range raw {
		if !IsSupportedRecentMatch(r.GameMode, r.LobbyType) {
			continue
		}
		win := (r.PlayerSlot < 128) == r.RadiantWin
		if r.Win != nil {
			win = *r.Win
		}
		expired := r.StartTime > 0 && fetchNow.Sub(time.Unix(r.StartTime, 0)) > replayExpireWindow
		matches = append(matches, RecentMatch{
			MatchID:       r.MatchID,
			HeroID:        r.HeroID,
			HeroCN:        HeroCNByID(r.HeroID),
			Win:           win,
			Kills:         r.Kills,
			Deaths:        r.Deaths,
			Assists:       r.Assists,
			Duration:      r.Duration,
			StartTime:     r.StartTime,
			GameMode:      r.GameMode,
			LobbyType:     r.LobbyType,
			ReplayExpired: expired,
		})
		if len(matches) >= recentMatchesMaxReturn {
			break
		}
	}

	// 空结果绝不写入内存或持久化缓存，避免新开公开战绩的玩家被旧空结果卡住。
	if len(matches) > 0 {
		expiresAt := fetchNow.Add(c.recentTTL())
		c.putRecentCache(steam32ID, matches, fetchNow, expiresAt)
		if cache := c.getCache(); cache != nil {
			if payload, mErr := json.Marshal(matches); mErr == nil {
				_ = cache.Set(recentCacheKey(steam32ID), payload, expiresAt)
			}
		}
	}
	return cloneRecentMatches(matches), false, nil
}

// InvalidateRecentCache 主动清除指定玩家的近期战绩缓存（内存 + SQLite，用于刷新同步后立刻重查）。
func (c *Client) InvalidateRecentCache(steam32ID int64) {
	c.recentMu.Lock()
	if c.recentCache != nil {
		delete(c.recentCache, steam32ID)
	}
	c.recentMu.Unlock()

	if cache := c.getCache(); cache != nil {
		_ = cache.Delete(recentCacheKey(steam32ID))
	}
}

// PlayerProfileContext 查询玩家在 OpenDota 的公开档案摘要（用于区分“未开公开数据/未同步”与“近期无对局”）。
func (c *Client) PlayerProfileContext(ctx context.Context, steam32ID int64) (*PlayerProfile, error) {
	if steam32ID <= 0 {
		return nil, fmt.Errorf("非法的 steam32_id: %d", steam32ID)
	}
	reqCtx, cancel := context.WithTimeout(ctx, metadataTimeout)
	defer cancel()

	u := fmt.Sprintf("%s/players/%d", c.baseURL(), steam32ID)
	body, err := c.getJSON(reqCtx, u, "OpenDota /players")
	if err != nil {
		return nil, err
	}
	var raw struct {
		Profile *PlayerProfile `json:"profile"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("解析 OpenDota 玩家档案失败: %w", err)
	}
	return raw.Profile, nil
}

// RefreshPlayerContext 调用 OpenDota POST /players/{id}/refresh 触发战绩同步，并清除内存与 SQLite 缓存。
func (c *Client) RefreshPlayerContext(ctx context.Context, steam32ID int64) error {
	if steam32ID <= 0 {
		return fmt.Errorf("非法的 steam32_id: %d", steam32ID)
	}
	reqCtx, cancel := context.WithTimeout(ctx, metadataTimeout)
	defer cancel()

	u := fmt.Sprintf("%s/players/%d/refresh", c.baseURL(), steam32ID)
	if _, err := c.postJSON(reqCtx, u, "OpenDota /refresh"); err != nil {
		return err
	}
	c.InvalidateRecentCache(steam32ID)
	return nil
}

func (c *Client) getRecentCache(steam32ID int64, now time.Time) ([]RecentMatch, bool) {
	c.recentMu.Lock()
	defer c.recentMu.Unlock()
	if c.recentCache == nil {
		return nil, false
	}
	entry, ok := c.recentCache[steam32ID]
	if !ok {
		return nil, false
	}
	if !now.Before(entry.expiresAt) {
		// 若已超过陈旧降级宽限期则顺手清理；宽限期内保留供 429 降级兜底。
		if now.After(entry.expiresAt.Add(c.staleGrace())) {
			delete(c.recentCache, steam32ID)
		}
		return nil, false
	}
	return refreshReplayExpired(entry.matches, now), true
}

func (c *Client) getRecentSQLiteCache(steam32ID int64, now time.Time) ([]RecentMatch, time.Time, bool) {
	cache := c.getCache()
	if cache == nil {
		return nil, time.Time{}, false
	}
	raw, exp, ok, err := cache.getEntry(recentCacheKey(steam32ID))
	if err != nil || !ok || now.Unix() >= exp.Unix() {
		return nil, time.Time{}, false
	}
	var matches []RecentMatch
	if err := json.Unmarshal(raw, &matches); err != nil || len(matches) == 0 || hasUnsupportedCachedMatch(matches) {
		return nil, time.Time{}, false
	}
	return refreshReplayExpired(matches, now), exp, true
}

func (c *Client) getStaleRecentCache(steam32ID int64, now time.Time) ([]RecentMatch, bool) {
	grace := c.staleGrace()

	c.recentMu.Lock()
	if c.recentCache != nil {
		if entry, ok := c.recentCache[steam32ID]; ok {
			if len(entry.matches) > 0 && !now.After(entry.expiresAt.Add(grace)) {
				out := refreshReplayExpired(entry.matches, now)
				c.recentMu.Unlock()
				return out, true
			}
			if now.After(entry.expiresAt.Add(grace)) {
				delete(c.recentCache, steam32ID)
			}
		}
	}
	c.recentMu.Unlock()

	cache := c.getCache()
	if cache == nil {
		return nil, false
	}
	raw, _, ok, err := cache.GetStale(recentCacheKey(steam32ID), now, grace)
	if err != nil || !ok {
		return nil, false
	}
	var matches []RecentMatch
	if err := json.Unmarshal(raw, &matches); err != nil || len(matches) == 0 || hasUnsupportedCachedMatch(matches) {
		return nil, false
	}
	return refreshReplayExpired(matches, now), true
}

// hasUnsupportedCachedMatch 检测旧版持久化缓存是否混入了已屏蔽的模式（如迷乱奇境 game_mode=19），
// 若命中则视为缓存未命中，促使重新拉取并覆盖为过滤后的结果。
func hasUnsupportedCachedMatch(matches []RecentMatch) bool {
	for _, m := range matches {
		if m.GameMode != 0 && !IsSupportedRecentMatch(m.GameMode, m.LobbyType) {
			return true
		}
	}
	return false
}

func (c *Client) putRecentCache(steam32ID int64, matches []RecentMatch, now, expiresAt time.Time) {
	c.recentMu.Lock()
	defer c.recentMu.Unlock()
	if c.recentCache == nil {
		c.recentCache = make(map[int64]recentCacheEntry)
	}
	if len(c.recentCache) >= maxRecentCacheEntries {
		grace := c.staleGrace()
		for k, v := range c.recentCache {
			if now.After(v.expiresAt.Add(grace)) {
				delete(c.recentCache, k)
			}
		}
		if len(c.recentCache) >= maxRecentCacheEntries {
			for k, v := range c.recentCache {
				if !now.Before(v.expiresAt) {
					delete(c.recentCache, k)
				}
			}
		}
		if len(c.recentCache) >= maxRecentCacheEntries {
			// 若仍满，清理最老的一条以避免无限增长。
			var oldestKey int64
			var oldestExp time.Time
			first := true
			for k, v := range c.recentCache {
				if first || v.expiresAt.Before(oldestExp) {
					oldestKey, oldestExp, first = k, v.expiresAt, false
				}
			}
			if !first {
				delete(c.recentCache, oldestKey)
			}
		}
	}
	c.recentCache[steam32ID] = recentCacheEntry{
		expiresAt: expiresAt,
		matches:   cloneRecentMatches(matches),
	}
}

func refreshReplayExpired(src []RecentMatch, now time.Time) []RecentMatch {
	out := cloneRecentMatches(src)
	for i := range out {
		if out[i].StartTime > 0 {
			out[i].ReplayExpired = now.Sub(time.Unix(out[i].StartTime, 0)) > replayExpireWindow
		}
	}
	return out
}

func cloneRecentMatches(src []RecentMatch) []RecentMatch {
	out := make([]RecentMatch, len(src))
	copy(out, src)
	return out
}

// HeroCNByID 返回 Dota 2 标准 hero_id 对应的简体中文名；未知 ID 返回空串。
func HeroCNByID(heroID int) string {
	return catalog.Default().HeroIDToCN(heroID)
}

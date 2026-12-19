package replay

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// SQLiteCache 是独立的 OpenDota 响应持久化缓存，避免与 jobs.db 争抢 SQLite 单连接。
type SQLiteCache struct {
	db *sql.DB
}

// OpenCache 打开（必要时创建）持久化缓存数据库并初始化表结构。
func OpenCache(dbPath string) (*SQLiteCache, error) {
	dbPath = strings.TrimSpace(dbPath)
	if dbPath == "" {
		return nil, errors.New("缓存数据库路径不能为空")
	}
	if dbPath != ":memory:" && !strings.HasPrefix(dbPath, "file:") {
		if dir := filepath.Dir(dbPath); dir != "" && dir != "." {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return nil, fmt.Errorf("创建缓存目录失败: %w", err)
			}
		}
	}

	dsn := dbPath
	if strings.Contains(dsn, "?") {
		dsn += "&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)"
	} else {
		dsn += "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)"
	}

	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("打开缓存 SQLite 失败: %w", err)
	}
	// modernc.org/sqlite 单连接串行化，避免并发写入触发 SQLITE_BUSY。
	db.SetMaxOpenConns(1)

	c := &SQLiteCache{db: db}
	if err := c.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return c, nil
}

func (c *SQLiteCache) migrate() error {
	const schema = `
CREATE TABLE IF NOT EXISTS api_cache (
	cache_key TEXT PRIMARY KEY,
	payload   BLOB NOT NULL,
	expires_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_api_cache_exp ON api_cache(expires_at);
`
	if _, err := c.db.Exec(schema); err != nil {
		return fmt.Errorf("初始化缓存表失败: %w", err)
	}
	return nil
}

// Close 关闭缓存数据库连接。
func (c *SQLiteCache) Close() error {
	if c == nil || c.db == nil {
		return nil
	}
	return c.db.Close()
}

// getEntry 读取原始缓存记录及其过期时间戳（Unix 秒）。
func (c *SQLiteCache) getEntry(key string) (payload []byte, expiresAt time.Time, ok bool, err error) {
	if c == nil || c.db == nil {
		return nil, time.Time{}, false, nil
	}
	var (
		raw    []byte
		expSec int64
	)
	err = c.db.QueryRow(
		`SELECT payload, expires_at FROM api_cache WHERE cache_key = ?`,
		key,
	).Scan(&raw, &expSec)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, time.Time{}, false, nil
	}
	if err != nil {
		return nil, time.Time{}, false, fmt.Errorf("读取缓存 %q 失败: %w", key, err)
	}
	cp := make([]byte, len(raw))
	copy(cp, raw)
	return cp, time.Unix(expSec, 0), true, nil
}

// Get 读取未过期的缓存条目。若不存在或已过期（now >= expires_at），返回 (nil, false, nil)。
func (c *SQLiteCache) Get(key string, now time.Time) ([]byte, bool, error) {
	payload, exp, ok, err := c.getEntry(key)
	if err != nil || !ok {
		return nil, false, err
	}
	if now.Unix() >= exp.Unix() {
		return nil, false, nil
	}
	return payload, true, nil
}

// GetStale 读取缓存条目；若未过期返回 stale=false，若已过期但仍在 grace 宽限期内返回 stale=true。
func (c *SQLiteCache) GetStale(key string, now time.Time, grace time.Duration) (payload []byte, stale bool, ok bool, err error) {
	payload, exp, found, err := c.getEntry(key)
	if err != nil || !found {
		return nil, false, false, err
	}
	nowSec := now.Unix()
	expSec := exp.Unix()
	if nowSec < expSec {
		return payload, false, true, nil
	}
	if grace > 0 && nowSec <= expSec+int64(grace/time.Second) {
		return payload, true, true, nil
	}
	return nil, false, false, nil
}

// Set 写入或覆盖缓存条目。
func (c *SQLiteCache) Set(key string, payload []byte, expiresAt time.Time) error {
	if c == nil || c.db == nil {
		return nil
	}
	nowSec := time.Now().Unix()
	_, err := c.db.Exec(
		`INSERT INTO api_cache (cache_key, payload, expires_at, updated_at)
		 VALUES (?, ?, ?, ?)
		 ON CONFLICT(cache_key) DO UPDATE SET
		     payload = excluded.payload,
		     expires_at = excluded.expires_at,
		     updated_at = excluded.updated_at`,
		key, payload, expiresAt.Unix(), nowSec,
	)
	if err != nil {
		return fmt.Errorf("写入缓存 %q 失败: %w", key, err)
	}
	return nil
}

// Delete 删除指定缓存键（不存在视为成功）。
func (c *SQLiteCache) Delete(key string) error {
	if c == nil || c.db == nil {
		return nil
	}
	if _, err := c.db.Exec(`DELETE FROM api_cache WHERE cache_key = ?`, key); err != nil {
		return fmt.Errorf("删除缓存 %q 失败: %w", key, err)
	}
	return nil
}

// Prune 清理所有已过期（expires_at <= now）的缓存记录，返回删除行数。
func (c *SQLiteCache) Prune(now time.Time) (int64, error) {
	if c == nil || c.db == nil {
		return 0, nil
	}
	res, err := c.db.Exec(`DELETE FROM api_cache WHERE expires_at <= ?`, now.Unix())
	if err != nil {
		return 0, fmt.Errorf("清理过期缓存失败: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	return n, nil
}

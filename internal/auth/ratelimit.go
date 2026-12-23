package auth

import (
	"math"
	"strings"
	"sync"
	"time"
)

const (
	defaultLoginMaxFailures   = 5
	defaultLoginFailureWindow = 15 * time.Minute
	defaultLoginLockDuration  = 15 * time.Minute
	defaultLoginMaxBuckets    = 10000
)

type lockoutBucket struct {
	failures    int
	windowStart time.Time
	lockedUntil time.Time
	lastSeen    time.Time
}

// LoginLockout 在内存中按规范化邮箱与客户端 IP 双维度追踪邮箱登录失败次数，
// 15 分钟内连续失败 5 次即锁定 15 分钟，并采用有界 Map 防止内存泄漏。
type LoginLockout struct {
	mu           sync.Mutex
	maxFailures  int
	window       time.Duration
	lockDuration time.Duration
	maxEntries   int
	buckets      map[string]*lockoutBucket
}

// NewLoginLockout 构造默认参数的登录防爆破锁定器（5 次/15 分钟 -> 锁定 15 分钟）。
func NewLoginLockout() *LoginLockout {
	return NewLoginLockoutWithConfig(defaultLoginMaxFailures, defaultLoginFailureWindow, defaultLoginLockDuration)
}

// NewLoginLockoutWithConfig 构造自定义阈值的登录防爆破锁定器。
func NewLoginLockoutWithConfig(maxFailures int, window, lockDuration time.Duration) *LoginLockout {
	if maxFailures <= 0 {
		maxFailures = defaultLoginMaxFailures
	}
	if window <= 0 {
		window = defaultLoginFailureWindow
	}
	if lockDuration <= 0 {
		lockDuration = defaultLoginLockDuration
	}
	return &LoginLockout{
		maxFailures:  maxFailures,
		window:       window,
		lockDuration: lockDuration,
		maxEntries:   defaultLoginMaxBuckets,
		buckets:      make(map[string]*lockoutBucket),
	}
}

// Check 检查邮箱或客户端 IP 是否处于登录锁定状态，若被锁定返回剩余等待秒数。
func (l *LoginLockout) Check(email, clientIP string, now time.Time) (locked bool, retryAfterSec int) {
	if l == nil {
		return false, 0
	}
	if now.IsZero() {
		now = time.Now()
	}
	keys := lockoutKeys(email, clientIP)
	if len(keys) == 0 {
		return false, 0
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	for _, k := range keys {
		b, ok := l.buckets[k]
		if !ok {
			continue
		}
		if !b.lockedUntil.IsZero() {
			if now.Before(b.lockedUntil) {
				sec := int(math.Ceil(b.lockedUntil.Sub(now).Seconds()))
				if sec < 1 {
					sec = 1
				}
				if sec > retryAfterSec {
					retryAfterSec = sec
				}
				locked = true
			} else {
				delete(l.buckets, k)
			}
			continue
		}
		if now.Sub(b.windowStart) > l.window {
			delete(l.buckets, k)
		}
	}
	return locked, retryAfterSec
}

// RecordFailure 记录一次登录失败（同时计入邮箱与客户端 IP 维度），达到阈值时触发锁定。
func (l *LoginLockout) RecordFailure(email, clientIP string, now time.Time) (locked bool, retryAfterSec int) {
	if l == nil {
		return false, 0
	}
	if now.IsZero() {
		now = time.Now()
	}
	keys := lockoutKeys(email, clientIP)
	if len(keys) == 0 {
		return false, 0
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	for _, k := range keys {
		b, ok := l.buckets[k]
		if !ok {
			if len(l.buckets) >= l.maxEntries {
				l.evictLocked(now)
			}
			b = &lockoutBucket{
				windowStart: now,
				lastSeen:    now,
			}
			l.buckets[k] = b
		}
		if !b.lockedUntil.IsZero() && now.Before(b.lockedUntil) {
			b.lastSeen = now
			sec := int(math.Ceil(b.lockedUntil.Sub(now).Seconds()))
			if sec < 1 {
				sec = 1
			}
			if sec > retryAfterSec {
				retryAfterSec = sec
			}
			locked = true
			continue
		}
		if !b.lockedUntil.IsZero() || now.Sub(b.windowStart) > l.window {
			b.failures = 0
			b.windowStart = now
			b.lockedUntil = time.Time{}
		}
		b.failures++
		b.lastSeen = now
		if b.failures >= l.maxFailures {
			b.lockedUntil = now.Add(l.lockDuration)
			sec := int(math.Ceil(l.lockDuration.Seconds()))
			if sec < 1 {
				sec = 1
			}
			if sec > retryAfterSec {
				retryAfterSec = sec
			}
			locked = true
		}
	}
	return locked, retryAfterSec
}

// RecordSuccess 在用户登录成功或重置密码后清空该邮箱维度的失败计数桶。
func (l *LoginLockout) RecordSuccess(email string) {
	if l == nil {
		return
	}
	normEmail := strings.ToLower(strings.TrimSpace(email))
	if normEmail == "" {
		return
	}
	l.mu.Lock()
	delete(l.buckets, "email:"+normEmail)
	l.mu.Unlock()
}

func (l *LoginLockout) evictLocked(now time.Time) {
	for k, b := range l.buckets {
		if !b.lockedUntil.IsZero() {
			if !now.Before(b.lockedUntil) {
				delete(l.buckets, k)
			}
			continue
		}
		if now.Sub(b.windowStart) > l.window {
			delete(l.buckets, k)
		}
	}
	if len(l.buckets) < l.maxEntries {
		return
	}
	// 若仍达到上限，淘汰最久未活跃的一条，保证总条目数严格有界。
	var oldestKey string
	var oldestTime time.Time
	for k, b := range l.buckets {
		if oldestKey == "" || b.lastSeen.Before(oldestTime) {
			oldestKey = k
			oldestTime = b.lastSeen
		}
	}
	if oldestKey != "" {
		delete(l.buckets, oldestKey)
	}
}

func lockoutKeys(email, clientIP string) []string {
	out := make([]string, 0, 2)
	if e := strings.ToLower(strings.TrimSpace(email)); e != "" {
		out = append(out, "email:"+e)
	}
	if ip := strings.TrimSpace(clientIP); ip != "" {
		out = append(out, "ip:"+ip)
	}
	return out
}

package webui

import (
	"math"
	"sync"
	"time"
)

// ratelimit.go — WebUI 内存限流：登录失败滑动窗口（按 IP）与消息发送令牌桶（按 IP）。
// 状态按 IP 建桶，容量封顶 + 惰性清理保证内存有界，不落盘。

const (
	// 登录失败限流：窗口内 5 次失败即暂时拒绝。
	loginMaxFailures   = 5
	loginWindow        = 5 * time.Minute
	loginLimiterMaxIPs = 4096

	// 消息发送令牌桶：每分钟 20 条（每秒补充 1/3 个令牌），突发 5 条。
	messageRatePerSec    = 20.0 / 60.0
	messageBurst         = 5.0
	messageLimiterMaxIPs = 4096
	messageIdleTTL       = 10 * time.Minute
)

// nowFunc 可在测试中替换，保证限流判定确定性。
var nowFunc = time.Now

// loginLimiter 记录每个 IP 在滑动窗口内的登录失败时间戳。
type loginLimiter struct {
	mu      sync.Mutex
	entries map[string][]time.Time
}

func newLoginLimiter() *loginLimiter {
	return &loginLimiter{entries: make(map[string][]time.Time)}
}

// pruneLocked 丢弃 ip 在窗口之外的失败记录；清理后为空则删除该键。
func (l *loginLimiter) pruneLocked(ip string, now time.Time) {
	times := l.entries[ip]
	cutoff := now.Add(-loginWindow)
	kept := times[:0]
	for _, t := range times {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	if len(kept) == 0 {
		delete(l.entries, ip)
		return
	}
	l.entries[ip] = kept
}

// RetryAfter 返回该 IP 是否已被拒绝及建议重试秒数（≥1）。
func (l *loginLimiter) RetryAfter(ip string) (int, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := nowFunc()
	l.pruneLocked(ip, now)
	times := l.entries[ip]
	if len(times) < loginMaxFailures {
		return 0, false
	}
	wait := times[0].Add(loginWindow).Sub(now)
	secs := int(math.Ceil(wait.Seconds()))
	if secs < 1 {
		secs = 1
	}
	return secs, true
}

// RecordFailure 记一次登录失败；达到 IP 上限且无过期可清时为不分配新状态。
func (l *loginLimiter) RecordFailure(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := nowFunc()
	l.pruneLocked(ip, now)
	if _, ok := l.entries[ip]; !ok && len(l.entries) >= loginLimiterMaxIPs {
		for k := range l.entries {
			l.pruneLocked(k, now)
		}
		if len(l.entries) >= loginLimiterMaxIPs {
			return
		}
	}
	l.entries[ip] = append(l.entries[ip], now)
}

// Reset 清除该 IP 的失败计数（登录成功时调用）。
func (l *loginLimiter) Reset(ip string) {
	l.mu.Lock()
	delete(l.entries, ip)
	l.mu.Unlock()
}

// messageBucket 是单个 IP 的消息发送令牌桶。
type messageBucket struct {
	tokens float64
	last   time.Time
}

// messageLimiter 按 IP 维护令牌桶。
type messageLimiter struct {
	mu      sync.Mutex
	buckets map[string]*messageBucket
}

func newMessageLimiter() *messageLimiter {
	return &messageLimiter{buckets: make(map[string]*messageBucket)}
}

// Allow 尝试消耗该 IP 一个令牌；被限流时返回建议重试秒数（≥1）。
func (m *messageLimiter) Allow(ip string) (retryAfter int, allowed bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := nowFunc()
	b, ok := m.buckets[ip]
	if !ok {
		if len(m.buckets) >= messageLimiterMaxIPs {
			m.sweepLocked(now)
			if len(m.buckets) >= messageLimiterMaxIPs {
				m.evictOldestLocked()
			}
		}
		b = &messageBucket{tokens: messageBurst, last: now}
		m.buckets[ip] = b
	} else {
		if elapsed := now.Sub(b.last).Seconds(); elapsed > 0 {
			b.tokens = math.Min(messageBurst, b.tokens+elapsed*messageRatePerSec)
		}
		b.last = now
	}
	if b.tokens >= 1 {
		b.tokens -= 1
		return 0, true
	}
	secs := int(math.Ceil((1 - b.tokens) / messageRatePerSec))
	if secs < 1 {
		secs = 1
	}
	return secs, false
}

func (m *messageLimiter) sweepLocked(now time.Time) {
	for ip, b := range m.buckets {
		if now.Sub(b.last) > messageIdleTTL {
			delete(m.buckets, ip)
		}
	}
}

func (m *messageLimiter) evictOldestLocked() {
	var oldestIP string
	var oldest time.Time
	for ip, b := range m.buckets {
		if oldestIP == "" || b.last.Before(oldest) {
			oldestIP, oldest = ip, b.last
		}
	}
	if oldestIP != "" {
		delete(m.buckets, oldestIP)
	}
}

var (
	loginFailureLimiter = newLoginLimiter()
	webuiMessageLimiter = newMessageLimiter()
)

// resetRateLimitersForTest 清空限流状态并恢复时钟，测试隔离用。
func resetRateLimitersForTest() {
	loginFailureLimiter = newLoginLimiter()
	webuiMessageLimiter = newMessageLimiter()
	nowFunc = time.Now
}

// maskAuditTarget 脱敏审计目标：保留前 4 个字符，其余以 *** 代替，不记录完整 OpenID。
func maskAuditTarget(target string) string {
	r := []rune(target)
	if len(r) <= 4 {
		return "***"
	}
	return string(r[:4]) + "***"
}

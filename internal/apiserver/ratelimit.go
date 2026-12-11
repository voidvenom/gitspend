package apiserver

import (
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	maxRateLimitBuckets = 8192
	bucketIdleTTL       = 15 * time.Minute
)

type tokenBucket struct {
	tokens   float64
	lastSeen time.Time
}

// ipRateLimiter implements a bounded per-IP token-bucket limiter safe for concurrent HTTP handlers.
type ipRateLimiter struct {
	mu           sync.Mutex
	refillPerSec float64
	burst        float64
	now          func() time.Time
	buckets      map[string]*tokenBucket
}

func newIPRateLimiter(perMinute, burst int, nowFn func() time.Time) *ipRateLimiter {
	if nowFn == nil {
		nowFn = time.Now
	}

	return &ipRateLimiter{
		refillPerSec: float64(perMinute) / 60.0,
		burst:        float64(burst),
		now:          nowFn,
		buckets:      make(map[string]*tokenBucket),
	}
}

func (l *ipRateLimiter) allow(ip string) bool {
	if l == nil {
		return true
	}

	now := l.now()

	l.mu.Lock()
	defer l.mu.Unlock()

	if len(l.buckets) >= maxRateLimitBuckets {
		l.pruneLocked(now)
	}

	b, ok := l.buckets[ip]
	if !ok {
		l.buckets[ip] = &tokenBucket{
			tokens:   l.burst - 1.0,
			lastSeen: now,
		}

		return true
	}

	elapsed := max(0.0, now.Sub(b.lastSeen).Seconds())
	b.tokens = min(l.burst, b.tokens+elapsed*l.refillPerSec)
	b.lastSeen = now

	if b.tokens < 1.0 {
		return false
	}

	b.tokens -= 1.0

	return true
}

func (l *ipRateLimiter) pruneLocked(now time.Time) {
	for ip, b := range l.buckets {
		if now.Sub(b.lastSeen) > bucketIdleTTL {
			delete(l.buckets, ip)
		}
	}

	if len(l.buckets) >= maxRateLimitBuckets {
		clear(l.buckets)
	}
}

func clientIPFromRequest(r *http.Request) string {
	if realIP := strings.TrimSpace(r.Header.Get("X-Real-IP")); realIP != "" {
		if parsed := net.ParseIP(realIP); parsed != nil {
			return parsed.String()
		}
	}

	if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
		first, _, _ := strings.Cut(xff, ",")
		first = strings.TrimSpace(first)

		if parsed := net.ParseIP(first); parsed != nil {
			return parsed.String()
		}
	}

	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil && host != "" {
		return host
	}

	if addr := strings.TrimSpace(r.RemoteAddr); addr != "" {
		return addr
	}

	return "unknown"
}

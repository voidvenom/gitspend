package apiserver

import (
	"cmp"
	"net"
	"net/http"
	"net/netip"
	"slices"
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
	maxBuckets   int
	now          func() time.Time
	buckets      map[string]*tokenBucket
}

func newIPRateLimiter(perMinute, burst int, nowFn func() time.Time) *ipRateLimiter {
	return newIPRateLimiterWithCap(perMinute, burst, maxRateLimitBuckets, nowFn)
}

func newIPRateLimiterWithCap(perMinute, burst, maxBuckets int, nowFn func() time.Time) *ipRateLimiter {
	if nowFn == nil {
		nowFn = time.Now
	}

	if maxBuckets <= 0 {
		maxBuckets = maxRateLimitBuckets
	}

	return &ipRateLimiter{
		refillPerSec: float64(perMinute) / 60.0,
		burst:        float64(burst),
		maxBuckets:   maxBuckets,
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

	b, ok := l.buckets[ip]
	if ok {
		elapsed := max(0.0, now.Sub(b.lastSeen).Seconds())
		b.tokens = min(l.burst, b.tokens+elapsed*l.refillPerSec)
		b.lastSeen = now

		if b.tokens < 1.0 {
			return false
		}

		b.tokens -= 1.0

		return true
	}

	if len(l.buckets) >= l.maxBuckets {
		l.pruneLocked(now)
	}

	l.buckets[ip] = &tokenBucket{
		tokens:   l.burst - 1.0,
		lastSeen: now,
	}

	return true
}

func (l *ipRateLimiter) pruneLocked(now time.Time) {
	for ip, b := range l.buckets {
		if now.Sub(b.lastSeen) > bucketIdleTTL {
			delete(l.buckets, ip)
		}
	}

	if len(l.buckets) < l.maxBuckets {
		return
	}

	type bucketAge struct {
		ip       string
		lastSeen time.Time
	}

	entries := make([]bucketAge, 0, len(l.buckets))
	for ip, b := range l.buckets {
		entries = append(entries, bucketAge{ip: ip, lastSeen: b.lastSeen})
	}

	slices.SortFunc(entries, func(a, b bucketAge) int {
		if a.lastSeen.Before(b.lastSeen) {
			return -1
		}

		if a.lastSeen.After(b.lastSeen) {
			return 1
		}

		return cmp.Compare(a.ip, b.ip)
	})

	evict := len(l.buckets) - l.maxBuckets + max(1, l.maxBuckets/8)
	evict = min(evict, len(entries))

	for i := range evict {
		delete(l.buckets, entries[i].ip)
	}
}

func clientIPFromRequest(r *http.Request, trusted []netip.Prefix) string {
	peer, ok := parsePeerAddr(r.RemoteAddr)
	if !ok {
		return "unknown"
	}

	if !isTrustedProxy(peer, trusted) {
		return normalizeRateLimitIP(peer)
	}

	if realIP := strings.TrimSpace(r.Header.Get("X-Real-IP")); realIP != "" {
		if addr, err := netip.ParseAddr(realIP); err == nil {
			return normalizeRateLimitIP(addr)
		}
	}

	if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
		if ip := rightmostUntrustedXFF(xff, trusted); ip != "" {
			return ip
		}
	}

	return normalizeRateLimitIP(peer)
}

func rightmostUntrustedXFF(xff string, trusted []netip.Prefix) string {
	parts := strings.Split(xff, ",")

	var leftmostValid netip.Addr
	hasValid := false

	for _, rawPart := range slices.Backward(parts) {
		raw := strings.TrimSpace(rawPart)
		if raw == "" {
			continue
		}

		addr, err := netip.ParseAddr(raw)
		if err != nil {
			break
		}

		addr = addr.Unmap()
		leftmostValid = addr
		hasValid = true

		if !isTrustedProxy(addr, trusted) {
			return normalizeRateLimitIP(addr)
		}
	}

	if hasValid {
		return normalizeRateLimitIP(leftmostValid)
	}

	return ""
}

func parsePeerAddr(remoteAddr string) (netip.Addr, bool) {
	trimmed := strings.TrimSpace(remoteAddr)
	if trimmed == "" {
		return netip.Addr{}, false
	}

	if ap, err := netip.ParseAddrPort(trimmed); err == nil {
		return ap.Addr().Unmap(), true
	}

	if host, _, err := net.SplitHostPort(trimmed); err == nil {
		if addr, addrErr := netip.ParseAddr(strings.TrimSpace(host)); addrErr == nil {
			return addr.Unmap(), true
		}
	}

	if addr, err := netip.ParseAddr(trimmed); err == nil {
		return addr.Unmap(), true
	}

	return netip.Addr{}, false
}

func isTrustedProxy(addr netip.Addr, trusted []netip.Prefix) bool {
	if !addr.IsValid() || len(trusted) == 0 {
		return false
	}

	unmapped := addr.Unmap()
	for _, p := range trusted {
		if p.Contains(unmapped) {
			return true
		}
	}

	return false
}

func normalizeRateLimitIP(addr netip.Addr) string {
	unmapped := addr.Unmap()
	if unmapped.Is6() {
		prefix, err := unmapped.Prefix(64)
		if err == nil {
			return prefix.Masked().String()
		}
	}

	return unmapped.String()
}

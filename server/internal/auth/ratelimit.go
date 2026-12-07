package auth

import (
	"math"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

// LoginLimiter enforces a sliding-window failure limit per client IP.
type LoginLimiter struct {
	mu          sync.Mutex
	maxFailures int
	window      time.Duration
	nowFn       func() time.Time
	attempts    map[string][]time.Time
}

// NewLoginLimiter constructs a per-IP login failure rate limiter.
func NewLoginLimiter(maxFailures int, window time.Duration) *LoginLimiter {
	if maxFailures <= 0 {
		maxFailures = 5
	}
	if window <= 0 {
		window = 15 * time.Minute
	}
	return &LoginLimiter{
		maxFailures: maxFailures,
		window:      window,
		nowFn:       time.Now,
		attempts:    make(map[string][]time.Time),
	}
}

// Allow checks if ip is currently allowed to attempt login. If blocked, returns false and retryAfter > 0.
func (l *LoginLimiter) Allow(ip string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.nowFn()
	cutoff := now.Add(-l.window)
	list := pruneAttempts(l.attempts[ip], cutoff)
	if len(list) == 0 {
		delete(l.attempts, ip)
		return true, 0
	}
	l.attempts[ip] = list

	if len(list) >= l.maxFailures {
		oldest := list[0]
		retryAfter := oldest.Add(l.window).Sub(now)
		if retryAfter < time.Second {
			retryAfter = time.Second
		}
		return false, time.Duration(math.Ceil(retryAfter.Seconds())) * time.Second
	}
	return true, 0
}

// RecordFailure records a failed login attempt for ip and returns whether the IP is now blocked and retryAfter.
func (l *LoginLimiter) RecordFailure(ip string) (blocked bool, retryAfter time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.nowFn()
	cutoff := now.Add(-l.window)
	list := pruneAttempts(l.attempts[ip], cutoff)
	list = append(list, now)
	l.attempts[ip] = list

	if len(list) >= l.maxFailures {
		retryAfter = list[0].Add(l.window).Sub(now)
		if retryAfter < time.Second {
			retryAfter = time.Second
		}
		return true, time.Duration(math.Ceil(retryAfter.Seconds())) * time.Second
	}
	return false, 0
}

// Reset clears recorded failures for ip after a successful login.
func (l *LoginLimiter) Reset(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.attempts, ip)
}

func pruneAttempts(list []time.Time, cutoff time.Time) []time.Time {
	idx := 0
	for idx < len(list) && !list[idx].After(cutoff) {
		idx++
	}
	if idx == 0 {
		return list
	}
	if idx >= len(list) {
		return nil
	}
	return append([]time.Time(nil), list[idx:]...)
}

// ClientIP extracts the client IP from RemoteAddr, honoring X-Forwarded-For only when RemoteAddr is trusted.
func ClientIP(r *http.Request, trustedProxies []netip.Prefix) string {
	remoteIP, ok := parseHostIP(r.RemoteAddr)
	if !ok {
		return r.RemoteAddr
	}
	if !isTrusted(remoteIP, trustedProxies) {
		return remoteIP.String()
	}

	xff := r.Header.Get("X-Forwarded-For")
	if xff == "" {
		return remoteIP.String()
	}

	parts := strings.Split(xff, ",")
	for i := len(parts) - 1; i >= 0; i-- {
		candStr := strings.TrimSpace(parts[i])
		cand, err := netip.ParseAddr(candStr)
		if err != nil {
			continue
		}
		if !isTrusted(cand, trustedProxies) || i == 0 {
			return cand.String()
		}
	}
	return remoteIP.String()
}

// IsTrustedPeer reports whether the direct peer IP belongs to trustedProxies.
func IsTrustedPeer(r *http.Request, trustedProxies []netip.Prefix) bool {
	ip, ok := parseHostIP(r.RemoteAddr)
	if !ok {
		return false
	}
	return isTrusted(ip, trustedProxies)
}

func parseHostIP(addrPort string) (netip.Addr, bool) {
	host := addrPort
	if h, _, err := net.SplitHostPort(addrPort); err == nil {
		host = h
	}
	addr, err := netip.ParseAddr(strings.TrimSpace(host))
	if err != nil {
		return netip.Addr{}, false
	}
	return addr.Unmap(), true
}

func isTrusted(ip netip.Addr, prefixes []netip.Prefix) bool {
	for _, p := range prefixes {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

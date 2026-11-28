package handlers

import (
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"
)

const maxQuoteRateLimitEntries = 4096

// quoteIPLimiter is deliberately separate from the admin/customer limiter:
// this change is scoped to public quote-upload routes only.
type quoteIPLimiter struct {
	mu         sync.Mutex
	limit      int
	window     time.Duration
	maxEntries int
	lastSweep  time.Time
	entries    map[string][]time.Time
}

func newQuoteIPLimiter(limit int, window time.Duration) *quoteIPLimiter {
	return &quoteIPLimiter{
		limit:      limit,
		window:     window,
		maxEntries: maxQuoteRateLimitEntries,
		entries:    make(map[string][]time.Time),
	}
}

func (l *quoteIPLimiter) Allow(ip string) bool {
	return l.allowAt(ip, time.Now())
}

func (l *quoteIPLimiter) allowAt(ip string, now time.Time) bool {
	if l == nil || ip == "" {
		return false
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	if l.limit <= 0 || l.window <= 0 || l.maxEntries <= 0 {
		return false
	}

	cutoff := now.Add(-l.window)
	if l.lastSweep.IsZero() || now.Before(l.lastSweep) || now.Sub(l.lastSweep) >= l.window {
		l.sweepExpiredLocked(cutoff)
		l.lastSweep = now
	}

	events := l.entries[ip]
	kept := events[:0]
	for _, eventTime := range events {
		if eventTime.After(cutoff) {
			kept = append(kept, eventTime)
		}
	}

	if len(kept) >= l.limit {
		l.entries[ip] = kept
		return false
	}

	if len(kept) == 0 {
		delete(l.entries, ip)
		if len(l.entries) >= l.maxEntries {
			// At capacity, sweep immediately. If all entries are still active,
			// fail closed instead of evicting another IP's quota bucket.
			l.sweepExpiredLocked(cutoff)
			l.lastSweep = now
			if len(l.entries) >= l.maxEntries {
				return false
			}
		}
	}

	l.entries[ip] = append(kept, now)
	return true
}

func (l *quoteIPLimiter) sweepExpiredLocked(cutoff time.Time) {
	for ip, events := range l.entries {
		kept := events[:0]
		for _, eventTime := range events {
			if eventTime.After(cutoff) {
				kept = append(kept, eventTime)
			}
		}
		if len(kept) == 0 {
			delete(l.entries, ip)
			continue
		}
		l.entries[ip] = kept
	}
}

// clientIP uses only the transport peer address. Forwarding headers are
// intentionally ignored until the application has an explicit trusted-proxy
// policy.
func clientIP(r *http.Request) string {
	if r == nil {
		return ""
	}
	host, port, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err != nil {
		return ""
	}
	portNumber, err := strconv.ParseUint(port, 10, 16)
	if err != nil || portNumber == 0 {
		return ""
	}

	address, err := netip.ParseAddr(host)
	if err != nil || !address.IsValid() {
		return ""
	}
	return address.WithZone("").Unmap().String()
}

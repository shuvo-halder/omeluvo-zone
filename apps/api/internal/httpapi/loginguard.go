package httpapi

// Per-account login backoff (audit #69), in addition to the per-IP
// rate limit: distributed credential stuffing against one account
// (many IPs, one email) is slowed even when no single IP trips the
// limiter. Keyed by normalized email whether or not the account
// exists, so the lockout itself is not an enumeration oracle.
//
// After loginBackoffThreshold consecutive failures the account locks
// for 30s, doubling per further failure up to 15m. A successful
// login clears the counter. State is in-memory per API instance
// (like the IP limiter and WS tickets); with multiple instances each
// enforces its own backoff, which still bounds the aggregate rate.

import (
	"sync"
	"time"
)

const (
	loginBackoffThreshold = 5
	loginBackoffBase      = 30 * time.Second
	loginBackoffMax       = 15 * time.Minute
)

type loginAttempt struct {
	failures    int
	lockedUntil time.Time
	lastFailure time.Time
}

type loginGuard struct {
	mu       sync.Mutex
	attempts map[string]*loginAttempt
}

func newLoginGuard() *loginGuard {
	return &loginGuard{attempts: make(map[string]*loginAttempt)}
}

// retryAfter reports how long email must wait before another attempt
// (0 = allowed now).
func (g *loginGuard) retryAfter(email string, now time.Time) time.Duration {
	g.mu.Lock()
	defer g.mu.Unlock()
	a, ok := g.attempts[email]
	if !ok || !now.Before(a.lockedUntil) {
		return 0
	}
	return a.lockedUntil.Sub(now)
}

// recordFailure counts one failed attempt and (re)arms the lockout
// once the threshold is reached.
func (g *loginGuard) recordFailure(email string, now time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	// Opportunistic cleanup so the map cannot grow unbounded.
	if len(g.attempts) > 10000 {
		for k, v := range g.attempts {
			if now.Sub(v.lastFailure) > time.Hour && !now.Before(v.lockedUntil) {
				delete(g.attempts, k)
			}
		}
	}
	a, ok := g.attempts[email]
	if !ok {
		a = &loginAttempt{}
		g.attempts[email] = a
	}
	// Failures older than an hour no longer compound.
	if now.Sub(a.lastFailure) > time.Hour {
		a.failures = 0
	}
	a.failures++
	a.lastFailure = now
	if a.failures >= loginBackoffThreshold {
		shift := a.failures - loginBackoffThreshold
		if shift > 10 {
			shift = 10
		}
		delay := loginBackoffBase << shift
		if delay > loginBackoffMax {
			delay = loginBackoffMax
		}
		a.lockedUntil = now.Add(delay)
	}
}

// recordSuccess clears the failure counter after a good login.
func (g *loginGuard) recordSuccess(email string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.attempts, email)
}

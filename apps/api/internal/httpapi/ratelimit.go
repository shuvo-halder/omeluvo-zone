package httpapi

// Phase 5 rate limiting + security headers.
//
// Fixed-window counters per key. Auth endpoints are limited per IP,
// join-token creation per user, everything else per IP with a generous
// ceiling. Limits are config-tunable; 0 disables a bucket.

import (
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/omeluvo-zone/api/internal/auth"
)

type rateBucket struct {
	windowStart time.Time
	count       int
}

type rateLimiter struct {
	mu      sync.Mutex
	buckets map[string]*rateBucket
}

func newRateLimiter() *rateLimiter {
	return &rateLimiter{buckets: make(map[string]*rateBucket)}
}

// allow records a hit and reports whether it is within limit per minute.
func (rl *rateLimiter) allow(key string, limit int, now time.Time) bool {
	if limit <= 0 {
		return true
	}
	rl.mu.Lock()
	defer rl.mu.Unlock()
	b, ok := rl.buckets[key]
	if !ok || now.Sub(b.windowStart) >= time.Minute {
		rl.buckets[key] = &rateBucket{windowStart: now, count: 1}
		// Opportunistic cleanup so the map cannot grow unbounded.
		if len(rl.buckets) > 10000 {
			for k, v := range rl.buckets {
				if now.Sub(v.windowStart) >= time.Minute {
					delete(rl.buckets, k)
				}
			}
		}
		return true
	}
	b.count++
	return b.count <= limit
}

func (s *Server) withRateLimit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		now := time.Now().UTC()
		ip := s.clientIP(r)
		path := r.URL.Path
		limited := false
		switch {
		case path == "/api/v1/auth/login" || path == "/api/v1/auth/register" ||
			path == "/api/v1/auth/verify-email" || path == "/api/v1/agent/register" ||
			path == "/api/v1/auth/forgot-password" || path == "/api/v1/auth/reset-password" ||
			path == "/api/v1/auth/change-password" ||
			path == "/api/v1/auth/resend-verification" || path == "/api/v1/admin/test-email":
			limited = !s.limiter.allow("auth:"+ip, s.cfg.RateLimitAuthPerMinute, now)
		case path == "/api/v1/nodes/join-token":
			key := "join:" + ip
			if token := sessionToken(r); token != "" {
				key = "join:user:" + auth.HashToken(token)[:16]
			}
			limited = !s.limiter.allow(key, s.cfg.RateLimitAuthPerMinute, now)
		case strings.HasPrefix(path, "/api/"):
			limited = !s.limiter.allow("api:"+ip, s.cfg.RateLimitAPIPerMinute, now)
		}
		if limited {
			w.Header().Set("Retry-After", "60")
			writeError(w, http.StatusTooManyRequests, "rate_limited",
				"Too many requests. Wait a minute and try again.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// withSecurityHeaders sets conservative headers on every API response.
// The API serves JSON (and the install script), never HTML pages, so a
// deny-all CSP is safe here; the Next.js web app sets its own.
func (s *Server) withSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		h.Set("Cross-Origin-Resource-Policy", "same-site")
		if strings.HasPrefix(s.cfg.PanelPublicURL, "https://") || r.TLS != nil {
			h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		next.ServeHTTP(w, r)
	})
}

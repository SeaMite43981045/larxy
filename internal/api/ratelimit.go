package api

import (
	"sync"
	"time"
)

// loginLimiter throttles panel logins per client address.
//
// It is a fixed-window counter rather than a token bucket because the goal is
// simply to make online password guessing expensive: argon2id is deliberately
// costly, so an unthrottled endpoint is also a CPU-exhaustion vector.
//
// The check happens before the password is verified, which means exceeding the
// limit temporarily locks the address out entirely — a correct password is
// rejected too, until the window rolls over. That is intentional (it is what
// stops the CPU burn) and it makes client-address resolution load-bearing:
// behind a reverse proxy, panel.trusted_proxies MUST be configured, or every
// visitor shares one bucket and a single attacker locks out the administrator.
type loginLimiter struct {
	mu      sync.Mutex
	windows map[string]*attemptWindow

	limit  int
	window time.Duration
}

type attemptWindow struct {
	count int
	start time.Time
}

func newLoginLimiter(limit int, window time.Duration) *loginLimiter {
	return &loginLimiter{
		windows: make(map[string]*attemptWindow),
		limit:   limit,
		window:  window,
	}
}

// allowFailure reports whether a login attempt is permitted for key. It is
// consulted before verifying the password, so an over-limit address does not
// even cause hashing work.
func (l *loginLimiter) allowFailure(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.pruneLocked(now)

	w, ok := l.windows[key]
	if !ok || now.Sub(w.start) >= l.window {
		return true
	}
	return w.count < l.limit
}

// recordFailure counts a failed attempt.
func (l *loginLimiter) recordFailure(key string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()

	w, ok := l.windows[key]
	if !ok || now.Sub(w.start) >= l.window {
		l.windows[key] = &attemptWindow{count: 1, start: now}
		return
	}
	w.count++
}

// reset clears the counter after a successful login.
func (l *loginLimiter) reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.windows, key)
}

// pruneLocked drops windows that have expired. Called on every check, which
// keeps the map bounded without a background goroutine.
func (l *loginLimiter) pruneLocked(now time.Time) {
	for k, w := range l.windows {
		if now.Sub(w.start) >= l.window {
			delete(l.windows, k)
		}
	}
}

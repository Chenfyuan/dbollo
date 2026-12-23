package httpapi

import (
	"sync"
	"time"
)

// loginLimiter slows down password guessing from one address across many
// user names. Each account also locks itself after a few wrong passwords
// (in the database, so on every replica); this limit is per replica.
const (
	loginIPMaxFailures = 30
	loginIPWindow      = 15 * time.Minute
	loginIPMaxTracked  = 10000
)

type loginLimiter struct {
	mu sync.Mutex
	m  map[string]*ipFailures

	// a replica-wide token bucket on password checks: each one costs a
	// bcrypt hash, so unlimited attempts (from however many addresses)
	// could also use up the CPU
	tokens float64
	last   time.Time
}

const (
	loginRate  = 20.0 // password checks per second per replica
	loginBurst = 40.0
)

// allow takes a token for one password check, false when the replica is
// already checking passwords as fast as loginRate allows.
func (l *loginLimiter) allow(now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.last.IsZero() {
		l.tokens, l.last = loginBurst, now
	}
	l.tokens = min(loginBurst, l.tokens+now.Sub(l.last).Seconds()*loginRate)
	l.last = now
	if l.tokens < 1 {
		return false
	}
	l.tokens--
	return true
}

type ipFailures struct {
	n     int
	since time.Time
}

func (l *loginLimiter) blocked(ip string, now time.Time) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	f := l.m[ip]
	if f == nil || now.Sub(f.since) >= loginIPWindow {
		return 0
	}
	if f.n >= loginIPMaxFailures {
		return f.since.Add(loginIPWindow).Sub(now)
	}
	return 0
}

func (l *loginLimiter) failed(ip string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.m == nil {
		l.m = map[string]*ipFailures{}
	}
	if len(l.m) >= loginIPMaxTracked {
		for k, f := range l.m {
			if now.Sub(f.since) >= loginIPWindow {
				delete(l.m, k)
			}
		}
	}
	f := l.m[ip]
	if f == nil || now.Sub(f.since) >= loginIPWindow {
		if len(l.m) >= loginIPMaxTracked {
			return // full of live entries; the per-account lock still applies
		}
		f = &ipFailures{since: now}
		l.m[ip] = f
	}
	f.n++
}


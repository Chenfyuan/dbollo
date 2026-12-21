package httpapi

import (
	"net"
	"net/http"
	"strings"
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

// loginIP is the address a sign-in came from: the first X-Forwarded-For
// or X-Real-IP entry when a proxy sets them, otherwise the peer address.
func loginIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		return strings.TrimSpace(strings.Split(xff, ",")[0])
	}
	if ip := r.Header.Get("X-Real-IP"); ip != "" {
		return strings.TrimSpace(ip)
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

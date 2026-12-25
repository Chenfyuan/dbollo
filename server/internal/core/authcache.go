package core

import (
	"database/sql"
	"sync"
	"time"

	"github.com/Chenfyuan/dbollo/server/internal/secure"
)

// Client requests check the app's auth policy and the caller's token on
// every fetch and watch. Both rarely change, so they are cached briefly;
// changes made through Dbollo drop the cache on every replica at once
// (an "app" event), the TTL only bounds edits made behind its back.
const (
	authTTL       = 10 * time.Second
	tokenTouchGap = time.Minute // last_used_at is written at most this often
)

type appAuth struct {
	mode string // stored mode, before the server-wide minimum
	at   time.Time
}

type tokenAuth struct {
	app, env string
	at       time.Time
}

type authCache struct {
	apps    sync.Map // app id -> appAuth
	tokens  sync.Map // token hash -> tokenAuth
	touched sync.Map // token hash -> time.Time of the last last_used_at write
}

func (s *Service) appAuthMode(app string) (string, error) {
	v, cached := s.auth.apps.Load(app)
	if cached && time.Since(v.(appAuth).at) < authTTL {
		return v.(appAuth).mode, nil
	}
	var stored int
	err := s.DB.QueryRow(`SELECT client_auth FROM apps WHERE id = ?`, app).Scan(&stored)
	if err == sql.ErrNoRows {
		return "", ErrNotFound
	}
	if err != nil {
		if cached { // database unreachable: keep the last answer
			return v.(appAuth).mode, nil
		}
		return "", err
	}
	mode := authFromDB(stored)
	s.auth.apps.Store(app, appAuth{mode: mode, at: time.Now()})
	return mode, nil
}

// lookupToken returns the app and env a client token belongs to; ok is
// false for an unknown token, and for a token of any other scope: an
// alerts or Open API token must not read configs (and their secrets)
// through /v1. Unknown tokens are not cached.
func (s *Service) lookupToken(token string) (app, env string, ok bool) {
	h := secure.HashToken(token)
	v, hit := s.auth.tokens.Load(h)
	if hit && time.Since(v.(tokenAuth).at) < authTTL {
		e := v.(tokenAuth)
		s.touchToken(h)
		return e.app, e.env, true
	}
	if err := s.DB.QueryRow(`SELECT app_id, env FROM tokens WHERE hash = ? AND scope = ?`, h, ScopeClient).Scan(&app, &env); err != nil {
		if hit && err != sql.ErrNoRows { // database unreachable: keep the last answer
			e := v.(tokenAuth)
			return e.app, e.env, true
		}
		return "", "", false
	}
	s.auth.tokens.Store(h, tokenAuth{app: app, env: env, at: time.Now()})
	s.touchToken(h)
	return app, env, true
}

func (s *Service) touchToken(hash string) {
	now := time.Now()
	if v, ok := s.auth.touched.Load(hash); ok && now.Sub(v.(time.Time)) < tokenTouchGap {
		return
	}
	s.auth.touched.Store(hash, now)
	_, _ = s.DB.Exec(`UPDATE tokens SET last_used_at = ? WHERE hash = ?`, s.ts(), hash)
}

// dropAuth forgets cached auth state of one app, or of all apps if app is "".
func (s *Service) dropAuth(app string) {
	s.auth.apps.Range(func(k, _ any) bool {
		if app == "" || k.(string) == app {
			s.auth.apps.Delete(k)
		}
		return true
	})
	s.auth.tokens.Range(func(k, v any) bool {
		if app == "" || v.(tokenAuth).app == app {
			s.auth.tokens.Delete(k)
		}
		return true
	})
}

// flight lets concurrent cache misses for the same namespace share one
// database read. When a release wakes thousands of watchers at once they
// would otherwise all reload the same state in parallel.
type flight struct {
	mu sync.Mutex
	m  map[string]*flightCall
}

type flightCall struct {
	wg  sync.WaitGroup
	val *nsCache
	err error
}

func (f *flight) do(key string, fn func() (*nsCache, error)) (*nsCache, error) {
	f.mu.Lock()
	if f.m == nil {
		f.m = map[string]*flightCall{}
	}
	if c, ok := f.m[key]; ok {
		f.mu.Unlock()
		c.wg.Wait()
		return c.val, c.err
	}
	c := &flightCall{}
	c.wg.Add(1)
	f.m[key] = c
	f.mu.Unlock()
	c.val, c.err = fn()
	c.wg.Done()
	f.mu.Lock()
	delete(f.m, key)
	f.mu.Unlock()
	return c.val, c.err
}

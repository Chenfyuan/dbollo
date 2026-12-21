package core

import (
	"fmt"
	"log"
	"strings"
	"sync"
	"time"
)

// Client auth modes. An app's mode decides what happens to a client
// request without a valid client token:
//
//	off      served (secret values masked), nothing else happens
//	warn     served the same way, but the response carries an
//	         X-Dbollo-Auth-Warning header, the instance is flagged in the
//	         console and the replica logs it: the step before enforce
//	enforce  rejected with 401
//
// A request with a valid token is always served in full, secrets included.
const (
	AuthOff     = "off"
	AuthWarn    = "warn"
	AuthEnforce = "enforce"
)

// apps.client_auth stores the mode as an integer. 0 and 1 are the values
// older versions wrote for false and true, so upgraded databases keep
// their meaning.
func authToDB(mode string) int {
	switch mode {
	case AuthEnforce:
		return 1
	case AuthWarn:
		return 2
	}
	return 0
}

func authFromDB(v int) string {
	switch v {
	case 1:
		return AuthEnforce
	case 2:
		return AuthWarn
	}
	return AuthOff
}

func authRank(mode string) int {
	switch mode {
	case AuthEnforce:
		return 2
	case AuthWarn:
		return 1
	}
	return 0
}

// ParseAuthMode accepts off, warn or enforce (and the obvious synonyms).
func ParseAuthMode(v string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "off", "false", "0", "disabled", "none":
		return AuthOff, nil
	case "warn", "warning", "audit", "observe":
		return AuthWarn, nil
	case "enforce", "on", "true", "1", "required", "require":
		return AuthEnforce, nil
	}
	return "", bad("客户端鉴权模式只能是 off、warn 或 enforce")
}

// AuthPolicy is the server-wide client auth setting, the same on every
// replica (it comes from flags or environment variables).
type AuthPolicy struct {
	// Default is the mode of an app created without one; enforce unless
	// the operator chose otherwise.
	Default string `json:"default"`
	// Min raises every app to at least this mode, whatever its own
	// setting: off by default, warn to see every app's tokenless clients,
	// enforce to require tokens everywhere.
	Min string `json:"min"`
}

func (p *AuthPolicy) fill() {
	if p.Default == "" {
		p.Default = AuthEnforce
	}
	if p.Min == "" {
		p.Min = AuthOff
	}
}

// Validate checks both modes.
func (p AuthPolicy) Validate() error {
	for _, v := range []string{p.Default, p.Min} {
		if v == "" {
			continue
		}
		if _, err := ParseAuthMode(v); err != nil {
			return err
		}
	}
	return nil
}

func mustMode(v string) string {
	m, _ := ParseAuthMode(v)
	return m
}

// ClientAuthPolicy returns the server-wide client auth policy.
func (s *Service) ClientAuthPolicy() AuthPolicy { return s.authPolicy }

// effectiveAuth applies the server-wide minimum to an app's own mode.
func (s *Service) effectiveAuth(mode string) string {
	if authRank(s.authPolicy.Min) > authRank(mode) {
		return s.authPolicy.Min
	}
	return mode
}

// fillAuth sets the derived client auth fields of an app read from the
// database (ClientAuthMode holds the stored mode).
func (s *Service) fillAuth(a *App) {
	a.ClientAuthEffective = s.effectiveAuth(a.ClientAuthMode)
	a.ClientAuth = a.ClientAuthEffective == AuthEnforce
}

// resolveCreateAuth picks the mode of a new app: an explicit mode, else
// the legacy clientAuth flag when the request set it, else the default.
func (s *Service) resolveCreateAuth(a App) (string, error) {
	if a.ClientAuthMode != "" {
		return ParseAuthMode(a.ClientAuthMode)
	}
	if a.clientAuthSet {
		if a.ClientAuth {
			return AuthEnforce, nil
		}
		return AuthOff, nil
	}
	return s.authPolicy.Default, nil
}

// ClientAuthError is the 401 a client gets when its app enforces client
// auth and the request has no valid token. It matches ErrForbidden.
type ClientAuthError struct {
	App, Env string
	Missing  bool // no token at all (false: a token that is unknown or for another app or env)
}

func (e *ClientAuthError) Error() string {
	if e.Missing {
		return fmt.Sprintf("应用 %s 要求客户端携带 access token：请在控制台「应用设置 → 访问令牌」创建 client 令牌，并配置到 SDK 的 token", e.App)
	}
	return fmt.Sprintf("access token 无效，或不属于应用 %s 的 %s 环境", e.App, e.Env)
}

// Is lets errors.Is(err, ErrForbidden) hold.
func (e *ClientAuthError) Is(target error) bool { return target == ErrForbidden }

// ClientAccess is the outcome of a client request's auth check.
type ClientAccess struct {
	// Authorized: the request has a valid token for this app and env, so
	// it may read secret values.
	Authorized bool
	// Warning is set when the app is in warn mode and the request has no
	// valid token; the HTTP layer sends it as X-Dbollo-Auth-Warning.
	Warning string
}

// CheckClient checks a client request against its app's client auth mode.
// With enforce and no valid token it returns a *ClientAuthError.
func (s *Service) CheckClient(app, env, token string) (ClientAccess, error) {
	stored, err := s.appAuthMode(app)
	if err != nil {
		return ClientAccess{}, err
	}
	mode := s.effectiveAuth(stored)
	ok := false
	if token != "" {
		tApp, tEnv, found := s.lookupToken(token)
		ok = found && tApp == app && (tEnv == "" || tEnv == env)
	}
	if ok {
		return ClientAccess{Authorized: true}, nil
	}
	if mode != AuthOff {
		s.Metrics.Unauthenticated.Add(1)
	}
	switch mode {
	case AuthEnforce:
		s.Metrics.Rejected.Add(1)
		return ClientAccess{}, &ClientAuthError{App: app, Env: env, Missing: token == ""}
	case AuthWarn:
		s.noteTokenless(app)
		w := "missing-token"
		if token != "" {
			w = "invalid-token"
		}
		return ClientAccess{Warning: fmt.Sprintf(`%s; app %q will require a client token, requests without a valid one are only allowed while client auth is in warn mode`, w, app)}, nil
	}
	return ClientAccess{}, nil
}

// ClientAuth checks a client token against the app's policy. It returns
// whether the caller may receive decrypted secrets.
//
// Deprecated: use CheckClient, which also reports warn mode.
func (s *Service) ClientAuth(app, env, token string) (bool, error) {
	a, err := s.CheckClient(app, env, token)
	return a.Authorized, err
}

// tokenless keeps, per app in warn mode, how many tokenless requests this
// replica served since it last logged about it; it logs at most once a
// minute per app so a busy app cannot flood the log.
type tokenless struct {
	mu   sync.Mutex
	seen map[string]*tokenlessApp
}

type tokenlessApp struct {
	n      int64
	logged time.Time
}

const tokenlessLogGap = time.Minute

func (s *Service) noteTokenless(app string) {
	t := &s.tokenless
	now := s.now()
	t.mu.Lock()
	if t.seen == nil {
		t.seen = map[string]*tokenlessApp{}
	}
	e := t.seen[app]
	if e == nil {
		e = &tokenlessApp{}
		t.seen[app] = e
	}
	e.n++
	var n int64
	if now.Sub(e.logged) >= tokenlessLogGap {
		n, e.n, e.logged = e.n, 0, now
	}
	t.mu.Unlock()
	if n > 0 {
		log.Printf("client auth: app %s is in warn mode and served %d request(s) without a valid client token; give its clients a token before switching it to enforce", app, n)
	}
}

// anonymousClients counts, per app, the live client instances that last
// called without a valid token for that app.
func (s *Service) anonymousClients(apps map[string]bool) map[string]int {
	now := s.now()
	all := s.instances.all(apps, now)
	if s.cl != nil {
		ids := make([]string, 0, len(apps))
		for a := range apps {
			ids = append(ids, a)
		}
		all = mergeInstances(all, s.cl.remoteInstances(ids, nil, now))
	}
	seen := map[string]bool{}
	out := map[string]int{}
	for _, in := range all {
		if !in.Anonymous || !apps[in.scope.App] {
			continue
		}
		k := in.scope.App + "/" + in.scope.Env + "/" + in.ID
		if !seen[k] {
			seen[k] = true
			out[in.scope.App]++
		}
	}
	return out
}

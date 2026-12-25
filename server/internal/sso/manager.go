package sso

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Sealer encrypts the short-lived sign-in state kept in a cookie. Dbollo
// passes its master-key cipher, so any replica can finish a sign-in that
// another replica started.
type Sealer interface {
	Encrypt(plain string) (string, error)
	Decrypt(sealed string) (string, error)
}

// Cookie names.
const (
	StateCookie  = "dbollo_sso_state" // between the redirect and the callback
	LogoutCookie = "dbollo_sso"       // which provider signed this browser in, for logout
	stateTTL     = 10 * time.Minute
)

// Manager runs the configured providers.
type Manager struct {
	cfg    *Config
	seal   Sealer
	Client *http.Client // used to call the identity systems
	now    func() time.Time

	mu   sync.Mutex
	oidc map[string]*oidcProvider // discovered lazily, so an IdP that is down at start-up does not stop Dbollo
}

// NewManager builds a manager; cfg may be nil (no SSO, password login for all).
func NewManager(cfg *Config, seal Sealer) *Manager {
	if cfg == nil {
		cfg = &Config{PasswordLogin: PasswordAll}
	}
	return &Manager{cfg: cfg, seal: seal, Client: &http.Client{Timeout: 15 * time.Second}, now: time.Now, oidc: map[string]*oidcProvider{}}
}

// PasswordLogin returns all, admins or off.
func (m *Manager) PasswordLogin() string { return m.cfg.PasswordLogin }

// PublicURL is the configured console address (publicUrl), or "".
func (m *Manager) PublicURL() string { return m.cfg.PublicURL }

// Provider returns a configured provider or nil.
func (m *Manager) Provider(id string) *Provider {
	for i := range m.cfg.Providers {
		if m.cfg.Providers[i].ID == id {
			return &m.cfg.Providers[i]
		}
	}
	return nil
}

// PublicProvider is what the login page shows.
type PublicProvider struct {
	ID   string `json:"id"`
	Type string `json:"type"`
	Name string `json:"name"`
	// Redirect is true when signing in leaves for the identity system's
	// own page (OIDC, OAuth2, CAS); LDAP signs in with a form here.
	Redirect bool `json:"redirect"`
}

// Methods lists the sign-in methods for the login page.
func (m *Manager) Methods() []PublicProvider {
	out := []PublicProvider{}
	for _, p := range m.cfg.Providers {
		out = append(out, PublicProvider{ID: p.ID, Type: p.Type, Name: p.Name, Redirect: p.Type != TypeLDAP})
	}
	return out
}

type state struct {
	P        string `json:"p"`           // provider id
	State    string `json:"s"`           // OAuth state / CAS service marker
	Nonce    string `json:"n,omitempty"` // OIDC nonce
	Verifier string `json:"v,omitempty"` // PKCE verifier
	Next     string `json:"r,omitempty"` // console path to return to
	Exp      int64  `json:"e"`
}

// Begin starts a redirect sign-in: it sets the state cookie and returns the
// address to send the browser to.
func (m *Manager) Begin(w http.ResponseWriter, r *http.Request, id, next string) (string, error) {
	p := m.Provider(id)
	if p == nil || p.Type == TypeLDAP {
		return "", fmt.Errorf("没有这种登录方式：%s", id)
	}
	st := state{P: p.ID, State: randomString(24), Next: SafeNext(next), Exp: m.now().Add(stateTTL).Unix()}
	var target string
	switch p.Type {
	case TypeOIDC, TypeOAuth2:
		op, err := m.oauth(r.Context(), p)
		if err != nil {
			return "", err
		}
		st.Verifier = randomString(48)
		if p.Type == TypeOIDC {
			st.Nonce = randomString(24)
		}
		target = op.authURL(m.callbackURL(r, p), st)
	case TypeCAS:
		target = p.ServerURL + "/login?service=" + url.QueryEscape(m.casService(r, p, st.State))
	}
	b, _ := json.Marshal(st)
	sealed, err := m.seal.Encrypt(string(b))
	if err != nil {
		return "", err
	}
	http.SetCookie(w, &http.Cookie{Name: StateCookie, Value: sealed, Path: "/api/auth/", MaxAge: int(stateTTL / time.Second),
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: isHTTPS(r)})
	return target, nil
}

// Result is a finished sign-in.
type Result struct {
	Account *Account
	Next    string // console path to return to
	idToken string
}

// Finish completes a redirect sign-in on the callback request.
func (m *Manager) Finish(w http.ResponseWriter, r *http.Request, id string) (*Result, error) {
	p := m.Provider(id)
	if p == nil || p.Type == TypeLDAP {
		return nil, fmt.Errorf("没有这种登录方式：%s", id)
	}
	st, err := m.readState(w, r, id)
	if err != nil {
		return nil, err
	}
	var ident *Identity
	var idToken string
	switch p.Type {
	case TypeOIDC, TypeOAuth2:
		q := r.URL.Query()
		if e := q.Get("error"); e != "" {
			msg := q.Get("error_description")
			if msg == "" {
				msg = e
			}
			return nil, fmt.Errorf("身份系统拒绝了登录：%s", msg)
		}
		if q.Get("state") == "" || q.Get("state") != st.State {
			return nil, errors.New("登录状态不匹配，请重新登录")
		}
		op, err := m.oauth(r.Context(), p)
		if err != nil {
			return nil, err
		}
		ident, idToken, err = op.exchange(r.Context(), m, q.Get("code"), m.callbackURL(r, p), st)
		if err != nil {
			return nil, err
		}
	case TypeCAS:
		if r.URL.Query().Get("state") != st.State {
			return nil, errors.New("登录状态不匹配，请重新登录")
		}
		ident, err = m.casValidate(r.Context(), p, r.URL.Query().Get("ticket"), m.casService(r, p, st.State))
		if err != nil {
			return nil, err
		}
	}
	acc, err := p.Account(*ident)
	if err != nil {
		return nil, err
	}
	return &Result{Account: acc, Next: st.Next, idToken: idToken}, nil
}

func (m *Manager) readState(w http.ResponseWriter, r *http.Request, id string) (*state, error) {
	c, err := r.Cookie(StateCookie)
	// the state is single use, whatever happens next
	http.SetCookie(w, &http.Cookie{Name: StateCookie, Value: "", Path: "/api/auth/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: isHTTPS(r)})
	if err != nil {
		return nil, errors.New("登录已过期或没有从 Dbollo 发起，请重新登录")
	}
	plain, err := m.seal.Decrypt(c.Value)
	if err != nil {
		return nil, errors.New("登录状态无效，请重新登录")
	}
	var st state
	if json.Unmarshal([]byte(plain), &st) != nil || st.P != id {
		return nil, errors.New("登录状态无效，请重新登录")
	}
	if m.now().Unix() > st.Exp {
		return nil, errors.New("登录已过期，请重新登录")
	}
	return &st, nil
}

// RememberLogout sets the cookie that lets logout also end the session at
// the identity system.
func (m *Manager) RememberLogout(w http.ResponseWriter, r *http.Request, res *Result, maxAge time.Duration) {
	b, _ := json.Marshal(map[string]string{"p": res.Account.Source, "t": res.idToken})
	sealed, err := m.seal.Encrypt(string(b))
	if err != nil || len(sealed) > 3800 { // keep under the browser's 4 KB cookie limit
		b, _ = json.Marshal(map[string]string{"p": res.Account.Source})
		if sealed, err = m.seal.Encrypt(string(b)); err != nil {
			return
		}
	}
	http.SetCookie(w, &http.Cookie{Name: LogoutCookie, Value: sealed, Path: "/api/", MaxAge: int(maxAge / time.Second),
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: isHTTPS(r)})
}

// Logout clears the logout cookie and returns where to send the browser so
// the identity system ends its session too ("" when there is nothing to do).
func (m *Manager) Logout(w http.ResponseWriter, r *http.Request) string {
	c, err := r.Cookie(LogoutCookie)
	if err != nil {
		return ""
	}
	http.SetCookie(w, &http.Cookie{Name: LogoutCookie, Value: "", Path: "/api/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: isHTTPS(r)})
	plain, err := m.seal.Decrypt(c.Value)
	if err != nil {
		return ""
	}
	var v struct{ P, T string }
	if json.Unmarshal([]byte(plain), &v) != nil {
		return ""
	}
	p := m.Provider(v.P)
	if p == nil {
		return ""
	}
	back := m.base(r) + "/login"
	switch p.Type {
	case TypeCAS:
		return p.ServerURL + "/logout?service=" + url.QueryEscape(back)
	case TypeOIDC, TypeOAuth2:
		end := p.LogoutURL
		if end == "" && p.Type == TypeOIDC {
			if op, err := m.oauth(r.Context(), p); err == nil {
				end = op.endSession
			}
		}
		if end == "" {
			return ""
		}
		q := url.Values{"client_id": {p.ClientID}, "post_logout_redirect_uri": {back}}
		if v.T != "" {
			q.Set("id_token_hint", v.T)
		}
		sep := "?"
		if strings.Contains(end, "?") {
			sep = "&"
		}
		return end + sep + q.Encode()
	}
	return ""
}

// base is the console's own address. Config.check requires publicUrl for
// every provider that redirects (OIDC, OAuth2, CAS), so the fallback is
// only reached without one, where the address goes nowhere that matters.
// It never reads X-Forwarded-Host: a callback built from a header the
// client sets could be pointed at any site.
func (m *Manager) base(r *http.Request) string {
	if m.cfg.PublicURL != "" {
		return m.cfg.PublicURL
	}
	scheme := "http"
	if isHTTPS(r) {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

func (m *Manager) callbackURL(r *http.Request, p *Provider) string {
	if p.RedirectURL != "" {
		return p.RedirectURL
	}
	return m.base(r) + "/api/auth/" + p.ID + "/callback"
}

// casService is the service address given to CAS. The state rides along
// in it, so a ticket meant for someone else's browser is refused.
func (m *Manager) casService(r *http.Request, p *Provider, st string) string {
	svc := p.ServiceURL
	if svc == "" {
		svc = m.base(r) + "/api/auth/" + p.ID + "/callback"
	}
	sep := "?"
	if strings.Contains(svc, "?") {
		sep = "&"
	}
	return svc + sep + "state=" + url.QueryEscape(st)
}

func isHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0]), "https")
}

// SafeNext keeps a return path inside the console.
func SafeNext(next string) string {
	if next == "" || !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.ContainsAny(next, "\\\r\n") ||
		strings.HasPrefix(next, "/api/") {
		return "/"
	}
	return next
}

func randomString(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

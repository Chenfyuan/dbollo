package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/Chenfyuan/dbollo/server/internal/core"
	"github.com/Chenfyuan/dbollo/server/internal/secure"
	"github.com/Chenfyuan/dbollo/server/internal/sso"
	"github.com/Chenfyuan/dbollo/server/internal/sso/ssotest"
	"github.com/Chenfyuan/dbollo/server/internal/testdb"
)

// setupSSO is setup with single sign-on providers; {idp} in the config is
// replaced with the fake identity system's address. Without a publicUrl in
// conf, the test server's own address is used.
func setupSSO(t *testing.T, conf string) (*env, *ssotest.IdP) {
	t.Helper()
	srv := httptest.NewUnstartedServer(nil)
	if !strings.Contains(conf, "publicUrl:") {
		conf = "publicUrl: http://" + srv.Listener.Addr().String() + "\n" + conf
	}
	idp := ssotest.New(t)
	idp.Users["alice"] = map[string]any{"preferred_username": "Alice", "name": "Alice Wang", "groups": []any{"dbollo-admins", "staff"}}
	idp.Users["bob"] = map[string]any{"preferred_username": "bob", "name": "Bob Li", "groups": []any{"pay-team", "staff"}}
	idp.Users["eve"] = map[string]any{"preferred_username": "eve", "name": "Eve"}
	idp.Users["admin"] = map[string]any{"preferred_username": "admin", "groups": []any{"staff"}}
	cfg, err := sso.Parse([]byte(strings.ReplaceAll(conf, "{idp}", idp.URL)), func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatal(err)
	}
	db, err := core.Open(testdb.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	key, _ := secure.LoadOrCreateKey(t.TempDir())
	ci, _ := secure.NewCipher(key)
	svc, err := core.New(db, ci)
	if err != nil {
		t.Fatal(err)
	}
	h := NewWithSSO(svc, fstest.MapFS{"index.html": {Data: []byte("<html>console</html>")}}, sso.NewManager(cfg, ci))
	srv.Config.Handler = h
	srv.Start()
	t.Cleanup(func() { srv.Close(); svc.Close(context.Background()); db.Close() })
	e := &env{t: t, srv: srv, svc: svc, h: h, c: newClient()}
	admin := &core.Principal{User: "admin", Admin: true}
	for _, app := range []string{"pay", "orders"} {
		if _, err := svc.CreateApp(admin, core.App{ID: app, Name: app}); err != nil {
			t.Fatal(err)
		}
	}
	return e, idp
}

func newClient() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar, Timeout: 10 * time.Second}
}

var refreshRe = regexp.MustCompile(`http-equiv="refresh" content="0;url=([^"]*)"`)

// signIn goes through a redirect provider like a browser and returns
// where it ended: the console path, or the login page with an error.
func (e *env) signIn(c *http.Client, provider, next string) string {
	e.t.Helper()
	u := e.srv.URL + "/api/auth/" + provider + "/login"
	if next != "" {
		u += "?next=" + url.QueryEscape(next)
	}
	res, err := c.Get(u)
	if err != nil {
		e.t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if m := refreshRe.FindStringSubmatch(string(body)); m != nil {
		if res.Header.Get("Content-Security-Policy") != "default-src 'none'" {
			e.t.Fatal("callback page without CSP")
		}
		return m[1]
	}
	return strings.TrimPrefix(res.Request.URL.String(), e.srv.URL)
}

func (e *env) as(c *http.Client) *env { x := *e; x.c = c; return &x }

const oidcConf = `
passwordLogin: admins
providers:
  - id: corp
    type: oidc
    name: 公司账号
    issuer: {idp}
    clientId: dbollo
    clientSecret: s3cret
    groupsAttribute: groups
    adminGroups: [dbollo-admins]
    allowedGroups: [staff]
    roles:
      - { group: pay-team, app: pay, role: editor }
    defaultRoles:
      - { app: "*", role: viewer }
  - id: plain
    type: oauth2
    clientId: dbollo
    clientSecret: s3cret
    authUrl: {idp}/authorize
    tokenUrl: {idp}/token
    userInfoUrl: {idp}/userinfo
    usernameAttribute: preferred_username
    authStyle: params
  - id: cas
    type: cas
    serverUrl: {idp}/cas
    usernameAttribute: preferred_username
    displayAttribute: name
    groupsAttribute: groups
    roles:
      - { group: pay-team, app: pay, role: owner }
`

func TestOIDCSignIn(t *testing.T) {
	e, idp := setupSSO(t, oidcConf)

	m := e.do("GET", "/api/auth/methods", nil, 200)
	if m["passwordLogin"] != "admins" || len(m["providers"].([]any)) != 3 {
		t.Fatalf("methods: %v", m)
	}

	// groups only in userinfo: Dbollo asks for them
	idp.SetUser("alice")
	alice := e.as(newClient())
	if got := alice.signIn(alice.c, "corp", "/apps/pay?env=DEV"); got != "/apps/pay?env=DEV" {
		t.Fatalf("landed on %q", got)
	}
	me := alice.do("GET", "/api/me", nil, 200)
	if me["user"] != "alice" || me["display"] != "Alice Wang" || me["admin"] != true || me["source"] != "corp" {
		t.Fatalf("alice: %v", me)
	}

	idp.SetUser("bob")
	bob := e.as(newClient())
	if got := bob.signIn(bob.c, "corp", "//evil.example.com"); got != "/" {
		t.Fatalf("next must stay inside the console: %q", got)
	}
	bob.do("GET", "/api/me", nil, 200)
	roles := map[string]string{}
	for _, app := range []string{"pay", "orders"} {
		for _, mb := range alice.doList("/api/apps/" + app + "/members") {
			if mb["username"] == "bob" {
				roles[app] = mb["role"].(string)
			}
		}
	}
	if roles["pay"] != "editor" || roles["orders"] != "viewer" {
		t.Fatalf("bob's roles: %v", roles)
	}
	// SSO users cannot use a Dbollo password, and only admins may
	bob.do("POST", "/api/me/password", map[string]string{"old": "x", "new": "abcdefgh1"}, 400)
	e.as(newClient()).do("POST", "/api/login", map[string]string{"username": "admin", "password": "admin123"}, 200)
	if err := e.svc.CreateUser(&core.Principal{User: "admin", Admin: true}, "local1", "", "secret123", false); err != nil {
		t.Fatal(err)
	}
	e.as(newClient()).do("POST", "/api/login", map[string]string{"username": "local1", "password": "secret123"}, 403)

	// not in allowedGroups
	idp.SetUser("eve")
	if got := e.as(newClient()).signIn(newClient(), "corp", ""); !strings.Contains(got, "sso_error=") {
		t.Fatalf("eve should be refused: %q", got)
	}
	// "admin" at the identity system is not Dbollo's admin
	idp.SetUser("admin")
	if got := e.signIn(newClient(), "corp", ""); !strings.Contains(got, "sso_error=") || !strings.Contains(mustUnescape(got), "本地账号") {
		t.Fatalf("admin collision: %q", got)
	}

	// logout also ends the session at the identity system
	out := bob.do("POST", "/api/logout", nil, 200)
	redirect, _ := out["redirect"].(string)
	u, _ := url.Parse(redirect)
	q := u.Query()
	if !strings.HasPrefix(redirect, idp.URL+"/logout?") || q.Get("id_token_hint") == "" || q.Get("client_id") != "dbollo" ||
		q.Get("post_logout_redirect_uri") != e.srv.URL+"/login" {
		t.Fatalf("logout redirect: %q", redirect)
	}
	bob.do("GET", "/api/me", nil, 401)
	if out := bob.do("POST", "/api/logout", nil, 200); out["redirect"] != nil {
		t.Fatal("second logout should not redirect again")
	}
	// a password login has nothing to end elsewhere
	if out := e.do("POST", "/api/logout", nil, 200); out["redirect"] != nil {
		t.Fatal("password logout redirected")
	}
}

func (e *env) doList(path string) []map[string]any {
	e.t.Helper()
	var out []map[string]any
	raw := e.doRaw("GET", path, nil, "", 200)
	if err := json.Unmarshal(raw, &out); err != nil {
		e.t.Fatal(err)
	}
	return out
}

func mustUnescape(s string) string { u, _ := url.QueryUnescape(s); return u }

func TestOAuth2AndCASSignIn(t *testing.T) {
	e, idp := setupSSO(t, oidcConf)
	idp.SetUser("bob")
	c := newClient()
	if got := e.signIn(c, "plain", ""); got != "/" {
		t.Fatalf("oauth2: %q", got)
	}
	me := e.as(c).do("GET", "/api/me", nil, 200)
	if me["user"] != "bob" || me["source"] != "plain" {
		t.Fatalf("oauth2 me: %v", me)
	}
	if out := e.as(c).do("POST", "/api/logout", nil, 200); out["redirect"] != nil {
		t.Fatal("plain OAuth2 has no logout endpoint configured")
	}

	// bob's account belongs to the OAuth2 provider: the same name in CAS
	// is not taken for the same person
	idp.SetUser("bob")
	c = newClient()
	if got := mustUnescape(e.signIn(c, "cas", "/requests")); !strings.Contains(got, "sso_error") || !strings.Contains(got, "linkProviders: [plain]") {
		t.Fatalf("cas signed in to the oauth2 account: %q", got)
	}
	e.as(c).do("GET", "/api/me", nil, 401)

	idp.SetUser("eve")
	c = newClient()
	if got := e.signIn(c, "cas", "/requests"); got != "/requests" {
		t.Fatalf("cas: %q", got)
	}
	me = e.as(c).do("GET", "/api/me", nil, 200)
	if me["user"] != "eve" || me["display"] != "Eve" || me["source"] != "cas" {
		t.Fatalf("cas me: %v", me)
	}
	out := e.as(c).do("POST", "/api/logout", nil, 200)
	if out["redirect"] != idp.URL+"/cas/logout?service="+url.QueryEscape(e.srv.URL+"/login") {
		t.Fatalf("cas logout: %v", out)
	}
}

func TestSignInRefusals(t *testing.T) {
	e, idp := setupSSO(t, oidcConf)
	noFollow := newClient()
	noFollow.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	get := func(c *http.Client, path string) *http.Response {
		res, err := c.Get(e.srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res
	}

	// a callback nobody started
	res := get(noFollow, "/api/auth/corp/callback?code=x&state=y")
	if res.StatusCode != 303 || !strings.HasPrefix(res.Header.Get("Location"), "/login?sso_error=") {
		t.Fatalf("forged callback: %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	// start, then come back with another state
	res = get(noFollow, "/api/auth/corp/login")
	loc, _ := url.Parse(res.Header.Get("Location"))
	if loc.Query().Get("code_challenge_method") != "S256" || loc.Query().Get("nonce") == "" {
		t.Fatalf("authorize request: %s", loc)
	}
	var stateCookie *http.Cookie
	for _, ck := range res.Cookies() {
		if ck.Name == sso.StateCookie {
			stateCookie = ck
		}
	}
	if stateCookie == nil || !stateCookie.HttpOnly || stateCookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("state cookie: %+v", stateCookie)
	}
	res = get(noFollow, "/api/auth/corp/callback?code=x&state=other")
	if !strings.Contains(mustUnescape(res.Header.Get("Location")), "状态不匹配") {
		t.Fatalf("wrong state: %s", res.Header.Get("Location"))
	}
	// the state is single use
	res = get(noFollow, "/api/auth/corp/callback?code=x&state="+loc.Query().Get("state"))
	if !strings.Contains(mustUnescape(res.Header.Get("Location")), "过期") {
		t.Fatalf("reused state: %s", res.Header.Get("Location"))
	}
	// the IdP's error comes through
	get(noFollow, "/api/auth/corp/login")
	res = get(noFollow, "/api/auth/corp/callback?error=access_denied&error_description=user+cancelled")
	if !strings.Contains(mustUnescape(res.Header.Get("Location")), "user cancelled") {
		t.Fatalf("idp error: %s", res.Header.Get("Location"))
	}
	// a replayed or forged ID token nonce
	idp.SetUser("bob")
	idp.BadNonce = true
	if got := e.signIn(newClient(), "corp", ""); !strings.Contains(mustUnescape(got), "nonce") {
		t.Fatalf("bad nonce: %q", got)
	}
	idp.BadNonce = false
	// unknown provider; LDAP form against a redirect provider
	if res := get(noFollow, "/api/auth/nope/login"); !strings.Contains(mustUnescape(res.Header.Get("Location")), "没有这种登录方式") {
		t.Fatal("unknown provider")
	}
	e.do("POST", "/api/auth/corp/login", map[string]string{"username": "a", "password": "b"}, 502)
}

func TestPasswordLoginOff(t *testing.T) {
	e, _ := setupSSO(t, strings.Replace(oidcConf, "passwordLogin: admins", "passwordLogin: off", 1))
	e.do("POST", "/api/login", map[string]string{"username": "admin", "password": "admin123"}, 403)
}

// The CAS takeover from the security review: an attacker starts a sign-in
// with forged Host / X-Forwarded-Host, sends the login link to a victim
// who is signed in at CAS, receives the ticket at their own site and
// replays it here. With publicUrl the ticket can only go to Dbollo itself.
func TestSSOCallbackNotForgeable(t *testing.T) {
	e, idp := setupSSO(t, oidcConf)
	attacker := newClient()
	attacker.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	forged := func(u string) *http.Response {
		t.Helper()
		req, _ := http.NewRequest("GET", u, nil)
		req.Host = "evil.example"
		req.Header.Set("X-Forwarded-Host", "evil.example")
		req.Header.Set("X-Forwarded-Proto", "https")
		res, err := attacker.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res
	}
	for _, provider := range []string{"cas", "corp", "plain"} {
		res := forged(e.srv.URL + "/api/auth/" + provider + "/login")
		loc, err := url.Parse(res.Header.Get("Location"))
		if err != nil || res.StatusCode != http.StatusFound {
			t.Fatalf("%s login: %d %v", provider, res.StatusCode, err)
		}
		back := loc.Query().Get("service")
		if back == "" {
			back = loc.Query().Get("redirect_uri")
		}
		if !strings.HasPrefix(back, e.srv.URL+"/api/auth/"+provider+"/callback") {
			t.Fatalf("%s: callback built from forged headers: %s", provider, back)
		}
	}

	// the victim (an admin at the identity system) opens the CAS link
	res := forged(e.srv.URL + "/api/auth/cas/login")
	idp.SetUser("alice")
	victim := &http.Client{CheckRedirect: attacker.CheckRedirect}
	vr, err := victim.Get(res.Header.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	vr.Body.Close()
	ticketURL, _ := url.Parse(vr.Header.Get("Location"))
	if ticketURL.Host == "evil.example" {
		t.Fatalf("the CAS ticket went to the attacker: %s", ticketURL)
	}
	if ticketURL.Host != strings.TrimPrefix(e.srv.URL, "http://") {
		t.Fatalf("the CAS ticket went elsewhere: %s", ticketURL)
	}
}

// The 2026-12-25 security check: with two providers, a user of the second
// one who picks the name of an admin of the first (an editable nickname in
// a self-service OAuth2 site) signed in as that admin. Accounts now take
// sign-ins only from their own provider, unless linkProviders says so.
func TestSSOAccountsStayWithTheirProvider(t *testing.T) {
	e, idp := setupSSO(t, oidcConf)
	idp.SetUser("alice") // an admin through corp's adminGroups
	c := newClient()
	if got := e.signIn(c, "corp", ""); got != "/" {
		t.Fatalf("corp: %q", got)
	}
	if me := e.as(c).do("GET", "/api/me", nil, 200); me["admin"] != true || me["source"] != "corp" {
		t.Fatalf("alice: %v", me)
	}
	// eve sets her nickname to alice in the OAuth2 site
	idp.Users["eve"]["preferred_username"] = "alice"
	idp.SetUser("eve")
	c = newClient()
	if got := mustUnescape(e.signIn(c, "plain", "")); !strings.Contains(got, "属于身份源 corp") {
		t.Fatalf("plain took over alice: %q", got)
	}
	e.as(c).do("GET", "/api/me", nil, 401)

	// an operator who knows the two are one directory links them
	conf := strings.Replace(oidcConf, "    authStyle: params\n", "    authStyle: params\n    linkProviders: [corp]\n", 1)
	e2, idp2 := setupSSO(t, conf)
	idp2.SetUser("alice")
	c = newClient()
	e2.signIn(c, "corp", "")
	idp2.Users["eve"]["preferred_username"] = "alice"
	idp2.SetUser("eve")
	c = newClient()
	if got := e2.signIn(c, "plain", ""); got != "/" {
		t.Fatalf("linked provider refused: %q", got)
	}
	// the account still belongs to corp
	if me := e2.as(c).do("GET", "/api/me", nil, 200); me["user"] != "alice" || me["source"] != "corp" {
		t.Fatalf("linked sign-in: %v", me)
	}
}

// An email used as the user name must be verified by the identity system,
// and OIDC userinfo must say whose claims it holds (sub).
func TestOIDCClaimChecks(t *testing.T) {
	conf := strings.Replace(oidcConf, "    groupsAttribute: groups\n    adminGroups:", "    usernameAttribute: email\n    groupsAttribute: groups\n    adminGroups:", 1)
	e, idp := setupSSO(t, conf)
	// mallory typed the CEO's address into her profile
	idp.Users["mallory"] = map[string]any{"email": "ceo@corp.example", "email_verified": false, "groups": []any{"staff"}}
	idp.Users["ceo"] = map[string]any{"email": "ceo@corp.example", "email_verified": true, "groups": []any{"staff"}}
	idp.SetUser("mallory")
	c := newClient()
	if got := mustUnescape(e.signIn(c, "corp", "")); !strings.Contains(got, "email_verified") {
		t.Fatalf("unverified email signed in: %q", got)
	}
	idp.SetUser("ceo")
	c = newClient()
	if got := e.signIn(c, "corp", ""); got != "/" {
		t.Fatalf("verified email: %q", got)
	}

	e2, idp2 := setupSSO(t, oidcConf)
	idp2.UserinfoNoSub = true // groups come from userinfo
	idp2.SetUser("bob")
	c = newClient()
	if got := mustUnescape(e2.signIn(c, "corp", "")); !strings.Contains(got, "sub") {
		t.Fatalf("userinfo without sub accepted: %q", got)
	}
}

package sso

import (
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func env(m map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
}

func TestParseConfig(t *testing.T) {
	raw := `
publicUrl: https://dbollo.example.com/
passwordLogin: admins
providers:
  - id: corp
    type: oidc
    name: 公司账号
    issuer: https://sso.example.com/realms/x
    clientId: dbollo
    clientSecret: ${OIDC_SECRET}
    groupsAttribute: groups
    adminGroups: [ops]
    roles:
      - { group: pay, app: payment, role: editor }
  - id: ad
    type: ldap
    url: ldaps://ad.example.com:636
    bindDN: cn=svc,dc=example,dc=com
    bindPassword: ${BIND_PW}
    baseDN: dc=example,dc=com
    userFilter: (sAMAccountName={username})
    autoCreate: false
`
	// a secret with YAML-looking text must stay a plain value
	c, err := Parse([]byte(raw), env(map[string]string{"OIDC_SECRET": `a"b: #c`, "BIND_PW": "pw"}))
	if err != nil {
		t.Fatal(err)
	}
	if c.PublicURL != "https://dbollo.example.com" || c.PasswordLogin != PasswordAdmins {
		t.Fatalf("top level: %+v", c)
	}
	p := c.Providers[0]
	if p.ClientSecret != `a"b: #c` || p.UsernameAttribute != "preferred_username" || len(p.Scopes) != 3 || !*p.AutoCreate {
		t.Fatalf("oidc defaults: %+v", p)
	}
	l := c.Providers[1]
	if l.BindPassword != "pw" || *l.AutoCreate || l.GroupNameAttribute != "cn" || l.Timeout == 0 {
		t.Fatalf("ldap: %+v", l)
	}
}

func TestParseConfigErrors(t *testing.T) {
	cases := map[string]string{
		"environment variable NOPE": "providers:\n  - {id: a, type: oidc, issuer: https://x, clientId: c, clientSecret: '${NOPE}'}",
		"field clientID not found":  "providers:\n  - {id: a, type: oidc, issuer: https://x, clientID: c}",
		"clientId is required":      "providers:\n  - {id: a, type: oidc, issuer: https://x}",
		"unknown type":              "providers:\n  - {id: a, type: saml}",
		"duplicate id":              "providers:\n  - {id: a, type: cas, serverUrl: https://x}\n  - {id: a, type: cas, serverUrl: https://y}",
		"id must be":                "providers:\n  - {id: 'A B', type: cas, serverUrl: https://x}",
		"must contain {username}":   "providers:\n  - {id: a, type: ldap, url: 'ldap://x', baseDN: dc=x, userFilter: (uid=x)}",
		"ldap://host:port":          "providers:\n  - {id: a, type: ldap, url: 'http://x', baseDN: dc=x}",
		"nobody could sign in":      "passwordLogin: off",
		"passwordLogin must be":     "passwordLogin: some",
		"roles: each rule":          "providers:\n  - {id: a, type: cas, serverUrl: https://x, roles: [{group: g, app: x, role: admin}]}",
		"bindDN and bindPassword":   "providers:\n  - {id: a, type: ldap, url: 'ldap://x', baseDN: dc=x, bindDN: cn=x}",
	}
	for want, raw := range cases {
		_, err := Parse([]byte(raw), env(nil))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v", want, err)
		}
	}
	if c, err := Parse(nil, env(nil)); err != nil || c.PasswordLogin != PasswordAll {
		t.Fatalf("empty file: %v %+v", err, c)
	}
}

func TestAccountMapping(t *testing.T) {
	c, err := Parse([]byte(`
publicUrl: https://dbollo.example.com
providers:
  - id: c
    type: cas
    serverUrl: https://cas.example.com/cas
    allowedGroups: [staff]
    adminGroups: [Ops]
    roles:
      - { group: pay-team, app: payment, role: editor }
      - { group: pay-leads, app: payment, role: owner }
      - { group: staff, app: "*", role: viewer }
    defaultRoles:
      - { app: docs, role: viewer }
`), env(nil))
	if err != nil {
		t.Fatal(err)
	}
	p := &c.Providers[0]
	a, err := p.Account(Identity{Username: "bob", Groups: []string{"Staff", "pay-team", "pay-leads"}})
	if err != nil {
		t.Fatal(err)
	}
	want := []AppRole{{"*", "viewer"}, {"docs", "viewer"}, {"payment", "owner"}}
	if !reflect.DeepEqual(a.Roles, want) || a.Admin == nil || *a.Admin || a.Display != "bob" || a.Source != "c" {
		t.Fatalf("account: %+v", a)
	}
	a, _ = p.Account(Identity{Username: "alice", Display: "Alice", Groups: []string{"staff", "OPS"}})
	if !*a.Admin {
		t.Fatal("group names match without regard to case")
	}
	if _, err := p.Account(Identity{Username: "eve", Groups: []string{"contractors"}}); err != ErrDenied {
		t.Fatalf("allowedGroups: %v", err)
	}
}

func TestClaims(t *testing.T) {
	m := map[string]any{
		"realm_access":               map[string]any{"roles": []any{"a", "b"}},
		"https://example.com/groups": []any{"/dept/ops", "cn=pay,ou=groups,dc=x"},
		"emp":                        float64(10086),
		"dept":                       "dev, qa",
		"dn":                         "cn=one,ou=g,dc=x",
	}
	if got := claimList(claim(m, "realm_access.roles")); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("nested: %v", got)
	}
	got := claimList(claim(m, "https://example.com/groups"))
	if !reflect.DeepEqual(got, []string{"/dept/ops", "cn=pay,ou=groups,dc=x"}) {
		t.Fatalf("dotted name: %v", got)
	}
	if got := (&Provider{ShortGroupNames: true}).groups(got); !reflect.DeepEqual(got, []string{"/dept/ops", "cn=pay,ou=groups,dc=x", "ops", "pay"}) {
		t.Fatalf("short names: %v", got)
	}
	if claimString(claim(m, "emp")) != "10086" {
		t.Fatal("numbers")
	}
	if got := claimList(claim(m, "dept")); !reflect.DeepEqual(got, []string{"dev", "qa"}) {
		t.Fatalf("comma list: %v", got)
	}
	if got := claimList(claim(m, "dn")); !reflect.DeepEqual(got, []string{"cn=one,ou=g,dc=x"}) {
		t.Fatalf("a DN is not split at its commas: %v", got)
	}
	if claim(m, "missing.path") != nil {
		t.Fatal("missing")
	}
}

func TestNormUser(t *testing.T) {
	p := &Provider{UsernameAttribute: "u"}
	if u, err := p.normUser(" Alice@Example.com "); err != nil || u != "alice@example.com" {
		t.Fatal(u, err)
	}
	for _, bad := range []string{"", "a b", "-x", "x/y", strings.Repeat("a", 65)} {
		if _, err := p.normUser(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	p.KeepUsernameCase = true
	if u, _ := p.normUser("Alice"); u != "Alice" {
		t.Fatal("keep case")
	}
}

func TestParseCAS(t *testing.T) {
	user, attrs, err := parseCAS([]byte(`<cas:serviceResponse xmlns:cas="http://www.yale.edu/tp/cas">
  <cas:authenticationSuccess>
    <cas:user>bob</cas:user>
    <cas:attributes>
      <cas:cn>Bob Li</cas:cn>
      <cas:memberOf>cn=a,ou=g,dc=x</cas:memberOf>
      <cas:memberOf>cn=b,ou=g,dc=x</cas:memberOf>
    </cas:attributes>
    <cas:proxyGrantingTicket>PGTIOU-1</cas:proxyGrantingTicket>
  </cas:authenticationSuccess>
</cas:serviceResponse>`))
	if err != nil || user != "bob" || !reflect.DeepEqual(attrs["memberof"], []string{"cn=a,ou=g,dc=x", "cn=b,ou=g,dc=x"}) || attrs["cn"][0] != "Bob Li" {
		t.Fatalf("%v %q %v", err, user, attrs)
	}
	_, _, err = parseCAS([]byte(`<cas:serviceResponse xmlns:cas="http://www.yale.edu/tp/cas"><cas:authenticationFailure code="INVALID_TICKET">Ticket ST-1 not recognized</cas:authenticationFailure></cas:serviceResponse>`))
	if err == nil || !strings.Contains(err.Error(), "INVALID_TICKET") {
		t.Fatal(err)
	}
	if _, _, err := parseCAS([]byte(`<html>nope</html>`)); err == nil {
		t.Fatal("not a CAS response")
	}
}

func TestSafeNext(t *testing.T) {
	for in, want := range map[string]string{
		"":                  "/",
		"/apps/x?tab=1":     "/apps/x?tab=1",
		"//evil.com":        "/",
		"https://evil.com":  "/",
		"/\\evil.com":       "/",
		"/api/auth/x/login": "/",
		"/ok\r\nSet-Cookie": "/",
	} {
		if got := SafeNext(in); got != want {
			t.Errorf("SafeNext(%q) = %q", in, got)
		}
	}
}

// Callback addresses must never come from request headers: with an OIDC,
// OAuth2 or CAS provider and no publicUrl, anyone could start a sign-in
// with X-Forwarded-Host pointing at their own site, receive the victim's
// CAS ticket or code there and replay it at Dbollo.
func TestPublicURLRequiredForRedirectProviders(t *testing.T) {
	for _, raw := range []string{
		"providers:\n  - {id: a, type: cas, serverUrl: https://cas.example.com/cas}",
		"providers:\n  - {id: a, type: oidc, issuer: https://x, clientId: c}",
		"providers:\n  - {id: a, type: oauth2, clientId: c, authUrl: https://x/a, tokenUrl: https://x/t, userInfoUrl: https://x/u}",
		"providers:\n  - {id: l, type: ldap, url: 'ldap://x', baseDN: dc=x}\n  - {id: a, type: cas, serverUrl: https://cas.example.com/cas, serviceUrl: https://dbollo.example.com/api/auth/a/callback}",
	} {
		if _, err := Parse([]byte(raw), env(nil)); err == nil || !strings.Contains(err.Error(), "publicUrl is required") {
			t.Errorf("%q: got %v", raw, err)
		}
	}
	// LDAP signs in with a form here and redirects nowhere
	if _, err := Parse([]byte("providers:\n  - {id: l, type: ldap, url: 'ldap://x', baseDN: dc=x}"), env(nil)); err != nil {
		t.Fatal(err)
	}
	if _, err := Parse([]byte("publicUrl: https://dbollo.example.com\nproviders:\n  - {id: a, type: cas, serverUrl: https://cas.example.com/cas}"), env(nil)); err != nil {
		t.Fatal(err)
	}
}

func TestCallbackIgnoresForwardedHost(t *testing.T) {
	c, err := Parse([]byte("publicUrl: https://dbollo.example.com\nproviders:\n  - {id: c, type: cas, serverUrl: https://cas.example.com/cas}"), env(nil))
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager(c, nil)
	r := httptest.NewRequest("GET", "http://evil.example/api/auth/c/login", nil)
	r.Header.Set("X-Forwarded-Host", "evil.example")
	r.Header.Set("X-Forwarded-Proto", "https")
	if got := m.casService(r, &c.Providers[0], "s"); got != "https://dbollo.example.com/api/auth/c/callback?state=s" {
		t.Fatalf("cas service: %s", got)
	}
	// without publicUrl (LDAP only) the header is not read either
	m = NewManager(&Config{PasswordLogin: PasswordAll}, nil)
	r = httptest.NewRequest("GET", "http://dbollo.internal/login", nil)
	r.Header.Set("X-Forwarded-Host", "evil.example")
	if got := m.base(r); got != "http://dbollo.internal" {
		t.Fatalf("base: %s", got)
	}
}

// The 2026-12-25 security check: a rule for "dbollo-admins" matched any
// group of that short name, wherever it sat (cn=dbollo-admins,ou=anyone,
// /anyone/dbollo-admins), in any case. Where people may create groups
// (Keycloak subgroups, delegated AD OUs) anyone could become admin.
func TestGroupsMatchByFullName(t *testing.T) {
	parse := func(extra string) *Provider {
		t.Helper()
		c, err := Parse([]byte(`
publicUrl: https://dbollo.example.com
providers:
  - id: corp
    type: oidc
    issuer: https://sso.example.com
    clientId: dbollo
    groupsAttribute: groups
    adminGroups: [dbollo-admins, "/corp/platform", "cn=ops,ou=groups,dc=corp"]
`+extra), env(nil))
		if err != nil {
			t.Fatal(err)
		}
		return &c.Providers[0]
	}
	admin := func(p *Provider, groups ...any) bool {
		t.Helper()
		a, err := p.Account(Identity{Provider: p.ID, Username: "x", Groups: p.groups(claimList(groups))})
		if err != nil {
			t.Fatal(err)
		}
		return *a.Admin
	}
	p := parse("")
	for _, g := range []string{"cn=dbollo-admins,ou=eve-made,dc=corp", "/eve/dbollo-admins", "CN=DBOLLO-ADMINS,OU=x,DC=y", "/eve/platform", "cn=ops,ou=eve,dc=corp"} {
		if admin(p, g) {
			t.Errorf("%s made an admin", g)
		}
	}
	for _, g := range []string{"dbollo-admins", "/corp/platform", "cn=ops,ou=groups,dc=corp", "CN=ops,OU=groups,DC=corp"} {
		if !admin(p, g) {
			t.Errorf("%s did not make an admin", g)
		}
	}
	// the old matching, for directories where only admins create groups
	if p := parse("    shortGroupNames: true\n"); !admin(p, "cn=dbollo-admins,ou=groups,dc=corp") || !admin(p, "/dept/dbollo-admins") {
		t.Error("shortGroupNames: short names not matched")
	}
}

// The 2026-12-25 security check: email_verified was never checked and a
// userinfo response without sub was accepted.
func TestClaimsPeopleCouldChoose(t *testing.T) {
	oidcP := &Provider{Type: TypeOIDC, UsernameAttribute: "email"}
	oauthP := &Provider{Type: TypeOAuth2, UsernameAttribute: "email"}
	cases := []struct {
		p      *Provider
		claims map[string]any
		ok     bool
	}{
		{oidcP, map[string]any{"sub": "1", "email": "ceo@corp.example"}, false},
		{oidcP, map[string]any{"sub": "1", "email": "ceo@corp.example", "email_verified": false}, false},
		{oidcP, map[string]any{"sub": "1", "email": "ceo@corp.example", "email_verified": "false"}, false},
		{oidcP, map[string]any{"sub": "1", "email": "ceo@corp.example", "email_verified": true}, true},
		{oidcP, map[string]any{"sub": "1", "email": "ceo@corp.example", "email_verified": "true"}, true},
		{oidcP, map[string]any{"email": "ceo@corp.example", "email_verified": true}, false}, // no sub
		{&Provider{Type: TypeOIDC, UsernameAttribute: "email", AllowUnverifiedEmail: true}, map[string]any{"sub": "1", "email": "x@y"}, true},
		{&Provider{Type: TypeOIDC, UsernameAttribute: "preferred_username"}, map[string]any{"sub": "1", "preferred_username": "x"}, true},
		{oauthP, map[string]any{"email": "x@y"}, true}, // most OAuth2 servers say nothing
		{oauthP, map[string]any{"email": "x@y", "email_verified": false}, false},
	}
	for i, c := range cases {
		if err := c.p.checkClaims(c.claims); (err == nil) != c.ok {
			t.Errorf("case %d (%v): %v", i, c.claims, err)
		}
	}
}

package httpapi

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

// raw sends a request with the env's cookie jar and the given headers.
func (e *env) raw(method, path, body string, hdr map[string]string) (int, string) {
	e.t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, _ := http.NewRequest(method, e.srv.URL+path, rd)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := e.c.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func (e *env) userExists(name string) bool {
	e.t.Helper()
	for _, u := range e.doList("/api/users") {
		if u["username"] == name {
			return true
		}
	}
	return false
}

// The 2026-12-25 security check created an admin with a text/plain POST
// from another origin that carried only the session cookie. Each of these
// requests must now be refused before reaching the handler.
func TestCrossSiteRequestsRefused(t *testing.T) {
	e := setup(t)
	e.do("POST", "/api/login", map[string]string{"username": "admin", "password": "admin123"}, 200)
	evil := `{"username":"csrf2","admin":true,"password":"Attacker-Chosen-9!"}`

	cases := []struct {
		name string
		hdr  map[string]string
		want int
	}{
		// a sibling subdomain is same-site, so SameSite=Strict sends the cookie
		{"sibling subdomain", map[string]string{"Content-Type": "text/plain", "Origin": "https://other.corp.example", "Sec-Fetch-Site": "same-site"}, 403},
		{"other site", map[string]string{"Content-Type": "text/plain", "Origin": "https://evil.example", "Sec-Fetch-Site": "cross-site"}, 403},
		// older browsers send Origin but no Sec-Fetch-Site
		{"origin only", map[string]string{"Content-Type": "text/plain", "Origin": "https://other.corp.example"}, 403},
		{"json from another origin", map[string]string{"Content-Type": "application/json", "Origin": "https://other.corp.example"}, 403},
		// a browser that sends neither header: a form or simple fetch can
		// only send text/plain, form or multipart bodies
		{"no origin, text/plain", map[string]string{"Content-Type": "text/plain"}, 415},
		{"no origin, form", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, 415},
		{"no origin, no type", nil, 415},
	}
	for _, c := range cases {
		code, body := e.raw("POST", "/api/users", evil, c.hdr)
		if code != c.want {
			t.Errorf("%s: want %d got %d: %s", c.name, c.want, code, body)
		}
	}
	if e.userExists("csrf2") {
		t.Fatal("cross-site request created the admin")
	}

	// a bodyless state change is refused by origin too
	e.do("POST", "/api/users", map[string]any{"username": "bob", "password": "bob-pass-123"}, 200)
	if code, body := e.raw("POST", "/api/users/bob/disable", "", map[string]string{"Origin": "https://other.corp.example", "Sec-Fetch-Site": "same-site"}); code != 403 {
		t.Fatalf("bodyless cross-site disable: %d %s", code, body)
	}

	// the console itself: same-origin JSON goes through
	if code, body := e.raw("POST", "/api/users", `{"username":"carol","password":"carol-pass-123"}`,
		map[string]string{"Content-Type": "application/json; charset=utf-8", "Origin": e.srv.URL, "Sec-Fetch-Site": "same-origin"}); code != 200 {
		t.Fatalf("same-origin console request: %d %s", code, body)
	}
	// reads are never blocked
	if code, _ := e.raw("GET", "/api/users", "", map[string]string{"Origin": "https://evil.example", "Sec-Fetch-Site": "cross-site"}); code != 200 {
		t.Fatalf("cross-site GET: %d", code)
	}

	// scripts with a bearer token send no browser headers and any body type
	e.do("POST", "/api/apps", map[string]string{"id": "demo"}, 200)
	tok := e.do("POST", "/api/apps/demo/tokens", map[string]string{"name": "ci", "scope": "openapi:write"}, 200)["token"].(string)
	script := e.browser()
	if code, body := script.raw("PUT", ns+"/items/k1", `{"value":"v"}`, map[string]string{"Authorization": "Bearer " + tok, "Content-Type": "text/plain"}); code != 200 {
		t.Fatalf("bearer script: %d %s", code, body)
	}
	// password login without a session cookie is not subject to the
	// content-type rule (curl -d), only to the origin check
	if code, body := script.raw("POST", "/api/login", `{"username":"admin","password":"admin123"}`, map[string]string{"Content-Type": "application/x-www-form-urlencoded"}); code != 200 {
		t.Fatalf("curl-style login: %d %s", code, body)
	}
	if code, _ := e.browser().raw("POST", "/api/login", `{"username":"admin","password":"admin123"}`, map[string]string{"Origin": "https://evil.example", "Sec-Fetch-Site": "cross-site"}); code != 403 {
		t.Fatalf("cross-site login: %d", code)
	}
}

// Behind a reverse proxy that rewrites Host, a browser without
// Sec-Fetch-Site is still accepted from a trusted origin.
func TestTrustedOrigins(t *testing.T) {
	e := setup(t)
	e.do("POST", "/api/login", map[string]string{"username": "admin", "password": "admin123"}, 200)
	body := `{"username":"dave","password":"dave-pass-123"}`
	hdr := map[string]string{"Content-Type": "application/json", "Origin": "https://dbollo.example.com"}
	if code, _ := e.raw("POST", "/api/users", body, hdr); code != 403 {
		t.Fatalf("untrusted origin: %d", code)
	}
	if err := e.h.SetTrustedOrigins([]string{" https://dbollo.example.com/ "}); err != nil {
		t.Fatal(err)
	}
	if code, b := e.raw("POST", "/api/users", body, hdr); code != 200 {
		t.Fatalf("trusted origin: %d %s", code, b)
	}
	if err := e.h.SetTrustedOrigins([]string{"https://dbollo.example.com/path"}); err == nil {
		t.Fatal("origin with a path accepted")
	}
}

func TestSecurityHeaders(t *testing.T) {
	e := setup(t)
	for _, p := range []string{"/", "/api/me", "/livez"} {
		resp, err := e.c.Get(e.srv.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		for k, v := range map[string]string{"X-Content-Type-Options": "nosniff", "X-Frame-Options": "DENY",
			"Content-Security-Policy": "frame-ancestors 'none'", "Referrer-Policy": "same-origin"} {
			if got := resp.Header.Get(k); got != v {
				t.Errorf("%s %s = %q", p, k, got)
			}
		}
	}
}

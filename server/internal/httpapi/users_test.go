package httpapi

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestUserAdministrationOverHTTP(t *testing.T) {
	e := setup(t)
	e.do("POST", "/api/login", map[string]string{"username": "admin", "password": "admin123"}, 200)
	// no password: one is generated, shown once, and must be changed
	pw := e.do("POST", "/api/users", map[string]any{"username": "alice"}, 200)["password"].(string)
	alice := e.browser()
	alice.do("POST", "/api/login", map[string]string{"username": "alice", "password": pw}, 200)
	if me := alice.do("GET", "/api/me", nil, 200); me["mustChangePassword"] != true {
		t.Fatalf("me: %v", me)
	}
	r := alice.do("GET", "/api/apps", nil, 403)
	if r["code"] != "password_change_required" {
		t.Fatalf("blocked call: %v", r)
	}
	alice.do("POST", "/api/me/password", map[string]string{"old": pw, "new": "alice-pass-1"}, 200)
	if me := alice.do("GET", "/api/me", nil, 200); me["mustChangePassword"] != nil {
		t.Fatalf("flag still set: %v", me)
	}
	alice.do("GET", "/api/apps", nil, 200)

	// non-admins can't manage accounts
	alice.do("POST", "/api/users/admin/disable", nil, 403)
	alice.do("POST", "/api/users/admin/reset-password", map[string]any{}, 403)
	alice.do("DELETE", "/api/users/admin", nil, 403)

	// disable ends alice's session right away
	e.do("POST", "/api/users/alice/disable", nil, 200)
	alice.do("GET", "/api/me", nil, 401)
	if r := alice.do("POST", "/api/login", map[string]string{"username": "alice", "password": "alice-pass-1"}, 401); !strings.Contains(r["error"].(string), "停用") {
		t.Fatalf("disabled login: %v", r)
	}
	e.do("POST", "/api/users/alice/enable", nil, 200)
	alice.do("POST", "/api/login", map[string]string{"username": "alice", "password": "alice-pass-1"}, 200)

	// reset
	pw = e.do("POST", "/api/users/alice/reset-password", map[string]any{"mustChangePassword": true}, 200)["password"].(string)
	alice.do("GET", "/api/me", nil, 401)
	alice.do("POST", "/api/login", map[string]string{"username": "alice", "password": pw}, 200)
	alice.do("GET", "/api/apps", nil, 403)

	// delete
	e.do("DELETE", "/api/users/alice", nil, 200)
	alice.do("GET", "/api/me", nil, 401)
	e.do("POST", "/api/users", map[string]any{"username": "alice", "password": "secret123"}, 409)
	e.do("DELETE", "/api/users/admin", nil, 400) // not yourself
}

func TestLoginLockoutOverHTTP(t *testing.T) {
	e := setup(t)
	e.do("POST", "/api/login", map[string]string{"username": "admin", "password": "admin123"}, 200)
	e.do("POST", "/api/users", map[string]any{"username": "bob", "password": "bob-pass-1"}, 200)
	b := e.browser()
	for i := 0; i < 4; i++ {
		b.do("POST", "/api/login", map[string]string{"username": "bob", "password": "nope-nope"}, 401)
	}
	req, _ := http.NewRequest("POST", e.srv.URL+"/api/login", strings.NewReader(`{"username":"bob","password":"nope-nope"}`))
	resp, err := b.c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 429 || resp.Header.Get("Retry-After") == "" {
		t.Fatalf("fifth failure: %d %q", resp.StatusCode, resp.Header.Get("Retry-After"))
	}
	b.do("POST", "/api/login", map[string]string{"username": "bob", "password": "bob-pass-1"}, 429)
	raw := e.doRaw("GET", "/api/users", nil, "", 200)
	if !strings.Contains(string(raw), `"locked":true`) {
		t.Fatalf("admin can't see the lock: %s", raw)
	}
	e.do("POST", "/api/users/bob/unlock", nil, 200)
	b.do("POST", "/api/login", map[string]string{"username": "bob", "password": "bob-pass-1"}, 200)
}

func TestEnvGrantsOverHTTP(t *testing.T) {
	e := setup(t)
	e.do("POST", "/api/login", map[string]string{"username": "admin", "password": "admin123"}, 200)
	e.do("POST", "/api/apps", map[string]string{"id": "demo"}, 200)
	e.do("POST", "/api/users", map[string]any{"username": "dev", "password": "dev-pass-1"}, 200)
	e.do("PUT", "/api/apps/demo/members/dev", map[string]string{"role": "editor"}, 200)
	dev := e.browser()
	dev.do("POST", "/api/login", map[string]string{"username": "dev", "password": "dev-pass-1"}, 200)
	pro := "/api/apps/demo/envs/PRO/clusters/default/namespaces/application"
	dev.do("PUT", pro+"/items/k", map[string]string{"value": "1"}, 403)
	app := dev.do("GET", "/api/apps/demo", nil, 200)
	if roles := app["envRoles"].(map[string]any); roles["PRO"] != "viewer" || roles["DEV"] != "editor" {
		t.Fatalf("env roles: %v", roles)
	}
	e.do("PUT", "/api/apps/demo/members/dev/envs/PRO", map[string]string{"role": "editor"}, 200)
	dev.do("PUT", pro+"/items/k", map[string]string{"value": "1"}, 200)
	raw := e.doRaw("GET", "/api/apps/demo/members", nil, "", 200)
	if !strings.Contains(string(raw), `"envRoles":{"PRO":"editor"}`) {
		t.Fatalf("members: %s", raw)
	}
	e.do("DELETE", "/api/apps/demo/members/dev/envs/PRO", nil, 200)
	dev.do("PUT", pro+"/items/k", map[string]string{"value": "2"}, 403)
	// admins can switch protection off for an environment
	dev.do("PUT", "/api/envs/PRO", map[string]any{"description": "x", "protected": false}, 403)
	e.do("PUT", "/api/envs/PRO", map[string]any{"description": "生产环境", "protected": false}, 200)
	dev.do("PUT", pro+"/items/k", map[string]string{"value": "2"}, 200)
}

func TestLoginLimitPerAddress(t *testing.T) {
	var l loginLimiter
	now := time.Now()
	for i := 0; i < loginIPMaxFailures; i++ {
		if l.blocked("1.2.3.4", now) > 0 {
			t.Fatalf("blocked after %d failures", i)
		}
		l.failed("1.2.3.4", now)
	}
	if l.blocked("1.2.3.4", now) <= 0 {
		t.Fatal("not blocked")
	}
	if l.blocked("5.6.7.8", now) > 0 {
		t.Fatal("another address blocked")
	}
	if l.blocked("1.2.3.4", now.Add(loginIPWindow)) > 0 {
		t.Fatal("still blocked after the window")
	}
}

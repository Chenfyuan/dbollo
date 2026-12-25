package httpapi

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"testing"
	"time"

	"github.com/Chenfyuan/dbollo/server/internal/core"
)

// clientGet is a client request with an optional token; it returns the
// status, the warn-mode header and the body.
func clientGet(t *testing.T, e *env, path, token string) (int, string, string) {
	t.Helper()
	req, _ := http.NewRequest("GET", e.srv.URL+path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	resp, err := http.DefaultClient.Do(req.WithContext(ctx))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var b strings.Builder
	if strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		// the first event is enough
		rd := bufio.NewReader(resp.Body)
		for {
			line, err := rd.ReadString('\n')
			b.WriteString(line)
			if err != nil || strings.HasPrefix(line, "data:") {
				break
			}
		}
	} else {
		buf := make([]byte, 4096)
		n, _ := resp.Body.Read(buf)
		b.Write(buf[:n])
	}
	return resp.StatusCode, resp.Header.Get(AuthWarningHeader), b.String()
}

func publishOne(e *env, app string) {
	base := "/api/apps/" + app + "/envs/DEV/clusters/default/namespaces/application"
	e.do("PUT", base+"/items/port", map[string]any{"value": "8080"}, 200)
	e.do("PUT", base+"/items/db.password", map[string]any{"value": "s3cret", "secret": true}, 200)
	e.do("POST", base+"/publish", map[string]any{"title": "init"}, 200)
}

func TestNewAppsEnforceClientAuthByDefault(t *testing.T) {
	e := setupWith(t, core.Options{})
	e.do("POST", "/api/login", map[string]string{"username": "admin", "password": "admin123"}, 200)

	a := e.do("POST", "/api/apps", map[string]string{"id": "shop"}, 200)
	if a["clientAuthMode"] != core.AuthEnforce || a["clientAuthEffective"] != core.AuthEnforce || a["clientAuth"] != true {
		t.Fatalf("new app %v", a)
	}
	publishOne(e, "shop")
	fetch := "/v1/configs/shop/DEV/default/application?instance=pod-1"

	// no token: 401 that says what to do
	code, _, body := clientGet(t, e, fetch, "")
	if code != 401 || !strings.Contains(body, "访问令牌") {
		t.Fatalf("tokenless fetch: %d %s", code, body)
	}
	for _, p := range []string{"/v1/watch?app=shop&env=DEV&ns=application:0", "/v1/notifications?app=shop&env=DEV&ns=application:0&timeout=1"} {
		if code, _, body := clientGet(t, e, p, ""); code != 401 {
			t.Fatalf("tokenless %s: %d %s", p, code, body)
		}
	}
	// a token of another app, or another env, is not enough
	e.do("POST", "/api/apps", map[string]any{"id": "other", "clientAuthMode": "off"}, 200)
	otherTok := e.do("POST", "/api/apps/other/tokens", map[string]string{"name": "x", "scope": "client"}, 200)["token"].(string)
	if code, _, body := clientGet(t, e, fetch, otherTok); code != 401 || !strings.Contains(body, "无效") {
		t.Fatalf("other app's token: %d %s", code, body)
	}
	proTok := e.do("POST", "/api/apps/shop/tokens", map[string]string{"name": "pro", "scope": "client", "env": "PRO"}, 200)["token"].(string)
	if code, _, _ := clientGet(t, e, fetch, proTok); code != 401 {
		t.Fatalf("PRO token on DEV: %d", code)
	}
	// the right token: everything, secrets included, and no warning
	tok := e.do("POST", "/api/apps/shop/tokens", map[string]string{"name": "sdk", "scope": "client"}, 200)["token"].(string)
	code, warn, body := clientGet(t, e, fetch, tok)
	if code != 200 || warn != "" || !strings.Contains(body, "s3cret") {
		t.Fatalf("fetch with token: %d %q %s", code, warn, body)
	}
	if code, _, body := clientGet(t, e, "/v1/watch?app=shop&env=DEV&ns=application:0", tok); code != 200 || !strings.Contains(body, "application") {
		t.Fatalf("watch with token: %d %s", code, body)
	}

	// the old boolean still works both ways, and an update without either keeps the mode
	if a := e.do("POST", "/api/apps", map[string]any{"id": "legacy", "clientAuth": false}, 200); a["clientAuthMode"] != core.AuthOff {
		t.Fatalf("clientAuth false: %v", a)
	}
	e.do("PUT", "/api/apps/legacy", map[string]any{"name": "Legacy", "clientAuth": true}, 200)
	if a := e.do("GET", "/api/apps/legacy", nil, 200); a["clientAuthMode"] != core.AuthEnforce {
		t.Fatalf("clientAuth true: %v", a)
	}
	e.do("PUT", "/api/apps/legacy", map[string]any{"name": "Legacy", "description": "renamed"}, 200)
	if a := e.do("GET", "/api/apps/legacy", nil, 200); a["clientAuthMode"] != core.AuthEnforce || a["description"] != "renamed" {
		t.Fatalf("update without mode: %v", a)
	}
	e.do("PUT", "/api/apps/legacy", map[string]any{"name": "Legacy", "clientAuthMode": "sometimes"}, 400)
	e.do("POST", "/api/apps", map[string]any{"id": "bad", "clientAuthMode": "sometimes"}, 400)

	// a viewer cannot change it
	e.do("POST", "/api/users", map[string]any{"username": "vv", "password": "vv-pass-123"}, 200)
	e.do("PUT", "/api/apps/shop/members/vv", map[string]string{"role": "viewer"}, 200)
	v := &env{t: t, srv: e.srv, c: newJarClient()}
	v.do("POST", "/api/login", map[string]string{"username": "vv", "password": "vv-pass-123"}, 200)
	v.do("PUT", "/api/apps/shop", map[string]any{"name": "shop", "clientAuthMode": "off"}, 403)

	m := string(e.doRaw("GET", "/metrics", nil, "", 200))
	if !strings.Contains(m, "dbollo_client_rejected_total") || strings.Contains(m, "dbollo_client_rejected_total 0\n") {
		t.Fatalf("metrics:\n%s", m)
	}
}

func TestClientAuthWarnMode(t *testing.T) {
	e := setupWith(t, core.Options{})
	e.do("POST", "/api/login", map[string]string{"username": "admin", "password": "admin123"}, 200)
	e.do("POST", "/api/apps", map[string]any{"id": "shop", "clientAuthMode": "warn"}, 200)
	publishOne(e, "shop")

	// tokenless clients are still served (secrets masked), with a warning
	code, warn, body := clientGet(t, e, "/v1/configs/shop/DEV/default/application?instance=pod-1", "")
	if code != 200 || !strings.HasPrefix(warn, "missing-token") || strings.Contains(body, "s3cret") || !strings.Contains(body, "8080") {
		t.Fatalf("warn-mode fetch: %d %q %s", code, warn, body)
	}
	if code, warn, _ := clientGet(t, e, "/v1/configs/shop/DEV/default/application?instance=pod-3", "dbk_nope"); code != 200 || !strings.HasPrefix(warn, "invalid-token") {
		t.Fatalf("bad token in warn mode: %d %q", code, warn)
	}
	if code, warn, _ := clientGet(t, e, "/v1/watch?app=shop&env=DEV&ns=application:0&instance=pod-1", ""); code != 200 || warn == "" {
		t.Fatalf("warn-mode watch: %d %q", code, warn)
	}
	if code, warn, _ := clientGet(t, e, "/v1/notifications?app=shop&env=DEV&ns=application:0&instance=pod-1", ""); code != 200 || warn == "" {
		t.Fatalf("warn-mode long poll: %d %q", code, warn)
	}
	tok := e.do("POST", "/api/apps/shop/tokens", map[string]string{"name": "sdk", "scope": "client"}, 200)["token"].(string)
	if code, warn, body := clientGet(t, e, "/v1/configs/shop/DEV/default/application?instance=pod-2", tok); code != 200 || warn != "" || !strings.Contains(body, "s3cret") {
		t.Fatalf("token in warn mode: %d %q", code, warn)
	}

	// the console sees which instances still have no token
	var ins []core.Instance
	json.Unmarshal(e.doRaw("GET", "/api/apps/shop/envs/DEV/clusters/default/namespaces/application/instances", nil, "", 200), &ins)
	anon := map[string]bool{}
	for _, in := range ins {
		anon[in.ID] = in.Anonymous
	}
	if !anon["pod-1"] || !anon["pod-3"] || anon["pod-2"] || len(anon) != 3 {
		t.Fatalf("instances %+v", ins)
	}
	a := e.do("GET", "/api/apps/shop", nil, 200)
	if a["clientAuthMode"] != core.AuthWarn || a["clientAuth"] != false || a["anonymousClients"].(float64) != 2 {
		t.Fatalf("app %v", a)
	}
	var apps []core.App
	json.Unmarshal(e.doRaw("GET", "/api/apps", nil, "", 200), &apps)
	if len(apps) != 1 || apps[0].AnonymousClients != 2 {
		t.Fatalf("apps %+v", apps)
	}
	o := e.do("GET", "/api/overview", nil, 200)
	if o["appsWithoutAuth"].(float64) != 1 || o["anonymousInstances"].(float64) != 2 || o["clientAuth"].(map[string]any)["default"] != core.AuthEnforce {
		t.Fatalf("overview %v", o)
	}
	// pod-1 gets a token: no longer flagged
	clientGet(t, e, "/v1/configs/shop/DEV/default/application?instance=pod-1", tok)
	if a := e.do("GET", "/api/apps/shop", nil, 200); a["anonymousClients"].(float64) != 1 {
		t.Fatalf("after pod-1 got a token: %v", a)
	}

	// switching to enforce takes effect at once
	e.do("PUT", "/api/apps/shop", map[string]any{"name": "shop", "clientAuthMode": "enforce"}, 200)
	if code, _, _ := clientGet(t, e, "/v1/configs/shop/DEV/default/application", ""); code != 401 {
		t.Fatalf("after enforce: %d", code)
	}
	if o := e.do("GET", "/api/overview", nil, 200); o["appsWithoutAuth"].(float64) != 0 {
		t.Fatalf("overview after enforce %v", o)
	}
}

func TestClientAuthServerMinimum(t *testing.T) {
	for _, tc := range []struct {
		min      string
		wantCode int
		wantWarn bool
	}{
		{core.AuthOff, 200, false},
		{core.AuthWarn, 200, true},
		{core.AuthEnforce, 401, false},
	} {
		t.Run(tc.min, func(t *testing.T) {
			e := setupWith(t, core.Options{ClientAuth: core.AuthPolicy{Default: core.AuthOff, Min: tc.min}})
			e.do("POST", "/api/login", map[string]string{"username": "admin", "password": "admin123"}, 200)
			a := e.do("POST", "/api/apps", map[string]string{"id": "old"}, 200)
			if a["clientAuthMode"] != core.AuthOff || a["clientAuthEffective"] != tc.min {
				t.Fatalf("app %v", a)
			}
			publishOne(e, "old")
			code, warn, _ := clientGet(t, e, "/v1/configs/old/DEV/default/application", "")
			if code != tc.wantCode || (warn != "") != tc.wantWarn {
				t.Fatalf("min %s: %d %q", tc.min, code, warn)
			}
			// a stricter app setting still wins over a lower minimum
			e.do("PUT", "/api/apps/old", map[string]any{"name": "old", "clientAuthMode": "enforce"}, 200)
			if code, _, _ := clientGet(t, e, "/v1/configs/old/DEV/default/application", ""); code != 401 {
				t.Fatalf("app enforce under min %s: %d", tc.min, code)
			}
		})
	}
}

func TestClientAuthPolicyValidation(t *testing.T) {
	if err := (core.AuthPolicy{Default: "maybe"}).Validate(); err == nil {
		t.Fatal("bad default accepted")
	}
	if err := (core.AuthPolicy{Default: "on", Min: "warn"}).Validate(); err != nil {
		t.Fatal(err)
	}
	if m, err := core.ParseAuthMode("ON"); err != nil || m != core.AuthEnforce {
		t.Fatalf("%q %v", m, err)
	}
}

func newJarClient() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar, Timeout: 10 * time.Second}
}

// Tokens of other scopes are not client tokens: an alerts token (kept in
// Alertmanager's config) or a read-only Open API token used to read every
// secret of its app in plain text through /v1, in enforce mode and in
// warn or off mode alike.
func TestOnlyClientTokensGetSecrets(t *testing.T) {
	e := setupWith(t, core.Options{})
	e.do("POST", "/api/login", map[string]string{"username": "admin", "password": "admin123"}, 200)
	e.do("POST", "/api/apps", map[string]string{"id": "billing"}, 200)
	publishOne(e, "billing")
	fetch := "/v1/configs/billing/DEV/default/application?instance=pod-1"
	for _, scope := range []string{"alerts", "openapi:read", "openapi:write"} {
		tok := e.do("POST", "/api/apps/billing/tokens", map[string]string{"name": scope, "scope": scope}, 200)["token"].(string)
		if code, _, body := clientGet(t, e, fetch, tok); code != 401 || strings.Contains(body, "s3cret") {
			t.Fatalf("%s token, enforce: %d %s", scope, code, body)
		}
		for _, mode := range []string{"warn", "off"} {
			e.do("PUT", "/api/apps/billing", map[string]any{"name": "billing", "clientAuthMode": mode}, 200)
			if code, _, body := clientGet(t, e, fetch, tok); code != 200 || strings.Contains(body, "s3cret") {
				t.Fatalf("%s token, %s: %d %s", scope, mode, code, body)
			}
		}
		e.do("PUT", "/api/apps/billing", map[string]any{"name": "billing", "clientAuthMode": "enforce"}, 200)
	}
	tok := e.do("POST", "/api/apps/billing/tokens", map[string]string{"name": "svc", "scope": "client"}, 200)["token"].(string)
	if code, _, body := clientGet(t, e, fetch, tok); code != 200 || !strings.Contains(body, "s3cret") {
		t.Fatalf("client token: %d %s", code, body)
	}
}

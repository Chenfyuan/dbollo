package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func (e *env) browser() *env {
	jar, _ := cookiejar.New(nil)
	return &env{t: e.t, srv: e.srv, svc: e.svc, c: &http.Client{Jar: jar, Timeout: 10 * time.Second}}
}

func TestChangePasswordOverHTTP(t *testing.T) {
	e := setup(t)
	e.do("POST", "/api/login", map[string]string{"username": "admin", "password": "admin123"}, 200)
	e.do("POST", "/api/users", map[string]any{"username": "alice", "password": "secret123"}, 200)

	laptop, phone := e.browser(), e.browser()
	for _, b := range []*env{laptop, phone} {
		b.do("POST", "/api/login", map[string]string{"username": "alice", "password": "secret123"}, 200)
	}
	if r := laptop.do("POST", "/api/me/password", map[string]string{"old": "nope-nope", "new": "brand-new-pass"}, 400); !strings.Contains(r["error"].(string), "当前密码不正确") {
		t.Fatalf("wrong old password: %v", r)
	}
	laptop.do("POST", "/api/me/password", map[string]string{"old": "secret123", "new": "short"}, 400)
	phone.do("GET", "/api/me", nil, 200) // failed attempts end nothing

	laptop.do("POST", "/api/me/password", map[string]string{"old": "secret123", "new": "brand-new-pass"}, 200)
	if me := laptop.do("GET", "/api/me", nil, 200); me["user"] != "alice" {
		t.Fatalf("the browser that changed the password should stay signed in: %v", me)
	}
	phone.do("GET", "/api/me", nil, 401)
	e.do("GET", "/api/me", nil, 200) // other users are not affected

	phone.do("POST", "/api/login", map[string]string{"username": "alice", "password": "secret123"}, 401)
	phone.do("POST", "/api/login", map[string]string{"username": "alice", "password": "brand-new-pass"}, 200)
	phone.do("GET", "/api/me", nil, 200)

	// an Open API token cannot change anyone's password
	e.do("POST", "/api/apps", map[string]string{"id": "demo"}, 200)
	tok := e.do("POST", "/api/apps/demo/tokens", map[string]string{"name": "ci", "scope": "openapi:write"}, 200)["token"].(string)
	anon := &env{t: t, srv: e.srv, c: &http.Client{}}
	anon.doRaw("POST", "/api/me/password", map[string]string{"old": "admin123", "new": "brand-new-pass"}, tok, 403)
	e.do("POST", "/api/logout", nil, 200)
	e.do("POST", "/api/login", map[string]string{"username": "admin", "password": "admin123"}, 200)
}

func TestWebhookDeliveriesOverHTTP(t *testing.T) {
	e := setup(t)
	var fail atomic.Bool
	fail.Store(true)
	var hits atomic.Int32
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if fail.Load() {
			http.Error(w, "receiver is down", http.StatusServiceUnavailable)
		}
	}))
	defer hook.Close()
	e.do("POST", "/api/login", map[string]string{"username": "admin", "password": "admin123"}, 200)
	e.do("POST", "/api/apps", map[string]string{"id": "demo"}, 200)
	wh := e.do("POST", "/api/apps/demo/webhooks", map[string]string{"url": hook.URL}, 200)
	hookID := int64(wh["id"].(float64))
	e.do("PUT", ns+"/items/k", map[string]any{"value": "1"}, 200)
	e.do("POST", ns+"/publish", map[string]any{"title": "hello"}, 200)

	list := func(q string) []map[string]any {
		var out []map[string]any
		if err := json.Unmarshal(e.doRaw("GET", "/api/apps/demo/webhook-deliveries"+q, nil, "", 200), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	deadline := time.Now().Add(5 * time.Second)
	for hits.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	ds := list("?hook=" + itoa(hookID) + "&event=release.publish")
	if len(ds) != 1 {
		t.Fatalf("deliveries %v", ds)
	}
	d := ds[0]
	id := int64(d["id"].(float64))
	if d["status"] != "pending" || d["attempts"].(float64) != 1 || d["nextAt"] == nil || d["responseCode"].(float64) != 503 ||
		!strings.Contains(d["error"].(string), "receiver is down") || d["hookUrl"] != hook.URL {
		t.Fatalf("delivery waiting to retry %v", d)
	}
	if p := d["payload"].(map[string]any); p["title"] != "hello" {
		t.Fatalf("payload %v", p)
	}
	if len(list("?status=sent")) != 0 || len(list("?status=pending")) != 1 || len(list("?before="+itoa(id))) != 0 {
		t.Fatal("filters")
	}
	e.do("GET", "/api/apps/demo/webhook-deliveries?status=lost", nil, 400)
	e.do("POST", "/api/apps/demo/webhook-deliveries/"+itoa(id)+"/retry", nil, 409) // still retrying by itself
	e.do("POST", "/api/apps/demo/webhook-deliveries/999999/retry", nil, 404)

	// give up early (the real schedule waits minutes), then retry by hand
	if _, err := e.svc.DB.Exec(`UPDATE webhook_deliveries SET status = 'failed', next_at = 0 WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	fail.Store(false)
	e.do("POST", "/api/apps/demo/webhook-deliveries/"+itoa(id)+"/retry", nil, 200)
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && len(list("?status=sent")) == 0 {
		time.Sleep(20 * time.Millisecond)
	}
	sent := list("?status=sent")
	if len(sent) != 1 || sent[0]["responseCode"].(float64) != 200 || sent[0]["error"] != nil {
		t.Fatalf("after manual retry %v", sent)
	}
	e.do("POST", "/api/apps/demo/webhook-deliveries/"+itoa(id)+"/retry", nil, 409)

	// only owners
	e.do("POST", "/api/users", map[string]any{"username": "ed", "password": "secret123"}, 200)
	e.do("PUT", "/api/apps/demo/members/ed", map[string]string{"role": "editor"}, 200)
	ed := e.browser()
	ed.do("POST", "/api/login", map[string]string{"username": "ed", "password": "secret123"}, 200)
	ed.do("GET", "/api/apps/demo/webhook-deliveries", nil, 403)
	ed.do("POST", "/api/apps/demo/webhook-deliveries/"+itoa(id)+"/retry", nil, 403)
}

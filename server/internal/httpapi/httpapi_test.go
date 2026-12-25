package httpapi

import (
	"bufio"
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/Chenfyuan/dbollo/server/internal/testdb"

	"github.com/Chenfyuan/dbollo/server/internal/core"
	"github.com/Chenfyuan/dbollo/server/internal/secure"
)

type env struct {
	t   *testing.T
	srv *httptest.Server
	svc *core.Service
	h   *Server
	c   *http.Client
}

// setup starts a server whose new apps leave client auth off, since most
// tests here are about publishing and pushing and read configs without a
// token; clientauth_test.go covers the real default (enforce) with
// setupWith.
func setup(t *testing.T) *env {
	t.Helper()
	return setupWith(t, core.Options{ClientAuth: core.AuthPolicy{Default: core.AuthOff}})
}

func setupWith(t *testing.T, opt core.Options) *env {
	t.Helper()
	db, err := core.Open(testdb.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	key, _ := secure.LoadOrCreateKey(t.TempDir())
	ci, _ := secure.NewCipher(key)
	svc, err := core.NewWithOptions(db, ci, opt)
	if err != nil {
		t.Fatal(err)
	}
	ui := fstest.MapFS{"index.html": {Data: []byte("<html>console</html>")}}
	h := New(svc, ui)
	h.Heartbeat = 200 * time.Millisecond
	srv := httptest.NewServer(h)
	t.Cleanup(func() { srv.CloseClientConnections(); srv.Close(); svc.Close(context.Background()); db.Close() })
	jar, _ := cookiejar.New(nil)
	e := &env{t: t, srv: srv, svc: svc, h: h, c: &http.Client{Jar: jar, Timeout: 10 * time.Second}}
	return e
}

func (e *env) do(method, path string, body any, want int) map[string]any {
	e.t.Helper()
	raw := e.doRaw(method, path, body, "", want)
	var out map[string]any
	if len(raw) > 0 && raw[0] == '{' {
		json.Unmarshal(raw, &out)
	}
	return out
}

func (e *env) doRaw(method, path string, body any, bearer string, want int) []byte {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, e.srv.URL+path, rd)
	if body != nil {
		req.Header.Set("Content-Type", "application/json") // as the console does
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := e.c.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if want != 0 && resp.StatusCode != want {
		e.t.Fatalf("%s %s: want %d got %d: %s", method, path, want, resp.StatusCode, b)
	}
	return b
}

const ns = "/api/apps/demo/envs/DEV/clusters/default/namespaces/application"

func TestConsoleFlowOverHTTP(t *testing.T) {
	e := setup(t)
	e.do("GET", "/api/me", nil, 401)
	e.do("POST", "/api/login", map[string]string{"username": "admin", "password": "wrong"}, 401)
	me := e.do("POST", "/api/login", map[string]string{"username": "admin", "password": "admin123"}, 200)
	if me["user"] != "admin" {
		t.Fatalf("login: %v", me)
	}
	e.do("POST", "/api/apps", map[string]string{"id": "demo", "name": "演示"}, 200)
	e.do("POST", "/api/apps", map[string]string{"id": "demo"}, 409)
	// An empty namespace must serialise its lists as [] (the console reads .length on them).
	empty := string(e.doRaw("GET", ns, nil, "", 200))
	for _, f := range []string{`"issues":[]`, `"changes":[]`, `"items":[]`} {
		if !strings.Contains(empty, f) {
			t.Fatalf("empty namespace should contain %s: %s", f, empty)
		}
	}
	if d := strings.TrimSpace(string(e.doRaw("GET", ns+"/diff?from=0&to=0", nil, "", 200))); d != "[]" {
		t.Fatalf("empty diff = %s", d)
	}
	e.do("POST", "/api/apps", map[string]string{"id": "bad id!"}, 400)
	e.do("PUT", ns+"/items/server.port", map[string]any{"value": "8080", "comment": "端口"}, 200)
	e.do("PUT", ns+"/items/db.password", map[string]any{"value": "p@ss", "secret": true}, 200)
	e.do("PUT", ns+"/items/bad%20key", map[string]any{"value": "x"}, 400)
	st := e.do("GET", ns, nil, 200)
	if n := len(st["changes"].([]any)); n != 2 {
		t.Fatalf("changes %d", n)
	}
	pub := e.do("POST", ns+"/publish", map[string]any{"title": "init"}, 200)
	rel := pub["release"].(map[string]any)
	if rel["version"].(float64) != 1 {
		t.Fatalf("publish %v", pub)
	}
	e.do("POST", ns+"/publish", map[string]any{}, 409)
	rv := e.do("POST", ns+"/items/db.password/reveal", nil, 200)
	if rv["value"] != "p@ss" {
		t.Fatalf("reveal %v", rv)
	}
	// client API: anonymous sees redacted secret, ETag + 304
	resp, _ := http.Get(e.srv.URL + "/v1/configs/demo/DEV/default/application?instance=pod-1")
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || strings.Contains(string(b), "p@ss") || !strings.Contains(string(b), "8080") {
		t.Fatalf("client fetch %d %s", resp.StatusCode, b)
	}
	req, _ := http.NewRequest("GET", e.srv.URL+"/v1/configs/demo/DEV/default/application", nil)
	req.Header.Set("If-None-Match", resp.Header.Get("ETag"))
	r2, _ := http.DefaultClient.Do(req)
	r2.Body.Close()
	if r2.StatusCode != 304 {
		t.Fatalf("want 304, got %d", r2.StatusCode)
	}
	raw, _ := http.Get(e.srv.URL + "/v1/configs/demo/DEV/default/application/raw")
	rb, _ := io.ReadAll(raw.Body)
	raw.Body.Close()
	if !strings.Contains(string(rb), "server.port = 8080") {
		t.Fatalf("raw: %s", rb)
	}
	// token: client scope gets secrets, openapi scope can manage
	tok := e.do("POST", "/api/apps/demo/tokens", map[string]string{"name": "svc", "scope": "client"}, 200)["token"].(string)
	b = e.doRaw("GET", "/v1/configs/demo/DEV/default/application", nil, tok, 200)
	if !strings.Contains(string(b), "p@ss") {
		t.Fatalf("token should unlock secret: %s", b)
	}
	e.doRaw("GET", "/api/apps", nil, tok, 401)
	ot := e.do("POST", "/api/apps/demo/tokens", map[string]string{"name": "ci", "scope": "openapi:write", "env": "DEV"}, 200)["token"].(string)
	anon := &env{t: t, srv: e.srv, c: &http.Client{}}
	anon.doRaw("PUT", ns+"/items/from.ci", map[string]any{"value": "1"}, ot, 200)
	anon.doRaw("POST", ns+"/publish", map[string]any{"title": "ci"}, ot, 200)
	anon.doRaw("PUT", strings.Replace(ns, "DEV", "PRO", 1)+"/items/from.ci", map[string]any{"value": "1"}, ot, 403)
	// history, diff, rollback
	var hist []map[string]any
	json.Unmarshal(e.doRaw("GET", ns+"/releases", nil, "", 200), &hist)
	if len(hist) != 2 {
		t.Fatalf("history %d", len(hist))
	}
	first := int64(hist[1]["id"].(float64))
	var diff []map[string]any
	json.Unmarshal(e.doRaw("GET", ns+"/diff?from="+itoa(first)+"&to=draft", nil, "", 200), &diff)
	if len(diff) != 1 || diff[0]["key"] != "from.ci" {
		t.Fatalf("diff %v", diff)
	}
	rb2 := e.do("POST", ns+"/rollback", map[string]any{"releaseId": first}, 200)
	if rb2["kind"] != "rollback" {
		t.Fatalf("rollback %v", rb2)
	}
	// text mode, schema check, search, audit, metrics, health, SPA
	e.do("PUT", ns+"/text", map[string]string{"text": "a=1\nb=2\n"}, 200)
	chk := e.do("POST", "/api/schema/check", map[string]string{"format": "json", "schema": `{"type":"object","required":["x"]}`, "content": `{}`}, 200)
	if len(chk["issues"].([]any)) != 1 {
		t.Fatalf("schema check %v", chk)
	}
	var hits []map[string]any
	json.Unmarshal(e.doRaw("GET", "/api/search?q=8080", nil, "", 200), &hits)
	var audit []map[string]any
	json.Unmarshal(e.doRaw("GET", "/api/audit?app=demo", nil, "", 200), &audit)
	if len(audit) < 6 {
		t.Fatalf("audit %d", len(audit))
	}
	m := string(e.doRaw("GET", "/metrics", nil, "", 200))
	if !strings.Contains(m, "dbollo_releases_total 3") || !strings.Contains(m, "go_goroutines ") || !strings.Contains(m, "go_gc_pause_max_recent_seconds ") {
		t.Fatalf("metrics: %s", m)
	}
	e.do("GET", "/healthz", nil, 200)
	if !strings.Contains(string(e.doRaw("GET", "/apps/demo", nil, "", 200)), "console") {
		t.Fatal("SPA fallback broken")
	}
	e.do("GET", "/api/nope", nil, 404)
	e.do("POST", "/api/logout", nil, 200)
	e.do("GET", "/api/me", nil, 401)
}

func itoa(i int64) string { b, _ := json.Marshal(i); return string(b) }

func TestPushSSEAndLongPoll(t *testing.T) {
	e := setup(t)
	e.do("POST", "/api/login", map[string]string{"username": "admin", "password": "admin123"}, 200)
	e.do("POST", "/api/apps", map[string]string{"id": "demo"}, 200)
	e.do("PUT", ns+"/items/k", map[string]any{"value": "1"}, 200)
	e.do("POST", ns+"/publish", nil, 200)

	resp, err := http.Get(e.srv.URL + "/v1/watch?app=demo&env=DEV&ns=application:0&instance=w1")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	events := make(chan string, 10)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			if l := sc.Text(); strings.HasPrefix(l, "data: ") {
				events <- l[6:]
			}
		}
	}()
	select {
	case ev := <-events:
		if !strings.Contains(ev, `"version":1`) {
			t.Fatalf("initial event %s", ev)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no initial SSE event")
	}
	// long poll waiting concurrently
	var lpStatus int
	var lpBody []byte
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		st := e.svc
		_ = st
		var hist []map[string]any
		json.Unmarshal(e.doRaw("GET", ns+"/releases", nil, "", 200), &hist)
		id := int64(hist[0]["id"].(float64))
		r, err := http.Get(e.srv.URL + "/v1/notifications?app=demo&env=DEV&ns=application:" + itoa(id) + "&timeout=10")
		if err != nil {
			return
		}
		lpStatus = r.StatusCode
		lpBody, _ = io.ReadAll(r.Body)
		r.Body.Close()
	}()
	time.Sleep(300 * time.Millisecond)
	e.do("PUT", ns+"/items/k", map[string]any{"value": "2"}, 200)
	start := time.Now()
	e.do("POST", ns+"/publish", nil, 200)
	select {
	case ev := <-events:
		if !strings.Contains(ev, `"version":2`) {
			t.Fatalf("change event %s", ev)
		}
		t.Logf("SSE push latency: %v", time.Since(start))
		if time.Since(start) > time.Second {
			t.Fatalf("push too slow: %v", time.Since(start))
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no change pushed")
	}
	wg.Wait()
	if lpStatus != 200 || !strings.Contains(string(lpBody), `"version":2`) {
		t.Fatalf("long poll %d %s", lpStatus, lpBody)
	}
	// long poll timeout -> 304
	var hist []map[string]any
	json.Unmarshal(e.doRaw("GET", ns+"/releases", nil, "", 200), &hist)
	r, _ := http.Get(e.srv.URL + "/v1/notifications?app=demo&env=DEV&ns=application:" + itoa(int64(hist[0]["id"].(float64))) + "&timeout=1")
	r.Body.Close()
	if r.StatusCode != 304 {
		t.Fatalf("want 304 on idle long poll, got %d", r.StatusCode)
	}
	var ins []map[string]any
	json.Unmarshal(e.doRaw("GET", ns+"/instances", nil, "", 200), &ins)
	found := false
	for _, i := range ins {
		if i["id"] == "w1" && i["watching"] == true && i["version"].(float64) == 2 {
			found = true
		}
	}
	if !found {
		t.Fatalf("watching instance not listed: %v", ins)
	}
}

func TestWebhookSigned(t *testing.T) {
	e := setup(t)
	got := make(chan *http.Request, 1)
	bodies := make(chan []byte, 1)
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got <- r
		bodies <- b
	}))
	defer hook.Close()
	e.do("POST", "/api/login", map[string]string{"username": "admin", "password": "admin123"}, 200)
	e.do("POST", "/api/apps", map[string]string{"id": "demo"}, 200)
	wh := e.do("POST", "/api/apps/demo/webhooks", map[string]string{"url": hook.URL}, 200)
	secret := wh["secret"].(string)
	e.do("PUT", ns+"/items/k", map[string]any{"value": "1"}, 200)
	e.do("POST", ns+"/publish", map[string]any{"title": "hello"}, 200)
	select {
	case r := <-got:
		b := <-bodies
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write(b)
		want := "sha256=" + hex.EncodeToString(mac.Sum(nil))
		if r.Header.Get("X-Dbollo-Signature") != want {
			t.Fatalf("bad signature %s vs %s", r.Header.Get("X-Dbollo-Signature"), want)
		}
		if !strings.Contains(string(b), `"title":"hello"`) {
			t.Fatalf("payload %s", b)
		}
		if r.Header.Get("X-Dbollo-Delivery") == "" || r.Header.Get("X-Dbollo-Event") != "release.publish" {
			t.Fatalf("delivery headers %v", r.Header)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("webhook not delivered")
	}
}

// Fetch responses are reused per release: a publish or rollback must turn
// an old ETag into a full 200 with the new content, on both endpoints.
func TestFetchFollowsPublishAndRollback(t *testing.T) {
	e := setup(t)
	e.do("POST", "/api/login", map[string]string{"username": "admin", "password": "admin123"}, 200)
	e.do("POST", "/api/apps", map[string]string{"id": "demo"}, 200)
	get := func(path, etag string) (*http.Response, string) {
		t.Helper()
		req, _ := http.NewRequest("GET", e.srv.URL+path, nil)
		if etag != "" {
			req.Header.Set("If-None-Match", etag)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return resp, string(b)
	}
	const cfg = "/v1/configs/demo/DEV/default/application"
	var etags []string
	var rels []int64
	for _, v := range []string{"one", "two"} {
		e.do("PUT", ns+"/items/k", map[string]any{"value": v}, 200)
		rel := e.do("POST", ns+"/publish", nil, 200)["release"].(map[string]any)
		rels = append(rels, int64(rel["id"].(float64)))
		resp, body := get(cfg, "")
		if resp.StatusCode != 200 || !strings.Contains(body, `"k":"`+v+`"`) || resp.Header.Get("Content-Type") != "application/json; charset=utf-8" {
			t.Fatalf("fetch after publish %q: %d %s %s", v, resp.StatusCode, resp.Header.Get("Content-Type"), body)
		}
		if resp.Header.Get("X-Dbollo-Release") != strconv.FormatInt(rels[len(rels)-1], 10) {
			t.Fatalf("release header %s", resp.Header.Get("X-Dbollo-Release"))
		}
		if r, _ := get(cfg, resp.Header.Get("ETag")); r.StatusCode != 304 {
			t.Fatalf("same release should be 304, got %d", r.StatusCode)
		}
		if _, raw := get(cfg+"/raw", ""); raw != "k = "+v+"\n" {
			t.Fatalf("raw after publish %q: %q", v, raw)
		}
		etags = append(etags, resp.Header.Get("ETag"))
	}
	if r, body := get(cfg, etags[0]); r.StatusCode != 200 || !strings.Contains(body, `"k":"two"`) {
		t.Fatalf("old ETag after publish: %d %s", r.StatusCode, body)
	}
	e.do("POST", ns+"/rollback", map[string]any{"releaseId": rels[0]}, 200)
	if r, body := get(cfg, etags[1]); r.StatusCode != 200 || !strings.Contains(body, `"k":"one"`) {
		t.Fatalf("ETag after rollback: %d %s", r.StatusCode, body)
	}
}

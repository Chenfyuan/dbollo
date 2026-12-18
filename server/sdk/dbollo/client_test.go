package dbollo_test

import (
	"context"
	"testing"
	"time"

	"github.com/Chenfyuan/dbollo/server/internal/testdb"

	"github.com/Chenfyuan/dbollo/server/internal/core"
	"github.com/Chenfyuan/dbollo/server/internal/httpapi"
	"github.com/Chenfyuan/dbollo/server/internal/secure"
	"github.com/Chenfyuan/dbollo/server/sdk/dbollo"

	"net/http/httptest"
)

func str(s string) *string { return &s }

func TestSDKLiveUpdatesAndCache(t *testing.T) {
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
	t.Cleanup(func() { svc.Close(context.Background()); db.Close() })
	admin, _ := svc.Login("admin", "admin123")
	if _, err := svc.CreateApp(admin, core.App{ID: "shop"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.CreateNamespace(admin, core.Namespace{App: "shop", Name: "rules", Format: "yaml"}); err != nil {
		t.Fatal(err)
	}
	sc := core.Scope{App: "shop", Env: "DEV", Cluster: "default", NS: "application"}
	yc := core.Scope{App: "shop", Env: "DEV", Cluster: "default", NS: "rules"}
	svc.SetItem(admin, sc, core.ItemInput{Key: "greeting", Value: str("hello")})
	svc.SetItem(admin, sc, core.ItemInput{Key: "api.key", Value: str("k-123"), Secret: true})
	svc.Publish(admin, sc, core.PublishInput{})
	svc.SetItem(admin, yc, core.ItemInput{Value: str("limits:\n  qps: 100\n")})
	svc.Publish(admin, yc, core.PublishInput{})
	tok, _ := svc.CreateToken(admin, "shop", "sdk", core.ScopeClient, "")

	h := httpapi.New(svc, nil)
	h.Heartbeat = 200 * time.Millisecond
	srv := httptest.NewServer(h)
	defer srv.Close()

	cache := t.TempDir()
	c, err := dbollo.New(dbollo.Options{Server: srv.URL, App: "shop", Env: "DEV", Namespaces: []string{"application", "rules"},
		Token: tok.Secret, CacheDir: cache, Labels: []string{"canary"}, InstanceID: "sdk-1"})
	if err != nil {
		t.Fatal(err)
	}
	if c.Get("application", "greeting") != "hello" || c.Get("application", "api.key") != "k-123" {
		t.Fatalf("initial values wrong")
	}
	if c.Content("rules") != "limits:\n  qps: 100\n" {
		t.Fatalf("yaml content %q", c.Content("rules"))
	}
	events := make(chan dbollo.ChangeEvent, 4)
	c.OnChange(func(e dbollo.ChangeEvent) { events <- e })
	deadline := time.Now().Add(3 * time.Second)
	for !c.Connected() && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if !c.Connected() {
		t.Fatal("SDK did not connect")
	}
	// gray release by label reaches this instance only
	svc.SetItem(admin, sc, core.ItemInput{Key: "greeting", Value: str("hi")})
	start := time.Now()
	if _, err := svc.Publish(admin, sc, core.PublishInput{Gray: &core.GrayRules{Labels: []string{"canary"}}}); err != nil {
		t.Fatal(err)
	}
	select {
	case e := <-events:
		if e.Namespace != "application" || len(e.Changes) != 1 || e.Changes[0].NewValue != "hi" {
			t.Fatalf("event %+v", e)
		}
		t.Logf("publish to SDK callback: %v", time.Since(start))
	case <-time.After(3 * time.Second):
		t.Fatal("no change event")
	}
	if c.Get("application", "greeting") != "hi" {
		t.Fatal("value not updated")
	}
	c.Close()

	// server gone: a new client starts from the local cache
	srv.Close()
	c2, err := dbollo.New(dbollo.Options{Server: srv.URL, App: "shop", Env: "DEV", Namespaces: []string{"application"}, CacheDir: cache})
	if err != nil {
		t.Fatalf("cache fallback failed: %v", err)
	}
	defer c2.Close()
	if c2.Get("application", "greeting") != "hi" {
		t.Fatal("cache has stale value")
	}
}

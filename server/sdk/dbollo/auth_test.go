package dbollo_test

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Chenfyuan/dbollo/server/internal/core"
	"github.com/Chenfyuan/dbollo/server/internal/httpapi"
	"github.com/Chenfyuan/dbollo/server/internal/secure"
	"github.com/Chenfyuan/dbollo/server/internal/testdb"
	"github.com/Chenfyuan/dbollo/server/sdk/dbollo"
)

// logs collects what a Client logs.
type logs struct {
	mu    sync.Mutex
	lines []string
}

func (l *logs) logf(f string, a ...any) {
	l.mu.Lock()
	l.lines = append(l.lines, fmt.Sprintf(f, a...))
	l.mu.Unlock()
}

func (l *logs) count(sub string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, s := range l.lines {
		if strings.Contains(s, sub) {
			n++
		}
	}
	return n
}

func TestSDKClientAuth(t *testing.T) {
	db, err := core.Open(testdb.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	key, _ := secure.LoadOrCreateKey(t.TempDir())
	ci, _ := secure.NewCipher(key)
	svc, err := core.New(db, ci) // new apps enforce client auth
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Close(context.Background()); db.Close() })
	admin, _ := svc.Login("admin", "admin123")
	if _, err := svc.CreateApp(admin, core.App{ID: "shop"}); err != nil {
		t.Fatal(err)
	}
	sc := core.Scope{App: "shop", Env: "DEV", Cluster: "default", NS: "application"}
	svc.SetItem(admin, sc, core.ItemInput{Key: "greeting", Value: str("hello")})
	svc.Publish(admin, sc, core.PublishInput{})
	h := httpapi.New(svc, nil)
	h.Heartbeat = 100 * time.Millisecond
	srv := httptest.NewServer(h)
	defer srv.Close()
	opt := func(token string, l *logs) dbollo.Options {
		return dbollo.Options{Server: srv.URL, App: "shop", Env: "DEV", Token: token, Logf: l.logf, InstanceID: "sdk-auth"}
	}

	// enforce, no token, no cache: New fails with ErrUnauthorized and the server's hint
	_, err = dbollo.New(opt("", &logs{}))
	if !errors.Is(err, dbollo.ErrUnauthorized) || !strings.Contains(err.Error(), "访问令牌") {
		t.Fatalf("no token: %v", err)
	}
	// enforce, with a token: works
	tok, _ := svc.CreateToken(admin, "shop", "sdk", core.ScopeClient, "")
	c, err := dbollo.New(opt(tok.Secret, &logs{}))
	if err != nil || c.Get("application", "greeting") != "hello" {
		t.Fatalf("with token: %v", err)
	}
	c.Close()

	// warn: tokenless client works and logs the warning once, however many requests
	if err := svc.UpdateApp(admin, core.App{ID: "shop", Name: "shop", ClientAuthMode: core.AuthWarn}); err != nil {
		t.Fatal(err)
	}
	l := &logs{}
	c, err = dbollo.New(opt("", l))
	if err != nil || c.Get("application", "greeting") != "hello" {
		t.Fatalf("warn mode: %v", err)
	}
	defer c.Close()
	deadline := time.Now().Add(3 * time.Second)
	for !c.Connected() && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(300 * time.Millisecond) // a few heartbeats
	if n := l.count("without a valid token"); n != 1 {
		t.Fatalf("warning logged %d times: %v", n, l.lines)
	}
}

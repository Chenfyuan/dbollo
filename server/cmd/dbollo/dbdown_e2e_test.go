package main

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Chenfyuan/dbollo/server/internal/testdb"
)

// TestDatabaseOutage cuts the network between real replicas and their
// MySQL or PostgreSQL database for longer than the Kubernetes probes
// tolerate, and checks what the probes see: /livez and /readyz stay 200 and
// clients keep getting the configuration; a replica started during the
// outage waits (alive, not ready) instead of exiting, and becomes ready once
// the database is back; publishing works again afterwards.
func TestDatabaseOutage(t *testing.T) {
	if testdb.Kind() == "sqlite" {
		t.Skip("set DBOLLO_TEST_DB to a MySQL or PostgreSQL server")
	}
	bin := filepath.Join(t.TempDir(), "dbollo")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	dsn := testdb.DSN(t)
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	px := newCutProxy(t, u.Host)
	u.Host = px.addr
	t.Setenv("DBOLLO_CLIENT_AUTH_DEFAULT", "off")
	c := startCluster(t, bin, u.String(), 2)

	api := newAPI(t, c.urls[0])
	api.do("POST", "/api/login", map[string]string{"username": "admin", "password": "admin123"}, nil)
	api.do("POST", "/api/apps", map[string]string{"id": "shop", "name": "Shop"}, nil)
	base := "/api/apps/shop/envs/DEV/clusters/default/namespaces/application"
	api.do("PUT", base+"/items/greeting", map[string]string{"value": "v1"}, nil)
	api.do("POST", base+"/publish", map[string]string{}, nil)
	cfg := "/v1/configs/shop/DEV/default/application"
	for _, r := range c.urls {
		waitFor(t, 5*time.Second, r+" serves v1", func() bool { return strings.Contains(get(t, r+cfg).body, "v1") })
	}

	px.cut()
	t.Log("database cut")
	newPort := freePort(t)
	late := startProc(t, bin, u.String(), newPort, "node-late")
	lateURL := fmt.Sprintf("http://127.0.0.1:%d", newPort)
	waitFor(t, 10*time.Second, "late replica listening", func() bool { return get(t, lateURL+"/livez").code == 200 })
	cutAt := time.Now()
	for time.Since(cutAt) < 20*time.Second { // past readiness (5s x 3) and a good part of liveness
		for _, r := range c.urls {
			if g := get(t, r+"/livez"); g.code != 200 {
				t.Fatalf("%s /livez %d during the outage", r, g.code)
			}
			g := get(t, r+"/readyz")
			if g.code != 200 || time.Since(cutAt) > 3*time.Second && !strings.Contains(g.body, `"db":"down"`) {
				t.Fatalf("%s /readyz during the outage: %d %s", r, g.code, g.body)
			}
			if strings.Contains(g.body, "dbollo_t_") || strings.Contains(g.body, "127.0.0.1") {
				t.Fatalf("/readyz leaks database details: %s", g.body)
			}
			if g := get(t, r+cfg); g.code != 200 || !strings.Contains(g.body, "v1") {
				t.Fatalf("%s config during the outage: %d %s", r, g.code, g.body)
			}
		}
		if late.ProcessState != nil {
			t.Fatal("replica started during the outage exited")
		}
		if g := get(t, lateURL+"/livez"); g.code != 200 {
			t.Fatalf("late replica /livez %d", g.code)
		}
		if g := get(t, lateURL+"/readyz"); g.code != 503 {
			t.Fatalf("late replica ready without a database: %d %s", g.code, g.body)
		}
		time.Sleep(time.Second)
	}

	px.restore()
	t.Log("database back")
	waitFor(t, 60*time.Second, "late replica ready", func() bool { return get(t, lateURL+"/readyz").code == 200 })
	api.do("PUT", base+"/items/greeting", map[string]string{"value": "v2"}, nil)
	api.do("POST", base+"/publish", map[string]string{}, nil)
	for _, r := range append(c.urls, lateURL) {
		waitFor(t, 10*time.Second, r+" serves v2", func() bool { return strings.Contains(get(t, r+cfg).body, "v2") })
	}
}

type got struct {
	code int
	body string
}

func get(t *testing.T, u string) got {
	cl := http.Client{Timeout: 3 * time.Second}
	r, err := cl.Get(u)
	if err != nil {
		return got{code: -1, body: err.Error()}
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(r.Body)
	return got{r.StatusCode, string(b)}
}

func startProc(t *testing.T, bin, dsn string, port int, node string) *exec.Cmd {
	cmd := exec.Command(bin, "-addr", fmt.Sprintf("127.0.0.1:%d", port))
	cmd.Env = append(os.Environ(), "DBOLLO_DB="+dsn, "DBOLLO_MASTER_KEY="+strings.Repeat("ab", 32),
		"DBOLLO_NODE_ID="+node, "DBOLLO_EVENT_POLL=50ms")
	logf, _ := os.Create(filepath.Join(t.TempDir(), "node.log"))
	cmd.Stdout, cmd.Stderr = logf, logf
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { _ = cmd.Wait() }()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		if t.Failed() {
			b, _ := os.ReadFile(logf.Name())
			t.Logf("%s log:\n%s", node, b)
		}
	})
	return cmd
}

// cutProxy forwards TCP to the database; cut drops every connection and
// refuses new ones (like a network partition) until restore.
type cutProxy struct {
	addr   string
	target string
	mu     sync.Mutex
	down   bool
	conns  map[net.Conn]bool
}

func newCutProxy(t *testing.T, target string) *cutProxy {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &cutProxy{addr: ln.Addr().String(), target: target, conns: map[net.Conn]bool{}}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			p.mu.Lock()
			if p.down {
				p.mu.Unlock()
				c.Close()
				continue
			}
			p.mu.Unlock()
			go p.pipe(c)
		}
	}()
	return p
}

func (p *cutProxy) pipe(c net.Conn) {
	s, err := net.Dial("tcp", p.target)
	if err != nil {
		c.Close()
		return
	}
	p.mu.Lock()
	p.conns[c], p.conns[s] = true, true
	p.mu.Unlock()
	go func() { _, _ = io.Copy(s, c); s.Close() }()
	_, _ = io.Copy(c, s)
	c.Close()
}

func (p *cutProxy) cut() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.down = true
	for c := range p.conns {
		c.Close()
	}
	p.conns = map[net.Conn]bool{}
}

func (p *cutProxy) restore() {
	p.mu.Lock()
	p.down = false
	p.mu.Unlock()
}

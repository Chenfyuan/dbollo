package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/Chenfyuan/dbollo/server/internal/testdb"
	"github.com/Chenfyuan/dbollo/server/sdk/dbollo"
)

// TestClusterFailover runs three real dbollo processes on one MySQL or
// PostgreSQL database behind a small round-robin load balancer, connects
// the Go SDK through it, kills (SIGKILL) the replica the SDK streams from
// and checks the SDK still receives the next release.
func TestClusterFailover(t *testing.T) {
	if testdb.Kind() == "sqlite" {
		t.Skip("set DBOLLO_TEST_DB to a MySQL or PostgreSQL server")
	}
	bin := filepath.Join(t.TempDir(), "dbollo")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	dsn := testdb.DSN(t)
	c := startCluster(t, bin, dsn, 3)
	lb := newBalancer(c.urls)
	front := httptest.NewServer(lb)
	defer front.Close()

	// set up through the balancer: requests land on different replicas,
	// so this also checks that a login made on one works on the others
	api := newAPI(t, front.URL)
	api.do("POST", "/api/login", map[string]string{"username": "admin", "password": "admin123"}, nil)
	api.do("POST", "/api/apps", map[string]string{"id": "shop", "name": "Shop"}, nil)
	base := "/api/apps/shop/envs/DEV/clusters/default/namespaces/application"
	api.do("PUT", base+"/items/greeting", map[string]string{"value": "v1"}, nil)
	api.do("POST", base+"/publish", map[string]string{}, nil)
	var tok struct{ Token string }
	api.do("POST", "/api/apps/shop/tokens", map[string]string{"name": "sdk", "scope": "client"}, &tok)

	cl, err := dbollo.New(dbollo.Options{Server: front.URL, App: "shop", Env: "DEV", Namespaces: []string{"application"},
		Token: tok.Token, CacheDir: t.TempDir(), InstanceID: "e2e-1", Logf: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()
	if cl.Get("application", "greeting") != "v1" {
		t.Fatalf("initial value %q", cl.Get("application", "greeting"))
	}
	changes := make(chan string, 8)
	cl.OnChange(func(e dbollo.ChangeEvent) {
		for _, ch := range e.Changes {
			changes <- ch.NewValue
		}
	})
	waitFor(t, 5*time.Second, "SDK connected", cl.Connected)

	expect := func(v string, within time.Duration) time.Duration {
		t.Helper()
		start := time.Now()
		for {
			select {
			case got := <-changes:
				if got == v {
					return time.Since(start)
				}
			case <-time.After(within - time.Since(start)):
				t.Fatalf("SDK did not get %q within %s", v, within)
			}
		}
	}

	// publish on every replica in turn; the SDK streams from one of them
	for i, u := range c.urls {
		direct := newAPI(t, u)
		direct.do("POST", "/api/login", map[string]string{"username": "admin", "password": "admin123"}, nil)
		v := fmt.Sprintf("via-node-%d", i+1)
		direct.do("PUT", base+"/items/greeting", map[string]string{"value": v}, nil)
		start := time.Now()
		direct.do("POST", base+"/publish", map[string]string{}, nil)
		expect(v, 3*time.Second)
		t.Logf("release on node %d reached the SDK in %s", i+1, time.Since(start))
	}

	// kill the replica the SDK is streaming from
	victim := lb.streamingTo()
	if victim < 0 {
		t.Fatal("balancer saw no watch stream")
	}
	t.Logf("killing node %d (pid %d)", victim+1, c.procs[victim].Process.Pid)
	_ = c.procs[victim].Process.Signal(syscall.SIGKILL)
	_ = c.procs[victim].Wait()
	lb.markDown(victim)
	killed := time.Now()

	// publish through a survivor straight away; the SDK must catch up
	// once it has reconnected to another replica
	survivor := (victim + 1) % len(c.urls)
	direct := newAPI(t, c.urls[survivor])
	direct.do("POST", "/api/login", map[string]string{"username": "admin", "password": "admin123"}, nil)
	direct.do("PUT", base+"/items/greeting", map[string]string{"value": "after-failover"}, nil)
	direct.do("POST", base+"/publish", map[string]string{}, nil)
	expect("after-failover", 10*time.Second)
	t.Logf("after SIGKILL, SDK had the new release %s later", time.Since(killed))
	waitFor(t, 5*time.Second, "SDK reconnected", cl.Connected)

	// and keeps receiving releases afterwards
	direct.do("PUT", base+"/items/greeting", map[string]string{"value": "steady"}, nil)
	start := time.Now()
	direct.do("POST", base+"/publish", map[string]string{}, nil)
	expect("steady", 3*time.Second)
	t.Logf("next release reached the SDK in %s", time.Since(start))

	// the console shows the dead replica as gone and someone is leader
	waitFor(t, 20*time.Second, "dead node marked down and a live leader", func() bool {
		var ci struct {
			Nodes []struct {
				ID     string
				Alive  bool
				Leader bool
			}
		}
		direct.do("GET", "/api/cluster", nil, &ci)
		alive, leader := 0, false
		for _, n := range ci.Nodes {
			if n.Alive {
				alive++
				leader = leader || n.Leader
			}
		}
		return alive == 2 && leader
	})
}

type procs struct {
	urls  []string
	procs []*exec.Cmd
}

func freePort(t *testing.T) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func startCluster(t *testing.T, bin, dsn string, n int) *procs {
	c := &procs{}
	for i := 0; i < n; i++ {
		port := freePort(t)
		cmd := exec.Command(bin, "-addr", fmt.Sprintf("127.0.0.1:%d", port))
		cmd.Env = append(os.Environ(),
			"DBOLLO_DB="+dsn,
			"DBOLLO_MASTER_KEY="+strings.Repeat("ab", 32),
			fmt.Sprintf("DBOLLO_NODE_ID=node-%d", i+1),
			"DBOLLO_EVENT_POLL=50ms",
		)
		logf, _ := os.Create(filepath.Join(t.TempDir(), "node.log"))
		cmd.Stdout, cmd.Stderr = logf, logf
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			if t.Failed() {
				b, _ := os.ReadFile(logf.Name())
				t.Logf("node %d log:\n%s", i+1, b)
			}
		})
		u := fmt.Sprintf("http://127.0.0.1:%d", port)
		c.urls = append(c.urls, u)
		c.procs = append(c.procs, cmd)
	}
	for _, u := range c.urls {
		waitFor(t, 60*time.Second, u+" healthy", func() bool {
			r, err := http.Get(u + "/healthz")
			if err != nil {
				return false
			}
			r.Body.Close()
			return r.StatusCode == 200
		})
	}
	return c
}

func waitFor(t *testing.T, within time.Duration, what string, ok func() bool) {
	t.Helper()
	end := time.Now().Add(within)
	for time.Now().Before(end) {
		if ok() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// balancer is a minimal round-robin reverse proxy that skips replicas it
// has marked down or that refuse connections, like a cloud load balancer
// with health checks.
type balancer struct {
	backends []*url.URL
	down     []atomic.Bool
	next     atomic.Int64
	proxies  []*httputil.ReverseProxy
	mu       sync.Mutex
	stream   int
}

func newBalancer(urls []string) *balancer {
	b := &balancer{down: make([]atomic.Bool, len(urls)), stream: -1}
	for i, u := range urls {
		pu, _ := url.Parse(u)
		b.backends = append(b.backends, pu)
		p := httputil.NewSingleHostReverseProxy(pu)
		p.FlushInterval = -1
		i := i
		p.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
			if r.Context().Err() == nil {
				b.down[i].Store(true)
			}
			w.WriteHeader(http.StatusBadGateway)
		}
		b.proxies = append(b.proxies, p)
	}
	return b
}

func (b *balancer) markDown(i int) { b.down[i].Store(true) }

func (b *balancer) streamingTo() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.stream
}

func (b *balancer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	for range b.backends {
		i := int(b.next.Add(1)) % len(b.backends)
		if b.down[i].Load() {
			continue
		}
		if r.URL.Path == "/v1/watch" {
			b.mu.Lock()
			b.stream = i
			b.mu.Unlock()
		}
		b.proxies[i].ServeHTTP(w, r)
		return
	}
	http.Error(w, "no backend", http.StatusServiceUnavailable)
}

type api struct {
	t    *testing.T
	base string
	c    *http.Client
}

func newAPI(t *testing.T, base string) *api {
	jar, _ := cookiejar.New(nil)
	return &api{t: t, base: base, c: &http.Client{Jar: jar, Timeout: 10 * time.Second}}
}

func (a *api) do(method, path string, in, out any) {
	a.t.Helper()
	var body bytes.Buffer
	if in != nil {
		_ = json.NewEncoder(&body).Encode(in)
	}
	req, _ := http.NewRequest(method, a.base+path, &body)
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.c.Do(req)
	if err != nil {
		a.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		var e map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&e)
		a.t.Fatalf("%s %s: HTTP %d %v", method, path, resp.StatusCode, e)
	}
	if out != nil {
		_ = json.NewDecoder(resp.Body).Decode(out)
	}
}

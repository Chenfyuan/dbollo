package httpapi

import (
	"bufio"
	"context"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Chenfyuan/dbollo/server/internal/core"
	"github.com/Chenfyuan/dbollo/server/internal/secure"
	"github.com/Chenfyuan/dbollo/server/internal/testdb"
)

// TestLoad is a small local benchmark, skipped unless DBOLLO_LOAD=1:
//
//	DBOLLO_LOAD=1 go test -run TestLoad -v ./internal/httpapi/
//
// It measures (1) how long one publish takes to reach N concurrent SSE
// watchers and (2) config fetch throughput with and without ETag.
func TestLoad(t *testing.T) {
	if os.Getenv("DBOLLO_LOAD") != "1" {
		t.Skip("set DBOLLO_LOAD=1 to run the load test")
	}
	watchers := 2000
	if v, _ := strconv.Atoi(os.Getenv("DBOLLO_WATCHERS")); v > 0 {
		watchers = v
	}
	e := setup(t)
	e.do("POST", "/api/login", map[string]string{"username": "admin", "password": "admin123"}, 200)
	e.do("POST", "/api/apps", map[string]string{"id": "demo"}, 200)
	e.do("PUT", ns+"/items/k", map[string]any{"value": "0"}, 200)
	e.do("POST", ns+"/publish", nil, 200)
	t.Logf("database: %s", testdb.Kind())
	cl := loadClient(watchers)
	fanOut(t, e, cl, []string{e.srv.URL}, watchers)
	pullThroughput(t, cl, []string{e.srv.URL})
}

func loadClient(watchers int) *http.Client {
	tr := &http.Transport{MaxIdleConns: watchers + 100, MaxIdleConnsPerHost: watchers + 100, MaxConnsPerHost: 0}
	return &http.Client{Transport: tr}
}

// fanOut opens watchers SSE streams spread over the given replicas,
// publishes once through e and reports how long each watcher took to hear.
func fanOut(t *testing.T, e *env, cl *http.Client, urls []string, watchers int) {
	var ready sync.WaitGroup
	ready.Add(watchers)
	got := make(chan time.Time, watchers)
	for i := 0; i < watchers; i++ {
		go func(i int) {
			resp, err := cl.Get(fmt.Sprintf("%s/v1/watch?app=demo&env=DEV&ns=application:0&instance=w%d", urls[i%len(urls)], i))
			if err != nil {
				ready.Done()
				return
			}
			defer resp.Body.Close()
			sc := bufio.NewScanner(resp.Body)
			n := 0
			for sc.Scan() {
				if strings.HasPrefix(sc.Text(), "data: ") {
					n++
					if n == 1 {
						ready.Done() // initial snapshot
					} else {
						got <- time.Now()
						return
					}
				}
			}
		}(i)
	}
	ready.Wait()
	time.Sleep(300 * time.Millisecond)
	e.do("PUT", ns+"/items/k", map[string]any{"value": "1"}, 200)
	start := time.Now()
	e.do("POST", ns+"/publish", nil, 200)
	var lat []time.Duration
	timeout := time.After(15 * time.Second)
	for len(lat) < watchers {
		select {
		case ts := <-got:
			lat = append(lat, ts.Sub(start))
		case <-timeout:
			t.Fatalf("only %d/%d watchers got the change", len(lat), watchers)
		}
	}
	sort.Slice(lat, func(i, j int) bool { return lat[i] < lat[j] })
	pct := func(p float64) time.Duration { return lat[int(float64(len(lat)-1)*p)] }
	t.Logf("push fan-out: %d watchers on %d replica(s), p50=%v p99=%v max=%v (publish call included)", watchers, len(urls), pct(.5).Round(time.Microsecond*100), pct(.99).Round(time.Microsecond*100), lat[len(lat)-1].Round(time.Microsecond*100))

}

// pullThroughput hammers the config endpoint, round robin over replicas.
func pullThroughput(t *testing.T, cl *http.Client, urls []string) {
	for _, etag := range []bool{false, true} {
		var n atomic.Int64
		var wg sync.WaitGroup
		stop := time.Now().Add(3 * time.Second)
		var tag string
		if etag {
			r, _ := http.Get(urls[0] + "/v1/configs/demo/DEV/default/application")
			tag = r.Header.Get("ETag")
			r.Body.Close()
		}
		for g := 0; g < 32; g++ {
			wg.Add(1)
			base := urls[g%len(urls)]
			go func() {
				defer wg.Done()
				for time.Now().Before(stop) {
					req, _ := http.NewRequest("GET", base+"/v1/configs/demo/DEV/default/application", nil)
					if tag != "" {
						req.Header.Set("If-None-Match", tag)
					}
					r, err := cl.Do(req)
					if err != nil {
						continue
					}
					r.Body.Close()
					n.Add(1)
				}
			}()
		}
		wg.Wait()
		t.Logf("config fetch (etag=%v): %.0f req/s with 32 concurrent clients", etag, float64(n.Load())/3)
	}
}

// TestLoadCluster is TestLoad over three replicas sharing one MySQL or
// PostgreSQL database (DBOLLO_TEST_DB). Watchers are spread evenly over
// the replicas and the release is published on the first one, so two
// thirds of them hear about it through the cross-replica event table.
//
//	DBOLLO_LOAD=1 DBOLLO_TEST_DB=postgres://... go test -run TestLoadCluster -v ./internal/httpapi/
func TestLoadCluster(t *testing.T) {
	if os.Getenv("DBOLLO_LOAD") != "1" {
		t.Skip("set DBOLLO_LOAD=1 to run the load test")
	}
	if testdb.Kind() == "sqlite" {
		t.Skip("set DBOLLO_TEST_DB to a MySQL or PostgreSQL server")
	}
	watchers := 2000
	if v, _ := strconv.Atoi(os.Getenv("DBOLLO_WATCHERS")); v > 0 {
		watchers = v
	}
	dsn := testdb.DSN(t)
	key := make([]byte, 32)
	ci, _ := secure.NewCipher(key)
	var urls []string
	var first *env
	for i := 0; i < 3; i++ {
		db, err := core.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		svc, err := core.NewWithOptions(db, ci, core.Options{NodeID: fmt.Sprintf("node-%d", i+1)})
		if err != nil {
			t.Fatal(err)
		}
		srv := httptest.NewServer(New(svc, nil)) // production heartbeat: only events wake watchers
		t.Cleanup(func() { srv.CloseClientConnections(); srv.Close(); svc.Close(context.Background()); db.Close() })
		urls = append(urls, srv.URL)
		if first == nil {
			jar, _ := cookiejar.New(nil)
			first = &env{t: t, srv: srv, svc: svc, c: &http.Client{Jar: jar, Timeout: 10 * time.Second}}
		}
	}
	e := first
	e.do("POST", "/api/login", map[string]string{"username": "admin", "password": "admin123"}, 200)
	e.do("POST", "/api/apps", map[string]string{"id": "demo"}, 200)
	e.do("PUT", ns+"/items/k", map[string]any{"value": "0"}, 200)
	e.do("POST", ns+"/publish", nil, 200)
	t.Logf("database: %s, 3 replicas", testdb.Kind())
	cl := loadClient(watchers)
	fanOut(t, e, cl, urls, watchers)
	pullThroughput(t, cl, urls)
}

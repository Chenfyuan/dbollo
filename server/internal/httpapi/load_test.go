package httpapi

import (
	"bufio"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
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

	tr := &http.Transport{MaxIdleConns: watchers + 100, MaxIdleConnsPerHost: watchers + 100, MaxConnsPerHost: 0}
	cl := &http.Client{Transport: tr}
	var ready sync.WaitGroup
	ready.Add(watchers)
	got := make(chan time.Time, watchers)
	for i := 0; i < watchers; i++ {
		go func(i int) {
			resp, err := cl.Get(fmt.Sprintf("%s/v1/watch?app=demo&env=DEV&ns=application:0&instance=w%d", e.srv.URL, i))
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
	t.Logf("push fan-out: %d watchers, p50=%v p99=%v max=%v (publish call included)", watchers, pct(.5).Round(time.Microsecond*100), pct(.99).Round(time.Microsecond*100), lat[len(lat)-1].Round(time.Microsecond*100))

	for _, etag := range []bool{false, true} {
		var n atomic.Int64
		var wg sync.WaitGroup
		stop := time.Now().Add(3 * time.Second)
		var tag string
		if etag {
			r, _ := http.Get(e.srv.URL + "/v1/configs/demo/DEV/default/application")
			tag = r.Header.Get("ETag")
			r.Body.Close()
		}
		for g := 0; g < 32; g++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for time.Now().Before(stop) {
					req, _ := http.NewRequest("GET", e.srv.URL+"/v1/configs/demo/DEV/default/application", nil)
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

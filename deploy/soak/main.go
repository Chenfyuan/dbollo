// Command soak drives a running Dbollo while you restart, kill or freeze
// replicas, and reports whether every publish reached a Go SDK client and
// whether the client ended up with the same config as the server.
//
//	go run . -admin http://LB:8080 -dur 60s -every 300ms soak
//	go run . -admin http://REPLICA_A:8080 -watch http://REPLICA_B:8080 -dur 20s soak
//	go run . -admin http://LB:8080 cluster
//
// It signs in as admin (-pass, default admin123), creates the app "probe"
// if needed and publishes probe.value in env DEV once per -every. Results
// from 2026-12-20 are in docs/DEPLOY-TEST.md.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/cookiejar"
	"sync"
	"time"

	"github.com/Chenfyuan/dbollo/server/sdk/dbollo"
)

var (
	admin = flag.String("admin", "", "server used for admin calls")
	watch = flag.String("watch", "", "server the SDK client connects to (default: admin)")
	app   = flag.String("app", "probe", "app id")
	env   = flag.String("env", "DEV", "env")
	pass  = flag.String("pass", "admin123", "admin password")
	dur   = flag.Duration("dur", 0, "soak: how long to keep publishing")
	every = flag.Duration("every", 2*time.Second, "soak: publish interval")
	tag   = flag.String("tag", "", "value prefix")
)

var hc *http.Client

func call(method, path string, body any) ([]byte, int, error) {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, *admin+path, rd)
	req.Header.Set("Content-Type", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return b, resp.StatusCode, nil
}

func must(b []byte, code int, err error) []byte {
	if err != nil || code >= 300 {
		log.Fatalf("call failed: %d %v %s", code, err, b)
	}
	return b
}

func login() {
	jar, _ := cookiejar.New(nil)
	hc = &http.Client{Jar: jar, Timeout: 10 * time.Second}
	for i := 0; ; i++ {
		_, code, err := call("POST", "/api/login", map[string]string{"username": "admin", "password": *pass})
		if err == nil && code == 200 {
			return
		}
		if i > 60 {
			log.Fatalf("login: %d %v", code, err)
		}
		time.Sleep(time.Second)
	}
}

func nsBase() string {
	return fmt.Sprintf("/api/apps/%s/envs/%s/clusters/default/namespaces/application", *app, *env)
}

func publish(v string) error {
	if b, code, err := call("PUT", nsBase()+"/items/probe.value", map[string]string{"value": v}); err != nil || code >= 300 {
		return fmt.Errorf("set %d %v %s", code, err, b)
	}
	if b, code, err := call("POST", nsBase()+"/publish", map[string]string{"title": "probe " + v}); err != nil || code >= 300 {
		return fmt.Errorf("publish %d %v %s", code, err, b)
	}
	return nil
}

func setup() {
	_, code, _ := call("GET", "/api/apps/"+*app, nil)
	if code == 404 {
		// client auth off: the soak test is about pushes surviving restarts,
		// and its probes read without a token (new apps enforce it by default)
		must(call("POST", "/api/apps", map[string]string{"id": *app, "name": *app, "clientAuthMode": "off"}))
		log.Printf("created app %s", *app)
	}
	if err := publish(fmt.Sprintf("init-%d", time.Now().UnixNano())); err != nil {
		log.Fatal(err)
	}
}

func pulled(server string) string {
	resp, err := http.Get(fmt.Sprintf("%s/v1/configs/%s/%s/default/application", server, *app, *env))
	if err != nil {
		return "ERR " + err.Error()
	}
	defer resp.Body.Close()
	var s struct {
		Configurations map[string]string `json:"configurations"`
	}
	json.NewDecoder(resp.Body).Decode(&s)
	return s.Configurations["probe.value"]
}

func main() {
	flag.Parse()
	if *watch == "" {
		*watch = *admin
	}
	login()
	cmd := flag.Arg(0)
	switch cmd {
	case "setup":
		setup()
		fmt.Println("ok, pulled:", pulled(*admin))
	case "publish":
		if err := publish(flag.Arg(1)); err != nil {
			log.Fatal(err)
		}
		fmt.Println("published", flag.Arg(1))
	case "cluster":
		fmt.Println(string(must(call("GET", "/api/cluster", nil))))
	case "soak":
		soak()
	default:
		log.Fatalf("unknown command %q", cmd)
	}
}

// soak publishes a counter every interval through -admin, and records when the
// SDK client on -watch sees each value and when it is disconnected.
func soak() {
	setup()
	var mu sync.Mutex
	sent := map[string]time.Time{}
	got := map[string]time.Duration{}
	start := time.Now()
	ts := func() string { return fmt.Sprintf("%6.1fs", time.Since(start).Seconds()) }
	c, err := dbollo.New(dbollo.Options{Server: *watch, App: *app, Env: *env, MaxBackoff: 30 * time.Second,
		Logf: func(f string, a ...any) { log.Printf("%s sdk: "+f, append([]any{ts()}, a...)...) }})
	if err != nil {
		log.Fatal(err)
	}
	c.OnChange(func(e dbollo.ChangeEvent) {
		for _, ch := range e.Changes {
			if ch.Key != "probe.value" {
				continue
			}
			mu.Lock()
			if t, ok := sent[ch.NewValue]; ok {
				got[ch.NewValue] = time.Since(t)
			}
			mu.Unlock()
		}
	})
	// connection state monitor
	go func() {
		last := true
		var downAt time.Time
		for {
			now := c.Connected()
			if now != last {
				if !now {
					downAt = time.Now()
					log.Printf("%s client DISCONNECTED", ts())
				} else {
					log.Printf("%s client reconnected after %s", ts(), time.Since(downAt).Round(time.Millisecond))
				}
				last = now
			}
			time.Sleep(50 * time.Millisecond)
		}
	}()
	time.Sleep(500 * time.Millisecond)
	n := 0
	fails := 0
	for time.Since(start) < *dur {
		n++
		v := fmt.Sprintf("%s%d", *tag, n)
		mu.Lock()
		sent[v] = time.Now()
		mu.Unlock()
		if err := publish(v); err != nil {
			fails++
			log.Printf("%s publish %s failed: %v", ts(), v, err)
			mu.Lock()
			delete(sent, v)
			mu.Unlock()
		}
		time.Sleep(*every)
	}
	time.Sleep(3 * time.Second)
	mu.Lock()
	defer mu.Unlock()
	var lat []time.Duration
	var missed []string
	for v := range sent {
		if d, ok := got[v]; ok {
			lat = append(lat, d)
		} else {
			missed = append(missed, v)
		}
	}
	var max, sum time.Duration
	for _, d := range lat {
		sum += d
		if d > max {
			max = d
		}
	}
	avg := time.Duration(0)
	if len(lat) > 0 {
		avg = sum / time.Duration(len(lat))
	}
	final := c.Get("application", "probe.value")
	fmt.Printf("RESULT publishes=%d ok=%d failed=%d pushed=%d missed-push=%d avg=%s max=%s\n",
		n, len(sent), fails, len(lat), len(missed), avg.Round(time.Millisecond), max.Round(time.Millisecond))
	fmt.Printf("RESULT client-final=%s server-pulled=%s consistent=%v\n", final, pulled(*admin), final == pulled(*admin))
}

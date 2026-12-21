// Command dbollo-bench load-tests running Dbollo servers over HTTP.
//
// It talks to the servers only through their public APIs, so it can run on
// another machine. When it runs on the same machine it can also read each
// server's CPU time and resident memory from /proc (-pids).
//
// Scenarios (-run, comma separated, run in this order):
//
//	pull     client config fetches: throughput and latency, with and without ETag
//	publish  edit + publish throughput and latency on separate namespaces
//	watch    many SSE subscribers: memory, goroutines, idle CPU, and how long one
//	         publish takes to reach every subscriber (per replica in a cluster)
//
// Example (one server):
//
//	dbollo-bench -urls http://127.0.0.1:8080 -pids 1234 -run pull,publish,watch -watchers 1000,10000
//
// See bench/README.md and docs/BENCHMARK.md.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/cookiejar"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const app = "bench"

func main() {
	urls := flag.String("urls", "http://127.0.0.1:8080", "comma separated replica URLs; the first one takes the console writes")
	pids := flag.String("pids", "", "comma separated process ids of the replicas, same order as -urls (optional, same machine only)")
	run := flag.String("run", "pull,publish,watch", "scenarios to run")
	user := flag.String("user", "admin", "console user")
	pass := flag.String("pass", "admin123", "console password")
	label := flag.String("label", "", "name of this setup, copied into the JSON result")
	out := flag.String("out", "", "write the results as JSON to this file")
	keys := flag.Int("keys", 50, "keys in the fetched namespace")
	pullConc := flag.String("pull-conc", "32,256", "concurrent clients for the pull scenario")
	pullDur := flag.Duration("pull-dur", 10*time.Second, "duration of each pull run")
	pubConc := flag.String("pub-conc", "1,8", "concurrent publishers for the publish scenario")
	pubDur := flag.Duration("pub-dur", 10*time.Second, "duration of each publish run")
	watchers := flag.String("watchers", "1000,10000", "subscriber counts to step through (cumulative)")
	rounds := flag.Int("rounds", 5, "publishes per subscriber step")
	idle := flag.Duration("idle", 45*time.Second, "idle window per step for CPU sampling (covers the 20s SSE heartbeat)")
	dialConc := flag.Int("dial-conc", 256, "subscribers connecting at the same time")
	noSetup := flag.Bool("no-setup", false, "skip login and setup (pull only; for the bare HTTP baseline in bench/baseline)")
	flag.Parse()

	b := &bench{urls: split(*urls), result: Result{Label: *label, Started: time.Now().UTC().Format(time.RFC3339), Keys: *keys}}
	for _, p := range split(*pids) {
		n, err := strconv.Atoi(p)
		if err != nil {
			log.Fatalf("bad pid %q", p)
		}
		b.pids = append(b.pids, n)
	}
	b.result.Replicas = len(b.urls)
	b.result.Client = fmt.Sprintf("%s/%s, %d CPUs visible, GOMAXPROCS %d", runtime.GOOS, runtime.GOARCH, runtime.NumCPU(), runtime.GOMAXPROCS(0))
	if !*noSetup {
		b.admins = make([]*http.Client, len(b.urls))
		for i, u := range b.urls {
			b.admins[i] = b.login(u, *user, *pass)
		}
		b.setup(*keys)
	}
	for _, s := range split(*run) {
		if *noSetup && s != "pull" {
			log.Fatalf("-no-setup only supports the pull scenario")
		}
		switch s {
		case "pull":
			for _, c := range ints(*pullConc) {
				for _, etag := range []bool{false, true} {
					b.pull(c, *pullDur, etag)
				}
			}
		case "publish":
			for _, c := range ints(*pubConc) {
				b.publish(c, *pubDur)
			}
		case "watch":
			b.watch(ints(*watchers), *rounds, *idle, *dialConc)
		default:
			log.Fatalf("unknown scenario %q", s)
		}
	}
	if *out != "" {
		data, _ := json.MarshalIndent(b.result, "", "  ")
		if err := os.WriteFile(*out, append(data, '\n'), 0o644); err != nil {
			log.Fatal(err)
		}
		log.Printf("results written to %s", *out)
	}
}

// ---------- results ----------

type Result struct {
	Label    string        `json:"label"`
	Started  string        `json:"started"`
	Replicas int           `json:"replicas"`
	Client   string        `json:"client"`
	Keys     int           `json:"keys"`
	Pull     []PullRun     `json:"pull,omitempty"`
	Publish  []PublishRun  `json:"publish,omitempty"`
	Watch    []WatchStep   `json:"watch,omitempty"`
	Servers  []ServerStats `json:"serversAtEnd,omitempty"`
}

type Latency struct {
	N    int     `json:"n"`
	P50  float64 `json:"p50Ms"`
	P90  float64 `json:"p90Ms"`
	P99  float64 `json:"p99Ms"`
	P999 float64 `json:"p999Ms"`
	Max  float64 `json:"maxMs"`
}

type PullRun struct {
	Concurrency int           `json:"concurrency"`
	ETag        bool          `json:"etag"`
	Seconds     float64       `json:"seconds"`
	Requests    int64         `json:"requests"`
	Errors      int64         `json:"errors"`
	PerSecond   float64       `json:"perSecond"`
	Latency     Latency       `json:"latency"`
	ServerCPU   []float64     `json:"serverCpuCores,omitempty"` // average cores busy per replica
	Servers     []ServerStats `json:"servers,omitempty"`
}

type PublishRun struct {
	Concurrency int       `json:"concurrency"`
	Seconds     float64   `json:"seconds"`
	Publishes   int64     `json:"publishes"`
	Errors      int64     `json:"errors"`
	PerSecond   float64   `json:"perSecond"`
	Publish     Latency   `json:"publishLatency"` // the publish call alone
	EditPublish Latency   `json:"editAndPublishLatency"`
	ServerCPU   []float64 `json:"serverCpuCores,omitempty"`
}

type WatchStep struct {
	Watchers      int           `json:"watchers"`
	ConnectSecs   float64       `json:"connectSeconds"` // to open the subscribers added in this step
	Rounds        []Latency     `json:"rounds"`         // one publish each, all subscribers
	All           Latency       `json:"all"`            // every delivery of every round
	PerReplica    []Latency     `json:"perReplica,omitempty"`
	PublishCallMs []float64     `json:"publishCallMs"`
	IdleSecs      float64       `json:"idleSeconds"`
	IdleCPU       []float64     `json:"idleCpuCores,omitempty"`
	Servers       []ServerStats `json:"servers"`
	ClientRSSMB   float64       `json:"clientRssMb"`
}

type ServerStats struct {
	URL           string  `json:"url"`
	Watchers      int64   `json:"watchers"`
	Goroutines    int64   `json:"goroutines"`
	HeapInuseMB   float64 `json:"heapInuseMb"`
	GoSysMB       float64 `json:"goSysMb"`
	RSSMB         float64 `json:"rssMb,omitempty"`
	GCCycles      int64   `json:"gcCycles"`
	GCPauseMaxMs  float64 `json:"gcPauseMaxRecentMs"`
	GCPauseMeanMs float64 `json:"gcPauseMeanMs"`
}

// ---------- plumbing ----------

type bench struct {
	urls   []string
	pids   []int
	admins []*http.Client
	result Result
	nsList []string // namespaces used by the publish scenario
}

func split(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func ints(s string) []int {
	var out []int
	for _, p := range split(s) {
		n, err := strconv.Atoi(p)
		if err != nil || n <= 0 {
			log.Fatalf("bad number %q", p)
		}
		out = append(out, n)
	}
	return out
}

func (b *bench) login(base, user, pass string) *http.Client {
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar, Timeout: 30 * time.Second, Transport: &http.Transport{MaxIdleConnsPerHost: 64}}
	if code, body := call(c, "POST", base+"/api/login", map[string]string{"username": user, "password": pass}); code != 200 {
		log.Fatalf("login on %s: %d %s", base, code, body)
	}
	return c
}

func call(c *http.Client, method, url string, body any) (int, []byte) {
	var rd io.Reader
	if body != nil {
		data, _ := json.Marshal(body)
		rd = bytes.NewReader(data)
	}
	req, _ := http.NewRequest(method, url, rd)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.Do(req)
	if err != nil {
		return 0, []byte(err.Error())
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, data
}

func must(c *http.Client, method, url string, body any, ok ...int) {
	code, data := call(c, method, url, body)
	for _, o := range ok {
		if code == o {
			return
		}
	}
	log.Fatalf("%s %s: %d %s", method, url, code, data)
}

func nsPath(base, ns string) string {
	return fmt.Sprintf("%s/api/apps/%s/envs/DEV/clusters/default/namespaces/%s", base, app, ns)
}

// setup creates the bench app (or reuses it) with a namespace of n keys,
// published once.
func (b *bench) setup(n int) {
	c, base := b.admins[0], b.urls[0]
	// client auth off: the numbers measure fetch and push, and stay
	// comparable with earlier runs (new apps enforce it by default)
	code, data := call(c, "POST", base+"/api/apps", map[string]string{"id": app, "name": "dbollo-bench", "clientAuthMode": "off"})
	if code != 200 && !bytes.Contains(data, []byte("已存在")) && code != 409 {
		log.Fatalf("create app: %d %s", code, data)
	}
	var sb strings.Builder
	for i := 0; i < n; i++ {
		fmt.Fprintf(&sb, "bench.key.%03d = value-%03d-%s\n", i, i, strings.Repeat("x", 24))
	}
	must(c, "PUT", nsPath(base, "application")+"/text", map[string]string{"text": sb.String()}, 200)
	code, data = call(c, "POST", nsPath(base, "application")+"/publish", map[string]string{"comment": "bench setup"})
	if code != 200 && !bytes.Contains(data, []byte("没有")) {
		log.Fatalf("publish: %d %s", code, data)
	}
}

// ---------- server stats ----------

func (b *bench) stats() []ServerStats {
	var out []ServerStats
	for i, u := range b.urls {
		s := ServerStats{URL: u}
		resp, err := http.Get(u + "/metrics")
		if err == nil {
			m := map[string]float64{}
			sc := bufio.NewScanner(resp.Body)
			for sc.Scan() {
				line := sc.Text()
				if strings.HasPrefix(line, "#") {
					continue
				}
				k, v, ok := strings.Cut(line, " ")
				if ok {
					f, _ := strconv.ParseFloat(v, 64)
					m[k] = f
				}
			}
			resp.Body.Close()
			s.Watchers = int64(m["dbollo_watchers"])
			s.Goroutines = int64(m["go_goroutines"])
			s.HeapInuseMB = m["go_memstats_heap_inuse_bytes"] / 1e6
			s.GoSysMB = m["go_memstats_sys_bytes"] / 1e6
			s.GCCycles = int64(m["go_gc_cycles_total"])
			s.GCPauseMaxMs = m["go_gc_pause_max_recent_seconds"] * 1e3
			if s.GCCycles > 0 {
				s.GCPauseMeanMs = m["go_gc_pause_seconds_total"] * 1e3 / float64(s.GCCycles)
			}
		}
		if i < len(b.pids) {
			s.RSSMB = rssMB(b.pids[i])
		}
		out = append(out, s)
	}
	return out
}

// rssMB reads VmRSS of a process from /proc.
func rssMB(pid int) float64 {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "VmRSS:") {
			f := strings.Fields(line)
			kb, _ := strconv.ParseFloat(f[1], 64)
			return kb / 1024
		}
	}
	return 0
}

// cpuTicks returns utime+stime of a process in clock ticks (100 per second
// on Linux).
func cpuTicks(pid int) float64 {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0
	}
	s := string(data)
	f := strings.Fields(s[strings.LastIndex(s, ")")+2:])
	u, _ := strconv.ParseFloat(f[11], 64)
	k, _ := strconv.ParseFloat(f[12], 64)
	return u + k
}

// cpuMeter measures average cores busy per replica between start and stop.
type cpuMeter struct {
	pids  []int
	ticks []float64
	at    time.Time
}

func (b *bench) cpuStart() *cpuMeter {
	m := &cpuMeter{pids: b.pids, at: time.Now()}
	for _, p := range b.pids {
		m.ticks = append(m.ticks, cpuTicks(p))
	}
	return m
}

func (m *cpuMeter) stop() []float64 {
	secs := time.Since(m.at).Seconds()
	var out []float64
	for i, p := range m.pids {
		out = append(out, round2((cpuTicks(p)-m.ticks[i])/100/secs))
	}
	return out
}

func round2(f float64) float64 { return float64(int64(f*100+0.5)) / 100 }

// ---------- latency ----------

func summarize(d []time.Duration) Latency {
	if len(d) == 0 {
		return Latency{}
	}
	sort.Slice(d, func(i, j int) bool { return d[i] < d[j] })
	ms := func(x time.Duration) float64 { return float64(x.Microseconds()) / 1000 }
	p := func(q float64) float64 { return ms(d[int(float64(len(d)-1)*q)]) }
	return Latency{N: len(d), P50: p(.5), P90: p(.9), P99: p(.99), P999: p(.999), Max: ms(d[len(d)-1])}
}

func transport(conns int) *http.Transport {
	return &http.Transport{
		MaxIdleConns:        conns + 16,
		MaxIdleConnsPerHost: conns + 16,
		DialContext:         (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
	}
}

// ---------- pull ----------

func (b *bench) pull(conc int, dur time.Duration, etag bool) {
	cl := &http.Client{Transport: transport(conc), Timeout: 10 * time.Second}
	path := "/v1/configs/" + app + "/DEV/default/application"
	var tag string
	if etag {
		resp, err := cl.Get(b.urls[0] + path)
		if err != nil {
			log.Fatal(err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		tag = resp.Header.Get("ETag")
	}
	// warm up connections
	warm := time.Now().Add(time.Second)
	b.pullLoop(cl, path, tag, conc, warm, nil, nil)

	var n, errs atomic.Int64
	lats := make([][]time.Duration, conc)
	cpu := b.cpuStart()
	start := time.Now()
	b.pullLoop(cl, path, tag, conc, start.Add(dur), lats, func(ok bool) {
		if ok {
			n.Add(1)
		} else {
			errs.Add(1)
		}
	})
	secs := time.Since(start).Seconds()
	var all []time.Duration
	for _, l := range lats {
		all = append(all, l...)
	}
	r := PullRun{Concurrency: conc, ETag: etag, Seconds: round2(secs), Requests: n.Load(), Errors: errs.Load(),
		PerSecond: float64(int64(float64(n.Load()) / secs)), Latency: summarize(all), ServerCPU: cpu.stop(), Servers: b.stats()}
	b.result.Pull = append(b.result.Pull, r)
	log.Printf("pull conc=%d etag=%v: %.0f req/s, p50=%.2fms p99=%.2fms p99.9=%.2fms max=%.1fms errors=%d serverCPU=%v",
		conc, etag, r.PerSecond, r.Latency.P50, r.Latency.P99, r.Latency.P999, r.Latency.Max, r.Errors, r.ServerCPU)
	cl.CloseIdleConnections()
}

func (b *bench) pullLoop(cl *http.Client, path, tag string, conc int, until time.Time, lats [][]time.Duration, done func(bool)) {
	var wg sync.WaitGroup
	for g := 0; g < conc; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			url := b.urls[g%len(b.urls)] + path
			want := 200
			if tag != "" {
				want = 304
			}
			for time.Now().Before(until) {
				req, _ := http.NewRequest("GET", url, nil)
				if tag != "" {
					req.Header.Set("If-None-Match", tag)
				}
				t0 := time.Now()
				resp, err := cl.Do(req)
				ok := err == nil && resp.StatusCode == want
				if err == nil {
					io.Copy(io.Discard, resp.Body)
					resp.Body.Close()
				}
				if lats != nil && ok {
					lats[g] = append(lats[g], time.Since(t0))
				}
				if done != nil {
					done(ok)
				}
			}
		}(g)
	}
	wg.Wait()
}

// ---------- publish ----------

// publish runs conc workers, each editing one key of its own namespace and
// publishing it, round robin over the replicas.
func (b *bench) publish(conc int, dur time.Duration) {
	for len(b.nsList) < conc {
		name := fmt.Sprintf("pub-%03d", len(b.nsList))
		code, data := call(b.admins[0], "POST", fmt.Sprintf("%s/api/apps/%s/namespaces", b.urls[0], app), map[string]string{"name": name, "format": "properties"})
		if code != 200 && code != 409 && !bytes.Contains(data, []byte("已存在")) {
			log.Fatalf("create namespace: %d %s", code, data)
		}
		b.nsList = append(b.nsList, name)
	}
	var n, errs atomic.Int64
	pubLat := make([][]time.Duration, conc)
	allLat := make([][]time.Duration, conc)
	cpu := b.cpuStart()
	start := time.Now()
	until := start.Add(dur)
	var wg sync.WaitGroup
	for g := 0; g < conc; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			i := g % len(b.urls)
			c, ns := b.admins[i], nsPath(b.urls[i], b.nsList[g])
			for seq := 0; time.Now().Before(until); seq++ {
				t0 := time.Now()
				code, _ := call(c, "PUT", ns+"/items/k", map[string]string{"value": strconv.Itoa(seq)})
				if code != 200 {
					errs.Add(1)
					continue
				}
				t1 := time.Now()
				code, _ = call(c, "POST", ns+"/publish", map[string]string{"comment": "bench"})
				if code != 200 {
					errs.Add(1)
					continue
				}
				now := time.Now()
				pubLat[g] = append(pubLat[g], now.Sub(t1))
				allLat[g] = append(allLat[g], now.Sub(t0))
				n.Add(1)
			}
		}(g)
	}
	wg.Wait()
	secs := time.Since(start).Seconds()
	flat := func(x [][]time.Duration) []time.Duration {
		var out []time.Duration
		for _, l := range x {
			out = append(out, l...)
		}
		return out
	}
	r := PublishRun{Concurrency: conc, Seconds: round2(secs), Publishes: n.Load(), Errors: errs.Load(),
		PerSecond: round2(float64(n.Load()) / secs), Publish: summarize(flat(pubLat)), EditPublish: summarize(flat(allLat)), ServerCPU: cpu.stop()}
	b.result.Publish = append(b.result.Publish, r)
	log.Printf("publish conc=%d: %.1f publishes/s, publish p50=%.1fms p99=%.1fms, edit+publish p50=%.1fms p99=%.1fms errors=%d serverCPU=%v",
		conc, r.PerSecond, r.Publish.P50, r.Publish.P99, r.EditPublish.P50, r.EditPublish.P99, r.Errors, r.ServerCPU)
}

// ---------- watch ----------

type watcher struct {
	replica int
	events  chan time.Time
}

// watch opens subscribers in steps. At each step it waits for the idle
// window (sampling CPU), then publishes rounds times on the first replica
// and records when each subscriber hears about it.
func (b *bench) watch(steps []int, rounds int, idle time.Duration, dialConc int) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	trs := make([]*http.Transport, len(b.urls))
	for i := range trs {
		trs[i] = transport(steps[len(steps)-1])
	}
	var ws []*watcher
	var failed atomic.Int64
	seq := 0
	for _, target := range steps {
		if target <= len(ws) {
			continue
		}
		add := target - len(ws)
		t0 := time.Now()
		var ready sync.WaitGroup
		sem := make(chan struct{}, dialConc)
		for k := 0; k < add; k++ {
			w := &watcher{replica: len(ws) % len(b.urls), events: make(chan time.Time, rounds*len(steps)+4)}
			ws = append(ws, w)
			ready.Add(1)
			sem <- struct{}{}
			go b.subscribe(ctx, trs[w.replica], w, len(ws), &ready, sem, &failed)
		}
		ready.Wait()
		if f := failed.Load(); f > 0 {
			log.Fatalf("%d subscribers failed to connect", f)
		}
		step := WatchStep{Watchers: len(ws), ConnectSecs: round2(time.Since(t0).Seconds())}
		log.Printf("watch: %d subscribers connected (+%d in %.1fs)", len(ws), add, step.ConnectSecs)
		// let the server settle, then sample idle CPU across heartbeats
		time.Sleep(2 * time.Second)
		runtime.GC()
		cpu := b.cpuStart()
		time.Sleep(idle)
		step.IdleCPU = cpu.stop()
		step.IdleSecs = idle.Seconds()
		step.Servers = b.stats()
		perReplica := make([][]time.Duration, len(b.urls))
		var all []time.Duration
		for r := 0; r < rounds; r++ {
			seq++
			ns := nsPath(b.urls[0], "application")
			must(b.admins[0], "PUT", ns+"/items/bench.push", map[string]string{"value": strconv.Itoa(seq)}, 200)
			start := time.Now()
			must(b.admins[0], "POST", ns+"/publish", map[string]string{"comment": "bench push"}, 200)
			step.PublishCallMs = append(step.PublishCallMs, float64(time.Since(start).Microseconds())/1000)
			var lat []time.Duration
			deadline := time.After(30 * time.Second)
			for _, w := range ws {
				select {
				case ts := <-w.events:
					d := ts.Sub(start)
					lat = append(lat, d)
					perReplica[w.replica] = append(perReplica[w.replica], d)
				case <-deadline:
					log.Fatalf("round %d: only %d/%d subscribers heard the publish within 30s", r+1, len(lat), len(ws))
				}
			}
			all = append(all, lat...)
			l := summarize(lat)
			step.Rounds = append(step.Rounds, l)
			log.Printf("watch %d subscribers, round %d: p50=%.1fms p99=%.1fms max=%.1fms", len(ws), r+1, l.P50, l.P99, l.Max)
			time.Sleep(time.Second)
		}
		step.All = summarize(all)
		if len(b.urls) > 1 {
			for _, p := range perReplica {
				step.PerReplica = append(step.PerReplica, summarize(p))
			}
		}
		step.ClientRSSMB = rssMB(os.Getpid())
		b.result.Watch = append(b.result.Watch, step)
		for i, s := range step.Servers {
			log.Printf("  replica %d: watchers=%d goroutines=%d rss=%.0fMB heap=%.0fMB idleCPU=%v gcPauseMax=%.2fms",
				i+1, s.Watchers, s.Goroutines, s.RSSMB, s.HeapInuseMB, step.IdleCPU, s.GCPauseMaxMs)
		}
	}
	b.result.Servers = b.stats()
}

// subscribe opens one SSE stream and forwards the arrival time of every
// "change" event after the first (the initial snapshot) to w.events.
func (b *bench) subscribe(ctx context.Context, tr *http.Transport, w *watcher, id int, ready *sync.WaitGroup, sem chan struct{}, failed *atomic.Int64) {
	url := fmt.Sprintf("%s/v1/watch?app=%s&env=DEV&ns=application:0&instance=bench-%d", b.urls[w.replica], app, id)
	req, _ := http.NewRequestWithContext(ctx, "GET", url, nil)
	var resp *http.Response
	var err error
	for attempt := 0; attempt < 5; attempt++ {
		resp, err = (&http.Client{Transport: tr}).Do(req)
		if err == nil && resp.StatusCode == 200 {
			break
		}
		if err == nil {
			resp.Body.Close()
			err = fmt.Errorf("status %d", resp.StatusCode)
		}
		time.Sleep(time.Duration(attempt+1) * 200 * time.Millisecond)
	}
	if err != nil {
		log.Printf("subscriber %d: %v", id, err)
		failed.Add(1)
		<-sem
		ready.Done()
		return
	}
	defer resp.Body.Close()
	rd := bufio.NewReaderSize(resp.Body, 1024)
	first := true
	isChange := false
	for {
		line, err := rd.ReadSlice('\n')
		if err != nil {
			if first {
				failed.Add(1)
				<-sem
				ready.Done()
			}
			return
		}
		switch {
		case bytes.HasPrefix(line, []byte("event: ")):
			isChange = bytes.HasPrefix(line[7:], []byte("change"))
		case bytes.HasPrefix(line, []byte("data: ")) && isChange:
			now := time.Now()
			if first {
				first = false
				<-sem
				ready.Done()
			} else {
				select {
				case w.events <- now:
				default:
				}
			}
			isChange = false
		}
	}
}

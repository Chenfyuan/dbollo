// Package dbollo is the Go client SDK for the Dbollo configuration center.
//
//	c, err := dbollo.New(dbollo.Options{
//		Server: "http://localhost:8080", App: "order-service", Env: "DEV",
//		Namespaces: []string{"application"},
//	})
//	defer c.Close()
//	port := c.Get("application", "server.port")
//	c.OnChange(func(e dbollo.ChangeEvent) { ... })
//
// The client loads every namespace on start, then keeps one Server-Sent
// Events stream open and re-fetches a namespace as soon as the server says
// it changed. Each namespace is also written to a local cache file, so an
// application can still start with its last known config while the server
// is unreachable.
package dbollo

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Options configure a Client.
type Options struct {
	Server     string // base URL, e.g. http://dbollo:8080
	App        string
	Env        string
	Cluster    string   // default "default"
	Namespaces []string // default ["application"]
	Token      string   // client access token (needed for secrets or when the app requires auth)
	InstanceID string   // default hostname-pid
	IP         string
	Labels     []string
	// Tag follows a release tag (e.g. "stable") in every namespace that
	// has it; namespaces without the tag serve their normal release.
	Tag        string
	CacheDir   string        // where to keep last known configs; "" disables
	MaxBackoff time.Duration // longest wait between reconnect attempts; default 30s
	// IdleTimeout reconnects when the change stream has been silent this
	// long, so a replica that hangs or a connection that a network fault
	// left half-open does not hold the client forever. The server sends a
	// heartbeat every 20s. Default 70s.
	IdleTimeout time.Duration
	// RefreshInterval re-fetches every namespace this often, as a safety
	// net for a change notification that was lost. Default 5 minutes, the
	// same as the other SDKs; negative disables it.
	RefreshInterval time.Duration
	HTTPClient      *http.Client
	Logf            func(format string, args ...any)
}

// Snapshot is one namespace as last received.
type Snapshot struct {
	Namespace      string            `json:"namespace"`
	Format         string            `json:"format"`
	ReleaseID      int64             `json:"releaseId"`
	Version        int64             `json:"version"`
	Gray           bool              `json:"gray"`
	Tag            string            `json:"tag,omitempty"` // release tag that picked this release
	Configurations map[string]string `json:"configurations"`
}

// Change describes one changed key.
type Change struct {
	Key      string
	Type     string // added | modified | deleted
	OldValue string
	NewValue string
}

// ChangeEvent is delivered to OnChange listeners.
type ChangeEvent struct {
	Namespace string
	Version   int64
	Changes   []Change
}

// Client holds live configuration.
type Client struct {
	opt       Options
	mu        sync.RWMutex
	snaps     map[string]*Snapshot
	listeners []func(ChangeEvent)
	cancel    context.CancelFunc
	done      chan struct{}
	connected bool
	warned    atomic.Bool // logged the server's client auth warning
	// fetchMu orders fetch-and-apply, so a periodic refresh and a change
	// notification never apply an older answer over a newer one.
	fetchMu sync.Mutex
}

// ErrUnauthorized is returned (wrapped) when the server refuses the
// request because the app requires a client token and Options.Token is
// missing, unknown, or for another app or environment.
var ErrUnauthorized = errors.New("dbollo: client token required or invalid")

// AuthWarningHeader is set by the server when the app's client auth is in
// warn mode and the request had no valid token: it was served this time,
// but will be refused once the app enforces client auth.
const AuthWarningHeader = "X-Dbollo-Auth-Warning"

// New loads all namespaces and starts watching for changes.
func New(opt Options) (*Client, error) {
	if opt.Server == "" || opt.App == "" || opt.Env == "" {
		return nil, errors.New("dbollo: Server, App and Env are required")
	}
	opt.Server = strings.TrimRight(opt.Server, "/")
	if opt.Cluster == "" {
		opt.Cluster = "default"
	}
	if len(opt.Namespaces) == 0 {
		opt.Namespaces = []string{"application"}
	}
	if opt.InstanceID == "" {
		h, _ := os.Hostname()
		opt.InstanceID = fmt.Sprintf("%s-%d", h, os.Getpid())
	}
	if opt.HTTPClient == nil {
		opt.HTTPClient = &http.Client{}
	}
	if opt.Logf == nil {
		opt.Logf = func(string, ...any) {}
	}
	if opt.MaxBackoff <= 0 {
		opt.MaxBackoff = 30 * time.Second
	}
	if opt.IdleTimeout <= 0 {
		opt.IdleTimeout = 70 * time.Second
	}
	if opt.RefreshInterval == 0 {
		opt.RefreshInterval = 5 * time.Minute
	}
	c := &Client{opt: opt, snaps: map[string]*Snapshot{}, done: make(chan struct{})}
	for _, ns := range opt.Namespaces {
		s, err := c.fetch(context.Background(), ns)
		if err != nil {
			cached, cerr := c.readCache(ns)
			if cerr != nil {
				return nil, fmt.Errorf("dbollo: load %s: %w (no local cache)", ns, err)
			}
			if errors.Is(err, ErrUnauthorized) {
				opt.Logf("dbollo: server refused %s (check Options.Token), using cached v%d: %v", ns, cached.Version, err)
			} else {
				opt.Logf("dbollo: server unavailable for %s, using cached v%d: %v", ns, cached.Version, err)
			}
			s = cached
		}
		c.snaps[ns] = s
	}
	ctx, cancel := context.WithCancel(context.Background())
	c.cancel = cancel
	refreshDone := make(chan struct{})
	go c.refreshLoop(ctx, refreshDone)
	go func() { c.loop(ctx); <-refreshDone; close(c.done) }()
	return c, nil
}

// Close stops watching.
func (c *Client) Close() {
	c.cancel()
	<-c.done
}

// Get returns a value ("" when missing).
func (c *Client) Get(ns, key string) string {
	v, _ := c.Lookup(ns, key)
	return v
}

// Lookup returns a value and whether it exists.
func (c *Client) Lookup(ns, key string) (string, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	s := c.snaps[ns]
	if s == nil {
		return "", false
	}
	v, ok := s.Configurations[key]
	return v, ok
}

// Content returns the body of a json/yaml/text namespace.
func (c *Client) Content(ns string) string { return c.Get(ns, "content") }

// Snapshot returns a copy of a namespace.
func (c *Client) Snapshot(ns string) (Snapshot, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	s := c.snaps[ns]
	if s == nil {
		return Snapshot{}, false
	}
	cp := *s
	cp.Configurations = make(map[string]string, len(s.Configurations))
	for k, v := range s.Configurations {
		cp.Configurations[k] = v
	}
	return cp, true
}

// OnChange registers a listener called after each applied change.
func (c *Client) OnChange(fn func(ChangeEvent)) {
	c.mu.Lock()
	c.listeners = append(c.listeners, fn)
	c.mu.Unlock()
}

// Connected reports whether the change stream is open.
func (c *Client) Connected() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.connected
}

func (c *Client) query() url.Values {
	q := url.Values{}
	q.Set("instance", c.opt.InstanceID)
	if c.opt.IP != "" {
		q.Set("ip", c.opt.IP)
	}
	if len(c.opt.Labels) > 0 {
		q.Set("labels", strings.Join(c.opt.Labels, ","))
	}
	if c.opt.Tag != "" {
		q.Set("tag", c.opt.Tag)
	}
	return q
}

func (c *Client) request(ctx context.Context, u string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	if c.opt.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.opt.Token)
	}
	resp, err := c.opt.HTTPClient.Do(req)
	if err == nil {
		if w := resp.Header.Get(AuthWarningHeader); w != "" && c.warned.CompareAndSwap(false, true) {
			c.opt.Logf("dbollo: WARNING: app %s served this client without a valid token (%s). Set Options.Token to a client token from the console (app settings > access tokens) before the app switches to enforce", c.opt.App, w)
		}
	}
	return resp, err
}

// statusError turns a non-200 answer into an error carrying the server's
// message; 401 wraps ErrUnauthorized.
func statusError(resp *http.Response) error {
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	msg := strings.TrimSpace(string(b))
	var e struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(b, &e) == nil && e.Error != "" {
		msg = e.Error
	}
	if resp.StatusCode == http.StatusUnauthorized {
		return fmt.Errorf("%w (HTTP 401: %s)", ErrUnauthorized, msg)
	}
	return fmt.Errorf("HTTP %d: %s", resp.StatusCode, msg)
}

func (c *Client) fetch(ctx context.Context, ns string) (*Snapshot, error) {
	u := fmt.Sprintf("%s/v1/configs/%s/%s/%s/%s?%s", c.opt.Server, url.PathEscape(c.opt.App), url.PathEscape(c.opt.Env),
		url.PathEscape(c.opt.Cluster), url.PathEscape(ns), c.query().Encode())
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	resp, err := c.request(ctx, u)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, statusError(resp)
	}
	var s Snapshot
	if err := json.NewDecoder(resp.Body).Decode(&s); err != nil {
		return nil, err
	}
	s.Namespace = ns
	c.writeCache(&s)
	return &s, nil
}

// minBackoff is the first wait before reconnecting. Tests shorten it.
var minBackoff = time.Second

// loop keeps the change stream open. A failed attempt doubles the wait
// before the next one, up to MaxBackoff; once a stream has been open the
// wait starts again from minBackoff, so a client that loses a healthy
// connection (a replica restarting, a load balancer closing idle streams)
// reconnects within about a second instead of inheriting the long wait of
// some earlier outage.
func (c *Client) loop(ctx context.Context) {
	backoff := minBackoff
	for {
		connected, err := c.watchOnce(ctx)
		c.setConnected(false)
		if ctx.Err() != nil {
			return
		}
		if connected {
			backoff = minBackoff
		}
		wait := jitter(backoff)
		c.opt.Logf("dbollo: watch stream ended: %v; reconnecting in %s", err, wait.Round(time.Millisecond))
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		backoff = min(backoff*2, c.opt.MaxBackoff)
	}
}

func (c *Client) setConnected(v bool) {
	c.mu.Lock()
	c.connected = v
	c.mu.Unlock()
}

// watchOnce holds one change stream open until it ends. connected reports
// whether the server accepted the stream.
func (c *Client) watchOnce(ctx context.Context) (connected bool, err error) {
	q := c.query()
	q.Set("app", c.opt.App)
	q.Set("env", c.opt.Env)
	q.Set("cluster", c.opt.Cluster)
	c.mu.RLock()
	var parts []string
	for _, ns := range c.opt.Namespaces {
		var id int64
		if s := c.snaps[ns]; s != nil {
			id = s.ReleaseID
		}
		parts = append(parts, fmt.Sprintf("%s:%d", ns, id))
	}
	c.mu.RUnlock()
	q.Set("ns", strings.Join(parts, ","))
	// The watchdog cancels the stream when nothing arrives for IdleTimeout,
	// also while waiting for the response headers.
	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var idle atomic.Bool
	watchdog := time.AfterFunc(c.opt.IdleTimeout, func() { idle.Store(true); cancel() })
	defer watchdog.Stop()
	idleErr := func(err error) error {
		if idle.Load() && ctx.Err() == nil {
			return fmt.Errorf("no data on the change stream for %s", c.opt.IdleTimeout)
		}
		return err
	}
	resp, err := c.request(sctx, c.opt.Server+"/v1/watch?"+q.Encode())
	if err != nil {
		return false, idleErr(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return false, statusError(resp)
	}
	c.setConnected(true)
	watchdog.Reset(c.opt.IdleTimeout)
	rd := bufio.NewReader(resp.Body)
	var event, data string
	for {
		line, err := rd.ReadString('\n')
		if err != nil {
			return true, idleErr(err)
		}
		watchdog.Reset(c.opt.IdleTimeout)
		line = strings.TrimRight(line, "\r\n")
		switch {
		case line == "":
			if event == "change" && data != "" {
				if err := c.handleChange(ctx, data); err != nil {
					return true, err
				}
			}
			event, data = "", ""
		case strings.HasPrefix(line, "event:"):
			event = strings.TrimSpace(line[6:])
		case strings.HasPrefix(line, "data:"):
			data += strings.TrimSpace(line[5:])
		}
	}
}

// jitter adds up to a fifth of d, so clients that lost the same replica do
// not all come back in the same instant (the other SDKs do the same).
func jitter(d time.Duration) time.Duration {
	return d + time.Duration(rand.Int64N(int64(max(d/5, 1))))
}

// refetchTries and refetchWait bound how hard handleChange retries a
// re-fetch before giving up on the stream. Tests shorten the wait.
var (
	refetchTries = 3
	refetchWait  = 200 * time.Millisecond
)

// handleChange re-fetches the namespaces a notification names. Two things
// can go wrong with that fetch, both seen when a replica dies under load:
// it fails (the request landed on the dead replica), or it lands on a
// replica that has not yet heard of the release (replicas learn of each
// other's changes within about 100ms) and returns the release the client
// already has. Either way it is retried a few times; if it still does not
// bring the notified release, the stream is ended: the client reconnects
// with the release ids it really has, and the server, seeing the older id,
// sends the notification again. Giving up instead would leave the client
// connected but on the old configuration until the next release.
func (c *Client) handleChange(ctx context.Context, data string) error {
	var notes []struct {
		Namespace string `json:"namespace"`
		ReleaseID int64  `json:"releaseId"`
	}
	if err := json.Unmarshal([]byte(data), &notes); err != nil {
		return nil
	}
	for _, n := range notes {
		var err error
		for try := 0; try < refetchTries; try++ {
			if try > 0 {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(jitter(refetchWait << (try - 1))):
				}
			}
			if err = c.refreshTo(ctx, n.Namespace, n.ReleaseID); err == nil {
				break
			}
			c.opt.Logf("dbollo: refetch %s failed (try %d of %d): %v", n.Namespace, try+1, refetchTries, err)
		}
		if err != nil {
			return fmt.Errorf("refetch %s: %w", n.Namespace, err)
		}
	}
	return nil
}

// errBehind means the fetch was answered by a replica that does not have
// the notified release yet.
var errBehind = errors.New("the server answered with the release this client already has, not the notified one")

// refreshTo fetches a namespace after a notification of release want and
// applies it, unless the answer is still the release the client has.
func (c *Client) refreshTo(ctx context.Context, ns string, want int64) error {
	c.fetchMu.Lock()
	defer c.fetchMu.Unlock()
	s, err := c.fetch(ctx, ns)
	if err != nil {
		return err
	}
	if want != 0 && s.ReleaseID != want {
		c.mu.RLock()
		cur := c.snaps[ns]
		c.mu.RUnlock()
		if cur != nil && cur.ReleaseID == s.ReleaseID {
			return errBehind
		}
	}
	c.apply(s)
	return nil
}

// refresh fetches one namespace and applies it.
func (c *Client) refresh(ctx context.Context, ns string) error {
	c.fetchMu.Lock()
	defer c.fetchMu.Unlock()
	s, err := c.fetch(ctx, ns)
	if err != nil {
		return err
	}
	c.apply(s)
	return nil
}

// refreshLoop re-fetches every namespace each RefreshInterval.
func (c *Client) refreshLoop(ctx context.Context, done chan struct{}) {
	defer close(done)
	if c.opt.RefreshInterval < 0 {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(jitter(c.opt.RefreshInterval)):
		}
		for _, ns := range c.opt.Namespaces {
			if err := c.refresh(ctx, ns); err != nil && ctx.Err() == nil {
				c.opt.Logf("dbollo: periodic refresh of %s failed: %v", ns, err)
			}
		}
	}
}

func (c *Client) apply(s *Snapshot) {
	c.mu.Lock()
	old := c.snaps[s.Namespace]
	c.snaps[s.Namespace] = s
	ls := append([]func(ChangeEvent){}, c.listeners...)
	c.mu.Unlock()
	var oldM map[string]string
	if old != nil {
		if old.ReleaseID == s.ReleaseID {
			return
		}
		oldM = old.Configurations
	}
	ev := ChangeEvent{Namespace: s.Namespace, Version: s.Version, Changes: diff(oldM, s.Configurations)}
	for _, fn := range ls {
		fn(ev)
	}
}

func diff(a, b map[string]string) []Change {
	var out []Change
	for k, nv := range b {
		if ov, ok := a[k]; !ok {
			out = append(out, Change{Key: k, Type: "added", NewValue: nv})
		} else if ov != nv {
			out = append(out, Change{Key: k, Type: "modified", OldValue: ov, NewValue: nv})
		}
	}
	for k, ov := range a {
		if _, ok := b[k]; !ok {
			out = append(out, Change{Key: k, Type: "deleted", OldValue: ov})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

func (c *Client) cachePath(ns string) string {
	name := strings.NewReplacer("/", "_", "\\", "_").Replace(fmt.Sprintf("%s+%s+%s+%s.json", c.opt.App, c.opt.Env, c.opt.Cluster, ns))
	return filepath.Join(c.opt.CacheDir, name)
}

func (c *Client) writeCache(s *Snapshot) {
	if c.opt.CacheDir == "" {
		return
	}
	_ = os.MkdirAll(c.opt.CacheDir, 0o700)
	b, _ := json.Marshal(s)
	tmp := c.cachePath(s.Namespace) + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, c.cachePath(s.Namespace))
	}
}

func (c *Client) readCache(ns string) (*Snapshot, error) {
	if c.opt.CacheDir == "" {
		return nil, errors.New("cache disabled")
	}
	b, err := os.ReadFile(c.cachePath(ns))
	if err != nil {
		return nil, err
	}
	var s Snapshot
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

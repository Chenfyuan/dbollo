package core

import (
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Chenfyuan/dbollo/server/internal/formats"
	"github.com/Chenfyuan/dbollo/server/internal/push"
)

// ClientInfo identifies a client instance for gray matching and instance tracking.
type ClientInfo struct {
	ID     string   `json:"id"`
	IP     string   `json:"ip"`
	Labels []string `json:"labels"`
	// Tag asks for the release behind a release tag (e.g. "stable"). When
	// the namespace has no such tag the client gets the normal release.
	Tag string `json:"tag,omitempty"`
	// Anonymous: the request had no valid client token for its app. The
	// console flags such instances so owners can find them before they
	// switch client auth to enforce.
	Anonymous bool `json:"-"`
}

type nsCache struct {
	format  string
	link    string
	head    *Release
	gray    *Gray
	grayRel *Release
	// tags maps release tags of this scope to their releases
	tags map[string]*Release

	loadedAt time.Time

	// fetches holds encoded fetch responses for this namespace's clients
	// by fetchKey. It is dropped together with the entry, so a publish,
	// rollback, gray change or anything else that invalidates the
	// namespace starts it over; in cluster mode the entry is also re-read
	// every clusterCacheTTL.
	fetches  sync.Map
	nFetches atomic.Int32
}

// maxFetches bounds the responses kept per namespace. Keys normally number
// a handful (head or gray, with or without a token); an associated public
// namespace adds one per public release seen since the last change here.
const maxFetches = 64

func (c *nsCache) storeFetch(k fetchKey, f *Fetched) {
	if c.nFetches.Add(1) > maxFetches {
		c.fetches.Clear()
		c.nFetches.Store(1)
	}
	c.fetches.Store(k, f)
}

func (s *Service) loadCache(sc Scope) (*nsCache, error) {
	var stale *nsCache
	if v, ok := s.cache.Load(sc.key()); ok {
		c := v.(*nsCache)
		if s.cl == nil || time.Since(c.loadedAt) < clusterCacheTTL {
			return c, nil
		}
		stale = c
	}
	// share the read with concurrent callers, but only those that arrived
	// after the same invalidation: a read that began before a change must
	// not be handed to a watcher woken by that change
	gen := s.cacheGen.Load()
	c, err := s.loads.do(sc.key()+"\x00"+strconv.FormatInt(gen, 10), func() (*nsCache, error) { return s.readCache(sc, gen) })
	if err != nil && stale != nil && isDBError(err) {
		// the database is unreachable: keep serving what we last read
		// rather than failing every client; the entry is dropped on any
		// change event and on reconnect
		return stale, nil
	}
	return c, err
}

// isDBError tells a failing database apart from an answer such as "no such
// namespace" or a validation error.
func isDBError(err error) bool {
	var ce *ConflictError
	var br *BadRequest
	return !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrForbidden) &&
		!errors.As(err, &ce) && !errors.As(err, &br)
}

func (s *Service) readCache(sc Scope, gen int64) (*nsCache, error) {
	ns, err := s.namespace(sc.App, sc.NS)
	if err != nil {
		return nil, err
	}
	c := &nsCache{format: ns.Format, link: ns.LinkApp}
	if c.head, err = s.headRelease(s.DB, sc); err != nil {
		return nil, err
	}
	if c.gray, err = s.activeGray(s.DB, sc); err != nil {
		return nil, err
	}
	if c.gray != nil && c.gray.ReleaseID > 0 {
		if c.grayRel, err = s.releaseByID(s.DB, c.gray.ReleaseID); err != nil {
			return nil, err
		}
	}
	if c.tags, err = s.tagReleases(s.DB, sc); err != nil {
		return nil, err
	}
	c.loadedAt = time.Now()
	// don't keep what we read if the namespace changed meanwhile: the
	// change's invalidation may have run before our read finished
	s.cacheMu.Lock()
	if s.cacheGen.Load() == gen {
		s.cache.Store(sc.key(), c)
	}
	s.cacheMu.Unlock()
	return c, nil
}

// effective picks the release a client should see: the release behind the
// tag the client asked for when the scope has it, else the gray release
// when the client matches the rules, otherwise the head. A cluster with
// nothing published falls back to the "default" cluster, as in Apollo.
func (s *Service) effective(sc Scope, ci ClientInfo) (*Release, bool, string, string, string, error) {
	clusters := []string{sc.Cluster}
	if sc.Cluster != "default" {
		clusters = append(clusters, "default")
	}
	var format string
	for _, cl := range clusters {
		x := sc
		x.Cluster = cl
		c, err := s.loadCache(x)
		if err != nil {
			return nil, false, "", "", "", err
		}
		format = c.format
		if ci.Tag != "" {
			if r := c.tags[ci.Tag]; r != nil {
				return r, false, ci.Tag, cl, format, nil
			}
		}
		if c.gray != nil && c.grayRel != nil && c.gray.Rules.Match(ci) {
			return c.grayRel, true, "", cl, format, nil
		}
		if c.head != nil {
			return c.head, false, "", cl, format, nil
		}
	}
	return nil, false, "", sc.Cluster, format, nil
}

// ClientConfig is what /v1/configs returns.
type ClientConfig struct {
	App       string `json:"app"`
	Env       string `json:"env"`
	Cluster   string `json:"cluster"`
	Namespace string `json:"namespace"`
	Format    string `json:"format"`
	ReleaseID int64  `json:"releaseId"`
	Version   int64  `json:"version"`
	Checksum  string `json:"checksum"`
	Gray      bool   `json:"gray"`
	// Tag is the release tag that picked this release, when the client
	// asked for one and the namespace has it.
	Tag            string            `json:"tag,omitempty"`
	Configurations map[string]string `json:"configurations"`
	Redacted       []string          `json:"redacted,omitempty"`
	// Layers is set for an associated public namespace: the public layer
	// first, then this app's override. ReleaseID is then a composite id.
	Layers []Layer `json:"layers,omitempty"`
}

// FetchConfig resolves a namespace for one client and records the instance.
func (s *Service) FetchConfig(sc Scope, ci ClientInfo, authorized bool) (*ClientConfig, error) {
	s.Metrics.Fetches.Add(1)
	r, err := s.resolve(sc, ci)
	if err != nil {
		return nil, err
	}
	if r.ID == 0 {
		return nil, ErrNotFound
	}
	out, err := s.clientConfig(sc, r, authorized)
	if err != nil {
		return nil, err
	}
	s.touchLayers(sc, ci, r, false)
	return out, nil
}

func (s *Service) clientConfig(sc Scope, r *resolved, authorized bool) (*ClientConfig, error) {
	cfg, redacted, checksum, err := s.content(r, authorized)
	if err != nil {
		return nil, err
	}
	out := &ClientConfig{App: sc.App, Env: sc.Env, Cluster: r.Served, Namespace: sc.NS, Format: r.Format,
		ReleaseID: r.ID, Version: r.Version, Checksum: checksum, Gray: r.Gray, Tag: r.Tag, Configurations: cfg, Redacted: redacted}
	if r.Link != "" {
		out.Layers = r.Layers
	}
	return out, nil
}

// Fetched is a client fetch ready to send. Clients that resolve to the same
// releases share one Fetched, so callers must not modify it.
type Fetched struct {
	ReleaseID int64
	Version   int64
	Format    string
	Checksum  string
	// ETag tells releases, and a token holder's decrypted view from the
	// redacted one, apart.
	ETag string
	// JSON is the ClientConfig encoded as by json.Encoder (with its
	// trailing newline); Raw is the configuration in its own format.
	JSON []byte
	Raw  []byte
}

// layerKey and fetchKey hold everything that shapes a fetch response
// besides the scope itself. A release never changes once written and the
// master key is fixed for the life of the process, so equal keys mean
// byte-identical responses, on every replica.
type layerKey struct {
	cluster, tag  string
	id, version   int64
	gray, present bool
}

type fetchKey struct {
	served, format, link, tag string
	pub, own                  layerKey
	gray, authorized          bool
}

func (r *resolved) fetchKey(authorized bool) fetchKey {
	k := fetchKey{served: r.Served, format: r.Format, link: r.Link, tag: r.Tag, gray: r.Gray, authorized: authorized}
	layer := func(l Layer) layerKey {
		return layerKey{cluster: l.Cluster, id: l.ReleaseID, version: l.Version, gray: l.Gray, tag: l.Tag, present: true}
	}
	i := 0
	if r.pub != nil {
		k.pub = layer(r.Layers[0])
		i = 1
	}
	if r.own != nil {
		k.own = layer(r.Layers[i])
	}
	return k
}

// Fetch is FetchConfig for the HTTP API: it resolves the namespace for one
// client, records the instance and returns the response already encoded.
// The merge, decryption and encoding run once per distinct response and
// are reused until the namespace changes.
func (s *Service) Fetch(sc Scope, ci ClientInfo, authorized bool) (*Fetched, error) {
	s.Metrics.Fetches.Add(1)
	r, err := s.resolve(sc, ci)
	if err != nil {
		return nil, err
	}
	if r.ID == 0 {
		return nil, ErrNotFound
	}
	k := r.fetchKey(authorized)
	var f *Fetched
	if v, ok := r.home.fetches.Load(k); ok {
		f = v.(*Fetched)
	} else {
		cfg, err := s.clientConfig(sc, r, authorized)
		if err != nil {
			return nil, err
		}
		if f, err = encodeFetch(cfg, authorized); err != nil {
			return nil, err
		}
		r.home.storeFetch(k, f)
	}
	s.touchLayers(sc, ci, r, false)
	return f, nil
}

func encodeFetch(cfg *ClientConfig, authorized bool) (*Fetched, error) {
	b, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	etag := `"` + strconv.FormatInt(cfg.ReleaseID, 10) + "-" + cfg.Checksum
	if authorized {
		etag += "-a"
	}
	etag += `"`
	return &Fetched{ReleaseID: cfg.ReleaseID, Version: cfg.Version, Format: cfg.Format, Checksum: cfg.Checksum,
		ETag: etag, JSON: append(b, '\n'), Raw: []byte(formats.Render(cfg.Format, cfg.Configurations))}, nil
}

// touchLayers records the instance under its own namespace and, for an
// association, under the public namespace too, so the owner sees who uses
// it and gray hit counts include associated apps.
func (s *Service) touchLayers(sc Scope, ci ClientInfo, r *resolved, watching bool) {
	if r.ID == 0 {
		return
	}
	now := s.now()
	s.instances.touch(Scope{sc.App, sc.Env, r.Served, sc.NS}, ci, &Release{ID: r.ID, Version: r.Version}, r.Gray, now, watching)
	if r.Link != "" && r.pub != nil {
		pc := r.Layers[0]
		// the client authenticates against its own app, not the public
		// namespace's owner, so it is not flagged there
		pci := ci
		pci.Anonymous = false
		s.instances.touch(Scope{r.Link, sc.Env, pc.Cluster, sc.NS}, pci, r.pub, pc.Gray, now, watching)
	}
}

// Notification tells a client a namespace changed for it.
type Notification struct {
	Namespace string `json:"namespace"`
	ReleaseID int64  `json:"releaseId"`
	Version   int64  `json:"version"`
	Gray      bool   `json:"gray"`
	Tag       string `json:"tag,omitempty"`
}

// Changed compares the client's known release ids with what it should
// have now. known maps namespace -> release id (0 = none).
func (s *Service) Changed(app, env, cluster string, ci ClientInfo, known map[string]int64) ([]Notification, error) {
	out := []Notification{}
	names := make([]string, 0, len(known))
	for k := range known {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, ns := range names {
		sc := Scope{app, env, cluster, ns}
		r, err := s.resolve(sc, ci)
		if err == ErrNotFound {
			continue
		}
		if err != nil {
			return nil, err
		}
		s.touchLayers(sc, ci, r, true)
		if r.ID != known[ns] {
			out = append(out, Notification{Namespace: ns, ReleaseID: r.ID, Version: r.Version, Gray: r.Gray, Tag: r.Tag})
		}
	}
	return out, nil
}

// WatchKeys are the hub keys a client of these namespaces must listen to:
// its own cluster plus "default" for fallback, and for associations the
// public namespace's keys as well.
func (s *Service) WatchKeys(app, env, cluster string, nss []string) []string {
	return append(watchKeys(app, env, cluster, nss), s.linkKeys(app, env, cluster, nss)...)
}

func watchKeys(app, env, cluster string, nss []string) []string {
	var keys []string
	for _, ns := range nss {
		keys = append(keys, push.Key(app, env, cluster, ns))
		if cluster != "default" {
			keys = append(keys, push.Key(app, env, "default", ns))
		}
	}
	return keys
}

// Disconnect marks a watching instance as no longer streaming.
func (s *Service) Disconnect(app, env string, ci ClientInfo) {
	s.instances.disconnect(app, env, ci)
}

// ---------- instance registry ----------

// Instance is a client seen recently.
type Instance struct {
	ID        string   `json:"id"`
	IP        string   `json:"ip"`
	Labels    []string `json:"labels"`
	ReleaseID int64    `json:"releaseId"`
	Version   int64    `json:"version"`
	Gray      bool     `json:"gray"`
	Watching  bool     `json:"watching"`
	Anonymous bool     `json:"anonymous"` // last call had no valid client token
	LastSeen  string   `json:"lastSeen"`
	seen      time.Time
	scope     Scope
}

type instanceRegistry struct {
	mu sync.Mutex
	m  map[string]*Instance

	// cluster mode: which entries changed since they were last shared
	track   bool
	dirty   map[string]bool
	gone    []Instance
	flushed map[string]time.Time
}

const (
	instanceTTL = 5 * time.Minute
	// a client that keeps polling is re-shared at most this often
	instanceRefresh = time.Minute
)

func newRegistry() *instanceRegistry {
	return &instanceRegistry{m: map[string]*Instance{}, dirty: map[string]bool{}, flushed: map[string]time.Time{}}
}

func instKey(sc Scope, ci ClientInfo) string {
	id := ci.ID
	if id == "" {
		id = ci.IP
	}
	return sc.key() + "\x00" + id
}

func sameLabels(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (r *instanceRegistry) touch(sc Scope, ci ClientInfo, rel *Release, gray bool, now time.Time, watching bool) {
	if ci.ID == "" && ci.IP == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	k := instKey(sc, ci)
	in := r.m[k]
	changed := in == nil
	if in == nil {
		in = &Instance{ID: ci.ID, IP: ci.IP, scope: sc}
		if in.ID == "" {
			in.ID = ci.IP
		}
		r.m[k] = in
	}
	if !sameLabels(in.Labels, ci.Labels) || in.Gray != gray || (watching && !in.Watching) || in.Anonymous != ci.Anonymous {
		changed = true
	}
	in.Labels = ci.Labels
	in.Anonymous = ci.Anonymous
	if rel != nil {
		if in.ReleaseID != rel.ID {
			changed = true
		}
		in.ReleaseID, in.Version = rel.ID, rel.Version
	}
	in.Gray = gray
	in.seen = now
	in.LastSeen = now.UTC().Format(time.RFC3339)
	if watching {
		in.Watching = true
	}
	if r.track && (changed || now.Sub(r.flushed[k]) > instanceRefresh) {
		r.dirty[k] = true
	}
}

func (r *instanceRegistry) disconnect(app, env string, ci ClientInfo) {
	r.mu.Lock()
	defer r.mu.Unlock()
	id := ci.ID
	if id == "" {
		id = ci.IP
	}
	for k, in := range r.m {
		if in.scope.App == app && in.scope.Env == env && in.ID == id {
			if in.Watching && r.track {
				r.dirty[k] = true
			}
			in.Watching = false
		}
	}
}

func (r *instanceRegistry) alive(in *Instance, now time.Time) bool {
	return in.Watching || now.Sub(in.seen) < instanceTTL
}

// prune drops entries not seen for an hour; caller holds mu.
func (r *instanceRegistry) prune(now time.Time) {
	for k, in := range r.m {
		if !r.alive(in, now) && now.Sub(in.seen) > time.Hour {
			delete(r.m, k)
			if r.track {
				delete(r.dirty, k)
				delete(r.flushed, k)
				r.gone = append(r.gone, *in)
			}
		}
	}
}

func (r *instanceRegistry) list(sc Scope, now time.Time) []Instance {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.prune(now)
	out := []Instance{}
	for _, in := range r.m {
		if in.scope == sc && r.alive(in, now) {
			out = append(out, *in)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// all returns the live entries of the given apps.
func (r *instanceRegistry) all(apps map[string]bool, now time.Time) []Instance {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Instance
	for _, in := range r.m {
		if apps[in.scope.App] && r.alive(in, now) {
			out = append(out, *in)
		}
	}
	return out
}

func (r *instanceRegistry) countOnline(apps map[string]bool, now time.Time) int {
	ids := map[string]bool{}
	for _, in := range r.all(apps, now) {
		ids[in.scope.App+"/"+in.scope.Env+"/"+in.ID] = true
	}
	return len(ids)
}

// drain returns what changed since the last call (cluster mode).
func (r *instanceRegistry) drain() (up, gone []Instance) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for k := range r.dirty {
		if in := r.m[k]; in != nil {
			up = append(up, *in)
			r.flushed[k] = in.seen
		}
		delete(r.dirty, k)
	}
	gone, r.gone = r.gone, nil
	return up, gone
}

// redirty marks entries to be shared again after a failed write.
func (r *instanceRegistry) redirty(ins []Instance) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, in := range ins {
		k := in.scope.key() + "\x00" + in.ID
		if _, ok := r.m[k]; ok {
			r.dirty[k] = true
			delete(r.flushed, k)
		}
	}
}

// Instances lists clients currently reading a namespace.
func (s *Service) Instances(p *Principal, sc Scope) ([]Instance, error) {
	if _, err := s.checkScope(p, sc, RoleViewer); err != nil {
		return nil, err
	}
	return s.listInstances(sc), nil
}

// ParseLabels splits "a,b" into labels.
func ParseLabels(v string) []string {
	var out []string
	for _, l := range strings.Split(v, ",") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

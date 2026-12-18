package core

import (
	"database/sql"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Chenfyuan/dbollo/server/internal/push"
	"github.com/Chenfyuan/dbollo/server/internal/secure"
)

// ClientInfo identifies a client instance for gray matching and instance tracking.
type ClientInfo struct {
	ID     string   `json:"id"`
	IP     string   `json:"ip"`
	Labels []string `json:"labels"`
}

type nsCache struct {
	format  string
	link    string
	head    *Release
	gray    *Gray
	grayRel *Release
}

func (s *Service) loadCache(sc Scope) (*nsCache, error) {
	if v, ok := s.cache.Load(sc.key()); ok {
		return v.(*nsCache), nil
	}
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
	s.cache.Store(sc.key(), c)
	return c, nil
}

// effective picks the release a client should see: the gray release when
// the client matches the rules, otherwise the head. A cluster with nothing
// published falls back to the "default" cluster, as in Apollo.
func (s *Service) effective(sc Scope, ci ClientInfo) (*Release, bool, string, string, error) {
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
			return nil, false, "", "", err
		}
		format = c.format
		if c.gray != nil && c.grayRel != nil && c.gray.Rules.Match(ci) {
			return c.grayRel, true, cl, format, nil
		}
		if c.head != nil {
			return c.head, false, cl, format, nil
		}
	}
	return nil, false, sc.Cluster, format, nil
}

// ClientConfig is what /v1/configs returns.
type ClientConfig struct {
	App            string            `json:"app"`
	Env            string            `json:"env"`
	Cluster        string            `json:"cluster"`
	Namespace      string            `json:"namespace"`
	Format         string            `json:"format"`
	ReleaseID      int64             `json:"releaseId"`
	Version        int64             `json:"version"`
	Checksum       string            `json:"checksum"`
	Gray           bool              `json:"gray"`
	Configurations map[string]string `json:"configurations"`
	Redacted       []string          `json:"redacted,omitempty"`
	// Layers is set for an associated public namespace: the public layer
	// first, then this app's override. ReleaseID is then a composite id.
	Layers []Layer `json:"layers,omitempty"`
}

// ClientAuth checks a client token against the app's policy. It returns
// whether the caller may receive decrypted secrets.
func (s *Service) ClientAuth(app, env, token string) (bool, error) {
	var required bool
	err := s.DB.QueryRow(`SELECT client_auth FROM apps WHERE id = ?`, app).Scan(&required)
	if err == sql.ErrNoRows {
		return false, ErrNotFound
	}
	if err != nil {
		return false, err
	}
	ok := false
	if token != "" {
		var tApp, tEnv string
		err := s.DB.QueryRow(`SELECT app_id, env FROM tokens WHERE hash = ?`, secure.HashToken(token)).Scan(&tApp, &tEnv)
		if err == nil && tApp == app && (tEnv == "" || tEnv == env) {
			ok = true
			_, _ = s.DB.Exec(`UPDATE tokens SET last_used_at = ? WHERE hash = ?`, s.ts(), secure.HashToken(token))
		}
	}
	if required && !ok {
		return false, ErrForbidden
	}
	return ok, nil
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
	cfg, redacted, checksum, err := s.content(r, authorized)
	if err != nil {
		return nil, err
	}
	out := &ClientConfig{App: sc.App, Env: sc.Env, Cluster: r.Served, Namespace: sc.NS, Format: r.Format,
		ReleaseID: r.ID, Version: r.Version, Checksum: checksum, Gray: r.Gray, Configurations: cfg, Redacted: redacted}
	if r.Link != "" {
		out.Layers = r.Layers
	}
	s.touchLayers(sc, ci, r, false)
	return out, nil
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
		s.instances.touch(Scope{r.Link, sc.Env, pc.Cluster, sc.NS}, ci, r.pub, pc.Gray, now, watching)
	}
}

// Notification tells a client a namespace changed for it.
type Notification struct {
	Namespace string `json:"namespace"`
	ReleaseID int64  `json:"releaseId"`
	Version   int64  `json:"version"`
	Gray      bool   `json:"gray"`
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
			out = append(out, Notification{Namespace: ns, ReleaseID: r.ID, Version: r.Version, Gray: r.Gray})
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
	LastSeen  string   `json:"lastSeen"`
	seen      time.Time
	scope     Scope
}

type instanceRegistry struct {
	mu sync.Mutex
	m  map[string]*Instance
}

const instanceTTL = 5 * time.Minute

func newRegistry() *instanceRegistry { return &instanceRegistry{m: map[string]*Instance{}} }

func instKey(sc Scope, ci ClientInfo) string {
	id := ci.ID
	if id == "" {
		id = ci.IP
	}
	return sc.key() + "\x00" + id
}

func (r *instanceRegistry) touch(sc Scope, ci ClientInfo, rel *Release, gray bool, now time.Time, watching bool) {
	if ci.ID == "" && ci.IP == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	k := instKey(sc, ci)
	in := r.m[k]
	if in == nil {
		in = &Instance{ID: ci.ID, IP: ci.IP, scope: sc}
		if in.ID == "" {
			in.ID = ci.IP
		}
		r.m[k] = in
	}
	in.Labels = ci.Labels
	if rel != nil {
		in.ReleaseID, in.Version = rel.ID, rel.Version
	}
	in.Gray = gray
	in.seen = now
	in.LastSeen = now.UTC().Format(time.RFC3339)
	if watching {
		in.Watching = true
	}
}

func (r *instanceRegistry) disconnect(app, env string, ci ClientInfo) {
	r.mu.Lock()
	defer r.mu.Unlock()
	id := ci.ID
	if id == "" {
		id = ci.IP
	}
	for _, in := range r.m {
		if in.scope.App == app && in.scope.Env == env && in.ID == id {
			in.Watching = false
		}
	}
}

func (r *instanceRegistry) alive(in *Instance, now time.Time) bool {
	return in.Watching || now.Sub(in.seen) < instanceTTL
}

func (r *instanceRegistry) list(sc Scope, now time.Time) []Instance {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := []Instance{}
	for k, in := range r.m {
		if !r.alive(in, now) {
			if now.Sub(in.seen) > time.Hour {
				delete(r.m, k)
			}
			continue
		}
		if in.scope == sc {
			out = append(out, *in)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (r *instanceRegistry) count(sc Scope, now time.Time) int { return len(r.list(sc, now)) }

func (r *instanceRegistry) countGray(sc Scope, now time.Time) int {
	n := 0
	for _, in := range r.list(sc, now) {
		if in.Gray {
			n++
		}
	}
	return n
}

func (r *instanceRegistry) countOnline(apps map[string]bool, now time.Time) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	ids := map[string]bool{}
	for _, in := range r.m {
		if apps[in.scope.App] && r.alive(in, now) {
			ids[in.scope.App+"/"+in.scope.Env+"/"+in.ID] = true
		}
	}
	return len(ids)
}

// Instances lists clients currently reading a namespace.
func (s *Service) Instances(p *Principal, sc Scope) ([]Instance, error) {
	if _, err := s.checkScope(p, sc, RoleViewer); err != nil {
		return nil, err
	}
	return s.instances.list(sc, s.now()), nil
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

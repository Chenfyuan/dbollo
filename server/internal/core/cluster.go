package core

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Chenfyuan/dbollo/server/internal/push"
	"github.com/Chenfyuan/dbollo/server/internal/secure"
)

// Options tune a Service. The zero value is fine; the cluster settings only
// apply when the database is MySQL or PostgreSQL.
type Options struct {
	NodeID        string        // unique per replica; default hostname + random suffix
	Addr          string        // advertised address, shown in the console
	Version       string        // build version, shown in the console
	EventPoll     time.Duration // how often a replica reads other replicas' events (default 100ms)
	Heartbeat     time.Duration // node heartbeat and leader lease renewal (default 2s)
	LeaseTTL      time.Duration // leader lease length (default 10s)
	InstanceFlush time.Duration // how often a replica shares its client list (default 3s)
	Keyring       *Keyring      // data keys behind Cipher; rereads them and runs re-encryption

	// ClientAuth is the server-wide client auth policy; zero means new
	// apps enforce client auth and nothing is raised.
	ClientAuth AuthPolicy
	// DemoAdmin gives the first admin of an empty database the password
	// admin123 (dbollo -demo) instead of a generated one.
	DemoAdmin bool
	// LoginMaxFailures and LoginLockout override DBOLLO_LOGIN_MAX_FAILURES
	// and DBOLLO_LOGIN_LOCK_MINUTES (a negative count turns locking off).
	LoginMaxFailures int
	LoginLockout     time.Duration

	// WebhookAllow lists the addresses and CIDR ranges webhooks may reach
	// besides public addresses ("private" for all internal ranges);
	// overrides DBOLLO_WEBHOOK_ALLOW.
	WebhookAllow string

	// MetricSources are the sources metric gates may query (Prometheus);
	// see LoadMetricSources.
	MetricSources []MetricSourceConfig

	hooks hookOptions // webhook delivery timing; tests shorten it
}

func (o *Options) fill() {
	if o.NodeID == "" {
		o.NodeID = envOr("DBOLLO_NODE_ID", "")
	}
	if o.NodeID == "" {
		h, _ := os.Hostname()
		if h == "" {
			h = "node"
		}
		b := make([]byte, 3)
		_, _ = rand.Read(b)
		o.NodeID = h + "-" + hex.EncodeToString(b)
	}
	if len(o.NodeID) > 128 {
		o.NodeID = o.NodeID[:128]
	}
	if o.EventPoll <= 0 {
		o.EventPoll = envDuration("DBOLLO_EVENT_POLL", 100*time.Millisecond)
	}
	if o.Heartbeat <= 0 {
		o.Heartbeat = 2 * time.Second
	}
	if o.LeaseTTL <= 0 {
		o.LeaseTTL = 10 * time.Second
	}
	if o.InstanceFlush <= 0 {
		o.InstanceFlush = 3 * time.Second
	}
}

const (
	// a node whose heartbeat is older than this is considered gone
	nodeDeadAfter = 15 * time.Second
	// how long events are kept for replicas to catch up
	eventRetention = time.Hour
	// cluster-mode cache entries are re-read at least this often, as a
	// safety net in case a replica died between commit and broadcast
	clusterCacheTTL = 30 * time.Second
	// how far below the newest seen event a poll looks again, in case ids
	// became visible out of order
	eventLookback = 200
)

// cluster is what a replica runs next to the shared database: a heartbeat,
// the leader lease, the event poller and the instance list flusher.
type cluster struct {
	s      *Service
	opt    Options
	leader atomic.Bool
	stop   chan struct{}
	wg     sync.WaitGroup

	closeOnce sync.Once

	maxSeen  int64
	seen     map[int64]bool
	failing  bool
	received atomic.Int64
	started  int64
}

func ms(t time.Time) int64 { return t.UnixMilli() }

func envInt(k string, d int) int {
	if v, err := strconv.Atoi(os.Getenv(k)); err == nil && v > 0 {
		return v
	}
	return d
}

func envDuration(k string, d time.Duration) time.Duration {
	if v, err := time.ParseDuration(os.Getenv(k)); err == nil && v > 0 {
		return v
	}
	return d
}

func (s *Service) startCluster(opt Options) error {
	c := &cluster{s: s, opt: opt, stop: make(chan struct{}), seen: map[int64]bool{}, started: ms(time.Now())}
	if err := s.DB.QueryRow(`SELECT COALESCE(MAX(id), 0) FROM dbollo_events`).Scan(&c.maxSeen); err != nil {
		return err
	}
	s.cl = c
	s.instances.track = true
	c.heartbeat()
	c.campaign()
	c.loop(opt.EventPoll, c.pollEvents)
	c.loop(opt.Heartbeat, func() { c.heartbeat(); c.campaign() })
	c.loop(opt.InstanceFlush, c.flushInstances)
	c.loop(30*time.Second, c.housekeep)
	log.Printf("cluster: node %s joined (%s), event poll %s", opt.NodeID, s.DB.Dialect, opt.EventPoll)
	return nil
}

func (c *cluster) loop(every time.Duration, fn func()) {
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-c.stop:
				return
			case <-t.C:
				fn()
			}
		}
	}()
}

// close stops the loops and leaves the cluster cleanly: the lease is
// released so another replica takes over at once, and this node's clients
// are dropped from the shared list (they reconnect elsewhere).
func (c *cluster) close() {
	c.closeOnce.Do(c.leave)
}

func (c *cluster) leave() {
	close(c.stop)
	c.wg.Wait()
	db := c.s.DB
	_, _ = db.Exec(`UPDATE dbollo_leases SET holder = '', expires_at = 0 WHERE name = 'leader' AND holder = ?`, c.opt.NodeID)
	_, _ = db.Exec(`DELETE FROM dbollo_instances WHERE node = ?`, c.opt.NodeID)
	_, _ = db.Exec(`DELETE FROM dbollo_nodes WHERE node = ?`, c.opt.NodeID)
	c.leader.Store(false)
}

func (c *cluster) heartbeat() {
	now := ms(time.Now())
	_, err := c.s.DB.Exec(`INSERT INTO dbollo_nodes(node, addr, version, started_at, heartbeat_at, subscribers) VALUES(?,?,?,?,?,?)
		ON CONFLICT(node) DO UPDATE SET addr = excluded.addr, version = excluded.version, heartbeat_at = excluded.heartbeat_at, subscribers = excluded.subscribers`,
		c.opt.NodeID, c.opt.Addr, c.opt.Version, c.started, now, c.s.Hub.Count())
	if err != nil {
		log.Printf("cluster: heartbeat: %v", err)
	}
}

// campaign takes or renews the leader lease. Exactly one replica holds it
// at a time; it runs the scheduler and housekeeping. The lease is a row
// updated only when it is ours or has expired, so the database arbitrates.
func (c *cluster) campaign() {
	now := time.Now()
	res, err := c.s.DB.Exec(`UPDATE dbollo_leases SET holder = ?, expires_at = ? WHERE name = 'leader' AND (holder = ? OR expires_at < ?)`,
		c.opt.NodeID, ms(now.Add(c.opt.LeaseTTL)), c.opt.NodeID, ms(now))
	if err != nil {
		// cannot reach the database: step down well before the lease ends
		log.Printf("cluster: lease: %v", err)
		c.setLeader(false)
		return
	}
	n, _ := res.RowsAffected()
	c.setLeader(n == 1)
}

func (c *cluster) setLeader(v bool) {
	if c.leader.Swap(v) != v {
		if v {
			log.Printf("cluster: node %s is now the leader", c.opt.NodeID)
		} else {
			log.Printf("cluster: node %s is no longer the leader", c.opt.NodeID)
		}
	}
}

// ---------- events ----------

// emit tells the other replicas that a namespace (or a whole app, kind
// "app") changed, so they drop cached state and wake their watchers.
func (s *Service) emit(kind string, sc Scope) {
	if s.cl == nil {
		return
	}
	if _, err := s.DB.Exec(`INSERT INTO dbollo_events(node, kind, app_id, env, cluster, ns, created_at) VALUES(?,?,?,?,?,?,?)`,
		s.cl.opt.NodeID, kind, sc.App, sc.Env, sc.Cluster, sc.NS, ms(time.Now())); err != nil {
		log.Printf("cluster: emit %s %s: %v", kind, sc.key(), err)
	}
}

func (c *cluster) pollEvents() {
	from := c.maxSeen - eventLookback
	if from < 0 {
		from = 0
	}
	rows, err := c.s.DB.Query(`SELECT id, node, kind, app_id, env, cluster, ns FROM dbollo_events WHERE id > ? ORDER BY id LIMIT 2000`, from)
	if err != nil {
		if !c.failing {
			log.Printf("cluster: reading events: %v", err)
		}
		c.failing = true
		return
	}
	type ev struct {
		id               int64
		node, kind       string
		app, env, cl, ns string
	}
	var evs []ev
	for rows.Next() {
		var e ev
		if err := rows.Scan(&e.id, &e.node, &e.kind, &e.app, &e.env, &e.cl, &e.ns); err == nil {
			evs = append(evs, e)
		}
	}
	err = rows.Close()
	if err != nil {
		c.failing = true
		return
	}
	if c.failing {
		// we may have missed events while the database was unreachable:
		// forget everything cached and let every watcher re-check
		c.failing = false
		log.Printf("cluster: database reachable again, resyncing watchers")
		c.s.dropAllCache()
		c.s.Hub.PublishAll("resync")
	}
	for _, e := range evs {
		if c.seen[e.id] {
			continue
		}
		c.seen[e.id] = true
		if e.id > c.maxSeen {
			c.maxSeen = e.id
		}
		if e.node == c.opt.NodeID {
			continue
		}
		c.received.Add(1)
		sc := Scope{e.app, e.env, e.cl, e.ns}
		if e.kind == "app" {
			c.s.dropAppCache(e.app)
			continue
		}
		c.s.dropCache(sc.key())
		n := c.s.Hub.Publish(push.Event{Key: sc.key(), App: e.app, Env: e.env, Cluster: e.cl, Namespace: e.ns, Kind: e.kind})
		c.s.Metrics.PushesSent.Add(int64(n))
	}
	floor := c.maxSeen - eventLookback
	for id := range c.seen {
		if id <= floor {
			delete(c.seen, id)
		}
	}
}

// ---------- housekeeping (leader only) ----------

func (c *cluster) housekeep() {
	if !c.leader.Load() {
		return
	}
	db := c.s.DB
	now := time.Now()
	_, _ = db.Exec(`DELETE FROM dbollo_events WHERE created_at < ?`, ms(now.Add(-eventRetention)))
	_, _ = db.Exec(`DELETE FROM dbollo_nodes WHERE heartbeat_at < ?`, ms(now.Add(-time.Hour)))
	_, _ = db.Exec(`DELETE FROM dbollo_instances WHERE seen_at < ? AND node NOT IN (SELECT node FROM dbollo_nodes WHERE heartbeat_at >= ?)`,
		ms(now.Add(-time.Hour)), ms(now.Add(-nodeDeadAfter)))
	c.s.recoverSchedules(now.Add(-2 * time.Minute))
}

// ---------- shared instance list ----------

type instRow struct {
	node string
	in   Instance
}

func (c *cluster) flushInstances() {
	up, gone := c.s.instances.drain()
	db := c.s.DB
	for len(up) > 0 {
		n := min(len(up), 100)
		batch := up[:n]
		up = up[n:]
		q := strings.Builder{}
		q.WriteString(`INSERT INTO dbollo_instances(node, app_id, env, cluster, ns, inst_id, ip, labels, release_id, version, gray, watching, anon, seen_at) VALUES`)
		args := make([]any, 0, n*14)
		for i, in := range batch {
			if i > 0 {
				q.WriteString(",")
			}
			q.WriteString("(?,?,?,?,?,?,?,?,?,?,?,?,?,?)")
			lb, _ := json.Marshal(in.Labels)
			args = append(args, c.opt.NodeID, in.scope.App, in.scope.Env, in.scope.Cluster, in.scope.NS, clip(in.ID, 128), clip(in.IP, 64),
				string(lb), in.ReleaseID, in.Version, in.Gray, in.Watching, in.Anonymous, ms(in.seen))
		}
		q.WriteString(` ON CONFLICT(app_id, env, cluster, ns, inst_id, node) DO UPDATE SET ip = excluded.ip, labels = excluded.labels,
			release_id = excluded.release_id, version = excluded.version, gray = excluded.gray, watching = excluded.watching, anon = excluded.anon, seen_at = excluded.seen_at`)
		if _, err := db.Exec(q.String(), args...); err != nil {
			log.Printf("cluster: sharing instances: %v", err)
			c.s.instances.redirty(batch)
		}
	}
	for _, in := range gone {
		_, _ = db.Exec(`DELETE FROM dbollo_instances WHERE node = ? AND app_id = ? AND env = ? AND cluster = ? AND ns = ? AND inst_id = ?`,
			c.opt.NodeID, in.scope.App, in.scope.Env, in.scope.Cluster, in.scope.NS, clip(in.ID, 128))
	}
}

func clip(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// remoteInstances returns live instances recorded by other replicas for
// the given apps (and, if sc is set, only that namespace).
func (c *cluster) remoteInstances(apps []string, sc *Scope, now time.Time) []instRow {
	q := `SELECT i.node, i.app_id, i.env, i.cluster, i.ns, i.inst_id, i.ip, i.labels, i.release_id, i.version, i.gray, i.watching, i.anon, i.seen_at,
		COALESCE(n.heartbeat_at, 0) FROM dbollo_instances i LEFT JOIN dbollo_nodes n ON n.node = i.node WHERE i.node <> ?`
	args := []any{c.opt.NodeID}
	if sc != nil {
		q += ` AND i.app_id = ? AND i.env = ? AND i.cluster = ? AND i.ns = ?`
		args = append(args, sc.App, sc.Env, sc.Cluster, sc.NS)
	} else {
		if len(apps) == 0 {
			return nil
		}
		q += ` AND i.app_id IN (` + placeholders(len(apps)) + `)`
		for _, a := range apps {
			args = append(args, a)
		}
	}
	q += ` AND (i.seen_at >= ? OR i.watching = 1)`
	args = append(args, ms(now.Add(-instanceTTL)))
	rows, err := c.s.DB.Query(q, args...)
	if err != nil {
		log.Printf("cluster: reading instances: %v", err)
		return nil
	}
	defer rows.Close()
	alive := ms(time.Now().Add(-nodeDeadAfter))
	var out []instRow
	for rows.Next() {
		var r instRow
		var labels string
		var seen, hb int64
		if err := rows.Scan(&r.node, &r.in.scope.App, &r.in.scope.Env, &r.in.scope.Cluster, &r.in.scope.NS, &r.in.ID, &r.in.IP, &labels,
			&r.in.ReleaseID, &r.in.Version, &r.in.Gray, &r.in.Watching, &r.in.Anonymous, &seen, &hb); err != nil {
			continue
		}
		_ = json.Unmarshal([]byte(labels), &r.in.Labels)
		r.in.seen = time.UnixMilli(seen)
		r.in.LastSeen = r.in.seen.UTC().Format(time.RFC3339)
		if hb < alive {
			// the replica holding the stream is gone; the client will
			// reconnect elsewhere, so only recent activity keeps it listed
			r.in.Watching = false
			if now.Sub(r.in.seen) >= instanceTTL {
				continue
			}
		}
		out = append(out, r)
	}
	return out
}

// mergeInstances combines this replica's view with the others': one entry
// per client, the most recent wins and it counts as streaming if any live
// replica streams to it.
func mergeInstances(local []Instance, remote []instRow) []Instance {
	by := map[string]*Instance{}
	var order []string
	add := func(in Instance) {
		k := in.scope.key() + "\x00" + in.ID
		cur := by[k]
		if cur == nil {
			cp := in
			by[k] = &cp
			order = append(order, k)
			return
		}
		watching := cur.Watching || in.Watching
		if in.seen.After(cur.seen) {
			*cur = in
		}
		cur.Watching = watching
	}
	for _, in := range local {
		add(in)
	}
	for _, r := range remote {
		add(r.in)
	}
	out := make([]Instance, 0, len(order))
	for _, k := range order {
		out = append(out, *by[k])
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (s *Service) listInstances(sc Scope) []Instance {
	now := s.now()
	local := s.instances.list(sc, now)
	if s.cl == nil {
		return local
	}
	return mergeInstances(local, s.cl.remoteInstances(nil, &sc, now))
}

func (s *Service) countOnline(apps map[string]bool) int {
	now := s.now()
	if s.cl == nil {
		return s.instances.countOnline(apps, now)
	}
	ids := make([]string, 0, len(apps))
	for a := range apps {
		ids = append(ids, a)
	}
	all := mergeInstances(s.instances.all(apps, now), s.cl.remoteInstances(ids, nil, now))
	seen := map[string]bool{}
	for _, in := range all {
		seen[in.scope.App+"/"+in.scope.Env+"/"+in.ID] = true
	}
	return len(seen)
}

// ---------- console view ----------

// Node is one replica as the console shows it.
type Node struct {
	ID          string `json:"id"`
	Addr        string `json:"addr"`
	Version     string `json:"version"`
	StartedAt   string `json:"startedAt"`
	HeartbeatAt string `json:"heartbeatAt"`
	Alive       bool   `json:"alive"`
	Leader      bool   `json:"leader"`
	Self        bool   `json:"self"`
	Watchers    int    `json:"watchers"`
}

// ClusterInfo describes how this deployment is run.
type ClusterInfo struct {
	Mode     string `json:"mode"`     // "standalone" or "cluster"
	Database string `json:"database"` // sqlite, mysql, postgres
	Node     string `json:"node"`
	Nodes    []Node `json:"nodes"`
}

// Cluster lists the replicas sharing this database (admins only).
func (s *Service) Cluster(p *Principal) (*ClusterInfo, error) {
	if !p.Admin {
		return nil, ErrForbidden
	}
	ci := &ClusterInfo{Mode: "standalone", Database: s.DB.Dialect.String(), Nodes: []Node{}}
	if s.cl == nil {
		ci.Node = "local"
		ci.Nodes = append(ci.Nodes, Node{ID: "local", Alive: true, Leader: true, Self: true, Watchers: s.Hub.Count()})
		return ci, nil
	}
	ci.Mode, ci.Node = "cluster", s.cl.opt.NodeID
	var holder string
	var exp int64
	_ = s.DB.QueryRow(`SELECT holder, expires_at FROM dbollo_leases WHERE name = 'leader'`).Scan(&holder, &exp)
	now := time.Now()
	if exp < ms(now) {
		holder = ""
	}
	rows, err := s.DB.Query(`SELECT node, addr, version, started_at, heartbeat_at, subscribers FROM dbollo_nodes ORDER BY started_at, node`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var n Node
		var st, hb int64
		if err := rows.Scan(&n.ID, &n.Addr, &n.Version, &st, &hb, &n.Watchers); err != nil {
			return nil, err
		}
		n.StartedAt = time.UnixMilli(st).UTC().Format(time.RFC3339)
		n.HeartbeatAt = time.UnixMilli(hb).UTC().Format(time.RFC3339)
		n.Alive = now.Sub(time.UnixMilli(hb)) < nodeDeadAfter
		n.Leader = n.ID == holder
		n.Self = n.ID == s.cl.opt.NodeID
		if n.Self {
			n.Watchers = s.Hub.Count()
		}
		ci.Nodes = append(ci.Nodes, n)
	}
	return ci, rows.Err()
}

// IsLeader reports whether this replica runs the scheduler (always true
// for a standalone node).
func (s *Service) IsLeader() bool { return s.cl == nil || s.cl.leader.Load() }

// NodeID is this replica's id ("local" when standalone).
func (s *Service) NodeID() string {
	if s.cl == nil {
		return "local"
	}
	return s.cl.opt.NodeID
}

// EventsReceived counts change events received from other replicas.
func (s *Service) EventsReceived() int64 {
	if s.cl == nil {
		return 0
	}
	return s.cl.received.Load()
}

func (s *Service) countGray(sc Scope) int {
	n := 0
	for _, in := range s.listInstances(sc) {
		if in.Gray {
			n++
		}
	}
	return n
}

// ErrKeyMismatch means this replica's master key differs from the one the
// shared database was set up with.
var ErrKeyMismatch = errors.New("master key does not match the one this database was set up with; every replica needs the same DBOLLO_MASTER_KEY")

func (s *Service) checkMasterKey() error {
	want := s.Cipher.KeyCheck()
	var got string
	err := s.DB.QueryRow(`SELECT v FROM dbollo_meta WHERE k = 'key_check'`).Scan(&got)
	if errors.Is(err, sql.ErrNoRows) {
		_, err = s.DB.Exec(`INSERT INTO dbollo_meta(k, v) VALUES('key_check', ?)`, want)
		return err
	}
	if err != nil {
		return err
	}
	if got != want {
		if want == secure.KeyringCheck {
			// data keys now live in the keyring (a new database, or the
			// first rotation of an upgraded one): record it, so replicas
			// too old to read the keyring refuse to start
			_, err = s.DB.Exec(`UPDATE dbollo_meta SET v = ? WHERE k = 'key_check'`, want)
			return err
		}
		return ErrKeyMismatch
	}
	return nil
}

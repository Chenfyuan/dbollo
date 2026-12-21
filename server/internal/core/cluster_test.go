package core

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/Chenfyuan/dbollo/server/internal/secure"
	"github.com/Chenfyuan/dbollo/server/internal/testdb"
)

// These tests run several replicas in one process against one MySQL or
// PostgreSQL database (set DBOLLO_TEST_DB). On SQLite they are skipped.

func needCluster(t *testing.T) {
	t.Helper()
	if testdb.Kind() == "sqlite" {
		t.Skip("set DBOLLO_TEST_DB to a MySQL or PostgreSQL server to run cluster tests")
	}
}

func testKey(b byte) *secure.Cipher {
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i) + b
	}
	c, _ := secure.NewCipher(key)
	return c
}

var fastCluster = Options{EventPoll: 20 * time.Millisecond, Heartbeat: 150 * time.Millisecond, LeaseTTL: 900 * time.Millisecond, InstanceFlush: 100 * time.Millisecond}

func newNode(t *testing.T, dsn, id string) *Service {
	t.Helper()
	db, err := Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	opt := fastCluster
	opt.NodeID = id
	s, err := NewWithOptions(db, testKey(0), opt)
	if err != nil {
		db.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close(context.Background()); db.Close() })
	return s
}

func nodes(t *testing.T, n int) []*Service {
	dsn := testdb.DSN(t)
	out := make([]*Service, n)
	for i := range out {
		out[i] = newNode(t, dsn, fmt.Sprintf("n%d", i+1))
	}
	return out
}

func eventually(t *testing.T, within time.Duration, what string, ok func() bool) {
	t.Helper()
	end := time.Now().Add(within)
	for time.Now().Before(end) {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestClusterPushCrossesReplicas(t *testing.T) {
	needCluster(t)
	ns := nodes(t, 3)
	a, b, c := ns[0], ns[1], ns[2]
	admin, err := a.Login("admin", "admin123")
	must(t, err)
	_, err = a.CreateApp(admin, App{ID: "shop"})
	must(t, err)
	sc := Scope{"shop", "DEV", "default", "application"}

	must(t, a.SetItem(admin, sc, ItemInput{Key: "k", Value: str("v0")}))
	_, err = a.Publish(admin, sc, PublishInput{})
	must(t, err)
	// warm b's cache so we also prove it gets invalidated
	cfg, err := b.FetchConfig(sc, ClientInfo{ID: "pod-1"}, false)
	must(t, err)
	if cfg.Configurations["k"] != "v0" {
		t.Fatalf("b reads %v", cfg.Configurations)
	}
	time.Sleep(100 * time.Millisecond) // let the first release's event pass
	subB := b.Hub.Subscribe(b.WatchKeys("shop", "DEV", "default", []string{"application"}))
	defer subB.Close()
	subC := c.Hub.Subscribe(c.WatchKeys("shop", "DEV", "default", []string{"application"}))
	defer subC.Close()

	must(t, a.SetItem(admin, sc, ItemInput{Key: "k", Value: str("v1")}))
	start := time.Now()
	_, err = a.Publish(admin, sc, PublishInput{})
	must(t, err)
	for _, sub := range []chan bool{wait(subB.C), wait(subC.C)} {
		select {
		case <-sub:
		case <-time.After(3 * time.Second):
			t.Fatal("other replica's watcher was not woken")
		}
	}
	t.Logf("cross-replica wake-up after %s", time.Since(start))
	cfg, err = b.FetchConfig(sc, ClientInfo{ID: "pod-1"}, false)
	must(t, err)
	if cfg.Configurations["k"] != "v1" {
		t.Fatalf("replica b serves stale config: %v", cfg.Configurations)
	}

	// an app-wide change (namespace created on a) reaches b's cache too
	must(t, a.CreateNamespace(admin, Namespace{App: "shop", Name: "rules", Format: "properties"}))
	rs := Scope{"shop", "DEV", "default", "rules"}
	must(t, a.SetItem(admin, rs, ItemInput{Key: "r", Value: str("1")}))
	_, err = a.Publish(admin, rs, PublishInput{})
	must(t, err)
	eventually(t, 3*time.Second, "new namespace visible on b", func() bool {
		cfg, err := b.FetchConfig(rs, ClientInfo{}, false)
		return err == nil && cfg.Configurations["r"] == "1"
	})
}

func wait[T any](ch <-chan T) chan bool {
	done := make(chan bool, 1)
	go func() { <-ch; done <- true }()
	return done
}

func TestClusterSharedInstances(t *testing.T) {
	needCluster(t)
	ns := nodes(t, 2)
	a, b := ns[0], ns[1]
	admin, _ := a.Login("admin", "admin123")
	_, err := a.CreateApp(admin, App{ID: "shop"})
	must(t, err)
	sc := Scope{"shop", "DEV", "default", "application"}
	must(t, a.SetItem(admin, sc, ItemInput{Key: "k", Value: str("v")}))
	_, err = a.Publish(admin, sc, PublishInput{})
	must(t, err)
	// pod-on-b streams from b (a long poll or SSE watch marks it watching)
	// and has no client token
	_, err = b.Changed("shop", "DEV", "default", ClientInfo{ID: "pod-on-b", IP: "10.0.0.2", Anonymous: true}, map[string]int64{"application": 0})
	must(t, err)
	_, err = a.FetchConfig(sc, ClientInfo{ID: "pod-on-a", IP: "10.0.0.1"}, false)
	must(t, err)
	eventually(t, 3*time.Second, "both clients listed on a", func() bool {
		in, err := a.Instances(admin, sc)
		return err == nil && len(in) == 2
	})
	in, _ := a.Instances(admin, sc)
	for _, x := range in {
		if x.ID == "pod-on-b" && (!x.Watching || !x.Anonymous) {
			t.Fatalf("streaming tokenless client on b not shown as watching and anonymous: %+v", x)
		}
		if x.ID == "pod-on-a" && x.Anonymous {
			t.Fatalf("pod-on-a has a token: %+v", x)
		}
	}
	o, err := a.Overview(admin)
	must(t, err)
	if o.OnlineInstances != 2 || o.AnonymousInstances != 1 {
		t.Fatalf("overview counts %d online, %d anonymous; want 2 and 1", o.OnlineInstances, o.AnonymousInstances)
	}
	if app, _ := a.GetApp(admin, "shop"); app.AnonymousClients != 1 {
		t.Fatalf("app on a counts %d anonymous clients, want 1", app.AnonymousClients)
	}
	// b goes away: its streaming client is no longer shown as watching,
	// but stays listed as recently seen
	b.Close(context.Background())
	in, _ = a.Instances(admin, sc)
	if len(in) != 1 || in[0].ID != "pod-on-a" {
		t.Fatalf("after b left, a lists %+v", in)
	}
	ci, err := a.Cluster(admin)
	must(t, err)
	if ci.Mode != "cluster" || len(ci.Nodes) != 1 || !ci.Nodes[0].Self {
		t.Fatalf("cluster info %+v", ci)
	}
}

// crash stops a replica's loops without the clean goodbye, as if the
// process was killed.
func (c *cluster) crash() {
	c.closeOnce.Do(func() {
		close(c.stop)
		c.wg.Wait()
		c.leader.Store(false)
	})
}

func TestClusterOneLeaderAndFailover(t *testing.T) {
	needCluster(t)
	ns := nodes(t, 3)
	gone := map[*Service]bool{}
	leaders := func() []*Service {
		var l []*Service
		for _, s := range ns {
			if !gone[s] && s.cl.leader.Load() {
				l = append(l, s)
			}
		}
		return l
	}
	eventually(t, 3*time.Second, "a leader", func() bool { return len(leaders()) == 1 })
	// a stopped leader hands over at once
	first := leaders()[0]
	gone[first] = true
	start := time.Now()
	first.cl.close()
	eventually(t, 3*time.Second, "a new leader after a clean stop", func() bool { return len(leaders()) == 1 })
	t.Logf("clean handover after %s", time.Since(start))
	// a killed leader is replaced once its lease runs out
	second := leaders()[0]
	gone[second] = true
	start = time.Now()
	second.cl.crash()
	eventually(t, 5*time.Second, "a new leader after a crash", func() bool { return len(leaders()) == 1 })
	if d := time.Since(start); d < fastCluster.LeaseTTL/2 {
		t.Fatalf("took over after %s, before the old lease ended", d)
	}
	t.Logf("takeover after crash in %s (lease %s)", time.Since(start), fastCluster.LeaseTTL)
}

func TestClusterScheduleRunsOnce(t *testing.T) {
	needCluster(t)
	ns := nodes(t, 3)
	a := ns[0]
	admin, _ := a.Login("admin", "admin123")
	_, err := a.CreateApp(admin, App{ID: "shop"})
	must(t, err)
	sc := Scope{"shop", "DEV", "default", "application"}
	var ids []int64
	for i := 0; i < 5; i++ {
		x := Scope{"shop", "DEV", "default", "application"}
		if i > 0 {
			name := fmt.Sprintf("ns%d", i)
			must(t, a.CreateNamespace(admin, Namespace{App: "shop", Name: name, Format: "properties"}))
			x.NS = name
		}
		must(t, a.SetItem(admin, x, ItemInput{Key: "k", Value: str("scheduled")}))
		res, err := a.Publish(admin, x, PublishInput{ScheduleAt: time.Now().Add(time.Hour).Format(time.RFC3339)})
		must(t, err)
		ids = append(ids, res.Schedule.ID)
	}
	// make them due now
	_, err = a.DB.Exec(`UPDATE schedules SET run_at = ?`, time.Now().Add(-time.Second).UTC().Format(time.RFC3339))
	must(t, err)
	for _, s := range ns {
		s.StartScheduler(20 * time.Millisecond)
	}
	eventually(t, 5*time.Second, "schedules done", func() bool {
		for _, id := range ids {
			x, err := a.GetSchedule(admin, id)
			if err != nil || x.Status != "done" {
				return false
			}
		}
		return true
	})
	var n int
	must(t, a.DB.QueryRow(`SELECT COUNT(*) FROM releases WHERE app_id = 'shop'`).Scan(&n))
	if n != 5 {
		t.Fatalf("%d releases for 5 schedules", n)
	}
	cfg, err := ns[2].FetchConfig(sc, ClientInfo{}, false)
	must(t, err)
	if cfg.Configurations["k"] != "scheduled" {
		t.Fatalf("scheduled content %v", cfg.Configurations)
	}
}

func TestClusterStaleScheduleRecovered(t *testing.T) {
	needCluster(t)
	ns := nodes(t, 1)
	a := ns[0]
	admin, _ := a.Login("admin", "admin123")
	_, err := a.CreateApp(admin, App{ID: "shop"})
	must(t, err)
	sc := Scope{"shop", "DEV", "default", "application"}
	must(t, a.SetItem(admin, sc, ItemInput{Key: "k", Value: str("x")}))
	res, err := a.Publish(admin, sc, PublishInput{ScheduleAt: time.Now().Add(time.Hour).Format(time.RFC3339)})
	must(t, err)
	// a replica claimed it and died before finishing
	_, err = a.DB.Exec(`UPDATE schedules SET status = 'running', run_at = ?, updated_at = ?`,
		time.Now().Add(-time.Hour).UTC().Format(time.RFC3339), time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano))
	must(t, err)
	a.recoverSchedules(time.Now().Add(-2 * time.Minute))
	if n := a.RunDue(time.Now()); n != 1 {
		t.Fatalf("recovered schedule not run (%d)", n)
	}
	x, _ := a.GetSchedule(admin, res.Schedule.ID)
	if x.Status != "done" {
		t.Fatalf("status %s", x.Status)
	}
}

func TestClusterConcurrentStartAndWrites(t *testing.T) {
	needCluster(t)
	dsn := testdb.DSN(t)
	// replicas starting together on an empty database migrate once
	ns := make([]*Service, 4)
	var wg sync.WaitGroup
	errs := make(chan error, len(ns))
	var mu sync.Mutex
	for i := range ns {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			db, err := Open(dsn)
			if err != nil {
				errs <- err
				return
			}
			opt := fastCluster
			opt.NodeID = fmt.Sprintf("n%d", i)
			s, err := NewWithOptions(db, testKey(0), opt)
			if err != nil {
				db.Close()
				errs <- err
				return
			}
			mu.Lock()
			ns[i] = s
			mu.Unlock()
			t.Cleanup(func() { s.Close(context.Background()); db.Close() })
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	var users, envs int
	must(t, ns[0].DB.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&users))
	must(t, ns[0].DB.QueryRow(`SELECT COUNT(*) FROM envs`).Scan(&envs))
	if users != 1 || envs != 4 {
		t.Fatalf("bootstrap ran more than once: %d users, %d envs", users, envs)
	}

	admin, _ := ns[0].Login("admin", "admin123")
	_, err := ns[0].CreateApp(admin, App{ID: "shop"})
	must(t, err)
	sc := Scope{"shop", "DEV", "default", "application"}
	// every replica edits and publishes the same namespace at once
	wg = sync.WaitGroup{}
	fail := make(chan error, 40)
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			s := ns[i%len(ns)]
			p, err := s.Login("admin", "admin123")
			if err == nil {
				err = s.SetItem(p, sc, ItemInput{Key: fmt.Sprintf("k%d", i), Value: str("v")})
			}
			if err == nil {
				_, err = s.Publish(p, sc, PublishInput{})
				// another replica's publish may already have shipped this edit
				var ce *ConflictError
				if errors.As(err, &ce) {
					err = nil
				}
			}
			if err != nil {
				fail <- err
			}
		}(i)
	}
	wg.Wait()
	close(fail)
	for err := range fail {
		t.Fatal(err)
	}
	rs, err := ns[1].Releases(admin, sc, 100)
	must(t, err)
	seen := map[int64]bool{}
	for _, r := range rs {
		if seen[r.Version] {
			t.Fatalf("duplicate release version %d", r.Version)
		}
		seen[r.Version] = true
	}
	if len(rs) == 0 || len(rs) > 40 {
		t.Fatalf("%d releases, want 1..40", len(rs))
	}
	cfg, err := ns[3].FetchConfig(sc, ClientInfo{}, false)
	must(t, err)
	if len(cfg.Configurations) != 40 {
		t.Fatalf("final config has %d keys", len(cfg.Configurations))
	}
}

func TestClusterKeyMismatch(t *testing.T) {
	needCluster(t)
	dsn := testdb.DSN(t)
	newNode(t, dsn, "n1")
	db, err := Open(dsn)
	must(t, err)
	defer db.Close()
	if _, err := NewWithOptions(db, testKey(7), fastCluster); err != ErrKeyMismatch {
		t.Fatalf("want key mismatch, got %v", err)
	}
}

func TestClusterServesCacheWhenDatabaseDown(t *testing.T) {
	needCluster(t)
	dsn := testdb.DSN(t)
	a := newNode(t, dsn, "n1")
	admin, err := a.Login("admin", "admin123")
	must(t, err)
	_, err = a.CreateApp(admin, App{ID: "shop"})
	must(t, err)
	sc := Scope{"shop", "DEV", "default", "application"}
	must(t, a.SetItem(admin, sc, ItemInput{Key: "k", Value: str("v1")}))
	_, err = a.Publish(admin, sc, PublishInput{})
	must(t, err)

	db, err := Open(dsn)
	must(t, err)
	opt := fastCluster
	opt.NodeID = "n2"
	b, err := NewWithOptions(db, testKey(0), opt)
	must(t, err)
	defer b.Close(context.Background())
	if _, err := b.FetchConfig(sc, ClientInfo{ID: "pod-1"}, false); err != nil {
		t.Fatal(err)
	}
	// the database goes away and the cached entry is past its TTL
	db.Close()
	v, _ := b.cache.Load(sc.key())
	v.(*nsCache).loadedAt = time.Now().Add(-time.Hour)

	cfg, err := b.FetchConfig(sc, ClientInfo{ID: "pod-1"}, false)
	if err != nil {
		t.Fatalf("fetch with the database down: %v", err)
	}
	if cfg.Configurations["k"] != "v1" {
		t.Fatalf("got %v", cfg.Configurations)
	}
	// an unknown namespace is still an error, not a stale answer
	if _, err := b.FetchConfig(Scope{"shop", "DEV", "default", "nope"}, ClientInfo{}, false); err == nil {
		t.Fatal("unknown namespace served while the database is down")
	}
}

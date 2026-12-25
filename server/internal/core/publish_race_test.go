package core

import (
	"errors"
	"fmt"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/Chenfyuan/dbollo/server/internal/testdb"
)

// These tests interleave two writers at the exact point where an
// operation has made its checks but not yet opened its transaction. On
// MySQL and PostgreSQL the writers are two replicas sharing the database;
// on SQLite they are two requests running at once in one process, which
// races the same way.

func twoWriters(t *testing.T) (a, b *Service, admin *Principal) {
	t.Helper()
	if testdb.Kind() == "sqlite" {
		s, admin := newTestService(t)
		return s, s, admin
	}
	ns := nodes(t, 2)
	admin, err := ns[0].Login("admin", "admin123")
	must(t, err)
	return ns[0], ns[1], admin
}

// pause stops the first caller that reaches point until release is
// called. Install it before starting the goroutines that use s.
type pause struct {
	reached, done chan struct{}
	once          sync.Once
}

func pauseAt(s *Service, point string) *pause {
	p := &pause{reached: make(chan struct{}), done: make(chan struct{})}
	s.hook = func(at string) {
		if at != point {
			return
		}
		first := false
		p.once.Do(func() { first = true })
		if first {
			close(p.reached)
			<-p.done
		}
	}
	return p
}

func (p *pause) wait(t *testing.T) {
	t.Helper()
	select {
	case <-p.reached:
	case <-time.After(10 * time.Second):
		t.Fatal("pause point never reached")
	}
}

func (p *pause) release() { close(p.done) }

func run(f func() error) chan error {
	ch := make(chan error, 1)
	go func() { ch <- f() }()
	return ch
}

// live reads the namespace's current release straight from the database,
// so a replica's cache that has not caught up yet cannot hide a problem.
func live(t *testing.T, s *Service, sc Scope) map[string]string {
	t.Helper()
	head, err := s.headRelease(s.DB, sc)
	must(t, err)
	if head == nil {
		return map[string]string{}
	}
	m, err := s.plainMap(head.Content, head.Secrets)
	must(t, err)
	return m
}

func isConflict(err error) bool {
	var ce *ConflictError
	return errors.As(err, &ce)
}

// releasesOf lists a namespace's releases oldest first.
func releasesOf(t *testing.T, s *Service, p *Principal, sc Scope) []Release {
	t.Helper()
	rs, err := s.Releases(p, sc, 1000)
	must(t, err)
	sort.Slice(rs, func(i, j int) bool { return rs[i].ID < rs[j].ID })
	for i := 1; i < len(rs); i++ {
		if rs[i].Version <= rs[i-1].Version {
			t.Fatalf("release #%d has v%d after v%d: versions must go up in release order", rs[i].ID, rs[i].Version, rs[i-1].Version)
		}
	}
	return rs
}

// A publish that read the draft before another writer published a newer
// one must not put the older draft live.
func TestPublishRaceKeepsNewerEdit(t *testing.T) {
	a, b, admin := twoWriters(t)
	_, err := a.CreateApp(admin, App{ID: "shop"})
	must(t, err)
	sc := Scope{"shop", "DEV", "default", "application"}
	must(t, a.SetItem(admin, sc, ItemInput{Key: "k1", Value: str("1")}))

	gate := pauseAt(a, "publish")
	slow := run(func() error { _, err := a.Publish(admin, sc, PublishInput{Title: "slow"}); return err })
	gate.wait(t)
	// meanwhile another writer edits and publishes
	must(t, b.SetItem(admin, sc, ItemInput{Key: "k2", Value: str("2")}))
	_, err = b.Publish(admin, sc, PublishInput{Title: "fast"})
	must(t, err)
	gate.release()
	if err := <-slow; err != nil && !isConflict(err) {
		t.Fatal(err)
	}

	if cfg := live(t, b, sc); cfg["k1"] != "1" || cfg["k2"] != "2" {
		t.Fatalf("live config lost an edit: %v", cfg)
	}
	releasesOf(t, b, admin, sc)
}

// Every edit made before a publish succeeds ends up live, however many
// writers publish the same namespace at once.
func TestConcurrentPublishesKeepEveryEdit(t *testing.T) {
	a, b, admin := twoWriters(t)
	_, err := a.CreateApp(admin, App{ID: "shop"})
	must(t, err)
	sc := Scope{"shop", "DEV", "default", "application"}
	const n = 30
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			s := a
			if i%2 == 1 {
				s = b
			}
			err := s.SetItem(admin, sc, ItemInput{Key: fmt.Sprintf("k%d", i), Value: str("v")})
			if err == nil {
				_, err = s.Publish(admin, sc, PublishInput{})
				if isConflict(err) { // someone else already shipped this edit
					err = nil
				}
			}
			if err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if cfg := live(t, a, sc); len(cfg) != n {
		t.Fatalf("live config has %d of %d keys", len(cfg), n)
	}
	releasesOf(t, a, admin, sc)
}

// Two reviewers approving the same request at once publish it once.
func TestApproveRaceReleasesOnce(t *testing.T) {
	a, b, admin := twoWriters(t)
	_, err := a.CreateApp(admin, App{ID: "risk"})
	must(t, err)
	dev := addUser(t, a, admin, "dev")
	lead1 := addUser(t, a, admin, "lead1")
	addUser(t, a, admin, "lead2")
	must(t, a.SetMember(admin, "risk", "dev", RoleEditor))
	must(t, a.SetMember(admin, "risk", "lead1", RoleOwner))
	must(t, a.SetMember(admin, "risk", "lead2", RoleOwner))
	must(t, a.UpdateNamespace(admin, Namespace{App: "risk", Name: "application", RequireApproval: true}))
	sc := Scope{"risk", "DEV", "default", "application"}
	must(t, a.SetItem(dev, sc, ItemInput{Key: "limit", Value: str("100")}))
	res, err := a.Publish(dev, sc, PublishInput{})
	must(t, err)
	lead2, err := b.Login("lead2", "secret123")
	must(t, err)

	gate := pauseAt(a, "approve")
	slow := run(func() error { _, err := a.Approve(lead1, res.Request.ID, ApproveInput{}); return err })
	gate.wait(t)
	_, err = b.Approve(lead2, res.Request.ID, ApproveInput{})
	must(t, err)
	gate.release()
	if err := <-slow; !isConflict(err) {
		t.Fatalf("second approval: %v, want a conflict", err)
	}
	if rs := releasesOf(t, b, admin, sc); len(rs) != 1 {
		t.Fatalf("%d releases, want 1", len(rs))
	}
	req, err := b.GetRequest(admin, res.Request.ID)
	must(t, err)
	if req.Status != "approved" || req.Reviewer != "lead2" || req.ReleaseID == nil {
		t.Fatalf("request after approvals %+v", req)
	}
}

// A schedule that checked "nothing was published since I was scheduled"
// must not overwrite a release made right after that check.
func TestScheduleRaceDoesNotOverwritePublish(t *testing.T) {
	a, b, admin := twoWriters(t)
	_, err := a.CreateApp(admin, App{ID: "shop"})
	must(t, err)
	sc := Scope{"shop", "DEV", "default", "application"}
	must(t, a.SetItem(admin, sc, ItemInput{Key: "k", Value: str("scheduled")}))
	res, err := a.Publish(admin, sc, PublishInput{ScheduleAt: time.Now().Add(time.Hour).Format(time.RFC3339)})
	must(t, err)

	gate := pauseAt(a, "schedule")
	slow := run(func() error { a.RunDue(time.Now().Add(2 * time.Hour)); return nil })
	gate.wait(t)
	must(t, b.SetItem(admin, sc, ItemInput{Key: "k", Value: str("manual")}))
	_, err = b.Publish(admin, sc, PublishInput{})
	must(t, err)
	gate.release()
	must(t, <-slow)

	if k := live(t, b, sc)["k"]; k != "manual" {
		t.Fatalf("schedule overwrote the newer release: k=%q", k)
	}
	x, err := b.GetSchedule(admin, res.Schedule.ID)
	must(t, err)
	if x.Status != "stale" {
		t.Fatalf("schedule status %q, want stale", x.Status)
	}
	if rs := releasesOf(t, b, admin, sc); len(rs) != 1 {
		t.Fatalf("%d releases, want 1", len(rs))
	}
}

// Promoting a gray that another writer replaced meanwhile must not put
// the replaced gray content live.
func TestPromoteRaceUsesCurrentGray(t *testing.T) {
	a, b, admin := twoWriters(t)
	_, err := a.CreateApp(admin, App{ID: "shop"})
	must(t, err)
	sc := Scope{"shop", "DEV", "default", "application"}
	must(t, a.SetItem(admin, sc, ItemInput{Key: "algo", Value: str("v1")}))
	_, err = a.Publish(admin, sc, PublishInput{})
	must(t, err)
	must(t, a.SetItem(admin, sc, ItemInput{Key: "algo", Value: str("gray1")}))
	_, err = a.Publish(admin, sc, PublishInput{Gray: &GrayRules{Percent: 10}})
	must(t, err)

	gate := pauseAt(a, "promote")
	slow := run(func() error { _, err := a.PromoteGray(admin, sc, Override{}); return err })
	gate.wait(t)
	// the gray is republished with a fix, then promoted
	must(t, b.SetItem(admin, sc, ItemInput{Key: "algo", Value: str("gray2")}))
	_, err = b.Publish(admin, sc, PublishInput{Gray: &GrayRules{Percent: 10}})
	must(t, err)
	_, err = b.PromoteGray(admin, sc, Override{})
	must(t, err)
	gate.release()
	if err := <-slow; !isConflict(err) {
		t.Fatalf("stale promote: %v, want a conflict", err)
	}
	if algo := live(t, b, sc)["algo"]; algo != "gray2" {
		t.Fatalf("live algo=%q, want gray2", algo)
	}
	promotes := 0
	for _, r := range releasesOf(t, b, admin, sc) {
		if r.Kind == "promote" {
			promotes++
		}
	}
	if promotes != 1 {
		t.Fatalf("%d promote releases, want 1", promotes)
	}
}

package core

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/Chenfyuan/dbollo/server/internal/testdb"
)

// These tests run on every backend. On SQLite several Services share one
// database file, the way a restarted process finds its predecessor's rows;
// on MySQL and PostgreSQL they are replicas of one cluster.

var fastHooks = hookOptions{poll: 20 * time.Millisecond, lease: 400 * time.Millisecond, retry: []time.Duration{30 * time.Millisecond, 30 * time.Millisecond}}

func hookNode(t *testing.T, dsn, id string, ho hookOptions) *Service {
	t.Helper()
	db, err := Open(dsn)
	must(t, err)
	opt := fastCluster
	opt.NodeID = id
	opt.hooks = ho
	s, err := NewWithOptions(db, testKey(0), opt)
	if err != nil {
		db.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close(context.Background()); db.Close() })
	return s
}

// receiver is a webhook endpoint that counts requests per delivery id and
// answers with the given status codes in turn (then 200).
type receiver struct {
	*httptest.Server
	mu    sync.Mutex
	codes []int
	got   []string // X-Dbollo-Delivery of each request
	sigs  []string
}

func newReceiver(t *testing.T, codes ...int) *receiver {
	r := &receiver{codes: codes}
	r.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		r.got = append(r.got, req.Header.Get("X-Dbollo-Delivery"))
		r.sigs = append(r.sigs, req.Header.Get("X-Dbollo-Signature"))
		code := 200
		if len(r.codes) > 0 {
			code, r.codes = r.codes[0], r.codes[1:]
		}
		r.mu.Unlock()
		w.WriteHeader(code)
	}))
	t.Cleanup(r.Close)
	return r
}

func (r *receiver) requests() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.got...)
}

func hookApp(t *testing.T, s *Service, url string) (*Principal, Scope) {
	t.Helper()
	admin, err := s.Login("admin", "admin123")
	must(t, err)
	_, err = s.CreateApp(admin, App{ID: "shop"})
	must(t, err)
	_, err = s.CreateWebhook(admin, "shop", url)
	must(t, err)
	sc := Scope{"shop", "DEV", "default", "application"}
	must(t, s.SetItem(admin, sc, ItemInput{Key: "k", Value: str("v")}))
	return admin, sc
}

func deliveries(t *testing.T, s *Service, admin *Principal) []WebhookDelivery {
	t.Helper()
	ds, err := s.WebhookDeliveries(admin, "shop", DeliveryFilter{Limit: 200})
	must(t, err)
	return ds
}

// A replica that commits a release and dies before its worker posts the
// webhook leaves a pending row; another replica sends it.
func TestWebhookSurvivesCrashBeforeSend(t *testing.T) {
	dsn := testdb.DSN(t)
	rcv := newReceiver(t)
	a := hookNode(t, dsn, "a", fastHooks)
	a.stopWebhooks() // a will commit releases but never post anything
	admin, sc := hookApp(t, a, rcv.URL)
	_, err := a.Publish(admin, sc, PublishInput{Title: "v1"})
	must(t, err)

	ds := deliveries(t, a, admin)
	if len(ds) != 1 || ds[0].Status != "pending" || ds[0].Event != "release.publish" {
		t.Fatalf("release did not queue its webhook: %+v", ds)
	}
	time.Sleep(200 * time.Millisecond)
	if n := len(rcv.requests()); n != 0 {
		t.Fatalf("%d requests from a stopped worker", n)
	}

	b := hookNode(t, dsn, "b", fastHooks)
	eventually(t, 5*time.Second, "b to send a's webhook", func() bool { return len(rcv.requests()) == 1 })
	eventually(t, 2*time.Second, "delivery marked sent", func() bool {
		ds := deliveries(t, b, admin)
		return len(ds) == 1 && ds[0].Status == "sent" && ds[0].Attempts == 1
	})
	time.Sleep(200 * time.Millisecond)
	if got := rcv.requests(); len(got) != 1 {
		t.Fatalf("want exactly one request, got %v", got)
	}
	if b.PendingWebhooks() != 0 {
		t.Fatalf("pending = %d", b.PendingWebhooks())
	}
}

type hangingClient struct {
	entered chan struct{}
	release chan struct{}
	once    sync.Once
	free    sync.Once
}

func (h *hangingClient) Do(*http.Request) (*http.Response, error) {
	h.once.Do(func() { close(h.entered) })
	<-h.release
	return nil, errors.New("replica stalled")
}

func (h *hangingClient) unblock() { h.free.Do(func() { close(h.release) }) }

// A replica that stalls while posting loses its lease; another replica
// sends the row, and the stalled one's late result does not overwrite it.
func TestWebhookLeaseTakeover(t *testing.T) {
	dsn := testdb.DSN(t)
	rcv := newReceiver(t)
	hang := &hangingClient{entered: make(chan struct{}), release: make(chan struct{})}
	slow := fastHooks
	slow.client = hang
	a := hookNode(t, dsn, "a", slow)
	t.Cleanup(hang.unblock) // runs before a's Close
	admin, sc := hookApp(t, a, rcv.URL)
	_, err := a.Publish(admin, sc, PublishInput{Title: "v1"})
	must(t, err)
	select {
	case <-hang.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("a never tried to post")
	}
	start := time.Now()
	b := hookNode(t, dsn, "b", fastHooks)
	eventually(t, 5*time.Second, "b to take over", func() bool { return len(rcv.requests()) == 1 })
	if waited := time.Since(start); waited < 200*time.Millisecond {
		t.Fatalf("b sent after %v, before a's lease ran out", waited)
	}
	eventually(t, 2*time.Second, "delivery marked sent", func() bool {
		ds := deliveries(t, b, admin)
		return len(ds) == 1 && ds[0].Status == "sent"
	})
	// a wakes up with an error; its result must not touch the row
	hang.unblock()
	time.Sleep(300 * time.Millisecond)
	ds := deliveries(t, b, admin)
	if ds[0].Status != "sent" || ds[0].Attempts != 1 {
		t.Fatalf("stalled replica overwrote the result: %+v", ds[0])
	}
	if got := rcv.requests(); len(got) != 1 {
		t.Fatalf("want one request, got %v", got)
	}
}

func TestWebhookRetriesWithSameDeliveryID(t *testing.T) {
	rcv := newReceiver(t, 500, 503)
	s := hookNode(t, testdb.DSN(t), "a", fastHooks)
	admin, sc := hookApp(t, s, rcv.URL)
	_, err := s.Publish(admin, sc, PublishInput{Title: "v1"})
	must(t, err)
	eventually(t, 5*time.Second, "third attempt succeeds", func() bool {
		ds := deliveries(t, s, admin)
		return len(ds) == 1 && ds[0].Status == "sent"
	})
	got := rcv.requests()
	if len(got) != 3 || got[0] == "" || got[0] != got[1] || got[1] != got[2] {
		t.Fatalf("retries should reuse one delivery id: %v", got)
	}
	ds := deliveries(t, s, admin)
	if ds[0].Attempts != 3 {
		t.Fatalf("attempts = %d", ds[0].Attempts)
	}
	hooks, err := s.Webhooks(admin, "shop")
	must(t, err)
	if len(hooks) != 1 || hooks[0].LastStatus == "" || hooks[0].LastStatus[:3] != "200" {
		t.Fatalf("hook last status %+v", hooks)
	}
}

func TestWebhookGivesUpAfterRetries(t *testing.T) {
	rcv := newReceiver(t, 500, 500, 500, 500, 500)
	s := hookNode(t, testdb.DSN(t), "a", fastHooks)
	admin, sc := hookApp(t, s, rcv.URL)
	_, err := s.Publish(admin, sc, PublishInput{})
	must(t, err)
	eventually(t, 5*time.Second, "delivery to fail", func() bool {
		ds := deliveries(t, s, admin)
		return len(ds) == 1 && ds[0].Status == "failed"
	})
	time.Sleep(150 * time.Millisecond)
	if n := len(rcv.requests()); n != 1+len(fastHooks.retry) {
		t.Fatalf("want %d attempts, got %d", 1+len(fastHooks.retry), n)
	}
	if ds := deliveries(t, s, admin); ds[0].LastStatus[:3] != "500" {
		t.Fatalf("last status %q", ds[0].LastStatus)
	}
}

// Every kind of change that notifies hooks queues its delivery: publish,
// gray publish, gray rule change, promote, abort, rollback.
func TestWebhookEveryReleaseKindQueued(t *testing.T) {
	rcv := newReceiver(t)
	s := hookNode(t, testdb.DSN(t), "a", fastHooks)
	admin, sc := hookApp(t, s, rcv.URL)
	_, err := s.Publish(admin, sc, PublishInput{Title: "v1"})
	must(t, err)
	must(t, s.SetItem(admin, sc, ItemInput{Key: "k", Value: str("v2")}))
	_, err = s.Publish(admin, sc, PublishInput{Gray: &GrayRules{Labels: []string{"canary"}}})
	must(t, err)
	must(t, s.UpdateGrayRules(admin, sc, GrayRules{Percent: 50}, Override{}))
	_, err = s.PromoteGray(admin, sc, Override{})
	must(t, err)
	must(t, s.SetItem(admin, sc, ItemInput{Key: "k", Value: str("v3")}))
	_, err = s.Publish(admin, sc, PublishInput{Gray: &GrayRules{Labels: []string{"canary"}}})
	must(t, err)
	must(t, s.AbortGray(admin, sc))
	hist, err := s.Releases(admin, sc, 50)
	must(t, err)
	var first *Release
	for i := range hist {
		if hist[i].Title == "v1" {
			first = &hist[i]
		}
	}
	if first == nil {
		t.Fatalf("v1 not in history")
	}
	_, err = s.Rollback(admin, sc, RollbackInput{ReleaseID: first.ID})
	must(t, err)

	want := []string{"release.publish", "release.gray", "release.gray", "release.promote", "release.gray", "release.abort", "release.rollback"}
	eventually(t, 5*time.Second, "all deliveries sent", func() bool {
		return len(rcv.requests()) == len(want) && s.PendingWebhooks() == 0
	})
	ds := deliveries(t, s, admin)
	if len(ds) != len(want) {
		t.Fatalf("%d deliveries: %+v", len(ds), ds)
	}
	for i, d := range ds { // newest first
		if w := want[len(want)-1-i]; d.Event != w || d.Status != "sent" {
			t.Fatalf("delivery %d = %s/%s, want %s/sent", i, d.Event, d.Status, w)
		}
	}
}

// With several replicas polling one table, each delivery goes out once.
func TestWebhookDeliveredOnceAcrossReplicas(t *testing.T) {
	dsn := testdb.DSN(t)
	rcv := newReceiver(t)
	var ns []*Service
	for _, id := range []string{"a", "b", "c"} {
		ns = append(ns, hookNode(t, dsn, id, fastHooks))
	}
	admin, sc := hookApp(t, ns[0], rcv.URL)
	const n = 12
	for i := 0; i < n; i++ {
		s := ns[i%3]
		must(t, s.SetItem(admin, sc, ItemInput{Key: "k", Value: str(string(rune('a' + i)))}))
		_, err := s.Publish(admin, sc, PublishInput{})
		must(t, err)
	}
	start := time.Now()
	eventually(t, 10*time.Second, "all deliveries", func() bool { return ns[0].PendingWebhooks() == 0 && len(rcv.requests()) >= n })
	t.Logf("all %d delivered %v after the last publish", n, time.Since(start))
	time.Sleep(300 * time.Millisecond)
	got := rcv.requests()
	seen := map[string]bool{}
	for _, id := range got {
		if seen[id] {
			t.Fatalf("delivery %s sent twice: %v", id, got)
		}
		seen[id] = true
	}
	if len(got) != n {
		t.Fatalf("want %d requests, got %d", n, len(got))
	}
}

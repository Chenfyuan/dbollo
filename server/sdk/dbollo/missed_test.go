package dbollo

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// releaseServer behaves like a replica for one namespace: a watch whose
// known release id is older than the current one gets a change event at
// once, then the stream is held. Config fetches fail while failFetches > 0
// (like a fetch that lands on a replica that just died). notify=false never
// sends change events (a lost notification).
type releaseServer struct {
	*httptest.Server
	mu          sync.Mutex
	release     int64
	failFetches atomic.Int32
	// behindFetches answers the previous release, like a replica that has
	// not heard of the new one yet
	behindFetches atomic.Int32
	watches       atomic.Int32
	notify        bool
	bump          chan struct{}
}

func newReleaseServer(t *testing.T, notify bool) *releaseServer {
	s := &releaseServer{release: 1, notify: notify, bump: make(chan struct{})}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		rel := s.release
		bump := s.bump
		s.mu.Unlock()
		if strings.HasPrefix(r.URL.Path, "/v1/configs/") {
			if s.failFetches.Load() > 0 {
				s.failFetches.Add(-1)
				http.Error(w, "connection refused (simulated)", http.StatusBadGateway)
				return
			}
			if s.behindFetches.Load() > 0 {
				s.behindFetches.Add(-1)
				rel--
			}
			fmt.Fprintf(w, `{"format":"properties","releaseId":%d,"version":%d,"configurations":{"k":"v%d"}}`, rel, rel, rel)
			return
		}
		s.watches.Add(1)
		have, _ := strconv.ParseInt(strings.TrimPrefix(r.URL.Query().Get("ns"), "application:"), 10, 64)
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte(": hello\n\n"))
		w.(http.Flusher).Flush()
		for {
			if s.notify && have < rel {
				fmt.Fprintf(w, "event: change\ndata: [{\"namespace\":\"application\",\"releaseId\":%d}]\n\n", rel)
				w.(http.Flusher).Flush()
				have = rel
			}
			select {
			case <-r.Context().Done():
				return
			case <-bump:
				s.mu.Lock()
				rel, bump = s.release, s.bump
				s.mu.Unlock()
			}
		}
	}))
	t.Cleanup(s.Close)
	return s
}

// publish makes release 2 current; the next failN config fetches fail.
func (s *releaseServer) publish(failN int32) {
	s.failFetches.Store(failN)
	s.mu.Lock()
	s.release++
	close(s.bump)
	s.bump = make(chan struct{})
	s.mu.Unlock()
}

func shortRefetch(t *testing.T) {
	oldMin, oldWait := minBackoff, refetchWait
	minBackoff, refetchWait = 50*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() { minBackoff, refetchWait = oldMin, oldWait })
}

func waitValue(t *testing.T, c *Client, want string, within time.Duration) {
	t.Helper()
	deadline := time.Now().Add(within)
	for c.Get("application", "k") != want {
		if time.Now().After(deadline) {
			t.Fatalf("still %q after %s, want %q", c.Get("application", "k"), within, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// The case found in the 1500-client drill: the change event arrives, but
// every re-fetch fails. Before the fix the client logged it and stayed on
// the old configuration, connected, until the next release. Now it retries,
// then reconnects, gets the notification again and catches up.
func TestFailedRefetchStillCatchesUp(t *testing.T) {
	shortRefetch(t)
	s := newReleaseServer(t, true)
	c, err := New(Options{Server: s.URL, App: "a", Env: "DEV", RefreshInterval: -1})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	waitValue(t, c, "v1", time.Second)
	for s.watches.Load() == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	s.publish(int32(refetchTries) + 2) // more failures than one stream retries
	waitValue(t, c, "v2", 5*time.Second)
	if n := s.watches.Load(); n < 2 {
		t.Fatalf("watches = %d: the client should have reconnected to be told again", n)
	}
}

// A single failed fetch is retried on the same stream, without reconnecting.
func TestRefetchRetriedOnSameStream(t *testing.T) {
	shortRefetch(t)
	s := newReleaseServer(t, true)
	c, err := New(Options{Server: s.URL, App: "a", Env: "DEV", RefreshInterval: -1})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	for s.watches.Load() == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	s.publish(1)
	waitValue(t, c, "v2", 2*time.Second)
	if n := s.watches.Load(); n != 1 {
		t.Fatalf("watches = %d, want 1", n)
	}
}

// When a notification never arrives at all, the periodic refresh catches up.
func TestPeriodicRefreshCatchesLostNotification(t *testing.T) {
	s := newReleaseServer(t, false)
	c, err := New(Options{Server: s.URL, App: "a", Env: "DEV", RefreshInterval: 100 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var changes atomic.Int32
	c.OnChange(func(ChangeEvent) { changes.Add(1) })
	s.publish(0)
	waitValue(t, c, "v2", 3*time.Second)
	time.Sleep(300 * time.Millisecond) // a few more refreshes of the same release
	if n := changes.Load(); n != 1 {
		t.Fatalf("OnChange called %d times, want 1", n)
	}
}

func TestJitterBounds(t *testing.T) {
	for i := 0; i < 1000; i++ {
		if j := jitter(time.Second); j < time.Second || j > 1200*time.Millisecond {
			t.Fatalf("jitter(1s) = %s", j)
		}
	}
	if jitter(0) != 0 {
		t.Fatal("jitter(0)")
	}
}

// The other case from the drill: the change event comes from one replica,
// the fetch lands on another that has not heard of the release yet and
// answers the old one. The client must not settle for that.
func TestFetchFromLaggingReplicaStillCatchesUp(t *testing.T) {
	shortRefetch(t)
	for _, behind := range []int32{1, int32(refetchTries) + 2} {
		t.Run(fmt.Sprint(behind), func(t *testing.T) {
			s := newReleaseServer(t, true)
			c, err := New(Options{Server: s.URL, App: "a", Env: "DEV", RefreshInterval: -1})
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			for s.watches.Load() == 0 {
				time.Sleep(10 * time.Millisecond)
			}
			s.behindFetches.Store(behind)
			s.publish(0)
			waitValue(t, c, "v2", 5*time.Second)
		})
	}
}

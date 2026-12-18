package dbollo

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// flakyServer answers config fetches normally and plays a script for the
// change stream: "fail" answers 503, "drop" opens the stream and closes it
// at once, "hold" keeps it open until the test ends. It records when each
// stream attempt arrived.
type flakyServer struct {
	*httptest.Server
	mu     sync.Mutex
	script []string
	times  []time.Time
	stop   chan struct{}
}

func newFlakyServer(t *testing.T, script ...string) *flakyServer {
	f := &flakyServer{script: script, stop: make(chan struct{})}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v1/configs/") {
			w.Write([]byte(`{"format":"properties","releaseId":1,"version":1,"configurations":{"k":"v"}}`))
			return
		}
		f.mu.Lock()
		n := len(f.times)
		f.times = append(f.times, time.Now())
		step := "hold"
		if n < len(f.script) {
			step = f.script[n]
		}
		f.mu.Unlock()
		switch step {
		case "fail":
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
		case "drop":
			w.Header().Set("Content-Type", "text/event-stream")
			w.Write([]byte(": hello\n\n"))
		default:
			w.Header().Set("Content-Type", "text/event-stream")
			w.Write([]byte(": hello\n\n"))
			w.(http.Flusher).Flush()
			select {
			case <-f.stop:
			case <-r.Context().Done():
			}
		}
	}))
	t.Cleanup(func() { close(f.stop); f.Close() })
	return f
}

// waitAttempts waits for n stream attempts and returns the gaps between them.
func (f *flakyServer) waitAttempts(t *testing.T, n int, within time.Duration) []time.Duration {
	t.Helper()
	deadline := time.Now().Add(within)
	for {
		f.mu.Lock()
		got := len(f.times)
		var gaps []time.Duration
		if got >= n {
			for i := 1; i < n; i++ {
				gaps = append(gaps, f.times[i].Sub(f.times[i-1]))
			}
		}
		f.mu.Unlock()
		if gaps != nil {
			return gaps
		}
		if time.Now().After(deadline) {
			t.Fatalf("only %d of %d stream attempts within %s", got, n, within)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func shortBackoff(t *testing.T, d time.Duration) {
	old := minBackoff
	minBackoff = d
	t.Cleanup(func() { minBackoff = old })
}

// After a stream has been open, the next reconnect waits the minimum again
// instead of continuing from the doubled wait of earlier failures.
func TestReconnectBackoffResetsAfterConnect(t *testing.T) {
	shortBackoff(t, 50*time.Millisecond)
	f := newFlakyServer(t, "fail", "fail", "fail", "fail", "drop", "fail", "fail", "hold")
	c, err := New(Options{Server: f.URL, App: "a", Env: "DEV"})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	gaps := f.waitAttempts(t, 8, 10*time.Second)
	t.Logf("gaps between attempts: %v", gaps)
	// four failures: 50ms, 100ms, 200ms, 400ms
	if gaps[3] < 350*time.Millisecond {
		t.Fatalf("backoff did not grow while failing: %v", gaps)
	}
	// the 5th attempt connected; the 6th follows after the minimum wait
	// (it was 800ms before the fix)
	if gaps[4] > 300*time.Millisecond {
		t.Fatalf("backoff not reset after a successful connect: %v", gaps)
	}
	// and failures after that grow again from the minimum
	if gaps[5] > 400*time.Millisecond || gaps[6] > 600*time.Millisecond {
		t.Fatalf("backoff after reset too long: %v", gaps)
	}
	deadline := time.Now().Add(3 * time.Second)
	for !c.Connected() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !c.Connected() {
		t.Fatal("client did not stay connected on the last attempt")
	}
}

func TestReconnectBackoffCappedByMaxBackoff(t *testing.T) {
	shortBackoff(t, 50*time.Millisecond)
	f := newFlakyServer(t, "fail", "fail", "fail", "fail", "fail", "fail")
	c, err := New(Options{Server: f.URL, App: "a", Env: "DEV", MaxBackoff: 100 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	gaps := f.waitAttempts(t, 6, 10*time.Second)
	t.Logf("gaps between attempts: %v", gaps)
	for _, g := range gaps[1:] {
		if g > 350*time.Millisecond {
			t.Fatalf("wait above MaxBackoff: %v", gaps)
		}
	}
}

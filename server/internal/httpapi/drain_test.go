package httpapi

import (
	"io"
	"net/http"
	"sync"
	"testing"
	"time"
)

// Graceful shutdown: Drain fails /healthz and refuses new change streams
// while keeping open ones and other requests working; CloseStreams then
// ends the open watch streams and long polls.
func TestDrainThenCloseStreams(t *testing.T) {
	e := setup(t)
	e.h.Heartbeat = time.Hour // no heartbeat noise
	e.do("POST", "/api/login", map[string]string{"username": "admin", "password": "admin123"}, 200)
	e.do("POST", "/api/apps", map[string]string{"id": "demo"}, 200)
	e.do("PUT", ns+"/items/k", map[string]any{"value": "1"}, 200)
	e.do("POST", ns+"/publish", nil, 200)

	watch, err := http.Get(e.srv.URL + "/v1/watch?app=demo&env=DEV&ns=application:1&instance=w1")
	if err != nil {
		t.Fatal(err)
	}
	defer watch.Body.Close()
	if watch.StatusCode != 200 {
		t.Fatalf("watch status %d", watch.StatusCode)
	}
	streamEnded := make(chan struct{})
	go func() { io.Copy(io.Discard, watch.Body); close(streamEnded) }()

	var lpStatus int
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		resp, err := http.Get(e.srv.URL + "/v1/notifications?app=demo&env=DEV&ns=application:1&timeout=30")
		if err == nil {
			lpStatus = resp.StatusCode
			resp.Body.Close()
		}
	}()
	time.Sleep(200 * time.Millisecond)

	e.h.Drain()
	e.doRaw("GET", "/healthz", nil, "", 503)
	e.doRaw("GET", "/v1/watch?app=demo&env=DEV&ns=application:1", nil, "", 503)
	e.doRaw("GET", "/v1/notifications?app=demo&env=DEV&ns=application:1&timeout=1", nil, "", 503)
	e.do("PUT", ns+"/items/k", map[string]any{"value": "2"}, 200)
	e.do("POST", ns+"/publish", nil, 200)
	e.doRaw("GET", "/v1/configs/demo/DEV/default/application", nil, "", 200)
	// the open long poll still gets the change made while draining
	wg.Wait()
	if lpStatus != 200 {
		t.Fatalf("long poll during drain answered %d, want 200 with the change", lpStatus)
	}
	select {
	case <-streamEnded:
		t.Fatal("open watch stream ended before CloseStreams")
	case <-time.After(200 * time.Millisecond):
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		resp, err := http.Get(e.srv.URL + "/v1/notifications?app=demo&env=DEV&ns=application:2&timeout=30")
		if err == nil {
			lpStatus = resp.StatusCode
			resp.Body.Close()
		}
	}()
	wg.Wait() // refused while draining
	if lpStatus != 503 {
		t.Fatalf("new long poll while draining answered %d, want 503", lpStatus)
	}

	e.h.CloseStreams()
	e.h.CloseStreams() // safe to call twice
	select {
	case <-streamEnded:
	case <-time.After(3 * time.Second):
		t.Fatal("watch stream still open after CloseStreams")
	}
}

// An open long poll ends with 304 on CloseStreams so the client re-polls
// another replica at once.
func TestCloseStreamsEndsLongPoll(t *testing.T) {
	e := setup(t)
	e.do("POST", "/api/login", map[string]string{"username": "admin", "password": "admin123"}, 200)
	e.do("POST", "/api/apps", map[string]string{"id": "demo"}, 200)
	e.do("PUT", ns+"/items/k", map[string]any{"value": "1"}, 200)
	e.do("POST", ns+"/publish", nil, 200)
	got := make(chan int, 1)
	go func() {
		resp, err := http.Get(e.srv.URL + "/v1/notifications?app=demo&env=DEV&ns=application:1&timeout=30")
		if err != nil {
			got <- 0
			return
		}
		resp.Body.Close()
		got <- resp.StatusCode
	}()
	time.Sleep(200 * time.Millisecond)
	e.h.CloseStreams()
	select {
	case code := <-got:
		if code != http.StatusNotModified {
			t.Fatalf("long poll answered %d, want 304", code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("long poll still open after CloseStreams")
	}
}

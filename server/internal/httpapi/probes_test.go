package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A database outage must not take a replica out of the load balancer or
// get it restarted: /livez and /readyz stay 200, the configuration is
// still served from memory, and the probe body names no database detail.
func TestProbesWithDatabaseDown(t *testing.T) {
	e := setup(t)
	e.do("POST", "/api/login", map[string]string{"username": "admin", "password": "admin123"}, 200)
	e.do("POST", "/api/apps", map[string]string{"id": "demo"}, 200)
	e.do("PUT", ns+"/items/k", map[string]any{"value": "1"}, 200)
	e.do("POST", ns+"/publish", nil, 200)
	e.doRaw("GET", "/v1/configs/demo/DEV/default/application", nil, "", 200) // warm the cache

	for _, p := range []string{"/livez", "/readyz", "/healthz"} {
		e.doRaw("GET", p, nil, "", 200)
	}
	if !strings.Contains(string(e.doRaw("GET", "/metrics", nil, "", 200)), "dbollo_db_up 1") {
		t.Fatal("dbollo_db_up should be 1")
	}

	e.h.S.DB.Close()
	for _, p := range []string{"/livez", "/readyz", "/healthz"} {
		b := e.doRaw("GET", p, nil, "", 200)
		if p != "/livez" {
			var out map[string]string
			_ = json.Unmarshal(b, &out)
			if out["db"] != "down" || out["status"] != "up" {
				t.Fatalf("%s with the database down: %s", p, b)
			}
			if len(out) != 3 { // status, node, db: no error text, host or user
				t.Fatalf("%s leaks details: %s", p, b)
			}
		}
	}
	if !strings.Contains(string(e.doRaw("GET", "/metrics", nil, "", 200)), "dbollo_db_up 0") {
		t.Fatal("dbollo_db_up should be 0 with the database closed")
	}
	if b := e.doRaw("GET", "/v1/configs/demo/DEV/default/application", nil, "", 200); !strings.Contains(string(b), `"k":"1"`) {
		t.Fatalf("configuration not served from memory: %s", b)
	}

	// draining: out of the load balancer, but alive
	e.h.Drain()
	e.doRaw("GET", "/readyz", nil, "", 503)
	e.doRaw("GET", "/healthz", nil, "", 503)
	e.doRaw("GET", "/livez", nil, "", 200)
}

// While a replica waits for its database at startup it is alive but not
// ready, and serves nothing else.
func TestStartingHandler(t *testing.T) {
	h := Starting("n1")
	for p, want := range map[string]int{"/livez": 200, "/readyz": 503, "/healthz": 503, "/v1/configs/a/DEV/default/application": 503, "/api/me": 503} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		if rec.Code != want {
			t.Errorf("%s: got %d, want %d", p, rec.Code, want)
		}
	}
}

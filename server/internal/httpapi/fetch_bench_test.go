package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"testing"
	"testing/fstest"

	"github.com/Chenfyuan/dbollo/server/internal/core"
	"github.com/Chenfyuan/dbollo/server/internal/secure"
	"github.com/Chenfyuan/dbollo/server/internal/testdb"
)

// BenchmarkFetch measures what Dbollo itself spends on one client fetch of
// a 50-key namespace (the shape used in docs/BENCHMARK.md), calling the
// handler directly so the network stack is left out:
//
//	go test -run '^$' -bench Fetch -benchmem ./internal/httpapi/
func BenchmarkFetch(b *testing.B) {
	db, err := core.Open(testdb.DSN(b))
	if err != nil {
		b.Fatal(err)
	}
	key, _ := secure.LoadOrCreateKey(b.TempDir())
	ci, _ := secure.NewCipher(key)
	svc, err := core.New(db, ci)
	if err != nil {
		b.Fatal(err)
	}
	h := New(svc, fstest.MapFS{"index.html": {Data: []byte("<html></html>")}})
	srv := httptest.NewServer(h)
	b.Cleanup(func() { srv.Close(); svc.Close(context.Background()); db.Close() })
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}
	call := func(method, path string, body any) {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req, _ := http.NewRequest(method, srv.URL+path, &buf)
		resp, err := c.Do(req)
		if err != nil {
			b.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 200 {
			b.Fatalf("%s %s: %d", method, path, resp.StatusCode)
		}
	}
	call("POST", "/api/login", map[string]string{"username": "admin", "password": "admin123"})
	call("POST", "/api/apps", map[string]string{"id": "demo"})
	for i := 0; i < 50; i++ {
		call("PUT", fmt.Sprintf("%s/items/key.%02d", ns, i), map[string]any{"value": fmt.Sprintf("value-%02d-%s", i, "abcdefghijklmnopqrstuvwxyz")})
	}
	call("POST", ns+"/publish", nil)

	path := "/v1/configs/demo/DEV/default/application?instance=pod-1"
	get := func(etag string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", path, nil)
		if etag != "" {
			req.Header.Set("If-None-Match", etag)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	first := get("")
	if first.Code != 200 {
		b.Fatalf("fetch: %d %s", first.Code, first.Body)
	}
	etag := first.Header().Get("ETag")

	for _, bc := range []struct {
		name string
		etag string
		want int
	}{{"200", "", 200}, {"304", etag, 304}} {
		b.Run(bc.name, func(b *testing.B) {
			b.ReportAllocs()
			b.RunParallel(func(pb *testing.PB) {
				for pb.Next() {
					if w := get(bc.etag); w.Code != bc.want {
						b.Errorf("got %d", w.Code)
						return
					}
				}
			})
		})
	}
}

package httpapi

import (
	"context"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"testing"
	"testing/fstest"
	"time"

	"github.com/Chenfyuan/dbollo/server/internal/core"
	"github.com/Chenfyuan/dbollo/server/internal/kms"
	"github.com/Chenfyuan/dbollo/server/internal/testdb"
)

func TestKeyRotationAPI(t *testing.T) {
	db, err := core.Open(testdb.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	ring, err := core.OpenKeyring(context.Background(), db, core.KeyringOptions{Primary: kms.NewLocal(key, "test"),
		Refresh: 50 * time.Millisecond, Grace: 100 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	svc, err := core.NewWithOptions(db, ring.Cipher(), core.Options{Keyring: ring})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(New(svc, fstest.MapFS{"index.html": {Data: []byte("x")}}))
	t.Cleanup(func() { srv.Close(); svc.Close(context.Background()); db.Close() })
	jar, _ := cookiejar.New(nil)
	e := &env{t: t, srv: srv, svc: svc, c: &http.Client{Jar: jar, Timeout: 10 * time.Second}}

	e.do("GET", "/api/admin/keys", nil, 401)
	e.do("POST", "/api/login", map[string]string{"username": "admin", "password": "admin123"}, 200)
	e.do("POST", "/api/apps", map[string]string{"id": "shop", "name": "Shop"}, 200)
	base := "/api/apps/shop/envs/DEV/clusters/default/namespaces/application"
	e.do("PUT", base+"/items/db.password", map[string]any{"value": "s3cret", "secret": true}, 200)
	e.do("POST", base+"/publish", map[string]string{}, 200)

	st := e.do("GET", "/api/admin/keys?count=1", nil, 200)
	if st["active"].(float64) != 1 || st["counted"] != true {
		t.Fatalf("status %v", st)
	}
	st = e.do("POST", "/api/admin/keys/rotate", nil, 200)
	if st["active"].(float64) != 2 {
		t.Fatalf("after rotate %v", st)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		st = e.do("GET", "/api/admin/keys", nil, 200)
		if j, _ := st["reencrypt"].(map[string]any); j != nil && j["phase"] == "done" {
			if j["resealed"].(float64) != 2 {
				t.Fatalf("job %v", j)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("re-encryption did not finish: %v", st["reencrypt"])
		}
		time.Sleep(50 * time.Millisecond)
	}
	// still readable after the rotation, through the API
	got := e.do("POST", base+"/items/db.password/reveal", nil, 200)
	if got["value"] != "s3cret" {
		t.Fatalf("reveal %v", got)
	}

	// other users may not see or rotate keys
	e.do("POST", "/api/users", map[string]string{"username": "dev", "password": "secret123"}, 200)
	jar2, _ := cookiejar.New(nil)
	dev := &env{t: t, srv: srv, svc: svc, c: &http.Client{Jar: jar2, Timeout: 10 * time.Second}}
	dev.do("POST", "/api/login", map[string]string{"username": "dev", "password": "secret123"}, 200)
	dev.do("GET", "/api/admin/keys", nil, 403)
	dev.do("POST", "/api/admin/keys/rotate", nil, 403)
}

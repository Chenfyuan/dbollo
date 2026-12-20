package core

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/Chenfyuan/dbollo/server/internal/formats"
)

// checkFetch compares Fetch, which reuses encoded responses, with a fresh
// FetchConfig encoded the way the HTTP API used to, twice so the second
// call comes from the cache. It returns the fresh config.
func checkFetch(t *testing.T, s *Service, sc Scope, ci ClientInfo, authorized bool) *ClientConfig {
	t.Helper()
	want, err := s.FetchConfig(sc, ci, authorized)
	must(t, err)
	var buf bytes.Buffer
	must(t, json.NewEncoder(&buf).Encode(want))
	etag := `"` + itoa(want.ReleaseID) + "-" + want.Checksum
	if authorized {
		etag += "-a"
	}
	etag += `"`
	var prev *Fetched
	for i := 0; i < 2; i++ {
		f, err := s.Fetch(sc, ci, authorized)
		must(t, err)
		if !bytes.Equal(f.JSON, buf.Bytes()) {
			t.Fatalf("%v %+v: cached response differs from a fresh one\n got: %s\nwant: %s", sc, ci, f.JSON, buf.Bytes())
		}
		if string(f.Raw) != formats.Render(want.Format, want.Configurations) {
			t.Fatalf("%v: raw body differs: %q", sc, f.Raw)
		}
		if f.ETag != etag || f.ReleaseID != want.ReleaseID || f.Version != want.Version || f.Checksum != want.Checksum || f.Format != want.Format {
			t.Fatalf("%v: headers differ: %+v vs %+v (etag %s)", sc, f, want, etag)
		}
		if prev != nil && prev != f {
			t.Fatalf("%v: second fetch was not served from the cache", sc)
		}
		prev = f
	}
	return want
}

func TestFetchCacheFollowsReleases(t *testing.T) {
	s, admin := newTestService(t)
	_, err := s.CreateApp(admin, App{ID: "shop"})
	must(t, err)
	sc := Scope{"shop", "DEV", "default", "application"}
	pod := ClientInfo{ID: "pod-1", IP: "10.0.0.1"}
	get := func(sc Scope, ci ClientInfo, authorized bool) map[string]string {
		t.Helper()
		return checkFetch(t, s, sc, ci, authorized).Configurations
	}

	must(t, s.SetItem(admin, sc, ItemInput{Key: "k", Value: str("1")}))
	must(t, s.SetItem(admin, sc, ItemInput{Key: "db.password", Value: str("pw"), Secret: true}))
	r1, err := s.Publish(admin, sc, PublishInput{})
	must(t, err)
	// a token holder and an anonymous client of the same release get
	// different bodies and ETags
	anon, authed := get(sc, pod, false), get(sc, pod, true)
	if _, ok := anon["db.password"]; ok || authed["db.password"] != "pw" {
		t.Fatalf("secret handling: anon %v authed %v", anon, authed)
	}

	// publish
	must(t, s.SetItem(admin, sc, ItemInput{Key: "k", Value: str("2")}))
	_, err = s.Publish(admin, sc, PublishInput{})
	must(t, err)
	if get(sc, pod, false)["k"] != "2" || get(sc, pod, true)["k"] != "2" {
		t.Fatal("publish not seen")
	}

	// rollback
	_, err = s.Rollback(admin, sc, RollbackInput{ReleaseID: r1.Release.ID})
	must(t, err)
	if get(sc, pod, false)["k"] != "1" {
		t.Fatal("rollback not seen")
	}

	// gray: matching and other clients, rule change, abort, promote
	canary := ClientInfo{ID: "pod-2", Labels: []string{"canary"}}
	must(t, s.SetItem(admin, sc, ItemInput{Key: "k", Value: str("gray")}))
	_, err = s.Publish(admin, sc, PublishInput{Gray: &GrayRules{Labels: []string{"canary"}}})
	must(t, err)
	if get(sc, canary, false)["k"] != "gray" || get(sc, pod, false)["k"] != "1" {
		t.Fatal("gray split")
	}
	must(t, s.UpdateGrayRules(admin, sc, GrayRules{Percent: 100}, Override{}))
	if get(sc, pod, false)["k"] != "gray" {
		t.Fatal("widened gray not seen")
	}
	must(t, s.AbortGray(admin, sc))
	if get(sc, pod, false)["k"] != "1" || get(sc, canary, false)["k"] != "1" {
		t.Fatal("aborted gray still served")
	}
	_, err = s.Publish(admin, sc, PublishInput{Gray: &GrayRules{Labels: []string{"canary"}}})
	must(t, err)
	get(sc, canary, false)
	_, err = s.PromoteGray(admin, sc, Override{})
	must(t, err)
	if get(sc, pod, false)["k"] != "gray" {
		t.Fatal("promoted release not seen")
	}

	// a cluster with nothing published follows "default", then its own
	must(t, s.CreateCluster(admin, "shop", "DEV", "sh"))
	sh := Scope{"shop", "DEV", "sh", "application"}
	if get(sh, pod, false)["k"] != "gray" {
		t.Fatal("fallback")
	}
	must(t, s.SetItem(admin, sc, ItemInput{Key: "k", Value: str("3")}))
	_, err = s.Publish(admin, sc, PublishInput{})
	must(t, err)
	if get(sh, pod, false)["k"] != "3" {
		t.Fatal("publish on default not seen through fallback")
	}
	must(t, s.SetItem(admin, sh, ItemInput{Key: "k", Value: str("sh")}))
	_, err = s.Publish(admin, sh, PublishInput{})
	must(t, err)
	if cfg := checkFetch(t, s, sh, pod, false); cfg.Cluster != "sh" || cfg.Configurations["k"] != "sh" {
		t.Fatalf("cluster's own release: %+v", cfg)
	}
}

func TestFetchCacheFollowsPublicLayers(t *testing.T) {
	s, admin := newTestService(t)
	for _, a := range []string{"infra", "order"} {
		_, err := s.CreateApp(admin, App{ID: a})
		must(t, err)
	}
	for _, f := range []string{"properties", "yaml"} {
		name := "common." + f
		must(t, s.CreateNamespace(admin, Namespace{App: "infra", Name: name, Format: f, Public: true}))
		pub := Scope{"infra", "DEV", "default", name}
		osc := Scope{"order", "DEV", "default", name}
		set := func(sc Scope, props map[string]string, yaml string) {
			t.Helper()
			if f == "yaml" {
				must(t, s.SetItem(admin, sc, ItemInput{Key: formats.ContentKey, Value: str(yaml)}))
				return
			}
			for k, v := range props {
				must(t, s.SetItem(admin, sc, ItemInput{Key: k, Value: str(v)}))
			}
		}
		set(pub, map[string]string{"host": "a", "port": "1"}, "host: a\nport: 1\n")
		_, err := s.Publish(admin, pub, PublishInput{})
		must(t, err)
		_, err = s.LinkNamespace(admin, "order", LinkInput{App: "infra", Namespace: name})
		must(t, err)
		ci := ClientInfo{ID: "o1"}
		checkFetch(t, s, osc, ci, false)

		// the public layer changes: the associated app's cache must follow
		set(pub, map[string]string{"host": "b"}, "host: b\nport: 1\n")
		_, err = s.Publish(admin, pub, PublishInput{})
		must(t, err)
		checkFetch(t, s, osc, ci, false)

		// the app overrides a key
		set(osc, map[string]string{"port": "2"}, "port: 2\n")
		_, err = s.Publish(admin, osc, PublishInput{})
		must(t, err)
		checkFetch(t, s, osc, ci, false)

		// gray on the public layer reaches matching clients only
		set(pub, map[string]string{"host": "c"}, "host: c\nport: 1\n")
		_, err = s.Publish(admin, pub, PublishInput{Gray: &GrayRules{Labels: []string{"canary"}}})
		must(t, err)
		g := checkFetch(t, s, osc, ClientInfo{ID: "o2", Labels: []string{"canary"}}, false)
		p := checkFetch(t, s, osc, ci, false)
		if !g.Gray || p.Gray || g.ReleaseID == p.ReleaseID {
			t.Fatalf("%s: gray through association: %+v %+v", f, g, p)
		}
	}
}

func TestFetchCacheIsBounded(t *testing.T) {
	c := &nsCache{}
	for i := 0; i < 3*maxFetches; i++ {
		c.storeFetch(fetchKey{own: layerKey{id: int64(i)}}, &Fetched{})
	}
	n := 0
	c.fetches.Range(func(_, _ any) bool { n++; return true })
	if n == 0 || n > maxFetches {
		t.Fatalf("%d responses kept, limit %d", n, maxFetches)
	}
}

// Replicas compute the same bytes and a publish on one replica reaches
// the cached responses of the others.
func TestClusterFetchCache(t *testing.T) {
	needCluster(t)
	ns := nodes(t, 2)
	a, b := ns[0], ns[1]
	admin, err := a.Login("admin", "admin123")
	must(t, err)
	_, err = a.CreateApp(admin, App{ID: "shop"})
	must(t, err)
	sc := Scope{"shop", "DEV", "default", "application"}
	must(t, a.SetItem(admin, sc, ItemInput{Key: "k", Value: str("v0")}))
	must(t, a.SetItem(admin, sc, ItemInput{Key: "s", Value: str("pw"), Secret: true}))
	_, err = a.Publish(admin, sc, PublishInput{})
	must(t, err)
	ci := ClientInfo{ID: "pod-1"}
	for _, authorized := range []bool{false, true} {
		fa, err := a.Fetch(sc, ci, authorized)
		must(t, err)
		fb, err := b.Fetch(sc, ci, authorized)
		must(t, err)
		if !bytes.Equal(fa.JSON, fb.JSON) || fa.ETag != fb.ETag {
			t.Fatalf("replicas disagree:\n%s\n%s", fa.JSON, fb.JSON)
		}
	}
	must(t, a.SetItem(admin, sc, ItemInput{Key: "k", Value: str("v1")}))
	_, err = a.Publish(admin, sc, PublishInput{})
	must(t, err)
	eventually(t, 3*time.Second, "publish reaches b's cached response", func() bool {
		f, err := b.Fetch(sc, ci, false)
		return err == nil && bytes.Contains(f.JSON, []byte(`"k":"v1"`))
	})
	checkFetch(t, b, sc, ci, false)
	checkFetch(t, b, sc, ci, true)
}

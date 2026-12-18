package httpapi

import (
	"bufio"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// Public namespaces over real HTTP: associate, override, and an SSE watcher
// on the associating app is pushed when the owning app publishes.
func TestPublicNamespaceOverHTTP(t *testing.T) {
	e := setup(t)
	e.do("POST", "/api/login", map[string]string{"username": "admin", "password": "admin123"}, 200)
	e.do("POST", "/api/apps", map[string]string{"id": "infra"}, 200)
	e.do("POST", "/api/apps", map[string]string{"id": "demo"}, 200)
	e.do("POST", "/api/apps/infra/namespaces", map[string]any{"name": "common.db", "public": true}, 200)
	pub := "/api/apps/infra/envs/DEV/clusters/default/namespaces/common.db"
	own := "/api/apps/demo/envs/DEV/clusters/default/namespaces/common.db"
	e.do("PUT", pub+"/items/db.url", map[string]any{"value": "jdbc:a"}, 200)
	e.do("PUT", pub+"/items/db.pool", map[string]any{"value": "10"}, 200)
	e.do("POST", pub+"/publish", nil, 200)

	var list []map[string]any
	json.Unmarshal(e.doRaw("GET", "/api/public-namespaces", nil, "", 200), &list)
	if len(list) != 1 || list[0]["name"] != "common.db" || list[0]["app"] != "infra" {
		t.Fatalf("public list %v", list)
	}
	e.do("POST", "/api/apps/demo/links", map[string]any{"app": "infra", "namespace": "common.db"}, 200)
	e.do("POST", "/api/apps/demo/links", map[string]any{"app": "infra", "namespace": "common.db"}, 409)
	var nss []map[string]any
	json.Unmarshal(e.doRaw("GET", "/api/apps/demo/namespaces", nil, "", 200), &nss)
	linked := false
	for _, n := range nss {
		if n["name"] == "common.db" && n["linkApp"] == "infra" {
			linked = true
		}
	}
	if !linked {
		t.Fatalf("namespaces %v", nss)
	}
	e.do("PUT", own+"/items/db.pool", map[string]any{"value": "50"}, 200)
	st := e.do("GET", own, nil, 200)
	if st["link"] == nil {
		t.Fatalf("state should carry the public layer: %v", st)
	}
	e.do("POST", own+"/publish", nil, 200)

	fetch := func() map[string]any {
		var cfg map[string]any
		resp, err := http.Get(e.srv.URL + "/v1/configs/demo/DEV/default/common.db")
		if err != nil {
			t.Fatal(err)
		}
		json.NewDecoder(resp.Body).Decode(&cfg)
		resp.Body.Close()
		return cfg
	}
	cfg := fetch()
	c := cfg["configurations"].(map[string]any)
	if c["db.url"] != "jdbc:a" || c["db.pool"] != "50" || len(cfg["layers"].([]any)) != 2 {
		t.Fatalf("merged fetch %v", cfg)
	}
	rid := int64(cfg["releaseId"].(float64))

	resp, err := http.Get(e.srv.URL + "/v1/watch?app=demo&env=DEV&ns=common.db:" + itoa(rid) + "&instance=w1")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	events := make(chan string, 10)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			if l := sc.Text(); strings.HasPrefix(l, "data: ") {
				events <- l[6:]
			}
		}
	}()
	time.Sleep(300 * time.Millisecond)
	e.do("PUT", pub+"/items/db.url", map[string]any{"value": "jdbc:b"}, 200)
	e.do("POST", pub+"/publish", nil, 200)
	select {
	case ev := <-events:
		if !strings.Contains(ev, "common.db") {
			t.Fatalf("event %s", ev)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("associated app not pushed when the public namespace was published")
	}
	cfg = fetch()
	c = cfg["configurations"].(map[string]any)
	if c["db.url"] != "jdbc:b" || c["db.pool"] != "50" {
		t.Fatalf("after public publish %v", c)
	}
	// long poll with the old id returns at once
	r, _ := http.Get(e.srv.URL + "/v1/notifications?app=demo&env=DEV&ns=common.db:" + itoa(rid) + "&timeout=1")
	b, _ := io.ReadAll(r.Body)
	r.Body.Close()
	if r.StatusCode != 200 || !strings.Contains(string(b), itoa(int64(cfg["releaseId"].(float64)))) {
		t.Fatalf("long poll %d %s", r.StatusCode, b)
	}
	e.do("DELETE", "/api/apps/infra/namespaces/common.db", nil, 409)
	e.do("DELETE", "/api/apps/demo/namespaces/common.db", nil, 200)
	e.do("DELETE", "/api/apps/infra/namespaces/common.db", nil, 200)
}

func TestReleaseControlsOverHTTP(t *testing.T) {
	e := setup(t)
	e.do("POST", "/api/login", map[string]string{"username": "admin", "password": "admin123"}, 200)
	e.do("POST", "/api/apps", map[string]string{"id": "demo"}, 200)
	e.do("PUT", ns+"/items/k", map[string]any{"value": "1"}, 200)

	// an app freeze blocks a normal publish with a 409 carrying the gate
	end := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	f := e.do("POST", "/api/freezes", map[string]any{"app": "demo", "env": "DEV", "endAt": end, "reason": "大促封版"}, 200)
	body := e.do("POST", ns+"/publish", map[string]any{"title": "x"}, 409)
	gate, _ := body["gate"].(map[string]any)
	if gate == nil || gate["kind"] != "freeze" || gate["canOverride"] != true {
		t.Fatalf("gate body %v", body)
	}
	g := e.do("GET", ns+"/gate", nil, 200)
	if g["open"] != false {
		t.Fatalf("gate %v", g)
	}
	e.do("POST", ns+"/publish", map[string]any{"emergency": true}, 400)
	rel := e.do("POST", ns+"/publish", map[string]any{"emergency": true, "emergencyReason": "线上故障"}, 200)
	if !strings.Contains(rel["release"].(map[string]any)["comment"].(string), "紧急发布") {
		t.Fatalf("emergency release %v", rel)
	}
	e.do("DELETE", "/api/freezes/"+itoa(int64(f["id"].(float64))), nil, 200)

	// release windows round trip
	e.do("PUT", "/api/apps/demo/envs/DEV/release-policy", map[string]any{"tz": "Mars/Base"}, 400)
	pol := e.do("PUT", "/api/apps/demo/envs/DEV/release-policy", map[string]any{"tz": "Asia/Shanghai",
		"windows": []map[string]any{{"days": []int{1, 2, 3, 4, 5, 6, 7}, "start": "00:00", "end": "24:00"}}}, 200)
	if len(pol["windows"].([]any)) != 1 {
		t.Fatalf("policy %v", pol)
	}

	// scheduled publish, run by the scheduler
	e.do("PUT", ns+"/items/k", map[string]any{"value": "2"}, 200)
	at := time.Now().Add(time.Hour).UTC()
	res := e.do("POST", ns+"/publish", map[string]any{"title": "夜间", "scheduleAt": at.Format(time.RFC3339)}, 200)
	sch := res["schedule"].(map[string]any)
	if sch["status"] != "pending" {
		t.Fatalf("schedule %v", res)
	}
	st := e.do("GET", ns, nil, 200)
	if st["schedule"] == nil {
		t.Fatal("state should show the schedule")
	}
	var lst []map[string]any
	json.Unmarshal(e.doRaw("GET", "/api/schedules?app=demo&status=pending", nil, "", 200), &lst)
	if len(lst) != 1 {
		t.Fatalf("list %v", lst)
	}
	if n := e.svc.RunDue(at.Add(time.Second)); n != 1 {
		t.Fatalf("RunDue %d", n)
	}
	one := e.do("GET", "/api/schedules/"+itoa(int64(sch["id"].(float64))), nil, 200)
	if one["status"] != "done" {
		t.Fatalf("after run %v", one)
	}
	resp, _ := http.Get(e.srv.URL + "/v1/configs/demo/DEV/default/application")
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(b), `"k":"2"`) {
		t.Fatalf("scheduled release not served: %s", b)
	}

	// full publish during gray needs a strategy
	e.do("PUT", ns+"/items/k", map[string]any{"value": "g"}, 200)
	e.do("POST", ns+"/publish", map[string]any{"gray": map[string]any{"percent": 50}}, 200)
	e.do("PUT", ns+"/items/k", map[string]any{"value": "3"}, 200)
	e.do("POST", ns+"/publish", nil, 409)
	e.do("POST", ns+"/publish", map[string]any{"grayStrategy": "bogus"}, 400)
	e.do("POST", ns+"/publish", map[string]any{"grayStrategy": "end"}, 200)
}

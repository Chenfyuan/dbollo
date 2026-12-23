package httpapi

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Chenfyuan/dbollo/server/internal/core"
)

func TestMetricGateOverHTTP(t *testing.T) {
	var value atomic.Value
	value.Store("0.01")
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1,"` + value.Load().(string) + `"]}]}}`))
	}))
	defer prom.Close()
	e := setupWith(t, core.Options{ClientAuth: core.AuthPolicy{Default: core.AuthOff},
		MetricSources: []core.MetricSourceConfig{{Name: "default", URL: prom.URL}}})
	e.do("POST", "/api/login", map[string]string{"username": "admin", "password": "admin123"}, 200)
	e.do("POST", "/api/apps", map[string]string{"id": "demo"}, 200)
	e.do("PUT", ns+"/items/a", map[string]any{"value": "1"}, 200)
	e.do("POST", ns+"/publish", map[string]any{}, 200)
	e.do("PUT", ns+"/items/a", map[string]any{"value": "2"}, 200)

	st := e.do("GET", ns+"/rollout", nil, 200)
	if g := st["gate"].(map[string]any); g["enabled"] != false || len(st["sources"].([]any)) != 1 {
		t.Fatalf("empty state %v", st)
	}
	gate := map[string]any{"enabled": true, "checks": []map[string]any{{"name": "错误率", "query": `sum(rate(errors{pod=~"{{grayIDs}}"}[1m]))`, "op": "<", "threshold": 0.05}},
		"interval": 5, "observe": 10, "steps": []int{10, 50, 100}}
	ev := e.do("POST", ns+"/metric-gate/test", gate, 200)
	if ev["result"] != "pass" || ev["checks"].([]any)[0].(map[string]any)["value"].(float64) != 0.01 {
		t.Fatalf("test %v", ev)
	}
	e.do("PUT", ns+"/metric-gate", map[string]any{"enabled": true, "steps": []int{50, 10}}, 400)
	e.do("PUT", ns+"/metric-gate", gate, 200)
	e.do("POST", ns+"/rollout", map[string]any{}, 409) // no gray yet
	e.do("POST", ns+"/publish", map[string]any{"gray": map[string]any{"percent": 5}}, 200)
	ro := e.do("POST", ns+"/rollout", map[string]any{}, 200)
	if ro["mode"] != "auto" || ro["percent"].(float64) != 10 {
		t.Fatalf("start %v", ro)
	}
	s := e.do("GET", ns, nil, 200)
	if s["gray"].(map[string]any)["rules"].(map[string]any)["percent"].(float64) != 10 || s["rollout"].(map[string]any)["status"] != "running" {
		t.Fatalf("namespace state %v", s["rollout"])
	}
	e.do("POST", ns+"/rollout/pause", nil, 200)
	e.do("POST", ns+"/rollout/pause", nil, 409)
	e.do("POST", ns+"/rollout/resume", nil, 200)
	e.do("POST", ns+"/rollout/stop", nil, 200)
	e.do("POST", ns+"/rollout/nope", nil, 404)
	if st := e.do("GET", ns+"/rollout", nil, 200); st["rollout"] == nil || st["rollout"].(map[string]any)["mode"] != "watch" {
		t.Fatalf("after stop %v", st["rollout"])
	}

	// Alertmanager posts with an alerts token
	tok := e.do("POST", "/api/apps/demo/tokens", map[string]string{"name": "am", "scope": "alerts"}, 200)["token"].(string)
	e.doRaw("GET", "/api/apps/demo", nil, tok, 401) // not a management token
	body := map[string]any{"version": "4", "status": "firing", "alerts": []map[string]any{{"status": "firing",
		"labels": map[string]string{"alertname": "Errors", "dbollo_env": "DEV", "dbollo_namespace": "application"}, "fingerprint": "abc"}}}
	e.doRaw("POST", "/api/alerts", body, "", 401)
	res := e.doRaw("POST", "/api/alerts", body, tok, 200)
	if !strings.Contains(string(res), `"accepted":1`) {
		t.Fatalf("alerts %s", res)
	}

	resp, err := http.Get(e.srv.URL + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(b), `dbollo_gate_evaluations_total{result="fail"}`) || !strings.Contains(string(b), "dbollo_gate_aborts_total") {
		t.Fatal("gate metrics missing")
	}
}

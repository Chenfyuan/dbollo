package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestReleaseTagsOverHTTP(t *testing.T) {
	e := setup(t)
	e.do("POST", "/api/login", map[string]string{"username": "admin", "password": "admin123"}, 200)
	e.do("POST", "/api/apps", map[string]string{"id": "demo"}, 200)
	e.do("PUT", ns+"/items/model", map[string]any{"value": "small"}, 200)
	v1 := e.do("POST", ns+"/publish", map[string]any{"title": "v1"}, 200)["release"].(map[string]any)
	e.do("PUT", ns+"/items/model", map[string]any{"value": "large"}, 200)
	e.do("POST", ns+"/publish", map[string]any{"title": "v2"}, 200)

	e.do("PUT", ns+"/tags/Bad", map[string]any{"releaseId": v1["id"]}, 400)
	tag := e.do("PUT", ns+"/tags/stable", map[string]any{"releaseId": v1["id"], "comment": "known good"}, 200)
	if tag["version"].(float64) != 1 {
		t.Fatalf("%v", tag)
	}
	if b := string(e.doRaw("GET", ns+"/tags", nil, "", 200)); !strings.Contains(b, `"name":"stable"`) {
		t.Fatal(b)
	}

	fetch := func(q string) map[string]any {
		resp, err := http.Get(e.srv.URL + "/v1/configs/demo/DEV/default/application?instance=p1" + q)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		json.NewDecoder(resp.Body).Decode(&out)
		return out
	}
	if c := fetch("&tag=stable"); c["configurations"].(map[string]any)["model"] != "small" || c["tag"] != "stable" {
		t.Fatalf("tagged: %v", c)
	}
	if c := fetch(""); c["configurations"].(map[string]any)["model"] != "large" || c["tag"] != nil {
		t.Fatalf("untagged: %v", c)
	}
	// an invalid tag parameter is ignored rather than rejected
	if c := fetch("&tag=NOT%20VALID"); c["configurations"].(map[string]any)["model"] != "large" {
		t.Fatalf("invalid tag: %v", c)
	}

	e.do("DELETE", ns+"/tags/stable", nil, 200)
	e.do("DELETE", ns+"/tags/stable", nil, 404)
	if c := fetch("&tag=stable"); c["configurations"].(map[string]any)["model"] != "large" {
		t.Fatalf("after delete: %v", c)
	}
}

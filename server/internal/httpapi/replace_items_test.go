package httpapi

import (
	"reflect"
	"testing"
)

func TestReplaceItems(t *testing.T) {
	e := setup(t)
	e.do("POST", "/api/login", map[string]string{"username": "admin", "password": "admin123"}, 200)
	e.do("POST", "/api/apps", map[string]string{"id": "demo"}, 200)
	e.do("PUT", ns+"/items/keep", map[string]any{"value": "1", "comment": "old"}, 200)
	e.do("PUT", ns+"/items/change", map[string]any{"value": "a"}, 200)
	e.do("PUT", ns+"/items/drop", map[string]any{"value": "x"}, 200)
	e.do("POST", ns+"/publish", map[string]any{"title": "v1"}, 200)

	body := map[string]any{"items": []map[string]any{
		{"key": "keep", "value": "1", "comment": "new comment"},
		{"key": "change", "value": "b"},
		{"key": "db.password", "value": "s3cret", "secret": true},
	}}
	// dry run reports and changes nothing
	dry := map[string]any{"items": body["items"], "dryRun": true}
	r := e.do("PUT", ns+"/items", dry, 200)
	want := map[string]any{"added": []any{"db.password"}, "changed": []any{"change"}, "removed": []any{"drop"}, "comments": float64(1), "unchanged": float64(0)}
	if !reflect.DeepEqual(r, want) {
		t.Fatalf("dry run = %v", r)
	}
	if st := e.do("GET", ns, nil, 200); len(st["changes"].([]any)) != 0 {
		t.Fatalf("dry run changed the draft: %v", st["changes"])
	}
	if r := e.do("PUT", ns+"/items", body, 200); !reflect.DeepEqual(r, want) {
		t.Fatalf("replace = %v", r)
	}
	st := e.do("GET", ns, nil, 200)
	items := map[string]map[string]any{}
	for _, it := range st["items"].([]any) {
		m := it.(map[string]any)
		items[m["key"].(string)] = m
	}
	if len(items) != 3 || items["keep"]["comment"] != "new comment" || items["change"]["value"] != "b" || items["db.password"]["secret"] != true || items["db.password"]["value"] == "s3cret" {
		t.Fatalf("draft after replace: %v", items)
	}
	// the same body again changes nothing
	again := e.do("PUT", ns+"/items", body, 200)
	if len(again["added"].([]any))+len(again["changed"].([]any))+len(again["removed"].([]any)) != 0 || again["unchanged"] != float64(3) {
		t.Fatalf("second replace = %v", again)
	}
	// turning a secret back into a plain value counts as a change
	body["items"].([]map[string]any)[2]["secret"] = false
	if r := e.do("PUT", ns+"/items", body, 200); !reflect.DeepEqual(r["changed"], []any{"db.password"}) {
		t.Fatalf("secret flag change = %v", r)
	}
	// bad keys are rejected as a whole
	bad := e.do("PUT", ns+"/items", map[string]any{"items": []map[string]any{{"key": "ok", "value": "1"}, {"key": "bad key", "value": "2"}}}, 400)
	if len(bad["issues"].([]any)) != 1 {
		t.Fatalf("bad key = %v", bad)
	}
	e.do("PUT", ns+"/items", map[string]any{"items": []map[string]any{{"key": "nov"}}}, 400)

	// document formats take one item, whatever its key
	e.do("POST", "/api/apps/demo/namespaces", map[string]any{"name": "rules.yaml", "format": "yaml"}, 200)
	doc := "/api/apps/demo/envs/DEV/clusters/default/namespaces/rules.yaml"
	r = e.do("PUT", doc+"/items", map[string]any{"items": []map[string]any{{"key": "whatever", "value": "a: 1\n"}}}, 200)
	if !reflect.DeepEqual(r["added"], []any{"content"}) {
		t.Fatalf("yaml replace = %v", r)
	}
	e.do("PUT", doc+"/items", map[string]any{"items": []map[string]any{{"value": "a"}, {"value": "b"}}}, 400)
	// viewers may not replace
	e.do("POST", "/api/users", map[string]any{"username": "viewer1", "password": "viewer-pass-1"}, 200)
	e.do("PUT", "/api/apps/demo/members/viewer1", map[string]string{"role": "viewer"}, 200)
	e.do("POST", "/api/login", map[string]string{"username": "viewer1", "password": "viewer-pass-1"}, 200)
	e.do("PUT", ns+"/items", body, 403)
}

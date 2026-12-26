package httpapi

import (
	"strings"
	"testing"
)

func TestAgentTokenOverHTTP(t *testing.T) {
	e := setup(t)
	e.do("POST", "/api/login", map[string]string{"username": "admin", "password": "admin123"}, 200)
	e.do("POST", "/api/apps", map[string]string{"id": "demo"}, 200)
	e.do("PUT", ns+"/items/timeout", map[string]any{"value": "5s"}, 200)
	e.do("PUT", ns+"/items/key", map[string]any{"value": "sk-agent-hidden", "secret": true}, 200)
	rel := e.do("POST", ns+"/publish", map[string]any{"title": "v1"}, 200)["release"].(map[string]any)
	tok := e.do("POST", "/api/apps/demo/tokens", map[string]string{"name": "copilot", "scope": "mcp:draft"}, 200)["token"].(string)

	if me := string(e.doRaw("GET", "/api/me", nil, tok, 200)); !strings.Contains(me, `"agent":true`) || !strings.Contains(me, "agent:copilot") {
		t.Fatalf("me: %s", me)
	}
	if st := string(e.doRaw("GET", ns, nil, tok, 200)); strings.Contains(st, "sk-agent-hidden") {
		t.Fatal("secret in state for agent")
	}
	e.doRaw("PUT", ns+"/items/timeout", map[string]any{"value": "9s"}, tok, 200)
	out := string(e.doRaw("POST", ns+"/publish", map[string]any{"title": "agent"}, tok, 200))
	if !strings.Contains(out, `"request"`) || strings.Contains(out, `"release"`) {
		t.Fatalf("agent publish: %s", out)
	}
	for _, c := range []struct{ method, path string }{
		{"POST", ns + "/items/key/reveal"},
		{"POST", ns + "/rollback"},
		{"PUT", ns + "/tags/stable"},
		{"POST", "/api/requests/1/approve"},
		{"POST", "/api/export"},
		{"POST", "/api/apps/demo/tokens"},
	} {
		b := string(e.doRaw(c.method, c.path, map[string]any{"releaseId": rel["id"]}, tok, 403))
		if !strings.Contains(b, "agent_not_allowed") {
			t.Fatalf("%s %s: %s", c.method, c.path, b)
		}
	}
	// the request is listed with the agent as author
	if l := string(e.doRaw("GET", "/api/requests?status=open", nil, tok, 200)); !strings.Contains(l, `"author":"agent:copilot"`) {
		t.Fatalf("requests: %s", l)
	}
}

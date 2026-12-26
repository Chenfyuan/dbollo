package mcpserver

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Chenfyuan/dbollo/server/internal/core"
)

func draftServer(t *testing.T, f *fixture, tok string) *Server {
	t.Helper()
	s, err := New(Options{Base: f.dbollo.URL, Fixed: WithToken(f.dbollo.URL, tok, 5*time.Second), Drafts: true})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestDraftToolsWithAgentToken(t *testing.T) {
	f := setup(t)
	// the fixture fails the test on any non-GET; this test writes on purpose
	f.allowWrites = true
	admin := &core.Principal{User: "admin", Admin: true}
	tok, err := f.svc.CreateToken(admin, "orders", "copilot", core.ScopeDraft, "DEV")
	if err != nil {
		t.Fatal(err)
	}
	cs := connect(t, draftServer(t, f, tok.Secret))

	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tl := range res.Tools {
		names = append(names, tl.Name)
		if slices.Contains(DraftToolNames, tl.Name) && tl.Annotations.ReadOnlyHint {
			t.Errorf("%s is marked read-only", tl.Name)
		}
	}
	for _, n := range append(slices.Clone(ToolNames), DraftToolNames...) {
		if !slices.Contains(names, n) {
			t.Errorf("missing tool %s", n)
		}
	}
	for _, w := range []string{"approve", "rollback", "reveal", "publish_release"} {
		for _, n := range names {
			if strings.Contains(n, w) {
				t.Errorf("tool %s should not exist", n)
			}
		}
	}

	dev := map[string]any{"app": "orders", "env": "DEV"}
	with := func(kv ...any) map[string]any {
		m := map[string]any{}
		for k, v := range dev {
			m[k] = v
		}
		for i := 0; i < len(kv); i += 2 {
			m[kv[i].(string)] = kv[i+1]
		}
		return m
	}
	ok(t, cs, "set_draft_item", with("key", "retry.max", "value", "3", "comment", "重试次数"))
	// a comment-only edit keeps the value and comment logic intact
	ok(t, cs, "set_draft_item", with("key", "timeout", "value", "50"))
	st := ok(t, cs, "get_config", with("draft", true))
	if !strings.Contains(st, "retry.max") || !strings.Contains(st, `"50"`) {
		t.Fatalf("draft after edits:\n%s", st)
	}
	out := ok(t, cs, "submit_change_request", with("title", "调大重试", "description", "下游偶发超时"))
	if !strings.Contains(out, `"request"`) || !strings.Contains(out, "agent:copilot") {
		t.Fatalf("submit:\n%s", out)
	}
	// nothing live yet
	cfg, err := f.svc.FetchConfig(core.Scope{App: "orders", Env: "DEV", Cluster: "default", NS: "application"}, core.ClientInfo{ID: "x"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, live := cfg.Configurations["retry.max"]; live {
		t.Fatal("agent change went live without approval")
	}
	// the DEV token cannot touch PRO
	if _, isErr := call(t, cs, "set_draft_item", map[string]any{"app": "orders", "env": "PRO", "key": "k", "value": "v"}); !isErr {
		t.Fatal("DEV agent wrote PRO")
	}
	// a secret can be replaced but never read
	ok(t, cs, "set_draft_item", with("key", "payment.api-key", "value", "sk-new-from-user", "secret", true))
	if st := ok(t, cs, "get_config", with("draft", true)); strings.Contains(st, "sk-new-from-user") {
		t.Fatal("secret readable after write")
	}
	ok(t, cs, "delete_draft_item", with("key", "retry.max"))
	ok(t, cs, "discard_draft", dev)
}

func TestDraftToolsAbsentByDefault(t *testing.T) {
	f := setup(t)
	cs := connect(t, tokenServer(t, f, f.readToken))
	_, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "set_draft_item", Arguments: map[string]any{"app": "orders", "env": "DEV", "key": "k", "value": "v"}})
	if err == nil || !strings.Contains(err.Error(), "unknown tool") {
		t.Fatalf("draft tool callable without --drafts: %v", err)
	}
	// and the read-only client cannot write even when asked to
	d := WithToken(f.dbollo.URL, f.readToken, 5*time.Second)
	if err := d.Write(context.Background(), "PUT", "/api/apps/orders/envs/DEV/clusters/default/namespaces/application/items/k", map[string]string{"value": "v"}, nil); err == nil {
		t.Fatal("read-only client wrote")
	}
}

func TestDraftTransportFence(t *testing.T) {
	ns := "/api/apps/a/envs/DEV/clusters/default/namespaces/application"
	for _, c := range [][2]string{{"PUT", ns + "/items/k"}, {"DELETE", ns + "/items/k"}, {"POST", ns + "/publish"}, {"POST", ns + "/discard"}} {
		if !draftWrite(c[0], c[1]) {
			t.Errorf("%v should pass", c)
		}
	}
	for _, c := range [][2]string{{"POST", ns + "/rollback"}, {"POST", ns + "/items/k/reveal"}, {"POST", "/api/requests/1/approve"}, {"PUT", ns + "/tags/stable"}, {"PUT", ns + "/gray"}, {"POST", "/api/export"}, {"PUT", ns + "/items/a/b"}} {
		if draftWrite(c[0], c[1]) {
			t.Errorf("%v should be refused", c)
		}
	}
}

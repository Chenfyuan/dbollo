package core

import (
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestAgentTokenLimits(t *testing.T) {
	s, admin := newTestService(t)
	lead := addUser(t, s, admin, "lead")
	_, err := s.CreateApp(admin, App{ID: "shop"})
	must(t, err)
	must(t, s.SetMember(admin, "shop", "lead", RoleOwner))
	sc := Scope{"shop", "DEV", "default", "application"}
	must(t, s.SetItem(admin, sc, ItemInput{Key: "db.password", Value: str("s3cret"), Secret: true}))
	must(t, s.SetItem(admin, sc, ItemInput{Key: "timeout", Value: str("5s")}))
	v1, err := s.Publish(admin, sc, PublishInput{Title: "v1"})
	must(t, err)

	tok, err := s.CreateToken(admin, "shop", "copilot", ScopeDraft, "DEV")
	must(t, err)
	agent, err := s.TokenPrincipal(tok.Secret)
	must(t, err)
	if !agent.Agent || agent.Name() != "agent:copilot" {
		t.Fatalf("principal %+v", agent)
	}

	// edits the draft
	must(t, s.SetItem(agent, sc, ItemInput{Key: "timeout", Value: str("8s")}))
	// the namespace does not require approval, but an agent's publish
	// still only opens a change request
	res, err := s.Publish(agent, sc, PublishInput{Title: "raise timeout"})
	must(t, err)
	if res.Request == nil || res.Release != nil {
		t.Fatalf("agent published directly: %+v", res)
	}
	if res.Request.Author != "agent:copilot" {
		t.Fatalf("author %q", res.Request.Author)
	}
	if _, err := s.Publish(agent, sc, PublishInput{Override: Override{Emergency: true, Reason: "x"}}); err == nil {
		t.Fatal("agent emergency release")
	}
	// cannot approve, not even someone else's request
	if _, err := s.Approve(agent, res.Request.ID, ApproveInput{}); err == nil {
		t.Fatal("agent approved")
	}
	// a person approves and it goes live
	_, err = s.Approve(lead, res.Request.ID, ApproveInput{Comment: "ok"})
	must(t, err)
	cfg, err := s.FetchConfig(sc, ClientInfo{ID: "x"}, false)
	must(t, err)
	if cfg.Configurations["timeout"] != "8s" {
		t.Fatalf("approved change not live: %v", cfg.Configurations)
	}

	// never sees secret values
	if _, err := s.RevealItem(agent, sc, "db.password"); err == nil {
		t.Fatal("agent revealed a secret")
	}
	st, err := s.NamespaceState(agent, sc)
	must(t, err)
	for _, it := range st.Items {
		if it.Key == "db.password" && it.Value != Mask {
			t.Fatalf("secret in state: %q", it.Value)
		}
	}
	// cannot unmark a secret and keep its value (that would show it)
	if err := s.SetItem(agent, sc, ItemInput{Key: "db.password", Secret: false}); err == nil {
		t.Fatal("agent unmasked a secret")
	}
	// may replace it with a new value it chose
	must(t, s.SetItem(agent, sc, ItemInput{Key: "db.password", Value: str("new-one"), Secret: true}))

	// limited to its environment, no rollback, no tags, no tokens
	if err := s.SetItem(agent, Scope{"shop", "PRO", "default", "application"}, ItemInput{Key: "k", Value: str("v")}); err == nil {
		t.Fatal("DEV agent wrote PRO")
	}
	if _, err := s.CreateToken(agent, "shop", "more", ScopeOpenWrite, ""); err == nil {
		t.Fatal("agent created a token")
	}

	// the audit log names the agent
	var actor string
	must(t, s.DB.QueryRow(`SELECT actor FROM audit WHERE action = 'item.set' ORDER BY id DESC LIMIT 1`).Scan(&actor))
	if actor != "agent:copilot" {
		t.Fatalf("audit actor %q", actor)
	}
	_ = v1
}

func TestAgentWriteAllowlist(t *testing.T) {
	ns := "/api/apps/shop/envs/DEV/clusters/default/namespaces/application"
	ok := [][2]string{
		{http.MethodGet, ns}, {http.MethodGet, "/api/audit"},
		{http.MethodPut, ns + "/items/timeout"}, {http.MethodPut, ns + "/items/a%2Fb"}, {http.MethodDelete, ns + "/items/timeout"},
		{http.MethodPut, ns + "/items"}, {http.MethodPut, ns + "/text"}, {http.MethodPost, ns + "/discard"},
		{http.MethodPost, ns + "/publish"}, {http.MethodPost, "/api/schema/check"},
	}
	no := [][2]string{
		{http.MethodPost, ns + "/rollback"}, {http.MethodPost, ns + "/items/timeout/reveal"},
		{http.MethodPut, ns + "/tags/stable"}, {http.MethodPut, ns + "/gray"}, {http.MethodPost, ns + "/gray/promote"},
		{http.MethodPost, ns + "/gray/abort"}, {http.MethodPut, ns + "/metric-gate"}, {http.MethodPost, ns + "/rollout"},
		{http.MethodPut, ns + "/items/timeout/expiry"}, {http.MethodPost, "/api/requests/1/approve"},
		{http.MethodPost, "/api/requests/1/reject"}, {http.MethodPost, "/api/export"}, {http.MethodPost, "/api/import"},
		{http.MethodPost, "/api/sync"}, {http.MethodPost, "/api/apps/shop/tokens"}, {http.MethodPut, "/api/apps/shop/namespaces/application"},
		{http.MethodPost, "/api/freezes"}, {http.MethodPost, "/api/schedules/1/cancel"}, {http.MethodPut, "/api/apps/shop/members/x"},
		{http.MethodPost, "/api/me/password"}, {http.MethodPut, ns + "/items/a/b"},
	}
	for _, c := range ok {
		if !AgentWriteAllowed(c[0], c[1]) {
			t.Errorf("%s %s should be allowed", c[0], c[1])
		}
	}
	for _, c := range no {
		if AgentWriteAllowed(c[0], c[1]) {
			t.Errorf("%s %s should be refused", c[0], c[1])
		}
	}
}

func TestOnlyOwnersCreateAgentTokens(t *testing.T) {
	s, admin := newTestService(t)
	dev := addUser(t, s, admin, "dev")
	_, err := s.CreateApp(admin, App{ID: "shop"})
	must(t, err)
	must(t, s.SetMember(admin, "shop", "dev", RoleEditor))
	if _, err := s.CreateToken(dev, "shop", "x", ScopeDraft, ""); !errors.Is(err, ErrForbidden) {
		t.Fatalf("editor created an agent token: %v", err)
	}
	if _, err := s.CreateToken(admin, "shop", "x", "mcp:everything", ""); err == nil || !strings.Contains(err.Error(), "mcp:draft") {
		t.Fatalf("bad scope: %v", err)
	}
}

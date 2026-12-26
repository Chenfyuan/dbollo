package core

import (
	"errors"
	"strings"
	"testing"

	"github.com/Chenfyuan/dbollo/server/internal/formats"
)

func TestPromptNamespace(t *testing.T) {
	s, admin := newTestService(t)
	_, err := s.CreateApp(admin, App{ID: "bot", Name: "客服"})
	must(t, err)
	if err := s.CreateNamespace(admin, Namespace{App: "bot", Name: "bad", Format: formats.Prompt, Schema: `{"properties":{"a.b":{}}}`}); err == nil {
		t.Fatal("dotted variable name accepted")
	}
	must(t, s.CreateNamespace(admin, Namespace{App: "bot", Name: "prompts", Format: formats.Prompt,
		Schema: `{"type":"object","properties":{"name":{"type":"string"}}}`}))
	sc := Scope{"bot", "DEV", "default", "prompts"}
	must(t, s.SetItem(admin, sc, ItemInput{Key: "greeting", Value: str("你好 {{name}}，今天是 {{date}}")}))
	must(t, s.SetItem(admin, sc, ItemInput{Key: "system", Value: str("你是客服助手。")}))

	st, err := s.NamespaceState(admin, sc)
	must(t, err)
	if len(st.Issues) != 1 || st.Issues[0].Path != "greeting" || len(st.Changes) != 2 {
		t.Fatalf("issues %+v changes %d", st.Issues, len(st.Changes))
	}
	var br *BadRequest
	if _, err := s.Publish(admin, sc, PublishInput{Title: "v1"}); !errors.As(err, &br) || !strings.Contains(br.Issues[0].Message, "date") {
		t.Fatalf("undeclared variable published: %v", err)
	}
	ns, err := s.namespace("bot", "prompts")
	must(t, err)
	ns.Schema = `{"type":"object","properties":{"name":{"type":"string"},"date":{"type":"string"}}}`
	must(t, s.UpdateNamespace(admin, *ns))
	_, err = s.Publish(admin, sc, PublishInput{Title: "v1"})
	must(t, err)

	cfg, err := s.FetchConfig(sc, ClientInfo{ID: "t"}, true)
	must(t, err)
	if cfg.Format != formats.Prompt || cfg.Configurations["greeting"] != "你好 {{name}}，今天是 {{date}}" || len(cfg.Configurations) != 2 {
		t.Fatalf("%+v", cfg)
	}

	// prompt values may be secret like properties items
	must(t, s.SetItem(admin, sc, ItemInput{Key: "system", Value: str("内部规则 {{name}}"), Secret: true}))
	_, err = s.Publish(admin, sc, PublishInput{Title: "v2"})
	must(t, err)
	cfg, err = s.FetchConfig(sc, ClientInfo{ID: "t"}, false)
	must(t, err)
	if _, ok := cfg.Configurations["system"]; ok || len(cfg.Redacted) != 1 {
		t.Fatalf("secret prompt leaked: %+v", cfg)
	}
}

func TestModelRouteNamespace(t *testing.T) {
	s, admin := newTestService(t)
	_, err := s.CreateApp(admin, App{ID: "bot", Name: "客服"})
	must(t, err)
	must(t, s.CreateNamespace(admin, Namespace{App: "bot", Name: "route", Format: formats.ModelRoute}))
	sc := Scope{"bot", "DEV", "default", "route"}
	// the key is ignored: the whole document is one item
	must(t, s.SetItem(admin, sc, ItemInput{Key: "anything", Value: str(`{"model":"big","temperature":5}`)}))
	var br *BadRequest
	if _, err := s.Publish(admin, sc, PublishInput{Title: "bad"}); !errors.As(err, &br) || br.Issues[0].Path != "/temperature" {
		t.Fatalf("out of range temperature published: %v", err)
	}
	must(t, s.ReplaceText(admin, sc, `{"model":"big","temperature":0.3,"fallbackModels":["small"]}`))
	_, err = s.Publish(admin, sc, PublishInput{Title: "v1"})
	must(t, err)
	f, err := s.Fetch(sc, ClientInfo{ID: "t"}, true)
	must(t, err)
	if f.Format != formats.ModelRoute || !strings.Contains(string(f.Raw), `"model":"big"`) {
		t.Fatalf("%s %s", f.Format, f.Raw)
	}
}

func TestPromptAssociation(t *testing.T) {
	s, admin := newTestService(t)
	for _, id := range []string{"shared", "bot"} {
		_, err := s.CreateApp(admin, App{ID: id, Name: id})
		must(t, err)
	}
	must(t, s.CreateNamespace(admin, Namespace{App: "shared", Name: "ai.prompts", Format: formats.Prompt, Public: true,
		Schema: `{"properties":{"name":{}}}`}))
	pub := Scope{"shared", "DEV", "default", "ai.prompts"}
	must(t, s.SetItem(admin, pub, ItemInput{Key: "greeting", Value: str("你好 {{name}}")}))
	_, err := s.Publish(admin, pub, PublishInput{Title: "p1"})
	must(t, err)

	_, err = s.LinkNamespace(admin, "bot", LinkInput{App: "shared", Namespace: "ai.prompts"})
	must(t, err)
	sc := Scope{"bot", "DEV", "default", "ai.prompts"}
	// the override can use variables declared publicly
	must(t, s.SetItem(admin, sc, ItemInput{Key: "greeting", Value: str("{{name}}，欢迎回来")}))
	_, err = s.Publish(admin, sc, PublishInput{Title: "o1"})
	must(t, err)
	must(t, s.SetItem(admin, sc, ItemInput{Key: "bye", Value: str("再见 {{nick}}")}))
	if _, err := s.Publish(admin, sc, PublishInput{Title: "o2"}); err == nil {
		t.Fatal("variable declared nowhere published")
	}
	cfg, err := s.FetchConfig(sc, ClientInfo{ID: "t"}, true)
	must(t, err)
	if cfg.Configurations["greeting"] != "{{name}}，欢迎回来" {
		t.Fatalf("%+v", cfg.Configurations)
	}
}

// AI namespaces go through gray, approval, rollback and export/import like
// any other namespace, with their own checks applied at each step.
func TestAIFormatsReleaseFlows(t *testing.T) {
	s, admin := newTestService(t)
	lead := addUser(t, s, admin, "lead")
	_, err := s.CreateApp(admin, App{ID: "bot", Name: "客服"})
	must(t, err)
	must(t, s.SetMember(admin, "bot", "lead", RoleOwner))
	decl := `{"properties":{"name":{}}}`
	must(t, s.CreateNamespace(admin, Namespace{App: "bot", Name: "prompts", Format: formats.Prompt, Schema: decl}))
	must(t, s.CreateNamespace(admin, Namespace{App: "bot", Name: "route", Format: formats.ModelRoute}))
	ps := Scope{"bot", "DEV", "default", "prompts"}
	rs := Scope{"bot", "DEV", "default", "route"}
	get := func(sc Scope, ci ClientInfo, key string) string {
		cfg, err := s.FetchConfig(sc, ci, true)
		must(t, err)
		return cfg.Configurations[key]
	}

	// gray: only canary instances get the new prompt, then promote
	must(t, s.SetItem(admin, ps, ItemInput{Key: "hi", Value: str("你好 {{name}}")}))
	v1, err := s.Publish(admin, ps, PublishInput{Title: "v1"})
	must(t, err)
	must(t, s.SetItem(admin, ps, ItemInput{Key: "hi", Value: str("{{name}}，欢迎")}))
	_, err = s.Publish(admin, ps, PublishInput{Gray: &GrayRules{Labels: []string{"canary"}}})
	must(t, err)
	if get(ps, ClientInfo{ID: "a", Labels: []string{"canary"}}, "hi") != "{{name}}，欢迎" || get(ps, ClientInfo{ID: "b"}, "hi") != "你好 {{name}}" {
		t.Fatal("gray prompt not limited to canary")
	}
	_, err = s.PromoteGray(admin, ps, Override{})
	must(t, err)
	if get(ps, ClientInfo{ID: "b"}, "hi") != "{{name}}，欢迎" {
		t.Fatal("promote")
	}

	// rollback to v1 restores the old template
	_, err = s.Rollback(admin, ps, RollbackInput{ReleaseID: v1.Release.ID})
	must(t, err)
	if get(ps, ClientInfo{ID: "b"}, "hi") != "你好 {{name}}" {
		t.Fatal("rollback")
	}

	// approval: the request is checked when submitted
	ns, err := s.namespace("bot", "route")
	must(t, err)
	ns.RequireApproval = true
	must(t, s.UpdateNamespace(admin, *ns))
	must(t, s.ReplaceText(admin, rs, `{"model":"big","maxTokens":-1}`))
	if _, err := s.Publish(admin, rs, PublishInput{Title: "bad"}); err == nil {
		t.Fatal("invalid route submitted for approval")
	}
	must(t, s.ReplaceText(admin, rs, `{"model":"big","maxTokens":1024}`))
	res, err := s.Publish(admin, rs, PublishInput{Title: "route"})
	must(t, err)
	if res.Request == nil {
		t.Fatal("expected a change request")
	}
	_, err = s.Approve(lead, res.Request.ID, ApproveInput{Comment: "ok"})
	must(t, err)
	if !strings.Contains(get(rs, ClientInfo{ID: "b"}, formats.ContentKey), `"maxTokens":1024`) {
		t.Fatal("approved route not live")
	}

	// export and import keep the formats and the variable declaration
	b, err := s.Export(admin, ExportOptions{Apps: []string{"bot"}})
	must(t, err)
	dst, dadmin := newKeyedService(t, 0x33)
	rep, err := dst.Import(dadmin, roundTrip(t, b), ImportOptions{Publish: true})
	must(t, err)
	if !rep.OK {
		t.Fatalf("import %+v", rep)
	}
	got, err := dst.namespace("bot", "prompts")
	must(t, err)
	if got.Format != formats.Prompt || got.Schema != decl {
		t.Fatalf("imported namespace %+v", got)
	}
	cfg, err := dst.FetchConfig(ps, ClientInfo{ID: "x"}, true)
	must(t, err)
	if cfg.Format != formats.Prompt || cfg.Configurations["hi"] != "你好 {{name}}" {
		t.Fatalf("imported prompt %+v", cfg)
	}
}

package core

import (
	"strings"
	"testing"
)

func TestKeyHistory(t *testing.T) {
	s, admin := newTestService(t)
	lead := addUser(t, s, admin, "lead")
	_, err := s.CreateApp(admin, App{ID: "shop"})
	must(t, err)
	must(t, s.SetMember(admin, "shop", "lead", RoleOwner))
	sc := Scope{"shop", "DEV", "default", "application"}
	pub := func(title string) *Release {
		res, err := s.Publish(admin, sc, PublishInput{Title: title})
		must(t, err)
		return res.Release
	}
	must(t, s.SetItem(admin, sc, ItemInput{Key: "timeout", Value: str("5s")}))
	must(t, s.SetItem(admin, sc, ItemInput{Key: "other", Value: str("x")}))
	v1 := pub("v1")
	must(t, s.SetItem(admin, sc, ItemInput{Key: "other", Value: str("y")}))
	pub("v2 touches only other")
	must(t, s.SetItem(admin, sc, ItemInput{Key: "timeout", Value: str("8s")}))
	pub("v3")
	// a gray release that changes the key shows up, compared with its base
	must(t, s.SetItem(admin, sc, ItemInput{Key: "timeout", Value: str("9s")}))
	_, err = s.Publish(admin, sc, PublishInput{Title: "gray", Gray: &GrayRules{Percent: 10}})
	must(t, err)
	must(t, s.AbortGray(admin, sc))
	// rollback to v1 changes it back
	_, err = s.Rollback(admin, sc, RollbackInput{ReleaseID: v1.ID})
	must(t, err)
	// an approved release records the reviewer
	ns, _ := s.namespace("shop", "application")
	ns.RequireApproval = true
	must(t, s.UpdateNamespace(admin, *ns))
	must(t, s.SetItem(admin, sc, ItemInput{Key: "timeout", Value: str("10s")}))
	res, err := s.Publish(admin, sc, PublishInput{Title: "via approval"})
	must(t, err)
	_, err = s.Approve(lead, res.Request.ID, ApproveInput{Comment: "ok"})
	must(t, err)
	// deleting the key is the last change
	must(t, s.DeleteItem(admin, sc, "timeout"))
	res, err = s.Publish(admin, sc, PublishInput{Title: "drop timeout"})
	must(t, err)
	_, err = s.Approve(lead, res.Request.ID, ApproveInput{})
	must(t, err)

	h, err := s.KeyHistory(admin, sc, "timeout", 0)
	must(t, err)
	var got []string
	for _, c := range h {
		got = append(got, c.Kind+":"+c.Type+":"+c.Old+">"+c.New)
	}
	want := []string{
		"publish:deleted:10s>", "publish:modified:5s>10s", "rollback:modified:8s>5s",
		"gray:modified:8s>9s", "publish:modified:5s>8s", "publish:added:>5s",
	}
	if strings.Join(got, " | ") != strings.Join(want, " | ") {
		t.Fatalf("history\n got %v\nwant %v", got, want)
	}
	if h[1].ApprovedBy != "lead" || h[1].RequestID == 0 || h[5].ApprovedBy != "" {
		t.Fatalf("approval %+v / %+v", h[1], h[5])
	}
	if h, _ := s.KeyHistory(admin, sc, "timeout", 2); len(h) != 2 {
		t.Fatalf("limit: %d", len(h))
	}
	if h, _ := s.KeyHistory(admin, sc, "nope", 0); len(h) != 0 {
		t.Fatalf("unknown key: %+v", h)
	}

	// secrets are masked in history
	must(t, s.SetItem(admin, sc, ItemInput{Key: "token", Value: str("s3cret-1"), Secret: true}))
	res, err = s.Publish(admin, sc, PublishInput{})
	must(t, err)
	_, err = s.Approve(lead, res.Request.ID, ApproveInput{})
	must(t, err)
	must(t, s.SetItem(admin, sc, ItemInput{Key: "token", Value: str("s3cret-2"), Secret: true}))
	res, err = s.Publish(admin, sc, PublishInput{})
	must(t, err)
	_, err = s.Approve(lead, res.Request.ID, ApproveInput{})
	must(t, err)
	h, err = s.KeyHistory(admin, sc, "token", 0)
	must(t, err)
	if len(h) != 2 || !h[0].Secret || h[0].Old != Mask || h[0].New != Mask {
		t.Fatalf("secret history %+v", h)
	}
	for _, c := range h {
		if strings.Contains(c.Old+c.New, "s3cret") {
			t.Fatal("secret leaked")
		}
	}
	// viewers can read history; outsiders cannot
	out := addUser(t, s, admin, "outsider")
	if _, err := s.KeyHistory(out, sc, "timeout", 0); err == nil {
		t.Fatal("non member read history")
	}
}

func TestExplainValue(t *testing.T) {
	s, admin := newTestService(t)
	for _, id := range []string{"infra", "shop"} {
		_, err := s.CreateApp(admin, App{ID: id})
		must(t, err)
	}
	must(t, s.CreateNamespace(admin, Namespace{App: "infra", Name: "common.redis", Public: true}))
	pub := Scope{"infra", "DEV", "default", "common.redis"}
	must(t, s.SetItem(admin, pub, ItemInput{Key: "host", Value: str("redis.dev")}))
	must(t, s.SetItem(admin, pub, ItemInput{Key: "timeout", Value: str("3s")}))
	must(t, s.SetItem(admin, pub, ItemInput{Key: "password", Value: str("redis-pw"), Secret: true}))
	_, err := s.Publish(admin, pub, PublishInput{Title: "redis v1"})
	must(t, err)
	_, err = s.LinkNamespace(admin, "shop", LinkInput{App: "infra", Namespace: "common.redis"})
	must(t, err)
	sc := Scope{"shop", "DEV", "default", "common.redis"}
	must(t, s.SetItem(admin, sc, ItemInput{Key: "timeout", Value: str("10s")}))
	_, err = s.Publish(admin, sc, PublishInput{Title: "shop override"})
	must(t, err)

	ex, err := s.ExplainValue(admin, sc, "host")
	must(t, err)
	if !ex.Found || ex.Source != "public" || ex.Value != "redis.dev" || !strings.Contains(ex.Summary, "公共命名空间 infra 的 v1") {
		t.Fatalf("public: %+v", ex)
	}
	ex, err = s.ExplainValue(admin, sc, "timeout")
	must(t, err)
	if ex.Source != "override" || ex.Value != "10s" || len(ex.Notes) != 1 || !strings.Contains(ex.Notes[0], "被本应用覆盖") {
		t.Fatalf("override: %+v", ex)
	}
	if len(ex.History) != 1 || ex.History[0].New != "10s" {
		t.Fatalf("override history %+v", ex.History)
	}
	ex, err = s.ExplainValue(admin, sc, "password")
	must(t, err)
	if !ex.Secret || ex.Value != Mask {
		t.Fatalf("secret: %+v", ex)
	}
	ex, err = s.ExplainValue(admin, sc, "missing")
	must(t, err)
	if ex.Found || !strings.Contains(ex.Summary, "没有 missing") {
		t.Fatalf("missing: %+v", ex)
	}

	// own namespace, cluster fallback, gray, tag and draft notes
	app := Scope{"shop", "DEV", "default", "application"}
	must(t, s.SetItem(admin, app, ItemInput{Key: "mode", Value: str("a")}))
	r1, err := s.Publish(admin, app, PublishInput{})
	must(t, err)
	must(t, s.SetItem(admin, app, ItemInput{Key: "mode", Value: str("b")}))
	_, err = s.Publish(admin, app, PublishInput{})
	must(t, err)
	_, err = s.SetTag(admin, app, "stable", TagInput{ReleaseID: r1.Release.ID})
	must(t, err)
	must(t, s.SetItem(admin, app, ItemInput{Key: "mode", Value: str("c")}))
	_, err = s.Publish(admin, app, PublishInput{Gray: &GrayRules{Labels: []string{"canary"}}})
	must(t, err)
	must(t, s.SetItem(admin, app, ItemInput{Key: "mode", Value: str("d")}))

	ex, err = s.ExplainValue(admin, app, "mode")
	must(t, err)
	notes := strings.Join(ex.Notes, "\n")
	if ex.Source != "namespace" || ex.Value != "b" || !strings.Contains(notes, "灰度") || !strings.Contains(notes, "标签 stable") || !strings.Contains(notes, "草稿里改了") {
		t.Fatalf("own: %+v", ex)
	}
	must(t, s.CreateCluster(admin, "shop", "DEV", "sh"))
	ex, err = s.ExplainValue(admin, Scope{"shop", "DEV", "sh", "application"}, "mode")
	must(t, err)
	if ex.Value != "b" || !strings.Contains(ex.Summary, "回退到 default") || len(ex.Layers) != 1 || !ex.Layers[0].Fallback {
		t.Fatalf("fallback: %+v", ex)
	}
	// not published at all
	must(t, s.CreateNamespace(admin, Namespace{App: "shop", Name: "empty"}))
	ex, err = s.ExplainValue(admin, Scope{"shop", "DEV", "default", "empty"}, "x")
	must(t, err)
	if ex.Found || !strings.Contains(ex.Summary, "还没有发布过") {
		t.Fatalf("empty: %+v", ex)
	}
}

func TestExplainMergedDocument(t *testing.T) {
	s, admin := newTestService(t)
	for _, id := range []string{"infra", "shop"} {
		_, err := s.CreateApp(admin, App{ID: id})
		must(t, err)
	}
	must(t, s.CreateNamespace(admin, Namespace{App: "infra", Name: "common.route", Format: "json", Public: true}))
	pub := Scope{"infra", "DEV", "default", "common.route"}
	must(t, s.ReplaceText(admin, pub, `{"model":"big","timeoutMs":1000}`))
	_, err := s.Publish(admin, pub, PublishInput{})
	must(t, err)
	_, err = s.LinkNamespace(admin, "shop", LinkInput{App: "infra", Namespace: "common.route"})
	must(t, err)
	sc := Scope{"shop", "DEV", "default", "common.route"}
	must(t, s.ReplaceText(admin, sc, `{"timeoutMs":5000}`))
	_, err = s.Publish(admin, sc, PublishInput{})
	must(t, err)
	ex, err := s.ExplainValue(admin, sc, "anything")
	must(t, err)
	if ex.Key != "content" || ex.Source != "merged" || !strings.Contains(ex.Value, `"model": "big"`) || !strings.Contains(ex.Value, `"timeoutMs": 5000`) {
		t.Fatalf("%+v", ex)
	}
}

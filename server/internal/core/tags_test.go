package core

import (
	"errors"
	"testing"
)

func TestReleaseTags(t *testing.T) {
	s, admin := newTestService(t)
	dev := addUser(t, s, admin, "dev")
	_, err := s.CreateApp(admin, App{ID: "bot"})
	must(t, err)
	must(t, s.SetMember(admin, "bot", "dev", RoleEditor))
	sc := Scope{"bot", "DEV", "default", "application"}
	pub := func(v string) *Release {
		must(t, s.SetItem(admin, sc, ItemInput{Key: "model", Value: str(v)}))
		res, err := s.Publish(admin, sc, PublishInput{Title: v})
		must(t, err)
		return res.Release
	}
	v1 := pub("small")
	v2 := pub("large")
	get := func(tag string) (*ClientConfig, string) {
		cfg, err := s.FetchConfig(sc, ClientInfo{ID: "pod", Tag: tag}, false)
		must(t, err)
		return cfg, cfg.Configurations["model"]
	}

	// an unknown tag falls back to the head
	if _, m := get("stable"); m != "large" {
		t.Fatalf("no tag yet: %s", m)
	}
	if _, err := s.SetTag(dev, sc, "Stable!", TagInput{ReleaseID: v1.ID}); err == nil {
		t.Fatal("bad tag name accepted")
	}
	tag, err := s.SetTag(dev, sc, "stable", TagInput{ReleaseID: v1.ID, Comment: "known good"})
	must(t, err)
	if tag.Version != v1.Version {
		t.Fatalf("%+v", tag)
	}
	cfg, m := get("stable")
	if m != "small" || cfg.Tag != "stable" || cfg.ReleaseID != v1.ID {
		t.Fatalf("tagged client got %s %+v", m, cfg)
	}
	if _, m := get(""); m != "large" {
		t.Fatalf("untagged client got %s", m)
	}
	if _, err := s.SetTag(dev, sc, "stable", TagInput{ReleaseID: v1.ID}); err == nil {
		t.Fatal("moving a tag to where it is should conflict")
	}

	// moving the tag forward, then back, is how a team using tags rolls out and back
	_, err = s.SetTag(dev, sc, "stable", TagInput{ReleaseID: v2.ID})
	must(t, err)
	if _, m := get("stable"); m != "large" {
		t.Fatal("move forward")
	}
	_, err = s.SetTag(dev, sc, "stable", TagInput{ReleaseID: v1.ID})
	must(t, err)
	if _, m := get("stable"); m != "small" {
		t.Fatal("move back")
	}

	// a tag wins over a gray release, which only applies to untagged clients
	must(t, s.SetItem(admin, sc, ItemInput{Key: "model", Value: str("huge")}))
	_, err = s.Publish(admin, sc, PublishInput{Gray: &GrayRules{Percent: 100}})
	must(t, err)
	if _, m := get("stable"); m != "small" {
		t.Fatal("tag should win over gray")
	}
	if _, m := get(""); m != "huge" {
		t.Fatal("gray applies to untagged clients")
	}
	must(t, s.AbortGray(admin, sc))

	// change notifications follow the tag
	ch, err := s.Changed("bot", "DEV", "default", ClientInfo{ID: "pod", Tag: "stable"}, map[string]int64{"application": v2.ID})
	must(t, err)
	if len(ch) != 1 || ch[0].ReleaseID != v1.ID || ch[0].Tag != "stable" {
		t.Fatalf("%+v", ch)
	}

	st, err := s.NamespaceState(admin, sc)
	must(t, err)
	if len(st.Tags) != 1 || st.Tags[0].Name != "stable" || st.Tags[0].UpdatedBy != "dev" {
		t.Fatalf("%+v", st.Tags)
	}

	// releases of another scope cannot be tagged
	other := Scope{"bot", "FAT", "default", "application"}
	if _, err := s.SetTag(admin, other, "stable", TagInput{ReleaseID: v1.ID}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross scope tag: %v", err)
	}

	// with approval required only owners move tags
	ns, err := s.namespace("bot", "application")
	must(t, err)
	ns.RequireApproval = true
	must(t, s.UpdateNamespace(admin, *ns))
	if _, err := s.SetTag(dev, sc, "stable", TagInput{ReleaseID: v2.ID}); err == nil {
		t.Fatal("editor moved a tag in an approval namespace")
	}
	if err := s.DeleteTag(dev, sc, "stable"); err == nil {
		t.Fatal("editor deleted a tag in an approval namespace")
	}
	must(t, s.DeleteTag(admin, sc, "stable"))
	if _, m := get("stable"); m != "large" {
		t.Fatal("deleted tag should fall back to head")
	}
	if err := s.DeleteTag(admin, sc, "stable"); !errors.Is(err, ErrNotFound) {
		t.Fatal("deleting a missing tag")
	}
}

func TestTagFollowsDefaultClusterFallback(t *testing.T) {
	s, admin := newTestService(t)
	_, err := s.CreateApp(admin, App{ID: "bot"})
	must(t, err)
	def := Scope{"bot", "DEV", "default", "application"}
	must(t, s.SetItem(admin, def, ItemInput{Key: "k", Value: str("1")}))
	r1, err := s.Publish(admin, def, PublishInput{})
	must(t, err)
	must(t, s.SetItem(admin, def, ItemInput{Key: "k", Value: str("2")}))
	_, err = s.Publish(admin, def, PublishInput{})
	must(t, err)
	_, err = s.SetTag(admin, def, "stable", TagInput{ReleaseID: r1.Release.ID})
	must(t, err)
	// a cluster with nothing published reads default, tag included
	cfg, err := s.FetchConfig(Scope{"bot", "DEV", "sh", "application"}, ClientInfo{ID: "x", Tag: "stable"}, false)
	must(t, err)
	if cfg.Configurations["k"] != "1" || cfg.Cluster != "default" {
		t.Fatalf("%+v", cfg)
	}
}

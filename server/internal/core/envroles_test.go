package core

import (
	"errors"
	"testing"
	"time"
)

func TestEnvironmentPermissions(t *testing.T) {
	s, admin := newTestService(t)
	_, err := s.CreateApp(admin, App{ID: "shop"})
	must(t, err)
	dev := addUser(t, s, admin, "dev")
	lead := addUser(t, s, admin, "lead")
	reader := addUser(t, s, admin, "reader")
	must(t, s.SetMember(admin, "shop", "dev", RoleEditor))
	must(t, s.SetMember(admin, "shop", "lead", RoleOwner))
	must(t, s.SetMember(admin, "shop", "reader", RoleViewer))
	devSc := Scope{"shop", "DEV", "default", "application"}
	pro := Scope{"shop", "PRO", "default", "application"}
	must(t, s.SetItem(admin, pro, ItemInput{Key: "k", Value: str("1")}))

	// an app editor works in DEV but only reads PRO (protected)
	must(t, s.SetItem(dev, devSc, ItemInput{Key: "k", Value: str("1")}))
	if err := s.SetItem(dev, pro, ItemInput{Key: "k", Value: str("2")}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("editor changed PRO: %v", err)
	}
	if _, err := s.Publish(dev, pro, PublishInput{}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("editor published PRO: %v", err)
	}
	if err := s.DiscardDraft(dev, pro); !errors.Is(err, ErrForbidden) {
		t.Fatalf("editor discarded PRO: %v", err)
	}
	if _, err := s.RevealItem(dev, pro, "k"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("editor revealed a PRO value: %v", err)
	}
	if _, err := s.Sync(dev, devSc, pro, nil, false); !errors.Is(err, ErrForbidden) {
		t.Fatalf("editor synced into PRO: %v", err)
	}
	st, err := s.NamespaceState(dev, pro)
	must(t, err)
	if st.Role != RoleViewer {
		t.Fatalf("state role in PRO: %s", st.Role)
	}
	roles, err := s.EnvRoles(dev, "shop")
	must(t, err)
	if roles["DEV"] != RoleEditor || roles["PRO"] != RoleViewer {
		t.Fatalf("env roles: %v", roles)
	}

	// owners keep full control everywhere
	must(t, s.SetItem(lead, pro, ItemInput{Key: "k", Value: str("2")}))
	if s.RoleIn(lead, "shop", "PRO") != RoleOwner {
		t.Fatal("owner lost power in PRO")
	}

	// an owner grants dev editor in PRO
	if err := s.SetEnvMember(dev, "shop", "PRO", "dev", RoleEditor); !errors.Is(err, ErrForbidden) {
		t.Fatalf("an editor granted themselves PRO: %v", err)
	}
	must(t, s.SetEnvMember(lead, "shop", "PRO", "dev", RoleEditor))
	must(t, s.SetItem(dev, pro, ItemInput{Key: "k", Value: str("3")}))
	_, err = s.Publish(dev, pro, PublishInput{Title: "by dev"})
	must(t, err)
	mem, _ := s.Members(lead, "shop")
	for _, m := range mem {
		if m.Username == "dev" && m.EnvRoles["PRO"] != RoleEditor {
			t.Fatalf("grant not listed: %+v", m)
		}
	}
	// and can narrow someone in an unprotected environment too
	must(t, s.SetEnvMember(lead, "shop", "DEV", "dev", RoleViewer))
	if err := s.SetItem(dev, devSc, ItemInput{Key: "k", Value: str("9")}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("viewer grant in DEV ignored: %v", err)
	}
	must(t, s.SetEnvMember(lead, "shop", "DEV", "dev", ""))
	must(t, s.SetItem(dev, devSc, ItemInput{Key: "k", Value: str("9")}))
	// a viewer granted editor in one environment
	must(t, s.SetEnvMember(lead, "shop", "DEV", "reader", RoleEditor))
	must(t, s.SetItem(reader, devSc, ItemInput{Key: "r", Value: str("1")}))
	if err := s.SetItem(reader, Scope{"shop", "FAT", "default", "application"}, ItemInput{Key: "r", Value: str("1")}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("grant leaked into another env: %v", err)
	}

	// rules on grants
	if err := s.SetEnvMember(lead, "shop", "PRO", "lead", RoleEditor); err == nil {
		t.Fatal("granted an owner")
	}
	addUser(t, s, admin, "outsider")
	if err := s.SetEnvMember(lead, "shop", "PRO", "outsider", RoleEditor); err == nil {
		t.Fatal("granted a non-member")
	}
	if err := s.SetEnvMember(lead, "shop", "NOPE", "dev", RoleEditor); err == nil {
		t.Fatal("granted an unknown env")
	}
	if err := s.SetEnvMember(lead, "shop", "PRO", "dev", RoleOwner); err == nil {
		t.Fatal("granted owner in one env")
	}
	if !auditHas(t, s, admin, "member.env_set", "lead") || !auditHas(t, s, admin, "member.env_remove", "lead") {
		t.Fatal("grants not audited")
	}

	// turning protection off gives app editors PRO again
	must(t, s.SetEnvMember(lead, "shop", "PRO", "dev", ""))
	if s.RoleIn(dev, "shop", "PRO") != RoleViewer {
		t.Fatal("grant removal ignored")
	}
	if err := s.UpdateEnv(dev, Env{Name: "PRO"}); !errors.Is(err, ErrForbidden) {
		t.Fatal("a non-admin changed an env")
	}
	must(t, s.UpdateEnv(admin, Env{Name: "PRO", Description: "生产环境", Protected: false}))
	if s.RoleIn(dev, "shop", "PRO") != RoleEditor {
		t.Fatal("unprotected env still capped")
	}
	must(t, s.UpdateEnv(admin, Env{Name: "PRO", Description: "生产环境", Protected: true}))
	if err := s.UpdateEnv(admin, Env{Name: "MISSING"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("updated a missing env: %v", err)
	}

	// tokens keep their scope: a write token is the owner's decision
	tok, err := s.CreateToken(lead, "shop", "ci", ScopeOpenWrite, "")
	must(t, err)
	tp, err := s.TokenPrincipal(tok.Secret)
	must(t, err)
	if s.RoleIn(tp, "shop", "PRO") != RoleEditor {
		t.Fatal("write token lost PRO")
	}
}

func TestScheduleCancelFollowsEnvironmentRole(t *testing.T) {
	s, admin := newTestService(t)
	_, err := s.CreateApp(admin, App{ID: "shop"})
	must(t, err)
	dev := addUser(t, s, admin, "dev")
	must(t, s.SetMember(admin, "shop", "dev", RoleEditor))
	pro := Scope{"shop", "PRO", "default", "application"}
	must(t, s.SetItem(admin, pro, ItemInput{Key: "k", Value: str("1")}))
	res, err := s.Publish(admin, pro, PublishInput{ScheduleAt: s.now().Add(time.Hour).Format(time.RFC3339)})
	must(t, err)
	if res.Schedule == nil {
		t.Fatal("no schedule")
	}
	if _, err := s.CancelSchedule(dev, res.Schedule.ID); err == nil {
		t.Fatal("an editor without PRO cancelled a PRO release")
	}
	must(t, s.SetEnvMember(admin, "shop", "PRO", "dev", RoleEditor))
	_, err = s.CancelSchedule(dev, res.Schedule.ID)
	must(t, err)
}

func TestEnvTokenSeesOnlyItsEnvironment(t *testing.T) {
	s, admin := newTestService(t)
	_, err := s.CreateApp(admin, App{ID: "shop"})
	must(t, err)
	must(t, s.UpdateNamespace(admin, Namespace{App: "shop", Name: "application", RequireApproval: true}))
	var reqIDs, schedIDs = map[string]int64{}, map[string]int64{}
	for _, env := range []string{"DEV", "PRO"} {
		sc := Scope{"shop", env, "default", "application"}
		must(t, s.SetItem(admin, sc, ItemInput{Key: "db.url." + env, Value: str("jdbc://" + env)}))
		res, err := s.Publish(admin, sc, PublishInput{Title: env})
		must(t, err)
		reqIDs[env] = res.Request.ID
		_, err = s.CreateFreeze(admin, Freeze{App: "shop", Env: env, StartAt: s.now().Format(time.RFC3339), EndAt: s.now().Add(time.Hour).Format(time.RFC3339), Reason: env})
		must(t, err)
	}
	must(t, s.UpdateNamespace(admin, Namespace{App: "shop", Name: "application"}))
	for _, env := range []string{"DEV", "PRO"} {
		sc := Scope{"shop", env, "default", "application"}
		must(t, s.SetItem(admin, sc, ItemInput{Key: "later." + env, Value: str("1")}))
		res, err := s.Publish(admin, sc, PublishInput{ScheduleAt: s.now().Add(2 * time.Hour).Format(time.RFC3339)})
		must(t, err)
		schedIDs[env] = res.Schedule.ID
	}
	tok, err := s.CreateToken(admin, "shop", "mcp", ScopeOpenRead, "DEV")
	must(t, err)
	p, err := s.TokenPrincipal(tok.Secret)
	must(t, err)

	hits, err := s.Search(p, "db.url")
	must(t, err)
	if len(hits) != 1 || hits[0].Scope.Env != "DEV" {
		t.Fatalf("search: %+v", hits)
	}
	audit, err := s.AuditLog(p, "shop", 0, 200)
	must(t, err)
	if len(audit) == 0 {
		t.Fatal("no DEV audit entries")
	}
	for _, e := range audit {
		if e.Env != "DEV" {
			t.Fatalf("audit entry from %q: %+v", e.Env, e)
		}
	}
	reqs, err := s.Requests(p, "")
	must(t, err)
	if len(reqs) != 1 || reqs[0].Scope.Env != "DEV" {
		t.Fatalf("requests: %+v", reqs)
	}
	if _, err := s.GetRequest(p, reqIDs["PRO"]); !errors.Is(err, ErrNotFound) {
		t.Fatalf("PRO request by id: %v", err)
	}
	if _, err := s.GetRequest(p, reqIDs["DEV"]); err != nil {
		t.Fatal(err)
	}
	sch, err := s.Schedules(p, "shop", "")
	must(t, err)
	if len(sch) != 1 || sch[0].Scope.Env != "DEV" {
		t.Fatalf("schedules: %+v", sch)
	}
	if _, err := s.GetSchedule(p, schedIDs["PRO"]); !errors.Is(err, ErrNotFound) {
		t.Fatalf("PRO schedule by id: %v", err)
	}
	fr, err := s.Freezes(p, "shop", false)
	must(t, err)
	if len(fr) != 1 || fr[0].Env != "DEV" {
		t.Fatalf("freezes: %+v", fr)
	}
	if _, err := s.ReleasePolicy(p, "shop", "PRO"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("PRO policy: %v", err)
	}
	if _, err := s.Clusters(p, "shop", "PRO"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("PRO clusters: %v", err)
	}
	// an unrestricted token and users still see everything
	all, err := s.Search(admin, "db.url")
	must(t, err)
	if len(all) != 2 {
		t.Fatalf("admin search: %+v", all)
	}
}

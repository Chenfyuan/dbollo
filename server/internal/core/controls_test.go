package core

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Chenfyuan/dbollo/server/internal/testdb"
)

func TestPublicNamespaceInheritAndOverride(t *testing.T) {
	s, admin := newTestService(t)
	for _, a := range []string{"infra", "order", "pay"} {
		_, err := s.CreateApp(admin, App{ID: a})
		must(t, err)
	}
	// infra owns a public properties namespace and a public yaml one
	must(t, s.CreateNamespace(admin, Namespace{App: "infra", Name: "common.redis", Public: true}))
	must(t, s.CreateNamespace(admin, Namespace{App: "infra", Name: "common.yaml", Format: "yaml", Public: true}))
	if err := s.CreateNamespace(admin, Namespace{App: "pay", Name: "common.redis", Public: true}); err == nil {
		t.Fatal("public names must be unique across apps")
	}
	if err := s.UpdateNamespace(admin, Namespace{App: "order", Name: "application", Public: true}); err == nil {
		t.Fatal("application can't be public")
	}
	pub := Scope{"infra", "DEV", "default", "common.redis"}
	must(t, s.SetItem(admin, pub, ItemInput{Key: "redis.host", Value: str("10.0.0.1")}))
	must(t, s.SetItem(admin, pub, ItemInput{Key: "redis.timeout", Value: str("2000")}))
	must(t, s.SetItem(admin, pub, ItemInput{Key: "redis.password", Value: str("pw"), Secret: true}))
	_, err := s.Publish(admin, pub, PublishInput{})
	must(t, err)

	list, err := s.PublicNamespaces(admin)
	must(t, err)
	if len(list) != 2 || list[0].Name != "common.redis" || list[0].AppName == "" {
		t.Fatalf("public list %+v", list)
	}
	// order associates it; with no override it gets the public layer
	_, err = s.LinkNamespace(admin, "order", LinkInput{App: "infra", Namespace: "common.redis"})
	must(t, err)
	if _, err := s.LinkNamespace(admin, "order", LinkInput{App: "infra", Namespace: "common.redis"}); err == nil {
		t.Fatal("double association accepted")
	}
	if _, err := s.LinkNamespace(admin, "order", LinkInput{App: "infra", Namespace: "nope"}); err == nil {
		t.Fatal("unknown public namespace accepted")
	}
	osc := Scope{"order", "DEV", "default", "common.redis"}
	cfg, err := s.FetchConfig(osc, ClientInfo{ID: "o1"}, false)
	must(t, err)
	if cfg.Configurations["redis.host"] != "10.0.0.1" || len(cfg.Layers) != 1 || cfg.ReleaseID < 1<<52 {
		t.Fatalf("inherited config %+v", cfg)
	}
	if len(cfg.Redacted) != 1 || cfg.Redacted[0] != "redis.password" {
		t.Fatalf("public secret should be redacted for unauthorized client: %+v", cfg.Redacted)
	}
	firstID := cfg.ReleaseID

	// override one key in order
	must(t, s.SetItem(admin, osc, ItemInput{Key: "redis.timeout", Value: str("500")}))
	st, err := s.NamespaceState(admin, osc)
	must(t, err)
	if st.Link == nil || st.Link.App != "infra" || len(st.Link.Items) != 3 || len(st.Link.Overridden) != 1 {
		t.Fatalf("link layer %+v", st.Link)
	}
	_, err = s.Publish(admin, osc, PublishInput{})
	must(t, err)
	cfg, err = s.FetchConfig(osc, ClientInfo{ID: "o1"}, true)
	must(t, err)
	if cfg.Configurations["redis.timeout"] != "500" || cfg.Configurations["redis.host"] != "10.0.0.1" || cfg.Configurations["redis.password"] != "pw" {
		t.Fatalf("merged %+v", cfg.Configurations)
	}
	if cfg.ReleaseID == firstID || len(cfg.Layers) != 2 {
		t.Fatal("override must change the composite release id")
	}
	// a public change reaches order without order publishing; its own override stays
	known := map[string]int64{"common.redis": cfg.ReleaseID}
	must(t, s.SetItem(admin, pub, ItemInput{Key: "redis.host", Value: str("10.0.0.2")}))
	must(t, s.SetItem(admin, pub, ItemInput{Key: "redis.timeout", Value: str("3000")}))
	_, err = s.Publish(admin, pub, PublishInput{})
	must(t, err)
	n, err := s.Changed("order", "DEV", "default", ClientInfo{ID: "o1"}, known)
	must(t, err)
	if len(n) != 1 {
		t.Fatalf("public publish should notify associated app, got %v", n)
	}
	cfg, _ = s.FetchConfig(osc, ClientInfo{ID: "o1"}, false)
	if cfg.Configurations["redis.host"] != "10.0.0.2" || cfg.Configurations["redis.timeout"] != "500" {
		t.Fatalf("after public change %+v", cfg.Configurations)
	}
	if cfg.ReleaseID != n[0].ReleaseID {
		t.Fatal("notification and fetch disagree on release id")
	}
	keys := s.WatchKeys("order", "DEV", "default", []string{"common.redis"})
	if len(keys) != 2 || !strings.HasPrefix(keys[1], "infra\x00") {
		t.Fatalf("watch keys %q", keys)
	}
	// pay never associated it
	if _, err := s.FetchConfig(Scope{"pay", "DEV", "default", "common.redis"}, ClientInfo{}, false); !errors.Is(err, ErrNotFound) {
		t.Fatal("unassociated app should not see public namespace")
	}
	// infra's state lists consumers; delete is blocked while associated
	ist, _ := s.NamespaceState(admin, pub)
	if len(ist.Consumers) != 1 || ist.Consumers[0] != "order" {
		t.Fatalf("consumers %v", ist.Consumers)
	}
	var ce *ConflictError
	if err := s.DeleteNamespace(admin, "infra", "common.redis"); !errors.As(err, &ce) {
		t.Fatalf("delete public with associations: %v", err)
	}
	if err := s.UpdateNamespace(admin, Namespace{App: "infra", Name: "common.redis"}); !errors.As(err, &ce) {
		t.Fatalf("making associated namespace private: %v", err)
	}
	if err := s.DeleteApp(admin, "infra"); !errors.As(err, &ce) {
		t.Fatalf("delete owner app: %v", err)
	}

	// yaml deep merge with a schema on the public namespace
	must(t, s.UpdateNamespace(admin, Namespace{App: "infra", Name: "common.yaml", Public: true,
		Schema: `{"type":"object","properties":{"pool":{"type":"object","properties":{"size":{"type":"integer","maximum":100}}}}}`}))
	ysc := Scope{"infra", "PRO", "default", "common.yaml"}
	must(t, s.SetItem(admin, ysc, ItemInput{Value: str("pool:\n  size: 10\n  idle: 2\nname: base\n")}))
	_, err = s.Publish(admin, ysc, PublishInput{})
	must(t, err)
	_, err = s.LinkNamespace(admin, "pay", LinkInput{App: "infra", Namespace: "common.yaml"})
	must(t, err)
	psc := Scope{"pay", "PRO", "default", "common.yaml"}
	must(t, s.SetItem(admin, psc, ItemInput{Value: str("pool:\n  size: 500\n")}))
	var br *BadRequest
	if _, err := s.Publish(admin, psc, PublishInput{}); !errors.As(err, &br) || !strings.Contains(br.Issues[0].Message, "合并公共配置后") {
		t.Fatalf("merged schema violation should block publish: %v", err)
	}
	must(t, s.SetItem(admin, psc, ItemInput{Value: str("pool:\n  size: 50\n")}))
	_, err = s.Publish(admin, psc, PublishInput{})
	must(t, err)
	cfg, err = s.FetchConfig(psc, ClientInfo{}, false)
	must(t, err)
	if cfg.Configurations["content"] != "pool:\n  size: 50\n  idle: 2\nname: base\n" {
		t.Fatalf("yaml merge %q", cfg.Configurations["content"])
	}
	// unlink = delete the association; then the public one can go private
	must(t, s.DeleteNamespace(admin, "pay", "common.yaml"))
	must(t, s.UpdateNamespace(admin, Namespace{App: "infra", Name: "common.yaml"}))
}

func TestPublicGrayReachesAssociatedApps(t *testing.T) {
	s, admin := newTestService(t)
	for _, a := range []string{"infra", "order"} {
		_, err := s.CreateApp(admin, App{ID: a})
		must(t, err)
	}
	must(t, s.CreateNamespace(admin, Namespace{App: "infra", Name: "flags", Public: true}))
	pub := Scope{"infra", "DEV", "default", "flags"}
	must(t, s.SetItem(admin, pub, ItemInput{Key: "f", Value: str("off")}))
	_, err := s.Publish(admin, pub, PublishInput{})
	must(t, err)
	_, err = s.LinkNamespace(admin, "order", LinkInput{App: "infra", Namespace: "flags"})
	must(t, err)
	must(t, s.SetItem(admin, pub, ItemInput{Key: "f", Value: str("on")}))
	_, err = s.Publish(admin, pub, PublishInput{Gray: &GrayRules{Labels: []string{"canary"}}})
	must(t, err)
	osc := Scope{"order", "DEV", "default", "flags"}
	c1, _ := s.FetchConfig(osc, ClientInfo{ID: "shop", Labels: []string{"canary"}}, false)
	c2, _ := s.FetchConfig(osc, ClientInfo{ID: "b"}, false)
	if c1.Configurations["f"] != "on" || !c1.Gray || c2.Configurations["f"] != "off" || c2.Gray {
		t.Fatalf("gray through association: %+v %+v", c1, c2)
	}
	g, _ := s.activeGray(s.DB, pub)
	if g.Instances != 1 {
		t.Fatalf("gray hits should count associated instances, got %d", g.Instances)
	}
}

func TestFullPublishDuringGray(t *testing.T) {
	s, admin := newTestService(t)
	_, err := s.CreateApp(admin, App{ID: "shop"})
	must(t, err)
	sc := Scope{"shop", "DEV", "default", "application"}
	get := func(ci ClientInfo) string {
		cfg, err := s.FetchConfig(sc, ci, false)
		must(t, err)
		return cfg.Configurations["k"]
	}
	must(t, s.SetItem(admin, sc, ItemInput{Key: "k", Value: str("1")}))
	_, err = s.Publish(admin, sc, PublishInput{})
	must(t, err)
	must(t, s.SetItem(admin, sc, ItemInput{Key: "k", Value: str("gray")}))
	_, err = s.Publish(admin, sc, PublishInput{Gray: &GrayRules{Labels: []string{"canary"}}})
	must(t, err)
	canary := ClientInfo{ID: "c", Labels: []string{"canary"}}

	// keep: everyone else gets the new release, canaries stay on gray
	must(t, s.SetItem(admin, sc, ItemInput{Key: "k", Value: str("2")}))
	var ce *ConflictError
	if _, err := s.Publish(admin, sc, PublishInput{}); !errors.As(err, &ce) || !strings.Contains(ce.Msg, "灰度") {
		t.Fatalf("full publish during gray without strategy: %v", err)
	}
	_, err = s.Publish(admin, sc, PublishInput{GrayStrategy: GrayKeep})
	must(t, err)
	if get(ClientInfo{ID: "x"}) != "2" || get(canary) != "gray" {
		t.Fatal("keep strategy")
	}
	// end: gray finishes, everyone gets the new release
	must(t, s.SetItem(admin, sc, ItemInput{Key: "k", Value: str("3")}))
	_, err = s.Publish(admin, sc, PublishInput{GrayStrategy: GrayEnd})
	must(t, err)
	if get(canary) != "3" {
		t.Fatal("end strategy should move gray clients to the new release")
	}
	if g, _ := s.activeGray(s.DB, sc); g != nil {
		t.Fatal("gray should be over")
	}
	// rollback during gray also asks for a strategy
	must(t, s.SetItem(admin, sc, ItemInput{Key: "k", Value: str("g2")}))
	_, err = s.Publish(admin, sc, PublishInput{Gray: &GrayRules{Percent: 100}})
	must(t, err)
	rels, _ := s.Releases(admin, sc, 100)
	first := rels[len(rels)-1].ID
	if _, err := s.Rollback(admin, sc, RollbackInput{ReleaseID: first}); !errors.As(err, &ce) {
		t.Fatalf("rollback during gray without strategy: %v", err)
	}
	_, err = s.Rollback(admin, sc, RollbackInput{ReleaseID: first, GrayStrategy: GrayEnd})
	must(t, err)
	if get(canary) != "1" {
		t.Fatal("rollback with end strategy")
	}
}

func TestReleaseWindowsAndFreezes(t *testing.T) {
	s, admin := newTestService(t)
	_, err := s.CreateApp(admin, App{ID: "shop"})
	must(t, err)
	owner := addUser(t, s, admin, "owner")
	dev := addUser(t, s, admin, "dev")
	must(t, s.SetMember(admin, "shop", "owner", RoleOwner))
	must(t, s.SetMember(admin, "shop", "dev", RoleEditor))
	must(t, s.SetEnvMember(admin, "shop", "PRO", "dev", RoleEditor)) // PRO is protected
	loc, _ := time.LoadLocation("Asia/Shanghai")
	clock := time.Date(2026, 12, 19, 21, 0, 0, 0, loc) // Saturday 21:00
	s.now = func() time.Time { return clock }
	sc := Scope{"shop", "PRO", "default", "application"}

	// weekdays 10:00-17:00 plus an overnight window Fri 22:00 - Sat 02:00
	_, err = s.SetReleasePolicy(dev, "shop", "PRO", ReleasePolicy{})
	if !errors.Is(err, ErrForbidden) {
		t.Fatal("editors can't change windows")
	}
	if _, err := s.SetReleasePolicy(owner, "shop", "PRO", ReleasePolicy{TZ: "Asia/Shanghai", Windows: []Window{{Days: []int{1}, Start: "25:00", End: "26:00"}}}); err == nil {
		t.Fatal("bad time accepted")
	}
	_, err = s.SetReleasePolicy(owner, "shop", "PRO", ReleasePolicy{TZ: "Asia/Shanghai", Windows: []Window{
		{Days: []int{1, 2, 3, 4, 5}, Start: "10:00", End: "17:00"}, {Days: []int{5}, Start: "22:00", End: "02:00"}}})
	must(t, err)
	must(t, s.SetItem(dev, sc, ItemInput{Key: "k", Value: str("1")}))
	var ge *GateError
	if _, err := s.Publish(dev, sc, PublishInput{}); !errors.As(err, &ge) || ge.Gate.Kind != "window" || ge.Gate.CanOverride {
		t.Fatalf("outside window: %v", err)
	}
	if ge.Gate.NextOpen != time.Date(2026, 12, 21, 10, 0, 0, 0, loc).UTC().Format(time.RFC3339) {
		t.Fatalf("next open %s", ge.Gate.NextOpen)
	}
	// dev cannot override; owner can with a reason
	if _, err := s.Publish(dev, sc, PublishInput{Override: Override{Emergency: true, Reason: "x"}}); !errors.As(err, &ge) {
		t.Fatal("editor override should be refused")
	}
	if _, err := s.Publish(owner, sc, PublishInput{Override: Override{Emergency: true}}); err == nil {
		t.Fatal("override without reason accepted")
	}
	res, err := s.Publish(owner, sc, PublishInput{Override: Override{Emergency: true, Reason: "修复线上故障"}})
	must(t, err)
	if !strings.HasPrefix(res.Release.Comment, "[紧急发布] 修复线上故障") {
		t.Fatalf("emergency comment %q", res.Release.Comment)
	}
	// Saturday 01:30 is inside Friday's overnight window
	clock = time.Date(2026, 12, 19, 1, 30, 0, 0, loc)
	must(t, s.SetItem(dev, sc, ItemInput{Key: "k", Value: str("2")}))
	_, err = s.Publish(dev, sc, PublishInput{})
	must(t, err)

	// a Monday inside the window, but an app freeze is on
	clock = time.Date(2026, 12, 21, 11, 0, 0, 0, loc)
	if _, err := s.CreateFreeze(dev, Freeze{App: "shop", EndAt: clock.Add(time.Hour).Format(time.RFC3339), Reason: "x"}); !errors.Is(err, ErrForbidden) {
		t.Fatal("editor created freeze")
	}
	if _, err := s.CreateFreeze(owner, Freeze{App: "", EndAt: clock.Add(time.Hour).Format(time.RFC3339), Reason: "x"}); !errors.Is(err, ErrForbidden) {
		t.Fatal("owner created global freeze")
	}
	f, err := s.CreateFreeze(owner, Freeze{App: "shop", Env: "PRO", EndAt: clock.Add(2 * time.Hour).Format(time.RFC3339), Reason: "大促"})
	must(t, err)
	must(t, s.SetItem(dev, sc, ItemInput{Key: "k", Value: str("3")}))
	if _, err := s.Publish(dev, sc, PublishInput{}); !errors.As(err, &ge) || ge.Gate.Kind != "freeze" {
		t.Fatalf("freeze: %v", err)
	}
	if _, err := s.Publish(dev, Scope{"shop", "DEV", "default", "application"}, PublishInput{}); err != nil && errors.As(err, &ge) {
		t.Fatal("freeze on PRO must not block DEV")
	}
	st, _ := s.NamespaceState(owner, sc)
	if st.Gate.Open || !st.Gate.CanOverride || st.Gate.Freeze.ID != f.ID {
		t.Fatalf("state gate %+v", st.Gate)
	}
	// promote/rollback are gated too
	rels, _ := s.Releases(dev, sc, 10)
	if _, err := s.Rollback(dev, sc, RollbackInput{ReleaseID: rels[len(rels)-1].ID}); !errors.As(err, &ge) {
		t.Fatal("rollback during freeze should be gated")
	}
	must(t, s.CancelFreeze(owner, f.ID))
	_, err = s.Publish(dev, sc, PublishInput{})
	must(t, err)

	// global freeze: only admins can override
	_, err = s.CreateFreeze(admin, Freeze{EndAt: clock.Add(time.Hour).Format(time.RFC3339), Reason: "封网"})
	must(t, err)
	must(t, s.SetItem(dev, sc, ItemInput{Key: "k", Value: str("4")}))
	if _, err := s.Publish(owner, sc, PublishInput{Override: Override{Emergency: true, Reason: "r"}}); !errors.As(err, &ge) || !strings.Contains(ge.Gate.Message, "管理员") {
		t.Fatalf("owner overriding global freeze: %v", err)
	}
	_, err = s.Publish(admin, sc, PublishInput{Override: Override{Emergency: true, Reason: "r"}})
	must(t, err)
	fl, _ := s.Freezes(dev, "", true)
	if len(fl) != 1 || !fl[0].Active {
		t.Fatalf("freezes visible to dev %+v", fl)
	}
}

func TestScheduledRelease(t *testing.T) {
	s, admin := newTestService(t)
	_, err := s.CreateApp(admin, App{ID: "shop"})
	must(t, err)
	clock := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return clock }
	sc := Scope{"shop", "DEV", "default", "application"}
	must(t, s.SetItem(admin, sc, ItemInput{Key: "k", Value: str("1")}))
	if _, err := s.Publish(admin, sc, PublishInput{ScheduleAt: clock.Add(-time.Minute).Format(time.RFC3339)}); err == nil {
		t.Fatal("past schedule accepted")
	}
	at := clock.Add(time.Hour)
	res, err := s.Publish(admin, sc, PublishInput{Title: "夜间发布", ScheduleAt: at.Format(time.RFC3339)})
	must(t, err)
	if res.Schedule == nil || res.Release != nil || len(res.Schedule.Changes) != 1 {
		t.Fatalf("schedule %+v", res)
	}
	if _, err := s.Publish(admin, sc, PublishInput{ScheduleAt: at.Format(time.RFC3339)}); err == nil {
		t.Fatal("second pending schedule accepted")
	}
	// later draft edits don't change what ships
	must(t, s.SetItem(admin, sc, ItemInput{Key: "k", Value: str("draft-later")}))
	if n := s.RunDue(clock.Add(30 * time.Minute)); n != 0 {
		t.Fatal("ran early")
	}
	clock = at
	if n := s.RunDue(clock); n != 1 {
		t.Fatal("did not run")
	}
	cfg, err := s.FetchConfig(sc, ClientInfo{}, false)
	must(t, err)
	if cfg.Configurations["k"] != "1" {
		t.Fatalf("scheduled release content %v", cfg.Configurations)
	}
	x, _ := s.GetSchedule(admin, res.Schedule.ID)
	if x.Status != "done" || x.ReleaseID == nil {
		t.Fatalf("schedule after run %+v", x)
	}

	// stale: someone published after scheduling
	res, err = s.Publish(admin, sc, PublishInput{ScheduleAt: clock.Add(time.Hour).Format(time.RFC3339)})
	must(t, err)
	must(t, s.SetItem(admin, sc, ItemInput{Key: "k", Value: str("hotfix")}))
	_, err = s.Publish(admin, sc, PublishInput{})
	must(t, err)
	s.RunDue(clock.Add(2 * time.Hour))
	x, _ = s.GetSchedule(admin, res.Schedule.ID)
	if x.Status != "stale" {
		t.Fatalf("expected stale, got %s", x.Status)
	}

	// cancel
	must(t, s.SetItem(admin, sc, ItemInput{Key: "k", Value: str("5")}))
	res, err = s.Publish(admin, sc, PublishInput{ScheduleAt: clock.Add(3 * time.Hour).Format(time.RFC3339)})
	must(t, err)
	st, _ := s.NamespaceState(admin, sc)
	if st.Schedule == nil || st.Schedule.ID != res.Schedule.ID {
		t.Fatal("state should show pending schedule")
	}
	_, err = s.CancelSchedule(admin, res.Schedule.ID)
	must(t, err)
	if s.RunDue(clock.Add(4*time.Hour)) != 0 {
		t.Fatal("cancelled schedule ran")
	}

	// a freeze that starts before the run time makes the run fail
	res, err = s.Publish(admin, sc, PublishInput{ScheduleAt: clock.Add(5 * time.Hour).Format(time.RFC3339)})
	must(t, err)
	_, err = s.CreateFreeze(admin, Freeze{App: "shop", StartAt: clock.Add(4 * time.Hour).Format(time.RFC3339), EndAt: clock.Add(6 * time.Hour).Format(time.RFC3339), Reason: "封版"})
	must(t, err)
	s.RunDue(clock.Add(5 * time.Hour))
	x, _ = s.GetSchedule(admin, res.Schedule.ID)
	if x.Status != "failed" || !strings.Contains(x.Message, "冻结") {
		t.Fatalf("frozen run %+v", x)
	}
	// scheduling into a known freeze is refused up front
	var ge *GateError
	if _, err := s.Publish(admin, sc, PublishInput{ScheduleAt: clock.Add(5 * time.Hour).Format(time.RFC3339)}); !errors.As(err, &ge) {
		t.Fatalf("scheduling into a freeze: %v", err)
	}
}

func TestScheduledApproval(t *testing.T) {
	s, admin := newTestService(t)
	_, err := s.CreateApp(admin, App{ID: "shop"})
	must(t, err)
	dev := addUser(t, s, admin, "dev")
	lead := addUser(t, s, admin, "lead")
	must(t, s.SetMember(admin, "shop", "dev", RoleEditor))
	must(t, s.SetMember(admin, "shop", "lead", RoleOwner))
	must(t, s.UpdateNamespace(admin, Namespace{App: "shop", Name: "application", RequireApproval: true}))
	clock := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return clock }
	sc := Scope{"shop", "DEV", "default", "application"}
	must(t, s.SetItem(dev, sc, ItemInput{Key: "k", Value: str("1")}))
	at := clock.Add(2 * time.Hour)
	res, err := s.Publish(dev, sc, PublishInput{ScheduleAt: at.Format(time.RFC3339)})
	must(t, err)
	if res.Request == nil || res.Request.ScheduledAt == "" {
		t.Fatalf("request %+v", res)
	}
	req, err := s.Approve(lead, res.Request.ID, ApproveInput{Comment: "ok"})
	must(t, err)
	if req.Status != "approved" || req.ScheduleID == nil || req.ReleaseID != nil {
		t.Fatalf("approved scheduled request %+v", req)
	}
	s.RunDue(at)
	x, _ := s.GetSchedule(lead, *req.ScheduleID)
	if x.Status != "done" || x.CreatedBy != "dev" {
		t.Fatalf("approved schedule run %+v", x)
	}
}

func TestMigrateOldDatabase(t *testing.T) {
	// a v1.0 namespaces table without the new columns gets upgraded
	if testdb.Kind() != "sqlite" {
		t.Skip("SQLite migrations only")
	}
	s, _ := newTestService(t)
	var v int
	must(t, s.DB.QueryRow(`PRAGMA user_version`).Scan(&v))
	if v != len(migrations) {
		t.Fatalf("user_version %d", v)
	}
	tx, err := s.DB.Begin()
	must(t, err)
	if _, err := tx.Exec(`CREATE TABLE old_ns(app_id TEXT, name TEXT)`); err != nil {
		t.Fatal(err)
	}
	must(t, addColumn(tx.Tx, "old_ns", "public", "INTEGER NOT NULL DEFAULT 0"))
	must(t, addColumn(tx.Tx, "old_ns", "public", "INTEGER NOT NULL DEFAULT 0"))
	must(t, tx.Commit())
}

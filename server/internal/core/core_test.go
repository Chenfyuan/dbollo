package core

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Chenfyuan/dbollo/server/internal/testdb"

	"github.com/Chenfyuan/dbollo/server/internal/secure"
)

func newTestService(t *testing.T) (*Service, *Principal) {
	t.Helper()
	db, err := Open(testdb.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i)
	}
	c, err := secure.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(db, c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close(context.Background()); db.Close() })
	admin, err := s.Login("admin", "admin123")
	if err != nil {
		t.Fatal(err)
	}
	return s, admin
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func str(s string) *string { return &s }

func addUser(t *testing.T, s *Service, admin *Principal, name string) *Principal {
	t.Helper()
	must(t, s.CreateUser(admin, name, name, "secret123", false))
	p, err := s.Login(name, "secret123")
	must(t, err)
	return p
}

func TestPublishFlowAndClientFetch(t *testing.T) {
	s, admin := newTestService(t)
	if _, err := s.CreateApp(admin, App{ID: "order-service", Name: "订单"}); err != nil {
		t.Fatal(err)
	}
	sc := Scope{"order-service", "DEV", "default", "application"}
	must(t, s.SetItem(admin, sc, ItemInput{Key: "server.port", Value: str("8080")}))
	must(t, s.SetItem(admin, sc, ItemInput{Key: "feature.x", Value: str("on")}))

	st, err := s.NamespaceState(admin, sc)
	must(t, err)
	if len(st.Changes) != 2 || st.Head != nil {
		t.Fatalf("want 2 pending changes and no head, got %+v", st.Changes)
	}
	res, err := s.Publish(admin, sc, PublishInput{Title: "first"})
	must(t, err)
	if res.Release == nil || res.Release.Version != 1 {
		t.Fatalf("bad release %+v", res)
	}
	st, _ = s.NamespaceState(admin, sc)
	if len(st.Changes) != 0 || st.Head == nil {
		t.Fatalf("draft should be clean after publish")
	}
	if _, err := s.Publish(admin, sc, PublishInput{}); err == nil {
		t.Fatal("publishing with no changes should fail")
	}
	cfg, err := s.FetchConfig(sc, ClientInfo{ID: "i1", IP: "10.0.0.1"}, false)
	must(t, err)
	if cfg.Configurations["server.port"] != "8080" || cfg.Version != 1 {
		t.Fatalf("bad config %+v", cfg)
	}
	ins, _ := s.Instances(admin, sc)
	if len(ins) != 1 || ins[0].Version != 1 {
		t.Fatalf("instance not tracked: %+v", ins)
	}
	// other env is independent
	if _, err := s.FetchConfig(Scope{"order-service", "PRO", "default", "application"}, ClientInfo{}, false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("PRO should have nothing published, got %v", err)
	}
}

func TestSchemaValidationBlocksPublish(t *testing.T) {
	s, admin := newTestService(t)
	_, err := s.CreateApp(admin, App{ID: "pay"})
	must(t, err)
	schema := `{"type":"object","required":["timeoutMs"],"properties":{"timeoutMs":{"type":"integer","minimum":100},"mode":{"enum":["fast","safe"]}}}`
	must(t, s.CreateNamespace(admin, Namespace{App: "pay", Name: "gateway", Format: "json", Schema: schema}))
	sc := Scope{"pay", "DEV", "default", "gateway"}

	must(t, s.SetItem(admin, sc, ItemInput{Value: str(`{"timeoutMs": 50, "mode": "turbo"}`)}))
	_, err = s.Publish(admin, sc, PublishInput{})
	var br *BadRequest
	if !errors.As(err, &br) || len(br.Issues) != 2 {
		t.Fatalf("want 2 schema issues, got %v %+v", err, br)
	}
	must(t, s.SetItem(admin, sc, ItemInput{Value: str(`{"timeoutMs": 50,`)}))
	if _, err = s.Publish(admin, sc, PublishInput{}); !errors.As(err, &br) || !strings.Contains(br.Issues[0].Message, "JSON") {
		t.Fatalf("want JSON parse error, got %v", err)
	}
	must(t, s.SetItem(admin, sc, ItemInput{Value: str(`{"timeoutMs": 300, "mode": "safe"}`)}))
	if _, err := s.Publish(admin, sc, PublishInput{}); err != nil {
		t.Fatal(err)
	}

	// properties are coerced: "abc" is not an integer
	must(t, s.UpdateNamespace(admin, Namespace{App: "pay", Name: "application", Schema: `{"properties":{"pool.size":{"type":"integer","maximum":64}}}`}))
	ap := Scope{"pay", "DEV", "default", "application"}
	must(t, s.SetItem(admin, ap, ItemInput{Key: "pool.size", Value: str("abc")}))
	if _, err := s.Publish(admin, ap, PublishInput{}); err == nil {
		t.Fatal("string should fail integer schema")
	}
	must(t, s.SetItem(admin, ap, ItemInput{Key: "pool.size", Value: str("32")}))
	if _, err := s.Publish(admin, ap, PublishInput{}); err != nil {
		t.Fatal(err)
	}
	// bad schema is rejected up front
	if err := s.UpdateNamespace(admin, Namespace{App: "pay", Name: "application", Schema: `{"type":`}); err == nil {
		t.Fatal("invalid schema accepted")
	}
}

func TestSecretsEncryptedMaskedAndGated(t *testing.T) {
	s, admin := newTestService(t)
	_, err := s.CreateApp(admin, App{ID: "billing"})
	must(t, err)
	sc := Scope{"billing", "DEV", "default", "application"}
	must(t, s.SetItem(admin, sc, ItemInput{Key: "db.password", Value: str("S3cr3t!"), Secret: true}))
	must(t, s.SetItem(admin, sc, ItemInput{Key: "db.user", Value: str("app")}))

	var raw string
	must(t, s.DB.QueryRow(`SELECT value FROM items WHERE key='db.password'`).Scan(&raw))
	if !strings.HasPrefix(raw, "enc:v1:") || strings.Contains(raw, "S3cr3t") {
		t.Fatalf("secret stored in plain text: %s", raw)
	}
	st, _ := s.NamespaceState(admin, sc)
	for _, it := range st.Items {
		if it.Key == "db.password" && it.Value != Mask {
			t.Fatalf("secret not masked in state")
		}
	}
	// update comment only, keep value
	must(t, s.SetItem(admin, sc, ItemInput{Key: "db.password", Comment: "rotated quarterly", Secret: true}))
	v, err := s.RevealItem(admin, sc, "db.password")
	must(t, err)
	if v != "S3cr3t!" {
		t.Fatalf("reveal got %q", v)
	}
	_, err = s.Publish(admin, sc, PublishInput{})
	must(t, err)
	must(t, s.DB.QueryRow(`SELECT content FROM releases`).Scan(&raw))
	if strings.Contains(raw, "S3cr3t") {
		t.Fatal("secret in plain text inside release")
	}
	anon, err := s.FetchConfig(sc, ClientInfo{}, false)
	must(t, err)
	if _, ok := anon.Configurations["db.password"]; ok || len(anon.Redacted) != 1 {
		t.Fatalf("anonymous client must not get secrets: %+v", anon)
	}
	tok, err := s.CreateToken(admin, "billing", "svc", ScopeClient, "DEV")
	must(t, err)
	ok, err := s.ClientAuth("billing", "DEV", tok.Secret)
	must(t, err)
	if !ok {
		t.Fatal("token should authorize")
	}
	if ok, _ := s.ClientAuth("billing", "PRO", tok.Secret); ok {
		t.Fatal("env-scoped token must not work in PRO")
	}
	authed, _ := s.FetchConfig(sc, ClientInfo{}, true)
	if authed.Configurations["db.password"] != "S3cr3t!" {
		t.Fatalf("authorized client should get plain secret")
	}
	viewer := addUser(t, s, admin, "vera")
	must(t, s.SetMember(admin, "billing", "vera", RoleViewer))
	if _, err := s.RevealItem(viewer, sc, "db.password"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("viewer must not reveal: %v", err)
	}
	// require client auth
	must(t, s.UpdateApp(admin, App{ID: "billing", Name: "billing", ClientAuth: true}))
	if _, err := s.ClientAuth("billing", "DEV", ""); !errors.Is(err, ErrForbidden) {
		t.Fatal("anonymous client should be refused when client auth is on")
	}
}

func TestRollbackToAnyVersion(t *testing.T) {
	s, admin := newTestService(t)
	_, err := s.CreateApp(admin, App{ID: "web"})
	must(t, err)
	sc := Scope{"web", "DEV", "default", "application"}
	var ids []int64
	for _, v := range []string{"1", "2", "3"} {
		must(t, s.SetItem(admin, sc, ItemInput{Key: "k", Value: str(v)}))
		r, err := s.Publish(admin, sc, PublishInput{})
		must(t, err)
		ids = append(ids, r.Release.ID)
	}
	r, err := s.Rollback(admin, sc, RollbackInput{ReleaseID: ids[0]})
	must(t, err)
	if r.Version != 4 || r.Kind != "rollback" {
		t.Fatalf("bad rollback release %+v", r)
	}
	cfg, _ := s.FetchConfig(sc, ClientInfo{}, false)
	if cfg.Configurations["k"] != "1" {
		t.Fatalf("rollback did not take effect: %+v", cfg)
	}
	st, _ := s.NamespaceState(admin, sc)
	if len(st.Changes) != 1 {
		t.Fatalf("draft should still hold 3 and show 1 change, got %+v", st.Changes)
	}
	_, err = s.Rollback(admin, sc, RollbackInput{ReleaseID: ids[1], RestoreDraft: true})
	must(t, err)
	st, _ = s.NamespaceState(admin, sc)
	if len(st.Changes) != 0 || st.Items[0].Value != "2" {
		t.Fatalf("restoreDraft should reset draft to v2: %+v", st.Items)
	}
	ch, err := s.DiffReleases(admin, sc, ids[0], ids[2])
	must(t, err)
	if len(ch) != 1 || ch[0].Old != "1" || ch[0].New != "3" {
		t.Fatalf("diff wrong %+v", ch)
	}
	hist, _ := s.Releases(admin, sc, 0)
	if len(hist) != 5 || !hist[0].Head {
		t.Fatalf("history wrong: %d", len(hist))
	}
}

func TestGrayRelease(t *testing.T) {
	s, admin := newTestService(t)
	_, err := s.CreateApp(admin, App{ID: "search"})
	must(t, err)
	sc := Scope{"search", "DEV", "default", "application"}
	must(t, s.SetItem(admin, sc, ItemInput{Key: "algo", Value: str("bm25")}))
	_, err = s.Publish(admin, sc, PublishInput{})
	must(t, err)
	must(t, s.SetItem(admin, sc, ItemInput{Key: "algo", Value: str("vector")}))
	res, err := s.Publish(admin, sc, PublishInput{Gray: &GrayRules{IPs: []string{"10.1.0.0/16"}, Labels: []string{"canary"}}})
	must(t, err)
	if res.Release.Kind != "gray" {
		t.Fatal("expected gray release")
	}
	get := func(ci ClientInfo) string {
		cfg, err := s.FetchConfig(sc, ci, false)
		must(t, err)
		return cfg.Configurations["algo"]
	}
	if get(ClientInfo{IP: "10.1.3.4"}) != "vector" || get(ClientInfo{IP: "10.2.0.1", Labels: []string{"canary"}}) != "vector" {
		t.Fatal("matching clients should get gray")
	}
	if get(ClientInfo{IP: "10.2.0.1"}) != "bm25" {
		t.Fatal("non matching client should get head")
	}
	// full publish blocked while gray active
	must(t, s.SetItem(admin, sc, ItemInput{Key: "other", Value: str("x")}))
	if _, err := s.Publish(admin, sc, PublishInput{}); err == nil {
		t.Fatal("publish during gray should be refused")
	}
	// widen to 50%: roughly half of 1000 instances
	must(t, s.UpdateGrayRules(admin, sc, GrayRules{Percent: 50}, Override{}))
	n := 0
	for i := 0; i < 1000; i++ {
		if get(ClientInfo{ID: "pod-" + itoa(int64(i))}) == "vector" {
			n++
		}
	}
	if n < 400 || n > 600 {
		t.Fatalf("50%% gray hit %d of 1000", n)
	}
	// stable: same instance always same answer
	first := get(ClientInfo{ID: "pod-7"})
	for i := 0; i < 5; i++ {
		if get(ClientInfo{ID: "pod-7"}) != first {
			t.Fatal("bucket not stable")
		}
	}
	r, err := s.PromoteGray(admin, sc, Override{})
	must(t, err)
	if r.Kind != "promote" || get(ClientInfo{ID: "anyone"}) != "vector" {
		t.Fatal("promote should give gray content to everyone")
	}
	// abort path
	must(t, s.SetItem(admin, sc, ItemInput{Key: "algo", Value: str("hybrid")}))
	_, err = s.Publish(admin, sc, PublishInput{Gray: &GrayRules{Percent: 100}})
	must(t, err)
	if get(ClientInfo{ID: "a"}) != "hybrid" {
		t.Fatal("100% gray should hit")
	}
	must(t, s.AbortGray(admin, sc))
	if get(ClientInfo{ID: "a"}) != "vector" {
		t.Fatal("abort should return clients to head")
	}
	if err := (&GrayRules{}).normalize(); err == nil {
		t.Fatal("empty rules accepted")
	}
}

func TestApprovalWorkflow(t *testing.T) {
	s, admin := newTestService(t)
	dev := addUser(t, s, admin, "dev")
	lead := addUser(t, s, admin, "lead")
	_, err := s.CreateApp(dev, App{ID: "risk"})
	must(t, err)
	must(t, s.SetMember(dev, "risk", "lead", RoleOwner))
	must(t, s.UpdateNamespace(dev, Namespace{App: "risk", Name: "application", RequireApproval: true}))
	sc := Scope{"risk", "PRO", "default", "application"}
	must(t, s.SetItem(dev, sc, ItemInput{Key: "limit", Value: str("100")}))
	res, err := s.Publish(dev, sc, PublishInput{Title: "raise limit"})
	must(t, err)
	if res.Request == nil || res.Release != nil {
		t.Fatalf("expected change request, got %+v", res)
	}
	if _, err := s.Publish(dev, sc, PublishInput{}); err == nil {
		t.Fatal("second open request should conflict")
	}
	if _, err := s.Approve(dev, res.Request.ID, ApproveInput{Comment: ""}); err == nil {
		t.Fatal("author must not approve own request")
	}
	if _, err := s.FetchConfig(sc, ClientInfo{}, false); !errors.Is(err, ErrNotFound) {
		t.Fatal("nothing should be live before approval")
	}
	req, err := s.Approve(lead, res.Request.ID, ApproveInput{Comment: "lgtm"})
	must(t, err)
	if req.Status != "approved" || req.ReleaseID == nil {
		t.Fatalf("bad request after approve %+v", req)
	}
	cfg, _ := s.FetchConfig(sc, ClientInfo{}, false)
	if cfg.Configurations["limit"] != "100" {
		t.Fatal("approved change not live")
	}
	// stale: draft edited after submit
	must(t, s.SetItem(dev, sc, ItemInput{Key: "limit", Value: str("200")}))
	res, err = s.Publish(dev, sc, PublishInput{})
	must(t, err)
	must(t, s.SetItem(dev, sc, ItemInput{Key: "limit", Value: str("999")}))
	if _, err := s.Approve(lead, res.Request.ID, ApproveInput{Comment: ""}); err == nil {
		t.Fatal("stale request approved")
	}
	r, _ := s.GetRequest(lead, res.Request.ID)
	if r.Status != "stale" {
		t.Fatalf("want stale, got %s", r.Status)
	}
	// reject
	res, err = s.Publish(dev, sc, PublishInput{})
	must(t, err)
	r, err = s.Reject(lead, res.Request.ID, "too high")
	must(t, err)
	if r.Status != "rejected" {
		t.Fatal("reject failed")
	}
	list, _ := s.Requests(lead, "")
	if len(list) != 3 {
		t.Fatalf("want 3 requests, got %d", len(list))
	}
}

func TestPermissionsAndTokens(t *testing.T) {
	s, admin := newTestService(t)
	alice := addUser(t, s, admin, "alice")
	bob := addUser(t, s, admin, "bob")
	_, err := s.CreateApp(alice, App{ID: "cart"})
	must(t, err)
	sc := Scope{"cart", "DEV", "default", "application"}
	if _, err := s.GetApp(bob, "cart"); !errors.Is(err, ErrForbidden) {
		t.Fatal("non member can read app")
	}
	apps, _ := s.Apps(bob)
	if len(apps) != 0 {
		t.Fatal("bob should see no apps")
	}
	must(t, s.SetMember(alice, "cart", "bob", RoleViewer))
	if err := s.SetItem(bob, sc, ItemInput{Key: "a", Value: str("1")}); !errors.Is(err, ErrForbidden) {
		t.Fatal("viewer can edit")
	}
	must(t, s.SetMember(alice, "cart", "bob", RoleEditor))
	must(t, s.SetItem(bob, sc, ItemInput{Key: "a", Value: str("1")}))
	if err := s.CreateNamespace(bob, Namespace{App: "cart", Name: "x"}); !errors.Is(err, ErrForbidden) {
		t.Fatal("editor can create namespace")
	}
	if err := s.SetMember(alice, "cart", "alice", ""); err == nil {
		t.Fatal("last owner removed")
	}
	tok, err := s.CreateToken(alice, "cart", "ci", ScopeOpenWrite, "DEV")
	must(t, err)
	tp, err := s.TokenPrincipal(tok.Secret)
	must(t, err)
	must(t, s.SetItem(tp, sc, ItemInput{Key: "b", Value: str("2")}))
	if _, err := s.Publish(tp, sc, PublishInput{}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetItem(tp, Scope{"cart", "PRO", "default", "application"}, ItemInput{Key: "b", Value: str("2")}); !errors.Is(err, ErrForbidden) {
		t.Fatal("DEV token used in PRO")
	}
	ro, _ := s.CreateToken(alice, "cart", "ro", ScopeOpenRead, "")
	rp, _ := s.TokenPrincipal(ro.Secret)
	if err := s.SetItem(rp, sc, ItemInput{Key: "c", Value: str("3")}); !errors.Is(err, ErrForbidden) {
		t.Fatal("read token can write")
	}
	cl, _ := s.CreateToken(alice, "cart", "cl", ScopeClient, "")
	if _, err := s.TokenPrincipal(cl.Secret); err == nil {
		t.Fatal("client token accepted on management API")
	}
	must(t, s.DeleteToken(alice, "cart", tok.ID))
	if _, err := s.TokenPrincipal(tok.Secret); err == nil {
		t.Fatal("revoked token still works")
	}
	logs, _ := s.AuditLog(alice, "cart", 0, 0)
	if len(logs) < 5 {
		t.Fatalf("expected audit entries, got %d", len(logs))
	}
}

func TestClusterFallbackCompareSyncSearch(t *testing.T) {
	s, admin := newTestService(t)
	_, err := s.CreateApp(admin, App{ID: "geo"})
	must(t, err)
	must(t, s.CreateCluster(admin, "geo", "DEV", "sh"))
	def := Scope{"geo", "DEV", "default", "application"}
	sh := Scope{"geo", "DEV", "sh", "application"}
	must(t, s.SetItem(admin, def, ItemInput{Key: "region", Value: str("global")}))
	_, err = s.Publish(admin, def, PublishInput{})
	must(t, err)
	cfg, err := s.FetchConfig(sh, ClientInfo{}, false)
	must(t, err)
	if cfg.Cluster != "default" || cfg.Configurations["region"] != "global" {
		t.Fatalf("fallback failed %+v", cfg)
	}
	must(t, s.SetItem(admin, sh, ItemInput{Key: "region", Value: str("shanghai")}))
	_, err = s.Publish(admin, sh, PublishInput{})
	must(t, err)
	cfg, _ = s.FetchConfig(sh, ClientInfo{}, false)
	if cfg.Cluster != "sh" || cfg.Configurations["region"] != "shanghai" {
		t.Fatalf("cluster override failed %+v", cfg)
	}
	// compare DEV vs PRO drafts, then sync
	pro := Scope{"geo", "PRO", "default", "application"}
	must(t, s.SetItem(admin, def, ItemInput{Key: "timeout", Value: str("3s")}))
	rows, err := s.Compare(admin, def, pro, "draft")
	must(t, err)
	if len(rows) != 2 || rows[0].InRight {
		t.Fatalf("compare wrong %+v", rows)
	}
	n, err := s.Sync(admin, def, pro, []string{"region", "timeout"}, false)
	must(t, err)
	if n != 2 {
		t.Fatalf("synced %d", n)
	}
	rows, _ = s.Compare(admin, def, pro, "draft")
	for _, r := range rows {
		if !r.Same {
			t.Fatalf("not same after sync: %+v", r)
		}
	}
	hits, err := s.Search(admin, "shang")
	must(t, err)
	if len(hits) != 1 || hits[0].Scope.Cluster != "sh" {
		t.Fatalf("search wrong %+v", hits)
	}
	// text mode
	must(t, s.ReplaceText(admin, pro, "# comment\nregion = cn\nnew.key: v\n"))
	st, _ := s.NamespaceState(admin, pro)
	if len(st.Items) != 2 {
		t.Fatalf("text replace wrong %+v", st.Items)
	}
	o, err := s.Overview(admin)
	must(t, err)
	if o.Apps != 1 || o.ReleasesToday != 2 {
		t.Fatalf("overview %+v", o)
	}
}

func TestSeedDemo(t *testing.T) {
	s, admin := newTestService(t)
	if err := s.SeedDemo("admin"); err != nil {
		t.Fatal(err)
	}
	apps, _ := s.Apps(admin)
	if len(apps) != 4 {
		t.Fatalf("want 4 demo apps, got %d", len(apps))
	}
	cfg, err := s.FetchConfig(Scope{"order-service", "PRO", "default", "common.redis"}, ClientInfo{}, false)
	must(t, err)
	if cfg.Configurations["redis.timeout.ms"] != "500" || cfg.Configurations["redis.host"] != "redis-pro.internal" {
		t.Fatalf("demo association %v", cfg.Configurations)
	}
	if sch, _ := s.Schedules(admin, "order-service", "pending"); len(sch) != 1 {
		t.Fatalf("demo schedule %v", sch)
	}
	g, err := s.NamespaceState(admin, Scope{"search-service", "PRO", "default", "application"})
	must(t, err)
	if g.Gray == nil || g.Gray.Instances == 0 {
		t.Fatalf("demo gray should be active with hits: %+v", g.Gray)
	}
	// running it again is a no-op
	must(t, s.SeedDemo("admin"))
	// sync from the live release copies released values, not the draft
	dev := Scope{"order-service", "DEV", "default", "application"}
	fat := Scope{"order-service", "FAT", "default", "application"}
	n, err := s.Sync(admin, dev, fat, []string{"order.timeout.minutes"}, false, "release")
	must(t, err)
	st, _ := s.NamespaceState(admin, fat)
	for _, it := range st.Items {
		if it.Key == "order.timeout.minutes" && (n != 1 || it.Value != "15") {
			t.Fatalf("sync from release copied %q", it.Value)
		}
	}
}

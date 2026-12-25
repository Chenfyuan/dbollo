package core

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Chenfyuan/dbollo/server/internal/secure"
	"github.com/Chenfyuan/dbollo/server/internal/testdb"
)

// newKeyedService is newTestService with its own master key, so a second
// instance cannot read the first one's ciphertext.
func newKeyedService(t *testing.T, seed byte) (*Service, *Principal) {
	t.Helper()
	return newKeyedServiceAt(t, testdb.DSN(t), seed)
}

func newKeyedServiceAt(t *testing.T, dsn string, seed byte) (*Service, *Principal) {
	t.Helper()
	db, err := Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i) ^ seed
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

const testPass = "correct horse battery"

// seedSource builds an instance with most of what an export covers: two
// apps, a public namespace and an association with an override, a JSON
// namespace, a secret, an extra cluster, a release window, members with an
// environment grant, an approval namespace and an unpublished draft.
//
// The source is always SQLite, so with DBOLLO_TEST_DB set the imports run
// across database kinds (SQLite to MySQL or PostgreSQL).
func seedSource(t *testing.T) (*Service, *Principal) {
	s, admin := newKeyedServiceAt(t, filepath.Join(t.TempDir(), "source.db"), 0)
	must(t, s.CreateUser(admin, "alice", "Alice", "secret123", false))
	_, err := s.CreateApp(admin, App{ID: "infra", Name: "基础设施"})
	must(t, err)
	_, err = s.CreateApp(admin, App{ID: "order", Name: "订单", Description: "订单服务"})
	must(t, err)
	must(t, s.CreateNamespace(admin, Namespace{App: "infra", Name: "infra.common", Format: "properties", Public: true, Description: "公共"}))
	_, err = s.LinkNamespace(admin, "order", LinkInput{App: "infra", Namespace: "infra.common"})
	must(t, err)
	must(t, s.CreateNamespace(admin, Namespace{App: "order", Name: "rules.json", Format: "json", Schema: `{"type":"object"}`}))
	must(t, s.CreateNamespace(admin, Namespace{App: "order", Name: "gated", Format: "properties", RequireApproval: true}))
	must(t, s.CreateCluster(admin, "order", "PRO", "sh"))
	must(t, s.SetMember(admin, "order", "alice", RoleEditor))
	must(t, s.SetEnvMember(admin, "order", "PRO", "alice", RoleEditor))
	_, err = s.SetReleasePolicy(admin, "order", "PRO", ReleasePolicy{TZ: "Asia/Shanghai", Windows: []Window{{Days: []int{1, 2, 3, 4, 5, 6, 7}, Start: "00:00", End: "24:00"}}})
	must(t, err)

	set := func(sc Scope, key, val string, secret bool) {
		t.Helper()
		must(t, s.SetItem(admin, sc, ItemInput{Key: key, Value: str(val), Secret: secret, Comment: "备注 " + key}))
	}
	pub := func(sc Scope) {
		t.Helper()
		_, err := s.Publish(admin, sc, PublishInput{Title: "v"})
		must(t, err)
	}
	common := Scope{App: "infra", Env: "DEV", Cluster: "default", NS: "infra.common"}
	set(common, "log.level", "info", false)
	set(common, "timeout", "3s", false)
	pub(common)
	link := Scope{App: "order", Env: "DEV", Cluster: "default", NS: "infra.common"}
	set(link, "timeout", "5s", false)
	pub(link)
	app := Scope{App: "order", Env: "DEV", Cluster: "default", NS: "application"}
	set(app, "db.url", "jdbc:mysql://dev/order", false)
	set(app, "db.password", "s3cret-dev", true)
	pub(app)
	set(app, "feature.x", "on", false) // unpublished
	js := Scope{App: "order", Env: "DEV", Cluster: "default", NS: "rules.json"}
	must(t, s.ReplaceText(admin, js, `{"limit": 10, "names": ["a", "b"]}`))
	pub(js)
	pro := Scope{App: "order", Env: "PRO", Cluster: "sh", NS: "application"}
	set(pro, "db.url", "jdbc:mysql://pro-sh/order", false)
	set(pro, "db.password", "s3cret-pro", true)
	pub(pro)
	return s, admin
}

// clientView is what a client with a token gets for every namespace of
// the given scopes.
func clientView(t *testing.T, s *Service, scopes []Scope) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, sc := range scopes {
		cfg, err := s.FetchConfig(sc, ClientInfo{ID: "t"}, true)
		if errors.Is(err, ErrNotFound) {
			out[sc.key()] = "<none>"
			continue
		}
		must(t, err)
		b, _ := json.Marshal(cfg.Configurations)
		out[sc.key()] = cfg.Format + " " + string(b)
	}
	return out
}

var seededScopes = []Scope{
	{App: "infra", Env: "DEV", Cluster: "default", NS: "infra.common"},
	{App: "order", Env: "DEV", Cluster: "default", NS: "infra.common"},
	{App: "order", Env: "DEV", Cluster: "default", NS: "application"},
	{App: "order", Env: "DEV", Cluster: "default", NS: "rules.json"},
	{App: "order", Env: "PRO", Cluster: "sh", NS: "application"},
	{App: "order", Env: "PRO", Cluster: "default", NS: "application"},
}

func roundTrip(t *testing.T, b *Bundle) *Bundle {
	t.Helper()
	raw, err := json.Marshal(b)
	must(t, err)
	var out Bundle
	must(t, json.Unmarshal(raw, &out))
	return &out
}

func TestExportImportRoundTrip(t *testing.T) {
	src, sadmin := seedSource(t)
	b, err := src.Export(sadmin, ExportOptions{Drafts: true, Passphrase: testPass})
	must(t, err)
	if b.Secrets.Mode != SecretsEncrypted || b.Secrets.Count == 0 {
		t.Fatalf("secrets %+v", b.Secrets)
	}
	raw, _ := json.Marshal(b)
	if strings.Contains(string(raw), "s3cret") {
		t.Fatal("secret value in plain text in the export")
	}
	b = roundTrip(t, b)

	dst, dadmin := newKeyedService(t, 0x5a)
	must(t, dst.CreateUser(dadmin, "alice", "Alice", "secret123", false))
	// the live window in PRO is open all day, so publishing goes out
	dry, err := dst.Import(dadmin, b, ImportOptions{DryRun: true, Publish: true, Passphrase: testPass})
	must(t, err)
	if !dry.OK || dry.Summary["create"] == 0 {
		t.Fatalf("dry run %+v", dry)
	}
	if apps, _ := dst.Apps(dadmin); len(apps) != 0 {
		t.Fatal("dry run wrote apps")
	}
	rep, err := dst.Import(dadmin, b, ImportOptions{Publish: true, Passphrase: testPass})
	must(t, err)
	if !rep.OK {
		t.Fatalf("import %+v", rep)
	}
	// the plan and the import agree
	if len(dry.Actions) != len(rep.Actions) {
		t.Fatalf("plan has %d steps, import %d", len(dry.Actions), len(rep.Actions))
	}
	for i := range dry.Actions {
		if dry.Actions[i].Target != rep.Actions[i].Target || dry.Actions[i].Action != rep.Actions[i].Action {
			t.Fatalf("step %d: plan %+v, import %+v", i, dry.Actions[i], rep.Actions[i])
		}
	}
	if want, got := clientView(t, src, seededScopes), clientView(t, dst, seededScopes); !reflect.DeepEqual(want, got) {
		t.Fatalf("clients see different config\nsource %v\ntarget %v", want, got)
	}
	// the approval namespace was empty, the unpublished draft came along
	st, err := dst.NamespaceState(dadmin, Scope{App: "order", Env: "DEV", Cluster: "default", NS: "application"})
	must(t, err)
	if len(st.Changes) != 1 || st.Changes[0].Key != "feature.x" {
		t.Fatalf("draft changes %+v", st.Changes)
	}
	for _, it := range st.Items {
		if it.Key == "db.url" && it.Comment != "备注 db.url" {
			t.Fatalf("comment %q", it.Comment)
		}
	}
	// the secret was re-encrypted with the target's key
	pw, err := dst.RevealItem(dadmin, Scope{App: "order", Env: "PRO", Cluster: "sh", NS: "application"}, "db.password")
	must(t, err)
	if pw != "s3cret-pro" {
		t.Fatalf("secret %q", pw)
	}
	// structure, members, grants and windows
	ns, err := dst.namespace("order", "gated")
	must(t, err)
	if !ns.RequireApproval {
		t.Fatal("approval setting lost")
	}
	if ns, err := dst.namespace("order", "rules.json"); err != nil || ns.Schema == "" || ns.Format != "json" {
		t.Fatalf("json namespace %+v %v", ns, err)
	}
	ms, err := dst.Members(dadmin, "order")
	must(t, err)
	var alice *Member
	for i := range ms {
		if ms[i].Username == "alice" {
			alice = &ms[i]
		}
	}
	if alice == nil || alice.Role != RoleEditor || alice.EnvRoles["PRO"] != RoleEditor {
		t.Fatalf("members %+v", ms)
	}
	pol, err := dst.policy("order", "PRO")
	must(t, err)
	if pol.TZ != "Asia/Shanghai" || len(pol.Windows) != 1 {
		t.Fatalf("policy %+v", pol)
	}

	// importing the same file again changes nothing and adds no release
	var before int
	must(t, dst.DB.QueryRow(`SELECT COUNT(*) FROM releases`).Scan(&before))
	again, err := dst.Import(dadmin, b, ImportOptions{Publish: true, Passphrase: testPass})
	must(t, err)
	var after int
	must(t, dst.DB.QueryRow(`SELECT COUNT(*) FROM releases`).Scan(&after))
	if after != before {
		t.Fatalf("second import added %d releases", after-before)
	}
	for _, a := range again.Actions {
		if a.Action != "unchanged" {
			t.Fatalf("second import: %+v", a)
		}
	}
	// and the export of the target matches the source's
	b2, err := dst.Export(dadmin, ExportOptions{Drafts: true})
	must(t, err)
	b1, err := src.Export(sadmin, ExportOptions{Drafts: true})
	must(t, err)
	strip := func(b *Bundle) string {
		for i := range b.Apps {
			for j := range b.Apps[i].Envs {
				for k := range b.Apps[i].Envs[j].Clusters {
					for l := range b.Apps[i].Envs[j].Clusters[k].Namespaces {
						if r := b.Apps[i].Envs[j].Clusters[k].Namespaces[l].Release; r != nil {
							r.Version, r.Title, r.CreatedAt = 0, "", ""
						}
					}
				}
			}
			// the importer becomes an owner of the apps it creates
			ms := b.Apps[i].Members[:0]
			for _, m := range b.Apps[i].Members {
				if m.Username != "admin" {
					ms = append(ms, m)
				}
			}
			b.Apps[i].Members = ms
		}
		x, _ := json.Marshal(b.Apps)
		return string(x)
	}
	if strip(b1) != strip(b2) {
		t.Fatalf("exports differ\nsource %s\ntarget %s", strip(b1), strip(b2))
	}
	var n int
	must(t, dst.DB.QueryRow(`SELECT COUNT(*) FROM audit WHERE action = 'app.import'`).Scan(&n))
	if n == 0 {
		t.Fatal("import not audited")
	}
}

func TestImportIntoDraftsByDefault(t *testing.T) {
	src, sadmin := seedSource(t)
	b, err := src.Export(sadmin, ExportOptions{Passphrase: testPass})
	must(t, err)
	dst, dadmin := newKeyedService(t, 0x33)
	rep, err := dst.Import(dadmin, roundTrip(t, b), ImportOptions{Passphrase: testPass})
	must(t, err)
	if !rep.OK {
		t.Fatalf("%+v", rep)
	}
	var n int
	must(t, dst.DB.QueryRow(`SELECT COUNT(*) FROM releases`).Scan(&n))
	if n != 0 {
		t.Fatalf("%d releases without --publish", n)
	}
	// publishing in a second run releases exactly the drafts
	rep, err = dst.Import(dadmin, roundTrip(t, b), ImportOptions{Passphrase: testPass, Publish: true})
	must(t, err)
	if !rep.OK {
		t.Fatalf("%+v", rep)
	}
	if want, got := clientView(t, src, seededScopes), clientView(t, dst, seededScopes); !reflect.DeepEqual(want, got) {
		t.Fatalf("source %v\ntarget %v", want, got)
	}
}

func TestImportWithoutSecretValues(t *testing.T) {
	src, sadmin := seedSource(t)
	b, err := src.Export(sadmin, ExportOptions{})
	must(t, err)
	raw, _ := json.Marshal(b)
	if strings.Contains(string(raw), "s3cret") || b.Secrets.Mode != SecretsOmitted {
		t.Fatal("secret exported without a passphrase")
	}
	dst, dadmin := newKeyedService(t, 0x11)
	rep, err := dst.Import(dadmin, roundTrip(t, b), ImportOptions{Publish: true})
	must(t, err)
	if len(rep.Warnings) == 0 {
		t.Fatal("no warning about missing secrets")
	}
	sc := Scope{App: "order", Env: "DEV", Cluster: "default", NS: "application"}
	for _, a := range rep.Actions {
		if a.Target == "order/DEV/default/application" {
			if len(a.MissingSecrets) != 1 || a.MissingSecrets[0] != "db.password" || a.Publish {
				t.Fatalf("%+v", a)
			}
		}
	}
	if _, err := dst.FetchConfig(sc, ClientInfo{}, true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("namespace with a missing secret was published: %v", err)
	}
	// a target that has the secret keeps it
	must(t, dst.SetItem(dadmin, sc, ItemInput{Key: "db.password", Value: str("own-value"), Secret: true}))
	rep, err = dst.Import(dadmin, roundTrip(t, b), ImportOptions{Publish: true})
	must(t, err)
	if !rep.OK {
		t.Fatalf("%+v", rep)
	}
	cfg, err := dst.FetchConfig(sc, ClientInfo{}, true)
	must(t, err)
	if !strings.Contains(string(mustJSON(t, cfg.Configurations)), "own-value") {
		t.Fatalf("%v", cfg.Configurations)
	}
}

func mustApp(t *testing.T, s *Service, p *Principal, id string) string {
	t.Helper()
	_, err := s.CreateApp(p, App{ID: id})
	must(t, err)
	return id
}

func mustJSON(t *testing.T, v any) []byte {
	b, err := json.Marshal(v)
	must(t, err)
	return b
}

func TestImportConflicts(t *testing.T) {
	src, sadmin := seedSource(t)
	b, err := src.Export(sadmin, ExportOptions{Apps: []string{"infra"}})
	must(t, err)
	dst, dadmin := newKeyedService(t, 0x22)
	_, err = dst.CreateApp(dadmin, App{ID: "infra", Name: "基础设施"})
	must(t, err)
	must(t, dst.CreateNamespace(dadmin, Namespace{App: "infra", Name: "infra.common", Format: "properties", Public: true, Description: "公共"}))
	sc := Scope{App: "infra", Env: "DEV", Cluster: "default", NS: "infra.common"}
	must(t, dst.SetItem(dadmin, sc, ItemInput{Key: "log.level", Value: str("debug")}))
	_, err = dst.Publish(dadmin, sc, PublishInput{})
	must(t, err)
	view := func() string { return clientView(t, dst, []Scope{sc})[sc.key()] }
	orig := view()

	rep, err := dst.Import(dadmin, roundTrip(t, b), ImportOptions{Conflict: ConflictFail, Publish: true})
	must(t, err)
	if rep.OK || rep.Aborted == "" || rep.Summary["conflict"] != 1 {
		t.Fatalf("%+v", rep)
	}
	if view() != orig {
		t.Fatal("fail wrote something")
	}
	rep, err = dst.Import(dadmin, roundTrip(t, b), ImportOptions{Publish: true})
	must(t, err)
	if !rep.OK || rep.Summary["skip"] != 1 || view() != orig {
		t.Fatalf("skip %+v", rep)
	}
	rep, err = dst.Import(dadmin, roundTrip(t, b), ImportOptions{Conflict: ConflictOverwrite, Publish: true})
	must(t, err)
	if !rep.OK || view() != clientView(t, src, []Scope{sc})[sc.key()] {
		t.Fatalf("overwrite %+v %s", rep, view())
	}
	// an app's write token imports configuration into the app
	tok, err := dst.CreateToken(dadmin, "infra", "ci", ScopeOpenWrite, "")
	must(t, err)
	tp, err := dst.TokenPrincipal(tok.Secret)
	must(t, err)
	must(t, dst.SetItem(dadmin, sc, ItemInput{Key: "log.level", Value: str("warn")}))
	rep, err = dst.Import(tp, roundTrip(t, b), ImportOptions{Conflict: ConflictOverwrite})
	must(t, err)
	if !rep.OK || len(rep.Warnings) == 0 {
		t.Fatalf("token import %+v", rep)
	}
	// format can never be overwritten
	must(t, dst.DeleteNamespace(dadmin, "infra", "infra.common"))
	must(t, dst.CreateNamespace(dadmin, Namespace{App: "infra", Name: "infra.common", Format: "yaml"}))
	rep, err = dst.Import(dadmin, roundTrip(t, b), ImportOptions{Conflict: ConflictOverwrite})
	must(t, err)
	if rep.OK || rep.Summary["error"] == 0 {
		t.Fatalf("format change %+v", rep)
	}
}

func TestImportFollowsTargetRules(t *testing.T) {
	src, sadmin := seedSource(t)
	b, err := src.Export(sadmin, ExportOptions{Apps: []string{"order", "infra"}, Passphrase: testPass})
	must(t, err)
	dst, dadmin := newKeyedService(t, 0x44)
	must(t, dst.CreateUser(dadmin, "alice", "Alice", "secret123", false))
	must(t, dst.CreateUser(dadmin, "bob", "Bob", "secret123", false))
	rep, err := dst.Import(dadmin, roundTrip(t, b), ImportOptions{Passphrase: testPass})
	must(t, err)
	if !rep.OK {
		t.Fatalf("%+v", rep)
	}
	// an approval namespace gets a change request, not a release
	gb := roundTrip(t, b)
	one := "1"
	for i := range gb.Apps {
		if gb.Apps[i].ID != "order" {
			continue
		}
		for j := range gb.Apps[i].Envs {
			if gb.Apps[i].Envs[j].Name != "DEV" {
				continue
			}
			c := &gb.Apps[i].Envs[j].Clusters[0]
			c.Namespaces = append(c.Namespaces, BundleConfig{Namespace: "gated", Release: &BundleRelease{Version: 1, Items: []BundleItem{{Key: "x", Value: &one}}}})
		}
	}
	rep, err = dst.Import(dadmin, gb, ImportOptions{Passphrase: testPass, Publish: true, Envs: []string{"DEV"}})
	must(t, err)
	gotRequest := false
	for _, a := range rep.Actions {
		if a.Target == "order/DEV/default/gated" {
			gotRequest = strings.Contains(a.Result, "发布申请")
		}
	}
	if !gotRequest {
		t.Fatalf("approval bypassed: %+v", rep.Actions)
	}
	if _, err := dst.FetchConfig(Scope{App: "order", Env: "DEV", Cluster: "default", NS: "gated"}, ClientInfo{}, true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("approval namespace released: %v", err)
	}
	// a freeze on PRO keeps PRO in drafts
	_, err = dst.CreateFreeze(dadmin, Freeze{App: "order", Env: "PRO", EndAt: time.Now().Add(time.Hour).Format(time.RFC3339), Reason: "大促"})
	must(t, err)
	rep, err = dst.Import(dadmin, roundTrip(t, b), ImportOptions{Passphrase: testPass, Publish: true})
	must(t, err)
	for _, a := range rep.Actions {
		if a.Target == "order/PRO/sh/application" && !strings.Contains(a.Result, "未发布") {
			t.Fatalf("freeze ignored: %+v", a)
		}
	}
	if _, err := dst.FetchConfig(Scope{App: "order", Env: "PRO", Cluster: "sh", NS: "application"}, ClientInfo{}, true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("released during a freeze: %v", err)
	}

	// an editor who is not granted the protected environment cannot import into it
	bob, err := dst.Login("bob", "secret123")
	must(t, err)
	must(t, dst.SetMember(dadmin, "order", "bob", RoleEditor))
	rep, err = dst.Import(bob, roundTrip(t, b), ImportOptions{Apps: []string{"order"}, Passphrase: testPass, Conflict: ConflictOverwrite, SkipMembers: true})
	must(t, err)
	sawPro := false
	for _, a := range rep.Actions {
		if strings.HasPrefix(a.Target, "order/PRO/") && a.Kind == "config" {
			sawPro = true
			if a.Action != "error" {
				t.Fatalf("editor imported into PRO: %+v", a)
			}
		}
	}
	if !sawPro {
		t.Fatal("no PRO step")
	}
	// a user outside the app cannot touch it
	carol := addUser(t, dst, dadmin, "carol")
	rep, err = dst.Import(carol, roundTrip(t, b), ImportOptions{Apps: []string{"order"}})
	must(t, err)
	if rep.OK || rep.Actions[len(rep.Actions)-1].Action == "create" {
		t.Fatalf("%+v", rep)
	}
	// and cannot export it
	if _, err := dst.Export(carol, ExportOptions{Apps: []string{"order"}}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("export by outsider: %v", err)
	}
	// a viewer exports without secret values, but not with them
	must(t, dst.SetMember(dadmin, "order", "carol", RoleViewer))
	if _, err := dst.Export(carol, ExportOptions{Apps: []string{"order"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := dst.Export(carol, ExportOptions{Apps: []string{"order"}, Passphrase: testPass}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("viewer exported secrets: %v", err)
	}
	// a token limited to one environment exports only that one
	tok, err := dst.CreateToken(dadmin, "order", "ro", ScopeOpenRead, "DEV")
	must(t, err)
	tp, err := dst.TokenPrincipal(tok.Secret)
	must(t, err)
	tb, err := dst.Export(tp, ExportOptions{})
	must(t, err)
	if len(tb.Apps) != 1 || len(tb.Apps[0].Envs) != 1 || tb.Apps[0].Envs[0].Name != "DEV" {
		t.Fatalf("token export %+v", tb.Apps)
	}
	if _, err := dst.Export(tp, ExportOptions{Envs: []string{"PRO"}}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("token exported PRO: %v", err)
	}
}

func TestImportRejectsBadFiles(t *testing.T) {
	src, sadmin := seedSource(t)
	b, err := src.Export(sadmin, ExportOptions{Passphrase: testPass})
	must(t, err)
	dst, dadmin := newKeyedService(t, 0x66)
	if _, err := dst.Import(dadmin, roundTrip(t, b), ImportOptions{Passphrase: "wrong passphrase!"}); err == nil || !strings.Contains(err.Error(), "口令不正确") {
		t.Fatalf("wrong passphrase: %v", err)
	}
	newer := roundTrip(t, b)
	newer.Version = BundleVersion + 1
	if _, err := dst.Import(dadmin, newer, ImportOptions{}); err == nil || !strings.Contains(err.Error(), "升级") {
		t.Fatalf("newer file: %v", err)
	}
	other := roundTrip(t, b)
	other.Format = "something"
	if _, err := dst.Import(dadmin, other, ImportOptions{}); err == nil {
		t.Fatal("accepted a foreign file")
	}
	// a sealed value moved to another key does not open
	moved := roundTrip(t, b)
	for i := range moved.Apps {
		for j := range moved.Apps[i].Envs {
			for k := range moved.Apps[i].Envs[j].Clusters {
				for l := range moved.Apps[i].Envs[j].Clusters[k].Namespaces {
					if r := moved.Apps[i].Envs[j].Clusters[k].Namespaces[l].Release; r != nil {
						for m := range r.Items {
							if r.Items[m].Secret {
								r.Items[m].Key = "stolen"
							}
						}
					}
				}
			}
		}
	}
	rep, err := dst.Import(dadmin, moved, ImportOptions{Passphrase: testPass})
	must(t, err)
	if rep.OK || rep.Summary["error"] == 0 {
		t.Fatalf("moved ciphertext accepted: %+v", rep)
	}
	if _, err := src.Export(sadmin, ExportOptions{Passphrase: "short"}); err == nil {
		t.Fatal("short passphrase accepted")
	}
	// an app token cannot create apps
	tok, err := dst.CreateToken(dadmin, mustApp(t, dst, dadmin, "other"), "w", ScopeOpenWrite, "")
	must(t, err)
	tp, err := dst.TokenPrincipal(tok.Secret)
	must(t, err)
	rep, err = dst.Import(tp, roundTrip(t, b), ImportOptions{Apps: []string{"infra"}})
	must(t, err)
	if rep.OK {
		t.Fatalf("token created an app: %+v", rep)
	}
	// with a passphrase it is refused before the key is derived: the
	// token can write nothing in this file
	if _, err := dst.Import(tp, roundTrip(t, b), ImportOptions{Passphrase: testPass, Apps: []string{"infra"}}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("token import with passphrase: %v", err)
	}
}

func TestImportEnvMapAndFilters(t *testing.T) {
	src, sadmin := seedSource(t)
	b, err := src.Export(sadmin, ExportOptions{Apps: []string{"infra"}, Envs: []string{"DEV"}})
	must(t, err)
	if len(b.Envs) != 1 || b.Envs[0].Name != "DEV" {
		t.Fatalf("%+v", b.Envs)
	}
	dst, dadmin := newKeyedService(t, 0x77)
	rep, err := dst.Import(dadmin, roundTrip(t, b), ImportOptions{EnvMap: map[string]string{"DEV": "FAT"}, Publish: true})
	must(t, err)
	if !rep.OK {
		t.Fatalf("%+v", rep)
	}
	want := clientView(t, src, []Scope{{App: "infra", Env: "DEV", Cluster: "default", NS: "infra.common"}})
	got := clientView(t, dst, []Scope{{App: "infra", Env: "FAT", Cluster: "default", NS: "infra.common"}})
	for k, v := range want {
		_ = k
		for _, g := range got {
			if g != v {
				t.Fatalf("mapped env: %s vs %s", v, g)
			}
		}
	}
	if _, err := dst.Import(dadmin, roundTrip(t, b), ImportOptions{EnvMap: map[string]string{"PRO": "DEV"}}); err == nil {
		t.Fatal("map of an env not in the file accepted")
	}
	// a non-admin cannot create a missing environment
	nb := roundTrip(t, b)
	nb.Envs[0].Name = "NEWENV"
	nb.Apps[0].Envs[0].Name = "NEWENV"
	u := addUser(t, dst, dadmin, "dave")
	rep, err = dst.Import(u, nb, ImportOptions{})
	must(t, err)
	if rep.OK || rep.Actions[0].Kind != "env" || rep.Actions[0].Action != "error" {
		t.Fatalf("%+v", rep.Actions[0])
	}
}

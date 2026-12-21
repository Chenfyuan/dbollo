package apolloimport

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/Chenfyuan/dbollo/server/internal/core"
	"github.com/Chenfyuan/dbollo/server/internal/httpapi"
	"github.com/Chenfyuan/dbollo/server/internal/secure"
	"github.com/Chenfyuan/dbollo/server/internal/testdb"
)

// ---------- a fake Apollo Portal Open API ----------

type fakeApollo struct {
	token       string
	apps        []openApp
	envClusters map[string][]openEnvClusters
	nss         map[string][]openNamespace // env/app/cluster
	releases    map[string]openRelease     // env/app/cluster/ns
	branches    map[string]string          // env/app/cluster/ns -> branch
	appNS       map[string][]openAppNamespace
}

func (f *fakeApollo) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != f.token {
		w.WriteHeader(401)
		return
	}
	path := strings.TrimPrefix(r.URL.EscapedPath(), "/openapi/v1/")
	var parts []string
	for _, p := range strings.Split(path, "/") {
		u, _ := url.PathUnescape(p)
		parts = append(parts, u)
	}
	send := func(v any) { json.NewEncoder(w).Encode(v) }
	switch {
	case path == "apps/authorized":
		send(f.apps)
	case path == "apps":
		want := strings.Split(r.URL.Query().Get("appIds"), ",")
		var out []openApp
		for _, a := range f.apps {
			for _, id := range want {
				if a.AppID == id {
					out = append(out, a)
				}
			}
		}
		send(out)
	case len(parts) == 3 && parts[0] == "apps" && parts[2] == "envclusters":
		send(f.envClusters[parts[1]])
	case len(parts) == 3 && parts[0] == "apps" && parts[2] == "appnamespaces":
		if f.appNS == nil {
			w.WriteHeader(405) // Apollo before 2.5
			return
		}
		send(f.appNS[parts[1]])
	case len(parts) == 7 && parts[0] == "envs" && parts[6] == "namespaces":
		send(f.nss[parts[1]+"/"+parts[3]+"/"+parts[5]])
	case len(parts) == 10 && parts[8] == "releases" && parts[9] == "latest":
		if rel, ok := f.releases[parts[1]+"/"+parts[3]+"/"+parts[5]+"/"+parts[7]]; ok {
			send(rel)
		} // else: 200 with an empty body, like Apollo
	case len(parts) == 9 && parts[8] == "branches":
		if b, ok := f.branches[parts[1]+"/"+parts[3]+"/"+parts[5]+"/"+parts[7]]; ok {
			send(openNamespace{ClusterName: b})
		}
	default:
		w.WriteHeader(404)
	}
}

// newFakeApollo builds the Apollo used by the tests:
//
//	InfraCommon   owns public TEST1.redis (properties) and TEST1.log.yaml
//	SampleApp     application (+ PRO cluster SHAJQ, an unpublished edit, a
//	              gray branch), datasource.json, banner.txt, layout.xml,
//	              legacy (a key Dbollo can't store); associates TEST1.redis
//	              with an override in PRO
//	order-service associates TEST1.redis without override and TEST1.log.yaml
//	EmptyApp      nothing published
func newFakeApollo() *fakeApollo {
	f := &fakeApollo{token: "tok", envClusters: map[string][]openEnvClusters{}, nss: map[string][]openNamespace{}, releases: map[string]openRelease{}, branches: map[string]string{}}
	f.apps = []openApp{{AppID: "EmptyApp", Name: "空应用"}, {AppID: "InfraCommon", Name: "基础组件", OwnerName: "ops"}, {AppID: "SampleApp", Name: "示例应用"}, {AppID: "order-service", Name: "订单服务"}}
	for _, a := range f.apps {
		f.envClusters[a.AppID] = []openEnvClusters{{Env: "DEV", Clusters: []string{"default"}}, {Env: "PRO", Clusters: []string{"default"}}}
	}
	f.envClusters["SampleApp"][1].Clusters = []string{"default", "SHAJQ"}
	ns := func(env, app, cluster, name, format string, public bool, items ...openItem) {
		k := env + "/" + app + "/" + cluster
		f.nss[k] = append(f.nss[k], openNamespace{AppID: app, ClusterName: cluster, NamespaceName: name, Format: format, IsPublic: public, Comment: name + " 说明", Items: items})
	}
	rel := func(env, app, cluster, name string, conf map[string]string) {
		f.releases[env+"/"+app+"/"+cluster+"/"+name] = openRelease{Name: "rel-" + name, Configurations: conf, CreatedTime: "2026-01-02T03:04:05.000+0800"}
	}
	props := func(m map[string]string) []openItem {
		var out []openItem
		for k, v := range m {
			out = append(out, openItem{Key: k, Value: v})
		}
		return out
	}
	for _, env := range []string{"DEV", "PRO"} {
		lc := strings.ToLower(env)
		redis := map[string]string{"redis.host": "redis-" + lc, "redis.port": "6379"}
		ns(env, "InfraCommon", "default", "application", "properties", false)
		ns(env, "InfraCommon", "default", "TEST1.redis", "properties", true, props(redis)...)
		rel(env, "InfraCommon", "default", "TEST1.redis", redis)
		logYAML := "logging:\n  level: INFO\n  appenders: [console]\n"
		ns(env, "InfraCommon", "default", "TEST1.log.yaml", "yaml", true, openItem{Key: "content", Value: logYAML})
		rel(env, "InfraCommon", "default", "TEST1.log.yaml", map[string]string{"content": logYAML})

		app := map[string]string{"server.port": "8080", "db.password": "pw-" + lc, "multi.line": "a\nb", "empty": ""}
		items := append(props(app), openItem{Key: "", Value: "", Comment: "# a comment line"})
		items[0].Comment = "注释 " + items[0].Key
		ns(env, "SampleApp", "default", "application", "properties", false, items...)
		rel(env, "SampleApp", "default", "application", app)
		ds := `{"url":"jdbc:mysql://db-` + lc + `/app","pool":{"max":20}}`
		ns(env, "SampleApp", "default", "datasource.json", "json", false, openItem{Key: "content", Value: ds})
		rel(env, "SampleApp", "default", "datasource.json", map[string]string{"content": ds})
		ns(env, "SampleApp", "default", "banner.txt", "txt", false, openItem{Key: "content", Value: "hello " + env})
		rel(env, "SampleApp", "default", "banner.txt", map[string]string{"content": "hello " + env})
		ns(env, "SampleApp", "default", "layout.xml", "xml", false, openItem{Key: "content", Value: "<x>" + env + "</x>"})
		rel(env, "SampleApp", "default", "layout.xml", map[string]string{"content": "<x>" + env + "</x>"})
		ns(env, "SampleApp", "default", "TEST1.redis", "properties", true)
		ns(env, "order-service", "default", "application", "properties", false, openItem{Key: "timeout", Value: "30s"})
		rel(env, "order-service", "default", "application", map[string]string{"timeout": "30s"})
		ns(env, "order-service", "default", "TEST1.redis", "properties", true)
		ns(env, "order-service", "default", "TEST1.log.yaml", "yaml", true)
		ns(env, "EmptyApp", "default", "application", "properties", false)
	}
	// SampleApp details
	f.nss["DEV/SampleApp/default"][0].Items[0].Value = "8081" // unpublished edit
	f.branches["PRO/SampleApp/default/application"] = "20260101-gray"
	ns("DEV", "SampleApp", "default", "legacy", "properties", false, openItem{Key: "old key", Value: "1"}, openItem{Key: "ok", Value: "2"})
	rel("DEV", "SampleApp", "default", "legacy", map[string]string{"old key": "1", "ok": "2"})
	ns("PRO", "SampleApp", "default", "legacy", "properties", false)
	rel("PRO", "SampleApp", "default", "TEST1.redis", map[string]string{"redis.host": "redis-sample"})
	f.nss["PRO/SampleApp/default"][len(f.nss["PRO/SampleApp/default"])-2].Items = []openItem{{Key: "redis.host", Value: "redis-sample"}}
	for _, n := range f.nss["PRO/SampleApp/default"] {
		if n.NamespaceName != "TEST1.redis" && n.NamespaceName != "legacy" {
			ns("PRO", "SampleApp", "SHAJQ", n.NamespaceName, n.Format, n.IsPublic)
		}
	}
	ns("PRO", "SampleApp", "SHAJQ", "TEST1.redis", "properties", true)
	f.nss["PRO/SampleApp/SHAJQ"][0].Items = []openItem{{Key: "server.port", Value: "9090"}}
	rel("PRO", "SampleApp", "SHAJQ", "application", map[string]string{"server.port": "9090"})
	return f
}

// ---------- an in-process Dbollo ----------

func startDbollo(t *testing.T) (*httptest.Server, *core.Service) {
	t.Helper()
	db, err := core.Open(testdb.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	key, _ := secure.LoadOrCreateKey(t.TempDir())
	ci, _ := secure.NewCipher(key)
	svc, err := core.New(db, ci)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(httpapi.New(svc, fstest.MapFS{"index.html": {Data: []byte("x")}}))
	t.Cleanup(func() { srv.Close(); svc.Close(context.Background()); db.Close() })
	return srv, svc
}

// fetch reads what a client gets from Dbollo.
func fetch(t *testing.T, base, token, app, env, cluster, ns string) (int, map[string]string) {
	t.Helper()
	req, _ := http.NewRequest("GET", base+"/v1/configs/"+app+"/"+env+"/"+cluster+"/"+ns, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out struct {
		Configurations map[string]string `json:"configurations"`
	}
	b, _ := io.ReadAll(resp.Body)
	json.Unmarshal(b, &out)
	return resp.StatusCode, out.Configurations
}

func clientToken(t *testing.T, d *Dbollo, app string) string {
	var tok struct {
		Token string `json:"token"`
	}
	if err := d.do(context.Background(), "POST", "/api/apps/"+app+"/tokens", map[string]string{"name": "t", "scope": "client"}, &tok); err != nil {
		t.Fatal(err)
	}
	return tok.Token
}

func readOpenAPI(t *testing.T, f *fakeApollo, owners map[string]string) *Snapshot {
	t.Helper()
	ap := httptest.NewServer(f)
	t.Cleanup(ap.Close)
	snap, err := (&OpenAPISource{Portal: ap.URL, Token: f.token, PublicOwners: owners}).Read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return snap
}

func statuses(rep *Report) map[string]string {
	out := map[string]string{}
	for _, r := range rep.Results {
		out[r.Apollo] = r.Status
	}
	return out
}

func TestImportFromOpenAPI(t *testing.T) {
	ctx := context.Background()
	f := newFakeApollo()
	f.appNS = map[string][]openAppNamespace{} // Apollo 2.5+: owners are known
	for _, a := range f.apps {
		f.appNS[a.AppID] = []openAppNamespace{{Name: "application", AppID: a.AppID, Format: "properties"}}
	}
	f.appNS["InfraCommon"] = append(f.appNS["InfraCommon"], openAppNamespace{Name: "TEST1.redis", Format: "properties", IsPublic: true, Comment: "Redis"}, openAppNamespace{Name: "TEST1.log.yaml", Format: "yaml", IsPublic: true})
	f.appNS["SampleApp"] = append(f.appNS["SampleApp"], openAppNamespace{Name: "datasource.json", Format: "json"}, openAppNamespace{Name: "banner.txt", Format: "txt"}, openAppNamespace{Name: "layout.xml", Format: "xml"}, openAppNamespace{Name: "legacy", Format: "properties"})
	snap := readOpenAPI(t, f, nil)
	if len(snap.Warnings) != 0 {
		t.Fatalf("warnings: %v", snap.Warnings)
	}
	if snap.Public["TEST1.redis"].App != "InfraCommon" || snap.Public["TEST1.redis"].Guessed {
		t.Fatalf("public: %+v", snap.Public)
	}

	srv, _ := startDbollo(t)
	d, err := Login(ctx, srv.URL, "admin", "admin123")
	if err != nil {
		t.Fatal(err)
	}
	opt := Options{Publish: true, SecretKeys: regexp.MustCompile(DefaultSecretKeys)}

	// dry run: everything would be created, nothing is written
	dry := opt
	dry.DryRun = true
	rep, err := Import(ctx, d, snap, dry)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Summary.WouldPublish != 16 || rep.Summary.Failed != 1 {
		t.Fatalf("dry run summary %+v\n%s", rep.Summary, render(rep))
	}
	if a, _ := d.app(ctx, "sampleapp"); a != nil {
		t.Fatal("dry run created an app")
	}

	rep, err = Import(ctx, d, snap, opt)
	if err != nil {
		t.Fatal(err)
	}
	st := statuses(rep)
	if rep.Summary.Published != 16 || rep.Summary.Failed != 1 || st["SampleApp/DEV/default/legacy"] != StatusFailed || len(rep.Errors) != 0 {
		t.Fatalf("summary %+v\n%s", rep.Summary, render(rep))
	}
	// new apps enforce client auth by default, and the report says so
	if !strings.Contains(strings.Join(rep.Warnings, ""), "client 令牌") {
		t.Fatalf("no token hint:\n%s", render(rep))
	}
	if code, _ := fetch(t, srv.URL, "", "sampleapp", "PRO", "default", "application"); code != 401 {
		t.Fatalf("tokenless client of a new app: %d, want 401", code)
	}
	// what clients with a token now read
	toks := map[string]string{}
	check := func(app, env, cluster, ns string, want map[string]string) {
		t.Helper()
		if toks[app] == "" {
			toks[app] = clientToken(t, d, app)
		}
		code, got := fetch(t, srv.URL, toks[app], app, env, cluster, ns)
		if code != 200 || !reflect.DeepEqual(got, want) {
			t.Fatalf("%s/%s/%s/%s = %d %v, want %v", app, env, cluster, ns, code, got, want)
		}
	}
	check("sampleapp", "PRO", "default", "application", map[string]string{"server.port": "8080", "db.password": "pw-pro", "multi.line": "a\nb", "empty": ""})
	check("sampleapp", "DEV", "default", "application", map[string]string{"server.port": "8080", "db.password": "pw-dev", "multi.line": "a\nb", "empty": ""})
	check("sampleapp", "PRO", "SHAJQ", "application", map[string]string{"server.port": "9090"})
	check("sampleapp", "PRO", "SHAJQ", "banner.txt", map[string]string{"content": "hello PRO"}) // falls back to default
	check("sampleapp", "DEV", "default", "layout.xml", map[string]string{"content": "<x>DEV</x>"})
	check("sampleapp", "PRO", "default", "TEST1.redis", map[string]string{"redis.host": "redis-sample", "redis.port": "6379"})
	check("sampleapp", "DEV", "default", "TEST1.redis", map[string]string{"redis.host": "redis-dev", "redis.port": "6379"})
	check("order-service", "PRO", "default", "TEST1.redis", map[string]string{"redis.host": "redis-pro", "redis.port": "6379"})
	if code, _ := fetch(t, srv.URL, clientToken(t, d, "emptyapp"), "emptyapp", "DEV", "default", "application"); code != 404 {
		t.Fatalf("never-published namespace: %d", code)
	}
	// secrets are hidden from tokenless clients (once the app lets them in)
	if err := d.do(ctx, "PUT", "/api/apps/sampleapp", map[string]string{"name": "SampleApp", "clientAuthMode": "warn"}, nil); err != nil {
		t.Fatal(err)
	}
	if code, got := fetch(t, srv.URL, "", "sampleapp", "PRO", "default", "application"); code != 200 || got["db.password"] != "" || got["server.port"] != "8080" {
		t.Fatalf("tokenless fetch in warn mode: %d %v", code, got)
	}
	// comments come from Apollo's working items; formats and descriptions too
	stt, err := d.state(ctx, "sampleapp", "DEV", "default", "datasource.json")
	if err != nil || stt.Namespace.Format != "json" || stt.Head == nil {
		t.Fatalf("datasource.json: %+v %v", stt, err)
	}
	nss, _ := d.namespaces(ctx, "sampleapp")
	for _, n := range nss {
		if n.Name == "layout.xml" && (n.Format != "text" || !strings.Contains(n.Description, "XML")) {
			t.Fatalf("layout.xml: %+v", n)
		}
		if n.Name == "TEST1.redis" && n.LinkApp != "infracommon" {
			t.Fatalf("link: %+v", n)
		}
	}
	// warnings for what was not carried over
	var warned []string
	for _, r := range rep.Results {
		for _, w := range r.Warnings {
			warned = append(warned, r.Apollo+": "+w)
		}
	}
	joined := strings.Join(warned, "\n")
	for _, w := range []string{"SampleApp/DEV/default/application: Apollo 里还有未发布的修改", "SampleApp/PRO/default/application: Apollo 里有灰度分支 20260101-gray"} {
		if !strings.Contains(joined, w) {
			t.Fatalf("missing warning %q in\n%s", w, joined)
		}
	}

	// a second run changes nothing
	rep, err = Import(ctx, d, snap, opt)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Summary.Unchanged != 16 || len(rep.Actions) != 0 {
		t.Fatalf("second run %+v\n%s", rep.Summary, render(rep))
	}

	// Apollo changes; a Dbollo draft edit blocks one namespace
	f.releases["PRO/SampleApp/default/application"] = openRelease{Name: "v2", Configurations: map[string]string{"server.port": "8080", "db.password": "pw-pro2", "new": "1"}}
	f.releases["DEV/SampleApp/default/legacy"] = openRelease{Configurations: map[string]string{"ok": "3"}}
	snap = readOpenAPI(t, f, nil)
	if err := d.do(ctx, "PUT", nsPath("sampleapp", "DEV", "default", "banner.txt", "text"), map[string]string{"text": "edited in dbollo"}, nil); err != nil {
		t.Fatal(err)
	}
	rep, err = Import(ctx, d, snap, opt)
	if err != nil {
		t.Fatal(err)
	}
	var pro NSResult
	for _, r := range rep.Results {
		if r.Apollo == "SampleApp/PRO/default/application" {
			pro = r
		}
	}
	st = statuses(rep)
	if pro.Status != StatusPublished || !reflect.DeepEqual(pro.Added, []string{"new"}) || !reflect.DeepEqual(pro.Changed, []string{"db.password"}) || !reflect.DeepEqual(pro.Removed, []string{"empty", "multi.line"}) ||
		st["SampleApp/DEV/default/legacy"] != StatusPublished || st["SampleApp/DEV/default/banner.txt"] != StatusSkipped || rep.Summary.Published != 2 {
		t.Fatalf("third run %+v %+v\n%s", rep.Summary, pro, render(rep))
	}
	check("sampleapp", "PRO", "default", "application", map[string]string{"server.port": "8080", "db.password": "pw-pro2", "new": "1"})
	// --overwrite-drafts replaces the Dbollo edit with Apollo's release
	opt.OverwriteDrafts = true
	rep, _ = Import(ctx, d, snap, opt)
	if st := statuses(rep); st["SampleApp/DEV/default/banner.txt"] != StatusUnchanged {
		// the draft differed from the head only by the Dbollo edit: after
		// replacing it, draft and head match again
		t.Fatalf("overwrite: %v\n%s", st["SampleApp/DEV/default/banner.txt"], render(rep))
	}
}

func TestImportOldOpenAPIGuessesOwners(t *testing.T) {
	ctx := context.Background()
	f := newFakeApollo() // no app namespace list: Apollo before 2.5
	snap := readOpenAPI(t, f, nil)
	if _, ok := snap.Public["TEST1.redis"]; ok {
		t.Fatalf("TEST1.redis is in three apps and should stay unresolved: %+v", snap.Public)
	}
	if p := snap.Public["TEST1.log.yaml"]; p.App != "" { // InfraCommon and order-service
		t.Fatalf("TEST1.log.yaml: %+v", p)
	}
	if len(snap.Warnings) != 2 {
		t.Fatalf("warnings %v", snap.Warnings)
	}
	srv, _ := startDbollo(t)
	d, _ := Login(ctx, srv.URL, "admin", "admin123")
	rep, err := Import(ctx, d, snap, Options{Publish: true})
	if err != nil {
		t.Fatal(err)
	}
	if st := statuses(rep); st["InfraCommon/DEV/default/TEST1.redis"] != StatusFailed || st["SampleApp/PRO/default/TEST1.redis"] != StatusFailed || st["SampleApp/DEV/default/application"] != StatusPublished {
		t.Fatalf("unresolved owners:\n%s", render(rep))
	}
	// with the owner given, a re-run fixes them up
	snap = readOpenAPI(t, f, map[string]string{"TEST1.redis": "InfraCommon", "TEST1.log.yaml": "InfraCommon"})
	rep, err = Import(ctx, d, snap, Options{Publish: true, SkipInvalidKeys: true})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Failed() || rep.Summary.Published != 6 {
		t.Fatalf("with owners: %+v\n%s", rep.Summary, render(rep))
	}
	if code, got := fetch(t, srv.URL, clientToken(t, d, "order-service"), "order-service", "PRO", "default", "TEST1.log.yaml"); code != 200 || got["content"] == "" {
		t.Fatalf("link to yaml: %d %v", code, got)
	}

	// only a subset of apps, whose public owner is not in Dbollo yet
	srv2, _ := startDbollo(t)
	d2, _ := Login(ctx, srv2.URL, "admin", "admin123")
	rep, _ = Import(ctx, d2, snap, Options{Publish: true, Apps: []string{"order-service"}})
	if st := statuses(rep); st["order-service/DEV/default/application"] != StatusPublished || !strings.Contains(render(rep), "把 InfraCommon 一起导入") {
		t.Fatalf("subset:\n%s", render(rep))
	}
}

func TestImportMapsAndEnvs(t *testing.T) {
	ctx := context.Background()
	snap := readOpenAPI(t, newFakeApollo(), map[string]string{"TEST1.redis": "InfraCommon", "TEST1.log.yaml": "InfraCommon"})
	srv, _ := startDbollo(t)
	d, _ := Login(ctx, srv.URL, "admin", "admin123")
	// PRO -> PROD, which doesn't exist: that environment is reported and skipped
	rep, _ := Import(ctx, d, snap, Options{Publish: true, EnvMap: map[string]string{"PRO": "PROD"}, AppMap: map[string]string{"SampleApp": "sample"}, Envs: []string{"PRO"}, DryRun: true})
	if !rep.Failed() || rep.Summary.Skipped == 0 || !strings.Contains(strings.Join(rep.Errors, ""), "Dbollo 没有环境 PROD") {
		t.Fatalf("missing env:\n%s", render(rep))
	}
	rep, _ = Import(ctx, d, snap, Options{Publish: true, EnvMap: map[string]string{"PRO": "PROD"}, AppMap: map[string]string{"SampleApp": "sample"}, Envs: []string{"PRO"}, CreateEnvs: true, SkipInvalidKeys: true, ClientAuth: "warn"})
	if rep.Failed() {
		t.Fatalf("create env:\n%s", render(rep))
	}
	// --client-auth warn: the new apps let tokenless clients in, and no token hint
	if !strings.Contains(render(rep), "客户端鉴权：观察") || strings.Contains(strings.Join(rep.Warnings, ""), "client 令牌") {
		t.Fatalf("client auth warn:\n%s", render(rep))
	}
	if code, got := fetch(t, srv.URL, "", "sample", "PROD", "SHAJQ", "application"); code != 200 || got["server.port"] != "9090" {
		t.Fatalf("mapped app/env: %d %v", code, got)
	}
	if code, _ := fetch(t, srv.URL, "", "sample", "DEV", "default", "banner.txt"); code != 404 {
		t.Fatalf("DEV should not be imported with --envs PRO: %d", code)
	}
	// two Apollo apps that land on the same Dbollo id are refused
	rep, _ = Import(ctx, d, snap, Options{AppMap: map[string]string{"SampleApp": "order-service"}, DryRun: true})
	if !strings.Contains(strings.Join(rep.Errors, ""), "都会对应到 Dbollo 的 order-service") {
		t.Fatalf("collision:\n%s", render(rep))
	}
	rep, _ = Import(ctx, d, snap, Options{AppMap: map[string]string{"SampleApp": "Bad_ID"}, DryRun: true})
	if !strings.Contains(strings.Join(rep.Errors, ""), "不合法") {
		t.Fatalf("bad id:\n%s", render(rep))
	}
}

func TestSnapshotFileAndCLI(t *testing.T) {
	f := newFakeApollo()
	ap := httptest.NewServer(f)
	defer ap.Close()
	dir := t.TempDir()
	file := filepath.Join(dir, "apollo.json")
	var out, errb bytes.Buffer
	code := Run([]string{"--apollo-portal", ap.URL, "--apollo-token", "tok", "--public-owner", "TEST1.redis=InfraCommon,TEST1.log.yaml=InfraCommon", "--export", file}, &out, &errb)
	if code != 0 || !strings.Contains(out.String(), "4 个应用") {
		t.Fatalf("export: %d %s %s", code, out.String(), errb.String())
	}
	if fi, _ := os.Stat(file); fi.Mode().Perm() != 0o600 {
		t.Fatalf("snapshot mode %v", fi.Mode())
	}
	snap, err := Load(file)
	if err != nil || len(snap.Apps) != 4 || snap.Public["TEST1.redis"].App != "InfraCommon" {
		t.Fatalf("load: %v %+v", err, snap)
	}

	srv, _ := startDbollo(t)
	t.Setenv("DBOLLO_PASSWORD", "admin123")
	report := filepath.Join(dir, "report.json")
	out.Reset()
	errb.Reset()
	code = Run([]string{"--snapshot", file, "--server", srv.URL, "--skip-invalid-keys", "--quiet", "--report", report}, &out, &errb)
	if code != 0 || !strings.Contains(out.String(), "已发布 17") {
		t.Fatalf("import: %d\n%s\n%s", code, out.String(), errb.String())
	}
	var rep Report
	b, _ := os.ReadFile(report)
	if json.Unmarshal(b, &rep) != nil || rep.Summary.Published != 17 {
		t.Fatalf("report file: %s", b)
	}
	// without --skip-invalid-keys the legacy namespace fails: exit 1
	out.Reset()
	code = Run([]string{"--snapshot", file, "--server", srv.URL, "--quiet"}, &out, &errb)
	if code != 1 || !strings.Contains(out.String(), "「old key」") {
		t.Fatalf("invalid key exit %d\n%s", code, out.String())
	}

	for _, args := range [][]string{
		{},
		{"--snapshot", file, "--apollo-portal", ap.URL},
		{"--apollo-portal", ap.URL},
		{"--snapshot", file, "--app-map", "nope"},
		{"--snapshot", file, "--secret-keys", "("},
	} {
		if code := Run(args, io.Discard, io.Discard); code != 2 {
			t.Fatalf("Run(%v) = %d, want 2", args, code)
		}
	}
	t.Setenv("DBOLLO_PASSWORD", "wrong")
	if code := Run([]string{"--snapshot", file, "--server", srv.URL}, io.Discard, io.Discard); code != 1 {
		t.Fatalf("wrong password exit %d", code)
	}
	if code := Run([]string{"--apollo-portal", ap.URL, "--apollo-token", "nope", "--export", file}, io.Discard, io.Discard); code != 1 {
		t.Fatalf("bad token exit %d", code)
	}
}

func TestFormats(t *testing.T) {
	for in, want := range map[string]string{"properties": "properties", "": "properties", "JSON": "json", "yml": "yaml", "yaml": "yaml", "xml": "text", "txt": "text"} {
		if got, ok := DbolloFormat(in); !ok || got != want {
			t.Fatalf("DbolloFormat(%q) = %q", in, got)
		}
	}
	if _, ok := DbolloFormat("toml"); ok {
		t.Fatal("toml")
	}
	for in, want := range map[string]string{
		"mysql://u:p@h:3307/ApolloConfigDB?tls=true": "u:p@tcp(h:3307)/ApolloConfigDB?timeout=10s&tls=true",
		"mysql://u:p@h/ApolloConfigDB":               "u:p@tcp(h:3306)/ApolloConfigDB?timeout=10s",
		"u:p@tcp(h:3306)/ApolloConfigDB":             "u:p@tcp(h:3306)/ApolloConfigDB",
	} {
		if got, err := MySQLDSN(in); err != nil || got != want {
			t.Fatalf("MySQLDSN(%q) = %q, %v", in, got, err)
		}
	}
	if _, err := MySQLDSN("mysql://u:p@h:3306/"); err == nil {
		t.Fatal("missing db name accepted")
	}
}

func render(rep *Report) string {
	var b bytes.Buffer
	PrintReport(&b, rep)
	return b.String()
}

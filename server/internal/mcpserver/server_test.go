package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Chenfyuan/dbollo/server/internal/core"
	"github.com/Chenfyuan/dbollo/server/internal/httpapi"
	"github.com/Chenfyuan/dbollo/server/internal/secure"
	"github.com/Chenfyuan/dbollo/server/internal/testdb"
)

// Plain values that must never come out of the MCP server.
var leaks = []string{"sk-live-flagged", "hunter2", "pw-in-url", "yaml-pass", "billing-secret"}

type fixture struct {
	t         *testing.T
	dbollo    *httptest.Server
	svc       *core.Service
	readToken string // openapi:read on orders, all envs
	devToken  string // openapi:read on orders, DEV only

	mu          sync.Mutex
	writes      []string // non-GET requests that reached Dbollo, other than login
	allowWrites bool     // set by tests of the draft tools
}

func strp(s string) *string { return &s }

func setup(t *testing.T) *fixture {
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
	f := &fixture{t: t, svc: svc}
	api := httpapi.New(svc, nil)
	f.dbollo = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.URL.Path != "/api/login" {
			f.mu.Lock()
			f.writes = append(f.writes, r.Method+" "+r.URL.Path)
			f.mu.Unlock()
		}
		api.ServeHTTP(w, r)
	}))
	t.Cleanup(func() {
		f.dbollo.Close()
		svc.Close(context.Background())
		db.Close()
		f.mu.Lock()
		defer f.mu.Unlock()
		if len(f.writes) > 0 && !f.allowWrites {
			t.Errorf("the MCP server sent requests that are not reads: %v", f.writes)
		}
	})

	admin := &core.Principal{User: "admin", Display: "管理员", Admin: true}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"orders", "billing"} {
		_, err := svc.CreateApp(admin, core.App{ID: id, Name: id})
		must(err)
	}
	dev := core.Scope{App: "orders", Env: "DEV", Cluster: "default", NS: "application"}
	must(svc.SetItem(admin, dev, core.ItemInput{Key: "db.url", Value: strp("jdbc:mysql://app:pw-in-url@db:3306/orders")}))
	must(svc.SetItem(admin, dev, core.ItemInput{Key: "db.password", Value: strp("hunter2")})) // not flagged
	must(svc.SetItem(admin, dev, core.ItemInput{Key: "payment.api-key", Value: strp("sk-live-flagged"), Secret: true}))
	must(svc.SetItem(admin, dev, core.ItemInput{Key: "timeout", Value: strp("30")}))
	_, err = svc.Publish(admin, dev, core.PublishInput{Title: "first"})
	must(err)
	must(svc.SetItem(admin, dev, core.ItemInput{Key: "timeout", Value: strp("45")})) // unpublished

	must(svc.CreateNamespace(admin, core.Namespace{App: "orders", Name: "app.yaml", Format: "yaml"}))
	ysc := core.Scope{App: "orders", Env: "DEV", Cluster: "default", NS: "app.yaml"}
	must(svc.SetItem(admin, ysc, core.ItemInput{Key: "content", Value: strp("db:\n  host: 10.0.0.5\n  password: yaml-pass\n")}))
	_, err = svc.Publish(admin, ysc, core.PublishInput{})
	must(err)

	pro := core.Scope{App: "orders", Env: "PRO", Cluster: "default", NS: "application"}
	must(svc.SetItem(admin, pro, core.ItemInput{Key: "timeout", Value: strp("60")}))
	_, err = svc.Publish(admin, pro, core.PublishInput{})
	must(err)

	bill := core.Scope{App: "billing", Env: "DEV", Cluster: "default", NS: "application"}
	must(svc.SetItem(admin, bill, core.ItemInput{Key: "billing.db", Value: strp("billing-host")}))
	must(svc.SetItem(admin, bill, core.ItemInput{Key: "billing.signing-key", Value: strp("billing-secret"), Secret: true}))

	tok, err := svc.CreateToken(admin, "orders", "mcp", core.ScopeOpenRead, "")
	must(err)
	f.readToken = tok.Secret
	tok, err = svc.CreateToken(admin, "orders", "mcp-dev", core.ScopeOpenRead, "DEV")
	must(err)
	f.devToken = tok.Secret

	must(svc.CreateUser(admin, "lihua", "李华", "lihua-pass-1", false))
	must(svc.SetMember(admin, "billing", "lihua", core.RoleViewer))
	return f
}

// connect returns an MCP client session talking to s in memory.
func connect(t *testing.T, s *Server) *mcp.ClientSession {
	t.Helper()
	ct, st := mcp.NewInMemoryTransports()
	ctx := context.Background()
	if _, err := s.MCP().Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

// call runs a tool; it returns the text and whether it was an error.
func call(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) (string, bool) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	out := b.String()
	for _, l := range leaks {
		if strings.Contains(out, l) {
			t.Errorf("%s leaked %q:\n%s", name, l, out)
		}
	}
	return out, res.IsError
}

func ok(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) string {
	t.Helper()
	out, isErr := call(t, cs, name, args)
	if isErr {
		t.Fatalf("%s failed: %s", name, out)
	}
	return out
}

func tokenServer(t *testing.T, f *fixture, tok string) *Server {
	t.Helper()
	s, err := New(Options{Base: f.dbollo.URL, Fixed: WithToken(f.dbollo.URL, tok, 5*time.Second)})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestToolsAreReadOnly(t *testing.T) {
	f := setup(t)
	cs := connect(t, tokenServer(t, f, f.readToken))
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tl := range res.Tools {
		names = append(names, tl.Name)
		if tl.Annotations == nil || !tl.Annotations.ReadOnlyHint {
			t.Errorf("%s is not marked read-only", tl.Name)
		}
		for _, w := range []string{"set", "publish", "delete", "update", "create", "rollback", "approve"} {
			if strings.Contains(tl.Name, w) {
				t.Errorf("tool %s looks like a write", tl.Name)
			}
		}
	}
	slices.Sort(names)
	want := slices.Clone(ToolNames)
	slices.Sort(want)
	if !slices.Equal(names, want) {
		t.Errorf("tools = %v, want %v", names, want)
	}
	if init := cs.InitializeResult(); init == nil || !strings.Contains(init.Instructions, "read-only") {
		t.Error("instructions should say the server is read-only")
	}
}

func TestReadWithAppToken(t *testing.T) {
	f := setup(t)
	cs := connect(t, tokenServer(t, f, f.readToken))

	if out := ok(t, cs, "list_apps", nil); !strings.Contains(out, `"orders"`) || strings.Contains(out, "billing") {
		t.Errorf("an orders token should see only orders:\n%s", out)
	}
	if out := ok(t, cs, "list_envs", nil); !strings.Contains(out, "PRO") {
		t.Errorf("envs: %s", out)
	}
	app := ok(t, cs, "get_app", map[string]any{"app": "orders"})
	if !strings.Contains(app, "app.yaml") || !strings.Contains(app, `"default"`) {
		t.Errorf("get_app: %s", app)
	}

	cfg := ok(t, cs, "get_config", map[string]any{"app": "orders", "env": "DEV"})
	var got struct {
		Published struct {
			Version json.Number       `json:"version"`
			Content map[string]string `json:"content"`
			Text    string            `json:"text"`
		} `json:"published"`
		Unpublished []struct {
			Key, Old, New string
		} `json:"unpublishedChanges"`
	}
	if err := json.Unmarshal([]byte(cfg), &got); err != nil {
		t.Fatalf("%v\n%s", err, cfg)
	}
	c := got.Published.Content
	if c["payment.api-key"] != Mask || c["db.password"] != Mask || c["timeout"] != "30" {
		t.Errorf("published content: %v", c)
	}
	if c["db.url"] != "jdbc:mysql://app:"+Mask+"@db:3306/orders" {
		t.Errorf("db.url: %q", c["db.url"])
	}
	if len(got.Unpublished) != 1 || got.Unpublished[0].Key != "timeout" || got.Unpublished[0].New != "45" {
		t.Errorf("unpublished changes: %+v", got.Unpublished)
	}
	if strings.Contains(cfg, "draftItems") {
		t.Error("draft items listed without draft=true")
	}
	if out := ok(t, cs, "get_config", map[string]any{"app": "orders", "env": "DEV", "draft": true}); !strings.Contains(out, "draftItems") {
		t.Errorf("draft=true: %s", out)
	}
	yml := ok(t, cs, "get_config", map[string]any{"app": "orders", "env": "DEV", "namespace": "app.yaml"})
	if !strings.Contains(yml, "10.0.0.5") || !strings.Contains(yml, "password: "+Mask) {
		t.Errorf("yaml: %s", yml)
	}

	// another app is out of reach
	if out, isErr := call(t, cs, "get_app", map[string]any{"app": "billing"}); !isErr || !strings.Contains(out, "403") {
		t.Errorf("billing should be forbidden: %v %s", isErr, out)
	}
	if out, isErr := call(t, cs, "get_config", map[string]any{"app": "billing", "env": "DEV"}); !isErr {
		t.Errorf("billing config should be forbidden: %s", out)
	}
	if out := ok(t, cs, "search_configs", map[string]any{"query": "db"}); strings.Contains(out, "billing") || !strings.Contains(out, "db.url") {
		t.Errorf("search: %s", out)
	}
}

func TestReleasesDiffAndHistory(t *testing.T) {
	f := setup(t)
	cs := connect(t, tokenServer(t, f, f.readToken))
	sc := map[string]any{"app": "orders", "env": "DEV"}

	out := ok(t, cs, "list_releases", sc)
	var rels []struct {
		ID    int64  `json:"id"`
		Title string `json:"title"`
		Head  bool   `json:"head"`
	}
	if err := json.Unmarshal([]byte(out), &rels); err != nil || len(rels) != 1 || !rels[0].Head || rels[0].Title != "first" {
		t.Fatalf("releases: %v %s", err, out)
	}
	rel := ok(t, cs, "get_release", map[string]any{"app": "orders", "env": "DEV", "release_id": rels[0].ID})
	if !strings.Contains(rel, `"timeout": "30"`) || !strings.Contains(rel, `"db.password": "`+Mask+`"`) {
		t.Errorf("release: %s", rel)
	}
	diff := ok(t, cs, "diff_releases", map[string]any{"app": "orders", "env": "DEV", "from": "0", "to": "draft"})
	if !strings.Contains(diff, "payment.api-key") || !strings.Contains(diff, `"45"`) {
		t.Errorf("diff: %s", diff)
	}
	if _, isErr := call(t, cs, "diff_releases", map[string]any{"app": "orders", "env": "DEV", "from": "x", "to": "1"}); !isErr {
		t.Error("bad ref accepted")
	}
	cmp := ok(t, cs, "compare_envs", map[string]any{"app": "orders", "left_env": "DEV", "right_env": "PRO"})
	if !strings.Contains(cmp, `"60"`) || !strings.Contains(cmp, `"30"`) {
		t.Errorf("compare: %s", cmp)
	}
	hist := ok(t, cs, "list_change_history", map[string]any{"app": "orders", "limit": 100})
	if !strings.Contains(hist, "item.set") || !strings.Contains(hist, "release") {
		t.Errorf("history: %s", hist)
	}
	if out := ok(t, cs, "list_change_requests", nil); strings.TrimSpace(out) != "[]" {
		t.Errorf("requests: %s", out)
	}
	if out := ok(t, cs, "whoami", nil); !strings.Contains(out, "token:mcp") {
		t.Errorf("whoami: %s", out)
	}
}

func TestEnvLimitedToken(t *testing.T) {
	f := setup(t)
	cs := connect(t, tokenServer(t, f, f.devToken))
	ok(t, cs, "get_config", map[string]any{"app": "orders", "env": "DEV"})
	if out, isErr := call(t, cs, "get_config", map[string]any{"app": "orders", "env": "PRO"}); !isErr {
		t.Errorf("a DEV token read PRO: %s", out)
	}
	if out, isErr := call(t, cs, "list_releases", map[string]any{"app": "orders", "env": "PRO"}); !isErr {
		t.Errorf("a DEV token read PRO releases: %s", out)
	}
}

func TestReadAsUser(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	if _, err := Login(ctx, f.dbollo.URL, "lihua", "wrong", 5*time.Second); err == nil || !strings.Contains(err.Error(), "不正确") {
		t.Fatalf("wrong password: %v", err)
	}
	d, err := Login(ctx, f.dbollo.URL, "lihua", "lihua-pass-1", 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	s, _ := New(Options{Base: f.dbollo.URL, Fixed: d})
	cs := connect(t, s)
	if out := ok(t, cs, "list_apps", nil); !strings.Contains(out, "billing") || strings.Contains(out, `"orders"`) {
		t.Errorf("lihua should see only billing: %s", out)
	}
	if out := ok(t, cs, "get_config", map[string]any{"app": "billing", "env": "DEV", "draft": true}); !strings.Contains(out, "billing-host") {
		t.Errorf("billing draft: %s", out)
	}
	if _, isErr := call(t, cs, "get_config", map[string]any{"app": "orders", "env": "DEV"}); !isErr {
		t.Error("lihua read orders")
	}
	// history across visible apps only
	if out := ok(t, cs, "list_change_history", nil); strings.Contains(out, `"orders"`) {
		t.Errorf("history shows orders: %s", out)
	}
}

func TestClientRefusesWrites(t *testing.T) {
	f := setup(t)
	d := WithToken(f.dbollo.URL, f.readToken, 5*time.Second)
	for _, m := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch} {
		req, _ := http.NewRequest(m, f.dbollo.URL+"/api/apps/orders", strings.NewReader("{}"))
		if _, err := d.client.Do(req); err == nil || !strings.Contains(err.Error(), "只读") {
			t.Errorf("%s went through: %v", m, err)
		}
	}
	// the login POST is allowed only on /api/login
	req, _ := http.NewRequest(http.MethodPost, f.dbollo.URL+"/api/login?x=1", strings.NewReader("{}"))
	if _, err := d.client.Do(req); err == nil {
		t.Error("POST to another URL went through")
	}
}

type bearerTransport struct {
	tok  string
	next http.RoundTripper
}

func (b bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.tok)
	return b.next.RoundTrip(r)
}

func TestStreamableHTTP(t *testing.T) {
	f := setup(t)
	s, err := New(Options{Base: f.dbollo.URL})
	if err != nil {
		t.Fatal(err)
	}
	front := httptest.NewServer(s.HTTPHandler())
	defer front.Close()

	// no token, a wrong token
	init := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"curl","version":"1"}}}`
	for _, tok := range []string{"", "dbt_not-a-real-token"} {
		req, _ := http.NewRequest(http.MethodPost, front.URL+"/mcp", strings.NewReader(init))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized || !strings.HasPrefix(resp.Header.Get("WWW-Authenticate"), "Bearer") {
			t.Errorf("token %q: status %d", tok, resp.StatusCode)
		}
	}
	if resp, err := http.Get(front.URL + "/healthz"); err != nil || resp.StatusCode != 200 {
		t.Errorf("healthz: %v", err)
	}

	open := func(tok string) *mcp.ClientSession {
		tr := &mcp.StreamableClientTransport{Endpoint: front.URL + "/mcp",
			HTTPClient: &http.Client{Transport: bearerTransport{tok: tok, next: http.DefaultTransport}}}
		cs, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(context.Background(), tr, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { cs.Close() })
		return cs
	}
	// each caller sees what their own token allows
	all := open(f.readToken)
	if out := ok(t, all, "get_config", map[string]any{"app": "orders", "env": "PRO"}); !strings.Contains(out, `"60"`) {
		t.Errorf("PRO over HTTP: %s", out)
	}
	devOnly := open(f.devToken)
	if _, isErr := call(t, devOnly, "get_config", map[string]any{"app": "orders", "env": "PRO"}); !isErr {
		t.Error("DEV token read PRO over HTTP")
	}
	ok(t, devOnly, "get_config", map[string]any{"app": "orders", "env": "DEV"})
}

func TestRunChecksCredentials(t *testing.T) {
	f := setup(t)
	var errOut strings.Builder
	t.Setenv("DBOLLO_TOKEN", "")
	t.Setenv("DBOLLO_USER", "")
	if code := Run([]string{"--server", f.dbollo.URL}, "test", &errOut); code != 2 || !strings.Contains(errOut.String(), "没有凭证") {
		t.Errorf("no credentials: %d %s", code, errOut.String())
	}
	errOut.Reset()
	if code := Run([]string{"--server", "dbollo:8080"}, "test", &errOut); code != 2 {
		t.Errorf("bad address: %d %s", code, errOut.String())
	}
	errOut.Reset()
	t.Setenv("DBOLLO_TOKEN", "dbt_wrong")
	if code := Run([]string{"--server", f.dbollo.URL}, "test", &errOut); code != 1 || !strings.Contains(errOut.String(), "401") {
		t.Errorf("wrong token: %d %s", code, errOut.String())
	}
	errOut.Reset()
	if code := Run([]string{"--redact-keys", "(["}, "test", &errOut); code != 2 {
		t.Errorf("bad --redact-keys: %d", code)
	}
}

func TestExplainAndKeyHistoryTools(t *testing.T) {
	f := setup(t)
	cs := connect(t, tokenServer(t, f, f.readToken))
	base := map[string]any{"app": "orders", "env": "DEV"}
	with := func(kv ...any) map[string]any {
		m := map[string]any{}
		for k, v := range base {
			m[k] = v
		}
		for i := 0; i < len(kv); i += 2 {
			m[kv[i].(string)] = kv[i+1]
		}
		return m
	}
	out := ok(t, cs, "explain_value", with("key", "timeout"))
	for _, want := range []string{`"source": "namespace"`, `"value": "30"`, "草稿里改了这个值", "本命名空间 orders 的 v1"} {
		if !strings.Contains(out, want) {
			t.Fatalf("explain_value missing %q:\n%s", want, out)
		}
	}
	// secrets stay masked (the leak check in call covers the value)
	out = ok(t, cs, "explain_value", with("key", "payment.api-key"))
	if !strings.Contains(out, `"secret": true`) {
		t.Fatalf("secret explain:\n%s", out)
	}
	// document namespaces explain their whole body without a key
	out = ok(t, cs, "explain_value", with("namespace", "app.yaml"))
	if !strings.Contains(out, `"key": "content"`) {
		t.Fatalf("document explain:\n%s", out)
	}
	out = ok(t, cs, "get_key_history", with("key", "timeout"))
	if !strings.Contains(out, `"type": "added"`) || !strings.Contains(out, `"new": "30"`) {
		t.Fatalf("history:\n%s", out)
	}
	// the DEV-only token cannot explain PRO
	dev := connect(t, tokenServer(t, f, f.devToken))
	if _, isErr := call(t, dev, "explain_value", map[string]any{"app": "orders", "env": "PRO", "key": "timeout"}); !isErr {
		t.Fatal("DEV token explained PRO")
	}
	if _, isErr := call(t, cs, "get_key_history", map[string]any{"env": "DEV", "key": "x"}); !isErr {
		t.Fatal("missing app accepted")
	}
}

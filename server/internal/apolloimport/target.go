package apolloimport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"time"
)

// Dbollo talks to a running Dbollo through its management API, so imports
// go through the same permission checks, validation, audit log, push and
// webhooks as changes made in the console, on SQLite or a cluster alike.
type Dbollo struct {
	Base   string
	Client *http.Client
}

// APIError is a non-2xx answer from Dbollo.
type APIError struct {
	Status int
	Msg    string
	Issues []struct {
		Path    string `json:"path"`
		Message string `json:"message"`
	}
}

func (e *APIError) Error() string {
	s := e.Msg
	if s == "" {
		s = http.StatusText(e.Status)
	}
	for i, is := range e.Issues {
		if i == 5 {
			s += fmt.Sprintf("；等 %d 处", len(e.Issues))
			break
		}
		if is.Path != "" {
			s += fmt.Sprintf("；%s: %s", is.Path, is.Message)
		} else {
			s += "；" + is.Message
		}
	}
	return s
}

func isStatus(err error, code int) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.Status == code
}

// Login opens a session with a Dbollo user. Creating apps needs a user
// session (app tokens are bound to one app), and creating environments
// needs an administrator.
func Login(ctx context.Context, base, user, password string) (*Dbollo, error) {
	jar, _ := cookiejar.New(nil)
	d := &Dbollo{Base: strings.TrimRight(base, "/"), Client: &http.Client{Jar: jar, Timeout: 60 * time.Second}}
	var me struct {
		User  string `json:"user"`
		Admin bool   `json:"admin"`
	}
	if err := d.do(ctx, http.MethodPost, "/api/login", map[string]string{"username": user, "password": password}, &me); err != nil {
		if isStatus(err, 401) {
			return nil, fmt.Errorf("登录 Dbollo 失败：用户名或密码不正确")
		}
		return nil, fmt.Errorf("登录 Dbollo（%s）失败: %w", d.Base, err)
	}
	return d, nil
}

func (d *Dbollo) do(ctx context.Context, method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, d.Base+path, rd)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := d.Client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		ae := &APIError{Status: resp.StatusCode}
		var e struct {
			Error  string          `json:"error"`
			Issues json.RawMessage `json:"issues"`
		}
		if json.Unmarshal(data, &e) == nil {
			ae.Msg = e.Error
			_ = json.Unmarshal(e.Issues, &ae.Issues)
		}
		return ae
	}
	if out != nil && len(data) > 0 {
		return json.Unmarshal(data, out)
	}
	return nil
}

func p(parts ...string) string {
	var b strings.Builder
	for _, s := range parts {
		b.WriteByte('/')
		b.WriteString(url.PathEscape(s))
	}
	return b.String()
}

type dEnv struct {
	Name string `json:"name"`
}

type dApp struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	// ClientAuthMode is sent when creating an app; empty leaves it to the
	// server's default. ClientAuthEffective is what Dbollo reports back.
	ClientAuthMode      string `json:"clientAuthMode,omitempty"`
	ClientAuthEffective string `json:"clientAuthEffective,omitempty"`
}

type dNamespace struct {
	App         string `json:"app"`
	Name        string `json:"name"`
	Format      string `json:"format"`
	Description string `json:"description"`
	Public      bool   `json:"public"`
	LinkApp     string `json:"linkApp,omitempty"`
}

type dRelease struct {
	ID      int64 `json:"id"`
	Version int64 `json:"version"`
}

type dState struct {
	Namespace dNamespace        `json:"namespace"`
	Head      *dRelease         `json:"head"`
	Changes   []json.RawMessage `json:"changes"`
	Gray      json.RawMessage   `json:"gray"`
	Pending   json.RawMessage   `json:"pendingRequest"`
}

type itemInput struct {
	Key     string  `json:"key"`
	Value   *string `json:"value"`
	Comment string  `json:"comment"`
	Secret  bool    `json:"secret"`
}

type replaceResult struct {
	Added     []string `json:"added"`
	Changed   []string `json:"changed"`
	Removed   []string `json:"removed"`
	Comments  int      `json:"comments"`
	Unchanged int      `json:"unchanged"`
}

func (r *replaceResult) empty() bool {
	return len(r.Added) == 0 && len(r.Changed) == 0 && len(r.Removed) == 0
}

type publishResult struct {
	Release *dRelease `json:"release"`
	Request *struct {
		ID int64 `json:"id"`
	} `json:"request"`
}

func (d *Dbollo) envs(ctx context.Context) ([]dEnv, error) {
	var out []dEnv
	return out, d.do(ctx, "GET", "/api/envs", nil, &out)
}

func (d *Dbollo) createEnv(ctx context.Context, name string) error {
	return d.do(ctx, "POST", "/api/envs", map[string]any{"name": name, "description": "从 Apollo 导入", "protected": strings.EqualFold(name, "PRO") || strings.EqualFold(name, "PROD")}, nil)
}

func (d *Dbollo) app(ctx context.Context, id string) (*dApp, error) {
	var a dApp
	err := d.do(ctx, "GET", p("api", "apps", id), nil, &a)
	if isStatus(err, 404) {
		return nil, nil
	}
	if isStatus(err, 403) {
		return nil, fmt.Errorf("Dbollo 里已有应用 %s，但当前用户不是它的成员，没有权限导入", id)
	}
	return &a, err
}

func (d *Dbollo) createApp(ctx context.Context, a dApp) (*dApp, error) {
	var out dApp
	if err := d.do(ctx, "POST", "/api/apps", a, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (d *Dbollo) clusters(ctx context.Context, app, env string) ([]string, error) {
	var out []string
	return out, d.do(ctx, "GET", p("api", "apps", app, "envs", env, "clusters"), nil, &out)
}

func (d *Dbollo) createCluster(ctx context.Context, app, env, name string) error {
	return d.do(ctx, "POST", p("api", "apps", app, "envs", env, "clusters"), map[string]string{"name": name}, nil)
}

func (d *Dbollo) namespaces(ctx context.Context, app string) ([]dNamespace, error) {
	var out []dNamespace
	return out, d.do(ctx, "GET", p("api", "apps", app, "namespaces"), nil, &out)
}

func (d *Dbollo) createNamespace(ctx context.Context, n dNamespace) error {
	return d.do(ctx, "POST", p("api", "apps", n.App, "namespaces"), n, nil)
}

func (d *Dbollo) link(ctx context.Context, app, owner, name string) error {
	return d.do(ctx, "POST", p("api", "apps", app, "links"), map[string]string{"app": owner, "namespace": name}, nil)
}

func nsPath(app, env, cluster, ns string, rest ...string) string {
	return p(append([]string{"api", "apps", app, "envs", env, "clusters", cluster, "namespaces", ns}, rest...)...)
}

func (d *Dbollo) state(ctx context.Context, app, env, cluster, ns string) (*dState, error) {
	var st dState
	return &st, d.do(ctx, "GET", nsPath(app, env, cluster, ns), nil, &st)
}

func (d *Dbollo) replace(ctx context.Context, app, env, cluster, ns string, items []itemInput, dryRun bool) (*replaceResult, error) {
	var r replaceResult
	err := d.do(ctx, "PUT", nsPath(app, env, cluster, ns, "items"), map[string]any{"items": items, "dryRun": dryRun}, &r)
	if isStatus(err, 404) || isStatus(err, 405) {
		return nil, fmt.Errorf("这个 Dbollo 版本没有整体替换草稿的接口，请先把 Dbollo 升级到与导入工具相同的版本")
	}
	return &r, err
}

func (d *Dbollo) publish(ctx context.Context, app, env, cluster, ns, title, comment string) (*publishResult, error) {
	var r publishResult
	return &r, d.do(ctx, "POST", nsPath(app, env, cluster, ns, "publish"), map[string]string{"title": title, "comment": comment}, &r)
}

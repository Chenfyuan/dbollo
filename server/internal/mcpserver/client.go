package mcpserver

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
	"regexp"
	"strings"
	"time"
)

// Dbollo reads a running Dbollo through its management API (/api), so every
// answer goes through the server's own permission checks and secret masking,
// exactly as the console does for the same user or token.
//
// The client is read-only by construction: Get is its only request method,
// and the transport refuses any other HTTP method. The one exception is the
// POST to /api/login that opens a session when the server is reached with a
// user name and password instead of a token.
type Dbollo struct {
	base   string
	client *http.Client
	// drafts is a second client for the draft tools: its transport also
	// lets through the few writes an mcp:draft token may make. Nil unless
	// the server was started with draft tools.
	drafts *http.Client
	token  string // bearer token; empty when a session cookie is used
	// relogin opens a new session after the old one expired (user mode).
	relogin func(context.Context) error
}

// APIError is a non-2xx answer from Dbollo.
type APIError struct {
	Status int
	Msg    string
}

func (e *APIError) Error() string {
	msg := e.Msg
	if msg == "" {
		msg = http.StatusText(e.Status)
	}
	switch e.Status {
	case http.StatusUnauthorized:
		return "Dbollo 拒绝了这次请求（401）：令牌无效、没有 Open API 权限，或登录已过期。" + detail(msg)
	case http.StatusForbidden:
		return "没有权限（403）：当前令牌或用户无权在这个应用或环境做这件事。" + detail(msg)
	case http.StatusNotFound:
		return "没找到（404）：请检查应用、环境、集群、命名空间或编号是否正确。" + detail(msg)
	}
	return fmt.Sprintf("Dbollo 返回 %d：%s", e.Status, msg)
}

func detail(msg string) string {
	if msg == "" {
		return ""
	}
	return "服务器说明：" + msg
}

// errNotRead is returned when anything tries to send a request that is not a
// read. Nothing in this package should ever trigger it.
var errNotRead = errors.New("dbollo mcp 只读：拒绝发送非 GET 请求")

// readOnlyTransport lets only GET requests through, plus the login POST.
type readOnlyTransport struct {
	next  http.RoundTripper
	login string // full URL of /api/login, the one POST allowed
	// drafts also lets through draft edits and change request submission
	drafts bool
}

// draftWrite matches the writes the draft tools send: one item, discarding
// the draft and submitting it. The server enforces the same list for
// mcp:draft tokens; this is the client's own fence.
func draftWrite(method, path string) bool {
	const ns = `^/api/apps/[^/]+/envs/[^/]+/clusters/[^/]+/namespaces/[^/]+`
	switch method {
	case http.MethodPut, http.MethodDelete:
		return draftItemRe.MatchString(path)
	case http.MethodPost:
		return draftSubmitRe.MatchString(path)
	}
	return false
}

var (
	draftItemRe   = regexp.MustCompile(`^/api/apps/[^/]+/envs/[^/]+/clusters/[^/]+/namespaces/[^/]+/items/[^/]+$`)
	draftSubmitRe = regexp.MustCompile(`^/api/apps/[^/]+/envs/[^/]+/clusters/[^/]+/namespaces/[^/]+/(publish|discard)$`)
)

func (t *readOnlyTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return t.next.RoundTrip(r)
	}
	if r.Method == http.MethodPost && t.login != "" && r.URL.String() == t.login {
		return t.next.RoundTrip(r)
	}
	if t.drafts && draftWrite(r.Method, r.URL.EscapedPath()) {
		return t.next.RoundTrip(r)
	}
	if r.Body != nil {
		r.Body.Close()
	}
	return nil, errNotRead
}

func newHTTPClient(base string, jar http.CookieJar, timeout time.Duration) *http.Client {
	return newClient(base, jar, timeout, false)
}

func newClient(base string, jar http.CookieJar, timeout time.Duration, drafts bool) *http.Client {
	next := http.DefaultTransport
	return &http.Client{
		Jar:       jar,
		Timeout:   timeout,
		Transport: &readOnlyTransport{next: next, login: base + "/api/login", drafts: drafts},
		// never follow a redirect to another host with our credentials
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > 0 && req.URL.Host != via[0].URL.Host {
				return fmt.Errorf("Dbollo 重定向到了其他主机 %s，已停止", req.URL.Host)
			}
			if len(via) >= 5 {
				return errors.New("重定向次数过多")
			}
			return nil
		},
	}
}

// NormalizeBase checks and cleans the Dbollo address.
func NormalizeBase(base string) (string, error) {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("Dbollo 地址不对：%q，应该像 http://127.0.0.1:8080", base)
	}
	return base, nil
}

// WithToken reads Dbollo with an Open API token (openapi:read recommended).
func WithToken(base, token string, timeout time.Duration) *Dbollo {
	return &Dbollo{base: base, token: strings.TrimSpace(token), client: newHTTPClient(base, nil, timeout)}
}

// Login opens a session with a Dbollo user; the MCP server then sees what
// that user sees in the console.
func Login(ctx context.Context, base, user, password string, timeout time.Duration) (*Dbollo, error) {
	jar, _ := cookiejar.New(nil)
	d := &Dbollo{base: base, client: newHTTPClient(base, jar, timeout)}
	d.relogin = func(ctx context.Context) error {
		body, _ := json.Marshal(map[string]string{"username": user, "password": password})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/login", bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		if err := d.send(req, nil); err != nil {
			var ae *APIError
			if errors.As(err, &ae) && ae.Status == http.StatusUnauthorized {
				return fmt.Errorf("登录 Dbollo 失败：用户名或密码不正确")
			}
			return fmt.Errorf("登录 Dbollo（%s）失败: %w", base, err)
		}
		return nil
	}
	if err := d.relogin(ctx); err != nil {
		return nil, err
	}
	return d, nil
}

// Get reads path (with query) and decodes the JSON answer into out.
func (d *Dbollo) Get(ctx context.Context, path string, query url.Values, out any) error {
	u := d.base + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	if d.token != "" {
		req.Header.Set("Authorization", "Bearer "+d.token)
	}
	req.Header.Set("Accept", "application/json")
	err = d.send(req, out)
	var ae *APIError
	if d.relogin != nil && errors.As(err, &ae) && ae.Status == http.StatusUnauthorized {
		// the session expired or was ended (password change): sign in again once
		if lerr := d.relogin(ctx); lerr != nil {
			return lerr
		}
		req, err = http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return err
		}
		req.Header.Set("Accept", "application/json")
		return d.send(req, out)
	}
	return err
}

func (d *Dbollo) send(req *http.Request, out any) error {
	resp, err := d.client.Do(req)
	if err != nil {
		if errors.Is(err, errNotRead) {
			return errNotRead
		}
		return fmt.Errorf("连不上 Dbollo（%s）: %w", d.base, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		ae := &APIError{Status: resp.StatusCode}
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(data, &e) == nil {
			ae.Msg = e.Error
		}
		return ae
	}
	if out != nil && len(data) > 0 {
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.UseNumber()
		return dec.Decode(out)
	}
	return nil
}

// enableDrafts gives d a second client for the draft tools.
func (d *Dbollo) enableDrafts(timeout time.Duration) {
	var jar http.CookieJar
	if d.client != nil {
		jar = d.client.Jar
	}
	d.drafts = newClient(d.base, jar, timeout, true)
}

// Write sends one draft write (PUT, DELETE or POST with a JSON body). Only
// a Dbollo built with draft tools can send it, and only to the draft paths.
func (d *Dbollo) Write(ctx context.Context, method, path string, body any, out any) error {
	if d.drafts == nil {
		return errNotRead
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, d.base+path, rd)
	if err != nil {
		return err
	}
	if d.token != "" {
		req.Header.Set("Authorization", "Bearer "+d.token)
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	c := *d
	c.client = d.drafts
	return c.send(req, out)
}

// seg escapes one path segment.
func seg(s string) string { return url.PathEscape(s) }

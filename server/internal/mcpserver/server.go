// Package mcpserver is a read-only Model Context Protocol server for Dbollo.
//
// It lets AI assistants (Claude Desktop, Claude Code, Cursor and other MCP
// clients) look up apps, environments, namespaces, configuration, releases
// and change history. It never writes: there is no tool that edits, publishes,
// rolls back or approves anything, and its HTTP client refuses every method
// but GET.
//
// It reads Dbollo through the management API with the caller's own
// credentials, so the server's permission checks and secret masking apply
// unchanged:
//
//   - stdio: one identity for the whole process, an Open API token
//     (DBOLLO_TOKEN, openapi:read recommended) or a Dbollo user
//     (DBOLLO_USER + DBOLLO_PASSWORD).
//   - Streamable HTTP: no stored credentials. Every request must carry
//     "Authorization: Bearer <Dbollo Open API token>", which is checked
//     against Dbollo and used for that request only.
package mcpserver

import (
	"context"
	"crypto/sha256"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const instructions = `Dbollo (大菠萝配置中心) is a configuration center. This server is read-only: it can look things up but cannot change, publish, roll back or approve anything; tell the user to use the Dbollo console for that.
Configuration is addressed by app (AppId) + env (e.g. DEV, PRO) + cluster (usually "default") + namespace (usually "application").
Start with list_apps or search_configs when you do not know where something lives. get_config shows what clients get now; list_releases, diff_releases and list_change_history explain how it got there.
Values shown as •••••• are hidden on purpose (secrets, or keys that look like passwords or tokens); never guess or ask for them.`

const draftInstructions = `Dbollo (大菠萝配置中心) is a configuration center. This server can look things up and, with draft tools, edit unpublished drafts and submit them as change requests. It cannot publish, approve, roll back or change gray releases, tags or settings: a person reviews and approves every change request in the Dbollo console, and only then does it reach clients.
Configuration is addressed by app (AppId) + env (e.g. DEV, PRO) + cluster (usually "default") + namespace (usually "application").
Before editing, read the current state with get_config (draft=true) and explain_value. After editing, check get_config's issues, then call submit_change_request with a clear title and a description of why. Tell the user the request id so they can review it.
Values shown as •••••• are hidden on purpose (secrets, or keys that look like passwords or tokens); never guess or ask for them. You cannot read secret values; you may set a new one only if the user gives it to you.`

// Options configures a Server.
type Options struct {
	// Base is the Dbollo address, e.g. http://127.0.0.1:8080.
	Base string
	// Fixed is the identity used for every call (stdio). Nil means each
	// HTTP request brings its own bearer token.
	Fixed *Dbollo
	// Redact hides sensitive values; nil uses the default key names.
	Redact *Redactor
	// Version is reported to MCP clients.
	Version string
	// Timeout bounds each request to Dbollo (default 30s).
	Timeout time.Duration
	// Drafts adds the tools that edit drafts and submit change requests.
	// Use it with an mcp:draft token: Dbollo then refuses anything else
	// that token might try, and never publishes without a person's approval.
	Drafts bool
}

// Server is the Dbollo MCP server.
type Server struct {
	base    string
	fixed   *Dbollo
	shared  *Dbollo // client used with per-request bearer tokens
	redact  *Redactor
	version string
	drafts  bool
	timeout time.Duration

	mu    sync.Mutex
	valid map[[32]byte]time.Time // bearer tokens recently confirmed by Dbollo
}

// New builds a server.
func New(o Options) (*Server, error) {
	base, err := NormalizeBase(o.Base)
	if err != nil {
		return nil, err
	}
	if o.Timeout <= 0 {
		o.Timeout = 30 * time.Second
	}
	if o.Redact == nil {
		o.Redact, _ = NewRedactor("")
	}
	if o.Version == "" {
		o.Version = "dev"
	}
	shared := WithToken(base, "", o.Timeout)
	if o.Drafts {
		shared.enableDrafts(o.Timeout)
		if o.Fixed != nil {
			o.Fixed.enableDrafts(o.Timeout)
		}
	}
	return &Server{base: base, fixed: o.Fixed, shared: shared, redact: o.Redact,
		version: o.Version, valid: map[[32]byte]time.Time{}, drafts: o.Drafts, timeout: o.Timeout}, nil
}

// MCP returns a new MCP server with every tool registered.
func (s *Server) MCP() *mcp.Server {
	title, ins := "Dbollo 大菠萝配置中心 (read-only)", instructions
	if s.drafts {
		title, ins = "Dbollo 大菠萝配置中心 (drafts)", draftInstructions
	}
	srv := mcp.NewServer(&mcp.Implementation{Name: "dbollo", Title: title, Version: s.version},
		&mcp.ServerOptions{Instructions: ins})
	s.addTools(srv)
	if s.drafts {
		s.addDraftTools(srv)
	}
	return srv
}

// RunStdio serves one client over stdin/stdout until it disconnects.
func (s *Server) RunStdio(ctx context.Context) error {
	if s.fixed == nil {
		return errors.New("stdio 模式需要 DBOLLO_TOKEN，或 DBOLLO_USER 加 DBOLLO_PASSWORD")
	}
	return s.MCP().Run(ctx, &mcp.StdioTransport{})
}

// client picks the Dbollo identity for one tool call.
func (s *Server) client(req *mcp.CallToolRequest) (*Dbollo, error) {
	if s.fixed != nil {
		return s.fixed, nil
	}
	if req != nil && req.Extra != nil {
		if tok := bearer(req.Extra.Header.Get("Authorization")); tok != "" {
			return s.shared.withBearer(tok), nil
		}
	}
	return nil, errors.New("请求没有带 Authorization: Bearer <Dbollo Open API 令牌>")
}

func (d *Dbollo) withBearer(tok string) *Dbollo {
	c := *d
	c.token = tok
	return &c
}

func bearer(h string) string {
	f := strings.Fields(h)
	if len(f) == 2 && strings.EqualFold(f[0], "Bearer") {
		return f[1]
	}
	return ""
}

// HTTPHandler serves MCP over Streamable HTTP at /mcp (and /healthz). Every
// request must carry a Dbollo Open API token as a bearer token; the token is
// confirmed with Dbollo before the request reaches MCP and is then used for
// that request's tool calls, so each caller sees exactly what their token may
// see. Sessions are stateless, so replicas can sit behind a load balancer.
func (s *Server) HTTPHandler() http.Handler {
	srv := s.MCP()
	mcpHandler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv },
		&mcp.StreamableHTTPOptions{Stateless: true})
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"up"}`))
	})
	mux.Handle("/mcp", http.NewCrossOriginProtection().Handler(s.requireToken(mcpHandler)))
	return mux
}

const tokenCheckTTL = 30 * time.Second

func (s *Server) requireToken(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok := bearer(r.Header.Get("Authorization"))
		if tok == "" {
			unauthorized(w, "需要 Authorization: Bearer <Dbollo Open API 令牌>")
			return
		}
		key := sha256.Sum256([]byte(tok))
		s.mu.Lock()
		at, ok := s.valid[key]
		s.mu.Unlock()
		if !ok || time.Since(at) > tokenCheckTTL {
			err := s.shared.withBearer(tok).Get(r.Context(), "/api/me", nil, nil)
			var ae *APIError
			switch {
			case errors.As(err, &ae) && (ae.Status == http.StatusUnauthorized || ae.Status == http.StatusForbidden):
				unauthorized(w, "Dbollo 不认这个令牌，或它没有 Open API 权限")
				return
			case err != nil:
				http.Error(w, "暂时连不上 Dbollo", http.StatusBadGateway)
				return
			}
			s.mu.Lock()
			if len(s.valid) > 10000 { // keep the cache small
				clear(s.valid)
			}
			s.valid[key] = time.Now()
			s.mu.Unlock()
		}
		next.ServeHTTP(w, r)
	})
}

func unauthorized(w http.ResponseWriter, msg string) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="dbollo"`)
	http.Error(w, msg, http.StatusUnauthorized)
}

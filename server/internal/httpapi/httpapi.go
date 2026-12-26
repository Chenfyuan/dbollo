// Package httpapi exposes the console/open API (/api), the client API (/v1),
// metrics and the embedded web console.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Chenfyuan/dbollo/server/internal/core"
	"github.com/Chenfyuan/dbollo/server/internal/formats"
	"github.com/Chenfyuan/dbollo/server/internal/sso"
)

const sessionCookie = "dbollo_session"

// Server wires the HTTP routes.
type Server struct {
	S           *core.Service
	UI          fs.FS
	SSO         *sso.Manager
	LongPollMax time.Duration
	Heartbeat   time.Duration
	requests    atomic.Int64
	mux         *http.ServeMux
	front       http.Handler // mux behind the cross-site request checks

	draining     atomic.Bool
	streamsDone  chan struct{}
	closeStreams sync.Once

	logins loginLimiter

	// Proxies decides which X-Forwarded-For / X-Real-IP headers to believe
	// (default: only from this host). Set it before serving.
	Proxies *TrustedProxies
}

// Drain starts a graceful shutdown: /readyz and /healthz answer 503 so load balancers
// and Kubernetes stop sending traffic, and new watch or long-poll requests
// are refused so clients reconnect to another replica. Other requests and
// open change streams are still served.
func (h *Server) Drain() { h.draining.Store(true) }

// CloseStreams ends every open watch stream and long poll, so that clients
// move to another replica and http.Server.Shutdown does not wait for them.
func (h *Server) CloseStreams() {
	h.Drain()
	h.closeStreams.Do(func() { close(h.streamsDone) })
}

// New builds the handler tree.
func New(s *core.Service, ui fs.FS) *Server {
	return NewWithSSO(s, ui, nil)
}

// NewWithSSO is New with single sign-on providers (nil: password login only).
func NewWithSSO(s *core.Service, ui fs.FS, m *sso.Manager) *Server {
	if m == nil {
		m = sso.NewManager(nil, s.Cipher)
	}
	srv := &Server{S: s, UI: ui, SSO: m, LongPollMax: 60 * time.Second, Heartbeat: 20 * time.Second, mux: http.NewServeMux(),
		streamsDone: make(chan struct{}), Proxies: mustTrustedProxies(DefaultTrustedProxies)}
	srv.routes()
	if err := srv.SetTrustedOrigins(nil); err != nil {
		panic(err) // publicUrl was validated when the SSO config loaded
	}
	return srv
}

// SetTrustedOrigins sets the origins, besides the request's own Host and the
// SSO publicUrl, whose browser requests may change state (cross-site request
// protection, see csrf.go). Call it before serving.
func (h *Server) SetTrustedOrigins(origins []string) error {
	all := append([]string(nil), origins...)
	if o := originOf(h.SSO.PublicURL()); o != "" {
		all = append(all, o)
	}
	front, err := csrfProtect(h.mux, all)
	if err != nil {
		return err
	}
	h.front = front
	return nil
}

func (h *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.requests.Add(1)
	defer func() {
		if v := recover(); v != nil {
			log.Printf("panic %s %s: %v", r.Method, r.URL.Path, v)
			writeErr(w, fmt.Errorf("internal error"))
		}
	}()
	securityHeaders(w)
	h.front.ServeHTTP(w, r)
}

type ctxKey struct{}

func principal(r *http.Request) *core.Principal {
	p, _ := r.Context().Value(ctxKey{}).(*core.Principal)
	return p
}

// auth resolves a session cookie or a bearer open API token.
func (h *Server) auth(next func(http.ResponseWriter, *http.Request)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var p *core.Principal
		if a := r.Header.Get("Authorization"); strings.HasPrefix(a, "Bearer ") {
			tp, err := h.S.TokenPrincipal(strings.TrimPrefix(a, "Bearer "))
			if err != nil {
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "token 无效或没有 Open API 权限"})
				return
			}
			p = tp
		} else if c, err := r.Cookie(sessionCookie); err == nil {
			p, _ = h.S.SessionUser(c.Value)
		}
		if p == nil {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "请先登录"})
			return
		}
		if p.Agent && !core.AgentWriteAllowed(r.Method, r.URL.EscapedPath()) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "Agent 令牌（mcp:draft）只能读配置、改草稿和提交发布申请；发布、审批、回滚、灰度、标签和各种设置要由人在控制台操作", "code": "agent_not_allowed"})
			return
		}
		if p.MustChangePassword && !allowedBeforePasswordChange(r) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "请先修改密码", "code": "password_change_required"})
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, p)))
	}
}

func (h *Server) routes() {
	m := h.mux
	a := h.auth
	// Probes. /livez only says the process answers HTTP, so a database outage
	// never makes Kubernetes restart replicas. /readyz (and /healthz, kept for
	// existing load balancers) is ready unless the replica is draining: with
	// the database down a replica still serves the configuration it has in
	// memory, so it stays in the Service. The database state is reported in
	// the body and in dbollo_db_up, never the driver's error text.
	m.HandleFunc("GET /livez", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]string{"status": "alive", "node": h.S.NodeID()})
	})
	m.HandleFunc("GET /readyz", h.ready)
	m.HandleFunc("GET /healthz", h.ready)
	m.HandleFunc("GET /metrics", h.metrics)

	// session
	m.HandleFunc("POST /api/login", h.login)
	m.HandleFunc("POST /api/logout", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode})
		// signed in through single sign-on: the console also sends the
		// browser to the identity system to end its session there
		out := map[string]any{"ok": true}
		if u := h.SSO.Logout(w, r); u != "" {
			out["redirect"] = u
		}
		writeJSON(w, 200, out)
	})
	h.authRoutes()
	m.HandleFunc("GET /api/me", a(func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, principal(r)) }))
	m.HandleFunc("POST /api/me/password", a(func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Old, New string }
		if !decode(w, r, &in) {
			return
		}
		p := principal(r)
		if err := h.S.ChangePassword(p, in.Old, in.New); err != nil {
			writeErr(w, err)
			return
		}
		// every session of this user just ended; keep this browser signed in
		if r.Header.Get("Authorization") == "" {
			if !h.setSession(w, r, p.User) {
				return
			}
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
	}))
	m.HandleFunc("GET /api/cluster", a(func(w http.ResponseWriter, r *http.Request) {
		ci, err := h.S.Cluster(principal(r))
		respond(w, ci, err)
	}))
	// encryption keys (administrators): status, and starting a rotation
	m.HandleFunc("GET /api/admin/keys", a(func(w http.ResponseWriter, r *http.Request) {
		st, err := h.S.KeyStatus(principal(r), r.URL.Query().Get("count") == "1")
		respond(w, st, err)
	}))
	m.HandleFunc("POST /api/admin/keys/rotate", a(func(w http.ResponseWriter, r *http.Request) {
		st, err := h.S.RotateKey(principal(r))
		respond(w, st, err)
	}))
	m.HandleFunc("GET /api/overview", a(func(w http.ResponseWriter, r *http.Request) {
		o, err := h.S.Overview(principal(r))
		respond(w, o, err)
	}))

	// users & envs
	m.HandleFunc("GET /api/users", a(func(w http.ResponseWriter, r *http.Request) {
		u, err := h.S.Users(principal(r))
		respond(w, u, err)
	}))
	m.HandleFunc("POST /api/users", a(func(w http.ResponseWriter, r *http.Request) {
		var in core.NewUserInput
		if !decode(w, r, &in) {
			return
		}
		pw, err := h.S.CreateUserWith(principal(r), in)
		respond(w, passwordResult(pw), err)
	}))
	m.HandleFunc("POST /api/users/{user}/disable", a(func(w http.ResponseWriter, r *http.Request) {
		respond(w, map[string]bool{"ok": true}, h.S.SetUserDisabled(principal(r), r.PathValue("user"), true))
	}))
	m.HandleFunc("POST /api/users/{user}/enable", a(func(w http.ResponseWriter, r *http.Request) {
		respond(w, map[string]bool{"ok": true}, h.S.SetUserDisabled(principal(r), r.PathValue("user"), false))
	}))
	m.HandleFunc("POST /api/users/{user}/unlock", a(func(w http.ResponseWriter, r *http.Request) {
		respond(w, map[string]bool{"ok": true}, h.S.UnlockUser(principal(r), r.PathValue("user")))
	}))
	m.HandleFunc("POST /api/users/{user}/reset-password", a(func(w http.ResponseWriter, r *http.Request) {
		var in core.ResetPasswordInput
		if !decode(w, r, &in) {
			return
		}
		pw, err := h.S.ResetPassword(principal(r), r.PathValue("user"), in)
		respond(w, passwordResult(pw), err)
	}))
	m.HandleFunc("DELETE /api/users/{user}", a(func(w http.ResponseWriter, r *http.Request) {
		respond(w, map[string]bool{"ok": true}, h.S.DeleteUser(principal(r), r.PathValue("user")))
	}))
	m.HandleFunc("GET /api/envs", a(func(w http.ResponseWriter, r *http.Request) {
		e, err := h.S.Envs()
		respond(w, e, err)
	}))
	m.HandleFunc("POST /api/envs", a(func(w http.ResponseWriter, r *http.Request) {
		var in core.Env
		if !decode(w, r, &in) {
			return
		}
		respond(w, map[string]bool{"ok": true}, h.S.CreateEnv(principal(r), in))
	}))
	m.HandleFunc("PUT /api/envs/{env}", a(func(w http.ResponseWriter, r *http.Request) {
		var in core.Env
		if !decode(w, r, &in) {
			return
		}
		in.Name = r.PathValue("env")
		respond(w, map[string]bool{"ok": true}, h.S.UpdateEnv(principal(r), in))
	}))

	// apps
	m.HandleFunc("GET /api/apps", a(func(w http.ResponseWriter, r *http.Request) {
		x, err := h.S.Apps(principal(r))
		respond(w, x, err)
	}))
	m.HandleFunc("POST /api/apps", a(func(w http.ResponseWriter, r *http.Request) {
		var in core.App
		if !decode(w, r, &in) {
			return
		}
		x, err := h.S.CreateApp(principal(r), in)
		respond(w, x, err)
	}))
	m.HandleFunc("GET /api/apps/{app}", a(func(w http.ResponseWriter, r *http.Request) {
		x, err := h.S.GetApp(principal(r), r.PathValue("app"))
		respond(w, x, err)
	}))
	m.HandleFunc("PUT /api/apps/{app}", a(func(w http.ResponseWriter, r *http.Request) {
		var in core.App
		if !decode(w, r, &in) {
			return
		}
		in.ID = r.PathValue("app")
		respond(w, map[string]bool{"ok": true}, h.S.UpdateApp(principal(r), in))
	}))
	m.HandleFunc("DELETE /api/apps/{app}", a(func(w http.ResponseWriter, r *http.Request) {
		respond(w, map[string]bool{"ok": true}, h.S.DeleteApp(principal(r), r.PathValue("app")))
	}))
	m.HandleFunc("GET /api/apps/{app}/members", a(func(w http.ResponseWriter, r *http.Request) {
		x, err := h.S.Members(principal(r), r.PathValue("app"))
		respond(w, x, err)
	}))
	m.HandleFunc("PUT /api/apps/{app}/members/{user}", a(func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Role string }
		if !decode(w, r, &in) {
			return
		}
		respond(w, map[string]bool{"ok": true}, h.S.SetMember(principal(r), r.PathValue("app"), r.PathValue("user"), in.Role))
	}))
	m.HandleFunc("DELETE /api/apps/{app}/members/{user}", a(func(w http.ResponseWriter, r *http.Request) {
		respond(w, map[string]bool{"ok": true}, h.S.SetMember(principal(r), r.PathValue("app"), r.PathValue("user"), ""))
	}))
	m.HandleFunc("PUT /api/apps/{app}/members/{user}/envs/{env}", a(func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Role string }
		if !decode(w, r, &in) {
			return
		}
		respond(w, map[string]bool{"ok": true}, h.S.SetEnvMember(principal(r), r.PathValue("app"), r.PathValue("env"), r.PathValue("user"), in.Role))
	}))
	m.HandleFunc("DELETE /api/apps/{app}/members/{user}/envs/{env}", a(func(w http.ResponseWriter, r *http.Request) {
		respond(w, map[string]bool{"ok": true}, h.S.SetEnvMember(principal(r), r.PathValue("app"), r.PathValue("env"), r.PathValue("user"), ""))
	}))
	m.HandleFunc("GET /api/apps/{app}/envs/{env}/clusters", a(func(w http.ResponseWriter, r *http.Request) {
		x, err := h.S.Clusters(principal(r), r.PathValue("app"), r.PathValue("env"))
		respond(w, x, err)
	}))
	m.HandleFunc("POST /api/apps/{app}/envs/{env}/clusters", a(func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Name string }
		if !decode(w, r, &in) {
			return
		}
		respond(w, map[string]bool{"ok": true}, h.S.CreateCluster(principal(r), r.PathValue("app"), r.PathValue("env"), in.Name))
	}))
	m.HandleFunc("GET /api/apps/{app}/namespaces", a(func(w http.ResponseWriter, r *http.Request) {
		x, err := h.S.Namespaces(principal(r), r.PathValue("app"))
		respond(w, x, err)
	}))
	m.HandleFunc("POST /api/apps/{app}/namespaces", a(func(w http.ResponseWriter, r *http.Request) {
		var in core.Namespace
		if !decode(w, r, &in) {
			return
		}
		in.App = r.PathValue("app")
		respond(w, map[string]bool{"ok": true}, h.S.CreateNamespace(principal(r), in))
	}))
	m.HandleFunc("PUT /api/apps/{app}/namespaces/{ns}", a(func(w http.ResponseWriter, r *http.Request) {
		var in core.Namespace
		if !decode(w, r, &in) {
			return
		}
		in.App, in.Name = r.PathValue("app"), r.PathValue("ns")
		respond(w, map[string]bool{"ok": true}, h.S.UpdateNamespace(principal(r), in))
	}))
	m.HandleFunc("DELETE /api/apps/{app}/namespaces/{ns}", a(func(w http.ResponseWriter, r *http.Request) {
		respond(w, map[string]bool{"ok": true}, h.S.DeleteNamespace(principal(r), r.PathValue("app"), r.PathValue("ns")))
	}))
	m.HandleFunc("GET /api/secrets/expiring", a(func(w http.ResponseWriter, r *http.Request) {
		x, err := h.S.ExpiringSecrets(principal(r))
		respond(w, x, err)
	}))
	m.HandleFunc("POST /api/schema/check", a(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Format, Schema, Content string
		}
		if !decode(w, r, &in) {
			return
		}
		items := map[string]string{formats.ContentKey: in.Content}
		if !formats.IsDocument(in.Format) {
			var iss []formats.Issue
			items, iss = formats.ParseProperties(in.Content)
			if len(iss) > 0 {
				writeJSON(w, 200, map[string]any{"issues": iss})
				return
			}
		}
		writeJSON(w, 200, map[string]any{"issues": nonNil(formats.Validate(in.Format, items, in.Schema))})
	}))

	// one namespace in one env/cluster
	base := "/api/apps/{app}/envs/{env}/clusters/{cluster}/namespaces/{ns}"
	m.HandleFunc("GET "+base, a(func(w http.ResponseWriter, r *http.Request) {
		x, err := h.S.NamespaceState(principal(r), scope(r))
		respond(w, x, err)
	}))
	m.HandleFunc("PUT "+base+"/items/{key}", a(func(w http.ResponseWriter, r *http.Request) {
		var in core.ItemInput
		if !decode(w, r, &in) {
			return
		}
		in.Key = r.PathValue("key")
		respond(w, map[string]bool{"ok": true}, h.S.SetItem(principal(r), scope(r), in))
	}))
	m.HandleFunc("DELETE "+base+"/items/{key}", a(func(w http.ResponseWriter, r *http.Request) {
		respond(w, map[string]bool{"ok": true}, h.S.DeleteItem(principal(r), scope(r), r.PathValue("key")))
	}))
	m.HandleFunc("POST "+base+"/items/{key}/reveal", a(func(w http.ResponseWriter, r *http.Request) {
		v, err := h.S.RevealItem(principal(r), scope(r), r.PathValue("key"))
		respond(w, map[string]string{"value": v}, err)
	}))
	m.HandleFunc("PUT "+base+"/text", a(func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Text string }
		if !decode(w, r, &in) {
			return
		}
		respond(w, map[string]bool{"ok": true}, h.S.ReplaceText(principal(r), scope(r), in.Text))
	}))
	m.HandleFunc("PUT "+base+"/items", a(func(w http.ResponseWriter, r *http.Request) {
		var in core.ReplaceItemsInput
		if !decode(w, r, &in) {
			return
		}
		x, err := h.S.ReplaceItems(principal(r), scope(r), in)
		respond(w, x, err)
	}))
	m.HandleFunc("POST "+base+"/discard", a(func(w http.ResponseWriter, r *http.Request) {
		respond(w, map[string]bool{"ok": true}, h.S.DiscardDraft(principal(r), scope(r)))
	}))
	m.HandleFunc("POST "+base+"/publish", a(func(w http.ResponseWriter, r *http.Request) {
		var in core.PublishInput
		if !decode(w, r, &in) {
			return
		}
		x, err := h.S.Publish(principal(r), scope(r), in)
		respond(w, x, err)
	}))
	m.HandleFunc("GET "+base+"/releases", a(func(w http.ResponseWriter, r *http.Request) {
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		x, err := h.S.Releases(principal(r), scope(r), limit)
		respond(w, x, err)
	}))
	m.HandleFunc("GET "+base+"/releases/{id}", a(func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		x, err := h.S.GetRelease(principal(r), scope(r), id)
		respond(w, x, err)
	}))
	m.HandleFunc("GET "+base+"/diff", a(func(w http.ResponseWriter, r *http.Request) {
		from, to := parseRef(r.URL.Query().Get("from")), parseRef(r.URL.Query().Get("to"))
		x, err := h.S.DiffReleases(principal(r), scope(r), from, to)
		respond(w, x, err)
	}))
	m.HandleFunc("POST "+base+"/rollback", a(func(w http.ResponseWriter, r *http.Request) {
		var in core.RollbackInput
		if !decode(w, r, &in) {
			return
		}
		x, err := h.S.Rollback(principal(r), scope(r), in)
		respond(w, x, err)
	}))
	m.HandleFunc("GET "+base+"/items/{key}/history", a(func(w http.ResponseWriter, r *http.Request) {
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		x, err := h.S.KeyHistory(principal(r), scope(r), r.PathValue("key"), limit)
		respond(w, x, err)
	}))
	m.HandleFunc("GET "+base+"/items/{key}/explain", a(func(w http.ResponseWriter, r *http.Request) {
		x, err := h.S.ExplainValue(principal(r), scope(r), r.PathValue("key"))
		respond(w, x, err)
	}))
	m.HandleFunc("PUT "+base+"/items/{key}/expiry", a(func(w http.ResponseWriter, r *http.Request) {
		var in core.ExpiryInput
		if !decode(w, r, &in) {
			return
		}
		x, err := h.S.SetExpiry(principal(r), scope(r), r.PathValue("key"), in)
		respond(w, x, err)
	}))
	m.HandleFunc("GET "+base+"/tags", a(func(w http.ResponseWriter, r *http.Request) {
		x, err := h.S.Tags(principal(r), scope(r))
		respond(w, x, err)
	}))
	m.HandleFunc("PUT "+base+"/tags/{tag}", a(func(w http.ResponseWriter, r *http.Request) {
		var in core.TagInput
		if !decode(w, r, &in) {
			return
		}
		x, err := h.S.SetTag(principal(r), scope(r), r.PathValue("tag"), in)
		respond(w, x, err)
	}))
	m.HandleFunc("DELETE "+base+"/tags/{tag}", a(func(w http.ResponseWriter, r *http.Request) {
		respond(w, map[string]bool{"ok": true}, h.S.DeleteTag(principal(r), scope(r), r.PathValue("tag")))
	}))
	m.HandleFunc("PUT "+base+"/gray", a(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			core.GrayRules
			core.Override
		}
		if !decode(w, r, &in) {
			return
		}
		respond(w, map[string]bool{"ok": true}, h.S.UpdateGrayRules(principal(r), scope(r), in.GrayRules, in.Override))
	}))
	m.HandleFunc("POST "+base+"/gray/promote", a(func(w http.ResponseWriter, r *http.Request) {
		var in core.Override
		if !decode(w, r, &in) {
			return
		}
		x, err := h.S.PromoteGray(principal(r), scope(r), in)
		respond(w, x, err)
	}))
	m.HandleFunc("POST "+base+"/gray/abort", a(func(w http.ResponseWriter, r *http.Request) {
		respond(w, map[string]bool{"ok": true}, h.S.AbortGray(principal(r), scope(r)))
	}))
	// metric gate and automatic rollout
	m.HandleFunc("GET "+base+"/rollout", a(func(w http.ResponseWriter, r *http.Request) {
		x, err := h.S.GetRolloutState(principal(r), scope(r))
		respond(w, x, err)
	}))
	m.HandleFunc("PUT "+base+"/metric-gate", a(func(w http.ResponseWriter, r *http.Request) {
		var in core.MetricGate
		if !decode(w, r, &in) {
			return
		}
		x, err := h.S.SetMetricGate(principal(r), scope(r), in)
		respond(w, x, err)
	}))
	m.HandleFunc("POST "+base+"/metric-gate/test", a(func(w http.ResponseWriter, r *http.Request) {
		var in core.MetricGate
		if !decode(w, r, &in) {
			return
		}
		x, err := h.S.TestMetricGate(principal(r), scope(r), in)
		respond(w, x, err)
	}))
	m.HandleFunc("POST "+base+"/rollout", a(func(w http.ResponseWriter, r *http.Request) {
		var in core.RolloutInput
		if !decode(w, r, &in) {
			return
		}
		x, err := h.S.StartRollout(principal(r), scope(r), in)
		respond(w, x, err)
	}))
	m.HandleFunc("POST "+base+"/rollout/{action}", a(func(w http.ResponseWriter, r *http.Request) {
		var x *core.Rollout
		var err error
		switch r.PathValue("action") {
		case "pause":
			x, err = h.S.PauseRollout(principal(r), scope(r))
		case "resume":
			x, err = h.S.ResumeRollout(principal(r), scope(r))
		case "stop":
			x, err = h.S.StopRollout(principal(r), scope(r))
		default:
			err = core.ErrNotFound
		}
		respond(w, x, err)
	}))
	// Alertmanager webhook receiver: an "alerts" token of the app, as a
	// bearer token (http_config.authorization in Alertmanager).
	m.HandleFunc("POST /api/alerts", func(w http.ResponseWriter, r *http.Request) {
		tok := ""
		if a := r.Header.Get("Authorization"); strings.HasPrefix(a, "Bearer ") {
			tok = strings.TrimPrefix(a, "Bearer ")
		}
		p, err := h.S.AlertTokenPrincipal(tok)
		if err != nil {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "需要应用的 alerts 令牌"})
			return
		}
		var in struct {
			Alerts []core.Alert `json:"alerts"`
		}
		if !decode(w, r, &in) {
			return
		}
		x, err := h.S.ReceiveAlerts(p, in.Alerts)
		respond(w, x, err)
	})
	m.HandleFunc("GET "+base+"/gate", a(func(w http.ResponseWriter, r *http.Request) {
		x, err := h.S.ReleaseGate(principal(r), scope(r))
		respond(w, x, err)
	}))
	m.HandleFunc("GET "+base+"/instances", a(func(w http.ResponseWriter, r *http.Request) {
		x, err := h.S.Instances(principal(r), scope(r))
		respond(w, x, err)
	}))

	// public namespaces
	m.HandleFunc("GET /api/public-namespaces", a(func(w http.ResponseWriter, r *http.Request) {
		x, err := h.S.PublicNamespaces(principal(r))
		respond(w, x, err)
	}))
	m.HandleFunc("POST /api/apps/{app}/links", a(func(w http.ResponseWriter, r *http.Request) {
		var in core.LinkInput
		if !decode(w, r, &in) {
			return
		}
		x, err := h.S.LinkNamespace(principal(r), r.PathValue("app"), in)
		respond(w, x, err)
	}))

	// release controls
	m.HandleFunc("GET /api/apps/{app}/envs/{env}/release-policy", a(func(w http.ResponseWriter, r *http.Request) {
		x, err := h.S.ReleasePolicy(principal(r), r.PathValue("app"), r.PathValue("env"))
		respond(w, x, err)
	}))
	m.HandleFunc("PUT /api/apps/{app}/envs/{env}/release-policy", a(func(w http.ResponseWriter, r *http.Request) {
		var in core.ReleasePolicy
		if !decode(w, r, &in) {
			return
		}
		x, err := h.S.SetReleasePolicy(principal(r), r.PathValue("app"), r.PathValue("env"), in)
		respond(w, x, err)
	}))
	m.HandleFunc("GET /api/freezes", a(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		x, err := h.S.Freezes(principal(r), q.Get("app"), q.Get("current") == "1" || q.Get("current") == "true")
		respond(w, x, err)
	}))
	m.HandleFunc("POST /api/freezes", a(func(w http.ResponseWriter, r *http.Request) {
		var in core.Freeze
		if !decode(w, r, &in) {
			return
		}
		x, err := h.S.CreateFreeze(principal(r), in)
		respond(w, x, err)
	}))
	m.HandleFunc("DELETE /api/freezes/{id}", a(func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		respond(w, map[string]bool{"ok": true}, h.S.CancelFreeze(principal(r), id))
	}))
	m.HandleFunc("GET /api/schedules", a(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		x, err := h.S.Schedules(principal(r), q.Get("app"), q.Get("status"))
		respond(w, x, err)
	}))
	m.HandleFunc("GET /api/schedules/{id}", a(func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		x, err := h.S.GetSchedule(principal(r), id)
		respond(w, x, err)
	}))
	m.HandleFunc("POST /api/schedules/{id}/cancel", a(func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		x, err := h.S.CancelSchedule(principal(r), id)
		respond(w, x, err)
	}))

	// change requests
	m.HandleFunc("GET /api/requests", a(func(w http.ResponseWriter, r *http.Request) {
		x, err := h.S.Requests(principal(r), r.URL.Query().Get("status"))
		respond(w, x, err)
	}))
	m.HandleFunc("GET /api/requests/{id}", a(func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		x, err := h.S.GetRequest(principal(r), id)
		respond(w, x, err)
	}))
	m.HandleFunc("POST /api/requests/{id}/{action}", a(func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		var in core.ApproveInput
		if !decode(w, r, &in) {
			return
		}
		var x *core.ChangeRequest
		var err error
		switch r.PathValue("action") {
		case "approve":
			x, err = h.S.Approve(principal(r), id, in)
		case "reject":
			x, err = h.S.Reject(principal(r), id, in.Comment)
		default:
			err = core.ErrNotFound
		}
		respond(w, x, err)
	}))

	// compare / sync / search / audit
	m.HandleFunc("GET /api/compare", a(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		left := core.Scope{App: q.Get("app"), Env: q.Get("leftEnv"), Cluster: def(q.Get("leftCluster")), NS: q.Get("ns")}
		right := core.Scope{App: q.Get("app"), Env: q.Get("rightEnv"), Cluster: def(q.Get("rightCluster")), NS: q.Get("ns")}
		x, err := h.S.Compare(principal(r), left, right, q.Get("source"))
		respond(w, x, err)
	}))
	m.HandleFunc("POST /api/sync", a(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			From, To      core.Scope
			Keys          []string
			DeleteMissing bool
			Source        string
		}
		if !decode(w, r, &in) {
			return
		}
		n, err := h.S.Sync(principal(r), in.From, in.To, in.Keys, in.DeleteMissing, in.Source)
		respond(w, map[string]int{"changed": n}, err)
	}))
	// logical backup: export apps to a file, import one (docs/BACKUP.md)
	m.HandleFunc("POST /api/export", a(func(w http.ResponseWriter, r *http.Request) {
		var in core.ExportOptions
		if !decode(w, r, &in) {
			return
		}
		b, err := h.S.Export(principal(r), in)
		if err != nil {
			writeErr(w, err)
			return
		}
		w.Header().Set("Content-Disposition", `attachment; filename="`+core.ExportFileName(b)+`"`)
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, b)
	}))
	m.HandleFunc("POST /api/import", a(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Bundle  *core.Bundle       `json:"bundle"`
			Options core.ImportOptions `json:"options"`
		}
		if !decodeLimit(w, r, &in, maxImportBody) {
			return
		}
		rep, err := h.S.Import(principal(r), in.Bundle, in.Options)
		respond(w, rep, err)
	}))
	m.HandleFunc("GET /api/search", a(func(w http.ResponseWriter, r *http.Request) {
		x, err := h.S.Search(principal(r), r.URL.Query().Get("q"))
		respond(w, x, err)
	}))
	m.HandleFunc("GET /api/audit", a(func(w http.ResponseWriter, r *http.Request) {
		before, _ := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		x, err := h.S.AuditLog(principal(r), r.URL.Query().Get("app"), before, limit)
		respond(w, x, err)
	}))

	// tokens & webhooks
	m.HandleFunc("GET /api/apps/{app}/tokens", a(func(w http.ResponseWriter, r *http.Request) {
		x, err := h.S.Tokens(principal(r), r.PathValue("app"))
		respond(w, x, err)
	}))
	m.HandleFunc("POST /api/apps/{app}/tokens", a(func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Name, Scope, Env string }
		if !decode(w, r, &in) {
			return
		}
		x, err := h.S.CreateToken(principal(r), r.PathValue("app"), in.Name, in.Scope, in.Env)
		respond(w, x, err)
	}))
	m.HandleFunc("DELETE /api/apps/{app}/tokens/{id}", a(func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		respond(w, map[string]bool{"ok": true}, h.S.DeleteToken(principal(r), r.PathValue("app"), id))
	}))
	m.HandleFunc("GET /api/apps/{app}/webhooks", a(func(w http.ResponseWriter, r *http.Request) {
		x, err := h.S.Webhooks(principal(r), r.PathValue("app"))
		respond(w, x, err)
	}))
	m.HandleFunc("POST /api/apps/{app}/webhooks", a(func(w http.ResponseWriter, r *http.Request) {
		var in struct{ URL string }
		if !decode(w, r, &in) {
			return
		}
		x, err := h.S.CreateWebhook(principal(r), r.PathValue("app"), in.URL)
		respond(w, x, err)
	}))
	m.HandleFunc("DELETE /api/apps/{app}/webhooks/{id}", a(func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		respond(w, map[string]bool{"ok": true}, h.S.DeleteWebhook(principal(r), r.PathValue("app"), id))
	}))
	m.HandleFunc("GET /api/apps/{app}/webhook-deliveries", a(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		f := core.DeliveryFilter{Status: q.Get("status"), Event: q.Get("event")}
		f.Limit, _ = strconv.Atoi(q.Get("limit"))
		f.HookID, _ = strconv.ParseInt(q.Get("hook"), 10, 64)
		f.Before, _ = strconv.ParseInt(q.Get("before"), 10, 64)
		x, err := h.S.WebhookDeliveries(principal(r), r.PathValue("app"), f)
		respond(w, x, err)
	}))
	m.HandleFunc("POST /api/apps/{app}/webhook-deliveries/{id}/retry", a(func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		respond(w, map[string]bool{"ok": true}, h.S.RetryWebhookDelivery(principal(r), r.PathValue("app"), id))
	}))

	m.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 404, map[string]string{"error": "接口不存在"})
	})

	h.clientRoutes()

	// web console (SPA)
	if h.UI != nil {
		files := http.FileServerFS(h.UI)
		m.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			p := strings.TrimPrefix(r.URL.Path, "/")
			if p != "" {
				if f, err := h.UI.Open(p); err == nil {
					f.Close()
					if strings.HasPrefix(p, "assets/") {
						w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
					}
					files.ServeHTTP(w, r)
					return
				}
			}
			w.Header().Set("Cache-Control", "no-cache")
			if f, err := h.UI.Open("index.html"); err != nil {
				w.Header().Set("Content-Type", "text/plain; charset=utf-8")
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte("Dbollo 控制台还没有构建：请在仓库根目录运行 make build（或 cd web && npm ci && npm run build）后重新编译。\nAPI 不受影响，可以正常使用。\n"))
				return
			} else {
				f.Close()
			}
			r2 := r.Clone(r.Context())
			r2.URL.Path = "/"
			files.ServeHTTP(w, r2)
		})
	}
}

func (h *Server) login(w http.ResponseWriter, r *http.Request) {
	var in struct{ Username, Password string }
	if !decode(w, r, &in) {
		return
	}
	mode := h.SSO.PasswordLogin()
	if mode == sso.PasswordOff {
		writeJSON(w, 403, map[string]string{"error": "已关闭密码登录，请使用单点登录"})
		return
	}
	ip := h.loginIP(r)
	if wait := h.logins.blocked(ip, time.Now()); wait > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait/time.Second)+1))
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "登录失败次数过多，请稍后再试"})
		return
	}
	if h.tooManyLogins(w) {
		return
	}
	p, err := h.S.Login(in.Username, in.Password)
	if err != nil {
		var le *core.LoginError
		if !errors.As(err, &le) {
			writeErr(w, err)
			return
		}
		h.logins.failed(ip, time.Now())
		if le.RetryAfter > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(int(le.RetryAfter/time.Second)+1))
			writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": le.Msg, "code": "locked"})
			return
		}
		writeJSON(w, 401, map[string]string{"error": le.Msg})
		return
	}
	if mode == sso.PasswordAdmins && !p.Admin {
		writeJSON(w, 403, map[string]string{"error": "密码登录只对管理员开放，请使用单点登录"})
		return
	}
	if h.setSession(w, r, p.User) {
		writeJSON(w, 200, p)
	}
}

// allowedBeforePasswordChange lists what a user who must change their
// password may still do: see who they are and change it.
func allowedBeforePasswordChange(r *http.Request) bool {
	return (r.Method == http.MethodGet && r.URL.Path == "/api/me") ||
		(r.Method == http.MethodPost && r.URL.Path == "/api/me/password")
}

func passwordResult(generated string) map[string]any {
	out := map[string]any{"ok": true}
	if generated != "" {
		out["password"] = generated
	}
	return out
}

const sessionTTL = 12 * time.Hour

// setSession sets a fresh session cookie; on failure it writes the error.
func (h *Server) setSession(w http.ResponseWriter, r *http.Request, user string) bool {
	if err := h.sessionCookie(w, r, user); err != nil {
		writeErr(w, err)
		return false
	}
	return true
}

func (h *Server) sessionCookie(w http.ResponseWriter, r *http.Request, user string) error {
	tok, err := h.S.IssueSession(user, sessionTTL)
	if err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: tok, Path: "/",
		HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: r.TLS != nil, MaxAge: int(sessionTTL / time.Second)})
	return nil
}

func (h *Server) metrics(w http.ResponseWriter, r *http.Request) {
	m := &h.S.Metrics
	w.Header().Set("Content-Type", "text/plain; version=0.0.4")
	fmt.Fprintf(w, "# TYPE dbollo_http_requests_total counter\ndbollo_http_requests_total %d\n", h.requests.Load())
	fmt.Fprintf(w, "# TYPE dbollo_releases_total counter\ndbollo_releases_total %d\n", m.Releases.Load())
	fmt.Fprintf(w, "# TYPE dbollo_config_fetches_total counter\ndbollo_config_fetches_total %d\n", m.Fetches.Load())
	fmt.Fprintf(w, "# TYPE dbollo_config_not_modified_total counter\ndbollo_config_not_modified_total %d\n", m.NotModified.Load())
	fmt.Fprintf(w, "# TYPE dbollo_push_events_total counter\ndbollo_push_events_total %d\n", m.PushesSent.Load())
	fmt.Fprintf(w, "# TYPE dbollo_webhooks_sent_total counter\ndbollo_webhooks_sent_total %d\n", m.WebhooksSent.Load())
	fmt.Fprintf(w, "# TYPE dbollo_webhook_errors_total counter\ndbollo_webhook_errors_total %d\n", m.WebhookErrors.Load())
	fmt.Fprintf(w, "# TYPE dbollo_webhooks_pending gauge\ndbollo_webhooks_pending %d\n", h.S.PendingWebhooks())
	fmt.Fprintf(w, "# TYPE dbollo_watchers gauge\ndbollo_watchers %d\n", h.S.Hub.Count())
	fmt.Fprintf(w, "# HELP dbollo_client_unauthenticated_total Client requests without a valid token to apps whose client auth is warn or enforce.\n# TYPE dbollo_client_unauthenticated_total counter\ndbollo_client_unauthenticated_total %d\n", m.Unauthenticated.Load())
	fmt.Fprintf(w, "# HELP dbollo_client_rejected_total Client requests rejected with 401 by client auth.\n# TYPE dbollo_client_rejected_total counter\ndbollo_client_rejected_total %d\n", m.Rejected.Load())
	leader := 0
	if h.S.IsLeader() {
		leader = 1
	}
	fmt.Fprintf(w, "# TYPE dbollo_leader gauge\ndbollo_leader %d\n", leader)
	fmt.Fprintf(w, "# HELP dbollo_db_up Whether this replica reached its database within %s.\n# TYPE dbollo_db_up gauge\ndbollo_db_up %d\n", dbPingTimeout, b2i(h.dbUp(r.Context())))
	fmt.Fprintf(w, "# TYPE dbollo_cluster_events_received_total counter\ndbollo_cluster_events_received_total %d\n", h.S.EventsReceived())
	fmt.Fprintf(w, "# HELP dbollo_gate_evaluations_total Metric gate evaluations, by result.\n# TYPE dbollo_gate_evaluations_total counter\n")
	fmt.Fprintf(w, "dbollo_gate_evaluations_total{result=\"fail\"} %d\n", m.GateFails.Load())
	fmt.Fprintf(w, "dbollo_gate_evaluations_total{result=\"unknown\"} %d\n", m.GateUnknown.Load())
	fmt.Fprintf(w, "dbollo_gate_evaluations_total{result=\"pass\"} %d\n", m.GateEvals.Load()-m.GateFails.Load()-m.GateUnknown.Load())
	fmt.Fprintf(w, "# HELP dbollo_gate_aborts_total Gray releases the metric gate aborted.\n# TYPE dbollo_gate_aborts_total counter\ndbollo_gate_aborts_total %d\n", m.GateAborts.Load())
	writeRuntimeMetrics(w)
}

// writeRuntimeMetrics adds the Go runtime figures that capacity planning
// and the benchmark in bench/ need: goroutines, memory and GC pauses.
func writeRuntimeMetrics(w io.Writer) {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	var maxPause uint64
	n := min(ms.NumGC, uint32(len(ms.PauseNs)))
	for i := uint32(0); i < n; i++ {
		maxPause = max(maxPause, ms.PauseNs[i])
	}
	fmt.Fprintf(w, "# TYPE go_goroutines gauge\ngo_goroutines %d\n", runtime.NumGoroutine())
	fmt.Fprintf(w, "# TYPE go_memstats_heap_inuse_bytes gauge\ngo_memstats_heap_inuse_bytes %d\n", ms.HeapInuse)
	fmt.Fprintf(w, "# TYPE go_memstats_sys_bytes gauge\ngo_memstats_sys_bytes %d\n", ms.Sys)
	fmt.Fprintf(w, "# TYPE go_gc_cycles_total counter\ngo_gc_cycles_total %d\n", ms.NumGC)
	fmt.Fprintf(w, "# TYPE go_gc_pause_seconds_total counter\ngo_gc_pause_seconds_total %g\n", float64(ms.PauseTotalNs)/1e9)
	fmt.Fprintf(w, "# HELP go_gc_pause_max_recent_seconds longest stop-the-world pause among the last 256 GC cycles\n")
	fmt.Fprintf(w, "# TYPE go_gc_pause_max_recent_seconds gauge\ngo_gc_pause_max_recent_seconds %g\n", float64(maxPause)/1e9)
}

// ---------- helpers ----------

func scope(r *http.Request) core.Scope {
	return core.Scope{App: r.PathValue("app"), Env: r.PathValue("env"), Cluster: r.PathValue("cluster"), NS: r.PathValue("ns")}
}

func def(c string) string {
	if c == "" {
		return "default"
	}
	return c
}

func parseRef(v string) int64 {
	if v == "draft" {
		return -1
	}
	n, _ := strconv.ParseInt(v, 10, 64)
	return n
}

func nonNil(i []formats.Issue) []formats.Issue {
	if i == nil {
		return []formats.Issue{}
	}
	return i
}

// maxImportBody bounds an import request (the export file and options).
const maxImportBody = 64 << 20

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	return decodeLimit(w, r, v, 4<<20)
}

func decodeLimit(w http.ResponseWriter, r *http.Request, v any, limit int64) bool {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(v); err != nil && !errors.Is(err, io.EOF) {
		writeJSON(w, 400, map[string]string{"error": "请求体不是合法 JSON: " + err.Error()})
		return false
	}
	return true
}

func respond(w http.ResponseWriter, v any, err error) {
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, v)
}

func writeErr(w http.ResponseWriter, err error) {
	var br *core.BadRequest
	var ce *core.ConflictError
	var ge *core.GateError
	var fe *core.Forbidden
	switch {
	case errors.As(err, &ge):
		writeJSON(w, 409, map[string]any{"error": ge.Gate.Message, "gate": ge.Gate})
	case errors.As(err, &br):
		writeJSON(w, 400, map[string]any{"error": br.Msg, "issues": nonNil(br.Issues)})
	case errors.As(err, &ce):
		writeJSON(w, 409, map[string]string{"error": ce.Msg})
	case errors.Is(err, core.ErrNotFound):
		writeJSON(w, 404, map[string]string{"error": "资源不存在"})
	case errors.As(err, &fe):
		writeJSON(w, 403, map[string]string{"error": fe.Msg})
	case errors.Is(err, core.ErrForbidden):
		writeJSON(w, 403, map[string]string{"error": "没有权限执行此操作"})
	default:
		log.Printf("internal error: %v", err)
		writeJSON(w, 500, map[string]string{"error": "服务器内部错误"})
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// clientIP is the address used to match gray release rules: the ip the
// client declares (the SDKs' IP option), else where the request came from.
// It only picks a configuration variant, so a declared ip is fine here; the
// login limit uses loginIP, which never takes the client's word.
func (h *Server) clientIP(r *http.Request) string {
	if ip := r.URL.Query().Get("ip"); ip != "" {
		return ip
	}
	return h.Proxies.ClientAddr(r)
}

// loginIP is the address a sign-in is counted against.
func (h *Server) loginIP(r *http.Request) string { return h.Proxies.ClientAddr(r) }

// tooManyLogins answers 429 when the replica-wide rate of password checks
// is used up.
func (h *Server) tooManyLogins(w http.ResponseWriter) bool {
	if h.logins.allow(time.Now()) {
		return false
	}
	w.Header().Set("Retry-After", "1")
	writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "登录请求太多，请稍后再试"})
	return true
}

func jsonMarshal(v any) ([]byte, error) { return json.Marshal(v) }

// dbPingTimeout bounds the database check of /readyz and /metrics, below the
// one second Kubernetes gives a probe by default.
const dbPingTimeout = 500 * time.Millisecond

func (h *Server) dbUp(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, dbPingTimeout)
	defer cancel()
	return h.S.DB.PingContext(ctx) == nil
}

func (h *Server) ready(w http.ResponseWriter, r *http.Request) {
	if h.draining.Load() {
		writeJSON(w, 503, map[string]string{"status": "draining", "node": h.S.NodeID()})
		return
	}
	db := "up"
	if !h.dbUp(r.Context()) {
		db = "down"
	}
	writeJSON(w, 200, map[string]string{"status": "up", "node": h.S.NodeID(), "db": db})
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// Starting answers the probes while the replica waits for its database at
// startup: /livez is 200 so Kubernetes does not restart it, /readyz and
// /healthz are 503 so it gets no traffic, and every other request is 503.
func Starting(node string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/livez":
			writeJSON(w, 200, map[string]string{"status": "alive", "node": node})
		case "/readyz", "/healthz":
			writeJSON(w, 503, map[string]string{"status": "starting", "node": node})
		default:
			w.Header().Set("Retry-After", "5")
			writeJSON(w, 503, map[string]string{"error": "服务正在启动，等待数据库"})
		}
	})
}

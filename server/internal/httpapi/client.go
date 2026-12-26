package httpapi

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Chenfyuan/dbollo/server/internal/core"
	"github.com/Chenfyuan/dbollo/server/internal/formats"
)

// Client API. Clients identify themselves with query parameters:
//
//	ip       client IP (defaults to the connection's address)
//	labels   comma separated labels used by gray rules
//	instance stable instance id (pod name, host:pid...) for % gray and instance tracking
//	tag      release tag to follow (e.g. stable); namespaces without it serve the normal release
//
// A client token goes in "Authorization: Bearer dbk_..." (or ?token=).
func (h *Server) clientRoutes() {
	m := h.mux
	m.HandleFunc("GET /v1/configs/{app}/{env}/{cluster}/{ns}", h.fetch(false))
	m.HandleFunc("GET /v1/configs/{app}/{env}/{cluster}/{ns}/raw", h.fetch(true))
	m.HandleFunc("GET /v1/notifications", h.longPoll)
	m.HandleFunc("GET /v1/watch", h.watch)
}

func (h *Server) clientInfo(r *http.Request) core.ClientInfo {
	q := r.URL.Query()
	ci := core.ClientInfo{ID: q.Get("instance"), IP: h.clientIP(r), Labels: core.ParseLabels(q.Get("labels"))}
	if t := q.Get("tag"); core.ValidTag(t) {
		ci.Tag = t
	}
	return ci
}

func clientToken(r *http.Request) string {
	if a := r.Header.Get("Authorization"); strings.HasPrefix(a, "Bearer ") {
		return strings.TrimPrefix(a, "Bearer ")
	}
	return r.URL.Query().Get("token")
}

func (h *Server) fetch(raw bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sc := scope(r)
		acc, ok := h.checkClient(w, r, sc.App, sc.Env)
		if !ok {
			return
		}
		ci := h.clientInfo(r)
		ci.Anonymous = !acc.Authorized
		f, err := h.S.Fetch(sc, ci, acc.Authorized)
		if err != nil {
			writeErr(w, err)
			return
		}
		hd := w.Header()
		hd.Set("ETag", f.ETag)
		hd.Set("X-Dbollo-Version", strconv.FormatInt(f.Version, 10))
		hd.Set("X-Dbollo-Release", strconv.FormatInt(f.ReleaseID, 10))
		if r.Header.Get("If-None-Match") == f.ETag {
			h.S.Metrics.NotModified.Add(1)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		if raw {
			ct := rawTypes[f.Format]
			if ct == "" {
				ct = "text/plain; charset=utf-8"
			}
			hd.Set("Content-Type", ct)
			_, _ = w.Write(f.Raw)
			return
		}
		hd.Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(200)
		_, _ = w.Write(f.JSON)
	}
}

var rawTypes = map[string]string{
	formats.JSON:       "application/json; charset=utf-8",
	formats.ModelRoute: "application/json; charset=utf-8",
	formats.YAML: "application/yaml; charset=utf-8",
}

// parseKnown reads ns=application:12,db:7 (namespace:releaseId).
func parseKnown(v string) map[string]int64 {
	out := map[string]int64{}
	for _, part := range strings.Split(v, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		name, id, _ := strings.Cut(part, ":")
		n, _ := strconv.ParseInt(id, 10, 64)
		out[name] = n
	}
	return out
}

// AuthWarningHeader carries the reason a client request was served only
// because its app's client auth is in warn mode. SDKs log it.
const AuthWarningHeader = "X-Dbollo-Auth-Warning"

// checkClient applies the app's client auth mode. On a rejection it has
// already answered 401 (or the lookup error); in warn mode it sets the
// warning header.
func (h *Server) checkClient(w http.ResponseWriter, r *http.Request, app, env string) (core.ClientAccess, bool) {
	acc, err := h.S.CheckClient(app, env, clientToken(r))
	if err != nil {
		var ae *core.ClientAuthError
		if errors.As(err, &ae) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="dbollo"`)
			writeJSON(w, 401, map[string]string{"error": ae.Error()})
		} else {
			writeErr(w, err)
		}
		return acc, false
	}
	if acc.Warning != "" {
		w.Header().Set(AuthWarningHeader, acc.Warning)
	}
	return acc, true
}

func (h *Server) clientScope(w http.ResponseWriter, r *http.Request) (app, env, cluster string, known map[string]int64, ci core.ClientInfo, ok bool) {
	q := r.URL.Query()
	app, env, cluster = q.Get("app"), q.Get("env"), def(q.Get("cluster"))
	known = parseKnown(q.Get("ns"))
	if app == "" || env == "" || len(known) == 0 {
		writeJSON(w, 400, map[string]string{"error": "需要 app、env 和 ns 参数"})
		return "", "", "", nil, ci, false
	}
	acc, ok := h.checkClient(w, r, app, env)
	if !ok {
		return "", "", "", nil, ci, false
	}
	ci = h.clientInfo(r)
	ci.Anonymous = !acc.Authorized
	return app, env, cluster, known, ci, true
}

// longPoll answers as soon as any namespace differs from what the client
// knows, or after timeout (default 60s) with 304. Compatible with
// Apollo-style clients that cannot use SSE.
func (h *Server) longPoll(w http.ResponseWriter, r *http.Request) {
	if h.draining.Load() {
		w.Header().Set("Retry-After", "1")
		writeJSON(w, 503, map[string]string{"error": "replica is shutting down"})
		return
	}
	app, env, cluster, known, ci, ok := h.clientScope(w, r)
	if !ok {
		return
	}
	names := make([]string, 0, len(known))
	for k := range known {
		names = append(names, k)
	}
	sub := h.S.Hub.Subscribe(h.S.WatchKeys(app, env, cluster, names))
	defer sub.Close()
	changed, err := h.S.Changed(app, env, cluster, ci, known)
	if err != nil {
		writeErr(w, err)
		return
	}
	if len(changed) > 0 {
		writeJSON(w, 200, changed)
		return
	}
	timeout := h.LongPollMax
	if t, err := strconv.Atoi(r.URL.Query().Get("timeout")); err == nil && t > 0 && time.Duration(t)*time.Second < timeout {
		timeout = time.Duration(t) * time.Second
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-timer.C:
			w.WriteHeader(http.StatusNotModified)
			return
		case <-h.streamsDone:
			w.WriteHeader(http.StatusNotModified)
			return
		case <-sub.C:
			changed, err := h.S.Changed(app, env, cluster, ci, known)
			if err != nil {
				writeErr(w, err)
				return
			}
			if len(changed) > 0 {
				writeJSON(w, 200, changed)
				return
			}
		}
	}
}

// watch streams Server-Sent Events. The first event lists every namespace
// that differs from what the client sent (send id 0 to get all), then one
// "change" event per update. Heartbeats keep proxies from closing the stream.
func (h *Server) watch(w http.ResponseWriter, r *http.Request) {
	if h.draining.Load() {
		w.Header().Set("Retry-After", "1")
		writeJSON(w, 503, map[string]string{"error": "replica is shutting down"})
		return
	}
	app, env, cluster, known, ci, ok := h.clientScope(w, r)
	if !ok {
		return
	}
	fl, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, 500, map[string]string{"error": "streaming unsupported"})
		return
	}
	names := make([]string, 0, len(known))
	for k := range known {
		names = append(names, k)
	}
	sub := h.S.Hub.Subscribe(h.S.WatchKeys(app, env, cluster, names))
	defer sub.Close()
	defer h.S.Disconnect(app, env, ci)

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(200)

	send := func() bool {
		changed, err := h.S.Changed(app, env, cluster, ci, known)
		if err != nil {
			return false
		}
		for _, c := range changed {
			known[c.Namespace] = c.ReleaseID
		}
		if len(changed) > 0 {
			if err := writeSSE(w, "change", changed); err != nil {
				return false
			}
		}
		fl.Flush()
		return true
	}
	fmt.Fprintf(w, "retry: 3000\n\n")
	if !send() {
		return
	}
	hb := time.NewTicker(h.Heartbeat)
	defer hb.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-h.streamsDone:
			return
		case <-hb.C:
			if _, err := fmt.Fprintf(w, ": ping %d\n\n", time.Now().Unix()); err != nil {
				return
			}
			// also refreshes last-seen and catches any dropped event
			if !send() {
				return
			}
		case <-sub.C:
			if !send() {
				return
			}
		}
	}
}

func writeSSE(w http.ResponseWriter, event string, v any) error {
	b, err := jsonMarshal(v)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b)
	return err
}

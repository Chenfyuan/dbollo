package httpapi

import (
	"errors"
	"html"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/Chenfyuan/dbollo/server/internal/core"
	"github.com/Chenfyuan/dbollo/server/internal/sso"
)

// authRoutes adds single sign-on: the login page asks /api/auth/methods
// what to show; OIDC, OAuth2 and CAS leave through /api/auth/{id}/login and
// come back to /api/auth/{id}/callback; LDAP posts a user name and password
// to /api/auth/{id}/login.
func (h *Server) authRoutes() {
	m := h.mux
	m.HandleFunc("GET /api/auth/methods", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"passwordLogin": h.SSO.PasswordLogin(), "providers": h.SSO.Methods()})
	})
	m.HandleFunc("GET /api/auth/{id}/login", func(w http.ResponseWriter, r *http.Request) {
		target, err := h.SSO.Begin(w, r, r.PathValue("id"), r.URL.Query().Get("next"))
		if err != nil {
			h.ssoFail(w, r, err)
			return
		}
		http.Redirect(w, r, target, http.StatusFound)
	})
	m.HandleFunc("GET /api/auth/{id}/callback", func(w http.ResponseWriter, r *http.Request) {
		res, err := h.SSO.Finish(w, r, r.PathValue("id"))
		if err != nil {
			h.ssoFail(w, r, err)
			return
		}
		p, err := h.S.ExternalLogin(externalAccount(res.Account))
		if err != nil {
			h.ssoFail(w, r, err)
			return
		}
		if err := h.sessionCookie(w, r, p.User); err != nil {
			h.ssoFail(w, r, err)
			return
		}
		h.SSO.RememberLogout(w, r, res, sessionTTL)
		// The session cookie is SameSite=Strict, and this request came from
		// the identity system's site, so a plain redirect would arrive
		// without it. A page that moves on by itself makes the next request
		// a same-site one.
		samesiteRedirect(w, res.Next)
	})
	m.HandleFunc("POST /api/auth/{id}/login", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Username, Password string }
		if !decode(w, r, &in) {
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
		acc, err := h.SSO.LDAPLogin(r.Context(), r.PathValue("id"), in.Username, in.Password)
		if err != nil {
			if errors.Is(err, sso.ErrBadCredentials) {
				h.logins.failed(ip, time.Now())
				writeJSON(w, 401, map[string]string{"error": err.Error()})
				return
			}
			h.ssoJSONError(w, r, err)
			return
		}
		p, err := h.S.ExternalLogin(externalAccount(acc))
		if err != nil {
			h.ssoJSONError(w, r, err)
			return
		}
		if h.setSession(w, r, p.User) {
			writeJSON(w, 200, p)
		}
	})
}

func externalAccount(a *sso.Account) core.ExternalAccount {
	out := core.ExternalAccount{Username: a.Username, Display: a.Display, Source: a.Source, AutoCreate: a.AutoCreate, LinkLocal: a.LinkLocal, LinkSources: a.LinkSources, Admin: a.Admin}
	for _, r := range a.Roles {
		out.Roles = append(out.Roles, core.ExternalRole{App: r.App, Role: r.Role})
	}
	return out
}

// userMessage turns a sign-in error into words for the login page.
func userMessage(err error) string {
	var fe *core.ForbiddenError
	var be *core.BadRequest
	var ce *core.ConflictError
	switch {
	case errors.As(err, &fe):
		return fe.Msg
	case errors.As(err, &be):
		return be.Msg
	case errors.As(err, &ce):
		return ce.Msg
	case errors.Is(err, core.ErrForbidden):
		return "没有权限登录"
	}
	return err.Error()
}

// ssoFail sends the browser back to the login page with the reason.
func (h *Server) ssoFail(w http.ResponseWriter, r *http.Request, err error) {
	log.Printf("sign-in via %s failed: %v", r.PathValue("id"), err)
	http.Redirect(w, r, "/login?sso_error="+url.QueryEscape(userMessage(err)), http.StatusSeeOther)
}

func (h *Server) ssoJSONError(w http.ResponseWriter, r *http.Request, err error) {
	log.Printf("sign-in via %s failed: %v", r.PathValue("id"), err)
	code := 502 // the directory could not be asked
	var fe *core.ForbiddenError
	if errors.Is(err, sso.ErrDenied) || errors.As(err, &fe) {
		code = 403
	}
	writeJSON(w, code, map[string]string{"error": userMessage(err)})
}

// samesiteRedirect answers with a tiny page that moves on to a console path.
func samesiteRedirect(w http.ResponseWriter, next string) {
	next = html.EscapeString(sso.SafeNext(next))
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'none'")
	w.Header().Set("Referrer-Policy", "no-referrer")
	_, _ = w.Write([]byte(`<!doctype html><meta charset="utf-8"><title>Dbollo</title>` +
		`<meta http-equiv="refresh" content="0;url=` + next + `">` +
		`<p>登录成功，正在进入 <a href="` + next + `">Dbollo</a>…</p>`))
}

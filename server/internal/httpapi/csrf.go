package httpapi

import (
	"log"
	"mime"
	"net/http"
	"net/url"
	"strings"
)

// Cross-site request forgery protection for the console and open API.
//
// The session cookie is SameSite=Strict, but "site" is the registrable
// domain: a page on any sibling subdomain (wiki.corp.example next to
// dbollo.corp.example) is same-site and its requests carry the cookie. So
// the server checks every state-changing request itself:
//
//   - Origin: the browser's Sec-Fetch-Site must be same-origin (or none, a
//     request the user typed); without it, Origin must match the Host or a
//     trusted origin (publicUrl, -trusted-origins). Requests with neither
//     header are not from a browser and pass. This is net/http's
//     CrossOriginProtection.
//   - Content type: a request that carries the session cookie (and no
//     Authorization header) and has a body must send
//     Content-Type: application/json. Plain HTML forms and "simple"
//     cross-origin fetches can only send text/plain, form or multipart
//     bodies, so they never reach a handler.
//
// Safe methods (GET, HEAD, OPTIONS) are never blocked.

// csrfProtect wraps next with both checks. origins are extra trusted origins
// such as https://dbollo.example.com; entries that are not a bare
// scheme://host[:port] make it fail.
func csrfProtect(next http.Handler, origins []string) (http.Handler, error) {
	cop := http.NewCrossOriginProtection()
	for _, o := range origins {
		if o = strings.TrimRight(strings.TrimSpace(o), "/"); o == "" {
			continue
		}
		if err := cop.AddTrustedOrigin(o); err != nil {
			return nil, err
		}
	}
	cop.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.Printf("csrf: refused %s %s from origin %q (sec-fetch-site %q)", r.Method, r.URL.Path,
			r.Header.Get("Origin"), r.Header.Get("Sec-Fetch-Site"))
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "跨站请求被拒绝：请求来源不是本站",
			"code": "cross_origin"})
	}))
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !jsonBodyOK(r) {
			writeJSON(w, http.StatusUnsupportedMediaType, map[string]string{
				"error": "请求体必须是 JSON（Content-Type: application/json）", "code": "content_type"})
			return
		}
		next.ServeHTTP(w, r)
	})
	return cop.Handler(inner), nil
}

// jsonBodyOK reports whether r may go on: safe methods, requests outside
// /api/, requests without the session cookie (bearer tokens, login) and
// empty bodies always may; others need a JSON content type.
func jsonBodyOK(r *http.Request) bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	}
	if !strings.HasPrefix(r.URL.Path, "/api/") || r.Header.Get("Authorization") != "" {
		return true
	}
	if _, err := r.Cookie(sessionCookie); err != nil {
		return true
	}
	if r.ContentLength == 0 {
		return true
	}
	mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return err == nil && mt == "application/json"
}

// originOf turns a configured address (publicUrl) into its origin.
func originOf(addr string) string {
	u, err := url.Parse(addr)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// securityHeaders are sent on every response: no MIME sniffing, the console
// can't be framed by another site (clickjacking), and no full URLs in the
// Referer sent to other sites.
func securityHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Content-Security-Policy", "frame-ancestors 'none'")
	h.Set("Referrer-Policy", "same-origin")
}

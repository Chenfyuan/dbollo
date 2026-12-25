// Package ssotest is a fake identity system for tests: an OpenID Connect
// provider (which also serves plain OAuth 2.0) and a CAS server in one
// httptest server. It "signs in" whoever the test names in User, without a
// login page.
package ssotest

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
)

// IdP is the fake identity system.
type IdP struct {
	URL          string
	ClientID     string
	ClientSecret string

	mu sync.Mutex
	// User is who signs in at the next /authorize or /cas/login.
	User string
	// Users holds each user's claims (OIDC) / attributes (CAS).
	Users map[string]map[string]any
	// GroupsInIDToken puts "groups" in the ID token; otherwise only
	// userinfo has them.
	GroupsInIDToken bool
	// BadNonce makes the ID token carry the wrong nonce.
	BadNonce bool
	// UserinfoNoSub leaves sub out of the userinfo response.
	UserinfoNoSub bool

	key    *rsa.PrivateKey
	codes  map[string]grant
	tokens map[string]string // access token -> user
	srv    *httptest.Server
	// Logouts counts calls to the end-session and CAS logout endpoints.
	Logouts int
}

type grant struct {
	user, redirect, nonce, challenge string
}

// New starts a fake IdP; it stops with the test.
func New(t testing.TB) *IdP {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	idp := &IdP{ClientID: "dbollo", ClientSecret: "s3cret", key: key, codes: map[string]grant{}, tokens: map[string]string{},
		Users: map[string]map[string]any{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", idp.discovery)
	mux.HandleFunc("GET /jwks", idp.jwks)
	mux.HandleFunc("GET /authorize", idp.authorize)
	mux.HandleFunc("POST /token", idp.token)
	mux.HandleFunc("GET /userinfo", idp.userinfo)
	mux.HandleFunc("GET /logout", func(w http.ResponseWriter, r *http.Request) {
		idp.mu.Lock()
		idp.Logouts++
		idp.mu.Unlock()
		http.Redirect(w, r, r.URL.Query().Get("post_logout_redirect_uri"), http.StatusFound)
	})
	mux.HandleFunc("GET /cas/login", idp.casLogin)
	mux.HandleFunc("GET /cas/p3/serviceValidate", idp.casValidate)
	mux.HandleFunc("GET /cas/serviceValidate", idp.casValidate)
	idp.srv = httptest.NewServer(mux)
	idp.URL = idp.srv.URL
	t.Cleanup(idp.srv.Close)
	return idp
}

// SetUser picks who signs in next.
func (i *IdP) SetUser(u string) {
	i.mu.Lock()
	i.User = u
	i.mu.Unlock()
}

func (i *IdP) discovery(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]any{
		"issuer":                                i.URL,
		"authorization_endpoint":                i.URL + "/authorize",
		"token_endpoint":                        i.URL + "/token",
		"userinfo_endpoint":                     i.URL + "/userinfo",
		"end_session_endpoint":                  i.URL + "/logout",
		"jwks_uri":                              i.URL + "/jwks",
		"id_token_signing_alg_values_supported": []string{"RS256"},
		"response_types_supported":              []string{"code"},
		"subject_types_supported":               []string{"public"},
	})
}

func (i *IdP) jwks(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &i.key.PublicKey, KeyID: "k1", Algorithm: "RS256", Use: "sig"}}})
}

func (i *IdP) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("client_id") != i.ClientID || q.Get("response_type") != "code" {
		http.Error(w, "bad client", 400)
		return
	}
	if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" {
		http.Error(w, "PKCE required", 400)
		return
	}
	i.mu.Lock()
	code := rnd()
	i.codes[code] = grant{user: i.User, redirect: q.Get("redirect_uri"), nonce: q.Get("nonce"), challenge: q.Get("code_challenge")}
	i.mu.Unlock()
	u, _ := url.Parse(q.Get("redirect_uri"))
	v := u.Query()
	v.Set("code", code)
	v.Set("state", q.Get("state"))
	u.RawQuery = v.Encode()
	http.Redirect(w, r, u.String(), http.StatusFound)
}

func (i *IdP) token(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	id, secret, ok := r.BasicAuth()
	if !ok {
		id, secret = r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
	}
	if id != i.ClientID || secret != i.ClientSecret {
		w.WriteHeader(401)
		writeJSON(w, map[string]string{"error": "invalid_client"})
		return
	}
	i.mu.Lock()
	g, ok := i.codes[r.PostForm.Get("code")]
	delete(i.codes, r.PostForm.Get("code"))
	i.mu.Unlock()
	sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
	if !ok || g.redirect != r.PostForm.Get("redirect_uri") || base64.RawURLEncoding.EncodeToString(sum[:]) != g.challenge {
		w.WriteHeader(400)
		writeJSON(w, map[string]string{"error": "invalid_grant"})
		return
	}
	at := rnd()
	i.mu.Lock()
	i.tokens[at] = g.user
	claims := map[string]any{"iss": i.URL, "aud": i.ClientID, "sub": "sub-" + g.user, "iat": time.Now().Unix(),
		"exp": time.Now().Add(time.Hour).Unix(), "nonce": g.nonce}
	if i.BadNonce {
		claims["nonce"] = "wrong"
	}
	for k, v := range i.Users[g.user] {
		if k == "groups" && !i.GroupsInIDToken {
			continue
		}
		claims[k] = v
	}
	i.mu.Unlock()
	writeJSON(w, map[string]any{"access_token": at, "token_type": "Bearer", "expires_in": 300, "id_token": i.sign(claims)})
}

func (i *IdP) userinfo(w http.ResponseWriter, r *http.Request) {
	i.mu.Lock()
	user, ok := i.tokens[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
	out := map[string]any{"sub": "sub-" + user}
	for k, v := range i.Users[user] {
		out[k] = v
	}
	if i.UserinfoNoSub {
		delete(out, "sub")
	}
	i.mu.Unlock()
	if !ok {
		w.WriteHeader(401)
		return
	}
	writeJSON(w, out)
}

func (i *IdP) sign(claims map[string]any) string {
	s, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: i.key}, (&jose.SignerOptions{}).WithHeader("kid", "k1").WithType("JWT"))
	if err != nil {
		panic(err)
	}
	b, _ := json.Marshal(claims)
	obj, err := s.Sign(b)
	if err != nil {
		panic(err)
	}
	out, _ := obj.CompactSerialize()
	return out
}

func (i *IdP) casLogin(w http.ResponseWriter, r *http.Request) {
	svc := r.URL.Query().Get("service")
	i.mu.Lock()
	t := "ST-" + rnd()
	i.codes[t] = grant{user: i.User, redirect: svc}
	i.mu.Unlock()
	sep := "?"
	if strings.Contains(svc, "?") {
		sep = "&"
	}
	http.Redirect(w, r, svc+sep+"ticket="+url.QueryEscape(t), http.StatusFound)
}

func (i *IdP) casValidate(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	i.mu.Lock()
	g, ok := i.codes[q.Get("ticket")]
	delete(i.codes, q.Get("ticket"))
	attrs := i.Users[g.user]
	i.mu.Unlock()
	w.Header().Set("Content-Type", "application/xml")
	if !ok || g.redirect != q.Get("service") {
		fmt.Fprintf(w, `<cas:serviceResponse xmlns:cas="http://www.yale.edu/tp/cas"><cas:authenticationFailure code="INVALID_TICKET">Ticket %s not recognized</cas:authenticationFailure></cas:serviceResponse>`, html.EscapeString(q.Get("ticket")))
		return
	}
	var b strings.Builder
	for k, v := range attrs {
		vals, ok := v.([]any)
		if !ok {
			vals = []any{v}
		}
		for _, x := range vals {
			fmt.Fprintf(&b, "<cas:%s>%s</cas:%s>", k, html.EscapeString(fmt.Sprint(x)), k)
		}
	}
	fmt.Fprintf(w, `<cas:serviceResponse xmlns:cas="http://www.yale.edu/tp/cas"><cas:authenticationSuccess><cas:user>%s</cas:user><cas:attributes>%s</cas:attributes></cas:authenticationSuccess></cas:serviceResponse>`,
		html.EscapeString(g.user), b.String())
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func rnd() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// Command e2e signs in to a running Dbollo through the test identity
// systems in deploy/sso-dev (Keycloak, CAS, OpenLDAP) the way a browser
// does, and checks accounts, roles and logout. See ../README.md.
//
//	go run . -dbollo http://localhost:8080
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
)

var (
	base     = flag.String("dbollo", "http://localhost:8080", "Dbollo address")
	keycloak = flag.String("keycloak", "http://localhost:8081", "Keycloak address")
	failed   = 0
)

func main() {
	flag.Parse()
	log.SetFlags(0)

	admin := newBrowser()
	admin.postJSON("/api/login", map[string]string{"username": "admin", "password": "admin123"}, 200)

	// --- OIDC (Keycloak) ---
	section("OIDC：Keycloak")
	alice := newBrowser()
	alice.oidcLogin("keycloak", "alice", "alice123")
	me := alice.me()
	check("alice 登录成功", me["user"] == "alice")
	check("alice 自动建号，来源 keycloak", me["source"] == "keycloak")
	check("alice 在 dbollo-admins 组，成为管理员", me["admin"] == true)
	check("显示名来自 name 声明", me["display"] == "Alice Wang")

	bob := newBrowser()
	bob.oidcLogin("keycloak", "bob", "bob123")
	me = bob.me()
	check("bob 不是管理员", me["admin"] == false)
	check("bob 在 pay-team：payment-gateway 是 editor", admin.role("payment-gateway", "bob") == "editor")
	check("defaultRoles *：order-service 是 viewer", admin.role("order-service", "bob") == "viewer")
	check("bob 不能改密码（单点登录账号）", bob.postJSONStatus("/api/me/password", map[string]string{"old": "x", "new": "abcdefgh1"}) == 400)

	// a role set by hand in the console wins over the group rules
	admin.do("PUT", "/api/apps/order-service/members/bob", map[string]string{"role": "owner"}, 200)
	// bob leaves pay-team in Keycloak
	kc := keycloakAdmin()
	kc.setGroup("bob", "pay-team", false)
	bob2 := newBrowser()
	bob2.oidcLogin("keycloak", "bob", "bob123")
	check("bob 离开 pay-team 后再登录：payment-gateway 降回 viewer", admin.role("payment-gateway", "bob") == "viewer")
	check("控制台里手动设置的 owner 保留", admin.role("order-service", "bob") == "owner")
	kc.setGroup("bob", "pay-team", true)
	admin.do("DELETE", "/api/apps/order-service/members/bob", nil, 200)

	// logout ends the Keycloak session too
	out := alice.postJSONMap("/api/logout", nil)
	redirect, _ := out["redirect"].(string)
	check("退出返回 Keycloak 的 end_session 地址", strings.HasPrefix(redirect, *keycloak+"/realms/dbollo/protocol/openid-connect/logout") && strings.Contains(redirect, "id_token_hint="))
	final := alice.follow(redirect)
	check("Keycloak 退出后回到 Dbollo 登录页", final == *base+"/login")
	check("Dbollo 会话已结束", alice.status("/api/me") == 401)
	page := alice.startLogin("keycloak")
	check("Keycloak 会话也已结束（再次登录要输密码）", strings.Contains(page.body, "kc-form-login"))

	// --- CAS ---
	section("CAS")
	cb := newBrowser()
	cb.casLogin("cas", "bob", "bob123")
	me = cb.me()
	check("bob 通过 CAS 登录", me["user"] == "bob" && me["display"] == "Bob Li")
	check("memberOf 的 DN 取 cn 匹配 pay-team", admin.role("payment-gateway", "bob") == "editor")
	ca := newBrowser()
	ca.casLogin("cas", "alice", "alice123")
	check("alice 通过 CAS 成为管理员", ca.me()["admin"] == true)
	out = cb.postJSONMap("/api/logout", nil)
	redirect, _ = out["redirect"].(string)
	check("退出返回 CAS 的 logout 地址", strings.Contains(redirect, "/cas/logout?service="))
	cb.follow(redirect)
	page = cb.startLogin("cas")
	check("CAS 会话也已结束", strings.Contains(page.body, `name="execution"`))

	// --- LDAP ---
	section("LDAP")
	lb := newBrowser()
	res := lb.postJSONMap("/api/auth/ldap/login", map[string]string{"username": "Bob", "password": "bob123"})
	check("LDAP 登录，用户名统一小写", res["user"] == "bob" && lb.me()["user"] == "bob")
	check("LDAP 密码错误返回 401", newBrowser().postJSONStatus("/api/auth/ldap/login", map[string]string{"username": "bob", "password": "nope"}) == 401)
	check("LDAP 空密码返回 401", newBrowser().postJSONStatus("/api/auth/ldap/login", map[string]string{"username": "bob", "password": ""}) == 401)
	check("LDAP 用户名里的过滤器字符不会被注入", newBrowser().postJSONStatus("/api/auth/ldap/login", map[string]string{"username": "*)(uid=*", "password": "x"}) == 401)
	check("不在 allowedGroups 里的 carol 被拒绝（403）", newBrowser().postJSONStatus("/api/auth/ldap/login", map[string]string{"username": "carol", "password": "carol123"}) == 403)

	// --- password login and state checks ---
	section("密码登录和防伪")
	check("passwordLogin: admins，普通本地用户不能用密码登录", newBrowser().postJSONStatus("/api/login", map[string]string{"username": "lihua", "password": "demo1234"}) == 403)
	check("管理员仍可用密码登录（应急入口）", newBrowser().postJSONStatus("/api/login", map[string]string{"username": "admin", "password": "admin123"}) == 200)
	x := newBrowser()
	loc := x.noFollow("/api/auth/keycloak/callback?code=abc&state=forged")
	check("没有 Dbollo 发起的回调被拒绝", strings.HasPrefix(loc, "/login?sso_error="))
	loc = x.noFollow("/api/auth/keycloak/login?next=//evil.example.com")
	check("登录发起会跳到 Keycloak", strings.HasPrefix(loc, *keycloak+"/realms/dbollo/protocol/openid-connect/auth?"))
	check("PKCE 和 nonce 都带上了", strings.Contains(loc, "code_challenge_method=S256") && strings.Contains(loc, "nonce="))

	if failed > 0 {
		log.Printf("\n%d 项失败", failed)
		os.Exit(1)
	}
	log.Printf("\n全部通过")
}

func section(s string) { log.Printf("\n== %s", s) }

func check(name string, ok bool) {
	if ok {
		log.Printf("  ✓ %s", name)
	} else {
		failed++
		log.Printf("  ✗ %s", name)
	}
}

type browser struct{ c *http.Client }

func newBrowser() *browser {
	jar, _ := cookiejar.New(nil)
	return &browser{c: &http.Client{Jar: jar, Timeout: 30 * time.Second}}
}

type page struct {
	url  string
	body string
}

func (b *browser) get(u string) page {
	res, err := b.c.Get(u)
	if err != nil {
		log.Fatalf("GET %s: %v", u, err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	return page{res.Request.URL.String(), string(body)}
}

func (b *browser) postForm(u string, v url.Values) page {
	res, err := b.c.PostForm(u, v)
	if err != nil {
		log.Fatalf("POST %s: %v", u, err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	return page{res.Request.URL.String(), string(body)}
}

func (b *browser) startLogin(provider string) page {
	return b.get(*base + "/api/auth/" + provider + "/login")
}

var (
	formRe  = regexp.MustCompile(`(?s)<form[^>]*action="([^"]*)"`)
	inputRe = regexp.MustCompile(`<input[^>]*>`)
	attrRe  = regexp.MustCompile(`(name|value)="([^"]*)"`)
	metaRe  = regexp.MustCompile(`http-equiv="refresh" content="0;url=([^"]*)"`)
)

// submit fills a login form found on the page and posts it.
func (b *browser) submit(p page, user, pass string) page {
	m := formRe.FindStringSubmatch(p.body)
	if m == nil {
		log.Fatalf("no form on %s:\n%s", p.url, p.body[:min(len(p.body), 2000)])
	}
	action, _ := url.Parse(html.UnescapeString(m[1]))
	cur, _ := url.Parse(p.url)
	v := url.Values{}
	for _, in := range inputRe.FindAllString(p.body, -1) {
		var name, value string
		for _, a := range attrRe.FindAllStringSubmatch(in, -1) {
			if a[1] == "name" {
				name = a[2]
			} else {
				value = html.UnescapeString(a[2])
			}
		}
		if name != "" {
			v.Set(name, value)
		}
	}
	v.Set("username", user)
	v.Set("password", pass)
	if strings.Contains(p.body, `name="_eventId"`) || strings.Contains(p.url, "/cas/") {
		v.Set("_eventId", "submit")
	}
	return b.afterLogin(b.postForm(cur.ResolveReference(action).String(), v))
}

// afterLogin follows the callback page's meta refresh, as a browser does.
func (b *browser) afterLogin(p page) page {
	if m := metaRe.FindStringSubmatch(p.body); m != nil {
		return b.get(*base + html.UnescapeString(m[1]))
	}
	if strings.Contains(p.url, "sso_error=") {
		log.Fatalf("sign-in failed: %s", p.url)
	}
	return p
}

func (b *browser) oidcLogin(provider, user, pass string) {
	p := b.startLogin(provider)
	if !strings.Contains(p.body, "kc-form-login") {
		log.Fatalf("expected the Keycloak login form at %s", p.url)
	}
	b.submit(p, user, pass)
}

func (b *browser) casLogin(provider, user, pass string) {
	p := b.startLogin(provider)
	if !strings.Contains(p.body, `name="execution"`) {
		log.Fatalf("expected the CAS login form at %s", p.url)
	}
	b.submit(p, user, pass)
}

func (b *browser) follow(u string) string { return b.get(u).url }

func (b *browser) noFollow(path string) string {
	c := *b.c
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := c.Get(*base + path)
	if err != nil {
		log.Fatal(err)
	}
	res.Body.Close()
	return res.Header.Get("Location")
}

func (b *browser) req(method, path string, body any) (int, []byte) {
	var r io.Reader
	if body != nil {
		j, _ := json.Marshal(body)
		r = strings.NewReader(string(j))
	}
	req, _ := http.NewRequest(method, *base+path, r)
	req.Header.Set("Content-Type", "application/json")
	res, err := b.c.Do(req)
	if err != nil {
		log.Fatalf("%s %s: %v", method, path, err)
	}
	defer res.Body.Close()
	out, _ := io.ReadAll(res.Body)
	return res.StatusCode, out
}

func (b *browser) do(method, path string, body any, want int) []byte {
	code, out := b.req(method, path, body)
	if code != want {
		log.Fatalf("%s %s: HTTP %d, want %d: %s", method, path, code, want, out)
	}
	return out
}

func (b *browser) postJSON(path string, body any, want int) { b.do("POST", path, body, want) }
func (b *browser) postJSONStatus(path string, body any) int {
	code, _ := b.req("POST", path, body)
	return code
}
func (b *browser) postJSONMap(path string, body any) map[string]any {
	var m map[string]any
	_ = json.Unmarshal(b.do("POST", path, body, 200), &m)
	return m
}
func (b *browser) status(path string) int {
	code, _ := b.req("GET", path, nil)
	return code
}
func (b *browser) me() map[string]any {
	var m map[string]any
	_ = json.Unmarshal(b.do("GET", "/api/me", nil, 200), &m)
	return m
}

func (b *browser) role(app, user string) string {
	var ms []struct{ Username, Role string }
	_ = json.Unmarshal(b.do("GET", "/api/apps/"+app+"/members", nil, 200), &ms)
	for _, m := range ms {
		if m.Username == user {
			return m.Role
		}
	}
	return ""
}

// --- Keycloak admin API, to move users between groups ---

type kcAdmin struct{ token string }

func keycloakAdmin() *kcAdmin {
	res, err := http.PostForm(*keycloak+"/realms/master/protocol/openid-connect/token",
		url.Values{"grant_type": {"password"}, "client_id": {"admin-cli"}, "username": {"admin"}, "password": {"admin"}})
	if err != nil {
		log.Fatal(err)
	}
	defer res.Body.Close()
	var t struct {
		AccessToken string `json:"access_token"`
	}
	_ = json.NewDecoder(res.Body).Decode(&t)
	if t.AccessToken == "" {
		log.Fatal("keycloak admin token: empty")
	}
	return &kcAdmin{t.AccessToken}
}

func (k *kcAdmin) call(method, path string, out any) {
	req, _ := http.NewRequest(method, *keycloak+"/admin/realms/dbollo"+path, nil)
	req.Header.Set("Authorization", "Bearer "+k.token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		log.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		b, _ := io.ReadAll(res.Body)
		log.Fatalf("keycloak %s %s: %d %s", method, path, res.StatusCode, b)
	}
	if out != nil {
		_ = json.NewDecoder(res.Body).Decode(out)
	}
}

func (k *kcAdmin) setGroup(user, group string, member bool) {
	var users, groups []struct{ ID, Name string }
	k.call("GET", "/users?exact=true&username="+url.QueryEscape(user), &users)
	k.call("GET", "/groups?search="+url.QueryEscape(group), &groups)
	if len(users) != 1 || len(groups) == 0 {
		log.Fatalf("keycloak: user %s or group %s not found", user, group)
	}
	method := "DELETE"
	if member {
		method = "PUT"
	}
	k.call(method, fmt.Sprintf("/users/%s/groups/%s", users[0].ID, groups[0].ID), nil)
}

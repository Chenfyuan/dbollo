package sso

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// Identity is a person the identity system vouched for.
type Identity struct {
	Provider string   // provider id
	Username string   // already normalised
	Display  string   //
	Groups   []string // group / role / department names as sent
}

// Account is what Dbollo should make of an identity.
type Account struct {
	Username   string
	Display    string
	Source     string // provider id, stored on the user
	AutoCreate bool   // create the user if missing
	LinkLocal  bool   // may sign in to an existing password account
	// LinkSources are other providers whose accounts of the same name this
	// sign-in may use (linkProviders).
	LinkSources []string
	Admin       *bool     // nil: leave as is
	Roles       []AppRole // desired roles from groups; App may be *
}

// ErrDenied means the identity system accepted the person but the
// configuration does not let them in (allowedGroups).
var ErrDenied = errors.New("你的账号没有使用 Dbollo 的权限，请联系管理员")

var userRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.@\-]{0,63}$`)

// normUser checks a user name from the identity system and, unless the
// provider keeps case, lower-cases it.
func (p *Provider) normUser(v string) (string, error) {
	v = strings.TrimSpace(v)
	if !p.KeepUsernameCase {
		v = strings.ToLower(v)
	}
	if v == "" {
		return "", fmt.Errorf("身份系统没有返回用户名（%s）", p.UsernameAttribute)
	}
	if !userRe.MatchString(v) {
		return "", fmt.Errorf("用户名 %q 不合法：只能包含字母、数字和 _ . @ -，最长 64 个字符", v)
	}
	return v, nil
}

// Account applies the provider's group rules to an identity.
func (p *Provider) Account(id Identity) (*Account, error) {
	in := map[string]bool{}
	for _, g := range id.Groups {
		in[strings.ToLower(strings.TrimSpace(g))] = true
	}
	member := func(groups ...string) bool {
		for _, g := range groups {
			if in[strings.ToLower(strings.TrimSpace(g))] {
				return true
			}
		}
		return false
	}
	if len(p.AllowedGroups) > 0 && !member(p.AllowedGroups...) {
		return nil, ErrDenied
	}
	a := &Account{Username: id.Username, Display: id.Display, Source: p.ID, AutoCreate: *p.AutoCreate, LinkLocal: p.LinkLocalUsers,
		LinkSources: append([]string(nil), p.LinkProviders...)}
	if a.Display == "" {
		a.Display = a.Username
	}
	if len(p.AdminGroups) > 0 {
		admin := member(p.AdminGroups...)
		a.Admin = &admin
	}
	best := map[string]string{}
	add := func(app, role string) {
		if rank[role] > rank[best[app]] {
			best[app] = role
		}
	}
	for _, r := range p.DefaultRoles {
		add(r.App, r.Role)
	}
	for _, r := range p.Roles {
		if member(r.Group) {
			add(r.App, r.Role)
		}
	}
	for app, role := range best {
		a.Roles = append(a.Roles, AppRole{App: app, Role: role})
	}
	sort.Slice(a.Roles, func(i, j int) bool { return a.Roles[i].App < a.Roles[j].App })
	return a, nil
}

var rank = map[string]int{"": 0, "viewer": 1, "editor": 2, "owner": 3}

// claim reads a dotted path such as realm_access.roles from decoded JSON.
// A claim whose own name has dots (https://example.com/groups) is found
// first.
func claim(m map[string]any, path string) any {
	if v, ok := m[path]; ok {
		return v
	}
	var cur any = m
	for _, part := range strings.Split(path, ".") {
		obj, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = obj[part]
	}
	return cur
}

// claimString renders a scalar claim as text.
func claimString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		if x == float64(int64(x)) {
			return fmt.Sprintf("%d", int64(x))
		}
		return fmt.Sprint(x)
	case nil:
		return ""
	case []any:
		if len(x) > 0 {
			return claimString(x[0])
		}
		return ""
	default:
		return fmt.Sprint(x)
	}
}

// claimList renders a claim holding one or many groups. A comma separated
// string counts as several, unless it is a DN.
func claimList(v any) []string {
	var out []string
	switch x := v.(type) {
	case []any:
		for _, e := range x {
			if s := claimString(e); s != "" {
				out = append(out, s)
			}
		}
	case []string:
		out = append(out, x...)
	case string:
		if strings.Contains(x, "=") { // an LDAP DN has commas of its own
			out = append(out, strings.TrimSpace(x))
			break
		}
		for _, s := range strings.Split(x, ",") {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
	case nil:
	default:
		out = append(out, claimString(x))
	}
	return out
}

// groups finishes the group list of an identity: with shortGroupNames it
// also lists each DN's and path's short name (see withShortNames).
func (p *Provider) groups(gs []string) []string {
	if p.ShortGroupNames {
		return withShortNames(gs)
	}
	return gs
}

// withShortNames adds the first value of each DN-looking group
// (cn=ops,ou=groups,dc=x → ops) and the last part of each path-looking one
// (/dept/ops → ops), so rules can name groups the short way.
func withShortNames(groups []string) []string {
	out := append([]string(nil), groups...)
	for _, g := range groups {
		if i := strings.IndexByte(g, '='); i > 0 && strings.Contains(g, ",") {
			rest := g[i+1:]
			if j := strings.IndexByte(rest, ','); j > 0 {
				out = append(out, rest[:j])
			}
		} else if strings.HasPrefix(g, "/") && len(g) > 1 {
			out = append(out, g[strings.LastIndexByte(g, '/')+1:])
		}
	}
	return out
}

// Package sso signs console users in through a company identity system:
// OpenID Connect or plain OAuth 2.0, CAS, or LDAP / Active Directory.
//
// Everything that depends on the company (issuer, client id and secret,
// server addresses, bind account, filters) comes from a YAML file named by
// -auth-config or DBOLLO_AUTH_CONFIG. Any value may use ${VAR} to read an
// environment variable, so secrets can stay out of the file.
package sso

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Provider types.
const (
	TypeOIDC   = "oidc"
	TypeOAuth2 = "oauth2"
	TypeCAS    = "cas"
	TypeLDAP   = "ldap"
)

// Password login modes for the built-in accounts.
const (
	PasswordAll    = "all"    // everyone with a local account
	PasswordAdmins = "admins" // only administrators: an emergency way in
	PasswordOff    = "off"    // no password login at all
)

// Config is the whole auth configuration.
type Config struct {
	// PublicURL is the address users open the console at, such as
	// https://dbollo.example.com. Callback, CAS service and post-logout
	// addresses are built from it. It is required as soon as an OIDC,
	// OAuth2 or CAS provider is configured: built from the request's Host
	// or X-Forwarded-* headers, anyone could point the callback at their
	// own site and replay the ticket or code it receives.
	PublicURL string `yaml:"publicUrl"`
	// PasswordLogin says who may still sign in with a Dbollo password.
	PasswordLogin string     `yaml:"passwordLogin"`
	Providers     []Provider `yaml:"providers"`
}

// Provider is one identity system.
type Provider struct {
	ID   string `yaml:"id"`   // short name used in URLs, e.g. corp
	Type string `yaml:"type"` // oidc, oauth2, cas or ldap
	Name string `yaml:"name"` // button label, e.g. 公司账号

	// OIDC / OAuth 2.0
	Issuer       string   `yaml:"issuer"`       // OIDC: discovery at {issuer}/.well-known/openid-configuration
	ClientID     string   `yaml:"clientId"`     //
	ClientSecret string   `yaml:"clientSecret"` // empty for a public client (PKCE only)
	RedirectURL  string   `yaml:"redirectUrl"`  // default {publicUrl}/api/auth/{id}/callback
	Scopes       []string `yaml:"scopes"`       // OIDC default: openid profile email
	AuthURL      string   `yaml:"authUrl"`      // OAuth2 (and OIDC override)
	TokenURL     string   `yaml:"tokenUrl"`     //
	UserInfoURL  string   `yaml:"userInfoUrl"`  // OAuth2: required; OIDC: optional extra claims
	LogoutURL    string   `yaml:"logoutUrl"`    // OIDC default: end_session_endpoint; OAuth2: none
	// AuthStyle is how the client secret goes to the token endpoint:
	// auto (default), header (HTTP Basic) or params (form fields).
	AuthStyle string `yaml:"authStyle"`

	// CAS
	ServerURL  string `yaml:"serverUrl"`  // e.g. https://cas.example.com/cas
	ServiceURL string `yaml:"serviceUrl"` // default {publicUrl}/api/auth/{id}/callback
	// CASVersion is the validation protocol: 3 (default, /p3/serviceValidate,
	// returns attributes) or 2 (/serviceValidate).
	CASVersion int `yaml:"casVersion"`

	// LDAP
	URL                string        `yaml:"url"`      // ldap://host:389 or ldaps://host:636
	StartTLS           bool          `yaml:"startTLS"` // upgrade ldap:// with StartTLS
	InsecureSkipVerify bool          `yaml:"insecureSkipVerify"`
	CAFile             string        `yaml:"caFile"`       // PEM bundle to trust instead of the system roots
	BindDN             string        `yaml:"bindDN"`       // service account; empty for anonymous search
	BindPassword       string        `yaml:"bindPassword"` //
	BaseDN             string        `yaml:"baseDN"`       // where users live
	UserFilter         string        `yaml:"userFilter"`   // default (uid={username}); AD: (sAMAccountName={username})
	GroupBaseDN        string        `yaml:"groupBaseDN"`  // search groups here (optional)
	GroupFilter        string        `yaml:"groupFilter"`  // default (|(member={dn})(uniqueMember={dn})(memberUid={username}))
	GroupNameAttribute string        `yaml:"groupNameAttribute"`
	Timeout            time.Duration `yaml:"timeout"` // default 10s

	// Claims (OIDC / OAuth2) or attributes (CAS / LDAP) to read. Nested
	// claims use dots, e.g. realm_access.roles.
	UsernameAttribute string `yaml:"usernameAttribute"`
	DisplayAttribute  string `yaml:"displayAttribute"`
	GroupsAttribute   string `yaml:"groupsAttribute"`
	// KeepUsernameCase keeps the user name as the identity system sends it.
	// By default it is lower-cased, so Alice and alice are one account.
	KeepUsernameCase bool `yaml:"keepUsernameCase"`

	// AutoCreate creates a Dbollo account on first sign-in (default true).
	// When false, an administrator must create the user first.
	AutoCreate *bool `yaml:"autoCreate"`
	// LinkLocalUsers lets a sign-in take over an existing password account
	// with the same name. Off by default: otherwise anyone named "admin"
	// in the identity system would become Dbollo's admin.
	LinkLocalUsers bool `yaml:"linkLocalUsers"`
	// LinkProviders lists other providers (by id) whose accounts a sign-in
	// here may use when the user name is the same. Off by default: a user
	// name only means one person within one identity system, and anyone
	// who can pick their name in a second one (a self-service OAuth2 site,
	// an editable nickname) would otherwise take over the account, admin
	// flag included.
	LinkProviders []string `yaml:"linkProviders"`
	// ShortGroupNames also matches groups by their short name: the first
	// value of a DN (cn=ops,ou=x,dc=y matches "ops") and the last part of a
	// path (/dept/ops matches "ops"). Off by default: then any group of that
	// name, wherever it sits, would count, and on systems where people may
	// create groups (Keycloak subgroups, delegated AD OUs) anyone could make
	// themselves a Dbollo admin. Write group names in full instead.
	ShortGroupNames bool `yaml:"shortGroupNames"`
	// AllowUnverifiedEmail lets an OIDC sign-in use the email claim as the
	// user name when the identity system does not say it is verified
	// (email_verified). Off by default: many systems let people type any
	// address, including a colleague's.
	AllowUnverifiedEmail bool `yaml:"allowUnverifiedEmail"`
	// AllowedGroups, when set, admits only members of these groups.
	AllowedGroups []string `yaml:"allowedGroups"`
	// AdminGroups makes members Dbollo administrators. When set, the flag
	// follows the groups on every sign-in (granted and taken away).
	AdminGroups []string `yaml:"adminGroups"`
	// Roles grants app roles from groups. They are synced on every sign-in;
	// roles set by hand in the console are never changed.
	Roles []RoleRule `yaml:"roles"`
	// DefaultRoles are granted to everyone who signs in with this provider.
	DefaultRoles []AppRole `yaml:"defaultRoles"`
}

// RoleRule maps a group to roles on apps.
type RoleRule struct {
	Group string `yaml:"group"`
	App   string `yaml:"app"`  // app id, or * for every app
	Role  string `yaml:"role"` // viewer, editor or owner
}

// AppRole is a role on an app.
type AppRole struct {
	App  string `yaml:"app"`
	Role string `yaml:"role"`
}

var idRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)
var varRe = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// Load reads and checks a config file. ${VAR} is replaced with the
// environment variable VAR; a variable that is not set is an error, so a
// missing secret is caught at start-up and not at the first sign-in.
func Load(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(raw, os.LookupEnv)
}

// Parse is Load for bytes already read; lookup resolves ${VAR}. Variables
// are replaced inside the parsed values, so a secret containing quotes,
// "#" or ": " cannot change the structure of the file.
func Parse(raw []byte, lookup func(string) (string, bool)) (*Config, error) {
	var root yaml.Node
	if err := yaml.Unmarshal(raw, &root); err != nil {
		return nil, fmt.Errorf("auth config: %w", err)
	}
	var missing []string
	var walk func(n *yaml.Node)
	walk = func(n *yaml.Node) {
		if n.Kind == yaml.ScalarNode && strings.Contains(n.Value, "${") {
			n.Value = varRe.ReplaceAllStringFunc(n.Value, func(m string) string {
				name := varRe.FindStringSubmatch(m)[1]
				v, ok := lookup(name)
				if !ok {
					missing = append(missing, name)
				}
				return v
			})
			n.Tag = "" // resolve again: ${PORT} may stand for a number
			n.Style = 0
		}
		for _, c := range n.Content {
			walk(c)
		}
	}
	walk(&root)
	if len(missing) > 0 {
		return nil, fmt.Errorf("auth config: environment variable %s is not set", strings.Join(missing, ", "))
	}
	if err := unknownFields(raw); err != nil {
		return nil, fmt.Errorf("auth config: %w", err)
	}
	var c Config
	if len(root.Content) > 0 {
		if err := root.Decode(&c); err != nil {
			return nil, fmt.Errorf("auth config: %w", err)
		}
	}
	if err := c.check(); err != nil {
		return nil, fmt.Errorf("auth config: %w", err)
	}
	return &c, nil
}

// unknownFields reports misspelt keys such as "clientID", which would
// otherwise be ignored silently. Type errors are left to the real decode,
// which sees the values after ${VAR} is replaced.
func unknownFields(raw []byte) error {
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	var c Config
	err := dec.Decode(&c)
	var te *yaml.TypeError
	if err == nil || errors.Is(err, io.EOF) || !errors.As(err, &te) {
		if err != nil && !errors.Is(err, io.EOF) && te == nil {
			return err
		}
		return nil
	}
	var bad []string
	for _, m := range te.Errors {
		if strings.Contains(m, "not found in type") {
			bad = append(bad, m)
		}
	}
	if len(bad) > 0 {
		return errors.New(strings.Join(bad, "; "))
	}
	return nil
}

var roles = map[string]bool{"viewer": true, "editor": true, "owner": true}

func (c *Config) check() error {
	switch c.PasswordLogin {
	case "":
		c.PasswordLogin = PasswordAll
	case PasswordAll, PasswordAdmins, PasswordOff:
	default:
		return fmt.Errorf("passwordLogin must be all, admins or off")
	}
	if c.PublicURL != "" {
		u, err := url.Parse(c.PublicURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("publicUrl must be an http(s) address")
		}
		c.PublicURL = strings.TrimRight(c.PublicURL, "/")
	}
	seen := map[string]bool{}
	for i := range c.Providers {
		p := &c.Providers[i]
		if !idRe.MatchString(p.ID) {
			return fmt.Errorf("provider %d: id must be lower-case letters, digits, _ or - (up to 32)", i+1)
		}
		if seen[p.ID] {
			return fmt.Errorf("provider %s: duplicate id", p.ID)
		}
		seen[p.ID] = true
		if p.Name == "" {
			p.Name = p.ID
		}
		if err := p.check(); err != nil {
			return fmt.Errorf("provider %s: %w", p.ID, err)
		}
	}
	for _, p := range c.Providers {
		for _, l := range p.LinkProviders {
			if l == p.ID {
				return fmt.Errorf("provider %s: linkProviders names the provider itself", p.ID)
			}
			if !seen[l] {
				return fmt.Errorf("provider %s: linkProviders names %q, which is not a configured provider id", p.ID, l)
			}
		}
	}
	if c.PublicURL == "" {
		for _, p := range c.Providers {
			if p.Type != TypeLDAP {
				return fmt.Errorf("publicUrl is required with %s provider %s: set it to the address people open the console at, e.g. https://dbollo.example.com (callback addresses are never built from request headers)", p.Type, p.ID)
			}
		}
	}
	if c.PasswordLogin == PasswordOff && len(c.Providers) == 0 {
		return fmt.Errorf("passwordLogin is off but no provider is configured: nobody could sign in")
	}
	return nil
}

func (p *Provider) check() error {
	need := func(name, v string) error {
		if strings.TrimSpace(v) == "" {
			return fmt.Errorf("%s is required for type %s", name, p.Type)
		}
		return nil
	}
	isURL := func(name, v string) error {
		if v == "" {
			return nil
		}
		u, err := url.Parse(v)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("%s must be an http(s) address", name)
		}
		return nil
	}
	switch p.Type {
	case TypeOIDC:
		if err := need("issuer", p.Issuer); err != nil {
			return err
		}
		if err := need("clientId", p.ClientID); err != nil {
			return err
		}
		if len(p.Scopes) == 0 {
			p.Scopes = []string{"openid", "profile", "email"}
		}
		def(&p.UsernameAttribute, "preferred_username")
		def(&p.DisplayAttribute, "name")
	case TypeOAuth2:
		for _, f := range [][2]string{{"clientId", p.ClientID}, {"authUrl", p.AuthURL}, {"tokenUrl", p.TokenURL}, {"userInfoUrl", p.UserInfoURL}} {
			if err := need(f[0], f[1]); err != nil {
				return err
			}
		}
		def(&p.UsernameAttribute, "username")
		def(&p.DisplayAttribute, "name")
	case TypeCAS:
		if err := need("serverUrl", p.ServerURL); err != nil {
			return err
		}
		p.ServerURL = strings.TrimRight(p.ServerURL, "/")
		switch p.CASVersion {
		case 0:
			p.CASVersion = 3
		case 2, 3:
		default:
			return fmt.Errorf("casVersion must be 2 or 3")
		}
		def(&p.DisplayAttribute, "cn")
	case TypeLDAP:
		if err := need("url", p.URL); err != nil {
			return err
		}
		u, err := url.Parse(p.URL)
		if err != nil || (u.Scheme != "ldap" && u.Scheme != "ldaps") || u.Host == "" {
			return fmt.Errorf("url must be ldap://host:port or ldaps://host:port")
		}
		if u.Scheme == "ldaps" && p.StartTLS {
			return fmt.Errorf("startTLS is for ldap:// addresses; ldaps:// is already encrypted")
		}
		if err := need("baseDN", p.BaseDN); err != nil {
			return err
		}
		if (p.BindDN == "") != (p.BindPassword == "") {
			return fmt.Errorf("bindDN and bindPassword go together")
		}
		def(&p.UserFilter, "(uid={username})")
		if !strings.Contains(p.UserFilter, "{username}") {
			return fmt.Errorf("userFilter must contain {username}")
		}
		def(&p.GroupFilter, "(|(member={dn})(uniqueMember={dn})(memberUid={username}))")
		def(&p.GroupNameAttribute, "cn")
		def(&p.DisplayAttribute, "cn")
		if p.Timeout <= 0 {
			p.Timeout = 10 * time.Second
		}
	case "":
		return fmt.Errorf("type is required (oidc, oauth2, cas or ldap)")
	default:
		return fmt.Errorf("unknown type %q (oidc, oauth2, cas or ldap)", p.Type)
	}
	for _, f := range [][2]string{{"issuer", p.Issuer}, {"redirectUrl", p.RedirectURL}, {"authUrl", p.AuthURL}, {"tokenUrl", p.TokenURL},
		{"userInfoUrl", p.UserInfoURL}, {"logoutUrl", p.LogoutURL}, {"serverUrl", p.ServerURL}, {"serviceUrl", p.ServiceURL}} {
		if err := isURL(f[0], f[1]); err != nil {
			return err
		}
	}
	switch p.AuthStyle {
	case "", "auto", "header", "params":
	default:
		return fmt.Errorf("authStyle must be auto, header or params")
	}
	for _, r := range p.Roles {
		if r.Group == "" || r.App == "" || !roles[r.Role] {
			return fmt.Errorf("roles: each rule needs group, app (an app id or *) and role (viewer, editor or owner)")
		}
	}
	for _, r := range p.DefaultRoles {
		if r.App == "" || !roles[r.Role] {
			return fmt.Errorf("defaultRoles: each entry needs app (an app id or *) and role (viewer, editor or owner)")
		}
	}
	if p.AutoCreate == nil {
		t := true
		p.AutoCreate = &t
	}
	return nil
}

func def(v *string, d string) {
	if strings.TrimSpace(*v) == "" {
		*v = d
	}
}

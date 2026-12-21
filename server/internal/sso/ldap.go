package sso

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"

	"github.com/go-ldap/ldap/v3"
)

// ErrBadCredentials is a wrong user name or password, said the same way
// whichever of the two was wrong.
var ErrBadCredentials = errors.New("用户名或密码不正确")

// LDAPLogin checks a user name and password against an LDAP or Active
// Directory provider and returns the account to sign in.
func (m *Manager) LDAPLogin(ctx context.Context, id, username, password string) (*Account, error) {
	p := m.Provider(id)
	if p == nil || p.Type != TypeLDAP {
		return nil, fmt.Errorf("没有这种登录方式：%s", id)
	}
	username = strings.TrimSpace(username)
	// An empty password would be an "unauthenticated bind", which many
	// servers accept for any DN: never send one.
	if username == "" || password == "" {
		return nil, ErrBadCredentials
	}
	ident, err := ldapAuthenticate(ctx, p, username, password)
	if err != nil {
		return nil, err
	}
	return p.Account(*ident)
}

func ldapDial(ctx context.Context, p *Provider) (*ldap.Conn, error) {
	u, _ := url.Parse(p.URL)
	tc := &tls.Config{ServerName: u.Hostname(), InsecureSkipVerify: p.InsecureSkipVerify, MinVersion: tls.VersionTLS12}
	if p.CAFile != "" {
		pem, err := os.ReadFile(p.CAFile)
		if err != nil {
			return nil, fmt.Errorf("读取 LDAP CA 文件失败：%v", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, errors.New("LDAP CA 文件里没有证书")
		}
		tc.RootCAs = pool
	}
	d := &net.Dialer{Timeout: p.Timeout}
	conn, err := ldap.DialURL(p.URL, ldap.DialWithDialer(d), ldap.DialWithTLSConfig(tc))
	if err != nil {
		return nil, fmt.Errorf("连不上 LDAP 服务器：%v", err)
	}
	conn.SetTimeout(p.Timeout)
	if p.StartTLS {
		if err := conn.StartTLS(tc); err != nil {
			conn.Close()
			return nil, fmt.Errorf("LDAP StartTLS 失败：%v", err)
		}
	}
	return conn, nil
}

func ldapAuthenticate(ctx context.Context, p *Provider, username, password string) (*Identity, error) {
	conn, err := ldapDial(ctx, p)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	serviceBind := func() error {
		if p.BindDN == "" {
			return nil // anonymous search
		}
		if err := conn.Bind(p.BindDN, p.BindPassword); err != nil {
			return fmt.Errorf("LDAP 服务账号绑定失败，请检查 bindDN 和 bindPassword：%v", err)
		}
		return nil
	}
	if err := serviceBind(); err != nil {
		return nil, err
	}
	attrs := []string{"dn"}
	for _, a := range []string{p.UsernameAttribute, p.DisplayAttribute, p.GroupsAttribute} {
		if a != "" {
			attrs = append(attrs, a)
		}
	}
	filter := strings.ReplaceAll(p.UserFilter, "{username}", ldap.EscapeFilter(username))
	sr, err := conn.Search(ldap.NewSearchRequest(p.BaseDN, ldap.ScopeWholeSubtree, ldap.NeverDerefAliases, 2, int(p.Timeout.Seconds()), false,
		filter, attrs, nil))
	if err != nil && !ldap.IsErrorWithCode(err, ldap.LDAPResultSizeLimitExceeded) {
		return nil, fmt.Errorf("LDAP 查找用户失败：%v", err)
	}
	if sr == nil || len(sr.Entries) == 0 {
		return nil, ErrBadCredentials
	}
	if len(sr.Entries) > 1 {
		return nil, errors.New("LDAP 里有多个同名用户，请让管理员收紧 userFilter")
	}
	entry := sr.Entries[0]
	if err := conn.Bind(entry.DN, password); err != nil {
		if ldap.IsErrorWithCode(err, ldap.LDAPResultInvalidCredentials) {
			return nil, ErrBadCredentials
		}
		return nil, fmt.Errorf("LDAP 校验密码失败：%v", err)
	}
	name := username
	if p.UsernameAttribute != "" {
		name = entry.GetAttributeValue(p.UsernameAttribute)
	}
	user, err := p.normUser(name)
	if err != nil {
		return nil, err
	}
	id := &Identity{Provider: p.ID, Username: user, Display: entry.GetAttributeValue(p.DisplayAttribute)}
	var groups []string
	if p.GroupsAttribute != "" {
		groups = append(groups, entry.GetAttributeValues(p.GroupsAttribute)...)
	}
	if p.GroupBaseDN != "" {
		// search groups as the service account: users often may not
		if err := serviceBind(); err != nil {
			return nil, err
		}
		gf := strings.NewReplacer("{dn}", ldap.EscapeFilter(entry.DN), "{username}", ldap.EscapeFilter(username)).Replace(p.GroupFilter)
		gr, err := conn.Search(ldap.NewSearchRequest(p.GroupBaseDN, ldap.ScopeWholeSubtree, ldap.NeverDerefAliases, 1000, int(p.Timeout.Seconds()), false,
			gf, []string{p.GroupNameAttribute}, nil))
		if err != nil && !ldap.IsErrorWithCode(err, ldap.LDAPResultSizeLimitExceeded) {
			return nil, fmt.Errorf("LDAP 查找用户组失败：%v", err)
		}
		if gr != nil {
			for _, g := range gr.Entries {
				if v := g.GetAttributeValue(p.GroupNameAttribute); v != "" {
					groups = append(groups, v)
				}
				groups = append(groups, g.DN)
			}
		}
	}
	id.Groups = withShortNames(groups)
	return id, nil
}

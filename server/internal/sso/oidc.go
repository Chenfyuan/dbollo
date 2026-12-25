package sso

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

// oidcProvider serves both OIDC and plain OAuth 2.0 providers.
type oidcProvider struct {
	p          *Provider
	conf       oauth2.Config // RedirectURL is filled per request
	verifier   *oidc.IDTokenVerifier
	userInfo   string
	endSession string
}

// oauth returns the provider, running OIDC discovery the first time. A
// failed discovery is retried on the next sign-in.
func (m *Manager) oauth(ctx context.Context, p *Provider) (*oidcProvider, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if op := m.oidc[p.ID]; op != nil {
		return op, nil
	}
	op := &oidcProvider{p: p, userInfo: p.UserInfoURL, endSession: p.LogoutURL}
	op.conf = oauth2.Config{ClientID: p.ClientID, ClientSecret: p.ClientSecret, Scopes: p.Scopes,
		Endpoint: oauth2.Endpoint{AuthURL: p.AuthURL, TokenURL: p.TokenURL}}
	switch p.AuthStyle {
	case "header":
		op.conf.Endpoint.AuthStyle = oauth2.AuthStyleInHeader
	case "params":
		op.conf.Endpoint.AuthStyle = oauth2.AuthStyleInParams
	}
	if p.Type == TypeOIDC {
		dctx, cancel := context.WithTimeout(oidc.ClientContext(context.WithoutCancel(ctx), m.Client), 15*time.Second)
		defer cancel()
		prov, err := oidc.NewProvider(dctx, p.Issuer)
		if err != nil {
			return nil, fmt.Errorf("连不上身份系统 %s：%v", p.Name, err)
		}
		var extra struct {
			UserInfo   string `json:"userinfo_endpoint"`
			EndSession string `json:"end_session_endpoint"`
		}
		_ = prov.Claims(&extra)
		ep := prov.Endpoint()
		if op.conf.Endpoint.AuthURL == "" {
			op.conf.Endpoint.AuthURL = ep.AuthURL
		}
		if op.conf.Endpoint.TokenURL == "" {
			op.conf.Endpoint.TokenURL = ep.TokenURL
		}
		if op.userInfo == "" {
			op.userInfo = extra.UserInfo
		}
		if op.endSession == "" {
			op.endSession = extra.EndSession
		}
		// go-oidc fetches the signing keys on demand and refreshes them
		// when the IdP rotates its keys.
		op.verifier = prov.VerifierContext(oidc.ClientContext(context.Background(), m.Client), &oidc.Config{ClientID: p.ClientID})
	}
	m.oidc[p.ID] = op
	return op, nil
}

func (op *oidcProvider) authURL(redirect string, st state) string {
	c := op.conf
	c.RedirectURL = redirect
	opts := []oauth2.AuthCodeOption{oauth2.S256ChallengeOption(st.Verifier)}
	if st.Nonce != "" {
		opts = append(opts, oidc.Nonce(st.Nonce))
	}
	return c.AuthCodeURL(st.State, opts...)
}

func (op *oidcProvider) exchange(ctx context.Context, m *Manager, code, redirect string, st *state) (*Identity, string, error) {
	if code == "" {
		return nil, "", errors.New("身份系统没有返回授权码")
	}
	p := op.p
	c := op.conf
	c.RedirectURL = redirect
	ctx, cancel := context.WithTimeout(context.WithValue(ctx, oauth2.HTTPClient, m.Client), 20*time.Second)
	defer cancel()
	tok, err := c.Exchange(ctx, code, oauth2.VerifierOption(st.Verifier))
	if err != nil {
		return nil, "", fmt.Errorf("用授权码换令牌失败：%v", tokenError(err))
	}
	claims := map[string]any{}
	var rawID string
	if p.Type == TypeOIDC {
		rawID, _ = tok.Extra("id_token").(string)
		if rawID == "" {
			return nil, "", errors.New("身份系统没有返回 id_token，请检查 scopes 里是否有 openid")
		}
		idt, err := op.verifier.Verify(oidc.ClientContext(ctx, m.Client), rawID)
		if err != nil {
			return nil, "", fmt.Errorf("id_token 校验失败：%v", err)
		}
		if idt.Nonce != st.Nonce {
			return nil, "", errors.New("id_token 的 nonce 不匹配，请重新登录")
		}
		if err := idt.Claims(&claims); err != nil {
			return nil, "", err
		}
	}
	// OAuth2 always needs userinfo; OIDC asks it for what the ID token
	// lacks (many IdPs leave groups out of the ID token).
	if op.userInfo != "" && (p.Type == TypeOAuth2 || p.UserInfoURL != "" ||
		claim(claims, p.UsernameAttribute) == nil || (p.GroupsAttribute != "" && claim(claims, p.GroupsAttribute) == nil)) {
		info, err := fetchUserInfo(ctx, m.Client, op.userInfo, tok.AccessToken)
		if err != nil {
			if p.Type == TypeOAuth2 {
				return nil, "", err
			}
		} else {
			if p.Type == TypeOIDC {
				// the spec requires userinfo to carry sub, and it must be
				// the ID token's: otherwise the claims may be someone else's
				if s, _ := info["sub"].(string); s == "" || s != claims["sub"] {
					return nil, "", errors.New("userinfo 没有返回 sub，或和 id_token 的不一致")
				}
			}
			for k, v := range info {
				if _, ok := claims[k]; !ok {
					claims[k] = v
				}
			}
		}
	}
	if err := p.checkClaims(claims); err != nil {
		return nil, "", err
	}
	user, err := p.normUser(claimString(claim(claims, p.UsernameAttribute)))
	if err != nil {
		return nil, "", err
	}
	id := &Identity{Provider: p.ID, Username: user, Display: claimString(claim(claims, p.DisplayAttribute))}
	if p.GroupsAttribute != "" {
		id.Groups = p.groups(claimList(claim(claims, p.GroupsAttribute)))
	}
	return id, rawID, nil
}

// checkClaims refuses identities whose user name the person could have
// chosen: an OIDC sign-in without a subject, and an email used as the user
// name that the identity system has not verified (OIDC: email_verified must
// be true; OAuth2: refused only when the server says it is false, since
// most OAuth2 servers send no such field).
func (p *Provider) checkClaims(claims map[string]any) error {
	if p.Type == TypeOIDC && claimString(claims["sub"]) == "" {
		return errors.New("id_token 没有 sub，无法确认是谁")
	}
	if !strings.EqualFold(p.UsernameAttribute, "email") || p.AllowUnverifiedEmail {
		return nil
	}
	v, present := claims["email_verified"]
	verified := v == true || (func() bool { s, ok := v.(string); return ok && strings.EqualFold(s, "true") })()
	if verified || (p.Type == TypeOAuth2 && !present) {
		return nil
	}
	return errors.New("身份系统没有确认这个邮箱属于你（email_verified 不是 true），不能用它作为用户名登录；请联系管理员")
}

func fetchUserInfo(ctx context.Context, c *http.Client, u, token string) (map[string]any, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	res, err := c.Do(req)
	if err != nil {
		return nil, fmt.Errorf("读取用户信息失败：%v", err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("读取用户信息失败：HTTP %d", res.StatusCode)
	}
	info := map[string]any{}
	if err := json.Unmarshal(body, &info); err != nil {
		// some OAuth2 servers wrap the user, e.g. {"data": {...}}; plain
		// JSON objects only
		return nil, fmt.Errorf("用户信息不是 JSON 对象：%v", err)
	}
	return info, nil
}

// tokenError keeps the token endpoint's own message, which says why (bad
// secret, wrong redirect address), without dumping the whole response.
func tokenError(err error) string {
	var re *oauth2.RetrieveError
	if errors.As(err, &re) {
		if re.ErrorCode != "" {
			if re.ErrorDescription != "" {
				return re.ErrorCode + ": " + re.ErrorDescription
			}
			return re.ErrorCode
		}
		if re.Response != nil {
			return fmt.Sprintf("HTTP %d", re.Response.StatusCode)
		}
	}
	return strings.TrimSpace(err.Error())
}

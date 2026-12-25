package sso

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// casValidate checks a service ticket with the CAS server.
func (m *Manager) casValidate(ctx context.Context, p *Provider, ticket, service string) (*Identity, error) {
	if ticket == "" {
		return nil, errors.New("CAS 没有返回票据（ticket）")
	}
	path := "/p3/serviceValidate"
	if p.CASVersion == 2 {
		path = "/serviceValidate"
	}
	u := p.ServerURL + path + "?" + url.Values{"service": {service}, "ticket": {ticket}}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	res, err := m.Client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("连不上 CAS 服务器：%v", err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("CAS 票据校验失败：HTTP %d", res.StatusCode)
	}
	user, attrs, err := parseCAS(body)
	if err != nil {
		return nil, err
	}
	if p.UsernameAttribute != "" {
		if v := attrs[strings.ToLower(p.UsernameAttribute)]; len(v) > 0 {
			user = v[0]
		} else {
			user = ""
		}
	}
	name, err := p.normUser(user)
	if err != nil {
		return nil, err
	}
	id := &Identity{Provider: p.ID, Username: name}
	if v := attrs[strings.ToLower(p.DisplayAttribute)]; len(v) > 0 {
		id.Display = v[0]
	}
	if p.GroupsAttribute != "" {
		var groups []any
		for _, g := range attrs[strings.ToLower(p.GroupsAttribute)] {
			groups = append(groups, g)
		}
		id.Groups = p.groups(claimList(groups))
	}
	return id, nil
}

// parseCAS reads a CAS 2/3 serviceResponse: the user and the attributes
// (names lower-cased, each possibly repeated).
func parseCAS(body []byte) (string, map[string][]string, error) {
	dec := xml.NewDecoder(strings.NewReader(string(body)))
	var user string
	attrs := map[string][]string{}
	var path []string
	var text strings.Builder
	ok := false
	var failure, failCode string
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", nil, fmt.Errorf("CAS 返回的内容无法解析：%v", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			path = append(path, t.Name.Local)
			text.Reset()
			if t.Name.Local == "authenticationSuccess" {
				ok = true
			}
			if t.Name.Local == "authenticationFailure" {
				for _, a := range t.Attr {
					if a.Name.Local == "code" {
						failCode = a.Value
					}
				}
			}
		case xml.CharData:
			text.Write(t)
		case xml.EndElement:
			v := strings.TrimSpace(text.String())
			n := len(path)
			switch {
			case t.Name.Local == "user" && n >= 2 && path[n-2] == "authenticationSuccess":
				user = v
			case n >= 2 && path[n-2] == "attributes":
				attrs[strings.ToLower(t.Name.Local)] = append(attrs[strings.ToLower(t.Name.Local)], v)
			case t.Name.Local == "authenticationFailure":
				failure = v
			}
			path = path[:n-1]
			text.Reset()
		}
	}
	if !ok {
		if failCode != "" || failure != "" {
			return "", nil, fmt.Errorf("CAS 票据校验失败：%s %s", failCode, failure)
		}
		return "", nil, errors.New("CAS 返回的内容不是票据校验结果")
	}
	return user, attrs, nil
}

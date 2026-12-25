package sso

import (
	"context"
	"errors"
	"os"
	"reflect"
	"sort"
	"testing"
)

// TestLDAP runs against the OpenLDAP of deploy/sso-dev (CI starts it):
//
//	DBOLLO_TEST_LDAP_URL=ldap://localhost:3389 go test ./internal/sso -run LDAP
func TestLDAP(t *testing.T) {
	addr := os.Getenv("DBOLLO_TEST_LDAP_URL")
	if addr == "" {
		t.Skip("DBOLLO_TEST_LDAP_URL not set")
	}
	c, err := Parse([]byte(`
providers:
  - id: ldap
    type: ldap
    url: `+addr+`
    bindDN: cn=dbollo,dc=example,dc=org
    bindPassword: dbollo-bind
    baseDN: ou=people,dc=example,dc=org
    groupBaseDN: ou=groups,dc=example,dc=org
    adminGroups: [dbollo-admins]
    allowedGroups: [staff]
    roles:
      - { group: pay-team, app: payment, role: editor }
`), env(nil))
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager(c, nil)
	ctx := context.Background()

	a, err := m.LDAPLogin(ctx, "ldap", "Bob", "bob123")
	if err != nil {
		t.Fatal(err)
	}
	if a.Username != "bob" || a.Display != "Bob Li" || *a.Admin || !reflect.DeepEqual(a.Roles, []AppRole{{"payment", "editor"}}) {
		t.Fatalf("bob: %+v", a)
	}
	a, err = m.LDAPLogin(ctx, "ldap", "alice", "alice123")
	if err != nil || !*a.Admin {
		t.Fatalf("alice: %+v %v", a, err)
	}
	for _, tc := range []struct{ user, pw string }{
		{"bob", "wrong"}, {"bob", ""}, {"nobody", "x"}, {"*", "x"}, {"*)(uid=*", "x"}, {"", "x"},
	} {
		if _, err := m.LDAPLogin(ctx, "ldap", tc.user, tc.pw); !errors.Is(err, ErrBadCredentials) {
			t.Errorf("%q/%q: %v", tc.user, tc.pw, err)
		}
	}
	if _, err := m.LDAPLogin(ctx, "ldap", "carol", "carol123"); !errors.Is(err, ErrDenied) {
		t.Fatalf("carol is not in staff: %v", err)
	}

	// groups are found by searching groupOfNames, by name (groupNameAttribute)
	// and by DN; no short names are derived from the DNs (shortGroupNames off)
	id, err := ldapAuthenticate(ctx, m.Provider("ldap"), "bob", "bob123")
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(id.Groups)
	want := []string{"cn=pay-team,ou=groups,dc=example,dc=org", "cn=staff,ou=groups,dc=example,dc=org", "pay-team", "staff"}
	if !reflect.DeepEqual(id.Groups, want) {
		t.Fatalf("groups: %v", id.Groups)
	}

	bad := c.Providers[0]
	bad.BindPassword = "nope"
	if _, err := ldapAuthenticate(ctx, &bad, "bob", "bob123"); err == nil || errors.Is(err, ErrBadCredentials) {
		t.Fatalf("a wrong service password is a configuration error, not the user's: %v", err)
	}
}

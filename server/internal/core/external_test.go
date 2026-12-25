package core

import (
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Chenfyuan/dbollo/server/internal/testdb"
)

func roleOf(t *testing.T, s *Service, admin *Principal, app, user string) string {
	t.Helper()
	ms, err := s.Members(admin, app)
	must(t, err)
	for _, m := range ms {
		if m.Username == user {
			return m.Role
		}
	}
	return ""
}

func TestExternalLogin(t *testing.T) {
	s, admin := newTestService(t)
	for _, id := range []string{"pay", "orders", "docs"} {
		_, err := s.CreateApp(admin, App{ID: id, Name: id})
		must(t, err)
	}
	yes, no := true, false
	acc := ExternalAccount{Username: "bob@corp.example", Display: "Bob", Source: "corp", AutoCreate: true, Admin: &no,
		Roles: []ExternalRole{{"pay", RoleEditor}, {"*", RoleViewer}, {"ghost", RoleOwner}}}

	// first sign-in creates the account and grants roles
	p, err := s.ExternalLogin(acc)
	must(t, err)
	if p.User != "bob@corp.example" || p.Source != "corp" || p.Admin {
		t.Fatalf("principal: %+v", p)
	}
	for app, want := range map[string]string{"pay": RoleEditor, "orders": RoleViewer, "docs": RoleViewer} {
		if got := roleOf(t, s, admin, app, p.User); got != want {
			t.Fatalf("%s: %q, want %q", app, got, want)
		}
	}
	// no password works for it, and it cannot change one
	if _, err := s.Login(p.User, ""); err == nil {
		t.Fatal("empty password signed in an SSO account")
	}
	if err := s.ChangePassword(p, "x", "abcdefgh1"); err == nil || !strings.Contains(err.Error(), "单点登录") {
		t.Fatalf("change password: %v", err)
	}
	// sessions work like any other
	tok, err := s.IssueSession(p.User, 3600e9)
	must(t, err)
	if sp, err := s.SessionUser(tok); err != nil || sp.Source != "corp" {
		t.Fatalf("session: %+v %v", sp, err)
	}

	// a role set by hand wins; groups change; admin follows the groups
	must(t, s.SetMember(admin, "docs", p.User, RoleOwner))
	acc.Roles = []ExternalRole{{"orders", RoleEditor}}
	acc.Admin = &yes
	acc.Display = "Bob Li"
	p, err = s.ExternalLogin(acc)
	must(t, err)
	if !p.Admin || p.Display != "Bob Li" {
		t.Fatalf("admin and display follow the identity system: %+v", p)
	}
	for app, want := range map[string]string{"pay": "", "orders": RoleEditor, "docs": RoleOwner} {
		if got := roleOf(t, s, admin, app, p.User); got != want {
			t.Fatalf("after sync %s: %q, want %q", app, got, want)
		}
	}
	acc.Admin = nil // no adminGroups configured: leave the flag alone
	p, _ = s.ExternalLogin(acc)
	if !p.Admin {
		t.Fatal("Admin nil must not change the flag")
	}
	// another provider: the same name there is not taken for the same
	// person, unless that provider links to this one (linkProviders)
	acc.Source = "ldap"
	var fe *ForbiddenError
	if _, err := s.ExternalLogin(acc); !errors.As(err, &fe) || !strings.Contains(fe.Msg, "属于身份源 corp") {
		t.Fatalf("other provider: %v", err)
	}
	acc.LinkSources = []string{"corp"}
	p, err = s.ExternalLogin(acc)
	must(t, err)
	if p.Source != "corp" {
		t.Fatalf("linked sign-in moved the account to %q", p.Source)
	}
	acc.Source, acc.LinkSources = "corp", nil

	// never leave an app without an owner
	carol := ExternalAccount{Username: "carol", Source: "corp", AutoCreate: true, Roles: []ExternalRole{{"pay", RoleOwner}}}
	_, err = s.ExternalLogin(carol)
	must(t, err)
	must(t, s.SetMember(admin, "pay", "admin", ""))
	if roleOf(t, s, admin, "pay", "admin") != "" {
		t.Fatal("setup: admin still owns pay")
	}
	carol.Roles = nil
	_, err = s.ExternalLogin(carol)
	must(t, err)
	if roleOf(t, s, admin, "pay", "carol") != RoleOwner {
		t.Fatal("the last owner was removed by sync")
	}

	// audit
	log, err := s.AuditLog(admin, "", 0, 100)
	must(t, err)
	var created, synced bool
	for _, e := range log {
		created = created || (e.Action == "user.sso_create" && e.Actor == "bob@corp.example")
		synced = synced || (e.Action == "member.sso_sync" && e.App == "orders")
	}
	if !created || !synced {
		t.Fatalf("audit: created=%v synced=%v", created, synced)
	}
}

func TestExternalLoginLocalAccounts(t *testing.T) {
	s, admin := newTestService(t)
	addUser(t, s, admin, "alice")
	no := false
	// a password account of the same name is not taken over
	_, err := s.ExternalLogin(ExternalAccount{Username: "alice", Source: "corp", AutoCreate: true})
	var fe *ForbiddenError
	if !errors.As(err, &fe) || !errors.Is(err, ErrForbidden) || !strings.Contains(fe.Msg, "本地账号") {
		t.Fatalf("collision: %v", err)
	}
	// "admin" in the identity system must never become Dbollo's admin
	if _, err := s.ExternalLogin(ExternalAccount{Username: "admin", Source: "corp", AutoCreate: true}); !errors.As(err, &fe) {
		t.Fatalf("admin collision: %v", err)
	}
	// unless linking is turned on; even then, the local admin keeps the flag
	p, err := s.ExternalLogin(ExternalAccount{Username: "admin", Source: "corp", LinkLocal: true, Admin: &no})
	must(t, err)
	if !p.Admin || p.Source != "" {
		t.Fatalf("linked local admin: %+v", p)
	}
	if _, err := s.Login("admin", "admin123"); err != nil {
		t.Fatal("password still works for a linked account")
	}
	// autoCreate off
	if _, err := s.ExternalLogin(ExternalAccount{Username: "newbie", Source: "corp"}); !errors.As(err, &fe) || !strings.Contains(fe.Msg, "开通") {
		t.Fatalf("autoCreate off: %v", err)
	}
	if _, err := s.ExternalLogin(ExternalAccount{Username: "bad name", Source: "corp", AutoCreate: true}); err == nil {
		t.Fatal("bad user name accepted")
	}
}

func TestMigrateSSOColumns(t *testing.T) {
	if testdb.Kind() != "sqlite" {
		s, _ := newTestService(t)
		// the baseline schema already has the columns: the step is a no-op
		must(t, remoteAddColumn(s.DB, "users", "source", "VARCHAR(64) NOT NULL DEFAULT ''"))
		_, err := s.DB.Exec(`CREATE TABLE sso_mig_probe(id INT)`)
		must(t, err)
		t.Cleanup(func() { s.DB.Exec(`DROP TABLE sso_mig_probe`) })
		must(t, remoteAddColumn(s.DB, "sso_mig_probe", "source", "VARCHAR(16) NOT NULL DEFAULT ''"))
		must(t, remoteAddColumn(s.DB, "sso_mig_probe", "source", "VARCHAR(16) NOT NULL DEFAULT ''"))
		_, err = s.DB.Exec(`INSERT INTO sso_mig_probe(id) VALUES(1)`)
		must(t, err)
		var src string
		must(t, s.DB.QueryRow(`SELECT source FROM sso_mig_probe`).Scan(&src))
		return
	}
	// a v1.1 database: users and app_members without source
	path := filepath.Join(t.TempDir(), "old.db")
	raw, err := sql.Open("sqlite", "file:"+path)
	must(t, err)
	for _, q := range []string{
		`CREATE TABLE users(username TEXT PRIMARY KEY, display TEXT NOT NULL DEFAULT '', password_hash TEXT NOT NULL, is_admin INTEGER NOT NULL DEFAULT 0, created_at TEXT NOT NULL)`,
		`CREATE TABLE apps(id TEXT PRIMARY KEY, name TEXT NOT NULL, description TEXT NOT NULL DEFAULT '', owner TEXT NOT NULL, client_auth INTEGER NOT NULL DEFAULT 0, created_at TEXT NOT NULL)`,
		`CREATE TABLE app_members(app_id TEXT NOT NULL REFERENCES apps(id) ON DELETE CASCADE, username TEXT NOT NULL, role TEXT NOT NULL, PRIMARY KEY(app_id, username))`,
		`INSERT INTO users VALUES('old', 'Old', 'x', 0, '2026-01-01')`,
		`INSERT INTO apps VALUES('a', 'A', '', 'old', 0, '2026-01-01')`,
		`INSERT INTO app_members VALUES('a', 'old', 'owner')`,
		`PRAGMA user_version = 1`,
	} {
		_, err := raw.Exec(q)
		must(t, err)
	}
	raw.Close()
	db, err := OpenDB(path)
	must(t, err)
	defer db.Close()
	var v int
	var src, msrc string
	must(t, db.QueryRow(`PRAGMA user_version`).Scan(&v))
	must(t, db.QueryRow(`SELECT source FROM users WHERE username = 'old'`).Scan(&src))
	must(t, db.QueryRow(`SELECT source FROM app_members WHERE username = 'old'`).Scan(&msrc))
	if v != len(migrations) || src != "" || msrc != "" {
		t.Fatalf("version %d, sources %q %q", v, src, msrc)
	}
}

func TestExternalLoginRespectsAccountState(t *testing.T) {
	s, admin := newTestService(t)
	_, err := s.CreateApp(admin, App{ID: "pay", Name: "pay"})
	must(t, err)
	acc := ExternalAccount{Username: "eve@corp.example", Display: "Eve", Source: "corp", AutoCreate: true,
		Roles: []ExternalRole{{"pay", RoleEditor}}}
	_, err = s.ExternalLogin(acc)
	must(t, err)
	must(t, s.SetEnvMember(admin, "pay", "PRO", "eve@corp.example", RoleEditor))

	// admins can't hand a single sign-on account a local password
	if _, err := s.ResetPassword(admin, "eve@corp.example", ResetPasswordInput{}); err == nil {
		t.Fatal("reset the password of a single sign-on account")
	}
	users, _ := s.Users(admin)
	for _, u := range users {
		if u.Username == "eve@corp.example" && u.Source != "corp" {
			t.Fatalf("source not listed: %+v", u)
		}
	}

	must(t, s.SetUserDisabled(admin, "eve@corp.example", true))
	if _, err := s.ExternalLogin(acc); !errors.Is(err, ErrForbidden) || !strings.Contains(err.Error(), "停用") {
		t.Fatalf("disabled account signed in through SSO: %v", err)
	}
	must(t, s.SetUserDisabled(admin, "eve@corp.example", false))
	_, err = s.ExternalLogin(acc)
	must(t, err)

	// group rules that drop the app also drop the environment grant
	_, err = s.ExternalLogin(ExternalAccount{Username: "eve@corp.example", Source: "corp", AutoCreate: true})
	must(t, err)
	_, err = s.ExternalLogin(acc)
	must(t, err)
	eve, _ := s.LoadUser("eve@corp.example")
	if s.RoleIn(eve, "pay", "PRO") != RoleViewer {
		t.Fatal("env grant survived losing the membership")
	}

	// a deleted account is not recreated by the next sign-in
	must(t, s.DeleteUser(admin, "eve@corp.example"))
	if _, err := s.ExternalLogin(acc); !errors.Is(err, ErrForbidden) || !strings.Contains(err.Error(), "删除") {
		t.Fatalf("deleted account came back through SSO: %v", err)
	}
}

package core

import (
	"bytes"
	"context"
	"errors"
	"log"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Chenfyuan/dbollo/server/internal/secure"
	"github.com/Chenfyuan/dbollo/server/internal/testdb"
)

func auditHas(t *testing.T, s *Service, admin *Principal, action, actor string) bool {
	t.Helper()
	entries, err := s.AuditLog(admin, "", 0, 200)
	must(t, err)
	for _, e := range entries {
		if e.Action == action && (actor == "" || e.Actor == actor) {
			return true
		}
	}
	return false
}

func TestDisableAndEnableUser(t *testing.T) {
	s, admin := newTestService(t)
	alice := addUser(t, s, admin, "alice")
	_, err := s.CreateApp(admin, App{ID: "shop"})
	must(t, err)
	must(t, s.SetMember(admin, "shop", "alice", RoleEditor))
	tok, err := s.IssueSession("alice", time.Hour)
	must(t, err)

	if err := s.SetUserDisabled(alice, "admin", true); !errors.Is(err, ErrForbidden) {
		t.Fatalf("a non-admin disabled someone: %v", err)
	}
	if err := s.SetUserDisabled(admin, "admin", true); err == nil {
		t.Fatal("an admin disabled themselves")
	}
	must(t, s.SetUserDisabled(admin, "alice", true))

	if _, err := s.SessionUser(tok); err == nil {
		t.Fatal("a disabled user's session still works")
	}
	_, err = s.Login("alice", "secret123")
	var le *LoginError
	if !errors.As(err, &le) || !strings.Contains(le.Msg, "停用") || !errors.Is(err, ErrForbidden) {
		t.Fatalf("disabled login: %v", err)
	}
	if _, err := s.Login("alice", "wrong-pass"); err == nil || strings.Contains(err.Error(), "停用") {
		t.Fatalf("a wrong password should not reveal that the account is disabled: %v", err)
	}
	if _, err := s.IssueSession("alice", time.Hour); err == nil {
		t.Fatal("issued a session to a disabled user")
	}
	// admins still see the account, others no longer offer it
	all, err := s.Users(admin)
	must(t, err)
	found := false
	for _, u := range all {
		found = found || (u.Username == "alice" && u.Disabled)
	}
	if !found {
		t.Fatalf("admin list: %+v", all)
	}
	bob := addUser(t, s, admin, "bob")
	visible, err := s.Users(bob)
	must(t, err)
	for _, u := range visible {
		if u.Username == "alice" || u.LastLoginAt != "" {
			t.Fatalf("a non-admin sees disabled accounts or account state: %+v", u)
		}
	}
	mem, err := s.Members(admin, "shop")
	must(t, err)
	if len(mem) != 2 || !mem[1].Disabled && !mem[0].Disabled {
		t.Fatalf("membership is kept and marked: %+v", mem)
	}

	must(t, s.SetUserDisabled(admin, "alice", false))
	p, err := s.Login("alice", "secret123")
	must(t, err)
	if s.RoleOf(p, "shop") != RoleEditor {
		t.Fatal("enabling did not restore the membership")
	}
	if !auditHas(t, s, admin, "user.disable", "admin") || !auditHas(t, s, admin, "user.enable", "admin") {
		t.Fatal("not audited")
	}
}

func TestLastActiveAdminIsKept(t *testing.T) {
	s, admin := newTestService(t)
	must(t, s.CreateUser(admin, "ops", "", "secret123", true))
	ops, err := s.Login("ops", "secret123")
	must(t, err)
	must(t, s.SetUserDisabled(ops, "admin", true))
	// a request still in flight from admin (signed in before being
	// disabled) must not take away the only admin left
	var ce *ConflictError
	if err := s.SetUserDisabled(admin, "ops", true); !errors.As(err, &ce) {
		t.Fatalf("disable last admin: %v", err)
	}
	if err := s.DeleteUser(admin, "ops"); !errors.As(err, &ce) {
		t.Fatalf("delete last admin: %v", err)
	}
	if err := s.SetUserDisabled(ops, "ops", true); err == nil {
		t.Fatal("an admin disabled themselves")
	}
}

func TestDeleteUser(t *testing.T) {
	s, admin := newTestService(t)
	alice := addUser(t, s, admin, "alice")
	addUser(t, s, admin, "bob")
	_, err := s.CreateApp(admin, App{ID: "shop"})
	must(t, err)
	must(t, s.SetMember(admin, "shop", "alice", RoleOwner))
	must(t, s.SetMember(admin, "shop", "admin", ""))
	must(t, s.SetMember(admin, "shop", "bob", RoleEditor))
	must(t, s.SetEnvMember(admin, "shop", "PRO", "bob", RoleEditor))
	sc := Scope{"shop", "DEV", "default", "application"}
	must(t, s.SetItem(alice, sc, ItemInput{Key: "k", Value: str("1")}))
	_, err = s.Publish(alice, sc, PublishInput{Title: "v1"})
	must(t, err)

	var ce *ConflictError
	if err := s.DeleteUser(admin, "alice"); !errors.As(err, &ce) || !strings.Contains(ce.Msg, "shop") {
		t.Fatalf("the only owner of shop was deleted: %v", err)
	}
	must(t, s.SetMember(admin, "shop", "bob", RoleOwner))
	tok, _ := s.IssueSession("alice", time.Hour)
	must(t, s.DeleteUser(admin, "alice"))

	if _, err := s.SessionUser(tok); err == nil {
		t.Fatal("a deleted user's session still works")
	}
	if _, err := s.Login("alice", "secret123"); err == nil || strings.Contains(err.Error(), "停用") {
		t.Fatalf("deleted login: %v", err)
	}
	mem, err := s.Members(admin, "shop")
	must(t, err)
	if len(mem) != 1 || mem[0].Username != "bob" {
		t.Fatalf("memberships: %+v", mem)
	}
	users, _ := s.Users(admin)
	for _, u := range users {
		if u.Username == "alice" {
			t.Fatal("deleted users are listed")
		}
	}
	// history keeps the name, and the name cannot go to someone else
	rel, err := s.Releases(admin, sc, 10)
	must(t, err)
	if len(rel) != 1 || rel[0].CreatedBy != "alice" {
		t.Fatalf("releases: %+v", rel)
	}
	if err := s.CreateUser(admin, "alice", "", "secret123", false); !errors.As(err, &ce) || !strings.Contains(ce.Msg, "已删除") {
		t.Fatalf("reused a deleted name: %v", err)
	}
	if err := s.SetMember(admin, "shop", "alice", RoleViewer); err == nil {
		t.Fatal("added a deleted user back to an app")
	}
	if err := s.DeleteUser(admin, "alice"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted twice: %v", err)
	}
	if _, err := s.ResetPassword(admin, "alice", ResetPasswordInput{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("reset a deleted user: %v", err)
	}
	if !auditHas(t, s, admin, "user.delete", "admin") {
		t.Fatal("not audited")
	}
	// the env grant of a removed member goes with the membership
	must(t, s.SetMember(admin, "shop", "admin", RoleOwner))
	must(t, s.SetMember(admin, "shop", "bob", RoleEditor))
	must(t, s.SetEnvMember(admin, "shop", "PRO", "bob", RoleEditor))
	must(t, s.SetMember(admin, "shop", "bob", ""))
	must(t, s.SetMember(admin, "shop", "bob", RoleEditor))
	bob, _ := s.LoadUser("bob")
	if s.RoleIn(bob, "shop", "PRO") != RoleViewer {
		t.Fatal("a removed member's env grant came back")
	}
}

func TestAdminResetsPassword(t *testing.T) {
	s, admin := newTestService(t)
	alice := addUser(t, s, admin, "alice")
	old, _ := s.IssueSession("alice", time.Hour)
	if _, err := s.ResetPassword(alice, "admin", ResetPasswordInput{}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("a non-admin reset a password: %v", err)
	}
	if _, err := s.ResetPassword(admin, "admin", ResetPasswordInput{}); err == nil {
		t.Fatal("an admin reset their own password here")
	}
	var br *BadRequest
	if _, err := s.ResetPassword(admin, "alice", ResetPasswordInput{Password: "admin123"}); !errors.As(err, &br) {
		t.Fatalf("weak password accepted: %v", err)
	}
	pw, err := s.ResetPassword(admin, "alice", ResetPasswordInput{MustChangePassword: true})
	must(t, err)
	if len(pw) != 16 {
		t.Fatalf("generated password %q", pw)
	}
	if _, err := s.SessionUser(old); err == nil {
		t.Fatal("old session survived the reset")
	}
	if _, err := s.Login("alice", "secret123"); err == nil {
		t.Fatal("old password still works")
	}
	p, err := s.Login("alice", pw)
	must(t, err)
	if !p.MustChangePassword {
		t.Fatal("must change flag not set")
	}
	must(t, s.ChangePassword(p, pw, "alice-own-pass"))
	p, err = s.Login("alice", "alice-own-pass")
	must(t, err)
	if p.MustChangePassword {
		t.Fatal("must change flag not cleared")
	}
	// a chosen password, no forced change
	got, err := s.ResetPassword(admin, "alice", ResetPasswordInput{Password: "handed-over-1"})
	must(t, err)
	if got != "" {
		t.Fatal("a chosen password was echoed back")
	}
	p, err = s.Login("alice", "handed-over-1")
	must(t, err)
	if p.MustChangePassword {
		t.Fatal("must change set without asking")
	}
	if !auditHas(t, s, admin, "user.reset_password", "admin") {
		t.Fatal("not audited")
	}
}

func TestLoginLockout(t *testing.T) {
	s, admin := newTestService(t)
	s.opt.LoginMaxFailures = 3
	s.opt.LoginLockout = 10 * time.Minute
	clock := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return clock }
	addUser(t, s, admin, "alice")

	for i := 0; i < 2; i++ {
		if _, err := s.Login("alice", "wrong-pass"); err == nil || strings.Contains(err.Error(), "锁定") {
			t.Fatalf("attempt %d: %v", i+1, err)
		}
	}
	// a success in between resets the count
	_, err := s.Login("alice", "secret123")
	must(t, err)
	for i := 0; i < 2; i++ {
		s.Login("alice", "wrong-pass")
	}
	_, err = s.Login("alice", "wrong-pass")
	var le *LoginError
	if !errors.As(err, &le) || le.RetryAfter != 10*time.Minute || !strings.Contains(le.Msg, "锁定") {
		t.Fatalf("third failure should lock: %v", err)
	}
	// even the right password is refused while locked
	if _, err := s.Login("alice", "secret123"); !errors.As(err, &le) || le.RetryAfter <= 0 {
		t.Fatalf("locked login: %v", err)
	}
	users, _ := s.Users(admin)
	for _, u := range users {
		if u.Username == "alice" && !u.Locked {
			t.Fatal("admins don't see the lock")
		}
	}
	clock = clock.Add(10*time.Minute + time.Second)
	_, err = s.Login("alice", "secret123")
	must(t, err)

	// admins can unlock early, and a reset unlocks too
	for i := 0; i < 3; i++ {
		s.Login("alice", "wrong-pass")
	}
	must(t, s.UnlockUser(admin, "alice"))
	_, err = s.Login("alice", "secret123")
	must(t, err)
	for i := 0; i < 3; i++ {
		s.Login("alice", "wrong-pass")
	}
	_, err = s.ResetPassword(admin, "alice", ResetPasswordInput{Password: "after-reset-1"})
	must(t, err)
	_, err = s.Login("alice", "after-reset-1")
	must(t, err)
	if !auditHas(t, s, admin, "user.lock", "system") || !auditHas(t, s, admin, "user.unlock", "admin") {
		t.Fatal("lock and unlock not audited")
	}

	// unknown names fail the same way and lock nothing
	if _, err := s.Login("nobody", "x"); !errors.Is(err, ErrForbidden) || err.Error() != errBadLogin.Msg {
		t.Fatalf("unknown user: %v", err)
	}
	// locking can be turned off
	s.opt.LoginMaxFailures = -1
	for i := 0; i < 10; i++ {
		s.Login("alice", "wrong-pass")
	}
	_, err = s.Login("alice", "after-reset-1")
	must(t, err)
}

func TestLockoutSettingsFromEnvironment(t *testing.T) {
	s, _ := newTestService(t)
	t.Setenv("DBOLLO_LOGIN_MAX_FAILURES", "7")
	t.Setenv("DBOLLO_LOGIN_LOCK_MINUTES", "30")
	if n, d := s.loginLimits(); n != 7 || d != 30*time.Minute {
		t.Fatalf("limits %d %v", n, d)
	}
	t.Setenv("DBOLLO_LOGIN_MAX_FAILURES", "0")
	if n, _ := s.loginLimits(); n != 0 {
		t.Fatal("0 should turn locking off")
	}
	t.Setenv("DBOLLO_LOGIN_MAX_FAILURES", "oops")
	if n, _ := s.loginLimits(); n != defaultLoginMaxFailures {
		t.Fatal("bad value should fall back to the default")
	}
}

func newBareService(t *testing.T, dsn string, opt Options) (*Service, *DB) {
	t.Helper()
	db, err := Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	c, _ := secure.NewCipher(key)
	s, err := NewWithOptions(db, c, opt)
	if err != nil {
		t.Fatal(err)
	}
	return s, db
}

func TestFirstAdminPassword(t *testing.T) {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	t.Setenv("DBOLLO_ADMIN_PASSWORD", "")

	// no password given: a one-time password is generated and logged
	s, db := newBareService(t, testdb.DSN(t), Options{})
	m := regexp.MustCompile(`one-time password:\s+(\S+)`).FindStringSubmatch(buf.String())
	if m == nil {
		t.Fatalf("no password in the log:\n%s", buf.String())
	}
	if _, err := s.Login("admin", DefaultAdminPassword); err == nil {
		t.Fatal("admin123 works on a new install")
	}
	p, err := s.Login("admin", m[1])
	must(t, err)
	if !p.MustChangePassword {
		t.Fatal("a generated password must be changed")
	}
	s.Close(context.Background())
	db.Close()

	// -demo keeps the well-known password
	s, db = newBareService(t, testdb.DSN(t), Options{DemoAdmin: true})
	p, err = s.Login("admin", DefaultAdminPassword)
	must(t, err)
	if p.MustChangePassword {
		t.Fatal("demo admin asked to change password")
	}
	s.Close(context.Background())
	db.Close()

	// DBOLLO_ADMIN_PASSWORD is used as given
	t.Setenv("DBOLLO_ADMIN_PASSWORD", "from-env-pass")
	s, db = newBareService(t, testdb.DSN(t), Options{})
	p, err = s.Login("admin", "from-env-pass")
	must(t, err)
	if p.MustChangePassword {
		t.Fatal("env password should not need a change")
	}
	s.Close(context.Background())
	db.Close()
}

func TestOldDefaultPasswordMustBeChanged(t *testing.T) {
	dsn := testdb.DSN(t)
	// an install made by an older version: admin / admin123
	t.Setenv("DBOLLO_ADMIN_PASSWORD", DefaultAdminPassword)
	s, db := newBareService(t, dsn, Options{})
	s.Close(context.Background())
	db.Close()

	t.Setenv("DBOLLO_ADMIN_PASSWORD", "")
	s, db = newBareService(t, dsn, Options{})
	defer db.Close()
	defer s.Close(context.Background())
	p, err := s.Login("admin", DefaultAdminPassword)
	must(t, err)
	if !p.MustChangePassword {
		t.Fatal("admin123 left in place without asking for a change")
	}
	must(t, s.ChangePassword(p, DefaultAdminPassword, "a-real-password"))
	p, err = s.Login("admin", "a-real-password")
	must(t, err)
	if p.MustChangePassword {
		t.Fatal("flag not cleared")
	}
}

func TestOfflineReset(t *testing.T) {
	s, admin := newTestService(t)
	addUser(t, s, admin, "alice")
	must(t, s.SetUserDisabled(admin, "alice", true))
	must(t, ResetPasswordOffline(s.DB, "alice", "offline-pass-1"))
	p, err := s.Login("alice", "offline-pass-1")
	must(t, err)
	if !p.MustChangePassword {
		t.Fatal("offline reset should ask for a change")
	}
	if err := ResetPasswordOffline(s.DB, "ghost", "offline-pass-1"); err == nil {
		t.Fatal("reset a missing user")
	}
	if err := ResetPasswordOffline(s.DB, "alice", "short"); err == nil {
		t.Fatal("weak password accepted")
	}
	if !auditHas(t, s, admin, "user.reset_password", "cli") {
		t.Fatal("not audited")
	}
}

func TestCreateUserGeneratesPassword(t *testing.T) {
	s, admin := newTestService(t)
	pw, err := s.CreateUserWith(admin, NewUserInput{Username: "newbie"})
	must(t, err)
	p, err := s.Login("newbie", pw)
	must(t, err)
	if !p.MustChangePassword {
		t.Fatal("a generated first password must be changed")
	}
	pw, err = s.CreateUserWith(admin, NewUserInput{Username: "chosen", Password: "chosen-pass-1", MustChangePassword: true})
	must(t, err)
	if pw != "" {
		t.Fatal("a chosen password was echoed")
	}
	p, _ = s.Login("chosen", "chosen-pass-1")
	if p == nil || !p.MustChangePassword {
		t.Fatal("must change not kept")
	}
	if err := s.CreateUser(admin, "weak", "", "Password", false); err == nil {
		t.Fatal("common password accepted")
	}
}

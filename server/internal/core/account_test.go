package core

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestChangePasswordRules(t *testing.T) {
	s, admin := newTestService(t)
	alice := addUser(t, s, admin, "alice")
	cases := []struct{ old, new, want string }{
		{"", "newpass123", "请输入当前密码"},
		{"wrong-pass", "newpass123", "当前密码不正确"},
		{"secret123", "secret123", "不能和当前密码相同"},
		{"secret123", "short", "至少 8 位"},
		{"secret123", strings.Repeat("长", 25), "最多 72 个字节"},
		{"secret123", " padded-pass ", "首尾不能有空格"},
	}
	for _, c := range cases {
		err := s.ChangePassword(alice, c.old, c.new)
		var br *BadRequest
		if !errors.As(err, &br) || !strings.Contains(br.Msg, c.want) {
			t.Fatalf("ChangePassword(%q, %q) = %v, want %q", c.old, c.new, err, c.want)
		}
	}
	// same as the user name, in any case
	must(t, s.CreateUser(admin, "longname1", "", "secret123", false))
	ln, _ := s.Login("longname1", "secret123")
	var br *BadRequest
	if err := s.ChangePassword(ln, "secret123", "LongName1"); !errors.As(err, &br) || !strings.Contains(br.Msg, "用户名") {
		t.Fatalf("password equal to user name: %v", err)
	}
	if err := s.CreateUser(admin, "bob12345", "", "bob12345", false); !errors.As(err, &br) {
		t.Fatalf("CreateUser should apply the same rules, got %v", err)
	}
	// nothing above changed the password
	if _, err := s.Login("alice", "secret123"); err != nil {
		t.Fatal("a rejected change altered the password")
	}

	must(t, s.ChangePassword(alice, "secret123", "brand-new-pass"))
	if _, err := s.Login("alice", "secret123"); err == nil {
		t.Fatal("old password still works")
	}
	if _, err := s.Login("alice", "brand-new-pass"); err != nil {
		t.Fatal("new password does not work")
	}
	log, err := s.AuditLog(admin, "", 0, 20)
	must(t, err)
	found := false
	for _, e := range log {
		found = found || (e.Action == "user.password" && e.Actor == "alice")
	}
	if !found {
		t.Fatal("password change not audited")
	}
}

func TestChangePasswordEndsOtherSessions(t *testing.T) {
	s, admin := newTestService(t)
	alice := addUser(t, s, admin, "alice")
	bob := addUser(t, s, admin, "bob")
	laptop, err := s.IssueSession("alice", time.Hour)
	must(t, err)
	phone, err := s.IssueSession("alice", time.Hour)
	must(t, err)
	bobs, err := s.IssueSession("bob", time.Hour)
	must(t, err)
	if p, err := s.SessionUser(laptop); err != nil || p.User != "alice" || p.Admin {
		t.Fatalf("fresh session: %+v %v", p, err)
	}

	must(t, s.ChangePassword(alice, "secret123", "brand-new-pass"))
	for name, tok := range map[string]string{"laptop": laptop, "phone": phone} {
		if _, err := s.SessionUser(tok); !errors.Is(err, ErrForbidden) {
			t.Fatalf("%s session survived the password change: %v", name, err)
		}
	}
	if p, err := s.SessionUser(bobs); err != nil || p.User != bob.User {
		t.Fatalf("another user's session ended: %v", err)
	}
	again, err := s.IssueSession("alice", time.Hour)
	must(t, err)
	if _, err := s.SessionUser(again); err != nil {
		t.Fatalf("session issued after the change: %v", err)
	}
	// unknown user and garbage
	if _, err := s.IssueSession("nobody", time.Hour); err == nil {
		t.Fatal("session for an unknown user")
	}
	if _, err := s.SessionUser("x.y.z.w"); err == nil {
		t.Fatal("garbage session accepted")
	}
}

func TestChangePasswordRejectsTokens(t *testing.T) {
	s, admin := newTestService(t)
	_, err := s.CreateApp(admin, App{ID: "cart"})
	must(t, err)
	tok, err := s.CreateToken(admin, "cart", "ci", ScopeOpenWrite, "")
	must(t, err)
	p, err := s.TokenPrincipal(tok.Secret)
	must(t, err)
	if err := s.ChangePassword(p, "x", "brand-new-pass"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("token changed a password: %v", err)
	}
}

func TestCheckPasswordCountsCharacters(t *testing.T) {
	cases := map[string]bool{
		"密码密码密码密码":              true,  // 8 characters, 24 bytes
		"密码密码":                  false, // 12 bytes but only 4 characters
		strings.Repeat("密", 24): true,  // 72 bytes
		strings.Repeat("密", 25): false, // 75 bytes, over bcrypt's limit
	}
	for pw, ok := range cases {
		if err := checkPassword("alice", pw); (err == nil) != ok {
			t.Errorf("checkPassword(%q) = %v, want ok=%v", pw, err, ok)
		}
	}
}

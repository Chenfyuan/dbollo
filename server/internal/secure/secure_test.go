package secure

import (
	"strings"
	"testing"
	"time"
)

func TestCipherSessionTokens(t *testing.T) {
	dir := t.TempDir()
	k1, err := LoadOrCreateKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	k2, _ := LoadOrCreateKey(dir)
	if string(k1) != string(k2) {
		t.Fatal("key not persisted")
	}
	c, _ := NewCipher(k1)
	e1, _ := c.Encrypt("hunter2")
	e2, _ := c.Encrypt("hunter2")
	if e1 == e2 || !IsEncrypted(e1) || strings.Contains(e1, "hunter2") {
		t.Fatal("encryption must be randomized and opaque")
	}
	if p, _ := c.Decrypt(e1); p != "hunter2" {
		t.Fatal("decrypt")
	}
	if again, _ := c.Encrypt(e1); again != e1 {
		t.Fatal("double encryption")
	}
	if _, err := c.Decrypt(e1[:len(e1)-4] + "AAAA"); err == nil {
		t.Fatal("tampered ciphertext accepted")
	}
	other, _ := NewCipher(make([]byte, 32))
	if _, err := other.Decrypt(e1); err == nil {
		t.Fatal("wrong key accepted")
	}
	tok := c.SignSession("alice", time.Hour)
	if u, ok := c.VerifySession(tok); !ok || u != "alice" {
		t.Fatal("session")
	}
	if _, ok := c.VerifySession(tok + "x"); ok {
		t.Fatal("tampered session")
	}
	if _, ok := c.VerifySession(c.SignSession("bob", -time.Second)); ok {
		t.Fatal("expired session")
	}
	h, _ := HashPassword("pw")
	if !CheckPassword(h, "pw") || CheckPassword(h, "nope") {
		t.Fatal("password")
	}
	tk, prefix, hash := NewAPIToken()
	if !strings.HasPrefix(tk, "dbk_") || !strings.HasPrefix(tk, prefix) || HashToken(tk) != hash {
		t.Fatal("api token")
	}
}

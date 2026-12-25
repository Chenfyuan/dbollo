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
	// text that looks sealed is sealed again, never passed through: it
	// opens to the text that was given, not to what it once sealed
	if again, _ := c.Encrypt(e1); again == e1 {
		t.Fatal("sealed-looking input passed through unsealed")
	} else if p, _ := c.Decrypt(again); p != e1 {
		t.Fatalf("re-sealed value opens to %q", p)
	}
	if _, err := c.Decrypt(e1[:len(e1)-4] + "AAAA"); err == nil {
		t.Fatal("tampered ciphertext accepted")
	}
	other, _ := NewCipher(make([]byte, 32))
	if _, err := other.Decrypt(e1); err == nil {
		t.Fatal("wrong key accepted")
	}
	stamp := c.SessionStamp("$2a$10$hash")
	tok := c.SignSession("alice", stamp, time.Hour)
	if u, st, ok := c.VerifySession(tok); !ok || u != "alice" || st != stamp {
		t.Fatal("session")
	}
	if _, _, ok := c.VerifySession(tok + "x"); ok {
		t.Fatal("tampered session")
	}
	if _, _, ok := c.VerifySession(strings.Replace(tok, stamp, c.SessionStamp("other"), 1)); ok {
		t.Fatal("session with a swapped stamp accepted")
	}
	if _, _, ok := c.VerifySession(c.SignSession("bob", stamp, -time.Second)); ok {
		t.Fatal("expired session")
	}
	if c.SessionStamp("a") == c.SessionStamp("b") || other.SessionStamp("a") == c.SessionStamp("a") {
		t.Fatal("stamps must depend on the hash and the key")
	}
	// tokens signed before stamps existed ("user.exp.mac") no longer verify
	parts := strings.Split(tok, ".")
	legacy := parts[0] + "." + parts[1]
	if _, _, ok := c.VerifySession(legacy + "." + mac(c.set.Load().keys[0].signKey, legacy)); ok {
		t.Fatal("legacy session accepted")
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

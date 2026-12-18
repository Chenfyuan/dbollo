// Package secure holds the crypto helpers: secret encryption at rest,
// password hashing, signed session tokens and API token generation.
package secure

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const encPrefix = "enc:v1:"

// Cipher encrypts secret configuration values with AES-256-GCM.
type Cipher struct {
	aead    cipher.AEAD
	signKey []byte
}

// LoadOrCreateKey returns a 32 byte master key. It prefers the hex encoded
// DBOLLO_MASTER_KEY environment variable and otherwise keeps a key file
// next to the database so that restarts keep secrets readable.
func LoadOrCreateKey(dataDir string) ([]byte, error) {
	if v := strings.TrimSpace(os.Getenv("DBOLLO_MASTER_KEY")); v != "" {
		k, err := hex.DecodeString(v)
		if err != nil || len(k) != 32 {
			return nil, errors.New("DBOLLO_MASTER_KEY must be 64 hex characters (32 bytes)")
		}
		return k, nil
	}
	path := filepath.Join(dataDir, "master.key")
	if b, err := os.ReadFile(path); err == nil {
		k, err := hex.DecodeString(strings.TrimSpace(string(b)))
		if err != nil || len(k) != 32 {
			return nil, fmt.Errorf("invalid key file %s", path)
		}
		return k, nil
	}
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, []byte(hex.EncodeToString(k)), 0o600); err != nil {
		return nil, err
	}
	return k, nil
}

// LoadKeyFile reads a hex encoded 32 byte master key from a file, e.g. a
// mounted Kubernetes secret shared by every replica.
func LoadKeyFile(path string) ([]byte, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	k, err := hex.DecodeString(strings.TrimSpace(string(b)))
	if err != nil || len(k) != 32 {
		return nil, fmt.Errorf("invalid key file %s: want 64 hex characters", path)
	}
	return k, nil
}

// KeyCheck is a fingerprint of the master key that reveals nothing about
// it. Replicas compare it to make sure they all use the same key.
func (c *Cipher) KeyCheck() string {
	m := hmac.New(sha256.New, c.signKey)
	m.Write([]byte("dbollo-key-check"))
	return hex.EncodeToString(m.Sum(nil))[:32]
}

// NewCipher builds a cipher from a 32 byte master key. The session signing
// key is derived from the same master key so only one secret has to be kept.
func NewCipher(key []byte) (*Cipher, error) {
	if len(key) != 32 {
		return nil, errors.New("master key must be 32 bytes")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	m := hmac.New(sha256.New, key)
	m.Write([]byte("dbollo-session-signing"))
	return &Cipher{aead: aead, signKey: m.Sum(nil)}, nil
}

// IsEncrypted reports whether v carries the encryption envelope.
func IsEncrypted(v string) bool { return strings.HasPrefix(v, encPrefix) }

// Encrypt seals plain text. Already encrypted values are returned unchanged.
func (c *Cipher) Encrypt(plain string) (string, error) {
	if IsEncrypted(plain) {
		return plain, nil
	}
	nonce := make([]byte, c.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	out := c.aead.Seal(nonce, nonce, []byte(plain), nil)
	return encPrefix + base64.StdEncoding.EncodeToString(out), nil
}

// Decrypt opens a value produced by Encrypt. Plain values pass through.
func (c *Cipher) Decrypt(v string) (string, error) {
	if !IsEncrypted(v) {
		return v, nil
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(v, encPrefix))
	if err != nil {
		return "", err
	}
	ns := c.aead.NonceSize()
	if len(raw) < ns {
		return "", errors.New("ciphertext too short")
	}
	pt, err := c.aead.Open(nil, raw[:ns], raw[ns:], nil)
	if err != nil {
		return "", errors.New("decrypt failed: wrong master key or corrupted value")
	}
	return string(pt), nil
}

// HashPassword hashes a password with bcrypt.
func HashPassword(p string) (string, error) {
	h, err := bcrypt.GenerateFromPassword([]byte(p), bcrypt.DefaultCost)
	return string(h), err
}

// CheckPassword compares a bcrypt hash with a password.
func CheckPassword(hash, p string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(p)) == nil
}

// SignSession returns "user.expiry.stamp.mac". The stamp ties the session
// to the user's current password (see SessionStamp): changing the password
// changes the stamp, which ends every session signed with the old one.
func (c *Cipher) SignSession(user, stamp string, ttl time.Duration) string {
	exp := strconv.FormatInt(time.Now().Add(ttl).Unix(), 10)
	payload := base64.RawURLEncoding.EncodeToString([]byte(user)) + "." + exp + "." + stamp
	m := hmac.New(sha256.New, c.signKey)
	m.Write([]byte(payload))
	return payload + "." + base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// VerifySession validates a session token and returns its user name and
// stamp. Tokens from versions without a stamp are rejected.
func (c *Cipher) VerifySession(tok string) (user, stamp string, ok bool) {
	parts := strings.Split(tok, ".")
	if len(parts) != 4 {
		return "", "", false
	}
	payload := parts[0] + "." + parts[1] + "." + parts[2]
	m := hmac.New(sha256.New, c.signKey)
	m.Write([]byte(payload))
	want := base64.RawURLEncoding.EncodeToString(m.Sum(nil))
	if !hmac.Equal([]byte(want), []byte(parts[3])) {
		return "", "", false
	}
	exp, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || time.Now().Unix() > exp {
		return "", "", false
	}
	u, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return "", "", false
	}
	return string(u), parts[2], true
}

// SessionStamp derives a short session stamp from a password hash. It is
// keyed, so a stamp says nothing about the hash, and it changes whenever
// the hash does (bcrypt salts every hash, even of the same password).
func (c *Cipher) SessionStamp(passwordHash string) string {
	m := hmac.New(sha256.New, c.signKey)
	m.Write([]byte("session-stamp\x00" + passwordHash))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil)[:12])
}

// NewAPIToken returns a fresh token, its display prefix and its SHA-256 hash.
func NewAPIToken() (token, prefix, hash string) {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	token = "dbk_" + hex.EncodeToString(b)
	return token, token[:12], HashToken(token)
}

// HashToken hashes an API token for storage and lookup.
func HashToken(t string) string {
	s := sha256.Sum256([]byte(t))
	return hex.EncodeToString(s[:])
}

// RandomHex returns n random bytes hex encoded.
func RandomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// HMACHex signs body with secret (used for webhook signatures).
func HMACHex(secret string, body []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write(body)
	return hex.EncodeToString(m.Sum(nil))
}

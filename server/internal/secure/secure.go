// Package secure holds the crypto helpers: secret encryption at rest,
// password hashing, signed session tokens and API token generation.
package secure

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"

	"golang.org/x/crypto/bcrypt"
)

// HashPassword hashes a password with bcrypt.
func HashPassword(p string) (string, error) {
	h, err := bcrypt.GenerateFromPassword([]byte(p), bcrypt.DefaultCost)
	return string(h), err
}

// CheckPassword compares a bcrypt hash with a password.
func CheckPassword(hash, p string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(p)) == nil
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

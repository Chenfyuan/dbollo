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
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// Secret values are stored in one of two envelopes:
//
//	enc:v1:<base64(nonce|ciphertext)>            sealed with data key 0, the
//	                                             master key of versions before
//	                                             1.3 (no version in the value)
//	enc:v2:<version>:<base64(nonce|ciphertext)>  sealed with data key <version>
//
// Data keys are AES-256-GCM keys kept in the database, wrapped by a key
// encryption key (a local master key, HashiCorp Vault or a cloud KMS); see
// package core's keyring. A Cipher holds the unwrapped data keys in memory.
const (
	encPrefix   = "enc:"
	encPrefixV1 = "enc:v1:"
	encPrefixV2 = "enc:v2:"
)

// ErrUnknownKey means a value was sealed with a data key this process does
// not have (destroyed, or added by another replica and not loaded yet).
var ErrUnknownKey = errors.New("value was encrypted with a data key that is not loaded")

type dataKey struct {
	version uint32
	aead    cipher.AEAD
	signKey []byte
}

type keySet struct {
	active uint32
	keys   map[uint32]*dataKey
	order  []*dataKey // active first, then newest to oldest
}

// Cipher encrypts secret configuration values with AES-256-GCM and signs
// console sessions. It is safe for concurrent use; SetKeys swaps the key
// set atomically while requests are running.
type Cipher struct {
	set atomic.Pointer[keySet]
	// miss, if set, is called when a value names a data key version that is
	// not loaded; it should reload the keyring and return whether anything
	// changed. It is rate limited by the caller.
	miss atomic.Pointer[func(version uint32) bool]
}

// NewCipher builds a cipher from a single 32 byte key used as data key 0.
// That is how every version before 1.3 used the master key, and what tests
// use; the server builds its cipher from the keyring instead.
func NewCipher(key []byte) (*Cipher, error) {
	c := &Cipher{}
	if err := c.SetKeys(0, map[uint32][]byte{0: key}); err != nil {
		return nil, err
	}
	return c, nil
}

// SetKeys replaces the data keys. active must be one of them; values are
// sealed with it from now on.
func (c *Cipher) SetKeys(active uint32, keys map[uint32][]byte) error {
	if _, ok := keys[active]; !ok {
		return fmt.Errorf("active data key %d is not loaded", active)
	}
	ks := &keySet{active: active, keys: make(map[uint32]*dataKey, len(keys))}
	for v, k := range keys {
		if len(k) != 32 {
			return fmt.Errorf("data key %d must be 32 bytes", v)
		}
		block, err := aes.NewCipher(k)
		if err != nil {
			return err
		}
		aead, err := cipher.NewGCM(block)
		if err != nil {
			return err
		}
		m := hmac.New(sha256.New, k)
		m.Write([]byte("dbollo-session-signing"))
		dk := &dataKey{version: v, aead: aead, signKey: m.Sum(nil)}
		ks.keys[v] = dk
		ks.order = append(ks.order, dk)
	}
	sort.Slice(ks.order, func(i, j int) bool {
		a, b := ks.order[i], ks.order[j]
		if (a.version == active) != (b.version == active) {
			return a.version == active
		}
		return a.version > b.version
	})
	c.set.Store(ks)
	return nil
}

// OnUnknownKey registers the reload hook used when a value names a data key
// that is not loaded.
func (c *Cipher) OnUnknownKey(fn func(version uint32) bool) { c.miss.Store(&fn) }

// ActiveVersion is the data key new values are sealed with.
func (c *Cipher) ActiveVersion() uint32 {
	if ks := c.set.Load(); ks != nil {
		return ks.active
	}
	return 0
}

// Versions lists the loaded data key versions, newest first.
func (c *Cipher) Versions() []uint32 {
	ks := c.set.Load()
	out := make([]uint32, 0, len(ks.keys))
	for v := range ks.keys {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] > out[j] })
	return out
}

func (c *Cipher) key(v uint32) (*dataKey, error) {
	if k, ok := c.set.Load().keys[v]; ok {
		return k, nil
	}
	if fn := c.miss.Load(); fn != nil && (*fn)(v) {
		if k, ok := c.set.Load().keys[v]; ok {
			return k, nil
		}
	}
	return nil, fmt.Errorf("%w (version %d)", ErrUnknownKey, v)
}

// KeyCheck is a fingerprint that replicas sharing a database compare at
// start-up. While data key 0 (the pre-1.3 master key) is still the active
// key it is that key's fingerprint, exactly as before, so replicas of older
// versions and upgraded ones agree. Once a newer data key is active it is
// the constant "keyring": the keys then live in the database, and replicas
// too old to read them refuse to start.
func (c *Cipher) KeyCheck() string {
	ks := c.set.Load()
	if ks.active == 0 {
		m := hmac.New(sha256.New, ks.keys[0].signKey)
		m.Write([]byte("dbollo-key-check"))
		return hex.EncodeToString(m.Sum(nil))[:32]
	}
	return KeyringCheck
}

// KeyringCheck is KeyCheck once a versioned data key is active.
const KeyringCheck = "keyring"

// IsEncrypted reports whether v carries an encryption envelope.
func IsEncrypted(v string) bool {
	return strings.HasPrefix(v, encPrefixV1) || strings.HasPrefix(v, encPrefixV2)
}

// KeyVersion returns the data key version a value was sealed with.
func KeyVersion(v string) (uint32, bool) {
	switch {
	case strings.HasPrefix(v, encPrefixV1):
		return 0, true
	case strings.HasPrefix(v, encPrefixV2):
		rest := v[len(encPrefixV2):]
		i := strings.IndexByte(rest, ':')
		if i <= 0 {
			return 0, false
		}
		n, err := strconv.ParseUint(rest[:i], 10, 32)
		if err != nil {
			return 0, false
		}
		return uint32(n), true
	}
	return 0, false
}

func aad(version uint32) []byte {
	return []byte("dbollo:v2:" + strconv.FormatUint(uint64(version), 10))
}

// Encrypt seals plain text with the active data key. Text that already
// looks like a sealed value is sealed again like any other: it is what the
// user typed, and passing it through would let someone paste ciphertext
// copied from a database dump into a secret item and have the server
// decrypt it for them.
func (c *Cipher) Encrypt(plain string) (string, error) {
	return c.seal(plain)
}

func (c *Cipher) seal(plain string) (string, error) {
	ks := c.set.Load()
	k := ks.keys[ks.active]
	nonce := make([]byte, k.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	if k.version == 0 {
		out := k.aead.Seal(nonce, nonce, []byte(plain), nil)
		return encPrefixV1 + base64.StdEncoding.EncodeToString(out), nil
	}
	out := k.aead.Seal(nonce, nonce, []byte(plain), aad(k.version))
	return encPrefixV2 + strconv.FormatUint(uint64(k.version), 10) + ":" + base64.StdEncoding.EncodeToString(out), nil
}

// Decrypt opens a value produced by Encrypt with whichever data key sealed
// it. Plain values pass through.
func (c *Cipher) Decrypt(v string) (string, error) {
	if !IsEncrypted(v) {
		return v, nil
	}
	ver, ok := KeyVersion(v)
	if !ok {
		return "", errors.New("malformed encrypted value")
	}
	k, err := c.key(ver)
	if err != nil {
		return "", err
	}
	var body string
	var ad []byte
	if ver == 0 && strings.HasPrefix(v, encPrefixV1) {
		body = v[len(encPrefixV1):]
	} else {
		body = v[strings.IndexByte(v[len(encPrefixV2):], ':')+len(encPrefixV2)+1:]
		ad = aad(ver)
	}
	raw, err := base64.StdEncoding.DecodeString(body)
	if err != nil {
		return "", err
	}
	ns := k.aead.NonceSize()
	if len(raw) < ns {
		return "", errors.New("ciphertext too short")
	}
	pt, err := k.aead.Open(nil, raw[:ns], raw[ns:], ad)
	if err != nil {
		return "", errors.New("decrypt failed: wrong master key or corrupted value")
	}
	return string(pt), nil
}

// Reseal re-encrypts v with the active data key when it was sealed with
// another one. changed is false for plain values and values already sealed
// with the active key.
func (c *Cipher) Reseal(v string) (out string, changed bool, err error) {
	ver, ok := KeyVersion(v)
	if !ok || ver == c.ActiveVersion() {
		return v, false, nil
	}
	pt, err := c.Decrypt(v)
	if err != nil {
		return "", false, err
	}
	out, err = c.seal(pt)
	return out, err == nil, err
}

// SignSession returns "user.expiry.stamp.mac", signed with the active data
// key. The stamp ties the session to the user's current password (see
// SessionStamp): changing the password changes the stamp, which ends every
// session signed with the old one.
func (c *Cipher) SignSession(user, stamp string, ttl time.Duration) string {
	exp := strconv.FormatInt(time.Now().Add(ttl).Unix(), 10)
	payload := base64.RawURLEncoding.EncodeToString([]byte(user)) + "." + exp + "." + stamp
	ks := c.set.Load()
	return payload + "." + mac(ks.keys[ks.active].signKey, payload)
}

func mac(key []byte, payload string) string {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// VerifySession validates a session token and returns its user name and
// stamp. Tokens signed with any loaded data key verify, so sessions survive
// a key rotation until the old key is destroyed. Tokens from versions
// without a stamp are rejected.
func (c *Cipher) VerifySession(tok string) (user, stamp string, ok bool) {
	parts := strings.Split(tok, ".")
	if len(parts) != 4 {
		return "", "", false
	}
	payload := parts[0] + "." + parts[1] + "." + parts[2]
	good := false
	for _, k := range c.set.Load().order {
		if hmac.Equal([]byte(mac(k.signKey, payload)), []byte(parts[3])) {
			good = true
			break
		}
	}
	if !good {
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

// SessionStamp derives a short session stamp from a password hash with the
// active data key. It is keyed, so a stamp says nothing about the hash, and
// it changes whenever the hash does (bcrypt salts every hash, even of the
// same password).
func (c *Cipher) SessionStamp(passwordHash string) string {
	ks := c.set.Load()
	return stampWith(ks.keys[ks.active].signKey, passwordHash)
}

// StampMatches reports whether stamp was derived from passwordHash with any
// loaded data key (a session issued before a rotation carries a stamp made
// with the key that was active then).
func (c *Cipher) StampMatches(stamp, passwordHash string) bool {
	for _, k := range c.set.Load().order {
		if hmac.Equal([]byte(stamp), []byte(stampWith(k.signKey, passwordHash))) {
			return true
		}
	}
	return false
}

func stampWith(key []byte, passwordHash string) string {
	m := hmac.New(sha256.New, key)
	m.Write([]byte("session-stamp\x00" + passwordHash))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil)[:12])
}

// KeyCheckValue is stored next to every wrapped data key so a wrong or
// swapped key is caught when it is unwrapped. It reveals nothing about the key.
func KeyCheckValue(version uint32, key []byte) string {
	m := hmac.New(sha256.New, key)
	m.Write([]byte("dbollo-dek-check:" + strconv.FormatUint(uint64(version), 10)))
	return hex.EncodeToString(m.Sum(nil))[:32]
}

// NewDataKey returns 32 random bytes.
func NewDataKey() ([]byte, error) {
	k := make([]byte, 32)
	_, err := rand.Read(k)
	return k, err
}

// LoadOrCreateKey returns a 32 byte local master key. It prefers the hex
// encoded DBOLLO_MASTER_KEY environment variable and otherwise keeps a key
// file next to the database so that restarts keep secrets readable.
func LoadOrCreateKey(dataDir string) ([]byte, error) {
	if v := strings.TrimSpace(os.Getenv("DBOLLO_MASTER_KEY")); v != "" {
		return ParseHexKey(v, "DBOLLO_MASTER_KEY")
	}
	path := filepath.Join(dataDir, "master.key")
	if _, err := os.Stat(path); err == nil {
		return LoadKeyFile(path)
	}
	k, err := NewDataKey()
	if err != nil {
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
	return ParseHexKey(string(b), "key file "+path)
}

// ParseHexKey decodes a 64 hex character key.
func ParseHexKey(s, what string) ([]byte, error) {
	k, err := hex.DecodeString(strings.TrimSpace(s))
	if err != nil || len(k) != 32 {
		return nil, fmt.Errorf("%s must be 64 hex characters (32 bytes)", what)
	}
	return k, nil
}

// Package kms provides the key encryption keys (KEKs) that protect Dbollo's
// data keys: a local master key, HashiCorp Vault (Transit or a KV secret),
// AWS KMS and an RSA recovery key. A KEK only ever wraps and unwraps 32
// byte data keys; configuration values are encrypted with the data keys
// (envelope encryption), so a KEK is called a handful of times at start-up
// and on rotation, never per request.
package kms

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"

	"github.com/Chenfyuan/dbollo/server/internal/secure"
)

// KEK wraps data keys.
type KEK interface {
	// ID names the key a new wrap is made with. It is stored next to the
	// wrap and never contains secrets.
	ID() string
	// Owns reports whether this KEK can unwrap a wrap stored under id
	// (Vault KV, for instance, owns every version of its secret).
	Owns(id string) bool
	// Wrap encrypts a data key. aad binds the wrap to its data key version.
	Wrap(ctx context.Context, dek []byte, aad string) (string, error)
	// Unwrap decrypts a wrap made under id.
	Unwrap(ctx context.Context, id, blob, aad string) ([]byte, error)
	// String describes the key for logs and status, without secrets.
	String() string
}

// ErrWrapOnly is returned by KEKs that can only wrap, such as a recovery
// public key.
var ErrWrapOnly = errors.New("this key can only wrap (recovery public key)")

// Open builds a KEK from a URI:
//
//	file:///etc/dbollo/master.key             local 64 hex character key in a file
//	env://DBOLLO_OLD_MASTER_KEY               local key in an environment variable
//	vault-transit://dbollo?mount=transit      HashiCorp Vault Transit key
//	vault-kv://dbollo/master?mount=secret&field=key
//	                                          64 hex key kept in a Vault KV v2 secret
//	awskms://alias/dbollo?region=us-east-1    AWS KMS key (id, ARN or alias)
//	rsa-public:///etc/dbollo/recovery.pub.pem RSA recovery key, wrap only
//	rsa-private:///secure/recovery.pem        RSA recovery key, to recover
//
// Vault is reached with the standard VAULT_ADDR, VAULT_TOKEN, VAULT_NAMESPACE
// and VAULT_CACERT variables (see vault.go for AppRole and Kubernetes
// login); AWS uses the SDK's default credential chain.
func Open(ctx context.Context, uri string) (KEK, error) {
	scheme, rest, q, err := split(uri)
	if err != nil {
		return nil, err
	}
	switch scheme {
	case "file":
		k, err := secure.LoadKeyFile(rest)
		if err != nil {
			return nil, err
		}
		return NewLocal(k, "file "+rest), nil
	case "env":
		v := os.Getenv(rest)
		if strings.TrimSpace(v) == "" {
			return nil, fmt.Errorf("environment variable %s is empty", rest)
		}
		k, err := secure.ParseHexKey(v, rest)
		if err != nil {
			return nil, err
		}
		return NewLocal(k, "env "+rest), nil
	case "vault-transit":
		return newVaultTransit(ctx, rest, q)
	case "vault-kv":
		return newVaultKV(ctx, rest, q)
	case "awskms":
		return newAWSKMS(ctx, rest, q)
	case "rsa-public":
		return LoadRSAPublic(rest)
	case "rsa-private":
		return LoadRSAPrivate(rest)
	}
	return nil, fmt.Errorf("unknown key provider %q (want file, env, vault-transit, vault-kv, awskms, rsa-public or rsa-private)", scheme)
}

// split parses "scheme://rest?query" by hand: AWS ARNs and Vault paths are
// not valid URL hosts.
func split(uri string) (scheme, rest string, q url.Values, err error) {
	i := strings.Index(uri, "://")
	if i <= 0 {
		return "", "", nil, fmt.Errorf("key provider %q: want scheme://...", uri)
	}
	scheme, rest = strings.ToLower(uri[:i]), uri[i+3:]
	q = url.Values{}
	if j := strings.IndexByte(rest, '?'); j >= 0 {
		if q, err = url.ParseQuery(rest[j+1:]); err != nil {
			return "", "", nil, fmt.Errorf("key provider %q: %w", uri, err)
		}
		rest = rest[:j]
	}
	if rest == "" {
		return "", "", nil, fmt.Errorf("key provider %q: missing key name or path", uri)
	}
	return scheme, rest, q, nil
}

// ---------- local AES-256-GCM key ----------

// Local wraps with a 32 byte key held in memory: the master key of a
// single node, a key file mounted from a secret store, or key material
// fetched from Vault KV.
type Local struct {
	key  []byte
	id   string
	desc string
	aead cipher.AEAD
}

// NewLocal builds a local KEK. Its id is a keyed fingerprint of the key,
// so wraps made with a different key are never mistaken for its own.
func NewLocal(key []byte, desc string) *Local {
	m := hmac.New(sha256.New, key)
	m.Write([]byte("dbollo-kek-id"))
	return newLocalWithID(key, "local:"+hex.EncodeToString(m.Sum(nil))[:16], desc)
}

func newLocalWithID(key []byte, id, desc string) *Local {
	block, err := aes.NewCipher(key)
	if err != nil {
		panic(err) // key length is checked by every caller
	}
	aead, _ := cipher.NewGCM(block)
	return &Local{key: key, id: id, desc: desc, aead: aead}
}

// Key returns the raw key; the keyring uses the local master key as data
// key 0 when upgrading a database written before 1.3.
func (l *Local) Key() []byte { return l.key }

func (l *Local) ID() string          { return l.id }
func (l *Local) Owns(id string) bool { return id == l.id }
func (l *Local) String() string      { return "local key (" + l.desc + ", " + l.id + ")" }

func (l *Local) Wrap(_ context.Context, dek []byte, aad string) (string, error) {
	nonce := make([]byte, l.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(l.aead.Seal(nonce, nonce, dek, []byte(aad))), nil
}

func (l *Local) Unwrap(_ context.Context, id, blob, aad string) ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(blob)
	if err != nil {
		return nil, err
	}
	ns := l.aead.NonceSize()
	if len(raw) < ns {
		return nil, errors.New("wrapped key too short")
	}
	k, err := l.aead.Open(nil, raw[:ns], raw[ns:], []byte(aad))
	if err != nil {
		return nil, fmt.Errorf("unwrap with %s failed: wrong key", l.id)
	}
	return k, nil
}

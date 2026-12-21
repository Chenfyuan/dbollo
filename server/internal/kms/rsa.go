package kms

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
)

// RSA is an offline recovery key. Servers get only the public key and add
// an RSA-OAEP wrap of every data key with it; the private key stays offline
// (a safe, a password manager, a hardware token) and is used only if the
// primary KEK is lost: "dbollo keys recover" unwraps with it and rewraps
// with a new primary KEK.
type RSA struct {
	pub  *rsa.PublicKey
	priv *rsa.PrivateKey
	id   string
	path string
}

func rsaID(pub *rsa.PublicKey) string {
	der, _ := x509.MarshalPKIXPublicKey(pub)
	s := sha256.Sum256(der)
	return "rsa:" + hex.EncodeToString(s[:])[:16]
}

// LoadRSAPublic reads a PEM public key ("PUBLIC KEY", PKIX).
func LoadRSAPublic(path string) (*RSA, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	blk, _ := pem.Decode(b)
	if blk == nil {
		return nil, fmt.Errorf("%s: not a PEM file", path)
	}
	k, err := x509.ParsePKIXPublicKey(blk.Bytes)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	pub, ok := k.(*rsa.PublicKey)
	if !ok || pub.N.BitLen() < 3072 {
		return nil, fmt.Errorf("%s: want an RSA public key of at least 3072 bits", path)
	}
	return &RSA{pub: pub, id: rsaID(pub), path: path}, nil
}

// LoadRSAPrivate reads a PEM private key (PKCS#8 or PKCS#1).
func LoadRSAPrivate(path string) (*RSA, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	blk, _ := pem.Decode(b)
	if blk == nil {
		return nil, fmt.Errorf("%s: not a PEM file", path)
	}
	var priv *rsa.PrivateKey
	if k, err := x509.ParsePKCS8PrivateKey(blk.Bytes); err == nil {
		priv, _ = k.(*rsa.PrivateKey)
	} else if k, err := x509.ParsePKCS1PrivateKey(blk.Bytes); err == nil {
		priv = k
	}
	if priv == nil {
		return nil, fmt.Errorf("%s: not an RSA private key", path)
	}
	return &RSA{pub: &priv.PublicKey, priv: priv, id: rsaID(&priv.PublicKey), path: path}, nil
}

// GenerateRSA writes a new 4096 bit recovery key pair: the private key to
// privPath (mode 0600, refusing to overwrite) and the public key to pubPath.
func GenerateRSA(privPath, pubPath string) (*RSA, error) {
	priv, err := rsa.GenerateKey(rand.Reader, 4096)
	if err != nil {
		return nil, err
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(privPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	if err := pem.Encode(f, &pem.Block{Type: "PRIVATE KEY", Bytes: der}); err != nil {
		f.Close()
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	pder, _ := x509.MarshalPKIXPublicKey(&priv.PublicKey)
	if err := os.WriteFile(pubPath, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pder}), 0o644); err != nil {
		return nil, err
	}
	return &RSA{pub: &priv.PublicKey, priv: priv, id: rsaID(&priv.PublicKey), path: privPath}, nil
}

func (r *RSA) ID() string          { return r.id }
func (r *RSA) Owns(id string) bool { return id == r.id && r.priv != nil }
func (r *RSA) String() string {
	if r.priv == nil {
		return "RSA recovery public key " + r.id + " (" + r.path + ")"
	}
	return "RSA recovery private key " + r.id + " (" + r.path + ")"
}

func (r *RSA) Wrap(_ context.Context, dek []byte, aad string) (string, error) {
	out, err := rsa.EncryptOAEP(sha256.New(), rand.Reader, r.pub, dek, []byte(aad))
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(out), nil
}

func (r *RSA) Unwrap(_ context.Context, _, blob, aad string) ([]byte, error) {
	if r.priv == nil {
		return nil, ErrWrapOnly
	}
	raw, err := base64.StdEncoding.DecodeString(blob)
	if err != nil {
		return nil, err
	}
	k, err := rsa.DecryptOAEP(sha256.New(), rand.Reader, r.priv, raw, []byte(aad))
	if err != nil {
		return nil, errors.New("unwrap with the recovery key failed: wrong key")
	}
	return k, nil
}

// WrapOnly reports whether the key can only wrap.
func (r *RSA) WrapOnly() bool { return r.priv == nil }

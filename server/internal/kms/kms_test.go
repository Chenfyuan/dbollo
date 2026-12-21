package kms

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
)

func key(b byte) []byte {
	k := make([]byte, 32)
	for i := range k {
		k[i] = b ^ byte(i*7)
	}
	return k
}

func roundTrip(t *testing.T, k KEK) {
	t.Helper()
	ctx := context.Background()
	dek := key(42)
	w, err := k.Wrap(ctx, dek, "dbollo-dek:v3")
	if err != nil {
		t.Fatalf("%s wrap: %v", k, err)
	}
	if strings.Contains(w, hex.EncodeToString(dek)) || bytes.Contains([]byte(w), dek) {
		t.Fatal("wrap leaks the key")
	}
	if !k.Owns(k.ID()) {
		t.Fatalf("%s does not own its own id %s", k, k.ID())
	}
	got, err := k.Unwrap(ctx, k.ID(), w, "dbollo-dek:v3")
	if err != nil || !bytes.Equal(got, dek) {
		t.Fatalf("%s unwrap: %v", k, err)
	}
}

func TestLocal(t *testing.T) {
	a, b := NewLocal(key(1), "a"), NewLocal(key(2), "b")
	roundTrip(t, a)
	if a.ID() == b.ID() || !strings.HasPrefix(a.ID(), "local:") || strings.Contains(a.ID(), hex.EncodeToString(key(1))[:8]) {
		t.Fatalf("ids %s %s", a.ID(), b.ID())
	}
	w, _ := a.Wrap(context.Background(), key(9), "dbollo-dek:v1")
	if _, err := b.Unwrap(context.Background(), a.ID(), w, "dbollo-dek:v1"); err == nil {
		t.Fatal("another key unwrapped")
	}
	if _, err := a.Unwrap(context.Background(), a.ID(), w, "dbollo-dek:v2"); err == nil {
		t.Fatal("a wrap moved to another version unwrapped")
	}

	dir := t.TempDir()
	f := filepath.Join(dir, "k")
	os.WriteFile(f, []byte(hex.EncodeToString(key(1))+"\n"), 0o600)
	k, err := Open(context.Background(), "file://"+f)
	if err != nil || k.ID() != a.ID() {
		t.Fatalf("file: %v", err)
	}
	t.Setenv("OLD_KEY", hex.EncodeToString(key(1)))
	k, err = Open(context.Background(), "env://OLD_KEY")
	if err != nil || k.ID() != a.ID() {
		t.Fatalf("env: %v", err)
	}
	for _, bad := range []string{"nope", "ftp://x", "env://", "env://MISSING_VAR_X"} {
		if _, err := Open(context.Background(), bad); err == nil {
			t.Fatalf("%q accepted", bad)
		}
	}
}

func TestRSARecovery(t *testing.T) {
	dir := t.TempDir()
	priv, pub := filepath.Join(dir, "r.pem"), filepath.Join(dir, "r.pub.pem")
	r, err := GenerateRSA(priv, pub)
	if err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(priv); fi.Mode().Perm() != 0o600 {
		t.Fatalf("private key mode %v", fi.Mode())
	}
	if _, err := GenerateRSA(priv, pub); err == nil {
		t.Fatal("overwrote a private key")
	}
	roundTrip(t, r)
	p, err := Open(context.Background(), "rsa-public://"+pub)
	if err != nil {
		t.Fatal(err)
	}
	if p.ID() != r.ID() || p.Owns(r.ID()) {
		t.Fatal("public key must have the same id and own nothing")
	}
	w, err := p.Wrap(context.Background(), key(5), "dbollo-dek:v0")
	if err != nil {
		t.Fatal(err)
	}
	k, err := Open(context.Background(), "rsa-private://"+priv)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := k.Unwrap(context.Background(), r.ID(), w, "dbollo-dek:v0"); err != nil || !bytes.Equal(got, key(5)) {
		t.Fatalf("recover: %v", err)
	}
}

// fakeVault implements the few Vault endpoints Dbollo uses.
type fakeVault struct {
	mu       sync.Mutex
	token    string
	transitV int
	kv       []string // version i+1
	calls    int
}

func (f *fakeVault) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	reply := func(code int, v any) {
		w.WriteHeader(code)
		json.NewEncoder(w).Encode(v)
	}
	if r.Header.Get("X-Vault-Token") != f.token {
		reply(403, map[string]any{"errors": []string{"permission denied"}})
		return
	}
	var body map[string]string
	json.NewDecoder(r.Body).Decode(&body)
	switch {
	case r.URL.Path == "/v1/transit/keys/dbollo":
		reply(200, map[string]any{"data": map[string]any{"type": "aes256-gcm96"}})
	case r.URL.Path == "/v1/transit/encrypt/dbollo":
		pt, _ := base64.StdEncoding.DecodeString(body["plaintext"])
		for i := range pt {
			pt[i] ^= 0x5a
		}
		reply(200, map[string]any{"data": map[string]any{"ciphertext": "vault:v" + strconv.Itoa(f.transitV) + ":" + base64.StdEncoding.EncodeToString(pt)}})
	case r.URL.Path == "/v1/transit/decrypt/dbollo", r.URL.Path == "/v1/transit/rewrap/dbollo":
		parts := strings.SplitN(body["ciphertext"], ":", 3)
		ct, _ := base64.StdEncoding.DecodeString(parts[2])
		if strings.HasSuffix(r.URL.Path, "rewrap/dbollo") {
			reply(200, map[string]any{"data": map[string]any{"ciphertext": "vault:v" + strconv.Itoa(f.transitV) + ":" + parts[2]}})
			return
		}
		for i := range ct {
			ct[i] ^= 0x5a
		}
		reply(200, map[string]any{"data": map[string]any{"plaintext": base64.StdEncoding.EncodeToString(ct)}})
	case r.URL.Path == "/v1/secret/data/dbollo/master":
		v := len(f.kv)
		if s := r.URL.Query().Get("version"); s != "" {
			v, _ = strconv.Atoi(s)
		}
		if v < 1 || v > len(f.kv) {
			reply(404, map[string]any{"errors": []string{}})
			return
		}
		reply(200, map[string]any{"data": map[string]any{"data": map[string]any{"key": f.kv[v-1]}, "metadata": map[string]any{"version": v}}})
	default:
		reply(404, map[string]any{"errors": []string{"no handler " + r.URL.Path}})
	}
}

func TestVaultWithFake(t *testing.T) {
	f := &fakeVault{token: "t1", transitV: 1, kv: []string{hex.EncodeToString(key(1))}}
	srv := httptest.NewServer(f)
	defer srv.Close()
	t.Setenv("VAULT_ADDR", srv.URL)
	t.Setenv("VAULT_TOKEN", "")
	ctx := context.Background()
	if _, err := Open(ctx, "vault-transit://dbollo"); err == nil || !strings.Contains(err.Error(), "no credentials") {
		t.Fatalf("no credentials: %v", err)
	}
	// a token file is reread when Vault rejects the token it held
	tf := filepath.Join(t.TempDir(), "token")
	os.WriteFile(tf, []byte("t1\n"), 0o600)
	t.Setenv("VAULT_TOKEN_FILE", tf)
	tr, err := Open(ctx, "vault-transit://dbollo")
	if err != nil {
		t.Fatal(err)
	}
	roundTrip(t, tr)
	w, _ := tr.Wrap(ctx, key(3), "x")
	f.mu.Lock()
	f.token, f.transitV = "t2", 2
	f.mu.Unlock()
	os.WriteFile(tf, []byte("t2"), 0o600)
	if got, err := tr.Unwrap(ctx, tr.ID(), w, "x"); err != nil || !bytes.Equal(got, key(3)) {
		t.Fatalf("after token change: %v", err)
	}
	nw, err := tr.(*VaultTransit).Rewrap(ctx, w)
	if err != nil || !strings.HasPrefix(nw, "vault:v2:") {
		t.Fatalf("rewrap %q %v", nw, err)
	}

	kv, err := Open(ctx, "vault-kv://dbollo/master?mount=secret")
	if err != nil {
		t.Fatal(err)
	}
	roundTrip(t, kv)
	if !strings.HasSuffix(kv.ID(), "#key@1") {
		t.Fatal(kv.ID())
	}
	old, _ := kv.Wrap(ctx, key(8), "y")
	oldID := kv.ID()
	f.mu.Lock()
	f.kv = append(f.kv, hex.EncodeToString(key(2)))
	f.mu.Unlock()
	kv2, err := Open(ctx, "vault-kv://dbollo/master")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(kv2.ID(), "@2") || !kv2.Owns(oldID) || kv2.Owns("vault-kv:secret/other#key@1") {
		t.Fatalf("ids %s", kv2.ID())
	}
	if got, err := kv2.Unwrap(ctx, oldID, old, "y"); err != nil || !bytes.Equal(got, key(8)) {
		t.Fatalf("older version: %v", err)
	}
	f.mu.Lock()
	f.kv = append(f.kv, "not-hex")
	f.mu.Unlock()
	if _, err := Open(ctx, "vault-kv://dbollo/master"); err == nil {
		t.Fatal("bad key material accepted")
	}
}

// TestVaultReal runs against a real Vault (dev server is enough):
//
//	docker run -d --rm -p 8200:8200 -e VAULT_DEV_ROOT_TOKEN_ID=root hashicorp/vault
//	vault secrets enable transit && vault write -f transit/keys/dbollo
//	vault kv put secret/dbollo/master key=$(openssl rand -hex 32)
//	DBOLLO_TEST_VAULT_ADDR=http://127.0.0.1:8200 DBOLLO_TEST_VAULT_TOKEN=root go test ./internal/kms
func TestVaultReal(t *testing.T) {
	addr := os.Getenv("DBOLLO_TEST_VAULT_ADDR")
	if addr == "" {
		t.Skip("set DBOLLO_TEST_VAULT_ADDR and DBOLLO_TEST_VAULT_TOKEN")
	}
	t.Setenv("VAULT_ADDR", addr)
	t.Setenv("VAULT_TOKEN", os.Getenv("DBOLLO_TEST_VAULT_TOKEN"))
	ctx := context.Background()
	tr, err := Open(ctx, "vault-transit://dbollo")
	if err != nil {
		t.Fatal(err)
	}
	roundTrip(t, tr)
	kv, err := Open(ctx, "vault-kv://dbollo/master")
	if err != nil {
		t.Fatal(err)
	}
	roundTrip(t, kv)
}

// TestAWSKMSReal runs against AWS KMS or LocalStack:
//
//	docker run -d --rm -p 4566:4566 localstack/localstack
//	AWS_ACCESS_KEY_ID=test AWS_SECRET_ACCESS_KEY=test AWS_REGION=us-east-1 \
//	  aws --endpoint-url http://127.0.0.1:4566 kms create-key   # note the KeyId
//	DBOLLO_TEST_AWS_KMS=awskms://KEYID?endpoint=http://127.0.0.1:4566 go test ./internal/kms
func TestAWSKMSReal(t *testing.T) {
	uri := os.Getenv("DBOLLO_TEST_AWS_KMS")
	if uri == "" {
		t.Skip("set DBOLLO_TEST_AWS_KMS")
	}
	k, err := Open(context.Background(), uri)
	if err != nil {
		t.Fatal(err)
	}
	roundTrip(t, k)
	w, _ := k.Wrap(context.Background(), key(4), "dbollo-dek:v1")
	if _, err := k.Unwrap(context.Background(), k.ID(), w, "dbollo-dek:v2"); err == nil {
		t.Fatal("encryption context not enforced")
	}
}

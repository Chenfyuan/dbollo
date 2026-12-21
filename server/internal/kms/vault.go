package kms

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Chenfyuan/dbollo/server/internal/secure"
)

// vaultClient talks to Vault's HTTP API. Configuration comes from the
// usual Vault variables, which the URI query may override:
//
//	VAULT_ADDR        (?addr=)       e.g. https://vault.internal:8200
//	VAULT_NAMESPACE   (?namespace=)  Vault Enterprise / HCP namespace
//	VAULT_CACERT                     CA bundle for Vault's TLS certificate
//
// and one way to log in, tried in this order:
//
//	VAULT_TOKEN                      a token
//	VAULT_TOKEN_FILE                 a file holding a token (re-read when
//	                                 Vault rejects the old one, e.g. a Vault
//	                                 Agent sink)
//	VAULT_ROLE_ID + VAULT_SECRET_ID or VAULT_SECRET_ID_FILE
//	                                 AppRole (mount VAULT_APPROLE_MOUNT, default approle)
//	VAULT_K8S_ROLE                   Kubernetes auth with the pod's service
//	                                 account token (mount VAULT_K8S_MOUNT,
//	                                 default kubernetes)
type vaultClient struct {
	addr      string
	namespace string
	http      *http.Client

	mu    sync.Mutex
	token string
	login func(ctx context.Context) (string, error)
}

func newVaultClient(q url.Values) (*vaultClient, error) {
	addr := strings.TrimRight(firstNonEmpty(q.Get("addr"), os.Getenv("VAULT_ADDR")), "/")
	if addr == "" {
		return nil, errors.New("vault: set VAULT_ADDR (or ?addr=) to Vault's address")
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if ca := os.Getenv("VAULT_CACERT"); ca != "" {
		pem, err := os.ReadFile(ca)
		if err != nil {
			return nil, fmt.Errorf("vault: VAULT_CACERT: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("vault: no certificates in %s", ca)
		}
		tr.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	}
	c := &vaultClient{
		addr:      addr,
		namespace: firstNonEmpty(q.Get("namespace"), os.Getenv("VAULT_NAMESPACE")),
		http:      &http.Client{Transport: tr, Timeout: 15 * time.Second},
	}
	switch {
	case os.Getenv("VAULT_TOKEN") != "":
		c.token = strings.TrimSpace(os.Getenv("VAULT_TOKEN"))
	case os.Getenv("VAULT_TOKEN_FILE") != "":
		path := os.Getenv("VAULT_TOKEN_FILE")
		c.login = func(context.Context) (string, error) {
			b, err := os.ReadFile(path)
			return strings.TrimSpace(string(b)), err
		}
	case os.Getenv("VAULT_ROLE_ID") != "":
		mount := firstNonEmpty(os.Getenv("VAULT_APPROLE_MOUNT"), "approle")
		c.login = func(ctx context.Context) (string, error) {
			secret := os.Getenv("VAULT_SECRET_ID")
			if f := os.Getenv("VAULT_SECRET_ID_FILE"); secret == "" && f != "" {
				b, err := os.ReadFile(f)
				if err != nil {
					return "", err
				}
				secret = strings.TrimSpace(string(b))
			}
			return c.loginWith(ctx, "auth/"+mount+"/login", map[string]any{"role_id": os.Getenv("VAULT_ROLE_ID"), "secret_id": secret})
		}
	case os.Getenv("VAULT_K8S_ROLE") != "":
		mount := firstNonEmpty(os.Getenv("VAULT_K8S_MOUNT"), "kubernetes")
		jwtFile := firstNonEmpty(os.Getenv("VAULT_K8S_TOKEN_FILE"), "/var/run/secrets/kubernetes.io/serviceaccount/token")
		c.login = func(ctx context.Context) (string, error) {
			jwt, err := os.ReadFile(jwtFile)
			if err != nil {
				return "", err
			}
			return c.loginWith(ctx, "auth/"+mount+"/login", map[string]any{"role": os.Getenv("VAULT_K8S_ROLE"), "jwt": strings.TrimSpace(string(jwt))})
		}
	default:
		return nil, errors.New("vault: no credentials: set VAULT_TOKEN, VAULT_TOKEN_FILE, VAULT_ROLE_ID (AppRole) or VAULT_K8S_ROLE (Kubernetes auth)")
	}
	return c, nil
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

func (c *vaultClient) loginWith(ctx context.Context, path string, body map[string]any) (string, error) {
	var out struct {
		Auth struct {
			ClientToken string `json:"client_token"`
		} `json:"auth"`
	}
	if err := c.raw(ctx, http.MethodPost, path, "", body, &out); err != nil {
		return "", fmt.Errorf("vault login: %w", err)
	}
	if out.Auth.ClientToken == "" {
		return "", errors.New("vault login returned no token")
	}
	return out.Auth.ClientToken, nil
}

// do calls Vault with the current token, logging in again once when Vault
// answers 403 (an expired or revoked token).
func (c *vaultClient) do(ctx context.Context, method, path string, body, out any) error {
	tok, err := c.currentToken(ctx, false)
	if err != nil {
		return err
	}
	err = c.raw(ctx, method, path, tok, body, out)
	var ve *vaultError
	if errors.As(err, &ve) && ve.status == http.StatusForbidden && c.login != nil {
		if tok, err = c.currentToken(ctx, true); err != nil {
			return err
		}
		err = c.raw(ctx, method, path, tok, body, out)
	}
	return err
}

func (c *vaultClient) currentToken(ctx context.Context, renew bool) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token != "" && !renew {
		return c.token, nil
	}
	if c.login == nil {
		return c.token, nil
	}
	t, err := c.login(ctx)
	if err != nil {
		return "", err
	}
	c.token = t
	return t, nil
}

type vaultError struct {
	status int
	path   string
	msg    string
}

func (e *vaultError) Error() string {
	return fmt.Sprintf("vault %s: HTTP %d: %s", e.path, e.status, e.msg)
}

func (c *vaultClient) raw(ctx context.Context, method, path, token string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.addr+"/v1/"+path, rd)
	if err != nil {
		return err
	}
	if token != "" {
		req.Header.Set("X-Vault-Token", token)
	}
	if c.namespace != "" {
		req.Header.Set("X-Vault-Namespace", c.namespace)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("vault %s: %w", path, err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		var e struct {
			Errors []string `json:"errors"`
		}
		_ = json.Unmarshal(data, &e)
		return &vaultError{status: resp.StatusCode, path: path, msg: strings.Join(e.Errors, "; ")}
	}
	if out != nil && len(data) > 0 {
		return json.Unmarshal(data, out)
	}
	return nil
}

// ---------- Transit ----------

// VaultTransit wraps data keys with a Vault Transit key: the key material
// never leaves Vault. Rotating the Transit key in Vault is transparent
// (ciphertexts carry their Transit key version); run "dbollo keys rewrap"
// afterwards to rewrap with the newest version.
type VaultTransit struct {
	c          *vaultClient
	mount, key string
}

func newVaultTransit(ctx context.Context, name string, q url.Values) (*VaultTransit, error) {
	c, err := newVaultClient(q)
	if err != nil {
		return nil, err
	}
	t := &VaultTransit{c: c, mount: strings.Trim(firstNonEmpty(q.Get("mount"), "transit"), "/"), key: strings.Trim(name, "/")}
	// fail at start-up, not at the first rotation, if the key is missing
	// or the policy forbids using it
	var out struct {
		Data struct {
			Type string `json:"type"`
		} `json:"data"`
	}
	if err := c.do(ctx, http.MethodGet, t.mount+"/keys/"+t.key, nil, &out); err != nil {
		var ve *vaultError
		if !errors.As(err, &ve) || ve.status != http.StatusForbidden {
			return nil, err
		}
		// a policy may allow encrypt/decrypt but not reading the key; the
		// first wrap will tell
	}
	return t, nil
}

func (t *VaultTransit) ID() string          { return "vault-transit:" + t.mount + "/" + t.key }
func (t *VaultTransit) Owns(id string) bool { return id == t.ID() }
func (t *VaultTransit) String() string {
	return "Vault Transit key " + t.mount + "/" + t.key + " at " + t.c.addr
}

func (t *VaultTransit) Wrap(ctx context.Context, dek []byte, aad string) (string, error) {
	var out struct {
		Data struct {
			Ciphertext string `json:"ciphertext"`
		} `json:"data"`
	}
	body := map[string]any{"plaintext": base64.StdEncoding.EncodeToString(dek)}
	if err := t.c.do(ctx, http.MethodPost, t.mount+"/encrypt/"+t.key, body, &out); err != nil {
		return "", err
	}
	if !strings.HasPrefix(out.Data.Ciphertext, "vault:") {
		return "", errors.New("vault transit: unexpected ciphertext")
	}
	return out.Data.Ciphertext, nil
}

func (t *VaultTransit) Unwrap(ctx context.Context, _, blob, _ string) ([]byte, error) {
	var out struct {
		Data struct {
			Plaintext string `json:"plaintext"`
		} `json:"data"`
	}
	if err := t.c.do(ctx, http.MethodPost, t.mount+"/decrypt/"+t.key, map[string]any{"ciphertext": blob}, &out); err != nil {
		return nil, err
	}
	return base64.StdEncoding.DecodeString(out.Data.Plaintext)
}

// Rewrap asks Vault to re-encrypt a wrap with the newest Transit key
// version without the data key leaving Vault.
func (t *VaultTransit) Rewrap(ctx context.Context, blob string) (string, error) {
	var out struct {
		Data struct {
			Ciphertext string `json:"ciphertext"`
		} `json:"data"`
	}
	if err := t.c.do(ctx, http.MethodPost, t.mount+"/rewrap/"+t.key, map[string]any{"ciphertext": blob}, &out); err != nil {
		return "", err
	}
	return out.Data.Ciphertext, nil
}

// ---------- KV v2 ----------

// VaultKV reads a 64 hex character master key from a KV v2 secret and
// wraps locally with it. The id records the secret version, so writing a
// new version in Vault is a master key rotation: the next start (or
// "dbollo keys rewrap") wraps the data keys with it, and older versions are
// still read to unwrap until those wraps are pruned.
type VaultKV struct {
	c                  *vaultClient
	mount, path, field string
	version            int
	cur                *Local

	mu    sync.Mutex
	older map[int]*Local
}

func newVaultKV(ctx context.Context, path string, q url.Values) (*VaultKV, error) {
	c, err := newVaultClient(q)
	if err != nil {
		return nil, err
	}
	kv := &VaultKV{c: c, mount: strings.Trim(firstNonEmpty(q.Get("mount"), "secret"), "/"), path: strings.Trim(path, "/"),
		field: firstNonEmpty(q.Get("field"), "key"), older: map[int]*Local{}}
	v := 0
	if s := q.Get("version"); s != "" {
		if v, err = strconv.Atoi(s); err != nil {
			return nil, fmt.Errorf("vault-kv: bad version %q", s)
		}
	}
	key, ver, err := kv.read(ctx, v)
	if err != nil {
		return nil, err
	}
	kv.version = ver
	kv.cur = newLocalWithID(key, kv.idFor(ver), "vault-kv")
	return kv, nil
}

func (kv *VaultKV) base() string {
	return "vault-kv:" + kv.mount + "/" + kv.path + "#" + kv.field + "@"
}
func (kv *VaultKV) idFor(v int) string {
	return kv.base() + strconv.Itoa(v)
}

func (kv *VaultKV) read(ctx context.Context, version int) ([]byte, int, error) {
	p := kv.mount + "/data/" + kv.path
	if version > 0 {
		p += "?version=" + strconv.Itoa(version)
	}
	var out struct {
		Data struct {
			Data     map[string]any `json:"data"`
			Metadata struct {
				Version int `json:"version"`
			} `json:"metadata"`
		} `json:"data"`
	}
	if err := kv.c.do(ctx, http.MethodGet, p, nil, &out); err != nil {
		return nil, 0, err
	}
	s, _ := out.Data.Data[kv.field].(string)
	if s == "" {
		return nil, 0, fmt.Errorf("vault-kv: secret %s/%s has no field %q (version %d)", kv.mount, kv.path, kv.field, out.Data.Metadata.Version)
	}
	k, err := secure.ParseHexKey(s, "vault-kv field "+kv.field)
	return k, out.Data.Metadata.Version, err
}

func (kv *VaultKV) ID() string { return kv.cur.ID() }
func (kv *VaultKV) Owns(id string) bool {
	_, err := strconv.Atoi(strings.TrimPrefix(id, kv.base()))
	return strings.HasPrefix(id, kv.base()) && err == nil
}
func (kv *VaultKV) String() string {
	return fmt.Sprintf("Vault KV secret %s/%s field %s (version %d) at %s", kv.mount, kv.path, kv.field, kv.version, kv.c.addr)
}

func (kv *VaultKV) Wrap(ctx context.Context, dek []byte, aad string) (string, error) {
	return kv.cur.Wrap(ctx, dek, aad)
}

func (kv *VaultKV) Unwrap(ctx context.Context, id, blob, aad string) ([]byte, error) {
	v, err := strconv.Atoi(strings.TrimPrefix(id, kv.base()))
	if err != nil {
		return nil, fmt.Errorf("vault-kv: bad key id %q", id)
	}
	if v == kv.version {
		return kv.cur.Unwrap(ctx, id, blob, aad)
	}
	kv.mu.Lock()
	l := kv.older[v]
	kv.mu.Unlock()
	if l == nil {
		key, _, err := kv.read(ctx, v)
		if err != nil {
			return nil, err
		}
		l = newLocalWithID(key, id, "vault-kv")
		kv.mu.Lock()
		kv.older[v] = l
		kv.mu.Unlock()
	}
	return l.Unwrap(ctx, id, blob, aad)
}

package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// Only client tokens may read configs through /v1. An alerts token (kept
// in Alertmanager's config) or an Open API token used to be accepted as
// well and got the decrypted secrets.
func TestOnlyClientTokensReadConfigs(t *testing.T) {
	s, admin := newTestService(t)
	_, err := s.CreateApp(admin, App{ID: "billing"})
	must(t, err)
	sc := Scope{"billing", "DEV", "default", "application"}
	must(t, s.SetItem(admin, sc, ItemInput{Key: "db.password", Value: str("S3cr3t!"), Secret: true}))
	_, err = s.Publish(admin, sc, PublishInput{})
	must(t, err)
	must(t, s.UpdateApp(admin, App{ID: "billing", Name: "billing", ClientAuthMode: AuthEnforce}))

	for _, scope := range []string{ScopeAlerts, ScopeOpenRead, ScopeOpenWrite} {
		tok, err := s.CreateToken(admin, "billing", scope, scope, "")
		must(t, err)
		acc, err := s.CheckClient("billing", "DEV", tok.Secret)
		if acc.Authorized || !errors.Is(err, ErrForbidden) {
			t.Fatalf("%s token read configs: %+v %v", scope, acc, err)
		}
		// a second call goes through the token cache
		if acc, _ := s.CheckClient("billing", "DEV", tok.Secret); acc.Authorized {
			t.Fatalf("%s token authorized from the cache", scope)
		}
	}
	tok, err := s.CreateToken(admin, "billing", "svc", ScopeClient, "")
	must(t, err)
	acc, err := s.CheckClient("billing", "DEV", tok.Secret)
	if err != nil || !acc.Authorized {
		t.Fatalf("client token refused: %+v %v", acc, err)
	}
}

// An editor only reads a protected environment and may not reveal its
// secrets there; syncing PRO into DEV must not hand them the values.
func TestSyncKeepsProtectedSecrets(t *testing.T) {
	s, admin := newTestService(t)
	_, err := s.CreateApp(admin, App{ID: "shop"})
	must(t, err)
	dev := addUser(t, s, admin, "dev")
	must(t, s.SetMember(admin, "shop", "dev", RoleEditor))
	pro := Scope{"shop", "PRO", "default", "application"}
	devSc := Scope{"shop", "DEV", "default", "application"}
	must(t, s.SetItem(admin, pro, ItemInput{Key: "db.password", Value: str("Pr0d-S3cret-Value"), Secret: true}))
	must(t, s.SetItem(admin, pro, ItemInput{Key: "timeout", Value: str("30")}))
	_, err = s.Publish(admin, pro, PublishInput{})
	must(t, err)

	if _, err := s.RevealItem(dev, pro, "db.password"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("editor revealed in PRO: %v", err)
	}
	for _, src := range []string{"draft", "release"} {
		_, err := s.Sync(dev, pro, devSc, []string{"db.password", "timeout"}, false, src)
		if !errors.Is(err, ErrForbidden) || !strings.Contains(err.Error(), "db.password") {
			t.Fatalf("sync from %s with a secret: %v", src, err)
		}
	}
	if _, err := s.RevealItem(dev, devSc, "db.password"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the PRO secret reached DEV: %v", err)
	}
	// keys that are not secret still sync
	n, err := s.Sync(dev, pro, devSc, []string{"timeout"}, false)
	if err != nil || n != 1 {
		t.Fatalf("plain sync: %d %v", n, err)
	}
	// a viewer of DEV may not pull DEV secrets into another env either
	vera := addUser(t, s, admin, "vera")
	must(t, s.SetMember(admin, "shop", "vera", RoleViewer))
	must(t, s.SetEnvMember(admin, "shop", "FAT", "vera", RoleEditor))
	must(t, s.SetItem(admin, devSc, ItemInput{Key: "api.key", Value: str("k-123"), Secret: true}))
	fat := Scope{"shop", "FAT", "default", "application"}
	if _, err := s.Sync(vera, devSc, fat, []string{"api.key"}, false); !errors.Is(err, ErrForbidden) {
		t.Fatalf("viewer synced a secret: %v", err)
	}
	// someone who may reveal the secret in the source may still sync it
	lead := addUser(t, s, admin, "lead")
	must(t, s.SetMember(admin, "shop", "lead", RoleOwner))
	if _, err := s.Sync(lead, pro, devSc, []string{"db.password"}, false); err != nil {
		t.Fatal(err)
	}
	if v, err := s.RevealItem(dev, devSc, "db.password"); err != nil || v != "Pr0d-S3cret-Value" {
		t.Fatalf("owner sync: %q %v", v, err)
	}
}

// The 2026-12-25 security check: an export file named its own scrypt
// parameters (N=2^20, r=16, p=4: about 2 GiB and 23 s per request), and the
// key was derived before any permission check, so even a read-only token
// could exhaust a replica's memory with a few requests.
func TestImportKDFParamsAreFixed(t *testing.T) {
	src, sadmin := seedSource(t)
	b, err := src.Export(sadmin, ExportOptions{Passphrase: testPass})
	must(t, err)
	dst, dadmin := newKeyedService(t, 0x77)

	for _, kdf := range []BundleKDF{{N: 1 << 20, R: 16, P: 4}, {N: 1 << 16, R: 8, P: 1}, {N: 1 << 15, R: 9, P: 1}, {N: 1 << 15, R: 8, P: 2}} {
		huge := roundTrip(t, b)
		kdf.Name, kdf.Salt = "scrypt", huge.Secrets.KDF.Salt
		huge.Secrets.KDF = &kdf
		start := time.Now()
		_, err := dst.Import(dadmin, huge, ImportOptions{Passphrase: testPass, DryRun: true})
		if err == nil || !strings.Contains(err.Error(), "口令参数") {
			t.Fatalf("kdf %+v accepted: %v", kdf, err)
		}
		if d := time.Since(start); d > time.Second {
			t.Fatalf("kdf %+v refused only after %s", kdf, d)
		}
	}
	// the parameters Dbollo writes still import
	if _, err := dst.Import(dadmin, roundTrip(t, b), ImportOptions{Passphrase: testPass}); err != nil {
		t.Fatal(err)
	}
}

func TestImportNeedsWriteBeforeKDF(t *testing.T) {
	src, sadmin := seedSource(t)
	b, err := src.Export(sadmin, ExportOptions{Passphrase: testPass})
	must(t, err)
	dst, dadmin := newKeyedService(t, 0x78)
	// the apps exist on the target, so nobody may create them
	_, err = dst.Import(dadmin, roundTrip(t, b), ImportOptions{Passphrase: testPass})
	must(t, err)

	vera := addUser(t, dst, dadmin, "vera")
	for _, a := range b.Apps {
		must(t, dst.SetMember(dadmin, a.ID, "vera", RoleViewer))
	}
	tok, err := dst.CreateToken(dadmin, b.Apps[0].ID, "ro", ScopeOpenRead, "")
	must(t, err)
	ro, err := dst.TokenPrincipal(tok.Secret)
	must(t, err)
	stranger := addUser(t, dst, dadmin, "stranger")

	// a wrong passphrase would cost a derivation; these callers are turned
	// away before it, whatever the passphrase
	for name, p := range map[string]*Principal{"viewer": vera, "read-only token": ro, "non-member": stranger} {
		_, err := dst.Import(p, roundTrip(t, b), ImportOptions{Passphrase: "wrong passphrase!", DryRun: true})
		var fe *Forbidden
		if !errors.As(err, &fe) {
			t.Fatalf("%s: want forbidden before deriving the key, got %v", name, err)
		}
	}
	// an editor of one app gets as far as the passphrase check
	must(t, dst.SetMember(dadmin, b.Apps[0].ID, "vera", RoleEditor))
	if _, err := dst.Import(vera, roundTrip(t, b), ImportOptions{Passphrase: "wrong passphrase!", DryRun: true}); err == nil || !strings.Contains(err.Error(), "口令不正确") {
		t.Fatalf("editor: %v", err)
	}
	// without a passphrase nothing is derived, and the plan is shown as before
	if _, err := dst.Import(stranger, roundTrip(t, b), ImportOptions{DryRun: true}); err != nil {
		t.Fatalf("plan without passphrase: %v", err)
	}
}

// The 2026-12-25 security check: ciphertext is not bound to where it is
// stored, Encrypt passed "enc:" input through, and every value was
// decrypted on read. A database dump plus any console account (single
// sign-on creates one on first login) revealed every secret: paste the PRO
// ciphertext into an app of your own and read it back.
func TestPastedCiphertextStaysText(t *testing.T) {
	s, admin := newTestService(t)
	_, err := s.CreateApp(admin, App{ID: "billing"})
	must(t, err)
	pro := Scope{"billing", "PRO", "default", "application"}
	must(t, s.SetItem(admin, pro, ItemInput{Key: "db.password", Value: str("Pr0d-S3cret"), Secret: true}))
	_, err = s.Publish(admin, pro, PublishInput{})
	must(t, err)
	var stolen string
	must(t, s.DB.QueryRow(`SELECT value FROM items WHERE app_id = 'billing' AND env = 'PRO' AND key = 'db.password'`).Scan(&stolen))
	if !strings.HasPrefix(stolen, "enc:") {
		t.Fatalf("stored value %q", stolen)
	}

	eve := addUser(t, s, admin, "eve")
	_, err = s.CreateApp(eve, App{ID: "eve-app"})
	must(t, err)
	sc := Scope{"eve-app", "DEV", "default", "application"}
	leaked := func(v string) bool { return strings.Contains(v, "Pr0d-S3cret") }

	// 1. pasted as a plain value
	must(t, s.SetItem(eve, sc, ItemInput{Key: "plain", Value: &stolen}))
	// 2. pasted as a secret value
	must(t, s.SetItem(eve, sc, ItemInput{Key: "sealed", Value: &stolen, Secret: true}))
	// 3. pasted as a plain value, then marked secret keeping the value
	must(t, s.SetItem(eve, sc, ItemInput{Key: "flipped", Value: &stolen}))
	must(t, s.SetItem(eve, sc, ItemInput{Key: "flipped", Secret: true}))
	// 4. in text mode
	must(t, s.ReplaceText(eve, sc, "plain="+stolen+"\nsealed="+Mask+"\nflipped="+Mask+"\ntext="+stolen+"\n"))

	for _, k := range []string{"plain", "sealed", "flipped", "text"} {
		v, err := s.RevealItem(eve, sc, k)
		must(t, err)
		if leaked(v) || v != stolen {
			t.Fatalf("reveal %s = %q, want the pasted text back", k, v)
		}
	}
	st, err := s.NamespaceState(eve, sc)
	must(t, err)
	for _, it := range st.Items {
		if leaked(it.Value) {
			t.Fatalf("console shows %s = %q", it.Key, it.Value)
		}
	}
	_, err = s.Publish(eve, sc, PublishInput{})
	must(t, err)
	cfg, err := s.FetchConfig(sc, ClientInfo{ID: "t"}, true)
	must(t, err)
	for k, v := range cfg.Configurations {
		if leaked(v) {
			t.Fatalf("client reads %s = %q", k, v)
		}
	}
	b, err := s.Export(eve, ExportOptions{Apps: []string{"eve-app"}, Passphrase: testPass})
	must(t, err)
	raw, _ := json.Marshal(b)
	if leaked(string(raw)) {
		t.Fatal("export holds the plain text")
	}
	dst, dadmin := newKeyedService(t, 0x79)
	_, err = dst.Import(dadmin, roundTrip(t, b), ImportOptions{Passphrase: testPass, Publish: true})
	must(t, err)
	if out, err := dst.FetchConfig(sc, ClientInfo{ID: "t"}, true); err != nil || leaked(fmt.Sprint(out.Configurations)) {
		t.Fatalf("after export and import: %v %v", out, err)
	}
	// the owner still reads the real secret
	if v, err := s.RevealItem(admin, pro, "db.password"); err != nil || v != "Pr0d-S3cret" {
		t.Fatalf("owner reveal %q %v", v, err)
	}
}

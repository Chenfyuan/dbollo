package core

import (
	"errors"
	"strings"
	"testing"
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

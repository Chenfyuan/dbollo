package core

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Chenfyuan/dbollo/server/internal/kms"
	"github.com/Chenfyuan/dbollo/server/internal/secure"
	"github.com/Chenfyuan/dbollo/server/internal/testdb"
)

func localKEK(b byte) *kms.Local {
	k := make([]byte, 32)
	for i := range k {
		k[i] = b + byte(i)
	}
	return kms.NewLocal(k, "test")
}

func fastOpts(o KeyringOptions) KeyringOptions {
	if o.Refresh == 0 {
		o.Refresh = 50 * time.Millisecond
	}
	if o.Grace == 0 {
		o.Grace = time.Millisecond
	}
	if o.Pause == 0 {
		o.Pause = -1
	}
	return o
}

func openRing(t *testing.T, db *DB, o KeyringOptions) *Keyring {
	t.Helper()
	k, err := OpenKeyring(context.Background(), db, fastOpts(o))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// seedSecrets puts a secret in every place secrets are kept: a draft item,
// a release, a change request snapshot and a schedule snapshot.
func seedSecrets(t *testing.T, s *Service, admin *Principal) func(s *Service) {
	t.Helper()
	_, err := s.CreateApp(admin, App{ID: "pay"})
	must(t, err)
	dev := Scope{"pay", "DEV", "default", "application"}
	for i, v := range []string{"pw-0", "pw-1", "pw-2", "pw-3", "pw-4"} {
		must(t, s.SetItem(admin, dev, ItemInput{Key: "db.password" + string(rune('a'+i)), Value: str(v), Secret: true}))
	}
	must(t, s.SetItem(admin, dev, ItemInput{Key: "db.user", Value: str("app")}))
	_, err = s.Publish(admin, dev, PublishInput{Title: "r1"})
	must(t, err)
	must(t, s.SetItem(admin, dev, ItemInput{Key: "db.passworda", Value: str("pw-0b"), Secret: true}))
	_, err = s.Publish(admin, dev, PublishInput{Title: "r2"})
	must(t, err)

	fat := Scope{"pay", "FAT", "default", "application"}
	must(t, s.SetItem(admin, fat, ItemInput{Key: "token", Value: str("sched-secret"), Secret: true}))
	res, err := s.Publish(admin, fat, PublishInput{ScheduleAt: time.Now().Add(time.Hour).UTC().Format(time.RFC3339)})
	must(t, err)
	if res.Schedule == nil {
		t.Fatal("no schedule")
	}
	schedID := res.Schedule.ID

	_, err = s.CreateApp(admin, App{ID: "risk"})
	must(t, err)
	must(t, s.UpdateNamespace(admin, Namespace{App: "risk", Name: "application", RequireApproval: true}))
	pro := Scope{"risk", "PRO", "default", "application"}
	must(t, s.SetItem(admin, pro, ItemInput{Key: "api.key", Value: str("cr-secret"), Secret: true}))
	res, err = s.Publish(admin, pro, PublishInput{Title: "needs review"})
	must(t, err)
	if res.Request == nil {
		t.Fatal("no change request")
	}
	reqID := res.Request.ID

	return func(s *Service) {
		t.Helper()
		admin, err := s.Login("admin", "admin123")
		must(t, err)
		cfg, err := s.FetchConfig(dev, ClientInfo{}, true)
		must(t, err)
		if cfg.Configurations["db.passworda"] != "pw-0b" || cfg.Configurations["db.passworde"] != "pw-4" || cfg.Configurations["db.user"] != "app" {
			t.Fatalf("release content %v", cfg.Configurations)
		}
		v, err := s.RevealItem(admin, fat, "token")
		must(t, err)
		if v != "sched-secret" {
			t.Fatalf("reveal %q", v)
		}
		m, msec, err := s.requestSnapshot(reqID)
		must(t, err)
		pm, err := s.plainMap(m, msec)
		must(t, err)
		if pm["api.key"] != "cr-secret" {
			t.Fatalf("request snapshot %v", pm)
		}
		var snap string
		must(t, s.DB.QueryRow(`SELECT snapshot FROM schedules WHERE id = ?`, schedID).Scan(&snap))
		var sm map[string]string
		must(t, json.Unmarshal([]byte(snap), &sm))
		if pm, err = s.plainMap(sm, []string{"token"}); err != nil || pm["token"] != "sched-secret" {
			t.Fatalf("schedule snapshot %v %v", pm, err)
		}
		// the first release is history: still readable
		var raw string
		must(t, s.DB.QueryRow(`SELECT content FROM releases WHERE app_id = 'pay' AND env = 'DEV' AND version = 1`).Scan(&raw))
		var rm map[string]string
		must(t, json.Unmarshal([]byte(raw), &rm))
		if pm, err = s.plainMap(rm, []string{"db.passworda"}); err != nil || pm["db.passworda"] != "pw-0" {
			t.Fatalf("old release %v %v", pm, err)
		}
	}
}

func TestKeyringFreshDatabase(t *testing.T) {
	db, err := Open(testdb.DSN(t))
	must(t, err)
	defer db.Close()
	k := openRing(t, db, KeyringOptions{Primary: localKEK(1)})
	if k.Cipher().ActiveVersion() != 1 {
		t.Fatalf("a new database should start on data key 1, got %d", k.Cipher().ActiveVersion())
	}
	s, err := NewWithOptions(db, k.Cipher(), Options{Keyring: k})
	must(t, err)
	defer s.Close(context.Background())
	admin, err := s.Login("admin", "admin123")
	must(t, err)
	check := seedSecrets(t, s, admin)
	var raw string
	must(t, db.QueryRow(`SELECT value FROM items WHERE key = 'db.passwordb'`).Scan(&raw))
	if !strings.HasPrefix(raw, "enc:v2:1:") {
		t.Fatalf("value not sealed with data key 1: %s", raw)
	}
	check(s)
	// the data key is stored wrapped, never in the clear
	var wrapped, kcv string
	must(t, db.QueryRow(`SELECT wrapped FROM dbollo_key_wraps WHERE ver = 1`).Scan(&wrapped))
	must(t, db.QueryRow(`SELECT kcv FROM dbollo_keys WHERE ver = 1`).Scan(&kcv))
	if len(wrapped) < 60 || len(kcv) != 32 {
		t.Fatalf("wrap %q kcv %q", wrapped, kcv)
	}
	// a second open reads the same key
	k2 := openRing(t, db, KeyringOptions{Primary: localKEK(1)})
	if p, err := k2.Cipher().Decrypt(raw); err != nil || p != "pw-1" {
		t.Fatalf("reopen: %q %v", p, err)
	}
	// and a wrong master key is refused with a clear message
	if _, err := OpenKeyring(context.Background(), db, fastOpts(KeyringOptions{Primary: localKEK(9)})); err == nil || !strings.Contains(err.Error(), "cannot unwrap data key 1") {
		t.Fatalf("wrong key: %v", err)
	}
}

// legacyService builds a database the way 1.1 did: values sealed directly
// with the master key, no keyring.
func legacyService(t *testing.T, dsn string, key []byte) (*DB, func(s *Service)) {
	t.Helper()
	db, err := Open(dsn)
	must(t, err)
	c, err := secure.NewCipher(key)
	must(t, err)
	s, err := New(db, c)
	must(t, err)
	admin, err := s.Login("admin", "admin123")
	must(t, err)
	check := seedSecrets(t, s, admin)
	s.Close(context.Background())
	var raw string
	must(t, db.QueryRow(`SELECT value FROM items WHERE key = 'db.passwordb'`).Scan(&raw))
	if !strings.HasPrefix(raw, "enc:v1:") {
		t.Fatalf("legacy value %s", raw)
	}
	return db, check
}

func TestKeyringUpgradeRotateReencryptDestroy(t *testing.T) {
	old := localKEK(1)
	db, check := legacyService(t, testdb.DSN(t), old.Key())
	defer db.Close()
	legacyCheck := (func() string { c, _ := secure.NewCipher(old.Key()); return c.KeyCheck() })()

	if _, err := OpenKeyring(context.Background(), db, fastOpts(KeyringOptions{Primary: old})); err == nil || !strings.Contains(err.Error(), "1.1 or earlier") {
		t.Fatalf("upgrade without the old key: %v", err)
	}
	if _, err := OpenKeyring(context.Background(), db, fastOpts(KeyringOptions{Primary: old, Legacy: localKEK(7).Key()})); err == nil || !strings.Contains(err.Error(), "old master key given") {
		t.Fatalf("upgrade with a wrong old key: %v", err)
	}
	k := openRing(t, db, KeyringOptions{Primary: old, Legacy: old.Key()})
	if k.Cipher().ActiveVersion() != 0 || k.Cipher().KeyCheck() != legacyCheck {
		t.Fatal("an upgraded database keeps sealing with its master key (data key 0) until the first rotation")
	}
	// no background loop here: this test drives the re-encryption itself
	s, err := NewWithOptions(db, k.Cipher(), Options{})
	must(t, err)
	s.keyring, k.onChange = k, s.dropAllCache
	defer s.Close(context.Background())
	check(s)
	admin, err := s.Login("admin", "admin123")
	must(t, err)
	// a session made before the upgrade (same derivation) still verifies
	legacyCipher, _ := secure.NewCipher(old.Key())
	var hash string
	must(t, db.QueryRow(`SELECT password_hash FROM users WHERE username = 'admin'`).Scan(&hash))
	oldSession := legacyCipher.SignSession("admin", legacyCipher.SessionStamp(hash), time.Hour)
	if _, err := s.SessionUser(oldSession); err != nil {
		t.Fatal("session from before the upgrade rejected")
	}

	if _, err := s.RotateKey(&Principal{User: "x"}); !errors.Is(err, ErrForbidden) {
		t.Fatal("only administrators rotate keys")
	}
	_, err = s.RotateKey(admin)
	must(t, err)
	if k.Cipher().ActiveVersion() != 1 || k.Cipher().KeyCheck() != secure.KeyringCheck {
		t.Fatalf("after rotation active %d", k.Cipher().ActiveVersion())
	}
	// new writes use the new key, old values still read
	fat := Scope{"pay", "FAT", "default", "application"}
	must(t, s.SetItem(admin, fat, ItemInput{Key: "fresh", Value: str("new-secret"), Secret: true}))
	var raw string
	must(t, db.QueryRow(`SELECT value FROM items WHERE key = 'fresh'`).Scan(&raw))
	if !strings.HasPrefix(raw, "enc:v2:1:") {
		t.Fatalf("new value %s", raw)
	}
	check(s)
	if _, err := s.SessionUser(oldSession); err != nil {
		t.Fatal("a session must survive a rotation until the old key is destroyed")
	}
	newSession, err := s.IssueSession("admin", time.Hour)
	must(t, err)

	if err := k.Destroy(context.Background(), 1); err == nil {
		t.Fatal("destroyed the active key")
	}
	if err := k.Destroy(context.Background(), 0); !errors.Is(err, ErrKeyInUse) {
		t.Fatalf("destroyed a key still in use: %v", err)
	}
	refs, err := k.CountRefs(context.Background())
	must(t, err)
	if refs[0] < 10 || refs[1] != 1 {
		t.Fatalf("refs before re-encryption %v", refs)
	}

	j, err := k.RunReencrypt(context.Background(), "test", false)
	must(t, err)
	if j.Phase != phaseDone || j.Failed != 0 || j.Resealed < 10 || len(j.Remaining) != 0 {
		t.Fatalf("job %+v", j)
	}
	refs, err = k.CountRefs(context.Background())
	must(t, err)
	if refs[0] != 0 || refs[1] < 11 {
		t.Fatalf("refs after re-encryption %v", refs)
	}
	// release checksums identify published content and do not change
	var sum1, sum2 string
	must(t, db.QueryRow(`SELECT checksum FROM releases WHERE app_id = 'pay' AND env = 'DEV' AND version = 2`).Scan(&sum1))
	check(s)
	must(t, db.QueryRow(`SELECT checksum FROM releases WHERE app_id = 'pay' AND env = 'DEV' AND version = 2`).Scan(&sum2))
	if sum1 != sum2 {
		t.Fatal("checksum changed")
	}
	// running it again is a no-op
	j, err = k.RunReencrypt(context.Background(), "test", false)
	must(t, err)
	if j.Phase != phaseDone {
		t.Fatal(j.Phase)
	}

	must(t, k.Destroy(context.Background(), 0))
	if _, err := db.Exec(`SELECT 1`); err != nil {
		t.Fatal(err)
	}
	var n int
	must(t, db.QueryRow(`SELECT COUNT(*) FROM dbollo_key_wraps WHERE ver = 0`).Scan(&n))
	if n != 0 {
		t.Fatal("wraps of a destroyed key must be deleted")
	}
	check(s)
	if _, err := s.SessionUser(oldSession); err == nil {
		t.Fatal("sessions signed with a destroyed key must end")
	}
	if _, err := s.SessionUser(newSession); err != nil {
		t.Fatal(err)
	}
	// reopening needs only the primary key now
	k2 := openRing(t, db, KeyringOptions{Primary: old})
	if v := k2.Cipher().Versions(); len(v) != 1 || v[0] != 1 {
		t.Fatalf("versions %v", v)
	}
	st, err := k2.Status(context.Background(), true)
	must(t, err)
	if st.Active != 1 || len(st.Keys) != 2 || st.Keys[0].State != KeyDestroyed || *st.Keys[1].Values < 11 {
		t.Fatalf("status %+v", st)
	}
}

func TestKeyringReplicasAndResume(t *testing.T) {
	dsn := testdb.DSN(t)
	if testdb.Kind() == "sqlite" {
		dsn = filepath.Join(t.TempDir(), "shared.db")
	}
	kek := localKEK(3)
	db, check := legacyService(t, dsn, kek.Key())
	defer db.Close()
	a := openRing(t, db, KeyringOptions{Primary: kek, Legacy: kek.Key(), Batch: 2, Pause: 30 * time.Millisecond})
	dbB, err := Open(dsn)
	must(t, err)
	defer dbB.Close()
	b := openRing(t, dbB, KeyringOptions{Primary: kek, Batch: 2})

	v, err := a.Rotate(context.Background())
	must(t, err)
	time.Sleep(5 * time.Millisecond) // past the grace period
	sealed, err := a.Cipher().Encrypt("from-a")
	must(t, err)
	// replica B has not reloaded yet: it loads the new key on demand
	if p, err := b.Cipher().Decrypt(sealed); err != nil || p != "from-a" {
		t.Fatalf("replica decrypt: %q %v", p, err)
	}
	if b.Cipher().ActiveVersion() != v {
		t.Fatal("replica did not pick up the new active key")
	}

	// interrupt the re-encryption part way, then resume it from B
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	j, err := a.RunReencrypt(ctx, "a", false)
	cancel()
	if !errors.Is(err, context.DeadlineExceeded) || j.Phase == phaseDone || j.Resealed == 0 {
		t.Fatalf("interrupted job: %v %+v", err, j)
	}
	first := j.Resealed
	j, err = b.RunReencrypt(context.Background(), "b", false)
	must(t, err)
	if j.Phase != phaseDone || j.Resealed <= first || j.Failed != 0 {
		t.Fatalf("resumed job %+v", j)
	}
	refs, err := b.CountRefs(context.Background())
	must(t, err)
	if refs[0] != 0 {
		t.Fatalf("left on the old key after resume: %v", refs)
	}
	// only one runner at a time
	if _, err := a.Rotate(context.Background()); err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * time.Millisecond) // past the grace period
	ok, err := a.lease("a")
	must(t, err)
	if !ok {
		t.Fatal("lease")
	}
	if _, err := b.RunReencrypt(context.Background(), "b", false); !errors.Is(err, ErrReencryptBusy) {
		t.Fatalf("second runner: %v", err)
	}
	a.releaseLease("a")
	sB, err := NewWithOptions(dbB, b.Cipher(), Options{Keyring: b})
	must(t, err)
	defer sB.Close(context.Background())
	check(sB)

}

func TestKeyringBackgroundReencryptAndCaches(t *testing.T) {
	kek := localKEK(5)
	db, check := legacyService(t, testdb.DSN(t), kek.Key())
	defer db.Close()
	k := openRing(t, db, KeyringOptions{Primary: kek, Legacy: kek.Key(), Grace: 150 * time.Millisecond})
	s, err := NewWithOptions(db, k.Cipher(), Options{Keyring: k})
	must(t, err)
	defer s.Close(context.Background())
	check(s) // fills the fetch caches with releases sealed by data key 0
	admin, _ := s.Login("admin", "admin123")
	_, err = s.RotateKey(admin)
	must(t, err)
	deadline := time.Now().Add(10 * time.Second)
	for {
		st, err := s.KeyStatus(admin, false)
		must(t, err)
		if st.Reencrypt != nil && st.Reencrypt.Phase == phaseDone {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("background re-encryption did not finish: %+v", st.Reencrypt)
		}
		time.Sleep(50 * time.Millisecond)
	}
	must(t, k.Destroy(context.Background(), 0))
	// cached releases still holding data key 0 values were dropped
	dev := Scope{"pay", "DEV", "default", "application"}
	cfg, err := s.FetchConfig(dev, ClientInfo{IP: "10.0.0.9"}, true)
	must(t, err)
	if cfg.Configurations["db.passworda"] != "pw-0b" {
		t.Fatal(cfg.Configurations)
	}
	check(s)
}

func TestKeyringMoveKEKAndRecover(t *testing.T) {
	db, err := Open(testdb.DSN(t))
	must(t, err)
	defer db.Close()
	dir := t.TempDir()
	rec, err := kms.GenerateRSA(filepath.Join(dir, "r.pem"), filepath.Join(dir, "r.pub.pem"))
	must(t, err)
	recPub, err := kms.LoadRSAPublic(filepath.Join(dir, "r.pub.pem"))
	must(t, err)
	a, b, c := localKEK(10), localKEK(20), localKEK(30)
	ka := openRing(t, db, KeyringOptions{Primary: a, Recovery: []kms.KEK{recPub}})
	sealed, err := ka.Cipher().Encrypt("keep-me")
	must(t, err)
	st, _ := ka.Status(context.Background(), false)
	if len(st.Keys[0].WrappedBy) != 2 || len(st.Warnings) != 0 {
		t.Fatalf("status %+v", st)
	}

	// move to B: B alone cannot open it, B with A as previous can, and
	// adds its own wrap
	if _, err := OpenKeyring(context.Background(), db, fastOpts(KeyringOptions{Primary: b})); err == nil {
		t.Fatal("opened with an unrelated key")
	}
	kb := openRing(t, db, KeyringOptions{Primary: b, Previous: []kms.KEK{a}, Recovery: []kms.KEK{recPub}})
	gone, err := kb.PruneWraps(context.Background())
	must(t, err)
	if len(gone) != 1 || !strings.Contains(gone[0], a.ID()) {
		t.Fatalf("pruned %v", gone)
	}
	kb2 := openRing(t, db, KeyringOptions{Primary: b})
	if p, err := kb2.Cipher().Decrypt(sealed); err != nil || p != "keep-me" {
		t.Fatalf("after move: %q %v", p, err)
	}
	if _, err := OpenKeyring(context.Background(), db, fastOpts(KeyringOptions{Primary: a})); err == nil {
		t.Fatal("old key still opens the keyring after pruning")
	}

	// B is lost: recover with the offline private key onto C
	kc := openRing(t, db, KeyringOptions{Primary: c, Previous: []kms.KEK{rec}})
	if p, err := kc.Cipher().Decrypt(sealed); err != nil || p != "keep-me" {
		t.Fatalf("recovered: %q %v", p, err)
	}
	must(t, nil)
	if _, err := kc.PruneWraps(context.Background()); err != nil {
		t.Fatal(err)
	}
	if st, _ := openRing(t, db, KeyringOptions{Primary: c}).Status(context.Background(), false); len(st.Keys[0].WrappedBy) != 1 {
		t.Fatalf("after recovery %+v", st.Keys)
	}
	if _, err := recPub.Unwrap(context.Background(), "", "", ""); !errors.Is(err, kms.ErrWrapOnly) {
		t.Fatal("a public recovery key must not unwrap")
	}
}

func TestRotateDuringReencrypt(t *testing.T) {
	kek := localKEK(7)
	db, check := legacyService(t, testdb.DSN(t), kek.Key())
	defer db.Close()
	k := openRing(t, db, KeyringOptions{Primary: kek, Legacy: kek.Key(), Batch: 1, Pause: 40 * time.Millisecond})
	_, err := k.Rotate(context.Background())
	must(t, err)
	time.Sleep(5 * time.Millisecond)
	done := make(chan *ReencryptJob)
	go func() {
		j, err := k.RunReencrypt(context.Background(), "first", false)
		if err != nil {
			t.Error(err)
		}
		done <- j
	}()
	time.Sleep(150 * time.Millisecond)
	v, err := k.Rotate(context.Background())
	must(t, err)
	j := <-done
	if j == nil || j.Target != v || j.Phase != phaseWaiting {
		t.Fatalf("the first run should hand over to the newer rotation: %+v", j)
	}
	time.Sleep(5 * time.Millisecond)
	k.opt.Pause = -1
	j, err = k.RunReencrypt(context.Background(), "second", false)
	must(t, err)
	if j.Phase != phaseDone || j.Target != v || len(j.Remaining) != 0 {
		t.Fatalf("job %+v", j)
	}
	refs, err := k.CountRefs(context.Background())
	must(t, err)
	for ver, n := range refs {
		if ver != v && n > 0 {
			t.Fatalf("values left on data key %d: %v", ver, refs)
		}
	}
	must(t, k.Destroy(context.Background(), 0))
	must(t, k.Destroy(context.Background(), 1))
	s, err := NewWithOptions(db, k.Cipher(), Options{})
	must(t, err)
	defer s.Close(context.Background())
	check(s)
}

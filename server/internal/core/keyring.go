package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Chenfyuan/dbollo/server/internal/kms"
	"github.com/Chenfyuan/dbollo/server/internal/secure"
)

// The keyring keeps the data keys that seal secret values, in the database
// shared by every replica (envelope encryption):
//
//	dbollo_keys       one row per data key version: active (exactly one),
//	                  retired (still decrypts, no longer encrypts) or
//	                  destroyed (gone for good)
//	dbollo_key_wraps  the data key itself, wrapped by one or more key
//	                  encryption keys (KEKs): the primary (a local master key,
//	                  Vault or AWS KMS), recovery public keys, and while
//	                  migrating, the previous primary
//	dbollo_key_jobs   progress of the background re-encryption after a
//	                  rotation, so it resumes where it stopped
//
// Data key 0 is the master key of versions before 1.2, which sealed values
// directly ("enc:v1:"). On upgrade it is imported as data key 0, so nothing
// has to be re-encrypted and an older binary can still read the database
// until the first rotation.

// Key states.
const (
	KeyActive    = "active"
	KeyRetired   = "retired"
	KeyDestroyed = "destroyed"
)

// KeyringOptions configure OpenKeyring.
type KeyringOptions struct {
	// Primary wraps new data keys and receives a wrap of every key.
	Primary kms.KEK
	// Previous KEKs are only used to unwrap (moving from one KEK to
	// another, or recovering with the RSA private key).
	Previous []kms.KEK
	// Recovery KEKs (RSA public keys) receive a wrap of every data key.
	Recovery []kms.KEK
	// Legacy is the master key of versions before 1.2, imported as data key
	// 0 when an existing database is opened for the first time.
	Legacy []byte
	// Refresh is how often a replica rereads the keyring (default 10s).
	Refresh time.Duration
	// Grace is how long after a rotation re-encryption waits, so every
	// replica has started sealing with the new key (default 2×Refresh+5s).
	Grace time.Duration
	// Batch and Pause pace re-encryption (default 200 rows, 20ms).
	Batch int
	Pause time.Duration
}

// Keyring loads and manages data keys. It is safe for concurrent use.
type Keyring struct {
	db  *DB
	opt KeyringOptions
	c   *secure.Cipher

	mu       sync.Mutex // serializes reloads
	plain    map[uint32][]byte
	meta     map[uint32]keyRow
	lastMiss time.Time
	onChange func()
	opened   []string // wraps added when the keyring was opened
}

type keyRow struct {
	Version     uint32
	State       string
	KCV         string
	CreatedAt   int64
	ActivatedAt int64
	RetiredAt   int64
	DestroyedAt int64
}

// keyTables are created by the keyring itself (not by the schema
// migrations), so a database is upgraded the first time a 1.2 binary opens
// it, whatever else changed in between.
var keyTables = map[Dialect]string{
	SQLite: `
CREATE TABLE IF NOT EXISTS dbollo_keys(ver INTEGER PRIMARY KEY, state TEXT NOT NULL, kcv TEXT NOT NULL,
  created_at INTEGER NOT NULL, activated_at INTEGER NOT NULL DEFAULT 0, retired_at INTEGER NOT NULL DEFAULT 0,
  destroyed_at INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS dbollo_key_wraps(ver INTEGER NOT NULL, kek TEXT NOT NULL, wrapped TEXT NOT NULL,
  created_at INTEGER NOT NULL, PRIMARY KEY(ver, kek));
CREATE TABLE IF NOT EXISTS dbollo_key_jobs(name TEXT PRIMARY KEY, state TEXT NOT NULL,
  lease_by TEXT NOT NULL DEFAULT '', lease_until INTEGER NOT NULL DEFAULT 0, updated_at INTEGER NOT NULL)`,
	Postgres: `
CREATE TABLE IF NOT EXISTS dbollo_keys(ver BIGINT PRIMARY KEY, state TEXT NOT NULL, kcv TEXT NOT NULL,
  created_at BIGINT NOT NULL, activated_at BIGINT NOT NULL DEFAULT 0, retired_at BIGINT NOT NULL DEFAULT 0,
  destroyed_at BIGINT NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS dbollo_key_wraps(ver BIGINT NOT NULL, kek TEXT NOT NULL, wrapped TEXT NOT NULL,
  created_at BIGINT NOT NULL, PRIMARY KEY(ver, kek));
CREATE TABLE IF NOT EXISTS dbollo_key_jobs(name TEXT PRIMARY KEY, state TEXT NOT NULL,
  lease_by TEXT NOT NULL DEFAULT '', lease_until BIGINT NOT NULL DEFAULT 0, updated_at BIGINT NOT NULL)`,
	MySQL: `
CREATE TABLE IF NOT EXISTS dbollo_keys(ver BIGINT NOT NULL PRIMARY KEY, state VARCHAR(16) NOT NULL, kcv VARCHAR(64) NOT NULL,
  created_at BIGINT NOT NULL, activated_at BIGINT NOT NULL DEFAULT 0, retired_at BIGINT NOT NULL DEFAULT 0,
  destroyed_at BIGINT NOT NULL DEFAULT 0
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;
CREATE TABLE IF NOT EXISTS dbollo_key_wraps(ver BIGINT NOT NULL, kek VARCHAR(255) NOT NULL, wrapped TEXT NOT NULL,
  created_at BIGINT NOT NULL, PRIMARY KEY(ver, kek)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;
CREATE TABLE IF NOT EXISTS dbollo_key_jobs(name VARCHAR(64) NOT NULL PRIMARY KEY, state TEXT NOT NULL,
  lease_by VARCHAR(160) NOT NULL DEFAULT '', lease_until BIGINT NOT NULL DEFAULT 0, updated_at BIGINT NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin`,
}

func dekAAD(v uint32) string { return "dbollo-dek:v" + strconv.FormatUint(uint64(v), 10) }

// OpenKeyring loads the data keys, creating the keyring on first use: a new
// database gets a random data key 1; an existing one imports its master key
// as data key 0. Every data key is then given a wrap under the primary KEK
// and each recovery key if it lacks one.
func OpenKeyring(ctx context.Context, db *DB, opt KeyringOptions) (*Keyring, error) {
	if opt.Primary == nil {
		return nil, errors.New("keyring: no primary key encryption key")
	}
	if opt.Refresh <= 0 {
		opt.Refresh = 10 * time.Second
	}
	if opt.Grace <= 0 {
		opt.Grace = 2*opt.Refresh + 5*time.Second
	}
	if opt.Batch <= 0 {
		opt.Batch = 200
	}
	if opt.Pause < 0 {
		opt.Pause = 0
	} else if opt.Pause == 0 {
		opt.Pause = 20 * time.Millisecond
	}
	k := &Keyring{db: db, opt: opt, c: &secure.Cipher{}, plain: map[uint32][]byte{}, meta: map[uint32]keyRow{}}
	var err error
	err = db.WithInitLock(func() error {
		for _, s := range splitSQL(keyTables[db.Dialect]) {
			if _, err := db.DB.Exec(s); err != nil {
				return fmt.Errorf("keyring tables: %w", err)
			}
		}
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM dbollo_keys`).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return k.create(ctx)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if _, err := k.reload(ctx); err != nil {
		return nil, err
	}
	if k.opened, err = k.ensureWraps(ctx); err != nil {
		return nil, err
	}
	k.c.OnUnknownKey(k.miss)
	return k, nil
}

// Cipher is the cipher backed by this keyring.
func (k *Keyring) Cipher() *secure.Cipher { return k.c }

// Primary describes the primary KEK.
func (k *Keyring) Primary() kms.KEK { return k.opt.Primary }

func nowMS() int64 { return time.Now().UnixMilli() }

// create sets up the keyring of a database that has none.
func (k *Keyring) create(ctx context.Context) error {
	var users int
	if err := k.db.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&users); err != nil {
		return err
	}
	var ver uint32 = 1
	var dek []byte
	if users > 0 {
		// written by a version before 1.2: its master key becomes data key 0
		if k.opt.Legacy == nil {
			return errors.New("this database was written by Dbollo 1.1 or earlier, so its secrets are sealed with the old master key: start once with that key (DBOLLO_MASTER_KEY, -master-key-file or data/master.key, or as -previous-kms env://VAR or file:///path) so it can be imported as data key 0")
		}
		if err := k.checkLegacy(k.opt.Legacy); err != nil {
			return err
		}
		ver, dek = 0, k.opt.Legacy
	} else {
		var err error
		if dek, err = secure.NewDataKey(); err != nil {
			return err
		}
	}
	wraps, err := k.wrapAll(ctx, ver, dek)
	if err != nil {
		return err
	}
	now := nowMS()
	tx, err := k.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO dbollo_keys(ver, state, kcv, created_at, activated_at) VALUES(?,?,?,?,?)`, ver, KeyActive, secure.KeyCheckValue(ver, dek), now, now); err != nil {
		return err
	}
	for id, w := range wraps {
		if _, err := tx.Exec(`INSERT INTO dbollo_key_wraps(ver, kek, wrapped, created_at) VALUES(?,?,?,?)`, ver, id, w, now); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if ver == 0 {
		log.Printf("keyring: imported the existing master key as data key 0, wrapped by %s", k.opt.Primary)
	} else {
		log.Printf("keyring: created data key 1, wrapped by %s", k.opt.Primary)
	}
	return nil
}

// checkLegacy makes sure the old master key really is the one the data was
// sealed with before importing it: against the replicas' key fingerprint,
// or by opening one sealed value.
func (k *Keyring) checkLegacy(key []byte) error {
	c, err := secure.NewCipher(key)
	if err != nil {
		return err
	}
	if k.db.Clustered() {
		var got string
		err := k.db.QueryRow(`SELECT v FROM dbollo_meta WHERE k = 'key_check'`).Scan(&got)
		if err == nil && got != c.KeyCheck() {
			return errors.New("the old master key given does not match the one this database was set up with")
		}
	}
	var v string
	err = k.db.QueryRow(`SELECT value FROM items WHERE secret = 1 AND value LIKE 'enc:v1:%' LIMIT 1`).Scan(&v)
	if err == nil {
		if _, err := c.Decrypt(v); err != nil {
			return errors.New("the old master key given cannot decrypt this database's secrets: it is not the key they were sealed with")
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	return nil
}

// wrapAll wraps dek under the primary and every recovery KEK.
func (k *Keyring) wrapAll(ctx context.Context, ver uint32, dek []byte) (map[string]string, error) {
	out := map[string]string{}
	for _, kek := range append([]kms.KEK{k.opt.Primary}, k.opt.Recovery...) {
		w, err := kek.Wrap(ctx, dek, dekAAD(ver))
		if err != nil {
			return nil, fmt.Errorf("wrap data key %d with %s: %w", ver, kek, err)
		}
		out[kek.ID()] = w
	}
	return out, nil
}

type wrapRow struct {
	Version uint32
	KEK     string
	Wrapped string
}

func (k *Keyring) rows() ([]keyRow, []wrapRow, error) {
	rs, err := k.db.Query(`SELECT ver, state, kcv, created_at, activated_at, retired_at, destroyed_at FROM dbollo_keys ORDER BY ver`)
	if err != nil {
		return nil, nil, err
	}
	var keys []keyRow
	for rs.Next() {
		var r keyRow
		if err := rs.Scan(&r.Version, &r.State, &r.KCV, &r.CreatedAt, &r.ActivatedAt, &r.RetiredAt, &r.DestroyedAt); err != nil {
			rs.Close()
			return nil, nil, err
		}
		keys = append(keys, r)
	}
	rs.Close()
	if err := rs.Err(); err != nil {
		return nil, nil, err
	}
	ws, err := k.db.Query(`SELECT ver, kek, wrapped FROM dbollo_key_wraps ORDER BY ver, kek`)
	if err != nil {
		return nil, nil, err
	}
	defer ws.Close()
	var wraps []wrapRow
	for ws.Next() {
		var w wrapRow
		if err := ws.Scan(&w.Version, &w.KEK, &w.Wrapped); err != nil {
			return nil, nil, err
		}
		wraps = append(wraps, w)
	}
	return keys, wraps, ws.Err()
}

// unwrap opens one of the wraps of a data key with a configured KEK,
// primary first.
func (k *Keyring) unwrap(ctx context.Context, r keyRow, wraps []wrapRow) ([]byte, error) {
	var tried []string
	for _, kek := range append([]kms.KEK{k.opt.Primary}, k.opt.Previous...) {
		for _, w := range wraps {
			if w.Version != r.Version || !kek.Owns(w.KEK) {
				continue
			}
			dek, err := kek.Unwrap(ctx, w.KEK, w.Wrapped, dekAAD(r.Version))
			if err != nil {
				tried = append(tried, err.Error())
				continue
			}
			if len(dek) != 32 || secure.KeyCheckValue(r.Version, dek) != r.KCV {
				tried = append(tried, fmt.Sprintf("%s: unwrapped key fails its check value", w.KEK))
				continue
			}
			return dek, nil
		}
	}
	var have []string
	for _, w := range wraps {
		if w.Version == r.Version {
			have = append(have, w.KEK)
		}
	}
	msg := fmt.Sprintf("cannot unwrap data key %d: it is wrapped by [%s] and the keys configured here are [%s]",
		r.Version, strings.Join(have, ", "), strings.Join(k.kekIDs(), ", "))
	if len(tried) > 0 {
		msg += " (" + strings.Join(tried, "; ") + ")"
	}
	return nil, errors.New(msg)
}

func (k *Keyring) kekIDs() []string {
	var out []string
	for _, kek := range append([]kms.KEK{k.opt.Primary}, k.opt.Previous...) {
		out = append(out, kek.ID())
	}
	return out
}

// reload rereads the keyring and updates the cipher. It reports whether
// the set of keys or the active key changed.
func (k *Keyring) reload(ctx context.Context) (bool, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	keys, wraps, err := k.rows()
	if err != nil {
		return false, err
	}
	plain := map[uint32][]byte{}
	meta := map[uint32]keyRow{}
	active, haveActive := uint32(0), false
	for _, r := range keys {
		meta[r.Version] = r
		if r.State == KeyDestroyed {
			continue
		}
		dek, ok := k.plain[r.Version]
		if !ok {
			if dek, err = k.unwrap(ctx, r, wraps); err != nil {
				return false, err
			}
		}
		plain[r.Version] = dek
		if r.State == KeyActive && (!haveActive || r.Version > active) {
			active, haveActive = r.Version, true
		}
	}
	if !haveActive {
		return false, errors.New("keyring: no active data key")
	}
	changed := len(plain) != len(k.plain) || k.c.ActiveVersion() != active || len(k.plain) == 0
	for v := range plain {
		if _, ok := k.plain[v]; !ok {
			changed = true
		}
	}
	if changed {
		if err := k.c.SetKeys(active, plain); err != nil {
			return false, err
		}
	}
	k.plain, k.meta = plain, meta
	if changed && k.onChange != nil {
		k.onChange()
	}
	return changed, nil
}

// Reload rereads the keyring now.
func (k *Keyring) Reload(ctx context.Context) error {
	_, err := k.reload(ctx)
	return err
}

// miss is called by the cipher for a value sealed with a key it lacks, for
// instance one another replica just created. One reload a second at most.
func (k *Keyring) miss(uint32) bool {
	k.mu.Lock()
	if time.Since(k.lastMiss) < time.Second {
		k.mu.Unlock()
		return false
	}
	k.lastMiss = time.Now()
	k.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	changed, err := k.reload(ctx)
	if err != nil {
		log.Printf("keyring: reload: %v", err)
	}
	return changed
}

// ensureWraps gives every live data key a wrap under the primary KEK and
// each recovery key. It returns the ids of the wraps added.
func (k *Keyring) ensureWraps(ctx context.Context) ([]string, error) {
	k.mu.Lock()
	plain := k.plain
	k.mu.Unlock()
	_, wraps, err := k.rows()
	if err != nil {
		return nil, err
	}
	have := map[string]bool{}
	for _, w := range wraps {
		have[strconv.FormatUint(uint64(w.Version), 10)+"\x00"+w.KEK] = true
	}
	var added []string
	for ver, dek := range plain {
		for _, kek := range append([]kms.KEK{k.opt.Primary}, k.opt.Recovery...) {
			if have[strconv.FormatUint(uint64(ver), 10)+"\x00"+kek.ID()] {
				continue
			}
			w, err := kek.Wrap(ctx, dek, dekAAD(ver))
			if err != nil {
				return added, fmt.Errorf("wrap data key %d with %s: %w", ver, kek, err)
			}
			if _, err := k.db.Exec(`INSERT INTO dbollo_key_wraps(ver, kek, wrapped, created_at) VALUES(?,?,?,?)
				ON CONFLICT(ver, kek) DO UPDATE SET kek = excluded.kek`, ver, kek.ID(), w, nowMS()); err != nil {
				return added, err
			}
			added = append(added, fmt.Sprintf("data key %d -> %s", ver, kek.ID()))
		}
	}
	sort.Strings(added)
	for _, a := range added {
		log.Printf("keyring: wrapped %s", a)
	}
	return added, nil
}

// Rewrap makes sure every data key is wrapped by the primary KEK and each
// recovery key, and for a Vault Transit primary moves its wraps to the
// newest Transit key version. Data is not re-encrypted.
func (k *Keyring) Rewrap(ctx context.Context) ([]string, error) {
	added, err := k.ensureWraps(ctx)
	added = append(append([]string(nil), k.opened...), added...)
	if err != nil {
		return added, err
	}
	t, ok := k.opt.Primary.(*kms.VaultTransit)
	if !ok {
		return added, nil
	}
	_, wraps, err := k.rows()
	if err != nil {
		return added, err
	}
	for _, w := range wraps {
		if w.KEK != t.ID() {
			continue
		}
		nw, err := t.Rewrap(ctx, w.Wrapped)
		if err != nil {
			return added, err
		}
		if nw != w.Wrapped {
			if _, err := k.db.Exec(`UPDATE dbollo_key_wraps SET wrapped = ?, created_at = ? WHERE ver = ? AND kek = ? AND wrapped = ?`, nw, nowMS(), w.Version, w.KEK, w.Wrapped); err != nil {
				return added, err
			}
			added = append(added, fmt.Sprintf("data key %d -> %s (newest Transit key version)", w.Version, t.ID()))
		}
	}
	return added, nil
}

// PruneWraps deletes wraps under KEKs that are neither the primary nor a
// recovery key, for data keys that do have a primary wrap: the last step of
// moving to a new KEK, after which the old one can be thrown away.
func (k *Keyring) PruneWraps(ctx context.Context) ([]string, error) {
	keep := map[string]bool{k.opt.Primary.ID(): true}
	for _, r := range k.opt.Recovery {
		keep[r.ID()] = true
	}
	_, wraps, err := k.rows()
	if err != nil {
		return nil, err
	}
	primary := map[uint32]bool{}
	for _, w := range wraps {
		if w.KEK == k.opt.Primary.ID() {
			primary[w.Version] = true
		}
	}
	var gone []string
	for _, w := range wraps {
		if keep[w.KEK] || !primary[w.Version] {
			continue
		}
		if _, err := k.db.Exec(`DELETE FROM dbollo_key_wraps WHERE ver = ? AND kek = ?`, w.Version, w.KEK); err != nil {
			return gone, err
		}
		gone = append(gone, fmt.Sprintf("data key %d wrap under %s", w.Version, w.KEK))
	}
	return gone, nil
}

// ErrRotationRunning means another rotation committed first.
var ErrRotationRunning = errors.New("another key rotation just happened; check the status and try again")

// Rotate creates a new data key and makes it active. The previous active
// key is retired: it still decrypts, and a background job re-encrypts every
// value with the new key once every replica has picked it up.
func (k *Keyring) Rotate(ctx context.Context) (uint32, error) {
	var maxV sql.NullInt64
	if err := k.db.QueryRow(`SELECT MAX(ver) FROM dbollo_keys`).Scan(&maxV); err != nil {
		return 0, err
	}
	ver := uint32(maxV.Int64 + 1)
	dek, err := secure.NewDataKey()
	if err != nil {
		return 0, err
	}
	wraps, err := k.wrapAll(ctx, ver, dek)
	if err != nil {
		return 0, err
	}
	now := nowMS()
	tx, err := k.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var again sql.NullInt64
	if err := tx.QueryRow(`SELECT MAX(ver) FROM dbollo_keys`).Scan(&again); err != nil {
		return 0, err
	}
	if again.Int64 != maxV.Int64 {
		return 0, ErrRotationRunning
	}
	if _, err := tx.Exec(`UPDATE dbollo_keys SET state = ?, retired_at = ? WHERE state = ?`, KeyRetired, now, KeyActive); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`INSERT INTO dbollo_keys(ver, state, kcv, created_at, activated_at) VALUES(?,?,?,?,?)`, ver, KeyActive, secure.KeyCheckValue(ver, dek), now, now); err != nil {
		return 0, err
	}
	for id, w := range wraps {
		if _, err := tx.Exec(`INSERT INTO dbollo_key_wraps(ver, kek, wrapped, created_at) VALUES(?,?,?,?)`, ver, id, w, now); err != nil {
			return 0, err
		}
	}
	job, _ := json.Marshal(ReencryptJob{Target: ver, Phase: phaseWaiting, RequestedAt: now})
	// a new job; clearing the lease stops a runner still working on the
	// previous rotation (its next save finds the lease gone)
	if _, err := tx.Exec(`INSERT INTO dbollo_key_jobs(name, state, lease_by, lease_until, updated_at) VALUES('reencrypt', ?, '', 0, ?)
		ON CONFLICT(name) DO UPDATE SET state = excluded.state, lease_by = excluded.lease_by, lease_until = excluded.lease_until, updated_at = excluded.updated_at`, string(job), now); err != nil {
		return 0, err
	}
	if k.db.Clustered() {
		// replicas of versions before 1.2 cannot read the new key: make
		// them refuse to start instead of failing on every secret
		if _, err := tx.Exec(`INSERT INTO dbollo_meta(k, v) VALUES('key_check', ?) ON CONFLICT(k) DO UPDATE SET v = excluded.v`, secure.KeyringCheck); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	log.Printf("keyring: rotated to data key %d", ver)
	_, err = k.reload(ctx)
	return ver, err
}

// ErrKeyInUse means a data key still seals some values.
var ErrKeyInUse = errors.New("data key still in use")

// Destroy deletes a retired data key for good. It refuses while any value
// is still sealed with it, and until the grace period since its retirement
// has passed (so no replica can still be sealing with it).
func (k *Keyring) Destroy(ctx context.Context, ver uint32) error {
	var r keyRow
	err := k.db.QueryRow(`SELECT ver, state, retired_at FROM dbollo_keys WHERE ver = ?`, ver).Scan(&r.Version, &r.State, &r.RetiredAt)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("no data key %d", ver)
	}
	if err != nil {
		return err
	}
	switch r.State {
	case KeyDestroyed:
		return fmt.Errorf("data key %d is already destroyed", ver)
	case KeyActive:
		return fmt.Errorf("data key %d is the active key: rotate first", ver)
	}
	if wait := time.Until(time.UnixMilli(r.RetiredAt).Add(k.opt.Grace)); wait > 0 {
		return fmt.Errorf("data key %d was retired moments ago: wait %s so every replica has stopped using it", ver, wait.Round(time.Second))
	}
	refs, err := k.CountRefs(ctx)
	if err != nil {
		return err
	}
	if n := refs[ver]; n > 0 {
		return fmt.Errorf("%w: %d values are still sealed with data key %d; let the re-encryption finish (dbollo keys status)", ErrKeyInUse, n, ver)
	}
	tx, err := k.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM dbollo_key_wraps WHERE ver = ?`, ver); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE dbollo_keys SET state = ?, destroyed_at = ? WHERE ver = ?`, KeyDestroyed, nowMS(), ver); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	log.Printf("keyring: destroyed data key %d", ver)
	_, err = k.reload(ctx)
	return err
}

// ---------- status ----------

// KeyInfo describes one data key.
type KeyInfo struct {
	Version     uint32   `json:"version"`
	State       string   `json:"state"`
	CreatedAt   int64    `json:"createdAt"`
	ActivatedAt int64    `json:"activatedAt,omitempty"`
	RetiredAt   int64    `json:"retiredAt,omitempty"`
	DestroyedAt int64    `json:"destroyedAt,omitempty"`
	WrappedBy   []string `json:"wrappedBy"`
	Values      *int     `json:"values,omitempty"` // values sealed with it, when counted
}

// KeyStatus is the state of the keyring.
type KeyStatus struct {
	Primary    string        `json:"primary"`
	PrimaryID  string        `json:"primaryId"`
	Recovery   []string      `json:"recovery"`
	Active     uint32        `json:"active"`
	Keys       []KeyInfo     `json:"keys"`
	Reencrypt  *ReencryptJob `json:"reencrypt,omitempty"`
	Warnings   []string      `json:"warnings"`
	Plaintext  *int          `json:"plaintextSecrets,omitempty"` // secret items stored unsealed, when counted
	CountedRef bool          `json:"counted"`
}

// Status reports the keyring. With count it also scans the data to count
// the values sealed with each key.
func (k *Keyring) Status(ctx context.Context, count bool) (*KeyStatus, error) {
	keys, wraps, err := k.rows()
	if err != nil {
		return nil, err
	}
	st := &KeyStatus{Primary: k.opt.Primary.String(), PrimaryID: k.opt.Primary.ID(), Active: k.c.ActiveVersion(), Recovery: []string{}, Warnings: []string{}}
	for _, r := range k.opt.Recovery {
		st.Recovery = append(st.Recovery, r.String())
	}
	var refs map[uint32]int
	if count {
		if refs, err = k.CountRefs(ctx); err != nil {
			return nil, err
		}
		st.CountedRef = true
		n := refs[plainSecretMarker]
		st.Plaintext = &n
	}
	for _, r := range keys {
		ki := KeyInfo{Version: r.Version, State: r.State, CreatedAt: r.CreatedAt, ActivatedAt: r.ActivatedAt, RetiredAt: r.RetiredAt, DestroyedAt: r.DestroyedAt, WrappedBy: []string{}}
		primary := false
		for _, w := range wraps {
			if w.Version == r.Version {
				ki.WrappedBy = append(ki.WrappedBy, w.KEK)
				primary = primary || w.KEK == k.opt.Primary.ID()
			}
		}
		if count {
			n := refs[r.Version]
			ki.Values = &n
		}
		if r.State != KeyDestroyed && !primary {
			st.Warnings = append(st.Warnings, fmt.Sprintf("data key %d has no wrap under the primary key %s: run dbollo keys rewrap", r.Version, k.opt.Primary.ID()))
		}
		if r.State != KeyDestroyed && len(ki.WrappedBy) == 1 && len(k.opt.Recovery) == 0 {
			st.Warnings = append(st.Warnings, fmt.Sprintf("data key %d is wrapped by one key only (%s): if that key is lost, its secrets are lost; keep a backup of it or add a recovery key", r.Version, ki.WrappedBy[0]))
		}
		st.Keys = append(st.Keys, ki)
	}
	if j, err := k.job(); err == nil && j != nil {
		st.Reencrypt = j
	}
	return st, nil
}

// plainSecretMarker counts, in CountRefs, items flagged secret but stored
// unsealed (not expected; reported so it can be looked into).
const plainSecretMarker = ^uint32(0)

// CountRefs scans every place secrets are stored and counts the values
// sealed with each data key version.
func (k *Keyring) CountRefs(ctx context.Context) (map[uint32]int, error) {
	out := map[uint32]int{}
	err := scanItems(ctx, k.db, k.opt.Batch, func(it itemRow) error {
		if v, ok := secure.KeyVersion(it.value); ok {
			out[v]++
		} else {
			out[plainSecretMarker]++
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, t := range blobTables {
		err := scanBlobs(ctx, k.db, t, 0, k.opt.Batch, func(id int64, m map[string]string, secrets []string, _ string) (bool, error) {
			for _, key := range secrets {
				if v, ok := secure.KeyVersion(m[key]); ok {
					out[v]++
				}
			}
			return true, nil
		})
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

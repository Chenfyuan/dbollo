package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"strconv"
	"sync"
	"time"
)

// Re-encryption after a rotation walks every place secret values are kept
// (draft items, releases, change request and schedule snapshots), a batch
// at a time, and reseals values found under an older data key. Progress is
// saved after every batch in dbollo_key_jobs, so it resumes where it
// stopped after a restart or a leader change. Each row is updated only if
// it still holds the value that was read (compare and swap), so a
// concurrent edit is never overwritten. A final check counts what is left
// under older keys and goes round again if a late write slipped through.

const (
	phaseWaiting = "waiting" // rotated; waiting for every replica to load the new key
	phaseItems   = "items"
	phaseDone    = "done"
	phaseFailed  = "failed"
)

type blobTable struct{ name, col string }

// blobTables keep secrets inside a JSON object, with the secret keys listed
// in a "secrets" column. Release rows keep their checksum: it identifies
// the published content, which re-encryption does not change.
var blobTables = []blobTable{{"releases", "content"}, {"change_requests", "snapshot"}, {"schedules", "snapshot"}}

// ReencryptJob is the saved state of the re-encryption.
type ReencryptJob struct {
	Target      uint32            `json:"target"`
	Phase       string            `json:"phase"`
	Cursor      string            `json:"cursor,omitempty"`
	Round       int               `json:"round,omitempty"`
	Scanned     int64             `json:"scanned"`
	Resealed    int64             `json:"resealed"`
	Conflicts   int64             `json:"conflicts"`
	Failed      int64             `json:"failed"`
	Remaining   map[string]int    `json:"remaining,omitempty"` // values left under older keys at the last check
	Errors      []string          `json:"errors,omitempty"`
	RequestedAt int64             `json:"requestedAt"`
	StartedAt   int64             `json:"startedAt,omitempty"`
	FinishedAt  int64             `json:"finishedAt,omitempty"`
	UpdatedAt   int64             `json:"updatedAt,omitempty"`
	Holder      string            `json:"holder,omitempty"`
	Tables      map[string][2]int `json:"tables,omitempty"` // per table: scanned, resealed
}

func (k *Keyring) job() (*ReencryptJob, error) {
	var s, holder string
	var until int64
	err := k.db.QueryRow(`SELECT state, lease_by, lease_until FROM dbollo_key_jobs WHERE name = 'reencrypt'`).Scan(&s, &holder, &until)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var j ReencryptJob
	if err := json.Unmarshal([]byte(s), &j); err != nil {
		return nil, err
	}
	if until > nowMS() {
		j.Holder = holder
	}
	return &j, nil
}

// lease takes or renews the job lease; false means another process holds it.
func (k *Keyring) lease(holder string) (bool, error) {
	now := nowMS()
	res, err := k.db.Exec(`UPDATE dbollo_key_jobs SET lease_by = ?, lease_until = ? WHERE name = 'reencrypt' AND (lease_by = ? OR lease_until < ?)`,
		holder, now+30_000, holder, now)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// errJobReplaced means the lease was cleared under us: a newer rotation
// replaced the job, which the next run picks up.
var errJobReplaced = errors.New("re-encryption job replaced by a newer rotation")

func (k *Keyring) saveJob(holder string, j *ReencryptJob) error {
	j.UpdatedAt = nowMS()
	b, _ := json.Marshal(j)
	res, err := k.db.Exec(`UPDATE dbollo_key_jobs SET state = ?, updated_at = ?, lease_until = ? WHERE name = 'reencrypt' AND lease_by = ?`,
		string(b), j.UpdatedAt, j.UpdatedAt+30_000, holder)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return errJobReplaced
	}
	return nil
}

func (k *Keyring) releaseLease(holder string) {
	_, _ = k.db.Exec(`UPDATE dbollo_key_jobs SET lease_by = '', lease_until = 0 WHERE name = 'reencrypt' AND lease_by = ?`, holder)
}

// ErrReencryptBusy means another replica or CLI is running the job.
var ErrReencryptBusy = errors.New("re-encryption is running elsewhere")

// RunReencrypt advances a pending re-encryption until it is done, ctx ends
// or (with wait false) it still has to wait for replicas to load the new
// key. holder names this process in the job lease. It returns the job as
// it stands; nil means there is no job.
func (k *Keyring) RunReencrypt(ctx context.Context, holder string, wait bool) (*ReencryptJob, error) {
	j, err := k.job()
	if err != nil || j == nil || j.Phase == phaseDone {
		return j, err
	}
	if j.Target != k.c.ActiveVersion() {
		if _, err := k.reload(ctx); err != nil {
			return j, err
		}
		if j.Target != k.c.ActiveVersion() {
			return j, fmt.Errorf("re-encryption targets data key %d but the active key is %d", j.Target, k.c.ActiveVersion())
		}
	}
	k.mu.Lock()
	activated := k.meta[j.Target].ActivatedAt
	k.mu.Unlock()
	ready := time.UnixMilli(activated).Add(k.opt.Grace)
	if d := time.Until(ready); d > 0 {
		if !wait {
			return j, nil
		}
		log.Printf("keyring: waiting %s so every replica seals with data key %d before re-encrypting", d.Round(time.Second), j.Target)
		select {
		case <-ctx.Done():
			return j, ctx.Err()
		case <-time.After(d):
		}
	}
	ok, err := k.lease(holder)
	if err != nil {
		return j, err
	}
	if !ok {
		return j, ErrReencryptBusy
	}
	defer k.releaseLease(holder)
	// reread under the lease: the previous holder may have moved it on
	if j, err = k.job(); err != nil || j == nil || j.Phase == phaseDone {
		return j, err
	}
	if j.Phase == phaseWaiting || j.Phase == phaseFailed {
		j.Phase, j.Cursor, j.StartedAt = phaseItems, "", nowMS()
		if j.Tables == nil {
			j.Tables = map[string][2]int{}
		}
		log.Printf("keyring: re-encrypting secrets with data key %d", j.Target)
	}
	for j.Phase != phaseDone {
		if err := ctx.Err(); err != nil {
			_ = k.saveJob(holder, j)
			return j, err
		}
		if err := k.step(ctx, j); err != nil {
			j.Errors = appendErr(j.Errors, err.Error())
			_ = k.saveJob(holder, j)
			return j, err
		}
		if err := k.saveJob(holder, j); err != nil {
			if errors.Is(err, errJobReplaced) {
				log.Printf("keyring: a newer rotation replaced the re-encryption to data key %d", j.Target)
				return k.job()
			}
			return j, err
		}
		if k.opt.Pause > 0 {
			select {
			case <-ctx.Done():
			case <-time.After(k.opt.Pause):
			}
		}
	}
	log.Printf("keyring: re-encryption done: %d values resealed with data key %d", j.Resealed, j.Target)
	return j, nil
}

func appendErr(l []string, e string) []string {
	if len(l) >= 10 {
		return l
	}
	return append(l, e)
}

// step does one batch of the current phase and moves the job on.
func (k *Keyring) step(ctx context.Context, j *ReencryptJob) error {
	switch j.Phase {
	case phaseItems:
		next, n, err := k.resealItems(ctx, j)
		if err != nil {
			return err
		}
		if n == 0 {
			j.Phase, j.Cursor = blobTables[0].name, ""
		} else {
			j.Cursor = next
		}
		return nil
	case "verify":
		refs, err := k.CountRefs(ctx)
		if err != nil {
			return err
		}
		j.Remaining = map[string]int{}
		left := 0
		for v, n := range refs {
			if v != j.Target && v != plainSecretMarker && n > 0 {
				j.Remaining[strconv.FormatUint(uint64(v), 10)] = n
				left += n
			}
		}
		if left > 0 && j.Round < 3 {
			// written by a replica that had not loaded the new key yet, or
			// skipped on a concurrent edit: go round once more
			j.Round++
			j.Phase, j.Cursor = phaseItems, ""
			return nil
		}
		j.Phase, j.FinishedAt = phaseDone, nowMS()
		if left > 0 {
			j.Errors = appendErr(j.Errors, fmt.Sprintf("%d values could not be resealed; see the errors above", left))
		}
		return nil
	}
	for i, t := range blobTables {
		if t.name != j.Phase {
			continue
		}
		from, _ := strconv.ParseInt(j.Cursor, 10, 64)
		last, n, err := k.resealBlobs(ctx, j, t, from)
		if err != nil {
			return err
		}
		switch {
		case n > 0:
			j.Cursor = strconv.FormatInt(last, 10)
		case i+1 < len(blobTables):
			j.Phase, j.Cursor = blobTables[i+1].name, ""
		default:
			j.Phase, j.Cursor = "verify", ""
		}
		return nil
	}
	return fmt.Errorf("unknown re-encryption phase %q", j.Phase)
}

type itemRow struct {
	app, env, cluster, ns, key, value string
}

func (r itemRow) cursor() string {
	b, _ := json.Marshal([]string{r.app, r.env, r.cluster, r.ns, r.key})
	return string(b)
}

// readItems reads secret items after the keyset cursor.
func readItems(db *DB, cursor string, limit int) ([]itemRow, error) {
	c := []string{"", "", "", "", ""}
	if cursor != "" {
		if err := json.Unmarshal([]byte(cursor), &c); err != nil || len(c) != 5 {
			return nil, fmt.Errorf("bad item cursor %q", cursor)
		}
	}
	rows, err := db.Query(`SELECT app_id, env, cluster, ns, key, value FROM items
		WHERE secret = 1 AND (app_id, env, cluster, ns, key) > (?, ?, ?, ?, ?)
		ORDER BY app_id, env, cluster, ns, key LIMIT ?`, c[0], c[1], c[2], c[3], c[4], limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []itemRow
	for rows.Next() {
		var r itemRow
		if err := rows.Scan(&r.app, &r.env, &r.cluster, &r.ns, &r.key, &r.value); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func scanItems(ctx context.Context, db *DB, batch int, fn func(itemRow) error) error {
	cur := ""
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		rows, err := readItems(db, cur, batch)
		if err != nil {
			return err
		}
		for _, r := range rows {
			if err := fn(r); err != nil {
				return err
			}
		}
		if len(rows) < batch {
			return nil
		}
		cur = rows[len(rows)-1].cursor()
	}
}

func (k *Keyring) resealItems(ctx context.Context, j *ReencryptJob) (string, int, error) {
	rows, err := readItems(k.db, j.Cursor, k.opt.Batch)
	if err != nil || len(rows) == 0 {
		return "", 0, err
	}
	type upd struct {
		r   itemRow
		new string
	}
	var ups []upd
	for _, r := range rows {
		nv, changed, err := k.c.Reseal(r.value)
		if err != nil {
			j.Failed++
			j.Errors = appendErr(j.Errors, fmt.Sprintf("item %s/%s/%s/%s %s: %v", r.app, r.env, r.cluster, r.ns, r.key, err))
			continue
		}
		if changed {
			ups = append(ups, upd{r, nv})
		}
	}
	resealed := 0
	if len(ups) > 0 {
		tx, err := k.db.Begin()
		if err != nil {
			return "", 0, err
		}
		for _, u := range ups {
			res, err := tx.Exec(`UPDATE items SET value = ? WHERE app_id = ? AND env = ? AND cluster = ? AND ns = ? AND key = ? AND value = ?`,
				u.new, u.r.app, u.r.env, u.r.cluster, u.r.ns, u.r.key, u.r.value)
			if err != nil {
				tx.Rollback()
				return "", 0, err
			}
			if n, _ := res.RowsAffected(); n == 1 {
				resealed++
			} else {
				j.Conflicts++
			}
		}
		if err := tx.Commit(); err != nil {
			return "", 0, err
		}
	}
	j.Scanned += int64(len(rows))
	j.Resealed += int64(resealed)
	t := j.Tables["items"]
	j.Tables["items"] = [2]int{t[0] + len(rows), t[1] + resealed}
	return rows[len(rows)-1].cursor(), len(rows), nil
}

type blobRow struct {
	id           int64
	raw, secrets string
}

func readBlobs(db *DB, t blobTable, from int64, limit int) ([]blobRow, error) {
	rows, err := db.Query(`SELECT id, `+t.col+`, secrets FROM `+t.name+` WHERE id > ? AND secrets <> '[]' ORDER BY id LIMIT ?`, from, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []blobRow
	for rows.Next() {
		var r blobRow
		if err := rows.Scan(&r.id, &r.raw, &r.secrets); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func decodeBlob(r blobRow) (map[string]string, []string, error) {
	var m map[string]string
	var secrets []string
	if err := json.Unmarshal([]byte(r.raw), &m); err != nil {
		return nil, nil, err
	}
	if err := json.Unmarshal([]byte(r.secrets), &secrets); err != nil {
		return nil, nil, err
	}
	return m, secrets, nil
}

// scanBlobs calls fn for each row holding secrets; fn returns false to stop.
func scanBlobs(ctx context.Context, db *DB, t blobTable, from int64, batch int, fn func(id int64, m map[string]string, secrets []string, raw string) (bool, error)) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		rows, err := readBlobs(db, t, from, batch)
		if err != nil {
			return err
		}
		for _, r := range rows {
			m, secrets, err := decodeBlob(r)
			if err != nil {
				return fmt.Errorf("%s %d: %w", t.name, r.id, err)
			}
			if more, err := fn(r.id, m, secrets, r.raw); err != nil || !more {
				return err
			}
		}
		if len(rows) < batch {
			return nil
		}
		from = rows[len(rows)-1].id
	}
}

func (k *Keyring) resealBlobs(ctx context.Context, j *ReencryptJob, t blobTable, from int64) (int64, int, error) {
	rows, err := readBlobs(k.db, t, from, k.opt.Batch)
	if err != nil || len(rows) == 0 {
		return 0, 0, err
	}
	type upd struct {
		id       int64
		old, new string
	}
	var ups []upd
	for _, r := range rows {
		m, secrets, err := decodeBlob(r)
		if err != nil {
			j.Failed++
			j.Errors = appendErr(j.Errors, fmt.Sprintf("%s %d: %v", t.name, r.id, err))
			continue
		}
		changed := false
		for _, key := range secrets {
			v, ok := m[key]
			if !ok {
				continue
			}
			nv, ch, err := k.c.Reseal(v)
			if err != nil {
				j.Failed++
				j.Errors = appendErr(j.Errors, fmt.Sprintf("%s %d key %s: %v", t.name, r.id, key, err))
				continue
			}
			if ch {
				m[key], changed = nv, true
			}
		}
		if changed {
			b, _ := json.Marshal(m)
			ups = append(ups, upd{r.id, r.raw, string(b)})
		}
	}
	resealed := 0
	if len(ups) > 0 {
		tx, err := k.db.Begin()
		if err != nil {
			return 0, 0, err
		}
		for _, u := range ups {
			res, err := tx.Exec(`UPDATE `+t.name+` SET `+t.col+` = ? WHERE id = ? AND `+t.col+` = ?`, u.new, u.id, u.old)
			if err != nil {
				tx.Rollback()
				return 0, 0, err
			}
			if n, _ := res.RowsAffected(); n == 1 {
				resealed++
			} else {
				j.Conflicts++
			}
		}
		if err := tx.Commit(); err != nil {
			return 0, 0, err
		}
	}
	j.Scanned += int64(len(rows))
	j.Resealed += int64(resealed)
	tt := j.Tables[t.name]
	j.Tables[t.name] = [2]int{tt[0] + len(rows), tt[1] + resealed}
	return rows[len(rows)-1].id, len(rows), nil
}

// ---------- running in the server ----------

type keyLoop struct {
	stop chan struct{}
	wg   sync.WaitGroup
}

// Keyring returns the service's keyring (nil when built from a bare cipher,
// as in tests).
func (s *Service) Keyring() *Keyring { return s.keyring }

// startKeyring rereads the keyring on every replica every Refresh, and on
// the leader runs a pending re-encryption.
func (s *Service) startKeyring(k *Keyring, node string) {
	if k == nil {
		return
	}
	s.keyring = k
	k.mu.Lock()
	k.onChange = s.dropAllCache
	k.mu.Unlock()
	if node == "" {
		h, _ := os.Hostname()
		node = h + "-" + strconv.Itoa(os.Getpid())
	}
	l := &keyLoop{stop: make(chan struct{})}
	s.keyLoop = l
	ctx, cancel := context.WithCancel(context.Background())
	l.wg.Add(1)
	go func() {
		defer l.wg.Done()
		defer cancel()
		t := time.NewTicker(k.opt.Refresh)
		defer t.Stop()
		for {
			select {
			case <-l.stop:
				return
			case <-t.C:
			}
			if _, err := k.reload(ctx); err != nil {
				log.Printf("keyring: reload: %v", err)
				continue
			}
			if !s.IsLeader() {
				continue
			}
			done := make(chan struct{})
			go func() {
				select {
				case <-l.stop:
					cancel()
				case <-done:
				}
			}()
			_, err := k.RunReencrypt(ctx, node, false)
			close(done)
			if err != nil && !errors.Is(err, ErrReencryptBusy) && !errors.Is(err, context.Canceled) {
				log.Printf("keyring: re-encryption: %v", err)
			}
		}
	}()
}

func (s *Service) stopKeyring() {
	if s.keyLoop != nil {
		close(s.keyLoop.stop)
		s.keyLoop.wg.Wait()
	}
}

// KeyStatus reports the keyring to an administrator.
func (s *Service) KeyStatus(p *Principal, count bool) (*KeyStatus, error) {
	if !p.Admin {
		return nil, ErrForbidden
	}
	if s.keyring == nil {
		return nil, bad("this server has no keyring")
	}
	return s.keyring.Status(context.Background(), count)
}

// RotateKey starts a data key rotation (administrators only). The leader
// re-encrypts in the background once every replica has the new key.
func (s *Service) RotateKey(p *Principal) (*KeyStatus, error) {
	if !p.Admin {
		return nil, ErrForbidden
	}
	if s.keyring == nil {
		return nil, bad("this server has no keyring")
	}
	v, err := s.keyring.Rotate(context.Background())
	if errors.Is(err, ErrRotationRunning) {
		return nil, conflict("%s", err.Error())
	}
	if err != nil {
		return nil, err
	}
	s.audit(p, "key.rotate", Scope{}, map[string]any{"version": v})
	return s.keyring.Status(context.Background(), false)
}

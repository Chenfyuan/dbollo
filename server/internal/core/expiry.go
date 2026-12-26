package core

import (
	"database/sql"
	"fmt"
	"log"
	"time"
)

// Secret expiry (2.0, roadmap item K1). Model API keys are stored as secret
// items; owners record when a key expires and Dbollo reminds them before it
// does. Every write of a new secret value counts as a rotation.

// SecretExpiry is the expiry record of one secret item.
type SecretExpiry struct {
	Scope      Scope  `json:"scope"`
	Key        string `json:"key"`
	ExpiresAt  string `json:"expiresAt,omitempty"` // RFC 3339; empty: never expires
	RemindDays int    `json:"remindDays"`
	RotatedAt  string `json:"rotatedAt,omitempty"`
	RotatedBy  string `json:"rotatedBy,omitempty"`
	// State is "ok", "expiring" (inside the reminder window) or "expired".
	State    string `json:"state"`
	DaysLeft int    `json:"daysLeft"`
}

// ExpiryInput sets or clears an item's expiry. An empty ExpiresAt clears it.
// ExpiresAt is a date (2027-01-31, end of that day in UTC) or RFC 3339.
type ExpiryInput struct {
	ExpiresAt  string `json:"expiresAt"`
	RemindDays int    `json:"remindDays"`
}

// DefaultRemindDays is used when an expiry is set without a reminder window.
const DefaultRemindDays = 14

func parseExpiry(v string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t.UTC(), nil
	}
	if d, err := time.Parse("2006-01-02", v); err == nil {
		return d.Add(24*time.Hour - time.Second).UTC(), nil
	}
	return time.Time{}, fmt.Errorf("到期时间要写成 2027-01-31 或 RFC 3339 格式")
}

// expiryState classifies an expiry at now.
func expiryState(expires time.Time, remind int, now time.Time) (string, int) {
	left := expires.Sub(now)
	days := int(left.Hours() / 24)
	if left <= 0 {
		return "expired", days
	}
	if left <= time.Duration(remind)*24*time.Hour {
		return "expiring", days
	}
	return "ok", days
}

func (s *Service) fillExpiry(e *SecretExpiry, now time.Time) {
	e.State = "ok"
	if e.ExpiresAt == "" {
		return
	}
	t, err := time.Parse(time.RFC3339, e.ExpiresAt)
	if err != nil {
		return
	}
	e.State, e.DaysLeft = expiryState(t, e.RemindDays, now)
}

const expiryCols = `app_id, env, cluster, ns, key, expires_at, remind_days, rotated_at, rotated_by`

func scanExpiry(sc interface{ Scan(...any) error }) (*SecretExpiry, error) {
	var e SecretExpiry
	err := sc.Scan(&e.Scope.App, &e.Scope.Env, &e.Scope.Cluster, &e.Scope.NS, &e.Key, &e.ExpiresAt, &e.RemindDays, &e.RotatedAt, &e.RotatedBy)
	return &e, err
}

// expiriesFor lists the expiry records of a scope, keyed by item key.
func (s *Service) expiriesFor(q queryer, sc Scope) (map[string]*SecretExpiry, error) {
	rows, err := q.Query(`SELECT `+expiryCols+` FROM secret_expiry WHERE app_id = ? AND env = ? AND cluster = ? AND ns = ?`, sc.App, sc.Env, sc.Cluster, sc.NS)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]*SecretExpiry{}
	now := s.now()
	for rows.Next() {
		e, err := scanExpiry(rows)
		if err != nil {
			return nil, err
		}
		s.fillExpiry(e, now)
		out[e.Key] = e
	}
	return out, rows.Err()
}

// SetExpiry records when a secret item expires. Editors and up.
func (s *Service) SetExpiry(p *Principal, sc Scope, key string, in ExpiryInput) (*SecretExpiry, error) {
	if _, err := s.checkScope(p, sc, RoleEditor); err != nil {
		return nil, err
	}
	var secret bool
	err := s.DB.QueryRow(`SELECT secret FROM items WHERE app_id = ? AND env = ? AND cluster = ? AND ns = ? AND key = ?`, sc.App, sc.Env, sc.Cluster, sc.NS, key).Scan(&secret)
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	} else if err != nil {
		return nil, err
	}
	if !secret {
		return nil, bad("只有敏感配置可以设置到期时间")
	}
	expires := ""
	remind := in.RemindDays
	if in.ExpiresAt != "" {
		t, err := parseExpiry(in.ExpiresAt)
		if err != nil {
			return nil, bad("%v", err)
		}
		expires = t.Format(time.RFC3339)
		if remind <= 0 {
			remind = DefaultRemindDays
		}
		if remind > 365 {
			return nil, bad("提前提醒天数不能超过 365")
		}
	}
	// a new expiry starts the reminders over
	if _, err := s.DB.Exec(`INSERT INTO secret_expiry(app_id, env, cluster, ns, key, expires_at, remind_days, notified, rotated_at, rotated_by, updated_by, updated_at)
		VALUES(?,?,?,?,?,?,?,0,'','',?,?)
		ON CONFLICT(app_id, env, cluster, ns, key) DO UPDATE SET expires_at = excluded.expires_at, remind_days = excluded.remind_days, notified = 0, updated_by = excluded.updated_by, updated_at = excluded.updated_at`,
		sc.App, sc.Env, sc.Cluster, sc.NS, key, expires, remind, p.Name(), s.ts()); err != nil {
		return nil, err
	}
	s.audit(p, "secret.expiry", sc, map[string]any{"key": key, "expiresAt": expires, "remindDays": remind})
	e, err := scanExpiry(s.DB.QueryRow(`SELECT `+expiryCols+` FROM secret_expiry WHERE app_id = ? AND env = ? AND cluster = ? AND ns = ? AND key = ?`, sc.App, sc.Env, sc.Cluster, sc.NS, key))
	if err != nil {
		return nil, err
	}
	s.fillExpiry(e, s.now())
	return e, nil
}

// noteRotation records that a secret item got a new value.
func (s *Service) noteRotation(x execQueryer, sc Scope, key, by string) error {
	_, err := x.Exec(`INSERT INTO secret_expiry(app_id, env, cluster, ns, key, expires_at, remind_days, notified, rotated_at, rotated_by, updated_by, updated_at)
		VALUES(?,?,?,?,?,'',0,0,?,?,?,?)
		ON CONFLICT(app_id, env, cluster, ns, key) DO UPDATE SET rotated_at = excluded.rotated_at, rotated_by = excluded.rotated_by`,
		sc.App, sc.Env, sc.Cluster, sc.NS, key, s.ts(), by, by, s.ts())
	return err
}

// dropExpiry forgets an item's expiry when the item is deleted or stops
// being secret.
func (s *Service) dropExpiry(x execQueryer, sc Scope, key string) error {
	_, err := x.Exec(`DELETE FROM secret_expiry WHERE app_id = ? AND env = ? AND cluster = ? AND ns = ? AND key = ?`, sc.App, sc.Env, sc.Cluster, sc.NS, key)
	return err
}

// ExpiringSecrets lists secret items that are expired or inside their
// reminder window, in the apps p can see, soonest first.
func (s *Service) ExpiringSecrets(p *Principal) ([]SecretExpiry, error) {
	ids, err := s.visibleAppIDs(p)
	if err != nil || len(ids) == 0 {
		return []SecretExpiry{}, err
	}
	set := map[string]bool{}
	for _, id := range ids {
		set[id] = true
	}
	all, err := s.dueExpiries()
	if err != nil {
		return nil, err
	}
	out := []SecretExpiry{}
	for _, e := range all {
		if set[e.Scope.App] {
			out = append(out, e)
		}
	}
	return out, nil
}

// dueExpiries returns every record that is expiring or expired.
func (s *Service) dueExpiries() ([]SecretExpiry, error) {
	rows, err := s.DB.Query(`SELECT ` + expiryCols + ` FROM secret_expiry WHERE expires_at <> '' ORDER BY expires_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	now := s.now()
	out := []SecretExpiry{}
	for rows.Next() {
		e, err := scanExpiry(rows)
		if err != nil {
			return nil, err
		}
		s.fillExpiry(e, now)
		if e.State != "ok" {
			out = append(out, *e)
		}
	}
	return out, rows.Err()
}

// RunExpiry sends one reminder when a secret enters its reminder window and
// one when it expires. The leader runs it; the notified column makes each
// reminder go out once even across leader changes.
func (s *Service) RunExpiry(now time.Time) int {
	due, err := s.dueExpiries()
	if err != nil {
		log.Printf("secret expiry: %v", err)
		return 0
	}
	sent := 0
	for _, e := range due {
		stage, event := 1, "secret.expiring"
		msg := fmt.Sprintf("%s 将在 %d 天后到期（%s），请尽快轮换", e.Key, e.DaysLeft, e.ExpiresAt)
		if e.State == "expired" {
			stage, event = 2, "secret.expired"
			msg = fmt.Sprintf("%s 已于 %s 到期，请立即轮换", e.Key, e.ExpiresAt)
		}
		if err := s.notifyExpiry(e, stage, event, msg); err != nil {
			log.Printf("secret expiry %s %s: %v", e.Scope.key(), e.Key, err)
			continue
		}
		sent++
	}
	return sent
}

func (s *Service) notifyExpiry(e SecretExpiry, stage int, event, msg string) error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	sc := e.Scope
	// claim the stage first so two replicas never both send it
	res, err := tx.Exec(`UPDATE secret_expiry SET notified = ? WHERE app_id = ? AND env = ? AND cluster = ? AND ns = ? AND key = ? AND notified < ? AND expires_at = ?`,
		stage, sc.App, sc.Env, sc.Cluster, sc.NS, e.Key, stage, e.ExpiresAt)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil
	}
	if err := s.enqueueEvent(tx, sc, "", nil, hookExtra{Event: event, Message: msg, Key: e.Key}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.audit(&Principal{User: "system"}, event, sc, map[string]any{"key": e.Key, "expiresAt": e.ExpiresAt})
	s.pokeWebhooks()
	return nil
}

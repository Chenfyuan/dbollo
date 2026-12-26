package core

import (
	"bytes"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Chenfyuan/dbollo/server/internal/secure"
)

// Webhook delivery is a transactional outbox. The release (or gray rule
// change, abort, failed schedule) and one webhook_deliveries row per hook
// are written in the same transaction, so a notification exists exactly
// when the change it describes does. Every replica runs a worker that
// claims due rows with a short lease, posts them and records the result.
// If a replica dies before posting, or while posting, its lease runs out
// and another replica (or the same one after a restart) sends the row.
//
// Delivery is at least once: a replica that crashes after the receiver
// answered but before it recorded "sent" leaves the row to be sent again.
// Each request carries X-Dbollo-Delivery, the row id, which stays the same
// across retries and replicas, so receivers can drop repeats.

type httpDoer interface {
	Do(*http.Request) (*http.Response, error)
}

func defaultHTTPClient() httpDoer { return &http.Client{Timeout: 5 * time.Second} }

const (
	// how long finished deliveries are kept for inspection
	deliveryRetention = 7 * 24 * time.Hour
	// rows claimed per database round trip
	deliveryBatch = 20
)

// defaultHookRetry is the wait before each retry of a failed delivery;
// after the last one the delivery is marked failed (7 attempts over about
// 43 minutes).
var defaultHookRetry = []time.Duration{time.Second, 5 * time.Second, 30 * time.Second, 2 * time.Minute, 10 * time.Minute, 30 * time.Minute}

// hookOptions tune the delivery worker; tests shorten them.
type hookOptions struct {
	poll   time.Duration   // how often to look for due rows other replicas left (default 1s)
	lease  time.Duration   // how long a claimed row is ours (default 60s, well above the 5s request timeout)
	retry  []time.Duration // waits between attempts
	client httpDoer
}

func (o *hookOptions) fill() {
	if o.poll <= 0 {
		o.poll = envDuration("DBOLLO_WEBHOOK_POLL", time.Second)
	}
	if o.lease <= 0 {
		o.lease = time.Minute
	}
	if o.retry == nil {
		o.retry = defaultHookRetry
	}
	if o.client == nil {
		o.client = defaultHTTPClient()
	}
}

type hookWorker struct {
	opt  hookOptions
	id   string // lease owner; unique per Service, even on one SQLite file
	poke chan struct{}
	stop chan struct{}
	wg   sync.WaitGroup
	once sync.Once
}

// WebhookPayload is the JSON body sent to hooks.
type WebhookPayload struct {
	Event     string `json:"event"`
	App       string `json:"app"`
	Env       string `json:"env"`
	Cluster   string `json:"cluster"`
	Namespace string `json:"namespace"`
	ReleaseID int64  `json:"releaseId,omitempty"`
	Version   int64  `json:"version,omitempty"`
	Title     string `json:"title,omitempty"`
	Operator  string `json:"operator,omitempty"`
	// metric gate and rollout events: the gray's percentage and what happened
	Percent int    `json:"percent,omitempty"`
	Message string `json:"message,omitempty"`
	// secret expiry events: the item key (never its value)
	Key  string `json:"key,omitempty"`
	Time string `json:"time"`
}

// execQueryer is a *DB or a *Tx.
type execQueryer interface {
	Exec(string, ...any) (sql.Result, error)
	Query(string, ...any) (*sql.Rows, error)
}

// enqueueWebhooks writes one pending delivery per enabled hook of the app.
// Call it inside the transaction that makes the change; an error should
// abort that transaction.
func (s *Service) enqueueWebhooks(x execQueryer, sc Scope, kind string, r *Release) error {
	return s.enqueueEvent(x, sc, kind, r, hookExtra{})
}

// hookExtra carries the fields only gate and rollout events have.
type hookExtra struct {
	Percent int
	Message string
	// Event replaces "release.<kind>" for events that are not about a
	// release (secret.expiring, secret.expired); Key goes with them.
	Event string
	Key   string
}

func (s *Service) enqueueEvent(x execQueryer, sc Scope, kind string, r *Release, ex hookExtra) error {
	rows, err := x.Query(`SELECT id FROM webhooks WHERE app_id = ? AND enabled = 1 ORDER BY id`, sc.App)
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if len(ids) == 0 {
		return nil
	}
	event := "release." + kind
	if ex.Event != "" {
		event = ex.Event
	}
	pl := WebhookPayload{Event: event, App: sc.App, Env: sc.Env, Cluster: sc.Cluster, Namespace: sc.NS, Percent: ex.Percent, Message: ex.Message, Key: ex.Key, Time: s.ts()}
	if r != nil {
		pl.ReleaseID, pl.Version, pl.Title, pl.Operator = r.ID, r.Version, r.Title, r.CreatedBy
	}
	body, _ := json.Marshal(pl)
	now := ms(time.Now())
	for _, id := range ids {
		if _, err := x.Exec(`INSERT INTO webhook_deliveries(hook_id, app_id, event, payload, status, attempts, next_at, lease_by, lease_until, last_status, created_at, updated_at)
			VALUES(?,?,?,?, 'pending', 0, ?, '', 0, '', ?, ?)`, id, sc.App, pl.Event, string(body), now, now, now); err != nil {
			return fmt.Errorf("queue webhook: %w", err)
		}
	}
	return nil
}

// pokeWebhooks wakes this replica's worker after a commit that queued
// deliveries, so they go out at once instead of at the next poll.
func (s *Service) pokeWebhooks() {
	if s.hw == nil {
		return
	}
	select {
	case s.hw.poke <- struct{}{}:
	default:
	}
}

func (s *Service) startWebhooks(opt hookOptions) {
	if opt.client == nil {
		opt.client = s.egress.client()
	}
	opt.fill()
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	id := hex.EncodeToString(b)
	if s.cl != nil {
		id = clip(s.cl.opt.NodeID, 100) + "/" + id
	}
	w := &hookWorker{opt: opt, id: id, poke: make(chan struct{}, 1), stop: make(chan struct{})}
	s.hw = w
	w.wg.Add(1)
	go func() {
		defer w.wg.Done()
		t := time.NewTicker(opt.poll)
		defer t.Stop()
		var cleaned time.Time
		for {
			s.deliverDue()
			if time.Since(cleaned) > time.Hour && s.IsLeader() {
				cleaned = time.Now()
				_, _ = s.DB.Exec(`DELETE FROM webhook_deliveries WHERE status <> 'pending' AND updated_at < ?`, ms(cleaned.Add(-deliveryRetention)))
			}
			select {
			case <-w.stop:
				return
			case <-t.C:
			case <-w.poke:
			}
		}
	}()
}

// stopWebhooks stops the worker after the delivery in flight, if any.
func (s *Service) stopWebhooks() {
	if s.hw == nil {
		return
	}
	s.hw.once.Do(func() { close(s.hw.stop) })
	s.hw.wg.Wait()
}

func (s *Service) stopping() bool {
	select {
	case <-s.hw.stop:
		return true
	default:
		return false
	}
}

// deliverDue sends every due delivery it can claim.
func (s *Service) deliverDue() {
	for !s.stopping() {
		now := ms(time.Now())
		rows, err := s.DB.Query(`SELECT id FROM webhook_deliveries WHERE status = 'pending' AND next_at <= ? AND lease_until < ? ORDER BY id LIMIT `+strconv.Itoa(deliveryBatch), now, now)
		if err != nil {
			return
		}
		var ids []int64
		for rows.Next() {
			var id int64
			if rows.Scan(&id) == nil {
				ids = append(ids, id)
			}
		}
		if rows.Close() != nil || len(ids) == 0 {
			return
		}
		claimed := 0
		for _, id := range ids {
			if s.stopping() {
				return
			}
			if s.claimDelivery(id) {
				claimed++
				s.deliver(id)
			}
		}
		if claimed == 0 {
			return // other replicas took them
		}
	}
}

// claimDelivery leases a due row to this worker. The database arbitrates:
// only one replica's UPDATE matches.
func (s *Service) claimDelivery(id int64) bool {
	now := time.Now()
	res, err := s.DB.Exec(`UPDATE webhook_deliveries SET lease_by = ?, lease_until = ? WHERE id = ? AND status = 'pending' AND next_at <= ? AND lease_until < ?`,
		s.hw.id, ms(now.Add(s.hw.opt.lease)), id, ms(now), ms(now))
	if err != nil {
		return false
	}
	n, _ := res.RowsAffected()
	return n == 1
}

func (s *Service) deliver(id int64) {
	var hookID int64
	var payload, hookURL, secret string
	var attempts int
	var enabled bool
	err := s.DB.QueryRow(`SELECT d.hook_id, d.payload, d.attempts, w.url, w.secret, w.enabled FROM webhook_deliveries d
		JOIN webhooks w ON w.id = d.hook_id WHERE d.id = ?`, id).Scan(&hookID, &payload, &attempts, &hookURL, &secret, &enabled)
	if errors.Is(err, sql.ErrNoRows) {
		return // the hook was deleted, taking its deliveries with it
	}
	if err != nil {
		log.Printf("webhook: loading delivery %d: %v", id, err)
		return // the lease runs out and someone tries again
	}
	if !enabled {
		s.finishDelivery(id, hookID, "cancelled", attempts, 0, "hook disabled")
		return
	}
	attempts++
	ok, status := s.post(id, hookURL, secret, []byte(payload))
	if ok {
		s.Metrics.WebhooksSent.Add(1)
		s.finishDelivery(id, hookID, "sent", attempts, 0, status)
		return
	}
	s.Metrics.WebhookErrors.Add(1)
	if attempts > len(s.hw.opt.retry) {
		log.Printf("webhook: giving up on delivery %d to %s after %d attempts: %s", id, hookURL, attempts, status)
		s.finishDelivery(id, hookID, "failed", attempts, 0, status)
		return
	}
	s.finishDelivery(id, hookID, "pending", attempts, ms(time.Now().Add(s.hw.opt.retry[attempts-1])), status)
}

func (s *Service) post(id int64, hookURL, secret string, body []byte) (bool, string) {
	req, err := http.NewRequest(http.MethodPost, hookURL, bytes.NewReader(body))
	if err != nil {
		return false, "error: " + err.Error()
	}
	var ev struct {
		Event string `json:"event"`
	}
	_ = json.Unmarshal(body, &ev)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Dbollo-Event", ev.Event)
	req.Header.Set("X-Dbollo-Delivery", strconv.FormatInt(id, 10))
	req.Header.Set("X-Dbollo-Signature", "sha256="+secure.HMACHex(secret, body))
	resp, err := s.hw.opt.client.Do(req)
	if err != nil {
		return false, "error: " + err.Error()
	}
	head, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	resp.Body.Close()
	st := fmt.Sprintf("%d @ %s", resp.StatusCode, time.Now().UTC().Format(time.RFC3339))
	if resp.StatusCode >= 300 {
		if b := bodySnippet(head); b != "" {
			st += " | " + b // what the receiver said, to explain the failure
		}
	}
	return resp.StatusCode < 300, st
}

// withoutBody drops what the receiver answered from a recorded result.
// Only admins see it: with an internal receiver allowed, the answer of an
// internal service is not something every app owner should be able to
// read.
func withoutBody(last string) string {
	head, _, _ := strings.Cut(last, " | ")
	return head
}

// bodySnippet turns the start of a response body into one short line.
func bodySnippet(b []byte) string {
	t := strings.Join(strings.Fields(strings.ToValidUTF8(string(b), "")), " ")
	if r := []rune(t); len(r) > 200 {
		t = string(r[:200]) + "…"
	}
	return t
}

// describeStatus splits a recorded attempt result ("503 @ time | body",
// "error: …" or "hook disabled") into the HTTP code (0 when there was no
// response) and a readable reason; the reason is empty for a success.
func describeStatus(last string) (code int, reason string) {
	switch {
	case last == "":
		return 0, ""
	case last == "hook disabled":
		return 0, "Webhook 已停用"
	case strings.HasPrefix(last, "error: "):
		return 0, "请求失败：" + strings.TrimPrefix(last, "error: ")
	}
	head, body, _ := strings.Cut(last, " | ")
	num, _, _ := strings.Cut(head, " @ ")
	code, err := strconv.Atoi(num)
	if err != nil {
		return 0, last
	}
	if code < 300 {
		return code, ""
	}
	reason = fmt.Sprintf("HTTP %d %s", code, http.StatusText(code))
	if body != "" {
		reason += "：" + body
	}
	return code, strings.TrimSpace(reason)
}

// finishDelivery records an attempt. It only touches the row while we
// still hold it, so a replica that lost its lease (it stalled and another
// one sent the row) cannot overwrite the newer result.
func (s *Service) finishDelivery(id, hookID int64, status string, attempts int, nextAt int64, lastStatus string) {
	now := ms(time.Now())
	if nextAt == 0 {
		nextAt = now
	}
	res, err := s.DB.Exec(`UPDATE webhook_deliveries SET status = ?, attempts = ?, next_at = ?, lease_by = '', lease_until = 0, last_status = ?, updated_at = ?
		WHERE id = ? AND lease_by = ? AND status = 'pending'`, status, attempts, nextAt, lastStatus, now, id, s.hw.id)
	if err != nil {
		log.Printf("webhook: recording delivery %d: %v", id, err)
		return
	}
	if n, _ := res.RowsAffected(); n == 1 && lastStatus != "" {
		_, _ = s.DB.Exec(`UPDATE webhooks SET last_status = ? WHERE id = ?`, lastStatus, hookID)
	}
}

// WebhookDelivery is one queued or finished notification.
type WebhookDelivery struct {
	ID           int64           `json:"id"`
	HookID       int64           `json:"hookId"`
	HookURL      string          `json:"hookUrl"`
	Event        string          `json:"event"`
	Status       string          `json:"status"` // pending | sent | failed | cancelled
	Attempts     int             `json:"attempts"`
	MaxAttempts  int             `json:"maxAttempts"`       // automatic attempts before giving up
	NextAt       string          `json:"nextAt,omitempty"`  // when a pending delivery is tried next
	LastStatus   string          `json:"lastStatus"`        // raw result of the last attempt
	ResponseCode int             `json:"responseCode"`      // HTTP status of the last attempt, 0 if none
	Error        string          `json:"error,omitempty"`   // why the last attempt failed
	Payload      json.RawMessage `json:"payload,omitempty"` // the JSON body that is posted
	CreatedAt    string          `json:"createdAt"`
	UpdatedAt    string          `json:"updatedAt"`
}

// DeliveryFilter narrows WebhookDeliveries. Zero values match everything.
type DeliveryFilter struct {
	Status string // pending | sent | failed | cancelled
	HookID int64
	Event  string // e.g. release.publish
	Before int64  // only ids below this, for paging
	Limit  int    // 1..200, default 50
}

var deliveryStatuses = map[string]bool{"pending": true, "sent": true, "failed": true, "cancelled": true}

// WebhookDeliveries lists an app's deliveries, newest first.
func (s *Service) WebhookDeliveries(p *Principal, app string, f DeliveryFilter) ([]WebhookDelivery, error) {
	if err := s.need(p, app, RoleOwner); err != nil {
		return nil, err
	}
	if f.Limit <= 0 || f.Limit > 200 {
		f.Limit = 50
	}
	q := `SELECT d.id, d.hook_id, w.url, d.event, d.status, d.attempts, d.next_at, d.last_status, d.payload, d.created_at, d.updated_at
		FROM webhook_deliveries d JOIN webhooks w ON w.id = d.hook_id WHERE d.app_id = ?`
	args := []any{app}
	if f.Status != "" {
		if !deliveryStatuses[f.Status] {
			return nil, bad("未知的投递状态 %q", f.Status)
		}
		q += ` AND d.status = ?`
		args = append(args, f.Status)
	}
	if f.HookID > 0 {
		q += ` AND d.hook_id = ?`
		args = append(args, f.HookID)
	}
	if f.Event != "" {
		q += ` AND d.event = ?`
		args = append(args, f.Event)
	}
	if f.Before > 0 {
		q += ` AND d.id < ?`
		args = append(args, f.Before)
	}
	rows, err := s.DB.Query(q+` ORDER BY d.id DESC LIMIT `+strconv.Itoa(f.Limit), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	maxAttempts := len(defaultHookRetry) + 1
	if s.hw != nil {
		maxAttempts = len(s.hw.opt.retry) + 1
	}
	out := []WebhookDelivery{}
	for rows.Next() {
		var d WebhookDelivery
		var next, c, u int64
		var payload string
		if err := rows.Scan(&d.ID, &d.HookID, &d.HookURL, &d.Event, &d.Status, &d.Attempts, &next, &d.LastStatus, &payload, &c, &u); err != nil {
			return nil, err
		}
		d.MaxAttempts = maxAttempts
		if d.Status == "pending" {
			d.NextAt = time.UnixMilli(next).UTC().Format(time.RFC3339)
		}
		if !p.Admin {
			d.LastStatus = withoutBody(d.LastStatus)
		}
		d.ResponseCode, d.Error = describeStatus(d.LastStatus)
		if json.Valid([]byte(payload)) {
			d.Payload = json.RawMessage(payload)
		}
		d.CreatedAt = time.UnixMilli(c).UTC().Format(time.RFC3339)
		d.UpdatedAt = time.UnixMilli(u).UTC().Format(time.RFC3339)
		out = append(out, d)
	}
	return out, rows.Err()
}

// RetryWebhookDelivery sends a failed or cancelled delivery again, at
// once, under the same X-Dbollo-Delivery id. It gets one more attempt; a
// delivery that never used up its automatic retries gets those back.
func (s *Service) RetryWebhookDelivery(p *Principal, app string, id int64) error {
	if err := s.need(p, app, RoleOwner); err != nil {
		return err
	}
	now := ms(time.Now())
	res, err := s.DB.Exec(`UPDATE webhook_deliveries SET status = 'pending', next_at = ?, lease_by = '', lease_until = 0, updated_at = ?
		WHERE id = ? AND app_id = ? AND status IN ('failed', 'cancelled')`, now, now, id, app)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		var status string
		err := s.DB.QueryRow(`SELECT status FROM webhook_deliveries WHERE id = ? AND app_id = ?`, id, app).Scan(&status)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if status == "pending" {
			return conflict("这条投递还在排队或重试中，不用手动重试")
		}
		return conflict("这条投递已经成功，不能重试")
	}
	s.audit(p, "webhook.retry", Scope{App: app}, map[string]int64{"delivery": id})
	s.pokeWebhooks()
	return nil
}

// PendingWebhooks counts deliveries not yet sent (including ones waiting
// to retry), across all replicas; -1 if the database cannot be read.
func (s *Service) PendingWebhooks() int64 {
	var n int64
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM webhook_deliveries WHERE status = 'pending'`).Scan(&n); err != nil {
		return -1
	}
	return n
}

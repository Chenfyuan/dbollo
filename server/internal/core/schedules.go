package core

import (
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"time"

	"github.com/Chenfyuan/dbollo/server/internal/formats"
)

// Schedule is a release that goes out at RunAt. It holds a snapshot of
// the draft taken when it was scheduled (or of the approved request), so
// later draft edits don't change what ships.
type Schedule struct {
	ID            int64            `json:"id"`
	Scope         Scope            `json:"scope"`
	Status        string           `json:"status"` // pending | running | done | failed | stale | cancelled
	RunAt         string           `json:"runAt"`
	Title         string           `json:"title"`
	Comment       string           `json:"comment"`
	Gray          *GrayRules       `json:"gray"`
	GrayStrategy  string           `json:"grayStrategy"`
	BaseReleaseID *int64           `json:"baseReleaseId"`
	RequestID     *int64           `json:"requestId"`
	ReleaseID     *int64           `json:"releaseId"`
	Message       string           `json:"message"`
	CreatedBy     string           `json:"createdBy"`
	CreatedAt     string           `json:"createdAt"`
	UpdatedAt     string           `json:"updatedAt"`
	Changes       []formats.Change `json:"changes,omitempty"`
	CanCancel     bool             `json:"canCancel"`
}

const schedCols = `id, app_id, env, cluster, ns, status, run_at, title, comment, gray_rules, gray_strategy, base_release_id, request_id, release_id, message, created_by, created_at, updated_at`

func scanSchedule(row interface{ Scan(...any) error }) (*Schedule, error) {
	var x Schedule
	var gray sql.NullString
	if err := row.Scan(&x.ID, &x.Scope.App, &x.Scope.Env, &x.Scope.Cluster, &x.Scope.NS, &x.Status, &x.RunAt, &x.Title, &x.Comment, &gray, &x.GrayStrategy,
		&x.BaseReleaseID, &x.RequestID, &x.ReleaseID, &x.Message, &x.CreatedBy, &x.CreatedAt, &x.UpdatedAt); err != nil {
		return nil, err
	}
	if gray.Valid && gray.String != "" {
		var g GrayRules
		if json.Unmarshal([]byte(gray.String), &g) == nil {
			x.Gray = &g
		}
	}
	return &x, nil
}

func (s *Service) pendingSchedule(sc Scope) (*Schedule, error) { return s.pendingScheduleQ(s.DB, sc) }

func (s *Service) pendingScheduleQ(q queryer, sc Scope) (*Schedule, error) {
	x, err := scanSchedule(q.QueryRow(`SELECT `+schedCols+` FROM schedules WHERE app_id = ? AND env = ? AND cluster = ? AND ns = ? AND status IN ('pending','running') ORDER BY run_at LIMIT 1`,
		sc.App, sc.Env, sc.Cluster, sc.NS))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return x, err
}

func (s *Service) createSchedule(p *Principal, sc Scope, in PublishInput, runAt time.Time, head *Release, stored map[string]string, secrets []string, requestID *int64) (*Schedule, error) {
	tx, err := s.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	id, err := s.insertSchedule(tx, p, sc, in, runAt, head, stored, secrets, requestID)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.audit(p, "schedule.create", sc, map[string]any{"scheduleId": id, "runAt": runAt.UTC().Format(time.RFC3339), "requestId": requestID})
	return s.GetSchedule(p, id)
}

// insertSchedule records a pending schedule. head is the release that was
// current when stored was read: the schedule only runs if it still is.
// The pending check runs in tx, so two at once cannot both be scheduled.
func (s *Service) insertSchedule(tx *Tx, p *Principal, sc Scope, in PublishInput, runAt time.Time, head *Release, stored map[string]string, secrets []string, requestID *int64) (int64, error) {
	if old, err := s.pendingScheduleQ(tx, sc); err != nil {
		return 0, err
	} else if old != nil {
		return 0, conflict("已有一个定时发布 #%d 在等待执行，请先取消它", old.ID)
	}
	if secrets == nil {
		secrets = []string{}
	}
	snap, _ := json.Marshal(stored)
	sec, _ := json.Marshal(secrets)
	var gray, base any
	if in.Gray != nil {
		b, _ := json.Marshal(in.Gray)
		gray = string(b)
	}
	if head != nil {
		base = head.ID
	}
	now := s.ts()
	return tx.InsertID(`INSERT INTO schedules(app_id, env, cluster, ns, status, run_at, title, comment, snapshot, secrets, gray_rules, gray_strategy, base_release_id, request_id, created_by, created_at, updated_at)
		VALUES(?,?,?,?, 'pending', ?,?,?,?,?,?,?,?,?,?,?,?)`,
		sc.App, sc.Env, sc.Cluster, sc.NS, runAt.UTC().Format(time.RFC3339), in.Title, in.Comment, string(snap), string(sec), gray, in.GrayStrategy, base, requestID, p.Name(), now, now)
}

// Schedules lists scheduled releases p can see, newest first, optionally
// for one app and/or one status.
func (s *Service) Schedules(p *Principal, app, status string) ([]Schedule, error) {
	ids, err := s.visibleAppIDs(p)
	if err != nil {
		return nil, err
	}
	if app != "" {
		if err := s.need(p, app, RoleViewer); err != nil {
			return nil, err
		}
		ids = []string{app}
	}
	out := []Schedule{}
	if len(ids) == 0 {
		return out, nil
	}
	q := `SELECT ` + schedCols + ` FROM schedules WHERE app_id IN (` + placeholders(len(ids)) + `)`
	args := []any{}
	for _, id := range ids {
		args = append(args, id)
	}
	if status != "" {
		q += ` AND status = ?`
		args = append(args, status)
	}
	f, fa := tokenEnvFilter(p, "env")
	q += f
	args = append(args, fa...)
	q += ` ORDER BY CASE WHEN status IN ('pending','running') THEN 0 ELSE 1 END, run_at DESC LIMIT 200`
	rows, err := s.DB.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		x, err := scanSchedule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *x)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		out[i].CanCancel = s.canCancelSchedule(p, &out[i])
	}
	return out, nil
}

func (s *Service) canCancelSchedule(p *Principal, x *Schedule) bool {
	return x.Status == "pending" && roleRank[s.RoleIn(p, x.Scope.App, x.Scope.Env)] >= roleRank[RoleEditor]
}

func (s *Service) scheduleSnapshot(id int64) (map[string]string, []string, error) {
	var snap, sec string
	if err := s.DB.QueryRow(`SELECT snapshot, secrets FROM schedules WHERE id = ?`, id).Scan(&snap, &sec); err != nil {
		return nil, nil, err
	}
	var m map[string]string
	var secrets []string
	if err := json.Unmarshal([]byte(snap), &m); err != nil {
		return nil, nil, err
	}
	_ = json.Unmarshal([]byte(sec), &secrets)
	return m, secrets, nil
}

// GetSchedule loads one schedule with what it will change relative to the
// release that was current when it was scheduled.
func (s *Service) GetSchedule(p *Principal, id int64) (*Schedule, error) {
	x, err := scanSchedule(s.DB.QueryRow(`SELECT `+schedCols+` FROM schedules WHERE id = ?`, id))
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := s.needEnv(p, x.Scope.Env); err != nil {
		return nil, ErrNotFound
	}
	if err := s.need(p, x.Scope.App, RoleViewer); err != nil {
		return nil, err
	}
	snap, secrets, err := s.scheduleSnapshot(id)
	if err != nil {
		return nil, err
	}
	newPlain, err := s.plainMap(snap, secrets)
	if err != nil {
		return nil, err
	}
	oldPlain, oldSec := map[string]string{}, map[string]bool{}
	if x.BaseReleaseID != nil {
		if base, err := s.releaseByID(s.DB, *x.BaseReleaseID); err == nil {
			if oldPlain, err = s.plainMap(base.Content, base.Secrets); err != nil {
				return nil, err
			}
			oldSec = toSet(base.Secrets)
		}
	}
	x.Changes = maskChanges(formats.Diff(oldPlain, newPlain), toSet(secrets), oldSec)
	x.CanCancel = s.canCancelSchedule(p, x)
	return x, nil
}

func maskChanges(ch []formats.Change, a, b map[string]bool) []formats.Change {
	for i := range ch {
		if a[ch[i].Key] || b[ch[i].Key] {
			ch[i].Secret = true
			if ch[i].Old != "" {
				ch[i].Old = Mask
			}
			if ch[i].New != "" {
				ch[i].New = Mask
			}
		}
	}
	return ch
}

// CancelSchedule calls off a pending scheduled release.
func (s *Service) CancelSchedule(p *Principal, id int64) (*Schedule, error) {
	x, err := s.GetSchedule(p, id)
	if err != nil {
		return nil, err
	}
	if roleRank[s.RoleIn(p, x.Scope.App, x.Scope.Env)] < roleRank[RoleEditor] {
		return nil, ErrForbidden
	}
	res, err := s.DB.Exec(`UPDATE schedules SET status = 'cancelled', message = ?, updated_at = ? WHERE id = ? AND status = 'pending'`, "由 "+p.Name()+" 取消", s.ts(), id)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, conflict("定时发布已是 %s 状态，不能取消", x.Status)
	}
	s.audit(p, "schedule.cancel", x.Scope, map[string]any{"scheduleId": id})
	return s.GetSchedule(p, id)
}

// RunDue executes every pending schedule whose time has come and returns
// how many it handled. The scheduler calls it every second; tests call it
// directly with a chosen time.
func (s *Service) RunDue(now time.Time) int {
	rows, err := s.DB.Query(`SELECT id FROM schedules WHERE status = 'pending' AND run_at <= ? ORDER BY run_at, id`, now.UTC().Format(time.RFC3339))
	if err != nil {
		log.Printf("scheduler: %v", err)
		return 0
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	n := 0
	for _, id := range ids {
		res, err := s.DB.Exec(`UPDATE schedules SET status = 'running', updated_at = ? WHERE id = ? AND status = 'pending'`, s.ts(), id)
		if err != nil {
			continue
		}
		if c, _ := res.RowsAffected(); c == 0 {
			continue // someone else took it, or it was cancelled
		}
		s.runSchedule(id, now)
		n++
	}
	return n
}

func (s *Service) runSchedule(id int64, now time.Time) {
	x, err := scanSchedule(s.DB.QueryRow(`SELECT `+schedCols+` FROM schedules WHERE id = ?`, id))
	if err != nil {
		log.Printf("scheduler: load #%d: %v", id, err)
		return
	}
	actor := &Principal{User: x.CreatedBy}
	finish := func(status, msg string, rel *Release) {
		var rid any
		if rel != nil {
			rid = rel.ID
		}
		if err := s.finishSchedule(id, x.Scope, status, msg, rid); err != nil {
			log.Printf("scheduler: recording #%d as %s: %v", id, status, err)
		}
		s.audit(&Principal{User: "scheduler"}, "schedule."+status, x.Scope, map[string]any{"scheduleId": id, "message": msg, "release": rid})
	}
	ns, err := s.namespace(x.Scope.App, x.Scope.NS)
	if err != nil {
		finish("failed", "命名空间已不存在", nil)
		return
	}
	var baseID int64
	if x.BaseReleaseID != nil {
		baseID = *x.BaseReleaseID
	}
	// stillBase refuses to run once anything was released after the
	// schedule was made: its snapshot would overwrite that release.
	stillBase := func(q queryer) error {
		head, err := s.headRelease(q, x.Scope)
		if err != nil {
			return err
		}
		var headID int64
		if head != nil {
			headID = head.ID
		}
		if headID != baseID {
			return &staleSchedule{msg: "安排定时发布之后又发布过 v" + itoa(head.Version) + "，为避免覆盖那次发布，这次定时发布没有执行"}
		}
		return nil
	}
	if err := stillBase(s.DB); err != nil {
		if st, ok := err.(*staleSchedule); ok {
			finish("stale", st.msg, nil)
		} else {
			finish("failed", err.Error(), nil)
		}
		return
	}
	g, err := s.gateAt(nil, x.Scope, now)
	if err != nil {
		finish("failed", err.Error(), nil)
		return
	}
	if !g.Open {
		finish("failed", "到点时不允许发布："+g.Message, nil)
		return
	}
	snap, secrets, err := s.scheduleSnapshot(id)
	if err != nil {
		finish("failed", err.Error(), nil)
		return
	}
	plain, err := s.plainMap(snap, secrets)
	if err != nil {
		finish("failed", err.Error(), nil)
		return
	}
	if issues := s.validateDraft(ns, x.Scope, plain); len(issues) > 0 {
		finish("failed", "配置校验未通过："+issues[0].Error(), nil)
		return
	}
	in := PublishInput{Title: x.Title, Comment: x.Comment, Gray: x.Gray, GrayStrategy: x.GrayStrategy}
	if in.Comment == "" {
		in.Comment = "定时发布 #" + itoa(id)
	}
	if err := s.grayGuard(s.DB, x.Scope, in.Gray, in.GrayStrategy); err != nil {
		finish("failed", err.Error(), nil)
		return
	}
	s.at("schedule")
	// The head is checked again under the writer lock (a release may have
	// gone out since the check above), and the schedule is marked done in
	// the same transaction as its release, so it can never run twice.
	rel, err := s.doPublish(actor, x.Scope, in, func(tx *Tx) (map[string]string, []string, error) {
		if err := stillBase(tx); err != nil {
			return nil, nil, err
		}
		return snap, secrets, nil
	}, func(tx *Tx, rel *Release) error {
		res, err := tx.Exec(`UPDATE schedules SET status = 'done', message = '', release_id = ?, updated_at = ? WHERE id = ? AND status = 'running'`, rel.ID, s.ts(), id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return errScheduleTaken
		}
		return nil
	})
	if err != nil {
		if st, ok := err.(*staleSchedule); ok {
			finish("stale", st.msg, nil)
		} else if err == errScheduleTaken {
			log.Printf("scheduler: #%d was finished by another replica", id)
		} else {
			finish("failed", err.Error(), nil)
		}
		return
	}
	s.audit(&Principal{User: "scheduler"}, "schedule.done", x.Scope, map[string]any{"scheduleId": id, "message": "", "release": rel.ID})
}

// errScheduleTaken means another replica finished the schedule first.
var errScheduleTaken = errors.New("schedule already finished")

// staleSchedule means a release went out after the schedule was made.
type staleSchedule struct{ msg string }

func (e *staleSchedule) Error() string { return e.msg }

// StartScheduler runs due schedules every interval until StopScheduler.
// Schedules left "running" by a crash are retried.
func (s *Service) StartScheduler(interval time.Duration) {
	if s.cl == nil {
		// standalone: whatever was running when we stopped was ours
		_, _ = s.DB.Exec(`UPDATE schedules SET status = 'pending' WHERE status = 'running'`)
	}
	s.schedStop = make(chan struct{})
	stop := s.schedStop
	go func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				// with several replicas only the leader runs schedules; the
				// claim in RunDue is atomic anyway, this just avoids the race
				if s.IsLeader() {
					s.RunDue(s.now())
				}
			}
		}
	}()
	// The metric gate has its own loop: a slow metric source must not
	// delay scheduled releases.
	go func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				if s.IsLeader() {
					s.RunGates(s.now())
				}
			}
		}
	}()
	// Secret expiry reminders change at most daily; a minute is plenty.
	go func() {
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				if s.IsLeader() {
					s.RunExpiry(s.now())
				}
			}
		}
	}()
}

// StopScheduler stops the background scheduler, if running.
func (s *Service) StopScheduler() {
	s.schedOnce.Do(func() {
		if s.schedStop != nil {
			close(s.schedStop)
		}
	})
}

// recoverSchedules puts back schedules a replica claimed but never
// finished (it died mid-run), so the leader runs them again.
func (s *Service) recoverSchedules(before time.Time) {
	res, err := s.DB.Exec(`UPDATE schedules SET status = 'pending' WHERE status = 'running' AND updated_at < ?`, before.UTC().Format(time.RFC3339Nano))
	if err == nil {
		if n, _ := res.RowsAffected(); n > 0 {
			log.Printf("cluster: re-queued %d schedule(s) left running by a stopped replica", n)
		}
	}
}

// finishSchedule records how a schedule ended. A schedule that did not
// publish queues its "release.schedule-<status>" webhook in the same
// transaction.
func (s *Service) finishSchedule(id int64, sc Scope, status, msg string, rid any) error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE schedules SET status = ?, message = ?, release_id = ?, updated_at = ? WHERE id = ?`, status, msg, rid, s.ts(), id); err != nil {
		return err
	}
	if status != "done" {
		if err := s.enqueueWebhooks(tx, sc, "schedule-"+status, nil); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if status != "done" {
		s.pokeWebhooks()
	}
	return nil
}

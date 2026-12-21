package core

import (
	"database/sql"
	"encoding/json"
	"time"

	"github.com/Chenfyuan/dbollo/server/internal/formats"
)

// ChangeRequest is a publish waiting for a second person's approval.
type ChangeRequest struct {
	ID            int64            `json:"id"`
	Scope         Scope            `json:"scope"`
	Title         string           `json:"title"`
	Description   string           `json:"description"`
	Status        string           `json:"status"` // open | approved | rejected | closed | stale
	Author        string           `json:"author"`
	Reviewer      string           `json:"reviewer"`
	ReviewComment string           `json:"reviewComment"`
	BaseReleaseID *int64           `json:"baseReleaseId"`
	ReleaseID     *int64           `json:"releaseId"`
	Gray          *GrayRules       `json:"gray"`
	ScheduledAt   string           `json:"scheduledAt,omitempty"`
	GrayStrategy  string           `json:"grayStrategy,omitempty"`
	ScheduleID    *int64           `json:"scheduleId,omitempty"`
	CreatedAt     string           `json:"createdAt"`
	UpdatedAt     string           `json:"updatedAt"`
	Changes       []formats.Change `json:"changes,omitempty"`
	CanReview     bool             `json:"canReview"`
}

const reqCols = `id, app_id, env, cluster, ns, title, description, status, author, reviewer, review_comment, base_release_id, release_id, gray_rules, created_at, updated_at, scheduled_at, gray_strategy`

func scanRequest(row interface{ Scan(...any) error }) (*ChangeRequest, error) {
	var r ChangeRequest
	var gray sql.NullString
	if err := row.Scan(&r.ID, &r.Scope.App, &r.Scope.Env, &r.Scope.Cluster, &r.Scope.NS, &r.Title, &r.Description, &r.Status, &r.Author, &r.Reviewer, &r.ReviewComment, &r.BaseReleaseID, &r.ReleaseID, &gray, &r.CreatedAt, &r.UpdatedAt, &r.ScheduledAt, &r.GrayStrategy); err != nil {
		return nil, err
	}
	if gray.Valid && gray.String != "" {
		var g GrayRules
		if json.Unmarshal([]byte(gray.String), &g) == nil {
			r.Gray = &g
		}
	}
	return &r, nil
}

func (s *Service) openRequest(sc Scope) (*ChangeRequest, error) {
	r, err := scanRequest(s.DB.QueryRow(`SELECT `+reqCols+` FROM change_requests WHERE app_id = ? AND env = ? AND cluster = ? AND ns = ? AND status = 'open'`, sc.App, sc.Env, sc.Cluster, sc.NS))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return r, err
}

func (s *Service) openChangeRequest(p *Principal, sc Scope, in PublishInput, head *Release, stored map[string]string, secrets []string, draftHash string) (*ChangeRequest, error) {
	if old, _ := s.openRequest(sc); old != nil {
		return nil, conflict("已有待审批的发布申请 #%d，请先处理", old.ID)
	}
	snap, _ := json.Marshal(stored)
	sec, _ := json.Marshal(secrets)
	var gray any
	if in.Gray != nil {
		b, _ := json.Marshal(in.Gray)
		gray = string(b)
	}
	var base any
	if head != nil {
		base = head.ID
	}
	title := in.Title
	if title == "" {
		title = "发布 " + sc.NS
	}
	now := s.ts()
	schedAt := ""
	if in.ScheduleAt != "" {
		if t, err := time.Parse(time.RFC3339, in.ScheduleAt); err == nil {
			schedAt = t.UTC().Format(time.RFC3339)
		}
	}
	id, err := s.DB.InsertID(`INSERT INTO change_requests(app_id, env, cluster, ns, title, description, status, author, base_release_id, snapshot, secrets, draft_hash, gray_rules, created_at, updated_at, scheduled_at, gray_strategy) VALUES(?,?,?,?,?,?, 'open', ?,?,?,?,?,?,?,?,?,?)`,
		sc.App, sc.Env, sc.Cluster, sc.NS, title, in.Comment, p.Name(), base, string(snap), string(sec), draftHash, gray, now, now, schedAt, in.GrayStrategy)
	if err != nil {
		return nil, err
	}
	s.audit(p, "request.open", sc, map[string]any{"requestId": id, "title": title})
	return s.GetRequest(p, id)
}

// Requests lists change requests visible to p, optionally by status.
func (s *Service) Requests(p *Principal, status string) ([]ChangeRequest, error) {
	ids, err := s.visibleAppIDs(p)
	if err != nil {
		return nil, err
	}
	out := []ChangeRequest{}
	if len(ids) == 0 {
		return out, nil
	}
	q := `SELECT ` + reqCols + ` FROM change_requests WHERE app_id IN (` + placeholders(len(ids)) + `)`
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
	q += ` ORDER BY id DESC LIMIT 200`
	rows, err := s.DB.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		r, err := scanRequest(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		out[i].CanReview = s.canReview(p, &out[i])
	}
	return out, nil
}

func (s *Service) canReview(p *Principal, r *ChangeRequest) bool {
	return r.Status == "open" && r.Author != p.Name() && p.TokenApp == "" && roleRank[s.RoleOf(p, r.Scope.App)] >= roleRank[RoleOwner]
}

// GetRequest loads one request with its diff against the base release.
func (s *Service) GetRequest(p *Principal, id int64) (*ChangeRequest, error) {
	r, err := scanRequest(s.DB.QueryRow(`SELECT `+reqCols+` FROM change_requests WHERE id = ?`, id))
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := s.needEnv(p, r.Scope.Env); err != nil {
		return nil, ErrNotFound
	}
	if err := s.need(p, r.Scope.App, RoleViewer); err != nil {
		return nil, err
	}
	snap, secrets, err := s.requestSnapshot(id)
	if err != nil {
		return nil, err
	}
	newPlain, err := s.plainMap(snap)
	if err != nil {
		return nil, err
	}
	oldPlain := map[string]string{}
	oldSecrets := map[string]bool{}
	if r.BaseReleaseID != nil {
		if base, err := s.releaseByID(s.DB, *r.BaseReleaseID); err == nil {
			if oldPlain, err = s.plainMap(base.Content); err != nil {
				return nil, err
			}
			oldSecrets = toSet(base.Secrets)
		}
	}
	ch := formats.Diff(oldPlain, newPlain)
	sec := toSet(secrets)
	for i := range ch {
		if sec[ch[i].Key] || oldSecrets[ch[i].Key] {
			ch[i].Secret = true
			if ch[i].Old != "" {
				ch[i].Old = Mask
			}
			if ch[i].New != "" {
				ch[i].New = Mask
			}
		}
	}
	r.Changes = ch
	r.CanReview = s.canReview(p, r)
	var sid int64
	if s.DB.QueryRow(`SELECT id FROM schedules WHERE request_id = ? ORDER BY id DESC LIMIT 1`, id).Scan(&sid) == nil {
		r.ScheduleID = &sid
	}
	return r, nil
}

func (s *Service) requestSnapshot(id int64) (map[string]string, []string, error) {
	var snap, sec, hash string
	if err := s.DB.QueryRow(`SELECT snapshot, secrets, draft_hash FROM change_requests WHERE id = ?`, id).Scan(&snap, &sec, &hash); err != nil {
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

// ApproveInput is the reviewer's decision. GrayStrategy fills in for a
// request opened before a gray release started; Override lets an owner
// approve outside a window or during a freeze.
type ApproveInput struct {
	Comment      string `json:"comment"`
	GrayStrategy string `json:"grayStrategy,omitempty"`
	Override
}

// Approve publishes exactly the reviewed snapshot (now, or at the time the
// author scheduled). It refuses if the draft changed after the request was
// opened, so what was reviewed is what ships.
func (s *Service) Approve(p *Principal, id int64, in ApproveInput) (*ChangeRequest, error) {
	comment := in.Comment
	r, err := s.GetRequest(p, id)
	if err != nil {
		return nil, err
	}
	if r.Status != "open" {
		return nil, conflict("申请已是 %s 状态", r.Status)
	}
	if r.Author == p.Name() {
		return nil, conflict("不能审批自己提交的申请")
	}
	if !s.canReview(p, r) {
		return nil, ErrForbidden
	}
	snap, secrets, err := s.requestSnapshot(id)
	if err != nil {
		return nil, err
	}
	var draftHash string
	_ = s.DB.QueryRow(`SELECT draft_hash FROM change_requests WHERE id = ?`, id).Scan(&draftHash)
	items, err := s.draftItems(s.DB, r.Scope)
	if err != nil {
		return nil, err
	}
	cur, curSec := itemsToStored(items)
	curPlain, err := s.plainMap(cur)
	if err != nil {
		return nil, err
	}
	if hashPlain(curPlain, curSec) != draftHash {
		_, _ = s.DB.Exec(`UPDATE change_requests SET status = 'stale', reviewer = ?, updated_at = ? WHERE id = ?`, p.Name(), s.ts(), id)
		s.audit(p, "request.stale", r.Scope, map[string]any{"requestId": id})
		return nil, conflict("提交审批后草稿又被修改过，申请已失效，请重新提交")
	}
	strategy := r.GrayStrategy
	if strategy == "" {
		strategy = in.GrayStrategy
	}
	pub := PublishInput{Title: r.Title, Comment: r.Description, Gray: r.Gray, GrayStrategy: strategy}
	author := &Principal{User: r.Author}
	if r.ScheduledAt != "" {
		if at, err := time.Parse(time.RFC3339, r.ScheduledAt); err == nil && at.After(s.now()) {
			if err := s.checkGateAt(r.Scope, at); err != nil {
				return nil, err
			}
			head, err := s.headRelease(s.DB, r.Scope)
			if err != nil {
				return nil, err
			}
			if _, err := s.createSchedule(author, r.Scope, pub, at, head, snap, secrets, &id); err != nil {
				return nil, err
			}
			if _, err := s.DB.Exec(`UPDATE change_requests SET status = 'approved', reviewer = ?, review_comment = ?, updated_at = ? WHERE id = ?`, p.Name(), comment, s.ts(), id); err != nil {
				return nil, err
			}
			s.audit(p, "request.approve", r.Scope, map[string]any{"requestId": id, "scheduledAt": r.ScheduledAt})
			return s.GetRequest(p, id)
		}
	}
	if err := s.grayGuard(s.DB, r.Scope, r.Gray, strategy); err != nil {
		return nil, err
	}
	if over, err := s.checkGate(p, r.Scope, in.Override, "request.approve"); err != nil {
		return nil, err
	} else if over {
		pub.Comment = emergencyComment(pub.Comment, in.Override)
	}
	rel, err := s.doPublish(author, r.Scope, pub, snap, secrets)
	if err != nil {
		return nil, err
	}
	if _, err := s.DB.Exec(`UPDATE change_requests SET status = 'approved', reviewer = ?, review_comment = ?, release_id = ?, updated_at = ? WHERE id = ?`, p.Name(), comment, rel.ID, s.ts(), id); err != nil {
		return nil, err
	}
	s.audit(p, "request.approve", r.Scope, map[string]any{"requestId": id, "releaseId": rel.ID, "version": rel.Version})
	return s.GetRequest(p, id)
}

// Reject closes a request without publishing. The author may also close
// (withdraw) their own request.
func (s *Service) Reject(p *Principal, id int64, comment string) (*ChangeRequest, error) {
	r, err := s.GetRequest(p, id)
	if err != nil {
		return nil, err
	}
	if r.Status != "open" {
		return nil, conflict("申请已是 %s 状态", r.Status)
	}
	status := "rejected"
	switch {
	case r.Author == p.Name():
		status = "closed"
	case !s.canReview(p, r):
		return nil, ErrForbidden
	}
	if _, err := s.DB.Exec(`UPDATE change_requests SET status = ?, reviewer = ?, review_comment = ?, updated_at = ? WHERE id = ?`, status, p.Name(), comment, s.ts(), id); err != nil {
		return nil, err
	}
	s.audit(p, "request."+status, r.Scope, map[string]any{"requestId": id})
	return s.GetRequest(p, id)
}

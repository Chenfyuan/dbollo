package core

import (
	"database/sql"
	"regexp"

	"github.com/Chenfyuan/dbollo/server/internal/push"
)

// Release tags (2.0, roadmap item A2) name a release of one namespace scope,
// e.g. "stable" or "canary". A client that asks for a tag gets the release
// the tag points to instead of the head or the gray release; moving the tag
// back to an older release is a rollback for those clients.

// Tag is one release tag.
type Tag struct {
	Name      string `json:"name"`
	ReleaseID int64  `json:"releaseId"`
	Version   int64  `json:"version"`
	Comment   string `json:"comment"`
	UpdatedBy string `json:"updatedBy"`
	UpdatedAt string `json:"updatedAt"`
}

// TagInput moves (or creates) a tag.
type TagInput struct {
	ReleaseID int64  `json:"releaseId"`
	Comment   string `json:"comment"`
	Override
}

var tagRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

// ValidTag checks a tag name: lowercase letters, digits, _ and -, starting
// with a letter, at most 32 characters.
func ValidTag(t string) bool { return tagRe.MatchString(t) }

// Tags lists the tags of a namespace scope.
func (s *Service) Tags(p *Principal, sc Scope) ([]Tag, error) {
	if _, err := s.checkScope(p, sc, RoleViewer); err != nil {
		return nil, err
	}
	return s.tagsQ(s.DB, sc)
}

func (s *Service) tagsQ(q queryer, sc Scope) ([]Tag, error) {
	rows, err := q.Query(`SELECT t.tag, t.release_id, r.version, t.comment, t.updated_by, t.updated_at FROM release_tags t
		JOIN releases r ON r.id = t.release_id
		WHERE t.app_id = ? AND t.env = ? AND t.cluster = ? AND t.ns = ? ORDER BY t.tag`, sc.App, sc.Env, sc.Cluster, sc.NS)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Tag{}
	for rows.Next() {
		var t Tag
		if err := rows.Scan(&t.Name, &t.ReleaseID, &t.Version, &t.Comment, &t.UpdatedBy, &t.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// tagReleases loads the release behind every tag of a scope, for the
// client cache.
func (s *Service) tagReleases(q queryer, sc Scope) (map[string]*Release, error) {
	tags, err := s.tagsQ(q, sc)
	if err != nil || len(tags) == 0 {
		return nil, err
	}
	out := make(map[string]*Release, len(tags))
	for _, t := range tags {
		r, err := s.releaseByID(q, t.ReleaseID)
		if err != nil {
			return nil, err
		}
		out[t.Name] = r
	}
	return out, nil
}

// SetTag points a tag at a release of the same scope. Moving a tag changes
// what tagged clients get, so it follows the release rules: editors and
// up, release windows and freezes (with the usual emergency override), and
// in namespaces that require approval only owners may move tags.
func (s *Service) SetTag(p *Principal, sc Scope, name string, in TagInput) (*Tag, error) {
	ns, err := s.checkScope(p, sc, RoleEditor)
	if err != nil {
		return nil, err
	}
	if !ValidTag(name) {
		return nil, bad("标签名只能包含小写字母、数字、_ 和 -，以字母开头，最长 32 个字符")
	}
	if ns.RequireApproval {
		if err := s.needIn(p, sc.App, sc.Env, RoleOwner); err != nil {
			return nil, &ForbiddenError{Msg: "这个命名空间发布需要审批，只有负责人可以移动标签"}
		}
	}
	target, err := s.releaseByID(s.DB, in.ReleaseID)
	if err != nil {
		return nil, err
	}
	if target.Scope != sc {
		return nil, ErrNotFound
	}
	var old int64
	err = s.DB.QueryRow(`SELECT release_id FROM release_tags WHERE app_id = ? AND env = ? AND cluster = ? AND ns = ? AND tag = ?`,
		sc.App, sc.Env, sc.Cluster, sc.NS, name).Scan(&old)
	if err != nil && err != sql.ErrNoRows {
		return nil, err
	}
	if old == target.ID {
		return nil, conflict("标签 %s 已经指向 v%d", name, target.Version)
	}
	comment := in.Comment
	if over, err := s.checkGate(p, sc, in.Override, "tag"); err != nil {
		return nil, err
	} else if over {
		comment = emergencyComment(comment, in.Override)
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	now := s.ts()
	if _, err := tx.Exec(`INSERT INTO release_tags(app_id, env, cluster, ns, tag, release_id, comment, updated_by, updated_at) VALUES(?,?,?,?,?,?,?,?,?)
		ON CONFLICT(app_id, env, cluster, ns, tag) DO UPDATE SET release_id = excluded.release_id, comment = excluded.comment, updated_by = excluded.updated_by, updated_at = excluded.updated_at`,
		sc.App, sc.Env, sc.Cluster, sc.NS, name, target.ID, comment, p.Name(), now); err != nil {
		return nil, err
	}
	if err := s.enqueueEvent(tx, sc, "tag", target, hookExtra{Message: name}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	detail := map[string]any{"tag": name, "releaseId": target.ID, "version": target.Version, "comment": comment}
	if old != 0 {
		detail["from"] = old
	}
	s.audit(p, "release.tag", sc, detail)
	s.tagChanged(sc)
	return &Tag{Name: name, ReleaseID: target.ID, Version: target.Version, Comment: comment, UpdatedBy: p.Name(), UpdatedAt: now}, nil
}

// DeleteTag removes a tag. Clients that asked for it get the normal
// release (head or gray) from then on.
func (s *Service) DeleteTag(p *Principal, sc Scope, name string) error {
	ns, err := s.checkScope(p, sc, RoleEditor)
	if err != nil {
		return err
	}
	if ns.RequireApproval {
		if err := s.needIn(p, sc.App, sc.Env, RoleOwner); err != nil {
			return &ForbiddenError{Msg: "这个命名空间发布需要审批，只有负责人可以删除标签"}
		}
	}
	res, err := s.DB.Exec(`DELETE FROM release_tags WHERE app_id = ? AND env = ? AND cluster = ? AND ns = ? AND tag = ?`, sc.App, sc.Env, sc.Cluster, sc.NS, name)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	s.audit(p, "release.untag", sc, map[string]any{"tag": name})
	s.tagChanged(sc)
	return nil
}

// tagChanged invalidates the scope and wakes its watchers and the webhook
// worker, as a release does (without counting as one).
func (s *Service) tagChanged(sc Scope) {
	s.dropCache(sc.key())
	s.emit("tag", sc)
	n := s.Hub.Publish(push.Event{Key: sc.key(), App: sc.App, Env: sc.Env, Cluster: sc.Cluster, Namespace: sc.NS, Kind: "tag"})
	s.Metrics.PushesSent.Add(int64(n))
	s.pokeWebhooks()
}

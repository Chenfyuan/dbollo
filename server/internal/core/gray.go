package core

import (
	"database/sql"
	"encoding/json"
	"hash/fnv"
	"net"
	"sort"
	"strings"
)

// GrayRules choose which clients get a gray release. A client matches when
// its IP is listed, one of its labels is listed, or its stable hash bucket
// (by instance id, else IP) falls under Percent.
type GrayRules struct {
	IPs     []string `json:"ips"`
	Labels  []string `json:"labels"`
	Percent int      `json:"percent"`
}

func (g *GrayRules) normalize() error {
	clean := func(in []string) []string {
		seen := map[string]bool{}
		out := []string{}
		for _, v := range in {
			v = strings.TrimSpace(v)
			if v != "" && !seen[v] {
				seen[v] = true
				out = append(out, v)
			}
		}
		sort.Strings(out)
		return out
	}
	g.IPs = clean(g.IPs)
	g.Labels = clean(g.Labels)
	for _, ip := range g.IPs {
		if net.ParseIP(ip) == nil {
			if _, _, err := net.ParseCIDR(ip); err != nil {
				return bad("灰度 IP 不合法: %s", ip)
			}
		}
	}
	if g.Percent < 0 || g.Percent > 100 {
		return bad("灰度比例要在 0-100 之间")
	}
	if len(g.IPs) == 0 && len(g.Labels) == 0 && g.Percent == 0 {
		return bad("灰度规则至少要有一个 IP、标签或比例")
	}
	return nil
}

// Bucket maps an identity to 0..99 stably.
func Bucket(id string) int {
	h := fnv.New32a()
	h.Write([]byte(id))
	return int(h.Sum32() % 100)
}

// Match reports whether a client is in the gray group.
func (g *GrayRules) Match(c ClientInfo) bool {
	if c.IP != "" {
		ip := net.ParseIP(c.IP)
		for _, r := range g.IPs {
			if r == c.IP {
				return true
			}
			if _, n, err := net.ParseCIDR(r); err == nil && ip != nil && n.Contains(ip) {
				return true
			}
		}
	}
	for _, l := range c.Labels {
		for _, r := range g.Labels {
			if l == r {
				return true
			}
		}
	}
	if g.Percent > 0 {
		id := c.ID
		if id == "" {
			id = c.IP
		}
		if id != "" && Bucket(id) < g.Percent {
			return true
		}
	}
	return false
}

// Gray is a gray release in progress or finished.
type Gray struct {
	ID        int64     `json:"id"`
	Status    string    `json:"status"` // active | promoted | aborted
	Rules     GrayRules `json:"rules"`
	ReleaseID int64     `json:"releaseId"`
	Version   int64     `json:"version"`
	CreatedBy string    `json:"createdBy"`
	CreatedAt string    `json:"createdAt"`
	UpdatedAt string    `json:"updatedAt"`
	Instances int       `json:"instances"`
}

func (s *Service) activeGray(q queryer, sc Scope) (*Gray, error) {
	g, err := s.grayRow(q, sc)
	if err != nil || g == nil {
		return g, err
	}
	g.Instances = s.countGray(sc)
	return g, nil
}

// grayRow is activeGray without the instance count. Use it inside a write
// transaction: counting reads other replicas' instances through the pool,
// and a transaction must not wait on the pool while it holds the writer
// lock that other pooled connections are queued behind.
func (s *Service) grayRow(q queryer, sc Scope) (*Gray, error) {
	var g Gray
	var rules string
	var rid sql.NullInt64
	err := q.QueryRow(`SELECT id, status, rules, release_id, created_by, created_at, updated_at FROM grays WHERE app_id = ? AND env = ? AND cluster = ? AND ns = ? AND status = 'active'`, sc.App, sc.Env, sc.Cluster, sc.NS).
		Scan(&g.ID, &g.Status, &rules, &rid, &g.CreatedBy, &g.CreatedAt, &g.UpdatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(rules), &g.Rules)
	g.ReleaseID = rid.Int64
	_ = q.QueryRow(`SELECT version FROM releases WHERE id = ?`, g.ReleaseID).Scan(&g.Version)
	return &g, nil
}

func (s *Service) upsertGray(tx *Tx, sc Scope, rules *GrayRules, releaseID int64, actor string) error {
	rb, _ := json.Marshal(rules)
	now := s.ts()
	g, err := s.grayRow(tx, sc)
	if err != nil {
		return err
	}
	if g != nil {
		if _, err = tx.Exec(`UPDATE grays SET rules = ?, release_id = ?, updated_at = ? WHERE id = ?`, string(rb), releaseID, now, g.ID); err != nil {
			return err
		}
		return s.endRollouts(tx, g.ID, releaseID, "灰度由 "+actor+" 重新发布，原来的门禁观察和自动放量已结束")
	}
	_, err = tx.Exec(`INSERT INTO grays(app_id, env, cluster, ns, status, rules, release_id, created_by, created_at, updated_at) VALUES(?,?,?,?, 'active', ?,?,?,?,?)`,
		sc.App, sc.Env, sc.Cluster, sc.NS, string(rb), releaseID, actor, now, now)
	return err
}

// UpdateGrayRules changes who receives the active gray release, e.g. to
// go from 5% to 50% without publishing again.
func (s *Service) UpdateGrayRules(p *Principal, sc Scope, rules GrayRules, ov Override) error {
	if _, err := s.checkScope(p, sc, RoleEditor); err != nil {
		return err
	}
	if err := rules.normalize(); err != nil {
		return err
	}
	g, err := s.activeGray(s.DB, sc)
	if err != nil {
		return err
	}
	if g == nil {
		return conflict("没有进行中的灰度")
	}
	if _, err := s.checkGate(p, sc, ov, "gray.rules"); err != nil {
		return err
	}
	rb, _ := json.Marshal(rules)
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := sameGray(tx, g.ID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE grays SET rules = ?, updated_at = ? WHERE id = ?`, string(rb), s.ts(), g.ID); err != nil {
		return err
	}
	paused, err := s.pauseRolloutFor(tx, g.ID, "灰度规则被 "+p.Name()+" 手动修改，自动放量已暂停，确认后可以继续")
	if err != nil {
		return err
	}
	if err := s.enqueueWebhooks(tx, sc, "gray", nil); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.audit(p, "gray.rules", sc, map[string]any{"from": g.Rules, "to": rules, "rolloutPaused": paused})
	s.released(sc, "gray", nil)
	return nil
}

// PromoteGray makes the gray release the release for everyone.
func (s *Service) PromoteGray(p *Principal, sc Scope, ov Override) (*Release, error) {
	ns, err := s.checkScope(p, sc, RoleEditor)
	if err != nil {
		return nil, err
	}
	g, err := s.activeGray(s.DB, sc)
	if err != nil {
		return nil, err
	}
	if g == nil {
		return nil, conflict("没有进行中的灰度")
	}
	if ns.RequireApproval && !p.Admin && s.RoleOf(p, sc.App) != RoleOwner {
		return nil, ErrForbidden
	}
	gr, err := s.releaseByID(s.DB, g.ReleaseID)
	if err != nil {
		return nil, err
	}
	comment := gr.Comment
	if over, err := s.checkGate(p, sc, ov, "gray.promote"); err != nil {
		return nil, err
	} else if over {
		comment = emergencyComment(comment, ov)
	}
	s.at("promote")
	tx, err := s.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	// The gray may have been promoted, aborted or republished with other
	// content since we read it; promote only the gray we checked.
	if now, err := s.grayRow(tx, sc); err != nil {
		return nil, err
	} else if now == nil || now.ID != g.ID || now.ReleaseID != g.ReleaseID {
		return nil, conflict("灰度在这期间被其他人改过（全量、结束或重新发布），请刷新后再操作")
	}
	src := gr.ID
	r, err := s.insertRelease(tx, sc, "灰度全量 (来自 v"+itoa(gr.Version)+")", comment, "promote", gr.Content, gr.Secrets, &src, p.Name(), true)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`UPDATE grays SET status = 'promoted', updated_at = ? WHERE id = ?`, s.ts(), g.ID); err != nil {
		return nil, err
	}
	if err := s.endRollouts(tx, g.ID, 0, "由 "+p.Name()+" 手动全量"); err != nil {
		return nil, err
	}
	if err := s.enqueueWebhooks(tx, sc, "promote", r); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.audit(p, "gray.promote", sc, map[string]any{"grayVersion": gr.Version, "releaseId": r.ID})
	s.released(sc, "promote", r)
	return r, nil
}

// AbortGray ends the gray release; gray clients go back to the head.
func (s *Service) AbortGray(p *Principal, sc Scope) error {
	if _, err := s.checkScope(p, sc, RoleEditor); err != nil {
		return err
	}
	g, err := s.activeGray(s.DB, sc)
	if err != nil {
		return err
	}
	if g == nil {
		return conflict("没有进行中的灰度")
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := sameGray(tx, g.ID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE grays SET status = 'aborted', updated_at = ? WHERE id = ?`, s.ts(), g.ID); err != nil {
		return err
	}
	if err := s.endRollouts(tx, g.ID, 0, "由 "+p.Name()+" 手动撤销灰度"); err != nil {
		return err
	}
	if err := s.enqueueWebhooks(tx, sc, "abort", nil); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.audit(p, "gray.abort", sc, map[string]any{"grayVersion": g.Version})
	s.released(sc, "abort", nil)
	return nil
}

// sameGray checks, under the writer lock, that gray id is still active.
func sameGray(tx *Tx, id int64) error {
	var n int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM grays WHERE id = ? AND status = 'active'`, id).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return conflict("灰度在这期间已经结束或全量，请刷新后再操作")
	}
	return nil
}

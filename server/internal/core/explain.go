package core

import (
	"database/sql"
	"fmt"

	"github.com/Chenfyuan/dbollo/server/internal/formats"
)

// Value explanation (2.0, M2) and per-key history (2.0, T1).

// KeyChange is one release that changed a key.
type KeyChange struct {
	ReleaseID int64  `json:"releaseId"`
	Version   int64  `json:"version"`
	Kind      string `json:"kind"` // publish | gray | rollback | promote
	Title     string `json:"title"`
	Type      string `json:"type"` // added | modified | deleted
	Old       string `json:"old,omitempty"`
	New       string `json:"new,omitempty"`
	Secret    bool   `json:"secret,omitempty"`
	By        string `json:"by"`
	At        string `json:"at"`
	// ApprovedBy is set when the release went out through a change request.
	ApprovedBy string `json:"approvedBy,omitempty"`
	RequestID  int64  `json:"requestId,omitempty"`
}

// KeyHistory lists the releases of a scope that changed key, newest first.
// Gray releases are compared with the head they were based on; secret
// values are masked. limit caps the result (default 20, at most 200).
func (s *Service) KeyHistory(p *Principal, sc Scope, key string, limit int) ([]KeyChange, error) {
	ns, err := s.checkScope(p, sc, RoleViewer)
	if err != nil {
		return nil, err
	}
	if formats.IsDocument(ns.Format) {
		key = formats.ContentKey
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 200 {
		limit = 200
	}
	return s.keyHistory(sc, key, limit)
}

func (s *Service) keyHistory(sc Scope, key string, limit int) ([]KeyChange, error) {
	rows, err := s.DB.Query(`SELECT `+releaseCols+` FROM releases WHERE app_id = ? AND env = ? AND cluster = ? AND ns = ? ORDER BY version`, sc.App, sc.Env, sc.Cluster, sc.NS)
	if err != nil {
		return nil, err
	}
	var rels []*Release
	for rows.Next() {
		r, err := scanRelease(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		rels = append(rels, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	approvals, err := s.approvals(sc)
	if err != nil {
		return nil, err
	}
	out := []KeyChange{}
	// walk forward, comparing each full release with the full release
	// before it; a gray release is compared with the head it was cut from
	var prev *Release
	for _, r := range rels {
		base := prev
		ov, oOK := lookup(base, key)
		nv, nOK := lookup(r, key)
		if r.Kind != "gray" {
			prev = r
		}
		if oOK == nOK && ov == nv {
			continue
		}
		c := KeyChange{ReleaseID: r.ID, Version: r.Version, Kind: r.Kind, Title: r.Title, By: r.CreatedBy, At: r.CreatedAt, Old: ov, New: nv}
		switch {
		case !oOK:
			c.Type = "added"
		case !nOK:
			c.Type = "deleted"
		default:
			c.Type = "modified"
		}
		if isSecretIn(base, key) || isSecretIn(r, key) {
			c.Secret = true
			if c.Old != "" {
				c.Old = Mask
			}
			if c.New != "" {
				c.New = Mask
			}
		}
		if a, ok := approvals[r.ID]; ok {
			c.ApprovedBy, c.RequestID = a.reviewer, a.id
		}
		out = append(out, c)
	}
	// newest first
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func lookup(r *Release, key string) (string, bool) {
	if r == nil {
		return "", false
	}
	v, ok := r.Content[key]
	return v, ok
}

func isSecretIn(r *Release, key string) bool {
	if r == nil {
		return false
	}
	for _, k := range r.Secrets {
		if k == key {
			return true
		}
	}
	return false
}

type approval struct {
	id       int64
	reviewer string
}

// approvals maps release ids of a scope to the change request that
// produced them.
func (s *Service) approvals(sc Scope) (map[int64]approval, error) {
	rows, err := s.DB.Query(`SELECT id, reviewer, release_id FROM change_requests WHERE app_id = ? AND env = ? AND cluster = ? AND ns = ? AND status = 'approved' AND release_id IS NOT NULL`, sc.App, sc.Env, sc.Cluster, sc.NS)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]approval{}
	for rows.Next() {
		var a approval
		var rid sql.NullInt64
		if err := rows.Scan(&a.id, &a.reviewer, &rid); err != nil {
			return nil, err
		}
		if rid.Valid {
			out[rid.Int64] = a
		}
	}
	return out, rows.Err()
}

// Explanation says where the value a client gets for one key comes from.
type Explanation struct {
	Scope   Scope  `json:"scope"`
	Key     string `json:"key"`
	Format  string `json:"format"`
	Found   bool   `json:"found"`
	Value   string `json:"value,omitempty"`
	Secret  bool   `json:"secret,omitempty"`
	Summary string `json:"summary"`
	// Source is one of: namespace (this namespace's own release),
	// public (the public namespace it is associated with), override (this
	// app's override on top of the public value), merged (a document
	// merged from the public layer and this app's override).
	Source string `json:"source,omitempty"`
	// Layers are the releases the value is read from, public layer first.
	Layers []ExplainLayer `json:"layers"`
	// Notes mention what else can change the answer for some clients:
	// an active gray release, release tags, an unpublished draft.
	Notes []string `json:"notes"`
	// History is the latest changes of this key in the layer it came from.
	History []KeyChange `json:"history"`
}

// ExplainLayer is one release that took part.
type ExplainLayer struct {
	App       string `json:"app"`
	Cluster   string `json:"cluster"`
	ReleaseID int64  `json:"releaseId"`
	Version   int64  `json:"version"`
	Has       bool   `json:"has"`
	Fallback  bool   `json:"fallback,omitempty"` // read from the default cluster
}

// ExplainValue explains the value a normal (untagged, non-gray) client of
// sc gets for key. Secret values are masked.
func (s *Service) ExplainValue(p *Principal, sc Scope, key string) (*Explanation, error) {
	ns, err := s.checkScope(p, sc, RoleViewer)
	if err != nil {
		return nil, err
	}
	doc := formats.IsDocument(ns.Format)
	if doc {
		key = formats.ContentKey
	}
	ex := &Explanation{Scope: sc, Key: key, Format: ns.Format, Layers: []ExplainLayer{}, Notes: []string{}, History: []KeyChange{}}

	type layer struct {
		sc  Scope
		rel *Release
	}
	var layers []layer
	if ns.LinkApp != "" {
		pub := Scope{ns.LinkApp, sc.Env, sc.Cluster, sc.NS}
		r, cl, err := s.layerHead(pub)
		if err != nil {
			return nil, err
		}
		pub.Cluster = cl
		layers = append(layers, layer{pub, r})
	}
	own, cl, err := s.layerHead(sc)
	if err != nil {
		return nil, err
	}
	osc := sc
	osc.Cluster = cl
	layers = append(layers, layer{osc, own})

	var from []layer
	for _, l := range layers {
		if l.rel == nil {
			continue
		}
		_, has := l.rel.Content[key]
		ex.Layers = append(ex.Layers, ExplainLayer{App: l.sc.App, Cluster: l.sc.Cluster, ReleaseID: l.rel.ID, Version: l.rel.Version, Has: has, Fallback: l.sc.Cluster != sc.Cluster})
		if has {
			from = append(from, l)
		}
	}

	switch {
	case len(from) == 0:
		if len(ex.Layers) == 0 {
			ex.Summary = "这个命名空间还没有发布过，客户端拿不到任何值"
		} else {
			ex.Summary = fmt.Sprintf("已发布的版本里没有 %s，客户端读不到这个 key", key)
		}
	default:
		top := from[len(from)-1]
		ex.Found = true
		ex.Value = top.rel.Content[key]
		ex.Secret = isSecretIn(top.rel, key)
		where := fmt.Sprintf("%s 的 v%d", top.sc.App, top.rel.Version)
		if top.sc.Cluster != sc.Cluster {
			where += "（" + sc.Cluster + " 集群没有发布，回退到 default 集群）"
		}
		switch {
		case ns.LinkApp == "":
			ex.Source = "namespace"
			ex.Summary = "值来自本命名空间 " + where
		case doc && len(from) == 2:
			ex.Source = "merged"
			ex.Summary = fmt.Sprintf("整篇内容由公共命名空间 %s v%d 和本应用的覆盖 v%d 合并而成", from[0].sc.App, from[0].rel.Version, top.rel.Version)
		case top.sc.App == ns.LinkApp:
			ex.Source = "public"
			ex.Summary = "值来自公共命名空间 " + where + "，本应用没有覆盖"
		default:
			ex.Source = "override"
			ex.Summary = "值来自本应用对公共命名空间的覆盖 " + where
			if len(from) == 2 && !doc {
				ex.Notes = append(ex.Notes, fmt.Sprintf("公共命名空间 %s 里也有这个 key，被本应用覆盖了", ns.LinkApp))
			}
		}
		if doc && ns.LinkApp != "" && len(from) == 2 {
			// the merged body is what clients see; compute it like a fetch
			m, err := formats.Merge(ns.Format, s.plainOrMask(from[0].rel, key), s.plainOrMask(top.rel, key))
			if err == nil {
				ex.Value = m
			}
		}
		h, err := s.keyHistory(top.sc, key, 5)
		if err != nil {
			return nil, err
		}
		ex.History = h
	}
	if ex.Secret {
		ex.Value = Mask
	}

	// what else can change the answer
	for _, l := range layers {
		if g, err := s.activeGray(s.DB, l.sc); err == nil && g != nil {
			if gr, err := s.releaseByID(s.DB, g.ReleaseID); err == nil {
				gv, gok := gr.Content[key]
				cv, cok := lookup(l.rel, key)
				if gv != cv || gok != cok {
					ex.Notes = append(ex.Notes, fmt.Sprintf("%s 有进行中的灰度 v%d（%s），命中灰度的实例会拿到不同的值", l.sc.App, gr.Version, grayRulesText(g.Rules)))
				}
			}
		}
		if tags, err := s.tagsQ(s.DB, l.sc); err == nil {
			for _, t := range tags {
				if l.rel == nil || t.ReleaseID != l.rel.ID {
					ex.Notes = append(ex.Notes, fmt.Sprintf("%s 的标签 %s 指向 v%d，配置了这个标签的实例读那个版本", l.sc.App, t.Name, t.Version))
				}
			}
		}
	}
	if items, err := s.draftItems(s.DB, sc); err == nil {
		var draft *Item
		for i := range items {
			if items[i].Key == key {
				draft = &items[i]
			}
		}
		pv, pok := lookup(own, key)
		switch {
		case draft == nil && pok && own != nil && osc.Cluster == sc.Cluster:
			ex.Notes = append(ex.Notes, "草稿里已删除这个 key，还没有发布")
		case draft != nil && !pok:
			ex.Notes = append(ex.Notes, "草稿里有这个 key，还没有发布")
		case draft != nil && pok:
			if dv, err := s.openStored(draft.Value, draft.Secret); err == nil {
				if ov, err := s.openRelease(own, key); err == nil && dv != ov {
					ex.Notes = append(ex.Notes, "草稿里改了这个值，还没有发布")
				}
			}
			_ = pv
		}
	}
	return ex, nil
}

// plainOrMask returns a release value, with secrets masked.
func (s *Service) plainOrMask(r *Release, key string) string {
	if isSecretIn(r, key) {
		return Mask
	}
	return r.Content[key]
}

// openRelease decrypts a release value when it is secret.
func (s *Service) openRelease(r *Release, key string) (string, error) {
	v := r.Content[key]
	if !isSecretIn(r, key) {
		return v, nil
	}
	return s.Cipher.Decrypt(v)
}

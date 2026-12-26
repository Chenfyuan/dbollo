package core

import (
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"hash/fnv"
	"sort"
	"strings"

	"github.com/Chenfyuan/dbollo/server/internal/formats"
	"github.com/Chenfyuan/dbollo/server/internal/push"
)

// ---------- public namespaces ----------
//
// A public namespace belongs to one app (its owner) and can be associated
// by any other app. The association is an ordinary namespace row in the
// associating app with link_app pointing at the owner; its drafts and
// releases are that app's override layer. Clients of the associating app
// receive the public layer with the override laid over it.

func (s *Service) checkPublicName(q queryer, app, name string) error {
	if name == "application" {
		return bad("application 是每个应用自带的命名空间，不能设为公共")
	}
	var owner string
	err := q.QueryRow(`SELECT app_id FROM namespaces WHERE public = 1 AND name = ? AND app_id <> ?`, name, app).Scan(&owner)
	if err == nil {
		return conflict("公共命名空间 %s 已经由应用 %s 创建，公共命名空间的名字全局唯一", name, owner)
	}
	if err != sql.ErrNoRows {
		return err
	}
	return nil
}

// linkedApps lists the apps that associated app's public namespace name.
func (s *Service) linkedApps(app, name string) ([]string, error) {
	rows, err := s.DB.Query(`SELECT app_id FROM namespaces WHERE link_app = ? AND name = ? ORDER BY app_id`, app, name)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var a string
		if err := rows.Scan(&a); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// PublicNamespace is a public namespace with who owns and who uses it.
type PublicNamespace struct {
	Namespace
	AppName string   `json:"appName"`
	Links   []string `json:"links"`
}

// PublicNamespaces lists every public namespace. Any signed-in user may
// browse them, since they exist to be shared.
func (s *Service) PublicNamespaces(p *Principal) ([]PublicNamespace, error) {
	if p == nil {
		return nil, ErrForbidden
	}
	rows, err := s.DB.Query(`SELECT n.app_id, n.name, n.format, n.description, n.schema, n.require_approval, n.created_at, n.public, n.link_app, a.name
		FROM namespaces n JOIN apps a ON a.id = n.app_id WHERE n.public = 1 ORDER BY n.name`)
	if err != nil {
		return nil, err
	}
	out := []PublicNamespace{}
	for rows.Next() {
		var x PublicNamespace
		if err := rows.Scan(&x.App, &x.Name, &x.Format, &x.Description, &x.Schema, &x.RequireApproval, &x.CreatedAt, &x.Public, &x.LinkApp, &x.AppName); err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, x)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		if out[i].Links, err = s.linkedApps(out[i].App, out[i].Name); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// LinkInput names the public namespace to associate.
type LinkInput struct {
	App         string `json:"app"`
	Namespace   string `json:"namespace"`
	Description string `json:"description"`
}

// LinkNamespace associates a public namespace with app. The new namespace
// starts with an empty override layer, so clients immediately receive the
// public content.
func (s *Service) LinkNamespace(p *Principal, app string, in LinkInput) (*Namespace, error) {
	if err := s.need(p, app, RoleOwner); err != nil {
		return nil, err
	}
	if in.App == app {
		return nil, bad("不能关联自己应用的公共命名空间")
	}
	pub, err := s.namespace(in.App, in.Namespace)
	if err == ErrNotFound || (err == nil && !pub.Public) {
		return nil, bad("应用 %s 没有名为 %s 的公共命名空间", in.App, in.Namespace)
	}
	if err != nil {
		return nil, err
	}
	n := Namespace{App: app, Name: pub.Name, Format: pub.Format, Description: in.Description, LinkApp: pub.App, CreatedAt: s.ts()}
	if n.Description == "" {
		n.Description = pub.Description
	}
	_, err = s.DB.Exec(`INSERT INTO namespaces(app_id, name, format, description, schema, require_approval, created_at, public, link_app) VALUES(?,?,?,?,'',0,?,0,?)`,
		n.App, n.Name, n.Format, n.Description, n.CreatedAt, n.LinkApp)
	if isUnique(err) {
		return nil, conflict("应用里已经有名为 %s 的命名空间", n.Name)
	}
	if err != nil {
		return nil, err
	}
	s.audit(p, "namespace.link", Scope{App: app, NS: n.Name}, map[string]any{"public": pub.App + "/" + pub.Name})
	s.invalidateApp(app)
	s.notifyNamespace(app, n.Name)
	return &n, nil
}

// notifyNamespace wakes every watcher of a namespace in every env/cluster
// of the app, e.g. after it was associated or removed.
func (s *Service) notifyNamespace(app, ns string) {
	rows, err := s.DB.Query(`SELECT env, name FROM clusters WHERE app_id = ?`, app)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var env, cl string
		if rows.Scan(&env, &cl) == nil {
			s.emit("link", Scope{app, env, cl, ns})
			s.Hub.Publish(push.Event{Key: push.Key(app, env, cl, ns), App: app, Env: env, Cluster: cl, Namespace: ns, Kind: "link"})
		}
	}
}

// layerHead returns the head a client of sc would get when not in gray,
// with the default-cluster fallback, and the cluster it came from.
func (s *Service) layerHead(sc Scope) (*Release, string, error) { return s.layerHeadQ(s.DB, sc) }

func (s *Service) layerHeadQ(q queryer, sc Scope) (*Release, string, error) {
	clusters := []string{sc.Cluster}
	if sc.Cluster != "default" {
		clusters = append(clusters, "default")
	}
	for _, cl := range clusters {
		x := sc
		x.Cluster = cl
		r, err := s.headRelease(q, x)
		if err != nil {
			return nil, "", err
		}
		if r != nil {
			return r, cl, nil
		}
	}
	return nil, sc.Cluster, nil
}

// validateDraft checks a draft against its own schema and, for an
// association, checks the merged result against the public schema.
func (s *Service) validateDraft(ns *Namespace, sc Scope, plain map[string]string) []formats.Issue {
	return s.validateDraftQ(s.DB, ns, sc, plain)
}

// validateDraftQ is validateDraft reading through q (a write transaction
// when it guards a release).
func (s *Service) validateDraftQ(q queryer, ns *Namespace, sc Scope, plain map[string]string) []formats.Issue {
	if ns.Format == formats.Prompt && ns.LinkApp != "" {
		// An override may use the variables declared here or in the
		// public namespace; the templates themselves are checked below
		// after merging, so only syntax and declarations matter here.
		pub, err := s.namespaceQ(q, ns.LinkApp, ns.Name)
		if err != nil {
			return []formats.Issue{{Message: "读取公共命名空间失败: " + err.Error()}}
		}
		return formats.ValidatePrompt(plain, ns.Schema, pub.Schema)
	}
	issues := formats.Validate(ns.Format, plain, ns.Schema)
	if len(issues) > 0 || ns.LinkApp == "" {
		return issues
	}
	pub, err := s.namespaceQ(q, ns.LinkApp, ns.Name)
	if err != nil || pub.Schema == "" {
		return issues
	}
	base := map[string]string{}
	if head, _, err := s.layerHeadQ(q, Scope{ns.LinkApp, sc.Env, sc.Cluster, sc.NS}); err == nil && head != nil {
		if pm, err := s.plainMap(head.Content, head.Secrets); err == nil {
			base = pm
		}
	}
	merged, err := formats.MergeItems(ns.Format, base, plain)
	if err != nil {
		return []formats.Issue{{Message: "和公共配置合并失败: " + err.Error()}}
	}
	for _, i := range formats.Validate(ns.Format, merged, pub.Schema) {
		i.Message = "合并公共配置后：" + i.Message
		issues = append(issues, i)
	}
	return issues
}

// LinkLayer describes the public layer under an association, as shown in
// the console.
type LinkLayer struct {
	App        string   `json:"app"`
	Cluster    string   `json:"cluster"`
	Head       *Release `json:"head"`
	Items      []Item   `json:"items"`
	Overridden []string `json:"overridden"`
	Schema     string   `json:"schema"`
}

func (s *Service) linkLayer(ns *Namespace, sc Scope, draft []Item) (*LinkLayer, error) {
	pub, err := s.namespace(ns.LinkApp, ns.Name)
	if err != nil {
		return nil, err
	}
	head, cl, err := s.layerHead(Scope{ns.LinkApp, sc.Env, sc.Cluster, sc.NS})
	if err != nil {
		return nil, err
	}
	l := &LinkLayer{App: ns.LinkApp, Cluster: cl, Items: []Item{}, Overridden: []string{}, Schema: pub.Schema}
	if head == nil {
		return l, nil
	}
	sec := toSet(head.Secrets)
	plain, err := s.plainMap(head.Content, head.Secrets)
	if err != nil {
		return nil, err
	}
	own := map[string]bool{}
	for _, it := range draft {
		own[it.Key] = true
	}
	for k, v := range plain {
		it := Item{Key: k, Value: v, Secret: sec[k], UpdatedBy: head.CreatedBy, UpdatedAt: head.CreatedAt}
		if it.Secret {
			it.Value = Mask
		}
		l.Items = append(l.Items, it)
		if own[k] {
			l.Overridden = append(l.Overridden, k)
		}
	}
	sort.Slice(l.Items, func(i, j int) bool { return l.Items[i].Key < l.Items[j].Key })
	sort.Strings(l.Overridden)
	h := *head
	h.Content = nil
	l.Head = &h
	return l, nil
}

// ---------- client-side resolution of layers ----------

// Layer is one layer a client received, reported for troubleshooting.
type Layer struct {
	App       string `json:"app"`
	Cluster   string `json:"cluster"`
	ReleaseID int64  `json:"releaseId"`
	Version   int64  `json:"version"`
	Gray      bool   `json:"gray"`
	Tag       string `json:"tag,omitempty"`
}

type resolved struct {
	ID, Version int64
	Gray        bool
	Tag         string // set when the client's tag picked the release
	Served      string
	Format      string
	Link        string
	pub, own    *Release
	Layers      []Layer
	// home is the cached state of the scope that was asked for; encoded
	// fetch responses for it are kept there
	home *nsCache
}

// compositeID identifies a pair of layer releases. It sets bit 52 so it
// never collides with a real release id and stays below 2^53, which keeps
// it exact in JavaScript clients.
func compositeID(pub, own int64) int64 {
	h := fnv.New64a()
	var b [16]byte
	binary.BigEndian.PutUint64(b[:8], uint64(pub))
	binary.BigEndian.PutUint64(b[8:], uint64(own))
	h.Write(b[:])
	return 1<<52 | int64(h.Sum64()&(1<<52-1))
}

// resolve finds what a client of sc should see. For an association the
// public layer (with its own gray rules and cluster fallback) is resolved
// first and the app's override layer is laid over it.
func (s *Service) resolve(sc Scope, ci ClientInfo) (*resolved, error) {
	own, og, otag, served, format, err := s.effective(sc, ci)
	if err != nil {
		return nil, err
	}
	c, err := s.loadCache(sc)
	if err != nil {
		return nil, err
	}
	out := &resolved{own: own, Served: served, Format: format, Link: c.link, Tag: otag, home: c}
	if own != nil {
		out.Layers = append(out.Layers, Layer{App: sc.App, Cluster: served, ReleaseID: own.ID, Version: own.Version, Gray: og, Tag: otag})
	}
	if c.link == "" {
		if own != nil {
			out.ID, out.Version, out.Gray = own.ID, own.Version, og
		}
		return out, nil
	}
	pub, pg, ptag, pserved, _, err := s.effective(Scope{c.link, sc.Env, sc.Cluster, sc.NS}, ci)
	if err != nil && err != ErrNotFound {
		return nil, err
	}
	out.pub = pub
	if pub == nil && own == nil {
		return out, nil
	}
	var pid, oid int64
	if pub != nil {
		pid = pub.ID
		out.Version += pub.Version
		out.Layers = append([]Layer{{App: c.link, Cluster: pserved, ReleaseID: pub.ID, Version: pub.Version, Gray: pg, Tag: ptag}}, out.Layers...)
		if out.Tag == "" {
			out.Tag = ptag
		}
		if own == nil {
			out.Served = pserved
		}
	}
	if own != nil {
		oid = own.ID
		out.Version += own.Version
	}
	out.ID = compositeID(pid, oid)
	out.Gray = og || pg
	return out, nil
}

// content returns the merged configuration, decrypting secrets for an
// authorized client and listing redacted keys otherwise.
func (s *Service) content(r *resolved, authorized bool) (map[string]string, []string, string, error) {
	layers := []*Release{}
	for _, l := range []*Release{r.pub, r.own} {
		if l != nil {
			layers = append(layers, l)
		}
	}
	out := map[string]string{}
	var redacted []string
	if formats.IsDocument(r.Format) && len(layers) == 2 {
		var texts [2]string
		secret := false
		for i, l := range layers {
			v := l.Content[formats.ContentKey]
			if toSet(l.Secrets)[formats.ContentKey] {
				secret = true
				if authorized {
					pv, err := s.Cipher.Decrypt(v)
					if err != nil {
						return nil, nil, "", err
					}
					v = pv
				}
			}
			texts[i] = v
		}
		if secret && !authorized {
			redacted = []string{formats.ContentKey}
		} else {
			m, err := formats.Merge(r.Format, texts[0], texts[1])
			if err != nil {
				m = texts[1]
			}
			out[formats.ContentKey] = m
		}
	} else {
		stored := map[string]string{}
		sec := map[string]bool{}
		for _, l := range layers {
			ls := toSet(l.Secrets)
			for k, v := range l.Content {
				stored[k] = v
				sec[k] = ls[k]
			}
		}
		for k, v := range stored {
			if sec[k] {
				if !authorized {
					redacted = append(redacted, k)
					continue
				}
				pv, err := s.Cipher.Decrypt(v)
				if err != nil {
					return nil, nil, "", err
				}
				v = pv
			}
			out[k] = v
		}
	}
	sort.Strings(redacted)
	checksum := ""
	switch len(layers) {
	case 1:
		if r.Link == "" {
			checksum = layers[0].Checksum
			break
		}
		fallthrough
	default:
		h := sha256.New()
		for _, l := range []*Release{r.pub, r.own} {
			if l != nil {
				h.Write([]byte(l.Checksum))
			}
			h.Write([]byte{0})
		}
		checksum = hex.EncodeToString(h.Sum(nil))[:16]
	}
	return out, redacted, checksum, nil
}

// linkKeys are the extra hub keys for associations among nss.
func (s *Service) linkKeys(app, env, cluster string, nss []string) []string {
	var keys []string
	for _, ns := range nss {
		c, err := s.loadCache(Scope{app, env, cluster, ns})
		if err != nil || c.link == "" {
			continue
		}
		keys = append(keys, push.Key(c.link, env, cluster, ns))
		if cluster != "default" {
			keys = append(keys, push.Key(c.link, env, "default", ns))
		}
	}
	return keys
}

func joinApps(l []string) string { return strings.Join(l, "、") }

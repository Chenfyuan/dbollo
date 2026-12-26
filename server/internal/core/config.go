package core

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strings"
	"time"

	"github.com/Chenfyuan/dbollo/server/internal/formats"
	"github.com/Chenfyuan/dbollo/server/internal/push"
)

// Scope addresses one namespace instance: app / env / cluster / namespace.
type Scope struct {
	App     string `json:"app"`
	Env     string `json:"env"`
	Cluster string `json:"cluster"`
	NS      string `json:"namespace"`
}

func (sc Scope) key() string { return push.Key(sc.App, sc.Env, sc.Cluster, sc.NS) }

// Mask replaces secret values in API output.
const Mask = "••••••"

// Item is one draft key.
type Item struct {
	Key       string `json:"key"`
	Value     string `json:"value"`
	Comment   string `json:"comment"`
	Secret    bool   `json:"secret"`
	UpdatedBy string `json:"updatedBy"`
	UpdatedAt string `json:"updatedAt"`
	// Expiry is set on secret items that have an expiry or rotation record.
	Expiry *SecretExpiry `json:"expiry,omitempty"`
}

// Release is an immutable published snapshot.
type Release struct {
	ID        int64             `json:"id"`
	Scope     Scope             `json:"scope"`
	Version   int64             `json:"version"`
	Title     string            `json:"title"`
	Comment   string            `json:"comment"`
	Kind      string            `json:"kind"` // publish | gray | rollback | promote
	Checksum  string            `json:"checksum"`
	SourceID  *int64            `json:"sourceId,omitempty"`
	CreatedBy string            `json:"createdBy"`
	CreatedAt string            `json:"createdAt"`
	Keys      int               `json:"keys"`
	Content   map[string]string `json:"content,omitempty"` // stored values (secrets encrypted)
	Secrets   []string          `json:"secrets,omitempty"`
	Head      bool              `json:"head,omitempty"`
}

func (s *Service) checkScope(p *Principal, sc Scope, role string) (*Namespace, error) {
	if err := s.needIn(p, sc.App, sc.Env, role); err != nil {
		return nil, err
	}
	if err := s.needEnv(p, sc.Env); err != nil {
		return nil, err
	}
	var n int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM clusters WHERE app_id = ? AND env = ? AND name = ?`, sc.App, sc.Env, sc.Cluster).Scan(&n); err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, ErrNotFound
	}
	return s.namespace(sc.App, sc.NS)
}

// ---------- drafts ----------

func (s *Service) draftItems(q queryer, sc Scope) ([]Item, error) {
	rows, err := q.Query(`SELECT key, value, comment, secret, updated_by, updated_at FROM items WHERE app_id = ? AND env = ? AND cluster = ? AND ns = ? ORDER BY key`, sc.App, sc.Env, sc.Cluster, sc.NS)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Item{}
	for rows.Next() {
		var it Item
		if err := rows.Scan(&it.Key, &it.Value, &it.Comment, &it.Secret, &it.UpdatedBy, &it.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

type queryer interface {
	Query(string, ...any) (*sql.Rows, error)
	QueryRow(string, ...any) *sql.Row
}

// plainMap turns stored values into key -> plain text. Only the keys in
// secrets are decrypted: any other value is the user's own text, even when
// it looks like ciphertext ("enc:v2:..." pasted from a database dump), and
// is returned as typed.
func (s *Service) plainMap(content map[string]string, secrets []string) (map[string]string, error) {
	out := make(map[string]string, len(content))
	for k, v := range content {
		out[k] = v
	}
	for _, k := range secrets {
		v, ok := content[k]
		if !ok {
			continue
		}
		pv, err := s.Cipher.Decrypt(v)
		if err != nil {
			return nil, err
		}
		out[k] = pv
	}
	return out, nil
}

// openStored returns the plain text of one stored value: decrypted when the
// item is secret, as is otherwise (see plainMap).
func (s *Service) openStored(v string, secret bool) (string, error) {
	if !secret {
		return v, nil
	}
	return s.Cipher.Decrypt(v)
}

func itemsToStored(items []Item) (map[string]string, []string) {
	m := make(map[string]string, len(items))
	var secrets []string
	for _, it := range items {
		m[it.Key] = it.Value
		if it.Secret {
			secrets = append(secrets, it.Key)
		}
	}
	sort.Strings(secrets)
	return m, secrets
}

func hashPlain(m map[string]string, secrets []string) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	h := sha256.New()
	for _, k := range keys {
		h.Write([]byte(k))
		h.Write([]byte{0})
		h.Write([]byte(m[k]))
		h.Write([]byte{0})
	}
	for _, k := range secrets {
		h.Write([]byte("secret:" + k))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// ItemInput is the body for setting one draft item.
type ItemInput struct {
	Key     string  `json:"key"`
	Value   *string `json:"value"` // nil keeps the stored value (useful for secrets)
	Comment string  `json:"comment"`
	Secret  bool    `json:"secret"`
}

// SetItem creates or updates a draft item.
func (s *Service) SetItem(p *Principal, sc Scope, in ItemInput) error {
	ns, err := s.checkScope(p, sc, RoleEditor)
	if err != nil {
		return err
	}
	if formats.IsDocument(ns.Format) {
		in.Key = formats.ContentKey
		in.Secret = false
	} else if !formats.ValidKey(in.Key) {
		return bad("key 只能包含字母、数字和 _ . - : [ ] / @，长度 1-256")
	}
	var old Item
	exists := true
	err = s.DB.QueryRow(`SELECT value, secret FROM items WHERE app_id = ? AND env = ? AND cluster = ? AND ns = ? AND key = ?`, sc.App, sc.Env, sc.Cluster, sc.NS, in.Key).Scan(&old.Value, &old.Secret)
	if err == sql.ErrNoRows {
		exists = false
	} else if err != nil {
		return err
	}
	if p.Agent && exists && old.Secret && !in.Secret && in.Value == nil {
		return &ForbiddenError{Msg: "Agent 令牌不能取消敏感标记而保留原值（这样会读到明文）；要取消请同时填新的值"}
	}
	var plain string
	switch {
	case in.Value != nil:
		plain = *in.Value
	case exists:
		if plain, err = s.openStored(old.Value, old.Secret); err != nil {
			return err
		}
	default:
		return bad("新配置项必须填写 value")
	}
	stored := plain
	if in.Secret {
		if stored, err = s.Cipher.Encrypt(plain); err != nil {
			return err
		}
	}
	rotated := false
	if in.Secret && in.Value != nil {
		if !exists || !old.Secret {
			rotated = true
		} else if pv, err := s.openStored(old.Value, old.Secret); err != nil || pv != plain {
			rotated = true
		}
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`INSERT INTO items(app_id, env, cluster, ns, key, value, comment, secret, updated_by, updated_at) VALUES(?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(app_id, env, cluster, ns, key) DO UPDATE SET value = excluded.value, comment = excluded.comment, secret = excluded.secret, updated_by = excluded.updated_by, updated_at = excluded.updated_at`,
		sc.App, sc.Env, sc.Cluster, sc.NS, in.Key, stored, in.Comment, in.Secret, p.Name(), s.ts()); err != nil {
		return err
	}
	switch {
	case !in.Secret && old.Secret:
		err = s.dropExpiry(tx, sc, in.Key)
	case rotated:
		err = s.noteRotation(tx, sc, in.Key, p.Name())
	}
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	detail := map[string]any{"key": in.Key, "secret": in.Secret, "created": !exists}
	if !in.Secret && !old.Secret && !formats.IsDocument(ns.Format) {
		detail["old"] = old.Value
		detail["new"] = plain
	}
	s.audit(p, "item.set", sc, detail)
	return nil
}

// DeleteItem removes a draft item.
func (s *Service) DeleteItem(p *Principal, sc Scope, key string) error {
	if _, err := s.checkScope(p, sc, RoleEditor); err != nil {
		return err
	}
	res, err := s.DB.Exec(`DELETE FROM items WHERE app_id = ? AND env = ? AND cluster = ? AND ns = ? AND key = ?`, sc.App, sc.Env, sc.Cluster, sc.NS, key)
	if err != nil {
		return err
	}
	if c, _ := res.RowsAffected(); c == 0 {
		return ErrNotFound
	}
	_ = s.dropExpiry(s.DB, sc, key)
	s.audit(p, "item.delete", sc, map[string]string{"key": key})
	return nil
}

// ReplaceText replaces the whole draft from text: a properties block for
// properties namespaces (keeping secret flags and comments of kept keys)
// or the document body for other formats.
func (s *Service) ReplaceText(p *Principal, sc Scope, text string) error {
	ns, err := s.checkScope(p, sc, RoleEditor)
	if err != nil {
		return err
	}
	if formats.IsDocument(ns.Format) {
		return s.SetItem(p, sc, ItemInput{Key: formats.ContentKey, Value: &text})
	}
	parsed, issues := formats.ParseProperties(text)
	if len(issues) > 0 {
		return &BadRequest{Msg: "文本格式有误", Issues: issues}
	}
	for k := range parsed {
		if !formats.ValidKey(k) {
			return &BadRequest{Msg: "key 不合法", Issues: []formats.Issue{{Path: k, Message: "key 只能包含字母、数字和 _ . - : [ ] / @"}}}
		}
	}
	cur, err := s.draftItems(s.DB, sc)
	if err != nil {
		return err
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := s.ts()
	existing := map[string]Item{}
	for _, it := range cur {
		existing[it.Key] = it
	}
	added, changed, removed := 0, 0, 0
	for k, v := range parsed {
		old, ok := existing[k]
		if ok {
			pv, err := s.openStored(old.Value, old.Secret)
			if err != nil {
				return err
			}
			if old.Secret && v == Mask {
				continue // masked secret left untouched in text mode
			}
			if pv == v {
				continue
			}
			stored := v
			if old.Secret {
				if stored, err = s.Cipher.Encrypt(v); err != nil {
					return err
				}
			}
			if _, err := tx.Exec(`UPDATE items SET value = ?, updated_by = ?, updated_at = ? WHERE app_id = ? AND env = ? AND cluster = ? AND ns = ? AND key = ?`, stored, p.Name(), now, sc.App, sc.Env, sc.Cluster, sc.NS, k); err != nil {
				return err
			}
			if old.Secret {
				if err := s.noteRotation(tx, sc, k, p.Name()); err != nil {
					return err
				}
			}
			changed++
			continue
		}
		if _, err := tx.Exec(`INSERT INTO items(app_id, env, cluster, ns, key, value, comment, secret, updated_by, updated_at) VALUES(?,?,?,?,?,?,'',0,?,?)`, sc.App, sc.Env, sc.Cluster, sc.NS, k, v, p.Name(), now); err != nil {
			return err
		}
		added++
	}
	for k := range existing {
		if _, ok := parsed[k]; !ok {
			if _, err := tx.Exec(`DELETE FROM items WHERE app_id = ? AND env = ? AND cluster = ? AND ns = ? AND key = ?`, sc.App, sc.Env, sc.Cluster, sc.NS, k); err != nil {
				return err
			}
			if err := s.dropExpiry(tx, sc, k); err != nil {
				return err
			}
			removed++
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.audit(p, "item.text", sc, map[string]int{"added": added, "changed": changed, "removed": removed})
	return nil
}

// ReplaceItemsInput is the body for replacing a whole draft at once.
type ReplaceItemsInput struct {
	Items []ItemInput `json:"items"`
	// DryRun only reports what would change.
	DryRun bool `json:"dryRun"`
}

// ReplaceItemsResult lists the keys a bulk replace added, changed (value
// or secret flag) and removed; Comments counts keys whose only change was
// the comment, which never needs a release.
type ReplaceItemsResult struct {
	Added     []string `json:"added"`
	Changed   []string `json:"changed"`
	Removed   []string `json:"removed"`
	Comments  int      `json:"comments"`
	Unchanged int      `json:"unchanged"`
}

// Empty reports whether the replace changes nothing that matters to clients.
func (r *ReplaceItemsResult) Empty() bool {
	return len(r.Added) == 0 && len(r.Changed) == 0 && len(r.Removed) == 0
}

// ReplaceItems makes the draft exactly the given items in one transaction:
// keys not listed are removed, comments and secret flags are set as given.
// Document formats take a single item (the body); its key is ignored. Used
// by importers and scripts that mirror configuration from elsewhere.
func (s *Service) ReplaceItems(p *Principal, sc Scope, in ReplaceItemsInput) (*ReplaceItemsResult, error) {
	ns, err := s.checkScope(p, sc, RoleEditor)
	if err != nil {
		return nil, err
	}
	want := map[string]ItemInput{}
	if formats.IsDocument(ns.Format) {
		if len(in.Items) > 1 {
			return nil, bad("%s 格式的命名空间只能有一项（整篇内容）", ns.Format)
		}
		for _, it := range in.Items {
			it.Key, it.Secret = formats.ContentKey, false
			want[it.Key] = it
		}
	} else {
		var issues []formats.Issue
		for _, it := range in.Items {
			if !formats.ValidKey(it.Key) {
				issues = append(issues, formats.Issue{Path: it.Key, Message: "key 只能包含字母、数字和 _ . - : [ ] / @，长度 1-256"})
				continue
			}
			if _, dup := want[it.Key]; dup {
				issues = append(issues, formats.Issue{Path: it.Key, Message: "key 重复"})
				continue
			}
			want[it.Key] = it
		}
		if len(issues) > 0 {
			return nil, &BadRequest{Msg: "配置项有误", Issues: issues}
		}
	}
	for k, it := range want {
		if it.Value == nil {
			return nil, &BadRequest{Msg: "配置项有误", Issues: []formats.Issue{{Path: k, Message: "缺少 value"}}}
		}
	}
	cur, err := s.draftItems(s.DB, sc)
	if err != nil {
		return nil, err
	}
	res := &ReplaceItemsResult{Added: []string{}, Changed: []string{}, Removed: []string{}}
	type write struct {
		key, stored, comment       string
		secret, exists, wasSecret bool
		valueChanged              bool
	}
	var writes []write
	have := map[string]bool{}
	for _, old := range cur {
		have[old.Key] = true
		it, ok := want[old.Key]
		if !ok {
			res.Removed = append(res.Removed, old.Key)
			continue
		}
		pv, err := s.openStored(old.Value, old.Secret)
		if err != nil {
			return nil, err
		}
		switch {
		case pv != *it.Value || old.Secret != it.Secret:
			res.Changed = append(res.Changed, old.Key)
		case old.Comment != it.Comment:
			res.Comments++
		default:
			res.Unchanged++
			continue
		}
		writes = append(writes, write{key: old.Key, stored: *it.Value, comment: it.Comment, secret: it.Secret, exists: true, wasSecret: old.Secret, valueChanged: pv != *it.Value || !old.Secret})
	}
	for k, it := range want {
		if !have[k] {
			res.Added = append(res.Added, k)
			writes = append(writes, write{key: k, stored: *it.Value, comment: it.Comment, secret: it.Secret, valueChanged: true})
		}
	}
	sort.Strings(res.Added)
	if in.DryRun || (res.Empty() && res.Comments == 0) {
		return res, nil
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	now := s.ts()
	for _, k := range res.Removed {
		if _, err := tx.Exec(`DELETE FROM items WHERE app_id = ? AND env = ? AND cluster = ? AND ns = ? AND key = ?`, sc.App, sc.Env, sc.Cluster, sc.NS, k); err != nil {
			return nil, err
		}
		if err := s.dropExpiry(tx, sc, k); err != nil {
			return nil, err
		}
	}
	for _, w := range writes {
		stored := w.stored
		if w.secret {
			if stored, err = s.Cipher.Encrypt(w.stored); err != nil {
				return nil, err
			}
		}
		if w.exists {
			_, err = tx.Exec(`UPDATE items SET value = ?, comment = ?, secret = ?, updated_by = ?, updated_at = ? WHERE app_id = ? AND env = ? AND cluster = ? AND ns = ? AND key = ?`,
				stored, w.comment, w.secret, p.Name(), now, sc.App, sc.Env, sc.Cluster, sc.NS, w.key)
		} else {
			_, err = tx.Exec(`INSERT INTO items(app_id, env, cluster, ns, key, value, comment, secret, updated_by, updated_at) VALUES(?,?,?,?,?,?,?,?,?,?)`,
				sc.App, sc.Env, sc.Cluster, sc.NS, w.key, stored, w.comment, w.secret, p.Name(), now)
		}
		if err != nil {
			return nil, err
		}
		switch {
		case w.wasSecret && !w.secret:
			err = s.dropExpiry(tx, sc, w.key)
		case w.secret && w.valueChanged:
			err = s.noteRotation(tx, sc, w.key, p.Name())
		}
		if err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.audit(p, "item.replace", sc, map[string]int{"added": len(res.Added), "changed": len(res.Changed), "removed": len(res.Removed), "comments": res.Comments})
	return res, nil
}

// RevealItem returns the plain value of a secret item (editors only, audited).
func (s *Service) RevealItem(p *Principal, sc Scope, key string) (string, error) {
	if p.Agent {
		return "", &ForbiddenError{Msg: "Agent 令牌看不到敏感值的明文"}
	}
	if _, err := s.checkScope(p, sc, RoleEditor); err != nil {
		return "", err
	}
	var v string
	var secret bool
	err := s.DB.QueryRow(`SELECT value, secret FROM items WHERE app_id = ? AND env = ? AND cluster = ? AND ns = ? AND key = ?`, sc.App, sc.Env, sc.Cluster, sc.NS, key).Scan(&v, &secret)
	if err == sql.ErrNoRows {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	s.audit(p, "item.reveal", sc, map[string]string{"key": key})
	return s.openStored(v, secret)
}

// DiscardDraft resets the draft to the current release.
func (s *Service) DiscardDraft(p *Principal, sc Scope) error {
	if _, err := s.checkScope(p, sc, RoleEditor); err != nil {
		return err
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// read the head under the writer lock: resetting the draft to a head
	// that was just replaced would make the next publish undo that release
	head, err := s.headRelease(tx, sc)
	if err != nil {
		return err
	}
	if err := s.writeDraft(tx, sc, head, p.Name()); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.audit(p, "draft.discard", sc, nil)
	return nil
}

// writeDraft overwrites the draft with a release's content.
func (s *Service) writeDraft(tx *Tx, sc Scope, r *Release, actor string) error {
	if _, err := tx.Exec(`DELETE FROM items WHERE app_id = ? AND env = ? AND cluster = ? AND ns = ?`, sc.App, sc.Env, sc.Cluster, sc.NS); err != nil {
		return err
	}
	if r == nil {
		return nil
	}
	secret := map[string]bool{}
	for _, k := range r.Secrets {
		secret[k] = true
	}
	now := s.ts()
	for k, v := range r.Content {
		if _, err := tx.Exec(`INSERT INTO items(app_id, env, cluster, ns, key, value, comment, secret, updated_by, updated_at) VALUES(?,?,?,?,?,?,'',?,?,?)`,
			sc.App, sc.Env, sc.Cluster, sc.NS, k, v, secret[k], actor, now); err != nil {
			return err
		}
	}
	return nil
}

// ---------- state ----------

// State is everything the console needs to render one namespace.
type State struct {
	Namespace      Namespace         `json:"namespace"`
	Scope          Scope             `json:"scope"`
	Role           string            `json:"role"`
	Items          []Item            `json:"items"`
	Head           *Release          `json:"head"`
	Changes        []formats.Change  `json:"changes"`
	Issues         []formats.Issue   `json:"issues"`
	Gray           *Gray             `json:"gray"`
	PendingRequest *ChangeRequest    `json:"pendingRequest"`
	Instances      int               `json:"instances"`
	Fallback       bool              `json:"fallback"` // cluster has no release, clients read "default"
	Releases       int               `json:"releases"`
	EnvProtected   bool              `json:"envProtected"`
	Link           *LinkLayer        `json:"link,omitempty"`      // associations: the public layer underneath
	Consumers      []string          `json:"consumers,omitempty"` // public namespaces: apps that associated it
	Schedule       *Schedule         `json:"schedule"`            // pending scheduled release
	Gate           *Gate             `json:"gate"`                // whether a release may go out now
	Rollout        *Rollout          `json:"rollout,omitempty"`   // metric gate watch / automatic rollout of the gray
	Tags           []Tag             `json:"tags"`                // release tags of this scope
	Extra          map[string]string `json:"-"`
}

// NamespaceState loads drafts, current release, pending changes and gray.
func (s *Service) NamespaceState(p *Principal, sc Scope) (*State, error) {
	ns, err := s.checkScope(p, sc, RoleViewer)
	if err != nil {
		return nil, err
	}
	items, err := s.draftItems(s.DB, sc)
	if err != nil {
		return nil, err
	}
	head, err := s.headRelease(s.DB, sc)
	if err != nil {
		return nil, err
	}
	st := &State{Namespace: *ns, Scope: sc, Role: s.RoleIn(p, sc.App, sc.Env), Head: head}
	draftStored, draftSecrets := itemsToStored(items)
	draftPlain, err := s.plainMap(draftStored, draftSecrets)
	if err != nil {
		return nil, err
	}
	var headPlain map[string]string
	headSecrets := map[string]bool{}
	if head != nil {
		if headPlain, err = s.plainMap(head.Content, head.Secrets); err != nil {
			return nil, err
		}
		for _, k := range head.Secrets {
			headSecrets[k] = true
		}
	}
	isSecret := map[string]bool{}
	for _, k := range draftSecrets {
		isSecret[k] = true
	}
	st.Changes = formats.Diff(headPlain, draftPlain)
	// a key whose secret flag flipped is a change too
	if head != nil {
		seen := map[string]bool{}
		for _, c := range st.Changes {
			seen[c.Key] = true
		}
		for k := range draftPlain {
			if _, ok := headPlain[k]; ok && !seen[k] && isSecret[k] != headSecrets[k] {
				st.Changes = append(st.Changes, formats.Change{Key: k, Type: "modified", Old: headPlain[k], New: draftPlain[k]})
			}
		}
		sort.Slice(st.Changes, func(i, j int) bool { return st.Changes[i].Key < st.Changes[j].Key })
	}
	for i := range st.Changes {
		if isSecret[st.Changes[i].Key] || headSecrets[st.Changes[i].Key] {
			st.Changes[i].Secret = true
			if st.Changes[i].Old != "" {
				st.Changes[i].Old = Mask
			}
			if st.Changes[i].New != "" {
				st.Changes[i].New = Mask
			}
		}
	}
	st.Issues = s.validateDraft(ns, sc, draftPlain)
	if ns.LinkApp != "" {
		if st.Link, err = s.linkLayer(ns, sc, items); err != nil {
			return nil, err
		}
	}
	if ns.Public {
		st.Consumers, _ = s.linkedApps(sc.App, sc.NS)
	}
	if st.Issues == nil {
		st.Issues = []formats.Issue{}
	}
	for i := range items {
		if items[i].Secret {
			items[i].Value = Mask
		}
	}
	st.Items = items
	if st.Head != nil {
		st.Head.Content = nil
	}
	st.Gray, _ = s.activeGray(s.DB, sc)
	st.Rollout, _ = s.rolloutForGray(s.DB, st.Gray)
	st.PendingRequest, _ = s.openRequest(sc)
	st.Schedule, _ = s.pendingSchedule(sc)
	if st.Tags, err = s.tagsQ(s.DB, sc); err != nil {
		return nil, err
	}
	if ex, err := s.expiriesFor(s.DB, sc); err == nil && len(ex) > 0 {
		for i := range st.Items {
			if st.Items[i].Secret {
				st.Items[i].Expiry = ex[st.Items[i].Key]
			}
		}
	}
	if st.Gate, err = s.gateAt(p, sc, s.now()); err != nil {
		return nil, err
	}
	st.Instances = len(s.listInstances(sc))
	st.Fallback = head == nil && sc.Cluster != "default"
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM releases WHERE app_id = ? AND env = ? AND cluster = ? AND ns = ?`, sc.App, sc.Env, sc.Cluster, sc.NS).Scan(&st.Releases)
	_ = s.DB.QueryRow(`SELECT protected FROM envs WHERE name = ?`, sc.Env).Scan(&st.EnvProtected)
	return st, nil
}

// ---------- releases ----------

const releaseCols = `id, app_id, env, cluster, ns, version, title, comment, kind, checksum, source_id, created_by, created_at, content, secrets`

func scanRelease(row interface{ Scan(...any) error }) (*Release, error) {
	var r Release
	var content, secrets string
	if err := row.Scan(&r.ID, &r.Scope.App, &r.Scope.Env, &r.Scope.Cluster, &r.Scope.NS, &r.Version, &r.Title, &r.Comment, &r.Kind, &r.Checksum, &r.SourceID, &r.CreatedBy, &r.CreatedAt, &content, &secrets); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(content), &r.Content); err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(secrets), &r.Secrets)
	r.Keys = len(r.Content)
	return &r, nil
}

func (s *Service) releaseByID(q queryer, id int64) (*Release, error) {
	r, err := scanRelease(q.QueryRow(`SELECT `+releaseCols+` FROM releases WHERE id = ?`, id))
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	return r, err
}

func (s *Service) headRelease(q queryer, sc Scope) (*Release, error) {
	r, err := scanRelease(q.QueryRow(`SELECT `+releaseCols+` FROM releases WHERE id = (SELECT release_id FROM heads WHERE app_id = ? AND env = ? AND cluster = ? AND ns = ?)`, sc.App, sc.Env, sc.Cluster, sc.NS))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if r != nil {
		r.Head = true
	}
	return r, err
}

// Releases lists release history, newest first.
func (s *Service) Releases(p *Principal, sc Scope, limit int) ([]Release, error) {
	if _, err := s.checkScope(p, sc, RoleViewer); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	var headID int64
	_ = s.DB.QueryRow(`SELECT release_id FROM heads WHERE app_id = ? AND env = ? AND cluster = ? AND ns = ?`, sc.App, sc.Env, sc.Cluster, sc.NS).Scan(&headID)
	rows, err := s.DB.Query(`SELECT `+releaseCols+` FROM releases WHERE app_id = ? AND env = ? AND cluster = ? AND ns = ? ORDER BY version DESC LIMIT ?`, sc.App, sc.Env, sc.Cluster, sc.NS, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Release{}
	for rows.Next() {
		r, err := scanRelease(rows)
		if err != nil {
			return nil, err
		}
		r.Head = r.ID == headID
		r.Content = nil
		out = append(out, *r)
	}
	return out, rows.Err()
}

// ReleaseView is a release with masked content for the console.
type ReleaseView struct {
	Release
	Text string `json:"text"`
}

// GetRelease returns one release with secret values masked.
func (s *Service) GetRelease(p *Principal, sc Scope, id int64) (*ReleaseView, error) {
	ns, err := s.checkScope(p, sc, RoleViewer)
	if err != nil {
		return nil, err
	}
	r, err := s.releaseByID(s.DB, id)
	if err != nil {
		return nil, err
	}
	if r.Scope != sc {
		return nil, ErrNotFound
	}
	masked := maskContent(r.Content, r.Secrets)
	r.Content = masked
	return &ReleaseView{Release: *r, Text: formats.Render(ns.Format, masked)}, nil
}

func maskContent(c map[string]string, secrets []string) map[string]string {
	out := make(map[string]string, len(c))
	for k, v := range c {
		out[k] = v
	}
	for _, k := range secrets {
		if _, ok := out[k]; ok {
			out[k] = Mask
		}
	}
	return out
}

// DiffReleases compares two releases (from may be 0 for "empty", to may be
// -1 for the current draft). Secret values are masked; a changed secret
// still shows as modified.
func (s *Service) DiffReleases(p *Principal, sc Scope, from, to int64) ([]formats.Change, error) {
	if _, err := s.checkScope(p, sc, RoleViewer); err != nil {
		return nil, err
	}
	load := func(id int64) (map[string]string, map[string]bool, error) {
		if id == 0 {
			return map[string]string{}, map[string]bool{}, nil
		}
		if id == -1 {
			items, err := s.draftItems(s.DB, sc)
			if err != nil {
				return nil, nil, err
			}
			st, sec := itemsToStored(items)
			pm, err := s.plainMap(st, sec)
			return pm, toSet(sec), err
		}
		r, err := s.releaseByID(s.DB, id)
		if err != nil {
			return nil, nil, err
		}
		if r.Scope != sc {
			return nil, nil, ErrNotFound
		}
		pm, err := s.plainMap(r.Content, r.Secrets)
		return pm, toSet(r.Secrets), err
	}
	a, as, err := load(from)
	if err != nil {
		return nil, err
	}
	b, bs, err := load(to)
	if err != nil {
		return nil, err
	}
	ch := formats.Diff(a, b)
	for i := range ch {
		if as[ch[i].Key] || bs[ch[i].Key] {
			ch[i].Secret = true
			if ch[i].Old != "" {
				ch[i].Old = Mask
			}
			if ch[i].New != "" {
				ch[i].New = Mask
			}
		}
	}
	return ch, nil
}

func toSet(l []string) map[string]bool {
	m := make(map[string]bool, len(l))
	for _, k := range l {
		m[k] = true
	}
	return m
}

// insertRelease writes a release and (unless gray) moves the head to it.
func (s *Service) insertRelease(tx *Tx, sc Scope, title, comment, kind string, content map[string]string, secrets []string, source *int64, actor string, moveHead bool) (*Release, error) {
	var version int64
	if err := tx.QueryRow(`SELECT COALESCE(MAX(version), 0) + 1 FROM releases WHERE app_id = ? AND env = ? AND cluster = ? AND ns = ?`, sc.App, sc.Env, sc.Cluster, sc.NS).Scan(&version); err != nil {
		return nil, err
	}
	if secrets == nil {
		secrets = []string{}
	}
	cb, _ := json.Marshal(content)
	sb, _ := json.Marshal(secrets)
	sum := sha256.Sum256(append(append([]byte(nil), cb...), sb...))
	checksum := hex.EncodeToString(sum[:])[:16]
	if strings.TrimSpace(title) == "" {
		title = defaultTitle(kind, version)
	}
	now := s.ts()
	id, err := tx.InsertID(`INSERT INTO releases(app_id, env, cluster, ns, version, title, comment, kind, content, secrets, checksum, source_id, created_by, created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		sc.App, sc.Env, sc.Cluster, sc.NS, version, title, comment, kind, string(cb), string(sb), checksum, source, actor, now)
	if err != nil {
		return nil, err
	}
	if moveHead {
		if _, err := tx.Exec(`INSERT INTO heads(app_id, env, cluster, ns, release_id) VALUES(?,?,?,?,?) ON CONFLICT(app_id, env, cluster, ns) DO UPDATE SET release_id = excluded.release_id`, sc.App, sc.Env, sc.Cluster, sc.NS, id); err != nil {
			return nil, err
		}
	}
	return &Release{ID: id, Scope: sc, Version: version, Title: title, Comment: comment, Kind: kind, Checksum: checksum, SourceID: source, CreatedBy: actor, CreatedAt: now, Keys: len(content), Head: moveHead}, nil
}

func defaultTitle(kind string, v int64) string {
	switch kind {
	case "gray":
		return "灰度发布 v" + itoa(v)
	case "rollback":
		return "回滚 v" + itoa(v)
	case "promote":
		return "灰度全量 v" + itoa(v)
	}
	return "发布 v" + itoa(v)
}

func itoa(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// PublishInput is the body of a publish request.
type PublishInput struct {
	Title   string     `json:"title"`
	Comment string     `json:"comment"`
	Gray    *GrayRules `json:"gray,omitempty"`
	// GrayStrategy is required for a full release while a gray release is
	// active: "end" ends the gray (everyone gets the new release) and
	// "keep" lets gray instances stay on the gray release.
	GrayStrategy string `json:"grayStrategy,omitempty"`
	// ScheduleAt (RFC 3339) publishes the current draft later instead of
	// now. With approval, the schedule starts once the request is approved.
	ScheduleAt string `json:"scheduleAt,omitempty"`
	Override
}

// PublishResult is a release, a change request waiting for review, or a
// scheduled release.
type PublishResult struct {
	Release  *Release       `json:"release,omitempty"`
	Request  *ChangeRequest `json:"request,omitempty"`
	Schedule *Schedule      `json:"schedule,omitempty"`
}

const (
	GrayEnd  = "end"
	GrayKeep = "keep"
)

// grayGuard decides how a full release treats an active gray release.
func (s *Service) grayGuard(q queryer, sc Scope, gray *GrayRules, strategy string) error {
	if gray != nil {
		return nil
	}
	g, err := s.grayRow(q, sc)
	if err != nil || g == nil {
		return err
	}
	switch strategy {
	case GrayEnd, GrayKeep:
		return nil
	case "":
		return conflict("当前有进行中的灰度 v%d。全量发布前请选择灰度怎么处理：结束灰度（所有实例都用新版本）或保留灰度（灰度实例继续用 v%d）", g.Version, g.Version)
	}
	return bad("grayStrategy 只能是 end 或 keep")
}

func (s *Service) parseScheduleAt(v string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339, v)
	if err != nil {
		return t, bad("定时发布时间格式不正确，要用 RFC 3339，例如 2026-12-24T22:00:00+08:00")
	}
	now := s.now()
	if !t.After(now.Add(10 * time.Second)) {
		return t, bad("定时发布时间要晚于现在")
	}
	if t.After(now.Add(90 * 24 * time.Hour)) {
		return t, bad("定时发布最多只能安排在 90 天以内")
	}
	return t, nil
}

// checkGateAt refuses to schedule a release for a time the gate is closed.
func (s *Service) checkGateAt(sc Scope, at time.Time) error {
	g, err := s.gateAt(nil, sc, at)
	if err != nil || g.Open {
		return err
	}
	g.Message = "定时发布时间不能发布：" + g.Message
	return &GateError{Gate: g}
}

// Publish releases the current draft. If the namespace requires approval
// it opens a change request instead. With Gray set, the release only goes
// to clients matching the rules. With ScheduleAt it goes out later. An
// immediate release must pass the release gate (windows and freezes).
func (s *Service) Publish(p *Principal, sc Scope, in PublishInput) (*PublishResult, error) {
	ns, err := s.checkScope(p, sc, RoleEditor)
	if err != nil {
		return nil, err
	}
	if p.Agent {
		// an agent only ever proposes: the release goes out when a person
		// approves the request, whether or not the namespace asks for it
		if in.Emergency {
			return nil, &ForbiddenError{Msg: "Agent 令牌不能紧急发布"}
		}
		approval := *ns
		approval.RequireApproval = true
		ns = &approval
	}
	if in.Gray != nil {
		if err := in.Gray.normalize(); err != nil {
			return nil, err
		}
		in.GrayStrategy = ""
	}
	var runAt time.Time
	if in.ScheduleAt != "" {
		if in.Emergency {
			return nil, bad("紧急发布只能立即发布，不能定时")
		}
		if runAt, err = s.parseScheduleAt(in.ScheduleAt); err != nil {
			return nil, err
		}
	}
	d, err := s.readDraft(s.DB, ns, sc)
	if err != nil {
		return nil, err
	}
	stored, secrets, head := d.stored, d.secrets, d.head
	if err := s.grayGuard(s.DB, sc, in.Gray, in.GrayStrategy); err != nil {
		return nil, err
	}
	if !runAt.IsZero() {
		if err := s.checkGateAt(sc, runAt); err != nil {
			return nil, err
		}
	}
	if ns.RequireApproval {
		req, err := s.openChangeRequest(p, sc, in, head, stored, secrets, d.hash)
		if err != nil {
			return nil, err
		}
		return &PublishResult{Request: req}, nil
	}
	if !runAt.IsZero() {
		sch, err := s.createSchedule(p, sc, in, runAt, head, stored, secrets, nil)
		if err != nil {
			return nil, err
		}
		return &PublishResult{Schedule: sch}, nil
	}
	if over, err := s.checkGate(p, sc, in.Override, "publish"); err != nil {
		return nil, err
	} else if over {
		in.Comment = emergencyComment(in.Comment, in.Override)
	}
	s.at("publish")
	// The draft read above only decided what to do. Another writer (another
	// replica, or another request on this one) may publish between that read
	// and our transaction, so the draft is read again under the writer lock:
	// releasing the earlier read would put an older draft live after a newer
	// release and silently drop that release's edits.
	r, err := s.doPublish(p, sc, in, func(tx *Tx) (map[string]string, []string, error) {
		d, err := s.readDraft(tx, ns, sc)
		if err != nil {
			return nil, nil, err
		}
		return d.stored, d.secrets, nil
	}, nil)
	if err != nil {
		return nil, err
	}
	return &PublishResult{Release: r}, nil
}

// draftRead is a namespace's draft, checked and ready to release.
type draftRead struct {
	stored  map[string]string
	secrets []string
	hash    string
	head    *Release
}

// readDraft loads the draft, validates it and refuses a draft that matches
// the current release. With q a write transaction, everything it reads is
// current until the commit.
func (s *Service) readDraft(q queryer, ns *Namespace, sc Scope) (*draftRead, error) {
	items, err := s.draftItems(q, sc)
	if err != nil {
		return nil, err
	}
	stored, secrets := itemsToStored(items)
	plain, err := s.plainMap(stored, secrets)
	if err != nil {
		return nil, err
	}
	if issues := s.validateDraftQ(q, ns, sc, plain); len(issues) > 0 {
		return nil, &BadRequest{Msg: "配置校验未通过，不能发布", Issues: issues}
	}
	head, err := s.headRelease(q, sc)
	if err != nil {
		return nil, err
	}
	hash := hashPlain(plain, secrets)
	if head != nil {
		hp, err := s.plainMap(head.Content, head.Secrets)
		if err != nil {
			return nil, err
		}
		if hashPlain(hp, head.Secrets) == hash {
			return nil, conflict("草稿和当前版本一致，没有需要发布的变更")
		}
	}
	return &draftRead{stored: stored, secrets: secrets, hash: hash, head: head}, nil
}

// releaseLoad returns the content to release. doPublish calls it inside its
// write transaction, after the writer lock is held, so whatever it checks
// (the draft, the head, a request's or schedule's state) cannot change
// before the release commits. It must read through tx only.
type releaseLoad func(tx *Tx) (stored map[string]string, secrets []string, err error)

// doPublish creates a full or gray release in one write transaction. after,
// if set, records in the same transaction what the release came from (an
// approved request, a schedule), so the two cannot disagree.
func (s *Service) doPublish(p *Principal, sc Scope, in PublishInput, load releaseLoad, after func(tx *Tx, r *Release) error) (*Release, error) {
	tx, err := s.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	stored, secrets, err := load(tx)
	if err != nil {
		return nil, err
	}
	var r *Release
	ended := false
	if in.Gray != nil {
		r, err = s.insertRelease(tx, sc, in.Title, in.Comment, "gray", stored, secrets, nil, p.Name(), false)
		if err != nil {
			return nil, err
		}
		if err := s.upsertGray(tx, sc, in.Gray, r.ID, p.Name()); err != nil {
			return nil, err
		}
	} else {
		if err := s.grayGuard(tx, sc, nil, in.GrayStrategy); err != nil {
			return nil, err
		}
		r, err = s.insertRelease(tx, sc, in.Title, in.Comment, "publish", stored, secrets, nil, p.Name(), true)
		if err != nil {
			return nil, err
		}
		if ended, err = s.endGrayFor(tx, sc, in.GrayStrategy); err != nil {
			return nil, err
		}
	}
	if err := s.enqueueWebhooks(tx, sc, r.Kind, r); err != nil {
		return nil, err
	}
	if after != nil {
		if err := after(tx, r); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	action := "release.publish"
	if in.Gray != nil {
		action = "release.gray"
	}
	detail := map[string]any{"releaseId": r.ID, "version": r.Version, "title": r.Title, "gray": in.Gray}
	if in.GrayStrategy != "" {
		detail["grayStrategy"] = in.GrayStrategy
		detail["grayEnded"] = ended
	}
	s.audit(p, action, sc, detail)
	s.released(sc, r.Kind, r)
	return r, nil
}

// endGrayFor ends the active gray when a full release chose "end".
func (s *Service) endGrayFor(tx *Tx, sc Scope, strategy string) (bool, error) {
	if strategy != GrayEnd {
		return false, nil
	}
	if _, err := tx.Exec(`UPDATE rollouts SET status = 'ended', message = '全量发布时选择了结束灰度', rev = rev + 1, updated_at = ?
		WHERE status IN ('running','paused') AND gray_id IN (SELECT id FROM grays WHERE app_id = ? AND env = ? AND cluster = ? AND ns = ? AND status = 'active')`,
		s.ts(), sc.App, sc.Env, sc.Cluster, sc.NS); err != nil {
		return false, err
	}
	res, err := tx.Exec(`UPDATE grays SET status = 'aborted', updated_at = ? WHERE app_id = ? AND env = ? AND cluster = ? AND ns = ? AND status = 'active'`,
		s.ts(), sc.App, sc.Env, sc.Cluster, sc.NS)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// RollbackInput is the body of a rollback.
type RollbackInput struct {
	ReleaseID    int64  `json:"releaseId"`
	RestoreDraft bool   `json:"restoreDraft"`
	Comment      string `json:"comment"`
	GrayStrategy string `json:"grayStrategy,omitempty"`
	Override
}

// Rollback makes an earlier release current again by creating a new
// release with its content, so version numbers only go up and clients see
// a change. With restoreDraft the draft is reset to that content too.
func (s *Service) Rollback(p *Principal, sc Scope, in RollbackInput) (*Release, error) {
	if _, err := s.checkScope(p, sc, RoleEditor); err != nil {
		return nil, err
	}
	target, err := s.releaseByID(s.DB, in.ReleaseID)
	if err != nil {
		return nil, err
	}
	if target.Scope != sc {
		return nil, ErrNotFound
	}
	if target.Kind == "gray" {
		return nil, bad("不能回滚到灰度版本")
	}
	head, err := s.headRelease(s.DB, sc)
	if err != nil {
		return nil, err
	}
	if head != nil && head.ID == target.ID {
		return nil, conflict("v%d 已经是当前版本", target.Version)
	}
	if err := s.grayGuard(s.DB, sc, nil, in.GrayStrategy); err != nil {
		return nil, err
	}
	comment := in.Comment
	if comment == "" {
		comment = "回滚到 v" + itoa(target.Version)
	}
	if over, err := s.checkGate(p, sc, in.Override, "rollback"); err != nil {
		return nil, err
	} else if over {
		comment = emergencyComment(comment, in.Override)
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	// another writer may have rolled back or released since the checks above
	if head, err := s.headRelease(tx, sc); err != nil {
		return nil, err
	} else if head != nil && head.ID == target.ID {
		return nil, conflict("v%d 已经是当前版本", target.Version)
	}
	if err := s.grayGuard(tx, sc, nil, in.GrayStrategy); err != nil {
		return nil, err
	}
	src := target.ID
	r, err := s.insertRelease(tx, sc, "回滚到 v"+itoa(target.Version), comment, "rollback", target.Content, target.Secrets, &src, p.Name(), true)
	if err != nil {
		return nil, err
	}
	ended, err := s.endGrayFor(tx, sc, in.GrayStrategy)
	if err != nil {
		return nil, err
	}
	if in.RestoreDraft {
		if err := s.writeDraft(tx, sc, target, p.Name()); err != nil {
			return nil, err
		}
	}
	if err := s.enqueueWebhooks(tx, sc, "rollback", r); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.audit(p, "release.rollback", sc, map[string]any{"to": target.Version, "releaseId": r.ID, "restoreDraft": in.RestoreDraft, "grayStrategy": in.GrayStrategy, "grayEnded": ended})
	s.released(sc, "rollback", r)
	return r, nil
}

// released invalidates caches, notifies watchers and wakes the webhook
// worker. It runs after the commit; the webhooks themselves were queued in
// the transaction (enqueueWebhooks), so a crash here loses none of them.
func (s *Service) released(sc Scope, kind string, r *Release) {
	s.Metrics.Releases.Add(1)
	s.dropCache(sc.key())
	s.emit(kind, sc)
	n := s.Hub.Publish(push.Event{Key: sc.key(), App: sc.App, Env: sc.Env, Cluster: sc.Cluster, Namespace: sc.NS, Kind: kind})
	s.Metrics.PushesSent.Add(int64(n))
	s.pokeWebhooks()
}

func (s *Service) invalidateApp(app string) {
	s.dropAppCache(app)
	s.emit("app", Scope{App: app})
}

// dropCache forgets one namespace's cached state. Bumping the generation
// keeps a read that started before the change from storing stale state.
func (s *Service) dropCache(key string) {
	s.cacheMu.Lock()
	s.cacheGen.Add(1)
	s.cache.Delete(key)
	s.cacheMu.Unlock()
}

func (s *Service) dropAppCache(app string) {
	s.dropAuth(app)
	prefix := app + "\x00"
	s.cacheMu.Lock()
	s.cacheGen.Add(1)
	s.cache.Range(func(k, _ any) bool {
		if strings.HasPrefix(k.(string), prefix) {
			s.cache.Delete(k)
		}
		return true
	})
	s.cacheMu.Unlock()
}

func (s *Service) dropAllCache() {
	s.dropAuth("")
	s.cacheMu.Lock()
	s.cacheGen.Add(1)
	s.cache.Range(func(k, _ any) bool { s.cache.Delete(k); return true })
	s.cacheMu.Unlock()
}

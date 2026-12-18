package core

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/Chenfyuan/dbollo/server/internal/formats"
	"github.com/Chenfyuan/dbollo/server/internal/secure"
)

var getenv = os.Getenv

// ---------- tokens ----------

// Token is an access key for clients or the open API.
type Token struct {
	ID         int64  `json:"id"`
	App        string `json:"app"`
	Name       string `json:"name"`
	Prefix     string `json:"prefix"`
	Scope      string `json:"scope"`
	Env        string `json:"env"`
	CreatedBy  string `json:"createdBy"`
	CreatedAt  string `json:"createdAt"`
	LastUsedAt string `json:"lastUsedAt"`
	Secret     string `json:"token,omitempty"` // only on creation
}

// Tokens lists an app's tokens (owner only).
func (s *Service) Tokens(p *Principal, app string) ([]Token, error) {
	if err := s.need(p, app, RoleOwner); err != nil {
		return nil, err
	}
	rows, err := s.DB.Query(`SELECT id, app_id, name, prefix, scope, env, created_by, created_at, last_used_at FROM tokens WHERE app_id = ? ORDER BY id DESC`, app)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Token{}
	for rows.Next() {
		var t Token
		if err := rows.Scan(&t.ID, &t.App, &t.Name, &t.Prefix, &t.Scope, &t.Env, &t.CreatedBy, &t.CreatedAt, &t.LastUsedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// CreateToken issues a token; the secret is returned once.
func (s *Service) CreateToken(p *Principal, app, name, scope, env string) (*Token, error) {
	if err := s.need(p, app, RoleOwner); err != nil {
		return nil, err
	}
	if p.TokenApp != "" {
		return nil, ErrForbidden
	}
	switch scope {
	case ScopeClient, ScopeOpenRead, ScopeOpenWrite:
	default:
		return nil, bad("scope 只能是 client、openapi:read 或 openapi:write")
	}
	if env != "" && !s.envExists(env) {
		return nil, bad("环境 %s 不存在", env)
	}
	if strings.TrimSpace(name) == "" {
		name = scope
	}
	tok, prefix, hash := secure.NewAPIToken()
	now := s.ts()
	res, err := s.DB.Exec(`INSERT INTO tokens(app_id, name, prefix, hash, scope, env, created_by, created_at) VALUES(?,?,?,?,?,?,?,?)`, app, name, prefix, hash, scope, env, p.Name(), now)
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	s.audit(p, "token.create", Scope{App: app, Env: env}, map[string]any{"name": name, "scope": scope, "prefix": prefix})
	return &Token{ID: id, App: app, Name: name, Prefix: prefix, Scope: scope, Env: env, CreatedBy: p.Name(), CreatedAt: now, Secret: tok}, nil
}

// DeleteToken revokes a token.
func (s *Service) DeleteToken(p *Principal, app string, id int64) error {
	if err := s.need(p, app, RoleOwner); err != nil {
		return err
	}
	res, err := s.DB.Exec(`DELETE FROM tokens WHERE id = ? AND app_id = ?`, id, app)
	if err != nil {
		return err
	}
	if c, _ := res.RowsAffected(); c == 0 {
		return ErrNotFound
	}
	s.audit(p, "token.delete", Scope{App: app}, map[string]int64{"id": id})
	return nil
}

// TokenPrincipal turns an open API token into a principal.
func (s *Service) TokenPrincipal(tok string) (*Principal, error) {
	var app, name, scope, env string
	err := s.DB.QueryRow(`SELECT app_id, name, scope, env FROM tokens WHERE hash = ?`, secure.HashToken(tok)).Scan(&app, &name, &scope, &env)
	if err != nil || (scope != ScopeOpenRead && scope != ScopeOpenWrite) {
		return nil, ErrForbidden
	}
	_, _ = s.DB.Exec(`UPDATE tokens SET last_used_at = ? WHERE hash = ?`, s.ts(), secure.HashToken(tok))
	return &Principal{User: "token:" + name, Display: name, TokenApp: app, Scope: scope, TokenEnv: env}, nil
}

// ---------- webhooks ----------

// Webhook receives a signed POST after every release change of an app.
type Webhook struct {
	ID         int64  `json:"id"`
	App        string `json:"app"`
	URL        string `json:"url"`
	Secret     string `json:"secret,omitempty"`
	Enabled    bool   `json:"enabled"`
	CreatedAt  string `json:"createdAt"`
	LastStatus string `json:"lastStatus"`
}

// Webhooks lists hooks (secret hidden).
func (s *Service) Webhooks(p *Principal, app string) ([]Webhook, error) {
	if err := s.need(p, app, RoleOwner); err != nil {
		return nil, err
	}
	rows, err := s.DB.Query(`SELECT id, app_id, url, enabled, created_at, last_status FROM webhooks WHERE app_id = ? ORDER BY id`, app)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Webhook{}
	for rows.Next() {
		var w Webhook
		if err := rows.Scan(&w.ID, &w.App, &w.URL, &w.Enabled, &w.CreatedAt, &w.LastStatus); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// CreateWebhook registers a hook and returns its signing secret once.
func (s *Service) CreateWebhook(p *Principal, app, rawURL string) (*Webhook, error) {
	if err := s.need(p, app, RoleOwner); err != nil {
		return nil, err
	}
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, bad("Webhook 地址必须是 http(s) URL")
	}
	secret := "whsec_" + secure.RandomHex(16)
	now := s.ts()
	res, err := s.DB.Exec(`INSERT INTO webhooks(app_id, url, secret, enabled, created_at) VALUES(?,?,?,1,?)`, app, rawURL, secret, now)
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	s.audit(p, "webhook.create", Scope{App: app}, map[string]string{"url": rawURL})
	return &Webhook{ID: id, App: app, URL: rawURL, Secret: secret, Enabled: true, CreatedAt: now}, nil
}

// DeleteWebhook removes a hook.
func (s *Service) DeleteWebhook(p *Principal, app string, id int64) error {
	if err := s.need(p, app, RoleOwner); err != nil {
		return err
	}
	res, err := s.DB.Exec(`DELETE FROM webhooks WHERE id = ? AND app_id = ?`, id, app)
	if err != nil {
		return err
	}
	if c, _ := res.RowsAffected(); c == 0 {
		return ErrNotFound
	}
	s.audit(p, "webhook.delete", Scope{App: app}, map[string]int64{"id": id})
	return nil
}

type httpDoer interface {
	Do(*http.Request) (*http.Response, error)
}

func defaultHTTPClient() httpDoer { return &http.Client{Timeout: 5 * time.Second} }

type hookJob struct {
	id      int64
	url     string
	secret  string
	payload []byte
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
	Time      string `json:"time"`
}

func (s *Service) queueWebhooks(sc Scope, kind string, r *Release) {
	rows, err := s.DB.Query(`SELECT id, url, secret FROM webhooks WHERE app_id = ? AND enabled = 1`, sc.App)
	if err != nil {
		return
	}
	defer rows.Close()
	pl := WebhookPayload{Event: "release." + kind, App: sc.App, Env: sc.Env, Cluster: sc.Cluster, Namespace: sc.NS, Time: s.ts()}
	if r != nil {
		pl.ReleaseID, pl.Version, pl.Title, pl.Operator = r.ID, r.Version, r.Title, r.CreatedBy
	}
	body, _ := json.Marshal(pl)
	for rows.Next() {
		var j hookJob
		if rows.Scan(&j.id, &j.url, &j.secret) == nil {
			j.payload = body
			select {
			case s.hooks <- j:
			default:
				log.Printf("webhook queue full, dropping delivery to %s", j.url)
			}
		}
	}
}

func (s *Service) webhookWorker() {
	for j := range s.hooks {
		status := ""
		for attempt := 0; attempt < 3; attempt++ {
			req, _ := http.NewRequest(http.MethodPost, j.url, bytes.NewReader(j.payload))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Dbollo-Signature", "sha256="+secure.HMACHex(j.secret, j.payload))
			resp, err := s.HookClient.Do(req)
			if err == nil {
				resp.Body.Close()
				status = fmt.Sprintf("%d @ %s", resp.StatusCode, time.Now().UTC().Format(time.RFC3339))
				if resp.StatusCode < 300 {
					s.Metrics.WebhooksSent.Add(1)
					break
				}
			} else {
				status = "error: " + err.Error()
			}
			s.Metrics.WebhookErrors.Add(1)
			time.Sleep(time.Duration(attempt+1) * 300 * time.Millisecond)
		}
		_, _ = s.DB.Exec(`UPDATE webhooks SET last_status = ? WHERE id = ?`, status, j.id)
	}
}

// ---------- search ----------

// SearchHit is one matching draft item.
type SearchHit struct {
	Scope  Scope  `json:"scope"`
	Key    string `json:"key"`
	Value  string `json:"value"`
	Secret bool   `json:"secret"`
}

// Search finds draft items by key or value across visible apps. Secret
// values are never matched or shown.
func (s *Service) Search(p *Principal, q string) ([]SearchHit, error) {
	q = strings.TrimSpace(q)
	if len(q) < 2 {
		return nil, bad("搜索词至少 2 个字符")
	}
	ids, err := s.visibleAppIDs(p)
	if err != nil {
		return nil, err
	}
	out := []SearchHit{}
	if len(ids) == 0 {
		return out, nil
	}
	like := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(q) + "%"
	args := []any{like, like}
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := s.DB.Query(`SELECT app_id, env, cluster, ns, key, value, secret FROM items
		WHERE (key LIKE ? ESCAPE '\' OR (secret = 0 AND value LIKE ? ESCAPE '\')) AND app_id IN (`+placeholders(len(ids))+`)
		ORDER BY app_id, env, cluster, ns, key LIMIT 200`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var h SearchHit
		if err := rows.Scan(&h.Scope.App, &h.Scope.Env, &h.Scope.Cluster, &h.Scope.NS, &h.Key, &h.Value, &h.Secret); err != nil {
			return nil, err
		}
		if h.Secret {
			h.Value = Mask
		} else if len(h.Value) > 300 {
			h.Value = h.Value[:300] + "…"
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// ---------- compare & sync ----------

// CompareRow is one key across two scopes.
type CompareRow struct {
	Key     string `json:"key"`
	Left    string `json:"left"`
	Right   string `json:"right"`
	InLeft  bool   `json:"inLeft"`
	InRight bool   `json:"inRight"`
	Same    bool   `json:"same"`
	Secret  bool   `json:"secret"`
}

func (s *Service) sourceMap(sc Scope, source string) (map[string]string, map[string]bool, error) {
	if source == "release" {
		r, err := s.headRelease(s.DB, sc)
		if err != nil {
			return nil, nil, err
		}
		if r == nil {
			return map[string]string{}, map[string]bool{}, nil
		}
		pm, err := s.plainMap(r.Content)
		return pm, toSet(r.Secrets), err
	}
	items, err := s.draftItems(s.DB, sc)
	if err != nil {
		return nil, nil, err
	}
	st, sec := itemsToStored(items)
	pm, err := s.plainMap(st)
	return pm, toSet(sec), err
}

// Compare lines up one namespace in two env/cluster scopes.
func (s *Service) Compare(p *Principal, left, right Scope, source string) ([]CompareRow, error) {
	if _, err := s.checkScope(p, left, RoleViewer); err != nil {
		return nil, err
	}
	if _, err := s.checkScope(p, right, RoleViewer); err != nil {
		return nil, err
	}
	a, as, err := s.sourceMap(left, source)
	if err != nil {
		return nil, err
	}
	b, bs, err := s.sourceMap(right, source)
	if err != nil {
		return nil, err
	}
	keys := map[string]bool{}
	for k := range a {
		keys[k] = true
	}
	for k := range b {
		keys[k] = true
	}
	out := []CompareRow{}
	for k := range keys {
		lv, li := a[k]
		rv, ri := b[k]
		row := CompareRow{Key: k, Left: lv, Right: rv, InLeft: li, InRight: ri, Same: li && ri && lv == rv, Secret: as[k] || bs[k]}
		if row.Secret {
			if li {
				row.Left = Mask
			}
			if ri {
				row.Right = Mask
			}
		}
		out = append(out, row)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, nil
}

// Sync copies keys from one scope's draft into another scope's draft. It
// never publishes: the target still goes through its normal publish (and
// approval) flow.
// With source "release" the values come from the source's live release,
// otherwise from its draft.
func (s *Service) Sync(p *Principal, from, to Scope, keys []string, deleteMissing bool, source ...string) (int, error) {
	if _, err := s.checkScope(p, from, RoleViewer); err != nil {
		return 0, err
	}
	ns, err := s.checkScope(p, to, RoleEditor)
	if err != nil {
		return 0, err
	}
	byKey := map[string]Item{}
	if len(source) > 0 && source[0] == "release" {
		r, err := s.headRelease(s.DB, from)
		if err != nil {
			return 0, err
		}
		if r != nil {
			sec := toSet(r.Secrets)
			for k, v := range r.Content {
				byKey[k] = Item{Key: k, Value: v, Secret: sec[k]}
			}
		}
	} else {
		src, err := s.draftItems(s.DB, from)
		if err != nil {
			return 0, err
		}
		for _, it := range src {
			byKey[it.Key] = it
		}
	}
	if ns.Format != formats.Properties {
		keys = []string{formats.ContentKey}
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	n := 0
	now := s.ts()
	for _, k := range keys {
		it, ok := byKey[k]
		if !ok {
			if deleteMissing {
				res, err := tx.Exec(`DELETE FROM items WHERE app_id = ? AND env = ? AND cluster = ? AND ns = ? AND key = ?`, to.App, to.Env, to.Cluster, to.NS, k)
				if err != nil {
					return 0, err
				}
				c, _ := res.RowsAffected()
				n += int(c)
			}
			continue
		}
		if _, err := tx.Exec(`INSERT INTO items(app_id, env, cluster, ns, key, value, comment, secret, updated_by, updated_at) VALUES(?,?,?,?,?,?,?,?,?,?)
			ON CONFLICT(app_id, env, cluster, ns, key) DO UPDATE SET value = excluded.value, comment = excluded.comment, secret = excluded.secret, updated_by = excluded.updated_by, updated_at = excluded.updated_at`,
			to.App, to.Env, to.Cluster, to.NS, k, it.Value, it.Comment, it.Secret, p.Name(), now); err != nil {
			return 0, err
		}
		n++
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	s.audit(p, "draft.sync", to, map[string]any{"from": from, "keys": keys, "deleteMissing": deleteMissing})
	return n, nil
}

// ensure sql import is used even if helpers move
var _ = sql.ErrNoRows

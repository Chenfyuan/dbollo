// Package core implements the configuration center's domain logic: apps,
// environments, clusters, namespaces, drafts, releases, gray releases,
// approvals, rollback, client resolution, tokens, webhooks and audit.
package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/Chenfyuan/dbollo/server/internal/formats"
	"github.com/Chenfyuan/dbollo/server/internal/push"
	"github.com/Chenfyuan/dbollo/server/internal/secure"
)

// Errors returned by the service; the HTTP layer maps them to status codes.
var (
	ErrNotFound  = errors.New("not found")
	ErrForbidden = errors.New("forbidden")
)

// Forbidden is a 403 that says why.
type Forbidden struct{ Msg string }

func (e *Forbidden) Error() string        { return e.Msg }
func (e *Forbidden) Is(target error) bool { return target == ErrForbidden }

// ConflictError is a 409: the request is valid but the state does not allow it.
type ConflictError struct{ Msg string }

func (e *ConflictError) Error() string { return e.Msg }

// BadRequest is a 400 with an optional list of validation issues.
type BadRequest struct {
	Msg    string
	Issues []formats.Issue
}

func (e *BadRequest) Error() string { return e.Msg }

func bad(format string, a ...any) error { return &BadRequest{Msg: fmt.Sprintf(format, a...)} }
func conflict(format string, a ...any) error {
	return &ConflictError{Msg: fmt.Sprintf(format, a...)}
}

// Roles on an app, ordered by power.
const (
	RoleViewer = "viewer"
	RoleEditor = "editor"
	RoleOwner  = "owner"
)

var roleRank = map[string]int{"": 0, RoleViewer: 1, RoleEditor: 2, RoleOwner: 3}

// Token scopes.
const (
	ScopeClient    = "client"        // read configs through /v1
	ScopeOpenRead  = "openapi:read"  // read the management API for one app
	ScopeOpenWrite = "openapi:write" // edit and publish through the management API
	ScopeAlerts    = "alerts"        // only post alerts for the metric gate (Alertmanager)
	// ScopeDraft is for AI agents (MCP): read, edit drafts and submit
	// change requests, nothing else. It never publishes, approves, rolls
	// back or sees secret values; see AgentWriteAllowed.
	ScopeDraft = "mcp:draft"
)

// Principal is who is acting: a console user or an API token.
type Principal struct {
	User     string `json:"user"`
	Display  string `json:"display"`
	Admin    bool   `json:"admin"`
	Source   string `json:"source,omitempty"` // single sign-on provider id; "" for a password account
	TokenApp string `json:"-"`
	Scope    string `json:"-"`
	TokenEnv string `json:"-"`
	// Agent is set for mcp:draft tokens. Their name in audit logs and
	// "created_by" columns is "agent:<token name>".
	Agent bool `json:"agent,omitempty"`
	// MustChangePassword: the console only lets this user change their
	// password until they do (first sign-in, or after an admin reset).
	MustChangePassword bool `json:"mustChangePassword,omitempty"`
}

// Name is used in audit logs and "created_by" columns.
func (p *Principal) Name() string { return p.User }

// Service is the configuration center.
type Service struct {
	DB     *DB
	Cipher *secure.Cipher
	Hub    *push.Hub

	egress *egressPolicy // where webhooks may connect

	cache     sync.Map // push key -> *nsCache
	instances *instanceRegistry
	hw        *hookWorker // webhook delivery worker
	keyring   *Keyring    // data keys; nil when built from a bare cipher
	keyLoop   *keyLoop
	Metrics   Metrics
	now       func() time.Time
	schedStop chan struct{}
	schedOnce sync.Once

	cacheMu  sync.Mutex
	cacheGen atomic.Int64
	cl       *cluster // nil when standalone (SQLite)

	closeOnce  sync.Once
	auth       authCache
	authPolicy AuthPolicy
	tokenless  tokenless
	loads      flight
	opt        Options

	sources map[string]MetricSource // metric gate sources, by name
	srcMu   sync.RWMutex
	gates   gateRunner

	// hook, when a test sets it, runs at named points between the checks
	// an operation makes and the transaction that acts on them, so tests
	// can interleave replicas deterministically.
	hook func(point string)
}

func (s *Service) at(point string) {
	if s.hook != nil {
		s.hook(point)
	}
}

// Metrics are simple counters exported on /metrics.
type Metrics struct {
	Releases      atomic.Int64
	Fetches       atomic.Int64
	NotModified   atomic.Int64
	PushesSent    atomic.Int64
	WebhooksSent  atomic.Int64
	WebhookErrors atomic.Int64
	// client requests without a valid token to apps in warn or enforce
	// mode, and those of them rejected (enforce)
	Unauthenticated atomic.Int64
	Rejected        atomic.Int64
	// metric gate evaluations, those that failed or had no answer, and
	// gray releases the gate aborted
	GateEvals   atomic.Int64
	GateFails   atomic.Int64
	GateUnknown atomic.Int64
	GateAborts  atomic.Int64
}

// New builds the service and bootstraps default data.
func New(db *DB, c *secure.Cipher) (*Service, error) { return NewWithOptions(db, c, Options{}) }

// NewWithOptions is New with cluster settings. On MySQL or PostgreSQL the
// service joins the replicas sharing that database.
func NewWithOptions(db *DB, c *secure.Cipher, opt Options) (*Service, error) {
	if err := opt.ClientAuth.Validate(); err != nil {
		return nil, err
	}
	opt.ClientAuth.fill()
	s := &Service{DB: db, Cipher: c, Hub: push.New(), instances: newRegistry(), now: time.Now, opt: opt}
	s.authPolicy = AuthPolicy{Default: mustMode(opt.ClientAuth.Default), Min: mustMode(opt.ClientAuth.Min)}
	allow := opt.WebhookAllow
	if allow == "" {
		allow = os.Getenv("DBOLLO_WEBHOOK_ALLOW")
	}
	eg, err := parseEgress(allow)
	if err != nil {
		return nil, err
	}
	s.egress = eg
	if err := s.initMetricSources(opt.MetricSources); err != nil {
		return nil, err
	}
	if err := db.WithInitLock(s.bootstrap); err != nil {
		return nil, err
	}
	if db.Clustered() {
		opt.fill()
		if err := db.WithInitLock(func() error { return s.checkMasterKey() }); err != nil {
			return nil, err
		}
		if err := s.startCluster(opt); err != nil {
			return nil, err
		}
	}
	s.startWebhooks(opt.hooks)
	s.startKeyring(opt.Keyring, opt.NodeID)
	return s, nil
}

func (s *Service) ts() string { return s.now().UTC().Format(time.RFC3339Nano) }

func (s *Service) bootstrap() error {
	var n int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM envs`).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		for i, e := range []struct {
			name, desc string
			prot       int
		}{
			{"DEV", "开发环境", 0}, {"FAT", "测试环境", 0}, {"UAT", "预发环境", 0}, {"PRO", "生产环境", 1},
		} {
			if _, err := s.DB.Exec(`INSERT INTO envs(name, description, sort, protected) VALUES(?,?,?,?)`, e.name, e.desc, i, e.prot); err != nil {
				return err
			}
		}
	}
	return s.bootstrapAdmin()
}

// ---------- audit ----------

func (s *Service) audit(p *Principal, action string, sc Scope, detail any) {
	b, _ := json.Marshal(detail)
	if _, err := s.DB.Exec(`INSERT INTO audit(ts, actor, action, app_id, env, cluster, ns, detail) VALUES(?,?,?,?,?,?,?,?)`,
		s.ts(), p.Name(), action, sc.App, sc.Env, sc.Cluster, sc.NS, string(b)); err != nil {
		log.Printf("audit write failed: %v", err)
	}
}

// AuditEntry is one audit log row.
type AuditEntry struct {
	ID      int64           `json:"id"`
	TS      string          `json:"ts"`
	Actor   string          `json:"actor"`
	Action  string          `json:"action"`
	App     string          `json:"app"`
	Env     string          `json:"env"`
	Cluster string          `json:"cluster"`
	NS      string          `json:"namespace"`
	Detail  json.RawMessage `json:"detail"`
}

// AuditLog lists entries visible to p, newest first.
func (s *Service) AuditLog(p *Principal, app string, before int64, limit int) ([]AuditEntry, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if before <= 0 {
		before = 1 << 62
	}
	q := `SELECT id, ts, actor, action, app_id, env, cluster, ns, detail FROM audit WHERE id < ?`
	args := []any{before}
	if app != "" {
		if err := s.need(p, app, RoleViewer); err != nil {
			return nil, err
		}
		q += ` AND app_id = ?`
		args = append(args, app)
	} else if !p.Admin {
		apps, err := s.visibleAppIDs(p)
		if err != nil {
			return nil, err
		}
		if len(apps) == 0 {
			return []AuditEntry{}, nil
		}
		q += ` AND app_id IN (` + placeholders(len(apps)) + `)`
		for _, a := range apps {
			args = append(args, a)
		}
	}
	f, fa := tokenEnvFilter(p, "env")
	q += f
	args = append(args, fa...)
	q += ` ORDER BY id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.DB.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AuditEntry{}
	for rows.Next() {
		var e AuditEntry
		var d string
		if err := rows.Scan(&e.ID, &e.TS, &e.Actor, &e.Action, &e.App, &e.Env, &e.Cluster, &e.NS, &d); err != nil {
			return nil, err
		}
		e.Detail = json.RawMessage(d)
		out = append(out, e)
	}
	return out, rows.Err()
}

func placeholders(n int) string {
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

// ---------- users ----------

var nameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.\-]{0,63}$`)

// userNameRe also admits @, for single sign-on accounts named by e-mail.
var userNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.@\-]{0,63}$`)

// IssueSession signs a console session for a user, bound to the user's
// current password: ChangePassword ends every session issued before it.
func (s *Service) IssueSession(username string, ttl time.Duration) (string, error) {
	u, err := s.userRow(s.DB, username)
	if err != nil || !u.active() {
		return "", ErrForbidden
	}
	return s.Cipher.SignSession(username, s.Cipher.SessionStamp(u.Hash), ttl), nil
}

// SessionUser resolves a session token. Sessions issued before the user's
// last password change no longer resolve, on every replica.
func (s *Service) SessionUser(tok string) (*Principal, error) {
	user, stamp, ok := s.Cipher.VerifySession(tok)
	if !ok {
		return nil, ErrForbidden
	}
	u, err := s.userRow(s.DB, user)
	if err != nil || !u.active() || !s.Cipher.StampMatches(stamp, u.Hash) {
		return nil, ErrForbidden
	}
	return u.principal(), nil
}

// Password rules shared by user creation and password changes.
const (
	minPasswordLen = 8
	maxPasswordLen = 72 // bcrypt uses at most 72 bytes
)

// weakPasswords are refused outright; admin123 was the old default.
var weakPasswords = map[string]bool{
	"admin123": true, "admin1234": true, "password": true, "password1": true, "12345678": true,
	"123456789": true, "1234567890": true, "11111111": true, "00000000": true, "88888888": true,
	"qwertyui": true, "qwerty123": true, "abcd1234": true, "1qaz2wsx": true, "abc12345": true,
}

func checkPassword(username, pw string) error {
	switch {
	case utf8.RuneCountInString(pw) < minPasswordLen:
		return bad("密码至少 %d 位", minPasswordLen)
	case len(pw) > maxPasswordLen:
		return bad("密码最多 %d 个字节（约 24 个汉字）", maxPasswordLen)
	case strings.TrimSpace(pw) != pw:
		return bad("密码首尾不能有空格")
	case strings.EqualFold(pw, username):
		return bad("密码不能和用户名相同")
	case weakPasswords[strings.ToLower(pw)]:
		return bad("这个密码太常见了，请换一个")
	}
	return nil
}

// ChangePassword lets a signed-in user change their own password. The old
// password must be given. Every console session of the user, on every
// replica, ends; the caller re-issues one for the browser that asked.
// Open API tokens are not tied to users and keep working.
func (s *Service) ChangePassword(p *Principal, oldPw, newPw string) error {
	if p.TokenApp != "" {
		return ErrForbidden // a token has no password
	}
	if p.Source != "" {
		return bad("这个账号通过单点登录（%s）登录，请在公司的身份系统里修改密码", p.Source)
	}
	if oldPw == "" {
		return bad("请输入当前密码")
	}
	if _, err := s.Login(p.User, oldPw); err != nil {
		var le *LoginError
		if errors.As(err, &le) && le.RetryAfter > 0 {
			return bad("%s", le.Msg)
		}
		return bad("当前密码不正确")
	}
	if newPw == oldPw {
		return bad("新密码不能和当前密码相同")
	}
	if err := checkPassword(p.User, newPw); err != nil {
		return err
	}
	h, err := secure.HashPassword(newPw)
	if err != nil {
		return err
	}
	_, err = s.DB.Exec(`UPDATE users SET password_hash = ?, must_change_password = 0 WHERE username = ?`, h, p.User)
	if err == nil {
		s.audit(p, "user.password", Scope{}, nil)
	}
	return err
}

func envOr(k, d string) string {
	if v := strings.TrimSpace(getenv(k)); v != "" {
		return v
	}
	return d
}

// ---------- envs ----------

// Env is a deployment environment. All environments live in one server.
type Env struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Protected   bool   `json:"protected"`
}

// Envs lists environments in display order.
func (s *Service) Envs() ([]Env, error) {
	rows, err := s.DB.Query(`SELECT name, description, protected FROM envs ORDER BY sort, name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Env{}
	for rows.Next() {
		var e Env
		if err := rows.Scan(&e.Name, &e.Description, &e.Protected); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// CreateEnv adds an environment and a default cluster for every app.
func (s *Service) CreateEnv(p *Principal, e Env) error {
	if !p.Admin {
		return ErrForbidden
	}
	e.Name = strings.ToUpper(strings.TrimSpace(e.Name))
	if !nameRe.MatchString(e.Name) {
		return bad("环境名不合法")
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var next int
	if err := tx.QueryRow(`SELECT COALESCE(MAX(sort), 0) + 1 FROM envs`).Scan(&next); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO envs(name, description, sort, protected) VALUES(?,?,?,?)`, e.Name, e.Description, next, e.Protected); err != nil {
		if isUnique(err) {
			return conflict("环境 %s 已存在", e.Name)
		}
		return err
	}
	if _, err := tx.Exec(`INSERT INTO clusters(app_id, env, name, created_at) SELECT id, ?, 'default', ? FROM apps`, e.Name, s.ts()); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.audit(p, "env.create", Scope{Env: e.Name}, e)
	return nil
}

// UpdateEnv changes an environment's description and protection (admin
// only). On a protected environment app editors may only read unless an
// owner grants them editor there.
func (s *Service) UpdateEnv(p *Principal, e Env) error {
	if !p.Admin {
		return ErrForbidden
	}
	if !s.envExists(e.Name) {
		return ErrNotFound
	}
	if _, err := s.DB.Exec(`UPDATE envs SET description = ?, protected = ? WHERE name = ?`, e.Description, e.Protected, e.Name); err != nil {
		return err
	}
	s.audit(p, "env.update", Scope{Env: e.Name}, e)
	return nil
}

func (s *Service) envExists(env string) bool {
	var n int
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM envs WHERE name = ?`, env).Scan(&n)
	return n > 0
}

// ---------- permissions ----------

// RoleOf returns p's role on app ("" when none).
func (s *Service) RoleOf(p *Principal, app string) string {
	if p == nil {
		return ""
	}
	if p.Admin {
		return RoleOwner
	}
	if p.TokenApp != "" {
		if p.TokenApp != app {
			return ""
		}
		switch p.Scope {
		case ScopeOpenWrite, ScopeDraft:
			return RoleEditor
		case ScopeOpenRead:
			return RoleViewer
		}
		return ""
	}
	var role string
	err := s.DB.QueryRow(`SELECT role FROM app_members WHERE app_id = ? AND username = ?`, app, p.User).Scan(&role)
	if err != nil {
		return ""
	}
	return role
}

func (s *Service) need(p *Principal, app, role string) error {
	var exists int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM apps WHERE id = ?`, app).Scan(&exists); err != nil {
		return err
	}
	if exists == 0 {
		return ErrNotFound
	}
	if roleRank[s.RoleOf(p, app)] < roleRank[role] {
		return ErrForbidden
	}
	return nil
}

// tokens may be limited to one environment
func (s *Service) needEnv(p *Principal, env string) error {
	if p.TokenEnv != "" && p.TokenEnv != env {
		return ErrForbidden
	}
	return nil
}

// RoleIn returns p's role on app in one environment ("" when none):
//
//   - admins and app owners are owners in every environment;
//   - an environment grant for the member (viewer or editor) decides;
//   - otherwise the app role applies, except that on a protected
//     environment (such as PRO) an editor may only read: only owners and
//     members granted editor on that environment change drafts and publish.
//
// Open API tokens keep their scope; an unrestricted write token is the
// owner's decision and works in every environment.
func (s *Service) RoleIn(p *Principal, app, env string) string {
	role := s.RoleOf(p, app)
	if role == "" || role == RoleOwner || p.Admin || p.TokenApp != "" {
		return role
	}
	var grant string
	err := s.DB.QueryRow(`SELECT role FROM app_env_members WHERE app_id = ? AND env = ? AND username = ?`, app, env, p.User).Scan(&grant)
	if err == nil && roleRank[grant] > 0 {
		return grant
	}
	if role == RoleEditor && s.envProtected(env) {
		return RoleViewer
	}
	return role
}

func (s *Service) envProtected(env string) bool {
	var prot bool
	_ = s.DB.QueryRow(`SELECT protected FROM envs WHERE name = ?`, env).Scan(&prot)
	return prot
}

// tokenEnvFilter narrows a list query to the one environment an Open API
// token is limited to ("" and no args for everyone else). col is the env
// column, optionally with a table alias.
func tokenEnvFilter(p *Principal, col string) (string, []any) {
	if p == nil || p.TokenEnv == "" {
		return "", nil
	}
	return ` AND ` + col + ` = ?`, []any{p.TokenEnv}
}

// needIn is need for one environment.
func (s *Service) needIn(p *Principal, app, env, role string) error {
	if err := s.need(p, app, RoleViewer); err != nil {
		return err
	}
	if roleRank[s.RoleIn(p, app, env)] < roleRank[role] {
		return ErrForbidden
	}
	return nil
}

func (s *Service) visibleAppIDs(p *Principal) ([]string, error) {
	var rows *sql.Rows
	var err error
	switch {
	case p.Admin:
		rows, err = s.DB.Query(`SELECT id FROM apps`)
	case p.TokenApp != "":
		return []string{p.TokenApp}, nil
	default:
		rows, err = s.DB.Query(`SELECT app_id FROM app_members WHERE username = ?`, p.User)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// ---------- apps ----------

// App is an application that owns namespaces.
type App struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Owner       string `json:"owner"`
	// ClientAuthMode is the app's own client auth mode: off, warn or
	// enforce. ClientAuthEffective is what applies after the server-wide
	// minimum, and ClientAuth is true when that is enforce (the meaning
	// the field had before modes existed; requests may still set it
	// instead of ClientAuthMode).
	ClientAuth          bool   `json:"clientAuth"`
	ClientAuthMode      string `json:"clientAuthMode"`
	ClientAuthEffective string `json:"clientAuthEffective"`
	// AnonymousClients counts live client instances that last called
	// without a valid token.
	AnonymousClients int    `json:"anonymousClients"`
	CreatedAt        string `json:"createdAt"`
	Role             string `json:"role,omitempty"`
	Namespaces       int    `json:"namespaces"`
	// EnvRoles is the caller's role in each environment (GetApp only).
	EnvRoles map[string]string `json:"envRoles,omitempty"`

	clientAuthSet bool // the request body had "clientAuth"
}

// UnmarshalJSON notes whether the body set clientAuth, so that an app
// created without it gets the server's default mode rather than off.
func (a *App) UnmarshalJSON(b []byte) error {
	type plain App
	var probe struct {
		ClientAuth *bool `json:"clientAuth"`
	}
	if err := json.Unmarshal(b, (*plain)(a)); err != nil {
		return err
	}
	if err := json.Unmarshal(b, &probe); err != nil {
		return err
	}
	a.clientAuthSet = probe.ClientAuth != nil
	return nil
}

var appIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_.\-]{1,63}$`)

// Apps lists apps; admins see all apps, others see apps they belong to.
func (s *Service) Apps(p *Principal) ([]App, error) {
	q := `SELECT a.id, a.name, a.description, a.owner, a.client_auth, a.created_at,
	        (SELECT COUNT(*) FROM namespaces n WHERE n.app_id = a.id) FROM apps a`
	var args []any
	if !p.Admin {
		ids, err := s.visibleAppIDs(p)
		if err != nil {
			return nil, err
		}
		if len(ids) == 0 {
			return []App{}, nil
		}
		q += ` WHERE a.id IN (` + placeholders(len(ids)) + `)`
		for _, id := range ids {
			args = append(args, id)
		}
	}
	q += ` ORDER BY a.id`
	rows, err := s.DB.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []App{}
	for rows.Next() {
		var a App
		var mode int
		if err := rows.Scan(&a.ID, &a.Name, &a.Description, &a.Owner, &mode, &a.CreatedAt, &a.Namespaces); err != nil {
			return nil, err
		}
		a.ClientAuthMode = authFromDB(mode)
		s.fillAuth(&a)
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	set := make(map[string]bool, len(out))
	for _, a := range out {
		set[a.ID] = true
	}
	anon := s.anonymousClients(set)
	for i := range out {
		out[i].Role = s.RoleOf(p, out[i].ID)
		out[i].AnonymousClients = anon[out[i].ID]
	}
	return out, nil
}

// GetApp returns one app.
func (s *Service) GetApp(p *Principal, id string) (*App, error) {
	if err := s.need(p, id, RoleViewer); err != nil {
		return nil, err
	}
	var a App
	var mode int
	err := s.DB.QueryRow(`SELECT id, name, description, owner, client_auth, created_at, (SELECT COUNT(*) FROM namespaces WHERE app_id = apps.id) FROM apps WHERE id = ?`, id).
		Scan(&a.ID, &a.Name, &a.Description, &a.Owner, &mode, &a.CreatedAt, &a.Namespaces)
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	a.ClientAuthMode = authFromDB(mode)
	s.fillAuth(&a)
	a.AnonymousClients = s.anonymousClients(map[string]bool{id: true})[id]
	a.Role = s.RoleOf(p, id)
	if a.EnvRoles, err = s.EnvRoles(p, id); err != nil {
		return nil, err
	}
	return &a, nil
}

// CreateApp creates an app with a default cluster in each env and a
// default "application" properties namespace. The creator becomes owner.
func (s *Service) CreateApp(p *Principal, a App) (*App, error) {
	if p.TokenApp != "" {
		return nil, ErrForbidden
	}
	a.ID = strings.TrimSpace(a.ID)
	if !appIDRe.MatchString(a.ID) {
		return nil, bad("AppId 只能包含小写字母、数字和 _ . -，长度 2-64")
	}
	if strings.TrimSpace(a.Name) == "" {
		a.Name = a.ID
	}
	mode, err := s.resolveCreateAuth(a)
	if err != nil {
		return nil, err
	}
	a.ClientAuthMode = mode
	envs, err := s.Envs()
	if err != nil {
		return nil, err
	}
	now := s.ts()
	tx, err := s.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO apps(id, name, description, owner, client_auth, created_at) VALUES(?,?,?,?,?,?)`, a.ID, a.Name, a.Description, p.User, authToDB(mode), now); err != nil {
		if isUnique(err) {
			return nil, conflict("AppId %s 已存在", a.ID)
		}
		return nil, err
	}
	if _, err := tx.Exec(`INSERT INTO app_members(app_id, username, role) VALUES(?,?,?)`, a.ID, p.User, RoleOwner); err != nil {
		return nil, err
	}
	for _, e := range envs {
		if _, err := tx.Exec(`INSERT INTO clusters(app_id, env, name, created_at) VALUES(?,?,'default',?)`, a.ID, e.Name, now); err != nil {
			return nil, err
		}
	}
	if _, err := tx.Exec(`INSERT INTO namespaces(app_id, name, format, description, created_at) VALUES(?, 'application', 'properties', '默认命名空间', ?)`, a.ID, now); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.audit(p, "app.create", Scope{App: a.ID}, map[string]any{"id": a.ID, "name": a.Name, "description": a.Description, "clientAuthMode": mode})
	return s.GetApp(p, a.ID)
}

// UpdateApp changes name, description and client auth. A request that
// sets neither clientAuthMode nor clientAuth keeps the current mode.
func (s *Service) UpdateApp(p *Principal, a App) error {
	if err := s.need(p, a.ID, RoleOwner); err != nil {
		return err
	}
	var cur int
	if err := s.DB.QueryRow(`SELECT client_auth FROM apps WHERE id = ?`, a.ID).Scan(&cur); err != nil {
		if err == sql.ErrNoRows {
			return ErrNotFound
		}
		return err
	}
	old := authFromDB(cur)
	mode := old
	switch {
	case a.ClientAuthMode != "":
		m, err := ParseAuthMode(a.ClientAuthMode)
		if err != nil {
			return err
		}
		mode = m
	case a.clientAuthSet && a.ClientAuth:
		mode = AuthEnforce
	case a.clientAuthSet:
		mode = AuthOff
	}
	if strings.TrimSpace(a.Name) == "" {
		a.Name = a.ID
	}
	_, err := s.DB.Exec(`UPDATE apps SET name = ?, description = ?, client_auth = ? WHERE id = ?`, a.Name, a.Description, authToDB(mode), a.ID)
	if err == nil {
		detail := map[string]any{"name": a.Name, "description": a.Description, "clientAuthMode": mode}
		if mode != old {
			detail["oldClientAuthMode"] = old
		}
		s.audit(p, "app.update", Scope{App: a.ID}, detail)
		s.invalidateApp(a.ID)
	}
	return err
}

// DeleteApp removes an app and everything under it.
func (s *Service) DeleteApp(p *Principal, id string) error {
	if err := s.need(p, id, RoleOwner); err != nil {
		return err
	}
	if p.TokenApp != "" {
		return ErrForbidden
	}
	var users []string
	rows, err := s.DB.Query(`SELECT DISTINCT app_id FROM namespaces WHERE link_app = ? AND app_id <> ? ORDER BY app_id`, id, id)
	if err != nil {
		return err
	}
	for rows.Next() {
		var a string
		rows.Scan(&a)
		users = append(users, a)
	}
	rows.Close()
	if len(users) > 0 {
		return conflict("应用 %s 的公共命名空间还被 %s 关联着，请先取消关联", id, strings.Join(users, "、"))
	}
	if _, err := s.DB.Exec(`DELETE FROM apps WHERE id = ?`, id); err != nil {
		return err
	}
	s.audit(p, "app.delete", Scope{App: id}, nil)
	s.invalidateApp(id)
	return nil
}

// Member is a user's role on an app, with any environment grants.
type Member struct {
	Username string `json:"username"`
	Display  string `json:"display"`
	Role     string `json:"role"`
	// EnvRoles are grants that replace Role in one environment.
	EnvRoles map[string]string `json:"envRoles"`
	// Disabled accounts keep their membership but cannot sign in.
	Disabled bool `json:"disabled,omitempty"`
}

// Members lists app members.
func (s *Service) Members(p *Principal, app string) ([]Member, error) {
	if err := s.need(p, app, RoleViewer); err != nil {
		return nil, err
	}
	rows, err := s.DB.Query(`SELECT m.username, COALESCE(u.display, ''), m.role, COALESCE(u.disabled, 0) FROM app_members m LEFT JOIN users u ON u.username = m.username WHERE m.app_id = ? ORDER BY m.role DESC, m.username`, app)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Member{}
	idx := map[string]int{}
	for rows.Next() {
		m := Member{EnvRoles: map[string]string{}}
		if err := rows.Scan(&m.Username, &m.Display, &m.Role, &m.Disabled); err != nil {
			return nil, err
		}
		idx[m.Username] = len(out)
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	g, err := s.DB.Query(`SELECT username, env, role FROM app_env_members WHERE app_id = ?`, app)
	if err != nil {
		return nil, err
	}
	defer g.Close()
	for g.Next() {
		var u, env, role string
		if err := g.Scan(&u, &env, &role); err != nil {
			return nil, err
		}
		if i, ok := idx[u]; ok {
			out[i].EnvRoles[env] = role
		}
	}
	return out, g.Err()
}

// EnvRoles returns p's role on app in every environment.
func (s *Service) EnvRoles(p *Principal, app string) (map[string]string, error) {
	if err := s.need(p, app, RoleViewer); err != nil {
		return nil, err
	}
	envs, err := s.Envs()
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, e := range envs {
		out[e.Name] = s.RoleIn(p, app, e.Name)
	}
	return out, nil
}

// SetEnvMember grants a member a role in one environment, replacing their
// app role there (owners only). role "" removes the grant. Granting editor
// on a protected environment is how a non-owner gets to change it.
func (s *Service) SetEnvMember(p *Principal, app, env, username, role string) error {
	if err := s.need(p, app, RoleOwner); err != nil {
		return err
	}
	if p.TokenApp != "" {
		return ErrForbidden
	}
	if !s.envExists(env) {
		return bad("环境 %s 不存在", env)
	}
	var cur string
	if err := s.DB.QueryRow(`SELECT role FROM app_members WHERE app_id = ? AND username = ?`, app, username).Scan(&cur); err == sql.ErrNoRows {
		return bad("%s 还不是应用成员，请先添加为成员", username)
	} else if err != nil {
		return err
	}
	if role == "" {
		if _, err := s.DB.Exec(`DELETE FROM app_env_members WHERE app_id = ? AND env = ? AND username = ?`, app, env, username); err != nil {
			return err
		}
		s.audit(p, "member.env_remove", Scope{App: app, Env: env}, map[string]string{"username": username})
		return nil
	}
	if role != RoleEditor && role != RoleViewer {
		return bad("环境权限只能是 editor 或 viewer")
	}
	if cur == RoleOwner {
		return bad("%s 是负责人，在所有环境都有完整权限，不需要单独授权", username)
	}
	if _, err := s.DB.Exec(`INSERT INTO app_env_members(app_id, env, username, role) VALUES(?,?,?,?) ON CONFLICT(app_id, env, username) DO UPDATE SET role = excluded.role`, app, env, username, role); err != nil {
		return err
	}
	s.audit(p, "member.env_set", Scope{App: app, Env: env}, map[string]string{"username": username, "role": role})
	return nil
}

// SetMember adds or changes a member; role "" removes them.
func (s *Service) SetMember(p *Principal, app, username, role string) error {
	if err := s.need(p, app, RoleOwner); err != nil {
		return err
	}
	if role == "" {
		var owners int
		_ = s.DB.QueryRow(`SELECT COUNT(*) FROM app_members WHERE app_id = ? AND role = 'owner' AND username != ?`, app, username).Scan(&owners)
		if owners == 0 {
			return conflict("应用至少需要一位负责人")
		}
		if _, err := s.DB.Exec(`DELETE FROM app_env_members WHERE app_id = ? AND username = ?`, app, username); err != nil {
			return err
		}
		_, err := s.DB.Exec(`DELETE FROM app_members WHERE app_id = ? AND username = ?`, app, username)
		if err == nil {
			s.audit(p, "member.remove", Scope{App: app}, map[string]string{"username": username})
		}
		return err
	}
	if _, ok := roleRank[role]; !ok || role == "" {
		return bad("角色只能是 owner、editor 或 viewer")
	}
	var n int
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM users WHERE username = ? AND deleted_at = ''`, username).Scan(&n)
	if n == 0 {
		return bad("用户 %s 不存在", username)
	}
	if role != RoleOwner {
		var owners int
		_ = s.DB.QueryRow(`SELECT COUNT(*) FROM app_members WHERE app_id = ? AND role = 'owner' AND username != ?`, app, username).Scan(&owners)
		if owners == 0 {
			return conflict("应用至少需要一位负责人")
		}
	}
	_, err := s.DB.Exec(`INSERT INTO app_members(app_id, username, role) VALUES(?,?,?) ON CONFLICT(app_id, username) DO UPDATE SET role = excluded.role, source = ''`, app, username, role)
	if err == nil {
		s.audit(p, "member.set", Scope{App: app}, map[string]string{"username": username, "role": role})
	}
	return err
}

// ---------- clusters ----------

// Clusters lists clusters of an app in an env.
func (s *Service) Clusters(p *Principal, app, env string) ([]string, error) {
	if err := s.need(p, app, RoleViewer); err != nil {
		return nil, err
	}
	if err := s.needEnv(p, env); err != nil {
		return nil, err
	}
	rows, err := s.DB.Query(`SELECT name FROM clusters WHERE app_id = ? AND env = ? ORDER BY CASE WHEN name = 'default' THEN 0 ELSE 1 END, name`, app, env)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// CreateCluster adds a cluster (e.g. a data center) in one env.
func (s *Service) CreateCluster(p *Principal, app, env, name string) error {
	if err := s.need(p, app, RoleOwner); err != nil {
		return err
	}
	if !s.envExists(env) {
		return bad("环境 %s 不存在", env)
	}
	if !nameRe.MatchString(name) {
		return bad("集群名不合法")
	}
	_, err := s.DB.Exec(`INSERT INTO clusters(app_id, env, name, created_at) VALUES(?,?,?,?)`, app, env, name, s.ts())
	if isUnique(err) {
		return conflict("集群 %s 已存在", name)
	}
	if err == nil {
		s.audit(p, "cluster.create", Scope{App: app, Env: env, Cluster: name}, nil)
	}
	return err
}

// ---------- namespaces ----------

// Namespace is a named configuration file of an app.
type Namespace struct {
	App             string `json:"app"`
	Name            string `json:"name"`
	Format          string `json:"format"`
	Description     string `json:"description"`
	Schema          string `json:"schema"`
	RequireApproval bool   `json:"requireApproval"`
	CreatedAt       string `json:"createdAt"`
	// Public namespaces can be associated by other apps.
	Public bool `json:"public"`
	// LinkApp is set on an association: the app that owns the public
	// namespace this one inherits from. The association's own drafts and
	// releases are the per-app override layer.
	LinkApp string `json:"linkApp,omitempty"`
}

const nsCols = `app_id, name, format, description, schema, require_approval, created_at, public, link_app`

func scanNamespace(sc interface{ Scan(...any) error }) (*Namespace, error) {
	var n Namespace
	err := sc.Scan(&n.App, &n.Name, &n.Format, &n.Description, &n.Schema, &n.RequireApproval, &n.CreatedAt, &n.Public, &n.LinkApp)
	return &n, err
}

// Namespaces lists namespaces of an app.
func (s *Service) Namespaces(p *Principal, app string) ([]Namespace, error) {
	if err := s.need(p, app, RoleViewer); err != nil {
		return nil, err
	}
	rows, err := s.DB.Query(`SELECT `+nsCols+` FROM namespaces WHERE app_id = ? ORDER BY CASE WHEN name = 'application' THEN 0 ELSE 1 END, name`, app)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Namespace{}
	for rows.Next() {
		n, err := scanNamespace(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *n)
	}
	return out, rows.Err()
}

func (s *Service) namespace(app, name string) (*Namespace, error) {
	return s.namespaceQ(s.DB, app, name)
}

func (s *Service) namespaceQ(q queryer, app, name string) (*Namespace, error) {
	n, err := scanNamespace(q.QueryRow(`SELECT `+nsCols+` FROM namespaces WHERE app_id = ? AND name = ?`, app, name))
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return n, nil
}

var nsRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.\-]{0,127}$`)

// CreateNamespace adds a namespace to an app.
func (s *Service) CreateNamespace(p *Principal, n Namespace) error {
	if err := s.need(p, n.App, RoleOwner); err != nil {
		return err
	}
	if !nsRe.MatchString(n.Name) {
		return bad("命名空间名只能包含字母、数字和 _ . -")
	}
	if n.Format == "" {
		n.Format = formats.Properties
	}
	if !formats.Valid(n.Format) {
		return bad("不支持的格式 %s", n.Format)
	}
	if err := formats.CheckSchema(n.Format, n.Schema); err != nil {
		return bad("%v", err)
	}
	n.LinkApp = ""
	if n.Public {
		if err := s.checkPublicName(s.DB, n.App, n.Name); err != nil {
			return err
		}
	}
	_, err := s.DB.Exec(`INSERT INTO namespaces(app_id, name, format, description, schema, require_approval, created_at, public) VALUES(?,?,?,?,?,?,?,?)`,
		n.App, n.Name, n.Format, n.Description, n.Schema, n.RequireApproval, s.ts(), n.Public)
	if isUnique(err) {
		return conflict("命名空间 %s 已存在", n.Name)
	}
	if err == nil {
		s.audit(p, "namespace.create", Scope{App: n.App, NS: n.Name}, n)
	}
	return err
}

// UpdateNamespace changes description, schema, the approval switch and
// whether the namespace is public. The format cannot change once created.
func (s *Service) UpdateNamespace(p *Principal, n Namespace) error {
	if err := s.need(p, n.App, RoleOwner); err != nil {
		return err
	}
	cur, err := s.namespace(n.App, n.Name)
	if err != nil {
		return err
	}
	if err := formats.CheckSchema(cur.Format, n.Schema); err != nil {
		return bad("%v", err)
	}
	if n.Public != cur.Public {
		if cur.LinkApp != "" {
			return bad("关联的公共命名空间不能再设为公共")
		}
		if n.Public {
			if err := s.checkPublicName(s.DB, n.App, n.Name); err != nil {
				return err
			}
		} else if users, err := s.linkedApps(n.App, n.Name); err != nil {
			return err
		} else if len(users) > 0 {
			return conflict("还有 %d 个应用关联了这个公共命名空间（%s），请先让它们取消关联", len(users), strings.Join(users, "、"))
		}
	}
	_, err = s.DB.Exec(`UPDATE namespaces SET description = ?, schema = ?, require_approval = ?, public = ? WHERE app_id = ? AND name = ?`,
		n.Description, n.Schema, n.RequireApproval, n.Public, n.App, n.Name)
	if err != nil {
		return err
	}
	s.audit(p, "namespace.update", Scope{App: n.App, NS: n.Name}, map[string]any{"description": n.Description, "schema": n.Schema, "requireApproval": n.RequireApproval, "public": n.Public})
	return nil
}

// DeleteNamespace removes a namespace and all its drafts and releases.
func (s *Service) DeleteNamespace(p *Principal, app, name string) error {
	if err := s.need(p, app, RoleOwner); err != nil {
		return err
	}
	cur, err := s.namespace(app, name)
	if err != nil {
		return err
	}
	if cur.Public {
		if users, err := s.linkedApps(app, name); err != nil {
			return err
		} else if len(users) > 0 {
			return conflict("还有 %d 个应用关联了这个公共命名空间（%s），请先让它们取消关联", len(users), strings.Join(users, "、"))
		}
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, t := range []string{"items", "heads", "grays", "change_requests", "releases", "schedules", "rollouts", "metric_gates", "gate_alerts", "release_tags", "secret_expiry"} {
		if _, err := tx.Exec(`DELETE FROM `+t+` WHERE app_id = ? AND ns = ?`, app, name); err != nil {
			return err
		}
	}
	res, err := tx.Exec(`DELETE FROM namespaces WHERE app_id = ? AND name = ?`, app, name)
	if err != nil {
		return err
	}
	if c, _ := res.RowsAffected(); c == 0 {
		return ErrNotFound
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	action := "namespace.delete"
	if cur.LinkApp != "" {
		action = "namespace.unlink"
	}
	s.audit(p, action, Scope{App: app, NS: name}, nil)
	s.invalidateApp(app)
	s.notifyNamespace(app, name)
	return nil
}

// Overview is the dashboard summary.
type Overview struct {
	Apps            int `json:"apps"`
	Namespaces      int `json:"namespaces"`
	ReleasesToday   int `json:"releasesToday"`
	OpenRequests    int `json:"openRequests"`
	ActiveGrays     int `json:"activeGrays"`
	OnlineInstances int `json:"onlineInstances"`
	Watchers        int `json:"watchers"`
	// Client auth: the server-wide policy, how many visible apps do not
	// enforce it yet, and how many live instances call without a token.
	ClientAuth         AuthPolicy `json:"clientAuth"`
	AppsWithoutAuth    int        `json:"appsWithoutAuth"`
	AnonymousInstances int        `json:"anonymousInstances"`
}

// Overview counts things visible to p.
func (s *Service) Overview(p *Principal) (*Overview, error) {
	ids, err := s.visibleAppIDs(p)
	if err != nil {
		return nil, err
	}
	o := &Overview{Apps: len(ids), Watchers: s.Hub.Count(), ClientAuth: s.authPolicy}
	if len(ids) == 0 {
		return o, nil
	}
	in := placeholders(len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	day := s.now().UTC().Truncate(24 * time.Hour).Format(time.RFC3339Nano)
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM namespaces WHERE app_id IN (`+in+`)`, args...).Scan(&o.Namespaces)
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM releases WHERE created_at >= ? AND app_id IN (`+in+`)`, append([]any{day}, args...)...).Scan(&o.ReleasesToday)
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM change_requests WHERE status = 'open' AND app_id IN (`+in+`)`, args...).Scan(&o.OpenRequests)
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM grays WHERE status = 'active' AND app_id IN (`+in+`)`, args...).Scan(&o.ActiveGrays)
	set := map[string]bool{}
	for _, id := range ids {
		set[id] = true
	}
	o.OnlineInstances = s.countOnline(set)
	for _, n := range s.anonymousClients(set) {
		o.AnonymousInstances += n
	}
	if rows, err := s.DB.Query(`SELECT client_auth FROM apps WHERE id IN (`+in+`)`, args...); err == nil {
		for rows.Next() {
			var m int
			if rows.Scan(&m) == nil && s.effectiveAuth(authFromDB(m)) != AuthEnforce {
				o.AppsWithoutAuth++
			}
		}
		rows.Close()
	}
	return o, nil
}

// Close stops background workers.
func (s *Service) Close(ctx context.Context) {
	s.closeOnce.Do(func() {
		s.StopScheduler()
		s.stopWebhooks()
		s.stopKeyring()
		if s.cl != nil {
			s.cl.close()
		}
	})
}

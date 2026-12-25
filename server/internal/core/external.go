package core

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"sort"

	"github.com/Chenfyuan/dbollo/server/internal/secure"
)

// MemberSourceSSO marks an app role granted by single sign-on group rules.
// Such roles follow the groups on every sign-in; roles set in the console
// (source "") are never touched by sign-in.
const MemberSourceSSO = "sso"

// ExternalAccount is a person vouched for by a single sign-on provider.
type ExternalAccount struct {
	Username   string
	Display    string
	Source     string // provider id; the account belongs to the one that created it
	AutoCreate bool   // create the user when missing
	LinkLocal  bool   // may sign in to an existing password account of the same name
	// LinkSources are other providers whose accounts of the same name this
	// sign-in may use; by default an account only takes sign-ins from the
	// provider it belongs to.
	LinkSources []string
	Admin       *bool // nil leaves the admin flag alone
	Roles       []ExternalRole
}

// ExternalRole is a role on an app; App "*" means every app.
type ExternalRole struct{ App, Role string }

// ExternalLogin signs in a single sign-on user: it creates the account on
// first use, refreshes the display name and admin flag, and syncs the app
// roles granted by group rules.
func (s *Service) ExternalLogin(a ExternalAccount) (*Principal, error) {
	if !userNameRe.MatchString(a.Username) {
		return nil, bad("用户名 %q 不合法", a.Username)
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var display, source, deletedAt string
	var admin, disabled bool
	err = tx.QueryRow(`SELECT display, is_admin, source, disabled, deleted_at FROM users WHERE username = ?`, a.Username).Scan(&display, &admin, &source, &disabled, &deletedAt)
	created := false
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if !a.AutoCreate {
			return nil, &ForbiddenError{Msg: fmt.Sprintf("账号 %s 还没有在 Dbollo 开通，请联系管理员", a.Username)}
		}
		admin = a.Admin != nil && *a.Admin
		display, source = a.Display, a.Source
		// no password: the hash can never match, and it seeds the session
		// stamp so an account recreated later does not inherit sessions
		if _, err := tx.Exec(`INSERT INTO users(username, display, password_hash, is_admin, created_at, source) VALUES(?,?,?,?,?,?)`,
			a.Username, display, "!sso:"+secure.RandomHex(16), admin, s.ts(), source); err != nil {
			if isUnique(err) {
				return nil, conflict("用户 %s 正在被创建，请重试", a.Username)
			}
			return nil, err
		}
		created = true
	case err != nil:
		return nil, err
	case deletedAt != "":
		// a deleted account stays deleted: single sign-on must not bring it back
		return nil, &ForbiddenError{Msg: fmt.Sprintf("账号 %s 已被删除，请联系管理员", a.Username)}
	case disabled:
		return nil, &ForbiddenError{Msg: fmt.Sprintf("账号 %s 已停用，请联系管理员", a.Username)}
	case source == "" && !a.LinkLocal:
		return nil, &ForbiddenError{Msg: fmt.Sprintf("用户名 %s 已被 Dbollo 本地账号占用，请联系管理员处理（可开启 linkLocalUsers 让两者合并）", a.Username)}
	case source != "" && source != a.Source && !slices.Contains(a.LinkSources, source):
		// the same name in another identity system is not the same person
		return nil, &ForbiddenError{Msg: fmt.Sprintf("账号 %s 属于身份源 %s，不能用 %s 登录，请联系管理员（确认是同一个人时，可在 %s 上配置 linkProviders: [%s]）", a.Username, source, a.Source, a.Source, source)}
	default:
		// a password account keeps its admin flag: group rules must not
		// demote the emergency admin
		if source != "" && a.Admin != nil && *a.Admin != admin {
			admin = *a.Admin
			if _, err := tx.Exec(`UPDATE users SET is_admin = ? WHERE username = ?`, admin, a.Username); err != nil {
				return nil, err
			}
		}
		if source != "" && a.Display != "" && a.Display != display {
			display = a.Display
			if _, err := tx.Exec(`UPDATE users SET display = ? WHERE username = ?`, display, a.Username); err != nil {
				return nil, err
			}
		}
	}
	changes, err := s.syncSSORoles(tx, a.Username, a.Roles)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	p := &Principal{User: a.Username, Display: display, Admin: admin, Source: source}
	if created {
		s.audit(p, "user.sso_create", Scope{}, map[string]any{"provider": a.Source, "admin": admin})
	}
	for _, c := range changes {
		s.audit(p, "member.sso_sync", Scope{App: c.app}, map[string]string{"username": a.Username, "from": c.from, "role": c.to, "provider": a.Source})
	}
	return p, nil
}

type roleChange struct{ app, from, to string }

// syncSSORoles makes the user's sso-granted roles match want. Roles set in
// the console stay as they are, and no app is left without an owner.
func (s *Service) syncSSORoles(tx *Tx, user string, want []ExternalRole) ([]roleChange, error) {
	desired := map[string]string{}
	var all string
	for _, r := range want {
		if r.App == "*" {
			if roleRank[r.Role] > roleRank[all] {
				all = r.Role
			}
			continue
		}
		if roleRank[r.Role] > roleRank[desired[r.App]] {
			desired[r.App] = r.Role
		}
	}
	rows, err := tx.Query(`SELECT id FROM apps`)
	if err != nil {
		return nil, err
	}
	apps := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		apps[id] = true
		if all != "" && roleRank[all] > roleRank[desired[id]] {
			desired[id] = all
		}
	}
	rows.Close()
	for app := range desired {
		if !apps[app] {
			delete(desired, app) // rule for an app that does not exist (yet)
		}
	}
	type cur struct{ role, source string }
	have := map[string]cur{}
	rows, err = tx.Query(`SELECT app_id, role, source FROM app_members WHERE username = ?`, user)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var app string
		var c cur
		if err := rows.Scan(&app, &c.role, &c.source); err != nil {
			rows.Close()
			return nil, err
		}
		have[app] = c
	}
	rows.Close()
	lastOwner := func(app string) (bool, error) {
		var n int
		err := tx.QueryRow(`SELECT COUNT(*) FROM app_members WHERE app_id = ? AND role = 'owner' AND username != ?`, app, user).Scan(&n)
		return n == 0, err
	}
	var out []roleChange
	keys := make([]string, 0, len(have)+len(desired))
	for k := range have {
		keys = append(keys, k)
	}
	for k := range desired {
		if _, ok := have[k]; !ok {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, app := range keys {
		h, had := have[app]
		w := desired[app]
		switch {
		case had && h.source != MemberSourceSSO:
			// set by hand in the console: leave it
		case !had && w != "":
			if _, err := tx.Exec(`INSERT INTO app_members(app_id, username, role, source) VALUES(?,?,?,?)`, app, user, w, MemberSourceSSO); err != nil {
				return nil, err
			}
			out = append(out, roleChange{app, "", w})
		case had && w == h.role:
		case had:
			if h.role == RoleOwner {
				if last, err := lastOwner(app); err != nil {
					return nil, err
				} else if last {
					continue
				}
			}
			if w == "" {
				if _, err = tx.Exec(`DELETE FROM app_env_members WHERE app_id = ? AND username = ?`, app, user); err != nil {
					return nil, err
				}
				_, err = tx.Exec(`DELETE FROM app_members WHERE app_id = ? AND username = ?`, app, user)
			} else {
				_, err = tx.Exec(`UPDATE app_members SET role = ? WHERE app_id = ? AND username = ?`, w, app, user)
			}
			if err != nil {
				return nil, err
			}
			out = append(out, roleChange{app, h.role, w})
		}
	}
	return out, nil
}

// ForbiddenError is a refusal with a reason the user can act on.
type ForbiddenError struct{ Msg string }

func (e *ForbiddenError) Error() string   { return e.Msg }
func (e *ForbiddenError) Is(t error) bool { return t == ErrForbidden }

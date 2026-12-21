package core

import (
	"crypto/rand"
	"database/sql"
	"fmt"
	"log"
	"math/big"
	"strconv"
	"strings"
	"time"

	"github.com/Chenfyuan/dbollo/server/internal/secure"
)

// Account management: disabling, deleting, password resets by an admin and
// locking an account after repeated wrong passwords.
//
// A deleted user keeps its row (marked deleted, with no usable password)
// so that the name in audit entries, releases and approvals keeps pointing
// at one person: the name cannot be given to someone else, and a single
// sign-on login cannot quietly bring the account back.

// Defaults for the login lockout; DBOLLO_LOGIN_MAX_FAILURES and
// DBOLLO_LOGIN_LOCK_MINUTES change them (0 failures turns locking off).
const (
	defaultLoginMaxFailures = 5
	defaultLoginLockout     = 15 * time.Minute
)

// DefaultAdminPassword is what versions before 1.3 gave the first admin.
// It is now used only with -demo; a server that still has it asks the
// admin to change it at the next sign-in.
const DefaultAdminPassword = "admin123"

// LoginError is a refused sign-in. errors.Is(err, ErrForbidden) holds.
type LoginError struct {
	Msg        string
	RetryAfter time.Duration // set when the account is locked
}

func (e *LoginError) Error() string        { return e.Msg }
func (e *LoginError) Is(target error) bool { return target == ErrForbidden }

var errBadLogin = &LoginError{Msg: "用户名或密码不正确"}

// a bcrypt hash of a random password nobody knows: wrong user names take
// as long as wrong passwords, and a deleted user's hash can never match
var unusableHash = func() string {
	h, err := secure.HashPassword(secure.RandomHex(24))
	if err != nil {
		panic(err)
	}
	return h
}()

type userRow struct {
	Username, Display, Hash string
	Source                  string // single sign-on provider id; "" for a password account
	Admin, Disabled         bool
	DeletedAt               string
	FailedLogins            int
	LockedUntil             int64
	MustChange              bool
	LastLoginAt, CreatedAt  string
}

const userCols = `username, display, password_hash, source, is_admin, disabled, deleted_at, failed_logins, locked_until, must_change_password, last_login_at, created_at`

func scanUser(row interface{ Scan(...any) error }) (*userRow, error) {
	var u userRow
	err := row.Scan(&u.Username, &u.Display, &u.Hash, &u.Source, &u.Admin, &u.Disabled, &u.DeletedAt, &u.FailedLogins, &u.LockedUntil, &u.MustChange, &u.LastLoginAt, &u.CreatedAt)
	if err != nil {
		return nil, err
	}
	return &u, nil
}

func (s *Service) userRow(q queryer, name string) (*userRow, error) {
	u, err := scanUser(q.QueryRow(`SELECT `+userCols+` FROM users WHERE username = ?`, name))
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	return u, err
}

func (u *userRow) principal() *Principal {
	return &Principal{User: u.Username, Display: u.Display, Admin: u.Admin, Source: u.Source, MustChangePassword: u.MustChange}
}

// active is false for disabled and deleted users.
func (u *userRow) active() bool { return !u.Disabled && u.DeletedAt == "" }

func (s *Service) loginLimits() (int, time.Duration) {
	n, lock := defaultLoginMaxFailures, defaultLoginLockout
	if v := strings.TrimSpace(getenv("DBOLLO_LOGIN_MAX_FAILURES")); v != "" {
		if x, err := strconv.Atoi(v); err == nil && x >= 0 {
			n = x
		}
	}
	if v := strings.TrimSpace(getenv("DBOLLO_LOGIN_LOCK_MINUTES")); v != "" {
		if x, err := strconv.Atoi(v); err == nil && x > 0 {
			lock = time.Duration(x) * time.Minute
		}
	}
	if s.opt.LoginMaxFailures != 0 {
		n = max(s.opt.LoginMaxFailures, 0)
	}
	if s.opt.LoginLockout > 0 {
		lock = s.opt.LoginLockout
	}
	return n, lock
}

func lockedMsg(d time.Duration) string {
	m := int((d + time.Minute - time.Second) / time.Minute)
	return fmt.Sprintf("密码连续输错次数过多，账号已临时锁定，请 %d 分钟后再试，或请管理员解锁", max(m, 1))
}

// Login checks credentials. After too many wrong passwords in a row the
// account is locked for a while; the count lives in the database, so it
// holds across replicas.
func (s *Service) Login(username, password string) (*Principal, error) {
	u, err := s.userRow(s.DB, username)
	if err != nil || u.DeletedAt != "" {
		secure.CheckPassword(unusableHash, password)
		if err != nil && err != ErrNotFound {
			return nil, err
		}
		return nil, errBadLogin
	}
	now := s.now()
	if u.LockedUntil > now.Unix() {
		left := time.Unix(u.LockedUntil, 0).Sub(now)
		return nil, &LoginError{Msg: lockedMsg(left), RetryAfter: left}
	}
	if !secure.CheckPassword(u.Hash, password) {
		return nil, s.loginFailed(u)
	}
	if u.Disabled {
		return nil, &LoginError{Msg: "账号已停用，请联系管理员"}
	}
	if _, err := s.DB.Exec(`UPDATE users SET failed_logins = 0, locked_until = 0, last_login_at = ? WHERE username = ?`, s.ts(), username); err != nil {
		return nil, err
	}
	return u.principal(), nil
}

func (s *Service) loginFailed(u *userRow) error {
	maxFail, lock := s.loginLimits()
	if maxFail == 0 {
		return errBadLogin
	}
	if _, err := s.DB.Exec(`UPDATE users SET failed_logins = failed_logins + 1 WHERE username = ?`, u.Username); err != nil {
		return err
	}
	var n int
	if err := s.DB.QueryRow(`SELECT failed_logins FROM users WHERE username = ?`, u.Username).Scan(&n); err != nil {
		return err
	}
	if n < maxFail {
		return errBadLogin
	}
	until := s.now().Add(lock)
	if _, err := s.DB.Exec(`UPDATE users SET failed_logins = 0, locked_until = ? WHERE username = ?`, until.Unix(), u.Username); err != nil {
		return err
	}
	s.audit(&Principal{User: "system"}, "user.lock", Scope{}, map[string]any{"username": u.Username, "failures": n, "until": until.UTC().Format(time.RFC3339)})
	return &LoginError{Msg: fmt.Sprintf("密码连续输错 %d 次，账号已临时锁定 %d 分钟", n, int(lock/time.Minute)), RetryAfter: lock}
}

// LoadUser builds a principal for an active user.
func (s *Service) LoadUser(username string) (*Principal, error) {
	u, err := s.userRow(s.DB, username)
	if err != nil || !u.active() {
		return nil, ErrForbidden
	}
	return u.principal(), nil
}

// ---------- listing ----------

// User is a console account.
type User struct {
	Username           string `json:"username"`
	Display            string `json:"display"`
	Admin              bool   `json:"admin"`
	Source             string `json:"source,omitempty"` // single sign-on provider id; "" for a password account
	CreatedAt          string `json:"createdAt"`
	Disabled           bool   `json:"disabled,omitempty"`
	Locked             bool   `json:"locked,omitempty"`
	LockedUntil        string `json:"lockedUntil,omitempty"`
	MustChangePassword bool   `json:"mustChangePassword,omitempty"`
	LastLoginAt        string `json:"lastLoginAt,omitempty"`
}

// Users lists accounts. Any signed-in user may list active accounts (to
// add members); admins also see disabled ones and the account state.
// Deleted accounts are never listed.
func (s *Service) Users(p *Principal) ([]User, error) {
	rows, err := s.DB.Query(`SELECT ` + userCols + ` FROM users WHERE deleted_at = '' ORDER BY username`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	now := s.now().Unix()
	out := []User{}
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		x := User{Username: u.Username, Display: u.Display, Admin: u.Admin, Source: u.Source, CreatedAt: u.CreatedAt}
		if p == nil || !p.Admin {
			if u.Disabled {
				continue
			}
		} else {
			x.Disabled = u.Disabled
			x.MustChangePassword = u.MustChange
			x.LastLoginAt = u.LastLoginAt
			if u.LockedUntil > now {
				x.Locked = true
				x.LockedUntil = time.Unix(u.LockedUntil, 0).UTC().Format(time.RFC3339)
			}
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// ---------- creating ----------

// NewUserInput is the body for creating a user.
type NewUserInput struct {
	Username string `json:"username"`
	Display  string `json:"display"`
	Password string `json:"password"` // empty: generate one
	Admin    bool   `json:"admin"`
	// MustChangePassword makes the user pick a new password at first sign-in.
	MustChangePassword bool `json:"mustChangePassword"`
}

// CreateUser adds a user (admin only).
func (s *Service) CreateUser(p *Principal, username, display, password string, admin bool) error {
	_, err := s.CreateUserWith(p, NewUserInput{Username: username, Display: display, Password: password, Admin: admin})
	return err
}

// CreateUserWith adds a user (admin only). When no password is given one
// is generated and returned; otherwise the result is "".
func (s *Service) CreateUserWith(p *Principal, in NewUserInput) (string, error) {
	if !p.Admin {
		return "", ErrForbidden
	}
	if !nameRe.MatchString(in.Username) {
		return "", bad("用户名只能包含字母、数字和 _ . -")
	}
	generated := ""
	if in.Password == "" {
		in.Password = RandomPassword()
		generated = in.Password
		in.MustChangePassword = true
	}
	if err := checkPassword(in.Username, in.Password); err != nil {
		return "", err
	}
	if old, err := s.userRow(s.DB, in.Username); err == nil {
		if old.DeletedAt != "" {
			return "", conflict("用户名 %s 属于一个已删除的账号，为了审计和发布记录不混淆，不能再给别人使用", in.Username)
		}
		return "", conflict("用户 %s 已存在", in.Username)
	}
	h, err := secure.HashPassword(in.Password)
	if err != nil {
		return "", err
	}
	if _, err := s.DB.Exec(`INSERT INTO users(username, display, password_hash, is_admin, created_at, must_change_password) VALUES(?,?,?,?,?,?)`,
		in.Username, in.Display, h, in.Admin, s.ts(), in.MustChangePassword); err != nil {
		if isUnique(err) {
			return "", conflict("用户 %s 已存在", in.Username)
		}
		return "", err
	}
	s.audit(p, "user.create", Scope{}, map[string]any{"username": in.Username, "admin": in.Admin, "mustChangePassword": in.MustChangePassword})
	return generated, nil
}

// RandomPassword returns a 16 character password without look-alike
// characters.
func RandomPassword() string {
	const alphabet = "abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	for {
		b := make([]byte, 16)
		for i := range b {
			n, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
			if err != nil {
				panic(err)
			}
			b[i] = alphabet[n.Int64()]
		}
		pw := string(b)
		// at least one lower case letter, upper case letter and digit
		if strings.ContainsAny(pw, "abcdefghijkmnpqrstuvwxyz") && strings.ContainsAny(pw, "ABCDEFGHJKLMNPQRSTUVWXYZ") && strings.ContainsAny(pw, "23456789") {
			return pw
		}
	}
}

// ---------- admin actions ----------

// target loads an account an admin is about to change. Admins cannot use
// these actions on themselves: that is what the account page is for, and
// it keeps an admin from locking themselves out.
func (s *Service) target(p *Principal, username string) (*userRow, error) {
	if !p.Admin || p.TokenApp != "" {
		return nil, ErrForbidden
	}
	u, err := s.userRow(s.DB, username)
	if err != nil {
		return nil, err
	}
	if u.DeletedAt != "" {
		return nil, ErrNotFound
	}
	if username == p.User {
		return nil, bad("不能对自己的账号做这个操作")
	}
	return u, nil
}

// otherActiveAdmins counts active admins other than username.
func (s *Service) otherActiveAdmins(q queryer, username string) (int, error) {
	var n int
	err := q.QueryRow(`SELECT COUNT(*) FROM users WHERE is_admin = 1 AND disabled = 0 AND deleted_at = '' AND username != ?`, username).Scan(&n)
	return n, err
}

// SetUserDisabled disables or re-enables an account (admin only). A
// disabled user cannot sign in, and their open console sessions stop
// working at once on every replica. Memberships are kept, so enabling the
// account restores what the user could do before.
func (s *Service) SetUserDisabled(p *Principal, username string, disabled bool) error {
	u, err := s.target(p, username)
	if err != nil {
		return err
	}
	if u.Disabled == disabled {
		return nil
	}
	if disabled && u.Admin {
		if n, err := s.otherActiveAdmins(s.DB, username); err != nil {
			return err
		} else if n == 0 {
			return conflict("%s 是最后一个可用的管理员，不能停用", username)
		}
	}
	if _, err := s.DB.Exec(`UPDATE users SET disabled = ? WHERE username = ?`, disabled, username); err != nil {
		return err
	}
	action := "user.enable"
	if disabled {
		action = "user.disable"
	}
	s.audit(p, action, Scope{}, map[string]string{"username": username})
	return nil
}

// DeleteUser deletes an account (admin only). The user can no longer sign
// in, loses every app membership and environment grant, and the name stays
// reserved: audit entries, releases and approvals keep showing it. A user
// who is the only owner of an app must hand the app over first.
func (s *Service) DeleteUser(p *Principal, username string) error {
	u, err := s.target(p, username)
	if err != nil {
		return err
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if u.Admin {
		if n, err := s.otherActiveAdmins(tx, username); err != nil {
			return err
		} else if n == 0 {
			return conflict("%s 是最后一个可用的管理员，不能删除", username)
		}
	}
	rows, err := tx.Query(`SELECT m.app_id FROM app_members m WHERE m.username = ? AND m.role = 'owner'
		AND NOT EXISTS (SELECT 1 FROM app_members o WHERE o.app_id = m.app_id AND o.role = 'owner' AND o.username != m.username) ORDER BY m.app_id`, username)
	if err != nil {
		return err
	}
	var sole []string
	for rows.Next() {
		var a string
		if err := rows.Scan(&a); err != nil {
			rows.Close()
			return err
		}
		sole = append(sole, a)
	}
	rows.Close()
	if len(sole) > 0 {
		return conflict("%s 是应用 %s 唯一的负责人，请先在这些应用里指定新的负责人再删除", username, strings.Join(sole, "、"))
	}
	var apps []string
	if rows, err = tx.Query(`SELECT app_id FROM app_members WHERE username = ? ORDER BY app_id`, username); err != nil {
		return err
	}
	for rows.Next() {
		var a string
		if err := rows.Scan(&a); err != nil {
			rows.Close()
			return err
		}
		apps = append(apps, a)
	}
	rows.Close()
	if _, err := tx.Exec(`DELETE FROM app_env_members WHERE username = ?`, username); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM app_members WHERE username = ?`, username); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE users SET deleted_at = ?, disabled = 1, is_admin = 0, password_hash = ?, failed_logins = 0, locked_until = 0, must_change_password = 0 WHERE username = ?`,
		s.ts(), unusableHash, username); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if apps == nil {
		apps = []string{}
	}
	s.audit(p, "user.delete", Scope{}, map[string]any{"username": username, "apps": apps})
	return nil
}

// ResetPasswordInput is the body for an admin password reset.
type ResetPasswordInput struct {
	Password string `json:"password"` // empty: generate one
	// MustChangePassword makes the user pick their own password at the
	// next sign-in (the default in the console).
	MustChangePassword bool `json:"mustChangePassword"`
}

// ResetPassword sets a user's password (admin only) and unlocks the
// account. Every console session of the user ends. A generated password is
// returned so the admin can hand it over; it is not stored anywhere else.
func (s *Service) ResetPassword(p *Principal, username string, in ResetPasswordInput) (string, error) {
	u, err := s.target(p, username)
	if err != nil {
		return "", err
	}
	if u.Source != "" {
		return "", bad("%s 通过单点登录（%s）登录，密码在公司的身份系统里管理", username, u.Source)
	}
	generated := ""
	if in.Password == "" {
		in.Password = RandomPassword()
		generated = in.Password
	}
	if err := checkPassword(username, in.Password); err != nil {
		return "", err
	}
	h, err := secure.HashPassword(in.Password)
	if err != nil {
		return "", err
	}
	if _, err := s.DB.Exec(`UPDATE users SET password_hash = ?, failed_logins = 0, locked_until = 0, must_change_password = ? WHERE username = ?`,
		h, in.MustChangePassword, username); err != nil {
		return "", err
	}
	s.audit(p, "user.reset_password", Scope{}, map[string]any{"username": username, "mustChangePassword": in.MustChangePassword})
	return generated, nil
}

// UnlockUser clears a lock left by wrong passwords (admin only).
func (s *Service) UnlockUser(p *Principal, username string) error {
	if _, err := s.target(p, username); err != nil {
		return err
	}
	if _, err := s.DB.Exec(`UPDATE users SET failed_logins = 0, locked_until = 0 WHERE username = ?`, username); err != nil {
		return err
	}
	s.audit(p, "user.unlock", Scope{}, map[string]string{"username": username})
	return nil
}

// ---------- first start and recovery ----------

// bootstrapAdmin creates the first admin on an empty database. Its password
// comes from DBOLLO_ADMIN_PASSWORD, or is admin123 with -demo, or else is
// generated, printed once to the log and must be changed at first sign-in.
// On an existing database an admin still using admin123 (the default of
// older versions) is asked to change it.
func (s *Service) bootstrapAdmin() error {
	var n int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&n); err != nil {
		return err
	}
	fromEnv := strings.TrimSpace(getenv("DBOLLO_ADMIN_PASSWORD"))
	if n > 0 {
		if fromEnv == DefaultAdminPassword || s.opt.DemoAdmin {
			return nil
		}
		var hash string
		var must bool
		err := s.DB.QueryRow(`SELECT password_hash, must_change_password FROM users WHERE username = 'admin' AND deleted_at = ''`).Scan(&hash, &must)
		if err == sql.ErrNoRows || must {
			return nil
		}
		if err != nil {
			return err
		}
		if secure.CheckPassword(hash, DefaultAdminPassword) {
			if _, err := s.DB.Exec(`UPDATE users SET must_change_password = 1 WHERE username = 'admin'`); err != nil {
				return err
			}
			log.Printf("the admin user still has the old default password admin123: it must be changed at the next sign-in")
		}
		return nil
	}
	pw, must := fromEnv, false
	switch {
	case pw != "":
	case s.opt.DemoAdmin:
		pw = DefaultAdminPassword
	default:
		pw, must = RandomPassword(), true
	}
	h, err := secure.HashPassword(pw)
	if err != nil {
		return err
	}
	if _, err := s.DB.Exec(`INSERT INTO users(username, display, password_hash, is_admin, created_at, must_change_password) VALUES('admin','管理员',?,1,?,?)`, h, s.ts(), must); err != nil {
		return err
	}
	switch {
	case fromEnv != "":
		log.Printf("created admin user 'admin' with the password from DBOLLO_ADMIN_PASSWORD")
	case s.opt.DemoAdmin:
		log.Printf("created admin user 'admin' with the demo password admin123: do not use -demo for a real deployment")
	default:
		bar := strings.Repeat("=", 64)
		log.Printf("\n%s\ncreated admin user 'admin' with a one-time password:\n\n    %s\n\nsign in with it and choose a new password; it is not shown again.\nlost it? run: dbollo reset-password -user admin\n%s", bar, pw, bar)
	}
	return nil
}

// ResetPasswordOffline sets a user's password straight in the database, for
// when no admin can sign in. It also enables and unlocks the account and
// makes the user choose a new password at the next sign-in.
func ResetPasswordOffline(db *DB, username, password string) error {
	var deleted string
	err := db.QueryRow(`SELECT deleted_at FROM users WHERE username = ?`, username).Scan(&deleted)
	if err == sql.ErrNoRows || (err == nil && deleted != "") {
		return fmt.Errorf("user %q does not exist", username)
	}
	if err != nil {
		return err
	}
	if err := checkPassword(username, password); err != nil {
		return err
	}
	h, err := secure.HashPassword(password)
	if err != nil {
		return err
	}
	if _, err := db.Exec(`UPDATE users SET password_hash = ?, disabled = 0, failed_logins = 0, locked_until = 0, must_change_password = 1 WHERE username = ?`, h, username); err != nil {
		return err
	}
	_, err = db.Exec(`INSERT INTO audit(ts, actor, action, app_id, env, cluster, ns, detail) VALUES(?,?,?,?,?,?,?,?)`,
		time.Now().UTC().Format(time.RFC3339Nano), "cli", "user.reset_password", "", "", "", "", fmt.Sprintf(`{"username":%q,"offline":true}`, username))
	return err
}

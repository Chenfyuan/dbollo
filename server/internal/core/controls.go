package core

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"

	_ "time/tzdata" // release windows name IANA zones; don't depend on the host's zoneinfo
)

// ---------- release controls: windows, freezes and the publish gate ----------

// Window is a recurring span in which releases are allowed. Days are ISO
// weekdays (1 = Monday … 7 = Sunday). End <= Start means the window runs
// past midnight into the next day.
type Window struct {
	Days  []int  `json:"days"`
	Start string `json:"start"` // HH:MM
	End   string `json:"end"`   // HH:MM, 24:00 allowed
}

// ReleasePolicy holds the release windows of one app in one env. No
// windows means releases are allowed at any time.
type ReleasePolicy struct {
	App       string   `json:"app"`
	Env       string   `json:"env"`
	TZ        string   `json:"tz"`
	Windows   []Window `json:"windows"`
	UpdatedBy string   `json:"updatedBy"`
	UpdatedAt string   `json:"updatedAt"`
}

// Freeze blocks releases for a period. App "" freezes every app (admins
// only) and Env "" every environment.
type Freeze struct {
	ID          int64  `json:"id"`
	App         string `json:"app"`
	Env         string `json:"env"`
	StartAt     string `json:"startAt"`
	EndAt       string `json:"endAt"`
	Reason      string `json:"reason"`
	CreatedBy   string `json:"createdBy"`
	CreatedAt   string `json:"createdAt"`
	CancelledBy string `json:"cancelledBy,omitempty"`
	Active      bool   `json:"active"`
}

// Gate says whether a release may go out now (or at a given time).
type Gate struct {
	Open        bool    `json:"open"`
	Kind        string  `json:"kind,omitempty"` // window | freeze
	Message     string  `json:"message,omitempty"`
	Freeze      *Freeze `json:"freeze,omitempty"`
	NextOpen    string  `json:"nextOpen,omitempty"`
	CanOverride bool    `json:"canOverride"`
}

// GateError is returned (as 409) when a release is outside a window or
// inside a freeze.
type GateError struct{ Gate *Gate }

func (e *GateError) Error() string { return e.Gate.Message }

// Override lets an owner (or an admin, for organisation-wide freezes)
// release anyway, with a reason that goes into the audit log.
type Override struct {
	Emergency bool   `json:"emergency"`
	Reason    string `json:"emergencyReason"`
}

var hhmm = regexp.MustCompile(`^([01]\d|2[0-3]):[0-5]\d$|^24:00$`)

func minutes(v string) int {
	var h, m int
	fmt.Sscanf(v, "%d:%d", &h, &m)
	return h*60 + m
}

func defaultTZ() string {
	if tz := os.Getenv("DBOLLO_TZ"); tz != "" {
		return tz
	}
	return "Asia/Shanghai"
}

func (w Window) has(day int) bool {
	for _, d := range w.Days {
		if d == day {
			return true
		}
	}
	return false
}

func isoDay(t time.Time) int {
	d := int(t.Weekday())
	if d == 0 {
		return 7
	}
	return d
}

func (w Window) contains(t time.Time) bool {
	m := t.Hour()*60 + t.Minute()
	s, e := minutes(w.Start), minutes(w.End)
	day := isoDay(t)
	if s < e {
		return w.has(day) && m >= s && m < e
	}
	prev := day - 1
	if prev == 0 {
		prev = 7
	}
	return (w.has(day) && m >= s) || (w.has(prev) && m < e)
}

func (pol *ReleasePolicy) location() *time.Location {
	loc, err := time.LoadLocation(pol.TZ)
	if err != nil {
		return time.UTC
	}
	return loc
}

func (pol *ReleasePolicy) open(at time.Time) bool {
	if len(pol.Windows) == 0 {
		return true
	}
	t := at.In(pol.location())
	for _, w := range pol.Windows {
		if w.contains(t) {
			return true
		}
	}
	return false
}

// nextOpen finds the next minute a window opens, within eight days.
func (pol *ReleasePolicy) nextOpen(at time.Time) time.Time {
	t := at.Truncate(time.Minute).Add(time.Minute)
	for i := 0; i < 8*24*60; i++ {
		if pol.open(t) {
			return t
		}
		t = t.Add(time.Minute)
	}
	return time.Time{}
}

func (pol *ReleasePolicy) describe() string {
	names := []string{"", "周一", "周二", "周三", "周四", "周五", "周六", "周日"}
	var parts []string
	for _, w := range pol.Windows {
		days := make([]string, 0, len(w.Days))
		for _, d := range w.Days {
			days = append(days, names[d])
		}
		parts = append(parts, strings.Join(days, "、")+" "+w.Start+"-"+w.End)
	}
	return strings.Join(parts, "；") + "（" + pol.TZ + "）"
}

func (s *Service) policy(app, env string) (*ReleasePolicy, error) {
	pol := &ReleasePolicy{App: app, Env: env, TZ: defaultTZ(), Windows: []Window{}}
	var windows string
	err := s.DB.QueryRow(`SELECT tz, windows, updated_by, updated_at FROM release_windows WHERE app_id = ? AND env = ?`, app, env).
		Scan(&pol.TZ, &windows, &pol.UpdatedBy, &pol.UpdatedAt)
	if err == sql.ErrNoRows {
		return pol, nil
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(windows), &pol.Windows)
	if pol.Windows == nil {
		pol.Windows = []Window{}
	}
	return pol, nil
}

// ReleasePolicy returns the release windows of app in env.
func (s *Service) ReleasePolicy(p *Principal, app, env string) (*ReleasePolicy, error) {
	if err := s.need(p, app, RoleViewer); err != nil {
		return nil, err
	}
	if err := s.needEnv(p, env); err != nil {
		return nil, err
	}
	return s.policy(app, env)
}

// SetReleasePolicy replaces the release windows of app in env.
func (s *Service) SetReleasePolicy(p *Principal, app, env string, in ReleasePolicy) (*ReleasePolicy, error) {
	if err := s.need(p, app, RoleOwner); err != nil {
		return nil, err
	}
	var n int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM envs WHERE name = ?`, env).Scan(&n); err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, ErrNotFound
	}
	if in.TZ == "" {
		in.TZ = defaultTZ()
	}
	if _, err := time.LoadLocation(in.TZ); err != nil {
		return nil, bad("无法识别的时区 %s", in.TZ)
	}
	if in.Windows == nil {
		in.Windows = []Window{}
	}
	for i, w := range in.Windows {
		if len(w.Days) == 0 {
			return nil, bad("第 %d 个发布窗口没有选择星期", i+1)
		}
		seen := map[int]bool{}
		for _, d := range w.Days {
			if d < 1 || d > 7 || seen[d] {
				return nil, bad("第 %d 个发布窗口的星期不正确", i+1)
			}
			seen[d] = true
		}
		sort.Ints(in.Windows[i].Days)
		if !hhmm.MatchString(w.Start) || !hhmm.MatchString(w.End) || w.Start == "24:00" {
			return nil, bad("第 %d 个发布窗口的时间要写成 HH:MM", i+1)
		}
		if w.Start == w.End {
			return nil, bad("第 %d 个发布窗口的开始和结束时间相同", i+1)
		}
	}
	wb, _ := json.Marshal(in.Windows)
	now := s.ts()
	if _, err := s.DB.Exec(`INSERT INTO release_windows(app_id, env, tz, windows, updated_by, updated_at) VALUES(?,?,?,?,?,?)
		ON CONFLICT(app_id, env) DO UPDATE SET tz = excluded.tz, windows = excluded.windows, updated_by = excluded.updated_by, updated_at = excluded.updated_at`,
		app, env, in.TZ, string(wb), p.Name(), now); err != nil {
		return nil, err
	}
	s.audit(p, "policy.windows", Scope{App: app, Env: env}, map[string]any{"tz": in.TZ, "windows": in.Windows})
	return s.policy(app, env)
}

// ---------- freezes ----------

const freezeCols = `id, app_id, env, start_at, end_at, reason, created_by, created_at, cancelled_by`

func (s *Service) scanFreeze(row interface{ Scan(...any) error }) (*Freeze, error) {
	var f Freeze
	if err := row.Scan(&f.ID, &f.App, &f.Env, &f.StartAt, &f.EndAt, &f.Reason, &f.CreatedBy, &f.CreatedAt, &f.CancelledBy); err != nil {
		return nil, err
	}
	now := s.ts()
	f.Active = f.CancelledBy == "" && f.StartAt <= now && now < f.EndAt
	return &f, nil
}

// Freezes lists freezes that apply to apps p can see (and global ones),
// newest first. With current, only ones not yet over and not cancelled.
func (s *Service) Freezes(p *Principal, app string, current bool) ([]Freeze, error) {
	q := `SELECT ` + freezeCols + ` FROM freezes WHERE 1 = 1`
	args := []any{}
	if app != "" {
		if err := s.need(p, app, RoleViewer); err != nil {
			return nil, err
		}
		q += ` AND (app_id = '' OR app_id = ?)`
		args = append(args, app)
	} else if !p.Admin {
		ids, err := s.visibleAppIDs(p)
		if err != nil {
			return nil, err
		}
		q += ` AND (app_id = ''`
		if len(ids) > 0 {
			q += ` OR app_id IN (` + placeholders(len(ids)) + `)`
			for _, id := range ids {
				args = append(args, id)
			}
		}
		q += `)`
	}
	if p.TokenEnv != "" {
		q += ` AND (env = '' OR env = ?)`
		args = append(args, p.TokenEnv)
	}
	if current {
		q += ` AND cancelled_by = '' AND end_at > ?`
		args = append(args, s.ts())
	}
	q += ` ORDER BY start_at DESC LIMIT 200`
	rows, err := s.DB.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Freeze{}
	for rows.Next() {
		f, err := s.scanFreeze(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *f)
	}
	return out, rows.Err()
}

func (s *Service) canManageFreeze(p *Principal, app string) error {
	if app == "" {
		if !p.Admin {
			return ErrForbidden
		}
		return nil
	}
	return s.need(p, app, RoleOwner)
}

// CreateFreeze adds a change freeze.
func (s *Service) CreateFreeze(p *Principal, f Freeze) (*Freeze, error) {
	if p.TokenApp != "" {
		return nil, ErrForbidden
	}
	if err := s.canManageFreeze(p, f.App); err != nil {
		return nil, err
	}
	if f.Env != "" {
		var n int
		if err := s.DB.QueryRow(`SELECT COUNT(*) FROM envs WHERE name = ?`, f.Env).Scan(&n); err != nil {
			return nil, err
		}
		if n == 0 {
			return nil, bad("环境 %s 不存在", f.Env)
		}
	}
	start, err := time.Parse(time.RFC3339, f.StartAt)
	if f.StartAt == "" {
		start, err = s.now(), nil
	}
	if err != nil {
		return nil, bad("开始时间格式不正确")
	}
	end, err := time.Parse(time.RFC3339, f.EndAt)
	if err != nil {
		return nil, bad("结束时间格式不正确")
	}
	if !end.After(start) {
		return nil, bad("结束时间要晚于开始时间")
	}
	if !end.After(s.now()) {
		return nil, bad("结束时间已经过去了")
	}
	if strings.TrimSpace(f.Reason) == "" {
		return nil, bad("请填写冻结原因，方便同事了解为什么不能发布")
	}
	f.StartAt = start.UTC().Format(time.RFC3339Nano)
	f.EndAt = end.UTC().Format(time.RFC3339Nano)
	id, err := s.DB.InsertID(`INSERT INTO freezes(app_id, env, start_at, end_at, reason, created_by, created_at) VALUES(?,?,?,?,?,?,?)`,
		f.App, f.Env, f.StartAt, f.EndAt, f.Reason, p.Name(), s.ts())
	if err != nil {
		return nil, err
	}
	s.audit(p, "freeze.create", Scope{App: f.App, Env: f.Env}, map[string]any{"freezeId": id, "start": f.StartAt, "end": f.EndAt, "reason": f.Reason})
	return s.scanFreeze(s.DB.QueryRow(`SELECT `+freezeCols+` FROM freezes WHERE id = ?`, id))
}

// CancelFreeze ends a freeze early (or calls off one not started yet).
func (s *Service) CancelFreeze(p *Principal, id int64) error {
	f, err := s.scanFreeze(s.DB.QueryRow(`SELECT `+freezeCols+` FROM freezes WHERE id = ?`, id))
	if err == sql.ErrNoRows {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if err := s.canManageFreeze(p, f.App); err != nil {
		return err
	}
	if f.CancelledBy != "" {
		return conflict("这次冻结已经取消了")
	}
	if _, err := s.DB.Exec(`UPDATE freezes SET cancelled_by = ? WHERE id = ?`, p.Name(), id); err != nil {
		return err
	}
	s.audit(p, "freeze.cancel", Scope{App: f.App, Env: f.Env}, map[string]any{"freezeId": id})
	return nil
}

// ---------- gate ----------

// gateAt evaluates freezes and windows for sc at time at. p decides
// CanOverride; nil means nobody can (scheduled runs).
func (s *Service) gateAt(p *Principal, sc Scope, at time.Time) (*Gate, error) {
	ts := at.UTC().Format(time.RFC3339Nano)
	f, err := s.scanFreeze(s.DB.QueryRow(`SELECT `+freezeCols+` FROM freezes WHERE cancelled_by = '' AND start_at <= ? AND end_at > ?
		AND (app_id = '' OR app_id = ?) AND (env = '' OR env = ?) ORDER BY app_id = '' DESC, end_at DESC LIMIT 1`, ts, ts, sc.App, sc.Env))
	if err != nil && err != sql.ErrNoRows {
		return nil, err
	}
	if f != nil {
		g := &Gate{Kind: "freeze", Freeze: f, NextOpen: f.EndAt}
		where := "应用 " + sc.App
		if f.App == "" {
			where = "全部应用"
		}
		if f.Env != "" {
			where += " 的 " + f.Env + " 环境"
		}
		g.Message = fmt.Sprintf("%s正处于变更冻结期（%s，由 %s 设置），冻结期间不能发布", where, f.Reason, f.CreatedBy)
		if p != nil && p.TokenApp == "" {
			g.CanOverride = (f.App == "" && p.Admin) || (f.App != "" && roleRank[s.RoleOf(p, sc.App)] >= roleRank[RoleOwner])
		}
		return g, nil
	}
	pol, err := s.policy(sc.App, sc.Env)
	if err != nil {
		return nil, err
	}
	if pol.open(at) {
		return &Gate{Open: true}, nil
	}
	g := &Gate{Kind: "window", Message: fmt.Sprintf("%s 环境只允许在发布窗口内发布：%s", sc.Env, pol.describe())}
	if n := pol.nextOpen(at); !n.IsZero() {
		g.NextOpen = n.UTC().Format(time.RFC3339)
	}
	if p != nil && p.TokenApp == "" {
		g.CanOverride = roleRank[s.RoleOf(p, sc.App)] >= roleRank[RoleOwner]
	}
	return g, nil
}

// checkGate refuses a release outside a window or inside a freeze unless
// p is allowed to override and asked for it with a reason. It reports
// whether the release goes out as an emergency override.
func (s *Service) checkGate(p *Principal, sc Scope, ov Override, what string) (bool, error) {
	g, err := s.gateAt(p, sc, s.now())
	if err != nil || g.Open {
		return false, err
	}
	if !ov.Emergency {
		return false, &GateError{Gate: g}
	}
	if !g.CanOverride {
		if g.Kind == "freeze" && g.Freeze.App == "" {
			g.Message += "；全局冻结只有管理员可以紧急发布"
		} else {
			g.Message += "；只有应用负责人可以紧急发布"
		}
		return false, &GateError{Gate: g}
	}
	if strings.TrimSpace(ov.Reason) == "" {
		return false, bad("紧急发布需要填写原因")
	}
	s.audit(p, "release.emergency", sc, map[string]any{"action": what, "gate": g.Kind, "reason": ov.Reason, "message": g.Message})
	return true, nil
}

func emergencyComment(comment string, ov Override) string {
	tag := "[紧急发布] " + strings.TrimSpace(ov.Reason)
	if strings.TrimSpace(comment) == "" {
		return tag
	}
	return tag + "；" + comment
}

// ReleaseGate reports whether p could release sc right now.
func (s *Service) ReleaseGate(p *Principal, sc Scope) (*Gate, error) {
	if _, err := s.checkScope(p, sc, RoleViewer); err != nil {
		return nil, err
	}
	return s.gateAt(p, sc, s.now())
}

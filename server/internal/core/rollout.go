package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"regexp"
	"strings"
	"sync"
	"time"
)

// ---------- metric gate (G1) and progressive rollout (G2) ----------
//
// A metric gate belongs to one namespace in one environment (all its
// clusters). While a gray release of that namespace is active, the leader
// evaluates the gate's checks every Interval seconds:
//
//	pass     every check is within its threshold and no alert is firing
//	fail     a check is outside its threshold, or an alert is firing
//	unknown  no failing check, but a value is missing (no data, NaN, the
//	         source is down, the query is wrong)
//
// FailAfter failures in a row abort the gray (or pause it, as configured).
// Unknown never advances and never aborts: a monitoring outage must not
// roll a good release back, and must not let a bad one through. When an
// automatic rollout has had no answer for UnknownTimeout it is paused and
// left to a person.
//
// An automatic rollout raises the gray's percentage step by step (1% →
// 10% → 50% → 100% by default). A step is passed after Observe seconds
// with at least MinPasses passing evaluations and the latest one passing;
// the last step (100) promotes the gray. Release windows and freezes hold
// the rollout where it is (aborting is still allowed: it only goes back to
// the release already live).
//
// All state lives in the rollouts table, so any replica that becomes
// leader carries on. Every transition is one write transaction that
// checks the row's revision and the gray it belongs to, so a step or a
// promotion happens exactly once even if two replicas both think they
// are leader for a moment.

// MetricCheck is one condition of a gate: Query must stay Op Threshold.
type MetricCheck struct {
	Name      string  `json:"name"`
	Query     string  `json:"query"`
	Op        string  `json:"op"` // < <= > >=
	Threshold float64 `json:"threshold"`
}

// MetricGate is the gate of one namespace in one environment.
type MetricGate struct {
	App       string `json:"app"`
	Env       string `json:"env"`
	Namespace string `json:"namespace"`
	Enabled   bool   `json:"enabled"`
	// Source names a metric source configured on the server ("default"
	// when empty).
	Source string        `json:"source"`
	Checks []MetricCheck `json:"checks"`
	// Alerts makes firing alerts received for this namespace fail the gate.
	Alerts         bool   `json:"alerts"`
	Interval       int    `json:"interval"`       // seconds between evaluations (default 30)
	FailAfter      int    `json:"failAfter"`      // failures in a row before acting (default 2)
	OnFail         string `json:"onFail"`         // abort (default) | pause
	UnknownTimeout int    `json:"unknownTimeout"` // seconds without an answer before an automatic rollout pauses (default 600)
	// defaults for automatic rollouts
	Steps     []int  `json:"steps"`     // percentages, ending with 100 (default 1, 10, 50, 100)
	Observe   int    `json:"observe"`   // seconds per step (default 300)
	MinPasses int    `json:"minPasses"` // passing evaluations needed per step (default 2)
	UpdatedBy string `json:"updatedBy,omitempty"`
	UpdatedAt string `json:"updatedAt,omitempty"`
}

const (
	OnFailAbort = "abort"
	OnFailPause = "pause"

	GatePass    = "pass"
	GateFail    = "fail"
	GateUnknown = "unknown"

	RolloutWatch = "watch" // only evaluate; act on failure
	RolloutAuto  = "auto"  // also raise the percentage step by step

	RolloutRunning   = "running"
	RolloutPaused    = "paused"
	RolloutSucceeded = "succeeded" // promoted by the rollout
	RolloutAborted   = "aborted"   // gray aborted by the gate
	RolloutEnded     = "ended"     // the gray ended some other way
)

var defaultSteps = []int{1, 10, 50, 100}

func (g *MetricGate) fill() {
	if g.Interval == 0 {
		g.Interval = 30
	}
	if g.FailAfter == 0 {
		g.FailAfter = 2
	}
	if g.OnFail == "" {
		g.OnFail = OnFailAbort
	}
	if g.UnknownTimeout == 0 {
		g.UnknownTimeout = 600
	}
	if len(g.Steps) == 0 {
		g.Steps = append([]int(nil), defaultSteps...)
	}
	if g.Observe == 0 {
		g.Observe = 300
	}
	if g.MinPasses == 0 {
		g.MinPasses = 2
	}
	if g.Checks == nil {
		g.Checks = []MetricCheck{}
	}
}

var checkOps = map[string]bool{"<": true, "<=": true, ">": true, ">=": true}

func (g *MetricGate) normalize() error {
	g.fill()
	g.Source = strings.TrimSpace(g.Source)
	if g.Source == "" {
		g.Source = "default"
	}
	if len(g.Checks) > 10 {
		return bad("一个门禁最多 10 条指标检查")
	}
	seen := map[string]bool{}
	for i := range g.Checks {
		c := &g.Checks[i]
		c.Name, c.Query = strings.TrimSpace(c.Name), strings.TrimSpace(c.Query)
		if c.Name == "" {
			c.Name = fmt.Sprintf("检查 %d", i+1)
		}
		if len([]rune(c.Name)) > 64 {
			return bad("检查名称最多 64 个字")
		}
		if seen[c.Name] {
			return bad("检查名称 %s 重复了", c.Name)
		}
		seen[c.Name] = true
		if c.Query == "" {
			return bad("检查「%s」缺少查询语句", c.Name)
		}
		if len(c.Query) > 4000 {
			return bad("检查「%s」的查询语句太长", c.Name)
		}
		if !checkOps[c.Op] {
			return bad("检查「%s」的比较方式只能是 <、<=、>、>=", c.Name)
		}
		if math.IsNaN(c.Threshold) || math.IsInf(c.Threshold, 0) {
			return bad("检查「%s」的阈值不是有效数字", c.Name)
		}
	}
	if g.Enabled && len(g.Checks) == 0 && !g.Alerts {
		return bad("启用门禁至少要有一条指标检查，或者打开告警判定")
	}
	switch {
	case g.Interval < 5 || g.Interval > 3600:
		return bad("评估间隔要在 5 到 3600 秒之间")
	case g.FailAfter < 1 || g.FailAfter > 20:
		return bad("连续失败次数要在 1 到 20 之间")
	case g.OnFail != OnFailAbort && g.OnFail != OnFailPause:
		return bad("失败后的动作只能是 abort（撤销灰度）或 pause（暂停）")
	case g.UnknownTimeout < 30 || g.UnknownTimeout > 86400:
		return bad("指标拿不到的容忍时间要在 30 秒到 24 小时之间")
	case g.UnknownTimeout < g.Interval:
		return bad("指标拿不到的容忍时间不能比评估间隔短")
	case g.Observe < 10 || g.Observe > 86400:
		return bad("每步观察时间要在 10 秒到 24 小时之间")
	case g.MinPasses < 1 || g.MinPasses > 100:
		return bad("每步需要的通过次数要在 1 到 100 之间")
	}
	return normalizeSteps(g.Steps)
}

func normalizeSteps(steps []int) error {
	if len(steps) < 2 || len(steps) > 10 {
		return bad("放量步骤要有 2 到 10 步，最后一步是 100")
	}
	for i, v := range steps {
		if v < 1 || v > 100 {
			return bad("放量比例要在 1 到 100 之间")
		}
		if i > 0 && v <= steps[i-1] {
			return bad("放量比例要逐步变大")
		}
	}
	if steps[len(steps)-1] != 100 {
		return bad("最后一步必须是 100（全量）")
	}
	return nil
}

// ---------- gate config ----------

func (s *Service) metricGate(q queryer, app, env, ns string) (*MetricGate, error) {
	var raw, by, at string
	err := q.QueryRow(`SELECT config, updated_by, updated_at FROM metric_gates WHERE app_id = ? AND env = ? AND ns = ?`, app, env, ns).Scan(&raw, &by, &at)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var g MetricGate
	if err := json.Unmarshal([]byte(raw), &g); err != nil {
		return nil, err
	}
	g.fill()
	g.App, g.Env, g.Namespace, g.UpdatedBy, g.UpdatedAt = app, env, ns, by, at
	return &g, nil
}

// GetMetricGate returns the gate of sc's namespace in sc's environment
// (a disabled default when none is set).
func (s *Service) GetMetricGate(p *Principal, sc Scope) (*MetricGate, error) {
	if _, err := s.checkScope(p, sc, RoleViewer); err != nil {
		return nil, err
	}
	g, err := s.metricGate(s.DB, sc.App, sc.Env, sc.NS)
	if err != nil || g != nil {
		return g, err
	}
	g = &MetricGate{App: sc.App, Env: sc.Env, Namespace: sc.NS, Source: "default"}
	g.fill()
	return g, nil
}

// SetMetricGate replaces the gate. Only app owners may change it: it
// decides what may abort or promote a release.
func (s *Service) SetMetricGate(p *Principal, sc Scope, in MetricGate) (*MetricGate, error) {
	if _, err := s.checkScope(p, sc, RoleViewer); err != nil {
		return nil, err
	}
	if roleRank[s.RoleIn(p, sc.App, sc.Env)] < roleRank[RoleOwner] {
		return nil, ErrForbidden
	}
	if err := in.normalize(); err != nil {
		return nil, err
	}
	if in.Enabled && len(in.Checks) > 0 && s.metricSource(in.Source) == nil {
		return nil, bad("服务器上没有配置指标来源 %s。请让管理员设置 DBOLLO_PROMETHEUS_URL 或 -metric-sources", in.Source)
	}
	in.App, in.Env, in.Namespace = sc.App, sc.Env, sc.NS
	in.UpdatedBy, in.UpdatedAt = "", ""
	b, _ := json.Marshal(in)
	now := s.ts()
	old, err := s.metricGate(s.DB, sc.App, sc.Env, sc.NS)
	if err != nil {
		return nil, err
	}
	if _, err := s.DB.Exec(`INSERT INTO metric_gates(app_id, env, ns, enabled, config, updated_by, updated_at) VALUES(?,?,?,?,?,?,?)
		ON CONFLICT(app_id, env, ns) DO UPDATE SET enabled = excluded.enabled, config = excluded.config, updated_by = excluded.updated_by, updated_at = excluded.updated_at`,
		sc.App, sc.Env, sc.NS, in.Enabled, string(b), p.Name(), now); err != nil {
		return nil, err
	}
	s.audit(p, "gate.update", Scope{App: sc.App, Env: sc.Env, NS: sc.NS}, map[string]any{"from": old, "to": in})
	return s.metricGate(s.DB, sc.App, sc.Env, sc.NS)
}

// ---------- rollouts ----------

// Rollout is the gate's watch over one gray release, and the automatic
// rollout when Mode is auto.
type Rollout struct {
	ID        int64  `json:"id"`
	Scope     Scope  `json:"scope"`
	GrayID    int64  `json:"grayId"`
	ReleaseID int64  `json:"releaseId"`
	Version   int64  `json:"version"`
	Mode      string `json:"mode"`
	Status    string `json:"status"`
	Steps     []int  `json:"steps"`
	Step      int    `json:"step"`    // index into Steps of the current percentage
	Percent   int    `json:"percent"` // Steps[Step] for an automatic rollout
	Observe   int    `json:"observe"`
	MinPasses int    `json:"minPasses"`
	Passes    int    `json:"passes"` // passing evaluations in this step
	Fails     int    `json:"fails"`  // failures in a row
	// times are RFC 3339 ("" when unset)
	StepStartedAt string `json:"stepStartedAt"`
	NextStepAt    string `json:"nextStepAt,omitempty"` // earliest time the next step can happen
	UnknownSince  string `json:"unknownSince,omitempty"`
	LastEvalAt    string `json:"lastEvalAt,omitempty"`
	LastResult    string `json:"lastResult"`
	Message       string `json:"message"`
	CreatedBy     string `json:"createdBy"`
	CreatedAt     string `json:"createdAt"`
	UpdatedAt     string `json:"updatedAt"`

	rev                                 int64
	stepStarted, unknownSince, lastEval int64 // unix ms
}

// Live reports whether the rollout still watches its gray.
func (r *Rollout) Live() bool { return r.Status == RolloutRunning || r.Status == RolloutPaused }

const rolloutCols = `id, app_id, env, cluster, ns, gray_id, release_id, mode, status, steps, step, step_started_at, observe, min_passes,
	passes, fails, unknown_since, last_eval_at, last_result, message, rev, created_by, created_at, updated_at`

func scanRollout(row interface{ Scan(...any) error }) (*Rollout, error) {
	var r Rollout
	var steps string
	if err := row.Scan(&r.ID, &r.Scope.App, &r.Scope.Env, &r.Scope.Cluster, &r.Scope.NS, &r.GrayID, &r.ReleaseID, &r.Mode, &r.Status, &steps,
		&r.Step, &r.stepStarted, &r.Observe, &r.MinPasses, &r.Passes, &r.Fails, &r.unknownSince, &r.lastEval, &r.LastResult, &r.Message,
		&r.rev, &r.CreatedBy, &r.CreatedAt, &r.UpdatedAt); err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(steps), &r.Steps)
	r.fillView()
	return &r, nil
}

func msTime(v int64) string {
	if v == 0 {
		return ""
	}
	return time.UnixMilli(v).UTC().Format(time.RFC3339)
}

func (r *Rollout) fillView() {
	if r.Steps == nil {
		r.Steps = []int{}
	}
	if r.Mode == RolloutAuto && r.Step >= 0 && r.Step < len(r.Steps) {
		r.Percent = r.Steps[r.Step]
	}
	if r.Status == RolloutSucceeded {
		r.Percent = 100
	}
	r.StepStartedAt, r.UnknownSince, r.LastEvalAt = msTime(r.stepStarted), msTime(r.unknownSince), msTime(r.lastEval)
	r.NextStepAt = ""
	if r.Mode == RolloutAuto && r.Status == RolloutRunning && r.stepStarted > 0 {
		r.NextStepAt = msTime(r.stepStarted + int64(r.Observe)*1000)
	}
}

func (s *Service) rolloutByID(q queryer, id int64) (*Rollout, error) {
	r, err := scanRollout(q.QueryRow(`SELECT `+rolloutCols+` FROM rollouts WHERE id = ?`, id))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return r, err
}

// liveRollout is the running or paused rollout of a gray release.
func (s *Service) liveRollout(q queryer, grayID, releaseID int64) (*Rollout, error) {
	r, err := scanRollout(q.QueryRow(`SELECT `+rolloutCols+` FROM rollouts WHERE gray_id = ? AND release_id = ? AND status IN ('running','paused') ORDER BY id DESC LIMIT 1`, grayID, releaseID))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return r, err
}

// latestRollout is the newest rollout of a scope, live or not.
func (s *Service) latestRollout(q queryer, sc Scope) (*Rollout, error) {
	r, err := scanRollout(q.QueryRow(`SELECT `+rolloutCols+` FROM rollouts WHERE app_id = ? AND env = ? AND cluster = ? AND ns = ? ORDER BY id DESC LIMIT 1`,
		sc.App, sc.Env, sc.Cluster, sc.NS))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return r, err
}

func (s *Service) rolloutForGray(q queryer, g *Gray) (*Rollout, error) {
	if g == nil {
		return nil, nil
	}
	return s.liveRollout(q, g.ID, g.ReleaseID)
}

// endRollouts closes the live rollouts of a gray inside the transaction
// that ends or replaces it (a person promoted, aborted or republished it).
func (s *Service) endRollouts(tx *Tx, grayID int64, keepRelease int64, msg string) error {
	_, err := tx.Exec(`UPDATE rollouts SET status = 'ended', message = ?, rev = rev + 1, updated_at = ? WHERE gray_id = ? AND release_id <> ? AND status IN ('running','paused')`,
		msg, s.ts(), grayID, keepRelease)
	return err
}

// pauseRolloutFor pauses an automatic rollout when a person changes the
// gray's rules by hand: the rollout would otherwise overwrite them.
func (s *Service) pauseRolloutFor(tx *Tx, grayID int64, msg string) (bool, error) {
	res, err := tx.Exec(`UPDATE rollouts SET status = 'paused', message = ?, rev = rev + 1, updated_at = ? WHERE gray_id = ? AND mode = 'auto' AND status = 'running'`,
		msg, s.ts(), grayID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// RolloutInput starts an automatic rollout. Empty fields take the gate's
// defaults.
type RolloutInput struct {
	Steps     []int `json:"steps"`
	Observe   int   `json:"observe"`
	MinPasses int   `json:"minPasses"`
	Override
}

// canDrive reports whether p may let a rollout promote: the same people
// who may promote the gray by hand.
func (s *Service) canDrive(p *Principal, ns *Namespace, sc Scope) error {
	if ns.RequireApproval && !p.Admin && s.RoleOf(p, sc.App) != RoleOwner {
		return &Forbidden{Msg: "这个命名空间发布需要审批，只有应用负责人可以开启自动放量（它最后会自动全量）"}
	}
	return nil
}

// StartRollout raises the active gray release to the first step now and
// then step by step to 100%, each step passing the metric gate.
func (s *Service) StartRollout(p *Principal, sc Scope, in RolloutInput) (*Rollout, error) {
	ns, err := s.checkScope(p, sc, RoleEditor)
	if err != nil {
		return nil, err
	}
	if err := s.canDrive(p, ns, sc); err != nil {
		return nil, err
	}
	gate, err := s.metricGate(s.DB, sc.App, sc.Env, sc.NS)
	if err != nil {
		return nil, err
	}
	if gate == nil || !gate.Enabled {
		return nil, conflict("自动放量要靠指标门禁判断每一步，请先在 %s 环境配置并启用指标门禁", sc.Env)
	}
	if len(gate.Checks) > 0 && s.metricSource(gate.Source) == nil {
		return nil, conflict("门禁用的指标来源 %s 在服务器上没有配置", gate.Source)
	}
	steps, observe, minPasses := in.Steps, in.Observe, in.MinPasses
	if len(steps) == 0 {
		steps = gate.Steps
	}
	if observe == 0 {
		observe = gate.Observe
	}
	if minPasses == 0 {
		minPasses = gate.MinPasses
	}
	if err := normalizeSteps(steps); err != nil {
		return nil, err
	}
	if observe < 10 || observe > 86400 {
		return nil, bad("每步观察时间要在 10 秒到 24 小时之间")
	}
	if minPasses < 1 || minPasses > 100 {
		return nil, bad("每步需要的通过次数要在 1 到 100 之间")
	}
	g, err := s.grayRow(s.DB, sc)
	if err != nil {
		return nil, err
	}
	if g == nil {
		return nil, conflict("没有进行中的灰度，先灰度发布再开启自动放量")
	}
	if _, err := s.checkGate(p, sc, in.Override, "rollout.start"); err != nil {
		return nil, err
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	now, err := s.grayRow(tx, sc)
	if err != nil {
		return nil, err
	}
	if now == nil || now.ID != g.ID || now.ReleaseID != g.ReleaseID {
		return nil, conflict("灰度在这期间被其他人改过，请刷新后再操作")
	}
	cur, err := s.liveRollout(tx, g.ID, g.ReleaseID)
	if err != nil {
		return nil, err
	}
	if cur != nil && cur.Mode == RolloutAuto && cur.Status == RolloutRunning {
		return nil, conflict("这次灰度已经在自动放量")
	}
	sb, _ := json.Marshal(steps)
	t := s.now()
	ts := s.ts()
	var id int64
	if cur != nil {
		id = cur.ID
		if _, err := tx.Exec(`UPDATE rollouts SET mode = 'auto', status = 'running', steps = ?, step = 0, step_started_at = ?, observe = ?, min_passes = ?,
			passes = 0, fails = 0, unknown_since = 0, message = '', rev = rev + 1, created_by = ?, updated_at = ? WHERE id = ?`,
			string(sb), ms(t), observe, minPasses, p.Name(), ts, id); err != nil {
			return nil, err
		}
	} else if id, err = tx.InsertID(`INSERT INTO rollouts(app_id, env, cluster, ns, gray_id, release_id, mode, status, steps, step, step_started_at, observe, min_passes,
			passes, fails, unknown_since, last_eval_at, last_result, message, rev, created_by, created_at, updated_at)
			VALUES(?,?,?,?,?,?, 'auto', 'running', ?, 0, ?, ?, ?, 0, 0, 0, 0, '', '', 0, ?, ?, ?)`,
		sc.App, sc.Env, sc.Cluster, sc.NS, g.ID, g.ReleaseID, string(sb), ms(t), observe, minPasses, p.Name(), ts, ts); err != nil {
		return nil, err
	}
	changed := g.Rules.Percent != steps[0]
	if changed {
		rules := g.Rules
		rules.Percent = steps[0]
		rb, _ := json.Marshal(rules)
		if _, err := tx.Exec(`UPDATE grays SET rules = ?, updated_at = ? WHERE id = ?`, string(rb), ts, g.ID); err != nil {
			return nil, err
		}
	}
	if err := s.enqueueEvent(tx, sc, "rollout-start", nil, hookExtra{Percent: steps[0], Message: fmt.Sprintf("自动放量开始：%s", stepsText(steps))}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.audit(p, "rollout.start", sc, map[string]any{"rolloutId": id, "grayVersion": g.Version, "steps": steps, "observe": observe, "minPasses": minPasses, "from": g.Rules.Percent})
	if changed {
		s.released(sc, "gray", nil)
	} else {
		s.pokeWebhooks()
	}
	return s.rolloutByID(s.DB, id)
}

func stepsText(steps []int) string {
	parts := make([]string, len(steps))
	for i, v := range steps {
		parts[i] = fmt.Sprintf("%d%%", v)
	}
	return strings.Join(parts, " → ")
}

// liveForScope is the live rollout of the active gray of sc.
func (s *Service) liveForScope(sc Scope) (*Gray, *Rollout, error) {
	g, err := s.grayRow(s.DB, sc)
	if err != nil || g == nil {
		return g, nil, err
	}
	r, err := s.liveRollout(s.DB, g.ID, g.ReleaseID)
	return g, r, err
}

// PauseRollout stops raising the percentage; the gate keeps watching.
func (s *Service) PauseRollout(p *Principal, sc Scope) (*Rollout, error) {
	if _, err := s.checkScope(p, sc, RoleEditor); err != nil {
		return nil, err
	}
	_, r, err := s.liveForScope(sc)
	if err != nil {
		return nil, err
	}
	if r == nil || r.Mode != RolloutAuto || r.Status != RolloutRunning {
		return nil, conflict("没有正在进行的自动放量")
	}
	msg := "由 " + p.Name() + " 暂停"
	if err := s.moveRollout(r, "rollout-paused", msg, `status = 'paused', message = ?`, msg); err != nil {
		return nil, err
	}
	s.audit(p, "rollout.pause", sc, map[string]any{"rolloutId": r.ID, "percent": r.Percent})
	return s.rolloutByID(s.DB, r.ID)
}

// ResumeRollout continues a paused rollout. The current step's
// observation starts again.
func (s *Service) ResumeRollout(p *Principal, sc Scope) (*Rollout, error) {
	ns, err := s.checkScope(p, sc, RoleEditor)
	if err != nil {
		return nil, err
	}
	_, r, err := s.liveForScope(sc)
	if err != nil {
		return nil, err
	}
	if r == nil || r.Status != RolloutPaused {
		return nil, conflict("没有暂停中的自动放量或门禁")
	}
	if r.Mode == RolloutAuto {
		if err := s.canDrive(p, ns, sc); err != nil {
			return nil, err
		}
	}
	if err := s.moveRollout(r, "rollout-resumed", "由 "+p.Name()+" 继续",
		`status = 'running', message = '', step_started_at = ?, passes = 0, fails = 0, unknown_since = 0`, ms(s.now())); err != nil {
		return nil, err
	}
	s.audit(p, "rollout.resume", sc, map[string]any{"rolloutId": r.ID, "percent": r.Percent})
	return s.rolloutByID(s.DB, r.ID)
}

// StopRollout ends the automatic rollout and leaves the gray where it is;
// the gate goes on watching it.
func (s *Service) StopRollout(p *Principal, sc Scope) (*Rollout, error) {
	if _, err := s.checkScope(p, sc, RoleEditor); err != nil {
		return nil, err
	}
	g, r, err := s.liveForScope(sc)
	if err != nil {
		return nil, err
	}
	if r == nil || r.Mode != RolloutAuto {
		return nil, conflict("没有进行中的自动放量")
	}
	msg := fmt.Sprintf("由 %s 停止自动放量，灰度保持在 %s", p.Name(), grayRulesText(g.Rules))
	if err := s.moveRollout(r, "rollout-stopped", msg, `mode = 'watch', status = 'running', message = ?, passes = 0, fails = 0, unknown_since = 0`, msg); err != nil {
		return nil, err
	}
	s.audit(p, "rollout.stop", sc, map[string]any{"rolloutId": r.ID, "percent": r.Percent})
	return s.rolloutByID(s.DB, r.ID)
}

func grayRulesText(r GrayRules) string {
	parts := []string{}
	if r.Percent > 0 {
		parts = append(parts, fmt.Sprintf("%d%%", r.Percent))
	}
	if len(r.IPs) > 0 {
		parts = append(parts, "IP "+strings.Join(r.IPs, "、"))
	}
	if len(r.Labels) > 0 {
		parts = append(parts, "标签 "+strings.Join(r.Labels, "、"))
	}
	return strings.Join(parts, " 或 ")
}

// moveRollout applies a person's change to r if nothing else changed it
// first (another person, or the leader's evaluation).
func (s *Service) moveRollout(r *Rollout, event, msg, set string, args ...any) error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	args = append(args, s.ts(), r.ID, r.rev)
	res, err := tx.Exec(`UPDATE rollouts SET `+set+`, rev = rev + 1, updated_at = ? WHERE id = ? AND rev = ?`, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return conflict("自动放量刚刚有了变化（门禁判定或其他人的操作），请刷新后再操作")
	}
	if err := s.enqueueEvent(tx, r.Scope, event, nil, hookExtra{Percent: r.Percent, Message: msg}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.pokeWebhooks()
	return nil
}

// ---------- evaluation ----------

// CheckResult is one check of one evaluation.
type CheckResult struct {
	Name      string   `json:"name"`
	Op        string   `json:"op,omitempty"`
	Threshold float64  `json:"threshold"`
	Value     *float64 `json:"value,omitempty"`
	Result    string   `json:"result"`
	Error     string   `json:"error,omitempty"`
}

// GateEval is one evaluation of a gate.
type GateEval struct {
	ID        int64         `json:"id"`
	RolloutID int64         `json:"rolloutId"`
	At        string        `json:"at"`
	Result    string        `json:"result"`
	Checks    []CheckResult `json:"checks"`
	Alerts    []string      `json:"alerts,omitempty"` // firing alert names
	Action    string        `json:"action,omitempty"` // abort | pause | step | promote | unknown-pause
	Message   string        `json:"message,omitempty"`
	Gray      int           `json:"grayInstances"` // gray instances seen at the time
}

// evaluate runs every check of g against sc now. It never acts.
func (s *Service) evaluate(ctx context.Context, g *MetricGate, sc Scope, now time.Time) GateEval {
	ev := GateEval{At: now.UTC().Format(time.RFC3339), Checks: []CheckResult{}}
	insts := s.listInstances(sc)
	for _, in := range insts {
		if in.Gray {
			ev.Gray++
		}
	}
	vars := gateVars(sc, insts)
	src := s.metricSource(g.Source)
	fail, unknown := false, false
	for _, c := range g.Checks {
		cr := CheckResult{Name: c.Name, Op: c.Op, Threshold: c.Threshold, Result: GateUnknown}
		if src == nil {
			cr.Error = "服务器上没有配置指标来源 " + g.Source
		} else {
			qctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			v, err := src.Query(qctx, expandQuery(c.Query, vars))
			cancel()
			switch {
			case err == nil:
				cr.Value = &v
				if compare(v, c.Op, c.Threshold) {
					cr.Result = GatePass
				} else {
					cr.Result = GateFail
				}
			case errors.Is(err, ErrNoData):
				cr.Error = "没有数据"
				if ev.Gray == 0 {
					cr.Error = "没有数据（灰度组还没有在线实例）"
				}
			default:
				cr.Error = err.Error()
			}
		}
		switch cr.Result {
		case GateFail:
			fail = true
		case GateUnknown:
			unknown = true
		}
		ev.Checks = append(ev.Checks, cr)
	}
	if g.Alerts {
		names, err := s.firingAlerts(sc, now)
		cr := CheckResult{Name: "告警", Result: GatePass}
		if err != nil {
			cr.Result, cr.Error = GateUnknown, "读告警失败"
			unknown = true
		} else if len(names) > 0 {
			cr.Result = GateFail
			cr.Error = "正在告警：" + strings.Join(names, "、")
			ev.Alerts = names
			fail = true
		}
		ev.Checks = append(ev.Checks, cr)
	}
	switch {
	case fail:
		ev.Result = GateFail
	case unknown:
		ev.Result = GateUnknown
	default:
		ev.Result = GatePass
	}
	return ev
}

func compare(v float64, op string, t float64) bool {
	switch op {
	case "<":
		return v < t
	case "<=":
		return v <= t
	case ">":
		return v > t
	case ">=":
		return v >= t
	}
	return false
}

var varRe = regexp.MustCompile(`\{\{\s*(\w+)\s*\}\}`)

// gateVars are the {{...}} placeholders a query may use. The instance
// lists are regular expressions for =~, escaped for a PromQL string.
func gateVars(sc Scope, insts []Instance) map[string]string {
	var gIDs, sIDs, gIPs, sIPs []string
	seenIP := map[string]bool{}
	for _, in := range insts {
		if in.ID != "" {
			if in.Gray {
				gIDs = append(gIDs, promRegex(in.ID))
			} else {
				sIDs = append(sIDs, promRegex(in.ID))
			}
		}
		if in.IP != "" && !seenIP[in.IP+fmt.Sprint(in.Gray)] {
			seenIP[in.IP+fmt.Sprint(in.Gray)] = true
			if in.Gray {
				gIPs = append(gIPs, promRegex(in.IP))
			} else {
				sIPs = append(sIPs, promRegex(in.IP))
			}
		}
	}
	join := func(v []string) string {
		if len(v) == 0 {
			return "__none__" // matches no real label value, so the query has no data
		}
		return strings.Join(v, "|")
	}
	return map[string]string{
		"app": sc.App, "env": sc.Env, "cluster": sc.Cluster, "namespace": sc.NS,
		"grayIDs": join(gIDs), "stableIDs": join(sIDs), "grayIPs": join(gIPs), "stableIPs": join(sIPs),
	}
}

// promRegex escapes v for a regular expression inside a PromQL
// double-quoted string (where a backslash must itself be escaped).
func promRegex(v string) string {
	q := regexp.QuoteMeta(v)
	q = strings.ReplaceAll(q, `\`, `\\`)
	return strings.ReplaceAll(q, `"`, `\"`)
}

func expandQuery(q string, vars map[string]string) string {
	return varRe.ReplaceAllStringFunc(q, func(m string) string {
		k := varRe.FindStringSubmatch(m)[1]
		if v, ok := vars[k]; ok {
			return v
		}
		return m
	})
}

// TestMetricGate evaluates a gate (saved or not) against sc right now,
// without acting. Owners use it while writing queries.
func (s *Service) TestMetricGate(p *Principal, sc Scope, in MetricGate) (*GateEval, error) {
	if _, err := s.checkScope(p, sc, RoleViewer); err != nil {
		return nil, err
	}
	if roleRank[s.RoleIn(p, sc.App, sc.Env)] < roleRank[RoleOwner] {
		return nil, ErrForbidden
	}
	enabled := in.Enabled
	in.Enabled = false // a draft may be incomplete
	if err := in.normalize(); err != nil {
		return nil, err
	}
	in.Enabled = enabled
	ev := s.evaluate(context.Background(), &in, sc, s.now())
	return &ev, nil
}

// RolloutState is what the console's gray tab shows about the gate.
type RolloutState struct {
	Gate     *MetricGate        `json:"gate"`
	Sources  []MetricSourceInfo `json:"sources"`
	Rollout  *Rollout           `json:"rollout"` // live, or the latest one of this scope
	Evals    []GateEval         `json:"evals"`
	CanEdit  bool               `json:"canEdit"`  // may change the gate
	CanDrive bool               `json:"canDrive"` // may start or resume an automatic rollout
}

// GetRolloutState returns the gate, the current rollout and its latest
// evaluations.
func (s *Service) GetRolloutState(p *Principal, sc Scope) (*RolloutState, error) {
	ns, err := s.checkScope(p, sc, RoleViewer)
	if err != nil {
		return nil, err
	}
	g, err := s.GetMetricGate(p, sc)
	if err != nil {
		return nil, err
	}
	st := &RolloutState{Gate: g, Sources: s.MetricSources(), Evals: []GateEval{}}
	role := s.RoleIn(p, sc.App, sc.Env)
	st.CanEdit = roleRank[role] >= roleRank[RoleOwner]
	st.CanDrive = roleRank[role] >= roleRank[RoleEditor] && s.canDrive(p, ns, sc) == nil
	gray, err := s.grayRow(s.DB, sc)
	if err != nil {
		return nil, err
	}
	if gray != nil {
		st.Rollout, err = s.liveRollout(s.DB, gray.ID, gray.ReleaseID)
	} else {
		st.Rollout, err = s.latestRollout(s.DB, sc)
	}
	if err != nil {
		return nil, err
	}
	if st.Rollout != nil {
		_ = s.DB.QueryRow(`SELECT version FROM releases WHERE id = ?`, st.Rollout.ReleaseID).Scan(&st.Rollout.Version)
		if st.Evals, err = s.gateEvals(st.Rollout.ID, 30); err != nil {
			return nil, err
		}
	}
	return st, nil
}

func (s *Service) gateEvals(rolloutID int64, limit int) ([]GateEval, error) {
	rows, err := s.DB.Query(`SELECT id, eval_at, result, action, detail FROM gate_evals WHERE rollout_id = ? ORDER BY id DESC LIMIT ?`, rolloutID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GateEval{}
	for rows.Next() {
		var e GateEval
		var at int64
		var detail string
		if err := rows.Scan(&e.ID, &at, &e.Result, &e.Action, &detail); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(detail), &e)
		e.RolloutID, e.At = rolloutID, msTime(at)
		if e.Checks == nil {
			e.Checks = []CheckResult{}
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// ---------- the leader's loop ----------

type gateRunner struct {
	busy sync.Mutex
}

// RunGates starts watching new gray releases and evaluates the rollouts
// that are due. The leader calls it every second; tests call it with a
// chosen time. It returns how many rollouts it evaluated.
func (s *Service) RunGates(now time.Time) int {
	if !s.gates.busy.TryLock() {
		return 0 // the previous round is still waiting on a slow source
	}
	defer s.gates.busy.Unlock()
	s.watchNewGrays()
	rows, err := s.DB.Query(`SELECT id FROM rollouts WHERE status IN ('running','paused') ORDER BY id`)
	if err != nil {
		log.Printf("metric gate: %v", err)
		return 0
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	n := 0
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	var mu sync.Mutex
	for _, id := range ids {
		wg.Add(1)
		sem <- struct{}{}
		go func(id int64) {
			defer wg.Done()
			defer func() { <-sem }()
			did, err := s.evalRollout(id, now)
			if err != nil {
				log.Printf("metric gate: rollout #%d: %v", id, err)
			}
			if did {
				mu.Lock()
				n++
				mu.Unlock()
			}
		}(id)
	}
	wg.Wait()
	return n
}

// watchNewGrays opens a watch for every active gray whose namespace has
// an enabled gate and nothing watching it yet.
func (s *Service) watchNewGrays() {
	rows, err := s.DB.Query(`SELECT g.id, g.app_id, g.env, g.cluster, g.ns, g.release_id FROM grays g
		JOIN metric_gates m ON m.app_id = g.app_id AND m.env = g.env AND m.ns = g.ns
		WHERE g.status = 'active' AND m.enabled = 1 AND g.release_id IS NOT NULL
		AND NOT EXISTS (SELECT 1 FROM rollouts r WHERE r.gray_id = g.id AND r.release_id = g.release_id AND r.status IN ('running','paused'))`)
	if err != nil {
		log.Printf("metric gate: %v", err)
		return
	}
	type pending struct {
		id, rel int64
		sc      Scope
	}
	var list []pending
	for rows.Next() {
		var x pending
		if rows.Scan(&x.id, &x.sc.App, &x.sc.Env, &x.sc.Cluster, &x.sc.NS, &x.rel) == nil {
			list = append(list, x)
		}
	}
	rows.Close()
	for _, x := range list {
		if err := s.openWatch(x.sc, x.id, x.rel); err != nil {
			log.Printf("metric gate: watch gray #%d: %v", x.id, err)
		}
	}
}

func (s *Service) openWatch(sc Scope, grayID, releaseID int64) error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	g, err := s.grayRow(tx, sc)
	if err != nil || g == nil || g.ID != grayID || g.ReleaseID != releaseID {
		return err
	}
	if cur, err := s.liveRollout(tx, grayID, releaseID); err != nil || cur != nil {
		return err
	}
	ts := s.ts()
	if _, err := tx.Exec(`INSERT INTO rollouts(app_id, env, cluster, ns, gray_id, release_id, mode, status, steps, step, step_started_at, observe, min_passes,
		passes, fails, unknown_since, last_eval_at, last_result, message, rev, created_by, created_at, updated_at)
		VALUES(?,?,?,?,?,?, 'watch', 'running', '[]', 0, ?, 0, 0, 0, 0, 0, 0, '', '', 0, 'metric-gate', ?, ?)`,
		sc.App, sc.Env, sc.Cluster, sc.NS, grayID, releaseID, ms(s.now()), ts, ts); err != nil {
		return err
	}
	return tx.Commit()
}

var gatePrincipal = &Principal{User: "metric-gate", Display: "指标门禁"}

// evalRollout evaluates one rollout if it is due and applies what the
// result calls for.
func (s *Service) evalRollout(id int64, now time.Time) (bool, error) {
	r, err := s.rolloutByID(s.DB, id)
	if err != nil || r == nil || !r.Live() {
		return false, err
	}
	sc := r.Scope
	g, err := s.grayRow(s.DB, sc)
	if err != nil {
		return false, err
	}
	if g == nil || g.ID != r.GrayID || g.ReleaseID != r.ReleaseID {
		// ended outside a transaction that knew about rollouts (it should
		// not happen; the gray paths end rollouts themselves)
		return false, s.closeRollout(r, RolloutEnded, "灰度已经结束")
	}
	gate, err := s.metricGate(s.DB, sc.App, sc.Env, sc.NS)
	if err != nil {
		return false, err
	}
	if gate == nil || !gate.Enabled {
		if r.Mode == RolloutAuto && r.Status == RolloutRunning {
			return false, s.applyRollout(r, g, nil, now, rolloutChange{status: RolloutPaused, msg: "指标门禁被关闭，自动放量已暂停", event: "rollout-paused", action: "pause"})
		}
		if r.Mode == RolloutWatch {
			return false, s.closeRollout(r, RolloutEnded, "指标门禁被关闭")
		}
		return false, nil
	}
	if r.lastEval > 0 && ms(now) < r.lastEval+int64(gate.Interval)*1000 {
		return false, nil
	}
	ev := s.evaluate(context.Background(), gate, sc, now)
	ch := decide(r, gate, ev.Result, now)
	if ch.action == "step" || ch.action == "promote" {
		if rg, err := s.gateAt(nil, sc, now); err != nil {
			return false, err
		} else if !rg.Open {
			ch = rolloutChange{msg: "到了放量时间，但" + rg.Message + "，等允许发布时再继续", hold: true}
		}
	}
	if ch.hold && ch.msg == r.Message {
		ch.msg = "" // keep the message, don't rewrite it every round
	}
	return true, s.applyRollout(r, g, &ev, now, ch)
}

// rolloutChange is what one evaluation does to a rollout.
type rolloutChange struct {
	action string // "" | abort | pause | unknown-pause | step | promote
	status string // new status, "" to keep
	msg    string // new message ("" keeps it unless hold is false and status changes)
	event  string // webhook event
	hold   bool   // a step was due but the release gate is closed
}

// decide is the rollout's state machine; it only reads.
func decide(r *Rollout, g *MetricGate, result string, now time.Time) rolloutChange {
	passes, fails := r.Passes, r.Fails
	switch result {
	case GatePass:
		passes, fails = passes+1, 0
	case GateFail:
		passes, fails = 0, fails+1
	}
	if fails >= g.FailAfter {
		if g.OnFail == OnFailAbort {
			return rolloutChange{action: "abort", status: RolloutAborted, event: "gate-fail",
				msg: fmt.Sprintf("指标门禁连续 %d 次判定失败，已自动撤销灰度", fails)}
		}
		if r.Status == RolloutRunning {
			return rolloutChange{action: "pause", status: RolloutPaused, event: "gate-fail",
				msg: fmt.Sprintf("指标门禁连续 %d 次判定失败，已暂停，等人工处理", fails)}
		}
		return rolloutChange{}
	}
	if r.Status != RolloutRunning || r.Mode != RolloutAuto {
		return rolloutChange{}
	}
	if result == GateUnknown {
		since := r.unknownSince
		if since == 0 {
			since = ms(now)
		}
		if ms(now)-since >= int64(g.UnknownTimeout)*1000 {
			return rolloutChange{action: "unknown-pause", status: RolloutPaused, event: "rollout-paused",
				msg: fmt.Sprintf("已经连续 %s拿不到指标，自动放量已暂停，灰度保持不变，请人工判断后继续或处理", humanDur(time.Duration(ms(now)-since)*time.Millisecond))}
		}
		return rolloutChange{}
	}
	if result == GatePass && passes >= r.MinPasses && ms(now) >= r.stepStarted+int64(r.Observe)*1000 && r.Step+1 < len(r.Steps) {
		if r.Steps[r.Step+1] == 100 {
			return rolloutChange{action: "promote", status: RolloutSucceeded, event: "rollout-done", msg: "每一步都通过了指标门禁，已自动全量"}
		}
		return rolloutChange{action: "step", event: "rollout-step", msg: fmt.Sprintf("放量到 %d%%", r.Steps[r.Step+1])}
	}
	return rolloutChange{}
}

func humanDur(d time.Duration) string {
	switch {
	case d >= time.Hour:
		return fmt.Sprintf("%d 小时 %d 分钟", int(d.Hours()), int(d.Minutes())%60)
	case d >= time.Minute:
		return fmt.Sprintf("%d 分钟", int(d.Minutes()))
	}
	return fmt.Sprintf("%d 秒", int(d.Seconds()))
}

// applyRollout records an evaluation and performs ch in one transaction,
// if the rollout and its gray are still what r and g say.
func (s *Service) applyRollout(r *Rollout, g *Gray, ev *GateEval, now time.Time, ch rolloutChange) error {
	sc := r.Scope
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	cur, err := s.grayRow(tx, sc)
	if err != nil {
		return err
	}
	if cur == nil || cur.ID != g.ID || cur.ReleaseID != g.ReleaseID {
		return nil // changed under us; the next round sees it
	}
	passes, fails, unknownSince := r.Passes, r.Fails, r.unknownSince
	result := r.LastResult
	evalAt := r.lastEval
	if ev != nil {
		result, evalAt = ev.Result, ms(now)
		switch ev.Result {
		case GatePass:
			passes, fails, unknownSince = passes+1, 0, 0
		case GateFail:
			passes, fails, unknownSince = 0, fails+1, 0
		case GateUnknown:
			if unknownSince == 0 {
				unknownSince = ms(now)
			}
		}
	}
	status, mode, step, stepStarted := r.Status, r.Mode, r.Step, r.stepStarted
	msg := r.Message
	if ch.msg != "" {
		msg = ch.msg
	}
	var rel *Release
	percent := r.Percent
	switch ch.action {
	case "abort":
		if _, err := tx.Exec(`UPDATE grays SET status = 'aborted', updated_at = ? WHERE id = ?`, s.ts(), g.ID); err != nil {
			return err
		}
	case "pause", "unknown-pause":
		fails = 0
	case "step":
		step, stepStarted, passes, fails = step+1, ms(now), 0, 0
		percent = r.Steps[step]
		rules := g.Rules
		rules.Percent = percent
		rb, _ := json.Marshal(rules)
		if _, err := tx.Exec(`UPDATE grays SET rules = ?, updated_at = ? WHERE id = ?`, string(rb), s.ts(), g.ID); err != nil {
			return err
		}
	case "promote":
		percent = 100
		gr, err := s.releaseByID(tx, g.ReleaseID)
		if err != nil {
			return err
		}
		src := gr.ID
		comment := gr.Comment
		if comment == "" {
			comment = "自动放量：" + stepsText(r.Steps)
		}
		if rel, err = s.insertRelease(tx, sc, "自动全量 (来自 v"+itoa(gr.Version)+")", comment, "promote", gr.Content, gr.Secrets, &src, gatePrincipal.Name(), true); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE grays SET status = 'promoted', updated_at = ? WHERE id = ?`, s.ts(), g.ID); err != nil {
			return err
		}
	}
	if ch.status != "" {
		status = ch.status
	}
	if ch.action == "" && !ch.hold && strings.HasPrefix(msg, "到了放量时间") {
		msg = "" // no longer held by a window or freeze
	}
	res, err := tx.Exec(`UPDATE rollouts SET status = ?, mode = ?, step = ?, step_started_at = ?, passes = ?, fails = ?, unknown_since = ?, last_eval_at = ?,
		last_result = ?, message = ?, rev = rev + 1, updated_at = ? WHERE id = ? AND rev = ?`,
		status, mode, step, stepStarted, passes, fails, unknownSince, evalAt, result, msg, s.ts(), r.ID, r.rev)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil // a person changed it meanwhile; their change wins
	}
	if ev != nil {
		ev.Action, ev.Message = ch.action, ch.msg
		if ch.hold {
			ev.Action = "hold"
		}
		d, _ := json.Marshal(struct {
			Checks  []CheckResult `json:"checks"`
			Alerts  []string      `json:"alerts,omitempty"`
			Message string        `json:"message,omitempty"`
			Gray    int           `json:"grayInstances"`
		}{ev.Checks, ev.Alerts, ev.Message, ev.Gray})
		if _, err := tx.Exec(`INSERT INTO gate_evals(rollout_id, eval_at, result, action, detail) VALUES(?,?,?,?,?)`, r.ID, ms(now), ev.Result, ev.Action, string(d)); err != nil {
			return err
		}
	}
	if ch.event != "" {
		if err := s.enqueueEvent(tx, sc, ch.event, rel, hookExtra{Percent: percent, Message: msg}); err != nil {
			return err
		}
	}
	switch ch.action {
	case "abort":
		if err := s.enqueueWebhooks(tx, sc, "abort", nil); err != nil {
			return err
		}
	case "promote":
		if err := s.enqueueWebhooks(tx, sc, "promote", rel); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if ev != nil {
		s.Metrics.GateEvals.Add(1)
		switch ev.Result {
		case GateFail:
			s.Metrics.GateFails.Add(1)
		case GateUnknown:
			s.Metrics.GateUnknown.Add(1)
		}
		s.pruneEvals(r.ID)
	}
	detail := map[string]any{"rolloutId": r.ID, "grayVersion": g.Version, "percent": percent, "message": msg}
	if ev != nil {
		detail["checks"] = ev.Checks
	}
	switch ch.action {
	case "abort":
		s.Metrics.GateAborts.Add(1)
		s.audit(gatePrincipal, "gate.abort", sc, detail)
		s.released(sc, "abort", nil)
	case "pause", "unknown-pause":
		s.audit(gatePrincipal, "rollout.pause", sc, detail)
		s.pokeWebhooks()
	case "step":
		s.audit(gatePrincipal, "rollout.step", sc, detail)
		s.released(sc, "gray", nil)
	case "promote":
		detail["releaseId"] = rel.ID
		s.audit(gatePrincipal, "gray.promote", sc, detail)
		s.released(sc, "promote", rel)
	default:
		if ch.event != "" {
			s.pokeWebhooks()
		}
	}
	return nil
}

// closeRollout marks a rollout finished without touching its gray.
func (s *Service) closeRollout(r *Rollout, status, msg string) error {
	_, err := s.DB.Exec(`UPDATE rollouts SET status = ?, message = ?, rev = rev + 1, updated_at = ? WHERE id = ? AND rev = ?`, status, msg, s.ts(), r.ID, r.rev)
	return err
}

// pruneEvals keeps the latest 200 evaluations of a rollout.
func (s *Service) pruneEvals(id int64) {
	var cut int64
	if err := s.DB.QueryRow(`SELECT id FROM gate_evals WHERE rollout_id = ? ORDER BY id DESC LIMIT 1 OFFSET 200`, id).Scan(&cut); err != nil {
		return
	}
	_, _ = s.DB.Exec(`DELETE FROM gate_evals WHERE rollout_id = ? AND id <= ?`, id, cut)
}

// ---------- alerts ----------

// Alert is one alert of an Alertmanager webhook. Labels dbollo_env and
// dbollo_namespace say which gate it belongs to (dbollo_app may repeat
// the token's app).
type Alert struct {
	Status      string            `json:"status"` // firing | resolved
	Labels      map[string]string `json:"labels"`
	Annotations map[string]string `json:"annotations"`
	StartsAt    string            `json:"startsAt"`
	EndsAt      string            `json:"endsAt"`
	Fingerprint string            `json:"fingerprint"`
}

// AlertResult says what happened to a batch of alerts.
type AlertResult struct {
	Accepted int      `json:"accepted"`
	Ignored  int      `json:"ignored"`
	Reasons  []string `json:"reasons,omitempty"`
}

// ReceiveAlerts records alerts from Alertmanager (or anything that posts
// the same JSON) for p's app. A firing alert fails the gate of its
// namespace until it resolves or its endsAt passes.
func (s *Service) ReceiveAlerts(p *Principal, alerts []Alert) (*AlertResult, error) {
	if p.TokenApp == "" || p.Scope != ScopeAlerts {
		return nil, ErrForbidden
	}
	out := &AlertResult{}
	reject := func(why string) {
		out.Ignored++
		if len(out.Reasons) < 10 {
			out.Reasons = append(out.Reasons, why)
		}
	}
	now := s.now()
	for _, a := range alerts {
		app, env, ns := a.Labels["dbollo_app"], a.Labels["dbollo_env"], a.Labels["dbollo_namespace"]
		if app == "" {
			app = p.TokenApp
		}
		name := a.Labels["alertname"]
		if name == "" {
			name = "alert"
		}
		switch {
		case app != p.TokenApp:
			reject(name + "：dbollo_app 不是这个令牌的应用")
			continue
		case env == "" || ns == "":
			reject(name + "：缺少 dbollo_env 或 dbollo_namespace 标签")
			continue
		case p.TokenEnv != "" && p.TokenEnv != env:
			reject(name + "：令牌只能用于 " + p.TokenEnv + " 环境")
			continue
		}
		fp := a.Fingerprint
		if fp == "" {
			b, _ := json.Marshal(a.Labels)
			fp = fmt.Sprintf("%x", fnv64(b))
		}
		fp = clip(fp, 120)
		if a.Status == "resolved" {
			if _, err := s.DB.Exec(`DELETE FROM gate_alerts WHERE app_id = ? AND env = ? AND ns = ? AND fingerprint = ?`, app, env, ns, fp); err != nil {
				return nil, err
			}
			out.Accepted++
			continue
		}
		ends := now.Add(5 * time.Minute)
		if t, err := time.Parse(time.RFC3339, a.EndsAt); err == nil && t.After(now) && t.Before(now.Add(24*time.Hour)) {
			ends = t
		}
		if _, err := s.DB.Exec(`INSERT INTO gate_alerts(app_id, env, ns, fingerprint, name, ends_at, updated_at) VALUES(?,?,?,?,?,?,?)
			ON CONFLICT(app_id, env, ns, fingerprint) DO UPDATE SET name = excluded.name, ends_at = excluded.ends_at, updated_at = excluded.updated_at`,
			app, env, ns, fp, clip(name, 200), ms(ends), ms(now)); err != nil {
			return nil, err
		}
		out.Accepted++
	}
	_, _ = s.DB.Exec(`DELETE FROM gate_alerts WHERE ends_at < ?`, ms(now.Add(-time.Hour)))
	return out, nil
}

func (s *Service) firingAlerts(sc Scope, now time.Time) ([]string, error) {
	rows, err := s.DB.Query(`SELECT name FROM gate_alerts WHERE app_id = ? AND env = ? AND ns = ? AND ends_at > ? ORDER BY name`, sc.App, sc.Env, sc.NS, ms(now))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	seen := map[string]bool{}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	return out, rows.Err()
}

func fnv64(b []byte) uint64 {
	h := uint64(14695981039346656037)
	for _, c := range b {
		h ^= uint64(c)
		h *= 1099511628211
	}
	return h
}

package core

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeSource answers every query with the value (or error) set last.
type fakeSource struct {
	mu      sync.Mutex
	name    string
	v       float64
	err     error
	queries []string
}

func (f *fakeSource) Name() string { return f.name }
func (f *fakeSource) Kind() string { return "fake" }
func (f *fakeSource) Query(_ context.Context, q string) (float64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queries = append(f.queries, q)
	return f.v, f.err
}
func (f *fakeSource) set(v float64, err error) {
	f.mu.Lock()
	f.v, f.err = v, err
	f.mu.Unlock()
}
func (f *fakeSource) last() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.queries) == 0 {
		return ""
	}
	return f.queries[len(f.queries)-1]
}

type gateEnv struct {
	s     *Service
	admin *Principal
	sc    Scope
	src   *fakeSource
	clock time.Time
	v1    *Release
	v2    *Release
}

// newGateEnv: order-service DEV application with v1 live, v2 in gray at
// 5%, a fake "default" source and a clock tests move by hand.
func newGateEnv(t *testing.T) *gateEnv {
	t.Helper()
	s, admin := newTestService(t)
	e := &gateEnv{s: s, admin: admin, sc: Scope{"order-service", "DEV", "default", "application"}, src: &fakeSource{name: "default"}}
	e.clock = time.Date(2026, 12, 23, 3, 0, 0, 0, time.UTC) // 11:00 Asia/Shanghai, a Wednesday
	s.now = func() time.Time { return e.clock }
	s.RegisterMetricSource(e.src)
	_, err := s.CreateApp(admin, App{ID: "order-service"})
	must(t, err)
	must(t, s.SetItem(admin, e.sc, ItemInput{Key: "feature.x", Value: str("off")}))
	r, err := s.Publish(admin, e.sc, PublishInput{Title: "v1"})
	must(t, err)
	e.v1 = r.Release
	must(t, s.SetItem(admin, e.sc, ItemInput{Key: "feature.x", Value: str("on")}))
	r, err = s.Publish(admin, e.sc, PublishInput{Title: "v2", Gray: &GrayRules{Percent: 5, Labels: []string{"canary"}}})
	must(t, err)
	e.v2 = r.Release
	// two instances: one gray by label, one not
	_, err = s.FetchConfig(e.sc, ClientInfo{ID: "pod-a", IP: "10.0.0.1", Labels: []string{"canary"}}, false)
	must(t, err)
	_, err = s.FetchConfig(e.sc, ClientInfo{ID: "pod-b", IP: "10.0.0.2"}, false)
	must(t, err)
	return e
}

func (e *gateEnv) gate(t *testing.T, mod func(g *MetricGate)) *MetricGate {
	t.Helper()
	g := MetricGate{Enabled: true, Checks: []MetricCheck{{Name: "5xx 比例", Query: `sum(rate(http_errors{pod=~"{{grayIDs}}"}[1m]))`, Op: "<", Threshold: 0.05}},
		Interval: 5, FailAfter: 2, UnknownTimeout: 60, Steps: []int{5, 20, 50, 100}, Observe: 10, MinPasses: 2}
	if mod != nil {
		mod(&g)
	}
	out, err := e.s.SetMetricGate(e.admin, e.sc, g)
	must(t, err)
	return out
}

// tick moves the clock and runs one gate round.
func (e *gateEnv) tick(d time.Duration) {
	e.clock = e.clock.Add(d)
	e.s.RunGates(e.clock)
}

func (e *gateEnv) state(t *testing.T) *RolloutState {
	t.Helper()
	st, err := e.s.GetRolloutState(e.admin, e.sc)
	must(t, err)
	return st
}

func (e *gateEnv) grayPercent(t *testing.T) int {
	t.Helper()
	g, err := e.s.grayRow(e.s.DB, e.sc)
	must(t, err)
	if g == nil {
		return -1
	}
	return g.Rules.Percent
}

func TestRolloutHealthyGoesToFull(t *testing.T) {
	e := newGateEnv(t)
	e.gate(t, nil)
	e.src.set(0.01, nil)
	ro, err := e.s.StartRollout(e.admin, e.sc, RolloutInput{})
	must(t, err)
	if ro.Mode != RolloutAuto || ro.Status != RolloutRunning || ro.Percent != 5 {
		t.Fatalf("started %+v", ro)
	}
	seen := []int{}
	for i := 0; i < 40 && e.grayPercent(t) != -1; i++ {
		if p := e.grayPercent(t); len(seen) == 0 || seen[len(seen)-1] != p {
			seen = append(seen, p)
		}
		e.tick(5 * time.Second)
	}
	if fmt.Sprint(seen) != "[5 20 50]" {
		t.Fatalf("percent went %v", seen)
	}
	st := e.state(t)
	if st.Rollout == nil || st.Rollout.Status != RolloutSucceeded {
		t.Fatalf("rollout %+v", st.Rollout)
	}
	head, err := e.s.headRelease(e.s.DB, e.sc)
	must(t, err)
	if head.Kind != "promote" || head.CreatedBy != "metric-gate" || *head.SourceID != e.v2.ID {
		t.Fatalf("head %+v", head)
	}
	cfg, err := e.s.FetchConfig(e.sc, ClientInfo{ID: "pod-b"}, false)
	must(t, err)
	if cfg.Configurations["feature.x"] != "on" {
		t.Fatalf("pod-b got %v", cfg.Configurations)
	}
	// the query had the gray instance filled in, escaped for PromQL
	if q := e.src.last(); !strings.Contains(q, `pod=~"pod-a"`) {
		t.Fatalf("query %s", q)
	}
	// each step waited its observation time and two passes
	if len(st.Evals) < 6 {
		t.Fatalf("only %d evaluations", len(st.Evals))
	}
	actions := auditActions(t, e.s, e.admin, "order-service")
	for _, want := range []string{"rollout.start", "rollout.step", "gray.promote"} {
		if !actions[want] {
			t.Fatalf("audit lacks %s: %v", want, actions)
		}
	}
}

func auditActions(t *testing.T, s *Service, p *Principal, app string) map[string]bool {
	t.Helper()
	rows, err := s.DB.Query(`SELECT action, actor FROM audit WHERE app_id = ?`, app)
	must(t, err)
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var a, by string
		must(t, rows.Scan(&a, &by))
		out[a] = true
	}
	return out
}

func TestGateAbortsOnBadMetrics(t *testing.T) {
	e := newGateEnv(t)
	e.gate(t, nil)
	e.src.set(0.01, nil)
	_, err := e.s.StartRollout(e.admin, e.sc, RolloutInput{})
	must(t, err)
	e.tick(5 * time.Second) // pass
	e.src.set(0.30, nil)    // gray instances start failing
	e.tick(5 * time.Second) // fail 1: nothing yet
	if e.grayPercent(t) != 5 {
		t.Fatal("one failure must not act (failAfter 2)")
	}
	e.tick(5 * time.Second) // fail 2: abort
	if e.grayPercent(t) != -1 {
		t.Fatal("gray should be aborted")
	}
	st := e.state(t)
	if st.Rollout.Status != RolloutAborted || !strings.Contains(st.Rollout.Message, "撤销") {
		t.Fatalf("rollout %+v", st.Rollout)
	}
	if st.Evals[0].Action != "abort" || st.Evals[0].Checks[0].Result != GateFail || *st.Evals[0].Checks[0].Value != 0.30 {
		t.Fatalf("last eval %+v", st.Evals[0])
	}
	cfg, err := e.s.FetchConfig(e.sc, ClientInfo{ID: "pod-a", Labels: []string{"canary"}}, false)
	must(t, err)
	if cfg.Configurations["feature.x"] != "off" {
		t.Fatal("gray instance should be back on v1")
	}
	head, _ := e.s.headRelease(e.s.DB, e.sc)
	if head.ID != e.v1.ID {
		t.Fatal("head must stay v1")
	}
	if !auditActions(t, e.s, e.admin, "order-service")["gate.abort"] {
		t.Fatal("no gate.abort audit")
	}
	// nothing left to evaluate
	if n := e.s.RunGates(e.clock.Add(time.Hour)); n != 0 {
		t.Fatalf("evaluated %d after abort", n)
	}
}

func TestGateUnknownNeverActsAndPauses(t *testing.T) {
	e := newGateEnv(t)
	e.gate(t, nil)
	e.src.set(0.01, nil)
	_, err := e.s.StartRollout(e.admin, e.sc, RolloutInput{})
	must(t, err)
	e.src.set(0, errors.New("连不上指标来源：connection refused"))
	for i := 0; i < 11; i++ { // 55s < 60s unknown timeout
		e.tick(5 * time.Second)
	}
	st := e.state(t)
	if st.Rollout.Status != RolloutRunning || e.grayPercent(t) != 5 {
		t.Fatalf("before timeout: %+v percent %d", st.Rollout, e.grayPercent(t))
	}
	if st.Rollout.LastResult != GateUnknown || st.Evals[0].Checks[0].Error == "" {
		t.Fatalf("eval %+v", st.Evals[0])
	}
	e.tick(5 * time.Second)
	e.tick(5 * time.Second)
	st = e.state(t)
	if st.Rollout.Status != RolloutPaused || !strings.Contains(st.Rollout.Message, "拿不到指标") {
		t.Fatalf("after timeout: %+v", st.Rollout)
	}
	// paused: an outage never aborts and never promotes, however long
	for i := 0; i < 50; i++ {
		e.tick(time.Minute)
	}
	if e.grayPercent(t) != 5 {
		t.Fatal("gray must stay as it was")
	}
	// metrics back: still paused until a person resumes
	e.src.set(0.01, nil)
	for i := 0; i < 5; i++ {
		e.tick(5 * time.Second)
	}
	if e.state(t).Rollout.Status != RolloutPaused || e.grayPercent(t) != 5 {
		t.Fatal("must wait for a person")
	}
	_, err = e.s.ResumeRollout(e.admin, e.sc)
	must(t, err)
	for i := 0; i < 2; i++ { // the step's observation starts again: 10s and two passes
		e.tick(5 * time.Second)
	}
	if e.grayPercent(t) != 20 {
		t.Fatalf("after resume percent %d", e.grayPercent(t))
	}
}

func TestGatePauseOnFailOption(t *testing.T) {
	e := newGateEnv(t)
	e.gate(t, func(g *MetricGate) { g.OnFail = OnFailPause })
	e.src.set(0.9, nil)
	_, err := e.s.StartRollout(e.admin, e.sc, RolloutInput{})
	must(t, err)
	e.tick(5 * time.Second)
	e.tick(5 * time.Second)
	st := e.state(t)
	if st.Rollout.Status != RolloutPaused || e.grayPercent(t) != 5 {
		t.Fatalf("%+v percent %d", st.Rollout, e.grayPercent(t))
	}
}

func TestGateWatchesGrayWithoutRollout(t *testing.T) {
	e := newGateEnv(t)
	e.gate(t, func(g *MetricGate) { g.FailAfter = 1 })
	e.src.set(0.01, nil)
	e.tick(time.Second)
	st := e.state(t)
	if st.Rollout == nil || st.Rollout.Mode != RolloutWatch || st.Rollout.LastResult != GatePass {
		t.Fatalf("watch %+v", st.Rollout)
	}
	// watching never raises the percentage
	for i := 0; i < 10; i++ {
		e.tick(time.Minute)
	}
	if e.grayPercent(t) != 5 {
		t.Fatal("a watch must not change the gray")
	}
	e.src.set(1, nil)
	e.tick(5 * time.Second)
	if e.grayPercent(t) != -1 {
		t.Fatal("a failing watch should abort")
	}
}

func TestRolloutHeldByFreeze(t *testing.T) {
	e := newGateEnv(t)
	e.gate(t, nil)
	e.src.set(0.01, nil)
	_, err := e.s.StartRollout(e.admin, e.sc, RolloutInput{})
	must(t, err)
	f, err := e.s.CreateFreeze(e.admin, Freeze{App: "order-service", StartAt: e.clock.Format(time.RFC3339), EndAt: e.clock.Add(time.Hour).Format(time.RFC3339), Reason: "大促"})
	must(t, err)
	for i := 0; i < 10; i++ {
		e.tick(5 * time.Second)
	}
	st := e.state(t)
	if e.grayPercent(t) != 5 || !strings.Contains(st.Rollout.Message, "冻结") {
		t.Fatalf("freeze: percent %d, %q", e.grayPercent(t), st.Rollout.Message)
	}
	// aborting is still allowed during a freeze
	must(t, e.s.CancelFreeze(e.admin, f.ID))
	e.tick(5 * time.Second)
	if e.grayPercent(t) != 20 || e.state(t).Rollout.Message == st.Rollout.Message {
		t.Fatalf("after freeze: percent %d %q", e.grayPercent(t), e.state(t).Rollout.Message)
	}
}

func TestPeopleOverrideTheRollout(t *testing.T) {
	e := newGateEnv(t)
	e.gate(t, nil)
	e.src.set(0.01, nil)
	_, err := e.s.StartRollout(e.admin, e.sc, RolloutInput{})
	must(t, err)
	if _, err := e.s.StartRollout(e.admin, e.sc, RolloutInput{}); err == nil {
		t.Fatal("second start accepted")
	}
	// a hand edit of the rules pauses it
	must(t, e.s.UpdateGrayRules(e.admin, e.sc, GrayRules{Percent: 30}, Override{}))
	st := e.state(t)
	if st.Rollout.Status != RolloutPaused || !strings.Contains(st.Rollout.Message, "手动修改") {
		t.Fatalf("%+v", st.Rollout)
	}
	for i := 0; i < 10; i++ {
		e.tick(5 * time.Second)
	}
	if e.grayPercent(t) != 30 {
		t.Fatal("paused rollout changed the rules")
	}
	// stop: back to watching, gray stays
	_, err = e.s.StopRollout(e.admin, e.sc)
	must(t, err)
	st = e.state(t)
	if st.Rollout.Mode != RolloutWatch || st.Rollout.Status != RolloutRunning {
		t.Fatalf("%+v", st.Rollout)
	}
	// start again, then a person promotes by hand: the rollout ends
	_, err = e.s.StartRollout(e.admin, e.sc, RolloutInput{Steps: []int{40, 100}})
	must(t, err)
	if e.grayPercent(t) != 40 {
		t.Fatal("start must apply the first step")
	}
	_, err = e.s.PromoteGray(e.admin, e.sc, Override{})
	must(t, err)
	st = e.state(t)
	if st.Rollout.Status != RolloutEnded || !strings.Contains(st.Rollout.Message, "手动全量") {
		t.Fatalf("%+v", st.Rollout)
	}
	// a new gray gets a fresh watch; republishing the gray ends the old one
	must(t, e.s.SetItem(e.admin, e.sc, ItemInput{Key: "feature.x", Value: str("v3")}))
	_, err = e.s.Publish(e.admin, e.sc, PublishInput{Gray: &GrayRules{Percent: 10}})
	must(t, err)
	e.tick(time.Second)
	first := e.state(t).Rollout
	must(t, e.s.SetItem(e.admin, e.sc, ItemInput{Key: "feature.x", Value: str("v4")}))
	_, err = e.s.Publish(e.admin, e.sc, PublishInput{Gray: &GrayRules{Percent: 10}})
	must(t, err)
	old, _ := e.s.rolloutByID(e.s.DB, first.ID)
	if old.Status != RolloutEnded {
		t.Fatalf("republish left %+v", old)
	}
	e.tick(time.Minute)
	if cur := e.state(t).Rollout; cur == nil || cur.ID == first.ID || !cur.Live() {
		t.Fatalf("new watch %+v", cur)
	}
}

func TestRolloutPermissions(t *testing.T) {
	e := newGateEnv(t)
	ed := addUser(t, e.s, e.admin, "ed")
	must(t, e.s.SetMember(e.admin, "order-service", "ed", RoleEditor))
	if _, err := e.s.SetMetricGate(ed, e.sc, MetricGate{Enabled: true, Alerts: true}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("editor changed the gate: %v", err)
	}
	if _, err := e.s.StartRollout(e.admin, e.sc, RolloutInput{}); err == nil || !strings.Contains(err.Error(), "门禁") {
		t.Fatalf("rollout without a gate: %v", err)
	}
	e.gate(t, nil)
	must(t, e.s.UpdateNamespace(e.admin, Namespace{App: "order-service", Name: "application", RequireApproval: true}))
	if _, err := e.s.StartRollout(ed, e.sc, RolloutInput{}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("editor started a rollout that will promote an approval namespace: %v", err)
	}
	st, err := e.s.GetRolloutState(ed, e.sc)
	must(t, err)
	if st.CanEdit || st.CanDrive {
		t.Fatalf("editor flags %+v", st)
	}
	_, err = e.s.StartRollout(e.admin, e.sc, RolloutInput{})
	must(t, err)
	_, err = e.s.PauseRollout(ed, e.sc)
	must(t, err) // anyone who may edit may stop it
	if _, err := e.s.ResumeRollout(ed, e.sc); !errors.Is(err, ErrForbidden) {
		t.Fatalf("editor resumed: %v", err)
	}
	// a source the server doesn't have
	if _, err := e.s.SetMetricGate(e.admin, e.sc, MetricGate{Enabled: true, Source: "nope", Checks: []MetricCheck{{Query: "up", Op: "<", Threshold: 1}}}); err == nil {
		t.Fatal("unknown source accepted")
	}
}

func TestGateValidation(t *testing.T) {
	for _, g := range []MetricGate{
		{Enabled: true},
		{Checks: []MetricCheck{{Query: "", Op: "<"}}},
		{Checks: []MetricCheck{{Query: "up", Op: "=="}}},
		{Steps: []int{10, 50}},
		{Steps: []int{50, 10, 100}},
		{Steps: []int{100}},
		{Interval: 2},
		{OnFail: "rollback"},
		{Interval: 60, UnknownTimeout: 30},
	} {
		if err := g.normalize(); err == nil {
			t.Fatalf("accepted %+v", g)
		}
	}
	g := MetricGate{Enabled: true, Alerts: true}
	must(t, g.normalize())
	if g.Interval != 30 || g.FailAfter != 2 || fmt.Sprint(g.Steps) != "[1 10 50 100]" || g.OnFail != OnFailAbort {
		t.Fatalf("defaults %+v", g)
	}
}

func TestAlertsFailTheGate(t *testing.T) {
	e := newGateEnv(t)
	e.gate(t, func(g *MetricGate) { g.Checks = nil; g.Alerts = true; g.FailAfter = 1 })
	tok, err := e.s.CreateToken(e.admin, "order-service", "am", ScopeAlerts, "")
	must(t, err)
	p, err := e.s.AlertTokenPrincipal(tok.Secret)
	must(t, err)
	if _, err := e.s.TokenPrincipal(tok.Secret); err == nil {
		t.Fatal("an alerts token must not reach the management API")
	}
	e.tick(time.Second)
	if e.state(t).Rollout.LastResult != GatePass {
		t.Fatal("no alert should pass")
	}
	res, err := e.s.ReceiveAlerts(p, []Alert{
		{Status: "firing", Labels: map[string]string{"alertname": "HighErrorRate", "dbollo_env": "DEV", "dbollo_namespace": "application"}, Fingerprint: "f1"},
		{Status: "firing", Labels: map[string]string{"alertname": "Other", "dbollo_app": "pay", "dbollo_env": "DEV", "dbollo_namespace": "application"}},
		{Status: "firing", Labels: map[string]string{"alertname": "NoNS", "dbollo_env": "DEV"}},
	})
	must(t, err)
	if res.Accepted != 1 || res.Ignored != 2 {
		t.Fatalf("%+v", res)
	}
	e.tick(30 * time.Second)
	if e.grayPercent(t) != -1 {
		t.Fatal("a firing alert should abort")
	}
	ev := e.state(t).Evals[0]
	if len(ev.Alerts) != 1 || ev.Alerts[0] != "HighErrorRate" {
		t.Fatalf("%+v", ev)
	}
	// resolved alerts are dropped
	_, err = e.s.ReceiveAlerts(p, []Alert{{Status: "resolved", Labels: map[string]string{"alertname": "HighErrorRate", "dbollo_env": "DEV", "dbollo_namespace": "application"}, Fingerprint: "f1"}})
	must(t, err)
	names, err := e.s.firingAlerts(e.sc, e.clock)
	must(t, err)
	if len(names) != 0 {
		t.Fatal(names)
	}
}

func TestGateDisabledPausesRollout(t *testing.T) {
	e := newGateEnv(t)
	g := e.gate(t, nil)
	e.src.set(0.01, nil)
	_, err := e.s.StartRollout(e.admin, e.sc, RolloutInput{})
	must(t, err)
	g.Enabled = false
	_, err = e.s.SetMetricGate(e.admin, e.sc, *g)
	must(t, err)
	e.tick(time.Minute)
	if st := e.state(t); st.Rollout.Status != RolloutPaused {
		t.Fatalf("%+v", st.Rollout)
	}
}

// Two replicas (or two goroutines on SQLite) evaluating the same rollout
// at the moment a promotion is due promote it exactly once.
func TestRolloutPromotesOnce(t *testing.T) {
	a, b, admin := twoWriters(t)
	clock := time.Date(2026, 12, 23, 3, 0, 0, 0, time.UTC)
	for _, s := range []*Service{a, b} {
		s.now = func() time.Time { return clock }
		s.RegisterMetricSource(&fakeSource{name: "default", v: 0})
	}
	sc := Scope{"order-service", "DEV", "default", "application"}
	_, err := a.CreateApp(admin, App{ID: "order-service"})
	must(t, err)
	must(t, a.SetItem(admin, sc, ItemInput{Key: "k", Value: str("1")}))
	_, err = a.Publish(admin, sc, PublishInput{})
	must(t, err)
	must(t, a.SetItem(admin, sc, ItemInput{Key: "k", Value: str("2")}))
	_, err = a.Publish(admin, sc, PublishInput{Gray: &GrayRules{Percent: 50}})
	must(t, err)
	_, err = a.SetMetricGate(admin, sc, MetricGate{Enabled: true, Checks: []MetricCheck{{Query: "x", Op: "<", Threshold: 1}}, Interval: 5, Observe: 10, MinPasses: 1, Steps: []int{50, 100}})
	must(t, err)
	ro, err := a.StartRollout(admin, sc, RolloutInput{})
	must(t, err)
	clock = clock.Add(5 * time.Second)
	_, err = a.evalRollout(ro.ID, clock) // pass 1
	must(t, err)
	clock = clock.Add(10 * time.Second)
	var wg sync.WaitGroup
	for _, s := range []*Service{a, b, a, b} {
		wg.Add(1)
		go func(s *Service) {
			defer wg.Done()
			if _, err := s.evalRollout(ro.ID, clock); err != nil {
				t.Error(err)
			}
		}(s)
	}
	wg.Wait()
	var n int
	must(t, a.DB.QueryRow(`SELECT COUNT(*) FROM releases WHERE app_id = ? AND kind = 'promote'`, "order-service").Scan(&n))
	if n != 1 {
		t.Fatalf("%d promotions", n)
	}
	r, _ := a.rolloutByID(a.DB, ro.ID)
	if r.Status != RolloutSucceeded {
		t.Fatalf("%+v", r)
	}
}

func TestGateQueryVars(t *testing.T) {
	sc := Scope{"pay", "PRO", "default", "app.yaml"}
	v := gateVars(sc, []Instance{{ID: "pod-1.a", IP: "10.0.0.1", Gray: true}, {ID: `we"ird\id`, IP: "10.0.0.2"}, {ID: "pod-3", IP: "10.0.0.1", Gray: true}})
	q := expandQuery(`x{app="{{app}}",env="{{ env }}",pod=~"{{grayIDs}}",ip=~"{{grayIPs}}",other=~"{{stableIDs}}",n="{{namespace}}"} {{unknown}}`, v)
	want := `x{app="pay",env="PRO",pod=~"pod-1\\.a|pod-3",ip=~"10\\.0\\.0\\.1",other=~"we\"ird\\\\id",n="app.yaml"} {{unknown}}`
	if q != want {
		t.Fatalf("\n%s\n%s", q, want)
	}
	if gateVars(sc, nil)["grayIDs"] != "__none__" {
		t.Fatal("empty set must match nothing")
	}
}

func TestPrometheusSource(t *testing.T) {
	answers := map[string]string{
		"one":   `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1,"0.25"]}]}}`,
		"none":  `{"status":"success","data":{"resultType":"vector","result":[]}}`,
		"two":   `{"status":"success","data":{"resultType":"vector","result":[{"value":[1,"1"]},{"value":[1,"2"]}]}}`,
		"nan":   `{"status":"success","data":{"resultType":"vector","result":[{"value":[1,"NaN"]}]}}`,
		"sc":    `{"status":"success","data":{"resultType":"scalar","result":[1,"3"]}}`,
		"bad":   `{"status":"error","errorType":"bad_data","error":"parse error at char 3"}`,
		"range": `{"status":"success","data":{"resultType":"matrix","result":[]}}`,
	}
	var authMu sync.Mutex
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authMu.Lock()
		gotAuth = r.Header.Get("Authorization")
		authMu.Unlock()
		if r.URL.Path != "/prom/api/v1/query" {
			http.NotFound(w, r)
			return
		}
		q := r.URL.Query().Get("query")
		if q == "slow" {
			time.Sleep(300 * time.Millisecond)
		}
		if a, ok := answers[q]; ok {
			if q == "bad" {
				w.WriteHeader(400)
			}
			w.Write([]byte(a))
			return
		}
		w.WriteHeader(500)
		w.Write([]byte("boom"))
	}))
	defer srv.Close()
	t.Setenv("PROM_TOKEN", "s3cret")
	src, err := NewMetricSource(MetricSourceConfig{Name: "p", URL: srv.URL + "/prom/", Timeout: "100ms", BearerTokenEnv: "PROM_TOKEN"})
	must(t, err)
	ctx := context.Background()
	v, err := src.Query(ctx, "one")
	authMu.Lock()
	auth := gotAuth
	authMu.Unlock()
	if err != nil || v != 0.25 || auth != "Bearer s3cret" {
		t.Fatalf("one: %v %v %q", v, err, auth)
	}
	if v, err := src.Query(ctx, "sc"); err != nil || v != 3 {
		t.Fatalf("scalar: %v %v", v, err)
	}
	for _, q := range []string{"none", "nan"} {
		if _, err := src.Query(ctx, q); !errors.Is(err, ErrNoData) {
			t.Fatalf("%s: %v", q, err)
		}
	}
	var qe *QueryError
	for _, q := range []string{"two", "bad", "range"} {
		if _, err := src.Query(ctx, q); !errors.As(err, &qe) {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if _, err := src.Query(ctx, "slow"); err == nil || !strings.Contains(err.Error(), "超时") {
		t.Fatalf("slow: %v", err)
	}
	if _, err := src.Query(ctx, "other"); err == nil || strings.Contains(err.Error(), srv.URL) {
		t.Fatalf("500: %v", err)
	}
	srv.Close()
	if _, err := src.Query(ctx, "one"); err == nil || strings.Contains(err.Error(), "127.0.0.1") {
		t.Fatalf("down: %v", err)
	}
	if _, err := NewMetricSource(MetricSourceConfig{Name: "x", URL: "file:///etc/passwd"}); err == nil {
		t.Fatal("non-http url accepted")
	}
	cfg, err := LoadMetricSources("", "http://prom:9090")
	must(t, err)
	if len(cfg) != 1 || cfg[0].Name != "default" {
		t.Fatalf("%+v", cfg)
	}
}

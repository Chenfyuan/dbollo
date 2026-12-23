package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// ---------- metric sources for the metric gate ----------

// MetricSource answers one query with one number. The metric gate only
// knows this interface, so other sources (SDK reports in 2.0, a vendor's
// API) can be added next to Prometheus.
type MetricSource interface {
	Name() string
	Kind() string
	// Query returns the single value of q at the current time. It returns
	// ErrNoData when the query matched nothing (or the value is NaN);
	// any other error means the source could not answer.
	Query(ctx context.Context, q string) (float64, error)
}

// ErrNoData means a query ran but returned no usable value.
var ErrNoData = errors.New("没有数据")

// MetricSourceConfig is one entry of the metric sources file. Sources are
// set by whoever runs the server, never through the console: a gate only
// names a source, so app owners cannot point the server at an address of
// their choosing.
type MetricSourceConfig struct {
	Name    string `yaml:"name" json:"name"`
	Type    string `yaml:"type" json:"type"` // prometheus (default)
	URL     string `yaml:"url" json:"url"`
	Timeout string `yaml:"timeout" json:"timeout"` // default 5s
	// BearerTokenEnv / BearerTokenFile name where the token is, so the
	// file itself holds no secret. Same for BasicAuth.PasswordEnv.
	BearerTokenEnv  string `yaml:"bearerTokenEnv" json:"-"`
	BearerTokenFile string `yaml:"bearerTokenFile" json:"-"`
	BasicAuth       *struct {
		Username    string `yaml:"username"`
		PasswordEnv string `yaml:"passwordEnv"`
	} `yaml:"basicAuth" json:"-"`
	// Headers are sent with every query, e.g. X-Scope-OrgID for Mimir.
	Headers map[string]string `yaml:"headers" json:"-"`
}

// LoadMetricSources reads the sources file (YAML: sources: [...]). With
// path empty and DBOLLO_PROMETHEUS_URL set, that URL is the "default"
// source.
func LoadMetricSources(path, defaultURL string) ([]MetricSourceConfig, error) {
	var out []MetricSourceConfig
	if path != "" {
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("metric sources: %w", err)
		}
		var f struct {
			Sources []MetricSourceConfig `yaml:"sources"`
		}
		if err := yaml.Unmarshal(b, &f); err != nil {
			return nil, fmt.Errorf("metric sources %s: %w", path, err)
		}
		out = f.Sources
	}
	if defaultURL = strings.TrimSpace(defaultURL); defaultURL != "" {
		has := false
		for _, c := range out {
			if c.Name == "default" {
				has = true
			}
		}
		if !has {
			out = append(out, MetricSourceConfig{Name: "default", Type: "prometheus", URL: defaultURL})
		}
	}
	return out, nil
}

// NewMetricSource builds a source from its config.
func NewMetricSource(c MetricSourceConfig) (MetricSource, error) {
	if !nameRe.MatchString(c.Name) {
		return nil, fmt.Errorf("metric source name %q: use letters, digits, '.', '_' or '-'", c.Name)
	}
	switch c.Type {
	case "", "prometheus":
	default:
		return nil, fmt.Errorf("metric source %s: unknown type %q (only prometheus)", c.Name, c.Type)
	}
	u, err := url.Parse(strings.TrimRight(c.URL, "/"))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("metric source %s: url must be http(s)://host[:port][/path]", c.Name)
	}
	timeout := 5 * time.Second
	if c.Timeout != "" {
		if timeout, err = time.ParseDuration(c.Timeout); err != nil || timeout <= 0 {
			return nil, fmt.Errorf("metric source %s: bad timeout %q", c.Name, c.Timeout)
		}
	}
	p := &promSource{name: c.Name, base: u, client: &http.Client{Timeout: timeout,
		// a gate query never needs a redirect; following one could leave the configured host
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		headers: c.Headers}
	switch {
	case c.BearerTokenEnv != "":
		p.auth = "Bearer " + strings.TrimSpace(os.Getenv(c.BearerTokenEnv))
	case c.BearerTokenFile != "":
		b, err := os.ReadFile(c.BearerTokenFile)
		if err != nil {
			return nil, fmt.Errorf("metric source %s: %w", c.Name, err)
		}
		p.auth = "Bearer " + strings.TrimSpace(string(b))
	}
	if c.BasicAuth != nil {
		p.user, p.pass, p.basic = c.BasicAuth.Username, os.Getenv(c.BasicAuth.PasswordEnv), true
	}
	return p, nil
}

type promSource struct {
	name    string
	base    *url.URL
	client  *http.Client
	auth    string
	basic   bool
	user    string
	pass    string
	headers map[string]string
}

func (p *promSource) Name() string { return p.name }
func (p *promSource) Kind() string { return "prometheus" }

// Query runs an instant query. The answer must be a scalar or a vector of
// exactly one series; a gate compares one number with a threshold.
func (p *promSource) Query(ctx context.Context, q string) (float64, error) {
	u := *p.base
	u.Path = strings.TrimRight(u.Path, "/") + "/api/v1/query"
	u.RawQuery = url.Values{"query": {q}}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return 0, err
	}
	for k, v := range p.headers {
		req.Header.Set(k, v)
	}
	if p.auth != "" {
		req.Header.Set("Authorization", p.auth)
	}
	if p.basic {
		req.SetBasicAuth(p.user, p.pass)
	}
	resp, err := p.client.Do(req)
	if err != nil {
		// keep the address out of the message shown in the console
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		if errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), "Client.Timeout") {
			return 0, errors.New("指标来源超时")
		}
		return 0, fmt.Errorf("连不上指标来源：%s", shortErr(err))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var r struct {
		Status    string `json:"status"`
		ErrorType string `json:"errorType"`
		Error     string `json:"error"`
		Data      struct {
			ResultType string          `json:"resultType"`
			Result     json.RawMessage `json:"result"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return 0, fmt.Errorf("指标来源返回了 HTTP %d，不是 Prometheus 的查询结果", resp.StatusCode)
	}
	if r.Status != "success" {
		if r.ErrorType == "bad_data" {
			return 0, &QueryError{Msg: "查询语句有误：" + clip(r.Error, 300)}
		}
		return 0, fmt.Errorf("查询失败（HTTP %d）：%s", resp.StatusCode, clip(r.Error, 300))
	}
	var v []any
	switch r.Data.ResultType {
	case "scalar":
		if err := json.Unmarshal(r.Data.Result, &v); err != nil {
			return 0, err
		}
	case "vector":
		var vec []struct {
			Value []any `json:"value"`
		}
		if err := json.Unmarshal(r.Data.Result, &vec); err != nil {
			return 0, err
		}
		if len(vec) == 0 {
			return 0, ErrNoData
		}
		if len(vec) > 1 {
			return 0, &QueryError{Msg: fmt.Sprintf("查询返回了 %d 条序列，门禁只能比较一个值，请用 sum、max 等聚合成一条", len(vec))}
		}
		v = vec[0].Value
	default:
		return 0, &QueryError{Msg: "查询结果是 " + r.Data.ResultType + "，门禁只接受即时查询的单个值（不要写区间选择器 [5m] 作为最外层）"}
	}
	if len(v) != 2 {
		return 0, errors.New("无法解析查询结果")
	}
	s, _ := v[1].(string)
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, errors.New("无法解析查询结果")
	}
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, ErrNoData
	}
	return f, nil
}

// QueryError is a mistake in the query itself, not an outage. It still
// counts as "unknown", but the console shows it so the owner fixes it.
type QueryError struct{ Msg string }

func (e *QueryError) Error() string { return e.Msg }

func shortErr(err error) string {
	m := err.Error()
	if i := strings.LastIndex(m, ": "); i >= 0 && i+2 < len(m) {
		m = m[i+2:]
	}
	return clip(m, 120)
}

// ---------- the service's sources ----------

func (s *Service) initMetricSources(cfg []MetricSourceConfig) error {
	s.sources = map[string]MetricSource{}
	for _, c := range cfg {
		src, err := NewMetricSource(c)
		if err != nil {
			return err
		}
		if _, dup := s.sources[c.Name]; dup {
			return fmt.Errorf("metric source %s is defined twice", c.Name)
		}
		s.sources[c.Name] = src
	}
	return nil
}

// RegisterMetricSource adds or replaces a source (tests, embedding).
func (s *Service) RegisterMetricSource(src MetricSource) {
	s.srcMu.Lock()
	defer s.srcMu.Unlock()
	if s.sources == nil {
		s.sources = map[string]MetricSource{}
	}
	s.sources[src.Name()] = src
}

func (s *Service) metricSource(name string) MetricSource {
	s.srcMu.RLock()
	defer s.srcMu.RUnlock()
	if name == "" {
		name = "default"
	}
	return s.sources[name]
}

// MetricSourceInfo is what the console shows about a source.
type MetricSourceInfo struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
}

// MetricSources lists the configured sources (names and kinds only).
func (s *Service) MetricSources() []MetricSourceInfo {
	s.srcMu.RLock()
	defer s.srcMu.RUnlock()
	out := []MetricSourceInfo{}
	for _, src := range s.sources {
		out = append(out, MetricSourceInfo{Name: src.Name(), Kind: src.Kind()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

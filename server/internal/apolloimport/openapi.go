package apolloimport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

// OpenAPISource reads Apollo through the Portal's Open API
// (/openapi/v1, token created under 开放平台授权管理).
type OpenAPISource struct {
	Portal string // e.g. http://apollo-portal:8070
	Token  string
	// Apps to read; empty means every app the token is authorized for.
	Apps []string
	// Envs to read (case-insensitive); empty means all.
	Envs []string
	// PublicOwners maps a public namespace name to its owning app, for
	// Apollo versions whose Open API cannot tell (before 2.5).
	PublicOwners map[string]string
	Concurrency  int
	Client       *http.Client
	Logf         func(format string, a ...any)
}

var errNotFound = errors.New("not found")

type openApp struct {
	AppID     string `json:"appId"`
	Name      string `json:"name"`
	OwnerName string `json:"ownerName"`
	OrgID     string `json:"orgId"`
}

type openEnvClusters struct {
	Env      string   `json:"env"`
	Clusters []string `json:"clusters"`
}

type openItem struct {
	Key     string `json:"key"`
	Value   string `json:"value"`
	Comment string `json:"comment"`
}

type openNamespace struct {
	AppID         string     `json:"appId"`
	ClusterName   string     `json:"clusterName"`
	NamespaceName string     `json:"namespaceName"`
	Comment       string     `json:"comment"`
	Format        string     `json:"format"`
	IsPublic      bool       `json:"isPublic"`
	Items         []openItem `json:"items"`
}

type openRelease struct {
	Name           string            `json:"name"`
	Comment        string            `json:"comment"`
	Configurations map[string]string `json:"configurations"`
	CreatedBy      string            `json:"dataChangeCreatedBy"`
	CreatedTime    string            `json:"dataChangeCreatedTime"`
}

type openAppNamespace struct {
	Name     string `json:"name"`
	AppID    string `json:"appId"`
	Format   string `json:"format"`
	IsPublic bool   `json:"isPublic"`
	Comment  string `json:"comment"`
}

func (s *OpenAPISource) logf(format string, a ...any) {
	if s.Logf != nil {
		s.Logf(format, a...)
	}
}

func (s *OpenAPISource) get(ctx context.Context, path string, out any) error {
	u := strings.TrimRight(s.Portal, "/") + "/openapi/v1" + path
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(attempt) * time.Second):
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", s.Token)
		req.Header.Set("Accept", "application/json")
		resp, err := s.Client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
		resp.Body.Close()
		if err != nil {
			lastErr = err
			continue
		}
		switch {
		case resp.StatusCode == http.StatusUnauthorized:
			return fmt.Errorf("Apollo Open API 拒绝了 token（401），请检查 token 是否正确、是否已授权")
		case resp.StatusCode == http.StatusForbidden:
			return fmt.Errorf("GET %s: token 没有这个应用的权限（403）", path)
		case resp.StatusCode == http.StatusNotFound, resp.StatusCode == http.StatusMethodNotAllowed:
			return errNotFound
		case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
			lastErr = fmt.Errorf("GET %s: HTTP %d %s", path, resp.StatusCode, snippet(body))
			continue
		case resp.StatusCode >= 400:
			return fmt.Errorf("GET %s: HTTP %d %s", path, resp.StatusCode, snippet(body))
		}
		if len(bytes.TrimSpace(body)) == 0 {
			return errNotFound // e.g. releases/latest of a never-published namespace
		}
		if err := json.Unmarshal(body, out); err != nil {
			return fmt.Errorf("GET %s: 无法解析返回内容: %w", path, err)
		}
		return nil
	}
	return lastErr
}

func snippet(b []byte) string {
	s := strings.TrimSpace(string(b))
	var e struct{ Message string }
	if json.Unmarshal(b, &e) == nil && e.Message != "" {
		s = e.Message
	}
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	return s
}

func esc(s string) string { return url.PathEscape(s) }

// Read builds a snapshot.
func (s *OpenAPISource) Read(ctx context.Context) (*Snapshot, error) {
	if s.Client == nil {
		s.Client = &http.Client{Timeout: 30 * time.Second}
	}
	if s.Concurrency <= 0 {
		s.Concurrency = 4
	}
	var apps []openApp
	if len(s.Apps) == 0 {
		if err := s.get(ctx, "/apps/authorized", &apps); err != nil {
			return nil, fmt.Errorf("列出 token 有权限的应用: %w", err)
		}
	} else {
		if err := s.get(ctx, "/apps?appIds="+url.QueryEscape(strings.Join(s.Apps, ",")), &apps); err != nil {
			return nil, fmt.Errorf("读取应用信息: %w", err)
		}
		found := map[string]bool{}
		for _, a := range apps {
			found[a.AppID] = true
		}
		for _, id := range s.Apps {
			if !found[id] {
				return nil, fmt.Errorf("Apollo 里没有应用 %s", id)
			}
		}
	}
	if len(apps) == 0 {
		return nil, fmt.Errorf("token 没有任何应用的权限，请在 Apollo 开放平台授权管理里给它授权，或用 --apps 指定")
	}
	snap := &Snapshot{Version: SnapshotVersion, Source: "openapi " + s.Portal, ExportedAt: time.Now().UTC().Format(time.RFC3339), Public: map[string]PublicNamespace{}}
	results := make([]App, len(apps))
	defs := make([][]openAppNamespace, len(apps)) // nil when the API can't list them
	errs := make([]error, len(apps))
	sem := make(chan struct{}, s.Concurrency)
	var wg sync.WaitGroup
	for i, a := range apps {
		wg.Add(1)
		go func(i int, a openApp) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			results[i], defs[i], errs[i] = s.readApp(ctx, a)
		}(i, a)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			return nil, fmt.Errorf("读取应用 %s: %w", apps[i].AppID, err)
		}
	}
	snap.Apps = results
	s.resolveNamespaces(snap, defs)
	snap.normalize()
	return snap, nil
}

func (s *OpenAPISource) wantEnv(env string) bool {
	if len(s.Envs) == 0 {
		return true
	}
	for _, e := range s.Envs {
		if strings.EqualFold(e, env) {
			return true
		}
	}
	return false
}

func (s *OpenAPISource) readApp(ctx context.Context, a openApp) (App, []openAppNamespace, error) {
	app := App{ID: a.AppID, Name: a.Name, Owner: a.OwnerName, Org: a.OrgID, Namespaces: []NamespaceDef{}, Envs: []Env{}}
	var defs []openAppNamespace
	// Apollo 2.5+ lists an app's own namespaces; older versions answer 404.
	if err := s.get(ctx, "/apps/"+esc(a.AppID)+"/appnamespaces", &defs); err != nil {
		if !errors.Is(err, errNotFound) && !strings.Contains(err.Error(), "HTTP 400") {
			return app, nil, err
		}
		defs = nil
	} else if defs == nil {
		defs = []openAppNamespace{}
	}
	var ecs []openEnvClusters
	if err := s.get(ctx, "/apps/"+esc(a.AppID)+"/envclusters", &ecs); err != nil {
		return app, nil, fmt.Errorf("读取环境和集群: %w", err)
	}
	for _, ec := range ecs {
		if !s.wantEnv(ec.Env) {
			continue
		}
		env := Env{Name: strings.ToUpper(ec.Env), Clusters: []Cluster{}}
		for _, c := range ec.Clusters {
			cl, err := s.readCluster(ctx, a.AppID, env.Name, c)
			if err != nil {
				return app, nil, fmt.Errorf("%s/%s: %w", env.Name, c, err)
			}
			env.Clusters = append(env.Clusters, cl)
		}
		app.Envs = append(app.Envs, env)
	}
	s.logf("已读取 %s（%d 个环境）", a.AppID, len(app.Envs))
	return app, defs, nil
}

func (s *OpenAPISource) readCluster(ctx context.Context, app, env, cluster string) (Cluster, error) {
	cl := Cluster{Name: cluster, Namespaces: []NSConfig{}}
	var nss []openNamespace
	base := "/envs/" + esc(env) + "/apps/" + esc(app) + "/clusters/" + esc(cluster) + "/namespaces"
	if err := s.get(ctx, base, &nss); err != nil {
		return cl, err
	}
	for _, n := range nss {
		ns := NSConfig{Name: n.NamespaceName}
		var rel openRelease
		switch err := s.get(ctx, base+"/"+esc(n.NamespaceName)+"/releases/latest", &rel); {
		case errors.Is(err, errNotFound):
		case err != nil:
			return cl, fmt.Errorf("%s 的最新发布: %w", n.NamespaceName, err)
		default:
			ns.Released = true
			ns.ReleaseName, ns.ReleaseComment = rel.Name, rel.Comment
			ns.ReleasedBy, ns.ReleasedAt = rel.CreatedBy, rel.CreatedTime
			ns.Config = rel.Configurations
			if ns.Config == nil {
				ns.Config = map[string]string{}
			}
		}
		working := map[string]string{}
		for _, it := range n.Items {
			if it.Key == "" {
				continue // blank or comment line
			}
			working[it.Key] = it.Value
			if it.Comment != "" {
				if ns.Comments == nil {
					ns.Comments = map[string]string{}
				}
				ns.Comments[it.Key] = it.Comment
			}
		}
		ns.Unpublished = (ns.Released || len(working) > 0) && !sameMap(working, ns.Config)
		var br openNamespace
		if err := s.get(ctx, base+"/"+esc(n.NamespaceName)+"/branches", &br); err == nil && br.ClusterName != "" && br.ClusterName != cluster {
			ns.GrayBranch = br.ClusterName
		} else if err != nil && !errors.Is(err, errNotFound) {
			return cl, fmt.Errorf("%s 的灰度分支: %w", n.NamespaceName, err)
		}
		// Keep what the namespace list says about format and publicness
		// for resolveNamespaces.
		ns.format, ns.public, ns.comment = n.Format, n.IsPublic, n.Comment
		cl.Namespaces = append(cl.Namespaces, ns)
	}
	return cl, nil
}

func sameMap(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}
	return true
}

// resolveNamespaces fills App.Namespaces and Snapshot.Public. With Apollo
// 2.5+ the app namespace list is authoritative. Older Open APIs only say
// whether a namespace is public, not whether the app owns it or merely
// associates it, so the owner comes from PublicOwners, or is assumed when
// exactly one app read here has that public namespace.
func (s *OpenAPISource) resolveNamespaces(snap *Snapshot, defs [][]openAppNamespace) {
	seen := map[string]map[string]bool{} // public name -> apps that have it
	for i := range snap.Apps {
		a := &snap.Apps[i]
		if defs[i] != nil {
			for _, d := range defs[i] {
				a.Namespaces = append(a.Namespaces, NamespaceDef{Name: d.Name, Format: d.Format, Public: d.IsPublic, Comment: d.Comment})
				if d.IsPublic {
					snap.Public[d.Name] = PublicNamespace{App: a.ID, Format: d.Format, Comment: d.Comment}
				}
			}
		}
		privates := map[string]NamespaceDef{}
		for _, e := range a.Envs {
			for _, c := range e.Clusters {
				for _, n := range c.Namespaces {
					if n.public {
						if seen[n.Name] == nil {
							seen[n.Name] = map[string]bool{}
						}
						seen[n.Name][a.ID] = true
						if _, ok := snap.Public[n.Name]; !ok && defs[i] == nil {
							// remember format/comment for a guessed owner
							snap.Public[n.Name] = PublicNamespace{Format: n.format, Comment: n.comment}
						}
					} else if defs[i] == nil {
						privates[n.Name] = NamespaceDef{Name: n.Name, Format: n.format, Comment: n.comment}
					}
				}
			}
		}
		for _, d := range privates {
			a.Namespaces = append(a.Namespaces, d)
		}
	}
	names := make([]string, 0, len(seen))
	for n := range seen {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, name := range names {
		pub := snap.Public[name]
		if pub.App != "" {
			continue // authoritative
		}
		apps := make([]string, 0, len(seen[name]))
		for a := range seen[name] {
			apps = append(apps, a)
		}
		sort.Strings(apps)
		switch owner := s.PublicOwners[name]; {
		case owner != "":
			pub.App = owner
		case len(apps) == 1:
			pub.App, pub.Guessed = apps[0], true
			snap.Warnings = append(snap.Warnings, fmt.Sprintf("这个 Apollo 版本的 Open API 查不到公共命名空间的所属应用，已假定 %s 属于 %s；不对的话用 --public-owner %s=应用ID 指定", name, apps[0], name))
		default:
			snap.Warnings = append(snap.Warnings, fmt.Sprintf("公共命名空间 %s 出现在 %s 中，查不到属于哪个应用，请用 --public-owner %s=应用ID 指定（或改用 --apollo-db 直读数据库）", name, strings.Join(apps, "、"), name))
			delete(snap.Public, name)
			continue
		}
		snap.Public[name] = pub
	}
	// the owner defines the public namespace itself
	for name, pub := range snap.Public {
		for i := range snap.Apps {
			a := &snap.Apps[i]
			if a.ID == pub.App && defs[i] == nil {
				if _, ok := a.own(name); !ok {
					a.Namespaces = append(a.Namespaces, NamespaceDef{Name: name, Format: pub.Format, Public: true, Comment: pub.Comment})
				}
			}
		}
	}
	for i := range snap.Apps {
		for e := range snap.Apps[i].Envs {
			for c := range snap.Apps[i].Envs[e].Clusters {
				for n := range snap.Apps[i].Envs[e].Clusters[c].Namespaces {
					ns := &snap.Apps[i].Envs[e].Clusters[c].Namespaces[n]
					ns.format, ns.public, ns.comment = "", false, ""
				}
			}
		}
	}
}

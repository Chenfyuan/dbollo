package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Scope names one namespace in one environment and cluster.
type Scope struct {
	App       string `json:"app" jsonschema:"app id (AppId), e.g. order-service"`
	Env       string `json:"env" jsonschema:"environment, e.g. DEV, FAT, UAT or PRO"`
	Cluster   string `json:"cluster,omitempty" jsonschema:"cluster name; defaults to default"`
	Namespace string `json:"namespace,omitempty" jsonschema:"namespace name; defaults to application"`
}

func (s Scope) path() (string, error) {
	if strings.TrimSpace(s.App) == "" || strings.TrimSpace(s.Env) == "" {
		return "", errors.New("app 和 env 必填")
	}
	c, ns := s.Cluster, s.Namespace
	if c == "" {
		c = "default"
	}
	if ns == "" {
		ns = "application"
	}
	return "/api/apps/" + seg(s.App) + "/envs/" + seg(s.Env) + "/clusters/" + seg(c) + "/namespaces/" + seg(ns), nil
}

type noArgs struct{}

type appArgs struct {
	App string `json:"app" jsonschema:"app id (AppId)"`
}

type configArgs struct {
	Scope
	Draft bool `json:"draft,omitempty" jsonschema:"also list the current draft items (unpublished edits), not only the published release"`
}

type releasesArgs struct {
	Scope
	Limit int `json:"limit,omitempty" jsonschema:"how many releases, newest first (1-100, default 20)"`
}

type releaseArgs struct {
	Scope
	ReleaseID int64 `json:"release_id" jsonschema:"release id, as list_releases returns it (id, not version)"`
}

type diffArgs struct {
	Scope
	From string `json:"from" jsonschema:"release id to diff from; 0 means empty"`
	To   string `json:"to" jsonschema:"release id to diff to, or draft for the unpublished draft"`
}

type compareArgs struct {
	App          string `json:"app" jsonschema:"app id (AppId)"`
	Namespace    string `json:"namespace,omitempty" jsonschema:"namespace name; defaults to application"`
	LeftEnv      string `json:"left_env" jsonschema:"first environment, e.g. UAT"`
	RightEnv     string `json:"right_env" jsonschema:"second environment, e.g. PRO"`
	LeftCluster  string `json:"left_cluster,omitempty" jsonschema:"cluster in the first environment; defaults to default"`
	RightCluster string `json:"right_cluster,omitempty" jsonschema:"cluster in the second environment; defaults to default"`
	Source       string `json:"source,omitempty" jsonschema:"release (default) compares what clients get; draft compares unpublished drafts"`
}

type searchArgs struct {
	Query string `json:"query" jsonschema:"text to find in key names or values (at least 2 characters); secret values are never searched"`
}

type historyArgs struct {
	App    string `json:"app,omitempty" jsonschema:"only this app; omit for every app you can see"`
	Limit  int    `json:"limit,omitempty" jsonschema:"how many entries, newest first (1-200, default 50)"`
	Before int64  `json:"before,omitempty" jsonschema:"only entries with an id below this, to page back"`
}

type requestsArgs struct {
	Status string `json:"status,omitempty" jsonschema:"open, approved, rejected, closed or stale; omit for all"`
}

type keyArgs struct {
	Scope
	Key string `json:"key,omitempty" jsonschema:"configuration key, e.g. spring.datasource.url; required for properties and prompt namespaces, ignored for json, yaml, text and model-route namespaces, which have one document"`
}

type keyHistoryArgs struct {
	keyArgs
	Limit int `json:"limit,omitempty" jsonschema:"how many changes, newest first (1-200, default 20)"`
}

type requestArgs struct {
	ID int64 `json:"id" jsonschema:"change request id"`
}

var (
	closedWorld = false
	readOnly    = &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &closedWorld}
)

func annot(title string) *mcp.ToolAnnotations {
	a := *readOnly
	a.Title = title
	return &a
}

// ToolNames lists every tool the server registers. All of them only read.
var ToolNames = []string{
	"whoami", "list_envs", "list_apps", "get_app", "get_config", "list_releases", "get_release",
	"diff_releases", "compare_envs", "search_configs", "list_change_history", "list_change_requests", "get_change_request",
	"explain_value", "get_key_history",
}

func (s *Server) addTools(srv *mcp.Server) {
	mcp.AddTool(srv, &mcp.Tool{Name: "whoami", Annotations: annot("Who am I"),
		Description: "Show who this MCP server reads Dbollo as (user, display name, admin), so you know whose permissions apply. Every other tool sees only what this identity may see."},
		func(ctx context.Context, req *mcp.CallToolRequest, _ noArgs) (*mcp.CallToolResult, any, error) {
			return s.get(ctx, req, "/api/me", nil)
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "list_envs", Annotations: annot("List environments"),
		Description: "List Dbollo environments (e.g. DEV, FAT, UAT, PRO) and which ones are protected."},
		func(ctx context.Context, req *mcp.CallToolRequest, _ noArgs) (*mcp.CallToolResult, any, error) {
			return s.get(ctx, req, "/api/envs", nil)
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "list_apps", Annotations: annot("List apps"),
		Description: "List the apps (AppIds) you can see, with owner, description and namespace count. Start here when you do not know the app id."},
		func(ctx context.Context, req *mcp.CallToolRequest, _ noArgs) (*mcp.CallToolResult, any, error) {
			return s.get(ctx, req, "/api/apps", nil)
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "get_app", Annotations: annot("Get app"),
		Description: "Get one app: its details, your role on it, its namespaces (name, format, public or associated, approval required) and the clusters in each environment."},
		func(ctx context.Context, req *mcp.CallToolRequest, in appArgs) (*mcp.CallToolResult, any, error) {
			return s.getApp(ctx, req, in)
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "get_config", Annotations: annot("Get configuration"),
		Description: "Get the configuration of one namespace in one environment and cluster: the published release clients get now (keys, values and rendered text), plus unpublished changes, an active gray release, a pending change request and a scheduled release if any. Set draft=true to also list every draft item. Secret values are masked."},
		func(ctx context.Context, req *mcp.CallToolRequest, in configArgs) (*mcp.CallToolResult, any, error) {
			return s.getConfig(ctx, req, in)
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "list_releases", Annotations: annot("List releases"),
		Description: "List the release history (发布记录) of one namespace in one environment and cluster, newest first: id, version, title, kind (publish, gray, rollback, promote), who and when. head=true marks the release clients get now."},
		func(ctx context.Context, req *mcp.CallToolRequest, in releasesArgs) (*mcp.CallToolResult, any, error) {
			p, err := in.path()
			if err != nil {
				return nil, nil, err
			}
			limit := in.Limit
			if limit <= 0 {
				limit = 20
			}
			if limit > 100 {
				limit = 100
			}
			return s.get(ctx, req, p+"/releases", url.Values{"limit": {strconv.Itoa(limit)}})
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "get_release", Annotations: annot("Get release"),
		Description: "Get one release by id with its full content (keys and values) and rendered text. Secret values are masked."},
		func(ctx context.Context, req *mcp.CallToolRequest, in releaseArgs) (*mcp.CallToolResult, any, error) {
			p, err := in.path()
			if err != nil {
				return nil, nil, err
			}
			if in.ReleaseID <= 0 {
				return nil, nil, errors.New("release_id 必填，用 list_releases 返回的 id")
			}
			return s.get(ctx, req, p+"/releases/"+strconv.FormatInt(in.ReleaseID, 10), nil)
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "diff_releases", Annotations: annot("Diff releases"),
		Description: "Show which keys were added, modified or deleted between two releases of one namespace (from=0 means empty; to=draft means the unpublished draft). A changed secret shows as modified with masked values."},
		func(ctx context.Context, req *mcp.CallToolRequest, in diffArgs) (*mcp.CallToolResult, any, error) {
			p, err := in.path()
			if err != nil {
				return nil, nil, err
			}
			from, to := strings.TrimSpace(in.From), strings.TrimSpace(in.To)
			if !isRef(from) || !isRef(to) || to == "" {
				return nil, nil, errors.New("from 和 to 要填发布 id（数字），from 可以是 0，to 可以是 draft")
			}
			if from == "" {
				from = "0"
			}
			return s.get(ctx, req, p+"/diff", url.Values{"from": {from}, "to": {to}})
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "compare_envs", Annotations: annot("Compare environments"),
		Description: "Line up one namespace across two environments or clusters key by key (e.g. UAT vs PRO) to find keys that differ or exist on one side only. Compares published releases by default."},
		func(ctx context.Context, req *mcp.CallToolRequest, in compareArgs) (*mcp.CallToolResult, any, error) {
			if in.App == "" || in.LeftEnv == "" || in.RightEnv == "" {
				return nil, nil, errors.New("app、left_env、right_env 必填")
			}
			ns := in.Namespace
			if ns == "" {
				ns = "application"
			}
			src := in.Source
			if src == "" {
				src = "release"
			}
			if src != "release" && src != "draft" {
				return nil, nil, errors.New("source 只能是 release 或 draft")
			}
			q := url.Values{"app": {in.App}, "ns": {ns}, "leftEnv": {in.LeftEnv}, "rightEnv": {in.RightEnv}, "source": {src}}
			if in.LeftCluster != "" {
				q.Set("leftCluster", in.LeftCluster)
			}
			if in.RightCluster != "" {
				q.Set("rightCluster", in.RightCluster)
			}
			return s.get(ctx, req, "/api/compare", q)
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "search_configs", Annotations: annot("Search configuration"),
		Description: "Search draft configuration items by key name or value across every app you can see (up to 200 hits). Secret values are neither searched nor shown. Use it to find where a key or a host name is configured."},
		func(ctx context.Context, req *mcp.CallToolRequest, in searchArgs) (*mcp.CallToolResult, any, error) {
			if len([]rune(strings.TrimSpace(in.Query))) < 2 {
				return nil, nil, errors.New("query 至少 2 个字符")
			}
			return s.get(ctx, req, "/api/search", url.Values{"q": {in.Query}})
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "list_change_history", Annotations: annot("List change history"),
		Description: "List the change history (audit log, 变更历史) newest first: who changed which key, published, rolled back, approved or changed settings, and when. Filter by app; page back with before=<smallest id seen>."},
		func(ctx context.Context, req *mcp.CallToolRequest, in historyArgs) (*mcp.CallToolResult, any, error) {
			q := url.Values{}
			if in.App != "" {
				q.Set("app", in.App)
			}
			limit := in.Limit
			if limit <= 0 {
				limit = 50
			}
			if limit > 200 {
				limit = 200
			}
			q.Set("limit", strconv.Itoa(limit))
			if in.Before > 0 {
				q.Set("before", strconv.FormatInt(in.Before, 10))
			}
			return s.get(ctx, req, "/api/audit", q)
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "explain_value", Annotations: annot("Explain a value"),
		Description: "Explain where the value a client gets for one key comes from: this namespace, the public namespace it is associated with, this app's override on top of it, or a merge of both (documents); whether the cluster falls back to default; and what can make some clients see something else (an active gray release, release tags, unpublished draft edits). Includes the latest releases that changed the key, who released them and who approved them. Secret values are masked."},
		func(ctx context.Context, req *mcp.CallToolRequest, in keyArgs) (*mcp.CallToolResult, any, error) {
			p, err := in.path()
			if err != nil {
				return nil, nil, err
			}
			if strings.TrimSpace(in.Key) == "" {
				in.Key = "content"
			}
			return s.get(ctx, req, p+"/items/"+seg(in.Key)+"/explain", nil)
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "get_key_history", Annotations: annot("Get key history"),
		Description: "List the releases that changed one key of one namespace, newest first: release id and version, kind (publish, gray, rollback, promote), added/modified/deleted with the old and new value, who released it and when, and who approved it when it went through a change request. Use it to find when and by whom a value was changed. Secret values are masked."},
		func(ctx context.Context, req *mcp.CallToolRequest, in keyHistoryArgs) (*mcp.CallToolResult, any, error) {
			p, err := in.path()
			if err != nil {
				return nil, nil, err
			}
			if strings.TrimSpace(in.Key) == "" {
				in.Key = "content"
			}
			limit := in.Limit
			if limit <= 0 {
				limit = 20
			}
			if limit > 200 {
				limit = 200
			}
			return s.get(ctx, req, p+"/items/"+seg(in.Key)+"/history", url.Values{"limit": {strconv.Itoa(limit)}})
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "list_change_requests", Annotations: annot("List change requests"),
		Description: "List release approval requests (change requests) in apps you can see, newest first, optionally by status (open, approved, rejected, closed, stale)."},
		func(ctx context.Context, req *mcp.CallToolRequest, in requestsArgs) (*mcp.CallToolResult, any, error) {
			q := url.Values{}
			if in.Status != "" {
				q.Set("status", in.Status)
			}
			return s.get(ctx, req, "/api/requests", q)
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "get_change_request", Annotations: annot("Get change request"),
		Description: "Get one release approval request with the key changes it would publish, its reviewer and comments. Secret values are masked."},
		func(ctx context.Context, req *mcp.CallToolRequest, in requestArgs) (*mcp.CallToolResult, any, error) {
			if in.ID <= 0 {
				return nil, nil, errors.New("id 必填")
			}
			return s.get(ctx, req, "/api/requests/"+strconv.FormatInt(in.ID, 10), nil)
		})
}

func isRef(v string) bool {
	if v == "" || v == "draft" {
		return true
	}
	_, err := strconv.ParseInt(v, 10, 64)
	return err == nil
}

// get reads one endpoint and returns it, masked, as the tool result.
func (s *Server) get(ctx context.Context, req *mcp.CallToolRequest, path string, q url.Values) (*mcp.CallToolResult, any, error) {
	d, err := s.client(req)
	if err != nil {
		return nil, nil, err
	}
	var out any
	if err := d.Get(ctx, path, q, &out); err != nil {
		return nil, nil, err
	}
	return s.result(out)
}

func (s *Server) result(v any) (*mcp.CallToolResult, any, error) {
	v = s.redact.JSON(v)
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, nil, err
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(b)}}}, nil, nil
}

func (s *Server) getApp(ctx context.Context, req *mcp.CallToolRequest, in appArgs) (*mcp.CallToolResult, any, error) {
	if strings.TrimSpace(in.App) == "" {
		return nil, nil, errors.New("app 必填")
	}
	d, err := s.client(req)
	if err != nil {
		return nil, nil, err
	}
	base := "/api/apps/" + seg(in.App)
	var app, namespaces any
	if err := d.Get(ctx, base, nil, &app); err != nil {
		return nil, nil, err
	}
	if err := d.Get(ctx, base+"/namespaces", nil, &namespaces); err != nil {
		return nil, nil, err
	}
	var envs []struct {
		Name string `json:"name"`
	}
	clusters := map[string]any{}
	if err := d.Get(ctx, "/api/envs", nil, &envs); err == nil {
		for _, e := range envs {
			var c any
			if err := d.Get(ctx, base+"/envs/"+seg(e.Name)+"/clusters", nil, &c); err == nil {
				clusters[e.Name] = c
			}
		}
	}
	return s.result(map[string]any{"app": app, "namespaces": namespaces, "clusters": clusters})
}

func (s *Server) getConfig(ctx context.Context, req *mcp.CallToolRequest, in configArgs) (*mcp.CallToolResult, any, error) {
	p, err := in.path()
	if err != nil {
		return nil, nil, err
	}
	d, err := s.client(req)
	if err != nil {
		return nil, nil, err
	}
	var st map[string]any
	if err := d.Get(ctx, p, nil, &st); err != nil {
		return nil, nil, err
	}
	out := map[string]any{
		"scope":     st["scope"],
		"namespace": st["namespace"],
		"role":      st["role"],
	}
	// the release clients get now
	if head, ok := st["head"].(map[string]any); ok && head != nil {
		id := fmt.Sprint(head["id"])
		var rel map[string]any
		if err := d.Get(ctx, p+"/releases/"+url.PathEscape(id), nil, &rel); err != nil {
			return nil, nil, err
		}
		out["published"] = rel
	} else {
		out["published"] = nil
		if fb, _ := st["fallback"].(bool); fb {
			out["note"] = "这个集群还没有发布，客户端读的是 default 集群的配置"
		} else {
			out["note"] = "还没有发布过，客户端拿不到这个命名空间"
		}
	}
	changes, _ := st["changes"].([]any)
	out["unpublishedChanges"] = changes
	for _, k := range []string{"gray", "pendingRequest", "schedule", "link", "issues"} {
		if v, ok := st[k]; ok && v != nil {
			if l, isList := v.([]any); isList && len(l) == 0 {
				continue
			}
			out[k] = v
		}
	}
	out["releaseCount"] = st["releases"]
	out["onlineInstances"] = st["instances"]
	out["envProtected"] = st["envProtected"]
	if in.Draft {
		out["draftItems"] = st["items"]
	}
	return s.result(out)
}

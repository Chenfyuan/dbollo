package apolloimport

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Options control an import.
type Options struct {
	// Apps limits the import to these Apollo app ids; empty means all in
	// the snapshot.
	Apps []string
	// Envs limits the import to these Apollo environments.
	Envs []string
	// AppMap renames Apollo app ids; others are lower-cased, since Dbollo
	// app ids are lower case.
	AppMap map[string]string
	// EnvMap renames Apollo environments; others keep their (upper-case) name.
	EnvMap map[string]string
	// DryRun compares and reports without changing Dbollo.
	DryRun bool
	// Publish releases the imported drafts; otherwise they stay drafts.
	Publish bool
	// OverwriteDrafts replaces Dbollo drafts that have unpublished edits;
	// by default such namespaces are skipped.
	OverwriteDrafts bool
	// CreateEnvs creates environments missing in Dbollo (needs an admin);
	// by default they are skipped with a warning.
	CreateEnvs bool
	// SkipInvalidKeys drops keys Dbollo cannot store instead of failing
	// the whole namespace.
	SkipInvalidKeys bool
	// SecretKeys marks matching properties keys as secrets (encrypted,
	// masked, only readable by clients with a token).
	SecretKeys *regexp.Regexp
	// ClientAuth is the client auth mode (off, warn or enforce) of apps
	// this import creates; empty uses the Dbollo server's default, which
	// is enforce unless its operator changed it. Existing apps keep theirs.
	ClientAuth string
	Logf       func(format string, a ...any)
}

// Result statuses of one namespace instance.
const (
	StatusPublished    = "published"     // released in Dbollo
	StatusRequested    = "requested"     // the namespace needs approval: a request was opened
	StatusDraft        = "draft"         // written as a draft (--no-publish)
	StatusUnchanged    = "unchanged"     // Dbollo already has exactly this
	StatusWouldPublish = "would-publish" // dry run
	StatusWouldDraft   = "would-draft"   // dry run with --no-publish
	StatusSkipped      = "skipped"
	StatusFailed       = "failed"
)

// Action is a structural change: an environment, app, cluster, namespace
// or association that was (or, in a dry run, would be) created.
type Action struct {
	Kind   string `json:"kind"` // env | app | cluster | namespace | link
	Target string `json:"target"`
	Detail string `json:"detail,omitempty"`
	Error  string `json:"error,omitempty"`
}

// NSResult is the outcome for one namespace in one env/cluster.
type NSResult struct {
	Apollo    string   `json:"apollo"` // AppId/ENV/cluster/namespace in Apollo
	App       string   `json:"app"`
	Env       string   `json:"env"`
	Cluster   string   `json:"cluster"`
	Namespace string   `json:"namespace"`
	Status    string   `json:"status"`
	Added     []string `json:"added,omitempty"`
	Changed   []string `json:"changed,omitempty"`
	Removed   []string `json:"removed,omitempty"`
	ReleaseID int64    `json:"releaseId,omitempty"`
	Message   string   `json:"message,omitempty"`
	Warnings  []string `json:"warnings,omitempty"`
}

// Summary counts results.
type Summary struct {
	Apps         int `json:"apps"`
	Namespaces   int `json:"namespaces"`
	Published    int `json:"published"`
	Requested    int `json:"requested"`
	Drafts       int `json:"drafts"`
	Unchanged    int `json:"unchanged"`
	WouldPublish int `json:"wouldPublish"`
	Skipped      int `json:"skipped"`
	Failed       int `json:"failed"`
	NotReleased  int `json:"notReleased"` // never published in Apollo, nothing to copy
}

// Report is what an import did or, in a dry run, would do.
type Report struct {
	DryRun     bool       `json:"dryRun"`
	Source     string     `json:"source"`
	Target     string     `json:"target"`
	StartedAt  string     `json:"startedAt"`
	FinishedAt string     `json:"finishedAt"`
	Summary    Summary    `json:"summary"`
	Actions    []Action   `json:"actions"`
	Results    []NSResult `json:"results"`
	Warnings   []string   `json:"warnings"`
	Errors     []string   `json:"errors"`
}

// Failed reports whether anything went wrong.
func (r *Report) Failed() bool { return r.Summary.Failed > 0 || len(r.Errors) > 0 }

var (
	appIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_.\-]{1,63}$`)
	nameRe  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.\-]{0,63}$`)
	nsRe    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.\-]{0,127}$`)
	keyRe   = regexp.MustCompile(`^[A-Za-z0-9_.\-:\[\]/@]{1,256}$`)
)

// DefaultSecretKeys is a suggested --secret-keys pattern.
const DefaultSecretKeys = `(?i)(password|passwd|pwd|secret|token|credential|private[._-]?key|access[._-]?key)`

type importer struct {
	opt    Options
	snap   *Snapshot
	d      *Dbollo
	rep    *Report
	appIDs map[string]string // Apollo id -> Dbollo id ("" when unusable)
	envs   map[string]string // Apollo env -> Dbollo env ("" when skipped)
	// what exists in Dbollo (or will after this run, in a dry run)
	newApps map[string]bool                  // created in this run
	nsCache map[string]map[string]dNamespace // Dbollo app -> name -> namespace
	nsBad   map[string]string                // "app/ns" -> why the namespace could not be set up
	// apps created in this run whose clients need a token
	tokenApps []string
}

// Import copies snap into Dbollo.
func Import(ctx context.Context, d *Dbollo, snap *Snapshot, opt Options) (*Report, error) {
	im := &importer{opt: opt, snap: snap, d: d,
		rep:    &Report{DryRun: opt.DryRun, Source: snap.Source, Target: d.Base, StartedAt: time.Now().UTC().Format(time.RFC3339), Actions: []Action{}, Results: []NSResult{}, Warnings: append([]string{}, snap.Warnings...), Errors: []string{}},
		appIDs: map[string]string{}, envs: map[string]string{}, newApps: map[string]bool{},
		nsCache: map[string]map[string]dNamespace{}, nsBad: map[string]string{}}
	apps, err := im.selectApps()
	if err != nil {
		return nil, err
	}
	if err := im.mapEnvs(ctx, apps); err != nil {
		return nil, err
	}
	im.mapApps(apps)
	for i := range apps {
		im.setupApp(ctx, &apps[i])
	}
	for i := range apps {
		im.setupLinks(ctx, &apps[i])
	}
	// public layers first, so associations validate against the new content
	for pass := 0; pass < 2; pass++ {
		for i := range apps {
			im.importConfigs(ctx, &apps[i], pass == 0)
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	im.finish(len(apps))
	return im.rep, nil
}

func (im *importer) logf(format string, a ...any) {
	if im.opt.Logf != nil {
		im.opt.Logf(format, a...)
	}
}

func (im *importer) warn(format string, a ...any) {
	im.rep.Warnings = append(im.rep.Warnings, fmt.Sprintf(format, a...))
}

func (im *importer) fail(format string, a ...any) {
	im.rep.Errors = append(im.rep.Errors, fmt.Sprintf(format, a...))
}

func (im *importer) action(kind, target, detail string, err error) {
	a := Action{Kind: kind, Target: target, Detail: detail}
	if err != nil {
		a.Error = err.Error()
	}
	im.rep.Actions = append(im.rep.Actions, a)
}

func (im *importer) selectApps() ([]App, error) {
	if len(im.opt.Apps) == 0 {
		return append([]App{}, im.snap.Apps...), nil
	}
	byID := map[string]App{}
	for _, a := range im.snap.Apps {
		byID[a.ID] = a
	}
	var out []App
	for _, id := range im.opt.Apps {
		a, ok := byID[id]
		if !ok {
			return nil, fmt.Errorf("快照里没有应用 %s", id)
		}
		out = append(out, a)
	}
	return out, nil
}

func (im *importer) wantEnv(e string) bool {
	if len(im.opt.Envs) == 0 {
		return true
	}
	for _, x := range im.opt.Envs {
		if strings.EqualFold(x, e) {
			return true
		}
	}
	return false
}

func (im *importer) mapEnvs(ctx context.Context, apps []App) error {
	have, err := im.d.envs(ctx)
	if err != nil {
		return fmt.Errorf("读取 Dbollo 的环境列表: %w", err)
	}
	exists := map[string]bool{}
	for _, e := range have {
		exists[e.Name] = true
	}
	used := map[string]bool{}
	for _, a := range apps {
		for _, e := range a.Envs {
			if im.wantEnv(e.Name) {
				used[e.Name] = true
			}
		}
	}
	names := make([]string, 0, len(used))
	for e := range used {
		names = append(names, e)
	}
	sort.Slice(names, func(i, j int) bool { return envRank(names[i]) < envRank(names[j]) })
	for _, e := range names {
		target := strings.ToUpper(e)
		if m, ok := im.opt.EnvMap[e]; ok {
			target = strings.ToUpper(m)
		} else if m, ok := im.opt.EnvMap[strings.ToUpper(e)]; ok {
			target = strings.ToUpper(m)
		}
		switch {
		case !nameRe.MatchString(target):
			im.fail("Apollo 环境 %s 对应的 Dbollo 环境名 %s 不合法，已跳过该环境", e, target)
			target = ""
		case exists[target]:
		case im.opt.CreateEnvs:
			var err error
			if !im.opt.DryRun {
				if err = im.d.createEnv(ctx, target); isStatus(err, 403) {
					err = fmt.Errorf("只有管理员能创建环境")
				}
			}
			im.action("env", target, "Apollo "+e, err)
			if err != nil {
				target = ""
			} else {
				exists[target] = true
			}
		default:
			im.fail("Dbollo 没有环境 %s，已跳过 Apollo 环境 %s 的配置；加 --create-envs 自动创建，或用 --env-map %s=已有环境 对应", target, e, e)
			target = ""
		}
		im.envs[e] = target
	}
	return nil
}

func (im *importer) dbolloID(apolloID string) string {
	if id, ok := im.appIDs[apolloID]; ok {
		return id
	}
	id := strings.ToLower(apolloID)
	if m, ok := im.opt.AppMap[apolloID]; ok {
		id = m
	}
	return id
}

func (im *importer) mapApps(apps []App) {
	owners := map[string][]string{}
	add := func(apolloID string) {
		id := im.dbolloID(apolloID)
		for _, o := range owners[id] {
			if o == apolloID {
				return
			}
		}
		owners[id] = append(owners[id], apolloID)
	}
	for _, a := range apps {
		add(a.ID)
	}
	for _, pub := range im.snap.Public {
		if pub.App != "" {
			add(pub.App)
		}
	}
	for id, from := range owners {
		switch {
		case !appIDRe.MatchString(id):
			for _, f := range from {
				im.appIDs[f] = ""
				im.fail("Apollo 应用 %s 对应的 Dbollo AppId「%s」不合法（只能是小写字母、数字和 _ . -，2-64 位），用 --app-map %s=新ID 指定", f, id, f)
			}
		case len(from) > 1:
			sort.Strings(from)
			for _, f := range from {
				im.appIDs[f] = ""
			}
			im.fail("Apollo 应用 %s 都会对应到 Dbollo 的 %s，用 --app-map 给它们分别指定 AppId", strings.Join(from, "、"), id)
		default:
			im.appIDs[from[0]] = id
		}
	}
}

func (im *importer) namespaces(ctx context.Context, app string) (map[string]dNamespace, error) {
	if m, ok := im.nsCache[app]; ok {
		return m, nil
	}
	m := map[string]dNamespace{}
	if !im.newApps[app] {
		list, err := im.d.namespaces(ctx, app)
		if err != nil {
			return nil, err
		}
		for _, n := range list {
			m[n.Name] = n
		}
	}
	im.nsCache[app] = m
	return m, nil
}

func (im *importer) setupApp(ctx context.Context, a *App) {
	id := im.appIDs[a.ID]
	if id == "" {
		return
	}
	cur, err := im.d.app(ctx, id)
	if err != nil {
		im.fail("%s: %v", a.ID, err)
		im.appIDs[a.ID] = ""
		return
	}
	if cur == nil {
		desc := "从 Apollo 导入（AppId: " + a.ID
		if a.Owner != "" {
			desc += "，Apollo 负责人: " + a.Owner
		}
		desc += "）"
		name := a.Name
		if name == "" {
			name = a.ID
		}
		detail := "Apollo " + a.ID + "（" + name + "）"
		if !im.opt.DryRun {
			var created *dApp
			created, err = im.d.createApp(ctx, dApp{ID: id, Name: name, Description: desc, ClientAuthMode: im.opt.ClientAuth})
			if err == nil {
				if t := authModeText[created.ClientAuthEffective]; t != "" {
					detail += "，客户端鉴权：" + t
				}
				if created.ClientAuthEffective == "enforce" {
					im.tokenApps = append(im.tokenApps, id)
				}
			}
		} else if t := authModeText[im.opt.ClientAuth]; t != "" {
			detail += "，客户端鉴权：" + t
		}
		im.action("app", id, detail, err)
		if err != nil {
			im.appIDs[a.ID] = ""
			return
		}
		im.newApps[id] = true
		// a new app comes with "application" and a default cluster everywhere
		im.nsCache[id] = map[string]dNamespace{"application": {App: id, Name: "application", Format: "properties"}}
	}
	// clusters
	for _, e := range a.Envs {
		env := im.envs[e.Name]
		if env == "" || !im.wantEnv(e.Name) {
			continue
		}
		have := map[string]bool{"default": true}
		if !im.newApps[id] {
			list, err := im.d.clusters(ctx, id, env)
			if err != nil {
				im.fail("读取 %s/%s 的集群: %v", id, env, err)
				continue
			}
			for _, c := range list {
				have[c] = true
			}
		}
		for _, c := range e.Clusters {
			if have[c.Name] {
				continue
			}
			var err error
			if !nameRe.MatchString(c.Name) {
				err = fmt.Errorf("集群名不合法")
			} else if !im.opt.DryRun {
				err = im.d.createCluster(ctx, id, env, c.Name)
			}
			im.action("cluster", id+"/"+env+"/"+c.Name, "", err)
		}
	}
	// own namespaces
	nss, err := im.namespaces(ctx, id)
	if err != nil {
		im.fail("读取 %s 的命名空间: %v", id, err)
		return
	}
	for _, def := range a.Namespaces {
		key := id + "/" + def.Name
		format, ok := DbolloFormat(def.Format)
		if !ok {
			im.nsBad[key] = "不支持的格式 " + def.Format
			im.action("namespace", key, "", fmt.Errorf("不支持的格式 %s", def.Format))
			continue
		}
		if !nsRe.MatchString(def.Name) {
			im.nsBad[key] = "命名空间名不合法"
			im.action("namespace", key, "", fmt.Errorf("命名空间名不合法（Dbollo 只允许字母、数字和 _ . -，以字母或数字开头）"))
			continue
		}
		if cur, ok := nss[def.Name]; ok {
			switch {
			case cur.LinkApp != "":
				im.nsBad[key] = fmt.Sprintf("Dbollo 里 %s 已经是关联 %s 的公共命名空间，而 Apollo 里是本应用自己的", def.Name, cur.LinkApp)
			case cur.Format != format:
				im.nsBad[key] = fmt.Sprintf("Dbollo 里已有同名命名空间，格式是 %s，Apollo 里是 %s", cur.Format, def.Format)
			case cur.Public != def.Public:
				im.warn("%s：Apollo 里%s公共命名空间，Dbollo 里%s，没有改动它", key, map[bool]string{true: "是", false: "不是"}[def.Public], map[bool]string{true: "是", false: "不是"}[cur.Public])
			}
			continue
		}
		n := dNamespace{App: id, Name: def.Name, Format: format, Description: def.Comment, Public: def.Public}
		if def.Format == "xml" {
			n.Description = strings.TrimSpace(n.Description + "（Apollo XML 格式，按文本保存）")
		}
		var err error
		if !im.opt.DryRun {
			err = im.d.createNamespace(ctx, n)
		}
		detail := format
		if def.Public {
			detail += "，公共"
		}
		im.action("namespace", key, detail, err)
		if err != nil {
			im.nsBad[key] = err.Error()
			continue
		}
		nss[def.Name] = n
	}
}

// linkedNames lists the namespaces an app has in some cluster without
// defining them: associations of public namespaces.
func linkedNames(a *App) map[string][]string {
	out := map[string][]string{}
	for _, e := range a.Envs {
		for _, c := range e.Clusters {
			for _, n := range c.Namespaces {
				if _, own := a.own(n.Name); !own {
					out[n.Name] = append(out[n.Name], e.Name+"/"+c.Name)
				}
			}
		}
	}
	return out
}

func (im *importer) setupLinks(ctx context.Context, a *App) {
	id := im.appIDs[a.ID]
	if id == "" {
		return
	}
	nss, err := im.namespaces(ctx, id)
	if err != nil {
		return
	}
	links := linkedNames(a)
	names := make([]string, 0, len(links))
	for n := range links {
		names = append(names, n)
	}
	sort.Strings(names)
	total := 0
	for _, e := range a.Envs {
		if im.envs[e.Name] != "" && im.wantEnv(e.Name) {
			total += len(e.Clusters)
		}
	}
	for _, name := range names {
		key := id + "/" + name
		pub, ok := im.snap.Public[name]
		if !ok || pub.App == "" {
			im.nsBad[key] = "查不到公共命名空间 " + name + " 属于哪个应用（用 --public-owner 指定）"
			continue
		}
		if pub.App == a.ID {
			// the owner itself; nothing to associate
			continue
		}
		owner := im.appIDs[pub.App]
		if owner == "" {
			owner = im.dbolloID(pub.App)
		}
		if cur, ok := nss[name]; ok {
			if cur.LinkApp != owner {
				im.nsBad[key] = fmt.Sprintf("Dbollo 里已有同名命名空间，但不是关联 %s 的公共命名空间", owner)
			}
			continue
		}
		ons, err := im.namespaces(ctx, owner)
		if err != nil && !isStatus(err, 404) && !isStatus(err, 403) {
			im.nsBad[key] = err.Error()
			continue
		}
		if p, ok := ons[name]; !ok || !p.Public {
			msg := fmt.Sprintf("公共命名空间 %s 属于 Apollo 应用 %s，Dbollo 的 %s 里还没有它；把 %s 一起导入", name, pub.App, owner, pub.App)
			if bad := im.nsBad[owner+"/"+name]; bad != "" {
				msg = fmt.Sprintf("公共命名空间 %s 在 %s 里没能创建: %s", name, owner, bad)
			}
			im.nsBad[key] = msg
			im.action("link", key, "→ "+owner, errors.New(msg))
			continue
		}
		var lerr error
		if !im.opt.DryRun {
			lerr = im.d.link(ctx, id, owner, name)
		}
		im.action("link", key, "→ "+owner+"/"+name, lerr)
		if lerr != nil {
			im.nsBad[key] = lerr.Error()
			continue
		}
		f, _ := DbolloFormat(pub.Format)
		nss[name] = dNamespace{App: id, Name: name, Format: f, LinkApp: owner}
		if len(links[name]) < total {
			im.warn("%s：Apollo 里只在 %s 关联了公共命名空间 %s；Dbollo 的关联按应用生效，所有环境和集群都会拿到公共配置", id, strings.Join(links[name], "、"), name)
		}
	}
}

func (im *importer) importConfigs(ctx context.Context, a *App, publicPass bool) {
	id := im.appIDs[a.ID]
	for _, e := range a.Envs {
		if !im.wantEnv(e.Name) {
			continue
		}
		env := im.envs[e.Name]
		for _, c := range e.Clusters {
			for _, n := range c.Namespaces {
				def, own := a.own(n.Name)
				if (own && def.Public) != publicPass {
					continue
				}
				if ctx.Err() != nil {
					return
				}
				if !n.Released {
					im.rep.Summary.NotReleased++
					continue
				}
				r := NSResult{Apollo: a.ID + "/" + e.Name + "/" + c.Name + "/" + n.Name, App: id, Env: env, Cluster: c.Name, Namespace: n.Name}
				switch {
				case id == "":
					r.Status, r.Message = StatusSkipped, "应用没能导入"
				case env == "":
					r.Status, r.Message = StatusSkipped, "Dbollo 没有对应的环境"
				default:
					im.importOne(ctx, a, n, own, &r)
				}
				im.logf("%s %s", statusText[r.Status], r.Apollo)
				im.rep.Results = append(im.rep.Results, r)
			}
		}
	}
}

func (im *importer) importOne(ctx context.Context, a *App, n NSConfig, own bool, r *NSResult) {
	if bad := im.nsBad[r.App+"/"+n.Name]; bad != "" {
		r.Status, r.Message = StatusFailed, bad
		return
	}
	nss, err := im.namespaces(ctx, r.App)
	if err != nil {
		r.Status, r.Message = StatusFailed, err.Error()
		return
	}
	dns, ok := nss[n.Name]
	if !ok {
		r.Status, r.Message = StatusFailed, "Dbollo 里没有这个命名空间"
		return
	}
	if n.Unpublished {
		r.Warnings = append(r.Warnings, "Apollo 里还有未发布的修改，导入的是最新发布的版本")
	}
	if n.GrayBranch != "" {
		r.Warnings = append(r.Warnings, "Apollo 里有灰度分支 "+n.GrayBranch+"，灰度配置没有导入，只导入了主版本")
	}
	if !own && (dns.Format == "json" || dns.Format == "yaml") && n.Config["content"] != "" {
		r.Warnings = append(r.Warnings, "Apollo 里关联层的文档会整篇替换公共层，Dbollo 会把两层深度合并，公共层独有的字段会保留下来，请核对合并结果")
	}
	// desired draft
	var items []itemInput
	var bad []string
	if dns.Format == "properties" {
		keys := make([]string, 0, len(n.Config))
		for k := range n.Config {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if !keyRe.MatchString(k) {
				bad = append(bad, k)
				continue
			}
			v := n.Config[k]
			it := itemInput{Key: k, Value: &v, Comment: n.Comments[k]}
			if im.opt.SecretKeys != nil && im.opt.SecretKeys.MatchString(k) {
				it.Secret = true
			}
			items = append(items, it)
		}
	} else {
		v := n.Config["content"]
		items = []itemInput{{Key: "content", Value: &v}}
	}
	if len(bad) > 0 {
		msg := "这些 key Dbollo 存不了（只允许字母、数字和 _ . - : [ ] / @）: " + strings.Join(quoteAll(bad), "、")
		if !im.opt.SkipInvalidKeys {
			r.Status, r.Message = StatusFailed, msg+"；改名后重新导入，或加 --skip-invalid-keys 跳过这些 key"
			return
		}
		r.Warnings = append(r.Warnings, "已跳过"+strings.TrimPrefix(msg, "这些"))
	}
	if im.newApps[r.App] || isNew(im, r.App, n.Name) {
		// nothing in Dbollo yet: everything is new
		for _, it := range items {
			r.Added = append(r.Added, it.Key)
		}
		if im.opt.DryRun {
			r.Status = map[bool]string{true: StatusWouldPublish, false: StatusWouldDraft}[im.opt.Publish]
			return
		}
	}
	st, err := im.d.state(ctx, r.App, r.Env, r.Cluster, n.Name)
	if err != nil {
		if im.opt.DryRun && isStatus(err, 404) {
			// cluster or namespace will be created by this run
			r.Added = nil
			for _, it := range items {
				r.Added = append(r.Added, it.Key)
			}
			r.Status = map[bool]string{true: StatusWouldPublish, false: StatusWouldDraft}[im.opt.Publish]
			return
		}
		r.Status, r.Message = StatusFailed, "读取 Dbollo 命名空间: "+err.Error()
		return
	}
	pending := len(st.Changes) > 0
	if pending && !im.opt.OverwriteDrafts {
		r.Status, r.Message = StatusSkipped, "Dbollo 里这个命名空间有未发布的草稿，没有覆盖；确认可以丢弃后加 --overwrite-drafts"
		return
	}
	res, err := im.d.replace(ctx, r.App, r.Env, r.Cluster, n.Name, items, im.opt.DryRun)
	if err != nil {
		r.Status, r.Message = StatusFailed, "写入草稿: "+err.Error()
		return
	}
	r.Added, r.Changed, r.Removed = res.Added, res.Changed, res.Removed
	same := res.empty() && st.Head != nil && !pending
	switch {
	case same:
		r.Status = StatusUnchanged
	case im.opt.DryRun:
		r.Status = map[bool]string{true: StatusWouldPublish, false: StatusWouldDraft}[im.opt.Publish]
	case !im.opt.Publish:
		r.Status = StatusDraft
	default:
		title := "从 Apollo 导入"
		comment := "Apollo " + a.ID + "/" + strings.Split(r.Apollo, "/")[1] + "/" + r.Cluster + "/" + n.Name
		if n.ReleaseName != "" {
			comment += " 的发布「" + n.ReleaseName + "」"
		}
		if n.ReleasedAt != "" {
			comment += "（" + n.ReleasedAt + "）"
		}
		pr, err := im.d.publish(ctx, r.App, r.Env, r.Cluster, n.Name, title, comment)
		switch {
		case err != nil && isStatus(err, 409) && strings.Contains(err.Error(), "没有需要发布的变更"):
			r.Status = StatusUnchanged
		case err != nil:
			r.Status, r.Message = StatusFailed, "发布: "+err.Error()+"（草稿已写入，可以在控制台处理后发布）"
		case pr.Request != nil:
			r.Status, r.Message = StatusRequested, fmt.Sprintf("命名空间开启了发布审批，已提交发布申请 #%d", pr.Request.ID)
		case pr.Release != nil:
			r.Status, r.ReleaseID = StatusPublished, pr.Release.ID
		default:
			r.Status = StatusPublished
		}
	}
}

// isNew reports whether a namespace is created by this (dry) run.
func isNew(im *importer, app, ns string) bool {
	if !im.opt.DryRun {
		return false
	}
	for _, a := range im.rep.Actions {
		if (a.Kind == "namespace" || a.Kind == "link") && a.Target == app+"/"+ns && a.Error == "" {
			return true
		}
	}
	return false
}

func quoteAll(l []string) []string {
	out := make([]string, len(l))
	for i, s := range l {
		out[i] = "「" + s + "」"
	}
	return out
}

func (im *importer) finish(apps int) {
	s := &im.rep.Summary
	s.Apps = apps
	for _, r := range im.rep.Results {
		s.Namespaces++
		switch r.Status {
		case StatusPublished:
			s.Published++
		case StatusRequested:
			s.Requested++
		case StatusDraft:
			s.Drafts++
		case StatusUnchanged:
			s.Unchanged++
		case StatusWouldPublish, StatusWouldDraft:
			s.WouldPublish++
		case StatusSkipped:
			s.Skipped++
		case StatusFailed:
			s.Failed++
		}
	}
	for _, a := range im.rep.Actions {
		if a.Error != "" {
			im.rep.Errors = append(im.rep.Errors, fmt.Sprintf("创建%s %s 失败: %s", kindName(a.Kind), a.Target, a.Error))
		}
	}
	if n := len(im.tokenApps); n > 0 {
		im.warn("新建的 %d 个应用（%s）开启了客户端鉴权，客户端要带令牌才能拉取配置：业务切到 Dbollo 之前，在控制台「应用设置 → 访问令牌」给每个应用创建 client 令牌并配置到 SDK；想先观察，可以把这些应用改成观察模式（warn），或导入时加 --client-auth warn",
			n, strings.Join(im.tokenApps, "、"))
	}
	im.rep.FinishedAt = time.Now().UTC().Format(time.RFC3339)
}

var authModeText = map[string]string{"off": "关闭", "warn": "观察（不带令牌也能拉取，控制台标出）", "enforce": "强制（客户端要带令牌）"}

func kindName(k string) string {
	switch k {
	case "env":
		return "环境"
	case "app":
		return "应用"
	case "cluster":
		return "集群"
	case "namespace":
		return "命名空间"
	case "link":
		return "关联"
	}
	return k
}

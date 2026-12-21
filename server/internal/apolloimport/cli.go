package apolloimport

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"regexp"
	"strings"
	"sync"
	"syscall"
)

const usage = `dbollo import-apollo：把 Apollo 的应用、环境、集群、命名空间和已发布配置导入 Dbollo。

读取 Apollo（三选一）：
  --apollo-portal URL --apollo-token TOKEN   通过 Portal 的 Open API 读取
  --apollo-db ENV=DSN（可重复）              直接读每个环境的 ConfigDB（只读账号即可）
  --snapshot FILE                            读取之前用 --export 保存的快照文件

写入 Dbollo：
  --server URL     Dbollo 地址（默认 $DBOLLO_SERVER 或 http://127.0.0.1:8080）
  --user NAME      Dbollo 用户（默认 $DBOLLO_USER 或 admin），密码放在 $DBOLLO_PASSWORD
                   或 --password-file 指定的文件里

常用：
  --dry-run        只对比并列出将要做的改动，不写入
  --export FILE    只把 Apollo 读成快照文件，不连接 Dbollo

示例：
  DBOLLO_PASSWORD=... dbollo import-apollo --apollo-db DEV=mysql://ro:pw@10.0.0.5:3306/ApolloConfigDB \
      --apollo-db PRO=mysql://ro:pw@10.0.1.5:3306/ApolloConfigDB --server http://dbollo:8080 --dry-run

全部参数：
`

type multiFlag []string

func (m *multiFlag) String() string { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error {
	for _, s := range strings.Split(v, ",") {
		if s = strings.TrimSpace(s); s != "" {
			*m = append(*m, s)
		}
	}
	return nil
}

// pairs parses K=V entries.
func pairs(flagName string, l []string) (map[string]string, error) {
	out := map[string]string{}
	for _, s := range l {
		k, v, ok := strings.Cut(s, "=")
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if !ok || k == "" || v == "" {
			return nil, fmt.Errorf("--%s 的格式是 名字=值，收到「%s」", flagName, s)
		}
		out[k] = v
	}
	return out, nil
}

func envDefault(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

// Run is the import-apollo command. It returns the process exit code:
// 0 success, 1 something failed, 2 bad usage.
func Run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("import-apollo", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprint(stderr, usage)
		fs.PrintDefaults()
	}
	portal := fs.String("apollo-portal", "", "Apollo Portal 地址，如 http://apollo-portal:8070")
	token := fs.String("apollo-token", "", "Apollo Open API token（也可放在 $APOLLO_TOKEN）")
	var dbs, apps, envs, appMap, envMap, owners multiFlag
	fs.Var(&dbs, "apollo-db", "ENV=DSN，一个环境的 ConfigDB，如 DEV=mysql://user:pass@host:3306/ApolloConfigDB；可重复")
	snapshotIn := fs.String("snapshot", "", "从快照文件读取")
	export := fs.String("export", "", "只把读到的 Apollo 数据保存为快照文件（含明文配置，权限 0600），不导入")
	fs.Var(&apps, "apps", "只导入这些 Apollo AppId，逗号分隔")
	fs.Var(&envs, "envs", "只导入这些 Apollo 环境，逗号分隔")
	fs.Var(&appMap, "app-map", "ApolloAppId=dbollo-app-id，给应用改名（默认转小写）；可重复")
	fs.Var(&envMap, "env-map", "APOLLO_ENV=DBOLLO_ENV，环境对应关系；可重复")
	fs.Var(&owners, "public-owner", "公共命名空间=AppId，Apollo 2.5 以前的 Open API 查不到公共命名空间属于谁时用；可重复")
	server := fs.String("server", envDefault("DBOLLO_SERVER", "http://127.0.0.1:8080"), "Dbollo 地址")
	user := fs.String("user", envDefault("DBOLLO_USER", "admin"), "Dbollo 用户名，需要能创建应用；用 --create-envs 时需要管理员")
	passwordFile := fs.String("password-file", "", "从文件读取 Dbollo 密码（默认读 $DBOLLO_PASSWORD）")
	dryRun := fs.Bool("dry-run", false, "只对比并列出将要做的改动，不写入 Dbollo")
	noPublish := fs.Bool("no-publish", false, "只写入草稿，不发布")
	overwrite := fs.Bool("overwrite-drafts", false, "Dbollo 里有未发布草稿的命名空间也覆盖（默认跳过）")
	createEnvs := fs.Bool("create-envs", false, "自动创建 Dbollo 里没有的环境（需要管理员）")
	skipInvalid := fs.Bool("skip-invalid-keys", false, "跳过 Dbollo 存不了的 key，而不是让整个命名空间失败")
	secretKeys := fs.String("secret-keys", "", "把匹配这个正则的 key 设为敏感配置（加密存储，客户端要带令牌才能读）；填 default 使用内置规则")
	clientAuth := fs.String("client-auth", "", "新建应用的客户端鉴权模式：enforce（客户端要带令牌）、warn（不带令牌也能拉取，控制台标出）或 off；默认跟随 Dbollo 服务端设置（出厂为 enforce）。已有应用不变")
	reportFile := fs.String("report", "", "把结果另存为 JSON 文件")
	concurrency := fs.Int("concurrency", 4, "通过 Open API 读取时并发读取的应用数")
	quiet := fs.Bool("quiet", false, "不输出读取和导入过程，只输出结果")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	bad := func(format string, a ...any) int {
		fmt.Fprintf(stderr, "错误: "+format+"\n", a...)
		return 2
	}
	if fs.NArg() > 0 {
		return bad("多余的参数 %s", strings.Join(fs.Args(), " "))
	}
	if *token == "" {
		*token = os.Getenv("APOLLO_TOKEN")
	}
	sources := 0
	for _, set := range []bool{*portal != "", len(dbs) > 0, *snapshotIn != ""} {
		if set {
			sources++
		}
	}
	if sources != 1 {
		return bad("请指定一种读取方式：--apollo-portal、--apollo-db 或 --snapshot（运行 dbollo import-apollo -h 查看用法）")
	}
	if *portal != "" && *token == "" {
		return bad("用 --apollo-portal 时需要 --apollo-token 或 $APOLLO_TOKEN")
	}
	ownerMap, err := pairs("public-owner", owners)
	if err != nil {
		return bad("%v", err)
	}
	dbMap, err := pairs("apollo-db", dbs)
	if err != nil {
		return bad("%v", err)
	}
	switch *clientAuth {
	case "", "off", "warn", "enforce":
	default:
		return bad("--client-auth 只能是 enforce、warn 或 off")
	}
	opt := Options{Apps: apps, Envs: envs, DryRun: *dryRun, Publish: !*noPublish, OverwriteDrafts: *overwrite, CreateEnvs: *createEnvs, SkipInvalidKeys: *skipInvalid, ClientAuth: *clientAuth}
	if opt.AppMap, err = pairs("app-map", appMap); err != nil {
		return bad("%v", err)
	}
	if opt.EnvMap, err = pairs("env-map", envMap); err != nil {
		return bad("%v", err)
	}
	if *secretKeys != "" {
		pat := *secretKeys
		if pat == "default" {
			pat = DefaultSecretKeys
		}
		if opt.SecretKeys, err = regexp.Compile(pat); err != nil {
			return bad("--secret-keys 不是合法的正则: %v", err)
		}
	}
	var logMu sync.Mutex // sources read apps concurrently
	logf := func(format string, a ...any) {
		if !*quiet {
			logMu.Lock()
			fmt.Fprintf(stderr, format+"\n", a...)
			logMu.Unlock()
		}
	}
	opt.Logf = logf

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// 1. read Apollo
	var snap *Snapshot
	switch {
	case *snapshotIn != "":
		snap, err = Load(*snapshotIn)
	case *portal != "":
		src := &OpenAPISource{Portal: *portal, Token: *token, Apps: apps, Envs: envs, PublicOwners: ownerMap, Concurrency: *concurrency, Logf: logf}
		snap, err = src.Read(ctx)
	default:
		src := &ConfigDBSource{DBs: dbMap, Apps: apps, Logf: logf}
		snap, err = src.Read(ctx)
	}
	if err != nil {
		fmt.Fprintf(stderr, "读取 Apollo 失败: %v\n", err)
		return 1
	}
	if *snapshotIn != "" && len(ownerMap) > 0 {
		for name, app := range ownerMap {
			pub := snap.Public[name]
			pub.App, pub.Guessed = app, false
			snap.Public[name] = pub
		}
	}
	if *export != "" {
		if err := snap.Save(*export); err != nil {
			fmt.Fprintf(stderr, "保存快照失败: %v\n", err)
			return 1
		}
		n := 0
		for _, a := range snap.Apps {
			for _, e := range a.Envs {
				for _, c := range e.Clusters {
					n += len(c.Namespaces)
				}
			}
		}
		fmt.Fprintf(stdout, "已保存快照 %s：%d 个应用，%d 个命名空间实例。文件里是明文配置，注意保管。\n", *export, len(snap.Apps), n)
		for _, w := range snap.Warnings {
			fmt.Fprintf(stdout, "注意: %s\n", w)
		}
		return 0
	}

	// 2. write Dbollo
	password := os.Getenv("DBOLLO_PASSWORD")
	if *passwordFile != "" {
		b, err := os.ReadFile(*passwordFile)
		if err != nil {
			return bad("读取 --password-file: %v", err)
		}
		password = strings.TrimRight(string(b), "\r\n")
	}
	if password == "" {
		fmt.Fprintf(stderr, "Dbollo 用户 %s 的密码: ", *user)
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		password = strings.TrimRight(line, "\r\n")
		if password == "" {
			return bad("需要 Dbollo 密码：设置 $DBOLLO_PASSWORD 或用 --password-file")
		}
	}
	d, err := Login(ctx, *server, *user, password)
	if err != nil {
		fmt.Fprintf(stderr, "%v\n", err)
		return 1
	}
	rep, err := Import(ctx, d, snap, opt)
	if err != nil {
		fmt.Fprintf(stderr, "导入失败: %v\n", err)
		return 1
	}
	PrintReport(stdout, rep)
	if *reportFile != "" {
		b, _ := json.MarshalIndent(rep, "", "  ")
		if err := os.WriteFile(*reportFile, append(b, '\n'), 0o644); err != nil {
			fmt.Fprintf(stderr, "保存报告失败: %v\n", err)
			return 1
		}
	}
	if rep.Failed() {
		return 1
	}
	return 0
}

var statusText = map[string]string{
	StatusPublished:    "已发布",
	StatusRequested:    "待审批",
	StatusDraft:        "已写草稿",
	StatusUnchanged:    "无变化",
	StatusWouldPublish: "将发布",
	StatusWouldDraft:   "将写草稿",
	StatusSkipped:      "跳过",
	StatusFailed:       "失败",
}

// PrintReport writes a human-readable report.
func PrintReport(w io.Writer, rep *Report) {
	if rep.DryRun {
		fmt.Fprintln(w, "\n== 导入预览（dry run，没有写入 Dbollo）==")
	} else {
		fmt.Fprintln(w, "\n== 导入结果 ==")
	}
	fmt.Fprintf(w, "来源: %s\n目标: %s\n", rep.Source, rep.Target)
	if len(rep.Actions) > 0 {
		verb := "创建"
		if rep.DryRun {
			verb = "将创建"
		}
		fmt.Fprintf(w, "\n%s:\n", verb)
		for _, a := range rep.Actions {
			line := fmt.Sprintf("  %s %s", kindName(a.Kind), a.Target)
			if a.Detail != "" {
				line += "（" + a.Detail + "）"
			}
			if a.Error != "" {
				line += "  ✗ " + a.Error
			}
			fmt.Fprintln(w, line)
		}
	}
	if len(rep.Results) > 0 {
		fmt.Fprintln(w, "\n配置:")
		for _, r := range rep.Results {
			target := r.App + "/" + r.Env + "/" + r.Cluster + "/" + r.Namespace
			if r.App == "" || r.Env == "" {
				target = "(Apollo) " + r.Apollo
			}
			line := fmt.Sprintf("  %-6s %s", statusText[r.Status], target)
			var parts []string
			if n := len(r.Added); n > 0 {
				parts = append(parts, fmt.Sprintf("+%d", n))
			}
			if n := len(r.Changed); n > 0 {
				parts = append(parts, fmt.Sprintf("~%d", n))
			}
			if n := len(r.Removed); n > 0 {
				parts = append(parts, fmt.Sprintf("-%d", n))
			}
			if len(parts) > 0 && r.Status != StatusUnchanged {
				line += "  " + strings.Join(parts, " ")
			}
			if r.ReleaseID > 0 {
				line += fmt.Sprintf("  版本 #%d", r.ReleaseID)
			}
			fmt.Fprintln(w, line)
			if r.Message != "" {
				fmt.Fprintf(w, "         %s\n", r.Message)
			}
			if len(r.Changed) > 0 && r.Status != StatusUnchanged {
				fmt.Fprintf(w, "         修改: %s\n", strings.Join(limit(r.Changed, 10), ", "))
			}
			if len(r.Removed) > 0 && r.Status != StatusUnchanged {
				fmt.Fprintf(w, "         删除: %s\n", strings.Join(limit(r.Removed, 10), ", "))
			}
			for _, x := range r.Warnings {
				fmt.Fprintf(w, "         注意: %s\n", x)
			}
		}
	}
	if len(rep.Warnings) > 0 {
		fmt.Fprintln(w, "\n注意:")
		for _, x := range rep.Warnings {
			fmt.Fprintln(w, "  - "+x)
		}
	}
	if len(rep.Errors) > 0 {
		fmt.Fprintln(w, "\n错误:")
		for _, x := range rep.Errors {
			fmt.Fprintln(w, "  - "+x)
		}
	}
	s := rep.Summary
	fmt.Fprintf(w, "\n合计: %d 个应用，%d 个已发布的命名空间实例", s.Apps, s.Namespaces)
	var parts []string
	add := func(n int, label string) {
		if n > 0 {
			parts = append(parts, fmt.Sprintf("%s %d", label, n))
		}
	}
	add(s.WouldPublish, "将写入")
	add(s.Published, "已发布")
	add(s.Requested, "待审批")
	add(s.Drafts, "已写草稿")
	add(s.Unchanged, "无变化")
	add(s.Skipped, "跳过")
	add(s.Failed, "失败")
	if len(parts) > 0 {
		fmt.Fprintf(w, "：%s", strings.Join(parts, "，"))
	}
	fmt.Fprintln(w)
	if s.NotReleased > 0 {
		fmt.Fprintf(w, "另有 %d 个命名空间实例在 Apollo 里没有发布过（包括没有覆盖项的关联命名空间），没有配置需要导入。\n", s.NotReleased)
	}
}

func limit(l []string, n int) []string {
	if len(l) <= n {
		return l
	}
	return append(append([]string{}, l[:n]...), fmt.Sprintf("等 %d 个", len(l)))
}

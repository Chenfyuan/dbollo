// Package bundlecli is the dbollo export and dbollo import commands. They
// talk to a running Dbollo over its management API (POST /api/export and
// POST /api/import), so every permission check, approval, release window,
// freeze and audit entry stays in the server.
package bundlecli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"os"
	"os/signal"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/Chenfyuan/dbollo/server/internal/core"
)

const exportUsage = `dbollo export：把应用的配置导出成文件，可以导入到另一套 Dbollo（见 docs/BACKUP.md）。

连接 Dbollo：
  --server URL     Dbollo 地址（默认 $DBOLLO_SERVER 或 http://127.0.0.1:8080）
  $DBOLLO_TOKEN    应用的 Open API 令牌（openapi:read 即可），只能导出这个应用
  或 --user NAME   Dbollo 用户（默认 $DBOLLO_USER），密码放在 $DBOLLO_PASSWORD 或 --password-file

敏感配置默认不导出值。要连值一起导出，用口令加密：
  $DBOLLO_EXPORT_PASSPHRASE 或 --passphrase-file FILE（至少 12 个字符，导入时要用同一个口令）

示例：
  DBOLLO_USER=admin DBOLLO_PASSWORD=... dbollo export --server http://dbollo:8080 --app order --env PRO -o order-pro.json

全部参数：
`

const importUsage = `dbollo import：把 dbollo export 导出的文件导入 Dbollo（见 docs/BACKUP.md）。

  -f FILE          导出文件（必填）
  --dry-run        预演：只列出将要做的改动，不写入
  --conflict X     目标里已有不同内容时：skip 保留（默认）、overwrite 覆盖、fail 有冲突就整体不导入
  --publish        导入后发布（受审批、发布窗口和冻结约束）；默认只写入草稿

连接方式同 dbollo export；加密的敏感值用 $DBOLLO_EXPORT_PASSPHRASE 或 --passphrase-file 解开。

示例：
  DBOLLO_USER=admin DBOLLO_PASSWORD=... dbollo import -f order-pro.json --server http://new-dbollo:8080 --dry-run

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

func envDefault(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

type conn struct {
	server, user, passwordFile, tokenFile string
}

func (c *conn) flags(fs *flag.FlagSet) {
	fs.StringVar(&c.server, "server", envDefault("DBOLLO_SERVER", "http://127.0.0.1:8080"), "Dbollo 地址")
	fs.StringVar(&c.user, "user", envDefault("DBOLLO_USER", ""), "Dbollo 用户名，密码放在 $DBOLLO_PASSWORD 或 --password-file；不填就用 $DBOLLO_TOKEN")
	fs.StringVar(&c.passwordFile, "password-file", envDefault("DBOLLO_PASSWORD_FILE", ""), "从文件读 Dbollo 密码")
	fs.StringVar(&c.tokenFile, "token-file", envDefault("DBOLLO_TOKEN_FILE", ""), "从文件读 Open API 令牌（代替 $DBOLLO_TOKEN）")
}

// client is a logged-in connection to Dbollo.
type client struct {
	base  string
	token string
	http  *http.Client
}

func readSecretFile(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return strings.TrimRight(string(b), "\r\n"), nil
}

func (c *conn) open(ctx context.Context) (*client, error) {
	base := strings.TrimRight(strings.TrimSpace(c.server), "/")
	if !strings.HasPrefix(base, "http://") && !strings.HasPrefix(base, "https://") {
		return nil, fmt.Errorf("--server 要以 http:// 或 https:// 开头")
	}
	jar, _ := cookiejar.New(nil)
	cl := &client{base: base, http: &http.Client{Jar: jar, Timeout: 10 * time.Minute}}
	if c.user == "" {
		tok := strings.TrimSpace(os.Getenv("DBOLLO_TOKEN"))
		if c.tokenFile != "" {
			t, err := readSecretFile(c.tokenFile)
			if err != nil {
				return nil, err
			}
			tok = strings.TrimSpace(t)
		}
		if tok == "" {
			return nil, fmt.Errorf("请用 --user（密码放在 $DBOLLO_PASSWORD）或 $DBOLLO_TOKEN 登录 Dbollo")
		}
		cl.token = tok
		return cl, nil
	}
	pw := os.Getenv("DBOLLO_PASSWORD")
	if c.passwordFile != "" {
		p, err := readSecretFile(c.passwordFile)
		if err != nil {
			return nil, err
		}
		pw = p
	}
	if pw == "" {
		return nil, fmt.Errorf("缺少 Dbollo 密码：放在 $DBOLLO_PASSWORD 或 --password-file 指定的文件里")
	}
	if err := cl.do(ctx, "/api/login", map[string]string{"username": c.user, "password": pw}, nil); err != nil {
		return nil, fmt.Errorf("登录 Dbollo（%s）失败: %w", base, err)
	}
	return cl, nil
}

func (c *client) do(ctx context.Context, path string, body, out any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+path, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 256<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		var e struct {
			Error  string `json:"error"`
			Issues []struct {
				Path    string `json:"path"`
				Message string `json:"message"`
			} `json:"issues"`
		}
		msg := http.StatusText(resp.StatusCode)
		if json.Unmarshal(data, &e) == nil && e.Error != "" {
			msg = e.Error
			for _, is := range e.Issues {
				msg += "；" + strings.TrimPrefix(is.Path+": ", ": ") + is.Message
			}
		}
		if resp.StatusCode == 404 && strings.Contains(msg, "接口不存在") {
			msg = "这个 Dbollo 还不支持导出导入，请先升级到 1.3 或更新的版本"
		}
		return errors.New(msg)
	}
	if out != nil {
		return json.Unmarshal(data, out)
	}
	return nil
}

func passphrase(file string) (string, error) {
	if file != "" {
		return readSecretFile(file)
	}
	return os.Getenv("DBOLLO_EXPORT_PASSPHRASE"), nil
}

func newFlags(name, usage string, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprint(stderr, usage)
		fs.PrintDefaults()
	}
	return fs
}

// RunExport is dbollo export. Exit codes: 0 done, 1 failed, 2 bad usage.
func RunExport(args []string, stdout, stderr io.Writer) int {
	fs := newFlags("export", exportUsage, stderr)
	var c conn
	c.flags(fs)
	var apps, envs multiFlag
	fs.Var(&apps, "app", "只导出这些应用，逗号分隔或重复；不填就导出你能看到的全部应用")
	fs.Var(&envs, "env", "只导出这些环境，逗号分隔或重复；不填就导出全部环境")
	drafts := fs.Bool("drafts", false, "也导出还没发布的草稿")
	passFile := fs.String("passphrase-file", "", "从文件读加密敏感值的口令（默认读 $DBOLLO_EXPORT_PASSPHRASE；都没有就不导出敏感值）")
	out := fs.String("o", "", "写到这个文件（权限 0600）；不填就输出到标准输出")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "错误: 多余的参数 %s\n", strings.Join(fs.Args(), " "))
		return 2
	}
	pass, err := passphrase(*passFile)
	if err != nil {
		fmt.Fprintf(stderr, "错误: %v\n", err)
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	cl, err := c.open(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "错误: %v\n", err)
		return 2
	}
	var raw json.RawMessage
	if err := cl.do(ctx, "/api/export", core.ExportOptions{Apps: apps, Envs: envs, Drafts: *drafts, Passphrase: pass}, &raw); err != nil {
		fmt.Fprintf(stderr, "导出失败: %v\n", err)
		return 1
	}
	var b core.Bundle
	if err := json.Unmarshal(raw, &b); err != nil {
		fmt.Fprintf(stderr, "导出失败: 服务端返回的内容不是导出文件: %v\n", err)
		return 1
	}
	pretty, _ := json.MarshalIndent(json.RawMessage(raw), "", "  ")
	pretty = append(pretty, '\n')
	if *out == "" {
		_, _ = stdout.Write(pretty)
	} else {
		if err := writeFile(*out, pretty); err != nil {
			fmt.Fprintf(stderr, "错误: %v\n", err)
			return 1
		}
	}
	scopes := 0
	for _, a := range b.Apps {
		for _, e := range a.Envs {
			for _, cl := range e.Clusters {
				scopes += len(cl.Namespaces)
			}
		}
	}
	where := "标准输出"
	if *out != "" {
		where = *out
	}
	fmt.Fprintf(stderr, "已导出 %d 个应用、%d 个环境、%d 份配置到 %s。", len(b.Apps), len(b.Envs), scopes, where)
	switch {
	case b.Secrets.Count == 0:
		fmt.Fprintln(stderr, "没有敏感配置。")
	case b.Secrets.Mode == core.SecretsEncrypted:
		fmt.Fprintf(stderr, "%d 个敏感值已用口令加密，导入时要提供同一个口令。\n", b.Secrets.Count)
	default:
		fmt.Fprintf(stderr, "%d 个敏感配置没有导出值（没提供口令），导入后要手工填写。\n", b.Secrets.Count)
	}
	fmt.Fprintln(stderr, "文件里的普通配置是明文，请像对待数据库备份一样保管。")
	return 0
}

func writeFile(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// RunImport is dbollo import. Exit codes: 0 done (skipped conflicts
// included), 1 errors or conflicts, 2 bad usage.
func RunImport(args []string, stdout, stderr io.Writer) int {
	fs := newFlags("import", importUsage, stderr)
	var c conn
	c.flags(fs)
	file := fs.String("f", "", "导出文件")
	dryRun := fs.Bool("dry-run", false, "只列出将要做的改动，不写入")
	conflict := fs.String("conflict", "skip", "目标里已有不同内容时：skip、overwrite 或 fail")
	publish := fs.Bool("publish", false, "导入后发布（受审批、发布窗口和冻结约束）；默认只写入草稿")
	var apps, envs, envMap multiFlag
	fs.Var(&apps, "app", "只导入这些应用")
	fs.Var(&envs, "env", "只导入这些环境（导出文件里的名字）")
	fs.Var(&envMap, "env-map", "文件里的环境=目标环境，如 PRO=PROD；可重复")
	skipMembers := fs.Bool("skip-members", false, "不导入应用成员和环境授权")
	skipPolicies := fs.Bool("skip-policies", false, "不导入发布窗口")
	passFile := fs.String("passphrase-file", "", "从文件读口令（默认读 $DBOLLO_EXPORT_PASSPHRASE）")
	reportFile := fs.String("report", "", "把结果另存为 JSON 文件")
	verbose := fs.Bool("v", false, "也列出没有变化的项")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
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
	if *file == "" {
		return bad("请用 -f 指定导出文件")
	}
	m := map[string]string{}
	for _, kv := range envMap {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || strings.TrimSpace(k) == "" || strings.TrimSpace(v) == "" {
			return bad("--env-map 的格式是 文件环境=目标环境，收到「%s」", kv)
		}
		m[strings.ToUpper(strings.TrimSpace(k))] = strings.ToUpper(strings.TrimSpace(v))
	}
	data, err := os.ReadFile(*file)
	if err != nil {
		return bad("%v", err)
	}
	var b core.Bundle
	if err := json.Unmarshal(data, &b); err != nil || b.Format != core.BundleFormat {
		return bad("%s 不是 Dbollo 的导出文件", *file)
	}
	pass, err := passphrase(*passFile)
	if err != nil {
		return bad("%v", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	cl, err := c.open(ctx)
	if err != nil {
		return bad("%v", err)
	}
	opt := core.ImportOptions{DryRun: *dryRun, Conflict: *conflict, Publish: *publish, Passphrase: pass, Apps: apps, Envs: envs,
		EnvMap: m, SkipMembers: *skipMembers, SkipPolicies: *skipPolicies}
	var rep core.ImportReport
	if err := cl.do(ctx, "/api/import", map[string]any{"bundle": json.RawMessage(data), "options": opt}, &rep); err != nil {
		fmt.Fprintf(stderr, "导入失败: %v\n", err)
		return 1
	}
	if *reportFile != "" {
		rb, _ := json.MarshalIndent(rep, "", "  ")
		if err := writeFile(*reportFile, append(rb, '\n')); err != nil {
			fmt.Fprintf(stderr, "保存结果失败: %v\n", err)
		}
	}
	PrintReport(stdout, &rep, *verbose)
	if !rep.OK {
		return 1
	}
	return 0
}

var actionWords = map[string]string{
	"create": "新建", "update": "更新", "unchanged": "不变", "skip": "跳过", "conflict": "冲突", "error": "错误",
}

var kindWords = map[string]string{
	"env": "环境", "app": "应用", "namespace": "命名空间", "cluster": "集群", "member": "成员", "policy": "发布窗口", "config": "配置",
}

// PrintReport writes an import report for people.
func PrintReport(w io.Writer, rep *core.ImportReport, verbose bool) {
	if rep.DryRun {
		fmt.Fprintln(w, "预演（没有写入任何内容）：")
	}
	for _, s := range rep.Warnings {
		fmt.Fprintln(w, "注意: "+s)
	}
	for _, a := range rep.Actions {
		if a.Action == "unchanged" && !verbose {
			continue
		}
		line := fmt.Sprintf("  %-4s %-6s %s", actionWords[a.Action], kindWords[a.Kind], a.Target)
		var parts []string
		if n := len(a.Added) + len(a.Changed) + len(a.Removed); n > 0 {
			parts = append(parts, fmt.Sprintf("+%d ~%d -%d", len(a.Added), len(a.Changed), len(a.Removed)))
		}
		if a.Publish && rep.DryRun {
			parts = append(parts, "将发布")
		}
		if a.Detail != "" {
			parts = append(parts, a.Detail)
		}
		if len(a.MissingSecrets) > 0 {
			parts = append(parts, "缺少敏感值: "+strings.Join(a.MissingSecrets, ", "))
		}
		if a.Result != "" {
			parts = append(parts, a.Result)
		}
		if len(parts) > 0 {
			line += "  " + strings.Join(parts, "；")
		}
		fmt.Fprintln(w, line)
	}
	keys := make([]string, 0, len(rep.Summary))
	for k := range rep.Summary {
		keys = append(keys, k)
	}
	order := map[string]int{"create": 0, "update": 1, "unchanged": 2, "skip": 3, "conflict": 4, "error": 5}
	sort.Slice(keys, func(i, j int) bool { return order[keys[i]] < order[keys[j]] })
	var sum []string
	for _, k := range keys {
		sum = append(sum, fmt.Sprintf("%s %d", actionWords[k], rep.Summary[k]))
	}
	fmt.Fprintln(w, "合计: "+strings.Join(sum, "，"))
	switch {
	case rep.Aborted != "":
		fmt.Fprintln(w, "没有导入: "+rep.Aborted)
	case rep.DryRun && rep.OK:
		fmt.Fprintln(w, "预演通过。去掉 --dry-run 再运行一次就会写入。")
	case !rep.OK:
		fmt.Fprintln(w, "有错误或冲突，详见上面的列表。修好后可以再运行一次：已经导入的部分不会重复改动。")
	}
}

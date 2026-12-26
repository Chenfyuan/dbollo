package mcpserver

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

const usage = `dbollo mcp：只读的 MCP 服务器，让 AI 助手（Claude Desktop、Claude Code、Cursor 等）查询 Dbollo 的
应用、环境、命名空间、配置、发布记录和变更历史。它不能修改、发布、回滚或审批任何东西。

两种运行方式：
  stdio（默认）  由 AI 客户端启动，凭证放在环境变量里：
                   DBOLLO_TOKEN       应用的 Open API 令牌（建议 openapi:read），只能看这个应用
                   或 DBOLLO_USER + DBOLLO_PASSWORD   Dbollo 用户，看到的和他在控制台看到的一样
  --http ADDR    以 Streamable HTTP 提供服务（地址 http://ADDR/mcp），不保存任何凭证：
                 每个请求都要带 Authorization: Bearer <Dbollo Open API 令牌>，权限跟着令牌走

改草稿：加 --drafts（或 DBOLLO_MCP_DRAFTS=1），并在应用设置里创建 mcp:draft 令牌给它用。
  这种令牌只能读配置、改草稿、提交发布申请；发布、审批、回滚和查看敏感值都会被 Dbollo 拒绝。

示例：
  DBOLLO_SERVER=http://dbollo:8080 DBOLLO_TOKEN=dbt_... dbollo mcp
  dbollo mcp --server http://dbollo:8080 --http 127.0.0.1:8090

全部参数：
`

func envDefault(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func readSecretFile(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

// Run is the "dbollo mcp" command. It returns the process exit code:
// 0 success, 1 something failed, 2 bad usage.
func Run(args []string, version string, stderr io.Writer) int {
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprint(stderr, usage)
		fs.PrintDefaults()
	}
	server := fs.String("server", envDefault("DBOLLO_SERVER", "http://127.0.0.1:8080"), "Dbollo 地址（也可用 $DBOLLO_SERVER）")
	tokenFile := fs.String("token-file", envDefault("DBOLLO_TOKEN_FILE", ""), "从文件读 Open API 令牌（代替 $DBOLLO_TOKEN）")
	user := fs.String("user", envDefault("DBOLLO_USER", ""), "Dbollo 用户名（也可用 $DBOLLO_USER），密码放在 $DBOLLO_PASSWORD 或 --password-file")
	passwordFile := fs.String("password-file", envDefault("DBOLLO_PASSWORD_FILE", ""), "从文件读 Dbollo 密码")
	httpAddr := fs.String("http", envDefault("DBOLLO_MCP_HTTP", ""), "以 Streamable HTTP 监听这个地址，例如 127.0.0.1:8090；不填就用 stdio")
	redactKeys := fs.String("redact-keys", envDefault("DBOLLO_MCP_REDACT_KEYS", ""), "额外按键名打码的正则（不区分大小写），默认覆盖 password、secret、token 等；off 关闭（标记为密文的配置仍由服务端打码）")
	timeout := fs.Duration("timeout", 30*time.Second, "每次请求 Dbollo 的超时")
	drafts := fs.Bool("drafts", os.Getenv("DBOLLO_MCP_DRAFTS") == "1", "增加改草稿、提交发布申请的工具（也可用 DBOLLO_MCP_DRAFTS=1）；配合 mcp:draft 令牌使用，Dbollo 不允许这种令牌发布、审批或查看敏感值")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "dbollo mcp: 多余的参数 %q\n", fs.Args())
		return 2
	}
	logger := log.New(stderr, "dbollo mcp: ", log.LstdFlags)
	base, err := NormalizeBase(*server)
	if err != nil {
		logger.Print(err)
		return 2
	}
	red, err := NewRedactor(*redactKeys)
	if err != nil {
		logger.Print(err)
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if *httpAddr != "" {
		if os.Getenv("DBOLLO_TOKEN") != "" || *tokenFile != "" || *user != "" {
			logger.Print("HTTP 模式不使用 DBOLLO_TOKEN / DBOLLO_USER：每个请求用它自己带的令牌")
		}
		s, err := New(Options{Base: base, Redact: red, Version: version, Timeout: *timeout, Drafts: *drafts})
		if err != nil {
			logger.Print(err)
			return 2
		}
		srv := &http.Server{Addr: *httpAddr, Handler: s.HTTPHandler(), ReadHeaderTimeout: 10 * time.Second}
		go func() {
			<-ctx.Done()
			sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = srv.Shutdown(sctx)
		}()
		mode := "只读"
		if *drafts {
			mode = "可改草稿、提交发布申请"
		}
		logger.Printf("Streamable HTTP 已启动：http://%s/mcp（%s，%s）", *httpAddr, base, mode)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Print(err)
			return 1
		}
		return 0
	}

	// stdio: one identity for the whole process
	token := strings.TrimSpace(os.Getenv("DBOLLO_TOKEN"))
	if *tokenFile != "" {
		if token, err = readSecretFile(*tokenFile); err != nil {
			logger.Printf("读取 --token-file: %v", err)
			return 2
		}
	}
	var d *Dbollo
	switch {
	case token != "":
		d = WithToken(base, token, *timeout)
	case *user != "":
		pw := os.Getenv("DBOLLO_PASSWORD")
		if *passwordFile != "" {
			if pw, err = readSecretFile(*passwordFile); err != nil {
				logger.Printf("读取 --password-file: %v", err)
				return 2
			}
		}
		if pw == "" {
			logger.Print("用了 DBOLLO_USER 就要在 $DBOLLO_PASSWORD 或 --password-file 里给出密码")
			return 2
		}
		lctx, cancel := context.WithTimeout(ctx, *timeout)
		d, err = Login(lctx, base, *user, pw, *timeout)
		cancel()
		if err != nil {
			logger.Print(err)
			return 1
		}
	default:
		logger.Print("没有凭证：设置 DBOLLO_TOKEN（应用的 Open API 令牌），或 DBOLLO_USER 加 DBOLLO_PASSWORD")
		fs.Usage()
		return 2
	}
	// fail early with a clear message instead of on the first tool call
	var me struct {
		User  string `json:"user"`
		Admin bool   `json:"admin"`
		Agent bool   `json:"agent"`
	}
	cctx, cancel := context.WithTimeout(ctx, *timeout)
	err = d.Get(cctx, "/api/me", nil, &me)
	cancel()
	if err != nil {
		logger.Print(err)
		return 1
	}
	if *drafts && !me.Agent {
		logger.Printf("警告：--drafts 建议配合 mcp:draft 令牌使用；当前身份 %s 不是 Agent 令牌，Dbollo 会按它自己的权限处理写操作", me.User)
	}
	if *drafts {
		logger.Printf("以 %s 的身份连接 %s（可改草稿、提交发布申请，stdio）", me.User, base)
	} else {
		logger.Printf("以 %s 的身份读取 %s（只读，stdio）", me.User, base)
	}
	s, err := New(Options{Base: base, Fixed: d, Redact: red, Version: version, Timeout: *timeout, Drafts: *drafts})
	if err != nil {
		logger.Print(err)
		return 2
	}
	if err := s.RunStdio(ctx); err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, io.EOF) {
		logger.Print(err)
		return 1
	}
	return 0
}

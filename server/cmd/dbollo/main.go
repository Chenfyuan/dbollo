// Command dbollo runs the configuration center: console, management API,
// open API and client API in one process.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/Chenfyuan/dbollo/server/internal/apolloimport"
	"github.com/Chenfyuan/dbollo/server/internal/core"
	"github.com/Chenfyuan/dbollo/server/internal/httpapi"
	"github.com/Chenfyuan/dbollo/server/internal/mcpserver"
	"github.com/Chenfyuan/dbollo/server/internal/secure"
	"github.com/Chenfyuan/dbollo/server/internal/sso"
	"github.com/Chenfyuan/dbollo/server/internal/webui"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	if len(os.Args) > 1 && os.Args[1] == "import-apollo" {
		os.Exit(apolloimport.Run(os.Args[2:], os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "mcp" {
		// read-only MCP server for AI assistants; stdout carries the protocol
		os.Exit(mcpserver.Run(os.Args[2:], version, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "reset-password" {
		os.Exit(resetPassword(os.Args[2:]))
	}
	addr := flag.String("addr", envOr("DBOLLO_ADDR", ":8080"), "listen address")
	data := flag.String("data", envOr("DBOLLO_DATA", "./data"), "data directory (database and master key)")
	dsn := flag.String("db", envOr("DBOLLO_DB", ""), "database: empty for SQLite in -data, or mysql://user:pass@host:3306/db, postgres://user:pass@host:5432/db")
	keyFile := flag.String("master-key-file", envOr("DBOLLO_MASTER_KEY_FILE", ""), "file holding the hex master key (required with MySQL/PostgreSQL unless DBOLLO_MASTER_KEY is set)")
	nodeID := flag.String("node-id", envOr("DBOLLO_NODE_ID", ""), "replica id shown in the console (default: hostname + random suffix)")
	advertise := flag.String("advertise", envOr("DBOLLO_ADVERTISE", ""), "address of this replica shown in the console")
	shutdownDelay := flag.Duration("shutdown-delay", envDuration("DBOLLO_SHUTDOWN_DELAY", 0), "on SIGTERM, keep serving this long with /healthz failing before closing change streams, so load balancers stop routing here first (e.g. 5s in Kubernetes)")
	authConfig := flag.String("auth-config", envOr("DBOLLO_AUTH_CONFIG", ""), "YAML file with single sign-on providers (OIDC, OAuth2, CAS, LDAP); see docs/SSO.md")
	authDefault := flag.String("client-auth-default", envOr("DBOLLO_CLIENT_AUTH_DEFAULT", "enforce"), "client auth mode of new apps that do not choose one: enforce (clients need a token), warn (tokenless clients are served but flagged) or off")
	authMin := flag.String("client-auth-min", envOr("DBOLLO_CLIENT_AUTH_MIN", "off"), "raise every app to at least this client auth mode (off, warn or enforce); use warn to find tokenless clients of all apps before enforcing")
	demo := flag.Bool("demo", false, "load sample apps into an empty instance")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println("dbollo", version)
		return
	}

	policy := core.AuthPolicy{Default: *authDefault, Min: *authMin}
	if err := policy.Validate(); err != nil {
		log.Fatalf("-client-auth-default / -client-auth-min: %v", err)
	}

	clustered := strings.HasPrefix(*dsn, "mysql://") || strings.HasPrefix(*dsn, "postgres://") || strings.HasPrefix(*dsn, "postgresql://")
	var key []byte
	var err error
	switch {
	case *keyFile != "":
		key, err = secure.LoadKeyFile(*keyFile)
	case clustered && os.Getenv("DBOLLO_MASTER_KEY") == "":
		// replicas must share one key, so never generate one per node
		log.Fatal("with MySQL or PostgreSQL every replica needs the same master key: set DBOLLO_MASTER_KEY (64 hex characters) or -master-key-file")
	default:
		if err := os.MkdirAll(*data, 0o700); err != nil {
			log.Fatal(err)
		}
		key, err = secure.LoadOrCreateKey(*data)
	}
	if err != nil {
		log.Fatal(err)
	}
	cipher, err := secure.NewCipher(key)
	if err != nil {
		log.Fatal(err)
	}
	where := *dsn
	if where == "" {
		if err := os.MkdirAll(*data, 0o700); err != nil {
			log.Fatal(err)
		}
		where = filepath.Join(*data, "dbollo.db")
	}
	var ssoConf *sso.Config
	if *authConfig != "" {
		if ssoConf, err = sso.Load(*authConfig); err != nil {
			log.Fatal(err)
		}
		for _, p := range ssoConf.Providers {
			log.Printf("single sign-on: %s (%s, %s)", p.ID, p.Type, p.Name)
		}
		log.Printf("single sign-on: password login for %s", ssoConf.PasswordLogin)
	}
	db, err := core.Open(where)
	if err != nil {
		log.Fatalf("database %s: %v", core.RedactDSN(where), err)
	}
	svc, err := core.NewWithOptions(db, cipher, core.Options{NodeID: *nodeID, Addr: *advertise, Version: version, ClientAuth: policy, DemoAdmin: *demo})
	if err != nil {
		log.Fatal(err)
	}
	if *demo {
		if err := svc.SeedDemo("admin"); err != nil {
			log.Fatalf("demo data: %v", err)
		}
		log.Printf("demo data loaded (users lihua / wangfang, password demo1234)")
	}
	svc.StartScheduler(time.Second)
	baseCtx, cancelBase := context.WithCancel(context.Background())
	api := httpapi.NewWithSSO(svc, webui.FS(), sso.NewManager(ssoConf, cipher))
	srv := &http.Server{
		Addr:              *addr,
		BaseContext:       func(net.Listener) context.Context { return baseCtx },
		Handler:           api,
		ReadHeaderTimeout: 10 * time.Second,
	}
	if p := svc.ClientAuthPolicy(); p.Min != core.AuthOff {
		log.Printf("client auth: every app is raised to at least %q (-client-auth-min)", p.Min)
	}
	go func() {
		log.Printf("Dbollo %s listening on %s (database: %s, %s)", version, *addr, db.Dialect, core.RedactDSN(where))
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatal(err)
		}
	}()
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop
	// Graceful shutdown: fail /healthz and refuse new change streams, give
	// load balancers shutdownDelay to stop routing here, then end the open
	// streams so clients reconnect elsewhere, and let in-flight requests
	// (a publish, say) finish before closing.
	api.Drain()
	if *shutdownDelay > 0 {
		log.Printf("draining for %s", *shutdownDelay)
		select {
		case <-time.After(*shutdownDelay):
		case <-stop: // a second signal skips the wait
		}
	}
	api.CloseStreams()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		log.Printf("shutdown: %v", err)
	}
	cancelBase()
	svc.Close(ctx) // hands over leadership and leaves the replica list
	db.Close()
	log.Printf("bye")
}

func envDuration(k string, d time.Duration) time.Duration {
	v := os.Getenv(k)
	if v == "" {
		return d
	}
	x, err := time.ParseDuration(v)
	if err != nil {
		log.Fatalf("%s: %v", k, err)
	}
	return x
}

func envOr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

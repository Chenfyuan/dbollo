// Command dbollo runs the configuration center: console, management API,
// open API and client API in one process.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/Chenfyuan/dbollo/server/internal/apolloimport"
	"github.com/Chenfyuan/dbollo/server/internal/bundlecli"
	"github.com/Chenfyuan/dbollo/server/internal/core"
	"github.com/Chenfyuan/dbollo/server/internal/httpapi"
	"github.com/Chenfyuan/dbollo/server/internal/mcpserver"
	"github.com/Chenfyuan/dbollo/server/internal/sso"
	"github.com/Chenfyuan/dbollo/server/internal/webui"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	if len(os.Args) > 1 && os.Args[1] == "import-apollo" {
		os.Exit(apolloimport.Run(os.Args[2:], os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "export" {
		os.Exit(bundlecli.RunExport(os.Args[2:], os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "import" {
		os.Exit(bundlecli.RunImport(os.Args[2:], os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "mcp" {
		// read-only MCP server for AI assistants; stdout carries the protocol
		os.Exit(mcpserver.Run(os.Args[2:], version, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "reset-password" {
		os.Exit(resetPassword(os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == "keys" {
		os.Exit(runKeys(os.Args[2:], os.Stdout, os.Stderr))
	}
	addr := flag.String("addr", envOr("DBOLLO_ADDR", ":8080"), "listen address")
	st := addStoreFlags(flag.CommandLine)
	nodeID := flag.String("node-id", envOr("DBOLLO_NODE_ID", ""), "replica id shown in the console (default: hostname + random suffix)")
	advertise := flag.String("advertise", envOr("DBOLLO_ADVERTISE", ""), "address of this replica shown in the console")
	shutdownDelay := flag.Duration("shutdown-delay", envDuration("DBOLLO_SHUTDOWN_DELAY", 0), "on SIGTERM, keep serving this long with /healthz failing before closing change streams, so load balancers stop routing here first (e.g. 5s in Kubernetes)")
	authConfig := flag.String("auth-config", envOr("DBOLLO_AUTH_CONFIG", ""), "YAML file with single sign-on providers (OIDC, OAuth2, CAS, LDAP); see docs/SSO.md")
	authDefault := flag.String("client-auth-default", envOr("DBOLLO_CLIENT_AUTH_DEFAULT", "enforce"), "client auth mode of new apps that do not choose one: enforce (clients need a token), warn (tokenless clients are served but flagged) or off")
	authMin := flag.String("client-auth-min", envOr("DBOLLO_CLIENT_AUTH_MIN", "off"), "raise every app to at least this client auth mode (off, warn or enforce); use warn to find tokenless clients of all apps before enforcing")
	dbWait := flag.Duration("db-wait", envDuration("DBOLLO_DB_WAIT", 0), "at startup, keep retrying an unreachable database this long before exiting (0: until it answers); /livez answers meanwhile")
	trusted := flag.String("trusted-proxies", envOr("DBOLLO_TRUSTED_PROXIES", httpapi.DefaultTrustedProxies), "comma separated addresses or CIDR ranges of the load balancers / reverse proxies whose X-Forwarded-For and X-Real-IP are believed (none: trust no proxy)")
	trustedOrigins := flag.String("trusted-origins", envOr("DBOLLO_TRUSTED_ORIGINS", ""), "comma separated origins, e.g. https://dbollo.example.com, whose browser requests may change data besides the console's own address and publicUrl; needed only when a reverse proxy rewrites Host and the browser sends no Sec-Fetch-Site")
	webhookAllow := flag.String("webhook-allow", envOr("DBOLLO_WEBHOOK_ALLOW", ""), "addresses or CIDR ranges webhooks may reach besides public addresses, e.g. 10.20.0.0/16 (private: all internal ranges); by default this host, internal networks and cloud metadata addresses are refused")
	metricSources := flag.String("metric-sources", envOr("DBOLLO_METRIC_SOURCES", ""), "YAML file listing the metric sources (Prometheus) metric gates may query; see docs/GATES.md")
	promURL := flag.String("prometheus-url", envOr("DBOLLO_PROMETHEUS_URL", ""), "Prometheus base URL used as the \"default\" metric source of metric gates, e.g. http://prometheus:9090")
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

	var ssoConf *sso.Config
	if *authConfig != "" {
		var err error
		if ssoConf, err = sso.Load(*authConfig); err != nil {
			log.Fatal(err)
		}
		for _, p := range ssoConf.Providers {
			log.Printf("single sign-on: %s (%s, %s)", p.ID, p.Type, p.Name)
		}
		log.Printf("single sign-on: password login for %s", ssoConf.PasswordLogin)
	}
	sources, err := core.LoadMetricSources(*metricSources, *promURL)
	if err != nil {
		log.Fatal(err)
	}
	for _, c := range sources {
		log.Printf("metric gate source: %s (%s)", c.Name, core.RedactDSN(c.URL))
	}
	proxies, err := httpapi.ParseTrustedProxies(*trusted)
	if err != nil {
		log.Fatalf("-trusted-proxies: %v", err)
	}
	kopt, err := st.keyringOptions(context.Background())
	if err != nil {
		log.Fatal(err)
	}

	// Listen before the database answers: /livez is 200 and /readyz 503
	// while this replica waits for it, so a database outage keeps new
	// replicas waiting instead of crash-looping.
	var handler atomic.Pointer[http.Handler]
	starting := httpapi.Starting(*nodeID)
	handler.Store(&starting)
	baseCtx, cancelBase := context.WithCancel(context.Background())
	srv := &http.Server{
		Addr:              *addr,
		BaseContext:       func(net.Listener) context.Context { return baseCtx },
		Handler:           http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { (*handler.Load()).ServeHTTP(w, r) }),
		ReadHeaderTimeout: 10 * time.Second,
	}
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		log.Fatal(err)
	}
	go func() {
		if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			log.Fatal(err)
		}
	}()

	var (
		db    *core.DB
		ring  *core.Keyring
		where string
		svc   *core.Service
	)
	err = retryStartup(*dbWait, func() error {
		var err error
		if db, ring, where, err = st.openWith(context.Background(), kopt); err != nil {
			return err
		}
		svc, err = core.NewWithOptions(db, ring.Cipher(), core.Options{NodeID: *nodeID, Addr: *advertise, Version: version, ClientAuth: policy, DemoAdmin: *demo, Keyring: ring, WebhookAllow: *webhookAllow, MetricSources: sources})
		if err != nil {
			db.Close()
		}
		return err
	})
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
	api := httpapi.NewWithSSO(svc, webui.FS(), sso.NewManager(ssoConf, ring.Cipher()))
	api.Proxies = proxies
	if *trustedOrigins != "" {
		if err := api.SetTrustedOrigins(strings.Split(*trustedOrigins, ",")); err != nil {
			log.Fatalf("-trusted-origins: %v", err)
		}
	}
	log.Printf("trusted proxies (X-Forwarded-For): %s", proxies)
	if p := svc.ClientAuthPolicy(); p.Min != core.AuthOff {
		log.Printf("client auth: every app is raised to at least %q (-client-auth-min)", p.Min)
	}
	var ready http.Handler = api
	handler.Store(&ready)
	log.Printf("Dbollo %s listening on %s (database: %s, %s; secrets: data key %d, wrapped by %s)", version, *addr, db.Dialect, core.RedactDSN(where), ring.Cipher().ActiveVersion(), ring.Primary())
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

// retryStartup runs open until it succeeds, waiting 1s, 2s, 4s ... up to 30s
// (with jitter) between tries, and gives up after wait (0: never).
func retryStartup(wait time.Duration, open func() error) error {
	start := time.Now()
	delay := time.Second
	for try := 1; ; try++ {
		err := open()
		if err == nil {
			if try > 1 {
				log.Printf("startup: database reachable after %d tries", try)
			}
			return nil
		}
		if wait > 0 && time.Since(start)+delay > wait {
			return fmt.Errorf("startup: giving up after %s: %w", time.Since(start).Round(time.Second), err)
		}
		d := delay/2 + time.Duration(rand.Int64N(int64(delay/2)+1))
		log.Printf("startup: %v (try %d, retrying in %s)", err, try, d.Round(100*time.Millisecond))
		time.Sleep(d)
		delay = min(2*delay, 30*time.Second)
	}
}

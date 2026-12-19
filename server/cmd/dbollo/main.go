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
	"github.com/Chenfyuan/dbollo/server/internal/secure"
	"github.com/Chenfyuan/dbollo/server/internal/webui"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	if len(os.Args) > 1 && os.Args[1] == "import-apollo" {
		os.Exit(apolloimport.Run(os.Args[2:], os.Stdout, os.Stderr))
	}
	addr := flag.String("addr", envOr("DBOLLO_ADDR", ":8080"), "listen address")
	data := flag.String("data", envOr("DBOLLO_DATA", "./data"), "data directory (database and master key)")
	dsn := flag.String("db", envOr("DBOLLO_DB", ""), "database: empty for SQLite in -data, or mysql://user:pass@host:3306/db, postgres://user:pass@host:5432/db")
	keyFile := flag.String("master-key-file", envOr("DBOLLO_MASTER_KEY_FILE", ""), "file holding the hex master key (required with MySQL/PostgreSQL unless DBOLLO_MASTER_KEY is set)")
	nodeID := flag.String("node-id", envOr("DBOLLO_NODE_ID", ""), "replica id shown in the console (default: hostname + random suffix)")
	advertise := flag.String("advertise", envOr("DBOLLO_ADVERTISE", ""), "address of this replica shown in the console")
	demo := flag.Bool("demo", false, "load sample apps into an empty instance")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println("dbollo", version)
		return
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
	db, err := core.Open(where)
	if err != nil {
		log.Fatalf("database %s: %v", core.RedactDSN(where), err)
	}
	svc, err := core.NewWithOptions(db, cipher, core.Options{NodeID: *nodeID, Addr: *advertise, Version: version})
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
	srv := &http.Server{
		Addr:              *addr,
		BaseContext:       func(net.Listener) context.Context { return baseCtx },
		Handler:           httpapi.New(svc, webui.FS()),
		ReadHeaderTimeout: 10 * time.Second,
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
	cancelBase() // ends open watch streams so shutdown is quick
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
	svc.Close(ctx) // hands over leadership and leaves the replica list
	db.Close()
	log.Printf("bye")
}

func envOr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

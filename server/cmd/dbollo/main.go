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
	"syscall"
	"time"

	"github.com/Chenfyuan/dbollo/server/internal/core"
	"github.com/Chenfyuan/dbollo/server/internal/httpapi"
	"github.com/Chenfyuan/dbollo/server/internal/secure"
	"github.com/Chenfyuan/dbollo/server/internal/webui"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	addr := flag.String("addr", envOr("DBOLLO_ADDR", ":8080"), "listen address")
	data := flag.String("data", envOr("DBOLLO_DATA", "./data"), "data directory (database and master key)")
	demo := flag.Bool("demo", false, "load sample apps into an empty instance")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println("dbollo", version)
		return
	}

	if err := os.MkdirAll(*data, 0o700); err != nil {
		log.Fatal(err)
	}
	key, err := secure.LoadOrCreateKey(*data)
	if err != nil {
		log.Fatal(err)
	}
	cipher, err := secure.NewCipher(key)
	if err != nil {
		log.Fatal(err)
	}
	db, err := core.OpenDB(filepath.Join(*data, "dbollo.db"))
	if err != nil {
		log.Fatal(err)
	}
	svc, err := core.New(db, cipher)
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
		log.Printf("Dbollo %s listening on %s (data: %s)", version, *addr, *data)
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
	svc.StopScheduler()
	db.Close()
	log.Printf("bye")
}

func envOr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

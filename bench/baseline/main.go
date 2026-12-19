// Command baseline is the reference point for the pull benchmark: a bare
// net/http server that answers the config fetch path with fixed bytes and
// an ETag, doing no work of its own. Comparing Dbollo with it shows how much
// of a fetch is Dbollo's own code and how much is HTTP and TCP.
//
//	go run ./baseline -addr 127.0.0.1:18090 -body fetch.json
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"log"
	"net/http"
	"os"
	"time"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:18090", "listen address")
	bodyFile := flag.String("body", "", "response body (for example a real Dbollo fetch response)")
	flag.Parse()
	body := []byte(`{"configurations":{}}`)
	if *bodyFile != "" {
		b, err := os.ReadFile(*bodyFile)
		if err != nil {
			log.Fatal(err)
		}
		body = b
	}
	sum := sha256.Sum256(body)
	etag := `"` + hex.EncodeToString(sum[:8]) + `"`
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/configs/{app}/{env}/{cluster}/{ns}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", etag)
		if r.Header.Get("If-None-Match") == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	})
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, r *http.Request) {})
	srv := &http.Server{Addr: *addr, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	log.Printf("baseline listening on %s (%d byte body)", *addr, len(body))
	log.Fatal(srv.ListenAndServe())
}

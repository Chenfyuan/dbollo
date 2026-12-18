package dbollo_test

import (
	"log"
	"os"

	"github.com/Chenfyuan/dbollo/server/sdk/dbollo"
)

func Example() {
	client, err := dbollo.New(dbollo.Options{
		Server:     "http://dbollo.internal:8080",
		App:        "order-service",
		Env:        "PRO",
		Namespaces: []string{"application", "risk-rules"},
		Token:      os.Getenv("DBOLLO_TOKEN"),
		Labels:     []string{"canary"},
		CacheDir:   "/var/cache/dbollo",
	})
	if err != nil {
		log.Fatal(err)
	}
	defer client.Close()

	port := client.Get("application", "server.port")
	rules := client.Content("risk-rules")
	log.Println(port, len(rules))

	client.OnChange(func(e dbollo.ChangeEvent) {
		log.Printf("命名空间 %s 更新到 v%d：%v", e.Namespace, e.Version, e.Changes)
	})
}

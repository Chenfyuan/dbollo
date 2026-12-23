// Package testdb gives each test its own empty database.
//
// By default that is a SQLite file in a temp dir. With DBOLLO_TEST_DB set to
// a MySQL or PostgreSQL server, e.g.
//
//	DBOLLO_TEST_DB=mysql://root:dbollo@127.0.0.1:3306/
//	DBOLLO_TEST_DB=postgres://postgres:dbollo@127.0.0.1:5432/postgres?sslmode=disable
//
// a fresh database is created on that server for every test and dropped
// afterwards, so the same suites cover all three backends.
package testdb

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-sql-driver/mysql"
	_ "github.com/jackc/pgx/v5/stdlib"
)

// Tests sign in as admin / admin123. A real first start generates the
// admin password unless DBOLLO_ADMIN_PASSWORD is set, so set it here for
// every test binary that uses a test database.
func init() {
	if os.Getenv("DBOLLO_ADMIN_PASSWORD") == "" {
		os.Setenv("DBOLLO_ADMIN_PASSWORD", "admin123")
	}
	// test webhook receivers run on this host, which webhooks may not
	// reach by default; tests of that rule set their own allow list
	if _, ok := os.LookupEnv("DBOLLO_WEBHOOK_ALLOW"); !ok {
		os.Setenv("DBOLLO_WEBHOOK_ALLOW", "127.0.0.0/8,::1/128")
	}
}

// Server returns the configured test server DSN, or "" for SQLite.
func Server() string { return strings.TrimSpace(os.Getenv("DBOLLO_TEST_DB")) }

// Kind names the backend under test: sqlite, mysql or postgres.
func Kind() string {
	s := Server()
	switch {
	case strings.HasPrefix(s, "mysql://"):
		return "mysql"
	case strings.HasPrefix(s, "postgres://"), strings.HasPrefix(s, "postgresql://"):
		return "postgres"
	}
	return "sqlite"
}

// DSN creates an empty database for t and returns a DSN for core.Open.
func DSN(t testing.TB) string {
	t.Helper()
	srv := Server()
	if srv == "" {
		return filepath.Join(t.TempDir(), "t.db")
	}
	u, err := url.Parse(srv)
	if err != nil {
		t.Fatalf("DBOLLO_TEST_DB: %v", err)
	}
	b := make([]byte, 5)
	_, _ = rand.Read(b)
	name := "dbollo_t_" + hex.EncodeToString(b)
	var admin *sql.DB
	switch Kind() {
	case "mysql":
		cfg := mysql.NewConfig()
		cfg.Net, cfg.Addr = "tcp", u.Host
		cfg.User = u.User.Username()
		cfg.Passwd, _ = u.User.Password()
		admin, err = sql.Open("mysql", cfg.FormatDSN())
		if err == nil {
			_, err = admin.Exec("CREATE DATABASE " + name + " CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_bin")
		}
	default:
		admin, err = sql.Open("pgx", srv)
		if err == nil {
			_, err = admin.Exec("CREATE DATABASE " + name)
		}
	}
	if err != nil {
		t.Fatalf("creating test database: %v", err)
	}
	t.Cleanup(func() {
		if Kind() == "mysql" {
			_, _ = admin.Exec("DROP DATABASE IF EXISTS " + name)
		} else {
			_, _ = admin.Exec("DROP DATABASE IF EXISTS " + name + " WITH (FORCE)")
		}
		admin.Close()
	})
	d := *u
	d.Path = "/" + name
	return d.String()
}

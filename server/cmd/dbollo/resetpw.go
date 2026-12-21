package main

import (
	"bufio"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Chenfyuan/dbollo/server/internal/core"
)

// resetPassword implements "dbollo reset-password": it sets a user's
// password straight in the database, for when nobody who can sign in is an
// admin (a lost one-time password, or every admin locked or disabled). The
// account is enabled and unlocked, and the user must choose a new password
// at the next sign-in. Run it where the server's database is reachable.
func resetPassword(args []string) int {
	fs := flag.NewFlagSet("reset-password", flag.ContinueOnError)
	user := fs.String("user", "admin", "user whose password to reset")
	data := fs.String("data", envOr("DBOLLO_DATA", "./data"), "data directory of a SQLite deployment")
	dsn := fs.String("db", envOr("DBOLLO_DB", ""), "database of a MySQL or PostgreSQL deployment (same as the server's -db)")
	stdin := fs.Bool("password-stdin", false, "read the new password from standard input instead of generating one")
	fs.SetOutput(os.Stderr)
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: dbollo reset-password [-user admin] [-data ./data | -db DSN] [-password-stdin]")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	where := *dsn
	if where == "" {
		where = filepath.Join(*data, "dbollo.db")
		if _, err := os.Stat(where); err != nil {
			fmt.Fprintf(os.Stderr, "no database at %s: pass -data or -db\n", where)
			return 1
		}
	}
	pw := ""
	if *stdin {
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && line == "" {
			fmt.Fprintln(os.Stderr, "reading the password:", err)
			return 1
		}
		pw = strings.TrimRight(line, "\r\n")
	} else {
		pw = core.RandomPassword()
	}
	db, err := core.Open(where)
	if err != nil {
		fmt.Fprintf(os.Stderr, "database %s: %v\n", core.RedactDSN(where), err)
		return 1
	}
	defer db.Close()
	if err := core.ResetPasswordOffline(db, *user, pw); err != nil {
		fmt.Fprintln(os.Stderr, "reset failed:", err)
		return 1
	}
	if *stdin {
		fmt.Printf("password of %s reset; it must be changed at the next sign-in\n", *user)
	} else {
		fmt.Printf("new one-time password for %s: %s\nit must be changed at the next sign-in\n", *user, pw)
	}
	return 0
}

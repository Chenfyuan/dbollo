package core

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib"
)

// Dialect is the SQL database behind the service. SQLite is the zero-config
// single-node default; MySQL and PostgreSQL let several stateless replicas
// share one database.
type Dialect int

const (
	SQLite Dialect = iota
	MySQL
	Postgres
)

func (d Dialect) String() string {
	switch d {
	case MySQL:
		return "mysql"
	case Postgres:
		return "postgres"
	}
	return "sqlite"
}

// DB wraps *sql.DB so the domain code can keep writing one SQL dialect
// (SQLite's, with ? placeholders and ON CONFLICT upserts). Each query is
// rewritten once for the target database and cached.
type DB struct {
	*sql.DB
	Dialect Dialect
	queries sync.Map // original -> rewritten
}

// Tx is a transaction on DB. On MySQL and PostgreSQL every transaction
// begins by locking one row, so write transactions run one at a time
// across all replicas, exactly as SQLite's BEGIN IMMEDIATE does on one
// node. Config writes are human-paced, so this costs nothing in practice
// and keeps read-modify-write sequences (next release version, draft
// hash checks) correct without per-query locking.
type Tx struct {
	*sql.Tx
	db *DB
}

// Clustered reports whether several replicas may share this database.
func (db *DB) Clustered() bool { return db.Dialect != SQLite }

// Open opens a database by DSN:
//
//	./data/dbollo.db or sqlite:./data/dbollo.db
//	mysql://user:pass@host:3306/dbollo?tls=true
//	postgres://user:pass@host:5432/dbollo?sslmode=disable
//
// and brings its schema up to date. Concurrent replicas may call Open at
// the same time: migrations run under a database-wide lock.
func Open(dsn string) (*DB, error) {
	switch {
	case strings.HasPrefix(dsn, "mysql://"):
		return openMySQL(dsn)
	case strings.HasPrefix(dsn, "postgres://"), strings.HasPrefix(dsn, "postgresql://"):
		return openPostgres(dsn)
	default:
		return OpenDB(strings.TrimPrefix(strings.TrimPrefix(dsn, "sqlite://"), "sqlite:"))
	}
}

// RedactDSN hides the password in a DSN for logging.
func RedactDSN(dsn string) string {
	u, err := url.Parse(dsn)
	if err != nil || u.User == nil {
		return dsn
	}
	if _, ok := u.User.Password(); ok {
		u.User = url.UserPassword(u.User.Username(), "xxxxx")
	}
	return u.String()
}

func openMySQL(dsn string) (*DB, error) {
	u, err := url.Parse(dsn)
	if err != nil {
		return nil, fmt.Errorf("mysql dsn: %w", err)
	}
	cfg := mysql.NewConfig()
	cfg.Net = "tcp"
	cfg.Addr = u.Host
	if u.Port() == "" {
		cfg.Addr = u.Host + ":3306"
	}
	cfg.User = u.User.Username()
	cfg.Passwd, _ = u.User.Password()
	cfg.DBName = strings.TrimPrefix(u.Path, "/")
	cfg.ParseTime = false
	cfg.InterpolateParams = true  // one round trip per query, no server-side prepare
	cfg.ClientFoundRows = true    // RowsAffected counts matched rows, as SQLite does
	cfg.Collation = "utf8mb4_bin" // tables themselves use utf8mb4_0900_bin
	cfg.Params = map[string]string{}
	q := u.Query()
	for k, v := range q {
		switch k {
		case "tls":
			cfg.TLSConfig = v[0]
		case "timeout":
			if d, err := time.ParseDuration(v[0]); err == nil {
				cfg.Timeout = d
			}
		default:
			cfg.Params[k] = v[0]
		}
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = 5 * time.Second
	}
	conn, err := mysql.NewConnector(cfg)
	if err != nil {
		return nil, err
	}
	raw := sql.OpenDB(conn)
	return finishOpen(raw, MySQL)
}

func openPostgres(dsn string) (*DB, error) {
	raw, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, err
	}
	return finishOpen(raw, Postgres)
}

func finishOpen(raw *sql.DB, d Dialect) (*DB, error) {
	raw.SetMaxOpenConns(envInt("DBOLLO_DB_MAX_OPEN", 32))
	raw.SetMaxIdleConns(envInt("DBOLLO_DB_MAX_IDLE", 16))
	raw.SetConnMaxLifetime(30 * time.Minute)
	db := &DB{DB: raw, Dialect: d}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var err error
	for i := 0; i < 30; i++ { // databases started next to us may need a moment
		if err = raw.PingContext(ctx); err == nil {
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
			continue
		}
		break
	}
	if err != nil {
		raw.Close()
		return nil, fmt.Errorf("connect %s: %w", d, err)
	}
	if err := db.WithInitLock(func() error { return migrateRemote(db) }); err != nil {
		raw.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	return db, nil
}

// WithInitLock runs fn while holding a database-wide lock, so replicas
// starting together migrate and bootstrap one after another. On SQLite it
// just runs fn.
func (db *DB) WithInitLock(fn func() error) error {
	if !db.Clustered() {
		return fn()
	}
	ctx := context.Background()
	conn, err := db.DB.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	switch db.Dialect {
	case MySQL:
		var got sql.NullInt64
		if err := conn.QueryRowContext(ctx, `SELECT GET_LOCK('dbollo_init', 120)`).Scan(&got); err != nil {
			return err
		}
		if got.Int64 != 1 {
			return errors.New("timed out waiting for another replica to finish migrating")
		}
		defer conn.ExecContext(ctx, `SELECT RELEASE_LOCK('dbollo_init')`)
	case Postgres:
		if _, err := conn.ExecContext(ctx, `SELECT pg_advisory_lock(72710001)`); err != nil {
			return err
		}
		defer conn.ExecContext(ctx, `SELECT pg_advisory_unlock(72710001)`)
	}
	return fn()
}

// ---------- query helpers ----------

func (db *DB) rw(q string) string {
	if db.Dialect == SQLite {
		return q
	}
	if v, ok := db.queries.Load(q); ok {
		return v.(string)
	}
	out := rewrite(q, db.Dialect)
	db.queries.Store(q, out)
	return out
}

// normArgs turns Go bools into 0/1: flag columns are integers everywhere.
func normArgs(args []any) []any {
	for i, a := range args {
		if b, ok := a.(bool); ok {
			if b {
				args[i] = int64(1)
			} else {
				args[i] = int64(0)
			}
		}
	}
	return args
}

func (db *DB) Exec(q string, args ...any) (sql.Result, error) {
	return db.DB.Exec(db.rw(q), normArgs(args)...)
}

func (db *DB) Query(q string, args ...any) (*sql.Rows, error) {
	return db.DB.Query(db.rw(q), normArgs(args)...)
}

func (db *DB) QueryRow(q string, args ...any) *sql.Row {
	return db.DB.QueryRow(db.rw(q), normArgs(args)...)
}

// Begin starts a write transaction (see Tx).
func (db *DB) Begin() (*Tx, error) {
	if db.Dialect == SQLite {
		tx, err := db.DB.Begin()
		if err != nil {
			return nil, err
		}
		return &Tx{Tx: tx, db: db}, nil
	}
	tx, err := db.DB.BeginTx(context.Background(), &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, err
	}
	var v string
	if err := tx.QueryRow(`SELECT v FROM dbollo_meta WHERE k = 'writer' FOR UPDATE`).Scan(&v); err != nil {
		tx.Rollback()
		return nil, fmt.Errorf("writer lock: %w", err)
	}
	return &Tx{Tx: tx, db: db}, nil
}

// InsertID runs an INSERT into a table with an "id" identity column and
// returns the new id (RETURNING on PostgreSQL, LastInsertId elsewhere).
func (db *DB) InsertID(q string, args ...any) (int64, error) {
	return insertID(db.DB, db, q, args)
}

func (tx *Tx) Exec(q string, args ...any) (sql.Result, error) {
	return tx.Tx.Exec(tx.db.rw(q), normArgs(args)...)
}

func (tx *Tx) Query(q string, args ...any) (*sql.Rows, error) {
	return tx.Tx.Query(tx.db.rw(q), normArgs(args)...)
}

func (tx *Tx) QueryRow(q string, args ...any) *sql.Row {
	return tx.Tx.QueryRow(tx.db.rw(q), normArgs(args)...)
}

// InsertID is DB.InsertID inside the transaction.
func (tx *Tx) InsertID(q string, args ...any) (int64, error) {
	return insertID(tx.Tx, tx.db, q, args)
}

type rawExecer interface {
	Exec(string, ...any) (sql.Result, error)
	QueryRow(string, ...any) *sql.Row
}

func insertID(x rawExecer, db *DB, q string, args []any) (int64, error) {
	if db.Dialect == Postgres {
		var id int64
		err := x.QueryRow(db.rw(q+` RETURNING id`), normArgs(args)...).Scan(&id)
		return id, err
	}
	res, err := x.Exec(db.rw(q), normArgs(args)...)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// isUnique reports a unique or primary key violation on any database.
func isUnique(err error) bool {
	if err == nil {
		return false
	}
	var me *mysql.MySQLError
	if errors.As(err, &me) {
		return me.Number == 1062
	}
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		return pe.Code == "23505"
	}
	return strings.Contains(err.Error(), "UNIQUE constraint")
}

// ---------- SQL rewriting ----------

var (
	onConflictRe = regexp.MustCompile(`(?s)ON CONFLICT\s*\([^)]*\)\s*DO UPDATE SET`)
	excludedRe   = regexp.MustCompile(`excluded\.(\w+)`)
	// identifiers that are reserved words in MySQL
	mysqlReserved = map[string]bool{"key": true, "schema": true}
)

// rewrite turns the SQLite-flavoured SQL the service is written in into
// the target dialect: ? placeholders become $n on PostgreSQL; on MySQL
// upserts become ON DUPLICATE KEY UPDATE and reserved column names are
// quoted. String literals are left untouched.
func rewrite(q string, d Dialect) string {
	if d == MySQL {
		q = onConflictRe.ReplaceAllString(q, "ON DUPLICATE KEY UPDATE")
		q = excludedRe.ReplaceAllString(q, "VALUES($1)")
	}
	var b strings.Builder
	b.Grow(len(q) + 16)
	n := 0
	for i := 0; i < len(q); {
		c := q[i]
		switch {
		case c == '\'':
			j := i + 1
			for j < len(q) {
				if q[j] == '\'' {
					if j+1 < len(q) && q[j+1] == '\'' {
						j += 2
						continue
					}
					break
				}
				j++
			}
			lit := q[i:min(j+1, len(q))]
			if d == MySQL {
				lit = strings.ReplaceAll(lit, `\`, `\\`)
			}
			b.WriteString(lit)
			i = j + 1
		case c == '?' && d == Postgres:
			n++
			fmt.Fprintf(&b, "$%d", n)
			i++
		case isIdentStart(c):
			j := i
			for j < len(q) && isIdent(q[j]) {
				j++
			}
			w := q[i:j]
			prevDot := i > 0 && q[i-1] == '.'
			if d == MySQL && mysqlReserved[w] && (prevDot || i == 0 || q[i-1] != '`') {
				b.WriteString("`" + w + "`")
			} else {
				b.WriteString(w)
			}
			i = j
		default:
			b.WriteByte(c)
			i++
		}
	}
	return b.String()
}

func isIdentStart(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isIdent(c byte) bool { return isIdentStart(c) || (c >= '0' && c <= '9') }

// ---------- schema for MySQL and PostgreSQL ----------

// migrateRemote creates the schema on a shared database. dbollo_meta keeps
// the schema version and the row every write transaction locks.
func migrateRemote(db *DB) error {
	stmts := mysqlSchema
	if db.Dialect == Postgres {
		stmts = pgSchema
	}
	for _, s := range splitSQL(stmts) {
		if _, err := db.DB.Exec(s); err != nil {
			return fmt.Errorf("%w\n%s", err, s)
		}
	}
	for _, kv := range [][2]string{{"writer", ""}, {"schema_version", "0"}} {
		if _, err := db.Exec(`INSERT INTO dbollo_meta(k, v) VALUES(?, ?) ON CONFLICT(k) DO UPDATE SET k = excluded.k`, kv[0], kv[1]); err != nil {
			return err
		}
	}
	if _, err := db.Exec(`INSERT INTO dbollo_leases(name, holder, expires_at) VALUES('leader', '', 0) ON CONFLICT(name) DO UPDATE SET name = excluded.name`); err != nil {
		return err
	}
	var v int
	if err := db.QueryRow(`SELECT v FROM dbollo_meta WHERE k = 'schema_version'`).Scan(&v); err != nil {
		return err
	}
	// Later schema changes append to remoteMigrations; each runs once.
	for i := v; i < len(remoteMigrations); i++ {
		if err := remoteMigrations[i](db); err != nil {
			return fmt.Errorf("step %d: %w", i+1, err)
		}
		if _, err := db.Exec(`UPDATE dbollo_meta SET v = ? WHERE k = 'schema_version'`, fmt.Sprint(i+1)); err != nil {
			return err
		}
	}
	return nil
}

// remoteMigrations upgrade MySQL / PostgreSQL databases created by older
// versions. Step 1 is the baseline schema above.
var remoteMigrations = []func(db *DB) error{
	func(db *DB) error { return nil }, // 1: baseline (v1.1)
	// 2: single sign-on (v1.2): where a user and an app role came from
	func(db *DB) error {
		if err := remoteAddColumn(db, "users", "source", "VARCHAR(64) NOT NULL DEFAULT ''"); err != nil {
			return err
		}
		return remoteAddColumn(db, "app_members", "source", "VARCHAR(16) NOT NULL DEFAULT ''")
	},
	// 3: instances remember whether they called without a client token
	func(db *DB) error { return remoteAddColumn(db, "dbollo_instances", "anon", "INT NOT NULL DEFAULT 0") },
	// 4: account management (v1.2)
	func(db *DB) error {
		cols := [][2]string{
			{"disabled", "INT NOT NULL DEFAULT 0"},
			{"deleted_at", "VARCHAR(40) NOT NULL DEFAULT ''"},
			{"failed_logins", "INT NOT NULL DEFAULT 0"},
			{"locked_until", "BIGINT NOT NULL DEFAULT 0"},
			{"must_change_password", "INT NOT NULL DEFAULT 0"},
			{"last_login_at", "VARCHAR(40) NOT NULL DEFAULT ''"},
		}
		if db.Dialect == Postgres {
			cols[0][1], cols[1][1], cols[2][1], cols[4][1], cols[5][1] = "INTEGER NOT NULL DEFAULT 0", "TEXT NOT NULL DEFAULT ''", "INTEGER NOT NULL DEFAULT 0", "INTEGER NOT NULL DEFAULT 0", "TEXT NOT NULL DEFAULT ''"
		}
		for _, c := range cols {
			if err := remoteAddColumn(db, "users", c[0], c[1]); err != nil {
				return err
			}
		}
		return nil
	},
	// 5: release tags and secret expiry (v2.0); the tables are in the schema above
	func(db *DB) error { return nil },
}

// remoteAddColumn adds a column unless the table already has it (a database
// created by this version already does).
func remoteAddColumn(db *DB, table, col, def string) error {
	cur := `DATABASE()`
	if db.Dialect == Postgres {
		cur = `current_schema()`
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = `+cur+
		` AND table_name = ? AND column_name = ?`, table, col).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	_, err := db.DB.Exec(fmt.Sprintf(`ALTER TABLE %s ADD COLUMN %s %s`, table, col, def))
	return err
}

func splitSQL(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ";") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// Column sizes on MySQL follow the name rules in core.go (ids up to 64,
// namespaces up to 128, item keys up to 400 characters); every index stays
// under InnoDB's 3072 byte limit with utf8mb4.
const mysqlSchema = `
CREATE TABLE IF NOT EXISTS dbollo_meta(
  k VARCHAR(64) NOT NULL PRIMARY KEY, v TEXT NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;
CREATE TABLE IF NOT EXISTS dbollo_leases(
  name VARCHAR(64) NOT NULL PRIMARY KEY, holder VARCHAR(128) NOT NULL, expires_at BIGINT NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;
CREATE TABLE IF NOT EXISTS dbollo_nodes(
  node VARCHAR(128) NOT NULL PRIMARY KEY, addr VARCHAR(255) NOT NULL DEFAULT '', version VARCHAR(64) NOT NULL DEFAULT '',
  started_at BIGINT NOT NULL, heartbeat_at BIGINT NOT NULL, subscribers INT NOT NULL DEFAULT 0
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;
CREATE TABLE IF NOT EXISTS dbollo_events(
  id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY, node VARCHAR(128) NOT NULL, kind VARCHAR(32) NOT NULL,
  app_id VARCHAR(64) NOT NULL, env VARCHAR(64) NOT NULL DEFAULT '', cluster VARCHAR(64) NOT NULL DEFAULT '',
  ns VARCHAR(128) NOT NULL DEFAULT '', created_at BIGINT NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;
CREATE TABLE IF NOT EXISTS dbollo_instances(
  node VARCHAR(128) NOT NULL, app_id VARCHAR(64) NOT NULL, env VARCHAR(64) NOT NULL, cluster VARCHAR(64) NOT NULL,
  ns VARCHAR(128) NOT NULL, inst_id VARCHAR(128) NOT NULL, ip VARCHAR(64) NOT NULL DEFAULT '', labels TEXT NOT NULL,
  release_id BIGINT NOT NULL DEFAULT 0, version BIGINT NOT NULL DEFAULT 0, gray INT NOT NULL DEFAULT 0,
  watching INT NOT NULL DEFAULT 0, seen_at BIGINT NOT NULL,
  PRIMARY KEY(app_id, env, cluster, ns, inst_id, node), INDEX idx_inst_node(node)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;
CREATE TABLE IF NOT EXISTS users(
  username VARCHAR(64) NOT NULL PRIMARY KEY, display VARCHAR(255) NOT NULL DEFAULT '', password_hash VARCHAR(255) NOT NULL,
  is_admin INT NOT NULL DEFAULT 0, created_at VARCHAR(40) NOT NULL, source VARCHAR(64) NOT NULL DEFAULT '',
  disabled INT NOT NULL DEFAULT 0, deleted_at VARCHAR(40) NOT NULL DEFAULT '', failed_logins INT NOT NULL DEFAULT 0,
  locked_until BIGINT NOT NULL DEFAULT 0, must_change_password INT NOT NULL DEFAULT 0, last_login_at VARCHAR(40) NOT NULL DEFAULT ''
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;
CREATE TABLE IF NOT EXISTS envs(
  name VARCHAR(64) NOT NULL PRIMARY KEY, description TEXT NOT NULL DEFAULT (''), sort INT NOT NULL DEFAULT 0, protected INT NOT NULL DEFAULT 0
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;
CREATE TABLE IF NOT EXISTS apps(
  id VARCHAR(64) NOT NULL PRIMARY KEY, name VARCHAR(255) NOT NULL, description TEXT NOT NULL DEFAULT (''), owner VARCHAR(64) NOT NULL,
  client_auth INT NOT NULL DEFAULT 0, created_at VARCHAR(40) NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;
CREATE TABLE IF NOT EXISTS app_members(
  app_id VARCHAR(64) NOT NULL, username VARCHAR(64) NOT NULL, role VARCHAR(16) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT '', PRIMARY KEY(app_id, username), FOREIGN KEY(app_id) REFERENCES apps(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;
CREATE TABLE IF NOT EXISTS app_env_members(
  app_id VARCHAR(64) NOT NULL, env VARCHAR(64) NOT NULL, username VARCHAR(64) NOT NULL, role VARCHAR(16) NOT NULL,
  PRIMARY KEY(app_id, env, username), FOREIGN KEY(app_id) REFERENCES apps(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;
CREATE TABLE IF NOT EXISTS clusters(
  app_id VARCHAR(64) NOT NULL, env VARCHAR(64) NOT NULL, name VARCHAR(64) NOT NULL, created_at VARCHAR(40) NOT NULL,
  PRIMARY KEY(app_id, env, name), FOREIGN KEY(app_id) REFERENCES apps(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;
CREATE TABLE IF NOT EXISTS namespaces(
  app_id VARCHAR(64) NOT NULL, name VARCHAR(128) NOT NULL, format VARCHAR(16) NOT NULL,
  description TEXT NOT NULL DEFAULT (''), ` + "`schema`" + ` LONGTEXT NOT NULL DEFAULT (''), require_approval INT NOT NULL DEFAULT 0,
  created_at VARCHAR(40) NOT NULL, public INT NOT NULL DEFAULT 0, link_app VARCHAR(64) NOT NULL DEFAULT '',
  PRIMARY KEY(app_id, name), INDEX idx_ns_link(link_app), FOREIGN KEY(app_id) REFERENCES apps(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;
CREATE TABLE IF NOT EXISTS items(
  app_id VARCHAR(64) NOT NULL, env VARCHAR(64) NOT NULL, cluster VARCHAR(64) NOT NULL, ns VARCHAR(128) NOT NULL, ` + "`key`" + ` VARCHAR(400) NOT NULL,
  value LONGTEXT NOT NULL, comment TEXT NOT NULL DEFAULT (''), secret INT NOT NULL DEFAULT 0,
  updated_by VARCHAR(64) NOT NULL, updated_at VARCHAR(40) NOT NULL,
  PRIMARY KEY(app_id, env, cluster, ns, ` + "`key`" + `), FOREIGN KEY(app_id) REFERENCES apps(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;
CREATE TABLE IF NOT EXISTS releases(
  id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY, app_id VARCHAR(64) NOT NULL, env VARCHAR(64) NOT NULL, cluster VARCHAR(64) NOT NULL, ns VARCHAR(128) NOT NULL,
  version BIGINT NOT NULL, title TEXT NOT NULL, comment TEXT NOT NULL DEFAULT (''), kind VARCHAR(32) NOT NULL,
  content LONGTEXT NOT NULL, secrets LONGTEXT NOT NULL DEFAULT ('[]'), checksum VARCHAR(128) NOT NULL, source_id BIGINT,
  created_by VARCHAR(64) NOT NULL, created_at VARCHAR(40) NOT NULL,
  INDEX idx_releases_scope(app_id, env, cluster, ns, version), FOREIGN KEY(app_id) REFERENCES apps(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;
CREATE TABLE IF NOT EXISTS heads(
  app_id VARCHAR(64) NOT NULL, env VARCHAR(64) NOT NULL, cluster VARCHAR(64) NOT NULL, ns VARCHAR(128) NOT NULL, release_id BIGINT NOT NULL,
  PRIMARY KEY(app_id, env, cluster, ns), FOREIGN KEY(app_id) REFERENCES apps(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;
CREATE TABLE IF NOT EXISTS secret_expiry(
  app_id VARCHAR(64) NOT NULL, env VARCHAR(64) NOT NULL, cluster VARCHAR(64) NOT NULL, ns VARCHAR(128) NOT NULL, ` + "`key`" + ` VARCHAR(400) NOT NULL,
  expires_at VARCHAR(40) NOT NULL DEFAULT '', remind_days INT NOT NULL DEFAULT 0, notified INT NOT NULL DEFAULT 0,
  rotated_at VARCHAR(40) NOT NULL DEFAULT '', rotated_by VARCHAR(64) NOT NULL DEFAULT '', updated_by VARCHAR(64) NOT NULL, updated_at VARCHAR(40) NOT NULL,
  PRIMARY KEY(app_id, env, cluster, ns, ` + "`key`" + `), FOREIGN KEY(app_id) REFERENCES apps(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;
CREATE TABLE IF NOT EXISTS release_tags(
  app_id VARCHAR(64) NOT NULL, env VARCHAR(64) NOT NULL, cluster VARCHAR(64) NOT NULL, ns VARCHAR(128) NOT NULL, tag VARCHAR(32) NOT NULL,
  release_id BIGINT NOT NULL, comment TEXT NOT NULL DEFAULT (''), updated_by VARCHAR(64) NOT NULL, updated_at VARCHAR(40) NOT NULL,
  PRIMARY KEY(app_id, env, cluster, ns, tag), FOREIGN KEY(app_id) REFERENCES apps(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;
CREATE TABLE IF NOT EXISTS grays(
  id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY, app_id VARCHAR(64) NOT NULL, env VARCHAR(64) NOT NULL, cluster VARCHAR(64) NOT NULL, ns VARCHAR(128) NOT NULL,
  status VARCHAR(16) NOT NULL, rules LONGTEXT NOT NULL, release_id BIGINT, created_by VARCHAR(64) NOT NULL,
  created_at VARCHAR(40) NOT NULL, updated_at VARCHAR(40) NOT NULL,
  INDEX idx_grays_scope(app_id, env, cluster, ns, status), FOREIGN KEY(app_id) REFERENCES apps(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;
CREATE TABLE IF NOT EXISTS change_requests(
  id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY, app_id VARCHAR(64) NOT NULL, env VARCHAR(64) NOT NULL, cluster VARCHAR(64) NOT NULL, ns VARCHAR(128) NOT NULL,
  title TEXT NOT NULL, description TEXT NOT NULL DEFAULT (''), status VARCHAR(16) NOT NULL, author VARCHAR(64) NOT NULL,
  reviewer VARCHAR(64) NOT NULL DEFAULT '', review_comment TEXT NOT NULL DEFAULT (''), base_release_id BIGINT,
  snapshot LONGTEXT NOT NULL, secrets LONGTEXT NOT NULL DEFAULT ('[]'), draft_hash VARCHAR(128) NOT NULL, gray_rules LONGTEXT,
  release_id BIGINT, created_at VARCHAR(40) NOT NULL, updated_at VARCHAR(40) NOT NULL,
  scheduled_at VARCHAR(40) NOT NULL DEFAULT '', gray_strategy VARCHAR(16) NOT NULL DEFAULT '',
  INDEX idx_cr_scope(app_id, env, cluster, ns, status), FOREIGN KEY(app_id) REFERENCES apps(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;
CREATE TABLE IF NOT EXISTS release_windows(
  app_id VARCHAR(64) NOT NULL, env VARCHAR(64) NOT NULL, tz VARCHAR(64) NOT NULL,
  windows LONGTEXT NOT NULL, updated_by VARCHAR(64) NOT NULL, updated_at VARCHAR(40) NOT NULL,
  PRIMARY KEY(app_id, env), FOREIGN KEY(app_id) REFERENCES apps(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;
CREATE TABLE IF NOT EXISTS freezes(
  id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY, app_id VARCHAR(64) NOT NULL DEFAULT '', env VARCHAR(64) NOT NULL DEFAULT '',
  start_at VARCHAR(40) NOT NULL, end_at VARCHAR(40) NOT NULL, reason TEXT NOT NULL DEFAULT (''),
  created_by VARCHAR(64) NOT NULL, created_at VARCHAR(40) NOT NULL, cancelled_by VARCHAR(64) NOT NULL DEFAULT ''
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;
CREATE TABLE IF NOT EXISTS schedules(
  id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY, app_id VARCHAR(64) NOT NULL, env VARCHAR(64) NOT NULL, cluster VARCHAR(64) NOT NULL, ns VARCHAR(128) NOT NULL,
  status VARCHAR(16) NOT NULL, run_at VARCHAR(40) NOT NULL, title TEXT NOT NULL DEFAULT (''), comment TEXT NOT NULL DEFAULT (''),
  snapshot LONGTEXT NOT NULL, secrets LONGTEXT NOT NULL DEFAULT ('[]'), gray_rules LONGTEXT, gray_strategy VARCHAR(16) NOT NULL DEFAULT '',
  base_release_id BIGINT, request_id BIGINT, release_id BIGINT, message TEXT NOT NULL DEFAULT (''),
  created_by VARCHAR(64) NOT NULL, created_at VARCHAR(40) NOT NULL, updated_at VARCHAR(40) NOT NULL,
  INDEX idx_schedules_due(status, run_at), FOREIGN KEY(app_id) REFERENCES apps(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;
CREATE TABLE IF NOT EXISTS tokens(
  id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY, app_id VARCHAR(64) NOT NULL,
  name VARCHAR(255) NOT NULL, prefix VARCHAR(32) NOT NULL, hash VARCHAR(128) NOT NULL UNIQUE, scope VARCHAR(32) NOT NULL, env VARCHAR(64) NOT NULL DEFAULT '',
  created_by VARCHAR(64) NOT NULL, created_at VARCHAR(40) NOT NULL, last_used_at VARCHAR(40) NOT NULL DEFAULT '',
  FOREIGN KEY(app_id) REFERENCES apps(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;
CREATE TABLE IF NOT EXISTS webhooks(
  id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY, app_id VARCHAR(64) NOT NULL,
  url TEXT NOT NULL, secret VARCHAR(255) NOT NULL, enabled INT NOT NULL DEFAULT 1, created_at VARCHAR(40) NOT NULL,
  last_status TEXT NOT NULL DEFAULT (''), FOREIGN KEY(app_id) REFERENCES apps(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;
CREATE TABLE IF NOT EXISTS webhook_deliveries(
  id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY, hook_id BIGINT NOT NULL, app_id VARCHAR(64) NOT NULL,
  event VARCHAR(64) NOT NULL, payload LONGTEXT NOT NULL, status VARCHAR(16) NOT NULL, attempts INT NOT NULL DEFAULT 0,
  next_at BIGINT NOT NULL, lease_by VARCHAR(160) NOT NULL DEFAULT '', lease_until BIGINT NOT NULL DEFAULT 0,
  last_status TEXT NOT NULL DEFAULT (''), created_at BIGINT NOT NULL, updated_at BIGINT NOT NULL,
  INDEX idx_deliveries_due(status, next_at), INDEX idx_deliveries_app(app_id, id),
  FOREIGN KEY(hook_id) REFERENCES webhooks(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;
CREATE TABLE IF NOT EXISTS audit(
  id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY, ts VARCHAR(40) NOT NULL, actor VARCHAR(64) NOT NULL, action VARCHAR(64) NOT NULL,
  app_id VARCHAR(64) NOT NULL DEFAULT '', env VARCHAR(64) NOT NULL DEFAULT '', cluster VARCHAR(64) NOT NULL DEFAULT '', ns VARCHAR(128) NOT NULL DEFAULT '',
  detail LONGTEXT NOT NULL DEFAULT ('{}'), INDEX idx_audit_app(app_id, id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;
CREATE TABLE IF NOT EXISTS metric_gates(
  app_id VARCHAR(64) NOT NULL, env VARCHAR(64) NOT NULL, ns VARCHAR(128) NOT NULL,
  enabled INT NOT NULL DEFAULT 0, config LONGTEXT NOT NULL, updated_by VARCHAR(64) NOT NULL, updated_at VARCHAR(40) NOT NULL,
  PRIMARY KEY(app_id, env, ns), FOREIGN KEY(app_id) REFERENCES apps(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;
CREATE TABLE IF NOT EXISTS rollouts(
  id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY, app_id VARCHAR(64) NOT NULL, env VARCHAR(64) NOT NULL,
  cluster VARCHAR(64) NOT NULL, ns VARCHAR(128) NOT NULL, gray_id BIGINT NOT NULL, release_id BIGINT NOT NULL,
  mode VARCHAR(16) NOT NULL, status VARCHAR(16) NOT NULL, steps TEXT NOT NULL DEFAULT ('[]'), step INT NOT NULL DEFAULT 0,
  step_started_at BIGINT NOT NULL DEFAULT 0, observe INT NOT NULL DEFAULT 0, min_passes INT NOT NULL DEFAULT 0,
  passes INT NOT NULL DEFAULT 0, fails INT NOT NULL DEFAULT 0, unknown_since BIGINT NOT NULL DEFAULT 0,
  last_eval_at BIGINT NOT NULL DEFAULT 0, last_result VARCHAR(16) NOT NULL DEFAULT '', message TEXT NOT NULL DEFAULT (''),
  rev BIGINT NOT NULL DEFAULT 0, created_by VARCHAR(64) NOT NULL, created_at VARCHAR(40) NOT NULL, updated_at VARCHAR(40) NOT NULL,
  INDEX idx_rollouts_gray(gray_id, status), INDEX idx_rollouts_scope(app_id, env, cluster, ns, id),
  FOREIGN KEY(app_id) REFERENCES apps(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;
CREATE TABLE IF NOT EXISTS gate_evals(
  id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY, rollout_id BIGINT NOT NULL,
  eval_at BIGINT NOT NULL, result VARCHAR(16) NOT NULL, action VARCHAR(32) NOT NULL DEFAULT '', detail LONGTEXT NOT NULL DEFAULT ('{}'),
  INDEX idx_gate_evals(rollout_id, id), FOREIGN KEY(rollout_id) REFERENCES rollouts(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;
CREATE TABLE IF NOT EXISTS gate_alerts(
  app_id VARCHAR(64) NOT NULL, env VARCHAR(64) NOT NULL, ns VARCHAR(128) NOT NULL,
  fingerprint VARCHAR(128) NOT NULL, name VARCHAR(255) NOT NULL, ends_at BIGINT NOT NULL, updated_at BIGINT NOT NULL,
  PRIMARY KEY(app_id, env, ns, fingerprint), FOREIGN KEY(app_id) REFERENCES apps(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;
`

const pgSchema = `
CREATE TABLE IF NOT EXISTS dbollo_meta(k TEXT PRIMARY KEY, v TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS dbollo_leases(name TEXT PRIMARY KEY, holder TEXT NOT NULL, expires_at BIGINT NOT NULL);
CREATE TABLE IF NOT EXISTS dbollo_nodes(
  node TEXT PRIMARY KEY, addr TEXT NOT NULL DEFAULT '', version TEXT NOT NULL DEFAULT '',
  started_at BIGINT NOT NULL, heartbeat_at BIGINT NOT NULL, subscribers INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS dbollo_events(
  id BIGINT GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY, node TEXT NOT NULL, kind TEXT NOT NULL,
  app_id TEXT NOT NULL, env TEXT NOT NULL DEFAULT '', cluster TEXT NOT NULL DEFAULT '', ns TEXT NOT NULL DEFAULT '',
  created_at BIGINT NOT NULL);
CREATE TABLE IF NOT EXISTS dbollo_instances(
  node TEXT NOT NULL, app_id TEXT NOT NULL, env TEXT NOT NULL, cluster TEXT NOT NULL, ns TEXT NOT NULL,
  inst_id TEXT NOT NULL, ip TEXT NOT NULL DEFAULT '', labels TEXT NOT NULL, release_id BIGINT NOT NULL DEFAULT 0,
  version BIGINT NOT NULL DEFAULT 0, gray INTEGER NOT NULL DEFAULT 0, watching INTEGER NOT NULL DEFAULT 0, seen_at BIGINT NOT NULL,
  PRIMARY KEY(app_id, env, cluster, ns, inst_id, node));
CREATE INDEX IF NOT EXISTS idx_inst_node ON dbollo_instances(node);
CREATE TABLE IF NOT EXISTS users(
  username TEXT PRIMARY KEY, display TEXT NOT NULL DEFAULT '', password_hash TEXT NOT NULL,
  is_admin INTEGER NOT NULL DEFAULT 0, created_at TEXT NOT NULL, source TEXT NOT NULL DEFAULT '',
  disabled INTEGER NOT NULL DEFAULT 0, deleted_at TEXT NOT NULL DEFAULT '', failed_logins INTEGER NOT NULL DEFAULT 0,
  locked_until BIGINT NOT NULL DEFAULT 0, must_change_password INTEGER NOT NULL DEFAULT 0, last_login_at TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS envs(
  name TEXT PRIMARY KEY, description TEXT NOT NULL DEFAULT '', sort INTEGER NOT NULL DEFAULT 0, protected INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS apps(
  id TEXT PRIMARY KEY, name TEXT NOT NULL, description TEXT NOT NULL DEFAULT '', owner TEXT NOT NULL,
  client_auth INTEGER NOT NULL DEFAULT 0, created_at TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS app_members(
  app_id TEXT NOT NULL REFERENCES apps(id) ON DELETE CASCADE, username TEXT NOT NULL, role TEXT NOT NULL,
  source TEXT NOT NULL DEFAULT '', PRIMARY KEY(app_id, username));
CREATE TABLE IF NOT EXISTS app_env_members(
  app_id TEXT NOT NULL REFERENCES apps(id) ON DELETE CASCADE, env TEXT NOT NULL, username TEXT NOT NULL, role TEXT NOT NULL,
  PRIMARY KEY(app_id, env, username));
CREATE TABLE IF NOT EXISTS clusters(
  app_id TEXT NOT NULL REFERENCES apps(id) ON DELETE CASCADE, env TEXT NOT NULL, name TEXT NOT NULL, created_at TEXT NOT NULL,
  PRIMARY KEY(app_id, env, name));
CREATE TABLE IF NOT EXISTS namespaces(
  app_id TEXT NOT NULL REFERENCES apps(id) ON DELETE CASCADE, name TEXT NOT NULL, format TEXT NOT NULL,
  description TEXT NOT NULL DEFAULT '', schema TEXT NOT NULL DEFAULT '', require_approval INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL, public INTEGER NOT NULL DEFAULT 0, link_app TEXT NOT NULL DEFAULT '',
  PRIMARY KEY(app_id, name));
CREATE INDEX IF NOT EXISTS idx_ns_link ON namespaces(link_app);
CREATE TABLE IF NOT EXISTS items(
  app_id TEXT NOT NULL REFERENCES apps(id) ON DELETE CASCADE, env TEXT NOT NULL, cluster TEXT NOT NULL, ns TEXT NOT NULL, key TEXT NOT NULL,
  value TEXT NOT NULL, comment TEXT NOT NULL DEFAULT '', secret INTEGER NOT NULL DEFAULT 0,
  updated_by TEXT NOT NULL, updated_at TEXT NOT NULL,
  PRIMARY KEY(app_id, env, cluster, ns, key));
CREATE TABLE IF NOT EXISTS releases(
  id BIGINT GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY, app_id TEXT NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
  env TEXT NOT NULL, cluster TEXT NOT NULL, ns TEXT NOT NULL,
  version BIGINT NOT NULL, title TEXT NOT NULL, comment TEXT NOT NULL DEFAULT '', kind TEXT NOT NULL,
  content TEXT NOT NULL, secrets TEXT NOT NULL DEFAULT '[]', checksum TEXT NOT NULL, source_id BIGINT,
  created_by TEXT NOT NULL, created_at TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS idx_releases_scope ON releases(app_id, env, cluster, ns, version);
CREATE TABLE IF NOT EXISTS heads(
  app_id TEXT NOT NULL REFERENCES apps(id) ON DELETE CASCADE, env TEXT NOT NULL, cluster TEXT NOT NULL, ns TEXT NOT NULL,
  release_id BIGINT NOT NULL, PRIMARY KEY(app_id, env, cluster, ns));
CREATE TABLE IF NOT EXISTS secret_expiry(
  app_id TEXT NOT NULL REFERENCES apps(id) ON DELETE CASCADE, env TEXT NOT NULL, cluster TEXT NOT NULL, ns TEXT NOT NULL, key TEXT NOT NULL,
  expires_at TEXT NOT NULL DEFAULT '', remind_days INTEGER NOT NULL DEFAULT 0, notified INTEGER NOT NULL DEFAULT 0,
  rotated_at TEXT NOT NULL DEFAULT '', rotated_by TEXT NOT NULL DEFAULT '', updated_by TEXT NOT NULL, updated_at TEXT NOT NULL,
  PRIMARY KEY(app_id, env, cluster, ns, key));
CREATE TABLE IF NOT EXISTS release_tags(
  app_id TEXT NOT NULL REFERENCES apps(id) ON DELETE CASCADE, env TEXT NOT NULL, cluster TEXT NOT NULL, ns TEXT NOT NULL, tag TEXT NOT NULL,
  release_id BIGINT NOT NULL, comment TEXT NOT NULL DEFAULT '', updated_by TEXT NOT NULL, updated_at TEXT NOT NULL,
  PRIMARY KEY(app_id, env, cluster, ns, tag));
CREATE TABLE IF NOT EXISTS grays(
  id BIGINT GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY, app_id TEXT NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
  env TEXT NOT NULL, cluster TEXT NOT NULL, ns TEXT NOT NULL,
  status TEXT NOT NULL, rules TEXT NOT NULL, release_id BIGINT, created_by TEXT NOT NULL,
  created_at TEXT NOT NULL, updated_at TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS idx_grays_scope ON grays(app_id, env, cluster, ns, status);
CREATE TABLE IF NOT EXISTS change_requests(
  id BIGINT GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY, app_id TEXT NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
  env TEXT NOT NULL, cluster TEXT NOT NULL, ns TEXT NOT NULL,
  title TEXT NOT NULL, description TEXT NOT NULL DEFAULT '', status TEXT NOT NULL, author TEXT NOT NULL,
  reviewer TEXT NOT NULL DEFAULT '', review_comment TEXT NOT NULL DEFAULT '', base_release_id BIGINT,
  snapshot TEXT NOT NULL, secrets TEXT NOT NULL DEFAULT '[]', draft_hash TEXT NOT NULL, gray_rules TEXT,
  release_id BIGINT, created_at TEXT NOT NULL, updated_at TEXT NOT NULL,
  scheduled_at TEXT NOT NULL DEFAULT '', gray_strategy TEXT NOT NULL DEFAULT '');
CREATE INDEX IF NOT EXISTS idx_cr_scope ON change_requests(app_id, env, cluster, ns, status);
CREATE TABLE IF NOT EXISTS release_windows(
  app_id TEXT NOT NULL REFERENCES apps(id) ON DELETE CASCADE, env TEXT NOT NULL, tz TEXT NOT NULL,
  windows TEXT NOT NULL, updated_by TEXT NOT NULL, updated_at TEXT NOT NULL,
  PRIMARY KEY(app_id, env));
CREATE TABLE IF NOT EXISTS freezes(
  id BIGINT GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY, app_id TEXT NOT NULL DEFAULT '', env TEXT NOT NULL DEFAULT '',
  start_at TEXT NOT NULL, end_at TEXT NOT NULL, reason TEXT NOT NULL DEFAULT '',
  created_by TEXT NOT NULL, created_at TEXT NOT NULL, cancelled_by TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS schedules(
  id BIGINT GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY, app_id TEXT NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
  env TEXT NOT NULL, cluster TEXT NOT NULL, ns TEXT NOT NULL,
  status TEXT NOT NULL, run_at TEXT NOT NULL, title TEXT NOT NULL DEFAULT '', comment TEXT NOT NULL DEFAULT '',
  snapshot TEXT NOT NULL, secrets TEXT NOT NULL DEFAULT '[]', gray_rules TEXT, gray_strategy TEXT NOT NULL DEFAULT '',
  base_release_id BIGINT, request_id BIGINT, release_id BIGINT, message TEXT NOT NULL DEFAULT '',
  created_by TEXT NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS idx_schedules_due ON schedules(status, run_at);
CREATE TABLE IF NOT EXISTS tokens(
  id BIGINT GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY, app_id TEXT NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
  name TEXT NOT NULL, prefix TEXT NOT NULL, hash TEXT NOT NULL UNIQUE, scope TEXT NOT NULL, env TEXT NOT NULL DEFAULT '',
  created_by TEXT NOT NULL, created_at TEXT NOT NULL, last_used_at TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS webhooks(
  id BIGINT GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY, app_id TEXT NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
  url TEXT NOT NULL, secret TEXT NOT NULL, enabled INTEGER NOT NULL DEFAULT 1, created_at TEXT NOT NULL,
  last_status TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS webhook_deliveries(
  id BIGINT GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY, hook_id BIGINT NOT NULL REFERENCES webhooks(id) ON DELETE CASCADE,
  app_id TEXT NOT NULL, event TEXT NOT NULL, payload TEXT NOT NULL, status TEXT NOT NULL, attempts INTEGER NOT NULL DEFAULT 0,
  next_at BIGINT NOT NULL, lease_by TEXT NOT NULL DEFAULT '', lease_until BIGINT NOT NULL DEFAULT 0,
  last_status TEXT NOT NULL DEFAULT '', created_at BIGINT NOT NULL, updated_at BIGINT NOT NULL);
CREATE INDEX IF NOT EXISTS idx_deliveries_due ON webhook_deliveries(status, next_at);
CREATE INDEX IF NOT EXISTS idx_deliveries_app ON webhook_deliveries(app_id, id);
CREATE TABLE IF NOT EXISTS audit(
  id BIGINT GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY, ts TEXT NOT NULL, actor TEXT NOT NULL, action TEXT NOT NULL,
  app_id TEXT NOT NULL DEFAULT '', env TEXT NOT NULL DEFAULT '', cluster TEXT NOT NULL DEFAULT '', ns TEXT NOT NULL DEFAULT '',
  detail TEXT NOT NULL DEFAULT '{}');
CREATE INDEX IF NOT EXISTS idx_audit_app ON audit(app_id, id);
CREATE TABLE IF NOT EXISTS metric_gates(
  app_id TEXT NOT NULL REFERENCES apps(id) ON DELETE CASCADE, env TEXT NOT NULL, ns TEXT NOT NULL,
  enabled INTEGER NOT NULL DEFAULT 0, config TEXT NOT NULL, updated_by TEXT NOT NULL, updated_at TEXT NOT NULL,
  PRIMARY KEY(app_id, env, ns));
CREATE TABLE IF NOT EXISTS rollouts(
  id BIGINT GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY, app_id TEXT NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
  env TEXT NOT NULL, cluster TEXT NOT NULL, ns TEXT NOT NULL, gray_id BIGINT NOT NULL, release_id BIGINT NOT NULL,
  mode TEXT NOT NULL, status TEXT NOT NULL, steps TEXT NOT NULL DEFAULT '[]', step INTEGER NOT NULL DEFAULT 0,
  step_started_at BIGINT NOT NULL DEFAULT 0, observe INTEGER NOT NULL DEFAULT 0, min_passes INTEGER NOT NULL DEFAULT 0,
  passes INTEGER NOT NULL DEFAULT 0, fails INTEGER NOT NULL DEFAULT 0, unknown_since BIGINT NOT NULL DEFAULT 0,
  last_eval_at BIGINT NOT NULL DEFAULT 0, last_result TEXT NOT NULL DEFAULT '', message TEXT NOT NULL DEFAULT '',
  rev BIGINT NOT NULL DEFAULT 0, created_by TEXT NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS idx_rollouts_gray ON rollouts(gray_id, status);
CREATE INDEX IF NOT EXISTS idx_rollouts_scope ON rollouts(app_id, env, cluster, ns, id);
CREATE TABLE IF NOT EXISTS gate_evals(
  id BIGINT GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY, rollout_id BIGINT NOT NULL REFERENCES rollouts(id) ON DELETE CASCADE,
  eval_at BIGINT NOT NULL, result TEXT NOT NULL, action TEXT NOT NULL DEFAULT '', detail TEXT NOT NULL DEFAULT '{}');
CREATE INDEX IF NOT EXISTS idx_gate_evals ON gate_evals(rollout_id, id);
CREATE TABLE IF NOT EXISTS gate_alerts(
  app_id TEXT NOT NULL REFERENCES apps(id) ON DELETE CASCADE, env TEXT NOT NULL, ns TEXT NOT NULL,
  fingerprint TEXT NOT NULL, name TEXT NOT NULL, ends_at BIGINT NOT NULL, updated_at BIGINT NOT NULL,
  PRIMARY KEY(app_id, env, ns, fingerprint));
`

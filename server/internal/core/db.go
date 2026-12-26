package core

import (
	"database/sql"
	"fmt"

	_ "modernc.org/sqlite"
)

// OpenDB opens a SQLite database file in WAL mode and applies the schema.
func OpenDB(path string) (*DB, error) {
	dsn := fmt.Sprintf("file:%s?_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(ON)&_pragma=synchronous(NORMAL)&_txlock=immediate", path)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(8)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	if err := migrate(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	return &DB{DB: db, Dialect: SQLite}, nil
}

// migrations upgrade databases created by older versions. The schema above
// always describes the newest tables, so a fresh database runs each step as
// a no-op; PRAGMA user_version records how far an existing one has come.
var migrations = []func(tx *sql.Tx) error{
	// 1: public namespaces and release controls (v1.1)
	func(tx *sql.Tx) error {
		if err := addColumn(tx, "namespaces", "public", "INTEGER NOT NULL DEFAULT 0"); err != nil {
			return err
		}
		if err := addColumn(tx, "namespaces", "link_app", "TEXT NOT NULL DEFAULT ''"); err != nil {
			return err
		}
		if err := addColumn(tx, "change_requests", "scheduled_at", "TEXT NOT NULL DEFAULT ''"); err != nil {
			return err
		}
		return addColumn(tx, "change_requests", "gray_strategy", "TEXT NOT NULL DEFAULT ''")
	},
	// 2: single sign-on (v1.3): where a user and an app role came from
	func(tx *sql.Tx) error {
		if err := addColumn(tx, "users", "source", "TEXT NOT NULL DEFAULT ''"); err != nil {
			return err
		}
		return addColumn(tx, "app_members", "source", "TEXT NOT NULL DEFAULT ''")
	},
	// 3: account management (v1.3)
	func(tx *sql.Tx) error {
		for _, c := range userColumns {
			if err := addColumn(tx, "users", c[0], c[1]); err != nil {
				return err
			}
		}
		return nil
	},
	// 4: release tags and secret expiry (v2.0); the tables are in the schema above
	func(tx *sql.Tx) error { return nil },
}

// userColumns were added to users in v1.3 (SQLite types; see dbx.go for
// MySQL and PostgreSQL).
var userColumns = [][2]string{
	{"disabled", "INTEGER NOT NULL DEFAULT 0"},
	{"deleted_at", "TEXT NOT NULL DEFAULT ''"},
	{"failed_logins", "INTEGER NOT NULL DEFAULT 0"},
	{"locked_until", "INTEGER NOT NULL DEFAULT 0"},
	{"must_change_password", "INTEGER NOT NULL DEFAULT 0"},
	{"last_login_at", "TEXT NOT NULL DEFAULT ''"},
}

func migrate(db *sql.DB) error {
	var v int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		return err
	}
	for i := v; i < len(migrations); i++ {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		if err := migrations[i](tx); err != nil {
			tx.Rollback()
			return fmt.Errorf("step %d: %w", i+1, err)
		}
		if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, i+1)); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// addColumn adds a column unless the table already has it.
func addColumn(tx *sql.Tx, table, col, def string) error {
	rows, err := tx.Query(`SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return err
		}
		if n == col {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	_, err = tx.Exec(fmt.Sprintf(`ALTER TABLE %s ADD COLUMN %s %s`, table, col, def))
	return err
}

const schema = `
CREATE TABLE IF NOT EXISTS users(
  username TEXT PRIMARY KEY, display TEXT NOT NULL DEFAULT '', password_hash TEXT NOT NULL,
  is_admin INTEGER NOT NULL DEFAULT 0, created_at TEXT NOT NULL, source TEXT NOT NULL DEFAULT '',
  disabled INTEGER NOT NULL DEFAULT 0, deleted_at TEXT NOT NULL DEFAULT '', failed_logins INTEGER NOT NULL DEFAULT 0,
  locked_until INTEGER NOT NULL DEFAULT 0, must_change_password INTEGER NOT NULL DEFAULT 0, last_login_at TEXT NOT NULL DEFAULT '');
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
CREATE TABLE IF NOT EXISTS items(
  app_id TEXT NOT NULL, env TEXT NOT NULL, cluster TEXT NOT NULL, ns TEXT NOT NULL, key TEXT NOT NULL,
  value TEXT NOT NULL, comment TEXT NOT NULL DEFAULT '', secret INTEGER NOT NULL DEFAULT 0,
  updated_by TEXT NOT NULL, updated_at TEXT NOT NULL,
  PRIMARY KEY(app_id, env, cluster, ns, key),
  FOREIGN KEY(app_id) REFERENCES apps(id) ON DELETE CASCADE);
CREATE TABLE IF NOT EXISTS releases(
  id INTEGER PRIMARY KEY AUTOINCREMENT, app_id TEXT NOT NULL, env TEXT NOT NULL, cluster TEXT NOT NULL, ns TEXT NOT NULL,
  version INTEGER NOT NULL, title TEXT NOT NULL, comment TEXT NOT NULL DEFAULT '', kind TEXT NOT NULL,
  content TEXT NOT NULL, secrets TEXT NOT NULL DEFAULT '[]', checksum TEXT NOT NULL, source_id INTEGER,
  created_by TEXT NOT NULL, created_at TEXT NOT NULL,
  FOREIGN KEY(app_id) REFERENCES apps(id) ON DELETE CASCADE);
CREATE INDEX IF NOT EXISTS idx_releases_scope ON releases(app_id, env, cluster, ns, version);
CREATE TABLE IF NOT EXISTS heads(
  app_id TEXT NOT NULL, env TEXT NOT NULL, cluster TEXT NOT NULL, ns TEXT NOT NULL, release_id INTEGER NOT NULL,
  PRIMARY KEY(app_id, env, cluster, ns),
  FOREIGN KEY(app_id) REFERENCES apps(id) ON DELETE CASCADE);
CREATE TABLE IF NOT EXISTS secret_expiry(
  app_id TEXT NOT NULL, env TEXT NOT NULL, cluster TEXT NOT NULL, ns TEXT NOT NULL, key TEXT NOT NULL,
  expires_at TEXT NOT NULL DEFAULT '', remind_days INTEGER NOT NULL DEFAULT 0, notified INTEGER NOT NULL DEFAULT 0,
  rotated_at TEXT NOT NULL DEFAULT '', rotated_by TEXT NOT NULL DEFAULT '', updated_by TEXT NOT NULL, updated_at TEXT NOT NULL,
  PRIMARY KEY(app_id, env, cluster, ns, key),
  FOREIGN KEY(app_id) REFERENCES apps(id) ON DELETE CASCADE);
CREATE TABLE IF NOT EXISTS release_tags(
  app_id TEXT NOT NULL, env TEXT NOT NULL, cluster TEXT NOT NULL, ns TEXT NOT NULL, tag TEXT NOT NULL,
  release_id INTEGER NOT NULL, comment TEXT NOT NULL DEFAULT '', updated_by TEXT NOT NULL, updated_at TEXT NOT NULL,
  PRIMARY KEY(app_id, env, cluster, ns, tag),
  FOREIGN KEY(app_id) REFERENCES apps(id) ON DELETE CASCADE);
CREATE TABLE IF NOT EXISTS grays(
  id INTEGER PRIMARY KEY AUTOINCREMENT, app_id TEXT NOT NULL, env TEXT NOT NULL, cluster TEXT NOT NULL, ns TEXT NOT NULL,
  status TEXT NOT NULL, rules TEXT NOT NULL, release_id INTEGER, created_by TEXT NOT NULL,
  created_at TEXT NOT NULL, updated_at TEXT NOT NULL,
  FOREIGN KEY(app_id) REFERENCES apps(id) ON DELETE CASCADE);
CREATE TABLE IF NOT EXISTS change_requests(
  id INTEGER PRIMARY KEY AUTOINCREMENT, app_id TEXT NOT NULL, env TEXT NOT NULL, cluster TEXT NOT NULL, ns TEXT NOT NULL,
  title TEXT NOT NULL, description TEXT NOT NULL DEFAULT '', status TEXT NOT NULL, author TEXT NOT NULL,
  reviewer TEXT NOT NULL DEFAULT '', review_comment TEXT NOT NULL DEFAULT '', base_release_id INTEGER,
  snapshot TEXT NOT NULL, secrets TEXT NOT NULL DEFAULT '[]', draft_hash TEXT NOT NULL, gray_rules TEXT,
  release_id INTEGER, created_at TEXT NOT NULL, updated_at TEXT NOT NULL,
  scheduled_at TEXT NOT NULL DEFAULT '', gray_strategy TEXT NOT NULL DEFAULT '',
  FOREIGN KEY(app_id) REFERENCES apps(id) ON DELETE CASCADE);
CREATE TABLE IF NOT EXISTS release_windows(
  app_id TEXT NOT NULL REFERENCES apps(id) ON DELETE CASCADE, env TEXT NOT NULL, tz TEXT NOT NULL,
  windows TEXT NOT NULL, updated_by TEXT NOT NULL, updated_at TEXT NOT NULL,
  PRIMARY KEY(app_id, env));
CREATE TABLE IF NOT EXISTS freezes(
  id INTEGER PRIMARY KEY AUTOINCREMENT, app_id TEXT NOT NULL DEFAULT '', env TEXT NOT NULL DEFAULT '',
  start_at TEXT NOT NULL, end_at TEXT NOT NULL, reason TEXT NOT NULL DEFAULT '',
  created_by TEXT NOT NULL, created_at TEXT NOT NULL, cancelled_by TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS schedules(
  id INTEGER PRIMARY KEY AUTOINCREMENT, app_id TEXT NOT NULL, env TEXT NOT NULL, cluster TEXT NOT NULL, ns TEXT NOT NULL,
  status TEXT NOT NULL, run_at TEXT NOT NULL, title TEXT NOT NULL DEFAULT '', comment TEXT NOT NULL DEFAULT '',
  snapshot TEXT NOT NULL, secrets TEXT NOT NULL DEFAULT '[]', gray_rules TEXT, gray_strategy TEXT NOT NULL DEFAULT '',
  base_release_id INTEGER, request_id INTEGER, release_id INTEGER, message TEXT NOT NULL DEFAULT '',
  created_by TEXT NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL,
  FOREIGN KEY(app_id) REFERENCES apps(id) ON DELETE CASCADE);
CREATE INDEX IF NOT EXISTS idx_schedules_due ON schedules(status, run_at);
CREATE TABLE IF NOT EXISTS tokens(
  id INTEGER PRIMARY KEY AUTOINCREMENT, app_id TEXT NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
  name TEXT NOT NULL, prefix TEXT NOT NULL, hash TEXT NOT NULL UNIQUE, scope TEXT NOT NULL, env TEXT NOT NULL DEFAULT '',
  created_by TEXT NOT NULL, created_at TEXT NOT NULL, last_used_at TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS webhooks(
  id INTEGER PRIMARY KEY AUTOINCREMENT, app_id TEXT NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
  url TEXT NOT NULL, secret TEXT NOT NULL, enabled INTEGER NOT NULL DEFAULT 1, created_at TEXT NOT NULL,
  last_status TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS webhook_deliveries(
  id INTEGER PRIMARY KEY AUTOINCREMENT, hook_id INTEGER NOT NULL REFERENCES webhooks(id) ON DELETE CASCADE,
  app_id TEXT NOT NULL, event TEXT NOT NULL, payload TEXT NOT NULL, status TEXT NOT NULL, attempts INTEGER NOT NULL DEFAULT 0,
  next_at INTEGER NOT NULL, lease_by TEXT NOT NULL DEFAULT '', lease_until INTEGER NOT NULL DEFAULT 0,
  last_status TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS idx_deliveries_due ON webhook_deliveries(status, next_at);
CREATE INDEX IF NOT EXISTS idx_deliveries_app ON webhook_deliveries(app_id, id);
CREATE TABLE IF NOT EXISTS audit(
  id INTEGER PRIMARY KEY AUTOINCREMENT, ts TEXT NOT NULL, actor TEXT NOT NULL, action TEXT NOT NULL,
  app_id TEXT NOT NULL DEFAULT '', env TEXT NOT NULL DEFAULT '', cluster TEXT NOT NULL DEFAULT '', ns TEXT NOT NULL DEFAULT '',
  detail TEXT NOT NULL DEFAULT '{}');
CREATE INDEX IF NOT EXISTS idx_audit_app ON audit(app_id, id);
CREATE TABLE IF NOT EXISTS metric_gates(
  app_id TEXT NOT NULL REFERENCES apps(id) ON DELETE CASCADE, env TEXT NOT NULL, ns TEXT NOT NULL,
  enabled INTEGER NOT NULL DEFAULT 0, config TEXT NOT NULL, updated_by TEXT NOT NULL, updated_at TEXT NOT NULL,
  PRIMARY KEY(app_id, env, ns));
CREATE TABLE IF NOT EXISTS rollouts(
  id INTEGER PRIMARY KEY AUTOINCREMENT, app_id TEXT NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
  env TEXT NOT NULL, cluster TEXT NOT NULL, ns TEXT NOT NULL, gray_id INTEGER NOT NULL, release_id INTEGER NOT NULL,
  mode TEXT NOT NULL, status TEXT NOT NULL, steps TEXT NOT NULL DEFAULT '[]', step INTEGER NOT NULL DEFAULT 0,
  step_started_at INTEGER NOT NULL DEFAULT 0, observe INTEGER NOT NULL DEFAULT 0, min_passes INTEGER NOT NULL DEFAULT 0,
  passes INTEGER NOT NULL DEFAULT 0, fails INTEGER NOT NULL DEFAULT 0, unknown_since INTEGER NOT NULL DEFAULT 0,
  last_eval_at INTEGER NOT NULL DEFAULT 0, last_result TEXT NOT NULL DEFAULT '', message TEXT NOT NULL DEFAULT '',
  rev INTEGER NOT NULL DEFAULT 0, created_by TEXT NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS idx_rollouts_gray ON rollouts(gray_id, status);
CREATE INDEX IF NOT EXISTS idx_rollouts_scope ON rollouts(app_id, env, cluster, ns, id);
CREATE TABLE IF NOT EXISTS gate_evals(
  id INTEGER PRIMARY KEY AUTOINCREMENT, rollout_id INTEGER NOT NULL REFERENCES rollouts(id) ON DELETE CASCADE,
  eval_at INTEGER NOT NULL, result TEXT NOT NULL, action TEXT NOT NULL DEFAULT '', detail TEXT NOT NULL DEFAULT '{}');
CREATE INDEX IF NOT EXISTS idx_gate_evals ON gate_evals(rollout_id, id);
CREATE TABLE IF NOT EXISTS gate_alerts(
  app_id TEXT NOT NULL REFERENCES apps(id) ON DELETE CASCADE, env TEXT NOT NULL, ns TEXT NOT NULL,
  fingerprint TEXT NOT NULL, name TEXT NOT NULL, ends_at INTEGER NOT NULL, updated_at INTEGER NOT NULL,
  PRIMARY KEY(app_id, env, ns, fingerprint));
`

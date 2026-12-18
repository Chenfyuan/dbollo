package core

import (
	"database/sql"
	"fmt"

	_ "modernc.org/sqlite"
)

// OpenDB opens the SQLite database in WAL mode and applies the schema.
func OpenDB(path string) (*sql.DB, error) {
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
	return db, nil
}

const schema = `
CREATE TABLE IF NOT EXISTS users(
  username TEXT PRIMARY KEY, display TEXT NOT NULL DEFAULT '', password_hash TEXT NOT NULL,
  is_admin INTEGER NOT NULL DEFAULT 0, created_at TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS envs(
  name TEXT PRIMARY KEY, description TEXT NOT NULL DEFAULT '', sort INTEGER NOT NULL DEFAULT 0, protected INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS apps(
  id TEXT PRIMARY KEY, name TEXT NOT NULL, description TEXT NOT NULL DEFAULT '', owner TEXT NOT NULL,
  client_auth INTEGER NOT NULL DEFAULT 0, created_at TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS app_members(
  app_id TEXT NOT NULL REFERENCES apps(id) ON DELETE CASCADE, username TEXT NOT NULL, role TEXT NOT NULL,
  PRIMARY KEY(app_id, username));
CREATE TABLE IF NOT EXISTS clusters(
  app_id TEXT NOT NULL REFERENCES apps(id) ON DELETE CASCADE, env TEXT NOT NULL, name TEXT NOT NULL, created_at TEXT NOT NULL,
  PRIMARY KEY(app_id, env, name));
CREATE TABLE IF NOT EXISTS namespaces(
  app_id TEXT NOT NULL REFERENCES apps(id) ON DELETE CASCADE, name TEXT NOT NULL, format TEXT NOT NULL,
  description TEXT NOT NULL DEFAULT '', schema TEXT NOT NULL DEFAULT '', require_approval INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL, PRIMARY KEY(app_id, name));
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
  FOREIGN KEY(app_id) REFERENCES apps(id) ON DELETE CASCADE);
CREATE TABLE IF NOT EXISTS tokens(
  id INTEGER PRIMARY KEY AUTOINCREMENT, app_id TEXT NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
  name TEXT NOT NULL, prefix TEXT NOT NULL, hash TEXT NOT NULL UNIQUE, scope TEXT NOT NULL, env TEXT NOT NULL DEFAULT '',
  created_by TEXT NOT NULL, created_at TEXT NOT NULL, last_used_at TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS webhooks(
  id INTEGER PRIMARY KEY AUTOINCREMENT, app_id TEXT NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
  url TEXT NOT NULL, secret TEXT NOT NULL, enabled INTEGER NOT NULL DEFAULT 1, created_at TEXT NOT NULL,
  last_status TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS audit(
  id INTEGER PRIMARY KEY AUTOINCREMENT, ts TEXT NOT NULL, actor TEXT NOT NULL, action TEXT NOT NULL,
  app_id TEXT NOT NULL DEFAULT '', env TEXT NOT NULL DEFAULT '', cluster TEXT NOT NULL DEFAULT '', ns TEXT NOT NULL DEFAULT '',
  detail TEXT NOT NULL DEFAULT '{}');
CREATE INDEX IF NOT EXISTS idx_audit_app ON audit(app_id, id);
`

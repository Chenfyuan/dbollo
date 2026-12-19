package apolloimport

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
)

// ConfigDBSource reads Apollo straight from the ConfigDB of each
// environment (Apollo keeps one ConfigDB per environment; the PortalDB is
// not needed). Only SELECT statements are run, so a read-only account is
// enough. Unlike the Open API it sees which app owns a public namespace.
type ConfigDBSource struct {
	// DBs maps an environment name to its ConfigDB DSN, either
	// mysql://user:pass@host:3306/ApolloConfigDB or a go-sql-driver DSN.
	DBs  map[string]string
	Apps []string // empty means all apps
	Logf func(format string, a ...any)
}

func (s *ConfigDBSource) logf(format string, a ...any) {
	if s.Logf != nil {
		s.Logf(format, a...)
	}
}

// MySQLDSN turns mysql://user:pass@host:port/db into a driver DSN; other
// strings are taken as driver DSNs already.
func MySQLDSN(dsn string) (string, error) {
	if !strings.HasPrefix(dsn, "mysql://") {
		cfg, err := mysql.ParseDSN(dsn)
		if err != nil {
			return "", err
		}
		cfg.ParseTime = false
		return cfg.FormatDSN(), nil
	}
	u, err := url.Parse(dsn)
	if err != nil {
		return "", err
	}
	cfg := mysql.NewConfig()
	cfg.Net, cfg.Addr = "tcp", u.Host
	if u.Port() == "" {
		cfg.Addr = u.Host + ":3306"
	}
	cfg.User = u.User.Username()
	cfg.Passwd, _ = u.User.Password()
	cfg.DBName = strings.TrimPrefix(u.Path, "/")
	if cfg.DBName == "" {
		return "", fmt.Errorf("DSN 里缺少数据库名（如 /ApolloConfigDB）")
	}
	cfg.Timeout = 10 * time.Second
	cfg.Params = map[string]string{}
	for k, v := range u.Query() {
		if k == "tls" {
			cfg.TLSConfig = v[0]
		} else {
			cfg.Params[k] = v[0]
		}
	}
	return cfg.FormatDSN(), nil
}

// Read builds a snapshot from all configured ConfigDBs.
func (s *ConfigDBSource) Read(ctx context.Context) (*Snapshot, error) {
	snap := &Snapshot{Version: SnapshotVersion, Source: "configdb", ExportedAt: time.Now().UTC().Format(time.RFC3339), Public: map[string]PublicNamespace{}}
	apps := map[string]*App{}
	envNames := make([]string, 0, len(s.DBs))
	for e := range s.DBs {
		envNames = append(envNames, e)
	}
	sort.Strings(envNames)
	for _, env := range envNames {
		if err := s.readEnv(ctx, strings.ToUpper(env), s.DBs[env], snap, apps); err != nil {
			return nil, fmt.Errorf("环境 %s 的 ConfigDB: %w", env, err)
		}
	}
	for _, id := range s.Apps {
		if apps[id] == nil {
			return nil, fmt.Errorf("Apollo 里没有应用 %s", id)
		}
	}
	for _, a := range apps {
		snap.Apps = append(snap.Apps, *a)
	}
	snap.normalize()
	return snap, nil
}

func (s *ConfigDBSource) appFilter(col string) (string, []any) {
	if len(s.Apps) == 0 {
		return "", nil
	}
	args := make([]any, len(s.Apps))
	for i, a := range s.Apps {
		args[i] = a
	}
	return " AND " + col + " IN (" + strings.TrimSuffix(strings.Repeat("?,", len(s.Apps)), ",") + ")", args
}

func (s *ConfigDBSource) readEnv(ctx context.Context, env, dsn string, snap *Snapshot, apps map[string]*App) error {
	driverDSN, err := MySQLDSN(dsn)
	if err != nil {
		return err
	}
	db, err := sql.Open("mysql", driverDSN)
	if err != nil {
		return err
	}
	defer db.Close()
	if err := db.PingContext(ctx); err != nil {
		return err
	}
	// Read everything in one consistent snapshot of the database.
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return err
	}
	defer tx.Rollback()

	where, args := s.appFilter("AppId")
	// apps
	rows, err := tx.QueryContext(ctx, "SELECT AppId, Name, COALESCE(OrgId,''), COALESCE(OwnerName,'') FROM App WHERE IsDeleted = 0"+where, args...)
	if err != nil {
		return err
	}
	inEnv := map[string]bool{}
	for rows.Next() {
		var a App
		if err := rows.Scan(&a.ID, &a.Name, &a.Org, &a.Owner); err != nil {
			rows.Close()
			return err
		}
		inEnv[a.ID] = true
		if apps[a.ID] == nil {
			a.Namespaces, a.Envs = []NamespaceDef{}, []Env{}
			apps[a.ID] = &a
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	// app namespaces: all public ones (owners may be outside the filter)
	// plus the private ones of the selected apps
	rows, err = tx.QueryContext(ctx, "SELECT AppId, Name, Format, IsPublic + 0, COALESCE(Comment,'') FROM AppNamespace WHERE IsDeleted = 0")
	if err != nil {
		return err
	}
	for rows.Next() {
		var app string
		var d NamespaceDef
		var pub int
		if err := rows.Scan(&app, &d.Name, &d.Format, &pub, &d.Comment); err != nil {
			rows.Close()
			return err
		}
		d.Public = pub == 1
		if d.Public {
			if _, ok := snap.Public[d.Name]; !ok {
				snap.Public[d.Name] = PublicNamespace{App: app, Format: d.Format, Comment: d.Comment}
			}
		}
		if a := apps[app]; a != nil && inEnv[app] {
			if _, ok := a.own(d.Name); !ok {
				a.Namespaces = append(a.Namespaces, d)
			}
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	// clusters (main clusters only; gray branches have a parent)
	type ckey struct{ app, cluster string }
	clusters := map[string][]string{}
	branchParent := map[ckey]string{} // branch -> parent cluster
	rows, err = tx.QueryContext(ctx, `SELECT c.AppId, c.Name, COALESCE(p.Name, '') FROM Cluster c LEFT JOIN Cluster p ON c.ParentClusterId = p.Id AND c.ParentClusterId <> 0
		WHERE c.IsDeleted = 0`+strings.ReplaceAll(where, "AppId", "c.AppId"), args...)
	if err != nil {
		return err
	}
	for rows.Next() {
		var app, name, parent string
		if err := rows.Scan(&app, &name, &parent); err != nil {
			rows.Close()
			return err
		}
		if parent != "" {
			branchParent[ckey{app, name}] = parent
		} else {
			clusters[app] = append(clusters[app], name)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	// namespace instances, with working items
	type nkey struct{ app, cluster, ns string }
	nsIDs := map[int64]nkey{}
	instances := map[nkey]bool{}
	branches := map[nkey]string{} // (app, parent cluster, ns) -> branch
	rows, err = tx.QueryContext(ctx, "SELECT Id, AppId, ClusterName, NamespaceName FROM Namespace WHERE IsDeleted = 0"+where, args...)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id int64
		var k nkey
		if err := rows.Scan(&id, &k.app, &k.cluster, &k.ns); err != nil {
			rows.Close()
			return err
		}
		if parent, ok := branchParent[ckey{k.app, k.cluster}]; ok {
			branches[nkey{k.app, parent, k.ns}] = k.cluster
			continue
		}
		nsIDs[id] = k
		instances[k] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	working := map[nkey]map[string]string{}
	comments := map[nkey]map[string]string{}
	rows, err = tx.QueryContext(ctx, "SELECT NamespaceId, `Key`, COALESCE(Value,''), COALESCE(Comment,'') FROM Item WHERE IsDeleted = 0 AND `Key` <> ''")
	if err != nil {
		return err
	}
	for rows.Next() {
		var id int64
		var key, value, comment string
		if err := rows.Scan(&id, &key, &value, &comment); err != nil {
			rows.Close()
			return err
		}
		k, ok := nsIDs[id]
		if !ok {
			continue
		}
		if working[k] == nil {
			working[k] = map[string]string{}
		}
		working[k][key] = value
		if comment != "" {
			if comments[k] == nil {
				comments[k] = map[string]string{}
			}
			comments[k][key] = comment
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	// latest active release per namespace instance
	releases := map[nkey]NSConfig{}
	rows, err = tx.QueryContext(ctx, "SELECT r.AppId, r.ClusterName, r.NamespaceName, COALESCE(r.Name,''), COALESCE(r.Comment,''), r.Configurations, COALESCE(r.DataChange_CreatedBy,''), CAST(r.DataChange_CreatedTime AS CHAR) "+
		"FROM `Release` r JOIN (SELECT MAX(Id) AS Id FROM `Release` WHERE IsAbandoned = 0 AND IsDeleted = 0"+where+" GROUP BY AppId, ClusterName, NamespaceName) m ON r.Id = m.Id", args...)
	if err != nil {
		return err
	}
	for rows.Next() {
		var k nkey
		var n NSConfig
		var conf string
		if err := rows.Scan(&k.app, &k.cluster, &k.ns, &n.ReleaseName, &n.ReleaseComment, &conf, &n.ReleasedBy, &n.ReleasedAt); err != nil {
			rows.Close()
			return err
		}
		if !instances[k] {
			continue // gray branch release, or a deleted namespace
		}
		n.Config = map[string]string{}
		if err := json.Unmarshal([]byte(conf), &n.Config); err != nil {
			rows.Close()
			return fmt.Errorf("%s/%s/%s 的发布内容无法解析: %w", k.app, k.cluster, k.ns, err)
		}
		n.Released = true
		releases[k] = n
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	for id := range inEnv {
		a := apps[id]
		e := Env{Name: env, Clusters: []Cluster{}}
		for _, c := range clusters[id] {
			cl := Cluster{Name: c, Namespaces: []NSConfig{}}
			for k := range instances {
				if k.app != id || k.cluster != c {
					continue
				}
				n := releases[k]
				n.Name = k.ns
				n.Comments = comments[k]
				w := working[k]
				if w == nil {
					w = map[string]string{}
				}
				n.Unpublished = (n.Released || len(w) > 0) && !sameMap(w, n.Config)
				n.GrayBranch = branches[k]
				cl.Namespaces = append(cl.Namespaces, n)
			}
			e.Clusters = append(e.Clusters, cl)
		}
		a.Envs = append(a.Envs, e)
	}
	s.logf("已读取 %s 环境：%d 个应用，%d 个命名空间实例，%d 个已发布", env, len(inEnv), len(instances), len(releases))
	return nil
}

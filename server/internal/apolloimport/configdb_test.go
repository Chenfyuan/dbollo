package apolloimport

import (
	"context"
	"database/sql"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/Chenfyuan/dbollo/server/internal/testdb"
)

// apolloDB creates an empty database with Apollo's ConfigDB tables on the
// MySQL server of DBOLLO_TEST_DB and fills it with stmts.
func apolloDB(t *testing.T, stmts ...string) string {
	t.Helper()
	dsn := testdb.DSN(t)
	driver, err := MySQLDSN(dsn)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("mysql", driver)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ddl, err := os.ReadFile("testdata/apollo_configdb.sql")
	if err != nil {
		t.Fatal(err)
	}
	var all []string
	for _, s := range strings.Split(string(ddl), ";") {
		if strings.Contains(s, "CREATE TABLE") {
			all = append(all, s)
		}
	}
	for _, s := range append(all, stmts...) {
		if _, err := db.Exec(s); err != nil {
			t.Fatalf("%v\n%s", err, s)
		}
	}
	return dsn
}

func TestConfigDBSource(t *testing.T) {
	if testdb.Kind() != "mysql" {
		t.Skip("needs DBOLLO_TEST_DB=mysql://... (Apollo's ConfigDB is MySQL)")
	}
	dev := apolloDB(t,
		"INSERT INTO App(AppId, Name, OrgId, OwnerName, IsDeleted) VALUES ('InfraCommon','基础组件','TEST1','ops',0), ('SampleApp','示例','TEST1','dev',0), ('Gone','删除的','TEST1','x',1)",
		"INSERT INTO AppNamespace(AppId, Name, Format, IsPublic, Comment, IsDeleted) VALUES ('InfraCommon','application','properties',0,'',0), ('InfraCommon','TEST1.redis','properties',1,'Redis',0), ('SampleApp','application','properties',0,'默认',0), ('SampleApp','rules.yaml','yaml',0,'规则',0), ('SampleApp','old','properties',0,'',1)",
		"INSERT INTO Cluster(Id, AppId, Name, ParentClusterId, IsDeleted) VALUES (1,'InfraCommon','default',0,0), (2,'SampleApp','default',0,0), (3,'SampleApp','20260101-gray',2,0), (4,'SampleApp','gone',0,1)",
		"INSERT INTO Namespace(Id, AppId, ClusterName, NamespaceName, IsDeleted) VALUES (1,'InfraCommon','default','application',0), (2,'InfraCommon','default','TEST1.redis',0), (3,'SampleApp','default','application',0), (4,'SampleApp','default','rules.yaml',0), (5,'SampleApp','default','TEST1.redis',0), (6,'SampleApp','20260101-gray','application',0), (7,'SampleApp','default','old',1)",
		"INSERT INTO Item(NamespaceId, `Key`, Value, Comment, IsDeleted) VALUES (2,'host','redis-dev','',0), (3,'k1','v1','第一项',0), (3,'k2','v2-edited','',0), (3,'','','# comment line',0), (3,'gone','x','',1), (4,'content','a: 1','',0), (6,'k1','gray','',0)",
		"INSERT INTO `Release`(ReleaseKey, Name, Comment, AppId, ClusterName, NamespaceName, Configurations, IsAbandoned, IsDeleted) VALUES "+
			"('r1','v1','','SampleApp','default','application','{\"k1\":\"old\"}',0,0),"+
			"('r2','v2','第二版','SampleApp','default','application','{\"k1\":\"v1\",\"k2\":\"v2\"}',0,0),"+
			"('r3','v3','回滚掉了','SampleApp','default','application','{\"k1\":\"bad\"}',1,0),"+
			"('r4','gray','','SampleApp','20260101-gray','application','{\"k1\":\"gray\"}',0,0),"+
			"('r5','redis','','InfraCommon','default','TEST1.redis','{\"host\":\"redis-dev\"}',0,0),"+
			"('r6','rules','','SampleApp','default','rules.yaml','{\"content\":\"a: 1\"}',0,0),"+
			"('r7','deleted','','SampleApp','default','rules.yaml','{\"content\":\"b: 2\"}',0,1)",
	)
	pro := apolloDB(t,
		"INSERT INTO App(AppId, Name, IsDeleted) VALUES ('InfraCommon','基础组件',0)",
		"INSERT INTO AppNamespace(AppId, Name, Format, IsPublic, IsDeleted) VALUES ('InfraCommon','application','properties',0,0), ('InfraCommon','TEST1.redis','properties',1,0)",
		"INSERT INTO Cluster(AppId, Name, ParentClusterId, IsDeleted) VALUES ('InfraCommon','default',0,0)",
		"INSERT INTO Namespace(Id, AppId, ClusterName, NamespaceName, IsDeleted) VALUES (1,'InfraCommon','default','TEST1.redis',0)",
		"INSERT INTO Item(NamespaceId, `Key`, Value, IsDeleted) VALUES (1,'host','redis-pro',0)",
		"INSERT INTO `Release`(ReleaseKey, Name, AppId, ClusterName, NamespaceName, Configurations, IsAbandoned, IsDeleted) VALUES ('p1','redis','InfraCommon','default','TEST1.redis','{\"host\":\"redis-pro\"}',0,0)",
	)
	snap, err := (&ConfigDBSource{DBs: map[string]string{"DEV": dev, "pro": pro}}).Read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Apps) != 2 || snap.Apps[0].ID != "InfraCommon" || snap.Apps[1].ID != "SampleApp" {
		t.Fatalf("apps %+v", snap.Apps)
	}
	if !reflect.DeepEqual(snap.Public, map[string]PublicNamespace{"TEST1.redis": {App: "InfraCommon", Format: "properties", Comment: "Redis"}}) {
		t.Fatalf("public %+v", snap.Public)
	}
	infra, sample := snap.Apps[0], snap.Apps[1]
	if len(infra.Envs) != 2 || infra.Envs[1].Name != "PRO" || infra.Envs[1].Clusters[0].Namespaces[0].Config["host"] != "redis-pro" {
		t.Fatalf("InfraCommon %+v", infra.Envs)
	}
	if !reflect.DeepEqual(sample.Namespaces, []NamespaceDef{{Name: "application", Format: "properties", Comment: "默认"}, {Name: "rules.yaml", Format: "yaml", Comment: "规则"}}) {
		t.Fatalf("SampleApp namespaces %+v", sample.Namespaces)
	}
	if len(sample.Envs) != 1 || len(sample.Envs[0].Clusters) != 1 {
		t.Fatalf("SampleApp envs %+v", sample.Envs)
	}
	got := map[string]NSConfig{}
	for _, n := range sample.Envs[0].Clusters[0].Namespaces {
		got[n.Name] = n
	}
	app := got["application"]
	if !app.Released || app.ReleaseName != "v2" || !reflect.DeepEqual(app.Config, map[string]string{"k1": "v1", "k2": "v2"}) ||
		!app.Unpublished || app.GrayBranch != "20260101-gray" || !reflect.DeepEqual(app.Comments, map[string]string{"k1": "第一项"}) {
		t.Fatalf("application %+v", app)
	}
	if r := got["rules.yaml"]; r.Config["content"] != "a: 1" || r.Unpublished {
		t.Fatalf("rules.yaml %+v", r)
	}
	if r, ok := got["TEST1.redis"]; !ok || r.Released {
		t.Fatalf("association without override %+v", r)
	}
	if _, ok := got["old"]; ok {
		t.Fatal("deleted namespace read")
	}

	// app filter, and an app that doesn't exist
	snap, err = (&ConfigDBSource{DBs: map[string]string{"DEV": dev}, Apps: []string{"SampleApp"}}).Read(context.Background())
	if err != nil || len(snap.Apps) != 1 || snap.Public["TEST1.redis"].App != "InfraCommon" {
		t.Fatalf("filtered: %v %+v", err, snap)
	}
	if _, err := (&ConfigDBSource{DBs: map[string]string{"DEV": dev}, Apps: []string{"Nope"}}).Read(context.Background()); err == nil || !strings.Contains(err.Error(), "Nope") {
		t.Fatalf("missing app: %v", err)
	}

	// and the whole way into Dbollo
	srv, _ := startDbollo(t)
	d, _ := Login(context.Background(), srv.URL, "admin", "admin123")
	snap, _ = (&ConfigDBSource{DBs: map[string]string{"DEV": dev, "PRO": pro}}).Read(context.Background())
	rep, err := Import(context.Background(), d, snap, Options{Publish: true})
	if err != nil || rep.Failed() || rep.Summary.Published != 4 {
		t.Fatalf("import: %v\n%s", err, render(rep))
	}
	if code, got := fetch(t, srv.URL, clientToken(t, d, "sampleapp"), "sampleapp", "DEV", "default", "TEST1.redis"); code != 200 || got["host"] != "redis-dev" {
		t.Fatalf("association: %d %v", code, got)
	}
}

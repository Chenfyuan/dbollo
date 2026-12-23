package bundlecli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Chenfyuan/dbollo/server/internal/core"
	"github.com/Chenfyuan/dbollo/server/internal/httpapi"
	"github.com/Chenfyuan/dbollo/server/internal/secure"
	"github.com/Chenfyuan/dbollo/server/internal/testdb"
)

type instance struct {
	svc   *core.Service
	admin *core.Principal
	url   string
}

func start(t *testing.T) *instance {
	t.Helper()
	db, err := core.Open(testdb.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	key, err := secure.LoadOrCreateKey(t.TempDir()) // a fresh master key per instance
	if err != nil {
		t.Fatal(err)
	}
	ci, err := secure.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := core.New(db, ci)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(httpapi.New(svc, nil))
	t.Cleanup(func() { srv.Close(); svc.Close(context.Background()); db.Close() })
	admin, err := svc.Login("admin", "admin123")
	if err != nil {
		t.Fatal(err)
	}
	return &instance{svc: svc, admin: admin, url: srv.URL}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func str(s string) *string { return &s }

func (in *instance) view(t *testing.T, sc core.Scope) string {
	t.Helper()
	cfg, err := in.svc.FetchConfig(sc, core.ClientInfo{}, true)
	if err != nil {
		return "<" + err.Error() + ">"
	}
	b, _ := json.Marshal(cfg.Configurations)
	return string(b)
}

func run(t *testing.T, f func([]string, *bytes.Buffer, *bytes.Buffer) int, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := f(args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func exportCmd(args []string, o, e *bytes.Buffer) int { return RunExport(args, o, e) }
func importCmd(args []string, o, e *bytes.Buffer) int { return RunImport(args, o, e) }

func TestExportImportCommands(t *testing.T) {
	src, dst := start(t), start(t)
	_, err := src.svc.CreateApp(src.admin, core.App{ID: "order", Name: "订单"})
	must(t, err)
	sc := core.Scope{App: "order", Env: "DEV", Cluster: "default", NS: "application"}
	must(t, src.svc.SetItem(src.admin, sc, core.ItemInput{Key: "db.url", Value: str("jdbc:x")}))
	must(t, src.svc.SetItem(src.admin, sc, core.ItemInput{Key: "db.password", Value: str("pw-1"), Secret: true}))
	_, err = src.svc.Publish(src.admin, sc, core.PublishInput{})
	must(t, err)

	dir := t.TempDir()
	file := filepath.Join(dir, "order.json")
	t.Setenv("DBOLLO_USER", "admin")
	t.Setenv("DBOLLO_PASSWORD", "admin123")
	t.Setenv("DBOLLO_EXPORT_PASSPHRASE", "a long enough passphrase")
	code, _, msg := run(t, exportCmd, "--server", src.url, "--app", "order", "-o", file)
	if code != 0 {
		t.Fatalf("export: %d %s", code, msg)
	}
	if !strings.Contains(msg, "已用口令加密") {
		t.Fatalf("export message: %s", msg)
	}
	st, err := os.Stat(file)
	must(t, err)
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("export file mode %v", st.Mode().Perm())
	}
	data, _ := os.ReadFile(file)
	if strings.Contains(string(data), "pw-1") {
		t.Fatal("secret in plain text")
	}

	code, out, msg := run(t, importCmd, "--server", dst.url, "-f", file, "--dry-run", "--publish")
	if code != 0 || !strings.Contains(out, "预演通过") {
		t.Fatalf("dry run: %d %s %s", code, out, msg)
	}
	if got := dst.view(t, sc); !strings.HasPrefix(got, "<") {
		t.Fatalf("dry run wrote: %s", got)
	}
	reportPath := filepath.Join(dir, "report.json")
	code, out, msg = run(t, importCmd, "--server", dst.url, "-f", file, "--publish", "--report", reportPath)
	if code != 0 {
		t.Fatalf("import: %d %s %s", code, out, msg)
	}
	if src.view(t, sc) != dst.view(t, sc) {
		t.Fatalf("source %s, target %s", src.view(t, sc), dst.view(t, sc))
	}
	if _, err := os.Stat(reportPath); err != nil {
		t.Fatal(err)
	}

	// a conflict with fail stops with exit code 1 and writes nothing
	must(t, dst.svc.SetItem(dst.admin, sc, core.ItemInput{Key: "db.url", Value: str("changed")}))
	_, err = dst.svc.Publish(dst.admin, sc, core.PublishInput{})
	must(t, err)
	before := dst.view(t, sc)
	code, out, _ = run(t, importCmd, "--server", dst.url, "-f", file, "--publish", "--conflict", "fail")
	if code != 1 || !strings.Contains(out, "没有导入") || dst.view(t, sc) != before {
		t.Fatalf("fail: %d %s", code, out)
	}
	// a wrong passphrase is refused before anything happens
	t.Setenv("DBOLLO_EXPORT_PASSPHRASE", "not the passphrase at all")
	code, _, msg = run(t, importCmd, "--server", dst.url, "-f", file)
	if code != 1 || !strings.Contains(msg, "口令不正确") {
		t.Fatalf("wrong passphrase: %d %s", code, msg)
	}

	// an Open API token works for an existing app
	t.Setenv("DBOLLO_USER", "")
	tok, err := src.svc.CreateToken(src.admin, "order", "ro", core.ScopeOpenRead, "")
	must(t, err)
	t.Setenv("DBOLLO_TOKEN", tok.Secret)
	t.Setenv("DBOLLO_EXPORT_PASSPHRASE", "")
	code, out, msg = run(t, exportCmd, "--server", src.url)
	if code != 0 || !strings.Contains(msg, "没有导出值") {
		t.Fatalf("token export: %d %s", code, msg)
	}
	var b core.Bundle
	must(t, json.Unmarshal([]byte(out), &b))
	if len(b.Apps) != 1 || b.Apps[0].ID != "order" {
		t.Fatalf("%+v", b.Apps)
	}
	// usage errors
	if code, _, _ := run(t, importCmd, "--server", dst.url); code != 2 {
		t.Fatalf("no -f: %d", code)
	}
}

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Chenfyuan/dbollo/server/internal/testdb"
)

// TestBackupRestoreDrill is the recovery drill of docs/BACKUP.md with real
// processes: export an app with dbollo export, delete it, restore it with
// dbollo import, then move it to a second instance with its own database
// and master key (MySQL or PostgreSQL when DBOLLO_TEST_DB is set). Clients
// must get the same configuration from all three.
func TestBackupRestoreDrill(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and starts dbollo")
	}
	bin := filepath.Join(t.TempDir(), "dbollo")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	src := startOne(t, bin, nil, "source")
	var tgtEnv []string
	if testdb.Kind() != "sqlite" {
		tgtEnv = []string{"DBOLLO_DB=" + testdb.DSN(t), "DBOLLO_MASTER_KEY=" + strings.Repeat("cd", 32)}
	}
	dst := startOne(t, bin, tgtEnv, "target")

	a := newAPI(t, src)
	a.do("POST", "/api/login", map[string]string{"username": "admin", "password": "admin123"}, nil)
	a.do("POST", "/api/apps", map[string]string{"id": "shop", "name": "商城"}, nil)
	a.do("POST", "/api/apps/shop/namespaces", map[string]any{"name": "rules", "format": "yaml"}, nil)
	a.do("POST", "/api/apps/shop/envs/PRO/clusters", map[string]string{"name": "sh"}, nil)
	ns := func(env, cluster, name string) string {
		return fmt.Sprintf("/api/apps/shop/envs/%s/clusters/%s/namespaces/%s", env, cluster, name)
	}
	a.do("PUT", ns("DEV", "default", "application")+"/items/db.url", map[string]any{"value": "jdbc:mysql://dev/shop"}, nil)
	a.do("PUT", ns("DEV", "default", "application")+"/items/db.password", map[string]any{"value": "dev-pw", "secret": true}, nil)
	a.do("POST", ns("DEV", "default", "application")+"/publish", map[string]string{}, nil)
	a.do("PUT", ns("DEV", "default", "rules")+"/text", map[string]any{"text": "limit: 10\nnames: [a, b]\n"}, nil)
	a.do("POST", ns("DEV", "default", "rules")+"/publish", map[string]string{}, nil)
	a.do("PUT", ns("PRO", "sh", "application")+"/items/db.password", map[string]any{"value": "pro-pw", "secret": true}, nil)
	a.do("POST", ns("PRO", "sh", "application")+"/publish", map[string]string{}, nil)
	scopes := [][3]string{{"DEV", "default", "application"}, {"DEV", "default", "rules"}, {"PRO", "sh", "application"}}
	before := fetchAll(t, a, src, scopes)

	work := t.TempDir()
	file := filepath.Join(work, "shop.json")
	env := append(os.Environ(), "DBOLLO_USER=admin", "DBOLLO_PASSWORD=admin123", "DBOLLO_EXPORT_PASSPHRASE=drill passphrase 2026")
	cli := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(bin, args...)
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("dbollo %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return string(out)
	}
	cli("export", "--server", src, "--app", "shop", "-o", file)

	// the accident
	a.do("DELETE", "/api/apps/shop", nil, nil)
	// restore into the same instance: preview first, then import and publish
	if out := cli("import", "--server", src, "-f", file, "--dry-run", "--publish"); !strings.Contains(out, "预演通过") {
		t.Fatalf("dry run:\n%s", out)
	}
	cli("import", "--server", src, "-f", file, "--publish")
	if got := fetchAll(t, a, src, scopes); !reflect.DeepEqual(before, got) {
		t.Fatalf("restored differs\nbefore %v\nafter  %v", before, got)
	}
	// running it again changes nothing
	if out := cli("import", "--server", src, "-f", file, "--publish"); strings.Contains(out, "新建") || strings.Contains(out, "更新") {
		t.Fatalf("second import changed things:\n%s", out)
	}

	// move to the second instance
	cli("import", "--server", dst, "-f", file, "--publish")
	b := newAPI(t, dst)
	b.do("POST", "/api/login", map[string]string{"username": "admin", "password": "admin123"}, nil)
	if got := fetchAll(t, b, dst, scopes); !reflect.DeepEqual(before, got) {
		t.Fatalf("target differs\nsource %v\ntarget %v", before, got)
	}
}

func startOne(t *testing.T, bin string, extra []string, name string) string {
	t.Helper()
	port := freePort(t)
	cmd := exec.Command(bin, "-addr", fmt.Sprintf("127.0.0.1:%d", port), "-data", t.TempDir())
	cmd.Env = append(append(os.Environ(), "DBOLLO_ADMIN_PASSWORD=admin123"), extra...)
	logf, _ := os.Create(filepath.Join(t.TempDir(), name+".log"))
	cmd.Stdout, cmd.Stderr = logf, logf
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if t.Failed() {
			b, _ := os.ReadFile(logf.Name())
			t.Logf("%s log:\n%s", name, b)
		}
	})
	u := fmt.Sprintf("http://127.0.0.1:%d", port)
	waitFor(t, 60*time.Second, name+" healthy", func() bool {
		r, err := http.Get(u + "/healthz")
		if err != nil {
			return false
		}
		r.Body.Close()
		return r.StatusCode == 200
	})
	return u
}

// fetchAll reads each namespace as a client with a token would.
func fetchAll(t *testing.T, a *api, base string, scopes [][3]string) map[string]string {
	t.Helper()
	var tok struct{ Token string }
	a.do("POST", "/api/apps/shop/tokens", map[string]string{"name": "drill", "scope": "client"}, &tok)
	out := map[string]string{}
	for _, s := range scopes {
		req, _ := http.NewRequest("GET", fmt.Sprintf("%s/v1/configs/shop/%s/%s/%s", base, s[0], s[1], s[2]), nil)
		req.Header.Set("Authorization", "Bearer "+tok.Token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		var cfg struct {
			Format         string            `json:"format"`
			Configurations map[string]string `json:"configurations"`
		}
		if resp.StatusCode != 200 || json.Unmarshal(body, &cfg) != nil {
			t.Fatalf("fetch %v: %d %s", s, resp.StatusCode, body)
		}
		b, _ := json.Marshal(cfg.Configurations)
		out[strings.Join(s[:], "/")] = cfg.Format + " " + string(b)
	}
	return out
}

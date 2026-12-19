// Package apolloimport copies applications, environments, clusters,
// namespaces (public ones and their associations included) and released
// configuration from Apollo into Dbollo.
//
// It works in two steps. A Source reads Apollo into a Snapshot: through the
// Apollo Open API, straight from the ConfigDB of each environment, or from
// a snapshot file saved earlier. The importer then compares the snapshot
// with a running Dbollo through its HTTP API and creates or updates what
// differs, so a run can be previewed (dry run) and repeated safely.
package apolloimport

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
)

// SnapshotVersion is written into snapshot files; readers reject newer ones.
const SnapshotVersion = 1

// Snapshot is everything the importer needs from Apollo. It is plain JSON
// so it can be saved, reviewed and carried to another network.
type Snapshot struct {
	Version    int    `json:"version"`
	Source     string `json:"source"` // "openapi <portal>", "configdb", ...
	ExportedAt string `json:"exportedAt"`
	Apps       []App  `json:"apps"`
	// Public lists every public namespace the source knows of, by name
	// (Apollo keeps public names globally unique), with its owning app.
	Public map[string]PublicNamespace `json:"public"`
	// Warnings are problems the source met but could work around.
	Warnings []string `json:"warnings,omitempty"`
}

// PublicNamespace is a public namespace and the app that owns it.
type PublicNamespace struct {
	App     string `json:"app"`
	Format  string `json:"format"` // Apollo format: properties, json, yaml, yml, xml, txt
	Comment string `json:"comment,omitempty"`
	// Guessed is set when the source could not read the owner and assumed it.
	Guessed bool `json:"guessed,omitempty"`
}

// App is one Apollo application.
type App struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Owner string `json:"owner,omitempty"`
	Org   string `json:"org,omitempty"`
	// Namespaces the app defines itself (AppNamespace), public or private.
	// Associations of other apps' public namespaces are not listed here.
	Namespaces []NamespaceDef `json:"namespaces"`
	Envs       []Env          `json:"envs"`
}

// NamespaceDef is an app's own namespace definition.
type NamespaceDef struct {
	Name    string `json:"name"`
	Format  string `json:"format"`
	Public  bool   `json:"public,omitempty"`
	Comment string `json:"comment,omitempty"`
}

// Env is one Apollo environment of an app.
type Env struct {
	Name     string    `json:"name"`
	Clusters []Cluster `json:"clusters"`
}

// Cluster is a main cluster (gray branches are not clusters here).
type Cluster struct {
	Name       string     `json:"name"`
	Namespaces []NSConfig `json:"namespaces"`
}

// NSConfig is one namespace in one env/cluster and its latest release.
type NSConfig struct {
	Name string `json:"name"`
	// Released is false when Apollo never published this namespace here.
	Released       bool              `json:"released"`
	ReleaseName    string            `json:"releaseName,omitempty"`
	ReleaseComment string            `json:"releaseComment,omitempty"`
	ReleasedAt     string            `json:"releasedAt,omitempty"`
	ReleasedBy     string            `json:"releasedBy,omitempty"`
	Config         map[string]string `json:"config,omitempty"`
	// Comments are the comments of the working items, by key.
	Comments map[string]string `json:"comments,omitempty"`
	// Unpublished is set when the working items differ from the release.
	Unpublished bool `json:"unpublished,omitempty"`
	// GrayBranch names an open gray branch; it is not imported.
	GrayBranch string `json:"grayBranch,omitempty"`

	// what the Open API namespace list said, used while resolving owners
	format, comment string
	public          bool
}

// Load reads a snapshot file.
func Load(path string) (*Snapshot, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var s Snapshot
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, fmt.Errorf("%s 不是有效的快照文件: %w", path, err)
	}
	if s.Version == 0 || s.Version > SnapshotVersion {
		return nil, fmt.Errorf("%s: 不支持的快照版本 %d（本工具支持 %d）", path, s.Version, SnapshotVersion)
	}
	s.normalize()
	return &s, nil
}

// Save writes a snapshot file readable only by the owner, since released
// configuration often holds passwords.
func (s *Snapshot) Save(path string) error {
	s.normalize()
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o600)
}

// normalize sorts everything so snapshots diff cleanly and runs are stable.
func (s *Snapshot) normalize() {
	if s.Public == nil {
		s.Public = map[string]PublicNamespace{}
	}
	sort.Slice(s.Apps, func(i, j int) bool { return s.Apps[i].ID < s.Apps[j].ID })
	for i := range s.Apps {
		a := &s.Apps[i]
		sort.Slice(a.Namespaces, func(i, j int) bool { return a.Namespaces[i].Name < a.Namespaces[j].Name })
		sort.Slice(a.Envs, func(i, j int) bool { return envRank(a.Envs[i].Name) < envRank(a.Envs[j].Name) })
		for e := range a.Envs {
			cs := a.Envs[e].Clusters
			sort.Slice(cs, func(i, j int) bool { return clusterLess(cs[i].Name, cs[j].Name) })
			for c := range cs {
				ns := cs[c].Namespaces
				sort.Slice(ns, func(i, j int) bool { return ns[i].Name < ns[j].Name })
			}
		}
	}
}

func clusterLess(a, b string) bool {
	if (a == "default") != (b == "default") {
		return a == "default"
	}
	return a < b
}

// envRank keeps the usual DEV, FAT, UAT, PRO order, others after.
func envRank(e string) string {
	order := []string{"LOCAL", "DEV", "FWS", "FAT", "UAT", "LPT", "PRO", "TOOLS"}
	for i, o := range order {
		if strings.EqualFold(e, o) {
			return fmt.Sprintf("%02d", i)
		}
	}
	return "99" + e
}

// own returns the app's own definition of a namespace, if any.
func (a *App) own(name string) (NamespaceDef, bool) {
	for _, n := range a.Namespaces {
		if n.Name == name {
			return n, true
		}
	}
	return NamespaceDef{}, false
}

// DbolloFormat maps an Apollo namespace format to Dbollo's.
func DbolloFormat(f string) (string, bool) {
	switch strings.ToLower(f) {
	case "", "properties":
		return "properties", true
	case "json":
		return "json", true
	case "yaml", "yml":
		return "yaml", true
	case "xml", "txt":
		return "text", true
	}
	return "", false
}

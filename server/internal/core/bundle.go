package core

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"golang.org/x/crypto/scrypt"

	"github.com/Chenfyuan/dbollo/server/internal/formats"
)

// Logical backup: export apps (or some of their environments) to a file
// and import that file into the same or another Dbollo.
//
// An export holds, per app, environment, cluster and namespace, the
// current release and optionally the unpublished draft, plus the app's
// namespaces, members and release windows. Secret values are left out
// unless the caller gives a passphrase; then each one is sealed with a key
// derived from it (scrypt + AES-256-GCM), so the file can travel between
// instances whose master keys differ. See docs/BACKUP.md.
//
// An import only writes through the service's public operations (create
// app, replace a draft, publish, ...), so it runs the same permission
// checks, approval, release windows, freezes and audit log as the console.

const (
	BundleFormat  = "dbollo-export"
	BundleVersion = 1

	SecretsOmitted   = "omitted"
	SecretsEncrypted = "encrypted"

	ConflictSkip      = "skip"
	ConflictOverwrite = "overwrite"
	ConflictFail      = "fail"

	minPassphrase = 12
)

// Bundle is an export file.
type Bundle struct {
	Format     string        `json:"format"`
	Version    int           `json:"version"`
	ExportedAt string        `json:"exportedAt"`
	ExportedBy string        `json:"exportedBy"`
	Server     string        `json:"server,omitempty"`
	Drafts     bool          `json:"drafts"`
	Secrets    BundleSecrets `json:"secrets"`
	Envs       []BundleEnv   `json:"envs"`
	Apps       []BundleApp   `json:"apps"`
}

// BundleSecrets says how secret values were handled.
type BundleSecrets struct {
	Mode  string     `json:"mode"`  // omitted | encrypted
	Count int        `json:"count"` // secret items in the file
	KDF   *BundleKDF `json:"kdf,omitempty"`
	Check string     `json:"check,omitempty"` // a sealed known value: tells a wrong passphrase apart
}

// BundleKDF are the scrypt parameters of an encrypted export.
type BundleKDF struct {
	Name string `json:"name"` // scrypt
	N    int    `json:"n"`
	R    int    `json:"r"`
	P    int    `json:"p"`
	Salt string `json:"salt"`
}

type BundleEnv struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Protected   bool   `json:"protected"`
}

type BundleApp struct {
	ID             string            `json:"id"`
	Name           string            `json:"name"`
	Description    string            `json:"description"`
	ClientAuthMode string            `json:"clientAuthMode"`
	Members        []BundleMember    `json:"members"`
	Namespaces     []BundleNamespace `json:"namespaces"`
	Envs           []BundleAppEnv    `json:"envs"`
}

type BundleMember struct {
	Username string            `json:"username"`
	Role     string            `json:"role"`
	EnvRoles map[string]string `json:"envRoles,omitempty"`
}

type BundleNamespace struct {
	Name            string `json:"name"`
	Format          string `json:"format"`
	Description     string `json:"description"`
	Schema          string `json:"schema,omitempty"`
	RequireApproval bool   `json:"requireApproval"`
	Public          bool   `json:"public"`
	LinkApp         string `json:"linkApp,omitempty"`
}

type BundleAppEnv struct {
	Name          string          `json:"name"`
	ReleasePolicy *BundlePolicy   `json:"releasePolicy,omitempty"`
	Clusters      []BundleCluster `json:"clusters"`
}

type BundlePolicy struct {
	TZ      string   `json:"tz"`
	Windows []Window `json:"windows"`
}

type BundleCluster struct {
	Name       string         `json:"name"`
	Namespaces []BundleConfig `json:"namespaces"`
}

// BundleConfig is one namespace in one cluster: its current release and,
// when the export included drafts and the draft differs, the draft.
type BundleConfig struct {
	Namespace string         `json:"namespace"`
	Release   *BundleRelease `json:"release,omitempty"`
	Draft     *[]BundleItem  `json:"draft,omitempty"`
}

type BundleRelease struct {
	Version   int64        `json:"version"`
	Title     string       `json:"title"`
	CreatedAt string       `json:"createdAt"`
	Items     []BundleItem `json:"items"`
}

// BundleItem is one key. A secret has no Value: Enc holds it sealed, or
// it was left out of the export.
type BundleItem struct {
	Key     string  `json:"key"`
	Value   *string `json:"value,omitempty"`
	Comment string  `json:"comment,omitempty"`
	Secret  bool    `json:"secret,omitempty"`
	Enc     string  `json:"enc,omitempty"`
}

// ---------- sealing secrets ----------

type sealer struct{ aead cipher.AEAD }

const (
	sealNVer  = 1 << 15
	sealR     = 8
	sealP     = 1
	checkText = "dbollo-export-check"
)

// kdfSlots bounds how many scrypt derivations (about 32 MiB and 0.1 s
// each) run at once across exports and imports.
var kdfSlots = make(chan struct{}, 2)

// kdfWait is how long a derivation waits for a free slot.
var kdfWait = 30 * time.Second

func newSealer(pass string, kdf *BundleKDF) (*sealer, error) {
	if kdf == nil || kdf.Name != "scrypt" {
		return nil, bad("导出文件的口令参数不认识")
	}
	// The file is input from outside, and its parameters set how much
	// memory and time deriving the key takes: only the ones Dbollo writes
	// itself are accepted, never what a request asks for.
	if kdf.N != sealNVer || kdf.R != sealR || kdf.P != sealP {
		return nil, bad("导出文件的口令参数不是 Dbollo 导出时用的（N=%d、r=%d、p=%d），文件可能被改过", sealNVer, sealR, sealP)
	}
	salt, err := base64.StdEncoding.DecodeString(kdf.Salt)
	if err != nil || len(salt) < 16 || len(salt) > 64 {
		return nil, bad("导出文件的口令参数不完整")
	}
	select {
	case kdfSlots <- struct{}{}:
	case <-time.After(kdfWait):
		return nil, bad("同时进行的导出导入太多，请稍后再试")
	}
	key, err := scrypt.Key([]byte(pass), salt, kdf.N, kdf.R, kdf.P, 32)
	<-kdfSlots
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &sealer{aead: aead}, nil
}

func sealAAD(parts ...string) []byte {
	return []byte("dbollo-export/v1\x00" + strings.Join(parts, "\x00"))
}

func (s *sealer) seal(aad []byte, plain string) (string, error) {
	nonce := make([]byte, s.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(s.aead.Seal(nonce, nonce, []byte(plain), aad)), nil
}

func (s *sealer) open(aad []byte, enc string) (string, error) {
	b, err := base64.StdEncoding.DecodeString(enc)
	n := s.aead.NonceSize()
	if err != nil || len(b) < n {
		return "", fmt.Errorf("密文格式不正确")
	}
	out, err := s.aead.Open(nil, b[:n], b[n:], aad)
	if err != nil {
		return "", fmt.Errorf("解不开（口令不对或文件被改过）")
	}
	return string(out), nil
}

// ---------- export ----------

// ExportOptions picks what to export.
type ExportOptions struct {
	Apps   []string `json:"apps"`   // empty: every app the caller can see
	Envs   []string `json:"envs"`   // empty: every environment
	Drafts bool     `json:"drafts"` // also export unpublished drafts
	// Passphrase, when set, exports secret values sealed with it.
	// Without it secret values are left out.
	Passphrase string `json:"passphrase"`
}

// Export builds an export file. Viewers may export what they can read;
// secret values need editor in that environment, as revealing one does.
func (s *Service) Export(p *Principal, opt ExportOptions) (*Bundle, error) {
	b := &Bundle{Format: BundleFormat, Version: BundleVersion, ExportedAt: s.ts(), ExportedBy: p.Name(),
		Server: s.opt.Version, Drafts: opt.Drafts, Secrets: BundleSecrets{Mode: SecretsOmitted}, Envs: []BundleEnv{}, Apps: []BundleApp{}}
	var sl *sealer
	if opt.Passphrase != "" {
		if len([]rune(opt.Passphrase)) < minPassphrase {
			return nil, bad("加密敏感值的口令至少要 %d 个字符", minPassphrase)
		}
		salt := make([]byte, 16)
		if _, err := rand.Read(salt); err != nil {
			return nil, err
		}
		kdf := &BundleKDF{Name: "scrypt", N: sealNVer, R: sealR, P: sealP, Salt: base64.StdEncoding.EncodeToString(salt)}
		var err error
		if sl, err = newSealer(opt.Passphrase, kdf); err != nil {
			return nil, err
		}
		if b.Secrets.Check, err = sl.seal(sealAAD("check"), checkText); err != nil {
			return nil, err
		}
		b.Secrets.Mode, b.Secrets.KDF = SecretsEncrypted, kdf
	}

	allEnvs, err := s.Envs()
	if err != nil {
		return nil, err
	}
	envs := allEnvs
	if len(opt.Envs) > 0 {
		have := map[string]Env{}
		for _, e := range allEnvs {
			have[e.Name] = e
		}
		envs = nil
		seen := map[string]bool{}
		for _, n := range opt.Envs {
			n = strings.ToUpper(strings.TrimSpace(n))
			e, ok := have[n]
			if !ok {
				return nil, bad("环境 %s 不存在", n)
			}
			if !seen[n] {
				seen[n] = true
				envs = append(envs, e)
			}
		}
	}
	if p.TokenEnv != "" {
		if len(opt.Envs) == 0 {
			envs = nil
			for _, e := range allEnvs {
				if e.Name == p.TokenEnv {
					envs = append(envs, e)
				}
			}
		} else {
			for _, e := range envs {
				if e.Name != p.TokenEnv {
					return nil, ErrForbidden
				}
			}
		}
	}
	for _, e := range envs {
		b.Envs = append(b.Envs, BundleEnv{Name: e.Name, Description: e.Description, Protected: e.Protected})
	}

	appIDs := opt.Apps
	if len(appIDs) == 0 {
		apps, err := s.Apps(p)
		if err != nil {
			return nil, err
		}
		for _, a := range apps {
			appIDs = append(appIDs, a.ID)
		}
	}
	seenApp := map[string]bool{}
	for _, id := range appIDs {
		id = strings.TrimSpace(id)
		if id == "" || seenApp[id] {
			continue
		}
		seenApp[id] = true
		ba, err := s.exportApp(p, id, envs, opt.Drafts, sl, &b.Secrets.Count)
		if err != nil {
			if err == ErrNotFound {
				return nil, bad("应用 %s 不存在", id)
			}
			return nil, err
		}
		b.Apps = append(b.Apps, *ba)
	}
	sort.Slice(b.Apps, func(i, j int) bool { return b.Apps[i].ID < b.Apps[j].ID })
	for _, a := range b.Apps {
		envNames := []string{}
		for _, e := range a.Envs {
			envNames = append(envNames, e.Name)
		}
		s.audit(p, "app.export", Scope{App: a.ID}, map[string]any{"envs": envNames, "drafts": opt.Drafts, "secrets": b.Secrets.Mode})
	}
	return b, nil
}

func (s *Service) exportApp(p *Principal, id string, envs []Env, drafts bool, sl *sealer, secretCount *int) (*BundleApp, error) {
	if err := s.need(p, id, RoleViewer); err != nil {
		return nil, err
	}
	var mode int
	ba := &BundleApp{ID: id, Members: []BundleMember{}, Namespaces: []BundleNamespace{}, Envs: []BundleAppEnv{}}
	if err := s.DB.QueryRow(`SELECT name, description, client_auth FROM apps WHERE id = ?`, id).Scan(&ba.Name, &ba.Description, &mode); err != nil {
		return nil, err
	}
	ba.ClientAuthMode = authFromDB(mode)
	members, err := s.Members(p, id)
	if err != nil {
		return nil, err
	}
	for _, m := range members {
		bm := BundleMember{Username: m.Username, Role: m.Role}
		if len(m.EnvRoles) > 0 {
			bm.EnvRoles = m.EnvRoles
		}
		ba.Members = append(ba.Members, bm)
	}
	nss, err := s.Namespaces(p, id)
	if err != nil {
		return nil, err
	}
	for _, n := range nss {
		ba.Namespaces = append(ba.Namespaces, BundleNamespace{Name: n.Name, Format: n.Format, Description: n.Description, Schema: n.Schema,
			RequireApproval: n.RequireApproval, Public: n.Public, LinkApp: n.LinkApp})
	}
	for _, e := range envs {
		if s.RoleIn(p, id, e.Name) == "" {
			continue
		}
		canReveal := roleRank[s.RoleIn(p, id, e.Name)] >= roleRank[RoleEditor]
		be := BundleAppEnv{Name: e.Name, Clusters: []BundleCluster{}}
		pol, err := s.policy(id, e.Name)
		if err != nil {
			return nil, err
		}
		if len(pol.Windows) > 0 {
			be.ReleasePolicy = &BundlePolicy{TZ: pol.TZ, Windows: pol.Windows}
		}
		clusters, err := s.Clusters(p, id, e.Name)
		if err != nil {
			return nil, err
		}
		for _, c := range clusters {
			bc := BundleCluster{Name: c, Namespaces: []BundleConfig{}}
			for _, n := range nss {
				sc := Scope{App: id, Env: e.Name, Cluster: c, NS: n.Name}
				cfg, err := s.exportConfig(sc, drafts, sl, canReveal, secretCount)
				if err != nil {
					return nil, err
				}
				if cfg != nil {
					bc.Namespaces = append(bc.Namespaces, *cfg)
				}
			}
			be.Clusters = append(be.Clusters, bc)
		}
		ba.Envs = append(ba.Envs, be)
	}
	return ba, nil
}

// exportConfig reads one namespace scope; nil when it has neither a
// release nor a draft.
func (s *Service) exportConfig(sc Scope, drafts bool, sl *sealer, canReveal bool, secretCount *int) (*BundleConfig, error) {
	items, err := s.draftItems(s.DB, sc)
	if err != nil {
		return nil, err
	}
	head, err := s.headRelease(s.DB, sc)
	if err != nil {
		return nil, err
	}
	if head == nil && len(items) == 0 {
		return nil, nil
	}
	comments := map[string]string{}
	draftStored, draftSecrets := itemsToStored(items)
	for _, it := range items {
		comments[it.Key] = it.Comment
	}
	cfg := &BundleConfig{Namespace: sc.NS}
	conv := func(stored map[string]string, secrets []string) ([]BundleItem, error) {
		plain, err := s.plainMap(stored, secrets)
		if err != nil {
			return nil, err
		}
		isSecret := toSet(secrets)
		keys := make([]string, 0, len(plain))
		for k := range plain {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		out := make([]BundleItem, 0, len(keys))
		for _, k := range keys {
			it := BundleItem{Key: k, Comment: comments[k]}
			if isSecret[k] {
				it.Secret = true
				*secretCount++
				if sl != nil {
					if !canReveal {
						return nil, &ForbiddenError{Msg: fmt.Sprintf("导出 %s 在 %s 环境的敏感值需要编辑权限；可以不填口令，只导出不含敏感值的文件", sc.App, sc.Env)}
					}
					if it.Enc, err = sl.seal(sealAAD(sc.App, sc.Env, sc.Cluster, sc.NS, k), plain[k]); err != nil {
						return nil, err
					}
				}
			} else {
				v := plain[k]
				it.Value = &v
			}
			out = append(out, it)
		}
		return out, nil
	}
	if head == nil && !drafts {
		// never released, and drafts were not asked for
		return nil, nil
	}
	var headHash string
	if head != nil {
		ri, err := conv(head.Content, head.Secrets)
		if err != nil {
			return nil, err
		}
		cfg.Release = &BundleRelease{Version: head.Version, Title: head.Title, CreatedAt: head.CreatedAt, Items: ri}
		hp, err := s.plainMap(head.Content, head.Secrets)
		if err != nil {
			return nil, err
		}
		headHash = hashPlain(hp, head.Secrets)
	}
	if drafts {
		dp, err := s.plainMap(draftStored, draftSecrets)
		if err != nil {
			return nil, err
		}
		if head == nil || hashPlain(dp, draftSecrets) != headHash {
			di, err := conv(draftStored, draftSecrets)
			if err != nil {
				return nil, err
			}
			cfg.Draft = &di
		}
	}
	return cfg, nil
}

// ---------- import ----------

// ImportOptions control an import.
type ImportOptions struct {
	// DryRun only reports what would change.
	DryRun bool `json:"dryRun"`
	// Conflict decides what happens to things that already exist with
	// different content: skip (default) leaves them, overwrite replaces
	// them, fail stops the whole import before anything is written.
	Conflict string `json:"conflict"`
	// Publish releases the imported configuration. Without it everything
	// lands in drafts for someone to review and publish.
	Publish    bool              `json:"publish"`
	Passphrase string            `json:"passphrase"`
	Apps       []string          `json:"apps"`   // only these apps (ids in the file)
	Envs       []string          `json:"envs"`   // only these environments (names in the file)
	EnvMap     map[string]string `json:"envMap"` // file env -> target env
	// SkipMembers leaves app members alone; SkipPolicies release windows.
	SkipMembers  bool `json:"skipMembers"`
	SkipPolicies bool `json:"skipPolicies"`
}

// ImportReport lists what an import did (or, in a dry run, would do).
type ImportReport struct {
	DryRun   bool           `json:"dryRun"`
	OK       bool           `json:"ok"`
	Conflict string         `json:"conflict"`
	Publish  bool           `json:"publish"`
	Aborted  string         `json:"aborted,omitempty"`
	Warnings []string       `json:"warnings"`
	Summary  map[string]int `json:"summary"`
	Actions  []ImportAction `json:"actions"`
}

// ImportAction is one step. Action is create, update, unchanged, skip,
// conflict or error; Result says what happened when it was applied.
type ImportAction struct {
	Kind           string   `json:"kind"` // env app namespace cluster member policy config
	Target         string   `json:"target"`
	Action         string   `json:"action"`
	Detail         string   `json:"detail,omitempty"`
	Added          []string `json:"added,omitempty"`
	Changed        []string `json:"changed,omitempty"`
	Removed        []string `json:"removed,omitempty"`
	MissingSecrets []string `json:"missingSecrets,omitempty"`
	Publish        bool     `json:"publish,omitempty"` // would release (or ask for approval)
	Result         string   `json:"result,omitempty"`
}

// Import loads an export file. It first plans every step against the
// current state; a dry run stops there, and with conflict=fail any
// conflict or error stops it there too, before anything is written.
func (s *Service) Import(p *Principal, b *Bundle, opt ImportOptions) (*ImportReport, error) {
	if b == nil || b.Format != BundleFormat {
		return nil, bad("这不是 Dbollo 的导出文件")
	}
	if b.Version > BundleVersion {
		return nil, bad("导出文件的格式版本是 %d，比这个 Dbollo 支持的 %d 新，请先升级 Dbollo", b.Version, BundleVersion)
	}
	if b.Version < 1 {
		return nil, bad("导出文件缺少格式版本")
	}
	switch opt.Conflict {
	case "":
		opt.Conflict = ConflictSkip
	case ConflictSkip, ConflictOverwrite, ConflictFail:
	default:
		return nil, bad("conflict 只能是 skip、overwrite 或 fail")
	}
	im := &importer{s: s, p: p, b: b, opt: opt}
	if err := im.prepare(); err != nil {
		return nil, err
	}
	plan := im.run(false)
	if opt.DryRun {
		return plan, nil
	}
	if opt.Conflict == ConflictFail && (plan.Summary["conflict"] > 0 || plan.Summary["error"] > 0) {
		plan.DryRun = false
		plan.OK = false
		plan.Aborted = fmt.Sprintf("有 %d 处冲突、%d 处错误，按 fail 策略没有写入任何内容", plan.Summary["conflict"], plan.Summary["error"])
		return plan, nil
	}
	rep := im.run(true)
	counts := map[string]map[string]int{}
	for _, a := range rep.Actions {
		app := strings.SplitN(a.Target, "/", 2)[0]
		if a.Kind == "env" {
			continue
		}
		if counts[app] == nil {
			counts[app] = map[string]int{}
		}
		counts[app][a.Action]++
	}
	for _, ba := range im.apps {
		if c, ok := counts[ba.ID]; ok {
			s.audit(p, "app.import", Scope{App: ba.ID}, map[string]any{"exportedAt": b.ExportedAt, "server": b.Server, "conflict": opt.Conflict, "publish": opt.Publish, "actions": c})
		}
	}
	return rep, nil
}

type importer struct {
	s    *Service
	p    *Principal
	b    *Bundle
	opt  ImportOptions
	sl   *sealer
	apps []BundleApp
	envs []BundleEnv // filtered, with source names
	warn []string

	// per run
	apply    bool
	rep      *ImportReport
	newApp   map[string]bool   // created in this run (or would be)
	appOK    map[string]bool   // app usable for later steps
	envOK    map[string]bool   // target env names usable
	nsOK     map[string]string // app/ns -> format, namespaces usable
	nsPublic map[string]bool   // app/ns public in target after the run
	clOK     map[string]bool   // app/env/cluster usable
}

func (im *importer) dst(env string) string {
	if d, ok := im.opt.EnvMap[env]; ok && d != "" {
		return strings.ToUpper(strings.TrimSpace(d))
	}
	return env
}

func (im *importer) prepare() error {
	b := im.b
	if im.p.TokenApp != "" && (!im.opt.SkipMembers || !im.opt.SkipPolicies) {
		// app tokens may edit configuration, not members or release windows
		im.opt.SkipMembers, im.opt.SkipPolicies = true, true
		im.warn = append(im.warn, "用应用令牌导入时不导入成员和发布窗口，需要的话请用负责人账号再导入一次")
	}
	envFilter := map[string]bool{}
	for _, e := range im.opt.Envs {
		envFilter[strings.ToUpper(strings.TrimSpace(e))] = true
	}
	inFile := map[string]bool{}
	for _, e := range b.Envs {
		inFile[e.Name] = true
		if len(envFilter) == 0 || envFilter[e.Name] {
			im.envs = append(im.envs, e)
		}
	}
	for e := range envFilter {
		if !inFile[e] {
			return bad("导出文件里没有环境 %s", e)
		}
	}
	for src := range im.opt.EnvMap {
		if !inFile[src] {
			return bad("--env-map 里的 %s 不是导出文件里的环境", src)
		}
	}
	targets := map[string]string{}
	for _, e := range im.envs {
		d := im.dst(e.Name)
		if !nameRe.MatchString(d) {
			return bad("环境名 %s 不合法", d)
		}
		if other, dup := targets[d]; dup {
			return bad("环境 %s 和 %s 都对应到了 %s", other, e.Name, d)
		}
		targets[d] = e.Name
	}
	appFilter := map[string]bool{}
	for _, a := range im.opt.Apps {
		appFilter[strings.TrimSpace(a)] = true
	}
	found := map[string]bool{}
	for _, a := range b.Apps {
		found[a.ID] = true
		if len(appFilter) == 0 || appFilter[a.ID] {
			im.apps = append(im.apps, a)
		}
	}
	for a := range appFilter {
		if !found[a] {
			return bad("导出文件里没有应用 %s", a)
		}
	}
	if b.Secrets.Mode == SecretsEncrypted {
		if im.opt.Passphrase != "" {
			// Deriving the key is the costly step: only for someone who
			// could write at least one app of the file.
			if err := im.mayWriteAny(); err != nil {
				return err
			}
			sl, err := newSealer(im.opt.Passphrase, b.Secrets.KDF)
			if err != nil {
				return err
			}
			if v, err := sl.open(sealAAD("check"), b.Secrets.Check); err != nil || v != checkText {
				return bad("口令不正确，解不开导出文件里的敏感值")
			}
			im.sl = sl
		} else if b.Secrets.Count > 0 {
			im.warn = append(im.warn, fmt.Sprintf("导出文件里的 %d 个敏感值是加密的，但没有提供口令：已有的敏感值保持不变，新的敏感值要导入后手工填写", b.Secrets.Count))
		}
	} else if b.Secrets.Count > 0 {
		im.warn = append(im.warn, fmt.Sprintf("导出文件没有包含敏感值（共 %d 个）：已有的敏感值保持不变，新的敏感值要导入后手工填写", b.Secrets.Count))
	}
	return nil
}

// mayWriteAny refuses an import in which the caller could write nothing:
// every app of the file exists here and the caller is below editor on it
// (a read-only token, a viewer, a non-member), or the caller is an app
// token and the file holds no app of its own it may edit.
func (im *importer) mayWriteAny() error {
	for _, a := range im.apps {
		exists, err := im.appExists(a.ID)
		if err != nil {
			return err
		}
		if !exists && im.p.TokenApp == "" {
			return nil // users may create apps
		}
		if exists && roleRank[im.s.RoleOf(im.p, a.ID)] >= roleRank[RoleEditor] {
			return nil
		}
	}
	return &Forbidden{Msg: "导出文件里的应用你都没有编辑权限，不能导入"}
}

func (im *importer) add(a ImportAction) *ImportAction {
	im.rep.Actions = append(im.rep.Actions, a)
	im.rep.Summary[a.Action]++
	return &im.rep.Actions[len(im.rep.Actions)-1]
}

func (im *importer) fail(a ImportAction, err error) {
	a.Action = "error"
	a.Detail = errText(err)
	im.add(a)
}

// errText turns a service error into words for the report.
func errText(err error) string {
	var br *BadRequest
	var ce *ConflictError
	var ge *GateError
	var fe *ForbiddenError
	switch {
	case errors.As(err, &ge):
		return ge.Gate.Message
	case errors.As(err, &br):
		msg := br.Msg
		for i, is := range br.Issues {
			if i == 3 {
				msg += fmt.Sprintf("；等 %d 处", len(br.Issues))
				break
			}
			if is.Path != "" {
				msg += "；" + is.Path + ": " + is.Message
			} else {
				msg += "；" + is.Message
			}
		}
		return msg
	case errors.As(err, &ce):
		return ce.Msg
	case errors.As(err, &fe):
		return fe.Msg
	case err == ErrForbidden:
		return "没有权限"
	case err == ErrNotFound:
		return "不存在"
	}
	return err.Error()
}

// decide applies the conflict strategy to something that differs.
// It reports whether to go ahead.
func (im *importer) decide(a *ImportAction, what string) bool {
	switch im.opt.Conflict {
	case ConflictOverwrite:
		a.Action = "update"
		a.Detail = what + "，按 overwrite 覆盖"
		return true
	case ConflictFail:
		a.Action = "conflict"
		a.Detail = what
		return false
	}
	a.Action = "skip"
	a.Detail = what + "，按 skip 保留目标实例的内容"
	return false
}

func (im *importer) run(apply bool) *ImportReport {
	im.apply = apply
	im.rep = &ImportReport{DryRun: !apply, Conflict: im.opt.Conflict, Publish: im.opt.Publish, Warnings: append([]string{}, im.warn...),
		Summary: map[string]int{}, Actions: []ImportAction{}}
	im.newApp, im.appOK, im.envOK = map[string]bool{}, map[string]bool{}, map[string]bool{}
	im.nsOK, im.nsPublic, im.clOK = map[string]string{}, map[string]bool{}, map[string]bool{}
	im.importEnvs()
	for _, a := range im.apps {
		im.importApp(a)
	}
	// public namespaces first, so associations can find them
	for pass := 0; pass < 3; pass++ {
		for _, a := range im.apps {
			if !im.appOK[a.ID] {
				continue
			}
			for _, n := range a.Namespaces {
				switch {
				case pass == 0 && n.LinkApp == "" && n.Public,
					pass == 1 && n.LinkApp == "" && !n.Public,
					pass == 2 && n.LinkApp != "":
					im.importNamespace(a, n)
				}
			}
		}
	}
	for _, a := range im.apps {
		if !im.appOK[a.ID] {
			continue
		}
		for _, e := range a.Envs {
			if !im.envOK[im.dst(e.Name)] || !im.inEnvs(e.Name) {
				continue
			}
			for _, c := range e.Clusters {
				im.importCluster(a.ID, im.dst(e.Name), c.Name)
			}
		}
		if !im.opt.SkipMembers {
			im.importMembers(a)
		}
		if !im.opt.SkipPolicies {
			for _, e := range a.Envs {
				if e.ReleasePolicy != nil && im.envOK[im.dst(e.Name)] && im.inEnvs(e.Name) {
					im.importPolicy(a.ID, e.Name, e.ReleasePolicy)
				}
			}
		}
	}
	// configuration: owners of public namespaces before the apps that
	// associate them, so a published association sees its public layer
	nsInfo := map[string]BundleNamespace{}
	for _, a := range im.apps {
		for _, n := range a.Namespaces {
			nsInfo[a.ID+"/"+n.Name] = n
		}
	}
	for pass := 0; pass < 2; pass++ {
		for _, a := range im.apps {
			if !im.appOK[a.ID] {
				continue
			}
			for _, e := range a.Envs {
				if !im.inEnvs(e.Name) {
					continue
				}
				for _, c := range e.Clusters {
					for _, cfg := range c.Namespaces {
						isLink := nsInfo[a.ID+"/"+cfg.Namespace].LinkApp != ""
						if (pass == 0) == isLink {
							continue
						}
						im.importConfig(a.ID, e.Name, c.Name, cfg)
					}
				}
			}
		}
	}
	im.rep.OK = im.rep.Summary["error"] == 0 && im.rep.Summary["conflict"] == 0
	return im.rep
}

func (im *importer) inEnvs(src string) bool {
	for _, e := range im.envs {
		if e.Name == src {
			return true
		}
	}
	return false
}

func (im *importer) importEnvs() {
	have, err := im.s.Envs()
	if err != nil {
		im.fail(ImportAction{Kind: "env", Target: "*"}, err)
		return
	}
	cur := map[string]Env{}
	for _, e := range have {
		cur[e.Name] = e
	}
	for _, e := range im.envs {
		d := im.dst(e.Name)
		a := ImportAction{Kind: "env", Target: d}
		if e.Name != d {
			a.Detail = "导出文件里的 " + e.Name
		}
		if c, ok := cur[d]; ok {
			a.Action = "unchanged"
			if c.Protected != e.Protected {
				a.Detail = strings.TrimPrefix(a.Detail+"；保护设置和导出文件不同，保持目标实例的设置", "；")
			}
			im.add(a)
			im.envOK[d] = true
			continue
		}
		a.Action = "create"
		if !im.p.Admin {
			im.fail(a, &ForbiddenError{Msg: "目标实例没有环境 " + d + "，需要管理员先创建，或用管理员账号导入"})
			continue
		}
		if im.apply {
			if err := im.s.CreateEnv(im.p, Env{Name: d, Description: e.Description, Protected: e.Protected}); err != nil {
				im.fail(a, err)
				continue
			}
			a.Result = "已创建"
		}
		im.add(a)
		im.envOK[d] = true
	}
}

func (im *importer) appExists(id string) (bool, error) {
	var n int
	err := im.s.DB.QueryRow(`SELECT COUNT(*) FROM apps WHERE id = ?`, id).Scan(&n)
	return n > 0, err
}

func (im *importer) importApp(ba BundleApp) {
	a := ImportAction{Kind: "app", Target: ba.ID}
	exists, err := im.appExists(ba.ID)
	if err != nil {
		im.fail(a, err)
		return
	}
	if !exists {
		a.Action = "create"
		if im.p.TokenApp != "" {
			im.fail(a, &ForbiddenError{Msg: "应用令牌不能创建应用，请用用户账号导入"})
			return
		}
		if im.apply {
			if _, err := im.s.CreateApp(im.p, App{ID: ba.ID, Name: ba.Name, Description: ba.Description, ClientAuthMode: ba.ClientAuthMode}); err != nil {
				im.fail(a, err)
				return
			}
			a.Result = "已创建"
		}
		im.add(a)
		im.newApp[ba.ID], im.appOK[ba.ID] = true, true
		return
	}
	role := im.s.RoleOf(im.p, ba.ID)
	if role == "" {
		im.fail(a, &ForbiddenError{Msg: "目标实例已有应用 " + ba.ID + "，但你不是它的成员"})
		return
	}
	im.appOK[ba.ID] = true
	var name, desc string
	var mode int
	if err := im.s.DB.QueryRow(`SELECT name, description, client_auth FROM apps WHERE id = ?`, ba.ID).Scan(&name, &desc, &mode); err != nil {
		im.fail(a, err)
		return
	}
	var notes []string
	if authFromDB(mode) != ba.ClientAuthMode {
		notes = append(notes, "客户端鉴权模式保持目标实例的 "+authFromDB(mode))
	}
	if name == ba.Name && desc == ba.Description {
		a.Action = "unchanged"
		a.Detail = strings.Join(notes, "；")
		im.add(a)
		return
	}
	if !im.decide(&a, "应用名称或描述不同") {
		im.add(a)
		return
	}
	if role != RoleOwner {
		im.fail(a, &ForbiddenError{Msg: "修改应用信息需要负责人权限"})
		return
	}
	if im.apply {
		if err := im.s.UpdateApp(im.p, App{ID: ba.ID, Name: ba.Name, Description: ba.Description}); err != nil {
			im.fail(a, err)
			return
		}
		a.Result = "已更新"
	}
	im.add(a)
}

// canOwn says whether p may change the app's structure (namespaces,
// clusters, members, windows).
func (im *importer) canOwn(app string) bool {
	return im.newApp[app] || im.s.RoleOf(im.p, app) == RoleOwner
}

func (im *importer) importNamespace(ba BundleApp, n BundleNamespace) {
	key := ba.ID + "/" + n.Name
	a := ImportAction{Kind: "namespace", Target: key}
	if n.LinkApp != "" {
		a.Detail = "关联 " + n.LinkApp + "/" + n.Name
	}
	cur, err := im.s.namespace(ba.ID, n.Name)
	if err != nil && err != ErrNotFound {
		im.fail(a, err)
		return
	}
	if cur == nil && im.newApp[ba.ID] && !im.apply && n.Name == "application" {
		// CreateApp adds a default "application" namespace
		cur = &Namespace{App: ba.ID, Name: "application", Format: formats.Properties, Description: "默认命名空间"}
	}
	if cur == nil {
		a.Action = "create"
		if !im.canOwn(ba.ID) {
			im.fail(a, &ForbiddenError{Msg: "新建命名空间需要应用负责人权限"})
			return
		}
		if n.LinkApp != "" {
			if !im.nsPublic[n.LinkApp+"/"+n.Name] {
				pub, err := im.s.namespace(n.LinkApp, n.Name)
				if err != nil || !pub.Public {
					im.fail(a, &BadRequest{Msg: "目标实例没有公共命名空间 " + n.LinkApp + "/" + n.Name + "，请一起导入应用 " + n.LinkApp})
					return
				}
			}
			if im.apply {
				if _, err := im.s.LinkNamespace(im.p, ba.ID, LinkInput{App: n.LinkApp, Namespace: n.Name, Description: n.Description}); err != nil {
					im.fail(a, err)
					return
				}
			}
		} else if im.apply {
			if err := im.s.CreateNamespace(im.p, Namespace{App: ba.ID, Name: n.Name, Format: n.Format, Description: n.Description,
				Schema: n.Schema, RequireApproval: n.RequireApproval, Public: n.Public}); err != nil {
				im.fail(a, err)
				return
			}
		} else if n.Public {
			if err := im.s.checkPublicName(im.s.DB, ba.ID, n.Name); err != nil {
				im.fail(a, err)
				return
			}
		}
		if im.apply {
			a.Result = "已创建"
		}
		im.add(a)
		im.nsOK[key], im.nsPublic[key] = n.Format, n.Public
		return
	}
	if cur.Format != n.Format {
		im.fail(a, &ConflictError{Msg: fmt.Sprintf("目标实例的命名空间格式是 %s，导出文件里是 %s，格式不能修改", cur.Format, n.Format)})
		return
	}
	if cur.LinkApp != n.LinkApp {
		im.fail(a, &ConflictError{Msg: "目标实例里这个命名空间的关联关系和导出文件不同"})
		return
	}
	im.nsOK[key], im.nsPublic[key] = cur.Format, cur.Public
	if n.LinkApp != "" {
		a.Action = "unchanged"
		im.add(a)
		return
	}
	// never loosen approval through an import
	want := Namespace{App: ba.ID, Name: n.Name, Description: n.Description, Schema: n.Schema, RequireApproval: n.RequireApproval || cur.RequireApproval, Public: n.Public}
	var notes []string
	if cur.RequireApproval && !n.RequireApproval {
		notes = append(notes, "目标实例要求发布审批，保持要求")
	}
	if cur.Public && !n.Public {
		// turning a public namespace private would break apps associating it
		want.Public = true
		notes = append(notes, "目标实例里是公共命名空间，保持公共")
	}
	if cur.Description == want.Description && cur.Schema == want.Schema && cur.RequireApproval == want.RequireApproval && cur.Public == want.Public {
		a.Action = "unchanged"
		a.Detail = strings.Join(notes, "；")
		im.add(a)
		return
	}
	if im.newApp[ba.ID] {
		// the app's default namespace, just created by this import
		a.Action = "update"
	} else if !im.decide(&a, "命名空间设置（描述、Schema、审批或公共）不同") {
		im.add(a)
		return
	}
	if len(notes) > 0 {
		a.Detail = strings.TrimPrefix(a.Detail+"；"+strings.Join(notes, "；"), "；")
	}
	if !im.canOwn(ba.ID) {
		im.fail(a, &ForbiddenError{Msg: "修改命名空间需要应用负责人权限"})
		return
	}
	if want.Public && !cur.Public && !im.apply {
		if err := im.s.checkPublicName(im.s.DB, ba.ID, n.Name); err != nil {
			im.fail(a, err)
			return
		}
	}
	if im.apply {
		if err := im.s.UpdateNamespace(im.p, want); err != nil {
			im.fail(a, err)
			return
		}
		a.Result = "已更新"
	}
	im.nsPublic[key] = want.Public
	im.add(a)
}

func (im *importer) importCluster(app, env, name string) {
	key := app + "/" + env + "/" + name
	var n int
	if err := im.s.DB.QueryRow(`SELECT COUNT(*) FROM clusters WHERE app_id = ? AND env = ? AND name = ?`, app, env, name).Scan(&n); err != nil {
		im.fail(ImportAction{Kind: "cluster", Target: key}, err)
		return
	}
	if n > 0 || (name == "default" && !im.apply) {
		// every app has a default cluster in every environment
		im.clOK[key] = true
		return
	}
	a := ImportAction{Kind: "cluster", Target: key, Action: "create"}
	if !im.canOwn(app) {
		im.fail(a, &ForbiddenError{Msg: "新建集群需要应用负责人权限"})
		return
	}
	if im.apply {
		if err := im.s.CreateCluster(im.p, app, env, name); err != nil {
			im.fail(a, err)
			return
		}
		a.Result = "已创建"
	}
	im.add(a)
	im.clOK[key] = true
}

func (im *importer) importMembers(ba BundleApp) {
	cur := map[string]string{}
	curEnv := map[string]map[string]string{}
	if !im.newApp[ba.ID] || im.apply {
		rows, err := im.s.DB.Query(`SELECT username, role FROM app_members WHERE app_id = ?`, ba.ID)
		if err != nil {
			im.fail(ImportAction{Kind: "member", Target: ba.ID}, err)
			return
		}
		for rows.Next() {
			var u, r string
			_ = rows.Scan(&u, &r)
			cur[u] = r
		}
		rows.Close()
		rows, err = im.s.DB.Query(`SELECT username, env, role FROM app_env_members WHERE app_id = ?`, ba.ID)
		if err != nil {
			im.fail(ImportAction{Kind: "member", Target: ba.ID}, err)
			return
		}
		for rows.Next() {
			var u, e, r string
			_ = rows.Scan(&u, &e, &r)
			if curEnv[u] == nil {
				curEnv[u] = map[string]string{}
			}
			curEnv[u][e] = r
		}
		rows.Close()
	}
	if im.newApp[ba.ID] && !im.apply && im.p.TokenApp == "" {
		cur[im.p.User] = RoleOwner
	}
	for _, m := range ba.Members {
		a := ImportAction{Kind: "member", Target: ba.ID + "/" + m.Username}
		if m.Username == im.p.User {
			// keep the importer's own role: lowering it could lock them out
			continue
		}
		var n int
		_ = im.s.DB.QueryRow(`SELECT COUNT(*) FROM users WHERE username = ? AND deleted_at = ''`, m.Username).Scan(&n)
		if n == 0 {
			a.Action, a.Detail = "skip", "目标实例没有这个用户"
			im.add(a)
			continue
		}
		have := cur[m.Username]
		roleOK := true
		switch {
		case have == m.Role:
			a.Action = "unchanged"
		case have == "":
			a.Action = "create"
			a.Detail = "角色 " + m.Role
		default:
			roleOK = im.decide(&a, "目标实例里的角色是 "+have+"，导出文件里是 "+m.Role)
		}
		var envSets [][2]string
		if m.Role != RoleOwner {
			for src, r := range m.EnvRoles {
				d := im.dst(src)
				if !im.inEnvs(src) || !im.envOK[d] {
					continue
				}
				if curEnv[m.Username][d] == r {
					continue
				}
				if curEnv[m.Username][d] != "" && im.opt.Conflict != ConflictOverwrite {
					continue
				}
				envSets = append(envSets, [2]string{d, r})
			}
			sort.Slice(envSets, func(i, j int) bool { return envSets[i][0] < envSets[j][0] })
		}
		if a.Action == "unchanged" && len(envSets) > 0 {
			a.Action = "update"
		}
		for _, es := range envSets {
			a.Detail = strings.TrimPrefix(a.Detail+"；"+es[0]+" 环境 "+es[1], "；")
		}
		if a.Action == "unchanged" || a.Action == "skip" || a.Action == "conflict" {
			im.add(a)
			continue
		}
		if !im.canOwn(ba.ID) || im.p.TokenApp != "" {
			im.fail(a, &ForbiddenError{Msg: "管理成员需要应用负责人权限"})
			continue
		}
		if im.apply {
			if roleOK && have != m.Role {
				if err := im.s.SetMember(im.p, ba.ID, m.Username, m.Role); err != nil {
					im.fail(a, err)
					continue
				}
			}
			failed := false
			for _, es := range envSets {
				if err := im.s.SetEnvMember(im.p, ba.ID, es[0], m.Username, es[1]); err != nil {
					im.fail(a, err)
					failed = true
					break
				}
			}
			if failed {
				continue
			}
			a.Result = "已设置"
		}
		im.add(a)
	}
}

func (im *importer) importPolicy(app, srcEnv string, bp *BundlePolicy) {
	env := im.dst(srcEnv)
	a := ImportAction{Kind: "policy", Target: app + "/" + env}
	cur, err := im.s.policy(app, env)
	if err != nil {
		im.fail(a, err)
		return
	}
	wb, _ := json.Marshal(bp.Windows)
	cb, _ := json.Marshal(cur.Windows)
	switch {
	case cur.TZ == bp.TZ && string(wb) == string(cb):
		a.Action = "unchanged"
		im.add(a)
		return
	case len(cur.Windows) == 0:
		a.Action = "create"
		a.Detail = "发布窗口 " + bp.TZ
	default:
		if !im.decide(&a, "发布窗口不同") {
			im.add(a)
			return
		}
	}
	if !im.canOwn(app) || im.p.TokenApp != "" {
		im.fail(a, &ForbiddenError{Msg: "设置发布窗口需要应用负责人权限"})
		return
	}
	if im.apply {
		if _, err := im.s.SetReleasePolicy(im.p, app, env, ReleasePolicy{TZ: bp.TZ, Windows: bp.Windows}); err != nil {
			im.fail(a, err)
			return
		}
		a.Result = "已设置"
	}
	im.add(a)
}

// wantItem is a key with its value resolved for the target.
type wantItem struct {
	Value   string
	Comment string
	Secret  bool
}

func (im *importer) resolveItems(sc, src Scope, items []BundleItem, curPlain map[string]string, curSecret map[string]bool) (map[string]wantItem, []string, error) {
	out := make(map[string]wantItem, len(items))
	var missing []string
	for _, it := range items {
		w := wantItem{Comment: it.Comment, Secret: it.Secret}
		switch {
		case !it.Secret && it.Value == nil:
			return nil, nil, fmt.Errorf("配置项 %s 缺少 value", it.Key)
		case !it.Secret:
			w.Value = *it.Value
		case it.Enc != "" && im.sl != nil:
			v, err := im.sl.open(sealAAD(src.App, src.Env, src.Cluster, src.NS, it.Key), it.Enc)
			if err != nil {
				return nil, nil, fmt.Errorf("敏感值 %s %s", it.Key, err)
			}
			w.Value = v
		default:
			if v, ok := curPlain[it.Key]; ok && curSecret[it.Key] {
				w.Value = v // keep the target's own secret
			} else {
				missing = append(missing, it.Key)
			}
		}
		out[it.Key] = w
	}
	sort.Strings(missing)
	return out, missing, nil
}

// compareItems lists added, changed (value or secret flag) and removed
// keys from cur to want, and whether only comments differ.
func compareItems(cur map[string]wantItem, want map[string]wantItem) (added, changed, removed []string, comments bool) {
	for k, w := range want {
		c, ok := cur[k]
		switch {
		case !ok:
			added = append(added, k)
		case c.Value != w.Value || c.Secret != w.Secret:
			changed = append(changed, k)
		case c.Comment != w.Comment:
			comments = true
		}
	}
	for k := range cur {
		if _, ok := want[k]; !ok {
			removed = append(removed, k)
		}
	}
	sort.Strings(added)
	sort.Strings(changed)
	sort.Strings(removed)
	return
}

func (im *importer) importConfig(app, srcEnv, cluster string, cfg BundleConfig) {
	env := im.dst(srcEnv)
	sc := Scope{App: app, Env: env, Cluster: cluster, NS: cfg.Namespace}
	src := Scope{App: app, Env: srcEnv, Cluster: cluster, NS: cfg.Namespace}
	a := ImportAction{Kind: "config", Target: app + "/" + env + "/" + cluster + "/" + cfg.Namespace}
	format, nsOK := im.nsOK[app+"/"+cfg.Namespace]
	if !nsOK || !im.envOK[env] || !im.clOK[app+"/"+env+"/"+cluster] {
		a.Action, a.Detail = "skip", "前面的步骤没有完成（环境、集群或命名空间），跳过"
		im.add(a)
		return
	}
	if cfg.Release == nil && cfg.Draft == nil {
		return
	}
	// permission first: nothing of the target is read without it
	if !im.newApp[app] {
		if err := im.s.needIn(im.p, app, env, RoleEditor); err != nil {
			im.fail(a, &ForbiddenError{Msg: "需要 " + env + " 环境的编辑权限"})
			return
		}
		if err := im.s.needEnv(im.p, env); err != nil {
			im.fail(a, &ForbiddenError{Msg: "这个令牌只能访问别的环境"})
			return
		}
	}
	cur := map[string]wantItem{}
	curPlain, curSecret := map[string]string{}, map[string]bool{}
	var head *Release
	headItems := map[string]wantItem{}
	if !(im.newApp[app] && !im.apply) {
		items, err := im.s.draftItems(im.s.DB, sc)
		if err != nil {
			im.fail(a, err)
			return
		}
		for _, it := range items {
			pv, err := im.s.openStored(it.Value, it.Secret)
			if err != nil {
				im.fail(a, err)
				return
			}
			cur[it.Key] = wantItem{Value: pv, Comment: it.Comment, Secret: it.Secret}
			curPlain[it.Key], curSecret[it.Key] = pv, it.Secret
		}
		if head, err = im.s.headRelease(im.s.DB, sc); err != nil {
			im.fail(a, err)
			return
		}
		if head != nil {
			hp, err := im.s.plainMap(head.Content, head.Secrets)
			if err != nil {
				im.fail(a, err)
				return
			}
			hs := toSet(head.Secrets)
			for k, v := range hp {
				headItems[k] = wantItem{Value: v, Secret: hs[k], Comment: cur[k].Comment}
			}
		}
	}
	// wantRel: what to release (publish runs only); wantFinal: what the
	// draft should hold at the end
	var relItems []BundleItem
	if im.opt.Publish && cfg.Release != nil {
		relItems = cfg.Release.Items
	}
	finalItems := cfg.Draft
	if finalItems == nil {
		finalItems = &cfg.Release.Items
	}
	for _, l := range [][]BundleItem{relItems, *finalItems} {
		if format != formats.Properties && len(l) > 1 {
			im.fail(a, &BadRequest{Msg: format + " 格式的命名空间只能有一项"})
			return
		}
	}
	wantFinal, missFinal, err := im.resolveItems(sc, src, *finalItems, curPlain, curSecret)
	if err != nil {
		im.fail(a, err)
		return
	}
	var wantRel map[string]wantItem
	var missRel []string
	if relItems != nil {
		if wantRel, missRel, err = im.resolveItems(sc, src, relItems, curPlain, curSecret); err != nil {
			im.fail(a, err)
			return
		}
	}
	a.MissingSecrets = missFinal
	for _, k := range missRel {
		if !contains(a.MissingSecrets, k) {
			a.MissingSecrets = append(a.MissingSecrets, k)
		}
	}
	sort.Strings(a.MissingSecrets)
	same := func(x, y map[string]wantItem) (bool, bool) {
		ad, ch, rm, com := compareItems(x, y)
		return len(ad)+len(ch)+len(rm) == 0, com
	}
	sameFinal, commentsOnly := same(cur, wantFinal)
	sameRel := false
	headOK := true
	if wantRel != nil {
		sameRel, _ = same(cur, wantRel)
		headOK, _ = same(headItems, wantRel)
		headOK = headOK && head != nil
	}
	empty := head == nil && len(cur) == 0
	switch {
	case empty:
		a.Action = "create"
	case sameFinal && headOK:
		a.Action = "unchanged"
		if commentsOnly {
			a.Action, a.Detail = "update", "只有备注不同"
		}
	case sameFinal || sameRel:
		// the draft already holds what the file has (an earlier import
		// into drafts): carry on and release it
		a.Action = "update"
		a.Detail = "草稿已是导出的内容，还没发布"
	default:
		what := "目标实例的配置和导出文件不同"
		if head != nil && len(cur) > 0 {
			if d, _ := same(headItems, cur); !d {
				what = "目标实例有未发布的草稿，内容和导出文件不同"
			}
		}
		if !im.decide(&a, what) {
			im.add(a)
			return
		}
	}
	a.Added, a.Changed, a.Removed, _ = compareItems(cur, wantFinal)
	doPublish := wantRel != nil && !headOK
	if doPublish && len(missRel) > 0 {
		doPublish = false
		a.Detail = strings.TrimPrefix(a.Detail+"；缺少敏感值，只写入草稿，补齐后再发布", "；")
	}
	finalAfter := false
	if doPublish {
		if d, _ := same(wantRel, wantFinal); !d {
			finalAfter = true
		}
	}
	a.Publish = doPublish
	if !im.apply {
		if finalAfter {
			a.Detail = strings.TrimPrefix(a.Detail+"；发布后再写入导出文件里的未发布草稿", "；")
		}
		im.add(a)
		return
	}
	replace := func(want map[string]wantItem) error {
		in := ReplaceItemsInput{Items: make([]ItemInput, 0, len(want))}
		keys := make([]string, 0, len(want))
		for k := range want {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			w := want[k]
			v := w.Value
			in.Items = append(in.Items, ItemInput{Key: k, Value: &v, Comment: w.Comment, Secret: w.Secret})
		}
		_, err := im.s.ReplaceItems(im.p, sc, in)
		return err
	}
	var results []string
	if !doPublish {
		if !sameFinal || commentsOnly {
			if err := replace(wantFinal); err != nil {
				im.fail(a, err)
				return
			}
			results = append(results, "已写入草稿")
		}
	} else {
		if d, com := same(cur, wantRel); !d || com {
			if err := replace(wantRel); err != nil {
				im.fail(a, err)
				return
			}
		}
		title := fmt.Sprintf("导入 v%d", cfg.Release.Version)
		comment := fmt.Sprintf("从导出文件导入（导出于 %s，源版本 v%d）", im.b.ExportedAt, cfg.Release.Version)
		res, err := im.s.Publish(im.p, sc, PublishInput{Title: title, Comment: comment})
		published := false
		switch {
		case err != nil:
			// a closed window, a freeze, an open request or an active gray:
			// the release waits in the draft for someone to publish
			results = append(results, "已写入草稿，未发布："+errText(err))
		case res.Release != nil:
			published = true
			results = append(results, fmt.Sprintf("已发布 v%d", res.Release.Version))
		case res.Request != nil:
			results = append(results, fmt.Sprintf("已提交发布申请 #%d，等待审批", res.Request.ID))
		case res.Schedule != nil:
			results = append(results, "已安排定时发布")
		}
		if finalAfter {
			if !published {
				results = append(results, "导出文件里的未发布草稿没有写入（要等这次发布出去）")
			} else if err := replace(wantFinal); err != nil {
				results = append(results, "未发布草稿没写入："+errText(err))
			} else {
				results = append(results, "已写入未发布草稿")
			}
		}
	}
	if len(results) == 0 {
		results = append(results, "没有改动")
	}
	a.Result = strings.Join(results, "，")
	im.add(a)
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// ExportFileName suggests a file name for an export.
func ExportFileName(b *Bundle) string {
	t, err := time.Parse(time.RFC3339Nano, b.ExportedAt)
	if err != nil {
		t = time.Now()
	}
	name := "dbollo-export"
	if len(b.Apps) == 1 {
		name += "-" + b.Apps[0].ID
	}
	return name + "-" + t.UTC().Format("20060102-150405") + ".json"
}

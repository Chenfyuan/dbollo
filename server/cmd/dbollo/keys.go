package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/Chenfyuan/dbollo/server/internal/core"
	"github.com/Chenfyuan/dbollo/server/internal/kms"
	"github.com/Chenfyuan/dbollo/server/internal/secure"
)

// storeFlags are the flags that locate the database and its keys, shared
// by the server and "dbollo keys".
type storeFlags struct {
	data, dsn, keyFile *string
	kmsURI, previous   *string
	recovery           *string
}

func addStoreFlags(fs *flag.FlagSet) *storeFlags {
	return &storeFlags{
		data:    fs.String("data", envOr("DBOLLO_DATA", "./data"), "data directory (SQLite database and local master key)"),
		dsn:     fs.String("db", envOr("DBOLLO_DB", ""), "database: empty for SQLite in -data, or mysql://user:pass@host:3306/db, postgres://user:pass@host:5432/db"),
		keyFile: fs.String("master-key-file", envOr("DBOLLO_MASTER_KEY_FILE", ""), "file holding the hex local master key (with MySQL/PostgreSQL and no -kms, this or DBOLLO_MASTER_KEY is required)"),
		kmsURI: fs.String("kms", envOr("DBOLLO_KMS", ""), "key encryption key instead of a local master key: vault-transit://KEY?mount=transit, vault-kv://PATH?mount=secret&field=key, "+
			"awskms://KEY-ID-OR-ARN-OR-alias/NAME?region=R (Vault reads VAULT_ADDR, VAULT_TOKEN...; AWS the default credential chain)"),
		previous: fs.String("previous-kms", envOr("DBOLLO_PREVIOUS_KMS", ""), "comma separated older key encryption keys, only to unwrap while moving to a new one: file:///path, env://VAR, vault-..., awskms://..., rsa-private:///path"),
		recovery: fs.String("recovery-public-key", envOr("DBOLLO_RECOVERY_PUBLIC_KEY", ""), "comma separated RSA public key files (PEM): every data key is also wrapped with them, so the private key can recover the data if the primary key is lost"),
	}
}

func (s *storeFlags) clustered() bool {
	d := *s.dsn
	return strings.HasPrefix(d, "mysql://") || strings.HasPrefix(d, "postgres://") || strings.HasPrefix(d, "postgresql://")
}

// localKey finds the local master key as versions before 1.3 did. create
// allows making data/master.key on a single node.
func (s *storeFlags) localKey(create bool) ([]byte, string, error) {
	switch {
	case *s.keyFile != "":
		k, err := secure.LoadKeyFile(*s.keyFile)
		return k, "file " + *s.keyFile, err
	case strings.TrimSpace(os.Getenv("DBOLLO_MASTER_KEY")) != "":
		k, err := secure.ParseHexKey(os.Getenv("DBOLLO_MASTER_KEY"), "DBOLLO_MASTER_KEY")
		return k, "DBOLLO_MASTER_KEY", err
	}
	path := filepath.Join(*s.data, "master.key")
	if _, err := os.Stat(path); err == nil && !s.clustered() {
		k, err := secure.LoadKeyFile(path)
		return k, "file " + path, err
	}
	if !create {
		return nil, "", nil
	}
	if s.clustered() {
		// replicas must share one key, so never generate one per node
		return nil, "", errors.New("with MySQL or PostgreSQL every replica needs the same key: set -kms (Vault or AWS KMS), or DBOLLO_MASTER_KEY (64 hex characters) or -master-key-file")
	}
	if err := os.MkdirAll(*s.data, 0o700); err != nil {
		return nil, "", err
	}
	k, err := secure.LoadOrCreateKey(*s.data)
	return k, "file " + path, err
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func (s *storeFlags) keyringOptions(ctx context.Context) (core.KeyringOptions, error) {
	var opt core.KeyringOptions
	if *s.kmsURI == "" {
		k, desc, err := s.localKey(true)
		if err != nil {
			return opt, err
		}
		opt.Primary, opt.Legacy = kms.NewLocal(k, desc), k
	} else {
		p, err := kms.Open(ctx, *s.kmsURI)
		if err != nil {
			return opt, err
		}
		if _, ok := p.(*kms.RSA); ok {
			return opt, errors.New("-kms cannot be an RSA recovery key; use it with -recovery-public-key or -previous-kms")
		}
		opt.Primary = p
		// a local master key still configured is the one to import (upgrade)
		// or to unwrap the wraps made before the move to -kms
		k, desc, err := s.localKey(false)
		if err != nil {
			return opt, err
		}
		if k != nil {
			opt.Previous = append(opt.Previous, kms.NewLocal(k, desc))
			opt.Legacy = k
		}
	}
	for _, u := range splitList(*s.previous) {
		p, err := kms.Open(ctx, u)
		if err != nil {
			return opt, fmt.Errorf("-previous-kms %s: %w", u, err)
		}
		opt.Previous = append(opt.Previous, p)
		if l, ok := p.(*kms.Local); ok && opt.Legacy == nil {
			opt.Legacy = l.Key()
		}
	}
	for _, f := range splitList(*s.recovery) {
		r, err := kms.LoadRSAPublic(f)
		if err != nil {
			return opt, fmt.Errorf("-recovery-public-key: %w", err)
		}
		opt.Recovery = append(opt.Recovery, r)
	}
	if v := os.Getenv("DBOLLO_KEY_REFRESH"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return opt, fmt.Errorf("DBOLLO_KEY_REFRESH: %w", err)
		}
		opt.Refresh = d
	}
	return opt, nil
}

// open opens the database and its keyring.
func (s *storeFlags) open(ctx context.Context) (*core.DB, *core.Keyring, string, error) {
	opt, err := s.keyringOptions(ctx)
	if err != nil {
		return nil, nil, "", err
	}
	return s.openWith(ctx, opt)
}

// openWith is open with keyring options already resolved, so the server can
// retry it while the database is unreachable.
func (s *storeFlags) openWith(ctx context.Context, opt core.KeyringOptions) (*core.DB, *core.Keyring, string, error) {
	where := *s.dsn
	if where == "" {
		if err := os.MkdirAll(*s.data, 0o700); err != nil {
			return nil, nil, "", err
		}
		where = filepath.Join(*s.data, "dbollo.db")
	}
	db, err := core.Open(where)
	if err != nil {
		return nil, nil, "", fmt.Errorf("database %s: %v", core.RedactDSN(where), err)
	}
	ring, err := core.OpenKeyring(ctx, db, opt)
	if err != nil {
		db.Close()
		return nil, nil, "", fmt.Errorf("keyring: %w", err)
	}
	return db, ring, where, nil
}

const keysUsage = `Usage: dbollo keys COMMAND [flags]

Manage the keys that encrypt secret configuration values. Every command
takes the same -db, -data, -master-key-file, -kms, -previous-kms and
-recovery-public-key flags (or DBOLLO_* variables) as the server, and can run
while the servers are up.

Commands:
  status            show data keys, what wraps them and the re-encryption progress
                    (-count also counts the values sealed with each key; -json)
  rotate            create a new data key; running servers re-encrypt in the
                    background (-wait re-encrypts here instead and waits for it)
  reencrypt         run or resume a pending re-encryption here, in the foreground
  rewrap            wrap every data key with the current -kms and recovery keys
                    (after changing -kms, or rotating the Vault Transit key)
  prune-wraps -yes  delete wraps under keys that are no longer configured
  destroy -version N -yes
                    delete a retired data key once nothing is sealed with it
  gen-recovery-key -out recovery.pem -pub recovery.pub.pem
                    create an RSA-4096 recovery key pair (keep the private key offline)
`

func runKeys(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Fprint(stdout, keysUsage)
		return 0
	}
	cmd := args[0]
	fs := flag.NewFlagSet("dbollo keys "+cmd, flag.ContinueOnError)
	fs.SetOutput(stderr)
	st := addStoreFlags(fs)
	count := fs.Bool("count", false, "status: count the values sealed with each data key (scans the database)")
	asJSON := fs.Bool("json", false, "status: print JSON")
	wait := fs.Bool("wait", false, "rotate: re-encrypt here and wait until done")
	yes := fs.Bool("yes", false, "confirm a destructive command")
	ver := fs.Int("version", -1, "destroy: the data key version")
	out := fs.String("out", "recovery.pem", "gen-recovery-key: private key file")
	pub := fs.String("pub", "recovery.pub.pem", "gen-recovery-key: public key file")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	fail := func(err error) int {
		fmt.Fprintln(stderr, "dbollo keys "+cmd+":", err)
		return 1
	}
	if cmd == "gen-recovery-key" {
		r, err := kms.GenerateRSA(*out, *pub)
		if err != nil {
			return fail(err)
		}
		fmt.Fprintf(stdout, "Recovery key %s\n  private key: %s  (keep it offline; it can decrypt every secret)\n  public key:  %s  (give it to the servers: -recovery-public-key %s)\n", r.ID(), *out, *pub, *pub)
		return 0
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	db, ring, _, err := st.open(ctx)
	if err != nil {
		return fail(err)
	}
	defer db.Close()
	holder := "cli-" + hostname() + "-" + fmt.Sprint(os.Getpid())
	switch cmd {
	case "status":
		s, err := ring.Status(ctx, *count)
		if err != nil {
			return fail(err)
		}
		if *asJSON {
			enc := json.NewEncoder(stdout)
			enc.SetIndent("", "  ")
			_ = enc.Encode(s)
			return 0
		}
		printStatus(stdout, s)
	case "rotate":
		v, err := ring.Rotate(ctx)
		if err != nil {
			return fail(err)
		}
		fmt.Fprintf(stdout, "Data key %d is now active. The previous key still decrypts until it is destroyed.\n", v)
		if !*wait {
			fmt.Fprintln(stdout, "Running servers re-encrypt existing values in the background; follow it with: dbollo keys status")
			return 0
		}
		fallthrough
	case "reencrypt":
		for {
			j, err := ring.RunReencrypt(ctx, holder, true)
			if errors.Is(err, core.ErrReencryptBusy) {
				fmt.Fprintln(stdout, "A server is re-encrypting; waiting for it to finish...")
				select {
				case <-ctx.Done():
					return fail(ctx.Err())
				case <-time.After(5 * time.Second):
				}
				continue
			}
			if err != nil {
				return fail(err)
			}
			if j == nil {
				fmt.Fprintln(stdout, "Nothing to re-encrypt (no rotation yet).")
				return 0
			}
			fmt.Fprintf(stdout, "Re-encryption with data key %d: %s, %d scanned, %d resealed, %d skipped on concurrent edits, %d failed.\n",
				j.Target, j.Phase, j.Scanned, j.Resealed, j.Conflicts, j.Failed)
			for _, e := range j.Errors {
				fmt.Fprintln(stdout, "  error:", e)
			}
			if j.Failed > 0 || len(j.Remaining) > 0 {
				return 1
			}
			return 0
		}
	case "rewrap":
		added, err := ring.Rewrap(ctx)
		for _, a := range added {
			fmt.Fprintln(stdout, "wrapped", a)
		}
		if err != nil {
			return fail(err)
		}
		if len(added) == 0 {
			fmt.Fprintln(stdout, "Every data key is already wrapped by the primary and recovery keys.")
		}
	case "prune-wraps":
		if !*yes {
			return fail(errors.New("deletes wraps under keys that are no longer configured; check dbollo keys status, then add -yes"))
		}
		gone, err := ring.PruneWraps(ctx)
		for _, g := range gone {
			fmt.Fprintln(stdout, "deleted", g)
		}
		if err != nil {
			return fail(err)
		}
		if len(gone) == 0 {
			fmt.Fprintln(stdout, "Nothing to prune.")
		}
	case "destroy":
		if *ver < 0 {
			return fail(errors.New("-version is required"))
		}
		if !*yes {
			return fail(fmt.Errorf("destroying data key %d cannot be undone; add -yes", *ver))
		}
		if err := ring.Destroy(ctx, uint32(*ver)); err != nil {
			return fail(err)
		}
		fmt.Fprintf(stdout, "Data key %d destroyed.\n", *ver)
	default:
		fmt.Fprint(stderr, keysUsage)
		return 2
	}
	return 0
}

func hostname() string {
	h, _ := os.Hostname()
	if h == "" {
		return "host"
	}
	return h
}

func fmtMS(ms int64) string {
	if ms == 0 {
		return "-"
	}
	return time.UnixMilli(ms).Local().Format("2006-01-02 15:04:05")
}

func printStatus(w io.Writer, s *core.KeyStatus) {
	fmt.Fprintf(w, "Primary key: %s\n", s.Primary)
	for _, r := range s.Recovery {
		fmt.Fprintf(w, "Recovery key: %s\n", r)
	}
	fmt.Fprintf(w, "Active data key: %d\n\n", s.Active)
	tw := tabwriter.NewWriter(w, 2, 4, 2, ' ', 0)
	head := "VERSION\tSTATE\tCREATED\tRETIRED\tWRAPPED BY"
	if s.CountedRef {
		head += "\tVALUES"
	}
	fmt.Fprintln(tw, head)
	keys := append([]core.KeyInfo(nil), s.Keys...)
	sort.Slice(keys, func(i, j int) bool { return keys[i].Version > keys[j].Version })
	for _, k := range keys {
		line := fmt.Sprintf("%d\t%s\t%s\t%s\t%s", k.Version, k.State, fmtMS(k.CreatedAt), fmtMS(k.RetiredAt), strings.Join(k.WrappedBy, ", "))
		if s.CountedRef && k.Values != nil {
			line += fmt.Sprintf("\t%d", *k.Values)
		}
		fmt.Fprintln(tw, line)
	}
	tw.Flush()
	if j := s.Reencrypt; j != nil {
		fmt.Fprintf(w, "\nRe-encryption to data key %d: %s", j.Target, j.Phase)
		if j.Holder != "" {
			fmt.Fprintf(w, " (running on %s)", j.Holder)
		}
		fmt.Fprintf(w, ", %d scanned, %d resealed, %d skipped, %d failed, updated %s\n", j.Scanned, j.Resealed, j.Conflicts, j.Failed, fmtMS(j.UpdatedAt))
		for _, e := range j.Errors {
			fmt.Fprintln(w, "  error:", e)
		}
	}
	if s.Plaintext != nil && *s.Plaintext > 0 {
		fmt.Fprintf(w, "\n%d secret items are stored unsealed.\n", *s.Plaintext)
	}
	for _, x := range s.Warnings {
		fmt.Fprintln(w, "\nwarning:", x)
	}
}

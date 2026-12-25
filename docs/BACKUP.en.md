# Export and import (logical backup)

[中文](BACKUP.md)

A database backup restores the whole Dbollo to a point in time, which is the wrong tool when:

- **one app was deleted by mistake**: you want that app back without rolling every other app back too;
- **moving to a new cluster**: another database (SQLite to PostgreSQL, say), another master key, or only some of the apps;
- **disaster recovery**: keeping configuration that another instance can import directly.

`dbollo export` writes apps, or some of their environments, to one JSON file, and `dbollo import` loads it into the same or another Dbollo. The console and the Open API do the same. Keep taking database backups as well; the two complement each other.

## What is exported

| Exported | Not exported |
| --- | --- |
| App name, description, client auth mode | Users, passwords, sessions |
| Namespaces: format, description, schema, approval, public, associations | Access tokens (shown once when created; they should not leave the instance) |
| The **current release** of every namespace in every environment and cluster, with item comments | Release history (only the latest release), gray releases, change requests, schedules |
| Optionally the unpublished drafts (`--drafts`) | Webhooks (they carry signing secrets) and deliveries |
| App members and environment grants | Freezes (time-bound, part of their moment) |
| Release windows | Audit log, data keys and master keys |
| The keys and the secret flag of secret items; their values are **left out** by default, or exported sealed with a passphrase | |

## Secret values

An export must work between instances whose master keys differ, so it never contains values encrypted with this instance's data keys. Two choices:

- **Default: values left out.** The file has the key and the secret flag only. On import, a key the target already has keeps the target's value; a key it lacks is written to the draft with an empty value, that namespace is **not published**, and the report lists the missing keys so someone can fill them in and publish.
- **Sealed with a passphrase.** Give a passphrase of at least 12 characters (`DBOLLO_EXPORT_PASSPHRASE` or `--passphrase-file`). Each secret value is encrypted with AES-256-GCM under a key derived from it with scrypt (N=32768, r=8, p=1); the associated data binds the value to its app, environment, cluster, namespace and key, so it does not open anywhere else. A check value lets an import refuse a wrong passphrase before writing anything. The target encrypts the values again with its own data key. Dbollo never stores the passphrase: lose it and the values are gone. An import only accepts these parameters, the ones Dbollo writes (a file with other ones is refused), and derives the key only for someone who could write at least one app of the file; at most two derivations run at once.

There is no plain-text export of secrets. Exporting secret values needs editor in that environment, like revealing one in the console; viewers and read-only tokens can export only files without them.

Ordinary configuration in the file is plain text. Treat the file like a database backup: restrict access (the command line writes it with mode 0600) and keep it out of repositories and chats.

## Export

**Console**: app settings → "Backup & migration": pick environments, drafts and whether to seal secret values, then Export downloads the file.

**Command line** (goes through Dbollo's API, with the same permissions as the console):

```bash
export DBOLLO_SERVER=http://dbollo:8080
export DBOLLO_USER=admin DBOLLO_PASSWORD=...           # or DBOLLO_TOKEN=an app's Open API token
export DBOLLO_EXPORT_PASSPHRASE='a long passphrase'    # unset: secret values are left out

dbollo export -o all.json                              # every app you can see, every environment
dbollo export --app order,pay --env PRO -o pro.json    # some apps and environments
dbollo export --app order --drafts -o order.json       # with unpublished drafts
```

**Open API**: `POST /api/export` with `{"apps": [...], "envs": [...], "drafts": false, "passphrase": ""}` returns the file. A token exports only its own app, and an environment-limited token only that environment.

Each exported app gets an `app.export` audit entry with the environments, drafts and whether secret values were included.

## Import

An import first plans every step against the target's current state, then carries the plan out. **Preview first**:

```bash
dbollo import -f order.json --dry-run            # list what would change
dbollo import -f order.json                      # write drafts
dbollo import -f order.json --publish            # write and publish
```

Console: "Import" in the sidebar: pick the file and the options, Preview, then Import. Open API: `POST /api/import` with `{"bundle": <file>, "options": {...}}` returns the report; the options match the flags: `dryRun`, `conflict`, `publish`, `passphrase`, `apps`, `envs`, `envMap`, `skipMembers`, `skipPolicies`.

### Conflicts

Something the target already has with different content (a namespace's configuration, an app's name, namespace settings, a member's role, release windows) is a conflict. `--conflict` decides:

| Value | Behavior |
| --- | --- |
| `skip` (default) | keep the target's content, import only what is new |
| `overwrite` | replace it with the file's, including someone's unpublished draft |
| `fail` | import nothing if there is any conflict or error |

Not conflicts: missing in the target (created), already the same (unchanged), or the target's draft already holds the file's content but is not released yet (released, so "import to drafts, check, run again with `--publish`" works). Importing the same file again changes nothing and adds no release.

Even `overwrite` leaves these alone:

- a namespace's **format** never changes; a namespace with a different format is an error;
- a namespace that **requires approval** in the target keeps requiring it, and a **public** namespace stays public (apps associate it);
- an existing app keeps its **client auth mode**;
- environments keep their "protected" setting;
- members are added or changed, never removed; the importer's own role is left as it is; users missing in the target are skipped.

### Drafts or releases

By default everything lands in drafts: clients keep their configuration until someone publishes. With `--publish` the import publishes through the same operation as the console, with the same rules:

- a namespace that requires approval gets a **change request**;
- outside a release window, during a freeze, with a gray release running or a request already open, **nothing is released**: the content waits in the draft and the report says why; imports have no emergency override;
- a namespace with missing secret values is not released, and neither is one that was never released in the source (only its draft is written);
- when the file has a draft too, the release goes out first and the draft is written back after it.

### Permissions

An import acts as you and every step passes the console's permission checks:

- creating an environment needs an administrator; otherwise that environment's content is an error;
- creating an app needs a user (Open API tokens cannot), who becomes its owner; with an app's read-write Open API token an import writes configuration only, not members or release windows;
- in an existing app, new namespaces, clusters, members and windows need an owner; configuration needs editor in that environment, and on a **protected environment such as PRO an editor may only read** unless an owner grants it;
- someone who is not a member of an app cannot import into it.

Each imported app gets an `app.import` audit entry with the export time, the conflict strategy, whether it published and how many steps of each kind ran; every change inside (app created, draft replaced, release, ...) is audited as in the console.

### Other flags

- `--app order,pay`: only these apps of the file;
- `--env DEV,PRO`: only these environments of the file;
- `--env-map PRO=PROD`: put a file environment into another target environment;
- `--skip-members`, `--skip-policies`: leave members or release windows alone;
- `--report result.json`: save the full report; `-v` also lists unchanged items.

Exit codes: `0` done (conflicts skipped by `skip` included); `1` errors, conflicts, or nothing imported because of `fail`; `2` bad usage.

Import a public namespace together with the apps that associate it, or into a target that already has it. Public namespaces are created before associations, and released before the apps' override layers.

## Recovery drill

A backup counts once it has been restored. Do this every quarter, by a different person each time, and note how long it took.

**You need**: a drill instance apart from production (single-node SQLite is enough), an administrator account, the latest export and its passphrase (kept apart from the file, e.g. in a password manager).

1. **Export regularly.** A scheduled job on production exports every day, with secret values, to a place other than the database backups:

   ```bash
   # the job reads the passphrase file from your secret store; the account needs editor in every environment to export secret values
   dbollo export --server https://dbollo.internal --passphrase-file /run/secrets/export-pass \
       -o /backup/dbollo-$(date +%F).json
   ```

2. **Start an empty drill instance** with a new master key:

   ```bash
   DBOLLO_ADMIN_PASSWORD=... dbollo -addr :18080 -data /tmp/drill
   ```

3. **Preview** and check there are no errors and no missing secret values:

   ```bash
   dbollo import --server http://127.0.0.1:18080 -f /backup/dbollo-2026-12-23.json \
       --passphrase-file pass.txt --publish --dry-run
   ```

4. **Import and publish**: run it again without `--dry-run`.

5. **Compare.** For a few key apps, fetch each namespace with a client token from production and from the drill instance:

   ```bash
   curl -s -H "Authorization: Bearer $TOKEN" https://dbollo.internal/v1/configs/order/PRO/default/application | jq -S .configurations > prod.json
   curl -s -H "Authorization: Bearer $DRILL_TOKEN" http://127.0.0.1:18080/v1/configs/order/PRO/default/application | jq -S .configurations > drill.json
   diff prod.json drill.json
   ```

   Create the drill instance's tokens again (tokens are not exported).

6. **Write it down**: the export's time, how long the import took, differences and problems. Delete the drill data directory afterwards.

### When it happens for real

- **An app was deleted**: import only that app from the latest export, `dbollo import -f FILE --app order --publish`. Changes made after the export are lost; find them in the audit log and redo them. Recreate client tokens and webhooks and give the new tokens to the app.
- **Moving to a new cluster**: start the new instance, `--dry-run`, then import with `--publish`; use `--env-map` where environment names differ. Compare as above before switching clients, and recreate tokens and webhooks.
- **The whole instance is gone**: restore the database backup first (it keeps release history, tokens and audit); when that is not possible, restore the configuration from the export onto a new instance.

`go test ./cmd/dbollo -run TestBackupRestoreDrill` runs this with real processes: export, delete the app, restore it, then move it to a second instance (on MySQL or PostgreSQL when `DBOLLO_TEST_DB` is set), and checks that clients get exactly the same configuration. CI runs it on all three databases.

## File format

The file is UTF-8 JSON. `format` is always `dbollo-export` and `version` is the format version (now `1`). An import refuses files newer than it understands; older versions stay supported.

```json
{
  "format": "dbollo-export",
  "version": 1,
  "exportedAt": "2026-12-23T02:00:00Z",
  "exportedBy": "admin",
  "server": "v1.3.0",
  "drafts": false,
  "secrets": {
    "mode": "encrypted",
    "count": 2,
    "kdf": { "name": "scrypt", "n": 32768, "r": 8, "p": 1, "salt": "…" },
    "check": "…"
  },
  "envs": [ { "name": "PRO", "description": "Production", "protected": true } ],
  "apps": [ {
    "id": "order", "name": "Orders", "description": "", "clientAuthMode": "enforce",
    "members": [ { "username": "alice", "role": "editor", "envRoles": { "PRO": "editor" } } ],
    "namespaces": [ { "name": "application", "format": "properties", "description": "", "requireApproval": false, "public": false } ],
    "envs": [ {
      "name": "PRO",
      "releasePolicy": { "tz": "Asia/Shanghai", "windows": [ { "days": [1,2,3,4,5], "start": "10:00", "end": "18:00" } ] },
      "clusters": [ {
        "name": "default",
        "namespaces": [ {
          "namespace": "application",
          "release": {
            "version": 12, "title": "…", "createdAt": "…",
            "items": [
              { "key": "db.url", "value": "jdbc:mysql://…", "comment": "primary" },
              { "key": "db.password", "secret": true, "enc": "…" }
            ]
          }
        } ]
      } ]
    } ]
  } ]
}
```

- `release` is the current release; `draft`, all of a draft's items, appears only when drafts were exported and the draft differs from the release;
- secret items have no `value`: `enc` is the sealed value (base64, the first 12 bytes are the nonce), absent when values were left out;
- JSON, YAML and text namespaces have one item, key `content`, holding the whole document;
- a namespace with neither a release nor a draft is not in the file.

## Known limits

- An import is not one transaction: it writes app by app and namespace by namespace. After an error the finished part stays; fix it and run again (a repeated import changes nothing it already did). `--conflict fail` stops at the planning stage; a conflicting change someone makes while the import runs is handled as it finds it;
- only the latest release is exported; going back further needs a database backup;
- tokens and webhooks are not exported and must be recreated after a move;
- an export is built in memory; keep a file to tens of MB and export in batches of apps when there are many. An import request is limited to 64 MB.

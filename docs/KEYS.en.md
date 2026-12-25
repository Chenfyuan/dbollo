# Key management: master key rotation, Vault and cloud KMS

[简体中文](KEYS.md)

Dbollo encrypts secret configuration values with AES-256-GCM. Since 1.2 it uses **envelope encryption**: values are sealed with **data keys**, and the data keys are stored in the database wrapped by a **master key** (a key encryption key, KEK). As a result:

- the master key can live in HashiCorp Vault or AWS KMS; Dbollo calls it at start-up and on rotation only, never per request;
- data keys are versioned and can be rotated online, with old data re-encrypted in the background while the service keeps running;
- changing the master key only rewraps a few dozen bytes per data key, no data is rewritten;
- an offline RSA recovery key can be added, so the data can be recovered if the master key is lost.

The local master key (`DBOLLO_MASTER_KEY`, `-master-key-file`, `data/master.key`) is still supported, and keeps working unchanged after an upgrade.

## Contents

- [Concepts](#concepts)
- [Configuring the master key](#configuring-the-master-key)
  - [Local master key](#local-master-key-default)
  - [Vault Transit (recommended)](#vault-transit-recommended)
  - [Vault KV](#vault-kv)
  - [AWS KMS](#aws-kms)
  - [Other clouds (GCP, Azure, Alibaba Cloud...)](#other-clouds-gcp-azure-alibaba-cloud)
  - [Offline recovery key](#offline-recovery-key)
- [Rotating data keys](#rotating-data-keys)
- [Changing the master key](#changing-the-master-key)
- [Upgrading from 1.1](#upgrading-from-11)
- [Backup and recovery](#backup-and-recovery)
- [Behaviour with several replicas](#behaviour-with-several-replicas)
- [Commands and API](#commands-and-api)
- [What was tested, and limits](#what-was-tested-and-limits)

## Concepts

| Name | What it is | Where it lives |
| --- | --- | --- |
| Data key (DEK) | A 32 byte AES key that seals configuration values. Each has a version; exactly one is **active**, older ones are **retired** (decrypt only) or **destroyed** | Tables `dbollo_keys` / `dbollo_key_wraps`, wrapped only |
| Master key (KEK) | The key that wraps data keys: a local key, a Vault Transit key, a key kept in Vault KV, or an AWS KMS key | Your key management system |
| Wrap | A data key encrypted by one master key. A data key can have several: one for the master key, one for the recovery key, and during a migration one for the previous master key | `dbollo_key_wraps` |
| Recovery key | An RSA-4096 key pair. Servers only get the public key and add one more wrap of every data key with it; the private key stays offline | Public key on the servers, private key offline |

Sealed value formats:

```text
enc:v1:<base64>             format of 1.1 and earlier, sealed with data key 0 (the 1.1 master key)
enc:v2:<version>:<base64>   format of 1.2, sealed with that data key version
```

Each data key is stored with a check value (an HMAC that reveals nothing about the key). It is compared right after unwrapping, so a wrong master key is reported at start-up instead of when a secret is read.

## Configuring the master key

Every replica and every `dbollo keys` command take the same settings:

| Flag | Environment | Meaning |
| --- | --- | --- |
| `-kms` | `DBOLLO_KMS` | The master key. Empty means the local master key |
| `-previous-kms` | `DBOLLO_PREVIOUS_KMS` | Comma separated older master keys, used only to unwrap (migrating, recovering) |
| `-recovery-public-key` | `DBOLLO_RECOVERY_PUBLIC_KEY` | Comma separated RSA recovery public key files (PEM) |
| `-master-key-file` | `DBOLLO_MASTER_KEY_FILE` | Local master key file |
| | `DBOLLO_MASTER_KEY` | Local master key (64 hex characters) |
| | `DBOLLO_KEY_REFRESH` | How often a replica rereads the key tables, default `10s` |

Forms of `-kms` and `-previous-kms`:

| Value | Meaning |
| --- | --- |
| `vault-transit://dbollo?mount=transit` | Vault Transit key `dbollo`; mount defaults to `transit` |
| `vault-kv://dbollo/master?mount=secret&field=key` | A field of a Vault KV v2 secret holding 64 hex characters; mount defaults to `secret`, field to `key` |
| `awskms://alias/dbollo?region=ap-southeast-1` | AWS KMS symmetric key: key ID, ARN or `alias/NAME`; `endpoint=` for a VPC endpoint or LocalStack |
| `file:///etc/dbollo/old.key` | A local key in a file (`-previous-kms` only) |
| `env://OLD_MASTER_KEY` | A local key in an environment variable (`-previous-kms` only) |
| `rsa-private:///secure/recovery.pem` | The recovery private key (`-previous-kms` only, to recover) |

### Local master key (default)

Without `-kms` nothing changes: on single-node SQLite a `master.key` is created in the data directory; with MySQL / PostgreSQL every replica needs the same `DBOLLO_MASTER_KEY` or `-master-key-file`. The difference is that the key now only wraps data keys, and data keys can be rotated.

### Vault Transit (recommended)

The master key never leaves Vault; Dbollo only calls encrypt and decrypt.

```bash
vault secrets enable transit
vault write -f transit/keys/dbollo
vault write transit/keys/dbollo/config deletion_allowed=false   # the default; make sure
```

Least privilege policy:

```hcl
path "transit/encrypt/dbollo" { capabilities = ["update"] }
path "transit/decrypt/dbollo" { capabilities = ["update"] }
path "transit/rewrap/dbollo"  { capabilities = ["update"] }   # for dbollo keys rewrap
path "transit/keys/dbollo"    { capabilities = ["read"] }     # optional: checks the key exists at start-up
```

Settings:

```bash
export VAULT_ADDR=https://vault.internal:8200
export DBOLLO_KMS=vault-transit://dbollo
# one way to log in
export VAULT_TOKEN=...                           # a token
export VAULT_TOKEN_FILE=/vault/token             # a token file (e.g. a Vault Agent sink), reread when Vault rejects the token
export VAULT_ROLE_ID=... VAULT_SECRET_ID=...     # AppRole (or VAULT_SECRET_ID_FILE); mount VAULT_APPROLE_MOUNT, default approle
export VAULT_K8S_ROLE=dbollo                     # Kubernetes auth with the Pod's service account token; mount VAULT_K8S_MOUNT, default kubernetes
# optional: VAULT_NAMESPACE (Enterprise / HCP), VAULT_CACERT (private CA)
```

When a token expires or is revoked (Vault answers 403), Dbollo logs in again once with the token file, AppRole or Kubernetes auth and retries.

Rotating the Transit key in Vault (`vault write -f transit/keys/dbollo/rotate`) is transparent: old wraps still unwrap. Afterwards `dbollo keys rewrap` asks Vault to move the wraps to the newest version, after which you can raise `min_decryption_version`.

### Vault KV

For teams without Transit: keep a 64 hex character key in KV v2; Dbollo reads it at start-up and wraps locally.

```bash
vault kv put secret/dbollo/master key=$(openssl rand -hex 32)
export DBOLLO_KMS='vault-kv://dbollo/master?mount=secret&field=key'
```

The policy needs `read`: `path "secret/data/dbollo/master" { capabilities = ["read"] }`.

Wraps record the KV version. Writing a new version to the same path is a master key change: restarting the replicas or running `dbollo keys rewrap` wraps with the new version, older versions are still read to unwrap old wraps, and `dbollo keys prune-wraps -yes` deletes the old wraps once you are satisfied. Do not `vault kv destroy` a version that still has wraps.

Unlike Transit, KV brings the master key into Dbollo's memory. Prefer Transit when you can.

### AWS KMS

```bash
aws kms create-key --description dbollo --key-usage ENCRYPT_DECRYPT
aws kms create-alias --alias-name alias/dbollo --target-key-id <KeyId>
aws kms enable-key-rotation --key-id <KeyId>      # optional: automatic rotation in KMS is transparent to Dbollo
export DBOLLO_KMS='awskms://alias/dbollo?region=ap-southeast-1'
```

Credentials come from the AWS SDK's default chain: environment, `~/.aws`, EKS IRSA / Pod Identity, ECS task roles, EC2 instance roles. Permissions needed:

```json
{
  "Effect": "Allow",
  "Action": ["kms:Encrypt", "kms:Decrypt", "kms:DescribeKey"],
  "Resource": "arn:aws:kms:ap-southeast-1:111122223333:key/<KeyId>",
  "Condition": { "StringLike": { "kms:EncryptionContext:dbollo-dek": "dbollo-dek:v*" } }
}
```

Every wrap carries the encryption context `{"dbollo-dek": "dbollo-dek:v<version>"}`. It shows up in CloudTrail and can be required by the policy as above. In a private network, `endpoint=https://vpce-...kms.ap-southeast-1.vpce.amazonaws.com` points at a VPC endpoint.

> ⚠️ AWS KMS was tested on LocalStack only, not on a real AWS account. See [what was tested](#what-was-tested-and-limits).

### Other clouds (GCP, Azure, Alibaba Cloud...)

GCP Cloud KMS, Azure Key Vault and Alibaba Cloud KMS are not supported directly yet. You can:

1. **Go through Vault**: Vault's own seal can be held by those KMS services (auto-unseal), and Dbollo uses Vault Transit;
2. **Use a key file**: mount a 64 hex character key from the cloud's secret manager as a file with the Kubernetes Secrets Store CSI Driver (or External Secrets Operator) and use `-master-key-file`. As with Vault KV, the master key is then in process memory.

Open an issue if you need one of them natively.

### Offline recovery key

Recommended for every deployment. If the master key (local, Vault or KMS) is lost, deleted or access to it is revoked, it recovers all data.

```bash
dbollo keys gen-recovery-key -out recovery.pem -pub recovery.pub.pem
# recovery.pem: the private key; it can decrypt every secret. Keep it offline (a safe, a password manager, a hardware token), never on a server
# recovery.pub.pem: the public key; give it to every replica
export DBOLLO_RECOVERY_PUBLIC_KEY=/etc/dbollo/recovery.pub.pem
```

Replicas then add a recovery wrap to every data key at start-up, and every data key created by a rotation gets one too. `dbollo keys status` warns when a data key has a single wrap and no recovery key is configured.

## Rotating data keys

When: on a schedule (say yearly), or when a database backup and the master key may both have leaked.

```bash
dbollo keys rotate            # or, as an administrator, POST /api/admin/keys/rotate
dbollo keys status -count     # progress, and how many values each key still seals
```

What happens:

1. A new data key is created, wrapped by the master key and the recovery keys, and made active. The previous active key is retired: it still decrypts.
2. Every replica loads the new key within `DBOLLO_KEY_REFRESH` (10 seconds by default) and seals new secrets with it. A replica that meets an unknown version also rereads at once.
3. A grace period (`2 × DBOLLO_KEY_REFRESH + 5s`, 25 seconds by default) makes sure no replica still seals with the old key.
4. The leader re-encrypts in the background, in batches: draft items, every past release, change request snapshots and schedule snapshots. Each batch is 200 rows and the progress is saved in `dbollo_key_jobs`, so after a restart or a leader change it resumes where it stopped. A row is written back only if it still holds the value that was read, so concurrent edits are never overwritten. A final count looks for values still under older keys (written by a replica that was a moment late, for instance) and goes round again if there are any.
5. Once `status` shows zero values for the old key, destroy it:

```bash
dbollo keys destroy -version 0 -yes
```

Destroy counts again and refuses while any value still uses the key; it also refuses the active key and a key retired less than a grace period ago. It deletes every wrap of the key, and replicas drop it from memory and clear their local config caches.

Notes:

- `dbollo keys rotate -wait` or `dbollo keys reencrypt` re-encrypt in the foreground on any machine instead of waiting for a server. Running both at once is safe: a lease allows one runner at a time.
- Release `checksum`s do not change: they identify the published content, and re-encryption does not change the plain text, so clients do not refetch.
- Console sessions are signed with the active data key. After a rotation older sessions keep working until the old key is destroyed; then users sign in again.
- With a lot of data re-encryption takes a while (20 ms pause between batches by default); the service runs normally meanwhile.

## Changing the master key

For example from a local master key to Vault, or from Vault to AWS KMS. Only data keys are rewrapped; no data is rewritten.

1. Set the new master key as `-kms` and the old one as `-previous-kms` (a local master key can also stay in `DBOLLO_MASTER_KEY` / `-master-key-file`), and run once:

   ```bash
   DBOLLO_KMS=vault-transit://dbollo DBOLLO_MASTER_KEY=<old key> dbollo keys rewrap
   ```

   Or just roll the replicas with these settings: they add the missing wraps when they start.
2. Once every replica runs with the new settings and works, delete the old wraps:

   ```bash
   DBOLLO_KMS=vault-transit://dbollo dbollo keys prune-wraps -yes
   ```

3. Remove the old key from the settings and restart once more.

`prune-wraps` only deletes wraps under keys that are neither the master key nor a recovery key, and only for data keys that already have a master key wrap, so it can never leave a data key without a way to unwrap it.

> If the old master key may have leaked: with it and a database backup, an attacker can unwrap the data keys of that time. Change the master key, and also [rotate the data keys](#rotating-data-keys) and destroy the old ones.

## Upgrading from 1.1

No downtime and no data rewrite:

1. Replace the binary with 1.2 and keep the settings (the same local master key). The first 1.2 replica imports the 1.1 master key as **data key 0** and wraps it with the master key. It first opens an existing secret with it (and, with several replicas, compares the key fingerprint) and refuses to start, writing no key, if they do not match.
2. Until the first rotation, data key 0 stays active and values are still written as `enc:v1:`, so 1.1 and 1.2 replicas can run side by side, and going back to 1.1 is fine (1.1 ignores the three new tables).
3. To move to Vault or KMS while upgrading: set `-kms` and **keep** the old `DBOLLO_MASTER_KEY` (or `-master-key-file`, `data/master.key`) for at least one start, so it is imported as data key 0 (wrapped only by Vault / KMS). After that the old local key settings can go. The old key itself is data key 0 and existing values are still sealed with it; to retire it for good, [rotate](#rotating-data-keys) and destroy data key 0.
4. Rotate for the first time only **after every replica runs 1.2**. After a rotation the database holds `enc:v2:` values that 1.1 cannot read, so the rotation sets the cluster's key fingerprint to `keyring`; from then on a 1.1 replica refuses to start with "master key does not match" instead of failing on secrets. There is no going back to 1.1 after a rotation.

## Backup and recovery

Keep these three apart:

| What | If it is lost | Advice |
| --- | --- | --- |
| Database backups | The configuration itself | Back up as usual; they hold only wrapped data keys, so a backup alone does not expose secrets |
| The master key | Data keys cannot be unwrapped | Local key: store it apart from database backups, e.g. in a password manager. Vault: back up Vault (Raft snapshots), keep the Transit key at `deletion_allowed=false`, and if needed make it `exportable` and keep an encrypted backup. AWS KMS: deny `kms:ScheduleKeyDeletion` in the key policy, use the longest 30 day deletion window, consider a multi-Region key |
| The recovery private key | No way back if the master key is lost | Offline, ideally in two places; it decrypts every secret, so protect it accordingly |

**Recovering with the recovery private key** (master key lost, or Vault / KMS unavailable):

```bash
# 1. pick a new master key (local, Vault or KMS) and run rewrap with the recovery private key
DBOLLO_MASTER_KEY=$(openssl rand -hex 32) \
DBOLLO_PREVIOUS_KMS=rsa-private:///secure/recovery.pem \
  dbollo keys rewrap
# 2. start the replicas with the new master key; once they work, delete the useless old wraps
dbollo keys prune-wraps -yes
# 3. put the recovery private key back offline. If it was exposed on the way, create a new recovery key pair and rotate the data keys
```

**Routine checks**: `dbollo keys status` shows no warnings; once a quarter, rehearse a recovery on an isolated machine from a database backup and the recovery private key.

## Behaviour with several replicas

- Keys live in the shared database. Every replica must be able to unwrap every live data key, or it refuses to start; the error lists the wraps each data key has and the master keys configured on that machine.
- Each replica rereads the key tables every `DBOLLO_KEY_REFRESH`; when it sees a new or destroyed key it clears its config cache.
- Re-encryption runs on the leader only; a lease in `dbollo_key_jobs` ensures a single runner, and a new leader carries on after a failover.
- Rotation and re-encryption do not block reads or writes, and client fetches are unaffected. Measured: a three-replica PostgreSQL cluster rotated in about 10 seconds while a secret was being rewritten continuously and clients kept fetching, with no failed write or fetch (see below).

## Commands and API

```text
dbollo keys status [-count] [-json]     data keys, wraps and re-encryption progress; -count counts the values each key seals
dbollo keys rotate [-wait]              create a new data key; -wait re-encrypts in the foreground and waits
dbollo keys reencrypt                   run or resume a pending re-encryption in the foreground
dbollo keys rewrap                      add wraps for the current -kms and recovery keys; a Transit master key also moves to its newest version
dbollo keys prune-wraps -yes            delete wraps under master keys no longer configured
dbollo keys destroy -version N -yes     destroy a retired data key that nothing uses
dbollo keys gen-recovery-key -out recovery.pem -pub recovery.pub.pem
```

They take the same `-db`, `-data`, `-kms`... flags (or `DBOLLO_*` variables) as the server and can run while it is up.

Administrator API:

- `GET /api/admin/keys`: same as `status`; `?count=1` to count
- `POST /api/admin/keys/rotate`: start a rotation, re-encrypted in the background; audited as `key.rotate`

## What was tested, and limits

Verified:

- Unit and integration tests run on SQLite, MySQL 8.4 and PostgreSQL 17 (`go test ./...`): a new database, importing a 1.1 database, rotation, resuming after an interruption, a second replica discovering a new key, mutual exclusion of runners, every refusal of destroy, changing the master key, recovering with the recovery key, and the admin API.
- `internal/kms` was run against a real Vault 1.18 (dev mode) for Transit and KV, and against LocalStack 4.14 for AWS KMS (including the encryption context check). A new `keys` CI job starts both services on every run; a fake Vault also covers token file re-login and KV versions.
- `scripts/keys-e2e.py` runs it all with real processes: a 1.1 binary writes secrets on PostgreSQL (drafts, releases, a change request, a schedule) → 1.1 and 1.2 replicas run side by side and move to Vault Transit (with a token that can only encrypt and decrypt) → three replicas rotate online under continuous writes and fetches (49 values resealed, about 1000 fetches, no errors), after which a 1.1 replica refuses to start → data key 0 destroyed → move from Vault to AWS KMS (LocalStack) → the KMS key is "lost" and the data is recovered onto a new local master key with the recovery private key.

Not tested:

- KMS on a **real AWS account** (IAM roles, IRSA, VPC endpoints, cross-Region). LocalStack's KMS behaves like the real service, but permissions and networking can only be checked for real.
- Vault AppRole, Kubernetes auth, namespaces and TLS have code and fake-server tests only; the real Vault runs used token login.
- Re-encryption time on very large data sets (hundreds of thousands of releases).

Out of scope:

- Webhook signing secrets are stored in plain text (the server needs them to sign) and are not covered by data keys.
- A ciphertext's associated data is only its key version; it is not bound to the app, environment or key. Since 1.4.0 the server only decrypts items marked secret and encrypts typed text starting with `enc:` like any other, so pasting a ciphertext from a database backup into the console and reading it back no longer works; someone who can **write** to the database can still move a ciphertext to another secret item. Binding the location means re-encrypting every stored value and is planned next.
- Configuration already delivered to clients, and their local caches, are not affected: rotation changes server-side storage only.

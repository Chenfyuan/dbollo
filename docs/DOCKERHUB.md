# Dbollo

**A distributed configuration center in a single binary: no external dependencies, millisecond push.**
Apollo's app / environment / cluster / namespace model, with a lighter deployment, faster push and safer production changes. 中文名：大菠萝配置中心。

- Source, full documentation and issues: [github.com/Chenfyuan/dbollo](https://github.com/Chenfyuan/dbollo) ([中文文档](https://github.com/Chenfyuan/dbollo/blob/main/README.zh-CN.md))
- The same image is also published as `ghcr.io/chenfyuan/dbollo`
- License: Apache-2.0

## Quick start

```bash
docker run -d --name dbollo -p 8080:8080 -v dbollo-data:/data \
  -e DBOLLO_ADMIN_PASSWORD='change-me-to-a-strong-password' chenfyuan/dbollo:latest
```

Open <http://localhost:8080> and sign in as `admin` with that password. If you leave `DBOLLO_ADMIN_PASSWORD` unset, a one-time password is printed to the log (`docker logs dbollo`) and must be changed at the first sign-in.

## Tags

| Tag | Meaning |
| --- | --- |
| `X.Y.Z`, e.g. `1.2.0` | One exact release |
| `X.Y`, e.g. `1.2` | Latest patch release of that minor version |
| `latest` | Latest stable release |

Every tag is a multi-arch image for `linux/amd64` and `linux/arm64`. Pre-release tags such as `1.3.0-rc.1` are never tagged `latest`. Release notes: [GitHub Releases](https://github.com/Chenfyuan/dbollo/releases).

## Image details

- About 38 MB, based on Alpine; runs as the non-root user `dbollo` (uid 10001)
- Listens on port `8080`; data (SQLite database and `master.key`) lives in the volume `/data`
- Health check: `GET /healthz`; Prometheus metrics: `GET /metrics`
- The web console is built into the binary, so there is nothing else to deploy

## Common settings

| Environment variable | Default | Description |
| --- | --- | --- |
| `DBOLLO_ADMIN_PASSWORD` | one-time, in the log | Password of the `admin` user created on first start |
| `DBOLLO_DB` | empty (SQLite in `/data`) | `mysql://user:pass@host:3306/db` or `postgres://user:pass@host:5432/db` enables multi-replica mode |
| `DBOLLO_MASTER_KEY` | generated in `/data` | Master key for secrets, 64 hex characters. Required with MySQL / PostgreSQL, and all replicas must share it |
| `DBOLLO_ADDR` | `:8080` | Listen address |

Back up `master.key` (or keep `DBOLLO_MASTER_KEY` safe): without it, encrypted secrets cannot be decrypted. All settings: [Configuration](https://github.com/Chenfyuan/dbollo#configuration).

## High availability

Run several replicas against MySQL 8 or PostgreSQL 13+ behind any load balancer. Ready-made examples:

- [docker-compose with PostgreSQL, three replicas and Nginx](https://github.com/Chenfyuan/dbollo/tree/main/deploy/compose)
- [Kubernetes manifest with three replicas, PodDisruptionBudget and Ingress](https://github.com/Chenfyuan/dbollo/tree/main/deploy/kubernetes)

## Features

- **Release safety:** drafts and diffs, JSON Schema validation before publish, gray release by percentage / IP / label, two-person approval, rollback to any version, scheduled releases, release windows and change freezes
- **Configuration model:** properties, JSON, YAML and text; public namespaces with per-app overrides; cluster fallback; compare and sync environments
- **Real-time push:** SSE in milliseconds plus Apollo-style long polling, with ETag caching
- **SDKs:** Go, Java (with a Spring Boot starter), Python and Node.js, all with zero third-party runtime dependencies and a local cache fallback
- **Security:** encrypted secrets with online key rotation (Vault or AWS KMS optional), per-environment roles, access tokens, single sign-on (OIDC / OAuth 2.0, CAS, LDAP), audit log, signed webhooks
- **Migrating from Apollo:** `dbollo import-apollo` imports apps, namespaces and published configuration

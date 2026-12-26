<p align="center">
  <img src="web/public/favicon.svg" width="96" alt="Dbollo logo" />
</p>

<h1 align="center">Dbollo</h1>

<p align="center">
  <b>A distributed configuration center in a single binary: no external dependencies, millisecond push.</b><br/>
  Apollo's app / environment / cluster / namespace model, with a lighter deployment, faster push and safer production changes.
</p>

<p align="center">
  <a href="https://github.com/Chenfyuan/dbollo/actions/workflows/ci.yml"><img alt="CI" src="https://github.com/Chenfyuan/dbollo/actions/workflows/ci.yml/badge.svg"></a>
  <a href="LICENSE"><img alt="License" src="https://img.shields.io/badge/license-Apache--2.0-blue.svg"></a>
  <img alt="Go" src="https://img.shields.io/badge/Go-1.26+-00ADD8.svg?logo=go&logoColor=white">
  <img alt="Java" src="https://img.shields.io/badge/Java-17+-E76F00.svg">
  <img alt="Python" src="https://img.shields.io/badge/Python-3.10+-3776AB.svg?logo=python&logoColor=white">
  <img alt="Node.js" src="https://img.shields.io/badge/Node.js-20+-339933.svg?logo=node.js&logoColor=white">
  <img alt="Storage" src="https://img.shields.io/badge/storage-SQLite%20%7C%20MySQL%20%7C%20PostgreSQL-4479A1.svg">
  <br/>
  <a href="https://central.sonatype.com/artifact/io.github.chenfyuan.dbollo/dbollo-client"><img alt="Maven Central" src="https://img.shields.io/maven-central/v/io.github.chenfyuan.dbollo/dbollo-client.svg?label=Maven%20Central"></a>
  <a href="https://pypi.org/project/dbollo/"><img alt="PyPI" src="https://img.shields.io/pypi/v/dbollo.svg"></a>
  <a href="https://www.npmjs.com/package/dbollo"><img alt="npm" src="https://img.shields.io/npm/v/dbollo.svg"></a>
  <a href="https://github.com/Chenfyuan/dbollo/pkgs/container/dbollo"><img alt="Docker image" src="https://img.shields.io/badge/image-ghcr.io%2Fchenfyuan%2Fdbollo-2496ED.svg?logo=docker&logoColor=white"></a>
</p>

<p align="center">
  <b>English</b> ·
  <a href="README.zh-CN.md">简体中文</a> ·
  <a href="README.ja.md">日本語</a> ·
  <a href="README.ko.md">한국어</a>
</p>

<p align="center">
  <a href="#quick-start">Quick start</a> ·
  <a href="#features">Features</a> ·
  <a href="#installation">Installation</a> ·
  <a href="#client-sdks">Client SDKs</a> ·
  <a href="#dbollo-vs-apollo">Dbollo vs Apollo</a> ·
  <a href="docs/SSO.en.md">Single sign-on</a> ·
  <a href="docs/DESIGN.md">Design doc (Chinese)</a>
</p>

---

Dbollo (大菠萝, "big pineapple") is a configuration center for microservices. It keeps the four-level model and the "draft → publish" workflow that made [Apollo](https://github.com/apolloconfig/apollo) popular, and redesigns the parts that hurt in practice: too many components to deploy, push that relies on polling the database, and weak gray-release and validation features.

- 🍍 **One file to deploy.** Written in Go with SQLite and the web console embedded. One process serves every environment. No JVM, no Eureka, and by default no MySQL.
- ⚡ **Push in milliseconds.** A publish wakes subscribers in-process over Server-Sent Events (SSE), with no database scanning. With 2,000 concurrent subscribers, p99 delivery to all of them is about 22 ms.
- 🛡️ **Safer production changes.** JSON Schema validation before publish, gray release by percentage / IP / label, two-person approval, release windows and change freezes, rollback to any version, and encrypted secrets.
- 🧩 **High availability when you need it.** Point the same binary at MySQL or PostgreSQL and run several replicas. Replicas never talk to each other directly, so there is no registry or message queue to run.

![Console overview](docs/screenshots/02-dashboard.png)

> The console UI is currently in Simplified Chinese only.

## Table of contents

- [Why Dbollo](#why-dbollo)
- [Features](#features)
- [Architecture](#architecture)
- [Quick start](#quick-start)
- [Installation](#installation)
- [Screenshots](#screenshots)
- [Concepts](#concepts)
- [Client SDKs](#client-sdks)
- [Configuration](#configuration)
- [Operations](#operations)
- [Performance](#performance)
- [Dbollo vs Apollo](#dbollo-vs-apollo)
- [Migrating from Apollo](#migrating-from-apollo)
- [Testing](#testing)
- [Project layout](#project-layout)
- [FAQ](#faq)
- [Status and roadmap](#status-and-roadmap)
- [Contributing](#contributing)
- [Security](#security)
- [License and acknowledgements](#license-and-acknowledgements)
- [Star History](#star-history)

## Why Dbollo

Apollo is one of the most widely used configuration centers in China and its model is well designed, but running it brings recurring problems (full analysis in the [design doc](docs/DESIGN.md#1-apollo-分析), in Chinese):

| Pain point | Apollo today | What Dbollo does |
| --- | --- | --- |
| Heavy deployment | Config Service, Admin Service, Meta Server, Eureka and Portal, with a set of services and databases per environment; four environments need at least 5 databases | One binary serves all environments, with SQLite embedded by default |
| Push latency | `ReleaseMessageScanner` scans the database every second by default, so latency starts at about a second | In-process events wake subscribers in milliseconds; across replicas, a database event table relays changes in about 30 ms |
| Few guardrails on publish | Only checks that the format parses | JSON Schema checks types, ranges and required keys; invalid content cannot be published |
| Coarse gray release | Exact match on IP, label or AppId | Stable percentage buckets plus IP / CIDR plus instance labels |
| Secrets | Stored and shown in plain text | AES-256-GCM at rest, masked in the console, every view audited, read by token |
| Release timing | No scheduled release, release window or change freeze | All three, plus emergency releases that leave an audit trail |

## Features

**Release safety**

- **Drafts and diffs.** Edit drafts freely without touching production, and review the diff against the live version before publishing.
- **Validation before publish.** Attach a JSON Schema to any namespace; wrong types, out-of-range values or missing keys block the publish.
- **Gray release.** Target a stable percentage of instances, IPs / CIDRs or instance labels; promote or abort with one click. You can also publish in full during a gray release and choose to end or keep the gray.
- **Metric gate and progressive rollout.** During a gray release, Prometheus metrics or Alertmanager alerts are evaluated and a release that makes things worse is aborted automatically. Rollouts can step 1% → 10% → 50% → 100%, each step passing the gate; a monitoring outage pauses the rollout instead of rolling back ([guide](docs/GATES.en.md)).
- **Two-person approval.** When enabled, a publish becomes a request that someone else must approve. Self-approval is blocked, and editing the draft expires the request.
- **Rollback to any version.** Rollback creates a new version instead of rewriting history. Any two versions can be compared.
- **Release controls.** Scheduled releases, per-environment release windows (overnight windows and time zones supported), and app-level or global change freezes. Owners can publish outside a window or during a freeze by giving a reason, which is recorded.

**Configuration model**

- **Multiple formats.** properties, JSON, YAML and plain text; switch between table and text editing at any time.
- **AI configuration.** `prompt` namespaces hold prompt templates and will not publish a template that uses an undeclared variable; `model-route` namespaces hold the model, parameters and fallbacks and will not publish out-of-range values ([guide](docs/AI-CONFIG.en.md)).
- **Public namespaces.** One app shares a namespace, other apps link to it and override parts per app / environment / cluster. JSON and YAML are deep-merged, and the merged result is validated against the public schema.
- **Cluster fallback.** A cluster without its own release of a namespace falls back to the `default` cluster.
- **Compare and sync environments.** Compare two environments or clusters key by key and copy the selected keys into the target's draft.
- **Global search** across apps and environments, by key and value.

**Real-time push and clients**

- **SSE push** in milliseconds, plus Apollo-style long polling. ETag caching returns 304 when nothing changed.
- **Four official SDKs:** Go, Java (with a Spring Boot starter), Python (sync and asyncio) and Node.js (TypeScript), all with zero third-party runtime dependencies.
- **Local cache fallback.** Apps start from the cache when the server is down and reconnect when it is back. Cache files are shared across SDKs.
- **Spring Boot hot reload.** `@Value` and `@ConfigurationProperties` update after a publish, on Spring Boot 3 and 4.

**Security and audit**

- **Encrypted secrets** with AES-256-GCM, masked in the console, with every view audited. Envelope encryption with versioned data keys that rotate online, a master key in HashiCorp Vault or AWS KMS if you like, and an offline recovery key ([key management](docs/KEYS.en.md)).
- **Roles per environment.** Admins plus owner / editor / viewer per app, which owners can override per environment. On a protected environment such as PRO, app editors only read until an owner grants them editor there.
- **Account management.** Admins disable, delete and unlock accounts and reset passwords. Repeated wrong passwords lock an account for a while, and there is no default password: the first admin gets a one-time password.
- **Access tokens** in three scopes (client, Open API read-only, Open API read-write), optionally limited to one environment, including what they see in search, history and requests.
- **Single sign-on.** OIDC / OAuth 2.0, CAS and LDAP / Active Directory: accounts are created on first sign-in, groups map to admin and app roles, and password login can be kept for admins only as the emergency way in ([guide](docs/SSO.en.md)).
- **Client auth.** New apps require clients to send a token by default. Existing apps can go through warn mode first, where the console flags the instances that still have no token, and then switch to enforce ([client auth guide](docs/CLIENT-AUTH.en.md)).
- **Audit log** for every write.
- **Reliable webhooks.** HMAC-SHA256 signatures, written in the same transaction as the change, retried 7 times on failure, with a delivery log and manual retry in the console.

**Operations and high availability**

- **Zero-config single node** on SQLite.
- **Multi-replica HA** on MySQL 8 or PostgreSQL 13+ behind any load balancer. A database lease elects a leader for scheduled releases and cleanup, and another replica takes over if it dies.
- **Observability.** Prometheus metrics at `/metrics`, probes at `/livez` and `/readyz`, and online instances and their versions in the console.
- **Export and import**: write apps or environments to a file and load it into the same or another instance, to recover a deleted app, move clusters or keep a disaster-recovery copy; secret values are left out unless sealed with a passphrase, imports can be previewed and publish under approval and freeze rules ([guide](docs/BACKUP.en.md)).
- **Deployment examples** for Docker, a three-replica docker-compose stack and Kubernetes.

## Architecture

```mermaid
flowchart LR
  subgraph Clients[Applications]
    SDK[Go / Java / Python / Node.js SDK<br/>SSE + local cache]
    HTTP[Any language<br/>HTTP pull / long poll]
    CI[CI / scripts<br/>Open API]
  end
  subgraph Dbollo[dbollo process]
    UI[Web console<br/>React, embedded in the binary]
    API[Admin API / Open API<br/>/api/*]
    CAPI[Client API<br/>/v1/*]
    Core[Domain services<br/>publish / gray / approval / controls / auth]
    Hub[Push hub<br/>in-process pub/sub]
  end
  DB[(SQLite by default<br/>or MySQL / PostgreSQL)]
  WH[Webhook receivers]
  Prom[Prometheus]

  UI --> API --> Core
  CI --> API
  SDK --> CAPI
  HTTP --> CAPI
  CAPI --> Core --> DB
  Core -- release events --> Hub -- wake SSE / long poll --> CAPI
  Core -- outbox + HMAC signature --> WH
  Prom --> CAPI
```

In a multi-replica deployment every replica runs the same binary against the same database with the same master key:

```mermaid
flowchart LR
  C[App SDKs] --> LB[Load balancer<br/>Nginx / Ingress]
  LB --> N1[dbollo replica 1]
  LB --> N2[dbollo replica 2]
  LB --> N3[dbollo replica 3]
  N1 & N2 & N3 --> DB[(MySQL / PostgreSQL)]
```

The replica that handles a publish writes an event row; the others read new events every 100 ms and wake their own subscribers. Scheduled releases and cleanup run on the leader, elected by a database lease. See [Design · High availability](docs/DESIGN.md#11-高可用) (Chinese).

## Quick start

You need Go 1.26+ and Node.js 20+:

```bash
git clone https://github.com/Chenfyuan/dbollo.git
cd dbollo
make build              # builds the console, then compiles bin/dbollo
./bin/dbollo -demo      # start with demo data
```

Open <http://localhost:8080> and sign in as `admin` / `admin123`.

`-demo` loads three sample apps into an empty database (order service, payment gateway, product search) with release history, a running gray release, a pending approval, the public namespace `common.redis`, a release window, a freeze and a scheduled release. The demo users `lihua` and `wangfang` both use the password `demo1234`.

Subscribe from another terminal, then change a value in the console and publish it to watch the push arrive:

```bash
curl -N "http://localhost:8080/v1/watch?app=order-service&env=PRO&ns=application:0"
```

The demo's order service runs client auth in **warn mode**, which is why this works without a token (the response carries an `X-Dbollo-Auth-Warning` header). Apps you create require a token by default; see the [client auth guide](docs/CLIENT-AUTH.en.md).

## Installation

### Release archives

```bash
make dist        # cross-compiles linux/amd64, linux/arm64, darwin/amd64, darwin/arm64 and windows/amd64 into dist/
```

Unpack and run `./dbollo`. Ready-made archives are attached to each [GitHub Release](https://github.com/Chenfyuan/dbollo/releases). Every push to `main` also builds them, and you can download them from the Artifacts of that Release workflow run.

### Docker

Images for linux/amd64 and linux/arm64 are published to the GitHub Container Registry for every release (from 1.2.0). They run as a non-root user and are about 38 MB:

```bash
docker run -d --name dbollo -p 8080:8080 -v dbollo-data:/data \
  -e DBOLLO_ADMIN_PASSWORD='change-me-to-a-strong-password' ghcr.io/chenfyuan/dbollo:1.4.0
```

Tags: `1.4.0` (exact version), `1.4` (latest patch of that minor) and `latest`. To build the image yourself, use the multi-stage [Dockerfile](Dockerfile): `docker build -t dbollo .`

### Docker Compose with three replicas

[deploy/compose](deploy/compose/docker-compose.yml) runs PostgreSQL, three replicas and Nginx:

```bash
cd deploy/compose
export DBOLLO_MASTER_KEY=$(openssl rand -hex 32)   # keep it safe: secrets are encrypted with it
docker compose up -d --build
docker compose logs dbollo-1 dbollo-2 dbollo-3 | grep -A3 one-time   # the admin's one-time password
# open http://localhost:8080, sign in as admin and choose your own password
```

For MySQL 8.0.13+, swap the `db` service and set `DBOLLO_DB` to `mysql://dbollo:dbollo@db:3306/dbollo`.

### Kubernetes

[deploy/kubernetes/dbollo.yaml](deploy/kubernetes/dbollo.yaml) contains a three-replica Deployment, a Service, a PodDisruptionBudget and an Ingress with proxy buffering turned off for SSE. Bring your own MySQL or PostgreSQL:

```bash
kubectl create namespace dbollo
kubectl -n dbollo create secret generic dbollo \
  --from-literal=master-key=$(openssl rand -hex 32) \
  --from-literal=db='postgres://dbollo:PASSWORD@postgres.example:5432/dbollo?sslmode=require' \
  --from-literal=admin-password='a strong password'   # optional; when unset, a one-time password is printed in a Pod's log
# the manifest uses ghcr.io/chenfyuan/dbollo; point `image` at your own registry if the cluster can't reach ghcr.io
kubectl -n dbollo apply -f deploy/kubernetes/dbollo.yaml
```

> This manifest was deployed as shipped and tested on single-node k3s (Kubernetes 1.34): when Pods were deleted, processes killed, a replica frozen or the Deployment rolled, clients moved to another replica on their own and ended up with the right config. See the [deployment test report](docs/DEPLOY-TEST.en.md). Multiple nodes, Ingress and cloud load balancers have not been tested, so review it against your cluster before use.

### Manual multi-replica setup

Give every replica the same `DBOLLO_DB` and the same `DBOLLO_MASTER_KEY`, and put them behind a load balancer:

```bash
export DBOLLO_DB='postgres://dbollo:PASSWORD@db.internal:5432/dbollo'   # or mysql://dbollo:PASSWORD@db.internal:3306/dbollo
export DBOLLO_MASTER_KEY=$(openssl rand -hex 32)                         # must be identical on every replica
./bin/dbollo -node-id dbollo-1                                            # one per machine
```

Admins can check replica health and the current leader at `GET /api/cluster`.

### Production checklist

- [ ] Set `DBOLLO_ADMIN_PASSWORD`, or sign in with the one-time password from the first start's log and choose your own
- [ ] Mark production environments as protected, and grant editor there only to the people who change production
- [ ] With single sign-on, set `publicUrl` (required with OIDC, OAuth2 and CAS) and `passwordLogin: admins` in the [auth config](docs/SSO.en.md), and keep `admin` as the emergency way in
- [ ] Back up the master key (the `master.key` file or `DBOLLO_MASTER_KEY`), or keep it in Vault / AWS KMS with `-kms`; add an offline recovery key with `-recovery-public-key`. Without a master or recovery key, encrypted secrets cannot be decrypted ([key management](docs/KEYS.en.md))
- [ ] Turn off proxy buffering for `/v1/watch` (Nginx: `proxy_buffering off;`) and set a read timeout longer than the server's 20-second heartbeat
- [ ] Require approval on protected environments such as PRO, and set release windows where needed
- [ ] Switch every app to enforce client auth (the console home page lists the ones left), then set `DBOLLO_CLIENT_AUTH_MIN=enforce`; see the [client auth guide](docs/CLIENT-AUTH.en.md)
- [ ] Scrape `/metrics` with Prometheus and point load balancer health checks at `/readyz` (Kubernetes liveness at `/livez`), and alert on `dbollo_db_up`
- [ ] For high availability, use MySQL / PostgreSQL and make the database itself highly available (replication or a managed service)

### Console development

```bash
./bin/dbollo -demo                 # backend on :8080
cd web && npm ci && npm run dev    # Vite dev server, proxies /api and /v1
```

## Screenshots

| Editing config (drafts, diffs, masked secrets) | Release history (rollback to any version) |
| --- | --- |
| ![Config](docs/screenshots/03-namespace-items.png) | ![History](docs/screenshots/04-history.png) |

| Gray release (percentage + labels) | Online instances |
| --- | --- |
| ![Gray](docs/screenshots/05-gray.png) | ![Instances](docs/screenshots/06-instances.png) |

| Compare and sync environments | Release approval |
| --- | --- |
| ![Compare](docs/screenshots/09-compare.png) | ![Approval](docs/screenshots/08-requests.png) |

| Release controls (freezes, scheduled releases) | Dark theme |
| --- | --- |
| ![Release controls](docs/screenshots/13-release-controls.png) | ![Dark theme](docs/screenshots/03-namespace-items-dark.png) |

| Users and account state | Per-environment permissions |
| --- | --- |
| ![Users and account state](docs/screenshots/17-users.png) | ![Per-environment permissions](docs/screenshots/18-env-permissions.png) |

More in [docs/screenshots](docs/screenshots), including public namespaces, app settings, account settings and webhook deliveries.

## Concepts

```
App
 └─ Env: DEV / FAT / UAT / PRO, customizable, can be marked protected
     └─ Cluster: default, shanghai, ... falls back to default when unpublished
         └─ Namespace: application, risk-rules, ...
             ├─ Draft: edit anytime, production is untouched
             ├─ Release: every publish creates an immutable version
             ├─ Gray: lives next to the live release and matches some instances
             └─ Public / linked: other apps link a public namespace and only store their overrides
```

A typical change: **edit the draft → review the diff → publish (optionally gray, optionally scheduled) → observe → promote or roll back**. On namespaces that require approval, "publish" becomes "submit a request → another owner approves". In environments with a release window or a freeze, publishing (including rollback and gray promotion) is blocked outside the window or during the freeze, unless an owner gives a reason for an emergency release.

### Users and permissions

| Who | Can do |
| --- | --- |
| Admin | Everything, in every app. Manages users and environments |
| App owner | Everything in the app, in every environment: members, namespaces, tokens, approvals, release controls |
| App editor | Edit drafts and publish, in every environment that is not protected |
| App viewer | Read configuration and history; secret values stay masked |

On a **protected environment** (PRO by default), app editors only read. An owner gives someone editor there under App settings → Members (**Adjust**). Such an environment grant replaces the app role in that one environment, either way: it can also make an editor read-only in, say, UAT, or let a viewer edit DEV. Admins mark environments as protected under Users & environments.

Accounts:

- **First start:** without `DBOLLO_ADMIN_PASSWORD`, the `admin` user gets a one-time password printed in the server log, and must choose a new one at the first sign-in. Only `-demo` uses the well-known `admin123`.
- **Disable:** the person is signed out everywhere at once and cannot sign in; memberships are kept for when they come back.
- **Delete:** the person is signed out and removed from every app. The name stays in the audit log, releases and approvals, and cannot be given to someone else. The only owner of an app has to hand it over first.
- **Reset password:** admins set a password or have one generated (shown once), optionally to be changed at the next sign-in. It also unlocks the account and ends its sessions.
- **Lockout:** 5 wrong passwords in a row lock an account for 15 minutes (`DBOLLO_LOGIN_MAX_FAILURES`, `DBOLLO_LOGIN_LOCK_MINUTES`); admins can unlock earlier. Each replica also slows down an address that keeps failing across many accounts.
- **Lost the last admin password?** Run `dbollo reset-password -user admin` (with the server's `-data` or `-db`) where the database is reachable. It prints a one-time password and enables and unlocks the account.

### Public namespaces

When app A marks a namespace as public (names are globally unique, so prefix them, for example `common.redis`) and app B links it in the console:

- B's clients subscribe to `common.redis` as usual and receive **the public config merged with B's overrides**. No SDK changes are needed.
- Merge rules: properties override by key; JSON / YAML objects are merged recursively, while arrays and scalars are replaced; text is replaced wholesale when an override exists.
- When A publishes `common.redis`, every linked app's clients get a push. When B publishes its overrides, only B is affected.
- Gray release works too: when A gray-releases the public config, B's instances match by A's gray rules.
- The public namespace's JSON Schema validates the merged result, so B cannot publish an override that breaks it.
- A public namespace that still has links cannot be deleted or turned back into a private one.

### Release controls

| Feature | Details |
| --- | --- |
| Scheduled release | Pick a time from 10 seconds to 90 days ahead. The release publishes exactly the change confirmed at scheduling time; later draft edits don't affect it. If someone else publishes before then, the scheduled release is voided instead of overwriting their change. On namespaces that require approval, the release runs at the requested time once approved. |
| Release window | Owners set, per environment, which weekdays and hours allow publishing. Overnight windows (e.g. Friday 22:00 to Saturday 02:00) and time zones are supported (default `Asia/Shanghai`, changeable with `DBOLLO_TZ`). |
| Change freeze | Owners can freeze their app (optionally per environment); admins can set a global freeze. Scheduled releases don't run during a freeze. |
| Emergency release | Outside a window or during an app freeze, owners can publish by giving a reason. Only admins can make emergency releases during a global freeze. The reason goes into the release note and the audit log. |
| Full publish during gray | When you publish or roll back while a gray release is running, choose "end gray" (every instance gets the new content) or "keep gray" (gray instances stay on the gray version). |

The console's Release controls page lists all freezes and scheduled releases; release windows are under App settings → Release controls.

## Client SDKs

| SDK | Runtime | Install | Highlights | Docs |
| --- | --- | --- | --- | --- |
| Go | Go 1.26+ | `go get` | Change callbacks, local cache, configurable reconnect cap | Below |
| Java | Java 17+ | Maven Central: `io.github.chenfyuan.dbollo:dbollo-client` | Zero dependencies; falls back to long polling when SSE fails | [sdk/java](sdk/java/README.md) |
| Spring Boot | Spring Boot 3 / 4 | Maven Central: `io.github.chenfyuan.dbollo:dbollo-spring-boot-starter` | Hot reload of `@Value` and `@ConfigurationProperties` | [sdk/java](sdk/java/README.md#spring-boot) |
| Python | Python 3.10+ | `pip install dbollo` | Sync and asyncio, YAML / JSON flattening | [sdk/python](sdk/python/README.md) |
| Node.js | Node.js 20+ | `npm install dbollo` | TypeScript, ESM + CommonJS, `for await` | [sdk/node](sdk/node/README.md) |

Every SDK supports SSE push, change callbacks, gray labels, access tokens and the local cache fallback. The Java, Python and Node.js SDKs are released together with the server and share its version number (from 1.2.0). The SDK READMEs are in Chinese.

**New apps require clients to send a token by default.** Create a token with the client scope under App settings → Access tokens and hand it to the SDK through the `DBOLLO_TOKEN` environment variable, as all the examples below do. Requests without one get 401; existing apps keep their setting when you upgrade. The [client auth guide](docs/CLIENT-AUTH.en.md) covers the three modes, every SDK's options and how to switch existing apps over.

### Go

```bash
go get github.com/Chenfyuan/dbollo/server/sdk/dbollo
```

```go
client, err := dbollo.New(dbollo.Options{
    Server:     "http://dbollo.internal:8080",
    App:        "order-service",
    Env:        "PRO",
    Namespaces: []string{"application", "risk-rules"},
    Token:      os.Getenv("DBOLLO_TOKEN"), // needed for secrets, or when the app requires client auth
    Labels:     []string{"canary"},         // optional, for label-based gray release
    CacheDir:   "/var/cache/dbollo",        // local cache used when the server is unreachable
    MaxBackoff: 30 * time.Second,           // longest reconnect wait (default 30s), reset after connecting
    IdleTimeout: 70 * time.Second,          // reconnect when the stream is silent this long (default 70s; the server sends a heartbeat every 20s), so a frozen replica can't hold the client
    RefreshInterval: 5 * time.Minute,       // safety-net re-fetch (default 5m, negative disables), catches up after a lost notification
})
if err != nil {
    log.Fatal(err)
}
defer client.Close()

port := client.Get("application", "server.port")
rules := client.Content("risk-rules") // raw content of json / yaml / text namespaces

client.OnChange(func(e dbollo.ChangeEvent) {
    log.Printf("namespace %s updated to v%d: %v", e.Namespace, e.Version, e.Changes)
})
```

### Java

The plain Java client has no third-party dependencies.

```xml
<dependency>
  <groupId>io.github.chenfyuan.dbollo</groupId>
  <artifactId>dbollo-client</artifactId>
  <version>1.4.0</version>
</dependency>
```

```java
DbolloClient client = DbolloClient.start(DbolloOptions.builder()
        .server("http://dbollo.internal:8080")
        .app("order-service")
        .env("PRO")
        .namespaces("application", "risk-rules")
        .token(System.getenv("DBOLLO_TOKEN"))
        .cacheDir(Path.of("/var/cache/dbollo"))
        .build());

int poolSize = client.getInt("application", "pool.size", 10);
String rules = client.getContent("risk-rules");
client.addChangeListener(e -> log.info("{} updated to v{}: {}", e.namespace(), e.version(), e.changedKeys()));
```

### Spring Boot

Add `io.github.chenfyuan.dbollo:dbollo-spring-boot-starter` and a few lines of configuration:

```yaml
spring.application.name: order-service
dbollo:
  server: http://dbollo.internal:8080
  env: PRO
  namespaces: application, risk-rules   # YAML / JSON namespaces are flattened into keys like risk.limits.qps
  token: ${DBOLLO_TOKEN:}
```

`@Value("${payment.timeout}")` fields and setters, and JavaBean-style `@ConfigurationProperties`, update automatically after a publish, and a `DbolloConfigChangedEvent` is published for your listeners. Values injected through constructors are set once at startup and are not hot-reloaded.

### Python

No third-party dependencies (PyYAML optional), with both a sync and an asyncio client. Install with `pip install dbollo` (or `pip install "dbollo[yaml]"`).

```python
from dbollo import DbolloClient

client = DbolloClient.start(
    server="http://dbollo.internal:8080",
    app="order-service",
    env="PRO",
    namespaces=["application", "risk-rules"],
    token=os.environ.get("DBOLLO_TOKEN"),
    cache_dir="/var/cache/dbollo",
)

pool_size = client.get_int("application", "pool.size", 10)
limits = client.flatten("risk-rules")       # YAML / JSON flattened to {"limits.qps": "100"}

@client.on_change("application")
def on_change(e):
    log.info("%s updated to v%d: %s", e.namespace, e.version, e.changed_keys)
```

### Node.js

Written in TypeScript with no runtime dependencies (uses the built-in `fetch`), shipped as both ESM and CommonJS. Install with `npm install dbollo`; each version carries npm provenance pointing back to this repository's GitHub Actions build.

```ts
import { DbolloClient } from 'dbollo';

const client = await DbolloClient.start({
  server: 'http://dbollo.internal:8080',
  app: 'order-service',
  env: 'PRO',
  namespaces: ['application', 'risk-rules'],
  token: process.env.DBOLLO_TOKEN,
  cacheDir: '/var/cache/dbollo',
});

const poolSize = client.getInt('application', 'pool.size', 10);
client.onChange((e) => console.log(`${e.namespace} updated to v${e.version}`, e.changedKeys));
for await (const e of client.changes('risk-rules')) reloadRules(client.getDocument('risk-rules'));
```

### HTTP (any language)

```bash
AUTH="Authorization: Bearer $DBOLLO_TOKEN"   # the app's client token

# Fetch config as JSON; If-None-Match is supported
curl -s -H "$AUTH" http://localhost:8080/v1/configs/order-service/PRO/default/application

# Fetch the raw document: properties / json / yaml / text
curl -s -H "$AUTH" http://localhost:8080/v1/configs/order-service/PRO/default/application/raw

# Subscribe over SSE (recommended). ns is name:knownReleaseId, comma-separated
curl -N -H "$AUTH" "http://localhost:8080/v1/watch?app=order-service&env=PRO&ns=application:0"

# Subscribe with long polling
curl -s -H "$AUTH" "http://localhost:8080/v1/notifications?app=order-service&env=PRO&ns=application:0&timeout=60"
```

Clients join gray releases with the query parameters `instance` (instance ID), `ip` and `labels`. Pass tokens as `Authorization: Bearer dbk_...` or `?token=`. When the app requires a token and the request has none (or a wrong one) the answer is 401; in warn mode the request is served with an `X-Dbollo-Auth-Warning` header.

For a linked public namespace, `configurations` is already merged, `releaseId` is a combined ID that changes when either side publishes, and an extra `layers` field lists the version of each layer. Clients that only compare `releaseId` need no changes.

### Open API (CI and scripts)

Create a token with the "Open API read-write and publish" scope under App settings → Access tokens:

```bash
TOKEN=dbk_xxx
BASE=http://localhost:8080/api/apps/order-service/envs/FAT/clusters/default/namespaces/application

curl -X PUT  -H "Authorization: Bearer $TOKEN" -d '{"value":"200"}' $BASE/items/pool.size
curl -X POST -H "Authorization: Bearer $TOKEN" -d '{"title":"published by CI"}' $BASE/publish
```

The full API list is in [Design · API reference](docs/DESIGN.md#9-接口一览) (Chinese).

### Webhooks

After a publish, gray release or rollback, Dbollo POSTs a JSON body to the configured URL. When a scheduled release does not run (blocked by a freeze or window, or its content went stale), it sends `release.schedule-failed` / `release.schedule-stale`. The metric gate and progressive rollouts add `release.gate-fail` and `release.rollout-*` events; see the [metric gate guide](docs/GATES.en.md#webhooks-audit-and-metrics).

> Webhooks may only reach public addresses by default: this host, internal networks and cloud metadata addresses are refused (checked when the hook is created and on every connection), and redirects are not followed. For an internal receiver, the server admin allows its range with `DBOLLO_WEBHOOK_ALLOW`.

| Header | Meaning |
| --- | --- |
| `X-Dbollo-Event` | Event name, same as `event` in the body, e.g. `release.publish` |
| `X-Dbollo-Delivery` | Unique ID of this notification, unchanged across retries; use it to deduplicate |
| `X-Dbollo-Signature` | `sha256=<hex>` of `HMAC-SHA256(secret, body)` when a secret is configured |

Notifications are written to the `webhook_deliveries` table in the same transaction as the change and delivered by any replica after commit, so they survive a crash of the replica that made the change: another replica takes over when the 60-second lease expires. Non-2xx responses and timeouts are retried after 1 s, 5 s, 30 s, 2 min, 10 min and 30 min, and marked failed after 7 attempts (about 43 minutes). Delivery is **at least once**, so deduplicate on `X-Dbollo-Delivery`; notifications may arrive out of order, so rely on `releaseId` in the body.

The delivery log under App settings → Webhooks (visible to app owners) shows each delivery's status, attempts, error and next retry time, with filters by status, URL and event and the full payload on expand. Failed or cancelled deliveries can be retried by hand with the same `X-Dbollo-Delivery`. Finished records are kept for 7 days. APIs: `GET /api/apps/{app}/webhook-deliveries` and `POST /api/apps/{app}/webhook-deliveries/{id}/retry`.

### AI assistants (MCP)

`dbollo mcp` is a read-only [MCP](https://modelcontextprotocol.io) server, so AI assistants such as Claude Desktop, Claude Code, Cursor and VS Code can look up apps, environments, namespaces, configuration, release history and the change history. It has no tool that edits, publishes or approves anything; it reads with your own Open API token or user, so Dbollo's permission checks apply, and secret values stay masked. It speaks stdio and Streamable HTTP:

```bash
claude mcp add dbollo -e DBOLLO_SERVER=http://localhost:8080 -e DBOLLO_TOKEN=dbk_xxx -- dbollo mcp
```

Client setup for Claude Desktop, Cursor and VS Code, the tool list and the masking rules are in the [MCP guide](docs/MCP.en.md).

## Configuration

| Flag | Environment variable | Default | Description |
| --- | --- | --- | --- |
| `-addr` | `DBOLLO_ADDR` | `:8080` | Listen address |
| `-data` | `DBOLLO_DATA` | `./data` | Data directory for `dbollo.db` and `master.key` (SQLite mode) |
| `-db` | `DBOLLO_DB` | empty (SQLite) | Database URL. Empty uses SQLite in the data directory; `mysql://user:pass@host:3306/db` or `postgres://user:pass@host:5432/db` enables multi-replica mode |
| `-master-key-file` | `DBOLLO_MASTER_KEY_FILE` | | Read the master key (64 hex characters) from a file, e.g. a mounted Kubernetes Secret |
| `-kms` | `DBOLLO_KMS` | | Keep the master key in Vault or AWS KMS instead: `vault-transit://KEY`, `vault-kv://PATH`, `awskms://KEY-ID-OR-alias/NAME?region=R`. See [key management](docs/KEYS.en.md) |
| `-previous-kms` | `DBOLLO_PREVIOUS_KMS` | | Older master keys, only to unwrap while moving to a new one or recovering |
| `-recovery-public-key` | `DBOLLO_RECOVERY_PUBLIC_KEY` | | RSA public key file(s) that also wrap every data key, for offline recovery (`dbollo keys gen-recovery-key`) |
| `-node-id` | `DBOLLO_NODE_ID` | hostname + random suffix | Replica name shown in `/api/cluster` and `/readyz` |
| `-advertise` | `DBOLLO_ADVERTISE` | | This replica's external address, for display only |
| `-client-auth-default` | `DBOLLO_CLIENT_AUTH_DEFAULT` | `enforce` | Client auth mode of new apps that do not choose one: `enforce` (clients need a token), `warn` (tokenless clients are served but flagged) or `off`; see the [client auth guide](docs/CLIENT-AUTH.en.md) |
| `-client-auth-min` | `DBOLLO_CLIENT_AUTH_MIN` | `off` | Every app runs at least in this mode. `warn` finds the tokenless clients of all apps at once; `enforce` requires tokens everywhere |
| `-shutdown-delay` | `DBOLLO_SHUTDOWN_DELAY` | `0` | On SIGTERM, fail `/readyz` and refuse new streams but keep serving this long before closing streams and exiting, so the load balancer drops this replica first; `5s` in the Kubernetes manifest |
| `-auth-config` | `DBOLLO_AUTH_CONFIG` | | YAML file with single sign-on providers (OIDC / OAuth2, CAS, LDAP); values may use `${VAR}` for secrets. See [docs/SSO.en.md](docs/SSO.en.md) |
| `-trusted-origins` | `DBOLLO_TRUSTED_ORIGINS` | none | Origins (such as `https://dbollo.example.com`, comma separated) besides the request's own `Host` and the single sign-on `publicUrl` whose browser requests may change data. Needed only when a reverse proxy rewrites `Host` and the browser sends no `Sec-Fetch-Site` |
| `-trusted-proxies` | `DBOLLO_TRUSTED_PROXIES` | `127.0.0.0/8,::1/128` | Addresses or CIDR ranges (comma separated) of your load balancers / reverse proxies. Only requests from them may set `X-Forwarded-For` / `X-Real-IP`, read right to left up to the first address not in the list; `none` trusts no proxy. The login limit counts per client address, so set this behind a proxy, or every user shares the proxy's address |
| `-webhook-allow` | `DBOLLO_WEBHOOK_ALLOW` | empty | Webhooks may only reach public addresses by default; this host, internal networks and link-local addresses (including cloud metadata at `169.254.169.254`) are refused. List the addresses or ranges of internal receivers here, e.g. `10.20.0.0/16`; `private` allows every internal range |
| `-prometheus-url` | `DBOLLO_PROMETHEUS_URL` | empty | Prometheus base URL of the metric gates' `default` source; see [docs/GATES.en.md](docs/GATES.en.md) |
| `-metric-sources` | `DBOLLO_METRIC_SOURCES` | empty | YAML file for several metric sources or sources that need authentication; the console can only pick these, never enter an address |
| `-db-wait` | `DBOLLO_DB_WAIT` | `0` | At startup, retry an unreachable database with backoff for up to this long before exiting; `0` waits forever. Meanwhile `/livez` answers 200 and `/readyz` 503 |
| `-demo` | | `false` | Load demo data into an empty database |
| `-version` | | | Print the version |
| | `DBOLLO_ADMIN_PASSWORD` | one-time, in the log | Password of the `admin` user created on first start. When unset, a one-time password is printed to the log and must be changed at the first sign-in (`-demo` uses `admin123`) |
| | `DBOLLO_LOGIN_MAX_FAILURES` | `5` | Wrong passwords in a row before an account is locked; `0` turns locking off |
| | `DBOLLO_LOGIN_LOCK_MINUTES` | `15` | How long a locked account stays locked |
| | `DBOLLO_MASTER_KEY` | generated | Master key for secrets, 64 hex characters; when set, `master.key` is not read. Required with MySQL / PostgreSQL unless `-kms` is set (or use `-master-key-file`). All replicas must share it; a replica that cannot unwrap the data keys refuses to start |
| | `DBOLLO_KEY_REFRESH` | `10s` | How often a replica rereads the data keys (rotation is picked up within this) |
| | `DBOLLO_EVENT_POLL` | `100ms` | How often a replica reads other replicas' change events; caps cross-replica push latency |
| | `DBOLLO_WEBHOOK_POLL` | `1s` | How often to look for due webhooks left by other replicas or waiting for retry; this replica's own notifications go out right after commit |
| | `DBOLLO_TZ` | `Asia/Shanghai` | Default time zone for new release windows (each window can set its own) |

> ⚠️ In production, keep the admin password safe and back up `master.key` (or use `DBOLLO_MASTER_KEY`, or Vault / AWS KMS with `-kms`). If the master key is lost and there is no recovery key, encrypted secrets cannot be decrypted. Rotating keys, moving to Vault or KMS, upgrading from 1.2 and recovery: [key management](docs/KEYS.en.md).

## Operations

- **Probes:** `GET /livez` only checks that the process answers (Kubernetes liveness). `GET /readyz` is 503 only while a replica starts (waiting for its database) or drains (readiness and load balancers). Both stay 200 while the database is down: replicas keep serving what they hold in memory, the body says `"db":"down"` and `dbollo_db_up` is 0, so alert on that metric. `/healthz` equals `/readyz` for existing load balancer setups; it no longer fails when the database is down and no longer returns database error text.
- **Metrics:** `GET /metrics` in Prometheus format: requests, config fetches, 304s, releases, push events, current subscribers, and sent / failed / pending webhooks. Multi-replica mode adds `dbollo_leader` and `dbollo_cluster_events_received_total`. Go runtime gauges: `go_goroutines`, `go_memstats_heap_inuse_bytes`, `go_memstats_sys_bytes`, `go_gc_cycles_total`, `go_gc_pause_seconds_total`, `go_gc_pause_max_recent_seconds`.
- **Cluster status:** `GET /api/cluster` (admins) lists replicas, liveness, the current leader and subscriber counts.
- **Backup:** for SQLite, stop the server and copy the data directory, or run `sqlite3 dbollo.db ".backup backup.db"` while it runs. For MySQL / PostgreSQL use their own tools, and keep the master key safe. `dbollo export` / `dbollo import` also copy apps one by one, to recover a deleted app or move to a new cluster; see [export and import](docs/BACKUP.en.md) for the steps and a recovery drill.
- **Rolling upgrades:** restart replicas one at a time. Migrations run under a database lock at startup, so they run once even if replicas start together.
- **Graceful shutdown:** on `SIGINT` / `SIGTERM` all push connections are closed and clients reconnect.
- **Reverse proxies:** SSE needs buffering off, e.g. `proxy_buffering off;` and a long enough `proxy_read_timeout` for `/v1/watch` in Nginx.
- **Account recovery:** `dbollo reset-password -user NAME [-data DIR | -db URL] [-password-stdin]` sets a password straight in the database.

### Upgrading from 1.3

1.4.0 fixes the 3 high and 6 medium findings of the security check. These may need a change:

1. **With OIDC, OAuth2 or CAS sign-in, `publicUrl` is required.** Without it the server refuses to start. Set it to the address people open the console at, the same on every replica; see [single sign-on](docs/SSO.en.md). LDAP-only setups are not affected.
2. **Clients need a client token.** Programs that read configuration with an Open API or alerts token get 401 in enforce mode and no secret values otherwise; give them a client token.
3. **Syncing secret keys through the API needs editor rights in the source environment.** The console never selected secret keys for sync, so it is not affected.
4. **With several single sign-on providers, an account only takes sign-ins from the provider that created it.** A user of the same name in another provider is refused. When they are the same people, set `linkProviders` on that provider; see [single sign-on](docs/SSO.en.md#same-names-in-several-providers).
5. **Group rules match by the full name.** When the identity system sends DNs or paths (AD's `memberOf`, Keycloak with Full group path on), rules in `adminGroups`, `allowedGroups` and `roles` that name only the short name no longer match, and admins lose the flag at their next sign-in. Write the full DN or path; where only admins create groups, `shortGroupNames: true` keeps the old matching.
6. **OIDC with `email` as the user name needs a verified address** (`email_verified` is `true`). If your identity system sends no such claim, set `allowUnverifiedEmail: true`.
7. **Scripts that call the API with a session cookie must send `Content-Type: application/json`.** A cookie-carrying write that is not JSON gets 415; scripts using an Open API token are not affected. Browser writes from another site (sibling subdomains included) get 403. If a reverse proxy rewrites `Host`, add the console address to `DBOLLO_TRUSTED_ORIGINS` (`publicUrl`, when set, is trusted already).

### Upgrading from 1.2

1.3 changes three things that may need a setting when you upgrade:

1. **Kubernetes probes.** Point readiness at `/readyz` and liveness at `/livez` (the manifest in `deploy/kubernetes` already does). `/healthz` stays and behaves like `/readyz`, so it no longer fails while the database is down; if you used it to notice database outages, alert on the new metric `dbollo_db_up` instead.
2. **Behind a load balancer or reverse proxy, set `DBOLLO_TRUSTED_PROXIES`.** Only `X-Forwarded-For` from this host is trusted by default. Without it, every user shares the proxy's address in the login limit, and 30 wrong passwords lock out sign-ins through that proxy for 15 minutes. The server log names the address that sent forwarding headers without being trusted.
3. **Webhooks to internal addresses need to be allowed.** Webhooks may only reach public addresses by default. Existing webhooks pointing at internal or local addresses fail after the upgrade, and the delivery log says they were blocked; allow the receivers' ranges with `DBOLLO_WEBHOOK_ALLOW`.

### Upgrading from 1.1

1.2 added account management and per-environment permissions. The database is migrated at startup. Three things change for people already using Dbollo:

1. **Editors lose write access to protected environments.** On PRO (and any environment marked protected), app editors can only read. Before or right after upgrading, owners grant editor on PRO to the people who need it (App settings → Members → Adjust), or an admin turns protection off for that environment. Owners and Open API write tokens are not affected.
2. **`admin123` has to go.** If the `admin` user still has the old default password, the console asks for a new one at the next sign-in and allows nothing else until then. Password rules now also refuse a short list of common passwords such as `admin123`.
3. **Mixed versions during a rolling upgrade.** Replicas still on 1.1 do not know about environment grants, so finish the rollout before relying on them.

Tokens limited to one environment now see only that environment in search, the audit log, change requests, schedules and freezes.

## Performance

A fuller, reproducible benchmark is in the **[benchmark report](docs/BENCHMARK.en.md)**: separate processes, up to 15,000 SSE connections, a bare `net/http` baseline and a CPU profile, with scripts in [`bench/`](bench/). With Dbollo limited to 2 CPU cores, one publish reached 10,000 subscribers with p99 83–113 ms, each connection used about 40 KB, 10,000 idle connections used 0.01–0.02 cores and the longest GC pause was under 3 ms.

The table below is the older in-process test (`make load`).

Measured on one 4-core cloud VM with the server, the database and the load generator on the same machine (`make load`, `make load-cluster`). 2,000 SSE subscribers, one publish, time until every subscriber has the push (including the publish call itself). Fetches use 32 concurrent workers.

| Deployment | Push p50 | Push p99 | Config fetch | Fetch with 304 |
| --- | --- | --- | --- | --- |
| SQLite, single node | 16.8 ms | 22.3 ms | ~50,000 req/s | ~61,000 req/s |
| PostgreSQL 17, 1 replica | 40.4 ms | 46.3 ms | ~46,000 req/s | ~59,000 req/s |
| PostgreSQL 17, 3 replicas | 45.5 ms | 86.6 ms | ~54,000 req/s | ~64,000 req/s |
| MySQL 8.4, 1 replica | 31.6 ms | 37.2 ms | ~50,000 req/s | ~60,000 req/s |
| MySQL 8.4, 3 replicas | 54.4 ms | 117.5 ms | ~53,000 req/s | ~60,000 req/s |

- With three replicas, subscribers are spread evenly. The publish lands on one replica and the other two pick it up on their next event poll (every 100 ms by default); measured cross-replica wake-up is about 30 ms.
- The three replicas and the database shared one 4-core machine and one process, so fetch throughput did not grow with replicas. In a real deployment fetches are answered from each replica's memory cache, so throughput should grow roughly with the number of replicas.
- Push latency to a single subscriber is about 1 ms.
- Failover (automated test with 3 processes behind a load balancer): after killing the replica the Go SDK was connected to, the SDK reconnected to another replica in about 1 second and received the next publish. After killing the leader, another replica took over within the 10-second lease.

For reference, Apollo scans its database for new releases once per second by default. These numbers show orders of magnitude only; real results depend on hardware and network. Larger scales are covered in the [benchmark report](docs/BENCHMARK.en.md).

## Dbollo vs Apollo

| | Dbollo | Apollo |
| --- | --- | --- |
| Deployment | 😄 One binary serves every environment, with SQLite embedded by default; no MySQL needed | 😢 A Config / Admin Service set per environment, plus Portal, Meta Server and Eureka; four environments need at least 5 databases |
| Push | 😄 In-process events + SSE: about 1 ms to a single subscriber, about 30 ms across replicas | 😢 Scans the database every second by default, so up to about 1 s late, with every Config Service polling the database |
| Gray release | 😄 Percentage (stable buckets), IP / CIDR and instance labels | 😢 Exact match on IP, label or AppId only; no percentage rollout |
| Publish validation | 😄 Syntax + JSON Schema (types, ranges, required keys); invalid config cannot be published | 😢 Only checks that the format parses; wrong types or ranges still go out |
| Secrets | 😄 AES-256-GCM at rest, masked in the console, every reveal audited | 😢 Stored and shown in plain text |
| Rollback | 😄 To any earlier version, optionally restoring the draft | 😢 Only to the previous version in the UI |
| Approval | 😄 Change requests, no self-approval, requests expire when the draft changes, full audit trail | 😢 Release review only, without requests or expiry checks |
| Console | 😄 React 18 + TypeScript + shadcn/ui, light and dark themes | 😢 AngularJS 1.x |

The table lists only features both projects have where Dbollo does better. Apollo has years of large-scale production use and a larger community, an official .NET client and more community SDKs; both projects have single sign-on, and both can sync configuration between environments. In these areas Apollo is more mature or on par with Dbollo. The full analysis of Apollo is in the [design doc](docs/DESIGN.md#1-apollo-分析) (in Chinese).

## Migrating from Apollo

`dbollo import-apollo` copies Apollo's apps, environments, clusters, namespaces (public namespaces and their associations included) and **released** configuration into Dbollo in one command. You can preview before importing, and you can run it again and again: a re-run only carries over what changed in Apollo since.

### Importing configuration

There are three ways to read Apollo; pick one:

| Source | Flags | When to use it |
| --- | --- | --- |
| ConfigDB | `--apollo-db ENV=DSN`, one per environment | The best choice when you can reach Apollo's databases. A read-only account is enough, and it knows exactly which app owns each public namespace |
| Open API | `--apollo-portal URL --apollo-token TOKEN` | When you can't get database access. Create the token in Apollo's Open Platform authorization page and grant it the apps to import |
| Snapshot file | `--snapshot FILE` | When Apollo and Dbollo can't reach each other. Export with `--export FILE` on a machine that reaches Apollo, copy the file over, then import |

```bash
export DBOLLO_PASSWORD=...   # password of the Dbollo user, admin by default (--user)

# 1. Preview: compare only, write nothing
dbollo import-apollo \
  --apollo-db DEV=mysql://reader:***@10.0.0.5:3306/ApolloConfigDB \
  --apollo-db PRO=mysql://reader:***@10.0.1.5:3306/ApolloConfigDB \
  --server http://dbollo.internal:8080 --dry-run

# 2. When it looks right, run again without --dry-run. Re-run any time to sync changes
```

The output lists the apps, clusters, namespaces and associations to create, and the result for each namespace instance: would publish, published, waiting for approval, unchanged, skipped or failed, with the keys added, changed and removed. The exit code is 1 when anything failed, and `--report FILE` also saves the report as JSON.

How things map:

| Apollo | Dbollo |
| --- | --- |
| AppId | App ID, lower-cased by default (`SampleApp` → `sampleapp`); rename with `--app-map SampleApp=sample-app` |
| Environment | Environment of the same name; map with `--env-map PROD=PRO`. Environments missing in Dbollo are an error unless you add `--create-envs` |
| Cluster | Cluster of the same name, created when missing |
| Private namespace | Namespace of the same name, suffix kept (e.g. `datasource.json`). properties, json and yaml / yml keep their format; xml and txt become text |
| Public namespace and association | Public namespace and linked override; the association's release becomes the Dbollo override layer |
| Latest active release | Written as the draft and published as a new release whose comment records Apollo's release name and time |
| Item comments | Item comments |

Useful flags: `--apps` and `--envs` import a subset; `--no-publish` only writes drafts; `--secret-keys default` marks password- and token-like keys as secrets. Secrets can only be read by clients with a token, so set up the app's tokens first. New apps get the server's default client auth mode (enforce out of the box), so their clients need a token; pass `--client-auth warn` or `off` to start them in another mode. Existing apps are not touched. See `dbollo import-apollo -h` for every flag.

What keeps an import safe:

- It writes through Dbollo's management API, so permissions, validation, the audit log, push and webhooks all apply, on a single node or a cluster alike.
- Each namespace's draft is replaced as a whole, then published. A namespace that already matches Dbollo's current release gets no new release, so re-runs don't pile up versions.
- A namespace with unpublished edits in Dbollo is skipped; add `--overwrite-drafts` once you're sure they can go.
- Namespaces that require approval get a release request. Releases blocked by a release window or a change freeze are reported as failed, with the draft already written.
- Apollo is only queried, never changed. Snapshot files hold plaintext configuration; they are written with mode 0600, so delete them when you're done.

### What is not imported, and what differs

- Gray branches and unpublished edits: only the latest active release is imported, and the report points out both cases.
- Users, permissions, Open API tokens and release history.
- Keys Dbollo can't store (it allows letters, digits and `_ . - : [ ] / @`): the namespace fails by default; `--skip-invalid-keys` drops those keys instead.
- When an Apollo association publishes JSON or YAML, it replaces the public document as a whole. Dbollo merges the two deeply, so fields only the public layer has are kept. The report asks you to check these.
- Apollo associations apply per environment and cluster; Dbollo associations apply to the whole app, so every environment gets the public configuration.
- Through the Open API of Apollo before 2.5, the owner of a public namespace can't be read. If only one app has it, that app is assumed to own it, with a warning. If several apps have it, name the owner with `--public-owner TEST1.redis=InfraCommon`, or use `--apollo-db`.

### Tested against a real Apollo

[`deploy/apollo-e2e/run.sh`](deploy/apollo-e2e/) starts Apollo 2.4.0 with two environments (DEV and PRO) in Docker, and seeds 4 apps, 6 formats, public namespaces with overrides, an extra cluster, a gray branch and an unpublished edit. It then imports into two fresh Dbollo instances, one through the Open API and one from the ConfigDBs, and compares what clients get from both sides. 33 of the 35 namespace instances match exactly; the other 2 are the expected differences listed above (a skipped key and a deep-merged YAML association). A second import changes nothing. Only Apollo 2.4.0 has been tested; the ConfigDB tables and columns the importer reads also exist in Apollo 1.x, but that hasn't been tested.

### Switching clients

Apollo clients can't talk to Dbollo directly (the client APIs differ), so apps move to a Dbollo SDK:

| Apollo | Dbollo |
| --- | --- |
| Portal / Open API token | Console / "Open API read-write and publish" token |
| Java client, `@Value` hot reload | Java SDK, Spring Boot starter |
| `@ApolloConfigChangeListener` | `addChangeListener` / `DbolloConfigChangedEvent` |
| Gray rules | Gray release (percentage also supported) |
| Release review | Release approval |

1. Import the configuration with `import-apollo` and check it in the console.
2. Switch each app's client dependency to a Dbollo SDK, verify with a gray release in a test environment, then move environment by environment.
3. Treat Apollo as the source of truth during the switch: run the import again to bring over changes made in Apollo. Once every app has moved, stop making changes in Apollo.

## Testing

```bash
make test           # go vet + all Go tests with the race detector + console type check and unit tests
make test-postgres  # all Go tests on PostgreSQL, including cluster and failover (DB_POSTGRES sets the URL)
make test-mysql     # all Go tests on MySQL (DB_MYSQL sets the URL)
make test-java      # Java SDK unit tests + integration tests against a real server (JDK 17+, Maven)
make test-python    # Python SDK tests (Python 3.10+; pip install -e "sdk/python[test]" first)
make test-node      # Node.js SDK tests (Node.js 20+)
make load           # local load test
make load-cluster   # three-replica load test; set DBOLLO_TEST_DB
make bench          # full benchmark in docs/BENCHMARK.en.md (separate processes, Docker for PostgreSQL / MySQL)
```

Every push to `main` runs 10 GitHub Actions jobs: server and console; all Go tests on MySQL 8.4 and on PostgreSQL 17 (including cluster and 3-process failover tests); single sign-on against real Keycloak, CAS and OpenLDAP ([`deploy/sso-dev`](deploy/sso-dev)); the Java SDK (Java 17 + Spring Boot 3.5, Java 21 + Spring Boot 4.2); the Python SDK (3.10, 3.13); and the Node.js SDK (20, 22). SDK integration tests run against a real server built from the repository.

| Area | Coverage |
| --- | --- |
| core | Publish and fetch, schema blocking, secret encryption / masking / auth, rollback to any version, percentage gray distribution, approval flow, roles and tokens, cluster fallback, compare and sync, search, public namespace merge and push, release windows, freezes, scheduled releases, full publish during gray, migrations, webhook outbox and crash takeover |
| httpapi | Full console flow, SSE and long-poll push, webhook signatures and delivery IDs, 409 on freeze and emergency release, scheduled release execution, password change |
| cluster | Cross-replica push, shared instance list, single leader and takeover, scheduled release runs once, concurrent startup and publishes, refusing a mismatched master key, 3-process failover |
| sso | Config parsing and `${VAR}`, group to role mapping, claims, CAS responses; full OIDC / OAuth2 / CAS flows against a fake identity system (forged callback, state reuse, wrong nonce, off-site redirect); LDAP against OpenLDAP; real Keycloak, CAS and OpenLDAP in `deploy/sso-dev` |
| keys | Importing a 1.1 database, online rotation and background re-encryption (interrupted and resumed, one runner at a time, second replica loading the new key), destroy refusals, moving between master keys, recovery key; Vault Transit / KV and AWS KMS against real Vault and LocalStack in CI |
| formats | properties round trips, validation of each format, diffs, JSON / YAML / text merge |
| SDKs | Go, Java (27 tests), Python (28), Node.js (30): gray push, secrets and tokens, long polling, auth, starting from cache while the server is down and reconnecting, push latency |
| web | Path escaping, gray rule and release window descriptions, time formatting, error objects |

## Project layout

```
dbollo/
├── server/                    # Go server (module github.com/Chenfyuan/dbollo/server)
│   ├── cmd/dbollo/            # entry point
│   ├── internal/core/         # domain: publish, gray, approval, public namespaces, release controls, auth, audit, webhooks
│   ├── internal/formats/      # format parsing, JSON Schema validation, diffs, merges
│   ├── internal/push/         # in-process push hub (cross-replica relay lives in core's event table)
│   ├── internal/secure/       # encryption, sessions, tokens
│   ├── internal/httpapi/      # HTTP API and metrics
│   ├── internal/apolloimport/ # dbollo import-apollo: importing from Apollo
│   ├── internal/mcpserver/    # dbollo mcp: read-only MCP server for AI assistants
│   ├── internal/webui/        # embedded console build
│   └── sdk/dbollo/            # Go SDK
├── sdk/java/                  # Java SDK and Spring Boot starter (Maven)
├── sdk/python/                # Python SDK (sync + asyncio)
├── sdk/node/                  # Node.js SDK (TypeScript, ESM + CommonJS)
├── web/                       # React + TypeScript console (shadcn/ui + Tailwind)
├── deploy/                    # docker-compose and Kubernetes multi-replica examples, Apollo import end-to-end test
├── docs/                      # design doc and screenshots
├── scripts/dist.sh            # multi-platform release archives
├── Dockerfile
└── Makefile
```

## FAQ

<details>
<summary><b>Can Apollo clients connect to Dbollo?</b></summary>

No. Dbollo's long polling follows Apollo's idea, but the paths and parameters differ. Use a Dbollo SDK or call the HTTP API directly. Configuration can be imported in one go with `dbollo import-apollo`; see [Migrating from Apollo](#migrating-from-apollo).
</details>

<details>
<summary><b>Is single-node SQLite fine for production?</b></summary>

It suits setups that can tolerate the config server being down for a while. SQLite mode has no HA: while the server is down nobody can publish, but running apps are unaffected and new apps start from the SDK's local cache. For HA, set `DBOLLO_DB` to MySQL or PostgreSQL and run several replicas.
</details>

<details>
<summary><b>What happens to my apps if Dbollo goes down?</b></summary>

Running apps keep the config they have in memory; newly started apps read the last known config from the local cache (`CacheDir` / `cache_dir`). SDKs reconnect automatically and catch up when the server is back. By default the Spring Boot starter refuses to start when neither the server nor the cache has the config; set `fail-fast: false` to change that.
</details>

<details>
<summary><b>What if I lose the master key?</b></summary>

With an offline recovery key (`-recovery-public-key`), recover everything onto a new master key with `dbollo keys rewrap` and the recovery private key, as described in [key management](docs/KEYS.en.md#backup-and-recovery). Without one, encrypted secrets can no longer be decrypted and must be entered again. Store the master key safely and separately from database backups, or keep it in Vault / AWS KMS.
</details>

<details>
<summary><b>Why SSE instead of WebSocket or gRPC?</b></summary>

SSE is a plain HTTP response: it passes through most proxies and gateways, works with curl, and has reconnection built in. The one thing to remember is to turn off proxy buffering. When SSE doesn't get through, the Java, Python and Node.js SDKs fall back to long polling; the Go SDK uses SSE only and reconnects automatically.
</details>

<details>
<summary><b>How many clients can one instance handle?</b></summary>

With Dbollo limited to 2 CPU cores, 10,000 concurrent SSE subscribers were measured at 83–113 ms p99 push latency and about 0.4 GB of memory, and 15,000 on SQLite at 131 ms p99; see the [benchmark report](docs/BENCHMARK.en.md). Fetches are served from memory, with the encoded response cached per release, at roughly 50,000–60,000 per CPU core per second. Run several replicas to spread more connections.
</details>

<details>
<summary><b>Do concurrent writes conflict in multi-replica mode?</b></summary>

No. Write transactions are serialized in the database, so version numbers never collide. Publishing is a low-frequency operation; in tests, 4 replicas doing 40 edits and publishes at once produced complete, consistent results.
</details>

<details>
<summary><b>Is single sign-on supported?</b></summary>

Yes: OIDC / OAuth 2.0 (Keycloak, Okta, Azure AD and others), CAS and LDAP / Active Directory, several at once. Accounts are created on first sign-in, groups map to admin and app roles, and Dbollo's own password login can be limited to admins. Everything company-specific goes in a YAML file you fill in yourself. See the [single sign-on guide](docs/SSO.en.md).
</details>

## Status and roadmap

Dbollo is a new project. 1.0.0 was released on 2026-12-18, and later work is listed under "Unreleased" in the [CHANGELOG](CHANGELOG.md) (Chinese). Current status:

- The server, the console and all four SDKs have automated tests, and CI passes on SQLite, MySQL and PostgreSQL.
- The three-replica docker-compose example has been run end to end (PostgreSQL + 3 replicas + Nginx: a publish on one replica reached an SSE subscriber on another).
- The repository's Dockerfile and three-replica Kubernetes manifest have been tested on single-node k3s ([deployment test report](docs/DEPLOY-TEST.en.md)); multiple nodes, Ingress and cloud load balancers have not been verified on a real cluster.
- Console pages added after 1.0 (public namespaces, release controls, account settings, webhook deliveries) have passed type checks, unit tests, builds and API smoke tests, but have not been reviewed page by page in a browser.
- From 1.2.0 the Docker image is published to ghcr.io by the tag-triggered Publish workflow. The same workflow publishes the Java, Python and Node.js SDKs to Maven Central, PyPI and npm; until those publishing accounts are set up, install the SDKs from source as described in each SDK README.

Known limitations:

- SQLite mode has no high availability; the client-side cache keeps apps running through short server outages.
- In multi-replica mode writes are serialized, and the database's own availability is up to MySQL / PostgreSQL replication or a managed service.
- In multi-replica mode, changes from other replicas are pushed within one event poll (100 ms by default). When a replica is killed, its clients wait for the SDK to reconnect (about 1 second for the first retry). When a replica hangs without closing the connection, the SDK moves on after 70 seconds of silence on the stream.
- Webhooks are delivered at least once, so rare duplicates are possible, and different notifications may arrive out of order.
- Publishing a public namespace fires webhooks only for the app that owns it, not for linked apps (client push is unaffected).
- Merged JSON output is sorted by key; comments on overridden YAML nodes are not kept.
- Scheduled releases are checked every second, so timing is accurate to about 1 second. Releases that came due while the server was down run after it starts (windows and freezes are still checked).
- Changing a password signs that user out everywhere else at once, on every replica. Access tokens are not affected; revoke them separately if needed.

Roadmap:

- [x] MySQL / PostgreSQL storage and multi-replica deployment
- [x] Public namespaces with linked overrides
- [x] Java SDK and Spring Boot integration
- [x] Python and Node.js SDKs
- [x] Scheduled releases, release windows and change freezes
- [x] Reliable webhook delivery and delivery log
- [x] Password change in the console
- [x] Import configuration from Apollo (`dbollo import-apollo`)
- [x] Single sign-on: OIDC / OAuth2, CAS, LDAP ([guide](docs/SSO.en.md))
- [x] Read-only MCP server for AI assistants (`dbollo mcp`)
- [x] Account management (disable, delete, reset, lockout) and per-environment permissions
- [x] Publish a Docker image (ghcr.io)
- [x] Export and import configuration by app and environment (`dbollo export` / `dbollo import`, [guide](docs/BACKUP.en.md))
- [ ] Publish SDKs to Maven Central, PyPI and npm (workflow ready, accounts pending)

1.4 metric gates and 2.0 AI configuration (details, order and estimates in the [roadmap](docs/ROADMAP.en.md)):

- [x] 1.4 Metric gate: pause or abort a gray release on Prometheus metrics or alerts ([guide](docs/GATES.en.md))
- [x] 1.4 Progressive rollout: step up automatically, gated at each step
- [x] 2.0 AI namespace types `prompt` and `model-route` ([guide](docs/AI-CONFIG.en.md))
- [x] 2.0 Version labels `stable` / `canary` ([guide](docs/AI-CONFIG.en.md#release-tags))
- [ ] 2.0 Outcome reporting from SDKs, gray releases gated on quality, cost, latency and errors
- [ ] 2.0 Evaluation gate before release, with results on the change request
- [x] 2.0 Model API key expiry reminders ([guide](docs/AI-CONFIG.en.md#model-api-key-expiry-reminders))
- [ ] 2.0 Call quotas and cost caps per app and environment
- [x] 2.0 MCP tool that explains where a value comes from (`explain_value`)
- [x] 2.0 Per-key change history (console, Open API, MCP `get_key_history`)
- [x] 2.0 `mcp:draft` tokens that can only edit drafts and submit requests ([guide](docs/MCP.en.md#letting-an-agent-edit-drafts---drafts))
- [ ] 2.0 Config version on OpenTelemetry / Langfuse traces

## Contributing

Issues and pull requests are welcome. See [CONTRIBUTING.md](CONTRIBUTING.md) for the development setup, code style and workflow. Run `make test` before submitting, and format Go code with `gofmt`.

## Security

Please don't report security problems in public issues. See [SECURITY.md](SECURITY.md) for how to report them privately.

## License and acknowledgements

Dbollo is licensed under the [Apache License 2.0](LICENSE).

Dbollo's model and much of its design were inspired by [Apollo](https://github.com/apolloconfig/apollo). Thanks to the Apollo team and community for their years of work.

## Star History

<a href="https://www.star-history.com/#Chenfyuan/dbollo&Date">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/svg?repos=Chenfyuan/dbollo&type=Date&theme=dark" />
    <source media="(prefers-color-scheme: light)" srcset="https://api.star-history.com/svg?repos=Chenfyuan/dbollo&type=Date" />
    <img alt="Star History Chart" src="https://api.star-history.com/svg?repos=Chenfyuan/dbollo&type=Date" />
  </picture>
</a>

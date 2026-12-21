# Contributing to Dbollo

English · [简体中文](CONTRIBUTING.zh-CN.md)

Thanks for taking the time to help. Bug reports, documentation fixes, tests and code are all welcome.

## Before you start

- **Bugs**: open an issue with the version (`dbollo -version`), storage (SQLite / MySQL / PostgreSQL), steps to reproduce, and what you expected.
- **New features**: open an issue first and describe the problem you want to solve. Agreeing on the design before you write code saves everyone time.
- **Security issues**: do not open a public issue. See [SECURITY.md](SECURITY.md).

## Development setup

| Part | Needs |
| --- | --- |
| Server and console | Go 1.26+, Node.js 20+ |
| Java SDK | JDK 17+, Maven 3.9+ |
| Python SDK | Python 3.10+ |
| Node.js SDK | Node.js 20+ |
| HA tests (optional) | A MySQL 8 or PostgreSQL 13+ you can create databases in |

```bash
git clone https://github.com/Chenfyuan/dbollo.git
cd dbollo
make build                  # build the console, then bin/dbollo
./bin/dbollo -demo          # http://localhost:8080, admin / admin123 (demo only)

# Console with hot reload
cd web && npm ci && npm run dev
```

## Project layout

| Path | What lives there |
| --- | --- |
| `server/internal/core` | Domain logic: releases, gray, approvals, public namespaces, release controls, permissions, audit, webhooks |
| `server/internal/httpapi` | HTTP API, SSE / long polling, metrics |
| `server/internal/formats` | Parsing, JSON Schema validation, diff and merge |
| `server/sdk/dbollo` | Go SDK |
| `sdk/java`, `sdk/python`, `sdk/node` | The other SDKs |
| `web` | React + TypeScript console |
| `docs/DESIGN.md` | Design document (Chinese) |

## Making a change

1. Create a branch from `main`.
2. Keep each pull request to one topic. Large changes are easier to review in steps.
3. Add or update tests for what you change. Behaviour that touches storage should pass on SQLite and, where it matters, on MySQL and PostgreSQL.
4. Run the checks for the parts you touched:

   ```bash
   make test              # go vet, Go tests with the race detector, console type check and unit tests
   make test-postgres     # or make test-mysql, when you touch storage or clustering
   make test-java         # make test-python / make test-node for SDK changes
   ```

5. Update the docs when behaviour changes: the READMEs (keep the four languages in step, or say in the PR which ones still need a translation), `docs/DESIGN.md`, the SDK READMEs and the `[未发布]` (Unreleased) section of `CHANGELOG.md`.
6. Open a pull request against `main` and fill in the template. CI runs nine jobs and all of them need to pass.

## Code style

- **Go**: `gofmt` and `go vet` clean. Prefer the standard library; a new dependency needs a reason in the PR.
- **TypeScript**: strict mode, `tsc -b` clean. Follow the style of the surrounding components.
- **Java / Python / Node SDKs**: no third-party runtime dependencies. Keep the APIs of the four SDKs consistent, and keep the local cache file format shared between them.
- **Database changes**: add a migration, never edit an old one, and make it work on all three databases.
- **Compatibility**: the client API under `/v1/*` and the cache file format are used by deployed applications. Changes there must stay backward compatible.

## Commit messages

Short and descriptive, with a type prefix: `feat:`, `fix:`, `docs:`, `test:`, `refactor:`, `chore:`. Chinese or English are both fine.

```
fix: keep gray release when rolling back with "keep gray" selected
```

## Releasing

Push a tag such as `v1.1.0`, or create a release with a new tag on GitHub. The Release workflow runs the tests, builds the archives for linux/amd64, linux/arm64, darwin/amd64, darwin/arm64 and windows/amd64 with `SHA256SUMS`, and attaches them to the release (creating it if needed). Tags with a hyphen, such as `v1.1.0-rc.1`, are marked as pre-releases. To rebuild an existing release, run the Release workflow by hand and enter its tag. Every push to `main` also builds the archives as workflow artifacts.

The same tag also triggers the Publish workflow. It runs the full CI first, then publishes the Java SDK to Maven Central, the Python SDK to PyPI and the Node.js SDK to npm, and pushes linux/amd64 + linux/arm64 images to `ghcr.io/chenfyuan/dbollo`. SDK versions are taken from the tag (`scripts/set-sdk-version.sh`); pre-release tags only push the image. Running Publish by hand is a dry run by default: it builds and checks everything but uploads nothing. The one-time account setup is described in [docs/PUBLISHING.md](docs/PUBLISHING.md) (Chinese).

## License

By contributing, you agree that your contributions are licensed under the [Apache License 2.0](LICENSE), the same license as the project.

# Dbollo MCP server (read-only)

**English** · [简体中文](MCP.md)

`dbollo mcp` is a [Model Context Protocol](https://modelcontextprotocol.io) (MCP) server that lets AI assistants such as Claude Desktop, Claude Code, Cursor and VS Code look things up in Dbollo: apps, environments, clusters, namespaces, current configuration, release history, diffs between releases, environment comparisons and the change history.

It is **read-only**: there is no tool that edits, publishes, rolls back, gray-releases or approves anything. Changes still go through the console or the Open API.

Things you can ask your assistant:

- "What is order-service's timeout in PRO right now, and who changed it last?"
- "Compare order-service between UAT and PRO. Which keys differ?"
- "Which apps point at `mysql-dev.internal`?"
- "What did payment-gateway publish yesterday, and what changed from the previous release?"
- "Which release requests are waiting for approval?"

## Contents

- [Security model](#security-model)
- [Credentials](#credentials)
- [Running it](#running-it)
- [Client setup](#client-setup)
- [Letting an agent edit drafts (--drafts)](#letting-an-agent-edit-drafts---drafts)
- [Tools](#tools)
- [Masking](#masking)
- [Options](#options)
- [Known limitations](#known-limitations)
- [Testing](#testing)

## Security model

- **Read-only by default.** All 15 tools are marked read-only (`readOnlyHint`). The draft tools only exist with `--drafts`, see [Letting an agent edit drafts](#letting-an-agent-edit-drafts---drafts). The server's internal HTTP client lets only GET requests out and refuses every other method before it is sent. The one exception is `POST /api/login`, used when you sign in with a user name and password.
- **Permissions follow the caller.** The server reads Dbollo through its management API (`/api`) with the caller's own token or session, so Dbollo's permission checks apply unchanged: an app token sees only its app, an environment-limited token cannot read configuration in other environments and sees only its own environment in search, change history and change requests, and a user sees only the apps they belong to.
- **No stored credentials in HTTP mode.** Every request must carry `Authorization: Bearer <Dbollo Open API token>`. The server confirms the token with Dbollo and uses it for that request only, so different people with different tokens each see what their own token allows.
- **Secrets stay masked.** Items flagged as secret are replaced with `••••••` by Dbollo itself before they leave the server. The MCP server never calls the reveal endpoint, nor the client fetch API (`/v1`) that returns decrypted values. On top of that it masks values by key name (see [Masking](#masking)) to cover values that look like passwords or tokens but were never flagged.
- **A separate subcommand.** The MCP server is the `mcp` subcommand of the `dbollo` binary. Like `import-apollo`, it runs as a client of Dbollo, not inside the Dbollo server process, and never touches the database. The server needs no change or switch, and stopping this process turns the feature off.

Why a subcommand rather than an `/mcp` endpoint built into the server: every permission decision and all secret masking stay in one place, the server; the MCP server can run on a developer's own machine (stdio) or as its own deployment (HTTP), so upgrading, rate-limiting or removing it never affects the configuration center; and it is the same binary, with nothing else to install.

## Credentials

Use one of:

1. **An app's Open API read-only token (recommended).** In the console, go to App settings → Access tokens and create a token with the "Open API 只读" (Open API read-only) scope, optionally limited to one environment. A token sees one app.
2. **A Dbollo user.** User name and password; the server sees what that user sees in the console (an admin sees every app). Consider a dedicated read-only user for AI assistants, added as a viewer to the apps it needs. Available in stdio mode only.

> The MCP server only calls GET endpoints, so even an "Open API read-write and publish" token or an editor account cannot write anything through it. Still, follow least privilege and use a read-only token or a viewer.

## Running it

### stdio (default)

The AI client starts and manages the process; credentials come from environment variables:

```bash
# with an app token
DBOLLO_SERVER=http://dbollo.internal:8080 DBOLLO_TOKEN=dbk_xxx dbollo mcp

# with a Dbollo user
DBOLLO_SERVER=http://dbollo.internal:8080 DBOLLO_USER=ai-reader DBOLLO_PASSWORD=... dbollo mcp
```

At startup it reads `/api/me` once and exits with a clear message on standard error if the credentials are wrong (visible in the client's MCP logs). With a user name and password, it signs in again when the session expires.

Without `dbollo` installed, use the Docker image:

```bash
docker run --rm -i -e DBOLLO_SERVER=http://dbollo.internal:8080 -e DBOLLO_TOKEN=dbk_xxx ghcr.io/chenfyuan/dbollo mcp
```

### Streamable HTTP

For a shared team endpoint, or clients that cannot start local processes:

```bash
dbollo mcp --server http://dbollo.internal:8080 --http 0.0.0.0:8090
# endpoint: http://<host>:8090/mcp, health check: /healthz
```

- Every request must carry `Authorization: Bearer <Dbollo Open API token>`; a missing or invalid token gets 401. Confirmed tokens are cached for 30 seconds.
- Stateless (no `Mcp-Session-Id`), so you can run several replicas behind a load balancer.
- Tokens travel in plain text, so **put it behind HTTPS when it is reached from other machines**. Behind Nginx on the same machine, keep Nginx's default Host header (do not `proxy_set_header Host $host`), or the DNS-rebinding protection rejects requests with 403. Turn buffering off:

```nginx
location /mcp {
    proxy_pass http://127.0.0.1:8090;
    proxy_http_version 1.1;
    proxy_buffering off;
}
```

- HTTP mode accepts Open API tokens only: no user name and password, and no OAuth sign-in.

## Client setup

Replace `dbollo` below with the full path to the binary if it is not on your PATH (on Windows, for example `C:\dbollo\dbollo.exe`).

### Claude Code

```bash
# stdio
claude mcp add dbollo -e DBOLLO_SERVER=http://dbollo.internal:8080 -e DBOLLO_TOKEN=dbk_xxx -- dbollo mcp

# HTTP
claude mcp add --transport http dbollo https://mcp.dbollo.internal/mcp --header "Authorization: Bearer dbk_xxx"

claude mcp list   # should show ✓ Connected
```

The server is added for the current project; add `--scope user` to make it available in every project.

### Claude Desktop

Edit `claude_desktop_config.json` (macOS: `~/Library/Application Support/Claude/`, Windows: `%APPDATA%\Claude\`) and restart Claude Desktop:

```json
{
  "mcpServers": {
    "dbollo": {
      "command": "dbollo",
      "args": ["mcp"],
      "env": {
        "DBOLLO_SERVER": "http://dbollo.internal:8080",
        "DBOLLO_TOKEN": "dbk_xxx"
      }
    }
  }
}
```

### Cursor

`~/.cursor/mcp.json`, or `.cursor/mcp.json` in a project:

```json
{
  "mcpServers": {
    "dbollo": {
      "command": "dbollo",
      "args": ["mcp"],
      "env": { "DBOLLO_SERVER": "http://dbollo.internal:8080", "DBOLLO_TOKEN": "dbk_xxx" }
    }
  }
}
```

Over HTTP:

```json
{
  "mcpServers": {
    "dbollo": {
      "url": "https://mcp.dbollo.internal/mcp",
      "headers": { "Authorization": "Bearer dbk_xxx" }
    }
  }
}
```

### VS Code (GitHub Copilot)

`.vscode/mcp.json` in a project; the input prompt keeps the token out of the file:

```json
{
  "inputs": [
    { "id": "dbollo-token", "type": "promptString", "description": "Dbollo Open API token", "password": true }
  ],
  "servers": {
    "dbollo": {
      "type": "stdio",
      "command": "dbollo",
      "args": ["mcp"],
      "env": { "DBOLLO_SERVER": "http://dbollo.internal:8080", "DBOLLO_TOKEN": "${input:dbollo-token}" }
    }
  }
}
```

### Other clients

Any stdio client: command `dbollo`, argument `mcp`, environment variables `DBOLLO_SERVER` and `DBOLLO_TOKEN`. Any Streamable HTTP client: the `/mcp` URL and an `Authorization` header.

## Letting an agent edit drafts (--drafts)

By default the MCP server is read-only. With `--drafts` (or `DBOLLO_MCP_DRAFTS=1`) it adds four tools so an AI assistant can edit drafts and submit change requests, **for a person to approve**:

| Tool | What it does |
|------|--------------|
| `set_draft_item` | Set one key in the draft (the whole body for document formats), optionally as a secret |
| `delete_draft_item` | Remove one key from the draft |
| `discard_draft` | Throw away the whole draft, back to what clients get now |
| `submit_change_request` | Submit the draft as a change request with a title and description |

Use them with the new token scope **`mcp:draft`** ("AI Agent: edit drafts and submit change requests" under App settings → Access tokens; only app owners can create one). Dbollo enforces these limits on the server, whatever the MCP server is configured to do:

- **Read, edit drafts, submit requests, nothing else.** The server lets such a token through an allow list: reads, draft items, the draft text, discarding the draft, submitting, the schema check. Every other write (rollback, gray releases, release tags, expiry, metric gates, export/import, sync, tokens, members and settings) gets 403 with the code `agent_not_allowed`.
- **A person always approves.** Even in a namespace that does not require approval, an agent's publish only opens a change request; it cannot release in an emergency or approve any request, someone else's included.
- **No secret plaintext.** It cannot call reveal, and it cannot unmark a secret while keeping its value (that would expose it); unmarking needs a new value. It may write a new secret value the user gives it.
- **Audited as an agent.** Every action is recorded as `agent:<token name>`, and the console shows an "Agent" tag in change requests and the audit log.
- The token can be limited to an app and an environment as usual; keep agents to test environments such as DEV and FAT.

```bash
DBOLLO_SERVER=http://dbollo:8080 DBOLLO_TOKEN=dbk_... (mcp:draft token) dbollo mcp --drafts
```

The MCP server adds its own fence: only with `--drafts` does its internal client let these few writes out, and it refuses every other write before sending it. Using `--drafts` with an ordinary `openapi:write` token logs a warning at start: writes then follow that token's own permissions and may publish directly.

## Tools

| Tool | What it does | Main arguments |
| --- | --- | --- |
| `whoami` | Which identity the server reads as, and whether it is an admin | — |
| `list_envs` | Environments, and which ones are protected | — |
| `list_apps` | Apps you can see | — |
| `get_app` | App details, your role, its namespaces and the clusters in each environment | `app` |
| `get_config` | The release clients get now for one namespace (keys, values and rendered text), plus unpublished changes, an active gray release, a pending request and a scheduled release | `app` `env` `cluster` `namespace` `draft` |
| `list_releases` | Release history, newest first; `head` marks the release clients use | `app` `env` `cluster` `namespace` `limit` |
| `get_release` | The full content of one release | as above + `release_id` |
| `diff_releases` | Keys added, modified or deleted between two releases (`from=0` is empty, `to=draft` is the draft) | as above + `from` `to` |
| `compare_envs` | One namespace across two environments or clusters, key by key | `app` `namespace` `left_env` `right_env` `source` |
| `search_configs` | Search keys and values across every app you can see (secret values are not searched) | `query` |
| `list_change_history` | The change history (audit log): who changed what, and when | `app` `limit` `before` |
| `list_change_requests` | Release approval requests | `status` |
| `get_change_request` | One approval request and its changes | `id` |
| `explain_value` | Where the value of one key comes from: this namespace, the public namespace, this app's override, or a merge of both (documents); whether the cluster falls back to default; what makes some instances see something else (gray release, release tags, unpublished drafts); the latest releases that changed it, who released and who approved them | `app`, `env`, `cluster`, `namespace`, `key` (not needed for json / yaml / text / model-route) |
| `get_key_history` | Releases that changed one key, newest first: added / modified / deleted, old and new value, who released it, when, who approved it | `app`, `env`, `cluster`, `namespace`, `key`, `limit` |

`cluster` defaults to `default` and `namespace` to `application`. Results are returned as JSON text.

## Masking

Two layers:

1. **Dbollo itself.** Items flagged as secret always read `••••••`: in configuration, release content, diffs, comparisons, search and approval requests. This layer cannot be turned off.
2. **The MCP server, by key name** (best effort):
   - values whose key name contains `password`, `passwd`, `pwd`, `passphrase`, `secret`, `token`, `credential`, `private_key`, `access_key`, `api_key`, `signing_key`, `encryption_key` and similar (case-insensitive, anywhere in the name);
   - the same keys inside YAML, JSON, XML and properties text;
   - values in query strings such as `jdbc:...?password=xxx`;
   - passwords in URLs such as `mysql://app:xxx@db:3306` (kept even when key-name masking is off).

   To avoid hiding harmless values, booleans, plain numbers of up to 6 digits (`max_tokens=4096`, `token.ttl=30`) and `${ENV_VAR}` placeholders are left as they are.

Use `--redact-keys` for your own rule (an RE2 fragment, e.g. `--redact-keys 'password|secret|license'`), or `--redact-keys off` to turn the second layer off. Flag real secrets as secret in Dbollo; key-name masking is only a safety net.

## Options

| Flag | Environment variable | Meaning |
| --- | --- | --- |
| `--server` | `DBOLLO_SERVER` | Dbollo address, default `http://127.0.0.1:8080` |
| — | `DBOLLO_TOKEN` | Open API token (stdio) |
| `--token-file` | `DBOLLO_TOKEN_FILE` | Read the token from a file |
| `--user` | `DBOLLO_USER` | Dbollo user name (stdio) |
| `--password-file` | `DBOLLO_PASSWORD_FILE` | Read the password from a file; `DBOLLO_PASSWORD` also works |
| `--http` | `DBOLLO_MCP_HTTP` | Serve Streamable HTTP on this address, e.g. `127.0.0.1:8090`; empty means stdio |
| `--redact-keys` | `DBOLLO_MCP_REDACT_KEYS` | Key-name masking rule; `off` turns it off |
| `--timeout` | — | Timeout for each request to Dbollo, default `30s` |

Tokens and passwords have no command-line flag, so they never show up in the process list.

## Known limitations

- Key-name masking is rule-based and cannot catch every spelling; do not rely on it to protect real secrets.
- HTTP mode supports bearer tokens only, not OAuth. Some clients try an OAuth sign-in when they get a 401; configuring the `Authorization` header avoids that.
- Results are JSON text without `structuredContent`, for compatibility with more clients.

## Testing

```bash
cd server && go test ./internal/mcpserver/
```

The tests start a real Dbollo (SQLite, or MySQL / PostgreSQL with `DBOLLO_TEST_DB`) and call every tool both over an in-memory connection, equivalent to stdio, and over Streamable HTTP. They check that only read-only tools are registered; that an app token cannot see other apps and an environment-limited token cannot read other environments' configuration; that a user sees only their own apps; that no secret or key-name-masked value appears in any output; and that Dbollo received no request other than GET (login aside) during the whole run.

To try it by hand with the [MCP Inspector](https://github.com/modelcontextprotocol/inspector):

```bash
# web UI
npx @modelcontextprotocol/inspector -e DBOLLO_SERVER=http://127.0.0.1:8080 -e DBOLLO_TOKEN=dbk_xxx dbollo mcp

# command line
npx @modelcontextprotocol/inspector --cli -e DBOLLO_SERVER=http://127.0.0.1:8080 -e DBOLLO_TOKEN=dbk_xxx \
    dbollo mcp --method tools/call --tool-name get_config --tool-arg app=order-service --tool-arg env=DEV

# HTTP
npx @modelcontextprotocol/inspector --cli http://127.0.0.1:8090/mcp --transport http \
    --header "Authorization: Bearer dbk_xxx" --method tools/list
```

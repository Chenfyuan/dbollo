# Client auth

English | [简体中文](CLIENT-AUTH.md)

Clients (the SDKs, curl, anything that calls `/v1/*`) prove who they are with an app's **client token**. From this version on, **new apps require clients to send a token by default**, so a random machine on the internal network can no longer read any app's configuration. Existing apps keep their setting when you upgrade, so nothing breaks suddenly; the steps below switch them over smoothly.

- [The three modes](#the-three-modes)
- [Server settings](#server-settings)
- [Configuring credentials in clients](#configuring-credentials-in-clients)
- [Switching existing apps over](#switching-existing-apps-over)
- [Importing from Apollo](#importing-from-apollo)
- [Upgrade notes](#upgrade-notes)
- [API and metrics](#api-and-metrics)

## The three modes

Every app has its own client auth mode, changed in the console under App settings → General (app owners only; changes are audited):

| Mode | A request without a valid token | Use |
| --- | --- | --- |
| **Enforce** `enforce` | gets 401 and no configuration | the default for new apps, recommended in production |
| **Warn** `warn` | still gets the non-secret configuration; the response carries an `X-Dbollo-Auth-Warning` header, the instance is flagged "no token" in the console, the SDK logs a warning once, the server logs at most one line per app per minute | finding the instances that still lack a token before enforcing |
| **Off** `off` | still gets the non-secret configuration | the old default; only for fully trusted networks |

In every mode:

- a request with a valid client token of the app always gets everything, **secret values in plain text included**;
- a request without one never gets secret values (they are left out and listed in `redacted`);
- tokens can be limited to one environment: a token for PRO does not work for DEV and vice versa; other apps' tokens never work;
- client endpoints only accept tokens with the "read configuration as a client" permission (scope `client`). Open API tokens (`openapi:read`, `openapi:write`) and alerts tokens (`alerts`) count as invalid on `/v1/*`: 401 in enforce mode, no secret values in the other modes.

## Server settings

| Flag | Environment variable | Default | Meaning |
| --- | --- | --- | --- |
| `-client-auth-default` | `DBOLLO_CLIENT_AUTH_DEFAULT` | `enforce` | mode of an app created without one. The console's New app dialog preselects it |
| `-client-auth-min` | `DBOLLO_CLIENT_AUTH_MIN` | `off` | server-wide minimum: every app runs at least in this mode, whatever its own setting. `warn` shows every app's tokenless clients at once; `enforce` requires tokens everywhere |

Values are `off`, `warn` and `enforce`. With several replicas, give them all the same settings.

The minimum only raises: an app set to enforce stays enforced under a `warn` minimum. The console tells you when an app runs in a stricter mode than its own setting because of the minimum.

## Configuring credentials in clients

1. In the console open App settings → Access tokens → Create token and pick the **client** scope. Prefer one token per environment (production tokens limited to PRO).
2. The token is shown once. Store it in your secret manager (a Kubernetes Secret, Vault…) and pass it to the app as the `DBOLLO_TOKEN` environment variable.
3. Give it to the SDK:

**Go**

```go
client, err := dbollo.New(dbollo.Options{
    Server: "http://dbollo.internal:8080", App: "order-service", Env: "PRO",
    Token:  os.Getenv("DBOLLO_TOKEN"),
})
// with a missing or invalid token and no local cache, errors.Is(err, dbollo.ErrUnauthorized)
```

**Java**

```java
DbolloClient client = DbolloClient.start(DbolloOptions.builder()
        .server("http://dbollo.internal:8080").app("order-service").env("PRO")
        .token(System.getenv("DBOLLO_TOKEN"))
        .build());
```

**Spring Boot**

```yaml
dbollo:
  server: http://dbollo.internal:8080
  env: PRO
  token: ${DBOLLO_TOKEN:}   # or just set DBOLLO_TOKEN; Spring maps it to dbollo.token
```

**Python**

```python
client = DbolloClient.start(server="http://dbollo.internal:8080", app="order-service", env="PRO",
                            token=os.environ.get("DBOLLO_TOKEN"))
```

**Node.js**

```ts
const client = await DbolloClient.start({
  server: 'http://dbollo.internal:8080', app: 'order-service', env: 'PRO',
  token: process.env.DBOLLO_TOKEN,
});
```

**HTTP**

```bash
curl -H "Authorization: Bearer $DBOLLO_TOKEN" http://dbollo.internal:8080/v1/configs/order-service/PRO/default/application
# ?token= works too, but query strings end up in proxy and access logs; prefer the header
```

What the SDKs do:

- **Missing or invalid token (enforce)**: the first fetch gets 401. With a local cache the client starts from it and logs "server refused the client token"; without one it fails to start with the server's hint in the error. The change stream logs at ERROR level and keeps retrying with backoff, so it recovers once the token is fixed.
- **No token in warn mode**: everything works, and one WARNING is logged: `app X served this client without a valid token (missing-token; ...)`. That is the signal to configure a token.

## Switching existing apps over

Upgrading changes no existing app. The recommended order to move an app to enforce:

1. **See where you stand**: the console home page says "N apps do not enforce client auth yet"; "Show only these apps" filters them. App cards are tagged "未开启鉴权" (off) or "鉴权观察中" (warn).
2. **Switch to warn**: per app in App settings → General, or for all apps at once with `-client-auth-min warn` on the server. Warn mode does not affect clients at all.
3. **Find the tokenless instances**: app cards and the settings page show how many live instances have no token; a namespace's Instances tab tags them "未带令牌" with their instance id and IP. The apps' own logs show the SDK warning. Alert on `dbollo_client_unauthenticated_total` if you like.
4. **Give them tokens**: create client tokens, configure them as above, redeploy. Once an instance calls with a token it is no longer flagged (the instance list keeps instances seen in the last 5 minutes).
5. **Enforce**: when no tokenless instances are left, choose "Enforce". If some are still online the console asks for confirmation first. The change applies at once on every replica.
6. **When all apps are done**, set `-client-auth-min enforce` so nobody can turn client auth back off.

An instance that still has no token after you enforce keeps running on the configuration in memory, but gets no new releases; if it restarts it starts from its local cache (when enabled). So a forgotten instance does not go down at once, but fix it soon.

## Importing from Apollo

Apps created by `dbollo import-apollo` get the server's default mode (enforce out of the box). The report shows each new app's mode and reminds you to create client tokens before moving traffic to Dbollo. To create them in another mode:

```bash
dbollo import-apollo ... --client-auth warn   # or off / enforce
```

Existing apps are not touched by this flag. The importer itself signs in as a user and needs no client token.

## Upgrade notes

- **Existing apps keep their setting**: apps that had client auth off stay off, apps that had it on are enforce. No data migration; SQLite needs no schema change, MySQL / PostgreSQL get an `anon` column on `dbollo_instances` on first start (migration step 3).
- **The default for new apps changed** from off to enforce. Scripts or CI jobs that create apps with `POST /api/apps` and then read them with tokenless clients should give those clients a token, or send `"clientAuthMode": "off"` (or the old `"clientAuth": false`), or set `-client-auth-default off` on the server.
- **API compatibility**: app JSON gains `clientAuthMode` (the app's own setting), `clientAuthEffective` (what applies after the server minimum) and `anonymousClients`. The boolean `clientAuth` stays and means "enforced". Requests may still send `clientAuth: true/false`. A `PUT /api/apps/{app}` body with neither `clientAuthMode` nor `clientAuth` now keeps the current mode (it used to turn client auth off).
- **Clearer 401s**: the message tells "no token" from "token invalid or for another app / env", and the response carries `WWW-Authenticate: Bearer`.
- **Rolling upgrades of several replicas**: older replicas do not know warn mode. Do not switch apps to warn until every replica runs the new version.
- **SDKs** keep working without an upgrade; upgraded SDKs log the warn-mode header and explain token rejections more clearly.
- **Demo data** (`-demo`): order-service is in warn mode (the quick start's tokenless curl works, and you can see the header), payment-gateway and infra-common enforce, search-service is off, so all three modes are on show.

## API and metrics

- Client API `/v1/configs/...`, `/v1/watch`, `/v1/notifications`: the token goes in `Authorization: Bearer dbk_...` (or `?token=`). Enforce without a valid token: 401. Warn: 200 with `X-Dbollo-Auth-Warning`, whose value starts with `missing-token` or `invalid-token`.
- `GET /api/apps`, `GET /api/apps/{app}`: `clientAuthMode`, `clientAuthEffective`, `anonymousClients`.
- `POST /api/apps`, `PUT /api/apps/{app}`: accept `clientAuthMode` (`off` / `warn` / `enforce`).
- `GET /api/overview`: `clientAuth` (the server's `default` and `min`), `appsWithoutAuth` (apps not actually enforcing), `anonymousInstances` (tokenless live instances).
- Namespace instances `.../instances`: `anonymous` is true when the instance's last request had no valid token for its app. Instances reading through a public namespace association are not flagged on the public namespace's owner app (client auth is about their own app).
- `/metrics`: `dbollo_client_unauthenticated_total` (requests without a valid token to apps in warn or enforce mode) and `dbollo_client_rejected_total` (requests rejected with 401).

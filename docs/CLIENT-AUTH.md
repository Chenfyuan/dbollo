# 客户端鉴权

[English](CLIENT-AUTH.en.md) | 简体中文

客户端（SDK、curl、任何调用 `/v1/*` 的程序）用应用的 **client 令牌**证明自己是谁。从这个版本起，**新建的应用默认要求客户端携带令牌**，内网里随便一台机器不再能读到任意应用的配置。已有应用升级后保持原来的设置，不会被突然断开，可以按下文的步骤平滑开启。

- [三种模式](#三种模式)
- [服务端设置](#服务端设置)
- [给客户端配置凭据](#给客户端配置凭据)
- [老应用平滑开启](#老应用平滑开启)
- [从 Apollo 导入](#从-apollo-导入)
- [升级说明](#升级说明)
- [接口与指标](#接口与指标)

## 三种模式

每个应用有自己的客户端鉴权模式，在控制台「应用设置 → 基本信息」里修改（只有应用负责人能改，改动记入审计）：

| 模式 | 不带有效令牌的请求 | 用途 |
| --- | --- | --- |
| **强制** `enforce` | 返回 401，拿不到任何配置 | 新应用的默认值，生产推荐 |
| **观察** `warn` | 照常返回非敏感配置；响应带 `X-Dbollo-Auth-Warning` 头，实例在控制台标为“未带令牌”，SDK 在日志里提示一次，服务端每分钟最多记一条日志 | 开启强制之前，找出还没配令牌的实例 |
| **关闭** `off` | 照常返回非敏感配置 | 旧版本的默认行为；只建议在完全可信的网络里用 |

不管哪种模式：

- 带了本应用有效 client 令牌的请求，总能拿到全部配置，**包括敏感配置的明文**；
- 不带令牌的请求永远拿不到敏感配置（值被隐去，`redacted` 字段列出被隐去的 key）；
- 令牌可以限定环境：限定了 PRO 的令牌拿不到 DEV 的配置，反之亦然；别的应用的令牌一律无效；
- 客户端接口只认权限为“客户端读取配置”（scope `client`）的令牌。Open API 令牌（`openapi:read`、`openapi:write`）和告警令牌（`alerts`）在 `/v1/*` 上按无效令牌处理：强制模式下返回 401，其他模式下拿不到敏感配置。

## 服务端设置

| 命令行参数 | 环境变量 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `-client-auth-default` | `DBOLLO_CLIENT_AUTH_DEFAULT` | `enforce` | 新建应用时没指定模式就用它。控制台的新建对话框会预选这个值 |
| `-client-auth-min` | `DBOLLO_CLIENT_AUTH_MIN` | `off` | 全局下限：所有应用至少按这个模式执行，不管它们自己的设置。设为 `warn` 可以一次性看到所有应用的无令牌客户端；设为 `enforce` 就是全局强制 |

取值都是 `off`、`warn`、`enforce`。多副本部署时，所有副本要用相同的设置。

全局下限只抬高、不降低：应用自己设成强制，下限是观察时仍按强制执行。控制台里，被下限抬高的应用会提示“这个应用按 X 执行（它自己的设置是 Y）”。

## 给客户端配置凭据

1. 在控制台「应用设置 → 访问令牌」点「创建令牌」，权限选 **客户端读取配置**，建议按环境分别创建（生产令牌只授权 PRO）。
2. 令牌只显示一次，复制后放进你们的密钥管理（Kubernetes Secret、Vault 等），通过环境变量 `DBOLLO_TOKEN` 注入应用。
3. 在 SDK 里配置 token：

**Go**

```go
client, err := dbollo.New(dbollo.Options{
    Server: "http://dbollo.internal:8080", App: "order-service", Env: "PRO",
    Token:  os.Getenv("DBOLLO_TOKEN"),
})
// 令牌缺失或无效、又没有本地缓存时，err 满足 errors.Is(err, dbollo.ErrUnauthorized)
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
  token: ${DBOLLO_TOKEN:}   # 也可以直接设环境变量 DBOLLO_TOKEN，Spring 会映射到 dbollo.token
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
# 也可以用查询参数 ?token=，但它可能出现在代理和访问日志里，优先用请求头
```

SDK 的表现：

- **令牌缺失或无效（强制模式）**：启动时拉取返回 401。有本地缓存就先用缓存启动，并在日志里写明“server refused the client token”；没有缓存就启动失败，错误里带服务端给的提示。之后订阅变更也会以 ERROR 级别记日志并按退避重试，配好令牌后自动恢复。
- **观察模式下没带令牌**：正常工作，日志里出现一次 WARNING：`app X served this client without a valid token (missing-token; ...)`。看到它就该去配令牌了。

## 老应用平滑开启

升级不会改变任何已有应用的模式。推荐按下面的顺序把老应用切到强制：

1. **先看清现状**：控制台首页会提示“N 个应用还没有强制客户端鉴权”，点「只看这些应用」筛选出来；应用卡片上的标签是“未开启鉴权”（关闭）或“鉴权观察中”（观察）。
2. **切到观察模式**：逐个应用在「应用设置 → 基本信息」选“观察”；也可以在服务端设 `-client-auth-min warn`，一次性把所有应用至少拉到观察模式。观察模式对业务没有任何影响。
3. **找出没带令牌的实例**：应用卡片和设置页显示“N 个实例未带令牌”；命名空间的「实例」页里，这些实例带“未带令牌”标签，能看到实例 ID 和 IP。业务方的 SDK 日志里也会出现提示。指标 `dbollo_client_unauthenticated_total` 可以接告警。
4. **给这些实例配令牌**：创建 client 令牌，按上一节配置，发布业务应用。实例下一次请求带上令牌后，“未带令牌”标记就会消失（实例列表保留最近 5 分钟内出现过的实例）。
5. **切到强制**：“未带令牌”的实例数降到 0 后，在设置页改成“强制”。如果此时还有无令牌的在线实例，控制台会先弹窗确认。改动立即生效（所有副本同时生效）。
6. **全部完成后**可以设 `-client-auth-min enforce`，以后谁也不能把应用改回不鉴权。

切到强制后，还没配令牌的实例：已经在运行的进程继续用内存里的配置，只是收不到新的发布；重启的实例会用本地缓存启动（如果开了缓存）。所以即使漏了个别实例，也不会立刻宕机，但请尽快补上令牌。

## 从 Apollo 导入

`dbollo import-apollo` 新建的应用使用服务端的默认模式（出厂为强制），导入结果里会列出每个新应用的鉴权模式，并提醒“业务切到 Dbollo 之前，给每个应用创建 client 令牌”。想让导入的应用先不要求令牌：

```bash
dbollo import-apollo ... --client-auth warn   # 或 off / enforce
```

已经存在的应用不受这个参数影响。导入工具自己用登录账号调用管理接口，不需要 client 令牌。

## 升级说明

- **已有应用不变**：数据库里原来“关闭”的应用仍是关闭，“开启”的仍是强制，不需要迁移数据。SQLite 不需要改表；MySQL / PostgreSQL 首次启动时自动给 `dbollo_instances` 加一列 `anon`（迁移步骤 3）。
- **新建应用的默认值变了**：以前不指定就是关闭，现在是强制。自动化脚本、CI 里用 `POST /api/apps` 建应用、随后用不带令牌的客户端拉配置的，要么给客户端配令牌，要么在请求里显式传 `"clientAuthMode": "off"`（或旧字段 `"clientAuth": false`），要么把服务端 `-client-auth-default` 设回 `off`。
- **接口兼容**：应用的 JSON 新增 `clientAuthMode`（自己的设置）、`clientAuthEffective`（叠加全局下限后实际执行的模式）、`anonymousClients`；原有的布尔字段 `clientAuth` 保留，含义是“实际执行强制”。请求里仍可以用 `clientAuth: true/false`；`PUT /api/apps/{app}` 的请求体里既没有 `clientAuthMode` 也没有 `clientAuth` 时，保留原来的模式（以前会被当成关闭）。
- **401 的提示更具体**：区分“没带令牌”和“令牌无效 / 不属于这个应用或环境”，并带 `WWW-Authenticate: Bearer` 头。
- **多副本滚动升级**：旧版本副本不认识“观察”模式。滚动升级期间先别把应用改成观察模式，等所有副本都升级完再改。
- **SDK**：四个 SDK 不需要升级也能用；升级后会识别观察模式的提示头并在日志里提醒，令牌被拒时日志也更清楚。
- **演示数据**（`-demo`）：订单服务是观察模式（快速开始里的 curl 不带令牌也能用，响应头里能看到提示），支付网关和公共配置是强制，商品搜索是关闭，三种模式都能看到。

## 接口与指标

- 客户端接口 `/v1/configs/...`、`/v1/watch`、`/v1/notifications`：令牌放在 `Authorization: Bearer dbk_...`（或 `?token=`）。强制模式下无有效令牌返回 401；观察模式下返回 200 并带 `X-Dbollo-Auth-Warning`，值以 `missing-token` 或 `invalid-token` 开头。
- `GET /api/apps`、`GET /api/apps/{app}`：`clientAuthMode`、`clientAuthEffective`、`anonymousClients`。
- `POST /api/apps`、`PUT /api/apps/{app}`：可传 `clientAuthMode`（`off` / `warn` / `enforce`）。
- `GET /api/overview`：`clientAuth`（服务端的 `default` 和 `min`）、`appsWithoutAuth`（实际没强制的应用数）、`anonymousInstances`（无令牌的在线实例数）。
- 命名空间实例列表 `.../instances`：每个实例的 `anonymous` 表示它最近一次请求没带本应用的有效令牌。通过公共命名空间关联读取的实例，在公共命名空间所属应用那边不标记（客户端鉴权只针对它自己的应用）。
- `/metrics`：`dbollo_client_unauthenticated_total`（观察或强制模式下没带有效令牌的请求数）、`dbollo_client_rejected_total`（被 401 拒绝的请求数）。

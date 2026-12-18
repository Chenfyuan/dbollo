<p align="center">
  <img src="web/public/favicon.svg" width="88" alt="Dbollo logo" />
</p>

<h1 align="center">Dbollo · 大菠萝配置中心</h1>

<p align="center">
  一个二进制、零外部依赖、毫秒级推送的分布式配置中心
</p>

<p align="center">
  <a href="LICENSE"><img alt="License" src="https://img.shields.io/badge/license-Apache--2.0-blue.svg"></a>
  <img alt="Go" src="https://img.shields.io/badge/Go-1.26+-00ADD8.svg">
  <img alt="React" src="https://img.shields.io/badge/React-18-61DAFB.svg">
  <img alt="Status" src="https://img.shields.io/badge/status-v1.0.0-success.svg">
</p>

<p align="center">
  <a href="#快速开始">快速开始</a> ·
  <a href="#核心特性">核心特性</a> ·
  <a href="#与-apollo-对比">与 Apollo 对比</a> ·
  <a href="#接入方式">接入方式</a> ·
  <a href="docs/DESIGN.md">设计说明</a>
</p>

---

Dbollo（大菠萝）是一个面向微服务的配置中心。它沿用了 [Apollo](https://github.com/apolloconfig/apollo) 被广泛认可的“应用 / 环境 / 集群 / 命名空间”模型和“草稿 → 发布”语义，同时针对 Apollo 部署重、推送有延迟、灰度和校验能力弱等问题做了重新设计：

- **部署只要一个文件**：Go 编写，内嵌 SQLite 与 Web 控制台，一个进程管理所有环境，不需要 MySQL、Eureka 或 JVM。
- **推送毫秒级送达**：发布事件在进程内直接推给订阅者（SSE），不扫库；2000 个连接同时订阅时 p99 约 17 ms。
- **改生产更安心**：JSON Schema 校验、按比例 / IP / 标签灰度、双人审批、任意版本回滚、敏感配置加密，一应俱全。

![概览](docs/screenshots/02-dashboard.png)

## 目录

- [核心特性](#核心特性)
- [与 Apollo 对比](#与-apollo-对比)
- [快速开始](#快速开始)
- [界面预览](#界面预览)
- [核心概念](#核心概念)
- [接入方式](#接入方式)
- [配置参数](#配置参数)
- [运维](#运维)
- [性能](#性能)
- [测试](#测试)
- [项目结构](#项目结构)
- [已知限制与路线图](#已知限制与路线图)
- [参与贡献](#参与贡献)
- [许可证](#许可证)

## 核心特性

| 能力 | 说明 |
| --- | --- |
| 多格式命名空间 | properties、JSON、YAML、纯文本；表格编辑和文本编辑随时切换 |
| 实时推送 | SSE 长连接推送，兼容 Apollo 风格的长轮询；ETag 缓存，未变化返回 304 |
| 发布前校验 | 每个命名空间可配置 JSON Schema，类型、范围、必填项不对就发布不出去 |
| 灰度发布 | 按实例比例（稳定分桶）、IP / 网段、实例标签灰度，支持一键全量和撤销；灰度期间也能全量发布，可选结束灰度或保留灰度 |
| 公共命名空间 | 一个应用把命名空间设为公共，其他应用关联后自动继承，并可按应用、环境、集群覆盖部分配置；公共配置发布后所有关联应用实时收到推送 |
| 发布管控 | 定时发布、按环境设置发布窗口、应用级 / 全局变更冻结；窗口外或冻结中负责人可填写原因紧急发布，全程留痕 |
| 双人审批 | 发布需审批时生成申请单，不能自批，草稿再改动则申请自动过期 |
| 任意版本回滚 | 回滚到任意历史版本，生成新版本而不改写历史；任意两个版本可对比 |
| 敏感配置加密 | AES-256-GCM 加密落库，界面打码，查看留痕，客户端凭令牌读取 |
| 环境对比与同步 | 两个环境或集群逐 key 对比，勾选后同步到目标环境的草稿 |
| 集群回退 | 集群未发布的命名空间自动使用 default 集群的配置 |
| 全局搜索 | 跨应用、环境搜索 key 和 value |
| 权限与令牌 | 管理员 + 负责人 / 编辑者 / 只读者；访问令牌分客户端、Open API 只读、Open API 读写三种权限，可限定环境 |
| 审计与通知 | 所有写操作进审计日志；发布、灰度、回滚触发带 HMAC 签名的 Webhook |
| 高可用 | 默认 SQLite 零配置单机；接上 MySQL 或 PostgreSQL 后可多副本部署在负载均衡后面，发布跨节点约 30 ms 推送到所有订阅者，任一节点宕机客户端自动重连到其他节点 |
| 可观测 | `/metrics` 提供 Prometheus 指标，`/healthz` 健康检查；控制台显示在线实例和所用版本 |
| Go / Java / Python / Node.js SDK | SSE 实时更新、变更回调、本地文件缓存兜底，服务端不可用时应用照常启动 |
| Spring Boot 集成 | 作为 `PropertySource` 注入，`@Value` 与 `@ConfigurationProperties` 发布后热更新，支持 Spring Boot 3 / 4 |

## 与 Apollo 对比

| 维度 | Apollo | Dbollo |
| --- | --- | --- |
| 部署组件 | Config Service、Admin Service、Meta Server、Eureka、Portal | 单个可执行文件 |
| 外部依赖 | MySQL（每环境一个 ConfigDB + PortalDB）、JVM | 无（内嵌 SQLite） |
| 多环境 | 每个环境独立部署一套服务和数据库 | 一个实例管理全部环境 |
| 推送机制 | 定时扫描数据库（默认 1 秒）+ 长轮询 | 进程内事件 + SSE，毫秒级；同时兼容长轮询 |
| 灰度规则 | IP、标签、AppId 精确匹配 | 比例（稳定分桶）+ IP / CIDR + 标签 |
| 发布校验 | 格式能否解析 | 格式 + JSON Schema（类型、范围、必填） |
| 敏感配置 | 明文存储、明文展示 | 加密存储、界面打码、查看审计、令牌鉴权 |
| 回滚 | 界面回滚到上一个版本 | 回滚到任意版本，可同时恢复草稿 |
| 审批 | 发布审核 | 申请单 + 禁止自批 + 内容变更自动过期 |
| 环境对比 / 同步 | 无原生功能 | 逐 key 对比，选择性同步 |
| 指标 | Spring Boot Actuator | 面向配置业务的 Prometheus 指标 |
| 控制台 | AngularJS 1.x | React 18 + TypeScript |
| 客户端生态 | Java（含 Spring）、.NET 官方，多语言社区 SDK | Go、Java（含 Spring Boot）、Python、Node.js SDK；其他语言用 HTTP + SSE / 长轮询 |
| 高可用 | Config / Admin / Portal 多副本 + Eureka 注册中心，至少 3 类服务 | 同一个二进制多副本 + MySQL / PostgreSQL，无注册中心；默认 SQLite 单机，客户端本地缓存兜底 |
| 公共命名空间 | 支持关联与继承，properties 按 key 覆盖 | 支持关联与按应用覆盖，JSON / YAML 深度合并，合并结果再过公共 Schema |
| 发布管控 | 无定时发布、发布窗口、变更冻结 | 定时发布、按环境的发布窗口、应用级 / 全局冻结、紧急发布留痕 |

Apollo 的完整分析见 [docs/DESIGN.md](docs/DESIGN.md#1-apollo-分析)。

## 快速开始

### 方式一：使用发行包

用 `make dist` 构建（或从仓库的 Releases 页面下载）对应平台的压缩包，解压后运行：

```bash
./dbollo -demo          # 带演示数据启动
# 浏览器打开 http://localhost:8080 ，账号 admin / admin123
```

`-demo` 会在空库中导入三个示例应用（订单服务、支付网关、商品搜索），包含发布历史、进行中的灰度和待审批申请。演示账号 `lihua`、`wangfang` 的密码均为 `demo1234`。正式使用时去掉 `-demo`。

### 方式二：从源码构建

需要 Go 1.26+ 和 Node.js 20+。

```bash
git clone https://github.com/Chenfyuan/dbollo.git
cd dbollo
make build              # 先构建前端，再编译 bin/dbollo
./bin/dbollo -demo
```

### 方式三：Docker

```bash
docker build -t dbollo .
docker run -d --name dbollo -p 8080:8080 -v dbollo-data:/data \
  -e DBOLLO_ADMIN_PASSWORD='请换成强密码' dbollo
```

### 方式四：高可用部署（多副本）

接一个 MySQL 8 或 PostgreSQL 13+ 数据库，所有副本使用同一个 `DBOLLO_DB` 和同一个 `DBOLLO_MASTER_KEY`，放在负载均衡后面即可：

```bash
export DBOLLO_DB='postgres://dbollo:密码@db.internal:5432/dbollo'   # 或 mysql://dbollo:密码@db.internal:3306/dbollo
export DBOLLO_MASTER_KEY=$(openssl rand -hex 32)                      # 所有副本必须相同，务必妥善保存
./bin/dbollo -node-id dbollo-1                                         # 每台机器各起一个
```

现成的示例：

- [deploy/compose](deploy/compose/docker-compose.yml)：PostgreSQL + 3 个副本 + Nginx，`DBOLLO_MASTER_KEY=$(openssl rand -hex 32) docker compose up -d`
- [deploy/kubernetes](deploy/kubernetes/dbollo.yaml)：3 副本 Deployment、Service、PodDisruptionBudget 与 Ingress

副本之间没有直接通信，全部通过数据库协调，详见[设计说明](docs/DESIGN.md#11-高可用)。管理员可通过 `GET /api/cluster` 查看各副本状态和当前主节点。

### 前端开发

```bash
./bin/dbollo -demo            # 后端跑在 8080
cd web && npm ci && npm run dev   # Vite 开发服务器，自动代理 /api、/v1
```

## 界面预览

| 配置编辑（草稿、差异、敏感值打码） | 发布历史（任意版本回滚） |
| --- | --- |
| ![配置](docs/screenshots/03-namespace-items.png) | ![历史](docs/screenshots/04-history.png) |

| 灰度发布（比例 + 标签） | 在线实例 |
| --- | --- |
| ![灰度](docs/screenshots/05-gray.png) | ![实例](docs/screenshots/06-instances.png) |

| 环境对比与同步 | 发布审批 |
| --- | --- |
| ![对比](docs/screenshots/09-compare.png) | ![审批](docs/screenshots/08-requests.png) |

更多截图在 [docs/screenshots](docs/screenshots)。

## 核心概念

```
应用 (App)
 └─ 环境 (Env)：DEV / FAT / UAT / PRO，可自定义，可设为受保护
     └─ 集群 (Cluster)：default、shanghai ……，未发布时回退到 default
         └─ 命名空间 (Namespace)：application、risk-rules ……
             ├─ 草稿：随时修改，不影响线上
             ├─ 版本：每次发布生成一个不可变版本
             ├─ 灰度：与线上版本并存，按规则命中部分实例
             └─ 公共 / 关联：公共命名空间可被其他应用关联，关联方只写要覆盖的部分
```

一次典型的变更流程：**修改草稿 → 查看差异 → 发布（可选灰度、可选定时）→ 观察 → 全量或回滚**。开启“发布需审批”的命名空间，发布这一步会变成“提交申请 → 另一位负责人批准”。设置了发布窗口或变更冻结的环境，窗口外和冻结期间不能发布（含回滚、灰度转全量），负责人可以填写原因紧急发布。

### 公共命名空间

应用 A 把命名空间设为公共（名称全局唯一，建议加前缀，如 `common.redis`），应用 B 在控制台点“关联公共命名空间”后：

- B 的客户端照常订阅 `common.redis`，读到的是**公共配置 + B 的覆盖**合并后的结果，SDK 不需要任何改动；
- 合并规则：properties 按 key 覆盖；JSON / YAML 逐层合并对象，数组和普通值整体替换；text 有覆盖内容时整篇替换；
- A 发布 `common.redis` 时，所有关联应用的客户端都会收到推送；B 发布自己的覆盖时只影响 B；
- 灰度同样生效：A 灰度发布公共配置，B 的实例按 A 的灰度规则命中；
- 公共命名空间的 JSON Schema 会对合并后的结果再校验一次，B 覆盖出不合规的值时发布不出去；
- 还有应用关联时，公共命名空间不能删除，也不能改回普通命名空间。

### 发布管控

| 功能 | 说明 |
| --- | --- |
| 定时发布 | 发布时选择执行时间（10 秒后到 90 天内），到点发布的就是当时确认的那份改动，之后再改草稿不影响它；如果到点前有人发布过，定时发布自动作废，不会覆盖别人的改动。需审批的命名空间，批准后按申请里的时间发布 |
| 发布窗口 | 负责人按环境设置每周哪几天、几点到几点可以发布，支持跨天窗口（如周五 22:00 到周六 02:00）和时区（默认 `Asia/Shanghai`，可用 `DBOLLO_TZ` 修改） |
| 变更冻结 | 负责人可对自己的应用设置冻结（可限定环境），管理员可设置全局冻结；冻结期间定时发布到点也不会执行 |
| 紧急发布 | 窗口外或应用冻结中，负责人填写原因后可以发布；全局冻结只有管理员可以紧急发布。原因写进发布说明和审计日志 |
| 灰度期间全量 | 灰度进行中再全量发布或回滚时，选择“结束灰度”（所有实例拿到新内容）或“保留灰度”（灰度实例继续用灰度版本） |

控制台左侧“发布管控”页汇总所有冻结和定时发布；发布窗口在“应用设置 → 发布管控”里设置。

## 接入方式

### Go SDK

```bash
go get github.com/Chenfyuan/dbollo/server/sdk/dbollo
```

```go
client, err := dbollo.New(dbollo.Options{
    Server:     "http://dbollo.internal:8080",
    App:        "order-service",
    Env:        "PRO",
    Namespaces: []string{"application", "risk-rules"},
    Token:      os.Getenv("DBOLLO_TOKEN"), // 读取敏感配置、或应用开启了客户端鉴权时需要
    Labels:     []string{"canary"},         // 参与标签灰度，可选
    CacheDir:   "/var/cache/dbollo",        // 本地缓存，服务端不可用时兜底
    MaxBackoff: 30 * time.Second,           // 断线重连的最长等待，默认 30 秒；连上后清零
})
if err != nil {
    log.Fatal(err)
}
defer client.Close()

port := client.Get("application", "server.port")
rules := client.Content("risk-rules") // json / yaml / text 命名空间取原文

client.OnChange(func(e dbollo.ChangeEvent) {
    log.Printf("命名空间 %s 更新到 v%d：%v", e.Namespace, e.Version, e.Changes)
})
```

### Java SDK

纯 Java 客户端零第三方依赖，Java 17+。暂未发布到 Maven Central，先在 `sdk/java` 下 `mvn install` 或发布到内部私服，详见 [sdk/java/README.md](sdk/java/README.md)。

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
client.addChangeListener(e -> log.info("{} 更新到 v{}：{}", e.namespace(), e.version(), e.changedKeys()));
```

### Spring Boot

引入 `dbollo-spring-boot-starter` 后只需几行配置：

```yaml
spring.application.name: order-service
dbollo:
  server: http://dbollo.internal:8080
  env: PRO
  namespaces: application, risk-rules   # YAML / JSON 命名空间会展开成 risk.limits.qps 这样的键
  token: ${DBOLLO_TOKEN:}
```

`@Value("${payment.timeout}")` 字段与 setter、JavaBean 风格的 `@ConfigurationProperties` 在发布后自动更新，并发布 `DbolloConfigChangedEvent` 供业务监听。

### Python SDK

零第三方依赖，Python 3.10+，同时提供同步和 asyncio 客户端。暂未发布到 PyPI，先 `pip install ./sdk/python` 或上传到内部私服，详见 [sdk/python/README.md](sdk/python/README.md)。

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
limits = client.flatten("risk-rules")       # YAML / JSON 展开成 {"limits.qps": "100"}

@client.on_change("application")
def on_change(e):
    log.info("%s 更新到 v%d：%s", e.namespace, e.version, e.changed_keys)
```

### Node.js SDK

TypeScript 编写，零运行时依赖（使用内置 `fetch`），Node.js 20+，同时提供 ESM 和 CommonJS。暂未发布到 npm，先在 `sdk/node` 下 `npm pack` 再安装生成的包，详见 [sdk/node/README.md](sdk/node/README.md)。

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
client.onChange((e) => console.log(`${e.namespace} 更新到 v${e.version}`, e.changedKeys));
for await (const e of client.changes('risk-rules')) reloadRules(client.getDocument('risk-rules'));
```

### HTTP（任意语言）

```bash
# 拉取配置（JSON），支持 If-None-Match
curl -s http://localhost:8080/v1/configs/order-service/PRO/default/application

# 拉取原文：properties / json / yaml / text
curl -s http://localhost:8080/v1/configs/order-service/PRO/default/application/raw

# 订阅变更（SSE，推荐）。ns 格式为 名称:已知版本ID，多个用逗号分隔
curl -N "http://localhost:8080/v1/watch?app=order-service&env=PRO&ns=application:0"

# 订阅变更（长轮询，兼容 Apollo 风格客户端）
curl -s "http://localhost:8080/v1/notifications?app=order-service&env=PRO&ns=application:0&timeout=60"
```

客户端可通过查询参数 `instance`（实例 ID）、`ip`、`labels` 参与灰度；令牌放在 `Authorization: Bearer dbk_...` 或 `?token=` 中。

关联了公共命名空间时，返回的 `configurations` 已经是合并后的结果，`releaseId` 是由公共版本和本应用版本算出的组合 ID（任一方发布都会变化），另外多一个 `layers` 字段列出两层各自的版本，方便排查。只比较 `releaseId` 是否变化的客户端无需改动。

### Open API（CI / 脚本）

在“应用设置 → 访问令牌”创建权限为“Open API 读写与发布”的令牌：

```bash
TOKEN=dbk_xxx
BASE=http://localhost:8080/api/apps/order-service/envs/FAT/clusters/default/namespaces/application

curl -X PUT  -H "Authorization: Bearer $TOKEN" -d '{"value":"200"}' $BASE/items/pool.size
curl -X POST -H "Authorization: Bearer $TOKEN" -d '{"title":"CI 自动发布"}' $BASE/publish
```

完整接口列表见 [docs/DESIGN.md#9-接口一览](docs/DESIGN.md#9-接口一览)。

### Webhook

发布、灰度、回滚后，Dbollo 向配置的地址 POST 一条 JSON。定时发布到点没有执行时（被冻结或窗口拦下、内容已过期）会发送 `release.schedule-failed` / `release.schedule-stale`。

请求头：

| 请求头 | 说明 |
| --- | --- |
| `X-Dbollo-Event` | 事件名，与请求体中的 `event` 相同，如 `release.publish` |
| `X-Dbollo-Delivery` | 这条通知的唯一编号，重试时不变，接收方据此去重 |
| `X-Dbollo-Signature` | `sha256=<hex>`，算法为 `HMAC-SHA256(secret, body)`（配置了密钥时） |

通知和发布在同一个数据库事务里写入 `webhook_deliveries` 表，提交后由任一副本取出投递，所以发起变更的副本在投递前崩溃也不会丢：其他副本在 60 秒租约过期后接管。接收方返回非 2xx 或超时会按 1 秒、5 秒、30 秒、2 分钟、10 分钟、30 分钟重试，共 7 次（约 43 分钟）后标记为失败。投递语义是**至少一次**：副本恰好在对方收下后、记录结果前崩溃时，同一条通知会再发一次，请按 `X-Dbollo-Delivery` 去重。不同通知之间不保证到达顺序，请以请求体中的 `releaseId` 为准。

控制台「应用设置 → Webhook」下方的投递记录（应用负责人可见）列出每次投递的状态、尝试次数、失败原因（HTTP 状态码和对方返回内容的前 200 个字）和下次重试时间，可按状态、地址、事件筛选，点开一行能看到发出的完整内容。失败或已取消的投递可以手动重试：沿用同一个 `X-Dbollo-Delivery`，原本还没用完的自动重试会继续，已经用完的只再试一次。已完成的记录保留 7 天。

对应接口：`GET /api/apps/{app}/webhook-deliveries?status=failed&hook=1&event=release.publish&limit=50&before=<id>`（参数都可省略），`POST /api/apps/{app}/webhook-deliveries/{id}/retry`（正在排队的返回 409，已成功的返回 409）。

## 配置参数

| 命令行参数 | 环境变量 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `-addr` | `DBOLLO_ADDR` | `:8080` | 监听地址 |
| `-data` | `DBOLLO_DATA` | `./data` | 数据目录，存放 `dbollo.db` 和 `master.key`（使用 SQLite 时） |
| `-db` | `DBOLLO_DB` | 空（SQLite） | 数据库地址：留空使用数据目录下的 SQLite；`mysql://用户:密码@主机:3306/库名` 或 `postgres://用户:密码@主机:5432/库名` 开启多副本模式 |
| `-master-key-file` | `DBOLLO_MASTER_KEY_FILE` | | 从文件读取主密钥（64 位十六进制），适合 Kubernetes Secret 挂载 |
| `-node-id` | `DBOLLO_NODE_ID` | 主机名 + 随机后缀 | 副本名称，显示在 `/api/cluster` 和 `/healthz` 中 |
| `-advertise` | `DBOLLO_ADVERTISE` | | 本副本对外地址，仅用于展示 |
| `-demo` | | `false` | 空库启动时导入演示数据 |
| `-version` | | | 打印版本号 |
| | `DBOLLO_ADMIN_PASSWORD` | `admin123` | 首次启动时创建的 admin 密码 |
| | `DBOLLO_MASTER_KEY` | 自动生成 | 敏感配置主密钥，64 位十六进制；设置后不再读取 `master.key`。使用 MySQL / PostgreSQL 时必填（或用 `-master-key-file`），所有副本必须相同，不一致的副本会拒绝启动 |
| | `DBOLLO_EVENT_POLL` | `100ms` | 多副本模式下读取其他副本变更事件的间隔，决定跨节点推送延迟的上限 |
| | `DBOLLO_WEBHOOK_POLL` | `1s` | 检查到期 Webhook（其他副本留下的、等待重试的）的间隔；本副本产生的通知提交后立即投递 |
| | `DBOLLO_TZ` | `Asia/Shanghai` | 新建发布窗口时的默认时区（每个窗口也可单独设置） |

> ⚠️ 生产环境请务必设置 `DBOLLO_ADMIN_PASSWORD`，并妥善备份 `master.key`（或改用 `DBOLLO_MASTER_KEY`）。主密钥丢失后，已加密的敏感配置无法解密。

## 运维

- **健康检查**：`GET /healthz`，返回中带副本名称 `node`
- **指标**：`GET /metrics`（Prometheus 格式），包括请求数、配置拉取数、304 次数、发布次数、推送事件数、当前订阅连接数、Webhook 成功与失败数、待投递的 Webhook 数（`dbollo_webhooks_pending`）；多副本时另有 `dbollo_leader`（本副本是否为主节点）和 `dbollo_cluster_events_received_total`（收到的其他副本变更事件数）。
- **集群状态**：`GET /api/cluster`（管理员），列出各副本、存活状态、当前主节点和订阅连接数。
- **备份**：SQLite 停机后复制整个数据目录即可，不停机时可用 `sqlite3 dbollo.db ".backup backup.db"`；MySQL / PostgreSQL 用各自的备份工具，同时保管好主密钥。
- **滚动升级**：多副本模式下逐个重启副本即可，数据库迁移在启动时加锁执行，同时启动多个副本也只会执行一次。
- **优雅退出**：收到 `SIGINT` / `SIGTERM` 后关闭所有推送连接，客户端会自动重连。
- **反向代理**：SSE 需要关闭代理缓冲，例如 Nginx 中为 `/v1/watch` 设置 `proxy_buffering off;` 和足够长的 `proxy_read_timeout`。

## 性能

在一台 4 核云主机上，服务端、数据库与压测程序同机运行（`make load`、`make load-cluster`）。2000 个 SSE 订阅连接，发布一次，统计所有订阅者收到推送的耗时（含发布接口耗时）；拉取为 32 并发：

| 部署 | 推送 p50 | 推送 p99 | 配置拉取 | 拉取命中 304 |
| --- | --- | --- | --- | --- |
| SQLite 单机 | 16.8 ms | 22.3 ms | 约 50,000 次/秒 | 约 61,000 次/秒 |
| PostgreSQL 17 单副本 | 40.4 ms | 46.3 ms | 约 46,000 次/秒 | 约 59,000 次/秒 |
| PostgreSQL 17 三副本 | 45.5 ms | 86.6 ms | 约 54,000 次/秒 | 约 64,000 次/秒 |
| MySQL 8.4 单副本 | 31.6 ms | 37.2 ms | 约 50,000 次/秒 | 约 60,000 次/秒 |
| MySQL 8.4 三副本 | 54.4 ms | 117.5 ms | 约 53,000 次/秒 | 约 60,000 次/秒 |

三副本时订阅者均匀分布在三个副本上，发布落在其中一个，另外两个副本在下一次事件轮询（默认 100 ms 一次）时收到变更，实测跨副本唤醒约 30 ms。三个副本与数据库在同一台 4 核机器、同一进程中运行，所以拉取吞吐没有随副本数增加；实际部署时拉取由各副本的内存缓存直接返回，吞吐大致随副本数线性增长。单个订阅者推送延迟约 1 ms。

故障切换（`cmd/dbollo/cluster_e2e_test.go`，3 个进程 + 负载均衡）：强制杀掉 Go SDK 正在连接的副本后，SDK 约 1 秒后重连到其他副本并收到新发布；主节点（负责定时发布和清理任务）被杀后由其他副本在 10 秒租约内接管。

作为参照，Apollo 默认每 1 秒扫描一次数据库发现新发布，推送延迟的下限就在这个量级。以上数据只说明数量级，实际结果取决于硬件和网络。

## 测试

```bash
make test        # Go vet + 竞态检测下的全部 Go 测试 + 前端类型检查与单元测试
make load        # 本地压测
make test-postgres  # 在 PostgreSQL 上跑全部 Go 测试，含集群与故障切换（DB_POSTGRES 指定地址）
make test-mysql     # 在 MySQL 上跑全部 Go 测试（DB_MYSQL 指定地址）
make load-cluster   # 三副本压测，需设置 DBOLLO_TEST_DB
make test-java   # Java SDK 单元测试 + 对真实服务端的集成测试（需要 JDK 17+ 与 Maven）
make test-python # Python SDK 单元测试 + 集成测试（需要 Python 3.10+，先 pip install -e "sdk/python[test]"）
make test-node   # Node.js SDK 单元测试 + 集成测试（需要 Node.js 20+）
```

测试覆盖：

| 模块 | 内容 |
| --- | --- |
| core | 发布与客户端拉取、Schema 拦截发布、敏感值加密 / 打码 / 鉴权、任意版本回滚、比例灰度分布（1000 个实例 50% 落在 400～600）、审批流程（禁止自批、过期、驳回）、权限与令牌、集群回退、环境对比与同步、全局搜索、演示数据；公共命名空间关联与覆盖（properties / YAML 合并、组合版本 ID、推送、灰度穿透、合并后 Schema、删除保护）、发布窗口（跨天、紧急发布权限）、应用 / 全局冻结、定时发布（到点执行、作废、取消、被冻结拦下、审批后定时）、灰度期间全量（结束 / 保留）、数据库迁移；Webhook 落库投递（副本发送前崩溃后由其他副本补发、租约过期接管、重试编号不变、重试耗尽标记失败、各类发布事件都入队、3 个副本并发投递不重复） |
| httpapi | 控制台完整流程（登录、发布、查看敏感值、ETag/304、令牌权限、回滚、文本模式、搜索、审计、指标、SPA 路由、退出）、SSE 与长轮询推送、Webhook 签名与投递编号、空列表序列化、公共命名空间关联后公共发布推送到关联应用、冻结返回 409 与紧急发布、定时发布执行、灰度期间全量 |
| 集群（MySQL / PostgreSQL） | 跨副本推送、共享在线实例列表、只有一个主节点及崩溃后接管、定时发布只执行一次、崩溃副本遗留的定时发布被重新执行、并发启动只初始化一次且并发发布版本号不重复、主密钥不一致拒绝启动；3 进程 + 负载均衡的故障切换（强杀推送节点后 SDK 继续收到发布）。CI 在 MySQL 8.4 与 PostgreSQL 17 上各跑一遍全部 Go 测试 |
| formats | properties 往返（含首尾空格、转义、续行）、各格式校验、差异计算、JSON / YAML / text 合并 |
| secure | 加解密、会话签名、密码、令牌 |
| push | 路由与非阻塞发布 |
| sdk | 通过标签灰度实时更新并触发回调、YAML 原文、服务端宕机时使用本地缓存启动、连上后重连等待清零、`MaxBackoff` 上限 |
| Java SDK | 26 个测试：客户端灰度推送、敏感配置与令牌、长轮询、鉴权、宕机从缓存启动后自动重连；Spring 中 `@Value` / `@ConfigurationProperties` 热更新、YAML/JSON 展开、`fail-fast`；在 Spring Boot 3.5 与 4.2 上各跑一遍，见 [sdk/java](sdk/java/README.md#测试) |
| Python SDK | 27 个测试：同步与 asyncio 客户端、灰度推送、敏感配置与令牌、长轮询、鉴权、YAML/JSON 展开、宕机从缓存启动后自动重连、推送延迟；在 Python 3.10 与 3.13 上各跑一遍，见 [sdk/python](sdk/python/README.md#测试) |
| Node.js SDK | 29 个测试：回调与异步迭代器、灰度推送、敏感配置与令牌、长轮询、鉴权、YAML/JSON 展开、宕机从缓存启动后自动重连、推送延迟；在 Node.js 20 与 22 上各跑一遍，见 [sdk/node](sdk/node/README.md#测试) |
| web | 路径转义、灰度规则描述、发布窗口描述、时间格式化、错误对象 |

## 项目结构

```
dbollo/
├── server/                    # Go 服务端（模块 github.com/Chenfyuan/dbollo/server）
│   ├── cmd/dbollo/            # 启动入口
│   ├── internal/core/         # 领域服务：发布、灰度、审批、公共命名空间、发布管控、权限、审计、Webhook
│   ├── internal/formats/      # 多格式解析、JSON Schema 校验、差异
│   ├── internal/push/         # 进程内推送中心（跨副本由 core 的事件表转发）
│   ├── internal/testdb/       # 测试用数据库：SQLite 或 DBOLLO_TEST_DB 指定的 MySQL / PostgreSQL
│   ├── internal/secure/       # 加密、会话、令牌
│   ├── internal/httpapi/      # HTTP 接口与指标
│   ├── internal/webui/        # 内嵌的前端构建产物
│   └── sdk/dbollo/            # Go SDK
├── sdk/java/                  # Java SDK 与 Spring Boot Starter（Maven）
├── sdk/python/                # Python SDK（同步 + asyncio）
├── sdk/node/                  # Node.js SDK（TypeScript，ESM + CommonJS）
├── web/                       # React + TypeScript 控制台
├── deploy/                    # docker-compose 与 Kubernetes 多副本部署示例
├── docs/                      # 设计说明与截图
├── scripts/dist.sh            # 多平台发行包构建
├── Dockerfile
└── Makefile
```

## 已知限制与路线图

默认的“单节点 + SQLite”部署成本最低，需要高可用时换成 MySQL / PostgreSQL 多副本。目前的限制：

- SQLite 模式没有高可用，依靠客户端本地缓存保证服务端短暂不可用时业务不受影响；
- 多副本模式下所有写操作在数据库中串行执行（发布本身是低频操作，实测 40 个并发发布无冲突），数据库本身的高可用需要用 MySQL / PostgreSQL 自己的主从或托管服务来保证；
- 多副本模式下其他副本的变更最迟在一次事件轮询（默认 100 ms）后推送；副本被强制杀掉时，连在它上面的客户端要等 SDK 重连（各 SDK 首次重连间隔 1 秒，连上后间隔清零）；
- Webhook 至少投递一次，极少数情况下会重复（按 `X-Dbollo-Delivery` 去重），不同通知之间不保证顺序；
- 公共命名空间发布时，只会触发公共命名空间所属应用的 Webhook，关联应用的 Webhook 不会收到通知（客户端推送不受影响）；
- JSON 合并后的输出按 key 排序；YAML 被覆盖的节点上的注释不会保留；
- 定时发布由服务端（多副本时为主节点）每秒检查一次，执行时间精度约 1 秒；服务端停机期间到点的定时发布会在启动后补发（仍会检查发布窗口和冻结）；主节点在执行中途崩溃时，新主节点约 2 分钟后重新执行；
- 官方 SDK 目前有 Go、Java（含 Spring Boot）、Python 和 Node.js，Java、Python、Node.js SDK 还没有发布到 Maven Central / PyPI / npm；
- 修改密码后，该账号在所有副本上的控制台登录立即失效（当前浏览器保持登录）；访问令牌不受影响，需要时请单独吊销。

路线图：

- [x] 存储层支持 MySQL / PostgreSQL，多副本部署
- [x] 公共命名空间与关联覆盖
- [x] Java SDK 与 Spring Boot 集成
- [x] Python、Node.js SDK
- [x] 定时发布、发布窗口与变更冻结
- [ ] OIDC / LDAP 单点登录

## 参与贡献

欢迎提交 Issue 和 Pull Request。提交前请运行 `make test` 确保测试通过，Go 代码需经过 `gofmt`。

## 许可证

[Apache License 2.0](LICENSE)

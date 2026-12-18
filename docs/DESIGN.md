# Dbollo 设计说明

本文记录 Dbollo（大菠萝配置中心）的设计思路：先分析 Apollo 的架构和痛点，再说明 Dbollo 的整体架构、数据模型、推送机制、灰度算法和安全设计。

- [1. Apollo 分析](#1-apollo-分析)
- [2. 设计目标](#2-设计目标)
- [3. 总体架构](#3-总体架构)
- [4. 核心模型](#4-核心模型)
- [5. 发布与推送](#5-发布与推送)
- [6. 灰度发布](#6-灰度发布)
- [7. 校验、审批与回滚](#7-校验审批与回滚)
- [8. 安全设计](#8-安全设计)
- [9. 接口一览](#9-接口一览)
- [10. 取舍与后续规划](#10-取舍与后续规划)

---

## 1. Apollo 分析

分析基于 [apolloconfig/apollo](https://github.com/apolloconfig/apollo) 主干源码（版本号 3.2.0-SNAPSHOT）。

### 1.1 组件

| 组件 | 职责 | 部署要求 |
| --- | --- | --- |
| Config Service | 给客户端提供配置读取和长轮询推送 | 每个环境一套 |
| Admin Service | 给 Portal 提供配置修改、发布接口 | 每个环境一套 |
| Meta Server | 给客户端和 Portal 提供服务发现地址 | 与 Config Service 同进程 |
| Eureka | Config Service / Admin Service 的注册中心 | 与 Config Service 同进程 |
| Portal | 管理界面、权限、审批 | 全局一套 |
| MySQL | ConfigDB（每个环境一个）+ PortalDB | 至少两个库 |

一套“DEV / FAT / UAT / PRO”四环境的 Apollo，最少要部署 4 套 Config + Admin Service、1 个 Portal 和 5 个数据库，运维成本主要花在这里。

### 1.2 推送链路

1. Admin Service 发布时向 `ReleaseMessage` 表插入一行。
2. 每个 Config Service 里的 `ReleaseMessageScanner` 定时扫描这张表，默认间隔 `apollo.message-scan.interval = 1000ms`。
3. 扫到新消息后，唤醒挂在 `/notifications/v2` 上的长轮询请求。
4. 客户端收到通知后，再发一次请求拉取完整配置。

因此一次发布到客户端拿到新值，正常需要“最长 1 秒扫描延迟 + 一次通知 + 一次拉取”。数据库也要承受所有 Config Service 实例的持续轮询。

### 1.3 主要短板

| 方面 | Apollo 现状 | 影响 |
| --- | --- | --- |
| 部署 | 5 类组件 + 每环境独立 ConfigDB | 起步门槛高，小团队难以落地 |
| 推送 | 数据库轮询（默认 1s）+ 长轮询 | 有固有延迟，数据库常驻压力 |
| 灰度 | 只能按 IP、标签、AppId 精确匹配 | 没有“按 10% 实例”这种比例灰度 |
| 校验 | 只校验格式能否解析 | 类型、范围、必填项错了也能发布出去 |
| 敏感配置 | 明文存储、明文展示 | 数据库或界面泄露即泄露密码 |
| 回滚 | 界面只能回滚到上一个版本 | 想回到三天前的版本要手工改 |
| 审批 | 只有简单的“发布审核” | 缺少申请单、过期检测、审计闭环 |
| 前端 | AngularJS 1.x | 技术栈老，交互和视觉都偏旧 |
| 环境对比 | 无原生对比 / 同步 | 上线前核对配置靠人工 |
| 可观测 | 依赖 Spring Boot Actuator | 无面向配置业务的指标 |

### 1.4 Apollo 做得好、Dbollo 应保留的设计

- 应用 / 环境 / 集群 / 命名空间四级模型，清晰且已被广泛接受。
- “草稿 → 发布 → 版本”的发布语义，客户端只看已发布版本。
- 客户端本地缓存兜底，配置中心宕机不影响已运行的应用。
- 集群配置缺失时回退到 default 集群。
- 长轮询协议简单，任何语言都能接入。

---

## 2. 设计目标

1. **一个二进制跑起来**：不依赖 MySQL、注册中心、JVM；一个进程管理所有环境。
2. **推送要快**：发布后毫秒级送达，不靠扫库。
3. **坏配置发不出去**：语法 + JSON Schema 双重校验，发布前拦截。
4. **生产改动可控**：比例 / IP / 标签灰度、双人审批、任意版本回滚、完整审计。
5. **敏感配置默认安全**：加密落库、界面打码、查看留痕、客户端凭令牌读取。
6. **兼容 Apollo 习惯**：保留四级模型、草稿发布语义、长轮询协议、集群回退。
7. **界面简洁**：现代化前端，常用操作不超过两次点击。

---

## 3. 总体架构

```mermaid
flowchart LR
  subgraph Clients[业务应用]
    SDK[Go SDK<br/>SSE + 本地缓存]
    HTTP[任意语言<br/>HTTP 拉取 / 长轮询]
    CI[CI / 脚本<br/>Open API]
  end
  subgraph Dbollo[dbollo 单进程]
    UI[Web 控制台<br/>React，内嵌在二进制里]
    API[管理 API<br/>/api/*]
    CAPI[客户端 API<br/>/v1/*]
    Core[core 领域服务<br/>发布 / 灰度 / 审批 / 权限]
    Hub[push.Hub<br/>进程内发布订阅]
    Sec[secure<br/>AES-GCM / 会话 / 令牌]
    DB[(SQLite<br/>WAL 模式)]
  end
  WH[Webhook 接收方]
  Prom[Prometheus]

  UI --> API --> Core
  CI --> API
  SDK --> CAPI
  HTTP --> CAPI
  CAPI --> Core
  Core --> DB
  Core --> Sec
  Core -- 发布事件 --> Hub -- SSE / 长轮询唤醒 --> CAPI
  Core -- HMAC 签名 --> WH
  Prom --> CAPI
```

### 3.1 代码结构

| 包 | 职责 |
| --- | --- |
| `server/cmd/dbollo` | 启动入口：参数、数据目录、优雅退出、演示数据 |
| `server/internal/core` | 领域服务：应用、命名空间、草稿、发布、灰度、审批、权限、审计、Webhook |
| `server/internal/formats` | properties / json / yaml / text 解析与渲染、JSON Schema 校验、差异计算 |
| `server/internal/push` | 进程内推送中心，按“应用/环境/集群/命名空间”路由，发布永不阻塞 |
| `server/internal/secure` | AES-256-GCM 加密、密码哈希、会话签名、令牌生成 |
| `server/internal/httpapi` | HTTP 层：管理 API、客户端 API、指标、静态资源 |
| `server/internal/webui` | 通过 `go:embed` 内嵌前端构建产物 |
| `server/sdk/dbollo` | Go 客户端 SDK |
| `web/` | React 18 + TypeScript + Vite 前端 |

### 3.2 技术选型

| 选择 | 理由 |
| --- | --- |
| Go | 单文件静态编译、内存占用低、高并发长连接友好 |
| SQLite（modernc，纯 Go） | 零外部依赖、无需 CGO；WAL 模式下读写并发足够配置中心使用 |
| SSE | 基于普通 HTTP，穿透代理和网关；浏览器、curl 都能直接看；自带断线重连语义 |
| 长轮询 | 兼容 Apollo 风格的客户端，方便迁移 |
| React + Vite | 生态成熟、构建快；手写 CSS，产物 JS 约 80 KB（gzip） |

---

## 4. 核心模型

```mermaid
erDiagram
  APP ||--o{ NAMESPACE : has
  APP ||--o{ APP_MEMBER : has
  ENV ||--o{ CLUSTER : has
  NAMESPACE ||--o{ ITEM : "草稿（按 env/cluster）"
  NAMESPACE ||--o{ RELEASE : "版本（按 env/cluster）"
  RELEASE ||--o| HEAD : "当前线上"
  RELEASE ||--o| GRAY : "灰度中"
  NAMESPACE ||--o{ CHANGE_REQUEST : "发布申请"
  APP ||--o{ TOKEN : "访问令牌"
  APP ||--o{ WEBHOOK : "回调"
```

- **作用域（Scope）**：`应用 / 环境 / 集群 / 命名空间` 唯一确定一份配置。
- **命名空间格式**：`properties`（键值）、`json`、`yaml`、`text`。文档类格式整体存放在 `content` 这个 key 下。
- **草稿（items）**：每个作用域一份；改动先进草稿，不影响线上。
- **版本（releases）**：每次发布、回滚、灰度都会新增一个不可变版本，带标题、操作人、校验和。回滚也是新版本，历史不会被改写。
- **heads**：指向作用域当前线上版本。
- **grays**：指向灰度版本及其规则。
- **审计（audit）**：所有写操作和“查看敏感值”都会记录操作人、时间、作用域和详情。

数据表：`users, envs, apps, app_members, clusters, namespaces, items, releases, heads, grays, change_requests, tokens, webhooks, audit`。

---

## 5. 发布与推送

```mermaid
sequenceDiagram
  participant U as 控制台 / Open API
  participant C as core
  participant D as SQLite
  participant H as push.Hub
  participant S as SDK（SSE）
  U->>C: POST /publish
  C->>C: 语法 + Schema 校验
  C->>D: 事务：写 release，更新 head
  C->>H: Publish(scope)
  H-->>S: event: change（毫秒级）
  S->>C: GET /v1/configs/...（带 ETag）
  C-->>S: 新配置
  S->>S: 更新内存、写本地缓存、回调 OnChange
```

- 发布事务提交后才通知 Hub，客户端拉到的一定是已落库的版本。
- Hub 给每个订阅者一个带缓冲的通道；某个慢客户端缓冲满时，这条事件对它丢弃，**不会阻塞发布**。它在收到下一条事件或重连时会按已知版本号补齐。
- SSE 每 20 秒发一次心跳，防止被代理断开；客户端断线后带上已知版本号重连，服务端发现版本不一致会立即补发。
- 长轮询 `/v1/notifications` 默认最长挂 60 秒，有变化立即返回 200，否则 304。
- 拉取接口支持 `ETag / If-None-Match`，未变化时返回 304，几乎没有开销。
- 集群回退：某集群下没有该命名空间的发布时，自动返回 default 集群的配置；响应里的 `cluster` 字段会显示实际生效的集群，控制台也会提示。

### 5.1 实测数据

在一台 4 核云主机上，服务端与压测客户端同机（命令：`make load`）：

| 场景 | 结果 |
| --- | --- |
| 2000 个 SSE 连接同时订阅，发布一次 | p50 12.9 ms，p99 16.8 ms（含发布接口本身耗时） |
| 单个订阅者的推送延迟（自动化测试） | 约 1 ms |
| 配置拉取，32 并发，无 ETag | 约 36,000 次/秒 |
| 配置拉取，32 并发，带 ETag（304） | 约 44,000 次/秒 |

数据只说明数量级，实际结果取决于硬件和网络。

---

## 6. 灰度发布

灰度版本与线上版本并存。客户端每次请求时，按以下规则判断是否命中灰度，**满足任意一条即命中**：

1. **IP / 网段**：客户端 IP 在列表中，支持 `10.0.1.12` 和 `10.0.0.0/16`。
2. **标签**：客户端带的标签（如 `canary`）与规则相交。
3. **比例**：`FNV-32a(实例 ID) % 100 < 百分比`，没有实例 ID 时用 IP。

比例灰度按实例 ID 稳定分桶：同一实例永远落在同一个桶，不会在新旧配置之间来回切换；把比例从 10% 调到 30% 时，原来那 10% 的实例仍在灰度内。

修改灰度规则会立即推送给所有订阅者，客户端无需重启即可进入或退出灰度。灰度可以：

- **全量发布**：把灰度内容作为新的正式版本发布，并结束灰度。
- **撤销灰度**：所有实例回到线上版本。

灰度进行中，控制台实时显示命中实例数。为避免版本关系混乱，灰度期间不允许再做全量发布。

---

## 7. 校验、审批与回滚

### 7.1 校验

- **语法**：JSON、YAML 必须能解析；properties 的 key 只允许字母、数字和 `_ . - : [ ] / @`。
- **JSON Schema**：每个命名空间可配置 Schema。properties 命名空间会先把值按 Schema 的类型转换为数字、布尔值，再校验，所以 `server.port=abc` 会被拦下。
- 控制台编辑文档类配置时实时校验，发布接口会再校验一次，校验不通过返回 400 和逐条问题。

### 7.2 审批（四眼原则）

- 命名空间可开启“发布需审批”。开启后，发布按钮变为“提交发布申请”。
- 申请单记录提交时的草稿快照。审批人必须是**另一位**负责人，不能自批。
- 如果提交后草稿又被改动，申请自动变为“已过期”，防止审的和发的不是同一份内容。
- 支持批准、驳回、撤回；所有动作进入审计日志。

### 7.3 回滚

- 可以回滚到**任意**历史版本，而不只是上一个版本。
- 回滚会生成一个新版本（标题注明“回滚到 vN”），历史完整保留。
- 可选择同时把草稿恢复到该版本，避免下一次发布把错误改动带回来。
- 任意两个版本之间都可以做差异对比。

---

## 8. 安全设计

| 主题 | 做法 |
| --- | --- |
| 敏感配置 | AES-256-GCM 加密后入库，前缀 `enc:v1:`；界面显示为 `••••••`；“查看”需要编辑权限且写入审计 |
| 客户端读取敏感值 | 只有持有 `client` 令牌的客户端才拿到明文，匿名客户端拿不到 |
| 主密钥 | 优先读环境变量 `DBOLLO_MASTER_KEY`（64 位十六进制），否则在数据目录生成 `master.key`（权限 0600） |
| 登录会话 | HMAC 签名 Cookie `dbollo_session`，`HttpOnly`、`SameSite=Strict`，有效期 12 小时 |
| 密码 | 加盐哈希存储，最少 8 位 |
| 访问令牌 | 格式 `dbk_...`，库中只存哈希，明文只在创建时显示一次；权限分 `client`、`openapi:read`、`openapi:write`，可限定单个环境 |
| 权限 | 系统管理员 + 应用内负责人 / 编辑者 / 只读者三种角色 |
| 受保护环境 | 默认 PRO 为受保护环境，发布时额外提醒 |
| Webhook | 请求体用 HMAC-SHA256 签名，放在 `X-Dbollo-Signature: sha256=...`，失败重试 3 次 |

---

## 9. 接口一览

### 9.1 客户端 API（无需登录）

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/v1/configs/{app}/{env}/{cluster}/{ns}` | 拉取配置（JSON），支持 ETag |
| GET | `/v1/configs/{app}/{env}/{cluster}/{ns}/raw` | 拉取原文（properties / json / yaml / text） |
| GET | `/v1/watch?app=&env=&cluster=&ns=名称:已知releaseId` | SSE 订阅，可同时订阅多个命名空间 |
| GET | `/v1/notifications?app=&env=&ns=名称:已知releaseId&timeout=60` | 长轮询 |

客户端可通过 `instance`（实例 ID）、`ip`、`labels`（逗号分隔）参数参与灰度；令牌放在 `Authorization: Bearer dbk_...` 或 `?token=`。

### 9.2 管理 / Open API

控制台和 Open API 使用同一套 `/api/*` 接口；Open API 用 `Authorization: Bearer dbk_...` 认证。命名空间相关接口的前缀为：

```
/api/apps/{app}/envs/{env}/clusters/{cluster}/namespaces/{ns}
```

| 方法 | 路径（相对前缀） | 说明 |
| --- | --- | --- |
| GET | `` | 命名空间状态：草稿、待发布改动、校验结果、灰度、待审批申请 |
| PUT / DELETE | `/items/{key}` | 新增或修改 / 删除一个配置项 |
| PUT | `/text` | 以文本方式整体保存草稿 |
| POST | `/discard` | 放弃草稿改动 |
| POST | `/publish` | 发布（开启审批时为提交申请；可带灰度规则） |
| GET | `/releases`、`/releases/{id}` | 发布历史与版本详情 |
| GET | `/diff?from=&to=` | 两个版本之间的差异 |
| POST | `/rollback` | 回滚到指定版本 |
| PUT | `/gray` | 修改灰度规则 |
| POST | `/gray/promote`、`/gray/abort` | 灰度全量 / 撤销 |
| GET | `/instances` | 最近访问过的客户端实例 |

其他接口：`/api/login`、`/api/me`、`/api/overview`、`/api/apps`、`/api/envs`、`/api/users`、`/api/requests`、`/api/compare`、`/api/sync`、`/api/search`、`/api/audit`、`/api/apps/{app}/members|tokens|webhooks`、`/api/schema/check`。

### 9.3 运维接口

| 路径 | 说明 |
| --- | --- |
| `/healthz` | 健康检查 |
| `/metrics` | Prometheus 指标：`dbollo_http_requests_total`、`dbollo_config_fetches_total`、`dbollo_config_not_modified_total`、`dbollo_releases_total`、`dbollo_push_events_total`、`dbollo_watchers`、`dbollo_webhooks_sent_total`、`dbollo_webhook_errors_total` |

---

## 10. 取舍与后续规划

当前版本有意选择了“单节点 + 嵌入式数据库”，换取极低的部署成本。已知限制：

- **单节点**：没有内置高可用。客户端本地缓存保证服务端短暂不可用时业务不受影响；数据可通过备份数据目录恢复。
- **实例列表在内存中**：重启后需要等客户端重新连上才会显示。
- **没有公共命名空间 / 关联命名空间**：Apollo 的“公共配置被多个应用继承”目前不支持。
- **SDK 只有 Go**：其他语言可直接用 HTTP + SSE / 长轮询接入。
- **灰度期间不能全量发布**：需先全量或撤销灰度。
- **控制台暂无“修改自己密码”的页面**：接口 `POST /api/me/password` 已提供。

规划方向：

1. 存储层抽象，支持 MySQL / PostgreSQL，多副本部署时通过数据库通知或消息队列跨节点广播发布事件。
2. 公共命名空间与关联覆盖。
3. Java（含 Spring 集成）、Python、Node.js SDK。
4. 定时发布、发布窗口与变更冻结。
5. 对接企业 SSO（OIDC / LDAP）。

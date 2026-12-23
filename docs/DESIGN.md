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
- [11. 高可用](#11-高可用)
- [12. 从 Apollo 导入](#12-从-apollo-导入)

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

1. **一个二进制跑起来**：默认不依赖 MySQL、注册中心、JVM；一个进程管理所有环境。需要高可用时同一个二进制接上 MySQL / PostgreSQL 多副本运行（见[第 11 节](#11-高可用)）。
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
| `server/internal/core/dbx.go` | 数据库方言：SQLite / MySQL / PostgreSQL 的 SQL 改写、建表与迁移、写锁、初始化锁 |
| `server/internal/core/cluster.go` | 多副本协调：变更事件、心跳、主节点租约、共享实例列表、主密钥校验 |
| `server/internal/core/keyring.go`、`reencrypt.go` | 密钥环：数据密钥的版本、包装、轮换、销毁，以及轮换后的后台重新加密 |
| `server/internal/kms` | 主密钥（KEK）：本地密钥、Vault Transit / KV、AWS KMS、RSA 恢复密钥 |
| `server/internal/secure` | AES-256-GCM 加密（按数据密钥版本）、密码哈希、会话签名、令牌生成 |
| `server/internal/httpapi` | HTTP 层：管理 API、客户端 API、指标、静态资源 |
| `server/internal/webui` | 通过 `go:embed` 内嵌前端构建产物 |
| `server/sdk/dbollo` | Go 客户端 SDK |
| `web/` | React 18 + TypeScript + Vite 前端，界面用 shadcn/ui + Tailwind CSS |

### 3.2 技术选型

| 选择 | 理由 |
| --- | --- |
| Go | 单文件静态编译、内存占用低、高并发长连接友好 |
| SQLite（modernc，纯 Go） | 默认存储：零外部依赖、无需 CGO；WAL 模式下读写并发足够配置中心使用 |
| MySQL 8 / PostgreSQL 13+（go-sql-driver、pgx，纯 Go） | 多副本部署的共享存储；企业里最常见的两种数据库，备份和主从都有现成方案 |
| SSE | 基于普通 HTTP，穿透代理和网关；浏览器、curl 都能直接看；自带断线重连语义 |
| 长轮询 | 兼容 Apollo 风格的客户端，方便迁移 |
| React + Vite | 生态成熟、构建快 |
| shadcn/ui + Tailwind CSS | 组件源码直接放在 `web/src/components/ui`，样式可以随意改；基于 Radix，键盘操作和读屏可用；支持浅色 / 深色主题。产物 JS 约 165 KB、CSS 约 10 KB（gzip） |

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
  NAMESPACE ||--o{ NAMESPACE : "关联公共命名空间"
  NAMESPACE ||--o{ SCHEDULE : "定时发布"
  APP ||--o{ RELEASE_POLICY : "发布窗口（按环境）"
  APP ||--o{ FREEZE : "冻结（也可全局）"
```

- **作用域（Scope）**：`应用 / 环境 / 集群 / 命名空间` 唯一确定一份配置。
- **命名空间格式**：`properties`（键值）、`json`、`yaml`、`text`。文档类格式整体存放在 `content` 这个 key 下。
- **草稿（items）**：每个作用域一份；改动先进草稿，不影响线上。
- **版本（releases）**：每次发布、回滚、灰度都会新增一个不可变版本，带标题、操作人、校验和。回滚也是新版本，历史不会被改写。
- **heads**：指向作用域当前线上版本。
- **grays**：指向灰度版本及其规则。
- **审计（audit）**：所有写操作和“查看敏感值”都会记录操作人、时间、作用域和详情。

- **公共命名空间**：`namespaces.public = 1` 的命名空间可被其他应用关联；关联命名空间在本应用里只存覆盖项（`link_app` 指向公共命名空间所属应用）。
- **发布管控**：`release_policies` 存每个应用、每个环境的发布窗口，`freezes` 存冻结时段（`app_id` 为空表示全局），`schedules` 存定时发布。

数据表：`users, envs, apps, app_members, clusters, namespaces, items, releases, heads, grays, change_requests, tokens, webhooks, webhook_deliveries, audit, release_policies, freezes, schedules`。

表结构升级用 SQLite 的 `PRAGMA user_version` 记录版本：启动时按顺序执行未执行过的迁移（加列、建表），旧数据目录直接升级，无需手工处理。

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

在一台 4 核云主机上，服务端、数据库与压测客户端同机（命令：`make load`、`make load-cluster`）。2000 个 SSE 连接同时订阅，发布一次，统计全部订阅者收到推送的耗时（含发布接口本身耗时）；拉取为 32 并发：

| 部署 | 推送 p50 | 推送 p99 | 拉取，无 ETag | 拉取，带 ETag（304） |
| --- | --- | --- | --- | --- |
| SQLite 单机 | 16.8 ms | 22.3 ms | 约 50,000 次/秒 | 约 61,000 次/秒 |
| PostgreSQL 17 单副本 | 40.4 ms | 46.3 ms | 约 46,000 次/秒 | 约 59,000 次/秒 |
| PostgreSQL 17 三副本 | 45.5 ms | 86.6 ms | 约 54,000 次/秒 | 约 64,000 次/秒 |
| MySQL 8.4 单副本 | 31.6 ms | 37.2 ms | 约 50,000 次/秒 | 约 60,000 次/秒 |
| MySQL 8.4 三副本 | 54.4 ms | 117.5 ms | 约 53,000 次/秒 | 约 60,000 次/秒 |

单个订阅者的推送延迟（自动化测试）约 1 ms。三副本的数字来自同一进程内的 3 个副本，共用 4 个核，所以拉取吞吐没有随副本数增加。

数据只说明数量级，实际结果取决于硬件和网络。独立进程、最多 1.5 万个长连接、内存与 GC 停顿、裸 `net/http` 对照和拉取接口 CPU 剖析，见 [压测报告](BENCHMARK.md)。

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

灰度进行中，控制台实时显示命中实例数。

灰度期间也可以直接全量发布（以及回滚、批准申请），但必须说明灰度怎么处理，否则返回 409：

- `grayStrategy: "end"`：发布新版本并结束灰度，所有实例回到同一份配置。
- `grayStrategy: "keep"`：发布新版本，灰度继续指向原来的灰度版本，灰度规则不变。适合“线上紧急修复一个 key，灰度实验继续跑”。

### 6.1 指标门禁与自动放量（1.4）

用法见 [GATES.md](GATES.md)，这里记设计上的取舍：

- **三态判定。** 每次判定是通过、失败或不确定。没有数据、NaN、来源不可达、查询写错都算不确定：不放量也不撤销；自动放量持续不确定超过时限就暂停，指标恢复后也要人点继续。宁可停下来，也不在看不清的时候替人做决定。
- **失败才撤销，撤销不受管控。** 连续失败 N 次撤销（或暂停）。撤销只是回到已经在线上的版本，所以发布窗口和冻结不拦它；放量和全量会被拦，到点后自动继续。
- **指标来源只在服务端配。** 门禁里只能选来源的名字，地址和认证由运维在 `-metric-sources` / `DBOLLO_PROMETHEUS_URL` 里配，避免负责人借门禁让服务端访问任意地址（和 Webhook 的出站限制同一个考虑）。`MetricSource` 是接口，2.0 的 SDK 效果上报会作为另一种来源接进来。
- **灰度组从实例注册表来。** 查询里的 `{{grayIDs}}` 等变量由服务端按当前在线实例是否命中灰度生成，用户不用自己维护灰度实例列表。
- **状态全在数据库。** 每个灰度一行 `rollouts`（`watch` 只观察，`auto` 还会放量），判定记录在 `gate_evals`（每个最多留 200 条），告警在 `gate_alerts`。主节点每秒检查到期的判定（和定时发布分开的循环）；每次状态变化在一个写事务里按 `rev` 和灰度本身做条件更新，主节点切换或短暂双主时同一步只执行一次。
- **人优先。** 人工改灰度规则会暂停自动放量；人工全量、撤销、重新灰度发布会在同一个事务里结束观察。开启自动放量要有手动全量的权限（需审批的命名空间只有负责人可以），因为它最后会自动全量。

---

## 6A. 公共命名空间

### 6A.1 模型

基础组件（Redis、MQ、日志等）的配置由一个应用维护在**公共命名空间**里，其他应用**关联**后直接使用，并可以按应用覆盖其中的个别配置：

```
infra-common / PRO / default / common.redis   ← 公共层（所有关联应用共享）
order-service / PRO / default / common.redis  ← 关联层（只存 order-service 的覆盖项）
```

- 公共命名空间的名字全局唯一；关联命名空间与其同名、同格式，不能改格式。
- 关联层有自己的草稿、版本、灰度、审批、回滚，与普通命名空间一样；没有发布过时，客户端拿到的就是公共层。
- 公共层有关联时不能删除，也不能取消“公共”，需先取消关联（返回 409 并列出关联方）。

### 6A.2 合并规则

客户端拿到的是两层合并后的结果，规则按格式区分：

| 格式 | 合并方式 |
| --- | --- |
| properties | 按 key 合并，关联层的 key 覆盖公共层 |
| JSON / YAML | 对象深度合并；数组和标量整体替换；合并后 JSON 的 key 会排序 |
| text | 关联层发布过就整体替换公共层 |

公共命名空间的 JSON Schema 作用在**合并后的结果**上：关联应用发布覆盖项时，会先与公共层当前线上版本合并再校验，错误信息以“合并公共配置后：”开头。

### 6A.3 版本号与推送

客户端协议不变，旧 SDK 无需升级：

- `releaseId` 为组合值：`1<<52 | fnv64a(公共层版本, 关联层版本) & (1<<52 - 1)`，始终小于 2^53，在 JavaScript 里也是安全整数；任意一层发布都会得到新的 `releaseId`。
- `version` 为两层版本号之和，单调递增。
- 响应里新增 `layers` 字段，列出每一层的应用、版本和发布时间，便于排查；旧 SDK 会忽略它。
- 订阅关联命名空间时，服务端同时监听两个作用域。公共层发布、灰度规则变化都会推送给所有关联应用的订阅者；ETag 由组合 `releaseId` 计算，任何一层变化都会失效。
- 灰度：公共层的灰度对关联应用同样生效（按客户端的实例、IP、标签判断）；关联层也可以单独灰度。两层都命中时两层都取灰度版本。

## 6B. 发布管控

### 6B.1 发布门禁

每次“会改变线上配置”的操作（发布、灰度全量、灰度规则保存、回滚、批准申请、定时发布执行）都会先过一道门禁，按顺序检查：

1. **变更冻结**：当前时间落在某个冻结时段里（全局冻结，或该应用在该环境的冻结）。
2. **发布窗口**：该应用在该环境配置了窗口，而当前时间不在任何窗口内。

不通过时返回 HTTP 409，正文为 `{"error": "...", "gate": {...}}`，`gate` 里有原因类型、冻结说明、下一次开放时间和当前用户能否紧急发布。控制台据此显示提示和“紧急发布”选项。`GET .../gate` 可以提前查询。

### 6B.2 发布窗口

- 按应用、按环境配置；不配置表示不限制。
- 每个窗口包含星期几（ISO，1–7）和起止时间 `HH:MM`；结束时间早于开始时间表示跨天（例如 22:00–02:00），`24:00` 表示当天结束。
- 时区可按策略设置，默认取 `DBOLLO_TZ`，未设置时为 `Asia/Shanghai`。

### 6B.3 变更冻结

- 应用级冻结可选环境（不选表示所有环境），由应用负责人或管理员创建；全局冻结只有管理员能创建。
- 冻结可以提前创建，到时自动生效、到期自动失效，也可以手动删除；删除写审计。

### 6B.4 紧急发布

被门禁拦下时，可以带上 `{"emergency": true, "emergencyReason": "..."}` 重试：

- 窗口外：应用负责人或管理员可以紧急发布。
- 应用级冻结期间：同上；全局冻结期间只有管理员可以。
- 原因必填；版本备注会带上“[紧急发布] 原因”，审计记一条 `release.emergency`。

### 6B.5 定时发布

- 发布时可指定 `scheduleAt`：服务端把当前草稿冻结成一份快照，存入 `schedules`，状态 `pending`；草稿可以继续改，不影响这次定时发布。
- 开启审批时，申请可以带定时时间：审批通过后按时发布，而不是立刻发布。
- 服务端每秒扫描一次到期任务，执行时再过一次门禁：
  - 线上版本在创建后被别人改过 → 标记 `stale`，不发布，避免覆盖他人的发布；
  - 门禁不通过（冻结、窗口外）或校验失败 → 标记 `failed` 并记录原因；
  - 成功 → `done`，记录生成的版本。
- 失败和作废会触发 Webhook `release.schedule-failed` / `release.schedule-stale`。
- 定时发布可以在执行前取消；服务停机期间错过的任务，重启后会立即执行（仍会检查 stale 和门禁）。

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
| 敏感配置 | AES-256-GCM 加密后入库，格式 `enc:v2:<数据密钥版本>:...`（1.2 及以前写入的是 `enc:v1:`，对应数据密钥 0）；界面显示为 `••••••`；“查看”需要编辑权限且写入审计 |
| 客户端鉴权 | 每个应用一个模式：`enforce`（无有效 `client` 令牌返回 401）、`warn`（照常返回非敏感配置，响应带 `X-Dbollo-Auth-Warning`，实例标为匿名）、`off`。新应用默认 `enforce`（`-client-auth-default`），`-client-auth-min` 给所有应用设下限。模式存在 `apps.client_auth`（0 关闭、1 强制、2 观察，0 / 1 与旧版本的布尔值含义相同，升级不用迁移数据）；鉴权结果和令牌缓存 10 秒，修改时随 `app` 事件在所有副本上立即失效。详见 [CLIENT-AUTH.md](CLIENT-AUTH.md) |
| 客户端读取敏感值 | 只有持有 `client` 令牌的客户端才拿到明文，匿名客户端拿不到 |
| 主密钥 | 信封加密：配置值用数据密钥加密，数据密钥用主密钥包装后存在 `dbollo_keys` / `dbollo_key_wraps`。主密钥可以是本地密钥（`DBOLLO_MASTER_KEY`、`-master-key-file`，或数据目录里权限 0600 的 `master.key`）、Vault Transit / KV 或 AWS KMS（`-kms`），还可加一把 RSA 离线恢复密钥。数据密钥可在线轮换，详见 [8.1](#81-密钥管理) 和[密钥管理](KEYS.md) |
| 登录会话 | 用当前数据密钥派生的 HMAC 签名 Cookie `dbollo_session`（轮换后旧会话在旧数据密钥销毁前仍有效），`HttpOnly`、`SameSite=Strict`，有效期 12 小时；Cookie 里带有由当前密码哈希派生的印记（HMAC，不可反推），每次请求比对，所以改密码后该用户在所有副本上的旧会话立即失效，不需要会话表 |
| 密码 | bcrypt 存储；8 个字符到 72 字节，首尾不能有空格，不能和用户名相同，不能是 `admin123` 等一小组常见密码；用户在控制台「账号设置」验证旧密码后修改（Open API 令牌不能改密码） |
| 首个管理员 | 没有默认密码：未设置 `DBOLLO_ADMIN_PASSWORD` 时生成 16 位随机密码打印到日志，并标记“必须改密码”；只有 `-demo` 用 `admin123`。旧版本留下的 `admin123` 在启动时检测到后同样标记“必须改密码” |
| 必须改密码 | 用户表 `must_change_password` 为 1 时，会话只能调用 `GET /api/me` 和 `POST /api/me/password`，其他接口返回 403 `password_change_required`，控制台只显示改密码页 |
| 登录锁定 | 用户表记录连续失败次数和锁定到期时间，存在数据库里所以多副本共享；默认连续 5 次锁 15 分钟（`DBOLLO_LOGIN_MAX_FAILURES`、`DBOLLO_LOGIN_LOCK_MINUTES`，0 关闭），锁定期间正确密码也拒绝，返回 429 和 `Retry-After`。另外每个副本在内存里限制同一地址 15 分钟内最多失败 30 次。不存在的用户名同样做一次 bcrypt，耗时一致 |
| 停用与删除 | 停用：`disabled=1`，登录和已有会话立即失效（每次请求都查用户状态），成员关系保留。删除：软删除，行保留、`deleted_at` 置位、密码哈希换成无法匹配的值、移除全部成员关系和环境授权；名字继续出现在审计和发布记录里，不能再给别人用，单点登录也无法自动把它建回来。应用唯一的负责人要先交接；最后一个可用管理员不能停用或删除 |
| 重置密码 | 管理员指定或自动生成（只返回一次），可要求下次登录修改；同时解锁。会话印记来自密码哈希，所以对方所有会话自动失效。所有管理员都进不来时用 `dbollo reset-password` 直接改库 |
| 访问令牌 | 格式 `dbk_...`，库中只存哈希，明文只在创建时显示一次；权限分 `client`、`openapi:read`、`openapi:write`，可限定单个环境 |
| 权限 | 系统管理员 + 应用内负责人 / 编辑者 / 只读者三种角色；负责人可以按环境给成员单独授权（`app_env_members`），在该环境替代应用角色 |
| 受保护环境 | 默认 PRO。应用编辑者在受保护环境只读，只有负责人和被单独授权为编辑者的成员能改草稿、发布、回滚、灰度和取消定时发布；发布时还会额外提醒。实际角色的计算见 `core.RoleIn`：管理员和负责人 → owner；有环境授权 → 授权角色；否则应用角色，编辑者在受保护环境降为只读。Open API 令牌按自己的权限，不受环境保护影响 |
| 限定环境的令牌 | 只能访问自己的环境；搜索、审计日志、审批申请、定时发布、冻结列表也只返回这个环境的条目，按 ID 取其他环境的申请或定时发布返回 404 |
| Webhook | 请求体用 HMAC-SHA256 签名，放在 `X-Dbollo-Signature: sha256=...`；`X-Dbollo-Delivery` 为通知编号，重试不变，供接收方去重；投递方式见 11.7 |

### 8.1 密钥管理

- **两层密钥**：数据密钥（32 字节，带版本号，同一时间只有一把当前密钥）直接加密配置值；主密钥只用来包装数据密钥，启动和轮换时调用，不在请求路径上。一把数据密钥可以有多份包装（主密钥、恢复密钥、迁移期间的旧主密钥），存在 `dbollo_key_wraps`；每把数据密钥旁存一个 HMAC 校验值，解包装后先比对。
- **从 1.1 升级**：第一次由 1.2 打开时，用旧主密钥解开一个现有敏感值确认无误后，把它导入为数据密钥 0。在第一次轮换前，写入格式仍是 `enc:v1:`，1.1 与 1.2 副本可混跑。
- **轮换**：新数据密钥设为当前、旧的退役（只解密）。副本每 `DBOLLO_KEY_REFRESH` 重读密钥表，遇到不认识的版本也会立即重读；宽限期（`2 × 刷新间隔 + 5s`）过后，主节点分批重新加密草稿、历史发布、发布申请和定时发布快照，进度和租约存在 `dbollo_key_jobs`，可中断续跑；每行用“旧值未变才更新”写回，最后统计一遍，有遗漏就再扫一轮。旧密钥计数为 0 且过了宽限期才允许销毁。发布的 `checksum` 不变。
- **副本校验**：`dbollo_meta.key_check` 在数据密钥 0 仍为当前密钥时是旧主密钥的指纹（与 1.1 一致），第一次轮换后改为 `keyring`，此后 1.1 副本拒绝启动。
- 操作、配置、备份与找回见[密钥管理](KEYS.md)。

---

## 9. 接口一览

### 9.1 客户端 API（不需要控制台登录，按应用的客户端鉴权模式校验 `client` 令牌）

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/v1/configs/{app}/{env}/{cluster}/{ns}` | 拉取配置（JSON），支持 ETag |
| GET | `/v1/configs/{app}/{env}/{cluster}/{ns}/raw` | 拉取原文（properties / json / yaml / text） |
| GET | `/v1/watch?app=&env=&cluster=&ns=名称:已知releaseId` | SSE 订阅，可同时订阅多个命名空间 |
| GET | `/v1/notifications?app=&env=&ns=名称:已知releaseId&timeout=60` | 长轮询 |

客户端可通过 `instance`（实例 ID）、`ip`、`labels`（逗号分隔）参数参与灰度；令牌放在 `Authorization: Bearer dbk_...` 或 `?token=`。应用为 `enforce` 且没有本应用（对应环境）的有效令牌时返回 401；为 `warn` 时照常返回并带 `X-Dbollo-Auth-Warning`。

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
| PUT | `/items` | 把草稿整体替换为给定的配置项，可 `dryRun` 只看差异（见 12.4） |
| POST | `/discard` | 放弃草稿改动 |
| POST | `/publish` | 发布（开启审批时为提交申请；可带灰度规则） |
| GET | `/releases`、`/releases/{id}` | 发布历史与版本详情 |
| GET | `/diff?from=&to=` | 两个版本之间的差异 |
| POST | `/rollback` | 回滚到指定版本 |
| PUT | `/gray` | 修改灰度规则 |
| POST | `/gray/promote`、`/gray/abort` | 灰度全量 / 撤销 |
| GET | `/rollout` | 指标门禁设置、当前观察 / 自动放量和最近判定 |
| PUT | `/metric-gate` | 保存指标门禁（负责人） |
| POST | `/metric-gate/test` | 试算一次门禁，不保存 |
| POST | `/rollout`、`/rollout/pause`、`/rollout/resume`、`/rollout/stop` | 开始 / 暂停 / 继续 / 停止自动放量 |
| GET | `/instances` | 最近访问过的客户端实例 |
| GET | `/gate` | 当前能否发布（冻结、窗口），以及能否紧急发布 |

账号与环境权限：

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| POST | `/api/users` | 创建用户；`password` 为空时自动生成并在响应里返回一次，`mustChangePassword` 要求首次登录修改 |
| POST | `/api/users/{user}/disable`、`/enable` | 停用 / 启用 |
| POST | `/api/users/{user}/reset-password` | 重置密码（`password` 为空则生成），同时解锁 |
| POST | `/api/users/{user}/unlock` | 解除登录锁定 |
| DELETE | `/api/users/{user}` | 删除（软删除，名字保留） |
| PUT | `/api/envs/{env}` | 修改环境描述和是否受保护 |
| PUT / DELETE | `/api/apps/{app}/members/{user}/envs/{env}` | 设置 / 去掉成员在某环境的角色（`editor` 或 `viewer`） |

`GET /api/apps/{app}` 返回 `envRoles`，即当前用户在各环境的实际角色；`GET /api/apps/{app}/members` 的每个成员带 `envRoles`（单独授权）和 `disabled`。

其他接口：`/api/login`、`/api/me`、`/api/overview`、`/api/apps`、`/api/envs`、`/api/users`、`/api/requests`、`/api/compare`、`/api/sync`、`/api/search`、`/api/audit`、`/api/export`、`/api/import`（导出导入，见 [BACKUP.md](BACKUP.md)）、`/api/apps/{app}/members|tokens|webhooks|webhook-deliveries`、`/api/schema/check`。

公共命名空间与发布管控：

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/api/public-namespaces` | 所有公共命名空间及其关联方 |
| POST | `/api/apps/{app}/links` | 关联一个公共命名空间 |
| GET / PUT | `/api/apps/{app}/envs/{env}/release-policy` | 发布窗口 |
| GET / POST | `/api/freezes` | 冻结列表 / 创建（`appId` 为空表示全局） |
| DELETE | `/api/freezes/{id}` | 删除冻结 |
| GET | `/api/schedules`、`/api/schedules/{id}` | 定时发布列表 / 详情 |
| POST | `/api/schedules/{id}/cancel` | 取消定时发布 |

发布、回滚、灰度全量、保存灰度规则、批准申请的请求体都可以带 `emergency`、`emergencyReason`；发布和批准还可以带 `scheduleAt`；灰度期间的全量发布、回滚、批准需要带 `grayStrategy`。

### 9.3 运维接口

| 路径 | 说明 |
| --- | --- |
| `/livez` | 存活探针：进程在响应就是 200 |
| `/readyz` | 就绪探针：只在启动等数据库和下线时 503；数据库断开仍是 200，返回体 `db` 为 `down` |
| `/healthz` | 与 `/readyz` 相同，保留给已有配置 |
| `/api/cluster` | 管理员：存储类型、各副本存活状态、主节点、订阅连接数 |
| `GET /api/admin/keys` | 管理员：主密钥、数据密钥及其包装、重新加密进度；`?count=1` 统计每把数据密钥加密的值数 |
| `POST /api/admin/keys/rotate` | 管理员：轮换数据密钥，后台重新加密 |
| `POST /api/alerts` | Alertmanager webhook，用应用的 `alerts` 令牌；带 `dbollo_env`、`dbollo_namespace` 标签的告警在触发期间让该命名空间的指标门禁判定失败 |
| `/metrics` | Prometheus 指标：`dbollo_http_requests_total`、`dbollo_config_fetches_total`、`dbollo_config_not_modified_total`、`dbollo_releases_total`、`dbollo_push_events_total`、`dbollo_watchers`、`dbollo_webhooks_sent_total`、`dbollo_webhook_errors_total`、`dbollo_webhooks_pending`、`dbollo_db_up`（本副本 500 毫秒内连得上数据库为 1）、`dbollo_gate_evaluations_total{result}`、`dbollo_gate_aborts_total`；多副本时另有 `dbollo_leader`、`dbollo_cluster_events_received_total`；Go 运行时：`go_goroutines`、`go_memstats_heap_inuse_bytes`、`go_memstats_sys_bytes`、`go_gc_cycles_total`、`go_gc_pause_seconds_total`、`go_gc_pause_max_recent_seconds`（最近 256 次 GC 的最长停顿） |

---

## 10. 取舍与后续规划

默认部署是“单节点 + 嵌入式数据库”，换取极低的部署成本；需要高可用时换成 MySQL / PostgreSQL 多副本。已知限制：

- **SQLite 模式是单节点**：客户端本地缓存保证服务端短暂不可用时业务不受影响；数据可通过备份数据目录恢复。
- **多副本模式下写操作串行**：见 11.2。数据库本身的高可用交给 MySQL / PostgreSQL 的主从或托管服务。
- **Webhook 至少投递一次**：见 11.7，极少数情况下会重复，接收方按 `X-Dbollo-Delivery` 去重；不同通知之间不保证顺序。
- **公共命名空间发布不触发关联应用的 Webhook**：只触发公共命名空间所属应用的 Webhook；关联应用的客户端会正常收到推送。
- **JSON 合并后 key 会排序，YAML 被覆盖节点上的注释会丢失**：只影响关联命名空间的合并结果，公共层原文不变。
- **定时发布精度约 1 秒**：服务停机期间错过的任务在重启后执行。
- **改密码不影响访问令牌**：改密码只让该用户的控制台会话失效，用户创建的令牌需要单独吊销。

规划方向：

1. ~~存储层支持 MySQL / PostgreSQL，多副本部署~~（已完成，见第 11 节）。
2. ~~公共命名空间与关联覆盖~~（已完成）。
3. ~~Java（含 Spring 集成）、Python、Node.js SDK~~（已完成）。
4. ~~定时发布、发布窗口与变更冻结~~（已完成）。
5. ~~从 Apollo 导入~~（已完成，见第 12 节）。
6. ~~对接企业 SSO（OIDC / OAuth2、CAS、LDAP）~~（已完成，见 [SSO.md](SSO.md)）。

---

## 11. 高可用

### 11.1 部署形态

```mermaid
flowchart LR
  C[业务应用 SDK] --> LB[负载均衡<br/>Nginx / Ingress]
  LB --> N1[dbollo 副本 1]
  LB --> N2[dbollo 副本 2]
  LB --> N3[dbollo 副本 3]
  N1 & N2 & N3 --> DB[(MySQL / PostgreSQL)]
```

所有副本运行同一个二进制、连接同一个数据库、使用同一个主密钥，彼此之间不直接通信，也不需要注册中心或消息队列。副本是无状态的：任何一个都可以处理任何请求，客户端的 SSE 连接随负载均衡落在哪个副本都可以。`DBOLLO_DB` 留空时仍然是 SQLite 单机，行为和以前完全一样。

### 11.2 存储与写入

- **SQL 方言**：代码里只写一份 SQL，`dbx.go` 在执行前按方言改写（`?` 占位符转 `$n`、`ON CONFLICT` 转 `ON DUPLICATE KEY UPDATE`、保留字加引号），改写结果按语句缓存。MySQL 使用 `utf8mb4_bin` 排序规则，与 SQLite 一样区分大小写；全局搜索显式用 `LOWER()` 做不区分大小写匹配。
- **写入串行**：SQLite 本身只有一个写者，业务代码里的“读出版本号再写新版本”之类的逻辑都依赖这一点。为了不改动这些逻辑，MySQL / PostgreSQL 上每个写事务开始时先 `SELECT ... FOR UPDATE` 锁住 `dbollo_meta` 中的一行，效果等同于全局写锁。配置中心的写操作是低频的人工操作，串行化的代价可以接受；读路径（客户端拉取）走内存缓存，不受影响。写锁只保护事务里读到的数据，所以凡是“检查之后再写”的操作，检查也要放进同一个事务：发布在拿到写锁后才读草稿、校验、和当前版本比较；审批、定时发布、灰度全量在写锁内确认申请仍待审批、版本没被别人推进过、灰度还是原来那一个，并在同一事务里把申请 / 定时发布标记为完成。事务外的同类检查只用来提前给出错误提示。事务内只经由事务读库，不再从连接池取连接，避免持锁等待连接池。测试中 4 个副本同时做 40 次编辑 + 发布，版本号没有重复，最终配置完整；`publish_race_test.go` 用测试钩子把两个写者精确卡在“检查完、未开事务”处，覆盖发布、审批、定时发布和灰度全量。
- **初始化与迁移**：建表、迁移、创建默认管理员、导入演示数据都在数据库级别的锁里执行（MySQL `GET_LOCK`，PostgreSQL `pg_advisory_lock`），多个副本同时启动也只会执行一次。
- **主密钥校验**：数据密钥存在共享数据库里，每个副本启动时都要能解开全部未销毁的数据密钥并通过校验值，否则拒绝启动，避免不同副本加密出彼此无法解密的敏感配置。`dbollo_meta` 里另存一个密钥指纹，用来让升级前的老版本副本在第一次轮换后拒绝启动（见 8.1）。

### 11.3 跨副本推送

每次发布、回滚、灰度变化、公共命名空间变更、应用设置变更，发起的副本在提交后向 `dbollo_events` 表插入一行事件（作用域 + 类型 + 来源副本），并照常通知本机的推送中心。每个副本每 100 ms（`DBOLLO_EVENT_POLL`）读取一次新事件：

- 跳过自己产生的事件；
- 清掉对应作用域的内存缓存，再通知本机推送中心，唤醒该作用域下的 SSE 和长轮询订阅者；订阅者随后拉取的就是新版本；
- 读事件时回看最近 200 条并记录已处理的事件 ID，避免多个事务提交顺序与自增 ID 顺序不一致时漏掉事件；
- 与数据库断开后恢复时，清空全部缓存并向所有订阅者广播一次“重新同步”，客户端按已知版本号对比后补齐。

另外，集群模式下内存缓存每 30 秒重新从数据库读一次，即使漏掉事件也会在 30 秒内自愈；如果这时数据库不可用，继续使用上次读到的内容。客户端令牌和应用鉴权信息缓存 10 秒，删除令牌时会立即通知所有副本失效。

客户端拉取的响应也挂在这份内存缓存上：每个命名空间的缓存条目里按“自己层和公共层各自的发布 ID、版本和所在集群、是否命中灰度、格式、是否带有效令牌”保存编码好的 JSON、原始格式内容和 ETag。发布记录写入后不再修改、主密钥在进程内不变，所以同一个键在任何副本上都得到逐字节相同的响应；条目失效时这些响应一起丢弃，回退集群或公共层发布则因为发布 ID 在键里而落到新键上。每个命名空间最多保留 64 份。

实测跨副本唤醒约 30 ms（轮询间隔的一半左右加上数据库往返）。

### 11.4 主节点与后台任务

定时发布和数据清理只能执行一次，由主节点负责。主节点通过 `dbollo_leases` 表上的租约选出：每个副本每 2 秒尝试一次条件更新（租约为空、已过期或本来就是自己时才能拿到），租约 10 秒。主节点正常退出时主动释放租约，其他副本在下一次心跳（约 2 秒内）接管；被强制杀掉时，最多 10 秒后由其他副本接管。

主节点每秒执行到期的定时发布，每 30 秒清理一小时前的事件、离线副本和过期的实例记录。主节点在执行定时发布的中途崩溃时，任务会停在“执行中”，新主节点会把超过 2 分钟仍未完成的任务重新放回队列（单机模式下启动时直接重置）。

### 11.5 在线实例

每个副本在内存中维护连在自己身上的客户端，每 3 秒把有变化的记录批量写入 `dbollo_instances`，没有变化的记录每分钟刷新一次时间戳。控制台查询时合并本机内存和其他存活副本的记录；副本超过 15 秒没有心跳即视为离线，它名下的实例不再计入。

### 11.6 故障场景

| 场景 | 表现 |
| --- | --- |
| 某个副本被强制杀掉 | 负载均衡把新请求发到其他副本；连在它上面的 SDK 断线后自动重连（各 SDK 首次重连间隔 1 秒，连上后间隔清零）并按已知版本号补齐。端到端测试中，SDK 在杀掉副本约 1 秒后收到新发布 |
| 主节点被杀掉 | 最多 10 秒内其他副本接管定时发布和清理；不影响推送和拉取 |
| 滚动升级 | 逐个重启副本即可；迁移在初始化锁里执行。副本收到 SIGTERM 后先让 `/readyz` 返回 503、拒绝新订阅，继续服务 `DBOLLO_SHUTDOWN_DELAY`（Kubernetes 清单里 5 秒）等负载均衡摘掉自己，再关闭订阅、等正在处理的请求做完后退出。实测两轮滚动更新 293 次发布 0 失败（[部署实测报告](DEPLOY-TEST.md)） |
| 某个副本卡死、连接不断 | 就绪探针失败后负载均衡不再把新请求发给它；连在它上面的 SDK 在事件流静默 70 秒（`IdleTimeout` / `sseIdleTimeout`）后断开，重连到其他副本并补齐 |
| 数据库不可用 | 已运行的副本继续用内存中最后读到的配置和鉴权信息回答拉取与订阅（副本从没读过的命名空间返回错误，SDK 用本地缓存）；写操作失败。`/livez` 和 `/readyz` 保持 200，所以 Kubernetes 既不会把副本从 Service 摘掉，也不会重启它们；`dbollo_db_up` 变为 0。这期间新启动的副本先监听端口（`/livez` 200、`/readyz` 503），带退避重试连接数据库，不会退出；数据库恢复后它变为就绪，已运行的副本清缓存并通知客户端重新同步。实测见 `cmd/dbollo/dbdown_e2e_test.go`（切断数据库网络 20 秒） |
| 所有副本都不可用 | 与单机模式相同：SDK 使用本地缓存，业务照常启动 |
| 副本在投递 Webhook 前或投递中崩溃 | 通知已和发布一起写入数据库，其他副本在 60 秒租约过期后接管投递；如果对方其实已收下，会收到同一 `X-Dbollo-Delivery` 的重复通知 |

### 11.7 Webhook 可靠投递

Webhook 用事务发件箱（outbox）实现，单机和多副本走同一套逻辑：

1. **和变更一起落库**：发布、回滚、灰度（开始、改规则、全量、中止）和定时发布失败 / 作废时，在同一个事务里给应用下每个启用的 Webhook 写一行 `webhook_deliveries`（状态 `pending`，`next_at` 为当前时间）。事务回滚则通知也不存在，事务提交则通知一定在库里。
2. **抢占**：每个副本有一个投递协程。本副本提交事务后立即唤醒它，此外每秒（`DBOLLO_WEBHOOK_POLL`）查一次到期的行。取行用条件更新 `UPDATE ... SET lease_by=本副本, lease_until=现在+60s WHERE id=? AND status='pending' AND next_at<=现在 AND lease_until<现在`，影响行数为 1 才算抢到，所以同一时刻只有一个副本在发同一条通知。
3. **投递与结果**：POST 超时 5 秒。成功（2xx）记为 `sent`；失败时 `attempts+1`，按 1 秒、5 秒、30 秒、2 分钟、10 分钟、30 分钟推迟 `next_at` 并清空租约，第 7 次仍失败记为 `failed`；Webhook 被停用或删除则记为 `cancelled`。写结果时带上 `lease_by=本副本` 条件，租约已被别人接管时本副本的结果作废，不会覆盖。
4. **接管**：副本在抢到之后崩溃，租约 60 秒后过期，其他副本按第 2 步重新抢到并投递。
5. **去重**：`X-Dbollo-Delivery` 是这一行的编号，重试和换副本都不变。副本恰好在对方收下后、写结果前崩溃时会重发一次，所以语义是至少一次。
6. **清理**：主节点每小时删除 7 天前已完成（`sent` / `failed` / `cancelled`）的记录。`GET /api/apps/{app}/webhook-deliveries` 查看投递记录（控制台「应用设置 → Webhook」下方，可按状态、地址、事件筛选），`POST .../webhook-deliveries/{id}/retry` 把失败或已取消的投递重新排队（只限应用负责人，沿用同一个投递 ID；自动重试已用完时只再试一次，并写入审计），`dbollo_webhooks_pending` 指标给出待投递数量。

不同通知可能由不同副本并行投递，重试也会让后发生的通知先到，所以不保证顺序；接收方应以请求体里的 `releaseId` 和时间为准。

**能投递到哪里**：Webhook 请求由服务端发出，所以默认只能连公网地址，本机、内网（10/8、172.16/12、192.168/16、fc00::/7）、链路本地（含云元数据 169.254.169.254）、运营商 NAT 段（含阿里云元数据 100.100.100.200）、NAT64 和各种保留地址一律拒绝。建 Webhook 时检查一次地址；真正投递时在建立 TCP 连接那一刻检查解析出来的 IP，所以先解析到公网、投递时改解析到内网（DNS 重绑定）也会被拒绝。不跟随重定向（3xx 记为失败），`127.1`、`0x7f000001` 这类简写地址建不了。内网接收方由服务端管理员用 `-webhook-allow` / `DBOLLO_WEBHOOK_ALLOW` 放行（地址或网段，`private` 放行所有内网段）。环境变量里的 `HTTP(S)_PROXY` 照常使用，连到代理本身不做检查，目标地址在交给代理前按域名解析检查。接收方返回的内容（失败时前 200 个字符）只有管理员能在投递记录里看到，应用负责人只看到状态码。

---

## 12. 从 Apollo 导入

`dbollo import-apollo` 是同一个二进制的子命令，代码在 `server/internal/apolloimport`。用法见 README 的“从 Apollo 迁移”，这里记录设计。

### 12.1 两步走：快照 + 对比写入

```mermaid
flowchart LR
  subgraph 读取[读取 Apollo（三选一）]
    O[Open API<br/>Portal + token]
    C[(各环境 ConfigDB<br/>只读查询)]
    F[快照文件]
  end
  S[Snapshot<br/>纯 JSON]
  I[importer<br/>对比 + 计划]
  D[Dbollo 管理 API<br/>/api/*]
  O --> S
  C --> S
  F --> S
  S -. "--export 另存" .-> F
  S --> I --> D
```

1. **读取**：Source 把 Apollo 读成一个 `Snapshot`：应用、每个应用自己定义的命名空间（AppNamespace）、每个环境的集群、每个命名空间实例的**最新有效发布**、工作区里的注释，以及全部公共命名空间和它们的所属应用。快照是纯 JSON，可以保存（`--export`）、审阅、拷到另一个网络再导入。
2. **写入**：importer 通过 Dbollo 的管理 API 对比快照和 Dbollo 的现状，只做有差异的部分。走 HTTP 而不是直接写库，是为了复用权限、校验、审计、推送、Webhook 和多副本事件，导入和在控制台手工操作没有区别。

### 12.2 读取 Apollo

| | Open API | ConfigDB |
| --- | --- | --- |
| 应用 | `GET /apps/authorized`（或 `--apps`） | `App` |
| 环境、集群 | `GET /apps/{app}/envclusters` | 每个环境一个库；`Cluster` 中 `ParentClusterId = 0` 的是主集群，其余是灰度分支 |
| 命名空间实例 | `GET .../clusters/{c}/namespaces`（含工作区配置项） | `Namespace`、`Item` |
| 最新有效发布 | `GET .../namespaces/{ns}/releases/latest` | `Release` 中 `IsAbandoned = 0 AND IsDeleted = 0` 的最大 `Id`（与 Apollo 的 `findLatestActiveRelease` 一致；回滚会把被回滚的版本标记为 abandoned） |
| 灰度分支 | `GET .../namespaces/{ns}/branches` | 灰度分支集群下的 `Namespace` |
| 公共命名空间归属 | Apollo 2.5+：`GET /apps/{app}/appnamespaces`；更早的版本查不到 | `AppNamespace.IsPublic` |

“未发布的修改”的判断：工作区配置项（去掉空行和注释行）和最新发布的内容不一致。

Apollo 2.5 以前的 Open API 只告诉我们一个命名空间是公共的，不告诉它是本应用的还是关联来的。处理方式：`--public-owner` 指定的优先；只出现在一个被读取的应用里时，假定该应用是所属应用并给出警告；出现在多个应用里时不猜，该公共命名空间相关的命名空间实例都报失败，提示用 `--public-owner` 或改用 `--apollo-db`。

ConfigDB 读取在每个库上开一个只读、可重复读的事务，所有查询看到同一个时间点的数据。

### 12.3 写入 Dbollo

按顺序：

1. **环境**：Apollo 环境按 `--env-map` 或原名对应；Dbollo 没有的环境默认报错并跳过，`--create-envs` 时创建（需要管理员）。
2. **应用、集群、自有命名空间**：不存在的创建。AppId 默认转小写，冲突（两个 Apollo 应用落到同一个 Dbollo ID）或不合法时报错，用 `--app-map` 解决。已存在的命名空间只检查格式是否一致，不修改其设置。
3. **关联**：在 Apollo 里出现在某个应用的集群中、但不是它自己定义的命名空间，是关联来的公共命名空间，在 Dbollo 里建立应用级关联。所属应用必须在本次导入里或已经在 Dbollo 里。
4. **配置**：先导入所有公共命名空间，再导入其他命名空间，这样关联层发布时按新的公共层做合并后校验。每个命名空间实例：
   - Apollo 里从未发布（包括没有覆盖项的关联）：不做任何事；
   - Dbollo 草稿有未发布改动：默认跳过（`--overwrite-drafts` 覆盖）；
   - 用 `PUT .../items` 把草稿整体替换成 Apollo 最新发布的内容，接口返回新增、修改、删除的 key；
   - 草稿和线上版本一致（替换没有改动且已有线上版本）：记为“无变化”，不发版本；否则发布，标题“从 Apollo 导入”，备注记录 Apollo 的发布名和时间。开启审批的命名空间会得到发布申请。

`--dry-run` 走同样的流程，`PUT .../items` 带 `dryRun: true` 只返回差异，其余写操作全部跳过。

### 12.4 整体替换草稿的接口

`PUT /api/apps/{app}/envs/{env}/clusters/{cluster}/namespaces/{ns}/items`，请求体 `{"items": [{"key","value","comment","secret"}], "dryRun": false}`：

- 在一个事务里把草稿变成给定的配置项：没列出的 key 删除，注释和敏感标记按请求设置；
- properties 校验每个 key，任何一个不合法整体拒绝（400，`issues` 列出问题 key）；文档格式只接受一项（整篇内容），key 被忽略；
- 返回 `added`、`changed`（值或敏感标记变化）、`removed`、`comments`（只有注释变化，不需要发布）、`unchanged`；
- 需要编辑者权限，写审计 `item.replace`。

这个接口不只是给导入用，任何“把配置镜像到 Dbollo”的脚本都可以用它，比逐个 `PUT .../items/{key}` 更快，也不会留下半更新的草稿。

### 12.5 不导入的内容

灰度分支和灰度规则、未发布的修改、用户和权限、Open API 令牌、发布历史。Apollo 关联层的 JSON / YAML 在 Apollo 里整篇替换公共层，在 Dbollo 里深度合并（见 6A.2），两边结果可能不同，导入结果里会提示。

### 12.6 测试

- `apolloimport` 单元测试用一个模拟的 Apollo Open API 和进程内的 Dbollo，覆盖首次导入、预览、重复导入无变化、Apollo 变化后的增量同步、草稿保护、审批、公共命名空间归属的三种情况、应用和环境的改名映射；直读 ConfigDB 的测试在 MySQL 上用 Apollo 官方建表语句（`testdata/apollo_configdb.sql`）建库后运行，CI 的 MySQL 任务会跑。
- `deploy/apollo-e2e/run.sh` 用 Docker 起真实的 Apollo 2.4.0（DEV + PRO 两个环境），造数据后用两种方式导入，再逐个比较 Apollo 配置服务和 Dbollo 客户端接口返回的配置。
